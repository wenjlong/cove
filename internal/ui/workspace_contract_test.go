package coveui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/remote"
)

type workspaceContract interface {
	workspaceReader
	workspaceMutator
}

type workspaceContractObserver struct {
	mu sync.Mutex
	fn func(core.Event)
}

func (o *workspaceContractObserver) handle(ev core.Event) {
	o.mu.Lock()
	fn := o.fn
	o.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

func (o *workspaceContractObserver) set(fn func(core.Event)) {
	o.mu.Lock()
	o.fn = fn
	o.mu.Unlock()
}

type workspaceContractFixture struct {
	ws          workspaceContract
	prefsPath   string
	setObserver func(fn func(core.Event)) bool
}

func newWorkspaceContractEngineAt(t *testing.T, prefsPath string, observer func(core.Event)) *core.Engine {
	t.Helper()
	eng, err := core.NewEngine(core.Options{
		PrefsPath:             prefsPath,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		DisableDefaultRunner:  true,
		Observer:              observer,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return eng
}

func newWorkspaceContractEngine(t *testing.T, observer func(core.Event)) *core.Engine {
	t.Helper()
	return newWorkspaceContractEngineAt(t, filepath.Join(t.TempDir(), "preferences.json"), observer)
}

func workspaceContractCases() []struct {
	name  string
	build func(t *testing.T) *workspaceContractFixture
} {
	return []struct {
		name  string
		build func(t *testing.T) *workspaceContractFixture
	}{
		{
			name: "engine",
			build: func(t *testing.T) *workspaceContractFixture {
				relay := &workspaceContractObserver{}
				prefsPath := filepath.Join(t.TempDir(), "preferences.json")
				eng := newWorkspaceContractEngineAt(t, prefsPath, relay.handle)
				t.Cleanup(func() { _ = eng.Close() })
				return &workspaceContractFixture{
					ws:          &engineWorkspaceAdapter{engine: eng},
					prefsPath:   prefsPath,
					setObserver: func(fn func(core.Event)) bool { relay.set(fn); return true },
				}
			},
		},
		{
			name: "demo",
			build: func(t *testing.T) *workspaceContractFixture {
				return &workspaceContractFixture{
					ws:          newDemoWorkspaceAdapter(),
					setObserver: func(func(core.Event)) bool { return false },
				}
			},
		},
		{
			name: "composite",
			build: func(t *testing.T) *workspaceContractFixture {
				relay := &workspaceContractObserver{}
				prefsPath := filepath.Join(t.TempDir(), "preferences.json")
				eng := newWorkspaceContractEngineAt(t, prefsPath, relay.handle)
				t.Cleanup(func() { _ = eng.Close() })
				composite := newCompositeWorkspace(newDemoWorkspaceAdapter())
				composite.setEngine(eng)
				return &workspaceContractFixture{
					ws:          composite,
					prefsPath:   prefsPath,
					setObserver: func(fn func(core.Event)) bool { relay.set(fn); return true },
				}
			},
		},
	}
}

func forEachWorkspaceAdapter(t *testing.T, fn func(t *testing.T, f *workspaceContractFixture)) {
	t.Helper()
	for _, tc := range workspaceContractCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			fn(t, tc.build(t))
		})
	}
}

