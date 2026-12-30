package harnesstest

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/harness"
)

// RunConformance runs the shared Harness Adapter contract suite against the
// adapter and synthetic fixture. It is deterministic, uses no network, PTY, or
// real CLI binaries, and waits on observable channels rather than sleeping.
func RunConformance(t *testing.T, fixture Fixture) {
	t.Helper()
	fixture = fixtureWithDefaults(t, fixture)

	t.Run("IdentityAliasesStatus", func(t *testing.T) {
		conformanceIdentityAliasesStatus(t, fixture)
	})
	t.Run("Registry", func(t *testing.T) {
		conformanceRegistry(t, fixture)
	})
	t.Run("SynchronousValidation", func(t *testing.T) {
		conformanceSynchronousValidation(t, fixture)
	})
	t.Run("StrictResumeFailure", func(t *testing.T) {
		conformanceStrictResumeFailure(t, fixture)
	})
	t.Run("EventOrderingAndCompletion", func(t *testing.T) {
		conformanceEventOrderingAndCompletion(t, fixture)
	})
	t.Run("CancelSteerStopTask", func(t *testing.T) {
		conformanceCancelSteerStopTask(t, fixture)
	})
	t.Run("CatalogValidationAndLegacyNormalization", func(t *testing.T) {
		conformanceCatalogValidation(t, fixture)
	})
	t.Run("CommandDiscoveryAndUpdates", func(t *testing.T) {
		conformanceCommandDiscovery(t, fixture)
	})
	t.Run("Interactions", func(t *testing.T) {
		conformanceInteractions(t, fixture)
	})
	t.Run("NativeSessions", func(t *testing.T) {
		conformanceNativeSessions(t, fixture)
	})
	t.Run("ThreadRelease", func(t *testing.T) {
		conformanceThreadRelease(t, fixture)
	})
	t.Run("UnsupportedOperations", func(t *testing.T) {
		conformanceUnsupportedOperations(t, fixture)
	})
}

func fixtureWithDefaults(t *testing.T, fixture Fixture) Fixture {
	t.Helper()
	if fixture.Adapter == nil {
		t.Fatal("Fixture.Adapter is required")
	}
	if fixture.Registry == nil {
		fixture.Registry = NewRegistry(fixture.Adapter)
	}
	if fixture.Driver == nil {
		driver, ok := fixture.Adapter.(Driver)
		if !ok {
			t.Fatal("Fixture.Driver is required when the adapter does not implement Driver")
		}
		fixture.Driver = driver
	}
	if fixture.WorkspaceDir == "" {
		fixture.WorkspaceDir = t.TempDir()
	}
	if fixture.Prompt == "" {
		fixture.Prompt = "Synthetic conformance prompt"
	}
	if fixture.ThreadID == "" {
		fixture.ThreadID = "conformance-thread"
	}
	if fixture.TaskID == "" {
		fixture.TaskID = "conformance-task"
	}
	return fixture
}

type eventRecorder struct {
	mu      sync.Mutex
	events  []harness.Event
	active  int
	overlap bool
}

func (r *eventRecorder) emit(event harness.Event) {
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

func (r *eventRecorder) snapshot() []harness.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func (r *eventRecorder) hadOverlap() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.overlap
}

func beginTurn(t *testing.T, fixture Fixture, req harness.TurnRequest) (harness.Run, *eventRecorder) {
	t.Helper()
	rec := &eventRecorder{}
	run, err := fixture.Adapter.BeginTurn(context.Background(), req, rec.emit)
	if err != nil {
		t.Fatalf("BeginTurn returned unexpected error: %v", err)
	}
	if run == nil {
		t.Fatal("BeginTurn returned nil Run without an error")
	}
	return run, rec
}

func receiveCompletion(t *testing.T, run harness.Run) harness.Completion {
	t.Helper()
	done := run.Done()
	if done == nil {
		t.Fatal("Run.Done returned nil channel")
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case completion, ok := <-done:
		if !ok {
			t.Fatal("Run.Done closed without delivering a Completion")
		}
		return completion
	case <-timer.C:
		t.Fatal("timed out waiting for Run.Done")
		return harness.Completion{}
	}
}

func assertDoneClosedOnce(t *testing.T, run harness.Run) {
	t.Helper()
	select {
	case completion, ok := <-run.Done():
		if ok {
			t.Fatalf("Run.Done delivered a second completion: %+v", completion)
		}
	default:
		t.Fatal("Run.Done is not closed after completion")
	}
}

func validateCompletion(t *testing.T, completion harness.Completion) {
	t.Helper()
	switch completion.Outcome {
	case harness.OutcomeCompleted, harness.OutcomeFailed, harness.OutcomeCancelled, harness.OutcomeInterrupted:
	default:
		t.Fatalf("invalid completion outcome %q", completion.Outcome)
	}
	if completion.Outcome != harness.OutcomeFailed && completion.Err != "" {
		t.Fatalf("non-failed completion %q has non-empty Err %q", completion.Outcome, completion.Err)
	}
}

func finishRun(t *testing.T, run harness.Run, rec *eventRecorder) harness.Completion {
	t.Helper()
	completion := receiveCompletion(t, run)
	validateCompletion(t, completion)
	assertDoneClosedOnce(t, run)
	if rec.hadOverlap() {
		t.Fatal("emit was invoked concurrently/ re-entrantly")
	}
	return completion
}

func runTurn(t *testing.T, fixture Fixture, req harness.TurnRequest) (harness.Completion, []harness.Event) {
	t.Helper()
	run, rec := beginTurn(t, fixture, req)
	completion := finishRun(t, run, rec)
	return completion, rec.snapshot()
}

