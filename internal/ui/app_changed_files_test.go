package coveui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"

	"github.com/egoist/mygo/ui"
)

func TestChangedFilesCardDisplaysSummaryAndOpensDiffPanel(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	// Compact changed-files card must show file count header, directory, and extension badge (no fake approval UI).
	if tester.HasText("批准前不会合并任何改动。") || tester.HasText("退回") {
		t.Fatalf("expected obsolete inline diff approval footer to be removed")
	}
	if !tester.HasText("2 个已更改的文件") {
		t.Fatalf("expected changed files count header '2 个已更改的文件'")
	}
	if !tester.HasText("internal/middleware/") || !tester.HasText("internal/api/") || !tester.HasText("· GO") {
		t.Fatalf("expected directory paths and uppercase extension badges on changed-files rows")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-changed-files-card-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-changed-files-card-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
	}

	// Clicking routes.go opens the right-hand Diff drawer directly on routes.go (index 1).
	if err := tester.Click("routes.go"); err != nil {
		t.Fatalf("click routes.go changed-file row: %v", err)
	}
	if !app.ShowDiff || app.ActiveFileIdx != 1 {
		t.Fatalf("expected ShowDiff=true and ActiveFileIdx=1, got show=%v idx=%d", app.ShowDiff, app.ActiveFileIdx)
	}
}

func TestChangedFilesCardBoundsHeightAndScrollsOverflow(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	if th == nil {
		t.Fatalf("expected active thread")
	}

	const fileCount = 22
	files := make([]*DiffFile, 0, fileCount)
	paths := make([]string, 0, fileCount)
	for i := 0; i < fileCount; i++ {
		name := fmt.Sprintf("file-%02d.go", i)
		relPath := fmt.Sprintf("internal/pkg/%s", name)
		paths = append(paths, relPath)
		df := newDiffFile(name, relPath, "M", "package pkg\n", fmt.Sprintf("package pkg\n// edit %d\n", i))
		df.Added = i + 1
		df.Deleted = 1
		files = append(files, df)
	}
	th.Files = files
	th.Messages = []*Message{
		{
			ID:     "m-many-files",
			IsUser: false,
			Text:   "Updated 22 files.",
			InlineDiff: &InlineDiffBlock{
				Paths: paths,
				Files: files,
			},
		},
		{
			ID:     "m-after-card",
			IsUser: true,
			Text:   "AFTER_CHANGED_FILES",
		},
	}

	app.Sync()
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	hdrRect, ok := tester.Find("22 个已更改的文件")
	if !ok {
		t.Fatalf("expected header '22 个已更改的文件' rendered")
	}
	afterRect, ok := tester.Find("AFTER_CHANGED_FILES")
	if !ok {
		t.Fatalf("expected trailing marker message rendered")
	}
	cardSpan := afterRect.Y - hdrRect.Y
	if cardSpan > 320 {
		t.Fatalf("expected changed-files card height to be bounded for %d files, got header-to-next-message span %.1f", fileCount, cardSpan)
	}

	// Overflowing rows below the bounded viewport must be clipped until scrolled.
	if err := tester.Click("file-21.go"); err == nil {
		t.Fatalf("expected file-21.go to be clipped outside the initial scroll viewport before scrolling")
	}

	// Scroll inside the changed-files list down to reveal the last file while keeping the header pinned.
	firstRect, ok := tester.Find("file-00.go")
	if !ok {
		t.Fatalf("expected file-00.go rendered")
	}
	scrollX := firstRect.X + firstRect.W/2
	scrollY := firstRect.Y + firstRect.H/2
	tester.Scroll(ui.Point{X: scrollX, Y: scrollY}, 0, 900)
	if _, mounted := tester.Find("file-21.go"); !mounted {
		t.Fatal("expected the last row to mount after scrolling")
	}
	if _, mounted := tester.Find("file-00.go"); mounted {
		t.Fatal("expected the first row to leave the virtualized viewport")
	}

	hdrAfterScroll, ok := tester.Find("22 个已更改的文件")
	if !ok || hdrAfterScroll.Y != hdrRect.Y {
		t.Fatalf("expected changed-files header to stay pinned while scrolling list (before=%.1f, after=%.1f)", hdrRect.Y, hdrAfterScroll.Y)
	}

	if err := tester.Click("file-21.go"); err != nil {
		t.Fatalf("expected file-21.go to be clickable after scrolling list: %v", err)
	}
	if !app.ShowDiff || app.ActiveFileIdx != fileCount-1 {
		t.Fatalf("expected ShowDiff=true and ActiveFileIdx=%d after clicking scrolled file-21.go, got show=%v idx=%d", fileCount-1, app.ShowDiff, app.ActiveFileIdx)
	}
	// Opening the Diff drawer reparents the chat area; TrackScroll must keep the scrolled list offset intact.
	paneID := app.focusedPane().ID
	if gotY := th.Messages[0].InlineDiff.scrollState(paneID).Y(); gotY <= 0 {
		t.Fatalf("expected changed-files scroll offset preserved after opening Diff drawer, got Y=%.1f", gotY)
	}

	// Capture Light & Dark PNG snapshots when COVE_SCREENSHOT_DIR is set (show both scrolled and top views).
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		app.ShowDiff = false
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-changed-files-scroll-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-changed-files-scroll-dark-zh.png"), tester.Image())
	}

	// Verify split-pane rendering with the same thread does not cause duplicate widget keys.
	app.ToggleSplit()
	tester.Frame()
}

