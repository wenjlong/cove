package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/harness"
)

func closedDone() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

type recordingQuestionResponder struct {
	mu      sync.Mutex
	pending bool
	calls   int
	answers []QuestionAnswer
}

func newRecordingQuestionResponder() *recordingQuestionResponder {
	return &recordingQuestionResponder{pending: true}
}

func (r *recordingQuestionResponder) Pending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pending
}

func (r *recordingQuestionResponder) Reply(answers []QuestionAnswer) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.pending {
		return false
	}
	r.pending = false
	r.calls++
	r.answers = append([]QuestionAnswer(nil), answers...)
	return true
}

func (r *recordingQuestionResponder) snapshot() (int, []QuestionAnswer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls, append([]QuestionAnswer(nil), r.answers...)
}

func newLegacyClaudeAdapter(t *testing.T, cfgDir string, start func(context.Context, string, RunRequest, func(Event)) (*RunHandle, error)) *claudeAdapter {
	t.Helper()
	if cfgDir != "" {
		t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	}
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/claude", nil },
	}
	return newClaudeHarnessAdapter(claudeAdapterOptions{runtime: rt, start: start})
}

func TestClaudeStrictResumeFailureNeverStartsFresh(t *testing.T) {
	cfgDir := t.TempDir()
	workspace := t.TempDir()
	seedSyntheticClaudeSession(t, cfgDir, workspace, "known-session", "Known session")

	var startCalls atomic.Int32
	var mu sync.Mutex
	var captured RunRequest
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
		startCalls.Add(1)
		mu.Lock()
		captured = req
		mu.Unlock()
		return NewRunHandle(func() {}, closedDone()), nil
	})
	ctx := context.Background()

	for _, tc := range []struct {
		name string
		req  harness.TurnRequest
	}{
		{"resume", harness.TurnRequest{
			WorkspaceDir: workspace,
			Prompt:       "hello",
			Session: harness.SessionIntent{
				Mode:            harness.SessionResume,
				Ref:             harness.SessionRef{Harness: "claude", ID: "missing-session"},
				RequireExisting: true,
			},
		}},
		{"fork", harness.TurnRequest{
			WorkspaceDir: workspace,
			Prompt:       "hello",
			Session: harness.SessionIntent{
				Mode:            harness.SessionFork,
				Ref:             harness.SessionRef{Harness: "claude", ID: "missing-session"},
				RequireExisting: true,
			},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emitted := 0
			run, err := adapter.BeginTurn(ctx, tc.req, func(harness.Event) { emitted++ })
			if run != nil || !errors.Is(err, harness.ErrSessionNotFound) {
				t.Fatalf("BeginTurn = %v, %v; want ErrSessionNotFound", run, err)
			}
			if emitted != 0 {
				t.Fatalf("strict failure emitted %d events", emitted)
			}
		})
	}
	if got := startCalls.Load(); got != 0 {
		t.Fatalf("strict resume failure started %d backend turns", got)
	}

	// A seeded native session is accepted for strict resume and fork.
	for _, mode := range []harness.SessionMode{harness.SessionResume, harness.SessionFork} {
		emitted := []harness.Event{}
		run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
			ThreadID:     "strict-thread",
			WorkspaceDir: workspace,
			Prompt:       "resume",
			Session: harness.SessionIntent{
				Mode:            mode,
				Ref:             harness.SessionRef{Harness: "claude", ID: "known-session"},
				RequireExisting: true,
			},
		}, func(ev harness.Event) { emitted = append(emitted, ev) })
		if err != nil {
			t.Fatalf("BeginTurn(%s known session): %v", mode, err)
		}
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("%s completion = %+v", mode, completion)
		}
		mu.Lock()
		got := captured
		mu.Unlock()
		if got.SessionID != "known-session" || !got.RequireResume {
			t.Fatalf("%s legacy req = %+v", mode, got)
		}
		if (mode == harness.SessionFork) != got.ForkSession {
			t.Fatalf("%s ForkSession = %v", mode, got.ForkSession)
		}
	}

	// Non-strict resume keeps existing pass-through behavior.
	run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "resume unchecked",
		Session: harness.SessionIntent{
			Mode: harness.SessionResume,
			Ref:  harness.SessionRef{Harness: "claude", ID: "not-on-disk"},
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("non-strict resume: %v", err)
	}
	<-run.Done()
	mu.Lock()
	got := captured
	mu.Unlock()
	if got.SessionID != "not-on-disk" || got.ForkSession {
		t.Fatalf("non-strict resume legacy req = %+v", got)
	}

	// Malformed session references fail synchronously.
	for _, tc := range []struct {
		name string
		s    harness.SessionIntent
	}{
		{"wrong_harness", harness.SessionIntent{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "codex", ID: "known-session"}}},
		{"empty_id", harness.SessionIntent{Mode: harness.SessionFork, Ref: harness.SessionRef{Harness: "claude"}}},
		{"bad_mode", harness.SessionIntent{Mode: "bogus"}},
	} {
		if _, err := adapter.BeginTurn(ctx, harness.TurnRequest{WorkspaceDir: workspace, Prompt: "x", Session: tc.s}, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("%s error = %v, want ErrInvalidSession", tc.name, err)
		}
	}

	// Sessions observed during adapter turns are known for strict resume too.
	learned := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
		onEvent(Event{Kind: EventSession, SessionID: "learned-session"})
		return NewRunHandle(func() {}, closedDone()), nil
	})
	first, err := learned.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "start",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("learned start: %v", err)
	}
	<-first.Done()
	second, err := learned.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "resume",
		Session: harness.SessionIntent{
			Mode:            harness.SessionResume,
			Ref:             harness.SessionRef{Harness: "claude", ID: "learned-session"},
			RequireExisting: true,
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("resume learned session: %v", err)
	}
	<-second.Done()
}

