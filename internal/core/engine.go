package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/git"
	"cove/internal/i18n"
)

var (
	ErrThreadNotFound   = errors.New("thread not found")
	ErrWorktreeBusy     = errors.New("worktree is busy")
	ErrRepoNotFound     = errors.New("repo not found")
	ErrApprovalNotFound = errors.New("approval not found")
	ErrApprovalResolved = errors.New("approval already resolved")
	ErrInvalidFilePath  = errors.New("invalid file path")
)

// Notifier receives high-priority host events (such as PreToolUse approval gates
// and agent completion) so remote layers can dispatch APNs alerts & Live Activity updates.
type Notifier interface {
	OnApprovalRequested(ap Approval, runningCount, pendingCount int)
	OnThreadStatusChanged(th Thread, runningCount, pendingCount int)
	// OnThreadNotification is called exactly once per Engine-decided user
	// notification (completed/failed/interrupted turn or question).
	OnThreadNotification(n ThreadNotification)
}

// Options configures a Cove Engine instance for headless or desktop hosts.
type Options struct {
	Journal                RunJournal
	PrefsPath              string
	HostName               string
	TailscaleHost          string
	Version                string
	HookPort               string
	Runner                 agent.Runner
	DisableDefaultRunner   bool
	AttachmentCacheDir     string
	Notifier               Notifier
	Bus                    *EventBus
	DisableHookServer      bool
	DisableStartupRefresh  bool
	CreatePRFunc           func(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error)
	HostInfoFunc           func() HostInfo
	BotApprovalResolver    func(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool
	AgentUpdateCache       func(provider string) (latestVersion string, updateAvailable bool)
	AgentVersionCache      func(provider string) string
	Localizer              func(key string) string
	Observer               func(ev Event)
	EventObserver          func(threadID, messageID string, ev agent.Event)
	BeforeTurn             func(ctx context.Context, threadID string, req *agent.RunRequest) (afterTurn func())
	HookFallback           func(ev agent.HookEvent) bool
	OnQueueSteer           func(ctx context.Context, threadID, messageID string) bool
	DiffObserver           func(threadID string, changes []git.FileChange)
	DiffThrottle           func(ctx context.Context) (release func(), err error)
	DeltaCoalesceWindow    time.Duration
	SessionCacheGeneration string
	// Desktop-only observation hooks. They receive snapshot copies after Engine
	// state is committed and must only touch host UI sidecars.
	OnTurnStart       func(threadID, messageID string, req agent.RunRequest)
	OnTurnFinish      func(threadID, messageID string, outcome agent.TurnOutcome)
	OnPlan            func(threadID, messageID string, steps []PlanStep)
	OnBackgroundTasks func(threadID string, tasks []agent.BackgroundTask)
	OnGoal            func(threadID, messageID string, goal *agent.Goal, errText string)
	OnToolFinished    func(threadID, messageID string, tool ToolCall)
}

type queuedMessage struct {
	message     Message
	input       SendMessageInput
	attachments []StagedAttachment
}

type activeRun struct {
	journal     *config.SavedAgentRun
	messageID   string
	cancel      context.CancelFunc
	handle      *agent.RunHandle // Set under Engine.mu while this run still owns the thread.
	outcome     agent.TurnOutcome
	errText     string
	reason      string
	startedAt   time.Time
	stream      agent.TurnStream
	afterTurn   func()
	input       SendMessageInput
	userMsg     Message
	attachments []StagedAttachment
	forkSession bool
}

func (r *activeRun) stop() {
	if r != nil {
		r.cancel()
		if r.handle != nil {
			r.handle.Cancel()
		}
	}
}

// Engine is Cove's UI-agnostic workspace orchestrator.
type Engine struct {
	journal                RunJournal
	mu                     sync.RWMutex
	prefsPath              string
	prefs                  config.Preferences
	host                   HostInfo
	repos                  []Repo
	threads                []*Thread
	approvals              []*Approval
	activeRuns             map[string]*activeRun
	removingWorktrees      map[string]bool
	runner                 agent.Runner
	attachmentCacheDir     string
	hookServer             *agent.HookServer
	bus                    *EventBus
	deltas                 *deltaCoalescer
	notifier               Notifier
	createPRFunc           func(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error)
	hostInfoFunc           func() HostInfo
	botApprovalResolver    func(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool
	agentUpdateCache       func(provider string) (latestVersion string, updateAvailable bool)
	agentVersionCache      func(provider string) string
	localizer              func(key string) string
	observer               func(ev Event)
	eventObserver          func(threadID, messageID string, ev agent.Event)
	beforeTurn             func(ctx context.Context, threadID string, req *agent.RunRequest) (afterTurn func())
	hookFallback           func(ev agent.HookEvent) bool
	onQueueSteer           func(ctx context.Context, threadID, messageID string) bool
	diffObserver           func(threadID string, changes []git.FileChange)
	diffThrottle           func(ctx context.Context) (release func(), err error)
	sessionCacheGeneration string
	onTurnStart            func(threadID, messageID string, req agent.RunRequest)
	onTurnFinish           func(threadID, messageID string, outcome agent.TurnOutcome)
	onPlan                 func(threadID, messageID string, steps []PlanStep)
	onBackgroundTasks      func(threadID string, tasks []agent.BackgroundTask)
	onGoal                 func(threadID, messageID string, goal *agent.Goal, errText string)
	onToolFinished         func(threadID, messageID string, tool ToolCall)
	closed                 bool
	closeOnce              sync.Once
	closeErr               error
	closeCtx               context.Context
	closeCancel            context.CancelFunc
	bgWG                   sync.WaitGroup
	saveDelegate           func(config.WorkspaceUpdate) error
	dirtyThreads           map[string]bool
	prunePending           bool
	mirroredThreadIDs      map[string]bool
	mirroredRepoIDs        map[string]bool
}

// NewEngine loads persisted Cove preferences/threads, optionally starts the
// loopback HookServer, and returns a ready headless Engine.
func NewEngine(opts Options) (*Engine, error) {
	prefs := config.DefaultPreferences()
	if opts.PrefsPath != "" {
		loaded, err := config.Load(opts.PrefsPath)
		if err != nil {
			return nil, fmt.Errorf("load preferences: %w", err)
		}
		// Migrate legacy inline history into split per-thread files before the
		// Engine becomes the single writer; SaveIndex strips inline messages.
		for _, th := range loaded.Threads {
			if len(th.Messages) > 0 && !config.HasThreadMessagesFile(opts.PrefsPath, th.ID) {
				if err := config.SaveThreadMessages(opts.PrefsPath, th.ID, th.Messages); err != nil {
					return nil, fmt.Errorf("migrate thread %s: %w", th.ID, err)
				}
			}
		}
		prefs = loaded
	}

	hostName := strings.TrimSpace(opts.HostName)
	if hostName == "" {
		hostName = prefs.WorkspaceName
		if hostName == "" {
			hostName = "Cove Host"
		}
	}
	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = "dev"
	}

	runner := opts.Runner
	if runner == nil && opts.Journal == nil && !opts.DisableDefaultRunner {
		local := agent.NewExecRunner()
		local.SetPreventSleep(prefs.PreventSleep)
		runner = local
	}

	bus := opts.Bus
	if bus == nil {
		bus = NewEventBus(defaultRingCapacity)
	}
	closeCtx, closeCancel := context.WithCancel(context.Background())
	sessionGen := strings.TrimSpace(opts.SessionCacheGeneration)
	if sessionGen == "" {
		sessionGen = rand.Text()
	}
	e := &Engine{
		prefsPath: opts.PrefsPath,
		journal:   opts.Journal,
		prefs:     prefs,
		host: HostInfo{
			ID:            "host-" + shortSlug(hostName),
			Name:          hostName,
			TailscaleHost: strings.TrimSpace(opts.TailscaleHost),
			Version:       ver,
			Online:        true,
		},
		activeRuns:             map[string]*activeRun{},
		dirtyThreads:           map[string]bool{},
		runner:                 runner,
		attachmentCacheDir:     opts.AttachmentCacheDir,
		bus:                    bus,
		notifier:               opts.Notifier,
		createPRFunc:           opts.CreatePRFunc,
		hostInfoFunc:           opts.HostInfoFunc,
		botApprovalResolver:    opts.BotApprovalResolver,
		agentUpdateCache:       opts.AgentUpdateCache,
		agentVersionCache:      opts.AgentVersionCache,
		localizer:              opts.Localizer,
		observer:               opts.Observer,
		eventObserver:          opts.EventObserver,
		beforeTurn:             opts.BeforeTurn,
		hookFallback:           opts.HookFallback,
		onQueueSteer:           opts.OnQueueSteer,
		diffObserver:           opts.DiffObserver,
		diffThrottle:           opts.DiffThrottle,
		sessionCacheGeneration: sessionGen,
		onTurnStart:            opts.OnTurnStart,
		onTurnFinish:           opts.OnTurnFinish,
		onPlan:                 opts.OnPlan,
		onBackgroundTasks:      opts.OnBackgroundTasks,
		onGoal:                 opts.OnGoal,
		onToolFinished:         opts.OnToolFinished,
		closeCtx:               closeCtx,
		closeCancel:            closeCancel,
	}
	e.deltas = newDeltaCoalescer(opts.DeltaCoalesceWindow, func(threadID, messageID, delta string) {
		e.publishEvent("message.delta", map[string]any{
			"thread_id":  threadID,
			"message_id": messageID,
			"delta":      delta,
		})
	})
	if e.createPRFunc == nil {
		e.createPRFunc = CreatePRViaGH
	}

	e.hydrateFromPreferences(prefs)

	// Immediately populate live +/- line counts for all hydrated worktrees
	// (matching Desktop Cove's EnableLiveRuntime) without blocking startup.
	if !opts.DisableStartupRefresh {
		e.bgWG.Add(1)
		go func() {
			defer e.bgWG.Done()
			e.RefreshAllThreadDiffs(e.closeCtx)
		}()
	}

	hookPort := strings.TrimSpace(opts.HookPort)
	if hookPort == "" {
		hookPort = prefs.HookPort
	}
	if e.journal != nil {
		e.resumeJournals()
	} else if !opts.DisableHookServer {
		_ = e.startHookServer(hookPort)
	}

	return e, nil
}

// EnsureHookServer starts the Engine-owned loopback hook server when enabled
// lazily (for example after a desktop Engine was created before live runtime
// startup). It is idempotent and retains the single server for this Engine.
func (e *Engine) EnsureHookServer(port string) error {
	if e == nil {
		return nil
	}
	port = strings.TrimSpace(port)
	if port == "" {
		e.mu.RLock()
		port = strings.TrimSpace(e.prefs.HookPort)
		e.mu.RUnlock()
	}
	return e.startHookServer(port)
}

func (e *Engine) startHookServer(port string) error {
	e.mu.Lock()
	if e.closed || e.journal != nil || e.hookServer != nil {
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()

	hs, err := agent.StartHookServer(port, e.handleHookEvent)
	if err != nil {
		return err
	}
	e.mu.Lock()
	if e.closed || e.hookServer != nil {
		e.mu.Unlock()
		_ = hs.Close()
		return nil
	}
	e.hookServer = hs
	e.mu.Unlock()
	return nil
}

// Close stops foreground runs, finalizes and persists in-flight transcripts,
// and detaches journal readers. Queued prompts stay persisted in the index, and
// live runs are cancelled without leaving orphan run state behind.
func (e *Engine) Close() error {
	e.closeOnce.Do(func() { e.closeErr = e.closeLocked() })
	return e.closeErr
}

func (e *Engine) closeLocked() error {
	e.closeCancel()
	e.mu.Lock()
	e.closed = true
	runs := make([]*activeRun, 0, len(e.activeRuns))
	for id, run := range e.activeRuns {
		runs = append(runs, run)
		if th := e.findThreadLocked(id); th != nil {
			if run.journal == nil && len(th.Messages) > 0 {
				// Foreground runs are stopped on close: finalize their partial
				// reply so no streaming marker or orphan run survives. Journal
				// runs stay handoff-ready and keep their BackgroundRun pointer.
				msg := &th.Messages[len(th.Messages)-1]
				if msg.ID == run.messageID {
					msg.IsStreaming = false
					if msg.Outcome == "" {
						msg.Outcome = string(agent.TurnCancelled)
					}
					cancelPendingQuestions(msg.Questions)
					msg.Questions = nil
				}
				th.Status = "ready"
				th.Tasks = nil
				th.UpdatedAt = time.Now().UTC()
			}
			// Keep the active run registered while snapshotting so journal runs
			// retain their BackgroundRun pointer for handoff on next attach.
			_ = e.persistThreadMessagesLocked(th)
		}
		delete(e.activeRuns, id)
	}
	_ = e.persistLocked()
	hs := e.hookServer
	e.mu.Unlock()

	for _, run := range runs {
		if run.journal != nil {
			// Detach the journal reader without cancelling the provider turn.
			run.cancel()
		} else {
			run.stop()
		}
	}
	var closeErr error
	if hs != nil {
		closeErr = hs.Close()
	}
	e.bgWG.Wait()
	if e.deltas != nil {
		e.deltas.stop()
	}
	return closeErr
}

// Host identifies this service across desktop connections.
func (e *Engine) Host() HostInfo {
	e.mu.RLock()
	fn := e.hostInfoFunc
	fallback := e.host
	e.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return fallback
}

func (e *Engine) publishEvent(kind string, payload any) Event {
	ev := e.bus.Publish(kind, payload)
	e.mu.RLock()
	obs := e.observer
	e.mu.RUnlock()
	if obs != nil {
		obs(ev)
	}
	return ev
}

func (e *Engine) localize(key string) string {
	e.mu.RLock()
	fn := e.localizer
	locale := e.prefs.Locale
	e.mu.RUnlock()
	if fn != nil {
		if val := strings.TrimSpace(fn(key)); val != "" {
			return val
		}
	}
	return i18n.T(locale, key)
}

func (e *Engine) localizeLocked(key string) string {
	if e.localizer != nil {
		if val := strings.TrimSpace(e.localizer(key)); val != "" {
			return val
		}
	}
	return i18n.T(e.prefs.Locale, key)
}

// ResolveBotApproval delegates remote Bot approval decisions to an optional
// host-installed resolver. Headless engines without a resolver return false.
func (e *Engine) ResolveBotApproval(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool {
	e.mu.RLock()
	fn := e.botApprovalResolver
	e.mu.RUnlock()
	if fn == nil {
		return false
	}
	return fn(ctx, botID, itemID, hookApprovalID, allow)
}

// Bus exposes the engine's incremental event ring buffer for SSE streaming.
func (e *Engine) Bus() *EventBus {
	return e.bus
}

// HookServer returns the engine's loopback hook server (may be nil if bind failed).
func (e *Engine) HookServer() *agent.HookServer {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.hookServer
}

// SetNotifier attaches or updates the push notifier (e.g. APNs client).
func (e *Engine) SetNotifier(n Notifier) {
	e.mu.Lock()
	e.notifier = n
	e.mu.Unlock()
}

// SetRunner installs or clears the agent runner used for subsequent turns.
func (e *Engine) SetRunner(r agent.Runner) {
	e.mu.Lock()
	e.runner = r
	e.mu.Unlock()
}

// SetPrefsPath sets the preferences file path owned by this engine without
// re-reading or overwriting existing on-disk state.
func (e *Engine) SetPrefsPath(path string) {
	e.mu.Lock()
	e.prefsPath = path
	e.mu.Unlock()
}

// SetSaveDelegate installs a host persistence delegate (for example the
// resident DesktopLease) that receives every Engine-built WorkspaceUpdate.
// Passing nil restores local atomic writes through PrefsPath.
func (e *Engine) SetSaveDelegate(fn func(config.WorkspaceUpdate) error) {
	e.mu.Lock()
	e.saveDelegate = fn
	e.mu.Unlock()
}

// SyncPresentation applies UI-owned preference fields in memory without writing
// to disk. UpdatePresentation is the persisted mutation path.
func (e *Engine) SyncPresentation(p config.Presentation) {
	e.mu.Lock()
	p.ApplyTo(&e.prefs)
	e.mu.Unlock()
}

// UpdatePresentation is the narrow UI presentation-state mutation path. It
// applies every UI-owned field and persists the complete workspace under the
// Engine lock so saves cannot skip fields or race Engine mutations.
func (e *Engine) UpdatePresentation(p config.Presentation) error {
	e.mu.Lock()
	p.ApplyTo(&e.prefs)
	err := e.persistLocked()
	e.mu.Unlock()
	return err
}

// SetAttachmentCacheDir overrides the directory used to stage message attachments.
func (e *Engine) SetAttachmentCacheDir(dir string) {
	e.mu.Lock()
	e.attachmentCacheDir = dir
	e.mu.Unlock()
}

// SessionCacheGeneration returns the host generation prefix included in every turn request.
func (e *Engine) SessionCacheGeneration() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.sessionCacheGeneration
}

// SetThreadCacheGeneration rotates a thread's warm-worker generation (for
// example after desktop TUI close) without touching canonical transcript state.
func (e *Engine) SetThreadCacheGeneration(threadID, generation string) {
	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		th.CacheGeneration = strings.TrimSpace(generation)
	}
	e.mu.Unlock()
}

// SetSessionCacheGeneration rotates the host generation prefix for subsequent turns.
func (e *Engine) SetSessionCacheGeneration(generation string) {
	generation = strings.TrimSpace(generation)
	if generation == "" {
		generation = rand.Text()
	}
	e.mu.Lock()
	e.sessionCacheGeneration = generation
	e.mu.Unlock()
}

// Persist writes the engine's current index to PrefsPath if configured.
func (e *Engine) Persist() {
	e.mu.Lock()
	e.persistLocked()
	e.mu.Unlock()
}

func subRepoRelPaths(info git.RepoInfo) []string {
	if len(info.SubRepos) == 0 {
		return nil
	}
	rels := make([]string, 0, len(info.SubRepos))
	for _, sub := range info.SubRepos {
		if rel := strings.TrimSpace(sub.RelPath); rel != "" {
			rels = append(rels, rel)
		}
	}
	return rels
}

// RegisterRepo inspects and registers a local Git repository, multi-repo
// parent folder, or plain non-Git directory if not already tracked.
func (e *Engine) RegisterRepo(ctx context.Context, dir string) (Repo, error) {
	info, err := git.InspectWorkspace(ctx, dir)
	if err != nil {
		return Repo{}, err
	}
	subRels := subRepoRelPaths(info)
	e.mu.Lock()
	for i := range e.repos {
		if filepath.Clean(e.repos[i].Path) == filepath.Clean(info.Root) {
			if e.repos[i].Name == "" {
				e.repos[i].Name = info.Name
			}
			e.repos[i].BaseBranch = info.BaseBranch
			e.repos[i].CurrentBranch = info.CurrentBranch
			e.repos[i].DetachedHead = info.DetachedHead
			e.repos[i].Branches = info.Branches
			e.repos[i].NonGit = !info.IsGit
			e.repos[i].SubRepos = subRels
			e.repos[i].RemoteHost = info.RemoteHost
			e.repos[i].RemoteSlug = info.RemoteSlug
			rep := e.repos[i]
			e.persistLocked()
			e.mu.Unlock()
			return rep, nil
		}
	}
	repo := Repo{
		ID:            "repo-" + randomHex(4),
		Name:          info.Name,
		Path:          info.Root,
		BaseBranch:    info.BaseBranch,
		CurrentBranch: info.CurrentBranch,
		DetachedHead:  info.DetachedHead,
		Branches:      info.Branches,
		NonGit:        !info.IsGit,
		SubRepos:      subRels,
		RemoteHost:    info.RemoteHost,
		RemoteSlug:    info.RemoteSlug,
	}
	e.repos = append(e.repos, repo)
	e.persistLocked()
	e.mu.Unlock()

	e.publishEvent("repo.added", repo)
	return repo, nil
}

// Repos returns a copy of all registered repositories (excluding UI-only demo fixtures).
func (e *Engine) Repos() []Repo {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Repo, len(e.repos))
	for i, r := range e.repos {
		r.Branches = slices.Clone(r.Branches)
		r.SubRepos = slices.Clone(r.SubRepos)
		out[i] = r
	}
	return out
}

