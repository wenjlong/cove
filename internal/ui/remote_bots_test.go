package coveui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/agent/agenttest"
	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/remote"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type fakeRemoteBotRunner struct{}

func (fakeRemoteBotRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventSession, SessionID: "remote-bot-sess-1"})
		onEvent(agent.Event{Kind: agent.EventToolStart, ToolLabel: "git status", ToolDetail: "git status -s"})
		onEvent(agent.Event{Kind: agent.EventToolEnd, ToolLabel: "git status"})
		onEvent(agent.Event{Kind: agent.EventText, Text: "Remote host checked: **all tests green**."})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestRemoteBotsWorkspaceAndScreenshots(t *testing.T) {
	cases := []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans"},
		{name: "dark-en", dark: true, locale: "en"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)

			tmp := t.TempDir()
			eng, err := core.NewEngine(core.Options{Harnesses: agenttest.NewRegistry(),
				PrefsPath: filepath.Join(tmp, "prefs.json"),
				HostName:  "Lab Studio",
				Version:   "v0.99.0",
			})
			if err != nil {
				t.Fatal(err)
			}
			defer eng.Close()

			mgr, err := bots.NewManager(filepath.Join(tmp, "remote-bots"), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			repoDir := filepath.Join(tmp, "sample-project")
			if err := os.Mkdir(repoDir, 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := eng.RegisterRepo(context.Background(), repoDir); err != nil {
				t.Fatal(err)
			}
			remoteBot, err := mgr.CreateBot(bots.CreateBotInput{
				Name:        "Remote PR Reviewer",
				Avatar:      "whale",
				Purpose:     "Monitor remote CI and review PRs",
				Provider:    "claude",
				WelcomeText: "Connected to Lab Studio. Ready to review.",
				OwnerName:   "Owner",
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = mgr.CreateItem(remoteBot.ID, bots.BotItem{
				Kind:        bots.ItemKindDecision,
				Status:      bots.ItemNeedsYou,
				Title:       "Approve hotfix branch push?",
				Detail:      "Unit tests and lint checks passed on Lab Studio.",
				Suggestions: []string{"Approve push", "Hold"},
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = mgr.AddAutomation(remoteBot.ID, bots.Automation{
				Title:    "Weekday PR Digest",
				Trigger:  "Schedule",
				CronExpr: "0 9 * * 1-5",
				Schedule: "Weekdays 09:00",
				Prompt:   "Summarize open PRs",
				Enabled:  true,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = mgr.AddMemory(remoteBot.ID, "Always run CGO_ENABLED=0 go test -count=1 ./...")
			if err != nil {
				t.Fatal(err)
			}
			_, err = mgr.RegisterWorker(remoteBot.ID, bots.BotWorker{
				ChatID:   remoteBot.Chats[0].ID,
				RepoName: "cove",
				Branch:   "bot/pr-check",
				Title:    "Inspect remote diff",
				Status:   "ready",
			})
			if err != nil {
				t.Fatal(err)
			}

			auth, err := remote.NewAuthStore("")
			if err != nil {
				t.Fatal(err)
			}
			code := auth.CreatePairingCode(5 * time.Minute)
			srv := remote.NewServer(eng, auth)
			srv.SetBots(mgr, fakeRemoteBotRunner{})
			ts := httptest.NewServer(srv)
			defer ts.Close()
			defer app.Close()

			host, err := remote.PairHost(context.Background(), ts.URL, code, "Desktop Test")
			if err != nil {
				t.Fatal(err)
			}

			// Switch desktop shell to remote host and open Bots from the left nav rail.
			app.switchHost(host)
			tester.Frame()
			if err := tester.Click(app.t("bots.title")); err != nil {
				t.Fatalf("click nav bots: %v", err)
			}
			if app.sig.activePage.Peek() != "bots" || app.remoteWorkspace() == nil {
				t.Fatalf("expected remote bots page active, page=%q remote=%v", app.sig.activePage.Peek(), app.remoteWorkspace() != nil)
			}

			frameUntil(t, tester, "remote bots snapshot loaded", func() bool {
				r := app.remoteWorkspace()
				return r != nil && r.botsHost != nil && r.botsHost.loaded && len(r.botsHost.snap.Bots) == 1 && r.botsUI.activeBotID == remoteBot.ID
			})

			// Ensure local bots are strictly isolated from remote snapshot.
			r := app.remoteWorkspace()
			if r.botsHost.snap.Bots[0].Name != "Remote PR Reviewer" {
				t.Fatalf("unexpected remote bot: %+v", r.botsHost.snap.Bots[0])
			}

			// Send a message through the remote composer and wait for streamed reply via SSE.
			r.botsUI.composerDraft.Set("Check remote build status")
			tester.Frame()
			if err := tester.Click(app.t("chat.send")); err != nil {
				t.Fatalf("click remote send: %v", err)
			}
			frameUntil(t, tester, "remote bot streamed reply arrived via SSE", func() bool {
				b := r.botsHost.botByID(remoteBot.ID)
				if b == nil || len(b.Chats) == 0 {
					return false
				}
				for _, m := range b.Chats[0].Messages {
					if m.Kind == "assistant" && strings.Contains(m.Text, "all tests green") && !m.Streaming {
						return true
					}
				}
				return false
			})

			tester.Advance(300 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "remote-bots-main-"+tc.name+".png"), tester.Image())
			}

			// Resolve the remote Needs-You decision card.
			if err := tester.Click("Approve push"); err != nil {
				t.Fatalf("click remote needs-you action: %v", err)
			}
			frameUntil(t, tester, "remote needs-you item resolved", func() bool {
				b := mgr.BotByID(remoteBot.ID)
				return b != nil && len(b.Items) == 1 && b.Items[0].Status == bots.ItemClosed
			})

			// Exercise Inspector tabs (Memory, Security + Permission dropdown, and Diff with a worker) to verify unique keys & zero render-time signal writes.
			checkBotInspectorResize(t, app, tester, r.botsUI.inspectorTab, "remote-"+tc.name)
			if err := tester.Click(app.t("bots.insp.memory")); err != nil {
				t.Fatalf("click memory tab: %v", err)
			}
			tester.Frame()
			if err := tester.Click(app.t("bots.expandEditor")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(250 * time.Millisecond)
			tester.Key(ui.Cmd, ui.KeyA)
			tester.Type("Mock remote instructions")
			if err := tester.Click(app.t("common.save")); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "remote SOUL saved and snapshot refreshed", func() bool {
				return r.botsHost.snap.Bots[0].Soul == "Mock remote instructions"
			})
			if _, ok := tester.Find(app.t("bots.unsaved")); ok {
				t.Fatal("saved remote draft still marked unsaved")
			}
			tester.Key(0, ui.KeyEscape)
			tester.Advance(250 * time.Millisecond)
			if err := tester.Click("MEMORY"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			fact := r.botsHost.botByID(remoteBot.ID).Memories[0]
			if err := tester.Click(fact.Fact); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			r.botsUI.memory.editor.Set("Updated remote sample")
			tester.Frame()
			if err := tester.Click(app.t("common.save")); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "remote memory edit", func() bool {
				current := r.botsHost.botByID(remoteBot.ID).Memories[0]
				return current.ID == fact.ID && current.Fact == "Updated remote sample" && !r.botsUI.memory.editing.Peek()
			})
			tester.Advance(300 * time.Millisecond)
			if err := tester.Click(app.t("bots.insp.security")); err != nil {
				t.Fatalf("click security tab: %v", err)
			}
			tester.Frame()
			// Open remote permission dropdown popover and verify Escape dismisses it cleanly.
			if err := tester.Click(app.botPermissionLabel("Ask for approval")); err != nil {
				t.Fatalf("click remote permission dropdown: %v", err)
			}
			tester.Frame()
			if r.botsUI.permPickerBotID == "" {
				t.Fatalf("expected remote permission popover open")
			}
			tester.Key(0, ui.KeyEscape)
			tester.Frame()
			if r.botsUI.permPickerBotID != "" {
				t.Fatalf("expected Escape to dismiss remote permission popover")
			}
			if err := tester.Click(app.t("bots.insp.diff")); err != nil {
				t.Fatalf("click diff tab: %v", err)
			}
			frameUntil(t, tester, "remote worker diff load settled without render-time signal write", func() bool {
				return r.botsUI.diffWorkerID != "" && !r.botsUI.diffLoading
			})

			// Exercise redesigned Remote Create Bot modal open, floating avatar popover, & close.
			openNewBot := func() {
				if err := tester.Click(app.t("bots.new")); err != nil {
					t.Fatalf("click new menu: %v", err)
				}
				tester.Frame()
				if err := tester.Click(app.t("bots.menu.newBot")); err != nil {
					t.Fatalf("click new bot menu item: %v", err)
				}
				tester.Frame()
			}
			openNewBot()
			if !r.botsUI.createOpen.Peek() {
				t.Fatalf("expected remote create bot modal to open")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" && tc.name == "dark-en" {
				tester.Advance(250 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "remote-bots-create-modal-dark-en.png"), tester.Image())
			}
			if err := tester.Click(app.t("bots.modal.linkProject")); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if err := tester.Click("@sample-project"); err != nil {
				t.Fatal(err)
			}
			tester.Key(0, ui.KeyEscape)
			tester.Frame()
			if !r.botsUI.createLinkedRepos["sample-project"] {
				t.Fatal("expected a linked project before cancellation")
			}
			if err := tester.Click(app.t("common.close")); err != nil {
				t.Fatalf("close create bot modal: %v", err)
			}
			tester.Advance(250 * time.Millisecond)
			openNewBot()
			if len(r.botsUI.createLinkedRepos) != 0 {
				t.Fatalf("new bot inherited cancelled project grants: %v", r.botsUI.createLinkedRepos)
			}
		})
	}
}

func TestRemoteBotsUnsupportedHostFallback(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")

	tmp := t.TempDir()
	eng, err := core.NewEngine(core.Options{Harnesses: agenttest.NewRegistry(),
		PrefsPath: filepath.Join(tmp, "prefs.json"),
		HostName:  "Legacy Host",
		Version:   "v0.20.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	auth, err := remote.NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	// Intentionally omit srv.SetBots to simulate an older cove-serve host.
	srv := remote.NewServer(eng, auth)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	defer app.Close()

	host, err := remote.PairHost(context.Background(), ts.URL, code, "Desktop Test")
	if err != nil {
		t.Fatal(err)
	}

	app.switchHost(host)
	tester.Frame()
	if err := tester.Click(app.t("bots.title")); err != nil {
		t.Fatalf("click nav bots: %v", err)
	}
	frameUntil(t, tester, "legacy host detected as unsupported", func() bool {
		r := app.remoteWorkspace()
		return r != nil && r.botsHost != nil && r.botsHost.unsupported
	})
	tester.Advance(250 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "remote-bots-unsupported-dark-zh.png"), tester.Image())
	}
}

func attachSyntheticRemoteBots(app *App, snap remote.BotsSnapshot) *remoteWorkspace {
	host := remote.Host{URL: "http://127.0.0.1:0", Name: "Synthetic Remote"}
	app.switchHost(host)
	r := app.remoteWorkspace()
	rh := r.ensureBotsHost()
	rh.loaded = true
	rh.unsupported = false
	rh.applySnapshot(snap)
	// Stop the synthetic host's background connect retries so they cannot
	// interleave UI updates (or reset hover/transition state) while a test
	// drives deterministic frames against the injected snapshot.
	if r.cancel != nil {
		r.cancel()
	}
	app.setActivePage("bots")
	return r
}

func TestRemoteBotsMarkdownIsolatesLocalFilesystemAndWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()

			wt := t.TempDir()
			localFile := filepath.Join(wt, "secret-local.go")
			if err := os.WriteFile(localFile, []byte("package secret\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			th := app.activeThread()
			th.WorktreePath = wt
			if repo := app.repoByID(th.RepoID); repo != nil {
				repo.RemoteHost = "github.com"
				repo.RemoteSlug = "acme/local-repo"
			}

			var openedURLs []string
			var openedEditor []string
			app.openURLFunc = func(u string) { openedURLs = append(openedURLs, u) }
			app.openEditorFileFunc = func(_ int, path string, _, _ int) { openedEditor = append(openedEditor, path) }

			fileURI := "file://" + filepath.ToSlash(localFile)
			msgText := strings.Join([]string{
				"[Local Relative](secret-local.go)",
				"[Local URI](" + fileURI + ")",
				"`secret-local.go:1`",
				"#42",
				"[Remote Docs](https://example.com/docs)",
			}, "\n\n")

			attachSyntheticRemoteBots(app, remote.BotsSnapshot{
				Bots: []*bots.Bot{{
					ID:       "rbot-1",
					Name:     "Remote Reviewer",
					Avatar:   "whale",
					Provider: "claude",
					Chats: []bots.BotChat{{
						ID:    "rchat-1",
						Title: "General",
						Messages: []bots.BotMessage{{
							ID:   "rmsg-1",
							Kind: "assistant",
							Text: msgText,
						}},
					}},
				}},
			})
			tester.Frame()

			// Verify clicking local file links, inline code file refs, and bare #42
			// in remote bot Markdown NEVER touches the local filesystem or hidden local workspace.
			for _, label := range []string{"Local Relative", "Local URI", "secret-local.go:1", "#42"} {
				rect, ok := tester.Find(label)
				if !ok {
					t.Fatalf("expected paragraph %q to render, got %q", label, tester.Texts())
				}
				pt := ui.Point{X: rect.X + 8, Y: rect.Center().Y}
				tester.ClickAt(pt)
				tester.Frame()
				tester.RightClickAt(pt)
				tester.Frame()
				if tester.HasText(app.t("link.openFile")) || tester.HasText(app.t("link.previewInPanel")) || tester.HasText(app.t("link.revealInFinder")) {
					t.Fatalf("remote bot markdown link %q exposed local file context menu", label)
				}
				tester.Key(0, ui.KeyEscape)
				tester.Frame()
			}
			if app.PreviewFile != nil || app.ShowDiff || app.LightboxImagePath != "" {
				t.Fatalf("remote bot markdown opened local preview/diff/lightbox: preview=%v diff=%v lightbox=%q", app.PreviewFile != nil, app.ShowDiff, app.LightboxImagePath)
			}
			if len(openedURLs) != 0 || len(openedEditor) != 0 {
				t.Fatalf("remote bot markdown opened local/workspace targets: urls=%v editor=%v", openedURLs, openedEditor)
			}

			// External https:// links in remote bot Markdown still open cleanly.
			docsRect, ok := tester.Find("Remote Docs")
			if !ok {
				t.Fatalf("expected Remote Docs link to render, got %q", tester.Texts())
			}
			tester.ClickAt(ui.Point{X: docsRect.X + 8, Y: docsRect.Center().Y})
			tester.Frame()
			if len(openedURLs) != 1 || openedURLs[0] != "https://example.com/docs" {
				t.Fatalf("expected external docs link to open, got %v", openedURLs)
			}

			// Directly verify remoteMarkdownOptions strips every local handler.
			opts := app.remoteMarkdownOptions()
			if opts == nil {
				t.Fatal("expected non-nil remote markdown options")
			}
			if opts.LoadImage != nil || opts.Block != nil || opts.HTML != nil || opts.CodeLink != nil || opts.Resolve != nil || opts.Preview != nil || opts.LinkIcon != nil {
				t.Fatalf("remoteMarkdownOptions must omit local handlers: %+v", opts)
			}
			openedURLs = nil
			if opts.OnLink != nil {
				opts.OnLink(fileURI)
				opts.OnLink("secret-local.go")
				if len(openedURLs) != 0 {
					t.Fatalf("remote OnLink must ignore local paths/URIs, got %v", openedURLs)
				}
				opts.OnLink("https://example.com/guide")
				if len(openedURLs) != 1 || openedURLs[0] != "https://example.com/guide" {
					t.Fatalf("remote OnLink should open https URL, got %v", openedURLs)
				}
			}
			var _ *markdown.Options = opts
		})
	}
}

