package coveui

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/components"
	"cove/internal/config"
	"cove/internal/i18n"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestFirstLaunchOnboardingFlow(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "cove", "preferences.json")
	prefs, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load default prefs: %v", err)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ThemeMode = 1
	app.ApplyPreferences(prefsPath, prefs)

	if !app.ShowOnboarding || app.OnboardingStep != 0 || app.LocaleOverride != "" {
		t.Fatalf("expected initial onboarding step 0 with follow-system locale, got show=%v step=%d locale=%q", app.ShowOnboarding, app.OnboardingStep, app.LocaleOverride)
	}

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("zh-Hans")

	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-onboarding-step1-zh.png"), tester.Image())
	}

	// Switch explicitly to Japanese and English on Step 1 and verify live UI update.
	if err := tester.Click("日本語"); err != nil {
		t.Fatalf("click 日本語 option: %v", err)
	}
	if app.LocaleOverride != "ja" {
		t.Fatalf("expected LocaleOverride ja, got %q", app.LocaleOverride)
	}
	if err := tester.Click("English"); err != nil {
		t.Fatalf("click English option: %v", err)
	}
	if app.LocaleOverride != "en" {
		t.Fatalf("expected LocaleOverride en, got %q", app.LocaleOverride)
	}

	// Switch back to Follow System (default) before advancing.
	if err := tester.Click("Follow System"); err != nil {
		t.Fatalf("click Follow System: %v", err)
	}
	if app.LocaleOverride != "" {
		t.Fatalf("expected LocaleOverride empty (follow system), got %q", app.LocaleOverride)
	}

	// Advance to Step 2 (Agent multi-select).
	if err := tester.Click("继续"); err != nil {
		t.Fatalf("click 继续: %v", err)
	}
	if app.OnboardingStep != 1 {
		t.Fatalf("expected OnboardingStep 1, got %d", app.OnboardingStep)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-onboarding-step2-zh.png"), tester.Image())
		app.ThemeMode = 2
		_ = tester.Click("Codex") // toggle off Codex to show partial multi-select in dark mode
		savePNG(t, filepath.Join(dir, "cove-onboarding-step2-dark.png"), tester.Image())
	} else {
		if err := tester.Click("Codex"); err != nil {
			t.Fatalf("toggle Codex off: %v", err)
		}
	}

	// All other agents should remain enabled after toggling off Codex.
	if app.EnabledAgents[ProviderCodex] || !app.EnabledAgents[ProviderClaude] || !app.EnabledAgents[ProviderAntigravity] || !app.EnabledAgents[ProviderOpenCode] || !app.EnabledAgents[ProviderHermes] || !app.EnabledAgents[ProviderZCode] || !app.EnabledAgents[ProviderPi] || !app.EnabledAgents[ProviderMiMoCode] || !app.EnabledAgents[ProviderKimi] || !app.EnabledAgents[ProviderDSH] || !app.EnabledAgents[ProviderDroid] {
		t.Fatalf("unexpected enabled agents map: %+v", app.EnabledAgents)
	}

	// Finish onboarding and verify workspace opens + preferences persisted.
	if err := tester.Click("进入 Cove (10)"); err != nil {
		t.Fatalf("click 进入 Cove (10): %v", err)
	}
	if app.ShowOnboarding {
		t.Fatalf("expected ShowOnboarding false after completion")
	}
	if got := len(app.enabledModels()); got != 10 {
		t.Fatalf("expected 10 enabled models, got %d", got)
	}

	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("reload saved prefs: %v", err)
	}
	if !saved.Onboarded || saved.Locale != "" || len(saved.EnabledAgents) != 10 {
		t.Fatalf("unexpected persisted prefs: %+v", saved)
	}
}