// SyncRepos mirrors the UI's repository projection onto the engine without
// writing to disk. Repos created by the Engine that the UI has not rendered yet
// are preserved until the UI mirrors or removes them.
func (e *Engine) SyncRepos(repos []Repo) {
	e.mu.Lock()
	if e.mirroredRepoIDs == nil {
		e.mirroredRepoIDs = map[string]bool{}
	}
	existing := make(map[string]Repo, len(e.repos))
	for _, r := range e.repos {
		existing[r.ID] = r
	}
	next := make([]Repo, 0, max(len(repos), len(e.repos)))
	seen := make(map[string]bool, len(repos))
	for _, r := range repos {
		seen[r.ID] = true
		e.mirroredRepoIDs[r.ID] = true
		r.Branches = slices.Clone(r.Branches)
		r.SubRepos = slices.Clone(r.SubRepos)
		if prev, ok := existing[r.ID]; ok {
			r.saved = prev.saved
		}
		next = append(next, r)
	}
	for _, prev := range e.repos {
		if seen[prev.ID] {
			continue
		}
		if !e.mirroredRepoIDs[prev.ID] {
			next = append(next, prev)
			continue
		}
		delete(e.mirroredRepoIDs, prev.ID)
	}
	e.repos = next
	e.mu.Unlock()
}

// SyncHostPrefs updates host-level preference fields in memory without writing
// to disk. Used during the staged desktop migration before Engine owns PrefsPath.
func (e *Engine) SyncHostPrefs(worktreeRoot string, runSetupScript bool, enabledAgents []string, defaultModels map[string]string, locale string) {
	e.mu.Lock()
	e.prefs.WorktreeRoot = worktreeRoot
	e.prefs.RunSetupScript = runSetupScript
	e.prefs.EnabledAgents = slices.Clone(enabledAgents)
	if defaultModels != nil {
		dm := make(map[string]string, len(defaultModels))
		for k, v := range defaultModels {
			dm[k] = v
		}
		e.prefs.DefaultModels = dm
	} else {
		e.prefs.DefaultModels = nil
	}
	if locale != "" {
		e.prefs.Locale = locale
	}
	e.mu.Unlock()
}

// SyncThreadMeta mirrors thread metadata (excluding messages/diffs/active runs)
// into memory without persisting. Existing active runs and messages are kept
// intact for threads already managed by the engine; Engine-owned Unread and
// active status transitions are never overwritten by a UI projection.
func (e *Engine) SyncThreadMeta(threads []Thread) {
	e.mu.Lock()
	if e.mirroredThreadIDs == nil {
		e.mirroredThreadIDs = map[string]bool{}
	}
	existing := make(map[string]*Thread, len(e.threads))
	for _, t := range e.threads {
		existing[t.ID] = t
	}
	next := make([]*Thread, 0, max(len(threads), len(e.threads)))
	seen := make(map[string]bool, len(threads))
	for _, in := range threads {
		seen[in.ID] = true
		e.mirroredThreadIDs[in.ID] = true
		if cur, ok := existing[in.ID]; ok {
			cur.RepoID = in.RepoID
			cur.RepoName = in.RepoName
			cur.Title = in.Title
			cur.CustomTitle = in.CustomTitle
			cur.customTitle = in.CustomTitle
			cur.Branch = in.Branch
			cur.BaseBranch = in.BaseBranch
			cur.WorktreePath = in.WorktreePath
			cur.Workspace = in.Workspace
			cur.Provider = in.Provider
			cur.Model = in.Model
			cur.ModelID = in.ModelID
			cur.Effort = in.Effort
			cur.ServiceTier = in.ServiceTier
			cur.serviceTier = in.ServiceTier
			cur.PermissionMode = in.PermissionMode
			cur.SessionID = in.SessionID
			cur.TUIStartedAt = in.TUIStartedAt
			cur.ForkPending = in.ForkPending
			cur.ContextWindowID = in.ContextWindowID
			cur.Goal = cloneSavedGoal(in.Goal)
			cur.AvailableCommands = slices.Clone(in.AvailableCommands)
			cur.CacheGeneration = in.CacheGeneration
			cur.ImportedDir = in.ImportedDir
			cur.HandoffSource = in.HandoffSource
			cur.HandoffGoal = in.HandoffGoal
			cur.Pinned = in.Pinned
			if e.activeRuns[in.ID] == nil {
				cur.Status = in.Status
			}
			cur.PRNumber = in.PRNumber
			cur.PRURL = in.PRURL
			cur.ReviewNotes = slices.Clone(in.ReviewNotes)
			cur.reviewNotes = slices.Clone(in.ReviewNotes)
			cur.ExternalSource = in.ExternalSource
			cur.ExternalID = in.ExternalID
			cur.ExternalUpdatedAt = in.ExternalUpdatedAt
			cur.ExternalMsgCount = in.ExternalMsgCount
			next = append(next, cur)
			continue
		}
		cp := in
		cp.customTitle = in.CustomTitle
		cp.serviceTier = in.ServiceTier
		cp.Goal = cloneSavedGoal(in.Goal)
		cp.AvailableCommands = slices.Clone(in.AvailableCommands)
		cp.ReviewNotes = slices.Clone(in.ReviewNotes)
		cp.reviewNotes = slices.Clone(in.ReviewNotes)
		next = append(next, &cp)
	}
	for _, prev := range e.threads {
		if seen[prev.ID] {
			continue
		}
		if !e.mirroredThreadIDs[prev.ID] {
			// Engine-created thread not yet rendered by the UI: keep it.
			next = append(next, prev)
			continue
		}
		// The UI mirrored this thread before and now removed it.
		delete(e.mirroredThreadIDs, prev.ID)
		e.prunePending = true
		delete(e.dirtyThreads, prev.ID)
	}
	e.threads = next
	e.mu.Unlock()
}

// Snapshot returns a consistent copy of all repos, threads, pending/recent approvals, and current event seq.
func (e *Engine) Snapshot() Snapshot {
	// WSL CLI discovery may need to start a distribution. Keep it outside the
	// engine lock so a snapshot cannot stall active turns and approvals.
	cliMap := agent.DetectCLIs()
	e.mu.RLock()
	defer e.mu.RUnlock()

	repos := slices.Clone(e.repos)
	threads := make([]Thread, 0, len(e.threads))
	for _, t := range e.threads {
		threads = append(threads, cloneThread(t, false))
	}
	approvals := make([]Approval, 0, len(e.approvals))
	for _, a := range e.approvals {
		if a.Decision == "" {
			approvals = append(approvals, *a)
		}
	}
	host := e.host
	if e.hostInfoFunc != nil {
		host = e.hostInfoFunc()
	}
	return Snapshot{
		Host:      host,
		Repos:     repos,
		Agents:    e.agentCatalogLocked(cliMap),
		Threads:   threads,
		Approvals: approvals,
		EventSeq:  e.bus.Seq(),
	}
}

// RefreshAllThreadDiffs concurrently scans git diffs for all threads with a
// worktree path so inbox +/- line counters are accurate immediately on launch.
func (e *Engine) RefreshAllThreadDiffs(ctx context.Context) {
	e.mu.RLock()
	ids := make([]string, 0, len(e.threads))
	for _, t := range e.threads {
		if strings.TrimSpace(t.WorktreePath) != "" {
			ids = append(ids, t.ID)
		}
	}
	e.mu.RUnlock()

	if len(ids) == 0 {
		return
	}

	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func(tid string) {
			defer wg.Done()
			defer func() { <-sem }()
			scanCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			_, _ = e.RefreshThreadDiffs(scanCtx, tid)
		}(id)
	}
	wg.Wait()
	e.publishEvent("workspace.updated", nil)
}

