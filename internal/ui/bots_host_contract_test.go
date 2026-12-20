package coveui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
)

type contractRunner struct {
	mu       sync.Mutex
	prompts  []string
	canceled int
	gate     chan struct{}
}

func newContractRunner() *contractRunner {
	return &contractRunner{gate: make(chan struct{})}
}

func (r *contractRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	r.mu.Lock()
	r.prompts = append(r.prompts, req.Prompt)
	gate := r.gate
	r.mu.Unlock()

	done := make(chan struct{})
	runCtx, cancel := context.WithCancel(ctx)
	go func() {
		defer close(done)
		if onEvent != nil {
			onEvent(agent.Event{Kind: agent.EventThinking, Text: "Checking workspace state"})
			onEvent(agent.Event{Kind: agent.EventToolStart, ToolLabel: "Read", ToolDetail: "README.md"})
			onEvent(agent.Event{Kind: agent.EventToolEnd, ToolLabel: "Read"})
			onEvent(agent.Event{Kind: agent.EventText, Text: "Working on: " + req.Prompt})
		}
		select {
		case <-runCtx.Done():
			r.mu.Lock()
			r.canceled++
			r.mu.Unlock()
		case <-gate:
			if onEvent != nil {
				onEvent(agent.Event{Kind: agent.EventDone, Text: "Completed: " + req.Prompt})
			}
		}
	}()
	return agent.NewRunHandle(cancel, done), nil
}

func (r *contractRunner) release() {
	r.mu.Lock()
	ch := r.gate
	r.mu.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (r *contractRunner) resetGate() {
	r.mu.Lock()
	r.gate = make(chan struct{})
	r.mu.Unlock()
}

func (r *contractRunner) promptCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.prompts)
}

func (r *contractRunner) cancelCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.canceled
}

type contractEnv struct {
	name    string
	isRem   bool
	app     *App
	tester  *ui.Tester
	mgr     *bots.Manager
	runner  *contractRunner
	host    remote.Host
	botA    *bots.Bot
	botB    *bots.Bot
	group   bots.BotGroup
	closeFn func()
}

