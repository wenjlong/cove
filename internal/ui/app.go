package coveui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/extsync"
	"cove/internal/git"
	"cove/internal/i18n"
	"cove/internal/remote"
	"cove/internal/updater"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const defaultSidebarWidth = 260

// App holds the full UI state of Cove's pure-Go native workspace.
type App struct {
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

	Repos   []Repo
	Threads []*Thread

	// Panes is the visual order of the leaves in chatLayout.
	Panes       []*ChatPane
	FocusedPane int
	chatLayout  *paneLayout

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
	Engine                  *core.Engine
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

	// ActiveThreadID tracks the thread reflected in the right Diff panel and
	// highlighted in the sidebar.
	ActiveThreadID    string
	NavHistory        []string
	NavIdx            int
	navigatingHistory bool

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

	// Sidebar filters & per-section / per-repo / per-worktree collapse state.
	SearchQuery              string
	StatusFilter             int // 0 All, 1 Waiting, 2 Running
	PinnedSectionCollapsed   bool
	ProjectsSectionCollapsed bool
	ChatsSectionCollapsed    bool
	RepoCollapsed            map[string]bool
	WorktreeNames            map[string]string
	WorktreeCardCollapsed    map[string]bool // Collapses a worktree node and its nested agent sessions

	// Diff panel selection, file previews kept separate from changed files,
	// image lightbox/cache, and Markdown options.
	ActiveFileIdx         int
	PreviewFile           *DiffFile
	PreviewThreadID       string
	previewRev            uint64
	previewRequestSeq     uint64
	cancelTurnPreview     context.CancelFunc
	mdPreviewOverride     map[string]bool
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
	Runner       agent.Runner
	background   backgroundRuntime
	HookServer   *agent.HookServer
	CLIStatus    map[agent.Provider]agent.CLIStatus
	CLIAuth      map[agent.Provider]agent.AuthStatus
	AgentUpdater *agent.CLIUpdater
	remote       remoteSyncState
	resident     *residentDesktop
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
	pendingToast    string
	lastLocale      atomic.Value
	pendingTabDrop  *tabDropAction
	chatAreaBounds  ui.Rect
	rootEl          ui.Element
	chatWrapEl      ui.Element
	copiedUntil     map[string]time.Time // Key -> expiry for Arc UI inline Copy -> ✓ Copied morph
	confirmUntil    map[string]time.Time // Key -> expiry for Arc UI 2-step Confirm morph
	uiCtx           *ui.Context
	sig             appSignals
	testMu          sync.Mutex
	deferSignalSync atomic.Bool
	closeMu         sync.Mutex
	closeCtx        context.Context
	closeCancel     context.CancelFunc
	persistMu       sync.Mutex
	persistWG       sync.WaitGroup
	diffRefreshWG   sync.WaitGroup
	tuiSyncWG       sync.WaitGroup
	persistJobs     []persistJob
	threadsPrune    bool

	// openTerminal and openAgentTerminal create real libghostty-vt PTYs on
	// demand; tests disable both to stay deterministic and headless.
	openTerminal          func(dir string, env []string) (*terminal.Terminal, error)
	openAgentTerminal     func(dir string, command []string, env []string) (*terminal.Terminal, error)
	history               historyImport
	historyChecked        map[string]bool
	listSessions          func(context.Context, agent.Provider) ([]agent.LocalSession, error)
	pickHistoryDir        func(string) string
	loadSessionTranscript func(ctx context.Context, req agent.SessionHistoryRequest) (agent.SessionTranscript, error)
	onDiffRefreshDone     func()
}

// NewApp initializes Cove with Arc UI Pro sample worktree data and two open
// tabs in the primary chat pane.
func NewApp() *App {
	repos, threads := seedData()
	a := &App{
		hosts:          newHostPicker(),
		Repos:          repos,
		Threads:        threads,
		ActiveThreadID: threads[0].ID,
		NavHistory:     []string{threads[0].ID},
		NavIdx:         0,
		Panes: []*ChatPane{
			{
				ID: "pane-1",
				Tabs: []*ChatTab{
					{ID: "tab-1", ThreadID: threads[0].ID},
					{ID: "tab-2", ThreadID: threads[1].ID},
				},
				ActiveTab: 0,
			},
		},
		FocusedPane:            0,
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
		DefaultModels:         map[Provider]string{},
		DefaultEfforts:        map[Provider]string{},
		DefaultModes:          map[Provider]agent.PermissionMode{},
		LastBaseBranches:      map[string]string{},
		WorktreeCardCollapsed: map[string]bool{},
		AgentUpdates:          map[Provider]*AgentUpdateEntry{},
		WorkspaceName:         "Cove Workspace",
		FontSize:              config.DefaultFontSize,
		WorktreeRoot:          "~/.worktrees",
		DefaultBaseBranch:     "main",
		RunSetupScript:        true,
		NotifyApproval:        true,
		NotifyComplete:        true,
		HookPort:              "54912",
		BackgroundRuns:        true,
		MobileSyncEnabled:     true,
	}
	a.chatLayout = &paneLayout{pane: a.Panes[0]}
	a.openTerminal = a.defaultOpenTerminal
	a.openAgentTerminal = a.defaultOpenAgentTerminal
	a.loadSessionTranscript = agent.LoadSessionTranscript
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
	a.RepoCollapsed = make(map[string]bool, len(p.Sidebar.CollapsedRepos))
	maps.Copy(a.RepoCollapsed, p.Sidebar.CollapsedRepos)
	a.WorktreeNames = maps.Clone(p.Sidebar.WorktreeNames)
	a.WorktreeCardCollapsed = make(map[string]bool, len(p.Sidebar.CollapsedWorktrees))
	maps.Copy(a.WorktreeCardCollapsed, p.Sidebar.CollapsedWorktrees)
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

		a.Repos = make([]Repo, 0, len(p.Repos))
		seenRepoIDs := map[string]bool{}
		for _, sr := range p.Repos {
			base := sr.BaseBranch
			var branches []string
			if !sr.NonGit {
				if base == "" {
					base = a.DefaultBaseBranch
				}
				branches = []string{base}
			}
			repoID := sr.ID
			if repoID == "" || seenRepoIDs[repoID] {
				repoID = a.nextID("repo")
				repairedIDs = true
			}
			seenRepoIDs[repoID] = true
			a.Repos = append(a.Repos, Repo{
				ID:             repoID,
				Name:           sr.Name,
				Path:           sr.Path,
				BaseBranch:     base,
				Branches:       branches,
				NonGit:         sr.NonGit,
				SubRepos:       slices.Clone(sr.SubRepos),
				RemoteHost:     sr.RemoteHost,
				RemoteSlug:     sr.RemoteSlug,
				AvatarPath:     sr.AvatarPath,
				Pinned:         sr.Pinned,
				ExternalSource: sr.ExternalSource,
				ExternalID:     sr.ExternalID,
				IsDemo:         false,
			})
		}
		a.Threads = nil
		seenThreadIDs := map[string]bool{}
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
			lbl := st.ModelLabel
			if lbl == "" {
				lbl = modelLabelFor(prov)
			}
			var restoredMsgs []*Message
			seenMsgIDs := map[string]bool{}
			for _, sm := range st.Messages {
				msgID := sm.ID
				if msgID == "" || seenMsgIDs[msgID] {
					msgID = a.nextID("msg")
					repairedIDs = true
				}
				seenMsgIDs[msgID] = true
				msg := &Message{
					ID:               msgID,
					HandoffFrom:      Provider(sm.HandoffFrom),
					HandoffTo:        Provider(sm.HandoffTo),
					autoHandoff:      sm.AutoHandoff,
					outcome:          agent.TurnOutcome(sm.Outcome),
					IsUser:           sm.IsUser,
					Text:             sm.Text,
					WorkDuration:     sm.WorkDuration,
					backgroundRun:    sm.BackgroundRun,
					Usage:            (*MessageUsage)(sm.Usage),
					CreatedPR:        (*PRBadge)(sm.CreatedPR),
					CI:               slices.Clone(sm.CI),
					timelineRecorded: sm.TimelineRecorded,
				}
				msg.restoreQuestions(sm.Questions)
				if len(sm.ChangedFiles) > 0 {
					paths := make([]string, 0, len(sm.ChangedFiles))
					files := make([]*DiffFile, 0, len(sm.ChangedFiles))
					for _, cf := range sm.ChangedFiles {
						paths = append(paths, cf.Path)
						files = append(files, &DiffFile{
							Name:       cf.Name,
							Path:       cf.Path,
							ChangeKind: cf.ChangeKind,
							Added:      cf.Added,
							Deleted:    cf.Deleted,
						})
					}
					msg.InlineDiff = &InlineDiffBlock{Paths: paths, Files: files}
				}
				for _, step := range sm.Plan {
					msg.PlanSteps = append(msg.PlanSteps, PlanStep(step))
				}
				for _, saved := range sm.Approvals {
					var state ApprovalState
					switch saved.Decision {
					case "approved":
						state = ApprovalApproved
					case "denied":
						state = ApprovalDenied
					case "cancelled":
						state = ApprovalCancelled
					default:
						continue
					}
					msg.Approvals = append(msg.Approvals, &ApprovalCard{
						ID: a.nextID("ap"), ToolID: saved.ToolID, Headline: saved.Headline, State: state,
					})
				}
				if len(sm.ReasoningSteps) > 0 {
					dur := sm.ReasoningDuration
					if dur == "" {
						dur = "1s"
					}
					msg.Reasoning = &ReasoningBlock{
						ID:       a.nextID("rs"),
						Duration: dur,
						Steps:    append([]string(nil), sm.ReasoningSteps...),
					}
				}
				if len(sm.Tools) > 0 {
					items := make([]*ToolCallItem, 0, len(sm.Tools))
					for _, ti := range sm.Tools {
						tiID := ti.ID
						if tiID == "" {
							tiID = a.nextID("tc")
							repairedIDs = true
						}
						items = append(items, &ToolCallItem{
							ID:         tiID,
							ParentID:   ti.ParentID,
							Kind:       ti.Kind,
							Action:     agent.ToolAction(ti.Action),
							Target:     ti.Target,
							Summary:    ti.Summary,
							command:    ti.Command,
							Failed:     ti.Failed,
							Approval:   ti.Approval,
							Label:      ti.Label,
							HookName:   ti.HookName,
							Meta:       ti.Meta,
							Detail:     ti.Detail,
							Images:     ti.Images,
							ExitCode:   ti.ExitCode,
							textOffset: ti.TextOffset,
						})
					}
					tg := &ToolCallGroup{
						ID:    a.nextID("tg"),
						Open:  false,
						Items: items,
					}
					updateToolGroupLabel(tg)
					msg.Tools = tg
				}
				// Migrate persisted Codex messages that still contain raw ::browser-complete
				// directives in their saved text into work-log status rows.
				if !msg.IsUser && prov == ProviderCodex && strings.Contains(msg.Text, "::") {
					if clean, dirs := agent.ExtractCodexDirectives(msg.Text); len(dirs) > 0 {
						msg.Text = clean
						for _, d := range dirs {
							if d.Title == "" {
								continue
							}
							if msg.Tools == nil {
								msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: false}
							}
							msg.Tools.Items = append(msg.Tools.Items, &ToolCallItem{
								ID:    a.nextID("st"),
								Kind:  "status",
								Label: d.Title,
							})
						}
						updateToolGroupLabel(msg.Tools)
					}
				}
				restoredMsgs = append(restoredMsgs, msg)
			}
			mode := agent.PermissionMode(st.ModeKey)
			if mode == "" {
				mode = agent.PermissionModeFromLegacyInt(agent.Provider(prov), st.Mode)
			} else {
				mode = agent.NormalizePermissionMode(agent.Provider(prov), mode)
			}
			thID := st.ID
			if thID == "" || seenThreadIDs[thID] {
				thID = a.nextID("th")
				repairedIDs = true
			}
			seenThreadIDs[thID] = true
			th := &Thread{
				ID:           thID,
				RepoID:       st.RepoID,
				Title:        st.Title,
				CustomTitle:  st.CustomTitle,
				Branch:       st.Branch,
				BaseBranch:   st.BaseBranch,
				WorktreePath: st.WorktreePath,
				Workspace:    wsMode,
				Provider:     prov,
				ModelID:      st.ModelID,
				Effort:       st.Effort,
				ServiceTier:  st.ServiceTier,
				ModelLabel:   lbl,
				ImportedDir:  st.ImportedDir,
				SessionID:    st.SessionID,
				goal:         (*agent.Goal)(st.Goal),
				Unread:       st.Unread,
				Mode:         mode,
				Status:       StatusReady,
				ReviewNotes:  st.ReviewNotes,
				Pinned:       st.Pinned,
				IsDemo:       false,
				Messages:     restoredMsgs,
				Queue:        restoreQueue(st.Queue),

				HandoffSource:     st.HandoffSource,
				HandoffGoal:       st.HandoffGoal,
				ContextWindowID:   st.ContextWindowID,
				ExternalSource:    st.ExternalSource,
				ExternalID:        st.ExternalID,
				ExternalUpdatedAt: st.ExternalUpdatedAt,
				ExternalMsgCount:  st.ExternalMsgCount,
			}
			if st.TUIStartedAt != "" {
				if ts, err := time.Parse(time.RFC3339Nano, st.TUIStartedAt); err == nil {
					th.tuiStartedAt = ts
					th.tuiUsed = true
				}
			}
			if len(restoredMsgs) > 0 {
				if config.HasThreadMessagesFile(path, thID) {
					th.savedMsgFP = threadMessagesFingerprint(th)
					th.savedMsgQuickSig = threadMessagesQuickSig(th)
				} else {
					// Legacy monolithic preferences.json still held inline messages;
					// trigger a one-time split migration into threads/<id>.json.
					repairedIDs = true
				}
			}
			a.Threads = append(a.Threads, th)
		}
		if p.ChatLayout == nil {
			a.resetChatPanes()
		} else {
			a.ActiveThreadID = ""
			a.restorePaneLayout(p.ChatLayout)
		}
	}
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

type persistJob struct {
	indexOnly bool
	fn        func()
}

func (a *App) lifecycleContext() context.Context {
	a.closeMu.Lock()
	defer a.closeMu.Unlock()
	if a.closeCtx == nil {
		a.closeCtx, a.closeCancel = context.WithCancel(context.Background())
	}
	return a.closeCtx
}

func (a *App) cancelLifecycle() {
	a.closeMu.Lock()
	cancel := a.closeCancel
	if a.closeCtx == nil {
		a.closeCtx, a.closeCancel = context.WithCancel(context.Background())
		cancel = a.closeCancel
	}
	a.closeMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) enqueuePersist(fn func()) {
	a.enqueuePersistJob(persistJob{fn: fn})
}

func (a *App) enqueuePersistJob(job persistJob) {
	if a.Win == nil {
		job.fn()
		return
	}
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	// Coalesce consecutive index-only writes waiting behind an active write so
	// rapid UI mutations (pinning, zoom, settings) do not trigger N full disk
	// saves back-to-back. Jobs with dirty thread writes or onSaved callbacks
	// are never dropped.
	if job.indexOnly && len(a.persistJobs) > 1 && a.persistJobs[len(a.persistJobs)-1].indexOnly {
		a.persistJobs[len(a.persistJobs)-1] = job
		return
	}
	a.persistWG.Add(1)
	a.persistJobs = append(a.persistJobs, job)
	if len(a.persistJobs) == 1 {
		go a.drainPersistence()
	}
}

func (a *App) drainPersistence() {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	for len(a.persistJobs) > 0 {
		job := a.persistJobs[0]
		a.persistMu.Unlock()
		job.fn()
		a.persistMu.Lock()
		a.persistJobs[0] = persistJob{}
		a.persistJobs = a.persistJobs[1:]
		a.persistWG.Done()
	}
}

func savedMessagesStart(th *Thread) int {
	// An imported transcript must remain readable even after the source disappears.
	if th.ImportedDir != nil {
		return 0
	}
	start := max(0, len(th.Messages)-60)
	for i, message := range th.Messages[:start] {
		if message.backgroundRun != nil {
			return max(0, i-1)
		}
	}
	if start > 0 && th.Messages[start].backgroundRun != nil {
		return start - 1
	}
	return start
}

