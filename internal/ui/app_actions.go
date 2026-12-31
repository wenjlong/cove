package coveui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"cove/internal/bots"
	"cove/internal/components"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
)

// OpenSettings toggles or opens the Arc-styled Settings page.
func (a *App) OpenSettings() {
	if a.remoteWorkspace() != nil {
		a.SettingsSection = settingsSecRemote
		a.SettingsSearch = ""
	}
	a.ShowOnboarding = false
	a.closeTransientMenus()
	a.CommandPalette.Open = false
	a.ShowSettings = true
	if a.remoteWorkspace() == nil && len(a.ExternalSync.Sources) == 0 && (a.Win != nil || a.externalSyncDetectFunc != nil) {
		a.RefreshExternalSyncSources()
	}
	a.Sync()
}

// OpenOnboarding reopens the 2-step setup wizard from step 1.
func (a *App) OpenOnboarding() {
	if a.remoteWorkspace() != nil {
		a.toast(a.t("hosts.unsupported"))
		return
	}
	a.closeTransientMenus()
	a.CommandPalette.Open = false
	a.OnboardingStep = 0
	a.ShowOnboarding = true
	a.Sync()
}

// DisableLiveTerminal disables spawning real PTY subprocesses (useful in
// headless tests where only the fallback log view should run).
func (a *App) DisableLiveTerminal() {
	a.openTerminal = nil
	a.openAgentTerminal = nil
	a.loadSessionTranscript = nil
	if a.Harnesses == nil && headlessHarnessRegistry != nil {
		a.Harnesses = headlessHarnessRegistry(a)
	}
	if a.probeConnectorCLIsFunc == nil {
		// Prevent headless UI tests from probing the host machine's real PATH/CLIs.
		a.probeConnectorCLIsFunc = func(_ context.Context, kind bots.ConnectorKind) []bots.ConnectorCLIStatus {
			specs := bots.ConnectorCLIsForKind(kind)
			out := make([]bots.ConnectorCLIStatus, 0, len(specs))
			for _, sp := range specs {
				out = append(out, bots.ConnectorCLIStatus{Spec: sp})
			}
			return out
		}
	}
}

// NewTab opens a blank "New Chat" tab in the currently focused chat pane.
func (a *App) NewTab() {
	// Keep native menu accelerators and global shortcuts consistent across
	// Settings, Onboarding, and non-workspace pages (including remote-bots).
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	if r := a.remoteWorkspace(); r != nil {
		a.openRemoteBlankTab(a.focusedPane(), r.host)
		a.markTabs()
		return
	}
	a.openBlankTab(a.focusedPane())
	a.markTabs()
}

// SetLocale switches the active UI language (any supported BCP 47 tag in
// i18n.Supported, or "" to follow the OS locale) and syncs MyGo's native
// application locale and desktop menu bar when running live.
func (a *App) SetLocale(tag string) {
	if tag == "" {
		a.LocaleOverride = ""
	} else {
		a.LocaleOverride = i18n.Normalize(tag)
	}
	effective := a.LocaleOverride
	if a.Win != nil {
		mygo.App.SetLocale(a.LocaleOverride)
		if effective == "" {
			effective = mygo.App.Locale()
		}
	}
	if a.OnLocaleChanged != nil {
		a.OnLocaleChanged(i18n.Normalize(effective))
	}
}

func (a *App) lang() string {
	if a.LocaleOverride != "" {
		return i18n.Normalize(a.LocaleOverride)
	}
	// Never read reactive uiCtx.Locale() from a background goroutine while
	// deferSignalSync is active; fall back to lastLocale captured on the UI thread.
	if a.uiCtx != nil && !a.deferSignalSync.Load() {
		return i18n.Normalize(a.uiCtx.Locale())
	}
	return a.currentLocaleTag()
}