func TestRemoteBotsWorklogToggleExpandsAndCollapses(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()

			r := attachSyntheticRemoteBots(app, remote.BotsSnapshot{
				Bots: []*bots.Bot{{
					ID:       "rbot-wl",
					Name:     "Remote Ops",
					Avatar:   "penguin",
					Provider: "claude",
					Chats: []bots.BotChat{{
						ID:    "rchat-wl",
						Title: "General",
						Messages: []bots.BotMessage{{
							ID:         "rmsg-wl-1",
							Kind:       "assistant",
							Text:       "All remote checks finished.",
							DurationMS: 12000,
							Thinking:   "Synthetic remote trace output",
							ToolCalls: []bots.BotToolCall{
								{Label: "Run suite", Command: "go test ./internal/...", Done: true},
							},
						}},
					}},
				}},
			})
			tester.Frame()

			summary := capitalizeLeadingASCII(app.t("chat.summaryRanCmdOne"))
			if !tester.HasText(summary) {
				t.Fatalf("expected worklog summary %q to render, got %q", summary, tester.Texts())
			}
			if tester.HasText("Synthetic remote trace output") {
				t.Fatal("worklog body should start collapsed")
			}

			if err := tester.Click(summary); err != nil {
				t.Fatalf("click remote worklog toggle: %v", err)
			}
			tester.Frame()

			if !tester.HasText("Synthetic remote trace output") || !tester.HasText("go test ./internal/...") {
				t.Fatalf("clicking remote worklog did not expand body, texts=%q", tester.Texts())
			}
			if app.bots != nil && app.bots.expandedWorklog["rmsg-wl-1"] {
				t.Fatal("remote worklog toggle leaked into local bots expandedWorklog state")
			}
			if !r.botsUI.expandedWorklog["rmsg-wl-1"] {
				t.Fatal("expected remote worklog state recorded on remote botsUIState")
			}

			if err := tester.Click(summary); err != nil {
				t.Fatalf("collapse remote worklog toggle: %v", err)
			}
			tester.Frame()

			if tester.HasText("Synthetic remote trace output") {
				t.Fatal("second click did not collapse remote worklog body")
			}
		})
	}
}

