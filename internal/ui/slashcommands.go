package coveui

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/core"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type slashCommandOption struct {
	Name        string
	Description string
	InputHint   string
	Trigger     string
	LocalAction func()
}

func normalizeCommandTrigger(raw string) string {
	if t := strings.TrimSpace(raw); t != "" {
		return t
	}
	return "/"
}

func (a *App) builtinCommandDescription(builtin string, provider Provider, fallback string) string {
	switch builtin {
	case "goal":
		if provider == ProviderDroid {
			return a.t("goal.missions")
		}
		return a.t("goal.description")
	case "compact":
		return a.t("chat.slashCompactDesc")
	case "review":
		return a.t("chat.slashReviewDesc")
	}
	return fallback
}

func (a *App) cachedCommandsFor(provider Provider, worktreePath string) []agent.SlashCommand {
	if a == nil || a.Engine == nil || provider == "" {
		return nil
	}
	return a.Engine.CachedCommands(string(provider), worktreePath)
}

// builtinFallbackCommands preserves the historical provider builtin menu when
// no adapter command catalog is available (offline remote snapshots or hosts
// predating adapter command catalogs). Adapter catalogs remain authoritative
// when present; duplicates are deduplicated by effectiveSlashCommands.
func builtinFallbackCommands(provider Provider) []agent.SlashCommand {
	out := make([]agent.SlashCommand, 0, 3)
	if provider == ProviderCodex {
		out = append(out, agent.SlashCommand{Name: "goal", Trigger: "/", Builtin: "goal"})
	}
	switch provider {
	case ProviderClaude, ProviderCodex, ProviderPi:
		out = append(out, agent.SlashCommand{Name: "compact", Trigger: "/", Builtin: "compact"})
	}
	out = append(out, agent.SlashCommand{Name: "review", Trigger: "/", Builtin: "review"})
	return out
}

// effectiveSlashCommands merges adapter-provided commands, thread-advertised
// commands, and provider builtin fallbacks without mutating the thread's raw
// AvailableCommands list. Advertised commands keep their order and metadata;
// catalog/fallback builtins fill in menu defaults.
func effectiveSlashCommands(provider Provider, advertised, catalog []agent.SlashCommand) []agent.SlashCommand {
	seen := map[string]bool{}
	out := make([]agent.SlashCommand, 0, len(advertised)+len(catalog)+3)
	add := func(c agent.SlashCommand) {
		c.Name = strings.TrimSpace(c.Name)
		c.Trigger = normalizeCommandTrigger(c.Trigger)
		c.Name = strings.TrimSpace(strings.TrimPrefix(c.Name, c.Trigger))
		if c.Name == "" {
			return
		}
		c.Trigger = normalizeCommandTrigger(c.Trigger)
		key := strings.ToLower(c.Trigger) + "\x00" + strings.ToLower(c.Name)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, c)
	}
	for _, c := range advertised {
		add(c)
	}
	for _, c := range catalog {
		add(c)
	}
	for _, c := range builtinFallbackCommands(provider) {
		add(c)
	}
	return out
}

func (a *App) newTabCommandWorkDir(tab *ChatTab) string {
	if a == nil || tab == nil || tab.NewSessionMode == NewSessionQuick {
		return ""
	}
	if tab.NewSessionMode == NewSessionExistingWorktree && tab.TargetWorktreePath != "" {
		return tab.TargetWorktreePath
	}
	if repo, ok := a.repoForTab(tab); ok {
		return repo.Path
	}
	return ""
}

func (a *App) slashCommandsForThread(pane *ChatPane, tab *ChatTab, t *Thread) []slashCommandOption {
	seen := map[string]bool{}
	var out []slashCommandOption

	add := func(opt slashCommandOption) {
		opt.Name = strings.TrimSpace(opt.Name)
		opt.Trigger = normalizeCommandTrigger(opt.Trigger)
		opt.Name = strings.TrimPrefix(opt.Name, opt.Trigger)
		key := strings.ToLower(opt.Trigger) + strings.ToLower(opt.Name)
		if opt.Name == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, opt)
	}

	if t != nil {
		a.openGoalSupport(t)
		advertised := t.AvailableCommands
		if advertised == nil {
			advertised = a.cachedCommandsFor(t.Provider, t.WorktreePath)
		}
		catalog := a.commandCatalog(t.Provider, t.WorktreePath, t.SessionID)
		for _, c := range effectiveSlashCommands(t.Provider, advertised, catalog) {
			builtin := c.Builtin
			if builtin == "" && t.matchesGoalCommand(c.Name) {
				builtin = "goal"
			}
			if builtin == "goal" && !t.supportsGoal() {
				continue
			}
			if tab != nil && tab.pendingSwitch != nil && (builtin == "goal" || t.matchesGoalCommand(c.Name)) {
				continue
			}
			add(slashCommandOption{
				Name:        c.Name,
				Description: a.builtinCommandDescription(builtin, t.Provider, c.Description),
				InputHint:   c.InputHint,
				Trigger:     c.Trigger,
			})
		}
	}
	if t == nil {
		provider := Provider("")
		workDir := ""
		if tab != nil {
			provider = tab.NewProvider
			workDir = a.newTabCommandWorkDir(tab)
		}
		cached := a.cachedCommandsFor(provider, workDir)
		catalog := a.commandCatalog(provider, workDir, "")
		for _, c := range effectiveSlashCommands(provider, cached, catalog) {
			add(slashCommandOption{
				Name:        c.Name,
				Description: a.builtinCommandDescription(c.Builtin, provider, c.Description),
				InputHint:   c.InputHint,
				Trigger:     c.Trigger,
			})
		}
	}
	if t != nil && t.canFork() {
		add(slashCommandOption{
			Name:        "fork",
			Description: a.t("chat.slashForkDesc"),
			Trigger:     "/",
			LocalAction: func() {
				if tab != nil {
					tab.ComposerInput = ""
					tab.ensureComposerSig().Set("")
				}
				a.forkThreadToNewTab(pane, t)
			},
		})
	}
	return out
}

