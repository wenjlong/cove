package agent

import (
	"bufio"
	"context"
	"encoding/json"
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
	"cove/internal/harness/harnesstest"
)

func seedSyntheticCodexSession(t *testing.T, codexHome, workspace, sessionID, title string) string {
	t.Helper()
	sessDir := filepath.Join(codexHome, "sessions", "2026", "01", "02")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatalf("mkdir codex sessions: %v", err)
	}
	lines := []string{
		`{"type":"session_meta","payload":{"id":` + mustJSON(t, sessionID) + `,"cwd":` + mustJSON(t, workspace) + `}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"Hello synthetic"}]}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Reasoning","id":"r1","summary_text":["Synthetic reasoning"]}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"tool-1","command":["echo","synthetic"],"status":"completed","aggregated_output":"synthetic output","exit_code":0}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"a1","content":[{"type":"text","text":"Done synthetic"}]}}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15},"last_token_usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15},"model_context_window":128000}}}`,
	}
	path := filepath.Join(sessDir, "rollout-2026-01-02T03-04-05-"+sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write synthetic codex session: %v", err)
	}
	if title != "" {
		indexPath := filepath.Join(codexHome, "session_index.jsonl")
		line := `{"id":` + mustJSON(t, sessionID) + `,"thread_name":` + mustJSON(t, title) + "}\n"
		f, err := os.OpenFile(indexPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatalf("open synthetic codex index: %v", err)
		}
		if _, err := f.WriteString(line); err != nil {
			_ = f.Close()
			t.Fatalf("write synthetic codex index: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close synthetic codex index: %v", err)
		}
	}
	return path
}

func newLegacyCodexAdapter(t *testing.T, codexHome string, start func(context.Context, string, RunRequest, func(Event)) (*RunHandle, error)) *codexAdapter {
	t.Helper()
	if codexHome != "" {
		t.Setenv("CODEX_HOME", codexHome)
	}
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/codex", nil },
	}
	return newCodexHarnessAdapter(codexAdapterOptions{runtime: rt, start: start})
}

func newLegacyCodexAdapterWithOptions(t *testing.T, codexHome string, start func(context.Context, string, RunRequest, func(Event)) (*RunHandle, error), goalResearch bool) *codexAdapter {
	t.Helper()
	if codexHome != "" {
		t.Setenv("CODEX_HOME", codexHome)
	}
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/codex", nil },
	}
	return newCodexHarnessAdapter(codexAdapterOptions{runtime: rt, start: start, goalResearch: goalResearch})
}

func newCodexHarnessFixture(t *testing.T) (harnesstest.Fixture, *scriptedHarnessDriver, *codexAdapter, *HarnessRegistry) {
	t.Helper()
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	workspace := t.TempDir()
	seedSyntheticCodexSession(t, codexHome, workspace, "native-1", "Synthetic Codex session")

	driver := newScriptedHarnessDriver()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/codex", nil },
	}
	adapter := newCodexHarnessAdapter(codexAdapterOptions{
		runtime:   rt,
		synthetic: driver,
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
			{Field: harnesstest.OptionPermissionMode, LegacyID: "plan", CanonicalID: "read-only"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "ask", CanonicalID: "workspace-write"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "yolo", CanonicalID: "bypass"},
			{Field: harnesstest.OptionModel, LegacyID: "default (cli)", CanonicalID: "default"},
			{Field: harnesstest.OptionEffort, LegacyID: "extra-high", CanonicalID: "xhigh"},
			{Field: harnesstest.OptionServiceTier, LegacyID: "standard", CanonicalID: "default"},
			{Field: harnesstest.OptionContextWindow, LegacyID: "default", CanonicalID: "auto"},
		},
	}
	return fixture, driver, adapter, registry
}

func TestCodexAdapterConformance(t *testing.T) {
	fixture, driver, _, _ := newCodexHarnessFixture(t)
	harnesstest.RunConformance(t, fixture)
	if driver.publishError != nil {
		t.Fatalf("synthetic publish error: %v", driver.publishError)
	}
}

