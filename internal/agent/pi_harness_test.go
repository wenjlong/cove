package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

func seedSyntheticPiSession(t *testing.T, piDir, workspace, sessionID, title, userText string) string {
	t.Helper()
	dir := filepath.Join(piDir, "sessions", "synthetic")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir pi sessions: %v", err)
	}
	lines := []string{
		`{"type":"session","id":` + mustJSON(t, sessionID) + `,"cwd":` + mustJSON(t, workspace) + `}`,
		`{"type":"message","id":"m1","parentId":"","message":{"role":"user","content":[{"type":"text","text":` + mustJSON(t, userText) + `}]}}`,
		`{"type":"message","id":"m2","parentId":"m1","message":{"role":"assistant","content":[` +
			`{"type":"thinking","thinking":"Synthetic reasoning"},` +
			`{"type":"toolCall","id":"tool-1","name":"read","arguments":{"path":"sample.txt"}},` +
			`{"type":"text","text":"Done synthetic"}],"usage":{"input":10,"output":5,"totalTokens":15}}}`,
		`{"type":"message","id":"m3","parentId":"m2","message":{"role":"toolResult","toolCallId":"tool-1","content":[{"type":"text","text":"sample output"}],"isError":false}}`,
		`{"type":"session_info","id":"m4","parentId":"m3","name":` + mustJSON(t, title) + `}`,
	}
	path := filepath.Join(dir, "2026-01-01T00-00-00_"+sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write synthetic pi session: %v", err)
	}
	return path
}

func syntheticPiModels(context.Context, string) ([]ModelChoice, error) {
	return []ModelChoice{
		{ID: "", Label: "Default (CLI)", IconKind: "pi"},
		{ID: "example/model", Label: "Example Model", IconKind: "pi", DefaultEffort: "medium", Efforts: standardEfforts(true)},
	}, nil
}

func syntheticPiDiscover(context.Context, string, RunRequest) ([]SlashCommand, error) {
	return []SlashCommand{{Name: "synthetic-command", Description: "Synthetic command", InputHint: "<arg>"}}, nil
}

func newPiHarnessFixture(t *testing.T) (harnesstest.Fixture, *scriptedHarnessDriver, *piAdapter, *HarnessRegistry) {
	t.Helper()
	piDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	workspace := t.TempDir()
	seedSyntheticPiSession(t, piDir, workspace, "native-1", "Synthetic native session", "Hello synthetic")

	driver := newScriptedHarnessDriver()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/pi", nil },
	}
	adapter := newPiHarnessAdapter(piAdapterOptions{
		runtime:     rt,
		synthetic:   driver,
		discover:    syntheticPiDiscover,
		fetchModels: syntheticPiModels,
	})
	registry := NewHarnessRegistry(RegistryOptions{
		Adapters:        []harness.Adapter{adapter},
		DisableWSLProbe: true,
	})
	t.Cleanup(func() { _ = registry.Close(context.Background()) })

	fixture := harnesstest.Fixture{
		Adapter:      adapter,
		Registry:     registry,
		Driver:       driver,
		WorkspaceDir: workspace,
		Prompt:       "Synthetic conformance prompt",
		ThreadID:     "conformance-thread",
		TaskID:       "conformance-task",
		LegacyOptions: []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "pi-default"},
			{Field: harnesstest.OptionModel, LegacyID: "Example/Model", CanonicalID: "example/model"},
			{Field: harnesstest.OptionEffort, LegacyID: "extra-high", CanonicalID: "xhigh"},
		},
	}
	return fixture, driver, adapter, registry
}

func TestPiHarnessAdapterConformance(t *testing.T) {
	fixture, driver, _, _ := newPiHarnessFixture(t)
	harnesstest.RunConformance(t, fixture)
	if driver.publishError != nil {
		t.Fatalf("synthetic publish error: %v", driver.publishError)
	}
}

