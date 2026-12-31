package coveui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
)

func TestModelPickerPopoverAndPropagation(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	origThread := app.activeThread()
	app.setThreadSession(origThread, "claude-sess-orig")
	if origThread.SessionID != "claude-sess-orig" {
		t.Fatalf("seeding session through workspace seam failed: %q", origThread.SessionID)
	}
	tester.Frame()

	// 1. Active session is bound to Claude: clicking "Claude ▾" shows Claude models
	//    with Thinking effort submenu + handoff row.
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("click composer model pill: %v", err)
	}
	if !app.ModelPicker.Open {
		t.Fatalf("expected ModelPicker popover open")
	}

	// Click "Claude Opus" to open the cascading Thinking effort side submenu, then pick "超高" (xhigh).
	if err := tester.Click("Claude Opus"); err != nil {
		t.Fatalf("click Claude Opus row to open effort submenu: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-model-picker-bound-zh.png"), tester.Image())
	}
	if err := tester.Click("超高"); err != nil {
		t.Fatalf("click 超高 thinking effort: %v", err)
	}
	if origThread.Provider != ProviderClaude || origThread.ModelID != "opus" || origThread.Effort != "xhigh" {
		t.Fatalf("expected bound Claude thread with opus / xhigh, got %s / %q / %q", origThread.Provider, origThread.ModelID, origThread.Effort)
	}

	// 2. Reopen picker and hand off the same worktree to Antigravity in a new session tab.
	if err := tester.Click("Claude Opus · 超高 ▾"); err != nil {
		t.Fatalf("reopen model pill: %v", err)
	}
	if err := tester.Click(app.t("model.newAgentChat")); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Antigravity"); err != nil {
		t.Fatalf("click Antigravity handoff button: %v", err)
	}
	handoff := app.activeThread()
	if handoff.ID == origThread.ID {
		t.Fatalf("expected handoff to create a new thread, got same ID %s", handoff.ID)
	}
	if handoff.Provider != ProviderAntigravity || handoff.WorktreePath != origThread.WorktreePath || handoff.Branch != origThread.Branch {
		t.Fatalf("unexpected handoff thread: %+v", handoff)
	}
	if handoff.SessionID != "" || origThread.SessionID != "claude-sess-orig" {
		t.Fatalf("expected fresh handoff SessionID and preserved original SessionID")
	}

	// 3. In a fresh blank tab (English), switch to Antigravity -> Gemini 4 Neon -> High (concrete agy model ID).
	app2, tester2 := newHeadlessApp(false, "en")
	if err := tester2.Click("New"); err != nil {
		t.Fatalf("click New: %v", err)
	}
	if err := tester2.Click("Claude ▾"); err != nil {
		t.Fatalf("click blank tab model pill: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		if err := tester2.Click("Codex ›"); err != nil {
			t.Fatal(err)
		}
		tester2.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-codex-picker-en.png"), tester2.Image())
	}
	if err := tester2.Click("Antigravity ›"); err != nil {
		t.Fatalf("select Antigravity in blank picker: %v", err)
	}
	if err := tester2.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("click Gemini 4 Neon to open Thinking effort submenu: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-thinking-effort-en.png"), tester2.Image())
	}
	if err := tester2.Click("Extra High"); err != nil {
		t.Fatalf("select Extra High in Thinking effort submenu: %v", err)
	}
	if gotID, gotEff := app2.activeTab().NewModelID, app2.activeTab().NewEffort; gotID != "gemini-4-neon-xhigh" || gotEff != "xhigh" {
		t.Fatalf("expected blank tab gemini-4-neon-xhigh / xhigh, got %q / %q", gotID, gotEff)
	}
}

