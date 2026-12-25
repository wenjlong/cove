package coveui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
)

func TestRefreshMissingWorktrees(t *testing.T) {
	for _, tc := range []struct {
		locale, badge string
		dark          bool
	}{{"en", "Missing", false}, {"zh-Hans", "已失效", true}} {
		t.Run(tc.locale, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "project")
			initSynthGitRepo(t, root, "main")
			dir := t.TempDir()
			runSyntheticGit(t, root, "worktree", "add", "-b", "live", filepath.Join(dir, "live"))
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			setTestRepos(t, app, Repo{ID: "repo", Name: "Example", Path: root})
			clearTestThreads(app)
			for _, name := range []string{"empty", "history", "busy", "draft"} {
				appendTestThreads(app, &Thread{ID: name, RepoID: "repo", Title: name, Branch: name,
					WorktreePath: filepath.Join(dir, name), Status: StatusReady})
			}
			history := app.threadByID("history")
			history.Messages = []*Message{{ID: "msg", IsUser: true, Text: "Keep this session"}}
			persistTestThread(t, app, history)
			app.markThreadViewSynced("history")
			running := "running"
			if _, err := app.workspaceMutator().PatchThread("busy", core.ThreadPatch{Status: &running}); err != nil {
				t.Fatal(err)
			}
			app.syncThreadView("busy", false)
			app.resetChatPanes()
			app.selectThread("draft")
			app.activeTab().ComposerInput = "unfinished"
			app.Sync()
			tester.Frame()
			if err := tester.Click(app.tf("sidebar.syncRepo", map[string]any{"name": "Example"})); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "repository refresh", func() bool { return app.threadByID("empty") == nil })
			if app.repos()[0].Name != "Example" {
				t.Fatalf("scan overwrote saved name: %q", app.repos()[0].Name)
			}
			app.diffRefreshWG.Wait()
			tester.Frame()
			if app.threadByID("empty") != nil || app.focusedPane().threadTabIndex("empty") >= 0 {
				t.Fatal("empty missing worktree or its tab survived refresh")
			}
			if len(app.threads()) != 4 || app.threadByID("history") == nil || app.threadByID("busy") == nil ||
				app.activeTab().ThreadID != "draft" || app.activeTab().ComposerInput != "unfinished" {
				t.Fatal("refresh lost a protected session or failed to import the live worktree")
			}
			if !tester.HasExactText(tc.badge) || len(app.existingWorktreesForRepo("repo")) != 1 {
				t.Fatal("missing worktrees should be labeled and excluded from new sessions")
			}
			if tester.HasExactText(app.tf("chat.emptyTitle", map[string]any{"branch": "draft"})) {
				t.Error("missing checkout still advertises a ready workspace")
			}
			if out := os.Getenv("COVE_SCREENSHOT_DIR"); out != "" {
				savePNG(t, filepath.Join(out, "missing-"+tc.locale+".png"), tester.Image())
			}
			app.sendMessageInTab(app.focusedPane(), app.activeTab())
			if app.activeTab().ComposerInput != "unfinished" {
				t.Fatal("sending to a missing directory discarded the draft")
			}
			runSyntheticGit(t, root, "worktree", "add", "-b", "history", filepath.Join(dir, "history"))
			app.refreshRepoWorktrees(app.repos()[0])
			frameUntil(t, tester, "recovered worktree", func() bool { return !app.threadByID("history").worktreeMissing })
			app.diffRefreshWG.Wait()
			if len(app.threads()) != 4 || len(app.threadByID("history").Messages) != 1 {
				t.Fatalf("restoring the checkout duplicated or lost its history: %+v", app.existingWorktreesForRepo("repo"))
			}
			tester.Frame()
			if !tester.HasExactText("live") {
				t.Fatal("discovered worktree never appeared in the sidebar")
			}
			runSyntheticGit(t, root, "worktree", "remove", filepath.Join(dir, "live"))
			if err := tester.Click(app.tf("sidebar.syncRepo", map[string]any{"name": "Example"})); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "removed worktree to disappear from sidebar", func() bool {
				return len(app.threads()) == 3 && !tester.HasExactText("live")
			})
			app.diffRefreshWG.Wait()
			runSyntheticGit(t, root, "show-ref", "--verify", "refs/heads/live")
		})
	}
}

