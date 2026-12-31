package coveui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/core"

	"github.com/egoist/mygo/ui"
)

func TestRemembersLastSelectedBranchAndModelAcrossModalBlankTabAndRestart(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	prefsPath := filepath.Join(t.TempDir(), "prefs.json")
	app.PrefsPath = prefsPath
	// Mark repo-2 as real so selections persist immediately to prefsPath.
	promoteTestRepoReal(t, app, "repo-2")

	// 1. Open New Worktree modal for acme/web-console and pick release/v2 + Antigravity Gemini 4 Neon (High).
	if err := tester.Click("在 acme/web-console 新建 Worktree"); err != nil {
		t.Fatalf("open New Worktree modal: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("基准分支 main"); err != nil {
		t.Fatalf("open base branch dropdown: %v", err)
	}
	if err := tester.Click("release/v2"); err != nil {
		t.Fatalf("select release/v2: %v", err)
	}
	if err := tester.Click("Agent Claude"); err != nil {
		t.Fatalf("open agent dropdown: %v", err)
	}
	if err := tester.Click("Antigravity"); err != nil {
		t.Fatalf("select Antigravity provider: %v", err)
	}
	if err := tester.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("select Gemini 4 Neon: %v", err)
	}
	app.NewWorktree.Open = false
	app.NewWorktree.AgentDropOpen = false

	// 2. Reopening the modal on the same repo must pre-select release/v2 + Antigravity Gemini 4 Neon.
	var repo2 Repo
	for _, r := range app.repos() {
		if r.ID == "repo-2" {
			repo2 = r
		}
	}
	app.openNewWorktreeModal(repo2)
	if app.NewWorktree.BaseBranch != "release/v2" {
		t.Fatalf("expected remembered BaseBranch 'release/v2', got %q", app.NewWorktree.BaseBranch)
	}
	if app.NewWorktree.Provider != ProviderAntigravity || app.NewWorktree.ModelID != "gemini-4-neon-high" || app.NewWorktree.Effort != "high" {
		t.Fatalf("expected remembered Antigravity Gemini 4 Neon (high), got prov=%q model=%q effort=%q",
			app.NewWorktree.Provider, app.NewWorktree.ModelID, app.NewWorktree.Effort)
	}

	// 3. Opening a new blank tab also inherits the remembered provider & model.
	blank := app.openBlankTab(app.focusedPane())
	if blank.NewProvider != ProviderAntigravity || blank.NewModelID != "gemini-4-neon-high" {
		t.Fatalf("expected blank tab to inherit Antigravity gemini-4-neon-high, got provider=%q model=%q", blank.NewProvider, blank.NewModelID)
	}

	// 4. Reload preferences into a fresh App (simulating restart) and verify persistence.
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app2 := NewApp()
	app2.DisableLiveTerminal()
	app2.ApplyPreferences(prefsPath, loaded)
	// Restore repo2 branches list (in live runtime syncRealRepoAsync populates Branches).
	updateTestRepo(t, app2, "repo-2", func(cr *core.Repo) { cr.Branches = []string{"main", "release/v2"} })
	repo2 = *app2.repoByID("repo-2")
	app2.openNewWorktreeModal(repo2)
	if app2.NewWorktree.BaseBranch != "release/v2" {
		t.Fatalf("expected persisted BaseBranch 'release/v2' after restart, got %q", app2.NewWorktree.BaseBranch)
	}
	if app2.NewWorktree.Provider != ProviderAntigravity || app2.NewWorktree.ModelID != "gemini-4-neon-high" {
		t.Fatalf("expected persisted provider/model after restart, got prov=%q model=%q", app2.NewWorktree.Provider, app2.NewWorktree.ModelID)
	}

	// 5. If the remembered branch was deleted on disk, fall back cleanly to branches[0].
	repo2.Branches = []string{"main", "develop"}
	if got := app2.preferredBaseBranch(repo2); got != "main" {
		t.Fatalf("expected fallback to 'main' when saved branch is gone, got %q", got)
	}
}

