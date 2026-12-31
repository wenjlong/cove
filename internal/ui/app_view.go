package coveui

import (
	"strings"

	"cove/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func (a *App) resolvePalette() components.Palette {
	c := ui.Current()
	a.applyWindowTheme(c, a.ThemeMode)
	// Scale the entire native UI crisply via MyGo's content zoom so typography,
	// Markdown, DiffView, Ghostty terminals, icons, and fixed-height chrome stay
	// proportionally balanced without text clipping at larger sizes.
	c.SetZoom(float32(a.EffectiveFontSize()) / components.BaseFontSize)

	pal := components.AdaptivePalette()
	pal.UIFont = a.EffectiveUIFont()
	pal.MonoFont = a.EffectiveMonoFont()
	lightPal := components.NewPalette(false)
	lightPal.UIFont = pal.UIFont
	lightPal.MonoFont = pal.MonoFont
	uiTheme := components.UITheme(lightPal)
	mdTheme := markdown.DefaultTheme(uiTheme)
	mdTheme.Font = pal.UIFont
	mdTheme.CodeFont = pal.MonoFont
	mdTheme.FontSize = 13.5
	mdTheme.LineHeight = 1.55
	mdTheme.Text = pal.Text
	mdTheme.Muted = pal.TextMuted
	mdTheme.Link = pal.Link
	mdTheme.StrongWeight = components.WeightMedium
	mdTheme.LinkWeight = components.WeightMedium
	for i := range mdTheme.Headings {
		mdTheme.Headings[i].Weight = components.WeightMedium
	}
	a.MarkdownOpts.Theme = mdTheme
	if a.MarkdownOpts.LoadImage == nil {
		a.MarkdownOpts.LoadImage = a.loadMarkdownImage
	}
	if a.MarkdownOpts.Block == nil {
		a.MarkdownOpts.Block = a.renderMarkdownBlock
	}
	if a.MarkdownOpts.OnLink == nil {
		a.MarkdownOpts.OnLink = a.openMarkdownLink
	}
	if a.MarkdownOpts.LinkMenu == nil {
		a.MarkdownOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.MarkdownOpts.Preview == nil {
		a.MarkdownOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.MarkdownOpts.LinkIcon == nil {
		a.MarkdownOpts.LinkIcon = a.markdownLinkIcon
	}
	if a.MarkdownOpts.Resolve == nil {
		a.MarkdownOpts.Resolve = a.resolveMarkdownReference
	}
	if a.MarkdownOpts.CodeLink == nil {
		a.MarkdownOpts.CodeLink = a.resolveCodeLink
	}
	a.installMarkdownDiagramHooks(&a.MarkdownOpts)

	rsTheme := markdown.DefaultTheme(uiTheme)
	rsTheme.Font = pal.UIFont
	rsTheme.CodeFont = pal.MonoFont
	rsTheme.FontSize = 12
	rsTheme.LineHeight = 1.55
	rsTheme.Text = pal.TextSecondary
	rsTheme.Muted = pal.TextMuted
	rsTheme.Link = pal.Link
	rsTheme.StrongWeight = components.WeightMedium
	rsTheme.LinkWeight = components.WeightMedium
	for i := range rsTheme.Headings {
		rsTheme.Headings[i].Weight = components.WeightMedium
	}
	a.ReasoningMDOpts.Theme = rsTheme
	if a.ReasoningMDOpts.LoadImage == nil {
		a.ReasoningMDOpts.LoadImage = a.loadMarkdownImage
	}
	if a.ReasoningMDOpts.Block == nil {
		a.ReasoningMDOpts.Block = a.renderMarkdownBlock
	}
	if a.ReasoningMDOpts.OnLink == nil {
		a.ReasoningMDOpts.OnLink = a.openMarkdownLink
	}
	if a.ReasoningMDOpts.LinkMenu == nil {
		a.ReasoningMDOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.ReasoningMDOpts.Preview == nil {
		a.ReasoningMDOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.ReasoningMDOpts.LinkIcon == nil {
		a.ReasoningMDOpts.LinkIcon = a.markdownLinkIcon
	}
	if a.ReasoningMDOpts.Resolve == nil {
		a.ReasoningMDOpts.Resolve = a.resolveMarkdownReference
	}
	if a.ReasoningMDOpts.CodeLink == nil {
		a.ReasoningMDOpts.CodeLink = a.resolveCodeLink
	}
	a.installMarkdownDiagramHooks(&a.ReasoningMDOpts)

	userTheme := markdown.DefaultTheme(uiTheme)
	userTheme.Font = pal.UIFont
	userTheme.CodeFont = pal.MonoFont
	userTheme.FontSize = 13
	userTheme.LineHeight = 1.45
	userTheme.Text = pal.Text
	userTheme.Muted = pal.TextMuted
	userTheme.Link = pal.Link
	// Enforce DESIGN.md's strict two-weight hierarchy inside user bubbles too.
	userTheme.StrongWeight = components.WeightMedium
	userTheme.LinkWeight = components.WeightMedium
	for i := range userTheme.Headings {
		userTheme.Headings[i].Weight = components.WeightMedium
	}
	a.UserMDOpts.Theme = userTheme
	if a.UserMDOpts.OnLink == nil {
		a.UserMDOpts.OnLink = a.openMarkdownLink
	}
	if a.UserMDOpts.LinkMenu == nil {
		a.UserMDOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.UserMDOpts.Preview == nil {
		a.UserMDOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.UserMDOpts.LinkIcon == nil {
		a.UserMDOpts.LinkIcon = a.markdownLinkIcon
	}
	return pal
}

// View is the top-level MyGo 1.0 retained UI entry point. It runs once when
// the window mounts; all reactive updates flow through signals.
func (a *App) View() {
	c := ui.Current()
	a.testMu.Lock()
	a.uiCtx = c
	a.testMu.Unlock()
	a.windowActive = c.WindowActive()
	a.setLastLocale(c.Locale())
	a.ensureSignals()
	a.reconcileWorkspaceInvalidation(false)
	a.syncThreadViewRevisions()
	// Push current App fields into signals before binding effects so a View()
	// remount (e.g. on system locale change) never overwrites App fields with
	// stale signal values from before the remount.
	a.syncScalarSignals()
	pal := a.resolvePalette()
	a.bindFieldEffects(c)

	if a.pendingToast != "" {
		msg := a.pendingToast
		a.pendingToast = ""
		c.Toast(msg)
	}

	// Global desktop shortcuts live on the root retained view and check active
	// screen state inside each handler so shortcuts never duplicate or leak.
	ui.Shortcut(ui.Cmd, ui.KeyK, a.ToggleCommandPalette)
	ui.Shortcut(ui.Cmd, ui.KeyComma, a.ToggleSettings)
	// Global font-size shortcuts work across main workspace and Settings, except
	// while the image lightbox owns zoom gestures.
	zoomIn := func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.AdjustFontSize(1)
	}
	ui.Shortcut(ui.Cmd, ui.KeyEqual, zoomIn)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, zoomIn)
	ui.Shortcut(ui.Cmd, ui.KeyMinus, func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.AdjustFontSize(-1)
	})
	ui.Shortcut(ui.Cmd, ui.Key0, func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.ResetFontSize()
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		if a.remoteWorkspace() != nil && !a.ShowSettings {
			if a.activePage == "bots" && a.closeBotsTransientMenus() {
				return
			}
			if a.LangPicker.Open {
				a.LangPicker.Open = false
				a.markOverlays()
			}
			return
		}
		if a.ShowOnboarding {
			return
		}
		if a.ShowSettings {
			if a.CommandPalette.Open || a.Update.ModalOpen || a.AgentLogModalProvider != "" || a.MobileQRModalOpen {
				return
			}
			if a.closeQuotaPopover() {
				return
			}
			if a.FontPicker.Open {
				a.closeFontPicker()
				a.markOverlays()
			} else if a.LangPicker.Open {
				a.LangPicker.Open = false
				a.markOverlays()
			} else if a.ModelPicker.Open {
				a.closeModelPicker()
				a.markOverlays()
			} else if strings.TrimSpace(a.SettingsSearch) != "" {
				a.SettingsSearch = ""
				a.markSettings()
			} else {
				a.closeSettings()
				a.markScreen()
			}
			return
		}
		if a.CommandPalette.Open {
			return
		}
		if a.closeQuotaPopover() {
			return
		}
		if a.ModelPicker.Open {
			a.closeModelPicker()
			return
		}
		if a.activePage != "" {
			if a.activePage == "bots" && a.closeBotsTransientMenus() {
				return
			}
			if a.activePage == "inbox" && a.inboxQuery != nil && strings.TrimSpace(a.inboxQuery.Peek()) != "" {
				a.inboxQuery.Set("")
			}
			return
		}
		if a.LightboxImagePath != "" {
			a.closeImageLightbox()
			a.markOverlays()
		} else if a.TabMenu.Open {
			a.closeTabContextMenu()
			a.markOverlays()
		} else if a.sessionMenu.threadID != "" {
			a.closeSessionMenu()
		} else if a.repoMenu.id != "" {
			a.closeRepoMenu()
		} else if a.SimplePicker.Open {
			a.SimplePicker.Open = false
			a.markOverlays()
		} else if a.LangPicker.Open {
			a.LangPicker.Open = false
			a.markOverlays()
		} else if a.handoff != nil && a.handoff.kind != handoffContinue {
			a.handoff = nil
			a.markDiff()
			a.markOverlays()
		} else if tab := a.activeTab(); tab != nil && tab.edit != nil {
			a.finishMessageEdit(tab)
		}
	})

	ui.Shortcut(ui.Cmd, ui.KeyB, a.ToggleSidebar)
	ui.Shortcut(ui.Cmd, ui.KeyD, a.ToggleDiffPanel)
	ui.Shortcut(ui.Cmd, ui.KeyT, a.NewTab)
	ui.Shortcut(ui.Cmd, ui.KeyN, a.NewTab)
	ui.Shortcut(ui.Cmd, ui.KeyW, a.CloseActiveTab)
	ui.Shortcut(ui.Cmd, ui.KeyR, a.RenameActiveTab)
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, a.ToggleSplit)
	ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, func() {
		if a.remoteWorkspace() != nil {
			return
		}
		if a.ShowOnboarding || a.ShowSettings || !a.canNavBack() {
			return
		}
		a.navBack()
		a.Sync()
	})
	ui.Shortcut(ui.Cmd, ui.KeyBracketRight, func() {
		if a.remoteWorkspace() != nil {
			return
		}
		if a.ShowOnboarding || a.ShowSettings || !a.canNavForward() {
			return
		}
		a.navForward()
		a.Sync()
	})
	tabNumKeys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	for i, key := range tabNumKeys {
		idx := i
		ui.Shortcut(ui.Cmd, key, func() {
			if a.ShowOnboarding || a.ShowSettings || a.activePage != "" {
				return
			}
			if r := a.remoteWorkspace(); r != nil {
				if len(r.tabs) > 0 {
					r.selectTab(r.tabs[min(idx, len(r.tabs)-1)])
				}
				return
			}
			p := a.focusedPane()
			if len(p.Tabs) > 0 {
				target := idx
				if idx == 8 || target >= len(p.Tabs) {
					target = len(p.Tabs) - 1
				}
				p.ActiveTab = target
				a.focusPane(p)
				a.setThreadUnread(a.threadByID(p.Tabs[target].ThreadID), false)
				a.markTabs()
			}
		})
	}
	ui.Shortcut(ui.Ctrl, ui.KeyBackquote, a.ToggleTerminalTray)

	root := ui.Box().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(pal.Background),
		style.Dynamic(func() style.Attr { return style.Font(a.sig.uiFont.Get()) }),
		style.FontWeight(components.WeightRegular),
		style.LetterSpacing(components.TrackingBody),
	)
	a.rootEl = root

	type screen struct {
		remote               *remoteWorkspace
		onboarding           bool
		locale, windowLocale string
	}
	screenMode := func() screen {
		loc := a.sig.locale.Get()
		// Read c.Locale() so window locale changes (e.g. Tester.SetLocale) re-render localized text.
		winLoc := c.Locale()
		a.setLastLocale(winLoc)
		return screen{a.hosts.current.Get(), a.sig.showOnboarding.Get(), loc, winLoc}
	}

	pageKey := func() string {
		if a.sig.showSettings.Get() {
			return "settings"
		}
		if rw := a.hosts.current.Get(); rw != nil {
			switch a.sig.activePage.Get() {
			case "bots":
				return "remote-bots:" + rw.host.URL
			case "agents":
				return "remote-agents"
			case "inbox":
				return "inbox"
			default:
				return ""
			}
		}
		return a.sig.activePage.Get()
	}

	fontKey := func() string {
		return a.sig.uiFont.Get() + "\x00" + a.sig.monoFont.Get()
	}

	root.Children(func() {
		ui.DynamicOn(fontKey, func(_ string) {
			activePal := a.resolvePalette()
			ui.DynamicOn(screenMode, func(mode screen) {
				switch {
				case mode.onboarding:
					a.renderOnboarding(activePal)
				default:
					ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
						a.renderNavRail(activePal)
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
							ui.DynamicOn(pageKey, func(page string) {
								switch page {
								case "remote-agents":
									if mode.remote != nil {
										mode.remote.renderAgentsPage(activePal)
									}
									return
								case "settings":
									a.renderSettingsPage(activePal)
									return
								case "bots":
									a.renderBotsPage(activePal)
									return
								case "agents":
									a.renderAgents(activePal)
									return
								case "inbox":
									a.renderInbox(activePal)
									return
								}
								if strings.HasPrefix(page, "remote-bots:") {
									a.renderBotsPage(activePal)
									return
								}
								ui.Show(func() bool { return a.sig.sidebarHidden.Get() },
									func() { a.renderMainArea(activePal) },
									func() {
										ui.Split(a.sig.sidebarWidth,
											func() { a.renderSidebar(activePal) },
											func() { a.renderMainArea(activePal) },
										).Reset(defaultSidebarWidth).Style(style.Width(style.Fill), style.Height(style.Fill))
									},
								)
							})
						})
					})
				}
			})

			// Floating overlays, popovers, and modals stay outside the main workspace
			// layout tree and mount/unmount independently via their own signals.
			a.renderTabContextMenu(activePal)
			a.renderRepoMenu(activePal)
			a.renderSessionMenu(activePal)
			a.renderModelPickerPopover(activePal)
			a.renderSimplePickerPopover(activePal)
			a.renderLangPickerPopover(activePal)
			a.renderFontPickerPopover(activePal)
			a.renderUpdateModal(activePal)
			a.renderAgentLogModal(activePal)
			a.renderHistoryImport(activePal)
			a.renderBotsModals(activePal)
			a.renderImageLightbox(activePal)
			a.renderCommandPalette(activePal)
			a.renderHosts(activePal)
		})
		a.renderToastViewport(pal)
	})
}

