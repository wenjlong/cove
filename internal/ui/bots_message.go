package coveui

import (
	"fmt"
	"strings"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// renderBotMarkdown always resolves workdir and options through the active
// botHost so remote Markdown can never touch the local filesystem or workspace.
func (a *App) renderBotMarkdown(host botHost, b *bots.Bot, workdir, text string) {
	if host == nil {
		return
	}
	if workdir == "" && b != nil {
		workdir = host.markdownWorkdir(b)
	}
	source := &Thread{WorktreePath: workdir}
	if !host.isRemote() {
		// Keep retained links and nested image blocks scoped to the sender, even after a tab switch.
		defer a.bindRenderMarkdownContext(nil, source, &a.MarkdownOpts)()
	}
	opts := host.markdownOptions(a, source)
	markdown.View(text, opts).Style(s.FontWeight(components.WeightRegular))
}

func (a *App) botMessageText(host botHost, m bots.BotMessage) string {
	if _, ok := host.(botQuestionsHost); !ok {
		return m.Text
	}
	st := a.botsStateForHost(host)
	if st != nil {
		if q := st.questions[m.ID]; q != nil {
			msg := Message{LiveQuestions: q.cards}
			return msg.withoutQuestionEcho(m.Text, len(m.Text))
		}
	}
	return m.Text
}

func (q *botQuestions) reply(card *QuestionCardState, answers []agent.QuestionAnswer) bool {
	if card.Submitted || card.Skipped {
		return false
	}
	if !card.ReplyAsMessage {
		return card.Responder.Reply(answers) || !card.Responder.Pending()
	}
	if answers == nil {
		card.Skipped = true
		return true
	}
	text := agent.FormatAsyncReply(card.Questions, answers)
	if strings.TrimSpace(text) == "" {
		return false
	}
	// Queue until the turn finishes so an optional answer cannot interrupt a blocking request.
	if q.send == nil {
		q.queued = append(q.queued, text)
	} else if !q.send(text) {
		return false
	}
	card.Submitted = true
	return true
}

func (a *App) renderBotQuestions(pal components.Palette, host botHost, msgID string) {
	if _, ok := host.(botQuestionsHost); !ok {
		return
	}
	st := a.botsStateForHost(host)
	q := st.questions[msgID]
	if q == nil {
		return
	}
	for _, card := range q.cards {
		reply := func(answers []agent.QuestionAnswer) {
			if q.reply(card, answers) {
				markBotHost(host)
			}
		}
		a.questionForm(pal, "bot-"+msgID, card.ID, nil, card, true, questionActions{
			focus:  func() {},
			submit: func() { reply(card.questionAnswers()) },
			cancel: func() { reply(nil) },
		})
	}
}

// renderBotMessageRow mounts a transcript row for msgID. Assistant messages
// keep their outer column and collapsible worklog toggle ButtonBase mounted
// across streaming deltas so hover highlight and HoverTransition stay stable
// instead of flickering on every thinking/tool/text update.
func (a *App) renderBotMessageRow(pal components.Palette, host botHost, msgID string, lookup func() (*bots.Bot, bots.BotMessage, string, bool)) {
	kindMemo := ui.NewMemo(func() string {
		watchBotHost(host)
		_, m, _, ok := lookup()
		if !ok {
			return "__missing"
		}
		switch m.Kind {
		case bots.MessageKindContextReset, "origin", "blocked", "offer_connect", "offer_create_bot", "user":
			return m.Kind
		default:
			return "assistant"
		}
	})

	ui.DynamicOn(kindMemo.Get, func(kind string) {
		if kind == "__missing" {
			return
		}
		if kind != "assistant" {
			ui.DynamicOn(func() botMsgSnapshot {
				watchBotHost(host)
				curBot, m, _, ok := lookup()
				if !ok {
					return botMsgSnapshot{id: msgID}
				}
				return a.snapshotBotMessage(host, curBot, m)
			}, func(_ botMsgSnapshot) {
				curBot, m, workdir, ok := lookup()
				if !ok || curBot == nil {
					return
				}
				a.renderBotMessage(pal, host, curBot, m, workdir)
			})
			return
		}

		// Keep the assistant row container and worklog toggle mounted outside the
		// per-delta body DynamicOn so streaming updates never recreate the toggle.
		ui.Column().Key("amsg-"+msgID).Group().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.DynamicOn(func() botTriggerSnapshot {
				watchBotHost(host)
				_, m, _, ok := lookup()
				if !ok {
					return botTriggerSnapshot{}
				}
				triggerKind, triggerLabel, _ := m.ResolveTrigger(a.botMessageText(host, m))
				return botTriggerSnapshot{
					locale:       a.sig.locale.Get(),
					triggerKind:  triggerKind,
					triggerLabel: triggerLabel,
					createdAt:    m.CreatedAt.UnixNano(),
				}
			}, func(ts botTriggerSnapshot) {
				_, m, _, ok := lookup()
				if !ok {
					return
				}
				a.renderBotTriggerHeader(pal, "bot", m, ts.triggerKind, ts.triggerLabel)
			})

			a.renderBotWorkStatusReactive(pal, msgID, func() { watchBotHost(host) }, func() (bots.BotMessage, bool) {
				_, m, _, ok := lookup()
				return m, ok
			})

			a.renderBotTimelineGroupsReactive(pal, msgID, func() { watchBotHost(host) }, func() (bots.BotMessage, string, string, string, bool) {
				_, m, workdir, ok := lookup()
				if !ok {
					return bots.BotMessage{}, "", "", "", false
				}
				rawText := a.botMessageText(host, m)
				_, _, bodyText := m.ResolveTrigger(rawText)
				return m, rawText, bodyText, workdir, true
			}, func(groupKey string, isFirst bool) bool {
				st := a.botsStateForHost(host)
				return isBotWorklogGroupExpanded(st.expandedWorklog, msgID, groupKey, isFirst)
			}, func(groupKey string, isFirst bool) {
				st := a.botsStateForHost(host)
				if st.expandedWorklog == nil {
					st.expandedWorklog = map[string]bool{}
				}
				toggleBotWorklogGroupExpanded(st.expandedWorklog, msgID, groupKey, isFirst)
				if st.transcriptHold != nil {
					st.transcriptHold()
				}
				markBotHost(host)
			}, func(prose, workdir string) {
				curBot, _, _, ok := lookup()
				if !ok || curBot == nil {
					return
				}
				a.renderBotMarkdown(host, curBot, workdir, prose)
			})

			ui.DynamicOn(func() botAssistantBodySnapshot {
				watchBotHost(host)
				curBot, m, workdir, ok := lookup()
				if !ok || curBot == nil {
					return botAssistantBodySnapshot{}
				}
				return a.snapshotBotAssistantBody(host, curBot, m, workdir)
			}, func(snap botAssistantBodySnapshot) {
				curBot, m, workdir, ok := lookup()
				if !ok || curBot == nil {
					return
				}
				a.renderBotAssistantTail(pal, host, curBot, m, snap.bodyText, snap.tailText, workdir)
			})
		})
	})
}

