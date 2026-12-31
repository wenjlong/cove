package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

type specializedAdapterCtor struct {
	provider   Provider
	newAdapter func(specializedAdapterOptions) harness.Adapter
}

var specializedAdapterCtors = []specializedAdapterCtor{
	{ProviderMiMoCode, func(o specializedAdapterOptions) harness.Adapter { return newMiMoCodeHarnessAdapter(o) }},
	{ProviderKimi, func(o specializedAdapterOptions) harness.Adapter { return newKimiHarnessAdapter(o) }},
	{ProviderDSH, func(o specializedAdapterOptions) harness.Adapter { return newDSHHarnessAdapter(o) }},
	{ProviderDroid, func(o specializedAdapterOptions) harness.Adapter { return newDroidHarnessAdapter(o) }},
}

func specializedNewAdapterForTest(t *testing.T, provider Provider, opts specializedAdapterOptions) harness.Adapter {
	t.Helper()
	switch provider {
	case ProviderMiMoCode:
		return newMiMoCodeHarnessAdapter(opts)
	case ProviderKimi:
		return newKimiHarnessAdapter(opts)
	case ProviderDSH:
		return newDSHHarnessAdapter(opts)
	case ProviderDroid:
		return newDroidHarnessAdapter(opts)
	}
	t.Fatalf("unexpected provider %q", provider)
	return nil
}

func waitSpecializedRunDone(t *testing.T, run harness.Run) harness.Completion {
	t.Helper()
	select {
	case completion := <-run.Done():
		return completion
	case <-time.After(5 * time.Second):
		run.Cancel()
		t.Fatal("timed out waiting for adapter completion")
		return harness.Completion{}
	}
}

func TestSpecializedAdaptersRegistryAndCapabilities(t *testing.T) {
	reg := NewHarnessRegistry(RegistryOptions{DisableWSLProbe: true})
	defer func() { _ = reg.Close(context.Background()) }()

	expected := map[Provider]struct {
		aliases []string
		display harness.Display
	}{
		ProviderMiMoCode: {
			aliases: []string{"mimo", "mimo code", "mimo-code"},
			display: harness.Display{Name: "MiMo Code", Label: "MiMo Code"},
		},
		ProviderKimi: {
			aliases: []string{"kimi code", "kimi-code", "kimicode"},
			display: harness.Display{Name: "Kimi", Label: "Kimi Code"},
		},
		ProviderDSH: {
			aliases: []string{"deepseek", "deepseek harness", "deepseek-harness"},
			display: harness.Display{Name: "DSH", Label: "DeepSeek Harness"},
		},
		ProviderDroid: {
			aliases: []string{"factory", "factory droid", "factory-droid", "factorydroid"},
			display: harness.Display{Name: "Droid", Label: "Factory Droid"},
		},
	}
	seenAdapters := map[harness.Adapter]bool{}
	for provider, want := range expected {
		adapter, err := reg.Resolve(string(provider))
		if err != nil {
			t.Fatalf("Resolve(%q): %v", provider, err)
		}
		if adapter.ID() != harness.ID(provider) {
			t.Fatalf("Resolve(%q) ID = %q", provider, adapter.ID())
		}
		if seenAdapters[adapter] {
			t.Fatalf("provider %q shares adapter instance", provider)
		}
		seenAdapters[adapter] = true
		if got := adapter.Display(); got != want.display {
			t.Fatalf("%s Display = %+v, want %+v", provider, got, want.display)
		}
		for _, alias := range want.aliases {
			resolved, err := reg.Resolve(alias)
			if err != nil || resolved != adapter {
				t.Fatalf("Resolve(alias %q for %s) = %v, %v", alias, provider, resolved, err)
			}
			resolved, err = reg.Resolve(strings.ToUpper(alias))
			if err != nil || resolved != adapter {
				t.Fatalf("Resolve(upper alias %q for %s) = %v, %v", alias, provider, resolved, err)
			}
		}
		aliases := adapter.Aliases()
		if len(aliases) != len(want.aliases) {
			t.Fatalf("%s Aliases = %v, want %v", provider, aliases, want.aliases)
		}
		for i, alias := range aliases {
			if alias != want.aliases[i] {
				t.Fatalf("%s Aliases = %v, want %v", provider, aliases, want.aliases)
			}
		}
		caps := adapter.Capabilities()
		if !caps.Sessions.Resume || !caps.Sessions.Fork || !caps.Sessions.RequireExistingResume {
			t.Fatalf("%s session caps = %+v", provider, caps.Sessions)
		}
		if caps.Controls.Steer || caps.Controls.StopTask {
			t.Fatalf("%s control caps = %+v, want none", provider, caps.Controls)
		}
		if !caps.Commands.Discovery || !caps.Interactions.Approvals || !caps.Interactions.Questions || caps.Interactions.OutOfBand {
			t.Fatalf("%s command/interaction caps = %+v %+v", provider, caps.Commands, caps.Interactions)
		}
		if caps.NativeSessions.List || !caps.NativeSessions.Export {
			t.Fatalf("%s native caps = %+v", provider, caps.NativeSessions)
		}
		if !caps.Inputs.Images || !caps.Inputs.Files || !caps.Inputs.MCPServers || !caps.Inputs.Handoff ||
			!caps.Inputs.Usage || caps.Inputs.ContextWindow {
			t.Fatalf("%s input caps = %+v", provider, caps.Inputs)
		}
		if caps.Inputs.ExtraDirs != (provider == ProviderKimi) {
			t.Fatalf("%s ExtraDirs = %v", provider, caps.Inputs.ExtraDirs)
		}
	}
}

