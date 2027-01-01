package agent

import (
	"context"
	"encoding/base64"
	"errors"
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

func TestACPLIHarnessAdaptersRegisteredWithIdentityAndCapabilities(t *testing.T) {
	cases := []struct {
		provider Provider
		aliases  []string
		display  harness.Display
	}{
		{ProviderOhMyPi, []string{"oh-my-pi", "oh my pi", "omp"}, harness.Display{Name: "Oh My Pi", Label: "Oh My Pi"}},
		{ProviderCodeBuddy, []string{"codebuddy-code", "cbc"}, harness.Display{Name: "CodeBuddy", Label: "CodeBuddy"}},
		{ProviderCursor, []string{"cursor-agent", "cursor agent"}, harness.Display{Name: "Cursor Agent", Label: "Cursor Agent"}},
		{ProviderCopilot, []string{"github copilot", "github copilot cli", "github-copilot"}, harness.Display{Name: "GitHub Copilot CLI", Label: "GitHub Copilot CLI"}},
		{ProviderQwen, []string{"qwen code", "qwen-code", "qwencode"}, harness.Display{Name: "Qwen Code", Label: "Qwen Code"}},
		{ProviderKiro, []string{"kiro-cli", "kiro cli"}, harness.Display{Name: "Kiro", Label: "Kiro"}},
		{ProviderCline, []string{"cline-cli", "cline cli"}, harness.Display{Name: "Cline", Label: "Cline"}},
	}

	reg := NewHarnessRegistry(RegistryOptions{DisableWSLProbe: true})
	t.Cleanup(func() { _ = reg.Close(context.Background()) })

	seen := map[harness.ID]bool{}
	for _, tc := range cases {
		t.Run(string(tc.provider), func(t *testing.T) {
			id := harness.ID(tc.provider)
			adapter, err := reg.Resolve(string(id))
			if err != nil {
				t.Fatalf("Resolve(%s): %v", id, err)
			}
			if seen[adapter.ID()] {
				t.Fatalf("adapter %q is not distinct from another provider", adapter.ID())
			}
			seen[adapter.ID()] = true
			if adapter.ID() != id {
				t.Fatalf("ID = %q, want %q", adapter.ID(), id)
			}
			if adapter.Display() != tc.display {
				t.Fatalf("Display = %+v, want %+v", adapter.Display(), tc.display)
			}
			if got := adapter.Aliases(); !reflect.DeepEqual(got, tc.aliases) {
				t.Fatalf("Aliases = %v, want %v", got, tc.aliases)
			}
			for _, alias := range tc.aliases {
				if ParseProvider(alias) != tc.provider {
					t.Fatalf("ParseProvider(%q) = %q, want %q", alias, ParseProvider(alias), tc.provider)
				}
				found, err := reg.Resolve(strings.ToUpper(alias))
				if err != nil || found != adapter {
					t.Fatalf("Resolve(%q) = %v, %v; want %q adapter", alias, found, err, tc.provider)
				}
			}
			caps := adapter.Capabilities()
			if !caps.Sessions.Resume || !caps.Sessions.Fork || !caps.Sessions.RequireExistingResume {
				t.Fatalf("session capabilities = %+v", caps.Sessions)
			}
			if caps.Controls.Steer != (tc.provider == ProviderOhMyPi) || caps.Controls.StopTask {
				t.Fatalf("control capabilities = %+v", caps.Controls)
			}
			if !caps.Commands.Discovery {
				t.Fatal("Commands.Discovery = false")
			}
			if !caps.Interactions.Approvals || !caps.Interactions.Questions || caps.Interactions.OutOfBand {
				t.Fatalf("interaction capabilities = %+v", caps.Interactions)
			}
			if caps.NativeSessions.List || !caps.NativeSessions.Export {
				t.Fatalf("native session capabilities = %+v", caps.NativeSessions)
			}
			if !caps.Inputs.Images || !caps.Inputs.Files || caps.Inputs.ExtraDirs ||
				!caps.Inputs.MCPServers || !caps.Inputs.Handoff || !caps.Inputs.Usage ||
				caps.Inputs.ContextWindow != (tc.provider == ProviderCodeBuddy) {
				t.Fatalf("input capabilities = %+v", caps.Inputs)
			}
		})
	}
	all := reg.All()
	registered := 0
	for _, adapter := range all {
		if seen[adapter.ID()] {
			registered++
		}
	}
	if registered != len(cases) {
		t.Fatalf("registered %d ACP CLI adapters, want %d", registered, len(cases))
	}
}

func TestACPCLIAdapterDuplicateRegistrationPanics(t *testing.T) {
	// Literal 7-provider list is intentionally independent of acpCLIAdapterSpecs to catch accidental deletions.
	providers := []Provider{
		ProviderOhMyPi,
		ProviderCodeBuddy,
		ProviderCursor,
		ProviderCopilot,
		ProviderQwen,
		ProviderKiro,
		ProviderCline,
	}
	for _, provider := range providers {
		t.Run(string(provider), func(t *testing.T) {
			defer func() {
				r := recover()
				if r == nil {
					t.Fatalf("registerHarnessAdapter(%q) did not panic", provider)
				}
				msg, ok := r.(string)
				if !ok || !strings.Contains(msg, "duplicate harness adapter registration") {
					t.Fatalf("panic = %v, want duplicate harness adapter registration", r)
				}
			}()
			registerHarnessAdapter(harness.ID(provider), func(rt *adapterRuntime) harness.Adapter {
				return newACPCLIAdapterFor(provider, acpCLIAdapterOptions{runtime: rt})
			})
		})
	}
}

func TestACPLIStrictResumeForkAndLegacyRequestMapping(t *testing.T) {
	workspace := t.TempDir()
	var (
		mu        sync.Mutex
		captured  []RunRequest
		startCall atomic.Int32
	)
	adapter := newACPCLIAdapterFor(ProviderOhMyPi, acpCLIAdapterOptions{
		runtime: &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/omp", nil }},
		start: func(_ context.Context, _ CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			startCall.Add(1)
			mu.Lock()
			captured = append(captured, req)
			copied := req
			mu.Unlock()
			if copied.Prompt == "learn" {
				onEvent(Event{Kind: EventSession, SessionID: "learned-session"})
			}
			if copied.Prompt == "goal" {
				onEvent(Event{Kind: EventSession, SessionID: "goal-session"})
				onEvent(Event{Kind: EventGoal, SessionID: "goal-session", Goal: &Goal{Objective: "Ship it", Status: "active", Checks: 2}})
			}
			return NewRunHandle(func() {}, closedDone()), nil
		},
	})
	ctx := context.Background()
	lastReq := func() RunRequest {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(captured) == 0 {
			t.Fatal("start was not called")
		}
		return captured[len(captured)-1]
	}

	// Strict resume/fork failures are synchronous and never call the backend.
	for _, mode := range []harness.SessionMode{harness.SessionResume, harness.SessionFork} {
		emitted := 0
		run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "missing",
			Session: harness.SessionIntent{
				Mode:            mode,
				Ref:             harness.SessionRef{Harness: "ohmypi", ID: "missing-session"},
				RequireExisting: true,
			},
		}, func(harness.Event) { emitted++ })
		if run != nil || !errors.Is(err, harness.ErrSessionNotFound) || emitted != 0 {
			t.Fatalf("strict %s = %v, %v, events=%d; want ErrSessionNotFound", mode, run, err, emitted)
		}
	}
	if startCall.Load() != 0 {
		t.Fatalf("strict failure started backend %d times", startCall.Load())
	}

	// Malformed session refs fail synchronously.
	for _, intent := range []harness.SessionIntent{
		{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "cursor", ID: "s"}},
		{Mode: harness.SessionFork, Ref: harness.SessionRef{Harness: "ohmypi"}},
		{Mode: harness.SessionMode("bogus")},
	} {
		if _, err := adapter.BeginTurn(ctx, harness.TurnRequest{WorkspaceDir: workspace, Prompt: "x", Session: intent}, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidSession) {
			t.Fatalf("session %+v error = %v, want ErrInvalidSession", intent, err)
		}
	}

	// A learned session enables strict resume/fork and preserves legacy fields.
	run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "learn",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("learn turn: %v", err)
	}
	<-run.Done()

	run, err = adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "goal",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("goal turn: %v", err)
	}
	<-run.Done()

	png := base64.StdEncoding.EncodeToString([]byte("synthetic-image"))
	imgPath := filepath.Join(workspace, "shot.png")
	pngBytes, _ := base64.StdEncoding.DecodeString(png)
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(workspace, "notes.txt")
	if err := os.WriteFile(notePath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []harness.SessionMode{harness.SessionResume, harness.SessionFork} {
		run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
			ThreadID:     "thread-1",
			WorkspaceDir: workspace,
			Prompt:       "continue",
			Attachments: []harness.Attachment{
				{Kind: harness.AttachmentImage, Path: imgPath, Name: "shot.png", MIMEType: "image/png"},
				{Kind: harness.AttachmentFile, Path: notePath, Name: "notes.txt", MIMEType: "text/plain"},
			},
			MCPServers:     []harness.MCPServer{{"name": "synthetic"}},
			Model:          "Default (CLI)",
			Effort:         "extra-high",
			PermissionMode: "read-only",
			Session: harness.SessionIntent{
				Mode:            mode,
				Ref:             harness.SessionRef{Harness: "ohmypi", ID: "goal-session"},
				RequireExisting: true,
			},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("%s turn: %v", mode, err)
		}
		<-run.Done()
		got := lastReq()
		if got.Provider != ProviderOhMyPi || got.WorktreePath != workspace || got.ThreadID != "thread-1" {
			t.Fatalf("%s request identity = %+v", mode, got)
		}
		if got.SessionID != "goal-session" || !got.RequireResume || got.ForkSession != (mode == harness.SessionFork) {
			t.Fatalf("%s session fields = %+v", mode, got)
		}
		if got.Mode != ModePlan || got.Model != "" || got.Effort != "xhigh" {
			t.Fatalf("%s normalized fields = %+v", mode, got)
		}
		if !reflect.DeepEqual(got.Images, []string{imgPath}) || !reflect.DeepEqual(got.Files, []string{notePath}) {
			t.Fatalf("%s attachments = images %v files %v", mode, got.Images, got.Files)
		}
		if !strings.Contains(got.Prompt, "[Attached image: "+imgPath+"]") || !strings.Contains(got.Prompt, "[Attached file: "+notePath+"]") {
			t.Fatalf("%s prompt = %q", mode, got.Prompt)
		}
		if len(got.MCPServers) != 1 || got.MCPServers[0]["name"] != "synthetic" {
			t.Fatalf("%s mcp = %+v", mode, got.MCPServers)
		}
		if mode == harness.SessionResume {
			if got.SessionGoal == nil || got.SessionGoal.Objective != "Ship it" || got.SessionGoal.Checks != 2 {
				t.Fatalf("resume SessionGoal = %+v", got.SessionGoal)
			}
		} else if got.SessionGoal != nil {
			t.Fatalf("fork SessionGoal = %+v, want nil", got.SessionGoal)
		}
	}

	// Non-strict resume passes through without a local session check.
	run, err = adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "resume unchecked",
		Session: harness.SessionIntent{
			Mode: harness.SessionResume,
			Ref:  harness.SessionRef{Harness: "ohmypi", ID: "not-learned"},
		},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("non-strict resume: %v", err)
	}
	<-run.Done()
	if got := lastReq(); got.SessionID != "not-learned" || got.RequireResume || got.ForkSession {
		t.Fatalf("non-strict legacy req = %+v", got)
	}
}

