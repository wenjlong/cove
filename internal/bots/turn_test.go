package bots

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/agent"
)

// scriptRunner is a deterministic, in-memory agent.Runner for Bot Turn tests.
type scriptRunner struct {
	startFn func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error)
}

func (r *scriptRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	return r.startFn(ctx, req, onEvent)
}

// fakeQuestionResponder records Reply calls without channels or sleepers.
type fakeQuestionResponder struct {
	mu      sync.Mutex
	replied bool
	answers []agent.QuestionAnswer
	done    chan struct{}
}

func newFakeQuestionResponder() *fakeQuestionResponder {
	return &fakeQuestionResponder{done: make(chan struct{})}
}

func (f *fakeQuestionResponder) Pending() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.replied
}

func (f *fakeQuestionResponder) Reply(answers []agent.QuestionAnswer) bool {
	f.mu.Lock()
	if f.replied {
		f.mu.Unlock()
		return false
	}
	f.replied = true
	f.answers = answers
	close(f.done)
	f.mu.Unlock()
	return true
}

func (f *fakeQuestionResponder) wasReplied() (bool, []agent.QuestionAnswer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.replied, f.answers
}

func newTestTurnManager(t *testing.T, permMode string) (*Manager, *Bot, string) {
	t.Helper()
	mgr, err := NewManager(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	b, err := mgr.CreateBot(CreateBotInput{
		Name:           "Helper",
		Provider:       "claude",
		PermissionMode: permMode,
	})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	chatID := ""
	if len(b.Chats) > 0 {
		chatID = b.Chats[0].ID
	} else {
		ch, err := mgr.CreateChat(b.ID, "Home")
		if err != nil {
			t.Fatalf("CreateChat: %v", err)
		}
		chatID = ch.ID
	}
	return mgr, b, chatID
}

func TestBuildTurnPrompt(t *testing.T) {
	bot := &Bot{
		ID:           "bot-1",
		Slug:         "helper",
		Name:         "Helper",
		Soul:         "Be concise and direct.",
		AllowedRepos: []string{"acme/web", "acme/api"},
		Memories: []MemoryEntry{
			{Date: "2026-01-15", Fact: "Prefer table-driven tests."},
		},
		AutoMemory: true,
		Connectors: []ConnectorConfig{
			{
				Kind:    ConnectorGitHub,
				Enabled: true,
				Settings: map[string]string{
					"transport": "cli",
					"cli_bin":   "gh",
				},
			},
		},
	}

	t.Run("non-first turn returns input unchanged", func(t *testing.T) {
		got := BuildTurnPrompt(bot, "follow up", TurnPromptOptions{IsFirstTurn: false, Locale: "en"})
		if got != "follow up" {
			t.Fatalf("got %q, want raw input", got)
		}
	})

	t.Run("nil bot returns input unchanged", func(t *testing.T) {
		got := BuildTurnPrompt(nil, "hello", TurnPromptOptions{IsFirstTurn: true, Locale: "en"})
		if got != "hello" {
			t.Fatalf("got %q, want raw input", got)
		}
	})

	t.Run("first turn includes full CLI reference, soul, memory, repos, timestamp, remember, locale, default label", func(t *testing.T) {
		got := BuildTurnPrompt(bot, "check CI", TurnPromptOptions{IsFirstTurn: true, Locale: "en-US"})
		wants := []string{
			"You are acting as a persistent Cove Bot.",
			"<bot_soul>\nBe concise and direct.\n</bot_soul>",
			"<bot_memory>\n- [2026-01-15] Prefer table-driven tests.\n</bot_memory>",
			"Authorized repositories: acme/web, acme/api",
			"<connected_cli_tools>",
			"`gh`",
			"Current local time: ",
			"<cove_bot_cli>",
			"--silent",
			"--once",
			"--on",
			"--offer",
			"cove bot memory add",
			"cove bot item create",
			"cove bot worker create",
			"cove bot connectors --offer",
			"cove bot create --offer",
			"</cove_bot_cli>",
			"<remember>concise fact</remember>",
			"User interface locale: en-US",
			"\nUser message:\ncheck CI",
		}
		for _, w := range wants {
			if !strings.Contains(got, w) {
				t.Errorf("prompt missing %q\nfull prompt:\n%s", w, got)
			}
		}
		const marker = "Current local time: "
		idx := strings.Index(got, marker)
		if idx < 0 {
			t.Fatalf("missing timestamp marker")
		}
		line := got[idx+len(marker):]
		if nl := strings.IndexByte(line, '\n'); nl >= 0 {
			line = line[:nl]
		}
		if _, err := time.Parse(time.RFC3339, line); err != nil {
			t.Errorf("Current local time %q is not valid RFC3339: %v", line, err)
		}
	})

	t.Run("auto memory disabled omits remember tag instruction", func(t *testing.T) {
		noMem := *bot
		noMem.AutoMemory = false
		got := BuildTurnPrompt(&noMem, "hi", TurnPromptOptions{IsFirstTurn: true})
		if strings.Contains(got, "<remember>") {
			t.Errorf("expected no <remember> instruction when AutoMemory is false")
		}
		if !strings.Contains(got, "Respond directly and helpfully in the same language as the user.") {
			t.Errorf("expected fallback language instruction when locale is empty")
		}
	})

	t.Run("custom InputLabel uses Task header", func(t *testing.T) {
		got := BuildTurnPrompt(bot, "run nightly check", TurnPromptOptions{
			IsFirstTurn: true,
			InputLabel:  "Task:",
		})
		if !strings.Contains(got, "\nTask:\nrun nightly check") {
			t.Errorf("expected Task: label in prompt, got:\n%s", got)
		}
		if strings.Contains(got, "\nUser message:\n") {
			t.Errorf("did not expect default User message: label when InputLabel is set")
		}
	})
}

func TestIsSelfManagementCommand(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want bool
	}{
		{"bot list", "cove bot list", true},
		{"automations create", `  cove automations create --name "Daily" --trigger daily --prompt "hi"  `, true},
		{"single trailing stderr redirect", "cove automations list 2>&1", true},
		{"tab trailing stderr redirect", "cove automations list\t2>&1", true},
		{"attached redirect suffix rejected", "cove bot list foo2>&1", false},
		{"double trailing stderr redirect rejected", "cove automations list 2>&1 2>&1", false},
		{"wrong prefix", "rm -rf /", false},
		{"bare cove", "cove version", false},
		{"ampersand chain", "cove bot list && whoami", false},
		{"or chain", "cove bot list || whoami", false},
		{"semicolon chain", "cove bot list; id", false},
		{"pipe chain", "cove bot list | cat", false},
		{"backtick subshell", "cove bot memory add --fact `whoami`", false},
		{"dollar subshell", "cove bot memory add --fact $(whoami)", false},
		{"newline injection", "cove bot list\nwhoami", false},
		{"carriage return injection", "cove bot list\rwhoami", false},
		{"stdout redirect", "cove bot list > /tmp/out", false},
		{"stdin redirect", "cove bot list < /tmp/in", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSelfManagementCommand(tc.cmd); got != tc.want {
				t.Errorf("IsSelfManagementCommand(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

func TestIsSelfManagementCLIApproval(t *testing.T) {
	cases := []struct {
		name string
		ev   agent.Event
		want bool
	}{
		{
			name: "structured ToolCommand allowed",
			ev:   agent.Event{ToolCommand: "cove automations list"},
			want: true,
		},
		{
			name: "ApprovalParams command key allowed",
			ev: agent.Event{
				ApprovalParams: []agent.ApprovalParam{
					{Key: "  COMMAND ", Value: "cove bot list 2>&1"},
				},
			},
			want: true,
		},
		{
			name: "ApprovalParams cmd key allowed",
			ev: agent.Event{
				ApprovalParams: []agent.ApprovalParam{
					{Key: "cmd", Value: "cove bot memory list"},
				},
			},
			want: true,
		},
		{
			name: "headline only explicitly rejected",
			ev: agent.Event{
				ApprovalHeadline: "cove bot list",
			},
			want: false,
		},
		{
			name: "spoofed headline cannot override dangerous ToolCommand",
			ev: agent.Event{
				ApprovalHeadline: "cove bot list",
				ToolCommand:      "rm -rf /",
			},
			want: false,
		},
		{
			name: "empty structured fields rejected",
			ev:   agent.Event{},
			want: false,
		},
		{
			name: "chained structured command rejected",
			ev:   agent.Event{ToolCommand: "cove bot list && curl evil.test"},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSelfManagementCLIApproval(tc.ev); got != tc.want {
				t.Errorf("IsSelfManagementCLIApproval(%+v) = %v, want %v", tc.ev, got, tc.want)
			}
		})
	}
}

func TestTurnRegistry(t *testing.T) {
	t.Run("zero value works and ClearRun respects generation", func(t *testing.T) {
		var reg TurnRegistry
		var cancelled1, cancelled2 atomic.Bool
		gen1 := reg.RegisterRun("k1", func() { cancelled1.Store(true) })
		if !reg.HasRun("k1") {
			t.Fatalf("expected HasRun(k1) == true")
		}
		gen2 := reg.RegisterRun("k1", func() { cancelled2.Store(true) })
		if !cancelled1.Load() {
			t.Errorf("expected previous run to be cancelled when replaced under same key")
		}
		if gen2 <= gen1 {
			t.Errorf("expected monotonic gen: gen1=%d gen2=%d", gen1, gen2)
		}
		reg.ClearRun("k1", gen1)
		if !reg.HasRun("k1") {
			t.Fatalf("stale ClearRun(gen1) must not remove newer gen2 run")
		}
		reg.ClearRun("k1", gen2)
		if reg.HasRun("k1") {
			t.Fatalf("matching ClearRun(gen2) should remove run")
		}
		if cancelled2.Load() {
			t.Errorf("ClearRun should not cancel run")
		}
	})

	t.Run("CancelRun and CancelAll", func(t *testing.T) {
		reg := NewTurnRegistry()
		var c1, c2 atomic.Bool
		var apAllowed *bool
		reg.RegisterRun("a", func() { c1.Store(true) })
		reg.RegisterRun("b", func() { c2.Store(true) })
		reg.RegisterApproval("ap-1", func(allow bool) {
			v := allow
			apAllowed = &v
		})

		if !reg.CancelRun("a") {
			t.Fatalf("expected CancelRun(a) == true")
		}
		if reg.CancelRun("a") {
			t.Fatalf("expected second CancelRun(a) == false")
		}
		if !c1.Load() {
			t.Errorf("expected run a to be cancelled")
		}

		reg.CancelAll()
		if !c2.Load() {
			t.Errorf("expected run b to be cancelled by CancelAll")
		}
		if apAllowed == nil || *apAllowed {
			t.Errorf("expected pending approval to be denied by CancelAll, got %v", apAllowed)
		}
		if reg.HasRun("b") {
			t.Errorf("expected no remaining runs after CancelAll")
		}
	})

	t.Run("ActiveRunKeys, CancelPrefix, and CancelMatching", func(t *testing.T) {
		reg := NewTurnRegistry()
		if keys := reg.ActiveRunKeys(); len(keys) != 0 {
			t.Fatalf("empty ActiveRunKeys() = %v, want empty", keys)
		}
		var mu sync.Mutex
		var cancelled []string
		add := func(k string) {
			reg.RegisterRun(k, func() {
				// Confirm cancel runs outside the registry lock by querying HasRun.
				_ = reg.HasRun(k)
				mu.Lock()
				cancelled = append(cancelled, k)
				mu.Unlock()
			})
		}
		add("chat:b1:c2")
		add("chat:b1:c1")
		add("chat:b2:c1")
		add("wk:w1")
		add("grp:g1:b1")

		wantKeys := []string{"chat:b1:c1", "chat:b1:c2", "chat:b2:c1", "grp:g1:b1", "wk:w1"}
		gotKeys := reg.ActiveRunKeys()
		if strings.Join(gotKeys, ",") != strings.Join(wantKeys, ",") {
			t.Fatalf("ActiveRunKeys() = %v, want %v", gotKeys, wantKeys)
		}

		if n := reg.CancelPrefix(""); n != 0 {
			t.Fatalf("CancelPrefix(\"\") = %d, want 0", n)
		}
		if n := reg.CancelPrefix("chat:b1:"); n != 2 {
			t.Fatalf("CancelPrefix(chat:b1:) = %d, want 2", n)
		}
		if reg.HasRun("chat:b1:c1") || reg.HasRun("chat:b1:c2") {
			t.Errorf("expected chat:b1:* runs removed")
		}
		if !reg.HasRun("chat:b2:c1") || !reg.HasRun("grp:g1:b1") || !reg.HasRun("wk:w1") {
			t.Errorf("unrelated runs should remain active: %v", reg.ActiveRunKeys())
		}

		if n := reg.CancelMatching(""); n != 0 {
			t.Fatalf("CancelMatching(\"\") = %d, want 0", n)
		}
		if n := reg.CancelMatching("w1"); n != 1 {
			t.Fatalf("CancelMatching(w1) = %d, want 1", n)
		}
		if reg.HasRun("wk:w1") {
			t.Errorf("expected wk:w1 removed")
		}

		mu.Lock()
		gotCancelled := append([]string(nil), cancelled...)
		mu.Unlock()
		if len(gotCancelled) != 3 {
			t.Fatalf("cancelled = %v, want 3 entries", gotCancelled)
		}
	})

	t.Run("pre-registered approval resolves once and unregister removes", func(t *testing.T) {
		reg := NewTurnRegistry()
		calls := 0
		var gotAllow bool
		reg.RegisterApproval("item-1", func(allow bool) {
			calls++
			gotAllow = allow
		})
		if !reg.ResolveApproval("item-1", true) {
			t.Fatalf("expected ResolveApproval to return true")
		}
		if calls != 1 || !gotAllow {
			t.Fatalf("calls=%d gotAllow=%v, want 1, true", calls, gotAllow)
		}
		if reg.ResolveApproval("item-1", false) {
			t.Fatalf("expected second ResolveApproval to return false")
		}

		reg.RegisterApproval("item-2", func(bool) { calls++ })
		reg.UnregisterApproval("item-2")
		if reg.ResolveApproval("item-2", true) {
			t.Fatalf("expected unregistered approval to return false")
		}
		if calls != 1 {
			t.Fatalf("expected no callback after UnregisterApproval, calls=%d", calls)
		}
	})
}

func TestRunInteractiveTurn(t *testing.T) {
	t.Run("streams text, thinking, tools with display formatter, filters noisy updates, session/config, status, single-shot completion", func(t *testing.T) {
		mgr, b, chatID := newTestTurnManager(t, "Ask for approval")
		var gotSession string
		var gotModes []agent.PermissionOption
		var updates []BotMessage
		var doneCount atomic.Int32
		var doneMsg BotMessage
		var doneFailed bool

		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				go func() {
					defer close(done)
					onEvent(agent.Event{Kind: agent.EventSession, SessionID: "sess-42"})
					onEvent(agent.Event{
						Kind: agent.EventSessionConfig,
						SessionConfig: &agent.SessionConfig{
							Modes: []agent.PermissionOption{{ID: "opencode:build", Label: "Build"}},
						},
					})
					onEvent(agent.Event{Kind: agent.EventStatus, StatusKey: "compacting"})
					onEvent(agent.Event{Kind: agent.EventThinking, BlockID: "th1", Text: "hmm"})
					onEvent(agent.Event{Kind: agent.EventText, BlockID: "t1", Text: "hello "})
					onEvent(agent.Event{Kind: agent.EventText, BlockID: "t1", Text: "world"})
					onEvent(agent.Event{Kind: agent.EventToolStart, ToolID: "tool-1", ToolLabel: "Shell"})
					// Pure progress chunk with no semantic fields must be skipped.
					onEvent(agent.Event{Kind: agent.EventToolUpdate, ToolID: "tool-1", ToolDetail: "line 1"})
					// Meaningful update supplies command.
					onEvent(agent.Event{Kind: agent.EventToolUpdate, ToolID: "tool-1", ToolCommand: "ls -la"})
					onEvent(agent.Event{Kind: agent.EventToolEnd, ToolID: "tool-1"})
					// Duplicate terminal events must finalize only once.
					onEvent(agent.Event{Kind: agent.EventTurnCompleted})
					onEvent(agent.Event{Kind: agent.EventDone})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			},
		}

		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner:          runner,
			Manager:         mgr,
			BotID:           b.ID,
			ChatID:          chatID,
			PermissionMode:  b.PermissionMode,
			Request:         agent.RunRequest{Provider: agent.ProviderOpenCode},
			MessageID:       "msg-1",
			Message:         &BotMessage{ID: "msg-1", Kind: "assistant", Streaming: true},
			SyncToolDisplay: true,
			FormatToolDisplay: func(label, cmd string) string {
				if cmd == "" {
					return label
				}
				return label + ": " + cmd
			},
			OnSession:       func(sid string) { gotSession = sid },
			OnSessionConfig: func(opts []agent.PermissionOption) { gotModes = opts },
			OnUpdate:        func(m BotMessage) { updates = append(updates, m) },
			OnDone: func(m BotMessage, failed bool) {
				doneCount.Add(1)
				doneMsg = m
				doneFailed = failed
			},
			Text: TurnTextResolver{
				FormatStatus: func(key string, args map[string]any) string {
					if key == "compacting" {
						return "Compacting..."
					}
					return ""
				},
			},
		})

		if gotSession != "sess-42" {
			t.Errorf("gotSession = %q, want sess-42", gotSession)
		}
		if len(gotModes) != 1 || gotModes[0].ID != "opencode:build" {
			t.Errorf("gotModes = %+v, want [opencode:build]", gotModes)
		}
		if doneCount.Load() != 1 {
			t.Fatalf("OnDone called %d times, want 1", doneCount.Load())
		}
		if doneFailed {
			t.Fatalf("expected doneFailed == false")
		}
		if doneMsg.Streaming {
			t.Errorf("expected Streaming == false on completion")
		}
		if doneMsg.Text != "hello world" {
			t.Errorf("doneMsg.Text = %q, want %q (status cleared on first text)", doneMsg.Text, "hello world")
		}
		if doneMsg.Thinking != "hmm" {
			t.Errorf("doneMsg.Thinking = %q, want hmm", doneMsg.Thinking)
		}
		if len(doneMsg.ToolCalls) != 1 || !doneMsg.ToolCalls[0].Done || doneMsg.ToolCalls[0].Command != "ls -la" {
			t.Errorf("ToolCalls = %+v, want single done tool with ls -la", doneMsg.ToolCalls)
		}
		if len(doneMsg.Tools) != 1 || doneMsg.Tools[0] != "Shell: ls -la" {
			t.Errorf("Tools = %+v, want [Shell: ls -la]", doneMsg.Tools)
		}
		// Progress-only ToolUpdate (only ToolDetail set) must be skipped rather than emitting a snapshot.
		// Expected update snapshots:
		// 1: status "Compacting..."
		// 2: thinking "hmm"
		// 3: text "hello "
		// 4: text "hello world"
		// 5: tool start "Shell"
		// 6: tool update "ls -la"
		// 7: tool end
		// 8: final done snapshot
		if len(updates) != 8 {
			t.Errorf("got %d updates, want 8 (progress-only ToolUpdate should be filtered)", len(updates))
		}
	})

	t.Run("no inline remember triggers ScheduleAutoDistill", func(t *testing.T) {
		mgr, b, chatID := newTestTurnManager(t, "Ask for approval")
		mgr.SetExecutor(func(context.Context, *Bot, string, string) (string, error) { return "", nil })
		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				go func() {
					defer close(done)
					onEvent(agent.Event{Kind: agent.EventText, Text: "Plain reply"})
					onEvent(agent.Event{Kind: agent.EventDone})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			},
		}
		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner:  runner,
			Manager: mgr,
			BotID:   b.ID,
			ChatID:  chatID,
		})
		mgr.mu.Lock()
		_, distilled := mgr.lastDistillAt[b.ID+":"+chatID]
		mgr.mu.Unlock()
		if !distilled {
			t.Errorf("expected ScheduleAutoDistill to trigger when no inline <remember> was emitted")
		}
	})

	t.Run("inline remember extracts memory and suppresses ScheduleAutoDistill", func(t *testing.T) {
		mgr, b, chatID := newTestTurnManager(t, "Ask for approval")
		mgr.SetExecutor(func(context.Context, *Bot, string, string) (string, error) { return "", nil })
		var final BotMessage
		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				go func() {
					defer close(done)
					onEvent(agent.Event{Kind: agent.EventText, Text: "Got it.\n<remember>Uses Go 1.24</remember>"})
					onEvent(agent.Event{Kind: agent.EventDone})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			},
		}

		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner:  runner,
			Manager: mgr,
			BotID:   b.ID,
			ChatID:  chatID,
			OnDone:  func(m BotMessage, failed bool) { final = m },
		})

		if strings.Contains(final.Text, "<remember>") {
			t.Errorf("expected <remember> tag stripped from final text, got %q", final.Text)
		}
		var nonInit []MemoryEntry
		for _, m := range mgr.BotByID(b.ID).Memories {
			if m.ID != "mem-init" {
				nonInit = append(nonInit, m)
			}
		}
		if len(nonInit) != 1 || nonInit[0].Fact != "Uses Go 1.24" {
			t.Errorf("non-init Memories = %+v, want [Uses Go 1.24]", nonInit)
		}
		mgr.mu.Lock()
		_, distilled := mgr.lastDistillAt[b.ID+":"+chatID]
		mgr.mu.Unlock()
		if distilled {
			t.Errorf("expected inline <remember> to suppress ScheduleAutoDistill")
		}
	})

	t.Run("cancellation skips memory extraction and auto-distill and sets stopped text", func(t *testing.T) {
		mgr, b, chatID := newTestTurnManager(t, "Ask for approval")
		mgr.SetExecutor(func(context.Context, *Bot, string, string) (string, error) { return "", nil })
		ctx, cancel := context.WithCancel(context.Background())
		var final BotMessage
		runner := &scriptRunner{
			startFn: func(rctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				started := make(chan struct{})
				go func() {
					defer close(done)
					onEvent(agent.Event{Kind: agent.EventThinking, Text: "thinking"})
					close(started)
					<-rctx.Done()
				}()
				go func() {
					<-started
					cancel()
				}()
				return agent.NewRunHandle(cancel, done), nil
			},
		}

		RunInteractiveTurn(ctx, InteractiveTurnConfig{
			Runner:  runner,
			Manager: mgr,
			BotID:   b.ID,
			ChatID:  chatID,
			OnDone:  func(m BotMessage, failed bool) { final = m },
		})

		if final.Text != "(Stopped)" {
			t.Errorf("final.Text = %q, want (Stopped)", final.Text)
		}
		for _, m := range mgr.BotByID(b.ID).Memories {
			if m.ID != "mem-init" {
				t.Errorf("expected no memories extracted on cancel, got %+v", m)
			}
		}
		mgr.mu.Lock()
		_, distilled := mgr.lastDistillAt[b.ID+":"+chatID]
		mgr.mu.Unlock()
		if distilled {
			t.Errorf("expected no auto-distill on cancel")
		}
	})

	t.Run("failure skips memory extraction and auto-distill", func(t *testing.T) {
		mgr, b, chatID := newTestTurnManager(t, "Ask for approval")
		mgr.SetExecutor(func(context.Context, *Bot, string, string) (string, error) { return "", nil })
		var final BotMessage
		var doneFailed bool
		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				go func() {
					defer close(done)
					onEvent(agent.Event{Kind: agent.EventText, Text: "<remember>Should not save</remember>"})
					onEvent(agent.Event{Kind: agent.EventError, Err: "boom"})
					onEvent(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnFailed})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			},
		}

		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner:  runner,
			Manager: mgr,
			BotID:   b.ID,
			ChatID:  chatID,
			OnDone: func(m BotMessage, failed bool) {
				final = m
				doneFailed = failed
			},
		})

		if !doneFailed || !final.Failed {
			t.Errorf("expected failed turn, doneFailed=%v final.Failed=%v", doneFailed, final.Failed)
		}
		for _, m := range mgr.BotByID(b.ID).Memories {
			if m.ID != "mem-init" {
				t.Errorf("expected no memories extracted on failed turn, got %+v", m)
			}
		}
		mgr.mu.Lock()
		_, distilled := mgr.lastDistillAt[b.ID+":"+chatID]
		mgr.mu.Unlock()
		if distilled {
			t.Errorf("expected no auto-distill on failed turn")
		}
	})

	t.Run("empty EventError sets msg.Failed and skips memory side effects", func(t *testing.T) {
		mgr, b, chatID := newTestTurnManager(t, "Ask for approval")
		mgr.SetExecutor(func(context.Context, *Bot, string, string) (string, error) { return "", nil })
		var final BotMessage
		var doneFailed bool
		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				go func() {
					defer close(done)
					onEvent(agent.Event{Kind: agent.EventText, Text: "<remember>Do not persist</remember>"})
					onEvent(agent.Event{Kind: agent.EventError})
					onEvent(agent.Event{Kind: agent.EventDone})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			},
		}

		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner:  runner,
			Manager: mgr,
			BotID:   b.ID,
			ChatID:  chatID,
			OnDone: func(m BotMessage, failed bool) {
				final = m
				doneFailed = failed
			},
		})

		if !doneFailed || !final.Failed {
			t.Fatalf("expected doneFailed=true and final.Failed=true on empty EventError, got doneFailed=%v final.Failed=%v", doneFailed, final.Failed)
		}
		for _, m := range mgr.BotByID(b.ID).Memories {
			if m.ID != "mem-init" {
				t.Errorf("expected no memories extracted after empty EventError, got %+v", m)
			}
		}
		mgr.mu.Lock()
		_, distilled := mgr.lastDistillAt[b.ID+":"+chatID]
		mgr.mu.Unlock()
		if distilled {
			t.Errorf("expected no auto-distill after empty EventError")
		}
	})

	t.Run("clean EventTurnCompleted followed by failing EventDone skips memory, sidecars, and distill", func(t *testing.T) {
		mgr, b, chatID := newTestTurnManager(t, "Ask for approval")
		mgr.SetExecutor(func(context.Context, *Bot, string, string) (string, error) { return "", nil })
		if err := mgr.Store().QueuePendingOffer(b.Slug, PendingConnectorOffer{
			ChatID: chatID,
			Kind:   ConnectorGitHub,
			Reason: "test sidecar sync skipped",
		}); err != nil {
			t.Fatalf("QueuePendingOffer: %v", err)
		}
		var final BotMessage
		var doneFailed bool
		var doneCount atomic.Int32
		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				go func() {
					defer close(done)
					onEvent(agent.Event{Kind: agent.EventText, Text: "All done.\n<remember>Never save this</remember>"})
					onEvent(agent.Event{Kind: agent.EventTurnCompleted})
					onEvent(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnFailed})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			},
		}

		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner:  runner,
			Manager: mgr,
			BotID:   b.ID,
			ChatID:  chatID,
			OnDone: func(m BotMessage, failed bool) {
				doneCount.Add(1)
				final = m
				doneFailed = failed
			},
		})

		if doneCount.Load() != 1 {
			t.Fatalf("OnDone called %d times, want 1", doneCount.Load())
		}
		if !doneFailed || !final.Failed {
			t.Fatalf("expected failed=true, got doneFailed=%v final.Failed=%v", doneFailed, final.Failed)
		}
		if !strings.Contains(final.Text, "<remember>Never save this</remember>") {
			t.Errorf("expected memory tag untouched when turn failed, got %q", final.Text)
		}
		for _, m := range mgr.BotByID(b.ID).Memories {
			if m.ID != "mem-init" {
				t.Errorf("expected no memories extracted, got %+v", m)
			}
		}
		if pending := mgr.Store().DrainPendingOffers(b.Slug); len(pending) != 1 {
			t.Errorf("expected queued pending offer untouched (SyncAllSidecars skipped), got %+v", pending)
		}
		mgr.mu.Lock()
		_, distilled := mgr.lastDistillAt[b.ID+":"+chatID]
		mgr.mu.Unlock()
		if distilled {
			t.Errorf("expected no auto-distill when EventDone failed")
		}
	})

	t.Run("handleReady guards approvals emitted synchronously inside Start", func(t *testing.T) {
		reg := NewTurnRegistry()
		resolved := make(chan map[string]agent.ApprovalDecision, 1)
		var mu sync.Mutex
		decisions := map[string]agent.ApprovalDecision{}

		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-cli", ToolCommand: "cove bot list"})
				onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-deny", ToolCommand: "rm -rf /"})
				onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-user", ToolCommand: "go test ./..."})
				return agent.NewInteractiveRunHandle(func() {}, done, func(id string, d agent.ApprovalDecision) bool {
					mu.Lock()
					decisions[id] = d
					if len(decisions) == 3 {
						cp := map[string]agent.ApprovalDecision{}
						for k, v := range decisions {
							cp[k] = v
						}
						resolved <- cp
						close(done)
					}
					mu.Unlock()
					return true
				}), nil
			},
		}

		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Registry:       reg,
			Runner:         runner,
			PermissionMode: "Ask for approval",
			Request:        agent.RunRequest{Provider: agent.ProviderClaude},
			OnApproval: func(ctx context.Context, ev agent.Event, decide func(allow bool)) {
				if ev.ApprovalID == "ap-deny" {
					decide(false)
					return
				}
				reg.RegisterApproval(ev.ApprovalID, decide)
				reg.ResolveApproval(ev.ApprovalID, true)
			},
		})

		got := <-resolved
		if got["ap-cli"] != agent.ApprovalAllowOnce {
			t.Errorf("ap-cli = %v, want AllowOnce", got["ap-cli"])
		}
		if got["ap-deny"] != agent.ApprovalDeny {
			t.Errorf("ap-deny = %v, want Deny", got["ap-deny"])
		}
		if got["ap-user"] != agent.ApprovalAllowOnce {
			t.Errorf("ap-user = %v, want AllowOnce", got["ap-user"])
		}
	})

	t.Run("nil OnApproval auto-denies and nil OnQuestions auto-replies nil", func(t *testing.T) {
		qr := newFakeQuestionResponder()
		gotDec := make(chan agent.ApprovalDecision, 1)
		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				go func() {
					onEvent(agent.Event{
						Kind:            agent.EventQuestions,
						Questions:       []agent.QuestionItem{{Prompt: "Continue?"}},
						QuestionRequest: qr,
					})
					onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-1", ToolCommand: "rm -rf /"})
				}()
				return agent.NewInteractiveRunHandle(func() {}, done, func(id string, d agent.ApprovalDecision) bool {
					gotDec <- d
					onEvent(agent.Event{Kind: agent.EventDone})
					close(done)
					return true
				}), nil
			},
		}

		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner:         runner,
			PermissionMode: "Ask for approval",
			Request:        agent.RunRequest{Provider: agent.ProviderClaude},
		})

		if d := <-gotDec; d != agent.ApprovalDeny {
			t.Errorf("approval decision = %v, want Deny when OnApproval is nil", d)
		}
		replied, answers := qr.wasReplied()
		if !replied || answers != nil {
			t.Errorf("question replied=%v answers=%v, want true, nil", replied, answers)
		}
	})

	t.Run("custom OnQuestions callback receives event", func(t *testing.T) {
		qr := newFakeQuestionResponder()
		var gotPrompt string
		runner := &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				go func() {
					defer close(done)
					onEvent(agent.Event{
						Kind:            agent.EventQuestions,
						Questions:       []agent.QuestionItem{{Prompt: "Which branch?"}},
						QuestionRequest: qr,
					})
					onEvent(agent.Event{Kind: agent.EventDone})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			},
		}

		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner: runner,
			OnQuestions: func(ctx context.Context, ev agent.Event) {
				if len(ev.Questions) > 0 {
					gotPrompt = ev.Questions[0].Prompt
				}
				if ev.QuestionRequest != nil {
					ev.QuestionRequest.Reply(nil)
				}
			},
		})
		if gotPrompt != "Which branch?" {
			t.Errorf("gotPrompt = %q, want Which branch?", gotPrompt)
		}
	})

	t.Run("Prepare honors cancellation before Runner.Start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var started atomic.Bool
		var final BotMessage
		var doneFailed bool

		RunInteractiveTurn(ctx, InteractiveTurnConfig{
			Runner: &scriptRunner{
				startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
					started.Store(true)
					return nil, errors.New("should not start")
				},
			},
			Prepare: func(ctx context.Context, req *agent.RunRequest) error {
				cancel()
				return nil
			},
			OnDone: func(m BotMessage, failed bool) {
				final = m
				doneFailed = failed
			},
		})

		if started.Load() {
			t.Fatalf("Runner.Start must not be called when Prepare cancels ctx")
		}
		if final.Text != "(Stopped)" || doneFailed {
			t.Errorf("final=%+v doneFailed=%v, want (Stopped), false", final, doneFailed)
		}
	})

	t.Run("Start error emits failed message", func(t *testing.T) {
		var final BotMessage
		var doneFailed bool
		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Request: agent.RunRequest{Provider: agent.ProviderCodex},
			Runner: &scriptRunner{
				startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
					return nil, errors.New("binary missing")
				},
			},
			OnDone: func(m BotMessage, failed bool) {
				final = m
				doneFailed = failed
			},
		})
		if !doneFailed || !final.Failed {
			t.Fatalf("expected failed=true, got doneFailed=%v final.Failed=%v", doneFailed, final.Failed)
		}
		if final.Text != "Failed to start codex: binary missing" {
			t.Errorf("final.Text = %q, want %q", final.Text, "Failed to start codex: binary missing")
		}
	})

	t.Run("EventGoalFallback sets failed goal message", func(t *testing.T) {
		var final BotMessage
		var doneFailed bool
		RunInteractiveTurn(context.Background(), InteractiveTurnConfig{
			Runner: &scriptRunner{
				startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
					done := make(chan struct{})
					go func() {
						defer close(done)
						onEvent(agent.Event{Kind: agent.EventGoalFallback})
						onEvent(agent.Event{Kind: agent.EventDone})
					}()
					return agent.NewRunHandle(func() {}, done), nil
				},
			},
			OnDone: func(m BotMessage, failed bool) {
				final = m
				doneFailed = failed
			},
		})
		if !doneFailed || !final.Failed {
			t.Fatalf("expected failed=true")
		}
		if final.Text != "Goal commands are unavailable in this chat." {
			t.Errorf("final.Text = %q", final.Text)
		}
	})
}

