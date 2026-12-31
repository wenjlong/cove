package coveui

import (
	"cove/internal/bots"

	"github.com/egoist/mygo/ui"
)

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
