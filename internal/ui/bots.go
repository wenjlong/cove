package coveui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"
	"cove/internal/core"
	"cove/internal/git"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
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

func (a *App) activeBotForHost(host botHost) *bots.Bot {
	if host == nil {
		return nil
	}
	st := a.botsStateForHost(host)
	if st != nil {
		if b := host.botByID(st.activeBotID); b != nil {
			return b
		}
	}
	list := host.bots()
	if len(list) == 0 {
		return nil
	}
	return list[0]
}

func (a *App) activeBot() *bots.Bot {
	return a.activeBotForHost(a.activeBotHost())
}

func botNeedsCount(b *bots.Bot) int {
	if b == nil {
		return 0
	}
	n := 0
	for _, it := range b.Items {
		if it.Status == bots.ItemNeedsYou && it.Resolved == "" {
			n++
		}
	}
	return n
}

func (a *App) totalBotNeeds() int {
	if a.bots == nil || a.bots.mgr == nil {
		return 0
	}
	return len(a.bots.mgr.NeedsYouItems())
}

func (a *App) totalBotUnread() int {
	if a.bots == nil || len(a.bots.unreadChats) == 0 {
		return 0
	}
	n := 0
	for _, c := range a.bots.unreadChats {
		n += c
	}
	return n
}

func (a *App) botsDotToneForHost(host botHost) string {
	if host == nil {
		return ""
	}
	watchBotHost(host)
	if len(host.needsYouItems()) > 0 {
		return "warning"
	}
	if st := a.botsStateForHost(host); st != nil {
		for _, c := range st.unreadChats {
			if c > 0 {
				return "unread"
			}
		}
	}
	return ""
}

func (a *App) botsDotTone() string {
	return a.botsDotToneForHost(a.localBotHost())
}

func (a *App) openBotChat(botID, chatID string) {
	a.openBotChatOnHost(a.activeBotHost(), botID, chatID)
}

func (a *App) openBotChatOnHost(host botHost, botID, chatID string) {
	st := a.botsStateForHost(host)
	st.viewKind = botViewChat
	st.activeBotID = botID
	st.activeChat = chatID
	st.newMenuOpen = false
	if b := host.botByID(botID); b != nil {
		if chatID == "" && len(b.Chats) > 0 {
			st.activeChat = b.Chats[0].ID
		}
		st.soulDraftBot = b.ID
		st.soulDraft.Set(b.Soul)
		st.heartbeatDraftBot = b.ID
		st.heartbeatDraft.Set(b.Heartbeat)
	}
	if st.unreadChats != nil && st.activeChat != "" {
		delete(st.unreadChats, botID+":"+st.activeChat)
	}
	if a.activePage != "bots" {
		a.setActivePage("bots")
	} else {
		markBotHost(host)
		a.markSidebar()
	}
}

func (a *App) openBotWorker(botID, workerID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.viewKind = botViewWorker
	st.activeBotID = botID
	st.activeWkID = workerID
	st.newMenuOpen = false
	if a.activePage != "bots" {
		a.setActivePage("bots")
	} else {
		markBotHost(host)
	}
}

func (a *App) openBotGroup(groupID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.viewKind = botViewGroup
	st.activeGrpID = groupID
	st.newMenuOpen = false
	if a.activePage != "bots" {
		a.setActivePage("bots")
	} else {
		markBotHost(host)
	}
}

func (a *App) toggleBotsInspector() {
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.inspectorOpen = !st.inspectorOpen
	markBotHost(host)
}

func (a *App) closeBotsTransientMenus() bool {
	host := a.activeBotHost()
	st := a.activeBotsState()
	if st == nil {
		return false
	}
	closed := false
	if st.newMenuOpen {
		st.newMenuOpen = false
		closed = true
	}
	if st.ctxMenuKind != "" {
		st.ctxMenuKind = ""
		st.ctxMenuID = ""
		closed = true
	}
	if st.permPickerOpen {
		st.permPickerOpen = false
		st.permPickerBotID = ""
		closed = true
	}
	if st.mentionForceOpen {
		st.mentionForceOpen = false
		st.mentionDismissed = true
		closed = true
	}
	if a.ModelPicker.Open && a.ModelPicker.ForBots {
		a.closeModelPicker()
		closed = true
	}
	if st.connectorOpen != nil && st.connectorOpen.Peek() {
		cancelConnectorOAuth(st)
	}
	for _, sig := range []*ui.Signal[bool]{st.createOpen, st.createGroupOpen, st.templatesOpen, st.connectorOpen, st.importOpen, st.moveWtOpen, st.simOpen, st.deleteOpen, st.autoOpen, st.avatarOpen} {
		if sig != nil && sig.Peek() {
			sig.Set(false)
			closed = true
		}
	}
	if closed {
		markBotHost(host)
	}
	return closed
}

func cancelConnectorOAuth(st *botsUIState) {
	if st == nil {
		return
	}
	if st.connectorOAuthCancel != nil {
		st.connectorOAuthCancel()
		st.connectorOAuthCancel = nil
	}
	st.connectorOAuthBusy = false
}

func (a *App) openBotContextMenu(kind, id string, anchor ui.Rect) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.newMenuOpen = false
	st.ctxMenuKind = kind
	st.ctxMenuID = id
	st.ctxMenuAnchor = anchor
	markBotHost(host)
}

func (a *App) closeBotContextMenu() {
	host := a.activeBotHost()
	st := a.activeBotsState()
	if st != nil && st.ctxMenuKind != "" {
		st.ctxMenuKind = ""
		st.ctxMenuID = ""
		markBotHost(host)
	}
}

func (a *App) deleteBotChat(botID, chatID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	if botID == "" || chatID == "" {
		return
	}
	b := host.botByID(botID)
	if b == nil {
		return
	}
	homeID := ""
	if len(b.Chats) > 0 {
		homeID = b.Chats[0].ID
	}
	host.deleteChat(botID, chatID, func() {
		if st.unreadChats != nil {
			delete(st.unreadChats, botID+":"+chatID)
		}
		if st.activeBotID == botID && st.activeChat == chatID {
			a.openBotChatOnHost(host, botID, homeID)
		} else {
			markBotHost(host)
		}
		a.showToast(a.t("bots.toastChatDeleted"))
	})
}

func (a *App) openDeleteBotConfirm(b *bots.Bot) {
	if b == nil {
		return
	}
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.newMenuOpen = false
	st.ctxMenuKind = ""
	st.ctxMenuID = ""
	st.deleteKind = "bot"
	st.deleteID = b.ID
	st.deleteName = b.Name
	st.deleteSlug = b.Slug
	st.deleteOpen.Set(true)
	markBotHost(host)
}

func (a *App) openDeleteGroupConfirm(g *bots.BotGroup) {
	if g == nil {
		return
	}
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.newMenuOpen = false
	st.ctxMenuKind = ""
	st.ctxMenuID = ""
	st.deleteKind = "group"
	st.deleteID = g.ID
	st.deleteName = g.Name
	st.deleteSlug = ""
	st.deleteOpen.Set(true)
	markBotHost(host)
}

func (a *App) confirmDeleteBotOrGroup() {
	host := a.activeBotHost()
	st := a.activeBotsState()
	kind := st.deleteKind
	id := st.deleteID
	name := st.deleteName
	st.deleteOpen.Set(false)

	switch kind {
	case "bot":
		if !host.isRemote() && st.runs != nil {
			st.runs.CancelPrefix(a.botRunKey(botViewChat, id+":"))
			if b := host.botByID(id); b != nil {
				for _, w := range b.Workers {
					st.runs.CancelRun(a.botRunKey(botViewWorker, w.ID))
				}
			}
			for _, g := range host.groups() {
				st.runs.CancelRun(a.botRunKey(botViewGroup, g.ID+":"+id))
			}
		}
		host.deleteBot(id, func() {
			if st.activeBotID == id {
				st.activeBotID = ""
				st.activeChat = ""
				st.activeWkID = ""
				st.soulDraftBot = ""
				st.heartbeatDraftBot = ""
				if rest := host.bots(); len(rest) > 0 {
					next := rest[0]
					if next.ID != id {
						st.viewKind = botViewChat
						st.activeBotID = next.ID
						if len(next.Chats) > 0 {
							st.activeChat = next.Chats[0].ID
						}
						st.soulDraftBot = next.ID
						st.soulDraft.Set(next.Soul)
						st.heartbeatDraftBot = next.ID
						st.heartbeatDraft.Set(next.Heartbeat)
					}
				} else if grps := host.groups(); len(grps) > 0 {
					st.viewKind = botViewGroup
					st.activeGrpID = grps[0].ID
				}
			}
			a.markSidebar()
			markBotHost(host)
			a.showToast(a.tf("bots.toastBotDeleted", map[string]any{"name": name}))
		})
	case "group":
		if !host.isRemote() && st.runs != nil {
			st.runs.CancelPrefix(a.botRunKey(botViewGroup, id+":"))
		}
		host.deleteGroup(id, func() {
			if st.viewKind == botViewGroup && st.activeGrpID == id {
				st.activeGrpID = ""
				if rest := host.bots(); len(rest) > 0 {
					next := rest[0]
					st.viewKind = botViewChat
					st.activeBotID = next.ID
					if len(next.Chats) > 0 {
						st.activeChat = next.Chats[0].ID
					}
				} else if grps := host.groups(); len(grps) > 0 {
					if grps[0].ID != id {
						st.activeGrpID = grps[0].ID
					}
				}
			}
			a.markSidebar()
			markBotHost(host)
			a.showToast(a.tf("bots.toastGroupDeleted", map[string]any{"name": name}))
		})
	}
}

// ============================================================================
// BOTS PAGE RENDERING
// ============================================================================

func (a *App) renderBotsPage(pal components.Palette) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	collapsed := st.collapsed
	_, canSimulate := host.(botSimulateHost)

	toggle := func() {
		label := a.t("tab.toggleSidebarLabel")
		components.IconButton(pal, label, icons.panelLeft, false).Key("bots-toggle").Tooltip(label).OnClick(func() {
			collapsed.Set(!collapsed.Peek())
		})
	}

	renderSidebar := func() {
		ui.Column().Key("bots-sidebar").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Stage),
			components.SidePanelLeftTransition,
		).Children(func() {
			a.renderSidebarTitleBar(pal, "bots-toggle", func() { collapsed.Set(!collapsed.Peek()) })
			ui.Column().Key("bots-sidebar-content").Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Background(pal.Background), s.Radius(14, 0, 0, 0),
				s.BorderWidth(1, 1, 0, 1), s.BorderColor(pal.BorderSubtle),
			).Children(func() {
				// Page title + New menu trigger (remote badge sits cleanly on its own sub-row so "Bots" is never crushed in the 260px sidebar).
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 12, 6, 16), s.Gap(6), s.NoShrink(true)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						ui.Text(a.t("bots.title")).Style(
							s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading),
							s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
						var newBtn ui.Element
						newBtn = components.SecondaryButton(pal, a.t("bots.new"), icons.plus).Key("bots-new-menu-btn").OnClick(func() {
							if b := newBtn.Bounds(); b.W > 0 {
								st.newMenuAnchor = b
							}
							st.ctxMenuKind = ""
							st.newMenuOpen = !st.newMenuOpen
							markBotHost(host)
						})
					})
					if host.isRemote() {
						ui.Row().Key("bots-remote-host-badge-row").Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
							ui.Box().Style(
								s.Padding(2, 7),
								s.Radius(components.RadiusPill),
								s.Background(pal.SurfaceMuted),
								s.MinWidth(0),
							).Children(func() {
								ui.Text(a.tf("bots.remote.hostBadge", map[string]any{"host": host.hostLabel()})).Style(
									s.FontSize(11), s.FontWeight(components.WeightMedium), s.FontFeatures(components.TabularNums),
									s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0),
								)
							})
						})
					}
				})

				// Search + Filter segmented bar
				ui.Column().Style(s.Width(s.Fill), s.Padding(4, 12, 8, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
					components.SearchInput(pal, st.searchQuery, a.t("bots.searchPlaceholder"), icons.search).Key("bots-search")
					components.Segmented(pal, st.filterSeg, true,
						a.t("bots.filterAll"),
						a.t("bots.filterNeeds"),
						a.t("bots.filterRunning"),
					)
				})

				// Scrollable Groups & Bots -> Chats -> Workers tree
				ui.ScrollView().Key("bots-tree-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(2, 8, 14, 8)).Children(func() {
					ui.Dynamic(func() {
						watchBotHost(host)
						_ = st.searchQuery.Get()
						_ = st.filterSeg.Get()
						a.renderBotsSidebarTree(pal, host)
					})
				})

				// Host status footer
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(7, 12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle),
					s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
				).Children(func() {
					ui.Dynamic(func() {
						watchBotHost(host)
						if host.isRemote() {
							status := host.status()
							dotColor := pal.Success
							if status.unsupported || status.errText != "" {
								dotColor = pal.Warning
							} else if !status.loaded {
								dotColor = pal.TextMuted
							}
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(dotColor), s.NoShrink(true))
								ui.Text(a.tf("bots.remote.runningOn", map[string]any{"host": host.hostLabel()})).Style(
									s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true),
								)
							})
							return
						}
						connCount := 0
						for _, b := range host.bots() {
							if b.Paused {
								continue
							}
							for _, c := range b.Connectors {
								if host.connectorConnectedConfig(b.ID, c) {
									connCount++
								}
							}
						}
						dotColor := pal.Success
						if !a.BotsResidentEnabled {
							dotColor = pal.TextMuted
						}
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(dotColor), s.NoShrink(true))
							ui.Text(a.tf("bots.residentStatus", map[string]any{"count": connCount})).Style(
								s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true),
							)
						})
					})
					if canSimulate {
						components.GhostButton(pal, a.t("bots.simulateShort"), nil, pal.TextMuted, false).Key("bots-footer-sim").OnClick(func() {
							a.openSimInboundModal()
						})
					}
				})
			})
		})
	}

	renderContent := func() {
		ui.Column().Key("bots-content-col").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background)).Children(func() {
			// Top 40px Stage Header
			ui.Row().DragWindow().Style(panelContentHeader(pal, collapsed)).Children(func() {
				ui.Show(collapsed.Get, func() {
					toggle()
					a.renderNavHistoryButtons(pal)
				})
				ui.Dynamic(func() {
					watchBotHost(host)
					title := a.botsHeaderTitle(host)
					ui.Icon(icons.bot).Style(s.FontSize(14), s.TextColor(pal.TextSecondary), s.NoShrink(true))
					ui.Text(title).Style(
						s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text),
						s.SingleLine(true), s.MinWidth(0),
					)
				})
				ui.Box().Style(s.Grow(1))
				ui.Dynamic(func() {
					watchBotHost(host)
					if host.isRemote() {
						components.IconButton(pal, a.t("bots.remote.retry"), icons.refresh, false).Key("bots-hdr-refresh").Tooltip(a.t("bots.remote.retry")).OnClick(func() {
							host.retry()
						})
					}
					if b := a.activeBotForHost(host); b != nil && st.viewKind != botViewGroup {
						components.GhostButton(pal, a.t("bots.addConnector"), icons.plus, pal.TextSecondary, false).Key("bots-hdr-conn").OnClick(func() {
							a.openAddConnectorModal()
						})
						if canSimulate {
							components.GhostButton(pal, a.t("bots.simulateInbound"), nil, pal.TextSecondary, false).Key("bots-hdr-sim").OnClick(func() {
								a.openSimInboundModal()
							})
						}
						components.IconButton(pal, a.t("bots.toggleInspector"), icons.panelRight, st.inspectorOpen).Key("bots-hdr-inspector").Tooltip(a.t("bots.toggleInspector")).OnClick(func() {
							a.toggleBotsInspector()
						})
					}
				})
			})

			// Visible remote reconnecting / sync error banner after initial load.
			ui.Dynamic(func() {
				watchBotHost(host)
				status := host.status()
				if !status.loaded || status.unsupported || status.errText == "" {
					return
				}
				msg := a.tf("bots.remote.syncError", map[string]any{"host": host.hostLabel(), "err": status.errText})
				if status.reconnecting {
					msg = a.tf("bots.remote.reconnectingError", map[string]any{"host": host.hostLabel(), "err": status.errText})
				}
				ui.Row().Key("bots-remote-error-banner").Style(
					s.Width(s.Fill), s.Padding(7, 16), s.Background(pal.WarningBg),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
					s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.NoShrink(true),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Icon(icons.alertCircle).Style(s.FontSize(13), s.TextColor(pal.Warning), s.NoShrink(true))
						ui.Text(msg).Style(s.FontSize(12), s.TextColor(pal.Warning), s.SingleLine(true), s.MinWidth(0))
					})
					components.SecondaryButton(pal, a.t("bots.remote.retry"), icons.refresh).Key("bots-remote-banner-retry").OnClick(func() {
						host.retry()
					})
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				a.renderBotSplit(func() {
					// Key the center stage by active conversation + locale + lifecycle rather than
					// host.rev() so streaming chunks never destroy/remount the transcript or composer.
					ui.DynamicOn(func() string {
						watchBotHost(host)
						return a.sig.locale.Get() + "|" + a.botsCenterStageKey(host)
					}, func(_ string) {
						a.renderBotsCenterStage(pal, host)
					})
				}, func() *bots.Bot {
					watchBotHost(host)
					status := host.status()
					if !status.loaded || status.unsupported || st.viewKind == botViewGroup || !st.inspectorOpen {
						return nil
					}
					return a.activeBotForHost(host)
				}, func(b *bots.Bot) {
					a.renderBotInspector(pal, b)
				})
			})
		})
	}

	a.renderResizableSidebarLayout(collapsed, renderSidebar, renderContent)
}

