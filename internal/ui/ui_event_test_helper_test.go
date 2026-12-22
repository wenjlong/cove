package coveui

import "cove/internal/agent"

// applyAgentEvent is a test-only compatibility helper for existing UI
// rendering tests. Production turns apply events through *core.Engine's
// desktop hooks or the background-run client path; behavioural coverage for
// the real seam lives in the WorkspaceBackend contract and App->Engine tests.
func (a *App) applyDesktopEventForTest(th *Thread, msg *Message, ev agent.Event, beforeDiffSnap map[string]string, hasDiffBaseline bool) {
	a.applyBackgroundClientEvent(th, msg, ev, turnDiffBaseline{Snap: beforeDiffSnap, Valid: hasDiffBaseline})
}