func TestRemoteBotsShortcutsAndToggleDiffPanelIsolation(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()

			r := attachSyntheticRemoteBots(app, remote.BotsSnapshot{
				Bots: []*bots.Bot{{
					ID:       "rbot-sc",
					Name:     "Remote Shortcuts",
					Avatar:   "whale",
					Provider: "claude",
					Chats: []bots.BotChat{{
						ID:    "rchat-sc",
						Title: "General",
					}},
				}},
			})
			r.tabs = []string{"remote-tab-1", "remote-tab-2"}
			r.active = "remote-tab-2"
			r.split = false
			r.diff = false
			tester.Frame()

			// On remote-bots: Cmd+W / CloseActiveTab must not close hidden remote workspace tabs.
			tester.Key(ui.Cmd, ui.KeyW)
			app.CloseActiveTab()
			tester.Frame()
			if len(r.tabs) != 2 || r.active != "remote-tab-2" {
				t.Fatalf("Cmd+W mutated hidden remote workspace tabs on remote-bots: tabs=%v active=%q", r.tabs, r.active)
			}

			// Cmd+T / Cmd+N / NewTab must not mutate hidden remote workspace tabs.
			tester.Key(ui.Cmd, ui.KeyT)
			tester.Key(ui.Cmd, ui.KeyN)
			app.NewTab()
			tester.Frame()
			if len(r.tabs) != 2 || r.active != "remote-tab-2" {
				t.Fatalf("Cmd+T/N mutated hidden remote workspace tabs on remote-bots: tabs=%v active=%q", r.tabs, r.active)
			}

			// Cmd+\ / ToggleSplit must not toggle hidden remote split state.
			tester.Key(ui.Cmd, ui.KeyBackslash)
			app.ToggleSplit()
			tester.Frame()
			if r.split {
				t.Fatal("Cmd+\\ toggled hidden remote split on remote-bots")
			}

			// Cmd+1..9 must not switch hidden remote workspace tabs.
			tester.Key(ui.Cmd, ui.Key1)
			tester.Frame()
			if r.active != "remote-tab-2" {
				t.Fatalf("Cmd+1 switched hidden remote workspace tab to %q on remote-bots", r.active)
			}

			// Cmd+D and direct ToggleDiffPanel() toggle remote bots inspector, not hidden remote diff.
			initialInsp := r.botsUI.inspectorOpen
			tester.Key(ui.Cmd, ui.KeyD)
			tester.Frame()
			if r.botsUI.inspectorOpen == initialInsp || r.diff || app.activePage != "bots" {
				t.Fatalf("Cmd+D on remote-bots did not toggle remote inspector cleanly: insp=%v diff=%v page=%q", r.botsUI.inspectorOpen, r.diff, app.activePage)
			}
			app.ToggleDiffPanel()
			tester.Frame()
			if r.botsUI.inspectorOpen != initialInsp || r.diff || app.activePage != "bots" {
				t.Fatalf("ToggleDiffPanel() on remote-bots did not toggle remote inspector cleanly: insp=%v diff=%v page=%q", r.botsUI.inspectorOpen, r.diff, app.activePage)
			}

			// Switch back to local host and verify ToggleDiffPanel / workspace methods respect page guards.
			app.switchHost(remote.Host{})
			app.setActivePage("bots")
			app.ShowDiff = false
			tester.Frame()
			localInsp := app.ensureBotsState().inspectorOpen
			app.ToggleDiffPanel()
			tester.Frame()
			if app.ensureBotsState().inspectorOpen == localInsp || app.ShowDiff || app.activePage != "bots" {
				t.Fatalf("ToggleDiffPanel() on local bots leaked into workspace diff or changed page: insp=%v diff=%v page=%q", app.ensureBotsState().inspectorOpen, app.ShowDiff, app.activePage)
			}

			for _, page := range []string{"inbox", "agents"} {
				app.setActivePage(page)
				app.ShowDiff = false
				tabsBefore := len(app.focusedPane().Tabs)
				panesBefore := len(app.Panes)
				tester.Frame()

				app.ToggleDiffPanel()
				app.NewTab()
				app.CloseActiveTab()
				app.ToggleSplit()
				tester.Frame()

				if app.activePage != page || app.ShowDiff || len(app.focusedPane().Tabs) != tabsBefore || len(app.Panes) != panesBefore {
					t.Fatalf("workspace methods leaked on %q page: page=%q diff=%v tabs=%d->%d panes=%d->%d",
						page, app.activePage, app.ShowDiff, tabsBefore, len(app.focusedPane().Tabs), panesBefore, len(app.Panes))
				}
			}

			// Settings blocks direct workspace shortcuts/menu actions cleanly.
			app.setActivePage("")
			app.ShowDiff = false
			tabsBefore := len(app.focusedPane().Tabs)
			panesBefore := len(app.Panes)
			sidebarBefore := app.SidebarHidden
			app.OpenSettings()
			tester.Frame()

			app.ToggleDiffPanel()
			app.ToggleSidebar()
			app.NewTab()
			app.CloseActiveTab()
			app.ToggleSplit()
			tester.Frame()

			if !app.ShowSettings || app.ShowDiff || app.SidebarHidden != sidebarBefore || len(app.focusedPane().Tabs) != tabsBefore || len(app.Panes) != panesBefore {
				t.Fatalf("workspace methods bypassed Settings guard: settings=%v diff=%v sidebar=%v tabs=%d panes=%d",
					app.ShowSettings, app.ShowDiff, app.SidebarHidden, len(app.focusedPane().Tabs), len(app.Panes))
			}
		})
	}
}