func (a *App) botsHeaderTitle(host botHost) string {
	st := a.botsStateForHost(host)
	if host == nil {
		return a.t("bots.title")
	}
	switch st.viewKind {
	case botViewGroup:
		if g := host.groupByID(st.activeGrpID); g != nil {
			return a.tf("bots.groupHeader", map[string]any{"name": g.Name})
		}
	case botViewWorker:
		if b := a.activeBotForHost(host); b != nil {
			for _, w := range b.Workers {
				if w.ID == st.activeWkID {
					return fmt.Sprintf("%s / Worker · %s", b.Name, w.Branch)
				}
			}
		}
	default:
		if b := a.activeBotForHost(host); b != nil {
			for _, ch := range b.Chats {
				if ch.ID == st.activeChat {
					return fmt.Sprintf("%s · %s", b.Name, a.botChatTitleLabel(ch.Title))
				}
			}
			return b.Name
		}
	}
	return a.t("bots.title")
}

func (a *App) renderBotsSidebarTree(pal components.Palette, host botHost) {
	if host == nil {
		return
	}
	status := host.status()
	if status.unsupported || !status.loaded {
		return
	}
	st := a.botsStateForHost(host)
	q := strings.ToLower(strings.TrimSpace(st.searchQuery.Peek()))
	filter := st.filterSeg.Peek()

	groups := host.groups()
	botsList := host.bots()

	if len(botsList) == 0 && len(groups) == 0 {
		ui.Column().Style(s.Width(s.Fill), s.Padding(24, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.t("bots.emptySidebar")).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.TextAlign(s.Center))
			components.PrimaryButton(pal, a.t("bots.createFirst"), icons.plus).Key("bots-sidebar-create-first").OnClick(func() {
				a.openCreateBotModal()
			})
		})
		return
	}

	// Section 1: Bot Groups
	if len(groups) > 0 && filter == 0 {
		ui.Row().Key("bots-sec-groups").Style(s.Width(s.Fill), s.Padding(6, 10, 4, 10), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(a.t("bots.sectionGroups")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			ui.Text(strconv.Itoa(len(groups))).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.FontFeatures(components.TabularNums))
		})
		for _, g := range groups {
			grp := g
			if q != "" && !strings.Contains(strings.ToLower(grp.Name), q) {
				continue
			}
			active := st.viewKind == botViewGroup && st.activeGrpID == grp.ID
			var btn ui.Element
			btn = ui.ButtonBase().Key("bot-grp-"+grp.ID).Label(grp.Name).Style(
				s.Width(s.Fill), s.Padding(7, 10), s.Radius(10), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
				components.HoverTransition,
			).OnClick(func() { a.openBotGroup(grp.ID) })
			btn.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 1 {
					a.openBotContextMenu("group", grp.ID, btn.Bounds())
				}
			})
			if active {
				btn.Style(s.Background(pal.SurfaceActive))
			} else {
				btn.Style(s.Hover(s.Background(pal.SurfaceHover)))
			}
			btn.Children(func() {
				ui.Icon(icons.chatIcon).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text("# "+grp.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					ui.Text(a.tf("bots.groupMembers", map[string]any{"count": len(grp.MemberBotIDs)})).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})
			})
		}
	}

	// Section 2: Bots -> Chats -> Nested Worktree Workers
	ui.Row().Key("bots-sec-list").Style(s.Width(s.Fill), s.Padding(8, 10, 4, 10), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.t("bots.sectionBots")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
		ui.Text(strconv.Itoa(len(botsList))).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.FontFeatures(components.TabularNums))
	})

	for _, botItem := range botsList {
		b := botItem
		needs := botNeedsCount(b)
		hasRunning := false
		for _, w := range b.Workers {
			if w.Status == "running" {
				hasRunning = true
				break
			}
		}
		if filter == 1 && needs == 0 {
			continue
		}
		if filter == 2 && !hasRunning {
			continue
		}
		if q != "" {
			matched := strings.Contains(strings.ToLower(b.Name+" "+b.Slug), q)
			for _, ch := range b.Chats {
				if strings.Contains(strings.ToLower(ch.Title+" "+ch.Origin), q) {
					matched = true
				}
			}
			for _, w := range b.Workers {
				if strings.Contains(strings.ToLower(w.Branch+" "+w.RepoName), q) {
					matched = true
				}
			}
			if !matched {
				continue
			}
		}

		firstChatID := ""
		if len(b.Chats) > 0 {
			firstChatID = b.Chats[0].ID
		}
		botSelected := st.viewKind == botViewChat && st.activeBotID == b.ID && st.activeChat == firstChatID
		var btn ui.Element
		btn = ui.ButtonBase().Key("bot-row-"+b.ID).Label(b.Name).Style(
			s.Width(s.Fill), s.Padding(7, 10), s.Radius(10), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
			components.HoverTransition,
		).OnClick(func() { a.openBotChatOnHost(host, b.ID, firstChatID) })
		btn.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 1 {
				a.openBotContextMenu("bot", b.ID, btn.Bounds())
			}
		})
		if botSelected {
			btn.Style(s.Background(pal.SurfaceActive))
		} else {
			btn.Style(s.Hover(s.Background(pal.SurfaceHover)))
		}
		btn.Children(func() {
			dotColor := pal.Success
			if b.Paused {
				dotColor = pal.TextMuted
			} else if needs > 0 {
				dotColor = pal.Warning
			}
			a.renderBotAvatar(pal, b.Avatar, 26, &dotColor)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Text(b.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					ui.Text(b.Provider).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})
				sub := a.t("bots.paused")
				if !b.Paused {
					activeConns := 0
					for _, c := range b.Connectors {
						if host.connectorConnectedConfig(b.ID, c) {
							activeConns++
						}
					}
					sub = a.tf("bots.connectorsOnline", map[string]any{"count": activeConns})
				}
				ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
			if needs > 0 {
				components.Badge(pal.WarningBg, pal.Warning, strconv.Itoa(needs))
			}
			components.IconButton(pal, a.t("bots.newChat"), icons.plus, false).
				Key("bot-new-chat-" + b.ID).
				Tooltip(a.t("bots.newChat")).
				OnClick(func() {
					host.createChat(b.ID, "", func(ch bots.BotChat) {
						a.openBotChatOnHost(host, b.ID, ch.ID)
					})
				})
		})

		// Nested Chats + Worktree Workers
		ui.Column().Key("bot-children-"+b.ID).Style(s.Width(s.Fill), s.Padding(2, 0, 6, 14), s.Gap(2)).Children(func() {
			for ci, chItem := range b.Chats {
				ch := chItem
				isHome := ci == 0
				chActive := st.viewKind == botViewChat && st.activeBotID == b.ID && st.activeChat == ch.ID
				chUnread := st.unreadChats[b.ID+":"+ch.ID]
				var chBtn ui.Element
				chBtn = ui.ButtonBase().Key("bot-chat-"+b.ID+"-"+ch.ID).Group().Label(ch.Title).Style(
					s.Width(s.Fill), s.Padding(5, 8), s.Radius(8), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
					components.HoverTransition,
				).OnClick(func() { a.openBotChatOnHost(host, b.ID, ch.ID) })
				chBtn.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ev.Button == 1 {
						a.openBotContextMenu("chat", b.ID+"::"+ch.ID, chBtn.Bounds())
					}
				})
				if chActive {
					chBtn.Style(s.Background(pal.SurfaceActive))
				} else {
					chBtn.Style(s.Hover(s.Background(pal.SurfaceHover)))
				}
				chBtn.Children(func() {
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.botChatOriginLabel(ch.Origin))
					ui.Text(a.botChatTitleLabel(ch.Title)).Style(s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
					if chUnread > 0 && !chActive {
						ui.Box().Key("bot-chat-unread-"+b.ID+"-"+ch.ID).Style(
							s.Width(7), s.Height(7), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true),
						)
					}
					if !isHome {
						delBtn := ui.ButtonBase().Key("bot-chat-del-"+b.ID+"-"+ch.ID).Label(a.t("bots.deleteChat")).Tooltip(a.t("bots.deleteChat")).Style(
							s.Width(20), s.Height(20), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
							s.Cursor(s.CursorPointer), s.NoShrink(true), s.Hover(s.Background(pal.DangerBg)),
							components.HoverTransition,
						).OnClick(func() {
							a.deleteBotChat(b.ID, ch.ID)
						})
						if !chActive {
							delBtn.Style(s.Opacity(0), s.GroupHover(s.Opacity(1)))
						}
						delBtn.Children(func() {
							ui.Icon(icons.closeX).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						})
					}
				})

				// Worktree Workers attached to this specific Chat
				for _, wkItem := range b.Workers {
					if wkItem.ChatID != ch.ID {
						continue
					}
					wk := wkItem
					wkActive := st.viewKind == botViewWorker && st.activeBotID == b.ID && st.activeWkID == wk.ID
					wkBtn := ui.ButtonBase().Key("bot-wk-"+b.ID+"-"+wk.ID).Label(wk.Branch).Style(
						s.Width(s.Fill), s.Padding(4, 8, 4, 18), s.Radius(7), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
						components.HoverTransition,
					).OnClick(func() { a.openBotWorker(b.ID, wk.ID) })
					if wkActive {
						wkBtn.Style(s.Background(pal.SurfaceActive))
					} else {
						wkBtn.Style(s.Hover(s.Background(pal.SurfaceHover)))
					}
					wkBtn.Children(func() {
						wkDot := pal.Success
						if wk.Status == "waiting" {
							wkDot = pal.Warning
						} else if wk.Status == "running" {
							wkDot = pal.Link
						}
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(wkDot), s.NoShrink(true))
						ui.Text(wk.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
						if wk.Added > 0 {
							ui.Text(fmt.Sprintf("+%d", wk.Added)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.Success), s.NoShrink(true))
						}
					})
				}
			}
		})
	}
}

// ============================================================================
// CENTER STAGE: BOT CHAT / WORKTREE WORKER / BOT GROUP
// ============================================================================

func (a *App) botScrollStateForHost(host botHost, key string) *ui.ScrollState {
	st := a.botsStateForHost(host)
	if st.scrollStates == nil {
		st.scrollStates = map[string]*ui.ScrollState{}
	}
	if sc, ok := st.scrollStates[key]; ok && sc != nil {
		return sc
	}
	sc := ui.NewScrollState()
	st.scrollStates[key] = sc
	return sc
}

func (a *App) botScrollState(key string) *ui.ScrollState {
	return a.botScrollStateForHost(a.activeBotHost(), key)
}

func (a *App) requestBotScrollBottom(key string) {
	a.requestBotScrollBottomForHost(a.activeBotHost(), key)
}

func (a *App) requestBotScrollBottomForHost(host botHost, key string) {
	st := a.botsStateForHost(host)
	if st.forceScroll == nil {
		st.forceScroll = map[string]bool{}
	}
	st.forceScroll[key] = true
}

func (a *App) botsCenterStageKey(host botHost) string {
	if host == nil {
		return "empty"
	}
	status := host.status()
	if status.unsupported {
		return "unsupported"
	}
	if !status.loaded {
		return "loading"
	}
	st := a.botsStateForHost(host)
	if len(host.bots()) == 0 && len(host.groups()) == 0 {
		return "empty"
	}
	switch st.viewKind {
	case botViewGroup:
		if g := host.groupByID(st.activeGrpID); g != nil {
			return "grp:" + g.ID
		}
	case botViewWorker:
		if b := a.activeBotForHost(host); b != nil {
			for i := range b.Workers {
				if b.Workers[i].ID == st.activeWkID {
					return "wk:" + b.ID + ":" + b.Workers[i].ID
				}
			}
		}
	}
	if b := a.activeBotForHost(host); b != nil {
		chatID := st.activeChat
		found := false
		for i := range b.Chats {
			if b.Chats[i].ID == chatID {
				found = true
				break
			}
		}
		if !found && len(b.Chats) > 0 {
			chatID = b.Chats[0].ID
			st.activeChat = chatID
		}
		return "chat:" + b.ID + ":" + chatID
	}
	return "empty"
}