func expectBeginTurnErrors(t *testing.T, fixture Fixture, req harness.TurnRequest, wants ...error) {
	t.Helper()
	rec := &eventRecorder{}
	run, err := fixture.Adapter.BeginTurn(context.Background(), req, rec.emit)
	if run != nil {
		run.Cancel()
		t.Fatalf("BeginTurn returned a non-nil Run with error %v", err)
	}
	if err == nil {
		t.Fatalf("BeginTurn succeeded, want one of %v", wants)
	}
	matched := false
	for _, want := range wants {
		if errors.Is(err, want) {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("BeginTurn error = %v, want one of %v", err, wants)
	}
	if events := rec.snapshot(); len(events) != 0 {
		t.Fatalf("BeginTurn emitted %d events on synchronous error", len(events))
	}
}

func conformanceIdentityAliasesStatus(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	id := adapter.ID()
	if id == "" {
		t.Fatal("Adapter.ID returned empty ID")
	}
	display := adapter.Display()
	if display.Name == "" || display.Label == "" {
		t.Fatalf("Adapter.Display returned incomplete display metadata: %+v", display)
	}
	aliases := adapter.Aliases()
	seen := map[string]bool{}
	for _, alias := range aliases {
		if alias == "" {
			t.Fatal("Adapter.Aliases contains an empty alias")
		}
		if alias == string(id) {
			t.Fatalf("Adapter.Aliases contains canonical ID %q", alias)
		}
		if seen[alias] {
			t.Fatalf("Adapter.Aliases contains duplicate alias %q", alias)
		}
		seen[alias] = true
	}
	status := adapter.Status(context.Background())
	if status.Installed && status.Path == "" {
		t.Fatalf("installed status has empty Path: %+v", status)
	}
	_ = adapter.Capabilities()
}

func conformanceRegistry(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	reg := fixture.Registry
	id := adapter.ID()

	found, err := reg.Resolve(string(id))
	if err != nil || found != adapter {
		t.Fatalf("Registry.Resolve(%q) = %v, %v; want adapter", id, found, err)
	}
	for _, alias := range adapter.Aliases() {
		found, err := reg.Resolve(alias)
		if err != nil || found != adapter {
			t.Fatalf("Registry.Resolve(alias %q) = %v, %v; want adapter", alias, found, err)
		}
	}
	if _, err := reg.Resolve("synthetic-unknown-harness-id"); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Fatalf("Registry.Resolve(unknown) error = %v, want ErrUnknownHarness", err)
	}
	all := reg.All()
	if !slices.Contains(all, adapter) {
		t.Fatal("Registry.All does not include the adapter")
	}
}

func conformanceSynchronousValidation(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	caps := adapter.Capabilities()

	// Canceled context is validated synchronously with no events.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	rec := &eventRecorder{}
	run, err := adapter.BeginTurn(canceled, ValidTurnRequest(fixture), rec.emit)
	if run != nil {
		run.Cancel()
		t.Fatal("BeginTurn with canceled context returned a Run")
	}
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("BeginTurn with canceled context error = %v, want context.Canceled", err)
	}
	if events := rec.snapshot(); len(events) != 0 {
		t.Fatalf("BeginTurn emitted events on canceled context: %d", len(events))
	}

	base := ValidTurnRequest(fixture)
	optionCases := []struct {
		name string
		set  func(*harness.TurnRequest)
		want []error
	}{
		{"model", func(req *harness.TurnRequest) { req.Model = "synthetic-invalid-model" }, []error{harness.ErrInvalidOption}},
		{"effort", func(req *harness.TurnRequest) { req.Effort = "synthetic-invalid-effort" }, []error{harness.ErrInvalidOption}},
		{"permission_mode", func(req *harness.TurnRequest) { req.PermissionMode = "synthetic-invalid-mode" }, []error{harness.ErrInvalidOption}},
		{"service_tier", func(req *harness.TurnRequest) { req.ServiceTier = "synthetic-invalid-tier" }, []error{harness.ErrInvalidOption}},
		{"context_window_capability", func(req *harness.TurnRequest) { req.ContextWindow = "synthetic-invalid-window" }, contextWindowWant(caps)},
		{"attachment_kind", func(req *harness.TurnRequest) {
			req.Attachments = []harness.Attachment{{Kind: harness.AttachmentKind("synthetic-unknown"), Path: "/synthetic/file", Name: "file"}}
		}, []error{harness.ErrInvalidOption}},
	}
	for _, tc := range optionCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			req := base
			tc.set(&req)
			expectBeginTurnErrors(t, fixture, req, tc.want...)
		})
	}

	sessionCases := []struct {
		name string
		mode harness.SessionMode
		ref  harness.SessionRef
		want []error
	}{
		{"bogus_mode", harness.SessionMode("synthetic-bogus-mode"), harness.SessionRef{}, []error{harness.ErrInvalidSession}},
		{"resume_missing_ref", harness.SessionResume, harness.SessionRef{}, resumeRefWant(caps)},
		{"resume_wrong_harness", harness.SessionResume, harness.SessionRef{Harness: harness.ID("other-synthetic-harness"), ID: "session-1"}, resumeRefWant(caps)},
		{"fork_missing_ref", harness.SessionFork, harness.SessionRef{}, forkRefWant(caps)},
	}
	for _, tc := range sessionCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			req := base
			req.Session = harness.SessionIntent{Mode: tc.mode, Ref: tc.ref}
			if tc.mode != harness.SessionMode("synthetic-bogus-mode") && tc.ref.Harness == "" {
				req.Session.RequireExisting = true
			}
			expectBeginTurnErrors(t, fixture, req, tc.want...)
		})
	}

	inputCases := []struct {
		name      string
		supported bool
		configure func(*harness.TurnRequest)
	}{
		{"images", caps.Inputs.Images, func(req *harness.TurnRequest) {
			req.Attachments = []harness.Attachment{{Kind: harness.AttachmentImage, Path: "/synthetic/image.png", Name: "image.png", MIMEType: "image/png"}}
		}},
		{"files", caps.Inputs.Files, func(req *harness.TurnRequest) {
			req.Attachments = []harness.Attachment{{Kind: harness.AttachmentFile, Path: "/synthetic/file.txt", Name: "file.txt", MIMEType: "text/plain"}}
		}},
		{"extra_dirs", caps.Inputs.ExtraDirs, func(req *harness.TurnRequest) {
			req.AddDirs = []string{"/synthetic/extra"}
		}},
		{"mcp_servers", caps.Inputs.MCPServers, func(req *harness.TurnRequest) {
			req.MCPServers = []harness.MCPServer{{"name": "synthetic"}}
		}},
		{"handoff", caps.Inputs.Handoff, func(req *harness.TurnRequest) {
			req.Handoff = &harness.HandoffContext{
				Turns: []harness.SessionTurn{{IsUser: true, Text: "synthetic prior turn"}},
				Note:  "synthetic note",
			}
		}},
	}
	for _, tc := range inputCases {
		t.Run("input_"+tc.name, func(t *testing.T) {
			req := base
			tc.configure(&req)
			if !tc.supported {
				expectBeginTurnErrors(t, fixture, req, harness.ErrUnsupported)
				return
			}
			completion, _ := runTurn(t, fixture, req)
			if completion.Outcome != harness.OutcomeCompleted {
				t.Fatalf("supported input turn outcome = %q, want completed", completion.Outcome)
			}
		})
	}
}