func TestRemoteBotTriggerHeaders(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name           string
		dark           bool
		locale         string
		wantLookAround string
	}{
		{"light-en", false, "en", "Look around"},
		{"dark-zh", true, "zh-Hans", "定期巡检"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			defer app.Close()

			attachSyntheticRemoteBots(app, remote.BotsSnapshot{
				Bots: []*bots.Bot{{
					ID:       "rbot-trig",
					Name:     "Remote Ops",
					Avatar:   "penguin",
					Provider: "claude",
					Chats: []bots.BotChat{{
						ID:    "rchat-trig",
						Title: "General",
						Messages: []bots.BotMessage{
							{
								ID:           "auto-r1",
								Kind:         "assistant",
								TriggerKind:  bots.TriggerAutomation,
								TriggerLabel: "Remote digest",
								Text:         "Synthetic remote digest body.",
								CreatedAt:    now.Add(-5 * time.Minute),
							},
							{
								ID:        "look-r1",
								Kind:      "assistant",
								Text:      "**[Look around]**\n\nSynthetic remote idle check.",
								CreatedAt: now,
							},
						},
					}},
				}},
			})
			tester.Frame()

			if !tester.HasText("Remote digest") || !tester.HasText(tc.wantLookAround) {
				t.Fatalf("expected remote trigger headers, got %q", tester.Texts())
			}
			if tester.HasText("[Look around]") {
				t.Fatal("legacy '[Look around]' bracketed text should not render in remote bot transcript")
			}
			if !tester.HasText("Synthetic remote digest body.") || !tester.HasText("Synthetic remote idle check.") {
				t.Fatalf("expected clean remote bodies, got %q", tester.Texts())
			}
		})
	}
}