type serializedEventRecorder struct {
	mu      sync.Mutex
	events  []harness.Event
	active  int
	overlap bool
}

func (r *serializedEventRecorder) emit(event harness.Event) {
	r.mu.Lock()
	if r.active > 0 {
		r.overlap = true
	}
	r.active++
	r.mu.Unlock()
	r.mu.Lock()
	r.events = append(r.events, event)
	r.active--
	r.mu.Unlock()
}

func (r *serializedEventRecorder) snapshot() []harness.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]harness.Event(nil), r.events...)
}

func TestClaudeLegacyEventMapping(t *testing.T) {
	cfgDir := t.TempDir()
	workspace := t.TempDir()
	done := make(chan struct{})
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
		onEvent(Event{Kind: EventSession, SessionID: "sess-map"})
		onEvent(Event{Kind: EventSessionInfo, SessionID: "sess-map", SessionTitle: "Mapped title"})
		onEvent(Event{Kind: EventSessionInfo, SessionID: "other-sess", SessionTitle: "Other title"})
		onEvent(Event{Kind: EventThinking, BlockID: "b1", Text: "think", ReplaceBlock: true})
		onEvent(Event{Kind: EventText, TextID: "t1", BlockID: "b2", Text: "hello", ReplaceBlock: true})
		onEvent(Event{Kind: EventToolStart, ToolID: "tool-1", ToolParentID: "parent", BlockID: "b3", ToolKind: "command", ToolAction: ToolActionCommand, ToolTarget: "echo", ToolSummary: "Run echo", ToolLabel: "Command", ToolHookName: "pre", ToolCommand: "echo hi", ToolDetail: "start detail", ToolMeta: "0s"})
		onEvent(Event{Kind: EventToolUpdate, ToolID: "tool-1", ToolMeta: "1s"})
		exit := 0
		onEvent(Event{Kind: EventToolEnd, ToolID: "tool-1", ToolDetail: "out", ToolExitCode: &exit, ToolImages: []string{"/img.png"}})
		onEvent(Event{Kind: EventToolDiscard, ToolID: "tool-d"})
		onEvent(Event{Kind: EventPlan, PlanSteps: []PlanStep{{Title: "step", Status: "in_progress"}}})
		onEvent(Event{Kind: EventUsage, Usage: &UsageStats{InputTokens: 1, OutputTokens: 2, ContextUsed: 3, ContextWindow: 200000}})
		onEvent(Event{Kind: EventStatus, StatusKey: "chat.retry", StatusArgs: map[string]any{"attempt": 1}, Text: "retry"})
		onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{{Name: "goal"}, {Name: "native", Description: "Native"}}})
		onEvent(Event{Kind: EventSessionConfig, SessionID: "sess-map", SessionConfig: &SessionConfig{
			Modes:         []PermissionOption{{ID: ModeClaudePlan, Label: "Plan", LabelKey: "perm.claude.plan", Danger: true}},
			Mode:          ModeClaudePlan,
			ServiceTiers:  []ServiceTier{{ID: "fast", Name: "Fast"}},
			CurrentTier:   "fast",
			ContextWindow: &ContextWindowConfig{Current: "200k", Choices: []ContextWindowChoice{{Value: "200k", Label: "200K"}}},
		}})
		onEvent(Event{Kind: EventBackgroundTasks, Tasks: []BackgroundTask{{ID: "task-1", ToolID: "tool-1", Label: "watch"}}})
		onEvent(Event{Kind: EventGoal, SessionID: "sess-map", Goal: &Goal{Objective: "Ship", Status: "active"}})
		onEvent(Event{Kind: EventGoalFallback, Text: "/goal"})
		onEvent(Event{Kind: EventSuggestions, Suggestions: []string{"next"}})
		onEvent(Event{Kind: EventLog, Text: "log line"})
		onEvent(Event{Kind: EventTurnCompleted})
		onEvent(Event{Kind: EventDone})
		return NewRunHandle(func() {}, done), nil
	})
	rec := &serializedEventRecorder{}
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		ThreadID: "map-thread", WorkspaceDir: workspace, Prompt: "map",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, rec.emit)
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	close(done)
	completion := <-run.Done()
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}
	if rec.overlap {
		t.Fatal("emit was invoked concurrently")
	}
	events := rec.snapshot()
	mapSess := harness.SessionRef{Harness: "claude", ID: "sess-map"}
	otherSess := harness.SessionRef{Harness: "claude", ID: "other-sess"}
	exit := 0
	want := []harness.Event{
		harness.SessionBound{Session: mapSess},
		harness.SessionInfo{Session: nil, Title: "Mapped title"},
		harness.SessionInfo{Session: &otherSess, Title: "Other title"},
		harness.ReasoningDelta{BlockID: "b1", Text: "think", Replace: true},
		harness.TextDelta{TextID: "t1", BlockID: "b2", Text: "hello", Replace: true},
		harness.ToolEvent{Phase: harness.ToolStarted, ID: "tool-1", ParentID: "parent", BlockID: "b3", Kind: "command", Action: harness.ToolActionCommand, Target: "echo", Summary: "Run echo", Label: "Command", HookName: "pre", Command: "echo hi", Output: "start detail", Meta: "0s"},
		harness.ToolEvent{Phase: harness.ToolUpdated, ID: "tool-1", Meta: "1s"},
		harness.ToolEvent{Phase: harness.ToolFinished, ID: "tool-1", Output: "out", ExitCode: &exit, Images: []string{"/img.png"}},
		harness.ToolDiscarded{ID: "tool-d"},
		harness.PlanUpdated{Steps: []harness.PlanStep{{Title: "step", Status: "in_progress"}}},
		harness.UsageUpdated{Usage: harness.Usage{InputTokens: 1, OutputTokens: 2, ContextUsed: 3, ContextWindow: 200000}},
		harness.StatusNote{Key: "chat.retry", Args: map[string]any{"attempt": 1}, Text: "retry"},
		harness.CommandsChanged{Commands: []harness.Command{
			{Name: "goal", Trigger: "/", Builtin: "goal"},
			{Name: "native", Description: "Native", Trigger: "/"},
			{Name: "compact", Trigger: "/", Builtin: "compact"},
			{Name: "review", Trigger: "/", Builtin: "review"},
		}},
		harness.SessionConfigChanged{
			Session:               mapSess,
			PermissionModes:       []harness.PermissionModeOption{{ID: harness.PermissionModeID(ModeClaudePlan), LabelKey: "perm.claude.plan", Label: "Plan", Danger: true}},
			CurrentPermissionMode: harness.PermissionModeID(ModeClaudePlan),
			ServiceTiers:          []harness.ServiceTierOption{{ID: "fast", Label: "Fast"}},
			CurrentServiceTier:    "fast",
			ContextWindow:         &harness.ContextWindowOption{ID: "200k", Label: "200K"},
		},
		harness.BackgroundTasksChanged{Session: &mapSess, Tasks: []harness.BackgroundTask{{ID: "task-1", ToolID: "tool-1", Label: "watch"}}},
		harness.GoalChanged{Session: &mapSess, Goal: &harness.Goal{Objective: "Ship", Status: "active"}},
		harness.GoalUnsupported{Command: "/goal"},
		harness.SuggestionsUpdated{Suggestions: []string{"next"}},
		harness.LogEntry{Name: "claude", Level: "info", Text: "log line"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("mapped events mismatch:\ngot  %#v\nwant %#v", events, want)
	}
}

