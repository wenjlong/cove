package core

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/config"
)

const defaultCommandTrigger = "/"

func (e *Engine) commandCacheProviderKeyLocked(provider string) string {
	if e != nil && e.harnesses != nil {
		if adapter, err := resolveHarnessFromRegistry(e.harnesses, provider); err == nil {
			return string(adapter.ID())
		}
	}
	return strings.ToLower(strings.TrimSpace(provider))
}

func commandCacheWorktreeKey(provider, worktreePath string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return ""
	}
	return p + "\x00" + filepath.Clean(expandHomeDir(wt))
}

func (e *Engine) recordCachedCommandsLocked(provider, worktreePath string, commands []agent.SlashCommand) {
	if len(commands) == 0 {
		return
	}
	p := e.commandCacheProviderKeyLocked(provider)
	if e.commandsByProvider == nil {
		e.commandsByProvider = map[string][]agent.SlashCommand{}
	}
	cp := slices.Clone(commands)
	e.commandsByProvider[p] = cp
	if key := commandCacheWorktreeKey(p, worktreePath); key != "" {
		if e.commandsByWorktree == nil {
			e.commandsByWorktree = map[string][]agent.SlashCommand{}
		}
		e.commandsByWorktree[key] = slices.Clone(cp)
	}
}

func (e *Engine) cachedCommandsLocked(provider, worktreePath string) []agent.SlashCommand {
	if e == nil {
		return nil
	}
	p := e.commandCacheProviderKeyLocked(provider)
	if key := commandCacheWorktreeKey(p, worktreePath); key != "" {
		if cmds := e.commandsByWorktree[key]; len(cmds) > 0 {
			return slices.Clone(cmds)
		}
	}
	if cmds := e.commandsByProvider[p]; len(cmds) > 0 {
		return slices.Clone(cmds)
	}
	return nil
}

func (e *Engine) attachCachedCommandsLocked(t *Thread) {
	if t == nil || t.AvailableCommands != nil {
		return
	}
	t.cachedCommands = e.cachedCommandsLocked(t.Provider, t.WorktreePath)
}

// CachedCommands returns the most recently discovered provider command catalog
// for worktreePath (falling back to provider-wide discoveries). It never
// mutates any thread's raw AvailableCommands list.
func (e *Engine) CachedCommands(provider, worktreePath string) []agent.SlashCommand {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cachedCommandsLocked(provider, worktreePath)
}

// NormalizeCommandTrigger returns the invocation prefix for a provider command.
func NormalizeCommandTrigger(raw string) string {
	if t := strings.TrimSpace(raw); t != "" {
		return t
	}
	return defaultCommandTrigger
}

// EffectiveCommands returns the sendable command catalog for a thread:
// provider-advertised commands (including skills) plus built-ins the Engine can
// dispatch. Both mobile clients and the desktop UI consume this list so the
// catalog stays identical everywhere.
func EffectiveCommands(provider string, advertised []agent.SlashCommand) []agent.SlashCommand {
	p := agent.ParseProvider(provider)
	seen := map[string]bool{}
	out := make([]agent.SlashCommand, 0, len(advertised)+3)
	add := func(c agent.SlashCommand) {
		c.Name = strings.TrimSpace(c.Name)
		c.Name = strings.TrimPrefix(c.Name, NormalizeCommandTrigger(c.Trigger))
		if c.Name == "" {
			return
		}
		c.Trigger = NormalizeCommandTrigger(c.Trigger)
		key := strings.ToLower(c.Trigger) + strings.ToLower(c.Name)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, c)
	}

	if p == agent.ProviderCodex {
		add(agent.SlashCommand{Name: "goal", Builtin: "goal"})
	}
	for _, c := range advertised {
		c.Trigger = NormalizeCommandTrigger(c.Trigger)
		if p != agent.ProviderCodex && c.Builtin == "" && agent.IsGoalCommand(p, "/"+c.Name) {
			c.Builtin = "goal"
		}
		add(c)
	}
	switch p {
	case agent.ProviderClaude, agent.ProviderCodex, agent.ProviderPi:
		add(agent.SlashCommand{Name: "compact", Builtin: "compact"})
	}
	add(agent.SlashCommand{Name: "review", Builtin: "review"})
	return out
}

// MarshalJSON projects the effective command catalog to clients while keeping
// Thread.AvailableCommands as the raw provider-advertised list inside Engine
// and desktop state (goal detection and /review fallback depend on that).
func (t Thread) MarshalJSON() ([]byte, error) {
	type threadAlias Thread
	cp := threadAlias(t)
	advertised := t.AvailableCommands
	if advertised == nil {
		advertised = t.cachedCommands
	}
	cp.AvailableCommands = EffectiveCommands(t.Provider, advertised)
	return json.Marshal(cp)
}

func savedSlashCommands(commands []agent.SlashCommand) []config.SavedSlashCommand {
	if len(commands) == 0 {
		return nil
	}
	out := make([]config.SavedSlashCommand, 0, len(commands))
	for _, c := range commands {
		out = append(out, config.SavedSlashCommand{
			Name:        c.Name,
			Description: c.Description,
			InputHint:   c.InputHint,
			Trigger:     c.Trigger,
			Builtin:     c.Builtin,
		})
	}
	return out
}

func restoreSlashCommands(commands []config.SavedSlashCommand) []agent.SlashCommand {
	if len(commands) == 0 {
		return nil
	}
	out := make([]agent.SlashCommand, 0, len(commands))
	for _, c := range commands {
		out = append(out, agent.SlashCommand{
			Name:        c.Name,
			Description: c.Description,
			InputHint:   c.InputHint,
			Trigger:     c.Trigger,
			Builtin:     c.Builtin,
		})
	}
	return out
}