// ListDirectory lists subdirectories under dir (defaulting to the user's home
// ListDirectory lists visible subdirectories under dir (defaulting to the user's home
// directory) and marks which directories are Git repositories so mobile users
// can browse and pick any folder on the host Mac.
func ListDirectory(dir string) (DirListing, error) {
	target := strings.TrimSpace(dir)
	if target == "" || target == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return DirListing{}, err
		}
		target = home
	} else {
		target = expandHomeDir(target)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return DirListing{}, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return DirListing{}, err
	}

	var dirs []DirEntry
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(abs, name)
		isDir := ent.IsDir()
		if !isDir && ent.Type()&os.ModeSymlink != 0 {
			if st, statErr := os.Stat(full); statErr == nil && st.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		dirs = append(dirs, DirEntry{
			Name:      name,
			Path:      full,
			IsGitRepo: isGitDir(full),
		})
	}
	sort.Slice(dirs, func(i, j int) bool {
		if dirs[i].IsGitRepo != dirs[j].IsGitRepo {
			return dirs[i].IsGitRepo
		}
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})

	parent := filepath.Dir(abs)
	if parent == abs {
		parent = ""
	}
	return DirListing{
		CurrentPath: abs,
		ParentPath:  parent,
		IsGitRepo:   isGitDir(abs),
		Entries:     dirs,
	}, nil
}

// ListDirectory implements remote.WorkspaceBackend by delegating to core.ListDirectory.
func (e *Engine) ListDirectory(dir string) (DirListing, error) {
	return ListDirectory(dir)
}

func isGitDir(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

var agentDefs = []struct {
	id    agent.Provider
	name  string
	label string
}{
	{agent.ProviderClaude, "Claude", "Claude Code"},
	{agent.ProviderCodex, "Codex", "Codex CLI"},
	{agent.ProviderAntigravity, "Antigravity", "Antigravity"},
	{agent.ProviderOpenCode, "OpenCode", "OpenCode"},
	{agent.ProviderHermes, "Hermes", "Hermes"},
	{agent.ProviderZCode, "ZCode", "ZCode"},
	{agent.ProviderPi, "Pi", "Pi"},
	{agent.ProviderGrok, "Grok Build", "Grok Build"},
	{agent.ProviderMiMoCode, "MiMo Code", "MiMo Code"},
	{agent.ProviderKimi, "Kimi", "Kimi Code"},
	{agent.ProviderDSH, "DSH", "DeepSeek Harness"},
	{agent.ProviderDroid, "Droid", "Factory Droid"},
	{agent.ProviderOhMyPi, "Oh My Pi", "Oh My Pi"},
	{agent.ProviderCodeBuddy, "CodeBuddy", "CodeBuddy"},
	{agent.ProviderCursor, "Cursor Agent", "Cursor Agent"},
	{agent.ProviderCopilot, "GitHub Copilot CLI", "GitHub Copilot CLI"},
	{agent.ProviderQwen, "Qwen Code", "Qwen Code"},
	{agent.ProviderKiro, "Kiro", "Kiro"},
	{agent.ProviderCline, "Cline", "Cline"},
}

func agentDisplayLabel(p agent.Provider) string {
	for _, d := range agentDefs {
		if d.id == p {
			return d.label
		}
	}
	return ""
}

func (e *Engine) agentCatalogLocked(cliMap map[agent.Provider]agent.CLIStatus) []AgentInfo {
	enabledSet := map[string]bool{}
	for _, id := range e.prefs.EnabledAgents {
		enabledSet[strings.ToLower(strings.TrimSpace(id))] = true
	}
	out := make([]AgentInfo, 0, len(agentDefs))
	for _, d := range agentDefs {
		idStr := string(d.id)
		enabled := len(enabledSet) == 0 || enabledSet[idStr]
		installed := cliMap[d.id].Installed
		defModel := ""
		if e.prefs.DefaultModels != nil {
			defModel = e.prefs.DefaultModels[idStr]
		}
		out = append(out, AgentInfo{
			ID:           idStr,
			Name:         d.name,
			Label:        d.label,
			Enabled:      enabled,
			Installed:    installed,
			DefaultModel: defModel,
			Models:       ConvertAgentModels(agent.DefaultModels(d.id)),
			Permissions:  ConvertPermissionChoices(d.id, func(key string) string { return i18n.T(e.prefs.Locale, key) }),
		})
	}
	return out
}

// ConvertPermissionChoices uses the same choices as the desktop composer.
func ConvertPermissionChoices(provider agent.Provider, translate func(string) string) []PermissionOption {
	return ConvertPermissions(agent.PermissionChoices(provider), translate)
}

func ConvertPermissions(choices []agent.PermissionOption, translate func(string) string) []PermissionOption {
	out := make([]PermissionOption, 0, len(choices))
	for _, choice := range choices {
		label := choice.Label
		if choice.LabelKey != "" {
			label = translate(choice.LabelKey)
		}
		out = append(out, PermissionOption{ID: choice.ID, Label: label})
	}
	return out
}

// ThreadByID returns a full copy of thread id including full message transcript and diff metadata.
func (e *Engine) ThreadByID(id string) (Thread, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.threads {
		if t.ID == id {
			snapshot := cloneThread(t, true)
			if e.activeRuns[id] == nil {
				if message, ok := textQuestionMessage(t); ok {
					presentMessage(&message)
					snapshot.Messages[len(snapshot.Messages)-1] = message
				}
			}
			return snapshot, nil
		}
	}
	return Thread{}, ErrThreadNotFound
}

// CreateThread creates a new task thread (with an isolated Git worktree when requested),
// persists it, and launches the initial agent turn when Prompt is non-empty.
func (e *Engine) CreateThread(ctx context.Context, in CreateThreadInput) (Thread, error) {
	provider := NormalizeProvider(in.Provider)
	workspaceMode := strings.TrimSpace(in.WorkspaceMode)
	if workspaceMode == "" {
		workspaceMode = "worktree"
	}

	var targetRepo *Repo
	customPath := strings.TrimSpace(in.RepoPath)
	if workspaceMode != "quick" && customPath != "" {
		expanded := expandHomeDir(customPath)
		if reg, err := e.RegisterRepo(ctx, expanded); err == nil {
			targetRepo = &reg
		} else {
			// Allow launching directly in a non-git folder in main mode.
			abs, absErr := filepath.Abs(expanded)
			if absErr == nil {
				targetRepo = &Repo{
					Name:       filepath.Base(abs),
					Path:       abs,
					BaseBranch: "main",
				}
				workspaceMode = "main"
			}
		}
	}

	e.mu.RLock()
	if targetRepo == nil && workspaceMode != "quick" && in.RepoName != "" {
		for i := range e.repos {
			if e.repos[i].Name == in.RepoName || e.repos[i].ID == in.RepoName || filepath.Base(e.repos[i].Path) == in.RepoName {
				r := e.repos[i]
				targetRepo = &r
				break
			}
		}
	}
	wtRoot := e.prefs.WorktreeRoot
	runSetup := e.prefs.RunSetupScript
	e.mu.RUnlock()

	if targetRepo == nil && workspaceMode != "quick" && in.RepoName != "" {
		return Thread{}, ErrRepoNotFound
	}

	if targetRepo != nil && targetRepo.NonGit && workspaceMode == "worktree" {
		// Non-Git and multi-repo parent folders cannot create Git worktrees; run directly in the directory.
		workspaceMode = "main"
	}

	baseBranch := strings.TrimSpace(in.BaseBranch)
	if baseBranch == "" && targetRepo != nil {
		baseBranch = targetRepo.BaseBranch
	}
	if baseBranch == "" && (targetRepo == nil || !targetRepo.NonGit) {
		baseBranch = "main"
	}

	prompt := strings.TrimSpace(in.Prompt)
	title := strings.Join(strings.Fields(prompt), " ")
	if title == "" {
		title = "新会话"
	}
	if rs := []rune(title); len(rs) > 42 {
		title = string(rs[:42])
	}

	branch := baseBranch
	worktreePath := ""
	repoID := ""
	repoName := in.RepoName

	if targetRepo != nil {
		repoID = targetRepo.ID
		repoName = targetRepo.Name
		if workspaceMode == "existing" && strings.TrimSpace(in.WorktreePath) != "" {
			wtPath := expandHomeDir(strings.TrimSpace(in.WorktreePath))
			info, err := git.InspectRepo(ctx, wtPath)
			if err != nil {
				return Thread{}, fmt.Errorf("inspect existing worktree: %w", err)
			}
			worktreePath = info.Root
			if info.CurrentBranch != "" {
				branch = info.CurrentBranch
			}
			workspaceMode = "worktree"
		} else if workspaceMode == "worktree" {
			slug := shortSlug(title)
			if slug == "" {
				slug = randomHex(3)
			}
			desiredBranch := "feat/" + slug
			desiredPath := filepath.Join(expandHomeDir(wtRoot), filepath.Base(targetRepo.Path), slug)
			actualBranch, actualPath, _, err := git.CreateWorktree(ctx, targetRepo.Path, desiredPath, desiredBranch, baseBranch, runSetup)
			if err != nil {
				return Thread{}, fmt.Errorf("create worktree: %w", err)
			}
			worktreePath = actualPath
			branch = actualBranch
		} else {
			worktreePath = targetRepo.Path
		}
	}

	modelLabel := strings.TrimSpace(in.Model)
	modelID := ""
	if in.ModelID != nil {
		modelID = strings.TrimSpace(*in.ModelID)
		modelLabel = strings.TrimSpace(in.ModelLabel)
		if modelLabel == "" {
			modelLabel = modelID
		}
	}

	serviceTier := ""
	if in.ServiceTier != nil {
		serviceTier = strings.TrimSpace(*in.ServiceTier)
	}
	th := &Thread{
		ID:             "th-" + randomHex(4),
		RepoID:         repoID,
		RepoName:       repoName,
		Title:          title,
		Snippet:        "已创建工作区，准备启动…",
		Branch:         branch,
		BaseBranch:     baseBranch,
		WorktreePath:   worktreePath,
		Workspace:      workspaceMode,
		Provider:       string(provider),
		Model:          modelLabel,
		ModelID:        modelID,
		Effort:         strings.TrimSpace(in.Effort),
		ServiceTier:    serviceTier,
		serviceTier:    serviceTier,
		PermissionMode: agent.DefaultPermissionMode(provider),
		Status:         "ready",
		UpdatedAt:      time.Now().UTC(),
	}

	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		th.PermissionMode = agent.NormalizePermissionMode(provider, ParsePermissionMode(raw))
	}

	e.mu.Lock()
	e.threads = append([]*Thread{th}, e.threads...)
	e.persistLocked()
	created := cloneThread(th, true)
	e.mu.Unlock()

	e.publishEvent("thread.created", created)

	if prompt != "" {
		if _, err := e.SendMessage(ctx, th.ID, SendMessageInput{Text: prompt}); err != nil {
			return created, err
		}
		return e.ThreadByID(th.ID)
	}
	return created, nil
}

// SendMessage appends a user turn and starts a streaming agent run in the background.
func (e *Engine) SendMessage(ctx context.Context, threadID string, in SendMessageInput) (Message, error) {
	return e.sendMessage(ctx, threadID, in, "", AnswerQuestionInput{})
}

func (e *Engine) sendMessage(ctx context.Context, threadID string, in SendMessageInput, questionID string, answer AnswerQuestionInput) (Message, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" && questionID == "" && len(in.Attachments) == 0 && len(in.LocalAttachments) == 0 {
		return Message{}, errors.New("message text is required")
	}

	root := AttachmentCacheDir()
	e.mu.RLock()
	if e.attachmentCacheDir != "" {
		root = e.attachmentCacheDir
	} else if e.prefsPath != "" {
		root = filepath.Join(filepath.Dir(e.prefsPath), "attachments")
	}
	e.mu.RUnlock()
	var (
		attachments []StagedAttachment
		cleanup     = func() {}
		err         error
	)
	if len(in.LocalAttachments) > 0 {
		attachments = append(attachments, in.LocalAttachments...)
	}
	if len(in.Attachments) > 0 {
		staged, stagedCleanup, stageErr := StageAttachments(root, in.Attachments)
		if stageErr != nil {
			return Message{}, stageErr
		}
		attachments = append(attachments, staged...)
		prevCleanup := cleanup
		cleanup = func() {
			prevCleanup()
			if stagedCleanup != nil {
				stagedCleanup()
			}
		}
	}
	accepted := false
	defer func() {
		if !accepted {
			cleanup()
		}
	}()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Message{}, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
		e.mu.Unlock()
		return Message{}, ErrWorktreeBusy
	}
	resolvedQuestion := false
	if isAsyncQuestionID(questionID) && len(th.Messages) > 0 {
		answered := false
		for mi := len(th.Messages) - 1; mi >= 0; mi-- {
			t, qErr := th.Messages[mi].takeAsyncAnswer(questionID, answer)
			if qErr == ErrQuestionClosed {
				continue
			}
			text, err = t, qErr
			answered = true
			break
		}
		if !answered {
			err = ErrQuestionClosed
		}
		if err != nil {
			e.mu.Unlock()
			return Message{}, err
		}
		if answer.Cancel {
			e.mu.Unlock()
			e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
			return Message{}, nil
		}
		resolvedQuestion = true
		in.Text = text
	} else if questionID != "" {
		message, ok := textQuestionMessage(th)
		if !ok || e.activeRuns[threadID] != nil || message.Questions[0].ID != questionID {
			e.mu.Unlock()
			return Message{}, ErrQuestionClosed
		}
		question := message.Questions[0]
		if !answer.Validate(question.Items, false) {
			e.mu.Unlock()
			return Message{}, ErrQuestionAnswer
		}
		text = agent.FormatQuestionReply(question.Items, answer.Answers, e.localizeLocked("chat.questionOther"))
		resolvedQuestion = true
	} else if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
		e.mu.Unlock()
		return Message{}, ErrQuestionPending
	}

	attachedSummary := strings.TrimSpace(in.AttachedSummary)
	if attachedSummary == "" && len(attachments) > 0 {
		names := make([]string, 0, len(attachments))
		for _, a := range attachments {
			if a.Name != "" {
				names = append(names, a.Name)
			}
		}
		attachedSummary = strings.Join(names, ", ")
	}
	userMsg := Message{
		ID:              "msg-" + randomHex(4),
		Role:            "user",
		Text:            text,
		AttachedSummary: attachedSummary,
		PermissionMode:  ParsePermissionMode(in.PermissionMode),
	}
	if strings.TrimSpace(in.PermissionMode) != "" {
		userMsg.PermissionMode = agent.NormalizePermissionMode(NormalizeProvider(th.Provider), userMsg.PermissionMode)
	} else {
		userMsg.PermissionMode = ""
	}
	if in.Handoff != nil {
		userMsg.HandoffFrom = in.Handoff.From
		userMsg.HandoffTo = in.Handoff.To
	}
	for _, attachment := range attachments {
		if attachment.IsImage {
			userMsg.ImageFiles = append(userMsg.ImageFiles, attachment.Path)
		} else if attachment.Path != "" {
			userMsg.AttachmentFiles = append(userMsg.AttachmentFiles, attachment.Path)
		}
	}
	// Keep only staged paths in the queue so accepted uploads survive the request.
	accepted = true
	in.Attachments = nil
	if th.Unread {
		th.Unread = false
		e.persistLocked()
	}
	if e.activeRuns[threadID] != nil || th.Status == "running" {
		in.QuotedFiles = slices.Clone(in.QuotedFiles)
		th.queue = append(th.queue, queuedMessage{message: userMsg, input: in, attachments: attachments})
		e.persistLocked()
		e.mu.Unlock()
		if resolvedQuestion {
			e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
		}
		e.publishEvent("thread.queue", map[string]string{"thread_id": threadID})
		return userMsg, nil
	}
	return userMsg, e.startTurnLocked(ctx, th, userMsg, in, attachments, resolvedQuestion)
}