func TestClaudeLegacyEmissionSerializedAndCompletionOutcomes(t *testing.T) {
	cfgDir := t.TempDir()
	workspace := t.TempDir()
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				onEvent(Event{Kind: EventText, Text: fmt.Sprintf("chunk-%d", i)})
			}(i)
		}
		wg.Wait()
		return NewRunHandle(func() {}, closedDone()), nil
	})
	rec := &serializedEventRecorder{}
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "parallel",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, rec.emit)
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}
	if rec.overlap {
		t.Fatal("concurrent legacy callbacks overlapped in emit")
	}
	if got := len(rec.snapshot()); got != 16 {
		t.Fatalf("events = %d, want 16", got)
	}

	failAdapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
		onEvent(Event{Kind: EventError, Err: "boom"})
		onEvent(Event{Kind: EventDone})
		return NewRunHandle(func() {}, doneChanClosed()), nil
	})
	failRun, err := failAdapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "fail",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("fail BeginTurn: %v", err)
	}
	if completion := <-failRun.Done(); completion.Outcome != harness.OutcomeFailed || completion.Err != "boom" {
		t.Fatalf("failed completion = %+v", completion)
	}

	interruptAdapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
		onEvent(Event{Kind: EventError, Err: "stream broke", Outcome: TurnInterrupted})
		onEvent(Event{Kind: EventDone})
		return NewRunHandle(func() {}, doneChanClosed()), nil
	})
	interruptRun, err := interruptAdapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "interrupt",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("interrupt BeginTurn: %v", err)
	}
	interruptCompletion := <-interruptRun.Done()
	if interruptCompletion.Outcome != harness.OutcomeInterrupted || interruptCompletion.Err != "" || interruptCompletion.Reason != "stream broke" {
		t.Fatalf("interrupted completion = %+v", interruptCompletion)
	}
}

func doneChanClosed() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func TestClaudeHandoffMaterialization(t *testing.T) {
	cfgDir := t.TempDir()
	workspace := t.TempDir()
	var (
		mu       sync.Mutex
		captured RunRequest
	)
	done := make(chan struct{})
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = req
		mu.Unlock()
		return NewRunHandle(func() {}, done), nil
	})
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "continue the task",
		Session:      harness.SessionIntent{Mode: harness.SessionNew},
		Handoff: &harness.HandoffContext{
			Turns: []harness.SessionTurn{
				{IsUser: true, Text: "Hello prior"},
				{
					Text:      "Reply prior",
					Reasoning: []string{"thought"},
					Tools: []harness.SessionToolCall{{
						ID: "tool-1", Action: harness.ToolActionCommand, Target: "echo hi", Summary: "run echo", Label: "Command",
					}},
				},
			},
			Note: "focus on tests",
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	mu.Lock()
	legacy := captured
	mu.Unlock()
	if len(legacy.Files) == 0 {
		t.Fatalf("handoff did not materialize a temp file: %+v", legacy)
	}
	handoffPath := legacy.Files[len(legacy.Files)-1]
	if !strings.Contains(legacy.Prompt, "Additional history for reference only") ||
		!strings.Contains(legacy.Prompt, "[Attached file: "+handoffPath+"]") ||
		!strings.Contains(legacy.Prompt, "continue the task") {
		t.Fatalf("handoff prompt = %q", legacy.Prompt)
	}
	data, err := os.ReadFile(handoffPath)
	if err != nil {
		t.Fatalf("read handoff snapshot: %v", err)
	}
	text := string(data)
	for _, want := range []string{"Hello prior", "Reply prior", "thought", "echo hi", "focus on tests"} {
		if !strings.Contains(text, want) {
			t.Fatalf("handoff snapshot missing %q:\n%s", want, text)
		}
	}
	close(done)
	if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}
	if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
		t.Fatalf("handoff temp file still exists after Done: %v", err)
	}
}

