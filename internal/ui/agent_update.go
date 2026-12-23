package coveui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/core"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// AgentUpdatePhase tracks the lifecycle of checking and updating one local CLI agent.
type AgentUpdatePhase int

const (
	AgentUpdateIdle AgentUpdatePhase = iota
	AgentUpdateChecking
	AgentUpdateUpToDate
	AgentUpdateAvailable
	AgentUpdateUpdating
	AgentUpdateUpdated
	AgentUpdateError
	AgentUpdateInstalling
	AgentUpdateInstalled
)

// AgentUpdateEntry holds per-provider version check state and live update logs.
type AgentUpdateEntry struct {
	Phase          AgentUpdatePhase
	CurrentVersion string
	LatestVersion  string
	InstallMethod  agent.InstallMethod
	ReleaseURL     string
	UpdatePlan     agent.UpdatePlan
	PlanError      string
	Logs           []string
	IsInstall      bool
	ErrorMsg       string
	cancel         context.CancelFunc
}

const maxAgentUpdateLogLines = 80

func (a *App) agentUpdater() *agent.CLIUpdater {
	if a.AgentUpdater == nil {
		a.AgentUpdater = agent.NewCLIUpdater()
	}
	return a.AgentUpdater
}

type agentInstallPreviewCache struct {
	updater  *agent.CLIUpdater
	rev      uint64
	previews map[Provider]string
}

func (a *App) invalidateInstallPreviewCache() {
	a.cliStatusRev++
	a.installPreviewCache.previews = nil
}

// appendAgentUpdateLogs appends a batch of output lines to entry.Logs, bounded
// to maxAgentUpdateLogLines.
func appendAgentUpdateLogs(entry *AgentUpdateEntry, lines []string) {
	if entry == nil || len(lines) == 0 {
		return
	}
	entry.Logs = append(entry.Logs, lines...)
	if len(entry.Logs) > maxAgentUpdateLogLines {
		entry.Logs = append([]string(nil), entry.Logs[len(entry.Logs)-maxAgentUpdateLogLines:]...)
	}
}

// agentLogBatcher coalesces high-frequency stdout/stderr lines from CLI
// updaters/installers into 50ms UI batches calling markSettings() rather than
// triggering a full workspace a.Sync() per line.
type agentLogBatcher struct {
	app   *App
	prov  Provider
	mu    sync.Mutex
	buf   []string
	timer *time.Timer
}

func newAgentLogBatcher(app *App, prov Provider) *agentLogBatcher {
	return &agentLogBatcher{app: app, prov: prov}
}

func (b *agentLogBatcher) Push(line string) {
	b.mu.Lock()
	b.buf = append(b.buf, line)
	if len(b.buf) > maxAgentUpdateLogLines {
		b.buf = b.buf[len(b.buf)-maxAgentUpdateLogLines:]
	}
	if b.app.Win == nil {
		// Headless tests stay synchronous/deterministic without a wall-clock wait.
		lines := b.buf
		b.buf = nil
		b.mu.Unlock()
		b.app.postOnUI(func() {
			appendAgentUpdateLogs(b.app.agentUpdateEntry(b.prov), lines)
			b.app.markSettings()
		})
		return
	}
	if b.timer == nil {
		b.timer = time.AfterFunc(50*time.Millisecond, b.Flush)
	}
	b.mu.Unlock()
}

func (b *agentLogBatcher) Flush() {
	b.mu.Lock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	lines := b.buf
	b.buf = nil
	b.mu.Unlock()
	if len(lines) == 0 {
		return
	}
	b.app.postOnUI(func() {
		appendAgentUpdateLogs(b.app.agentUpdateEntry(b.prov), lines)
		b.app.markSettings()
	})
}

func (a *App) agentUpdateEntry(prov Provider) *AgentUpdateEntry {
	if a.AgentUpdates == nil {
		a.AgentUpdates = make(map[Provider]*AgentUpdateEntry, len(availableModels))
	}
	entry := a.AgentUpdates[prov]
	if entry == nil {
		entry = &AgentUpdateEntry{}
		a.AgentUpdates[prov] = entry
	}
	return entry
}

func formatAgentVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "v") || strings.HasPrefix(v, "V") {
		return "v" + v[1:]
	}
	return "v" + v
}

