package coveui

import (
	"context"
	"slices"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
)

// commitThreadMutation runs a typed semantic thread mutation through the
// workspace seam. A failed mutation restores visible state from the last
// committed canonical read and surfaces localized feedback instead of leaving
// speculative UI state visible. Callers apply the returned canonical values to
// their transient view.
func (a *App) commitThreadMutation(th *Thread, fn func(workspaceMutator) (core.Thread, error)) (core.Thread, bool) {
	if a == nil || th == nil || th.ID == "" {
		return core.Thread{}, false
	}
	updated, err := a.withEngineThreadEchoMuted(func() (core.Thread, error) {
		return fn(a.workspaceMutator())
	})
	if err != nil {
		if a.workspaceReader().HasThread(th.ID) {
			a.syncThreadView(th.ID, true)
		}
		a.toast(a.t("toast.threadUpdateFailed"))
		a.markChat()
		a.markSidebar()
		a.markTabs()
		return core.Thread{}, false
	}
	return updated, true
}

func applyThreadTitleView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	th.Title = src.Title
	th.CustomTitle = src.CustomTitle
}

func applyThreadGeneratedTitleView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	th.Title = src.Title
}

func applyThreadModelView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	th.Provider = Provider(src.Provider)
	th.ModelID = src.ModelID
	th.ModelLabel = src.Model
	th.Effort = src.Effort
	th.ServiceTier = src.ServiceTier
	th.ServiceTiers = slices.Clone(src.ServiceTiers)
	th.CurrentTier = src.CurrentTier
	th.ContextWindowID = src.ContextWindowID
	th.ContextOptions = cloneContextWindowConfig(src.ContextOptions)
	th.ContextUsed = src.ContextUsed
	th.ContextWindow = src.ContextWindow
	th.Mode = src.PermissionMode
}

func applyThreadPermissionView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	th.Mode = src.PermissionMode
}

func applyThreadSessionView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	th.SessionID = src.SessionID
	th.ForkPending = src.ForkPending
	th.ServiceTiers = slices.Clone(src.ServiceTiers)
	th.CurrentTier = src.CurrentTier
	th.ContextOptions = cloneContextWindowConfig(src.ContextOptions)
	th.ContextWindow = src.ContextWindow
	th.ContextUsed = src.ContextUsed
	th.AvailableCommands = slices.Clone(src.AvailableCommands)
	th.cacheGeneration = src.CacheGeneration
	if src.Goal != nil {
		g := agent.Goal(*src.Goal)
		th.goal = &g
	} else {
		th.goal = nil
	}
}

func applyThreadGoalView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	if src.Goal != nil {
		g := agent.Goal(*src.Goal)
		th.goal = &g
	} else {
		th.goal = nil
	}
}

func applyThreadHandoffView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	th.HandoffSource = src.HandoffSource
	th.HandoffGoal = src.HandoffGoal
}

func applyThreadSessionConfigView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	th.ServiceTier = src.ServiceTier
	th.ServiceTiers = slices.Clone(src.ServiceTiers)
	th.CurrentTier = src.CurrentTier
	th.ContextOptions = cloneContextWindowConfig(src.ContextOptions)
	th.ContextWindow = src.ContextWindow
}

// setThreadPermissionUI commits a permission-mode change through the seam and
// applies the returned canonical mode to the transient view.
func (a *App) setThreadPermissionUI(th *Thread, mode string) bool {
	if th == nil {
		return false
	}
	updated, ok := a.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadPermission(context.Background(), th.ID, mode)
	})
	if !ok {
		return false
	}
	applyThreadPermissionView(th, updated)
	a.markThreadViewSynced(th.ID)
	return true
}

// setThreadGeneratedTitleUI commits a generated-title change through the seam
// and applies the returned canonical title to the transient view.
func (a *App) setThreadGeneratedTitleUI(th *Thread, title string) bool {
	if th == nil {
		return false
	}
	updated, ok := a.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadGeneratedTitle(context.Background(), th.ID, title)
	})
	if !ok {
		return false
	}
	applyThreadGeneratedTitleView(th, updated)
	a.markThreadViewSynced(th.ID)
	return true
}

// resetThreadAgentSession clears the canonical session/fork binding and
// session-scoped metadata, then resets ephemeral desktop agent-session state.
func (a *App) resetThreadAgentSession(th *Thread) bool {
	if a == nil || th == nil {
		return false
	}
	updated, ok := a.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadSession(context.Background(), th.ID, "", false)
	})
	if !ok {
		return false
	}
	applyThreadSessionView(th, updated)
	a.markThreadViewSynced(th.ID)
	a.discardGoalControls(th, true)
	th.resetAgentSessionEphemeral()
	return true
}

// resetAgentSessionEphemeral clears UI-only state tied to the previous agent
// session. Canonical session, goal, tier, context, and cache metadata is owned
// by the Workspace Engine mutation.
func (t *Thread) resetAgentSessionEphemeral() {
	if t == nil {
		return
	}
	t.cancelPendingTUISync()
	t.SessionMode = ""
	t.goalFallback = ""
	t.goalUnsupported = false
	t.resumeOnQuota = false
	t.pendingGoal = ""
	t.AgentTermCmd = ""
	t.AgentTermErr = ""
	t.tuiUsed = false
	t.tuiStartedAt = time.Time{}
	t.syncEphemeralSidecar()
}
