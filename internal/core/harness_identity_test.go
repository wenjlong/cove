package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

func testHarnessFake(id, alias string) *harnesstest.Fake {
	fake := harnesstest.NewFake()
	fake.HarnessID = harness.ID(id)
	fake.AliasList = []string{alias}
	fake.DisplayInfo = harness.Display{Name: strings.ToUpper(id[:1]) + id[1:], Label: strings.ToUpper(id[:1]) + id[1:] + " CLI"}
	fake.InstallStatus = harness.Status{Installed: true, Path: "/synthetic/" + id}
	fake.CatalogData = harness.Catalog{
		PermissionModes: []harness.PermissionModeOption{
			{ID: "plan", Label: "Plan", ReadOnly: true},
			{ID: "auto", Label: "Auto", Default: true, AutoApprovesTools: true},
			{ID: "bypass", Label: "Bypass", Danger: true, AutoApprovesTools: true},
		},
		Models: []harness.ModelOption{
			{
				ID:            "alpha-1",
				Label:         "Alpha One",
				DefaultEffort: "high",
				Efforts: []harness.EffortOption{
					{ID: "low", Label: "Low"},
					{ID: "high", Label: "High"},
				},
			},
			{
				ID:            "alpha-2",
				Label:         "Alpha Two",
				DefaultEffort: "low",
				Efforts: []harness.EffortOption{
					{ID: "low", Label: "Low"},
					{ID: "high", Label: "High"},
				},
			},
		},
		ServiceTiers: []harness.ServiceTierOption{
			{ID: "standard", Label: "Standard"},
			{ID: "fast", Label: "Fast"},
		},
		ContextWindows: []harness.ContextWindowOption{
			{ID: "128k", Label: "128K"},
			{ID: "200k", Label: "200K"},
		},
		Goal: harness.GoalSupport{Command: "goal"},
	}
	fake.LegacyPermissionModes = map[string]harness.PermissionModeID{
		"legacy-plan": "plan",
		"plan_only":   "plan",
	}
	fake.LegacyModels = map[string]harness.ModelID{
		"legacy-model": "alpha-1",
	}
	fake.LegacyEfforts = map[string]harness.EffortID{
		"legacy-medium": "high",
	}
	fake.LegacyServiceTiers = map[string]harness.ServiceTierID{
		"legacy-standard": "standard",
	}
	fake.LegacyContextWindows = map[string]harness.ContextWindowID{
		"legacy-128k": "200k",
	}
	return fake
}

