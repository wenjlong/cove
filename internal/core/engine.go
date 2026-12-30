package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/git"
	"cove/internal/harness"
	"cove/internal/i18n"
)

var (
	ErrThreadNotFound   = errors.New("thread not found")
	ErrMessageNotFound  = errors.New("message not found")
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
	Journal   RunJournal
	PrefsPath string
	// InitialPrefs optionally supplies the persisted preferences snapshot a host
	// already loaded (for example from a resident lease) so NewEngine hydrates
	// canonical workspace state through the Engine's single load path.
	InitialPrefs  *config.Preferences
	HostName      string
	TailscaleHost string
	Version       string
	// Harnesses is the required injected Harness Registry. Engine resolves
	// canonical identity, aliases, status, options catalogs, and turns through it.
	Harnesses harness.Registry
	// HostMaintenance is an optional host port for CLI install/update, version
	// and auth probing, and account quota. When nil those endpoints degrade
	// cleanly without touching host tooling.
	HostMaintenance       HostMaintenance
	AttachmentCacheDir    string
	Notifier              Notifier
	Bus                   *EventBus
	DisableStartupRefresh bool
	CreatePRFunc          func(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error)
	HostInfoFunc          func() HostInfo
	BotApprovalResolver   func(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool
	// OutOfBandInteractions receives adapter interaction requests whose
	// ThreadID does not match a Cove thread (for example external Bot/TUI hook
	// sessions). The handler returns true when it owns resolving the request.
	// Unhandled requests are rejected through the adapter.
	OutOfBandInteractions  OutOfBandInteractionHandler
	AgentUpdateCache       func(provider string) (latestVersion string, updateAvailable bool)
	AgentVersionCache      func(provider string) string
	Localizer              func(key string) string
	Observer               func(ev Event)
	EventObserver          func(threadID, messageID string, ev harness.Event)
	BeforeTurn             func(ctx context.Context, threadID string, req *harness.TurnRequest) (afterTurn func())
	OnQueueSteer           func(ctx context.Context, threadID, messageID string) bool
	DiffObserver           func(threadID string, changes []git.FileChange)
	DiffThrottle           func(ctx context.Context) (release func(), err error)
	DeltaCoalesceWindow    time.Duration
	SessionCacheGeneration string
	// Desktop-only observation hooks. They receive snapshot copies after Engine
	// state is committed and must only touch host UI sidecars.
	OnTurnStart       func(threadID, messageID string, req harness.TurnRequest)
	OnTurnFinish      func(threadID, messageID string, outcome harness.Outcome)
	OnPlan            func(threadID, messageID string, steps []PlanStep)
	OnBackgroundTasks func(threadID string, tasks []harness.BackgroundTask)
	OnGoal            func(threadID, messageID string, goal *harness.Goal, errText string)
	OnToolFinished    func(threadID, messageID string, tool ToolCall)
}

type queuedMessage struct {
	message     Message
	input       SendMessageInput
	attachments []StagedAttachment
}

type activeRun struct {
	journal          *config.SavedAgentRun
	journalRunner    RunJournal
	journalHandle    *agent.RunHandle // Temporary legacy journal control seam (#67/#68).
	journalQuestions map[string]agent.QuestionResponder
	messageID        string
	cancel           context.CancelFunc
	adapter          harness.Adapter
	run              harness.Run // Set under Engine.mu while this run still owns the thread.
	outcome          harness.Outcome
	errText          string
	reason           string
	startedAt        time.Time
	stream           agent.TurnStream
	afterTurn        func()
	input            SendMessageInput
	userMsg          Message
	attachments      []StagedAttachment
	forkSession      bool
}

func (r *activeRun) stop() {
	if r != nil {
		if r.cancel != nil {
			r.cancel()
		}
		if r.run != nil {
			r.run.Cancel()
		}
		if r.journalHandle != nil {
			r.journalHandle.Cancel()
		}
	}
}

func (r *activeRun) steer(prompt string, attachments []harness.Attachment) bool {
	if r == nil {
		return false
	}
	if r.run != nil {
		return r.run.Steer(prompt, attachments)
	}
	if r.journalHandle != nil {
		_, images, ok := legacySteerInputCompat(prompt, attachments)
		if !ok {
			return false
		}
		return r.journalHandle.Steer(prompt, images)
	}
	return false
}

func (r *activeRun) canSteer() bool {
	if r == nil {
		return false
	}
	if r.run != nil {
		return true
	}
	return r.journalHandle != nil && r.journalHandle.CanSteer()
}

func (r *activeRun) stopTask(taskID string) bool {
	if r == nil || taskID == "" {
		return false
	}
	if r.run != nil {
		return r.run.StopTask(taskID)
	}
	if r.journalHandle != nil {
		return r.journalHandle.StopTask(taskID)
	}
	return false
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
	commandsByWorktree     map[string][]agent.SlashCommand
	commandsByProvider     map[string][]agent.SlashCommand
	harnesses              harness.Registry
	hostMaintenance        HostMaintenance
	attachmentCacheDir     string
	resolvingRefs          map[harness.InteractionRef]bool
	oobUnsubscribe         func()
	outOfBandHandler       OutOfBandInteractionHandler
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
	eventObserver          func(threadID, messageID string, ev harness.Event)
	beforeTurn             func(ctx context.Context, threadID string, req *harness.TurnRequest) (afterTurn func())
	onQueueSteer           func(ctx context.Context, threadID, messageID string) bool
	diffObserver           func(threadID string, changes []git.FileChange)
	diffThrottle           func(ctx context.Context) (release func(), err error)
	sessionCacheGeneration string
	onTurnStart            func(threadID, messageID string, req harness.TurnRequest)
	onTurnFinish           func(threadID, messageID string, outcome harness.Outcome)
	onPlan                 func(threadID, messageID string, steps []PlanStep)
	onBackgroundTasks      func(threadID string, tasks []harness.BackgroundTask)
	onGoal                 func(threadID, messageID string, goal *harness.Goal, errText string)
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
	indexRevision          atomic.Uint64
	threadRevisions        sync.Map // map[string]*atomic.Uint64
	messageRevisions       sync.Map // map[string]*atomic.Uint64 keyed threadID+"\x00"+messageID
	repoRevisions          sync.Map // map[string]*atomic.Uint64
}

// NewEngine loads persisted Cove preferences/threads, subscribes to adapter
// out-of-band interactions for its lifetime, and returns a ready headless
// Engine. Hosts own hook transport; Engine never starts an HTTP hook server.
func NewEngine(opts Options) (*Engine, error) {
	if opts.Harnesses == nil {
		return nil, fmt.Errorf("%w: core.Options.Harnesses must be provided", ErrHarnessRegistryRequired)
	}
	prefs := config.DefaultPreferences()
	if opts.InitialPrefs != nil {
		prefs = *opts.InitialPrefs
	} else if opts.PrefsPath != "" {
		loaded, err := config.Load(opts.PrefsPath)
		if err != nil {
			return nil, fmt.Errorf("load preferences: %w", err)
		}
		prefs = loaded
	}
	if opts.PrefsPath != "" {
		// Migrate legacy inline history into split per-thread files before the
		// Engine becomes the single writer; SaveIndex strips inline messages.
		for _, th := range prefs.Threads {
			if len(th.Messages) > 0 && !config.HasThreadMessagesFile(opts.PrefsPath, th.ID) {
				if err := config.SaveThreadMessages(opts.PrefsPath, th.ID, th.Messages); err != nil {
					return nil, fmt.Errorf("migrate thread %s: %w", th.ID, err)
				}
			}
		}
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

	for _, st := range prefs.Threads {
		if strings.TrimSpace(st.Provider) == "" {
			continue
		}
		if _, err := resolveHarnessFromRegistry(opts.Harnesses, st.Provider); err != nil {
			return nil, fmt.Errorf("load thread %q: %w", st.ID, err)
		}
	}
	normalizePrefsHarnessSettings(&prefs, opts.Harnesses)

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
		harnesses:              opts.Harnesses,
		hostMaintenance:        opts.HostMaintenance,
		resolvingRefs:          map[harness.InteractionRef]bool{},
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
		outOfBandHandler:       opts.OutOfBandInteractions,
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

	if e.journal != nil {
		e.resumeJournals()
	}
	// Subscribe to adapter out-of-band interactions for the Engine lifetime.
	// Requests matching a Cove thread become canonical pending interactions;
	// others route to the optional host handler or are rejected.
	e.oobUnsubscribe = opts.Harnesses.SubscribeInteractions(e.handleOutOfBandInteraction)

	return e, nil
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
	unsubscribe := e.oobUnsubscribe
	e.oobUnsubscribe = nil
	runs := make([]*activeRun, 0, len(e.activeRuns))
	var persistErr error
	var cleanupQuestions []Questionnaire
	var cleanupApprovals []cleanupApproval
	activeThreadIDs := make(map[string]bool, len(e.activeRuns))
	for id := range e.activeRuns {
		activeThreadIDs[id] = true
	}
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
						msg.Outcome = string(harness.OutcomeCancelled)
					}
					removed := slices.Clone(msg.Questions)
					cancelPendingQuestions(removed)
					cleanupQuestions = append(cleanupQuestions, removed...)
					msg.Questions = nil
					if len(removed) > 0 {
						e.recordSkippedQuestionsLocked(id, msg, removed)
					}
				}
				th.Status = "ready"
				th.Tasks = nil
				th.UpdatedAt = time.Now().UTC()
			}
			// Keep the active run registered while snapshotting so journal runs
			// retain their BackgroundRun pointer for handoff on next attach.
			if err := e.persistThreadMessagesLocked(th); err != nil && persistErr == nil {
				persistErr = err
			}
		}
		delete(e.activeRuns, id)
	}
	// Clear every pending approval on close and reject the backing adapter
	// interactions after unlocking so no hook/RPC waiter is left hanging.
	pendingApprovals := slices.Clone(e.approvals)
	e.approvals = nil
	for _, ap := range pendingApprovals {
		if ap != nil && ap.Decision == "" {
			cleanupApprovals = append(cleanupApprovals, cleanupApprovalFrom(ap))
		}
	}
	// Clear blocking questionnaires on non-active threads (for example an
	// out-of-band question) with skipped history.
	for _, th := range e.threads {
		if th == nil || activeThreadIDs[th.ID] {
			continue
		}
		changed := th.Status == "waiting"
		if changed {
			th.Status = "ready"
		}
		for mi := range th.Messages {
			msg := &th.Messages[mi]
			if len(msg.Questions) == 0 {
				continue
			}
			var removed []Questionnaire
			kept := msg.Questions[:0]
			for _, q := range msg.Questions {
				if !q.Async {
					removed = append(removed, q)
					continue
				}
				kept = append(kept, q)
			}
			if len(removed) == 0 {
				continue
			}
			msg.Questions = slices.Clone(kept)
			appendSkippedQuestions(msg, removed)
			cleanupQuestions = append(cleanupQuestions, removed...)
			changed = true
		}
		if changed {
			th.UpdatedAt = time.Now().UTC()
			if err := e.persistThreadMessagesLocked(th); err != nil && persistErr == nil {
				persistErr = err
			}
		}
	}
	if err := e.persistLocked(); err != nil && persistErr == nil {
		persistErr = err
	}
	e.mu.Unlock()

	if unsubscribe != nil {
		unsubscribe()
	}
	for _, run := range runs {
		if run.journal != nil {
			// Detach the journal reader without cancelling the provider turn.
			run.cancel()
		} else {
			run.stop()
		}
	}
	rejectCleanupApprovals(cleanupApprovals)
	cancelQuestionInteractions(cleanupQuestions)
	var closeErr error
	e.bgWG.Wait()
	if e.deltas != nil {
		e.deltas.stop()
	}
	if closeErr == nil && persistErr != nil {
		closeErr = wrapPersistFailure(persistErr)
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
	e.recordEventRevision(kind, payload)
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

// SetNotifier attaches or updates the push notifier (e.g. APNs client).
func (e *Engine) SetNotifier(n Notifier) {
	e.mu.Lock()
	e.notifier = n
	e.mu.Unlock()
}

// SetJournal installs or clears the detached background-run journal adapter.
// When a journal is present, new turns submit through it instead of starting a
// local runner process in this Engine process.
func (e *Engine) SetJournal(j RunJournal) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.journal = j
	closed := e.closed
	e.mu.Unlock()
	if j != nil && !closed {
		e.resumeJournals()
	}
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

// UpdatePresentation is the narrow UI presentation-state mutation path. It
// applies UI-owned fields under the Engine lock without touching host-owned
// settings (WorktreeRoot, RunSetupScript, EnabledAgents, DefaultModels), so an
// async desktop save cannot clobber UpdateHostSettings changes.
func (e *Engine) UpdatePresentation(p config.Presentation) error {
	e.mu.Lock()
	persistSnap := e.snapshotPersistLocked()
	prevPrefs := e.prefs
	p.ApplyTo(&e.prefs)
	if err := e.persistLocked(); err != nil {
		e.prefs = prevPrefs
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return wrapPersistFailure(err)
	}
	e.mu.Unlock()
	return nil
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
	generation = strings.TrimSpace(generation)
	var provider string
	changed := false
	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		if th.CacheGeneration != generation {
			changed = true
			provider = th.Provider
		}
		th.CacheGeneration = generation
		e.bumpThreadRevision(threadID)
	}
	e.mu.Unlock()
	if changed && provider != "" {
		e.releaseThreads(context.Background(), []string{threadID}, map[string]string{threadID: provider})
	}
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
			prev := e.repos[i]
			persistSnap := e.snapshotPersistLocked()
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
			if err := e.persistLocked(); err != nil {
				e.repos[i] = prev
				e.restorePersistLocked(persistSnap)
				e.mu.Unlock()
				return Repo{}, wrapPersistFailure(err)
			}
			e.bumpRepoRevision(rep.ID)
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
	persistSnap := e.snapshotPersistLocked()
	prevRepos := slices.Clone(e.repos)
	e.repos = append(e.repos, repo)
	if err := e.persistLocked(); err != nil {
		e.repos = prevRepos
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Repo{}, wrapPersistFailure(err)
	}
	e.bumpRepoRevision(repo.ID)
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

// Snapshot returns a consistent copy of all repos, threads, pending/recent approvals, and current event seq.
func (e *Engine) Snapshot() Snapshot {
	// Harness status/catalog probing stays outside the engine lock so a
	// snapshot cannot stall active turns and approvals.
	runtimeInfo := e.loadHarnessRuntimeInfo(context.Background(), harness.CatalogScope{})
	e.mu.RLock()
	defer e.mu.RUnlock()

	repos := slices.Clone(e.repos)
	threads := make([]Thread, 0, len(e.threads))
	for _, t := range e.threads {
		cp := cloneThread(t, false)
		e.attachCachedCommandsLocked(&cp)
		threads = append(threads, cp)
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
		Agents:    e.agentCatalogFromRuntimeLocked(runtimeInfo),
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

// ConvertPermissionChoices uses the same choices as the desktop composer.
// Deprecated: retained as a UI compatibility seam until consumers migrate to
// Harness adapter catalogs.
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
			e.attachCachedCommandsLocked(&snapshot)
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
	adapter, err := e.resolveHarness(in.Provider)
	if err != nil {
		return Thread{}, err
	}
	provider := adapter.ID()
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

	modelID := ""
	if in.ModelID != nil {
		modelID = strings.TrimSpace(*in.ModelID)
	}
	serviceTier := ""
	if in.ServiceTier != nil {
		serviceTier = strings.TrimSpace(*in.ServiceTier)
	}
	selection, err := e.normalizeThreadSelection(ctx, adapter, harness.CatalogScope{WorkspaceDir: worktreePath}, harness.OptionSelection{
		Model:          harness.ModelID(modelID),
		Effort:         harness.EffortID(strings.TrimSpace(in.Effort)),
		PermissionMode: harness.PermissionModeID(strings.TrimSpace(in.PermissionMode)),
		ServiceTier:    harness.ServiceTierID(serviceTier),
	}, true)
	if err != nil {
		return Thread{}, err
	}
	modelLabel := strings.TrimSpace(in.Model)
	if in.ModelID != nil {
		modelLabel = strings.TrimSpace(in.ModelLabel)
		if modelLabel == "" {
			modelLabel = string(selection.Model)
		}
	}
	discoveredCommands := e.discoverCommandsForAdapter(ctx, adapter, worktreePath)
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
		ModelID:        string(selection.Model),
		Effort:         string(selection.Effort),
		ServiceTier:    string(selection.ServiceTier),
		serviceTier:    string(selection.ServiceTier),
		PermissionMode: agent.PermissionMode(selection.PermissionMode),
		Status:         "ready",
		UpdatedAt:      time.Now().UTC(),
	}

	e.mu.Lock()
	if len(discoveredCommands) > 0 {
		th.AvailableCommands = append([]agent.SlashCommand{}, discoveredCommands...)
		e.recordCachedCommandsLocked(string(provider), worktreePath, discoveredCommands)
	}
	persistSnap := e.snapshotPersistLocked()
	prevThreads := e.threads
	e.threads = append([]*Thread{th}, e.threads...)
	if err := e.persistLocked(); err != nil {
		e.threads = prevThreads
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Thread{}, wrapPersistFailure(err)
	}
	created := cloneThread(th, true)
	e.attachCachedCommandsLocked(&created)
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
	threadSnap := cloneThreadForRollback(th)
	transcriptChanged := false
	var bumpedMessageIDs []string
	resolvedQuestion := false
	var asyncInteraction *Questionnaire
	if isAsyncQuestionID(questionID) && len(th.Messages) > 0 {
		answered := false
		answeredMessageID := ""
		for mi := len(th.Messages) - 1; mi >= 0; mi-- {
			replyText, resolvedQ, qErr := th.Messages[mi].takeAsyncAnswer(questionID, answer)
			if qErr == ErrQuestionClosed {
				continue
			}
			err = qErr
			answered = true
			answeredMessageID = th.Messages[mi].ID
			if qErr == nil {
				text = replyText
				th.Messages[mi].QuestionHistory = append(th.Messages[mi].QuestionHistory,
					questionHistoryEntry(resolvedQ, answer.Answers, answer.Cancel))
				if resolvedQ.interactionAdapter != nil && resolvedQ.interactionRef != nil {
					copied := resolvedQ
					asyncInteraction = &copied
				}
			}
			break
		}
		if !answered {
			err = ErrQuestionClosed
		}
		if err != nil {
			e.mu.Unlock()
			return Message{}, err
		}
		transcriptChanged = true
		bumpedMessageIDs = append(bumpedMessageIDs, answeredMessageID)
		if answer.Cancel {
			if commitErr := e.commitThreadLocked(th, threadSnap, true); commitErr != nil {
				e.mu.Unlock()
				return Message{}, commitErr
			}
			e.bumpMessageRevision(threadID, answeredMessageID)
			e.mu.Unlock()
			resolveQuestionInteraction(asyncInteraction, answer)
			e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
			return Message{}, nil
		}
		resolvedQuestion = true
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
		realLast := &th.Messages[len(th.Messages)-1]
		realLast.QuestionHistory = append(realLast.QuestionHistory,
			questionHistoryEntry(question, answer.Answers, false))
		transcriptChanged = true
		bumpedMessageIDs = append(bumpedMessageIDs, realLast.ID)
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
	var normalizedPermission agent.PermissionMode
	if strings.TrimSpace(in.PermissionMode) != "" {
		adapter, resolveErr := resolveHarnessFromRegistry(e.harnesses, th.Provider)
		if resolveErr != nil {
			e.mu.Unlock()
			return Message{}, resolveErr
		}
		mode, normErr := e.normalizePermissionInput(ctx, adapter, harness.CatalogScope{WorkspaceDir: th.WorktreePath}, in.PermissionMode)
		if normErr != nil {
			e.mu.Unlock()
			return Message{}, normErr
		}
		normalizedPermission = agent.PermissionMode(mode)
	}
	userMsg := Message{
		ID:              "msg-" + randomHex(4),
		Role:            "user",
		Text:            text,
		AttachedSummary: attachedSummary,
		PermissionMode:  normalizedPermission,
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
	in.Attachments = nil
	if th.Unread {
		th.Unread = false
	}
	if e.activeRuns[threadID] != nil || th.Status == "running" {
		in.QuotedFiles = slices.Clone(in.QuotedFiles)
		th.queue = append(th.queue, queuedMessage{message: userMsg, input: in, attachments: attachments})
		if commitErr := e.commitThreadLocked(th, threadSnap, transcriptChanged); commitErr != nil {
			e.mu.Unlock()
			return Message{}, commitErr
		}
		accepted = true
		for _, id := range bumpedMessageIDs {
			e.bumpMessageRevision(threadID, id)
		}
		e.mu.Unlock()
		resolveQuestionInteraction(asyncInteraction, answer)
		if resolvedQuestion {
			e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
		}
		e.publishEvent("thread.queue", map[string]string{"thread_id": threadID})
		return userMsg, nil
	}
	accepted = true
	startErr := e.startTurnLocked(ctx, th, userMsg, in, attachments, resolvedQuestion, &threadSnap)
	resolveQuestionInteraction(asyncInteraction, answer)
	return userMsg, startErr
}

// startTurnLocked reserves the turn before releasing e.mu so concurrent sends queue behind it.
func (e *Engine) startTurnLocked(ctx context.Context, th *Thread, userMsg Message, in SendMessageInput, attachments []StagedAttachment, resolvedQuestion bool, rollback *Thread) error {
	newTurnJournal := journalForNewTurns(e.journal)
	adapter, err := e.resolveHarness(th.Provider)
	if err != nil {
		e.mu.Unlock()
		if resolvedQuestion {
			e.publishEvent("question.resolved", map[string]string{"thread_id": th.ID})
		}
		return err
	}
	threadSnap := cloneThreadForRollback(th)
	if rollback != nil {
		threadSnap = *rollback
	}
	threadID := th.ID
	assistantID := "msg-" + randomHex(4)
	assistantMsg := Message{
		ID:          assistantID,
		Role:        "assistant",
		IsStreaming: true,
	}
	// Optional questions stay actionable only on the latest reply.
	skippedQuestionMessageID := ""
	if n := len(th.Messages); n > 0 {
		if len(th.Messages[n-1].Questions) > 0 {
			removed := slices.Clone(th.Messages[n-1].Questions)
			th.Messages[n-1].Questions = nil
			appendSkippedQuestions(&th.Messages[n-1], removed)
			skippedQuestionMessageID = th.Messages[n-1].ID
			expired := slices.Clone(removed)
			go cancelQuestionInteractions(expired)
		}
	}
	th.Messages = append(th.Messages, userMsg, assistantMsg)
	th.Status = "running"
	th.Snippet = "工作中…"
	th.UpdatedAt = time.Now().UTC()

	if userMsg.PermissionMode != "" {
		th.PermissionMode = userMsg.PermissionMode
	}
	forkSession := th.ForkPending && strings.TrimSpace(th.SessionID) != ""
	if forkSession {
		th.ForkPending = false
	}
	req := e.buildTurnRequest(adapter, th, userMsg, in, attachments, forkSession)
	// Register the turn before BeginTurn, which may block or emit events synchronously.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	run := &activeRun{
		messageID: assistantID, cancel: cancel, startedAt: th.UpdatedAt,
		input: in, userMsg: userMsg, attachments: attachments, forkSession: forkSession,
	}
	if newTurnJournal != nil {
		legacyReq := e.legacyJournalRunRequest(adapter, req)
		run.journal = newJournalRun(legacyReq, run.startedAt)
		run.journalRunner = newTurnJournal
	} else {
		run.adapter = adapter
	}
	beforeTurn := e.beforeTurn
	e.activeRuns[threadID] = run
	e.bgWG.Add(1)

	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		if e.activeRuns[threadID] == run {
			delete(e.activeRuns, threadID)
		}
		e.bgWG.Done()
		cancel()
		e.mu.Unlock()
		return err
	}
	e.bumpMessageRevision(threadID, userMsg.ID)
	e.bumpMessageRevision(threadID, assistantID)
	if skippedQuestionMessageID != "" {
		e.bumpMessageRevision(threadID, skippedQuestionMessageID)
	}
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
		if hook := e.onTurnStart; hook != nil && beforeTurn == nil {
			hook(threadID, assistantID, cloneTurnRequest(req))
		}
		journal := run.journalRunner
		journalID := run.journal.ID
		if journal == nil {
			e.applyTurnBeginError(threadID, assistantID, errors.New("run journal unavailable"))
			e.finishTurn(threadID, run)
			cancel()
			e.bgWG.Done()
			return nil
		}
		// Run the same pre-turn hook and baseline capture as foreground turns,
		// then persist the final decorated request before submitting it off the
		// engine/UI caller thread. Failures surface through the normal lifecycle.
		go func() {
			currentAdapter := adapter
			if beforeTurn != nil {
				preview := cloneTurnRequest(req)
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
					return
				}
				e.mu.Lock()
				var persistErr error
				if cur := e.findThreadLocked(threadID); cur != nil {
					if resolved, resolveErr := e.resolveHarness(cur.Provider); resolveErr == nil {
						currentAdapter = resolved
					}
					req = e.buildTurnRequest(currentAdapter, cur, run.userMsg, run.input, run.attachments, run.forkSession)
					if e.activeRuns[threadID] == run && run.journal != nil {
						threadSnap := cloneThreadForRollback(cur)
						setJournalRunRequest(run.journal, e.legacyJournalRunRequest(currentAdapter, req))
						persistErr = e.commitThreadLocked(cur, threadSnap, true)
					}
				}
				e.mu.Unlock()
				if persistErr != nil {
					e.applyTurnBeginError(threadID, assistantID, persistErr)
					e.finishTurn(threadID, run)
					cancel()
					e.bgWG.Done()
					return
				}
			}
			if hook := e.onTurnStart; hook != nil && runCtx.Err() == nil {
				hook(threadID, assistantID, cloneTurnRequest(req))
			}
			if err := journal.Submit(runCtx, journalID, e.legacyJournalRunRequest(currentAdapter, req)); err != nil {
				e.applyTurnBeginError(threadID, assistantID, err)
				e.finishTurn(threadID, run)
				cancel()
				e.bgWG.Done()
				return
			}
			e.watchJournal(runCtx, threadID, run)
		}()
		return nil
	}
	launch := func(req harness.TurnRequest) error {
		if beforeTurn != nil {
			preview := cloneTurnRequest(req)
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
			// Engine remains the only owner of request construction.
			e.mu.RLock()
			if cur := e.findThreadLocked(threadID); cur != nil {
				curAdapter := adapter
				if resolved, resolveErr := e.resolveHarness(cur.Provider); resolveErr == nil {
					curAdapter = resolved
				}
				req = e.buildTurnRequest(curAdapter, cur, run.userMsg, run.input, run.attachments, run.forkSession)
			}
			e.mu.RUnlock()
		}
		if hook := e.onTurnStart; hook != nil && runCtx.Err() == nil {
			hook(threadID, assistantID, cloneTurnRequest(req))
		}
		handle, err := adapter.BeginTurn(runCtx, req, func(ev harness.Event) {
			e.mu.RLock()
			messageID := ""
			if cur := e.activeRuns[threadID]; cur == run {
				messageID = cur.messageID
			}
			e.mu.RUnlock()
			if messageID != "" {
				e.applyEngineEvent(threadID, messageID, ev)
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
			e.applyTurnBeginError(threadID, assistantID, err)
			e.finishTurn(threadID, run)
			return err
		}

		e.mu.Lock()
		stillActive := e.activeRuns[threadID] == run
		if stillActive {
			run.run = handle
		}
		e.mu.Unlock()
		if !stillActive && handle != nil {
			handle.Cancel()
		}

		go func() {
			defer e.bgWG.Done()
			defer cancel()
			var completion harness.Completion
			if handle != nil {
				completion = <-handle.Done()
			} else {
				completion = harness.Completion{Outcome: harness.OutcomeFailed, Err: "harness returned nil run"}
			}
			e.applyCompletion(threadID, assistantID, run, completion)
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
	threadSnap := cloneThreadForRollback(th)
	prevApprovals := cloneApprovalsForRollback(e.approvals)
	delete(e.activeRuns, threadID)
	th.Status = "ready"
	th.Snippet = "已取消运行"
	th.Tasks = nil
	th.UpdatedAt = time.Now().UTC()
	bumpedMessageIDs := []string{}
	var cancelledQuestions []Questionnaire
	if len(th.Messages) > 0 {
		message := &th.Messages[len(th.Messages)-1]
		message.IsStreaming = false
		removed := slices.Clone(message.Questions)
		cancelPendingQuestions(removed)
		cancelledQuestions = removed
		message.Questions = nil
		if len(removed) > 0 {
			appendSkippedQuestions(message, removed)
		}
		bumpedMessageIDs = append(bumpedMessageIDs, message.ID)
	}
	cleanupApprovals := e.clearPendingApprovalsLocked(func(ap *Approval) bool { return ap.ThreadID == threadID })
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		if run != nil {
			e.activeRuns[threadID] = run
		}
		e.approvals = prevApprovals
		e.mu.Unlock()
		return err
	}
	for _, id := range bumpedMessageIDs {
		e.bumpMessageRevision(threadID, id)
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	stopped := cloneThread(th, false)
	e.mu.Unlock()

	run.stop()
	rejectCleanupApprovals(cleanupApprovals)
	cancelQuestionInteractions(cancelledQuestions)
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
		e.onTurnFinish(threadID, messageID, harness.OutcomeCancelled)
	}
	return nil
}

// UpdateThread updates thread metadata, model/effort, permission mode, pin state,
// custom title, or shared unread state.
func (e *Engine) UpdateThread(ctx context.Context, threadID string, in UpdateThreadInput) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return Thread{}, ErrThreadNotFound
	}
	providerRaw, worktreePath := th.Provider, th.WorktreePath
	e.mu.RUnlock()
	adapter, err := e.resolveHarness(providerRaw)
	if err != nil {
		return Thread{}, err
	}
	scope := harness.CatalogScope{WorkspaceDir: worktreePath}
	metaOnly := in.Unread != nil || in.Pinned != nil || in.CustomTitle != nil || in.PermissionMode != nil || in.ServiceTier != nil
	var normalizedPermission *string
	if in.PermissionMode != nil {
		mode, err := e.normalizePermissionInput(ctx, adapter, scope, *in.PermissionMode)
		if err != nil {
			return Thread{}, err
		}
		value := string(mode)
		normalizedPermission = &value
	}
	var normalizedTier *string
	if in.ServiceTier != nil {
		selection, err := normalizeHarnessSelection(ctx, adapter, scope, harness.OptionSelection{
			ServiceTier: harness.ServiceTierID(strings.TrimSpace(*in.ServiceTier)),
		})
		if err != nil {
			return Thread{}, err
		}
		value := string(selection.ServiceTier)
		normalizedTier = &value
	}
	modelBlock := !metaOnly || strings.TrimSpace(in.ModelID) != "" || strings.TrimSpace(in.ModelLabel) != "" || strings.TrimSpace(in.Effort) != ""
	var normalizedModelID, normalizedEffort string
	if modelBlock {
		selection, err := normalizeHarnessSelection(ctx, adapter, scope, harness.OptionSelection{
			Model:  harness.ModelID(strings.TrimSpace(in.ModelID)),
			Effort: harness.EffortID(strings.TrimSpace(in.Effort)),
		})
		if err != nil {
			return Thread{}, err
		}
		normalizedModelID = string(selection.Model)
		normalizedEffort = string(selection.Effort)
	}

	e.mu.Lock()
	th = e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	threadSnap := cloneThreadForRollback(th)
	if in.Unread != nil {
		th.Unread = *in.Unread
	}
	if in.Pinned != nil {
		th.Pinned = *in.Pinned
	}
	if in.CustomTitle != nil {
		th.customTitle = strings.TrimSpace(*in.CustomTitle)
		th.CustomTitle = th.customTitle
	}
	if normalizedPermission != nil {
		th.PermissionMode = agent.PermissionMode(*normalizedPermission)
	}
	if modelBlock {
		if th.ModelID != normalizedModelID {
			th.serviceTier = ""
			th.ServiceTier = ""
		}
		th.Provider = string(adapter.ID())
		th.ModelID = normalizedModelID
		if lbl := strings.TrimSpace(in.ModelLabel); lbl != "" {
			th.Model = lbl
		} else if th.ModelID != "" {
			th.Model = th.ModelID
		} else {
			th.Model = adapter.Display().Label
		}
		th.Effort = normalizedEffort
	}
	if normalizedTier != nil {
		th.serviceTier = *normalizedTier
		th.ServiceTier = *normalizedTier
	}
	if !metaOnly || in.CustomTitle != nil || in.PermissionMode != nil || in.ServiceTier != nil {
		th.UpdatedAt = time.Now().UTC()
	}
	if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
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
	persistSnap := e.snapshotPersistLocked()
	prevThreads := slices.Clone(e.threads)
	prevRuns := make(map[string]*activeRun, len(e.activeRuns))
	for id, run := range e.activeRuns {
		prevRuns[id] = run
	}
	run := e.activeRuns[threadID]
	delete(e.activeRuns, threadID)
	releaseProviders := map[string]string{}
	for _, t := range e.threads {
		if removeIDs[t.ID] {
			releaseProviders[t.ID] = t.Provider
		}
	}
	e.threads = slices.DeleteFunc(e.threads, func(t *Thread) bool { return removeIDs[t.ID] })
	e.prunePending = true
	for id := range removeIDs {
		delete(e.dirtyThreads, id)
	}
	if err := e.persistLocked(); err != nil {
		e.threads = prevThreads
		e.activeRuns = prevRuns
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return wrapPersistFailure(err)
	}
	e.mu.Unlock()

	if run != nil {
		run.stop()
	}
	deletedIDs := make([]string, 0, len(removeIDs))
	for id := range removeIDs {
		deletedIDs = append(deletedIDs, id)
	}
	slices.Sort(deletedIDs)
	if closer, ok := e.journal.(interface{ CloseThread(string) }); ok {
		for _, id := range deletedIDs {
			closer.CloseThread(id)
		}
	}
	e.releaseThreads(ctx, deletedIDs, releaseProviders)
	e.publishEvent("workspace.updated", map[string]any{
		"deleted_thread_id":  threadID,
		"deleted_thread_ids": deletedIDs,
	})
	return nil
}