func TestClaudeInTurnApprovalAndQuestionInteractions(t *testing.T) {
	cfgDir := t.TempDir()
	workspace := t.TempDir()

	t.Run("approval", func(t *testing.T) {
		decisions := make(chan ApprovalDecision, 1)
		done := make(chan struct{})
		var resolveCalls atomic.Int32
		adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{
				Kind: EventApproval, ApprovalID: "ap-1", ToolID: "tool-1",
				ApprovalHeadline: "Run ls", ApprovalRisk: "high", ApprovalNote: "note",
				ApprovalParams:  []ApprovalParam{{Key: "Command", Value: "ls"}},
				ApprovalOptions: []ApprovalDecision{ApprovalDeny, ApprovalAllowOnce},
			})
			h := NewInteractiveRunHandle(func() {}, done, func(id string, decision ApprovalDecision) bool {
				if id != "ap-1" {
					return false
				}
				resolveCalls.Add(1)
				decisions <- decision
				return true
			})
			return h, nil
		})
		rec := &serializedEventRecorder{}
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "ap-thread", WorkspaceDir: workspace, Prompt: "approve",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, rec.emit)
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		events := rec.snapshot()
		if len(events) != 1 {
			t.Fatalf("initial events = %#v", events)
		}
		requested, ok := events[0].(harness.InteractionRequested)
		if !ok {
			t.Fatalf("event 0 = %#v, want InteractionRequested", events[0])
		}
		req := requested.Request
		if req.Ref.Harness != "claude" || req.Ref.ID == "" || req.Ref.ID == "ap-1" {
			t.Fatalf("approval ref = %+v", req.Ref)
		}
		if req.Kind != harness.InteractionApproval || req.ThreadID != "ap-thread" || req.WorkspaceDir != workspace {
			t.Fatalf("approval request = %+v", req)
		}
		if req.Approval == nil || req.Approval.ToolID != "tool-1" || req.Approval.Headline != "Run ls" ||
			req.Approval.Risk != "high" || req.Approval.Note != "note" ||
			!reflect.DeepEqual(req.Approval.Options, []harness.ApprovalDecision{harness.ApprovalDeny, harness.ApprovalAllowOnce}) {
			t.Fatalf("approval payload = %+v", req.Approval)
		}
		ctx := context.Background()
		if _, err := adapter.ResolveInteraction(ctx, req.Ref, harness.InteractionResponse{}); !errors.Is(err, harness.ErrInvalidInteraction) {
			t.Fatalf("empty response error = %v", err)
		}
		if _, err := adapter.ResolveInteraction(ctx, req.Ref, harness.InteractionResponse{Question: &harness.QuestionResponse{Cancel: true}}); !errors.Is(err, harness.ErrInvalidInteraction) {
			t.Fatalf("wrong kind error = %v", err)
		}
		if _, err := adapter.ResolveInteraction(ctx, req.Ref, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowAlways}}); !errors.Is(err, harness.ErrInvalidInteraction) {
			t.Fatalf("unavailable option error = %v", err)
		}
		status, err := adapter.ResolveInteraction(ctx, req.Ref, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}})
		if err != nil || status != harness.ResolutionAccepted {
			t.Fatalf("ResolveInteraction = %q, %v", status, err)
		}
		select {
		case decision := <-decisions:
			if decision != ApprovalAllowOnce {
				t.Fatalf("legacy decision = %v", decision)
			}
		default:
			t.Fatal("legacy handle did not receive approval decision")
		}
		if resolveCalls.Load() != 1 {
			t.Fatalf("resolve calls = %d", resolveCalls.Load())
		}
		events = rec.snapshot()
		if len(events) != 2 || events[1] != (harness.InteractionClosed{Ref: req.Ref}) {
			t.Fatalf("events after resolve = %#v", events)
		}
		status, err = adapter.ResolveInteraction(ctx, req.Ref, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalDeny}})
		if err != nil || status != harness.ResolutionAlreadyResolved {
			t.Fatalf("idempotent resolve = %q, %v", status, err)
		}
		if resolveCalls.Load() != 1 {
			t.Fatalf("idempotent resolve delivered another decision")
		}
		status, err = adapter.ResolveInteraction(ctx, harness.InteractionRef{Harness: "claude", ID: "missing"}, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}})
		if err != nil || status != harness.ResolutionNotFound {
			t.Fatalf("missing resolve = %q, %v", status, err)
		}
		for _, bad := range []harness.InteractionRef{{Harness: "other", ID: "x"}, {Harness: "claude"}, {}} {
			if _, err := adapter.ResolveInteraction(ctx, bad, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}}); !errors.Is(err, harness.ErrInvalidInteraction) {
				t.Fatalf("malformed ref %+v error = %v", bad, err)
			}
		}
		close(done)
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("completion = %+v", completion)
		}
	})

	t.Run("question", func(t *testing.T) {
		responder := newRecordingQuestionResponder()
		done := make(chan struct{})
		adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{
				Kind: EventQuestions, QuestionID: "q-1", QuestionRequest: responder,
				Questions: []QuestionItem{{
					Prompt: "Pick", Options: []QuestionOption{{Number: 1, Label: "One"}, {Number: 2, Label: "Two"}},
					HasOther: true, Required: true,
				}},
			})
			return NewRunHandle(func() {}, done), nil
		})
		rec := &serializedEventRecorder{}
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "ask",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, rec.emit)
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		events := rec.snapshot()
		if len(events) != 1 {
			t.Fatalf("initial events = %#v", events)
		}
		requested := events[0].(harness.InteractionRequested)
		req := requested.Request
		if req.Kind != harness.InteractionQuestion || req.Question == nil ||
			req.Question.Async || !req.Question.CanCancel || len(req.Question.Items) != 1 ||
			req.Question.Items[0].Prompt != "Pick" || len(req.Question.Items[0].Options) != 2 {
			t.Fatalf("question request = %+v", req)
		}
		answers := []harness.QuestionAnswer{{Selected: []int{1}, Other: "custom"}}
		status, err := adapter.ResolveInteraction(context.Background(), req.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Answers: answers},
		})
		if err != nil || status != harness.ResolutionAccepted {
			t.Fatalf("resolve question = %q, %v", status, err)
		}
		calls, gotAnswers := responder.snapshot()
		if calls != 1 || !reflect.DeepEqual(gotAnswers, answers) {
			t.Fatalf("responder calls=%d answers=%+v", calls, gotAnswers)
		}
		status, err = adapter.ResolveInteraction(context.Background(), req.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Cancel: true},
		})
		if err != nil || status != harness.ResolutionAlreadyResolved {
			t.Fatalf("idempotent question resolve = %q, %v", status, err)
		}
		events = rec.snapshot()
		if len(events) != 2 || events[1] != (harness.InteractionClosed{Ref: req.Ref}) {
			t.Fatalf("events after question resolve = %#v", events)
		}
		close(done)
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("completion = %+v", completion)
		}
	})

	t.Run("question_cancel_and_withdrawal", func(t *testing.T) {
		responder := newRecordingQuestionResponder()
		done := make(chan struct{})
		adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{
				Kind: EventQuestions, QuestionID: "q-cancel", QuestionRequest: responder,
				Questions: []QuestionItem{{Prompt: "Proceed?", Options: []QuestionOption{{Number: 1, Label: "Yes"}}}},
			})
			return NewRunHandle(func() {}, done), nil
		})
		rec := &serializedEventRecorder{}
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "ask",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, rec.emit)
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		req := rec.snapshot()[0].(harness.InteractionRequested).Request
		status, err := adapter.ResolveInteraction(context.Background(), req.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Cancel: true},
		})
		if err != nil || status != harness.ResolutionAccepted {
			t.Fatalf("cancel resolve = %q, %v", status, err)
		}
		calls, answers := responder.snapshot()
		if calls != 1 || len(answers) != 0 {
			t.Fatalf("cancel responder calls=%d answers=%+v", calls, answers)
		}
		close(done)
		<-run.Done()

		// A withdrawal event closes pending question interactions.
		withdrawResponder := newRecordingQuestionResponder()
		withdrawDone := make(chan struct{})
		withdrawAdapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{
				Kind: EventQuestions, QuestionID: "q-withdraw", QuestionRequest: withdrawResponder,
				Questions: []QuestionItem{{Prompt: "Pick", Options: []QuestionOption{{Number: 1, Label: "One"}}}},
			})
			onEvent(Event{Kind: EventQuestions})
			return NewRunHandle(func() {}, withdrawDone), nil
		})
		withdrawRec := &serializedEventRecorder{}
		withdrawRun, err := withdrawAdapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "ask",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, withdrawRec.emit)
		if err != nil {
			t.Fatalf("withdraw BeginTurn: %v", err)
		}
		withdrawEvents := withdrawRec.snapshot()
		if len(withdrawEvents) != 2 {
			t.Fatalf("withdraw events = %#v", withdrawEvents)
		}
		withdrawReq := withdrawEvents[0].(harness.InteractionRequested).Request
		if closedEv, ok := withdrawEvents[1].(harness.InteractionClosed); !ok || closedEv.Ref != withdrawReq.Ref {
			t.Fatalf("withdraw close event = %#v", withdrawEvents[1])
		}
		status, err = withdrawAdapter.ResolveInteraction(context.Background(), withdrawReq.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Cancel: true},
		})
		if err != nil || status != harness.ResolutionAlreadyResolved {
			t.Fatalf("resolve withdrawn = %q, %v", status, err)
		}
		close(withdrawDone)
		<-withdrawRun.Done()
	})
}