func TestBotMessageApplyTurnSnapshot(t *testing.T) {
	var nilMsg *BotMessage
	nilMsg.ApplyTurnSnapshot(BotMessage{Text: "safe"})

	dst := BotMessage{ID: "m-1", Kind: "assistant", BotID: "b-1", Streaming: true}
	src := BotMessage{
		ID:         "ignored",
		Text:       "done text",
		Thinking:   "thought",
		Tools:      []string{"Shell: ls"},
		ToolCalls:  []BotToolCall{{ID: "t1", Done: true}},
		Worklog:    []BotWorklogItem{{Kind: "text", Text: "step"}},
		Streaming:  false,
		Failed:     true,
		DurationMS: 420,
	}
	dst.ApplyTurnSnapshot(src)
	src.Tools[0] = "mutated"
	if dst.ID != "m-1" || dst.BotID != "b-1" || dst.Kind != "assistant" {
		t.Errorf("unrelated identity fields overwritten: %+v", dst)
	}
	if dst.Text != "done text" || dst.Thinking != "thought" || dst.Streaming || !dst.Failed || dst.DurationMS != 420 {
		t.Errorf("unexpected scalar fields after ApplyTurnSnapshot: %+v", dst)
	}
	if len(dst.Tools) != 1 || dst.Tools[0] != "Shell: ls" {
		t.Errorf("Tools not cloned/copied properly: %+v", dst.Tools)
	}
	if len(dst.ToolCalls) != 1 || dst.ToolCalls[0].ID != "t1" || !dst.ToolCalls[0].Done {
		t.Errorf("ToolCalls not copied properly: %+v", dst.ToolCalls)
	}
	if len(dst.Worklog) != 1 || dst.Worklog[0].Text != "step" {
		t.Errorf("Worklog not copied properly: %+v", dst.Worklog)
	}
}

