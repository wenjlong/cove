package coveui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"cove/internal/bots"
	"cove/internal/core"

	"github.com/egoist/mygo/ui"
)

type botViewKind int

const (
	botViewChat botViewKind = iota
	botViewWorker
	botViewGroup
)

const (
	botInspHome = iota
	botInspConnectors
	botInspMemory
	botInspSecurity
	botInspDiff
)

const (
	botMemSoul = iota
	botMemMemory
	botMemHeartbeat
	botMemAgents
	botMemJSON
)

type botQuestions struct {
	cards  []*QuestionCardState
	queued []string
	send   func(string) bool
}

type botsUIState struct {
	goals botGoalEditor
	mgr   *bots.Manager
	runs  *bots.TurnRegistry
	// Live replies belong to the originating message and must never enter persisted bot history.
	questions map[string]*botQuestions

	// Navigation & selection state inside Bots view.
	viewKind    botViewKind
	activeBotID string
	activeChat  string
	activeWkID  string
	activeGrpID string

	// Sidebar & Inspector controls.
	collapsed             *ui.Signal[bool]
	searchQuery           *ui.Signal[string]
	filterSeg             *ui.Signal[int] // 0 All, 1 Needs you, 2 Running
	newMenuOpen           bool
	newMenuAnchor         ui.Rect
	ctxMenuKind           string // "bot" or "group"
	ctxMenuID             string
	ctxMenuAnchor         ui.Rect
	permPickerOpen        bool
	permPickerForSettings bool
	permPickerBotID       string
	permPickerAnchor      ui.Rect
	editorOpen            *ui.Signal[bool]
	editor                botEditor
	inspectorOpen         bool
	inspectorTab          *ui.Signal[int]
	memoryFileTab         *ui.Signal[int]
	showClosed            bool

	// Retained draft signals so inputs never lose focus across rebuilds.
	composerDraft     *ui.Signal[string]
	mentionSel        *ui.Signal[int]
	mentionDismissed  bool
	mentionForceOpen  bool
	mentionLastInput  string
	customDecision    *ui.Signal[string]
	soulDraft         *ui.Signal[string]
	soulDraftBot      string
	heartbeatDraft    *ui.Signal[string]
	heartbeatDraftBot string
	memory            botMemoryState
	newAbilityDraft   *ui.Signal[string]
	newUserDraft      *ui.Signal[string]

	// Live Git Diff view state for Bot Inspector Diff tab.
	diffWorkerID   string
	diffFiles      []*DiffFile
	diffSelected   int
	diffLayout     *ui.Signal[int] // 0 Unified, 1 Split
	diffLoading    bool
	diffRequestSeq int

	// Per-transcript persistent ScrollState and snap-to-bottom flags so streaming
	// chunks never reset scroll position back to the top.
	scrollStates   map[string]*ui.ScrollState
	forceScroll    map[string]bool
	transcriptHold func()

	// P0/P1 UI state: collapsible worklog, per-chat unread dots, composer attachments.
	expandedWorklog     map[string]bool
	unreadChats         map[string]int
	unreadSeeded        bool
	lastChatMsgIDs      map[string]string
	lastChatMsgCounts   map[string]int
	composerAttachments []Attachment
	tidyBusy            bool
	distillDismissed    map[string]time.Time

	// Create Group modal state.
	createGroupOpen    *ui.Signal[bool]
	createGroupName    *ui.Signal[string]
	createGroupMembers map[string]bool
	createGroupMode    int // 0 @mention, 1 coordinator

	// Modals.
	createOpen                *ui.Signal[bool]
	createTplID               string
	createAvatar              string
	createAvatarPick          bool
	createAvatarAnchor        ui.Rect
	createName                *ui.Signal[string]
	createPurpose             *ui.Signal[string]
	createRemoteRepos         []Repo
	createRemoteAgents        []core.AgentInfo
	createRemoteAgentsLoaded  bool
	createRemoteAgentsLoading bool
	createRemoteAgentsErr     string
	createRepoToastOnErr      bool
	createRepoRev             uint64
	createHostPick            bool
	createHostAnchor          ui.Rect
	createHostURL             string
	createProv                Provider
	createModel               string
	createEffort              string
	createServiceTier         string
	createPermIdx             int
	createLinkedRepos         map[string]bool
	createRepoPick            bool
	createRepoAnchor          ui.Rect
	createRepoQuery           *ui.Signal[string]

	templatesOpen   *ui.Signal[bool]
	tplSearch       *ui.Signal[string]
	tplCategory     string // "" = all, or "coding"|"release"|"support"|"planning"|"ops"|"personal"
	tplSelectedID   string
	tplListScroll   *ui.ScrollState
	tplDetailScroll *ui.ScrollState

	connectorOpen         *ui.Signal[bool]
	connectorSearch       *ui.Signal[string]
	connectorCategory     string
	connectorConfiguring  bots.ConnectorKind
	connectorEditingID    string          // Non-empty when editing a specific multi-instance Custom MCP connector
	connectorMode         *ui.Signal[int] // 0 = MCP / Token, 1 = Local CLI
	connectorCLIBins      map[string]bool
	connectorMCPPresets   map[string]bool
	connectorPresetTokens map[string]*ui.Signal[string]
	connectorCLIProbeKind bots.ConnectorKind
	connectorCLIProbeBusy bool
	connectorCLIStatuses  []bots.ConnectorCLIStatus
	connectorCLIProbeSeq  int
	connectorURL          *ui.Signal[string]
	connectorCustomName   *ui.Signal[string]
	connectorMCPTransport *ui.Signal[int] // 0 = HTTP URL, 1 = Local command (stdio)
	connectorMCPCmd       *ui.Signal[string]
	connectorMCPArgs      *ui.Signal[string]
	connectorToken        *ui.Signal[string]
	connectorAppID        *ui.Signal[string]
	connectorSelected     bots.ConnectorKind
	connectorShowAdvanced bool
	connectorOAuthBusy    bool
	connectorCLIBusy      bool
	connectorOAuthCancel  context.CancelFunc

	// Inline offer_connect card auth state (when clicking "Connect <App>" directly in chat).
	offerBusyMsgID  string
	offerAuthCancel context.CancelFunc

	importOpen *ui.Signal[bool]
	importDir  *ui.Signal[string]

	moveWtOpen     *ui.Signal[bool]
	moveWtBotID    string
	moveWtWorkerID string

	simOpen    *ui.Signal[bool]
	simChanIdx int // 0 Feishu, 1 Telegram, 2 Webhook, 3 Slack
	simSendIdx int // 0 Owner, 1 Stranger (blocked)
	simChanSig *ui.Signal[int]
	simSendSig *ui.Signal[int]
	simText    *ui.Signal[string]

	deleteOpen *ui.Signal[bool]
	deleteKind string // "bot" or "group"
	deleteID   string
	deleteName string
	deleteSlug string

	autoOpen         *ui.Signal[bool]
	autoEditID       string // empty = create, non-empty = edit
	autoMode         string // "daily"|"weekdays"|"hourly"|"weekly"|"once"|"cron"|"event"
	autoDay          int    // 0=Sun..6=Sat for weekly
	autoEventSource  string // "github.review_requested"|"github.ci_failed"|"linear.assigned"
	autoEventFilter  *ui.Signal[string]
	autoTitle        *ui.Signal[string]
	autoTime         *ui.Signal[string]
	autoCron         *ui.Signal[string]
	autoOnceBy       *ui.Signal[string]
	autoPrecheck     *ui.Signal[string]
	autoSilentWhenOK *ui.Signal[bool]
	autoPrompt       *ui.Signal[string]

	// Avatar Studio state (shared by Create Bot inline customizer and Edit Bot Avatar modal).
	avatarOpen      *ui.Signal[bool]
	avatarEditBotID string
	avatarTab       *ui.Signal[int] // 0 Mascots, 1 Emoji/Text, 2 Image
	avatarBgHex     string
	avatarBadgeText *ui.Signal[string]
	avatarDraft     string
}

