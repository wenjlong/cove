package coveui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var _ botHost = (*remoteBotHost)(nil)

// remoteBotHost adapts a paired remote cove-serve host to botHost without
// touching the local filesystem or introducing speculative optimistic writes.
type remoteBotHost struct {
	app    *App
	rw     *remoteWorkspace
	revSig *ui.Signal[int]

	snap         remote.BotsSnapshot
	loaded       bool
	unsupported  bool
	reconnecting bool
	errText      string
	refreshing   bool
	dirty        bool

	mu         sync.Mutex
	connecting bool
}

// remoteBotsCompat is a temporary compile shim kept solely so T1's untouched
// internal/ui/bots_modals.go compiles cleanly before T2 merges. Remove after
// T2 updates bots_modals.go to read host.agentCatalog()/host.repos() directly.
type remoteBotsCompat struct {
	snap        remote.BotsSnapshot
	loaded      bool
	activeBotID string
	activeChat  string
	viewKind    botViewKind
}

func (r *remoteWorkspace) ensureBots() *remoteBotsCompat {
	h := r.ensureBotsHost()
	if r.bots == nil {
		r.bots = &remoteBotsCompat{}
	}
	r.bots.snap = h.snap
	r.bots.loaded = h.loaded
	return r.bots
}

func (r *remoteWorkspace) refreshBots() {
	h := r.ensureBotsHost()
	if r.bots != nil && r.bots.activeBotID != "" {
		st := h.uiState()
		st.activeBotID = r.bots.activeBotID
		st.activeChat = r.bots.activeChat
		st.viewKind = r.bots.viewKind
		r.bots.activeBotID = ""
		r.bots.activeChat = ""
	}
	h.refresh()
}

// ensureBotsHost lazily creates this remote workspace's isolated remoteBotHost
// and per-host botsUIState.
func (r *remoteWorkspace) ensureBotsHost() *remoteBotHost {
	if r.botsUI == nil {
		r.botsUI = newBotsUIState()
	}
	if r.botsHost == nil {
		r.botsHost = &remoteBotHost{
			app:    r.app,
			rw:     r,
			revSig: ui.NewSignal(0),
		}
	}
	return r.botsHost
}

func (h *remoteBotHost) uiState() *botsUIState {
	if h == nil || h.rw == nil {
		return nil
	}
	if h.rw.botsUI == nil {
		h.rw.botsUI = newBotsUIState()
	}
	return h.rw.botsUI
}

func (h *remoteBotHost) bump() {
	if h != nil && h.revSig != nil {
		bumpSig(h.revSig)
	}
}

func (h *remoteBotHost) post(ctx context.Context, fn func()) {
	if h == nil || h.rw == nil || fn == nil {
		return
	}
	h.rw.post(ctx, fn)
}

func (h *remoteBotHost) applySnapshot(snap remote.BotsSnapshot) {
	st := h.uiState()
	h.snap = snap
	if h.rw != nil {
		if h.rw.bots == nil {
			h.rw.bots = &remoteBotsCompat{}
		}
		h.rw.bots.snap = snap
		h.rw.bots.loaded = h.loaded
	}
	if st == nil {
		h.bump()
		return
	}
	if len(snap.Bots) == 0 {
		st.activeBotID = ""
		st.activeChat = ""
		st.activeWkID = ""
	} else {
		cur := h.botByID(st.activeBotID)
		if cur == nil {
			cur = snap.Bots[0]
			st.activeBotID = cur.ID
			st.viewKind = botViewChat
			if len(cur.Chats) > 0 {
				st.activeChat = cur.Chats[0].ID
			}
		} else {
			foundChat := false
			for _, ch := range cur.Chats {
				if ch.ID == st.activeChat {
					foundChat = true
					break
				}
			}
			if !foundChat && len(cur.Chats) > 0 {
				st.activeChat = cur.Chats[0].ID
			}
		}
		if st.soulDraftBot != cur.ID {
			st.soulDraftBot = cur.ID
			if st.soulDraft == nil {
				st.soulDraft = ui.NewSignal(cur.Soul)
			} else {
				st.soulDraft.Set(cur.Soul)
			}
		}
		if st.heartbeatDraftBot != cur.ID {
			st.heartbeatDraftBot = cur.ID
			if st.heartbeatDraft == nil {
				st.heartbeatDraft = ui.NewSignal(cur.Heartbeat)
			} else {
				st.heartbeatDraft.Set(cur.Heartbeat)
			}
		}
	}

	activeBotID, activeChat := "", ""
	if h.app != nil && h.app.activePage == "bots" && h.app.remoteWorkspace() == h.rw && st.viewKind == botViewChat {
		activeBotID, activeChat = st.activeBotID, st.activeChat
	}
	seedOrUpdateUnread(st, snap.Bots, activeBotID, activeChat)
	h.bump()
}