func TestLiveRuntimeStripsMockDataAndShowsEmptyState(t *testing.T) {
	mockCLIPath(t)
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ThemeMode = 1
	app.HookPort = "0"
	app.EnableLiveRuntime()
	defer app.Close()

	if len(app.repos()) != 0 || len(app.threads()) != 0 {
		t.Fatalf("expected zero mock repos/threads after EnableLiveRuntime, got repos=%d threads=%d", len(app.repos()), len(app.threads()))
	}

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("zh-Hans")
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-live-empty-zh.png"), tester.Image())
	}
	// Sim Hook button must not be shown in live desktop runtime.
	if err := tester.Click("模拟 Hook"); err == nil {
		t.Fatalf("expected 模拟 Hook button to be hidden in live runtime")
	}
}

func TestEmptyWorkspaceSubtitleCentersWrappedText(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locale string
		dark   bool
	}{
		{name: "light-en", locale: "en"},
		{name: "dark-en", locale: "en", dark: true},
		{name: "light-zh", locale: "zh-Hans"},
		{name: "dark-zh", locale: "zh-Hans", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.clearDemoData()
			tester.Frame()
			frame := tester.Image()
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "cove-empty-"+tc.name+".png"), frame)
			}
			subtitle := i18n.T(tc.locale, "blank.noRepoSubtitle")
			bounds, ok := tester.Find(subtitle)
			if !ok {
				t.Fatal("empty workspace subtitle was not rendered")
			}

			// Use the same fonts and geometry so fallback glyphs cannot skew an estimated center.
			pal := components.NewPalette(tc.dark)
			zoom := app.uiCtx.Zoom()
			reference := func(align style.Alignment) *image.RGBA {
				ref := ui.NewTester(func() {
					c := ui.Current()
					c.SetTheme(components.UITheme(pal))
					c.SetZoom(zoom)
					ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Background), style.Font(components.UIFont), style.FontWeight(components.WeightRegular), style.LetterSpacing(components.TrackingBody)).Children(func() {
						// Find returns window DIPs. Style lengths use content DIPs.
						ui.Text(subtitle).Style(style.Position(style.Absolute), style.Left(bounds.X/zoom), style.Top(bounds.Y/zoom), style.Width(bounds.W/zoom), style.FontSize(12), style.TextColor(pal.TextMuted), style.TextAlign(align))
					})
				}, float32(frame.Bounds().Dx()), float32(frame.Bounds().Dy()))
				ref.SetLocale(tc.locale)
				return ref.Image()
			}
			region := image.Rect(int(bounds.X), int(bounds.Y), int(bounds.X+bounds.W), int(bounds.Y+bounds.H))
			centered, start := reference(style.Center), reference(style.Start)
			matches := func(a, b *image.RGBA) bool {
				for y := region.Min.Y; y < region.Max.Y; y++ {
					for x := region.Min.X; x < region.Max.X; x++ {
						if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
							return false
						}
					}
				}
				return true
			}
			if matches(centered, start) {
				t.Fatal("expected visibly different centered and start-aligned subtitles")
			}
			if !matches(frame, centered) {
				t.Error("subtitle does not match the centered render")
			}
		})
	}
}