func buildSavedMessages(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	start := savedMessagesStart(th)
	savedMsgs := make([]config.SavedMessage, 0, len(th.Messages)-start)
	for _, m := range th.Messages[start:] {
		sm := config.SavedMessage{
			ID:               m.ID,
			HandoffFrom:      string(m.HandoffFrom),
			HandoffTo:        string(m.HandoffTo),
			AutoHandoff:      m.autoHandoff,
			Outcome:          string(m.outcome),
			IsUser:           m.IsUser,
			Text:             m.Text,
			WorkDuration:     m.WorkDuration,
			BackgroundRun:    m.backgroundRun,
			Questions:        m.savedQuestions(),
			Usage:            (*config.SavedUsage)(m.Usage),
			CreatedPR:        (*config.SavedPRBadge)(m.CreatedPR),
			CI:               slices.Clone(m.CI),
			TimelineRecorded: m.timelineRecorded,
		}
		if m.InlineDiff != nil {
			for _, f := range inlineDiffFiles(th, m.InlineDiff) {
				sm.ChangedFiles = append(sm.ChangedFiles, config.SavedChangedFile{
					Name:       f.Name,
					Path:       f.Path,
					ChangeKind: f.ChangeKind,
					Added:      f.Added,
					Deleted:    f.Deleted,
				})
			}
		}
		for _, step := range m.PlanSteps {
			sm.Plan = append(sm.Plan, config.SavedPlanStep(step))
		}
		for _, ap := range m.Approvals {
			var decision string
			switch ap.State {
			case ApprovalApproved:
				decision = "approved"
			case ApprovalDenied:
				decision = "denied"
			case ApprovalCancelled:
				decision = "cancelled"
			default:
				continue
			}
			sm.Approvals = append(sm.Approvals, config.SavedApproval{
				ToolID: ap.ToolID, Headline: ap.Headline, Decision: decision,
			})
		}
		if m.Reasoning != nil && len(m.Reasoning.Steps) > 0 {
			sm.ReasoningDuration = m.Reasoning.Duration
			sm.ReasoningSteps = append([]string(nil), m.Reasoning.Steps...)
		}
		if m.Tools != nil && len(m.Tools.Items) > 0 {
			for _, it := range m.Tools.Items {
				sm.Tools = append(sm.Tools, config.SavedToolItem{
					ID:         it.ID,
					ParentID:   it.ParentID,
					Kind:       it.Kind,
					Action:     string(it.Action),
					Target:     it.Target,
					Summary:    it.Summary,
					Command:    it.command,
					Failed:     it.Failed,
					Approval:   it.Approval,
					Label:      it.Label,
					HookName:   it.HookName,
					Meta:       it.Meta,
					Detail:     truncateRunes(it.Detail, 6000),
					Images:     it.Images,
					ExitCode:   it.ExitCode,
					TextOffset: it.textOffset,
				})
			}
		}
		savedMsgs = append(savedMsgs, sm)
	}
	return savedMsgs
}

func fnvMix64(h, v uint64) uint64 {
	return (h ^ v) * 1099511628211
}

func fnvMixStr(h uint64, s string) uint64 {
	h = fnvMix64(h, uint64(len(s)))
	for i := 0; i < len(s); i++ {
		h = fnvMix64(h, uint64(s[i]))
	}
	return h
}

func mixQuestionCardSig(h uint64, q *QuestionCardState) uint64 {
	if q == nil {
		return fnvMix64(h, 0)
	}
	h = fnvMixStr(h, q.ID)
	h = fnvMix64(h, uint64(len(q.Questions))<<8|uint64(len(q.Answers)))
	var flags uint64
	if q.Submitted {
		flags |= 1
	}
	if q.Skipped {
		flags |= 2
	}
	if q.Collapsed {
		flags |= 4
	}
	if q.ReplyAsMessage {
		flags |= 8
	}
	h = fnvMix64(h, flags)
	if q.rev != nil {
		h = fnvMix64(h, uint64(q.rev.Peek()))
	}
	return h
}

// threadMessagesQuickSig computes a fast, allocation-free structural summary
// of th.Messages so savePreferences() skips full SHA-256 + json.Marshal + rune
// truncation on untouched threads.
func threadMessagesQuickSig(th *Thread) uint64 {
	if th == nil || len(th.Messages) == 0 {
		return 0
	}
	var h uint64 = 14695981039346656037
	start := savedMessagesStart(th)
	h = fnvMix64(h, uint64(len(th.Messages)))
	h = fnvMix64(h, uint64(start))
	for _, m := range th.Messages[start:] {
		if m == nil {
			h = fnvMix64(h, 0xff)
			continue
		}
		h = fnvMixStr(h, m.ID)
		h = fnvMixStr(h, m.Text)
		h = fnvMixStr(h, string(m.HandoffFrom))
		h = fnvMixStr(h, string(m.HandoffTo))
		if m.autoHandoff {
			h = fnvMix64(h, 1)
		}
		if m.timelineRecorded {
			h = fnvMix64(h, 2)
		}
		h = fnvMixStr(h, string(m.outcome))
		h = fnvMixStr(h, m.WorkDuration)
		if m.backgroundRun != nil {
			h = fnvMixStr(h, m.backgroundRun.ID)
		}
		if m.Usage != nil {
			h = fnvMix64(h, uint64(m.Usage.TotalTokens))
			h = fnvMix64(h, uint64(m.Usage.OutputTokens))
		}
		h = fnvMix64(h, uint64(len(m.CI)))
		for _, check := range m.CI {
			h = fnvMixStr(h, check.Result)
			h = fnvMixStr(h, check.URL)
			h = fnvMixStr(h, check.Head)
			h = fnvMixStr(h, check.Branch)
		}
		h = fnvMix64(h, uint64(len(m.PlanSteps)))
		for _, step := range m.PlanSteps {
			h = fnvMixStr(h, step.Status)
			h = fnvMixStr(h, step.Title)
		}
		h = mixQuestionCardSig(h, m.Questions)
		h = fnvMix64(h, uint64(len(m.LiveQuestions)))
		for _, q := range m.LiveQuestions {
			h = mixQuestionCardSig(h, q)
		}
		h = fnvMix64(h, uint64(len(m.Approvals)))
		for _, ap := range m.Approvals {
			if ap != nil {
				h = fnvMix64(h, uint64(ap.State))
			}
		}
		if m.Tools != nil {
			h = fnvMix64(h, uint64(len(m.Tools.Items)))
			for _, it := range m.Tools.Items {
				if it != nil {
					h = fnvMix64(h, uint64(len(it.Images))<<8|uint64(it.textOffset))
					if it.ExitCode != nil {
						h = fnvMix64(h, uint64(*it.ExitCode)+1)
					}
					if it.Failed {
						h = fnvMix64(h, 1)
					}
					h = fnvMixStr(h, it.Label)
					h = fnvMixStr(h, it.Target)
					h = fnvMixStr(h, it.Summary)
					h = fnvMixStr(h, it.Meta)
					h = fnvMixStr(h, it.command)
					h = fnvMixStr(h, it.Detail)
					h = fnvMixStr(h, it.Approval)
				}
			}
		}
		if m.Reasoning != nil {
			h = fnvMix64(h, uint64(len(m.Reasoning.Steps)))
			for _, step := range m.Reasoning.Steps {
				h = fnvMixStr(h, step)
			}
			h = fnvMixStr(h, m.Reasoning.Duration)
		}
		if m.InlineDiff != nil {
			h = fnvMix64(h, uint64(len(m.InlineDiff.Files))<<16|uint64(len(m.InlineDiff.Paths)))
			for _, f := range m.InlineDiff.Files {
				h = fnvMixStr(h, f.Path)
				h = fnvMixStr(h, f.ChangeKind)
				h = fnvMix64(h, uint64(f.Added)<<32|uint64(f.Deleted))
			}
		}
		if m.CreatedPR != nil {
			h = fnvMixStr(h, m.CreatedPR.Number)
			h = fnvMixStr(h, m.CreatedPR.URL)
			h = fnvMixStr(h, m.CreatedPR.Title)
		}
	}
	return h
}

func (th *Thread) turnRevValue() int {
	if th == nil || th.turnRev == nil {
		return 0
	}
	return th.turnRev.Peek()
}

