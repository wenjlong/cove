package coveui

import (
	"strings"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/harness"
)

// handleOutOfBandInteraction routes adapter interaction requests that do not
// belong to a Cove thread. Bot sessions keep their interactive Needs-You cards
// and unattended auto-approval/deny policy on the desktop host.
func (a *App) handleOutOfBandInteraction(req harness.InteractionRequest, resolve core.OutOfBandInteractionResolver) bool {
	if a == nil || req.Kind != harness.InteractionApproval || req.Approval == nil {
		return false
	}
	if !isBotApprovalThread(req.ThreadID) {
		return false
	}
	a.postOnUI(func() {
		a.handleBotOutOfBandApproval(req, resolve)
	})
	return true
}

func isBotApprovalThread(threadID string) bool {
	threadID = strings.TrimSpace(threadID)
	return strings.HasPrefix(threadID, "bot::") ||
		strings.HasPrefix(threadID, "bot-wk::") ||
		strings.HasPrefix(threadID, "bot-grp::")
}

func (a *App) storeOOBBotApprovalResolver(id string, resolve core.OutOfBandInteractionResolver) {
	if a == nil || id == "" || resolve == nil {
		return
	}
	a.oobApprovalMu.Lock()
	if a.oobApprovalResolvers == nil {
		a.oobApprovalResolvers = map[string]core.OutOfBandInteractionResolver{}
	}
	a.oobApprovalResolvers[id] = resolve
	a.oobApprovalMu.Unlock()
}

func (a *App) takeOOBBotApprovalResolver(id string) core.OutOfBandInteractionResolver {
	if a == nil || id == "" {
		return nil
	}
	a.oobApprovalMu.Lock()
	defer a.oobApprovalMu.Unlock()
	resolve := a.oobApprovalResolvers[id]
	delete(a.oobApprovalResolvers, id)
	return resolve
}

func resolveOutOfBandApproval(resolve core.OutOfBandInteractionResolver, req harness.InteractionRequest, allow bool) {
	if resolve == nil {
		return
	}
	decision := harness.ApprovalDeny
	if allow {
		decision = harness.ApprovalAllowOnce
		if req.Approval != nil && len(req.Approval.Options) > 0 {
			found := false
			for _, option := range req.Approval.Options {
				if option == harness.ApprovalAllowOnce {
					found = true
					break
				}
			}
			if !found {
				if option := req.Approval.Options[0]; option != harness.ApprovalDeny {
					decision = option
				}
			}
		}
	}
	_, _ = resolve(harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: decision}})
}

func approvalRequestCommand(req harness.ApprovalRequest) string {
	for _, param := range req.Params {
		key := strings.ToLower(strings.TrimSpace(param.Key))
		if (key == "command" || key == "cmd") && strings.TrimSpace(param.Value) != "" {
			return strings.TrimSpace(param.Value)
		}
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(req.Headline), "Run "))
}

func approvalRequestTool(req harness.ApprovalRequest) string {
	for _, param := range req.Params {
		if strings.EqualFold(strings.TrimSpace(param.Key), "tool") && strings.TrimSpace(param.Value) != "" {
			return strings.TrimSpace(param.Value)
		}
	}
	return ""
}

func (a *App) handleBotOutOfBandApproval(req harness.InteractionRequest, resolve core.OutOfBandInteractionResolver) {
	approval := req.Approval
	if approval == nil {
		resolveOutOfBandApproval(resolve, req, false)
		return
	}
	mgr := a.ensureBotsManager()
	if mgr == nil {
		resolveOutOfBandApproval(resolve, req, false)
		return
	}
	target, ok := parseBotApprovalTarget(req.ThreadID)
	if !ok {
		resolveOutOfBandApproval(resolve, req, false)
		return
	}
	b := mgr.BotByID(target.botID)
	if b == nil {
		resolveOutOfBandApproval(resolve, req, false)
		return
	}
	command := approvalRequestCommand(*approval)
	if target.unattended {
		prov := agent.ParseProvider(b.Provider)
		mode := bots.ParsePermissionMode(prov, b.PermissionMode)
		allow := bots.IsSelfManagementCommand(command) || bots.AutoAllowsApprovals(b.PermissionMode, prov, mode)
		resolveOutOfBandApproval(resolve, req, allow)
		return
	}
	headline := command
	if headline == "" {
		headline = strings.TrimSpace(approval.Headline)
	}
	if headline == "" {
		if tool := approvalRequestTool(*approval); tool != "" {
			headline = a.tf("bots.hook.toolCall", map[string]any{"tool": tool})
		} else {
			headline = a.t("bots.hook.toolApproval")
		}
	}
	detail := command
	if detail == "" {
		detail = strings.TrimSpace(approval.Note)
	}
	if detail == "" {
		detail = strings.TrimSpace(approval.Headline)
	}
	chatID, workerID, groupID, origin := resolveBotApprovalContext(mgr, b, target, "Hook PreToolUse")
	promptTitle := a.tf("bots.hook.promptTitle", map[string]any{"headline": headline})
	approvalID := strings.TrimSpace(req.Ref.ID)
	if approvalID == "" {
		resolveOutOfBandApproval(resolve, req, false)
		return
	}
	a.storeOOBBotApprovalResolver(approvalID, resolve)
	it, err := mgr.CreateItem(b.ID, bots.BotItem{
		Kind:           bots.ItemKindApproval,
		Title:          promptTitle,
		Detail:         detail,
		Origin:         origin,
		HookApprovalID: approvalID,
		ChatID:         chatID,
		WorkerID:       workerID,
		Suggestions:    []string{a.t("bots.hook.allow"), a.t("bots.hook.deny")},
	})
	if err != nil {
		a.takeOOBBotApprovalResolver(approvalID)
		resolveOutOfBandApproval(resolve, req, false)
		return
	}
	appendBotApprovalMessage(mgr, b, groupID, chatID, promptTitle, it.ID)
	a.markSidebar()
	a.markBots()
}
