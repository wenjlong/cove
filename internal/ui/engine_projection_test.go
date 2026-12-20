package coveui

import (
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestProjectCoreThreadPreservesSidecarsAndUpdatesDomainFields(t *testing.T) {
	term := &terminal.Terminal{}
	diffFile := &DiffFile{Name: "app.go", Path: "app.go"}
	textSig := ui.NewSignal("old")
	doneSig := ui.NewSignal(false)
	statusSig := ui.NewSignal(StatusReady)

	existing := &Thread{
		ID:           "th-1",
		RepoID:       "repo-1",
		Title:        "Old Title",
		Status:       StatusReady,
		Term:         term,
		TerminalLogs: []string{"$ echo hi"},
		Files:        []*DiffFile{diffFile},
		statusSig:    statusSig,
		Messages: []*Message{{
			ID:           "m-1",
			Text:         "old",
			ThinkingLive: true,
			WorkOpen:     true,
			PlanOpen:     true,
			Reasoning:    &ReasoningBlock{ID: "r-1", Open: true, Steps: []string{"step 1"}},
			Tools:        &ToolCallGroup{ID: "tg-1", Label: "Tools", Open: true, Items: []*ToolCallItem{{ID: "tc-1", Open: true}}},
			mdDisplayIn:  "cached-in",
			mdDisplayOut: "cached-out",
			textSig:      textSig,
			doneSig:      doneSig,
			InlineDiff:   &InlineDiffBlock{Paths: []string{"app.go"}},
		}},
	}

	now := time.Now().UTC()
	src := core.Thread{
		ID:              "th-1",
		RepoID:          "repo-1",
		Title:           "Updated Title",
		CustomTitle:     "My Task",
		Branch:          "feat/proj",
		BaseBranch:      "main",
		WorktreePath:    "/tmp/wt",
		Workspace:       "worktree",
		Provider:        "codex",
		Model:           "GPT-5",
		ModelID:         "gpt-5",
		Effort:          "high",
		ServiceTier:     "fast",
		ContextWindowID: "200k",
		ContextUsed:     120,
		ContextWindow:   1000,
		Status:          "running",
		Unread:          true,
		Pinned:          true,
		UpdatedAt:       now,
		Goal:            &config.SavedGoal{Objective: "Finish projection", Status: "active"},
		Tasks:           []agent.BackgroundTask{{ID: "bg-1", Label: "watch"}},
		ReviewNotes:     []config.SavedReviewNote{{ID: "rn-1", Text: "looks good"}},
		QueuedMessages:  []core.Message{{ID: "q-1", Role: "user", Text: "follow up"}},
		Messages: []core.Message{{
			ID:                "m-1",
			Role:              "assistant",
			Text:              "new text",
			IsStreaming:       false,
			ReasoningDuration: "2s",
			ReasoningSteps:    []string{"step 1", "step 2"},
			PlanSteps:         []core.PlanStep{{Title: "Do it", Status: "done"}},
			Tools:             []core.ToolCall{{ID: "tc-1", Kind: "command", Label: "go test", Output: "ok"}},
			Usage:             &config.SavedUsage{InputTokens: 100, OutputTokens: 20, ContextUsed: 120, ContextWindow: 1000},
			Suggestions:       []string{"run lint"},
			CreatedPR:         &config.SavedPRBadge{Repo: "acme/app", Number: "7", URL: "https://github.com/acme/app/pull/7"},
		}},
	}

	got := projectCoreThread(existing, src)
	if got != existing {
		t.Fatal("expected in-place update to preserve Thread identity")
	}
	if got.Term != term || len(got.Files) != 1 || got.Files[0] != diffFile || len(got.TerminalLogs) != 1 {
		t.Fatal("thread UI sidecars were not preserved")
	}
	if got.Status != StatusRunning || got.statusSig.Peek() != StatusRunning {
		t.Fatalf("status/statusSig = (%v, %v), want StatusRunning", got.Status, got.statusSig.Peek())
	}
	if got.CustomTitle != "My Task" || got.ServiceTier != "fast" || got.ContextUsed != 120 || got.goal == nil || got.goal.Objective != "Finish projection" || len(got.tasks) != 1 || len(got.ReviewNotes) != 1 || len(got.Queue) != 1 {
		t.Fatalf("domain fields not projected: %+v", got)
	}
	m := got.Messages[0]
	if m.Text != "new text" || m.ThinkingLive || m.textSig.Peek() != "new text" || !m.doneSig.Peek() {
		t.Fatalf("message text/signals mismatch: %+v", m)
	}
	if !m.WorkOpen || !m.PlanOpen || !m.Reasoning.Open || !m.Tools.Open || !m.Tools.Items[0].Open || m.InlineDiff == nil || m.mdDisplayIn != "cached-in" {
		t.Fatal("message UI sidecars were not preserved")
	}
	if m.Usage == nil || m.Usage.TotalTokens != 0 || m.Usage.InputTokens != 100 || len(m.Suggestions) != 1 || m.CreatedPR == nil || m.CreatedPR.Number != "7" {
		t.Fatalf("message metadata not projected: %+v", m)
	}
}

func TestSyncThreadsFromEnginePreservesDemoFixtures(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	a.DisableLiveTerminal()
	demo := &Thread{ID: "demo-1", Title: "Demo", IsDemo: true}
	real := &Thread{ID: "real-1", Title: "Old Real", TerminalLogs: []string{"kept"}}
	a.Threads = []*Thread{demo, real}

	eng := a.ensureEngine()
	eng.SyncThreadMeta([]core.Thread{{ID: "real-1", Title: "New Real", Provider: "claude", Status: "ready"}})

	a.syncThreadsFromEngine()
	if len(a.Threads) != 2 {
		t.Fatalf("len(Threads) = %d, want 2", len(a.Threads))
	}
	var foundDemo, foundReal bool
	for _, th := range a.Threads {
		if th.ID == "demo-1" && th.IsDemo {
			foundDemo = true
		}
		if th.ID == "real-1" && th.Title == "New Real" && len(th.TerminalLogs) == 1 && th.TerminalLogs[0] == "kept" {
			foundReal = true
		}
	}
	if !foundDemo || !foundReal {
		t.Fatalf("unexpected threads after sync: demo=%v real=%v (%+v)", foundDemo, foundReal, a.Threads)
	}
}

func TestProjectCoreApprovalStateAndEngineEventObserver(t *testing.T) {
	a, tt := newHeadlessApp(false, "en")
	a.DisableLiveTerminal()
	tool := &ToolCallItem{ID: "tc-1", Kind: "command", Label: "echo hi"}
	ap := &ApprovalCard{ID: "ap-ui", HookApprovalID: "hk-1", ToolID: "tc-1", State: ApprovalPending}
	th := &Thread{
		ID:     "th-1",
		Status: StatusWaiting,
		Messages: []*Message{{
			ID:           "m-1",
			ThinkingLive: true,
			Tools:        &ToolCallGroup{ID: "tg-1", Items: []*ToolCallItem{tool}},
			Approvals:    []*ApprovalCard{ap},
		}},
	}
	a.Threads = []*Thread{th}

	if !projectCoreApprovalState(th, core.Approval{ID: "ap-core", HookApprovalID: "hk-1", Decision: "approved"}) {
		t.Fatal("expected projectCoreApprovalState to match by HookApprovalID")
	}
	if ap.State != ApprovalApproved || tool.Approval != "approved" || th.Status != StatusRunning {
		t.Fatalf("unexpected state after approval projection: card=%v tool=%q status=%v", ap.State, tool.Approval, th.Status)
	}

	a.onEngineAgentEvent("th-1", "m-1", agent.Event{Kind: agent.EventLog, Text: "$ go test"})
	a.onEngineAgentEvent("th-1", "m-1", agent.Event{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{{ID: "bg-1", Label: "watch"}}})
	tt.Frame()
	if len(th.TerminalLogs) != 1 || th.TerminalLogs[0] != "$ go test" {
		t.Fatalf("TerminalLogs = %v, want [$ go test]", th.TerminalLogs)
	}
	if len(th.tasks) != 1 || th.tasks[0].ID != "bg-1" {
		t.Fatalf("tasks = %+v, want [bg-1]", th.tasks)
	}
}