func agentInstallMethodLabel(m agent.InstallMethod) string {
	switch m {
	case agent.InstallMethodHomebrew, agent.InstallMethodHomebrewCask:
		return "Homebrew"
	case agent.InstallMethodNpm:
		return "npm"
	case agent.InstallMethodPnpm:
		return "pnpm"
	case agent.InstallMethodBun:
		return "Bun"
	case agent.InstallMethodYarn:
		return "Yarn"
	case agent.InstallMethodNative:
		return "Native"
	default:
		return ""
	}
}

func (a *App) closeAgentUpdates() {
	for _, entry := range a.AgentUpdates {
		if entry != nil && entry.cancel != nil {
			entry.cancel()
			entry.cancel = nil
		}
	}
}

// StartAutoAgentUpdateCheck runs a single quiet background check for installed
// local CLI agents shortly after launch when auto-updates are enabled.
func (a *App) StartAutoAgentUpdateCheck() {
	if a.DisableAutoUpdate {
		return
	}
	ctx := a.lifecycleContext()
	go func() {
		timer := time.NewTimer(4 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		a.runOnUI(func() {
			if a.DisableAutoUpdate || ctx.Err() != nil {
				return
			}
			a.CheckAgentUpdates(false)
		})
	}()
}

// OpenAgentSettingsAndCheckUpdates opens Settings directly to the Agents tab
// and triggers a manual update check for all installed CLI agents.
func (a *App) OpenAgentSettingsAndCheckUpdates() {
	if a.remoteWorkspace() != nil {
		return
	}
	a.SettingsSection = settingsSecAgents
	a.OpenSettings()
	a.CheckAgentUpdates(true)
	a.Sync()
}

// CheckAgentUpdates checks all installed local CLI coding agents for newer
// versions in parallel off the UI thread.
func (a *App) CheckAgentUpdates(manual bool) {
	if manual {
		a.agentUpdateChecked = true
	}
	if a.CLIStatus == nil {
		if a.Win != nil {
			go func() {
				agent.HydrateShellPATH()
				status := agent.DetectCLIs()
				a.runOnUI(func() {
					a.applyCLIStatus(status)
					a.checkInstalledAgentsNow(manual)
				})
			}()
			return
		}
		a.applyCLIStatus(agent.DetectCLIs())
	}
	a.checkInstalledAgentsNow(manual)
}

func (a *App) checkInstalledAgentsNow(manual bool) {
	a.agentUpdateChecked = true
	for _, m := range availableModels {
		if known, installed := a.isCLIInstalled(m.Provider); known && installed {
			a.CheckAgentUpdate(m.Provider, manual)
		}
	}
}

// CheckAgentUpdate probes one provider's installed version and checks upstream
// for a newer release without blocking the UI frame.
func (a *App) CheckAgentUpdate(prov Provider, manual bool) {
	st, ok := a.CLIStatus[agent.Provider(prov)]
	if !ok || !st.Installed || st.InWSL() || strings.TrimSpace(st.Path) == "" {
		return
	}
	entry := a.agentUpdateEntry(prov)
	if entry.Phase == AgentUpdateChecking || entry.Phase == AgentUpdateUpdating || entry.Phase == AgentUpdateInstalling {
		return
	}

	prevVer := entry.CurrentVersion
	entry.Phase = AgentUpdateChecking
	entry.IsInstall = false
	entry.ErrorMsg = ""
	a.markSettings()
	a.markSidebar()
	u := a.agentUpdater()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		info := u.CheckProvider(ctx, st)
		a.runOnUI(func() {
			cur := a.agentUpdateEntry(prov)
			if cur.Phase == AgentUpdateUpdating || cur.Phase == AgentUpdateInstalling {
				return
			}
			if info.CurrentVersion != "" {
				cur.CurrentVersion = info.CurrentVersion
			} else if cur.CurrentVersion == "" {
				cur.CurrentVersion = prevVer
			}
			if info.InstallMethod != "" {
				cur.InstallMethod = info.InstallMethod
			}
			if info.UpdatePlan.Command != "" {
				cur.UpdatePlan = info.UpdatePlan
				cur.PlanError = ""
			} else if info.PlanError != "" {
				cur.PlanError = info.PlanError
			}
			if info.ReleaseURL != "" {
				cur.ReleaseURL = info.ReleaseURL
			}
			if info.CheckError != "" {
				if manual {
					cur.Phase = AgentUpdateError
					cur.ErrorMsg = info.CheckError
				} else {
					cur.Phase = AgentUpdateIdle
				}
				return
			}
			cur.LatestVersion = info.LatestVersion
			cur.ErrorMsg = ""
			if info.UpdateAvailable {
				cur.Phase = AgentUpdateAvailable
			} else {
				cur.Phase = AgentUpdateUpToDate
			}
		})
	}()
}