func (h *remoteBotHost) connect(ctx context.Context, host remote.Host) {
	h.mu.Lock()
	if h.connecting {
		h.mu.Unlock()
		return
	}
	h.connecting = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.connecting = false
		h.mu.Unlock()
	}()

	delay := time.Second
	for ctx.Err() == nil {
		snap, err := host.BotsSnapshot(ctx)
		if err == nil {
			delay = time.Second
			h.post(ctx, func() {
				h.loaded = true
				h.unsupported = false
				h.reconnecting = false
				h.errText = ""
				h.applySnapshot(snap)
			})
			err = host.WatchBots(ctx, func(kind string) {
				h.post(ctx, func() {
					h.refresh()
				})
			})
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, remote.ErrBotsUnsupported) {
				h.post(ctx, func() {
					h.loaded = true
					h.unsupported = true
					h.reconnecting = false
					h.errText = ""
					h.bump()
				})
				return
			}
			if errors.Is(err, remote.ErrUnauthorized) {
				return
			}
			if err != nil {
				errMsg := err.Error()
				h.post(ctx, func() {
					h.reconnecting = true
					h.errText = errMsg
					h.bump()
				})
			}
		} else if errors.Is(err, remote.ErrBotsUnsupported) {
			h.post(ctx, func() {
				h.loaded = true
				h.unsupported = true
				h.reconnecting = false
				h.errText = ""
				h.bump()
			})
			return
		} else if errors.Is(err, remote.ErrUnauthorized) {
			return
		} else {
			errMsg := err.Error()
			h.post(ctx, func() {
				h.reconnecting = true
				h.errText = errMsg
				h.bump()
			})
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			if delay < 10*time.Second {
				delay *= 2
			}
		}
	}
}

func (h *remoteBotHost) runAction(fn func(ctx context.Context, host remote.Host) error, onOK func()) {
	if h == nil || h.rw == nil || h.rw.ctx == nil || h.rw.ctx.Err() != nil {
		return
	}
	ctx := h.rw.ctx
	host := h.rw.host
	go func() {
		err := fn(ctx, host)
		h.post(ctx, func() {
			if err != nil {
				if h.app != nil {
					h.app.showToast(err.Error())
				}
				h.bump()
				return
			}
			if onOK != nil {
				onOK()
			}
			h.refresh()
		})
	}()
}

// Identity & lifecycle

func (h *remoteBotHost) hostID() string {
	if h == nil || h.rw == nil {
		return ""
	}
	return h.rw.host.URL
}

func (h *remoteBotHost) hostLabel() string {
	if h == nil || h.rw == nil {
		return ""
	}
	if strings.TrimSpace(h.rw.host.Name) != "" {
		return h.rw.host.Name
	}
	if strings.TrimSpace(h.snap.HostName) != "" {
		return h.snap.HostName
	}
	return h.rw.host.URL
}

func (h *remoteBotHost) isRemote() bool { return true }

func (h *remoteBotHost) rev() *ui.Signal[int] {
	if h == nil {
		return nil
	}
	return h.revSig
}

func (h *remoteBotHost) status() botHostStatus {
	if h == nil {
		return botHostStatus{}
	}
	return botHostStatus{
		loaded:       h.loaded,
		unsupported:  h.unsupported,
		reconnecting: h.reconnecting,
		errText:      h.errText,
	}
}

