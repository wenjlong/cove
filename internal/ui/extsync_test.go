package coveui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/extsync"
)

type immediateSyncRunner struct{}

func (immediateSyncRunner) Start(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	emit(agent.Event{Kind: agent.EventText, Text: "Local Cove reply"})
	emit(agent.Event{Kind: agent.EventDone})
	done := make(chan struct{})
	close(done)
	return agent.NewRunHandle(func() {}, done), nil
}

func TestExternalSyncMergeIdempotencyAndLocalProtection(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo-alpha")
	wtDir := filepath.Join(dir, "repo-alpha-wt")
	missingDir := filepath.Join(dir, "does-not-exist")
	for _, d := range []string{repoDir, wtDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	prefsPath := filepath.Join(dir, "cove", "preferences.json")
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = prefsPath
	app.Runner = immediateSyncRunner{}

	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	exitZero := 0
	snap1 := extsync.Snapshot{
		Repos: []extsync.RepoSnapshot{
			{Source: extsync.SourceT3Code, ExternalID: "p-1", Name: "Alpha", Path: repoDir, UpdatedAt: t1},
			{Source: extsync.SourceT3Code, ExternalID: "p-missing", Name: "Gone", Path: missingDir, UpdatedAt: t1},
		},
		Threads: []extsync.ThreadSnapshot{
			{
				Source:          extsync.SourceT3Code,
				ExternalID:      "th-1",
				RepoExternalID:  "p-1",
				RepoPath:        repoDir,
				Title:           "Implement sync",
				Branch:          "feat/sync",
				WorktreePath:    wtDir,
				Provider:        agent.ProviderCodex,
				ModelID:         "gpt-5.4",
				Effort:          "high",
				NativeSessionID: "codex-native-1",
				Pinned:          true,
				UpdatedAt:       t1,
				Messages: []extsync.MessageSnapshot{
					{ID: "m1", IsUser: true, Text: "Add one-way pull"},
					{
						ID:             "m2",
						IsUser:         false,
						Text:           "Implemented read-only SQLite sync.",
						ReasoningSteps: []string{"Checking schema"},
						Tools: []extsync.ToolSnapshot{
							{ID: "tc1", Kind: "command", Label: "go test ./...", Command: "go test ./...", ExitCode: &exitZero},
						},
					},
				},
			},
			{
				Source:         extsync.SourceOrca,
				ExternalID:     "orca-missing-wt",
				RepoExternalID: "p-1",
				RepoPath:       repoDir,
				Title:          "Deleted worktree",
				WorktreePath:   missingDir,
				Provider:       agent.ProviderClaude,
			},
		},
	}

	sum1 := app.applyExternalSnapshot(snap1)
	if sum1.ReposAdded != 1 || sum1.ThreadsAdded != 1 || sum1.ThreadsUpdated != 0 {
		t.Fatalf("first sync summary = %+v, want repos=1 added=1 updated=0", sum1)
	}
	if len(app.repos()) != 1 || app.repos()[0].Path != repoDir || app.repos()[0].ExternalSource != "t3code" {
		t.Fatalf("unexpected repos after first sync: %+v", app.repos())
	}
	if len(app.threads()) != 1 {
		t.Fatalf("expected 1 thread, got %d", len(app.threads()))
	}
	th := app.threads()[0]
	if th.SessionID != "codex-native-1" || th.Provider != ProviderCodex || th.ModelID != "gpt-5.4" || !th.Pinned {
		t.Fatalf("unexpected imported thread metadata: %+v", th)
	}
	if len(th.Messages) != 2 || th.Messages[1].Reasoning == nil || th.Messages[1].Tools == nil {
		t.Fatalf("expected 2 messages with reasoning and tools, got %+v", th.Messages)
	}

	// Repeating the identical pull must be a complete no-op.
	sum2 := app.applyExternalSnapshot(snap1)
	if sum2.ReposAdded != 0 || sum2.ThreadsAdded != 0 || sum2.ThreadsUpdated != 0 {
		t.Fatalf("duplicate sync should be no-op, got %+v", sum2)
	}

	// Incremental external update: new external messages update an untouched imported thread.
	snap2 := snap1
	snap2.Threads = append([]extsync.ThreadSnapshot(nil), snap1.Threads...)
	snap2.Threads[0].UpdatedAt = t1.Add(5 * time.Minute)
	snap2.Threads[0].Messages = append(append([]extsync.MessageSnapshot(nil), snap1.Threads[0].Messages...),
		extsync.MessageSnapshot{ID: "m3", IsUser: true, Text: "Add UI"},
		extsync.MessageSnapshot{ID: "m4", IsUser: false, Text: "Added Settings card."},
	)
	sum3 := app.applyExternalSnapshot(snap2)
	if sum3.ThreadsUpdated != 1 || len(app.threads()[0].Messages) != 4 {
		t.Fatalf("expected incremental update to 4 messages, summary=%+v len=%d", sum3, len(app.threads()[0].Messages))
	}

	// Local Cove edits (custom title + new local message) must never be clobbered by future pulls.
	threadID := app.threads()[0].ID
	if _, err := app.workspaceMutator().RenameThread(context.Background(), threadID, "My Custom Title"); err != nil {
		t.Fatalf("RenameThread: %v", err)
	}
	if cur, err := app.workspaceReader().ThreadByID(threadID); err != nil || cur.CustomTitle != "My Custom Title" {
		t.Fatalf("after rename canonical = %+v, %v", cur, err)
	}
	if _, err := app.workspaceMutator().SendMessage(context.Background(), threadID, core.SendMessageInput{Text: "Local Cove reply"}); err != nil {
		t.Fatalf("SendMessage local reply: %v", err)
	}
	waitUntil(t, "local Cove turn finished", func() bool {
		cur, err := app.workspaceReader().ThreadByID(threadID)
		return err == nil && cur.Status == "ready" && len(cur.Messages) == 6
	})
	snap3 := snap2
	snap3.Threads = append([]extsync.ThreadSnapshot(nil), snap2.Threads...)
	snap3.Threads[0].Title = "External Renamed Title"
	snap3.Threads[0].UpdatedAt = t1.Add(10 * time.Minute)
	snap3.Threads[0].Messages = append(append([]extsync.MessageSnapshot(nil), snap2.Threads[0].Messages...),
		extsync.MessageSnapshot{ID: "m5", IsUser: true, Text: "External turn"},
		extsync.MessageSnapshot{ID: "m6", IsUser: false, Text: "External reply"},
	)
	sum4 := app.applyExternalSnapshot(snap3)
	if sum4.ThreadsUpdated != 0 {
		t.Fatalf("local edits should block external update, got %+v", sum4)
	}
	if cur, err := app.workspaceReader().ThreadByID(threadID); err != nil || cur.CustomTitle != "My Custom Title" {
		t.Fatalf("after snap3 canonical = %+v, %v", cur, err)
	}
	app.renderThreadFromEngine(threadID)
	if app.threads()[0].CustomTitle != "My Custom Title" || app.threads()[0].Title != "Implement sync" {
		t.Fatalf("expected custom title preserved, got title=%q custom=%q", app.threads()[0].Title, app.threads()[0].CustomTitle)
	}
	if len(app.threads()[0].Messages) != 6 || app.threads()[0].Messages[4].Text != "Local Cove reply" {
		t.Fatalf("expected local Cove message preserved, got len=%d", len(app.threads()[0].Messages))
	}

	// Verify preferences persistence round-trip preserves external sync fields.
	app.ExternalSyncOnStartup = true
	app.ExternalSyncSkipOrcaFolders = true
	app.ExternalSyncIncludeArchived = true
	done := make(chan error, 1)
	app.savePreferencesAfter(func(err error) { done <- err })
	if err := <-done; err != nil {
		t.Fatalf("savePreferencesAfter: %v", err)
	}
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if !loaded.ExternalSyncOnStartup || !loaded.ExternalSyncIncludeArchived {
		t.Fatalf("expected external sync preferences persisted, got %+v", loaded)
	}
	reloaded, _ := newHeadlessApp(false, "en")
	reloaded.ApplyPreferences(prefsPath, loaded)
	if !reloaded.externalSyncOptions().SkipOrcaFolders {
		t.Fatal("lost Orca folder filter")
	}
	if len(reloaded.repos()) != 1 || reloaded.repos()[0].ExternalSource != "t3code" || reloaded.repos()[0].ExternalID != "p-1" {
		t.Fatalf("reloaded repo missing external metadata: %+v", reloaded.repos())
	}
	if len(reloaded.threads()) != 1 || reloaded.threads()[0].ExternalID != "th-1" || reloaded.threads()[0].SessionID != "codex-native-1" {
		t.Fatalf("reloaded thread missing external metadata: %+v", reloaded.threads())
	}
}

func TestExternalSyncSettingsAndCommandPaletteFlow(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "orca-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	prefsPath := filepath.Join(dir, "cove", "preferences.json")

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.PrefsPath = prefsPath
	app.ThemeMode = 1 // Light

	app.externalSyncDetectFunc = func(extsync.Options) []extsync.SourceStatus {
		return []extsync.SourceStatus{
			{Source: extsync.SourceOrca, Detected: true, Path: "/synthetic/Orca"},
			{Source: extsync.SourceT3Code, Detected: false},
		}
	}
	var pulledSources []extsync.Source
	app.externalSyncPullFunc = func(_ context.Context, src extsync.Source, _ extsync.Options) extsync.Snapshot {
		pulledSources = append(pulledSources, src)
		return extsync.Snapshot{
			Sources: []extsync.SourceStatus{
				{Source: extsync.SourceOrca, Detected: true, Path: "/synthetic/Orca"},
				{Source: extsync.SourceT3Code, Detected: false},
			},
			Repos: []extsync.RepoSnapshot{
				{Source: extsync.SourceOrca, ExternalID: "repo-o1", Name: "OrcaApp", Path: repoDir},
			},
			Threads: []extsync.ThreadSnapshot{
				{
					Source:          extsync.SourceOrca,
					ExternalID:      "sess-o1",
					RepoExternalID:  "repo-o1",
					RepoPath:        repoDir,
					Title:           "Orca Session",
					WorktreePath:    repoDir,
					IsMainRepo:      true,
					Provider:        agent.ProviderClaude,
					NativeSessionID: "claude-native-55",
					Messages: []extsync.MessageSnapshot{
						{ID: "om1", IsUser: true, Text: "Hello from Orca"},
					},
				},
			},
		}
	}

	app.OpenSettings()
	frameUntil(t, tester, "external sync sources detected", func() bool {
		return len(app.ExternalSync.Sources) == 2
	})
	if err := tester.Click("外部同步"); err != nil {
		t.Fatalf("click 外部同步 nav: %v", err)
	}
	if !tester.HasText("Orca") || !tester.HasText("T3 Code") || !tester.HasText("已检测到") || !tester.HasText("Orca 数据目录") || !tester.HasText("T3 Code 数据目录") {
		t.Fatalf("expected Orca/T3 Code status rows and custom path fields in Settings")
	}

	// Click "全部同步" in Settings -> External Sync.
	if err := tester.Click("全部同步"); err != nil {
		t.Fatalf("click 全部同步: %v", err)
	}
	frameUntil(t, tester, "external sync finished", func() bool {
		return !app.ExternalSync.Syncing && app.ExternalSync.LastSummary != nil
	})
	if len(app.repos()) != 1 || len(app.threads()) != 1 || app.threads()[0].SessionID != "claude-native-55" {
		t.Fatalf("expected Orca repo & thread imported, repos=%d threads=%d", len(app.repos()), len(app.threads()))
	}
	if !tester.HasText("已同步 1 个新项目、1 个新会话、更新 0 个会话。") {
		t.Fatalf("expected sync summary rendered in Settings")
	}

	// Render Light & Dark screenshots of Settings -> External Sync when COVE_SCREENSHOT_DIR is set.
	if shotDir := os.Getenv("COVE_SCREENSHOT_DIR"); shotDir != "" {
		savePNG(t, filepath.Join(shotDir, "extsync-settings-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(shotDir, "extsync-settings-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	// Verify startup toggle persists.
	if err := tester.Click("启动时自动同步"); err != nil {
		t.Fatalf("toggle startup sync: %v", err)
	}
	if !app.ExternalSyncOnStartup {
		t.Fatalf("expected ExternalSyncOnStartup=true after toggle")
	}

	// Verify Command Palette exposes one-way sync action.
	app.closeSettings()
	app.OpenCommandPalette()
	app.CommandPalette.Query = "Orca"
	app.markOverlays()
	tester.Frame()
	if !tester.HasText("从 Orca 同步") {
		t.Fatalf("expected '从 Orca 同步' in command palette")
	}
}