// UpdateAgent runs the resolved in-place upgrade command for prov in a
// background goroutine, streaming output lines and refreshing CLI state upon
// completion.
func (a *App) UpdateAgent(prov Provider) {
	st, ok := a.CLIStatus[agent.Provider(prov)]
	if !ok || !st.Installed || st.InWSL() || strings.TrimSpace(st.Path) == "" {
		return
	}
	entry := a.agentUpdateEntry(prov)
	if entry.Phase == AgentUpdateUpdating || entry.Phase == AgentUpdateInstalling {
		return
	}

	u := a.agentUpdater()
	plan := entry.UpdatePlan
	method := entry.InstallMethod
	if a.Win == nil && strings.TrimSpace(plan.Command) == "" {
		if method == "" {
			method = agent.DetectInstallMethod(st.Path)
		}
		var err error
		plan, err = agent.ResolveUpdatePlan(agent.Provider(prov), st.Path, method, u.LookPath)
		if err != nil {
			entry.Phase = AgentUpdateError
			entry.IsInstall = false
			entry.ErrorMsg = err.Error()
			entry.PlanError = err.Error()
			a.markSettings()
			a.markSidebar()
			return
		}
		entry.UpdatePlan = plan
		entry.InstallMethod = method
		entry.PlanError = ""
	}

	if entry.cancel != nil {
		entry.cancel()
	}
	ctx, cancel := context.WithCancel(a.lifecycleContext())
	entry.cancel = cancel
	entry.Phase = AgentUpdateUpdating
	entry.IsInstall = false
	entry.ErrorMsg = ""
	entry.Logs = nil
	if plan.DisplayCommand != "" {
		entry.Logs = append(entry.Logs, "$ "+plan.DisplayCommand)
	}
	a.markSettings()
	a.markSidebar()

	agentName := modelLabelFor(prov)
	binPathInit := st.Path
	go func() {
		if strings.TrimSpace(plan.Command) == "" {
			if method == "" {
				method = agent.DetectInstallMethod(binPathInit)
			}
			var err error
			plan, err = agent.ResolveUpdatePlan(agent.Provider(prov), binPathInit, method, u.LookPath)
			if err != nil {
				a.postOnUI(func() {
					cur := a.agentUpdateEntry(prov)
					cur.cancel = nil
					cur.Phase = AgentUpdateError
					cur.ErrorMsg = err.Error()
					cur.PlanError = err.Error()
					a.markSettings()
					a.markSidebar()
				})
				return
			}
			resolvedPlan := plan
			resolvedMethod := method
			a.postOnUI(func() {
				cur := a.agentUpdateEntry(prov)
				cur.UpdatePlan = resolvedPlan
				cur.InstallMethod = resolvedMethod
				cur.PlanError = ""
				if resolvedPlan.DisplayCommand != "" && len(cur.Logs) == 0 {
					cur.Logs = append(cur.Logs, "$ "+resolvedPlan.DisplayCommand)
				}
				a.markSettings()
			})
		}

		batcher := newAgentLogBatcher(a, prov)
		runErr := u.RunUpdate(ctx, plan, batcher.Push)
		batcher.Flush()

		if runErr != nil {
			a.runOnUI(func() {
				cur := a.agentUpdateEntry(prov)
				cur.cancel = nil
				if errors.Is(runErr, context.Canceled) {
					if cur.LatestVersion != "" && agent.IsNewerVersion(cur.CurrentVersion, cur.LatestVersion) {
						cur.Phase = AgentUpdateAvailable
					} else {
						cur.Phase = AgentUpdateIdle
					}
					return
				}
				cur.Phase = AgentUpdateError
				cur.ErrorMsg = runErr.Error()
				a.toast(a.tf("toast.agentUpdateFailed", map[string]any{
					"agent": agentName,
					"err":   runErr.Error(),
				}))
			})
			return
		}

		// Re-detect binary path on live runs (e.g. if a package manager relinked
		// the shim), then probe the newly installed version.
		binPath := st.Path
		var refreshedCLI map[agent.Provider]agent.CLIStatus
		if u.RunUpdateFn == nil {
			agent.HydrateShellPATH()
			refreshedCLI = agent.DetectCLIs()
			if next, ok := refreshedCLI[agent.Provider(prov)]; ok && next.Installed && next.Path != "" {
				binPath = next.Path
			}
		}
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 8*time.Second)
		newVer, _ := u.ProbeInstalledVersion(probeCtx, agent.Provider(prov), binPath)
		probeCancel()

		a.runOnUI(func() {
			if refreshedCLI != nil {
				a.applyCLIStatus(refreshedCLI)
			}
			cur := a.agentUpdateEntry(prov)
			cur.cancel = nil
			if newVer != "" {
				cur.CurrentVersion = newVer
			} else if cur.LatestVersion != "" {
				cur.CurrentVersion = cur.LatestVersion
			}
			cur.ErrorMsg = ""
			cur.Phase = AgentUpdateUpdated
			if a.Win != nil {
				a.refreshModelsAsync(prov, "")
			}
			verLabel := formatAgentVersion(cur.CurrentVersion)
			if verLabel == "" {
				verLabel = formatAgentVersion(cur.LatestVersion)
			}
			a.toast(a.tf("toast.agentUpdated", map[string]any{
				"agent":   agentName,
				"version": verLabel,
			}))
		})
	}()
}

