package coveui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/git"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var errBotsManagerUnavailable = errors.New("bots manager unavailable")

// Compile-time verification that localBotHost satisfies the core port and all
// local-only optional capability sub-interfaces.
var (
	_ botHost                   = (*localBotHost)(nil)
	_ botTemplatesHost          = (*localBotHost)(nil)
	_ botImportHost             = (*localBotHost)(nil)
	_ botSimulateHost           = (*localBotHost)(nil)
	_ botAdvancedConnectorsHost = (*localBotHost)(nil)
	_ botWebhookRotateHost      = (*localBotHost)(nil)
	_ botItemReassignHost       = (*localBotHost)(nil)
	_ botAvatarImageHost        = (*localBotHost)(nil)
	_ botAgentsMDHost           = (*localBotHost)(nil)
	_ botWorkerPRHost           = (*localBotHost)(nil)
	_ botMoveWorkerHost         = (*localBotHost)(nil)
	_ botQuestionsHost          = (*localBotHost)(nil)
	_ botInlineOffersHost       = (*localBotHost)(nil)
	_ botMentionHost            = (*localBotHost)(nil)
	_ botAttachmentsHost        = (*localBotHost)(nil)
	_ botGroupModeEditHost      = (*localBotHost)(nil)
	_ botAbilitiesHost          = (*localBotHost)(nil)
)

type localBotHost struct {
	app *App
}

func (h *localBotHost) mgr() *bots.Manager {
	if h == nil || h.app == nil {
		return nil
	}
	return h.app.ensureBotsManager()
}

func (h *localBotHost) fail(err error) bool {
	if err == nil {
		return false
	}
	if h.app != nil {
		h.app.showToast(err.Error())
		h.app.markBots()
	}
	return true
}

func (h *localBotHost) done() {
	if h.app != nil {
		h.app.markSidebar()
		h.app.markBots()
	}
}

// Identity & lifecycle

func (h *localBotHost) hostID() string { return "" }

func (h *localBotHost) hostLabel() string {
	if h == nil || h.app == nil {
		return "Local"
	}
	return localHostLabel(h.app)
}

func (h *localBotHost) isRemote() bool { return false }

func (h *localBotHost) rev() *ui.Signal[int] {
	if h == nil || h.app == nil {
		return nil
	}
	return h.app.sig.botsRev
}

func (h *localBotHost) status() botHostStatus {
	return botHostStatus{loaded: true}
}

func (h *localBotHost) retry()   { h.refresh() }
func (h *localBotHost) refresh() { h.done() }

// Zero-copy reads

func (h *localBotHost) bots() []*bots.Bot {
	mgr := h.mgr()
	if mgr == nil {
		return nil
	}
	return mgr.Bots()
}

func (h *localBotHost) botByID(id string) *bots.Bot {
	mgr := h.mgr()
	if mgr == nil {
		return nil
	}
	return mgr.BotByID(id)
}

func (h *localBotHost) groups() []bots.BotGroup {
	mgr := h.mgr()
	if mgr == nil {
		return nil
	}
	return mgr.Groups()
}

func (h *localBotHost) groupByID(id string) *bots.BotGroup {
	mgr := h.mgr()
	if mgr == nil {
		return nil
	}
	return mgr.GroupByID(id)
}

func (h *localBotHost) needsYouItems() []bots.BotItem {
	mgr := h.mgr()
	if mgr == nil {
		return nil
	}
	return mgr.NeedsYouItems()
}

func (h *localBotHost) memoryEntries(botID string) []bots.MemoryEntry {
	mgr := h.mgr()
	if mgr == nil {
		return nil
	}
	return mgr.MemoryEntries(botID)
}

func (h *localBotHost) goalBoard(botID string) bots.GoalBoard {
	mgr := h.mgr()
	if mgr == nil {
		return bots.GoalBoard{}
	}
	return mgr.GoalBoards()[botID]
}

func (h *localBotHost) distillStatus(botID string) bots.DistillStatus {
	mgr := h.mgr()
	if mgr == nil {
		return bots.DistillStatus{}
	}
	return mgr.DistillStatus(botID)
}

