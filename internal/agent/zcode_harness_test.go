package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"

	sqlite3 "github.com/ncruces/go-sqlite3"
)

func seedSyntheticZCodeSession(t *testing.T, zcodeHome, workspace, sessionID, title, userText string) {
	t.Helper()
	dir := filepath.Join(zcodeHome, "cli", "db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir zcode db: %v", err)
	}
	db, err := sqlite3.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatalf("open synthetic zcode db: %v", err)
	}
	quote := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	schema := fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS session(id TEXT, title TEXT, directory TEXT, time_updated INTEGER, parent_id TEXT, time_deleted INTEGER, time_archived INTEGER);
		CREATE TABLE IF NOT EXISTS message(id TEXT, session_id TEXT, sequence INTEGER, data TEXT);
		CREATE TABLE IF NOT EXISTS part(message_id TEXT, session_id TEXT, sequence INTEGER, data TEXT);
		INSERT INTO session VALUES ('%s','%s','%s',1767000000000,NULL,NULL,NULL);
		INSERT INTO message VALUES
			('u','%s',1,'{"role":"user"}'),
			('a','%s',2,'{"role":"assistant","tokens":{"input":10,"output":5,"total":15,"cache":{"read":2}}}');
		INSERT INTO part VALUES
			('u','%s',0,'{"type":"text","text":"%s"}'),
			('a','%s',0,'{"type":"reasoning","text":"Synthetic reasoning"}'),
			('a','%s',1,'{"type":"tool","callID":"tool-1","tool":"read","state":{"status":"completed","input":{"path":"sample.txt"}}}'),
			('a','%s',2,'{"type":"text","text":"Done synthetic"}');
	`,
		quote(sessionID), quote(title), quote(workspace),
		quote(sessionID), quote(sessionID),
		quote(sessionID), quote(userText),
		quote(sessionID), quote(sessionID), quote(sessionID),
	)
	if err := db.Exec(schema); err != nil {
		_ = db.Close()
		t.Fatalf("seed synthetic zcode db: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close synthetic zcode db: %v", err)
	}
}

func newZCodeHarnessFixture(t *testing.T) (harnesstest.Fixture, *scriptedHarnessDriver, *zcodeAdapter, *HarnessRegistry) {
	t.Helper()
	zcodeHome := t.TempDir()
	t.Setenv("ZCODE_HOME", zcodeHome)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	workspace := t.TempDir()
	seedSyntheticZCodeSession(t, zcodeHome, workspace, "native-1", "Synthetic native session", "Hello synthetic")

	driver := newScriptedHarnessDriver()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/zcode", nil },
	}
	adapter := newZCodeHarnessAdapter(zcodeAdapterOptions{
		runtime:   rt,
		synthetic: driver,
		discover: func(context.Context, string, RunRequest) ([]SlashCommand, error) {
			return []SlashCommand{{Name: "synthetic-command", Description: "Synthetic command", InputHint: "<arg>"}}, nil
		},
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
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "accept-edits", CanonicalID: "edit"},
			{Field: harnesstest.OptionModel, LegacyID: "glm-5.3", CanonicalID: "GLM-5.3"},
		},
	}
	return fixture, driver, adapter, registry
}

func TestZCodeHarnessAdapterConformance(t *testing.T) {
	fixture, driver, _, _ := newZCodeHarnessFixture(t)
	harnesstest.RunConformance(t, fixture)
	if driver.publishError != nil {
		t.Fatalf("synthetic publish error: %v", driver.publishError)
	}
}

func newLegacyZCodeHarnessAdapter(t *testing.T, opts zcodeAdapterOptions) *zcodeAdapter {
	t.Helper()
	if opts.runtime == nil {
		opts.runtime = &adapterRuntime{
			resolveCLI: func(string) (string, error) { return "/synthetic/bin/zcode", nil },
		}
	}
	if opts.discover == nil {
		opts.discover = func(context.Context, string, RunRequest) ([]SlashCommand, error) {
			return nil, nil
		}
	}
	return newZCodeHarnessAdapter(opts)
}

func TestZCodeHarnessStrictResumeAndSessionIntent(t *testing.T) {
	zcodeHome := t.TempDir()
	t.Setenv("ZCODE_HOME", zcodeHome)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	workspace := t.TempDir()
	seedSyntheticZCodeSession(t, zcodeHome, workspace, "known-session", "Known session", "Hello")

	var (
		mu       sync.Mutex
		captured []RunRequest
	)
	adapter := newLegacyZCodeHarnessAdapter(t, zcodeAdapterOptions{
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
			Ref:             harness.SessionRef{Harness: "zcode", ID: "known-session"},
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

	// Strict resume for an unknown session fails synchronously without starting.
	before := len(captured)
	emitted := 0
	run, err = adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "missing",
		Session: harness.SessionIntent{
			Mode:            harness.SessionResume,
			Ref:             harness.SessionRef{Harness: "zcode", ID: "missing-session"},
			RequireExisting: true,
		},
	}, func(harness.Event) { emitted++ })
	if run != nil || !errors.Is(err, harness.ErrSessionNotFound) || emitted != 0 {
		t.Fatalf("strict missing = %v, %v, emitted=%d; want ErrSessionNotFound", run, err, emitted)
	}
	if len(captured) != before {
		t.Fatal("strict resume failure started a backend turn")
	}

	// Non-strict resume passes through with RequireResume false.
	run, err = adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "resume unchecked",
		Session: harness.SessionIntent{
			Mode: harness.SessionResume,
			Ref:  harness.SessionRef{Harness: "zcode", ID: "missing-session"},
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

	// Fork is unsupported.
	if _, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "fork",
		Session: harness.SessionIntent{
			Mode: harness.SessionFork,
			Ref:  harness.SessionRef{Harness: "zcode", ID: "known-session"},
		},
	}, func(harness.Event) {}); !errors.Is(err, harness.ErrUnsupported) {
		t.Fatalf("fork error = %v, want ErrUnsupported", err)
	}

	badSessions := []harness.SessionIntent{
		{Mode: "bogus"},
		{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "pi", ID: "known-session"}},
		{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "zcode"}},
	}
	for _, intent := range badSessions {
		if _, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "bad", Session: intent,
		}, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("bad session %+v error = %v, want ErrInvalidSession", intent, err)
		}
	}

	// Sessions learned from a live turn are accepted for strict resume too.
	learned := newLegacyZCodeHarnessAdapter(t, zcodeAdapterOptions{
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
			Ref:             harness.SessionRef{Harness: "zcode", ID: "learned-session"},
			RequireExisting: true,
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("resume learned: %v", err)
	}
	<-second.Done()
}

func TestZCodeHarnessCatalogCommandsAndGoal(t *testing.T) {
	zcodeHome := t.TempDir()
	t.Setenv("ZCODE_HOME", zcodeHome)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	v2Dir := filepath.Join(zcodeHome, "v2")
	if err := os.MkdirAll(v2Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"config":{"defaultModelSelection":{"providerId":"acct","modelId":"Custom-Model"}}}`
	if err := os.WriteFile(filepath.Join(v2Dir, "provider_config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	adapter := newLegacyZCodeHarnessAdapter(t, zcodeAdapterOptions{
		discover: func(context.Context, string, RunRequest) ([]SlashCommand, error) {
			return []SlashCommand{
				{Name: "/goal", Description: "Goal"},
				{Name: "custom", Description: "Custom", InputHint: "<arg>"},
			}, nil
		},
	})
	ctx := context.Background()
	catalog, err := adapter.Catalog(ctx, harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	modes := map[harness.PermissionModeID]harness.PermissionModeOption{}
	defaults := 0
	for _, option := range catalog.PermissionModes {
		modes[option.ID] = option
		if option.Default {
			defaults++
		}
	}
	if len(catalog.PermissionModes) != 5 || defaults != 1 || !modes["build"].Default {
		t.Fatalf("permission modes = %+v", catalog.PermissionModes)
	}
	if !modes["plan"].ReadOnly || modes["plan"].AutoApprovesTools {
		t.Fatalf("plan mode = %+v", modes["plan"])
	}
	if !modes["build"].AutoApprovesTools || !modes["yolo"].AutoApprovesTools || !modes["yolo"].Danger {
		t.Fatalf("auto modes = %+v", modes)
	}
	modelIDs := map[harness.ModelID]bool{}
	for _, model := range catalog.Models {
		modelIDs[model.ID] = true
	}
	for _, want := range []harness.ModelID{"default", "acct::Custom-Model", "GLM-5.3"} {
		if !modelIDs[want] {
			t.Fatalf("missing model %q in %+v", want, catalog.Models)
		}
	}
	if len(catalog.ServiceTiers) != 0 || len(catalog.ContextWindows) != 0 {
		t.Fatalf("unexpected service tiers/context windows: %+v / %+v", catalog.ServiceTiers, catalog.ContextWindows)
	}
	if catalog.Goal.Command != "goal" || len(catalog.Goal.Controls) != 1 ||
		catalog.Goal.Controls[0].Action != "resume" || catalog.Goal.Controls[0].LabelKey != "goal.resume" ||
		catalog.Goal.Controls[0].Command != "/goal resume" {
		t.Fatalf("goal support = %+v", catalog.Goal)
	}

	commands, err := adapter.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("DiscoverCommands: %v", err)
	}
	if !hasHarnessCommand(commands, "/", "goal", "goal") || !hasHarnessCommand(commands, "/", "custom", "") ||
		!hasHarnessCommand(commands, "/", "review", "review") {
		t.Fatalf("commands = %+v", commands)
	}
	if hasHarnessCommand(commands, "/", "compact", "compact") {
		t.Fatalf("ZCode must not synthesize compact: %+v", commands)
	}

	// Unknown option values are rejected explicitly.
	invalid := []harness.TurnRequest{
		{PermissionMode: "synthetic-invalid-mode"},
		{Model: "synthetic-invalid-model"},
		{Effort: "synthetic-invalid-effort"},
		{ServiceTier: "synthetic-invalid-tier"},
	}
	for _, req := range invalid {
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

func TestZCodeHarnessSlashResolutionAndGoalFallback(t *testing.T) {
	zcodeHome := t.TempDir()
	t.Setenv("ZCODE_HOME", zcodeHome)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	workspace := t.TempDir()

	var (
		mu       sync.Mutex
		captured []RunRequest
	)
	newAdapter := func(discovered []SlashCommand) *zcodeAdapter {
		return newLegacyZCodeHarnessAdapter(t, zcodeAdapterOptions{
			discover: func(context.Context, string, RunRequest) ([]SlashCommand, error) {
				return discovered, nil
			},
			start: func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
				mu.Lock()
				captured = append(captured, req)
				mu.Unlock()
				if req.Prompt == "/goal" {
					onEvent(Event{Kind: EventGoalFallback, Text: req.Prompt})
					done := make(chan struct{})
					close(done)
					return NewRunHandle(func() {}, done), nil
				}
				return NewRunHandle(func() {}, closedDone()), nil
			},
		})
	}
	runPrompt := func(adapter *zcodeAdapter, prompt string) []harness.Event {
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
	lastRequest := func() RunRequest {
		mu.Lock()
		defer mu.Unlock()
		return captured[len(captured)-1]
	}

	fallback := newAdapter([]SlashCommand{{Name: "custom", Description: "Custom"}})
	runPrompt(fallback, "/review focus on tests")
	if got := lastRequest().Prompt; got != claudeReviewPrompt+"\n\nfocus on tests" {
		t.Fatalf("review prompt = %q", got)
	}
	events := runPrompt(fallback, "/goal")
	if len(events) != 1 || events[0] != (harness.GoalUnsupported{Command: "/goal"}) {
		t.Fatalf("goal fallback events = %#v", events)
	}

	native := newAdapter([]SlashCommand{{Name: "review", Description: "Native review"}})
	runPrompt(native, "/review please")
	if got := lastRequest().Prompt; got != "/review please" {
		t.Fatalf("native review prompt = %q", got)
	}
}

func TestZCodeHarnessRequestMaterialization(t *testing.T) {
	zcodeHome := t.TempDir()
	t.Setenv("ZCODE_HOME", zcodeHome)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	workspace := t.TempDir()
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
	adapter := newLegacyZCodeHarnessAdapter(t, zcodeAdapterOptions{
		authMode: "host",
		start: func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
			mu.Lock()
			captured = req
			mu.Unlock()
			return NewRunHandle(func() {}, done), nil
		},
	})
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		ThreadID:     "zcode-thread",
		WorkspaceDir: workspace,
		Prompt:       "Inspect these inputs",
		Attachments: []harness.Attachment{
			{Kind: harness.AttachmentImage, Path: imagePath, Name: "shot.png", MIMEType: "image/png"},
			{Kind: harness.AttachmentFile, Path: filePath, Name: "notes.txt", MIMEType: "text/plain"},
		},
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		Model:          "GLM-5.3",
		PermissionMode: "edit",
		MCPServers:     []harness.MCPServer{{"name": "docs", "command": "npx"}},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	mu.Lock()
	legacy := captured
	mu.Unlock()
	if legacy.Provider != ProviderZCode || legacy.WorktreePath != workspace || legacy.ThreadID != "zcode-thread" || !legacy.MonitorTasks {
		t.Fatalf("legacy identity = %+v", legacy)
	}
	if !reflect.DeepEqual(legacy.Images, []string{imagePath}) || !reflect.DeepEqual(legacy.Files, []string{filePath}) {
		t.Fatalf("legacy attachments images=%v files=%v", legacy.Images, legacy.Files)
	}
	if !strings.Contains(legacy.Prompt, "Inspect these inputs") ||
		!strings.Contains(legacy.Prompt, "[Attached image: "+imagePath+"]") ||
		!strings.Contains(legacy.Prompt, "[Attached file: "+filePath+"]") {
		t.Fatalf("legacy prompt = %q", legacy.Prompt)
	}
	if legacy.Model != "GLM-5.3" || legacy.Mode != ModeZCodeEdit || legacy.AuthMode != "host" {
		t.Fatalf("legacy options = %+v", legacy)
	}
	if len(legacy.MCPServers) != 1 || legacy.MCPServers[0]["name"] != "docs" {
		t.Fatalf("legacy MCP = %+v", legacy.MCPServers)
	}
	close(done)
	if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}
}