func TestSpecializedAdaptersStrictResumeAndFork(t *testing.T) {
	for _, ctor := range specializedAdapterCtors {
		t.Run(string(ctor.provider), func(t *testing.T) {
			seedSpecializedProviderHomes(t)
			workspace := t.TempDir()
			driver := newScriptedHarnessDriver()
			rt := &adapterRuntime{
				resolveCLI: func(string) (string, error) { return "/synthetic/bin/" + BinaryName(ctor.provider), nil },
			}
			adapter := ctor.newAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
			ctx := context.Background()

			expectErr := func(name string, req harness.TurnRequest, want error) {
				t.Helper()
				emitted := 0
				run, err := adapter.BeginTurn(ctx, req, func(harness.Event) { emitted++ })
				if run != nil || !errors.Is(err, want) {
					t.Fatalf("%s: BeginTurn = %v, %v; want %v", name, run, err, want)
				}
				if emitted != 0 {
					t.Fatalf("%s: emitted %d events on error", name, emitted)
				}
			}
			base := harness.TurnRequest{
				ThreadID: "strict-thread", WorkspaceDir: workspace, Prompt: "hello",
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}

			missing := harness.SessionRef{Harness: adapter.ID(), ID: "missing-session"}
			req := base
			req.Session = harness.SessionIntent{Mode: harness.SessionResume, Ref: missing, RequireExisting: true}
			expectErr("strict resume missing", req, harness.ErrSessionNotFound)
			req.Session = harness.SessionIntent{Mode: harness.SessionFork, Ref: missing, RequireExisting: true}
			expectErr("strict fork missing", req, harness.ErrSessionNotFound)
			if _, ok := driver.LastTurnRequest(); ok {
				t.Fatal("strict resume failure reached backend driver")
			}

			req.Session = harness.SessionIntent{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "other", ID: "x"}}
			expectErr("wrong harness", req, harness.ErrInvalidSession)
			req.Session = harness.SessionIntent{Mode: harness.SessionFork, Ref: harness.SessionRef{Harness: adapter.ID()}}
			expectErr("empty id", req, harness.ErrInvalidSession)
			req.Session = harness.SessionIntent{Mode: "bogus"}
			expectErr("bogus mode", req, harness.ErrInvalidSession)

			// Learn a session from an observed turn, then strict resume/fork pass it through.
			session := harness.SessionRef{Harness: adapter.ID(), ID: "learned-session"}
			driver.QueueTurn(harnesstest.TurnScript{
				Events:     []harness.Event{harness.SessionBound{Session: session}},
				Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
			})
			first, err := adapter.BeginTurn(ctx, base, func(harness.Event) {})
			if err != nil {
				t.Fatalf("learn session BeginTurn: %v", err)
			}
			if completion := waitSpecializedRunDone(t, first); completion.Outcome != harness.OutcomeCompleted {
				t.Fatalf("learn session completion = %+v", completion)
			}
			for _, mode := range []harness.SessionMode{harness.SessionResume, harness.SessionFork} {
				req := base
				req.Session = harness.SessionIntent{Mode: mode, Ref: session, RequireExisting: true}
				run, err := adapter.BeginTurn(ctx, req, func(harness.Event) {})
				if err != nil {
					t.Fatalf("%s learned session: %v", mode, err)
				}
				if completion := waitSpecializedRunDone(t, run); completion.Outcome != harness.OutcomeCompleted {
					t.Fatalf("%s learned session completion = %+v", mode, completion)
				}
				last, ok := driver.LastTurnRequest()
				if !ok {
					t.Fatalf("%s: driver did not observe request", mode)
				}
				if last.Session.Mode != mode || last.Session.Ref != session || !last.Session.RequireExisting {
					t.Fatalf("%s normalized session intent = %+v", mode, last.Session)
				}
			}

			// Non-strict resume passes an unknown session through to the backend.
			req = base
			unseen := harness.SessionRef{Harness: adapter.ID(), ID: "unseen-session"}
			req.Session = harness.SessionIntent{Mode: harness.SessionResume, Ref: unseen}
			run, err := adapter.BeginTurn(ctx, req, func(harness.Event) {})
			if err != nil {
				t.Fatalf("non-strict resume: %v", err)
			}
			waitSpecializedRunDone(t, run)
			last, _ := driver.LastTurnRequest()
			if last.Session.Mode != harness.SessionResume || last.Session.Ref != unseen || last.Session.RequireExisting {
				t.Fatalf("non-strict normalized session = %+v", last.Session)
			}
		})
	}
}

type specializedMappingCase struct {
	provider        Provider
	model           harness.ModelID
	effort          harness.EffortID
	permission      harness.PermissionModeID
	extraDirs       []string
	wantLegacy      RunRequest
	wantCanonEffort harness.EffortID
}

