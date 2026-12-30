package coveui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

func TestWorkspaceAdapterContractTUISessionSync(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()

		seedContractThread(t, ws, core.Thread{
			ID: "th-tui", RepoID: "repo-tui", RepoName: "TUI", Title: "feat/tui-sync",
			Branch: "feat/tui-sync", Status: "ready", Provider: "claude",
			Messages: []core.Message{
				{ID: "tui-u1", Role: "user", Text: "Initial prompt from Chat"},
				{ID: "tui-a1", Role: "assistant", Text: "Initial reply from Chat.", WorkDuration: "3s"},
			},
		})
		seedContractThread(t, ws, core.Thread{
			ID: "th-tui-busy", RepoID: "repo-tui", RepoName: "TUI", Title: "Busy",
			Branch: "feat/busy", Status: "ready", Provider: "claude",
			Messages: []core.Message{{ID: "busy-u1", Role: "user", Text: "busy prompt"}},
		})
		seedContractThread(t, ws, core.Thread{
			ID: "th-tui-fresh", RepoID: "repo-tui", RepoName: "TUI", Title: "feat/fresh",
			Branch: "feat/fresh", Status: "ready", Provider: "codex",
		})
		indexRev := ws.IndexRevision()
		revBefore := ws.ThreadRevision("th-tui")

		// Validation failures leave committed state and revisions untouched.
		if _, err := ws.SyncTUISession(ctx, "missing", core.TUISyncInput{}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("missing thread error = %v", err)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := ws.SyncTUISession(canceled, "th-tui", core.TUISyncInput{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled context error = %v", err)
		}
		if _, err := ws.SendMessage(ctx, "th-tui-busy", core.SendMessageInput{Text: "start busy run"}); err != nil {
			t.Fatalf("start busy run: %v", err)
		}
		busyBefore, err := ws.ThreadByID("th-tui-busy")
		if err != nil {
			t.Fatalf("ThreadByID busy: %v", err)
		}
		busyRev := ws.ThreadRevision("th-tui-busy")
		if _, err := ws.SyncTUISession(ctx, "th-tui-busy", core.TUISyncInput{
			Turns: []agent.SessionTurn{{IsUser: true, Text: "stale"}},
		}); !errors.Is(err, core.ErrThreadBusy) {
			t.Fatalf("busy thread error = %v", err)
		}
		busyAfter, err := ws.ThreadByID("th-tui-busy")
		if err != nil {
			t.Fatalf("ThreadByID busy after: %v", err)
		}
		if ws.ThreadRevision("th-tui-busy") != busyRev {
			t.Fatal("failed TUI sync changed busy thread revision")
		}
		requireThreadCanonicalUnchanged(t, "busy thread after failed TUI sync", busyBefore, busyAfter)
		if err := ws.CancelThread("th-tui-busy"); err != nil {
			t.Fatalf("cancel busy TUI thread: %v", err)
		}

		// Commit-then-publish: observers see the committed session binding,
		// merged transcript, title upgrade, and recovery metadata.
		var eventSeen bool
		var observationErr error
		eventsSupported := f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || eventSeen || engineEventThreadID(ev.Payload) != "th-tui" {
				return
			}
			eventSeen = true
			committed, readErr := ws.ThreadByID("th-tui")
			if readErr != nil {
				observationErr = readErr
				return
			}
			if committed.SessionID != "session-tui-1" || committed.Title != "feat/tui-sync" ||
				len(committed.Messages) != 4 || committed.Messages[2].Text != "Follow-up sent inside TUI" ||
				committed.Messages[3].Text != "Completed inside TUI." || committed.TUIStartedAt != "" {
				observationErr = errors.New("observer saw uncommitted TUI sync state")
			}
		})
		result, err := ws.SyncTUISession(ctx, "th-tui", core.TUISyncInput{
			SessionID: "session-tui-1",
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Initial prompt from Chat"},
				{IsUser: false, Text: "Initial reply from Chat."},
				{IsUser: true, Text: "Follow-up sent inside TUI"},
				{
					IsUser:    false,
					Text:      "Completed inside TUI.",
					Reasoning: []string{"Checking project tests."},
					Tools: []agent.SessionToolCall{{
						ID: "tool-tui-1", Kind: "command", Action: agent.ToolActionCommand,
						Target: "go test ./...", Label: "go test ./...", Detail: "PASS",
					}},
				},
			},
		})
		f.setObserver(nil)
		if err != nil {
			t.Fatalf("SyncTUISession: %v", err)
		}
		if observationErr != nil {
			t.Fatal(observationErr)
		}
		if eventsSupported && !eventSeen {
			t.Fatal("thread.updated was not observed for SyncTUISession")
		}
		if !result.SessionBound || !result.TranscriptChanged || result.TitleChanged {
			t.Fatalf("TUI sync result flags = %+v", result)
		}
		if result.Thread.ID != "th-tui" || result.Thread.SessionID != "session-tui-1" ||
			result.Thread.Title != "feat/tui-sync" || len(result.Thread.Messages) != 4 ||
			result.Thread.Messages[0].ID != "tui-u1" || result.Thread.Messages[1].ID != "tui-a1" ||
			result.Thread.Messages[1].WorkDuration != "3s" {
			t.Fatalf("canonical TUI sync result = %+v", result.Thread)
		}
		if len(result.Thread.Messages[3].ReasoningSteps) != 1 || len(result.Thread.Messages[3].Activities()) != 2 {
			t.Fatalf("synced assistant work = %+v", result.Thread.Messages[3])
		}
		pulled, err := ws.ThreadByID("th-tui")
		if err != nil || pulled.SessionID != "session-tui-1" || len(pulled.Messages) != 4 ||
			pulled.Messages[3].Text != "Completed inside TUI." {
			t.Fatalf("pull after TUI sync = %+v, %v", pulled, err)
		}
		if ws.ThreadRevision("th-tui") <= revBefore {
			t.Fatal("thread revision did not change after TUI sync")
		}
		if ws.IndexRevision() != indexRev {
			t.Fatal("TUI sync changed index revision")
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-tui")
			if err != nil || len(saved) != 4 || saved[3].Text != "Completed inside TUI." {
				t.Fatalf("persisted TUI transcript = %+v, %v", saved, err)
			}
			prefs, err := config.Load(f.prefsPath)
			if err != nil {
				t.Fatalf("load prefs: %v", err)
			}
			found := false
			for _, st := range prefs.Threads {
				if st.ID == "th-tui" {
					found = st.SessionID == "session-tui-1"
				}
			}
			if !found {
				t.Fatalf("persisted TUI thread metadata = %+v", prefs.Threads)
			}
		}

		// Repeating the same snapshot is idempotent and does not advance revisions.
		revAfter := ws.ThreadRevision("th-tui")
		again, err := ws.SyncTUISession(ctx, "th-tui", core.TUISyncInput{
			SessionID: "session-tui-1",
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Initial prompt from Chat"},
				{IsUser: false, Text: "Initial reply from Chat."},
				{IsUser: true, Text: "Follow-up sent inside TUI"},
				{IsUser: false, Text: "Completed inside TUI.", Reasoning: []string{"Checking project tests."}, Tools: []agent.SessionToolCall{{
					ID: "tool-tui-1", Kind: "command", Action: agent.ToolActionCommand,
					Target: "go test ./...", Label: "go test ./...", Detail: "PASS",
				}}},
			},
		})
		if err != nil || again.TranscriptChanged || again.SessionBound || again.TitleChanged {
			t.Fatalf("idempotent TUI sync = %+v, %v", again, err)
		}
		if ws.ThreadRevision("th-tui") != revAfter {
			t.Fatal("idempotent TUI sync advanced revision")
		}

		// A growing trailing TUI-synced assistant turn updates in place.
		grown, err := ws.SyncTUISession(ctx, "th-tui", core.TUISyncInput{
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Initial prompt from Chat"},
				{IsUser: false, Text: "Initial reply from Chat."},
				{IsUser: true, Text: "Follow-up sent inside TUI"},
				{IsUser: false, Text: "Completed inside TUI.\n\nAll checks passed.", Reasoning: []string{"Checking project tests."}, Tools: []agent.SessionToolCall{{
					ID: "tool-tui-1", Kind: "command", Action: agent.ToolActionCommand,
					Target: "go test ./...", Label: "go test ./...", Detail: "PASS",
				}}},
			},
		})
		if err != nil || !grown.TranscriptChanged || len(grown.Thread.Messages) != 4 ||
			grown.Thread.Messages[3].Text != "Completed inside TUI.\n\nAll checks passed." {
			t.Fatalf("growing tail TUI sync = %+v, %v", grown, err)
		}

		// Clearing recovery metadata commits without changing the transcript.
		cleared, err := ws.SyncTUISession(ctx, "th-tui", core.TUISyncInput{TUIStartedAt: ""})
		if err != nil || cleared.Thread.TUIStartedAt != "" {
			t.Fatalf("clear TUI recovery = %+v, %v", cleared, err)
		}

		// A fresh thread upgrades its placeholder branch title from the first
		// user turn while binding the discovered session.
		fresh, err := ws.SyncTUISession(ctx, "th-tui-fresh", core.TUISyncInput{
			SessionID: "session-fresh-1",
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Implement health endpoint"},
				{IsUser: false, Text: "Added /healthz handler."},
			},
		})
		if err != nil || !fresh.SessionBound || !fresh.TranscriptChanged || !fresh.TitleChanged ||
			fresh.Thread.Title != "Implement health endpoint" || fresh.Thread.SessionID != "session-fresh-1" ||
			len(fresh.Thread.Messages) != 2 {
			t.Fatalf("fresh TUI sync = %+v, %v", fresh, err)
		}
	})
}

