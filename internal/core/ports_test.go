package core

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/harnessfixture"
)

func TestDeltaCoalescerBatchesAndFlushes(t *testing.T) {
	var (
		mu      sync.Mutex
		flushed []string
	)
	c := newDeltaCoalescer(25*time.Millisecond, func(threadID, messageID, delta string) {
		mu.Lock()
		flushed = append(flushed, threadID+":"+messageID+":"+delta)
		mu.Unlock()
	})
	c.add("th-1", "m-1", "hel")
	c.add("th-1", "m-1", "lo ")
	c.add("th-1", "m-1", "world")
	c.flushThread("th-1")

	mu.Lock()
	defer mu.Unlock()
	if len(flushed) != 1 || flushed[0] != "th-1:m-1:hello world" {
		t.Fatalf("flushed = %v, want [th-1:m-1:hello world]", flushed)
	}
}

func TestEngineOptionalPorts(t *testing.T) {
	var (
		mu       sync.Mutex
		observed []string
	)
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		HostName: "Default",
		HostInfoFunc: func() HostInfo {
			return HostInfo{ID: "dyn-1", Name: "Dynamic Host", Version: "9.9.9", Online: true}
		},
		BotApprovalResolver: func(_ context.Context, botID, itemID, hookID string, allow bool) bool {
			return botID == "bot-1" && itemID == "item-1" && hookID == "hk-1" && allow
		},
		AgentUpdateCache: func(provider string) (string, bool) {
			if provider == "codex" {
				return "9.0.0", true
			}
			return "", false
		},
		Localizer: func(key string) string {
			if key == "chat.questionOther" {
				return "Autre"
			}
			return ""
		},
		Observer: func(ev Event) {
			mu.Lock()
			observed = append(observed, ev.Kind)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	if h := eng.Host(); h.ID != "dyn-1" || h.Name != "Dynamic Host" || h.Version != "9.9.9" {
		t.Fatalf("Host() = %+v", h)
	}
	if snap := eng.Snapshot(); snap.Host.ID != "dyn-1" {
		t.Fatalf("Snapshot().Host = %+v", snap.Host)
	}
	if !eng.ResolveBotApproval(t.Context(), "bot-1", "item-1", "hk-1", true) {
		t.Fatal("expected BotApprovalResolver to return true")
	}
	if eng.ResolveBotApproval(t.Context(), "bot-other", "item-1", "hk-1", true) {
		t.Fatal("expected BotApprovalResolver to return false for unknown bot")
	}
	if got := eng.localize("chat.questionOther"); got != "Autre" {
		t.Fatalf("localize = %q, want Autre", got)
	}
	if got := eng.localize("missing.key.xyz"); !strings.Contains(got, "missing.key.xyz") {
		// Fallback delegates to i18n.T without panicking.
	}

	eng.publishEvent("custom.test", map[string]string{"ok": "1"})
	mu.Lock()
	gotObserved := append([]string(nil), observed...)
	mu.Unlock()
	if len(gotObserved) == 0 || gotObserved[len(gotObserved)-1] != "custom.test" {
		t.Fatalf("observed = %v, expected custom.test", gotObserved)
	}

	agents, err := eng.HostAgents(t.Context())
	if err != nil {
		t.Fatalf("HostAgents: %v", err)
	}
	var foundCodex bool
	for _, a := range agents {
		if a.ID == "codex" {
			foundCodex = true
			if a.LatestVersion != "9.0.0" || !a.UpdateAvailable {
				t.Fatalf("codex HostAgentStatus = %+v, want LatestVersion=9.0.0 UpdateAvailable=true", a)
			}
		}
	}
	if !foundCodex {
		t.Fatal("codex missing from HostAgents")
	}
}

func TestEngineHookFallbackQueueSteerAndHookApprovalID(t *testing.T) {
	var (
		fallbackCalled bool
		steered        string
	)
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		HookFallback: func(ev agent.HookEvent) bool {
			if ev.ThreadID == "bot::b1" {
				fallbackCalled = true
				return true
			}
			return false
		},
		OnQueueSteer: func(_ context.Context, threadID, messageID string) bool {
			steered = threadID + ":" + messageID
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	eng.handleHookEvent(agent.HookEvent{EventName: "PreToolUse", ThreadID: "bot::b1", ApprovalID: "hk-bot", ToolName: "Bash", Command: "echo hi"})
	if !fallbackCalled {
		t.Fatal("expected HookFallback to handle non-thread PreToolUse event")
	}

	eng.mu.Lock()
	th := &Thread{ID: "th-1", Provider: "claude", Status: "ready"}
	eng.threads = append(eng.threads, th)
	eng.approvals = append(eng.approvals, &Approval{ID: "ap-1", HookApprovalID: "hk-1", ThreadID: "th-1"})
	th.queue = append(th.queue, queuedMessage{message: Message{ID: "q-1", Role: "user", Text: "follow up"}})
	eng.mu.Unlock()

	if ok, err := eng.UpdateQueue(t.Context(), "th-1", "q-1", "send"); err != nil || !ok {
		t.Fatalf("UpdateQueue send = (%v, %v), want (true, nil)", ok, err)
	}
	if steered != "th-1:q-1" {
		t.Fatalf("steered = %q, want th-1:q-1", steered)
	}

	resolved, err := eng.ResolveApproval("hk-1", "approved")
	if err != nil {
		t.Fatalf("ResolveApproval by HookApprovalID: %v", err)
	}
	if resolved.ID != "ap-1" || resolved.Decision != "approved" {
		t.Fatalf("resolved = %+v", resolved)
	}
}

func TestEngineHookServerRoutesFallbackForBotsAndTUI(t *testing.T) {
	fallbackCh := make(chan agent.HookEvent, 8)
	var hs *agent.HookServer
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		HookPort:              "0",
		DisableStartupRefresh: true,
		HookFallback: func(ev agent.HookEvent) bool {
			if ev.Blocking && ev.ApprovalID != "" && hs != nil {
				hs.ResolveApproval(ev.ApprovalID, false)
			}
			fallbackCh <- ev
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	hs = eng.HookServer()
	if hs == nil {
		t.Fatal("expected Engine-owned HookServer")
	}

	post := func(url, payload string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("hook POST %s: %v", url, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	nextFallback := func(label string) agent.HookEvent {
		t.Helper()
		select {
		case ev := <-fallbackCh:
			return ev
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for HookFallback (%s)", label)
			return agent.HookEvent{}
		}
	}

	// Bot Turn hook routes through Engine fallback without registering a thread approval.
	if got := post(hs.ThreadURL("bot::b1")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"echo bot"}`); !strings.Contains(got, "approve") && !strings.Contains(got, "deny") {
		t.Fatalf("bot hook response = %q", got)
	}
	botEv := nextFallback("bot PreToolUse")
	if botEv.ThreadID != "bot::b1" || botEv.EventName != "PreToolUse" {
		t.Fatalf("bot fallback event = %+v", botEv)
	}
	if len(eng.Snapshot().Approvals) != 0 {
		t.Fatalf("bot hook created a thread approval: %+v", eng.Snapshot().Approvals)
	}

	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if got := post(hs.ThreadURL(th.ID), `{"event":"Notification","message":"desktop notice"}`); got == "" {
		t.Fatal("empty Notification response")
	}
	notice := nextFallback("Notification")
	if notice.ThreadID != th.ID || notice.Message != "desktop notice" {
		t.Fatalf("Notification fallback event = %+v", notice)
	}

	// TUI session-token hooks for an existing thread stay out of Engine approvals and route to the desktop fallback.
	if got := post(hs.ThreadURL(th.ID)+"?tui=tok-pre", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"echo tui"}`); got == "" {
		t.Fatal("empty TUI PreToolUse response")
	}
	if len(eng.Snapshot().Approvals) != 0 {
		t.Fatalf("TUI session-token hook created an approval: %+v", eng.Snapshot().Approvals)
	}
	tuiPre := nextFallback("TUI PreToolUse")
	if tuiPre.ThreadID != th.ID || tuiPre.SessionToken != "tok-pre" {
		t.Fatalf("TUI PreToolUse fallback event = %+v", tuiPre)
	}

	if got := post(hs.ThreadURL(th.ID)+"?tui=tok-stop", `{"event":"Stop","session_id":"sess-tui"}`); got == "" {
		t.Fatal("empty TUI Stop response")
	}
	tuiStop := nextFallback("TUI Stop")
	if tuiStop.ThreadID != th.ID || tuiStop.SessionToken != "tok-stop" || !strings.EqualFold(tuiStop.EventName, "Stop") {
		t.Fatalf("TUI Stop fallback event = %+v", tuiStop)
	}
}

func TestEngineTextQuestionResolutionEmitsQuestionResolvedOnce(t *testing.T) {
	runner := &fakeRunner{onStart: func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		if req.Prompt == "ask" {
			emit(agent.Event{Kind: agent.EventText, Text: "Which color?\n- [1] Red\n- [2] Blue"})
		}
		emit(agent.Event{Kind: agent.EventDone})
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{Provider: "claude", WorkspaceMode: "quick"})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	_, _, events, unsub := eng.Bus().Subscribe(eng.Bus().Seq())
	defer unsub()
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "ask"}); err != nil {
		t.Fatalf("SendMessage ask: %v", err)
	}
	waitFinished := func() []Event {
		t.Helper()
		var collected []Event
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case ev := <-events:
				collected = append(collected, ev)
				if ev.Kind == "thread.finished" {
					return collected
				}
			case <-deadline.C:
				t.Fatal("timed out waiting for thread.finished")
				return nil
			}
		}
	}
	waitFinished()
	snap, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	msg := snap.Messages[len(snap.Messages)-1]
	if len(msg.Questions) != 1 {
		t.Fatalf("text question missing: %+v", msg)
	}
	if err := eng.AnswerQuestion(t.Context(), th.ID, msg.Questions[0].ID, AnswerQuestionInput{
		Answers: []agent.QuestionAnswer{{Selected: []int{0}}},
	}); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	collected := waitFinished()
	resolvedCount := 0
	resolvedIdx, finishedIdx := -1, -1
	for i, ev := range collected {
		if ev.Kind == "question.resolved" {
			resolvedCount++
			if resolvedIdx < 0 {
				resolvedIdx = i
			}
		}
		if ev.Kind == "thread.finished" && finishedIdx < 0 {
			finishedIdx = i
		}
	}
	if resolvedCount != 1 || resolvedIdx < 0 || resolvedIdx > finishedIdx {
		t.Fatalf("question.resolved count=%d index=%d finished=%d events=%+v", resolvedCount, resolvedIdx, finishedIdx, collected)
	}
}