func TestPerAgentPermissionPickerPopover(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Active thread 1 is Claude: open its native permission popover and pick 跳过权限 (bypassPermissions).
	if err := tester.Click("自动审批 ▾"); err != nil {
		t.Fatalf("open Claude permission popover: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-perm-claude-zh.png"), tester.Image())
	}
	if err := tester.Click("跳过权限"); err != nil {
		t.Fatalf("select Claude bypassPermissions: %v", err)
	}
	if app.activeThread().Mode != agent.ModeClaudeBypass {
		t.Fatalf("expected ModeClaudeBypass, got %q", app.activeThread().Mode)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-toast-top-center-zh.png"), tester.Image())
	}

	// Switch to thread 2 (Codex): popover must show Codex's native sandbox/approval modes.
	if err := tester.Click("Fix concurrent JWT refresh race condition"); err != nil {
		t.Fatalf("select Codex thread: %v", err)
	}
	if err := tester.Click("自动审核 ▾"); err != nil {
		t.Fatalf("open Codex permission popover: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-perm-codex-zh.png"), tester.Image())
	}
	if err := tester.Click("只读沙箱"); err != nil {
		t.Fatalf("select Codex read-only sandbox: %v", err)
	}
	if app.activeThread().Mode != agent.ModeCodexReadOnly {
		t.Fatalf("expected ModeCodexReadOnly, got %q", app.activeThread().Mode)
	}
}

func TestOpenCodeModelPickerModeAndHandoff(t *testing.T) {
	// 1. Blank tab: select OpenCode provider + model + permission mode in Light and Dark themes.
	app, tester := newHeadlessApp(false, "en")
	if err := tester.Click("New"); err != nil {
		t.Fatalf("click New: %v", err)
	}
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank model picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("OpenCode ›"); err != nil {
		t.Fatalf("select OpenCode agent: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-opencode-picker-light.png"), tester.Image())
	}
	if err := tester.Click("DeepSeek Reasoner"); err != nil {
		t.Fatalf("pick DeepSeek Reasoner: %v", err)
	}
	pane := app.focusedPane()
	tab := pane.Tabs[pane.ActiveTab]
	if tab.NewProvider != ProviderOpenCode {
		t.Fatalf("expected blank tab provider OpenCode, got %s", tab.NewProvider)
	}
	if tab.NewModelID != "deepseek/deepseek-reasoner" {
		t.Fatalf("expected blank tab model deepseek/deepseek-reasoner, got %q", tab.NewModelID)
	}
	if tab.NewMode != agent.ModeOpenCodeBuild {
		t.Fatalf("expected normalized default OpenCode mode build, got %q", tab.NewMode)
	}

	// Open OpenCode permission mode picker in Dark mode and choose Plan.
	app.ThemeMode = 2
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("Build ▾"); err != nil {
		t.Fatalf("open OpenCode mode picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-opencode-mode-dark.png"), tester.Image())
	}
	if err := tester.Click("Plan"); err != nil {
		t.Fatalf("select OpenCode Plan mode: %v", err)
	}
	if tab.NewMode != agent.ModeOpenCodePlan {
		t.Fatalf("expected OpenCode mode plan, got %q", tab.NewMode)
	}

	// 2. Handoff an active Claude thread to OpenCode in the same worktree.
	app2, tester2 := newHeadlessApp(false, "en")
	orig := app2.activeThread()
	if err := tester2.Click("Claude ▾"); err != nil {
		t.Fatalf("open bound model picker: %v", err)
	}
	if err := tester2.Click(app2.t("model.newAgentChat")); err != nil {
		t.Fatal(err)
	}
	if err := tester2.Click("OpenCode"); err != nil {
		t.Fatalf("click OpenCode handoff button: %v", err)
	}
	handoff := app2.activeThread()
	if handoff.ID == orig.ID || handoff.Provider != ProviderOpenCode {
		t.Fatalf("expected OpenCode handoff thread, got id=%s provider=%s", handoff.ID, handoff.Provider)
	}
	if handoff.WorktreePath != orig.WorktreePath || handoff.Branch != orig.Branch {
		t.Fatalf("expected handoff to preserve worktree/branch, got %s / %s", handoff.WorktreePath, handoff.Branch)
	}
	if tag := shortModelTag(&Thread{Provider: ProviderOpenCode, ModelID: "deepseek/deepseek-reasoner"}); tag != "deepseek…" {
		t.Fatalf("expected shortModelTag to strip provider prefix, got %q", tag)
	}
}

