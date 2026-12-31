package coveui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"

	"github.com/egoist/mygo/ui"
)

func TestRealRepoWorktreeAndStreamingAgentSession(t *testing.T) {
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Cove Test",
			"GIT_AUTHOR_EMAIL=test@cove.local",
			"GIT_COMMITTER_NAME=Cove Test",
			"GIT_COMMITTER_EMAIL=test@cove.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "hello.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "hello.go")
	runGit("commit", "-m", "init")

	runner := &mockAgentRunner{doneCh: make(chan struct{}, 4)}
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ThemeMode = 1
	app.Runner = runner
	app.WorktreeRoot = t.TempDir()
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude:      {Provider: agent.ProviderClaude, Binary: "claude", Installed: true},
		agent.ProviderCodex:       {Provider: agent.ProviderCodex, Binary: "codex", Installed: true},
		agent.ProviderAntigravity: {Provider: agent.ProviderAntigravity, Binary: "agy", Installed: false},
	}

	repo, err := app.AddLocalRepo(repoDir)
	if err != nil {
		t.Fatalf("AddLocalRepo failed: %v", err)
	}
	if !app.engineOwnsRepoID(repo.ID) || len(app.repos()) != 1 {
		t.Fatalf("expected demo repos replaced by 1 real repo, got %+v", app.repos())
	}

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")

	// Pick Plan permission mode from Claude's native permission popover.
	if err := tester.Click("Auto ▾"); err != nil {
		t.Fatalf("open permission popover: %v", err)
	}
	if err := tester.Click("Plan"); err != nil {
		t.Fatalf("select Plan mode: %v", err)
	}

	// Start a new worktree task on the real repo with Plan permission mode.
	tab := app.activeTab()
	tab.NewPrompt = "Add hello constant"
	if err := tester.Click("Start worktree"); err != nil {
		t.Fatalf("click Start worktree: %v", err)
	}

	th := app.activeThread()
	if th == nil || !app.engineOwnsThreadID(th.ID) {
		t.Fatalf("expected real thread active, got %+v", th)
	}
	frameUntil(t, tester, "first mock agent turn", func() bool { return len(runner.doneCh) > 0 })
	<-runner.doneCh
	tester.Frame()
	frameUntil(t, tester, "first mock agent turn projection", func() bool {
		return th.Status == StatusReady && th.SessionID == "mock-session-77" && len(th.Messages) >= 2
	})
	if th.SessionID != "mock-session-77" {
		t.Fatalf("expected captured SessionID mock-session-77, got %q", th.SessionID)
	}
	if th.Status != StatusReady {
		t.Fatalf("expected StatusReady after turn completion, got %v", th.Status)
	}
	if len(th.Messages) < 2 || th.Messages[1].Tools == nil || countRealTools(th.Messages[1].Tools) != 1 {
		t.Fatalf("expected 1 streamed tool call in assistant message, got %+v", th.Messages)
	}

	// Send follow-up message and verify session ID & permission mode are forwarded.
	tab.ComposerInput = "Now add unit test"
	// Re-render frame after async EventDone switched Stop back to Send.
	tester.SetLocale("en")
	tester.Frame()
	if err := tester.Click("Send"); err != nil {
		t.Fatalf("click Send follow-up: %v", err)
	}

	frameUntil(t, tester, "second mock agent turn", func() bool { return len(runner.doneCh) > 0 })
	<-runner.doneCh
	tester.Frame()
	frameUntil(t, tester, "second mock agent turn projection", func() bool {
		return th.Status == StatusReady && len(th.Messages) >= 4
	})

	runner.mu.Lock()
	reqs := append([]agent.RunRequest(nil), runner.requests...)
	runner.mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 runner requests, got %d", len(reqs))
	}
	if reqs[0].Mode != agent.ModePlan {
		t.Fatalf("expected ModePlan on turn 1, got %v", reqs[0].Mode)
	}
	if reqs[1].SessionID != "mock-session-77" {
		t.Fatalf("expected resumed SessionID mock-session-77 on turn 2, got %q", reqs[1].SessionID)
	}

	// Render updated workspace and Settings -> Agents with CLI status badges.
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		// Trigger a fresh frame after async turn completion.
		tester.SetLocale("en")
		savePNG(t, filepath.Join(dir, "cove-live-agent-en.png"), tester.Image())
		_ = tester.Click("Settings")
		clickSettingsAgentsNav(t, tester, app)
		savePNG(t, filepath.Join(dir, "cove-settings-agents-cli.png"), tester.Image())
	}
}