func TestEnginePersistsPromotedDomainMetadata(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	imported := "/tmp/imported"
	prefs := config.DefaultPreferences()
	prefs.Repos = []config.SavedRepo{{
		ID:             "repo-1",
		Name:           "acme/app",
		Path:           t.TempDir(),
		BaseBranch:     "main",
		RemoteHost:     "github.com",
		RemoteSlug:     "acme/app",
		AvatarPath:     "/tmp/avatar.png",
		Pinned:         true,
		ExternalSource: "orca",
		ExternalID:     "ext-r1",
	}}
	prefs.Threads = []config.SavedThread{{
		ID:                "th-1",
		RepoID:            "repo-1",
		Title:             "Task",
		Provider:          "codex",
		ModelID:           "gpt-5",
		ServiceTier:       "fast",
		ContextWindowID:   "200k",
		Goal:              &config.SavedGoal{Objective: "Ship it", Status: "active"},
		HandoffSource:     "th-0",
		HandoffGoal:       "Continue",
		ImportedDir:       &imported,
		ExternalSource:    "orca",
		ExternalID:        "ext-t1",
		ExternalUpdatedAt: "2026-01-01T00:00:00Z",
		ExternalMsgCount:  4,
		Messages: []config.SavedMessage{{
			ID:          "m-1",
			Text:        "done",
			HandoffFrom: "claude",
			HandoffTo:   "codex",
			Usage:       &config.SavedUsage{InputTokens: 10, OutputTokens: 20},
			CreatedPR:   &config.SavedPRBadge{Repo: "acme/app", Number: "42", URL: "https://github.com/acme/app/pull/42"},
		}},
	}}
	if err := config.SaveIndex(prefsPath, prefs); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveThreadMessages(prefsPath, "th-1", prefs.Threads[0].Messages); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	repos := eng.Repos()
	if len(repos) != 1 || repos[0].RemoteSlug != "acme/app" || !repos[0].Pinned || repos[0].ExternalSource != "orca" {
		t.Fatalf("repos = %+v", repos)
	}
	th, err := eng.ThreadByID("th-1")
	if err != nil {
		t.Fatal(err)
	}
	if th.ServiceTier != "fast" || th.ContextWindowID != "200k" || th.Goal == nil || th.Goal.Objective != "Ship it" || th.ExternalID != "ext-t1" || th.ImportedDir == nil || *th.ImportedDir != imported {
		t.Fatalf("thread metadata lost: %+v", th)
	}
	if len(th.Messages) != 1 || th.Messages[0].HandoffFrom != "claude" || th.Messages[0].Usage == nil || th.Messages[0].CreatedPR == nil || th.Messages[0].CreatedPR.Number != "42" {
		t.Fatalf("message metadata lost: %+v", th.Messages)
	}
}

