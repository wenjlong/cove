package coveui

import (
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	navRailWidth              = 48
	panelHeaderHeight float32 = 40
)

// Place rail tooltips to the right of the 48px navigation rail so the top
// Workspace button's tooltip never overlaps macOS's native traffic lights and
// sibling icons are not covered when moving vertically down the rail.
var navRailTooltipPlacement = ui.Placement{Side: ui.SideRight, Align: s.Center, Offset: 8}

var navRailButtonStyle = s.Of(s.Width(34), s.Height(34), s.FontSize(16))

// TitleBar.Left is measured from the window edge. Both sidebar and tab strip
// already start one navigation rail in from that edge.
func workspaceTitleInset(bar ui.TitleBar) float32 {
	return max(8, bar.Left-navRailWidth+8)
}

// GTK can place window controls on either or both sides. Only the panel
// touching each window edge should reserve the corresponding inset.
func panelContentHeader(p components.Palette, collapsed *ui.Signal[bool]) s.Attr {
	bar := ui.Current().TitleBar()
	return s.Of(
		s.Height(func() s.Length { return s.Px(max(panelHeaderHeight, bar.Get().Height)) }),
		s.NoShrink(true), s.Align(s.Center), s.Gap(8),
		s.Background(p.Stage),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderSubtle),
		s.Dynamic(func() s.Attr {
			b := bar.Get()
			left := float32(18)
			if collapsed.Get() {
				left = workspaceTitleInset(b)
			}
			return s.Padding(0, 14+b.Right, 0, left)
		}),
	)
}

func (a *App) ensureInboxCollapsed() *ui.Signal[bool] {
	if a.inboxCollapsed == nil {
		a.inboxCollapsed = ui.NewSignal(false)
	}
	return a.inboxCollapsed
}

func (a *App) ensureAgentsCollapsed() *ui.Signal[bool] {
	if a.agentsCollapsed == nil {
		a.agentsCollapsed = ui.NewSignal(false)
	}
	return a.agentsCollapsed
}

// renderResizableSidebarLayout lays out a page's left sidebar and main content
// with the shared sidebarWidth signal so drag-resizing and double-click reset
// work across Agents, Inbox, Settings, and Workspace. Gap(0) keeps the 40px top
// Stage title strip unbroken at rest while each sidebar card draws its own
// right hairline below the header.
func (a *App) renderResizableSidebarLayout(collapsed *ui.Signal[bool], sidebar, content func(), extraStyle ...s.Attr) {
	renderSplit := func() {
		sp := ui.Split(a.sig.sidebarWidth, sidebar, content).
			Gap(0).
			Reset(defaultSidebarWidth).
			Style(s.Width(s.Fill), s.Height(s.Fill))
		if len(extraStyle) > 0 {
			sp.Style(extraStyle...)
		}
	}
	if collapsed == nil {
		renderSplit()
		return
	}
	ui.Show(collapsed.Get,
		func() {
			if len(extraStyle) > 0 {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Style(extraStyle...).Children(content)
				return
			}
			content()
		},
		renderSplit,
	)
}

func (a *App) ensureQuotaPopoverOpen() *ui.Signal[bool] {
	if a.quotaPopoverOpen == nil {
		a.quotaPopoverOpen = ui.NewSignal(false)
	}
	return a.quotaPopoverOpen
}

func (a *App) closeQuotaPopover() bool {
	if a.quotaPopoverOpen != nil && a.quotaPopoverOpen.Peek() {
		a.quotaPopoverOpen.Set(false)
		return true
	}
	return false
}

func (a *App) closeTransientMenus() {
	a.closeTabContextMenu()
	a.closeSessionMenu()
	a.closeRepoMenu()
	a.closeFontPicker()
	a.closeModelPicker()
	a.closeQuotaPopover()
	a.closeBotsTransientMenus()
	a.SimplePicker.Open = false
	a.LangPicker.Open = false
}

