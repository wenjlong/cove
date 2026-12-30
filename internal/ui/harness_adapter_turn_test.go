package coveui

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"cove/internal/agent"
	"cove/internal/agent/agenttest"
	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

type forbiddenLegacyRunner struct {
	calls atomic.Int32
}

func (r *forbiddenLegacyRunner) Start(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
	r.calls.Add(1)
	return nil, errors.New("legacy runner must not run for adapter-backed desktop turns")
}

// TestDesktopTurnRoutesDirectlyThroughInjectedHarnessAdapter proves the
// desktop host passes its injected Registry straight to Engine: the turn is
// executed by the adapter's BeginTurn seam without any legacy Runner callback
// or test-only overlay.
func TestDesktopTurnRoutesDirectlyThroughInjectedHarnessAdapter(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()

	fake := agenttest.NewFakeFor("claude")
	if fake == nil {
		t.Fatal("missing claude fixture adapter")
	}
	app.engineMu.Lock()
	app.Harnesses = harnesstest.NewRegistry(fake)
	app.engineMu.Unlock()
	legacy := &forbiddenLegacyRunner{}
	app.Runner = legacy

	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	fake.QueueTurn(harnesstest.TurnScript{
		Events:     []harness.Event{harness.TextDelta{Text: "Adapter reply"}},
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	})
	tab.ComposerInput = "Hello adapter"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)

	frameUntil(t, tester, "desktop adapter turn", func() bool {
		return th.Status == StatusReady && len(th.Messages) >= 2 &&
			th.Messages[len(th.Messages)-1].Text == "Adapter reply"
	})
	if got := legacy.calls.Load(); got != 0 {
		t.Fatalf("legacy runner Start called %d time(s), want 0", got)
	}
	req, ok := fake.LastTurnRequest()
	if !ok {
		t.Fatal("injected adapter did not receive BeginTurn")
	}
	if req.ThreadID != th.ID || req.Prompt != "Hello adapter" {
		t.Fatalf("adapter turn request = %+v", req)
	}
}
