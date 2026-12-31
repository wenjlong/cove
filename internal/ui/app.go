package coveui

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/extsync"
	"cove/internal/harness"
	"cove/internal/remote"
	"cove/internal/updater"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const defaultSidebarWidth = 260

// headlessHarnessRegistry is installed by test builds so DisableLiveTerminal
// can supply a deterministic Harness registry without shipping test fixtures
// in production binaries. It receives the App so test fixtures can bridge
// scripted legacy test runners through the adapter BeginTurn seam.
var headlessHarnessRegistry func(*App) harness.Registry

// App holds the full UI state of Cove's pure-Go native workspace.
type App struct {
	// navigationSidecar owns ephemeral thread navigation state (panes, tabs,
	// active thread, history). It is stored in the Sidecar store, never in App.
	*navigationSidecar

	hosts            hostPicker
	activePage       string
	selectedAgent    *ui.Signal[Provider]
	agentsCollapsed  *ui.Signal[bool]
	inboxCategory    *ui.Signal[int]
	inboxCollapsed   *ui.Signal[bool]
	inboxQuery       *ui.Signal[string]
	quotaPopoverOpen *ui.Signal[bool]
	Win              *mygo.Window
	windowActive     ui.Reader[bool]

	// Floating right-click context menus, command palette, modals, and composer dropdown pickers.
	CommandPalette    CommandPaletteState
	TabMenu           TabContextMenuState
	repoMenu          repoMenuState
	sessionMenu       sessionMenuState
	RenameTab         RenameTabState
	ConfirmDelete     ConfirmDeleteState
	removingWorktrees map[string]bool
	CommitModal       CommitModalState
	NewWorktree       NewWorktreeModalState
	FolderImport      FolderImportModalState
	ModelPicker       ModelPickerState
	SimplePicker      SimplePickerState
	LangPicker        LangPickerState
	FontPicker        FontPickerState

	// Online software updater state, version metadata, and test hooks.
	AppVersion              string
	Updater                 *updater.Client
	Update                  UpdateState
	DisableAutoUpdate       bool
	SkippedVersion          string
	stageUpdateFunc         func(archivePath, version, execPath string) (*updater.StagedUpdate, error)
	applyUpdateFunc         func(*updater.StagedUpdate) error
	checkResidentUpdateFunc func(context.Context) (remote.SyncStatus, error)
	quitAppFunc             func()
	closeOnce               sync.Once
	engineMu                sync.Mutex
	wsMu                    sync.Mutex
	goalMu                  sync.Mutex
	goalSupportCache        map[goalCatalogKey]harness.GoalSupport
	goalSupportLoading      map[goalCatalogKey]bool
	commandMu               sync.Mutex
	commandCache            map[commandCatalogKey][]harness.SlashCommand
	commandLoading          map[commandCatalogKey]bool
	hydratePrefs            *config.Preferences
	Engine                  *core.Engine
	ws                      *compositeWorkspace
	sidecars                *sidecarStore
	threadViews             threadViewCache
	reconciledIndexRevision uint64
	reconcilingWorkspace    bool
	knownRepoIDs            map[string]bool
	knownThreadIDs          map[string]bool
	openURLFunc             func(string)
	probeConnectorCLIsFunc  func(context.Context, bots.ConnectorKind) []bots.ConnectorCLIStatus
	attachmentDir           string
	pickFilesFunc           func() ([]string, error)

	// OnLocaleChanged notifies the desktop host (e.g. main.go menu bar) when
	// the active UI locale changes from anywhere in the UI.
	OnLocaleChanged     func(locale string)
	OnRemoteModeChanged func(active bool)

	// Per-provider selectable models (populated with defaults + live `agy models`)
	// and user's last-picked provider, model, thinking effort, permission mode, and per-repo base branch.
	ProviderModels   map[Provider][]agent.ModelChoice
	modelCatalogs    map[modelCatalogKey]*modelCatalog
	LastProvider     Provider
	DefaultModels    map[Provider]string
	DefaultEfforts   map[Provider]string
	DefaultModes     map[Provider]agent.PermissionMode
	LastBaseBranches map[string]string

	// Layout state for nested ui.Split dividers.
	SidebarWidth  float32
	SidebarHidden bool
	DiffWidth     float32
	prs           prState
	overlaps      overlapState
	ShowDiff      bool
	DiffLayout    int // 0 Unified, 1 Split

	// Theme override: 0 follow system, 1 light, 2 dark.
	ThemeMode int

	// Typography preferences: base body size (11..18, default 13) and optional
	// custom primary UI / monospace font families ("" = Cove defaults).
	FontSize             int
	UIFont               string
	MonoFont             string
	fontFamiliesMu       sync.Mutex
	fontFamilies         []ui.FontFamily
	fontFamiliesLoaded   bool
	fontFamiliesLoading  bool
	listFontFamiliesFunc func() []ui.FontFamily

	// LocaleOverride selects a supported BCP 47 language (see i18n.Supported),
	// or "" to follow the system/window locale reported by MyGo.
	LocaleOverride string

	// First-launch onboarding wizard state and enabled local CLI agents.
	ShowOnboarding bool
	OnboardingStep int // 0 language, 1 agents
	EnabledAgents  map[Provider]bool
	PrefsPath      string

	// Settings page state & user preferences.
	ShowSettings      bool
	SettingsSection   int
	SettingsSearch    string
	WorkspaceName     string
	ExternalEditor    int // 0 VS Code, 1 Cursor, 2 Zed
	CompactDensity    bool
	WorktreeRoot      string
	DefaultBaseBranch string
	RunSetupScript    bool
	TmuxPersist       bool
	NotifyApproval    bool
	NotifyComplete    bool
	HookPort          string
	HideHookOutput    bool
	BackgroundRuns    bool
	PreventSleep      bool
	MobileSyncEnabled bool
	// MobileSyncNetwork is "" (auto: relay -> custom -> tailscale -> lan), "relay", "custom", "tailscale", or "lan".
	MobileSyncNetwork string
	MobileQRModalOpen bool
	CustomSyncURL     string
	RelayEnabled      bool
	RelayURL          string
	RelaySecret       string
	RelayHostID       string

	// One-way external workspace sync (Orca / T3 Code -> Cove).
	ExternalSyncOnStartup       bool
	ExternalSyncSkipOrcaFolders bool
	ExternalSyncIncludeArchived bool
	ExternalSyncOrcaPath        string
	ExternalSyncT3CodePath      string
	ExternalSync                ExternalSyncState
	externalSyncDetectFunc      func(extsync.Options) []extsync.SourceStatus
	externalSyncPullFunc        func(context.Context, extsync.Source, extsync.Options) extsync.Snapshot

	// Persistent Cove Bots state & preferences.
	bots                   *botsUIState
	BotsDir                string
	BotsResidentEnabled    bool
	BotsMobilePushNeedsYou bool
	BotsDefaultPermission  string
	BotsAutoScanOrca       bool

	// Sidebar filters & per-section collapse preferences. Per-repository and
	// per-worktree layout state lives only in ephemeral repo Sidecars.
	SearchQuery              string
	StatusFilter             int // 0 All, 1 Waiting, 2 Running
	PinnedSectionCollapsed   bool
	ProjectsSectionCollapsed bool
	ChatsSectionCollapsed    bool

	// Diff panel selection, file previews kept separate from changed files,
	// image lightbox/cache, and Markdown options.
	ActiveFileIdx         int
	PreviewFile           *DiffFile
	PreviewThreadID       string
	previewRev            uint64
	previewRequestSeq     uint64
	cancelTurnPreview     context.CancelFunc
	review                reviewPanelState
	handoff               *handoffForm
	handoffOpen           *ui.Signal[bool]
	LightboxImagePath     string
	LightboxImages        []string
	LightboxIndex         int
	LightboxZoom          float32 // 0 = fit to viewport; >0 = explicit scale factor (0.25..4.0)
	imageCache            imageCache
	remoteImageCache      imageCache
	lightboxImage         *cachedImage
	remoteImageClient     *http.Client
	renderingPane         *ChatPane
	renderingThread       *Thread
	renderingWorktreePath string
	renderingMDOpts       *markdown.Options
	openEditorFileFunc    func(editorIdx int, path string, line, col int)
	saveFileDialogFunc    func(defaultName string) (string, error)
	revealFileFunc        func(path string)
	notifyFunc            func(mygo.NotificationOptions)
	MarkdownOpts          markdown.Options
	ReasoningMDOpts       markdown.Options
	UserMDOpts            markdown.Options
	diagramCache          diagramCacheStore

	// Live local agent runtime (nil in deterministic UI-only tests).
	Runner                    agent.Runner
	Harnesses                 harness.Registry
	HostMaintenance           core.HostMaintenance
	oobApprovalMu             sync.Mutex
	oobApprovalResolvers      map[string]core.OutOfBandInteractionResolver
	engineDeltaCoalesceWindow time.Duration
	CLIStatus                 map[agent.Provider]agent.CLIStatus
	CLIAuth                   map[agent.Provider]agent.AuthStatus
	AgentUpdater              *agent.CLIUpdater
	remote                    remoteSyncState
	resident                  *residentDesktop
	// tailscaleDetect probes the system tailscale CLI for the given listen
	// port. Nil in headless tests (EnableLiveRuntime installs the real probe)
	// so unit tests never exec external binaries.
	tailscaleDetect       func(port string) remote.TailscaleStatus
	AgentUpdates          map[Provider]*AgentUpdateEntry
	AgentLogModalProvider Provider
	agentUpdateChecked    bool
	cliStatusRev          uint64
	installPreviewCache   agentInstallPreviewCache
	quota                 quotaState

	// ID generator counter (starts above seeded fixture IDs).
	seq int

	// pendingToast delivers background goroutine feedback on the next frame.
	pendingToast      string
	lastLocale        atomic.Value
	pendingTabDrop    *tabDropAction
	chatAreaBounds    ui.Rect
	rootEl            ui.Element
	chatWrapEl        ui.Element
	copiedUntil       map[string]time.Time // Key -> expiry for Arc UI inline Copy -> ✓ Copied morph
	confirmUntil      map[string]time.Time // Key -> expiry for Arc UI 2-step Confirm morph
	uiCtx             *ui.Context
	sig               appSignals
	testMu            sync.Mutex
	deferSignalSync   atomic.Bool
	backgroundJournal *backgroundRunJournal
	backgroundMu      sync.Mutex
	closeMu           sync.Mutex
	closeCtx          context.Context
	closeCancel       context.CancelFunc
	persistMu         sync.Mutex
	persistWG         sync.WaitGroup
	diffRefreshWG     sync.WaitGroup
	tuiSyncWG         sync.WaitGroup
	persistJobs       []persistJob

	// openTerminal and openAgentTerminal create real libghostty-vt PTYs on
	// demand; tests disable both to stay deterministic and headless.
	openTerminal          func(dir string, env []string) (*terminal.Terminal, error)
	openAgentTerminal     func(dir string, command []string, env []string) (*terminal.Terminal, error)
	history               historyImport
	historyChecked        map[string]bool
	listSessions          func(context.Context, harness.ID) ([]harness.NativeSessionSummary, error)
	pickHistoryDir        func(string) string
	loadSessionTranscript func(ctx context.Context, req tuiSessionRequest) (harness.SessionTranscript, error)
	exportSession         func(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error)
	onDiffRefreshDone     func()
}