func (a *App) currentWinBounds() ui.Rect {
	if a.rootEl.Valid() {
		if r := a.rootEl.Bounds(); r.W > 0 && r.H > 0 {
			return r
		}
	}
	if a.uiCtx != nil {
		sz := a.uiCtx.Size().Peek()
		return ui.Rect{W: sz.Width, H: sz.Height}
	}
	return ui.Rect{W: 1320, H: 840}
}

// renderToastViewport replaces MyGo's default bottom-of-window toast bar so
// notifications appear at the top-center of the active content pane without
// obscuring the composer or Send button.
func (a *App) renderToastViewport(pal components.Palette) {
	ui.ToastViewportBase(
		func(viewport ui.Element) {
			// PassThrough + absolute inset positioning ensures the toast layer never
			// intercepts pointer hits on the tab bar, subheader, or sidebar behind it.
			viewport.PassThrough(true).Style(
				style.Position(style.Absolute),
				style.Dynamic(func() style.Attr {
					topPad := float32(16)
					var leftPad, rightPad float32
					switch {
					case a.sig.showOnboarding.Get():
						topPad = 18
					case a.sig.showSettings.Get():
						topPad = 18
						leftPad = navRailWidth + a.sig.sidebarWidth.Get()
					case a.sig.activePage.Get() != "":
						topPad = 18
						leftPad = navRailWidth
						page := a.sig.activePage.Get()
						if (page == "bots" && !a.ensureBotsCollapsed().Get()) || (page == "inbox" && !a.ensureInboxCollapsed().Get()) || (page == "agents" && !a.ensureAgentsCollapsed().Get()) {
							leftPad += a.sig.sidebarWidth.Get()
						}
					default:
						topPad = 96
						winBounds := a.currentWinBounds()
						chatBounds := a.chatAreaBounds
						if a.chatWrapEl.Valid() {
							if r := a.chatWrapEl.Bounds(); r.W > 0 {
								chatBounds = r
							}
						}
						if chatBounds.W > 0 && winBounds.W > 0 {
							leftPad = max(0, chatBounds.X)
							rightPad = max(0, winBounds.W-(chatBounds.X+chatBounds.W))
						} else if !a.sig.sidebarHidden.Get() {
							leftPad = navRailWidth + a.sig.sidebarWidth.Get()
						} else {
							leftPad = navRailWidth
						}
					}
					return style.Of(style.Top(topPad), style.Left(leftPad), style.Right(rightPad))
				}),
				style.Justify(style.Start),
				style.Align(style.Center),
				style.Gap(8),
			)
		},
		func(toast ui.ToastParts) {
			toast.Root.Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(10),
				style.Padding(8, 14),
				style.Radius(10),
				style.Background(pal.Surface),
				style.BorderWidth(1),
				style.BorderColor(pal.BorderStrong),
				style.Shadow(style.BoxShadow{Y: 8, Blur: 24, Color: pal.ShadowSoft}),
				components.ToastTransition,
			).Children(func() {
				ui.Text(toast.Toast.Title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
				if toast.Toast.Action != "" {
					toast.ActionButton().Label(toast.Toast.Action).Style(
						style.Padding(3, 8),
						style.Radius(6),
						style.Background(pal.PrimaryBg),
						style.Cursor(style.CursorPointer),
					).Children(func() {
						ui.Text(toast.Toast.Action).Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.PrimaryText), style.SingleLine(true))
					})
				}
			})
		},
	)
}