func contextWindowWant(caps harness.Capabilities) []error {
	if caps.Inputs.ContextWindow {
		return []error{harness.ErrInvalidOption}
	}
	return []error{harness.ErrUnsupported}
}

func resumeRefWant(caps harness.Capabilities) []error {
	if !caps.Sessions.Resume {
		return []error{harness.ErrUnsupported}
	}
	return []error{harness.ErrInvalidSession}
}

func forkRefWant(caps harness.Capabilities) []error {
	if !caps.Sessions.Fork {
		return []error{harness.ErrUnsupported}
	}
	return []error{harness.ErrInvalidSession}
}

func conformanceStrictResumeFailure(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	caps := adapter.Capabilities()
	before, beforeOK := fixture.Driver.LastTurnRequest()

	missing := harness.SessionRef{Harness: adapter.ID(), ID: "synthetic-missing-session"}

	resumeReq := ValidTurnRequest(fixture)
	resumeReq.Session = harness.SessionIntent{Mode: harness.SessionResume, Ref: missing, RequireExisting: true}
	var resumeWant []error
	if !caps.Sessions.Resume {
		resumeWant = []error{harness.ErrUnsupported}
	} else if caps.Sessions.RequireExistingResume {
		resumeWant = []error{harness.ErrSessionNotFound}
	} else {
		resumeWant = []error{harness.ErrSessionNotFound, harness.ErrUnsupported}
	}
	expectBeginTurnErrors(t, fixture, resumeReq, resumeWant...)

	forkReq := ValidTurnRequest(fixture)
	forkReq.Session = harness.SessionIntent{Mode: harness.SessionFork, Ref: missing, RequireExisting: true}
	var forkWant []error
	if !caps.Sessions.Fork {
		forkWant = []error{harness.ErrUnsupported}
	} else if caps.Sessions.RequireExistingResume {
		forkWant = []error{harness.ErrSessionNotFound}
	} else {
		forkWant = []error{harness.ErrSessionNotFound, harness.ErrUnsupported}
	}
	expectBeginTurnErrors(t, fixture, forkReq, forkWant...)

	after, afterOK := fixture.Driver.LastTurnRequest()
	if beforeOK != afterOK || (beforeOK && !reflect.DeepEqual(before, after)) {
		t.Fatalf("strict resume/fork failure fell back to starting a turn: before=%+v after=%+v", before, after)
	}
}

func conformanceEventOrderingAndCompletion(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	session := harness.SessionRef{Harness: adapter.ID(), ID: "session-ordering"}
	exitZero := 0
	ref := &session
	goal := &harness.Goal{Objective: "Ship synthetic change", Status: "active"}
	events := []harness.Event{
		harness.SessionBound{Session: session},
		harness.SessionInfo{Session: ref, Title: "Synthetic title"},
		harness.TextDelta{TextID: "text-1", BlockID: "block-1", Text: "hello"},
		harness.ReasoningDelta{BlockID: "block-2", Text: "thinking"},
		harness.ToolEvent{
			Phase: harness.ToolStarted, ID: "tool-1", ParentID: "parent-1", BlockID: "block-3",
			Kind: "command", Action: harness.ToolActionCommand, Target: "echo synthetic",
			Summary: "Run synthetic command", Label: "Command", HookName: "pre-tool",
			Command: "echo synthetic", Meta: "0s",
		},
		harness.ToolEvent{
			Phase: harness.ToolFinished, ID: "tool-1", BlockID: "block-3",
			Kind: "command", Action: harness.ToolActionCommand, Target: "echo synthetic",
			Output: "synthetic", Meta: "1ms", ExitCode: &exitZero,
		},
		harness.ToolDiscarded{ID: "tool-discarded"},
		harness.PlanUpdated{Steps: []harness.PlanStep{{Title: "step one", Status: "in_progress"}}},
		harness.UsageUpdated{Usage: harness.Usage{InputTokens: 11, OutputTokens: 7, TotalTokens: 18, ContextUsed: 4, ContextWindow: 128}},
		harness.StatusNote{Key: "status.synthetic", Args: map[string]any{"count": 1}, Text: "synthetic status", Detail: "detail"},
		harness.CommandsChanged{Commands: []harness.Command{{Name: "review", Description: "Review", Trigger: "/", Builtin: "review"}}},
		harness.SessionConfigChanged{
			Session:               session,
			PermissionModes:       []harness.PermissionModeOption{{ID: "plan", Label: "Plan"}},
			CurrentPermissionMode: "plan",
			ServiceTiers:          []harness.ServiceTierOption{{ID: "standard", Label: "Standard"}},
			CurrentServiceTier:    "standard",
			ContextWindow:         &harness.ContextWindowOption{ID: "128k", Label: "128k"},
		},
		harness.BackgroundTasksChanged{Session: ref, Tasks: []harness.BackgroundTask{{ID: "task-1", ToolID: "tool-1", Label: "watch"}}},
		harness.GoalChanged{Session: ref, Goal: goal},
		harness.GoalUnsupported{Command: "goal"},
		harness.SuggestionsUpdated{Suggestions: []string{"next synthetic prompt"}},
		harness.LogEntry{Name: "synthetic", Level: "info", Text: "synthetic log"},
	}

	fixture.Driver.QueueTurn(TurnScript{
		Events:     events,
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	})
	req := ValidTurnRequest(fixture)
	completion, gotEvents := runTurn(t, fixture, req)
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v, want completed", completion)
	}
	if !reflect.DeepEqual(gotEvents, events) {
		t.Fatalf("events were not delivered in exact order:\ngot  %#v\nwant %#v", gotEvents, events)
	}

	failed := []harness.Event{
		harness.TextDelta{TextID: "text-2", BlockID: "block-1", Text: "partial"},
		harness.LogEntry{Name: "synthetic", Level: "error", Text: "failure"},
	}
	fixture.Driver.QueueTurn(TurnScript{
		Events:     failed,
		Completion: harness.Completion{Outcome: harness.OutcomeFailed, Err: "synthetic failure", Reason: "test"},
	})
	run, rec := beginTurn(t, fixture, req)
	completion = finishRun(t, run, rec)
	if completion.Outcome != harness.OutcomeFailed || completion.Err != "synthetic failure" || completion.Reason != "test" {
		t.Fatalf("failed completion = %+v", completion)
	}
	if got := rec.snapshot(); !reflect.DeepEqual(got, failed) {
		t.Fatalf("failed turn events = %#v, want %#v", got, failed)
	}
	// Cancel after completion is idempotent and must not deliver another completion.
	run.Cancel()
	run.Cancel()
	assertDoneClosedOnce(t, run)
}