func openHarnessTestEngine(t *testing.T, prefs config.Preferences, adapters ...harness.Adapter) (*Engine, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "preferences.json")
	if err := config.Save(path, prefs); err != nil {
		t.Fatalf("save prefs: %v", err)
	}
	eng, err := NewEngine(Options{
		PrefsPath:             path,
		Harnesses:             harnesstest.NewRegistry(adapters...),
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return eng, path
}

func TestNewEngineRequiresHarnessRegistry(t *testing.T) {
	_, err := NewEngine(Options{PrefsPath: filepath.Join(t.TempDir(), "preferences.json")})
	if !errors.Is(err, ErrHarnessRegistryRequired) {
		t.Fatalf("NewEngine without registry error = %v, want ErrHarnessRegistryRequired", err)
	}
}

func TestSnapshotAgentCatalogUsesInjectedHarnessRegistry(t *testing.T) {
	alpha := testHarnessFake("alpha", "alpha-alias")
	beta := testHarnessFake("beta", "beta-alias")
	beta.InstallStatus = harness.Status{}
	prefs := config.DefaultPreferences()
	prefs.Locale = "en"
	prefs.EnabledAgents = []string{"alpha-alias"}
	prefs.DefaultModels = map[string]string{"alpha-alias": "legacy-model"}
	eng, _ := openHarnessTestEngine(t, prefs, alpha, beta)

	snap := eng.Snapshot()
	if len(snap.Agents) != 2 {
		t.Fatalf("agents = %+v, want 2", snap.Agents)
	}
	got := snap.Agents[0]
	if got.ID != "alpha" || got.Name != "Alpha" || got.Label != "Alpha CLI" || !got.Enabled || !got.Installed {
		t.Fatalf("alpha AgentInfo = %+v", got)
	}
	if got.DefaultModel != "alpha-1" {
		t.Fatalf("alpha DefaultModel = %q, want canonical alpha-1", got.DefaultModel)
	}
	if len(got.Models) != 2 || got.Models[0].ID != "alpha-1" || got.Models[0].Label != "Alpha One" ||
		got.Models[0].DefaultEffort != "high" || len(got.Models[0].Efforts) != 2 {
		t.Fatalf("alpha Models = %+v", got.Models)
	}
	if len(got.Permissions) != 3 || got.Permissions[0].ID != "plan" || got.Permissions[0].Label != "Plan" ||
		got.Permissions[1].Label != "Auto" || got.Permissions[2].Label != "Bypass" {
		t.Fatalf("alpha Permissions = %+v", got.Permissions)
	}
	if snap.Agents[1].ID != "beta" || snap.Agents[1].Enabled || snap.Agents[1].Installed {
		t.Fatalf("beta AgentInfo = %+v", snap.Agents[1])
	}
	scopes := alpha.CatalogScopes()
	if len(scopes) == 0 || scopes[len(scopes)-1].WorkspaceDir != "" {
		t.Fatalf("snapshot catalog scopes = %+v, want host scope", scopes)
	}
	settings, err := eng.HostSettings(t.Context())
	if err != nil || len(settings.EnabledAgents) != 1 || settings.EnabledAgents[0] != "alpha" ||
		settings.DefaultModels["alpha"] != "alpha-1" {
		t.Fatalf("hydrated HostSettings = %+v err=%v", settings, err)
	}
}

func TestThreadCreateUpdateNormalizesThroughAdapterCatalogs(t *testing.T) {
	alpha := testHarnessFake("alpha", "alpha-alias")
	beta := testHarnessFake("beta", "beta-alias")
	eng, prefsPath := openHarnessTestEngine(t, config.DefaultPreferences(), alpha, beta)

	modelID := "legacy-model"
	tier := "legacy-standard"
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{
		WorkspaceMode:  "quick",
		Provider:       "alpha-alias",
		ModelID:        &modelID,
		Effort:         "legacy-medium",
		ServiceTier:    &tier,
		PermissionMode: "legacy-plan",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if th.Provider != "alpha" || th.ModelID != "alpha-1" || th.Model != "alpha-1" ||
		th.Effort != "high" || th.ServiceTier != "standard" || th.PermissionMode != "plan" {
		t.Fatalf("canonical thread = %+v", th)
	}
	saved, err := config.Load(prefsPath)
	if err != nil || len(saved.Threads) != 1 {
		t.Fatalf("saved prefs = %+v err=%v", saved, err)
	}
	st := saved.Threads[0]
	if st.Provider != "alpha" || st.ModelID != "alpha-1" || st.Effort != "high" ||
		st.ServiceTier != "standard" || st.ModeKey != "plan" ||
		st.ModelLabel != "alpha-1" {
		t.Fatalf("persisted SavedThread = %+v", st)
	}

	// Unspecified permission uses the catalog default.
	plain, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "alpha"})
	if err != nil {
		t.Fatalf("CreateThread default: %v", err)
	}
	if plain.PermissionMode != "auto" {
		t.Fatalf("default permission = %q, want auto", plain.PermissionMode)
	}

	// Unknown and empty Harness IDs fail explicitly with no Claude fallback.
	for _, provider := range []string{"", "unknown-harness"} {
		_, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: provider})
		if !errors.Is(err, harness.ErrUnknownHarness) {
			t.Fatalf("CreateThread(%q) error = %v, want ErrUnknownHarness", provider, err)
		}
	}

	// Unknown opaque options fail explicitly and do not mutate state.
	for name, input := range map[string]CreateThreadInput{
		"model":        {WorkspaceMode: "quick", Provider: "alpha", ModelID: ptrString("missing-model")},
		"effort":       {WorkspaceMode: "quick", Provider: "alpha", Effort: "missing-effort"},
		"permission":   {WorkspaceMode: "quick", Provider: "alpha", PermissionMode: "missing-mode"},
		"service tier": {WorkspaceMode: "quick", Provider: "alpha", ServiceTier: ptrString("missing-tier")},
	} {
		_, err := eng.CreateThread(t.Context(), input)
		if !errors.Is(err, harness.ErrInvalidOption) {
			t.Fatalf("CreateThread invalid %s error = %v, want ErrInvalidOption", name, err)
		}
	}

	// UpdateThread validates permission/tier/model/effort and preserves metadata.
	updated, err := eng.UpdateThread(t.Context(), th.ID, UpdateThreadInput{PermissionMode: ptrString("plan_only")})
	if err != nil || updated.PermissionMode != "plan" || updated.ModelID != "alpha-1" || updated.Effort != "high" {
		t.Fatalf("UpdateThread permission = %+v err=%v", updated, err)
	}
	fast := "fast"
	if updated, err = eng.UpdateThread(t.Context(), th.ID, UpdateThreadInput{ServiceTier: &fast}); err != nil || updated.ServiceTier != "fast" {
		t.Fatalf("UpdateThread tier = %+v err=%v", updated, err)
	}
	if _, err := eng.UpdateThread(t.Context(), th.ID, UpdateThreadInput{ServiceTier: ptrString("bad-tier")}); !errors.Is(err, harness.ErrInvalidOption) {
		t.Fatalf("UpdateThread bad tier error = %v, want ErrInvalidOption", err)
	}
	if got, _ := eng.ThreadByID(th.ID); got.ServiceTier != "fast" || got.PermissionMode != "plan" {
		t.Fatalf("failed UpdateThread mutated thread: %+v", got)
	}

	// SetThread* metadata paths normalize legacy values and reject unknown ones.
	if got, err := eng.SetThreadPermission(t.Context(), th.ID, "legacy-plan"); err != nil || got.PermissionMode != "plan" {
		t.Fatalf("SetThreadPermission = %+v err=%v", got, err)
	}
	if _, err := eng.SetThreadPermission(t.Context(), th.ID, "bogus"); !errors.Is(err, harness.ErrInvalidOption) {
		t.Fatalf("SetThreadPermission bogus error = %v", err)
	}
	if got, err := eng.SetThreadServiceTier(t.Context(), th.ID, "legacy-standard"); err != nil || got.ServiceTier != "standard" {
		t.Fatalf("SetThreadServiceTier = %+v err=%v", got, err)
	}
	if _, err := eng.SetThreadServiceTier(t.Context(), th.ID, "bogus"); !errors.Is(err, harness.ErrInvalidOption) {
		t.Fatalf("SetThreadServiceTier bogus error = %v", err)
	}
	if got, err := eng.SetThreadContextWindow(t.Context(), th.ID, "legacy-128k"); err != nil || got.ContextWindowID != "200k" {
		t.Fatalf("SetThreadContextWindow = %+v err=%v", got, err)
	}
	if _, err := eng.SetThreadContextWindow(t.Context(), th.ID, "bogus"); !errors.Is(err, harness.ErrInvalidOption) {
		t.Fatalf("SetThreadContextWindow bogus error = %v", err)
	}
	if got, err := eng.SetThreadModel(t.Context(), th.ID, ThreadModelInput{
		Provider: "alpha", ModelID: "legacy-model", ModelLabel: "Alpha", Effort: "legacy-medium", ServiceTier: "fast",
	}); err != nil || got.ModelID != "alpha-1" || got.Effort != "high" || got.ServiceTier != "fast" {
		t.Fatalf("SetThreadModel = %+v err=%v", got, err)
	}

	// Provider switch normalizes the carried permission through the target
	// adapter and resets session-scoped metadata.
	switched, err := eng.SetThreadModel(t.Context(), th.ID, ThreadModelInput{
		Provider: "beta-alias", ModelID: "alpha-1", ModelLabel: "Beta One", Effort: "low",
	})
	if err != nil {
		t.Fatalf("SetThreadModel provider switch: %v", err)
	}
	if switched.Provider != "beta" || switched.PermissionMode != "plan" || switched.ServiceTier != "" {
		t.Fatalf("switched thread = %+v", switched)
	}
}

