package coveui

import (
	"context"
	"strconv"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/core"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) applySessionConfig(th *Thread, msg *Message, config *agent.SessionConfig) {
	if th == nil || config == nil {
		return
	}
	if updated, ok := a.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
		return ws.ApplyThreadSessionConfig(context.Background(), th.ID, *config)
	}); !ok {
		return
	} else {
		applyThreadSessionConfigView(th, updated)
		a.markThreadViewSynced(th.ID)
	}
	if agent.UsesWorkspaceModes(agent.Provider(th.Provider)) && len(config.Modes) > 0 {
		key := modelCatalogKey{th.Provider, a.effectiveWorkDir(th)}
		catalog := a.workspaceCatalog(key, a.CLIStatus[agent.Provider(th.Provider)])
		catalog.modes = config.Modes
		a.publishWorkspaceModesUpdated(th.Provider, key.workDir, th.ID)
	}
	if config.Mode != "" {
		th.SessionMode = config.Mode
	}
	if window := config.ContextWindow; window != nil && th.Provider == ProviderCodeBuddy && msg != nil && msg.Usage != nil {
		if size := th.ContextWindow; size > 0 {
			msg.Usage.ContextWindow = size
		} else if parsed, err := strconv.Atoi(window.Current); err == nil && parsed > 0 {
			msg.Usage.ContextWindow = parsed
		}
	}
	a.markChat()
}

func (a *App) renderContextWindowChoices(pal components.Palette, th *Thread) {
	trackRev(&th.sessionRev)
	window := th.ContextOptions
	if window == nil || len(window.Choices) < 2 {
		return
	}
	selected := th.ContextWindowID
	if selected == "" {
		selected = window.Current
	}
	components.MenuDivider(pal)
	ui.Text(a.t("picker.contextWindow")).
		Style(s.Padding(2, 4), s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true))
	ui.ScrollView().Key("context-window-scroll").Style(s.Width(s.Fill), s.MaxHeight(82)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, choice := range window.Choices {
				components.GhostButton(pal, choice.Label, nil, pal.Text, choice.Value == selected).
					Key("context-window-" + choice.Value).OnClick(func() {
					if updated, ok := a.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
						return ws.SetThreadContextWindow(context.Background(), th.ID, choice.Value)
					}); ok {
						th.ContextWindowID = updated.ContextWindowID
						a.markThreadViewSynced(th.ID)
						if a.engineBackedThread(th) {
							a.savePreferences()
						}
					}
					a.closeModelPicker()
					a.markChat()
				})
			}
		})
	})
}
