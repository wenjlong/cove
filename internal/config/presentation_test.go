package config

import "testing"

func TestPresentationApplyToSkipsHostSettingsAndClones(t *testing.T) {
	dst := DefaultPreferences()
	dst.WorktreeRoot = "/host/root"
	dst.RunSetupScript = true
	dst.EnabledAgents = []string{"claude"}
	dst.DefaultModels = map[string]string{"claude": "host-model"}

	pres := Presentation{
		Onboarded:      true,
		Locale:         "fr",
		ThemeMode:      2,
		HistoryChecked: map[string]bool{"claude": true},
		ChatLayout:     &SavedPane{Tabs: []SavedTab{{ThreadID: "th-1"}}, Focused: true},
		Sidebar:        SavedSidebar{Hidden: true, CollapsedRepos: map[string]bool{"repo-1": true}},
		WorktreeRoot:   "/stale/root",
		RunSetupScript: false,
		EnabledAgents:  []string{"stale-agent"},
		DefaultModels:  map[string]string{"stale-agent": "stale-model"},
	}
	pres.ApplyTo(&dst)

	if !dst.Onboarded || dst.Locale != "fr" || dst.ThemeMode != 2 || !dst.HistoryChecked["claude"] ||
		dst.ChatLayout == nil || len(dst.ChatLayout.Tabs) != 1 || dst.ChatLayout.Tabs[0].ThreadID != "th-1" ||
		!dst.Sidebar.Hidden || !dst.Sidebar.CollapsedRepos["repo-1"] {
		t.Fatalf("presentation fields not applied: %+v", dst)
	}
	if dst.WorktreeRoot != "/host/root" || !dst.RunSetupScript ||
		len(dst.EnabledAgents) != 1 || dst.EnabledAgents[0] != "claude" ||
		dst.DefaultModels["claude"] != "host-model" {
		t.Fatalf("ApplyTo clobbered host settings: root=%q setup=%v agents=%v models=%v",
			dst.WorktreeRoot, dst.RunSetupScript, dst.EnabledAgents, dst.DefaultModels)
	}

	pres.HistoryChecked["claude"] = false
	pres.ChatLayout.Tabs[0].ThreadID = "mutated"
	pres.Sidebar.CollapsedRepos["repo-1"] = false
	if !dst.HistoryChecked["claude"] || dst.ChatLayout.Tabs[0].ThreadID != "th-1" || !dst.Sidebar.CollapsedRepos["repo-1"] {
		t.Fatalf("ApplyTo shared mutable presentation state: %+v %+v", dst.HistoryChecked, dst.ChatLayout.Tabs)
	}
}

func TestPresentationFromPreferencesClones(t *testing.T) {
	prefs := DefaultPreferences()
	prefs.HistoryChecked = map[string]bool{"codex": true}
	prefs.ChatLayout = &SavedPane{Tabs: []SavedTab{{ThreadID: "th-1"}}, Focused: true}
	prefs.Sidebar.CollapsedRepos = map[string]bool{"repo-1": true}

	pres := PresentationFromPreferences(prefs)
	prefs.HistoryChecked["codex"] = false
	prefs.ChatLayout.Tabs[0].ThreadID = "mutated"
	prefs.Sidebar.CollapsedRepos["repo-1"] = false
	if !pres.HistoryChecked["codex"] || pres.ChatLayout.Tabs[0].ThreadID != "th-1" || !pres.Sidebar.CollapsedRepos["repo-1"] {
		t.Fatalf("PresentationFromPreferences shared mutable state: %+v %+v", pres.HistoryChecked, pres.ChatLayout.Tabs)
	}
}
