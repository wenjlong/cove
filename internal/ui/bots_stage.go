package coveui

import (
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ============================================================================
// CENTER STAGE: BOT CHAT / WORKTREE WORKER / BOT GROUP
// ============================================================================

func (a *App) botScrollStateForHost(host botHost, key string) *ui.ScrollState {
	st := a.botsStateForHost(host)
	if st.scrollStates == nil {
		st.scrollStates = map[string]*ui.ScrollState{}
	}
	if sc, ok := st.scrollStates[key]; ok && sc != nil {
		return sc
	}
	sc := ui.NewScrollState()
	st.scrollStates[key] = sc
	return sc
}

func (a *App) botScrollState(key string) *ui.ScrollState {
	return a.botScrollStateForHost(a.activeBotHost(), key)
}

func (a *App) requestBotScrollBottom(key string) {
	a.requestBotScrollBottomForHost(a.activeBotHost(), key)
}

func (a *App) requestBotScrollBottomForHost(host botHost, key string) {
	st := a.botsStateForHost(host)
	if st.forceScroll == nil {
		st.forceScroll = map[string]bool{}
	}
	st.forceScroll[key] = true
}

func (a *App) botsCenterStageKey(host botHost) string {
	if host == nil {
		return "empty"
	}
	status := host.status()
	if status.unsupported {
		return "unsupported"
	}
	if !status.loaded {
		return "loading"
	}
	st := a.botsStateForHost(host)
	if len(host.bots()) == 0 && len(host.groups()) == 0 {
		return "empty"
	}
	switch st.viewKind {
	case botViewGroup:
		if g := host.groupByID(st.activeGrpID); g != nil {
			return "grp:" + g.ID
		}
	case botViewWorker:
		if b := a.activeBotForHost(host); b != nil {
			for i := range b.Workers {
				if b.Workers[i].ID == st.activeWkID {
					return "wk:" + b.ID + ":" + b.Workers[i].ID
				}
			}
		}
	}
	if b := a.activeBotForHost(host); b != nil {
		chatID := st.activeChat
		found := false
		for i := range b.Chats {
			if b.Chats[i].ID == chatID {
				found = true
				break
			}
		}
		if !found && len(b.Chats) > 0 {
			chatID = b.Chats[0].ID
			st.activeChat = chatID
		}
		return "chat:" + b.ID + ":" + chatID
	}
	return "empty"
}
func (a *App) renderBotsCenterStage(pal components.Palette, host botHost) {
	if host == nil {
		a.renderBotsEmptyHero(pal, host)
		return
	}
	status := host.status()
	if status.unsupported {
		a.renderRemoteBotsUnsupported(pal, host)
		return
	}
	if !status.loaded {
		a.renderRemoteBotsLoading(pal)
		return
	}
	st := a.botsStateForHost(host)
	if len(host.bots()) == 0 && len(host.groups()) == 0 {
		a.renderBotsEmptyHero(pal, host)
		return
	}
	switch st.viewKind {
	case botViewGroup:
		if g := host.groupByID(st.activeGrpID); g != nil {
			a.renderBotGroupStage(pal, host, g)
			return
		}
	case botViewWorker:
		if b := a.activeBotForHost(host); b != nil {
			for i := range b.Workers {
				if b.Workers[i].ID == st.activeWkID {
					a.renderBotWorkerStage(pal, host, b, &b.Workers[i])
					return
				}
			}
		}
	}
	if b := a.activeBotForHost(host); b != nil {
		a.renderBotChatStage(pal, host, b)
		return
	}
	a.renderBotsEmptyHero(pal, host)
}

func (a *App) renderRemoteBotsLoading(pal components.Palette) {
	ui.Column().Key("bots-loading").Style(
		s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(10),
	).Children(func() {
		ui.Spinner().Style(s.FontSize(18), s.TextColor(pal.TextMuted))
		ui.Text(a.t("bots.remote.connecting")).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
	})
}

func (a *App) renderRemoteBotsUnsupported(pal components.Palette, host botHost) {
	ui.Column().Key("bots-unsupported").Style(
		s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(12),
	).Children(func() {
		ui.Box().Style(
			s.Width(52), s.Height(52), s.Radius(16), s.Background(pal.Surface),
			s.BorderWidth(1), s.BorderColor(pal.Border), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Icon(icons.alertCircle).Style(s.FontSize(22), s.TextColor(pal.Warning))
		})
		ui.Text(a.t("bots.remote.unsupportedTitle")).Style(
			s.FontSize(16), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
		)
		ui.Text(a.tf("bots.remote.unsupportedDesc", map[string]any{"host": host.hostLabel()})).Style(
			s.MaxWidth(460), s.FontSize(13), s.TextColor(pal.TextSecondary), s.TextAlign(s.Center),
		)
		components.SecondaryButton(pal, a.t("bots.remote.retry"), icons.refresh).Key("bots-unsupported-retry").OnClick(func() {
			host.retry()
		})
	})
}