// startTurnLocked reserves the turn before releasing e.mu so concurrent sends queue behind it.
func (e *Engine) startTurnLocked(ctx context.Context, th *Thread, userMsg Message, in SendMessageInput, attachments []StagedAttachment, resolvedQuestion bool) error {
	if e.runner == nil && e.journal == nil {
		e.mu.Unlock()
		if resolvedQuestion {
			e.publishEvent("question.resolved", map[string]string{"thread_id": th.ID})
		}
		return errors.New("agent CLI is unavailable")
	}
	threadID := th.ID
	assistantID := "msg-" + randomHex(4)
	assistantMsg := Message{
		ID:          assistantID,
		Role:        "assistant",
		IsStreaming: true,
	}
	// Optional questions stay actionable only on the latest reply.
	if n := len(th.Messages); n > 0 {
		th.Messages[n-1].Questions = nil
	}
	th.Messages = append(th.Messages, userMsg, assistantMsg)
	th.Status = "running"
	th.Snippet = "工作中…"
	th.UpdatedAt = time.Now().UTC()

	provider := NormalizeProvider(th.Provider)
	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		th.PermissionMode = agent.NormalizePermissionMode(provider, ParsePermissionMode(raw))
	}
	forkSession := th.ForkPending && strings.TrimSpace(th.SessionID) != ""
	if forkSession {
		th.ForkPending = false
	}
	req := e.buildTurnRequest(th, userMsg, in, attachments, forkSession)
	// Register the turn before Start, which may block or emit events synchronously.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	run := &activeRun{
		messageID: assistantID, cancel: cancel, startedAt: th.UpdatedAt,
		input: in, userMsg: userMsg, attachments: attachments, forkSession: forkSession,
	}
	if e.journal != nil {
		req.HookURL = ""
		run.journal = newJournalRun(req, run.startedAt)
	}
	runner := e.runner
	beforeTurn := e.beforeTurn
	e.activeRuns[threadID] = run
	e.bgWG.Add(1)

	if err := e.persistThreadMessagesLocked(th); err != nil && run.journal != nil {
		delete(e.activeRuns, threadID)
		th.Messages = th.Messages[:len(th.Messages)-2]
		th.Status = "ready"
		e.mu.Unlock()
		cancel()
		e.bgWG.Done()
		return err
	}
	e.persistLocked()
	e.mu.Unlock()

	if resolvedQuestion {
		e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
	}
	e.publishEvent("message.added", map[string]any{
		"thread_id": threadID,
		"message":   userMsg,
	})
	e.publishEvent("thread.status", map[string]any{
		"thread_id": threadID,
		"status":    "running",
		"snippet":   "工作中…",
	})

	if run.journal != nil {
		if hook := e.onTurnStart; hook != nil {
			hook(threadID, assistantID, cloneRunRequest(req))
		}
		if err := e.journal.Submit(runCtx, run.journal.ID, req); err != nil {
			e.applyAgentEvent(threadID, assistantID, agent.Event{Kind: agent.EventError, Err: err.Error()})
			e.finishTurn(threadID, run)
			cancel()
			e.bgWG.Done()
			return err
		}
		e.watchJournal(runCtx, threadID, run)
		return nil
	}
	launch := func(req agent.RunRequest) error {
		if beforeTurn != nil {
			preview := cloneRunRequest(req)
			after := beforeTurn(runCtx, threadID, &preview)
			if after != nil {
				e.mu.Lock()
				if e.activeRuns[threadID] == run {
					run.afterTurn = after
				}
				e.mu.Unlock()
			}
			if runCtx.Err() != nil {
				e.finishTurn(threadID, run)
				cancel()
				e.bgWG.Done()
				return runCtx.Err()
			}
			// Rebuild after side-effect hooks (for example TUI close) so the
			// Engine remains the only owner of request decoration.
			e.mu.RLock()
			if cur := e.findThreadLocked(threadID); cur != nil {
				req = e.buildTurnRequest(cur, run.userMsg, run.input, run.attachments, run.forkSession)
			}
			e.mu.RUnlock()
		}
		if hook := e.onTurnStart; hook != nil && runCtx.Err() == nil {
			hook(threadID, assistantID, cloneRunRequest(req))
		}
		handle, err := runner.Start(runCtx, req, func(ev agent.Event) {
			e.mu.RLock()
			messageID := ""
			if cur := e.activeRuns[threadID]; cur == run {
				messageID = cur.messageID
			}
			e.mu.RUnlock()
			if messageID != "" {
				e.applyAgentEvent(threadID, messageID, ev)
			}
		})
		if err != nil {
			defer e.bgWG.Done()
			defer cancel()
			if forkSession {
				e.mu.Lock()
				if cur := e.findThreadLocked(threadID); cur != nil && e.activeRuns[threadID] == run {
					cur.ForkPending = true
				}
				e.mu.Unlock()
			}
			e.applyAgentEvent(threadID, assistantID, agent.Event{Kind: agent.EventError, Err: err.Error()})
			e.finishTurn(threadID, run)
			return err
		}

		e.mu.Lock()
		stillActive := e.activeRuns[threadID] == run
		if stillActive {
			run.handle = handle
		}
		e.mu.Unlock()
		if !stillActive {
			handle.Cancel()
		}

		go func() {
			defer e.bgWG.Done()
			defer cancel()
			<-handle.Done()
			e.finishTurn(threadID, run)
		}()
		return nil
	}
	if beforeTurn != nil {
		go func() { _ = launch(req) }()
		return nil
	}
	return launch(req)
}

// SyncThreadMessages replaces message history for threadID when the engine does
// not own an active run for that thread. A non-nil empty slice clears the
// transcript (for example after editing away the only turn).
func (e *Engine) SyncThreadMessages(threadID string, msgs []Message) {
	if msgs == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	th := e.findThreadLocked(threadID)
	if th == nil || e.activeRuns[threadID] != nil {
		return
	}
	before := e.savedThreadMessagesLocked(th)
	next := make([]Message, len(msgs))
	copy(next, msgs)
	th.Messages = next
	if !reflect.DeepEqual(before, e.savedThreadMessagesLocked(th)) {
		e.markThreadDirtyLocked(threadID)
	}
}

// MirrorThreadMessages overlays a UI projection onto Engine-owned messages
// without dropping newer Engine turns that the UI has not rendered yet. While
// an active run exists only persisted host sidecars are merged; idle threads
// preserve missing Engine tail messages and streaming-prefix advances.
func (e *Engine) MirrorThreadMessages(threadID string, msgs []Message) {
	if len(msgs) == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		return
	}
	before := e.savedThreadMessagesLocked(th)
	if e.activeRuns[threadID] != nil {
		e.mergeActiveMessageMetadataLocked(th, msgs)
	} else {
		th.Messages = mergeMirroredMessages(th.Messages, msgs)
	}
	if !reflect.DeepEqual(before, e.savedThreadMessagesLocked(th)) {
		e.markThreadDirtyLocked(threadID)
	}
}

// mergeMirroredMessages overlays a desktop projection onto Engine-owned
// messages without dropping newer Engine turns/text that the UI has not yet
// rendered. UI-sidecar mutations still win for matching IDs.
func mergeMirroredMessages(existing, incoming []Message) []Message {
	if len(existing) == 0 {
		next := make([]Message, len(incoming))
		copy(next, incoming)
		return next
	}
	byID := make(map[string]Message, len(existing))
	for _, m := range existing {
		if m.ID != "" {
			byID[m.ID] = m
		}
	}
	used := make(map[string]bool, len(incoming))
	merged := make([]Message, 0, max(len(incoming), len(existing)))
	appendedMissing := false
	appendMissing := func() {
		if appendedMissing {
			return
		}
		appendedMissing = true
		for _, prev := range existing {
			if prev.ID != "" && !used[prev.ID] {
				merged = append(merged, prev)
			}
		}
	}
	for _, in := range incoming {
		prev, ok := byID[in.ID]
		if !ok {
			if in.ID != "" {
				used[in.ID] = true
			}
			// A new UI/TUI message may follow Engine-owned turns that the UI has
			// not rendered yet; keep those Engine turns before the local tail.
			appendMissing()
			merged = append(merged, in)
			continue
		}
		used[in.ID] = true
		m := in
		if !prev.IsStreaming {
			m.IsStreaming = false
		}
		if m.Outcome == "" {
			m.Outcome = prev.Outcome
		}
		if m.WorkDuration == "" {
			m.WorkDuration = prev.WorkDuration
		}
		if !m.AutoHandoff {
			m.AutoHandoff = prev.AutoHandoff
		}
		if strings.TrimSpace(m.Text) == "" && strings.TrimSpace(prev.Text) != "" {
			m.Text = prev.Text
		} else if m.Role == "assistant" && len(prev.Text) > len(m.Text) && strings.HasPrefix(prev.Text, m.Text) {
			// A streaming reply may have advanced past an unrendered UI frame.
			m.Text = prev.Text
		}
		if len(m.ReasoningSteps) == 0 && m.ReasoningDuration == "" {
			m.ReasoningSteps = slices.Clone(prev.ReasoningSteps)
			m.ReasoningDuration = prev.ReasoningDuration
		}
		if len(m.Tools) == 0 && len(prev.Tools) > 0 {
			m.Tools = slices.Clone(prev.Tools)
		} else if len(m.Tools) > 0 && len(prev.Tools) > 0 {
			m.Tools = mergeMirroredTools(prev.Tools, m.Tools)
		}
		if len(m.PlanSteps) == 0 {
			m.PlanSteps = slices.Clone(prev.PlanSteps)
		}
		if len(m.ChangedFiles) == 0 {
			m.ChangedFiles = slices.Clone(prev.ChangedFiles)
		}
		if len(m.CI) == 0 {
			m.CI = slices.Clone(prev.CI)
		}
		if len(m.Approvals) == 0 {
			m.Approvals = append([]config.SavedApproval(nil), prev.Approvals...)
		}
		if len(m.SavedQuestions) == 0 {
			m.SavedQuestions = slices.Clone(prev.SavedQuestions)
		}
		if len(m.Questions) == 0 && len(prev.Questions) > 0 {
			m.Questions = slices.Clone(prev.Questions)
		}
		if m.CreatedPR == nil && prev.CreatedPR != nil {
			pr := *prev.CreatedPR
			m.CreatedPR = &pr
		}
		if m.Usage == nil && prev.Usage != nil {
			usage := *prev.Usage
			m.Usage = &usage
		}
		merged = append(merged, m)
	}
	appendMissing()
	return merged
}

func (e *Engine) mergeActiveMessageMetadataLocked(th *Thread, msgs []Message) {
	byID := make(map[string]Message, len(msgs))
	for _, m := range msgs {
		if m.ID != "" {
			byID[m.ID] = m
		}
	}
	for i := range th.Messages {
		m := &th.Messages[i]
		in, ok := byID[m.ID]
		if !ok {
			continue
		}
		m.AutoHandoff = in.AutoHandoff
		m.Outcome = in.Outcome
		m.WorkDuration = in.WorkDuration
		m.Approvals = append([]config.SavedApproval(nil), in.Approvals...)
		m.CI = append([]config.SavedCI(nil), in.CI...)
		m.ChangedFiles = append([]DiffFile(nil), in.ChangedFiles...)
		m.SavedQuestions = append([]byte(nil), in.SavedQuestions...)
		if in.CreatedPR != nil {
			pr := *in.CreatedPR
			m.CreatedPR = &pr
		}
		if in.BackgroundRun != nil {
			run := *in.BackgroundRun
			m.BackgroundRun = &run
		}
		if len(in.Tools) > 0 {
			tools := make(map[string]ToolCall, len(in.Tools))
			for _, tl := range in.Tools {
				if tl.ID != "" {
					tools[tl.ID] = tl
				}
			}
			for j := range m.Tools {
				src, ok := tools[m.Tools[j].ID]
				if !ok {
					continue
				}
				m.Tools[j].Target = src.Target
				m.Tools[j].Summary = src.Summary
				m.Tools[j].Approval = src.Approval
				m.Tools[j].Images = append([]string(nil), src.Images...)
				if src.ExitCode != nil {
					code := *src.ExitCode
					m.Tools[j].ExitCode = &code
				}
			}
		}
	}
}

// SyncThreadQueue mirrors queued message IDs/text for threadID without
// persisting to disk. Active engine-owned queues are left untouched unless
// explicitly updated through UpdateQueue.
func (e *Engine) SyncThreadQueue(threadID string, msgs []Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	th := e.findThreadLocked(threadID)
	if th == nil || e.activeRuns[threadID] != nil {
		return
	}
	next := make([]queuedMessage, 0, len(msgs))
	for _, m := range msgs {
		next = append(next, queuedMessage{
			message:     m,
			input:       SendMessageInput{Text: m.Text, QuotedFiles: slices.Clone(m.QuotedFiles), PermissionMode: string(m.PermissionMode), AttachedSummary: m.AttachedSummary},
			attachments: slices.Clone(m.StagedAttachments),
		})
	}
	th.queue = next
}

