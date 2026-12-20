package coveui

import (
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type botEditor struct {
	key, title, placeholder string
	draft                   *ui.Signal[string]
	readOnly                bool
	saved                   *ui.Signal[string]
	persist                 func(string, func())
}

func (a *App) renderBotFile(pal components.Palette, key, name string, draft *ui.Signal[string], stored string, persist func(string, func())) {
	a.renderBotReactiveFile(pal, key, name, draft, func() string { return stored }, persist)
}

// renderBotReactiveFile keeps a file editor or read-only viewer mounted across
// store refreshes by syncing storedFn into signals instead of rebuilding the widget,
// preserving internal TextArea scroll position and keyboard focus.
func (a *App) renderBotReactiveFile(pal components.Palette, key, name string, draft *ui.Signal[string], storedFn func() string, persist func(string, func())) {
	initial := ui.Untrack(storedFn)
	e := botEditor{key: key, title: name, placeholder: "# " + name, draft: draft, persist: persist}
	if draft == nil {
		e.readOnly = true
		e.draft = ui.NewSignal(initial)
		ui.Effect(func() {
			next := storedFn()
			if next != e.draft.Peek() {
				e.draft.Set(next)
			}
		})
	} else {
		e.saved = ui.NewSignal(initial)
		ui.Effect(func() {
			next := storedFn()
			prevSaved := e.saved.Peek()
			if next == prevSaved {
				return
			}
			e.saved.Set(next)
			if e.draft.Peek() == prevSaved {
				e.draft.Set(next)
			}
		})
	}
	a.renderBotEditor(pal, e, false)
}

func (a *App) renderBotPrompt(pal components.Palette, key string, draft *ui.Signal[string], label, placeholder string) {
	a.renderBotEditor(pal, botEditor{key: key, title: a.t(label), placeholder: a.t(placeholder), draft: draft}, false)
}

// Mount outside the inspector and form rebuilds so a Bot refresh can't dismiss the editor.
func (a *App) renderBotEditorModal(pal components.Palette, st *botsUIState) {
	components.Modal(pal, st.editorOpen, 920, "", func() {
		a.renderBotEditor(pal, st.editor, true)
	})
	ui.Watch(st.editorOpen.Get, func(open, _ bool) {
		if !open {
			st.editor = botEditor{}
		}
	})
}

func (a *App) renderBotEditor(pal components.Palette, e botEditor, expanded bool) {
	st := a.activeBotsState()
	key := e.key
	if expanded {
		key += "-expanded"
	}
	size := ui.Current().Size()
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(e.title).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
			if e.saved != nil {
				ui.Dynamic(func() {
					if e.draft.Get() != e.saved.Get() {
						ui.Text(a.t("bots.unsaved")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
					}
				})
			}
			ui.Box().Style(s.Grow(1))
			if !expanded {
				label := a.t("bots.expandEditor")
				components.IconButton(pal, label, icons.maximize, false).Key(key + "-expand").Tooltip(label).OnClick(func() {
					st.editor = e
					st.editorOpen.Set(true)
				})
			}
			if e.persist != nil {
				save := func() {
					value := e.draft.Peek()
					if value == e.saved.Peek() {
						return
					}
					e.persist(value, func() {
						e.saved.Set(value)
						a.showToast(a.tf("bots.toastSavedFile", map[string]any{"file": e.title}))
					})
				}
				ui.Shortcut(ui.Cmd, ui.KeyS, save)
				components.PrimaryButton(pal, a.t("common.save"), icons.check).Key(key + "-save").
					Tooltip(ui.ShortcutText(ui.Cmd, ui.KeyS)).
					Disabled(func() bool { return e.draft.Get() == e.saved.Get() }).OnClick(save)
			}
			if expanded {
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key(key + "-close").OnClick(func() { st.editorOpen.Set(false) })
			}
		})
		area := components.TextArea(pal, key, e.draft, e.placeholder).ReadOnly(e.readOnly)
		area.Style(s.LineHeight(1.5), s.Padding(12))
		if e.saved != nil || e.readOnly {
			area.Style(s.Font(pal.EffectiveMonoFont()))
		}
		switch {
		case expanded:
			area.Lines(0, 0).Style(s.Height(func() float32 {
				return size.Get().Height*0.8 - 80
			}), s.FontSize(14))
			area.AutoFocus()
		case e.saved != nil || e.readOnly:
			ui.Watch(func() int {
				return min(16, max(12, int(size.Get().Height/52)))
			}, func(lines, _ int) { area.Lines(lines, lines) })
		default:
			area.Lines(6, 12).Style(s.MaxHeight(func() float32 {
				return max(150, size.Get().Height-400)
			}))
		}
	})
}