func threadMessagesFingerprint(th *Thread) string {
	if th == nil || len(th.Messages) == 0 {
		return ""
	}
	h := sha256.New()
	writeSep := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	start := savedMessagesStart(th)
	for _, m := range th.Messages[start:] {
		writeSep(m.ID)
		if m.IsUser {
			writeSep("u")
		} else {
			writeSep("a")
		}
		writeSep(m.Text)
		writeSep(string(m.HandoffFrom))
		writeSep(string(m.HandoffTo))
		if m.autoHandoff {
			writeSep("auto-handoff")
		}
		writeSep(string(m.outcome))
		if data := m.savedQuestions(); len(data) > 0 {
			writeSep(string(data))
		}
		if m.timelineRecorded {
			writeSep("timeline")
		}
		writeSep(m.WorkDuration)
		if m.backgroundRun != nil {
			writeSep(m.backgroundRun.ID)
		}
		if m.Usage != nil {
			writeSep(fmt.Sprintf("%d:%d:%d:%d:%d:%.6f",
				m.Usage.InputTokens, m.Usage.OutputTokens, m.Usage.CachedTokens, m.Usage.ThinkingTokens, m.Usage.TotalTokens, m.Usage.CostUSD))
		}
		for _, check := range m.CI {
			writeSep(strconv.FormatInt(check.Started, 10))
			writeSep(check.Branch)
			writeSep(check.Head)
			writeSep(check.URL)
			writeSep(check.Result)
		}
		if m.CreatedPR != nil {
			writeSep(m.CreatedPR.Repo + "#" + m.CreatedPR.Number + ":" + m.CreatedPR.Title + ":" + m.CreatedPR.URL)
		}
		if m.InlineDiff != nil {
			for _, f := range inlineDiffFiles(th, m.InlineDiff) {
				writeSep(fmt.Sprintf("cf:%s:%s:%d:%d", f.Path, f.ChangeKind, f.Added, f.Deleted))
			}
		}
		for _, step := range m.PlanSteps {
			writeSep("pl:" + step.Title + ":" + step.Status)
		}
		for _, ap := range m.Approvals {
			writeSep(fmt.Sprintf("ap:%s:%s:%d", ap.ToolID, ap.Headline, ap.State))
		}
		if m.Reasoning != nil {
			writeSep(m.Reasoning.Duration)
			for _, st := range m.Reasoning.Steps {
				writeSep(st)
			}
		}
		if m.Tools != nil {
			for _, it := range m.Tools.Items {
				code := ""
				if it.ExitCode != nil {
					code = strconv.Itoa(*it.ExitCode)
				}
				writeSep(fmt.Sprintf("tc:%s:%s:%s:%s:%s:%s:%s:%t:%s:%s:%s:%s:%s:%d",
					it.ID, it.ParentID, it.Kind, it.Action, it.Target, it.Summary, it.command, it.Failed, it.Approval, it.Label, it.Meta, code, truncateRunes(it.Detail, 6000), it.textOffset))
				writeSep(it.HookName)
				for _, path := range it.Images {
					writeSep("img:" + path)
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (a *App) savePreferences() {
	a.savePreferencesAfter(nil)
}

func (a *App) savePreferencesAfter(onSaved func(error)) {
	if a.PrefsPath == "" {
		if onSaved != nil {
			onSaved(errors.New("Cove preferences path is unavailable"))
		}
		return
	}
	var enabled, quotaAgents []string
	for _, m := range availableModels {
		if a.EnabledAgents[m.Provider] {
			enabled = append(enabled, string(m.Provider))
		}
		if a.quota.tracked[m.Provider] {
			quotaAgents = append(quotaAgents, string(m.Provider))
		}
	}
	sidebar := config.SavedSidebar{
		Hidden:            a.SidebarHidden,
		PinnedCollapsed:   a.PinnedSectionCollapsed,
		ProjectsCollapsed: a.ProjectsSectionCollapsed,
		ChatsCollapsed:    a.ChatsSectionCollapsed,
	}
	// Snapshot only live groups. The background writer must not share mutable UI maps.
	var savedRepos []config.SavedRepo
	for _, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		if a.RepoCollapsed[r.ID] {
			if sidebar.CollapsedRepos == nil {
				sidebar.CollapsedRepos = make(map[string]bool)
			}
			sidebar.CollapsedRepos[r.ID] = true
		}
		savedRepos = append(savedRepos, config.SavedRepo{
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

	var (
		savedThreads []config.SavedThread
		dirtyWrites  = map[string][]config.SavedMessage{}
		activeIDs    = make(map[string]bool, len(a.Threads))
	)
	for _, th := range a.Threads {
		if th.IsDemo {
			continue
		}
		activeIDs[th.ID] = true
		if !th.isQuickChat() && (len(a.WorktreeCardCollapsed) > 0 || len(a.WorktreeNames) > 0) {
			key := worktreeGroupKey(th)
			if name := a.WorktreeNames[key]; name != "" {
				if sidebar.WorktreeNames == nil {
					sidebar.WorktreeNames = make(map[string]string)
				}
				sidebar.WorktreeNames[key] = name
			}
			if a.WorktreeCardCollapsed[key] {
				if sidebar.CollapsedWorktrees == nil {
					sidebar.CollapsedWorktrees = make(map[string]bool)
				}
				sidebar.CollapsedWorktrees[key] = true
			}
		}
		quickSig := threadMessagesQuickSig(th)
		turnRev := th.turnRevValue()
		if th.savedMsgFP == "" || quickSig != th.savedMsgQuickSig || turnRev != th.savedMsgTurnRev {
			fp := threadMessagesFingerprint(th)
			th.savedMsgQuickSig = quickSig
			th.savedMsgTurnRev = turnRev
			if fp != th.savedMsgFP {
				th.savedMsgFP = fp
				th.updatedAt = time.Now().UTC()
				dirtyWrites[th.ID] = buildSavedMessages(th)
			}
		}
		tuiStartedAt := ""
		if !th.tuiStartedAt.IsZero() && (th.tuiUsed || th.AgentTerm != nil || th.cancelTUIStart != nil) {
			tuiStartedAt = th.tuiStartedAt.UTC().Format(time.RFC3339Nano)
		}
		savedThreads = append(savedThreads, config.SavedThread{
			ID:           th.ID,
			RepoID:       th.RepoID,
			Title:        th.Title,
			CustomTitle:  th.CustomTitle,
			Branch:       th.Branch,
			BaseBranch:   th.BaseBranch,
			WorktreePath: th.WorktreePath,
			Workspace:    string(th.workspaceMode()),
			Provider:     string(th.Provider),
			ModelID:      th.ModelID,
			Effort:       th.Effort,
			ServiceTier:  th.ServiceTier,
			ModelLabel:   th.ModelLabel,
			ImportedDir:  th.ImportedDir,
			SessionID:    th.SessionID,
			TUIStartedAt: tuiStartedAt,
			Goal:         (*config.SavedGoal)(th.goal),
			Queue:        saveQueue(th.Queue),
			Unread:       th.Unread,
			ModeKey:      string(agent.NormalizePermissionMode(agent.Provider(th.Provider), th.Mode)),
			Pinned:       th.Pinned,
			ReviewNotes:  slices.Clone(th.ReviewNotes),

			HandoffSource:     th.HandoffSource,
			HandoffGoal:       th.HandoffGoal,
			ContextWindowID:   th.ContextWindowID,
			ExternalSource:    th.ExternalSource,
			ExternalID:        th.ExternalID,
			ExternalUpdatedAt: th.ExternalUpdatedAt,
			ExternalMsgCount:  th.ExternalMsgCount,
		})
	}
	var defaultModels map[string]string
	for k, v := range a.DefaultModels {
		if v != "" {
			if defaultModels == nil {
				defaultModels = make(map[string]string, len(a.DefaultModels))
			}
			defaultModels[string(k)] = v
		}
	}
	var defaultEfforts map[string]string
	for k, v := range a.DefaultEfforts {
		if v != "" {
			if defaultEfforts == nil {
				defaultEfforts = make(map[string]string, len(a.DefaultEfforts))
			}
			defaultEfforts[string(k)] = v
		}
	}
	var defaultModes map[string]string
	for k, v := range a.DefaultModes {
		if k != "" && v != "" {
			if defaultModes == nil {
				defaultModes = make(map[string]string, len(a.DefaultModes))
			}
			defaultModes[string(k)] = string(agent.NormalizePermissionMode(agent.Provider(k), v))
		}
	}
	var lastBaseBranches map[string]string
	if len(a.LastBaseBranches) > 0 {
		lastBaseBranches = make(map[string]string, len(a.LastBaseBranches))
		for k, v := range a.LastBaseBranches {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				lastBaseBranches[k] = strings.TrimSpace(v)
			}
		}
	}
	prefsPath := a.PrefsPath
	backgroundRuns := a.BackgroundRuns
	mobileSyncOn := a.MobileSyncEnabled
	indexPrefs := config.Preferences{
		Onboarded:                   !a.ShowOnboarding,
		Locale:                      a.LocaleOverride,
		HistoryChecked:              maps.Clone(a.historyChecked),
		EnabledAgents:               enabled,
		QuotaAgents:                 quotaAgents,
		LastProvider:                string(a.LastProvider),
		DefaultModels:               defaultModels,
		DefaultEfforts:              defaultEfforts,
		DefaultModes:                defaultModes,
		LastBaseBranches:            lastBaseBranches,
		Repos:                       savedRepos,
		Threads:                     savedThreads,
		ChatLayout:                  a.savePaneLayout(a.chatLayout, activeIDs),
		Sidebar:                     sidebar,
		WorkspaceName:               a.WorkspaceName,
		ExternalEditor:              a.ExternalEditor,
		ThemeMode:                   a.ThemeMode,
		CompactDensity:              a.CompactDensity,
		DiffLayout:                  a.DiffLayout,
		FontSize:                    a.EffectiveFontSize(),
		UIFont:                      strings.TrimSpace(a.UIFont),
		MonoFont:                    strings.TrimSpace(a.MonoFont),
		WorktreeRoot:                a.WorktreeRoot,
		BaseBranch:                  a.DefaultBaseBranch,
		RunSetupScript:              a.RunSetupScript,
		TmuxPersist:                 a.TmuxPersist,
		NotifyApproval:              a.NotifyApproval,
		NotifyComplete:              a.NotifyComplete,
		HookPort:                    a.HookPort,
		HideHookOutput:              a.HideHookOutput,
		DisableAutoUpdate:           a.DisableAutoUpdate,
		SkippedVersion:              a.SkippedVersion,
		BackgroundRuns:              &backgroundRuns,
		PreventSleep:                a.PreventSleep,
		MobileSyncEnabled:           &mobileSyncOn,
		MobileSyncNetwork:           a.MobileSyncNetwork,
		CustomSyncURL:               strings.TrimSpace(a.CustomSyncURL),
		RelayEnabled:                a.RelayEnabled,
		RelayURL:                    strings.TrimSpace(a.RelayURL),
		RelayHostID:                 strings.TrimSpace(a.RelayHostID),
		ExternalSyncOnStartup:       a.ExternalSyncOnStartup,
		ExternalSyncSkipOrcaFolders: a.ExternalSyncSkipOrcaFolders,
		ExternalSyncIncludeArchived: a.ExternalSyncIncludeArchived,
		ExternalSyncOrcaPath:        strings.TrimSpace(a.ExternalSyncOrcaPath),
		ExternalSyncT3CodePath:      strings.TrimSpace(a.ExternalSyncT3CodePath),
		BotsResidentEnabled:         boolPtr(a.BotsResidentEnabled),
		BotsMobilePushNeedsYou:      boolPtr(a.BotsMobilePushNeedsYou),
		BotsDefaultPermission:       a.BotsDefaultPermission,
		BotsAutoScanOrca:            a.BotsAutoScanOrca,
	}

	pruneOrphans := a.threadsPrune
	a.threadsPrune = false
	indexOnly := len(dirtyWrites) == 0 && !pruneOrphans && onSaved == nil
	batch := config.WorkspaceUpdate{Index: indexPrefs, Messages: dirtyWrites, Prune: pruneOrphans}
	eng := a.Engine
	save := func(u config.WorkspaceUpdate) error { return u.Save(prefsPath) }
	if a.resident != nil {
		save = a.resident.save
	}
	if eng != nil {
		baseSave := save
		save = func(u config.WorkspaceUpdate) error {
			return eng.SaveWorkspaceUpdate(u, baseSave)
		}
	}
	a.enqueuePersistJob(persistJob{
		indexOnly: indexOnly,
		fn: func() {
			err := save(batch)
			if err != nil {
				log.Printf("save workspace: %v", err)
			}
			if onSaved != nil {
				onSaved(err)
			}
		},
	})
}

// SavePreferences persists the current user preferences to disk when configured.
func (a *App) SavePreferences() {
	a.savePreferences()
}

// OpenSettings toggles or opens the Arc-styled Settings page.
func (a *App) OpenSettings() {
	if a.remoteWorkspace() != nil {
		a.SettingsSection = settingsSecRemote
		a.SettingsSearch = ""
	}
	a.ShowOnboarding = false
	a.closeTransientMenus()
	a.CommandPalette.Open = false
	a.ShowSettings = true
	if a.remoteWorkspace() == nil && len(a.ExternalSync.Sources) == 0 && (a.Win != nil || a.externalSyncDetectFunc != nil) {
		a.RefreshExternalSyncSources()
	}
	a.Sync()
}

// OpenOnboarding reopens the 2-step setup wizard from step 1.
func (a *App) OpenOnboarding() {
	if a.remoteWorkspace() != nil {
		a.toast(a.t("hosts.unsupported"))
		return
	}
	a.closeTransientMenus()
	a.CommandPalette.Open = false
	a.OnboardingStep = 0
	a.ShowOnboarding = true
	a.Sync()
}

// DisableLiveTerminal disables spawning real PTY subprocesses (useful in
// headless tests where only the fallback log view should run).
func (a *App) DisableLiveTerminal() {
	a.openTerminal = nil
	a.openAgentTerminal = nil
	a.loadSessionTranscript = nil
	if a.probeConnectorCLIsFunc == nil {
		// Prevent headless UI tests from probing the host machine's real PATH/CLIs.
		a.probeConnectorCLIsFunc = func(_ context.Context, kind bots.ConnectorKind) []bots.ConnectorCLIStatus {
			specs := bots.ConnectorCLIsForKind(kind)
			out := make([]bots.ConnectorCLIStatus, 0, len(specs))
			for _, sp := range specs {
				out = append(out, bots.ConnectorCLIStatus{Spec: sp})
			}
			return out
		}
	}
}

// NewTab opens a blank "New Chat" tab in the currently focused chat pane.
func (a *App) NewTab() {
	// Keep native menu accelerators and global shortcuts consistent across
	// Settings, Onboarding, and non-workspace pages (including remote-bots).
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	if r := a.remoteWorkspace(); r != nil {
		a.openRemoteBlankTab(a.focusedPane(), r.host)
		a.markTabs()
		return
	}
	a.openBlankTab(a.focusedPane())
	a.markTabs()
}

// SetLocale switches the active UI language (any supported BCP 47 tag in
// i18n.Supported, or "" to follow the OS locale) and syncs MyGo's native
// application locale and desktop menu bar when running live.
func (a *App) SetLocale(tag string) {
	if tag == "" {
		a.LocaleOverride = ""
	} else {
		a.LocaleOverride = i18n.Normalize(tag)
	}
	effective := a.LocaleOverride
	if a.Win != nil {
		mygo.App.SetLocale(a.LocaleOverride)
		if effective == "" {
			effective = mygo.App.Locale()
		}
	}
	if a.OnLocaleChanged != nil {
		a.OnLocaleChanged(i18n.Normalize(effective))
	}
}

func (a *App) lang() string {
	if a.LocaleOverride != "" {
		return i18n.Normalize(a.LocaleOverride)
	}
	// Never read reactive uiCtx.Locale() from a background goroutine while
	// deferSignalSync is active; fall back to lastLocale captured on the UI thread.
	if a.uiCtx != nil && !a.deferSignalSync.Load() {
		return i18n.Normalize(a.uiCtx.Locale())
	}
	return a.currentLocaleTag()
}

func (a *App) markCopied(key string) {
	c := a.uiCtx
	if a.copiedUntil == nil {
		a.copiedUntil = map[string]time.Time{}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	expiry := now.Add(1600 * time.Millisecond)
	a.copiedUntil[key] = expiry
	a.markChat()
	a.markSettings()
	if c != nil {
		c.After(1600*time.Millisecond, func() {
			if cur, ok := a.copiedUntil[key]; ok && !cur.After(expiry) {
				delete(a.copiedUntil, key)
				a.markChat()
				a.markSettings()
			}
		})
	}
}

func (a *App) isCopied(key string) bool {
	c := a.uiCtx
	if a.copiedUntil == nil {
		return false
	}
	until, ok := a.copiedUntil[key]
	if !ok {
		return false
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if until.After(now) {
		return true
	}
	delete(a.copiedUntil, key)
	return false
}

func (a *App) armConfirm(key string) {
	c := a.uiCtx
	if a.confirmUntil == nil {
		a.confirmUntil = map[string]time.Time{}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	expiry := now.Add(3 * time.Second)
	a.confirmUntil[key] = expiry
	a.markChat()
	a.markSidebar()
	if c != nil {
		c.After(3*time.Second, func() {
			if cur, ok := a.confirmUntil[key]; ok && !cur.After(expiry) {
				delete(a.confirmUntil, key)
				a.markChat()
				a.markSidebar()
			}
		})
	}
}

func (a *App) isConfirmArmed(key string) bool {
	c := a.uiCtx
	if a.confirmUntil == nil {
		return false
	}
	until, ok := a.confirmUntil[key]
	if !ok {
		return false
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if until.After(now) {
		return true
	}
	delete(a.confirmUntil, key)
	return false
}

func (a *App) clearConfirm(key string) {
	delete(a.confirmUntil, key)
	a.markChat()
	a.markSidebar()
}

func (a *App) toast(msg string) {
	// uiCtx.Toast mutates MyGo's reactive toast signal; defer to pendingToast
	// when called off the UI thread so syncScalarSignals flushes it safely.
	if a.uiCtx != nil && !a.deferSignalSync.Load() {
		a.uiCtx.Toast(msg)
		return
	}
	a.pendingToast = msg
}

func (a *App) t(key string) string {
	return i18n.T(a.lang(), key)
}

func (a *App) tf(key string, args map[string]any) string {
	return i18n.Tf(a.lang(), key, args)
}

func (a *App) toggleLocale() {
	a.SetLocale(i18n.NextLocale(a.lang()))
	a.savePreferences()
}

// ToggleSettings opens or closes the Settings page (no-op during Onboarding).
func (a *App) ToggleSettings() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	} else {
		a.OpenSettings()
	}
	a.markScreen()
}

// ToggleCommandPalette opens or closes the Cmd+K Command Palette.
func (a *App) ToggleCommandPalette() {
	if a.remoteWorkspace() != nil || a.ShowOnboarding {
		return
	}
	if a.CommandPalette.Open {
		a.closeCommandPalette()
	} else {
		a.OpenCommandPalette()
	}
	a.markOverlays()
}

// CloseActiveTab closes the active tab in the focused pane when in Workspace mode.
func (a *App) CloseActiveTab() {
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	p := a.focusedPane()
	a.closeTab(p, p.ActiveTab)
	a.markPanes()
}

// RenameActiveTab opens the rename modal for the active tab in Workspace mode.
func (a *App) RenameActiveTab() {
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	p := a.focusedPane()
	if tab := p.currentTab(); tab != nil {
		a.startRenameTab(a.lang(), p, tab)
		a.markOverlays()
	}
}

// ToggleTerminalTray toggles the slide-up terminal tray for the active tab (local or remote).
func (a *App) ToggleTerminalTray() {
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	if tab := a.activeTab(); tab != nil {
		if tab.HostURL != "" {
			if tab.ThreadID == "" {
				return
			}
			tab.ShowTray = !tab.ShowTray
			tab.ensureShowTraySig().Set(tab.ShowTray)
			if tab.ShowTray {
				if rw := a.remoteSessionForTab(tab); rw != nil {
					rw.ensureTerminal(tab.ThreadID, "shell", false)
				}
			}
			a.markChat()
			return
		}
		a.toggleTerminalTrayForTab(tab)
		tab.ensureShowTraySig().Set(tab.ShowTray)
		a.markChat()
	}
}

// hasBlockingOverlayOpen reports whether any floating menu, picker, modal, or
// lightbox is currently active and should prevent workspace shortcuts (such as
// Enter-to-approve) from firing behind the overlay.
func (a *App) hasBlockingOverlayOpen() bool {
	if (a.hosts.open != nil && a.hosts.open.Peek()) ||
		a.CommandPalette.Open ||
		a.TabMenu.Open ||
		a.ModelPicker.Open ||
		a.SimplePicker.Open ||
		a.LangPicker.Open ||
		a.FontPicker.Open ||
		a.sessionMenu.threadID != "" ||
		a.repoMenu.id != "" ||
		a.RenameTab.Open ||
		a.ConfirmDelete.Open ||
		a.CommitModal.Open ||
		a.NewWorktree.Open ||
		a.FolderImport.Open ||
		a.Update.ModalOpen ||
		a.AgentLogModalProvider != "" ||
		a.MobileQRModalOpen ||
		a.LightboxImagePath != "" {
		return true
	}
	if a.quotaPopoverOpen != nil && a.quotaPopoverOpen.Peek() {
		return true
	}
	if a.handoffOpen != nil && a.handoffOpen.Peek() {
		return true
	}
	if a.review.open != nil && a.review.open.Peek() {
		return true
	}
	return false
}

// ToggleSidebar toggles the sidebar on the current page (Workspace, Bots, Inbox, or Agents).
func (a *App) ToggleSidebar() {
	if a.ShowOnboarding || a.ShowSettings {
		return
	}
	switch a.activePage {
	case "bots":
		sig := a.ensureBotsCollapsed()
		sig.Set(!sig.Peek())
		a.markScreen()
		return
	case "inbox":
		sig := a.ensureInboxCollapsed()
		sig.Set(!sig.Peek())
		a.markScreen()
		return
	case "agents":
		sig := a.ensureAgentsCollapsed()
		sig.Set(!sig.Peek())
		a.markScreen()
		return
	}
	a.SidebarHidden = !a.SidebarHidden
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.markScreen()
}

// ToggleDiffPanel toggles the right-hand inspector for the active page
// (Changes inspector on Workspace, or Bots inspector on local/remote Bots).
func (a *App) ToggleDiffPanel() {
	if a.ShowOnboarding || a.ShowSettings {
		return
	}
	if a.activePage == "bots" {
		a.toggleBotsInspector()
		return
	}
	if a.activePage != "" {
		return
	}
	a.toggleDiffPanel()
	if a.ShowDiff {
		if rw, rtab := a.focusedRemoteTab(); rw != nil && rtab != nil && rtab.ThreadID != "" {
			rw.diff = true
			rw.loadDiff()
		}
	}
	a.markScreen()
	a.markDiff()
}

// ToggleSplit toggles side-by-side 2-pane chat mode when on a workspace page.
func (a *App) ToggleSplit() {
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	a.toggleSplitPane()
	a.markPanes()
}

// EffectiveFontSize returns the normalized base UI font size in [11, 18].
func (a *App) EffectiveFontSize() int {
	return config.ClampFontSize(a.FontSize)
}

// EffectiveUIFont returns the active UI font stack, preserving CJK/system fallbacks.
func (a *App) EffectiveUIFont() string {
	return components.ComposeFontStack(a.UIFont, components.UIFont)
}

// EffectiveMonoFont returns the active monospace font stack for code, diffs, and terminals.
func (a *App) EffectiveMonoFont() string {
	return components.ComposeFontStack(a.MonoFont, components.MonoFont)
}

// SetFontSize updates the base font size (clamped to [11, 18]) and persists it.
func (a *App) SetFontSize(size int) {
	clamped := config.ClampFontSize(size)
	if a.FontSize == clamped {
		return
	}
	a.FontSize = clamped
	a.savePreferences()
	a.markSettings()
}

// AdjustFontSize shifts the base font size by delta DIPs (e.g. +1 or -1).
func (a *App) AdjustFontSize(delta int) {
	a.SetFontSize(a.EffectiveFontSize() + delta)
}

// ResetFontSize restores the default appearance font size.
func (a *App) ResetFontSize() {
	a.SetFontSize(config.DefaultFontSize)
}

// SetUIFont sets the primary interface font family ("" restores Cove's default).
func (a *App) SetUIFont(family string) {
	trimmed := strings.TrimSpace(family)
	if a.UIFont == trimmed {
		return
	}
	a.UIFont = trimmed
	a.savePreferences()
	a.Sync()
}

// SetMonoFont sets the primary monospace font family ("" restores Cove's default)
// and updates any live embedded Ghostty terminals immediately.
func (a *App) SetMonoFont(family string) {
	trimmed := strings.TrimSpace(family)
	if a.MonoFont == trimmed {
		return
	}
	a.MonoFont = trimmed
	a.syncTerminalFonts()
	a.savePreferences()
	a.Sync()
}

func (a *App) syncTerminalFonts() {
	font := terminal.Font{Family: a.EffectiveMonoFont()}
	for _, th := range a.Threads {
		if th.Term != nil {
			th.Term.SetFont(font)
		}
		if th.AgentTerm != nil {
			th.AgentTerm.SetFont(font)
		}
	}
}

func (a *App) handleTerminalZoom(z terminal.Zoom) bool {
	// Route Cmd+=/Cmd+-/Cmd+0 inside a focused terminal to Cove's global font
	// size setting so terminal text stays in lockstep with c.SetZoom rather than
	// double-scaling or diverging from the rest of the workspace.
	if z.Reset {
		a.ResetFontSize()
	} else if z.Steps != 0 {
		a.AdjustFontSize(z.Steps)
	}
	return true
}

func (a *App) defaultOpenTerminal(dir string, env []string) (*terminal.Terminal, error) {
	workDir := expandHome(dir)
	if strings.TrimSpace(workDir) == "" {
		workDir, _ = os.Getwd()
	} else if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		// Never silently fall back to Cove's own process CWD when a worktree path is missing.
		return nil, fmt.Errorf("worktree directory does not exist: %s", workDir)
	}
	return terminal.New(terminal.Options{
		Dir:              workDir,
		Env:              env,
		Font:             terminal.Font{Family: a.EffectiveMonoFont()},
		OnZoom:           a.handleTerminalZoom,
		ShellIntegration: true,
	})
}

func (a *App) defaultOpenAgentTerminal(dir string, command []string, env []string) (*terminal.Terminal, error) {
	workDir := expandHome(dir)
	if strings.TrimSpace(workDir) == "" {
		workDir, _ = os.Getwd()
	} else if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		// Never silently fall back to Cove's own process CWD when a worktree path is missing.
		return nil, fmt.Errorf("worktree directory does not exist: %s", workDir)
	}
	return terminal.New(terminal.Options{
		Command:          command,
		Dir:              workDir,
		Env:              env,
		OnZoom:           a.handleTerminalZoom,
		ShellIntegration: true,
	})
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") && !(runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		return p
	}
	home := userHomeDir()
	if home == "" {
		return p
	}
	return filepath.Join(home, filepath.FromSlash(p[2:]))
}

// Close shuts down active agent processes, Ghostty terminals, the embedded
// remote sync server, and the Hook server. It is idempotent so quit paths that
// close before exiting never race with window OnClosed callbacks.
func (a *App) Close() {
	a.closeOnce.Do(func() {
		a.closeLocked()
	})
}

func (a *App) closeLocked() {
	var tuiThreads []*Thread
	var tuiReleases []<-chan struct{}
	for _, t := range a.Threads {
		if !t.IsDemo && (t.AgentTerm != nil || t.cancelTUIStart != nil || t.tuiUsed) {
			tuiThreads = append(tuiThreads, t)
		}
	}
	for _, rw := range a.hosts.sessions {
		if rw != nil {
			rw.closeAllTerminals()
		}
	}
	a.cancelLifecycle()
	if a.background.disconnect != nil {
		a.background.disconnect()
	}
	if a.resident == nil {
		a.StopRemoteServer()
	} else if a.resident.lease != nil {
		// Release the workspace only after the final queued write.
		defer a.resident.lease.Close()
	}
	if a.Update.cancel != nil {
		a.Update.cancel()
		a.Update.cancel = nil
	}
	a.closeAgentUpdates()
	a.closeQuotaPolling()
	a.stopPRPolling()
	a.stopOverlapPolling()
	for _, t := range a.Threads {
		if t.background == nil {
			t.cancelTurn()
		}
		if t.Term != nil {
			t.Term.Close()
			t.Term = nil
		}
		if rel := t.closeAgentTUI(); rel != nil {
			tuiReleases = append(tuiReleases, rel)
		}
	}
	if closer, ok := a.Runner.(interface{ Close() }); ok {
		closer.Close()
	}
	var engHS *agent.HookServer
	if a.Engine != nil {
		engHS = a.Engine.HookServer()
	}
	a.closeEngine()
	if a.HookServer != nil {
		if a.HookServer != engHS {
			_ = a.HookServer.Close()
		}
		a.HookServer = nil
	}
	if a.bots != nil && a.bots.mgr != nil {
		a.bots.mgr.StopControlServer()
		a.bots.mgr.Connectors().Stop()
		a.bots.mgr.Scheduler().Stop()
	}
	// Drain in-flight background diff refreshes and TUI history syncs before
	// running the final close-time TUI sync and persistence.
	a.diffRefreshWG.Wait()
	a.tuiSyncWG.Wait()
	a.syncTUIThreadsBeforeClose(tuiThreads, tuiReleases)
	a.persistWG.Wait()
	a.savePreferences()
	a.persistWG.Wait()
}

func (a *App) activeThread() *Thread {
	if t := a.threadByID(a.ActiveThreadID); t != nil {
		return t
	}
	if len(a.Threads) > 0 {
		return a.Threads[0]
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

func (a *App) resolvePalette() components.Palette {
	c := ui.Current()
	a.applyWindowTheme(c, a.ThemeMode)
	// Scale the entire native UI crisply via MyGo's content zoom so typography,
	// Markdown, DiffView, Ghostty terminals, icons, and fixed-height chrome stay
	// proportionally balanced without text clipping at larger sizes.
	c.SetZoom(float32(a.EffectiveFontSize()) / components.BaseFontSize)

	pal := components.AdaptivePalette()
	pal.UIFont = a.EffectiveUIFont()
	pal.MonoFont = a.EffectiveMonoFont()
	lightPal := components.NewPalette(false)
	lightPal.UIFont = pal.UIFont
	lightPal.MonoFont = pal.MonoFont
	uiTheme := components.UITheme(lightPal)
	mdTheme := markdown.DefaultTheme(uiTheme)
	mdTheme.Font = pal.UIFont
	mdTheme.CodeFont = pal.MonoFont
	mdTheme.FontSize = 13.5
	mdTheme.LineHeight = 1.55
	mdTheme.Text = pal.Text
	mdTheme.Muted = pal.TextMuted
	mdTheme.Link = pal.Link
	mdTheme.StrongWeight = components.WeightMedium
	mdTheme.LinkWeight = components.WeightMedium
	for i := range mdTheme.Headings {
		mdTheme.Headings[i].Weight = components.WeightMedium
	}
	a.MarkdownOpts.Theme = mdTheme
	if a.MarkdownOpts.LoadImage == nil {
		a.MarkdownOpts.LoadImage = a.loadMarkdownImage
	}
	if a.MarkdownOpts.Block == nil {
		a.MarkdownOpts.Block = a.renderMarkdownBlock
	}
	if a.MarkdownOpts.OnLink == nil {
		a.MarkdownOpts.OnLink = a.openMarkdownLink
	}
	if a.MarkdownOpts.LinkMenu == nil {
		a.MarkdownOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.MarkdownOpts.Preview == nil {
		a.MarkdownOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.MarkdownOpts.LinkIcon == nil {
		a.MarkdownOpts.LinkIcon = a.markdownLinkIcon
	}
	if a.MarkdownOpts.Resolve == nil {
		a.MarkdownOpts.Resolve = a.resolveMarkdownReference
	}
	if a.MarkdownOpts.CodeLink == nil {
		a.MarkdownOpts.CodeLink = a.resolveCodeLink
	}
	a.installMarkdownDiagramHooks(&a.MarkdownOpts)

	rsTheme := markdown.DefaultTheme(uiTheme)
	rsTheme.Font = pal.UIFont
	rsTheme.CodeFont = pal.MonoFont
	rsTheme.FontSize = 12
	rsTheme.LineHeight = 1.55
	rsTheme.Text = pal.TextSecondary
	rsTheme.Muted = pal.TextMuted
	rsTheme.Link = pal.Link
	rsTheme.StrongWeight = components.WeightMedium
	rsTheme.LinkWeight = components.WeightMedium
	for i := range rsTheme.Headings {
		rsTheme.Headings[i].Weight = components.WeightMedium
	}
	a.ReasoningMDOpts.Theme = rsTheme
	if a.ReasoningMDOpts.LoadImage == nil {
		a.ReasoningMDOpts.LoadImage = a.loadMarkdownImage
	}
	if a.ReasoningMDOpts.Block == nil {
		a.ReasoningMDOpts.Block = a.renderMarkdownBlock
	}
	if a.ReasoningMDOpts.OnLink == nil {
		a.ReasoningMDOpts.OnLink = a.openMarkdownLink
	}
	if a.ReasoningMDOpts.LinkMenu == nil {
		a.ReasoningMDOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.ReasoningMDOpts.Preview == nil {
		a.ReasoningMDOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.ReasoningMDOpts.LinkIcon == nil {
		a.ReasoningMDOpts.LinkIcon = a.markdownLinkIcon
	}
	if a.ReasoningMDOpts.Resolve == nil {
		a.ReasoningMDOpts.Resolve = a.resolveMarkdownReference
	}
	if a.ReasoningMDOpts.CodeLink == nil {
		a.ReasoningMDOpts.CodeLink = a.resolveCodeLink
	}
	a.installMarkdownDiagramHooks(&a.ReasoningMDOpts)

	userTheme := markdown.DefaultTheme(uiTheme)
	userTheme.Font = pal.UIFont
	userTheme.CodeFont = pal.MonoFont
	userTheme.FontSize = 13
	userTheme.LineHeight = 1.45
	userTheme.Text = pal.Text
	userTheme.Muted = pal.TextMuted
	userTheme.Link = pal.Link
	// Enforce DESIGN.md's strict two-weight hierarchy inside user bubbles too.
	userTheme.StrongWeight = components.WeightMedium
	userTheme.LinkWeight = components.WeightMedium
	for i := range userTheme.Headings {
		userTheme.Headings[i].Weight = components.WeightMedium
	}
	a.UserMDOpts.Theme = userTheme
	if a.UserMDOpts.OnLink == nil {
		a.UserMDOpts.OnLink = a.openMarkdownLink
	}
	if a.UserMDOpts.LinkMenu == nil {
		a.UserMDOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.UserMDOpts.Preview == nil {
		a.UserMDOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.UserMDOpts.LinkIcon == nil {
		a.UserMDOpts.LinkIcon = a.markdownLinkIcon
	}
	return pal
}

// View is the top-level MyGo 1.0 retained UI entry point. It runs once when
// the window mounts; all reactive updates flow through signals.
func (a *App) View() {
	c := ui.Current()
	a.testMu.Lock()
	a.uiCtx = c
	a.testMu.Unlock()
	a.windowActive = c.WindowActive()
	a.setLastLocale(c.Locale())
	a.ensureSignals()
	// Push current App fields into signals before binding effects so a View()
	// remount (e.g. on system locale change) never overwrites App fields with
	// stale signal values from before the remount.
	a.syncScalarSignals()
	pal := a.resolvePalette()
	a.bindFieldEffects(c)

	if a.pendingToast != "" {
		msg := a.pendingToast
		a.pendingToast = ""
		c.Toast(msg)
	}

	// Global desktop shortcuts live on the root retained view and check active
	// screen state inside each handler so shortcuts never duplicate or leak.
	ui.Shortcut(ui.Cmd, ui.KeyK, a.ToggleCommandPalette)
	ui.Shortcut(ui.Cmd, ui.KeyComma, a.ToggleSettings)
	// Global font-size shortcuts work across main workspace and Settings, except
	// while the image lightbox owns zoom gestures.
	zoomIn := func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.AdjustFontSize(1)
	}
	ui.Shortcut(ui.Cmd, ui.KeyEqual, zoomIn)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, zoomIn)
	ui.Shortcut(ui.Cmd, ui.KeyMinus, func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.AdjustFontSize(-1)
	})
	ui.Shortcut(ui.Cmd, ui.Key0, func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.ResetFontSize()
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		if a.remoteWorkspace() != nil && !a.ShowSettings {
			if a.activePage == "bots" && a.closeBotsTransientMenus() {
				return
			}
			if a.LangPicker.Open {
				a.LangPicker.Open = false
				a.markOverlays()
			}
			return
		}
		if a.ShowOnboarding {
			return
		}
		if a.ShowSettings {
			if a.CommandPalette.Open || a.Update.ModalOpen || a.AgentLogModalProvider != "" || a.MobileQRModalOpen {
				return
			}
			if a.closeQuotaPopover() {
				return
			}
			if a.FontPicker.Open {
				a.closeFontPicker()
				a.markOverlays()
			} else if a.LangPicker.Open {
				a.LangPicker.Open = false
				a.markOverlays()
			} else if a.ModelPicker.Open {
				a.closeModelPicker()
				a.markOverlays()
			} else if strings.TrimSpace(a.SettingsSearch) != "" {
				a.SettingsSearch = ""
				a.markSettings()
			} else {
				a.closeSettings()
				a.markScreen()
			}
			return
		}
		if a.CommandPalette.Open {
			return
		}
		if a.closeQuotaPopover() {
			return
		}
		if a.ModelPicker.Open {
			a.closeModelPicker()
			return
		}
		if a.activePage != "" {
			if a.activePage == "bots" && a.closeBotsTransientMenus() {
				return
			}
			if a.activePage == "inbox" && a.inboxQuery != nil && strings.TrimSpace(a.inboxQuery.Peek()) != "" {
				a.inboxQuery.Set("")
			}
			return
		}
		if a.LightboxImagePath != "" {
			a.closeImageLightbox()
			a.markOverlays()
		} else if a.TabMenu.Open {
			a.closeTabContextMenu()
			a.markOverlays()
		} else if a.sessionMenu.threadID != "" {
			a.closeSessionMenu()
		} else if a.repoMenu.id != "" {
			a.closeRepoMenu()
		} else if a.SimplePicker.Open {
			a.SimplePicker.Open = false
			a.markOverlays()
		} else if a.LangPicker.Open {
			a.LangPicker.Open = false
			a.markOverlays()
		} else if a.handoff != nil && a.handoff.kind != handoffContinue {
			a.handoff = nil
			a.markDiff()
			a.markOverlays()
		} else if tab := a.activeTab(); tab != nil && tab.edit != nil {
			a.finishMessageEdit(tab)
		}
	})

	ui.Shortcut(ui.Cmd, ui.KeyB, a.ToggleSidebar)
	ui.Shortcut(ui.Cmd, ui.KeyD, a.ToggleDiffPanel)
	ui.Shortcut(ui.Cmd, ui.KeyT, a.NewTab)
	ui.Shortcut(ui.Cmd, ui.KeyN, a.NewTab)
	ui.Shortcut(ui.Cmd, ui.KeyW, a.CloseActiveTab)
	ui.Shortcut(ui.Cmd, ui.KeyR, a.RenameActiveTab)
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, a.ToggleSplit)
	ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, func() {
		if a.remoteWorkspace() != nil {
			return
		}
		if a.ShowOnboarding || a.ShowSettings || !a.canNavBack() {
			return
		}
		a.navBack()
		a.Sync()
	})
	ui.Shortcut(ui.Cmd, ui.KeyBracketRight, func() {
		if a.remoteWorkspace() != nil {
			return
		}
		if a.ShowOnboarding || a.ShowSettings || !a.canNavForward() {
			return
		}
		a.navForward()
		a.Sync()
	})
	tabNumKeys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	for i, key := range tabNumKeys {
		idx := i
		ui.Shortcut(ui.Cmd, key, func() {
			if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
				return
			}
			if r := a.remoteWorkspace(); r != nil {
				if len(r.tabs) > 0 {
					r.selectTab(r.tabs[min(idx, len(r.tabs)-1)])
				}
				return
			}
			p := a.focusedPane()
			if len(p.Tabs) > 0 {
				target := idx
				if idx == 8 || target >= len(p.Tabs) {
					target = len(p.Tabs) - 1
				}
				p.ActiveTab = target
				a.focusPane(p)
				a.setThreadUnread(a.threadByID(p.Tabs[target].ThreadID), false)
				a.markTabs()
			}
		})
	}
	ui.Shortcut(ui.Ctrl, ui.KeyBackquote, a.ToggleTerminalTray)

	root := ui.Box().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(pal.Background),
		style.Dynamic(func() style.Attr { return style.Font(a.sig.uiFont.Get()) }),
		style.FontWeight(components.WeightRegular),
		style.LetterSpacing(components.TrackingBody),
	)
	a.rootEl = root

	type screen struct {
		remote               *remoteWorkspace
		onboarding           bool
		locale, windowLocale string
	}
	screenMode := func() screen {
		loc := a.sig.locale.Get()
		// Read c.Locale() so window locale changes (e.g. Tester.SetLocale) re-render localized text.
		winLoc := c.Locale()
		a.setLastLocale(winLoc)
		return screen{a.hosts.current.Get(), a.sig.showOnboarding.Get(), loc, winLoc}
	}

	pageKey := func() string {
		if a.sig.showSettings.Get() {
			return "settings"
		}
		if rw := a.hosts.current.Get(); rw != nil {
			switch a.sig.activePage.Get() {
			case "bots":
				return "remote-bots:" + rw.host.URL
			case "agents":
				return "remote-agents"
			case "inbox":
				return "inbox"
			default:
				return ""
			}
		}
		return a.sig.activePage.Get()
	}

	fontKey := func() string {
		return a.sig.uiFont.Get() + "\x00" + a.sig.monoFont.Get()
	}

	root.Children(func() {
		ui.DynamicOn(fontKey, func(_ string) {
			activePal := a.resolvePalette()
			ui.DynamicOn(screenMode, func(mode screen) {
				switch {
				case mode.onboarding:
					a.renderOnboarding(activePal)
				default:
					ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
						a.renderNavRail(activePal)
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
							ui.DynamicOn(pageKey, func(page string) {
								switch page {
								case "remote-agents":
									if mode.remote != nil {
										mode.remote.renderAgentsPage(activePal)
									}
									return
								case "settings":
									a.renderSettingsPage(activePal)
									return
								case "bots":
									a.renderBotsPage(activePal)
									return
								case "agents":
									a.renderAgents(activePal)
									return
								case "inbox":
									a.renderInbox(activePal)
									return
								}
								if strings.HasPrefix(page, "remote-bots:") {
									a.renderBotsPage(activePal)
									return
								}
								ui.Show(func() bool { return a.sig.sidebarHidden.Get() },
									func() { a.renderMainArea(activePal) },
									func() {
										ui.Split(a.sig.sidebarWidth,
											func() { a.renderSidebar(activePal) },
											func() { a.renderMainArea(activePal) },
										).Reset(defaultSidebarWidth).Style(style.Width(style.Fill), style.Height(style.Fill))
									},
								)
							})
						})
					})
				}
			})

			// Floating overlays, popovers, and modals stay outside the main workspace
			// layout tree and mount/unmount independently via their own signals.
			a.renderTabContextMenu(activePal)
			a.renderRepoMenu(activePal)
			a.renderSessionMenu(activePal)
			a.renderModelPickerPopover(activePal)
			a.renderSimplePickerPopover(activePal)
			a.renderLangPickerPopover(activePal)
			a.renderFontPickerPopover(activePal)
			a.renderUpdateModal(activePal)
			a.renderAgentLogModal(activePal)
			a.renderHistoryImport(activePal)
			a.renderBotsModals(activePal)
			a.renderImageLightbox(activePal)
			a.renderCommandPalette(activePal)
			a.renderHosts(activePal)
		})
		a.renderToastViewport(pal)
	})
}

func (a *App) currentWinBounds() ui.Rect {
	if a.rootEl.Valid() {
		if r := a.rootEl.Bounds(); r.W > 0 && r.H > 0 {
			return r
		}
	}
	if a.uiCtx != nil {
		sz := a.uiCtx.Size().Peek()
		return ui.Rect{W: sz.Width, H: sz.Height}
	}
	return ui.Rect{W: 1320, H: 840}
}

// renderToastViewport replaces MyGo's default bottom-of-window toast bar so
// notifications appear at the top-center of the active content pane without
// obscuring the composer or Send button.
func (a *App) renderToastViewport(pal components.Palette) {
	ui.ToastViewportBase(
		func(viewport ui.Element) {
			// PassThrough + absolute inset positioning ensures the toast layer never
			// intercepts pointer hits on the tab bar, subheader, or sidebar behind it.
			viewport.PassThrough(true).Style(
				style.Position(style.Absolute),
				style.Dynamic(func() style.Attr {
					topPad := float32(16)
					var leftPad, rightPad float32
					switch {
					case a.sig.showOnboarding.Get():
						topPad = 18
					case a.sig.showSettings.Get():
						topPad = 18
						leftPad = navRailWidth + a.sig.sidebarWidth.Get()
					case a.sig.activePage.Get() != "":
						topPad = 18
						leftPad = navRailWidth
						page := a.sig.activePage.Get()
						if (page == "bots" && !a.ensureBotsCollapsed().Get()) || (page == "inbox" && !a.ensureInboxCollapsed().Get()) || (page == "agents" && !a.ensureAgentsCollapsed().Get()) {
							leftPad += a.sig.sidebarWidth.Get()
						}
					default:
						topPad = 96
						winBounds := a.currentWinBounds()
						chatBounds := a.chatAreaBounds
						if a.chatWrapEl.Valid() {
							if r := a.chatWrapEl.Bounds(); r.W > 0 {
								chatBounds = r
							}
						}
						if chatBounds.W > 0 && winBounds.W > 0 {
							leftPad = max(0, chatBounds.X)
							rightPad = max(0, winBounds.W-(chatBounds.X+chatBounds.W))
						} else if !a.sig.sidebarHidden.Get() {
							leftPad = navRailWidth + a.sig.sidebarWidth.Get()
						} else {
							leftPad = navRailWidth
						}
					}
					return style.Of(style.Top(topPad), style.Left(leftPad), style.Right(rightPad))
				}),
				style.Justify(style.Start),
				style.Align(style.Center),
				style.Gap(8),
			)
		},
		func(toast ui.ToastParts) {
			toast.Root.Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(10),
				style.Padding(8, 14),
				style.Radius(10),
				style.Background(pal.Surface),
				style.BorderWidth(1),
				style.BorderColor(pal.BorderStrong),
				style.Shadow(style.BoxShadow{Y: 8, Blur: 24, Color: pal.ShadowSoft}),
				components.ToastTransition,
			).Children(func() {
				ui.Text(toast.Toast.Title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
				if toast.Toast.Action != "" {
					toast.ActionButton().Label(toast.Toast.Action).Style(
						style.Padding(3, 8),
						style.Radius(6),
						style.Background(pal.PrimaryBg),
						style.Cursor(style.CursorPointer),
					).Children(func() {
						ui.Text(toast.Toast.Action).Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.PrimaryText), style.SingleLine(true))
					})
				}
			})
		},
	)
}