var botPermissionModes = []string{
	"Ask for approval",
	"Accept edits",
	"Approve for me",
	"Full access",
}

func (a *App) ensureBotsCollapsed() *ui.Signal[bool] {
	return a.activeBotsState().collapsed
}

func (a *App) ensureBotsState() *botsUIState {
	if a.bots == nil {
		a.bots = &botsUIState{
			runs:                  bots.NewTurnRegistry(),
			questions:             make(map[string]*botQuestions),
			editorOpen:            ui.NewSignal(false),
			inspectorOpen:         true,
			collapsed:             ui.NewSignal(false),
			searchQuery:           ui.NewSignal(""),
			filterSeg:             ui.NewSignal(0),
			inspectorTab:          ui.NewSignal(botInspHome),
			memoryFileTab:         ui.NewSignal(botMemSoul),
			composerDraft:         ui.NewSignal(""),
			mentionSel:            ui.NewSignal(0),
			customDecision:        ui.NewSignal(""),
			soulDraft:             ui.NewSignal(""),
			heartbeatDraft:        ui.NewSignal(""),
			newAbilityDraft:       ui.NewSignal(""),
			newUserDraft:          ui.NewSignal(""),
			diffLayout:            ui.NewSignal(0),
			createGroupOpen:       ui.NewSignal(false),
			createGroupName:       ui.NewSignal(""),
			createGroupMembers:    map[string]bool{},
			createOpen:            ui.NewSignal(false),
			createTplID:           "",
			createAvatar:          "penguin",
			createName:            ui.NewSignal(""),
			createPurpose:         ui.NewSignal(""),
			createLinkedRepos:     map[string]bool{},
			createRepoQuery:       ui.NewSignal(""),
			templatesOpen:         ui.NewSignal(false),
			tplSearch:             ui.NewSignal(""),
			tplCategory:           "",
			tplSelectedID:         "personal-assistant",
			tplListScroll:         ui.NewScrollState(),
			tplDetailScroll:       ui.NewScrollState(),
			connectorOpen:         ui.NewSignal(false),
			connectorSearch:       ui.NewSignal(""),
			connectorCategory:     "",
			connectorMode:         ui.NewSignal(0),
			connectorCLIBins:      map[string]bool{},
			connectorMCPPresets:   map[string]bool{},
			connectorPresetTokens: map[string]*ui.Signal[string]{},
			connectorURL:          ui.NewSignal(""),
			connectorCustomName:   ui.NewSignal(""),
			connectorMCPTransport: ui.NewSignal(0),
			connectorMCPCmd:       ui.NewSignal(""),
			connectorMCPArgs:      ui.NewSignal(""),
			connectorToken:        ui.NewSignal(""),
			connectorAppID:        ui.NewSignal(""),
			connectorSelected:     bots.ConnectorGitHub,
			importOpen:            ui.NewSignal(false),
			importDir:             ui.NewSignal(bots.DefaultOrcaBotsDir()),
			moveWtOpen:            ui.NewSignal(false),
			simOpen:               ui.NewSignal(false),
			simChanSig:            ui.NewSignal(0),
			simSendSig:            ui.NewSignal(0),
			simText:               ui.NewSignal("@scout Webhook empty body returns 500; reproduce in an isolated worktree and add a unit test."),
			deleteOpen:            ui.NewSignal(false),
			autoOpen:              ui.NewSignal(false),
			autoMode:              "weekdays",
			autoDay:               1,
			autoEventSource:       bots.EventGitHubReviewRequested,
			autoEventFilter:       ui.NewSignal(""),
			autoTitle:             ui.NewSignal(""),
			autoTime:              ui.NewSignal("09:00"),
			autoCron:              ui.NewSignal("0 9 * * 1-5"),
			autoOnceBy:            ui.NewSignal("+30m"),
			autoPrecheck:          ui.NewSignal(""),
			autoSilentWhenOK:      ui.NewSignal(false),
			autoPrompt:            ui.NewSignal(""),
			avatarOpen:            ui.NewSignal(false),
			avatarTab:             ui.NewSignal(0),
			avatarBgHex:           botAvatarBgSwatches[0],
			avatarBadgeText:       ui.NewSignal("🚀"),
			avatarDraft:           "penguin",
		}
	}
	return a.bots
}