func (a *App) renderBotAssistantTail(pal components.Palette, host botHost, b *bots.Bot, m bots.BotMessage, fullBodyText, tailText, workdir string) {
	if strings.TrimSpace(tailText) != "" {
		if m.Failed {
			ui.Text(tailText).Selectable().Style(s.FontSize(13), s.TextColor(pal.Danger))
		} else {
			a.renderBotMarkdown(host, b, workdir, tailText)
		}
	}
	a.renderBotQuestions(pal, host, m.ID)
	if !m.Streaming && strings.TrimSpace(fullBodyText) != "" {
		a.renderBotMessageCopyAction(pal, "bot-msg-"+m.ID, fullBodyText, false)
	}
	if m.WorkerRef != "" {
		_, canMove := host.(botMoveWorkerHost)
		for _, wk := range b.Workers {
			if wk.ID != m.WorkerRef {
				continue
			}
			w := wk
			components.Card(pal).Style(s.Padding(10, 14)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1)).Children(func() {
							ui.Icon(icons.branch).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
							ui.Text("Worker · "+w.ID).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						})
						ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
							if canMove {
								components.GhostButton(pal, a.t("bots.moveShort"), nil, pal.TextSecondary, false).Key("wkcard-move-" + m.ID + "-" + w.ID).OnClick(func() {
									a.openMoveWorktreeModal(b.ID, w.ID)
								})
							}
							components.SecondaryButton(pal, a.t("bots.stepIn"), nil).Key("wkcard-step-" + m.ID + "-" + w.ID).OnClick(func() {
								a.openBotWorker(b.ID, w.ID)
							})
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(w.RepoName+" · "+w.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
						ui.Text(fmt.Sprintf("+%d -%d", w.Added, w.Removed)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.Success), s.NoShrink(true))
					})
				})
			})
			break
		}
	}
	if m.ItemRef != "" {
		for _, item := range b.Items {
			if item.ID == m.ItemRef {
				a.renderInlineBotItemCard(pal, host, b, item)
				break
			}
		}
	}
}