func requireStringSlice(t *testing.T, label string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func workspaceRepoIDs(repos []core.Repo) []string {
	out := make([]string, len(repos))
	for i, repo := range repos {
		out[i] = repo.ID
	}
	return out
}

func workspaceMessageIDs(msgs []core.Message) []string {
	out := make([]string, len(msgs))
	for i, msg := range msgs {
		out[i] = msg.ID
	}
	return out
}

func requireThreadCanonicalUnchanged(t *testing.T, label string, before, after core.Thread) {
	t.Helper()
	if before.ID != after.ID || before.Title != after.Title || before.CustomTitle != after.CustomTitle ||
		before.RepoID != after.RepoID || before.RepoName != after.RepoName || before.Branch != after.Branch ||
		before.Status != after.Status || before.ModelID != after.ModelID || before.Model != after.Model ||
		before.Effort != after.Effort || before.ServiceTier != after.ServiceTier ||
		before.Unread != after.Unread || before.Pinned != after.Pinned ||
		before.PermissionMode != after.PermissionMode || before.SessionID != after.SessionID ||
		before.ForkPending != after.ForkPending || (before.Goal == nil) != (after.Goal == nil) ||
		len(before.Messages) != len(after.Messages) || len(before.QueuedMessages) != len(after.QueuedMessages) {
		t.Fatalf("%s changed: before=%+v after=%+v", label, before, after)
	}
	if before.Goal != nil && after.Goal != nil && (before.Goal.Objective != after.Goal.Objective || before.Goal.Status != after.Goal.Status) {
		t.Fatalf("%s goal changed: before=%+v after=%+v", label, before.Goal, after.Goal)
	}
	for i := range before.Messages {
		if before.Messages[i].ID != after.Messages[i].ID || before.Messages[i].Role != after.Messages[i].Role || before.Messages[i].Text != after.Messages[i].Text {
			t.Fatalf("%s message[%d] changed: before=%+v after=%+v", label, i, before.Messages[i], after.Messages[i])
		}
	}
	for i := range before.QueuedMessages {
		if before.QueuedMessages[i].ID != after.QueuedMessages[i].ID || before.QueuedMessages[i].Text != after.QueuedMessages[i].Text {
			t.Fatalf("%s queued[%d] changed: before=%+v after=%+v", label, i, before.QueuedMessages[i], after.QueuedMessages[i])
		}
	}
}

func TestWorkspaceAdapterContract(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()

		// Fresh adapters expose empty ordered indexes.
		if got := ws.Repos(); len(got) != 0 {
			t.Fatalf("fresh repos = %+v", got)
		}
		if got := ws.ThreadIDs(); len(got) != 0 {
			t.Fatalf("fresh thread ids = %v", got)
		}

		// Ordered repository index preserves insertion order and returns
		// canonical copies from UpsertRepo.
		repoA := core.Repo{
			ID: "repo-a", Name: "acme/a", Path: filepath.Join(t.TempDir(), "a"),
			BaseBranch: "main", Branches: []string{"main", "dev"},
		}
		repoB := core.Repo{
			ID: "repo-b", Name: "acme/b", Path: filepath.Join(t.TempDir(), "b"),
			BaseBranch: "main", Branches: []string{"main"},
		}
		gotRepoA, err := ws.UpsertRepo(ctx, repoA)
		if err != nil {
			t.Fatalf("UpsertRepo A: %v", err)
		}
		if gotRepoA.ID != "repo-a" || gotRepoA.Name != "acme/a" || !slices.Equal(gotRepoA.Branches, []string{"main", "dev"}) {
			t.Fatalf("UpsertRepo A returned %+v", gotRepoA)
		}
		gotRepoB, err := ws.UpsertRepo(ctx, repoB)
		if err != nil {
			t.Fatalf("UpsertRepo B: %v", err)
		}
		if gotRepoB.ID != "repo-b" || gotRepoB.Name != "acme/b" {
			t.Fatalf("UpsertRepo B returned %+v", gotRepoB)
		}
		repos := ws.Repos()
		requireStringSlice(t, "repo index order", workspaceRepoIDs(repos), []string{"repo-a", "repo-b"})
		if repos[0].Name != "acme/a" || repos[1].Name != "acme/b" {
			t.Fatalf("repo values = %+v", repos)
		}

		// Per-ID repository reads are immutable copies.
		repos[0].Name = "mutated"
		repos[0].Branches[0] = "mutated"
		repos = append(repos, core.Repo{ID: "spoof"})
		reposAgain := ws.Repos()
		requireStringSlice(t, "repo index order after read mutation", workspaceRepoIDs(reposAgain), []string{"repo-a", "repo-b"})
		if reposAgain[0].Name != "acme/a" || !slices.Equal(reposAgain[0].Branches, []string{"main", "dev"}) {
			t.Fatalf("Repos read aliased internal state: %+v", reposAgain[0])
		}

		// Upserting an existing repository returns the canonical value and
		// preserves its index position.
		updatedRepoA := core.Repo{
			ID: "repo-a", Name: "acme/a-renamed", Path: repoA.Path,
			BaseBranch: "main", Branches: []string{"main"},
		}
		gotUpdatedRepoA, err := ws.UpsertRepo(ctx, updatedRepoA)
		if err != nil {
			t.Fatalf("UpsertRepo existing: %v", err)
		}
		if gotUpdatedRepoA.ID != "repo-a" || gotUpdatedRepoA.Name != "acme/a-renamed" || !slices.Equal(gotUpdatedRepoA.Branches, []string{"main"}) {
			t.Fatalf("UpsertRepo existing returned %+v", gotUpdatedRepoA)
		}
		repos = ws.Repos()
		requireStringSlice(t, "repo index order after update", workspaceRepoIDs(repos), []string{"repo-a", "repo-b"})
		if repos[0].Name != "acme/a-renamed" || repos[1].Name != "acme/b" {
			t.Fatalf("repo values after update = %+v", repos)
		}

		// Per-ID repository reads, rename, and reorder commit canonically and
		// advance their revisions.
		repoRead, err := ws.RepoByID("repo-a")
		if err != nil || repoRead.Name != "acme/a-renamed" {
			t.Fatalf("RepoByID A = %+v, %v", repoRead, err)
		}
		if _, err := ws.RepoByID("missing"); !errors.Is(err, core.ErrRepoNotFound) {
			t.Fatalf("missing repo error = %v", err)
		}
		repoRev := ws.RepoRevision("repo-a")
		renamedRepo, err := ws.RenameRepo(ctx, "repo-a", "acme/a-renamed-2")
		if err != nil || renamedRepo.Name != "acme/a-renamed-2" {
			t.Fatalf("RenameRepo = %+v, %v", renamedRepo, err)
		}
		if pulled, err := ws.RepoByID("repo-a"); err != nil || pulled.Name != "acme/a-renamed-2" {
			t.Fatalf("pull after repo rename = %+v, %v", pulled, err)
		}
		if ws.RepoRevision("repo-a") == repoRev {
			t.Fatal("repo revision did not change after rename")
		}
		if _, err := ws.RenameRepo(ctx, "missing", "x"); !errors.Is(err, core.ErrRepoNotFound) {
			t.Fatalf("rename missing repo error = %v", err)
		}
		if _, err := ws.RenameRepo(ctx, "repo-a", "acme/a-renamed"); err != nil {
			t.Fatalf("restore repo name: %v", err)
		}
		revBeforeReorder := ws.IndexRevision()
		if err := ws.ReorderRepo(ctx, "repo-b", 0); err != nil {
			t.Fatalf("ReorderRepo: %v", err)
		}
		if got := ws.Repos(); len(got) != 2 || got[0].ID != "repo-b" || got[1].ID != "repo-a" {
			t.Fatalf("repo order after reorder = %+v", got)
		}
		if ws.IndexRevision() == revBeforeReorder {
			t.Fatal("index revision did not change after repo reorder")
		}
		if err := ws.ReorderRepo(ctx, "repo-b", 1); err != nil {
			t.Fatalf("restore repo order: %v", err)
		}
		if err := ws.ReorderRepo(ctx, "missing", 0); !errors.Is(err, core.ErrRepoNotFound) {
			t.Fatalf("reorder missing repo error = %v", err)
		}

		indexRev := ws.IndexRevision()
		var repoAddedSeen bool
		observedRepoAdd := f.setObserver(func(ev core.Event) {
			if ev.Kind != "repo.added" || repoAddedSeen {
				return
			}
			repoAddedSeen = true
			if !slices.Contains(workspaceRepoIDs(ws.Repos()), "repo-c") {
				t.Errorf("observer saw repo.added before repo was committed")
			}
			if ws.IndexRevision() == indexRev {
				t.Errorf("observer saw stale index revision after repo creation")
			}
		})
		if _, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-c", Name: "acme/c", Path: filepath.Join(t.TempDir(), "c")}); err != nil {
			t.Fatalf("UpsertRepo C: %v", err)
		}
		if observedRepoAdd && !repoAddedSeen {
			t.Fatal("repo.added was not observed for UpsertRepo")
		}
		f.setObserver(nil)
		if ws.IndexRevision() == indexRev {
			t.Fatal("index revision did not change after repo creation")
		}
		requireStringSlice(t, "repo index after creation", workspaceRepoIDs(ws.Repos()), []string{"repo-a", "repo-b", "repo-c"})

		// Ordered thread index is newest-first and per-ID reads include the
		// persisted transcript.
		thA := core.Thread{
			ID: "thread-a", RepoID: "repo-a", RepoName: "acme/a", Title: "Generated A",
			Branch: "feat/a", Status: "ready",
			Messages: []core.Message{
				{ID: "msg-a1", Role: "user", Text: "first prompt"},
				{ID: "msg-a2", Role: "assistant", Text: "first reply"},
			},
		}
		thB := core.Thread{
			ID: "thread-b", RepoID: "repo-b", RepoName: "acme/b", Title: "Generated B",
			Branch: "feat/b", Status: "ready",
			Messages: []core.Message{{ID: "msg-b1", Role: "user", Text: "second prompt"}},
		}
		gotThA, err := ws.RegisterThread(ctx, thA)
		if err != nil {
			t.Fatalf("RegisterThread A: %v", err)
		}
		if gotThA.ID != "thread-a" || gotThA.Title != "Generated A" || gotThA.CustomTitle != "" ||
			!slices.Equal(workspaceMessageIDs(gotThA.Messages), []string{"msg-a1", "msg-a2"}) {
			t.Fatalf("RegisterThread A returned %+v", gotThA)
		}
		threadIndexRev := ws.IndexRevision()
		if _, err := ws.RegisterThread(ctx, thB); err != nil {
			t.Fatalf("RegisterThread B: %v", err)
		}
		if ws.IndexRevision() == threadIndexRev {
			t.Fatal("index revision did not change after thread creation")
		}
		requireStringSlice(t, "thread index order", ws.ThreadIDs(), []string{"thread-b", "thread-a"})

		// Mutating the returned thread index does not affect the adapter.
		ids := ws.ThreadIDs()
		ids[0] = "mutated"
		ids = append(ids, "spoof")
		requireStringSlice(t, "thread index after read mutation", ws.ThreadIDs(), []string{"thread-b", "thread-a"})

		revA := ws.ThreadRevision("thread-a")
		revB := ws.ThreadRevision("thread-b")
		if revA == 0 || revB == 0 {
			t.Fatalf("initial revisions = (%d, %d)", revA, revB)
		}

		pulledA, err := ws.ThreadByID("thread-a")
		if err != nil {
			t.Fatalf("ThreadByID A: %v", err)
		}
		if pulledA.Title != "Generated A" || pulledA.CustomTitle != "" ||
			!slices.Equal(workspaceMessageIDs(pulledA.Messages), []string{"msg-a1", "msg-a2"}) ||
			pulledA.Messages[0].Text != "first prompt" || pulledA.Messages[1].Text != "first reply" ||
			len(pulledA.QueuedMessages) != 0 {
			t.Fatalf("ThreadByID A = %+v", pulledA)
		}

		// Per-ID thread reads are immutable, including transcripts and queues.
		pulledA.Title = "mutated"
		pulledA.CustomTitle = "mutated"
		pulledA.Messages[0].Text = "mutated"
		pulledA.Messages = append(pulledA.Messages, core.Message{ID: "msg-spoof"})
		pulledA.QueuedMessages = append(pulledA.QueuedMessages, core.Message{ID: "q-spoof"})
		freshA, err := ws.ThreadByID("thread-a")
		if err != nil {
			t.Fatalf("ThreadByID A after mutation: %v", err)
		}
		if freshA.Title != "Generated A" || freshA.CustomTitle != "" ||
			!slices.Equal(workspaceMessageIDs(freshA.Messages), []string{"msg-a1", "msg-a2"}) ||
			freshA.Messages[0].Text != "first prompt" || freshA.Messages[1].Text != "first reply" ||
			len(freshA.QueuedMessages) != 0 {
			t.Fatalf("ThreadByID A aliased internal state: %+v", freshA)
		}

		// Mutating the registered input transcript also does not affect storage.
		thA.Messages[0].Text = "caller mutation"
		thA.Messages = append(thA.Messages, core.Message{ID: "msg-spoof", Role: "user"})
		freshA, err = ws.ThreadByID("thread-a")
		if err != nil || len(freshA.Messages) != 2 || freshA.Messages[0].Text != "first prompt" {
			t.Fatalf("RegisterThread aliased input transcript: %+v, %v", freshA, err)
		}

		// Commit-then-publish: the returned canonical value and immediate pull
		// already reflect the committed rename, revisions advance, and Engine
		// observers only observe committed state.
		indexBeforeThreadEdits := ws.IndexRevision()
		beforeA := ws.ThreadRevision("thread-a")
		var renameEventSeen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || renameEventSeen {
				return
			}
			renameEventSeen = true
			committed, readErr := ws.ThreadByID("thread-a")
			if readErr != nil {
				t.Errorf("observer could not read committed thread: %v", readErr)
				return
			}
			if committed.Title != "Generated A" || committed.CustomTitle != "Custom A" {
				t.Errorf("observer saw uncommitted rename: %+v", committed)
			}
			if ws.ThreadRevision("thread-a") <= beforeA {
				t.Errorf("observer saw stale thread revision")
			}
			if ws.IndexRevision() != indexBeforeThreadEdits {
				t.Errorf("thread rename changed index revision")
			}
		})
		renamed, err := ws.RenameThread(ctx, "thread-a", "  Custom A  ")
		if err != nil {
			t.Fatalf("RenameThread: %v", err)
		}
		if observed && !renameEventSeen {
			t.Fatal("thread.updated was not observed for RenameThread")
		}
		f.setObserver(nil)
		if renamed.Title != "Generated A" || renamed.CustomTitle != "Custom A" {
			t.Fatalf("rename result split titles = %+v", renamed)
		}
		pulled, err := ws.ThreadByID("thread-a")
		if err != nil || pulled.Title != "Generated A" || pulled.CustomTitle != "Custom A" {
			t.Fatalf("pull after rename = %+v, %v", pulled, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after rename")
		}
		if ws.ThreadRevision("thread-b") != revB {
			t.Fatal("unrelated thread revision changed after rename")
		}
		if ws.IndexRevision() != indexBeforeThreadEdits {
			t.Fatal("index revision changed after thread rename")
		}

		beforeA = ws.ThreadRevision("thread-a")
		cleared, err := ws.RenameThread(ctx, "thread-a", "")
		if err != nil || cleared.Title != "Generated A" || cleared.CustomTitle != "" {
			t.Fatalf("clear custom title = %+v, %v", cleared, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after clearing custom title")
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || pulled.Title != "Generated A" || pulled.CustomTitle != "" {
			t.Fatalf("pull after clearing custom title = %+v, %v", pulled, err)
		}

		// Typed semantic edits return canonical values and only advance the
		// per-thread revision.
		beforeA = ws.ThreadRevision("thread-a")
		updated, err := ws.SetThreadModel(ctx, "thread-a", threadModelSelection{
			ModelID: "model-x", ModelLabel: "Model X", Effort: "high", ServiceTier: "priority",
		})
		if err != nil || updated.ModelID != "model-x" || updated.Model != "Model X" || updated.Effort != "high" || updated.ServiceTier != "priority" {
			t.Fatalf("SetThreadModel = %+v, %v", updated, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after SetThreadModel")
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || pulled.ModelID != updated.ModelID || pulled.Model != updated.Model || pulled.Effort != updated.Effort || pulled.ServiceTier != updated.ServiceTier {
			t.Fatalf("pull after SetThreadModel = %+v, %v", pulled, err)
		}

		beforeA = ws.ThreadRevision("thread-a")
		unread, err := ws.SetThreadUnread(ctx, "thread-a", true)
		if err != nil || !unread.Unread {
			t.Fatalf("SetThreadUnread = %+v, %v", unread, err)
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || !pulled.Unread {
			t.Fatalf("pull after SetThreadUnread = %+v, %v", pulled, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after SetThreadUnread")
		}

		beforeA = ws.ThreadRevision("thread-a")
		pinned, err := ws.SetThreadPinned(ctx, "thread-a", true)
		if err != nil || !pinned.Pinned {
			t.Fatalf("SetThreadPinned = %+v, %v", pinned, err)
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || !pulled.Pinned {
			t.Fatalf("pull after SetThreadPinned = %+v, %v", pulled, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after SetThreadPinned")
		}

		beforeA = ws.ThreadRevision("thread-a")
		perm, err := ws.SetThreadPermission(ctx, "thread-a", string(agent.ModePlan))
		if err != nil || perm.PermissionMode != agent.ModePlan {
			t.Fatalf("SetThreadPermission = %+v, %v", perm, err)
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || pulled.PermissionMode != agent.ModePlan {
			t.Fatalf("pull after SetThreadPermission = %+v, %v", pulled, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after SetThreadPermission")
		}

		beforeA = ws.ThreadRevision("thread-a")
		session, err := ws.SetThreadSession(ctx, "thread-a", "session-1", true)
		if err != nil || session.SessionID != "session-1" || !session.ForkPending {
			t.Fatalf("SetThreadSession = %+v, %v", session, err)
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || pulled.SessionID != "session-1" || !pulled.ForkPending {
			t.Fatalf("pull after SetThreadSession = %+v, %v", pulled, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after SetThreadSession")
		}

		beforeA = ws.ThreadRevision("thread-a")
		goal := &config.SavedGoal{Objective: "Ship contract", Status: "active"}
		withGoal, err := ws.SetThreadGoal(ctx, "thread-a", goal)
		if err != nil || withGoal.Goal == nil || withGoal.Goal.Objective != "Ship contract" || withGoal.Goal.Status != "active" {
			t.Fatalf("SetThreadGoal = %+v, %v", withGoal, err)
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || pulled.Goal == nil || pulled.Goal.Objective != "Ship contract" {
			t.Fatalf("pull after SetThreadGoal = %+v, %v", pulled, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after SetThreadGoal")
		}
		beforeA = ws.ThreadRevision("thread-a")
		clearedGoal, err := ws.SetThreadGoal(ctx, "thread-a", nil)
		if err != nil || clearedGoal.Goal != nil {
			t.Fatalf("clear SetThreadGoal = %+v, %v", clearedGoal, err)
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || pulled.Goal != nil {
			t.Fatalf("pull after clearing goal = %+v, %v", pulled, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after clearing goal")
		}
		if ws.IndexRevision() != indexBeforeThreadEdits {
			t.Fatal("index revision changed after thread edits")
		}

		// Replacing a transcript commits the new transcript and advances only
		// the per-thread revision.
		beforeA = ws.ThreadRevision("thread-a")
		transcript := []core.Message{
			{ID: "msg-a2", Role: "assistant", Text: "edited reply"},
			{ID: "msg-a3", Role: "user", Text: "follow-up"},
		}
		if err := ws.ReplaceThreadTranscript("thread-a", transcript); err != nil {
			t.Fatalf("ReplaceThreadTranscript: %v", err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after ReplaceThreadTranscript")
		}
		if ws.IndexRevision() != indexBeforeThreadEdits {
			t.Fatal("index revision changed after ReplaceThreadTranscript")
		}
		pulled, err = ws.ThreadByID("thread-a")
		if err != nil || !slices.Equal(workspaceMessageIDs(pulled.Messages), []string{"msg-a2", "msg-a3"}) ||
			pulled.Messages[0].Text != "edited reply" || pulled.Messages[1].Text != "follow-up" {
			t.Fatalf("transcript after replace = %+v, %v", pulled.Messages, err)
		}
		transcript[0].Text = "caller mutation"
		transcript = append(transcript, core.Message{ID: "msg-spoof"})
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || len(pulled.Messages) != 2 || pulled.Messages[0].Text != "edited reply" {
			t.Fatalf("ReplaceThreadTranscript aliased input: %+v, %v", pulled, err)
		}

		// Queue replacement, queue actions, and queue clear are single
		// canonical operations that preserve the thread and transcript.
		beforeA = ws.ThreadRevision("thread-a")
		if err := ws.ReplaceThreadQueue("thread-a", []core.Message{
			{ID: "q-1", Role: "user", Text: "first"},
			{ID: "q-2", Role: "user", Text: "second"},
		}); err != nil {
			t.Fatalf("ReplaceThreadQueue: %v", err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after ReplaceThreadQueue")
		}
		if ws.IndexRevision() != indexBeforeThreadEdits {
			t.Fatal("index revision changed after ReplaceThreadQueue")
		}
		pulled, err = ws.ThreadByID("thread-a")
		if err != nil || !slices.Equal(workspaceMessageIDs(pulled.QueuedMessages), []string{"q-1", "q-2"}) ||
			pulled.QueuedMessages[0].Text != "first" || pulled.QueuedMessages[1].Text != "second" {
			t.Fatalf("queued messages after replace = %+v, %v", pulled.QueuedMessages, err)
		}
		pulled.QueuedMessages[0].Text = "mutated"
		pulled.QueuedMessages = append(pulled.QueuedMessages, core.Message{ID: "q-spoof"})
		if pulled, err := ws.ThreadByID("thread-a"); err != nil ||
			!slices.Equal(workspaceMessageIDs(pulled.QueuedMessages), []string{"q-1", "q-2"}) ||
			pulled.QueuedMessages[0].Text != "first" {
			t.Fatalf("queued messages aliased internal state: %+v, %v", pulled.QueuedMessages, err)
		}

		beforeA = ws.ThreadRevision("thread-a")
		if ok, err := ws.UpdateQueue(ctx, "thread-a", "q-1", engineQueueRemove); err != nil || !ok {
			t.Fatalf("UpdateQueue remove = (%v, %v)", ok, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after UpdateQueue remove")
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || !slices.Equal(workspaceMessageIDs(pulled.QueuedMessages), []string{"q-2"}) {
			t.Fatalf("queued messages after remove = %+v, %v", pulled.QueuedMessages, err)
		}

		beforeA = ws.ThreadRevision("thread-a")
		if ok, err := ws.ClearQueue(ctx, "thread-a"); err != nil || !ok {
			t.Fatalf("ClearQueue = (%v, %v)", ok, err)
		}
		if ws.ThreadRevision("thread-a") <= beforeA {
			t.Fatal("thread revision did not change after ClearQueue")
		}
		if ws.IndexRevision() != indexBeforeThreadEdits {
			t.Fatal("index revision changed after ClearQueue")
		}
		if pulled, err := ws.ThreadByID("thread-a"); err != nil || len(pulled.QueuedMessages) != 0 ||
			!slices.Equal(workspaceMessageIDs(pulled.Messages), []string{"msg-a2", "msg-a3"}) {
			t.Fatalf("thread after ClearQueue = %+v, %v", pulled, err)
		}
		beforeEmptyClear := ws.ThreadRevision("thread-a")
		if ok, err := ws.ClearQueue(ctx, "thread-a"); err != nil || !ok {
			t.Fatalf("ClearQueue empty = (%v, %v)", ok, err)
		}
		if ws.ThreadRevision("thread-a") != beforeEmptyClear {
			t.Fatal("thread revision changed after clearing an empty queue")
		}

		// Error cases return typed errors, leave committed state and revisions
		// unchanged, and publish no invalidation events.
		beforeErrIndex := ws.IndexRevision()
		beforeErrRevA := ws.ThreadRevision("thread-a")
		beforeErrRevB := ws.ThreadRevision("thread-b")
		beforeErrThreads := append([]string(nil), ws.ThreadIDs()...)
		beforeErrA, err := ws.ThreadByID("thread-a")
		if err != nil {
			t.Fatalf("ThreadByID A before errors: %v", err)
		}
		var errorEvents int
		observedErrors := f.setObserver(func(core.Event) { errorEvents++ })

		if _, err := ws.ThreadByID("missing"); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("missing thread error = %v", err)
		}
		if _, err := ws.UpdateThread(ctx, "missing", core.UpdateThreadInput{}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("update missing thread error = %v", err)
		}
		if _, err := ws.RenameThread(ctx, "missing", "x"); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("rename missing thread error = %v", err)
		}
		if _, err := ws.SetThreadModel(ctx, "missing", threadModelSelection{ModelID: "m"}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("set model missing thread error = %v", err)
		}
		if _, err := ws.SetThreadPermission(ctx, "missing", string(agent.ModePlan)); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("set permission missing thread error = %v", err)
		}
		if _, err := ws.SetThreadUnread(ctx, "missing", true); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("set unread missing thread error = %v", err)
		}
		if _, err := ws.SetThreadPinned(ctx, "missing", true); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("set pinned missing thread error = %v", err)
		}
		if _, err := ws.SetThreadSession(ctx, "missing", "s", false); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("set session missing thread error = %v", err)
		}
		if _, err := ws.SetThreadGoal(ctx, "missing", nil); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("set goal missing thread error = %v", err)
		}
		if _, err := ws.RegisterThread(ctx, core.Thread{}); err == nil {
			t.Fatal("RegisterThread with empty ID succeeded")
		}
		if _, err := ws.UpsertRepo(ctx, core.Repo{}); err == nil {
			t.Fatal("UpsertRepo with empty ID succeeded")
		}
		if err := ws.DeleteThread(ctx, "missing", false, false); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("delete missing thread error = %v", err)
		}
		if err := ws.RemoveRepo(ctx, "missing"); !errors.Is(err, core.ErrRepoNotFound) {
			t.Fatalf("remove missing repo error = %v", err)
		}
		if err := ws.ReplaceThreadTranscript("missing", nil); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("replace missing transcript error = %v", err)
		}
		if err := ws.ReplaceThreadQueue("missing", nil); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("replace missing queue error = %v", err)
		}
		if ok, err := ws.UpdateQueue(ctx, "missing", "q", engineQueueRemove); ok || !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("update queue missing thread = (%v, %v)", ok, err)
		}
		if ok, err := ws.ClearQueue(ctx, "missing"); ok || !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("clear queue missing thread = (%v, %v)", ok, err)
		}
		if err := ws.AnswerQuestion(ctx, "missing", "question", core.AnswerQuestionInput{}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("answer missing question error = %v", err)
		}
		if _, err := ws.ResolveApproval("missing", "approved"); !errors.Is(err, core.ErrApprovalNotFound) {
			t.Fatalf("resolve missing approval error = %v", err)
		}
		f.setObserver(nil)
		if observedErrors && errorEvents != 0 {
			t.Fatalf("failed mutations published %d events", errorEvents)
		}
		if ws.IndexRevision() != beforeErrIndex {
			t.Fatal("index revision changed after failed mutations")
		}
		if ws.ThreadRevision("thread-a") != beforeErrRevA || ws.ThreadRevision("thread-b") != beforeErrRevB {
			t.Fatal("thread revision changed after failed mutations")
		}
		requireStringSlice(t, "thread index after failed mutations", ws.ThreadIDs(), beforeErrThreads)
		afterErrA, err := ws.ThreadByID("thread-a")
		if err != nil {
			t.Fatalf("ThreadByID A after errors: %v", err)
		}
		requireThreadCanonicalUnchanged(t, "thread after failed mutations", beforeErrA, afterErrA)
	})
}

func TestWorkspaceAdapterContractThreadSettingsAndMetadata(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()

		if _, err := ws.UpsertRepo(ctx, core.Repo{
			ID: "repo-settings", Name: "Settings Repo", Path: filepath.Join(t.TempDir(), "settings"),
			BaseBranch: "main",
		}); err != nil {
			t.Fatalf("UpsertRepo: %v", err)
		}
		seeded, err := ws.RegisterThread(ctx, core.Thread{
			ID: "th-settings", RepoID: "repo-settings", RepoName: "Settings Repo",
			Title: "Generated settings title", Provider: "codebuddy", Model: "CodeBuddy",
			Branch: "feat/settings", Status: "ready",
			Messages: []core.Message{{ID: "msg-settings", Role: "user", Text: "hello"}},
		})
		if err != nil {
			t.Fatalf("RegisterThread: %v", err)
		}
		if seeded.ID != "th-settings" || seeded.Title != "Generated settings title" {
			t.Fatalf("seeded thread = %+v", seeded)
		}
		indexRev := ws.IndexRevision()

		// Title rename normalizes whitespace and clearing restores the
		// generated title. Generated title updates stay separate from custom
		// titles. Both advance only the thread revision.
		rev := ws.ThreadRevision("th-settings")
		renamed, err := ws.RenameThread(ctx, "th-settings", "  Custom settings  ")
		if err != nil || renamed.Title != "Generated settings title" || renamed.CustomTitle != "Custom settings" {
			t.Fatalf("RenameThread = %+v, %v", renamed, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after RenameThread")
		}
		rev = ws.ThreadRevision("th-settings")
		generated, err := ws.SetThreadGeneratedTitle(ctx, "th-settings", "  Review · Custom settings  ")
		if err != nil || generated.Title != "Review · Custom settings" || generated.CustomTitle != "Custom settings" {
			t.Fatalf("SetThreadGeneratedTitle = %+v, %v", generated, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadGeneratedTitle")
		}
		if pulled, err := ws.ThreadByID("th-settings"); err != nil || pulled.Title != "Review · Custom settings" || pulled.CustomTitle != "Custom settings" {
			t.Fatalf("pull after title edits = %+v, %v", pulled, err)
		}

		// Model, effort, and tier selections normalize and clear stale
		// tiers/window metadata according to provider/model rules.
		revBeforeConfig := ws.ThreadRevision("th-settings")
		if _, err := ws.ApplyThreadSessionConfig(ctx, "th-settings", agent.SessionConfig{
			Modes:        []agent.PermissionOption{{ID: "plan", Label: "Plan"}, {ID: "ask", Label: "Ask"}},
			ServiceTiers: []agent.ServiceTier{{ID: "default"}, {ID: "fast"}},
			CurrentTier:  "fast",
			ContextWindow: &agent.ContextWindowConfig{
				Current: "200000",
				Choices: []agent.ContextWindowChoice{{Value: "200000", Label: "200K"}, {Value: "1000000", Label: "1M"}},
			},
		}); err != nil {
			t.Fatalf("ApplyThreadSessionConfig: %v", err)
		}
		if ws.ThreadRevision("th-settings") <= revBeforeConfig {
			t.Fatal("thread revision did not change after ApplyThreadSessionConfig")
		}
		pulled, err := ws.ThreadByID("th-settings")
		if err != nil {
			t.Fatalf("pull after session config: %v", err)
		}
		if len(pulled.ServiceTiers) != 2 || pulled.CurrentTier != "fast" ||
			pulled.ContextOptions == nil || pulled.ContextOptions.Current != "200000" || len(pulled.ContextOptions.Choices) != 2 ||
			pulled.ContextWindow != 200000 {
			t.Fatalf("session config read = %+v", pulled)
		}

		rev = ws.ThreadRevision("th-settings")
		modeled, err := ws.SetThreadModel(ctx, "th-settings", threadModelSelection{
			Provider: "codebuddy", ModelID: " model-x ", ModelLabel: " Model X ", Effort: " high ", ServiceTier: " fast ",
		})
		if err != nil || modeled.ModelID != "model-x" || modeled.Model != "Model X" || modeled.Effort != "high" || modeled.ServiceTier != "fast" {
			t.Fatalf("SetThreadModel = %+v, %v", modeled, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadModel")
		}
		if pulled, err := ws.ThreadByID("th-settings"); err != nil || pulled.ModelID != "model-x" || pulled.ServiceTier != "fast" ||
			pulled.ContextWindowID != "" || pulled.ContextWindow != 0 || pulled.ContextUsed != 0 || pulled.ContextOptions != nil {
			t.Fatalf("pull after model change = %+v, %v", pulled, err)
		}
		if _, err := ws.ApplyThreadSessionConfig(ctx, "th-settings", agent.SessionConfig{
			ServiceTiers: []agent.ServiceTier{{ID: "default"}, {ID: "fast"}},
			CurrentTier:  "fast",
			ContextWindow: &agent.ContextWindowConfig{
				Current: "200000",
				Choices: []agent.ContextWindowChoice{{Value: "200000", Label: "200K"}, {Value: "1000000", Label: "1M"}},
			},
		}); err != nil {
			t.Fatalf("ApplyThreadSessionConfig after model change: %v", err)
		}

		rev = ws.ThreadRevision("th-settings")
		tiered, err := ws.SetThreadServiceTier(ctx, "th-settings", "  default  ")
		if err != nil || tiered.ServiceTier != "default" {
			t.Fatalf("SetThreadServiceTier = %+v, %v", tiered, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadServiceTier")
		}
		beforeInvalidTier, err := ws.ThreadByID("th-settings")
		if err != nil {
			t.Fatalf("pull before invalid tier: %v", err)
		}
		beforeInvalidTierRev := ws.ThreadRevision("th-settings")
		if _, err := ws.SetThreadServiceTier(ctx, "th-settings", "unknown-tier"); err == nil {
			t.Fatal("SetThreadServiceTier accepted an unadvertised tier")
		}
		if ws.ThreadRevision("th-settings") != beforeInvalidTierRev {
			t.Fatal("failed SetThreadServiceTier changed revision")
		}
		if after, err := ws.ThreadByID("th-settings"); err != nil || after.ServiceTier != beforeInvalidTier.ServiceTier {
			t.Fatalf("failed SetThreadServiceTier changed thread: %+v, %v", after, err)
		}

		// Context window selection validates against advertised choices,
		// normalizes whitespace, and does not alter the actual usage window.
		rev = ws.ThreadRevision("th-settings")
		windowed, err := ws.SetThreadContextWindow(ctx, "th-settings", " 1000000 ")
		if err != nil || windowed.ContextWindowID != "1000000" || windowed.ContextWindow != 200000 {
			t.Fatalf("SetThreadContextWindow = %+v, %v", windowed, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadContextWindow")
		}
		if _, err := ws.SetThreadContextWindow(ctx, "th-settings", "invalid-window"); err == nil {
			t.Fatal("SetThreadContextWindow accepted an unadvertised choice")
		}
		if pulled, err := ws.ThreadByID("th-settings"); err != nil || pulled.ContextWindowID != "1000000" {
			t.Fatalf("failed context window choice changed thread: %+v, %v", pulled, err)
		}

		// Session replacement clears session-scoped goal, tiers, modes, and
		// context options while preserving the explicit model/tier selection.
		if _, err := ws.SetThreadGoal(ctx, "th-settings", &config.SavedGoal{Objective: "Keep going", Status: "active"}); err != nil {
			t.Fatalf("SetThreadGoal seed: %v", err)
		}
		rev = ws.ThreadRevision("th-settings")
		session, err := ws.SetThreadSession(ctx, "th-settings", " session-2 ", true)
		if err != nil || session.SessionID != "session-2" || !session.ForkPending ||
			session.Goal != nil || len(session.ServiceTiers) != 0 || session.CurrentTier != "" ||
			session.ContextOptions != nil || session.ContextWindow != 0 ||
			session.ServiceTier != "default" || session.ModelID != "model-x" {
			t.Fatalf("SetThreadSession changed = %+v, %v", session, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadSession")
		}
		rev = ws.ThreadRevision("th-settings")
		clearedFork, err := ws.SetThreadSession(ctx, "th-settings", "session-2", false)
		if err != nil || clearedFork.SessionID != "session-2" || clearedFork.ForkPending {
			t.Fatalf("SetThreadSession clear fork = %+v, %v", clearedFork, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after clearing fork pending")
		}
		clearedSession, err := ws.SetThreadSession(ctx, "th-settings", "", true)
		if err != nil || clearedSession.SessionID != "" || clearedSession.ForkPending {
			t.Fatalf("SetThreadSession clear = %+v, %v", clearedSession, err)
		}

		// Handoff metadata normalizes and rejects a self-referential source.
		rev = ws.ThreadRevision("th-settings")
		handoff, err := ws.SetThreadHandoff(ctx, "th-settings", threadHandoff{
			Source: "  th-source  ", Goal: "  Finish the handoff  ",
		})
		if err != nil || handoff.HandoffSource != "th-source" || handoff.HandoffGoal != "Finish the handoff" {
			t.Fatalf("SetThreadHandoff = %+v, %v", handoff, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadHandoff")
		}
		if _, err := ws.SetThreadHandoff(ctx, "th-settings", threadHandoff{Source: "th-settings"}); err == nil {
			t.Fatal("SetThreadHandoff accepted a self-referential source")
		}
		if pulled, err := ws.ThreadByID("th-settings"); err != nil || pulled.HandoffSource != "th-source" || pulled.HandoffGoal != "Finish the handoff" {
			t.Fatalf("failed handoff changed thread: %+v, %v", pulled, err)
		}
		clearedHandoff, err := ws.SetThreadHandoff(ctx, "th-settings", threadHandoff{})
		if err != nil || clearedHandoff.HandoffSource != "" || clearedHandoff.HandoffGoal != "" {
			t.Fatalf("clear SetThreadHandoff = %+v, %v", clearedHandoff, err)
		}

		// Goal, permission, unread, and pin mutations normalize and advance
		// only their thread revision.
		rev = ws.ThreadRevision("th-settings")
		goaled, err := ws.SetThreadGoal(ctx, "th-settings", &config.SavedGoal{
			ID: " g-2 ", Objective: "  Ship settings  ", Status: "  paused  ",
		})
		if err != nil || goaled.Goal == nil || goaled.Goal.ID != "g-2" || goaled.Goal.Objective != "Ship settings" ||
			goaled.Goal.Status != "paused" {
			t.Fatalf("SetThreadGoal normalized = %+v, %v", goaled, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadGoal")
		}
		rev = ws.ThreadRevision("th-settings")
		permission, err := ws.SetThreadPermission(ctx, "th-settings", " plan_only ")
		if err != nil || permission.PermissionMode != agent.ModePlan {
			t.Fatalf("SetThreadPermission normalized = %+v, %v", permission, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadPermission")
		}
		rev = ws.ThreadRevision("th-settings")
		unread, err := ws.SetThreadUnread(ctx, "th-settings", true)
		if err != nil || !unread.Unread {
			t.Fatalf("SetThreadUnread = %+v, %v", unread, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadUnread")
		}
		rev = ws.ThreadRevision("th-settings")
		pinned, err := ws.SetThreadPinned(ctx, "th-settings", true)
		if err != nil || !pinned.Pinned {
			t.Fatalf("SetThreadPinned = %+v, %v", pinned, err)
		}
		if ws.ThreadRevision("th-settings") <= rev {
			t.Fatal("thread revision did not change after SetThreadPinned")
		}
		if ws.IndexRevision() != indexRev {
			t.Fatal("thread settings mutations changed the workspace index revision")
		}

		// Commit-then-publish: observers see committed canonical values for
		// each semantic settings mutation.
		for _, tc := range []struct {
			name string
			run  func() error
			want func(core.Thread) bool
		}{
			{
				name: "title rename",
				run: func() error {
					_, err := ws.RenameThread(ctx, "th-settings", "Observed title")
					return err
				},
				want: func(th core.Thread) bool { return th.CustomTitle == "Observed title" },
			},
			{
				name: "generated title",
				run: func() error {
					_, err := ws.SetThreadGeneratedTitle(ctx, "th-settings", "Observed generated")
					return err
				},
				want: func(th core.Thread) bool {
					return th.Title == "Observed generated" && th.CustomTitle == "Observed title"
				},
			},
			{
				name: "model",
				run: func() error {
					_, err := ws.SetThreadModel(ctx, "th-settings", threadModelSelection{ModelID: "observed-model", ModelLabel: "Observed"})
					return err
				},
				want: func(th core.Thread) bool { return th.ModelID == "observed-model" && th.Model == "Observed" },
			},
			{
				name: "service tier",
				run: func() error {
					_, err := ws.SetThreadServiceTier(ctx, "th-settings", "")
					return err
				},
				want: func(th core.Thread) bool { return th.ServiceTier == "" },
			},
			{
				name: "context window",
				run: func() error {
					_, err := ws.SetThreadContextWindow(ctx, "th-settings", "200000")
					return err
				},
				want: func(th core.Thread) bool { return th.ContextWindowID == "200000" },
			},
			{
				name: "session config",
				run: func() error {
					_, err := ws.ApplyThreadSessionConfig(ctx, "th-settings", agent.SessionConfig{
						ServiceTiers: []agent.ServiceTier{{ID: "default"}}, CurrentTier: "default",
					})
					return err
				},
				want: func(th core.Thread) bool {
					return len(th.ServiceTiers) == 1 && th.CurrentTier == "default"
				},
			},
			{
				name: "permission",
				run: func() error {
					_, err := ws.SetThreadPermission(ctx, "th-settings", "ask")
					return err
				},
				want: func(th core.Thread) bool { return th.PermissionMode == agent.ModeAsk },
			},
			{
				name: "session",
				run: func() error {
					_, err := ws.SetThreadSession(ctx, "th-settings", "observed-session", false)
					return err
				},
				want: func(th core.Thread) bool { return th.SessionID == "observed-session" && !th.ForkPending },
			},
			{
				name: "handoff",
				run: func() error {
					_, err := ws.SetThreadHandoff(ctx, "th-settings", threadHandoff{Source: "observed-source", Goal: "Observed goal"})
					return err
				},
				want: func(th core.Thread) bool {
					return th.HandoffSource == "observed-source" && th.HandoffGoal == "Observed goal"
				},
			},
			{
				name: "goal",
				run: func() error {
					_, err := ws.SetThreadGoal(ctx, "th-settings", &config.SavedGoal{Objective: "Observed goal", Status: "active"})
					return err
				},
				want: func(th core.Thread) bool { return th.Goal != nil && th.Goal.Objective == "Observed goal" },
			},
			{
				name: "unread",
				run: func() error {
					_, err := ws.SetThreadUnread(ctx, "th-settings", false)
					return err
				},
				want: func(th core.Thread) bool { return !th.Unread },
			},
			{
				name: "pin",
				run: func() error {
					_, err := ws.SetThreadPinned(ctx, "th-settings", false)
					return err
				},
				want: func(th core.Thread) bool { return !th.Pinned },
			},
		} {
			t.Run("commit-then-publish-"+tc.name, func(t *testing.T) {
				var observed bool
				f.setObserver(func(ev core.Event) {
					if ev.Kind != "thread.updated" || observed {
						return
					}
					observed = true
					th, err := ws.ThreadByID("th-settings")
					if err != nil {
						t.Errorf("observer read: %v", err)
						return
					}
					if !tc.want(th) {
						t.Errorf("observer saw uncommitted state: %+v", th)
					}
				})
				err := tc.run()
				f.setObserver(nil)
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				if th, err := ws.ThreadByID("th-settings"); err != nil || !tc.want(th) {
					t.Fatalf("%s pull = %+v, %v", tc.name, th, err)
				}
			})
		}

		// Missing threads reject every semantic settings mutation without
		// publishing events or changing revisions/state.
		beforeErrThread, err := ws.ThreadByID("th-settings")
		if err != nil {
			t.Fatalf("pull before missing-thread errors: %v", err)
		}
		beforeErrRev := ws.ThreadRevision("th-settings")
		beforeErrIndexRev := ws.IndexRevision()
		var errorEvents int
		observed := f.setObserver(func(core.Event) { errorEvents++ })
		for _, tc := range []struct {
			name string
			run  func() error
		}{
			{"RenameThread", func() error { _, err := ws.RenameThread(ctx, "missing", "x"); return err }},
			{"SetThreadGeneratedTitle", func() error {
				_, err := ws.SetThreadGeneratedTitle(ctx, "missing", "x")
				return err
			}},
			{"SetThreadModel", func() error {
				_, err := ws.SetThreadModel(ctx, "missing", threadModelSelection{ModelID: "x"})
				return err
			}},
			{"SetThreadServiceTier", func() error {
				_, err := ws.SetThreadServiceTier(ctx, "missing", "fast")
				return err
			}},
			{"SetThreadContextWindow", func() error {
				_, err := ws.SetThreadContextWindow(ctx, "missing", "200000")
				return err
			}},
			{"SetThreadPermission", func() error {
				_, err := ws.SetThreadPermission(ctx, "missing", "ask")
				return err
			}},
			{"SetThreadSession", func() error {
				_, err := ws.SetThreadSession(ctx, "missing", "session", false)
				return err
			}},
			{"SetThreadHandoff", func() error {
				_, err := ws.SetThreadHandoff(ctx, "missing", threadHandoff{Source: "src"})
				return err
			}},
			{"SetThreadGoal", func() error {
				_, err := ws.SetThreadGoal(ctx, "missing", nil)
				return err
			}},
			{"SetThreadUnread", func() error { _, err := ws.SetThreadUnread(ctx, "missing", true); return err }},
			{"SetThreadPinned", func() error { _, err := ws.SetThreadPinned(ctx, "missing", true); return err }},
			{"ApplyThreadSessionConfig", func() error {
				_, err := ws.ApplyThreadSessionConfig(ctx, "missing", agent.SessionConfig{})
				return err
			}},
		} {
			if err := tc.run(); !errors.Is(err, core.ErrThreadNotFound) {
				t.Fatalf("%s missing thread error = %v", tc.name, err)
			}
		}
		f.setObserver(nil)
		if observed && errorEvents != 0 {
			t.Fatalf("failed semantic mutations published %d events", errorEvents)
		}
		if ws.ThreadRevision("th-settings") != beforeErrRev || ws.IndexRevision() != beforeErrIndexRev {
			t.Fatal("failed semantic mutations changed revisions")
		}
		afterErrThread, err := ws.ThreadByID("th-settings")
		if err != nil {
			t.Fatalf("pull after missing-thread errors: %v", err)
		}
		requireThreadCanonicalUnchanged(t, "thread after missing-thread errors", beforeErrThread, afterErrThread)
	})
}

func TestWorkspaceAdapterContractDeletionAndSidecarPruning(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()

		if _, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-a", Name: "acme/a", Path: filepath.Join(t.TempDir(), "a"), BaseBranch: "main"}); err != nil {
			t.Fatalf("UpsertRepo A: %v", err)
		}
		if _, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-b", Name: "acme/b", Path: filepath.Join(t.TempDir(), "b"), BaseBranch: "main"}); err != nil {
			t.Fatalf("UpsertRepo B: %v", err)
		}
		if _, err := ws.RegisterThread(ctx, core.Thread{
			ID: "th-a", RepoID: "repo-a", RepoName: "acme/a", Title: "Thread A", Status: "ready",
			Messages: []core.Message{
				{ID: "msg-a1", Role: "user", Text: "first"},
				{ID: "msg-a2", Role: "assistant", Text: "second"},
			},
		}); err != nil {
			t.Fatalf("RegisterThread A: %v", err)
		}
		if _, err := ws.RegisterThread(ctx, core.Thread{
			ID: "th-b", RepoID: "repo-a", RepoName: "acme/a", Title: "Thread B", Status: "ready",
			Messages: []core.Message{{ID: "msg-b1", Role: "user", Text: "b prompt"}},
		}); err != nil {
			t.Fatalf("RegisterThread B: %v", err)
		}
		requireStringSlice(t, "thread index before deletion", ws.ThreadIDs(), []string{"th-b", "th-a"})

		store := newSidecarStore()
		store.repo("repo-a")
		store.repo("repo-b")
		store.thread("th-a").ManualUnread = true
		store.thread("th-b")
		store.message("th-a", "msg-a1").ComposerDraft = "keep draft"
		store.message("th-a", "msg-gone").ComposerDraft = "prune orphan message"
		store.message("th-b", "msg-b1").ComposerDraft = "prune with thread"

		// Transcript replacement signals message-sidecar pruning through
		// reconcile while preserving surviving drafts and thread sidecars.
		indexBeforeTranscript := ws.IndexRevision()
		revA := ws.ThreadRevision("th-a")
		if err := ws.ReplaceThreadTranscript("th-a", []core.Message{{ID: "msg-a1", Role: "user", Text: "first"}}); err != nil {
			t.Fatalf("ReplaceThreadTranscript th-a: %v", err)
		}
		if ws.ThreadRevision("th-a") <= revA {
			t.Fatal("thread revision did not increase after transcript replacement")
		}
		if ws.IndexRevision() != indexBeforeTranscript {
			t.Fatal("index revision changed after transcript replacement")
		}
		result := store.reconcile(ws)
		if len(result.Threads) != 0 || len(result.Repos) != 0 {
			t.Fatalf("transcript edit reconcile result = %+v", result)
		}
		if _, ok := store.messages["th-a"]["msg-gone"]; ok {
			t.Fatal("orphaned message sidecar was not pruned")
		}
		if got := store.message("th-a", "msg-a1").ComposerDraft; got != "keep draft" {
			t.Fatalf("surviving message sidecar draft = %q", got)
		}
		if !store.thread("th-a").ManualUnread {
			t.Fatal("surviving thread sidecar lost state")
		}
		if _, ok := store.messages["th-b"]["msg-b1"]; !ok {
			t.Fatal("unrelated message sidecar was pruned")
		}

		// Thread deletion bumps the index and deleted entity revisions, removes
		// the ID from the ordered index, and produces a Sidecar pruning signal.
		indexBeforeThreadDelete := ws.IndexRevision()
		revB := ws.ThreadRevision("th-b")
		var deleteEventSeen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "workspace.updated" {
				return
			}
			deleteEventSeen = true
			if _, err := ws.ThreadByID("th-b"); !errors.Is(err, core.ErrThreadNotFound) {
				t.Errorf("observer saw deleted thread before commit: %v", err)
			}
			if slices.Contains(ws.ThreadIDs(), "th-b") {
				t.Errorf("observer saw deleted thread in index: %v", ws.ThreadIDs())
			}
			if ws.IndexRevision() == indexBeforeThreadDelete {
				t.Errorf("observer saw stale index revision after thread delete")
			}
			if ws.ThreadRevision("th-b") <= revB {
				t.Errorf("observer saw stale deleted thread revision")
			}
		})
		if err := ws.DeleteThread(ctx, "th-b", false, false); err != nil {
			t.Fatalf("DeleteThread th-b: %v", err)
		}
		if observed && !deleteEventSeen {
			t.Fatal("workspace.updated was not observed for DeleteThread")
		}
		f.setObserver(nil)
		if ws.IndexRevision() == indexBeforeThreadDelete {
			t.Fatal("index revision did not change after thread deletion")
		}
		if ws.ThreadRevision("th-b") <= revB {
			t.Fatal("deleted thread revision did not increase")
		}
		requireStringSlice(t, "thread index after deletion", ws.ThreadIDs(), []string{"th-a"})
		if _, err := ws.ThreadByID("th-b"); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("deleted thread still readable: %v", err)
		}
		result = store.reconcile(ws)
		requireStringSlice(t, "reconcile pruned threads", result.Threads, []string{"th-b"})
		if len(result.Repos) != 0 {
			t.Fatalf("reconcile unexpectedly pruned repos: %v", result.Repos)
		}
		if _, ok := store.threads["th-b"]; ok {
			t.Fatal("deleted thread sidecar was not pruned")
		}
		if _, ok := store.messages["th-b"]; ok {
			t.Fatal("deleted thread message sidecars were not pruned")
		}
		if !store.thread("th-a").ManualUnread {
			t.Fatal("surviving thread sidecar lost state after sibling deletion")
		}
		if got := store.message("th-a", "msg-a1").ComposerDraft; got != "keep draft" {
			t.Fatalf("surviving message sidecar draft after deletion = %q", got)
		}
		if got := fallbackSelection("th-b", ws.ThreadIDs()); got != "th-a" {
			t.Fatalf("selection fallback after thread deletion = %q", got)
		}

		// Repository removal bumps the index revision and produces a repo
		// Sidecar pruning signal without disturbing surviving sidecars.
		indexBeforeRepoDelete := ws.IndexRevision()
		var repoRemovedSeen bool
		observedRepoRemoved := f.setObserver(func(ev core.Event) {
			if ev.Kind != "repo.removed" {
				return
			}
			repoRemovedSeen = true
			if slices.Contains(workspaceRepoIDs(ws.Repos()), "repo-b") {
				t.Errorf("observer saw repo.removed before repo removal committed")
			}
			if ws.IndexRevision() == indexBeforeRepoDelete {
				t.Errorf("observer saw stale index revision after repo removal")
			}
		})
		if err := ws.RemoveRepo(ctx, "repo-b"); err != nil {
			t.Fatalf("RemoveRepo repo-b: %v", err)
		}
		if observedRepoRemoved && !repoRemovedSeen {
			t.Fatal("repo.removed was not observed for RemoveRepo")
		}
		f.setObserver(nil)
		if ws.IndexRevision() == indexBeforeRepoDelete {
			t.Fatal("index revision did not change after repo removal")
		}
		requireStringSlice(t, "repo index after removal", workspaceRepoIDs(ws.Repos()), []string{"repo-a"})
		result = store.reconcile(ws)
		requireStringSlice(t, "reconcile pruned repos", result.Repos, []string{"repo-b"})
		if len(result.Threads) != 0 {
			t.Fatalf("reconcile unexpectedly pruned threads: %v", result.Threads)
		}
		if _, ok := store.repos["repo-b"]; ok {
			t.Fatal("removed repo sidecar was not pruned")
		}
		if _, ok := store.repos["repo-a"]; !ok {
			t.Fatal("surviving repo sidecar was pruned")
		}
		if !store.thread("th-a").ManualUnread {
			t.Fatal("surviving thread sidecar lost state after repo removal")
		}
		if got := store.message("th-a", "msg-a1").ComposerDraft; got != "keep draft" {
			t.Fatalf("surviving message sidecar draft after repo removal = %q", got)
		}
	})
}

func TestWorkspaceAdapterContractDemoFixturesStayOutOfEngineStatePersistenceSnapshotsAndRemoteSync(t *testing.T) {
	// Hide host CLIs so Engine snapshots never probe installed tools or WSL.
	t.Setenv("PATH", t.TempDir())
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	eng, err := core.NewEngine(core.Options{
		PrefsPath:             prefsPath,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		DisableDefaultRunner:  true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	demo := newDemoWorkspaceAdapter()
	demo.seedRepo(core.Repo{ID: "demo-repo", Name: "Demo Repo", Path: "/demo"})
	demo.seedThread(core.Thread{
		ID: "demo-thread", RepoID: "demo-repo", RepoName: "Demo Repo",
		Title: "Demo Thread", CustomTitle: "Demo Custom", Branch: "demo/branch", Status: "ready",
		Messages: []core.Message{{ID: "demo-msg", Role: "user", Text: "demo secret"}},
	})
	composite := newCompositeWorkspace(demo)
	composite.setEngine(eng)
	ctx := context.Background()

	realRepo, err := composite.UpsertRepo(ctx, core.Repo{
		ID: "real-repo", Name: "Real Repo", Path: filepath.Join(t.TempDir(), "real"), BaseBranch: "main",
	})
	if err != nil || realRepo.ID != "real-repo" {
		t.Fatalf("real UpsertRepo = %+v, %v", realRepo, err)
	}
	realThread, err := composite.RegisterThread(ctx, core.Thread{
		ID: "real-thread", RepoID: "real-repo", RepoName: "Real Repo",
		Title: "Real Thread", Branch: "real/branch", Status: "ready",
		Messages: []core.Message{{ID: "real-msg", Role: "user", Text: "real prompt"}},
	})
	if err != nil || realThread.ID != "real-thread" {
		t.Fatalf("real RegisterThread = %+v, %v", realThread, err)
	}

	// Composite reads merge Engine values first, then Demo Fixture values.
	requireStringSlice(t, "composite repo index", workspaceRepoIDs(composite.Repos()), []string{"real-repo", "demo-repo"})
	requireStringSlice(t, "composite thread index", composite.ThreadIDs(), []string{"real-thread", "demo-thread"})
	if !composite.ownsDemoRepo("demo-repo") || composite.ownsDemoRepo("real-repo") {
		t.Fatal("repo ownership routing is wrong")
	}
	if !composite.ownsDemoThread("demo-thread") || composite.ownsDemoThread("real-thread") {
		t.Fatal("thread ownership routing is wrong")
	}

	engineSeqBefore := eng.Bus().Seq()
	engineThreadRevBefore := eng.ThreadRevision("demo-thread")

	// Demo Fixture mutations must route to the Demo Fixture adapter only.
	renamed, err := composite.RenameThread(ctx, "demo-thread", "Demo Custom 2")
	if err != nil || renamed.ID != "demo-thread" || renamed.Title != "Demo Thread" || renamed.CustomTitle != "Demo Custom 2" {
		t.Fatalf("demo rename = %+v, %v", renamed, err)
	}
	model, err := composite.SetThreadModel(ctx, "demo-thread", threadModelSelection{
		ModelID: "demo-model", ModelLabel: "Demo Model", Effort: "low", ServiceTier: "standard",
	})
	if err != nil || model.ModelID != "demo-model" || model.Model != "Demo Model" {
		t.Fatalf("demo SetThreadModel = %+v, %v", model, err)
	}
	if _, err := composite.SetThreadUnread(ctx, "demo-thread", true); err != nil {
		t.Fatalf("demo SetThreadUnread: %v", err)
	}
	if _, err := composite.SetThreadPinned(ctx, "demo-thread", true); err != nil {
		t.Fatalf("demo SetThreadPinned: %v", err)
	}
	if _, err := composite.SetThreadPermission(ctx, "demo-thread", string(agent.ModePlan)); err != nil {
		t.Fatalf("demo SetThreadPermission: %v", err)
	}
	if _, err := composite.SetThreadSession(ctx, "demo-thread", "demo-session", true); err != nil {
		t.Fatalf("demo SetThreadSession: %v", err)
	}
	if _, err := composite.SetThreadGoal(ctx, "demo-thread", &config.SavedGoal{Objective: "Demo goal", Status: "active"}); err != nil {
		t.Fatalf("demo SetThreadGoal: %v", err)
	}
	if err := composite.ReplaceThreadTranscript("demo-thread", []core.Message{{ID: "demo-msg", Role: "user", Text: "demo edited"}}); err != nil {
		t.Fatalf("demo ReplaceThreadTranscript: %v", err)
	}
	if err := composite.ReplaceThreadQueue("demo-thread", []core.Message{{ID: "demo-q", Role: "user", Text: "demo queue"}}); err != nil {
		t.Fatalf("demo ReplaceThreadQueue: %v", err)
	}
	demoRepo, err := composite.UpsertRepo(ctx, core.Repo{ID: "demo-repo", Name: "Demo Repo Renamed", Path: "/demo"})
	if err != nil || demoRepo.Name != "Demo Repo Renamed" {
		t.Fatalf("demo UpsertRepo = %+v, %v", demoRepo, err)
	}
	gotDemo, err := composite.ThreadByID("demo-thread")
	if err != nil || gotDemo.CustomTitle != "Demo Custom 2" || gotDemo.ModelID != "demo-model" ||
		len(gotDemo.Messages) != 1 || gotDemo.Messages[0].Text != "demo edited" ||
		len(gotDemo.QueuedMessages) != 1 || gotDemo.QueuedMessages[0].ID != "demo-q" {
		t.Fatalf("demo thread through composite = %+v, %v", gotDemo, err)
	}

	demoTokens := []string{
		"demo-repo", "demo-thread", "demo-msg", "demo-q", "demo-model", "demo-session",
		"Demo Repo", "Demo Thread", "Demo Custom", "Demo Model", "Demo goal",
		"demo secret", "demo edited", "demo queue",
	}

	// Demo mutations never publish Engine invalidation events.
	if got := eng.Bus().Seq(); got != engineSeqBefore {
		t.Fatalf("demo mutations published Engine events: seq %d -> %d", engineSeqBefore, got)
	}
	if got := eng.ThreadRevision("demo-thread"); got != engineThreadRevBefore {
		t.Fatalf("demo mutation changed Engine thread revision: %d -> %d", engineThreadRevBefore, got)
	}

	// Demo values never enter Engine state or snapshots.
	engineSnapshot := eng.Snapshot()
	requireStringSlice(t, "engine snapshot repos", workspaceRepoIDs(engineSnapshot.Repos), []string{"real-repo"})
	engineThreadIDs := make([]string, len(engineSnapshot.Threads))
	for i, th := range engineSnapshot.Threads {
		engineThreadIDs[i] = th.ID
	}
	requireStringSlice(t, "engine snapshot threads", engineThreadIDs, []string{"real-thread"})
	if engineSnapshot.Threads[0].Title != "Real Thread" {
		t.Fatalf("engine snapshot thread = %+v", engineSnapshot.Threads[0])
	}
	rawSnapshot, err := json.Marshal(engineSnapshot)
	if err != nil {
		t.Fatalf("marshal engine snapshot: %v", err)
	}
	for _, token := range demoTokens {
		if strings.Contains(string(rawSnapshot), token) {
			t.Fatalf("demo value %q entered Engine snapshot: %s", token, rawSnapshot)
		}
	}
	if eng.HasRepo("demo-repo") || eng.HasThread("demo-thread") {
		t.Fatal("Engine reports ownership of Demo Fixture IDs")
	}
	if _, err := eng.ThreadByID("demo-thread"); !errors.Is(err, core.ErrThreadNotFound) {
		t.Fatalf("demo thread entered Engine: %v", err)
	}
	engineIndex := eng.WorkspaceIndex()
	requireStringSlice(t, "engine workspace index repos", engineIndex.RepoIDs, []string{"real-repo"})
	requireStringSlice(t, "engine workspace index threads", engineIndex.ThreadIDs, []string{"real-thread"})
	rawIndex, err := json.Marshal(engineIndex)
	if err != nil {
		t.Fatalf("marshal engine index: %v", err)
	}
	for _, token := range demoTokens {
		if strings.Contains(string(rawIndex), token) {
			t.Fatalf("demo value %q entered Engine workspace index: %s", token, rawIndex)
		}
	}

	// Demo values never enter persisted preferences or isolated transcript files.
	rawPrefs, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatalf("read persisted preferences: %v", err)
	}
	for _, token := range demoTokens {
		if strings.Contains(string(rawPrefs), token) {
			t.Fatalf("demo value %q leaked into persisted preferences: %s", token, rawPrefs)
		}
	}
	if config.HasThreadMessagesFile(prefsPath, "demo-thread") {
		t.Fatal("demo thread transcript file was persisted")
	}
	persisted, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("Load persisted preferences: %v", err)
	}
	if len(persisted.Repos) != 1 || persisted.Repos[0].ID != "real-repo" {
		t.Fatalf("persisted repos = %+v", persisted.Repos)
	}
	if len(persisted.Threads) != 1 || persisted.Threads[0].ID != "real-thread" {
		t.Fatalf("persisted threads = %+v", persisted.Threads)
	}

	// Demo values never enter remote sync snapshots or thread reads.
	auth, err := remote.NewAuthStore("")
	if err != nil {
		t.Fatalf("NewAuthStore: %v", err)
	}
	code := auth.CreatePairingCode(0)
	_, token, err := auth.ExchangePairingCode(code, "Synthetic Phone")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}
	server := remote.NewServer(eng, auth)

	snapReq := httptest.NewRequest(http.MethodGet, "/api/v1/snapshot", nil)
	snapReq.Header.Set("Authorization", "Bearer "+token)
	snapRec := httptest.NewRecorder()
	server.ServeHTTP(snapRec, snapReq)
	if snapRec.Code != http.StatusOK {
		t.Fatalf("remote snapshot status = %d, body = %s", snapRec.Code, snapRec.Body.String())
	}
	for _, token := range demoTokens {
		if strings.Contains(snapRec.Body.String(), token) {
			t.Fatalf("demo value %q entered remote snapshot: %s", token, snapRec.Body.String())
		}
	}
	var remoteSnapshot core.Snapshot
	if err := json.Unmarshal(snapRec.Body.Bytes(), &remoteSnapshot); err != nil {
		t.Fatalf("decode remote snapshot: %v", err)
	}
	requireStringSlice(t, "remote snapshot repos", workspaceRepoIDs(remoteSnapshot.Repos), []string{"real-repo"})
	remoteThreadIDs := make([]string, len(remoteSnapshot.Threads))
	for i, th := range remoteSnapshot.Threads {
		remoteThreadIDs[i] = th.ID
	}
	requireStringSlice(t, "remote snapshot threads", remoteThreadIDs, []string{"real-thread"})

	demoThreadReq := httptest.NewRequest(http.MethodGet, "/api/v1/threads/demo-thread", nil)
	demoThreadReq.Header.Set("Authorization", "Bearer "+token)
	demoThreadRec := httptest.NewRecorder()
	server.ServeHTTP(demoThreadRec, demoThreadReq)
	if demoThreadRec.Code != http.StatusNotFound {
		t.Fatalf("remote demo thread status = %d, body = %s", demoThreadRec.Code, demoThreadRec.Body.String())
	}

	// Removing a demo repo through the composite routes to the Demo Fixture
	// adapter and leaves Engine state untouched.
	if err := composite.RemoveRepo(ctx, "demo-repo"); err != nil {
		t.Fatalf("demo RemoveRepo: %v", err)
	}
	requireStringSlice(t, "composite thread index after demo removal", composite.ThreadIDs(), []string{"real-thread"})
	requireStringSlice(t, "engine repo index after demo removal", workspaceRepoIDs(eng.Repos()), []string{"real-repo"})
	requireStringSlice(t, "engine thread index after demo removal", eng.ThreadIDs(), []string{"real-thread"})
	if eng.Snapshot().Repos[0].ID != realRepo.ID || eng.Snapshot().Threads[0].ID != realThread.ID {
		t.Fatal("demo removal changed Engine state")
	}
}

func TestCompositeWorkspaceRoutesByIDOwnershipAndKeepsDemoLocal(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	eng, err := core.NewEngine(core.Options{
		PrefsPath:             prefsPath,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		DisableDefaultRunner:  true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	demo := newDemoWorkspaceAdapter()
	demo.seedRepo(core.Repo{ID: "demo-repo", Name: "Demo Repo", Path: "/demo"})
	demo.seedThread(core.Thread{ID: "demo-thread", RepoID: "demo-repo", Title: "Demo Thread", Status: "ready"})
	composite := newCompositeWorkspace(demo)
	composite.setEngine(eng)
	ctx := context.Background()

	realRepo, err := composite.UpsertRepo(ctx, core.Repo{ID: "real-repo", Name: "Real Repo", Path: filepath.Join(t.TempDir(), "real"), BaseBranch: "main"})
	if err != nil || realRepo.ID != "real-repo" {
		t.Fatalf("real UpsertRepo = %+v, %v", realRepo, err)
	}
	demoRepo, err := composite.UpsertRepo(ctx, core.Repo{ID: "demo-repo", Name: "Demo Renamed", Path: "/demo"})
	if err != nil || demoRepo.Name != "Demo Renamed" {
		t.Fatalf("demo UpsertRepo = %+v, %v", demoRepo, err)
	}
	if _, err := composite.RegisterThread(ctx, core.Thread{ID: "real-thread", RepoID: "real-repo", Title: "Real Thread", Status: "ready"}); err != nil {
		t.Fatalf("real RegisterThread: %v", err)
	}
	if _, err := composite.ThreadByID("demo-thread"); err != nil {
		t.Fatalf("demo thread not readable through composite: %v", err)
	}
	if _, err := composite.RenameThread(ctx, "demo-thread", "Demo Custom"); err != nil {
		t.Fatalf("demo rename: %v", err)
	}
	if renamed, err := composite.RenameRepo(ctx, "demo-repo", "Demo Renamed"); err != nil || renamed.Name != "Demo Renamed" {
		t.Fatalf("demo repo rename = %+v, %v", renamed, err)
	}
	if renamed, err := composite.RenameRepo(ctx, "real-repo", "Real Renamed"); err != nil || renamed.Name != "Real Renamed" {
		t.Fatalf("real repo rename = %+v, %v", renamed, err)
	}
	if err := composite.ReorderRepo(ctx, "real-repo", 0); err != nil {
		t.Fatalf("real repo reorder: %v", err)
	}
	if err := composite.ReorderRepo(ctx, "demo-repo", 0); err != nil {
		t.Fatalf("demo repo reorder: %v", err)
	}
	if _, err := composite.RenameThread(ctx, "real-thread", "Real Custom"); err != nil {
		t.Fatalf("real rename: %v", err)
	}

	// Composite order is canonical Engine order followed by Demo Fixtures.
	repos := composite.Repos()
	if len(repos) != 2 || repos[0].ID != "real-repo" || repos[1].ID != "demo-repo" {
		t.Fatalf("composite repos = %+v", repos)
	}
	if repos[0].Name != "Real Renamed" || repos[1].Name != "Demo Renamed" {
		t.Fatalf("composite repo names = %+v", repos)
	}
	ids := composite.ThreadIDs()
	if len(ids) != 2 || ids[0] != "real-thread" || ids[1] != "demo-thread" {
		t.Fatalf("composite thread ids = %v", ids)
	}
	if !composite.ownsDemoRepo("demo-repo") || composite.ownsDemoRepo("real-repo") {
		t.Fatal("repo ownership routing is wrong")
	}
	if !composite.ownsDemoThread("demo-thread") || composite.ownsDemoThread("real-thread") {
		t.Fatal("thread ownership routing is wrong")
	}

	// Demo values never entered the Engine or persisted workspace state.
	if _, err := eng.ThreadByID("demo-thread"); !errors.Is(err, core.ErrThreadNotFound) {
		t.Fatalf("demo thread entered Engine: %v", err)
	}
	for _, repo := range eng.Repos() {
		if repo.ID == "demo-repo" || repo.Name == "Demo Renamed" {
			t.Fatalf("demo repo entered Engine: %+v", repo)
		}
	}
	raw, err := os.ReadFile(prefsPath)
	if err == nil {
		text := string(raw)
		if strings.Contains(text, "demo-thread") || strings.Contains(text, "demo-repo") || strings.Contains(text, "Demo Renamed") {
			t.Fatalf("demo fixture leaked into persisted preferences: %s", text)
		}
	}

	// Removing a demo repo routes to the demo adapter and leaves Engine state intact.
	if err := composite.RemoveRepo(ctx, "demo-repo"); err != nil {
		t.Fatalf("demo RemoveRepo: %v", err)
	}
	if ids := composite.ThreadIDs(); len(ids) != 1 || ids[0] != "real-thread" {
		t.Fatalf("composite thread ids after demo removal = %v", ids)
	}
	if len(eng.Repos()) != 1 || eng.Repos()[0].ID != "real-repo" {
		t.Fatalf("real engine repo changed after demo removal: %+v", eng.Repos())
	}
}

func TestCompositeWorkspaceRoutesNewIDsToDemoWhenEngineUnavailable(t *testing.T) {
	composite := newCompositeWorkspace(newDemoWorkspaceAdapter())
	ctx := context.Background()
	repo, err := composite.UpsertRepo(ctx, core.Repo{ID: "demo-new-repo", Name: "New Demo", Path: "/demo"})
	if err != nil || repo.ID != "demo-new-repo" {
		t.Fatalf("demo UpsertRepo = %+v, %v", repo, err)
	}
	th, err := composite.RegisterThread(ctx, core.Thread{ID: "demo-new-thread", RepoID: repo.ID, Title: "New Demo Thread", Status: "ready"})
	if err != nil || th.ID != "demo-new-thread" {
		t.Fatalf("demo RegisterThread = %+v, %v", th, err)
	}
	if !composite.ownsDemoRepo(repo.ID) || !composite.ownsDemoThread(th.ID) {
		t.Fatal("new demo IDs did not route to the Demo Fixture adapter")
	}
	if _, err := composite.ThreadByID(th.ID); err != nil {
		t.Fatalf("new demo thread not readable: %v", err)
	}
}

func TestSidecarStorePrunesVanishedWorkspaceIDs(t *testing.T) {
	demo := newDemoWorkspaceAdapter()
	demo.seedRepo(core.Repo{ID: "repo-1", Name: "One"})
	demo.seedRepo(core.Repo{ID: "repo-2", Name: "Two"})
	demo.seedThread(core.Thread{ID: "th-1", RepoID: "repo-1", Title: "One", Status: "ready"})
	demo.seedThread(core.Thread{ID: "th-2", RepoID: "repo-2", Title: "Two", Status: "ready"})
	store := newSidecarStore()
	store.repo("repo-1")
	store.repo("repo-2")
	store.thread("th-1").ManualUnread = true
	store.thread("th-2")
	store.message("th-1", "msg-1").ComposerDraft = "keep me"
	store.message("th-1", "msg-gone").ComposerDraft = "prune me"
	store.message("th-2", "msg-2").ComposerDraft = "prune with thread"

	if err := demo.DeleteThread(context.Background(), "th-2", false, false); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	if err := demo.RemoveRepo(context.Background(), "repo-2"); err != nil {
		t.Fatalf("RemoveRepo: %v", err)
	}
	if err := demo.ReplaceThreadTranscript("th-1", []core.Message{{ID: "msg-1", Role: "assistant"}}); err != nil {
		t.Fatalf("ReplaceThreadTranscript: %v", err)
	}
	result := store.reconcile(demo)
	if len(result.Threads) != 1 || result.Threads[0] != "th-2" {
		t.Fatalf("pruned threads = %v", result.Threads)
	}
	if len(result.Repos) != 1 || result.Repos[0] != "repo-2" {
		t.Fatalf("pruned repos = %v", result.Repos)
	}
	repos, threads, messages := store.len()
	if repos != 1 || threads != 1 || messages != 1 {
		t.Fatalf("sidecar counts = repos %d threads %d messages %d", repos, threads, messages)
	}
	if store.thread("th-1").ManualUnread != true {
		t.Fatal("surviving thread sidecar lost state")
	}
	if got := store.message("th-1", "msg-1").ComposerDraft; got != "keep me" {
		t.Fatalf("surviving message sidecar draft = %q", got)
	}
	if got := fallbackSelection("th-2", []string{"th-1", "th-3"}); got != "th-1" {
		t.Fatalf("selection fallback = %q", got)
	}
}