func (a *App) markCopied(key string) {
	c := a.uiCtx
	if a.copiedUntil == nil {
		a.copiedUntil = map[string]time.Time{}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	expiry := now.Add(1600 * time.Millisecond)
	a.copiedUntil[key] = expiry
	a.markChat()
	a.markSettings()
	if c != nil {
		c.After(1600*time.Millisecond, func() {
			if cur, ok := a.copiedUntil[key]; ok && !cur.After(expiry) {
				delete(a.copiedUntil, key)
				a.markChat()
				a.markSettings()
			}
		})
	}
}

func (a *App) isCopied(key string) bool {
	c := a.uiCtx
	if a.copiedUntil == nil {
		return false
	}
	until, ok := a.copiedUntil[key]
	if !ok {
		return false
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if until.After(now) {
		return true
	}
	delete(a.copiedUntil, key)
	return false
}

func (a *App) armConfirm(key string) {
	c := a.uiCtx
	if a.confirmUntil == nil {
		a.confirmUntil = map[string]time.Time{}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	expiry := now.Add(3 * time.Second)
	a.confirmUntil[key] = expiry
	a.markChat()
	a.markSidebar()
	if c != nil {
		c.After(3*time.Second, func() {
			if cur, ok := a.confirmUntil[key]; ok && !cur.After(expiry) {
				delete(a.confirmUntil, key)
				a.markChat()
				a.markSidebar()
			}
		})
	}
}

func (a *App) isConfirmArmed(key string) bool {
	c := a.uiCtx
	if a.confirmUntil == nil {
		return false
	}
	until, ok := a.confirmUntil[key]
	if !ok {
		return false
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if until.After(now) {
		return true
	}
	delete(a.confirmUntil, key)
	return false
}

func (a *App) clearConfirm(key string) {
	delete(a.confirmUntil, key)
	a.markChat()
	a.markSidebar()
}

func (a *App) toast(msg string) {
	// uiCtx.Toast mutates MyGo's reactive toast signal; defer to pendingToast
	// when called off the UI thread so syncScalarSignals flushes it safely.
	if a.uiCtx != nil && !a.deferSignalSync.Load() {
		a.uiCtx.Toast(msg)
		return
	}
	a.pendingToast = msg
}

func (a *App) t(key string) string {
	return i18n.T(a.lang(), key)
}

func (a *App) tf(key string, args map[string]any) string {
	return i18n.Tf(a.lang(), key, args)
}

func (a *App) toggleLocale() {
	a.SetLocale(i18n.NextLocale(a.lang()))
	a.savePreferences()
}

// ToggleSettings opens or closes the Settings page (no-op during Onboarding).
func (a *App) ToggleSettings() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	} else {
		a.OpenSettings()
	}
	a.markScreen()
}

// ToggleCommandPalette opens or closes the Cmd+K Command Palette.
func (a *App) ToggleCommandPalette() {
	if a.remoteWorkspace() != nil || a.ShowOnboarding {
		return
	}
	if a.CommandPalette.Open {
		a.closeCommandPalette()
	} else {
		a.OpenCommandPalette()
	}
	a.markOverlays()
}

// CloseActiveTab closes the active tab in the focused pane when in Workspace mode.
func (a *App) CloseActiveTab() {
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	p := a.focusedPane()
	a.closeTab(p, p.ActiveTab)
	a.markPanes()
}

// RenameActiveTab opens the rename modal for the active tab in Workspace mode.
func (a *App) RenameActiveTab() {
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	p := a.focusedPane()
	if tab := p.currentTab(); tab != nil {
		a.startRenameTab(a.lang(), p, tab)
		a.markOverlays()
	}
}

// ToggleTerminalTray toggles the slide-up terminal tray for the active tab (local or remote).
func (a *App) ToggleTerminalTray() {
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	if tab := a.activeTab(); tab != nil {
		if tab.HostURL != "" {
			if tab.ThreadID == "" {
				return
			}
			tab.ShowTray = !tab.ShowTray
			tab.ensureShowTraySig().Set(tab.ShowTray)
			if tab.ShowTray {
				if rw := a.remoteSessionForTab(tab); rw != nil {
					rw.ensureTerminal(tab.ThreadID, "shell", false)
				}
			}
			a.markChat()
			return
		}
		a.toggleTerminalTrayForTab(tab)
		tab.ensureShowTraySig().Set(tab.ShowTray)
		a.markChat()
	}
}

// hasBlockingOverlayOpen reports whether any floating menu, picker, modal, or
// lightbox is currently active and should prevent workspace shortcuts (such as
// Enter-to-approve) from firing behind the overlay.
func (a *App) hasBlockingOverlayOpen() bool {
	if (a.hosts.open != nil && a.hosts.open.Peek()) ||
		a.CommandPalette.Open ||
		a.TabMenu.Open ||
		a.ModelPicker.Open ||
		a.SimplePicker.Open ||
		a.LangPicker.Open ||
		a.FontPicker.Open ||
		a.sessionMenu.threadID != "" ||
		a.repoMenu.id != "" ||
		a.RenameTab.Open ||
		a.ConfirmDelete.Open ||
		a.CommitModal.Open ||
		a.NewWorktree.Open ||
		a.FolderImport.Open ||
		a.Update.ModalOpen ||
		a.AgentLogModalProvider != "" ||
		a.MobileQRModalOpen ||
		a.LightboxImagePath != "" {
		return true
	}
	if a.quotaPopoverOpen != nil && a.quotaPopoverOpen.Peek() {
		return true
	}
	if a.handoffOpen != nil && a.handoffOpen.Peek() {
		return true
	}
	if a.review.open != nil && a.review.open.Peek() {
		return true
	}
	return false
}

// ToggleSidebar toggles the sidebar on the current page (Workspace, Bots, Inbox, or Agents).
func (a *App) ToggleSidebar() {
	if a.ShowOnboarding || a.ShowSettings {
		return
	}
	switch a.activePage {
	case "bots":
		sig := a.ensureBotsCollapsed()
		sig.Set(!sig.Peek())
		a.markScreen()
		return
	case "inbox":
		sig := a.ensureInboxCollapsed()
		sig.Set(!sig.Peek())
		a.markScreen()
		return
	case "agents":
		sig := a.ensureAgentsCollapsed()
		sig.Set(!sig.Peek())
		a.markScreen()
		return
	}
	a.SidebarHidden = !a.SidebarHidden
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.markScreen()
}

// ToggleDiffPanel toggles the right-hand inspector for the active page
// (Changes inspector on Workspace, or Bots inspector on local/remote Bots).
func (a *App) ToggleDiffPanel() {
	if a.ShowOnboarding || a.ShowSettings {
		return
	}
	if a.activePage == "bots" {
		a.toggleBotsInspector()
		return
	}
	if a.activePage != "" {
		return
	}
	a.toggleDiffPanel()
	if a.ShowDiff {
		if rw, rtab := a.focusedRemoteTab(); rw != nil && rtab != nil && rtab.ThreadID != "" {
			rw.diff = true
			rw.loadDiff()
		}
	}
	a.markScreen()
	a.markDiff()
}

// ToggleSplit toggles side-by-side 2-pane chat mode when on a workspace page.
func (a *App) ToggleSplit() {
	if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
		return
	}
	a.toggleSplitPane()
	a.markPanes()
}

// EffectiveFontSize returns the normalized base UI font size in [11, 18].
func (a *App) EffectiveFontSize() int {
	return config.ClampFontSize(a.FontSize)
}

// EffectiveUIFont returns the active UI font stack, preserving CJK/system fallbacks.
func (a *App) EffectiveUIFont() string {
	return components.ComposeFontStack(a.UIFont, components.UIFont)
}

// EffectiveMonoFont returns the active monospace font stack for code, diffs, and terminals.
func (a *App) EffectiveMonoFont() string {
	return components.ComposeFontStack(a.MonoFont, components.MonoFont)
}

// SetFontSize updates the base font size (clamped to [11, 18]) and persists it.
func (a *App) SetFontSize(size int) {
	clamped := config.ClampFontSize(size)
	if a.FontSize == clamped {
		return
	}
	a.FontSize = clamped
	a.savePreferences()
	a.markSettings()
}

// AdjustFontSize shifts the base font size by delta DIPs (e.g. +1 or -1).
func (a *App) AdjustFontSize(delta int) {
	a.SetFontSize(a.EffectiveFontSize() + delta)
}

// ResetFontSize restores the default appearance font size.
func (a *App) ResetFontSize() {
	a.SetFontSize(config.DefaultFontSize)
}

// SetUIFont sets the primary interface font family ("" restores Cove's default).
func (a *App) SetUIFont(family string) {
	trimmed := strings.TrimSpace(family)
	if a.UIFont == trimmed {
		return
	}
	a.UIFont = trimmed
	a.savePreferences()
	a.Sync()
}

// SetMonoFont sets the primary monospace font family ("" restores Cove's default)
// and updates any live embedded Ghostty terminals immediately.
func (a *App) SetMonoFont(family string) {
	trimmed := strings.TrimSpace(family)
	if a.MonoFont == trimmed {
		return
	}
	a.MonoFont = trimmed
	a.syncTerminalFonts()
	a.savePreferences()
	a.Sync()
}

func (a *App) syncTerminalFonts() {
	font := terminal.Font{Family: a.EffectiveMonoFont()}
	for _, th := range a.threads() {
		if th.Term != nil {
			th.Term.SetFont(font)
		}
		if th.AgentTerm != nil {
			th.AgentTerm.SetFont(font)
		}
	}
}

func (a *App) handleTerminalZoom(z terminal.Zoom) bool {
	// Route Cmd+=/Cmd+-/Cmd+0 inside a focused terminal to Cove's global font
	// size setting so terminal text stays in lockstep with c.SetZoom rather than
	// double-scaling or diverging from the rest of the workspace.
	if z.Reset {
		a.ResetFontSize()
	} else if z.Steps != 0 {
		a.AdjustFontSize(z.Steps)
	}
	return true
}

func (a *App) defaultOpenTerminal(dir string, env []string) (*terminal.Terminal, error) {
	workDir := expandHome(dir)
	if strings.TrimSpace(workDir) == "" {
		workDir, _ = os.Getwd()
	} else if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		// Never silently fall back to Cove's own process CWD when a worktree path is missing.
		return nil, fmt.Errorf("worktree directory does not exist: %s", workDir)
	}
	return terminal.New(terminal.Options{
		Dir:              workDir,
		Env:              env,
		Font:             terminal.Font{Family: a.EffectiveMonoFont()},
		OnZoom:           a.handleTerminalZoom,
		ShellIntegration: true,
	})
}

