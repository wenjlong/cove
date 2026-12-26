package coveui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"cove/internal/config"
	"cove/internal/core"
)

func seedMetadataContractThread(t *testing.T, f *workspaceContractFixture) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.ws.UpsertRepo(ctx, core.Repo{
		ID: "repo-meta", Name: "acme/meta", Path: filepath.Join(t.TempDir(), "meta"), BaseBranch: "main",
	}); err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	if _, err := f.ws.RegisterThread(ctx, core.Thread{
		ID: "th-meta", RepoID: "repo-meta", RepoName: "acme/meta", Title: "Meta thread",
		Branch: "feat/meta", Status: "ready",
		Messages: []core.Message{
			{ID: "msg-meta-user", Role: "user", Text: "first"},
			{ID: "msg-meta-reply", Role: "assistant", Text: "second"},
		},
	}); err != nil {
		t.Fatalf("RegisterThread: %v", err)
	}
}

func TestWorkspaceAdapterContractPRDiscoveryMetadata(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		seedMetadataContractThread(t, f)
		ws := f.ws
		ctx := context.Background()

		before := ws.ThreadRevision("th-meta")
		var seen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || seen {
				return
			}
			committed, err := ws.ThreadByID("th-meta")
			if err != nil {
				t.Errorf("observer read failed: %v", err)
				return
			}
			if committed.Branch != "feat/discovered" {
				t.Errorf("observer saw uncommitted branch: %+v", committed)
			}
			if ws.ThreadRevision("th-meta") <= before {
				t.Errorf("observer saw stale revision")
			}
			seen = true
		})
		branchThread, err := ws.SetThreadBranch(ctx, "th-meta", "  feat/discovered  ")
		if err != nil || branchThread.Branch != "feat/discovered" {
			t.Fatalf("SetThreadBranch = %+v, %v", branchThread, err)
		}
		if observed && !seen {
			t.Fatal("SetThreadBranch did not publish thread.updated")
		}
		f.setObserver(nil)
		if ws.ThreadRevision("th-meta") <= before {
			t.Fatal("SetThreadBranch did not advance revision")
		}
		if pulled, err := ws.ThreadByID("th-meta"); err != nil || pulled.Branch != "feat/discovered" {
			t.Fatalf("pull after SetThreadBranch = %+v, %v", pulled, err)
		}
		if _, err := ws.SetThreadBranch(ctx, "missing", "feat/x"); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SetThreadBranch missing error = %v", err)
		}

		before = ws.ThreadRevision("th-meta")
		seen = false
		observed = f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || seen {
				return
			}
			committed, err := ws.ThreadByID("th-meta")
			if err != nil || committed.PRURL != "https://github.com/acme/meta/pull/42" || committed.PRNumber != "#42" {
				t.Errorf("observer saw uncommitted PR metadata: %+v, %v", committed, err)
			}
			seen = true
		})
		prThread, err := ws.SetThreadPullRequest(ctx, "th-meta", " https://github.com/acme/meta/pull/42 ", " #42 ")
		if err != nil || prThread.PRURL != "https://github.com/acme/meta/pull/42" || prThread.PRNumber != "#42" {
			t.Fatalf("SetThreadPullRequest = %+v, %v", prThread, err)
		}
		if observed && !seen {
			t.Fatal("SetThreadPullRequest did not publish thread.updated")
		}
		f.setObserver(nil)
		if ws.ThreadRevision("th-meta") <= before {
			t.Fatal("SetThreadPullRequest did not advance revision")
		}
		if pulled, err := ws.ThreadByID("th-meta"); err != nil || pulled.PRURL != "https://github.com/acme/meta/pull/42" || pulled.PRNumber != "#42" {
			t.Fatalf("pull after SetThreadPullRequest = %+v, %v", pulled, err)
		}
		cleared, err := ws.SetThreadPullRequest(ctx, "th-meta", "", "")
		if err != nil || cleared.PRURL != "" || cleared.PRNumber != "" {
			t.Fatalf("clear SetThreadPullRequest = %+v, %v", cleared, err)
		}
		if _, err := ws.SetThreadPullRequest(ctx, "th-meta", "https://github.com/acme/meta/pull/42", ""); err == nil {
			t.Fatal("partial PR metadata unexpectedly succeeded")
		}
		if _, err := ws.SetThreadPullRequest(ctx, "missing", "", ""); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SetThreadPullRequest missing error = %v", err)
		}
	})
}

