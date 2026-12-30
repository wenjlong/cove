package coveui

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/remote"

	"cove/internal/harnessfixture"
	"github.com/egoist/mygo/ui"
)

type failingWriteSecretStore struct {
	*bots.MemorySecretStore
	setErr error
}

func (f *failingWriteSecretStore) Set(key, value string) error {
	if f.setErr != nil {
		return f.setErr
	}
	return f.MemorySecretStore.Set(key, value)
}

func TestDesktopConnectorEditPreservesMetadataAndSurfacesErrors(t *testing.T) {
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()

	sec := &failingWriteSecretStore{MemorySecretStore: bots.NewMemorySecretStore()}
	mgr, err := bots.NewManager(t.TempDir(), sec)
	if err != nil {
		t.Fatal(err)
	}
	a.InitBotsManager(mgr)
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "ConnectorBot"})
	if err != nil {
		t.Fatal(err)
	}

	// Pre-configure Feishu with international Lark api_base and explicit SecretRef,
	// and Webhook with a stable HookID.
	if _, err := mgr.ConfigureConnector(b.ID, bots.ConnectorConfig{
		Kind:      bots.ConnectorFeishu,
		Enabled:   true,
		SecretRef: "custom/feishu/secret-ref",
		Settings: map[string]string{
			"app_id":   "cli_old",
			"api_base": "https://open.larksuite.com",
		},
	}, "initial-secret"); err != nil {
		t.Fatal(err)
	}
	whCfg, err := mgr.ConfigureConnector(b.ID, bots.ConnectorConfig{
		Kind:    bots.ConnectorWebhook,
		Enabled: true,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	origHookID := whCfg.HookID
	origWebhookTarget := whCfg.Target

	a.openBotChat(b.ID, b.Chats[0].ID)
	a.openAddConnectorModal()
	st := a.ensureBotsState()
	st.connectorSearch.Set("feishu")
	a.markBots()
	tt.Frame()

	// Edit Feishu app_id via modal and save.
	if err := tt.Click(a.t("bots.apps.addedBtn") + " " + a.botConnectorName(bots.ConnectorFeishu)); err != nil {
		t.Fatalf("open Feishu editor: %v", err)
	}
	tt.Frame()
	st.connectorAppID.Set("cli_updated")
	tt.Frame()
	if err := tt.Click(a.t("bots.apps.connectSave")); err != nil {
		t.Fatalf("save Feishu connector: %v", err)
	}
	tt.Frame()

	updated := mgr.BotByID(b.ID)
	var gotFeishu bots.ConnectorConfig
	for _, c := range updated.Connectors {
		if c.Kind == bots.ConnectorFeishu {
			gotFeishu = c
		}
	}
	if gotFeishu.Settings["app_id"] != "cli_updated" {
		t.Fatalf("expected updated app_id, got %+v", gotFeishu.Settings)
	}
	if gotFeishu.Settings["api_base"] != "https://open.larksuite.com" {
		t.Fatalf("expected api_base preserved across edit, got %+v", gotFeishu.Settings)
	}
	if gotFeishu.SecretRef != "custom/feishu/secret-ref" {
		t.Fatalf("expected SecretRef preserved across edit, got %q", gotFeishu.SecretRef)
	}

	// Re-open Webhook in modal and save: HookID and Target must survive.
	st.connectorSearch.Set("webhook")
	a.markBots()
	tt.Frame()
	if err := tt.Click(a.t("bots.apps.addedBtn") + " " + a.botConnectorName(bots.ConnectorWebhook)); err != nil {
		t.Fatalf("open Webhook editor: %v", err)
	}
	tt.Frame()
	if err := tt.Click(a.t("bots.apps.connectSave")); err != nil {
		t.Fatalf("save Webhook connector: %v", err)
	}
	tt.Frame()
	var gotWH bots.ConnectorConfig
	for _, c := range mgr.BotByID(b.ID).Connectors {
		if c.Kind == bots.ConnectorWebhook {
			gotWH = c
		}
	}
	if gotWH.HookID != origHookID || gotWH.Target != origWebhookTarget {
		t.Fatalf("expected HookID=%q Target=%q preserved, got %+v", origHookID, origWebhookTarget, gotWH)
	}

	// Surface secret store write failure: modal stays open and shows error toast (not enabled toast).
	sec.setErr = errors.New("keychain write denied")
	st.connectorSearch.Set("feishu")
	a.markBots()
	tt.Frame()
	if err := tt.Click(a.t("bots.apps.addedBtn") + " " + a.botConnectorName(bots.ConnectorFeishu)); err != nil {
		t.Fatalf("re-open Feishu editor: %v", err)
	}
	tt.Frame()
	st.connectorToken.Set("new-secret-fails")
	tt.Frame()
	if err := tt.Click(a.t("bots.apps.connectSave")); err != nil {
		t.Fatalf("click save expecting error: %v", err)
	}
	tt.Frame()
	if st.connectorConfiguring != bots.ConnectorFeishu {
		t.Fatalf("expected connector editor to stay open on save error, got %q", st.connectorConfiguring)
	}
	if _, ok := tt.Find("store connector secret: keychain write denied"); !ok {
		t.Fatal("expected error toast with keychain write denied")
	}

	// Surface toggle switch error in inspector when bot.json cannot be replaced
	// (using a directory blocker so persistence fails on both POSIX and Windows NTFS).
	sec.setErr = nil
	st.connectorOpen.Set(false)
	st.inspectorTab.Set(botInspConnectors)
	tt.Frame()
	botJSON := filepath.Join(mgr.Store().BotDir(b.Slug), "bot.json")
	origBotJSON, err := os.ReadFile(botJSON)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(botJSON); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(botJSON, "blocker"), 0o700); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.RemoveAll(botJSON)
		_ = os.WriteFile(botJSON, origBotJSON, 0o600)
	}()
	if err := tt.Click(a.botConnectorName(bots.ConnectorFeishu)); err != nil {
		t.Fatalf("toggle Feishu switch: %v", err)
	}
	tt.Frame()
	// Connector must remain enabled when persistence fails.
	var stillEnabled bool
	for _, c := range mgr.BotByID(b.ID).Connectors {
		if c.Kind == bots.ConnectorFeishu {
			stillEnabled = c.Enabled
		}
	}
	if !stillEnabled {
		t.Fatal("expected Feishu connector to remain enabled after failed toggle save")
	}
}

func TestImportBotModalExpandsTildePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// 1. Subfolder under ~/.orca/bots discovered via tilde path.
	orcaBotDir := filepath.Join(home, ".orca", "bots", "tilde-scout")
	if err := os.MkdirAll(orcaBotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orcaBotDir, "SOUL.md"), []byte("# Tilde Scout\n\nSynthetic bot."), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Direct single-bot folder under ~/direct-bot imported via direct button.
	directBotDir := filepath.Join(home, "direct-bot")
	if err := os.MkdirAll(directBotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directBotDir, "SOUL.md"), []byte("# Direct Tilde Bot\n\nSynthetic."), 0o600); err != nil {
		t.Fatal(err)
	}

	a, tt := newHeadlessApp(false, "en")
	defer a.Close()
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	a.InitBotsManager(mgr)
	a.sig.activePage.Set("bots")
	a.openImportBotModal()
	st := a.ensureBotsState()
	st.importDir.Set("~/.orca/bots")
	a.markBots()
	tt.Frame()

	if _, ok := tt.Find("Tilde Scout (tilde-scout)"); !ok {
		t.Fatal("expected ~/.orca/bots to expand and list Tilde Scout")
	}

	// Direct import via ~/direct-bot.
	st.importDir.Set("~/direct-bot")
	a.markBots()
	tt.Frame()
	if err := tt.Click(a.t("bots.modal.importDirectBtn")); err != nil {
		t.Fatalf("click direct import: %v", err)
	}
	tt.Frame()
	if mgr.BotBySlug("direct-bot") == nil {
		t.Fatalf("expected direct-bot to be imported via ~/direct-bot, bots=%+v", mgr.Bots())
	}
}

