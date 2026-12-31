package coveui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/config"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestSidebarNestedWorktreeSessionsAndCollapse(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")

	// Click "+" on the api-rate-limit worktree to start a 2nd agent session in the same worktree.
	if err := tester.Click("在 api-rate-limit 新建会话"); err != nil {
		t.Fatalf("click worktree + button: %v", err)
	}
	tab := app.activeTab()
	if tab.TargetBranch != "feat/api-rate-limit" || tab.TargetWorktreePath == "" {
		t.Fatalf("expected blank tab bound to feat/api-rate-limit, got %+v", tab)
	}

	// Switch agent to Codex and start a review session inside the same worktree.
	tab.NewProvider = ProviderCodex
	tab.NewModelID = "gpt-5.4"
	tab.NewPrompt = "审查限流中间件边界条件"
	if err := tester.Click("在 api-rate-limit 启动"); err != nil {
		t.Fatalf("click start in worktree: %v", err)
	}

	// Verify 2 sessions now exist directly under the worktree tree rail without
	// a redundant secondary "2 个智能体" collapse row; collapsing uses the worktree's
	// single left chevron.
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-sidebar-nested-expanded-zh.png"), tester.Image())
	}
	if err := tester.Click("2 个智能体"); err == nil {
		t.Fatalf("expected redundant secondary '2 个智能体' collapse row to be removed")
	}
	if err := tester.Click("展开或折叠 Worktree api-rate-limit"); err != nil {
		t.Fatalf("click worktree chevron to collapse: %v", err)
	}
	wtKey := normalizeWorktreeKey("repo-1", "~/code/api-server/.worktrees/api-rate-limit", "feat/api-rate-limit")
	if !app.worktreeCollapsed(wtKey) {
		t.Fatalf("expected worktree group collapsed after clicking worktree chevron")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-sidebar-nested-collapsed-zh.png"), tester.Image())
	}

	// Clicking the worktree chevron again expands all nested sessions back.
	if err := tester.Click("展开或折叠 Worktree api-rate-limit"); err != nil {
		t.Fatalf("click worktree chevron to re-expand: %v", err)
	}
	if app.worktreeCollapsed(wtKey) {
		t.Fatalf("expected worktree group expanded after second click")
	}

	// Sessions whose title still matches the worktree branch name must display
	// the agent/model name instead of repeating the branch name verbatim.
	dupTitle, dupTag := sessionDisplayLabel(&Thread{
		Title:      "bright-pier",
		Branch:     "feat/bright-pier",
		Provider:   ProviderAntigravity,
		ModelID:    "gemini-4-neon-high",
		ModelLabel: "Gemini 4 Neon",
	}, "bright-pier")
	if dupTitle == "bright-pier" || dupTitle != "Gemini 4 Neon" {
		t.Fatalf("expected deduplicated model label for untitled worktree session, got title=%q tag=%q", dupTitle, dupTag)
	}
	claudeTitle, claudeTag := sessionDisplayLabel(&Thread{
		Title:      "bright-pier",
		Branch:     "feat/bright-pier",
		Provider:   ProviderClaude,
		ModelLabel: "Claude",
	}, "bright-pier")
	if claudeTitle != "Claude" || claudeTag != "" {
		t.Fatalf("expected Claude with no duplicate right-side tag, got title=%q tag=%q", claudeTitle, claudeTag)
	}
	promptTitle, promptTag := sessionDisplayLabel(&Thread{
		Title:      "审查限流中间件边界条件",
		Branch:     "feat/api-rate-limit",
		Provider:   ProviderCodex,
		ModelID:    "gpt-5.4",
		ModelLabel: "GPT-5.4",
	}, "api-rate-limit")
	if promptTitle != "审查限流中间件边界条件" || promptTag != "gpt-5.4" {
		t.Fatalf("expected prompt title + model tag preserved, got title=%q tag=%q", promptTitle, promptTag)
	}
}