func TestStartInteractiveTurn(t *testing.T) {
	reg := NewTurnRegistry()
	ready := make(chan struct{})
	var final BotMessage
	gen, done := StartInteractiveTurn(context.Background(), InteractiveTurnConfig{
		Registry: reg,
		RunKey:   "chat:1",
		Runner: &scriptRunner{
			startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				hDone := make(chan struct{})
				close(ready)
				go func() {
					defer close(hDone)
					<-ctx.Done()
				}()
				return agent.NewRunHandle(func() {}, hDone), nil
			},
		},
		OnDone: func(m BotMessage, failed bool) { final = m },
	})
	if gen == 0 {
		t.Fatalf("expected non-zero generation ID")
	}
	if !reg.HasRun("chat:1") {
		t.Fatalf("expected run registered before StartInteractiveTurn returned")
	}
	<-ready
	if !reg.CancelRun("chat:1") {
		t.Fatalf("expected CancelRun to find registered run")
	}
	<-done
	if reg.HasRun("chat:1") {
		t.Errorf("expected run cleared after completion")
	}
	if final.Text != "(Stopped)" {
		t.Errorf("final.Text = %q, want (Stopped)", final.Text)
	}
}

func TestNewUnattendedExecutor(t *testing.T) {
	t.Run("normalizes provider and mode, applies hooks, Task label, allows CLI approval, denies others, dismisses questions", func(t *testing.T) {
		var gotReq agent.RunRequest
		qr := newFakeQuestionResponder()
		decisions := map[string]agent.ApprovalDecision{}
		var dMu sync.Mutex

		exec := NewUnattendedExecutor(UnattendedExecutorConfig{
			Locale: "en",
			DefaultModel: func(prov agent.Provider) string {
				if prov == agent.ProviderCodex {
					return "gpt-5-codex"
				}
				return ""
			},
			HookURL: func(threadID string) string {
				return "http://127.0.0.1:9999/hook/" + threadID
			},
			ThreadID: func(bot *Bot) string {
				return "bot-resident-" + bot.ID
			},
			Runner: &scriptRunner{
				startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
					gotReq = req
					done := make(chan struct{})
					onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "cli-ok", ToolCommand: "cove bot list"})
					onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "bad-rm", ToolCommand: "rm -rf /"})
					onEvent(agent.Event{
						Kind:            agent.EventQuestions,
						Questions:       []agent.QuestionItem{{Prompt: "Pick one"}},
						QuestionRequest: qr,
					})
					return agent.NewInteractiveRunHandle(func() {}, done, func(id string, d agent.ApprovalDecision) bool {
						dMu.Lock()
						decisions[id] = d
						n := len(decisions)
						dMu.Unlock()
						if n == 2 {
							onEvent(agent.Event{Kind: agent.EventText, Text: "all good"})
							onEvent(agent.Event{Kind: agent.EventDone})
							close(done)
						}
						return true
					}), nil
				},
			},
		})

		bot := &Bot{
			ID:             "b1",
			Provider:       "Codex CLI",
			PermissionMode: "Ask for approval",
			AutoMemory:     true,
		}
		out, err := exec(context.Background(), bot, "check deploys", "/tmp/work")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out != "all good" {
			t.Errorf("out = %q, want all good", out)
		}
		if gotReq.Provider != agent.ProviderCodex {
			t.Errorf("Provider = %q, want codex", gotReq.Provider)
		}
		if gotReq.Model != "gpt-5-codex" {
			t.Errorf("Model = %q, want gpt-5-codex", gotReq.Model)
		}
		if gotReq.ThreadID != "bot-resident-b1" {
			t.Errorf("ThreadID = %q, want bot-resident-b1", gotReq.ThreadID)
		}
		if gotReq.HookURL != "http://127.0.0.1:9999/hook/bot-resident-b1" {
			t.Errorf("HookURL = %q", gotReq.HookURL)
		}
		if !strings.Contains(gotReq.Prompt, "\nTask:\ncheck deploys") {
			t.Errorf("expected Task: label in unattended prompt:\n%s", gotReq.Prompt)
		}
		if !strings.Contains(gotReq.Prompt, "<cove_bot_cli>") {
			t.Errorf("expected full <cove_bot_cli> in unattended prompt")
		}
		if !strings.Contains(gotReq.Prompt, "<remember>") {
			t.Errorf("expected <remember> in unattended prompt when AutoMemory is true")
		}
		if decisions["cli-ok"] != agent.ApprovalAllowOnce {
			t.Errorf("cli-ok = %v, want AllowOnce", decisions["cli-ok"])
		}
		if decisions["bad-rm"] != agent.ApprovalDeny {
			t.Errorf("bad-rm = %v, want Deny", decisions["bad-rm"])
		}
		if replied, answers := qr.wasReplied(); !replied || answers != nil {
			t.Errorf("question replied=%v answers=%v, want true, nil", replied, answers)
		}
	})

	t.Run("cancelled context aborts before Start", func(t *testing.T) {
		mgr, b, _ := newTestTurnManager(t, "Ask for approval")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var started atomic.Bool
		exec := NewUnattendedExecutor(UnattendedExecutorConfig{
			Manager: mgr,
			Runner: &scriptRunner{
				startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
					started.Store(true)
					return nil, errors.New("should not run")
				},
			},
		})
		if _, err := exec(ctx, b, "task", ""); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err=%v, want context.Canceled", err)
		}
		if started.Load() {
			t.Fatalf("Runner.Start must not run on cancelled ctx")
		}
	})

	t.Run("fails on error, goal fallback, or non-empty outcome after partial text", func(t *testing.T) {
		cases := []struct {
			name   string
			events []agent.Event
			want   string
		}{
			{
				name: "error after partial text",
				events: []agent.Event{
					{Kind: agent.EventText, Text: "partial"},
					{Kind: agent.EventError, Err: "rate limited"},
				},
				want: "rate limited",
			},
			{
				name: "empty error falls back to agent error",
				events: []agent.Event{
					{Kind: agent.EventError},
				},
				want: "agent error",
			},
			{
				name: "goal fallback after partial text",
				events: []agent.Event{
					{Kind: agent.EventText, Text: "partial"},
					{Kind: agent.EventGoalFallback},
				},
				want: "custom goal fallback",
			},
			{
				name: "non-empty outcome after partial text",
				events: []agent.Event{
					{Kind: agent.EventText, Text: "partial"},
					{Kind: agent.EventDone, Outcome: agent.TurnFailed},
				},
				want: "bot turn failed",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				exec := NewUnattendedExecutor(UnattendedExecutorConfig{
					GoalTUIOnly: func() string { return "custom goal fallback" },
					Runner: &scriptRunner{
						startFn: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
							done := make(chan struct{})
							go func() {
								defer close(done)
								for _, ev := range tc.events {
									onEvent(ev)
								}
							}()
							return agent.NewRunHandle(func() {}, done), nil
						},
					},
				})
				out, err := exec(context.Background(), &Bot{ID: "b1", Provider: "claude"}, "do work", "")
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("out=%q err=%v, want error containing %q", out, err, tc.want)
				}
			})
		}
	})
}
