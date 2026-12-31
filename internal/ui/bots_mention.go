package coveui

import (
	"fmt"
	"strings"

	"cove/internal/bots"
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type botMentionOption struct {
	isAll       bool
	bot         *bots.Bot
	insertToken string // e.g. "all" or bot.Name
	label       string
	desc        string
	badge       string
}

func (a *App) botMentionCandidates(members []*bots.Bot, query string) []botMentionOption {
	q := strings.ToLower(strings.TrimSpace(query))
	var active []*bots.Bot
	for _, b := range members {
		if b != nil && !b.Paused {
			active = append(active, b)
		}
	}
	var out []botMentionOption
	if len(active) >= 2 {
		allLbl := a.t("bots.mentionAll")
		if q == "" || strings.Contains("all", q) || strings.Contains("everyone", q) ||
			strings.Contains(strings.ToLower(allLbl), q) || strings.Contains("全体", q) {
			out = append(out, botMentionOption{
				isAll:       true,
				insertToken: "all",
				label:       allLbl,
				desc:        a.tf("bots.mentionAllDesc", map[string]any{"count": len(active)}),
				badge:       "@all",
			})
		}
	}
	for _, b := range active {
		if q != "" &&
			!strings.Contains(strings.ToLower(b.Name), q) &&
			!strings.Contains(strings.ToLower(b.Slug), q) &&
			!strings.Contains(strings.ToLower(b.Provider), q) {
			continue
		}
		desc := strings.TrimSpace(b.Purpose)
		if desc == "" {
			desc = "@" + b.Slug
		}
		out = append(out, botMentionOption{
			bot:         b,
			insertToken: b.Name,
			label:       b.Name,
			desc:        desc,
			badge:       b.Provider,
		})
	}
	return out
}

// activeBotMentionQuery finds an unfinished trailing "@query" token in text.
// Supports bot names that include spaces (e.g. "PR 评审") while closing once a
// trailing space follows a completed mention.
func activeBotMentionQuery(text string, members []*bots.Bot) (int, string, bool) {
	atIdx := strings.LastIndexByte(text, '@')
	if atIdx < 0 {
		return 0, "", false
	}
	if atIdx > 0 {
		prev := text[atIdx-1]
		if prev != ' ' && prev != '\t' && prev != '\n' {
			return 0, "", false
		}
	}
	after := text[atIdx+1:]
	if strings.ContainsAny(after, "\n\r") {
		return 0, "", false
	}
	if after == "" {
		return atIdx, "", true
	}
	if !strings.Contains(after, " ") {
		return atIdx, after, true
	}
	// If there is a space, keep the popup open only while `after` is still a
	// strict prefix of a member Bot's name (so "@PR 评" matches "PR 评审", while
	// "@PR 评审 hello" cleanly closes the popup).
	lowAfter := strings.ToLower(after)
	for _, b := range members {
		if b == nil || b.Paused {
			continue
		}
		lowName := strings.ToLower(b.Name)
		if strings.HasPrefix(lowName, lowAfter) && len(lowAfter) <= len(lowName) {
			return atIdx, after, true
		}
	}
	return 0, "", false
}

func (a *App) applyBotMentionOption(st *botsUIState, members []*bots.Bot, opt botMentionOption) {
	cur := st.composerDraft.Peek()
	insert := "@" + opt.insertToken + " "
	if start, _, ok := activeBotMentionQuery(cur, members); ok {
		st.composerDraft.Set(cur[:start] + insert)
	} else {
		a.appendBotMentionToken(st, opt.insertToken)
	}
	st.mentionForceOpen = false
	st.mentionDismissed = true
	st.mentionSel.Set(0)
	a.markBots()
}

func (a *App) appendBotMentionToken(st *botsUIState, token string) {
	cur := st.composerDraft.Peek()
	mention := "@" + token
	if strings.Contains(strings.ToLower(cur), strings.ToLower(mention)) {
		return
	}
	if cur == "" {
		st.composerDraft.Set(mention + " ")
	} else if strings.HasSuffix(cur, " ") || strings.HasSuffix(cur, "\n") {
		st.composerDraft.Set(cur + mention + " ")
	} else {
		st.composerDraft.Set(cur + " " + mention + " ")
	}
}

func (a *App) removeBotMentionToken(st *botsUIState, token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	cur := st.composerDraft.Peek()
	needle := strings.ToLower("@" + token)
	for {
		low := strings.ToLower(cur)
		idx := strings.Index(low, needle)
		if idx < 0 {
			break
		}
		end := idx + len(needle)
		if end < len(cur) && cur[end] == ' ' {
			end++
		}
		cur = cur[:idx] + cur[end:]
	}
	st.composerDraft.Set(strings.TrimLeft(cur, " "))
}

func (a *App) handleBotMentionKey(st *botsUIState, members []*bots.Bot, k ui.TextKey) bool {
	if k.Mods != 0 {
		return false
	}
	cur := st.composerDraft.Peek()
	_, query, byAt := activeBotMentionQuery(cur, members)
	open := st.mentionForceOpen || (byAt && !st.mentionDismissed)
	if !open {
		return false
	}
	matches := a.botMentionCandidates(members, query)
	if len(matches) == 0 {
		return false
	}
	switch k.Key {
	case ui.KeyDown:
		next := (st.mentionSel.Peek() + 1) % len(matches)
		st.mentionSel.Set(next)
		return true
	case ui.KeyUp:
		next := (st.mentionSel.Peek() - 1 + len(matches)) % len(matches)
		st.mentionSel.Set(next)
		return true
	case ui.KeyEscape:
		st.mentionForceOpen = false
		st.mentionDismissed = true
		a.markBots()
		return true
	case ui.KeyTab, ui.KeyEnter:
		idx := max(0, min(st.mentionSel.Peek(), len(matches)-1))
		a.applyBotMentionOption(st, members, matches[idx])
		return true
	}
	return false
}

func (a *App) renderBotGroupMentionMenu(pal components.Palette, host botHost, st *botsUIState, g *bots.BotGroup, members []*bots.Bot) {
	cur := st.composerDraft.Get()
	watchBotHost(host)
	if cur != st.mentionLastInput {
		st.mentionLastInput = cur
		st.mentionDismissed = false
	}
	_, query, byAt := activeBotMentionQuery(cur, members)
	if !st.mentionForceOpen && (!byAt || st.mentionDismissed) {
		return
	}
	matches := a.botMentionCandidates(members, query)
	if len(matches) == 0 {
		return
	}
	selSig := st.mentionSel

	components.Card(pal).Key("bot-mention-menu-"+g.ID).Style(
		s.Width(s.Fill), s.Padding(6), s.Gap(2), s.Radius(14),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: pal.ShadowSoft}),
		components.PopoverUpTransition,
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(3, 8, 4, 8), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(a.t("bots.mentionTitle")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
			ui.Text(a.t("bots.mentionHint")).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted))
		})
		ui.ScrollView().Key("bot-mention-scroll-"+g.ID).Style(s.Width(s.Fill), s.MaxHeight(220)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for idx, item := range matches {
					i := idx
					opt := item
					row := ui.ButtonBase().Key(fmt.Sprintf("bot-mention-opt-%s-%d", g.ID, i)).
						Label("@"+opt.label).
						Style(
							s.Width(s.Fill), s.Padding(7, 10), s.Radius(9),
							s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(10),
							s.Cursor(s.CursorPointer),
							s.Background(func() s.Color {
								sel := selSig.Get()
								if sel < 0 || sel >= len(matches) {
									sel = 0
								}
								if sel == i {
									return pal.SurfaceHover
								}
								return s.Transparent
							}),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).
						OnHover(func(in bool) {
							if in {
								selSig.Set(i)
							}
						}).
						OnClick(func() {
							a.applyBotMentionOption(st, members, opt)
						})
					row.Children(func() {
						ui.Row().Style(s.Gap(9), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							if opt.isAll {
								ui.Box().Style(
									s.Width(22), s.Height(22), s.Radius(7), s.Background(pal.SurfaceMuted),
									s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
								).Children(func() {
									ui.Icon(icons.sparkles).Style(s.FontSize(12), s.TextColor(pal.Text))
								})
							} else if opt.bot != nil {
								a.renderBotAvatar(pal, opt.bot.Avatar, 22, nil)
							}
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(opt.label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
								if opt.desc != "" {
									ui.Text(opt.desc).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
								}
							})
						})
						if opt.badge != "" {
							components.Badge(pal.SurfaceMuted, pal.TextMuted, opt.badge)
						}
					})
				}
			})
		})
	})
}