func TestWorkspaceAdapterContractReviewNotesPersistenceAndErrors(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		seedMetadataContractThread(t, f)
		ws := f.ws
		ctx := context.Background()
		before := ws.ThreadRevision("th-meta")
		note := config.SavedReviewNote{
			ID: "rn-1", Text: "  Check this line  ",
			Anchor: config.SavedReviewAnchor{Path: " pkg/a.go ", Start: 1, End: 2, Context: []string{"a", "b"}},
		}
		var seen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || seen {
				return
			}
			committed, err := ws.ThreadByID("th-meta")
			if err != nil || len(committed.ReviewNotes) != 1 || committed.ReviewNotes[0].Text != "Check this line" {
				t.Errorf("observer saw uncommitted review notes: %+v, %v", committed, err)
			}
			seen = true
		})
		updated, err := ws.SetThreadReviewNotes(ctx, "th-meta", []config.SavedReviewNote{note})
		if err != nil || len(updated.ReviewNotes) != 1 || updated.ReviewNotes[0].Text != "Check this line" ||
			updated.ReviewNotes[0].Anchor.Path != "pkg/a.go" {
			t.Fatalf("SetThreadReviewNotes = %+v, %v", updated, err)
		}
		if observed && !seen {
			t.Fatal("SetThreadReviewNotes did not publish thread.updated")
		}
		f.setObserver(nil)
		if ws.ThreadRevision("th-meta") <= before {
			t.Fatal("SetThreadReviewNotes did not advance revision")
		}
		note.Anchor.Context[0] = "mutated input"
		updated.ReviewNotes[0].Anchor.Context[1] = "mutated return"
		pulled, err := ws.ThreadByID("th-meta")
		if err != nil || len(pulled.ReviewNotes) != 1 || pulled.ReviewNotes[0].Anchor.Context[0] != "a" || pulled.ReviewNotes[0].Anchor.Context[1] != "b" {
			t.Fatalf("review notes aliased caller state: %+v, %v", pulled.ReviewNotes, err)
		}
		resolvedNote := pulled.ReviewNotes[0]
		resolvedNote.Resolved = true
		if got, err := ws.SetThreadReviewNotes(ctx, "th-meta", []config.SavedReviewNote{resolvedNote}); err != nil || !got.ReviewNotes[0].Resolved {
			t.Fatalf("resolve review note = %+v, %v", got, err)
		}
		if got, err := ws.SetThreadReviewNotes(ctx, "th-meta", nil); err != nil || len(got.ReviewNotes) != 0 {
			t.Fatalf("clear review notes = %+v, %v", got, err)
		}
		if f.prefsPath != "" {
			persisted, err := config.Load(f.prefsPath)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			if len(persisted.Threads) != 1 || len(persisted.Threads[0].ReviewNotes) != 0 {
				t.Fatalf("persisted cleared review notes = %+v", persisted.Threads)
			}
			if _, err := ws.SetThreadReviewNotes(ctx, "th-meta", []config.SavedReviewNote{resolvedNote}); err != nil {
				t.Fatalf("persist review note: %v", err)
			}
			persisted, err = config.Load(f.prefsPath)
			if err != nil || len(persisted.Threads) != 1 || len(persisted.Threads[0].ReviewNotes) != 1 || !persisted.Threads[0].ReviewNotes[0].Resolved {
				t.Fatalf("persisted review notes = %+v, %v", persisted.Threads, err)
			}
		}

		beforeErrRev := ws.ThreadRevision("th-meta")
		beforeErrThread, _ := ws.ThreadByID("th-meta")
		var errorEvents int
		f.setObserver(func(core.Event) { errorEvents++ })
		for _, tc := range []struct {
			name  string
			notes []config.SavedReviewNote
		}{
			{"missing id", []config.SavedReviewNote{{Text: "hello"}}},
			{"empty text", []config.SavedReviewNote{{ID: "rn", Text: "   "}}},
			{"duplicate id", []config.SavedReviewNote{{ID: "rn", Text: "a"}, {ID: "rn", Text: "b"}}},
		} {
			if _, err := ws.SetThreadReviewNotes(ctx, "th-meta", tc.notes); err == nil {
				t.Fatalf("%s unexpectedly succeeded", tc.name)
			}
		}
		if _, err := ws.SetThreadReviewNotes(ctx, "missing", []config.SavedReviewNote{{ID: "rn", Text: "hello"}}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("missing thread review note error = %v", err)
		}
		f.setObserver(nil)
		if errorEvents != 0 {
			t.Fatalf("failed review note mutations published %d events", errorEvents)
		}
		if ws.ThreadRevision("th-meta") != beforeErrRev {
			t.Fatal("failed review note mutations changed revision")
		}
		afterErr, _ := ws.ThreadByID("th-meta")
		if len(afterErr.ReviewNotes) != len(beforeErrThread.ReviewNotes) {
			t.Fatalf("failed review note mutations changed committed notes: %+v", afterErr.ReviewNotes)
		}
	})
}