func (a *App) renderMainArea(pal components.Palette) {
	inspectorKey := func() string {
		a.sig.tabsRev.Get()
		a.sig.panesRev.Get()
		if tab := a.activeTab(); tab != nil && tab.HostURL != "" {
			return "remote:" + tab.HostURL + ":" + tab.ID + ":" + tab.ThreadID
		}
		return "local"
	}
	ui.Show(func() bool { return a.sig.showDiff.Get() },
		func() {
			ui.SplitPercent(a.sig.diffChatPct,
				func() { a.renderChatPanes(pal) },
				func() {
					ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
						ui.DynamicOn(inspectorKey, func(k string) {
							if k != "local" {
								if rw, rtab := a.focusedRemoteTab(); rw != nil && rtab != nil {
									rw.renderUnifiedInspector(pal, rtab)
									return
								}
							}
							ui.Show(a.sig.showPR.Get, func() { a.renderPRPanel(pal) }, func() { a.renderDiffPanel(pal) })
						})
					})
				},
			).Reset(62).Style(style.Width(style.Fill), style.Height(style.Fill))
		},
		func() {
			a.renderChatPanes(pal)
		},
	)
}

func (a *App) renderChatPanes(pal components.Palette) {
	wrap := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
	a.chatWrapEl = wrap
	ui.Effect(func() {
		_ = wrap.Size().Get()
		if r := wrap.Bounds(); r.W > 0 {
			a.chatAreaBounds = r
		}
	})
	wrap.Children(func() {
		ui.DynamicOn(a.sig.chatLayout.Get, func(layout *paneLayout) {
			a.renderPaneLayout(pal, layout, true, true)
		})
	})
}

