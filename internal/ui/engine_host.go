package coveui

import (
	"context"
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/bots"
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

func (a *App) desktopHostSettingsUpdate() core.HostSettingsUpdate {
	root := a.WorktreeRoot
	setup := a.RunSetupScript
	return core.HostSettingsUpdate{
		WorktreeRoot:   &root,
		RunSetupScript: &setup,
		EnabledAgents:  a.enabledAgentIDs(),
		DefaultModels:  a.defaultModelMap(),
	}
}

// seedEngineHostSettings carries desktop-edited host settings into a newly
// created Engine once. Later saves update them through UpdateHostSettings.
func (a *App) seedEngineHostSettings(eng *core.Engine) {
	if a == nil || eng == nil {
		return
	}
	update := a.desktopHostSettingsUpdate()
	cur, err := eng.HostSettings(context.Background())
	if err == nil {
		if cur.WorktreeRoot == a.WorktreeRoot {
			update.WorktreeRoot = nil
		}
		if cur.RunSetupScript == a.RunSetupScript {
			update.RunSetupScript = nil
		}
		if slices.Equal(cur.EnabledAgents, update.EnabledAgents) {
			update.EnabledAgents = nil
		}
		if len(cur.DefaultModels) == len(update.DefaultModels) {
			equal := true
			for k, v := range update.DefaultModels {
				if cur.DefaultModels[k] != v {
					equal = false
					break
				}
			}
			if equal {
				update.DefaultModels = nil
			}
		}
		if update.WorktreeRoot == nil && update.RunSetupScript == nil && update.EnabledAgents == nil && update.DefaultModels == nil {
			return
		}
	}
	_, _ = eng.UpdateHostSettings(context.Background(), update)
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
