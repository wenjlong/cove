package coveui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
)

func TestNewThreadCanvasSlashCommandsMenuAndSubmit(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()

	runner := &featureCaptureRunner{}
	app.Runner = runner

	pane := app.focusedPane()
	tab := app.openBlankTabInMode(pane, NewSessionQuick)
	tab.NewProvider = ProviderCodex
	tab.NewModelID = ""
	app.ThemeMode = 1
	app.Sync()
	tester.Frame()

	promptSig := tab.ensureNewPromptSig()
	promptSig.Set("/")
	tester.Frame()

	if !tester.HasText("/goal") || !tester.HasText("/compact") || !tester.HasText("/review") {
		t.Fatalf("expected Codex new-chat slash menu to show /goal, /compact, /review")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "new-chat-slash-codex-light.png"), tester.Image())
	}

	// Dark theme parity and no duplicate keys.
	app.ThemeMode = 2
	app.Sync()
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if !tester.HasText("/goal") || !tester.HasText("/compact") || !tester.HasText("/review") {
		t.Fatalf("expected dark theme Codex new-chat slash menu to keep showing built-ins")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "new-chat-slash-codex-dark.png"), tester.Image())
	}

	// Clicking an option writes into NewPrompt / promptSig rather than ComposerInput.
	if err := tester.Click("/review"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tab.NewPrompt != "/review " || promptSig.Peek() != "/review " {
		t.Fatalf("clicked /review: NewPrompt=%q sig=%q", tab.NewPrompt, promptSig.Peek())
	}
	if tab.ComposerInput != "" {
		t.Fatalf("expected ComposerInput untouched, got %q", tab.ComposerInput)
	}

	// Provider change updates the built-in catalog shown in the blank canvas.
	tab.NewProvider = ProviderClaude
	promptSig.Set("/")
	app.markChat()
	tester.Frame()
	if tester.HasText("/goal") || !tester.HasText("/compact") || !tester.HasText("/review") {
		t.Fatalf("expected Claude new-chat slash menu to show /compact and /review without /goal")
	}

	tab.NewProvider = ProviderOpenCode
	app.markChat()
	tester.Frame()
	if tester.HasText("/goal") || tester.HasText("/compact") || !tester.HasText("/review") {
		t.Fatalf("expected OpenCode new-chat slash menu to show only /review")
	}

	// Tab completion on the focused new-chat textarea writes to NewPrompt.
	tab.NewProvider = ProviderCodex
	app.markChat()
	promptSig.Set("")
	tester.Frame()
	if err := tester.Focus(app.t("blank.placeholderQuick")); err != nil {
		if err2 := tester.Focus(app.t("blank.placeholder")); err2 != nil {
			t.Fatalf("could not focus new-chat textarea: %v / %v", err, err2)
		}
	}
	tester.Type("/re")
	tester.Frame()
	tester.Key(0, ui.KeyTab)
	tester.Frame()
	if tab.NewPrompt != "/review " {
		t.Fatalf("Tab completion NewPrompt = %q, want %q", tab.NewPrompt, "/review ")
	}

	// Exact command name allows Enter to submit and launch the new thread.
	promptSig.Set("/review")
	tester.Frame()
	if err := tester.Focus(app.t("blank.placeholderQuick")); err != nil {
		if err2 := tester.Focus(app.t("blank.placeholder")); err2 != nil {
			t.Fatalf("could not focus new-chat textarea before Enter: %v / %v", err, err2)
		}
	}
	tester.Key(0, ui.KeyEnter)
	frameUntil(t, tester, "new-chat slash /review thread", func() bool {
		return tab.ThreadID != "" && len(runner.reqs) == 1
	})
	if !strings.HasPrefix(runner.reqs[0].Prompt, "/review") {
		t.Fatalf("submitted prompt = %q, want /review", runner.reqs[0].Prompt)
	}
	if runner.reqs[0].Provider != agent.ProviderCodex {
		t.Fatalf("provider = %q, want codex", runner.reqs[0].Provider)
	}
}

