package coveui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/config"

	"github.com/egoist/mygo/ui"
)

func TestSidebarScopedDisclosure(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		theme        int
	}{
		{"light", "en", 1},
		{"dark", "zh-Hans", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = tc.locale
			app.ThemeMode = tc.theme
			setTestRepos(t, app,
				Repo{ID: "repo-1", Name: "Example Project", Path: "/tmp/example-project"},
				Repo{ID: "repo-2", Name: "Example Library", Path: "/tmp/example-library"},
			)
			setTestThreads(app, &Thread{ID: "main", RepoID: "repo-1", Title: "Synthetic main session", Branch: "main", WorktreePath: "/tmp/example-project", Workspace: WorkspaceMainRepo, IsDemo: true}, &Thread{ID: "review", RepoID: "repo-1", Title: "Synthetic review session", Branch: "feat/review", WorktreePath: "/tmp/example-project/review", IsDemo: true}, &Thread{ID: "feature", RepoID: "repo-2", Title: "Synthetic feature session", Branch: "feat/example", WorktreePath: "/tmp/example-library/feature", IsDemo: true}, &Thread{ID: "pinned", Title: "Synthetic pinned chat", Workspace: WorkspaceQuick, Pinned: true, IsDemo: true}, &Thread{ID: "quick", Title: "Synthetic quick chat", Workspace: WorkspaceQuick, IsDemo: true})
			app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1"}}}}
			tester := ui.NewTester(app.View, 1200, 840)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("click %q: %v", label, err)
				}
			}
			checkVisible := func(visible bool, labels ...string) {
				t.Helper()
				for _, label := range labels {
					if got := tester.HasText(label); got != visible {
						t.Errorf("%q visible = %t, want %t", label, got, visible)
					}
				}
			}
			checkBeforeAdd := func(label, addLabel string) {
				t.Helper()
				button, hasButton := tester.Find(label)
				add, hasAdd := tester.Find(addLabel)
				if !hasButton || !hasAdd || button.X+button.W > add.X || button.Center().Y < add.Y || button.Center().Y > add.Y+add.H {
					t.Errorf("expected %q immediately before %q on the same row, got %+v and %+v", label, addLabel, button, add)
				}
			}

			projectName := map[string]any{"name": "Example Project"}
			worktreeName := map[string]any{"name": "review"}
			collapseProjects := app.t("sidebar.collapseProjects")
			expandProjects := app.t("sidebar.expandProjects")
			collapseRepo := app.tf("sidebar.collapseRepoSessions", projectName)
			expandRepo := app.tf("sidebar.expandRepoSessions", projectName)
			collapseWorktree := app.tf("sidebar.collapseWorktreeSessions", worktreeName)
			expandWorktree := app.tf("sidebar.expandWorktreeSessions", worktreeName)
			checkBeforeAdd(collapseProjects, app.t("sidebar.addRepoTitle"))
			checkBeforeAdd(collapseRepo, app.tf("sidebar.newWorktreeInRepo", projectName))
			checkBeforeAdd(collapseWorktree, app.tf("sidebar.newSessionInWorktree", map[string]any{"branch": "review"}))
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "cove-sidebar-projects-expanded-"+tc.name+".png"), tester.Image())
			}

			click(collapseWorktree)
			checkVisible(false, "Synthetic review session")
			checkVisible(true, "review", "Synthetic main session", "Synthetic feature session")
			click(expandWorktree)
			checkVisible(true, "Synthetic review session")

			click(collapseRepo)
			checkVisible(false, "Synthetic main session", "Synthetic review session")
			checkVisible(true, "review", "Synthetic feature session")
			click(expandRepo)
			checkVisible(true, "Synthetic main session", "Synthetic review session")

			click(collapseProjects)
			checkVisible(false, "Synthetic main session", "Synthetic review session", "Synthetic feature session")
			checkVisible(true, "Example Project", "Example Library", "Synthetic pinned chat", "Synthetic quick chat")
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "cove-sidebar-projects-collapsed-"+tc.name+".png"), tester.Image())
			}

			click(app.t("sidebar.searchPlaceholder"))
			tester.Type("synthetic feature")
			checkVisible(true, "Synthetic feature session")
			if _, ok := tester.Find(expandProjects); ok {
				t.Error("project disclosure should be hidden while search forces matched groups open")
			}
			click("Clear search")
			checkVisible(false, "Synthetic feature session")
			click(expandProjects)
			checkVisible(true, "Synthetic main session", "Synthetic review session", "Synthetic feature session")
			if got := app.activeTab().ThreadID; got != "" {
				t.Errorf("sidebar actions changed the active tab to thread %q", got)
			}
		})
	}
}