func (h *localBotHost) connectorState(botID string, c bots.ConnectorConfig) string {
	mgr := h.mgr()
	if mgr == nil {
		return ""
	}
	b := mgr.BotByID(botID)
	if b == nil {
		return ""
	}
	return mgr.Connectors().State(b, c)
}

func (h *localBotHost) connectorConfig(botID string, kind bots.ConnectorKind) (bots.ConnectorConfig, bool) {
	return connectorConfigFromBot(h.botByID(botID), kind)
}

func (h *localBotHost) connectorConnected(botID string, kind bots.ConnectorKind) bool {
	mgr := h.mgr()
	if mgr == nil {
		return false
	}
	return mgr.Connectors().Connected(mgr.BotByID(botID), kind)
}

func (h *localBotHost) connectorConnectedConfig(botID string, c bots.ConnectorConfig) bool {
	mgr := h.mgr()
	if mgr == nil {
		return false
	}
	return mgr.Connectors().ConnectedConfig(mgr.BotByID(botID), c)
}

func (h *localBotHost) repos() []string {
	if h == nil || h.app == nil {
		return nil
	}
	projects := h.app.localBotProjects(nil)
	out := make([]string, 0, len(projects))
	for _, r := range projects {
		if strings.TrimSpace(r.Name) != "" {
			out = append(out, r.Name)
		}
	}
	return out
}

func (h *localBotHost) agentCatalog() ([]core.AgentInfo, bool) {
	if h == nil || h.app == nil {
		return nil, false
	}
	a := h.app
	agents := make([]core.AgentInfo, 0, len(availableModels))
	for _, m := range availableModels {
		installed := false
		if st, ok := a.CLIStatus[agent.Provider(m.Provider)]; ok {
			installed = st.Installed
		}
		enabled := true
		if len(a.EnabledAgents) > 0 {
			enabled = a.EnabledAgents[m.Provider]
		}
		agents = append(agents, core.AgentInfo{
			ID:           string(m.Provider),
			Name:         m.Name,
			Label:        m.Label,
			Enabled:      enabled,
			Installed:    installed,
			DefaultModel: m.Label,
			Models:       core.ConvertAgentModels(a.modelsForProvider(m.Provider)),
			Permissions:  core.ConvertPermissionChoices(agent.Provider(m.Provider), a.t),
		})
	}
	return agents, true
}

func (h *localBotHost) permissionOptions(botID, workerID string, prov agent.Provider) []agent.PermissionOption {
	if h == nil || h.app == nil {
		return nil
	}
	dir := ""
	if b := h.botByID(botID); b != nil {
		if mgr := h.mgr(); mgr != nil {
			dir = mgr.Store().BotDir(b.Slug)
		}
		if workerID != "" {
			for _, w := range b.Workers {
				if w.ID == workerID && w.WorktreePath != "" {
					dir = w.WorktreePath
					break
				}
			}
		}
	}
	if catalog := h.app.modeCatalog(Provider(prov), dir); catalog != nil {
		return catalog.modes
	}
	return nil
}

func (h *localBotHost) isRunActive(runKey string) bool {
	if h == nil || h.app == nil {
		return false
	}
	return h.app.isBotRunActive(runKey)
}

// Structural safety invariants

func (h *localBotHost) markdownWorkdir(b *bots.Bot) string {
	if b == nil {
		return ""
	}
	mgr := h.mgr()
	if mgr == nil {
		return ""
	}
	return mgr.Store().BotDir(b.Slug)
}

func (h *localBotHost) markdownOptions(a *App, source *Thread) *markdown.Options {
	if a == nil {
		return nil
	}
	return a.markdownLinkOptions(&a.MarkdownOpts, nil, source)
}

// Shared async worker diff loading

