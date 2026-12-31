package coveui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
)

func TestLiveWorkLogCanCollapseAndReExpandDuringExecution(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	msg := &Message{
		ID:           "m-live-collapse",
		ThinkingLive: true,
	}
	th.Status = StatusRunning
	th.Messages = []*Message{
		{ID: "m-live-u", IsUser: true, Text: "Inspect issue 810"},
		msg,
	}

	// Simulate streaming reasoning + tool/command events while the turn is still running.
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventThinking, Text: "Reasoning body while running"}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:       agent.EventToolStart,
		ToolID:     "tc-live-1",
		ToolKind:   "command",
		ToolLabel:  "run_command gh issue view 810",
		ToolDetail: "issue details output",
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:       agent.EventToolStart,
		ToolID:     "tc-live-2",
		ToolKind:   "file",
		ToolLabel:  "read_file README.md",
		ToolDetail: "# README",
	}, nil, false)
	tester.Frame()

	// Outer work-log and tool rail start expanded during live execution; nested Reasoning defaults collapsed.
	if !tester.HasExactText(shortModelTag(th)) {
		t.Error("the session row should restore its model tag when the waiting badge clears")
	}
	if tester.HasText("Reasoning body while running") {
		t.Fatalf("expected live reasoning body collapsed by default")
	}
	if !tester.HasText("正在运行 gh issue view 810") {
		t.Fatalf("expected live semantic tool row visible initially")
	}

	// 1. Expand and re-collapse nested Reasoning while still running.
	if err := tester.Click("推理"); err != nil {
		t.Fatalf("click 推理 to expand during execution: %v", err)
	}
	if !tester.HasText("Reasoning body while running") {
		t.Fatalf("expected reasoning body expanded after clicking 推理 during execution")
	}
	if err := tester.Click("推理"); err != nil {
		t.Fatalf("click 推理 to re-collapse during execution: %v", err)
	}
	if tester.HasText("Reasoning body while running") {
		t.Fatalf("expected reasoning body re-collapsed after second click")
	}

	// 2. Collapse Level-1 tool group while still running, stream another tool, verify it stays collapsed.
	groupSummary := "正在调用 2 个工具"
	if err := tester.Click(groupSummary); err != nil {
		t.Fatalf("click tool summary header to collapse during execution: %v", err)
	}
	if msg.Tools.Open || tester.HasText("正在运行 gh issue view 810") {
		t.Fatalf("expected tool rail collapsed after clicking %q during execution (Open=%v)", groupSummary, msg.Tools.Open)
	}
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:      agent.EventToolStart,
		ToolID:    "tc-live-3",
		ToolKind:  "command",
		ToolLabel: "run_command git status --short && go test ./internal/...",
	}, nil, false)
	tester.Frame()
	if msg.Tools.Open || tester.HasText("正在运行 gh issue view 810") {
		t.Fatalf("expected user-collapsed tool rail to stay collapsed as new tools stream in")
	}
	// While collapsed, the actively running command previews right beside the summary header.
	if !tester.HasText("正在运行 git status --short && go test ./internal/...") {
		t.Fatalf("expected live active command preview beside collapsed summary header")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		app.ThemeMode = 2
		tester.Frame()
		tester.Advance(650 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-live-shimmer-collapsed-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-live-shimmer-collapsed-light-zh.png"), tester.Image())
	}

	// Re-expand Level-1 tool group by clicking the right-hand shimmering command preview (verifies full-row hit target).
	updatedSummary := "正在调用 3 个工具"
	if err := tester.Click("正在运行 git status --short && go test ./internal/..."); err != nil {
		t.Fatalf("click live preview on right side of full-width header to re-expand: %v", err)
	}
	if !msg.Tools.Open || !tester.HasText("正在运行 gh issue view 810") {
		t.Fatalf("expected tool rail re-expanded after clicking right side of header")
	}

	// 3. Collapse and re-expand outer Level-0 "工作中…" header while still running.
	clickDuringOutput(t, tester, "工作中…", func() {
		app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventToolUpdate, ToolID: "tc-live-3", ToolDetail: "Sample output"}, nil, false)
	})
	if tester.HasText(updatedSummary) {
		t.Fatalf("expected outer live work-log collapsed after clicking 工作中…")
	}
	if err := tester.Click("工作中…"); err != nil {
		t.Fatalf("click 工作中… to re-expand outer live work-log: %v", err)
	}
	if !tester.HasText(updatedSummary) {
		t.Fatalf("expected outer live work-log re-expanded after second click")
	}
}