func (a *App) renderBotsEmptyHero(pal components.Palette, host botHost) {
	title := a.t("bots.emptyTitle")
	subtitle := a.t("bots.emptySubtitle")
	if host != nil && host.isRemote() {
		title = a.tf("bots.remote.emptyTitle", map[string]any{"host": host.hostLabel()})
		subtitle = a.t("bots.remote.emptySubtitle")
	}
	_, hasTemplates := host.(botTemplatesHost)
	_, hasImport := host.(botImportHost)
	ui.Column().Key("bots-empty-hero").Style(
		s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(12),
	).Children(func() {
		ui.Box().Style(
			s.Width(52), s.Height(52), s.Radius(16), s.Background(pal.Surface),
			s.BorderWidth(1), s.BorderColor(pal.Border), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Icon(icons.bot).Style(s.FontSize(24), s.TextColor(pal.Text))
		})
		ui.Text(title).Style(s.FontSize(17), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
		ui.Text(subtitle).Style(s.MaxWidth(460), s.FontSize(13), s.TextColor(pal.TextSecondary), s.TextAlign(s.Center))
		ui.Row().Style(s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
			components.PrimaryButton(pal, a.t("bots.createFirst"), icons.plus).Key("bots-hero-create").OnClick(func() {
				a.openCreateBotModal()
			})
			if hasTemplates {
				components.SecondaryButton(pal, a.t("bots.browseTemplates"), icons.sparkles).Key("bots-hero-templates").OnClick(func() {
					a.openBotTemplatesModal()
				})
			}
			if hasImport {
				components.SecondaryButton(pal, a.t("bots.importFromOrca"), icons.refresh).Key("bots-hero-import").OnClick(func() {
					a.openImportBotModal()
				})
			}
		})
	})
}