func TestHydrationNormalizesPersistedThreadValuesThroughAdapter(t *testing.T) {
	alpha := testHarnessFake("alpha", "alpha-alias")
	prefs := config.DefaultPreferences()
	prefs.Threads = []config.SavedThread{
		{
			ID:              "th-legacy-alias",
			Title:           "Alias",
			Workspace:       "quick",
			Provider:        "alpha-alias",
			ModelID:         "legacy-model",
			Effort:          "legacy-medium",
			ServiceTier:     "legacy-standard",
			ContextWindowID: "legacy-128k",
			ModeKey:         "legacy-plan",
		},
		{
			ID:        "th-legacy-int",
			Title:     "Legacy int",
			Workspace: "quick",
			Provider:  "alpha",
			Mode:      2,
		},
		{
			ID:        "th-legacy-zero",
			Title:     "Legacy zero",
			Workspace: "quick",
			Provider:  "alpha",
			Mode:      0,
		},
	}
	eng, _ := openHarnessTestEngine(t, prefs, alpha)

	first, err := eng.ThreadByID("th-legacy-alias")
	if err != nil {
		t.Fatalf("ThreadByID alias: %v", err)
	}
	if first.Provider != "alpha" || first.ModelID != "alpha-1" || first.Effort != "high" ||
		first.ServiceTier != "standard" || first.ContextWindowID != "200k" || first.PermissionMode != "plan" {
		t.Fatalf("normalized hydrated thread = %+v", first)
	}
	second, err := eng.ThreadByID("th-legacy-int")
	if err != nil || second.PermissionMode != "plan" {
		t.Fatalf("legacy int mode = %+v err=%v", second, err)
	}
	third, err := eng.ThreadByID("th-legacy-zero")
	if err != nil || third.PermissionMode != "auto" {
		t.Fatalf("legacy zero mode = %+v err=%v", third, err)
	}

	// Unknown persisted Harness IDs fail explicitly instead of defaulting.
	badPath := filepath.Join(t.TempDir(), "preferences.json")
	badPrefs := config.DefaultPreferences()
	badPrefs.Threads = []config.SavedThread{{ID: "th-bad", Workspace: "quick", Provider: "unknown-harness"}}
	if err := config.Save(badPath, badPrefs); err != nil {
		t.Fatal(err)
	}
	if _, err := NewEngine(Options{
		PrefsPath:             badPath,
		Harnesses:             harnesstest.NewRegistry(alpha),
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	}); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Fatalf("NewEngine unknown persisted provider error = %v, want ErrUnknownHarness", err)
	}
}