func TestCreateBotAgentsFollowHost(t *testing.T) {
	hostA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bots/snapshot" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(remote.BotsSnapshot{
			HostName: "Remote Host A",
			Repos:    []string{"remote-a-repo"},
			Agents: []core.AgentInfo{
				{
					ID:        "claude",
					Name:      "Claude",
					Label:     "Claude Code",
					Enabled:   true,
					Installed: true,
					Models: []core.ModelOption{
						{ID: "remote-claude-pro", Label: "Remote Claude Pro"},
					},
				},
				{
					ID:        "codex",
					Name:      "Codex",
					Label:     "Codex CLI",
					Enabled:   true,
					Installed: true,
					Models: []core.ModelOption{
						{ID: "remote-gpt-5", Label: "Remote GPT-5"},
					},
				},
				{ID: "opencode", Name: "OpenCode", Enabled: true, Installed: false},
				{ID: "pi", Name: "Pi", Enabled: false, Installed: true},
			},
		})
	}))
	defer hostA.Close()

	// Legacy host B omits Agents from /api/v1/bots/snapshot and only exposes them on /api/v1/snapshot.
	hostB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/bots/snapshot":
			_, _ = w.Write([]byte(`{"host_name":"Legacy Host B","repos":["legacy-repo"]}`))
		case "/api/v1/snapshot":
			_ = json.NewEncoder(w).Encode(core.Snapshot{
				Host: core.HostInfo{Name: "Legacy Host B"},
				Agents: []core.AgentInfo{
					{ID: "claude", Name: "Claude", Enabled: true, Installed: false},
					{
						ID:        "codex",
						Name:      "Codex",
						Label:     "Codex CLI",
						Enabled:   true,
						Installed: true,
						Models: []core.ModelOption{
							{ID: "legacy-codex-model", Label: "Legacy Codex Model"},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer hostB.Close()

	hostEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bots/snapshot" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(remote.BotsSnapshot{
			HostName: "Empty Host C",
			Agents: []core.AgentInfo{
				{ID: "claude", Name: "Claude", Enabled: true, Installed: false},
				{ID: "codex", Name: "Codex", Enabled: false, Installed: true},
			},
		})
	}))
	defer hostEmpty.Close()

	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			// Local host has Claude, Codex, OpenCode, and Pi installed & enabled.
			a.EnabledAgents = map[Provider]bool{
				ProviderClaude:   true,
				ProviderCodex:    true,
				ProviderOpenCode: true,
				ProviderPi:       true,
			}
			a.CLIStatus = map[agent.Provider]agent.CLIStatus{
				agent.ProviderClaude:   {Installed: true},
				agent.ProviderCodex:    {Installed: true},
				agent.ProviderOpenCode: {Installed: true},
				agent.ProviderPi:       {Installed: true},
			}
			a.hosts.saved = []remote.Host{
				{Name: "Remote Host A", URL: hostA.URL},
				{Name: "Legacy Host B", URL: hostB.URL},
				{Name: "Empty Host C", URL: hostEmpty.URL},
			}
			a.setActivePage("bots")
			a.openCreateBotModal()
			tt.Advance(250 * time.Millisecond)

			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatalf("click %q: %v (texts=%q)", label, err, tt.Texts())
				}
				tt.Frame()
			}

			// 1. Local host selected: Agent picker lists local installed agents including OpenCode & Pi.
			localProvLbl := a.botAgentModelDisplay(a.bots.createProv, a.bots.createModel, a.bots.createEffort)
			click(localProvLbl)
			if _, ok := tt.Find("OpenCode ›"); !ok {
				t.Fatalf("expected OpenCode in local agent picker, texts=%q", tt.Texts())
			}
			if _, ok := tt.Find("Pi ›"); !ok {
				t.Fatalf("expected Pi in local agent picker, texts=%q", tt.Texts())
			}
			a.closeModelPicker()
			tt.Frame()

			// Pre-select local-only OpenCode + synthetic local model before switching to Remote Host A.
			a.bots.createProv = ProviderOpenCode
			a.bots.createModel = "local-opencode-only"
			a.bots.createEffort = "high"
			a.markBots()
			tt.Frame()

			// 2. Switch Computer dropdown to Remote Host A -> auto-reselects Claude, clears stale model, lists ONLY Claude & Codex.
			click(localHostLabel(a))
			click("Remote Host A")
			frameUntil(t, tt, "remote host A agents loaded", func() bool {
				return a.bots.createHostURL == hostA.URL && a.bots.createProv == ProviderClaude && a.bots.createModel == ""
			})
			if a.bots.createEffort != "" {
				t.Fatalf("expected stale local effort cleared on host switch, got %q", a.bots.createEffort)
			}

			click(providerDisplayName(ProviderClaude))
			if !a.ModelPicker.Open || !a.ModelPicker.ForBots {
				t.Fatal("expected bot model picker open for Remote Host A")
			}
			if _, ok := tt.Find("Claude ›"); !ok {
				t.Fatalf("expected Claude in Remote Host A agent picker, texts=%q", tt.Texts())
			}
			if _, ok := tt.Find("Codex ›"); !ok {
				t.Fatalf("expected Codex in Remote Host A agent picker, texts=%q", tt.Texts())
			}
			if _, ok := tt.Find("OpenCode ›"); ok {
				t.Fatalf("unexpected local-only OpenCode in Remote Host A agent picker, texts=%q", tt.Texts())
			}
			if _, ok := tt.Find("Pi ›"); ok {
				t.Fatalf("unexpected disabled Pi in Remote Host A agent picker, texts=%q", tt.Texts())
			}
			if !tt.HasText("Remote Claude Pro") {
				t.Fatalf("expected Remote Host A model list to show Remote Claude Pro, texts=%q", tt.Texts())
			}
			a.closeModelPicker()
			tt.Frame()

			// 3. Switch Computer dropdown to Legacy Host B -> falls back to /api/v1/snapshot and selects Codex.
			click("Remote Host A")
			click("Legacy Host B")
			frameUntil(t, tt, "legacy host B agents loaded via /api/v1/snapshot fallback", func() bool {
				return a.bots.createHostURL == hostB.URL && a.bots.createProv == ProviderCodex && a.bots.createModel == ""
			})
			click(providerDisplayName(ProviderCodex))
			if !tt.HasText("Legacy Codex Model") {
				t.Fatalf("expected Legacy Host B model list to show Legacy Codex Model, texts=%q", tt.Texts())
			}
			if _, ok := tt.Find("Claude ›"); ok {
				t.Fatalf("unexpected unavailable Claude in Legacy Host B picker, texts=%q", tt.Texts())
			}
			if _, ok := tt.Find("OpenCode ›"); ok {
				t.Fatalf("unexpected local-only OpenCode in Legacy Host B picker, texts=%q", tt.Texts())
			}
			a.closeModelPicker()
			tt.Frame()

			// 4. Switch Computer dropdown to Empty Host C -> shows empty state, no local fallback.
			click("Legacy Host B")
			click("Empty Host C")
			frameUntil(t, tt, "empty host C agents loaded", func() bool {
				return a.bots.createHostURL == hostEmpty.URL && a.bots.createProv == "" && tt.HasText(a.t("cli.noAvailableAgent"))
			})
			click(a.t("cli.noAvailableAgent"))
			if !tt.HasText(a.t("hosts.noAgent")) {
				t.Fatalf("expected hosts.noAgent inside picker for Empty Host C, texts=%q", tt.Texts())
			}
			if _, ok := tt.Find("Claude ›"); ok {
				t.Fatalf("Empty Host C picker fell back to local agents, texts=%q", tt.Texts())
			}
			a.closeModelPicker()
			tt.Frame()

			// 5. Switch back to Local host -> restores local agents.
			click("Empty Host C")
			click(localHostLabel(a))
			if a.bots.createHostURL != "" || a.bots.createProv == "" {
				t.Fatalf("expected local host restored with local provider, url=%q prov=%q", a.bots.createHostURL, a.bots.createProv)
			}
		})
	}
}

