package coveui

import (
	"context"
	"sync/atomic"
	"testing"

	"cove/internal/config"
	"cove/internal/git"
	"github.com/egoist/mygo/ui"
)

func setupSharedPR(t *testing.T) (*App, *ui.Tester, string) {
	t.Helper()
	a, tester := setupPRApp(t, "en", 1)
	dir := t.TempDir()
	initSynthGitRepo(t, dir, "fix/widgets")
	setTestThreads(a,
		&Thread{ID: "widgets", RepoID: "repo", WorktreePath: dir, Branch: "fix/widgets", Title: "Validate widgets", IsDemo: true, Provider: ProviderCodex, Status: StatusReady,
			Messages: []*Message{{ID: "reply", Text: "Widget update"}}},
		&Thread{ID: "unrelated", RepoID: "repo", WorktreePath: dir, Branch: "other", Title: "Other work", IsDemo: true, Provider: ProviderClaude, Status: StatusReady,
			Messages: []*Message{{ID: "other-reply", Text: "Widget update"}}},
	)
	a.resetChatPanes()
	ws := a.workspaceMutator()
	ctx := context.Background()
	for _, th := range a.threads() {
		if _, err := ws.SetThreadWorktree(ctx, th.ID, dir); err != nil {
			t.Fatalf("SetThreadWorktree: %v", err)
		}
		if _, err := ws.SetThreadBranch(ctx, th.ID, "fix/widgets"); err != nil {
			t.Fatalf("SetThreadBranch: %v", err)
		}
		a.renderThreadFromEngine(th.ID)
	}
	a.Sync()
	tester.Frame()
	return a, tester, dir
}

func TestPRDiscoverySharedCheckout(t *testing.T) {
	a, tester, dir := setupSharedPR(t)
	var calls atomic.Int32
	a.prs.find = func(_ context.Context, slug, branch string) (string, error) {
		calls.Add(1)
		if slug != "example-owner/mock-project" {
			t.Errorf("wrong slug %q", slug)
		}
		if branch == "fix/widgets" {
			return mockPRURL, nil
		}
		return "", nil
	}
	a.pollPRs()
	a.pollPRs()
	frameUntil(t, tester, "discovered open PR", func() bool { return tester.HasText(a.t("pr.failed")) })
	first, second := a.threads()[0], a.threads()[1]
	if calls.Load() != 1 || a.currentPR(second) == nil || a.currentPR(second).URL != mockPRURL || latestSessionPR(first) != nil {
		t.Fatal("expected a single shared lookup without creating chat history")
	}
	remote := a.remoteThreadForTest(second, nil, false)
	if remote.PRURL != mockPRURL {
		t.Fatal("remote session missed shared PR")
	}
	a.openPRPanel(second, mockPRURL)
	tester.Frame()
	if !tester.HasText("Unit tests") {
		t.Fatal("sibling session cannot open shared PR")
	}
	if _, err := a.workspaceMutator().SetMessageCreatedPR(context.Background(), first.ID, first.Messages[0].ID, &config.SavedPRBadge{Number: "42", URL: mockPRURL}); err != nil {
		t.Fatalf("SetMessageCreatedPR: %v", err)
	}
	a.renderThreadFromEngine(first.ID)
	runSyntheticGit(t, dir, "switch", "-c", "fix/replacement")
	a.pollPRs()
	frameUntil(t, tester, "changed branch", func() bool { return first.Branch == "fix/replacement" && calls.Load() == 2 })
	if second.Branch != first.Branch || a.currentPR(first) != nil || a.currentPR(second) != nil || a.prs.panel != nil || latestSessionPR(first) == nil {
		t.Fatal("switch should close stale actions and preserve historical links")
	}
}

func TestPRDiscoveryDetachedHead(t *testing.T) {
	a, tester, dir := setupSharedPR(t)
	a.prs.find = func(context.Context, string, string) (string, error) { return mockPRURL, nil }
	a.pollPRs()
	frameUntil(t, tester, "associated PR", func() bool { return tester.HasText(a.t("pr.failed")) })
	runSyntheticGit(t, dir, "switch", "--detach")
	a.pollPRs()
	frameUntil(t, tester, "detached HEAD", func() bool { return a.currentPR(a.threads()[0]) == nil })
}

func TestPRDiscoveryRejectsStaleDetails(t *testing.T) {
	a, tester, _ := setupSharedPR(t)
	a.prs.find = func(context.Context, string, string) (string, error) { return mockPRURL, nil }
	a.prs.read = func(context.Context, string) (git.PullRequest, error) {
		pr := mockPullRequest()
		pr.HeadRepo = "another-fork/mock-project"
		return pr, nil
	}
	a.pollPRs()
	frameUntil(t, tester, "fork details", func() bool { return a.prs.entries[mockPRURL] != nil && a.prs.entries[mockPRURL].pr.HeadRepo != "" })
	if a.currentPR(a.threads()[0]) != nil {
		t.Fatal("wrong fork shown on shared checkout")
	}
	a.pollPRs()
	if a.currentPR(a.threads()[0]) != nil {
		t.Fatal("wrong fork appeared after cache eviction")
	}
}

func TestSharedPRVisibleOnceWhenCollapsed(t *testing.T) {
	a, tester, _ := setupSharedPR(t)
	a.prs.find = func(context.Context, string, string) (string, error) { return mockPRURL, nil }
	a.pollPRs()
	frameUntil(t, tester, "shared status", func() bool { return tester.HasText(a.t("pr.failed")) })
	second := a.threads()[1]
	a.selectThread(second.ID)
	tester.Frame()
	count := 0
	for _, s := range tester.Texts() {
		if s == "#42" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("got %d copies of shared PR", count)
	}
	a.setWorktreeCollapsed(threadWorktreeKey(second), true)
	a.Sync()
	tester.Frame()
	if !tester.HasText("#42") || tester.Click(a.t("pr.failed")) != nil || a.prs.panel == nil || a.prs.panel.threadID != second.ID {
		t.Fatal("collapsed worktree lost shared PR or changed session")
	}
}

func TestRepoRefreshFindsExternallyCreatedPR(t *testing.T) {
	a, tester, dir := setupSharedPR(t)
	promoteTestRepoPath(t, a, "repo", dir)
	runSyntheticGit(t, dir, "remote", "add", "origin", "https://github.com/example-owner/mock-project.git")
	var lookups atomic.Int32
	a.prs.find = func(context.Context, string, string) (string, error) {
		if lookups.Add(1) == 1 {
			return "", nil
		}
		return mockPRURL, nil
	}
	a.pollPRs()
	key := threadWorktreeKey(a.threads()[0])
	frameUntil(t, tester, "initial negative lookup", func() bool { return lookups.Load() == 1 && a.prs.worktrees[key].cancel == nil })
	a.refreshRepoWorktrees(a.repos()[0])
	frameUntil(t, tester, "new PR after repository refresh", func() bool { return tester.HasText(a.t("pr.failed")) })
}
