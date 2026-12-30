package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/harness/compat"
	"cove/internal/harness/harnesstest"
)

func newNeutralSessionEngine(t *testing.T) (*Engine, *harnesstest.Fake) {
	t.Helper()
	fake := harnesstest.NewFake()
	fake.HarnessID = "claude"
	fake.AliasList = []string{"claude-code"}
	fake.DisplayInfo = harness.Display{Name: "Claude", Label: "Claude Code"}
	fake.CatalogData = harness.Catalog{
		PermissionModes: []harness.PermissionModeOption{
			{ID: "plan", Label: "Plan", ReadOnly: true},
			{ID: "auto", Label: "Auto", Default: true, AutoApprovesTools: true},
			{ID: "bypass", Label: "Bypass", Danger: true},
		},
		Models: []harness.ModelOption{{ID: "claude-sonnet", Label: "Claude Sonnet", DefaultEffort: "high"}},
	}
	fake.LegacyPermissionModes = map[string]harness.PermissionModeID{
		"legacy-plan": "plan",
		"plan_only":   "plan",
	}
	registry := harnesstest.NewRegistry(fake)
	eng, err := NewEngine(Options{
		Harnesses:             registry,
		DisableStartupRefresh: true,
		PrefsPath:             filepath.Join(t.TempDir(), "preferences.json"),
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() {
		_ = eng.Close()
		_ = registry.Close(context.Background())
	})
	return eng, fake
}

func TestImportLocalSessionNeutralRegistryTranscript(t *testing.T) {
	eng, _ := newNeutralSessionEngine(t)
	ref := harness.SessionRef{Harness: "claude-code", ID: "sess-neutral-1"}
	transcript := harness.SessionTranscript{
		Ref:   ref,
		Title: "Neutral imported title",
		Turns: []harness.SessionTurn{
			{IsUser: true, Text: "Neutral imported prompt"},
			{
				IsUser:    false,
				Text:      "Neutral imported reply",
				Reasoning: []string{"checking files"},
				Tools: []harness.SessionToolCall{{
					ID: "tool-1", Kind: "read", Action: harness.ToolActionRead,
					Target: "README.md", Label: "Read README", Detail: "contents",
				}},
				Usage: &harness.Usage{InputTokens: 12, OutputTokens: 4, TotalTokens: 16, ContextUsed: 7, ContextWindow: 100},
			},
		},
	}
	imported, err := eng.ImportLocalSession(t.Context(), LocalSessionImportInput{
		Ref:        ref,
		Transcript: transcript,
		ID:         "th-neutral-import",
	})
	if err != nil {
		t.Fatalf("ImportLocalSession: %v", err)
	}
	if imported.ID != "th-neutral-import" || imported.Provider != "claude" || imported.SessionID != "sess-neutral-1" {
		t.Fatalf("imported identity = %+v", imported)
	}
	if imported.Workspace != "quick" || imported.Title != "Neutral imported title" {
		t.Fatalf("imported metadata = %+v", imported)
	}
	// Empty PermissionMode picks the adapter catalog default.
	if imported.PermissionMode != "auto" {
		t.Fatalf("default permission = %q, want catalog default auto", imported.PermissionMode)
	}
	if len(imported.Messages) != 2 || imported.Messages[1].Text != "Neutral imported reply" {
		t.Fatalf("imported messages = %+v", imported.Messages)
	}
	if len(imported.Messages[1].ReasoningSteps) != 1 || imported.Messages[1].ReasoningSteps[0] != "checking files" {
		t.Fatalf("imported reasoning = %+v", imported.Messages[1].ReasoningSteps)
	}
	if len(imported.Messages[1].Tools) != 1 || imported.Messages[1].Tools[0].Action != harness.ToolActionRead ||
		imported.Messages[1].Tools[0].Target != "README.md" {
		t.Fatalf("imported tools = %+v", imported.Messages[1].Tools)
	}
	if imported.Messages[1].Usage == nil || imported.Messages[1].Usage.TotalTokens != 16 ||
		imported.Messages[1].Usage.ContextUsed != 7 {
		t.Fatalf("imported usage = %+v", imported.Messages[1].Usage)
	}

	// Duplicate detection uses canonical Harness ID + session ID across aliases.
	if _, err := eng.ImportLocalSession(t.Context(), LocalSessionImportInput{
		Ref:        harness.SessionRef{Harness: "claude", ID: "sess-neutral-1"},
		Transcript: transcript,
		ID:         "th-neutral-dup",
	}); !errors.Is(err, ErrSessionAlreadyImported) {
		t.Fatalf("duplicate import error = %v, want ErrSessionAlreadyImported", err)
	}

	// Title falls back to the first user prompt and explicit permission
	// aliases normalize through the adapter catalog.
	second, err := eng.ImportLocalSession(t.Context(), LocalSessionImportInput{
		Ref: harness.SessionRef{Harness: "claude", ID: "sess-neutral-2"},
		Transcript: harness.SessionTranscript{
			Ref: harness.SessionRef{Harness: "claude", ID: "sess-neutral-2"},
			Turns: []harness.SessionTurn{
				{IsUser: true, Text: "Title from first neutral prompt"},
			},
		},
		ID:             "th-neutral-import-2",
		PermissionMode: "legacy-plan",
	})
	if err != nil {
		t.Fatalf("ImportLocalSession(2): %v", err)
	}
	if second.Title != "Title from first neutral prompt" || second.PermissionMode != "plan" {
		t.Fatalf("second imported thread = %+v", second)
	}
}

func TestSyncTUISessionNeutralRegistryTranscript(t *testing.T) {
	eng, _ := newNeutralSessionEngine(t)
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{
		WorkspaceMode: "quick", Provider: "claude",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	// Give the thread a placeholder branch title so title upgrade applies.
	eng.mu.Lock()
	cur := eng.findThreadLocked(th.ID)
	cur.Title = "feat/neutral-sync"
	cur.Branch = "feat/neutral-sync"
	eng.mu.Unlock()

	ref := harness.SessionRef{Harness: "claude", ID: "sess-tui-neutral"}
	transcript := harness.SessionTranscript{
		Ref: ref,
		Turns: []harness.SessionTurn{
			{IsUser: true, Text: "Neutral TUI prompt"},
			{
				IsUser:    false,
				Text:      "Neutral TUI reply",
				Reasoning: []string{"thinking in TUI"},
				Tools: []harness.SessionToolCall{{
					ID: "tui-tool-1", Kind: "command", Action: harness.ToolActionCommand,
					Target: "go test ./...", Label: "Run tests", Detail: "PASS",
				}},
			},
		},
	}
	result, err := eng.SyncTUISession(t.Context(), th.ID, TUISyncInput{
		Ref:             ref,
		Transcript:      transcript,
		TUIStartedAt:    "2026-01-02T03:04:05Z",
		CacheGeneration: "gen-neutral",
	})
	if err != nil {
		t.Fatalf("SyncTUISession: %v", err)
	}
	if !result.SessionBound || !result.TranscriptChanged || !result.TitleChanged {
		t.Fatalf("sync result = %+v", result)
	}
	got := result.Thread
	if got.SessionID != "sess-tui-neutral" || got.Title != "Neutral TUI prompt" {
		t.Fatalf("bound/upgraded thread = %+v", got)
	}
	if got.TUIStartedAt != "2026-01-02T03:04:05Z" || got.CacheGeneration != "gen-neutral" {
		t.Fatalf("recovery metadata = %+v", got)
	}
	if len(got.Messages) != 2 || got.Messages[1].Text != "Neutral TUI reply" {
		t.Fatalf("synced messages = %+v", got.Messages)
	}
	if len(got.Messages[1].ReasoningSteps) != 1 || got.Messages[1].ReasoningSteps[0] != "thinking in TUI" {
		t.Fatalf("synced reasoning = %+v", got.Messages[1].ReasoningSteps)
	}
	if len(got.Messages[1].Tools) != 1 || got.Messages[1].Tools[0].Label != "Run tests" ||
		got.Messages[1].Tools[0].Output != "PASS" {
		t.Fatalf("synced tools = %+v", got.Messages[1].Tools)
	}
}

type wireCaptureJournal struct {
	submitted chan JournalRunRequest
}

func (j *wireCaptureJournal) Submit(_ context.Context, _ string, req JournalRunRequest) error {
	select {
	case j.submitted <- req:
	default:
	}
	return nil
}

func (j *wireCaptureJournal) ReadRun(ctx context.Context, _ string, _ *config.SavedAgentRun, _ func(JournalEvent)) error {
	<-ctx.Done()
	return ctx.Err()
}

func (j *wireCaptureJournal) Action(context.Context, string, JournalAction) error { return nil }
func (j *wireCaptureJournal) Acknowledge(string)                                  {}

func TestJournalRunRequestWireShapeCompatibility(t *testing.T) {
	fake := harnesstest.NewFake()
	fake.HarnessID = "claude"
	fake.AliasList = []string{"claude-code"}
	fake.DisplayInfo = harness.Display{Name: "Claude", Label: "Claude Code"}
	fake.CatalogData = harness.Catalog{
		PermissionModes: []harness.PermissionModeOption{{ID: "auto", Label: "Auto", Default: true}},
		Models: []harness.ModelOption{{
			ID: "claude-sonnet", Label: "Claude Sonnet", DefaultEffort: "high",
			Efforts: []harness.EffortOption{{ID: "high", Label: "High"}},
		}},
		ServiceTiers: []harness.ServiceTierOption{{ID: "fast", Label: "Fast"}},
	}
	registry := harnesstest.NewRegistry(fake)
	journal := &wireCaptureJournal{submitted: make(chan JournalRunRequest, 1)}
	eng, err := NewEngine(Options{
		Harnesses:              registry,
		Journal:                journal,
		DisableStartupRefresh:  true,
		SessionCacheGeneration: "gen-wire",
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	modelID, tier := "claude-sonnet", "fast"
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{
		WorkspaceMode: "quick", Provider: "claude", ModelID: &modelID, Effort: "high", ServiceTier: &tier,
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "wire prompt"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	var req JournalRunRequest
	select {
	case req = <-journal.submitted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for journal submission")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal JournalRunRequest: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("decode JournalRunRequest JSON: %v", err)
	}
	for key, want := range map[string]any{
		"Provider":                 "claude",
		"Prompt":                   "wire prompt",
		"MonitorTasks":             true,
		"ThreadID":                 th.ID,
		"Model":                    "claude-sonnet",
		"Effort":                   "high",
		"ServiceTier":              "fast",
		"Mode":                     "auto",
		"session_cache_generation": "gen-wire",
	} {
		if got := fields[key]; got != want {
			t.Fatalf("JournalRunRequest JSON[%q] = %#v, want %#v (raw=%s)", key, got, want, raw)
		}
	}
	if _, unexported := fields["Environment"]; unexported {
		t.Fatalf("Environment must stay json:\"-\": %s", raw)
	}
	saved := newJournalRun(req, time.Now().UTC())
	if string(saved.Request) != string(raw) {
		t.Fatalf("SavedAgentRun.Request = %s, want %s", saved.Request, raw)
	}
	// Historical persisted JSON keys decode cleanly.
	var decoded JournalRunRequest
	legacy := []byte(`{"GoalResearch":false,"MonitorTasks":true,"Provider":"codex","WorktreePath":"/tmp/wt","Prompt":"legacy","SessionID":"s1","Model":"gpt-5","Effort":"high","Mode":"read-only","ThreadID":"th-old","RequireResume":true}`)
	if err := json.Unmarshal(legacy, &decoded); err != nil {
		t.Fatalf("decode legacy JournalRunRequest: %v", err)
	}
	if decoded.Provider != "codex" || decoded.WorktreePath != "/tmp/wt" || decoded.Prompt != "legacy" ||
		decoded.SessionID != "s1" || decoded.Mode != "read-only" || !decoded.RequireResume {
		t.Fatalf("decoded legacy request = %+v", decoded)
	}

	// Journal frame/action JSON field names remain compatible with detached
	// desktop clients.
	frameJSON, err := json.Marshal(JournalEvent{
		Agent:              &compatEventForWire,
		ApprovalID:         "a1",
		Decision:           1,
		QuestionID:         "q1",
		Answers:            []harness.QuestionAnswer{{Selected: []int{0}}},
		QuestionReply:      true,
		StructuredQuestion: true,
		Steered:            &JournalSteer{ID: "st", Text: "go"},
	})
	if err != nil {
		t.Fatalf("marshal JournalEvent: %v", err)
	}
	var frameFields map[string]json.RawMessage
	if err := json.Unmarshal(frameJSON, &frameFields); err != nil {
		t.Fatalf("decode JournalEvent JSON: %v", err)
	}
	for _, key := range []string{"agent", "approval_id", "decision", "question_id", "answers", "question_reply", "structured_question", "steered"} {
		if _, ok := frameFields[key]; !ok {
			t.Fatalf("JournalEvent JSON missing %q: %s", key, frameJSON)
		}
	}
	var agentFields map[string]any
	if err := json.Unmarshal(frameFields["agent"], &agentFields); err != nil {
		t.Fatalf("decode nested agent event JSON: %v", err)
	}
	if agentFields["Kind"] != float64(compat.EventText) || agentFields["Text"] != "wire" {
		t.Fatalf("nested agent event wire shape changed: %s", frameFields["agent"])
	}
	actionJSON, err := json.Marshal(JournalAction{
		StopTask: "t1", ApprovalID: "a1", Decision: 2, QuestionID: "q1",
		Answers: []harness.QuestionAnswer{{Selected: []int{1}}}, Answer: "yes",
		Cancel: true, Prompt: "go", Images: []string{"x.png"}, Steer: &JournalSteer{ID: "s", Text: "go"},
	})
	if err != nil {
		t.Fatalf("marshal JournalAction: %v", err)
	}
	var actionFields map[string]json.RawMessage
	if err := json.Unmarshal(actionJSON, &actionFields); err != nil {
		t.Fatalf("decode JournalAction JSON: %v", err)
	}
	for _, key := range []string{"stop_task", "approval_id", "decision", "question_id", "answers", "answer", "cancel", "prompt", "images", "steer"} {
		if _, ok := actionFields[key]; !ok {
			t.Fatalf("JournalAction JSON missing %q: %s", key, actionJSON)
		}
	}
}

var compatEventForWire = compat.Event{Kind: compat.EventText, Text: "wire"}