func TestHostSettingsResolveHarnessAliasesAndDefaultModels(t *testing.T) {
	alpha := testHarnessFake("alpha", "alpha-alias")
	beta := testHarnessFake("beta", "beta-alias")
	eng, prefsPath := openHarnessTestEngine(t, config.DefaultPreferences(), alpha, beta)

	got, err := eng.UpdateHostSettings(t.Context(), HostSettingsUpdate{
		EnabledAgents: []string{"alpha-alias", "beta-alias"},
		DefaultModels: map[string]string{"alpha-alias": "legacy-model"},
	})
	if err != nil {
		t.Fatalf("UpdateHostSettings: %v", err)
	}
	if len(got.EnabledAgents) != 2 || got.EnabledAgents[0] != "alpha" || got.EnabledAgents[1] != "beta" {
		t.Fatalf("EnabledAgents = %+v", got.EnabledAgents)
	}
	if got.DefaultModels["alpha"] != "alpha-1" {
		t.Fatalf("DefaultModels = %+v, want canonical alpha-1", got.DefaultModels)
	}
	saved, err := config.Load(prefsPath)
	if err != nil || saved.DefaultModels["alpha"] != "alpha-1" {
		t.Fatalf("persisted DefaultModels = %+v err=%v", saved.DefaultModels, err)
	}

	before, _ := eng.HostSettings(t.Context())
	if _, err := eng.UpdateHostSettings(t.Context(), HostSettingsUpdate{EnabledAgents: []string{"missing"}}); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Fatalf("unknown enabled harness error = %v", err)
	}
	if _, err := eng.UpdateHostSettings(t.Context(), HostSettingsUpdate{DefaultModels: map[string]string{"alpha": "missing-model"}}); !errors.Is(err, harness.ErrInvalidOption) {
		t.Fatalf("unknown default model error = %v", err)
	}
	after, _ := eng.HostSettings(t.Context())
	if after.WorktreeRoot != before.WorktreeRoot || after.DefaultModels["alpha"] != "alpha-1" {
		t.Fatalf("failed updates changed host settings: before=%+v after=%+v", before, after)
	}
}

