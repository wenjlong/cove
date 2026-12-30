package coveui

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/config"
	"cove/internal/harness"

	"github.com/egoist/mygo/ui"
)

func TestFileBadgeColorAdaptiveThemed(t *testing.T) {
	pal := components.AdaptivePalette()
	for _, tone := range []fileBadgeTone{
		badgeToneBlue, badgeToneCyan, badgeToneOrange, badgeToneAmber,
		badgeToneEmerald, badgeTonePurple, badgeToneRed, badgeTonePink, badgeToneSlate,
	} {
		col := fileBadgeColor(pal, tone)
		if !col.Themed() {
			t.Fatalf("expected themed LightDark color for tone %d under AdaptivePalette", tone)
		}
	}
}

func TestSlashCommandsCaseInsensitiveUncappedAndKeyboardNav(t *testing.T) {
	var all []slashCommandOption
	for i := 0; i < 10; i++ {
		all = append(all, slashCommandOption{
			Name:        fmt.Sprintf("CmdAlpha%d", i),
			Description: fmt.Sprintf("Synthetic command %d", i),
		})
	}
	matches := filterSlashCommands(all, "/cmdalpha")
	if len(matches) != 10 {
		t.Fatalf("expected all 10 case-insensitive matches without a 6-item cap, got %d", len(matches))
	}

	app, _ := newHeadlessApp(false, "en")
	pane := app.focusedPane()
	tab := pane.currentTab()
	th := app.threadByID(tab.ThreadID)
	th.AvailableCommands = []agent.SlashCommand{
		{Name: "AlphaCmd", Description: "First synthetic command"},
		{Name: "BetaCmd", Description: "Second synthetic command"},
	}
	sig := tab.ensureComposerSig()
	sig.Set("/")

	if !app.handleSlashMenuKey(pane, tab, th, sig, ui.TextKey{Key: ui.KeyDown}) {
		t.Fatalf("expected KeyDown to move slash selection")
	}
	if tab.slashSelSig == nil || tab.slashSelSig.Peek() != 1 {
		t.Fatalf("expected selection index 1 after KeyDown, got %v", tab.slashSelSig)
	}
	if !app.handleSlashMenuKey(pane, tab, th, sig, ui.TextKey{Key: ui.KeyUp}) {
		t.Fatalf("expected KeyUp to move slash selection back")
	}
	if tab.slashSelSig.Peek() != 0 {
		t.Fatalf("expected selection index 0 after KeyUp, got %d", tab.slashSelSig.Peek())
	}
	if !app.handleSlashMenuKey(pane, tab, th, sig, ui.TextKey{Key: ui.KeyEscape}) {
		t.Fatalf("expected KeyEscape to dismiss slash menu")
	}
	if !tab.slashDismissed {
		t.Fatalf("expected slashDismissed=true after Escape")
	}
	// Editing input reopens the menu and Tab inserts the highlighted command.
	sig.Set("/alpha")
	if !app.handleSlashMenuKey(pane, tab, th, sig, ui.TextKey{Key: ui.KeyTab}) {
		t.Fatalf("expected KeyTab to apply matching slash command")
	}
	if sig.Peek() != "/AlphaCmd " {
		t.Fatalf("expected Tab completion '/AlphaCmd ', got %q", sig.Peek())
	}
}

func TestGoalControlPromptRewritesPrefixForCopilot(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	control := harness.GoalControl{Action: "pause", LabelKey: "goal.pause", Command: "/goal pause"}
	copilotThread := &Thread{Provider: ProviderCopilot}
	app.refreshThreadGoalSupport(copilotThread)
	if got := copilotThread.goalControlPrompt(control); got != "/autopilot pause" {
		t.Fatalf("expected Copilot /goal control to rewrite to /autopilot pause, got %q", got)
	}
	droidThread := &Thread{Provider: ProviderDroid}
	app.refreshThreadGoalSupport(droidThread)
	if got := droidThread.goalControlPrompt(control); got != "/missions pause" {
		t.Fatalf("expected Droid /goal control to rewrite to /missions pause, got %q", got)
	}
	claudeThread := &Thread{Provider: ProviderClaude}
	app.refreshThreadGoalSupport(claudeThread)
	if got := claudeThread.goalControlPrompt(control); got != "/goal pause" {
		t.Fatalf("expected Claude /goal control to stay /goal pause, got %q", got)
	}
}