func TestWorkspaceAdapterContractExternalImportAndSync(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()
		exitZero := 0
		updatedAt := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

		// Validation failures publish nothing and change no revisions.
		indexRev := ws.IndexRevision()
		for _, tc := range []struct {
			name string
			in   core.ExternalThreadInput
		}{
			{"missing identity", core.ExternalThreadInput{WorktreePath: t.TempDir(), Provider: "codex"}},
			{"missing worktree", core.ExternalThreadInput{ExternalSource: "t3code", ExternalID: "x", Provider: "codex"}},
			{"missing provider", core.ExternalThreadInput{ExternalSource: "t3code", ExternalID: "x", WorktreePath: t.TempDir()}},
		} {
			if _, err := ws.ImportExternalThread(ctx, tc.in); err == nil {
				t.Fatalf("ImportExternalThread %s unexpectedly succeeded", tc.name)
			}
		}
		if ws.IndexRevision() != indexRev {
			t.Fatal("failed external imports changed index revision")
		}

		// ImportExternalThread creates a canonical thread with typed messages,
		// persists it, and publishes thread.created after commit.
		var createdObserved bool
		var createdErr error
		f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.created" || createdObserved {
				return
			}
			createdObserved = true
			committed, readErr := ws.ThreadByID("th-ext-1")
			if readErr != nil {
				createdErr = readErr
				return
			}
			if committed.ExternalSource != "t3code" || committed.ExternalID != "ext-1" ||
				committed.SessionID != "native-1" || len(committed.Messages) != 2 ||
				committed.Messages[1].Text != "Implemented sync." || committed.ExternalMsgCount != 2 {
				createdErr = errors.New("observer saw uncommitted external import")
			}
		})
		imported, err := ws.ImportExternalThread(ctx, core.ExternalThreadInput{
			ID: "th-ext-1", RepoID: "repo-ext", RepoName: "External",
			Title: "Implement sync", Branch: "feat/sync", BaseBranch: "main",
			WorktreePath: t.TempDir(), Workspace: "worktree", Provider: "codex",
			ModelID: "gpt-5.4", ModelLabel: "GPT 5.4", Effort: "high",
			SessionID: "native-1", Pinned: true,
			ExternalSource: "t3code", ExternalID: "ext-1",
			ExternalUpdatedAt: updatedAt.Format(time.RFC3339Nano), UpdatedAt: updatedAt,
			Messages: []core.ExternalMessageInput{
				{ID: "ext-m1", IsUser: true, Text: "Add one-way pull"},
				{
					ID: "ext-m2", Text: "Implemented sync.", ReasoningSteps: []string{"Checking schema"},
					Tools: []core.ExternalToolInput{{ID: "ext-tc1", Kind: "command", Label: "go test ./...", Command: "go test ./...", ExitCode: &exitZero}},
				},
			},
		})
		f.setObserver(nil)
		if err != nil {
			t.Fatalf("ImportExternalThread: %v", err)
		}
		if createdErr != nil {
			t.Fatal(createdErr)
		}
		if f.engine != nil && !createdObserved {
			t.Fatal("thread.created was not observed for ImportExternalThread")
		}
		if imported.ID != "th-ext-1" || imported.Title != "Implement sync" || imported.Provider != "codex" ||
			imported.ModelID != "gpt-5.4" || !imported.Pinned || imported.Status != "ready" ||
			!slices.Equal(workspaceMessageIDs(imported.Messages), []string{"ext-m1", "ext-m2"}) ||
			imported.Messages[1].ReasoningDuration != "1s" || len(imported.Messages[1].Tools) != 1 {
			t.Fatalf("imported external thread = %+v", imported)
		}
		if ws.IndexRevision() == indexRev {
			t.Fatal("index revision did not change after external import")
		}
		if _, err := ws.ImportExternalThread(ctx, core.ExternalThreadInput{
			ID: "th-ext-1", WorktreePath: t.TempDir(), Provider: "codex",
			ExternalSource: "t3code", ExternalID: "ext-1",
		}); err == nil {
			t.Fatal("ImportExternalThread accepted a duplicate thread ID")
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-ext-1")
			if err != nil || len(saved) != 2 || saved[1].Text != "Implemented sync." {
				t.Fatalf("persisted external transcript = %+v, %v", saved, err)
			}
		}

		// SyncExternalThread backfills metadata and refreshes an untouched
		// imported transcript, committing before publishing.
		seedContractThread(t, ws, core.Thread{
			ID: "th-ext-existing", RepoID: "repo-ext", RepoName: "External",
			Title: "Old title", Branch: "", Status: "ready", Provider: "codex",
			ExternalMsgCount: 1,
			Messages:         []core.Message{{ID: "old-m1", Role: "user", Text: "old prompt"}},
		})
		seedContractThread(t, ws, core.Thread{
			ID: "th-ext-local", RepoID: "repo-ext", RepoName: "External",
			Title: "Local title", CustomTitle: "My Custom Title", Branch: "feat/local",
			Status: "ready", Provider: "codex", ExternalSource: "t3code", ExternalID: "ext-local",
			ExternalMsgCount: 1,
			Messages: []core.Message{
				{ID: "local-m1", Role: "user", Text: "imported prompt"},
				{ID: "local-m2", Role: "user", Text: "Local Cove reply"},
			},
		})
		seedContractThread(t, ws, core.Thread{
			ID: "th-ext-busy", RepoID: "repo-ext", RepoName: "External",
			Title: "Busy", Status: "ready", Provider: "codex",
			Messages: []core.Message{{ID: "ext-busy-u1", Role: "user", Text: "busy"}},
		})
		if _, err := ws.SendMessage(ctx, "th-ext-busy", core.SendMessageInput{Text: "start busy"}); err != nil {
			t.Fatalf("start busy external thread: %v", err)
		}
		existingRev := ws.ThreadRevision("th-ext-existing")
		var syncObserved bool
		var syncErr error
		f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || syncObserved || engineEventThreadID(ev.Payload) != "th-ext-existing" {
				return
			}
			syncObserved = true
			committed, readErr := ws.ThreadByID("th-ext-existing")
			if readErr != nil {
				syncErr = readErr
				return
			}
			if committed.ExternalSource != "t3code" || committed.ExternalID != "ext-existing" ||
				committed.SessionID != "native-existing" || committed.Branch != "feat/existing" ||
				committed.ModelID != "gpt-5.4" || committed.Effort != "high" ||
				committed.Title != "External Renamed" || len(committed.Messages) != 2 ||
				committed.Messages[1].Text != "External reply" || committed.ExternalMsgCount != 2 {
				syncErr = errors.New("observer saw uncommitted external sync")
			}
		})
		synced, err := ws.SyncExternalThread(ctx, "th-ext-existing", core.ExternalThreadSyncInput{
			Title: "External Renamed", Branch: "feat/existing", ModelID: "gpt-5.4",
			ModelLabel: "GPT 5.4", Effort: "high", NativeSessionID: "native-existing",
			ExternalSource: "t3code", ExternalID: "ext-existing",
			ExternalUpdatedAt: updatedAt.Add(5 * time.Minute).Format(time.RFC3339Nano),
			Messages: []core.ExternalMessageInput{
				{ID: "ext-m1", IsUser: true, Text: "old prompt"},
				{ID: "ext-m2", Text: "External reply"},
			},
		})
		f.setObserver(nil)
		if err != nil {
			t.Fatalf("SyncExternalThread: %v", err)
		}
		if syncErr != nil {
			t.Fatal(syncErr)
		}
		if f.engine != nil && !syncObserved {
			t.Fatal("thread.updated was not observed for SyncExternalThread")
		}
		if !synced.Updated || synced.Thread.ID != "th-ext-existing" ||
			synced.Thread.ExternalSource != "t3code" || synced.Thread.ExternalID != "ext-existing" ||
			synced.Thread.SessionID != "native-existing" || synced.Thread.Branch != "feat/existing" ||
			synced.Thread.ModelID != "gpt-5.4" || synced.Thread.Effort != "high" ||
			synced.Thread.Title != "External Renamed" ||
			!slices.Equal(workspaceMessageIDs(synced.Thread.Messages), []string{"ext-m1", "ext-m2"}) ||
			synced.Thread.ExternalMsgCount != 2 {
			t.Fatalf("synced external thread = %+v", synced)
		}
		if ws.ThreadRevision("th-ext-existing") <= existingRev {
			t.Fatal("external sync did not advance thread revision")
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-ext-existing")
			if err != nil || len(saved) != 2 || saved[1].Text != "External reply" {
				t.Fatalf("persisted synced transcript = %+v, %v", saved, err)
			}
		}

		// Repeating the same snapshot is a no-op.
		revAfterSync := ws.ThreadRevision("th-ext-existing")
		again, err := ws.SyncExternalThread(ctx, "th-ext-existing", core.ExternalThreadSyncInput{
			Title: "External Renamed", Branch: "feat/existing", ModelID: "gpt-5.4",
			ModelLabel: "GPT 5.4", Effort: "high", NativeSessionID: "native-existing",
			ExternalSource: "t3code", ExternalID: "ext-existing",
			ExternalUpdatedAt: updatedAt.Add(5 * time.Minute).Format(time.RFC3339Nano),
			Messages: []core.ExternalMessageInput{
				{ID: "ext-m1", IsUser: true, Text: "old prompt"},
				{ID: "ext-m2", Text: "External reply"},
			},
		})
		if err != nil || again.Updated || ws.ThreadRevision("th-ext-existing") != revAfterSync {
			t.Fatalf("idempotent external sync = %+v, %v", again, err)
		}

		// Local Cove edits (custom title + local messages beyond ExternalMsgCount)
		// are never overwritten by future pulls.
		localBefore, err := ws.ThreadByID("th-ext-local")
		if err != nil {
			t.Fatalf("ThreadByID local: %v", err)
		}
		localRev := ws.ThreadRevision("th-ext-local")
		localSync, err := ws.SyncExternalThread(ctx, "th-ext-local", core.ExternalThreadSyncInput{
			Title: "External Renamed Title", Branch: "feat/external",
			ExternalSource: "t3code", ExternalID: "ext-local",
			ExternalUpdatedAt: updatedAt.Add(10 * time.Minute).Format(time.RFC3339Nano),
			Messages: []core.ExternalMessageInput{
				{ID: "local-m1", IsUser: true, Text: "imported prompt"},
				{ID: "local-m2", IsUser: true, Text: "Local Cove reply"},
				{ID: "ext-m3", IsUser: true, Text: "External turn"},
				{ID: "ext-m4", Text: "External reply"},
			},
		})
		if err != nil {
			t.Fatalf("local protected sync: %v", err)
		}
		if localSync.Updated || ws.ThreadRevision("th-ext-local") != localRev {
			t.Fatalf("local protected sync unexpectedly updated: %+v", localSync)
		}
		localAfter, err := ws.ThreadByID("th-ext-local")
		if err != nil {
			t.Fatalf("ThreadByID local after: %v", err)
		}
		requireThreadCanonicalUnchanged(t, "local protected thread", localBefore, localAfter)
		if localAfter.CustomTitle != "My Custom Title" || localAfter.Title != "Local title" || len(localAfter.Messages) != 2 {
			t.Fatalf("local edits were overwritten: %+v", localAfter)
		}

		// A running thread is skipped without error or mutation.
		busyBefore, err := ws.ThreadByID("th-ext-busy")
		if err != nil {
			t.Fatalf("ThreadByID busy: %v", err)
		}
		busyRev := ws.ThreadRevision("th-ext-busy")
		busySync, err := ws.SyncExternalThread(ctx, "th-ext-busy", core.ExternalThreadSyncInput{
			ExternalSource: "t3code", ExternalID: "ext-busy",
			Messages: []core.ExternalMessageInput{{ID: "ext-busy-m2", Text: "should skip"}},
		})
		if err != nil || busySync.Updated || ws.ThreadRevision("th-ext-busy") != busyRev {
			t.Fatalf("busy external sync = %+v, %v", busySync, err)
		}
		busyAfter, err := ws.ThreadByID("th-ext-busy")
		if err != nil {
			t.Fatalf("ThreadByID busy after: %v", err)
		}
		requireThreadCanonicalUnchanged(t, "busy external thread", busyBefore, busyAfter)
		if err := ws.CancelThread("th-ext-busy"); err != nil {
			t.Fatalf("cancel busy external thread: %v", err)
		}

		// Error cases return typed errors without changing state or revisions.
		if _, err := ws.SyncExternalThread(ctx, "missing", core.ExternalThreadSyncInput{
			ExternalSource: "t3code", ExternalID: "x",
		}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("sync missing thread error = %v", err)
		}
		if _, err := ws.SyncExternalThread(ctx, "th-ext-existing", core.ExternalThreadSyncInput{}); err == nil {
			t.Fatal("SyncExternalThread accepted missing external identity")
		}
	})
}