func TestClaudeCancelSteerStopTaskLegacyMapping(t *testing.T) {
	cfgDir := t.TempDir()
	workspace := t.TempDir()
	var (
		cancelCalls atomic.Int32
		cancelOnce  sync.Once
		done        = make(chan struct{})
		steerCalls  = make(chan struct {
			prompt string
			images []string
		}, 1)
		stopCalls = make(chan string, 2)
	)
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
		h := NewRunHandle(func() {
			cancelCalls.Add(1)
			cancelOnce.Do(func() { close(done) })
		}, done)
		h = h.WithSteer(func(prompt string, images []string) bool {
			steerCalls <- struct {
				prompt string
				images []string
			}{prompt: prompt, images: images}
			return true
		})
		h = h.WithTaskStop(func(id string) bool {
			stopCalls <- id
			return id == "task-1"
		})
		return h, nil
	})
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "start",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	if !run.Steer("continue", []harness.Attachment{
		{Kind: harness.AttachmentImage, Path: "/img.png"},
		{Kind: harness.AttachmentFile, Path: "/note.txt"},
	}) {
		t.Fatal("Steer returned false")
	}
	steer := <-steerCalls
	if steer.prompt != "continue\n\n[Attached file: /note.txt]" || !reflect.DeepEqual(steer.images, []string{"/img.png"}) {
		t.Fatalf("steer = %+v", steer)
	}
	if run.Steer("bad", []harness.Attachment{{Kind: "bogus"}}) {
		t.Fatal("Steer accepted invalid attachment kind")
	}
	if !run.StopTask("task-1") {
		t.Fatal("StopTask(task-1) returned false")
	}
	if id := <-stopCalls; id != "task-1" {
		t.Fatalf("stop task id = %q", id)
	}
	if run.StopTask("") {
		t.Fatal("StopTask(empty) returned true")
	}
	run.Cancel()
	run.Cancel()
	if got := cancelCalls.Load(); got != 1 {
		t.Fatalf("cancel calls = %d, want 1", got)
	}
	completion := <-run.Done()
	if completion.Outcome != harness.OutcomeCancelled || completion.Err != "" {
		t.Fatalf("completion = %+v", completion)
	}
	if second, ok := <-run.Done(); ok {
		t.Fatalf("Done delivered a second completion: %+v", second)
	}
	if run.Steer("after", nil) {
		t.Fatal("Steer returned true after Done")
	}
	if run.StopTask("task-1") {
		t.Fatal("StopTask returned true after Done")
	}
	run.Cancel()
	if cancelCalls.Load() != 1 {
		t.Fatalf("late Cancel invoked handle again")
	}
}

