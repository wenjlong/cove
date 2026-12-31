package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cove/internal/config"
	"cove/internal/git"
	"cove/internal/harness"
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
	commandsByWorktree     map[string][]harness.SlashCommand
	commandsByProvider     map[string][]harness.SlashCommand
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