func conformanceCancelSteerStopTask(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	caps := adapter.Capabilities()
	session := harness.SessionRef{Harness: adapter.ID(), ID: "session-controls"}
	ref := &session
	scriptEvents := []harness.Event{
		harness.SessionBound{Session: session},
		harness.BackgroundTasksChanged{
			Session: ref,
			Tasks:   []harness.BackgroundTask{{ID: fixture.TaskID, ToolID: "tool-1", Label: "synthetic task"}},
		},
	}
	fixture.Driver.QueueTurn(TurnScript{
		Events:         scriptEvents,
		Hold:           true,
		SteerResult:    true,
		StopTaskResult: true,
	})

	req := ValidTurnRequest(fixture)
	run, rec := beginTurn(t, fixture, req)
	if fixture.WaitReady != nil {
		fixture.WaitReady()
	}

	steered := run.Steer("synthetic steer", []harness.Attachment{{Kind: harness.AttachmentFile, Path: "/synthetic/steer.txt", Name: "steer.txt"}})
	if steered != caps.Controls.Steer {
		t.Fatalf("Steer returned %v, want %v (capability %v)", steered, caps.Controls.Steer, caps.Controls.Steer)
	}
	stopped := run.StopTask(fixture.TaskID)
	if stopped != caps.Controls.StopTask {
		t.Fatalf("StopTask(%q) returned %v, want %v", fixture.TaskID, stopped, caps.Controls.StopTask)
	}
	if run.StopTask("synthetic-unknown-task") {
		t.Fatal("StopTask returned true for an unknown task")
	}

	run.Cancel()
	run.Cancel()
	completion := finishRun(t, run, rec)
	if completion.Outcome != harness.OutcomeCancelled {
		t.Fatalf("cancel completion = %+v, want cancelled", completion)
	}
	if got := rec.snapshot(); !reflect.DeepEqual(got, scriptEvents) {
		t.Fatalf("cancel emitted unexpected events: %#v, want %#v", got, scriptEvents)
	}
	if run.Steer("after done", nil) {
		t.Fatal("Steer returned true after completion")
	}
	if run.StopTask(fixture.TaskID) {
		t.Fatal("StopTask returned true after completion")
	}
	run.Cancel()
	assertDoneClosedOnce(t, run)
}

func conformanceCatalogValidation(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	caps := adapter.Capabilities()
	catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: fixture.WorkspaceDir})
	if errors.Is(err, harness.ErrUnsupported) {
		if len(fixture.LegacyOptions) > 0 {
			t.Fatal("fixture declares legacy options but catalog is unsupported")
		}
		return
	}
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	validateCatalogShape(t, catalog)

	req := ValidTurnRequest(fixture)
	if len(catalog.PermissionModes) > 0 {
		mode := catalog.PermissionModes[0].ID
		for _, option := range catalog.PermissionModes {
			if option.Default {
				mode = option.ID
				break
			}
		}
		req.PermissionMode = mode
	}
	if len(catalog.Models) > 0 {
		model := catalog.Models[0]
		req.Model = model.ID
		if model.DefaultEffort != "" {
			req.Effort = model.DefaultEffort
		} else if len(model.Efforts) > 0 {
			req.Effort = model.Efforts[0].ID
		}
	}
	if len(catalog.ServiceTiers) > 0 {
		req.ServiceTier = catalog.ServiceTiers[0].ID
	}
	if len(catalog.ContextWindows) > 0 && caps.Inputs.ContextWindow {
		req.ContextWindow = catalog.ContextWindows[0].ID
	}
	completion, _ := runTurn(t, fixture, req)
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("valid catalog option turn outcome = %q", completion.Outcome)
	}

	for _, legacy := range fixture.LegacyOptions {
		t.Run("legacy_"+string(legacy.Field), func(t *testing.T) {
			if !canonicalInCatalog(catalog, legacy.Field, legacy.CanonicalID) {
				t.Fatalf("fixture legacy canonical ID %q is not present in catalog field %s", legacy.CanonicalID, legacy.Field)
			}
			legacyReq := ValidTurnRequest(fixture)
			setOptionField(&legacyReq, legacy.Field, legacy.LegacyID)
			if legacy.Field == OptionContextWindow && !caps.Inputs.ContextWindow {
				expectBeginTurnErrors(t, fixture, legacyReq, harness.ErrUnsupported)
				return
			}
			completion, _ := runTurn(t, fixture, legacyReq)
			if completion.Outcome != harness.OutcomeCompleted {
				t.Fatalf("legacy option turn outcome = %q", completion.Outcome)
			}
			normalized, ok := fixture.Driver.LastTurnRequest()
			if !ok {
				t.Fatal("driver did not observe normalized turn request")
			}
			if got := getOptionField(normalized, legacy.Field); got != legacy.CanonicalID {
				t.Fatalf("legacy %s %q normalized to %q, want %q", legacy.Field, legacy.LegacyID, got, legacy.CanonicalID)
			}
			if normalized.ThreadID != legacyReq.ThreadID || normalized.WorkspaceDir != legacyReq.WorkspaceDir || normalized.Prompt != legacyReq.Prompt {
				t.Fatalf("legacy normalization changed request identity: %+v", normalized)
			}
		})
	}
}