func newLegacyPiHarnessAdapter(t *testing.T, opts piAdapterOptions) *piAdapter {
	t.Helper()
	if opts.runtime == nil {
		opts.runtime = &adapterRuntime{
			resolveCLI: func(string) (string, error) { return "/synthetic/bin/pi", nil },
		}
	}
	if opts.discover == nil {
		opts.discover = func(context.Context, string, RunRequest) ([]SlashCommand, error) {
			return nil, nil
		}
	}
	if opts.fetchModels == nil {
		opts.fetchModels = syntheticPiModels
	}
	return newPiHarnessAdapter(opts)
}

func TestPiHarnessStrictResumeAndSessionIntent(t *testing.T) {
	piDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	workspace := t.TempDir()
	seedSyntheticPiSession(t, piDir, workspace, "known-session", "Known session", "Hello")

	var (
		mu       sync.Mutex
		captured []RunRequest
	)
	adapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
		start: func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
			mu.Lock()
			captured = append(captured, req)
			mu.Unlock()
			return NewRunHandle(func() {}, closedDone()), nil
		},
	})
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "resume",
		Session: harness.SessionIntent{
			Mode:            harness.SessionResume,
			Ref:             harness.SessionRef{Harness: "pi", ID: "known-session"},
			RequireExisting: true,
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("strict resume: %v", err)
	}
	if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("strict resume completion = %+v", completion)
	}
	mu.Lock()
	req := captured[len(captured)-1]
	mu.Unlock()
	if req.SessionID != "known-session" || !req.RequireResume || req.ForkSession {
		t.Fatalf("strict resume legacy request = %+v", req)
	}

	before := len(captured)
	emitted := 0
	run, err = adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "missing",
		Session: harness.SessionIntent{
			Mode:            harness.SessionResume,
			Ref:             harness.SessionRef{Harness: "pi", ID: "missing-session"},
			RequireExisting: true,
		},
	}, func(harness.Event) { emitted++ })
	if run != nil || !errors.Is(err, harness.ErrSessionNotFound) || emitted != 0 {
		t.Fatalf("strict missing = %v, %v, emitted=%d; want ErrSessionNotFound", run, err, emitted)
	}
	if len(captured) != before {
		t.Fatal("strict resume failure started a backend turn")
	}

	run, err = adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "resume unchecked",
		Session: harness.SessionIntent{
			Mode: harness.SessionResume,
			Ref:  harness.SessionRef{Harness: "pi", ID: "missing-session"},
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("non-strict resume: %v", err)
	}
	<-run.Done()
	mu.Lock()
	req = captured[len(captured)-1]
	mu.Unlock()
	if req.SessionID != "missing-session" || req.RequireResume {
		t.Fatalf("non-strict legacy request = %+v", req)
	}

	if _, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "fork",
		Session: harness.SessionIntent{
			Mode: harness.SessionFork,
			Ref:  harness.SessionRef{Harness: "pi", ID: "known-session"},
		},
	}, func(harness.Event) {}); !errors.Is(err, harness.ErrUnsupported) {
		t.Fatalf("fork error = %v, want ErrUnsupported", err)
	}

	for _, intent := range []harness.SessionIntent{
		{Mode: "bogus"},
		{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "zcode", ID: "known-session"}},
		{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "pi"}},
	} {
		if _, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "bad", Session: intent,
		}, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("bad session %+v error = %v, want ErrInvalidSession", intent, err)
		}
	}

	learned := newLegacyPiHarnessAdapter(t, piAdapterOptions{
		start: func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{Kind: EventSession, SessionID: "learned-session"})
			return NewRunHandle(func() {}, closedDone()), nil
		},
	})
	first, err := learned.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "start",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	<-first.Done()
	second, err := learned.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "resume learned",
		Session: harness.SessionIntent{
			Mode:            harness.SessionResume,
			Ref:             harness.SessionRef{Harness: "pi", ID: "learned-session"},
			RequireExisting: true,
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("resume learned: %v", err)
	}
	<-second.Done()
}