func newContractEnv(t *testing.T, isRemote, dark bool, locale string, withSeed bool) *contractEnv {
	t.Helper()
	app, tt := newHeadlessApp(dark, locale)
	app.EnabledAgents = map[Provider]bool{
		ProviderClaude: true,
		ProviderCodex:  true,
	}
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Installed: true},
		agent.ProviderCodex:  {Installed: true},
	}

	tmp := t.TempDir()
	mgr, err := bots.NewManager(filepath.Join(tmp, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	runner := newContractRunner()
	env := &contractEnv{
		name:   "local",
		isRem:  isRemote,
		app:    app,
		tester: tt,
		mgr:    mgr,
		runner: runner,
	}

	if withSeed {
		bA, err := mgr.CreateBot(bots.CreateBotInput{
			Name:         "Alpha Bot",
			Avatar:       "penguin",
			Provider:     "claude",
			OwnerName:    "Owner",
			Purpose:      "Contract test assistant",
			AllowedRepos: []string{"acme/alpha"},
		})
		if err != nil {
			t.Fatal(err)
		}
		bB, err := mgr.CreateBot(bots.CreateBotInput{
			Name:      "Beta Bot",
			Avatar:    "fox",
			Provider:  "codex",
			OwnerName: "Owner",
		})
		if err != nil {
			t.Fatal(err)
		}
		g, err := mgr.CreateGroup("Ops Squad", []string{bA.ID, bB.ID}, "all")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.AddMemory(bA.ID, "Contract fact one"); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.AppendChatMessage(bA.ID, bA.Chats[0].ID, bots.BotMessage{
			ID:         "wl-contract-1",
			Kind:       "assistant",
			Sender:     bA.Name,
			Text:       "Summary ready for review.",
			CreatedAt:  time.Now(),
			DurationMS: 2000,
			Thinking:   "Inspecting changed files",
			ToolCalls: []bots.BotToolCall{
				{Label: "Read", Command: "contract.go", Done: true},
			},
			Worklog: []bots.BotWorklogItem{
				{Kind: bots.WorklogKindThinking, Text: "Inspecting changed files"},
				{Kind: bots.WorklogKindTool, ToolIndex: 0},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.CreateChat(bA.ID, "Side Thread"); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.ConfigureConnector(bA.ID, bots.ConnectorConfig{
			Kind:     bots.ConnectorMCP,
			Enabled:  true,
			Target:   "https://mcp-1.example.com",
			Settings: map[string]string{"name": "MCP One", "url": "https://mcp-1.example.com"},
		}, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.ConfigureConnector(bA.ID, bots.ConnectorConfig{
			Kind:     bots.ConnectorMCP,
			Enabled:  true,
			Target:   "https://mcp-2.example.com",
			Settings: map[string]string{"name": "MCP Two", "url": "https://mcp-2.example.com"},
		}, ""); err != nil {
			t.Fatal(err)
		}
		env.botA = bA
		env.botB = bB
		env.group = g
	}

	if !isRemote {
		app.Runner = runner
		app.Repos = []Repo{{ID: "r1", Name: "acme/alpha", Path: filepath.Join(tmp, "repo-alpha")}}
		app.InitBotsManager(mgr)
		app.setActivePage("bots")
		tt.Frame()
		env.closeFn = func() {
			runner.release()
			app.Close()
		}
		return env
	}

	env.name = "remote"
	eng, err := core.NewEngine(core.Options{
		PrefsPath: filepath.Join(tmp, "prefs.json"),
		HostName:  "Contract Remote",
		Version:   "v0.99.0",
		HookPort:  "0",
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
	srv.SetBots(mgr, runner)
	ts := httptest.NewServer(srv)
	host, err := remote.PairHost(context.Background(), ts.URL, code, "Contract Desktop")
	if err != nil {
		ts.Close()
		eng.Close()
		t.Fatal(err)
	}
	env.host = host
	app.hosts.saved = append(app.hosts.saved, host)
	app.switchHost(host)
	app.setActivePage("bots")
	frameUntil(t, tt, "remote bots host loaded", func() bool {
		r := app.remoteWorkspace()
		return r != nil && r.botsHost != nil && r.botsHost.loaded && !r.botsHost.reconnecting
	})
	env.closeFn = func() {
		runner.release()
		app.Close()
		ts.Close()
		eng.Close()
	}
	return env
}

func clickLastButtonNamed(tt *ui.Tester, name string) bool {
	var target ui.AccessInfo
	found := false
	for _, node := range tt.AccessAll() {
		if node.Role == ui.RoleButton && node.Name == name {
			target = node
			found = true
		}
	}
	if !found {
		return false
	}
	tt.ClickAt(ui.Point{X: target.Bounds.X + target.Bounds.W/2, Y: target.Bounds.Y + target.Bounds.H/2})
	return true
}

func TestBotsHostContractEmptyState(t *testing.T) {
	for _, isRemote := range []bool{false, true} {
		mode := "local"
		if isRemote {
			mode = "remote"
		}
		t.Run(mode, func(t *testing.T) {
			env := newContractEnv(t, isRemote, false, "en", false)
			defer env.closeFn()
			env.tester.Frame()
			if !env.tester.HasText(env.app.t("bots.emptySidebar")) {
				t.Fatalf("%s: expected empty sidebar copy, texts=%q", mode, env.tester.Texts())
			}
			if !env.tester.HasText(env.app.t("bots.createFirst")) {
				t.Fatalf("%s: expected createFirst button, texts=%q", mode, env.tester.Texts())
			}
		})
	}
}

func TestBotsHostContractDualAdapterFlow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		isRemote bool
		dark     bool
		locale   string
	}{
		{"local-light-en", false, false, "en"},
		{"local-dark-zh", false, true, "zh-Hans"},
		{"remote-light-en", true, false, "en"},
		{"remote-dark-zh", true, true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newContractEnv(t, tc.isRemote, tc.dark, tc.locale, true)
			defer env.closeFn()
			a, tt := env.app, env.tester
			host := a.activeBotHost()
			st := a.activeBotsState()

			// 1. Initial snapshot must NOT create an unread storm.
			if got := a.botsDotTone(); got == "unread" {
				t.Fatalf("unexpected unread nav dot after initial snapshot")
			}
			if len(st.unreadChats) != 0 {
				t.Fatalf("expected zero unread chats after initial snapshot, got %v", st.unreadChats)
			}

			// 2. Sidebar selection & group collapse.
			if !tt.HasText("Ops Squad") || !tt.HasText("Alpha Bot") {
				t.Fatalf("expected seeded group and bot in sidebar, texts=%q", tt.Texts())
			}
			if err := tt.Click("Alpha Bot"); err != nil {
				t.Fatalf("select Alpha Bot: %v", err)
			}
			tt.Frame()
			if st.activeBotID != env.botA.ID {
				t.Fatalf("expected active bot %q, got %q", env.botA.ID, st.activeBotID)
			}

			// Verify unread dot lights up when a new bot reply arrives in a non-active chat.
			sideChatID := env.botA.Chats[1].ID
			if !tc.isRemote {
				seedOrUpdateUnread(st, host.bots(), st.activeBotID, st.activeChat)
			}
			if _, err := env.mgr.AppendChatMessage(env.botA.ID, sideChatID, bots.BotMessage{
				ID:        "unread-msg-1",
				Kind:      "assistant",
				Sender:    env.botA.Name,
				Text:      "New arrival in side thread",
				CreatedAt: time.Now(),
			}); err != nil {
				t.Fatal(err)
			}
			if !tc.isRemote {
				seedOrUpdateUnread(st, host.bots(), st.activeBotID, st.activeChat)
			}
			host.refresh()
			frameUntil(t, tt, "unread indicator appears for side thread", func() bool {
				return st.unreadChats[env.botA.ID+":"+sideChatID] > 0 && a.botsDotToneForHost(host) != ""
			})

			// Capture primary workspace screenshot (Light & Dark for both adapters).
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "contract-"+tc.name+".png"), tt.Image())
			}

			// 3. Activity / Reasoning block expand & collapse.
			if !tt.HasText("Summary ready for review.") {
				t.Fatalf("expected seeded worklog summary message, texts=%q", tt.Texts())
			}
			worklogLbl := "Read 1 file"
			if tc.locale == "zh-Hans" {
				worklogLbl = "已读取 1 个文件"
			}
			if err := tt.Click(worklogLbl); err != nil {
				t.Fatalf("expand worklog %q: %v (texts=%q)", worklogLbl, err, tt.Texts())
			}
			tt.Frame()
			if !tt.HasText("Inspecting changed files") {
				t.Fatalf("expected reasoning entry visible after expand, texts=%q", tt.Texts())
			}
			if err := tt.Click(worklogLbl); err != nil {
				t.Fatalf("collapse worklog %q: %v", worklogLbl, err)
			}
			tt.Frame()
			if tt.HasText("Inspecting changed files") {
				t.Fatalf("expected reasoning entry hidden after collapse")
			}

			// 4. Send and cancel.
			st.composerDraft.Set("Contract run prompt")
			tt.Frame()
			if err := tt.Click(a.t("chat.send")); err != nil {
				t.Fatalf("click send: %v", err)
			}
			frameUntil(t, tt, "runner received contract prompt", func() bool {
				return env.runner.promptCount() >= 1
			})
			host.cancelChat(env.botA.ID, st.activeChat)
			frameUntil(t, tt, "cancel observed by runner", func() bool {
				return env.runner.cancelCount() >= 1
			})
			env.runner.release()
			env.runner.resetGate()

			// 5. Inspector tabs: Home (Goals + Automation create/edit).
			if !clickLastButtonNamed(tt, a.t("bots.insp.home")) {
				t.Fatalf("missing Home inspector tab")
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.auto.newBtn")); err != nil {
				t.Fatalf("open new automation modal: %v", err)
			}
			tt.Frame()
			st.autoTitle.Set("Morning Check")
			st.autoPrompt.Set("Summarize status")
			if err := tt.Click(a.t("bots.auto.saveBtn")); err != nil {
				t.Fatalf("save new automation: %v", err)
			}
			frameUntil(t, tt, "automation created", func() bool {
				b := env.mgr.BotByID(env.botA.ID)
				return b != nil && len(b.Automations) == 1
			})
			frameUntil(t, tt, "automation visible in UI", func() bool {
				return tt.HasText("Morning Check")
			})

			// 6. Connectors tab: multi-instance removal.
			if !clickLastButtonNamed(tt, a.t("bots.insp.connectors")) {
				t.Fatalf("missing Connectors inspector tab")
			}
			tt.Frame()
			if !tt.HasText("MCP One") || !tt.HasText("MCP Two") {
				t.Fatalf("expected both MCP connector instances visible, texts=%q", tt.Texts())
			}
			// Remove only the first MCP instance; second must remain.
			rmLabel := a.t("bots.apps.disconnect") + " MCP One"
			if err := tt.Click(rmLabel); err != nil {
				t.Fatalf("remove MCP One: %v", err)
			}
			frameUntil(t, tt, "only MCP Two remains", func() bool {
				b := env.mgr.BotByID(env.botA.ID)
				return b != nil && len(b.Connectors) == 1 && b.Connectors[0].Settings["name"] == "MCP Two"
			})

			// 7. Memory tab: MEMORY + client-side bot.json (AGENTS hidden on remote, visible on local).
			if !clickLastButtonNamed(tt, a.t("bots.insp.memory")) {
				t.Fatalf("missing Memory inspector tab")
			}
			tt.Frame()
			_, hasAgentsTab := tt.AccessByRole(ui.RoleButton, "AGENTS")
			if tc.isRemote && hasAgentsTab {
				t.Fatalf("remote host must hide AGENTS tab")
			}
			if !tc.isRemote && !hasAgentsTab {
				t.Fatalf("local host must show AGENTS tab")
			}
			if err := tt.Click("JSON"); err != nil {
				t.Fatalf("click JSON memory tab: %v", err)
			}
			tt.Frame()
			if !tt.HasText("bot.json") {
				t.Fatalf("expected client-side bot.json view on %s", tc.name)
			}

			// 8. Security tab: Allowed Repos (Browse button hidden on remote).
			if !clickLastButtonNamed(tt, a.t("bots.insp.security")) {
				t.Fatalf("missing Security inspector tab")
			}
			tt.Frame()
			if !tt.HasText(a.t("bots.insp.whoCanAsk")) {
				t.Fatalf("expected WhoCanAsk section in Security tab")
			}
			if _, ok := tt.Find(a.t("bots.reachReposBrowse")); tc.isRemote && ok {
				t.Fatalf("remote host must hide local Browse button")
			}

			// 9. Diff tab loads cleanly without mutating state during render.
			if !clickLastButtonNamed(tt, a.t("bots.insp.diff")) {
				t.Fatalf("missing Diff inspector tab")
			}
			tt.Frame()

			// 10. Right-click context menu & delete confirmation dialog + Escape dismissal.
			if err := tt.RightClick("Beta Bot"); err != nil {
				t.Fatalf("right-click Beta Bot: %v", err)
			}
			tt.Frame()
			if !tt.HasText(a.t("bots.pauseTitle")) || st.ctxMenuKind != "bot" {
				t.Fatalf("expected bot context menu open, texts=%q", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if st.ctxMenuKind != "" || tt.HasText(a.t("bots.pauseTitle")) {
				t.Fatalf("expected Escape to dismiss context menu (ctxMenuKind=%q)", st.ctxMenuKind)
			}

			// Reopen context menu, open Delete Confirmation dialog, and cancel via Escape.
			if err := tt.RightClick("Beta Bot"); err != nil {
				t.Fatalf("right-click Beta Bot for delete confirm: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.deleteBot")); err != nil {
				t.Fatalf("click deleteBot in context menu: %v", err)
			}
			tt.Frame()
			if !st.deleteOpen.Peek() || !tt.HasText(a.t("common.cancel")) {
				t.Fatalf("expected delete confirmation dialog open, deleteOpen=%v", st.deleteOpen.Peek())
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if st.deleteOpen.Peek() {
				t.Fatalf("expected Escape to dismiss delete confirmation dialog")
			}
			if env.mgr.BotByID(env.botB.ID) == nil {
				t.Fatalf("canceled delete must not remove Beta Bot")
			}

			// 11. Permission menu popover & Escape dismissal.
			if err := tt.Click(a.botPermissionLabel("Ask for approval")); err != nil {
				t.Fatalf("open permission popover: %v", err)
			}
			tt.Frame()
			if !st.permPickerOpen {
				t.Fatalf("expected permission popover open")
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if st.permPickerOpen || st.permPickerBotID != "" {
				t.Fatalf("expected Escape to dismiss permission popover (open=%v id=%q)", st.permPickerOpen, st.permPickerBotID)
			}
		})
	}
}

func TestBotsHostContractHostSwitchPreservesPerHostState(t *testing.T) {
	env := newContractEnv(t, true, false, "en", true)
	defer env.closeFn()
	a, tt := env.app, env.tester

	// Populate remote state (selection, draft, filter, inspector tab).
	remST := a.activeBotsState()
	remST.composerDraft.Set("draft on remote")
	remST.searchQuery.Set("Alpha")
	remST.inspectorTab.Set(botInspSecurity)
	remBotID := remST.activeBotID
	tt.Frame()

	// Switch to local host with distinct state.
	a.switchHost(remote.Host{})
	localMgr, err := bots.NewManager(filepath.Join(t.TempDir(), "local-bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	localBot, err := localMgr.CreateBot(bots.CreateBotInput{Name: "Local Solo", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	a.InitBotsManager(localMgr)
	a.setActivePage("bots")
	tt.Frame()

	locST := a.activeBotsState()
	locST.activeBotID = localBot.ID
	locST.composerDraft.Set("draft on local")
	locST.searchQuery.Set("Solo")
	locST.inspectorTab.Set(botInspMemory)
	tt.Frame()

	// Switch back to remote and verify remote state stayed intact.
	a.switchHost(env.host)
	a.setActivePage("bots")
	tt.Frame()
	gotRem := a.activeBotsState()
	if gotRem.activeBotID != remBotID || gotRem.composerDraft.Peek() != "draft on remote" || gotRem.searchQuery.Peek() != "Alpha" || gotRem.inspectorTab.Peek() != botInspSecurity {
		t.Fatalf("remote per-host state lost after switch: bot=%q draft=%q search=%q tab=%d",
			gotRem.activeBotID, gotRem.composerDraft.Peek(), gotRem.searchQuery.Peek(), gotRem.inspectorTab.Peek())
	}

	// Switch back to local and verify local state stayed intact.
	a.switchHost(remote.Host{})
	a.setActivePage("bots")
	tt.Frame()
	gotLoc := a.activeBotsState()
	if gotLoc.activeBotID != localBot.ID || gotLoc.composerDraft.Peek() != "draft on local" || gotLoc.searchQuery.Peek() != "Solo" || gotLoc.inspectorTab.Peek() != botInspMemory {
		t.Fatalf("local per-host state lost after switch: bot=%q draft=%q search=%q tab=%d",
			gotLoc.activeBotID, gotLoc.composerDraft.Peek(), gotLoc.searchQuery.Peek(), gotLoc.inspectorTab.Peek())
	}
}

func TestBotsHostContractRemoteErrorBannerAndRetry(t *testing.T) {
	app, tt := newHeadlessApp(true, "en")

	var failRefresh atomic.Bool
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/bots/snapshot":
			hits.Add(1)
			if failRefresh.Load() {
				http.Error(w, "upstream unavailable", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(remote.BotsSnapshot{
				HostName: "Banner Host",
				Bots: []*bots.Bot{{
					ID:       "b-banner",
					Name:     "Banner Bot",
					Provider: "claude",
					Avatar:   "penguin",
					Chats:    []bots.BotChat{{ID: "c1", Title: "Home"}},
				}},
			})
		case "/api/v1/bots/events":
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			if fl != nil {
				fl.Flush()
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	// Close app before srv so active SSE connections disconnect before httptest.Server.Close waits.
	defer app.Close()

	host := remote.Host{URL: srv.URL, Name: "Banner Host"}
	app.hosts.saved = append(app.hosts.saved, host)
	app.switchHost(host)
	app.setActivePage("bots")
	rw := app.remoteWorkspace()
	rh := rw.ensureBotsHost()
	frameUntil(t, tt, "initial remote snapshot loaded", func() bool {
		return rh.status().loaded && len(rh.bots()) == 1
	})

	// Trigger failed refresh after initial load: visible banner must appear with Retry.
	failRefresh.Store(true)
	rh.refresh()
	frameUntil(t, tt, "reconnecting/sync error banner visible", func() bool {
		st := rh.status()
		return st.errText != "" && tt.HasText(app.t("bots.remote.retry")) && strings.Contains(strings.Join(tt.Texts(), " "), "Banner Host")
	})
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "contract-remote-error-banner-dark.png"), tt.Image())
	}

	// Recover and click Retry: banner clears.
	failRefresh.Store(false)
	if err := tt.Click(app.t("bots.remote.retry")); err != nil {
		t.Fatalf("click Retry on banner: %v", err)
	}
	frameUntil(t, tt, "sync error banner cleared after retry", func() bool {
		return rh.status().errText == ""
	})
}