func (a *App) renderNavHistoryButtons(pal components.Palette) {
	ui.Dynamic(func() {
		a.sig.sidebarRev.Get()
		a.sig.tabsRev.Get()
		a.sig.activePage.Get()
		ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			disabled := s.Disabled(s.Opacity(0.4), s.Cursor(s.CursorDefault))
			components.IconButton(pal, a.t("sidebar.navBack"), icons.arrowLeft, false).
				Key("nav-back").Disabled(a.remoteWorkspace() != nil || !a.canNavBack()).Style(disabled).
				OnClick(func() { a.navBack(); a.Sync() })
			components.IconButton(pal, a.t("sidebar.navForward"), icons.arrowRight, false).
				Key("nav-forward").Disabled(a.remoteWorkspace() != nil || !a.canNavForward()).Style(disabled).
				OnClick(func() { a.navForward(); a.Sync() })
		})
	})
}

func (a *App) renderSidebarTitleBar(pal components.Palette, toggleKey string, onToggle func()) {
	bar := ui.Current().TitleBar()
	ui.Row().DragWindow().Style(
		s.Height(func() s.Length { return s.Px(max(panelHeaderHeight, bar.Get().Height)) }),
		s.Padding(func() s.Edges { return s.Pad(0, 8, 0, workspaceTitleInset(bar.Get())) }),
		s.Align(s.Center), s.Gap(6), s.NoShrink(true),
	).Children(func() {
		ui.Show(func() bool { return bar.Get().Left == 0 }, func() {
			ui.Image(icons.logo).Style(s.Width(20), s.Height(20), s.NoShrink(true))
			ui.Text("Cove").Style(s.FontSize(14), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text), s.SingleLine(true))
		})
		a.renderNavHistoryButtons(pal)
		ui.Box().Style(s.Grow(1))
		label := a.t("tab.toggleSidebarLabel")
		components.IconButton(pal, label, icons.panelLeft, false).Key(toggleKey).Tooltip(label).OnClick(onToggle)
	})
}

func (a *App) setActivePage(page string) {
	a.closeTransientMenus()
	if page == "inbox" {
		if a.inboxCategory == nil {
			a.inboxCategory = ui.NewSignal(inboxAll)
		} else if a.activePage != "inbox" {
			a.inboxCategory.Set(inboxAll)
		}
		if a.activePage != "inbox" && a.inboxQuery != nil {
			a.inboxQuery.Set("")
		}
	}
	a.activePage = page
	if page == "" {
		a.clearAutoUnreadVisibleThreads()
		if a.ActiveThreadID != "" {
			a.recordNav(a.ActiveThreadID)
		} else {
			a.recordNav(navPagePrefix)
		}
	} else {
		a.recordNav(navPagePrefix + page)
	}
	if page == "agents" && a.Win != nil && !a.agentUpdateChecked {
		a.CheckAgentUpdates(false)
	}
	a.Sync()
}