func TestCodexRegistryIdentityStatusAndCapabilities(t *testing.T) {
	reg := NewHarnessRegistry(RegistryOptions{
		DisableWSLProbe: true,
		ResolveCLI:      func(string) (string, error) { return "/synthetic/bin/codex", nil },
	})
	defer func() {
		if err := reg.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()
	adapter, err := reg.Resolve("codex")
	if err != nil {
		t.Fatalf("Resolve(codex): %v", err)
	}
	if other, err := reg.Resolve("codex cli"); err != nil || other != adapter {
		t.Fatalf("Resolve(codex cli) = %v, %v", other, err)
	}
	if other, err := reg.Resolve("Codex CLI"); err != nil || other != adapter {
		t.Fatalf("Resolve(Codex CLI) = %v, %v", other, err)
	}
	if adapter.ID() != harness.ID("codex") {
		t.Fatalf("ID = %q", adapter.ID())
	}
	if adapter.Display() != (harness.Display{Name: "Codex", Label: "Codex CLI"}) {
		t.Fatalf("Display = %+v", adapter.Display())
	}
	aliases := adapter.Aliases()
	if len(aliases) == 0 {
		t.Fatal("Aliases is empty")
	}
	seen := map[string]bool{}
	for _, alias := range aliases {
		if alias == "" || alias != strings.ToLower(alias) || alias == "codex" || seen[alias] {
			t.Fatalf("invalid alias %q in %v", alias, aliases)
		}
		seen[alias] = true
	}
	status := adapter.Status(context.Background())
	if !status.Installed || status.Path != "/synthetic/bin/codex" || status.InWSL {
		t.Fatalf("Status = %+v", status)
	}
	caps := adapter.Capabilities()
	if !caps.Sessions.Resume || !caps.Sessions.Fork || !caps.Sessions.RequireExistingResume ||
		!caps.Controls.Steer || !caps.Controls.StopTask ||
		!caps.Commands.Discovery ||
		!caps.Interactions.Approvals || !caps.Interactions.Questions || !caps.Interactions.OutOfBand ||
		!caps.NativeSessions.List || !caps.NativeSessions.Export ||
		!caps.Inputs.Images || !caps.Inputs.Files || !caps.Inputs.ExtraDirs || !caps.Inputs.MCPServers ||
		!caps.Inputs.Handoff || !caps.Inputs.Usage || !caps.Inputs.ContextWindow {
		t.Fatalf("Capabilities = %+v", caps)
	}

	missingReg := NewHarnessRegistry(RegistryOptions{
		DisableWSLProbe: true,
		ResolveCLI:      func(string) (string, error) { return "", errors.New("missing") },
	})
	defer missingReg.Close(context.Background())
	missing, err := missingReg.Resolve("codex")
	if err != nil {
		t.Fatalf("Resolve missing codex: %v", err)
	}
	if got := missing.Status(context.Background()); got.Installed || got.Path != "" || got.InWSL {
		t.Fatalf("missing Status = %+v", got)
	}
}

func TestCodexCatalogPolicyTraitsAndGoalMetadata(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	workspace := t.TempDir()
	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
		return NewRunHandle(func() {}, closedDone()), nil
	})
	catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	byID := map[harness.PermissionModeID]harness.PermissionModeOption{}
	defaults := 0
	for _, option := range catalog.PermissionModes {
		byID[option.ID] = option
		if option.Label == "" || option.LabelKey == "" || option.Description == "" || option.DescriptionKey == "" {
			t.Fatalf("incomplete permission mode %+v", option)
		}
		if option.Default {
			defaults++
			if option.ID != harness.PermissionModeID(ModeCodexApproveForMe) {
				t.Fatalf("default mode = %q, want %q", option.ID, ModeCodexApproveForMe)
			}
		}
	}
	if defaults != 1 || len(catalog.PermissionModes) != 5 {
		t.Fatalf("permission modes = %+v", catalog.PermissionModes)
	}
	if opt := byID[harness.PermissionModeID(ModeCodexReadOnly)]; !opt.ReadOnly || opt.AutoApprovesTools || opt.Danger {
		t.Fatalf("read-only mode = %+v", opt)
	}
	if opt := byID[harness.PermissionModeID(ModeCodexBypass)]; !opt.Danger || !opt.AutoApprovesTools || opt.ReadOnly {
		t.Fatalf("bypass mode = %+v", opt)
	}
	if opt := byID[harness.PermissionModeID(ModeCodexFullAccess)]; !opt.Danger || opt.AutoApprovesTools || opt.ReadOnly {
		t.Fatalf("full-access mode = %+v", opt)
	}
	if opt := byID[harness.PermissionModeID(ModeCodexApproveForMe)]; !opt.AutoApprovesTools || opt.ReadOnly || opt.Danger {
		t.Fatalf("approve-for-me mode = %+v", opt)
	}
	if opt := byID[harness.PermissionModeID(ModeCodexWorkspaceWrite)]; opt.AutoApprovesTools || opt.ReadOnly || opt.Danger {
		t.Fatalf("workspace-write mode = %+v", opt)
	}

	modelIDs := map[harness.ModelID]harness.ModelOption{}
	for _, model := range catalog.Models {
		modelIDs[model.ID] = model
		if model.ID == "" || model.Label == "" || len(model.Efforts) == 0 {
			t.Fatalf("incomplete model %+v", model)
		}
	}
	for _, want := range []harness.ModelID{"default", "gpt-5.4", "gpt-5.3-codex", "gpt-5-codex", "o3"} {
		if _, ok := modelIDs[want]; !ok {
			t.Fatalf("missing model %q in %+v", want, catalog.Models)
		}
	}
	if !hasHarnessEffort(modelIDs["default"], "xhigh") {
		t.Fatalf("default model efforts = %+v", modelIDs["default"].Efforts)
	}
	if !hasHarnessEffort(modelIDs["gpt-5.4"], "xhigh") || modelIDs["gpt-5.4"].DefaultEffort != "high" {
		t.Fatalf("gpt-5.4 = %+v", modelIDs["gpt-5.4"])
	}

	tiers := map[harness.ServiceTierID]harness.ServiceTierOption{}
	for _, tier := range catalog.ServiceTiers {
		if tier.ID == "" || tier.Label == "" {
			t.Fatalf("incomplete service tier %+v", tier)
		}
		tiers[tier.ID] = tier
	}
	for _, want := range []harness.ServiceTierID{"default", "fast", "priority"} {
		if _, ok := tiers[want]; !ok {
			t.Fatalf("missing service tier %q in %+v", want, catalog.ServiceTiers)
		}
	}
	if len(catalog.ContextWindows) != 1 || catalog.ContextWindows[0].ID != "auto" || catalog.ContextWindows[0].Label != "Auto" {
		t.Fatalf("context windows = %+v", catalog.ContextWindows)
	}
	if catalog.Goal.Command != "goal" {
		t.Fatalf("goal support = %+v", catalog.Goal)
	}
	wantControls := []harness.GoalControl{
		{Action: "status", LabelKey: "goal.status", Command: "/goal"},
		{Action: "pause", LabelKey: "goal.pause", Command: "/goal pause"},
		{Action: "resume", LabelKey: "goal.resume", Command: "/goal resume"},
		{Action: "clear", LabelKey: "goal.clear", Command: "/goal clear"},
	}
	if !reflect.DeepEqual(catalog.Goal.Controls, wantControls) {
		t.Fatalf("goal controls = %+v, want %+v", catalog.Goal.Controls, wantControls)
	}
}

func hasHarnessEffort(model harness.ModelOption, id harness.EffortID) bool {
	for _, effort := range model.Efforts {
		if effort.ID == id {
			return true
		}
	}
	return false
}

