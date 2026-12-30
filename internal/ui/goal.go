package coveui

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"cove/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Goal capability is adapter metadata from Catalog.Goal (Command/Controls).
func (t *Thread) supportsGoal() bool {
	if t == nil || t.goalUnsupported {
		return false
	}
	return goalCommandName(t.goalSupport) != ""
}

func (a *App) goalPrefix(p Provider, t *Thread) string {
	command := ""
	if t != nil {
		a.openGoalSupport(t)
		command = goalCommandName(t.goalSupport)
	}
	if command == "" {
		command = goalCommandName(a.goalSupportForProvider(p, ""))
	}
	if command == "" {
		command = "goal"
	}
	return "/" + command
}

func (a *App) canShowGoalToggle(tab *ChatTab, t *Thread) bool {
	_, installed := a.isCLIInstalled(t.Provider)
	return installed && tab.pendingSwitch == nil && tab.edit == nil && !(t.Provider == ProviderCodex && t.goalUnsupported)
}

// Keep the full command on the tab for queues, session changes and terminal
// handoff. Only the objective belongs in the editor's selection and clipboard.
func (a *App) goalEditorText(tab *ChatTab, t *Thread, draft *ui.Signal[string]) *ui.Signal[string] {
	editor := ui.NewSignal("")
	type parts struct{ prefix, body string }
	var current parts
	ui.Watch(func() parts {
		text := draft.Get()
		provider := tab.NewProvider
		if t != nil {
			provider = t.Provider
		}
		plain := parts{body: text}
		if !strings.HasPrefix(strings.TrimLeftFunc(text, unicode.IsSpace), "/") {
			return plain
		}
		a.sig.chatRev.Get()
		if t != nil {
			trackRev(&t.sessionRev)
			if !a.canShowGoalToggle(tab, t) {
				return plain
			}
		}
		isGoal := false
		if t != nil {
			isGoal = a.isGoalCommandForThread(t, text)
		} else {
			isGoal = a.isGoalCommandForProvider(provider, a.newTabCommandWorkDir(tab), text)
		}
		if !isGoal {
			return plain
		}
		body := goalBody(text)
		return parts{prefix: text[:len(text)-len(body)], body: body}
	}, func(v, _ parts) {
		current = v
		editor.Set(v.body)
	})
	ui.Watch(editor.Get, func(body, _ string) {
		if body == current.body {
			return
		}
		prefix := current.prefix
		if prefix != "" {
			// A typed goal command has no separator yet. Consume the next space or
			// supply one if the user starts entering the objective immediately.
			last, _ := utf8.DecodeLastRuneInString(prefix)
			first, _ := utf8.DecodeRuneInString(body)
			if !unicode.IsSpace(last) && !unicode.IsSpace(first) {
				prefix += " "
			}
		}
		draft.Set(prefix + body)
	})
	return editor
}

func goalBody(text string) string {
	name, _ := splitGoalPrompt(text)
	text = strings.TrimPrefix(strings.TrimLeftFunc(text, unicode.IsSpace), "/"+name)
	// Drop one separator, retaining indentation, line breaks and trailing spaces.
	if rest, ok := strings.CutPrefix(text, "\r\n"); ok {
		return rest
	}
	_, n := utf8.DecodeRuneInString(text)
	return text[n:]
}