func (a *App) selectThread(id string) {
	target := a.focusedPane()
	// Saved layouts can already contain duplicates. Prefer the focused pane.
	if len(a.Panes) > 1 && target.threadTabIndex(id) < 0 {
		for _, pane := range a.Panes {
			if pane != target && pane.threadTabIndex(id) >= 0 {
				target = pane
				break
			}
		}
	}
	a.openThreadInPane(target, id)
}

const navPagePrefix = "page:"

func (a *App) recordNav(entry string) {
	if a.navigatingHistory || entry == "" {
		return
	}
	if len(a.NavHistory) > 0 && a.NavIdx >= 0 && a.NavIdx < len(a.NavHistory) {
		if a.NavHistory[a.NavIdx] == entry {
			return
		}
		a.NavHistory = a.NavHistory[:a.NavIdx+1]
	}
	a.NavHistory = append(a.NavHistory, entry)
	if len(a.NavHistory) > 50 {
		a.NavHistory = a.NavHistory[len(a.NavHistory)-50:]
	}
	a.NavIdx = len(a.NavHistory) - 1
}

func (a *App) navEntryValid(entry string) bool {
	if strings.HasPrefix(entry, navPagePrefix) {
		page := strings.TrimPrefix(entry, navPagePrefix)
		return page == "" || page == "agents" || page == "inbox" || page == "bots"
	}
	return a.threadByID(entry) != nil
}

func (a *App) applyNavEntry(entry string) {
	a.navigatingHistory = true
	defer func() { a.navigatingHistory = false }()
	if strings.HasPrefix(entry, navPagePrefix) {
		a.setActivePage(strings.TrimPrefix(entry, navPagePrefix))
		return
	}
	a.selectThread(entry)
}

func (a *App) canNavBack() bool {
	for i := a.NavIdx - 1; i >= 0; i-- {
		if a.navEntryValid(a.NavHistory[i]) {
			return true
		}
	}
	return false
}

func (a *App) canNavForward() bool {
	for i := a.NavIdx + 1; i < len(a.NavHistory); i++ {
		if a.navEntryValid(a.NavHistory[i]) {
			return true
		}
	}
	return false
}

func (a *App) navBack() {
	for i := a.NavIdx - 1; i >= 0; i-- {
		entry := a.NavHistory[i]
		if a.navEntryValid(entry) {
			a.NavIdx = i
			a.applyNavEntry(entry)
			return
		}
	}
}

func (a *App) navForward() {
	for i := a.NavIdx + 1; i < len(a.NavHistory); i++ {
		entry := a.NavHistory[i]
		if a.navEntryValid(entry) {
			a.NavIdx = i
			a.applyNavEntry(entry)
			return
		}
	}
}

func (a *App) toggleTerminalTrayForTab(tab *ChatTab) {
	tab.ShowTray = !tab.ShowTray
	if !tab.ShowTray || tab.ThreadID == "" {
		return
	}
	t := a.threadByID(tab.ThreadID)
	if t == nil || a.isRemovingWorktree(t) || t.Term != nil || t.termOpening || a.openTerminal == nil {
		return
	}
	var termEnv []string
	if a.HookServer != nil {
		termEnv = append(termEnv,
			"COVE_HOOK_URL="+a.HookServer.ThreadURL(t.ID),
			"COVE_THREAD_ID="+t.ID,
		)
	}
	workDir := a.effectiveWorkDir(t)
	openFn := a.openTerminal
	if a.Win != nil {
		t.termOpening = true
		threadID := t.ID
		go func() {
			term, err := openFn(workDir, termEnv)
			a.postOnUI(func() {
				cur := a.threadByID(threadID)
				if cur == nil {
					if term != nil {
						term.Close()
					}
					return
				}
				cur.termOpening = false
				if err != nil {
					cur.TermErr = err.Error()
					a.toast(a.tf("toast.termFallback", map[string]any{"err": err.Error()}))
					a.markChat()
					return
				}
				if cur.Term != nil {
					term.Close()
					return
				}
				cur.Term = term
				cur.TermErr = ""
				a.markChat()
			})
		}()
		return
	}
	term, err := openFn(workDir, termEnv)
	if err != nil {
		t.TermErr = err.Error()
		a.toast(a.tf("toast.termFallback", map[string]any{"err": err.Error()}))
		return
	}
	t.Term = term
	t.TermErr = ""
}

func (a *App) addQuoteRefToTab(tab *ChatTab, ref string) {
	if tab == nil {
		return
	}
	if !slices.Contains(tab.QuotedRefs, ref) {
		tab.QuotedRefs = append(tab.QuotedRefs, ref)
	}
}

func (a *App) removeQuoteRefFromTab(tab *ChatTab, ref string) {
	if tab == nil {
		return
	}
	tab.QuotedRefs = slices.DeleteFunc(tab.QuotedRefs, func(v string) bool { return v == ref })
}

func threadActiveRun(t *Thread) (busy bool, liveMsg *Message) {
	if t == nil {
		return false, nil
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if t.Messages[i].ThinkingLive {
			liveMsg = t.Messages[i]
			break
		}
	}
	return t.RunHandle != nil || liveMsg != nil, liveMsg
}

func formatPromptDisplay(text string, refs []string) string {
	displayText := strings.TrimSpace(text)
	if len(refs) == 0 {
		return displayText
	}
	tags := make([]string, 0, len(refs))
	for _, r := range refs {
		if strings.TrimSpace(r) != "" {
			tags = append(tags, "@"+strings.TrimSpace(r))
		}
	}
	if len(tags) == 0 {
		return displayText
	}
	if displayText != "" {
		return strings.Join(tags, " ") + " " + displayText
	}
	return strings.Join(tags, " ")
}

func (a *App) sendMessageInTab(pane *ChatPane, tab *ChatTab) {
	if th := a.threadByID(tab.ThreadID); th != nil && th.ImportedDir != nil {
		if strings.TrimSpace(tab.ComposerInput) != "" || len(tab.Attachments) > 0 {
			// A slow filesystem or a native picker may outlive the submitted draft.
			text, refs, atts := tab.ComposerInput, slices.Clone(tab.QuotedRefs), slices.Clone(tab.Attachments)
			edit, change := tab.edit, tab.pendingSwitch
			a.checkHistoryDir(th, func() {
				current, _, mounted := a.findPaneAndTab(pane.ID, tab.ID)
				if current != pane || mounted != tab || tab.ThreadID != th.ID || pane.currentTab() != tab ||
					tab.ComposerInput != text || tab.edit != edit || tab.pendingSwitch != change ||
					!slices.Equal(refs, tab.QuotedRefs) || !slices.EqualFunc(atts, tab.Attachments, func(x, y Attachment) bool { return x.ID == y.ID && x.Path == y.Path }) {
					return
				}
				a.sendCheckedMessage(pane, tab)
			})
		}
		return
	}
	a.sendCheckedMessage(pane, tab)
}

func (a *App) sendCheckedMessage(pane *ChatPane, tab *ChatTab) {
	text := strings.TrimSpace(tab.ComposerInput)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	if text == "" && len(atts) == 0 {
		return
	}
	a.focusPane(pane)
	t := a.threadByID(tab.ThreadID)
	if t != nil && t.worktreeMissing {
		a.toast(a.t("chat.worktreeMissing"))
		return
	}
	if h := tab.pendingSwitch; h != nil {
		if !a.canStartHandoff(t, h) {
			a.toast(a.t("handoff.busy"))
			return
		}
		tab.pendingSwitch = nil
		tab.ComposerInput, tab.QuotedRefs, tab.Attachments = "", nil, nil
		a.switchAgent(t, h)
		a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts, handoff: h})
		a.Sync()
		return
	}
	if t == nil || a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	goalCommand := agent.IsGoalCommand(agent.Provider(t.Provider), text)
	if goalCommand {
		if len(atts) > 0 || len(refs) > 0 {
			a.toast(a.t("goal.textOnly"))
			return
		}
		// Claude reports terminal-only commands after reading its first prompt.
		if t.Provider == ProviderClaude && t.AvailableCommands != nil && !t.supportsGoal() {
			a.toast(a.t("goal.tuiOnly"))
			return
		}
	}
	a.setThreadUnread(t, false)
	if tab.edit != nil {
		a.sendMessageEdit(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts})
		return
	}
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.Attachments = nil
	if goalCommand && t.Provider == ProviderCodex {
		a.sendGoalCommand(tab, t, text)
		return
	}
	a.sendOrQueuePrompt(tab, t, text, refs, atts)
}