func (h *remoteBotHost) retry() {
	if h == nil || h.rw == nil || h.rw.ctx == nil || h.rw.ctx.Err() != nil {
		return
	}
	h.mu.Lock()
	running := h.connecting
	h.mu.Unlock()
	if h.unsupported || !running {
		go h.connect(h.rw.ctx, h.rw.host)
		return
	}
	h.refresh()
}

func (h *remoteBotHost) refresh() {
	if h == nil || h.rw == nil || h.rw.ctx == nil || h.rw.ctx.Err() != nil {
		return
	}
	if h.refreshing {
		h.dirty = true
		return
	}
	h.refreshing = true
	h.dirty = false
	ctx := h.rw.ctx
	host := h.rw.host
	go func() {
		snap, err := host.BotsSnapshot(ctx)
		h.post(ctx, func() {
			h.refreshing = false
			switch {
			case err == nil:
				h.loaded = true
				h.unsupported = false
				h.reconnecting = false
				h.errText = ""
				h.applySnapshot(snap)
			case errors.Is(err, remote.ErrBotsUnsupported):
				h.loaded = true
				h.unsupported = true
				h.reconnecting = false
				h.errText = ""
				h.bump()
			case errors.Is(err, remote.ErrUnauthorized):
				// Leave session auth handling to the outer remote workspace.
			default:
				h.reconnecting = true
				h.errText = err.Error()
				h.bump()
			}
			if h.dirty {
				h.dirty = false
				h.refresh()
			}
		})
	}()
}

// Zero-copy reads

func (h *remoteBotHost) bots() []*bots.Bot {
	if h == nil {
		return nil
	}
	return h.snap.Bots
}

func (h *remoteBotHost) botByID(id string) *bots.Bot {
	if h == nil {
		return nil
	}
	for _, b := range h.snap.Bots {
		if b.ID == id {
			return b
		}
	}
	return nil
}

func (h *remoteBotHost) groups() []bots.BotGroup {
	if h == nil {
		return nil
	}
	return h.snap.Groups
}

func (h *remoteBotHost) groupByID(id string) *bots.BotGroup {
	if h == nil {
		return nil
	}
	for i := range h.snap.Groups {
		if h.snap.Groups[i].ID == id {
			return &h.snap.Groups[i]
		}
	}
	return nil
}

func (h *remoteBotHost) needsYouItems() []bots.BotItem {
	if h == nil {
		return nil
	}
	var out []bots.BotItem
	for _, b := range h.snap.Bots {
		if b == nil {
			continue
		}
		for _, it := range b.Items {
			if it.Status == bots.ItemNeedsYou && it.Resolved == "" {
				out = append(out, it)
			}
		}
	}
	return out
}

func (h *remoteBotHost) memoryEntries(botID string) []bots.MemoryEntry {
	b := h.botByID(botID)
	if b == nil {
		return nil
	}
	return b.Memories
}

func (h *remoteBotHost) goalBoard(botID string) bots.GoalBoard {
	if h == nil {
		return bots.GoalBoard{}
	}
	return h.snap.Goals[botID]
}

func (h *remoteBotHost) distillStatus(botID string) bots.DistillStatus {
	if h == nil {
		return bots.DistillStatus{}
	}
	return h.snap.DistillStatus[botID]
}

// connectorState looks up snap.ConnectorStatus under botID:kind (matching the
// existing internal/remote/bots_api.go keying).
func (h *remoteBotHost) connectorState(botID string, c bots.ConnectorConfig) string {
	if h == nil || botID == "" {
		return ""
	}
	state := h.snap.ConnectorStatus[botID+":"+string(c.Kind)]
	switch state {
	case "connected", "connecting", "offline", "paused", "retrying", "failed", "missingSecret", "missingAppID":
		return state
	default:
		return ""
	}
}

func (h *remoteBotHost) connectorConfig(botID string, kind bots.ConnectorKind) (bots.ConnectorConfig, bool) {
	return connectorConfigFromBot(h.botByID(botID), kind)
}

func (h *remoteBotHost) connectorConnected(botID string, kind bots.ConnectorKind) bool {
	b := h.botByID(botID)
	if b == nil {
		return false
	}
	for _, c := range b.Connectors {
		if c.Kind == kind && h.connectorConnectedConfig(botID, c) {
			return true
		}
	}
	return false
}