func TestRemoteBotsConnectorStatusBlockedApprovalAndAllowlistUI(t *testing.T) {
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
			app, tt := newHeadlessApp(tc.dark, tc.locale)

			tmp := t.TempDir()
			eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
				PrefsPath: filepath.Join(tmp, "prefs.json"),
				HostName:  "Remote Auth Studio",
				Version:   "v0.99.0",
				HookPort:  "0",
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
				Name:      "Remote Guard",
				Avatar:    "penguin",
				Provider:  "claude",
				OwnerName: "Owner",
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mgr.ConfigureConnector(remoteBot.ID, bots.ConnectorConfig{
				Kind:    bots.ConnectorFeishu,
				Enabled: true,
			}, ""); err != nil {
				t.Fatal(err)
			}
			mgr.Connectors().ApplyResidentStatus(map[string]string{remoteBot.ID + ":feishu": "missingSecret"})

			if _, err := mgr.HandleInbound(context.Background(), bots.InboundEvent{
				BotID:        remoteBot.ID,
				Connector:    bots.ConnectorFeishu,
				ChannelLabel: "Feishu · oc_remote",
				ExternalKey:  "feishu:oc_remote",
				SenderID:     "ou_remote_ui",
				SenderName:   "Remote Guest",
				Text:         "deploy staging",
			}); !errors.Is(err, bots.ErrUnauthorizedSender) {
				t.Fatalf("expected ErrUnauthorizedSender, got %v", err)
			}

			auth, err := remote.NewAuthStore("")
			if err != nil {
				t.Fatal(err)
			}
			code := auth.CreatePairingCodeWithScopes(5*time.Minute, []string{remote.ScopeAdmin})
			srv := remote.NewServer(eng, auth)
			srv.SetBots(mgr, fakeRemoteBotRunner{})
			ts := httptest.NewServer(srv)
			defer ts.Close()
			// Close app before ts so SSE streams disconnect before httptest.Server.Close waits.
			defer app.Close()

			host, err := remote.PairHost(context.Background(), ts.URL, code, "Desktop Test")
			if err != nil {
				t.Fatal(err)
			}

			app.switchHost(host)
			tt.Frame()
			if err := tt.Click(app.t("bots.title")); err != nil {
				t.Fatalf("open remote bots: %v", err)
			}
			frameUntil(t, tt, "remote bots loaded with blocked card", func() bool {
				r := app.remoteWorkspace()
				return r != nil && r.botsHost != nil && r.botsHost.loaded && len(r.botsHost.snap.Bots) == 1
			})
			tt.Advance(250 * time.Millisecond)

			// 1. Blocked-sender card renders with Allow button; clicking approves sender on remote host.
			if _, ok := tt.Find(app.t("bots.blockedTitle")); !ok {
				t.Fatal("blocked sender card title not rendered in remote bot chat")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "remote-bots-blocked-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click(app.t("bots.allowSender")); err != nil {
				t.Fatalf("click remote allow sender: %v", err)
			}
			frameUntil(t, tt, "remote blocked sender approved", func() bool {
				_, ok := bots.CheckSender(mgr.BotByID(remoteBot.ID), "feishu", "ou_remote_ui", "")
				return ok
			})
			frameUntil(t, tt, "remote UI reflects sender allowed", func() bool {
				_, ok := tt.Find(app.t("bots.senderAllowed"))
				return ok
			})

			// 2. Connectors inspector tab shows connector status badge from BotsSnapshot.
			// Pick the last matching RoleButton because zh-Hans also has a subheader "连接器" action button before the inspector tab bar.
			var tabBtn ui.AccessInfo
			foundTab := false
			for _, node := range tt.AccessAll() {
				if node.Role == ui.RoleButton && node.Name == app.t("bots.insp.connectors") {
					tabBtn = node
					foundTab = true
				}
			}
			if !foundTab {
				t.Fatalf("missing remote connectors tab button %q", app.t("bots.insp.connectors"))
			}
			tt.ClickAt(ui.Point{X: tabBtn.Bounds.X + tabBtn.Bounds.W/2, Y: tabBtn.Bounds.Y + tabBtn.Bounds.H/2})
			tt.Frame()
			if _, ok := tt.Find(app.t("bots.connection.missingSecret")); !ok {
				t.Fatalf("missingSecret connector status badge %q not shown in remote inspector (tab=%d, texts=%q)", app.t("bots.connection.missingSecret"), app.remoteWorkspace().botsUI.inspectorTab.Peek(), tt.Texts())
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "remote-bots-connectors-"+tc.name+".png"), tt.Image())
			}

			// 3. Security inspector tab shows WhoCanAsk allowlist, supports adding raw ID and Keep only me.
			if err := tt.Click(app.t("bots.insp.security")); err != nil {
				t.Fatalf("click remote security tab: %v", err)
			}
			tt.Frame()
			if _, ok := tt.Find(app.t("bots.insp.whoCanAsk")); !ok {
				t.Fatal("WhoCanAsk section missing from remote security inspector")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "remote-bots-security-"+tc.name+".png"), tt.Image())
			}
			r := app.remoteWorkspace()
			r.botsUI.newUserDraft.Set("Feishu_User_88")
			tt.Frame()
			if err := tt.Click(app.t("bots.add")); err != nil {
				t.Fatalf("click remote add allowed user: %v", err)
			}
			frameUntil(t, tt, "remote allowed user added with raw ID", func() bool {
				_, ok := bots.CheckSender(mgr.BotByID(remoteBot.ID), "feishu", "Feishu_User_88", "")
				return ok
			})
			if err := tt.Click(app.t("bots.keepOnlyMe")); err != nil {
				t.Fatalf("click remote keep only me: %v", err)
			}
			frameUntil(t, tt, "remote non-owner callers revoked", func() bool {
				b := mgr.BotByID(remoteBot.ID)
				return b != nil && len(b.WhoCanAsk) == 1
			})
		})
	}
}