func TestClaudeSlashCommandResolutionAndGoalMetadata(t *testing.T) {
	cfgDir := t.TempDir()
	workspace := t.TempDir()
	var (
		mu       sync.Mutex
		captured []RunRequest
	)
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		return NewRunHandle(func() {}, closedDone()), nil
	})
	begin := func(prompt string) []harness.Event {
		var events []harness.Event
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: prompt,
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) { events = append(events, ev) })
		if err != nil {
			t.Fatalf("BeginTurn(%q): %v", prompt, err)
		}
		<-run.Done()
		return events
	}
	begin("/review focus on tests")
	mu.Lock()
	got := captured[len(captured)-1]
	mu.Unlock()
	if got.Prompt != claudeReviewPrompt+"\n\nfocus on tests" {
		t.Fatalf("review prompt = %q", got.Prompt)
	}
	begin("/compact")
	mu.Lock()
	got = captured[len(captured)-1]
	mu.Unlock()
	if got.Prompt != "/compact" {
		t.Fatalf("compact prompt = %q", got.Prompt)
	}
	begin("plain prompt")
	mu.Lock()
	got = captured[len(captured)-1]
	mu.Unlock()
	if got.Prompt != "plain prompt" {
		t.Fatalf("plain prompt = %q", got.Prompt)
	}

	// Initial command metadata exposes Claude builtins.
	catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if catalog.Goal.Command != "goal" || len(catalog.Goal.Controls) != 2 {
		t.Fatalf("goal support = %+v", catalog.Goal)
	}
	if catalog.Goal.Controls[0].Action != "status" || catalog.Goal.Controls[0].LabelKey != "goal.status" || catalog.Goal.Controls[0].Command != "/goal" ||
		catalog.Goal.Controls[1].Action != "clear" || catalog.Goal.Controls[1].LabelKey != "goal.clear" || catalog.Goal.Controls[1].Command != "/goal clear" {
		t.Fatalf("goal controls = %+v", catalog.Goal.Controls)
	}
	commands, err := adapter.DiscoverCommands(context.Background(), harness.CommandScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("DiscoverCommands: %v", err)
	}
	if !hasHarnessCommand(commands, "/", "compact", "compact") || !hasHarnessCommand(commands, "/", "review", "review") {
		t.Fatalf("initial commands = %+v", commands)
	}

	// A native review command advertised by Claude suppresses the fallback.
	nativeAdapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		if req.Prompt == "advertise" {
			onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{{Name: "review", Description: "Native review"}}})
		}
		return NewRunHandle(func() {}, closedDone()), nil
	})
	events := func() []harness.Event {
		var out []harness.Event
		run, err := nativeAdapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "advertise",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) { out = append(out, ev) })
		if err != nil {
			t.Fatalf("advertise BeginTurn: %v", err)
		}
		<-run.Done()
		return out
	}()
	if len(events) == 0 {
		t.Fatal("advertise emitted no events")
	}
	changed, ok := events[0].(harness.CommandsChanged)
	if !ok {
		t.Fatalf("advertise event = %#v", events[0])
	}
	if !hasHarnessCommand(changed.Commands, "/", "review", "") || !hasHarnessCommand(changed.Commands, "/", "compact", "compact") {
		t.Fatalf("augmented commands = %+v", changed.Commands)
	}
	run, err := nativeAdapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "/review please",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("native review BeginTurn: %v", err)
	}
	<-run.Done()
	mu.Lock()
	got = captured[len(captured)-1]
	mu.Unlock()
	if got.Prompt != "/review please" {
		t.Fatalf("native review prompt rewritten: %q", got.Prompt)
	}
}

func hasHarnessCommand(commands []harness.Command, trigger, name, builtin string) bool {
	for _, command := range commands {
		if command.Trigger == trigger && command.Name == name && command.Builtin == builtin {
			return true
		}
	}
	return false
}

func TestClaudeGoalStateRestoredOnResume(t *testing.T) {
	cfgDir := t.TempDir()
	workspace := t.TempDir()
	var (
		mu       sync.Mutex
		captured []RunRequest
	)
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		if req.Prompt == "start" {
			onEvent(Event{Kind: EventSession, SessionID: "goal-session"})
			onEvent(Event{Kind: EventGoal, SessionID: "goal-session", Goal: &Goal{Objective: "Ship it", Status: "active", Checks: 1}})
		}
		return NewRunHandle(func() {}, closedDone()), nil
	})
	first, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "start",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("first turn: %v", err)
	}
	<-first.Done()

	for _, mode := range []harness.SessionMode{harness.SessionResume, harness.SessionFork} {
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "continue",
			Session: harness.SessionIntent{
				Mode:            mode,
				Ref:             harness.SessionRef{Harness: "claude", ID: "goal-session"},
				RequireExisting: true,
			},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("%s turn: %v", mode, err)
		}
		<-run.Done()
		mu.Lock()
		req := captured[len(captured)-1]
		mu.Unlock()
		if mode == harness.SessionResume {
			if req.SessionGoal == nil || req.SessionGoal.Objective != "Ship it" || req.SessionGoal.Checks != 1 {
				t.Fatalf("resume SessionGoal = %+v", req.SessionGoal)
			}
		} else if req.SessionGoal != nil {
			t.Fatalf("fork SessionGoal = %+v, want nil", req.SessionGoal)
		}
	}
}

