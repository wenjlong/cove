package coveui

import (
	"context"
	"strings"

	"cove/internal/harness"
)

type goalCatalogKey struct {
	provider  Provider
	workdir   string
	sessionID string
	hasGoal   bool
}

func (a *App) goalCatalogKey(provider Provider, workdir, sessionID string, hasGoal bool) goalCatalogKey {
	return goalCatalogKey{
		provider:  provider,
		workdir:   strings.TrimSpace(workdir),
		sessionID: strings.TrimSpace(sessionID),
		hasGoal:   hasGoal,
	}
}

func (a *App) loadGoalSupport(provider Provider, workdir, sessionID string) harness.GoalSupport {
	if a == nil || a.Harnesses == nil || strings.TrimSpace(string(provider)) == "" {
		return harness.GoalSupport{}
	}
	adapter, err := harness.ResolveAdapter(a.Harnesses, string(provider))
	if err != nil || adapter == nil {
		return harness.GoalSupport{}
	}
	scope := harness.CatalogScope{WorkspaceDir: workdir}
	if strings.TrimSpace(sessionID) != "" {
		scope.Session = &harness.SessionRef{Harness: adapter.ID(), ID: sessionID}
	}
	catalog, err := adapter.Catalog(context.Background(), scope)
	if err != nil {
		return harness.GoalSupport{}
	}
	return catalog.Goal
}

// goalSupport resolves adapter-owned Catalog.Goal metadata with caching. Headless
// tests resolve synchronously; live windows load off the UI thread and refresh
// the chat when the catalog becomes available.
func (a *App) goalSupport(provider Provider, workdir, sessionID string, hasGoal bool) (harness.GoalSupport, bool) {
	if a == nil || strings.TrimSpace(string(provider)) == "" {
		return harness.GoalSupport{}, true
	}
	key := a.goalCatalogKey(provider, workdir, sessionID, hasGoal)
	a.goalMu.Lock()
	if support, ok := a.goalSupportCache[key]; ok {
		a.goalMu.Unlock()
		return support, true
	}
	if a.Win == nil {
		a.goalMu.Unlock()
		support := a.loadGoalSupport(provider, workdir, sessionID)
		a.goalMu.Lock()
		if a.goalSupportCache == nil {
			a.goalSupportCache = map[goalCatalogKey]harness.GoalSupport{}
		}
		a.goalSupportCache[key] = support
		a.goalMu.Unlock()
		return support, true
	}
	if a.goalSupportLoading == nil {
		a.goalSupportLoading = map[goalCatalogKey]bool{}
	}
	if a.goalSupportLoading[key] {
		a.goalMu.Unlock()
		return harness.GoalSupport{}, false
	}
	a.goalSupportLoading[key] = true
	a.goalMu.Unlock()
	go func() {
		support := a.loadGoalSupport(provider, workdir, sessionID)
		a.goalMu.Lock()
		if a.goalSupportCache == nil {
			a.goalSupportCache = map[goalCatalogKey]harness.GoalSupport{}
		}
		a.goalSupportCache[key] = support
		delete(a.goalSupportLoading, key)
		a.goalMu.Unlock()
		a.postOnUI(func() {
			a.markChat()
			a.markSidebar()
		})
	}()
	return harness.GoalSupport{}, false
}

func (a *App) goalSupportForProvider(provider Provider, workdir string) harness.GoalSupport {
	support, ok := a.goalSupport(provider, workdir, "", false)
	if !ok {
		return harness.GoalSupport{}
	}
	return support
}

// refreshThreadGoalSupport loads adapter-owned goal metadata onto the transient
// thread view. Cache keys include session and goal presence so session-scoped
// controls (for example Grok's clear control) refresh when state changes.
func (a *App) refreshThreadGoalSupport(th *Thread) harness.GoalSupport {
	if a == nil || th == nil {
		return harness.GoalSupport{}
	}
	key := a.goalCatalogKey(th.Provider, th.WorktreePath, th.SessionID, th.goal != nil)
	support, ok := a.goalSupport(th.Provider, th.WorktreePath, th.SessionID, th.goal != nil)
	if ok {
		th.goalSupport = support
		th.goalSupportKey = key
		th.goalSupportLoaded = true
		return support
	}
	if th.goalSupportKey != key {
		th.goalSupport = harness.GoalSupport{}
		th.goalSupportKey = key
		th.goalSupportLoaded = false
	}
	return th.goalSupport
}

func (a *App) openGoalSupport(th *Thread) harness.GoalSupport {
	if th == nil {
		return harness.GoalSupport{}
	}
	if a != nil {
		return a.refreshThreadGoalSupport(th)
	}
	return th.goalSupport
}