func TestSidebarPinProject(t *testing.T) {
	for _, tc := range []struct {
		locale string
		theme  int
	}{{"en", 1}, {"zh-Hans", 2}} {
		t.Run(tc.locale, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			prefs := config.DefaultPreferences()
			prefs.Onboarded = true
			prefs.Locale, prefs.ThemeMode = tc.locale, tc.theme
			prefs.Repos = []config.SavedRepo{
				{ID: "a", Name: "Mock A", Path: t.TempDir()},
				{ID: "b", Name: "Mock B", Path: t.TempDir(), NonGit: true},
				{ID: "c", Name: "Mock C", Path: t.TempDir()},
			}
			prefs.Threads = []config.SavedThread{
				{ID: "th-1", Title: "Nested session", RepoID: "c", Workspace: "main", Branch: "main", WorktreePath: prefs.Repos[2].Path},
				{ID: "th-2", Title: "Unpinned repo session", RepoID: "a", Workspace: "main", Branch: "main", WorktreePath: prefs.Repos[0].Path},
				{ID: "th-pin", Title: "Pinned quick chat", Workspace: "quick", Pinned: true},
			}
			open := func() (*App, *ui.Tester) {
				app := NewApp()
				app.DisableLiveTerminal()
				app.ApplyPreferences(path, prefs)
				return app, ui.NewTester(app.View, 1200, 840)
			}
			app, tester := open()
			defer func() { app.Close() }()
			checkOrder := func(labels ...string) {
				t.Helper()
				var y float32
				for _, label := range labels {
					rect, ok := tester.Find(label)
					if !ok || rect.Y <= y {
						t.Fatalf("expected %q after y=%v in %v, got %+v", label, y, labels, rect)
					}
					y = rect.Y
				}
			}
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			secPinned := app.t("sidebar.togglePinnedSection")
			secProjects := app.t("sidebar.toggleProjectsSection")
			secChats := app.t("sidebar.toggleChatsSection")

			checkOrder(secPinned, "Pinned quick chat", secProjects, "Mock A", "Unpinned repo session", "Mock B", "Mock C", "Nested session", secChats)

			// Pinning a project while Pinned is collapsed should expand Pinned and move the project into it.
			click(secPinned)
			if !app.PinnedSectionCollapsed {
				t.Fatal("expected Pinned section collapsed")
			}
			if err := tester.RightClick("Mock C"); err != nil {
				t.Fatal(err)
			}
			click(app.t("sidebar.pinRepo"))
			if app.PinnedSectionCollapsed {
				t.Fatal("pinning a project should expand a collapsed Pinned section")
			}
			checkOrder(secPinned, "Pinned quick chat", "Mock C", "Nested session", secProjects, "Mock A", "Unpinned repo session", "Mock B", secChats)
			if app.threads()[0].Pinned || app.repos()[0].ID != "a" {
				t.Fatal("pinning a project changed session pins or the underlying project order")
			}

			// Collapsing the Projects section or folding its tree must not hide or fold pinned projects.
			click(app.t("sidebar.collapseProjects"))
			if !tester.HasText("Nested session") || tester.HasText("Unpinned repo session") {
				t.Fatal("collapsing Projects tree should only fold unpinned projects")
			}
			click(app.t("sidebar.expandProjects"))
			if !tester.HasText("Unpinned repo session") {
				t.Fatal("expanding Projects tree should restore unpinned project sessions")
			}
			click(secProjects)
			if !tester.HasText("Mock C") || !tester.HasText("Nested session") || tester.HasText("Mock A") {
				t.Fatal("collapsing Projects section should keep pinned projects and their sessions visible")
			}
			click(secProjects)

			// Collapsing Pinned hides pinned projects and surfaces unread threads inside them.
			app.setThreadUnread(app.threadByID("th-1"), true)
			click(secPinned)
			rows, snap := app.buildSidebarRows(components.NewPalette(app.ThemeMode == 2))
			for _, row := range rows {
				if row.key == "repo-c" || row.key == "sess-th-1" || row.key == "pin-th-pin" {
					t.Fatalf("collapsing Pinned section should hide %q", row.key)
				}
			}
			if !rows[0].unread || len(snap.sectionThreads["Pinned"]) != 2 {
				t.Fatalf("collapsed Pinned section should track unread threads inside pinned projects, got unread=%v threads=%d", rows[0].unread, len(snap.sectionThreads["Pinned"]))
			}
			app.setThreadUnread(app.threadByID("th-1"), false)
			click(secPinned)

			// Pinning a second project places it in Pinned in original repo order.
			click(app.tf("sidebar.repoOptions", map[string]any{"name": "Mock B"}))
			click(app.t("sidebar.pinRepo"))
			checkOrder(secPinned, "Pinned quick chat", "Mock B", "Mock C", "Nested session", secProjects, "Mock A", "Unpinned repo session", secChats)

			// Pinning the last remaining project shows the all-projects-pinned empty state under Projects.
			click(app.tf("sidebar.repoOptions", map[string]any{"name": "Mock A"}))
			click(app.t("sidebar.pinRepo"))
			checkOrder(secPinned, "Pinned quick chat", "Mock A", "Mock B", "Mock C", "Nested session", secProjects, secChats)
			if !tester.HasText(app.t("sidebar.allProjectsPinned")) || tester.HasText(app.t("sidebar.emptyReposTitle")) {
				t.Fatal("expected Projects section to show all-projects-pinned hint when every project is pinned")
			}
			if err := tester.RightClick("Mock A"); err != nil {
				t.Fatal(err)
			}
			click(app.t("sidebar.unpinRepo"))
			checkOrder(secPinned, "Pinned quick chat", "Mock B", "Mock C", "Nested session", secProjects, "Mock A", secChats)

			app.Close()
			var err error
			prefs, err = config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			app, tester = open()
			checkOrder(secPinned, "Pinned quick chat", "Mock B", "Mock C", "Nested session", secProjects, "Mock A", secChats)
			for _, name := range []string{"Mock C", "Mock B"} {
				if err := tester.RightClick(name); err != nil {
					t.Fatal(err)
				}
				if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" && name == "Mock C" {
					tester.Advance(260 * time.Millisecond)
					savePNG(t, filepath.Join(dir, "cove-pinned-projects-"+tc.locale+".png"), tester.Image())
				}
				click(app.t("sidebar.unpinRepo"))
			}
			checkOrder(secPinned, "Pinned quick chat", secProjects, "Mock A", "Mock B", "Mock C", "Nested session", secChats)
		})
	}
}