func TestACPLISlashReviewCommandsAndGoalMetadata(t *testing.T) {
	workspace := t.TempDir()
	var (
		mu           sync.Mutex
		captured     []RunRequest
		emitCommands []SlashCommand
	)
	adapter := newACPCLIAdapterFor(ProviderCopilot, acpCLIAdapterOptions{
		runtime: &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/copilot", nil }},
		start: func(_ context.Context, _ CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			mu.Lock()
			captured = append(captured, req)
			commands := append([]SlashCommand(nil), emitCommands...)
			mu.Unlock()
			if len(commands) > 0 {
				onEvent(Event{Kind: EventCommands, Commands: commands})
			}
			return NewRunHandle(func() {}, closedDone()), nil
		},
	})
	ctx := context.Background()

	// Initial command catalog exposes only the neutral review builtin.
	commands, err := adapter.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: workspace})
	if err != nil || len(commands) != 1 || commands[0].Name != "review" || commands[0].Builtin != "review" || commands[0].Trigger != "/" {
		t.Fatalf("initial commands = %+v, %v", commands, err)
	}

	// /review uses the neutral fallback unless the provider advertises a native review.
	run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "/review focus on tests",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("review turn: %v", err)
	}
	<-run.Done()
	mu.Lock()
	got := captured[len(captured)-1]
	mu.Unlock()
	if got.Prompt != acpCLIReviewPrompt+"\n\nfocus on tests" {
		t.Fatalf("review prompt = %q", got.Prompt)
	}

	// Copilot's autopilot alias is tagged as the goal builtin, and review is appended.
	mu.Lock()
	emitCommands = []SlashCommand{{Name: "autopilot", Description: "Goal alias"}}
	mu.Unlock()
	events := []harness.Event{}
	run, err = adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "advertise",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(ev harness.Event) { events = append(events, ev) })
	if err != nil {
		t.Fatalf("advertise turn: %v", err)
	}
	<-run.Done()
	if len(events) != 1 {
		t.Fatalf("advertise events = %#v", events)
	}
	changed, ok := events[0].(harness.CommandsChanged)
	if !ok || len(changed.Commands) != 2 {
		t.Fatalf("changed = %#v", events[0])
	}
	if changed.Commands[0].Name != "autopilot" || changed.Commands[0].Builtin != "goal" || changed.Commands[0].Trigger != "/" ||
		changed.Commands[1].Name != "review" || changed.Commands[1].Builtin != "review" {
		t.Fatalf("augmented commands = %+v", changed.Commands)
	}
	commands, err = adapter.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: workspace})
	if err != nil || !reflect.DeepEqual(commands, changed.Commands) {
		t.Fatalf("cached commands = %+v, %v", commands, err)
	}
	catalog, err := adapter.Catalog(ctx, harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if catalog.Goal.Command != "autopilot" || len(catalog.Goal.Controls) != 1 ||
		catalog.Goal.Controls[0].Action != "off" || catalog.Goal.Controls[0].LabelKey != "goal.off" ||
		catalog.Goal.Controls[0].Command != "/goal off" {
		t.Fatalf("goal support = %+v", catalog.Goal)
	}

	// /autopilot is preserved for the ACP goal preparer.
	run, err = adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "/autopilot off",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("autopilot turn: %v", err)
	}
	<-run.Done()
	mu.Lock()
	got = captured[len(captured)-1]
	mu.Unlock()
	if got.Prompt != "/autopilot off" {
		t.Fatalf("goal alias prompt changed to %q", got.Prompt)
	}

	// A native review command suppresses the fallback expansion.
	mu.Lock()
	emitCommands = []SlashCommand{{Name: "review", Description: "Native review"}}
	mu.Unlock()
	run, err = adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "advertise native",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("native review advertise: %v", err)
	}
	<-run.Done()
	run, err = adapter.BeginTurn(ctx, harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "/review please",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("native review turn: %v", err)
	}
	<-run.Done()
	mu.Lock()
	got = captured[len(captured)-1]
	mu.Unlock()
	if got.Prompt != "/review please" {
		t.Fatalf("native review prompt rewritten: %q", got.Prompt)
	}
}