// NewApp initializes Cove with Arc UI Pro sample worktree data and two open
// tabs in the primary chat pane.
func NewApp() *App {
	demo, preview := seedDemoWorkspace()
	threadIDs := demo.ThreadIDs()
	nav := newNavigationSidecar()
	if len(threadIDs) > 0 {
		nav.ActiveThreadID = threadIDs[0]
		nav.NavHistory = []string{threadIDs[0]}
	}
	var tabs []*ChatTab
	for i, id := range threadIDs {
		if i >= 2 {
			break
		}
		tabs = append(tabs, &ChatTab{ID: fmt.Sprintf("tab-%d", i+1), ThreadID: id})
	}
	nav.Panes = []*ChatPane{
		{
			ID:        "pane-1",
			Tabs:      tabs,
			ActiveTab: 0,
		},
	}
	nav.FocusedPane = 0
	nav.chatLayout = &paneLayout{pane: nav.Panes[0]}
	a := &App{
		hosts:                  newHostPicker(),
		navigationSidecar:      nav,
		SidebarWidth:           defaultSidebarWidth,
		DiffWidth:              410,
		ShowDiff:               false,
		BotsResidentEnabled:    true,
		BotsMobilePushNeedsYou: true,
		BotsDefaultPermission:  "Ask for approval",
		// Start generated IDs above seeded fixture IDs to avoid key collisions in ui.Context.Key.
		seq: 100,
		EnabledAgents: map[Provider]bool{
			ProviderClaude:      true,
			ProviderCodex:       true,
			ProviderAntigravity: true,
			ProviderOpenCode:    true,
			ProviderHermes:      true,
			ProviderZCode:       true,
			ProviderPi:          true,
			ProviderMiMoCode:    true,
			ProviderKimi:        true,
			ProviderDSH:         true,
			ProviderDroid:       true,
			ProviderOhMyPi:      true,
			ProviderCodeBuddy:   true,
			ProviderCursor:      true,
			ProviderCopilot:     true,
			ProviderQwen:        true,
			ProviderKiro:        true,
			ProviderCline:       true,
		},
		ProviderModels: map[Provider][]agent.ModelChoice{
			ProviderClaude:      agent.DefaultModels(agent.ProviderClaude),
			ProviderCodex:       agent.DefaultModels(agent.ProviderCodex),
			ProviderAntigravity: agent.DefaultModels(agent.ProviderAntigravity),
			ProviderOpenCode:    agent.DefaultModels(agent.ProviderOpenCode),
			ProviderHermes:      agent.DefaultModels(agent.ProviderHermes),
			ProviderZCode:       agent.DefaultModels(agent.ProviderZCode),
			ProviderPi:          agent.DefaultModels(agent.ProviderPi),
			ProviderGrok:        agent.DefaultModels(agent.ProviderGrok),
			ProviderMiMoCode:    agent.DefaultModels(agent.ProviderMiMoCode),
			ProviderKimi:        agent.DefaultModels(agent.ProviderKimi),
			ProviderDSH:         agent.DefaultModels(agent.ProviderDSH),
			ProviderDroid:       agent.DefaultModels(agent.ProviderDroid),
			ProviderOhMyPi:      agent.DefaultModels(agent.ProviderOhMyPi),
			ProviderCodeBuddy:   agent.DefaultModels(agent.ProviderCodeBuddy),
			ProviderCursor:      agent.DefaultModels(agent.ProviderCursor),
			ProviderCopilot:     agent.DefaultModels(agent.ProviderCopilot),
			ProviderQwen:        agent.DefaultModels(agent.ProviderQwen),
			ProviderKiro:        agent.DefaultModels(agent.ProviderKiro),
			ProviderCline:       agent.DefaultModels(agent.ProviderCline),
		},
		DefaultModels:     map[Provider]string{},
		DefaultEfforts:    map[Provider]string{},
		DefaultModes:      map[Provider]agent.PermissionMode{},
		LastBaseBranches:  map[string]string{},
		AgentUpdates:      map[Provider]*AgentUpdateEntry{},
		WorkspaceName:     "Cove Workspace",
		FontSize:          config.DefaultFontSize,
		WorktreeRoot:      "~/.worktrees",
		DefaultBaseBranch: "main",
		RunSetupScript:    true,
		NotifyApproval:    true,
		NotifyComplete:    true,
		HookPort:          "54912",
		BackgroundRuns:    true,
		MobileSyncEnabled: true,
	}
	a.ws = newCompositeWorkspace(demo)
	a.sidecars = newSidecarStore()
	a.sidecars.navigation = nav
	preview(a)
	for _, id := range threadIDs {
		a.sidecars.thread(id)
	}
	a.reconciledIndexRevision = a.ws.IndexRevision()
	a.knownRepoIDs = make(map[string]bool)
	for _, repo := range demo.Repos() {
		a.knownRepoIDs[repo.ID] = true
	}
	a.knownThreadIDs = make(map[string]bool, len(threadIDs))
	for _, id := range threadIDs {
		a.knownThreadIDs[id] = true
	}
	a.openTerminal = a.defaultOpenTerminal
	a.openAgentTerminal = a.defaultOpenAgentTerminal
	a.loadSessionTranscript = nil
	return a
}