func (a *App) renderGoalToggle(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, provider Provider, draft *ui.Signal[string], area *ui.TextAreaElement, surface ui.Element) {
	ui.Dynamic(func() {
		active := false
		if t != nil {
			active = a.isGoalCommandForThread(t, draft.Get())
		} else {
			active = a.isGoalCommandForProvider(provider, a.newTabCommandWorkDir(tab), draft.Get())
		}
		label := a.t("goal.mode")
		if provider == ProviderDroid {
			label = a.t("goal.missions")
		} else if !active && t != nil && !t.supportsGoal() {
			label = a.t("goal.check")
		}
		key := "goal-" + pane.ID + "-" + tab.ID
		toggle := func() {
			a.focusPane(pane)
			text := draft.Peek()
			if active {
				text = goalBody(text)
				draft.Set(text)
			} else {
				draft.Set(a.goalPrefix(provider, t) + " " + text)
			}
			area.Focus()
			end := len([]rune(text))
			area.SetTextSelection(end, end)
		}
		if !active {
			// Keep an existing draft removable if a capability disappears mid-edit.
			if t != nil && t.goalSupportLoaded && !t.supportsGoal() {
				return
			}
			components.IconButton(pal, label, icons.goal, false).Key(key).Tooltip(label).OnClick(toggle)
			return
		}
		chip := ui.Row().Key(key+"-chip").Style(style.Align(style.Center), style.Height(28), style.Radius(components.RadiusPill), style.Background(pal.SurfaceActive), style.NoShrink(true), style.Padding(0, 2, 0, 0))
		chip.Children(func() {
			if t == nil || provider == ProviderCodex {
				ui.Row().Style(style.Padding(0, 4, 0, 9), style.Align(style.Center), style.Gap(5)).Children(func() {
					ui.Icon(icons.goal).Style(style.FontSize(13), style.TextColor(pal.Text))
					ui.Text(label).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.SingleLine(true), style.TextColor(pal.Text))
				})
			} else {
				actions := a.t("goal.actions")
				components.GhostButton(pal, label, icons.goal, pal.Text, false).Key(key+"-actions").Label(actions).Tooltip(actions).
					Style(style.Height(28), style.Padding(0, 4, 0, 9), style.Radius(components.RadiusPill)).OnClick(func() {
					a.focusPane(pane)
					anchor := chip.Bounds()
					if top := surface.Bounds().Y; top >= 220 {
						anchor.Y = top
					}
					a.openSimplePicker("goal", pane, tab, anchor)
				})
			}
			remove := a.t("goal.exit")
			components.IconButton(pal, remove, icons.closeX, false).Key(key+"-remove").Tooltip(remove).
				Style(style.Width(24), style.Height(24), style.Radius(components.RadiusPill), style.TextColor(pal.TextSecondary)).OnClick(toggle)
		})
	})
}

func (a *App) sendGoalCommand(tab *ChatTab, t *Thread, text string) {
	a.openGoalSupport(t)
	if t.Provider != ProviderCodex {
		a.sendOrQueuePrompt(tab, t, text, nil, nil)
		return
	}
	if t.RunHandle == nil {
		if !a.engineTurnEligible(t) || !a.engineThreadActive(t) {
			a.sendOrQueuePrompt(tab, t, text, nil, nil)
			return
		}
		if a.engineThread(t) == nil {
			a.sendOrQueuePrompt(tab, t, text, nil, nil)
			return
		}
		key := t.goalControlKey(text)
		if key != "" {
			if t.pendingGoal != "" {
				return
			}
			t.pendingGoal = key
			bumpSig(t.goalRev)
		}
		ws := a.workspaceMutator()
		go func() {
			ok := ws.SteerThread(t.ID, text)
			a.postOnUI(func() {
				if a.threadByID(t.ID) != t {
					return
				}
				t.finishGoalControl(key)
				if !ok {
					a.toast(a.t("goal.failed"))
				}
			})
		}()
		return
	}
	// Goal controls must reach the live server even while a turn is running.
	// Never cancel the turn or resubmit the command if a live request fails.
	key := t.goalControlKey(text)
	if key != "" {
		if t.pendingGoal != "" {
			return
		}
		t.pendingGoal = key
		bumpSig(t.goalRev)
	}
	h := t.RunHandle
	go func() {
		ok := h.Steer(text, nil)
		a.postOnUI(func() {
			if t.RunHandle != h || a.threadByID(t.ID) != t {
				return
			}
			t.finishGoalControl(key)
			if !ok {
				a.toast(a.t("goal.failed"))
			}
		})
	}()
}

// A state change can arrive before the RPC reply. An older pause reply
// must not unlock a resume that the user has already requested.
func (t *Thread) finishGoalControl(key string) {
	if key != "" && key == t.pendingGoal {
		t.pendingGoal = ""
		bumpSig(t.goalRev)
	}
}