func TestSpecializedAdaptersLegacyRequestMappingAndHandoff(t *testing.T) {
	cases := []specializedMappingCase{
		{
			provider: ProviderMiMoCode,
			model:    "Default", permission: "read-only",
			wantLegacy: RunRequest{Model: "", Mode: "plan"},
		},
		{
			provider: ProviderKimi,
			model:    "KIMI-FOR-CODING", permission: "auto",
			extraDirs:  []string{"/synthetic/extra"},
			wantLegacy: RunRequest{Model: "kimi-for-coding", Mode: "yolo", AddDirs: []string{"/synthetic/extra"}},
		},
		{
			provider: ProviderDSH,
			model:    "deepseek-v4-pro", effort: "ultra", permission: "default",
			wantCanonEffort: "max",
			wantLegacy:      RunRequest{Model: "deepseek-v4-pro", Effort: "max", Mode: "ask"},
		},
		{
			provider: ProviderDroid,
			model:    "claude-sonnet-4-6", permission: "plan",
			wantLegacy: RunRequest{Model: "claude-sonnet-4-6", Mode: "spec"},
		},
	}
	for _, tc := range cases {
		t.Run(string(tc.provider), func(t *testing.T) {
			seedSpecializedProviderHomes(t)
			workspace := t.TempDir()
			imagePath := filepath.Join(t.TempDir(), "shot.png")
			filePath := filepath.Join(t.TempDir(), "note.txt")
			for _, p := range []string{imagePath, filePath} {
				if err := os.WriteFile(p, []byte("synthetic"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var (
				mu       sync.Mutex
				captured []RunRequest
				dones    []chan struct{}
			)
			rt := &adapterRuntime{
				resolveCLI: func(string) (string, error) { return "/synthetic/bin/" + BinaryName(tc.provider), nil },
			}
			adapter := specializedNewAdapterForTest(t, tc.provider, specializedAdapterOptions{
				runtime: rt,
				start: func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
					done := make(chan struct{})
					mu.Lock()
					captured = append(captured, req)
					dones = append(dones, done)
					mu.Unlock()
					return NewRunHandle(func() {}, done), nil
				},
			})
			last := func() (RunRequest, chan struct{}) {
				t.Helper()
				mu.Lock()
				defer mu.Unlock()
				if len(captured) == 0 {
					t.Fatal("start was not invoked")
				}
				return captured[len(captured)-1], dones[len(dones)-1]
			}

			req := harness.TurnRequest{
				ThreadID:     "legacy-thread",
				WorkspaceDir: workspace,
				Prompt:       "plain prompt",
				Attachments: []harness.Attachment{
					{Kind: harness.AttachmentImage, Path: imagePath, Name: "shot.png", MIMEType: "image/png"},
					{Kind: harness.AttachmentFile, Path: filePath, Name: "note.txt", MIMEType: "text/plain"},
				},
				AddDirs:    tc.extraDirs,
				MCPServers: []harness.MCPServer{{"name": "synthetic", "url": "http://127.0.0.1:1"}},
				Handoff: &harness.HandoffContext{
					Turns: []harness.SessionTurn{
						{IsUser: true, Text: "Hello prior"},
						{
							Text:      "Reply prior",
							Reasoning: []string{"thought"},
							Tools: []harness.SessionToolCall{{
								ID: "tool-1", Action: harness.ToolActionCommand, Target: "echo hi", Label: "Command",
							}},
						},
					},
					Note: "focus on tests",
				},
				Session:        harness.SessionIntent{Mode: harness.SessionNew},
				Model:          tc.model,
				Effort:         tc.effort,
				PermissionMode: tc.permission,
			}
			run, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {})
			if err != nil {
				t.Fatalf("BeginTurn: %v", err)
			}
			legacy, done := last()
			if legacy.Provider != tc.provider || legacy.WorktreePath != workspace || legacy.ThreadID != "legacy-thread" {
				t.Fatalf("legacy identity = %+v", legacy)
			}
			if !legacy.MonitorTasks {
				t.Fatal("legacy MonitorTasks is false")
			}
			if legacy.Model != tc.wantLegacy.Model || legacy.Effort != string(tc.wantCanonEffort) || legacy.Mode != tc.wantLegacy.Mode {
				t.Fatalf("legacy model/effort/mode = %q/%q/%q, want %q/%q/%q", legacy.Model, legacy.Effort, legacy.Mode, tc.wantLegacy.Model, tc.wantCanonEffort, tc.wantLegacy.Mode)
			}
			if len(legacy.AddDirs) != len(tc.extraDirs) || (len(tc.extraDirs) > 0 && legacy.AddDirs[0] != tc.extraDirs[0]) {
				t.Fatalf("legacy AddDirs = %v, want %v", legacy.AddDirs, tc.extraDirs)
			}
			if len(legacy.Images) != 1 || legacy.Images[0] != imagePath {
				t.Fatalf("legacy Images = %v", legacy.Images)
			}
			if len(legacy.MCPServers) != 1 || legacy.MCPServers[0]["name"] != "synthetic" {
				t.Fatalf("legacy MCPServers = %+v", legacy.MCPServers)
			}
			if len(legacy.Files) != 2 || legacy.Files[0] != filePath {
				t.Fatalf("legacy Files = %v, want file attachment + handoff snapshot", legacy.Files)
			}
			handoffPath := legacy.Files[1]
			if !strings.Contains(legacy.Prompt, "plain prompt") ||
				!strings.Contains(legacy.Prompt, "[Attached image: "+imagePath+"]") ||
				!strings.Contains(legacy.Prompt, "[Attached file: "+filePath+"]") ||
				!strings.Contains(legacy.Prompt, "Additional history for reference only") ||
				!strings.Contains(legacy.Prompt, "[Attached file: "+handoffPath+"]") {
				t.Fatalf("legacy Prompt = %q", legacy.Prompt)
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
			if completion := waitSpecializedRunDone(t, run); completion.Outcome != harness.OutcomeCompleted {
				t.Fatalf("completion = %+v", completion)
			}
			if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
				t.Fatalf("handoff temp file still exists after Done: %v", err)
			}

			for _, sessionCase := range []struct {
				mode     harness.SessionMode
				wantFork bool
			}{{harness.SessionResume, false}, {harness.SessionFork, true}} {
				sessionReq := harness.TurnRequest{
					ThreadID:     "legacy-thread",
					WorkspaceDir: workspace,
					Prompt:       "continue",
					Session: harness.SessionIntent{
						Mode: sessionCase.mode,
						Ref:  harness.SessionRef{Harness: adapter.ID(), ID: "known-session"},
					},
				}
				run, err := adapter.BeginTurn(context.Background(), sessionReq, func(harness.Event) {})
				if err != nil {
					t.Fatalf("%s BeginTurn: %v", sessionCase.mode, err)
				}
				legacy, done := last()
				if legacy.SessionID != "known-session" || legacy.ForkSession != sessionCase.wantFork || legacy.RequireResume {
					t.Fatalf("%s legacy session = %+v", sessionCase.mode, legacy)
				}
				close(done)
				waitSpecializedRunDone(t, run)
			}
		})
	}
}

func TestSpecializedAdapterReviewSlashExpansion(t *testing.T) {
	for _, ctor := range specializedAdapterCtors {
		t.Run(string(ctor.provider), func(t *testing.T) {
			seedSpecializedProviderHomes(t)
			workspace := t.TempDir()
			var (
				mu   sync.Mutex
				last RunRequest
			)
			rt := &adapterRuntime{
				resolveCLI: func(string) (string, error) { return "/synthetic/bin/" + BinaryName(ctor.provider), nil },
			}
			adapter := ctor.newAdapter(specializedAdapterOptions{
				runtime: rt,
				start: func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
					mu.Lock()
					last = req
					mu.Unlock()
					return NewRunHandle(func() {}, closedDone()), nil
				},
			})
			run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
				ThreadID: "review-thread", WorkspaceDir: workspace, Prompt: "/review focus on tests",
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}, func(harness.Event) {})
			if err != nil {
				t.Fatalf("BeginTurn: %v", err)
			}
			waitSpecializedRunDone(t, run)
			mu.Lock()
			got := last.Prompt
			mu.Unlock()
			if got != claudeReviewPrompt+"\n\nfocus on tests" {
				t.Fatalf("review prompt = %q", got)
			}

			// When the provider advertises a native review command, leave it untouched.
			nativeOpts := specializedAdapterOptions{
				runtime: rt,
				start: func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
					if req.Prompt == "advertise review" {
						onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{{Name: "review", Description: "Native review"}}})
					}
					mu.Lock()
					last = req
					mu.Unlock()
					return NewRunHandle(func() {}, closedDone()), nil
				},
			}
			native := ctor.newAdapter(nativeOpts)
			run, err = native.BeginTurn(context.Background(), harness.TurnRequest{
				ThreadID: "review-thread", WorkspaceDir: workspace, Prompt: "advertise review",
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}, func(harness.Event) {})
			if err != nil {
				t.Fatalf("advertise BeginTurn: %v", err)
			}
			waitSpecializedRunDone(t, run)
			run, err = native.BeginTurn(context.Background(), harness.TurnRequest{
				ThreadID: "review-thread", WorkspaceDir: workspace, Prompt: "/review please",
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}, func(harness.Event) {})
			if err != nil {
				t.Fatalf("native review BeginTurn: %v", err)
			}
			waitSpecializedRunDone(t, run)
			mu.Lock()
			got = last.Prompt
			mu.Unlock()
			if got != "/review please" {
				t.Fatalf("native review prompt = %q", got)
			}
		})
	}
}