func TestCodexCatalogReadsModelsCacheAndTiers(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	cache := `{"models":[
		{"slug":"mock-model","display_name":"Mock Model","visibility":"list","priority":1,
		 "default_reasoning_level":"high",
		 "supported_reasoning_levels":[{"effort":"high"},{"effort":"low"},{"effort":"xhigh"}],
		 "additional_speed_tiers":["fast","ultrafast"]}
	]}`
	if err := os.WriteFile(filepath.Join(codexHome, "models_cache.json"), []byte(cache), 0o644); err != nil {
		t.Fatalf("write models cache: %v", err)
	}
	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
		return NewRunHandle(func() {}, closedDone()), nil
	})
	catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(catalog.Models) != 2 || catalog.Models[0].ID != "default" || catalog.Models[1].ID != "mock-model" {
		t.Fatalf("models = %+v", catalog.Models)
	}
	if catalog.Models[1].Label != "Mock Model" || catalog.Models[1].DefaultEffort != "high" || !hasHarnessEffort(catalog.Models[1], "xhigh") {
		t.Fatalf("mock model = %+v", catalog.Models[1])
	}
	tiers := map[harness.ServiceTierID]string{}
	for _, tier := range catalog.ServiceTiers {
		tiers[tier.ID] = tier.Label
	}
	for _, want := range []harness.ServiceTierID{"default", "fast", "priority", "ultrafast"} {
		if _, ok := tiers[want]; !ok {
			t.Fatalf("missing tier %q in %+v", want, catalog.ServiceTiers)
		}
	}

	var captured RunRequest
	rt := &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/codex", nil }}
	capture := newCodexHarnessAdapter(codexAdapterOptions{
		runtime: rt,
		start: func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
			captured = req
			return NewRunHandle(func() {}, closedDone()), nil
		},
	})
	run, err := capture.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: t.TempDir(), Prompt: "use cache model",
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		Model:          "mock-model",
		Effort:         "extra-high",
		PermissionMode: "plan",
		ServiceTier:    "priority-mode",
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	<-run.Done()
	if captured.Model != "mock-model" || captured.Effort != "xhigh" || captured.Mode != ModeCodexReadOnly || captured.ServiceTier != "priority" {
		t.Fatalf("captured legacy req = %+v", captured)
	}
}

func TestCodexLegacyRequestMappingAttachmentsAndOptions(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	workspace := t.TempDir()
	var captured RunRequest
	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, binPath string, req RunRequest, _ func(Event)) (*RunHandle, error) {
		if binPath != "/synthetic/bin/codex" {
			t.Fatalf("binPath = %q", binPath)
		}
		captured = req
		return NewRunHandle(func() {}, closedDone()), nil
	})
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		ThreadID:       "codex-thread",
		WorkspaceDir:   workspace,
		Prompt:         "hello codex",
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		Model:          "default (cli)",
		Effort:         "extra-high",
		PermissionMode: "accept-edits",
		ServiceTier:    "standard",
		ContextWindow:  "default",
		AddDirs:        []string{"/synthetic/extra"},
		MCPServers:     []harness.MCPServer{{"name": "synthetic", "command": "mock"}},
		Attachments: []harness.Attachment{
			{Kind: harness.AttachmentImage, Path: "/synthetic/image.png", Name: "image.png", MIMEType: "image/png"},
			{Kind: harness.AttachmentFile, Path: "/synthetic/file.txt", Name: "file.txt", MIMEType: "text/plain"},
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	<-run.Done()
	if captured.Provider != ProviderCodex || captured.WorktreePath != workspace || captured.ThreadID != "codex-thread" {
		t.Fatalf("legacy req identity = %+v", captured)
	}
	if !captured.MonitorTasks || captured.Model != "" || captured.Effort != "xhigh" || captured.Mode != ModeCodexWorkspaceWrite ||
		captured.ServiceTier != "default" || captured.ContextWindow != "auto" {
		t.Fatalf("legacy req options = %+v", captured)
	}
	if !reflect.DeepEqual(captured.AddDirs, []string{"/synthetic/extra"}) || len(captured.MCPServers) != 1 || captured.MCPServers[0]["name"] != "synthetic" {
		t.Fatalf("legacy req inputs = %+v", captured)
	}
	if !reflect.DeepEqual(captured.Images, []string{"/synthetic/image.png"}) || !reflect.DeepEqual(captured.Files, []string{"/synthetic/file.txt"}) {
		t.Fatalf("legacy req attachments = %+v", captured)
	}
	if !strings.Contains(captured.Prompt, "hello codex") ||
		!strings.Contains(captured.Prompt, "[Attached image: /synthetic/image.png]") ||
		!strings.Contains(captured.Prompt, "[Attached file: /synthetic/file.txt]") {
		t.Fatalf("legacy req prompt = %q", captured.Prompt)
	}

	// Invalid options are rejected synchronously by the adapter contract.
	for name, mutate := range map[string]func(*harness.TurnRequest){
		"model":      func(r *harness.TurnRequest) { r.Model = "bogus-model" },
		"effort":     func(r *harness.TurnRequest) { r.Effort = "bogus-effort" },
		"mode":       func(r *harness.TurnRequest) { r.PermissionMode = "bogus-mode" },
		"tier":       func(r *harness.TurnRequest) { r.ServiceTier = "bogus-tier" },
		"window":     func(r *harness.TurnRequest) { r.ContextWindow = "bogus-window" },
		"attachment": func(r *harness.TurnRequest) { r.Attachments = []harness.Attachment{{Kind: "bogus"}} },
	} {
		req := harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "x",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}
		mutate(&req)
		if run, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {}); run != nil || !errors.Is(err, harness.ErrInvalidOption) {
			t.Fatalf("%s invalid option = %v, %v; want ErrInvalidOption", name, run, err)
		}
	}
}