func (h *localBotHost) loadWorkerDiff(botID, workerID string, onResult func(files []*DiffFile, err error)) {
	mgr := h.mgr()
	if mgr == nil || onResult == nil {
		return
	}
	b := mgr.BotByID(botID)
	if b == nil {
		h.app.postOnUI(func() { onResult(nil, nil) })
		return
	}
	var wtPath string
	for _, wk := range b.Workers {
		if wk.ID == workerID {
			wtPath = expandHome(wk.WorktreePath)
			break
		}
	}
	if strings.TrimSpace(wtPath) == "" {
		h.app.postOnUI(func() { onResult(nil, nil) })
		return
	}
	go func() {
		if _, err := os.Stat(wtPath); err != nil {
			h.app.postOnUI(func() { onResult(nil, nil) })
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		changes, err := git.StatusAndDiffs(ctx, wtPath, "")
		var files []*DiffFile
		if err == nil {
			for _, fc := range changes {
				name := fc.Name
				if name == "" {
					name = filepath.Base(fc.Path)
				}
				files = append(files, newDiffFile(name, fc.Path, fc.ChangeKind, fc.OldContent, fc.NewContent))
			}
		}
		h.app.postOnUI(func() { onResult(files, err) })
	}()
}

// Core mutations

func (h *localBotHost) createBot(in bots.CreateBotInput, onOK func(b *bots.Bot)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	b, err := mgr.CreateBot(in)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(b)
	}
	h.done()
}

func (h *localBotHost) deleteBot(botID string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.DeleteBot(botID)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) togglePause(botID string, onOK func(paused bool)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	paused, err := mgr.TogglePause(botID)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(paused)
	}
	h.done()
}

func (h *localBotHost) setAgentAndModel(botID, provider, model, effort, serviceTier string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.SetAgentAndModel(botID, provider, model, effort, serviceTier)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) setPermissionMode(botID, mode string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.SetPermissionMode(botID, mode)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) updateAvatar(botID, avatarSpec string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.UpdateAvatar(botID, avatarSpec)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) setAllowedRepos(botID string, repos []string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.SetAllowedRepos(botID, repos)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) createChat(botID, title string, onOK func(ch bots.BotChat)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	ch, err := mgr.CreateChat(botID, title)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(ch)
	}
	h.done()
}

func (h *localBotHost) deleteChat(botID, chatID string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.DeleteChat(botID, chatID)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) resetChatSession(botID, chatID string, clearMessages bool, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.ResetChatSession(botID, chatID, clearMessages)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) sendChatMessage(botID, chatID, text string, onOK func()) {
	b := h.botByID(botID)
	if b == nil || h.app == nil {
		return
	}
	h.app.startBotChatTurn(b, chatID, text)
	if onOK != nil {
		onOK()
	}
}

func (h *localBotHost) cancelChat(botID, chatID string) {
	if h.app == nil {
		return
	}
	h.app.cancelBotRun(h.app.botRunKey(botViewChat, botID+":"+chatID))
}

func (h *localBotHost) dispatchWorker(botID, chatID, repo, prompt string, onOK func(wk bots.BotWorker)) {
	b := h.botByID(botID)
	if b == nil || h.app == nil {
		return
	}
	wk, err := h.app.dispatchBotWorkerForRepo(b, chatID, repo, prompt)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(wk)
	}
	h.done()
}

func (h *localBotHost) sendWorkerMessage(botID, workerID, text string, onOK func()) {
	b := h.botByID(botID)
	if b == nil || h.app == nil {
		return
	}
	h.app.startBotWorkerTurn(b, workerID, text)
	if onOK != nil {
		onOK()
	}
}

func (h *localBotHost) cancelWorker(_, workerID string) {
	if h.app == nil {
		return
	}
	h.app.cancelBotRun(h.app.botRunKey(botViewWorker, workerID))
}

func (h *localBotHost) createGroup(name string, memberBotIDs []string, replyMode string, onOK func(g bots.BotGroup)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	g, err := mgr.CreateGroup(name, memberBotIDs, replyMode)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(g)
	}
	h.done()
}

func (h *localBotHost) deleteGroup(groupID string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.DeleteGroup(groupID)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) sendGroupMessage(groupID, text string, onOK func()) {
	if h.app == nil {
		return
	}
	h.app.startBotGroupTurn(groupID, text)
	if onOK != nil {
		onOK()
	}
}

