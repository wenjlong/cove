package coveui

import (
	"context"
	"errors"
	"log"
	"maps"
	"strings"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"
)

type persistJob struct {
	fn func()
}

func (a *App) lifecycleContext() context.Context {
	a.closeMu.Lock()
	defer a.closeMu.Unlock()
	if a.closeCtx == nil {
		a.closeCtx, a.closeCancel = context.WithCancel(context.Background())
	}
	return a.closeCtx
}

func (a *App) cancelLifecycle() {
	a.closeMu.Lock()
	cancel := a.closeCancel
	if a.closeCtx == nil {
		a.closeCtx, a.closeCancel = context.WithCancel(context.Background())
		cancel = a.closeCancel
	}
	a.closeMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) enqueuePersist(fn func()) {
	a.enqueuePersistJob(persistJob{fn: fn})
}

func (a *App) enqueuePersistJob(job persistJob) {
	if a.Win == nil {
		job.fn()
		return
	}
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	a.persistWG.Add(1)
	a.persistJobs = append(a.persistJobs, job)
	if len(a.persistJobs) == 1 {
		go a.drainPersistence()
	}
}

func (a *App) drainPersistence() {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	for len(a.persistJobs) > 0 {
		job := a.persistJobs[0]
		a.persistMu.Unlock()
		job.fn()
		a.persistMu.Lock()
		a.persistJobs[0] = persistJob{}
		a.persistJobs = a.persistJobs[1:]
		a.persistWG.Done()
	}
}

func (a *App) savePreferences() {
	a.savePreferencesAfter(nil)
}

// savePreferencesAfter snapshots UI presentation state and the current UI
// projection, mirrors them into the Workspace Engine, and lets the Engine write
// the complete workspace as the single writer.
func (a *App) savePreferencesAfter(onSaved func(error)) {
	if a.PrefsPath == "" {
		if onSaved != nil {
			onSaved(errors.New(i18n.T(a.currentLocaleTag(), "error.preferencesPathUnavailable")))
		}
		return
	}
	eng := a.ensureEngine()
	if eng == nil {
		if onSaved != nil {
			onSaved(errors.New(i18n.T(a.currentLocaleTag(), "error.engineUnavailable")))
		}
		return
	}
	a.configureEnginePersistence(eng)
	presentation := a.workspacePresentation()
	a.enqueuePersistJob(persistJob{
		fn: func() {
			err := eng.UpdatePresentation(presentation)
			if err != nil {
				log.Printf("save workspace: %v", err)
			}
			if onSaved != nil {
				onSaved(err)
			}
		},
	})
}

func (a *App) configureEnginePersistence(eng *core.Engine) {
	if a == nil || eng == nil {
		return
	}
	eng.SetJournal(a.backgroundRunJournalForEngine())
	eng.SetAttachmentCacheDir(a.attachmentDir)
	eng.SetPrefsPath(a.PrefsPath)
	var delegate func(config.WorkspaceUpdate) error
	if a.resident != nil {
		delegate = a.resident.save
	}
	eng.SetSaveDelegate(delegate)
}