func TestDeleteWorktreeConfirmModalAndRemoveRepo(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	beforeThreads := len(app.threads())

	// Clear files on active thread and open the Diff panel to verify Delete Worktree footer stays visible even at 0 files.
	app.activeThread().Files = nil
	tester.SetLocale("zh-Hans")
	if err := tester.Click("Diff 0"); err != nil {
		t.Fatalf("open Diff panel with 0 files: %v", err)
	}

	if err := tester.Click("删除 Worktree"); err != nil {
		t.Fatalf("click 删除 Worktree with 0 files: %v", err)
	}
	if !app.ConfirmDelete.Open || len(app.threads()) != beforeThreads {
		t.Fatalf("expected confirmation modal open before deleting thread")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-confirm-delete-zh.png"), tester.Image())
	}

	if err := tester.Click("确认删除"); err != nil {
		t.Fatalf("click 确认删除: %v", err)
	}
	if app.ConfirmDelete.Open || len(app.threads()) != beforeThreads-1 {
		t.Fatalf("expected thread deleted after confirmation, got %d threads", len(app.threads()))
	}

	// Remove a repository from the sidebar (2-step Confirm morph: 1st click arms, 2nd click removes).
	if err := tester.Click("移除仓库 acme/web-console"); err != nil {
		t.Fatalf("arm 移除仓库 acme/web-console: %v", err)
	}
	if len(app.repos()) != 2 {
		t.Fatalf("first click on 移除仓库 must only arm confirm morph, got %d repos", len(app.repos()))
	}
	if err := tester.Click("移除仓库 acme/web-console"); err != nil {
		t.Fatalf("confirm 移除仓库 acme/web-console: %v", err)
	}
	if len(app.repos()) != 1 {
		t.Fatalf("expected 1 repo remaining after confirmed removal, got %d", len(app.repos()))
	}
}

func TestRepoAndBranchDropdownPickersAndLocalizedTools(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Chat threads start scrolled to bottom; scroll to top to inspect the first turn's tool group header.
	app.activeTab().chatScroll().ScrollTo(0, 0)
	tester.Frame()

	// Expand unified Chinese work-log -> verify categorized tool summary & nested 推理 + multiline tool output.
	if err := tester.Click("工作了 4s"); err != nil {
		t.Fatalf("expected localized Chinese work-log header 工作了 4s: %v", err)
	}
	if err := tester.Click("推理"); err != nil {
		t.Fatalf("expand 推理 inside work-log: %v", err)
	}
	if err := tester.Click("读取 routes.go detail"); err != nil {
		t.Fatalf("expand 读取 routes.go multiline output card: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-worklog-expanded-zh.png"), tester.Image())
	}
	if err := tester.Click("已读取 1 个文件、已搜索 1 次、已编辑 2 个文件"); err != nil {
		t.Fatalf("expected categorized Chinese tool summary: %v", err)
	}
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("open Diff panel: %v", err)
	}
	if err := tester.Click("编辑器"); err != nil {
		t.Fatalf("expected compact IDE icon button visible while Diff is open: %v", err)
	}
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("close Diff panel: %v", err)
	}

	// Open blank tab and select repo + branch via floating dropdown pickers.
	if err := tester.Click("新建"); err != nil {
		t.Fatalf("click 新建: %v", err)
	}
	if err := tester.Click("acme/api-server ▾"); err != nil {
		t.Fatalf("open repo dropdown: %v", err)
	}
	if err := tester.Click("acme/web-console"); err != nil {
		t.Fatalf("pick acme/web-console from repo dropdown: %v", err)
	}
	if app.activeTab().NewRepoIdx != 1 {
		t.Fatalf("expected NewRepoIdx 1, got %d", app.activeTab().NewRepoIdx)
	}

	if err := tester.Click("main ▾"); err != nil {
		t.Fatalf("open branch dropdown: %v", err)
	}
	if err := tester.Click("release/v2"); err != nil {
		t.Fatalf("pick release/v2 from branch dropdown: %v", err)
	}
	if app.activeTab().NewBranchIdx != 1 {
		t.Fatalf("expected NewBranchIdx 1, got %d", app.activeTab().NewBranchIdx)
	}
}