func TestStartupPreservesMissingWorktreeHistory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	initSynthGitRepo(t, root, "main")
	p := config.DefaultPreferences()
	p.Onboarded = true
	p.Repos = []config.SavedRepo{{ID: "repo", Name: "Example", Path: root}}
	p.Threads = []config.SavedThread{
		{ID: "history", RepoID: "repo", Branch: "old", WorktreePath: filepath.Join(root, "old"), Messages: []config.SavedMessage{{ID: "msg", Text: "saved"}}},
		{ID: "empty", RepoID: "repo", Branch: "empty", WorktreePath: filepath.Join(root, "empty")},
	}
	app, tester := newHeadlessApp(false, "en")
	path := filepath.Join(t.TempDir(), "preferences.json")
	app.ApplyPreferences(path, p)
	app.syncRealRepoAsync(app.repos()[0])
	frameUntil(t, tester, "startup scan", func() bool { return app.threadByID("empty") == nil })
	if app.repos()[0].Name != "Example" {
		t.Fatalf("scan overwrote saved name: %q", app.repos()[0].Name)
	}
	if len(app.threads()) != 1 || app.threads()[0].ID != "history" || len(app.threads()[0].Messages) != 1 {
		t.Fatal("expected startup to preserve only the missing worktree with history")
	}
	saved, err := config.Load(path)
	if err != nil || len(saved.Repos) != 1 || saved.Repos[0].Name != "Example" || len(saved.Threads) != 1 || len(saved.Threads[0].Messages) != 1 || saved.Threads[0].Messages[0].Text != "saved" {
		t.Fatalf("startup did not persist the retained history: %v", err)
	}
}

func TestWorktreeScanFailurePreservesSessions(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	root := filepath.Join(t.TempDir(), "unavailable")
	setTestRepos(t, app, Repo{ID: "repo", Path: root})
	th := &Thread{ID: "empty", RepoID: "repo", WorktreePath: filepath.Join(root, "task"), Status: StatusReady}
	setTestThreads(app, th)
	synctest.Test(t, func(t *testing.T) {
		app.syncRealRepoAsync(app.repos()[0])
		synctest.Wait()
	})
	if app.threadByID(th.ID) != th || th.worktreeMissing {
		t.Fatal("failed scan should not remove or mark sessions")
	}
}

func TestWorktreeAliasSurvivesBranchChange(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	dir := t.TempDir()
	saved, listed := filepath.Join(dir, "alias"), filepath.Join(dir, "checkout")
	th := &Thread{ID: "history", RepoID: "repo", WorktreePath: saved, Branch: "before", Status: StatusReady}
	setTestThreads(app, th)
	app.reconcileWorktrees("repo", map[string]string{saved: listed}, []git.WorktreeInfo{{Path: listed, Branch: "after"}})
	if !app.hasWorktreePath(listed) {
		t.Fatal("a branch change must not reimport the same checkout through a path alias")
	}
}

func TestMissingWorktreeWithSiblingHistoryPreservesGroup(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	path := filepath.Join(t.TempDir(), "missing")
	setTestThreads(app, &Thread{ID: "empty", RepoID: "repo", WorktreePath: path, Status: StatusReady}, &Thread{ID: "saved", RepoID: "repo", WorktreePath: path, SessionID: "mock-session", Status: StatusReady})
	app.reconcileWorktrees("repo", map[string]string{path: ""}, nil)
	if len(app.threads()) != 2 || !app.threads()[0].worktreeMissing || !app.threads()[1].worktreeMissing {
		t.Fatal("a missing worktree with a saved session should retain its entire group")
	}
}

