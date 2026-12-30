package coveui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/harness"
	"github.com/egoist/mygo/ui"
)

func TestAgentsPage(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		dark         bool
	}{
		{"dark", "zh-Hans", true},
		{"light", "zh-Hans", false},
		{"compact-dark", "en", true},
		{"compact-light", "en", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()
			if tc.locale == "en" {
				tt.Resize(880, 580)
			}
			a.CLIStatus = make(map[agent.Provider]agent.CLIStatus, len(availableModels))
			for _, m := range availableModels {
				a.CLIStatus[agent.Provider(m.Provider)] = agent.CLIStatus{Installed: false}
			}
			a.CLIStatus[agent.ProviderClaude] = agent.CLIStatus{Installed: true, Path: "/usr/local/bin/claude"}
			a.CLIStatus[agent.ProviderCodex] = agent.CLIStatus{Installed: true, Path: "/usr/local/bin/codex"}
			a.EnabledAgents[ProviderClaude] = true
			a.EnabledAgents[ProviderCodex] = true
			a.AgentUpdates = map[Provider]*AgentUpdateEntry{
				ProviderClaude: {
					Phase:          AgentUpdateAvailable,
					CurrentVersion: "1.0.0",
					LatestVersion:  "1.1.0",
					InstallMethod:  agent.InstallMethodNpm,
				},
			}
			a.Sync()

			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}

			click(a.t("agents.title"))
			if a.activePage != "agents" {
				t.Fatalf("expected activePage=agents, got %q", a.activePage)
			}
			if !tt.HasText(a.t("settings.agents.updateNow")) {
				t.Fatal("expected inline Update button when AgentUpdateAvailable")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "agents-"+tc.name+".png"), tt.Image())
			}

			// Switch to Codex and exercise the live default model picker + Escape close.
			click("Codex CLI")
			if got := a.selectedAgentProvider().Provider; got != ProviderCodex {
				t.Fatalf("expected selected provider Codex, got %q", got)
			}
			if !tt.HasText("codex") || !tt.HasText(a.t("settings.agents.defaultModel")) {
				t.Fatal("expected Codex CLI details in agent profile")
			}
			click("Codex " + a.t("settings.agents.defaultModel"))
			if !a.ModelPicker.Open || !a.ModelPicker.ForSettings || a.ModelPicker.Provider != ProviderCodex {
				t.Fatalf("expected settings model picker to open for Codex, got %+v", a.ModelPicker)
			}
			tt.Key(0, ui.KeyEscape)
			if a.ModelPicker.Open {
				t.Fatal("expected Escape to close model picker while on Agents page")
			}

			// Toggle per-agent quota tracking directly from the Agents page.
			quotaLabel := a.tf("quota.toggle", map[string]any{"agent": "Codex"})
			click(quotaLabel)
			if !a.quota.tracked[ProviderCodex] {
				t.Fatal("expected Codex quota tracking to enable")
			}
			click(quotaLabel)
			if a.quota.tracked[ProviderCodex] {
				t.Fatal("expected Codex quota tracking to disable")
			}

			// Missing CLI is grouped separately and shows an install callout card.
			click("Pi")
			if !tt.HasText(a.t("settings.agents.installNow")) || !tt.HasText(a.tf("cli.agentNotDetected", map[string]any{"agent": "Pi"})) {
				t.Fatal("expected install callout card for missing CLI")
			}
			if tt.HasText(a.t("chat.tuiNewSession")) {
				t.Fatal("expected Start new session CTA to be hidden for uninstalled CLI")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "agents-missing-"+tc.name+".png"), tt.Image())
			}

			// Collapse and reopen the Agents sidebar.
			click(a.t("tab.toggleSidebarLabel"))
			tt.Advance(400 * time.Millisecond)
			if !a.ensureAgentsCollapsed().Peek() {
				t.Fatal("expected agents sidebar to collapse")
			}
			click(a.t("tab.toggleSidebarLabel"))
			tt.Advance(400 * time.Millisecond)
			if a.ensureAgentsCollapsed().Peek() {
				t.Fatal("expected agents sidebar to reopen")
			}

			// Start a new quick chat session for an installed agent.
			click("Codex CLI")
			click(a.t("chat.tuiNewSession"))
			if a.activePage != "" {
				t.Fatalf("expected new session to return to workspace, got %q", a.activePage)
			}
			tab := a.activeTab()
			if tab == nil || tab.ThreadID != "" || tab.NewProvider != ProviderCodex {
				t.Fatalf("expected blank tab pre-selected with Codex, got %+v", tab)
			}
			if ow := tt.OwnedWrites(); len(ow) > 0 {
				t.Fatalf("unexpected signal writes during render: %v", ow)
			}
		})
	}
}

