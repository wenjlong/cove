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
	"cove/internal/extsync"
	"cove/internal/harness"
)

func TestExternalSyncUIFlowLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			repoDir := filepath.Join(dir, "orca-repo")
			if err := os.MkdirAll(repoDir, 0o755); err != nil {
				t.Fatal(err)
			}
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(dir, "cove", "preferences.json")
			app.clearDemoData()
			app.externalSyncDetectFunc = func(extsync.Options) []extsync.SourceStatus {
				return []extsync.SourceStatus{
					{Source: extsync.SourceOrca, Detected: true, Path: "/synthetic/Orca"},
					{Source: extsync.SourceT3Code, Detected: false},
				}
			}
			app.externalSyncPullFunc = func(_ context.Context, _ extsync.Source, _ extsync.Options) extsync.Snapshot {
				return extsync.Snapshot{
					Sources: []extsync.SourceStatus{
						{Source: extsync.SourceOrca, Detected: true, Path: "/synthetic/Orca"},
						{Source: extsync.SourceT3Code, Detected: false},
					},
					Repos: []extsync.RepoSnapshot{
						{Source: extsync.SourceOrca, ExternalID: "repo-ui", Name: "OrcaApp", Path: repoDir},
					},
					Threads: []extsync.ThreadSnapshot{
						{
							Source:          extsync.SourceOrca,
							ExternalID:      "sess-ui",
							RepoExternalID:  "repo-ui",
							RepoPath:        repoDir,
							Title:           "Orca Session",
							WorktreePath:    repoDir,
							IsMainRepo:      true,
							Provider:        agent.ProviderClaude,
							NativeSessionID: "claude-native-ui",
							Messages: []extsync.MessageSnapshot{
								{ID: "ui-m1", IsUser: true, Text: "Hello from Orca"},
								{ID: "ui-m2", IsUser: false, Text: "Orca reply"},
							},
						},
					},
				}
			}

			app.OpenSettings()
			frameUntil(t, tester, "external sync sources detected", func() bool {
				return len(app.ExternalSync.Sources) == 2
			})
			if err := tester.Click("External Sync"); err != nil {
				t.Fatalf("click External Sync nav: %v", err)
			}
			if err := tester.Click("Sync all"); err != nil {
				t.Fatalf("click Sync all: %v", err)
			}
			frameUntil(t, tester, "external sync finished", func() bool {
				return !app.ExternalSync.Syncing && app.ExternalSync.LastSummary != nil
			})
			if len(app.repos()) != 1 || len(app.threads()) != 1 {
				t.Fatalf("expected 1 repo and 1 thread, got repos=%d threads=%d", len(app.repos()), len(app.threads()))
			}
			th := app.threads()[0]
			if th.SessionID != "claude-native-ui" || th.ExternalSource != "orca" || th.ExternalID != "sess-ui" {
				t.Fatalf("imported thread metadata = %+v", th)
			}
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) != 2 || canonical.Messages[0].Text != "Hello from Orca" ||
				canonical.Messages[1].Text != "Orca reply" {
				t.Fatalf("canonical imported transcript = %+v, %v", canonical.Messages, err)
			}
			if !tester.HasText("Synced 1 new projects, 1 new sessions, 0 updated.") {
				t.Fatal("expected sync summary rendered in Settings")
			}
			app.closeSettings()
			app.selectThread(th.ID)
			frameUntil(t, tester, "imported external thread rendered", func() bool {
				return tester.HasText("Hello from Orca") && tester.HasText("Orca reply")
			})
			saved, err := config.LoadThreadMessages(app.PrefsPath, th.ID)
			if err != nil || len(saved) != 2 || saved[1].Text != "Orca reply" {
				t.Fatalf("persisted external transcript = %+v, %v", saved, err)
			}
		})
	}
}