func TestHermesModelPickerModeAndHandoff(t *testing.T) {
	// 1. Blank tab: select Hermes provider + model + permission mode in Light and Dark themes.
	app, tester := newHeadlessApp(false, "en")
	if err := tester.Click("New"); err != nil {
		t.Fatalf("click New: %v", err)
	}
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank model picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("Hermes ›"); err != nil {
		t.Fatalf("select Hermes agent: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-hermes-picker-light.png"), tester.Image())
	}
	if err := tester.Click("Hermes 4 405B"); err != nil {
		t.Fatalf("pick Hermes 4 405B: %v", err)
	}
	pane := app.focusedPane()
	tab := pane.Tabs[pane.ActiveTab]
	if tab.NewProvider != ProviderHermes {
		t.Fatalf("expected blank tab provider Hermes, got %s", tab.NewProvider)
	}
	if tab.NewModelID != "nousresearch/hermes-4-405b" {
		t.Fatalf("expected blank tab model nousresearch/hermes-4-405b, got %q", tab.NewModelID)
	}
	if tab.NewMode != agent.ModeHermesAcceptEdits {
		t.Fatalf("expected normalized default Hermes mode accept_edits, got %q", tab.NewMode)
	}

	// Open Hermes permission mode picker in Dark mode and choose Don't Ask.
	app.ThemeMode = 2
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("Accept Edits ▾"); err != nil {
		t.Fatalf("open Hermes mode picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-hermes-mode-dark.png"), tester.Image())
	}
	if err := tester.Click("Don't Ask"); err != nil {
		t.Fatalf("select Hermes Don't Ask mode: %v", err)
	}
	if tab.NewMode != agent.ModeHermesDontAsk {
		t.Fatalf("expected Hermes mode dont_ask, got %q", tab.NewMode)
	}

	// 2. Handoff an active Claude thread to Hermes in the same worktree.
	app2, tester2 := newHeadlessApp(false, "en")
	orig := app2.activeThread()
	if err := tester2.Click("Claude ▾"); err != nil {
		t.Fatalf("open bound model picker: %v", err)
	}
	if err := tester2.Click(app2.t("model.newAgentChat")); err != nil {
		t.Fatal(err)
	}
	if err := tester2.Click("Hermes"); err != nil {
		t.Fatalf("click Hermes handoff button: %v", err)
	}
	handoff := app2.activeThread()
	if handoff.ID == orig.ID || handoff.Provider != ProviderHermes {
		t.Fatalf("expected Hermes handoff thread, got id=%s provider=%s", handoff.ID, handoff.Provider)
	}
	if handoff.WorktreePath != orig.WorktreePath || handoff.Branch != orig.Branch {
		t.Fatalf("expected handoff to preserve worktree/branch, got %s / %s", handoff.WorktreePath, handoff.Branch)
	}
	if tag := shortModelTag(&Thread{Provider: ProviderHermes, ModelID: "nousresearch/hermes-4-405b"}); tag != "hermes-4…" {
		t.Fatalf("expected shortModelTag to strip provider prefix, got %q", tag)
	}
}