func (a *App) defaultOpenAgentTerminal(dir string, command []string, env []string) (*terminal.Terminal, error) {
	workDir := expandHome(dir)
	if strings.TrimSpace(workDir) == "" {
		workDir, _ = os.Getwd()
	} else if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		// Never silently fall back to Cove's own process CWD when a worktree path is missing.
		return nil, fmt.Errorf("worktree directory does not exist: %s", workDir)
	}
	return terminal.New(terminal.Options{
		Command:          command,
		Dir:              workDir,
		Env:              env,
		OnZoom:           a.handleTerminalZoom,
		ShellIntegration: true,
	})
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") && !(runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		return p
	}
	home := userHomeDir()
	if home == "" {
		return p
	}
	return filepath.Join(home, filepath.FromSlash(p[2:]))
}

// Close shuts down active agent processes, Ghostty terminals, the embedded
// remote sync server, and the Hook server. It is idempotent so quit paths that
// close before exiting never race with window OnClosed callbacks.
func (a *App) Close() {
	a.closeOnce.Do(func() {
		a.closeLocked()
	})
}

func (a *App) closeLocked() {
	// Desktop host lifecycle: Engine.Close only releases subscriptions/runs;
	// the App owns Registry.Close after Engine, TUI capture, persistence, and
	// any attached-resident lease have finished shutting down.
	defer func() {
		a.engineMu.Lock()
		registry := a.Harnesses
		a.engineMu.Unlock()
		if registry != nil {
			_ = registry.Close(context.Background())
		}
	}()
	var tuiThreads []*Thread
	var tuiReleases []<-chan struct{}
	for _, t := range a.threads() {
		if a.engineBackedThread(t) && (t.AgentTerm != nil || t.cancelTUIStart != nil || t.tuiUsed) {
			tuiThreads = append(tuiThreads, t)
		}
	}
	for _, rw := range a.hosts.sessions {
		if rw != nil {
			rw.closeAllTerminals()
		}
	}
	a.cancelLifecycle()
	if a.resident == nil {
		a.StopRemoteServer()
	} else if a.resident.lease != nil {
		// Release the workspace only after the final queued write.
		defer a.resident.lease.Close()
	}
	if a.Update.cancel != nil {
		a.Update.cancel()
		a.Update.cancel = nil
	}
	a.closeAgentUpdates()
	a.closeQuotaPolling()
	a.stopPRPolling()
	a.stopOverlapPolling()
	var eng *core.Engine
	if a.PrefsPath != "" || a.Engine != nil {
		eng = a.ensureEngine()
	}
	for _, t := range a.threads() {
		if t.Term != nil {
			t.Term.Close()
			t.Term = nil
		}
		t.syncEphemeralSidecar()
		if rel := t.closeAgentTUI(); rel != nil {
			tuiReleases = append(tuiReleases, rel)
		}
	}
	if eng != nil {
		// Stop in-flight Engine runs and persist their finalized transcripts
		// before the final workspace save. Keep the closed Engine available so
		// presentation/TUI sync still writes through the single writer.
		_ = eng.Close()
	}
	if closer, ok := a.Runner.(interface{ Close() }); ok {
		closer.Close()
	}
	if a.bots != nil && a.bots.mgr != nil {
		a.bots.mgr.StopControlServer()
		a.bots.mgr.Connectors().Stop()
		a.bots.mgr.Scheduler().Stop()
	}
	// Drain in-flight background diff refreshes and TUI history syncs before
	// running the final close-time TUI sync and persistence.
	a.diffRefreshWG.Wait()
	a.tuiSyncWG.Wait()
	a.syncTUIThreadsBeforeClose(tuiThreads, tuiReleases)
	a.persistWG.Wait()
	a.savePreferences()
	a.persistWG.Wait()
	a.engineMu.Lock()
	if a.Engine == eng {
		a.Engine = nil
	}
	a.engineMu.Unlock()
}