func TestSidebarRestoresCollapseStateAcrossRestarts(t *testing.T) {
	for _, tc := range []struct {
		locale string
		theme  int
	}{{"en", 1}, {"zh-Hans", 2}} {
		t.Run(tc.locale, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			prefs := config.DefaultPreferences()
			prefs.Onboarded = true
			prefs.Locale = tc.locale
			prefs.ThemeMode = tc.theme
			prefs.Repos = []config.SavedRepo{{ID: "repo-1", Name: "mock-project", Path: t.TempDir()}}
			prefs.Threads = []config.SavedThread{
				{ID: "th-1", Title: "Active chat", Workspace: "quick"},
				{ID: "th-2", RepoID: "repo-1", Title: "Nested session", Branch: "feat/alpha", WorktreePath: t.TempDir()},
				{ID: "th-3", RepoID: "repo-1", Title: "Main session", Workspace: "main", Branch: "main", WorktreePath: prefs.Repos[0].Path},
			}
			open := func() (*App, *ui.Tester) {
				app := NewApp()
				app.DisableLiveTerminal()
				app.ApplyPreferences(path, prefs)
				return app, ui.NewTester(app.View, 1320, 840)
			}
			app, tester := open()
			restart := func() {
				t.Helper()
				app.Close()
				var err error
				prefs, err = config.Load(path)
				if err != nil {
					t.Fatal(err)
				}
				app, tester = open()
			}
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			fold := app.tf("sidebar.toggleWorktree", map[string]any{"branch": "alpha"})
			toggle := app.t("tab.toggleSidebarLabel")
			click(fold)
			click(app.tf("sidebar.toggleMainRepo", map[string]any{"name": "mock-project"}))
			click("mock-project")
			click(app.t("sidebar.togglePinnedSection"))
			click(app.t("sidebar.toggleProjectsSection"))
			click(app.t("sidebar.toggleChatsSection"))
			// Search temporarily reveals matching sessions even inside folded groups.
			app.SearchQuery = "session"
			app.Sync()
			tester.Frame()
			if !tester.HasText("Nested session") || !tester.HasText("Main session") {
				t.Fatal("search should reveal both matching sessions")
			}
			click(toggle)
			restart()
			if !app.SidebarHidden || !app.PinnedSectionCollapsed || !app.ProjectsSectionCollapsed || !app.ChatsSectionCollapsed {
				t.Fatalf("lost sidebar state: hidden=%v pinned=%v projects=%v chats=%v",
					app.SidebarHidden, app.PinnedSectionCollapsed, app.ProjectsSectionCollapsed, app.ChatsSectionCollapsed)
			}
			// Repository/worktree folds are ephemeral sidecars and intentionally
			// reset across restarts; only top-level sidebar presentation persists.
			if app.repoCollapsed("repo-1") {
				t.Fatal("ephemeral repository collapse state must not survive restart")
			}
			if sc := app.sidecarStore().repo("repo-1"); sc != nil && len(sc.CollapsedWorktrees) > 0 {
				t.Fatal("ephemeral worktree collapse state must not survive restart")
			}
			click(toggle)
			click(app.t("sidebar.toggleProjectsSection"))
			if !tester.HasText("Nested session") || !tester.HasText("Main session") {
				t.Fatal("repository and worktrees should start expanded after restart")
			}
			// In-session collapse still works and does not touch top-level sections.
			click("mock-project")
			if tester.HasText("Nested session") || tester.HasText("Main session") || !app.repoCollapsed("repo-1") {
				t.Fatal("collapsing repository should hide sessions in-session")
			}
			click("mock-project")
			if !tester.HasText("Nested session") || !tester.HasText("Main session") {
				t.Fatal("expanding repository should reveal sessions again")
			}
			app.Close()
		})
	}
}

