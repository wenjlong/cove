package coveui

import (
	"testing"

	"cove/internal/bots"
	"cove/internal/components"
	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
)

func newTestRemoteBotHost(t *testing.T, a *App, snap remote.BotsSnapshot) (*remoteWorkspace, *remoteBotHost, *botsUIState) {
	t.Helper()
	h := remote.Host{URL: "http://127.0.0.1:0", Name: "Test Remote"}
	rw := a.ensureRemoteSession(h)
	// This test drives remote state directly and renders before mounting a tester.
	// Cancel the real loopback connect loops so they cannot race signal updates
	// with the headless frame.
	if rw.cancel != nil {
		rw.cancel()
	}
	rh := rw.ensureBotsHost()
	rh.loaded = true
	rh.applySnapshot(snap)
	a.hosts.saved = append(a.hosts.saved, h)
	a.hosts.current.Set(rw)
	a.setActivePage("bots")
	return rw, rh, rh.uiState()
}

func TestBotsModalsLocalCapabilitiesVisible(t *testing.T) {
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	a.InitBotsManager(mgr)
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "LocalBot", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	a.openBotChat(b.ID, b.Chats[0].ID)

	st := a.activeBotsState()
	st.newMenuOpen = true
	a.markBots()
	tt.Frame()

	for _, label := range []string{
		a.t("bots.menu.newBot"),
		a.t("bots.menu.templates"),
		a.t("bots.menu.newGroup"),
		a.t("bots.menu.import"),
		a.t("bots.menu.simulate"),
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("expected local New menu item %q to be visible", label)
		}
	}

	// Escape dismisses the New menu popover.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.newMenuOpen {
		t.Fatal("expected Escape to dismiss local New menu popover")
	}

	a.openCreateBotModal()
	tt.Frame()
	if _, ok := tt.Find(a.t("bots.permissionMode")); !ok {
		t.Fatal("expected permission mode selector in Create Bot modal")
	}
	if _, ok := tt.Find(a.t("bots.modal.templatesBtn")); !ok {
		t.Fatal("expected Templates button on local host")
	}
	st.createOpen.Set(false)

	a.openEditBotAvatarModal(b.ID)
	tt.Frame()
	if _, ok := tt.Find(a.t("bots.avatar.tabImage")); !ok {
		t.Fatal("expected Image tab in Avatar Studio on local host")
	}
}