func TestCodexCommandsAndSlashResolution(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	workspace := t.TempDir()
	var (
		mu       sync.Mutex
		captured []RunRequest
	)
	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		if req.Prompt == "/compact" {
			onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{{Name: "skill:review-code", Description: "Review helper"}}})
		}
		return NewRunHandle(func() {}, closedDone()), nil
	})
	initial, err := adapter.DiscoverCommands(context.Background(), harness.CommandScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("DiscoverCommands: %v", err)
	}
	if !hasHarnessCommand(initial, "/", "goal", "goal") ||
		!hasHarnessCommand(initial, "/", "compact", "compact") ||
		!hasHarnessCommand(initial, "/", "review", "review") {
		t.Fatalf("initial commands = %+v", initial)
	}

	for _, prompt := range []string{"/review focus on tests", "/compact", "/goal pause", "/goal ship it"} {
		var events []harness.Event
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: prompt,
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) { events = append(events, ev) })
		if err != nil {
			t.Fatalf("BeginTurn(%q): %v", prompt, err)
		}
		<-run.Done()
		mu.Lock()
		got := captured[len(captured)-1]
		mu.Unlock()
		if got.Prompt != prompt {
			t.Fatalf("slash prompt %q rewritten to %q", prompt, got.Prompt)
		}
		if prompt == "/compact" {
			changed, ok := events[0].(harness.CommandsChanged)
			if !ok {
				t.Fatalf("commands event = %#v", events[0])
			}
			if !hasHarnessCommand(changed.Commands, "/", "goal", "goal") ||
				!hasHarnessCommand(changed.Commands, "/", "skill:review-code", "") ||
				!hasHarnessCommand(changed.Commands, "/", "compact", "compact") ||
				!hasHarnessCommand(changed.Commands, "/", "review", "review") {
				t.Fatalf("augmented commands = %+v", changed.Commands)
			}
		}
	}
	cached, err := adapter.DiscoverCommands(context.Background(), harness.CommandScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("DiscoverCommands cached: %v", err)
	}
	if !hasHarnessCommand(cached, "/", "skill:review-code", "") || !hasHarnessCommand(cached, "/", "goal", "goal") {
		t.Fatalf("cached commands = %+v", cached)
	}
}

func TestCodexStrictResumeFailureNeverStartsFresh(t *testing.T) {
	codexHome := t.TempDir()
	workspace := t.TempDir()
	seedSyntheticCodexSession(t, codexHome, workspace, "known-session", "Known session")

	var startCalls atomic.Int32
	var mu sync.Mutex
	var captured RunRequest
	adapter := newLegacyCodexAdapter(t, codexHome, func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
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
			WorkspaceDir: workspace, Prompt: "hello",
			Session: harness.SessionIntent{
				Mode:            harness.SessionResume,
				Ref:             harness.SessionRef{Harness: "codex", ID: "missing-session"},
				RequireExisting: true,
			},
		}},
		{"fork", harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "hello",
			Session: harness.SessionIntent{
				Mode:            harness.SessionFork,
				Ref:             harness.SessionRef{Harness: "codex", ID: "missing-session"},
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

	for _, mode := range []harness.SessionMode{harness.SessionResume, harness.SessionFork} {
		run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
			ThreadID: "strict-thread", WorkspaceDir: workspace, Prompt: "resume",
			Session: harness.SessionIntent{
				Mode:            mode,
				Ref:             harness.SessionRef{Harness: "codex", ID: "known-session"},
				RequireExisting: true,
			},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("BeginTurn(%s known session): %v", mode, err)
		}
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("%s completion = %+v", mode, completion)
		}
		mu.Lock()
		got := captured
		mu.Unlock()
		if got.SessionID != "known-session" || !got.RequireResume || got.Provider != ProviderCodex {
			t.Fatalf("%s legacy req = %+v", mode, got)
		}
		if (mode == harness.SessionFork) != got.ForkSession {
			t.Fatalf("%s ForkSession = %v", mode, got.ForkSession)
		}
	}

	run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "resume unchecked",
		Session: harness.SessionIntent{
			Mode: harness.SessionResume,
			Ref:  harness.SessionRef{Harness: "codex", ID: "not-on-disk"},
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("non-strict resume: %v", err)
	}
	<-run.Done()
	mu.Lock()
	got := captured
	mu.Unlock()
	if got.SessionID != "not-on-disk" || got.ForkSession || got.RequireResume {
		t.Fatalf("non-strict resume legacy req = %+v", got)
	}

	for _, tc := range []struct {
		name string
		s    harness.SessionIntent
	}{
		{"wrong_harness", harness.SessionIntent{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "claude", ID: "known-session"}}},
		{"empty_id", harness.SessionIntent{Mode: harness.SessionFork, Ref: harness.SessionRef{Harness: "codex"}}},
		{"bad_mode", harness.SessionIntent{Mode: "bogus"}},
	} {
		if _, err := adapter.BeginTurn(ctx, harness.TurnRequest{WorkspaceDir: workspace, Prompt: "x", Session: tc.s}, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("%s error = %v, want ErrInvalidSession", tc.name, err)
		}
	}

	learned := newLegacyCodexAdapter(t, codexHome, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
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
			Ref:             harness.SessionRef{Harness: "codex", ID: "learned-session"},
			RequireExisting: true,
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("resume learned session: %v", err)
	}
	<-second.Done()
}