func TestCommitModalAndSingleSessionDelete(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Open Diff panel, then open Commit modal from its footer.
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("open Diff panel: %v", err)
	}
	if err := tester.Click("提交并推送"); err != nil {
		t.Fatalf("open commit modal: %v", err)
	}
	if !app.CommitModal.Open || app.CommitModal.Message == "" || !app.CommitModal.Push {
		t.Fatalf("expected commit modal open with default message and push=true, got %+v", app.CommitModal)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-commit-modal-zh.png"), tester.Image())
	}

	// Toggle Push off -> CTA switches to 仅提交 and closes modal cleanly.
	if err := tester.Click("提交后自动推送到远端"); err != nil {
		t.Fatalf("toggle push off: %v", err)
	}
	if app.CommitModal.Push {
		t.Fatalf("expected Push=false after toggling switch")
	}
	app.CommitModal.Message = "feat: add rate limiting middleware"
	if err := tester.Click("仅提交"); err != nil {
		t.Fatalf("click 仅提交: %v", err)
	}
	if app.CommitModal.Open {
		t.Fatalf("expected commit modal closed after submit")
	}

	// Add a 2nd session to api-rate-limit, then remove ONLY that single session
	// without deleting the original sibling session in the same worktree.
	before := len(app.threads())
	if err := tester.Click("在 api-rate-limit 新建会话"); err != nil {
		t.Fatalf("open sibling session tab: %v", err)
	}
	tab := app.activeTab()
	tab.NewPrompt = "补充单元测试"
	if err := tester.Click("在 api-rate-limit 启动"); err != nil {
		t.Fatalf("start sibling session: %v", err)
	}
	if len(app.threads()) != before+1 {
		t.Fatalf("expected %d threads, got %d", before+1, len(app.threads()))
	}
	// 2-step Confirm morph on removing a single sibling session.
	if err := tester.Click("移除会话 补充单元测试"); err != nil {
		t.Fatalf("arm remove single sibling session: %v", err)
	}
	if len(app.threads()) != before+1 {
		t.Fatalf("first click on remove session must only arm confirm morph, got %d", len(app.threads()))
	}
	if err := tester.Click("移除会话 补充单元测试"); err != nil {
		t.Fatalf("confirm remove single sibling session: %v", err)
	}
	if len(app.threads()) != before {
		t.Fatalf("expected only single session removed (%d remaining), got %d", before, len(app.threads()))
	}
	if app.threadByID("th-1") == nil {
		t.Fatalf("expected original worktree session th-1 to remain intact")
	}
}

func TestSidebarRepoCollapseAndExpand(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")

	// Clicking the repository header collapses its worktrees.
	if err := tester.Click("acme/api-server"); err != nil {
		t.Fatalf("click acme/api-server to collapse: %v", err)
	}
	if !app.repoCollapsed("repo-1") {
		t.Fatalf("expected repo-1 collapsed after clicking header")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-sidebar-repo-collapsed-zh.png"), tester.Image())
	}

	// Clicking again expands it back.
	if err := tester.Click("acme/api-server"); err != nil {
		t.Fatalf("click acme/api-server to expand: %v", err)
	}
	if app.repoCollapsed("repo-1") {
		t.Fatalf("expected repo-1 expanded after second click")
	}

	// Clicking a worktree card chevron collapses that single worktree card to 1 line.
	wtKey := normalizeWorktreeKey("repo-1", "~/code/api-server/.worktrees/api-rate-limit", "feat/api-rate-limit")
	if err := tester.Click("展开或折叠 Worktree api-rate-limit"); err != nil {
		t.Fatalf("collapse worktree card: %v", err)
	}
	if !app.worktreeCollapsed(wtKey) {
		t.Fatalf("expected worktree card %q collapsed", wtKey)
	}
	if err := tester.Click("展开或折叠 Worktree api-rate-limit"); err != nil {
		t.Fatalf("expand worktree card: %v", err)
	}
	if app.worktreeCollapsed(wtKey) {
		t.Fatalf("expected worktree card %q expanded", wtKey)
	}

	// Clicking the sidebar toggle collapses the entire left workspace panel and clears traffic lights.
	tester.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tester.SetLocale("zh-Hans")
	if err := tester.Click("切换侧边栏"); err != nil {
		t.Fatalf("collapse sidebar panel: %v", err)
	}
	if !app.SidebarHidden {
		t.Fatalf("expected SidebarHidden=true after clicking 切换侧边栏")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-sidebar-hidden-zh.png"), tester.Image())
	}
	if err := tester.Click("切换侧边栏"); err != nil {
		t.Fatalf("expand sidebar panel: %v", err)
	}
	if app.SidebarHidden {
		t.Fatalf("expected SidebarHidden=false after second click")
	}
}