// HasActiveRun reports whether threadID currently has an active turn owned by this engine.
func (e *Engine) HasActiveRun(threadID string) bool {
	e.mu.RLock()
	_, ok := e.activeRuns[threadID]
	e.mu.RUnlock()
	return ok
}

// CancelThread terminates an active background agent run on threadID.
func (e *Engine) CancelThread(threadID string) error {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	run := e.activeRuns[threadID]
	messageID := ""
	if run != nil {
		messageID = run.messageID
	}
	delete(e.activeRuns, threadID)
	th.Status = "ready"
	th.Snippet = "已取消运行"
	th.Tasks = nil
	th.UpdatedAt = time.Now().UTC()
	if len(th.Messages) > 0 {
		message := &th.Messages[len(th.Messages)-1]
		message.IsStreaming = false
		cancelPendingQuestions(message.Questions)
		message.Questions = nil
	}
	e.persistThreadMessagesLocked(th)
	e.persistLocked()
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	stopped := cloneThread(th, false)
	e.mu.Unlock()

	run.stop()
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.status", map[string]any{
		"thread_id": threadID,
		"status":    "ready",
		"snippet":   "已取消运行",
	})
	e.publishEvent("thread.finished", map[string]any{
		"thread_id": threadID,
		"status":    "ready",
		"snippet":   "已取消运行",
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(stopped, runCount, pendCount)
	}
	if messageID != "" && e.onTurnFinish != nil {
		e.onTurnFinish(threadID, messageID, agent.TurnCancelled)
	}
	return nil
}

// UpdateThread updates thread metadata, model/effort, permission mode, pin state,
// custom title, or shared unread state.
func (e *Engine) UpdateThread(ctx context.Context, threadID string, in UpdateThreadInput) (Thread, error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	metaOnly := false
	if in.Unread != nil {
		th.Unread = *in.Unread
		metaOnly = true
	}
	if in.Pinned != nil {
		th.Pinned = *in.Pinned
		metaOnly = true
	}
	if in.CustomTitle != nil {
		th.customTitle = strings.TrimSpace(*in.CustomTitle)
		th.CustomTitle = th.customTitle
		metaOnly = true
	}
	if in.PermissionMode != nil {
		provider := NormalizeProvider(th.Provider)
		th.PermissionMode = agent.NormalizePermissionMode(provider, ParsePermissionMode(*in.PermissionMode))
		metaOnly = true
	}
	if in.ServiceTier != nil {
		metaOnly = true
	}
	if !metaOnly || in.ModelID != "" || in.ModelLabel != "" || in.Effort != "" {
		if th.ModelID != strings.TrimSpace(in.ModelID) {
			th.serviceTier = ""
			th.ServiceTier = ""
		}
		th.ModelID = strings.TrimSpace(in.ModelID)
		if lbl := strings.TrimSpace(in.ModelLabel); lbl != "" {
			th.Model = lbl
		} else if th.ModelID != "" {
			th.Model = th.ModelID
		} else if def := agentDisplayLabel(NormalizeProvider(th.Provider)); def != "" {
			th.Model = def
		}
		th.Effort = strings.TrimSpace(in.Effort)
	}
	if in.ServiceTier != nil {
		tier := strings.TrimSpace(*in.ServiceTier)
		th.serviceTier = tier
		th.ServiceTier = tier
	}
	if !metaOnly || in.CustomTitle != nil || in.PermissionMode != nil || in.ServiceTier != nil {
		th.UpdatedAt = time.Now().UTC()
	}
	e.persistLocked()
	updated := cloneThread(th, true)
	e.mu.Unlock()

	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return updated, nil
}

func canonicalWorktreePath(p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	// Resolve symlinks (e.g. macOS /var -> /private/var) so paths returned by
	// git.CreateWorktree and git rev-parse compare equal.
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

// DeleteThread deletes threadID from the workspace and removes its persisted
// transcript file (and optionally its isolated Git worktree when removeWorktree is true).
func (e *Engine) DeleteThread(ctx context.Context, threadID string, removeWorktree, discardIgnored bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	path := canonicalWorktreePath(th.WorktreePath)
	if e.removingWorktrees[path] {
		e.mu.Unlock()
		return ErrWorktreeBusy
	}
	removeIDs := map[string]bool{threadID: true}
	if removeWorktree && (th.Workspace == "" || th.Workspace == "worktree") {
		var repoPath string
		base := th.BaseBranch
		for _, r := range e.repos {
			if r.ID == th.RepoID {
				repoPath = r.Path
				base = firstNonEmptyStr(base, r.BaseBranch)
				break
			}
		}
		if repoPath == "" || th.WorktreePath == "" {
			e.mu.Unlock()
			return ErrInvalidFilePath
		}
		for _, other := range e.threads {
			if other.RepoID == th.RepoID && canonicalWorktreePath(other.WorktreePath) == path && (other.Workspace == "" || other.Workspace == "worktree") {
				if e.activeRuns[other.ID] != nil {
					e.mu.Unlock()
					return ErrWorktreeBusy
				}
				removeIDs[other.ID] = true
			}
		}
		if e.removingWorktrees == nil {
			e.removingWorktrees = make(map[string]bool)
		}
		e.removingWorktrees[path] = true
		e.mu.Unlock()
		// A disconnected client must not interrupt Git between removing the
		// checkout and the engine reconciling its saved sessions.
		remove := git.RemoveWorktree
		if discardIgnored {
			remove = git.RemoveWorktreeIncludingIgnored
		}
		_, err := remove(context.WithoutCancel(ctx), repoPath, path, base)
		e.mu.Lock()
		delete(e.removingWorktrees, path)
		if err != nil {
			e.mu.Unlock()
			return err
		}
	}
	run := e.activeRuns[threadID]
	delete(e.activeRuns, threadID)
	e.threads = slices.DeleteFunc(e.threads, func(t *Thread) bool { return removeIDs[t.ID] })
	e.prunePending = true
	for id := range removeIDs {
		delete(e.dirtyThreads, id)
	}
	e.persistLocked()
	e.mu.Unlock()

	if run != nil {
		run.stop()
	}
	deletedIDs := make([]string, 0, len(removeIDs))
	for id := range removeIDs {
		deletedIDs = append(deletedIDs, id)
	}
	slices.Sort(deletedIDs)
	e.publishEvent("workspace.updated", map[string]any{
		"deleted_thread_id":  threadID,
		"deleted_thread_ids": deletedIDs,
	})
	return nil
}

// ConvertAgentModels maps internal/agent.ModelChoice entries to mobile-friendly ModelOption DTOs.
func ConvertAgentModels(choices []agent.ModelChoice) []ModelOption {
	out := make([]ModelOption, 0, len(choices))
	for _, ch := range choices {
		var efforts []string
		for _, ef := range ch.Efforts {
			if ef.Level != "" {
				efforts = append(efforts, ef.Level)
			}
		}
		out = append(out, ModelOption{
			ID:            ch.ID,
			Label:         ch.Label,
			DefaultEffort: ch.DefaultEffort,
			Efforts:       efforts,
		})
	}
	return out
}

// ResolveApproval answers an open PreToolUse hook or interactive runner approval gate.
func (e *Engine) ResolveApproval(approvalID, decision string) (Approval, error) {
	norm := normalizeDecision(decision)
	agentDec := agent.ApprovalAllowOnce
	approvedBool := true
	switch norm {
	case "always_allowed":
		agentDec = agent.ApprovalAllowAlways
	case "denied":
		agentDec = agent.ApprovalDeny
		approvedBool = false
	}

	e.mu.Lock()
	var target *Approval
	for _, a := range e.approvals {
		if a.ID == approvalID || (a.HookApprovalID != "" && a.HookApprovalID == approvalID) {
			target = a
			break
		}
	}
	if target == nil {
		e.mu.Unlock()
		return Approval{}, ErrApprovalNotFound
	}
	if target.Decision != "" {
		e.mu.Unlock()
		return Approval{}, ErrApprovalResolved
	}
	target.Decision = norm
	threadID := target.ThreadID
	hookID := target.HookApprovalID
	if hookID == "" {
		hookID = approvalID
	}
	var handle *agent.RunHandle
	if run := e.activeRuns[threadID]; run != nil {
		handle = run.handle
	}
	hs := e.hookServer
	resolved := *target

	if th := e.findThreadLocked(threadID); th != nil {
		if approvedBool {
			th.Status = "running"
			th.Snippet = "已允许执行，Agent 继续运行中…"
		} else {
			th.Status = "ready"
			th.Snippet = "命令已拒绝，等待进一步指示"
		}
		th.UpdatedAt = time.Now().UTC()
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	thSnap := e.findThreadSnapshotLocked(threadID)
	e.mu.Unlock()

	// Deliver decision to interactive runner first, then loopback hook server.
	if handle == nil || !handle.ResolveApproval(approvalID, agentDec) {
		if hs != nil {
			hs.ResolveApproval(hookID, approvedBool)
		}
	}

	e.deltas.flushThread(threadID)
	e.publishEvent("approval.resolved", resolved)
	if thSnap != nil {
		e.publishEvent("thread.status", map[string]any{
			"thread_id": thSnap.ID,
			"status":    thSnap.Status,
			"snippet":   thSnap.Snippet,
		})
		if notifier != nil {
			notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
		}
	}
	return resolved, nil
}

// ThreadFileDiff computes live Git changes for threadID and returns the single
// structured DiffFile matching relPath (rejecting path traversal attempts).
func (e *Engine) ThreadFileDiff(ctx context.Context, threadID, relPath string) (DiffFile, error) {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") || strings.HasPrefix(cleaned, "/") {
		return DiffFile{}, ErrInvalidFilePath
	}
	diffs, err := e.RefreshThreadDiffs(ctx, threadID)
	if err != nil {
		return DiffFile{}, err
	}
	for _, d := range diffs {
		if filepath.ToSlash(filepath.Clean(d.Path)) == cleaned {
			return d, nil
		}
	}
	return DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

// RefreshThreadDiffs inspects live git status/diff in threadID's worktree.
func (e *Engine) RefreshThreadDiffs(ctx context.Context, threadID string) ([]DiffFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return nil, ErrThreadNotFound
	}
	wtPath := expandHomeDir(th.WorktreePath)
	baseBranch := th.BaseBranch
	isQuick := th.Workspace == "quick"
	var nonGit bool
	var subRepos []string
	for i := range e.repos {
		if e.repos[i].ID == th.RepoID || (th.RepoID != "" && e.repos[i].Name == th.RepoID) {
			nonGit = e.repos[i].NonGit
			subRepos = slices.Clone(e.repos[i].SubRepos)
			break
		}
	}
	throttle := e.diffThrottle
	diffObs := e.diffObserver
	e.mu.RUnlock()

	if isQuick || strings.TrimSpace(wtPath) == "" {
		return []DiffFile{}, nil
	}
	if nonGit && len(subRepos) == 0 {
		return []DiffFile{}, nil
	}

	if throttle != nil {
		release, err := throttle(ctx)
		if err != nil {
			return nil, err
		}
		if release != nil {
			defer release()
		}
	}

	var (
		changes []git.FileChange
		err     error
	)
	if nonGit {
		changes, err = git.MultiRepoStatusAndDiffs(ctx, wtPath, subRepos)
	} else {
		changes, err = git.StatusAndDiffs(ctx, wtPath, baseBranch)
	}
	if err != nil {
		return nil, err
	}

	diffs := make([]DiffFile, 0, len(changes))
	totalAdd, totalDel := 0, 0
	for i, ch := range changes {
		df := BuildDiffFile(fmt.Sprintf("df-%d", i+1), ch)
		totalAdd += df.Added
		totalDel += df.Deleted
		diffs = append(diffs, df)
	}

	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		th.Diffs = diffs
		th.Added = totalAdd
		th.Deleted = totalDel
	}
	e.mu.Unlock()

	if diffObs != nil {
		diffObs(threadID, changes)
	}
	e.publishEvent("diff.updated", map[string]any{
		"thread_id": threadID,
		"added":     totalAdd,
		"deleted":   totalDel,
		"files":     len(diffs),
	})
	return diffs, nil
}

// CommitAndPush stages, commits, and pushes changes inside threadID's worktree.
func (e *Engine) CommitAndPush(ctx context.Context, threadID, message string) (string, error) {
	out, _, err := e.CommitAndPushWithStatus(ctx, threadID, message, false)
	return out, err
}

// CommitAndPushWithStatus stages, commits, and pushes changes inside threadID's
// worktree, returning whether a push succeeded so desktop hosts can start CI watches.
func (e *Engine) CommitAndPushWithStatus(ctx context.Context, threadID, message string, allowEmpty bool) (string, bool, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return "", false, ErrThreadNotFound
	}
	wtPath, branch := expandHomeDir(th.WorktreePath), th.Branch
	e.mu.RUnlock()

	var (
		out    string
		pushed bool
		err    error
	)
	if allowEmpty {
		out, pushed, err = git.CommitWithPushStatus(ctx, wtPath, branch, message, true)
	} else {
		out, err = git.CommitAndPush(ctx, wtPath, branch, message)
		pushed = err == nil
	}
	if err != nil {
		return "", false, err
	}
	_, _ = e.RefreshThreadDiffs(ctx, threadID)
	return out, pushed, nil
}

// CreatePR creates a GitHub pull request from threadID's branch into BaseBranch.
func (e *Engine) CreatePR(ctx context.Context, threadID, title, body string) (PRResult, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return PRResult{}, ErrThreadNotFound
	}
	wtPath, baseBranch := expandHomeDir(th.WorktreePath), th.BaseBranch
	if baseBranch == "" {
		baseBranch = "main"
	}
	fn := e.createPRFunc
	e.mu.RUnlock()

	res, err := fn(ctx, wtPath, baseBranch, title, body)
	if err != nil {
		return PRResult{}, err
	}

	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		th.PRNumber = res.Number
		th.PRURL = res.URL
		th.Status = "ready"
		th.Snippet = fmt.Sprintf("PR %s 已创建", res.Number)
		th.UpdatedAt = time.Now().UTC()
		e.persistLocked()
	}
	e.mu.Unlock()

	e.publishEvent("thread.pr_created", map[string]any{
		"thread_id": threadID,
		"number":    res.Number,
		"url":       res.URL,
	})
	return res, nil
}