func (a *App) renderNavRail(p components.Palette) {
	bar := ui.Current().TitleBar()
	inboxCollapsed := a.ensureInboxCollapsed()
	agentsCollapsed := a.ensureAgentsCollapsed()
	botsCollapsed := a.ensureBotsCollapsed()
	railTips := &components.TooltipGroup{}
	ui.Column().Key("nav-rail").Style(
		s.Width(navRailWidth), s.Height(s.Fill), s.NoShrink(true), s.Background(p.Stage),
		s.Align(s.Center), s.Padding(0, 0, 12, 0), s.Gap(7),
	).Children(func() {
		ui.Box().DragWindow().Style(s.Height(func() s.Length {
			return s.Px(max(panelHeaderHeight, bar.Get().Height))
		}), s.Width(s.Fill), s.NoShrink(true))
		// When a page's rounded sidebar card is visible, its own left border separates
		// it from the rail; draw the rail edge only when the sidebar is collapsed.
		ui.Show(func() bool {
			if a.sig.showSettings.Get() {
				return false
			}
			if r := a.remoteWorkspace(); r != nil {
				return r.hidden.Get()
			}
			switch a.sig.activePage.Get() {
			case "bots":
				return botsCollapsed.Get()
			case "agents":
				return agentsCollapsed.Get()
			case "inbox":
				return inboxCollapsed.Get()
			default:
				return a.sig.sidebarHidden.Get()
			}
		}, func() {
			ui.Box().PassThrough(true).Style(
				s.Position(s.Absolute), s.Right(0), s.Bottom(0), s.Width(1), s.Background(p.BorderSubtle),
				s.Top(func() s.Length {
					return s.Px(max(panelHeaderHeight, bar.Get().Height))
				}),
			)
		})
		remote := a.remoteWorkspace() != nil
		for _, item := range []struct {
			page, label string
			icon        *ui.SVG
		}{
			{"", "app.menu.workspace", icons.chatIcon},
			{"bots", "bots.title", icons.bot},
			{"agents", "agents.title", icons.brain},
			{"inbox", "inbox.title", icons.inbox},
		} {
			itemPage := item.page
			label := a.t(item.label)
			supportedOnRemote := true
			ui.Box().Key("nav-slot-"+itemPage).Style(s.Width(34), s.Height(34)).Children(func() {
				btn := components.IconButton(p, label, item.icon, false).Key("nav-"+itemPage).Style(
					navRailButtonStyle,
					s.Dynamic(func() s.Attr {
						curPage := a.sig.activePage.Get()
						isActive := false
						if !a.sig.showSettings.Get() {
							isActive = curPage == itemPage
						}
						if isActive {
							// Keep active fill steady on hover instead of dimming back to SurfaceHover.
							return s.Of(s.Background(p.SurfaceActive), s.TextColor(p.Text), s.Hover(s.Background(p.SurfaceActive), s.TextColor(p.Text)))
						}
						return s.Of(s.Background(s.Transparent), s.TextColor(p.TextMuted), s.Hover(s.Background(p.SurfaceHover), s.TextColor(p.Text)))
					}),
				).OnClick(func() {
					if a.ShowSettings {
						a.closeSettings()
					}
					if !remote || supportedOnRemote {
						a.setActivePage(itemPage)
					}
				})
				if remote && !supportedOnRemote {
					btn.Disabled(true)
					label = a.t("hosts.unsupported")
				}
				railTips.Attach(btn, label, navRailTooltipPlacement)
				if itemPage == "bots" {
					botDot := ui.NewMemo(func() string {
						if r := a.hosts.current.Get(); r != nil {
							return a.botsDotToneForHost(r.ensureBotsHost())
						}
						return a.botsDotTone()
					})
					ui.Show(func() bool { return botDot.Get() != "" }, func() {
						ui.Box().PassThrough(true).Style(
							s.Position(s.Absolute), s.Top(5), s.Right(5), s.Width(7), s.Height(7),
							s.Radius(components.RadiusPill),
							s.Background(func() s.Color {
								if botDot.Get() == "warning" {
									return p.Warning
								}
								return p.Unread
							}),
							components.StatusMorphTransition,
						)
					})
				}
				if itemPage == "inbox" {
					// Compute inboxDotTone once in a Memo so showing the dot and
					// coloring it do not scan all threads and messages twice.
					dotTone := ui.NewMemo(a.inboxDotTone)
					ui.Show(func() bool { return dotTone.Get() != "" }, func() {
						ui.Box().PassThrough(true).Style(
							s.Position(s.Absolute), s.Top(5), s.Right(5), s.Width(7), s.Height(7),
							s.Radius(components.RadiusPill),
							s.Background(func() s.Color {
								if dotTone.Get() == "warning" {
									return p.Warning
								}
								return p.Unread
							}),
							components.StatusMorphTransition,
						)
					})
				}
			})
		}
		ui.Box().DragWindow().Style(s.Grow(1), s.Width(s.Fill))
		if rw := a.remoteWorkspace(); rw != nil {
			rw.renderRemoteQuotaButton(p, railTips)
		} else {
			a.renderQuotaPopover(p, railTips)
		}
		settingsLabel := a.t("settings.title")
		settingsBtn := components.IconButton(p, settingsLabel, icons.settings, false).Key("nav-settings").Style(
			navRailButtonStyle,
			s.Dynamic(func() s.Attr {
				if a.sig.showSettings.Get() {
					return s.Of(s.Background(p.SurfaceActive), s.TextColor(p.Text), s.Hover(s.Background(p.SurfaceActive), s.TextColor(p.Text)))
				}
				return s.Of(s.Background(s.Transparent), s.TextColor(p.TextMuted), s.Hover(s.Background(p.SurfaceHover), s.TextColor(p.Text)))
			}),
		).OnClick(func() {
			if a.ShowSettings {
				a.closeSettings()
			} else {
				a.OpenSettings()
			}
		})
		railTips.Attach(settingsBtn, settingsLabel, navRailTooltipPlacement)
	})
}