func TestRepoNewWorktreeModalAndNavHistory(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	tester.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tester.SetLocale("zh-Hans")

	// Navigate th-1 -> th-2, then test Back & Forward titlebar arrows.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select th-2: %v", err)
	}
	if app.ActiveThreadID != "th-2" {
		t.Fatalf("expected ActiveThreadID th-2, got %q", app.ActiveThreadID)
	}
	if err := tester.Click("后退"); err != nil {
		t.Fatalf("click 后退: %v", err)
	}
	if app.ActiveThreadID != "th-1" {
		t.Fatalf("expected ActiveThreadID th-1 after Back, got %q", app.ActiveThreadID)
	}
	if err := tester.Click("前进"); err != nil {
		t.Fatalf("click 前进: %v", err)
	}
	if app.ActiveThreadID != "th-2" {
		t.Fatalf("expected ActiveThreadID th-2 after Forward, got %q", app.ActiveThreadID)
	}

	// Open the Orca-style "+ New Worktree" modal from acme/web-console's "+" button.
	before := len(app.threads())
	if err := tester.Click("在 acme/web-console 新建 Worktree"); err != nil {
		t.Fatalf("click repo + button: %v", err)
	}
	if !app.NewWorktree.Open || app.NewWorktree.RepoID != "repo-2" {
		t.Fatalf("expected NewWorktree modal open for repo-2, got %+v", app.NewWorktree)
	}

	// Open the base branch dropdown and pick release/v2.
	if err := tester.Click("基准分支 main"); err != nil {
		t.Fatalf("open base branch dropdown: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-new-worktree-branch-drop-zh.png"), tester.Image())
	}
	if err := tester.Click("release/v2"); err != nil {
		t.Fatalf("pick release/v2 from branch dropdown: %v", err)
	}
	if app.NewWorktree.BaseBranch != "release/v2" {
		t.Fatalf("expected BaseBranch release/v2, got %q", app.NewWorktree.BaseBranch)
	}

	// Open the Orca-style Agent selector, pick Antigravity -> Gemini 4 Neon -> XHigh.
	if err := tester.Click("Agent Claude"); err != nil {
		t.Fatalf("open agent selector: %v", err)
	}
	if err := tester.Click("Antigravity"); err != nil {
		t.Fatalf("switch vendor tab to Antigravity: %v", err)
	}
	if err := tester.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("pick Gemini 4 Neon: %v", err)
	}
	if err := tester.Click(app.t("model.effort.xhigh")); err != nil {
		t.Fatalf("pick XHigh effort: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-new-worktree-modal-zh.png"), tester.Image())
	}

	// Click outside the floating agent card to dismiss it cleanly while keeping the modal open.
	if err := tester.Click("Dismiss picker"); err != nil {
		t.Fatalf("dismiss floating agent card: %v", err)
	}
	if app.NewWorktree.AgentDropOpen || !app.NewWorktree.Open {
		t.Fatalf("expected agent card dismissed while modal stays open")
	}

	// Leave branch blank -> creates a clean codename branch under repo-2 with Antigravity Gemini 4 Neon XHigh.
	if err := tester.Click("以对话方式打开"); err != nil {
		t.Fatalf("click 以对话方式打开: %v", err)
	}
	if app.NewWorktree.Open || len(app.threads()) != before+1 {
		t.Fatalf("expected 1 new worktree thread created, got %d", len(app.threads()))
	}
	created := app.activeThread()
	if created.RepoID != "repo-2" || created.BaseBranch != "release/v2" || created.Provider != ProviderAntigravity || created.ModelID != "gemini-4-neon-xhigh" || created.Effort != "xhigh" || !strings.HasPrefix(created.Branch, "feat/") {
		t.Fatalf("unexpected created worktree thread: %+v", created)
	}
}