func TestWorkspaceTitleBar(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			app, tester := newHeadlessApp(locale == "zh-Hans", locale)
			t.Cleanup(app.Close)
			bar := ui.TitleBar{Height: 40, Left: 78}
			tester.SetTitleBar(bar)
			checkStrip := func(state string) {
				t.Helper()
				img := tester.Image()
				if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "chrome-"+locale+"-"+state+".png"), img.SubImage(image.Rect(0, 0, 530, 310)))
				}
				// The native controls overlay this strip, including the edge of the rail.
				for x := 1; x < int(bar.Left); x++ {
					if img.At(x, 20) != img.At(0, 20) {
						t.Errorf("%s: title bar interrupted at x=%d", state, x)
						break
					}
				}
			}
			checkStrip("expanded")
			label := app.t("tab.toggleSidebarLabel")
			back, b := tester.Find(app.t("sidebar.navBack"))
			forward, f := tester.Find(app.t("sidebar.navForward"))
			toggle, ok := tester.Find(label)
			if !b || !f || !ok || back.X < bar.Left || back.X > bar.Left+12 || forward.X < back.X+back.W || toggle.X < forward.X+forward.W {
				t.Errorf("expected history next to window controls, then sidebar toggle: back=%v forward=%v toggle=%v", back, forward, toggle)
			}
			if err := tester.Click(label); err != nil {
				t.Fatal(err)
			}
			tester.Advance(400 * time.Millisecond)
			checkStrip("collapsed")
			if show, ok := tester.Find(label); !app.SidebarHidden || !ok || show.X < bar.Left || show.X > bar.Left+12 {
				t.Errorf("expected collapsed sidebar toggle next to window controls, got %v", show)
			}
			if err := tester.Click(label); err != nil || app.SidebarHidden {
				t.Fatalf("reopen sidebar: %v", err)
			}
			for _, page := range []string{"agents", "inbox"} {
				app.setActivePage(page)
				tester.Frame()
				checkStrip(page + "-expanded")
				pBack, pb := tester.Find(app.t("sidebar.navBack"))
				pFwd, pf := tester.Find(app.t("sidebar.navForward"))
				pToggle, pok := tester.Find(label)
				if !pb || !pf || !pok || pBack.X < bar.Left || pBack.X > bar.Left+12 || pFwd.X < pBack.X+pBack.W || pToggle.X < pFwd.X+pFwd.W {
					t.Errorf("%s: expected history next to window controls, then sidebar toggle: back=%v forward=%v toggle=%v", page, pBack, pFwd, pToggle)
				}
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
				tester.Advance(400 * time.Millisecond)
				checkStrip(page + "-collapsed")
				if show, ok := tester.Find(label); !ok || show.X < bar.Left || show.X > bar.Left+12 {
					t.Errorf("%s: expected collapsed sidebar toggle next to window controls, got %v", page, show)
				}
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
				tester.Advance(400 * time.Millisecond)
			}
			// Navigate back from inbox -> agents -> workspace, then forward to agents.
			if err := tester.Click(app.t("sidebar.navBack")); err != nil || app.activePage != "agents" {
				t.Fatalf("expected back from inbox to agents, got page=%q err=%v", app.activePage, err)
			}
			if err := tester.Click(app.t("sidebar.navBack")); err != nil || app.activePage != "" {
				t.Fatalf("expected back from agents to workspace, got page=%q err=%v", app.activePage, err)
			}
			if err := tester.Click(app.t("sidebar.navForward")); err != nil || app.activePage != "agents" {
				t.Fatalf("expected forward from workspace to agents, got page=%q err=%v", app.activePage, err)
			}
		})
	}
}

func TestNavRailTooltipsAvoidTitleBar(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locale string
		dark   bool
	}{
		{"zh-light", "zh-Hans", false},
		{"en-dark", "en", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			t.Cleanup(app.Close)
			bar := ui.TitleBar{Height: 40, Left: 78}
			tester.SetTitleBar(bar)

			railLabels := []string{
				app.t("app.menu.workspace"),
				app.t("agents.title"),
				app.t("inbox.title"),
				app.t("quota.shortcut"),
				app.t("settings.title"),
			}
			for i, label := range railLabels {
				btn, ok := tester.Find(label)
				if !ok {
					t.Fatalf("nav rail button %q not found", label)
				}
				tester.MoveTo(btn.Center())
				if i == 0 {
					tester.Advance(time.Second)
				}
				tester.Frame()

				tip, ok := tester.AccessByRole(ui.RoleTooltip, "")
				if !ok {
					t.Fatalf("expected tooltip for nav rail button %q", label)
				}
				if tip.Bounds.X < btn.X+btn.W {
					t.Fatalf("%q tooltip should open to the right of rail button: tip=%+v btn=%+v", label, tip.Bounds, btn)
				}
				if tip.Bounds.Y < bar.Height {
					t.Fatalf("%q tooltip overlaps native title bar (bar.Height=%v): tip=%+v", label, bar.Height, tip.Bounds)
				}
				if i == 0 {
					if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
						savePNG(t, filepath.Join(dir, "nav-rail-tooltip-"+tc.name+".png"), tester.Image().SubImage(image.Rect(0, 0, 360, 260)))
					}
				}
			}

			// Clicking the usage icon opens its popover and suppresses the tooltip.
			usageBtn, ok := tester.Find(app.t("quota.shortcut"))
			if !ok {
				t.Fatal("usage button not found")
			}
			if err := tester.Click(app.t("quota.shortcut")); err != nil {
				t.Fatalf("click usage button: %v", err)
			}
			tester.MoveTo(usageBtn.Center())
			tester.Advance(time.Second)
			tester.Frame()
			if tip, ok := tester.AccessByRole(ui.RoleTooltip, ""); ok {
				t.Fatalf("expected tooltip hidden while quota popover is open, got %+v", tip.Bounds)
			}
		})
	}
}