func (h *localBotHost) resolveItem(botID, itemID, decision string, onOK func()) {
	b := h.botByID(botID)
	if b == nil || h.app == nil {
		return
	}
	for _, it := range b.Items {
		if it.ID == itemID {
			h.app.resolveBotItem(b, it, decision)
			if onOK != nil {
				onOK()
			}
			return
		}
	}
}

func (h *localBotHost) changeGoal(botID string, change bots.GoalChange, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.ChangeGoal(botID, change)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) addAutomation(botID string, au bots.Automation, onOK func(bots.Automation)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	out, err := mgr.AddAutomation(botID, au)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(out)
	}
	h.done()
}

func (h *localBotHost) updateAutomation(botID, autoID string, au bots.Automation, onOK func(bots.Automation)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	out, err := mgr.UpdateAutomation(botID, autoID, func(dst *bots.Automation) {
		if strings.TrimSpace(au.Title) != "" {
			dst.Title = au.Title
		}
		if strings.TrimSpace(au.Prompt) != "" {
			dst.Prompt = au.Prompt
		}
		dst.Precheck = au.Precheck
		dst.SilentWhenOK = au.SilentWhenOK
		if strings.TrimSpace(au.Trigger) != "" {
			dst.Trigger = au.Trigger
		}
		dst.Once = au.Once
		dst.RunAt = au.RunAt
		dst.CronExpr = au.CronExpr
		dst.EventSource = au.EventSource
		dst.EventFilter = au.EventFilter
		if strings.TrimSpace(au.Schedule) != "" {
			dst.Schedule = au.Schedule
		}
	})
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(out)
	}
	h.done()
}

func (h *localBotHost) deleteAutomation(botID, autoID string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.DeleteAutomation(botID, autoID)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) toggleAutomation(botID, autoID string, onOK func(enabled bool)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	enabled, err := mgr.ToggleAutomation(botID, autoID)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(enabled)
	}
	h.done()
}

func (h *localBotHost) runAutomation(botID, autoID string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	go func() {
		_, err := mgr.RunAutomation(botID, autoID, true)
		h.app.postOnUI(func() {
			if h.fail(err) {
				return
			}
			if onOK != nil {
				onOK()
			}
			h.done()
		})
	}()
}

func (h *localBotHost) updateSoul(botID, soul string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.UpdateSoul(botID, soul)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) updateHeartbeat(botID, heartbeat string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.UpdateHeartbeat(botID, heartbeat)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) addMemory(botID, fact string, onDone func(bots.MemoryEntry, error)) {
	mgr := h.mgr()
	if mgr == nil {
		if onDone != nil {
			onDone(bots.MemoryEntry{}, errBotsUnavailable)
		}
		return
	}
	go func() {
		entry, err := mgr.AddMemory(botID, fact)
		h.app.postOnUI(func() {
			if err != nil {
				if onDone != nil {
					onDone(bots.MemoryEntry{}, err)
				} else {
					h.fail(err)
				}
				return
			}
			if onDone != nil {
				onDone(entry, nil)
			}
			h.done()
		})
	}()
}

func (h *localBotHost) updateMemory(botID, memID, fact string, onDone func(error)) {
	mgr := h.mgr()
	if mgr == nil {
		if onDone != nil {
			onDone(errBotsUnavailable)
		}
		return
	}
	go func() {
		err := mgr.UpdateMemory(botID, memID, fact)
		h.app.postOnUI(func() {
			if err != nil {
				if onDone != nil {
					onDone(err)
				} else {
					h.fail(err)
				}
				return
			}
			if onDone != nil {
				onDone(nil)
			}
			h.done()
		})
	}()
}

func (h *localBotHost) forgetMemory(botID, memID string, onDone func(error)) {
	mgr := h.mgr()
	if mgr == nil {
		if onDone != nil {
			onDone(errBotsUnavailable)
		}
		return
	}
	go func() {
		err := mgr.ForgetMemory(botID, memID)
		h.app.postOnUI(func() {
			if err != nil {
				if onDone != nil {
					onDone(err)
				} else {
					h.fail(err)
				}
				return
			}
			if onDone != nil {
				onDone(nil)
			}
			h.done()
		})
	}()
}