// UpdateAllAgents starts in-place updates for all installed agents that
// currently report an available update.
func (a *App) UpdateAllAgents() {
	for _, prov := range a.availableAgentUpdates() {
		a.UpdateAgent(prov)
	}
}

// CancelAgentUpdate aborts an in-flight update or install command for prov.
func (a *App) CancelAgentUpdate(prov Provider) {
	entry := a.AgentUpdates[prov]
	if entry == nil {
		return
	}
	if entry.cancel != nil {
		entry.cancel()
		entry.cancel = nil
	}
}

// CancelAgentInstall aborts an in-flight installation command for prov.
func (a *App) CancelAgentInstall(prov Provider) {
	a.CancelAgentUpdate(prov)
}

// AgentInstallCommandPreview returns the shell command Cove will run (or
// recommend copying) to install prov locally, cached per (AgentUpdater, CLI
// detection revision) so rendering Agents/Settings does not run LookPath on
// every frame.
func (a *App) AgentInstallCommandPreview(prov Provider) string {
	u := a.agentUpdater()
	if a.installPreviewCache.updater == u && a.installPreviewCache.rev == a.cliStatusRev && a.installPreviewCache.previews != nil {
		if cmd, ok := a.installPreviewCache.previews[prov]; ok {
			return cmd
		}
	} else {
		a.installPreviewCache = agentInstallPreviewCache{
			updater:  u,
			rev:      a.cliStatusRev,
			previews: make(map[Provider]string, len(availableModels)),
		}
	}
	cmd := agent.InstallCommandPreview(agent.Provider(prov), u.LookPath)
	a.installPreviewCache.previews[prov] = cmd
	return cmd
}