type composerCommandQuery struct {
	Trigger string
	Query   string
	Start   int
}

// composerCommandQueryFor extracts the active command query from composer text.
// Slash commands match only at the start of the input; @ skill mentions match
// the trailing whitespace-delimited token so they can be inserted inline.
func composerCommandQueryFor(input string) (composerCommandQuery, bool) {
	raw := strings.TrimLeft(input, " \t")
	if strings.HasPrefix(raw, "/") {
		rest := raw[1:]
		if strings.ContainsAny(rest, " \t\n\r") {
			return composerCommandQuery{}, false
		}
		return composerCommandQuery{Trigger: "/", Query: strings.ToLower(rest), Start: len(input) - len(raw)}, true
	}
	idx := 0
	for i, r := range input {
		if unicode.IsSpace(r) {
			idx = i + utf8.RuneLen(r)
		}
	}
	token := input[idx:]
	if !strings.HasPrefix(token, "@") {
		return composerCommandQuery{}, false
	}
	return composerCommandQuery{Trigger: "@", Query: strings.ToLower(token[1:]), Start: idx}, true
}

// filterRemoteSlashCommands projects a remote thread's effective command
// catalog and applies the same query matching for both the popup and Tab
// completion.
func filterRemoteSlashCommands(th *core.Thread, input string) []agent.SlashCommand {
	if th == nil {
		return nil
	}
	q, ok := composerCommandQueryFor(input)
	if !ok {
		return nil
	}
	var matched []agent.SlashCommand
	for _, cmd := range effectiveSlashCommands(Provider(th.Provider), th.AvailableCommands, nil) {
		trigger := normalizeCommandTrigger(cmd.Trigger)
		if trigger != q.Trigger {
			continue
		}
		if q.Query == "" || strings.Contains(strings.ToLower(cmd.Name), q.Query) || strings.Contains(strings.ToLower(cmd.Description), q.Query) {
			matched = append(matched, cmd)
		}
	}
	return matched
}

func filterSlashCommands(all []slashCommandOption, input string) []slashCommandOption {
	q, ok := composerCommandQueryFor(input)
	if !ok {
		return nil
	}
	var matched []slashCommandOption
	for _, opt := range all {
		trigger := normalizeCommandTrigger(opt.Trigger)
		if trigger != q.Trigger {
			continue
		}
		if q.Query == "" || strings.Contains(strings.ToLower(opt.Name), q.Query) || strings.Contains(strings.ToLower(opt.Description), q.Query) {
			matched = append(matched, opt)
		}
	}
	return matched
}

func (a *App) activeSlashCommands(pane *ChatPane, tab *ChatTab, t *Thread, cur string) []slashCommandOption {
	if tab == nil {
		return nil
	}
	q, ok := composerCommandQueryFor(cur)
	if !ok {
		return nil
	}
	if q.Trigger == "/" && tab.pendingSwitch == nil && tab.edit == nil {
		provider := Provider("")
		if t != nil {
			provider = t.Provider
		} else {
			provider = tab.NewProvider
		}
		if provider != "" {
			if t != nil {
				if a.isGoalCommandForThread(t, cur) {
					return nil
				}
			} else if a.isGoalCommandForProvider(provider, a.newTabCommandWorkDir(tab), cur) {
				return nil
			}
		}
	}
	return filterSlashCommands(a.slashCommandsForThread(pane, tab, t), cur)
}

func (a *App) applySlashCommandOption(pane *ChatPane, tab *ChatTab, composerSig *ui.Signal[string], opt slashCommandOption) {
	a.focusPane(pane)
	if opt.LocalAction != nil {
		opt.LocalAction()
		return
	}
	trigger := normalizeCommandTrigger(opt.Trigger)
	next := trigger + opt.Name + " "
	if trigger == "@" && composerSig != nil {
		cur := composerSig.Peek()
		if q, ok := composerCommandQueryFor(cur); ok && q.Trigger == "@" {
			next = cur[:q.Start] + trigger + opt.Name + " "
		}
	}
	if tab.newPromptSig != nil && composerSig == tab.newPromptSig {
		tab.NewPrompt = next
	} else {
		tab.ComposerInput = next
	}
	tab.slashDismissed = false
	if composerSig != nil {
		composerSig.Set(next)
	}
	a.markChat()
}

