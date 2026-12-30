package core

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/harnessfixture"
)

func TestEffectiveCommandsBuiltinsSkillsTriggersAndDedupe(t *testing.T) {
	codex := EffectiveCommands("codex", []agent.SlashCommand{
		{Name: "skill:release", Description: "Release notes", Trigger: "@"},
		{Name: "deploy", Description: "Deploy preview"},
		{Name: "review", Description: "Native review"},
	})
	names := make([]string, 0, len(codex))
	for _, c := range codex {
		names = append(names, NormalizeCommandTrigger(c.Trigger)+c.Name)
	}
	if !slices.Contains(names, "/goal") || !slices.Contains(names, "@skill:release") || !slices.Contains(names, "/deploy") || !slices.Contains(names, "/compact") {
		t.Fatalf("codex catalog missing expected entries: %v", names)
	}
	// A provider-advertised review command must not be shadowed by the built-in.
	for _, c := range codex {
		if c.Name == "review" && c.Builtin != "" {
			t.Fatalf("advertised review should stay native, got %+v", c)
		}
	}
	var countReview int
	for _, c := range codex {
		if c.Name == "review" {
			countReview++
		}
	}
	if countReview != 1 {
		t.Fatalf("expected exactly one review entry, got %d", countReview)
	}

	claude := EffectiveCommands("claude", []agent.SlashCommand{{Name: "goal", Description: "Provider goal"}})
	if len(claude) != 3 {
		t.Fatalf("unexpected claude catalog: %+v", claude)
	}
	if claude[0].Builtin != "goal" || claude[1].Builtin != "compact" || claude[2].Builtin != "review" {
		t.Fatalf("builtin markers not set: %+v", claude)
	}
	for _, c := range claude {
		if c.Builtin != "goal" && c.Description != "" {
			t.Fatalf("synthesized builtin descriptions should be localized by clients, got %+v", c)
		}
	}

	openCode := EffectiveCommands("opencode", []agent.SlashCommand{{Name: "skill:docs", Description: "Docs", Trigger: "@"}})
	if openCode[0].Trigger != "@" || openCode[0].Name != "skill:docs" {
		t.Fatalf("mention trigger not preserved: %+v", openCode)
	}
}

func TestThreadJSONProjectsEffectiveCommandsWithoutMutatingRawList(t *testing.T) {
	th := Thread{
		ID:                "th-json",
		Provider:          "claude",
		AvailableCommands: []agent.SlashCommand{{Name: "deploy", Description: "Deploy"}},
	}
	data, err := json.Marshal(th)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		AvailableCommands []struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
			Trigger     string `json:"trigger"`
			Builtin     string `json:"builtin"`
		} `json:"available_commands"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.AvailableCommands) != 3 {
		t.Fatalf("expected deploy + compact + review, got %+v", decoded.AvailableCommands)
	}
	if decoded.AvailableCommands[0].Name != "deploy" || decoded.AvailableCommands[0].Trigger != "/" {
		t.Fatalf("unexpected first command: %+v", decoded.AvailableCommands[0])
	}
	if len(th.AvailableCommands) != 1 || th.AvailableCommands[0].Name != "deploy" {
		t.Fatalf("marshal mutated raw commands: %+v", th.AvailableCommands)
	}
}

func TestEnginePersistsCommandsAndContextUsageAcrossReload(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "preferences.json")
	runner := &captureRunner{onStart: func(_ agent.RunRequest, emit func(agent.Event)) {
		emit(agent.Event{Kind: agent.EventCommands, Commands: []agent.SlashCommand{
			{Name: "skill:review-pr", Description: "Review a PR", Trigger: "@"},
			{Name: "deploy", Description: "Deploy preview"},
		}})
		emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{
			InputTokens: 80, OutputTokens: 20, TotalTokens: 100,
			ContextUsed: 1200, ContextWindow: 64000, CostUSD: 0.01,
		}})
		emit(agent.Event{Kind: agent.EventDone})
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "go"}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && cur.Status == "ready" && cur.ContextUsed == 1200
	})
	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		Runner:                &captureRunner{onStart: func(_ agent.RunRequest, emit func(agent.Event)) { emit(agent.Event{Kind: agent.EventDone}) }},
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	got, err := reloaded.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ContextUsed != 1200 || got.ContextWindow != 64000 {
		t.Fatalf("context usage lost across reload: %d/%d", got.ContextUsed, got.ContextWindow)
	}
	if len(got.AvailableCommands) != 2 || got.AvailableCommands[0].Name != "skill:review-pr" || got.AvailableCommands[0].Trigger != "@" {
		t.Fatalf("advertised commands lost across reload: %+v", got.AvailableCommands)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Commands []struct {
			Name    string `json:"Name"`
			Trigger string `json:"trigger"`
			Builtin string `json:"builtin"`
		} `json:"available_commands"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Commands) != 5 {
		t.Fatalf("expected effective wire catalog after reload, got %+v", wire.Commands)
	}

	// Simulate a legacy thread written before thread-level context fields existed:
	// loading derives context usage from the last persisted message usage.
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := range loaded.Threads {
		loaded.Threads[i].ContextUsed = 0
		loaded.Threads[i].ContextWindow = 0
	}
	if err := config.SaveIndex(prefsPath, loaded); err != nil {
		t.Fatal(err)
	}
	legacy, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		Runner:                &captureRunner{onStart: func(_ agent.RunRequest, emit func(agent.Event)) { emit(agent.Event{Kind: agent.EventDone}) }},
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	fallback, err := legacy.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fallback.ContextUsed != 1200 || fallback.ContextWindow != 64000 {
		t.Fatalf("legacy context fallback failed: %d/%d", fallback.ContextUsed, fallback.ContextWindow)
	}
}