type botTriggerSnapshot struct {
	locale       string
	triggerKind  string
	triggerLabel string
	createdAt    int64
}

type botAssistantBodySnapshot struct {
	locale       string
	workdir      string
	bodyText     string
	tailText     string
	streaming    bool
	failed       bool
	questionIDs  string
	workerRef    string
	workerStat   string
	itemRef      string
	itemResolved string
}

func (a *App) snapshotBotAssistantBody(host botHost, b *bots.Bot, m bots.BotMessage, workdir string) botAssistantBodySnapshot {
	st := a.botsStateForHost(host)
	rawText := a.botMessageText(host, m)
	_, _, bodyText := m.ResolveTrigger(rawText)
	tl := buildBotTimeline(m, rawText, bodyText)
	snap := botAssistantBodySnapshot{
		locale:    a.sig.locale.Get(),
		workdir:   workdir,
		bodyText:  bodyText,
		tailText:  tl.tail,
		streaming: m.Streaming,
		failed:    m.Failed,
		workerRef: m.WorkerRef,
		itemRef:   m.ItemRef,
	}
	if _, ok := host.(botQuestionsHost); ok {
		if q := st.questions[m.ID]; q != nil {
			q.cards = slices.DeleteFunc(q.cards, func(card *QuestionCardState) bool {
				return card.Submitted || card.Skipped || (!card.ReplyAsMessage && !card.Responder.Pending())
			})
			for _, card := range q.cards {
				snap.questionIDs += card.ID + " "
			}
			if len(q.cards) == 0 {
				delete(st.questions, m.ID)
			}
		}
	}
	if b != nil && m.WorkerRef != "" {
		for _, wk := range b.Workers {
			if wk.ID == m.WorkerRef {
				snap.workerStat = fmt.Sprintf("%s:%s:%d:%d", wk.RepoName, wk.Branch, wk.Added, wk.Removed)
				break
			}
		}
	}
	if b != nil && m.ItemRef != "" {
		for _, it := range b.Items {
			if it.ID == m.ItemRef {
				snap.itemResolved = fmt.Sprintf("%s:%s:%s", it.Status, it.Resolved, it.Title)
				break
			}
		}
	}
	return snap
}

func snapshotBotWorklogKey(m bots.BotMessage) string {
	entries := m.ResolvedWorklog()
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Kind == bots.WorklogKindThinking {
			parts = append(parts, fmt.Sprintf("T|%d|%s", entry.TextOffset, entry.Text))
		} else {
			tc := entry.Tool
			parts = append(parts, fmt.Sprintf("C|%d|%s|%s|%s|%s|%s|%s|%s|%v|%v",
				entry.TextOffset, tc.ID, tc.Label, tc.Command, tc.Kind, tc.Action, tc.Target, tc.Summary, tc.Done, tc.Failed))
		}
	}
	return strings.Join(parts, "\x00")
}

type botMsgSnapshot struct {
	id              string
	kind            string
	triggerKind     string
	triggerLabel    string
	createdAt       int64
	sender          string
	channel         string
	authStatus      string
	senderAllowed   bool
	botID           string
	text            string
	thinking        string
	streaming       bool
	failed          bool
	toolsKey        string
	toolCallsKey    string
	worklogKey      string
	durationMS      int64
	worklogExpanded string
	attachmentsKey  string
	connectorKind   bots.ConnectorKind
	offerStatus     string
	offerLive       string
	createBotLive   string
	workerRef       string
	workerStat      string
	itemRef         string
	itemResolved    string
	questionIDs     string
}

func (a *App) snapshotBotMessage(host botHost, b *bots.Bot, m bots.BotMessage) botMsgSnapshot {
	st := a.botsStateForHost(host)
	var tcParts []string
	for _, tc := range m.ToolCalls {
		tcParts = append(tcParts, fmt.Sprintf("%s|%s|%s|%s|%s|%v|%v", tc.ID, tc.Label, tc.Command, tc.Action, tc.Target, tc.Done, tc.Failed))
	}
	snap := botMsgSnapshot{
		id:              m.ID,
		kind:            m.Kind,
		triggerKind:     m.TriggerKind,
		triggerLabel:    m.TriggerLabel,
		createdAt:       m.CreatedAt.UnixNano(),
		sender:          m.Sender,
		channel:         m.Channel,
		authStatus:      m.AuthStatus,
		botID:           m.BotID,
		text:            m.Text,
		thinking:        m.Thinking,
		streaming:       m.Streaming,
		failed:          m.Failed,
		toolsKey:        strings.Join(m.Tools, "\x00"),
		toolCallsKey:    strings.Join(tcParts, "\x00"),
		worklogKey:      snapshotBotWorklogKey(m),
		durationMS:      m.DurationMS,
		worklogExpanded: botExpandedWorklogKey(st.expandedWorklog, m.ID),
		attachmentsKey:  strings.Join(m.Attachments, "\x00"),
		connectorKind:   m.ConnectorKind,
		offerStatus:     m.OfferStatus,
		workerRef:       m.WorkerRef,
		itemRef:         m.ItemRef,
	}
	if _, ok := host.(botQuestionsHost); ok {
		if q := st.questions[m.ID]; q != nil {
			q.cards = slices.DeleteFunc(q.cards, func(card *QuestionCardState) bool {
				return card.Submitted || card.Skipped || (!card.ReplyAsMessage && !card.Responder.Pending())
			})
			for _, card := range q.cards {
				snap.questionIDs += card.ID + " "
			}
			if len(q.cards) == 0 {
				delete(st.questions, m.ID)
			}
		}
	}
	if m.Kind == "blocked" {
		_, snap.senderAllowed = bots.CheckSender(b, string(m.ConnectorKind), m.SenderID, m.Sender)
	}
	if m.Kind == "offer_create_bot" && m.CreateBotOffer != nil {
		snap.createBotLive = fmt.Sprintf("%s:%s:%s:%s", m.OfferStatus, m.CreateBotOffer.Name, m.CreateBotOffer.Provider, m.CreateBotOffer.CreatedBotID)
	}
	if m.Kind == "offer_connect" {
		if _, ok := host.(botInlineOffersHost); ok {
			kind := m.OfferKind()
			isConn := b != nil && host.connectorConnected(b.ID, kind)
			hasShared := false
			if adv, ok := host.(botAdvancedConnectorsHost); ok && kind != "" {
				hasShared = adv.hasReusableConnector(kind)
			}
			isBusy := st.offerBusyMsgID == m.ID
			snap.offerLive = fmt.Sprintf("%v:%v:%v", isConn, hasShared, isBusy)
		}
	}
	if b != nil && m.WorkerRef != "" {
		for _, wk := range b.Workers {
			if wk.ID == m.WorkerRef {
				snap.workerStat = fmt.Sprintf("%s:%s:%d:%d", wk.RepoName, wk.Branch, wk.Added, wk.Removed)
				break
			}
		}
	}
	if b != nil && m.ItemRef != "" {
		for _, it := range b.Items {
			if it.ID == m.ItemRef {
				snap.itemResolved = fmt.Sprintf("%s:%s:%s", it.Status, it.Resolved, it.Title)
				break
			}
		}
	}
	return snap
}

func (a *App) renderBotTranscriptList(pal components.Palette, host botHost, scrollKey string, idsFn func() []string, rowFn func(id string)) {
	st := a.botsStateForHost(host)
	scrollSt := a.botScrollStateForHost(host, scrollKey)
	// Memoize the ID slice with slices.Equal so streaming chunks and background
	// revision ticks that only mutate existing rows do not mark ui.List stale and
	// clear its measured row heights (which otherwise causes upward wheel scrolls
	// inside a tall anchor row to advance anchor downward back to FollowEnd).
	idsMemo := ui.NewMemoFunc(idsFn, slices.Equal)
	wrap := ui.Box().Key("bots-scroll-wrap-"+scrollKey).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	wrap.Children(func() {
		list := ui.List(idsMemo, func(id string) string {
			return id
		}, func(id string, _ ui.ListRow) {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
					rowFn(id)
				})
			})
		}).RowStyle(s.Width(s.Fill)).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(18, 24, 24, 24), s.Gap(14)).EstimatedRowHeight(96)
		list.FollowEnd().Key("bots-scroll-" + scrollKey).TrackScroll(scrollSt)
		hold := list.HoldPlace
		st.transcriptHold = hold
		ui.OnCleanup(func() {
			st.transcriptHold = nil
		})
		if ui.Untrack(func() bool { return scrollSt.Y() < scrollSt.MaxY() }) {
			list.HoldPlace()
		}
		ui.Effect(func() {
			watchBotHost(host)
			if st.forceScroll[scrollKey] {
				scrollSt.ScrollTo(0, math.MaxFloat32)
				list.ScrollToEnd()
				delete(st.forceScroll, scrollKey)
			}
		})
		ui.Show(func() bool {
			return scrollSt.MaxY() > 40 && scrollSt.Y() < scrollSt.MaxY()-48
		}, func() {
			ui.Row().Key("bots-jump-bottom-wrap-"+scrollKey).PassThrough(true).Style(
				s.Position(s.Absolute),
				s.Bottom(12),
				s.Left(0),
				s.Right(0),
				s.ZIndex(10),
				s.Justify(s.Center),
				s.Align(s.Center),
				s.Padding(0, 12),
			).Children(func() {
				jump := ui.ButtonBase().Key("bots-jump-bottom-"+scrollKey).Style(
					s.Padding(5, 12),
					s.Radius(components.RadiusPill),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.BorderColor(pal.Border),
					s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: 0, Color: pal.ShadowSoft}),
					s.Gap(5),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)),
					components.FloatingPillTransition,
					components.PressScale(0.96),
				).Label(a.t("chat.scrollToBottom"))
				jump.Children(func() {
					ui.Icon(icons.arrowDown).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.NoShrink(true))
					ui.Text(a.t("chat.scrollToBottom")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				})
				jump.OnClick(func() {
					scrollSt.ScrollTo(0, math.MaxFloat32)
					list.ScrollToEnd()
				})
			})
		})
	})
}

func (a *App) renderBotsCenterStage(pal components.Palette, host botHost) {
	if host == nil {
		a.renderBotsEmptyHero(pal, host)
		return
	}
	status := host.status()
	if status.unsupported {
		a.renderRemoteBotsUnsupported(pal, host)
		return
	}
	if !status.loaded {
		a.renderRemoteBotsLoading(pal)
		return
	}
	st := a.botsStateForHost(host)
	if len(host.bots()) == 0 && len(host.groups()) == 0 {
		a.renderBotsEmptyHero(pal, host)
		return
	}
	switch st.viewKind {
	case botViewGroup:
		if g := host.groupByID(st.activeGrpID); g != nil {
			a.renderBotGroupStage(pal, host, g)
			return
		}
	case botViewWorker:
		if b := a.activeBotForHost(host); b != nil {
			for i := range b.Workers {
				if b.Workers[i].ID == st.activeWkID {
					a.renderBotWorkerStage(pal, host, b, &b.Workers[i])
					return
				}
			}
		}
	}
	if b := a.activeBotForHost(host); b != nil {
		a.renderBotChatStage(pal, host, b)
		return
	}
	a.renderBotsEmptyHero(pal, host)
}

func (a *App) renderRemoteBotsLoading(pal components.Palette) {
	ui.Column().Key("bots-loading").Style(
		s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(10),
	).Children(func() {
		ui.Spinner().Style(s.FontSize(18), s.TextColor(pal.TextMuted))
		ui.Text(a.t("bots.remote.connecting")).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
	})
}

func (a *App) renderRemoteBotsUnsupported(pal components.Palette, host botHost) {
	ui.Column().Key("bots-unsupported").Style(
		s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(12),
	).Children(func() {
		ui.Box().Style(
			s.Width(52), s.Height(52), s.Radius(16), s.Background(pal.Surface),
			s.BorderWidth(1), s.BorderColor(pal.Border), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Icon(icons.alertCircle).Style(s.FontSize(22), s.TextColor(pal.Warning))
		})
		ui.Text(a.t("bots.remote.unsupportedTitle")).Style(
			s.FontSize(16), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
		)
		ui.Text(a.tf("bots.remote.unsupportedDesc", map[string]any{"host": host.hostLabel()})).Style(
			s.MaxWidth(460), s.FontSize(13), s.TextColor(pal.TextSecondary), s.TextAlign(s.Center),
		)
		components.SecondaryButton(pal, a.t("bots.remote.retry"), icons.refresh).Key("bots-unsupported-retry").OnClick(func() {
			host.retry()
		})
	})
}

func (a *App) renderBotsEmptyHero(pal components.Palette, host botHost) {
	title := a.t("bots.emptyTitle")
	subtitle := a.t("bots.emptySubtitle")
	if host != nil && host.isRemote() {
		title = a.tf("bots.remote.emptyTitle", map[string]any{"host": host.hostLabel()})
		subtitle = a.t("bots.remote.emptySubtitle")
	}
	_, hasTemplates := host.(botTemplatesHost)
	_, hasImport := host.(botImportHost)
	ui.Column().Key("bots-empty-hero").Style(
		s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(12),
	).Children(func() {
		ui.Box().Style(
			s.Width(52), s.Height(52), s.Radius(16), s.Background(pal.Surface),
			s.BorderWidth(1), s.BorderColor(pal.Border), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Icon(icons.bot).Style(s.FontSize(24), s.TextColor(pal.Text))
		})
		ui.Text(title).Style(s.FontSize(17), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
		ui.Text(subtitle).Style(s.MaxWidth(460), s.FontSize(13), s.TextColor(pal.TextSecondary), s.TextAlign(s.Center))
		ui.Row().Style(s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
			components.PrimaryButton(pal, a.t("bots.createFirst"), icons.plus).Key("bots-hero-create").OnClick(func() {
				a.openCreateBotModal()
			})
			if hasTemplates {
				components.SecondaryButton(pal, a.t("bots.browseTemplates"), icons.sparkles).Key("bots-hero-templates").OnClick(func() {
					a.openBotTemplatesModal()
				})
			}
			if hasImport {
				components.SecondaryButton(pal, a.t("bots.importFromOrca"), icons.refresh).Key("bots-hero-import").OnClick(func() {
					a.openImportBotModal()
				})
			}
		})
	})
}