// =========================================================================
// Internal Event & Hook Wiring
// =========================================================================

func (e *Engine) handleHookEvent(ev agent.HookEvent) {
	resolveDeny := func() {
		// Blocking PreToolUse?wait=1 HTTP requests wait until ResolveApproval is
		// called; always resolve denial on early returns so the CLI hook never deadlocks.
		if !ev.Blocking || ev.ApprovalID == "" {
			return
		}
		e.mu.RLock()
		hs := e.hookServer
		e.mu.RUnlock()
		if hs != nil {
			hs.ResolveApproval(ev.ApprovalID, false)
		}
	}
	switch {
	case strings.EqualFold(ev.EventName, "PreToolUse"):
		e.mu.RLock()
		hasThread := e.findThreadLocked(ev.ThreadID) != nil
		fb := e.hookFallback
		e.mu.RUnlock()
		if fb != nil && (ev.SessionToken != "" || !hasThread) && fb(ev) {
			return
		}
		if !e.registerApproval(ev.ThreadID, "", ev.ApprovalID, ev.ToolName, ev.Command) {
			resolveDeny()
		}
	case strings.EqualFold(ev.EventName, "Stop"):
		e.mu.Lock()
		hasThread := e.findThreadLocked(ev.ThreadID) != nil
		activeRun := e.activeRuns[ev.ThreadID] != nil
		fb := e.hookFallback
		var stopNotify *ThreadNotification
		if hasThread && !activeRun {
			th := e.findThreadLocked(ev.ThreadID)
			th.Status = "ready"
			th.Unread = true
			if ev.Message != "" {
				th.Snippet = ev.Message
			}
			th.UpdatedAt = time.Now().UTC()
			e.persistLocked()
			thSnap := cloneThread(th, false)
			var latest Message
			for i := len(th.Messages) - 1; i >= 0; i-- {
				if th.Messages[i].Role != "user" {
					latest = cloneNotificationMessage(th.Messages[i])
					break
				}
			}
			if notifier := e.notifier; notifier != nil {
				stopNotify = &ThreadNotification{
					Kind:    ThreadNotificationCompleted,
					Thread:  thSnap,
					Message: latest,
				}
			}
		}
		runCount, pendCount := e.countsLocked()
		notifier := e.notifier
		thSnap := e.findThreadSnapshotLocked(ev.ThreadID)
		e.mu.Unlock()
		if activeRun {
			// The stream runner owns completion while it still has a live turn,
			// but desktop TUI session tokens still need their sidecar sync.
			if ev.SessionToken != "" && fb != nil {
				fb(ev)
			}
			return
		}
		if !hasThread {
			if fb != nil && fb(ev) {
				return
			}
		} else if ev.SessionToken != "" && fb != nil {
			fb(ev)
		}
		if thSnap != nil {
			e.deltas.flushThread(thSnap.ID)
			e.publishEvent("thread.status", map[string]any{
				"thread_id": thSnap.ID,
				"status":    thSnap.Status,
				"snippet":   thSnap.Snippet,
			})
			e.publishEvent("thread.finished", map[string]any{
				"thread_id": thSnap.ID,
				"status":    thSnap.Status,
				"snippet":   thSnap.Snippet,
			})
			if notifier != nil {
				notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
			}
		}
		if stopNotify != nil && notifier != nil {
			notifier.OnThreadNotification(*stopNotify)
		}
	default:
		e.mu.RLock()
		fb := e.hookFallback
		e.mu.RUnlock()
		if fb != nil && fb(ev) {
			return
		}
		resolveDeny()
	}
}

func (e *Engine) registerApproval(threadID, assistantID, approvalID, toolName, command string) bool {
	if approvalID == "" {
		approvalID = "appr-" + randomHex(4)
	}
	if toolName == "" {
		toolName = "PreToolUse"
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return false
	}
	if run := e.activeRuns[threadID]; assistantID != "" && (run == nil || run.messageID != assistantID) {
		e.mu.Unlock()
		return false
	}
	th := e.findThreadLocked(threadID)
	repoName, branch, relPath, provider := "cove", "main", ".", "claude"
	var thSnap *Thread
	if th != nil {
		repoName = th.RepoName
		branch = th.Branch
		provider = th.Provider
		if th.WorktreePath != "" {
			relPath = filepath.Base(th.WorktreePath)
		}
		th.Status = "waiting"
		th.Unread = true
		th.Snippet = "等待批准 " + truncate(command, 36)
		th.UpdatedAt = time.Now().UTC()
		e.persistLocked()
		snap := cloneThread(th, false)
		thSnap = &snap
	}

	ap := &Approval{
		ID:                   approvalID,
		ThreadID:             threadID,
		RepoName:             repoName,
		Branch:               branch,
		WorktreeRelativePath: relPath,
		Provider:             provider,
		ToolName:             toolName,
		Command:              command,
		CreatedAt:            time.Now().UTC(),
	}
	e.approvals = append([]*Approval{ap}, e.approvals...)
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	apCopy := *ap
	e.mu.Unlock()

	e.deltas.flushThread(threadID)
	if thSnap != nil {
		e.publishEvent("thread.status", map[string]any{
			"thread_id": thSnap.ID,
			"status":    thSnap.Status,
			"snippet":   thSnap.Snippet,
		})
	}
	e.publishEvent("approval.requested", apCopy)
	if notifier != nil {
		notifier.OnApprovalRequested(apCopy, runCount, pendCount)
	}
	return true
}

