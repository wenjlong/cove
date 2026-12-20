package coveui

import (
	"context"
	"errors"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

var errBotsUnavailable = errors.New("bots host unavailable")

// botHostStatus reports the lifecycle and sync health of a Bot Host.
type botHostStatus struct {
	loaded       bool
	unsupported  bool
	reconnecting bool
	errText      string
}

// botHost is the UI-layer ports-and-adapters seam unifying local and remote
// Bot Hosts behind one shared Bots workspace view (see ADR-0001).
//
// Core reads return zero-copy domain types directly. Mutations are explicit
// callbacks with no speculative optimistic remote writes: remote mutations show
// a toast on error and refresh snapshot state on completion.
type botHost interface {
	// Identity & lifecycle
	hostID() string
	hostLabel() string
	isRemote() bool
	rev() *ui.Signal[int]
	status() botHostStatus
	retry()
	refresh()

	// Zero-copy reads
	bots() []*bots.Bot
	botByID(id string) *bots.Bot
	groups() []bots.BotGroup
	groupByID(id string) *bots.BotGroup
	needsYouItems() []bots.BotItem
	memoryEntries(botID string) []bots.MemoryEntry
	goalBoard(botID string) bots.GoalBoard
	distillStatus(botID string) bots.DistillStatus
	connectorState(botID string, c bots.ConnectorConfig) string
	connectorConfig(botID string, kind bots.ConnectorKind) (bots.ConnectorConfig, bool)
	connectorConnected(botID string, kind bots.ConnectorKind) bool
	connectorConnectedConfig(botID string, c bots.ConnectorConfig) bool
	repos() []string
	agentCatalog() ([]core.AgentInfo, bool)
	permissionOptions(botID, workerID string, prov agent.Provider) []agent.PermissionOption
	isRunActive(runKey string) bool

	// Structural safety invariants: required on every adapter so remote
	// Markdown can never fall back to local filesystem/workspace resolution.
	markdownWorkdir(b *bots.Bot) string
	markdownOptions(a *App, source *Thread) *markdown.Options

	// Shared async worker diff loading
	loadWorkerDiff(botID, workerID string, onResult func(files []*DiffFile, err error))

	// Core mutations
	createBot(in bots.CreateBotInput, onOK func(b *bots.Bot))
	deleteBot(botID string, onOK func())
	togglePause(botID string, onOK func(paused bool))
	setAgentAndModel(botID, provider, model, effort, serviceTier string, onOK func())
	setPermissionMode(botID, mode string, onOK func())
	updateAvatar(botID, avatarSpec string, onOK func())
	setAllowedRepos(botID string, repos []string, onOK func())

	createChat(botID, title string, onOK func(ch bots.BotChat))
	deleteChat(botID, chatID string, onOK func())
	resetChatSession(botID, chatID string, clearMessages bool, onOK func())
	sendChatMessage(botID, chatID, text string, onOK func())
	cancelChat(botID, chatID string)

	dispatchWorker(botID, chatID, repo, prompt string, onOK func(wk bots.BotWorker))
	sendWorkerMessage(botID, workerID, text string, onOK func())
	cancelWorker(botID, workerID string)

	createGroup(name string, memberBotIDs []string, replyMode string, onOK func(g bots.BotGroup))
	deleteGroup(groupID string, onOK func())
	sendGroupMessage(groupID, text string, onOK func())

	resolveItem(botID, itemID, decision string, onOK func())
	changeGoal(botID string, change bots.GoalChange, onOK func())

	addAutomation(botID string, au bots.Automation, onOK func(bots.Automation))
	updateAutomation(botID, autoID string, au bots.Automation, onOK func(bots.Automation))
	deleteAutomation(botID, autoID string, onOK func())
	toggleAutomation(botID, autoID string, onOK func(enabled bool))
	runAutomation(botID, autoID string, onOK func())

	updateSoul(botID, soul string, onOK func())
	updateHeartbeat(botID, heartbeat string, onOK func())
	addMemory(botID, fact string, onDone func(bots.MemoryEntry, error))
	updateMemory(botID, memID, fact string, onDone func(error))
	forgetMemory(botID, memID string, onDone func(error))
	toggleUpkeep(botID, field string, onOK func())
	setDistillModel(botID, provider, model string, onOK func())
	tidyUpMemory(botID string, onOK func(bots.TidyUpResult))
	undoTidyUp(botID string, onOK func())

	configureConnector(botID string, cfg bots.ConnectorConfig, secret string, onOK func(bots.ConnectorConfig))
	removeConnectorByID(botID string, kind bots.ConnectorKind, id string, onOK func())

	allowBlockedSender(botID, msgID, channel, senderID, label string, onOK func())
	addAllowedUser(botID string, user bots.AllowedUser, onOK func())
	keepOnlyOwner(botID string, onOK func(removed int))
}

// Optional capability sub-interfaces. Unsupported controls are hidden rather
// than disabled when a host does not satisfy the corresponding interface.

type botTemplatesHost interface {
	supportsTemplates() bool
}

type botImportHost interface {
	importFromDir(source, dir, ownerName, provider, model string) (*bots.Bot, bots.ImportCandidate, error)
}

type botSimulateHost interface {
	simulateInbound(ctx context.Context, ev bots.InboundEvent) (bots.InboundResult, error)
}

type botAdvancedConnectorsHost interface {
	hasReusableConnector(kind bots.ConnectorKind) bool
	attachSharedConnector(botID string, kind bots.ConnectorKind) (bots.ConnectorConfig, error)
	authorizeMCPConnectorWithID(ctx context.Context, botID string, kind bots.ConnectorKind, connectorID, mcpURL, customName string, openBrowser func(string) error) (bots.ConnectorConfig, error)
	connectLocalCLIConnector(ctx context.Context, botID string, kind bots.ConnectorKind, mcpURL string, tokenReader func(context.Context, bots.ConnectorKind) (string, error)) (bots.ConnectorConfig, error)
	enableCLIConnectors(botID string, kind bots.ConnectorKind, binaries []string) (bots.ConnectorConfig, error)
	configureConnectorWithEndpointSecrets(botID string, cfg bots.ConnectorConfig, defaultSecret string, endpointSecrets map[string]string) (bots.ConnectorConfig, error)
}

type botWebhookRotateHost interface {
	rotateWebhookSecret(botID string) (string, error)
}

type botItemReassignHost interface {
	reassignItem(fromBotID, itemID, targetBotOrMe string) (bool, error)
}

type botAvatarImageHost interface {
	setBotAvatarFile(botID, srcPath string) (string, error)
}

type botAgentsMDHost interface {
	renderAgentsMD(b *bots.Bot) string
}

type botWorkerPRHost interface {
	pushWorkerPR(b *bots.Bot, wk bots.BotWorker, draft bool)
}

type botMoveWorkerHost interface {
	moveWorkerToChat(botID, workerID, targetChatID string) error
}

type botQuestionsHost interface {
	supportsQuestions() bool
}

type botInlineOffersHost interface {
	updateOfferConnectStatus(botID, chatID, msgID, status string) error
	acceptCreateBotOffer(botID, chatID, msgID, ownerName string) (*bots.Bot, error)
}

type botMentionHost interface {
	supportsMentions() bool
}

type botAttachmentsHost interface {
	supportsAttachments() bool
}

type botGroupModeEditHost interface {
	setGroupReplyMode(groupID, mode string) error
}

type botAbilitiesHost interface {
	addAbility(botID, name, instructions string) error
	removeAbility(botID, name string) error
}

// requestBotWorkerDiff loads worker diffs asynchronously with a monotonic
// diffRequestSeq guard so stale out-of-order responses (including overlapping
// refreshes for the same workerID) are discarded.
//
// Pass notifyNow=false when initiating from render so no reactive signal is
// mutated synchronously; notify is still called when the async response arrives.
func requestBotWorkerDiff(host botHost, st *botsUIState, botID, workerID string, notifyNow bool, notify func()) {
	if host == nil || st == nil {
		return
	}
	if botID == "" || workerID == "" {
		st.diffRequestSeq++
		st.diffWorkerID = ""
		st.diffFiles = nil
		st.diffLoading = false
		if notifyNow && notify != nil {
			notify()
		}
		return
	}
	st.diffWorkerID = workerID
	st.diffLoading = true
	st.diffRequestSeq++
	seq := st.diffRequestSeq
	if notifyNow && notify != nil {
		notify()
	}
	host.loadWorkerDiff(botID, workerID, func(files []*DiffFile, err error) {
		if st.diffRequestSeq != seq {
			return
		}
		st.diffLoading = false
		if err == nil {
			st.diffFiles = files
		} else {
			st.diffFiles = nil
		}
		if st.diffSelected >= len(st.diffFiles) {
			st.diffSelected = 0
		}
		if notify != nil {
			notify()
		}
	})
}

// diffStateForFile returns an editor.DiffState configured for layout and
// monoFont without mutating df.PanelDiff during render.
func diffStateForFile(df *DiffFile, layout int, monoFont string) *editor.DiffState {
	if df == nil || df.PanelDiff == nil {
		return nil
	}
	wantLayout := editor.DiffUnified
	if layout == 1 {
		wantLayout = editor.DiffSplit
	}
	prev := df.PanelDiff
	if prev.Layout == wantLayout && prev.Font.Family == monoFont {
		return prev
	}
	next := &editor.DiffState{
		Old:             prev.Old,
		New:             prev.New,
		Layout:          wantLayout,
		Inline:          prev.Inline,
		Indicators:      prev.Indicators,
		LineSelection:   prev.LineSelection,
		Wrap:            prev.Wrap,
		ExpandUnchanged: prev.ExpandUnchanged,
		Font:            prev.Font,
	}
	next.Font.Family = monoFont
	return next
}

// newBotsUIState allocates an isolated per-host botsUIState with initialized
// signals and maps.
func newBotsUIState() *botsUIState {
	return &botsUIState{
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
		scrollStates:          map[string]*ui.ScrollState{},
		forceScroll:           map[string]bool{},
		expandedWorklog:       map[string]bool{},
		unreadChats:           map[string]int{},
		lastChatMsgIDs:        map[string]string{},
		lastChatMsgCounts:     map[string]int{},
		distillDismissed:      map[string]time.Time{},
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

// seedOrUpdateUnread records per-chat message baselines on the first loaded
// snapshot without marking existing chats unread. On subsequent snapshots, any
// non-active, previously known chat with new non-user messages is marked unread.
// User-sent, empty, and newly appeared chats never generate unread badges.
func seedOrUpdateUnread(st *botsUIState, botList []*bots.Bot, activeBotID, activeChat string) {
	if st == nil {
		return
	}
	if st.lastChatMsgIDs == nil {
		st.lastChatMsgIDs = map[string]string{}
	}
	if st.lastChatMsgCounts == nil {
		st.lastChatMsgCounts = map[string]int{}
	}
	if st.unreadChats == nil {
		st.unreadChats = map[string]int{}
	}
	seeded := st.unreadSeeded
	st.unreadSeeded = true

	liveKeys := make(map[string]bool)
	for _, b := range botList {
		if b == nil {
			continue
		}
		for _, ch := range b.Chats {
			key := b.ID + ":" + ch.ID
			liveKeys[key] = true
			count := len(ch.Messages)
			lastID := ""
			lastKind := ""
			if count > 0 {
				last := ch.Messages[count-1]
				lastID = last.ID
				lastKind = last.Kind
			}
			prevCount, hadPrev := st.lastChatMsgCounts[key]
			prevID := st.lastChatMsgIDs[key]
			st.lastChatMsgCounts[key] = count
			st.lastChatMsgIDs[key] = lastID

			if !seeded {
				continue
			}
			if b.ID == activeBotID && ch.ID == activeChat {
				delete(st.unreadChats, key)
				continue
			}
			if !hadPrev || count == 0 {
				continue
			}
			if count > prevCount {
				delta := 0
				for i := prevCount; i < count; i++ {
					if ch.Messages[i].Kind != "user" {
						delta++
					}
				}
				if delta > 0 {
					st.unreadChats[key] += delta
				}
			} else if lastID != "" && lastID != prevID && lastKind != "user" {
				st.unreadChats[key]++
			}
		}
	}
	for key := range st.lastChatMsgIDs {
		if !liveKeys[key] {
			delete(st.lastChatMsgIDs, key)
			delete(st.lastChatMsgCounts, key)
			delete(st.unreadChats, key)
		}
	}
}

// connectorConfigFromBot finds the first configured ConnectorConfig matching kind.
func connectorConfigFromBot(b *bots.Bot, kind bots.ConnectorKind) (bots.ConnectorConfig, bool) {
	if b == nil {
		return bots.ConnectorConfig{}, false
	}
	for _, c := range b.Connectors {
		if c.Kind == kind {
			return c, true
		}
	}
	return bots.ConnectorConfig{}, false
}

// localBotHost returns the botHost adapter for the local workspace.
func (a *App) localBotHost() botHost {
	return &localBotHost{app: a}
}

// activeBotHost returns the active botHost, preferring the current remote
// workspace when viewing a remote host.
func (a *App) activeBotHost() botHost {
	if r := a.remoteWorkspace(); r != nil {
		return r.ensureBotsHost()
	}
	return a.localBotHost()
}

// activeBotsState returns the active host's isolated botsUIState.
func (a *App) activeBotsState() *botsUIState {
	if r := a.remoteWorkspace(); r != nil {
		r.ensureBotsHost()
		return r.botsUI
	}
	return a.ensureBotsState()
}

// botsStateForHost returns the isolated botsUIState owned by host.
func (a *App) botsStateForHost(host botHost) *botsUIState {
	if rh, ok := host.(*remoteBotHost); ok && rh != nil {
		return rh.uiState()
	}
	return a.ensureBotsState()
}

func watchBotHost(host botHost) {
	if host == nil {
		return
	}
	if r := host.rev(); r != nil {
		r.Get()
	}
}

func markBotHost(host botHost) {
	if host == nil {
		return
	}
	if r := host.rev(); r != nil {
		bumpSig(r)
	}
}

// botHostForURL resolves the botHost matching url ("" for local).
func (a *App) botHostForURL(url string) botHost {
	url = strings.TrimSpace(url)
	if url == "" {
		return a.localBotHost()
	}
	if rw := a.remoteSession(url); rw != nil {
		return rw.ensureBotsHost()
	}
	for _, h := range a.hosts.saved {
		if h.URL == url {
			if rw := a.ensureRemoteSession(h); rw != nil {
				return rw.ensureBotsHost()
			}
		}
	}
	return nil
}