func (h *localBotHost) toggleUpkeep(botID, field string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.ToggleUpkeep(botID, field)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) setDistillModel(botID, provider, model string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.SetDistillModel(botID, provider, model)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) tidyUpMemory(botID string, onOK func(bots.TidyUpResult)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	go func() {
		res, err := mgr.TidyUpBotMemoryWithContext(context.Background(), botID)
		h.app.postOnUI(func() {
			if h.fail(err) {
				return
			}
			if onOK != nil {
				onOK(res)
			}
			h.done()
		})
	}()
}

func (h *localBotHost) undoTidyUp(botID string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.UndoTidyUp(botID)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) configureConnector(botID string, cfg bots.ConnectorConfig, secret string, onOK func(bots.ConnectorConfig)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	out, err := mgr.ConfigureConnector(botID, cfg, secret)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(out)
	}
	h.done()
}

func (h *localBotHost) removeConnectorByID(botID string, kind bots.ConnectorKind, id string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.RemoveConnectorByID(botID, kind, id)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) allowBlockedSender(botID, msgID, _, _, _ string, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.AllowBlockedSender(botID, msgID)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) addAllowedUser(botID string, user bots.AllowedUser, onOK func()) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	if h.fail(mgr.AddAllowedUser(botID, user)) {
		return
	}
	if onOK != nil {
		onOK()
	}
	h.done()
}

func (h *localBotHost) keepOnlyOwner(botID string, onOK func(removed int)) {
	mgr := h.mgr()
	if mgr == nil {
		return
	}
	removed, err := mgr.KeepOnlyOwner(botID)
	if h.fail(err) {
		return
	}
	if onOK != nil {
		onOK(removed)
	}
	h.done()
}

// Optional local-only capability sub-interfaces

func (h *localBotHost) supportsTemplates() bool { return true }

func (h *localBotHost) importFromDir(source, dir, ownerName, provider, model string) (*bots.Bot, bots.ImportCandidate, error) {
	mgr := h.mgr()
	if mgr == nil {
		return nil, bots.ImportCandidate{}, errBotsManagerUnavailable
	}
	return mgr.ImportFromDir(source, dir, ownerName, provider, model)
}

func (h *localBotHost) simulateInbound(ctx context.Context, ev bots.InboundEvent) (bots.InboundResult, error) {
	mgr := h.mgr()
	if mgr == nil {
		return bots.InboundResult{}, errBotsManagerUnavailable
	}
	return mgr.SimulateInbound(ctx, ev)
}

func (h *localBotHost) hasReusableConnector(kind bots.ConnectorKind) bool {
	mgr := h.mgr()
	if mgr == nil {
		return false
	}
	return mgr.HasReusableConnector(kind)
}

func (h *localBotHost) attachSharedConnector(botID string, kind bots.ConnectorKind) (bots.ConnectorConfig, error) {
	mgr := h.mgr()
	if mgr == nil {
		return bots.ConnectorConfig{}, errBotsManagerUnavailable
	}
	return mgr.AttachSharedConnector(botID, kind)
}

func (h *localBotHost) authorizeMCPConnectorWithID(ctx context.Context, botID string, kind bots.ConnectorKind, connectorID, mcpURL, customName string, openBrowser func(string) error) (bots.ConnectorConfig, error) {
	mgr := h.mgr()
	if mgr == nil {
		return bots.ConnectorConfig{}, errBotsManagerUnavailable
	}
	return mgr.AuthorizeMCPConnectorWithID(ctx, botID, kind, connectorID, mcpURL, customName, nil, openBrowser)
}

func (h *localBotHost) connectLocalCLIConnector(ctx context.Context, botID string, kind bots.ConnectorKind, mcpURL string, tokenReader func(context.Context, bots.ConnectorKind) (string, error)) (bots.ConnectorConfig, error) {
	mgr := h.mgr()
	if mgr == nil {
		return bots.ConnectorConfig{}, errBotsManagerUnavailable
	}
	return mgr.ConnectLocalCLIConnector(ctx, botID, kind, mcpURL, tokenReader)
}