func TestRemoteBotsCreateModalListsRemoteHostAgents(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			defer app.Close()

			// Local host has Claude, OpenCode, and Pi installed & enabled.
			app.EnabledAgents = map[Provider]bool{
				ProviderClaude:   true,
				ProviderOpenCode: true,
				ProviderPi:       true,
			}
			app.CLIStatus = map[agent.Provider]agent.CLIStatus{
				agent.ProviderClaude:   {Installed: true},
				agent.ProviderOpenCode: {Installed: true},
				agent.ProviderPi:       {Installed: true},
			}

			// Case 1: BotsSnapshot includes remote Agents (only Codex & Kimi enabled+installed).
			r := attachSyntheticRemoteBots(app, remote.BotsSnapshot{
				HostName: "Remote Lab",
				Agents: []core.AgentInfo{
					{ID: "claude", Name: "Claude", Enabled: true, Installed: false},
					{ID: "codex", Name: "Codex", Enabled: true, Installed: true},
					{ID: "opencode", Name: "OpenCode", Enabled: false, Installed: true},
					{ID: "kimi", Name: "Kimi", Enabled: true, Installed: true},
				},
			})
			tester.Frame()

			if err := tester.Click(app.t("bots.createFirst")); err != nil {
				t.Fatalf("open remote create modal: %v", err)
			}
			tester.Advance(250 * time.Millisecond)

			if r.botsUI.createProv != "codex" {
				t.Fatalf("expected remote create modal default provider = %q, got %q", "codex", r.botsUI.createProv)
			}
			if err := tester.Click(providerDisplayName(ProviderCodex)); err != nil {
				t.Fatalf("open remote create agent popover: %v (texts=%q)", err, tester.Texts())
			}
			tester.Frame()
			if _, ok := tester.Find("Codex ›"); !ok {
				t.Fatalf("expected Codex in remote agent popover, texts=%q", tester.Texts())
			}
			if _, ok := tester.Find("Kimi ›"); !ok {
				t.Fatalf("expected Kimi in remote agent popover, texts=%q", tester.Texts())
			}
			if _, ok := tester.Find("Claude"); ok {
				t.Fatalf("unexpected uninstalled Claude in remote agent popover, texts=%q", tester.Texts())
			}
			if _, ok := tester.Find("OpenCode"); ok {
				t.Fatalf("unexpected local/disabled OpenCode in remote agent popover, texts=%q", tester.Texts())
			}
			if _, ok := tester.Find("Pi"); ok {
				t.Fatalf("unexpected local-only Pi in remote agent popover, texts=%q", tester.Texts())
			}
			if err := tester.Click("Kimi ›"); err != nil {
				t.Fatalf("select Kimi in remote agent popover: %v", err)
			}
			tester.Frame()
			if err := tester.Click(app.t("model.default")); err != nil {
				t.Fatalf("apply Kimi default model: %v (texts=%q)", err, tester.Texts())
			}
			tester.Frame()
			if r.botsUI.createProv != "kimi" {
				t.Fatalf("expected createProv=kimi after click, got %q", r.botsUI.createProv)
			}
			if err := tester.Click(app.t("common.close")); err != nil {
				t.Fatalf("close remote create modal: %v", err)
			}
			tester.Advance(250 * time.Millisecond)

			// Case 2: Older cove-serve omits Agents in BotsSnapshot -> falls back to r.snapshot.Agents.
			r.snapshot = core.Snapshot{
				Host: core.HostInfo{Name: "Legacy Remote"},
				Agents: []core.AgentInfo{
					{ID: "claude", Name: "Claude", Enabled: true, Installed: false},
					{ID: "codex", Name: "Codex", Enabled: true, Installed: true},
				},
			}
			r.started = true
			r.botsHost.applySnapshot(remote.BotsSnapshot{HostName: "Legacy Remote"})
			tester.Frame()

			if err := tester.Click(app.t("bots.createFirst")); err != nil {
				t.Fatalf("reopen remote create modal (legacy fallback): %v", err)
			}
			tester.Advance(250 * time.Millisecond)
			if r.botsUI.createProv != "codex" {
				t.Fatalf("expected legacy fallback provider = %q, got %q", "codex", r.botsUI.createProv)
			}
			if err := tester.Click(providerDisplayName(ProviderCodex)); err != nil {
				t.Fatalf("open legacy remote agent popover: %v", err)
			}
			tester.Frame()
			if _, ok := tester.Find("OpenCode"); ok {
				t.Fatalf("legacy fallback popover leaked local OpenCode, texts=%q", tester.Texts())
			}
			if _, ok := tester.Find("Pi"); ok {
				t.Fatalf("legacy fallback popover leaked local Pi, texts=%q", tester.Texts())
			}
			tester.Key(0, ui.KeyEscape)
			tester.Frame()
			if err := tester.Click(app.t("common.close")); err != nil {
				t.Fatalf("close legacy remote create modal: %v", err)
			}
			tester.Advance(250 * time.Millisecond)

			// Case 3: Remote host has 0 enabled+installed agents -> shows noAgent state, never local fallback.
			r.snapshot = core.Snapshot{Host: core.HostInfo{Name: "Empty Remote"}}
			r.botsHost.applySnapshot(remote.BotsSnapshot{
				HostName: "Empty Remote",
				Agents: []core.AgentInfo{
					{ID: "claude", Name: "Claude", Enabled: true, Installed: false},
				},
			})
			tester.Frame()

			if err := tester.Click(app.t("bots.createFirst")); err != nil {
				t.Fatalf("reopen remote create modal (empty agents): %v", err)
			}
			tester.Advance(250 * time.Millisecond)
			if r.botsUI.createProv != "" {
				t.Fatalf("expected empty createProv when remote host has no available agents, got %q", r.botsUI.createProv)
			}
			if err := tester.Click(app.t("cli.noAvailableAgent")); err != nil {
				t.Fatalf("click empty remote agent button: %v (texts=%q)", err, tester.Texts())
			}
			tester.Frame()
			if !tester.HasText(app.t("hosts.noAgent")) {
				t.Fatalf("expected hosts.noAgent in empty remote popover, texts=%q", tester.Texts())
			}
			if _, ok := tester.Find("OpenCode"); ok {
				t.Fatalf("empty remote popover leaked local OpenCode, texts=%q", tester.Texts())
			}
		})
	}
}

