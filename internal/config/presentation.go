package config

import "maps"

// Presentation holds the desktop-owned preference fields persisted by the
// Workspace Engine. Repositories and thread metadata/messages are owned by the
// Engine itself; UI hosts update these presentation fields through the Engine's
// mutation path so every save is serialized by the single writer.
type Presentation struct {
	Onboarded                   bool
	Locale                      string
	HistoryChecked              map[string]bool
	EnabledAgents               []string
	QuotaAgents                 []string
	LastProvider                string
	DefaultModels               map[string]string
	DefaultEfforts              map[string]string
	DefaultModes                map[string]string
	LastBaseBranches            map[string]string
	ChatLayout                  *SavedPane
	Sidebar                     SavedSidebar
	WorkspaceName               string
	ExternalEditor              int
	ThemeMode                   int
	CompactDensity              bool
	DiffLayout                  int
	FontSize                    int
	UIFont                      string
	MonoFont                    string
	WorktreeRoot                string
	BaseBranch                  string
	RunSetupScript              bool
	TmuxPersist                 bool
	NotifyApproval              bool
	NotifyComplete              bool
	HookPort                    string
	HideHookOutput              bool
	DisableAutoUpdate           bool
	SkippedVersion              string
	BackgroundRuns              *bool
	PreventSleep                bool
	MobileSyncEnabled           *bool
	MobileSyncNetwork           string
	CustomSyncURL               string
	RelayEnabled                bool
	RelayURL                    string
	RelayHostID                 string
	ExternalSyncOnStartup       bool
	ExternalSyncSkipOrcaFolders bool
	ExternalSyncIncludeArchived bool
	ExternalSyncOrcaPath        string
	ExternalSyncT3CodePath      string
	BotsResidentEnabled         *bool
	BotsMobilePushNeedsYou      *bool
	BotsDefaultPermission       string
	BotsAutoScanOrca            bool
}

// PresentationFromPreferences captures every non-repo/thread field from p.
func PresentationFromPreferences(p Preferences) Presentation {
	return Presentation{
		Onboarded:                   p.Onboarded,
		Locale:                      p.Locale,
		HistoryChecked:              maps.Clone(p.HistoryChecked),
		EnabledAgents:               append([]string(nil), p.EnabledAgents...),
		QuotaAgents:                 append([]string(nil), p.QuotaAgents...),
		LastProvider:                p.LastProvider,
		DefaultModels:               maps.Clone(p.DefaultModels),
		DefaultEfforts:              maps.Clone(p.DefaultEfforts),
		DefaultModes:                maps.Clone(p.DefaultModes),
		LastBaseBranches:            maps.Clone(p.LastBaseBranches),
		ChatLayout:                  cloneSavedPane(p.ChatLayout),
		Sidebar:                     cloneSavedSidebar(p.Sidebar),
		WorkspaceName:               p.WorkspaceName,
		ExternalEditor:              p.ExternalEditor,
		ThemeMode:                   p.ThemeMode,
		CompactDensity:              p.CompactDensity,
		DiffLayout:                  p.DiffLayout,
		FontSize:                    p.FontSize,
		UIFont:                      p.UIFont,
		MonoFont:                    p.MonoFont,
		WorktreeRoot:                p.WorktreeRoot,
		BaseBranch:                  p.BaseBranch,
		RunSetupScript:              p.RunSetupScript,
		TmuxPersist:                 p.TmuxPersist,
		NotifyApproval:              p.NotifyApproval,
		NotifyComplete:              p.NotifyComplete,
		HookPort:                    p.HookPort,
		HideHookOutput:              p.HideHookOutput,
		DisableAutoUpdate:           p.DisableAutoUpdate,
		SkippedVersion:              p.SkippedVersion,
		BackgroundRuns:              cloneBoolPtr(p.BackgroundRuns),
		PreventSleep:                p.PreventSleep,
		MobileSyncEnabled:           cloneBoolPtr(p.MobileSyncEnabled),
		MobileSyncNetwork:           p.MobileSyncNetwork,
		CustomSyncURL:               p.CustomSyncURL,
		RelayEnabled:                p.RelayEnabled,
		RelayURL:                    p.RelayURL,
		RelayHostID:                 p.RelayHostID,
		ExternalSyncOnStartup:       p.ExternalSyncOnStartup,
		ExternalSyncSkipOrcaFolders: p.ExternalSyncSkipOrcaFolders,
		ExternalSyncIncludeArchived: p.ExternalSyncIncludeArchived,
		ExternalSyncOrcaPath:        p.ExternalSyncOrcaPath,
		ExternalSyncT3CodePath:      p.ExternalSyncT3CodePath,
		BotsResidentEnabled:         cloneBoolPtr(p.BotsResidentEnabled),
		BotsMobilePushNeedsYou:      cloneBoolPtr(p.BotsMobilePushNeedsYou),
		BotsDefaultPermission:       p.BotsDefaultPermission,
		BotsAutoScanOrca:            p.BotsAutoScanOrca,
	}
}