func TestPiHarnessCatalogCommandsAndGoal(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	workspace := t.TempDir()
	adapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
		discover: func(context.Context, string, RunRequest) ([]SlashCommand, error) {
			return []SlashCommand{{Name: "/goal", Description: "Goal"}, {Name: "custom", Description: "Custom"}}, nil
		},
	})
	ctx := context.Background()
	catalog, err := adapter.Catalog(ctx, harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(catalog.PermissionModes) != 1 || catalog.PermissionModes[0].ID != "pi-default" ||
		!catalog.PermissionModes[0].Default || catalog.PermissionModes[0].LabelKey != "perm.pi.default" ||
		catalog.PermissionModes[0].AutoApprovesTools || catalog.PermissionModes[0].ReadOnly {
		t.Fatalf("permission modes = %+v", catalog.PermissionModes)
	}
	if len(catalog.Models) != 2 || catalog.Models[0].ID != "default" || catalog.Models[1].ID != "example/model" {
		t.Fatalf("models = %+v", catalog.Models)
	}
	if catalog.Models[1].DefaultEffort != "medium" || len(catalog.Models[1].Efforts) != 4 {
		t.Fatalf("model efforts = %+v", catalog.Models[1])
	}
	if len(catalog.ServiceTiers) != 0 || len(catalog.ContextWindows) != 0 {
		t.Fatalf("unexpected service tiers/context windows: %+v / %+v", catalog.ServiceTiers, catalog.ContextWindows)
	}
	if catalog.Goal.Command != "goal" || len(catalog.Goal.Controls) != 4 {
		t.Fatalf("goal support = %+v", catalog.Goal)
	}
	wantControls := []harness.GoalControl{
		{Action: "status", LabelKey: "goal.status", Command: "/goal"},
		{Action: "pause", LabelKey: "goal.pause", Command: "/goal pause"},
		{Action: "resume", LabelKey: "goal.resume", Command: "/goal resume"},
		{Action: "clear", LabelKey: "goal.clear", Command: "/goal clear"},
	}
	if !reflect.DeepEqual(catalog.Goal.Controls, wantControls) {
		t.Fatalf("goal controls = %+v", catalog.Goal.Controls)
	}

	commands, err := adapter.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("DiscoverCommands: %v", err)
	}
	if !hasHarnessCommand(commands, "/", "goal", "goal") || !hasHarnessCommand(commands, "/", "custom", "") ||
		!hasHarnessCommand(commands, "/", "compact", "compact") || !hasHarnessCommand(commands, "/", "review", "review") {
		t.Fatalf("commands = %+v", commands)
	}

	for _, req := range []harness.TurnRequest{
		{PermissionMode: "synthetic-invalid-mode"},
		{Model: "synthetic-invalid-model"},
		{Effort: "synthetic-invalid-effort"},
		{ServiceTier: "synthetic-invalid-tier"},
	} {
		req.WorkspaceDir = workspace
		req.Prompt = "validate"
		req.Session = harness.SessionIntent{Mode: harness.SessionNew}
		if _, err := adapter.BeginTurn(ctx, req, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidOption) {
			t.Fatalf("invalid request %+v error = %v, want ErrInvalidOption", req, err)
		}
	}
	if _, err := adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "context", ContextWindow: "200k",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {}); !errors.Is(err, harness.ErrUnsupported) {
		t.Fatalf("context window error = %v, want ErrUnsupported", err)
	}
}

func TestPiHarnessSlashResolutionAndCompact(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	workspace := t.TempDir()
	var (
		mu       sync.Mutex
		captured []RunRequest
	)
	newAdapter := func(discovered []SlashCommand) *piAdapter {
		return newLegacyPiHarnessAdapter(t, piAdapterOptions{
			discover: func(context.Context, string, RunRequest) ([]SlashCommand, error) {
				return discovered, nil
			},
			start: func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
				mu.Lock()
				captured = append(captured, req)
				mu.Unlock()
				if req.Prompt == "/goal" {
					onEvent(Event{Kind: EventGoalFallback, Text: req.Prompt})
				}
				return NewRunHandle(func() {}, closedDone()), nil
			},
		})
	}
	runPrompt := func(adapter *piAdapter, prompt string) []harness.Event {
		var events []harness.Event
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: prompt,
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) { events = append(events, ev) })
		if err != nil {
			t.Fatalf("BeginTurn(%q): %v", prompt, err)
		}
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("%q completion = %+v", prompt, completion)
		}
		return events
	}
	lastPrompt := func() string {
		mu.Lock()
		defer mu.Unlock()
		return captured[len(captured)-1].Prompt
	}

	fallback := newAdapter([]SlashCommand{{Name: "custom", Description: "Custom"}})
	runPrompt(fallback, "/review focus on tests")
	if got := lastPrompt(); got != claudeReviewPrompt+"\n\nfocus on tests" {
		t.Fatalf("review prompt = %q", got)
	}
	runPrompt(fallback, "/compact notes")
	if got := lastPrompt(); got != "/compact notes" {
		t.Fatalf("compact prompt rewritten: %q", got)
	}
	events := runPrompt(fallback, "/goal")
	if len(events) != 1 || events[0] != (harness.GoalUnsupported{Command: "/goal"}) {
		t.Fatalf("goal fallback events = %#v", events)
	}

	native := newAdapter([]SlashCommand{{Name: "review", Description: "Native review"}})
	runPrompt(native, "/review please")
	if got := lastPrompt(); got != "/review please" {
		t.Fatalf("native review prompt = %q", got)
	}
}