// ApplyPreferences loads persisted onboarding/language/agent settings into App.
func (a *App) ApplyPreferences(path string, p config.Preferences) {
	a.PrefsPath = path
	a.loadHosts()
	a.ShowOnboarding = !p.Onboarded
	a.OnboardingStep = 0
	a.LocaleOverride = p.Locale
	a.WorkspaceName = p.WorkspaceName
	a.ExternalEditor = p.ExternalEditor
	a.ThemeMode = p.ThemeMode
	a.CompactDensity = p.CompactDensity
	a.SidebarHidden = p.Sidebar.Hidden
	a.PinnedSectionCollapsed = p.Sidebar.PinnedCollapsed
	a.ProjectsSectionCollapsed = p.Sidebar.ProjectsCollapsed
	a.ChatsSectionCollapsed = p.Sidebar.ChatsCollapsed
	// Bulk actions can update these maps before any worktree row has rendered.
	a.DiffLayout = p.DiffLayout
	a.FontSize = config.ClampFontSize(p.FontSize)
	a.UIFont = strings.TrimSpace(p.UIFont)
	a.MonoFont = strings.TrimSpace(p.MonoFont)
	a.WorktreeRoot = p.WorktreeRoot
	a.DefaultBaseBranch = p.BaseBranch
	a.RunSetupScript = p.RunSetupScript
	a.TmuxPersist = p.TmuxPersist
	a.NotifyApproval = p.NotifyApproval
	a.NotifyComplete = p.NotifyComplete
	a.HookPort = p.HookPort
	a.HideHookOutput = p.HideHookOutput
	a.DisableAutoUpdate = p.DisableAutoUpdate
	a.SkippedVersion = p.SkippedVersion
	a.BackgroundRuns = p.BackgroundRuns == nil || *p.BackgroundRuns
	a.setPreventSleep(p.PreventSleep)
	a.MobileSyncEnabled = p.MobileSyncOn()
	a.MobileSyncNetwork = normalizeMobileSyncNetwork(p.MobileSyncNetwork)
	if norm, err := remote.NormalizeCustomEndpointURL(p.CustomSyncURL); err == nil {
		a.CustomSyncURL = norm
	} else {
		a.CustomSyncURL = strings.TrimSpace(p.CustomSyncURL)
	}
	a.RelayEnabled = p.RelayEnabled
	a.RelayURL = strings.TrimSpace(p.RelayURL)
	a.RelayHostID = strings.TrimSpace(p.RelayHostID)
	a.ExternalSyncOnStartup = p.ExternalSyncOnStartup
	a.ExternalSyncSkipOrcaFolders = p.ExternalSyncSkipOrcaFolders
	a.ExternalSyncIncludeArchived = p.ExternalSyncIncludeArchived
	a.ExternalSyncOrcaPath = strings.TrimSpace(p.ExternalSyncOrcaPath)
	a.ExternalSyncT3CodePath = strings.TrimSpace(p.ExternalSyncT3CodePath)
	a.BotsResidentEnabled = p.BotsResidentOn()
	a.BotsMobilePushNeedsYou = p.BotsMobilePushOn()
	if strings.TrimSpace(p.BotsDefaultPermission) != "" {
		a.BotsDefaultPermission = strings.TrimSpace(p.BotsDefaultPermission)
	}
	a.BotsAutoScanOrca = p.BotsAutoScanOrca
	if secPath := a.relaySecretPath(); secPath != "" {
		if sec, err := remote.LoadRelaySecret(secPath); err == nil {
			a.RelaySecret = sec
		}
	}
	a.historyChecked = maps.Clone(p.HistoryChecked)
	if len(p.EnabledAgents) > 0 {
		a.EnabledAgents = make(map[Provider]bool, len(p.EnabledAgents))
		for _, id := range p.EnabledAgents {
			a.EnabledAgents[Provider(id)] = true
		}
	}
	a.quota.tracked = make(map[Provider]bool, len(p.QuotaAgents))
	for _, model := range availableModels {
		if slices.Contains(p.QuotaAgents, string(model.Provider)) && agent.SupportsQuota(agent.Provider(model.Provider)) {
			a.quota.tracked[model.Provider] = true
		}
	}
	if p.LastProvider != "" {
		a.LastProvider = Provider(p.LastProvider)
	}
	a.DefaultModels = make(map[Provider]string, len(p.DefaultModels))
	for k, v := range p.DefaultModels {
		if strings.TrimSpace(v) != "" {
			a.DefaultModels[Provider(k)] = strings.TrimSpace(v)
		}
	}
	a.DefaultEfforts = make(map[Provider]string, len(p.DefaultEfforts))
	for k, v := range p.DefaultEfforts {
		if strings.TrimSpace(v) != "" {
			a.DefaultEfforts[Provider(k)] = strings.TrimSpace(v)
		}
	}
	a.DefaultModes = make(map[Provider]agent.PermissionMode, len(p.DefaultModes))
	for k, v := range p.DefaultModes {
		prov := Provider(k)
		if prov != "" && strings.TrimSpace(v) != "" {
			a.DefaultModes[prov] = agent.NormalizePermissionMode(agent.Provider(prov), agent.PermissionMode(v))
		}
	}
	if len(p.LastBaseBranches) > 0 {
		a.LastBaseBranches = make(map[string]string, len(p.LastBaseBranches))
		for k, v := range p.LastBaseBranches {
			if strings.TrimSpace(v) != "" {
				a.LastBaseBranches[k] = strings.TrimSpace(v)
			}
		}
	}
	repairedIDs := false
	if len(p.Repos) > 0 || len(p.Threads) > 0 || p.ChatLayout != nil {
		// Advance a.seq past every persisted numeric ID before allocating any new
		// IDs so newly created repos/threads/messages after restart never collide
		// with restored items (which would cause two sidebar rows to share one ID).
		for _, sr := range p.Repos {
			a.bumpSeqFromID(sr.ID)
		}
		for _, st := range p.Threads {
			a.bumpSeqFromID(st.ID)
			for _, q := range st.Queue {
				a.bumpSeqFromID(q.ID)
			}
			for _, note := range st.ReviewNotes {
				a.bumpSeqFromID(note.ID)
			}
			for _, sm := range st.Messages {
				a.bumpSeqFromID(sm.ID)
				for _, ti := range sm.Tools {
					a.bumpSeqFromID(ti.ID)
				}
			}
		}

		// Repair persisted repository IDs before canonical Engine hydration.
		seenRepoIDs := map[string]bool{}
		for i := range p.Repos {
			repoID := p.Repos[i].ID
			if repoID == "" || seenRepoIDs[repoID] {
				p.Repos[i].ID = a.nextID("repo")
				repairedIDs = true
			}
			seenRepoIDs[p.Repos[i].ID] = true
		}
		// Persisted workspace state replaces onboarding demo previews.
		a.clearDemoData()
		// Ephemeral Sidecars and navigation state never survive a restart.
		a.sidecars = newSidecarStore()
		a.threadViews.reset()
		a.navigationSidecar = a.sidecars.nav()

		// Repair persisted thread IDs and filter invalid paths before canonical
		// Engine hydration. The UI keeps no restored Thread objects: all rendered
		// thread views are composed from Engine reads plus fresh Sidecars.
		seenThreadIDs := map[string]bool{}
		filteredThreads := make([]config.SavedThread, 0, len(p.Threads))
		for _, st := range p.Threads {
			wsMode := WorkspaceMode(st.Workspace)
			if wsMode == "" {
				if st.RepoID == "" && strings.TrimSpace(st.WorktreePath) == "" {
					wsMode = WorkspaceQuick
				} else {
					wsMode = WorkspaceWorktree
				}
			}
			// Restore linked sessions before discovery so a missing checkout can't erase history.
			if wsMode == WorkspaceMainRepo {
				if fi, err := os.Stat(expandHome(st.WorktreePath)); err != nil || !fi.IsDir() {
					continue
				}
			} else if wsMode != WorkspaceQuick && strings.TrimSpace(st.WorktreePath) == "" {
				continue
			}
			prov := Provider(st.Provider)
			if prov == "" {
				prov = ProviderClaude
			}
			if st.ModelLabel == "" {
				st.ModelLabel = modelLabelFor(prov)
			}
			mode := agent.PermissionMode(st.ModeKey)
			if mode == "" {
				mode = agent.PermissionModeFromLegacyInt(agent.Provider(prov), st.Mode)
			} else {
				mode = agent.NormalizePermissionMode(agent.Provider(prov), mode)
			}
			if len(st.AvailableCommands) > 0 {
				// Keep persisted slash-command metadata in canonical Engine state.
			}
			thID := st.ID
			if thID == "" || seenThreadIDs[thID] {
				thID = a.nextID("th")
				repairedIDs = true
			}
			seenThreadIDs[thID] = true
			st.ID = thID
			st.Workspace = string(wsMode)
			st.Provider = string(prov)
			st.ModeKey = string(mode)
			seenMsgIDs := map[string]bool{}
			for i := range st.Messages {
				msgID := st.Messages[i].ID
				if msgID == "" || seenMsgIDs[msgID] {
					msgID = a.nextID("msg")
					st.Messages[i].ID = msgID
					repairedIDs = true
				}
				seenMsgIDs[msgID] = true
			}
			if len(st.Messages) > 0 && !config.HasThreadMessagesFile(path, thID) {
				// Legacy monolithic preferences.json still held inline messages;
				// the Engine's first save migrates them into threads/<id>.json.
				repairedIDs = true
			}
			filteredThreads = append(filteredThreads, st)
		}
		p.Threads = filteredThreads
		// Hydrate repositories and threads only through the Workspace Engine's
		// canonical load path; desktop UI keeps no seed copy of persisted state.
		a.hydratePrefs = &p
		a.ensureEngine()
		if p.ChatLayout == nil {
			a.resetChatPanes()
		} else {
			a.ActiveThreadID = ""
			a.restorePaneLayout(p.ChatLayout)
		}
	}
	a.reconcileWorkspaceInvalidation(true)
	if repairedIDs {
		a.savePreferences()
	}
	a.Sync()
}

func modelLabelFor(p Provider) string {
	for _, m := range availableModels {
		if m.Provider == p {
			return m.Label
		}
	}
	return "Claude Code"
}

func (a *App) activeThread() *Thread {
	if t := a.threadByID(a.ActiveThreadID); t != nil {
		return t
	}
	if len(a.threads()) > 0 {
		return a.threads()[0]
	}
	return nil
}

// bumpSeqFromID advances a.seq past the numeric suffix of any persisted ID
// (e.g. "th-142", "repo-108") so IDs allocated after restart stay globally unique.
func (a *App) bumpSeqFromID(id string) {
	if i := strings.LastIndexByte(id, '-'); i >= 0 && i+1 < len(id) {
		if n, err := strconv.Atoi(id[i+1:]); err == nil && n > a.seq {
			a.seq = n
		}
	}
}

func (a *App) nextID(prefix string) string {
	a.seq++
	return fmt.Sprintf("%s-%d", prefix, a.seq)
}