func TestSettingsPerAgentDefaultModel(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "cove", "preferences.json")
	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = prefsPath
	app.LastProvider = ProviderClaude

	// Open a blank tab before visiting Settings so we can verify live sync of
	// untouched blank tabs when their provider's default model changes.
	blankTab := app.openBlankTab(app.focusedPane())
	tester.Frame()
	if blankTab.NewModelID != "" || blankTab.NewEffort != "" {
		t.Fatalf("expected initial blank tab default empty, got model=%q effort=%q", blankTab.NewModelID, blankTab.NewEffort)
	}

	// Open Settings -> Agents.
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("click Settings: %v", err)
	}
	clickSettingsAgentsNav(t, tester, app)

	// 1. Configure Claude default model -> Claude Opus · Extra High.
	if err := tester.Click("Claude Default model"); err != nil {
		t.Fatalf("open Claude default model picker: %v", err)
	}
	if !app.ModelPicker.Open || !app.ModelPicker.ForSettings || app.ModelPicker.Provider != ProviderClaude {
		t.Fatalf("expected Settings model picker open for Claude, got %+v", app.ModelPicker)
	}
	if err := tester.Click("Claude Opus"); err != nil {
		t.Fatalf("click Claude Opus: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-agent-model-picker-en.png"), tester.Image())
	}
	if err := tester.Click("Extra High"); err != nil {
		t.Fatalf("click Extra High effort: %v", err)
	}
	if app.ModelPicker.Open {
		t.Fatalf("expected Settings model picker closed after selecting effort")
	}
	if app.DefaultModels[ProviderClaude] != "opus" || app.DefaultEfforts[ProviderClaude] != "xhigh" {
		t.Fatalf("expected Claude default opus/xhigh, got %q/%q", app.DefaultModels[ProviderClaude], app.DefaultEfforts[ProviderClaude])
	}
	if blankTab.NewModelID != "opus" || blankTab.NewEffort != "xhigh" {
		t.Fatalf("expected open blank tab to sync to Claude default opus/xhigh, got %q/%q", blankTab.NewModelID, blankTab.NewEffort)
	}

	// 2. Configure Codex default model -> GPT-5.4 · Low.
	if err := tester.Click("Codex Default model"); err != nil {
		t.Fatalf("open Codex default model picker: %v", err)
	}
	if err := tester.Click("GPT-5.4"); err != nil {
		t.Fatalf("click GPT-5.4: %v", err)
	}
	if err := tester.Click("Low"); err != nil {
		t.Fatalf("click Low: %v", err)
	}
	if app.DefaultModels[ProviderCodex] != "gpt-5.4" || app.DefaultEfforts[ProviderCodex] != "low" {
		t.Fatalf("expected Codex default gpt-5.4/low, got %q/%q", app.DefaultModels[ProviderCodex], app.DefaultEfforts[ProviderCodex])
	}

	// 3. Configure Antigravity default model -> Gemini 4 Neon · Extra High (concrete ID).
	if err := tester.Click("Antigravity Default model"); err != nil {
		t.Fatalf("open Antigravity default model picker: %v", err)
	}
	if err := tester.Click("Gemini 4 Neon"); err != nil {
		t.Fatalf("click Gemini 4 Neon: %v", err)
	}
	if err := tester.Click("Extra High"); err != nil {
		t.Fatalf("click Extra High for Antigravity: %v", err)
	}
	if app.DefaultModels[ProviderAntigravity] != "gemini-4-neon-xhigh" || app.DefaultEfforts[ProviderAntigravity] != "xhigh" {
		t.Fatalf("expected Antigravity default gemini-4-neon-xhigh/xhigh, got %q/%q",
			app.DefaultModels[ProviderAntigravity], app.DefaultEfforts[ProviderAntigravity])
	}

	// 4. Configure OpenCode default model -> DeepSeek Reasoner (deepseek/deepseek-reasoner).
	if err := tester.Click("OpenCode Default model"); err != nil {
		t.Fatalf("open OpenCode default model picker: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-opencode-picker-en.png"), tester.Image())
	}
	if err := tester.Click("DeepSeek Reasoner"); err != nil {
		t.Fatalf("click OpenCode model DeepSeek Reasoner: %v", err)
	}
	if app.DefaultModels[ProviderOpenCode] != "deepseek/deepseek-reasoner" || app.DefaultEfforts[ProviderOpenCode] != "" {
		t.Fatalf("expected OpenCode default deepseek/deepseek-reasoner, got %q/%q",
			app.DefaultModels[ProviderOpenCode], app.DefaultEfforts[ProviderOpenCode])
	}

	// 4b. Configure Hermes default model -> Hermes 4 405B (nousresearch/hermes-4-405b).
	clickInSettings(t, tester, "Hermes Default model")
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-hermes-picker-en.png"), tester.Image())
	}
	if err := tester.Click("Hermes 4 405B"); err != nil {
		t.Fatalf("click Hermes model Hermes 4 405B: %v", err)
	}
	if app.DefaultModels[ProviderHermes] != "nousresearch/hermes-4-405b" || app.DefaultEfforts[ProviderHermes] != "" {
		t.Fatalf("expected Hermes default nousresearch/hermes-4-405b, got %q/%q",
			app.DefaultModels[ProviderHermes], app.DefaultEfforts[ProviderHermes])
	}

	// Configuring other agents in Settings must not overwrite LastProvider.
	if app.LastProvider != ProviderClaude {
		t.Fatalf("expected LastProvider preserved as Claude, got %q", app.LastProvider)
	}

	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-agents-models-light-en.png"), tester.Image())
	}

	// 5. Verify Escape dismisses open Settings model picker without closing Settings.
	clickInSettings(t, tester, "Claude Default model")
	tester.Key(0, ui.KeyEscape)
	if app.ModelPicker.Open || !app.ShowSettings {
		t.Fatalf("expected Escape to close only Settings model picker, open=%v showSettings=%v", app.ModelPicker.Open, app.ShowSettings)
	}

	// 6. Verify persistence on disk and reload into a fresh App instance.
	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load preferences: %v", err)
	}
	if saved.DefaultModels["claude"] != "opus" || saved.DefaultEfforts["claude"] != "xhigh" ||
		saved.DefaultModels["codex"] != "gpt-5.4" || saved.DefaultEfforts["codex"] != "low" ||
		saved.DefaultModels["antigravity"] != "gemini-4-neon-xhigh" || saved.DefaultEfforts["antigravity"] != "xhigh" ||
		saved.DefaultModels["opencode"] != "deepseek/deepseek-reasoner" ||
		saved.DefaultModels["hermes"] != "nousresearch/hermes-4-405b" {
		t.Fatalf("unexpected persisted defaults: models=%+v efforts=%+v", saved.DefaultModels, saved.DefaultEfforts)
	}

	reloaded := NewApp()
	reloaded.DisableLiveTerminal()
	reloaded.ApplyPreferences(prefsPath, saved)
	if reloaded.defaultModelIDFor(ProviderClaude) != "opus" || reloaded.defaultEffortFor(ProviderClaude) != "xhigh" ||
		reloaded.defaultModelIDFor(ProviderCodex) != "gpt-5.4" || reloaded.defaultEffortFor(ProviderCodex) != "low" ||
		reloaded.defaultModelIDFor(ProviderAntigravity) != "gemini-4-neon-xhigh" || reloaded.defaultEffortFor(ProviderAntigravity) != "xhigh" ||
		reloaded.defaultModelIDFor(ProviderOpenCode) != "deepseek/deepseek-reasoner" ||
		reloaded.defaultModelIDFor(ProviderHermes) != "nousresearch/hermes-4-405b" {
		t.Fatalf("unexpected reloaded defaults: models=%+v efforts=%+v", reloaded.DefaultModels, reloaded.DefaultEfforts)
	}

	// New blank tab and New Worktree modal inherit the persisted defaults.
	reloadedTab := reloaded.newBlankTab()
	if reloadedTab.NewModelID != "opus" || reloadedTab.NewEffort != "xhigh" {
		t.Fatalf("expected reloaded blank tab opus/xhigh, got %q/%q", reloadedTab.NewModelID, reloadedTab.NewEffort)
	}
	reloaded.openNewWorktreeModal(Repo{ID: "test-repo", Name: "example/repo", BaseBranch: "main"})
	if reloaded.NewWorktree.ModelID != "opus" || reloaded.NewWorktree.Effort != "xhigh" {
		t.Fatalf("expected reloaded NewWorktree modal opus/xhigh, got %q/%q", reloaded.NewWorktree.ModelID, reloaded.NewWorktree.Effort)
	}

	// 7. Verify resetting Codex back to Default (CLI) clears persisted entry.
	clickInSettings(t, tester, "Codex Default model")
	if err := tester.Click("Default (CLI)"); err != nil {
		t.Fatalf("click Default (CLI): %v", err)
	}
	if app.defaultModelIDFor(ProviderCodex) != "" || app.defaultEffortFor(ProviderCodex) != "" {
		t.Fatalf("expected Codex reset to empty default, got %q/%q", app.defaultModelIDFor(ProviderCodex), app.defaultEffortFor(ProviderCodex))
	}
	saved2, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("reload preferences after reset: %v", err)
	}
	if saved2.DefaultModels["codex"] != "" || saved2.DefaultEfforts["codex"] != "" {
		t.Fatalf("expected Codex removed from persisted defaults, got models=%+v efforts=%+v", saved2.DefaultModels, saved2.DefaultEfforts)
	}

	// 8. Missing CLI disables the Default model trigger so it cannot open the picker.
	mockCLIPath(t, ProviderClaude, ProviderAntigravity, ProviderOpenCode, ProviderHermes, ProviderZCode)
	app.RefreshCLIStatus()
	app.Sync()
	tester.Frame()
	if rect, ok := tester.Find("Codex Default model"); ok {
		tester.ClickAt(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
	}
	if app.ModelPicker.Open {
		t.Fatalf("expected missing Codex CLI default model trigger to stay disabled")
	}
	app.CLIStatus = nil

	// 9. Render Dark + zh-Hans Settings -> Agents view and verify search matches "默认模型".
	app.ThemeMode = 2
	app.SetLocale("zh-Hans")
	tester.SetLocale("zh-Hans")
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-agents-models-dark-zh.png"), tester.Image())
	}
	app.SettingsSearch = "默认模型"
	tester.Frame()
	if !tester.HasText("Claude") || !tester.HasText("Codex") || !tester.HasText("Antigravity") || !tester.HasText("OpenCode") || !tester.HasText("Hermes") || !tester.HasText("ZCode") {
		t.Fatalf("expected searching '默认模型' in Settings to match all 6 agents")
	}
}