func (a *App) renderMainArea(pal components.Palette) {
	inspectorKey := func() string {
		a.sig.tabsRev.Get()
		a.sig.panesRev.Get()
		if tab := a.activeTab(); tab != nil && tab.HostURL != "" {
			return "remote:" + tab.HostURL + ":" + tab.ID + ":" + tab.ThreadID
		}
		return "local"
	}
	ui.Show(func() bool { return a.sig.showDiff.Get() },
		func() {
			ui.SplitPercent(a.sig.diffChatPct,
				func() { a.renderChatPanes(pal) },
				func() {
					ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
						ui.DynamicOn(inspectorKey, func(k string) {
							if k != "local" {
								if rw, rtab := a.focusedRemoteTab(); rw != nil && rtab != nil {
									rw.renderUnifiedInspector(pal, rtab)
									return
								}
							}
							ui.Show(a.sig.showPR.Get, func() { a.renderPRPanel(pal) }, func() { a.renderDiffPanel(pal) })
						})
					})
				},
			).Reset(62).Style(style.Width(style.Fill), style.Height(style.Fill))
		},
		func() {
			a.renderChatPanes(pal)
		},
	)
}

func (a *App) renderChatPanes(pal components.Palette) {
	wrap := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
	a.chatWrapEl = wrap
	ui.Effect(func() {
		_ = wrap.Size().Get()
		if r := wrap.Bounds(); r.W > 0 {
			a.chatAreaBounds = r
		}
	})
	wrap.Children(func() {
		ui.DynamicOn(a.sig.chatLayout.Get, func(layout *paneLayout) {
			a.renderPaneLayout(pal, layout, true, true)
		})
	})
}