func validateCatalogShape(t *testing.T, catalog harness.Catalog) {
	t.Helper()
	modeIDs := map[harness.PermissionModeID]bool{}
	defaults := 0
	for _, option := range catalog.PermissionModes {
		if option.ID == "" {
			t.Fatal("permission mode has empty ID")
		}
		if modeIDs[option.ID] {
			t.Fatalf("duplicate permission mode ID %q", option.ID)
		}
		modeIDs[option.ID] = true
		if option.Label == "" && option.LabelKey == "" {
			t.Fatalf("permission mode %q has no Label or LabelKey", option.ID)
		}
		if option.Default {
			defaults++
		}
	}
	if defaults > 1 {
		t.Fatalf("catalog has %d default permission modes", defaults)
	}
	modelIDs := map[harness.ModelID]bool{}
	for _, model := range catalog.Models {
		if model.ID == "" {
			t.Fatal("model has empty ID")
		}
		if modelIDs[model.ID] {
			t.Fatalf("duplicate model ID %q", model.ID)
		}
		modelIDs[model.ID] = true
		if model.Label == "" {
			t.Fatalf("model %q has empty Label", model.ID)
		}
		efforts := map[harness.EffortID]bool{}
		for _, effort := range model.Efforts {
			if effort.ID == "" {
				t.Fatalf("model %q has effort with empty ID", model.ID)
			}
			if efforts[effort.ID] {
				t.Fatalf("model %q has duplicate effort %q", model.ID, effort.ID)
			}
			efforts[effort.ID] = true
			if effort.Label == "" {
				t.Fatalf("model %q effort %q has empty Label", model.ID, effort.ID)
			}
		}
		if model.DefaultEffort != "" && !efforts[model.DefaultEffort] {
			t.Fatalf("model %q default effort %q is not in Efforts", model.ID, model.DefaultEffort)
		}
	}
	validateOptionIDs(t, "service tier", len(catalog.ServiceTiers), func(i int) (string, string) {
		return string(catalog.ServiceTiers[i].ID), catalog.ServiceTiers[i].Label
	})
	validateOptionIDs(t, "context window", len(catalog.ContextWindows), func(i int) (string, string) {
		return string(catalog.ContextWindows[i].ID), catalog.ContextWindows[i].Label
	})
	actions := map[string]bool{}
	for _, control := range catalog.Goal.Controls {
		if control.Action == "" {
			t.Fatal("goal control has empty Action")
		}
		if actions[control.Action] {
			t.Fatalf("duplicate goal control action %q", control.Action)
		}
		actions[control.Action] = true
		if control.LabelKey == "" {
			t.Fatalf("goal control %q has empty LabelKey", control.Action)
		}
		if control.Command == "" {
			t.Fatalf("goal control %q has empty Command", control.Action)
		}
	}
}

func validateOptionIDs(t *testing.T, label string, count int, get func(int) (string, string)) {
	t.Helper()
	seen := map[string]bool{}
	for i := 0; i < count; i++ {
		id, display := get(i)
		if id == "" {
			t.Fatalf("%s has empty ID", label)
		}
		if seen[id] {
			t.Fatalf("duplicate %s ID %q", label, id)
		}
		seen[id] = true
		if display == "" {
			t.Fatalf("%s %q has empty Label", label, id)
		}
	}
}

func canonicalInCatalog(catalog harness.Catalog, field OptionField, canonical string) bool {
	switch field {
	case OptionModel:
		return slices.ContainsFunc(catalog.Models, func(m harness.ModelOption) bool {
			return string(m.ID) == canonical
		})
	case OptionEffort:
		for _, model := range catalog.Models {
			if slices.ContainsFunc(model.Efforts, func(e harness.EffortOption) bool {
				return string(e.ID) == canonical
			}) {
				return true
			}
		}
		return false
	case OptionPermissionMode:
		return slices.ContainsFunc(catalog.PermissionModes, func(m harness.PermissionModeOption) bool {
			return string(m.ID) == canonical
		})
	case OptionServiceTier:
		return slices.ContainsFunc(catalog.ServiceTiers, func(tier harness.ServiceTierOption) bool {
			return string(tier.ID) == canonical
		})
	case OptionContextWindow:
		return slices.ContainsFunc(catalog.ContextWindows, func(window harness.ContextWindowOption) bool {
			return string(window.ID) == canonical
		})
	default:
		return false
	}
}

func setOptionField(req *harness.TurnRequest, field OptionField, value string) {
	switch field {
	case OptionModel:
		req.Model = harness.ModelID(value)
	case OptionEffort:
		req.Effort = harness.EffortID(value)
	case OptionPermissionMode:
		req.PermissionMode = harness.PermissionModeID(value)
	case OptionServiceTier:
		req.ServiceTier = harness.ServiceTierID(value)
	case OptionContextWindow:
		req.ContextWindow = harness.ContextWindowID(value)
	}
}

func getOptionField(req harness.TurnRequest, field OptionField) string {
	switch field {
	case OptionModel:
		return string(req.Model)
	case OptionEffort:
		return string(req.Effort)
	case OptionPermissionMode:
		return string(req.PermissionMode)
	case OptionServiceTier:
		return string(req.ServiceTier)
	case OptionContextWindow:
		return string(req.ContextWindow)
	default:
		return ""
	}
}