type mockInteractiveApprovalRunner struct {
	mu           sync.Mutex
	gotDecisions []agent.ApprovalDecision
}

func (r *mockInteractiveApprovalRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	decisionCh := make(chan agent.ApprovalDecision, 1)
	cancelCtx, cancel := context.WithCancel(ctx)

	go func() {
		defer close(done)
		onEvent(agent.Event{
			Kind:       agent.EventToolStart,
			ToolID:     "call-pr-1",
			ToolKind:   "search",
			ToolLabel:  "run_command gh pr create --repo demo/repo",
			ToolDetail: `{"CommandLine":"gh pr create --repo demo/repo"}`,
		})
		onEvent(agent.Event{
			Kind:             agent.EventApproval,
			ToolID:           "call-pr-1",
			ApprovalID:       "acp-ap-1",
			ApprovalRisk:     "high",
			ApprovalHeadline: "Run gh pr create --repo demo/repo",
			ApprovalNote:     "Create pull request",
			ApprovalParams: []agent.ApprovalParam{
				{Key: "Tool", Value: "run_command"},
				{Key: "Command", Value: "gh pr create --repo demo/repo"},
			},
		})
		select {
		case dec := <-decisionCh:
			r.mu.Lock()
			r.gotDecisions = append(r.gotDecisions, dec)
			r.mu.Unlock()
			code := 0
			if dec == agent.ApprovalDeny {
				code = 1
			}
			onEvent(agent.Event{
				Kind:         agent.EventToolEnd,
				ToolID:       "call-pr-1",
				ToolExitCode: &code,
				ToolDetail:   "Command exited with code 0",
			})
			onEvent(agent.Event{Kind: agent.EventText, Text: "PR created after approval."})
		case <-cancelCtx.Done():
		}
		onEvent(agent.Event{Kind: agent.EventDone})
	}()

	return agent.NewInteractiveRunHandle(cancel, done, func(approvalID string, decision agent.ApprovalDecision) bool {
		if approvalID != "acp-ap-1" {
			return false
		}
		select {
		case decisionCh <- decision:
			return true
		default:
			return false
		}
	}), nil
}

func TestInteractiveRunnerApprovalCardResolvesRunHandle(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	runner := &mockInteractiveApprovalRunner{}
	app.Runner = runner

	th := app.activeThread()
	if th == nil {
		t.Fatal("expected active thread")
	}
	th.Messages = nil
	msg := &Message{ID: "msg-live-ap", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)

	app.launchLocalTurnForTest(th, msg, "open PR")

	frameUntil(t, tester, "pending approval", func() bool {
		return msg.pendingApproval() != nil && th.Status == StatusWaiting
	})

	tester.Frame()
	if !tester.HasText("运行 gh pr create --repo demo/repo") {
		t.Fatalf("expected localized semantic ApprovalCard headline to be visible")
	}

	if err := tester.Click("批准工具调用"); err != nil {
		t.Fatalf("click approve button on ApprovalCard: %v", err)
	}

	frameUntil(t, tester, "approved turn completion", func() bool {
		return th.Status == StatusReady && strings.Contains(msg.Text, "PR created after approval.")
	})

	tester.Advance(260 * time.Millisecond)
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.gotDecisions) != 1 || runner.gotDecisions[0] != agent.ApprovalAllowOnce {
		t.Fatalf("expected runner to receive ApprovalAllowOnce, got %v", runner.gotDecisions)
	}
	if !tester.HasText("PR created after approval.") {
		t.Fatalf("expected post-approval reply text to render, got msg.Text=%q", msg.Text)
	}
	// Resolved approval pill must NOT linger below the final answer when a Work Log exists;
	// instead it is recorded cleanly on the matching tool row inside the Work Log.
	if tester.HasText("Run gh pr create --repo demo/repo") {
		t.Fatalf("expected resolved ApprovalCard to be dismissed from below the final answer")
	}
	if msg.Tools == nil || len(msg.Tools.Items) == 0 || msg.Tools.Items[0].Approval != "approved" {
		t.Fatalf("expected approval outcome recorded on work-log tool item, got %+v", msg.Tools)
	}
	msg.WorkOpen = true
	msg.Tools.Open = true
	app.Sync()
	tester.Frame()
	if !tester.HasText("✓ 已批准") {
		t.Fatalf("expected '✓ 已批准' badge inside expanded work-log tool row")
	}
}