func TestCodexStrictResumeAndForkRuntimeFailureNeverStartsFresh(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	t.Run("resume", func(t *testing.T) {
		codexHome := t.TempDir()
		t.Setenv("CODEX_HOME", codexHome)
		t.Setenv("COVE_TEST_CODEX_APPSERVER", "1")
		t.Setenv("COVE_TEST_CODEX_ASYNC", "0")
		t.Setenv("COVE_TEST_CODEX_TURN_FAILURE", "0")
		workspace := t.TempDir()
		seedSyntheticCodexSession(t, codexHome, workspace, "mock-missing", "Existing file")
		adapter := codexAdapterWithAppServerArgs(t, exe, "-test.run=^TestHelperCodexAppServer$")
		events, completion := runCodexAdapterTurn(t, adapter, harness.TurnRequest{
			ThreadID: "strict-runtime-resume", WorkspaceDir: workspace, Prompt: "continue",
			Session: harness.SessionIntent{
				Mode:            harness.SessionResume,
				Ref:             harness.SessionRef{Harness: "codex", ID: "mock-missing"},
				RequireExisting: true,
			},
		})
		if completion.Outcome != harness.OutcomeFailed || !strings.Contains(completion.Err, "could not resume imported session") {
			t.Fatalf("completion = %+v", completion)
		}
		for _, ev := range events {
			if bound, ok := ev.(harness.SessionBound); ok {
				t.Fatalf("strict resume started a fresh session: %+v", bound.Session)
			}
		}
	})

	t.Run("fork", func(t *testing.T) {
		codexHome := t.TempDir()
		t.Setenv("CODEX_HOME", codexHome)
		t.Setenv("COVE_TEST_CODEX_FORK_FAIL", "1")
		workspace := t.TempDir()
		seedSyntheticCodexSession(t, codexHome, workspace, "seed-fork", "Existing fork")
		adapter := codexAdapterWithAppServerArgs(t, exe, "-test.run=^TestHelperCodexHarnessForkFailure$")
		events, completion := runCodexAdapterTurn(t, adapter, harness.TurnRequest{
			ThreadID: "strict-runtime-fork", WorkspaceDir: workspace, Prompt: "fork",
			Session: harness.SessionIntent{
				Mode:            harness.SessionFork,
				Ref:             harness.SessionRef{Harness: "codex", ID: "seed-fork"},
				RequireExisting: true,
			},
		})
		if completion.Outcome != harness.OutcomeFailed || !strings.Contains(completion.Err, "could not fork imported session") {
			t.Fatalf("completion = %+v", completion)
		}
		for _, ev := range events {
			if bound, ok := ev.(harness.SessionBound); ok {
				t.Fatalf("strict fork started a fresh session: %+v", bound.Session)
			}
		}
	})
}

func codexAdapterWithAppServerArgs(t *testing.T, exe, testRunArg string) *codexAdapter {
	t.Helper()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return exe, nil },
	}
	return newCodexHarnessAdapter(codexAdapterOptions{
		runtime: rt,
		start: func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startCodexAppServerWithArgs(ctx, binPath, []string{testRunArg}, req, onEvent)
		},
	})
}

func runCodexAdapterTurn(t *testing.T, adapter *codexAdapter, req harness.TurnRequest) ([]harness.Event, harness.Completion) {
	t.Helper()
	rec := &serializedEventRecorder{}
	run, err := adapter.BeginTurn(context.Background(), req, rec.emit)
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	done := run.Done()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	var completion harness.Completion
	select {
	case completion = <-done:
	case <-timer.C:
		run.Cancel()
		t.Fatal("timed out waiting for Codex adapter turn")
	}
	drain := true
	for drain {
		select {
		case _, ok := <-done:
			if !ok {
				drain = false
			}
		default:
			drain = false
		}
	}
	return rec.snapshot(), completion
}

func TestHelperCodexHarnessForkFailure(t *testing.T) {
	if os.Getenv("COVE_TEST_CODEX_FORK_FAIL") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	write := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg codexRPCMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "initialized":
		case "thread/fork":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "mock fork missing thread"}})
		case "thread/start":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"thread": map[string]any{"id": "fresh-fork-session"}}})
		case "skills/list":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"data": []any{}}})
		case "turn/start":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32000, "message": "unexpected fresh turn"}})
		default:
			if len(msg.ID) > 0 && string(msg.ID) != "null" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "unsupported"}})
			}
		}
	}
}

func TestCodexLegacyEventMapping(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	workspace := t.TempDir()
	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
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
		onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{{Name: "skill:mock", Description: "Mock skill"}}})
		onEvent(Event{Kind: EventSessionConfig, SessionID: "sess-map", SessionConfig: &SessionConfig{
			Modes:         []PermissionOption{{ID: ModeCodexReadOnly, Label: "Read Only", LabelKey: "perm.codex.readOnly", Danger: false}},
			Mode:          ModeCodexReadOnly,
			ServiceTiers:  []ServiceTier{{ID: "priority", Name: "Priority"}},
			CurrentTier:   "priority",
			ContextWindow: &ContextWindowConfig{Current: "auto", Choices: []ContextWindowChoice{{Value: "auto", Label: "Auto"}}},
		}})
		onEvent(Event{Kind: EventBackgroundTasks, Tasks: []BackgroundTask{{ID: "task-1", ToolID: "tool-1", Label: "watch"}}})
		onEvent(Event{Kind: EventGoal, SessionID: "sess-map", Goal: &Goal{Objective: "Ship", Status: "active"}})
		onEvent(Event{Kind: EventGoalFallback, Text: "/goal"})
		onEvent(Event{Kind: EventSuggestions, Suggestions: []string{"next"}})
		onEvent(Event{Kind: EventLog, Text: "log line"})
		onEvent(Event{Kind: EventTurnCompleted})
		onEvent(Event{Kind: EventDone})
		return NewRunHandle(func() {}, doneChanClosed()), nil
	})
	rec := &serializedEventRecorder{}
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		ThreadID: "map-thread", WorkspaceDir: workspace, Prompt: "map",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, rec.emit)
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	completion := <-run.Done()
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}
	if rec.overlap {
		t.Fatal("emit was invoked concurrently")
	}
	events := rec.snapshot()
	mapSess := harness.SessionRef{Harness: "codex", ID: "sess-map"}
	otherSess := harness.SessionRef{Harness: "codex", ID: "other-sess"}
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
			{Name: "skill:mock", Description: "Mock skill", Trigger: "/"},
			{Name: "compact", Trigger: "/", Builtin: "compact"},
			{Name: "review", Trigger: "/", Builtin: "review"},
		}},
		harness.SessionConfigChanged{
			Session:               mapSess,
			PermissionModes:       []harness.PermissionModeOption{{ID: harness.PermissionModeID(ModeCodexReadOnly), LabelKey: "perm.codex.readOnly", Label: "Read Only"}},
			CurrentPermissionMode: harness.PermissionModeID(ModeCodexReadOnly),
			ServiceTiers:          []harness.ServiceTierOption{{ID: "priority", Label: "Priority"}},
			CurrentServiceTier:    "priority",
			ContextWindow:         &harness.ContextWindowOption{ID: "auto", Label: "Auto"},
		},
		harness.BackgroundTasksChanged{Session: &mapSess, Tasks: []harness.BackgroundTask{{ID: "task-1", ToolID: "tool-1", Label: "watch"}}},
		harness.GoalChanged{Session: &mapSess, Goal: &harness.Goal{Objective: "Ship", Status: "active"}},
		harness.GoalUnsupported{Command: "/goal"},
		harness.SuggestionsUpdated{Suggestions: []string{"next"}},
		harness.LogEntry{Name: "codex", Level: "info", Text: "log line"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("mapped events mismatch:\ngot  %#v\nwant %#v", events, want)
	}
}