func TestDesktopTitleBarInsets(t *testing.T) {
	for _, tc := range []struct {
		name        string
		left, right float32
	}{
		{"windows", 0, 138},
		{"linux-right", 0, 112},
		{"linux-left", 126, 0},
		{"linux-both", 126, 64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(true, "en")
			t.Cleanup(app.Close)
			tester.SetTitleBar(ui.TitleBar{Height: 40, Bottom: 40, Left: tc.left, Right: tc.right})
			width := float32(1320)
			resize := func(w float32) {
				width = w
				tester.Resize(w, 840)
				// Element.Size publishes the new panel width after the resize frame.
				tester.Frame()
			}
			check := func(key string) {
				t.Helper()
				r, ok := tester.Find(app.t(key))
				if !ok || r.X+r.W > width || r.Y < 40 && (r.X < tc.left || r.X+r.W > width-tc.right) {
					t.Errorf("%s: %s overlaps window controls or missing: %v", app.activePage, key, r)
				}
			}
			capture := func(state string) {
				if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "chrome-"+tc.name+"-"+state+".png"), tester.Image().SubImage(image.Rect(0, 0, int(width), 130)))
				}
			}
			app.ShowDiff = true
			app.Sync()
			tester.Advance(400 * time.Millisecond)
			check("diff.closePanel")
			capture("diff")
			resize(880)
			check("diff.closePanel")
			capture("diff-small")
			resize(1320)
			app.ShowDiff = false
			app.Sync()
			tester.Frame()
			check("sidebar.navBack")
			check("tab.toggleThemeLabel")
			capture("workspace")
			if err := tester.Click(app.t("tab.splitChatLabel")); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			check("tab.splitChatLabel")
			capture("split")
			resize(880)
			check("tab.splitChatLabel")
			newTab := "Tab " + app.tabTitle(app.lang(), app.Panes[1].Tabs[0])
			if err := tester.Click(newTab); err != nil {
				t.Fatalf("split tab unreachable: %v", err)
			}
			if err := tester.Click(newTab); err != nil {
				t.Fatalf("split tab shifted after focus: %v", err)
			}
			capture("split-small")
			resize(1320)
			for _, page := range []string{"agents", "inbox"} {
				app.setActivePage(page)
				tester.Frame()
				capture(page)
				if page == "agents" {
					check("settings.agents.redetect")
				}
				if err := tester.Click(app.t("tab.toggleSidebarLabel")); err != nil {
					t.Fatal(err)
				}
				check("tab.toggleSidebarLabel")
				check("sidebar.navBack")
				if page == "agents" {
					check("settings.agents.redetect")
				}
			}
		})
	}
}

func TestHiddenTitleBarLayout(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	tester.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tester.SetLocale("zh-Hans")
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-hidden-titlebar-dark-zh.png"), tester.Image())
	}
	app.OpenSettings()
	tester.SetLocale("zh-Hans")
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-hidden-titlebar-settings-zh.png"), tester.Image())
	}
}