func findPermissionOption(t *testing.T, catalog harness.Catalog, id harness.PermissionModeID) harness.PermissionModeOption {
	t.Helper()
	for _, option := range catalog.PermissionModes {
		if option.ID == id {
			return option
		}
	}
	t.Fatalf("permission mode %q not found in %+v", id, catalog.PermissionModes)
	return harness.PermissionModeOption{}
}

func findModelOption(t *testing.T, catalog harness.Catalog, id harness.ModelID) harness.ModelOption {
	t.Helper()
	for _, model := range catalog.Models {
		if model.ID == id {
			return model
		}
	}
	t.Fatalf("model %q not found in %+v", id, catalog.Models)
	return harness.ModelOption{}
}

func hasEffort(efforts []harness.EffortOption, id string) bool {
	for _, effort := range efforts {
		if string(effort.ID) == id {
			return true
		}
	}
	return false
}

func TestSpecializedAdapterCatalogsAndNormalization(t *testing.T) {
	t.Run("mimocode", func(t *testing.T) {
		seedSpecializedProviderHomes(t)
		workspace := t.TempDir()
		driver := newScriptedHarnessDriver()
		rt := &adapterRuntime{
			resolveCLI: func(string) (string, error) { return "/synthetic/bin/mimo", nil },
		}
		opts := specializedAdapterOptions{
			runtime:   rt,
			synthetic: driver,
			fetchModels: func(context.Context, string) ([]ModelChoice, error) {
				return []ModelChoice{
					{Label: "Default (CLI)"},
					{ID: "example/mock", Label: "Example Mock"},
					{ID: "example/plan", Label: "Example Plan", DefaultEffort: "high", Efforts: []EffortOption{{Level: "low", Label: "Low"}, {Level: "high", Label: "High"}}},
				}, nil
			},
			fetchWorkspaceModes: func(context.Context, string) ([]PermissionOption, error) {
				return []PermissionOption{
					{ID: "build", Label: "Build"},
					{ID: "plan", Label: "Plan"},
					{ID: "Sample-X", Label: "Sample X"},
				}, nil
			},
		}
		adapter := newMiMoCodeHarnessAdapter(opts)
		catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatalf("Catalog: %v", err)
		}
		build := findPermissionOption(t, catalog, "build")
		if !build.Default || build.ReadOnly || build.AutoApprovesTools || build.LabelKey != "perm.opencode.build" || build.Label != "Build" {
			t.Fatalf("build option = %+v", build)
		}
		plan := findPermissionOption(t, catalog, "plan")
		if plan.Default || !plan.ReadOnly || plan.AutoApprovesTools {
			t.Fatalf("plan option = %+v", plan)
		}
		custom := findPermissionOption(t, catalog, "mimocode:Sample-X")
		if custom.Label != "Sample X" || custom.Default || custom.ReadOnly || custom.AutoApprovesTools {
			t.Fatalf("custom option = %+v", custom)
		}
		if len(catalog.PermissionModes) != 3 {
			t.Fatalf("permission modes = %+v, want 3 deduped options", catalog.PermissionModes)
		}
		model := findModelOption(t, catalog, "example/plan")
		if model.Label != "Example Plan" || model.DefaultEffort != "high" || len(model.Efforts) != 2 || !hasEffort(model.Efforts, "high") {
			t.Fatalf("example/plan model = %+v", model)
		}
		findModelOption(t, catalog, "default")
		if len(catalog.ServiceTiers) != 0 || len(catalog.ContextWindows) != 0 {
			t.Fatalf("unexpected tiers/windows: %+v %+v", catalog.ServiceTiers, catalog.ContextWindows)
		}
		if len(catalog.Goal.Controls) != 1 || catalog.Goal.Controls[0].Action != "clear" ||
			catalog.Goal.Controls[0].LabelKey != "goal.clear" || catalog.Goal.Controls[0].Command != "/goal clear" {
			t.Fatalf("goal support = %+v", catalog.Goal)
		}

		runSynthetic := func(mode harness.PermissionModeID) (harness.TurnRequest, error) {
			req := harness.TurnRequest{
				ThreadID: "mimo-mode", WorkspaceDir: workspace, Prompt: "hello",
				Session: harness.SessionIntent{Mode: harness.SessionNew}, PermissionMode: mode,
			}
			driver.QueueTurn(harnesstest.TurnScript{Completion: harness.Completion{Outcome: harness.OutcomeCompleted}})
			run, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {})
			if err != nil {
				return harness.TurnRequest{}, err
			}
			waitSpecializedRunDone(t, run)
			last, _ := driver.LastTurnRequest()
			return last, nil
		}
		if last, err := runSynthetic("mimocode:sample-x"); err != nil || last.PermissionMode != "mimocode:Sample-X" {
			t.Fatalf("custom mode normalization = %q, %v", last.PermissionMode, err)
		}
		if last, err := runSynthetic("mimocode:unlisted"); err != nil || last.PermissionMode != "mimocode:unlisted" {
			t.Fatalf("unlisted prefixed mode = %q, %v", last.PermissionMode, err)
		}
		if _, err := runSynthetic("Sample-X"); !errors.Is(err, harness.ErrInvalidOption) {
			t.Fatalf("raw workspace mode error = %v, want ErrInvalidOption", err)
		}
	})

	t.Run("kimi", func(t *testing.T) {
		seedSpecializedProviderHomes(t)
		workspace := t.TempDir()
		driver := newScriptedHarnessDriver()
		rt := &adapterRuntime{
			resolveCLI: func(string) (string, error) { return "/synthetic/bin/kimi", nil },
		}
		adapter := newKimiHarnessAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
		catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatalf("Catalog: %v", err)
		}
		yolo := findPermissionOption(t, catalog, "yolo")
		if !yolo.Default || !yolo.AutoApprovesTools || yolo.Danger || yolo.Label != "Ask When Needed" || yolo.LabelKey != "perm.kimi.yolo" {
			t.Fatalf("yolo option = %+v", yolo)
		}
		fullAuto := findPermissionOption(t, catalog, "full-auto")
		if fullAuto.Default || !fullAuto.AutoApprovesTools || !fullAuto.Danger || fullAuto.LabelKey != "perm.kimi.auto" {
			t.Fatalf("full-auto option = %+v", fullAuto)
		}
		plan := findPermissionOption(t, catalog, "plan")
		if !plan.ReadOnly || plan.AutoApprovesTools {
			t.Fatalf("plan option = %+v", plan)
		}
		defaultMode := findPermissionOption(t, catalog, "default")
		if defaultMode.Default || defaultMode.AutoApprovesTools || defaultMode.LabelKey != "perm.kimi.default" {
			t.Fatalf("default option = %+v", defaultMode)
		}
		model := findModelOption(t, catalog, "kimi-for-coding")
		if model.Label != "Kimi for Coding" {
			t.Fatalf("kimi model = %+v", model)
		}
		findModelOption(t, catalog, "default")
		if len(catalog.Goal.Controls) != 4 {
			t.Fatalf("goal controls = %+v", catalog.Goal.Controls)
		}
		var cancelControl harness.GoalControl
		for _, control := range catalog.Goal.Controls {
			if control.Action == "clear" {
				cancelControl = control
			}
		}
		if cancelControl.Command != "/goal cancel" || cancelControl.LabelKey != "goal.clear" {
			t.Fatalf("kimi clear control = %+v", cancelControl)
		}

		legacyModes := []struct {
			legacy    harness.PermissionModeID
			canonical harness.PermissionModeID
		}{
			{"auto", "yolo"},
			{"read-only", "plan"},
			{"bypass", "full-auto"},
			{"never-ask", "full-auto"},
			{"ask", "default"},
		}
		for _, tc := range legacyModes {
			req := harness.TurnRequest{
				ThreadID: "kimi-norm", WorkspaceDir: workspace, Prompt: "hello",
				Session: harness.SessionIntent{Mode: harness.SessionNew}, PermissionMode: tc.legacy,
			}
			driver.QueueTurn(harnesstest.TurnScript{Completion: harness.Completion{Outcome: harness.OutcomeCompleted}})
			run, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {})
			if err != nil {
				t.Fatalf("legacy mode %q: %v", tc.legacy, err)
			}
			waitSpecializedRunDone(t, run)
			last, _ := driver.LastTurnRequest()
			if last.PermissionMode != tc.canonical {
				t.Fatalf("legacy mode %q normalized to %q, want %q", tc.legacy, last.PermissionMode, tc.canonical)
			}
		}
		badReq := harness.TurnRequest{
			ThreadID: "kimi-bad", WorkspaceDir: workspace, Prompt: "hello",
			Session: harness.SessionIntent{Mode: harness.SessionNew}, PermissionMode: "synthetic-invalid-mode",
		}
		if _, err := adapter.BeginTurn(context.Background(), badReq, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidOption) {
			t.Fatalf("invalid mode error = %v", err)
		}

		driver.QueueTurn(harnesstest.TurnScript{
			Events:     []harness.Event{harness.CommandsChanged{Commands: []harness.Command{{Name: "goal", Trigger: "/"}}}},
			Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
		})
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "kimi-cmd", WorkspaceDir: workspace, Prompt: "hello",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("command update turn: %v", err)
		}
		waitSpecializedRunDone(t, run)
		updated, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatalf("Catalog after command update: %v", err)
		}
		if updated.Goal.Command != "goal" {
			t.Fatalf("kimi goal command = %q, want goal", updated.Goal.Command)
		}
	})

	t.Run("dsh", func(t *testing.T) {
		seedSpecializedProviderHomes(t)
		workspace := t.TempDir()
		driver := newScriptedHarnessDriver()
		rt := &adapterRuntime{
			resolveCLI: func(string) (string, error) { return "/synthetic/bin/dsh", nil },
		}
		adapter := newDSHHarnessAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
		catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatalf("Catalog: %v", err)
		}
		if len(catalog.PermissionModes) != 1 {
			t.Fatalf("DSH permission modes = %+v", catalog.PermissionModes)
		}
		ask := findPermissionOption(t, catalog, "ask")
		if !ask.Default || ask.AutoApprovesTools || ask.ReadOnly || ask.Label != "Default (CLI)" || ask.LabelKey != "perm.dsh.default" {
			t.Fatalf("ask option = %+v", ask)
		}
		pro := findModelOption(t, catalog, "deepseek-v4-pro")
		for _, level := range []string{"low", "medium", "high", "max"} {
			if !hasEffort(pro.Efforts, level) {
				t.Fatalf("deepseek-v4-pro missing effort %q in %+v", level, pro.Efforts)
			}
		}
		if hasEffort(pro.Efforts, "xhigh") {
			t.Fatalf("deepseek-v4-pro exposed unsupported xhigh: %+v", pro.Efforts)
		}
		custom := findModelOption(t, catalog, "deepseek-custom-coder")
		if custom.Label != "DeepSeek Custom Coder" || !hasEffort(custom.Efforts, "max") || hasEffort(custom.Efforts, "xhigh") {
			t.Fatalf("custom dsh model = %+v", custom)
		}
		if len(catalog.Goal.Controls) != 4 || catalog.Goal.Controls[3].Command != "/goal clear" {
			t.Fatalf("DSH goal controls = %+v", catalog.Goal.Controls)
		}

		for _, tc := range []struct {
			legacy    harness.PermissionModeID
			canonical harness.PermissionModeID
		}{
			{"default", "ask"}, {"plan", "ask"}, {"auto", "ask"},
		} {
			req := harness.TurnRequest{
				ThreadID: "dsh-norm", WorkspaceDir: workspace, Prompt: "hello",
				Session: harness.SessionIntent{Mode: harness.SessionNew}, PermissionMode: tc.legacy,
			}
			driver.QueueTurn(harnesstest.TurnScript{Completion: harness.Completion{Outcome: harness.OutcomeCompleted}})
			run, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {})
			if err != nil {
				t.Fatalf("legacy mode %q: %v", tc.legacy, err)
			}
			waitSpecializedRunDone(t, run)
			last, _ := driver.LastTurnRequest()
			if last.PermissionMode != tc.canonical {
				t.Fatalf("DSH legacy mode %q normalized to %q, want %q", tc.legacy, last.PermissionMode, tc.canonical)
			}
		}
		for _, invalid := range []harness.EffortID{"extra-high", "xhigh"} {
			req := harness.TurnRequest{
				ThreadID: "dsh-effort", WorkspaceDir: workspace, Prompt: "hello",
				Session: harness.SessionIntent{Mode: harness.SessionNew},
				Model:   "deepseek-v4-pro", Effort: invalid,
			}
			if _, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidOption) {
				t.Fatalf("DSH effort %q error = %v, want ErrInvalidOption", invalid, err)
			}
		}
		for _, tc := range []struct {
			effort harness.EffortID
			want   harness.EffortID
		}{
			{"ultra", "max"}, {"medium", "medium"},
		} {
			req := harness.TurnRequest{
				ThreadID: "dsh-effort", WorkspaceDir: workspace, Prompt: "hello",
				Session: harness.SessionIntent{Mode: harness.SessionNew},
				Model:   "deepseek-v4-pro", Effort: tc.effort,
			}
			driver.QueueTurn(harnesstest.TurnScript{Completion: harness.Completion{Outcome: harness.OutcomeCompleted}})
			run, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {})
			if err != nil {
				t.Fatalf("DSH effort %q: %v", tc.effort, err)
			}
			waitSpecializedRunDone(t, run)
			last, _ := driver.LastTurnRequest()
			if last.Effort != tc.want {
				t.Fatalf("DSH effort %q normalized to %q, want %q", tc.effort, last.Effort, tc.want)
			}
		}
	})

	t.Run("droid", func(t *testing.T) {
		seedSpecializedProviderHomes(t)
		workspace := t.TempDir()
		driver := newScriptedHarnessDriver()
		rt := &adapterRuntime{
			resolveCLI: func(string) (string, error) { return "/synthetic/bin/droid", nil },
		}
		adapter := newDroidHarnessAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
		catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatalf("Catalog: %v", err)
		}
		autoMedium := findPermissionOption(t, catalog, "auto-medium")
		if !autoMedium.Default || !autoMedium.AutoApprovesTools || autoMedium.Danger || autoMedium.ReadOnly {
			t.Fatalf("auto-medium option = %+v", autoMedium)
		}
		autoLow := findPermissionOption(t, catalog, "auto-low")
		if autoLow.Default || autoLow.AutoApprovesTools || autoLow.Danger {
			t.Fatalf("auto-low option = %+v", autoLow)
		}
		normal := findPermissionOption(t, catalog, "normal")
		if normal.Default || normal.AutoApprovesTools || normal.Danger {
			t.Fatalf("normal option = %+v", normal)
		}
		spec := findPermissionOption(t, catalog, "spec")
		if spec.Default || spec.AutoApprovesTools || !spec.ReadOnly {
			t.Fatalf("spec option = %+v", spec)
		}
		autoHigh := findPermissionOption(t, catalog, "auto-high")
		if !autoHigh.AutoApprovesTools || !autoHigh.Danger {
			t.Fatalf("auto-high option = %+v", autoHigh)
		}
		findModelOption(t, catalog, "claude-sonnet-4-6")
		findModelOption(t, catalog, "default")
		if len(catalog.Goal.Controls) != 0 {
			t.Fatalf("droid goal controls = %+v, want none", catalog.Goal.Controls)
		}

		for _, tc := range []struct {
			legacy    harness.PermissionModeID
			canonical harness.PermissionModeID
		}{
			{"plan", "spec"}, {"accept-edits", "auto-low"}, {"auto", "auto-medium"},
			{"bypass", "auto-high"}, {"ask", "normal"},
		} {
			req := harness.TurnRequest{
				ThreadID: "droid-norm", WorkspaceDir: workspace, Prompt: "hello",
				Session: harness.SessionIntent{Mode: harness.SessionNew}, PermissionMode: tc.legacy,
			}
			driver.QueueTurn(harnesstest.TurnScript{Completion: harness.Completion{Outcome: harness.OutcomeCompleted}})
			run, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {})
			if err != nil {
				t.Fatalf("legacy mode %q: %v", tc.legacy, err)
			}
			waitSpecializedRunDone(t, run)
			last, _ := driver.LastTurnRequest()
			if last.PermissionMode != tc.canonical {
				t.Fatalf("droid legacy mode %q normalized to %q, want %q", tc.legacy, last.PermissionMode, tc.canonical)
			}
		}
		badReq := harness.TurnRequest{
			ThreadID: "droid-bad", WorkspaceDir: workspace, Prompt: "hello",
			Session: harness.SessionIntent{Mode: harness.SessionNew}, PermissionMode: "synthetic-invalid-mode",
		}
		if _, err := adapter.BeginTurn(context.Background(), badReq, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidOption) {
			t.Fatalf("droid invalid mode error = %v", err)
		}

		driver.QueueTurn(harnesstest.TurnScript{
			Events:     []harness.Event{harness.CommandsChanged{Commands: []harness.Command{{Name: "missions", Trigger: "/"}}}},
			Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
		})
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "droid-cmd", WorkspaceDir: workspace, Prompt: "hello",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("droid command update turn: %v", err)
		}
		waitSpecializedRunDone(t, run)
		updated, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatalf("droid catalog after command update: %v", err)
		}
		if updated.Goal.Command != "missions" {
			t.Fatalf("droid goal command = %q, want missions", updated.Goal.Command)
		}
	})

	t.Run("droid_model_probe_catalog", func(t *testing.T) {
		seedSpecializedProviderHomes(t)
		workspace := t.TempDir()
		driver := newScriptedHarnessDriver()
		rt := &adapterRuntime{
			resolveCLI: func(string) (string, error) { return "/synthetic/bin/droid", nil },
		}
		adapter := newDroidHarnessAdapter(specializedAdapterOptions{
			runtime:   rt,
			synthetic: driver,
			fetchModels: func(context.Context, string) ([]ModelChoice, error) {
				return []ModelChoice{
					{Label: "Default (CLI)"},
					{ID: "probe-model", Label: "Probe Model", DefaultEffort: "high", Efforts: []EffortOption{{Level: "low", Label: "Low"}, {Level: "high", Label: "High"}}},
				}, nil
			},
		})
		catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatalf("Catalog: %v", err)
		}
		model := findModelOption(t, catalog, "probe-model")
		if model.Label != "Probe Model" || model.DefaultEffort != "high" || len(model.Efforts) != 2 ||
			!hasEffort(model.Efforts, "low") || !hasEffort(model.Efforts, "high") {
			t.Fatalf("probe model = %+v", model)
		}
		req := harness.TurnRequest{
			ThreadID: "droid-effort", WorkspaceDir: workspace, Prompt: "hello",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
			Model:   "probe-model", Effort: "high",
		}
		driver.QueueTurn(harnesstest.TurnScript{Completion: harness.Completion{Outcome: harness.OutcomeCompleted}})
		run, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {})
		if err != nil {
			t.Fatalf("probe model turn: %v", err)
		}
		waitSpecializedRunDone(t, run)
		last, _ := driver.LastTurnRequest()
		if last.Model != "probe-model" || last.Effort != "high" {
			t.Fatalf("probe model normalized = %+v", last)
		}
		req.Effort = "medium"
		if _, err := adapter.BeginTurn(context.Background(), req, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidOption) {
			t.Fatalf("unlisted probe effort error = %v, want ErrInvalidOption", err)
		}
	})
}

