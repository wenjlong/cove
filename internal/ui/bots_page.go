package coveui

import (
	"fmt"
	"strconv"
	"strings"

	"cove/internal/bots"
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ============================================================================
// BOTS PAGE RENDERING
// ============================================================================

func (a *App) renderBotsPage(pal components.Palette) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	collapsed := st.collapsed
	_, canSimulate := host.(botSimulateHost)

	toggle := func() {
		label := a.t("tab.toggleSidebarLabel")
		components.IconButton(pal, label, icons.panelLeft, false).Key("bots-toggle").Tooltip(label).OnClick(func() {
			collapsed.Set(!collapsed.Peek())
		})
	}

	renderSidebar := func() {
		ui.Column().Key("bots-sidebar").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Stage),
			components.SidePanelLeftTransition,
		).Children(func() {
			a.renderSidebarTitleBar(pal, "bots-toggle", func() { collapsed.Set(!collapsed.Peek()) })
			ui.Column().Key("bots-sidebar-content").Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Background(pal.Background), s.Radius(14, 0, 0, 0),
				s.BorderWidth(1, 1, 0, 1), s.BorderColor(pal.BorderSubtle),
			).Children(func() {
				// Page title + New menu trigger (remote badge sits cleanly on its own sub-row so "Bots" is never crushed in the 260px sidebar).
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 12, 6, 16), s.Gap(6), s.NoShrink(true)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						ui.Text(a.t("bots.title")).Style(
							s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading),
							s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
						var newBtn ui.Element
						newBtn = components.SecondaryButton(pal, a.t("bots.new"), icons.plus).Key("bots-new-menu-btn").OnClick(func() {
							if b := newBtn.Bounds(); b.W > 0 {
								st.newMenuAnchor = b
							}
							st.ctxMenuKind = ""
							st.newMenuOpen = !st.newMenuOpen
							markBotHost(host)
						})
					})
					if host.isRemote() {
						ui.Row().Key("bots-remote-host-badge-row").Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
							ui.Box().Style(
								s.Padding(2, 7),
								s.Radius(components.RadiusPill),
								s.Background(pal.SurfaceMuted),
								s.MinWidth(0),
							).Children(func() {
								ui.Text(a.tf("bots.remote.hostBadge", map[string]any{"host": host.hostLabel()})).Style(
									s.FontSize(11), s.FontWeight(components.WeightMedium), s.FontFeatures(components.TabularNums),
									s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0),
								)
							})
						})
					}
				})

				// Search + Filter segmented bar
				ui.Column().Style(s.Width(s.Fill), s.Padding(4, 12, 8, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
					components.SearchInput(pal, st.searchQuery, a.t("bots.searchPlaceholder"), icons.search).Key("bots-search")
					components.Segmented(pal, st.filterSeg, true,
						a.t("bots.filterAll"),
						a.t("bots.filterNeeds"),
						a.t("bots.filterRunning"),
					)
				})

				// Scrollable Groups & Bots -> Chats -> Workers tree
				ui.ScrollView().Key("bots-tree-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(2, 8, 14, 8)).Children(func() {
					ui.Dynamic(func() {
						watchBotHost(host)
						_ = st.searchQuery.Get()
						_ = st.filterSeg.Get()
						a.renderBotsSidebarTree(pal, host)
					})
				})

				// Host status footer
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(7, 12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle),
					s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
				).Children(func() {
					ui.Dynamic(func() {
						watchBotHost(host)
						if host.isRemote() {
							status := host.status()
							dotColor := pal.Success
							if status.unsupported || status.errText != "" {
								dotColor = pal.Warning
							} else if !status.loaded {
								dotColor = pal.TextMuted
							}
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(dotColor), s.NoShrink(true))
								ui.Text(a.tf("bots.remote.runningOn", map[string]any{"host": host.hostLabel()})).Style(
									s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true),
								)
							})
							return
						}
						connCount := 0
						for _, b := range host.bots() {
							if b.Paused {
								continue
							}
							for _, c := range b.Connectors {
								if host.connectorConnectedConfig(b.ID, c) {
									connCount++
								}
							}
						}
						dotColor := pal.Success
						if !a.BotsResidentEnabled {
							dotColor = pal.TextMuted
						}
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(dotColor), s.NoShrink(true))
							ui.Text(a.tf("bots.residentStatus", map[string]any{"count": connCount})).Style(
								s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true),
							)
						})
					})
					if canSimulate {
						components.GhostButton(pal, a.t("bots.simulateShort"), nil, pal.TextMuted, false).Key("bots-footer-sim").OnClick(func() {
							a.openSimInboundModal()
						})
					}
				})
			})
		})
	}

	renderContent := func() {
		ui.Column().Key("bots-content-col").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background)).Children(func() {
			// Top 40px Stage Header
			ui.Row().DragWindow().Style(panelContentHeader(pal, collapsed)).Children(func() {
				ui.Show(collapsed.Get, func() {
					toggle()
					a.renderNavHistoryButtons(pal)
				})
				ui.Dynamic(func() {
					watchBotHost(host)
					title := a.botsHeaderTitle(host)
					ui.Icon(icons.bot).Style(s.FontSize(14), s.TextColor(pal.TextSecondary), s.NoShrink(true))
					ui.Text(title).Style(
						s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text),
						s.SingleLine(true), s.MinWidth(0),
					)
				})
				ui.Box().Style(s.Grow(1))
				ui.Dynamic(func() {
					watchBotHost(host)
					if host.isRemote() {
						components.IconButton(pal, a.t("bots.remote.retry"), icons.refresh, false).Key("bots-hdr-refresh").Tooltip(a.t("bots.remote.retry")).OnClick(func() {
							host.retry()
						})
					}
					if b := a.activeBotForHost(host); b != nil && st.viewKind != botViewGroup {
						components.GhostButton(pal, a.t("bots.addConnector"), icons.plus, pal.TextSecondary, false).Key("bots-hdr-conn").OnClick(func() {
							a.openAddConnectorModal()
						})
						if canSimulate {
							components.GhostButton(pal, a.t("bots.simulateInbound"), nil, pal.TextSecondary, false).Key("bots-hdr-sim").OnClick(func() {
								a.openSimInboundModal()
							})
						}
						components.IconButton(pal, a.t("bots.toggleInspector"), icons.panelRight, st.inspectorOpen).Key("bots-hdr-inspector").Tooltip(a.t("bots.toggleInspector")).OnClick(func() {
							a.toggleBotsInspector()
						})
					}
				})
			})

			// Visible remote reconnecting / sync error banner after initial load.
			ui.Dynamic(func() {
				watchBotHost(host)
				status := host.status()
				if !status.loaded || status.unsupported || status.errText == "" {
					return
				}
				msg := a.tf("bots.remote.syncError", map[string]any{"host": host.hostLabel(), "err": status.errText})
				if status.reconnecting {
					msg = a.tf("bots.remote.reconnectingError", map[string]any{"host": host.hostLabel(), "err": status.errText})
				}
				ui.Row().Key("bots-remote-error-banner").Style(
					s.Width(s.Fill), s.Padding(7, 16), s.Background(pal.WarningBg),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
					s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.NoShrink(true),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Icon(icons.alertCircle).Style(s.FontSize(13), s.TextColor(pal.Warning), s.NoShrink(true))
						ui.Text(msg).Style(s.FontSize(12), s.TextColor(pal.Warning), s.SingleLine(true), s.MinWidth(0))
					})
					components.SecondaryButton(pal, a.t("bots.remote.retry"), icons.refresh).Key("bots-remote-banner-retry").OnClick(func() {
						host.retry()
					})
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				a.renderBotSplit(func() {
					// Key the center stage by active conversation + locale + lifecycle rather than
					// host.rev() so streaming chunks never destroy/remount the transcript or composer.
					ui.DynamicOn(func() string {
						watchBotHost(host)
						return a.sig.locale.Get() + "|" + a.botsCenterStageKey(host)
					}, func(_ string) {
						a.renderBotsCenterStage(pal, host)
					})
				}, func() *bots.Bot {
					watchBotHost(host)
					status := host.status()
					if !status.loaded || status.unsupported || st.viewKind == botViewGroup || !st.inspectorOpen {
						return nil
					}
					return a.activeBotForHost(host)
				}, func(b *bots.Bot) {
					a.renderBotInspector(pal, b)
				})
			})
		})
	}

	a.renderResizableSidebarLayout(collapsed, renderSidebar, renderContent)
}