func TestDiffPanelHiddenByDefault(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	if app.ShowDiff {
		t.Fatalf("expected Diff panel hidden by default")
	}
	if _, ok := tester.Find("提交并推送"); ok {
		t.Fatalf("expected Diff panel footer hidden before opening Diff")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-default-no-diff-zh.png"), tester.Image())
	}

	// Clicking the Diff pill opens the panel; Cmd+D hides it again.
	if err := tester.Click("Diff 2"); err != nil {
		t.Fatalf("click Diff 2 to open Diff panel: %v", err)
	}
	if !app.ShowDiff {
		t.Fatalf("expected ShowDiff=true after clicking Diff 2")
	}
	if _, ok := tester.Find("提交并推送"); !ok {
		t.Fatalf("expected Diff panel footer visible after opening Diff")
	}
	tester.Key(ui.Cmd, ui.KeyD)
	if app.ShowDiff {
		t.Fatalf("expected Cmd+D to hide Diff panel again")
	}
}

func TestWorkspaceKeyboardShortcutsAndMicroInteractions(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// 1. Cmd+2 switches to second tab; Cmd+1 returns to first tab.
	pane := app.focusedPane()
	if len(pane.Tabs) < 2 {
		t.Fatalf("expected at least 2 seeded tabs, got %d", len(pane.Tabs))
	}
	tester.Key(ui.Cmd, ui.Key2)
	if pane.ActiveTab != 1 {
		t.Fatalf("expected Cmd+2 to switch to tab 1, got %d", pane.ActiveTab)
	}
	tester.Key(ui.Cmd, ui.Key1)
	if pane.ActiveTab != 0 {
		t.Fatalf("expected Cmd+1 to switch back to tab 0, got %d", pane.ActiveTab)
	}

	// 2. Cmd+[ / Cmd+] navigates Back / Forward across thread history.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select second thread: %v", err)
	}
	secondID := app.ActiveThreadID
	tester.Key(ui.Cmd, ui.KeyBracketLeft)
	if app.ActiveThreadID == secondID {
		t.Fatalf("expected Cmd+[ to navigate back from %q", secondID)
	}
	tester.Key(ui.Cmd, ui.KeyBracketRight)
	if app.ActiveThreadID != secondID {
		t.Fatalf("expected Cmd+] to navigate forward to %q, got %q", secondID, app.ActiveThreadID)
	}

	// 3. Clicking the subheader branch pill copies the branch name to clipboard.
	curBranch := app.activeThread().Branch
	if err := tester.Click("Copy branch " + curBranch); err != nil {
		t.Fatalf("click subheader branch pill: %v", err)
	}
	if got := tester.Clipboard(); got != curBranch {
		t.Fatalf("expected clipboard %q after clicking branch pill, got %q", curBranch, got)
	}

	// 4. Esc in Settings clears search first, then exits Settings on second Esc.
	app.OpenSettings()
	app.SettingsSearch = "tmux"
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	if !app.ShowSettings || app.SettingsSearch != "" {
		t.Fatalf("expected first Esc to clear SettingsSearch while keeping Settings open, ShowSettings=%v search=%q", app.ShowSettings, app.SettingsSearch)
	}
	tester.Key(0, ui.KeyEscape)
	if app.ShowSettings {
		t.Fatalf("expected second Esc to close Settings")
	}

	// 5. Advance animation clock to confirm transitions settle cleanly.
	tester.Advance(300 * time.Millisecond)
}