func (h *remoteBotHost) connectorConnectedConfig(botID string, c bots.ConnectorConfig) bool {
	if !c.Enabled {
		return false
	}
	st := h.connectorState(botID, c)
	return st == "" || st == "connected"
}

func (h *remoteBotHost) repos() []string {
	if h == nil {
		return nil
	}
	return h.snap.Repos
}

func (h *remoteBotHost) agentCatalog() ([]core.AgentInfo, bool) {
	if h == nil || h.rw == nil {
		return nil, false
	}
	if len(h.snap.Agents) > 0 {
		return h.snap.Agents, true
	}
	// Older cove-serve hosts omit Agents from /api/v1/bots/snapshot, so fall
	// back to /api/v1/snapshot.
	if len(h.rw.snapshot.Agents) > 0 {
		return h.rw.snapshot.Agents, true
	}
	if h.loaded && h.rw.started {
		return nil, true
	}
	return nil, false
}

func (h *remoteBotHost) permissionOptions(botID, workerID string, prov agent.Provider) []agent.PermissionOption {
	if h == nil {
		return nil
	}
	return h.snap.Modes[remote.BotModeKey(botID, workerID, prov)]
}

func (h *remoteBotHost) isRunActive(runKey string) bool {
	if h == nil {
		return false
	}
	return slices.Contains(h.snap.ActiveRuns, runKey)
}

// Structural safety invariants

// markdownWorkdir always returns empty for remote hosts so Markdown can never
// resolve relative paths against the local filesystem.
func (h *remoteBotHost) markdownWorkdir(_ *bots.Bot) string { return "" }

func (h *remoteBotHost) markdownOptions(a *App, _ *Thread) *markdown.Options {
	if a == nil {
		return nil
	}
	return a.remoteMarkdownOptions()
}

// Shared async worker diff loading

func (h *remoteBotHost) loadWorkerDiff(botID, workerID string, onResult func(files []*DiffFile, err error)) {
	if h == nil || h.rw == nil || h.rw.ctx == nil || h.rw.ctx.Err() != nil || onResult == nil {
		return
	}
	ctx := h.rw.ctx
	host := h.rw.host
	go func() {
		changes, err := host.BotWorkerDiff(ctx, botID, workerID)
		var out []*DiffFile
		if err == nil {
			for _, fc := range changes {
				name := filepath.Base(fc.Path)
				if name == "." || name == "/" || name == "" {
					name = fc.Path
				}
				out = append(out, newDiffFile(name, fc.Path, fc.ChangeKind, fc.OldContent, fc.NewContent))
			}
		}
		h.post(ctx, func() { onResult(out, err) })
	}()
}

// Core mutations

func (h *remoteBotHost) createBot(in bots.CreateBotInput, onOK func(b *bots.Bot)) {
	var created *bots.Bot
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		created, err = host.CreateBot(ctx, in)
		return err
	}, func() {
		if onOK != nil {
			onOK(created)
		}
	})
}

func (h *remoteBotHost) deleteBot(botID string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.DeleteBot(ctx, botID)
	}, onOK)
}

func (h *remoteBotHost) togglePause(botID string, onOK func(paused bool)) {
	var paused bool
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		paused, err = host.ToggleBotPause(ctx, botID)
		return err
	}, func() {
		if onOK != nil {
			onOK(paused)
		}
	})
}

func (h *remoteBotHost) setAgentAndModel(botID, provider, model, effort, serviceTier string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		_, err := host.PatchBot(ctx, botID, remote.BotPatchInput{
			Provider:    &provider,
			Model:       &model,
			Effort:      &effort,
			ServiceTier: &serviceTier,
		})
		return err
	}, onOK)
}

func (h *remoteBotHost) setPermissionMode(botID, mode string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		_, err := host.PatchBot(ctx, botID, remote.BotPatchInput{
			PermissionMode: &mode,
		})
		return err
	}, onOK)
}

func (h *remoteBotHost) updateAvatar(botID, avatarSpec string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		_, err := host.PatchBot(ctx, botID, remote.BotPatchInput{
			Avatar: &avatarSpec,
		})
		return err
	}, onOK)
}