// InstallAgent runs the resolved vendor install script or package manager
// command for prov off the UI thread, streaming logs and re-detecting the
// installed binary, version, and auth state on completion.
func (a *App) InstallAgent(prov Provider) {
	if st, ok := a.CLIStatus[agent.Provider(prov)]; ok && st.Installed {
		return
	}
	entry := a.agentUpdateEntry(prov)
	if entry.Phase == AgentUpdateInstalling || entry.Phase == AgentUpdateUpdating {
		return
	}

	u := a.agentUpdater()
	var plan agent.UpdatePlan
	if a.Win == nil {
		var err error
		plan, err = agent.ResolveInstallPlan(agent.Provider(prov), u.LookPath)
		if err != nil {
			entry.Phase = AgentUpdateError
			entry.IsInstall = true
			entry.ErrorMsg = err.Error()
			entry.PlanError = err.Error()
			entry.Logs = nil
			a.markSettings()
			a.markSidebar()
			return
		}
	}

	if entry.cancel != nil {
		entry.cancel()
	}
	ctx, cancel := context.WithCancel(a.lifecycleContext())
	entry.cancel = cancel
	entry.Phase = AgentUpdateInstalling
	entry.IsInstall = true
	entry.ErrorMsg = ""
	entry.PlanError = ""
	entry.Logs = nil
	if plan.DisplayCommand != "" {
		entry.Logs = append(entry.Logs, "$ "+plan.DisplayCommand)
	}
	a.markSettings()
	a.markSidebar()

	agentName := modelLabelFor(prov)
	go func() {
		if strings.TrimSpace(plan.Command) == "" {
			var err error
			plan, err = agent.ResolveInstallPlan(agent.Provider(prov), u.LookPath)
			if err != nil {
				a.postOnUI(func() {
					cur := a.agentUpdateEntry(prov)
					cur.cancel = nil
					cur.Phase = AgentUpdateError
					cur.IsInstall = true
					cur.ErrorMsg = err.Error()
					cur.PlanError = err.Error()
					cur.Logs = nil
					a.markSettings()
					a.markSidebar()
				})
				return
			}
			resolvedPlan := plan
			a.postOnUI(func() {
				cur := a.agentUpdateEntry(prov)
				if resolvedPlan.DisplayCommand != "" && len(cur.Logs) == 0 {
					cur.Logs = append(cur.Logs, "$ "+resolvedPlan.DisplayCommand)
				}
				a.markSettings()
			})
		}

		batcher := newAgentLogBatcher(a, prov)
		runErr := u.RunUpdate(ctx, plan, batcher.Push)
		batcher.Flush()

		if runErr != nil {
			a.runOnUI(func() {
				cur := a.agentUpdateEntry(prov)
				cur.cancel = nil
				if errors.Is(runErr, context.Canceled) {
					cur.Phase = AgentUpdateIdle
					return
				}
				cur.Phase = AgentUpdateError
				cur.ErrorMsg = runErr.Error()
				a.toast(a.tf("toast.agentInstallFailed", map[string]any{
					"agent": agentName,
					"err":   runErr.Error(),
				}))
			})
			return
		}

		// Re-hydrate PATH after install because vendor scripts often create
		// new bin directories (e.g. ~/.local/bin or ~/.opencode/bin) that did
		// not exist when Cove booted.
		var refreshedCLI map[agent.Provider]agent.CLIStatus
		if u.DetectCLIsFn != nil {
			refreshedCLI = u.DetectCLIsFn()
		} else if u.RunUpdateFn == nil {
			agent.HydrateShellPATH()
			refreshedCLI = agent.DetectCLIs()
		}

		next, detected := refreshedCLI[agent.Provider(prov)]
		if !detected || !next.Installed || strings.TrimSpace(next.Path) == "" {
			a.runOnUI(func() {
				if refreshedCLI != nil {
					a.applyCLIStatus(refreshedCLI)
				}
				cur := a.agentUpdateEntry(prov)
				cur.cancel = nil
				cur.Phase = AgentUpdateError
				cur.ErrorMsg = a.tf("settings.agents.installNotDetected", map[string]any{
					"cli": agent.BinaryName(agent.Provider(prov)),
				})
				a.toast(a.tf("toast.agentInstallFailed", map[string]any{
					"agent": agentName,
					"err":   cur.ErrorMsg,
				}))
			})
			return
		}

		binPath := next.Path
		method := agent.DetectInstallMethod(binPath)
		updPlan, _ := agent.ResolveUpdatePlan(agent.Provider(prov), binPath, method, u.LookPath)
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 8*time.Second)
		newVer, _ := u.ProbeInstalledVersion(probeCtx, agent.Provider(prov), binPath)
		probeCancel()

		var authStatus agent.AuthStatus
		var hasAuth bool
		if !next.InWSL() {
			if u.ProbeAuthFn != nil {
				authStatus = u.ProbeAuthFn(agent.Provider(prov))
				hasAuth = true
			} else if u.RunUpdateFn == nil {
				authStatus = agent.ProbeAuthStatus(agent.Provider(prov))
				hasAuth = true
			}
		}

		a.runOnUI(func() {
			if refreshedCLI != nil {
				a.applyCLIStatus(refreshedCLI)
			}
			if hasAuth {
				if a.CLIAuth == nil {
					a.CLIAuth = make(map[agent.Provider]agent.AuthStatus)
				}
				a.CLIAuth[agent.Provider(prov)] = authStatus
			}
			if a.EnabledAgents == nil {
				a.EnabledAgents = make(map[Provider]bool)
			}
			a.EnabledAgents[prov] = true
			a.updateEngineHostSettings(core.HostSettingsUpdate{EnabledAgents: a.enabledAgentIDs()})
			a.offerHistory(prov)
			a.savePreferences()

			cur := a.agentUpdateEntry(prov)
			cur.cancel = nil
			cur.CurrentVersion = newVer
			cur.InstallMethod = method
			if updPlan.Command != "" {
				cur.UpdatePlan = updPlan
				cur.PlanError = ""
			}
			cur.ErrorMsg = ""
			cur.Phase = AgentUpdateInstalled
			if a.Win != nil {
				a.refreshModelsAsync(prov, "")
			}
			verLabel := formatAgentVersion(cur.CurrentVersion)
			if verLabel != "" {
				a.toast(a.tf("toast.agentInstalled", map[string]any{
					"agent":   agentName,
					"version": verLabel,
				}))
			} else {
				a.toast(a.tf("toast.agentInstalledNoVersion", map[string]any{
					"agent": agentName,
				}))
			}
		})
	}()
}