func (a *App) sendOrQueuePrompt(tab *ChatTab, t *Thread, text string, refs []string, atts []Attachment) {
	if a.engineTurnEligible(t) {
		msg := QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}
		if t.monitoringTasks() && a.continueWithTasks(tab, t, msg) {
			return
		}
		if t.goalActionPending(t.goalControlKey(text)) {
			return
		}
		if handled, queued := a.dispatchEngineQueuedMessage(tab, t, msg); handled {
			if queued {
				a.toast(a.tf("toast.queuedMessage", map[string]any{"pos": len(t.Queue)}))
			}
			return
		}
	}
	if busy, _ := threadActiveRun(t); busy {
		if t.monitoringTasks() && a.continueWithTasks(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}) {
			return
		}
		if t.goalActionPending(t.goalControlKey(text)) {
			return
		}
		a.enqueueMessage(t, QueuedMessage{
			ID:          a.nextID("qm"),
			Text:        text,
			QuotedRefs:  refs,
			Attachments: atts,
		})
		a.toast(a.tf("toast.queuedMessage", map[string]any{"pos": len(t.Queue)}))
		return
	}
	a.dispatchPromptToThread(tab, t, text, refs, atts)
}

func (a *App) enqueueMessage(t *Thread, msg QueuedMessage) {
	t.Queue = append(t.Queue, msg)
	a.publishQueue(t)
}

func (a *App) publishQueue(t *Thread) {
	if !t.IsDemo {
		a.savePreferences()
	}
	a.publishRemoteEvent("thread.queue", map[string]string{"thread_id": t.ID})
}

// steerMessageInTab interrupts the active turn on tab's thread (when busy) and
// immediately sends the composer draft as the next turn.
func (a *App) steerMessageInTab(pane *ChatPane, tab *ChatTab) {
	t := a.threadByID(tab.ThreadID)
	if tab.pendingSwitch != nil || tab.edit != nil || t != nil && agent.IsGoalCommand(agent.Provider(t.Provider), tab.ComposerInput) {
		a.sendMessageInTab(pane, tab)
		return
	}
	c := a.uiCtx
	text := strings.TrimSpace(tab.ComposerInput)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	if text == "" && len(atts) == 0 {
		return
	}
	a.focusPane(pane)
	if t == nil || a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	a.setThreadUnread(t, false)
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.Attachments = nil

	if busy, liveMsg := threadActiveRun(t); busy {
		prompt := QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}
		if t.background != nil {
			a.steerBackgroundRun(t, prompt)
			return
		}
		if a.engineThread(t) != nil {
			if a.engineSteerPrompt(t, prompt) {
				if c != nil {
					c.Toast(a.t("toast.steeredMessage"))
				}
			}
			a.Sync()
			return
		}
		if a.trySteerActiveRun(tab, t, liveMsg, prompt) {
			return
		}
		a.cancelActiveTurnForSteer(t, liveMsg)
		if c != nil {
			c.Toast(a.t("toast.steeredMessage"))
		}
	}
	a.dispatchPromptToThread(tab, t, text, refs, atts)
}

func (a *App) steerQueuedMessage(pane *ChatPane, tab *ChatTab, t *Thread, idx int) bool {
	c := a.uiCtx
	if t == nil || idx < 0 || idx >= len(t.Queue) || !a.checkAgentCLI(t.Provider) {
		return false
	}
	if pane != nil {
		a.focusPane(pane)
	}
	a.setThreadUnread(t, false)
	qm := t.Queue[idx]
	busy, liveMsg := threadActiveRun(t)
	if busy && agent.IsGoalCommand(agent.Provider(t.Provider), qm.Text) {
		return false
	}
	if a.engineThread(t) != nil && !a.usingBackgroundClient() {
		if a.engineQueueAction(t, qm.ID, "send") {
			if c != nil {
				c.Toast(a.t("toast.steeredMessage"))
			}
			a.Sync()
			return true
		}
		return false
	}
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
	if busy {
		if t.background != nil {
			a.steerBackgroundRun(t, qm)
			return true
		}
		if (qm.PermissionMode == "" || qm.PermissionMode == t.Mode) && a.trySteerActiveRun(tab, t, liveMsg, qm) {
			return true
		}
		a.cancelActiveTurnForSteer(t, liveMsg)
		if c != nil {
			c.Toast(a.t("toast.steeredMessage"))
		}
	}
	a.dispatchQueuedMessage(tab, t, qm)
	return true
}

func (a *App) moveQueuedMessage(t *Thread, from, to int) {
	if t == nil || from < 0 || from >= len(t.Queue) || to < 0 || to >= len(t.Queue) || from == to {
		return
	}
	if a.engineThread(t) != nil && !a.usingBackgroundClient() {
		a.engineMoveQueuedMessage(t, t.Queue[from].ID, to)
		return
	}
	qm := t.Queue[from]
	if from < to {
		copy(t.Queue[from:to], t.Queue[from+1:to+1])
	} else {
		copy(t.Queue[to+1:from+1], t.Queue[to:from])
	}
	t.Queue[to] = qm
	a.publishQueue(t)
}

func (a *App) promoteQueuedMessage(t *Thread, idx int) {
	if t != nil && idx > 0 && idx < len(t.Queue) {
		if a.engineThread(t) != nil && !a.usingBackgroundClient() {
			a.engineQueueAction(t, t.Queue[idx].ID, "promote")
			return
		}
	}
	a.moveQueuedMessage(t, idx, 0)
}

func (a *App) editQueuedMessage(tab *ChatTab, t *Thread, idx int) {
	if tab == nil || tab.edit != nil || t == nil || idx < 0 || idx >= len(t.Queue) {
		return
	}
	qm := t.Queue[idx]
	if a.engineThread(t) != nil && !a.usingBackgroundClient() {
		if a.engineQueueAction(t, qm.ID, "remove") {
			tab.ComposerInput = qm.Text
			tab.QuotedRefs = append([]string(nil), qm.QuotedRefs...)
			tab.Attachments = cloneAttachments(qm.Attachments)
			a.Sync()
		}
		return
	}
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
	tab.ComposerInput = qm.Text
	tab.QuotedRefs = append([]string(nil), qm.QuotedRefs...)
	tab.Attachments = cloneAttachments(qm.Attachments)
	a.Sync()
}

func (a *App) removeQueuedMessage(t *Thread, idx int) {
	if t == nil || idx < 0 || idx >= len(t.Queue) {
		return
	}
	if a.engineThread(t) != nil && !a.usingBackgroundClient() {
		a.engineQueueAction(t, t.Queue[idx].ID, "remove")
		return
	}
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
}

func (a *App) trySteerActiveRun(tab *ChatTab, t *Thread, liveMsg *Message, prompt QueuedMessage) bool {
	if t == nil || t.IsDemo || t.RunHandle == nil || !t.RunHandle.CanSteer() {
		return false
	}
	text := strings.TrimSpace(prompt.Text)
	atts := cloneAttachments(prompt.Attachments)
	if text == "" && len(atts) == 0 {
		return false
	}
	displayText := formatPromptDisplay(text, prompt.QuotedRefs)
	agentPrompt, imagePaths := buildAgentPromptWithAttachments(displayText, atts)
	expectedHandle := t.RunHandle
	monitoring := t.monitoringTasks()

	applySteered := func() {
		if a.threadByID(t.ID) != t {
			return
		}
		id := prompt.ID
		if id == "" {
			id = a.nextID("msg-u")
		}
		userMessage := &Message{
			ID:          id,
			IsUser:      true,
			Text:        displayText,
			Attachments: atts,
		}
		if t.RunHandle == expectedHandle {
			if t.runningMessage != nil {
				liveMsg = t.runningMessage
			}
			if liveMsg != nil {
				liveMsg.finishStream()
			}
			nextReply := &Message{ID: a.nextID("msg-a"), ThinkingLive: true}
			t.Messages = append(t.Messages, userMessage, nextReply)
			t.runningMessage = nextReply
			t.Status = StatusRunning
		} else if idx := slices.Index(t.Messages, liveMsg); idx >= 0 {
			// The CLI accepted the request before the turn ended. Record it next to the
			// original reply without starting a second, unowned assistant response.
			t.Messages = slices.Insert(t.Messages, idx+1, userMessage)
		}
		t.TerminalLogs = append(t.TerminalLogs, fmt.Sprintf("↯ steered active session: %q", agentPrompt))
		if tab != nil {
			tab.ForceScrollBottom = true
		}
		a.savePreferences()
		a.publishRemoteEvent("message.created", map[string]string{"thread_id": t.ID})
		if a.uiCtx != nil && prompt.asyncAnswer == nil {
			a.uiCtx.Toast(a.t("toast.steeredMessage"))
		}
		a.Sync()
	}

	// Never block the desktop UI frame on a stdio RPC round-trip; run Steer off
	// the UI thread when a live window is attached and fall back cleanly if the
	// server rejects or the turn ends before Steer arrives.
	if a.Win != nil {
		go func() {
			ok := expectedHandle.Steer(agentPrompt, imagePaths)
			a.runOnUI(func() {
				if a.threadByID(t.ID) != t {
					return
				}
				if ok {
					applySteered()
					return
				}
				// An async answer may race the end of a turn. Never interrupt
				// ongoing work just to deliver it.
				if monitoring && t.RunHandle == expectedHandle {
					if prompt.ID == "" {
						prompt.ID = a.nextID("qm")
					}
					a.enqueueMessage(t, prompt)
					return
				}
				if prompt.asyncAnswer != nil {
					a.sendOrQueuePrompt(tab, t, text, prompt.QuotedRefs, atts)
					return
				}
				if busy, curLive := threadActiveRun(t); busy {
					if t.RunHandle != expectedHandle {
						if prompt.ID == "" {
							prompt.ID = a.nextID("qm")
						}
						t.Queue = slices.Insert(t.Queue, 0, prompt)
						a.publishQueue(t)
						a.markChat()
						return
					}
					a.cancelActiveTurnForSteer(t, curLive)
				}
				if a.uiCtx != nil {
					a.uiCtx.Toast(a.t("toast.steeredMessage"))
				}
				a.dispatchQueuedMessage(tab, t, prompt)
				a.Sync()
			})
		}()
		return true
	}

	if !expectedHandle.Steer(agentPrompt, imagePaths) {
		return false
	}
	applySteered()
	return true
}

func (a *App) cancelActiveTurnForSteer(t *Thread, liveMsg *Message) {
	if t == nil {
		return
	}
	if t.runningMessage != nil {
		liveMsg = t.runningMessage
	}
	t.cancelTurn()
	if liveMsg != nil {
		liveMsg.outcome = agent.TurnCancelled
		liveMsg.finishStream()
	}
	t.Status = StatusReady
	t.TerminalLogs = append(t.TerminalLogs, "↯ interrupted by steered prompt")
}

func (a *App) dispatchPromptToThread(tab *ChatTab, t *Thread, text string, refs []string, atts []Attachment) {
	a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts})
}

func (a *App) dispatchQueuedMessage(tab *ChatTab, t *Thread, msg QueuedMessage) {
	c := a.uiCtx
	if t == nil {
		return
	}
	if a.isRemovingWorktree(t) {
		a.toast(a.t("confirm.worktreeBusy"))
		return
	}
	text := strings.TrimSpace(msg.Text)
	atts := cloneAttachments(msg.Attachments)
	if text == "" && len(atts) == 0 {
		return
	}
	if a.engineTurnEligible(t) {
		if handled, _ := a.dispatchEngineQueuedMessage(tab, t, msg); handled {
			return
		}
	}

	if msg.PermissionMode != "" {
		t.Mode = msg.PermissionMode
	}
	displayText := formatPromptDisplay(text, msg.QuotedRefs)
	agentPrompt, imagePaths, filePaths := buildAgentPromptWithFiles(displayText, atts)

	// Upgrade a standalone worktree's placeholder branch title to the user's first prompt.
	if len(t.Messages) == 0 {
		curTitle := strings.TrimSpace(t.Title)
		if curTitle == "" || strings.EqualFold(curTitle, t.Branch) || strings.EqualFold(curTitle, t.shortBranch()) {
			titleSrc := text
			if titleSrc == "" && len(atts) > 0 {
				titleSrc = atts[0].Name
			}
			t.Title = promptTitle(titleSrc)
		}
	}

	if msg.ID == "" {
		msg.ID = a.nextID("msg-u")
	}
	user := &Message{
		ID:          msg.ID,
		IsUser:      true,
		Text:        displayText,
		Attachments: atts,
	}
	if h := msg.handoff; h != nil {
		// Retries reuse the generated caption but must not repeat the switch marker.
		user.autoHandoff = h.autoNote
		if len(t.Messages) == 0 || h.sourceID == t.ID && h.messages == len(t.Messages) {
			user.HandoffFrom = h.from
			user.HandoffTo = h.target
		}
	}
	t.Messages = append(t.Messages, user)
	if tab != nil {
		tab.ForceScrollBottom = true
	} else {
		for _, p := range a.Panes {
			for _, pt := range p.Tabs {
				if pt.ThreadID == t.ID {
					pt.ForceScrollBottom = true
				}
			}
		}
	}

	if a.Runner != nil && !t.IsDemo {
		reply := &Message{
			handoff:      msg.handoff,
			ID:           a.nextID("msg-a"),
			ThinkingLive: true,
		}
		t.Messages = append(t.Messages, reply)
		a.savePreferences()
		if a.Engine != nil && !a.Engine.HasActiveRun(t.ID) {
			a.Engine.SyncThreadMessages(t.ID, convertDesktopMessagesWithQuestions(t))
			a.Engine.SyncThreadMeta(a.realThreadMetaForEngine())
		}
		a.publishRemoteEvent("message.created", map[string]string{"thread_id": t.ID})
		a.launchAgentTurnWithImages(t, reply, agentPrompt, imagePaths, filePaths)
		return
	}

	t.TerminalLogs = append(t.TerminalLogs, fmt.Sprintf("$ %s %q", t.Provider, text))
	targetFile := "main.go"
	if len(t.Files) > 0 {
		targetFile = t.Files[0].Name
		t.Files[0].Added += 3
	}
	tgID := a.nextID("tg")
	replyText := i18n.Tf(a.currentLocaleTag(), "reply.updatedFile", map[string]any{"file": targetFile})
	if c != nil {
		replyText = a.tf("reply.updatedFile", map[string]any{"file": targetFile})
	}

	t.Messages = append(t.Messages, &Message{
		ID: a.nextID("msg-a"),
		Reasoning: &ReasoningBlock{
			ID:       a.nextID("rs"),
			Duration: "2s",
			Steps: []string{
				"分析补充指令：" + text,
				"更新 " + targetFile + " 并复跑当前 worktree 测试。",
			},
		},
		Text: replyText,
		Tools: &ToolCallGroup{
			ID:    tgID,
			Label: "Used 2 tools",
			Open:  false,
			Items: []*ToolCallItem{
				{ID: tgID + "-1", Kind: "edit", Label: "Edited " + targetFile, Meta: "0.8s", Detail: "Applied follow-up changes in worktree."},
				{ID: tgID + "-2", Kind: "file", Label: "Verified tests in worktree", Meta: "1.1s", Detail: "All checks passed."},
			},
		},
	})
	t.Status = StatusReady
	t.TerminalLogs = append(t.TerminalLogs, "✓ Updated "+targetFile+" and verified tests.")
}

type existingWorktreeOption struct {
	RepoID       string
	Branch       string
	ShortBranch  string
	BaseBranch   string
	WorktreePath string
	IsDemo       bool
}

// worktreeDisplayName resolves the human-readable label for a worktree or main
// repo checkout: custom user rename > short Git/jj branch > directory basename
// (for detached linked worktrees) > repository name.
func (a *App) worktreeDisplayName(repo Repo, th *Thread) string {
	if th == nil {
		return repo.Name
	}
	key := worktreeGroupKey(th)
	if name := strings.TrimSpace(a.WorktreeNames[key]); name != "" {
		return name
	}
	if short := strings.TrimSpace(th.shortBranch()); short != "" {
		return short
	}
	if !th.isMainRepo() && th.WorktreePath != "" {
		return filepath.Base(filepath.Clean(th.WorktreePath))
	}
	return repo.Name
}