func TestStandaloneNewWorktreeCreatesAtConfiguredPathAndDefersTUI(t *testing.T) {
	gitPath := os.Getenv("PATH")
	mockCLIPath(t, ProviderClaude)
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+gitPath)

	repoDir := filepath.Join(t.TempDir(), "sample-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")

	wtRoot := filepath.Join(t.TempDir(), "wt-root")
	app := NewApp()
	app.DisableLiveTerminal()
	app.ShowOnboarding = false
	app.WorktreeRoot = wtRoot
	setTestRepos(t, app, Repo{ID: "r-real", Name: "org/sample-repo", Path: repoDir, BaseBranch: "main", Branches: []string{"main"}})
	clearTestThreads(app)
	app.resetChatPanes()

	var (
		mu          sync.Mutex
		openedDir   string
		existedWhen bool
		tuiDone     = make(chan struct{}, 1)
	)
	app.openAgentTerminal = func(dir string, command []string, env []string) (*terminal.Terminal, error) {
		st, err := os.Stat(dir)
		mu.Lock()
		openedDir = dir
		existedWhen = err == nil && st.IsDir()
		mu.Unlock()
		select {
		case tuiDone <- struct{}{}:
		default:
		}
		return nil, nil
	}

	tester := ui.NewTester(app.View, 1280, 820)
	tester.SetLocale("zh-Hans")
	if err := tester.Click("在 org/sample-repo 新建 Worktree"); err != nil {
		t.Fatalf("open new worktree modal: %v", err)
	}
	if err := tester.Click("以终端方式打开"); err != nil {
		t.Fatalf("submit modal with TUI: %v", err)
	}

	frameUntil(t, tester, "standalone worktree creation and deferred TUI launch", func() bool { return len(tuiDone) > 0 })
	mu.Lock()
	gotDir := openedDir
	gotExisted := existedWhen
	mu.Unlock()

	th := app.activeThread()
	if th == nil {
		t.Fatalf("expected active worktree thread")
	}
	if !strings.HasPrefix(th.WorktreePath, filepath.Join(wtRoot, "sample-repo")) {
		t.Fatalf("expected worktree under %s, got %q", filepath.Join(wtRoot, "sample-repo"), th.WorktreePath)
	}
	if !gotExisted {
		t.Fatalf("expected worktree directory %q to exist on disk BEFORE launching TUI (openedDir=%q)", th.WorktreePath, gotDir)
	}
	if gotDir != th.WorktreePath {
		t.Fatalf("expected TUI opened in %q, got %q", th.WorktreePath, gotDir)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "main")); err == nil {
		t.Fatalf("regression: stray relative directory <repo>/main was created")
	}
}