func TestACPLICatalogNormalizationAndWorkspaceModes(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()

	t.Run("cursor", func(t *testing.T) {
		adapter := newACPCLIAdapterFor(ProviderCursor, acpCLIAdapterOptions{
			runtime:   &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/cursor-agent", nil }},
			synthetic: newScriptedHarnessDriver(),
		})
		catalog, err := adapter.Catalog(ctx, harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatal(err)
		}
		byID := map[harness.PermissionModeID]harness.PermissionModeOption{}
		for _, mode := range catalog.PermissionModes {
			byID[mode.ID] = mode
		}
		if len(catalog.PermissionModes) != 3 || !byID["agent"].Default || !byID["ask"].ReadOnly || !byID["plan"].ReadOnly {
			t.Fatalf("cursor permission modes = %+v", catalog.PermissionModes)
		}
		for raw, want := range map[harness.PermissionModeID]harness.PermissionModeID{
			"read-only": "ask", "readonly": "ask", "cursor-agent": "agent", "auto": "agent", "plan": "plan",
		} {
			req := harness.TurnRequest{
				WorkspaceDir: workspace, Prompt: "x", PermissionMode: raw,
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}
			if _, err := adapter.BeginTurn(ctx, req, func(harness.Event) {}); err != nil {
				t.Fatalf("normalize permission %q: %v", raw, err)
			}
			recorded, ok := adapter.synthetic.(*scriptedHarnessDriver).LastTurnRequest()
			if !ok || recorded.PermissionMode != want {
				t.Fatalf("permission %q normalized to %q, want %q", raw, recorded.PermissionMode, want)
			}
		}
	})

	t.Run("workspace_modes", func(t *testing.T) {
		for _, provider := range []Provider{
			ProviderCopilot,
			ProviderQwen,
			ProviderKiro,
			ProviderCline,
		} {
			t.Run(string(provider), func(t *testing.T) {
				driver := newScriptedHarnessDriver()
				adapter := newACPCLIAdapterFor(provider, acpCLIAdapterOptions{
					runtime:   &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/x", nil }},
					synthetic: driver,
					fetchModes: func(context.Context, string) ([]PermissionOption, error) {
						return []PermissionOption{
							{ID: "ask", Label: "Workspace Ask"},
							{ID: "plan", Label: "Workspace Plan"},
							{ID: "act", Label: "Act"},
							{ID: "reviewer", Label: "Reviewer"},
						}, nil
					},
				})
				catalog, err := adapter.Catalog(ctx, harness.CatalogScope{WorkspaceDir: workspace})
				if err != nil {
					t.Fatal(err)
				}
				byID := map[harness.PermissionModeID]harness.PermissionModeOption{}
				defaults := 0
				for _, mode := range catalog.PermissionModes {
					byID[mode.ID] = mode
					if mode.Default {
						defaults++
					}
				}
				namespacedAct := harness.PermissionModeID(string(provider) + ":act")
				namespacedReviewer := harness.PermissionModeID(string(provider) + ":reviewer")
				if defaults != 1 || !byID["ask"].Default || !byID["plan"].ReadOnly || byID[namespacedAct].ReadOnly || byID[namespacedReviewer].Label != "Reviewer" {
					t.Fatalf("workspace modes = %+v", catalog.PermissionModes)
				}
				if provider == ProviderCline && byID["cline:act"].Label != "Act" {
					t.Fatalf("cline static act mode = %+v", catalog.PermissionModes)
				}
				for raw, want := range map[harness.PermissionModeID]harness.PermissionModeID{
					"read-only":                     "plan",
					"readonly":                      "plan",
					"default":                       "ask",
					namespacedAct:                   namespacedAct,
					namespacedReviewer:              namespacedReviewer,
					harness.PermissionModeID("act"): namespacedAct,
				} {
					req := harness.TurnRequest{
						WorkspaceDir: workspace, Prompt: "x", PermissionMode: raw,
						Session: harness.SessionIntent{Mode: harness.SessionNew},
					}
					if _, err := adapter.BeginTurn(ctx, req, func(harness.Event) {}); err != nil {
						t.Fatalf("normalize permission %q: %v", raw, err)
					}
					recorded, ok := driver.LastTurnRequest()
					if !ok || recorded.PermissionMode != want {
						t.Fatalf("permission %q normalized to %q, want %q", raw, recorded.PermissionMode, want)
					}
				}
			})
		}
	})

	t.Run("codebuddy", func(t *testing.T) {
		driver := newScriptedHarnessDriver()
		adapter := newACPCLIAdapterFor(ProviderCodeBuddy, acpCLIAdapterOptions{
			runtime:   &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/codebuddy", nil }},
			synthetic: driver,
			fetchModels: func(context.Context, string) ([]ModelChoice, error) {
				return []ModelChoice{{Label: "Default (CLI)"}}, nil
			},
		})
		catalog, err := adapter.Catalog(ctx, harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatal(err)
		}
		if len(catalog.ContextWindows) != 2 || catalog.ContextWindows[0].ID != "200000" || catalog.ContextWindows[1].ID != "1000000" {
			t.Fatalf("context windows = %+v", catalog.ContextWindows)
		}
		for raw, want := range map[harness.PermissionModeID]harness.PermissionModeID{
			"manual": "default", "accept-edits": "acceptEdits", "accept_edits": "acceptEdits", "readonly": "plan",
		} {
			req := harness.TurnRequest{
				WorkspaceDir: workspace, Prompt: "x", PermissionMode: raw,
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}
			if _, err := adapter.BeginTurn(ctx, req, func(harness.Event) {}); err != nil {
				t.Fatalf("normalize permission %q: %v", raw, err)
			}
			recorded, _ := driver.LastTurnRequest()
			if recorded.PermissionMode != want {
				t.Fatalf("permission %q normalized to %q, want %q", raw, recorded.PermissionMode, want)
			}
		}
		for raw, want := range map[harness.ContextWindowID]harness.ContextWindowID{
			"200K": "200000", "1M": "1000000", "1000000": "1000000",
		} {
			req := harness.TurnRequest{
				WorkspaceDir: workspace, Prompt: "x", ContextWindow: raw,
				Session: harness.SessionIntent{Mode: harness.SessionNew},
			}
			if _, err := adapter.BeginTurn(ctx, req, func(harness.Event) {}); err != nil {
				t.Fatalf("normalize context %q: %v", raw, err)
			}
			recorded, _ := driver.LastTurnRequest()
			if recorded.ContextWindow != want {
				t.Fatalf("context %q normalized to %q, want %q", raw, recorded.ContextWindow, want)
			}
		}
	})

	t.Run("goal_metadata", func(t *testing.T) {
		for _, tc := range []struct {
			provider Provider
			command  string
			actions  []string
		}{
			{ProviderOhMyPi, "goal", []string{"status", "pause", "resume", "clear"}},
			{ProviderCodeBuddy, "goal", []string{"status", "clear"}},
			{ProviderCursor, "", nil},
			{ProviderCopilot, "autopilot", []string{"off"}},
			{ProviderQwen, "goal", []string{"status", "pause", "resume", "clear"}},
			{ProviderKiro, "goal", []string{"clear"}},
			{ProviderCline, "goal", []string{"status", "off"}},
		} {
			t.Run(string(tc.provider), func(t *testing.T) {
				adapter := newACPCLIAdapterFor(tc.provider, acpCLIAdapterOptions{
					runtime:   &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/x", nil }},
					synthetic: newScriptedHarnessDriver(),
				})
				catalog, err := adapter.Catalog(ctx, harness.CatalogScope{WorkspaceDir: workspace})
				if err != nil {
					t.Fatal(err)
				}
				if catalog.Goal.Command != tc.command {
					t.Fatalf("goal command = %q, want %q", catalog.Goal.Command, tc.command)
				}
				var actions []string
				for _, control := range catalog.Goal.Controls {
					actions = append(actions, control.Action)
					if control.LabelKey == "" || control.Command == "" {
						t.Fatalf("incomplete goal control %+v", control)
					}
				}
				if !reflect.DeepEqual(actions, tc.actions) {
					t.Fatalf("goal actions = %v, want %v", actions, tc.actions)
				}
			})
		}
	})

	t.Run("invalid_options", func(t *testing.T) {
		adapter := newACPCLIAdapterFor(ProviderOhMyPi, acpCLIAdapterOptions{
			runtime:   &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/omp", nil }},
			synthetic: newScriptedHarnessDriver(),
		})
		for name, mutate := range map[string]func(*harness.TurnRequest){
			"model":        func(r *harness.TurnRequest) { r.Model = "not-a-model" },
			"effort":       func(r *harness.TurnRequest) { r.Effort = "not-an-effort" },
			"mode":         func(r *harness.TurnRequest) { r.PermissionMode = "not-a-mode" },
			"service_tier": func(r *harness.TurnRequest) { r.ServiceTier = "not-a-tier" },
			"attachment":   func(r *harness.TurnRequest) { r.Attachments = []harness.Attachment{{Kind: "unknown"}} },
		} {
			t.Run(name, func(t *testing.T) {
				req := harness.TurnRequest{
					WorkspaceDir: workspace, Prompt: "x",
					Session: harness.SessionIntent{Mode: harness.SessionNew},
				}
				mutate(&req)
				if _, err := adapter.BeginTurn(ctx, req, func(harness.Event) {}); !errors.Is(err, harness.ErrInvalidOption) {
					t.Fatalf("error = %v, want ErrInvalidOption", err)
				}
			})
		}
	})
}

