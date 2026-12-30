package coveui

import (
	"context"
	"strings"

	"cove/internal/bots"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harness"
	"cove/internal/remote"
)

func (a *App) applyHostSettingsFromEngine(hs core.HostSettings) {
	a.WorktreeRoot = hs.WorktreeRoot
	a.RunSetupScript = hs.RunSetupScript
	if hs.EnabledAgents != nil {
		next := make(map[Provider]bool, len(hs.EnabledAgents))
		for _, id := range hs.EnabledAgents {
			next[Provider(id)] = true
		}
		a.EnabledAgents = next
	}
	if hs.DefaultModels != nil {
		next := make(map[Provider]string, len(hs.DefaultModels))
		for id, m := range hs.DefaultModels {
			next[Provider(id)] = m
		}
		a.DefaultModels = next
	}
}

func (a *App) enabledAgentIDs() []string {
	if a == nil {
		return nil
	}
	var enabled []string
	for _, m := range availableModels {
		if a.EnabledAgents[m.Provider] {
			enabled = append(enabled, string(m.Provider))
		}
	}
	return enabled
}

func (a *App) defaultModelMap() map[string]string {
	if a == nil {
		return nil
	}
	var models map[string]string
	for k, v := range a.DefaultModels {
		if strings.TrimSpace(v) == "" {
			continue
		}
		if models == nil {
			models = make(map[string]string, len(a.DefaultModels))
		}
		models[string(k)] = strings.TrimSpace(v)
	}
	return models
}

// engineInitialPrefs supplies the pre-hydration preference record used to
// construct a fresh Engine. Persisted preferences hydrate through the Engine's
// canonical load path; first-launch defaults start from the shared defaults
// plus the App's current host settings.
func (a *App) engineInitialPrefs() *config.Preferences {
	if a == nil {
		return nil
	}
	if a.hydratePrefs != nil {
		p := *a.hydratePrefs
		return &p
	}
	prefs := config.DefaultPreferences()
	if strings.TrimSpace(a.WorktreeRoot) != "" {
		prefs.WorktreeRoot = a.WorktreeRoot
	}
	prefs.RunSetupScript = a.RunSetupScript
	if a.EnabledAgents != nil {
		prefs.EnabledAgents = a.enabledAgentIDs()
	}
	if len(a.DefaultModels) > 0 {
		prefs.DefaultModels = a.defaultModelMap()
	}
	return &prefs
}

// updateEngineHostSettings routes desktop host-setting edits through the
// Engine so they persist atomically alongside Engine state.
func (a *App) updateEngineHostSettings(in core.HostSettingsUpdate) bool {
	if a == nil {
		return false
	}
	eng := a.ensureEngine()
	if eng == nil {
		return false
	}
	a.configureEnginePersistence(eng)
	_, err := eng.UpdateHostSettings(context.Background(), in)
	return err == nil
}

// ensureHostHookTransport starts the registry-owned hook transport when the
// injected registry implements the documented harness.HookTransport capability.
// Production `agent.HarnessRegistry` owns the loopback server; deterministic
// test registries supply a synthetic transport without opening sockets.
func (a *App) ensureHostHookTransport(registry harness.Registry) {
	if a == nil {
		return
	}
	if transport, ok := registry.(harness.HookTransport); ok {
		_ = transport.EnsureHookTransport(a.HookPort, a.handleHostHookEvent)
	}
}

func (a *App) hookTransport() harness.HookTransport {
	if a == nil {
		return nil
	}
	if transport, ok := a.Harnesses.(harness.HookTransport); ok {
		return transport
	}
	return nil
}

// hookTransportURL returns the registry-owned loopback hook base URL, if any.
func (a *App) hookTransportURL() string {
	if transport := a.hookTransport(); transport != nil {
		return transport.HookTransportURL()
	}
	return ""
}

// resolveHostHookApproval resolves a blocking host-owned hook approval.
func (a *App) resolveHostHookApproval(approvalID string, approved bool) bool {
	if transport := a.hookTransport(); transport != nil {
		return transport.ResolveHookApproval(approvalID, approved)
	}
	return false
}

// hookThreadURL resolves the shared per-thread hook URL used by TUI sessions,
// Bot Turns, desktop approvals/questions, and remote views.
func (a *App) hookThreadURL(threadID string) string {
	return a.hookThreadURLFor("", threadID)
}

func (a *App) hookThreadURLFor(provider, threadID string) string {
	if a == nil {
		return ""
	}
	if transport := a.hookTransport(); transport != nil {
		return transport.HookURLFor(provider, threadID)
	}
	return ""
}

func (a *App) handleHostHookEvent(ev harness.HookEvent) {
	if a == nil {
		return
	}
	a.handleHookEvent(ev)
}

func appendHookQuery(rawURL, key, value string) string {
	if rawURL == "" {
		return ""
	}
	sep := "?"
	if strings.Contains(rawURL, "?") {
		sep = "&"
	}
	return rawURL + sep + key + "=" + value
}

func (a *App) buildRemoteHostInfo() core.HostInfo {
	hostName := strings.TrimSpace(a.WorkspaceName)
	if hostName == "" || hostName == "Cove Workspace" {
		hostName = remote.DefaultHostname()
	}
	advertised := a.RemoteTailscaleURL()
	if advertised == "" {
		advertised = a.RemoteLANURL()
	}
	return core.HostInfo{
		ID:            "host-" + strings.ToLower(strings.ReplaceAll(hostName, " ", "-")),
		Name:          hostName,
		TailscaleHost: strings.TrimPrefix(strings.TrimPrefix(advertised, "http://"), "https://"),
		Version:       a.currentAppVersion(),
		Online:        true,
	}
}

func (a *App) cachedAgentUpdate(provider string) (string, bool) {
	if a == nil {
		return "", false
	}
	var latest string
	var avail bool
	_ = a.runOnUISync(context.Background(), false, func() {
		if up := a.AgentUpdates[Provider(provider)]; up != nil {
			latest = up.LatestVersion
			avail = up.Phase == AgentUpdateAvailable
		}
	})
	return latest, avail
}

func (a *App) cachedAgentVersion(provider string) string {
	if a == nil {
		return ""
	}
	var cur string
	_ = a.runOnUISync(context.Background(), false, func() {
		if up := a.AgentUpdates[Provider(provider)]; up != nil {
			cur = up.CurrentVersion
		}
	})
	return cur
}

func (a *App) resolveBotApprovalForRemote(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool {
	if a == nil {
		return false
	}
	var resolved bool
	var mgr *bots.Manager
	_ = a.runOnUISync(ctx, true, func() {
		resolved = a.resolveLocalBotApproval(hookApprovalID, allow)
		if a.bots != nil {
			mgr = a.bots.mgr
		}
		a.markSidebar()
		a.markBots()
	})
	// Sync outside the UI frame so disk I/O never stalls rendering.
	if mgr != nil {
		mgr.SyncWorkspace()
		a.postOnUI(func() {
			a.markSidebar()
			a.markBots()
		})
	}
	return resolved
}