func (a *App) renderBotContextResetDivider(pal components.Palette, keyPrefix string, m bots.BotMessage) {
	ui.Row().Key(keyPrefix+"ctx-reset-"+m.ID).Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(6, 0),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.Height(1), s.Background(pal.BorderSubtle))
		ui.Row().Style(
			s.Align(s.Center), s.Gap(5), s.Padding(3, 10),
			s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted),
			s.BorderWidth(1), s.BorderColor(pal.BorderSubtle), s.NoShrink(true),
		).Children(func() {
			ui.Icon(icons.refresh).Style(s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
			ui.Text(a.t("bots.contextResetDivider")).Style(
				s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true),
			)
			if !m.CreatedAt.IsZero() {
				ui.Text("·").Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
				ui.Text(m.CreatedAt.Local().Format("15:04")).Style(
					s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true),
				)
			}
		})
		ui.Box().Style(s.Grow(1), s.Height(1), s.Background(pal.BorderSubtle))
	})
}
func (a *App) renderBotMessage(pal components.Palette, host botHost, b *bots.Bot, m bots.BotMessage, workdir string) {
	switch m.Kind {
	case bots.MessageKindContextReset:
		a.renderBotContextResetDivider(pal, "bot-", m)
	case "origin":
		components.Inset(pal).Style(s.Padding(8, 12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					components.Badge(pal.Surface, pal.Text, m.Channel)
					ui.Text(fmt.Sprintf("%s · %s", m.Sender, m.AuthStatus)).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
				})
			})
		})
	case "blocked":
		ui.Row().Key("blk-"+m.ID).Style(
			s.Width(s.Fill), s.Padding(10, 14), s.Radius(14), s.Background(pal.DangerBg),
			s.BorderWidth(1), s.BorderColor(pal.Danger), s.Gap(8), s.Align(s.Start),
		).Children(func() {
			ui.Icon(icons.shield).Style(s.FontSize(14), s.TextColor(pal.Danger), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(a.t("bots.blockedTitle")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Danger))
				if !m.CanApproveSender() {
					ui.Text(m.Text).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
					return
				}
				ui.Text(a.botConnectorName(m.ConnectorKind)+" · "+m.SenderID).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
				if _, ok := bots.CheckSender(b, string(m.ConnectorKind), m.SenderID, m.Sender); ok {
					ui.Text(a.t("bots.senderAllowed")).Style(s.FontSize(12), s.TextColor(pal.Success))
				} else {
					components.SecondaryButton(pal, a.t("bots.allowSender"), nil).Key("allow-" + b.ID + "-" + m.ID).OnClick(func() {
						host.allowBlockedSender(b.ID, m.ID, string(m.ConnectorKind), m.SenderID, m.Sender, nil)
					})
				}
			})
		})
	case "offer_connect":
		if _, ok := host.(botInlineOffersHost); ok {
			a.renderInlineOfferConnectCard(pal, b, m)
		}
	case "offer_create_bot":
		if _, ok := host.(botInlineOffersHost); ok {
			a.renderInlineCreateBotOfferCard(pal, b, m)
		}
	case "user":
		ui.Column().Key("umsg-"+m.ID).Group().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(4)).Children(func() {
			if m.Sender != "" {
				ui.Text(a.botSenderLabel(m.Sender)).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			}
			if len(m.Attachments) > 0 {
				ui.Row().Style(s.MaxWidth(s.Percent(82)), s.Justify(s.End)).Children(func() {
					a.renderAttachmentStrip(pal, "umsg-att-"+m.ID, botAttachmentsFromPaths(m.Attachments), false, nil)
				})
			}
			if strings.TrimSpace(m.Text) != "" {
				ui.Box().Style(
					s.MaxWidth(s.Percent(82)), s.Padding(10, 14), s.Radius(18),
					s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
				).Children(func() {
					ui.Text(m.Text).Selectable().Style(s.FontSize(13), s.TextColor(pal.Text))
				})
				a.renderBotMessageCopyAction(pal, "bot-user-"+m.ID, m.Text, true)
			}
		})
	default:
		ui.Column().Key("amsg-"+m.ID).Group().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			rawText := a.botMessageText(host, m)
			triggerKind, triggerLabel, bodyText := m.ResolveTrigger(rawText)
			a.renderBotTriggerHeader(pal, "bot", m, triggerKind, triggerLabel)
			st := a.botsStateForHost(host)
			if st.expandedWorklog == nil {
				st.expandedWorklog = map[string]bool{}
			}
			tailText := a.renderBotTimelineStatic(pal, m, rawText, bodyText, workdir, st.expandedWorklog, func() {
				if st.transcriptHold != nil {
					st.transcriptHold()
				}
				markBotHost(host)
			}, func(prose string) {
				a.renderBotMarkdown(host, b, workdir, prose)
			})
			a.renderBotAssistantTail(pal, host, b, m, bodyText, tailText, workdir)
		})
	}
}