func TestACPLILegacyInteractionsHandoffAndExport(t *testing.T) {
	workspace := t.TempDir()
	t.Run("interactions", func(t *testing.T) {
		var (
			mu             sync.Mutex
			approvalResult ApprovalDecision
			approvalSet    bool
		)
		responder := newRecordingQuestionResponder()
		done := make(chan struct{})
		adapter := newACPCLIAdapterFor(ProviderOhMyPi, acpCLIAdapterOptions{
			runtime: &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/omp", nil }},
			start: func(_ context.Context, _ CLIStatus, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
				onEvent(Event{Kind: EventSession, SessionID: "interaction-session"})
				onEvent(Event{Kind: EventApproval,
					ToolID: "tool-1", ApprovalID: "ap-1", ApprovalHeadline: "Run synthetic?",
					ApprovalRisk: "high", ApprovalNote: "note",
					ApprovalParams:  []ApprovalParam{{Key: "Command", Value: "echo synthetic"}},
					ApprovalOptions: []ApprovalDecision{ApprovalAllowOnce, ApprovalAllowAlways, ApprovalDeny},
				})
				onEvent(Event{Kind: EventQuestions,
					ToolID: "tool-2", QuestionID: "q-1",
					Questions: []QuestionItem{{
						Prompt: "Pick one", Required: true, HasOther: true,
						Options: []QuestionOption{buildQuestionOption(1, "One"), buildQuestionOption(2, "Two")},
					}},
					QuestionRequest: responder,
				})
				return NewInteractiveRunHandle(func() {}, done, func(id string, decision ApprovalDecision) bool {
					mu.Lock()
					approvalResult, approvalSet = decision, true
					mu.Unlock()
					return id == "ap-1"
				}), nil
			},
		})
		ctx := context.Background()
		var events []harness.Event
		run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
			ThreadID: "thread-i", WorkspaceDir: workspace, Prompt: "ask",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) { events = append(events, ev) })
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		var approvalReq, questionReq *harness.InteractionRequest
		for i := range events {
			requested, ok := events[i].(harness.InteractionRequested)
			if !ok {
				continue
			}
			switch requested.Request.Kind {
			case harness.InteractionApproval:
				copied := requested.Request
				approvalReq = &copied
			case harness.InteractionQuestion:
				copied := requested.Request
				questionReq = &copied
			}
		}
		if approvalReq == nil || questionReq == nil {
			t.Fatalf("missing interactions in %#v", events)
		}
		if approvalReq.ThreadID != "thread-i" || approvalReq.Approval.ToolID != "tool-1" ||
			approvalReq.Approval.Headline != "Run synthetic?" || len(approvalReq.Approval.Options) != 3 {
			t.Fatalf("approval request = %+v", approvalReq)
		}
		if questionReq.Question == nil || len(questionReq.Question.Items) != 1 || !questionReq.Question.CanCancel {
			t.Fatalf("question request = %+v", questionReq)
		}
		if _, err := adapter.ResolveInteraction(ctx, approvalReq.Ref, harness.InteractionResponse{}); !errors.Is(err, harness.ErrInvalidInteraction) {
			t.Fatalf("empty resolution error = %v", err)
		}
		status, err := adapter.ResolveInteraction(ctx, approvalReq.Ref, harness.InteractionResponse{
			Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowAlways},
		})
		if err != nil || status != harness.ResolutionAccepted {
			t.Fatalf("approval resolve = %q, %v", status, err)
		}
		mu.Lock()
		gotDecision, gotSet := approvalResult, approvalSet
		mu.Unlock()
		if !gotSet || gotDecision != ApprovalAllowAlways {
			t.Fatalf("legacy approval decision = %v, set=%v", gotDecision, gotSet)
		}
		status, err = adapter.ResolveInteraction(ctx, questionReq.Ref, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{1}}}},
		})
		if err != nil || status != harness.ResolutionAccepted {
			t.Fatalf("question resolve = %q, %v", status, err)
		}
		if calls, answers := responder.snapshot(); calls != 1 || len(answers) != 1 || !reflect.DeepEqual(answers[0].Selected, []int{1}) {
			t.Fatalf("legacy question reply = calls %d answers %+v", calls, answers)
		}
		status, err = adapter.ResolveInteraction(ctx, approvalReq.Ref, harness.InteractionResponse{
			Approval: &harness.ApprovalResponse{Decision: harness.ApprovalDeny},
		})
		if err != nil || status != harness.ResolutionAlreadyResolved {
			t.Fatalf("idempotent resolve = %q, %v", status, err)
		}
		status, err = adapter.ResolveInteraction(ctx, harness.InteractionRef{Harness: "ohmypi", ID: "missing"}, harness.InteractionResponse{
			Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
		})
		if err != nil || status != harness.ResolutionNotFound {
			t.Fatalf("missing resolve = %q, %v", status, err)
		}
		close(done)
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("completion = %+v", completion)
		}
		closed := map[harness.InteractionRef]bool{}
		for _, ev := range events {
			if c, ok := ev.(harness.InteractionClosed); ok {
				closed[c.Ref] = true
			}
		}
		if !closed[approvalReq.Ref] || !closed[questionReq.Ref] {
			t.Fatalf("interaction closed events = %+v", closed)
		}
	})

	t.Run("handoff", func(t *testing.T) {
		var (
			mu       sync.Mutex
			captured RunRequest
			handle   *RunHandle
		)
		done := make(chan struct{})
		adapter := newACPCLIAdapterFor(ProviderOhMyPi, acpCLIAdapterOptions{
			runtime: &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/omp", nil }},
			start: func(_ context.Context, _ CLIStatus, req RunRequest, _ func(Event)) (*RunHandle, error) {
				mu.Lock()
				captured = req
				mu.Unlock()
				handle = NewRunHandle(func() {}, done)
				return handle, nil
			},
		})
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "continue from handoff",
			Handoff: &harness.HandoffContext{
				Turns: []harness.SessionTurn{
					{IsUser: true, Text: "prior question"},
					{IsUser: false, Text: "prior answer", Reasoning: []string{"thought"}},
				},
				Note: "keep this context",
			},
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		mu.Lock()
		got := captured
		mu.Unlock()
		if got.HandoffSnapshot != "" || len(got.Files) != 1 || !strings.HasPrefix(got.Prompt, "Additional history for reference only") {
			t.Fatalf("handoff request = %+v", got)
		}
		handoffPath := got.Files[0]
		if strings.HasPrefix(handoffPath, workspace+string(filepath.Separator)) {
			t.Fatalf("handoff file created inside workspace: %s", handoffPath)
		}
		raw, err := os.ReadFile(handoffPath)
		if err != nil {
			t.Fatalf("read handoff file: %v", err)
		}
		for _, want := range []string{"## User", "prior question", "## Assistant", "prior answer", "[reasoning] thought", "## Note", "keep this context"} {
			if !strings.Contains(string(raw), want) {
				t.Fatalf("handoff snapshot missing %q:\n%s", want, raw)
			}
		}
		close(done)
		if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
			t.Fatalf("completion = %+v", completion)
		}
		if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
			t.Fatalf("handoff temp file was not cleaned up: %v", err)
		}
	})

	t.Run("export_session", func(t *testing.T) {
		driver := newScriptedHarnessDriver()
		session := harness.SessionRef{Harness: "cursor", ID: "native-export-1"}
		driver.QueueTurn(harnesstest.TurnScript{
			Events:     []harness.Event{harness.SessionBound{Session: session}},
			Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
		})
		var (
			mu         sync.Mutex
			historyReq SessionHistoryRequest
			loadErr    error
			legacy     SessionTranscript
		)
		adapter := newACPCLIAdapterFor(ProviderCursor, acpCLIAdapterOptions{
			runtime:   &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/cursor-agent", nil }},
			synthetic: driver,
			loadTranscript: func(_ context.Context, req SessionHistoryRequest) (SessionTranscript, error) {
				mu.Lock()
				historyReq = req
				err := loadErr
				tr := legacy
				mu.Unlock()
				return tr, err
			},
		})
		ctx := context.Background()
		if _, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: workspace}); !errors.Is(err, harness.ErrUnsupported) {
			t.Fatalf("ListNativeSessions error = %v, want ErrUnsupported", err)
		}
		run, err := adapter.BeginTurn(ctx, harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "seed",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("seed turn: %v", err)
		}
		<-run.Done()

		mu.Lock()
		legacy = SessionTranscript{
			SessionID: session.ID,
			Turns: []SessionTurn{
				{IsUser: true, Text: "Hello exported synthetic"},
				{
					Text:      "Done exported synthetic",
					Reasoning: []string{"export reasoning"},
					Tools: []SessionToolCall{{
						ID: "tool-1", Kind: "command", Action: ToolActionCommand,
						Target: "echo export", Summary: "Run echo", Label: "Command", Detail: "output",
					}},
					Usage: &UsageStats{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
				},
			},
		}
		mu.Unlock()
		tr, err := adapter.ExportSession(ctx, session)
		if err != nil {
			t.Fatalf("ExportSession: %v", err)
		}
		mu.Lock()
		gotHistory := historyReq
		mu.Unlock()
		if gotHistory.Provider != ProviderCursor || gotHistory.WorktreePath != workspace || gotHistory.SessionID != session.ID {
			t.Fatalf("history request = %+v", gotHistory)
		}
		if tr.Ref != session || tr.Title != "Hello exported synthetic" || len(tr.Turns) != 2 {
			t.Fatalf("transcript = %+v", tr)
		}
		assistant := tr.Turns[1]
		if assistant.IsUser || assistant.Text != "Done exported synthetic" ||
			!reflect.DeepEqual(assistant.Reasoning, []string{"export reasoning"}) ||
			len(assistant.Tools) != 1 || assistant.Tools[0].Action != harness.ToolActionCommand ||
			assistant.Usage == nil || assistant.Usage.TotalTokens != 15 {
			t.Fatalf("assistant turn = %+v", assistant)
		}
		for _, bad := range []harness.SessionRef{
			{Harness: "cursor", ID: ""},
			{Harness: "ohmypi", ID: session.ID},
			{Harness: "cursor", ID: "bad/id"},
		} {
			if _, err := adapter.ExportSession(ctx, bad); !errors.Is(err, harness.ErrInvalidSession) {
				t.Fatalf("malformed export %+v error = %v", bad, err)
			}
		}
		for _, wantErr := range []error{harness.ErrSessionNotFound, os.ErrNotExist, errors.New("Session not found on server")} {
			mu.Lock()
			loadErr = wantErr
			mu.Unlock()
			if _, err := adapter.ExportSession(ctx, session); !errors.Is(err, harness.ErrSessionNotFound) {
				t.Fatalf("loader error %v mapped to %v, want ErrSessionNotFound", wantErr, err)
			}
		}
	})
}

