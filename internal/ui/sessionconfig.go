package coveui

import (
	"context"

	"cove/internal/components"
	"cove/internal/core"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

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
