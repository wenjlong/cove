package coveui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestInitialMultiTabRenderLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-en", dark: false, locale: "en"},
		{name: "dark-en", dark: true, locale: "en"},
		{name: "light-zh", dark: false, locale: "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			if len(app.Panes) != 1 || len(app.Panes[0].Tabs) != 2 {
				t.Fatalf("expected 1 pane with 2 seeded tabs, got %d panes", len(app.Panes))
			}
			img := tester.Image()
			if img == nil || img.Bounds().Dx() != 1320 || img.Bounds().Dy() != 840 {
				t.Fatalf("unexpected frame bounds: %v", img)
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "cove-i18n-"+tc.name+".png"), img)
			}
		})
	}
}

func TestLiveLanguageToggle(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")

	// Starts in English: clicking "Switch language" opens the 8-language popover.
	if err := tester.Click("Switch language"); err != nil {
		t.Fatalf("click Switch language: %v", err)
	}
	if !app.LangPicker.Open {
		t.Fatalf("expected LangPicker.Open true after clicking Switch language")
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-lang-picker-en.png"), tester.Image())
	}

	if err := tester.Click("简体中文"); err != nil {
		t.Fatalf("pick 简体中文 from language popover: %v", err)
	}
	if app.LocaleOverride != "zh-Hans" || app.LangPicker.Open {
		t.Fatalf("expected LocaleOverride zh-Hans and picker closed, got locale=%q open=%v", app.LocaleOverride, app.LangPicker.Open)
	}

	// Now labels are in Chinese: open popover again and switch to Japanese.
	if err := tester.Click("切换语言"); err != nil {
		t.Fatalf("click 切换语言: %v", err)
	}
	if err := tester.Click("日本語"); err != nil {
		t.Fatalf("pick 日本語 from language popover: %v", err)
	}
	if app.LocaleOverride != "ja" {
		t.Fatalf("expected LocaleOverride ja, got %q", app.LocaleOverride)
	}

	// Now labels are in Japanese: switch back to English.
	if err := tester.Click("言語を切り替え"); err != nil {
		t.Fatalf("click 言語を切り替え: %v", err)
	}
	if err := tester.Click("English"); err != nil {
		t.Fatalf("pick English from language popover: %v", err)
	}
	if app.LocaleOverride != "en" {
		t.Fatalf("expected LocaleOverride en, got %q", app.LocaleOverride)
	}
}

func TestMultiTabOpenSwitchAndClose(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")

	if err := tester.Click("Tab Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("click second tab: %v", err)
	}
	if app.Panes[0].ActiveTab != 1 || app.ActiveThreadID != "th-2" {
		t.Fatalf("expected active tab 1 (th-2), got tab=%d thread=%q", app.Panes[0].ActiveTab, app.ActiveThreadID)
	}

	if err := tester.Click("New tab"); err != nil {
		t.Fatalf("click New tab: %v", err)
	}
	if len(app.Panes[0].Tabs) != 3 || app.activeTab().ThreadID != "" {
		t.Fatalf("expected 3 tabs with active blank tab, got %d tabs (thread=%q)", len(app.Panes[0].Tabs), app.activeTab().ThreadID)
	}

	if err := tester.Click("Close New Chat"); err != nil {
		t.Fatalf("click Close New Chat: %v", err)
	}
	if len(app.Panes[0].Tabs) != 2 {
		t.Fatalf("expected 2 tabs after closing blank tab, got %d", len(app.Panes[0].Tabs))
	}
}