func (a *App) isAnyAgentChecking() bool {
	for _, entry := range a.AgentUpdates {
		if entry != nil && entry.Phase == AgentUpdateChecking {
			return true
		}
	}
	return false
}

func (a *App) availableAgentUpdates() []Provider {
	var out []Provider
	for _, m := range availableModels {
		if a.CLIStatus[agent.Provider(m.Provider)].InWSL() {
			continue
		}
		entry := a.AgentUpdates[m.Provider]
		if entry != nil && entry.Phase == AgentUpdateAvailable {
			if known, installed := a.isCLIInstalled(m.Provider); known && installed {
				out = append(out, m.Provider)
			}
		}
	}
	return out
}

func (a *App) enabledAvailableAgentUpdates() []Provider {
	var out []Provider
	for _, prov := range a.availableAgentUpdates() {
		if a.EnabledAgents[prov] {
			out = append(out, prov)
		}
	}
	return out
}

func (a *App) updatingAgentProviders() []Provider {
	var out []Provider
	for _, m := range availableModels {
		entry := a.AgentUpdates[m.Provider]
		if entry != nil && entry.Phase == AgentUpdateUpdating {
			out = append(out, m.Provider)
		}
	}
	return out
}

func (a *App) installingAgentProviders() []Provider {
	var out []Provider
	for _, m := range availableModels {
		entry := a.AgentUpdates[m.Provider]
		if entry != nil && entry.Phase == AgentUpdateInstalling {
			out = append(out, m.Provider)
		}
	}
	return out
}

func (a *App) shouldShowSidebarAgentUpdatePill() bool {
	if a.shouldShowSidebarUpdatePill() {
		return false
	}
	return len(a.installingAgentProviders()) > 0 || len(a.updatingAgentProviders()) > 0 || len(a.enabledAvailableAgentUpdates()) > 0
}

