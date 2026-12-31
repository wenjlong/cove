package coveui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/config"

	"github.com/egoist/mygo/ui"
)

// clickSettingsAgentsNav clicks the Agents item inside the Settings sidebar
// (distinct from the top-level Agents icon in the left navigation rail).
func clickSettingsAgentsNav(t *testing.T, tester *ui.Tester, app *App) {
	t.Helper()
	above, ok1 := tester.Find(app.t("settings.nav.appearance"))
	below, ok2 := tester.Find(app.t("settings.nav.worktrees"))
	if !ok1 || !ok2 {
		t.Fatalf("settings nav anchors missing: appearance=%v worktrees=%v", ok1, ok2)
	}
	tester.ClickAt(ui.Point{X: above.Center().X, Y: (above.Center().Y + below.Center().Y) / 2})
}

// clickInSettings clicks a labeled control inside the scrollable Settings body,
// scrolling the viewport when lower rows sit outside the window on taller OS
// font metrics (e.g. Linux/Windows CJK fallbacks).
func clickInSettings(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err == nil {
		return
	}
	// Find the main settings-scroll container (rightmost large scroll viewport)
	// and target its left padding margin so nested log scroll views never
	// intercept the scroll event, regardless of UI zoom or sidebar width.
	var scrollRect ui.Rect
	for _, info := range tester.AccessAll() {
		if info.Role == ui.RoleScroll && info.Bounds.W > 200 && info.Bounds.H > 200 && info.Bounds.X >= scrollRect.X {
			scrollRect = info.Bounds
		}
	}
	if scrollRect.W == 0 {
		t.Fatalf("click %s: settings scroll viewport not found", label)
	}
	scrollPt := ui.Point{X: scrollRect.X + 12, Y: scrollRect.Y + scrollRect.H/2}
	for range 12 {
		tester.Scroll(scrollPt, 0, 200)
		tester.Frame()
		if err := tester.Click(label); err == nil {
			return
		}
	}
	tester.Scroll(scrollPt, 0, -4000)
	tester.Frame()
	if err := tester.Click(label); err == nil {
		return
	}
	var lastErr error
	for range 12 {
		tester.Scroll(scrollPt, 0, 200)
		tester.Frame()
		if lastErr = tester.Click(label); lastErr == nil {
			return
		}
	}
	t.Fatalf("click %s: %v", label, lastErr)
}

func TestSettingsPageNavigationAndPersistence(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "cove", "preferences.json")
	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = prefsPath
	initialEnabled := app.enabledAgentCount()

	// Open Settings from sidebar footer gear button.
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("click Settings button: %v", err)
	}
	if !app.ShowSettings {
		t.Fatalf("expected ShowSettings true")
	}
	var generalHeading *ui.Rect
	for _, info := range tester.AccessAll() {
		if info.Name == "General" && info.Bounds.X > app.SidebarWidth {
			r := info.Bounds
			generalHeading = &r
			break
		}
	}
	if generalHeading == nil {
		t.Fatalf("expected General section heading in settings content column")
	}
	if clearance := generalHeading.Y - panelHeaderHeight; clearance < 28 {
		t.Fatalf("expected >= 28px top clearance below settings chrome bar, got %.1fpx (heading.Y=%.1f, bar=%.1f)", clearance, generalHeading.Y, panelHeaderHeight)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-light-en.png"), tester.Image())
	}

	// Switch Theme to Dark right inside Appearance section (shown below General).
	if err := tester.Click("Dark"); err != nil {
		t.Fatalf("click Dark theme segment: %v", err)
	}
	if app.ThemeMode != 2 {
		t.Fatalf("expected ThemeMode 2 (Dark), got %d", app.ThemeMode)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-settings-dark-en.png"), tester.Image())
	}

	// Switch to Agents section and toggle Codex off.
	clickSettingsAgentsNav(t, tester, app)
	if app.SettingsSection != settingsSecAgents {
		t.Fatalf("expected SettingsSection Agents, got %d", app.SettingsSection)
	}
	if err := tester.Click("Toggle Codex"); err != nil {
		t.Fatalf("toggle Codex switch: %v", err)
	}
	if app.EnabledAgents[ProviderCodex] {
		t.Fatalf("expected Codex disabled after switch click")
	}

	// Verify persisted preferences on disk.
	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load persisted settings: %v", err)
	}
	if saved.ThemeMode != 2 || len(saved.EnabledAgents) != initialEnabled-1 {
		t.Fatalf("unexpected saved settings: %+v", saved)
	}

	// Switch to Chinese via the Settings language dropdown and render screenshots.
	if err := tester.Click("General"); err != nil {
		t.Fatalf("click General nav: %v", err)
	}
	if err := tester.Click("Language System (English)"); err != nil {
		t.Fatalf("open Settings language dropdown: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-lang-picker.png"), tester.Image())
	}
	if err := tester.Click("简体中文"); err != nil {
		t.Fatalf("click 简体中文 option: %v", err)
	}
	if err := tester.Click("浅色"); err != nil {
		t.Fatalf("click 浅色 to re-render: %v", err)
	}
	if app.ThemeMode != 1 {
		t.Fatalf("expected ThemeMode 1 (Light) after clicking 浅色, got %d", app.ThemeMode)
	}
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-light-zh.png"), tester.Image())
	}

	// Return to workspace via Back button.
	if err := tester.Click("返回"); err != nil {
		t.Fatalf("click 返回: %v", err)
	}
	if app.ShowSettings {
		t.Fatalf("expected ShowSettings false after clicking Back")
	}
}