func TestCodexInTurnApprovalQuestionAndAsyncInteractions(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	workspace := t.TempDir()

	t.Run("approval", func(t *testing.T) {
		decisions := make(chan ApprovalDecision, 1)
		var resolveCalls atomic.Int32
		done := make(chan struct{})
		var cancelOnce sync.Once
		adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{
				Kind: EventApproval, ApprovalID: "ap-1", ToolID: "tool-1",
				ApprovalHeadline: "Run ls", ApprovalRisk: "high", ApprovalNote: "note",
				ApprovalParams:  []ApprovalParam{{Key: "Command", Value: "ls"}},
				ApprovalOptions: []ApprovalDecision{ApprovalDeny, ApprovalAllowOnce, ApprovalAllowAlways},
			})
			h := NewInteractiveRunHandle(func() { cancelOnce.Do(func() { close(done) }) }, done, func(id string, decision ApprovalDecision) bool {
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
		req := events[0].(harness.InteractionRequested).Request
		if req.Ref.Harness != "codex" || req.Ref.ID == "" || req.Ref.ID == "ap-1" ||
			req.Kind != harness.InteractionApproval || req.ThreadID != "ap-thread" || req.WorkspaceDir != workspace {
			t.Fatalf("approval request = %+v", req)
		}
		if req.Approval == nil || req.Approval.ToolID != "tool-1" || req.Approval.Headline != "Run ls" ||
			req.Approval.Risk != "high" || req.Approval.Note != "note" ||
			!reflect.DeepEqual(req.Approval.Options, []harness.ApprovalDecision{harness.ApprovalDeny, harness.ApprovalAllowOnce, harness.ApprovalAllowAlways}) {
			t.Fatalf("approval payload = %+v", req.Approval)
		}
		ctx := context.Background()
		if _, err := adapter.ResolveInteraction(ctx, req.Ref, harness.InteractionResponse{}); !errors.Is(err, harness.ErrInvalidInteraction) {
			t.Fatalf("empty response error = %v", err)
		}
		if _, err := adapter.ResolveInteraction(ctx, req.Ref, harness.InteractionResponse{Question: &harness.QuestionResponse{Cancel: true}}); !errors.Is(err, harness.ErrInvalidInteraction) {
			t.Fatalf("wrong response kind error = %v", err)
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
		status, err = adapter.ResolveInteraction(ctx, harness.InteractionRef{Harness: "codex", ID: "missing"}, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}})
		if err != nil || status != harness.ResolutionNotFound {
			t.Fatalf("missing resolve = %q, %v", status, err)
		}
		for _, bad := range []harness.InteractionRef{{Harness: "claude", ID: "x"}, {Harness: "codex"}, {}} {
			if _, err := adapter.ResolveInteraction(ctx, bad, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}}); !errors.Is(err, harness.ErrInvalidInteraction) {
				t.Fatalf("malformed ref %+v error = %v", bad, err)
			}
		}
		run.Cancel()
		<-run.Done()
	})

	t.Run("question", func(t *testing.T) {
		responder := newRecordingQuestionResponder()
		done := make(chan struct{})
		var cancelOnce sync.Once
		adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{
				Kind: EventQuestions, QuestionID: "q-1", QuestionRequest: responder,
				Questions: []QuestionItem{{
					Prompt: "Pick", Options: []QuestionOption{{Number: 1, Label: "One"}, {Number: 2, Label: "Two"}},
					HasOther: true, Required: true,
				}},
			})
			return NewRunHandle(func() { cancelOnce.Do(func() { close(done) }) }, done), nil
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
		req := events[0].(harness.InteractionRequested).Request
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
		run.Cancel()
		<-run.Done()
	})

	t.Run("async_follow_up", func(t *testing.T) {
		done := make(chan struct{})
		var cancelOnce sync.Once
		adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{
				Kind: EventQuestions, AsyncQuestionID: "ask-shape",
				Text: "Shape?\n- Circle\n- Square",
				Questions: []QuestionItem{{
					Prompt:  "Shape?",
					Options: []QuestionOption{{Number: 1, Label: "Circle"}, {Number: 2, Label: "Square"}},
				}},
			})
			return NewRunHandle(func() { cancelOnce.Do(func() { close(done) }) }, done), nil
		})
		rec := &serializedEventRecorder{}
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "ask async",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, rec.emit)
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		events := rec.snapshot()
		if len(events) != 1 {
			t.Fatalf("initial async events = %#v", events)
		}
		req := events[0].(harness.InteractionRequested).Request
		if req.Kind != harness.InteractionQuestion || req.Question == nil || !req.Question.Async ||
			!req.Question.CanCancel || len(req.Question.Items) != 1 || req.Question.Items[0].Prompt != "Shape?" {
			t.Fatalf("async question request = %+v", req)
		}
		status, err := adapter.ResolveInteraction(context.Background(), req.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{1}}}},
		})
		if err != nil || status != harness.ResolutionAccepted {
			t.Fatalf("resolve async question = %q, %v", status, err)
		}
		status, err = adapter.ResolveInteraction(context.Background(), req.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Other: "rounded"}}},
		})
		if err != nil || status != harness.ResolutionAlreadyResolved {
			t.Fatalf("idempotent async question resolve = %q, %v", status, err)
		}
		events = rec.snapshot()
		if len(events) != 2 || events[1] != (harness.InteractionClosed{Ref: req.Ref}) {
			t.Fatalf("events after async question resolve = %#v", events)
		}
		run.Cancel()
		<-run.Done()
	})
}

