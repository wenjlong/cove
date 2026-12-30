package core

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/harness/compat"
	"cove/internal/harnessfixture"
)

func newPersistenceFailureFixture(t *testing.T, withQueue, withStreaming bool) (*Engine, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	var starts atomic.Int64
	runner := &fakeRunner{OnStart: func(context.Context, harnessfixture.Request, func(compat.Event)) (*harnessfixture.RunHandle, error) {
		starts.Add(1)
		done := make(chan struct{})
		close(done)
		return harnessfixture.NewRunHandle(func() {}, done), nil
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistryWithRunner(runner),
		PrefsPath:             filepath.Join(t.TempDir(), "preferences.json"),
		DisableStartupRefresh: true,
		CreatePRFunc: func(context.Context, string, string, string, string) (PRResult, error) {
			return PRResult{Number: "#99", URL: "https://github.com/acme/fail/pull/99"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	repoDir := t.TempDir()
	if _, err := eng.UpsertRepo(Repo{ID: "repo-fail", Name: "acme/fail", Path: repoDir, BaseBranch: "main"}); err != nil {
		t.Fatalf("seed repo: %v", err)
	}
	if _, err := eng.UpsertRepo(Repo{ID: "repo-two", Name: "acme/two", Path: t.TempDir(), BaseBranch: "main"}); err != nil {
		t.Fatalf("seed repo two: %v", err)
	}
	record := Thread{
		ID:             "th-fail",
		RepoID:         "repo-fail",
		RepoName:       "acme/fail",
		Title:          "Original title",
		CustomTitle:    "Custom title",
		Branch:         "feat/orig",
		BaseBranch:     "main",
		WorktreePath:   repoDir,
		Workspace:      "worktree",
		Provider:       "claude",
		Model:          "Claude",
		ModelID:        "model-1",
		Effort:         "low",
		ServiceTier:    "fast",
		PermissionMode: harness.PermissionModeID("ask"),
		Status:         "ready",
		ReviewNotes:    []config.SavedReviewNote{{ID: "rn-1", Text: "keep note"}},
		Diffs:          []DiffFile{{ID: "a.go", Name: "a.go", Path: "a.go", ChangeKind: "M"}},
		Messages: []Message{
			{ID: "m-user", Role: "user", Text: "hello"},
			{
				ID:   "m-assist",
				Role: "assistant",
				Text: "reply",
				CI:   []config.SavedCI{{Head: "head-1", Branch: "main", Result: "pending"}},
				Approvals: []config.SavedApproval{{
					ToolID: "t-1", Headline: "run tests", Decision: "approved",
				}},
			},
		},
	}
	if withQueue {
		record.QueuedMessages = []Message{{ID: "q-1", Role: "user", Text: "queued prompt"}}
	}
	if withStreaming {
		record.Messages[len(record.Messages)-1].IsStreaming = true
	}
	if _, err := eng.RegisterDesktopThread(record); err != nil {
		t.Fatalf("seed thread: %v", err)
	}
	eng.mu.Lock()
	eng.approvals = append(eng.approvals, &Approval{
		ID: "ap-seed", ThreadID: "th-fail", MessageID: "m-assist",
		ToolName: "PreToolUse", Command: "run tests", Decision: "",
	})
	eng.mu.Unlock()
	eng.SetSaveDelegate(func(config.WorkspaceUpdate) error {
		return errors.New("synthetic persistence failure")
	})
	var events atomic.Int64
	eng.mu.Lock()
	eng.observer = func(Event) { events.Add(1) }
	eng.mu.Unlock()
	return eng, &events, &starts
}

type persistFailureState struct {
	thread       Thread
	threadRev    uint64
	indexRev     uint64
	messageRevs  map[string]uint64
	repoRev      uint64
	repoIDs      []string
	threadIDs    []string
	approvals    int
	hostSettings HostSettings
	prefsLocale  string
}

func capturePersistFailureState(t *testing.T, eng *Engine) persistFailureState {
	t.Helper()
	eng.mu.RLock()
	th := cloneThreadForRollback(eng.findThreadLocked("th-fail"))
	eng.mu.RUnlock()
	state := persistFailureState{
		thread:      th,
		threadRev:   eng.ThreadRevision("th-fail"),
		indexRev:    eng.IndexRevision(),
		messageRevs: map[string]uint64{},
		repoRev:     eng.RepoRevision("repo-fail"),
		approvals:   len(eng.PendingApprovals("th-fail")),
	}
	for _, id := range eng.WorkspaceThreadMessageIDs("th-fail") {
		state.messageRevs[id] = eng.MessageRevision("th-fail", id)
	}
	for _, r := range eng.Repos() {
		state.repoIDs = append(state.repoIDs, r.ID)
	}
	state.threadIDs = eng.ThreadIDs()
	state.hostSettings, _ = eng.HostSettings(t.Context())
	eng.mu.RLock()
	state.prefsLocale = eng.prefs.Locale
	eng.mu.RUnlock()
	return state
}

func assertPersistFailureRestored(t *testing.T, eng *Engine, name string, before persistFailureState, events, starts *atomic.Int64) {
	t.Helper()
	if got := events.Load(); got != 0 {
		t.Fatalf("%s published %d invalidation events after failed persist", name, got)
	}
	if got := starts.Load(); got != 0 {
		t.Fatalf("%s started %d turns after failed persist", name, got)
	}
	if got := eng.ThreadRevision("th-fail"); got != before.threadRev {
		t.Fatalf("%s moved thread revision %d -> %d", name, before.threadRev, got)
	}
	if got := eng.IndexRevision(); got != before.indexRev {
		t.Fatalf("%s moved index revision %d -> %d", name, before.indexRev, got)
	}
	if got := eng.RepoRevision("repo-fail"); got != before.repoRev {
		t.Fatalf("%s moved repo revision %d -> %d", name, before.repoRev, got)
	}
	for id, rev := range before.messageRevs {
		if got := eng.MessageRevision("th-fail", id); got != rev {
			t.Fatalf("%s moved message %s revision %d -> %d", name, id, rev, got)
		}
	}
	eng.mu.RLock()
	afterThread := cloneThreadForRollback(eng.findThreadLocked("th-fail"))
	eng.mu.RUnlock()
	if afterThread.ID == "" {
		t.Fatalf("%s removed committed thread", name)
	}
	if !reflect.DeepEqual(afterThread, before.thread) {
		t.Fatalf("%s did not restore committed thread:\nbefore=%+v\nafter=%+v", name, before.thread, afterThread)
	}
	if got := len(eng.PendingApprovals("th-fail")); got != before.approvals {
		t.Fatalf("%s changed pending approvals %d -> %d", name, before.approvals, got)
	}
	if got := eng.Repos(); len(got) != len(before.repoIDs) {
		t.Fatalf("%s changed repo count %d -> %d", name, len(before.repoIDs), len(got))
	} else {
		for i, r := range got {
			if r.ID != before.repoIDs[i] {
				t.Fatalf("%s changed repo order: %+v vs %+v", name, before.repoIDs, got)
			}
		}
	}
	if got := eng.ThreadIDs(); len(got) != len(before.threadIDs) {
		t.Fatalf("%s changed thread count %d -> %d", name, len(before.threadIDs), len(got))
	}
	gotHost, _ := eng.HostSettings(t.Context())
	if !reflect.DeepEqual(gotHost, before.hostSettings) {
		t.Fatalf("%s changed host settings: %+v -> %+v", name, before.hostSettings, gotHost)
	}
	eng.mu.RLock()
	locale := eng.prefs.Locale
	eng.mu.RUnlock()
	if locale != before.prefsLocale {
		t.Fatalf("%s changed prefs locale %q -> %q", name, before.prefsLocale, locale)
	}
}

func TestEngineSemanticMutationsRollbackOnPersistFailure(t *testing.T) {
	type mutationCase struct {
		name       string
		needsQueue bool
		run        func(t *testing.T, eng *Engine) error
	}
	cases := []mutationCase{
		{"RenameThread", false, func(_ *testing.T, e *Engine) error {
			_, err := e.RenameThread(context.Background(), "th-fail", "Renamed")
			return err
		}},
		{"SetThreadGeneratedTitle", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadGeneratedTitle(context.Background(), "th-fail", "Generated new")
			return err
		}},
		{"SetThreadModel", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadModel(context.Background(), "th-fail", ThreadModelInput{ModelID: "model-2", ModelLabel: "New"})
			return err
		}},
		{"SetThreadServiceTier", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadServiceTier(context.Background(), "th-fail", "")
			return err
		}},
		{"SetThreadContextWindow", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadContextWindow(context.Background(), "th-fail", "window-2")
			return err
		}},
		{"SetThreadPermission", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadPermission(context.Background(), "th-fail", "plan")
			return err
		}},
		{"SetThreadSession", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadSession(context.Background(), "th-fail", "session-2", true)
			return err
		}},
		{"SetThreadHandoff", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadHandoff(context.Background(), "th-fail", ThreadHandoffInput{Source: "src", Goal: "goal"})
			return err
		}},
		{"SetThreadGoal", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadGoal(context.Background(), "th-fail", &config.SavedGoal{ID: "g-1", Objective: "Ship", Status: "active"})
			return err
		}},
		{"SetThreadUnread", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadUnread(context.Background(), "th-fail", true)
			return err
		}},
		{"SetThreadPinned", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadPinned(context.Background(), "th-fail", true)
			return err
		}},
		{"SetThreadBranch", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadBranch(context.Background(), "th-fail", "feat/new")
			return err
		}},
		{"SetThreadWorktree", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadWorktree(context.Background(), "th-fail", "/tmp/new")
			return err
		}},
		{"SetThreadImportedDir", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadImportedDir(context.Background(), "th-fail", "/tmp/import")
			return err
		}},
		{"SetThreadPullRequest", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadPullRequest(context.Background(), "th-fail", "https://github.com/acme/fail/pull/5", "#5")
			return err
		}},
		{"SetThreadReviewNotes", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadReviewNotes(context.Background(), "th-fail", []config.SavedReviewNote{{ID: "rn-2", Text: "new"}})
			return err
		}},
		{"SetThreadDiffs", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetThreadDiffs(context.Background(), "th-fail", []DiffFile{{Path: "b.go", Name: "b.go", ChangeKind: "A"}})
			return err
		}},
		{"SetMessageChangedFiles", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetMessageChangedFiles(context.Background(), "th-fail", "m-assist", []DiffFile{{Path: "c.go"}})
			return err
		}},
		{"RecordMessageCIWatch", false, func(_ *testing.T, e *Engine) error {
			_, err := e.RecordMessageCIWatch(context.Background(), "th-fail", "m-assist", config.SavedCI{Head: "head-2", Branch: "main"})
			return err
		}},
		{"SetMessageCreatedPR", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetMessageCreatedPR(context.Background(), "th-fail", "m-assist", &config.SavedPRBadge{Repo: "acme/fail", Number: "#8", Title: "PR", URL: "https://github.com/acme/fail/pull/8"})
			return err
		}},
		{"SetMessageApprovals", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SetMessageApprovals(context.Background(), "th-fail", "m-assist", []config.SavedApproval{{ToolID: "t-2", Headline: "x", Decision: "denied"}})
			return err
		}},
		{"ApplyCIResult", false, func(_ *testing.T, e *Engine) error {
			_, err := e.ApplyCIResult("th-fail", CIResult{Head: "head-1", Branch: "main", URL: "https://github.com/acme/fail/pull/1", Result: "passed", HasPR: true})
			return err
		}},
		{"DeleteMessage", false, func(_ *testing.T, e *Engine) error {
			_, err := e.DeleteMessage(context.Background(), "th-fail", "m-user")
			return err
		}},
		{"EditMessage", false, func(_ *testing.T, e *Engine) error {
			_, err := e.EditMessage(context.Background(), "th-fail", "m-user", EditMessageInput{Text: "edited"})
			return err
		}},
		{"RetryMessage", false, func(_ *testing.T, e *Engine) error {
			_, err := e.RetryMessage(context.Background(), "th-fail", "m-user", RetryMessageInput{})
			return err
		}},
		{"SyncTUISession", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SyncTUISession(context.Background(), "th-fail", TUISyncInput{SessionID: "session-new"})
			return err
		}},
		{"SyncExternalThread", false, func(_ *testing.T, e *Engine) error {
			_, err := e.SyncExternalThread(context.Background(), "th-fail", ExternalThreadSyncInput{ExternalSource: "orca", ExternalID: "ext-1", Title: "Ext"})
			return err
		}},
		{"UpsertReviewNote", false, func(_ *testing.T, e *Engine) error {
			_, err := e.UpsertReviewNote(context.Background(), "th-fail", config.SavedReviewNote{ID: "rn-3", Text: "added"})
			return err
		}},
		{"DeleteReviewNote", false, func(_ *testing.T, e *Engine) error {
			_, err := e.DeleteReviewNote(context.Background(), "th-fail", "rn-1")
			return err
		}},
		{"PreviewHookPrompt", false, func(_ *testing.T, e *Engine) error {
			_, err := e.PreviewHookPrompt(context.Background(), "th-fail", "feat/orig", "push prompt")
			return err
		}},
		{"ResolveApproval", false, func(_ *testing.T, e *Engine) error {
			_, err := e.ResolveApproval("ap-seed", "approved")
			return err
		}},
		{"CancelThread", false, func(_ *testing.T, e *Engine) error {
			return e.CancelThread("th-fail")
		}},
		{"UpdateThread", false, func(_ *testing.T, e *Engine) error {
			_, err := e.UpdateThread(context.Background(), "th-fail", UpdateThreadInput{ModelID: "model-3", ModelLabel: "Three"})
			return err
		}},
		{"DeleteThread", false, func(_ *testing.T, e *Engine) error {
			return e.DeleteThread(context.Background(), "th-fail", false, false)
		}},
		{"CreateThread", false, func(_ *testing.T, e *Engine) error {
			_, err := e.CreateThread(context.Background(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
			return err
		}},
		{"ImportExternalThread", false, func(_ *testing.T, e *Engine) error {
			_, err := e.ImportExternalThread(context.Background(), ExternalThreadInput{
				ID: "th-import", ExternalSource: "orca", ExternalID: "ext-2",
				WorktreePath: "/tmp/import", Provider: "claude",
			})
			return err
		}},
		{"ImportLocalSession", false, func(_ *testing.T, e *Engine) error {
			_, err := e.ImportLocalSession(context.Background(), LocalSessionImportInput{
				ID: "th-local", Provider: "claude", SessionID: "local-sess",
				Turns: []harness.SessionTurn{{IsUser: true, Text: "imported prompt"}},
			})
			return err
		}},
		{"RegisterDesktopThread", false, func(_ *testing.T, e *Engine) error {
			_, err := e.RegisterDesktopThread(Thread{ID: "th-new", Title: "New", Status: "ready"})
			return err
		}},
		{"CreatePR", false, func(_ *testing.T, e *Engine) error {
			_, err := e.CreatePR(context.Background(), "th-fail", "PR title", "body")
			return err
		}},
		{"UpsertRepo", false, func(_ *testing.T, e *Engine) error {
			_, err := e.UpsertRepo(Repo{ID: "repo-fail", Name: "acme/renamed", Path: e.repos[0].Path, BaseBranch: "main"})
			return err
		}},
		{"RenameRepo", false, func(_ *testing.T, e *Engine) error {
			_, err := e.RenameRepo(context.Background(), "repo-fail", "acme/renamed")
			return err
		}},
		{"ReorderRepo", false, func(_ *testing.T, e *Engine) error {
			return e.ReorderRepo(context.Background(), "repo-two", 0)
		}},
		{"RemoveRepo", false, func(_ *testing.T, e *Engine) error {
			return e.RemoveRepo(context.Background(), "repo-fail")
		}},
		{"UpdateHostSettings", false, func(_ *testing.T, e *Engine) error {
			root := "/tmp/new-root"
			_, err := e.UpdateHostSettings(context.Background(), HostSettingsUpdate{
				WorktreeRoot:  &root,
				DefaultModels: map[string]string{"claude": "new-model"},
			})
			return err
		}},
		{"UpdatePresentation", false, func(_ *testing.T, e *Engine) error {
			return e.UpdatePresentation(config.Presentation{ThemeMode: 2})
		}},
		{"AddQueuedMessage", true, func(_ *testing.T, e *Engine) error {
			_, err := e.AddQueuedMessage(context.Background(), "th-fail", SendMessageInput{Text: "new queued"})
			return err
		}},
		{"EditQueuedMessage", true, func(_ *testing.T, e *Engine) error {
			_, err := e.EditQueuedMessage(context.Background(), "th-fail", "q-1", SendMessageInput{Text: "edited queued"})
			return err
		}},
		{"MoveQueuedMessage", true, func(_ *testing.T, e *Engine) error {
			_, err := e.MoveQueuedMessage(context.Background(), "th-fail", "q-1", 0)
			return err
		}},
		{"PromoteQueuedMessage", true, func(_ *testing.T, e *Engine) error {
			_, err := e.PromoteQueuedMessage(context.Background(), "th-fail", "q-1")
			return err
		}},
		{"RemoveQueuedMessage", true, func(_ *testing.T, e *Engine) error {
			_, err := e.RemoveQueuedMessage(context.Background(), "th-fail", "q-1")
			return err
		}},
		{"ClearQueue", true, func(_ *testing.T, e *Engine) error {
			_, err := e.ClearQueue(context.Background(), "th-fail")
			return err
		}},
		{"SendQueuedMessage", true, func(_ *testing.T, e *Engine) error {
			_, err := e.SendQueuedMessage(context.Background(), "th-fail", "q-1")
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, events, starts := newPersistenceFailureFixture(t, tc.needsQueue, false)
			before := capturePersistFailureState(t, eng)
			events.Store(0)
			starts.Store(0)
			if err := tc.run(t, eng); err == nil {
				t.Fatalf("%s returned success despite failed persistence", tc.name)
			}
			assertPersistFailureRestored(t, eng, tc.name, before, events, starts)
		})
	}
}