func TestWorkspaceAdapterContractThreadDiffMetadata(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		seedMetadataContractThread(t, f)
		ws := f.ws
		ctx := context.Background()
		before := ws.ThreadRevision("th-meta")
		diffs := []core.DiffFile{
			{
				ID: "a.go", Name: "a.go", Path: " a.go ", ChangeKind: "M", Added: 3, Deleted: 1,
				HunkHeader: "@@ -1,1 +1,3 @@", Lines: []core.DiffLine{{Kind: "addition", LineNumber: 1, Text: "x"}},
			},
			{Path: "b.go", ChangeKind: "A", Added: 2},
		}
		var seen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "diff.updated" || seen {
				return
			}
			committed, err := ws.ThreadByID("th-meta")
			if err != nil || len(committed.Diffs) != 2 || committed.Added != 5 || committed.Deleted != 1 {
				t.Errorf("observer saw uncommitted diffs: %+v, %v", committed, err)
			}
			seen = true
		})
		updated, err := ws.SetThreadDiffs(ctx, "th-meta", diffs)
		if err != nil || len(updated.Diffs) != 2 || updated.Diffs[0].Path != "a.go" || updated.Diffs[1].ID != "b.go" ||
			updated.Added != 5 || updated.Deleted != 1 {
			t.Fatalf("SetThreadDiffs = %+v, %v", updated, err)
		}
		if observed && !seen {
			t.Fatal("SetThreadDiffs did not publish diff.updated")
		}
		f.setObserver(nil)
		if ws.ThreadRevision("th-meta") <= before {
			t.Fatal("SetThreadDiffs did not advance revision")
		}
		diffs[0].Lines[0].Text = "mutated input"
		updated.Diffs[0].Lines[0].Text = "mutated return"
		pulled, err := ws.ThreadByID("th-meta")
		if err != nil || len(pulled.Diffs) != 2 || pulled.Diffs[0].Lines[0].Text != "x" {
			t.Fatalf("diffs aliased caller state: %+v, %v", pulled.Diffs, err)
		}
		if cleared, err := ws.SetThreadDiffs(ctx, "th-meta", nil); err != nil || len(cleared.Diffs) != 0 || cleared.Added != 0 || cleared.Deleted != 0 {
			t.Fatalf("clear SetThreadDiffs = %+v, %v", cleared, err)
		}
		if _, err := ws.SetThreadDiffs(ctx, "th-meta", []core.DiffFile{{Path: " "}}); err == nil {
			t.Fatal("empty diff path unexpectedly succeeded")
		}
		if _, err := ws.SetThreadDiffs(ctx, "missing", nil); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SetThreadDiffs missing error = %v", err)
		}
	})
}