func TestHasBlockingOverlayOpenCoversFloatingPopovers(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	if app.hasBlockingOverlayOpen() {
		t.Fatalf("expected no blocking overlay initially")
	}
	if app.quotaPopoverOpen == nil {
		app.quotaPopoverOpen = ui.NewSignal(false)
	}

	checks := []struct {
		name  string
		set   func()
		clear func()
	}{
		{"TabMenu", func() { app.TabMenu.Open = true }, func() { app.TabMenu.Open = false }},
		{"ModelPicker", func() { app.ModelPicker.Open = true }, func() { app.ModelPicker.Open = false }},
		{"SimplePicker", func() { app.SimplePicker.Open = true }, func() { app.SimplePicker.Open = false }},
		{"LangPicker", func() { app.LangPicker.Open = true }, func() { app.LangPicker.Open = false }},
		{"FontPicker", func() { app.FontPicker.Open = true }, func() { app.FontPicker.Open = false }},
		{"QuotaPopover", func() { app.quotaPopoverOpen.Set(true) }, func() { app.quotaPopoverOpen.Set(false) }},
		{"CommandPalette", func() { app.CommandPalette.Open = true }, func() { app.CommandPalette.Open = false }},
		{"CommitModal", func() { app.CommitModal.Open = true }, func() { app.CommitModal.Open = false }},
	}
	for _, tc := range checks {
		tc.set()
		if !app.hasBlockingOverlayOpen() {
			t.Fatalf("expected hasBlockingOverlayOpen=true when %s is open", tc.name)
		}
		tc.clear()
		if app.hasBlockingOverlayOpen() {
			t.Fatalf("expected hasBlockingOverlayOpen=false after closing %s", tc.name)
		}
	}
}

func TestToggleSettingsAndSidebarRespectPageContext(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")

	// Settings toggle opens and closes Settings cleanly.
	app.ToggleSettings()
	if !app.ShowSettings {
		t.Fatalf("expected ToggleSettings to open Settings")
	}
	app.ToggleSettings()
	if app.ShowSettings {
		t.Fatalf("expected second ToggleSettings to close Settings")
	}

	// Onboarding blocks ToggleSettings.
	app.ShowOnboarding = true
	app.ToggleSettings()
	if app.ShowSettings {
		t.Fatalf("expected ToggleSettings to be ignored during Onboarding")
	}
	app.ShowOnboarding = false

	// ToggleSidebar toggles inboxCollapsed on Inbox without mutating workspace SidebarHidden.
	app.setActivePage("inbox")
	app.ToggleSidebar()
	if app.SidebarHidden {
		t.Fatalf("expected workspace SidebarHidden to remain false when toggling Inbox sidebar")
	}
	if app.inboxCollapsed == nil || !app.inboxCollapsed.Peek() {
		t.Fatalf("expected Inbox sidebar to collapse")
	}

	// ToggleSidebar toggles agentsCollapsed on Agents without mutating workspace SidebarHidden.
	app.setActivePage("agents")
	app.ToggleSidebar()
	if app.SidebarHidden {
		t.Fatalf("expected workspace SidebarHidden to remain false when toggling Agents sidebar")
	}
	if app.agentsCollapsed == nil || !app.agentsCollapsed.Peek() {
		t.Fatalf("expected Agents sidebar to collapse")
	}
}

func TestFontPickerDefaultQueryDoesNotShowNoMatches(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	app.SettingsSection = settingsSecAppearance
	app.OpenSettings()
	app.Sync()

	app.FontPicker.Open = true
	app.FontPicker.Query = "default"
	app.FontPicker.MonospacedOnly = false
	app.Sync()
	tester.Image()

	if _, found := tester.Find(app.t("settings.appearance.fontNoMatches")); found {
		t.Fatalf("expected fontNoMatches to stay hidden when Default option matches query")
	}
	if _, found := tester.Find(app.t("settings.appearance.fontDefault")); !found {
		t.Fatalf("expected Default font option to remain visible when searching 'default'")
	}
}

func TestTasksDisclosurePersistsAcrossChatUpdates(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	pane := app.focusedPane()
	tab := pane.currentTab()
	th := app.threadByID(tab.ThreadID)
	th.Messages = []*Message{{ID: "m-syn", IsUser: true, Text: "Synthetic background run"}}
	th.tasks = []agent.BackgroundTask{
		{ID: "bg-1", Label: "synthetic build"},
	}
	app.Sync()
	tester.Frame()

	label := app.tf("chat.backgroundTasks", map[string]any{"count": 1})
	if err := tester.Click(label); err != nil {
		t.Fatalf("click background tasks toggle: %v", err)
	}
	if tab.tasksOpen == nil || !tab.tasksOpen.Peek() {
		t.Fatalf("expected tasksOpen=true after clicking disclosure")
	}

	// Trigger a thread turn rebuild and ensure disclosure remains open.
	bumpSig(th.turnRev)
	app.markChat()
	tester.Frame()
	if !tab.tasksOpen.Peek() {
		t.Fatalf("expected tasksOpen to remain true across turnRev/chatRev updates")
	}
}

