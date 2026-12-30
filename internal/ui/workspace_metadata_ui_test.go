package coveui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"

	"github.com/egoist/mygo/ui/editor"
)

func seedMetadataUIWorkspace(t *testing.T, app *App, id, dir, branch, slug string) (core.Repo, core.Thread) {
	t.Helper()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-"+id, "Project "+id)
	repo, err := app.workspaceMutator().UpsertRepo(context.Background(), core.Repo{
		ID: repo.ID, Name: repo.Name, Path: dir, BaseBranch: "main",
		RemoteHost: "github.com", RemoteSlug: slug,
	})
	if err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	th := seedThreadWorkspaceThread(t, app, core.Thread{
		ID: id, RepoID: repo.ID, RepoName: repo.Name, Title: "PR metadata thread",
		Branch: branch, WorktreePath: dir, Workspace: "main", Status: "ready",
		Provider: "claude",
		Messages: []core.Message{{ID: "msg-" + id, Role: "assistant", Text: "Pushed changes"}},
	})
	app.renderReposFromWorkspace()
	app.selectThread(th.ID)
	return repo, th
}

func TestWorkspaceUIPRWatchDiscoveryCIAndReloadUseCanonicalMutations(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initSynthGitRepo(t, dir, "fix/widgets")
			head := runSyntheticGit(t, dir, "rev-parse", "HEAD")
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			repo, th := seedMetadataUIWorkspace(t, app, "th-pr", dir, "fix/widgets", "example-owner/mock-project")
			_ = repo
			frameUntil(t, tester, "thread rendered", func() bool { return tester.HasText("Pushed changes") })

			pr := mockPullRequest()
			pr.HeadRefOID, pr.CI = head, git.CheckPending
			pr.Checks[0].State = git.CheckPending
			app.prs.find = func(context.Context, string, string) (string, error) { return mockPRURL, nil }
			app.prs.read = func(context.Context, string) (git.PullRequest, error) { return pr, nil }
			app.onEngineToolFinished(th.ID, "msg-th-pr", core.ToolCall{
				ID: "tool-pr", Kind: "command", Command: "gh pr create --fill", Output: mockPRURL,
			})
			frameUntil(t, tester, "PR badge and pending CI watch canonical", func() bool {
				canonical, err := app.workspaceReader().ThreadMessageByID(th.ID, "msg-th-pr")
				return err == nil && canonical.CreatedPR != nil && canonical.CreatedPR.Number == "42" &&
					len(canonical.CI) == 1 && canonical.CI[0].Head == head && tester.HasText("#42")
			})
			thread, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || thread.PRURL != mockPRURL || thread.PRNumber != "42" || thread.Branch != "fix/widgets" {
				t.Fatalf("canonical discovered PR metadata = %+v, %v", thread, err)
			}
			// Wait for the watcher's initial PR read to settle before mutating
			// the stub result; refreshPR coalesces while a read is in flight.
			frameUntil(t, tester, "pending PR refresh settled", func() bool {
				entry := app.prs.entries[mockPRURL]
				return entry != nil && entry.cancel == nil && entry.pr.CI == git.CheckPending
			})

			pr.HeadRefOID, pr.CI = head, git.CheckFailed
			pr.Checks[0].State = git.CheckFailed
			app.refreshPR(mockPRURL)
			frameUntil(t, tester, "CI failure persisted and rendered", func() bool {
				canonical, err := app.workspaceReader().ThreadByID(th.ID)
				if err != nil || !canonical.Unread {
					return false
				}
				msg, msgErr := app.workspaceReader().ThreadMessageByID(th.ID, "msg-th-pr")
				return msgErr == nil && len(msg.CI) == 1 && msg.CI[0].Result == "failed" &&
					tester.HasText(app.t("pr.ciFailed"))
			})
			saved, err := config.LoadThreadMessages(app.PrefsPath, th.ID)
			if err != nil || len(saved) != 1 || saved[0].CreatedPR == nil || len(saved[0].CI) != 1 || saved[0].CI[0].Result != "failed" {
				t.Fatalf("persisted PR/CI state = %+v, %v", saved, err)
			}
			loaded, err := config.Load(app.PrefsPath)
			if err != nil || len(loaded.Threads) != 1 || !loaded.Threads[0].Unread {
				t.Fatalf("persisted thread state = %+v, %v", loaded.Threads, err)
			}
			// Reload through the canonical Engine hydration path and verify the
			// review metadata survives without any UI seed copy.
			reloaded, rtester := newHeadlessApp(tc.dark, "en")
			defer reloaded.Close()
			reloaded.ApplyPreferences(app.PrefsPath, loaded)
			reloaded.selectThread(th.ID)
			frameUntil(t, rtester, "reloaded canonical PR/CI metadata rendered", func() bool {
				msg, msgErr := reloaded.workspaceReader().ThreadMessageByID(th.ID, "msg-th-pr")
				return msgErr == nil && msg.CreatedPR != nil && msg.CreatedPR.Number == "42" &&
					len(msg.CI) == 1 && msg.CI[0].Result == "failed" &&
					rtester.HasText(app.t("pr.ciFailed")) && rtester.HasText("#42")
			})

			// Branch discovery updates the canonical branch and clears stale PR
			// metadata through the semantic mutations.
			runSyntheticGit(t, dir, "switch", "-c", "fix/replacement")
			app.prs.find = func(context.Context, string, string) (string, error) { return "", nil }
			app.pollPRs()
			frameUntil(t, tester, "branch discovery updated canonical thread", func() bool {
				cur, err := app.workspaceReader().ThreadByID(th.ID)
				if err != nil || cur.Branch != "fix/replacement" || cur.PRURL != "" || cur.PRNumber != "" {
					return false
				}
				view := app.threadByID(th.ID)
				return view != nil && app.currentPR(view) == nil
			})
		})
	}
}