func conformanceCommandDiscovery(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	caps := adapter.Capabilities()
	scope := harness.CommandScope{WorkspaceDir: fixture.WorkspaceDir}
	if !caps.Commands.Discovery {
		if _, err := adapter.DiscoverCommands(context.Background(), scope); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("DiscoverCommands error = %v, want ErrUnsupported", err)
		}
		return
	}
	initial, err := adapter.DiscoverCommands(context.Background(), scope)
	if err != nil {
		t.Fatalf("DiscoverCommands: %v", err)
	}
	if len(initial) == 0 {
		t.Fatal("synthetic fixture must provide at least one discoverable command")
	}
	validateCommands(t, initial)

	newCommands := []harness.Command{
		{Name: "synthetic-command", Description: "Synthetic command", InputHint: "<arg>", Trigger: "/"},
		{Name: "synthetic-skill", Description: "Synthetic skill", Trigger: "@"},
	}
	fixture.Driver.QueueTurn(TurnScript{
		Events:     []harness.Event{harness.CommandsChanged{Commands: newCommands}},
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	})
	completion, events := runTurn(t, fixture, ValidTurnRequest(fixture))
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("command update turn completion = %+v", completion)
	}
	wantEvents := []harness.Event{harness.CommandsChanged{Commands: newCommands}}
	if !reflect.DeepEqual(events, wantEvents) {
		t.Fatalf("command update events = %#v, want %#v", events, wantEvents)
	}
	updated, err := adapter.DiscoverCommands(context.Background(), scope)
	if err != nil {
		t.Fatalf("DiscoverCommands after update: %v", err)
	}
	validateCommands(t, updated)
	assertCommandSet(t, updated, newCommands)
}

func validateCommands(t *testing.T, commands []harness.Command) {
	t.Helper()
	seen := map[string]bool{}
	for _, command := range commands {
		if strings.TrimSpace(command.Name) == "" || command.Name != strings.TrimSpace(command.Name) {
			t.Fatalf("command has invalid Name %q", command.Name)
		}
		if strings.HasPrefix(command.Name, "/") || strings.HasPrefix(command.Name, "@") {
			t.Fatalf("command Name %q must not include its trigger", command.Name)
		}
		if command.Trigger == "" || strings.TrimSpace(command.Trigger) != command.Trigger || strings.ContainsAny(command.Trigger, " \t\r\n") {
			t.Fatalf("command %q has invalid Trigger %q", command.Name, command.Trigger)
		}
		switch command.Builtin {
		case "", "review", "compact", "goal":
		default:
			t.Fatalf("command %q has invalid Builtin %q", command.Name, command.Builtin)
		}
		key := command.Trigger + "\x00" + command.Name
		if seen[key] {
			t.Fatalf("duplicate command %q with trigger %q", command.Name, command.Trigger)
		}
		seen[key] = true
	}
}

func commandKey(command harness.Command) string {
	return command.Trigger + "\x00" + command.Name
}

func assertCommandSet(t *testing.T, got, want []harness.Command) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("command count = %d, want %d\ngot: %#v\nwant: %#v", len(got), len(want), got, want)
	}
	byKey := map[string]harness.Command{}
	for _, command := range got {
		byKey[commandKey(command)] = command
	}
	for _, command := range want {
		actual, ok := byKey[commandKey(command)]
		if !ok {
			t.Fatalf("missing command %+v in %#v", command, got)
		}
		if !reflect.DeepEqual(actual, command) {
			t.Fatalf("command %+v differs: got %+v", command, actual)
		}
	}
}

func conformanceInteractions(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	caps := adapter.Capabilities()
	id := adapter.ID()

	if caps.Interactions.Approvals {
		runInTurnApprovalConformance(t, fixture)
	} else {
		_, err := adapter.ResolveInteraction(
			context.Background(),
			harness.InteractionRef{Harness: id, ID: "synthetic-missing-approval"},
			harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}},
		)
		if !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ResolveInteraction(approval) without capability error = %v, want ErrUnsupported", err)
		}
	}
	if !caps.Interactions.Questions {
		_, err := adapter.ResolveInteraction(
			context.Background(),
			harness.InteractionRef{Harness: id, ID: "synthetic-missing-question"},
			harness.InteractionResponse{Question: &harness.QuestionResponse{Cancel: true}},
		)
		if !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ResolveInteraction(question) without capability error = %v, want ErrUnsupported", err)
		}
	}
	if caps.Interactions.OutOfBand && (caps.Interactions.Questions || caps.Interactions.Approvals) {
		runOutOfBandInteractionConformance(t, fixture)
	}
}