func (h *localBotHost) enableCLIConnectors(botID string, kind bots.ConnectorKind, binaries []string) (bots.ConnectorConfig, error) {
	mgr := h.mgr()
	if mgr == nil {
		return bots.ConnectorConfig{}, errBotsManagerUnavailable
	}
	return mgr.EnableCLIConnectors(botID, kind, binaries)
}

func (h *localBotHost) configureConnectorWithEndpointSecrets(botID string, cfg bots.ConnectorConfig, defaultSecret string, endpointSecrets map[string]string) (bots.ConnectorConfig, error) {
	mgr := h.mgr()
	if mgr == nil {
		return bots.ConnectorConfig{}, errBotsManagerUnavailable
	}
	return mgr.ConfigureConnectorWithEndpointSecrets(botID, cfg, defaultSecret, endpointSecrets)
}

func (h *localBotHost) rotateWebhookSecret(botID string) (string, error) {
	mgr := h.mgr()
	if mgr == nil {
		return "", errBotsManagerUnavailable
	}
	return mgr.RotateWebhookSecret(botID)
}

func (h *localBotHost) reassignItem(fromBotID, itemID, targetBotOrMe string) (bool, error) {
	mgr := h.mgr()
	if mgr == nil {
		return false, errBotsManagerUnavailable
	}
	return mgr.ReassignItem(fromBotID, itemID, targetBotOrMe)
}

func (h *localBotHost) setBotAvatarFile(botID, srcPath string) (string, error) {
	mgr := h.mgr()
	if mgr == nil {
		return "", errBotsManagerUnavailable
	}
	return mgr.SetBotAvatarFile(botID, srcPath)
}

func (h *localBotHost) renderAgentsMD(b *bots.Bot) string {
	mgr := h.mgr()
	if mgr == nil || b == nil {
		return ""
	}
	return bots.RenderManagedAgentsMD(b, mgr.Store().BotDir(b.Slug))
}

func (h *localBotHost) pushWorkerPR(b *bots.Bot, wk bots.BotWorker, draft bool) {
	if h.app == nil {
		return
	}
	h.app.pushBotWorkerPRAsync(b, wk, draft)
}

func (h *localBotHost) moveWorkerToChat(botID, workerID, targetChatID string) error {
	mgr := h.mgr()
	if mgr == nil {
		return errBotsManagerUnavailable
	}
	return mgr.MoveWorkerToChat(botID, workerID, targetChatID)
}

func (h *localBotHost) supportsQuestions() bool { return true }

func (h *localBotHost) updateOfferConnectStatus(botID, chatID, msgID, status string) error {
	mgr := h.mgr()
	if mgr == nil {
		return errBotsManagerUnavailable
	}
	return mgr.UpdateOfferConnectStatus(botID, chatID, msgID, status)
}

func (h *localBotHost) acceptCreateBotOffer(botID, chatID, msgID, ownerName string) (*bots.Bot, error) {
	mgr := h.mgr()
	if mgr == nil {
		return nil, errBotsManagerUnavailable
	}
	return mgr.AcceptCreateBotOffer(botID, chatID, msgID, ownerName)
}

func (h *localBotHost) supportsMentions() bool    { return true }
func (h *localBotHost) supportsAttachments() bool { return true }

func (h *localBotHost) setGroupReplyMode(groupID, mode string) error {
	mgr := h.mgr()
	if mgr == nil {
		return errBotsManagerUnavailable
	}
	return mgr.SetGroupReplyMode(groupID, mode)
}

func (h *localBotHost) addAbility(botID, name, instructions string) error {
	mgr := h.mgr()
	if mgr == nil {
		return errBotsManagerUnavailable
	}
	return mgr.AddAbility(botID, name, instructions)
}

func (h *localBotHost) removeAbility(botID, name string) error {
	mgr := h.mgr()
	if mgr == nil {
		return errBotsManagerUnavailable
	}
	return mgr.RemoveAbility(botID, name)
}