func TestPiHarnessRequestMaterializationAndHandoff(t *testing.T) {
	piDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	workspace := t.TempDir()
	seedSyntheticPiSession(t, piDir, workspace, "known-session", "Known", "Hello")
	imagePath := filepath.Join(workspace, "shot.png")
	if err := os.WriteFile(imagePath, []byte("synthetic-png"), 0o600); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(workspace, "notes.txt")
	if err := os.WriteFile(filePath, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	var (
		mu       sync.Mutex
		captured RunRequest
		done     = make(chan struct{})
	)
	adapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
		start: func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
			mu.Lock()
			captured = req
			mu.Unlock()
			return NewRunHandle(func() {}, done), nil
		},
	})
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		ThreadID:     "pi-thread",
		WorkspaceDir: workspace,
		Prompt:       "Inspect inputs",
		Attachments: []harness.Attachment{
			{Kind: harness.AttachmentImage, Path: imagePath, Name: "shot.png", MIMEType: "image/png"},
			{Kind: harness.AttachmentFile, Path: filePath, Name: "notes.txt", MIMEType: "text/plain"},
		},
		Session: harness.SessionIntent{
			Mode:            harness.SessionResume,
			Ref:             harness.SessionRef{Harness: "pi", ID: "known-session"},
			RequireExisting: true,
		},
		Model:          "example/model",
		Effort:         "xhigh",
		PermissionMode: "pi-default",
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	mu.Lock()
	legacy := captured
	mu.Unlock()
	if legacy.Provider != ProviderPi || legacy.WorktreePath != workspace || legacy.ThreadID != "pi-thread" || !legacy.MonitorTasks {
		t.Fatalf("legacy identity = %+v", legacy)
	}
	if legacy.SessionID != "known-session" || !legacy.RequireResume || legacy.ForkSession {
		t.Fatalf("legacy session = %+v", legacy)
	}
	if legacy.Model != "example/model" || legacy.Effort != "xhigh" || legacy.Mode != ModePiDefault {
		t.Fatalf("legacy options = %+v", legacy)
	}
	if !reflect.DeepEqual(legacy.Images, []string{imagePath}) || !reflect.DeepEqual(legacy.Files, []string{filePath}) {
		t.Fatalf("legacy attachments images=%v files=%v", legacy.Images, legacy.Files)
	}
	if !strings.Contains(legacy.Prompt, "Inspect inputs") ||
		!strings.Contains(legacy.Prompt, "[Attached image: "+imagePath+"]") ||
		!strings.Contains(legacy.Prompt, "[Attached file: "+filePath+"]") {
		t.Fatalf("legacy prompt = %q", legacy.Prompt)
	}
	close(done)
	if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}

	// Handoff snapshot materializes outside the workspace and cleans up.
	var (
		handoffMu   sync.Mutex
		handoffReq  RunRequest
		handoffDone = make(chan struct{})
	)
	handoffAdapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
		start: func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
			handoffMu.Lock()
			handoffReq = req
			handoffMu.Unlock()
			return NewRunHandle(func() {}, handoffDone), nil
		},
	})
	handoffRun, err := handoffAdapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "continue",
		Session:      harness.SessionIntent{Mode: harness.SessionNew},
		Handoff: &harness.HandoffContext{
			Turns: []harness.SessionTurn{{IsUser: true, Text: "prior prompt"}, {Text: "prior reply"}},
			Note:  "focus",
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("handoff BeginTurn: %v", err)
	}
	handoffMu.Lock()
	req := handoffReq
	handoffMu.Unlock()
	if len(req.Files) == 0 {
		t.Fatalf("handoff did not materialize a temp file: %+v", req)
	}
	path := req.Files[len(req.Files)-1]
	if !strings.Contains(req.Prompt, "Additional history for reference only") || !strings.Contains(req.Prompt, "[Attached file: "+path+"]") {
		t.Fatalf("handoff prompt = %q", req.Prompt)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read handoff snapshot: %v", err)
	}
	for _, want := range []string{"prior prompt", "prior reply", "focus"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("handoff snapshot missing %q:\n%s", want, data)
		}
	}
	close(handoffDone)
	if completion := <-handoffRun.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("handoff completion = %+v", completion)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("handoff temp file still exists after Done: %v", err)
	}
}