func TestWorkspaceAdapterContractInlineDiffCardMetadata(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		seedMetadataContractThread(t, f)
		ws := f.ws
		ctx := context.Background()
		beforeThread := ws.ThreadRevision("th-meta")
		beforeUser := ws.MessageRevision("th-meta", "msg-meta-user")
		beforeReply := ws.MessageRevision("th-meta", "msg-meta-reply")
		files := []core.DiffFile{{
			Name: "a.go", Path: " a.go ", ChangeKind: "M", Added: 2, Deleted: 1,
			Lines: []core.DiffLine{{Kind: "addition", LineNumber: 1, Text: "hello"}},
		}}
		var seen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || seen {
				return
			}
			committed, err := ws.ThreadMessageByID("th-meta", "msg-meta-reply")
			if err != nil || len(committed.ChangedFiles) != 1 || committed.ChangedFiles[0].Path != "a.go" {
				t.Errorf("observer saw uncommitted inline diff card: %+v, %v", committed, err)
			}
			seen = true
		})
		updated, err := ws.SetMessageChangedFiles(ctx, "th-meta", "msg-meta-reply", files)
		if err != nil || len(updated.ChangedFiles) != 1 || updated.ChangedFiles[0].Path != "a.go" ||
			updated.ChangedFiles[0].ID != "a.go" || updated.ChangedFiles[0].Added != 2 {
			t.Fatalf("SetMessageChangedFiles = %+v, %v", updated, err)
		}
		if observed && !seen {
			t.Fatal("SetMessageChangedFiles did not publish thread.updated")
		}
		f.setObserver(nil)
		if ws.ThreadRevision("th-meta") <= beforeThread {
			t.Fatal("SetMessageChangedFiles did not advance thread revision")
		}
		if ws.MessageRevision("th-meta", "msg-meta-reply") <= beforeReply {
			t.Fatal("SetMessageChangedFiles did not advance message revision")
		}
		if ws.MessageRevision("th-meta", "msg-meta-user") != beforeUser {
			t.Fatal("SetMessageChangedFiles changed sibling message revision")
		}
		files[0].Lines[0].Text = "mutated input"
		updated.ChangedFiles[0].Lines[0].Text = "mutated return"
		pulled, err := ws.ThreadMessageByID("th-meta", "msg-meta-reply")
		if err != nil || pulled.ChangedFiles[0].Lines[0].Text != "hello" {
			t.Fatalf("changed files aliased caller state: %+v, %v", pulled.ChangedFiles, err)
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-meta")
			if err != nil || len(saved) != 2 || len(saved[1].ChangedFiles) != 1 || saved[1].ChangedFiles[0].Path != "a.go" {
				t.Fatalf("persisted changed files = %+v, %v", saved, err)
			}
		}
		if cleared, err := ws.SetMessageChangedFiles(ctx, "th-meta", "msg-meta-reply", nil); err != nil || len(cleared.ChangedFiles) != 0 {
			t.Fatalf("clear SetMessageChangedFiles = %+v, %v", cleared, err)
		}
		if _, err := ws.SetMessageChangedFiles(ctx, "th-meta", "msg-missing", nil); !errors.Is(err, core.ErrMessageNotFound) {
			t.Fatalf("SetMessageChangedFiles missing message error = %v", err)
		}
		if _, err := ws.SetMessageChangedFiles(ctx, "missing", "msg-meta-reply", nil); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SetMessageChangedFiles missing thread error = %v", err)
		}
		if _, err := ws.SetMessageChangedFiles(ctx, "th-meta", "msg-meta-reply", []core.DiffFile{{Path: ""}}); err == nil {
			t.Fatal("SetMessageChangedFiles with empty path unexpectedly succeeded")
		}
	})
}

