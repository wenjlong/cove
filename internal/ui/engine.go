package coveui

import (
	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/harness"
	"cove/internal/hostmaint"
)

// ensureEngine lazily constructs the desktop App's canonical *core.Engine,
// sharing the EventBus and wiring desktop-specific capabilities as optional
// ports so internal/core remains free of UI/remote/bots dependencies.
func (a *App) ensureEngine() *core.Engine {
	return a.ensureEngineWithHooks(false)
}

func (a *App) engineSnapshot() *core.Engine {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	eng := a.Engine
	a.engineMu.Unlock()
	return eng
}

func (a *App) ensureEngineWithHooks(enableHookServer bool) *core.Engine {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	if a.Engine != nil {
		eng := a.Engine
		a.engineMu.Unlock()
		if enableHookServer && eng.HookServer() == nil {
			_ = eng.EnsureHookServer(a.HookPort)
		}
		return eng
	}
	initialPrefs := a.engineInitialPrefs()
	a.hydratePrefs = nil
	bus := a.ensureRemoteBus()
	harnesses := a.Harnesses
	hostMaintenance := a.HostMaintenance
	if harnesses == nil {
		registryOpts := agent.RegistryOptions{}
		if runner, ok := a.Runner.(*agent.ExecRunner); ok {
			registryOpts.Runner = runner
		}
		harnesses = agent.NewHarnessRegistry(registryOpts)
		a.Harnesses = harnesses
		if hostMaintenance == nil {
			hostMaintenance = hostmaint.New()
			a.HostMaintenance = hostMaintenance
		}
	}
	var engineRef **core.Engine
	engineRef = &a.Engine
	engineHarnesses := agent.OverlayLegacyRunnerRegistry(harnesses, agent.LegacyOverlayOptions{
		Runner: func() agent.Runner { return a.Runner },
		HookURL: func(threadID string) string {
			if eng := *engineRef; eng != nil {
				if hs := eng.HookServer(); hs != nil {
					return hs.ThreadURL(threadID)
				}
			}
			return a.hookThreadURL(threadID)
		},
		SessionCacheGeneration: func(threadID string) string {
			eng := *engineRef
			if eng == nil {
				return ""
			}
			gen := eng.SessionCacheGeneration()
			if th, err := eng.ThreadByID(threadID); err == nil && th.CacheGeneration != "" {
				gen += th.CacheGeneration
			}
			return gen
		},
		ThreadCommands: func(threadID string) []agent.SlashCommand {
			eng := *engineRef
			if eng == nil {
				return nil
			}
			if th, err := eng.ThreadByID(threadID); err == nil {
				return th.AvailableCommands
			}
			return nil
		},
	})
	if engineHarnesses == nil {
		engineHarnesses = harnesses
	}
	var _ harness.Registry = engineHarnesses
	eng, err := core.NewEngine(core.Options{
		Bus:                    bus,
		PrefsPath:              a.PrefsPath,
		InitialPrefs:           initialPrefs,
		DisableHookServer:      !enableHookServer,
		DisableStartupRefresh:  true,
		Harnesses:              engineHarnesses,
		HostMaintenance:        hostMaintenance,
		Journal:                a.backgroundRunJournalForEngine(),
		AttachmentCacheDir:     a.attachmentDir,
		HookPort:               a.HookPort,
		HostName:               a.WorkspaceName,
		Version:                a.currentAppVersion(),
		Notifier:               desktopNotifier{app: a},
		HostInfoFunc:           a.buildRemoteHostInfo,
		BotApprovalResolver:    a.resolveBotApprovalForRemote,
		AgentUpdateCache:       a.cachedAgentUpdate,
		AgentVersionCache:      a.cachedAgentVersion,
		Localizer:              a.t,
		Observer:               a.onEngineEvent,
		EventObserver:          a.onEngineAgentEvent,
		BeforeTurn:             a.prepareEngineTurn,
		HookFallback:           a.handleEngineHookFallback,
		DiffObserver:           a.onEngineDiffChanges,
		DiffThrottle:           throttleDiffWorkerForEngine,
		DeltaCoalesceWindow:    a.engineDeltaCoalesceWindow,
		SessionCacheGeneration: a.backgroundSessionCacheGeneration(),
		OnTurnStart:            a.onEngineTurnStart,
		OnTurnFinish:           a.onEngineTurnFinish,
		OnPlan:                 a.onEnginePlan,
		OnBackgroundTasks:      a.onEngineBackgroundTasks,
		OnGoal:                 a.onEngineGoal,
		OnToolFinished:         a.onEngineToolFinished,
	})
	if err != nil {
		a.engineMu.Unlock()
		return nil
	}
	a.Engine = eng
	a.engineMu.Unlock()
	a.workspaceAdapter().setEngine(eng)
	a.configureEnginePersistence(eng)
	return eng
}