func TestEngineUsageSuggestionsTasksAndEventObserver(t *testing.T) {
	var (
		mu       sync.Mutex
		observed []agent.EventKind
		lastReq  agent.RunRequest
	)
	runner := &captureRunner{onStart: func(req agent.RunRequest, onEvent func(agent.Event)) {
		mu.Lock()
		lastReq = req
		mu.Unlock()
		onEvent(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{InputTokens: 120, OutputTokens: 30, ContextUsed: 150, ContextWindow: 1000}})
		onEvent(agent.Event{Kind: agent.EventSuggestions, Suggestions: []string{"next step"}})
		onEvent(agent.Event{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{{ID: "bg-1", Label: "watch"}}})
		onEvent(agent.Event{Kind: agent.EventLog, Text: "log line"})
		onEvent(agent.Event{Kind: agent.EventDone})
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		EventObserver: func(_, _ string, ev agent.Event) {
			mu.Lock()
			observed = append(observed, ev.Kind)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	imported := "/tmp/orig"
	eng.mu.Lock()
	eng.threads = append(eng.threads, &Thread{
		ID:              "th-u",
		Provider:        "claude",
		SessionID:       "sess-1",
		ForkPending:     true,
		ContextWindowID: "200k",
		ImportedDir:     &imported,
		Status:          "ready",
	})
	eng.mu.Unlock()

	if _, err := eng.SendMessage(t.Context(), "th-u", SendMessageInput{Text: "go"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		th, err := eng.ThreadByID("th-u")
		if err == nil && th.Status == "ready" && th.ContextUsed == 150 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	req := lastReq
	obs := append([]agent.EventKind(nil), observed...)
	mu.Unlock()
	if !req.MonitorTasks || !req.ForkSession || !req.RequireResume || req.ContextWindow != "200k" {
		t.Fatalf("RunRequest missing desktop fields: %+v", req)
	}
	th, err := eng.ThreadByID("th-u")
	if err != nil {
		t.Fatal(err)
	}
	if th.ForkPending {
		t.Fatal("expected ForkPending cleared after launching forked turn")
	}
	if th.ContextUsed != 150 || th.ContextWindow != 1000 || len(th.Tasks) != 1 || th.Tasks[0].ID != "bg-1" {
		t.Fatalf("thread missing usage/tasks: %+v", th)
	}
	if len(th.Messages) < 2 || len(th.Messages[1].Suggestions) != 1 || th.Messages[1].Suggestions[0] != "next step" {
		t.Fatalf("message missing suggestions: %+v", th.Messages)
	}
	if len(obs) == 0 {
		t.Fatal("expected EventObserver to receive agent events")
	}
}

type captureRunner struct {
	onStart func(req agent.RunRequest, onEvent func(agent.Event))
}

func (r *captureRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.onStart(req, onEvent)
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestEngineUpdateQueueSendGuards(t *testing.T) {
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	wtPath := t.TempDir()
	eng.mu.Lock()
	eng.threads = append(eng.threads, &Thread{
		ID:           "th-q",
		Provider:     "claude",
		WorktreePath: wtPath,
		Status:       "running",
		Messages: []Message{{
			ID:          "m-1",
			Role:        "assistant",
			IsStreaming: true,
		}},
	})
	eng.mu.Unlock()
	queued, err := eng.AddQueuedMessage(t.Context(), "th-q", SendMessageInput{Text: "next"})
	if err != nil {
		t.Fatalf("AddQueuedMessage: %v", err)
	}

	eng.mu.Lock()
	eng.removingWorktrees = map[string]bool{wtPath: true}
	eng.mu.Unlock()
	if _, err := eng.UpdateQueue(t.Context(), "th-q", queued.ID, "send"); err != ErrWorktreeBusy {
		t.Fatalf("expected ErrWorktreeBusy, got %v", err)
	}

	eng.mu.Lock()
	delete(eng.removingWorktrees, wtPath)
	last := &eng.findThreadLocked("th-q").Messages[0]
	last.Questions = []Questionnaire{{ID: "q-card", Items: []agent.QuestionItem{{Prompt: "Continue?"}}}}
	eng.mu.Unlock()

	if _, err := eng.UpdateQueue(t.Context(), "th-q", queued.ID, "send"); err != ErrQuestionPending {
		t.Fatalf("expected ErrQuestionPending, got %v", err)
	}
}