// renderSidebarAgentUpdatePill draws a quiet clickable pill above the sidebar
// footer when one or more CLI agents are installing, updating, or have updates
// available. Clicking opens Settings -> Agents.
func (a *App) renderSidebarAgentUpdatePill(pal components.Palette) {
	if !a.shouldShowSidebarAgentUpdatePill() {
		return
	}

	installing := a.installingAgentProviders()
	updating := a.updatingAgentProviders()
	avail := a.enabledAvailableAgentUpdates()

	var label string
	isBusy := len(installing) > 0 || len(updating) > 0
	if len(installing) > 0 {
		if len(installing) == 1 {
			label = a.tf("settings.agents.sidebarInstallingOne", map[string]any{"agent": providerShortName(installing[0])})
		} else {
			label = a.tf("settings.agents.sidebarInstallingMany", map[string]any{"count": len(installing)})
		}
	} else if len(updating) > 0 {
		if len(updating) == 1 {
			label = a.tf("settings.agents.sidebarUpdatingOne", map[string]any{"agent": providerShortName(updating[0])})
		} else {
			label = a.tf("settings.agents.sidebarUpdatingMany", map[string]any{"count": len(updating)})
		}
	} else if len(avail) == 1 {
		prov := avail[0]
		ver := ""
		if entry := a.AgentUpdates[prov]; entry != nil {
			ver = formatAgentVersion(entry.LatestVersion)
		}
		label = a.tf("settings.agents.sidebarUpdateOne", map[string]any{
			"agent":   providerShortName(prov),
			"version": ver,
		})
	} else {
		label = a.tf("settings.agents.sidebarUpdateMany", map[string]any{"count": len(avail)})
	}

	ui.Box().Key("sidebar-agent-update-wrap").Style(s.Width(s.Fill), s.Padding(0, 10, 6, 10), s.NoShrink(true)).Children(func() {
		btn := ui.ButtonBase().Key("sidebar-agent-update-pill").
			Label(label).
			Style(
				s.Width(s.Fill),
				s.Padding(7, 10),
				s.Radius(10),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Justify(s.SpaceBetween),
				s.Align(s.Center),
				s.Gap(8),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
				components.PressScale(0.98),
			).
			OnClick(func() {
				a.SettingsSection = settingsSecAgents
				a.OpenSettings()
				a.Sync()
			})
		btn.Children(func() {
			ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				if isBusy {
					ui.Spinner().Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
				} else {
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
				}
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
			ui.Icon(icons.chevronR).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		})
	})
}

func providerShortName(p Provider) string {
	for _, m := range availableModels {
		if m.Provider == p {
			return m.Name
		}
	}
	return fmt.Sprintf("%s", p)
}

func agentUpdateHasLogs(entry *AgentUpdateEntry) bool {
	if entry == nil {
		return false
	}
	return len(entry.Logs) > 0 ||
		(entry.Phase == AgentUpdateError && entry.ErrorMsg != "") ||
		entry.Phase == AgentUpdateUpdating ||
		entry.Phase == AgentUpdateInstalling
}

func agentLogCopyText(entry *AgentUpdateEntry) string {
	if entry == nil {
		return ""
	}
	var parts []string
	if entry.Phase == AgentUpdateError && strings.TrimSpace(entry.ErrorMsg) != "" {
		parts = append(parts, entry.ErrorMsg)
	}
	parts = append(parts, entry.Logs...)
	return strings.Join(parts, "\n")
}

func (a *App) openAgentLogModal(prov Provider) {
	if prov == "" {
		return
	}
	a.AgentLogModalProvider = prov
	a.markOverlays()
}

func (a *App) closeAgentLogModal() {
	if a.AgentLogModalProvider == "" {
		return
	}
	a.AgentLogModalProvider = ""
	a.markOverlays()
}

