package coveui

import (
	"context"
	"strings"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/config"
	"cove/internal/core"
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

// hookServer returns the single Engine-owned loopback hook server, if running.
func (a *App) hookServer() *agent.HookServer {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	eng := a.Engine
	a.engineMu.Unlock()
	if eng == nil {
		return nil
	}
	return eng.HookServer()
}

// hookThreadURL resolves the shared per-thread hook URL used by TUI sessions,
// Bot Turns, desktop approvals/questions, and remote views.
func (a *App) hookThreadURL(threadID string) string {
	if hs := a.hookServer(); hs != nil {
		return hs.ThreadURL(threadID)
	}
	return ""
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