func TestSidebarVirtualizesLongWorktree(t *testing.T) {
	for _, mode := range []int{1, 2} {
		t.Run(fmt.Sprintf("theme-%d", mode), func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = "en"
			app.ThemeMode = mode
			app.CompactDensity = mode == 2
			setTestRepos(t, app, Repo{ID: "mock", Name: "Mock project"}, Repo{ID: "other", Name: "Other project"})
			clearTestThreads(app)
			threads := make([]*Thread, 0, 250)
			for i := range 250 {
				id := fmt.Sprintf("mock-%03d", i)
				threads = append(threads, &Thread{
					ID: id, Title: "Session " + id, RepoID: "mock", Branch: "feat/shared",
					Provider: ProviderClaude, Status: StatusReady, IsDemo: true,
				})
			}
			setTestThreads(app, threads...)
			app.Panes = []*ChatPane{{ID: "pane", Tabs: []*ChatTab{{ID: "tab", ThreadID: app.threads()[0].ID}}}}
			tester := ui.NewTester(app.View, 1200, 760)
			pos, ok := tester.Find("Session mock-001")
			if !ok || tester.HasText("Session mock-125") || tester.HasText("Other project") {
				t.Fatal("sidebar should mount only sessions and projects near the viewport")
			}

			tester.Scroll(pos.Center(), 0, 50000)
			tester.Frame()
			last := app.threads()[len(app.threads())-1]
			if !tester.HasText(last.Title) || tester.HasText("Session mock-125") {
				t.Fatal("scrolling to the end should mount the last session and retire distant rows")
			}
			if err := tester.Click(last.Title); err != nil || app.activeTab().ThreadID != last.ID {
				t.Fatalf("select last visible session: %v", err)
			}
			if err := tester.RightClick("Other project"); err != nil || app.repoMenu.id != "other" {
				t.Fatalf("open repository menu after scrolling and selecting: %v", err)
			}
			tester.Key(0, ui.KeyEscape)
			app.SearchQuery = "mock-125"
			app.markSidebar()
			tester.Frame()
			if !tester.HasText("Session mock-125") || tester.HasText("Session mock-124") {
				t.Fatal("search should reveal a previously unmounted match")
			}
			if _, err := app.workspaceMutator().RenameThread(context.Background(), "mock-125", "Updated mock-125"); err != nil {
				t.Fatal(err)
			}
			app.markSidebar()
			tester.Frame()
			if !tester.HasText("Updated mock-125") || tester.HasText("Session mock-125") {
				t.Fatal("visible rows should reflect in-place thread changes")
			}
		})
	}
}