func (a *App) handleSlashMenuKey(pane *ChatPane, tab *ChatTab, t *Thread, composerSig *ui.Signal[string], k ui.TextKey) bool {
	if tab == nil || composerSig == nil || k.Mods != 0 {
		return false
	}
	cur := composerSig.Peek()
	if cur != tab.slashLastInput {
		tab.slashLastInput = cur
		tab.slashDismissed = false
		if tab.slashSelSig != nil {
			tab.slashSelSig.Set(0)
		}
	}
	if tab.slashDismissed {
		return false
	}
	matches := a.activeSlashCommands(pane, tab, t, cur)
	if len(matches) == 0 {
		return false
	}
	if tab.slashSelSig == nil {
		tab.slashSelSig = ui.NewSignal(0)
	}
	switch k.Key {
	case ui.KeyDown:
		next := (tab.slashSelSig.Peek() + 1) % len(matches)
		tab.slashSelSig.Set(next)
		return true
	case ui.KeyUp:
		next := (tab.slashSelSig.Peek() - 1 + len(matches)) % len(matches)
		tab.slashSelSig.Set(next)
		return true
	case ui.KeyEscape:
		tab.slashDismissed = true
		a.markChat()
		return true
	case ui.KeyTab:
		idx := max(0, min(tab.slashSelSig.Peek(), len(matches)-1))
		a.applySlashCommandOption(pane, tab, composerSig, matches[idx])
		return true
	case ui.KeyEnter:
		idx := max(0, min(tab.slashSelSig.Peek(), len(matches)-1))
		opt := matches[idx]
		q, qok := composerCommandQueryFor(cur)
		isExact := qok && strings.EqualFold(strings.TrimSpace(cur[q.Start:]), normalizeCommandTrigger(opt.Trigger)+opt.Name)
		// If the user already typed the exact command name (e.g. "/review"),
		// allow Enter to submit directly; otherwise complete the highlighted
		// partial prefix (e.g. "/f" -> "/fork ").
		if opt.LocalAction != nil || !isExact {
			a.applySlashCommandOption(pane, tab, composerSig, opt)
			return true
		}
	}
	return false
}

func (a *App) renderSlashCommandMenu(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, composerSig *ui.Signal[string]) {
	if tab == nil || composerSig == nil {
		return
	}
	cur := composerSig.Get()
	if cur != tab.slashLastInput {
		tab.slashLastInput = cur
		tab.slashDismissed = false
	}
	if tab.slashDismissed {
		return
	}
	if _, ok := composerCommandQueryFor(cur); !ok {
		return
	}
	_ = a.sig.chatRev.Get()
	if t != nil {
		trackRev(&t.sessionRev)
	}
	matches := a.activeSlashCommands(pane, tab, t, cur)
	if len(matches) == 0 {
		return
	}
	if tab.slashSelSig == nil {
		tab.slashSelSig = ui.NewSignal(0)
	}
	selSig := tab.slashSelSig

	components.Card(pal).Key("slash-menu-"+tab.ID).Style(style.Width(style.Fill), style.Padding(6), style.Gap(2)).Children(func() {
		ui.Text(a.t("chat.slashCommands")).
			Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.Padding(2, 8))

		ui.ScrollView().Key("slash-scroll-"+tab.ID).Style(style.Width(style.Fill), style.MaxHeight(220)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				for idx, item := range matches {
					i := idx
					opt := item
					trigger := normalizeCommandTrigger(opt.Trigger)
					label := trigger + opt.Name
					row := ui.ButtonBase().Key(fmt.Sprintf("slash-opt-%s-%s-%s-%d", tab.ID, trigger, opt.Name, idx)).
						Label(label).
						Style(
							style.Width(style.Fill),
							style.Padding(6, 8),
							style.Radius(8),
							style.Justify(style.SpaceBetween),
							style.Align(style.Center),
							style.Gap(10),
							style.Cursor(style.CursorPointer),
							style.Background(func() style.Color {
								sel := selSig.Get()
								if sel < 0 || sel >= len(matches) {
									sel = 0
								}
								if sel == i {
									return pal.SurfaceHover
								}
								return style.Transparent
							}),
							style.Hover(style.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).
						OnHover(func(in bool) {
							if in {
								selSig.Set(i)
							}
						}).
						OnClick(func() {
							a.applySlashCommandOption(pane, tab, composerSig, opt)
						})
					row.Children(func() {
						ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Text(label).
								Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.NoShrink(true))
							if opt.Description != "" {
								ui.Text(opt.Description).
									Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
							}
						})
						if opt.InputHint != "" {
							ui.Text(opt.InputHint).
								Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(10.5), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
						}
					})
				}
			})
		})
	})
}