func (a *App) renderBotChatStage(pal components.Palette, host botHost, b *bots.Bot) {
	st := a.botsStateForHost(host)
	_, canAttach := host.(botAttachmentsHost)
	botID := b.ID
	chatID := st.activeChat
	foundChat := false
	for i := range b.Chats {
		if b.Chats[i].ID == chatID {
			foundChat = true
			break
		}
	}
	if !foundChat && len(b.Chats) > 0 {
		chatID = b.Chats[0].ID
		st.activeChat = chatID
	}
	scrollKey := "chat:" + botID + ":" + chatID

	lookupBotChat := func() (*bots.Bot, *bots.BotChat) {
		curBot := host.botByID(botID)
		if curBot == nil {
			return nil, nil
		}
		for i := range curBot.Chats {
			if curBot.Chats[i].ID == chatID {
				return curBot, &curBot.Chats[i]
			}
		}
		return curBot, nil
	}

	// Subheader + Paused Banner (reacts cleanly to model/permission/pause changes without remounting transcript)
	ui.Dynamic(func() {
		watchBotHost(host)
		curBot, chat := lookupBotChat()
		if curBot == nil {
			return
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.Padding(0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(80), s.Grow(1), s.Overflow(s.Clip)).Children(func() {
				ui.ButtonBase().Key("bots-subhdr-avatar-"+curBot.ID).Label(a.t("bots.avatar.title")).Tooltip(a.t("bots.avatar.title")).Style(
					s.Cursor(s.CursorPointer), s.Radius(9), components.PressScale(0.95),
				).OnClick(func() {
					a.openEditBotAvatarModal(curBot.ID)
				}).Children(func() {
					a.renderBotAvatar(pal, curBot.Avatar, 26, nil)
				})
				ui.Text(curBot.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.NoShrink(true))
				if chat != nil {
					chatBadge := a.botChatTitleLabel(chat.Title)
					if chat.Origin != "" && !strings.EqualFold(chat.Origin, "Cove") {
						chatBadge = a.botChatOriginLabel(chat.Origin) + " · " + chatBadge
					}
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, chatBadge)
				}
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
				botProv := Provider(agent.ParseProvider(curBot.Provider))
				modelMeta := a.botAgentModelDisplay(botProv, curBot.Model, curBot.Effort)
				var agentBtn ui.Element
				agentBtn = ui.ButtonBase().Key("bots-subhdr-agent").Label(modelMeta).Style(
					s.MinWidth(0),
					s.Padding(3, 8), s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted),
					s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
				).OnClick(func() {
					a.openBotModelPicker("bot", curBot.ID, botProv, agentBtn.Bounds())
				})
				agentBtn.Children(func() {
					renderProviderIcon(botProv, 13, pal)
					ui.Text(modelMeta).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0))
					ui.Icon(icons.chevronD).Style(s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
				})
				var subPermBtn ui.Element
				subPermBtn = ui.ButtonBase().Key("bots-subhdr-perm").Label(a.botPermissionLabel(curBot.PermissionMode)).Style(s.Cursor(s.CursorPointer), s.NoShrink(true)).OnClick(func() {
					a.openBotPermPicker(curBot.ID, false, subPermBtn.Bounds())
				})
				subPermBtn.Children(func() {
					bg, fg := pal.WarningBg, pal.Warning
					if strings.EqualFold(curBot.PermissionMode, "Full access") {
						bg, fg = pal.DangerBg, pal.Danger
					}
					components.Badge(bg, fg, a.botPermissionLabel(curBot.PermissionMode)+" ▾")
				})
				components.IconButton(pal, a.t("bots.newChat"), icons.plus, false).
					Key("bots-subhdr-new-chat").
					Tooltip(a.t("bots.newChat")).
					OnClick(func() {
						host.createChat(curBot.ID, "", func(ch bots.BotChat) {
							a.openBotChatOnHost(host, curBot.ID, ch.ID)
						})
					})
				components.IconButton(pal, a.t("bots.resetContext"), icons.refresh, false).
					Key("bots-subhdr-reset-ctx").
					Tooltip(a.t("bots.resetContext")).
					OnClick(func() {
						if chat == nil {
							return
						}
						host.resetChatSession(curBot.ID, chat.ID, false, func() {
							a.requestBotScrollBottomForHost(host, scrollKey)
							a.showToast(a.t("bots.toastContextReset"))
						})
					})
				if chat != nil && len(curBot.Chats) > 1 && chat.ID != curBot.Chats[0].ID {
					components.IconButton(pal, a.t("bots.deleteChat"), icons.trash, false).
						Key("bots-subhdr-del-chat").
						Tooltip(a.t("bots.deleteChat")).
						OnClick(func() {
							a.deleteBotChat(curBot.ID, chat.ID)
						})
				}
			})
		})

		if curBot.Paused {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(8, 16), s.Background(pal.WarningBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
			).Children(func() {
				ui.Text(a.t("bots.pausedBanner")).Style(s.FontSize(12), s.TextColor(pal.Warning), s.Grow(1), s.MinWidth(0))
				components.SecondaryButton(pal, a.t("bots.resume"), icons.resume).Key("bots-resume-banner").OnClick(func() {
					host.togglePause(curBot.ID, nil)
				})
			})
		}

		distillSt := host.distillStatus(curBot.ID)
		var dismissedAt time.Time
		if st.distillDismissed != nil {
			dismissedAt = st.distillDismissed[curBot.ID]
		}
		a.renderBotDistillChatStrip(pal, "bots-", curBot, chatID, distillSt, dismissedAt, func() {
			st.inspectorOpen = true
			st.inspectorTab.Set(botInspMemory)
			st.memoryFileTab.Set(botMemMemory)
			markBotHost(host)
		}, func(ts time.Time) {
			if st.distillDismissed == nil {
				st.distillDismissed = map[string]time.Time{}
			}
			st.distillDismissed[curBot.ID] = ts
			markBotHost(host)
		})
	})

	// Follow-end transcript list: keeps scroll position stable while streaming.
	a.renderBotTranscriptList(pal, host, scrollKey, func() []string {
		watchBotHost(host)
		_, chat := lookupBotChat()
		if chat == nil {
			return nil
		}
		ids := make([]string, len(chat.Messages))
		for i, m := range chat.Messages {
			ids[i] = m.ID
		}
		return ids
	}, func(msgID string) {
		a.renderBotMessageRow(pal, host, msgID, func() (*bots.Bot, bots.BotMessage, string, bool) {
			curBot, chat := lookupBotChat()
			if curBot == nil || chat == nil {
				return nil, bots.BotMessage{}, "", false
			}
			for _, m := range chat.Messages {
				if m.ID == msgID {
					return curBot, m, "", true
				}
			}
			return nil, bots.BotMessage{}, "", false
		})
	})

	// Pinned ComposerSurface (stays stably mounted while streaming so typing/focus never drops)
	c := ui.Current()
	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
			surface := components.ComposerSurface(pal)
			surface.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					if canAttach {
						ui.Dynamic(func() {
							watchBotHost(host)
							if len(st.composerAttachments) > 0 {
								a.renderAttachmentStrip(pal, "bots-comp-att-"+botID, st.composerAttachments, true, func(attID string) {
									st.composerAttachments = slices.DeleteFunc(st.composerAttachments, func(att Attachment) bool { return att.ID == attID })
									markBotHost(host)
								})
							}
						})
					}
					area := ui.TextAreaBase(st.composerDraft)
					area.
						Placeholder(a.tf("bots.composerPlaceholder", map[string]any{"name": b.Name})).
						Lines(2, 5)
					if canAttach {
						area.OnPaste(func(text string) bool {
							return a.handleBotComposerPaste(c, text)
						})
					}
					area.
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key != ui.KeyEnter {
								return false
							}
							if k.Mods == ui.Cmd {
								selStart, selEnd := area.TextSelection()
								area.ReplaceText(selStart, selEnd, "\n")
								return true
							}
							if k.Mods != 0 {
								return false
							}
							a.sendBotChatPrompt(botID, chatID)
							return true
						}).
						Key("bots-composer-input").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))

					ui.Dynamic(func() {
						watchBotHost(host)
						curBot, _ := lookupBotChat()
						if curBot == nil {
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							// Left controls: Agent/Model picker + Permission mode + Attach + Worker/Schedule icon actions
							ui.Row().Style(s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Grow(1)).Children(func() {
								botProv := Provider(agent.ParseProvider(curBot.Provider))
								modelLbl := a.composerModelLabel(botProv, curBot.Model, curBot.Effort, false)
								modelWrap := ui.Box().Key("bots-comp-mdl-" + curBot.ID)
								modelWrap.Children(func() {
									active := a.ModelPicker.Open && a.ModelPicker.ForBots && a.ModelPicker.BotTarget == "bot" && a.ModelPicker.BotID == curBot.ID
									brandGhostButton(pal, modelLbl+" ▾", botProv, active).
										Key("bots-comp-mdl-btn-" + curBot.ID).
										OnClick(func() {
											anchor := modelWrap.Bounds()
											if top := surface.Bounds().Y; top >= 240 {
												anchor.Y = top
											}
											a.openBotModelPicker("bot", curBot.ID, botProv, anchor)
										})
								})

								permLbl := a.botPermissionLabel(curBot.PermissionMode)
								permCol := pal.TextMuted
								if strings.EqualFold(curBot.PermissionMode, "Full access") {
									permCol = pal.Danger
								}
								permWrap := ui.Box().Key("bots-comp-perm-wrap-" + curBot.ID)
								permWrap.Children(func() {
									permActive := st.permPickerOpen && !st.permPickerForSettings && st.permPickerBotID == curBot.ID
									components.GhostButton(pal, permLbl+" ▾", icons.shield, permCol, permActive).
										Key("bots-comp-perm-" + curBot.ID).
										OnClick(func() {
											anchor := permWrap.Bounds()
											if top := surface.Bounds().Y; top >= 240 {
												anchor.Y = top
											}
											a.openBotPermPicker(curBot.ID, false, anchor)
										})
								})

								if canAttach {
									components.IconButton(pal, a.t("chat.attachFiles"), icons.paperclip, false).
										Key("bots-comp-attach").
										Tooltip(a.t("chat.attachFiles")).
										OnClick(func() {
											a.openBotAttachmentPicker()
										})
								}

								components.IconButton(pal, a.t("bots.quickWorker"), icons.branch, false).
									Key("bots-quick-wk").
									Tooltip(a.t("bots.quickWorker")).
									OnClick(func() {
										cur := strings.TrimSpace(st.composerDraft.Peek())
										if cur != "" {
											st.composerDraft.Set("")
											host.dispatchWorker(curBot.ID, chatID, "", cur, nil)
										} else {
											st.composerDraft.Set("/worker " + a.t("bots.quickWorkerPrompt"))
										}
									})

								components.IconButton(pal, a.t("bots.quickSchedule"), icons.schedule, false).
									Key("bots-quick-sched").
									Tooltip(a.t("bots.quickSchedule")).
									OnClick(func() {
										st.composerDraft.Set(a.t("bots.quickSchedulePrompt"))
									})
							})

							// Right CTA: Keycap + PrimaryButton
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								runKey := a.botRunKey(botViewChat, curBot.ID+":"+chatID)
								if host.isRunActive(runKey) {
									components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).Key("bots-composer-stop").OnClick(func() {
										host.cancelChat(curBot.ID, chatID)
									})
								} else {
									components.Keycap(pal, "↵", false)
									components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("bots-composer-send").OnClick(func() {
										a.sendBotChatPrompt(curBot.ID, chatID)
									})
								}
							})
						})
					})
				})
			})
		})
	})
}

// renderBotMarkdown always resolves workdir and options through the active
// botHost so remote Markdown can never touch the local filesystem or workspace.
func (a *App) renderBotMarkdown(host botHost, b *bots.Bot, workdir, text string) {
	if host == nil {
		return
	}
	if workdir == "" && b != nil {
		workdir = host.markdownWorkdir(b)
	}
	source := &Thread{WorktreePath: workdir}
	if !host.isRemote() {
		// Keep retained links and nested image blocks scoped to the sender, even after a tab switch.
		defer a.bindRenderMarkdownContext(nil, source, &a.MarkdownOpts)()
	}
	opts := host.markdownOptions(a, source)
	markdown.View(text, opts).Style(s.FontWeight(components.WeightRegular))
}

func (a *App) botMessageText(host botHost, m bots.BotMessage) string {
	if _, ok := host.(botQuestionsHost); !ok {
		return m.Text
	}
	st := a.botsStateForHost(host)
	if st != nil {
		if q := st.questions[m.ID]; q != nil {
			msg := Message{LiveQuestions: q.cards}
			return msg.withoutQuestionEcho(m.Text, len(m.Text))
		}
	}
	return m.Text
}

func (q *botQuestions) reply(card *QuestionCardState, answers []agent.QuestionAnswer) bool {
	if card.Submitted || card.Skipped {
		return false
	}
	if !card.ReplyAsMessage {
		return card.Responder.Reply(answers) || !card.Responder.Pending()
	}
	if answers == nil {
		card.Skipped = true
		return true
	}
	text := agent.FormatAsyncReply(card.Questions, answers)
	if strings.TrimSpace(text) == "" {
		return false
	}
	// Queue until the turn finishes so an optional answer cannot interrupt a blocking request.
	if q.send == nil {
		q.queued = append(q.queued, text)
	} else if !q.send(text) {
		return false
	}
	card.Submitted = true
	return true
}

func (a *App) renderBotQuestions(pal components.Palette, host botHost, msgID string) {
	if _, ok := host.(botQuestionsHost); !ok {
		return
	}
	st := a.botsStateForHost(host)
	q := st.questions[msgID]
	if q == nil {
		return
	}
	for _, card := range q.cards {
		reply := func(answers []agent.QuestionAnswer) {
			if q.reply(card, answers) {
				markBotHost(host)
			}
		}
		a.questionForm(pal, "bot-"+msgID, card.ID, nil, card, true, questionActions{
			focus:  func() {},
			submit: func() { reply(card.questionAnswers()) },
			cancel: func() { reply(nil) },
		})
	}
}