func TestWorkspaceAdapterContractCIWatchAndResults(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		seedMetadataContractThread(t, f)
		ws := f.ws
		ctx := context.Background()
		beforeReply := ws.MessageRevision("th-meta", "msg-meta-reply")
		watch := config.SavedCI{Head: "abc123", Branch: "feat/meta", URL: "", Started: 10}
		var seen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || seen {
				return
			}
			committed, err := ws.ThreadMessageByID("th-meta", "msg-meta-reply")
			if err != nil || len(committed.CI) != 1 || committed.CI[0].Head != "abc123" {
				t.Errorf("observer saw uncommitted CI watch: %+v, %v", committed, err)
			}
			seen = true
		})
		updated, err := ws.RecordMessageCIWatch(ctx, "th-meta", "msg-meta-reply", watch)
		if err != nil || len(updated.CI) != 1 || updated.CI[0].Head != "abc123" || updated.CI[0].Branch != "feat/meta" {
			t.Fatalf("RecordMessageCIWatch = %+v, %v", updated, err)
		}
		if observed && !seen {
			t.Fatal("RecordMessageCIWatch did not publish thread.updated")
		}
		f.setObserver(nil)
		if ws.MessageRevision("th-meta", "msg-meta-reply") <= beforeReply {
			t.Fatal("RecordMessageCIWatch did not advance message revision")
		}
		// Duplicate watch is a canonical no-op.
		revDup := ws.MessageRevision("th-meta", "msg-meta-reply")
		dup, err := ws.RecordMessageCIWatch(ctx, "th-meta", "msg-meta-reply", watch)
		if err != nil || len(dup.CI) != 1 || ws.MessageRevision("th-meta", "msg-meta-reply") != revDup {
			t.Fatalf("duplicate RecordMessageCIWatch = %+v, %v", dup, err)
		}
		// A later resolved PR URL fills the existing pending watch instead of adding one.
		withURL := watch
		withURL.URL = "https://github.com/acme/meta/pull/42"
		merged, err := ws.RecordMessageCIWatch(ctx, "th-meta", "msg-meta-reply", withURL)
		if err != nil || len(merged.CI) != 1 || merged.CI[0].URL != withURL.URL {
			t.Fatalf("URL merge RecordMessageCIWatch = %+v, %v", merged, err)
		}
		nextWatch := watch
		nextWatch.Head = "def456"
		nextWatch.URL = withURL.URL
		if added, err := ws.RecordMessageCIWatch(ctx, "th-meta", "msg-meta-reply", nextWatch); err != nil || len(added.CI) != 2 {
			t.Fatalf("second RecordMessageCIWatch = %+v, %v", added, err)
		}
		if _, err := ws.RecordMessageCIWatch(ctx, "th-meta", "msg-meta-reply", config.SavedCI{Head: "  "}); err == nil {
			t.Fatal("empty CI head unexpectedly succeeded")
		}
		if _, err := ws.RecordMessageCIWatch(ctx, "th-meta", "msg-missing", watch); !errors.Is(err, core.ErrMessageNotFound) {
			t.Fatalf("RecordMessageCIWatch missing message error = %v", err)
		}
		if _, err := ws.RecordMessageCIWatch(ctx, "missing", "msg-meta-reply", watch); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("RecordMessageCIWatch missing thread error = %v", err)
		}

		// Canonical CI result transitions unread + result and persists.
		unread := false
		if _, err := ws.SetThreadUnread(ctx, "th-meta", unread); err != nil {
			t.Fatalf("SetThreadUnread false: %v", err)
		}
		resultWatch := config.SavedCI{Head: "abc123", Branch: "feat/meta", URL: withURL.URL}
		if _, err := ws.RecordMessageCIWatch(ctx, "th-meta", "msg-meta-reply", resultWatch); err != nil {
			t.Fatalf("prepare result watch: %v", err)
		}
		// Reset unread after the watch merge above (which may have touched revisions but not unread).
		if _, err := ws.SetThreadUnread(ctx, "th-meta", false); err != nil {
			t.Fatalf("reset unread: %v", err)
		}
		beforeResultRev := ws.MessageRevision("th-meta", "msg-meta-reply")
		seen = false
		observed = f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || seen {
				return
			}
			committed, err := ws.ThreadByID("th-meta")
			if err != nil || !committed.Unread {
				t.Errorf("observer saw uncommitted CI unread state: %+v, %v", committed, err)
			}
			msg, msgErr := ws.ThreadMessageByID("th-meta", "msg-meta-reply")
			if msgErr != nil || len(msg.CI) == 0 || msg.CI[0].Result != "passed" {
				t.Errorf("observer saw uncommitted CI result: %+v, %v", msg, msgErr)
			}
			seen = true
		})
		changed, err := ws.ApplyCIResult("th-meta", core.CIResult{
			URL: withURL.URL, Head: "abc123", Branch: "feat/meta", Result: "passed", HasPR: true,
		})
		if err != nil || !changed {
			t.Fatalf("ApplyCIResult = (%v, %v)", changed, err)
		}
		if observed && !seen {
			t.Fatal("ApplyCIResult did not publish thread.updated")
		}
		f.setObserver(nil)
		if ws.MessageRevision("th-meta", "msg-meta-reply") <= beforeResultRev {
			t.Fatal("ApplyCIResult did not advance message revision")
		}
		pulled, err := ws.ThreadByID("th-meta")
		if err != nil || !pulled.Unread || len(pulled.Messages) < 2 {
			t.Fatalf("pull after ApplyCIResult = %+v, %v", pulled, err)
		}
		var gotWatch *config.SavedCI
		for i := range pulled.Messages[1].CI {
			if pulled.Messages[1].CI[i].Head == "abc123" {
				gotWatch = &pulled.Messages[1].CI[i]
			}
		}
		if gotWatch == nil || gotWatch.Result != "passed" || gotWatch.URL != withURL.URL {
			t.Fatalf("CI result on canonical message = %+v", pulled.Messages[1].CI)
		}
		if f.prefsPath != "" {
			loaded, err := config.Load(f.prefsPath)
			if err != nil || len(loaded.Threads) != 1 || !loaded.Threads[0].Unread {
				t.Fatalf("persisted unread = %+v, %v", loaded.Threads, err)
			}
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-meta")
			if err != nil || len(saved) < 2 {
				t.Fatalf("persisted messages = %+v, %v", saved, err)
			}
			found := false
			for _, w := range saved[1].CI {
				if w.Head == "abc123" && w.Result == "passed" {
					found = true
				}
			}
			if !found {
				t.Fatalf("persisted CI result missing: %+v", saved[1].CI)
			}
		}
		repeat, err := ws.ApplyCIResult("th-meta", core.CIResult{
			URL: withURL.URL, Head: "abc123", Branch: "feat/meta", Result: "passed", HasPR: true,
		})
		if err != nil || repeat {
			t.Fatalf("repeated ApplyCIResult = (%v, %v), want no-op", repeat, err)
		}
		if _, err := ws.ApplyCIResult("missing", core.CIResult{Head: "abc123", Result: "passed"}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("ApplyCIResult missing thread error = %v", err)
		}
	})
}