func TestPiHarnessNativeSessions(t *testing.T) {
	piDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	workspaceA := t.TempDir()
	workspaceB := t.TempDir()
	seedSyntheticPiSession(t, piDir, workspaceA, "session-a", "Session A", "Hello A")
	seedSyntheticPiSession(t, piDir, workspaceB, "session-b", "Session B", "Hello B")

	adapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
		start: func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
			return NewRunHandle(func() {}, closedDone()), nil
		},
	})
	ctx := context.Background()
	list, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: workspaceA})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListNativeSessions(A) = %+v, %v", list, err)
	}
	summary := list[0]
	if summary.Ref != (harness.SessionRef{Harness: "pi", ID: "session-a"}) || summary.Title != "Session A" || summary.WorkspaceDir != workspaceA || summary.UpdatedAt.IsZero() {
		t.Fatalf("summary = %+v", summary)
	}
	future, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: workspaceA, Since: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil || len(future) != 0 {
		t.Fatalf("future list = %+v, %v", future, err)
	}

	transcript, err := adapter.ExportSession(ctx, summary.Ref)
	if err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	if transcript.Ref != summary.Ref || transcript.Title != "Session A" || len(transcript.Turns) != 2 {
		t.Fatalf("transcript = %+v", transcript)
	}
	if !transcript.Turns[0].IsUser || transcript.Turns[0].Text != "Hello A" {
		t.Fatalf("user turn = %+v", transcript.Turns[0])
	}
	assistant := transcript.Turns[1]
	if assistant.IsUser || assistant.Text != "Done synthetic" || !reflect.DeepEqual(assistant.Reasoning, []string{"Synthetic reasoning"}) {
		t.Fatalf("assistant turn = %+v", assistant)
	}
	if len(assistant.Tools) != 1 || assistant.Tools[0].ID != "tool-1" || assistant.Tools[0].Action != harness.ToolActionRead || assistant.Tools[0].Detail != "sample output" {
		t.Fatalf("assistant tools = %+v", assistant.Tools)
	}
	if assistant.Usage == nil || assistant.Usage.InputTokens != 10 || assistant.Usage.OutputTokens != 5 || assistant.Usage.TotalTokens != 15 {
		t.Fatalf("assistant usage = %+v", assistant.Usage)
	}
	if _, err := adapter.ExportSession(ctx, harness.SessionRef{Harness: "pi", ID: "missing"}); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("missing export error = %v", err)
	}
	for _, bad := range []harness.SessionRef{{Harness: "pi"}, {Harness: "zcode", ID: "session-a"}} {
		if _, err := adapter.ExportSession(ctx, bad); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("malformed export %+v error = %v", bad, err)
		}
	}
}