// renderAgentLogModal draws the standalone modal dialog for viewing live or
// completed CLI agent update/install output without cluttering Settings or the
// Agents profile layout.
func (a *App) renderAgentLogModal(pal components.Palette) {
	c := ui.Current()
	components.Modal(pal, a.sig.agentLogModalOpen, 540, "", func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			a.sig.settingsRev.Get()

			prov := a.AgentLogModalProvider
			if prov == "" {
				return
			}
			entry := a.AgentUpdates[prov]
			name := providerShortName(prov)
			isInstall := entry != nil && (entry.IsInstall || entry.Phase == AgentUpdateInstalling || entry.Phase == AgentUpdateInstalled)
			titleKey := "settings.agents.updateLogsTitle"
			if isInstall {
				titleKey = "settings.agents.installLogsTitle"
			}

			// Header: provider emblem + modal title + live phase metadata + close icon.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
				ui.Row().Style(s.Gap(11), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Box().Style(
						s.Width(32),
						s.Height(32),
						s.Radius(9),
						s.Background(pal.SurfaceMuted),
						s.BorderWidth(1),
						s.BorderColor(pal.BorderSubtle),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.NoShrink(true),
					).Children(func() {
						renderProviderIcon(prov, 17, pal)
					})
					ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Text(a.tf(titleKey, map[string]any{"agent": name})).Style(
							s.FontSize(15),
							s.FontWeight(components.WeightMedium),
							s.LetterSpacing(components.TrackingHeading),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
						if entry != nil {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								if isInstall && (entry.Phase == AgentUpdateInstalling || entry.Phase == AgentUpdateError) {
									a.renderAgentInlineInstallMeta(pal, entry)
								} else {
									a.renderAgentInlineVersionMeta(pal, entry)
								}
							})
						}
					})
				})
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("agent-log-modal-x").OnClick(func() {
					a.closeAgentLogModal()
				})
			})

			// Scrollable monospace output inset.
			components.Inset(pal).Key("agent-log-modal-inset-"+string(prov)).Style(
				s.Width(s.Fill),
				s.Padding(10, 12),
				s.Background(pal.SurfaceMuted),
			).Children(func() {
				ui.ScrollView().Key("agent-log-modal-scroll-"+string(prov)).Style(
					s.Width(s.Fill),
					s.MinHeight(160),
					s.MaxHeight(320),
				).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
						hasContent := false
						if entry != nil && entry.Phase == AgentUpdateError && entry.ErrorMsg != "" {
							hasContent = true
							ui.Text(entry.ErrorMsg).Key("agent-log-modal-err-"+string(prov)).Style(
								s.Font(pal.EffectiveMonoFont()),
								s.FontSize(11.5),
								s.TextColor(pal.Danger),
							).Selectable()
						}
						if entry != nil {
							for i, line := range entry.Logs {
								hasContent = true
								col := pal.TextSecondary
								w := components.WeightRegular
								if i == 0 && strings.HasPrefix(line, "$ ") {
									col = pal.Text
									w = components.WeightMedium
								}
								ui.Text(line).Key(fmt.Sprintf("agent-log-modal-line-%s-%d", prov, i)).Style(
									s.Font(pal.EffectiveMonoFont()),
									s.FontSize(11.5),
									s.FontWeight(w),
									s.TextColor(col),
								).Selectable()
							}
						}
						if !hasContent {
							ui.Text(a.t("settings.agents.logsEmpty")).Style(
								s.Font(pal.EffectiveMonoFont()),
								s.FontSize(11.5),
								s.TextColor(pal.TextMuted),
							)
						}
					})
				})
			})

			// Footer: Copy on left, contextual Cancel/Retry + Close on right.
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8), s.Padding(2, 0, 0, 0)).Children(func() {
				copyText := agentLogCopyText(entry)
				if copyText != "" {
					copyKey := "agent-logs-" + string(prov)
					copied := a.isCopied(copyKey)
					copyLbl := a.t("chat.copyResponse")
					copyIcon := icons.copyIcon
					if copied {
						copyLbl = a.t("common.copied")
						copyIcon = icons.check
					}
					components.SecondaryButton(pal, copyLbl, copyIcon).Key("agent-log-modal-copy").OnClick(func() {
						c.WriteClipboard(copyText)
						a.markCopied(copyKey)
					})
				} else {
					ui.Box()
				}

				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					if entry != nil {
						switch entry.Phase {
						case AgentUpdateUpdating:
							components.SecondaryButton(pal, a.t("rename.cancel"), nil).Key("agent-log-modal-cancel").OnClick(func() {
								a.CancelAgentUpdate(prov)
							})
						case AgentUpdateInstalling:
							components.SecondaryButton(pal, a.t("rename.cancel"), nil).Key("agent-log-modal-cancel").OnClick(func() {
								a.CancelAgentInstall(prov)
							})
						case AgentUpdateError:
							components.SecondaryButton(pal, a.t("update.retry"), icons.refresh).Key("agent-log-modal-retry").OnClick(func() {
								if isInstall {
									a.InstallAgent(prov)
								} else if entry.LatestVersion != "" && agent.IsNewerVersion(entry.CurrentVersion, entry.LatestVersion) {
									a.UpdateAgent(prov)
								} else {
									a.CheckAgentUpdate(prov, true)
								}
							})
						}
					}
					components.PrimaryButton(pal, a.t("common.close"), nil).Key("agent-log-modal-close").OnClick(func() {
						a.closeAgentLogModal()
					})
				})
			})
		})
	})
}