func TestSettingsScrollReachesLowerControlsAtMinHeight(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	tester.Resize(880, 580)
	app.OpenSettings()
	tester.Frame()

	if err := tester.Click("Dark"); err == nil {
		t.Fatalf("expected Dark theme segment to start below the 580px viewport")
	}
	clickInSettings(t, tester, "Dark")
	if app.ThemeMode != 2 {
		t.Fatalf("expected scrolling settings to click Dark theme (ThemeMode=2), got %d", app.ThemeMode)
	}
}

func TestSettingsAgentAvailability(t *testing.T) {
	mockCLIPath(t, ProviderCodex)
	app, tester := newHeadlessApp(false, "en")
	app.EnabledAgents[ProviderClaude] = false
	app.RefreshCLIStatus()
	app.OpenSettings()
	app.SettingsSection = settingsSecAgents
	app.Sync()
	tester.Frame()
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-settings-agent-availability-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-settings-agent-availability-dark.png"), tester.Image())
	}

	for _, tc := range []struct {
		label    string
		provider Provider
		enabled  bool
	}{
		{"Toggle Claude", ProviderClaude, false},
		{"Toggle Antigravity", ProviderAntigravity, true},
	} {
		toggle, ok := tester.Find(tc.label)
		if !ok {
			t.Fatalf("expected switch %q to be shown", tc.label)
		}
		tester.ClickAt(ui.Point{X: toggle.X + toggle.W/2, Y: toggle.Y + toggle.H/2})
		if app.EnabledAgents[tc.provider] != tc.enabled {
			t.Fatalf("clicking a missing Agent changed the %s preference", tc.provider)
		}
	}
	if err := tester.Click("Toggle Codex"); err != nil {
		t.Fatalf("click the last available Agent switch: %v", err)
	}
	if !app.EnabledAgents[ProviderCodex] {
		t.Fatal("expected the last available Agent to remain enabled")
	}

	mockCLIPath(t, ProviderCodex, ProviderClaude)
	if err := tester.Click("Re-detect"); err != nil {
		t.Fatalf("re-detect Agent CLIs: %v", err)
	}
	tester.SetLocale("zh-Hans")
	if err := tester.Click("切换 Claude 启用状态"); err != nil {
		t.Fatalf("toggle Claude after detection: %v", err)
	}
	if !app.EnabledAgents[ProviderClaude] {
		t.Fatal("expected to enable Claude after detection")
	}
}

func TestSettingsAutoSaveAndHookConfigCopy(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "prefs.json")
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.PrefsPath = prefsPath
	app.OpenSettings()
	tester.SetLocale("zh-Hans")

	// Edit workspace name without pressing Enter, then navigate to Notifications & copy Hook JSON.
	app.WorkspaceName = "My Custom Cove"
	if err := tester.Click("通知与 Hook"); err != nil {
		t.Fatalf("open notifications section: %v", err)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-settings-notifications-zh.png"), tester.Image())
	}
	if err := tester.Click("复制 JSON"); err != nil {
		t.Fatalf("click 复制 JSON: %v", err)
	}

	// Clicking Back must auto-save WorkspaceName without needing Enter.
	if err := tester.Click("返回"); err != nil {
		t.Fatalf("click 返回: %v", err)
	}
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load saved prefs: %v", err)
	}
	if loaded.WorkspaceName != "My Custom Cove" {
		t.Fatalf("expected auto-saved WorkspaceName %q, got %q", "My Custom Cove", loaded.WorkspaceName)
	}
}

