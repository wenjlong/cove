package core

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/harness/compat"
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

func slashCommandsFromHarness(commands []harness.Command) []compat.SlashCommand {
	if commands == nil {
		return nil
	}
	out := make([]compat.SlashCommand, 0, len(commands))
	for _, command := range commands {
		trigger := strings.TrimSpace(command.Trigger)
		if trigger == "" {
			trigger = defaultCommandTrigger
		}
		out = append(out, compat.SlashCommand{
			Name:        command.Name,
			Description: command.Description,
			InputHint:   command.InputHint,
			Trigger:     trigger,
			Builtin:     command.Builtin,
		})
	}
	return out
}

func harnessCommandsFromSlash(commands []compat.SlashCommand) []harness.Command {
	if commands == nil {
		return nil
	}
	out := make([]harness.Command, 0, len(commands))
	for _, command := range commands {
		trigger := strings.TrimSpace(command.Trigger)
		if trigger == "" {
			trigger = defaultCommandTrigger
		}
		out = append(out, harness.Command{
			Name:        command.Name,
			Description: command.Description,
			InputHint:   command.InputHint,
			Trigger:     trigger,
			Builtin:     command.Builtin,
		})
	}
	return out
}

func (e *Engine) recordCachedCommandsLocked(provider, worktreePath string, commands []compat.SlashCommand) {
	if len(commands) == 0 {
		return
	}
	p := e.commandCacheProviderKeyLocked(provider)
	if e.commandsByProvider == nil {
		e.commandsByProvider = map[string][]compat.SlashCommand{}
	}
	cp := slices.Clone(commands)
	e.commandsByProvider[p] = cp
	if key := commandCacheWorktreeKey(p, worktreePath); key != "" {
		if e.commandsByWorktree == nil {
			e.commandsByWorktree = map[string][]compat.SlashCommand{}
		}
		e.commandsByWorktree[key] = slices.Clone(cp)
	}
}

func (e *Engine) cachedCommandsLocked(provider, worktreePath string) []compat.SlashCommand {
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

// discoverCommandsForAdapter queries the adapter's command catalog off the
// caller's lock. Unsupported or failed discovery is ignored so turns still run.
func (e *Engine) discoverCommandsForAdapter(ctx context.Context, adapter harness.Adapter, workspaceDir string) []compat.SlashCommand {
	if adapter == nil || !adapter.Capabilities().Commands.Discovery {
		return nil
	}
	commands, err := adapter.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: workspaceDir})
	if err != nil || len(commands) == 0 {
		return nil
	}
	return slashCommandsFromHarness(commands)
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
func (e *Engine) CachedCommands(provider, worktreePath string) []compat.SlashCommand {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cachedCommandsLocked(provider, worktreePath)
}

// MarshalJSON projects the adapter-provided command catalog to clients while
// keeping Thread.AvailableCommands as the raw adapter list inside Engine.
func (t Thread) MarshalJSON() ([]byte, error) {
	type threadAlias Thread
	cp := threadAlias(t)
	advertised := t.AvailableCommands
	if advertised == nil {
		advertised = t.cachedCommands
	}
	cp.AvailableCommands = advertised
	return json.Marshal(cp)
}

func savedSlashCommands(commands []compat.SlashCommand) []config.SavedSlashCommand {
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

func restoreSlashCommands(commands []config.SavedSlashCommand) []compat.SlashCommand {
	if len(commands) == 0 {
		return nil
	}
	out := make([]compat.SlashCommand, 0, len(commands))
	for _, c := range commands {
		out = append(out, compat.SlashCommand{
			Name:        c.Name,
			Description: c.Description,
			InputHint:   c.InputHint,
			Trigger:     c.Trigger,
			Builtin:     c.Builtin,
		})
	}
	return out
}
