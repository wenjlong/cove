package coveui

import (
	"strings"

	"cove/internal/bots"
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderBotWorkerStage(pal components.Palette, host botHost, b *bots.Bot, w *bots.BotWorker) {
	st := a.botsStateForHost(host)
	_, canMove := host.(botMoveWorkerHost)
	botID, workerID := b.ID, w.ID
	scrollKey := "wk:" + botID + ":" + workerID

	lookupWorker := func() (*bots.Bot, *bots.BotWorker) {
		curBot := host.botByID(botID)
		if curBot == nil {
			return nil, nil
		}
		for i := range curBot.Workers {
			if curBot.Workers[i].ID == workerID {
				return curBot, &curBot.Workers[i]
			}
		}
		return curBot, nil
	}

	ui.Dynamic(func() {
		watchBotHost(host)
		curBot, curWk := lookupWorker()
		if curBot == nil || curWk == nil {
			return
		}
		ownerChatTitle := a.t("bots.homeChatTitle")
		for _, ch := range curBot.Chats {
			if ch.ID == curWk.ChatID {
				ownerChatTitle = a.botChatTitleLabel(ch.Title)
				break
			}
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.Padding(0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
				components.GhostButton(pal, "← "+ownerChatTitle, nil, pal.TextSecondary, false).Key("wk-back-chat").OnClick(func() {
					a.openBotChatOnHost(host, curBot.ID, curWk.ChatID)
				})
				ui.Text(curWk.Title).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				components.Badge(pal.SurfaceMuted, pal.TextSecondary, curWk.RepoName+" · "+curWk.Branch)
				if canMove {
					components.SecondaryButton(pal, a.t("bots.moveToChat"), nil).Key("wk-hdr-move").OnClick(func() {
						a.openMoveWorktreeModal(curBot.ID, curWk.ID)
					})
				}
			})
		})
	})

	const workerHdrID = "__worker_header__"
	a.renderBotTranscriptList(pal, host, scrollKey, func() []string {
		watchBotHost(host)
		_, curWk := lookupWorker()
		if curWk == nil {
			return nil
		}
		ids := make([]string, 0, 1+len(curWk.Messages))
		ids = append(ids, workerHdrID)
		for _, wm := range curWk.Messages {
			ids = append(ids, wm.ID)
		}
		return ids
	}, func(rowID string) {
		if rowID == workerHdrID {
			ui.Dynamic(func() {
				watchBotHost(host)
				curBot, curWk := lookupWorker()
				if curBot == nil || curWk == nil {
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					components.Inset(pal).Style(s.Padding(9, 12)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							ui.Text(a.tf("bots.workerBanner", map[string]any{"bot": curBot.Name, "branch": curWk.Branch})).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
							ui.Text(curWk.AgentLabel).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted))
						})
					})
					if curWk.Summary != "" {
						ui.Text(curWk.Summary).Selectable().Style(s.FontSize(13), s.TextColor(pal.Text))
					}
				})
			})
			return
		}
		a.renderBotMessageRow(pal, host, rowID, func() (*bots.Bot, bots.BotMessage, string, bool) {
			curBot, curWk := lookupWorker()
			if curBot == nil || curWk == nil {
				return nil, bots.BotMessage{}, "", false
			}
			for _, wm := range curWk.Messages {
				if wm.ID == rowID {
					return curBot, wm, curWk.WorktreePath, true
				}
			}
			return nil, bots.BotMessage{}, "", false
		})
	})

	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
			components.ComposerSurface(pal).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					area := ui.TextAreaBase(st.composerDraft)
					area.
						Placeholder(a.tf("bots.workerPlaceholder", map[string]any{"id": workerID})).
						Lines(2, 5).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key != ui.KeyEnter {
								return false
							}
							if k.Mods == ui.Cmd {
								selStart, selEnd := area.TextSelection()
								area.ReplaceText(selStart, selEnd, "\n")
								return true
							}
							if k.Mods != 0 {
								return false
							}
							a.sendBotWorkerPrompt(botID, workerID)
							return true
						}).
						Key("bots-wk-composer").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))
					ui.Dynamic(func() {
						watchBotHost(host)
						curBot, curWk := lookupWorker()
						if curBot == nil || curWk == nil {
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
								ui.Icon(icons.branch).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
								ui.Text(curWk.RepoName+"/"+curWk.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
								ui.Text("· "+a.botPermissionLabel(curBot.PermissionMode)).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
							})
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								wkRunKey := a.botRunKey(botViewWorker, workerID)
								if host.isRunActive(wkRunKey) {
									components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).Key("bots-wk-stop").OnClick(func() {
										host.cancelWorker(botID, workerID)
									})
								} else {
									components.Keycap(pal, "↵", false)
									components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("bots-wk-send").OnClick(func() {
										a.sendBotWorkerPrompt(botID, workerID)
									})
								}
							})
						})
					})
				})
			})
		})
	})
}

