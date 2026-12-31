package agent

import (
	"fmt"
	"strings"

	"cove/internal/harness"
)

// formatHandoffTurns renders neutral handoff context into a portable snapshot
// that adapters can materialize outside the workspace.
func formatHandoffTurns(handoff harness.HandoffContext) string {
	var b strings.Builder
	for _, turn := range handoff.Turns {
		role := "Assistant"
		if turn.IsUser {
			role = "User"
		}
		b.WriteString("## ")
		b.WriteString(role)
		b.WriteString("\n")
		if text := strings.TrimSpace(turn.Text); text != "" {
			b.WriteString(text)
			b.WriteString("\n")
		}
		for _, reasoning := range turn.Reasoning {
			if trimmed := strings.TrimSpace(reasoning); trimmed != "" {
				b.WriteString("[reasoning] ")
				b.WriteString(trimmed)
				b.WriteString("\n")
			}
		}
		for _, tool := range turn.Tools {
			label := firstNonEmptyString(tool.Label, tool.Summary, string(tool.Action), tool.Kind, "tool")
			b.WriteString("[tool] ")
			b.WriteString(label)
			if target := strings.TrimSpace(tool.Target); target != "" {
				b.WriteString(" 路 ")
				b.WriteString(target)
			}
			b.WriteString("\n")
		}
		if turn.Usage != nil {
			fmt.Fprintf(&b, "[usage] input=%d output=%d total=%d\n", turn.Usage.InputTokens, turn.Usage.OutputTokens, turn.Usage.TotalTokens)
		}
		b.WriteString("\n")
	}
	if note := strings.TrimSpace(handoff.Note); note != "" {
		b.WriteString("## Note\n")
		b.WriteString(note)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// formatAttachmentPrompt mirrors the legacy attachment notice lines so
// adapters move the decoration from Engine into the adapter boundary.
func formatAttachmentPrompt(prompt string, lines []string) string {
	if len(lines) == 0 {
		return prompt
	}
	if strings.TrimSpace(prompt) != "" {
		return prompt + "\n\n" + strings.Join(lines, "\n")
	}
	return strings.Join(lines, "\n")
}

const claudeReviewPrompt = "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files."

// expandClaudeSlashPrompt applies the built-in /review fallback unless Claude
// advertised a native review command for this workspace.
func expandClaudeSlashPrompt(prompt string, commands []harness.Command) string {
	name, args := SplitSlashCommand(prompt)
	if name != "review" {
		return prompt
	}
	for _, command := range commands {
		if command.Name == name && command.Builtin != "review" {
			return prompt
		}
	}
	if args != "" {
		return claudeReviewPrompt + "\n\n" + args
	}
	return claudeReviewPrompt
}

func claudeAugmentCommands(commands []harness.Command) []harness.Command {
	seen := map[string]bool{}
	out := make([]harness.Command, 0, len(commands)+2)
	add := func(command harness.Command) {
		command.Name = strings.TrimSpace(command.Name)
		command.Name = strings.TrimPrefix(command.Name, normalizeCommandTrigger(command.Trigger))
		if command.Name == "" {
			return
		}
		command.Trigger = normalizeCommandTrigger(command.Trigger)
		key := strings.ToLower(command.Trigger) + "\x00" + strings.ToLower(command.Name)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, command)
	}
	for _, command := range commands {
		command.Trigger = normalizeCommandTrigger(command.Trigger)
		if command.Builtin == "" && IsGoalCommand(ProviderClaude, "/"+command.Name) {
			command.Builtin = "goal"
		}
		add(command)
	}
	add(harness.Command{Name: "compact", Trigger: "/", Builtin: "compact"})
	add(harness.Command{Name: "review", Trigger: "/", Builtin: "review"})
	return out
}

func normalizeCommandTrigger(raw string) string {
	if trigger := strings.TrimSpace(raw); trigger != "" {
		return trigger
	}
	return "/"
}

func claudeBuiltinCommands() []harness.Command {
	return claudeAugmentCommands(nil)
}