type committingTurnRunner struct {
	repoDir string
}

func (r *committingTurnRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Modify a tracked file and commit it inside the same turn (making `git status` clean).
		_ = os.WriteFile(filepath.Join(r.repoDir, "main.go"), []byte("package main\n\nfunc main() { println(\"updated\") }\n"), 0o644)
		for _, args := range [][]string{
			{"add", "main.go"},
			{"commit", "-m", "feat: update main"},
		} {
			cmd := exec.Command("git", args...)
			cmd.Dir = r.repoDir
			_ = cmd.Run()
		}
		onEvent(agent.Event{Kind: agent.EventText, Text: "Committed changes to main.go."})
		onEvent(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestChangedFilesCardSurvivesAgentCommitAndRestart(t *testing.T) {
	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "main.go"}, {"commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}

	app, tester := newHeadlessApp(true, "zh-Hans")
	prefsPath := filepath.Join(t.TempDir(), "prefs.json")
	app.PrefsPath = prefsPath
	app.Runner = &committingTurnRunner{repoDir: repoDir}

	th := app.activeThread()
	th.WorktreePath = repoDir
	th.BaseBranch = "main"
	th.Files = nil
	th.Messages = nil
	th.Status = StatusReady
	promoteTestThread(app, th)
	promoteTestRepoPath(t, app, th.RepoID, repoDir)

	msg := &Message{ID: "msg-commit-turn", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)
	app.launchLocalTurnForTest(th, msg, "edit and commit main.go")

	frameUntil(t, tester, "completed turn with committed changes", func() bool {
		return msg.InlineDiff != nil && len(msg.InlineDiff.Files) > 0 && th.Status == StatusReady
	})
	if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "main.go" {
		t.Fatalf("expected Changed Files card attached even after agent ran git commit, got %+v", msg.InlineDiff)
	}

	tester.Frame()
	if !tester.HasText("1 个已更改的文件") || !tester.HasText("main.go") {
		t.Fatalf("expected changed files card with 'main.go' rendered after commit")
	}

	if saved := msg.InlineDiff.Files[0]; saved.PanelDiff != nil {
		t.Error("historical summary retained live editor buffers")
	}
	// Clicking main.go opens the right-hand Diff drawer even though git status is clean.
	if err := tester.Click("main.go"); err != nil {
		t.Fatalf("click committed main.go row: %v", err)
	}
	if !app.ShowDiff {
		t.Fatalf("expected clicking committed changed-file row to open Diff drawer")
	}

	frameUntil(t, tester, "restored turn preview", func() bool { return app.activePreviewFile() != nil })
	if file := app.activePreviewFile(); !strings.Contains(file.PanelDiff.New.String(), "updated") || strings.Contains(file.PanelDiff.Old.String(), "updated") {
		t.Fatal("historical preview did not restore both sides of the edit")
	}

	// Clicking header collapses the changed-files list cleanly.
	if err := tester.Click("1 个已更改的文件"); err != nil {
		t.Fatalf("click changed-files header to collapse: %v", err)
	}
	if !msg.InlineDiff.Collapsed {
		t.Fatalf("expected changed-files card collapsed after clicking header")
	}

	// Simulate app restart and confirm the Changed Files card is restored from preferences.json.
	persistTestThread(t, app, th)
	app.savePreferences()
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app2, tester2 := newHeadlessApp(true, "zh-Hans")
	app2.ApplyPreferences(prefsPath, loaded)
	tester2.Frame()
	if !tester2.HasText("1 个已更改的文件") || !tester2.HasText("main.go") {
		t.Fatalf("expected Changed Files card to persist across restart")
	}
}

type actionTurnRunner struct {
	run func()
}

func (r *actionTurnRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if r.run != nil {
			r.run()
		}
		onEvent(agent.Event{Kind: agent.EventText, Text: "Done."})
		onEvent(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestChangedFilesCardIgnoresUpstreamFastForwardMerge(t *testing.T) {
	workDir, _ := setupRepoWithUpstreamCommit(t)

	// Reproduces fetching and fast-forwarding to origin/main without making local edits.
	msg := runHeadlessTurnOnRepo(t, workDir, func() {
		runSyntheticGit(t, workDir, "fetch", "origin")
		runSyntheticGit(t, workDir, "merge", "--ff-only", "origin/main")
	})

	if msg.InlineDiff != nil {
		t.Fatalf("expected no Changed Files card for upstream fast-forward merge, got %+v", msg.InlineDiff.Paths)
	}
}

func TestChangedFilesCardScopesToLocalEditsAfterPull(t *testing.T) {
	t.Run("uncommitted edit after pull", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			runSyntheticGit(t, workDir, "fetch", "origin")
			runSyntheticGit(t, workDir, "merge", "--ff-only", "origin/main")
			if err := os.WriteFile(filepath.Join(workDir, "local_only.go"), []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		})
		if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "local_only.go" {
			t.Fatalf("expected Changed Files card scoped strictly to local_only.go, got %+v", msg.InlineDiff)
		}
	})

	t.Run("committed edit after pull", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			runSyntheticGit(t, workDir, "fetch", "origin")
			runSyntheticGit(t, workDir, "merge", "--ff-only", "origin/main")
			if err := os.WriteFile(filepath.Join(workDir, "local_commit.go"), []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runSyntheticGit(t, workDir, "add", "local_commit.go")
			runSyntheticGit(t, workDir, "commit", "-m", "feat: add local_commit.go")
		})
		if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "local_commit.go" {
			t.Fatalf("expected Changed Files card scoped strictly to local_commit.go, got %+v", msg.InlineDiff)
		}
	})
}

