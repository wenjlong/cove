package coveui

import (
	"fmt"
	"slices"
	"testing"

	"cove/internal/agent"

	"github.com/egoist/mygo/plugins/terminal"
)

func ensureEngineOwnedHookServer(t *testing.T, a *App) *syntheticHookTransport {
	t.Helper()
	a.HookPort = "0"
	eng := a.ensureEngineWithHooks(true)
	if eng == nil {
		t.Fatal("ensureEngineWithHooks returned nil")
	}
	hs := testHookTransport(a)
	if hs == nil || hs.HookTransportURL() == "" {
		t.Fatal("expected registry-owned hook transport capability")
	}
	return hs
}

func TestDesktopSurfacesShareHostHookURL(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.HookPort = "0"
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Installed: true},
	}
	app.EnableLiveRuntime()

	hs := testHookTransport(app)
	if hs == nil || hs.HookTransportURL() == "" {
		t.Fatal("expected registry-owned hook transport after EnableLiveRuntime")
	}
	baseURL := hs.HookTransportURL()
	if app.ensureEngine() == nil {
		t.Fatal("expected Engine")
	}
	// Repeated live-runtime setup keeps the single registry transport.
	app.EnableLiveRuntime()
	if testHookTransport(app) != hs || hs.HookTransportURL() != baseURL {
		t.Fatal("EnableLiveRuntime replaced or duplicated the hook transport")
	}

	th := &Thread{
		ID:           "th-tui-shared",
		Workspace:    WorkspaceQuick,
		Provider:     ProviderClaude,
		SessionID:    "",
		Status:       StatusReady,
		WorktreePath: t.TempDir(),
	}
	setTestThreads(app, th)
	app.ActiveThreadID = th.ID
	wantURL := app.hookThreadURLFor(string(th.Provider), th.ID)
	if got := app.hookThreadURLFor(string(th.Provider), th.ID); got != wantURL || wantURL == "" {
		t.Fatalf("hookThreadURLFor = %q, want %q", got, wantURL)
	}

	envCh := make(chan []string, 1)
	app.openAgentTerminal = func(_ string, _ []string, env []string) (*terminal.Terminal, error) {
		envCh <- env
		return nil, fmt.Errorf("synthetic TUI open failure")
	}
	app.ensureAgentTUI(th, false)
	var env []string
	frameUntil(t, tester, "TUI engine hook env", func() bool {
		select {
		case env = <-envCh:
			return true
		default:
			return false
		}
	})
	if !slices.Contains(env, "COVE_HOOK_URL="+wantURL) || !slices.Contains(env, "COVE_THREAD_ID="+th.ID) {
		t.Fatalf("TUI hook env = %v, want COVE_HOOK_URL=%s", env, wantURL)
	}
}