func TestACPLILegacySessionConfigNormalizesWorkspaceModes(t *testing.T) {
	workspace := t.TempDir()
	adapter := newACPCLIAdapterFor(ProviderCline, acpCLIAdapterOptions{
		runtime: &adapterRuntime{resolveCLI: func(string) (string, error) { return "/synthetic/bin/cline", nil }},
		start: func(_ context.Context, _ CLIStatus, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
			onEvent(Event{Kind: EventSession, SessionID: "cline-session"})
			onEvent(Event{Kind: EventSessionConfig, SessionID: "cline-session", SessionConfig: &SessionConfig{
				Mode: "act",
				Modes: []PermissionOption{
					{ID: "act", Label: "Act", Current: true},
					{ID: "plan", Label: "Plan"},
				},
			}})
			return NewRunHandle(func() {}, closedDone()), nil
		},
	})
	var configs []harness.SessionConfigChanged
	run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "x",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(ev harness.Event) {
		if config, ok := ev.(harness.SessionConfigChanged); ok {
			configs = append(configs, config)
		}
	})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	<-run.Done()
	if len(configs) != 1 {
		t.Fatalf("config events = %+v", configs)
	}
	config := configs[0]
	if config.Session.ID != "cline-session" || config.CurrentPermissionMode != "cline:act" {
		t.Fatalf("session config identity = %+v", config)
	}
	if len(config.PermissionModes) != 2 ||
		config.PermissionModes[0].ID != "cline:act" || config.PermissionModes[0].Label != "Act" ||
		config.PermissionModes[1].ID != "plan" || config.PermissionModes[1].Label != "Plan" || !config.PermissionModes[1].ReadOnly {
		t.Fatalf("normalized modes = %+v", config.PermissionModes)
	}
}