func TestWorkspaceAdapterContractLocalSessionImport(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()
		updatedAt := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)

		indexRev := ws.IndexRevision()
		for _, tc := range []struct {
			name string
			in   core.LocalSessionImportInput
		}{
			{"missing session", core.LocalSessionImportInput{Provider: "codex", Turns: []agent.SessionTurn{{IsUser: true, Text: "x"}}}},
			{"missing provider", core.LocalSessionImportInput{SessionID: "s", Turns: []agent.SessionTurn{{IsUser: true, Text: "x"}}}},
			{"empty transcript", core.LocalSessionImportInput{SessionID: "s", Provider: "codex"}},
		} {
			if _, err := ws.ImportLocalSession(ctx, tc.in); err == nil {
				t.Fatalf("ImportLocalSession %s unexpectedly succeeded", tc.name)
			}
		}
		if ws.IndexRevision() != indexRev {
			t.Fatal("failed local session imports changed index revision")
		}

		var observed bool
		var observationErr error
		f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.created" || observed {
				return
			}
			observed = true
			committed, readErr := ws.ThreadByID("th-import-1")
			if readErr != nil {
				observationErr = readErr
				return
			}
			if committed.SessionID != "mock-2" || committed.Title != "Sample 2" ||
				len(committed.Messages) != 2 || committed.Messages[1].Text != "Answer" ||
				committed.ImportedDir == nil || *committed.ImportedDir != "/synthetic/sessions" {
				observationErr = errors.New("observer saw uncommitted local session import")
			}
		})
		imported, err := ws.ImportLocalSession(ctx, core.LocalSessionImportInput{
			ID: "th-import-1", Title: "Sample 2", Provider: "claude", SessionID: "mock-2",
			ImportedDir: "/synthetic/sessions", ModelID: "claude-sonnet", ModelLabel: "Claude Sonnet",
			Effort: "high", PermissionMode: "plan_only", UpdatedAt: updatedAt,
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Sample 2"},
				{IsUser: false, Text: "Answer", Usage: &agent.UsageStats{InputTokens: 10, OutputTokens: 6, TotalTokens: 16, ContextUsed: 7, ContextWindow: 100}},
			},
		})
		f.setObserver(nil)
		if err != nil {
			t.Fatalf("ImportLocalSession: %v", err)
		}
		if observationErr != nil {
			t.Fatal(observationErr)
		}
		if f.engine != nil && !observed {
			t.Fatal("thread.created was not observed for ImportLocalSession")
		}
		if imported.ID != "th-import-1" || imported.Title != "Sample 2" || imported.Workspace != "quick" ||
			imported.Provider != "claude" || imported.SessionID != "mock-2" ||
			imported.ModelID != "claude-sonnet" || imported.Model != "Claude Sonnet" || imported.Effort != "high" ||
			imported.PermissionMode != agent.ModePlan || imported.ImportedDir == nil ||
			*imported.ImportedDir != "/synthetic/sessions" || imported.Status != "ready" ||
			!imported.UpdatedAt.Equal(updatedAt) || len(imported.Messages) != 2 ||
			imported.Messages[1].Usage == nil || imported.Messages[1].Usage.TotalTokens != 16 ||
			imported.Messages[1].Usage.ContextUsed != 7 || imported.Messages[1].Usage.ContextWindow != 100 {
			t.Fatalf("imported local session = %+v", imported)
		}
		if ws.IndexRevision() == indexRev {
			t.Fatal("index revision did not change after local session import")
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-import-1")
			if err != nil || len(saved) != 2 || saved[1].Text != "Answer" || saved[1].Usage == nil || saved[1].Usage.TotalTokens != 16 {
				t.Fatalf("persisted imported session = %+v, %v", saved, err)
			}
			prefs, err := config.Load(f.prefsPath)
			if err != nil || len(prefs.Threads) == 0 || prefs.Threads[0].SessionID != "mock-2" {
				t.Fatalf("persisted imported thread = %+v, %v", prefs.Threads, err)
			}
		}

		// Duplicate session IDs for the same provider are rejected.
		if _, err := ws.ImportLocalSession(ctx, core.LocalSessionImportInput{
			ID: "th-import-2", Provider: "claude", SessionID: "mock-2",
			Turns: []agent.SessionTurn{{IsUser: true, Text: "duplicate"}},
		}); !errors.Is(err, core.ErrSessionAlreadyImported) {
			t.Fatalf("duplicate session error = %v", err)
		}
		if _, err := ws.ImportLocalSession(ctx, core.LocalSessionImportInput{
			ID: "th-import-1", Provider: "codex", SessionID: "other",
			Turns: []agent.SessionTurn{{IsUser: true, Text: "duplicate id"}},
		}); err == nil {
			t.Fatal("ImportLocalSession accepted a duplicate thread ID")
		}
	})
}

