package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

func TestHarnessRegistryResolvesRegisteredClaudeAdapter(t *testing.T) {
	reg := NewHarnessRegistry(RegistryOptions{DisableWSLProbe: true})
	defer func() {
		if err := reg.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	adapter, err := reg.Resolve("claude")
	if err != nil {
		t.Fatalf("Resolve(claude): %v", err)
	}
	if adapter.ID() != harness.ID("claude") {
		t.Fatalf("ID = %q, want claude", adapter.ID())
	}
	for _, alias := range []string{"claude code", "Claude Code", " claude "} {
		found, err := reg.Resolve(alias)
		if err != nil || found != adapter {
			t.Fatalf("Resolve(%q) = %v, %v; want Claude adapter", alias, found, err)
		}
	}
	for _, unknown := range []string{"", "not-a-harness"} {
		if _, err := reg.Resolve(unknown); !errors.Is(err, harness.ErrUnknownHarness) {
			t.Fatalf("Resolve(%q) error = %v, want ErrUnknownHarness", unknown, err)
		}
	}
	if got := adapter.Display(); got.Name != "Claude" || got.Label != "Claude Code" {
		t.Fatalf("Display = %+v", got)
	}
	aliases := adapter.Aliases()
	if len(aliases) == 0 || slices.Contains(aliases, "claude") {
		t.Fatalf("Aliases = %v", aliases)
	}
	all := reg.All()
	if !slices.Contains(all, adapter) {
		t.Fatalf("All = %v, want Claude adapter included", all)
	}
}

func TestHarnessRegistrySortsAdaptersAndFansOutInteractions(t *testing.T) {
	fakeB := harnesstest.NewFake()
	fakeB.HarnessID = "b-harness"
	fakeB.AliasList = []string{"bee"}
	fakeA := harnesstest.NewFake()
	fakeA.HarnessID = "a-harness"
	fakeA.AliasList = []string{"aye"}

	reg := NewHarnessRegistry(RegistryOptions{Adapters: []harness.Adapter{fakeB, fakeA}, DisableWSLProbe: true})
	all := reg.All()
	if len(all) != 2 || all[0].ID() != "a-harness" || all[1].ID() != "b-harness" {
		t.Fatalf("All order = %v", []harness.ID{all[0].ID(), all[1].ID()})
	}
	if found, err := reg.Resolve("bee"); err != nil || found != fakeB {
		t.Fatalf("Resolve(bee) = %v, %v", found, err)
	}

	adapterCh := make(chan harness.InteractionRequest, 2)
	registryCh := make(chan harness.InteractionRequest, 2)
	unsubAdapter := fakeA.SubscribeInteractions(func(req harness.InteractionRequest) { adapterCh <- req })
	unsubRegistry := reg.SubscribeInteractions(func(req harness.InteractionRequest) { registryCh <- req })
	req := harness.InteractionRequest{
		Ref:      harness.InteractionRef{Harness: "a-harness", ID: "oob-test"},
		Kind:     harness.InteractionApproval,
		Approval: &harness.ApprovalRequest{ToolID: "tool-1", Headline: "Approve?"},
	}
	fakeA.PublishInteraction(req)
	for name, ch := range map[string]<-chan harness.InteractionRequest{"adapter": adapterCh, "registry": registryCh} {
		select {
		case got := <-ch:
			if got.Ref != req.Ref || got.Kind != req.Kind {
				t.Fatalf("%s got %+v", name, got)
			}
		default:
			t.Fatalf("%s did not receive published interaction", name)
		}
	}
	unsubAdapter()
	unsubRegistry()
	unsubAdapter()
	unsubRegistry()
	fakeA.PublishInteraction(req)
	select {
	case got := <-adapterCh:
		t.Fatalf("adapter received after unsubscribe: %+v", got)
	default:
	}
	select {
	case got := <-registryCh:
		t.Fatalf("registry received after unsubscribe: %+v", got)
	default:
	}

	if err := reg.Close(context.Background()); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := reg.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestHarnessRegistryHookTransportProviderRoutingAndHostHandler(t *testing.T) {
	var (
		mu         sync.Mutex
		hostEvents []HookEvent
	)
	reg := NewHarnessRegistry(RegistryOptions{
		HookPort:        "0",
		DisableWSLProbe: true,
		ResolveCLI:      func(string) (string, error) { return "/synthetic/bin/agent", nil },
		HookHandler: func(ev HookEvent) {
			mu.Lock()
			hostEvents = append(hostEvents, ev)
			mu.Unlock()
		},
	})
	defer func() { _ = reg.Close(context.Background()) }()

	requests := make(chan harness.InteractionRequest, 4)
	unsubscribe := reg.SubscribeInteractions(func(req harness.InteractionRequest) { requests <- req })
	defer unsubscribe()

	// Provider-qualified Codex hook routes only to the Codex adapter sink.
	codexURL := reg.HookURLFor("codex", "codex-thread")
	if codexURL == "" || !strings.Contains(codexURL, "provider=codex") {
		t.Fatalf("HookURLFor(codex) = %q", codexURL)
	}
	resultCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		payload := `{"hook_event_name":"PreToolUse","session_id":"hook-session","tool_name":"Bash","command":"rm -rf tmp"}`
		req, err := http.NewRequest(http.MethodPost, codexURL+"&wait=1", strings.NewReader(payload))
		if err != nil {
			errCh <- err
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			errCh <- err
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			errCh <- err
			return
		}
		resultCh <- string(body)
	}()
	var request harness.InteractionRequest
	select {
	case request = <-requests:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for provider-qualified hook approval")
	}
	if request.Ref.Harness != "codex" || request.ThreadID != "codex-thread" {
		t.Fatalf("provider-qualified hook request = %+v", request)
	}
	adapter, err := reg.Resolve("codex")
	if err != nil {
		t.Fatal(err)
	}
	status, err := adapter.ResolveInteraction(context.Background(), request.Ref, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
	})
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("resolve codex OOB approval = %q, %v", status, err)
	}
	select {
	case err := <-errCh:
		t.Fatalf("hook request failed: %v", err)
	case body := <-resultCh:
		if !strings.Contains(body, `"approve"`) {
			t.Fatalf("hook response = %q, want approve", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hook HTTP response")
	}

	// Non-blocking Stop/Notification hooks are not interaction requests and are
	// forwarded to the host-provided hook handler.
	resp, err := http.Post(reg.HookURLFor("claude", "thread-1"), "application/json", strings.NewReader(`{"event":"Notification","message":"desktop notice"}`))
	if err != nil {
		t.Fatalf("Notification hook POST: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Notification hook status = %d", resp.StatusCode)
	}
	resp, err = http.Post(reg.HookURLFor("codex", "thread-2"), "application/json", strings.NewReader(`{"event":"Stop","session_id":"sess"}`))
	if err != nil {
		t.Fatalf("Stop hook POST: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	mu.Lock()
	gotEvents := append([]HookEvent(nil), hostEvents...)
	mu.Unlock()
	if len(gotEvents) != 2 {
		t.Fatalf("host hook events = %+v, want Notification and Stop", gotEvents)
	}
	if gotEvents[0].EventName != "Notification" || gotEvents[0].ThreadID != "thread-1" || gotEvents[0].Provider != "claude" ||
		gotEvents[1].EventName != "Stop" || gotEvents[1].ThreadID != "thread-2" || gotEvents[1].Provider != "codex" {
		t.Fatalf("host hook events = %+v", gotEvents)
	}
	select {
	case extra := <-requests:
		t.Fatalf("non-blocking hook published an interaction request: %+v", extra)
	default:
	}
}

func TestClaudeCapabilitiesAdvertiseImplementedFeatures(t *testing.T) {
	reg := NewHarnessRegistry(RegistryOptions{DisableWSLProbe: true})
	adapter, err := reg.Resolve("claude")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	defer reg.Close(context.Background())
	caps := adapter.Capabilities()
	if !caps.Sessions.Resume || !caps.Sessions.Fork || !caps.Sessions.RequireExistingResume {
		t.Fatalf("session capabilities = %+v", caps.Sessions)
	}
	if !caps.Controls.Steer || !caps.Controls.StopTask {
		t.Fatalf("control capabilities = %+v", caps.Controls)
	}
	if !caps.Commands.Discovery || !caps.Interactions.Approvals || !caps.Interactions.Questions || !caps.Interactions.OutOfBand {
		t.Fatalf("command/interaction capabilities = %+v %+v", caps.Commands, caps.Interactions)
	}
	if !caps.NativeSessions.List || !caps.NativeSessions.Export {
		t.Fatalf("native session capabilities = %+v", caps.NativeSessions)
	}
	if !caps.Inputs.Images || !caps.Inputs.Files || !caps.Inputs.ExtraDirs || !caps.Inputs.MCPServers ||
		!caps.Inputs.Handoff || !caps.Inputs.Usage || !caps.Inputs.ContextWindow {
		t.Fatalf("input capabilities = %+v", caps.Inputs)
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

func TestParseProvider(t *testing.T) {
	cases := []struct {
		raw  string
		want Provider
	}{
		// Empty and whitespace fall back to Claude.
		{"", ProviderClaude},
		{"   ", ProviderClaude},
		{"\t\n", ProviderClaude},

		// Claude
		{"claude", ProviderClaude},
		{"Claude", ProviderClaude},
		{"claude code", ProviderClaude},
		{"  Claude Code  ", ProviderClaude},

		// Codex
		{"codex", ProviderCodex},
		{"Codex", ProviderCodex},
		{"codex cli", ProviderCodex},
		{"  CODEX CLI ", ProviderCodex},

		// Antigravity
		{"antigravity", ProviderAntigravity},
		{"Antigravity", ProviderAntigravity},
		{"agy", ProviderAntigravity},
		{"  AGY\t", ProviderAntigravity},

		// OpenCode
		{"opencode", ProviderOpenCode},
		{"OpenCode", ProviderOpenCode},

		// Hermes
		{"hermes", ProviderHermes},
		{"HERMES", ProviderHermes},

		// ZCode
		{"zcode", ProviderZCode},
		{"ZCode", ProviderZCode},
		{"z-code", ProviderZCode},
		{"z code", ProviderZCode},

		// Pi
		{"pi", ProviderPi},
		{"PI", ProviderPi},
		{"pi-coding-agent", ProviderPi},
		{"pi coding agent", ProviderPi},

		// Grok
		{"grok", ProviderGrok},
		{"grok build", ProviderGrok},
		{"Grok Build", ProviderGrok},

		// MiMo Code
		{"mimo", ProviderMiMoCode},
		{"mimocode", ProviderMiMoCode},
		{"mimo code", ProviderMiMoCode},
		{"MiMo Code", ProviderMiMoCode},
		{"mimo-code", ProviderMiMoCode},

		// Kimi
		{"kimi", ProviderKimi},
		{"kimi code", ProviderKimi},
		{"Kimi Code", ProviderKimi},
		{"kimi-code", ProviderKimi},
		{"kimicode", ProviderKimi},

		// DeepSeek Harness
		{"dsh", ProviderDSH},
		{"deepseek", ProviderDSH},
		{"deepseek harness", ProviderDSH},
		{"DeepSeek Harness", ProviderDSH},
		{"deepseek-harness", ProviderDSH},

		// Factory Droid
		{"droid", ProviderDroid},
		{"factory", ProviderDroid},
		{"factory droid", ProviderDroid},
		{"Factory Droid", ProviderDroid},
		{"factory-droid", ProviderDroid},
		{"factorydroid", ProviderDroid},

		// Oh My Pi
		{"ohmypi", ProviderOhMyPi},
		{"oh-my-pi", ProviderOhMyPi},
		{"oh my pi", ProviderOhMyPi},
		{"Oh My Pi", ProviderOhMyPi},
		{"omp", ProviderOhMyPi},
		{"OMP", ProviderOhMyPi},

		// CodeBuddy
		{"codebuddy", ProviderCodeBuddy},
		{"CodeBuddy", ProviderCodeBuddy},
		{"codebuddy-code", ProviderCodeBuddy},
		{"cbc", ProviderCodeBuddy},

		// Cursor
		{"cursor", ProviderCursor},
		{"cursor-agent", ProviderCursor},
		{"cursor agent", ProviderCursor},
		{"Cursor Agent", ProviderCursor},

		// GitHub Copilot
		{"copilot", ProviderCopilot},
		{"github copilot", ProviderCopilot},
		{"GitHub Copilot", ProviderCopilot},
		{"github copilot cli", ProviderCopilot},
		{"GitHub Copilot CLI", ProviderCopilot},
		{"github-copilot", ProviderCopilot},

		// Qwen
		{"qwen", ProviderQwen},
		{"qwen code", ProviderQwen},
		{"Qwen Code", ProviderQwen},
		{"qwen-code", ProviderQwen},
		{"qwencode", ProviderQwen},

		// Kiro
		{"kiro", ProviderKiro},
		{"kiro-cli", ProviderKiro},
		{"kiro cli", ProviderKiro},
		{"Kiro CLI", ProviderKiro},

		// Cline
		{"cline", ProviderCline},
		{"Cline", ProviderCline},
		{"cline-cli", ProviderCline},
		{"Cline CLI", ProviderCline},

		// Unknown providers preserve trimmed lowercase value.
		{"unknown", Provider("unknown")},
		{"  Custom-Agent  ", Provider("custom-agent")},
		{"FooBar", Provider("foobar")},
	}
	for _, tc := range cases {
		if got := ParseProvider(tc.raw); got != tc.want {
			t.Errorf("ParseProvider(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
