package coveui

import (
	"time"

	"cove/internal/agent"
)

func (t *Thread) goalSeconds(now time.Time) int64 {
	sec := t.goal.TimeUsedSeconds
	since := t.goalAt
	if t.StartedAt.After(since) {
		since = t.StartedAt
	}
	if t.goal.Status == "active" && engineTurnActiveAt(t) && !since.IsZero() {
		sec += max(0, int64(now.Sub(since)/time.Second))
	}
	return sec
}

func (t *Thread) finishGoalTurn() {
	t.pendingGoal = ""
	if t.goal == nil || t.goal.Status != "active" || !engineTurnActiveAt(t) {
		return
	}
	snapshot := *t.goal
	snapshot.TimeUsedSeconds = t.goalSeconds(time.Now())
	t.goal = &snapshot
}

func goalStatusKey(provider Provider, status string) string {
	if provider == ProviderClaude && status == "complete" {
		return "goal.inferred"
	}
	return "goal." + status
}

// Only an explicit, in-memory request can start a turn. Never carry it
// through a restart, a session switch, another turn or a change of provider.
func (a *App) resumeLimitedGoals(reading agent.Quota) {
	if !a.quota.tracked[ProviderCodex] || len(reading.Windows) == 0 || !a.CLIStatus[agent.ProviderCodex].Installed || a.Runner == nil {
		return
	}
	for _, window := range reading.Windows {
		if window.UsedPercent >= 100 {
			return
		}
	}
	for _, t := range a.threads() {
		if !t.resumeOnQuota || t.Provider != ProviderCodex || t.goal == nil || t.goal.Status != "usageLimited" {
			continue
		}
		t.resumeOnQuota = false
		if busy, _ := threadActiveRun(t); busy || !a.engineBackedThread(t) || t.Status != StatusReady || t.SessionID == "" || t.ForkPending || len(t.Queue) > 0 || a.isRemovingWorktree(t) {
			continue
		}
		a.dispatchPromptToThread(nil, t, "/goal resume", nil, nil)
		a.markChat()
	}
}