func TestComposerEnterSendsAndCmdEnterInsertsNewline(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	before := len(app.activeThread().Messages)

	// Focus the active chat composer textarea, type line 1, press Cmd+Enter for newline,
	// type line 2, then press plain Enter to send.
	if err := tester.Click("Message the agent in this worktree, or request changes…"); err != nil {
		t.Fatalf("focus composer textarea: %v", err)
	}
	tester.Type("line one")
	tester.Key(ui.Cmd, ui.KeyEnter)
	if len(app.activeThread().Messages) != before {
		t.Fatalf("Cmd+Enter must insert a newline instead of sending")
	}
	tester.Type("line two")
	if got := app.activeTab().ComposerInput; got != "line one\nline two" {
		t.Fatalf("expected multiline draft %q, got %q", "line one\nline two", got)
	}

	tester.Key(0, ui.KeyEnter)
	if len(app.activeThread().Messages) != before+2 {
		t.Fatalf("Enter must send the message; expected %d messages, got %d", before+2, len(app.activeThread().Messages))
	}
	if got := app.activeTab().ComposerInput; got != "" {
		t.Fatalf("expected composer cleared after Enter send, got %q", got)
	}
}

func TestLiveThinkingIndicatorAndComposerStopButton(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	// Switch to th-2 which starts with ThinkingLive: true.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select running thread: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-thinking-dark-zh.png"), tester.Image())
	}
	if err := tester.Click("停止"); err != nil {
		t.Fatalf("click composer 停止 button: %v", err)
	}
	th := app.activeThread()
	if th.Status != StatusReady || th.Messages[len(th.Messages)-1].ThinkingLive {
		t.Fatalf("expected thread stopped and ThinkingLive cleared, status=%v", th.Status)
	}
}

func TestChatAutoScrollsToBottomOnNewContent(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	// Start on th-2 whose initial messages fit in viewport (user is at bottom).
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select th-2: %v", err)
	}
	th := app.activeThread()
	tab := app.activeTab()

	// Append enough messages to overflow the chat viewport so MaxY > 0.
	for i := 0; i < 8; i++ {
		th.Messages = append(th.Messages, &Message{
			ID:   app.nextID("msg-long"),
			Text: "Streaming paragraph line 1\n\nStreaming paragraph line 2\n\nStreaming paragraph line 3",
		})
	}
	app.Sync()
	tester.SetLocale("en") // render frame with newly appended messages
	if tab.chatScroll().MaxY() <= 0 {
		t.Fatalf("expected scrollable chat overflow (MaxY > 0), got %v", tab.chatScroll().MaxY())
	}
	if tab.chatScroll().Y() < tab.chatScroll().MaxY()-1 {
		t.Fatalf("expected auto-scroll to follow bottom (Y=%.1f, MaxY=%.1f)", tab.chatScroll().Y(), tab.chatScroll().MaxY())
	}

	// Simulate user manually scrolling back to the top; streaming more text must
	// respect the user's position instead of yanking them down.
	tab.chatScroll().ScrollTo(0, 0)
	tester.Frame()
	th.Messages[len(th.Messages)-1].Text += "\n\nMore streamed output"
	app.Sync()
	tester.SetLocale("en")
	if tab.chatScroll().Y() > 1 {
		t.Fatalf("expected manual scroll-up position preserved while reading, got Y=%.1f", tab.chatScroll().Y())
	}

	// Stop the active turn then send a fresh user message -> forces snap back to bottom.
	if err := tester.Click("Stop"); err != nil {
		t.Fatalf("click Stop: %v", err)
	}
	tab.ComposerInput = "Follow-up question"
	app.Sync()
	tester.Frame()
	if err := tester.Click("Send"); err != nil {
		t.Fatalf("click Send: %v", err)
	}
	if tab.chatScroll().Y() < tab.chatScroll().MaxY()-1 {
		t.Fatalf("expected sending a message to snap back to bottom (Y=%.1f, MaxY=%.1f)", tab.chatScroll().Y(), tab.chatScroll().MaxY())
	}
}