func TestCodexLegacyCancelSteerStopTask(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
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
	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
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
	if run.Steer("after", nil) || run.StopTask("task-1") {
		t.Fatal("controls succeeded after Done")
	}
	run.Cancel()
	if cancelCalls.Load() != 1 {
		t.Fatalf("late Cancel invoked handle again")
	}
}

func TestCodexOutOfBandHookApproval(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	var adapter *codexAdapter
	server, err := StartHookServer("0", func(ev HookEvent) {
		if adapter != nil {
			adapter.HandleHookEvent(ev)
		}
	})
	if err != nil {
		t.Fatalf("StartHookServer: %v", err)
	}
	defer func() { _ = server.Close() }()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/codex", nil },
		hook:       &hookTransport{server: server},
	}
	adapter = newCodexHarnessAdapter(codexAdapterOptions{runtime: rt})
	hookURL := server.ThreadURL("hook-thread")
	requests := make(chan harness.InteractionRequest, 2)
	unsubscribe := adapter.SubscribeInteractions(func(req harness.InteractionRequest) { requests <- req })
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
	if request.Ref.Harness != "codex" || request.Ref.ID == "" || request.Kind != harness.InteractionApproval ||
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

func TestCodexHandoffMaterialization(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	workspace := t.TempDir()
	var (
		mu       sync.Mutex
		captured RunRequest
	)
	done := make(chan struct{})
	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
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
	if legacy.HandoffSnapshot != "" || len(legacy.Files) == 0 {
		t.Fatalf("handoff was not materialized: %+v", legacy)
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

func TestCodexGoalSnapshotsAndResearch(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	workspace := t.TempDir()
	var (
		mu       sync.Mutex
		captured []RunRequest
	)
	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		switch req.Prompt {
		case "start":
			onEvent(Event{Kind: EventSession, SessionID: "goal-session"})
			onEvent(Event{Kind: EventGoal, SessionID: "goal-session", Goal: &Goal{Objective: "Ship it", Status: "active", Checks: 1}})
		case "clear":
			onEvent(Event{Kind: EventSession, SessionID: "goal-session"})
			onEvent(Event{Kind: EventGoal, SessionID: "goal-session", Goal: nil})
		}
		return NewRunHandle(func() {}, closedDone()), nil
	})
	ctx := context.Background()
	first, err := adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "start",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("first turn: %v", err)
	}
	<-first.Done()

	for _, mode := range []harness.SessionMode{harness.SessionResume, harness.SessionFork} {
		run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "continue",
			Session: harness.SessionIntent{
				Mode: mode, Ref: harness.SessionRef{Harness: "codex", ID: "goal-session"},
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

	clearRun, err := adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "clear",
		Session: harness.SessionIntent{
			Mode: harness.SessionResume,
			Ref:  harness.SessionRef{Harness: "codex", ID: "goal-session"},
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("clear turn: %v", err)
	}
	<-clearRun.Done()
	afterClear, err := adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "after clear",
		Session: harness.SessionIntent{
			Mode: harness.SessionResume,
			Ref:  harness.SessionRef{Harness: "codex", ID: "goal-session"},
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("after clear turn: %v", err)
	}
	<-afterClear.Done()
	mu.Lock()
	last := captured[len(captured)-1]
	mu.Unlock()
	if last.SessionGoal != nil {
		t.Fatalf("cleared goal still attached: %+v", last.SessionGoal)
	}

	// Goal RPC failures surface through GoalChanged.Err without losing session scope.
	errAdapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
		onEvent(Event{Kind: EventGoal, SessionID: "goal-session", Err: "method not found"})
		onEvent(Event{Kind: EventGoalFallback, Text: "/goal"})
		return NewRunHandle(func() {}, closedDone()), nil
	})
	var goalEvents []harness.Event
	goalRun, err := errAdapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "/goal", Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(ev harness.Event) { goalEvents = append(goalEvents, ev) })
	if err != nil {
		t.Fatalf("goal error turn: %v", err)
	}
	<-goalRun.Done()
	ref := harness.SessionRef{Harness: "codex", ID: "goal-session"}
	wantGoalEvents := []harness.Event{
		harness.GoalChanged{Session: &ref, Err: "method not found"},
		harness.GoalUnsupported{Command: "/goal"},
	}
	if !reflect.DeepEqual(goalEvents, wantGoalEvents) {
		t.Fatalf("goal error events = %#v, want %#v", goalEvents, wantGoalEvents)
	}

	// Goal research maps to the legacy one-way exec path through the adapter option.
	var researchReq RunRequest
	research := newLegacyCodexAdapterWithOptions(t, "", func(_ context.Context, _ string, req RunRequest, _ func(Event)) (*RunHandle, error) {
		researchReq = req
		return NewRunHandle(func() {}, closedDone()), nil
	}, true)
	researchRun, err := research.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "research this", Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("research turn: %v", err)
	}
	<-researchRun.Done()
	if !researchReq.GoalResearch {
		t.Fatalf("goal research legacy req = %+v", researchReq)
	}
	args := strings.Join(buildCodexArgs(researchReq), " ")
	if !strings.Contains(args, "--ignore-user-config") || !strings.Contains(args, "--ephemeral") {
		t.Fatalf("goal research args = %q", args)
	}
}