// renderBotTriggerHeader draws a calm metadata pill + hairline divider above
// automated (scheduled/event) and Look-around assistant turns so consecutive
// background runs stay visually separated and localized without raw Markdown tags.
func (a *App) renderBotTriggerHeader(pal components.Palette, keyPrefix string, m bots.BotMessage, triggerKind, triggerLabel string) {
	if triggerKind == "" {
		return
	}
	var icon *ui.SVG
	label := strings.TrimSpace(triggerLabel)
	switch triggerKind {
	case bots.TriggerLookAround:
		icon = icons.refresh
		if label == "" {
			label = a.t("bots.trigger.lookAround")
		}
	default:
		icon = icons.schedule
		if label == "" {
			label = a.t("bots.trigger.automation")
		}
	}
	stamp := ""
	if !m.CreatedAt.IsZero() {
		stamp = quotaLocalTime(m.CreatedAt)
	}
	ui.Box().Key(keyPrefix+"-trig-"+m.ID).Style(s.Width(s.Fill), s.Padding(4, 0, 0, 0)).Children(func() {
		components.LabelledDivider(pal, "", icon, label, stamp)
	})
}

func (a *App) renderBotMessageCopyAction(pal components.Palette, copyKey, text string, isUser bool) {
	if strings.TrimSpace(text) == "" {
		return
	}
	c := ui.Current()
	// Subscribing to chatRev (bumped by markCopied) updates only the Copy -> Copied
	// morph without bumping botsRev or disturbing active text selection/scroll.
	ui.Dynamic(func() {
		_ = a.sig.chatRev.Get()
		_ = a.sig.locale.Get()
		copied := a.isCopied(copyKey)
		if isUser {
			ui.Row().Key("act-"+copyKey).Style(
				s.Padding(2, 0, 0, 0), s.Gap(2), s.Align(s.Center), s.NoShrink(true),
				s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1)), components.HoverTransition,
			).Children(func() {
				icon, label := icons.copyIcon, a.t("chat.copyMessage")
				if copied {
					icon, label = icons.check, a.t("common.copied")
				}
				components.IconButton(pal, label, icon, false).Key("copy-" + copyKey).OnClick(func() {
					c.WriteClipboard(text)
					a.markCopied(copyKey)
				})
			})
			return
		}
		ui.Row().Key("act-"+copyKey).Style(
			s.Gap(4), s.Align(s.Center), s.Opacity(0.48),
			s.GroupHover(s.Opacity(1)), s.Hover(s.Opacity(1)), components.HoverTransition,
		).Children(func() {
			attrs := []s.Attr{
				s.Padding(3, 7), s.Radius(7), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer),
				components.HoverTransition, components.PressScale(0.96),
			}
			if copied {
				attrs = append(attrs, s.Background(pal.SuccessBg))
			} else {
				attrs = append(attrs, s.Hover(s.Background(pal.SurfaceHover)))
			}
			btn := ui.ButtonBase().Key("copy-" + copyKey).Style(attrs...).Label(a.t("chat.copyResponse"))
			btn.Children(func() {
				ic, fg, lbl := icons.copyIcon, pal.TextMuted, a.t("chat.copyResponse")
				if copied {
					ic, fg, lbl = icons.check, pal.Success, a.t("common.copied")
				}
				ui.Icon(ic).Style(s.FontSize(11), s.TextColor(fg)).ContentTransition(ui.ContentTransition{})
				ui.Text(lbl).Style(s.FontSize(11), s.TextColor(fg), s.SingleLine(true))
			})
			btn.OnClick(func() {
				c.WriteClipboard(text)
				a.markCopied(copyKey)
			})
		})
	})
}