// renderBotMessageRow mounts a transcript row for msgID. Assistant messages
// keep their outer column and collapsible worklog toggle ButtonBase mounted
// across streaming deltas so hover highlight and HoverTransition stay stable
// instead of flickering on every thinking/tool/text update.
func (a *App) renderBotMessageRow(pal components.Palette, host botHost, msgID string, lookup func() (*bots.Bot, bots.BotMessage, string, bool)) {
	kindMemo := ui.NewMemo(func() string {
		watchBotHost(host)
		_, m, _, ok := lookup()
		if !ok {
			return "__missing"
		}
		switch m.Kind {
		case bots.MessageKindContextReset, "origin", "blocked", "offer_connect", "offer_create_bot", "user":
			return m.Kind
		default:
			return "assistant"
		}
	})

	ui.DynamicOn(kindMemo.Get, func(kind string) {
		if kind == "__missing" {
			return
		}
		if kind != "assistant" {
			ui.DynamicOn(func() botMsgSnapshot {
				watchBotHost(host)
				curBot, m, _, ok := lookup()
				if !ok {
					return botMsgSnapshot{id: msgID}
				}
				return a.snapshotBotMessage(host, curBot, m)
			}, func(_ botMsgSnapshot) {
				curBot, m, workdir, ok := lookup()
				if !ok || curBot == nil {
					return
				}
				a.renderBotMessage(pal, host, curBot, m, workdir)
			})
			return
		}

		// Keep the assistant row container and worklog toggle mounted outside the
		// per-delta body DynamicOn so streaming updates never recreate the toggle.
		ui.Column().Key("amsg-"+msgID).Group().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.DynamicOn(func() botTriggerSnapshot {
				watchBotHost(host)
				_, m, _, ok := lookup()
				if !ok {
					return botTriggerSnapshot{}
				}
				triggerKind, triggerLabel, _ := m.ResolveTrigger(a.botMessageText(host, m))
				return botTriggerSnapshot{
					locale:       a.sig.locale.Get(),
					triggerKind:  triggerKind,
					triggerLabel: triggerLabel,
					createdAt:    m.CreatedAt.UnixNano(),
				}
			}, func(ts botTriggerSnapshot) {
				_, m, _, ok := lookup()
				if !ok {
					return
				}
				a.renderBotTriggerHeader(pal, "bot", m, ts.triggerKind, ts.triggerLabel)
			})

			a.renderBotWorkStatusReactive(pal, msgID, func() { watchBotHost(host) }, func() (bots.BotMessage, bool) {
				_, m, _, ok := lookup()
				return m, ok
			})

			a.renderBotTimelineGroupsReactive(pal, msgID, func() { watchBotHost(host) }, func() (bots.BotMessage, string, string, string, bool) {
				_, m, workdir, ok := lookup()
				if !ok {
					return bots.BotMessage{}, "", "", "", false
				}
				rawText := a.botMessageText(host, m)
				_, _, bodyText := m.ResolveTrigger(rawText)
				return m, rawText, bodyText, workdir, true
			}, func(groupKey string, isFirst bool) bool {
				st := a.botsStateForHost(host)
				return isBotWorklogGroupExpanded(st.expandedWorklog, msgID, groupKey, isFirst)
			}, func(groupKey string, isFirst bool) {
				st := a.botsStateForHost(host)
				if st.expandedWorklog == nil {
					st.expandedWorklog = map[string]bool{}
				}
				toggleBotWorklogGroupExpanded(st.expandedWorklog, msgID, groupKey, isFirst)
				if st.transcriptHold != nil {
					st.transcriptHold()
				}
				markBotHost(host)
			}, func(prose, workdir string) {
				curBot, _, _, ok := lookup()
				if !ok || curBot == nil {
					return
				}
				a.renderBotMarkdown(host, curBot, workdir, prose)
			})

			ui.DynamicOn(func() botAssistantBodySnapshot {
				watchBotHost(host)
				curBot, m, workdir, ok := lookup()
				if !ok || curBot == nil {
					return botAssistantBodySnapshot{}
				}
				return a.snapshotBotAssistantBody(host, curBot, m, workdir)
			}, func(snap botAssistantBodySnapshot) {
				curBot, m, workdir, ok := lookup()
				if !ok || curBot == nil {
					return
				}
				a.renderBotAssistantTail(pal, host, curBot, m, snap.bodyText, snap.tailText, workdir)
			})
		})
	})
}

func (a *App) renderBotAssistantTail(pal components.Palette, host botHost, b *bots.Bot, m bots.BotMessage, fullBodyText, tailText, workdir string) {
	if strings.TrimSpace(tailText) != "" {
		if m.Failed {
			ui.Text(tailText).Selectable().Style(s.FontSize(13), s.TextColor(pal.Danger))
		} else {
			a.renderBotMarkdown(host, b, workdir, tailText)
		}
	}
	a.renderBotQuestions(pal, host, m.ID)
	if !m.Streaming && strings.TrimSpace(fullBodyText) != "" {
		a.renderBotMessageCopyAction(pal, "bot-msg-"+m.ID, fullBodyText, false)
	}
	if m.WorkerRef != "" {
		_, canMove := host.(botMoveWorkerHost)
		for _, wk := range b.Workers {
			if wk.ID != m.WorkerRef {
				continue
			}
			w := wk
			components.Card(pal).Style(s.Padding(10, 14)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1)).Children(func() {
							ui.Icon(icons.branch).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
							ui.Text("Worker · "+w.ID).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						})
						ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
							if canMove {
								components.GhostButton(pal, a.t("bots.moveShort"), nil, pal.TextSecondary, false).Key("wkcard-move-" + m.ID + "-" + w.ID).OnClick(func() {
									a.openMoveWorktreeModal(b.ID, w.ID)
								})
							}
							components.SecondaryButton(pal, a.t("bots.stepIn"), nil).Key("wkcard-step-" + m.ID + "-" + w.ID).OnClick(func() {
								a.openBotWorker(b.ID, w.ID)
							})
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(w.RepoName+" · "+w.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
						ui.Text(fmt.Sprintf("+%d -%d", w.Added, w.Removed)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.Success), s.NoShrink(true))
					})
				})
			})
			break
		}
	}
	if m.ItemRef != "" {
		for _, item := range b.Items {
			if item.ID == m.ItemRef {
				a.renderInlineBotItemCard(pal, host, b, item)
				break
			}
		}
	}
}

func (a *App) renderBotContextResetDivider(pal components.Palette, keyPrefix string, m bots.BotMessage) {
	ui.Row().Key(keyPrefix+"ctx-reset-"+m.ID).Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(6, 0),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.Height(1), s.Background(pal.BorderSubtle))
		ui.Row().Style(
			s.Align(s.Center), s.Gap(5), s.Padding(3, 10),
			s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted),
			s.BorderWidth(1), s.BorderColor(pal.BorderSubtle), s.NoShrink(true),
		).Children(func() {
			ui.Icon(icons.refresh).Style(s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
			ui.Text(a.t("bots.contextResetDivider")).Style(
				s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true),
			)
			if !m.CreatedAt.IsZero() {
				ui.Text("·").Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
				ui.Text(m.CreatedAt.Local().Format("15:04")).Style(
					s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true),
				)
			}
		})
		ui.Box().Style(s.Grow(1), s.Height(1), s.Background(pal.BorderSubtle))
	})
}
func (a *App) renderBotMessage(pal components.Palette, host botHost, b *bots.Bot, m bots.BotMessage, workdir string) {
	switch m.Kind {
	case bots.MessageKindContextReset:
		a.renderBotContextResetDivider(pal, "bot-", m)
	case "origin":
		components.Inset(pal).Style(s.Padding(8, 12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					components.Badge(pal.Surface, pal.Text, m.Channel)
					ui.Text(fmt.Sprintf("%s · %s", m.Sender, m.AuthStatus)).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
				})
			})
		})
	case "blocked":
		ui.Row().Key("blk-"+m.ID).Style(
			s.Width(s.Fill), s.Padding(10, 14), s.Radius(14), s.Background(pal.DangerBg),
			s.BorderWidth(1), s.BorderColor(pal.Danger), s.Gap(8), s.Align(s.Start),
		).Children(func() {
			ui.Icon(icons.shield).Style(s.FontSize(14), s.TextColor(pal.Danger), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(a.t("bots.blockedTitle")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Danger))
				if !m.CanApproveSender() {
					ui.Text(m.Text).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
					return
				}
				ui.Text(a.botConnectorName(m.ConnectorKind)+" · "+m.SenderID).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
				if _, ok := bots.CheckSender(b, string(m.ConnectorKind), m.SenderID, m.Sender); ok {
					ui.Text(a.t("bots.senderAllowed")).Style(s.FontSize(12), s.TextColor(pal.Success))
				} else {
					components.SecondaryButton(pal, a.t("bots.allowSender"), nil).Key("allow-" + b.ID + "-" + m.ID).OnClick(func() {
						host.allowBlockedSender(b.ID, m.ID, string(m.ConnectorKind), m.SenderID, m.Sender, nil)
					})
				}
			})
		})
	case "offer_connect":
		if _, ok := host.(botInlineOffersHost); ok {
			a.renderInlineOfferConnectCard(pal, b, m)
		}
	case "offer_create_bot":
		if _, ok := host.(botInlineOffersHost); ok {
			a.renderInlineCreateBotOfferCard(pal, b, m)
		}
	case "user":
		ui.Column().Key("umsg-"+m.ID).Group().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(4)).Children(func() {
			if m.Sender != "" {
				ui.Text(a.botSenderLabel(m.Sender)).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			}
			if len(m.Attachments) > 0 {
				ui.Row().Style(s.MaxWidth(s.Percent(82)), s.Justify(s.End)).Children(func() {
					a.renderAttachmentStrip(pal, "umsg-att-"+m.ID, botAttachmentsFromPaths(m.Attachments), false, nil)
				})
			}
			if strings.TrimSpace(m.Text) != "" {
				ui.Box().Style(
					s.MaxWidth(s.Percent(82)), s.Padding(10, 14), s.Radius(18),
					s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
				).Children(func() {
					ui.Text(m.Text).Selectable().Style(s.FontSize(13), s.TextColor(pal.Text))
				})
				a.renderBotMessageCopyAction(pal, "bot-user-"+m.ID, m.Text, true)
			}
		})
	default:
		ui.Column().Key("amsg-"+m.ID).Group().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			rawText := a.botMessageText(host, m)
			triggerKind, triggerLabel, bodyText := m.ResolveTrigger(rawText)
			a.renderBotTriggerHeader(pal, "bot", m, triggerKind, triggerLabel)
			st := a.botsStateForHost(host)
			if st.expandedWorklog == nil {
				st.expandedWorklog = map[string]bool{}
			}
			tailText := a.renderBotTimelineStatic(pal, m, rawText, bodyText, workdir, st.expandedWorklog, func() {
				if st.transcriptHold != nil {
					st.transcriptHold()
				}
				markBotHost(host)
			}, func(prose string) {
				a.renderBotMarkdown(host, b, workdir, prose)
			})
			a.renderBotAssistantTail(pal, host, b, m, bodyText, tailText, workdir)
		})
	}
}

func (a *App) renderInlineOfferConnectCard(pal components.Palette, b *bots.Bot, m bots.BotMessage) {
	st := a.ensureBotsState()
	mgr := a.ensureBotsManager()
	kind := m.OfferKind()
	var meta bots.ConnectorMeta
	hasMeta := false
	for _, item := range bots.ConnectorCatalog() {
		if item.Kind == kind {
			meta = item
			hasMeta = true
			break
		}
	}
	appName := a.t("bots.offerConnect")
	if kind != "" {
		appName = a.botConnectorName(kind)
	}

	isConnected := mgr != nil && mgr.Connectors().Connected(b, kind)
	isDismissed := !isConnected && m.OfferStatus == "dismissed"
	hasShared := !isConnected && mgr != nil && kind != "" && mgr.HasReusableConnector(kind)
	isBusy := st.offerBusyMsgID == m.ID

	// Compact collapsed row once user clicked "Not now".
	if isDismissed {
		components.Inset(pal).Key("offer-card-"+m.ID).Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
					if kind != "" {
						renderBotAppIcon(pal, kind, 20)
					}
					ui.Text(a.tf("bots.offer.dismissedLabel", map[string]any{"name": appName})).Style(
						s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true),
					)
				})
				components.GhostButton(pal, a.t("bots.offer.reconnect"), nil, pal.TextSecondary, false).Key("offer-reopen-" + m.ID).OnClick(func() {
					if mgr != nil && b != nil {
						_ = mgr.UpdateOfferConnectStatus(b.ID, st.activeChat, m.ID, "pending")
					}
				})
			})
		})
		return
	}

	primaryDesc := strings.TrimSpace(m.Text)
	if primaryDesc == "" && hasMeta {
		primaryDesc = a.botConnectorDesc(meta.Kind, meta.Desc)
	}
	secondaryHint := ""
	switch {
	case hasShared && meta.AuthMode != bots.ConnectorAuthNone:
		secondaryHint = a.t("bots.offer.hintShared")
	case meta.AuthMode == bots.ConnectorAuthLocalCLI:
		secondaryHint = a.t("bots.offer.hintLocalCLI")
	case meta.AuthMode == bots.ConnectorAuthOAuth:
		secondaryHint = a.t("bots.offer.hintLocalOAuth")
	case meta.AuthMode == bots.ConnectorAuthNone:
		secondaryHint = a.t("bots.offer.hintZeroAuth")
	default:
		secondaryHint = a.t("bots.offer.hintManual")
	}

	openDrawerForKind := func() {
		a.openAddConnectorModal()
		if kind != "" && hasMeta {
			a.prepareConnectorForm(st, b, meta, "")
		}
	}

	triggerConnect := func() {
		if mgr == nil || b == nil || kind == "" || !hasMeta {
			a.openAddConnectorModal()
			return
		}
		// 1. Reuse existing host-level credentials in 1 click.
		if hasShared {
			if _, err := mgr.AttachSharedConnector(b.ID, kind); err == nil {
				a.showToast(a.tf("bots.apps.reusedToast", map[string]any{"kind": appName}))
				a.markBots()
				return
			}
		}
		// 2. Zero-auth MCP (e.g. Context7): connect immediately in 1 click.
		if meta.AuthMode == bots.ConnectorAuthNone && meta.DefaultMCPURL != "" {
			_, _ = mgr.ConfigureConnector(b.ID, bots.ConnectorConfig{
				Kind:     kind,
				Enabled:  true,
				Target:   meta.DefaultMCPURL,
				Settings: map[string]string{"url": meta.DefaultMCPURL, "auth": "none"},
			}, "")
			a.showToast(a.tf("bots.toastConnectorEnabled", map[string]any{"kind": appName}))
			a.markBots()
			return
		}
		// 3. Local CLI auth (GitHub `gh auth token`): import directly off UI thread.
		if meta.AuthMode == bots.ConnectorAuthLocalCLI {
			if st.offerAuthCancel != nil {
				st.offerAuthCancel()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			st.offerAuthCancel = cancel
			st.offerBusyMsgID = m.ID
			botID := b.ID
			a.markBots()
			go func() {
				defer cancel()
				_, err := mgr.ConnectLocalCLIConnector(ctx, botID, kind, meta.DefaultMCPURL, nil)
				a.postOnUI(func() {
					if st.offerBusyMsgID == m.ID {
						st.offerBusyMsgID = ""
						st.offerAuthCancel = nil
					}
					if err != nil {
						a.showToast(a.tf("bots.apps.localCLIFailed", map[string]any{"err": err.Error()}))
						openDrawerForKind()
					} else {
						a.showToast(a.tf("bots.apps.oauthDone", map[string]any{"kind": appName}))
					}
					a.markBots()
				})
			}()
			return
		}
		// 4. Local OAuth 2.1 + PKCE: start browser login directly from the inline card.
		if meta.AuthMode == bots.ConnectorAuthOAuth && meta.DefaultMCPURL != "" {
			if st.offerAuthCancel != nil {
				st.offerAuthCancel()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			st.offerAuthCancel = cancel
			st.offerBusyMsgID = m.ID
			botID := b.ID
			a.markBots()
			go func() {
				defer cancel()
				_, err := mgr.AuthorizeMCPConnector(ctx, botID, kind, meta.DefaultMCPURL, "", nil, nil)
				a.postOnUI(func() {
					if st.offerBusyMsgID == m.ID {
						st.offerBusyMsgID = ""
						st.offerAuthCancel = nil
					}
					if err != nil {
						if !errors.Is(err, context.Canceled) {
							a.showToast(a.tf("bots.apps.oauthFailed", map[string]any{"err": err.Error()}))
						}
					} else {
						a.showToast(a.tf("bots.apps.oauthDone", map[string]any{"kind": appName}))
					}
					a.markBots()
				})
			}()
			return
		}
		// 5. Native / manual-token connectors: open connector modal pre-selected to this app.
		openDrawerForKind()
	}

	components.Card(pal).Key("offer-card-"+m.ID).Style(s.Width(s.Fill), s.Radius(14), s.Padding(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			// Upper body: brand icon + "Connect service" header + service name + description + local hint
			ui.Row().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.Align(s.Start)).Children(func() {
				if kind != "" {
					renderBotAppIcon(pal, kind, 36)
				} else {
					ui.Box().Style(
						s.Width(36), s.Height(36), s.Radius(10), s.Background(pal.SurfaceMuted),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Icon(icons.sparkles).Style(s.FontSize(16), s.TextColor(pal.TextSecondary))
					})
				}
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(a.t("bots.offer.header")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						if hasShared && meta.AuthMode != bots.ConnectorAuthNone {
							components.Badge(pal.SuccessBg, pal.Success, a.t("bots.apps.savedBadge"))
						}
					})
					ui.Text(appName).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					if primaryDesc != "" {
						ui.Text(primaryDesc).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
					}
					if secondaryHint != "" && !isConnected {
						ui.Text(secondaryHint).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
					}
				})
			})

			// Footer action bar (Orca-style separated footer with "Not now" + Primary "Connect <App>")
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(10, 16), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center), s.Justify(s.End), s.Gap(8),
			).Children(func() {
				switch {
				case isConnected:
					ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
						ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
						ui.Text(a.tf("bots.offer.connectedLabel", map[string]any{"name": appName})).Style(
							s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success),
						)
					})
				case isBusy:
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
							ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
							ui.Text(a.t("bots.apps.oauthWaiting")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
						})
						components.GhostButton(pal, a.t("bots.apps.oauthCancel"), nil, pal.Danger, false).Key("offer-cancel-" + m.ID).OnClick(func() {
							if st.offerAuthCancel != nil {
								st.offerAuthCancel()
								st.offerAuthCancel = nil
							}
							st.offerBusyMsgID = ""
							a.markBots()
						})
					})
				default:
					components.SecondaryButton(pal, a.t("bots.offer.notNow"), nil).Key("offer-dismiss-" + m.ID).OnClick(func() {
						if mgr != nil && b != nil {
							_ = mgr.UpdateOfferConnectStatus(b.ID, st.activeChat, m.ID, "dismissed")
						}
					})
					connectLbl := a.tf("bots.offer.connectBtn", map[string]any{"name": appName})
					components.PrimaryButton(pal, connectLbl, nil).Key("offer-connect-" + m.ID).OnClick(triggerConnect)
				}
			})
		})
	})
}