func TestClaudeCatalogPolicyTraits(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	workspace := t.TempDir()
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
		return NewRunHandle(func() {}, closedDone()), nil
	})
	catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	byID := map[harness.PermissionModeID]harness.PermissionModeOption{}
	for _, option := range catalog.PermissionModes {
		byID[option.ID] = option
	}
	defaults := 0
	for _, option := range catalog.PermissionModes {
		if option.Default {
			defaults++
			if option.ID != "auto" {
				t.Fatalf("default mode = %q, want auto", option.ID)
			}
		}
	}
	if defaults != 1 {
		t.Fatalf("default mode count = %d", defaults)
	}
	if opt := byID["bypassPermissions"]; !opt.Danger || !opt.AutoApprovesTools {
		t.Fatalf("bypass mode = %+v", opt)
	}
	if opt := byID["auto"]; !opt.AutoApprovesTools || opt.ReadOnly || opt.LabelKey == "" || opt.Label == "" {
		t.Fatalf("auto mode = %+v", opt)
	}
	if opt := byID["plan"]; !opt.ReadOnly || opt.AutoApprovesTools || opt.LabelKey != "perm.claude.plan" {
		t.Fatalf("plan mode = %+v", opt)
	}
	if len(catalog.ServiceTiers) != 2 || catalog.ServiceTiers[0].ID != "default" || catalog.ServiceTiers[1].ID != "fast" {
		t.Fatalf("service tiers = %+v", catalog.ServiceTiers)
	}
	if len(catalog.ContextWindows) != 2 || catalog.ContextWindows[0].ID != "200k" || catalog.ContextWindows[1].ID != "1m" {
		t.Fatalf("context windows = %+v", catalog.ContextWindows)
	}
	modelIDs := map[harness.ModelID]bool{}
	for _, model := range catalog.Models {
		modelIDs[model.ID] = true
	}
	for _, want := range []harness.ModelID{"default", "opus", "sonnet", "fable", "haiku"} {
		if !modelIDs[want] {
			t.Fatalf("missing model %q in %+v", want, catalog.Models)
		}
	}
}

func TestClaudeOutOfBandHookApproval(t *testing.T) {
	reg := NewHarnessRegistry(RegistryOptions{
		HookPort:        "0",
		DisableWSLProbe: true,
		ResolveCLI:      func(string) (string, error) { return "/synthetic/bin/claude", nil },
	})
	defer func() { _ = reg.Close(context.Background()) }()
	adapter, err := reg.Resolve("claude")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	hookURL := reg.HookURL("hook-thread")
	if hookURL == "" {
		t.Fatal("HookURL is empty with HookPort configured")
	}
	requests := make(chan harness.InteractionRequest, 2)
	unsubscribe := reg.SubscribeInteractions(func(req harness.InteractionRequest) { requests <- req })
	defer unsubscribe()

	type httpResult struct {
		status int
		body   string
		err    error
	}
	responseCh := make(chan httpResult, 1)
	go func() {
		payload := `{"hook_event_name":"PreToolUse","session_id":"hook-session","tool_name":"Bash","command":"rm -rf tmp"}`
		req, err := http.NewRequest(http.MethodPost, hookURL+"?wait=1", strings.NewReader(payload))
		if err != nil {
			responseCh <- httpResult{err: err}
			return
		}
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			responseCh <- httpResult{err: err}
			return
		}
		defer resp.Body.Close()
		body, readErr := io.ReadAll(resp.Body)
		responseCh <- httpResult{status: resp.StatusCode, body: string(body), err: readErr}
	}()

	var request harness.InteractionRequest
	select {
	case request = <-requests:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for out-of-band hook approval")
	}
	if request.Ref.Harness != "claude" || request.Ref.ID == "" || request.Kind != harness.InteractionApproval ||
		request.ThreadID != "hook-thread" || request.Approval == nil {
		t.Fatalf("hook interaction request = %+v", request)
	}
	if request.Approval.Headline != "Run rm -rf tmp" || request.Approval.Risk == "" ||
		!reflect.DeepEqual(request.Approval.Options, []harness.ApprovalDecision{harness.ApprovalAllowOnce, harness.ApprovalDeny}) {
		t.Fatalf("hook approval payload = %+v", request.Approval)
	}
	status, err := adapter.ResolveInteraction(context.Background(), request.Ref, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
	})
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("resolve hook approval = %q, %v", status, err)
	}
	select {
	case result := <-responseCh:
		if result.err != nil {
			t.Fatalf("hook HTTP error: %v", result.err)
		}
		if result.status != http.StatusOK || !strings.Contains(result.body, `"decision":"approve"`) {
			t.Fatalf("hook HTTP response = %d %q", result.status, result.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hook HTTP response")
	}
	status, err = adapter.ResolveInteraction(context.Background(), request.Ref, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalDeny},
	})
	if err != nil || status != harness.ResolutionAlreadyResolved {
		t.Fatalf("idempotent hook resolve = %q, %v", status, err)
	}
}