func TestSpecializedAdapterLegacyEventTranslation(t *testing.T) {
	type translationCase struct {
		provider    Provider
		rawMode     PermissionMode
		rawModes    []PermissionOption
		wantMode    harness.PermissionModeID
		wantModeIDs []harness.PermissionModeID
	}
	cases := []translationCase{
		{
			provider: ProviderMiMoCode,
			rawMode:  "configured",
			rawModes: []PermissionOption{
				{ID: "configured", Label: "Configured"},
				{ID: "Sample-X", Label: "Sample X"},
				{ID: "plan", Label: "Plan"},
			},
			wantMode:    "mimocode:configured",
			wantModeIDs: []harness.PermissionModeID{"mimocode:configured", "mimocode:Sample-X", "plan"},
		},
		{provider: ProviderKimi, rawMode: "auto", wantMode: "full-auto"},
		{provider: ProviderDSH, rawMode: "default", wantMode: "ask"},
		{provider: ProviderDroid, rawMode: "medium", wantMode: "auto-medium"},
	}
	for _, tc := range cases {
		t.Run(string(tc.provider), func(t *testing.T) {
			seedSpecializedProviderHomes(t)
			workspace := t.TempDir()
			rt := &adapterRuntime{
				resolveCLI: func(string) (string, error) { return "/synthetic/bin/" + BinaryName(tc.provider), nil },
			}
			adapter := specializedNewAdapterForTest(t, tc.provider, specializedAdapterOptions{
				runtime: rt,
				start: func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
					onEvent(Event{Kind: EventSession, SessionID: "sess-translate"})
					onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{
						{Name: "goal"},
						{Name: "native", Description: "Native"},
					}})
					onEvent(Event{Kind: EventSessionConfig, SessionID: "sess-translate", SessionConfig: &SessionConfig{
						Mode:  tc.rawMode,
						Modes: tc.rawModes,
					}})
					onEvent(Event{Kind: EventGoal, SessionID: "sess-translate", Goal: &Goal{Objective: "Ship", Status: "active"}})
					onEvent(Event{Kind: EventGoalFallback, Text: "/goal"})
					onEvent(Event{Kind: EventDone})
					return NewRunHandle(func() {}, closedDone()), nil
				},
			})
			rec := &serializedEventRecorder{}
			run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
				ThreadID: "translate-thread", WorkspaceDir: workspace, Prompt: "translate",
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}, rec.emit)
			if err != nil {
				t.Fatalf("BeginTurn: %v", err)
			}
			if completion := waitSpecializedRunDone(t, run); completion.Outcome != harness.OutcomeCompleted {
				t.Fatalf("completion = %+v", completion)
			}
			events := rec.snapshot()
			session := harness.SessionRef{Harness: adapter.ID(), ID: "sess-translate"}
			if len(events) != 5 {
				t.Fatalf("events = %#v", events)
			}
			if events[0] != (harness.SessionBound{Session: session}) {
				t.Fatalf("event 0 = %#v", events[0])
			}
			changed, ok := events[1].(harness.CommandsChanged)
			if !ok || len(changed.Commands) != 3 {
				t.Fatalf("event 1 = %#v", events[1])
			}
			if changed.Commands[0].Name != "goal" || changed.Commands[0].Builtin != "goal" ||
				changed.Commands[1].Name != "native" || changed.Commands[1].Builtin != "" ||
				changed.Commands[2].Name != "review" || changed.Commands[2].Builtin != "review" {
				t.Fatalf("commands = %#v", changed.Commands)
			}
			cfg, ok := events[2].(harness.SessionConfigChanged)
			if !ok {
				t.Fatalf("event 2 = %#v", events[2])
			}
			if cfg.Session != session || cfg.CurrentPermissionMode != tc.wantMode {
				t.Fatalf("session config = %+v, want current mode %q", cfg, tc.wantMode)
			}
			if len(tc.wantModeIDs) > 0 {
				if len(cfg.PermissionModes) != len(tc.wantModeIDs) {
					t.Fatalf("permission modes = %+v", cfg.PermissionModes)
				}
				for i, want := range tc.wantModeIDs {
					if cfg.PermissionModes[i].ID != want {
						t.Fatalf("permission mode[%d] = %q, want %q", i, cfg.PermissionModes[i].ID, want)
					}
				}
			}
			goalEvent, ok := events[3].(harness.GoalChanged)
			if !ok || goalEvent.Session == nil || *goalEvent.Session != session || goalEvent.Goal == nil || goalEvent.Goal.Objective != "Ship" {
				t.Fatalf("event 3 = %#v", events[3])
			}
			if events[4] != (harness.GoalUnsupported{Command: "/goal"}) {
				t.Fatalf("event 4 = %#v", events[4])
			}
			commands, err := adapter.DiscoverCommands(context.Background(), harness.CommandScope{WorkspaceDir: workspace})
			if err != nil || len(commands) != 3 {
				t.Fatalf("DiscoverCommands = %+v, %v", commands, err)
			}
			catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
			if err != nil {
				t.Fatalf("Catalog: %v", err)
			}
			if catalog.Goal.Command != "goal" {
				t.Fatalf("goal command = %q, want goal", catalog.Goal.Command)
			}
		})
	}
}