func TestSwitchToLongChat(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.ThemeMode = 1
	pane := app.focusedPane()
	shortID := pane.Tabs[0].ThreadID
	if _, err := app.workspaceMutator().RenameThread(context.Background(), shortID, "Short chat"); err != nil {
		t.Fatalf("rename short thread: %v", err)
	}
	app.syncThreadView(shortID, false)
	longTab := pane.Tabs[1]
	if _, err := app.workspaceMutator().RenameThread(context.Background(), longTab.ThreadID, "Long chat"); err != nil {
		t.Fatalf("rename long thread: %v", err)
	}
	app.syncThreadView(longTab.ThreadID, false)
	thread := app.threadByID(longTab.ThreadID)
	thread.Messages = nil
	for i := range 60 {
		msg := &Message{
			ID:   app.nextID("msg"),
			Text: fmt.Sprintf("Message %d\n\n", i) + strings.Repeat("- Synthetic **result** with `code`\n", 8+i%5),
		}
		thread.Messages = append(thread.Messages, msg)
	}
	approval := &ApprovalCard{ID: "synthetic-approval", Headline: "Confirm synthetic action", State: ApprovalPending}
	thread.Messages[0].Approvals = []*ApprovalCard{approval}
	persistTestThread(t, app, thread)
	tester := ui.NewTester(app.View, 1320, 840)

	before := tester.Stats().Made
	if err := tester.Click("Tab Long chat"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tester.Find("Message 59"); !ok {
		t.Fatal("latest message missing after switching to long chat")
	}
	scroll := longTab.chatScroll()
	if scroll.MaxY() <= 0 || scroll.Y() < scroll.MaxY()-1 {
		t.Fatalf("expected long chat to open at the bottom, Y=%v MaxY=%v", scroll.Y(), scroll.MaxY())
	}
	if made := tester.Stats().Made - before; made > 1200 {
		t.Errorf("switching to long chat made %d UI nodes, want at most 1200", made)
	} else {
		t.Logf("switching to long chat made %d UI nodes", made)
	}

	scroll.ScrollTo(0, 0)
	tester.Frame()
	if err := tester.Click("Tab Short chat"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Tab Long chat"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tester.Find("Message 0"); !ok || scroll.Y() > 1 {
		t.Fatalf("expected to return to the start of long chat, Y=%v", scroll.Y())
	}
	if err := tester.Click("Scroll to bottom"); err != nil {
		t.Fatal(err)
	}
	tester.Key(ui.Cmd, ui.KeyEnter)
	if approval.State != ApprovalApproved {
		t.Fatal("approval shortcut stopped working when its message left the viewport")
	}
}

func TestSplitChatSideBySide(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")

			if err := tester.Click("Split chat"); err != nil {
				t.Fatalf("click Split chat: %v", err)
			}
			if len(app.Panes) != 2 {
				t.Fatalf("expected 2 split panes, got %d", len(app.Panes))
			}

			if err := tester.Click("Close New Chat"); err != nil {
				t.Fatalf("close right pane tab: %v", err)
			}
			if len(app.Panes) != 1 {
				t.Fatalf("expected split pane to collapse to 1 pane, got %d", len(app.Panes))
			}
		})
	}
}

func TestInlineBlocksAndTerminalTray(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	if th == nil || len(th.Messages) < 2 {
		t.Fatalf("expected seeded messages")
	}
	assistant := th.Messages[1]

	// Chat threads open scrolled to the latest message at bottom; scroll to top to interact with the first turn's reasoning block.
	app.activeTab().chatScroll().ScrollTo(0, 0)
	tester.Frame()

	// Expand the unified "Worked for 4s" work-log, then expand the nested "Reasoning" item inside the vertical rail.
	if err := tester.Click("Worked for 4s"); err != nil {
		t.Fatalf("click Worked for 4s toggle: %v", err)
	}
	if !assistant.WorkOpen {
		t.Fatalf("expected work-log expanded after clicking Worked for 4s")
	}
	if err := tester.Click("Reasoning"); err != nil {
		t.Fatalf("click nested Reasoning item: %v", err)
	}
	if !assistant.Reasoning.Open {
		t.Fatalf("expected reasoning block open")
	}

	// Scroll back to bottom so the changed-files card below the expanded work-log is visible.
	app.activeTab().ForceScrollBottom = true
	app.Sync()
	tester.Frame()
	if err := tester.Click("internal/api/"); err != nil {
		t.Fatalf("click routes.go changed-files row: %v", err)
	}
	if assistant.InlineDiff.Active != 1 || !app.ShowDiff || app.ActiveFileIdx != 1 {
		t.Fatalf("expected changed-files row 1 selected and Diff panel open, got active=%d show=%v idx=%d", assistant.InlineDiff.Active, app.ShowDiff, app.ActiveFileIdx)
	}

	if err := tester.Click("Terminal"); err != nil {
		t.Fatalf("click Terminal tray button: %v", err)
	}
	if !app.activeTab().ShowTray {
		t.Fatalf("expected active tab ShowTray true")
	}
}

func TestNewWorktreeInTabAndSend(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	if err := tester.Click("新建"); err != nil {
		t.Fatalf("click sidebar 新建 button: %v", err)
	}
	if app.activeTab().ThreadID != "" {
		t.Fatalf("expected blank tab active")
	}

	if err := tester.Click("重构支付回调验签逻辑并补齐单测"); err != nil {
		t.Fatalf("click suggestion card: %v", err)
	}
	if err := tester.Click("启动 Worktree"); err != nil {
		t.Fatalf("click 启动 Worktree: %v", err)
	}
	if app.activeTab().ThreadID == "" {
		t.Fatalf("expected new thread bound to tab")
	}
	if len(app.threads()) != 4 {
		t.Fatalf("expected 4 threads after creation, got %d", len(app.threads()))
	}
}