func TestRemoteBotContextResetDividerDistillStatusAndModelPicker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			if app.CLIStatus == nil {
				app.CLIStatus = map[agent.Provider]agent.CLIStatus{}
			}
			app.CLIStatus[agent.ProviderClaude] = agent.CLIStatus{Installed: true}
			app.CLIStatus[agent.ProviderCodex] = agent.CLIStatus{Installed: true}
			app.EnabledAgents[ProviderClaude] = true
			app.EnabledAgents[ProviderCodex] = true

			tmp := t.TempDir()
			eng, err := core.NewEngine(core.Options{Harnesses: agenttest.NewRegistry(),
				PrefsPath: filepath.Join(tmp, "prefs.json"),
				HostName:  "Lab Studio",
				Version:   "v0.99.0",
			})
			if err != nil {
				t.Fatal(err)
			}
			defer eng.Close()

			mgr, err := bots.NewManager(filepath.Join(tmp, "remote-bots"), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			remoteBot, err := mgr.CreateBot(bots.CreateBotInput{
				Name:      "Remote Distill",
				Avatar:    "whale",
				Provider:  "claude",
				Model:     "claude-sonnet-4-6",
				OwnerName: "Owner",
			})
			if err != nil {
				t.Fatal(err)
			}
			chatID := remoteBot.Chats[0].ID
			_, _ = mgr.AppendChatMessage(remoteBot.ID, chatID, bots.BotMessage{
				Kind:   "user",
				Sender: "Owner",
				Text:   "Old remote context message.",
			})
			_, _ = mgr.AppendChatMessage(remoteBot.ID, chatID, bots.BotMessage{
				Kind:  "assistant",
				BotID: remoteBot.ID,
				Text:  "Old remote reply.",
			})
			mgr.SetExecutor(func(_ context.Context, _ *bots.Bot, _, _ string) (string, error) {
				return `{"add": ["Keep remote CI fast"], "forget": []}`, nil
			})
			if _, _, err := mgr.DistillChatMemories(context.Background(), remoteBot.ID, chatID); err != nil {
				t.Fatalf("DistillChatMemories: %v", err)
			}
			if err := mgr.ResetChatSession(remoteBot.ID, chatID, false); err != nil {
				t.Fatalf("ResetChatSession: %v", err)
			}
			_, _ = mgr.AppendChatMessage(remoteBot.ID, chatID, bots.BotMessage{
				Kind:   "user",
				Sender: "Owner",
				Text:   "New remote context message.",
			})

			auth, err := remote.NewAuthStore("")
			if err != nil {
				t.Fatal(err)
			}
			code := auth.CreatePairingCode(5 * time.Minute)
			srv := remote.NewServer(eng, auth)
			srv.SetBots(mgr, fakeRemoteBotRunner{})
			ts := httptest.NewServer(srv)
			defer ts.Close()
			defer app.Close()

			host, err := remote.PairHost(context.Background(), ts.URL, code, "Desktop Test")
			if err != nil {
				t.Fatal(err)
			}
			app.switchHost(host)
			tester.Frame()
			if err := tester.Click(app.t("bots.title")); err != nil {
				t.Fatalf("click nav bots: %v", err)
			}
			r := app.remoteWorkspace()
			frameUntil(t, tester, "remote bot snapshot loaded", func() bool {
				return r != nil && r.botsHost != nil && len(r.botsHost.snap.Bots) == 1
			})

			r.botsUI.inspectorOpen = true
			r.botsUI.inspectorTab.Set(botInspMemory)
			r.botsUI.memoryFileTab.Set(botMemMemory)
			tester.Frame()

			if !tester.HasText(app.t("bots.contextResetDivider")) {
				t.Fatalf("expected remote context reset divider %q, got %q", app.t("bots.contextResetDivider"), tester.Texts())
			}
			wantDone := app.botDistillStatusLabel(r.botsHost.snap.DistillStatus[remoteBot.ID])
			if !tester.HasText(wantDone) {
				t.Fatalf("expected remote distill status %q, got %q", wantDone, tester.Texts())
			}
			if !tester.HasText(app.t("bots.distill.modelTitle")) {
				t.Fatalf("expected remote distill model setting %q", app.t("bots.distill.modelTitle"))
			}

			// Open remote distillation model picker and select an alternate Claude model.
			inspScroll := app.botScrollStateForHost(r.ensureBotsHost(), "insp:"+remoteBot.ID)
			inspScroll.ScrollTo(0, 600)
			tester.Frame()
			if err := tester.Click(app.t("bots.distill.followBot")); err != nil {
				t.Fatalf("click remote distill model button: %v", err)
			}
			tester.Frame()
			choices := app.modelsForWorkspace(ProviderClaude, "")
			var pick agent.ModelChoice
			for _, c := range choices {
				if c.ID != "" && c.ID != "claude-sonnet-4-6" {
					pick = c
					break
				}
			}
			if pick.ID == "" {
				t.Fatalf("no alternate Claude model choice: %+v", choices)
			}
			if err := tester.Click(pick.Label); err != nil {
				t.Fatalf("click remote distill choice %q: %v", pick.Label, err)
			}
			frameUntil(t, tester, "remote distill model patched", func() bool {
				b := mgr.BotByID(remoteBot.ID)
				return b != nil && b.DistillProvider == "claude" && b.DistillModel == pick.ID
			})
		})
	}
}