type fakeHostMaintenance struct {
	agents             []HostAgentStatus
	actionLog          string
	actionErr          error
	quota              []HostQuotaEntry
	lastProvider       string
	lastAction         string
	agentsCatalog      []AgentInfo
	quotaCatalog       []AgentInfo
	lastUpdateLatest   string
	lastUpdateAvail    bool
	lastVersion        string
	agentsCalled       bool
	actionCalled       bool
	quotaCalled        bool
	updateCacheCalled  bool
	versionCacheCalled bool
}

func (f *fakeHostMaintenance) HostAgents(_ context.Context, catalog []AgentInfo, updateCache func(string) (string, bool), versionCache func(string) string) ([]HostAgentStatus, error) {
	f.agentsCalled = true
	f.agentsCatalog = append([]AgentInfo(nil), catalog...)
	if updateCache != nil {
		f.lastUpdateLatest, f.lastUpdateAvail = updateCache("alpha")
		f.updateCacheCalled = true
	}
	if versionCache != nil {
		f.lastVersion = versionCache("alpha")
		f.versionCacheCalled = true
	}
	return f.agents, nil
}

func (f *fakeHostMaintenance) HostAgentAction(_ context.Context, providerID, action string) (string, error) {
	f.actionCalled = true
	f.lastProvider = providerID
	f.lastAction = action
	return f.actionLog, f.actionErr
}

func (f *fakeHostMaintenance) HostQuota(_ context.Context, catalog []AgentInfo) ([]HostQuotaEntry, error) {
	f.quotaCalled = true
	f.quotaCatalog = append([]AgentInfo(nil), catalog...)
	return f.quota, nil
}