// The first frame may create the manager before the desktop runner is ready.
// Only a standalone desktop needs a scheduler of its own.
func (a *App) ensureBotsRuntimeWired(mgr *bots.Manager) {
	if mgr == nil || a.Runner == nil {
		return
	}
	mgr.SetExecutor(a.newDesktopBotExecutor())
	mgr.SetGoalExecutor(bots.NewGoalExecutor(a.Runner))
	if mgr.ControlURL() == "" {
		_, _ = mgr.StartControlServer()
	}
	if a.openTerminal != nil && a.resident == nil {
		// Ensure scheduled automations and one-shot reminders fire even when
		// desktop is running standalone without a separate cove serve instance.
		mgr.Scheduler().Start(context.Background())
	}
}

// InitBotsManager binds a specific bots.Manager (used by desktop startup or tests).
func (a *App) InitBotsManager(mgr *bots.Manager) {
	st := a.ensureBotsState()
	st.mgr = mgr
	if mgr != nil {
		a.ensureBotsRuntimeWired(mgr)
		mgr.SetWorkerLauncher(func(botID, chatID, repoName, prompt string) (bots.BotWorker, error) {
			b := mgr.BotByID(botID)
			if b == nil {
				return bots.BotWorker{}, fmt.Errorf("bot not found")
			}
			return a.dispatchBotWorkerForRepo(b, chatID, repoName, prompt)
		})
		mgr.SetOnChange(func() {
			a.postOnUI(func() {
				rev := mgr.Revision()
				if d := a.resident; d != nil && d.lastBotRevision != rev {
					d.lastBotRevision = rev
					select {
					case d.botChanges <- struct{}{}:
					default:
					}
				}
				a.markBots()
				a.markSidebar()
			})
		})
		mgr.SetOnDelivery(func(b *bots.Bot, chatID, title, body string) {
			a.postOnUI(func() {
				if b == nil {
					return
				}
				if chatID == "" && len(b.Chats) > 0 {
					chatID = b.Chats[0].ID
				}
				viewing := a.activePage == "bots" && st.viewKind == botViewChat && st.activeBotID == b.ID && st.activeChat == chatID
				if !viewing && chatID != "" {
					if st.unreadChats == nil {
						st.unreadChats = map[string]int{}
					}
					st.unreadChats[b.ID+":"+chatID]++
					a.markBots()
					a.markSidebar()
				}
				a.notifyBotDelivery(b, chatID, title, body)
			})
		})
		mgr.SetOnNeedsYou(func(b *bots.Bot, item bots.BotItem) {
			a.postOnUI(func() {
				if b == nil {
					return
				}
				a.markBots()
				a.markSidebar()
				a.notifyBotNeedsYou(b, item)
			})
		})
	}
	a.syncActiveBotSelection()
}