func TestWorkspaceUIReviewDiffApprovalPersistenceAndFailureFeedback(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			runSyntheticGit(t, dir, "init", "-b", "main")
			write := func(name, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write("sample.go", "old\nafter\n")
			write("other.go", "remove this\ncontext\n")
			runSyntheticGit(t, dir, "add", ".")
			runSyntheticGit(t, dir, "commit", "-m", "init")
			write("sample.go", "first\nsecond\nafter\n")
			write("other.go", "context\n")

			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			_, seeded := seedMetadataUIWorkspace(t, app, "th-review", dir, "main", "")
			threadID := seeded.ID
			app.renderThreadFromEngine(threadID)
			th := app.threadByID(threadID)
			frameUntil(t, tester, "review thread rendered", func() bool { return tester.HasText("Pushed changes") })
			app.refreshThreadDiffsAsync(th, nil, false)
			frameUntil(t, tester, "diff metadata canonical and rendered", func() bool {
				cur, err := app.workspaceReader().ThreadByID(threadID)
				return err == nil && len(cur.Diffs) == 2 && len(th.Files) == 2
			})
			app.ShowDiff = true
			app.ActiveFileIdx = 0
			app.Sync()
			tester.Advance(260 * time.Millisecond)
			activeFile := app.activeDiffPanelFile()
			if activeFile == nil || activeFile.PanelDiff == nil {
				t.Fatal("diff panel did not mount active file")
			}
			activeFile.PanelDiff.SetSelectedLines(editor.DiffLineRange{Side: editor.DiffNew, Start: 0, End: 0}, true)
			tester.Frame()
			if err := tester.Click("Add comment"); err != nil {
				t.Fatalf("open review modal: %v", err)
			}
			tester.Advance(260 * time.Millisecond)
			if err := tester.Click("What should the agent change?"); err != nil {
				t.Fatalf("focus review draft: %v", err)
			}
			tester.Type("Explain the change")
			if err := tester.Click("Save comment"); err != nil {
				t.Fatalf("save review comment: %v", err)
			}
			frameUntil(t, tester, "review note canonical and rendered", func() bool {
				cur, err := app.workspaceReader().ThreadByID(threadID)
				return err == nil && len(cur.ReviewNotes) == 1 && cur.ReviewNotes[0].Text == "Explain the change" &&
					tester.HasText("Comments (1)")
			})
			persisted, err := config.Load(app.PrefsPath)
			if err != nil || len(persisted.Threads) != 1 || len(persisted.Threads[0].ReviewNotes) != 1 {
				t.Fatalf("persisted review notes = %+v, %v", persisted.Threads, err)
			}
			// Approval history is stored on the canonical message and survives reload.
			if _, err := app.workspaceMutator().SetMessageApprovals(context.Background(), threadID, "msg-"+threadID, []config.SavedApproval{{
				ToolID: "tool-1", Headline: "Run checks", Decision: "approved",
			}}); err != nil {
				t.Fatalf("SetMessageApprovals: %v", err)
			}
			app.renderThreadFromEngine(threadID)
			canonicalMsg, err := app.workspaceReader().ThreadMessageByID(threadID, "msg-"+threadID)
			if err != nil || len(canonicalMsg.Approvals) != 1 || canonicalMsg.Approvals[0].Decision != "approved" {
				t.Fatalf("canonical approval history = %+v, %v", canonicalMsg.Approvals, err)
			}
			savedMsgs, err := config.LoadThreadMessages(app.PrefsPath, threadID)
			if err != nil || len(savedMsgs) != 1 || len(savedMsgs[0].Approvals) != 1 || savedMsgs[0].Approvals[0].Decision != "approved" {
				t.Fatalf("persisted approval history = %+v, %v", savedMsgs, err)
			}
			// Failed semantic mutation leaves visible committed state and shows feedback.
			committed, err := app.workspaceReader().ThreadByID(threadID)
			if err != nil || len(committed.ReviewNotes) != 1 {
				t.Fatalf("committed thread = %+v, %v", committed, err)
			}
			app.pendingToast = ""
			if app.setThreadReviewNotesCanonical(th, []config.SavedReviewNote{{ID: "", Text: "bad"}}) {
				t.Fatal("invalid review note mutation unexpectedly succeeded")
			}
			tester.Frame()
			if app.pendingToast == "" && !tester.HasText("review note id is required") {
				t.Fatal("failed mutation did not show feedback")
			}
			after, err := app.workspaceReader().ThreadByID(threadID)
			if err != nil || len(after.ReviewNotes) != 1 || after.ReviewNotes[0].Text != "Explain the change" {
				t.Fatalf("failed mutation changed canonical state: %+v, %v", after.ReviewNotes, err)
			}
			view := app.threadByID(threadID)
			if view == nil || len(view.ReviewNotes) != 1 || view.ReviewNotes[0].Text != "Explain the change" {
				t.Fatalf("failed mutation left speculative visible state: %+v", view)
			}
			// Reload verifies review notes persist and render through the seam.
			loaded, err := config.Load(app.PrefsPath)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			reloaded, rtester := newHeadlessApp(tc.dark, "en")
			defer reloaded.Close()
			reloaded.ApplyPreferences(app.PrefsPath, loaded)
			reloaded.selectThread(threadID)
			reloaded.ShowDiff = true
			reloaded.Sync()
			frameUntil(t, rtester, "reloaded review notes toolbar", func() bool {
				return rtester.HasText("Comments (1)")
			})
			rtester.Advance(260 * time.Millisecond)
			if err := rtester.Click("Comments (1)"); err != nil {
				t.Fatalf("expand reloaded comments: %v", err)
			}
			frameUntil(t, rtester, "reloaded review note rendered", func() bool {
				return rtester.HasText("Explain the change")
			})
		})
	}
}