func TestClaudeAdapterWrapsRealStreamControlProtocol(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("COVE_TEST_CLAUDE_STREAM", "1")
	workspace := t.TempDir()
	imgPath := filepath.Join(workspace, "shot.png")
	pngBytes, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	rt := &adapterRuntime{resolveCLI: func(string) (string, error) { return exe, nil }}
	adapter := newClaudeHarnessAdapter(claudeAdapterOptions{
		runtime: rt,
		start: func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startClaudeStreamWithArgs(ctx, binPath, []string{"-test.run=^TestHelperClaudeStream$"}, req, onEvent)
		},
	})
	eventCh := make(chan harness.Event, 64)
	rec := &serializedEventRecorder{}
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		ThreadID:     "stream-thread",
		WorkspaceDir: workspace,
		Prompt:       "Inspect screenshot",
		Session:      harness.SessionIntent{Mode: harness.SessionNew},
		Attachments:  []harness.Attachment{{Kind: harness.AttachmentImage, Path: imgPath, Name: "shot.png", MIMEType: "image/png"}},
	}, func(ev harness.Event) {
		rec.emit(ev)
		eventCh <- ev
	})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}

	var (
		gotText        strings.Builder
		gotSuggestions []string
		gotUsage       *harness.Usage
		approvalRef    harness.InteractionRef
		questionRef    harness.InteractionRef
	)
	handleEvent := func(ev harness.Event) {
		switch e := ev.(type) {
		case harness.TextDelta:
			gotText.WriteString(e.Text)
		case harness.SuggestionsUpdated:
			gotSuggestions = append(gotSuggestions, e.Suggestions...)
		case harness.UsageUpdated:
			usage := e.Usage
			gotUsage = &usage
		case harness.InteractionRequested:
			ctx := context.Background()
			switch e.Request.Kind {
			case harness.InteractionApproval:
				approvalRef = e.Request.Ref
				status, err := adapter.ResolveInteraction(ctx, e.Request.Ref, harness.InteractionResponse{
					Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
				})
				if err != nil || status != harness.ResolutionAccepted {
					t.Errorf("resolve stream approval = %q, %v", status, err)
				}
			case harness.InteractionQuestion:
				questionRef = e.Request.Ref
				status, err := adapter.ResolveInteraction(ctx, e.Request.Ref, harness.InteractionResponse{
					Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{0}}}},
				})
				if err != nil || status != harness.ResolutionAccepted {
					t.Errorf("resolve stream question = %q, %v", status, err)
				}
			}
		}
	}
	timeout := time.After(10 * time.Second)
	var completion harness.Completion
	doneCh := run.Done()
	for doneCh != nil {
		select {
		case ev := <-eventCh:
			handleEvent(ev)
		case c := <-doneCh:
			completion = c
			doneCh = nil
		case <-timeout:
			run.Cancel()
			t.Fatal("timed out waiting for streamed Claude adapter turn")
		}
	}
drain:
	for {
		select {
		case ev := <-eventCh:
			handleEvent(ev)
		default:
			break drain
		}
	}
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v, want completed", completion)
	}
	if got := gotText.String(); !strings.Contains(got, "img=true approved=true ans=Fast (Recommended)") {
		t.Fatalf("assistant text = %q", got)
	}
	if len(gotSuggestions) != 1 || gotSuggestions[0] != "Run unit tests next" {
		t.Fatalf("suggestions = %+v", gotSuggestions)
	}
	if gotUsage == nil || gotUsage.ContextWindow != 200000 || gotUsage.ContextUsed != 5200 {
		t.Fatalf("usage = %+v", gotUsage)
	}
	if approvalRef.ID == "" || questionRef.ID == "" {
		t.Fatalf("interaction refs approval=%+v question=%+v", approvalRef, questionRef)
	}
	if status, err := adapter.ResolveInteraction(context.Background(), approvalRef, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
	}); err != nil || status != harness.ResolutionAlreadyResolved {
		t.Fatalf("idempotent stream approval = %q, %v", status, err)
	}
	if status, err := adapter.ResolveInteraction(context.Background(), questionRef, harness.InteractionResponse{
		Question: &harness.QuestionResponse{Cancel: true},
	}); err != nil || status != harness.ResolutionAlreadyResolved {
		t.Fatalf("idempotent stream question = %q, %v", status, err)
	}
}

func TestClaudeNativeSessionListAndExport(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	workspaceA := t.TempDir()
	workspaceB := t.TempDir()
	seedSyntheticClaudeSession(t, cfgDir, workspaceA, "session-a", "Session A")
	seedSyntheticClaudeSession(t, cfgDir, workspaceB, "session-b", "Session B")
	adapter := newLegacyClaudeAdapter(t, cfgDir, func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
		return NewRunHandle(func() {}, closedDone()), nil
	})
	ctx := context.Background()
	list, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: workspaceA})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListNativeSessions(A) = %+v, %v", list, err)
	}
	summary := list[0]
	if summary.Ref != (harness.SessionRef{Harness: "claude", ID: "session-a"}) ||
		summary.Title != "Session A" || summary.WorkspaceDir != workspaceA || summary.UpdatedAt.IsZero() {
		t.Fatalf("summary = %+v", summary)
	}
	future, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: workspaceA, Since: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil || len(future) != 0 {
		t.Fatalf("future list = %+v, %v", future, err)
	}
	missingWorkspace, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: filepath.Join(workspaceA, "missing")})
	if err != nil || len(missingWorkspace) != 0 {
		t.Fatalf("missing workspace list = %+v, %v", missingWorkspace, err)
	}

	transcript, err := adapter.ExportSession(ctx, summary.Ref)
	if err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	if transcript.Ref != summary.Ref || transcript.Title != "Session A" || len(transcript.Turns) != 2 {
		t.Fatalf("transcript = %+v", transcript)
	}
	if !transcript.Turns[0].IsUser || transcript.Turns[0].Text != "Hello synthetic" {
		t.Fatalf("user turn = %+v", transcript.Turns[0])
	}
	assistant := transcript.Turns[1]
	if assistant.IsUser || assistant.Text != "Done synthetic" || len(assistant.Reasoning) != 1 || assistant.Reasoning[0] != "Synthetic reasoning" {
		t.Fatalf("assistant turn = %+v", assistant)
	}
	if len(assistant.Tools) != 1 || assistant.Tools[0].Action != harness.ToolActionCommand ||
		assistant.Tools[0].Target != "echo synthetic" || assistant.Tools[0].Detail != "synthetic output" {
		t.Fatalf("assistant tools = %+v", assistant.Tools)
	}
	if assistant.Usage == nil || assistant.Usage.InputTokens != 10 || assistant.Usage.OutputTokens != 5 {
		t.Fatalf("assistant usage = %+v", assistant.Usage)
	}
	if _, err := adapter.ExportSession(ctx, harness.SessionRef{Harness: "claude", ID: "missing"}); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("missing export error = %v", err)
	}
	for _, bad := range []harness.SessionRef{{Harness: "claude"}, {Harness: "codex", ID: "session-a"}} {
		if _, err := adapter.ExportSession(ctx, bad); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("malformed export %+v error = %v", bad, err)
		}
	}
}