func writeSyntheticCodexSession(t *testing.T, root, id, title string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,"source":"cli"}}
{"type":"event_msg","payload":{"type":"user_message","message":%q}}
{"type":"event_msg","payload":{"type":"agent_message","message":"Imported answer"}}
`, id, root, title)
	if err := os.WriteFile(filepath.Join(root, "sessions", id+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSessionImportUIFlowLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("CODEX_HOME", root)
			writeSyntheticCodexSession(t, root, "mock-ui", "Sample UI")
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(root, "prefs.json")
			app.clearDemoData()
			app.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: {Installed: true}}
			app.EnabledAgents[ProviderCodex] = true
			useProductionSessionRegistry(t, app)
			app.OpenSettings()
			app.SettingsSection = settingsSecAgents
			app.SettingsSearch = "Codex"
			app.Sync()
			tester.Frame()
			if err := tester.Click(app.t("history.import")); err != nil {
				t.Fatalf("click import history: %v", err)
			}
			frameUntil(t, tester, "history import offered", func() bool {
				return tester.HasText(app.t("history.all"))
			})
			tester.Advance(270 * time.Millisecond)
			if err := tester.Click(app.t("history.all")); err != nil {
				t.Fatalf("click import all: %v", err)
			}
			frameUntil(t, tester, "local session imported", func() bool {
				return len(app.threads()) == 1
			})
			th := app.threads()[0]
			if th.SessionID != "mock-ui" || th.Title != "Sample UI" || len(th.Messages) != 2 ||
				th.Messages[1].Text != "Imported answer" {
				t.Fatalf("imported session view = %+v", th)
			}
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || canonical.SessionID != "mock-ui" || len(canonical.Messages) != 2 ||
				canonical.Messages[0].Text != "Sample UI" {
				t.Fatalf("canonical imported session = %+v, %v", canonical, err)
			}
			app.closeSettings()
			app.selectThread(th.ID)
			frameUntil(t, tester, "imported session rendered", func() bool {
				return tester.HasText("Sample UI") && tester.HasText("Imported answer")
			})
			saved, err := config.LoadThreadMessages(app.PrefsPath, th.ID)
			if err != nil || len(saved) != 2 || saved[1].Text != "Imported answer" {
				t.Fatalf("persisted imported session = %+v, %v", saved, err)
			}
		})
	}
}

func TestFailedTUICaptureKeepsCommittedTranscriptAndShowsFeedback(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()
			runner := newDesktopEngineRunner()
			app.Runner = runner
			th := seedTUIThread(t, app, core.Thread{
				ID: "th-tui-fail", Title: "TUI failure", Branch: "feat/tui-fail",
				Workspace: "quick", Provider: "claude", SessionID: "mock-session-fail", Status: "ready",
				Messages: []core.Message{
					{ID: "fail-u1", Role: "user", Text: "Committed prompt"},
					{ID: "fail-a1", Role: "assistant", Text: "Committed reply"},
				},
			})
			frameUntil(t, tester, "committed transcript rendered", func() bool {
				return tester.HasText("Committed prompt") && tester.HasText("Committed reply")
			})
			tab := app.activeTab()
			tab.ComposerInput = "Active prompt"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			turn := nextDesktopEngineTurn(t, tester, runner)
			frameUntil(t, tester, "active turn started", func() bool {
				return th.Status == StatusRunning && len(th.Messages) == 4
			})
			app.pendingToast = ""
			changed, sessionBound, titleChanged := app.applySyncedTranscript(th, harness.SessionTranscript{
				Ref: harness.SessionRef{ID: "mock-session-fail"},
				Turns: []agent.SessionTurn{
					{IsUser: true, Text: "Stale TUI turn"},
					{IsUser: false, Text: "Stale TUI reply"},
				},
			}, false)
			tester.Frame()
			if changed || sessionBound || titleChanged {
				t.Fatalf("failed TUI capture reported changes: %v %v %v", changed, sessionBound, titleChanged)
			}
			if app.pendingToast == "" && !tester.HasText("thread is busy") {
				t.Fatal("failed TUI capture did not show feedback")
			}
			if len(th.Messages) != 4 || th.Messages[0].Text != "Committed prompt" || th.Messages[1].Text != "Committed reply" {
				t.Fatalf("failed TUI capture altered visible transcript: %+v", th.Messages)
			}
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) != 4 || canonical.Messages[0].Text != "Committed prompt" ||
				canonical.Messages[1].Text != "Committed reply" {
				t.Fatalf("failed TUI capture altered canonical transcript: %+v, %v", canonical.Messages, err)
			}
			for _, m := range canonical.Messages {
				if m.Text == "Stale TUI turn" || m.Text == "Stale TUI reply" {
					t.Fatalf("stale TUI turn entered canonical transcript: %+v", canonical.Messages)
				}
			}
			turn.finish()
			frameUntil(t, tester, "active turn finished", func() bool { return th.Status == StatusReady })
		})
	}
}

func TestFailedExternalSyncKeepsCommittedTranscriptAndShowsFeedback(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			repoDir := filepath.Join(dir, "repo")
			if err := os.MkdirAll(repoDir, 0o755); err != nil {
				t.Fatal(err)
			}
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(dir, "preferences.json")
			app.clearDemoData()
			repo := seedThreadWorkspaceRepo(t, app, "repo-ext-fail", "External Fail")
			th := seedTUIThread(t, app, core.Thread{
				ID: "th-ext-fail", RepoID: repo.ID, RepoName: repo.Name,
				Title: "External thread", Branch: "feat/ext-fail",
				WorktreePath: repoDir, Workspace: "main", Provider: "claude", Status: "ready",
				ExternalSource: "t3code", ExternalID: "ext-fail", ExternalMsgCount: 1,
				Messages: []core.Message{{ID: "ext-fail-u1", Role: "user", Text: "Committed external prompt"}},
			})
			frameUntil(t, tester, "committed external transcript rendered", func() bool {
				return tester.HasText("Committed external prompt")
			})
			eng := app.ensureEngine()
			if err := eng.Close(); err != nil {
				t.Fatalf("close engine: %v", err)
			}
			app.pendingToast = ""
			summary := app.applyExternalSnapshot(extsync.Snapshot{
				Threads: []extsync.ThreadSnapshot{{
					Source: "t3code", ExternalID: "ext-fail", RepoPath: repoDir, WorktreePath: repoDir,
					Title: "External thread", Provider: agent.ProviderClaude,
					Messages: []extsync.MessageSnapshot{
						{ID: "ext-fail-u1", IsUser: true, Text: "Committed external prompt"},
						{ID: "ext-fail-m2", IsUser: true, Text: "Speculative external turn"},
					},
				}},
			})
			tester.Frame()
			if summary.ThreadsUpdated != 0 || summary.ThreadsAdded != 0 {
				t.Fatalf("failed external sync reported changes: %+v", summary)
			}
			if app.pendingToast == "" && !tester.HasText("engine is closed") {
				t.Fatal("failed external sync did not show feedback")
			}
			view := app.threadByID(th.ID)
			if view == nil || len(view.Messages) != 1 || view.Messages[0].Text != "Committed external prompt" {
				t.Fatalf("failed external sync altered visible transcript: %+v", view)
			}
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) != 1 || canonical.Messages[0].Text != "Committed external prompt" {
				t.Fatalf("failed external sync altered canonical transcript: %+v, %v", canonical.Messages, err)
			}
			// A failed new-thread import also leaves committed state intact and
			// surfaces feedback.
			app.pendingToast = ""
			newSummary := app.applyExternalSnapshot(extsync.Snapshot{
				Threads: []extsync.ThreadSnapshot{{
					Source: "t3code", ExternalID: "ext-new-fail", WorktreePath: repoDir,
					Title: "New external thread", Provider: agent.ProviderClaude,
					Messages: []extsync.MessageSnapshot{{ID: "ext-new-m1", IsUser: true, Text: "Should not import"}},
				}},
			})
			tester.Frame()
			if newSummary.ThreadsAdded != 0 {
				t.Fatalf("failed external import reported added threads: %+v", newSummary)
			}
			if app.pendingToast == "" && !tester.HasText("engine is closed") {
				t.Fatal("failed external import did not show feedback")
			}
			if ids := app.workspaceReader().ThreadIDs(); len(ids) != 1 || ids[0] != th.ID {
				t.Fatalf("failed external import changed canonical thread index: %v", ids)
			}
		})
	}
}

func TestFailedSessionImportShowsFeedbackAndAddsNoThread(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("CODEX_HOME", root)
			writeSyntheticCodexSession(t, root, "mock-fail", "Failed import")
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(root, "preferences.json")
			app.clearDemoData()
			eng := app.ensureEngine()
			if err := eng.Close(); err != nil {
				t.Fatalf("close engine: %v", err)
			}
			app.pendingToast = ""
			useProductionSessionRegistry(t, app)
			adapter, resolveErr := app.resolveNativeSessionAdapter(harness.ID(agent.ProviderCodex))
			if resolveErr != nil {
				t.Fatalf("resolve codex adapter: %v", resolveErr)
			}
			sessions, err := adapter.ListNativeSessions(context.Background(), harness.NativeSessionQuery{})
			if err != nil || len(sessions) != 1 {
				t.Fatalf("ListNativeSessions = %+v, %v", sessions, err)
			}
			app.history = historyImport{
				provider: ProviderCodex,
				sessions: sessions,
			}
			app.importSessions()
			frameUntil(t, tester, "failed session import feedback", func() bool {
				return app.pendingToast != "" || tester.HasText("engine is closed")
			})
			if len(app.threads()) != 0 {
				t.Fatalf("failed session import added threads: %+v", app.threads())
			}
			if ids := app.workspaceReader().ThreadIDs(); len(ids) != 0 {
				t.Fatalf("failed session import entered canonical state: %v", ids)
			}
		})
	}
}