func TestSidebarSessionPRLink(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		themeMode int
	}{
		{"light", "en", 1},
		{"dark", "zh-Hans", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prURL = "https://github.com/example-owner/example-project/pull/42"
			const latestPRURL = "https://github.com/example-owner/example-library/pull/12"
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = tc.locale
			app.ThemeMode = tc.themeMode
			setTestRepos(t, app, Repo{ID: "repo-1", Name: "example-owner/example-project", Path: "/tmp/example-project"})
			active := &Thread{
				ID: "th-1", RepoID: "repo-1", Title: "Check build", Branch: "feat/example",
				WorktreePath: "/tmp/example-project/feature", Provider: ProviderClaude, ModelID: "claude-sonnet", Status: StatusReady, IsDemo: true,
			}
			reply := &Message{ID: "reply-3"}
			withPR := &Thread{
				ID: "th-2", RepoID: "repo-1", Title: "Add a long example session title", Branch: "feat/example",
				WorktreePath: active.WorktreePath, Provider: ProviderCodex, ModelID: "gpt-6.2", Status: StatusRunning, IsDemo: true,
				Messages: []*Message{
					{ID: "reply-1", CreatedPR: &PRBadge{Number: "17", URL: "https://github.com/example-owner/example-project/pull/17"}},
					{ID: "reply-2", CreatedPR: &PRBadge{Number: "28"}},
					{ID: "ref-1", IsUser: true, Text: "Related PR: https://github.com/example-owner/example-project/pull/99"},
					reply,
				},
			}
			setTestThreads(app, active, withPR)
			app.Panes = []*ChatPane{{ID: "pane-1", Tabs: []*ChatTab{{ID: "tab-1", ThreadID: active.ID}}}}
			var openedURL string
			app.openURLFunc = func(url string) { openedURL = url }
			tester := ui.NewTester(app.View, 1200, 760)
			if !tester.HasText("#17") || tester.HasText("#28") || tester.HasText("#99") {
				t.Fatalf("sidebar should show only the previously recorded PR with a link, got %q", tester.Texts())
			}

			app.applyDesktopEventForTest(withPR, reply, agent.Event{
				Kind: agent.EventToolStart, ToolID: "create-pr", ToolCommand: "gh pr create --fill",
			}, nil, false)
			exitCode := 0
			app.applyDesktopEventForTest(withPR, reply, agent.Event{
				Kind: agent.EventToolEnd, ToolID: "create-pr", ToolExitCode: &exitCode, ToolDetail: prURL,
			}, nil, false)
			tester.Frame()
			prRect, hasPR := tester.Find("#42")
			modelRect, hasModel := tester.Find("gpt-6.2")
			if !hasPR || !hasModel || prRect.X+prRect.W > modelRect.X || tester.HasText("#17") {
				t.Fatal("latest PR should appear before the model tag as soon as creation finishes")
			}

			app.applyDesktopEventForTest(withPR, reply, agent.Event{
				Kind: agent.EventToolEnd, ToolID: "create-second-pr", ToolCommand: "gh pr create --fill",
				ToolExitCode: &exitCode, ToolDetail: latestPRURL,
			}, nil, false)
			app.applyDesktopEventForTest(withPR, reply, agent.Event{
				Kind: agent.EventToolEnd, ToolID: "view-older-pr", ToolCommand: "gh pr view 42 --json url --jq .url",
				ToolExitCode: &exitCode, ToolDetail: prURL,
			}, nil, false)
			tester.Frame()
			if !tester.HasText("#12") || tester.HasText("#42") {
				t.Fatal("the sidebar should show only the latest created PR, even within the same reply")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "cove-sidebar-pr-"+tc.name+".png"), tester.Image())
			}

			divider, ok := tester.Find("Divider")
			if !ok {
				t.Fatal("could not find the sidebar divider")
			}
			widePoint := divider.Center()
			narrowPoint := ui.Point{X: widePoint.X - 36, Y: widePoint.Y}
			wideWidth := app.SidebarWidth
			tester.Drag(widePoint, narrowPoint)
			if app.SidebarWidth >= wideWidth {
				t.Fatal("dragging the sidebar divider did not narrow the sidebar")
			}
			prRect, hasPR = tester.Find("#12")
			if !hasPR || tester.HasText("gpt-6.2") || !tester.HasText("sonnet") {
				t.Fatal("narrow sidebar should keep the PR link and hide the model only on the row with a PR")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "cove-sidebar-pr-narrow-"+tc.name+".png"), tester.Image())
			}

			tester.ClickAt(prRect.Center())
			if openedURL != latestPRURL {
				t.Fatalf("clicking the PR opened %q, want %q", openedURL, latestPRURL)
			}
			if got := app.activeTab().ThreadID; got != active.ID {
				t.Fatalf("clicking the PR switched to session %q", got)
			}
			divider, ok = tester.Find("Divider")
			if !ok {
				t.Fatal("could not find the narrowed sidebar divider")
			}
			widerPoint := ui.Point{X: widePoint.X + 12, Y: widePoint.Y}
			tester.Drag(divider.Center(), widerPoint)
			if app.SidebarWidth <= wideWidth || !tester.HasText("gpt-6.2") || !tester.HasText("#12") {
				t.Fatalf("widening the sidebar should restore the model beside the PR link, width %.1f (initial %.1f)", app.SidebarWidth, wideWidth)
			}
			if err := tester.Click(withPR.Title); err != nil {
				t.Fatalf("click session: %v", err)
			}
			if got := app.activeTab().ThreadID; got != withPR.ID {
				t.Fatalf("clicking the session selected %q, want %q", got, withPR.ID)
			}
		})
	}
}

