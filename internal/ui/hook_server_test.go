package coveui

import (
	"fmt"
	"slices"
	"testing"

	"cove/internal/agent"

	"github.com/egoist/mygo/plugins/terminal"
)

func ensureEngineOwnedHookServer(t *testing.T, a *App) *agent.HookServer {
	t.Helper()
	a.HookPort = "0"
	eng := a.ensureEngineWithHooks(true)
	if eng == nil {
		t.Fatal("ensureEngineWithHooks returned nil")
	}
	hs := eng.HookServer()
	if hs == nil {
		t.Fatal("expected Engine to own the loopback hook server")
	}
	if got := a.hookServer(); got != hs {
		t.Fatalf("App hook server = %p, want Engine hook server %p", got, hs)
	}
	return hs
}

func TestDesktopSurfacesShareEngineHookURL(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.HookPort = "0"
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Installed: true},
	}
	app.EnableLiveRuntime()

	hs := app.hookServer()
	if hs == nil {
		t.Fatal("expected Engine-owned hook server after EnableLiveRuntime")
	}
	if hs != app.ensureEngine().HookServer() {
		t.Fatal("App and remote views must resolve the same Engine hook server")
	}
	// Repeated live-runtime setup keeps the single Engine-owned server.
	app.EnableLiveRuntime()
	if app.hookServer() != hs || app.ensureEngine().HookServer() != hs {
		t.Fatal("EnableLiveRuntime replaced or duplicated the Engine hook server")
	}

	th := &Thread{
		ID:           "th-tui-shared",
		IsDemo:       false,
		Workspace:    WorkspaceQuick,
		Provider:     ProviderClaude,
		SessionID:    "",
		Status:       StatusReady,
		WorktreePath: t.TempDir(),
	}
	app.Threads = []*Thread{th}
	app.ActiveThreadID = th.ID
	wantURL := hs.ThreadURL(th.ID)
	if got := app.hookThreadURL(th.ID); got != wantURL {
		t.Fatalf("hookThreadURL = %q, want %q", got, wantURL)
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
