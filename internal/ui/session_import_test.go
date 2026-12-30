package coveui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harness"

	"github.com/egoist/mygo/ui"
)

func TestSessionImportSettings(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("CODEX_HOME", root)
			if err := os.MkdirAll(filepath.Join(root, "sessions"), 0700); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 3; i++ {
				id := fmt.Sprintf("mock-%d", i)
				body := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,"source":"cli"}}
{"type":"event_msg","payload":{"type":"user_message","message":"Sample %d"}}
{"type":"event_msg","payload":{"type":"agent_message","message":"Answer"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7},"total_token_usage":{"input_tokens":10,"output_tokens":6,"total_tokens":16,"cached_input_tokens":2,"reasoning_output_tokens":1},"model_context_window":100}}}`, id, root, i)
				if err := os.WriteFile(filepath.Join(root, "sessions", id+".jsonl"), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			a, tester := newHeadlessApp(locale == "zh-Hans", locale)
			t.Cleanup(a.Close)
			a.PrefsPath = filepath.Join(root, "prefs.json")
			a.clearDemoData()
			useProductionSessionRegistry(t, a)
			setTestThreads(a, &Thread{ID: "existing", Provider: ProviderCodex, Workspace: WorkspaceWorktree, SessionID: "mock-3", WorktreePath: root}, &Thread{ID: "other", Provider: ProviderClaude, Workspace: WorkspaceQuick, SessionID: "mock-2"})
			a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: {Installed: true}, agent.ProviderClaude: {Installed: true}}
			a.EnabledAgents[ProviderCodex] = false
			a.OpenSettings()
			a.SettingsSection = settingsSecAgents
			a.SettingsSearch = "Codex"
			a.Sync()
			tester.Frame()
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
				tester.Advance(270 * time.Millisecond)
			}
			shot := func(name string) {
				if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "import-"+name+"-"+locale+".png"), tester.Image())
				}
			}
			click(a.tf("settings.agents.toggle", map[string]any{"agent": "Codex"}))
			wait := func() {
				frameUntil(t, tester, "offer import", func() bool { return tester.HasText(a.t("history.all")) })
				tester.Advance(270 * time.Millisecond)
			}
			wait()
			shot("offer")
			click(a.t("history.later"))
			prefs, err := config.Load(a.PrefsPath)
			if err != nil || !prefs.HistoryChecked["codex"] || len(a.threads()) != 2 {
				t.Fatalf("decline not persisted: %v", err)
			}
			click(a.t("history.import"))
			wait()
			click(a.t("history.choose"))

			if tester.HasText("Sample 3") {
				t.Fatal("worktree session offered twice")
			}
			click("Sample 2")
			if !tester.HasText(a.tf("onboarding.selectedCount", map[string]any{"count": 1})) {
				t.Fatal("missing selection count")
			}
			shot("picker")
			click(a.t("history.selected"))
			frameUntil(t, tester, "import selected", func() bool { return len(a.threads()) == 3 })
			th := a.threads()[0]
			if !th.isQuickChat() || th.hasGitRepo() || th.WorktreePath != "" || th.RepoID != "" || th.SessionID != "mock-2" || th.Title != "Sample 2" || len(th.Messages) != 2 || len(a.repos()) != 0 {
				t.Fatalf("unexpected chat %#v", th)
			}
			wantUsage := MessageUsage{InputTokens: 10, OutputTokens: 6, TotalTokens: 16, CachedTokens: 2, ThinkingTokens: 1, ContextUsed: 7, ContextWindow: 100}
			if got := th.Messages[1].Usage; got == nil || *got != wantUsage {
				t.Fatalf("usage differs from live Codex totals and context: %+v", got)
			}
			tester.Advance(270 * time.Millisecond)
			click(a.t("history.import"))
			wait()
			click(a.t("history.all"))
			frameUntil(t, tester, "import remaining", func() bool { return len(a.threads()) == 4 })
			prefs, err = config.Load(a.PrefsPath)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := newHeadlessApp(false, "en")
			defer b.Close()
			b.ApplyPreferences(a.PrefsPath, prefs)
			restored := b.threadByID(th.ID)
			if restored == nil || b.effectiveWorkDir(restored) != root || restored.SessionID != th.SessionID || len(restored.Messages) != 2 || !b.historyChecked["codex"] {
				t.Fatalf("restore %#v", restored)
			}
			if got := restored.Messages[1].Usage; got == nil || *got != wantUsage {
				t.Fatalf("usage after restart: %+v", got)
			}
		})
	}
}

func TestSessionImportResume(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	a.clearDemoData()
	runner := &captureRunner{}
	a.Runner = runner
	th := &Thread{ID: "mock", Provider: ProviderCodex, SessionID: "mock-id", Workspace: WorkspaceQuick, ImportedDir: new(filepath.Join(t.TempDir(), "missing")), Messages: []*Message{{ID: "mock-user", IsUser: true, Text: "Previous"}}}
	setTestThreads(a, th)
	a.openThreadInPane(a.focusedPane(), th.ID)
	tab := a.activeTab()
	tab.ComposerInput = "Next"
	a.Sync()
	tester.Frame()
	chosen := ""
	a.pickHistoryDir = func(string) string { return chosen }
	send := func() {
		a.sendMessageInTab(a.focusedPane(), tab)
		frameUntil(t, tester, "directory check", func() bool { return !th.checkingDir })
	}
	send()
	if _, ok := runner.lastRequest(); ok || tab.ComposerInput != "Next" || len(th.Messages) != 1 {
		t.Fatal("cancel must keep draft and history")
	}
	chosen = t.TempDir()
	send()
	frameUntil(t, tester, "resume", func() bool { _, ok := runner.lastRequest(); return ok })
	req, _ := runner.lastRequest()
	if !req.RequireResume || req.SessionID != "mock-id" || req.WorktreePath != chosen || req.Prompt != "Next" {
		t.Fatalf("bad resume %#v", req)
	}
}

func TestSessionImportPreservesLongHistory(t *testing.T) {
	th := &Thread{Workspace: WorkspaceQuick, ImportedDir: new("")}
	for i := range 85 {
		th.Messages = append(th.Messages, &Message{ID: fmt.Sprint(i), Text: "Sample"})
	}
	if savedMessageCountForTest(t, th) != 85 {
		t.Fatal("truncated imported conversation")
	}
}

func TestSessionImportChangedDraft(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th, tab := a.activeThread(), a.activeTab()
	th.ImportedDir = new(t.TempDir())
	tab.ComposerInput = "first"
	n := len(th.Messages)
	a.sendMessageInTab(a.focusedPane(), tab)
	tab.ComposerInput = "second draft"
	frameUntil(t, tester, "directory check", func() bool { return !th.checkingDir })
	if tab.ComposerInput != "second draft" || len(th.Messages) != n {
		t.Fatal("sent an edited draft without confirmation")
	}
}

func TestSessionImportFirstEnableQueue(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderClaude: {Installed: true}, agent.ProviderCodex: {Installed: true}, agent.ProviderPi: {Installed: true}}
	a.EnabledAgents[ProviderPi] = true
	a.listSessions = func(_ context.Context, id harness.ID) ([]harness.NativeSessionSummary, error) {
		if id == "claude" {
			return nil, nil
		}
		return []harness.NativeSessionSummary{{Ref: harness.SessionRef{Harness: id, ID: "mock"}, Title: "Sample"}}, nil
	}
	a.offerHistory(ProviderClaude)
	a.offerHistory(ProviderCodex)
	a.offerHistory(ProviderPi)
	frameUntil(t, tester, "first nonempty provider", func() bool { return a.sig.historyOpen.Peek() })
	if a.history.provider != ProviderCodex {
		t.Fatal("empty provider should be skipped")
	}
	tester.Advance(260 * time.Millisecond)
	tester.Key(0, ui.KeyEscape)
	frameUntil(t, tester, "second provider", func() bool { return a.history.provider == ProviderPi && a.sig.historyOpen.Peek() })
	tester.Advance(260 * time.Millisecond)
	tester.Key(0, ui.KeyEscape)
	frameUntil(t, tester, "closed", func() bool { return a.history.provider == "" })
	a.offerHistory(ProviderCodex)
	if a.history.provider != "" {
		t.Fatal("declined offer repeated")
	}
}

func TestSessionImportTUIMissingDir(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	a.clearDemoData()
	th := seedTUIThread(t, a, core.Thread{
		ID: "th-tui-missing-dir", Title: "TUI missing dir", Branch: "feat/tui-missing-dir",
		Workspace: "quick", Provider: "claude", SessionID: "mock", ImportedDir: new(""), Status: "ready",
	})
	a.loadSessionTranscript = nil
	a.pickHistoryDir = func(string) string { return "" }
	a.Sync()
	tester.Frame()
	clickModeSegment(t, tester, "TUI")
	frameUntil(t, tester, "directory prompt", func() bool { return !th.checkingDir })
	if th.tuiUsed || a.activeTab().ViewMode != 0 {
		t.Fatal("TUI ran without a directory")
	}
	dir := t.TempDir()
	a.pickHistoryDir = func(string) string { return dir }
	clickModeSegment(t, tester, "TUI")
	frameUntil(t, tester, "directory prompt", func() bool { return !th.checkingDir })
	if !th.tuiUsed || a.activeTab().ViewMode != 1 || *th.ImportedDir != dir {
		t.Fatal("TUI failed to reuse selected directory")
	}
}