func TestHasImageCandidateIncludesSVG(t *testing.T) {
	if !hasImageCandidate("See [diagram](file:///tmp/arch.svg) for details.") {
		t.Fatalf("expected hasImageCandidate to match .svg links")
	}
	if !hasImageCandidate("Upper case `CHART.SVG`") {
		t.Fatalf("expected hasImageCandidate to match uppercase .SVG")
	}
}

func TestSavePreferencesPersistsAllMessageFieldsThroughEngine(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	app.PrefsPath = prefsPath
	th := &Thread{
		ID:        "t-sig",
		Title:     "Persistence fields",
		Workspace: WorkspaceQuick,
		Provider:  ProviderClaude,
		Messages: []*Message{{
			ID:           "m-1",
			Text:         "abc",
			WorkDuration: "2s",
			CI:           []config.SavedCI{{Branch: "main", Head: "111", Result: "", URL: "https://example.com/pr/42"}},
			CreatedPR:    &PRBadge{Number: "42", URL: "https://example.com/pr/42", Title: "Init"},
			Tools: &ToolCallGroup{
				Items: []*ToolCallItem{{ID: "tool-1", Label: "Bash", Target: "sample", Summary: "run", Detail: "hello"}},
			},
		}},
	}
	setTestThreads(app, th)
	app.savePreferences()

	loaded, err := config.Load(prefsPath)
	if err != nil || len(loaded.Threads) != 1 || len(loaded.Threads[0].Messages) != 1 {
		t.Fatalf("unexpected persisted messages: %+v, %v", loaded.Threads, err)
	}
	msg := loaded.Threads[0].Messages[0]
	if msg.Text != "abc" || msg.WorkDuration != "2s" || len(msg.CI) != 1 ||
		msg.CI[0].URL != "https://example.com/pr/42" || msg.CreatedPR == nil || msg.CreatedPR.Title != "Init" ||
		len(msg.Tools) != 1 || msg.Tools[0].Target != "sample" || msg.Tools[0].Summary != "run" || msg.Tools[0].Detail != "hello" {
		t.Fatalf("desktop save skipped persisted fields: %+v", msg)
	}

	// Typed message metadata mutations persist through the Engine.
	if _, err := app.workspaceMutator().SetMessageCreatedPR(context.Background(), th.ID, "m-1", &config.SavedPRBadge{
		Number: "43", URL: "https://example.com/pr/43", Title: "Updated",
	}); err != nil {
		t.Fatalf("SetMessageCreatedPR: %v", err)
	}
	if _, err := app.workspaceMutator().SetMessageApprovals(context.Background(), th.ID, "m-1", []config.SavedApproval{
		{ToolID: "tool-1", Headline: "Run", Decision: "approved"},
	}); err != nil {
		t.Fatalf("SetMessageApprovals: %v", err)
	}
	app.savePreferences()
	loaded, err = config.Load(prefsPath)
	if err != nil || len(loaded.Threads) != 1 || len(loaded.Threads[0].Messages) != 1 {
		t.Fatalf("unexpected persisted messages after edits: %+v, %v", loaded.Threads, err)
	}
	msg = loaded.Threads[0].Messages[0]
	if msg.CreatedPR == nil || msg.CreatedPR.URL != "https://example.com/pr/43" || len(msg.Approvals) != 1 {
		t.Fatalf("edited message fields were skipped: %+v", msg)
	}
}

func TestHasBlockingOverlayOpenIncludesReviewModal(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	if app.hasBlockingOverlayOpen() {
		t.Fatalf("expected no blocking overlay initially")
	}
	app.review.open = ui.NewSignal(true)
	if !app.hasBlockingOverlayOpen() {
		t.Fatalf("expected hasBlockingOverlayOpen=true when review note modal is open")
	}
	app.review.open.Set(false)
	if app.hasBlockingOverlayOpen() {
		t.Fatalf("expected hasBlockingOverlayOpen=false after closing review note modal")
	}
}