// existingWorktreeTargetLabel resolves the display label for a blank tab's
// selected existing worktree, falling back to custom rename or directory
// basename when the target checkout is on a detached HEAD (empty TargetBranch).
func (a *App) existingWorktreeTargetLabel(tab *ChatTab) string {
	if tab == nil || (tab.TargetWorktreePath == "" && tab.TargetBranch == "") {
		return ""
	}
	key := normalizeWorktreeKey(tab.TargetRepoID, tab.TargetWorktreePath, tab.TargetBranch)
	if name := strings.TrimSpace(a.WorktreeNames[key]); name != "" {
		return name
	}
	if short := strings.TrimSpace(shortBranchName(tab.TargetBranch)); short != "" {
		return short
	}
	if tab.TargetWorktreePath != "" {
		return filepath.Base(filepath.Clean(tab.TargetWorktreePath))
	}
	return ""
}

func (a *App) existingWorktreesForRepo(repoID string) []existingWorktreeOption {
	if repoID == "" {
		return nil
	}
	var repo Repo
	if r := a.repoByID(repoID); r != nil {
		repo = *r
	}
	seen := map[string]bool{}
	var out []existingWorktreeOption
	for _, th := range a.Threads {
		if th.RepoID != repoID || !th.isWorktree() || !th.hasWorkspaceDir() {
			continue
		}
		key := normalizeWorktreeKey(repoID, th.WorktreePath, th.Branch)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, existingWorktreeOption{
			RepoID:       repoID,
			Branch:       th.Branch,
			ShortBranch:  a.worktreeDisplayName(repo, th),
			BaseBranch:   th.BaseBranch,
			WorktreePath: th.WorktreePath,
			IsDemo:       th.IsDemo,
		})
	}
	return out
}

func (a *App) syncExistingWorktreeTarget(tab *ChatTab, repo Repo) {
	if tab == nil {
		return
	}
	opts := a.existingWorktreesForRepo(repo.ID)
	if len(opts) == 0 {
		tab.clearWorktreeTarget()
		return
	}
	if tab.TargetWorktreePath != "" && tab.TargetRepoID == repo.ID {
		curKey := normalizeWorktreeKey(repo.ID, tab.TargetWorktreePath, tab.TargetBranch)
		for _, o := range opts {
			if normalizeWorktreeKey(o.RepoID, o.WorktreePath, o.Branch) == curKey {
				return
			}
		}
	}
	first := opts[0]
	tab.TargetRepoID = first.RepoID
	tab.TargetBranch = first.Branch
	tab.TargetBaseBranch = first.BaseBranch
	tab.TargetWorktreePath = first.WorktreePath
	tab.TargetIsDemo = first.IsDemo
}

func (a *App) hasOnlyDemoRepos() bool {
	if len(a.Repos) == 0 {
		return false
	}
	for _, r := range a.Repos {
		if !r.IsDemo {
			return false
		}
	}
	return true
}

func (a *App) createThreadInTab(pane *ChatPane, tab *ChatTab) {
	prompt := strings.TrimSpace(tab.NewPrompt)
	atts := cloneAttachments(tab.Attachments)
	if prompt == "" && len(atts) == 0 {
		a.toast(a.t("toast.emptyPrompt"))
		return
	}
	model := a.syncBlankAgent(tab)
	if agent.IsGoalCommand(agent.Provider(model.Provider), prompt) && len(atts) > 0 {
		a.toast(a.t("goal.textOnly"))
		return
	}
	if model.Provider == "" {
		a.toast(a.agentUnavailableLabel(""))
		return
	}
	a.focusPane(pane)

	effectiveMode := tab.NewSessionMode
	if len(a.Repos) == 0 {
		effectiveMode = NewSessionQuick
	} else if tab.TargetWorktreePath != "" && effectiveMode == NewSessionWorktree {
		effectiveMode = NewSessionExistingWorktree
	}

	titleSrc := prompt
	if titleSrc == "" && len(atts) > 0 {
		titleSrc = atts[0].Name
	}
	title := promptTitle(titleSrc)
	agentPrompt, imagePaths := buildAgentPromptWithAttachments(prompt, atts)

	id := a.nextID("th")
	modelID := strings.TrimSpace(tab.NewModelID)
	if modelID == "" {
		modelID = a.defaultModelIDFor(model.Provider)
	}
	effort := strings.TrimSpace(tab.NewEffort)
	if effort == "" {
		effort = a.defaultEffortFor(model.Provider)
	}
	displayLabel := a.composerModelLabel(model.Provider, modelID, effort, false)
	mode := agent.NormalizePermissionMode(agent.Provider(model.Provider), tab.NewMode)

	// Case 0: Lightweight conversation without a repository or Git worktree.
	if effectiveMode == NewSessionQuick {
		isDemo := a.Runner == nil && a.hasOnlyDemoRepos()
		a.rememberModelSelection(model.Provider, modelID, effort, !isDemo)
		a.rememberModeSelection(model.Provider, mode, !isDemo)
		if !isDemo && a.Runner != nil && !a.usingBackgroundClient() {
			th := &Thread{
				ID:          id,
				Title:       title,
				Workspace:   WorkspaceQuick,
				Provider:    model.Provider,
				ModelID:     modelID,
				Effort:      effort,
				ServiceTier: tab.NewServiceTier,
				ModelLabel:  displayLabel,
				Mode:        mode,
				Status:      StatusRunning,
				Elapsed:     "0m 00s",
				IsDemo:      false,
			}
			a.Threads = append([]*Thread{th}, a.Threads...)
			tab.bindThread(th)
			tab.NewPrompt = ""
			tab.Attachments = nil
			tab.clearWorktreeTarget()
			tab.ForceScrollBottom = true
			a.ActiveThreadID = th.ID
			a.ActiveFileIdx = 0
			a.startEngineNewThreadTurn(tab, th, QueuedMessage{Text: prompt, Attachments: atts})
			return
		}
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: !isDemo && a.Runner != nil,
		}
		th := &Thread{
			ID:          id,
			Title:       title,
			Workspace:   WorkspaceQuick,
			Provider:    model.Provider,
			ModelID:     modelID,
			Effort:      effort,
			ServiceTier: tab.NewServiceTier,
			ModelLabel:  displayLabel,
			Mode:        mode,
			Status:      StatusRunning,
			Elapsed:     "0m 00s",
			IsDemo:      isDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		if th.IsDemo || a.Runner == nil {
			reply.Text = a.tf("reply.startedQuickChat", map[string]any{
				"model": displayLabel,
			})
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo {
			a.savePreferences()
		}
		if !th.IsDemo && a.Runner != nil {
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
		}
		return
	}

	if len(a.Repos) == 0 {
		a.toast(a.t("sidebar.addRepoTitle"))
		return
	}
	repo := a.Repos[tab.NewRepoIdx%len(a.Repos)]
	if repo.NonGit {
		// Non-Git and multi-repo parent folders always launch directly in the folder.
		effectiveMode = NewSessionMainRepo
	}
	bases := a.repoBranches(repo)
	base := ""
	if len(bases) > 0 {
		base = bases[tab.NewBranchIdx%len(bases)]
	}
	slug := a.branchSlugForPrompt(titleSrc)
	branch := "task/" + slug
	if !repo.NonGit {
		a.rememberRepoBranch(repo, base)
	}
	a.rememberModelSelection(model.Provider, modelID, effort, !repo.IsDemo)
	a.rememberModeSelection(model.Provider, mode, !repo.IsDemo)

	// Case 1: Main repository checkout or local folder directory (no new `git worktree add`).
	if effectiveMode == NewSessionMainRepo {
		mainBranch := ""
		mainBase := ""
		if !repo.NonGit {
			mainBranch = repo.mainDirBranch()
			mainBase = repo.BaseBranch
			if mainBase == "" {
				mainBase = base
			}
		}
		if !repo.IsDemo && a.Runner != nil && !a.usingBackgroundClient() {
			th := &Thread{
				ID:           id,
				RepoID:       repo.ID,
				Title:        title,
				Branch:       mainBranch,
				BaseBranch:   mainBase,
				WorktreePath: repo.Path,
				Workspace:    WorkspaceMainRepo,
				Provider:     model.Provider,
				ModelID:      modelID,
				Effort:       effort,
				ServiceTier:  tab.NewServiceTier,
				ModelLabel:   displayLabel,
				Mode:         mode,
				Status:       StatusRunning,
				Elapsed:      "0m 00s",
				IsDemo:       false,
			}
			a.Threads = append([]*Thread{th}, a.Threads...)
			tab.bindThread(th)
			tab.NewPrompt = ""
			tab.Attachments = nil
			tab.clearWorktreeTarget()
			tab.ForceScrollBottom = true
			a.ActiveThreadID = th.ID
			a.ActiveFileIdx = 0
			a.startEngineNewThreadTurn(tab, th, QueuedMessage{Text: prompt, Attachments: atts})
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
			return
		}
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: !repo.IsDemo && a.Runner != nil,
		}
		th := &Thread{
			ID:           id,
			RepoID:       repo.ID,
			Title:        title,
			Branch:       mainBranch,
			BaseBranch:   mainBase,
			WorktreePath: repo.Path,
			Workspace:    WorkspaceMainRepo,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			IsDemo:       repo.IsDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		if th.IsDemo || a.Runner == nil {
			if repo.NonGit || mainBranch == "" {
				reply.Text = a.tf("reply.openedInFolder", map[string]any{
					"folder": repo.Name,
					"model":  displayLabel,
				})
			} else {
				reply.Text = a.tf("reply.openedInMainRepo", map[string]any{
					"repo":   repo.Name,
					"branch": mainBranch,
					"model":  displayLabel,
				})
			}
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo {
			a.savePreferences()
		}
		if !th.IsDemo && a.Runner != nil {
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		}
		return
	}

	// Case 2: Existing linked worktree (chosen from canvas or sidebar "+" button).
	if effectiveMode == NewSessionExistingWorktree {
		if tab.TargetWorktreePath == "" {
			a.syncExistingWorktreeTarget(tab, repo)
		}
		if tab.TargetWorktreePath == "" {
			a.toast(a.t("toast.noExistingWorktree"))
			return
		}
		targetRepoID := tab.TargetRepoID
		if targetRepoID == "" {
			targetRepoID = repo.ID
		}
		// Preserve an empty branch when attaching to a detached-HEAD worktree so
		// we do not invent a fake branch name that diverges from the checkout.
		targetBranch := tab.TargetBranch
		targetBase := tab.TargetBaseBranch
		if targetBase == "" {
			targetBase = base
		}
		if !tab.TargetIsDemo && a.Runner != nil && !a.usingBackgroundClient() {
			th := &Thread{
				ID:           id,
				RepoID:       targetRepoID,
				Title:        title,
				Branch:       targetBranch,
				BaseBranch:   targetBase,
				WorktreePath: tab.TargetWorktreePath,
				Workspace:    WorkspaceWorktree,
				Provider:     model.Provider,
				ModelID:      modelID,
				Effort:       effort,
				ServiceTier:  tab.NewServiceTier,
				ModelLabel:   displayLabel,
				Mode:         mode,
				Status:       StatusRunning,
				Elapsed:      "0m 00s",
				IsDemo:       false,
			}
			a.Threads = append([]*Thread{th}, a.Threads...)
			tab.bindThread(th)
			tab.NewPrompt = ""
			tab.Attachments = nil
			tab.clearWorktreeTarget()
			tab.ForceScrollBottom = true
			a.ActiveThreadID = th.ID
			a.ActiveFileIdx = 0
			a.startEngineNewThreadTurn(tab, th, QueuedMessage{Text: prompt, Attachments: atts})
			a.refreshThreadDiffsAsync(th, nil, false)
			return
		}
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: !tab.TargetIsDemo && a.Runner != nil,
		}
		th := &Thread{
			ID:           id,
			RepoID:       targetRepoID,
			Title:        title,
			Branch:       targetBranch,
			BaseBranch:   targetBase,
			WorktreePath: tab.TargetWorktreePath,
			Workspace:    WorkspaceWorktree,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			IsDemo:       tab.TargetIsDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		if th.IsDemo || a.Runner == nil {
			reply.Text = a.tf("reply.openedInWorktree", map[string]any{
				"branch": targetBranch,
				"model":  displayLabel,
			})
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo && a.Runner != nil {
			a.savePreferences()
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
			a.refreshThreadDiffsAsync(th, nil, false)
		}
		return
	}

	a.rememberRepoBranch(repo, base)

	// Case 3: New isolated Git worktree.
	if !repo.IsDemo && a.Runner != nil {
		wt := a.computeWorktreePath(repo, slug)
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: true,
		}
		th := &Thread{
			ID:           id,
			RepoID:       repo.ID,
			Title:        title,
			Branch:       branch,
			BaseBranch:   base,
			WorktreePath: wt,
			Workspace:    WorkspaceWorktree,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			IsDemo:       false,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if a.engineTurnEligible(th) {
			a.startRealWorktreeAndEngineTurn(repo, th, reply, QueuedMessage{Text: prompt, Attachments: atts})
		} else {
			a.startRealWorktreeAndAgentWithImages(repo, th, reply, agentPrompt, imagePaths)
		}
		return
	}

	wt := repo.Path + "/.worktrees/" + slug
	draft := fmt.Sprintf("package %s\n\nimport \"context\"\n\n// Draft scaffold generated by %s.\nfunc Execute(ctx context.Context) error {\n\treturn nil\n}\n", sanitizePkg(slug), model.CLI)
	th := &Thread{
		ID:           id,
		RepoID:       repo.ID,
		Title:        title,
		Branch:       branch,
		BaseBranch:   base,
		WorktreePath: wt,
		Workspace:    WorkspaceWorktree,
		Provider:     model.Provider,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  tab.NewServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusRunning,
		Elapsed:      "0m 02s",
		IsDemo:       true,
		Files: []*DiffFile{
			newDiffFile("handler.go", "internal/"+slug+"/handler.go", "A", "", draft),
		},
		Messages: []*Message{
			{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
			{
				ID:           a.nextID("msg-a"),
				ThinkingLive: true,
				Text: a.tf("reply.startedWorktree", map[string]any{
					"repo":   repo.Name,
					"branch": branch,
					"model":  model.Label,
				}),
				Tools: &ToolCallGroup{
					ID:    a.nextID("tg"),
					Label: "Using 1 tool",
					Open:  true,
					Items: []*ToolCallItem{
						{
							ID:      a.nextID("tc"),
							Kind:    "search",
							Label:   "Scanning " + repo.Name + " worktree",
							Meta:    "running",
							Running: true,
							Detail:  fmt.Sprintf("git worktree add -b %s %s origin/%s", branch, wt, base),
						},
					},
				},
			},
		},
		TerminalLogs: []string{
			fmt.Sprintf("[worktree] git worktree add -b %s %s origin/%s", branch, wt, base),
			fmt.Sprintf("$ %s %q", model.CLI, prompt),
		},
	}

	a.Threads = append([]*Thread{th}, a.Threads...)
	tab.bindThread(th)
	tab.NewPrompt = ""
	tab.Attachments = nil
	tab.ForceScrollBottom = true
	a.ActiveThreadID = th.ID
	a.ActiveFileIdx = 0
}

func (a *App) simulateBackgroundHook() {
	c := a.uiCtx
	var target *Thread
	for _, t := range a.Threads {
		if t.ID != a.ActiveThreadID {
			target = t
			break
		}
	}
	if target == nil {
		target = a.activeThread()
	}
	if target == nil {
		return
	}
	headline := "Run git push -u origin " + target.Branch
	target.Status = StatusWaiting
	target.touchActivity()
	target.Messages = append(target.Messages, &Message{
		ID:   a.nextID("msg-hook"),
		Text: a.t("reply.hookPushPrompt"),
		Approvals: []*ApprovalCard{{
			ID:       a.nextID("ap"),
			Risk:     "high",
			Headline: headline,
			Note:     a.t("reply.hookPushNote"),
			Params: []ApprovalParam{
				{Key: "Worktree", Value: target.WorktreePath},
				{Key: "Branch", Value: target.Branch},
			},
			State: ApprovalPending,
		}},
	})
	tid := target.ID
	c.ToastAction(
		a.tf("toast.hookWaiting", map[string]any{"title": target.Title}),
		a.t("toast.hookAction"),
		func() { a.selectThread(tid) },
	)
}

// ConfirmDeleteState guards destructive Git worktree removal with a modal.
type ConfirmDeleteState struct {
	Open         bool
	ThreadID     string
	Branch       string
	WorktreePath string
	Checking     bool
	Removing     bool
	Inspection   git.WorktreeRemoval
	Err          error
	request      string
}

func (a *App) requestDeleteWorktree(t *Thread) {
	// Never offer destructive worktree removal on a main repo checkout or quick chat.
	if t == nil || !t.isWorktree() {
		return
	}
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	a.ConfirmDelete = ConfirmDeleteState{
		Open:         true,
		ThreadID:     t.ID,
		Branch:       t.Branch,
		WorktreePath: t.WorktreePath,
	}
	a.inspectWorktreeRemoval(t)
}

func (a *App) openCommitModal(t *Thread) {
	if t == nil {
		return
	}
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	msg := strings.TrimSpace(t.Title)
	if msg == "" {
		msg = "chore: update " + t.shortBranch()
	}
	a.CommitModal = CommitModalState{
		Open:      true,
		ThreadID:  t.ID,
		Branch:    t.Branch,
		FileCount: len(t.Files),
		Message:   msg,
		Push:      true,
	}
}

func repoBranchMemoryKey(r Repo) string {
	if p := strings.TrimSpace(r.Path); p != "" {
		return p
	}
	return r.ID
}

func (a *App) rememberRepoBranch(r Repo, branch string) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return
	}
	key := repoBranchMemoryKey(r)
	if key == "" {
		return
	}
	if a.LastBaseBranches == nil {
		a.LastBaseBranches = map[string]string{}
	}
	if a.LastBaseBranches[key] == branch {
		return
	}
	a.LastBaseBranches[key] = branch
	if !r.IsDemo {
		a.savePreferences()
	}
}

func (a *App) preferredBaseBranch(r Repo) string {
	branches := a.repoBranches(r)
	if key := repoBranchMemoryKey(r); key != "" && a.LastBaseBranches != nil {
		if saved := strings.TrimSpace(a.LastBaseBranches[key]); saved != "" {
			if len(branches) == 0 || slices.Contains(branches, saved) {
				return saved
			}
		}
	}
	if base := strings.TrimSpace(r.BaseBranch); base != "" {
		if len(branches) == 0 || slices.Contains(branches, base) {
			return base
		}
	}
	if len(branches) > 0 {
		return branches[0]
	}
	return "main"
}

func (a *App) preferredBranchIndex(r Repo) int {
	branches := a.repoBranches(r)
	want := a.preferredBaseBranch(r)
	for i, b := range branches {
		if b == want {
			return i
		}
	}
	return 0
}

func (a *App) rememberModelSelection(prov Provider, modelID, effort string, persist bool) {
	if prov == "" {
		return
	}
	modelID = strings.TrimSpace(modelID)
	effort = strings.TrimSpace(effort)
	if a.DefaultModels == nil {
		a.DefaultModels = map[Provider]string{}
	}
	if a.DefaultEfforts == nil {
		a.DefaultEfforts = map[Provider]string{}
	}
	changed := a.LastProvider != prov || a.DefaultModels[prov] != modelID || a.DefaultEfforts[prov] != effort
	a.LastProvider = prov
	a.DefaultModels[prov] = modelID
	a.DefaultEfforts[prov] = effort
	if persist && changed {
		a.savePreferences()
	}
}

func (a *App) rememberModeSelection(prov Provider, mode agent.PermissionMode, persist bool) {
	if prov == "" {
		return
	}
	norm := agent.NormalizePermissionMode(agent.Provider(prov), mode)
	if a.DefaultModes == nil {
		a.DefaultModes = map[Provider]agent.PermissionMode{}
	}
	changed := a.DefaultModes[prov] != norm
	a.DefaultModes[prov] = norm
	if persist && changed {
		a.savePreferences()
	}
}

func (a *App) openNewWorktreeModal(repo Repo) {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false

	base := ""
	targetMode := 0
	if repo.NonGit {
		targetMode = 1
	} else {
		base = a.preferredBaseBranch(repo)
	}
	prov := a.preferredAgent(a.selectableAgents()).Provider
	a.NewWorktree = NewWorktreeModalState{
		Open:           true,
		RepoID:         repo.ID,
		RepoName:       repo.Name,
		TargetMode:     targetMode,
		BranchName:     "",
		BaseBranch:     base,
		BranchDropOpen: false,
		BranchSearch:   "",
		AgentDropOpen:  false,
		Provider:       prov,
		ModelID:        a.defaultModelIDFor(prov),
		Effort:         a.defaultEffortFor(prov),
		ModelSearch:    "",
	}
}

func (a *App) submitNewWorktreeModal(repo Repo, openInTUI bool) {
	prov := a.NewWorktree.Provider
	if openInTUI && !a.canSelectAgent(prov) {
		a.toast(a.agentUnavailableLabel(""))
		return
	}
	rawBranch := strings.TrimSpace(a.NewWorktree.BranchName)
	baseBranch := strings.TrimSpace(a.NewWorktree.BaseBranch)
	if baseBranch == "" && !repo.NonGit {
		branches := a.repoBranches(repo)
		if len(branches) > 0 {
			baseBranch = branches[0]
		}
	}
	modelID := strings.TrimSpace(a.NewWorktree.ModelID)
	effort := strings.TrimSpace(a.NewWorktree.Effort)
	if prov == "" {
		// Opening the worktree in chat creates only the Git worktree. It can
		// keep a configured agent for when its CLI becomes available.
		prov = a.preferredAgent(a.enabledModels()).Provider
		modelID = a.defaultModelIDFor(prov)
		effort = a.defaultEffortFor(prov)
	}
	targetMode := a.NewWorktree.TargetMode
	if repo.NonGit {
		targetMode = 1
	}
	a.NewWorktree.Open = false
	a.NewWorktree.BranchDropOpen = false
	a.NewWorktree.AgentDropOpen = false

	displayLabel := a.composerModelLabel(prov, modelID, effort, false)
	mode := a.defaultModeFor(prov)
	if a.RepoCollapsed != nil {
		a.RepoCollapsed[repo.ID] = false
	}
	if a.NewWorktree.Provider != "" {
		a.rememberModelSelection(prov, modelID, effort, !repo.IsDemo)
	}

	// Direct Main Directory / Local Folder session: attach to repo.Path without creating a worktree.
	if targetMode == 1 {
		mainBranch := ""
		mainBase := ""
		title := repo.Name
		if !repo.NonGit {
			mainBranch = repo.mainDirBranch()
			mainBase = repo.BaseBranch
			if mainBase == "" {
				mainBase = baseBranch
			}
			if mainBranch != "" {
				title = mainBranch
			}
		}
		th := &Thread{
			ID:           a.nextID("th"),
			RepoID:       repo.ID,
			Title:        title,
			Branch:       mainBranch,
			BaseBranch:   mainBase,
			WorktreePath: repo.Path,
			Workspace:    WorkspaceMainRepo,
			Provider:     prov,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  a.NewWorktree.ServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusReady,
			IsDemo:       repo.IsDemo,
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		pane := a.focusedPane()
		a.openThreadInPane(pane, th.ID)
		if openInTUI {
			if tab := pane.currentTab(); tab != nil {
				tab.ViewMode = 1
			}
			a.ensureAgentTUI(th, false)
		}
		if !repo.IsDemo {
			a.savePreferences()
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		}
		return
	}

	var slug, branch string
	if rawBranch == "" {
		slug = a.nextCodenameSlug()
		branch = "feat/" + slug
	} else if strings.Contains(rawBranch, "/") {
		branch = rawBranch
		slug = slugifyBranch(rawBranch)
	} else {
		slug = slugifyBranch(rawBranch)
		branch = "feat/" + slug
	}

	a.rememberRepoBranch(repo, baseBranch)

	wt := repo.Path + "/.worktrees/" + slug
	if !repo.IsDemo {
		wt = a.computeWorktreePath(repo, slug)
	}
	th := &Thread{
		ID:           a.nextID("th"),
		RepoID:       repo.ID,
		Title:        slug,
		Branch:       branch,
		BaseBranch:   baseBranch,
		WorktreePath: wt,
		Workspace:    WorkspaceWorktree,
		Provider:     prov,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  a.NewWorktree.ServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusReady,
		IsDemo:       repo.IsDemo,
	}
	a.Threads = append([]*Thread{th}, a.Threads...)
	pane := a.focusedPane()
	a.openThreadInPane(pane, th.ID)
	if openInTUI {
		if tab := pane.currentTab(); tab != nil {
			tab.ViewMode = 1
		}
	}
	if !repo.IsDemo {
		// Defer launching the interactive TUI until git worktree add has finished
		// creating the directory on disk so the CLI never starts in the wrong CWD.
		th.WorktreeCreating = true
		a.createStandaloneWorktreeAsync(repo, th, openInTUI)
	} else if openInTUI {
		a.ensureAgentTUI(th, false)
	}
}

// deleteSessionOnly removes a single agent conversation inside a multi-session
// worktree without deleting the underlying Git worktree or branch on disk.
func (a *App) togglePinThread(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	t.Pinned = !t.Pinned
	if !t.IsDemo {
		a.savePreferences()
	}
	a.markSidebar()
}

func (a *App) cleanupThreadState(threadID, worktreePath string) {
	if a.PreviewThreadID == threadID {
		a.clearPreviewFile()
	}
	prefix := threadID + ":"
	for k := range a.mdPreviewOverride {
		if strings.HasPrefix(k, prefix) {
			delete(a.mdPreviewOverride, k)
		}
	}
	a.remote.lastDeltaMu.Lock()
	delete(a.remote.lastDeltaAt, threadID)
	a.remote.lastDeltaMu.Unlock()
	if worktreePath != "" {
		for k := range a.modelCatalogs {
			if k.workDir == worktreePath {
				delete(a.modelCatalogs, k)
			}
		}
	}
}

func (a *App) cleanupRepoState(repoID string) {
	delete(a.RepoCollapsed, repoID)
	delete(a.LastBaseBranches, repoID)
	delete(a.overlaps.byRepo, repoID)
}

func (a *App) deleteSessionOnly(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	if a.stopBackgroundBefore(func() { a.deleteSessionOnly(id) }, t) {
		return
	}
	a.closeBackgroundThread(t)
	t.cancelTurn()
	if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
		// Terminate any pooled persistent ACP worker for this session off the UI thread.
		go closer.CloseThread(t.ID)
	}
	if t.Term != nil {
		t.Term.Close()
		t.Term = nil
	}
	t.closeAgentTUI()
	title := t.displayTitle()
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool { return x.ID == id })
	a.cleanupThreadState(id, t.WorktreePath)
	a.removeThreadFromTabs(id)
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !t.IsDemo {
		a.threadsPrune = true
		a.savePreferences()
		a.publishRemoteEvent("workspace.updated", map[string]string{"thread_id": id})
	}
	_ = title
}

func (a *App) forgetWorktree(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	// Main-repo and quick-chat sessions do not own an isolated worktree; delete
	// only the single conversation without touching sibling sessions or disk files.
	if !t.isWorktree() {
		a.deleteSessionOnly(id)
		return
	}
	targetKey := threadWorktreeKey(t)
	isDemo := t.IsDemo

	siblings := slices.Collect(func(yield func(*Thread) bool) {
		for _, thread := range a.Threads {
			if thread.isWorktree() && threadWorktreeKey(thread) == targetKey && !yield(thread) {
				return
			}
		}
	})
	if a.stopBackgroundBefore(func() { a.forgetWorktree(id) }, siblings...) {
		return
	}
	// Deleting a worktree removes all sibling sessions sharing that worktree.
	var removedIDs []string
	for _, th := range a.Threads {
		if !th.isWorktree() || threadWorktreeKey(th) != targetKey {
			continue
		}
		a.closeBackgroundThread(th)
		th.cancelTurn()
		if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
			go closer.CloseThread(th.ID)
		}
		if th.Term != nil {
			th.Term.Close()
			th.Term = nil
		}
		th.closeAgentTUI()
		a.cleanupThreadState(th.ID, th.WorktreePath)
		removedIDs = append(removedIDs, th.ID)
	}
	delete(a.WorktreeCardCollapsed, targetKey)
	delete(a.WorktreeNames, targetKey)
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool {
		return x.isWorktree() && threadWorktreeKey(x) == targetKey
	})
	for _, rid := range removedIDs {
		a.removeThreadFromTabs(rid)
	}
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !isDemo {
		a.threadsPrune = true
		a.savePreferences()
		a.publishRemoteEvent("workspace.updated", map[string]string{"thread_id": id})
	}
}