func TestTypographySettingsFontSizeAndPickers(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	app.ThemeMode = 1
	app.ApplyPreferences(prefsPath, config.Preferences{
		Onboarded: true,
		Locale:    "en",
		ThemeMode: 1,
	})
	app.listFontFamiliesFunc = func() []ui.FontFamily {
		return []ui.FontFamily{
			{Name: ".SF NS"}, // internal system family should be filtered out
			{Name: "Inter", Registered: true},
			{Name: "Georgia"},
			{Name: "Helvetica Neue"},
			{Name: "JetBrains Mono", Monospaced: true},
			{Name: "SF Mono", Monospaced: true},
			{Name: "Fira Code", Monospaced: true},
		}
	}
	app.SettingsSection = settingsSecAppearance
	app.OpenSettings()

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	tester.Frame()

	// 1. The default renders 14 px body text and hides the Reset button.
	if got := app.EffectiveFontSize(); got != 14 {
		t.Fatalf("expected default font size 14, got %d", got)
	}
	wantZoom := float32(14) / 13
	if gotZoom := app.uiCtx.Zoom(); gotZoom < wantZoom-0.01 || gotZoom > wantZoom+0.01 {
		t.Fatalf("expected initial zoom ~%v, got %v", wantZoom, gotZoom)
	}
	if !tester.HasText("14 px") {
		t.Fatalf("expected '14 px' readout in Appearance settings")
	}
	if _, ok := tester.Find("Reset"); ok {
		t.Fatalf("expected Reset button hidden at default font size")
	}

	// 2. Increase / decrease / reset via Appearance stepper controls.
	if err := tester.Click("Increase font size"); err != nil {
		t.Fatalf("click increase font size: %v", err)
	}
	if err := tester.Click("Increase font size"); err != nil {
		t.Fatalf("click increase font size 2nd time: %v", err)
	}
	tester.Frame()
	if app.EffectiveFontSize() != 16 {
		t.Fatalf("expected font size 16, got %d", app.EffectiveFontSize())
	}
	wantZoom = float32(16) / 13
	if gotZoom := app.uiCtx.Zoom(); gotZoom < wantZoom-0.01 || gotZoom > wantZoom+0.01 {
		t.Fatalf("expected zoom ~%v, got %v", wantZoom, gotZoom)
	}
	if !tester.HasText("16 px") {
		t.Fatalf("expected '16 px' readout in Appearance settings")
	}
	if err := tester.Click("Decrease font size"); err != nil {
		t.Fatalf("click decrease font size: %v", err)
	}
	if app.EffectiveFontSize() != 15 {
		t.Fatalf("expected font size 15 after decrease, got %d", app.EffectiveFontSize())
	}
	if err := tester.Click("Reset"); err != nil {
		t.Fatalf("click Reset: %v", err)
	}
	if app.EffectiveFontSize() != config.DefaultFontSize {
		t.Fatalf("expected font size reset to %d, got %d", config.DefaultFontSize, app.EffectiveFontSize())
	}

	// 3. Global Cmd+= / Cmd+- / Cmd+0 shortcuts adjust and reset font size.
	tester.Key(ui.Cmd, ui.KeyEqual)
	tester.Key(ui.Cmd, ui.KeyEqual)
	if app.EffectiveFontSize() != 16 {
		t.Fatalf("expected Cmd+= twice -> 16, got %d", app.EffectiveFontSize())
	}
	tester.Key(ui.Cmd, ui.KeyMinus)
	if app.EffectiveFontSize() != 15 {
		t.Fatalf("expected Cmd+- -> 15, got %d", app.EffectiveFontSize())
	}
	tester.Key(ui.Cmd, ui.Key0)
	if app.EffectiveFontSize() != config.DefaultFontSize {
		t.Fatalf("expected Cmd+0 -> %d, got %d", config.DefaultFontSize, app.EffectiveFontSize())
	}

	// 4. Interface font picker: hidden dot-prefixed fonts filtered, search works, selection applies.
	if err := tester.Click("Interface font Default"); err != nil {
		t.Fatalf("open interface font picker: %v", err)
	}
	if !app.FontPicker.Open || app.FontPicker.MonospacedOnly {
		t.Fatalf("expected UI font picker open (MonospacedOnly=false), got %+v", app.FontPicker)
	}
	if tester.HasText(".SF NS") {
		t.Fatalf("expected internal .SF NS font filtered from picker")
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-appearance-font-picker-light.png"), tester.Image())
	}
	app.FontPicker.Query = "geor"
	app.Sync()
	tester.Frame()
	if !tester.HasText("Georgia") || tester.HasText("Helvetica Neue") {
		t.Fatalf("expected font search 'geor' to filter down to Georgia")
	}
	if err := tester.Click("Georgia"); err != nil {
		t.Fatalf("pick Georgia: %v", err)
	}
	if app.UIFont != "Georgia" || app.FontPicker.Open {
		t.Fatalf("expected UIFont=Georgia and picker closed, got ui=%q open=%v", app.UIFont, app.FontPicker.Open)
	}
	tester.Frame()
	if !strings.HasPrefix(app.MarkdownOpts.Theme.Font, "Georgia, ") {
		t.Fatalf("expected MarkdownOpts.Theme.Font to start with Georgia, got %q", app.MarkdownOpts.Theme.Font)
	}

	// 5. Code font picker: only monospaced fonts listed; selection updates Markdown + DiffView.
	if err := tester.Click("Code font Default"); err != nil {
		t.Fatalf("open code font picker: %v", err)
	}
	if !app.FontPicker.Open || !app.FontPicker.MonospacedOnly {
		t.Fatalf("expected code font picker open (MonospacedOnly=true), got %+v", app.FontPicker)
	}
	if tester.HasText("Helvetica Neue") {
		t.Fatalf("expected proportional font Helvetica Neue excluded from code font picker")
	}
	if !tester.HasText("JetBrains Mono") || !tester.HasText("Fira Code") {
		t.Fatalf("expected monospaced fonts visible in code font picker")
	}
	if err := tester.Click("JetBrains Mono"); err != nil {
		t.Fatalf("pick JetBrains Mono: %v", err)
	}
	if app.MonoFont != "JetBrains Mono" || app.FontPicker.Open {
		t.Fatalf("expected MonoFont=JetBrains Mono and picker closed, got mono=%q open=%v", app.MonoFont, app.FontPicker.Open)
	}
	tester.Frame()
	if !strings.HasPrefix(app.MarkdownOpts.Theme.CodeFont, "JetBrains Mono, ") {
		t.Fatalf("expected MarkdownOpts.Theme.CodeFont to start with JetBrains Mono, got %q", app.MarkdownOpts.Theme.CodeFont)
	}

	// 6. Set font size to 15 and verify persistence round-trip and DiffView font propagation.
	app.SetFontSize(15)
	app.persistWG.Wait()
	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load preferences: %v", err)
	}
	if saved.FontSize != 15 || saved.UIFont != "Georgia" || saved.MonoFont != "JetBrains Mono" {
		t.Fatalf("unexpected persisted typography: size=%d ui=%q mono=%q", saved.FontSize, saved.UIFont, saved.MonoFont)
	}
	reloaded := NewApp()
	reloaded.DisableLiveTerminal()
	reloaded.ApplyPreferences(prefsPath, saved)
	if reloaded.EffectiveFontSize() != 15 || reloaded.UIFont != "Georgia" || reloaded.MonoFont != "JetBrains Mono" {
		t.Fatalf("unexpected reloaded typography: size=%d ui=%q mono=%q", reloaded.EffectiveFontSize(), reloaded.UIFont, reloaded.MonoFont)
	}

	// Verify DiffView picks up the selected CodeFont when workspace is rendered.
	app.closeSettings()
	app.ShowDiff = true
	app.Sync()
	tester.Frame()
	if th := app.activeThread(); th != nil && len(th.Files) > 0 {
		if !strings.HasPrefix(th.Files[0].PanelDiff.Font.Family, "JetBrains Mono, ") {
			t.Fatalf("expected DiffView Font.Family to start with JetBrains Mono, got %q", th.Files[0].PanelDiff.Font.Family)
		}
		if vh := th.Files[0].PanelDiff.ViewportHeight(); vh <= 0 {
			n, ok := tester.Find("New text")
			t.Fatalf("expected DiffView ViewportHeight > 0, got %v (hunks=%d comparing=%v findNewText=%v bounds=%+v)", vh, len(th.Files[0].PanelDiff.Hunks()), th.Files[0].PanelDiff.Comparing(), ok, n)
		}
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-workspace-font15-light.png"), tester.Image())
	}

	// 7. Dark + zh-Hans Settings -> Appearance snapshot & search filtering.
	app.ThemeMode = 2
	app.SetLocale("zh-Hans")
	tester.SetLocale("zh-Hans")
	app.SettingsSection = settingsSecAppearance
	app.OpenSettings()
	app.Sync()
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-appearance-typography-dark-zh.png"), tester.Image())
	}
	app.SettingsSearch = "字号"
	app.Sync()
	tester.Frame()
	if !tester.HasText("15 px") {
		t.Fatalf("expected searching '字号' to keep Font size row visible")
	}

	// 8. Reset Interface font and Code font back to Default clears saved overrides.
	app.SettingsSearch = ""
	app.Sync()
	tester.Frame()
	if err := tester.Click("界面字体 Georgia"); err != nil {
		t.Fatalf("reopen UI font picker: %v", err)
	}
	if err := tester.Click("系统默认"); err != nil {
		t.Fatalf("reset UI font to default: %v", err)
	}
	if app.UIFont != "" {
		t.Fatalf("expected UIFont cleared, got %q", app.UIFont)
	}
	if err := tester.Click("代码字体 JetBrains Mono"); err != nil {
		t.Fatalf("reopen Code font picker: %v", err)
	}
	if err := tester.Click("系统默认"); err != nil {
		t.Fatalf("reset Code font to default: %v", err)
	}
	if app.MonoFont != "" {
		t.Fatalf("expected MonoFont cleared, got %q", app.MonoFont)
	}
}