func TestEngineContextFallbackMergesPartialMessageUsage(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "preferences.json")
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		Runner:                &captureRunner{onStart: func(_ agent.RunRequest, emit func(agent.Event)) { emit(agent.Event{Kind: agent.EventDone}) }},
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}

	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := range loaded.Threads {
		loaded.Threads[i].ContextUsed = 0
		loaded.Threads[i].ContextWindow = 0
	}
	if err := config.SaveThreadMessages(prefsPath, th.ID, []config.SavedMessage{
		{ID: "m-user", IsUser: true, Text: "go"},
		{ID: "m-old", Text: "older reply", Usage: &config.SavedUsage{ContextUsed: 1200}},
		{ID: "m-new", Text: "newer reply", Usage: &config.SavedUsage{ContextWindow: 64000}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveIndex(prefsPath, loaded); err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		Runner:                &captureRunner{onStart: func(_ agent.RunRequest, emit func(agent.Event)) { emit(agent.Event{Kind: agent.EventDone}) }},
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	got, err := reloaded.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ContextUsed != 1200 || got.ContextWindow != 64000 {
		t.Fatalf("partial context usage fallback = %d/%d, want 1200/64000", got.ContextUsed, got.ContextWindow)
	}
}

func TestEngineCachesDiscoveredCommandsForNewThreadsWithoutMutatingRawList(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "preferences.json")
	sendEmpty := false
	runner := &captureRunner{onStart: func(_ agent.RunRequest, emit func(agent.Event)) {
		if sendEmpty {
			emit(agent.Event{Kind: agent.EventCommands})
		} else {
			emit(agent.Event{Kind: agent.EventCommands, Commands: []agent.SlashCommand{
				{Name: "skill:release", Description: "Release notes", Trigger: "@"},
				{Name: "deploy", Description: "Deploy preview"},
			}})
		}
		emit(agent.Event{Kind: agent.EventDone})
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	thA, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), thA.ID, SendMessageInput{Text: "go"}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(thA.ID)
		return err == nil && cur.Status == "ready" && len(cur.AvailableCommands) == 2
	})

	// New thread before its first turn keeps raw AvailableCommands nil, while
	// JSON projection and CachedCommands expose the discovered commands.
	thB, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if thB.AvailableCommands != nil {
		t.Fatalf("expected raw AvailableCommands nil on fresh thread, got %+v", thB.AvailableCommands)
	}
	if got := eng.CachedCommands("codex", thB.WorktreePath); len(got) != 2 || got[1].Name != "deploy" {
		t.Fatalf("CachedCommands = %+v, want skill:release + deploy", got)
	}
	data, err := json.Marshal(thB)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Commands []struct {
			Name    string `json:"Name"`
			Trigger string `json:"trigger"`
		} `json:"available_commands"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range wire.Commands {
		names = append(names, NormalizeCommandTrigger(c.Trigger)+c.Name)
	}
	for _, want := range []string{"/goal", "@skill:release", "/deploy", "/compact", "/review"} {
		if !slices.Contains(names, want) {
			t.Fatalf("fresh thread JSON missing %s: %v", want, names)
		}
	}

	// Snapshot AgentInfo exposes cached per-provider commands for new-chat sheets.
	snap := eng.Snapshot()
	foundAgent := false
	for _, ag := range snap.Agents {
		if ag.ID == "codex" {
			foundAgent = len(ag.AvailableCommands) == 2 && ag.AvailableCommands[1].Name == "deploy"
			break
		}
	}
	if !foundAgent {
		t.Fatalf("snapshot AgentInfo missing cached codex commands: %+v", snap.Agents)
	}

	// An empty EventCommands clears only that thread's list, not the shared cache.
	sendEmpty = true
	if _, err := eng.SendMessage(t.Context(), thB.ID, SendMessageInput{Text: "empty"}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(thB.ID)
		return err == nil && cur.Status == "ready"
	})
	if got := eng.CachedCommands("codex", thB.WorktreePath); len(got) != 2 {
		t.Fatalf("empty EventCommands wiped shared cache: %+v", got)
	}

	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}

	// Reload seeds the cache from persisted threads.
	reloaded, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	if got := reloaded.CachedCommands("codex", ""); len(got) != 2 || got[1].Name != "deploy" {
		t.Fatalf("reloaded CachedCommands = %+v, want skill:release + deploy", got)
	}
}

func waitUntilCore(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for engine state")
}