func TestCodexNativeSessionListAndExport(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	workspaceA := t.TempDir()
	workspaceB := t.TempDir()
	seedSyntheticCodexSession(t, codexHome, workspaceA, "session-a", "Session A")
	seedSyntheticCodexSession(t, codexHome, workspaceB, "session-b", "Session B")
	// Child rollouts must not appear as independent imported sessions.
	childDir := filepath.Join(codexHome, "sessions", "2026", "01", "03")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatalf("mkdir child dir: %v", err)
	}
	child := `{"type":"session_meta","payload":{"id":"child-1","parent_thread_id":"session-a","cwd":` + mustJSON(t, workspaceA) + `}}` + "\n" +
		`{"type":"event_msg","payload":{"type":"user_message","message":"Child prompt"}}` + "\n"
	if err := os.WriteFile(filepath.Join(childDir, "rollout-child-child-1.jsonl"), []byte(child), 0o644); err != nil {
		t.Fatalf("write child session: %v", err)
	}

	adapter := newLegacyCodexAdapter(t, "", func(_ context.Context, _ string, _ RunRequest, _ func(Event)) (*RunHandle, error) {
		return NewRunHandle(func() {}, closedDone()), nil
	})
	ctx := context.Background()
	list, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: workspaceA})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListNativeSessions(A) = %+v, %v", list, err)
	}
	summary := list[0]
	if summary.Ref != (harness.SessionRef{Harness: "codex", ID: "session-a"}) ||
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
	if assistant.Usage == nil || assistant.Usage.InputTokens != 10 || assistant.Usage.OutputTokens != 5 ||
		assistant.Usage.TotalTokens != 15 || assistant.Usage.ContextWindow != 128000 {
		t.Fatalf("assistant usage = %+v", assistant.Usage)
	}
	if _, err := adapter.ExportSession(ctx, harness.SessionRef{Harness: "codex", ID: "missing"}); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("missing export error = %v", err)
	}
	for _, bad := range []harness.SessionRef{
		{Harness: "codex"},
		{Harness: "claude", ID: "session-a"},
		{Harness: "codex", ID: "bad/id"},
	} {
		if _, err := adapter.ExportSession(ctx, bad); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("malformed export %+v error = %v", bad, err)
		}
	}
}

func TestCodexAdapterWrapsRealAppServerProtocol(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("COVE_TEST_CODEX_APPSERVER", "1")
	t.Setenv("COVE_TEST_CODEX_ASYNC", "0")
	t.Setenv("COVE_TEST_CODEX_TURN_FAILURE", "0")
	workspace := t.TempDir()
	adapter := codexAdapterWithAppServerArgs(t, exe, "-test.run=^TestHelperCodexAppServer$")

	eventCh := make(chan harness.Event, 128)
	rec := &serializedEventRecorder{}
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		ThreadID:       "appserver-thread",
		WorkspaceDir:   workspace,
		Prompt:         "Refactor auth",
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		PermissionMode: "workspace-write",
	}, func(ev harness.Event) {
		rec.emit(ev)
		eventCh <- ev
	})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}

	var (
		gotText     strings.Builder
		gotUsage    *harness.Usage
		gotPlan     int
		approvalRef harness.InteractionRef
		questionRef harness.InteractionRef
		steered     bool
	)
	handleEvent := func(ev harness.Event) {
		switch e := ev.(type) {
		case harness.TextDelta:
			gotText.WriteString(e.Text)
		case harness.UsageUpdated:
			usage := e.Usage
			gotUsage = &usage
		case harness.PlanUpdated:
			gotPlan = len(e.Steps)
		case harness.InteractionRequested:
			ctx := context.Background()
			switch e.Request.Kind {
			case harness.InteractionApproval:
				approvalRef = e.Request.Ref
				if !steered {
					steered = run.Steer("Keep backwards compatibility", nil)
				}
				status, err := adapter.ResolveInteraction(ctx, e.Request.Ref, harness.InteractionResponse{
					Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowAlways},
				})
				if err != nil || status != harness.ResolutionAccepted {
					t.Errorf("resolve app-server approval = %q, %v", status, err)
				}
			case harness.InteractionQuestion:
				questionRef = e.Request.Ref
				status, err := adapter.ResolveInteraction(ctx, e.Request.Ref, harness.InteractionResponse{
					Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{1}}}},
				})
				if err != nil || status != harness.ResolutionAccepted {
					t.Errorf("resolve app-server question = %q, %v", status, err)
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
			t.Fatal("timed out waiting for Codex app-server adapter turn")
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
	if got := gotText.String(); !strings.Contains(got, "perm=acceptForSession db=Postgres steer=Keep backwards compatibility") {
		t.Fatalf("assistant text = %q", got)
	}
	if !steered {
		t.Fatal("adapter Steer did not reach Codex app-server")
	}
	if gotUsage == nil || gotUsage.TotalTokens != 3500 || gotUsage.ContextUsed != 1200 || gotUsage.ContextWindow != 272000 {
		t.Fatalf("usage = %+v", gotUsage)
	}
	if gotPlan != 2 {
		t.Fatalf("plan steps = %d", gotPlan)
	}
	if approvalRef.ID == "" || questionRef.ID == "" {
		t.Fatalf("interaction refs approval=%+v question=%+v", approvalRef, questionRef)
	}
	if status, err := adapter.ResolveInteraction(context.Background(), approvalRef, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
	}); err != nil || status != harness.ResolutionAlreadyResolved {
		t.Fatalf("idempotent app-server approval = %q, %v", status, err)
	}
	if status, err := adapter.ResolveInteraction(context.Background(), questionRef, harness.InteractionResponse{
		Question: &harness.QuestionResponse{Cancel: true},
	}); err != nil || status != harness.ResolutionAlreadyResolved {
		t.Fatalf("idempotent app-server question = %q, %v", status, err)
	}
}

func TestCodexImportedResumeFailure(t *testing.T) {
	t.Setenv("COVE_TEST_CODEX_APPSERVER", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	failures := make(chan string, 4)
	h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperCodexAppServer$"}, RunRequest{Provider: ProviderCodex, WorktreePath: t.TempDir(), SessionID: "mock-missing", RequireResume: true}, func(ev Event) {
		if ev.Kind == EventSession {
			t.Error("started an unrelated session")
		}
		if ev.Kind == EventError {
			failures <- ev.Err
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	select {
	case failure := <-failures:
		if !strings.Contains(failure, "resume") {
			t.Fatal(failure)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing resume error")
	}
}