func (h *remoteBotHost) setAllowedRepos(botID string, repos []string, onOK func()) {
	copied := slices.Clone(repos)
	h.runAction(func(ctx context.Context, host remote.Host) error {
		_, err := host.PatchBot(ctx, botID, remote.BotPatchInput{
			AllowedRepos: &copied,
		})
		return err
	}, onOK)
}

func (h *remoteBotHost) createChat(botID, title string, onOK func(ch bots.BotChat)) {
	var ch bots.BotChat
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		ch, err = host.CreateBotChat(ctx, botID, title)
		return err
	}, func() {
		if onOK != nil {
			onOK(ch)
		}
	})
}

func (h *remoteBotHost) deleteChat(botID, chatID string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.DeleteBotChat(ctx, botID, chatID)
	}, onOK)
}

// resetChatSession ignores clearMessages on remote hosts because cove-serve's
// POST /bots/{id}/chats/{chatID}/reset endpoint always resets the session
// without deleting chat history.
func (h *remoteBotHost) resetChatSession(botID, chatID string, _ bool, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.ResetBotChat(ctx, botID, chatID)
	}, onOK)
}

func (h *remoteBotHost) sendChatMessage(botID, chatID, text string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.SendBotChatMessage(ctx, botID, chatID, text)
	}, onOK)
}

func (h *remoteBotHost) cancelChat(botID, chatID string) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.CancelBotChat(ctx, botID, chatID)
	}, nil)
}

func (h *remoteBotHost) dispatchWorker(botID, chatID, repo, prompt string, onOK func(wk bots.BotWorker)) {
	var wk bots.BotWorker
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		wk, err = host.DispatchBotWorker(ctx, botID, remote.BotWorkerInput{
			ChatID: chatID,
			Repo:   repo,
			Prompt: prompt,
		})
		return err
	}, func() {
		if onOK != nil {
			onOK(wk)
		}
	})
}

func (h *remoteBotHost) sendWorkerMessage(botID, workerID, text string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.SendBotWorkerMessage(ctx, botID, workerID, text)
	}, onOK)
}

func (h *remoteBotHost) cancelWorker(botID, workerID string) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.CancelBotWorker(ctx, botID, workerID)
	}, nil)
}

func (h *remoteBotHost) createGroup(name string, memberBotIDs []string, replyMode string, onOK func(g bots.BotGroup)) {
	var g bots.BotGroup
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		g, err = host.CreateBotGroup(ctx, remote.BotGroupInput{
			Name:         name,
			MemberBotIDs: slices.Clone(memberBotIDs),
			RoutingMode:  replyMode,
		})
		return err
	}, func() {
		if onOK != nil {
			onOK(g)
		}
	})
}

func (h *remoteBotHost) deleteGroup(groupID string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.DeleteBotGroup(ctx, groupID)
	}, onOK)
}

func (h *remoteBotHost) sendGroupMessage(groupID, text string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.SendBotGroupMessage(ctx, groupID, text)
	}, onOK)
}

func (h *remoteBotHost) resolveItem(botID, itemID, decision string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.ResolveBotItem(ctx, botID, itemID, decision)
	}, onOK)
}

func (h *remoteBotHost) changeGoal(botID string, change bots.GoalChange, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.ChangeBotGoal(ctx, botID, change)
	}, onOK)
}

func (h *remoteBotHost) addAutomation(botID string, au bots.Automation, onOK func(bots.Automation)) {
	var out bots.Automation
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		out, err = host.AddBotAutomation(ctx, botID, au)
		return err
	}, func() {
		if onOK != nil {
			onOK(out)
		}
	})
}

// updateAutomation calls PATCH /bots/{id}/automations/{autoID}.
// Server quirk: handleUpdateBotAutomation skips Enabled (use toggleAutomation)
// and ignores empty Title/Prompt/Trigger/Schedule (cannot clear them), while
// unconditionally overwriting Precheck, SilentWhenOK, Once, RunAt, CronExpr,
// EventSource, and EventFilter.
func (h *remoteBotHost) updateAutomation(botID, autoID string, au bots.Automation, onOK func(bots.Automation)) {
	var out bots.Automation
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		out, err = host.UpdateBotAutomation(ctx, botID, autoID, au)
		return err
	}, func() {
		if onOK != nil {
			onOK(out)
		}
	})
}