func TestZCodeModelPickerModeAndHandoff(t *testing.T) {
	// 1. Blank tab: select ZCode provider + model + permission mode in Light and Dark themes.
	app, tester := newHeadlessApp(false, "en")
	if err := tester.Click("New"); err != nil {
		t.Fatalf("click New: %v", err)
	}
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank model picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("ZCode ›"); err != nil {
		t.Fatalf("select ZCode agent: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-zcode-picker-light.png"), tester.Image())
	}
	if err := tester.Click("GLM-5.3"); err != nil {
		t.Fatalf("pick GLM-5.3: %v", err)
	}
	pane := app.focusedPane()
	tab := pane.Tabs[pane.ActiveTab]
	if tab.NewProvider != ProviderZCode {
		t.Fatalf("expected blank tab provider ZCode, got %s", tab.NewProvider)
	}
	if tab.NewModelID != "GLM-5.3" {
		t.Fatalf("expected blank tab model GLM-5.3, got %q", tab.NewModelID)
	}
	if tab.NewMode != agent.ModeZCodeBuild {
		t.Fatalf("expected normalized default ZCode mode build, got %q", tab.NewMode)
	}

	// Open ZCode permission mode picker in Dark mode and choose Guarded.
	app.ThemeMode = 2
	tester.Advance(300 * time.Millisecond)
	if err := tester.Click("Build (Default) ▾"); err != nil {
		t.Fatalf("open ZCode mode picker: %v", err)
	}
	tester.Advance(300 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-zcode-mode-dark.png"), tester.Image())
	}
	if err := tester.Click("Guarded"); err != nil {
		t.Fatalf("select ZCode Guarded mode: %v", err)
	}
	if tab.NewMode != agent.ModeZCodeGuarded {
		t.Fatalf("expected ZCode mode guarded, got %q", tab.NewMode)
	}

	// 2. Handoff an active Claude thread to ZCode in the same worktree.
	app2, tester2 := newHeadlessApp(false, "en")
	orig := app2.activeThread()
	if err := tester2.Click("Claude ▾"); err != nil {
		t.Fatalf("open bound model picker: %v", err)
	}
	if err := tester2.Click(app2.t("model.newAgentChat")); err != nil {
		t.Fatal(err)
	}
	if err := tester2.Click("ZCode"); err != nil {
		t.Fatalf("click ZCode handoff button: %v", err)
	}
	handoff := app2.activeThread()
	if handoff.ID == orig.ID || handoff.Provider != ProviderZCode {
		t.Fatalf("expected ZCode handoff thread, got id=%s provider=%s", handoff.ID, handoff.Provider)
	}
	if handoff.WorktreePath != orig.WorktreePath || handoff.Branch != orig.Branch {
		t.Fatalf("expected handoff to preserve worktree/branch, got %s / %s", handoff.WorktreePath, handoff.Branch)
	}
	if tag := shortModelTag(&Thread{Provider: ProviderZCode, ModelID: "account:zai::GLM-5.3"}); tag != "glm-5.3" {
		t.Fatalf("expected shortModelTag to strip provider:: prefix, got %q", tag)
	}
}