func TestQuoteAndSendMessageInTab(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	before := len(app.activeThread().Messages)

	if err := tester.Click("@git-diff"); err != nil {
		t.Fatalf("click @git-diff chip: %v", err)
	}
	if got := app.activeTab().QuotedRefs; len(got) != 1 || got[0] != "git-diff" {
		t.Fatalf("expected quoted ref git-diff, got %v", got)
	}

	app.activeTab().ComposerInput = "Add timeout fallback"
	if err := tester.Click("Send"); err != nil {
		t.Fatalf("click Send: %v", err)
	}
	if got := len(app.activeThread().Messages); got != before+2 {
		t.Fatalf("expected %d messages after send, got %d", before+2, got)
	}
}

func TestTabContextMenuAndSubmenuBothLocales(t *testing.T) {
	for _, tc := range []struct {
		name      string
		locale    string
		splitLbl  string
		splitDown string
	}{
		{name: "zh-Hans", locale: "zh-Hans", splitLbl: "将标签页移至拆分", splitDown: "移至拆分 下"},
		{name: "en", locale: "en", splitLbl: "Move tab to split", splitDown: "Move to split Down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(false, tc.locale)

			if err := tester.RightClick("Tab Add rate limiting to the public API"); err != nil {
				t.Fatalf("right-click tab: %v", err)
			}
			if !app.TabMenu.Open {
				t.Fatalf("expected TabMenu open after right-click")
			}

			if err := tester.Click(tc.splitLbl); err != nil {
				t.Fatalf("click split submenu trigger: %v", err)
			}
			if !app.TabMenu.ShowSplitSubmenu {
				t.Fatalf("expected split submenu open")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "cove-ctxmenu-"+tc.name+".png"), tester.Image())
			}

			if err := tester.Click(tc.splitDown); err != nil {
				t.Fatalf("click split down: %v", err)
			}
			if len(app.Panes) != 2 || !app.chatLayout.vertical {
				t.Fatalf("expected 2 vertical split panes, got panes=%d vertical=%v", len(app.Panes), app.chatLayout.vertical)
			}
		})
	}
}

func TestTabContextMenuPinColorCopyRenameCloseOthers(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	if err := tester.RightClick("Tab Add rate limiting to the public API"); err != nil {
		t.Fatalf("right-click tab for color: %v", err)
	}
	firstSw, ok1 := tester.Find("标签颜色 无颜色")
	lastSw, ok2 := tester.Find("标签颜色 青色")
	if !ok1 || !ok2 {
		t.Fatalf("expected first and last color swatches in tab context menu")
	}
	if span := (lastSw.X + lastSw.W) - firstSw.X; span > tabMenuWidth-24 {
		t.Fatalf("color swatches overflow tab menu width %.1f (span=%.1f)", tabMenuWidth, span)
	}
	if err := tester.Click("标签颜色 蓝色"); err != nil {
		t.Fatalf("click blue swatch: %v", err)
	}
	if app.Panes[0].Tabs[0].ColorIdx != 1 {
		t.Fatalf("expected ColorIdx 1 (blue), got %d", app.Panes[0].Tabs[0].ColorIdx)
	}

	if err := tester.RightClick("Tab Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("right-click second tab for pin: %v", err)
	}
	if err := tester.Click("固定标签"); err != nil {
		t.Fatalf("click pin: %v", err)
	}
	if !app.Panes[0].Tabs[0].Pinned || app.Panes[0].Tabs[0].ThreadID != "th-2" {
		t.Fatalf("expected pinned th-2 at index 0, got pinned=%v id=%q", app.Panes[0].Tabs[0].Pinned, app.Panes[0].Tabs[0].ThreadID)
	}

	if err := tester.RightClick("Tab Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("right-click for copy id: %v", err)
	}
	if err := tester.Click("复制标签页 ID"); err != nil {
		t.Fatalf("click copy id: %v", err)
	}

	if err := tester.RightClick("Tab Add rate limiting to the public API"); err != nil {
		t.Fatalf("right-click for rename: %v", err)
	}
	if err := tester.Click("更改标题"); err != nil {
		t.Fatalf("click rename: %v", err)
	}
	if !app.RenameTab.Open {
		t.Fatalf("expected rename modal open")
	}
	app.RenameTab.Draft = "限流改造"
	app.Sync()
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("click save rename: %v", err)
	}
	if got := app.tabTitle("zh-Hans", app.Panes[0].Tabs[1]); got != "限流改造" {
		t.Fatalf("expected renamed title 限流改造, got %q", got)
	}

	app.openBlankTab(app.Panes[0])
	tester.Frame()
	if err := tester.RightClick("Tab 限流改造"); err != nil {
		t.Fatalf("right-click renamed tab: %v", err)
	}
	if err := tester.Click("关闭其他"); err != nil {
		t.Fatalf("click close others: %v", err)
	}
	if len(app.Panes[0].Tabs) != 2 {
		t.Fatalf("expected 2 tabs remaining (pinned + kept), got %d", len(app.Panes[0].Tabs))
	}
}