func TestSpecializedAdapterQuestionInteraction(t *testing.T) {
	for _, ctor := range specializedAdapterCtors {
		t.Run(string(ctor.provider), func(t *testing.T) {
			seedSpecializedProviderHomes(t)
			workspace := t.TempDir()
			driver := newScriptedHarnessDriver()
			rt := &adapterRuntime{
				resolveCLI: func(string) (string, error) { return "/synthetic/bin/" + BinaryName(ctor.provider), nil },
			}
			adapter := ctor.newAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
			session := harness.SessionRef{Harness: adapter.ID(), ID: "session-q"}
			ref := harness.InteractionRef{Harness: adapter.ID(), ID: "question-1"}
			request := harness.InteractionRequest{
				Ref:          ref,
				Kind:         harness.InteractionQuestion,
				ThreadID:     "question-thread",
				Session:      &session,
				WorkspaceDir: workspace,
				Question: &harness.QuestionRequest{
					CanCancel: true,
					Items: []harness.QuestionItem{{
						Prompt:   "Pick one",
						Options:  []harness.QuestionOption{{Number: 1, Label: "One"}},
						HasOther: true,
						Required: true,
					}},
				},
			}
			driver.QueueTurn(harnesstest.TurnScript{
				Events: []harness.Event{
					harness.SessionBound{Session: session},
					harness.InteractionRequested{Request: request},
				},
				Hold:              true,
				CompleteOnResolve: true,
			})
			rec := &serializedEventRecorder{}
			req := harness.TurnRequest{
				ThreadID: "question-thread", WorkspaceDir: workspace, Prompt: "ask me",
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}
			run, err := adapter.BeginTurn(context.Background(), req, rec.emit)
			if err != nil {
				t.Fatalf("BeginTurn: %v", err)
			}
			before := rec.snapshot()
			if len(before) != 2 {
				t.Fatalf("pre-resolve events = %#v", before)
			}
			got, ok := before[1].(harness.InteractionRequested)
			if !ok || got.Request.Ref != ref || got.Request.Kind != harness.InteractionQuestion {
				t.Fatalf("interaction event = %#v", before[1])
			}
			ctx := context.Background()
			if _, err := adapter.ResolveInteraction(ctx, ref, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalDeny}}); !errors.Is(err, harness.ErrInvalidInteraction) {
				t.Fatalf("wrong response kind error = %v", err)
			}
			status, err := adapter.ResolveInteraction(ctx, ref, harness.InteractionResponse{
				Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{0}, Other: "custom"}}},
			})
			if err != nil || status != harness.ResolutionAccepted {
				t.Fatalf("resolve question = %q, %v", status, err)
			}
			if completion := waitSpecializedRunDone(t, run); completion.Outcome != harness.OutcomeCompleted {
				t.Fatalf("completion = %+v", completion)
			}
			after := rec.snapshot()
			if len(after) != 3 || after[2] != (harness.InteractionClosed{Ref: ref}) {
				t.Fatalf("post-resolve events = %#v", after)
			}
			status, err = adapter.ResolveInteraction(ctx, ref, harness.InteractionResponse{Question: &harness.QuestionResponse{Cancel: true}})
			if err != nil || status != harness.ResolutionAlreadyResolved {
				t.Fatalf("idempotent resolve = %q, %v", status, err)
			}
			status, err = adapter.ResolveInteraction(ctx, harness.InteractionRef{Harness: adapter.ID(), ID: "missing"}, harness.InteractionResponse{Question: &harness.QuestionResponse{Cancel: true}})
			if err != nil || status != harness.ResolutionNotFound {
				t.Fatalf("missing resolve = %q, %v", status, err)
			}
			for _, bad := range []harness.InteractionRef{{Harness: adapter.ID()}, {Harness: "other", ID: "question-1"}, {}} {
				if _, err := adapter.ResolveInteraction(ctx, bad, harness.InteractionResponse{Question: &harness.QuestionResponse{Cancel: true}}); !errors.Is(err, harness.ErrInvalidInteraction) {
					t.Fatalf("malformed ref %+v error = %v", bad, err)
				}
			}
		})
	}
}