func TestZCodeHarnessHandoffMaterialization(t *testing.T) {
	zcodeHome := t.TempDir()
	t.Setenv("ZCODE_HOME", zcodeHome)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	workspace := t.TempDir()
	var (
		mu       sync.Mutex
		captured RunRequest
	)
	done := make(chan struct{})
	adapter := newLegacyZCodeHarnessAdapter(t, zcodeAdapterOptions{
		start: func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
			mu.Lock()
			captured = req
			mu.Unlock()
			return NewRunHandle(func() {}, done), nil
		},
	})
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace,
		Prompt:       "continue",
		Session:      harness.SessionIntent{Mode: harness.SessionNew},
		Handoff: &harness.HandoffContext{
			Turns: []harness.SessionTurn{{IsUser: true, Text: "prior prompt"}, {Text: "prior reply"}},
			Note:  "focus",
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
	path := legacy.Files[len(legacy.Files)-1]
	if !strings.Contains(legacy.Prompt, "Additional history for reference only") || !strings.Contains(legacy.Prompt, "[Attached file: "+path+"]") {
		t.Fatalf("handoff prompt = %q", legacy.Prompt)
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
	close(done)
	if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("handoff temp file still exists after Done: %v", err)
	}
}

func TestZCodeHarnessNativeSessions(t *testing.T) {
	zcodeHome := t.TempDir()
	t.Setenv("ZCODE_HOME", zcodeHome)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	workspaceA := t.TempDir()
	workspaceB := t.TempDir()
	seedSyntheticZCodeSession(t, zcodeHome, workspaceA, "session-a", "Session A", "Hello A")
	seedSyntheticZCodeSession(t, zcodeHome, workspaceB, "session-b", "Session B", "Hello B")

	adapter := newLegacyZCodeHarnessAdapter(t, zcodeAdapterOptions{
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
	if summary.Ref != (harness.SessionRef{Harness: "zcode", ID: "session-a"}) || summary.Title != "Session A" || summary.WorkspaceDir != workspaceA || summary.UpdatedAt.IsZero() {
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
	if len(assistant.Tools) != 1 || assistant.Tools[0].ID != "tool-1" || assistant.Tools[0].Action != harness.ToolActionRead || assistant.Tools[0].Target != "sample.txt" {
		t.Fatalf("assistant tools = %+v", assistant.Tools)
	}
	if assistant.Usage == nil || assistant.Usage.InputTokens != 10 || assistant.Usage.OutputTokens != 5 || assistant.Usage.TotalTokens != 15 {
		t.Fatalf("assistant usage = %+v", assistant.Usage)
	}
	if _, err := adapter.ExportSession(ctx, harness.SessionRef{Harness: "zcode", ID: "missing"}); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("missing export error = %v", err)
	}
	for _, bad := range []harness.SessionRef{{Harness: "zcode"}, {Harness: "pi", ID: "session-a"}} {
		if _, err := adapter.ExportSession(ctx, bad); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("malformed export %+v error = %v", bad, err)
		}
	}
}

func TestZCodeHarnessControlMapping(t *testing.T) {
	zcodeHome := t.TempDir()
	t.Setenv("ZCODE_HOME", zcodeHome)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	workspace := t.TempDir()
	var (
		cancelCalls int
		done        = make(chan struct{})
		steerPrompt string
		steerImages []string
		steerMu     sync.Mutex
	)
	adapter := newLegacyZCodeHarnessAdapter(t, zcodeAdapterOptions{
		start: func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
			h := NewRunHandle(func() {
				cancelCalls++
				close(done)
			}, done)
			return h.WithSteer(func(prompt string, images []string) bool {
				steerMu.Lock()
				steerPrompt, steerImages = prompt, append([]string(nil), images...)
				steerMu.Unlock()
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
	if !run.Steer("continue", []harness.Attachment{
		{Kind: harness.AttachmentImage, Path: "/img.png"},
		{Kind: harness.AttachmentFile, Path: "/note.txt"},
	}) {
		t.Fatal("Steer returned false")
	}
	steerMu.Lock()
	gotPrompt, gotImages := steerPrompt, steerImages
	steerMu.Unlock()
	if gotPrompt != "continue\n\n[Attached file: /note.txt]" || !reflect.DeepEqual(gotImages, []string{"/img.png"}) {
		t.Fatalf("steer = %q, %v", gotPrompt, gotImages)
	}
	if run.Steer("bad", []harness.Attachment{{Kind: "bogus"}}) {
		t.Fatal("Steer accepted invalid attachment kind")
	}
	if run.StopTask("task-1") {
		t.Fatal("StopTask must be unsupported for ZCode")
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
}

func syntheticZCodeDiscover(context.Context, string, RunRequest) ([]SlashCommand, error) {
	return nil, nil
}

func TestZCodeHarnessWrapsAppServerHelper(t *testing.T) {
	t.Run("full_turn_approval", func(t *testing.T) {
		zcodeHome := t.TempDir()
		t.Setenv("ZCODE_HOME", zcodeHome)
		t.Setenv("ZCODE_DATA_BASE_DIR", "")
		t.Setenv("COVE_TEST_ZCODE_HELPER", "1")
		t.Setenv("COVE_TEST_ZCODE_SCENARIO", "full_turn")
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		adapter := newZCodeHarnessAdapter(zcodeAdapterOptions{
			runtime: &adapterRuntime{resolveCLI: func(string) (string, error) { return exe, nil }},
			start: func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
				return startZCodeAppServerWithArgs(ctx, binPath, []string{"-test.run=^TestHelperZCodeServer$"}, req, onEvent)
			},
			discover: func(context.Context, string, RunRequest) ([]SlashCommand, error) {
				return []SlashCommand{{Name: "goal", Description: "Goal"}}, nil
			},
		})
		events := make(chan harness.Event, 128)
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID:       "full-turn",
			WorkspaceDir:   t.TempDir(),
			Prompt:         "Inspect workspace and run go test",
			Session:        harness.SessionIntent{Mode: harness.SessionNew},
			PermissionMode: "build",
		}, func(ev harness.Event) { events <- ev })
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		var (
			sessionID   string
			text        strings.Builder
			gotApproval bool
			approvalRef harness.InteractionRef
		)
		timeout := time.After(15 * time.Second)
		doneCh := run.Done()
		for doneCh != nil {
			select {
			case ev := <-events:
				switch e := ev.(type) {
				case harness.SessionBound:
					sessionID = e.Session.ID
				case harness.TextDelta:
					text.WriteString(e.Text)
				case harness.InteractionRequested:
					if e.Request.Kind == harness.InteractionApproval {
						gotApproval = true
						approvalRef = e.Request.Ref
						status, err := adapter.ResolveInteraction(context.Background(), e.Request.Ref, harness.InteractionResponse{
							Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
						})
						if err != nil || status != harness.ResolutionAccepted {
							t.Errorf("resolve approval = %q, %v", status, err)
						}
					}
				}
			case completion := <-doneCh:
				if completion.Outcome != harness.OutcomeCompleted {
					t.Fatalf("completion = %+v", completion)
				}
				run.Cancel() // after completion must be idempotent/no-op
				doneCh = nil
			case <-timeout:
				run.Cancel()
				t.Fatal("timed out waiting for ZCode helper turn")
			}
		}
		if sessionID != "sess_zcode_001" {
			t.Fatalf("session = %q", sessionID)
		}
		if !gotApproval || approvalRef.ID == "" {
			t.Fatalf("approval interaction missing: %+v", approvalRef)
		}
		if got := text.String(); !strings.Contains(got, "mode=build") || !strings.Contains(got, "decision=allow") {
			t.Fatalf("assistant text = %q", got)
		}
		if status, err := adapter.ResolveInteraction(context.Background(), approvalRef, harness.InteractionResponse{
			Approval: &harness.ApprovalResponse{Decision: harness.ApprovalDeny},
		}); err != nil || status != harness.ResolutionAlreadyResolved {
			t.Fatalf("idempotent approval resolve = %q, %v", status, err)
		}
	})

	t.Run("question_resolution", func(t *testing.T) {
		t.Setenv("ZCODE_HOME", t.TempDir())
		t.Setenv("ZCODE_DATA_BASE_DIR", "")
		t.Setenv("COVE_TEST_ZCODE_HELPER", "1")
		t.Setenv("COVE_TEST_ZCODE_SCENARIO", "user_input")
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		adapter := newZCodeHarnessAdapter(zcodeAdapterOptions{
			runtime:  &adapterRuntime{resolveCLI: func(string) (string, error) { return exe, nil }},
			discover: syntheticZCodeDiscover,
			start: func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
				return startZCodeAppServerWithArgs(ctx, binPath, []string{"-test.run=^TestHelperZCodeServer$"}, req, onEvent)
			},
		})
		events := make(chan harness.Event, 64)
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: t.TempDir(),
			Prompt:       "Choose strategy",
			Session:      harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) { events <- ev })
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		var (
			text      strings.Builder
			gotAnswer bool
		)
		timeout := time.After(15 * time.Second)
		doneCh := run.Done()
		for doneCh != nil {
			select {
			case ev := <-events:
				switch e := ev.(type) {
				case harness.TextDelta:
					text.WriteString(e.Text)
				case harness.InteractionRequested:
					if e.Request.Kind == harness.InteractionQuestion && e.Request.Question != nil {
						gotAnswer = true
						status, err := adapter.ResolveInteraction(context.Background(), e.Request.Ref, harness.InteractionResponse{
							Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{1}}}},
						})
						if err != nil || status != harness.ResolutionAccepted {
							t.Errorf("resolve question = %q, %v", status, err)
						}
					}
				}
			case completion := <-doneCh:
				if completion.Outcome != harness.OutcomeCompleted {
					t.Fatalf("completion = %+v", completion)
				}
				doneCh = nil
			case <-timeout:
				run.Cancel()
				t.Fatal("timed out waiting for ZCode question turn")
			}
		}
		if !gotAnswer {
			t.Fatal("question interaction missing")
		}
		if got := text.String(); !strings.Contains(got, "answer=[2] ACP adapter") {
			t.Fatalf("assistant text = %q", got)
		}
	})

	t.Run("mcp_and_auth_mode", func(t *testing.T) {
		zcodeHome := t.TempDir()
		t.Setenv("ZCODE_HOME", zcodeHome)
		t.Setenv("ZCODE_DATA_BASE_DIR", "")
		cliDir := filepath.Join(zcodeHome, "cli")
		if err := os.MkdirAll(cliDir, 0o700); err != nil {
			t.Fatal(err)
		}
		setting := `{"mcpServers":{"docs":{"command":"npx","args":["-y","docs-mcp"]}}}`
		if err := os.WriteFile(filepath.Join(cliDir, "setting.json"), []byte(setting), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("COVE_TEST_ZCODE_HELPER", "1")
		t.Setenv("COVE_TEST_ZCODE_SCENARIO", "mcp_and_auth")
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		adapter := newZCodeHarnessAdapter(zcodeAdapterOptions{
			runtime:  &adapterRuntime{resolveCLI: func(string) (string, error) { return exe, nil }},
			authMode: "host",
			discover: syntheticZCodeDiscover,
			start: func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
				return startZCodeAppServerWithArgs(ctx, binPath, []string{"-test.run=^TestHelperZCodeServer$"}, req, onEvent)
			},
		})
		var mu sync.Mutex
		var text strings.Builder
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: t.TempDir(),
			Prompt:       "Check MCP",
			Session:      harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) {
			if delta, ok := ev.(harness.TextDelta); ok {
				mu.Lock()
				text.WriteString(delta.Text)
				mu.Unlock()
			}
		})
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		select {
		case completion := <-run.Done():
			if completion.Outcome != harness.OutcomeCompleted {
				t.Fatalf("completion = %+v", completion)
			}
		case <-time.After(15 * time.Second):
			run.Cancel()
			t.Fatal("timed out waiting for MCP/auth turn")
		}
		mu.Lock()
		got := text.String()
		mu.Unlock()
		if !strings.Contains(got, "auth=host") || !strings.Contains(got, "mcp=docs") {
			t.Fatalf("assistant text = %q", got)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		t.Setenv("ZCODE_HOME", t.TempDir())
		t.Setenv("ZCODE_DATA_BASE_DIR", "")
		t.Setenv("COVE_TEST_ZCODE_HELPER", "1")
		t.Setenv("COVE_TEST_ZCODE_SCENARIO", "hang_until_stop")
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		adapter := newZCodeHarnessAdapter(zcodeAdapterOptions{
			runtime:  &adapterRuntime{resolveCLI: func(string) (string, error) { return exe, nil }},
			discover: syntheticZCodeDiscover,
			start: func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
				return startZCodeAppServerWithArgs(ctx, binPath, []string{"-test.run=^TestHelperZCodeServer$"}, req, onEvent)
			},
		})
		started := make(chan struct{}, 1)
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: t.TempDir(),
			Prompt:       "Long running turn",
			Session:      harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) {
			if delta, ok := ev.(harness.TextDelta); ok && delta.Text != "" {
				select {
				case started <- struct{}{}:
				default:
				}
			}
		})
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		select {
		case <-started:
		case <-time.After(15 * time.Second):
			run.Cancel()
			t.Fatal("timed out waiting for ZCode turn start")
		}
		run.Cancel()
		run.Cancel()
		select {
		case completion := <-run.Done():
			if completion.Outcome != harness.OutcomeCancelled {
				t.Fatalf("completion = %+v, want cancelled", completion)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for ZCode cancellation")
		}
	})
}