func TestCloseFirstOfMultipleTabsDoesNotPanic(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	pane := app.focusedPane()
	if len(pane.Tabs) != 2 {
		t.Fatalf("expected 2 initial tabs, got %d", len(pane.Tabs))
	}

	// Closing tab 0 while tab 1 follows in pane.Tabs previously panicked when
	// slices.Delete zeroed the tail slot mid-range.
	if err := tester.Click("Close Add rate limiting to the public API"); err != nil {
		t.Fatalf("click close on first tab: %v", err)
	}
	if len(pane.Tabs) != 1 {
		t.Fatalf("expected 1 tab remaining after close, got %d", len(pane.Tabs))
	}
}

func TestComposerPopoversAnchorTightlyAboveTrigger(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	if err := tester.Click("新建"); err != nil {
		t.Fatalf("click 新建: %v", err)
	}

	// 1–2. The two-column picker has a fixed height even with a short model list.
	modelTrig, ok := tester.Find("Claude ▾")
	if !ok {
		t.Fatal("missing Claude trigger")
	}
	for _, label := range []string{"Claude ▾", "Codex ›"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Advance(300 * time.Millisecond)
		card, ok := tester.Find(app.t("model.pickerTitle"))
		if !ok {
			t.Fatal("missing model picker")
		}
		if gap := modelTrig.Y - (card.Y + card.H); gap < 2 || gap > 12 {
			t.Fatalf("expected picker just above the trigger after %q, got gap %.1f", label, gap)
		}
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-model-picker-blank-dark-zh.png"), tester.Image())
	}
	tester.Key(0, ui.KeyEscape)

	// 3. Branch simple picker (only 2 items) must also anchor tightly above its trigger.
	brTrig, ok := tester.Find("main ▾")
	if !ok {
		t.Fatalf("expected branch trigger button")
	}
	if err := tester.Click("main ▾"); err != nil {
		t.Fatalf("open branch picker: %v", err)
	}
	devRow, ok := tester.Find("develop")
	if !ok {
		t.Fatalf("expected develop row in branch picker")
	}
	brGap := brTrig.Y - (devRow.Y + devRow.H)
	if brGap < 8 || brGap > 32 {
		t.Fatalf("expected branch picker bottom row 8..32px above trigger, got %.1fpx (rowBottom=%.1f, trigY=%.1f)", brGap, devRow.Y+devRow.H, brTrig.Y)
	}
	tester.Key(0, ui.KeyEscape)

	// 4. Switch to an active chat tab and verify the permission mode picker anchors tightly above "自动审批 ▾".
	if err := tester.Click("Tab Add rate limiting to the public API"); err != nil {
		t.Fatalf("switch to active chat tab: %v", err)
	}
	modeTrig, ok := tester.Find("自动审批 ▾")
	if !ok {
		t.Fatalf("expected 自动审批 ▾ trigger button")
	}
	if err := tester.Click("自动审批 ▾"); err != nil {
		t.Fatalf("open mode picker: %v", err)
	}
	bypassRow, ok := tester.Find("跳过权限")
	if !ok {
		t.Fatalf("expected 跳过权限 row in mode picker")
	}
	modeGap := modeTrig.Y - (bypassRow.Y + bypassRow.H)
	if modeGap < 8 || modeGap > 48 {
		t.Fatalf("expected mode picker bottom row 8..48px above trigger, got %.1fpx (rowBottom=%.1f, trigY=%.1f)", modeGap, bypassRow.Y+bypassRow.H, modeTrig.Y)
	}
}

func TestEmptyThreadCanvasDisplaysAndFillsComposer(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.Messages = nil
	app.Sync()
	tester.Frame()
	tester.Advance(220 * time.Millisecond)

	if !tester.HasText("在 api-rate-limit 开始对话") {
		t.Fatalf("expected empty worktree canvas heading to be visible")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-empty-thread-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-empty-thread-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	wantPrompt := "了解这个项目的架构、目录结构和核心入口"
	if err := tester.Click(wantPrompt); err != nil {
		t.Fatalf("click quick-start prompt card: %v", err)
	}
	if got := app.activeTab().ComposerInput; got != wantPrompt {
		t.Fatalf("expected ComposerInput %q after clicking quick prompt, got %q", wantPrompt, got)
	}
}