func (a *App) toggleTerminalTrayForTab(tab *ChatTab) {
	tab.ShowTray = !tab.ShowTray
	if !tab.ShowTray || tab.ThreadID == "" {
		return
	}
	t := a.threadByID(tab.ThreadID)
	if t == nil || a.isRemovingWorktree(t) || t.Term != nil || t.termOpening || a.openTerminal == nil {
		return
	}
	var termEnv []string
	if hookURL := a.hookThreadURLFor(string(t.Provider), t.ID); hookURL != "" {
		termEnv = append(termEnv,
			"COVE_HOOK_URL="+hookURL,
			"COVE_THREAD_ID="+t.ID,
		)
	}
	workDir := a.effectiveWorkDir(t)
	openFn := a.openTerminal
	if a.Win != nil {
		t.termOpening = true
		threadID := t.ID
		go func() {
			term, err := openFn(workDir, termEnv)
			a.postOnUI(func() {
				cur := a.threadByID(threadID)
				if cur == nil {
					if term != nil {
						term.Close()
					}
					return
				}
				cur.termOpening = false
				if err != nil {
					cur.TermErr = err.Error()
					cur.syncEphemeralSidecar()
					a.toast(a.tf("toast.termFallback", map[string]any{"err": err.Error()}))
					a.markChat()
					return
				}
				if cur.Term != nil {
					term.Close()
					return
				}
				cur.Term = term
				cur.TermErr = ""
				cur.syncEphemeralSidecar()
				a.markChat()
			})
		}()
		return
	}
	term, err := openFn(workDir, termEnv)
	if err != nil {
		t.TermErr = err.Error()
		t.syncEphemeralSidecar()
		a.toast(a.tf("toast.termFallback", map[string]any{"err": err.Error()}))
		return
	}
	t.Term = term
	t.TermErr = ""
	t.syncEphemeralSidecar()
}