func (a *App) ensureBotsManager() *bots.Manager {
	st := a.ensureBotsState()
	if st.mgr != nil {
		a.ensureBotsRuntimeWired(st.mgr)
		return st.mgr
	}
	dir := strings.TrimSpace(a.BotsDir)
	var secrets bots.SecretStore
	if dir == "" {
		if strings.TrimSpace(a.PrefsPath) != "" {
			dir = bots.WorkspaceDir(a.PrefsPath)
		} else {
			// Isolated temp dir when running headless tests without PrefsPath.
			tmp, err := os.MkdirTemp("", "cove-bots-ephemeral-*")
			if err == nil {
				dir = tmp
			}
			secrets = bots.NewMemorySecretStore()
		}
	}
	mgr, err := bots.NewManager(dir, secrets)
	if err != nil {
		return nil
	}
	a.InitBotsManager(mgr)
	return st.mgr
}

func (a *App) syncActiveBotSelection() {
	st := a.ensureBotsState()
	if st.mgr == nil {
		return
	}
	list := st.mgr.Bots()
	if len(list) == 0 {
		st.activeBotID = ""
		st.activeChat = ""
		st.activeWkID = ""
		return
	}
	cur := st.mgr.BotByID(st.activeBotID)
	if cur == nil {
		cur = list[0]
		st.activeBotID = cur.ID
		st.viewKind = botViewChat
		if len(cur.Chats) > 0 {
			st.activeChat = cur.Chats[0].ID
		}
	}
	if st.soulDraftBot != cur.ID {
		st.soulDraftBot = cur.ID
		// Create fresh signals during lazy initialization so render-time init never writes an observed signal.
		st.soulDraft = ui.NewSignal(cur.Soul)
	}
	if st.heartbeatDraftBot != cur.ID {
		st.heartbeatDraftBot = cur.ID
		st.heartbeatDraft = ui.NewSignal(cur.Heartbeat)
	}
}