func TestWorkspaceAdapterContractApprovalHistory(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		seedMetadataContractThread(t, f)
		ws := f.ws
		ctx := context.Background()
		beforeThread := ws.ThreadRevision("th-meta")
		beforeUser := ws.MessageRevision("th-meta", "msg-meta-user")
		beforeReply := ws.MessageRevision("th-meta", "msg-meta-reply")
		history := []config.SavedApproval{
			{ToolID: "tool-1", Headline: "Run checks", Decision: "approved"},
			{ToolID: "tool-2", Headline: "Delete file", Decision: "denied"},
		}
		var seen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || seen {
				return
			}
			committed, err := ws.ThreadMessageByID("th-meta", "msg-meta-reply")
			if err != nil || len(committed.Approvals) != 2 || committed.Approvals[0].Decision != "approved" {
				t.Errorf("observer saw uncommitted approvals: %+v, %v", committed, err)
			}
			seen = true
		})
		updated, err := ws.SetMessageApprovals(ctx, "th-meta", "msg-meta-reply", history)
		if err != nil || len(updated.Approvals) != 2 || updated.Approvals[1].Decision != "denied" {
			t.Fatalf("SetMessageApprovals = %+v, %v", updated, err)
		}
		if observed && !seen {
			t.Fatal("SetMessageApprovals did not publish thread.updated")
		}
		f.setObserver(nil)
		if ws.ThreadRevision("th-meta") <= beforeThread {
			t.Fatal("SetMessageApprovals did not advance thread revision")
		}
		if ws.MessageRevision("th-meta", "msg-meta-reply") <= beforeReply {
			t.Fatal("SetMessageApprovals did not advance message revision")
		}
		if ws.MessageRevision("th-meta", "msg-meta-user") != beforeUser {
			t.Fatal("SetMessageApprovals changed sibling message revision")
		}
		history[0].Headline = "mutated"
		updated.Approvals[1].Headline = "mutated"
		pulled, err := ws.ThreadMessageByID("th-meta", "msg-meta-reply")
		if err != nil || pulled.Approvals[0].Headline != "Run checks" || pulled.Approvals[1].Headline != "Delete file" {
			t.Fatalf("approvals aliased caller state: %+v, %v", pulled.Approvals, err)
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-meta")
			if err != nil || len(saved) < 2 || len(saved[1].Approvals) != 2 || saved[1].Approvals[0].Decision != "approved" {
				t.Fatalf("persisted approvals = %+v, %v", saved, err)
			}
		}
		if cleared, err := ws.SetMessageApprovals(ctx, "th-meta", "msg-meta-reply", nil); err != nil || len(cleared.Approvals) != 0 {
			t.Fatalf("clear SetMessageApprovals = %+v, %v", cleared, err)
		}
		var errorEvents int
		f.setObserver(func(core.Event) { errorEvents++ })
		if _, err := ws.SetMessageApprovals(ctx, "th-meta", "msg-meta-reply", []config.SavedApproval{{Headline: "x", Decision: "maybe"}}); err == nil {
			t.Fatal("invalid approval decision unexpectedly succeeded")
		}
		if _, err := ws.SetMessageApprovals(ctx, "th-meta", "msg-missing", nil); !errors.Is(err, core.ErrMessageNotFound) {
			t.Fatalf("SetMessageApprovals missing message error = %v", err)
		}
		if _, err := ws.SetMessageApprovals(ctx, "missing", "msg-meta-reply", nil); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SetMessageApprovals missing thread error = %v", err)
		}
		f.setObserver(nil)
		if errorEvents != 0 {
			t.Fatalf("failed approval mutations published %d events", errorEvents)
		}
	})
}