func TestApplyPreferencesPreservesSeqAndDeduplicatesThreadIDs(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "cove", "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)

	// Simulate a persisted preferences.json from an earlier launch where two threads
	// under different repos collided on "th-105", plus another thread at "th-120".
	p := config.DefaultPreferences()
	p.Onboarded = true
	p.Repos = []config.SavedRepo{
		{ID: "repo-101", Name: "org/repo-a", Path: "/tmp/repo-a", BaseBranch: "main"},
		{ID: "repo-102", Name: "org/repo-b", Path: "/tmp/repo-b", BaseBranch: "main"},
	}
	wtAlpha := filepath.Join(t.TempDir(), "alpha")
	wtBeta := filepath.Join(t.TempDir(), "beta")
	wtGamma := filepath.Join(t.TempDir(), "gamma")
	for _, d := range []string{wtAlpha, wtBeta, wtGamma} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p.Threads = []config.SavedThread{
		{ID: "th-105", RepoID: "repo-101", Title: "alpha-task", Branch: "feat/alpha", WorktreePath: wtAlpha, Provider: "claude", ModelLabel: "Claude"},
		{ID: "th-105", RepoID: "repo-102", Title: "beta-task", Branch: "feat/beta", WorktreePath: wtBeta, Provider: "codex", ModelLabel: "Codex"},
		{ID: "th-120", RepoID: "repo-102", Title: "gamma-task", Branch: "feat/gamma", WorktreePath: wtGamma, Provider: "antigravity", ModelLabel: "Antigravity"},
	}
	app.ApplyPreferences(prefsPath, p)

	if len(app.threads()) != 3 {
		t.Fatalf("expected 3 restored threads, got %d", len(app.threads()))
	}
	seen := map[string]bool{}
	for _, th := range app.threads() {
		if th.ID == "" {
			t.Fatalf("expected non-empty thread ID")
		}
		if seen[th.ID] {
			t.Fatalf("duplicate thread ID %q survived ApplyPreferences", th.ID)
		}
		seen[th.ID] = true
	}

	// Next generated IDs must never collide with restored IDs (including th-120).
	for i := 0; i < 30; i++ {
		id := app.nextID("th")
		if seen[id] {
			t.Fatalf("nextID generated colliding thread ID %q", id)
		}
		seen[id] = true
	}

	// Selecting the second thread must mark ONLY its own worktree group active.
	betaID := app.threads()[1].ID
	groupsA := app.groupThreadsByWorktree(app.repos()[0], []*Thread{app.threads()[0]}, betaID)
	groupsB := app.groupThreadsByWorktree(app.repos()[1], []*Thread{app.threads()[1]}, betaID)
	if groupsA[0].containsActive {
		t.Fatalf("expected repo-a worktree NOT active when repo-b thread %q is selected", betaID)
	}
	if !groupsB[0].containsActive {
		t.Fatalf("expected repo-b worktree active when its thread %q is selected", betaID)
	}
}

func TestSplitStorageMigratesLegacyPrefsAndCleansDeletedThreads(t *testing.T) {
	baseDir := t.TempDir()
	prefsPath := filepath.Join(baseDir, "cove", "preferences.json")
	repoDir := filepath.Join(baseDir, "demo")
	wt1 := filepath.Join(baseDir, "demo-1")
	wt2 := filepath.Join(baseDir, "demo-2")
	for _, d := range []string{filepath.Dir(prefsPath), repoDir, wt1, wt2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Write a legacy monolithic preferences.json with inline messages and no threads/ directory.
	legacyJSON := fmt.Sprintf(`{
  "onboarded": true,
  "enabled_agents": ["claude"],
  "repos": [{"id":"repo-1","name":"demo/repo","path":%q,"base_branch":"main"}],
  "threads": [
    {"id":"th-10","repo_id":"repo-1","title":"One","branch":"feat/one","worktree_path":%q,"provider":"claude","messages":[{"id":"m-1","is_user":true,"text":"FIRST_THREAD_BODY"}]},
    {"id":"th-20","repo_id":"repo-1","title":"Two","branch":"feat/two","worktree_path":%q,"provider":"claude","messages":[{"id":"m-2","is_user":true,"text":"SECOND_THREAD_BODY"}]}
  ]
}`, repoDir, wt1, wt2)
	if err := os.WriteFile(prefsPath, []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load legacy: %v", err)
	}
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ApplyPreferences(prefsPath, loaded)

	// ApplyPreferences must automatically split legacy inline messages out into threads/<id>.json.
	if !config.HasThreadMessagesFile(prefsPath, "th-10") || !config.HasThreadMessagesFile(prefsPath, "th-20") {
		t.Fatalf("expected legacy inline messages migrated to per-thread files")
	}
	indexBytes, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(indexBytes), "FIRST_THREAD_BODY") || strings.Contains(string(indexBytes), "SECOND_THREAD_BODY") {
		t.Fatalf("expected migrated preferences.json to strip inline messages")
	}

	// Changing a global setting must not rewrite untouched thread message files.
	th10Path := config.ThreadFilePath(prefsPath, "th-10")
	past := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(th10Path, past, past); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(th10Path)
	if err != nil {
		t.Fatal(err)
	}
	app.ThemeMode = 1
	app.savePreferences()
	afterInfo, err := os.Stat(th10Path)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("expected untouched threads/th-10.json not rewritten on unrelated preference save")
	}

	// Deleting th-20 removes threads/th-20.json automatically while keeping threads/th-10.json intact.
	app.deleteSessionOnly("th-20")
	if config.HasThreadMessagesFile(prefsPath, "th-20") {
		t.Fatalf("expected deleted session file threads/th-20.json to be removed")
	}
	if !config.HasThreadMessagesFile(prefsPath, "th-10") {
		t.Fatalf("expected remaining session file threads/th-10.json preserved")
	}
}