func TestACPLIAdapterDefaultStartPreservesProviderProtocols(t *testing.T) {
	t.Run("kiro_execute_command", func(t *testing.T) {
		workspace := startACPSessionFixture(t, ProviderKiro, "kiro")
		bin, err := ResolveCLI(BinaryName(ProviderKiro))
		if err != nil {
			t.Fatal(err)
		}
		runner := NewExecRunner()
		t.Cleanup(runner.Close)
		adapter := newACPCLIAdapterFor(ProviderKiro, acpCLIAdapterOptions{
			runtime: &adapterRuntime{runner: runner, resolveCLI: func(string) (string, error) { return bin, nil }},
		})
		var text strings.Builder
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "kiro-thread", WorkspaceDir: workspace, Prompt: "/effort high",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) {
			if delta, ok := ev.(harness.TextDelta); ok {
				text.WriteString(delta.Text)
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
		case <-time.After(10 * time.Second):
			run.Cancel()
			t.Fatal("kiro command turn timed out")
		}
		if text.String() != "effort=high" {
			t.Fatalf("kiro command text = %q, want effort=high", text.String())
		}
	})

	t.Run("cline_plan_mode_command", func(t *testing.T) {
		workspace := startACPSessionFixture(t, ProviderCline, "cline")
		bin, err := ResolveCLI(BinaryName(ProviderCline))
		if err != nil {
			t.Fatal(err)
		}
		runner := NewExecRunner()
		t.Cleanup(runner.Close)
		adapter := newACPCLIAdapterFor(ProviderCline, acpCLIAdapterOptions{
			runtime: &adapterRuntime{runner: runner, resolveCLI: func(string) (string, error) { return bin, nil }},
		})
		var text strings.Builder
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "cline-thread", WorkspaceDir: workspace, Prompt: "/plan do mock",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) {
			if delta, ok := ev.(harness.TextDelta); ok {
				text.WriteString(delta.Text)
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
		case <-time.After(10 * time.Second):
			run.Cancel()
			t.Fatal("cline plan turn timed out")
		}
		if text.String() != "plan mock/short  do mock" {
			t.Fatalf("cline plan text = %q", text.String())
		}
	})

	t.Run("cursor_models_commands_and_effort", func(t *testing.T) {
		workspace := startACPSessionFixture(t, ProviderCursor, "cursor")
		bin, err := ResolveCLI(BinaryName(ProviderCursor))
		if err != nil {
			t.Fatal(err)
		}
		runner := NewExecRunner()
		t.Cleanup(runner.Close)
		adapter := newACPCLIAdapterFor(ProviderCursor, acpCLIAdapterOptions{
			runtime: &adapterRuntime{runner: runner, resolveCLI: func(string) (string, error) { return bin, nil }},
		})
		catalog, err := adapter.Catalog(context.Background(), harness.CatalogScope{WorkspaceDir: workspace})
		if err != nil {
			t.Fatalf("Catalog: %v", err)
		}
		foundModel := false
		for _, model := range catalog.Models {
			if model.ID == "mock-model" && model.DefaultEffort == "low" && len(model.Efforts) == 2 {
				foundModel = true
			}
		}
		if !foundModel {
			t.Fatalf("cursor models = %+v", catalog.Models)
		}
		var (
			mu       sync.Mutex
			commands []harness.Command
			text     strings.Builder
		)
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "cursor-thread", WorkspaceDir: workspace, Prompt: "List mock tasks",
			Model: "mock-model", Effort: "high", PermissionMode: "ask",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) {
			switch e := ev.(type) {
			case harness.CommandsChanged:
				mu.Lock()
				commands = e.Commands
				mu.Unlock()
			case harness.TextDelta:
				mu.Lock()
				text.WriteString(e.Text)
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
		case <-time.After(10 * time.Second):
			run.Cancel()
			t.Fatal("cursor turn timed out")
		}
		if text.String() != "ask mock-model high List mock tasks" {
			t.Fatalf("cursor text = %q", text.String())
		}
		mu.Lock()
		defer mu.Unlock()
		foundCommand := false
		for _, command := range commands {
			if command.Name == "Mock:Check" && command.InputHint == "target" {
				foundCommand = true
			}
		}
		if !foundCommand {
			t.Fatalf("cursor commands = %+v", commands)
		}
	})

	t.Run("cursor_export_session_replay", func(t *testing.T) {
		workspace := startACPSessionFixture(t, ProviderCursor, "cursor")
		bin, err := ResolveCLI(BinaryName(ProviderCursor))
		if err != nil {
			t.Fatal(err)
		}
		runner := NewExecRunner()
		t.Cleanup(runner.Close)
		adapter := newACPCLIAdapterFor(ProviderCursor, acpCLIAdapterOptions{
			runtime: &adapterRuntime{runner: runner, resolveCLI: func(string) (string, error) { return bin, nil }},
		})
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "export-thread", WorkspaceDir: workspace, Prompt: "seed export",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		select {
		case <-run.Done():
		case <-time.After(10 * time.Second):
			run.Cancel()
			t.Fatal("seed turn timed out")
		}
		ref := harness.SessionRef{Harness: "cursor", ID: "mock-acp-session"}
		transcript, err := adapter.ExportSession(context.Background(), ref)
		if err != nil {
			t.Fatalf("ExportSession: %v", err)
		}
		if transcript.Ref != ref || len(transcript.Turns) == 0 || !strings.Contains(transcript.Turns[0].Text, "mock replay") {
			t.Fatalf("export transcript = %+v", transcript)
		}
	})

	t.Run("ohmypi_native_steering", func(t *testing.T) {
		workspace := startACPSessionFixture(t, ProviderOhMyPi, "steering")
		bin, err := ResolveCLI(BinaryName(ProviderOhMyPi))
		if err != nil {
			t.Fatal(err)
		}
		runner := NewExecRunner()
		t.Cleanup(runner.Close)
		adapter := newACPCLIAdapterFor(ProviderOhMyPi, acpCLIAdapterOptions{
			runtime: &adapterRuntime{runner: runner, resolveCLI: func(string) (string, error) { return bin, nil }},
		})
		events := make(chan harness.Event, 32)
		run, err := adapter.BeginTurn(context.Background(), harness.TurnRequest{
			ThreadID: "omp-thread", WorkspaceDir: workspace, Prompt: "Inspect mock project",
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(ev harness.Event) { events <- ev })
		if err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		steered := false
		continued := false
		timeout := time.After(10 * time.Second)
		for done := false; !done; {
			select {
			case ev := <-events:
				switch e := ev.(type) {
				case harness.TextDelta:
					if e.Text == "mock turn ready" && !steered {
						if !run.Steer("Change mock target", nil) {
							t.Fatal("Steer returned false")
						}
						steered = true
					}
					continued = continued || strings.Contains(e.Text, "mock original turn continued")
				}
			case <-run.Done():
				done = true
			case <-timeout:
				run.Cancel()
				t.Fatal("ohmypi steering turn timed out")
			}
		}
		if !steered || !continued {
			t.Fatalf("steered=%v continued=%v", steered, continued)
		}
		if run.Steer("after done", nil) {
			t.Fatal("Steer returned true after completion")
		}
	})
}
