package agent

import "strings"

const compatReviewSlashPrompt = "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files."

// EffectiveCommands is a non-Engine compatibility helper retained for UI and
// bots callers until they migrate to adapter command catalogs (#68).
func EffectiveCommands(provider string, advertised []SlashCommand) []SlashCommand {
	p := ParseProvider(provider)
	seen := map[string]bool{}
	out := make([]SlashCommand, 0, len(advertised)+3)
	add := func(c SlashCommand) {
		c.Name = strings.TrimSpace(c.Name)
		c.Name = strings.TrimPrefix(c.Name, compatCommandTrigger(c.Trigger))
		if c.Name == "" {
			return
		}
		c.Trigger = compatCommandTrigger(c.Trigger)
		key := strings.ToLower(c.Trigger) + strings.ToLower(c.Name)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, c)
	}

	if p == ProviderCodex {
		add(SlashCommand{Name: "goal", Builtin: "goal"})
	}
	for _, c := range advertised {
		c.Trigger = compatCommandTrigger(c.Trigger)
		if p != ProviderCodex && c.Builtin == "" && IsGoalCommand(p, "/"+c.Name) {
			c.Builtin = "goal"
		}
		add(c)
	}
	switch p {
	case ProviderClaude, ProviderCodex, ProviderPi:
		add(SlashCommand{Name: "compact", Builtin: "compact"})
	}
	add(SlashCommand{Name: "review", Builtin: "review"})
	return out
}

func compatCommandTrigger(raw string) string {
	if t := strings.TrimSpace(raw); t != "" {
		return t
	}
	return "/"
}

// ExpandSlashCommandPrompt applies the legacy built-in /review fallback when
// the provider did not advertise its own review command. Engine no longer
// calls this helper; adapters own slash command interpretation.
func ExpandSlashCommandPrompt(provider Provider, commands []SlashCommand, prompt string) string {
	name, args := SplitSlashCommand(prompt)
	if name != "review" || provider == ProviderCodex {
		return prompt
	}
	for _, command := range commands {
		if command.Name == name && command.Builtin != "review" {
			return prompt
		}
	}
	if args != "" {
		return compatReviewSlashPrompt + "\n\n" + args
	}
	return compatReviewSlashPrompt
}

// GoalControlKey identifies an exact goal control command. UI callers keep this
// compatibility helper until migrated to Catalog.Goal (#68).
func GoalControlKey(provider Provider, hasGoal bool, text string) string {
	if !IsGoalCommand(provider, text) {
		return ""
	}
	_, args := SplitSlashCommand(text)
	controls := GoalControls(provider)
	if provider == ProviderGrok && hasGoal {
		controls = append(controls, GoalControl{LabelKey: "goal.clear", Prompt: "/goal clear"})
	}
	for _, control := range controls {
		_, arg := SplitSlashCommand(control.Prompt)
		if args == arg {
			return control.LabelKey
		}
	}
	return ""
}