func TestPermissionModeMemoryPersistsAcrossNewTabsWorktreesAndRestart(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app.PrefsPath = prefsPath

	// 1. Picking a permission mode on a bound Claude thread remembers it for Claude
	//    and persists it to preferences.json.
	if err := tester.Click("自动审批 ▾"); err != nil {
		t.Fatalf("open Claude permission popover: %v", err)
	}
	if err := tester.Click("跳过权限"); err != nil {
		t.Fatalf("select Claude bypassPermissions: %v", err)
	}
	if app.activeThread().Mode != agent.ModeClaudeBypass {
		t.Fatalf("expected Claude thread ModeClaudeBypass, got %q", app.activeThread().Mode)
	}

	// 2. Picking a permission mode on a bound Antigravity thread remembers it for Antigravity
	//    independently without overwriting Claude's remembered mode.
	if err := tester.Click("Align DataTable hairlines to Arc foundation"); err != nil {
		t.Fatalf("select Antigravity thread: %v", err)
	}
	if err := tester.Click("自动模式 ▾"); err != nil {
		t.Fatalf("open Antigravity permission popover: %v", err)
	}
	if err := tester.Click("跳过权限"); err != nil {
		t.Fatalf("select Antigravity bypass: %v", err)
	}
	if app.activeThread().Mode != agent.ModeAgyBypass {
		t.Fatalf("expected Antigravity thread ModeAgyBypass, got %q", app.activeThread().Mode)
	}

	// 3. Opening a fresh blank tab inherits Claude's remembered mode (since LastProvider defaults to Claude).
	blank := app.openBlankTab(app.focusedPane())
	if blank.NewProvider != ProviderClaude || blank.NewMode != agent.ModeClaudeBypass {
		t.Fatalf("expected blank tab to inherit Claude ModeClaudeBypass, got prov=%q mode=%q", blank.NewProvider, blank.NewMode)
	}
	tester.Frame()

	// 4. Switching the blank tab to Antigravity picks Antigravity's remembered mode;
	//    picking a different mode on the blank tab updates & persists Antigravity's memory.
	if err := tester.Click("Claude ▾"); err != nil {
		t.Fatalf("open blank tab model picker: %v", err)
	}
	if err := tester.Click("Antigravity ›"); err != nil {
		t.Fatalf("switch blank picker to Antigravity: %v", err)
	}
	if err := tester.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("open Gemini 4 Neon effort submenu: %v", err)
	}
	if err := tester.Click("超高"); err != nil {
		t.Fatalf("pick Extra High effort: %v", err)
	}
	if blank.NewProvider != ProviderAntigravity || blank.NewMode != agent.ModeAgyBypass {
		t.Fatalf("expected blank tab switched to Antigravity to inherit ModeAgyBypass, got prov=%q mode=%q", blank.NewProvider, blank.NewMode)
	}
	if err := tester.Click("跳过权限 ▾"); err != nil {
		t.Fatalf("open blank Antigravity permission popover: %v", err)
	}
	if err := tester.Click("自动改文件"); err != nil {
		t.Fatalf("select Antigravity accept-edits on blank tab: %v", err)
	}
	if blank.NewMode != agent.ModeAgyAcceptEdits {
		t.Fatalf("expected blank tab ModeAgyAcceptEdits, got %q", blank.NewMode)
	}

	// 5. Creating a new worktree via the sidebar "+" modal inherits the remembered mode
	//    for the selected provider (Antigravity -> accept-edits) instead of resetting to auto.
	if err := tester.Click("在 acme/api-server 新建 Worktree"); err != nil {
		t.Fatalf("open new worktree modal: %v", err)
	}
	if err := tester.Click("以对话方式打开"); err != nil {
		t.Fatalf("submit new worktree modal: %v", err)
	}
	created := app.activeThread()
	if created == nil || created.Provider != ProviderAntigravity || created.Mode != agent.ModeAgyAcceptEdits {
		t.Fatalf("expected new worktree thread to inherit Antigravity accept-edits, got %+v", created)
	}

	// 6. Reloading preferences into a fresh App (simulating app restart) preserves
	//    per-provider permission mode memory for both new tabs and new worktrees.
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.DefaultModes["claude"] != string(agent.ModeClaudeBypass) ||
		loaded.DefaultModes["antigravity"] != string(agent.ModeAgyAcceptEdits) {
		t.Fatalf("unexpected persisted DefaultModes: %+v", loaded.DefaultModes)
	}
	reloaded := NewApp()
	reloaded.DisableLiveTerminal()
	reloaded.ApplyPreferences(prefsPath, loaded)
	reloadedTab := reloaded.newBlankTab()
	if reloadedTab.NewProvider != ProviderAntigravity || reloadedTab.NewMode != agent.ModeAgyAcceptEdits {
		t.Fatalf("expected reloaded blank tab Antigravity accept-edits, got prov=%q mode=%q", reloadedTab.NewProvider, reloadedTab.NewMode)
	}
	if got := reloaded.defaultModeFor(ProviderClaude); got != agent.ModeClaudeBypass {
		t.Fatalf("expected reloaded Claude default mode bypassPermissions, got %q", got)
	}
}