func TestPiHarnessLegacyEventMappingAndInteractions(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	workspace := t.TempDir()

	t.Run("mapping", func(t *testing.T) {
		done := make(chan struct{})
		responder := newRecordingQuestionResponder()
		adapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
			start: func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
				onEvent(Event{Kind: EventSession, SessionID: "pi-sess"})
				onEvent(Event{Kind: EventSessionInfo, SessionTitle: "Named session"})
				onEvent(Event{Kind: EventText, BlockID: "pi-block", Text: "draft"})
				onEvent(Event{Kind: EventText, BlockID: "pi-block", Text: "final", ReplaceBlock: true})
				onEvent(Event{Kind: EventThinking, BlockID: "pi-think", Text: "rough"})
				onEvent(Event{Kind: EventThinking, BlockID: "pi-think", Text: "settled", ReplaceBlock: true})
				onEvent(Event{Kind: EventToolStart, ToolID: "proposed", ToolKind: "read", ToolAction: ToolActionRead, ToolTarget: "a.txt"})
				onEvent(Event{Kind: EventToolDiscard, ToolID: "proposed"})
				onEvent(Event{Kind: EventUsage, Usage: &UsageStats{InputTokens: 3, OutputTokens: 4, TotalTokens: 7}})
				onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{{Name: "goal"}, {Name: "native"}}})
				onEvent(Event{
					Kind: EventQuestions, QuestionID: "q-1", QuestionRequest: responder,
					Questions: []QuestionItem{{Prompt: "Pick", Options: []QuestionOption{{Number: 1, Label: "One"}}}},
				})
				onEvent(Event{Kind: EventQuestions})
				return NewRunHandle(func() {}, done), nil
			},
		})
		rec := &serializedEventRecorder{}
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "pi-thread", WorkspaceDir: workspace, Prompt: "map",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, rec.emit)
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		close(done)
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("completion = %+v", completion)
		}
		events := rec.snapshot()
		piSession := harness.SessionRef{Harness: "pi", ID: "pi-sess"}
		if len(events) != 12 {
			t.Fatalf("events = %#v", events)
		}
		if events[0] != (harness.SessionBound{Session: piSession}) {
			t.Fatalf("event 0 = %#v", events[0])
		}
		if events[1] != (harness.SessionInfo{Session: nil, Title: "Named session"}) {
			t.Fatalf("event 1 = %#v", events[1])
		}
		if events[2] != (harness.TextDelta{BlockID: "pi-block", Text: "draft"}) ||
			events[3] != (harness.TextDelta{BlockID: "pi-block", Text: "final", Replace: true}) {
			t.Fatalf("text events = %#v", events[2:4])
		}
		if events[4] != (harness.ReasoningDelta{BlockID: "pi-think", Text: "rough"}) ||
			events[5] != (harness.ReasoningDelta{BlockID: "pi-think", Text: "settled", Replace: true}) {
			t.Fatalf("reasoning events = %#v", events[4:6])
		}
		if !reflect.DeepEqual(events[6], harness.ToolEvent{Phase: harness.ToolStarted, ID: "proposed", Kind: "read", Action: harness.ToolActionRead, Target: "a.txt"}) ||
			events[7] != (harness.ToolDiscarded{ID: "proposed"}) {
			t.Fatalf("tool events = %#v", events[6:8])
		}
		if events[8] != (harness.UsageUpdated{Usage: harness.Usage{InputTokens: 3, OutputTokens: 4, TotalTokens: 7}}) {
			t.Fatalf("usage event = %#v", events[8])
		}
		changed, ok := events[9].(harness.CommandsChanged)
		if !ok || !hasHarnessCommand(changed.Commands, "/", "goal", "goal") ||
			!hasHarnessCommand(changed.Commands, "/", "native", "") ||
			!hasHarnessCommand(changed.Commands, "/", "compact", "compact") ||
			!hasHarnessCommand(changed.Commands, "/", "review", "review") {
			t.Fatalf("commands event = %#v", events[9])
		}
		requested, ok := events[10].(harness.InteractionRequested)
		if !ok || requested.Request.Kind != harness.InteractionQuestion || requested.Request.Question == nil {
			t.Fatalf("question request event = %#v", events[10])
		}
		if closedEvent, ok := events[11].(harness.InteractionClosed); !ok || closedEvent.Ref != requested.Request.Ref {
			t.Fatalf("question withdrawal event = %#v", events[11])
		}
		if status, err := adapter.ResolveInteraction(context.Background(), requested.Request.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{0}}}},
		}); err != nil || status != harness.ResolutionAlreadyResolved {
			t.Fatalf("withdrawn question resolve = %q, %v", status, err)
		}
		if calls, _ := responder.snapshot(); calls != 0 {
			t.Fatalf("withdrawn question delivered %d replies", calls)
		}
		commands, err := adapter.DiscoverCommands(context.Background(), harness.CommandScope{WorkspaceDir: workspace})
		if err != nil || !hasHarnessCommand(commands, "/", "goal", "goal") || !hasHarnessCommand(commands, "/", "compact", "compact") {
			t.Fatalf("cached commands = %+v, %v", commands, err)
		}
	})

	t.Run("question_answer", func(t *testing.T) {
		responder := newRecordingQuestionResponder()
		done := make(chan struct{})
		adapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
			start: func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
				onEvent(Event{
					Kind: EventQuestions, QuestionID: "q-answer", QuestionRequest: responder,
					Questions: []QuestionItem{{
						Prompt:  "Pick",
						Options: []QuestionOption{{Number: 1, Label: "One"}, {Number: 2, Label: "Two"}},
					}},
				})
				return NewRunHandle(func() {}, done), nil
			},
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
		answers := []harness.QuestionAnswer{{Selected: []int{1}, Other: "custom"}}
		status, err := adapter.ResolveInteraction(context.Background(), requested.Request.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Answers: answers},
		})
		if err != nil || status != harness.ResolutionAccepted {
			t.Fatalf("resolve = %q, %v", status, err)
		}
		if calls, got := responder.snapshot(); calls != 1 || !reflect.DeepEqual(got, answers) {
			t.Fatalf("responder calls=%d answers=%+v", calls, got)
		}
		events = rec.snapshot()
		if len(events) != 2 || events[1] != (harness.InteractionClosed{Ref: requested.Request.Ref}) {
			t.Fatalf("events after resolve = %#v", events)
		}
		close(done)
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("completion = %+v", completion)
		}
	})

	t.Run("question_closed_on_completion", func(t *testing.T) {
		responder := newRecordingQuestionResponder()
		done := make(chan struct{})
		adapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
			start: func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
				onEvent(Event{
					Kind: EventQuestions, QuestionID: "q-pending", QuestionRequest: responder,
					Questions: []QuestionItem{{Prompt: "Pick", Options: []QuestionOption{{Number: 1, Label: "One"}}}},
				})
				return NewRunHandle(func() {}, done), nil
			},
		})
		rec := &serializedEventRecorder{}
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "ask",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, rec.emit)
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		requested := rec.snapshot()[0].(harness.InteractionRequested)
		close(done)
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("completion = %+v", completion)
		}
		events := rec.snapshot()
		if len(events) != 2 || events[1] != (harness.InteractionClosed{Ref: requested.Request.Ref}) {
			t.Fatalf("events after completion = %#v", events)
		}
	})
}

func TestPiHarnessControlMapping(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	workspace := t.TempDir()
	var (
		cancelCalls int
		done        = make(chan struct{})
	)
	adapter := newLegacyPiHarnessAdapter(t, piAdapterOptions{
		start: func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
			h := NewRunHandle(func() {
				cancelCalls++
				close(done)
			}, done)
			return h.WithSteer(func(string, []string) bool {
				t.Error("Pi steer callback must not be invoked")
				return true
			}).WithTaskStop(func(string) bool {
				t.Error("Pi stop-task callback must not be invoked")
				return true
			}), nil
		},
	})
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "start",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	if run.Steer("continue", nil) {
		t.Fatal("Pi Steer must be unsupported")
	}
	if run.StopTask("task-1") {
		t.Fatal("Pi StopTask must be unsupported")
	}
	run.Cancel()
	run.Cancel()
	completion := <-run.Done()
	if completion.Outcome != harness.OutcomeCancelled {
		t.Fatalf("completion = %+v", completion)
	}
	if cancelCalls != 1 {
		t.Fatalf("cancel calls = %d, want 1", cancelCalls)
	}
	if run.Steer("after", nil) || run.StopTask("task-1") {
		t.Fatal("controls must stay false after completion")
	}
}