func (a *App) selectThread(id string) {
	target := a.focusedPane()
	// Saved layouts can already contain duplicates. Prefer the focused pane.
	if len(a.Panes) > 1 && target.threadTabIndex(id) < 0 {
		for _, pane := range a.Panes {
			if pane != target && pane.threadTabIndex(id) >= 0 {
				target = pane
				break
			}
		}
	}
	a.openThreadInPane(target, id)
}

const navPagePrefix = "page:"

func (a *App) recordNav(entry string) {
	if a.navigatingHistory || entry == "" {
		return
	}
	if len(a.NavHistory) > 0 && a.NavIdx >= 0 && a.NavIdx < len(a.NavHistory) {
		if a.NavHistory[a.NavIdx] == entry {
			return
		}
		a.NavHistory = a.NavHistory[:a.NavIdx+1]
	}
	a.NavHistory = append(a.NavHistory, entry)
	if len(a.NavHistory) > 50 {
		a.NavHistory = a.NavHistory[len(a.NavHistory)-50:]
	}
	a.NavIdx = len(a.NavHistory) - 1
}

func (a *App) navEntryValid(entry string) bool {
	if strings.HasPrefix(entry, navPagePrefix) {
		page := strings.TrimPrefix(entry, navPagePrefix)
		return page == "" || page == "agents" || page == "inbox" || page == "bots"
	}
	return a.threadByID(entry) != nil
}