func (a *App) workspacePresentation() config.Presentation {
	var quotaAgents []string
	for _, m := range availableModels {
		if a.quota.tracked[m.Provider] {
			quotaAgents = append(quotaAgents, string(m.Provider))
		}
	}
	sidebar := config.SavedSidebar{
		Hidden:            a.SidebarHidden,
		PinnedCollapsed:   a.PinnedSectionCollapsed,
		ProjectsCollapsed: a.ProjectsSectionCollapsed,
		ChatsCollapsed:    a.ChatsSectionCollapsed,
	}
	activeIDs := make(map[string]bool, len(a.threads()))
	for _, th := range a.threads() {
		if th == nil || !a.engineBackedThread(th) {
			continue
		}
		activeIDs[th.ID] = true
	}
	var defaultEfforts map[string]string
	for k, v := range a.DefaultEfforts {
		if v != "" {
			if defaultEfforts == nil {
				defaultEfforts = make(map[string]string, len(a.DefaultEfforts))
			}
			defaultEfforts[string(k)] = v
		}
	}
	var defaultModes map[string]string
	for k, v := range a.DefaultModes {
		if k != "" && v != "" {
			if defaultModes == nil {
				defaultModes = make(map[string]string, len(a.DefaultModes))
			}
			defaultModes[string(k)] = string(agent.NormalizePermissionMode(agent.Provider(k), v))
		}
	}
	var lastBaseBranches map[string]string
	if len(a.LastBaseBranches) > 0 {
		lastBaseBranches = make(map[string]string, len(a.LastBaseBranches))
		for k, v := range a.LastBaseBranches {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				lastBaseBranches[k] = strings.TrimSpace(v)
			}
		}
	}
	backgroundRuns := a.BackgroundRuns
	mobileSyncOn := a.MobileSyncEnabled
	layout := a.savePaneLayout(a.chatLayout, activeIDs)
	return config.Presentation{
		Onboarded:                   !a.ShowOnboarding,
		Locale:                      a.LocaleOverride,
		HistoryChecked:              maps.Clone(a.historyChecked),
		QuotaAgents:                 quotaAgents,
		LastProvider:                string(a.LastProvider),
		DefaultEfforts:              defaultEfforts,
		DefaultModes:                defaultModes,
		LastBaseBranches:            lastBaseBranches,
		ChatLayout:                  layout,
		Sidebar:                     sidebar,
		WorkspaceName:               a.WorkspaceName,
		ExternalEditor:              a.ExternalEditor,
		ThemeMode:                   a.ThemeMode,
		CompactDensity:              a.CompactDensity,
		DiffLayout:                  a.DiffLayout,
		FontSize:                    a.EffectiveFontSize(),
		UIFont:                      strings.TrimSpace(a.UIFont),
		MonoFont:                    strings.TrimSpace(a.MonoFont),
		BaseBranch:                  a.DefaultBaseBranch,
		TmuxPersist:                 a.TmuxPersist,
		NotifyApproval:              a.NotifyApproval,
		NotifyComplete:              a.NotifyComplete,
		HookPort:                    a.HookPort,
		HideHookOutput:              a.HideHookOutput,
		DisableAutoUpdate:           a.DisableAutoUpdate,
		SkippedVersion:              a.SkippedVersion,
		BackgroundRuns:              &backgroundRuns,
		PreventSleep:                a.PreventSleep,
		MobileSyncEnabled:           &mobileSyncOn,
		MobileSyncNetwork:           a.MobileSyncNetwork,
		CustomSyncURL:               strings.TrimSpace(a.CustomSyncURL),
		RelayEnabled:                a.RelayEnabled,
		RelayURL:                    strings.TrimSpace(a.RelayURL),
		RelayHostID:                 strings.TrimSpace(a.RelayHostID),
		ExternalSyncOnStartup:       a.ExternalSyncOnStartup,
		ExternalSyncSkipOrcaFolders: a.ExternalSyncSkipOrcaFolders,
		ExternalSyncIncludeArchived: a.ExternalSyncIncludeArchived,
		ExternalSyncOrcaPath:        strings.TrimSpace(a.ExternalSyncOrcaPath),
		ExternalSyncT3CodePath:      strings.TrimSpace(a.ExternalSyncT3CodePath),
		BotsResidentEnabled:         boolPtr(a.BotsResidentEnabled),
		BotsMobilePushNeedsYou:      boolPtr(a.BotsMobilePushNeedsYou),
		BotsDefaultPermission:       a.BotsDefaultPermission,
		BotsAutoScanOrca:            a.BotsAutoScanOrca,
	}
}

// SavePreferences persists the current user preferences to disk when configured.
func (a *App) SavePreferences() {
	a.savePreferences()
}