func runInTurnApprovalConformance(t *testing.T, fixture Fixture) {
	t.Helper()
	adapter := fixture.Adapter
	id := adapter.ID()
	session := harness.SessionRef{Harness: id, ID: "session-approval"}
	ref := harness.InteractionRef{Harness: id, ID: "approval-1"}
	request := harness.InteractionRequest{
		Ref:          ref,
		Kind:         harness.InteractionApproval,
		ThreadID:     fixture.ThreadID,
		Session:      &session,
		WorkspaceDir: fixture.WorkspaceDir,
		Approval: &harness.ApprovalRequest{
			ToolID:   "tool-1",
			Headline: "Approve synthetic action?",
			Risk:     "high",
			Note:     "synthetic note",
			Params:   []harness.ApprovalParam{{Key: "command", Value: "echo synthetic"}},
			Options:  []harness.ApprovalDecision{harness.ApprovalAllowOnce, harness.ApprovalAllowAlways, harness.ApprovalDeny},
		},
	}
	expectedEvents := []harness.Event{
		harness.SessionBound{Session: session},
		harness.InteractionRequested{Request: request},
		harness.InteractionClosed{Ref: ref},
	}
	fixture.Driver.QueueTurn(TurnScript{
		Events:            expectedEvents[:2],
		Hold:              true,
		CompleteOnResolve: true,
	})
	req := ValidTurnRequest(fixture)
	req.ThreadID = fixture.ThreadID
	run, rec := beginTurn(t, fixture, req)
	if fixture.WaitReady != nil {
		fixture.WaitReady()
	}
	before := rec.snapshot()
	if len(before) < 2 {
		t.Fatalf("turn emitted %d events before resolve, want at least 2", len(before))
	}
	requested, ok := before[len(before)-1].(harness.InteractionRequested)
	if !ok || !reflect.DeepEqual(requested.Request, request) {
		t.Fatalf("last pre-resolve event = %#v, want InteractionRequested %+v", before[len(before)-1], request)
	}

	ctx := context.Background()
	if _, err := adapter.ResolveInteraction(ctx, ref, harness.InteractionResponse{}); !errors.Is(err, harness.ErrInvalidInteraction) {
		t.Fatalf("ResolveInteraction(empty response) error = %v, want ErrInvalidInteraction", err)
	}
	if _, err := adapter.ResolveInteraction(ctx, ref, harness.InteractionResponse{Question: &harness.QuestionResponse{}}); !errors.Is(err, harness.ErrInvalidInteraction) {
		t.Fatalf("ResolveInteraction(wrong response kind) error = %v, want ErrInvalidInteraction", err)
	}
	status, err := adapter.ResolveInteraction(ctx, ref, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}})
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("ResolveInteraction = %q, %v; want accepted", status, err)
	}
	completion := finishRun(t, run, rec)
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("interaction completion = %+v, want completed", completion)
	}
	if got := rec.snapshot(); !reflect.DeepEqual(got, expectedEvents) {
		t.Fatalf("interaction events = %#v, want %#v", got, expectedEvents)
	}
	status, err = adapter.ResolveInteraction(ctx, ref, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalDeny}})
	if err != nil || status != harness.ResolutionAlreadyResolved {
		t.Fatalf("idempotent ResolveInteraction = %q, %v; want already_resolved", status, err)
	}
	status, err = adapter.ResolveInteraction(ctx, harness.InteractionRef{Harness: id, ID: "missing-interaction"}, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}})
	if err != nil || status != harness.ResolutionNotFound {
		t.Fatalf("unknown ResolveInteraction = %q, %v; want not_found", status, err)
	}
	for _, bad := range []harness.InteractionRef{
		{Harness: id, ID: ""},
		{Harness: harness.ID("other-synthetic-harness"), ID: "approval-1"},
		{},
	} {
		if _, err := adapter.ResolveInteraction(ctx, bad, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}}); !errors.Is(err, harness.ErrInvalidInteraction) {
			t.Fatalf("ResolveInteraction(malformed %+v) error = %v, want ErrInvalidInteraction", bad, err)
		}
	}
}

func runOutOfBandInteractionConformance(t *testing.T, fixture Fixture) {
	t.Helper()
	adapter := fixture.Adapter
	caps := adapter.Capabilities()
	id := adapter.ID()
	kind := harness.InteractionQuestion
	if !caps.Interactions.Questions {
		kind = harness.InteractionApproval
	}
	request := harness.InteractionRequest{
		Ref:          harness.InteractionRef{Harness: id, ID: "oob-1"},
		Kind:         kind,
		WorkspaceDir: fixture.WorkspaceDir,
	}
	var response harness.InteractionResponse
	if kind == harness.InteractionQuestion {
		request.Question = &harness.QuestionRequest{
			CanCancel: true,
			Items: []harness.QuestionItem{{
				Prompt:   "Pick synthetic option",
				Options:  []harness.QuestionOption{{Number: 1, Label: "One"}},
				HasOther: true,
				Required: true,
			}},
		}
		response.Question = &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{0}, Other: "synthetic"}}}
	} else {
		request.Approval = &harness.ApprovalRequest{ToolID: "tool-oob", Headline: "Approve out-of-band?", Risk: "medium"}
		response.Approval = &harness.ApprovalResponse{Decision: harness.ApprovalDeny}
	}

	adapterCh := make(chan harness.InteractionRequest, 2)
	registryCh := make(chan harness.InteractionRequest, 2)
	unsubscribeAdapter := adapter.SubscribeInteractions(func(req harness.InteractionRequest) { adapterCh <- req })
	unsubscribeRegistry := fixture.Registry.SubscribeInteractions(func(req harness.InteractionRequest) { registryCh <- req })

	fixture.Driver.PublishInteraction(request)
	for name, ch := range map[string]<-chan harness.InteractionRequest{"adapter": adapterCh, "registry": registryCh} {
		timer := time.NewTimer(5 * time.Second)
		select {
		case got := <-ch:
			timer.Stop()
			if !reflect.DeepEqual(got, request) {
				t.Fatalf("%s out-of-band request = %+v, want %+v", name, got, request)
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %s out-of-band interaction", name)
		}
	}

	ctx := context.Background()
	status, err := adapter.ResolveInteraction(ctx, request.Ref, response)
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("out-of-band ResolveInteraction = %q, %v; want accepted", status, err)
	}
	status, err = adapter.ResolveInteraction(ctx, request.Ref, response)
	if err != nil || status != harness.ResolutionAlreadyResolved {
		t.Fatalf("out-of-band idempotent ResolveInteraction = %q, %v; want already_resolved", status, err)
	}

	unsubscribeAdapter()
	unsubscribeRegistry()
	unsubscribeAdapter()
	second := request
	second.Ref = harness.InteractionRef{Harness: id, ID: "oob-2"}
	fixture.Driver.PublishInteraction(second)
	select {
	case got := <-adapterCh:
		t.Fatalf("adapter observer received request after unsubscribe: %+v", got)
	default:
	}
	select {
	case got := <-registryCh:
		t.Fatalf("registry observer received request after unsubscribe: %+v", got)
	default:
	}
}