func (a *App) applyNavEntry(entry string) {
	a.navigatingHistory = true
	defer func() { a.navigatingHistory = false }()
	if strings.HasPrefix(entry, navPagePrefix) {
		a.setActivePage(strings.TrimPrefix(entry, navPagePrefix))
		return
	}
	a.selectThread(entry)
}

func (a *App) canNavBack() bool {
	for i := a.NavIdx - 1; i >= 0; i-- {
		if a.navEntryValid(a.NavHistory[i]) {
			return true
		}
	}
	return false
}

func (a *App) canNavForward() bool {
	for i := a.NavIdx + 1; i < len(a.NavHistory); i++ {
		if a.navEntryValid(a.NavHistory[i]) {
			return true
		}
	}
	return false
}

func (a *App) navBack() {
	for i := a.NavIdx - 1; i >= 0; i-- {
		entry := a.NavHistory[i]
		if a.navEntryValid(entry) {
			a.NavIdx = i
			a.applyNavEntry(entry)
			return
		}
	}
}

func (a *App) navForward() {
	for i := a.NavIdx + 1; i < len(a.NavHistory); i++ {
		entry := a.NavHistory[i]
		if a.navEntryValid(entry) {
			a.NavIdx = i
			a.applyNavEntry(entry)
			return
		}
	}
}