func TestCompositeWorkspaceRoutesCaptureAndImportOpsToDemoAdapter(t *testing.T) {
	eng, _, _, _ := newWorkspaceContractEngine(t, func(core.Event) {})
	defer eng.Close()
	demo := newDemoWorkspaceAdapter()
	composite := newCompositeWorkspace(demo)
	composite.setEngine(eng)
	ctx := context.Background()
	demo.seedRepo(core.Repo{ID: "demo-repo", Name: "Demo", Path: "/demo"})
	demo.seedThread(core.Thread{
		ID: "demo-tui", RepoID: "demo-repo", RepoName: "Demo", Title: "feat/demo-tui",
		Branch: "feat/demo-tui", Status: "ready", Provider: "claude",
		Messages: []core.Message{{ID: "demo-u1", Role: "user", Text: "Demo prompt"}},
	})

	tuiResult, err := composite.SyncTUISession(ctx, "demo-tui", core.TUISyncInput{
		SessionID: "demo-session",
		Turns: []agent.SessionTurn{
			{IsUser: true, Text: "Demo prompt"},
			{IsUser: false, Text: "Demo reply"},
		},
	})
	if err != nil || tuiResult.Thread.SessionID != "demo-session" || len(tuiResult.Thread.Messages) != 2 ||
		tuiResult.Thread.Messages[1].Text != "Demo reply" {
		t.Fatalf("composite demo SyncTUISession = %+v, %v", tuiResult, err)
	}

	demoOnly := newCompositeWorkspace(demo)
	imported, err := demoOnly.ImportExternalThread(ctx, core.ExternalThreadInput{
		ID: "demo-ext", RepoID: "demo-repo", RepoName: "Demo", Title: "Demo External",
		WorktreePath: "/demo", Provider: "codex", ExternalSource: "orca", ExternalID: "demo-ext-1",
		Messages: []core.ExternalMessageInput{{ID: "demo-ext-m1", IsUser: true, Text: "Demo external prompt"}},
	})
	if err != nil || imported.ID != "demo-ext" || len(imported.Messages) != 1 {
		t.Fatalf("composite demo ImportExternalThread = %+v, %v", imported, err)
	}
	synced, err := composite.SyncExternalThread(ctx, "demo-ext", core.ExternalThreadSyncInput{
		ExternalSource: "orca", ExternalID: "demo-ext-1",
		Messages: []core.ExternalMessageInput{
			{ID: "demo-ext-m1", IsUser: true, Text: "Demo external prompt"},
			{ID: "demo-ext-m2", Text: "Demo external reply"},
		},
	})
	if err != nil || !synced.Updated || len(synced.Thread.Messages) != 2 {
		t.Fatalf("composite demo SyncExternalThread = %+v, %v", synced, err)
	}
	local, err := demoOnly.ImportLocalSession(ctx, core.LocalSessionImportInput{
		ID: "demo-local", Title: "Demo Local", Provider: "codex", SessionID: "demo-local-session",
		Turns: []agent.SessionTurn{{IsUser: true, Text: "Demo local prompt"}, {IsUser: false, Text: "Demo local reply"}},
	})
	if err != nil || local.ID != "demo-local" || len(local.Messages) != 2 {
		t.Fatalf("composite demo ImportLocalSession = %+v, %v", local, err)
	}
	if ids := eng.ThreadIDs(); len(ids) != 0 {
		t.Fatalf("demo capture/import ops entered Engine state: %v", ids)
	}
	if got := eng.Snapshot(); len(got.Threads) != 0 || len(got.Repos) != 0 {
		t.Fatalf("demo capture/import ops entered Engine snapshot: %+v", got)
	}
	// Real IDs route to the Engine adapter through the composite.
	real, err := composite.ImportLocalSession(ctx, core.LocalSessionImportInput{
		ID: "real-local", Title: "Real Local", Provider: "codex", SessionID: "real-local-session",
		Turns: []agent.SessionTurn{{IsUser: true, Text: "Real local prompt"}},
	})
	if err != nil || real.ID != "real-local" || !eng.HasThread("real-local") {
		t.Fatalf("composite real ImportLocalSession = %+v, %v", real, err)
	}
	if strings.TrimSpace(real.Title) == "" {
		t.Fatal("real imported thread has empty title")
	}
}