func TestHostMaintenanceConfiguredAndAbsent(t *testing.T) {
	alpha := testHarnessFake("alpha", "alpha-alias")
	port := &fakeHostMaintenance{
		agents: []HostAgentStatus{{
			ID:              "alpha",
			Name:            "Alpha",
			Label:           "Alpha CLI",
			Enabled:         true,
			Installed:       true,
			Version:         "1.2.3",
			LatestVersion:   "1.3.0",
			UpdateAvailable: true,
			AuthStatus:      "authenticated",
		}},
		actionLog: "updated alpha\n",
		quota: []HostQuotaEntry{{
			Provider:    "alpha",
			Label:       "Alpha CLI",
			Status:      "ok",
			Summary:     "Pro · 42%",
			UsedPercent: 42,
		}},
	}
	path := filepath.Join(t.TempDir(), "preferences.json")
	if err := config.Save(path, config.DefaultPreferences()); err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(Options{
		PrefsPath:             path,
		Harnesses:             harnesstest.NewRegistry(alpha),
		HostMaintenance:       port,
		AgentUpdateCache:      func(provider string) (string, bool) { return "9.9.9", true },
		AgentVersionCache:     func(provider string) string { return "9.9.8" },
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	agents, err := eng.HostAgents(t.Context())
	if err != nil || len(agents) != 1 || agents[0].Version != "1.2.3" || agents[0].AuthStatus != "authenticated" {
		t.Fatalf("HostAgents configured = %+v err=%v", agents, err)
	}
	if !port.agentsCalled || len(port.agentsCatalog) != 1 || port.agentsCatalog[0].ID != "alpha" ||
		!port.updateCacheCalled || port.lastUpdateLatest != "9.9.9" || !port.lastUpdateAvail ||
		!port.versionCacheCalled || port.lastVersion != "9.9.8" {
		t.Fatalf("maintenance port HostAgents call = %+v", port)
	}

	logs, err := eng.HostAgentAction(t.Context(), "alpha-alias", "update")
	if err != nil || logs != "updated alpha\n" {
		t.Fatalf("HostAgentAction configured = %q err=%v", logs, err)
	}
	if !port.actionCalled || port.lastProvider != "alpha" || port.lastAction != "update" {
		t.Fatalf("maintenance action call = %+v", port)
	}
	if _, err := eng.HostAgentAction(t.Context(), "unknown", "update"); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Fatalf("HostAgentAction unknown error = %v", err)
	}

	quota, err := eng.HostQuota(t.Context())
	if err != nil || len(quota) != 1 || quota[0].Summary != "Pro · 42%" || !port.quotaCalled || len(port.quotaCatalog) != 1 {
		t.Fatalf("HostQuota configured = %+v err=%v port=%+v", quota, err, port)
	}

	// Absent maintenance port degrades cleanly while merging cached hints.
	prefs := config.DefaultPreferences()
	prefs.EnabledAgents = []string{"alpha"}
	prefs.DefaultModels = map[string]string{"alpha": "alpha-1"}
	path2 := filepath.Join(t.TempDir(), "preferences.json")
	if err := config.Save(path2, prefs); err != nil {
		t.Fatal(err)
	}
	plain, err := NewEngine(Options{
		PrefsPath:             path2,
		Harnesses:             harnesstest.NewRegistry(alpha),
		AgentUpdateCache:      func(provider string) (string, bool) { return "9.9.9", true },
		AgentVersionCache:     func(provider string) string { return "9.9.8" },
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatalf("NewEngine absent maintenance: %v", err)
	}
	defer plain.Close()

	agents, err = plain.HostAgents(t.Context())
	if err != nil || len(agents) != 1 {
		t.Fatalf("HostAgents absent = %+v err=%v", agents, err)
	}
	if agents[0].ID != "alpha" || agents[0].Label != "Alpha CLI" || !agents[0].Installed ||
		agents[0].DefaultModel != "alpha-1" || agents[0].Version != "9.9.8" ||
		agents[0].LatestVersion != "9.9.9" || !agents[0].UpdateAvailable {
		t.Fatalf("HostAgents absent status = %+v", agents[0])
	}
	quota, err = plain.HostQuota(t.Context())
	if err != nil || quota == nil || len(quota) != 0 {
		t.Fatalf("HostQuota absent = %+v err=%v", quota, err)
	}
	if _, err := plain.HostAgentAction(t.Context(), "alpha", "install"); !errors.Is(err, ErrHostMaintenanceUnavailable) {
		t.Fatalf("HostAgentAction absent error = %v, want ErrHostMaintenanceUnavailable", err)
	}
	if _, err := plain.HostAgentAction(t.Context(), "unknown", "install"); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Fatalf("HostAgentAction absent unknown error = %v", err)
	}
}

func ptrString(v string) *string { return &v }