func (a *App) botsHeaderTitle(host botHost) string {
	st := a.botsStateForHost(host)
	if host == nil {
		return a.t("bots.title")
	}
	switch st.viewKind {
	case botViewGroup:
		if g := host.groupByID(st.activeGrpID); g != nil {
			return a.tf("bots.groupHeader", map[string]any{"name": g.Name})
		}
	case botViewWorker:
		if b := a.activeBotForHost(host); b != nil {
			for _, w := range b.Workers {
				if w.ID == st.activeWkID {
					return fmt.Sprintf("%s / Worker · %s", b.Name, w.Branch)
				}
			}
		}
	default:
		if b := a.activeBotForHost(host); b != nil {
			for _, ch := range b.Chats {
				if ch.ID == st.activeChat {
					return fmt.Sprintf("%s · %s", b.Name, a.botChatTitleLabel(ch.Title))
				}
			}
			return b.Name
		}
	}
	return a.t("bots.title")
}

func (a *App) renderBotsSidebarTree(pal components.Palette, host botHost) {
	if host == nil {
		return
	}
	status := host.status()
	if status.unsupported || !status.loaded {
		return
	}
	st := a.botsStateForHost(host)
	q := strings.ToLower(strings.TrimSpace(st.searchQuery.Peek()))
	filter := st.filterSeg.Peek()

	groups := host.groups()
	botsList := host.bots()

	if len(botsList) == 0 && len(groups) == 0 {
		ui.Column().Style(s.Width(s.Fill), s.Padding(24, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.t("bots.emptySidebar")).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.TextAlign(s.Center))
			components.PrimaryButton(pal, a.t("bots.createFirst"), icons.plus).Key("bots-sidebar-create-first").OnClick(func() {
				a.openCreateBotModal()
			})
		})
		return
	}

	// Section 1: Bot Groups
	if len(groups) > 0 && filter == 0 {
		ui.Row().Key("bots-sec-groups").Style(s.Width(s.Fill), s.Padding(6, 10, 4, 10), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(a.t("bots.sectionGroups")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			ui.Text(strconv.Itoa(len(groups))).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.FontFeatures(components.TabularNums))
		})
		for _, g := range groups {
			grp := g
			if q != "" && !strings.Contains(strings.ToLower(grp.Name), q) {
				continue
			}
			active := st.viewKind == botViewGroup && st.activeGrpID == grp.ID
			var btn ui.Element
			btn = ui.ButtonBase().Key("bot-grp-"+grp.ID).Label(grp.Name).Style(
				s.Width(s.Fill), s.Padding(7, 10), s.Radius(10), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
				components.HoverTransition,
			).OnClick(func() { a.openBotGroup(grp.ID) })
			btn.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 1 {
					a.openBotContextMenu("group", grp.ID, btn.Bounds())
				}
			})
			if active {
				btn.Style(s.Background(pal.SurfaceActive))
			} else {
				btn.Style(s.Hover(s.Background(pal.SurfaceHover)))
			}
			btn.Children(func() {
				ui.Icon(icons.chatIcon).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text("# "+grp.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					ui.Text(a.tf("bots.groupMembers", map[string]any{"count": len(grp.MemberBotIDs)})).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})
			})
		}
	}

	// Section 2: Bots -> Chats -> Nested Worktree Workers
	ui.Row().Key("bots-sec-list").Style(s.Width(s.Fill), s.Padding(8, 10, 4, 10), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.t("bots.sectionBots")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
		ui.Text(strconv.Itoa(len(botsList))).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.FontFeatures(components.TabularNums))
	})

	for _, botItem := range botsList {
		b := botItem
		needs := botNeedsCount(b)
		hasRunning := false
		for _, w := range b.Workers {
			if w.Status == "running" {
				hasRunning = true
				break
			}
		}
		if filter == 1 && needs == 0 {
			continue
		}
		if filter == 2 && !hasRunning {
			continue
		}
		if q != "" {
			matched := strings.Contains(strings.ToLower(b.Name+" "+b.Slug), q)
			for _, ch := range b.Chats {
				if strings.Contains(strings.ToLower(ch.Title+" "+ch.Origin), q) {
					matched = true
				}
			}
			for _, w := range b.Workers {
				if strings.Contains(strings.ToLower(w.Branch+" "+w.RepoName), q) {
					matched = true
				}
			}
			if !matched {
				continue
			}
		}

		firstChatID := ""
		if len(b.Chats) > 0 {
			firstChatID = b.Chats[0].ID
		}
		botSelected := st.viewKind == botViewChat && st.activeBotID == b.ID && st.activeChat == firstChatID
		var btn ui.Element
		btn = ui.ButtonBase().Key("bot-row-"+b.ID).Label(b.Name).Style(
			s.Width(s.Fill), s.Padding(7, 10), s.Radius(10), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
			components.HoverTransition,
		).OnClick(func() { a.openBotChatOnHost(host, b.ID, firstChatID) })
		btn.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 1 {
				a.openBotContextMenu("bot", b.ID, btn.Bounds())
			}
		})
		if botSelected {
			btn.Style(s.Background(pal.SurfaceActive))
		} else {
			btn.Style(s.Hover(s.Background(pal.SurfaceHover)))
		}
		btn.Children(func() {
			dotColor := pal.Success
			if b.Paused {
				dotColor = pal.TextMuted
			} else if needs > 0 {
				dotColor = pal.Warning
			}
			a.renderBotAvatar(pal, b.Avatar, 26, &dotColor)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Text(b.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					ui.Text(b.Provider).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})
				sub := a.t("bots.paused")
				if !b.Paused {
					activeConns := 0
					for _, c := range b.Connectors {
						if host.connectorConnectedConfig(b.ID, c) {
							activeConns++
						}
					}
					sub = a.tf("bots.connectorsOnline", map[string]any{"count": activeConns})
				}
				ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
			if needs > 0 {
				components.Badge(pal.WarningBg, pal.Warning, strconv.Itoa(needs))
			}
			components.IconButton(pal, a.t("bots.newChat"), icons.plus, false).
				Key("bot-new-chat-" + b.ID).
				Tooltip(a.t("bots.newChat")).
				OnClick(func() {
					host.createChat(b.ID, "", func(ch bots.BotChat) {
						a.openBotChatOnHost(host, b.ID, ch.ID)
					})
				})
		})

		// Nested Chats + Worktree Workers
		ui.Column().Key("bot-children-"+b.ID).Style(s.Width(s.Fill), s.Padding(2, 0, 6, 14), s.Gap(2)).Children(func() {
			for ci, chItem := range b.Chats {
				ch := chItem
				isHome := ci == 0
				chActive := st.viewKind == botViewChat && st.activeBotID == b.ID && st.activeChat == ch.ID
				chUnread := st.unreadChats[b.ID+":"+ch.ID]
				var chBtn ui.Element
				chBtn = ui.ButtonBase().Key("bot-chat-"+b.ID+"-"+ch.ID).Group().Label(ch.Title).Style(
					s.Width(s.Fill), s.Padding(5, 8), s.Radius(8), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
					components.HoverTransition,
				).OnClick(func() { a.openBotChatOnHost(host, b.ID, ch.ID) })
				chBtn.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ev.Button == 1 {
						a.openBotContextMenu("chat", b.ID+"::"+ch.ID, chBtn.Bounds())
					}
				})
				if chActive {
					chBtn.Style(s.Background(pal.SurfaceActive))
				} else {
					chBtn.Style(s.Hover(s.Background(pal.SurfaceHover)))
				}
				chBtn.Children(func() {
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.botChatOriginLabel(ch.Origin))
					ui.Text(a.botChatTitleLabel(ch.Title)).Style(s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
					if chUnread > 0 && !chActive {
						ui.Box().Key("bot-chat-unread-"+b.ID+"-"+ch.ID).Style(
							s.Width(7), s.Height(7), s.Radius(components.RadiusPill), s.Background(pal.Unread), s.NoShrink(true),
						)
					}
					if !isHome {
						delBtn := ui.ButtonBase().Key("bot-chat-del-"+b.ID+"-"+ch.ID).Label(a.t("bots.deleteChat")).Tooltip(a.t("bots.deleteChat")).Style(
							s.Width(20), s.Height(20), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
							s.Cursor(s.CursorPointer), s.NoShrink(true), s.Hover(s.Background(pal.DangerBg)),
							components.HoverTransition,
						).OnClick(func() {
							a.deleteBotChat(b.ID, ch.ID)
						})
						if !chActive {
							delBtn.Style(s.Opacity(0), s.GroupHover(s.Opacity(1)))
						}
						delBtn.Children(func() {
							ui.Icon(icons.closeX).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						})
					}
				})

				// Worktree Workers attached to this specific Chat
				for _, wkItem := range b.Workers {
					if wkItem.ChatID != ch.ID {
						continue
					}
					wk := wkItem
					wkActive := st.viewKind == botViewWorker && st.activeBotID == b.ID && st.activeWkID == wk.ID
					wkBtn := ui.ButtonBase().Key("bot-wk-"+b.ID+"-"+wk.ID).Label(wk.Branch).Style(
						s.Width(s.Fill), s.Padding(4, 8, 4, 18), s.Radius(7), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
						components.HoverTransition,
					).OnClick(func() { a.openBotWorker(b.ID, wk.ID) })
					if wkActive {
						wkBtn.Style(s.Background(pal.SurfaceActive))
					} else {
						wkBtn.Style(s.Hover(s.Background(pal.SurfaceHover)))
					}
					wkBtn.Children(func() {
						wkDot := pal.Success
						if wk.Status == "waiting" {
							wkDot = pal.Warning
						} else if wk.Status == "running" {
							wkDot = pal.Link
						}
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(wkDot), s.NoShrink(true))
						ui.Text(wk.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
						if wk.Added > 0 {
							ui.Text(fmt.Sprintf("+%d", wk.Added)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontFeatures(components.TabularNums), s.TextColor(pal.Success), s.NoShrink(true))
						}
					})
				}
			}
		})
	}
}
