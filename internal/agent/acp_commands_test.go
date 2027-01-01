package agent

import (
	"slices"
	"testing"
)

func TestOpenCodeACPCommandsMarkSkillsAsMentions(t *testing.T) {
	list := []acpAvailableCommand{
		{Name: "init", Description: "guided AGENTS.md setup"},
		{Name: "mycmd", Description: "My custom command"},
		{Name: "compact", Description: "Compact the session"},
		{Name: "handoff", Description: "Hand off the conversation"},
		{Name: "compact", Description: "A skill that happens to be named compact"},
	}

	var c acpCommandSet
	c.provider = ProviderOpenCode
	var got []SlashCommand
	emit := func(ev Event) {
		if ev.Kind == EventCommands {
			got = ev.Commands
		}
	}
	c.bind("sess-1", nil, emit)
	c.update("sess-1", acpCommandList{commands: list}, emit)

	var names []string
	for _, cmd := range got {
		names = append(names, cmd.Name)
	}
	if len(got) != len(list) {
		t.Fatalf("got %d commands (%v), want %d", len(got), names, len(list))
	}
	// The command compact and the skill compact share a name; assert by index
	// so the boundary between the two is covered. An empty trigger defaults to
	// "/" when the catalog is projected.
	for i, want := range []string{"", "", "", "@", "@"} {
		if got[i].Trigger != want {
			t.Fatalf("command %d (%s) trigger = %q, want %q (all: %+v)", i, got[i].Name, got[i].Trigger, want, got)
		}
	}
	for _, cmd := range got {
		if cmd.Name == "handoff" && cmd.Trigger != "@" {
			t.Fatalf("handoff skill trigger = %q, want @", cmd.Trigger)
		}
	}
	if !slices.Contains(names, "handoff") {
		t.Fatalf("missing skill in %v", names)
	}

	// Other ACP providers keep slash triggers even when their list ends with a
	// similar shape.
	other := acpSlashCommandsFor(ProviderClaude, list)
	for _, cmd := range other {
		if cmd.Trigger != "" {
			t.Fatalf("non-OpenCode command %s got trigger %q", cmd.Name, cmd.Trigger)
		}
	}

	// Without OpenCode's compact marker nothing is promoted to a mention.
	unmarked := acpSlashCommandsFor(ProviderOpenCode, []acpAvailableCommand{
		{Name: "init", Description: "guided AGENTS.md setup"},
		{Name: "handoff", Description: "Hand off"},
	})
	for _, cmd := range unmarked {
		if cmd.Trigger != "" {
			t.Fatalf("unmarked command %s got trigger %q", cmd.Name, cmd.Trigger)
		}
	}
}

func TestACPMCPServersNormalizesHeadersArray(t *testing.T) {
	in := []map[string]any{
		{
			"name": "vercel",
			"type": "http",
			"url":  "https://mcp.vercel.com",
			"headers": map[string]string{
				"Authorization": "Bearer tok_synthetic",
				"X-Trace":       "123",
			},
		},
	}
	out := acpMCPServers(in)
	if len(out) != 1 {
		t.Fatalf("expected 1 server, got %d", len(out))
	}
	srv, ok := out[0].(map[string]any)
	if !ok {
		t.Fatalf("unexpected entry type %T", out[0])
	}
	hdrs, ok := srv["headers"].([]map[string]string)
	if !ok || len(hdrs) != 2 {
		t.Fatalf("expected ACP HttpHeader slice of len 2, got %#v", srv["headers"])
	}
	if hdrs[0]["name"] != "Authorization" || hdrs[0]["value"] != "Bearer tok_synthetic" {
		t.Fatalf("unexpected first header: %+v", hdrs[0])
	}
	// Original input map must remain unmutated.
	if _, stillMap := in[0]["headers"].(map[string]string); !stillMap {
		t.Fatalf("acpMCPServers mutated caller input headers")
	}
}