func (a *App) renderBotChatStage(pal components.Palette, host botHost, b *bots.Bot) {
	st := a.botsStateForHost(host)
	_, canAttach := host.(botAttachmentsHost)
	botID := b.ID
	chatID := st.activeChat
	foundChat := false
	for i := range b.Chats {
		if b.Chats[i].ID == chatID {
			foundChat = true
			break
		}
	}
	if !foundChat && len(b.Chats) > 0 {
		chatID = b.Chats[0].ID
		st.activeChat = chatID
	}
	scrollKey := "chat:" + botID + ":" + chatID

	lookupBotChat := func() (*bots.Bot, *bots.BotChat) {
		curBot := host.botByID(botID)
		if curBot == nil {
			return nil, nil
		}
		for i := range curBot.Chats {
			if curBot.Chats[i].ID == chatID {
				return curBot, &curBot.Chats[i]
			}
		}
		return curBot, nil
	}

	// Subheader + Paused Banner (reacts cleanly to model/permission/pause changes without remounting transcript)
	ui.Dynamic(func() {
		watchBotHost(host)
		curBot, chat := lookupBotChat()
		if curBot == nil {
			return
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.Padding(0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(80), s.Grow(1), s.Overflow(s.Clip)).Children(func() {
				ui.ButtonBase().Key("bots-subhdr-avatar-"+curBot.ID).Label(a.t("bots.avatar.title")).Tooltip(a.t("bots.avatar.title")).Style(
					s.Cursor(s.CursorPointer), s.Radius(9), components.PressScale(0.95),
				).OnClick(func() {
					a.openEditBotAvatarModal(curBot.ID)
				}).Children(func() {
					a.renderBotAvatar(pal, curBot.Avatar, 26, nil)
				})
				ui.Text(curBot.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.NoShrink(true))
				if chat != nil {
					chatBadge := a.botChatTitleLabel(chat.Title)
					if chat.Origin != "" && !strings.EqualFold(chat.Origin, "Cove") {
						chatBadge = a.botChatOriginLabel(chat.Origin) + " · " + chatBadge
					}
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, chatBadge)
				}
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
				botProv := Provider(agent.ParseProvider(curBot.Provider))
				modelMeta := a.botAgentModelDisplay(botProv, curBot.Model, curBot.Effort)
				var agentBtn ui.Element
				agentBtn = ui.ButtonBase().Key("bots-subhdr-agent").Label(modelMeta).Style(
					s.MinWidth(0),
					s.Padding(3, 8), s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted),
					s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
				).OnClick(func() {
					a.openBotModelPicker("bot", curBot.ID, botProv, agentBtn.Bounds())
				})
				agentBtn.Children(func() {
					renderProviderIcon(botProv, 13, pal)
					ui.Text(modelMeta).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0))
					ui.Icon(icons.chevronD).Style(s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
				})
				var subPermBtn ui.Element
				subPermBtn = ui.ButtonBase().Key("bots-subhdr-perm").Label(a.botPermissionLabel(curBot.PermissionMode)).Style(s.Cursor(s.CursorPointer), s.NoShrink(true)).OnClick(func() {
					a.openBotPermPicker(curBot.ID, false, subPermBtn.Bounds())
				})
				subPermBtn.Children(func() {
					bg, fg := pal.WarningBg, pal.Warning
					if strings.EqualFold(curBot.PermissionMode, "Full access") {
						bg, fg = pal.DangerBg, pal.Danger
					}
					components.Badge(bg, fg, a.botPermissionLabel(curBot.PermissionMode)+" ▾")
				})
				components.IconButton(pal, a.t("bots.newChat"), icons.plus, false).
					Key("bots-subhdr-new-chat").
					Tooltip(a.t("bots.newChat")).
					OnClick(func() {
						host.createChat(curBot.ID, "", func(ch bots.BotChat) {
							a.openBotChatOnHost(host, curBot.ID, ch.ID)
						})
					})
				components.IconButton(pal, a.t("bots.resetContext"), icons.refresh, false).
					Key("bots-subhdr-reset-ctx").
					Tooltip(a.t("bots.resetContext")).
					OnClick(func() {
						if chat == nil {
							return
						}
						host.resetChatSession(curBot.ID, chat.ID, false, func() {
							a.requestBotScrollBottomForHost(host, scrollKey)
							a.showToast(a.t("bots.toastContextReset"))
						})
					})
				if chat != nil && len(curBot.Chats) > 1 && chat.ID != curBot.Chats[0].ID {
					components.IconButton(pal, a.t("bots.deleteChat"), icons.trash, false).
						Key("bots-subhdr-del-chat").
						Tooltip(a.t("bots.deleteChat")).
						OnClick(func() {
							a.deleteBotChat(curBot.ID, chat.ID)
						})
				}
			})
		})

		if curBot.Paused {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(8, 16), s.Background(pal.WarningBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
			).Children(func() {
				ui.Text(a.t("bots.pausedBanner")).Style(s.FontSize(12), s.TextColor(pal.Warning), s.Grow(1), s.MinWidth(0))
				components.SecondaryButton(pal, a.t("bots.resume"), icons.resume).Key("bots-resume-banner").OnClick(func() {
					host.togglePause(curBot.ID, nil)
				})
			})
		}

		distillSt := host.distillStatus(curBot.ID)
		var dismissedAt time.Time
		if st.distillDismissed != nil {
			dismissedAt = st.distillDismissed[curBot.ID]
		}
		a.renderBotDistillChatStrip(pal, "bots-", curBot, chatID, distillSt, dismissedAt, func() {
			st.inspectorOpen = true
			st.inspectorTab.Set(botInspMemory)
			st.memoryFileTab.Set(botMemMemory)
			markBotHost(host)
		}, func(ts time.Time) {
			if st.distillDismissed == nil {
				st.distillDismissed = map[string]time.Time{}
			}
			st.distillDismissed[curBot.ID] = ts
			markBotHost(host)
		})
	})

	// Follow-end transcript list: keeps scroll position stable while streaming.
	a.renderBotTranscriptList(pal, host, scrollKey, func() []string {
		watchBotHost(host)
		_, chat := lookupBotChat()
		if chat == nil {
			return nil
		}
		ids := make([]string, len(chat.Messages))
		for i, m := range chat.Messages {
			ids[i] = m.ID
		}
		return ids
	}, func(msgID string) {
		a.renderBotMessageRow(pal, host, msgID, func() (*bots.Bot, bots.BotMessage, string, bool) {
			curBot, chat := lookupBotChat()
			if curBot == nil || chat == nil {
				return nil, bots.BotMessage{}, "", false
			}
			for _, m := range chat.Messages {
				if m.ID == msgID {
					return curBot, m, "", true
				}
			}
			return nil, bots.BotMessage{}, "", false
		})
	})

	// Pinned ComposerSurface (stays stably mounted while streaming so typing/focus never drops)
	c := ui.Current()
	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
			surface := components.ComposerSurface(pal)
			surface.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					if canAttach {
						ui.Dynamic(func() {
							watchBotHost(host)
							if len(st.composerAttachments) > 0 {
								a.renderAttachmentStrip(pal, "bots-comp-att-"+botID, st.composerAttachments, true, func(attID string) {
									st.composerAttachments = slices.DeleteFunc(st.composerAttachments, func(att Attachment) bool { return att.ID == attID })
									markBotHost(host)
								})
							}
						})
					}
					area := ui.TextAreaBase(st.composerDraft)
					area.
						Placeholder(a.tf("bots.composerPlaceholder", map[string]any{"name": b.Name})).
						Lines(2, 5)
					if canAttach {
						area.OnPaste(func(text string) bool {
							return a.handleBotComposerPaste(c, text)
						})
					}
					area.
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
							a.sendBotChatPrompt(botID, chatID)
							return true
						}).
						Key("bots-composer-input").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))

					ui.Dynamic(func() {
						watchBotHost(host)
						curBot, _ := lookupBotChat()
						if curBot == nil {
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							// Left controls: Agent/Model picker + Permission mode + Attach + Worker/Schedule icon actions
							ui.Row().Style(s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Grow(1)).Children(func() {
								botProv := Provider(agent.ParseProvider(curBot.Provider))
								modelLbl := a.composerModelLabel(botProv, curBot.Model, curBot.Effort, false)
								modelWrap := ui.Box().Key("bots-comp-mdl-" + curBot.ID)
								modelWrap.Children(func() {
									active := a.ModelPicker.Open && a.ModelPicker.ForBots && a.ModelPicker.BotTarget == "bot" && a.ModelPicker.BotID == curBot.ID
									brandGhostButton(pal, modelLbl+" ▾", botProv, active).
										Key("bots-comp-mdl-btn-" + curBot.ID).
										OnClick(func() {
											anchor := modelWrap.Bounds()
											if top := surface.Bounds().Y; top >= 240 {
												anchor.Y = top
											}
											a.openBotModelPicker("bot", curBot.ID, botProv, anchor)
										})
								})

								permLbl := a.botPermissionLabel(curBot.PermissionMode)
								permCol := pal.TextMuted
								if strings.EqualFold(curBot.PermissionMode, "Full access") {
									permCol = pal.Danger
								}
								permWrap := ui.Box().Key("bots-comp-perm-wrap-" + curBot.ID)
								permWrap.Children(func() {
									permActive := st.permPickerOpen && !st.permPickerForSettings && st.permPickerBotID == curBot.ID
									components.GhostButton(pal, permLbl+" ▾", icons.shield, permCol, permActive).
										Key("bots-comp-perm-" + curBot.ID).
										OnClick(func() {
											anchor := permWrap.Bounds()
											if top := surface.Bounds().Y; top >= 240 {
												anchor.Y = top
											}
											a.openBotPermPicker(curBot.ID, false, anchor)
										})
								})

								if canAttach {
									components.IconButton(pal, a.t("chat.attachFiles"), icons.paperclip, false).
										Key("bots-comp-attach").
										Tooltip(a.t("chat.attachFiles")).
										OnClick(func() {
											a.openBotAttachmentPicker()
										})
								}

								components.IconButton(pal, a.t("bots.quickWorker"), icons.branch, false).
									Key("bots-quick-wk").
									Tooltip(a.t("bots.quickWorker")).
									OnClick(func() {
										cur := strings.TrimSpace(st.composerDraft.Peek())
										if cur != "" {
											st.composerDraft.Set("")
											host.dispatchWorker(curBot.ID, chatID, "", cur, nil)
										} else {
											st.composerDraft.Set("/worker " + a.t("bots.quickWorkerPrompt"))
										}
									})

								components.IconButton(pal, a.t("bots.quickSchedule"), icons.schedule, false).
									Key("bots-quick-sched").
									Tooltip(a.t("bots.quickSchedule")).
									OnClick(func() {
										st.composerDraft.Set(a.t("bots.quickSchedulePrompt"))
									})
							})

							// Right CTA: Keycap + PrimaryButton
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
								runKey := a.botRunKey(botViewChat, curBot.ID+":"+chatID)
								if host.isRunActive(runKey) {
									components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).Key("bots-composer-stop").OnClick(func() {
										host.cancelChat(curBot.ID, chatID)
									})
								} else {
									components.Keycap(pal, "↵", false)
									components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("bots-composer-send").OnClick(func() {
										a.sendBotChatPrompt(curBot.ID, chatID)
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