func (a *App) renderBotGroupStage(pal components.Palette, host botHost, g *bots.BotGroup) {
	st := a.botsStateForHost(host)
	_, canMention := host.(botMentionHost)
	modeHost, canEditMode := host.(botGroupModeEditHost)
	groupID := g.ID
	scrollKey := "grp:" + groupID

	lookupGroup := func() (*bots.BotGroup, []*bots.Bot) {
		cur := host.groupByID(groupID)
		if cur == nil {
			return nil, nil
		}
		var mems []*bots.Bot
		for _, mid := range cur.MemberBotIDs {
			if mb := host.botByID(mid); mb != nil {
				mems = append(mems, mb)
			}
		}
		return cur, mems
	}

	ui.Dynamic(func() {
		watchBotHost(host)
		curGrp, _ := lookupGroup()
		if curGrp == nil {
			return
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.Padding(0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text("# "+curGrp.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.tf("bots.groupMembers", map[string]any{"count": len(curGrp.MemberBotIDs)}))
			})
			modeLabel := a.t("bots.groupModeMention")
			if curGrp.ReplyMode != "" && curGrp.ReplyMode != "mention" {
				modeLabel = a.t("bots.groupModeCoordinator")
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				if canEditMode {
					components.SecondaryButton(pal, modeLabel, nil).Key("grp-mode-" + curGrp.ID).OnClick(func() {
						next := "mention"
						if curGrp.ReplyMode == "mention" && len(curGrp.MemberBotIDs) > 0 {
							next = curGrp.MemberBotIDs[0]
						}
						if err := modeHost.setGroupReplyMode(curGrp.ID, next); err != nil {
							a.showToast(err.Error())
						}
						markBotHost(host)
					})
				} else {
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, modeLabel)
				}
				components.GhostButton(pal, a.t("bots.deleteGroup"), icons.trash, pal.Danger, false).Key("grp-delete-" + curGrp.ID).OnClick(func() {
					a.openDeleteGroupConfirm(curGrp)
				})
			})
		})
	})

	a.renderBotTranscriptList(pal, host, scrollKey, func() []string {
		watchBotHost(host)
		curGrp, _ := lookupGroup()
		if curGrp == nil {
			return nil
		}
		ids := make([]string, len(curGrp.Messages))
		for i, m := range curGrp.Messages {
			ids[i] = m.ID
		}
		return ids
	}, func(msgID string) {
		ui.DynamicOn(func() botMsgSnapshot {
			watchBotHost(host)
			curGrp, _ := lookupGroup()
			if curGrp == nil {
				return botMsgSnapshot{id: msgID}
			}
			for _, m := range curGrp.Messages {
				if m.ID == msgID {
					return a.snapshotBotMessage(host, host.botByID(m.BotID), m)
				}
			}
			return botMsgSnapshot{id: msgID}
		}, func(_ botMsgSnapshot) {
			curGrp, _ := lookupGroup()
			if curGrp == nil {
				return
			}
			for _, m := range curGrp.Messages {
				if m.ID != msgID {
					continue
				}
				if m.Kind == "user" {
					a.renderBotMessage(pal, host, &bots.Bot{}, m, "")
					return
				}
				mb := host.botByID(m.BotID)
				speakerName := m.BotID
				speakerProv := ""
				speakerAvatar := "whale"
				if mb != nil {
					speakerName = mb.Name
					speakerProv = mb.Provider
					speakerAvatar = mb.Avatar
				}
				ui.Column().Key("gmsg-"+m.ID).Group().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Start)).Children(func() {
						ui.ButtonBase().Key("gmsg-spk-"+m.ID).Label("@"+speakerName).Style(
							s.Align(s.Center), s.Justify(s.Start), s.Gap(7), s.Cursor(s.CursorPointer), s.Padding(2, 6, 2, 2), s.Radius(8),
							s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
						).OnClick(func() {
							a.appendBotMentionToken(st, speakerName)
						}).Children(func() {
							a.renderBotAvatar(pal, speakerAvatar, 20, nil)
							ui.Text(speakerName).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
							if speakerProv != "" {
								components.Badge(pal.SurfaceMuted, pal.TextMuted, speakerProv)
							}
						})
					})
					m.Text = a.botMessageText(host, m)
					if m.Streaming && st.questions[m.ID] == nil && strings.TrimSpace(m.Text) == "" {
						ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(0, 0, 0, 27)).Children(func() {
							ui.Spinner().Style(s.FontSize(11), s.TextColor(pal.TextMuted))
							ui.Text(a.t("status.running")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
					} else if strings.TrimSpace(m.Text) != "" {
						ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 27), s.Gap(6)).Children(func() {
							if m.Failed {
								ui.Text(m.Text).Selectable().Style(s.FontSize(13), s.TextColor(pal.Danger))
							} else {
								a.renderBotMarkdown(host, mb, "", m.Text)
							}
							if !m.Streaming {
								a.renderBotMessageCopyAction(pal, "bot-grp-"+m.ID, m.Text, false)
							}
						})
					}
					a.renderBotQuestions(pal, host, m.ID)
					if mb != nil && m.ItemRef != "" {
						for _, item := range mb.Items {
							if item.ID == m.ItemRef {
								ui.Box().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 27)).Children(func() {
									a.renderInlineBotItemCard(pal, host, mb, item)
								})
								break
							}
						}
					}
				})
				return
			}
		})
	})

	// Pinned Group Composer + optional above-composer @mention autocomplete popup
	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(740), s.Gap(8)).Children(func() {
			if canMention {
				ui.Dynamic(func() {
					watchBotHost(host)
					curGrp, mems := lookupGroup()
					if curGrp == nil {
						return
					}
					a.renderBotGroupMentionMenu(pal, host, st, curGrp, mems)
				})
			}

			components.ComposerSurface(pal).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					area := ui.TextAreaBase(st.composerDraft)
					area.
						Placeholder(a.tf("bots.groupPlaceholder", map[string]any{"name": g.Name})).
						Lines(2, 5).
						OnTextKey(func(k ui.TextKey) bool {
							if canMention {
								_, mems := lookupGroup()
								if a.handleBotMentionKey(st, mems, k) {
									return true
								}
							}
							if k.Key != ui.KeyEnter {
								return false
							}
							if k.Mods == ui.Cmd {
								selStart, selEnd := area.TextSelection()
								area.ReplaceText(selStart, selEnd, "\n")
								return true
							}
							if k.Mods != 0 {
								return false
							}
							st.mentionForceOpen = false
							a.sendBotGroupPrompt(groupID)
							return true
						}).
						Key("bots-grp-composer").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))

					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						if canMention {
							ui.Dynamic(func() {
								draft := st.composerDraft.Get()
								watchBotHost(host)
								curGrp, mems := lookupGroup()
								if curGrp == nil {
									return
								}
								mentioned, isAll := bots.ExtractMentionedBots(mems, draft)
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.Grow(1), s.MinWidth(0)).Children(func() {
									components.GhostButton(pal, "@ "+a.t("bots.mentionTrigger"), nil, pal.TextSecondary, st.mentionForceOpen).
										Key("grp-at-trigger-" + curGrp.ID).
										OnClick(func() {
											st.mentionForceOpen = !st.mentionForceOpen
											st.mentionDismissed = false
											st.mentionSel.Set(0)
											markBotHost(host)
										})
									if isAll {
										components.RemovableChip(pal, "grp-chip-all", "@"+a.t("bots.mentionAll"), icons.closeX).OnClick(func() {
											a.removeBotMentionToken(st, "all")
											a.removeBotMentionToken(st, a.t("bots.mentionAll"))
										})
									} else if len(mentioned) > 0 {
										for _, mb := range mentioned {
											targetName := mb.Name
											targetSlug := mb.Slug
											chip := ui.ButtonBase().Key("grp-chip-"+mb.ID).Label("@"+targetName).Style(
												s.Padding(3, 8, 3, 5), s.Radius(components.RadiusPill),
												s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
												s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
												s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
											).OnClick(func() {
												a.removeBotMentionToken(st, targetName)
												a.removeBotMentionToken(st, targetSlug)
											})
											chip.Children(func() {
												a.renderBotAvatar(pal, mb.Avatar, 16, nil)
												ui.Text("@"+targetName).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
												ui.Icon(icons.closeX).Style(s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
											})
										}
									}
								})
							})
						} else {
							ui.Box().Style(s.Grow(1))
						}

						ui.Dynamic(func() {
							watchBotHost(host)
							curGrp, _ := lookupGroup()
							if curGrp == nil {
								return
							}
							anyStreaming := false
							for _, mid := range curGrp.MemberBotIDs {
								if host.isRunActive(a.botRunKey(botViewGroup, curGrp.ID+":"+mid)) {
									anyStreaming = true
									break
								}
							}
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								if anyStreaming && !host.isRemote() {
									components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).Key("bots-grp-stop").OnClick(func() {
										for _, mid := range curGrp.MemberBotIDs {
											a.cancelBotRun(a.botRunKey(botViewGroup, curGrp.ID+":"+mid))
										}
									})
								} else {
									components.Keycap(pal, "↵", false)
									components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("bots-grp-send").OnClick(func() {
										st.mentionForceOpen = false
										a.sendBotGroupPrompt(curGrp.ID)
									})
								}
							})
						})
					})
				})
			})
		})
	})
}