// ApplyTo copies the presentation fields onto dst without touching Repos/Threads.
// Maps, slices, pointers, and layout trees are cloned so the Engine never shares
// mutable UI state.
func (p Presentation) ApplyTo(dst *Preferences) {
	if dst == nil {
		return
	}
	dst.Onboarded = p.Onboarded
	dst.Locale = p.Locale
	dst.HistoryChecked = maps.Clone(p.HistoryChecked)
	dst.EnabledAgents = append([]string(nil), p.EnabledAgents...)
	dst.QuotaAgents = append([]string(nil), p.QuotaAgents...)
	dst.LastProvider = p.LastProvider
	dst.DefaultModels = maps.Clone(p.DefaultModels)
	dst.DefaultEfforts = maps.Clone(p.DefaultEfforts)
	dst.DefaultModes = maps.Clone(p.DefaultModes)
	dst.LastBaseBranches = maps.Clone(p.LastBaseBranches)
	dst.ChatLayout = cloneSavedPane(p.ChatLayout)
	dst.Sidebar = cloneSavedSidebar(p.Sidebar)
	dst.WorkspaceName = p.WorkspaceName
	dst.ExternalEditor = p.ExternalEditor
	dst.ThemeMode = p.ThemeMode
	dst.CompactDensity = p.CompactDensity
	dst.DiffLayout = p.DiffLayout
	dst.FontSize = p.FontSize
	dst.UIFont = p.UIFont
	dst.MonoFont = p.MonoFont
	dst.WorktreeRoot = p.WorktreeRoot
	dst.BaseBranch = p.BaseBranch
	dst.RunSetupScript = p.RunSetupScript
	dst.TmuxPersist = p.TmuxPersist
	dst.NotifyApproval = p.NotifyApproval
	dst.NotifyComplete = p.NotifyComplete
	dst.HookPort = p.HookPort
	dst.HideHookOutput = p.HideHookOutput
	dst.DisableAutoUpdate = p.DisableAutoUpdate
	dst.SkippedVersion = p.SkippedVersion
	dst.BackgroundRuns = cloneBoolPtr(p.BackgroundRuns)
	dst.PreventSleep = p.PreventSleep
	dst.MobileSyncEnabled = cloneBoolPtr(p.MobileSyncEnabled)
	dst.MobileSyncNetwork = p.MobileSyncNetwork
	dst.CustomSyncURL = p.CustomSyncURL
	dst.RelayEnabled = p.RelayEnabled
	dst.RelayURL = p.RelayURL
	dst.RelayHostID = p.RelayHostID
	dst.ExternalSyncOnStartup = p.ExternalSyncOnStartup
	dst.ExternalSyncSkipOrcaFolders = p.ExternalSyncSkipOrcaFolders
	dst.ExternalSyncIncludeArchived = p.ExternalSyncIncludeArchived
	dst.ExternalSyncOrcaPath = p.ExternalSyncOrcaPath
	dst.ExternalSyncT3CodePath = p.ExternalSyncT3CodePath
	dst.BotsResidentEnabled = cloneBoolPtr(p.BotsResidentEnabled)
	dst.BotsMobilePushNeedsYou = cloneBoolPtr(p.BotsMobilePushNeedsYou)
	dst.BotsDefaultPermission = p.BotsDefaultPermission
	dst.BotsAutoScanOrca = p.BotsAutoScanOrca
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func cloneSavedPane(p *SavedPane) *SavedPane {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Tabs = append([]SavedTab(nil), p.Tabs...)
	cp.First = cloneSavedPane(p.First)
	cp.Second = cloneSavedPane(p.Second)
	return &cp
}

func cloneSavedSidebar(s SavedSidebar) SavedSidebar {
	cp := s
	cp.CollapsedRepos = maps.Clone(s.CollapsedRepos)
	cp.WorktreeNames = maps.Clone(s.WorktreeNames)
	cp.CollapsedWorktrees = maps.Clone(s.CollapsedWorktrees)
	return cp
}