func TestSidebarSessionRowFullHitArea(t *testing.T) {
	for _, tc := range []struct {
		name      string
		themeMode int
	}{
		{"light", 1},
		{"dark", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			app.LocaleOverride = "en"
			app.ThemeMode = tc.themeMode
			setTestRepos(t, app, Repo{
				ID:         "repo-1",
				Name:       "example/workspace",
				Path:       "/tmp/example-workspace",
				BaseBranch: "main",
			})
			setTestThreads(app, &Thread{
				ID:           "th-1",
				RepoID:       "repo-1",
				Title:        "Active session",
				Branch:       "feat/alpha",
				BaseBranch:   "main",
				WorktreePath: "/tmp/example-workspace/.worktrees/alpha",
				Provider:     ProviderAntigravity,
				ModelID:      "gemini-4-neon",
				ModelLabel:   "Gemini 4 Neon",
				Status:       StatusReady,
				IsDemo:       true,
			}, &Thread{
				ID:           "th-2",
				RepoID:       "repo-1",
				Title:        "Second session",
				Branch:       "main",
				BaseBranch:   "main",
				WorktreePath: "/tmp/example-workspace",
				Workspace:    WorkspaceMainRepo,
				Provider:     ProviderAntigravity,
				ModelID:      "gemini-4-neon",
				ModelLabel:   "Gemini 4 Neon",
				Status:       StatusReady,
				IsDemo:       true,
			})
			app.Panes = []*ChatPane{{
				ID:        "pane-1",
				ActiveTab: 0,
				Tabs:      []*ChatTab{{ID: "tab-1", ThreadID: "th-1"}},
			}}
			app.FocusedPane = 0

			tester := ui.NewTester(app.View, 1200, 760)

			rowRect, ok := tester.Find("Second session")
			if !ok {
				t.Fatalf("could not find Second session row")
			}
			pinLabel := app.tf("sidebar.pinSession", map[string]any{"title": "Second session"})
			pinRect, ok := tester.Find(pinLabel)
			if !ok {
				t.Fatalf("could not find pin button %q", pinLabel)
			}
			// Outer session card wraps the 18px pin button plus 5px vertical padding and 1px border on both sides (~30px total).
			if rowRect.H < pinRect.H+8 {
				t.Fatalf("expected session clickable row height to include card padding (>= %.1f), got %.1f", pinRect.H+8, rowRect.H)
			}

			// Clicking the top padding, bottom padding, left padding, and right-side model tag ("neon")
			// must all select the session.
			modelTagPt := ui.Point{X: pinRect.X - 10, Y: pinRect.Y + pinRect.H/2}
			targets := []struct {
				name string
				pt   ui.Point
			}{
				{"top padding", ui.Point{X: rowRect.X + 24, Y: rowRect.Y + 2}},
				{"bottom padding", ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H - 2}},
				{"left padding", ui.Point{X: rowRect.X + 2, Y: rowRect.Y + rowRect.H/2}},
				{"right model tag", modelTagPt},
			}
			for _, target := range targets {
				app.selectThread("th-1")
				app.Sync()
				tester.Frame()
				if app.activeTab().ThreadID != "th-1" {
					t.Fatalf("reset to th-1 failed")
				}
				tester.ClickAt(target.pt)
				if got := app.activeTab().ThreadID; got != "th-2" {
					t.Errorf("clicking %s at (%.1f, %.1f) did not select th-2 (active=%q, rowRect=%+v, pinRect=%+v)", target.name, target.pt.X, target.pt.Y, got, rowRect, pinRect)
				}
			}

			// Clicking the inner pin button on an inactive row must pin without switching the active thread.
			app.selectThread("th-1")
			app.Sync()
			tester.Frame()
			if err := tester.Click(pinLabel); err != nil {
				t.Fatalf("click pin button: %v", err)
			}
			if !app.threads()[1].Pinned {
				t.Fatalf("expected th-2 to be pinned after clicking pin button")
			}
			if got := app.activeTab().ThreadID; got != "th-1" {
				t.Fatalf("clicking pin button must not select th-2 (active=%q)", got)
			}

			// Clicking the inner remove button on an inactive row must arm removal without switching the active thread.
			rmLabel := app.tf("sidebar.removeSession", map[string]any{"title": "Second session"})
			if err := tester.Click(rmLabel); err != nil {
				t.Fatalf("click remove button: %v", err)
			}
			if !app.isConfirmArmed("sess-rm-th-2") && !app.isConfirmArmed("pin-rm-th-2") {
				t.Fatalf("expected remove confirmation armed after clicking remove button")
			}
			if got := app.activeTab().ThreadID; got != "th-1" {
				t.Fatalf("clicking remove button must not select th-2 (active=%q)", got)
			}
		})
	}
}