func TestWorkspaceAdapterContractMessageCreatedPRBadge(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		seedMetadataContractThread(t, f)
		ws := f.ws
		ctx := context.Background()
		beforeReply := ws.MessageRevision("th-meta", "msg-meta-reply")
		pr := &config.SavedPRBadge{Repo: "acme/meta", Number: "#42", Title: "Widget", URL: "https://github.com/acme/meta/pull/42"}
		var seen bool
		observed := f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || seen {
				return
			}
			committed, err := ws.ThreadMessageByID("th-meta", "msg-meta-reply")
			if err != nil || committed.CreatedPR == nil || committed.CreatedPR.Number != "#42" {
				t.Errorf("observer saw uncommitted PR badge: %+v, %v", committed, err)
			}
			seen = true
		})
		updated, err := ws.SetMessageCreatedPR(ctx, "th-meta", "msg-meta-reply", pr)
		if err != nil || updated.CreatedPR == nil || updated.CreatedPR.Number != "#42" || updated.CreatedPR.Title != "Widget" {
			t.Fatalf("SetMessageCreatedPR = %+v, %v", updated, err)
		}
		if observed && !seen {
			t.Fatal("SetMessageCreatedPR did not publish thread.updated")
		}
		f.setObserver(nil)
		if ws.MessageRevision("th-meta", "msg-meta-reply") <= beforeReply {
			t.Fatal("SetMessageCreatedPR did not advance message revision")
		}
		pr.URL = "mutated"
		pulled, err := ws.ThreadMessageByID("th-meta", "msg-meta-reply")
		if err != nil || pulled.CreatedPR.URL != "https://github.com/acme/meta/pull/42" {
			t.Fatalf("PR badge aliased caller state: %+v, %v", pulled.CreatedPR, err)
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-meta")
			if err != nil || len(saved) < 2 || saved[1].CreatedPR == nil || saved[1].CreatedPR.Number != "#42" {
				t.Fatalf("persisted PR badge = %+v, %v", saved, err)
			}
		}
		if cleared, err := ws.SetMessageCreatedPR(ctx, "th-meta", "msg-meta-reply", nil); err != nil || cleared.CreatedPR != nil {
			t.Fatalf("clear SetMessageCreatedPR = %+v, %v", cleared, err)
		}
		if _, err := ws.SetMessageCreatedPR(ctx, "th-meta", "msg-meta-reply", &config.SavedPRBadge{Number: "#42"}); err == nil {
			t.Fatal("invalid PR badge unexpectedly succeeded")
		}
		if _, err := ws.SetMessageCreatedPR(ctx, "th-meta", "msg-missing", pr); !errors.Is(err, core.ErrMessageNotFound) {
			t.Fatalf("SetMessageCreatedPR missing message error = %v", err)
		}
		if _, err := ws.SetMessageCreatedPR(ctx, "missing", "msg-meta-reply", pr); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SetMessageCreatedPR missing thread error = %v", err)
		}
	})
}

func TestCompositeWorkspaceRoutesMetadataOperationsByOwnership(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	eng := newWorkspaceContractEngineAt(t, prefsPath, nil)
	defer eng.Close()
	demo := newDemoWorkspaceAdapter()
	demo.seedRepo(core.Repo{ID: "demo-repo", Name: "Demo", Path: "/demo"})
	demo.seedThread(core.Thread{
		ID: "demo-th", RepoID: "demo-repo", RepoName: "Demo", Title: "Demo thread", Branch: "demo/branch", Status: "ready",
		Messages: []core.Message{{ID: "demo-msg", Role: "assistant", Text: "demo"}},
	})
	composite := newCompositeWorkspace(demo)
	composite.setEngine(eng)
	ctx := context.Background()
	if _, err := composite.UpsertRepo(ctx, core.Repo{ID: "real-repo", Name: "Real", Path: filepath.Join(t.TempDir(), "real"), BaseBranch: "main"}); err != nil {
		t.Fatalf("UpsertRepo real: %v", err)
	}
	if _, err := composite.RegisterThread(ctx, core.Thread{
		ID: "real-th", RepoID: "real-repo", RepoName: "Real", Title: "Real thread", Branch: "feat/real", Status: "ready",
		Messages: []core.Message{{ID: "real-msg", Role: "assistant", Text: "real"}},
	}); err != nil {
		t.Fatalf("RegisterThread real: %v", err)
	}
	seqBefore := eng.Bus().Seq()
	if _, err := composite.SetThreadBranch(ctx, "demo-th", "demo/next"); err != nil {
		t.Fatalf("demo SetThreadBranch: %v", err)
	}
	if _, err := composite.SetThreadPullRequest(ctx, "demo-th", "https://github.com/demo/repo/pull/1", "#1"); err != nil {
		t.Fatalf("demo SetThreadPullRequest: %v", err)
	}
	if _, err := composite.SetThreadReviewNotes(ctx, "demo-th", []config.SavedReviewNote{{ID: "rn-demo", Text: "demo note"}}); err != nil {
		t.Fatalf("demo SetThreadReviewNotes: %v", err)
	}
	if _, err := composite.SetThreadDiffs(ctx, "demo-th", []core.DiffFile{{Path: "demo.go", Name: "demo.go", ChangeKind: "M", Added: 1}}); err != nil {
		t.Fatalf("demo SetThreadDiffs: %v", err)
	}
	if _, err := composite.SetMessageChangedFiles(ctx, "demo-th", "demo-msg", []core.DiffFile{{Path: "demo.go", Added: 1}}); err != nil {
		t.Fatalf("demo SetMessageChangedFiles: %v", err)
	}
	if _, err := composite.RecordMessageCIWatch(ctx, "demo-th", "demo-msg", config.SavedCI{Head: "abc", Branch: "demo/next"}); err != nil {
		t.Fatalf("demo RecordMessageCIWatch: %v", err)
	}
	if _, err := composite.SetMessageCreatedPR(ctx, "demo-th", "demo-msg", &config.SavedPRBadge{Number: "#1", URL: "https://github.com/demo/repo/pull/1"}); err != nil {
		t.Fatalf("demo SetMessageCreatedPR: %v", err)
	}
	if _, err := composite.SetMessageApprovals(ctx, "demo-th", "demo-msg", []config.SavedApproval{{Headline: "demo", Decision: "approved"}}); err != nil {
		t.Fatalf("demo SetMessageApprovals: %v", err)
	}
	demoThread, err := composite.ThreadByID("demo-th")
	if err != nil || demoThread.Branch != "demo/next" || demoThread.PRNumber != "#1" || len(demoThread.ReviewNotes) != 1 || len(demoThread.Diffs) != 1 {
		t.Fatalf("demo canonical thread = %+v, %v", demoThread, err)
	}
	demoMsg, err := composite.ThreadMessageByID("demo-th", "demo-msg")
	if err != nil || len(demoMsg.ChangedFiles) != 1 || len(demoMsg.CI) != 1 || demoMsg.CreatedPR == nil || len(demoMsg.Approvals) != 1 {
		t.Fatalf("demo canonical message = %+v, %v", demoMsg, err)
	}
	if eng.Bus().Seq() != seqBefore {
		t.Fatal("demo metadata mutations published Engine events")
	}
	if eng.HasThread("demo-th") || eng.HasRepo("demo-repo") {
		t.Fatal("demo metadata entered Engine state")
	}
	if _, err := composite.SetThreadBranch(ctx, "real-th", "feat/next"); err != nil {
		t.Fatalf("real SetThreadBranch: %v", err)
	}
	if _, err := composite.SetThreadReviewNotes(ctx, "real-th", []config.SavedReviewNote{{ID: "rn-real", Text: "real note"}}); err != nil {
		t.Fatalf("real SetThreadReviewNotes: %v", err)
	}
	realThread, err := eng.WorkspaceThreadByID("real-th")
	if err != nil || realThread.Branch != "feat/next" || len(realThread.ReviewNotes) != 1 {
		t.Fatalf("real canonical thread = %+v, %v", realThread, err)
	}
	persisted, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if len(persisted.Threads) != 1 || persisted.Threads[0].ID != "real-th" {
		t.Fatalf("persisted threads = %+v", persisted.Threads)
	}
	if !slices.Equal([]string{persisted.Threads[0].ReviewNotes[0].ID}, []string{"rn-real"}) {
		t.Fatalf("persisted review notes = %+v", persisted.Threads[0].ReviewNotes)
	}
}

