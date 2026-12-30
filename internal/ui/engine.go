package coveui

import (
	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/hostmaint"
)

// ensureEngine lazily constructs the desktop App's canonical *core.Engine and
// wires desktop-specific capabilities as optional ports so internal/core
// remains free of UI/remote/bots dependencies.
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
	harnesses := a.Harnesses
	hostMaintenance := a.HostMaintenance
	if harnesses == nil {
		registryOpts := agent.RegistryOptions{HookHandler: a.handleHostHookEvent}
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
	if enableHookServer {
		a.ensureHostHookTransport(harnesses)
	}
	if a.Engine != nil {
		eng := a.Engine
		a.engineMu.Unlock()
		return eng
	}
	initialPrefs := a.engineInitialPrefs()
	a.hydratePrefs = nil
	bus := a.ensureRemoteBus()
	eng, err := core.NewEngine(core.Options{
		Bus:                    bus,
		PrefsPath:              a.PrefsPath,
		InitialPrefs:           initialPrefs,
		DisableStartupRefresh:  true,
		Harnesses:              harnesses,
		HostMaintenance:        hostMaintenance,
		Journal:                a.backgroundRunJournalForEngine(),
		AttachmentCacheDir:     a.attachmentDir,
		HostName:               a.WorkspaceName,
		Version:                a.currentAppVersion(),
		Notifier:               desktopNotifier{app: a},
		HostInfoFunc:           a.buildRemoteHostInfo,
		BotApprovalResolver:    a.resolveBotApprovalForRemote,
		OutOfBandInteractions:  a.handleOutOfBandInteraction,
		AgentUpdateCache:       a.cachedAgentUpdate,
		AgentVersionCache:      a.cachedAgentVersion,
		Localizer:              a.t,
		Observer:               a.onEngineEvent,
		EventObserver:          a.onEngineAgentEvent,
		BeforeTurn:             a.prepareEngineTurn,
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