func (e *Engine) releaseThreads(ctx context.Context, threadIDs []string, providers map[string]string) {
	if e == nil || e.harnesses == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, threadID := range threadIDs {
		provider := providers[threadID]
		if strings.TrimSpace(provider) == "" {
			continue
		}
		adapter, err := e.resolveHarness(provider)
		if err != nil || adapter == nil {
			continue
		}
		adapter.ReleaseThread(ctx, threadID)
	}
}

// ReleaseThread asks the thread's Harness adapter to release any pooled
// process/state bound to threadID (for example after closing a TUI worker).
func (e *Engine) ReleaseThread(threadID string) {
	if e == nil || threadID == "" {
		return
	}
	e.mu.RLock()
	provider := ""
	if th := e.findThreadLocked(threadID); th != nil {
		provider = th.Provider
	}
	e.mu.RUnlock()
	if provider == "" {
		return
	}
	e.releaseThreads(context.Background(), []string{threadID}, map[string]string{threadID: provider})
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

// ResolveApproval answers an open interactive or out-of-band approval gate.
// Adapter-backed approvals resolve through the opaque InteractionRef with
// idempotent accepted/already-resolved/not-found status mapping; journal-backed
// approvals deliver through their legacy control handle.
func (e *Engine) ResolveApproval(approvalID, decision string) (Approval, error) {
	norm := normalizeDecision(decision)
	agentDec := agent.ApprovalAllowOnce
	harnessDec := harness.ApprovalAllowOnce
	approvedBool := true
	switch norm {
	case "always_allowed":
		agentDec = agent.ApprovalAllowAlways
		harnessDec = harness.ApprovalAllowAlways
	case "denied":
		agentDec = agent.ApprovalDeny
		harnessDec = harness.ApprovalDeny
		approvedBool = false
	}

	findTarget := func() *Approval {
		for _, a := range e.approvals {
			if a.ID == approvalID {
				return a
			}
		}
		return nil
	}

	e.mu.Lock()
	target := findTarget()
	if target == nil {
		e.mu.Unlock()
		return Approval{}, ErrApprovalNotFound
	}
	if target.Decision != "" {
		e.mu.Unlock()
		return Approval{}, ErrApprovalResolved
	}
	var (
		interactionAdapter harness.Adapter
		interactionRef     *harness.InteractionRef
		journalHandle      *agent.RunHandle
	)
	if target.interactionAdapter != nil && target.interactionRef != nil {
		interactionAdapter = target.interactionAdapter
		ref := *target.interactionRef
		interactionRef = &ref
	}
	if run := e.activeRuns[target.ThreadID]; run != nil && run.journalHandle != nil {
		journalHandle = run.journalHandle
	}
	if interactionAdapter != nil && interactionRef != nil {
		e.resolvingRefs[*interactionRef] = true
		e.mu.Unlock()
		status, resolveErr := interactionAdapter.ResolveInteraction(context.Background(), *interactionRef, harness.InteractionResponse{
			Approval: &harness.ApprovalResponse{Decision: harnessDec},
		})
		e.mu.Lock()
		delete(e.resolvingRefs, *interactionRef)
		if resolveErr != nil {
			e.mu.Unlock()
			return Approval{}, resolveErr
		}
		switch status {
		case harness.ResolutionAccepted, harness.ResolutionAlreadyResolved:
		case harness.ResolutionNotFound:
			prevApprovals := cloneApprovalsForRollback(e.approvals)
			persistSnap := e.snapshotPersistLocked()
			e.approvals = slices.DeleteFunc(slices.Clone(e.approvals), func(a *Approval) bool { return a != nil && a.ID == approvalID })
			if err := e.persistLocked(); err != nil {
				e.approvals = prevApprovals
				e.restorePersistLocked(persistSnap)
				e.mu.Unlock()
				return Approval{}, wrapPersistFailure(err)
			}
			e.mu.Unlock()
			return Approval{}, ErrApprovalNotFound
		default:
			e.mu.Unlock()
			return Approval{}, ErrApprovalNotFound
		}
		target = findTarget()
		if target == nil {
			e.mu.Unlock()
			return Approval{}, ErrApprovalNotFound
		}
		if target.Decision != "" {
			e.mu.Unlock()
			return Approval{}, ErrApprovalResolved
		}
	}
	persistSnap := e.snapshotPersistLocked()
	prevDecision := target.Decision
	th := e.findThreadLocked(target.ThreadID)
	var threadSnap Thread
	if th != nil {
		threadSnap = cloneThreadForRollback(th)
	}
	target.Decision = norm
	threadID := target.ThreadID
	resolved := *target
	deliveryApprovalID := target.ID
	if deliveryApprovalID == "" {
		deliveryApprovalID = approvalID
	}
	outcome := "approved"
	if norm == "denied" {
		outcome = "denied"
	}
	messageID := ""

	if th != nil {
		historyMessageID := target.MessageID
		var msg *Message
		for i := range th.Messages {
			if th.Messages[i].ID == historyMessageID {
				msg = &th.Messages[i]
				break
			}
		}
		if msg == nil && len(th.Messages) > 0 {
			msg = &th.Messages[len(th.Messages)-1]
		}
		if msg != nil {
			msg.Approvals = append(msg.Approvals, config.SavedApproval{
				ToolID: target.ToolID, Headline: target.Command, Decision: norm,
			})
			messageID = msg.ID
			for i := range msg.Tools {
				tool := &msg.Tools[i]
				if target.ToolID != "" && tool.ID == target.ToolID ||
					target.ToolID == "" && target.Command != "" && (tool.Command == target.Command || tool.Label == target.Command) {
					tool.Approval = outcome
				}
			}
		}
		active := e.activeRuns[threadID] != nil
		stillWaiting := e.hasPendingApprovalLocked(threadID) ||
			len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion()
		switch {
		case active && stillWaiting:
			th.Status = "waiting"
		case active:
			th.Status = "running"
			if approvedBool {
				th.Snippet = "已允许执行，Agent 继续运行中…"
			} else {
				th.Snippet = "命令已拒绝，Agent 继续运行中…"
			}
		default:
			th.Status = "ready"
			if approvedBool {
				th.Snippet = "已允许执行，Agent 继续运行中…"
			} else {
				th.Snippet = "命令已拒绝，等待进一步指示"
			}
		}
		th.UpdatedAt = time.Now().UTC()
		if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
			target.Decision = prevDecision
			e.restorePersistLocked(persistSnap)
			e.mu.Unlock()
			return Approval{}, err
		}
		if messageID != "" {
			e.bumpMessageRevision(threadID, messageID)
		}
	} else if err := e.persistLocked(); err != nil {
		target.Decision = prevDecision
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Approval{}, wrapPersistFailure(err)
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	thSnap := e.findThreadSnapshotLocked(threadID)
	e.mu.Unlock()

	if interactionAdapter == nil || interactionRef == nil {
		if journalHandle != nil {
			_ = journalHandle.ResolveApproval(deliveryApprovalID, agentDec)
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
		threadSnap := cloneThreadForRollback(th)
		th.PRNumber = res.Number
		th.PRURL = res.URL
		th.Status = "ready"
		th.Snippet = fmt.Sprintf("PR %s 已创建", res.Number)
		th.UpdatedAt = time.Now().UTC()
		if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
			e.mu.Unlock()
			return PRResult{}, err
		}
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

func (e *Engine) registerApprovalWithInteraction(threadID, assistantID, approvalID, toolName, command, toolID string, ref *harness.InteractionRef, adapter harness.Adapter) bool {
	if approvalID == "" && ref != nil {
		approvalID = ref.ID
	}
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
	repoName, branch, relPath, provider := "cove", "main", ".", ""
	var thSnap *Thread
	var threadSnap Thread
	prevApprovals := cloneApprovalsForRollback(e.approvals)
	persistSnap := e.snapshotPersistLocked()
	if th != nil {
		threadSnap = cloneThreadForRollback(th)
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
	}

	runMessageID := assistantID
	messageID := assistantID
	if run := e.activeRuns[threadID]; run != nil {
		if runMessageID == "" {
			runMessageID = run.messageID
		}
		if messageID == "" {
			messageID = run.messageID
		}
	}
	if messageID == "" && th != nil && len(th.Messages) > 0 {
		messageID = th.Messages[len(th.Messages)-1].ID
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
		MessageID:            messageID,
		ToolID:               toolID,
		runMessageID:         runMessageID,
	}
	if ref != nil {
		copied := *ref
		ap.interactionRef = &copied
		ap.interactionAdapter = adapter
	}
	e.approvals = append([]*Approval{ap}, e.approvals...)
	if th != nil {
		if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
			e.approvals = prevApprovals
			e.mu.Unlock()
			return false
		}
		snap := cloneThread(th, false)
		thSnap = &snap
	} else if err := e.persistLocked(); err != nil {
		e.approvals = prevApprovals
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return false
	}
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

func approvalToolAndCommand(req harness.ApprovalRequest) (toolName, cmd string) {
	toolName = strings.TrimSpace(req.Headline)
	cmd = strings.TrimSpace(req.Headline)
	foundTool := false
	foundCmd := false
	for _, param := range req.Params {
		key := strings.ToLower(strings.TrimSpace(param.Key))
		value := strings.TrimSpace(param.Value)
		if value == "" {
			continue
		}
		if key == "tool" && !foundTool {
			toolName = value
			foundTool = true
		}
		if (key == "command" || key == "cmd") && !foundCmd {
			cmd = value
			foundCmd = true
		}
	}
	if !foundTool && strings.TrimSpace(req.Headline) == "" {
		toolName = ""
	}
	return toolName, cmd
}

func sessionTitleText(raw string) string {
	title := strings.Join(strings.Fields(raw), " ")
	if len([]rune(title)) <= 48 {
		return title
	}
	return string([]rune(title)[:48]) + "…"
}

func (e *Engine) applyEngineEvent(threadID, assistantID string, ev harness.Event) {
	if requested, ok := ev.(harness.InteractionRequested); ok && requested.Request.Kind == harness.InteractionApproval && requested.Request.Approval != nil {
		req := requested.Request
		toolName, cmd := approvalToolAndCommand(*req.Approval)
		var adapter harness.Adapter
		var journalBacked bool
		e.mu.RLock()
		if run := e.activeRuns[threadID]; run != nil {
			adapter = run.adapter
			journalBacked = run.journal != nil
		}
		e.mu.RUnlock()
		if journalBacked {
			adapter = nil
		}
		ref := req.Ref
		registered := e.registerApprovalWithInteraction(threadID, assistantID, ref.ID, toolName, cmd, req.Approval.ToolID, &ref, adapter)
		if !registered && adapter != nil {
			// Never leave an adapter approval request hanging when canonical
			// registration fails (for example after Engine close).
			go rejectOutOfBandInteraction(func(response harness.InteractionResponse) (harness.ResolutionStatus, error) {
				return adapter.ResolveInteraction(context.Background(), ref, response)
			}, req)
		}
		return
	}
	if closed, ok := ev.(harness.InteractionClosed); ok {
		e.applyInteractionClosed(closed.Ref)
		return
	}

	e.mu.Lock()
	run := e.activeRuns[threadID]
	if run == nil || run.messageID != assistantID {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	if th == nil || len(th.Messages) == 0 {
		e.mu.Unlock()
		return
	}
	msg := &th.Messages[len(th.Messages)-1]
	threadSnap := cloneThreadForRollback(th)

	var pubKind string
	var pubPayload any
	var persistIndex, persistTranscript bool
	var (
		planHook       []PlanStep
		planHookSet    bool
		tasksHook      []harness.BackgroundTask
		tasksSet       bool
		goalHook       *harness.Goal
		goalHookErr    string
		goalHookSet    bool
		toolHook       ToolCall
		toolHookSet    bool
		questionNotify *Questionnaire
	)

	switch typed := ev.(type) {
	case harness.SessionBound:
		if typed.Session.ID != "" && applyThreadSessionLocked(th, typed.Session.ID, false) {
			persistIndex = true
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case harness.SessionConfigChanged:
		sessionMatches := typed.Session.ID == th.SessionID
		if typed.Session.ID == "" && th.SessionID == "" {
			sessionMatches = true
		}
		if sessionMatches {
			changed := applyThreadSessionConfigLocked(e, th, typed)
			msgDirty := false
			if typed.ContextWindow != nil && msg.Usage != nil && th.ContextWindow > 0 && msg.Usage.ContextWindow != th.ContextWindow {
				msg.Usage.ContextWindow = th.ContextWindow
				msgDirty = true
				changed = true
			}
			if changed {
				if msgDirty {
					persistTranscript = true
				}
				persistIndex = true
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case harness.CommandsChanged:
		commands := slashCommandsFromHarness(typed.Commands)
		th.AvailableCommands = append([]agent.SlashCommand{}, commands...)
		e.recordCachedCommandsLocked(th.Provider, th.WorktreePath, commands)
		persistIndex = true
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case harness.UsageUpdated:
		usage := typed.Usage
		ctxUsed := usage.ContextUsed
		ctxWin := usage.ContextWindow
		if ctxWin == 0 && th.ContextWindow > 0 {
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
			InputTokens:    usage.InputTokens,
			OutputTokens:   usage.OutputTokens,
			CachedTokens:   usage.CachedTokens,
			ThinkingTokens: usage.ThinkingTokens,
			TotalTokens:    usage.TotalTokens,
			ContextUsed:    ctxUsed,
			ContextWindow:  ctxWin,
			CostUSD:        usage.CostUSD,
		}
		if ctxUsed > 0 {
			th.ContextUsed = ctxUsed
		}
		if ctxWin > 0 {
			th.ContextWindow = ctxWin
		}
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case harness.SuggestionsUpdated:
		if len(typed.Suggestions) > 0 {
			msg.Suggestions = slices.Clone(typed.Suggestions)
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case harness.BackgroundTasksChanged:
		th.Tasks = slices.Clone(typed.Tasks)
		tasksHook = slices.Clone(th.Tasks)
		tasksSet = true
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case harness.SessionInfo:
		sessionMatches := typed.Session == nil || typed.Session.ID == "" || typed.Session.ID == th.SessionID
		if sessionMatches {
			if title := sessionTitleText(typed.Title); title != "" && title != th.Title {
				th.Title = title
				persistIndex = true
				if th.customTitle == "" {
					pubKind = "thread.updated"
					pubPayload = map[string]string{"thread_id": threadID}
				}
			}
		}
	case harness.ReasoningDelta:
		if run.applyReasoning(msg, typed) {
			pubKind = "message.thinking"
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "text": strings.TrimSpace(typed.Text)}
		}
	case harness.TextDelta:
		run.applyText(msg, typed)
		th.Snippet = truncate(strings.TrimSpace(msg.Text), 64)
		pubKind = "message.delta"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": typed.Text}
	case harness.InteractionRequested:
		req := typed.Request
		if req.Kind == harness.InteractionQuestion && req.Question != nil {
			var ref *harness.InteractionRef
			if req.Ref.ID != "" {
				copied := req.Ref
				ref = &copied
			}
			adapter := run.adapter
			if run.journal != nil {
				// Journal runs keep their detached control seam (#68 migrates it).
				adapter = nil
			}
			if adapter == nil && run.journal == nil && req.Ref.Harness != "" {
				if resolved, err := e.resolveHarness(string(req.Ref.Harness)); err == nil {
					adapter = resolved
				}
			}
			var journalResponder agent.QuestionResponder
			if adapter == nil && ref != nil && run.journalQuestions != nil {
				journalResponder = run.journalQuestions[ref.ID]
				if journalResponder == nil {
					journalResponder = run.journalQuestions[req.Ref.ID]
				}
			}
			q, added := e.applyQuestionRequestLocked(th, msg, req.Question, ref, adapter, journalResponder, "", len(msg.Text))
			if added {
				questionNotify = &q
				th.Unread = true
				persistTranscript = true
				persistIndex = true
			}
			if len(req.Question.Items) > 0 {
				pubKind = "question.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case harness.PlanUpdated:
		steps := make([]PlanStep, 0, len(typed.Steps))
		for i, st := range typed.Steps {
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
	case harness.ToolEvent:
		if tool, ok := run.applyTool(msg, typed); ok {
			switch typed.Phase {
			case harness.ToolStarted:
				th.Snippet = "执行 " + truncate(tool.Label, 48)
				pubKind = "tool.started"
			case harness.ToolUpdated:
				pubKind = "tool.updated"
			case harness.ToolFinished:
				pubKind = "tool.finished"
				toolHook = tool
				toolHookSet = true
			}
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "tool": tool}
		}
	case harness.ToolDiscarded:
		msg.Tools = slices.DeleteFunc(msg.Tools, func(tool ToolCall) bool { return tool.ID == typed.ID })
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case harness.StatusNote:
		label := strings.TrimSpace(typed.Text)
		if typed.Key != "" {
			label = i18n.Tf(e.prefs.Locale, typed.Key, typed.Args)
		}
		if label != "" {
			run.appendActivity(msg, ToolCall{ID: "status-" + randomHex(6), Kind: "status", Label: label, Output: typed.Detail})
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case harness.GoalChanged:
		if typed.Session != nil && typed.Session.ID != "" && typed.Session.ID == th.SessionID {
			goalHookSet = true
			goalHookErr = typed.Err
			if typed.Goal != nil {
				copy := *typed.Goal
				goalHook = &copy
			}
			var next *config.SavedGoal
			if typed.Goal != nil {
				cp := config.SavedGoal(*typed.Goal)
				next = &cp
			}
			if applyThreadGoalLocked(th, next) {
				persistIndex = true
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case harness.GoalUnsupported:
		run.outcome = harness.OutcomeFailed
		fallback := i18n.T(e.prefs.Locale, "goal.tuiOnly")
		msg.Text = fallback
		th.Snippet = truncate(fallback, 64)
		pubKind = "message.delta"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": fallback}
	}
	th.UpdatedAt = time.Now().UTC()
	if persistTranscript || persistIndex {
		if err := e.commitThreadLocked(th, threadSnap, persistTranscript); err != nil {
			e.mu.Unlock()
			return
		}
	}
	e.bumpMessageRevision(threadID, assistantID)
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
		evObs(threadID, assistantID, cloneHarnessEvent(ev))
	}
	if planHookSet && planObs != nil {
		planObs(threadID, assistantID, slices.Clone(planHook))
	}
	if tasksSet && tasksObs != nil {
		tasksObs(threadID, slices.Clone(tasksHook))
	}
	if goalHookSet && goalObs != nil {
		var copy *harness.Goal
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

func (e *Engine) applyInteractionClosed(ref harness.InteractionRef) {
	if ref.ID == "" {
		return
	}
	e.mu.Lock()
	if e.interactionResolvingLocked(ref) {
		e.mu.Unlock()
		return
	}
	var (
		th             *Thread
		changed        bool
		persistIndex   bool
		messageID      string
		publishKind    string
		publishPayload any
	)
	for _, candidate := range e.threads {
		if candidate == nil {
			continue
		}
		for mi := range candidate.Messages {
			msg := &candidate.Messages[mi]
			idx := -1
			for i, q := range msg.Questions {
				if q.Async {
					// Non-blocking follow-up items stay actionable until the next
					// user prompt even after the originating turn closes.
					continue
				}
				if q.interactionRef != nil && *q.interactionRef == ref {
					idx = i
					break
				}
			}
			if idx < 0 {
				continue
			}
			q := msg.Questions[idx]
			cancelPendingQuestions([]Questionnaire{q})
			threadSnap := cloneThreadForRollback(candidate)
			msg.Questions = slices.Delete(slices.Clone(msg.Questions), idx, idx+1)
			appendSkippedQuestions(msg, []Questionnaire{q})
			if !msg.hasPendingQuestion() && candidate.Status == "waiting" && !e.hasPendingApprovalLocked(candidate.ID) {
				if e.activeRuns[candidate.ID] != nil {
					candidate.Status = "running"
				} else {
					candidate.Status = "ready"
				}
			}
			candidate.UpdatedAt = time.Now().UTC()
			if err := e.commitThreadLocked(candidate, threadSnap, true); err != nil {
				e.mu.Unlock()
				return
			}
			e.bumpMessageRevision(candidate.ID, msg.ID)
			th = candidate
			changed = true
			messageID = msg.ID
			publishKind = "question.resolved"
			publishPayload = map[string]string{"thread_id": candidate.ID}
			goto questionClosed
		}
	}
questionClosed:
	_ = messageID
	if !changed {
		// Pending approvals are removed when the adapter closes an unresolved
		// interaction (for example at turn completion/cancellation).
		for i, a := range e.approvals {
			if a.interactionRef != nil && *a.interactionRef == ref && a.Decision == "" {
				prevApprovals := cloneApprovalsForRollback(e.approvals)
				persistSnap := e.snapshotPersistLocked()
				e.approvals = append(append([]*Approval{}, e.approvals[:i]...), e.approvals[i+1:]...)
				th = e.findThreadLocked(a.ThreadID)
				var threadSnap Thread
				if th != nil {
					threadSnap = cloneThreadForRollback(th)
					if th.Status == "waiting" && !e.hasPendingApprovalLocked(th.ID) &&
						!(len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion()) {
						if e.activeRuns[th.ID] != nil {
							th.Status = "running"
						} else {
							th.Status = "ready"
						}
						th.UpdatedAt = time.Now().UTC()
					}
				}
				var persistErr error
				if th != nil {
					persistErr = e.commitThreadLocked(th, threadSnap, false)
				} else {
					persistErr = e.persistLocked()
				}
				if persistErr != nil {
					e.approvals = prevApprovals
					e.restorePersistLocked(persistSnap)
				} else {
					changed = true
					persistIndex = true
					publishKind = "thread.updated"
					publishPayload = map[string]string{"thread_id": a.ThreadID}
				}
				break
			}
		}
	}
	_ = persistIndex
	var thSnap *Thread
	if changed && th != nil {
		thSnap = e.findThreadSnapshotLocked(th.ID)
		runCount, pendCount := e.countsLocked()
		notifier := e.notifier
		e.mu.Unlock()
		if publishKind != "" {
			e.publishEvent(publishKind, publishPayload)
		}
		if thSnap != nil && notifier != nil {
			notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
		}
		return
	}
	e.mu.Unlock()
}

func (e *Engine) applyCompletion(threadID, assistantID string, run *activeRun, completion harness.Completion) {
	e.mu.Lock()
	if e.activeRuns[threadID] != run {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	if th == nil || len(th.Messages) == 0 {
		e.mu.Unlock()
		return
	}
	msg := &th.Messages[len(th.Messages)-1]
	if msg.ID != assistantID {
		e.mu.Unlock()
		return
	}
	var publishKind string
	var publishPayload any
	var cancelQuestions []Questionnaire
	switch completion.Outcome {
	case harness.OutcomeFailed:
		run.outcome = harness.OutcomeFailed
		errText := firstNonEmptyStr(completion.Err, completion.Reason)
		if errText == "" {
			errText = "agent turn failed"
		}
		run.errText = errText
		cancelQuestions = e.applyFailureLocked(threadID, th, msg)
		if strings.TrimSpace(errText) != "" {
			if msg.Text != "" {
				msg.Text += "\n\n"
			}
			msg.Text += "Error: " + errText
		}
		th.Snippet = "执行失败: " + truncate(errText, 48)
		publishKind = "thread.error"
		publishPayload = map[string]any{"thread_id": threadID, "error": errText}
	case harness.OutcomeCancelled:
		if run.outcome == "" {
			run.outcome = harness.OutcomeCancelled
		}
		if completion.Reason != "" {
			run.reason = strings.TrimSpace(completion.Reason)
		}
		if msg.Outcome == "" {
			msg.Outcome = string(run.outcome)
		}
	case harness.OutcomeInterrupted:
		if run.outcome == "" {
			run.outcome = harness.OutcomeInterrupted
		}
		if completion.Reason != "" {
			run.reason = strings.TrimSpace(completion.Reason)
		}
		if msg.Outcome == "" {
			msg.Outcome = string(run.outcome)
		}
	default:
		if run.outcome == "" {
			if completion.Reason != "" {
				run.reason = strings.TrimSpace(completion.Reason)
			}
		} else if msg.Outcome == "" {
			msg.Outcome = string(run.outcome)
		}
	}
	th.UpdatedAt = time.Now().UTC()
	if publishKind == "thread.error" {
		e.bumpMessageRevision(threadID, assistantID)
	}
	e.mu.Unlock()
	cancelQuestionInteractions(cancelQuestions)
	if publishKind != "" {
		e.deltas.flushThread(threadID)
		e.publishEvent(publishKind, publishPayload)
	}
}

func (e *Engine) applyFailureLocked(threadID string, th *Thread, msg *Message) []Questionnaire {
	msg.Outcome = string(harness.OutcomeFailed)
	msg.IsStreaming = false
	removedQuestions := slices.Clone(msg.Questions)
	cancelPendingQuestions(removedQuestions)
	msg.Questions = nil
	if len(removedQuestions) > 0 {
		e.recordSkippedQuestionsLocked(threadID, msg, removedQuestions)
	}
	th.Status = "ready"
	return removedQuestions
}

func (e *Engine) applyTurnBeginError(threadID, assistantID string, err error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	run := e.activeRuns[threadID]
	if th == nil || len(th.Messages) == 0 || run == nil || run.messageID != assistantID {
		e.mu.Unlock()
		return
	}
	msg := &th.Messages[len(th.Messages)-1]
	if msg.ID != assistantID {
		e.mu.Unlock()
		return
	}
	errText := "agent turn failed"
	if err != nil {
		errText = err.Error()
	}
	run.outcome = harness.OutcomeFailed
	run.errText = errText
	cancelQuestions := e.applyFailureLocked(threadID, th, msg)
	if errText != "" {
		if msg.Text != "" {
			msg.Text += "\n\n"
		}
		msg.Text += "Error: " + errText
	}
	th.Snippet = "执行失败: " + truncate(errText, 48)
	th.UpdatedAt = time.Now().UTC()
	e.bumpMessageRevision(threadID, assistantID)
	e.mu.Unlock()
	cancelQuestionInteractions(cancelQuestions)
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.error", map[string]any{"thread_id": threadID, "error": errText})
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
	threadSnap := cloneThreadForRollback(th)
	prevApprovals := cloneApprovalsForRollback(e.approvals)
	cleanupApprovals := e.clearRunApprovalsLocked(threadID, run.messageID)
	// A failed or explicitly cancelled turn leaves its follow-ups paused.
	advance := !e.closed && len(th.queue) > 0 && run.outcome == "" && th.Status == "running" && !e.hasPendingApprovalLocked(threadID)
	message := &th.Messages[len(th.Messages)-1]
	if !advance && (th.Status == "running" || len(message.Questions) > 0 && th.Status == "waiting" && !e.hasPendingApprovalLocked(threadID)) {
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
	var keptQuestions []Questionnaire
	var removedQuestions []Questionnaire
	for _, q := range message.Questions {
		if !q.Async || run.outcome != "" || advance {
			removedQuestions = append(removedQuestions, q)
		} else {
			keptQuestions = append(keptQuestions, q)
		}
	}
	message.Questions = keptQuestions
	if len(removedQuestions) > 0 {
		appendSkippedQuestions(message, removedQuestions)
	}
	adapterQuestionsToCancel := slices.Clone(removedQuestions)
	th.UpdatedAt = time.Now().UTC()
	var (
		next         queuedMessage
		hasNext      bool
		notification *ThreadNotification
		saveErr      error
		thSnap       Thread
		runCount     int
		pendCount    int
		notifier     = e.notifier
	)
	if advance {
		next = th.queue[0]
		th.queue = slices.Delete(th.queue, 0, 1)
		hasNext = true
	} else {
		if run.outcome != harness.OutcomeCancelled {
			th.Unread = true
			if notifier != nil {
				var n ThreadNotification
				if run.outcome == "" {
					if parsed, ok := agent.ExtractQuestionPrompt(message.Text); ok &&
						message.Role == "assistant" {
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
					if run.outcome == harness.OutcomeInterrupted {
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
	}
	saveErr = e.commitThreadLocked(th, threadSnap, true)
	if saveErr != nil {
		e.activeRuns[threadID] = run
		e.approvals = prevApprovals
		e.mu.Unlock()
		return
	}
	e.bumpMessageRevision(threadID, message.ID)
	thSnap = cloneThread(th, false)
	runCount, pendCount = e.countsLocked()
	e.mu.Unlock()
	rejectCleanupApprovals(cleanupApprovals)
	cancelQuestionInteractions(adapterQuestionsToCancel)

	if advance {
		// Finish the desktop turn hooks for the completed run before starting
		// the queued follow-up so its inline diff card and finish sidecars are
		// attached to the right message.
		if run.afterTurn != nil {
			run.afterTurn()
		}
		e.deltas.flushThread(threadID)
		if e.onTurnFinish != nil {
			e.onTurnFinish(threadID, run.messageID, run.outcome)
		}
		e.mu.Lock()
		cur := e.findThreadLocked(threadID)
		canStart := cur != nil && !e.closed && cur.Status == "running" && !e.hasPendingApprovalLocked(threadID)
		if !canStart {
			if cur != nil && hasNext {
				cur.queue = append([]queuedMessage{next}, cur.queue...)
				if err := e.persistLocked(); err != nil {
					cur.queue = cur.queue[1:]
				}
			}
			e.mu.Unlock()
			return
		}
		startErr := e.startTurnLocked(e.closeCtx, cur, next.message, next.input, next.attachments, false, nil)
		if startErr == nil && run.journal != nil && run.journalRunner != nil {
			run.journalRunner.Acknowledge(run.journal.ID)
		}
		return
	}

	if run.journal != nil && run.journalRunner != nil {
		run.journalRunner.Acknowledge(run.journal.ID)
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
		e.normalizeSavedThreadOptions(&st)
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
			var questionHistory []QuestionHistoryEntry
			if len(sm.Questions) > 0 {
				_ = json.Unmarshal(sm.Questions, &questionHistory)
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
				QuestionHistory:   questionHistory,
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
			msg := Message{ID: q.ID, Text: q.Text, Role: "user", AttachedSummary: q.AttachedSummary, QuotedFiles: slices.Clone(q.QuotedFiles)}
			for _, file := range q.Attachments {
				if file.IsImage {
					msg.ImageFiles = append(msg.ImageFiles, file.Path)
				} else if file.Path != "" {
					msg.AttachmentFiles = append(msg.AttachmentFiles, file.Path)
				}
			}
			queue = append(queue, queuedMessage{message: msg, input: SendMessageInput{Text: q.Text, QuotedFiles: q.QuotedFiles, PermissionMode: q.PermissionMode, AttachedSummary: q.AttachedSummary}, attachments: q.Attachments})
		}
		contextUsed, contextWindow := st.ContextUsed, st.ContextWindow
		if contextUsed == 0 || contextWindow == 0 {
			for i := len(msgs) - 1; i >= 0; i-- {
				u := msgs[i].Usage
				if u == nil {
					continue
				}
				if contextUsed == 0 {
					contextUsed = u.ContextUsed
				}
				if contextWindow == 0 {
					contextWindow = u.ContextWindow
				}
				if contextUsed > 0 && contextWindow > 0 {
					break
				}
			}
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
			ContextUsed:       contextUsed,
			ContextWindow:     contextWindow,
			Goal:              st.Goal,
			HandoffSource:     st.HandoffSource,
			HandoffGoal:       st.HandoffGoal,
			ImportedDir:       st.ImportedDir,
			ExternalSource:    st.ExternalSource,
			ExternalID:        st.ExternalID,
			ExternalUpdatedAt: st.ExternalUpdatedAt,
			ExternalMsgCount:  st.ExternalMsgCount,
			PermissionMode:    agent.PermissionMode(strings.TrimSpace(st.ModeKey)),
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
			AvailableCommands: restoreSlashCommands(st.AvailableCommands),
			reviewNotes:       st.ReviewNotes,
		})
	}
	for i := len(e.threads) - 1; i >= 0; i-- {
		th := e.threads[i]
		e.recordCachedCommandsLocked(th.Provider, th.WorktreePath, th.AvailableCommands)
		e.bumpThreadRevision(th.ID)
		e.bumpMessageRevisions(th.ID, th.Messages)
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
		item.ContextUsed = t.ContextUsed
		item.ContextWindow = t.ContextWindow
		item.AvailableCommands = savedSlashCommands(t.AvailableCommands)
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
		if len(m.QuestionHistory) > 0 {
			if raw, marshalErr := json.Marshal(m.QuestionHistory); marshalErr == nil {
				questions = raw
			}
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
	cp.ReviewNotes = CloneReviewNotes(t.reviewNotes)
	cp.ServiceTiers = slices.Clone(t.ServiceTiers)
	cp.ServiceTier = t.serviceTier
	cp.Tasks = slices.Clone(t.Tasks)
	// An empty array lets clients clear cached queues and distinguish older hosts.
	cp.QueuedMessages = make([]Message, 0, len(t.queue))
	for _, queued := range t.queue {
		qm := queued.message
		if len(queued.input.QuotedFiles) > 0 {
			qm.QuotedFiles = slices.Clone(queued.input.QuotedFiles)
		}
		if qm.PermissionMode == "" && strings.TrimSpace(queued.input.PermissionMode) != "" {
			qm.PermissionMode = ParsePermissionMode(queued.input.PermissionMode)
		}
		cp.QueuedMessages = append(cp.QueuedMessages, qm)
	}
	if includeFull {
		cp.Messages = slices.Clone(t.Messages)
		for i := range cp.Messages {
			presentMessage(&cp.Messages[i])
		}
		cp.Diffs = CloneDiffFiles(t.Diffs)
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

// ParsePermissionMode is retained as a UI compatibility seam for legacy
// permission aliases until consumers migrate to Harness adapter catalogs.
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