func TestArcUIInteractionsCommandPaletteCopyConfirmAndApprovalKey(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// 1. Global Cmd+K opens Command Palette; filtering + clicking jumps straight to Settings -> Appearance.
	tester.Key(ui.Cmd, ui.KeyK)
	if !app.CommandPalette.Open {
		t.Fatalf("expected Cmd+K to open Command Palette")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-command-palette-zh.png"), tester.Image())
	}
	app.CommandPalette.Query = "外观"
	app.Sync()
	tester.Frame()
	if err := tester.Click("设置 · 外观"); err != nil {
		t.Fatalf("click filtered Command Palette item: %v", err)
	}
	if app.CommandPalette.Open {
		t.Fatalf("expected Command Palette closed after running command")
	}
	if !app.ShowSettings || app.SettingsSection != settingsSecAppearance {
		t.Fatalf("expected Settings -> Appearance open, ShowSettings=%v sec=%d", app.ShowSettings, app.SettingsSection)
	}
	tester.Key(0, ui.KeyEscape)
	if app.ShowSettings {
		t.Fatalf("expected Settings closed on Esc")
	}

	// 2. Copy morph: clicking branch pill sets copied state and auto-resets after 1.6s.
	curBranch := app.activeThread().Branch
	branchKey := "branch-" + app.activeThread().ID
	if err := tester.Click("Copy branch " + curBranch); err != nil {
		t.Fatalf("click branch pill: %v", err)
	}
	if _, ok := app.copiedUntil[branchKey]; !ok {
		t.Fatalf("expected inline Copy morph timer armed for %q", branchKey)
	}
	tester.Advance(1700 * time.Millisecond)
	if _, ok := app.copiedUntil[branchKey]; ok {
		t.Fatalf("expected Copy morph state to auto-reset after 1.6s")
	}

	// 3. Confirm morph timeout: arming repo removal auto-disarms after 3s without deleting.
	if err := tester.Click("移除仓库 acme/web-console"); err != nil {
		t.Fatalf("arm repo confirm morph: %v", err)
	}
	if len(app.repos()) != 2 {
		t.Fatalf("expected repo not removed on first click")
	}
	tester.Advance(3200 * time.Millisecond)
	if len(app.repos()) != 2 {
		t.Fatalf("expected repo still present after confirm timeout")
	}
	if err := tester.Click("移除仓库 acme/web-console"); err != nil {
		t.Fatalf("re-arm repo confirm morph after timeout: %v", err)
	}
	if len(app.repos()) != 2 {
		t.Fatalf("expected re-arm after 3s timeout, not immediate delete")
	}

	// 4. Pending ApprovalCard approves immediately on Cmd+Enter when no text input is focused.
	var pending *ApprovalCard
	for _, m := range app.activeThread().Messages {
		if ap := m.pendingApproval(); ap != nil {
			pending = ap
			break
		}
	}
	if pending == nil {
		t.Fatalf("expected seeded pending ApprovalCard on active thread")
	}
	tester.Key(ui.Cmd, ui.KeyEnter)
	if pending.State != ApprovalApproved {
		t.Fatalf("expected Cmd+Enter shortcut to approve pending ApprovalCard, got state=%v", pending.State)
	}
}

func TestWorkspacePanelCommandsCloseSettings(t *testing.T) {
	for _, action := range []string{"act-toggle-sidebar", "act-toggle-diff"} {
		t.Run(action, func(t *testing.T) {
			a, tt := newHeadlessApp(false, "en")
			defer a.Close()
			a.ShowDiff = true
			a.setPreviewFile(a.activeThread().ID, newDiffFile("sample.md", "sample.md", "", "", "sample"))
			a.OpenSettings()
			a.LangPicker.Open = true
			a.Sync()
			tt.Frame()
			for _, item := range a.buildCommandPaletteItems() {
				if item.id != action {
					continue
				}
				item.run()
				tt.Frame()
				if a.ShowSettings || a.LangPicker.Open || !a.chatWrapEl.Valid() {
					t.Error("panel command did not close settings and its picker")
				}
				if action == "act-toggle-sidebar" {
					if !a.SidebarHidden || a.PreviewFile == nil {
						t.Error("sidebar toggle changed the preview or left the sidebar open")
					}
				} else if a.ShowDiff || a.PreviewFile != nil || a.PreviewThreadID != "" {
					t.Error("closed diff retained the file preview")
				}
				return
			}
			t.Fatal("missing panel command")
		})
	}
}