func TestChatCopyRetryAndScrollToBottomButton(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	if err := tester.Click("Align DataTable hairlines to Arc foundation"); err != nil {
		t.Fatalf("select th-3: %v", err)
	}
	th := app.activeThread()
	tab := app.activeTab()
	initialMsgs := len(th.Messages)

	// Opening an existing thread starts at the bottom, so the floating 回到底部 button must be hidden initially.
	if _, ok := tester.Find("回到底部"); ok {
		t.Fatalf("expected 回到底部 hidden when thread initially opens at bottom")
	}

	// Copy response action should work without error.
	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click 复制: %v", err)
	}

	// Retry last user prompt appends a new turn.
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	if len(th.Messages) <= initialMsgs {
		t.Fatalf("expected retry to append a new turn, msgs=%d (was %d)", len(th.Messages), initialMsgs)
	}

	// Overflow chat and scroll to top -> floating 回到底部 button appears and snaps back.
	for i := 0; i < 8; i++ {
		th.Messages = append(th.Messages, &Message{
			ID:   app.nextID("msg-extra"),
			Text: "Paragraph one.\n\nParagraph two.\n\nParagraph three.",
		})
	}
	app.Sync()
	tester.Frame()
	tab.chatScroll().ScrollTo(0, 0)
	tester.Frame()
	tester.Frame()

	if err := tester.Click("回到底部"); err != nil {
		t.Fatalf("expected floating 回到底部 button when scrolled up: %v", err)
	}
	if tab.chatScroll().Y() < tab.chatScroll().MaxY()-1 {
		t.Fatalf("expected 回到底部 to snap to bottom (Y=%.1f, MaxY=%.1f)", tab.chatScroll().Y(), tab.chatScroll().MaxY())
	}
}

func TestStreamingTextChunksDoNotInjectSpuriousNewlines(t *testing.T) {
	app, _ := newHeadlessApp(true, "zh-Hans")
	t.Cleanup(app.Close)
	th := app.activeThread()
	msg := &Message{ID: "msg-stream-chunks", ThinkingLive: true}

	chunks := []string{
		"PR",
		" 已成功创建：https://example.com/pr/814",
		"\n- **分支",
		"**: `feat/demo` → `v2`",
		"\n- **标题**：`fix",
		"(editor): keep caret after checkbox`",
	}
	for _, ch := range chunks {
		app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventText, Text: ch}, nil, false)
	}

	want := "PR 已成功创建：https://example.com/pr/814\n- **分支**: `feat/demo` → `v2`\n- **标题**：`fix(editor): keep caret after checkbox`"
	if msg.Text != want {
		t.Fatalf("unexpected streamed text:\ngot:  %q\nwant: %q", msg.Text, want)
	}

	// Only when a tool phase intervenes between two text blocks should a paragraph break be inserted.
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventToolStart, ToolID: "t1", ToolLabel: "run_command git status"}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventText, Text: "Follow-up after tool."}, nil, false)
	if !strings.HasSuffix(msg.Text, "\n\nFollow-up after tool.") {
		t.Fatalf("expected paragraph break after tool phase, got %q", msg.Text)
	}
}

func TestLiveReasoningDefaultsCollapsedAndExpandsOnClick(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	th := app.activeThread()
	th.Messages = nil
	msg := &Message{ID: "msg-rs-def", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)

	app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventThinking, Text: "Detailed internal thought prose."}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventToolStart, ToolID: "c1", ToolLabel: "run_command go test ./..."}, nil, false)

	tester.Frame()
	if msg.Reasoning.Open || msg.Tools.Items[0].Open {
		t.Fatalf("expected reasoning block and interleaved reasoning item collapsed by default")
	}
	if tester.HasText("Detailed internal thought prose.") {
		t.Fatalf("expected reasoning prose hidden while collapsed by default")
	}
	if err := tester.Click("推理"); err != nil {
		t.Fatalf("click 推理 row to expand: %v", err)
	}
	if !msg.Tools.Items[0].Open || !tester.HasText("Detailed internal thought prose.") {
		t.Fatalf("expected reasoning prose visible after clicking 推理")
	}
}