func formatWorklogDuration(ms int64) string {
	if ms < 1000 {
		return "<1s"
	}
	secs := int(ms / 1000)
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	rem := secs % 60
	if rem == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dm %ds", mins, rem)
}

func isHookTelemetryTool(label string) bool {
	low := strings.ToLower(strings.TrimSpace(label))
	return strings.HasPrefix(low, "sessionstart") ||
		strings.HasPrefix(low, "userpromptsubmit") ||
		strings.HasPrefix(low, "posttooluse") ||
		strings.HasPrefix(low, "pretooluse") ||
		strings.HasPrefix(low, "stop ·")
}

func botToolLabelRedundantWithCommand(label, cmd string) bool {
	label = strings.TrimSpace(label)
	cmd = strings.TrimSpace(cmd)
	if label == "" || cmd == "" {
		return false
	}
	unwrapped := strings.TrimSpace(agent.UnwrapShellCommand(cmd))
	if strings.EqualFold(label, cmd) || strings.EqualFold(label, unwrapped) {
		return true
	}
	if prefix, ok := strings.CutSuffix(label, "…"); ok && prefix != "" {
		return strings.HasPrefix(cmd, prefix) || strings.HasPrefix(unwrapped, prefix)
	}
	return false
}

func formatBotToolDisplay(label, cmd string) string {
	label = strings.TrimSpace(label)
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return label
	}
	if label == "" || botToolLabelRedundantWithCommand(label, cmd) {
		return truncateRunes(agent.UnwrapShellCommand(cmd), 48)
	}
	return label + ": " + truncateRunes(cmd, 48)
}

func renderBotWorklogBottomCollapse[V ui.StringValue](pal components.Palette, msgID string, label V, onToggle func()) {
	ui.Column().Key("worklog-footer-"+msgID).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Start), s.Align(s.Center)).Children(func() {
			btn := ui.ButtonBase().Key("worklog-collapse-bottom-"+msgID).Label(label).Style(
				s.Padding(3, 8, 3, 2), s.Radius(7), s.Align(s.Center), s.Gap(5),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
			).OnClick(func() {
				if onToggle != nil {
					onToggle()
				}
			})
			btn.Children(func() {
				ui.Icon(icons.chevronUp).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
				ui.Text(label).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
		})
	})
}

func (a *App) renderInlineCreateBotOfferCard(pal components.Palette, b *bots.Bot, m bots.BotMessage) {
	st := a.ensureBotsState()
	mgr := a.ensureBotsManager()
	if m.CreateBotOffer == nil {
		return
	}
	offer := m.CreateBotOffer
	botName := strings.TrimSpace(offer.Name)
	if botName == "" {
		botName = a.t("bots.createOffer.defaultName")
	}
	isCreated := m.OfferStatus == "created" || strings.TrimSpace(offer.CreatedBotID) != ""
	isDismissed := !isCreated && m.OfferStatus == "dismissed"

	if isDismissed {
		components.Inset(pal).Key("create-offer-card-"+m.ID).Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
					a.renderBotAvatar(pal, offer.Avatar, 20, nil)
					ui.Text(a.tf("bots.createOffer.dismissedLabel", map[string]any{"name": botName})).Style(
						s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true),
					)
				})
				components.GhostButton(pal, a.t("bots.offer.reconnect"), nil, pal.TextSecondary, false).Key("create-offer-reopen-" + m.ID).OnClick(func() {
					if mgr != nil && b != nil {
						_ = mgr.UpdateOfferConnectStatus(b.ID, st.activeChat, m.ID, "pending")
					}
				})
			})
		})
		return
	}

	components.Card(pal).Key("create-offer-card-"+m.ID).Style(s.Width(s.Fill), s.Radius(14), s.Padding(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.Align(s.Start)).Children(func() {
				a.renderBotAvatar(pal, offer.Avatar, 36, nil)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(a.t("bots.createOffer.header")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						if strings.TrimSpace(offer.Provider) != "" {
							components.Badge(pal.SurfaceMuted, pal.TextSecondary, offer.Provider)
						}
					})
					ui.Text(botName).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					if strings.TrimSpace(offer.Purpose) != "" {
						ui.Text(offer.Purpose).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
					}
					if len(offer.AllowedRepos) > 0 {
						ui.Text(a.tf("bots.createOffer.reposHint", map[string]any{"repos": strings.Join(offer.AllowedRepos, ", ")})).Style(
							s.FontSize(11), s.TextColor(pal.TextSecondary),
						)
					}
				})
			})

			ui.Row().Style(
				s.Width(s.Fill), s.Padding(10, 16), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center), s.Justify(s.End), s.Gap(8),
			).Children(func() {
				if isCreated {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
							ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
							ui.Text(a.tf("bots.createOffer.createdLabel", map[string]any{"name": botName})).Style(
								s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success),
							)
						})
						if strings.TrimSpace(offer.CreatedBotID) != "" {
							targetID := offer.CreatedBotID
							components.SecondaryButton(pal, a.t("bots.createOffer.openBtn"), icons.arrowRight).Key("create-offer-open-" + m.ID).OnClick(func() {
								a.openBotChat(targetID, "")
							})
						}
					})
				} else {
					components.SecondaryButton(pal, a.t("bots.offer.notNow"), nil).Key("create-offer-dismiss-" + m.ID).OnClick(func() {
						if mgr != nil && b != nil {
							_ = mgr.UpdateOfferConnectStatus(b.ID, st.activeChat, m.ID, "dismissed")
						}
					})
					components.PrimaryButton(pal, a.tf("bots.createOffer.createBtn", map[string]any{"name": botName}), icons.plus).Key("create-offer-accept-" + m.ID).OnClick(func() {
						if mgr == nil || b == nil {
							return
						}
						created, err := mgr.AcceptCreateBotOffer(b.ID, st.activeChat, m.ID, "Owner")
						if err != nil {
							a.showToast(err.Error())
							return
						}
						a.showToast(a.tf("bots.toastCreated", map[string]any{"name": created.Name}))
						a.markBots()
					})
				}
			})
		})
	})
}

// renderBotTriggerHeader draws a calm metadata pill + hairline divider above
// automated (scheduled/event) and Look-around assistant turns so consecutive
// background runs stay visually separated and localized without raw Markdown tags.
func (a *App) renderBotTriggerHeader(pal components.Palette, keyPrefix string, m bots.BotMessage, triggerKind, triggerLabel string) {
	if triggerKind == "" {
		return
	}
	var icon *ui.SVG
	label := strings.TrimSpace(triggerLabel)
	switch triggerKind {
	case bots.TriggerLookAround:
		icon = icons.refresh
		if label == "" {
			label = a.t("bots.trigger.lookAround")
		}
	default:
		icon = icons.schedule
		if label == "" {
			label = a.t("bots.trigger.automation")
		}
	}
	stamp := ""
	if !m.CreatedAt.IsZero() {
		stamp = quotaLocalTime(m.CreatedAt)
	}
	ui.Box().Key(keyPrefix+"-trig-"+m.ID).Style(s.Width(s.Fill), s.Padding(4, 0, 0, 0)).Children(func() {
		components.LabelledDivider(pal, "", icon, label, stamp)
	})
}

func (a *App) renderBotMessageCopyAction(pal components.Palette, copyKey, text string, isUser bool) {
	if strings.TrimSpace(text) == "" {
		return
	}
	c := ui.Current()
	// Subscribing to chatRev (bumped by markCopied) updates only the Copy -> Copied
	// morph without bumping botsRev or disturbing active text selection/scroll.
	ui.Dynamic(func() {
		_ = a.sig.chatRev.Get()
		_ = a.sig.locale.Get()
		copied := a.isCopied(copyKey)
		if isUser {
			ui.Row().Key("act-"+copyKey).Style(
				s.Padding(2, 0, 0, 0), s.Gap(2), s.Align(s.Center), s.NoShrink(true),
				s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1)), components.HoverTransition,
			).Children(func() {
				icon, label := icons.copyIcon, a.t("chat.copyMessage")
				if copied {
					icon, label = icons.check, a.t("common.copied")
				}
				components.IconButton(pal, label, icon, false).Key("copy-" + copyKey).OnClick(func() {
					c.WriteClipboard(text)
					a.markCopied(copyKey)
				})
			})
			return
		}
		ui.Row().Key("act-"+copyKey).Style(
			s.Gap(4), s.Align(s.Center), s.Opacity(0.48),
			s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1)), components.HoverTransition,
		).Children(func() {
			attrs := []s.Attr{
				s.Padding(3, 7), s.Radius(7), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer),
				components.HoverTransition, components.PressScale(0.96),
			}
			if copied {
				attrs = append(attrs, s.Background(pal.SuccessBg))
			} else {
				attrs = append(attrs, s.Hover(s.Background(pal.SurfaceHover)))
			}
			btn := ui.ButtonBase().Key("copy-" + copyKey).Style(attrs...).Label(a.t("chat.copyResponse"))
			btn.Children(func() {
				ic, fg, lbl := icons.copyIcon, pal.TextMuted, a.t("chat.copyResponse")
				if copied {
					ic, fg, lbl = icons.check, pal.Success, a.t("common.copied")
				}
				ui.Icon(ic).Style(s.FontSize(11), s.TextColor(fg)).ContentTransition(ui.ContentTransition{})
				ui.Text(lbl).Style(s.FontSize(11), s.TextColor(fg), s.SingleLine(true))
			})
			btn.OnClick(func() {
				c.WriteClipboard(text)
				a.markCopied(copyKey)
			})
		})
	})
}

func (a *App) renderInlineBotItemCard(pal components.Palette, host botHost, b *bots.Bot, it bots.BotItem) {
	if it.Resolved != "" || it.Status == bots.ItemClosed {
		components.Inset(pal).Style(s.Padding(8, 12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Text(fmt.Sprintf("#%d %s", it.Num, it.Title)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
				ui.Text(a.tf("bots.resolvedWith", map[string]any{"answer": it.Resolved})).Style(s.FontSize(11), s.TextColor(pal.Success), s.NoShrink(true))
			})
		})
		return
	}
	st := a.botsStateForHost(host)
	components.Card(pal).Style(s.Padding(12, 14)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				components.Badge(pal.WarningBg, pal.Warning, a.tf("bots.needsYouNum", map[string]any{"num": it.Num}))
				ui.Text(it.Title).Selectable().Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
			})
			if it.Detail != "" {
				components.Inset(pal).Style(s.Padding(7, 10)).Children(func() {
					ui.Text(it.Detail).Selectable().Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary))
				})
			}
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for idx, sug := range it.Suggestions {
					choice := sug
					key := fmt.Sprintf("inline-item-%s-%d", it.ID, idx)
					if idx == 0 {
						components.PrimaryButton(pal, choice, nil).Key(key).OnClick(func() {
							host.resolveItem(b.ID, it.ID, choice, nil)
						})
					} else {
						components.SecondaryButton(pal, choice, nil).Key(key).OnClick(func() {
							host.resolveItem(b.ID, it.ID, choice, nil)
						})
					}
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				components.TextField(pal, "inline-custom-"+it.ID, st.customDecision, a.t("bots.customDecisionPlaceholder")).Style(s.Grow(1))
				components.SecondaryButton(pal, a.t("bots.reply"), nil).Key("inline-custom-send-" + it.ID).OnClick(func() {
					ans := strings.TrimSpace(st.customDecision.Peek())
					if ans == "" {
						return
					}
					st.customDecision.Set("")
					host.resolveItem(b.ID, it.ID, ans, nil)
				})
			})
		})
	})
}