func (h *remoteBotHost) deleteAutomation(botID, autoID string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.DeleteBotAutomation(ctx, botID, autoID)
	}, onOK)
}

func (h *remoteBotHost) toggleAutomation(botID, autoID string, onOK func(enabled bool)) {
	var enabled bool
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		enabled, err = host.ToggleBotAutomation(ctx, botID, autoID)
		return err
	}, func() {
		if onOK != nil {
			onOK(enabled)
		}
	})
}

func (h *remoteBotHost) runAutomation(botID, autoID string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.RunBotAutomation(ctx, botID, autoID)
	}, onOK)
}

func (h *remoteBotHost) updateSoul(botID, soul string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		_, err := host.PatchBot(ctx, botID, remote.BotPatchInput{Soul: &soul})
		return err
	}, onOK)
}

func (h *remoteBotHost) updateHeartbeat(botID, heartbeat string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		_, err := host.PatchBot(ctx, botID, remote.BotPatchInput{Heartbeat: &heartbeat})
		return err
	}, onOK)
}

func (h *remoteBotHost) addMemory(botID, fact string, onOK func(bots.MemoryEntry)) {
	var entry bots.MemoryEntry
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		entry, err = host.AddBotMemory(ctx, botID, fact)
		return err
	}, func() {
		if onOK != nil {
			onOK(entry)
		}
	})
}

func (h *remoteBotHost) updateMemory(botID, memID, fact string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.UpdateBotMemory(ctx, botID, memID, fact)
	}, onOK)
}

func (h *remoteBotHost) forgetMemory(botID, memID string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.ForgetBotMemory(ctx, botID, memID)
	}, onOK)
}

func (h *remoteBotHost) toggleUpkeep(botID, field string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		_, err := host.PatchBot(ctx, botID, remote.BotPatchInput{ToggleUpkeep: &field})
		return err
	}, onOK)
}

func (h *remoteBotHost) setDistillModel(botID, provider, model string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		_, err := host.PatchBot(ctx, botID, remote.BotPatchInput{
			DistillProvider: &provider,
			DistillModel:    &model,
		})
		return err
	}, onOK)
}

func (h *remoteBotHost) tidyUpMemory(botID string, onOK func(bots.TidyUpResult)) {
	var res bots.TidyUpResult
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		res, err = host.TidyUpBotMemory(ctx, botID)
		return err
	}, func() {
		if onOK != nil {
			onOK(res)
		}
	})
}

func (h *remoteBotHost) undoTidyUp(botID string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.UndoBotMemoryTidyUp(ctx, botID)
	}, onOK)
}

func (h *remoteBotHost) configureConnector(botID string, cfg bots.ConnectorConfig, secret string, onOK func(bots.ConnectorConfig)) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.ConfigureBotConnector(ctx, botID, cfg, secret)
	}, func() {
		if onOK != nil {
			onOK(cfg)
		}
	})
}

func (h *remoteBotHost) removeConnectorByID(botID string, kind bots.ConnectorKind, id string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.RemoveBotConnectorByID(ctx, botID, kind, id)
	}, onOK)
}

func (h *remoteBotHost) allowBlockedSender(botID, msgID, channel, senderID, label string, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.AllowBlockedBotSender(ctx, botID, remote.BotAllowBlockedInput{
			MessageID: msgID,
			Channel:   channel,
			SenderID:  senderID,
			Label:     label,
		})
	}, onOK)
}

func (h *remoteBotHost) addAllowedUser(botID string, user bots.AllowedUser, onOK func()) {
	h.runAction(func(ctx context.Context, host remote.Host) error {
		return host.AddBotAllowedUser(ctx, botID, user)
	}, onOK)
}

func (h *remoteBotHost) keepOnlyOwner(botID string, onOK func(removed int)) {
	var removed int
	h.runAction(func(ctx context.Context, host remote.Host) error {
		var err error
		removed, err = host.KeepOnlyBotOwner(ctx, botID)
		return err
	}, func() {
		if onOK != nil {
			onOK(removed)
		}
	})
}