func TestWorkspaceAdapterContractWorktreeAndImportedDirMutations(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		seedMetadataContractThread(t, f)
		ws := f.ws
		ctx := context.Background()

		before := ws.ThreadRevision("th-meta")
		updated, err := ws.SetThreadWorktree(ctx, "th-meta", "  /tmp/checkout  ")
		if err != nil || updated.WorktreePath != "/tmp/checkout" {
			t.Fatalf("SetThreadWorktree = %+v, %v", updated, err)
		}
		if ws.ThreadRevision("th-meta") <= before {
			t.Fatal("SetThreadWorktree did not advance revision")
		}
		before = ws.ThreadRevision("th-meta")
		same, err := ws.SetThreadWorktree(ctx, "th-meta", "/tmp/checkout")
		if err != nil || same.WorktreePath != "/tmp/checkout" || ws.ThreadRevision("th-meta") != before {
			t.Fatalf("idempotent SetThreadWorktree = %+v, %v", same, err)
		}

		before = ws.ThreadRevision("th-meta")
		updated, err = ws.SetThreadImportedDir(ctx, "th-meta", "  /tmp/imported  ")
		if err != nil || updated.ImportedDir == nil || *updated.ImportedDir != "/tmp/imported" {
			t.Fatalf("SetThreadImportedDir = %+v, %v", updated, err)
		}
		if ws.ThreadRevision("th-meta") <= before {
			t.Fatal("SetThreadImportedDir did not advance revision")
		}
		cleared, err := ws.SetThreadImportedDir(ctx, "th-meta", "")
		if err != nil || cleared.ImportedDir != nil {
			t.Fatalf("clear SetThreadImportedDir = %+v, %v", cleared, err)
		}
		if _, err := ws.SetThreadWorktree(ctx, "missing", "/tmp/x"); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SetThreadWorktree missing error = %v", err)
		}
		if _, err := ws.SetThreadImportedDir(ctx, "missing", "/tmp/x"); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SetThreadImportedDir missing error = %v", err)
		}
	})
}