func TestRemoteNewChatSlashCommandsMenuAndTab(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(remote.AuthMeResponse{
			Device: remote.PublicDevice{ID: "dev-self", Kind: remote.DeviceKindDesktop, Name: "Client", Scopes: []string{remote.ScopeWorkspace}},
			Host:   core.HostInfo{Name: "Remote Host"},
		})
	})
	mux.HandleFunc("GET /api/v1/control", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"controllers": map[string]remote.ThreadController{}})
	})
	mux.HandleFunc("GET /api/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(core.Snapshot{
			Host: core.HostInfo{Name: "Remote Host", Online: true},
			Agents: []core.AgentInfo{
				{
					ID: "codex", Name: "Codex", Enabled: true, Installed: true,
					AvailableCommands: []agent.SlashCommand{{Name: "remote-custom", Description: "Remote custom"}},
				},
				{ID: "claude", Name: "Claude", Enabled: true, Installed: true},
			},
			EventSeq: 1,
		})
	})
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, ": connected\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer app.Close()

	host := remote.Host{URL: srv.URL, Name: "Remote Host", Token: "tok-1"}
	app.saveHosts([]remote.Host{host})
	app.switchHost(host)

	rw := app.remoteWorkspace()
	frameUntil(t, tester, "remote connected", func() bool {
		return rw != nil && rw.online && rw.meLoaded
	})

	// Open a remote new-chat tab (ThreadID == "").
	pane := app.focusedPane()
	tab := &ChatTab{ID: "rtab-new-test", HostURL: host.URL, HostName: host.Name}
	pane.Tabs = append(pane.Tabs, tab)
	pane.ActiveTab = len(pane.Tabs) - 1
	rw.provider.Set("codex")
	rw.mode.Set(int(NewSessionQuick))
	draft := rw.draft("")
	draft.Set("/")
	app.markChat()
	app.Sync()
	tester.Frame()

	if !tester.HasText("/goal") || !tester.HasText("/compact") || !tester.HasText("/review") || !tester.HasText("/remote-custom") {
		t.Fatalf("expected remote new-chat slash menu for Codex to show /goal, /compact, /review, /remote-custom")
	}

	// Clicking an option fills the new-chat draft.
	if err := tester.Click("/compact"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if draft.Peek() != "/compact " {
		t.Fatalf("clicked /compact draft = %q, want %q", draft.Peek(), "/compact ")
	}

	// Switching provider updates the menu.
	rw.provider.Set("claude")
	draft.Set("/")
	tester.Frame()
	if tester.HasText("/goal") || !tester.HasText("/compact") || !tester.HasText("/review") {
		t.Fatalf("expected remote new-chat slash menu for Claude to show /compact and /review without /goal")
	}

	// Tab completion on the remote new-chat textarea works.
	draft.Set("")
	tester.Frame()
	if err := tester.Focus(app.t("blank.placeholderQuick")); err != nil {
		t.Fatalf("could not focus remote new-chat textarea: %v", err)
	}
	tester.Type("/re")
	tester.Frame()
	tester.Key(0, ui.KeyTab)
	tester.Frame()
	if draft.Peek() != "/review " {
		t.Fatalf("remote new-chat Tab completion draft = %q, want %q", draft.Peek(), "/review ")
	}
}

func TestDesktopNewAndFreshThreadSlashMenuUsesEngineCachedCommands(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()

	runner := &featureCaptureRunner{}
	app.Runner = runner

	pane := app.focusedPane()
	tabA := app.openBlankTabInMode(pane, NewSessionQuick)
	tabA.NewProvider = ProviderCodex
	tabA.NewPrompt = "discover commands"
	app.createThreadInTab(pane, tabA)
	frameUntil(t, tester, "first thread discovers /deploy", func() bool {
		th := app.threadByID(tabA.ThreadID)
		return th != nil && th.Status == StatusReady && len(th.AvailableCommands) > 0
	})

	// Open a brand-new blank tab for the same provider: cached /deploy must show immediately.
	tabB := app.openBlankTabInMode(pane, NewSessionQuick)
	tabB.NewProvider = ProviderCodex
	tabB.ensureNewPromptSig().Set("/")
	app.markChat()
	app.Sync()
	tester.Frame()
	if !tester.HasText("/deploy") {
		t.Fatalf("expected new-chat slash menu to include cached /deploy before any turn")
	}

	// A freshly opened thread whose own AvailableCommands is still nil must also
	// show cached /deploy in its menu without mutating raw AvailableCommands.
	fresh := &Thread{ID: "th-fresh-cached", Workspace: WorkspaceQuick, Provider: ProviderCodex, Status: StatusReady}
	setTestThreads(app, fresh)
	app.openThreadInPane(pane, fresh.ID)
	freshTab := pane.currentTab()
	freshTab.ComposerInput = "/"
	freshTab.ensureComposerSig().Set("/")
	app.markChat()
	app.Sync()
	tester.Frame()
	if fresh.AvailableCommands != nil {
		t.Fatalf("expected fresh thread raw AvailableCommands to stay nil, got %+v", fresh.AvailableCommands)
	}
	if !tester.HasText("/deploy") {
		t.Fatalf("expected fresh thread slash menu to include cached /deploy")
	}
}