func TestBotsModalsRemoteCapabilitiesHiddenAndMenusWork(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	a.ThemeMode = 1
	a.ensureSignals()
	defer a.Close()

	bot := &bots.Bot{
		ID:       "rem-bot-1",
		Name:     "RemoteBot",
		Slug:     "remote-bot",
		Provider: "claude",
		Avatar:   "penguin",
		Chats:    []bots.BotChat{{ID: "c1", Title: "Home"}},
	}
	_, rh, st := newTestRemoteBotHost(t, a, remote.BotsSnapshot{
		HostName: "Test Remote",
		Bots:     []*bots.Bot{bot},
		Groups:   []bots.BotGroup{{ID: "g1", Name: "Team", MemberBotIDs: []string{"rem-bot-1"}}},
		Repos:    []string{"acme/app"},
		Agents: []core.AgentInfo{{
			ID:        "claude",
			Name:      "Claude",
			Label:     "Claude Code",
			Enabled:   true,
			Installed: true,
		}},
	})

	pal := components.NewPalette(false)
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		a.renderBotsNewMenuPopover(pal, rh, st)
		a.renderBotsContextMenuPopover(pal, rh, st)
		a.renderEditBotAvatarModal(pal, rh, st)
		a.renderAddConnectorModal(pal, rh, st)
		a.renderAutomationModal(pal, rh, st)
		a.renderCreateGroupModal(pal, rh, st)
		a.renderCreateBotModal(pal, rh, st)
		a.renderCreateBotRepoPopover(pal, rh, st)
		a.renderBotTemplatesModal(pal, rh, st)
		a.renderImportBotModal(pal, rh, st)
		a.renderMoveWorktreeModal(pal, rh, st)
		a.renderSimInboundModal(pal, rh, st)
	}, 1320, 840)
	tt.SetLocale("en")

	// New Menu must NOT be suppressed when a.hosts.current != nil, and must hide local-only items.
	st.newMenuOpen = true
	bumpSig(rh.rev())
	tt.Frame()
	if _, ok := tt.Find(a.t("bots.menu.newBot")); !ok {
		t.Fatal("expected New Bot item on remote host")
	}
	if _, ok := tt.Find(a.t("bots.menu.newGroup")); !ok {
		t.Fatal("expected New Group item on remote host")
	}
	for _, hidden := range []string{a.t("bots.menu.templates"), a.t("bots.menu.import"), a.t("bots.menu.simulate")} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("expected local-only New menu item %q to be hidden on remote host", hidden)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.newMenuOpen {
		t.Fatal("expected Escape to dismiss remote New menu popover")
	}

	// Context Menu must NOT be suppressed when a.hosts.current != nil.
	st.ctxMenuKind = "bot"
	st.ctxMenuID = bot.ID
	bumpSig(rh.rev())
	tt.Frame()
	for _, item := range []string{a.t("bots.avatar.title"), a.t("bots.pauseTitle"), a.t("bots.deleteBot")} {
		if _, ok := tt.Find(item); !ok {
			t.Fatalf("expected bot context menu item %q on remote host", item)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.ctxMenuKind != "" {
		t.Fatal("expected Escape to dismiss remote context menu popover")
	}

	// Local-only modals must not render on remote host.
	st.templatesOpen.Set(true)
	st.importOpen.Set(true)
	st.moveWtOpen.Set(true)
	st.simOpen.Set(true)
	tt.Frame()
	for _, hidden := range []string{
		a.t("bots.tpl.title"),
		a.t("bots.modal.importTitle"),
		a.t("bots.modal.moveTitle"),
		a.t("bots.modal.simTitle"),
	} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("expected local-only modal %q to stay hidden on remote host", hidden)
		}
	}
	st.templatesOpen.Set(false)
	st.importOpen.Set(false)
	st.moveWtOpen.Set(false)
	st.simOpen.Set(false)

	// Avatar Studio hides Image tab on remote host while keeping Mascot and Badge tabs.
	st.avatarEditBotID = bot.ID
	st.avatarDraft = "file:/tmp/local.png"
	st.avatarTab.Set(2)
	st.avatarOpen.Set(true)
	tt.Frame()
	if _, ok := tt.Find(a.t("bots.avatar.tabImage")); ok {
		t.Fatal("expected Image tab to be hidden on remote host")
	}
	if _, ok := tt.Find(a.t("bots.avatar.tabMascot")); !ok {
		t.Fatal("expected Mascot tab to stay visible on remote host")
	}
	if _, ok := tt.Find(a.t("bots.avatar.tabBadge")); !ok {
		t.Fatal("expected Badge tab to stay visible on remote host")
	}
	st.avatarOpen.Set(false)

	// Connector modal defaults to manual mode and hides OAuth/CLI/MCP presets on remote host.
	st.connectorOpen.Set(true)
	st.connectorConfiguring = bots.ConnectorGitHub
	st.connectorShowAdvanced = true
	st.connectorMode.Set(0)
	bumpSig(rh.rev())
	tt.Frame()
	if _, ok := tt.Find(a.t("bots.apps.mcpURLLabel")); !ok {
		t.Fatal("expected manual MCP URL label for GitHub connector on remote host")
	}
	for _, hidden := range []string{
		a.t("bots.apps.oauthBtn"),
		a.t("bots.apps.localCLIBtn"),
		a.t("bots.apps.mcpPresetsLabel"),
	} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("expected %q to be hidden on remote host", hidden)
		}
	}
	st.connectorOpen.Set(false)

	// Automation modal renders edit title + event source picker on remote host.
	st.autoEditID = "au-1"
	st.autoMode = "event"
	st.autoEventSource = bots.EventGitHubReviewRequested
	st.autoTitle.Set("Review PRs")
	st.autoOpen.Set(true)
	bumpSig(rh.rev())
	tt.Frame()
	if _, ok := tt.Find(a.t("bots.auto.editTitle")); !ok {
		t.Fatal("expected Automation edit title on remote host")
	}
	if _, ok := tt.Find(a.t("bots.auto.eventGHReview")); !ok {
		t.Fatal("expected event source picker on remote host")
	}
	st.autoOpen.Set(false)

	// Create Group modal exposes routing_mode picker on remote host.
	st.createGroupOpen.Set(true)
	bumpSig(rh.rev())
	tt.Frame()
	if _, ok := tt.Find(a.t("bots.groupModeMention")); !ok {
		t.Fatal("expected routing mode mention option on remote host")
	}
	if _, ok := tt.Find(a.t("bots.groupModeCoordinator")); !ok {
		t.Fatal("expected routing mode coordinator option on remote host")
	}
	st.createGroupOpen.Set(false)

	// Create Bot modal hides Templates button and local Browse folder button for remote targets.
	st.createHostURL = rh.hostID()
	st.createRemoteAgents = rh.snap.Agents
	st.createRemoteAgentsLoaded = true
	st.createRemoteRepos = []Repo{{Name: "acme/app"}}
	st.createOpen.Set(true)
	st.createRepoPick = true
	bumpSig(rh.rev())
	tt.Frame()
	if _, ok := tt.Find(a.t("bots.permissionMode")); !ok {
		t.Fatal("expected permission picker on remote Create Bot modal")
	}
	if _, ok := tt.Find(a.t("bots.modal.templatesBtn")); ok {
		t.Fatal("expected Templates button hidden for remote target in Create Bot modal")
	}
	if _, ok := tt.Find(a.t("bots.modal.browseFolder")); ok {
		t.Fatal("expected local Browse folder button hidden for remote target")
	}
	if _, ok := tt.Find("@acme/app"); !ok {
		t.Fatal("expected remote repo option visible in Create Bot repo popover")
	}
}