func TestSidebarWorktreeAndRepoRowFullHitArea(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.LocaleOverride = "en"
	setTestRepos(t, app, Repo{
		ID:         "repo-1",
		Name:       "example/workspace",
		Path:       "/tmp/example-workspace",
		BaseBranch: "main",
	})
	setTestThreads(app, &Thread{
		ID:           "th-1",
		RepoID:       "repo-1",
		Title:        "First session",
		Branch:       "feat/alpha",
		BaseBranch:   "main",
		WorktreePath: "/tmp/example-workspace/.worktrees/alpha",
		Provider:     ProviderClaude,
		Status:       StatusReady,
		IsDemo:       true,
	}, &Thread{
		ID:           "th-2",
		RepoID:       "repo-1",
		Title:        "Second session",
		Branch:       "feat/beta",
		BaseBranch:   "main",
		WorktreePath: "/tmp/example-workspace/.worktrees/beta",
		Provider:     ProviderClaude,
		Status:       StatusReady,
		IsDemo:       true,
		Files:        []*DiffFile{{Path: "a.go", Added: 12, Deleted: 3}},
	})
	app.Panes = []*ChatPane{{
		ID:        "pane-1",
		ActiveTab: 0,
		Tabs:      []*ChatTab{{ID: "tab-1", ThreadID: "th-1"}},
	}}
	app.FocusedPane = 0

	tester := ui.NewTester(app.View, 1200, 760)

	// Clicking the top padding and right-side diff stat ("+12") on the beta worktree header row must select th-2.
	wtRect, ok := tester.Find("beta")
	if !ok {
		t.Fatalf("could not find beta worktree row")
	}
	diffRect, ok := tester.Find("+12")
	if !ok {
		t.Fatalf("could not find worktree diff stat '+12'")
	}
	for _, tc := range []struct {
		name string
		pt   ui.Point
	}{
		{"worktree top edge", ui.Point{X: wtRect.X + 40, Y: wtRect.Y + 1}},
		{"worktree diff stat", diffRect.Center()},
	} {
		app.selectThread("th-1")
		app.Sync()
		tester.Frame()
		tester.ClickAt(tc.pt)
		if got := app.activeTab().ThreadID; got != "th-2" {
			t.Fatalf("clicking %s did not select th-2 (active=%q)", tc.name, got)
		}
	}

	// Clicking the worktree fold chevron must collapse without switching the active thread.
	app.selectThread("th-1")
	app.Sync()
	tester.Frame()
	foldLabel := app.tf("sidebar.toggleWorktree", map[string]any{"branch": "beta"})
	if err := tester.Click(foldLabel); err != nil {
		t.Fatalf("click fold chevron: %v", err)
	}
	wtKey := normalizeWorktreeKey("repo-1", "/tmp/example-workspace/.worktrees/beta", "feat/beta")
	if !app.worktreeCollapsed(wtKey) {
		t.Fatalf("expected beta worktree collapsed after clicking chevron")
	}
	if got := app.activeTab().ThreadID; got != "th-1" {
		t.Fatalf("clicking worktree chevron must not switch active thread (active=%q)", got)
	}

	// Clicking the top edge and right-side worktree count ("2") on the repo header row must toggle RepoCollapsed.
	repoRect, ok := tester.Find("example/workspace")
	if !ok {
		t.Fatalf("could not find repo header")
	}
	addWtLabel := app.tf("sidebar.newWorktreeInRepo", map[string]any{"name": "example/workspace"})
	addWtRect, ok := tester.Find(addWtLabel)
	if !ok {
		t.Fatalf("could not find add worktree button")
	}
	countPt := ui.Point{X: addWtRect.X + addWtRect.W + 6, Y: addWtRect.Y + addWtRect.H/2}
	topEdgePt := ui.Point{X: repoRect.X + 24, Y: repoRect.Y + 1}

	tester.ClickAt(topEdgePt)
	if !app.repoCollapsed("repo-1") {
		t.Fatalf("clicking repo header top edge at (%.1f, %.1f) did not collapse repo-1", topEdgePt.X, topEdgePt.Y)
	}
	tester.ClickAt(countPt)
	if app.repoCollapsed("repo-1") {
		t.Fatalf("clicking repo worktree count at (%.1f, %.1f) did not expand repo-1 (repoRect=%+v, addWtRect=%+v)", countPt.X, countPt.Y, repoRect, addWtRect)
	}

	// Right-clicking the right-side worktree count on the repo header must open the repo menu.
	tester.RightClickAt(countPt)
	if app.repoMenu.id != "repo-1" {
		t.Fatalf("right-clicking repo worktree count at (%.1f, %.1f) did not open repo menu", countPt.X, countPt.Y)
	}
	tester.Key(0, ui.KeyEscape)

	// Clicking the inner "+" button on the repo header must open the New Worktree modal without collapsing the repo.
	if err := tester.Click(addWtLabel); err != nil {
		t.Fatalf("click add worktree button: %v", err)
	}
	if app.repoCollapsed("repo-1") {
		t.Fatalf("clicking '+' button must not collapse repo-1")
	}
	if !app.NewWorktree.Open {
		t.Fatalf("expected New Worktree modal open after clicking '+' button")
	}
}

func TestProjectDisplayName(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.LocaleOverride = "en"
	dir := t.TempDir()
	setTestRepos(t, app, Repo{ID: "example", Path: dir, Name: "Imported", NonGit: true})
	clearTestThreads(app)
	if r, err := app.AddLocalRepo(dir); err != nil || r.Name != "Imported" {
		t.Errorf("refresh: %+v %v", r, err)
	}
	tester := ui.NewTester(app.View, 1200, 840)
	if err := tester.RightClick(app.repos()[0].Name); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Rename"); err != nil {
		t.Fatal(err)
	}
	app.sig.renameDraft.Set("Chosen")
	if err := tester.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if r, err := app.AddLocalRepo(dir); err != nil || r.Name != "Chosen" {
		t.Fatalf("after rename: %+v %v", r, err)
	}
}