func TestDesktopWorktreeDeleteAnyway(t *testing.T) {
	for _, tc := range []struct {
		name, locale, openLabel, deleteLabel string
		dark                                 bool
	}{
		{"light-en", "en", "Delete Worktree", "Delete Anyway", false},
		{"dark-zh", "zh-Hans", "删除 Worktree", "直接删除", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			runSyntheticGit(t, root, "init", "-b", "main")
			runSyntheticGit(t, root, "commit", "--allow-empty", "-m", "initial")
			if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("draft.txt\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			branch, path, _, err := git.CreateWorktree(context.Background(), root, filepath.Join(t.TempDir(), "task"), "task/synthetic", "main", false)
			if err != nil {
				t.Fatal(err)
			}
			runSyntheticGit(t, path, "commit", "--allow-empty", "-m", "retain me")
			if err := os.WriteFile(filepath.Join(path, "draft.txt"), []byte("draft\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			thread := app.activeThread()
			thread.Status = StatusReady
			thread.Branch, thread.WorktreePath, thread.BaseBranch = branch, path, "main"
			thread.Messages, thread.Files = nil, nil
			promoteTestThread(app, thread)
			promoteTestRepoPath(t, app, thread.RepoID, root)
			app.ShowDiff = true
			sibling := &Thread{ID: "th-sibling", RepoID: thread.RepoID, Branch: branch, WorktreePath: path, Status: StatusReady}
			appendTestThreads(app, sibling)
			app.Sync()
			tester.Frame()
			synctest.Test(t, func(t *testing.T) {
				if err := tester.Click(tc.openLabel); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
			})
			tester.Advance(260 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				// The CPU renderer shares its worker pool across tests.
				savePNG(t, filepath.Join(dir, "cove-worktree-delete-anyway-"+tc.name+".png"), tester.Image())
			}
			synctest.Test(t, func(t *testing.T) {
				if err := tester.Click(tc.deleteLabel); err != nil {
					t.Fatalf("expected a direct delete action for protected files: %v", err)
				}
				synctest.Wait()
			})
			tester.Frame()
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("worktree directory still exists: %v", err)
			}
			if app.ConfirmDelete.Open || app.threadByID(thread.ID) != nil || app.threadByID(sibling.ID) != nil {
				t.Fatal("confirmed removal did not close the modal and remove the worktree sessions")
			}
			runSyntheticGit(t, root, "show-ref", "--verify", "refs/heads/"+branch)
		})
	}
}

func TestDesktopWorktreeRemovalRetainsSessionsOnRefusal(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	runSyntheticGit(t, root, "init", "-b", "main")
	runSyntheticGit(t, root, "commit", "--allow-empty", "-m", "initial")
	branch, path, _, err := git.CreateWorktree(ctx, root, filepath.Join(t.TempDir(), "task"), "task/synthetic", "main", false)
	if err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(path, "draft.txt")
	if err := os.WriteFile(draft, []byte("draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		thread := app.activeThread()
		thread.Status = StatusReady
		thread.Branch, thread.WorktreePath, thread.BaseBranch = branch, path, "main"
		thread.Messages, thread.Files = nil, nil
		promoteTestThread(app, thread)
		promoteTestRepoPath(t, app, thread.RepoID, root)
		app.ShowDiff = true
		sibling := &Thread{ID: "th-sibling", RepoID: thread.RepoID, Branch: branch, WorktreePath: path, Status: StatusReady}
		appendTestThreads(app, sibling)
		preview, err := git.InspectWorktreeRemoval(ctx, root, path, "main")
		if err != nil || preview.Uncommitted != 1 {
			t.Fatalf("preview = %+v, %v", preview, err)
		}
		app.ConfirmDelete = ConfirmDeleteState{Open: true, ThreadID: thread.ID, Branch: branch, WorktreePath: path, Inspection: preview}
		app.Sync()
		tester.Advance(260 * time.Millisecond)
		if !tester.HasText("Files with uncommitted changes (1).") || tester.HasExactText("Delete") || tester.HasExactText("Delete Anyway") {
			t.Fatal("uncommitted changes must leave only the refresh and cancel actions")
		}
		if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
			mode := "light"
			if dark {
				mode = "dark"
			}
			savePNG(t, filepath.Join(dir, "cove-worktree-protected-"+mode+".png"), tester.Image())
		}
		eng := app.ensureEngine()
		app.seedEngineForTest(eng)
		deleteThread := func(discardIgnored bool) error {
			result := make(chan error, 1)
			go func() { result <- eng.DeleteThread(t.Context(), thread.ID, true, discardIgnored) }()
			frameUntil(t, tester, "remote worktree removal", func() bool { return len(result) > 0 })
			err := <-result
			// Drain the workspace.updated UI callback posted before DeleteThread returned.
			tester.Frame()
			return err
		}
		if err := deleteThread(false); !errors.Is(err, git.ErrWorktreeDirty) {
			t.Fatalf("wanted a dirty worktree error, got %v", err)
		}
		if app.threadByID(thread.ID) == nil || app.threadByID(sibling.ID) == nil {
			t.Fatal("sessions disappeared after Git refused removal")
		}
		if _, err := os.Stat(draft); err != nil {
			t.Fatalf("draft disappeared after refusal: %v", err)
		}
		if dark {
			if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("draft.txt\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var ignored *git.WorktreeIgnoredError
			if err := deleteThread(false); !errors.As(err, &ignored) || ignored.Count != 1 {
				t.Fatalf("expected confirmation for one ignored path, got %v", err)
			}
			if err := deleteThread(true); err != nil {
				t.Fatal(err)
			}
			if app.threadByID(thread.ID) != nil || app.threadByID(sibling.ID) != nil {
				t.Fatal("removed worktree still has sessions")
			}
		}
	}
}

func TestAddLocalRepoErrorToastClassification(t *testing.T) {
	unavail := addLocalRepoErrorToast("zh-Hans", fmt.Errorf("%w: xcrun failed", git.ErrGitUnavailable))
	if !strings.Contains(unavail, "本机 Git 环境异常") || strings.Contains(unavail, "无法打开目录") {
		t.Fatalf("unexpected git unavailable toast: %q", unavail)
	}

	notRepo := addLocalRepoErrorToast("zh-Hans", fmt.Errorf("%w: fatal", git.ErrNotGitRepo))
	if !strings.Contains(notRepo, "无法打开目录") {
		t.Fatalf("unexpected not-a-repo toast: %q", notRepo)
	}

	other := addLocalRepoErrorToast("en", errors.New("detected dubious ownership"))
	if !strings.Contains(other, "dubious ownership") || strings.Contains(other, "Could not open folder") {
		t.Fatalf("unexpected generic git error toast: %q", other)
	}
}

func TestExistingWorktreePickerShowsDetachedWorktreeLabel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locale string
		dark   bool
	}{
		{"light-en", "en", false},
		{"dark-zh", "zh-Hans", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			defer app.Close()
			setTestRepos(t, app, Repo{ID: "repo", Path: "/mock/project", Name: "Example", BaseBranch: "main"})
			setTestThreads(app, &Thread{
				ID:           "wt-detached",
				RepoID:       "repo",
				Title:        "Detached session",
				Branch:       "",
				BaseBranch:   "main",
				WorktreePath: "/mock/jj-checkout",
				Workspace:    WorkspaceWorktree,
				Status:       StatusReady,
			})
			app.resetChatPanes()
			tab := app.openBlankTab(app.focusedPane())
			tab.NewRepoIdx = 0
			tab.NewSessionMode = NewSessionExistingWorktree
			app.syncExistingWorktreeTarget(tab, app.repos()[0])
			app.Sync()
			tester.Frame()

			opts := app.existingWorktreesForRepo("repo")
			if len(opts) != 1 || opts[0].ShortBranch != "jj-checkout" {
				t.Fatalf("existingWorktreesForRepo = %+v, want single option labeled jj-checkout", opts)
			}
			if tester.HasText(app.t("blank.noExistingWorktrees")) {
				t.Fatalf("detached worktree pill fell back to empty state %q", app.t("blank.noExistingWorktrees"))
			}
			if !tester.HasExactText("jj-checkout ▾") {
				t.Fatalf("expected detached worktree pill %q to be visible", "jj-checkout ▾")
			}

			// Open existing-worktree picker and verify the option row has a visible label.
			if err := tester.Click("jj-checkout ▾"); err != nil {
				t.Fatalf("click detached worktree pill: %v", err)
			}
			tester.Frame()
			if !app.SimplePicker.Open || app.SimplePicker.Kind != "worktree" {
				t.Fatalf("expected worktree picker to open, got %+v", app.SimplePicker)
			}
			if !tester.HasExactText("jj-checkout") {
				t.Fatalf("expected picker row labeled %q", "jj-checkout")
			}

			// Custom sidebar worktree rename must also appear in both picker and pill.
			key := worktreeGroupKey(app.threads()[0])
			app.setWorktreeName(key, "Custom JJ")
			app.Sync()
			tester.Frame()
			if !tester.HasExactText("Custom JJ ▾") {
				t.Fatalf("expected renamed detached worktree pill %q", "Custom JJ ▾")
			}
			if !tester.HasExactText("Custom JJ") {
				t.Fatalf("expected renamed detached worktree picker row %q", "Custom JJ")
			}

			// Starting a session in this detached worktree must not invent a random branch name.
			app.SimplePicker.Open = false
			tab.NewPrompt = "inspect detached workspace"
			app.createThreadInTab(app.focusedPane(), tab)
			app.Sync()
			tester.Frame()
			created := app.activeThread()
			if created == nil || created.WorktreePath != "/mock/jj-checkout" {
				t.Fatalf("unexpected created thread: %+v", created)
			}
			if created.Branch != "" {
				t.Fatalf("expected detached worktree session to keep empty Branch, got %q", created.Branch)
			}
		})
	}
}