func (a *App) renderBotWorkerStage(pal components.Palette, host botHost, b *bots.Bot, w *bots.BotWorker) {
	st := a.botsStateForHost(host)
	_, canMove := host.(botMoveWorkerHost)
	botID, workerID := b.ID, w.ID
	scrollKey := "wk:" + botID + ":" + workerID

	lookupWorker := func() (*bots.Bot, *bots.BotWorker) {
		curBot := host.botByID(botID)
		if curBot == nil {
			return nil, nil
		}
		for i := range curBot.Workers {
			if curBot.Workers[i].ID == workerID {
				return curBot, &curBot.Workers[i]
			}
		}
		return curBot, nil
	}

	ui.Dynamic(func() {
		watchBotHost(host)
		curBot, curWk := lookupWorker()
		if curBot == nil || curWk == nil {
			return
		}
		ownerChatTitle := a.t("bots.homeChatTitle")
		for _, ch := range curBot.Chats {
			if ch.ID == curWk.ChatID {
				ownerChatTitle = a.botChatTitleLabel(ch.Title)
				break
			}
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.Padding(0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
				components.GhostButton(pal, "← "+ownerChatTitle, nil, pal.TextSecondary, false).Key("wk-back-chat").OnClick(func() {
					a.openBotChatOnHost(host, curBot.ID, curWk.ChatID)
				})
				ui.Text(curWk.Title).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				components.Badge(pal.SurfaceMuted, pal.TextSecondary, curWk.RepoName+" · "+curWk.Branch)
				if canMove {
					components.SecondaryButton(pal, a.t("bots.moveToChat"), nil).Key("wk-hdr-move").OnClick(func() {
						a.openMoveWorktreeModal(curBot.ID, curWk.ID)
					})
				}
			})
		})
	})

	const workerHdrID = "__worker_header__"
	a.renderBotTranscriptList(pal, host, scrollKey, func() []string {
		watchBotHost(host)
		_, curWk := lookupWorker()
		if curWk == nil {
			return nil
		}
		ids := make([]string, 0, 1+len(curWk.Messages))
		ids = append(ids, workerHdrID)
		for _, wm := range curWk.Messages {
			ids = append(ids, wm.ID)
		}
		return ids
	}, func(rowID string) {
		if rowID == workerHdrID {
			ui.Dynamic(func() {
				watchBotHost(host)
				curBot, curWk := lookupWorker()
				if curBot == nil || curWk == nil {
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					components.Inset(pal).Style(s.Padding(9, 12)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							ui.Text(a.tf("bots.workerBanner", map[string]any{"bot": curBot.Name, "branch": curWk.Branch})).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
							ui.Text(curWk.AgentLabel).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted))
						})
					})
					if curWk.Summary != "" {
						ui.Text(curWk.Summary).Selectable().Style(s.FontSize(13), s.TextColor(pal.Text))
					}
				})
			})
			return
		}
		a.renderBotMessageRow(pal, host, rowID, func() (*bots.Bot, bots.BotMessage, string, bool) {
			curBot, curWk := lookupWorker()
			if curBot == nil || curWk == nil {
				return nil, bots.BotMessage{}, "", false
			}
			for _, wm := range curWk.Messages {
				if wm.ID == rowID {
					return curBot, wm, curWk.WorktreePath, true
				}
			}
			return nil, bots.BotMessage{}, "", false
		})
	})

	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
			components.ComposerSurface(pal).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					area := ui.TextAreaBase(st.composerDraft)
					area.
						Placeholder(a.tf("bots.workerPlaceholder", map[string]any{"id": workerID})).
						Lines(2, 5).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key != ui.KeyEnter {
								return false
							}
							if k.Mods == ui.Cmd {
								selStart, selEnd := area.TextSelection()
								area.ReplaceText(selStart, selEnd, "\n")
								return true
							}
							if k.Mods != 0 {
								return false
							}
							a.sendBotWorkerPrompt(botID, workerID)
							return true
						}).
						Key("bots-wk-composer").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))
					ui.Dynamic(func() {
						watchBotHost(host)
						curBot, curWk := lookupWorker()
						if curBot == nil || curWk == nil {
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
								ui.Icon(icons.branch).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
								ui.Text(curWk.RepoName+"/"+curWk.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
								ui.Text("· "+a.botPermissionLabel(curBot.PermissionMode)).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
							})
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								wkRunKey := a.botRunKey(botViewWorker, workerID)
								if host.isRunActive(wkRunKey) {
									components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).Key("bots-wk-stop").OnClick(func() {
										host.cancelWorker(botID, workerID)
									})
								} else {
									components.Keycap(pal, "↵", false)
									components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("bots-wk-send").OnClick(func() {
										a.sendBotWorkerPrompt(botID, workerID)
									})
								}
							})
						})
					})
				})
			})
		})
	})
}

func (a *App) renderBotGroupStage(pal components.Palette, host botHost, g *bots.BotGroup) {
	st := a.botsStateForHost(host)
	_, canMention := host.(botMentionHost)
	modeHost, canEditMode := host.(botGroupModeEditHost)
	groupID := g.ID
	scrollKey := "grp:" + groupID

	lookupGroup := func() (*bots.BotGroup, []*bots.Bot) {
		cur := host.groupByID(groupID)
		if cur == nil {
			return nil, nil
		}
		var mems []*bots.Bot
		for _, mid := range cur.MemberBotIDs {
			if mb := host.botByID(mid); mb != nil {
				mems = append(mems, mb)
			}
		}
		return cur, mems
	}

	ui.Dynamic(func() {
		watchBotHost(host)
		curGrp, _ := lookupGroup()
		if curGrp == nil {
			return
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.Padding(0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text("# "+curGrp.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.tf("bots.groupMembers", map[string]any{"count": len(curGrp.MemberBotIDs)}))
			})
			modeLabel := a.t("bots.groupModeMention")
			if curGrp.ReplyMode != "" && curGrp.ReplyMode != "mention" {
				modeLabel = a.t("bots.groupModeCoordinator")
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				if canEditMode {
					components.SecondaryButton(pal, modeLabel, nil).Key("grp-mode-" + curGrp.ID).OnClick(func() {
						next := "mention"
						if curGrp.ReplyMode == "mention" && len(curGrp.MemberBotIDs) > 0 {
							next = curGrp.MemberBotIDs[0]
						}
						if err := modeHost.setGroupReplyMode(curGrp.ID, next); err != nil {
							a.showToast(err.Error())
						}
						markBotHost(host)
					})
				} else {
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, modeLabel)
				}
				components.GhostButton(pal, a.t("bots.deleteGroup"), icons.trash, pal.Danger, false).Key("grp-delete-" + curGrp.ID).OnClick(func() {
					a.openDeleteGroupConfirm(curGrp)
				})
			})
		})
	})

	a.renderBotTranscriptList(pal, host, scrollKey, func() []string {
		watchBotHost(host)
		curGrp, _ := lookupGroup()
		if curGrp == nil {
			return nil
		}
		ids := make([]string, len(curGrp.Messages))
		for i, m := range curGrp.Messages {
			ids[i] = m.ID
		}
		return ids
	}, func(msgID string) {
		ui.DynamicOn(func() botMsgSnapshot {
			watchBotHost(host)
			curGrp, _ := lookupGroup()
			if curGrp == nil {
				return botMsgSnapshot{id: msgID}
			}
			for _, m := range curGrp.Messages {
				if m.ID == msgID {
					return a.snapshotBotMessage(host, host.botByID(m.BotID), m)
				}
			}
			return botMsgSnapshot{id: msgID}
		}, func(_ botMsgSnapshot) {
			curGrp, _ := lookupGroup()
			if curGrp == nil {
				return
			}
			for _, m := range curGrp.Messages {
				if m.ID != msgID {
					continue
				}
				if m.Kind == "user" {
					a.renderBotMessage(pal, host, &bots.Bot{}, m, "")
					return
				}
				mb := host.botByID(m.BotID)
				speakerName := m.BotID
				speakerProv := ""
				speakerAvatar := "whale"
				if mb != nil {
					speakerName = mb.Name
					speakerProv = mb.Provider
					speakerAvatar = mb.Avatar
				}
				ui.Column().Key("gmsg-"+m.ID).Group().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Start)).Children(func() {
						ui.ButtonBase().Key("gmsg-spk-"+m.ID).Label("@"+speakerName).Style(
							s.Align(s.Center), s.Justify(s.Start), s.Gap(7), s.Cursor(s.CursorPointer), s.Padding(2, 6, 2, 2), s.Radius(8),
							s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
						).OnClick(func() {
							a.appendBotMentionToken(st, speakerName)
						}).Children(func() {
							a.renderBotAvatar(pal, speakerAvatar, 20, nil)
							ui.Text(speakerName).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
							if speakerProv != "" {
								components.Badge(pal.SurfaceMuted, pal.TextMuted, speakerProv)
							}
						})
					})
					m.Text = a.botMessageText(host, m)
					if m.Streaming && st.questions[m.ID] == nil && strings.TrimSpace(m.Text) == "" {
						ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(0, 0, 0, 27)).Children(func() {
							ui.Spinner().Style(s.FontSize(11), s.TextColor(pal.TextMuted))
							ui.Text(a.t("status.running")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
					} else if strings.TrimSpace(m.Text) != "" {
						ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 27), s.Gap(6)).Children(func() {
							if m.Failed {
								ui.Text(m.Text).Selectable().Style(s.FontSize(13), s.TextColor(pal.Danger))
							} else {
								a.renderBotMarkdown(host, mb, "", m.Text)
							}
							if !m.Streaming {
								a.renderBotMessageCopyAction(pal, "bot-grp-"+m.ID, m.Text, false)
							}
						})
					}
					a.renderBotQuestions(pal, host, m.ID)
					if mb != nil && m.ItemRef != "" {
						for _, item := range mb.Items {
							if item.ID == m.ItemRef {
								ui.Box().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 27)).Children(func() {
									a.renderInlineBotItemCard(pal, host, mb, item)
								})
								break
							}
						}
					}
				})
				return
			}
		})
	})

	// Pinned Group Composer + optional above-composer @mention autocomplete popup
	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(740), s.Gap(8)).Children(func() {
			if canMention {
				ui.Dynamic(func() {
					watchBotHost(host)
					curGrp, mems := lookupGroup()
					if curGrp == nil {
						return
					}
					a.renderBotGroupMentionMenu(pal, host, st, curGrp, mems)
				})
			}

			components.ComposerSurface(pal).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					area := ui.TextAreaBase(st.composerDraft)
					area.
						Placeholder(a.tf("bots.groupPlaceholder", map[string]any{"name": g.Name})).
						Lines(2, 5).
						OnTextKey(func(k ui.TextKey) bool {
							if canMention {
								_, mems := lookupGroup()
								if a.handleBotMentionKey(st, mems, k) {
									return true
								}
							}
							if k.Key != ui.KeyEnter {
								return false
							}
							if k.Mods == ui.Cmd {
								selStart, selEnd := area.TextSelection()
								area.ReplaceText(selStart, selEnd, "\n")
								return true
							}
							if k.Mods != 0 {
								return false
							}
							st.mentionForceOpen = false
							a.sendBotGroupPrompt(groupID)
							return true
						}).
						Key("bots-grp-composer").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						if canMention {
							ui.Dynamic(func() {
								draft := st.composerDraft.Get()
								watchBotHost(host)
								curGrp, mems := lookupGroup()
								if curGrp == nil {
									return
								}
								mentioned, isAll := bots.ExtractMentionedBots(mems, draft)
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.Grow(1), s.MinWidth(0)).Children(func() {
									components.GhostButton(pal, "@ "+a.t("bots.mentionTrigger"), nil, pal.TextSecondary, st.mentionForceOpen).
										Key("grp-at-trigger-" + curGrp.ID).
										OnClick(func() {
											st.mentionForceOpen = !st.mentionForceOpen
											st.mentionDismissed = false
											st.mentionSel.Set(0)
											markBotHost(host)
										})
									if isAll {
										components.RemovableChip(pal, "grp-chip-all", "@"+a.t("bots.mentionAll"), icons.closeX).OnClick(func() {
											a.removeBotMentionToken(st, "all")
											a.removeBotMentionToken(st, a.t("bots.mentionAll"))
										})
									} else if len(mentioned) > 0 {
										for _, mb := range mentioned {
											targetName := mb.Name
											targetSlug := mb.Slug
											chip := ui.ButtonBase().Key("grp-chip-"+mb.ID).Label("@"+targetName).Style(
												s.Padding(3, 8, 3, 5), s.Radius(components.RadiusPill),
												s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
												s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
												s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
											).OnClick(func() {
												a.removeBotMentionToken(st, targetName)
												a.removeBotMentionToken(st, targetSlug)
											})
											chip.Children(func() {
												a.renderBotAvatar(pal, mb.Avatar, 16, nil)
												ui.Text("@"+targetName).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
												ui.Icon(icons.closeX).Style(s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
											})
										}
									}
								})
							})
						} else {
							ui.Box().Style(s.Grow(1))
						}

						ui.Dynamic(func() {
							watchBotHost(host)
							curGrp, _ := lookupGroup()
							if curGrp == nil {
								return
							}
							anyStreaming := false
							for _, mid := range curGrp.MemberBotIDs {
								if host.isRunActive(a.botRunKey(botViewGroup, curGrp.ID+":"+mid)) {
									anyStreaming = true
									break
								}
							}
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								if anyStreaming && !host.isRemote() {
									components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).Key("bots-grp-stop").OnClick(func() {
										for _, mid := range curGrp.MemberBotIDs {
											a.cancelBotRun(a.botRunKey(botViewGroup, curGrp.ID+":"+mid))
										}
									})
								} else {
									components.Keycap(pal, "↵", false)
									components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("bots-grp-send").OnClick(func() {
										st.mentionForceOpen = false
										a.sendBotGroupPrompt(curGrp.ID)
									})
								}
							})
						})
					})
				})
			})
		})
	})
}

type botMentionOption struct {
	isAll       bool
	bot         *bots.Bot
	insertToken string // e.g. "all" or bot.Name
	label       string
	desc        string
	badge       string
}

func (a *App) botMentionCandidates(members []*bots.Bot, query string) []botMentionOption {
	q := strings.ToLower(strings.TrimSpace(query))
	var active []*bots.Bot
	for _, b := range members {
		if b != nil && !b.Paused {
			active = append(active, b)
		}
	}
	var out []botMentionOption
	if len(active) >= 2 {
		allLbl := a.t("bots.mentionAll")
		if q == "" || strings.Contains("all", q) || strings.Contains("everyone", q) ||
			strings.Contains(strings.ToLower(allLbl), q) || strings.Contains("全体", q) {
			out = append(out, botMentionOption{
				isAll:       true,
				insertToken: "all",
				label:       allLbl,
				desc:        a.tf("bots.mentionAllDesc", map[string]any{"count": len(active)}),
				badge:       "@all",
			})
		}
	}
	for _, b := range active {
		if q != "" &&
			!strings.Contains(strings.ToLower(b.Name), q) &&
			!strings.Contains(strings.ToLower(b.Slug), q) &&
			!strings.Contains(strings.ToLower(b.Provider), q) {
			continue
		}
		desc := strings.TrimSpace(b.Purpose)
		if desc == "" {
			desc = "@" + b.Slug
		}
		out = append(out, botMentionOption{
			bot:         b,
			insertToken: b.Name,
			label:       b.Name,
			desc:        desc,
			badge:       b.Provider,
		})
	}
	return out
}