func TestChangedFilesCardIgnoresBranchSwitch(t *testing.T) {
	workDir, _ := setupRepoWithUpstreamCommit(t)
	runSyntheticGit(t, workDir, "fetch", "origin")

	msg := runHeadlessTurnOnRepo(t, workDir, func() {
		runSyntheticGit(t, workDir, "checkout", "-b", "inspect-upstream", "origin/main")
	})

	if msg.InlineDiff != nil {
		t.Fatalf("expected no Changed Files card for branch switch, got %+v", msg.InlineDiff.Paths)
	}
}

func TestChangedFilesCardCapturesLocalCommitFollowedByUpstreamMerge(t *testing.T) {
	workDir, _ := setupRepoWithUpstreamCommit(t)

	msg := runHeadlessTurnOnRepo(t, workDir, func() {
		if err := os.WriteFile(filepath.Join(workDir, "my_fix.go"), []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runSyntheticGit(t, workDir, "add", "my_fix.go")
		runSyntheticGit(t, workDir, "commit", "-m", "fix: add my_fix.go")
		runSyntheticGit(t, workDir, "fetch", "origin")
		runSyntheticGit(t, workDir, "merge", "--no-edit", "origin/main")
	})

	if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "my_fix.go" {
		t.Fatalf("expected Changed Files card scoped strictly to my_fix.go, got %+v", msg.InlineDiff)
	}
}

func TestChangedFilesCardAmendAndPreexistingDirtyIsolation(t *testing.T) {
	t.Run("message-only amend produces no changed files", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			runSyntheticGit(t, workDir, "commit", "--amend", "-m", "reword init")
		})
		if msg.InlineDiff != nil {
			t.Fatalf("expected no Changed Files card for message-only amend, got %+v", msg.InlineDiff.Paths)
		}
	})

	t.Run("amend with file edit reports only newly edited file", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			if err := os.WriteFile(filepath.Join(workDir, "amended.go"), []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runSyntheticGit(t, workDir, "add", "amended.go")
			runSyntheticGit(t, workDir, "commit", "--amend", "--no-edit")
		})
		if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "amended.go" {
			t.Fatalf("expected Changed Files card scoped strictly to amended.go, got %+v", msg.InlineDiff)
		}
	})

	t.Run("untouched preexisting dirty file stays excluded on commit turn", func(t *testing.T) {
		workDir, _ := setupRepoWithUpstreamCommit(t)
		if err := os.WriteFile(filepath.Join(workDir, "preexisting.go"), []byte("package demo\n// dirty before turn\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			if err := os.WriteFile(filepath.Join(workDir, "turn_edit.go"), []byte("package demo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runSyntheticGit(t, workDir, "add", "turn_edit.go")
			runSyntheticGit(t, workDir, "commit", "-m", "feat: turn edit")
		})
		if msg.InlineDiff == nil || len(msg.InlineDiff.Files) != 1 || msg.InlineDiff.Files[0].Path != "turn_edit.go" {
			t.Fatalf("expected Changed Files card scoped strictly to turn_edit.go, got %+v", msg.InlineDiff)
		}
	})

	t.Run("reflog disabled fallback ignores older upstream commit", func(t *testing.T) {
		workDir, otherDir := setupRepoWithUpstreamCommit(t)
		// Create an older upstream commit (backdated) and disable reflogs in workDir.
		if err := os.WriteFile(filepath.Join(otherDir, "old_upstream.go"), []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "add", "old_upstream.go")
		cmd.Dir = otherDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git add: %v (%s)", err, string(out))
		}
		cmd = exec.Command("git", "commit", "-m", "old upstream")
		cmd.Dir = otherDir
		oldDate := time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
			"GIT_AUTHOR_DATE="+oldDate,
			"GIT_COMMITTER_DATE="+oldDate,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git commit: %v (%s)", err, string(out))
		}
		runSyntheticGit(t, otherDir, "push", "origin", "main")
		runSyntheticGit(t, workDir, "config", "core.logAllRefUpdates", "false")

		msg := runHeadlessTurnOnRepo(t, workDir, func() {
			runSyntheticGit(t, workDir, "fetch", "origin")
			runSyntheticGit(t, workDir, "merge", "--ff-only", "origin/main")
		})
		if msg.InlineDiff != nil {
			t.Fatalf("expected no Changed Files card with reflog disabled on older upstream pull, got %+v", msg.InlineDiff.Paths)
		}
	})
}