func TestStreamRichFeaturesPlanUsageErrorSubagentAndCreatedPR(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	var openedURL string
	app.openURLFunc = func(u string) { openedURL = u }

	th := app.activeThread()
	if th == nil {
		t.Fatal("expected active thread")
	}
	th.Messages = []*Message{{ID: "msg-rich-1"}}
	persistTestThread(t, app, th)
	msg := th.Messages[0]
	msg.ThinkingLive = true

	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind: agent.EventPlan,
		PlanSteps: []agent.PlanStep{
			{Title: "Inspect stream parsers", Status: "done"},
			{Title: "Open pull request", Status: "in_progress"},
		},
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:      agent.EventToolStart,
		ToolID:    "sub-1",
		ToolKind:  "subagent",
		ToolLabel: "subagent · Codebase Researcher",
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:         agent.EventToolStart,
		ToolID:       "edit-fail-1",
		ToolParentID: "sub-1",
		ToolKind:     "edit",
		ToolLabel:    "edit_file readonly.go",
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "edit-fail-1",
		ToolError:  true,
		ToolDetail: "PermissionError: file is read-only",
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:        agent.EventToolStart,
		ToolID:      "pr-1",
		ToolKind:    "search",
		ToolLabel:   "Run gh pr create",
		ToolCommand: `/bin/zsh -lc 'gh pr create --title "Synthetic update"'`,
	}, nil, false)
	tester.Frame()
	zero := 0
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:         agent.EventToolEnd,
		ToolID:       "pr-1",
		ToolExitCode: &zero,
		ToolDetail:   "https://github.com/example-owner/example-project/pull/42\nCommand exited with code 0.",
	}, nil, false)
	tester.Frame()
	if !tester.HasText("已创建 example-project#42 · Synthetic update") {
		t.Error("expected the PR link in the reply as soon as the tool finishes")
	}
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind: agent.EventStatus,
		Text: "Context compacted",
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind:       agent.EventStatus,
		StatusKey:  "chat.grok.subagentFinished",
		ToolDetail: "Checked fixture",
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind: agent.EventText,
		Text: "All changes pushed",
	}, nil, false)
	tester.Advance(300 * time.Millisecond)
	clickDuringOutput(t, tester, "已创建 example-project#42 · Synthetic update", func() {
		app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventText, Text: " and PR opened."}, nil, false)
	})
	if openedURL != "https://github.com/example-owner/example-project/pull/42" {
		t.Error("expected the PR link to work while the reply streams")
	}
	openedURL = ""
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{
		Kind: agent.EventUsage,
		Usage: &agent.UsageStats{
			InputTokens:  12000,
			OutputTokens: 2200,
			TotalTokens:  14200,
			CostUSD:      0.04,
		},
	}, nil, false)
	app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
	// Expand work-log so we can also assert failed tool badge and subagent row render.
	msg.WorkOpen = true
	msg.Tools.Open = true
	app.Sync()

	tester.Frame()
	tester.Advance(time.Second)

	if !tester.HasText("任务步骤") || !tester.HasText("1/2") || !tester.HasText("Inspect stream parsers") {
		t.Fatalf("expected live Plan checklist card to render")
	}
	if !tester.HasText("失败") {
		t.Fatalf("expected failed non-shell tool to display red '失败' badge")
	}
	if !tester.HasText("子 Agent") || !tester.HasText("Codebase Researcher") || !tester.HasText("上下文已压缩") {
		t.Fatalf("expected localized semantic subagent and lifecycle status rows in work-log")
	}
	if !tester.HasText("子代理已结束") || msg.Tools.Items[len(msg.Tools.Items)-1].Detail != "Checked fixture" {
		t.Fatal("expected localized Grok status and its detail in the work-log")
	}
	if !tester.HasText("14.2k tokens · $0.04") {
		t.Fatalf("expected formatted token & cost summary in footer")
	}
	if !tester.HasText("已创建 example-project#42 · Synthetic update") {
		t.Fatalf("expected Created PR summary row to render")
	}

	if err := tester.Click("已创建 example-project#42 · Synthetic update"); err != nil {
		t.Fatalf("click Created PR row: %v", err)
	}
	if openedURL != "https://github.com/example-owner/example-project/pull/42" {
		t.Fatalf("expected clicking Created PR row to open PR URL, got %q", openedURL)
	}
}