// activeBotMentionQuery finds an unfinished trailing "@query" token in text.
// Supports bot names that include spaces (e.g. "PR 评审") while closing once a
// trailing space follows a completed mention.
func activeBotMentionQuery(text string, members []*bots.Bot) (int, string, bool) {
	atIdx := strings.LastIndexByte(text, '@')
	if atIdx < 0 {
		return 0, "", false
	}
	if atIdx > 0 {
		prev := text[atIdx-1]
		if prev != ' ' && prev != '\t' && prev != '\n' {
			return 0, "", false
		}
	}
	after := text[atIdx+1:]
	if strings.ContainsAny(after, "\n\r") {
		return 0, "", false
	}
	if after == "" {
		return atIdx, "", true
	}
	if !strings.Contains(after, " ") {
		return atIdx, after, true
	}
	// If there is a space, keep the popup open only while `after` is still a
	// strict prefix of a member Bot's name (so "@PR 评" matches "PR 评审", while
	// "@PR 评审 hello" cleanly closes the popup).
	lowAfter := strings.ToLower(after)
	for _, b := range members {
		if b == nil || b.Paused {
			continue
		}
		lowName := strings.ToLower(b.Name)
		if strings.HasPrefix(lowName, lowAfter) && len(lowAfter) <= len(lowName) {
			return atIdx, after, true
		}
	}
	return 0, "", false
}

func (a *App) applyBotMentionOption(st *botsUIState, members []*bots.Bot, opt botMentionOption) {
	cur := st.composerDraft.Peek()
	insert := "@" + opt.insertToken + " "
	if start, _, ok := activeBotMentionQuery(cur, members); ok {
		st.composerDraft.Set(cur[:start] + insert)
	} else {
		a.appendBotMentionToken(st, opt.insertToken)
	}
	st.mentionForceOpen = false
	st.mentionDismissed = true
	st.mentionSel.Set(0)
	a.markBots()
}

func (a *App) appendBotMentionToken(st *botsUIState, token string) {
	cur := st.composerDraft.Peek()
	mention := "@" + token
	if strings.Contains(strings.ToLower(cur), strings.ToLower(mention)) {
		return
	}
	if cur == "" {
		st.composerDraft.Set(mention + " ")
	} else if strings.HasSuffix(cur, " ") || strings.HasSuffix(cur, "\n") {
		st.composerDraft.Set(cur + mention + " ")
	} else {
		st.composerDraft.Set(cur + " " + mention + " ")
	}
}

func (a *App) removeBotMentionToken(st *botsUIState, token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	cur := st.composerDraft.Peek()
	needle := strings.ToLower("@" + token)
	for {
		low := strings.ToLower(cur)
		idx := strings.Index(low, needle)
		if idx < 0 {
			break
		}
		end := idx + len(needle)
		if end < len(cur) && cur[end] == ' ' {
			end++
		}
		cur = cur[:idx] + cur[end:]
	}
	st.composerDraft.Set(strings.TrimLeft(cur, " "))
}

func (a *App) handleBotMentionKey(st *botsUIState, members []*bots.Bot, k ui.TextKey) bool {
	if k.Mods != 0 {
		return false
	}
	cur := st.composerDraft.Peek()
	_, query, byAt := activeBotMentionQuery(cur, members)
	open := st.mentionForceOpen || (byAt && !st.mentionDismissed)
	if !open {
		return false
	}
	matches := a.botMentionCandidates(members, query)
	if len(matches) == 0 {
		return false
	}
	switch k.Key {
	case ui.KeyDown:
		next := (st.mentionSel.Peek() + 1) % len(matches)
		st.mentionSel.Set(next)
		return true
	case ui.KeyUp:
		next := (st.mentionSel.Peek() - 1 + len(matches)) % len(matches)
		st.mentionSel.Set(next)
		return true
	case ui.KeyEscape:
		st.mentionForceOpen = false
		st.mentionDismissed = true
		a.markBots()
		return true
	case ui.KeyTab, ui.KeyEnter:
		idx := max(0, min(st.mentionSel.Peek(), len(matches)-1))
		a.applyBotMentionOption(st, members, matches[idx])
		return true
	}
	return false
}

func (a *App) renderBotGroupMentionMenu(pal components.Palette, host botHost, st *botsUIState, g *bots.BotGroup, members []*bots.Bot) {
	cur := st.composerDraft.Get()
	watchBotHost(host)
	if cur != st.mentionLastInput {
		st.mentionLastInput = cur
		st.mentionDismissed = false
	}
	_, query, byAt := activeBotMentionQuery(cur, members)
	if !st.mentionForceOpen && (!byAt || st.mentionDismissed) {
		return
	}
	matches := a.botMentionCandidates(members, query)
	if len(matches) == 0 {
		return
	}
	selSig := st.mentionSel

	components.Card(pal).Key("bot-mention-menu-"+g.ID).Style(
		s.Width(s.Fill), s.Padding(6), s.Gap(2), s.Radius(14),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: pal.ShadowSoft}),
		components.PopoverUpTransition,
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(3, 8, 4, 8), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(a.t("bots.mentionTitle")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
			ui.Text(a.t("bots.mentionHint")).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted))
		})
		ui.ScrollView().Key("bot-mention-scroll-"+g.ID).Style(s.Width(s.Fill), s.MaxHeight(220)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for idx, item := range matches {
					i := idx
					opt := item
					row := ui.ButtonBase().Key(fmt.Sprintf("bot-mention-opt-%s-%d", g.ID, i)).
						Label("@"+opt.label).
						Style(
							s.Width(s.Fill), s.Padding(7, 10), s.Radius(9),
							s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(10),
							s.Cursor(s.CursorPointer),
							s.Background(func() s.Color {
								sel := selSig.Get()
								if sel < 0 || sel >= len(matches) {
									sel = 0
								}
								if sel == i {
									return pal.SurfaceHover
								}
								return s.Transparent
							}),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).
						OnHover(func(in bool) {
							if in {
								selSig.Set(i)
							}
						}).
						OnClick(func() {
							a.applyBotMentionOption(st, members, opt)
						})
					row.Children(func() {
						ui.Row().Style(s.Gap(9), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							if opt.isAll {
								ui.Box().Style(
									s.Width(22), s.Height(22), s.Radius(7), s.Background(pal.SurfaceMuted),
									s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
								).Children(func() {
									ui.Icon(icons.sparkles).Style(s.FontSize(12), s.TextColor(pal.Text))
								})
							} else if opt.bot != nil {
								a.renderBotAvatar(pal, opt.bot.Avatar, 22, nil)
							}
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(opt.label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
								if opt.desc != "" {
									ui.Text(opt.desc).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
								}
							})
						})
						if opt.badge != "" {
							components.Badge(pal.SurfaceMuted, pal.TextMuted, opt.badge)
						}
					})
				}
			})
		})
	})
}

// ============================================================================
// BOT ACTIONS (CHAT, WORKER DISPATCH, GROUP ROUTING)
// ============================================================================

func (a *App) sendBotChatPrompt(botID, chatID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	txt := strings.TrimSpace(st.composerDraft.Peek())
	var atts []Attachment
	if _, ok := host.(botAttachmentsHost); ok {
		atts = cloneAttachments(st.composerAttachments)
	}
	if txt == "" && len(atts) == 0 {
		return
	}
	st.composerDraft.Set("")
	st.composerAttachments = nil
	b := host.botByID(botID)
	if b == nil {
		return
	}
	if strings.HasPrefix(strings.ToLower(txt), "/worker ") {
		task := strings.TrimSpace(txt[len("/worker "):])
		if task != "" {
			host.dispatchWorker(botID, chatID, "", task, nil)
			return
		}
	}
	a.requestBotScrollBottomForHost(host, "chat:"+botID+":"+chatID)
	if !host.isRemote() {
		a.startBotChatTurnWithAttachments(b, chatID, txt, atts)
		return
	}
	host.sendChatMessage(botID, chatID, txt, nil)
}

func (a *App) dispatchBotWorker(b *bots.Bot, chatID, prompt string) {
	_, _ = a.dispatchBotWorkerForRepo(b, chatID, "", prompt)
}

func (a *App) dispatchBotWorkerForRepo(b *bots.Bot, chatID, preferredRepo, prompt string) (bots.BotWorker, error) {
	mgr := a.ensureBotsManager()
	if mgr == nil || b == nil {
		return bots.BotWorker{}, fmt.Errorf("bots manager unavailable")
	}
	repoName := strings.TrimSpace(preferredRepo)
	repoPath := ""
	if repoName == "" && len(b.AllowedRepos) > 0 {
		repoName = b.AllowedRepos[0]
	}
	if repoName == "" {
		repoName = "workspace"
	}
	// A path grant identifies a single checkout even when repository names collide.
	byPath := filepath.IsAbs(repoName)
	for _, r := range a.repos() {
		if (byPath && r.Path == repoName) || (!byPath && strings.EqualFold(r.Name, repoName)) {
			repoName = r.Name
			repoPath = r.Path
			break
		}
		if !byPath && repoPath == "" {
			repoName = r.Name
			repoPath = r.Path
		}
	}
	if byPath && repoPath == "" {
		return bots.BotWorker{}, bots.ErrRepoNotAllowed
	}
	branch := fmt.Sprintf("bot/%s-%d", b.Slug, time.Now().Unix()%10000)
	wtRoot := a.WorktreeRoot
	if strings.TrimSpace(wtRoot) == "" {
		wtRoot = "~/.worktrees"
	}
	plannedWTPath := filepath.Join(expandHome(wtRoot), repoName, strings.ReplaceAll(branch, "/", "-"))
	baseBranch := a.DefaultBaseBranch
	if baseBranch == "" {
		baseBranch = "main"
	}

	wk, err := mgr.RegisterWorker(b.ID, bots.BotWorker{
		ChatID:       chatID,
		RepoName:     repoName,
		RepoPath:     repoPath,
		Branch:       branch,
		WorktreePath: plannedWTPath,
		Title:        truncateRunes(prompt, 40),
		AgentLabel:   strings.TrimSpace(b.Provider + " " + b.Model),
		Status:       "waiting",
		Added:        18,
		Removed:      3,
		FilesCount:   2,
		Summary:      a.t("bots.workerReadySummary"),
		Messages: []bots.BotMessage{
			{
				ID:        "wm-init",
				Kind:      "assistant",
				BotID:     b.ID,
				Text:      fmt.Sprintf("Isolated worktree `%s` created for `%s`. Waiting for owner approval before pushing.", branch, repoName),
				CreatedAt: time.Now().UTC(),
			},
		},
	})
	if err != nil {
		return bots.BotWorker{}, err
	}
	// Provision real Git worktree off the UI frame when backed by an existing local Git repo.
	if repoPath != "" && !strings.HasPrefix(repoPath, "~") {
		if _, statErr := os.Stat(filepath.Join(repoPath, ".git")); statErr == nil {
			go func(botRef *bots.Bot, workerRef bots.BotWorker, rPath, wPath, br, base, taskPrompt string, runSetup bool) {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				_, _, _, err := git.CreateWorktree(ctx, rPath, wPath, br, base, runSetup)
				if err == nil {
					a.postOnUI(func() {
						a.refreshBotWorkerDiffsAsync(botRef, workerRef)
						if a.Runner != nil && strings.TrimSpace(taskPrompt) != "" {
							a.startBotWorkerTurn(botRef, workerRef.ID, taskPrompt)
						}
					})
				}
			}(b, wk, repoPath, plannedWTPath, branch, baseBranch, prompt, a.RunSetupScript)
		}
	}
	it, _ := mgr.CreateItem(b.ID, bots.BotItem{
		Kind:        bots.ItemKindApproval,
		Title:       a.tf("bots.workerApprovalTitle", map[string]any{"branch": branch}),
		Detail:      fmt.Sprintf("git push -u origin %s && gh pr create", branch),
		Origin:      b.Name + " · Worktree " + wk.ID,
		ChatID:      chatID,
		WorkerID:    wk.ID,
		Suggestions: []string{a.t("bots.actionApprovePush"), a.t("bots.actionDraftPR"), a.t("bots.actionDeny")},
	})
	_, _ = mgr.AppendChatMessage(b.ID, chatID, bots.BotMessage{
		Kind:      "assistant",
		BotID:     b.ID,
		Text:      a.tf("bots.replyWorkerDispatched", map[string]any{"worker": wk.ID, "branch": branch}),
		WorkerRef: wk.ID,
		ItemRef:   it.ID,
	})
	a.postOnUI(func() {
		a.markSidebar()
		a.markBots()
	})
	return wk, nil
}

func (a *App) sendBotWorkerPrompt(botID, workerID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	txt := strings.TrimSpace(st.composerDraft.Peek())
	if txt == "" {
		return
	}
	st.composerDraft.Set("")
	if host.botByID(botID) == nil {
		return
	}
	a.requestBotScrollBottomForHost(host, "wk:"+botID+":"+workerID)
	host.sendWorkerMessage(botID, workerID, txt, nil)
}

func (a *App) sendBotGroupPrompt(groupID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	txt := strings.TrimSpace(st.composerDraft.Peek())
	if txt == "" {
		return
	}
	st.composerDraft.Set("")
	a.requestBotScrollBottomForHost(host, "grp:"+groupID)
	host.sendGroupMessage(groupID, txt, nil)
}

func (a *App) createQuickBotGroup() {
	mgr := a.ensureBotsManager()
	if mgr == nil {
		return
	}
	var memberIDs []string
	for _, b := range mgr.Bots() {
		memberIDs = append(memberIDs, b.ID)
		if len(memberIDs) >= 3 {
			break
		}
	}
	grp, err := mgr.CreateGroup(a.t("bots.defaultGroupName"), memberIDs, "mention")
	if err != nil {
		return
	}
	a.openBotGroup(grp.ID)
	a.showToast(a.tf("bots.toastGroupCreated", map[string]any{"name": grp.Name}))
}

func boolPtr(v bool) *bool { return &v }

func (a *App) showToast(msg string) {
	if msg == "" {
		return
	}
	if a.uiCtx != nil {
		a.uiCtx.Toast(msg)
		return
	}
	a.pendingToast = msg
}

func (a *App) copyText(text string) {
	if a.uiCtx != nil {
		a.uiCtx.Clipboard().SetText(text)
	}
}