func TestAgentsPageHistoryImport(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			a, tt := newHeadlessApp(locale == "en", locale)
			defer a.Close()
			a.clearDemoData()
			if locale == "en" {
				tt.Resize(880, 580)
			}
			root := t.TempDir()
			t.Setenv("CODEX_HOME", root)
			if err := os.Mkdir(filepath.Join(root, "sessions"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "sessions", "sample.jsonl"), []byte(`{"type":"session_meta","payload":{"id":"sample","cwd":"/sample","source":"cli"}}
{"type":"event_msg","payload":{"type":"user_message","message":"Example"}}`), 0600); err != nil {
				t.Fatal(err)
			}
			a.CLIStatus = make(map[agent.Provider]agent.CLIStatus)
			for _, m := range availableModels {
				p := agent.Provider(m.Provider)
				a.CLIStatus[p] = agent.CLIStatus{Installed: p == agent.ProviderCodex || p == agent.ProviderZCode || p == agent.ProviderHermes || p == agent.ProviderGrok}
			}
			useProductionSessionRegistry(t, a)
			a.PrefsPath = filepath.Join(root, "prefs.json")
			a.Sync()
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				tt.Advance(280 * time.Millisecond)
			}
			click(a.t("agents.title"))
			click("ZCode")
			if !tt.HasText(a.t("history.import")) {
				t.Fatal("ZCode has no import action")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "zcode-profile-"+locale+".png"), tt.Image())
			}
			click("Hermes")
			if !tt.HasText(a.t("history.import")) {
				t.Fatal("Hermes has no import action")
			}
			click("Grok Build")
			if !tt.HasText(a.t("history.unsupported")) || tt.HasText(a.t("history.import")) {
				t.Fatal("unsupported agent should explain availability")
			}
			click("Pi")
			if tt.HasText(a.t("history.import")) || tt.HasText(a.t("history.unsupported")) {
				t.Fatal("missing agent should only offer installation")
			}
			click("Codex CLI")
			click(a.t("history.import"))
			frameUntil(t, tt, "offer import on Agents page", func() bool { return tt.HasText(a.t("history.all")) })
			tt.Advance(280 * time.Millisecond)
			click(a.t("history.choose"))
			click("Example")
			click(a.t("history.selected"))
			frameUntil(t, tt, "selected session", func() bool { return len(a.threads()) == 1 })
			if th := a.threads()[0]; th.SessionID != "sample" || th.Provider != ProviderCodex || !th.isQuickChat() {
				t.Fatalf("wrong session %+v", th)
			}
		})
	}
}

func TestSupportedAgentProfilesOfferHistory(t *testing.T) {
	a, tt := newHeadlessApp(false, "zh-Hans")
	defer a.Close()
	a.clearDemoData()
	a.PrefsPath = filepath.Join(t.TempDir(), "prefs.json")
	a.CLIStatus = make(map[agent.Provider]agent.CLIStatus)
	providers := []Provider{ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderOpenCode, ProviderHermes, ProviderZCode, ProviderPi}
	for _, p := range providers {
		a.CLIStatus[agent.Provider(p)] = agent.CLIStatus{Installed: true}
	}
	a.listSessions = func(_ context.Context, id harness.ID) ([]harness.NativeSessionSummary, error) {
		return []harness.NativeSessionSummary{{Ref: harness.SessionRef{Harness: id, ID: "example"}, Title: string(id)}}, nil
	}
	a.Sync()
	if err := tt.Click(a.t("agents.title")); err != nil {
		t.Fatal(err)
	}
	for _, p := range providers {
		a.ensureSelectedAgent().Set(p)
		tt.Frame()
		if err := tt.Click(a.t("history.import")); err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		frameUntil(t, tt, "import offer", func() bool { return a.sig.historyOpen.Peek() })
		if a.history.sessions[0].Title != string(p) {
			t.Fatalf("opened wrong provider for %v", p)
		}
		tt.Advance(300 * time.Millisecond)
		tt.Key(0, ui.KeyEscape)
		frameUntil(t, tt, "dismiss", func() bool { return a.history.provider == "" })
		tt.Advance(300 * time.Millisecond)
	}
}
