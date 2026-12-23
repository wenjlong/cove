package coveui

import (
	"strings"
	"testing"

	"cove/internal/agent"
	"cove/internal/core"

	"github.com/egoist/mygo/ui"
)

func TestSlashMenuSupportsInlineMentionCommandsAndLocalizedBuiltins(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()

	th := &Thread{
		ID:       "th-mention",
		Provider: ProviderClaude,
		AvailableCommands: []agent.SlashCommand{
			{Name: "skill:git-release", Description: "Prepare release", Trigger: "@"},
			{Name: "deploy", Description: "Deploy preview"},
		},
	}
	commands := app.slashCommandsForThread(nil, nil, th)
	if matches := filterSlashCommands(commands, "@"); len(matches) != 1 || matches[0].Name != "skill:git-release" {
		t.Fatalf("expected only mention command for @ query, got %+v", matches)
	}
	if matches := filterSlashCommands(commands, "please use @git"); len(matches) != 1 || matches[0].Name != "skill:git-release" {
		t.Fatalf("expected inline @ mention match, got %+v", matches)
	}
	if matches := filterSlashCommands(commands, "/"); len(matches) == 0 {
		t.Fatal("expected slash commands to remain available")
	} else {
		for _, opt := range matches {
			if opt.Name == "skill:git-release" {
				t.Fatalf("mention command leaked into slash list: %+v", matches)
			}
		}
	}
	for _, opt := range commands {
		if opt.Name == "review" && opt.Description != "Review changes in the current branch" {
			t.Fatalf("review description not localized: %q", opt.Description)
		}
		if opt.Name == "compact" && opt.Description != "Summarize and compact conversation context" {
			t.Fatalf("compact description not localized: %q", opt.Description)
		}
	}

	pane := app.focusedPane()
	tab := app.activeTab()
	sig := ui.NewSignal("please use @gi")
	app.applySlashCommandOption(pane, tab, sig, slashCommandOption{Name: "skill:git-release", Trigger: "@"})
	if got := sig.Peek(); got != "please use @skill:git-release " {
		t.Fatalf("mention insertion = %q", got)
	}
	if !strings.HasPrefix(tab.ComposerInput, "please use @skill:git-release") {
		t.Fatalf("tab composer not updated: %q", tab.ComposerInput)
	}
}

func TestSlashMenuWithoutThreadStillOffersReview(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()

	commands := app.slashCommandsForThread(nil, nil, nil)
	if matches := filterSlashCommands(commands, "/review"); len(matches) != 1 || matches[0].Name != "review" {
		t.Fatalf("review missing from nil-thread menu: %+v", commands)
	}
	if matches := filterSlashCommands(commands, "/fork"); len(matches) != 0 {
		t.Fatalf("fork should not appear without a thread: %+v", matches)
	}
}

func TestRemoteSlashCommandsUseEffectiveCatalogAndSharedFilter(t *testing.T) {
	th := &core.Thread{
		ID:       "th-remote",
		Provider: "claude",
		AvailableCommands: []agent.SlashCommand{
			{Name: "deploy", Description: "Ship staging"},
			{Name: "handoff", Description: "Hand off", Trigger: "@"},
		},
	}
	if matches := filterRemoteSlashCommands(th, "/review"); len(matches) != 1 || matches[0].Name != "review" {
		t.Fatalf("effective review missing: %+v", matches)
	}
	if matches := filterRemoteSlashCommands(th, "/compact"); len(matches) != 1 || matches[0].Name != "compact" {
		t.Fatalf("effective compact missing: %+v", matches)
	}
	if matches := filterRemoteSlashCommands(th, "please @hand"); len(matches) != 1 || matches[0].Name != "handoff" {
		t.Fatalf("inline mention match missing: %+v", matches)
	}
	if matches := filterRemoteSlashCommands(th, "@"); len(matches) != 1 || matches[0].Name != "handoff" {
		t.Fatalf("mention-only filter = %+v", matches)
	}
	// Tab completion and the popup share this filter, so description matches
	// must appear for both.
	if matches := filterRemoteSlashCommands(th, "/ship"); len(matches) != 1 || matches[0].Name != "deploy" {
		t.Fatalf("description match missing: %+v", matches)
	}
}

func TestSlashMenuMentionExactAllowsDirectSubmit(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	th := &Thread{
		ID:       "th-mention-submit",
		Provider: ProviderClaude,
		AvailableCommands: []agent.SlashCommand{
			{Name: "skill:git-release", Trigger: "@"},
		},
	}
	pane := app.focusedPane()
	tab := app.activeTab()
	sig := ui.NewSignal("please @skill:git-release")
	handled := app.handleSlashMenuKey(pane, tab, th, sig, ui.TextKey{Key: ui.KeyEnter})
	if handled {
		t.Fatal("exact @mention should submit instead of re-inserting")
	}
}
