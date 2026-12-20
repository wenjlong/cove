package coveui

import (
	"testing"

	"cove/internal/core"
)

func TestAppEnsureEngineSharesBusAndPorts(t *testing.T) {
	a, _ := newHeadlessApp(false, "fr")
	a.DisableLiveTerminal()
	a.WorkspaceName = "Desktop Test Host"
	a.AppVersion = "1.2.3"
	a.AgentUpdates = map[Provider]*AgentUpdateEntry{
		ProviderCodex: {
			CurrentVersion: "1.0.0",
			LatestVersion:  "1.5.0",
			Phase:          AgentUpdateAvailable,
		},
	}

	eng := a.ensureEngine()
	if eng == nil {
		t.Fatal("ensureEngine returned nil")
	}
	if eng != a.ensureEngine() {
		t.Fatal("ensureEngine must return the same instance")
	}
	if eng.Bus() != a.ensureRemoteBus() {
		t.Fatal("engine and desktop must share a single EventBus")
	}
	if got := eng.Host(); got.Name != "Desktop Test Host" || got.Version != "1.2.3" {
		t.Fatalf("Host() = %+v", got)
	}
	if got := eng.ResolveBotApproval(t.Context(), "bot-none", "item-none", "", true); got {
		t.Fatal("expected false for unknown bot approval")
	}
	latest, avail := a.cachedAgentUpdate("codex")
	if latest != "1.5.0" || !avail {
		t.Fatalf("cachedAgentUpdate(codex) = (%q, %v), want (1.5.0, true)", latest, avail)
	}

	// Verify ListDirectory delegates through the engine cleanly.
	if _, err := eng.ListDirectory(t.TempDir()); err != nil {
		t.Fatalf("ListDirectory: %v", err)
	}

	a.Close()
	if a.Engine != nil {
		t.Fatal("expected App.Close to clear Engine")
	}
	var _ *core.Engine = eng
}