func TestNewWorktreeDropdownSearchInputsWork(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	if err := tester.Click("在 acme/web-console 新建 Worktree"); err != nil {
		t.Fatalf("open New Worktree modal: %v", err)
	}
	tester.Advance(260 * time.Millisecond)

	// 1. Open Base Branch dropdown and type into its search input.
	if err := tester.Click("基准分支 main"); err != nil {
		t.Fatalf("open base branch dropdown: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("搜索分支…"); err != nil {
		t.Fatalf("click branch search input: %v", err)
	}
	tester.Type("release")
	if app.NewWorktree.BranchSearch != "release" {
		t.Fatalf("expected BranchSearch='release', got %q (BranchName=%q)", app.NewWorktree.BranchSearch, app.NewWorktree.BranchName)
	}
	if tester.HasText("main") && !tester.HasText("release/v2") {
		t.Fatalf("expected branch list filtered to release/v2")
	}
	if err := tester.Click("release/v2"); err != nil {
		t.Fatalf("pick filtered release/v2: %v", err)
	}

	// 2. Open Agent & Model dropdown, type to filter, switch vendor tab, then type again.
	if err := tester.Click("Agent Claude"); err != nil {
		t.Fatalf("open agent dropdown: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("搜索 Claude 模型…"); err != nil {
		t.Fatalf("click model search input: %v", err)
	}
	tester.Type("opus")
	if app.NewWorktree.ModelSearch != "opus" {
		t.Fatalf("expected ModelSearch='opus', got %q (BranchName=%q)", app.NewWorktree.ModelSearch, app.NewWorktree.BranchName)
	}
	if err := tester.Click("Antigravity"); err != nil {
		t.Fatalf("switch vendor tab to Antigravity: %v", err)
	}
	if err := tester.Click("搜索 Antigravity 模型…"); err != nil {
		t.Fatalf("click Antigravity model search input: %v", err)
	}
	tester.Type("neon")
	if app.NewWorktree.ModelSearch != "neon" || !tester.HasText("Gemini 4 Neon") {
		t.Fatalf("expected Antigravity model search='neon' showing Gemini 4 Neon, got %q", app.NewWorktree.ModelSearch)
	}

	// Pressing Escape once closes only the dropdown, keeping New Worktree modal open.
	tester.Key(0, ui.KeyEscape)
	if app.NewWorktree.AgentDropOpen || !app.NewWorktree.Open {
		t.Fatalf("expected first Escape to close only dropdown, got dropOpen=%v modalOpen=%v", app.NewWorktree.AgentDropOpen, app.NewWorktree.Open)
	}
}

func TestDetachedWorktreeLabel(t *testing.T) {
	for _, theme := range []int{1, 2} {
		app := NewApp()
		app.DisableLiveTerminal()
		app.LocaleOverride = "en"
		app.ThemeMode = theme
		setTestRepos(t, app, Repo{ID: "repo", Path: "/mock/project", Name: "Example"})
		setTestThreads(app, &Thread{ID: "one", RepoID: "repo", WorktreePath: "/mock/checkout", Title: "First", Workspace: WorkspaceWorktree}, &Thread{ID: "two", RepoID: "repo", WorktreePath: "/mock/checkout", Title: "Second", Workspace: WorkspaceWorktree})
		groups := app.groupThreadsByWorktree(app.repos()[0], app.threads(), "")
		if len(groups) != 1 || groups[0].shortBranch != "checkout" {
			t.Fatalf("unexpected detached groups %+v", groups)
		}
		tester := ui.NewTester(app.View, 1200, 840)
		if err := tester.Click("Rename worktree checkout"); err != nil {
			t.Fatal(err)
		}
		app.sig.renameDraft.Set("Shared label")
		if err := tester.Click("Save"); err != nil {
			t.Fatal(err)
		}
		if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
			savePNG(t, filepath.Join(dir, fmt.Sprintf("worktree-%d.png", theme)), tester.Image())
		}
		groups = app.groupThreadsByWorktree(app.repos()[0], app.threads(), "")
		if groups[0].shortBranch != "Shared label" || groups[0].branch != "" || app.threads()[0].Title != "First" {
			t.Fatalf("renamed group %+v", groups[0])
		}
		if got := app.worktreeName(groups[0].key); got != "Shared label" {
			t.Fatalf("sidecar label = %q", got)
		}
		app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
		done := make(chan error, 1)
		app.savePreferencesAfter(func(err error) { done <- err })
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		saved, err := config.Load(app.PrefsPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(saved.Sidebar.WorktreeNames) != 0 {
			t.Fatalf("ephemeral worktree labels were persisted: %v", saved.Sidebar.WorktreeNames)
		}
	}
}