func conformanceNativeSessions(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	caps := adapter.Capabilities()
	ctx := context.Background()
	id := adapter.ID()

	if !caps.NativeSessions.List {
		if _, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: fixture.WorkspaceDir}); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ListNativeSessions error = %v, want ErrUnsupported", err)
		}
	} else {
		summaries, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: fixture.WorkspaceDir})
		if err != nil {
			t.Fatalf("ListNativeSessions: %v", err)
		}
		if len(summaries) == 0 {
			t.Fatal("synthetic fixture must seed at least one native session in WorkspaceDir")
		}
		seen := map[harness.SessionRef]bool{}
		for _, summary := range summaries {
			if summary.Ref.Harness != id || summary.Ref.ID == "" {
				t.Fatalf("invalid session ref %+v", summary.Ref)
			}
			if summary.WorkspaceDir != fixture.WorkspaceDir {
				t.Fatalf("summary %+v workspace %q does not match query workspace %q", summary, summary.WorkspaceDir, fixture.WorkspaceDir)
			}
			if summary.UpdatedAt.IsZero() {
				t.Fatalf("summary %+v has zero UpdatedAt", summary)
			}
			if seen[summary.Ref] {
				t.Fatalf("duplicate native session summary %+v", summary.Ref)
			}
			seen[summary.Ref] = true
		}
		future := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
		futureList, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: fixture.WorkspaceDir, Since: future})
		if err != nil {
			t.Fatalf("ListNativeSessions(future): %v", err)
		}
		if len(futureList) != 0 {
			t.Fatalf("ListNativeSessions(future) returned %d sessions, want 0", len(futureList))
		}
		otherList, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: fixture.WorkspaceDir + "-missing"})
		if err != nil {
			t.Fatalf("ListNativeSessions(other workspace): %v", err)
		}
		if len(otherList) != 0 {
			t.Fatalf("ListNativeSessions(other workspace) returned %d sessions, want 0", len(otherList))
		}

		if caps.NativeSessions.Export {
			transcript, err := adapter.ExportSession(ctx, summaries[0].Ref)
			if err != nil {
				t.Fatalf("ExportSession: %v", err)
			}
			if transcript.Ref != summaries[0].Ref {
				t.Fatalf("transcript ref = %+v, want %+v", transcript.Ref, summaries[0].Ref)
			}
			if len(transcript.Turns) == 0 {
				t.Fatal("synthetic transcript has no turns")
			}
			for _, turn := range transcript.Turns {
				for _, tool := range turn.Tools {
					if tool.ID == "" {
						t.Fatalf("transcript tool call has empty ID: %+v", tool)
					}
					if tool.Action == "" {
						t.Fatalf("transcript tool call has empty Action: %+v", tool)
					}
				}
				if turn.Usage != nil {
					if turn.Usage.InputTokens < 0 || turn.Usage.OutputTokens < 0 || turn.Usage.TotalTokens < 0 || turn.Usage.CostUSD < 0 {
						t.Fatalf("transcript usage has negative value: %+v", turn.Usage)
					}
				}
			}
			if _, err := adapter.ExportSession(ctx, harness.SessionRef{Harness: id, ID: "synthetic-missing-native-session"}); !errors.Is(err, harness.ErrSessionNotFound) {
				t.Fatalf("ExportSession(missing) error = %v, want ErrSessionNotFound", err)
			}
			for _, bad := range []harness.SessionRef{
				{Harness: id, ID: ""},
				{Harness: harness.ID("other-synthetic-harness"), ID: summaries[0].Ref.ID},
			} {
				if _, err := adapter.ExportSession(ctx, bad); !errors.Is(err, harness.ErrInvalidSession) {
					t.Fatalf("ExportSession(malformed %+v) error = %v, want ErrInvalidSession", bad, err)
				}
			}
		} else if _, err := adapter.ExportSession(ctx, summaries[0].Ref); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ExportSession without capability error = %v, want ErrUnsupported", err)
		}
	}
	if !caps.NativeSessions.Export {
		if _, err := adapter.ExportSession(ctx, harness.SessionRef{Harness: id, ID: "native-1"}); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ExportSession without capability error = %v, want ErrUnsupported", err)
		}
	}
}

func conformanceThreadRelease(t *testing.T, fixture Fixture) {
	threadID := fixture.ThreadID + "-release"
	req := ValidTurnRequest(fixture)
	req.ThreadID = threadID
	completion, _ := runTurn(t, fixture, req)
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("release setup turn outcome = %q", completion.Outcome)
	}
	fixture.Adapter.ReleaseThread(context.Background(), threadID)
	fixture.Adapter.ReleaseThread(context.Background(), "synthetic-unknown-thread")
	if !slices.Contains(fixture.Driver.ReleasedThreads(), threadID) {
		t.Fatalf("ReleaseThread did not record %q; recorded %v", threadID, fixture.Driver.ReleasedThreads())
	}
}

func conformanceUnsupportedOperations(t *testing.T, fixture Fixture) {
	adapter := fixture.Adapter
	caps := adapter.Capabilities()
	id := adapter.ID()
	ctx := context.Background()

	if !caps.Sessions.Resume {
		req := ValidTurnRequest(fixture)
		req.Session = harness.SessionIntent{
			Mode: harness.SessionResume,
			Ref:  harness.SessionRef{Harness: id, ID: "synthetic-existing-session"},
		}
		expectBeginTurnErrors(t, fixture, req, harness.ErrUnsupported)
	}
	if !caps.Sessions.Fork {
		req := ValidTurnRequest(fixture)
		req.Session = harness.SessionIntent{
			Mode: harness.SessionFork,
			Ref:  harness.SessionRef{Harness: id, ID: "synthetic-existing-session"},
		}
		expectBeginTurnErrors(t, fixture, req, harness.ErrUnsupported)
	}
	if !caps.Commands.Discovery {
		if _, err := adapter.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: fixture.WorkspaceDir}); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("DiscoverCommands error = %v, want ErrUnsupported", err)
		}
	}
	if !caps.NativeSessions.List {
		if _, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: fixture.WorkspaceDir}); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ListNativeSessions error = %v, want ErrUnsupported", err)
		}
	}
	if !caps.NativeSessions.Export {
		if _, err := adapter.ExportSession(ctx, harness.SessionRef{Harness: id, ID: "native-1"}); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ExportSession error = %v, want ErrUnsupported", err)
		}
	}
	if !caps.Interactions.Approvals {
		if _, err := adapter.ResolveInteraction(ctx, harness.InteractionRef{Harness: id, ID: "synthetic-missing-approval"}, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}}); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ResolveInteraction(approval) error = %v, want ErrUnsupported", err)
		}
	}
	if !caps.Interactions.Questions {
		if _, err := adapter.ResolveInteraction(ctx, harness.InteractionRef{Harness: id, ID: "synthetic-missing-question"}, harness.InteractionResponse{Question: &harness.QuestionResponse{Cancel: true}}); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ResolveInteraction(question) error = %v, want ErrUnsupported", err)
		}
	}
}