func TestToolRailItemRendersOpenCodeArgsAndOutput(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	th := app.activeThread()
	th.Provider = ProviderOpenCode
	th.Messages = []*Message{
		{ID: "u-tool-io", IsUser: true, Text: "检查仓库状态"},
		{ID: "a-tool-io", ThinkingLive: true},
	}
	msg := th.Messages[1]

	// 1. Live shell tool starts as bare "shell", then updates to the actual command while still running.
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:      agent.EventToolStart,
		ToolID:    "oc-sh-1",
		ToolKind:  "command",
		ToolLabel: "shell",
	}, nil, false)
	tester.Frame()
	if !tester.HasText("正在运行命令") {
		t.Fatalf("expected initial semantic running shell label")
	}

	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:        agent.EventToolUpdate,
		ToolID:      "oc-sh-1",
		ToolKind:    "command",
		ToolLabel:   "git status --short",
		ToolCommand: "git status --short",
		ToolDetail:  "command: git status --short",
	}, nil, false)
	tester.Frame()
	if !tester.HasText("正在运行 git status --short") {
		t.Fatalf("expected live semantic shell label update while running")
	}

	exitZero := 0
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:         agent.EventToolEnd,
		ToolID:       "oc-sh-1",
		ToolKind:     "command",
		ToolLabel:    "git status --short",
		ToolCommand:  "git status --short",
		ToolDetail:   "M internal/agent/acp.go\nM internal/ui/chat.go",
		ToolExitCode: &exitZero,
		ToolMeta:     "0.4s",
	}, nil, false)

	// 2. Grep tool shows pattern + scope on the row and clean output inside the single expanded box.
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:       agent.EventToolStart,
		ToolID:     "oc-grep-1",
		ToolKind:   "search",
		ToolLabel:  "grep TODO · internal/ui",
		ToolDetail: "pattern: TODO\npath: internal/ui",
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "oc-grep-1",
		ToolKind:   "search",
		ToolLabel:  "grep TODO · internal/ui",
		ToolDetail: "internal/ui/chat.go:10: // TODO: synthetic\ninternal/ui/runtime.go:42: // TODO: follow-up",
		ToolMeta:   "0.6s",
	}, nil, false)

	// 3. Failing shell command with non-zero exit code.
	exitFail := 1
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:        agent.EventToolStart,
		ToolID:      "oc-sh-2",
		ToolKind:    "command",
		ToolLabel:   "CGO_ENABLED=0 go test ./internal/ui",
		ToolCommand: "CGO_ENABLED=0 go test ./internal/ui",
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:         agent.EventToolEnd,
		ToolID:       "oc-sh-2",
		ToolKind:     "command",
		ToolLabel:    "CGO_ENABLED=0 go test ./internal/ui",
		ToolCommand:  "CGO_ENABLED=0 go test ./internal/ui",
		ToolDetail:   "FAIL\tcove/internal/ui\t0.8s",
		ToolExitCode: &exitFail,
		ToolError:    true,
		ToolMeta:     "0.8s",
	}, nil, false)

	msg.ThinkingLive = false
	msg.WorkOpen = true
	msg.Tools.Open = true
	app.Sync()
	tester.Frame()

	// Verify OpenCode execute tools count as commands ("已运行 2 条命令").
	if !tester.HasText("已运行 2 条命令") {
		t.Fatalf("expected OpenCode execute tools to count as commands in work-log summary")
	}

	// Click grep row to expand and verify the single clean output box renders without extra section chrome.
	if err := tester.Click("搜索 TODO · internal/ui"); err != nil {
		t.Fatalf("click grep tool row: %v", err)
	}
	tester.Advance(250 * time.Millisecond)
	if !tester.HasText("internal/ui/chat.go:10: // TODO: synthetic") {
		t.Fatalf("expected grep return output rendered inside single output box")
	}

	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		app.ThemeMode = 1
		tester.Advance(250 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-tool-io-light.png"), tester.Image())
		app.ThemeMode = 2
		tester.Advance(250 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-tool-io-dark.png"), tester.Image())
	}
}