// removeRepo unregisters a repository from Cove's sidebar and closes its open
// session tabs without deleting any files or Git worktrees on disk.
func (a *App) removeRepo(repoID string) {
	repo := a.repoByID(repoID)
	if repo == nil {
		return
	}
	repoName := repo.Name
	isDemo := repo.IsDemo
	var threads []*Thread
	for _, thread := range a.Threads {
		if thread.RepoID == repoID {
			threads = append(threads, thread)
		}
	}
	if a.stopBackgroundBefore(func() { a.removeRepo(repoID) }, threads...) {
		return
	}

	var removedIDs []string
	for _, th := range a.Threads {
		if th.RepoID != repoID {
			continue
		}
		a.closeBackgroundThread(th)
		th.cancelTurn()
		if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
			go closer.CloseThread(th.ID)
		}
		if th.Term != nil {
			th.Term.Close()
			th.Term = nil
		}
		th.closeAgentTUI()
		a.cleanupThreadState(th.ID, th.WorktreePath)
		removedIDs = append(removedIDs, th.ID)
	}
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool { return x.RepoID == repoID })
	for _, tid := range removedIDs {
		a.removeThreadFromTabs(tid)
	}
	a.Repos = removeRepoByID(a.Repos, repoID)
	a.cleanupRepoState(repoID)
	if a.Engine != nil {
		a.syncEngineReposAndPrefs(a.Engine)
	}
	if !isDemo {
		a.threadsPrune = true
	}
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !isDemo {
		a.savePreferences()
	}
	_ = repoName
}

var coveCodenames = []string{
	"swift-harbor", "calm-reef", "coral-bay", "silver-tide",
	"cobalt-cove", "amber-wave", "clear-inlet", "pine-fjord",
	"bright-pier", "mist-shoal", "cedar-brook", "north-wind",
}

func (a *App) nextCodenameSlug() string {
	used := map[string]bool{}
	for _, th := range a.Threads {
		used[th.shortBranch()] = true
		used[th.Branch] = true
	}
	for i := 0; i < len(coveCodenames); i++ {
		cand := coveCodenames[(a.seq+i)%len(coveCodenames)]
		if !used[cand] && !used["feat/"+cand] {
			return cand
		}
	}
	return fmt.Sprintf("cove-%d", a.seq+1)
}

func (a *App) branchSlugForPrompt(prompt string) string {
	if s := slugifyBranchRaw(prompt); s != "" {
		return s
	}
	return a.nextCodenameSlug()
}

func slugifyBranch(s string) string {
	if out := slugifyBranchRaw(s); out != "" {
		return out
	}
	return coveCodenames[0]
}

func slugifyBranchRaw(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 22 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func sanitizePkg(slug string) string {
	var b strings.Builder
	for _, r := range slug {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "task"
	}
	return b.String()
}

func promptTitle(text string) string {
	return truncateRunes(strings.Join(strings.Fields(text), " "), 44)
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}

// tooltipText keeps hover tooltips compact and legible when backing fields
// span multiple paragraphs.
func tooltipText(s string) string {
	return truncateTooltip(s, 200, 6)
}

func truncateTooltip(text string, maxRunes, maxLines int) string {
	text = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if text == "" {
		return ""
	}
	truncated := false
	if maxLines > 0 {
		lines := strings.Split(text, "\n")
		if len(lines) > maxLines {
			text = strings.TrimRight(strings.Join(lines[:maxLines], "\n"), " \t\n")
			truncated = true
		}
	}
	if maxRunes > 0 {
		if r := []rune(text); len(r) > maxRunes {
			text = strings.TrimRight(string(r[:maxRunes]), " \t\n")
			truncated = true
		}
	}
	if truncated {
		return strings.TrimSuffix(text, "…") + "…"
	}
	return text
}