func (e *Engine) applyAgentEvent(threadID, assistantID string, ev agent.Event) {
	if ev.Kind == agent.EventApproval {
		// Real stream/ACP producers populate ApprovalHeadline and ApprovalParams
		// rather than ToolLabel/ToolCommand, so extract both before falling back.
		toolName := strings.TrimSpace(ev.ToolLabel)
		cmd := strings.TrimSpace(ev.ToolCommand)
		for _, p := range ev.ApprovalParams {
			k := strings.ToLower(strings.TrimSpace(p.Key))
			v := strings.TrimSpace(p.Value)
			if v == "" {
				continue
			}
			if toolName == "" && k == "tool" {
				toolName = v
			}
			if cmd == "" && (k == "command" || k == "cmd") {
				cmd = v
			}
		}
		if toolName == "" {
			toolName = strings.TrimSpace(ev.ToolKind)
		}
		if cmd == "" {
			cmd = strings.TrimSpace(ev.ApprovalHeadline)
		}
		e.registerApproval(threadID, assistantID, ev.ApprovalID, toolName, cmd)
		return
	}

	e.mu.Lock()
	run := e.activeRuns[threadID]
	if run == nil || run.messageID != assistantID {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	msg := &th.Messages[len(th.Messages)-1]

	var pubKind string
	var pubPayload any
	var (
		planHook       []PlanStep
		planHookSet    bool
		tasksHook      []agent.BackgroundTask
		tasksSet       bool
		goalHook       *agent.Goal
		goalHookErr    string
		goalHookSet    bool
		toolHook       ToolCall
		toolHookSet    bool
		questionNotify *Questionnaire
	)

	switch ev.Kind {
	case agent.EventSession:
		if ev.SessionID != "" && th.SessionID != ev.SessionID {
			th.SessionID = ev.SessionID
			th.Permissions = nil
			e.persistLocked()
		}
	case agent.EventSessionConfig:
		if ev.SessionConfig != nil && ev.SessionID == th.SessionID {
			changed := false
			provider := NormalizeProvider(th.Provider)
			choices := agent.WorkspacePermissions(provider, ev.SessionConfig.Modes)
			if len(choices) > 0 {
				th.Permissions = ConvertPermissions(choices, func(key string) string { return i18n.T(e.prefs.Locale, key) })
				changed = true
			}
			if provider == agent.ProviderHermes {
				th.ServiceTiers = slices.Clone(ev.SessionConfig.ServiceTiers)
				th.CurrentTier = ev.SessionConfig.CurrentTier
				if !agent.HasServiceTier(th.ServiceTiers, th.serviceTier) {
					th.ServiceTier = ""
					th.serviceTier = ""
				}
				changed = true
			} else if len(ev.SessionConfig.ServiceTiers) > 0 || ev.SessionConfig.CurrentTier != "" {
				th.ServiceTiers = slices.Clone(ev.SessionConfig.ServiceTiers)
				th.CurrentTier = ev.SessionConfig.CurrentTier
				changed = true
			}
			if changed {
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case agent.EventCommands:
		th.AvailableCommands = append([]agent.SlashCommand{}, ev.Commands...)
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventUsage:
		if ev.Usage != nil {
			ctxUsed := ev.Usage.ContextUsed
			ctxWin := ev.Usage.ContextWindow
			if ctxWin == 0 && NormalizeProvider(th.Provider) == agent.ProviderCodeBuddy && th.ContextOptions != nil {
				ctxWin = th.ContextWindow
			}
			if msg.Usage != nil {
				if ctxUsed == 0 {
					ctxUsed = msg.Usage.ContextUsed
				}
				if ctxWin == 0 {
					ctxWin = msg.Usage.ContextWindow
				}
			}
			msg.Usage = &config.SavedUsage{
				InputTokens:    ev.Usage.InputTokens,
				OutputTokens:   ev.Usage.OutputTokens,
				CachedTokens:   ev.Usage.CachedTokens,
				ThinkingTokens: ev.Usage.ThinkingTokens,
				TotalTokens:    ev.Usage.TotalTokens,
				ContextUsed:    ctxUsed,
				ContextWindow:  ctxWin,
				CostUSD:        ev.Usage.CostUSD,
			}
			if ctxUsed > 0 {
				th.ContextUsed = ctxUsed
			}
			if ctxWin > 0 {
				th.ContextWindow = ctxWin
			}
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case agent.EventSuggestions:
		if len(ev.Suggestions) > 0 {
			msg.Suggestions = slices.Clone(ev.Suggestions)
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case agent.EventBackgroundTasks:
		th.Tasks = slices.Clone(ev.Tasks)
		tasksHook = slices.Clone(th.Tasks)
		tasksSet = true
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventSessionInfo:
		if title := ev.TitleForSession(th.SessionID); title != "" && title != th.Title {
			th.Title = title
			e.persistLocked()
			if th.customTitle == "" {
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case agent.EventThinking:
		if run.applyReasoning(msg, ev) {
			pubKind = "message.thinking"
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "text": strings.TrimSpace(ev.Text)}
		}
	case agent.EventText:
		run.applyText(msg, ev)
		th.Snippet = truncate(strings.TrimSpace(msg.Text), 64)
		pubKind = "message.delta"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": ev.Text}
	case agent.EventQuestions:
		q, added := e.applyQuestionLocked(th, msg, ev)
		if len(ev.Questions) > 0 {
			if added {
				questionNotify = &q
			}
			th.Unread = true
			_ = e.persistThreadMessagesLocked(th)
			e.persistLocked()
		}
		pubKind = "question.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventPlan:
		steps := make([]PlanStep, 0, len(ev.PlanSteps))
		for i, st := range ev.PlanSteps {
			steps = append(steps, PlanStep{
				ID:     fmt.Sprintf("step-%d", i+1),
				Title:  st.Title,
				Status: st.Status,
			})
		}
		msg.PlanSteps = steps
		planHook = slices.Clone(steps)
		planHookSet = true
		pubKind = "message.plan"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "plan_steps": steps}
	case agent.EventToolStart, agent.EventToolUpdate, agent.EventToolEnd:
		if tool, ok := run.applyTool(msg, ev); ok {
			switch ev.Kind {
			case agent.EventToolStart:
				th.Snippet = "执行 " + truncate(tool.Label, 48)
				pubKind = "tool.started"
			case agent.EventToolUpdate:
				pubKind = "tool.updated"
			case agent.EventToolEnd:
				pubKind = "tool.finished"
				toolHook = tool
				toolHookSet = true
			}
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "tool": tool}
		}
	case agent.EventToolDiscard:
		msg.Tools = slices.DeleteFunc(msg.Tools, func(tool ToolCall) bool { return tool.ID == ev.ToolID })
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventStatus:
		label := strings.TrimSpace(ev.Text)
		if ev.StatusKey != "" {
			label = i18n.Tf(e.prefs.Locale, ev.StatusKey, ev.StatusArgs)
		}
		if label != "" {
			run.appendActivity(msg, ToolCall{ID: "status-" + randomHex(6), Kind: "status", Label: label, Output: ev.ToolDetail})
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case agent.EventGoal:
		if ev.SessionID != "" && ev.SessionID == th.SessionID {
			goalHookSet = true
			goalHookErr = ev.Err
			if ev.Goal != nil {
				copy := agent.Goal(*ev.Goal)
				goalHook = &copy
			}
			prev := th.Goal
			var next *config.SavedGoal
			if ev.Goal != nil {
				cp := config.SavedGoal(*ev.Goal)
				provider := NormalizeProvider(th.Provider)
				if prev != nil && prev.ID == cp.ID && prev.Objective == cp.Objective &&
					cp.TimeUsedSeconds == 0 && (provider == agent.ProviderClaude || provider == agent.ProviderOpenCode) {
					cp.TimeUsedSeconds = prev.TimeUsedSeconds
				}
				next = &cp
			}
			changed := (prev != nil) != (next != nil) || prev != nil && next != nil && *prev != *next
			if changed {
				th.Goal = next
				e.persistLocked()
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case agent.EventGoalFallback:
		run.outcome = agent.TurnFailed
		fallback := i18n.T(e.prefs.Locale, "goal.tuiOnly")
		msg.Text = fallback
		th.Snippet = truncate(fallback, 64)
		pubKind = "message.delta"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": fallback}
	case agent.EventDone:
		if ev.Outcome != "" || run.outcome == "" {
			run.outcome = ev.Outcome
		}
		if strings.TrimSpace(ev.Text) != "" {
			run.reason = strings.TrimSpace(ev.Text)
		}
		msg.Outcome = string(run.outcome)
	case agent.EventError:
		if ev.Outcome != "" {
			run.outcome = ev.Outcome
		} else if run.outcome == "" {
			run.outcome = agent.TurnFailed
		}
		if strings.TrimSpace(ev.Err) != "" {
			run.errText = strings.TrimSpace(ev.Err)
		}
		msg.Outcome = string(run.outcome)
		msg.IsStreaming = false
		// Decline any pending blocking question responders before clearing
		// msg.Questions so provider RPCs never hang after an error.
		cancelPendingQuestions(msg.Questions)
		msg.Questions = nil
		if ev.Err != "" {
			if msg.Text != "" {
				msg.Text += "\n\n"
			}
			msg.Text += "Error: " + ev.Err
		}
		th.Status = "ready"
		th.Snippet = "执行失败: " + truncate(ev.Err, 48)
		pubKind = "thread.error"
		pubPayload = map[string]any{"thread_id": threadID, "error": ev.Err}
	}
	th.UpdatedAt = time.Now().UTC()
	evObs := e.eventObserver
	planObs := e.onPlan
	tasksObs := e.onBackgroundTasks
	goalObs := e.onGoal
	toolObs := e.onToolFinished
	notifier := e.notifier
	var notifyThread Thread
	var notifyMessage Message
	if questionNotify != nil {
		notifyThread = cloneThread(th, false)
		notifyMessage = cloneNotificationMessage(*msg)
		questionCopy := cloneNotificationQuestion(*questionNotify)
		questionNotify = &questionCopy
	}
	e.mu.Unlock()

	if evObs != nil {
		evObs(threadID, assistantID, cloneAgentEvent(ev))
	}
	if planHookSet && planObs != nil {
		planObs(threadID, assistantID, slices.Clone(planHook))
	}
	if tasksSet && tasksObs != nil {
		tasksObs(threadID, slices.Clone(tasksHook))
	}
	if goalHookSet && goalObs != nil {
		var copy *agent.Goal
		if goalHook != nil {
			g := *goalHook
			copy = &g
		}
		goalObs(threadID, assistantID, copy, goalHookErr)
	}
	if toolHookSet && toolObs != nil {
		toolObs(threadID, assistantID, toolHook)
	}

	if pubKind == "message.delta" {
		if payload, ok := pubPayload.(map[string]any); ok {
			if delta, _ := payload["delta"].(string); delta != "" {
				e.deltas.add(threadID, assistantID, delta)
				return
			}
		}
	}
	if pubKind != "" {
		e.deltas.flushThread(threadID)
		e.publishEvent(pubKind, pubPayload)
	}
	if questionNotify != nil && notifier != nil {
		notifier.OnThreadNotification(ThreadNotification{
			Kind:             ThreadNotificationQuestion,
			Thread:           notifyThread,
			Message:          notifyMessage,
			Question:         *questionNotify,
			QuestionOptional: questionNotify.Async,
		})
	}
}

func (e *Engine) finishTurn(threadID string, run *activeRun) {
	e.mu.Lock()
	if e.activeRuns[threadID] != run {
		e.mu.Unlock()
		// A stopped run may have made edits before its process exited.
		_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)
		return
	}
	delete(e.activeRuns, threadID)
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return
	}
	// A failed or explicitly cancelled turn leaves its follow-ups paused.
	advance := !e.closed && len(th.queue) > 0 && run.outcome == "" && th.Status == "running" && !e.hasPendingApprovalLocked(threadID)
	message := &th.Messages[len(th.Messages)-1]
	if th.Status == "running" || len(message.Questions) > 0 && th.Status == "waiting" && !e.hasPendingApprovalLocked(threadID) {
		th.Status = "ready"
	}
	message.IsStreaming = false
	if message.Outcome == "" {
		message.Outcome = string(run.outcome)
	}
	if message.WorkDuration == "" && !run.startedAt.IsZero() {
		sec := max(1, int(time.Since(run.startedAt).Seconds()))
		if sec >= 60 {
			message.WorkDuration = fmt.Sprintf("%dm %ds", sec/60, sec%60)
		} else {
			message.WorkDuration = fmt.Sprintf("%ds", sec)
		}
	}
	for _, q := range message.Questions {
		if (!q.Async || run.outcome != "" || advance) && q.response != nil && q.response.Pending() {
			q.response.Reply(nil)
		}
	}
	message.Questions = slices.DeleteFunc(slices.Clone(message.Questions), func(q Questionnaire) bool { return !q.Async || run.outcome != "" || advance })
	th.UpdatedAt = time.Now().UTC()
	if advance {
		next := th.queue[0]
		th.queue = slices.Delete(th.queue, 0, 1)
		if err := e.startTurnLocked(e.closeCtx, th, next.message, next.input, next.attachments, false); err == nil && run.journal != nil {
			e.journal.Acknowledge(run.journal.ID)
		}
		return
	}
	var notification *ThreadNotification
	if run.outcome != agent.TurnCancelled {
		th.Unread = true
		notifier := e.notifier
		if notifier != nil {
			var n ThreadNotification
			if run.outcome == "" {
				if parsed, ok := agent.ExtractQuestionPrompt(message.Text); ok &&
					message.Role == "assistant" && NormalizeProvider(th.Provider) != agent.ProviderCodex {
					q := Questionnaire{ID: message.ID + "-text", Items: parsed.Questions}
					n = ThreadNotification{
						Kind:     ThreadNotificationQuestion,
						Thread:   cloneThread(th, false),
						Message:  cloneNotificationMessage(*message),
						Question: cloneNotificationQuestion(q),
					}
				} else if len(message.Questions) > 0 {
					// Async questions were already announced when raised; a
					// pending follow-up still suppresses a completion alert.
				} else {
					n = ThreadNotification{
						Kind:    ThreadNotificationCompleted,
						Thread:  cloneThread(th, false),
						Message: cloneNotificationMessage(*message),
					}
				}
			} else {
				kind := ThreadNotificationFailed
				if run.outcome == agent.TurnInterrupted {
					kind = ThreadNotificationInterrupted
				}
				n = ThreadNotification{
					Kind:      kind,
					Thread:    cloneThread(th, false),
					Message:   cloneNotificationMessage(*message),
					ErrorText: run.errText,
					Reason:    run.reason,
				}
			}
			if n.Kind != "" {
				notification = &n
			}
		}
	}
	saveErr := e.persistThreadMessagesLocked(th)
	e.persistLocked()
	thSnap := cloneThread(th, false)
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	e.mu.Unlock()

	if run.journal != nil && saveErr == nil {
		e.journal.Acknowledge(run.journal.ID)
	}
	if run.afterTurn != nil {
		run.afterTurn()
	}
	// Refresh git diffs asynchronously after turn finishes.
	_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)

	e.deltas.flushThread(thSnap.ID)
	e.publishEvent("thread.finished", map[string]any{
		"thread_id": thSnap.ID,
		"status":    thSnap.Status,
		"snippet":   thSnap.Snippet,
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(thSnap, runCount, pendCount)
	}
	if e.onTurnFinish != nil {
		e.onTurnFinish(thSnap.ID, run.messageID, run.outcome)
	}
	if notification != nil && notifier != nil {
		notifier.OnThreadNotification(*notification)
	}
}

// =========================================================================
// Preferences Hydration & Atomic Persistence (shared with Desktop Cove)
// =========================================================================

func (e *Engine) hydrateFromPreferences(p config.Preferences) {
	for _, r := range p.Repos {
		saved := r
		e.repos = append(e.repos, Repo{
			saved:          &saved,
			ID:             r.ID,
			Name:           r.Name,
			Path:           r.Path,
			BaseBranch:     r.BaseBranch,
			NonGit:         r.NonGit,
			SubRepos:       slices.Clone(r.SubRepos),
			RemoteHost:     r.RemoteHost,
			RemoteSlug:     r.RemoteSlug,
			AvatarPath:     r.AvatarPath,
			Pinned:         r.Pinned,
			ExternalSource: r.ExternalSource,
			ExternalID:     r.ExternalID,
		})
	}
	for _, st := range p.Threads {
		repoName := st.RepoID
		for _, r := range e.repos {
			if r.ID == st.RepoID {
				repoName = r.Name
				break
			}
		}
		if repoName == "" {
			if st.Workspace == "quick" {
				repoName = "快速对话"
			} else if st.WorktreePath != "" {
				repoName = filepath.Base(st.WorktreePath)
			}
		}

		msgs := make([]Message, 0, len(st.Messages))
		var savedAdd, savedDel int
		var prNumber, prURL string
		for _, sm := range st.Messages {
			role := "assistant"
			if sm.IsUser {
				role = "user"
			}
			var plan []PlanStep
			for i, ps := range sm.Plan {
				plan = append(plan, PlanStep{ID: fmt.Sprintf("step-%d", i+1), Title: ps.Title, Status: ps.Status})
			}
			var tools []ToolCall
			for _, tl := range sm.Tools {
				lbl := firstNonEmptyStr(tl.Label, tl.Summary, tl.Target, tl.Command, tl.Kind)
				tools = append(tools, ToolCall{
					ID:           tl.ID,
					ParentID:     tl.ParentID,
					Kind:         tl.Kind,
					Target:       tl.Target,
					Summary:      tl.Summary,
					Approval:     tl.Approval,
					Label:        lbl,
					HookName:     tl.HookName,
					Command:      tl.Command,
					DurationText: tl.Meta,
					Failed:       tl.Failed,
					Output:       tl.Detail,
					Images:       slices.Clone(tl.Images),
					ExitCode:     tl.ExitCode,
					TextOffset:   tl.TextOffset,
					Action:       agent.ToolAction(tl.Action),
				})
			}
			var changedFiles []DiffFile
			if len(sm.ChangedFiles) > 0 {
				savedAdd, savedDel = 0, 0
				for _, cf := range sm.ChangedFiles {
					changedFiles = append(changedFiles, DiffFile{
						ID: cf.Path, Name: cf.Name, Path: cf.Path, ChangeKind: cf.ChangeKind,
						Added: cf.Added, Deleted: cf.Deleted,
					})
					savedAdd += cf.Added
					savedDel += cf.Deleted
				}
			}
			if sm.CreatedPR != nil && sm.CreatedPR.Number != "" {
				prNumber = sm.CreatedPR.Number
				prURL = sm.CreatedPR.URL
			}
			msgs = append(msgs, Message{
				saved:             &sm,
				ID:                sm.ID,
				Role:              role,
				Text:              sm.Text,
				AutoHandoff:       sm.AutoHandoff,
				Outcome:           sm.Outcome,
				WorkDuration:      sm.WorkDuration,
				ChangedFiles:      changedFiles,
				CI:                slices.Clone(sm.CI),
				Approvals:         append([]config.SavedApproval(nil), sm.Approvals...),
				SavedQuestions:    slices.Clone(sm.Questions),
				BackgroundRun:     sm.BackgroundRun,
				ReasoningDuration: sm.ReasoningDuration,
				ReasoningSteps:    slices.Clone(sm.ReasoningSteps),
				PlanSteps:         plan,
				Tools:             tools,
				timelineRecorded:  sm.TimelineRecorded,
				HandoffFrom:       sm.HandoffFrom,
				HandoffTo:         sm.HandoffTo,
				Usage:             sm.Usage,
				CreatedPR:         sm.CreatedPR,
			})
		}

		snippet := cleanSnippet(msgs)
		updatedAt := time.Now().UTC()
		if fp := config.ThreadFilePath(e.prefsPath, st.ID); fp != "" {
			if info, statErr := os.Stat(fp); statErr == nil {
				updatedAt = info.ModTime().UTC()
			}
		}
		modelName := firstNonEmptyStr(st.ModelLabel, st.ModelID)
		branchName := st.Branch
		if branchName == "" {
			if st.Workspace == "quick" {
				branchName = "quick"
			} else {
				branchName = firstNonEmptyStr(st.BaseBranch, "main")
			}
		}

		var queue []queuedMessage
		for _, q := range st.Queue {
			msg := Message{ID: q.ID, Text: q.Text, Role: "user", AttachedSummary: q.AttachedSummary}
			for _, file := range q.Attachments {
				if file.IsImage {
					msg.ImageFiles = append(msg.ImageFiles, file.Path)
				} else if file.Path != "" {
					msg.AttachmentFiles = append(msg.AttachmentFiles, file.Path)
				}
			}
			queue = append(queue, queuedMessage{message: msg, input: SendMessageInput{Text: q.Text, QuotedFiles: q.QuotedFiles, PermissionMode: q.PermissionMode, AttachedSummary: q.AttachedSummary}, attachments: q.Attachments})
		}
		e.threads = append(e.threads, &Thread{
			queue:             queue,
			saved:             &st,
			ID:                st.ID,
			RepoID:            st.RepoID,
			RepoName:          repoName,
			Title:             st.Title,
			CustomTitle:       st.CustomTitle,
			Pinned:            st.Pinned,
			customTitle:       st.CustomTitle,
			Snippet:           snippet,
			Branch:            branchName,
			BaseBranch:        firstNonEmptyStr(st.BaseBranch, "main"),
			WorktreePath:      st.WorktreePath,
			Workspace:         st.Workspace,
			Provider:          st.Provider,
			Model:             modelName,
			ModelID:           st.ModelID,
			Effort:            st.Effort,
			ServiceTier:       st.ServiceTier,
			serviceTier:       st.ServiceTier,
			ContextWindowID:   st.ContextWindowID,
			Goal:              st.Goal,
			HandoffSource:     st.HandoffSource,
			HandoffGoal:       st.HandoffGoal,
			ImportedDir:       st.ImportedDir,
			ExternalSource:    st.ExternalSource,
			ExternalID:        st.ExternalID,
			ExternalUpdatedAt: st.ExternalUpdatedAt,
			ExternalMsgCount:  st.ExternalMsgCount,
			PermissionMode:    savedThreadMode(st),
			SessionID:         st.SessionID,
			TUIStartedAt:      st.TUIStartedAt,
			Unread:            st.Unread,
			Status:            "ready",
			UpdatedAt:         updatedAt,
			Added:             savedAdd,
			Deleted:           savedDel,
			PRNumber:          prNumber,
			PRURL:             prURL,
			Messages:          msgs,
			reviewNotes:       st.ReviewNotes,
		})
	}
}

func cloneSavedGoal(goal *config.SavedGoal) *config.SavedGoal {
	if goal == nil {
		return nil
	}
	cp := *goal
	return &cp
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func cleanSnippet(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		txt := strings.TrimSpace(msgs[i].Text)
		if txt == "" {
			if len(msgs[i].Tools) > 0 {
				return truncate(msgs[i].Tools[len(msgs[i].Tools)-1].Label, 64)
			}
			continue
		}
		txt = strings.ReplaceAll(txt, "\r\n", " ")
		txt = strings.ReplaceAll(txt, "\n", " ")
		txt = strings.TrimLeft(txt, "#*>- ")
		fields := strings.Fields(txt)
		if len(fields) > 0 {
			return truncate(strings.Join(fields, " "), 64)
		}
	}
	return "已完成"
}

func mergeMirroredTools(existing, incoming []ToolCall) []ToolCall {
	byID := make(map[string]ToolCall, len(incoming))
	for _, tool := range incoming {
		if tool.ID != "" {
			byID[tool.ID] = tool
		}
	}
	used := make(map[string]bool, len(incoming))
	merged := make([]ToolCall, 0, max(len(existing), len(incoming)))
	for _, prev := range existing {
		if in, ok := byID[prev.ID]; ok {
			used[prev.ID] = true
			if in.Output == "" && prev.Output != "" {
				in.Output = prev.Output
			}
			if in.Label == "" {
				in.Label = prev.Label
			}
			if in.Target == "" {
				in.Target = prev.Target
			}
			if in.Summary == "" {
				in.Summary = prev.Summary
			}
			if len(in.Images) == 0 {
				in.Images = slices.Clone(prev.Images)
			}
			if in.ExitCode == nil && prev.ExitCode != nil {
				code := *prev.ExitCode
				in.ExitCode = &code
			}
			merged = append(merged, in)
			continue
		}
		merged = append(merged, prev)
	}
	for _, tool := range incoming {
		if tool.ID != "" && used[tool.ID] {
			continue
		}
		merged = append(merged, tool)
	}
	return merged
}

func (e *Engine) markThreadDirtyLocked(threadID string) {
	if threadID == "" {
		return
	}
	if e.dirtyThreads == nil {
		e.dirtyThreads = map[string]bool{}
	}
	e.dirtyThreads[threadID] = true
}

func (e *Engine) buildPrefsIndexLocked() config.Preferences {
	index := e.prefs
	index.Repos = make([]config.SavedRepo, 0, len(e.repos))
	for _, r := range e.repos {
		var item config.SavedRepo
		if r.saved != nil {
			item = *r.saved
		}
		item.ID = r.ID
		item.Name = r.Name
		item.Path = r.Path
		item.BaseBranch = r.BaseBranch
		item.NonGit = r.NonGit
		item.SubRepos = slices.Clone(r.SubRepos)
		item.RemoteHost = r.RemoteHost
		item.RemoteSlug = r.RemoteSlug
		item.AvatarPath = r.AvatarPath
		item.Pinned = r.Pinned
		item.ExternalSource = r.ExternalSource
		item.ExternalID = r.ExternalID
		index.Repos = append(index.Repos, item)
	}
	index.Threads = make([]config.SavedThread, 0, len(e.threads))
	for _, t := range e.threads {
		var item config.SavedThread
		if t.saved != nil {
			item = *t.saved
		}
		item.ID = t.ID
		item.RepoID = t.RepoID
		item.Title = t.Title
		item.CustomTitle = t.customTitle
		item.Pinned = t.Pinned
		item.Branch = t.Branch
		item.BaseBranch = t.BaseBranch
		item.WorktreePath = t.WorktreePath
		item.Workspace = t.Workspace
		item.Provider = t.Provider
		item.ModelID = t.ModelID
		item.Effort = t.Effort
		item.ServiceTier = t.serviceTier
		item.ContextWindowID = t.ContextWindowID
		item.Goal = t.Goal
		item.HandoffSource = t.HandoffSource
		item.HandoffGoal = t.HandoffGoal
		item.ImportedDir = t.ImportedDir
		item.ExternalSource = t.ExternalSource
		item.ExternalID = t.ExternalID
		item.ExternalUpdatedAt = t.ExternalUpdatedAt
		item.ExternalMsgCount = t.ExternalMsgCount
		item.ModeKey = string(t.PermissionMode)
		item.ModelLabel = t.Model
		item.SessionID = t.SessionID
		item.TUIStartedAt = t.TUIStartedAt
		item.Unread = t.Unread
		item.ReviewNotes = slices.Clone(t.reviewNotes)
		item.Queue = nil
		for _, q := range t.queue {
			item.Queue = append(item.Queue, config.SavedPrompt{ID: q.message.ID, Text: q.message.Text, QuotedFiles: q.input.QuotedFiles, PermissionMode: q.input.PermissionMode, AttachedSummary: q.message.AttachedSummary, Attachments: q.attachments})
		}
		index.Threads = append(index.Threads, item)
	}
	e.prefs = index
	return index
}

func (e *Engine) savedThreadMessagesLocked(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	saved := make([]config.SavedMessage, 0, len(th.Messages))
	for _, m := range th.Messages {
		var plan []config.SavedPlanStep
		for _, ps := range m.PlanSteps {
			plan = append(plan, config.SavedPlanStep{Title: ps.Title, Status: ps.Status})
		}
		var tools []config.SavedToolItem
		for _, tl := range m.Tools {
			tools = append(tools, config.SavedToolItem{
				ID:         tl.ID,
				ParentID:   tl.ParentID,
				Kind:       tl.Kind,
				Action:     string(tl.Action),
				Target:     tl.Target,
				Summary:    tl.Summary,
				Command:    tl.Command,
				Approval:   tl.Approval,
				Label:      tl.Label,
				HookName:   tl.HookName,
				Meta:       tl.DurationText,
				Detail:     tl.Output,
				Images:     slices.Clone(tl.Images),
				ExitCode:   tl.ExitCode,
				Failed:     tl.Failed,
				TextOffset: tl.TextOffset,
			})
		}
		var changedFiles []config.SavedChangedFile
		for _, file := range m.ChangedFiles {
			changedFiles = append(changedFiles, config.SavedChangedFile{
				Name: file.Name, Path: file.Path, ChangeKind: file.ChangeKind,
				Added: file.Added, Deleted: file.Deleted,
			})
		}
		pending := m.BackgroundRun
		if active := e.activeRuns[th.ID]; active != nil && active.messageID == m.ID && active.journal != nil {
			pending = active.journal
		}
		var questions []byte
		if len(m.SavedQuestions) > 0 {
			questions = slices.Clone(m.SavedQuestions)
		}
		saved = append(saved, config.SavedMessage{
			BackgroundRun:     pending,
			ID:                m.ID,
			IsUser:            m.Role == "user",
			Text:              m.Text,
			HandoffFrom:       m.HandoffFrom,
			HandoffTo:         m.HandoffTo,
			AutoHandoff:       m.AutoHandoff,
			Outcome:           m.Outcome,
			WorkDuration:      m.WorkDuration,
			ReasoningDuration: m.ReasoningDuration,
			ReasoningSteps:    slices.Clone(m.ReasoningSteps),
			Plan:              plan,
			Tools:             tools,
			Questions:         questions,
			Approvals:         append([]config.SavedApproval(nil), m.Approvals...),
			ChangedFiles:      changedFiles,
			CI:                slices.Clone(m.CI),
			Usage:             m.Usage,
			CreatedPR:         m.CreatedPR,
			TimelineRecorded:  m.timelineRecorded,
		})
	}
	return saved
}

func (e *Engine) persistLocked() error {
	if e.prefsPath == "" && e.saveDelegate == nil {
		return nil
	}
	index := e.buildPrefsIndexLocked()
	messages := make(map[string][]config.SavedMessage)
	for id := range e.dirtyThreads {
		if th := e.findThreadLocked(id); th != nil {
			messages[id] = e.savedThreadMessagesLocked(th)
		}
	}
	batch := config.WorkspaceUpdate{Index: index, Messages: messages, Prune: e.prunePending}
	var err error
	if e.saveDelegate != nil {
		err = e.saveDelegate(batch)
	} else {
		err = batch.Save(e.prefsPath)
	}
	if err != nil {
		return err
	}
	for id := range messages {
		delete(e.dirtyThreads, id)
	}
	e.prunePending = false
	return nil
}

func (e *Engine) persistThreadMessagesLocked(th *Thread) error {
	if th == nil || (e.prefsPath == "" && e.saveDelegate == nil) {
		return nil
	}
	e.markThreadDirtyLocked(th.ID)
	if e.saveDelegate != nil {
		// Delegated hosts receive one complete WorkspaceUpdate from persistLocked.
		return nil
	}
	saved := e.savedThreadMessagesLocked(th)
	if e.prefsPath == "" {
		return nil
	}
	if err := config.SaveThreadMessages(e.prefsPath, th.ID, saved); err != nil {
		return err
	}
	delete(e.dirtyThreads, th.ID)
	return nil
}

func (e *Engine) findThreadLocked(id string) *Thread {
	for _, t := range e.threads {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (e *Engine) findThreadSnapshotLocked(id string) *Thread {
	if t := e.findThreadLocked(id); t != nil {
		c := cloneThread(t, false)
		return &c
	}
	return nil
}

func (e *Engine) countsLocked() (running int, pending int) {
	for _, t := range e.threads {
		if t.Status == "running" || t.Status == "waiting" {
			running++
		}
	}
	for _, a := range e.approvals {
		if a.Decision == "" {
			pending++
		}
	}
	return running, pending
}

func cloneThread(t *Thread, includeFull bool) Thread {
	cp := *t
	if t.customTitle != "" {
		cp.Title = t.customTitle
		cp.CustomTitle = t.customTitle
	}
	cp.queue = nil
	cp.CanManageQueue = true
	cp.Permissions = slices.Clone(t.Permissions)
	cp.AvailableCommands = slices.Clone(t.AvailableCommands)
	cp.ReviewNotes = slices.Clone(t.reviewNotes)
	cp.ServiceTiers = slices.Clone(t.ServiceTiers)
	cp.ServiceTier = t.serviceTier
	cp.Tasks = slices.Clone(t.Tasks)
	// An empty array lets clients clear cached queues and distinguish older hosts.
	cp.QueuedMessages = make([]Message, 0, len(t.queue))
	for _, queued := range t.queue {
		cp.QueuedMessages = append(cp.QueuedMessages, queued.message)
	}
	if includeFull {
		cp.Messages = slices.Clone(t.Messages)
		for i := range cp.Messages {
			presentMessage(&cp.Messages[i])
		}
		cp.Diffs = slices.Clone(t.Diffs)
	} else {
		cp.Messages = nil
		// Keep lightweight file metadata without full line arrays in global snapshots.
		if len(t.Diffs) > 0 {
			cp.Diffs = make([]DiffFile, len(t.Diffs))
			for i, d := range t.Diffs {
				d.Lines = nil
				cp.Diffs[i] = d
			}
		}
	}
	return cp
}

// CreatePRViaGH creates a GitHub pull request using the local `gh` CLI.
func CreatePRViaGH(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error) {
	args := []string{"pr", "create", "--base", baseBranch, "--title", title}
	if strings.TrimSpace(body) != "" {
		args = append(args, "--body", body)
	} else {
		args = append(args, "--fill")
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = worktreePath
	out, err := cmd.CombinedOutput()
	if err != nil {
		return PRResult{}, fmt.Errorf("gh pr create failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	urlStr := strings.TrimSpace(string(out))
	num := "#1"
	if idx := strings.LastIndex(urlStr, "/pull/"); idx >= 0 {
		num = "#" + strings.TrimSpace(urlStr[idx+len("/pull/"):])
	}
	return PRResult{Number: num, URL: urlStr}, nil
}

func NormalizeProvider(raw string) agent.Provider {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "codex":
		return agent.ProviderCodex
	case "antigravity", "agy":
		return agent.ProviderAntigravity
	case "opencode":
		return agent.ProviderOpenCode
	case "hermes":
		return agent.ProviderHermes
	case "zcode":
		return agent.ProviderZCode
	case "pi":
		return agent.ProviderPi
	case "grok":
		return agent.ProviderGrok
	case "mimocode", "mimo":
		return agent.ProviderMiMoCode
	case "kimi", "kimi-code", "kimicode":
		return agent.ProviderKimi
	case "dsh", "deepseek", "deepseek-harness":
		return agent.ProviderDSH
	case "droid", "factory", "factory-droid", "factorydroid":
		return agent.ProviderDroid
	case "ohmypi", "oh-my-pi", "oh my pi", "omp":
		return agent.ProviderOhMyPi
	case "codebuddy", "codebuddy-code", "cbc":
		return agent.ProviderCodeBuddy
	case "cursor", "cursor-agent", "cursor agent":
		return agent.ProviderCursor
	case "copilot", "github copilot", "github copilot cli", "github-copilot":
		return agent.ProviderCopilot
	case "qwen", "qwen code", "qwen-code", "qwencode":
		return agent.ProviderQwen
	case "kiro", "kiro-cli", "kiro cli":
		return agent.ProviderKiro
	case "cline":
		return agent.ProviderCline
	default:
		return agent.ProviderClaude
	}
}

func ParsePermissionMode(raw string) agent.PermissionMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto_edit", "autoedit", "auto":
		return agent.ModeAuto
	case "plan_only", "plan":
		return agent.ModePlan
	case "ask":
		return agent.ModeAsk
	default:
		return agent.PermissionMode(strings.TrimSpace(raw))
	}
}

func savedThreadMode(thread config.SavedThread) agent.PermissionMode {
	provider := NormalizeProvider(thread.Provider)
	if thread.ModeKey != "" {
		return agent.NormalizePermissionMode(provider, agent.PermissionMode(thread.ModeKey))
	}
	return agent.PermissionModeFromLegacyInt(provider, thread.Mode)
}

func normalizeDecision(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "always", "always_allowed", "alwaysallowed":
		return "always_allowed"
	case "deny", "denied":
		return "denied"
	default:
		return "approved"
	}
}

var slugCleanRe = regexp.MustCompile(`[^a-z0-9]+`)

func shortSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugCleanRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 24 {
		s = strings.Trim(s[:24], "-")
	}
	return s
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func truncate(s string, maxRunes int) string {
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "…"
}

func expandHomeDir(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