func TestSpecializedAdapterExportSession(t *testing.T) {
	for _, ctor := range specializedAdapterCtors {
		t.Run(string(ctor.provider), func(t *testing.T) {
			seedSpecializedProviderHomes(t)
			driver := newScriptedHarnessDriver()
			rt := &adapterRuntime{
				resolveCLI: func(string) (string, error) { return "/synthetic/bin/" + BinaryName(ctor.provider), nil },
			}
			adapter := ctor.newAdapter(specializedAdapterOptions{
				runtime:   rt,
				synthetic: driver,
				loadTranscript: func(_ context.Context, ref harness.SessionRef) (SessionTranscript, error) {
					if ref.ID == "missing" {
						return SessionTranscript{}, os.ErrNotExist
					}
					return SessionTranscript{
						SessionID: ref.ID,
						Turns: []SessionTurn{
							{IsUser: true, Text: "Hello export"},
							{
								Text:      "Done export",
								Reasoning: []string{"Synthetic thought"},
								Tools: []SessionToolCall{{
									ID: "tool-1", Kind: "command", Action: ToolActionCommand,
									Target: "echo export", Summary: "Run export", Label: "Command", Detail: "output",
								}},
								Usage: &UsageStats{InputTokens: 4, OutputTokens: 2, TotalTokens: 6},
							},
						},
					}, nil
				},
			})
			ctx := context.Background()
			if _, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{}); !errors.Is(err, harness.ErrUnsupported) {
				t.Fatalf("ListNativeSessions error = %v, want ErrUnsupported", err)
			}
			ref := harness.SessionRef{Harness: adapter.ID(), ID: "native-1"}
			transcript, err := adapter.ExportSession(ctx, ref)
			if err != nil {
				t.Fatalf("ExportSession: %v", err)
			}
			if transcript.Ref != ref || transcript.Title != "Hello export" || len(transcript.Turns) != 2 {
				t.Fatalf("transcript = %+v", transcript)
			}
			if !transcript.Turns[0].IsUser || transcript.Turns[0].Text != "Hello export" {
				t.Fatalf("user turn = %+v", transcript.Turns[0])
			}
			assistant := transcript.Turns[1]
			if assistant.Text != "Done export" || len(assistant.Reasoning) != 1 || assistant.Reasoning[0] != "Synthetic thought" {
				t.Fatalf("assistant turn = %+v", assistant)
			}
			if len(assistant.Tools) != 1 || assistant.Tools[0].ID != "tool-1" || assistant.Tools[0].Action != harness.ToolActionCommand ||
				assistant.Tools[0].Target != "echo export" || assistant.Tools[0].Detail != "output" {
				t.Fatalf("assistant tools = %+v", assistant.Tools)
			}
			if assistant.Usage == nil || assistant.Usage.InputTokens != 4 || assistant.Usage.OutputTokens != 2 || assistant.Usage.TotalTokens != 6 {
				t.Fatalf("assistant usage = %+v", assistant.Usage)
			}
			if _, err := adapter.ExportSession(ctx, harness.SessionRef{Harness: adapter.ID(), ID: "missing"}); !errors.Is(err, harness.ErrSessionNotFound) {
				t.Fatalf("missing export error = %v, want ErrSessionNotFound", err)
			}
			for _, bad := range []harness.SessionRef{
				{Harness: adapter.ID()},
				{Harness: adapter.ID(), ID: "bad/id"},
				{Harness: "other", ID: "native-1"},
			} {
				if _, err := adapter.ExportSession(ctx, bad); !errors.Is(err, harness.ErrInvalidSession) {
					t.Fatalf("malformed export %+v error = %v, want ErrInvalidSession", bad, err)
				}
			}

			// Exporting a session makes it known for strict resume.
			driver.QueueTurn(harnesstest.TurnScript{Completion: harness.Completion{Outcome: harness.OutcomeCompleted}})
			run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
				ThreadID: "export-thread", WorkspaceDir: t.TempDir(), Prompt: "continue",
				Session: harness.SessionIntent{Mode: harness.SessionResume, Ref: ref, RequireExisting: true},
			}, func(harness.Event) {})
			if err != nil {
				t.Fatalf("strict resume exported session: %v", err)
			}
			waitSpecializedRunDone(t, run)
		})
	}
}