// splitGoalPrompt extracts a leading slash command and its trimmed arguments.
func splitGoalPrompt(prompt string) (name, args string) {
	prompt = strings.TrimSpace(prompt)
	if !strings.HasPrefix(prompt, "/") {
		return "", ""
	}
	rest := strings.TrimPrefix(prompt, "/")
	if idx := strings.IndexAny(rest, " \t\n\r"); idx >= 0 {
		name = rest[:idx]
		args = strings.TrimSpace(rest[idx:])
	} else {
		name = rest
	}
	if strings.ContainsRune(name, '/') || name == "" {
		return "", ""
	}
	return name, args
}

func goalCommandName(support harness.GoalSupport) string {
	return strings.TrimPrefix(strings.TrimSpace(support.Command), "/")
}

func (t *Thread) matchesGoalCommand(name string) bool {
	if t == nil || strings.TrimSpace(name) == "" {
		return false
	}
	command := goalCommandName(t.goalSupport)
	return command != "" && strings.EqualFold(strings.TrimPrefix(name, "/"), command)
}

func (a *App) isGoalCommandForThread(t *Thread, text string) bool {
	if t == nil {
		return false
	}
	a.openGoalSupport(t)
	name, _ := splitGoalPrompt(text)
	return t.matchesGoalCommand(name)
}

type commandCatalogKey struct {
	provider  Provider
	workdir   string
	sessionID string
}

func (a *App) loadCommandCatalog(provider Provider, workdir, sessionID string) []harness.SlashCommand {
	if a == nil || a.Harnesses == nil || strings.TrimSpace(string(provider)) == "" {
		return nil
	}
	adapter, err := harness.ResolveAdapter(a.Harnesses, string(provider))
	if err != nil || adapter == nil || !adapter.Capabilities().Commands.Discovery {
		return nil
	}
	scope := harness.CommandScope{WorkspaceDir: workdir}
	if strings.TrimSpace(sessionID) != "" {
		scope.Session = &harness.SessionRef{Harness: adapter.ID(), ID: sessionID}
	}
	commands, err := adapter.DiscoverCommands(context.Background(), scope)
	if err != nil || len(commands) == 0 {
		return nil
	}
	out := make([]harness.SlashCommand, 0, len(commands))
	for _, command := range commands {
		trigger := strings.TrimSpace(command.Trigger)
		if trigger == "" {
			trigger = "/"
		}
		out = append(out, harness.SlashCommand{
			Name:        command.Name,
			Description: command.Description,
			InputHint:   command.InputHint,
			Trigger:     trigger,
			Builtin:     command.Builtin,
		})
	}
	return out
}

// commandCatalog resolves adapter-provided command catalogs with caching. It is
// the registry-backed fallback when the Engine cache has no commands yet.
func (a *App) commandCatalog(provider Provider, workdir, sessionID string) []harness.SlashCommand {
	if a == nil || strings.TrimSpace(string(provider)) == "" {
		return nil
	}
	key := commandCatalogKey{provider: provider, workdir: strings.TrimSpace(workdir), sessionID: strings.TrimSpace(sessionID)}
	a.commandMu.Lock()
	if commands, ok := a.commandCache[key]; ok {
		a.commandMu.Unlock()
		return commands
	}
	if a.Win == nil {
		a.commandMu.Unlock()
		commands := a.loadCommandCatalog(provider, workdir, sessionID)
		a.commandMu.Lock()
		if a.commandCache == nil {
			a.commandCache = map[commandCatalogKey][]harness.SlashCommand{}
		}
		a.commandCache[key] = commands
		a.commandMu.Unlock()
		return commands
	}
	if a.commandLoading == nil {
		a.commandLoading = map[commandCatalogKey]bool{}
	}
	if a.commandLoading[key] {
		a.commandMu.Unlock()
		return nil
	}
	a.commandLoading[key] = true
	a.commandMu.Unlock()
	go func() {
		commands := a.loadCommandCatalog(provider, workdir, sessionID)
		a.commandMu.Lock()
		if a.commandCache == nil {
			a.commandCache = map[commandCatalogKey][]harness.SlashCommand{}
		}
		a.commandCache[key] = commands
		delete(a.commandLoading, key)
		a.commandMu.Unlock()
		a.postOnUI(func() { a.markChat() })
	}()
	return nil
}

func (a *App) isGoalCommandForProvider(provider Provider, workdir, text string) bool {
	if a == nil || strings.TrimSpace(string(provider)) == "" {
		return false
	}
	support := a.goalSupportForProvider(provider, workdir)
	name, _ := splitGoalPrompt(text)
	command := goalCommandName(support)
	return command != "" && strings.EqualFold(name, command)
}
