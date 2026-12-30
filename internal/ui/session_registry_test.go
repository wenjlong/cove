package coveui

import (
	"context"
	"sync/atomic"
	"testing"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
	"cove/internal/harnessfixture"
)

// useProductionSessionRegistry injects a registry backed by the real adapter
// session readers over synthetic provider storage (for example a temporary
// CODEX_HOME) so UI session import tests exercise ListNativeSessions and
// ExportSession through the Registry contract instead of direct agent helpers.
func useProductionSessionRegistry(t *testing.T, app *App) harness.Registry {
	t.Helper()
	reg := agent.NewHarnessRegistry(agent.RegistryOptions{DisableWSLProbe: true})
	t.Cleanup(func() { _ = reg.Close(context.Background()) })
	app.engineMu.Lock()
	app.Harnesses = reg
	app.listSessions = app.listRegistryNativeSessions
	app.engineMu.Unlock()
	return reg
}

type closeSpyRegistry struct {
	harness.Registry
	closeCalls atomic.Int32
}

func (r *closeSpyRegistry) Close(ctx context.Context) error {
	r.closeCalls.Add(1)
	return r.Registry.Close(ctx)
}

func TestTUISyncUsesInjectedRegistryExportSession(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = t.TempDir() + "/preferences.json"
	app.clearDemoData()

	fake := harnessfixture.NewFakeFor("claude")
	ref := harness.SessionRef{Harness: "claude", ID: "sess-registry-tui"}
	fake.Sessions = []harness.NativeSessionSummary{{
		Ref: ref, Title: "Registry TUI", WorkspaceDir: "/synthetic/worktree",
	}}
	fake.Transcripts = map[harness.SessionRef]harness.SessionTranscript{
		ref: {
			Ref:   ref,
			Title: "Registry TUI",
			Turns: []harness.SessionTurn{
				{IsUser: true, Text: "Registry TUI prompt"},
				{IsUser: false, Text: "Registry TUI reply"},
			},
		},
	}
	registry := harnesstest.NewRegistry(fake)
	app.engineMu.Lock()
	app.Harnesses = registry
	app.engineMu.Unlock()
	app.loadSessionTranscript = app.loadRegistrySessionTranscript

	th := seedTUIThread(t, app, core.Thread{
		ID: "th-registry-tui", Title: "feat/registry-tui", Branch: "feat/registry-tui",
		Workspace: "quick", Provider: "claude", SessionID: ref.ID, Status: "ready",
	})
	app.Sync()
	tester.Frame()
	clickModeSegment(t, tester, "TUI")
	clickModeSegment(t, tester, "Chat")
	frameUntil(t, tester, "registry TUI sync", func() bool {
		return len(th.Messages) == 2 && th.Messages[1].Text == "Registry TUI reply"
	})
	if th.Title != "Registry TUI prompt" {
		t.Fatalf("Title = %q, want upgraded prompt title", th.Title)
	}
}

func TestAppCloseClosesHostOwnedRegistry(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	spy := &closeSpyRegistry{Registry: harnessfixture.NewRegistry()}
	app.engineMu.Lock()
	app.Harnesses = spy
	app.engineMu.Unlock()
	if eng := app.ensureEngine(); eng == nil {
		t.Fatal("ensureEngine returned nil")
	}
	tester.Frame()
	if got := spy.closeCalls.Load(); got != 0 {
		t.Fatalf("Registry.Close called before App.Close: %d", got)
	}
	app.Close()
	if got := spy.closeCalls.Load(); got != 1 {
		t.Fatalf("Registry.Close calls after App.Close = %d, want 1", got)
	}
	app.Close()
	if got := spy.closeCalls.Load(); got != 1 {
		t.Fatalf("Registry.Close calls after second App.Close = %d, want 1", got)
	}
}
