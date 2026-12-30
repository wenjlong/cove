package coveui

import (
	"fmt"
	"strings"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/extsync"
	"cove/internal/i18n"
	"cove/internal/remote"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	settingsSecGeneral       = 0
	settingsSecAppearance    = 1
	settingsSecAgents        = 2
	settingsSecWorktrees     = 3
	settingsSecNotifications = 4
	settingsSecRemote        = 5
	settingsSecChat          = 6
	settingsSecExternalSync  = 7
	settingsSecBots          = 8
)

func (a *App) closeSettings() {
	a.ShowSettings = false
	a.LangPicker.Open = false
	a.AgentLogModalProvider = ""
	a.MobileQRModalOpen = false
	a.closeFontPicker()
	a.closeModelPicker()
	a.closeQuotaPopover()
	a.clearAutoUnreadVisibleThreads()
	if a.Win != nil && strings.TrimSpace(a.WorkspaceName) != "" {
		a.Win.SetTitle(strings.TrimSpace(a.WorkspaceName))
	}
	a.savePreferences()
	a.markScreen()
}

func (a *App) renderSettingsPage(pal components.Palette) {
	c := ui.Current()
	bar := c.TitleBar()

	topH := func() s.Length { return s.Px(max(panelHeaderHeight, bar.Get().Height)) }

	// Unified shell inside the left navigation rail: matches Workspace, Agents,
	// and Inbox with a 40px Stage title strip and 14px top-left rounded sidebar.
	renderSidebar := func() {
		ui.Column().Key("settings-sidebar").Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(pal.Stage),
		).Children(func() {
			// Top 40px draggable chrome bar aligned with macOS traffic lights.
			ui.Row().DragWindow().Style(
				s.Height(topH),
				s.Width(s.Fill),
				s.Padding(func() s.Edges { return s.Pad(0, 8, 0, workspaceTitleInset(bar.Get())) }),
				s.Align(s.Center),
				s.Gap(6),
				s.NoShrink(true),
			).Children(func() {
				backBtn := ui.ButtonBase().Key("settings-back").Label(a.t("settings.back")).Style(
					s.Padding(4, 8, 4, 6),
					s.Radius(7),
					s.Align(s.Center),
					s.Gap(6),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).OnClick(func() {
					a.closeSettings()
				})
				backBtn.Children(func() {
					ui.Icon(icons.arrowLeft).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
					ui.Text(a.t("settings.title")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				})
			})

			ui.Column().Key("settings-sidebar-content").Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Background(pal.Background), s.Radius(14, 0, 0, 0),
				s.BorderWidth(1, 1, 0, 1), s.BorderColor(pal.BorderSubtle),
			).Children(func() {
				// Compact sidebar search input with ⌘K hint (retained while Settings stays open).
				ui.Box().Style(s.Width(s.Fill), s.Padding(12, 12, 8, 12), s.NoShrink(true)).Children(func() {
					ui.Row().Group().Style(
						s.Width(s.Fill),
						s.Padding(6, 9),
						s.Gap(6),
						s.Radius(components.RadiusControl),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.BorderColor(pal.Border),
						s.Align(s.Center),
						s.Hover(s.BorderColor(pal.BorderStrong)),
						s.FocusWithin(s.BorderColor(pal.BorderStrong)),
						components.HoverTransition,
					).Children(func() {
						ui.Icon(icons.search).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.GroupFocusWithin(s.TextColor(pal.TextSecondary)))
						ui.TextInputBase(a.sig.settingsSearch).
							Placeholder(a.t("settings.searchPlaceholder")).
							Key("settings-search").
							Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
						ui.Show(func() bool { return a.sig.settingsSearch.Get() != "" }, func() {
							clearBtn := ui.ButtonBase().Key("settings-search-clear").Label(a.t("settings.clearSearch")).Style(
								s.Width(16),
								s.Height(16),
								s.Radius(components.RadiusPill),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Background(pal.SurfaceMuted),
								s.Cursor(s.CursorPointer),
								s.NoShrink(true),
								s.Hover(s.Background(pal.SurfaceActive)),
								components.PressScale(0.9),
								components.HoverTransition,
							).OnClick(func() {
								a.sig.settingsSearch.Set("")
							})
							clearBtn.Children(func() {
								ui.Text("×").Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
							})
						}, func() {
							components.Keycap(pal, "⌘K", false)
						})
					})
				})

				// Section navigation items (scrollable in short windows or at high font zoom).
				ui.ScrollView().Key("settings-nav-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(4, 10, 12, 10), s.Gap(2)).Children(func() {
						type navDef struct {
							id   int
							key  string
							icon *ui.SVG
						}
						items := []navDef{
							{settingsSecGeneral, "settings.nav.general", icons.sliders},
							{settingsSecAppearance, "settings.nav.appearance", icons.paletteIcon},
							{settingsSecAgents, "settings.nav.agents", icons.brain},
							{settingsSecWorktrees, "settings.nav.worktrees", icons.branch},
							{settingsSecRemote, "settings.nav.remote", icons.globe},
							{settingsSecExternalSync, "settings.nav.extsync", icons.refresh},
							{settingsSecBots, "settings.nav.bots", icons.bot},
							{settingsSecChat, "settings.nav.chat", icons.chatIcon},
							{settingsSecNotifications, "settings.nav.notifications", icons.bell},
						}
						for _, item := range items {
							it := item
							components.NavItem(pal, "settings", it.key, it.icon, a.t(it.key), func() bool {
								return a.sig.settingsSearch.Get() == "" && a.sig.settingsSection.Get() == it.id
							}).Disabled(a.remoteWorkspace() != nil && it.id != settingsSecRemote && it.id != settingsSecGeneral && it.id != settingsSecAppearance).Style(s.Disabled(s.Opacity(0.45))).OnClick(func() {
								a.SettingsSection = it.id
								a.SettingsSearch = ""
								a.LangPicker.Open = false
								a.closeFontPicker()
								a.closeModelPicker()
								a.closeQuotaPopover()
								a.markSettings()
							})
						}
					})
				})
			})
		})
	}

	// Right scrollable settings content with a matching 40px top drag strip.
	renderContent := func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background)).Children(func() {
			ui.Box().DragWindow().Style(
				s.Width(s.Fill), s.Height(topH), s.NoShrink(true),
				s.Background(pal.Stage), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			)

			ui.ScrollView().Key("settings-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(32, 40, 32, 40)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.MaxWidth(720), s.Gap(32), s.Padding(0, 0, 32, 0)).Children(func() {
						ui.Dynamic(func() {
							a.sig.settingsRev.Get()
							a.sig.overlayRev.Get()
							sec := a.sig.settingsSection.Get()
							q := strings.ToLower(strings.TrimSpace(a.sig.settingsSearch.Get()))
							matchedAny := false

							showSec := func(target int) bool {
								if a.remoteWorkspace() != nil {
									if q != "" {
										return target == settingsSecRemote || target == settingsSecGeneral || target == settingsSecAppearance
									}
									if sec == settingsSecGeneral {
										return target == settingsSecGeneral || target == settingsSecAppearance
									}
									return target == sec && (target == settingsSecRemote || target == settingsSecAppearance)
								}
								if q != "" {
									return true
								}
								// Match reference layout: General view shows General followed by
								// Appearance right below; other tabs focus their own section cleanly.
								if sec == settingsSecGeneral {
									return target == settingsSecGeneral || target == settingsSecAppearance
								}
								return sec == target
							}

							if showSec(settingsSecGeneral) {
								if a.renderSettingsGeneral(pal, q) {
									matchedAny = true
								}
							}
							if showSec(settingsSecAppearance) {
								if a.renderSettingsAppearance(pal, q) {
									matchedAny = true
								}
							}
							if showSec(settingsSecAgents) {
								if a.renderSettingsAgents(pal, q) {
									matchedAny = true
								}
							}
							if showSec(settingsSecBots) {
								if a.renderSettingsBotsSection(pal, q) {
									matchedAny = true
								}
							}
							if showSec(settingsSecWorktrees) {
								if a.renderSettingsWorktrees(pal, q) {
									matchedAny = true
								}
							}
							if showSec(settingsSecRemote) {
								if a.renderSettingsRemote(pal, q) {
									matchedAny = true
								}
							}
							if showSec(settingsSecExternalSync) {
								if a.renderSettingsExternalSyncSection(pal, q) {
									matchedAny = true
								}
							}
							if showSec(settingsSecChat) {
								if a.renderSettingsChat(pal, q) {
									matchedAny = true
								}
							}
							if showSec(settingsSecNotifications) {
								if a.renderSettingsNotifications(pal, q) {
									matchedAny = true
								}
							}

							if !matchedAny && q != "" {
								components.EmptyState(pal, "settings-no-results", icons.search, a.t("settings.noResults"), "", func() {
									components.SecondaryButton(pal, a.t("inbox.clear"), icons.closeX).Key("settings-clear-search").OnClick(func() {
										a.sig.settingsSearch.Set("")
									})
								}).Style(s.Padding(48, 24))
							}
						})
					})
				})
			})
		})
	}

	a.renderResizableSidebarLayout(nil, renderSidebar, renderContent,
		s.Background(pal.Background),
		s.Font(pal.EffectiveUIFont()),
		s.FontWeight(components.WeightRegular),
		s.LetterSpacing(components.TrackingBody),
	)
}

func matchesQuery(q string, fields ...string) bool {
	if q == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func renderSettingsSectionHeader(pal components.Palette, title, subtitle string) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 0, 6, 0)).Children(func() {
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
		ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
	})
}

func (a *App) renderSettingsGeneral(pal components.Palette, q string) bool {
	c := ui.Current()
	nameTitle, nameDesc := a.t("settings.general.workspaceName"), a.t("settings.general.workspaceNameDesc")
	langTitle, langDesc := a.t("settings.general.language"), a.t("settings.general.languageDesc")
	edTitle, edDesc := a.t("settings.general.editor"), a.t("settings.general.editorDesc")
	backgroundTitle, backgroundDesc := a.t("settings.general.backgroundRuns"), a.t("settings.general.backgroundRunsDesc")
	sleepTitle, sleepDesc := a.t("settings.general.preventSleep"), a.t("settings.general.preventSleepDesc")
	updTitle := a.t("settings.general.updates")
	updDesc := a.tf("settings.general.updatesDesc", map[string]any{"version": a.currentAppVersion()})
	autoUpdTitle, autoUpdDesc := a.t("settings.general.autoUpdate"), a.t("settings.general.autoUpdateDesc")
	obTitle, obDesc := a.t("settings.general.setupGuide"), a.t("settings.general.setupGuideDesc")

	showName := matchesQuery(q, nameTitle, nameDesc)
	showLang := matchesQuery(q, langTitle, langDesc, "english", "中文", "简体", "繁體", "日本語", "한국어", "español", "français", "deutsch", "language", "locale")
	showEd := matchesQuery(q, edTitle, edDesc, "vscode", "cursor", "zed")
	showBackground := a.backgroundRunJournal().hasClient() && matchesQuery(q, backgroundTitle, backgroundDesc, "background", "quit")
	showSleep := matchesQuery(q, sleepTitle, sleepDesc, "sleep", "awake")
	showUpd := matchesQuery(q, updTitle, updDesc, "update", "version", "release", "更新", "版本")
	showAutoUpd := matchesQuery(q, autoUpdTitle, autoUpdDesc, "update", "auto", "更新")
	showOb := matchesQuery(q, obTitle, obDesc, "onboarding", "wizard")
	if !showName && !showLang && !showEd && !showBackground && !showSleep && !showUpd && !showAutoUpd && !showOb {
		return false
	}

	ui.Column().Key("sec-general").Style(s.Width(s.Fill)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.general"), a.t("settings.general.subtitle"))

		if showName {
			components.SettingRow(pal, nameTitle, nameDesc, func() {
				ui.Box().Style(s.Width(250)).Children(func() {
					components.TextField(pal, "set-ws-name", a.sig.workspaceName, a.t("settings.general.workspaceNamePlaceholder")).OnSubmit(func() {
						a.WorkspaceName = a.sig.workspaceName.Peek()
						if a.Win != nil && strings.TrimSpace(a.WorkspaceName) != "" {
							a.Win.SetTitle(strings.TrimSpace(a.WorkspaceName))
						}
						a.savePreferences()
					})
				})
			})
		}

		if showLang {
			components.SettingRow(pal, langTitle, langDesc, func() {
				curLabel := a.t("settings.general.langAuto") + " (" + i18n.NativeName(c.Locale()) + ")"
				if a.LocaleOverride != "" {
					curLabel = i18n.NativeName(a.LocaleOverride)
				}
				trigAttrs := []s.Attr{
					s.MinWidth(188),
					s.Padding(7, 11),
					s.Radius(components.RadiusControl),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.Justify(s.SpaceBetween),
					s.Align(s.Center),
					s.Gap(10),
					s.Cursor(s.CursorPointer),
					components.HoverTransition,
				}
				if a.LangPicker.Open {
					trigAttrs = append(trigAttrs, s.BorderColor(pal.BorderStrong))
				} else {
					trigAttrs = append(trigAttrs, s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
				}
				var langTrig ui.Element
				langTrig = ui.ButtonBase().Key("set-lang-trig").Label(langTitle + " " + curLabel).Style(trigAttrs...).OnClick(func() {
					a.closeFontPicker()
					a.closeModelPicker()
					a.LangPicker.Anchor = langTrig.Bounds()
					a.LangPicker.Open = !a.LangPicker.Open
					a.markOverlays()
				})
				langTrig.Children(func() {
					ui.Text(curLabel).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
			})
		}

		if showEd {
			components.SettingRow(pal, edTitle, edDesc, func() {
				ui.Watch(a.sig.externalEditor.Get, func(v, _ int) {
					if a.ExternalEditor != v {
						a.ExternalEditor = v
						a.savePreferences()
					}
				})
				components.Segmented(pal, a.sig.externalEditor, false, "VS Code", "Cursor", "Zed")
			})
		}

		if showBackground {
			components.SettingRow(pal, backgroundTitle, backgroundDesc, func() {
				components.Switch(pal, "set-background-runs", a.sig.backgroundRuns, backgroundTitle, a.setBackgroundRuns)
			})
		}

		if showSleep {
			components.SettingRow(pal, sleepTitle, sleepDesc, func() {
				components.Switch(pal, "set-prevent-sleep", a.sig.preventSleep, sleepTitle, func(on bool) {
					a.setPreventSleep(on)
					a.savePreferences()
				})
			})
		}

		if showUpd {
			components.SettingRow(pal, updTitle, updDesc, func() {
				switch a.Update.Phase {
				case UpdateReady:
					components.PrimaryButton(pal, a.t("update.restartAndUpdate"), icons.refresh).OnClick(func() {
						a.ApplyStagedUpdate()
						a.markOverlays()
					})
				case UpdateAvailable:
					ver := ""
					if a.Update.Release != nil {
						ver = a.Update.Release.Version
					}
					components.PrimaryButton(pal, a.tf("update.sidebarPill", map[string]any{"version": ver}), icons.download).OnClick(func() {
						a.Update.ModalOpen = true
						a.markOverlays()
					})
				case UpdateDownloading, UpdateVerifying:
					components.SecondaryButton(pal, a.tf("update.sidebarDownloading", map[string]any{"pct": a.updateProgressPct()}), nil).OnClick(func() {
						a.Update.ModalOpen = true
						a.markOverlays()
					})
				default:
					components.SecondaryButton(pal, a.t("update.checkNow"), icons.refresh).OnClick(func() {
						a.CheckForUpdates(true)
						a.markOverlays()
					})
				}
			})
		}

		if showAutoUpd {
			components.SettingRow(pal, autoUpdTitle, autoUpdDesc, func() {
				components.Switch(pal, "set-auto-update", a.sig.autoUpdateOn, a.tf("settings.toggleOption", map[string]any{"label": autoUpdTitle}), func(on bool) {
					a.DisableAutoUpdate = !on
					a.sig.disableAutoUpdate.Set(a.DisableAutoUpdate)
					a.savePreferences()
				})
			})
		}

		if showOb {
			components.SettingRow(pal, obTitle, obDesc, func() {
				components.SecondaryButton(pal, a.t("settings.general.reopenGuide"), nil).OnClick(func() {
					a.ShowSettings = false
					a.OpenOnboarding()
					a.Sync()
				})
			})
		}
	})
	return true
}

func (a *App) renderSettingsBotsSection(pal components.Palette, q string) bool {
	title, desc := a.t("settings.bots.title"), a.t("settings.bots.desc")
	resTitle, resDesc := a.t("settings.bots.resident"), a.t("settings.bots.residentDesc")
	pushTitle, pushDesc := a.t("settings.bots.mobilePush"), a.t("settings.bots.mobilePushDesc")
	permTitle, permDesc := a.t("settings.bots.defaultPerm"), a.t("settings.bots.defaultPermDesc")
	impTitle, impDesc := a.t("settings.bots.importOrca"), a.t("settings.bots.importOrcaDesc")
	if !matchesQuery(q, a.t("settings.nav.bots"), title, desc, resTitle, resDesc, pushTitle, pushDesc, permTitle, permDesc, impTitle, impDesc, "bot", "bots", "orca", "webhook", "telegram", "feishu", "keychain") {
		return false
	}
	ui.Column().Key("sec-bots").Style(s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 0, 8, 0)).Children(func() {
			ui.Text(title).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
			ui.Text(desc).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})

		resSig := ui.NewSignal(a.BotsResidentEnabled)
		components.SettingRow(pal, resTitle, resDesc, func() {
			components.Switch(pal, "set-bots-resident", resSig, resTitle, func(on bool) {
				a.BotsResidentEnabled = on
				a.savePreferences()
				a.markBots()
			})
		})

		pushSig := ui.NewSignal(a.BotsMobilePushNeedsYou)
		components.SettingRow(pal, pushTitle, pushDesc, func() {
			components.Switch(pal, "set-bots-push", pushSig, pushTitle, func(on bool) {
				a.BotsMobilePushNeedsYou = on
				a.savePreferences()
			})
		})

		components.SettingRow(pal, permTitle, permDesc, func() {
			cur := a.BotsDefaultPermission
			if cur == "" {
				cur = botPermissionModes[0]
			}
			var setPermBtn ui.Element
			setPermBtn = ui.ButtonBase().Key("set-bots-perm").Label(a.botPermissionLabel(cur)).Style(
				s.Padding(6, 10), s.Radius(components.RadiusControl), s.Background(pal.Surface),
				s.BorderWidth(1), s.BorderColor(pal.Border), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)), components.HoverTransition,
			).OnClick(func() {
				a.openBotPermPicker("", true, setPermBtn.Bounds())
			})
			setPermBtn.Children(func() {
				ui.Text(a.botPermissionLabel(cur)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				ui.Icon(icons.chevronD).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
			})
		})

		components.SettingRow(pal, impTitle, impDesc, func() {
			components.PrimaryButton(pal, a.t("bots.importFromOrca"), icons.refresh).Key("set-bots-import-orca").OnClick(func() {
				if a.remoteWorkspace() != nil {
					a.switchHost(remote.Host{})
				}
				a.closeSettings()
				a.setActivePage("bots")
				a.openImportBotModal()
			})
		})

		components.Inset(pal).Style(s.Padding(10, 12)).Children(func() {
			ui.Text(a.t("settings.bots.keychainNote")).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary))
		})
	})
	return true
}

func (a *App) renderSettingsExternalSyncSection(pal components.Palette, q string) bool {
	title, desc := a.t("settings.extsync.title"), a.t("settings.extsync.desc")
	startupTitle, startupDesc := a.t("settings.extsync.startup"), a.t("settings.extsync.startupDesc")
	archTitle, archDesc := a.t("settings.extsync.includeArchived"), a.t("settings.extsync.includeArchivedDesc")
	orcaPathTitle, orcaPathDesc := a.t("settings.extsync.orcaPath"), a.t("settings.extsync.orcaPathDesc")
	t3PathTitle, t3PathDesc := a.t("settings.extsync.t3Path"), a.t("settings.extsync.t3PathDesc")
	if !matchesQuery(q, a.t("settings.nav.extsync"), title, desc, startupTitle, startupDesc, archTitle, archDesc, orcaPathTitle, orcaPathDesc, t3PathTitle, t3PathDesc, "orca", "t3code", "t3 code", "sync", "import", "path", "同步", "导入", "路径") {
		return false
	}
	ui.Column().Key("sec-extsync").Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(16), s.Padding(0, 0, 8, 0)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Text(a.t("settings.nav.extsync")).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
				ui.Text(desc).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
			btnLabel := a.t("settings.extsync.syncAll")
			if a.ExternalSync.Syncing && a.ExternalSync.ActiveSource == "" {
				btnLabel = a.t("settings.extsync.syncing")
			}
			btn := components.SecondaryButton(pal, btnLabel, icons.refresh).Key("set-extsync-all")
			if a.ExternalSync.Syncing {
				btn.Disabled(true)
			} else {
				btn.OnClick(func() {
					a.TriggerExternalSync("")
				})
			}
		})
		a.renderSettingsExternalSync(pal, startupTitle, startupDesc, archTitle, archDesc, orcaPathTitle, orcaPathDesc, t3PathTitle, t3PathDesc)
	})
	return true
}

func (a *App) renderSettingsExternalSync(pal components.Palette, startupTitle, startupDesc, archTitle, archDesc, orcaPathTitle, orcaPathDesc, t3PathTitle, t3PathDesc string) {

	type sourceRowDef struct {
		source extsync.Source
		name   string
		key    string
	}
	rows := []sourceRowDef{
		{source: extsync.SourceOrca, name: "Orca", key: "set-extsync-orca"},
		{source: extsync.SourceT3Code, name: "T3 Code", key: "set-extsync-t3code"},
	}
	components.Inset(pal).Key("set-extsync-card").Style(
		s.Width(s.Fill),
		s.Padding(10, 14),
		s.Margin(4, 0, 8, 0),
		s.Gap(10),
	).Children(func() {
		for idx, def := range rows {
			d := def
			st := a.externalSourceStatus(d.source)
			if idx > 0 {
				components.Divider(pal)
			}
			ui.Row().Key(d.key+"-row").Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(12),
			).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(d.name).Style(
							s.FontSize(13),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
						if st.Detected {
							components.Badge(pal.SuccessBg, pal.Success, a.t("settings.extsync.detected"))
						} else {
							components.Badge(pal.Surface, pal.TextMuted, a.t("settings.extsync.notFound"))
						}
					})
					if st.Detected && st.Path != "" {
						ui.Text(shortenHomeDisplay(st.Path)).Style(
							s.FontSize(11),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
					}
				})

				syncLabel := a.t("settings.extsync.syncOne")
				if a.ExternalSync.Syncing && a.ExternalSync.ActiveSource == d.source {
					syncLabel = a.t("settings.extsync.syncing")
				}
				btn := components.SecondaryButton(pal, syncLabel, icons.refresh).Key(d.key)
				if a.ExternalSync.Syncing || !st.Detected {
					btn.Disabled(true)
				} else {
					btn.OnClick(func() {
						a.TriggerExternalSync(d.source)
					})
				}
			})
		}

		if a.ExternalSync.LastError != "" || a.ExternalSync.LastSummary != nil {
			components.Divider(pal)
			ui.Column().Key("set-extsync-status").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				if sum := a.ExternalSync.LastSummary; sum != nil {
					var msg string
					if sum.ReposAdded == 0 && sum.ThreadsAdded == 0 && sum.ThreadsUpdated == 0 {
						msg = a.t("settings.extsync.upToDate")
					} else {
						msg = a.tf("settings.extsync.summary", map[string]any{
							"repos":   fmt.Sprintf("%d", sum.ReposAdded),
							"added":   fmt.Sprintf("%d", sum.ThreadsAdded),
							"updated": fmt.Sprintf("%d", sum.ThreadsUpdated),
						})
					}
					ui.Text(msg).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
				}
				if a.ExternalSync.LastError != "" {
					ui.Text(a.ExternalSync.LastError).Style(s.FontSize(12), s.TextColor(pal.Danger))
				}
			})
		}
	})

	components.SettingRow(pal, startupTitle, startupDesc, func() {
		sig := ui.NewSignal(a.ExternalSyncOnStartup)
		components.Switch(pal, "set-extsync-startup", sig, startupTitle, func(on bool) {
			a.ExternalSyncOnStartup = on
			a.savePreferences()
		})
	})

	components.SettingRow(pal, archTitle, archDesc, func() {
		sig := ui.NewSignal(a.ExternalSyncIncludeArchived)
		components.Switch(pal, "set-extsync-archived", sig, archTitle, func(on bool) {
			a.ExternalSyncIncludeArchived = on
			a.savePreferences()
		})
	})

	skipTitle := a.t("settings.extsync.skipFolders")
	components.SettingRow(pal, skipTitle, a.t("settings.extsync.skipFoldersDesc"), func() {
		sig := ui.NewSignal(a.ExternalSyncSkipOrcaFolders)
		components.Switch(pal, "set-extsync-skip-folders", sig, skipTitle, func(on bool) {
			a.ExternalSyncSkipOrcaFolders = on
			a.savePreferences()
		})
	})
	orcaPlaceholder := shortenHomeDisplay(extsync.DefaultOrcaDataDir())
	if orcaPlaceholder == "" {
		orcaPlaceholder = "~/Library/Application Support/Orca"
	}
	components.SettingRow(pal, orcaPathTitle, orcaPathDesc, func() {
		ui.Box().Style(s.Width(260)).Children(func() {
			components.TextField(pal, "set-extsync-orca-path", a.sig.extSyncOrcaPath, orcaPlaceholder).OnSubmit(func() {
				a.ExternalSyncOrcaPath = strings.TrimSpace(a.sig.extSyncOrcaPath.Peek())
				a.savePreferences()
				a.RefreshExternalSyncSources()
			})
		})
	})

	t3Placeholder := shortenHomeDisplay(extsync.DefaultT3CodeHome())
	if t3Placeholder == "" {
		t3Placeholder = "~/.t3"
	}
	components.SettingRow(pal, t3PathTitle, t3PathDesc, func() {
		ui.Box().Style(s.Width(260)).Children(func() {
			components.TextField(pal, "set-extsync-t3-path", a.sig.extSyncT3CodePath, t3Placeholder).OnSubmit(func() {
				a.ExternalSyncT3CodePath = strings.TrimSpace(a.sig.extSyncT3CodePath.Peek())
				a.savePreferences()
				a.RefreshExternalSyncSources()
			})
		})
	})
}

func (a *App) renderSettingsRemote(pal components.Palette, q string) bool {
	c := ui.Current()
	readOnly := a.remoteWorkspace() != nil
	// Disabling a widget still renders its text, including in the accessibility tree.
	pairingCode := "••••••"
	if !readOnly {
		pairingCode = a.RemotePairingCode()
	}
	mobileTitle := a.t("settings.general.mobileSync")
	mobileDesc := a.t("settings.general.mobileSyncOffline")
	if a.RemoteRunning() {
		mobileDesc = a.tf("settings.general.mobileSyncDesc", map[string]any{
			"url":     a.RemotePairingURL(),
			"code":    pairingCode,
			"devices": fmt.Sprintf("%d", a.RemotePairedDeviceCount()),
		})
	} else if errMsg := a.RemoteError(); errMsg != "" {
		mobileDesc = mobileDesc + " (" + errMsg + ")"
	}
	tsURL := a.RemoteTailscaleURL()
	tsTitle := a.t("settings.remote.tailscaleTitle")
	tsDesc := a.t("settings.general.mobileSyncTailscaleMissing")
	if tsURL != "" {
		tsDesc = a.tf("settings.remote.tailscaleDetected", map[string]any{"url": tsURL})
	}
	customTitle := a.t("settings.remote.customTitle")
	customDesc := a.tf("settings.remote.customDesc", map[string]any{"port": a.remoteListenPort()})
	relayTitle, relayDesc := a.t("settings.general.relayTitle"), a.t("settings.general.relayDesc")

	showMobile := matchesQuery(q, mobileTitle, mobileDesc, "mobile", "iphone", "android", "lan", "sync", "pair", "remote", "qr", "手机", "同步", "局域网", "配对", "远程", "二维码")
	showTailscale := matchesQuery(q, tsTitle, tsDesc, tsURL, "tailscale", "tailnet", "vpn", "remote", "远程", "跨网")
	showCustom := matchesQuery(q, customTitle, customDesc, a.CustomSyncURL, "custom", "tcp", "frp", "ssh", "proxy", "forward", "port", "tunnel", "ddns", "自定义", "端口", "转发", "穿透", "反代")
	showRelay := matchesQuery(q, relayTitle, relayDesc, a.RelayURL, "relay", "tunnel", "remote", "vps", "vpn", "中转", "穿透", "远程", "服务器")
	showDevices := matchesQuery(q, a.t("hosts.title"), a.t("hosts.add"), a.t("hosts.description"), "devices", "remote", "host", "pair", "配对", "远程", "主机", "设备")
	if !showDevices {
		for _, device := range a.hosts.saved {
			if matchesQuery(q, device.Name, device.URL) {
				showDevices = true
				break
			}
		}
	}
	showSync := showMobile || showTailscale || showCustom || showRelay
	if !showDevices && !showSync {
		return false
	}

	renderSync := func() {
		if showMobile {
			components.SettingRow(pal, mobileTitle, mobileDesc, func() {
				components.Switch(pal, "set-mobile-sync", a.sig.mobileSyncOn, a.tf("settings.toggleOption", map[string]any{"label": mobileTitle}), func(on bool) {
					_ = a.SetMobileSyncEnabled(on)
				})
			})
			if a.RemoteRunning() {
				components.Inset(pal).Style(
					s.Width(s.Fill),
					s.Padding(10, 12),
					s.Margin(8, 0, 8, 0),
				).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						ui.Row().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Gap(12),
							s.Wrap(true),
						).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
								ui.Box().Style(
									s.Width(7),
									s.Height(7),
									s.Radius(components.RadiusPill),
									s.Background(pal.Success),
									s.NoShrink(true),
								)
								ui.Text(a.RemotePairingURL()).Style(
									s.Font(pal.EffectiveMonoFont()),
									s.FontSize(11),
									s.TextColor(pal.TextSecondary),
									s.SingleLine(true),
									s.Grow(1),
									s.MinWidth(0),
								)
								ui.Box().Style(
									s.Padding(2, 7),
									s.Radius(components.RadiusPill),
									s.Background(pal.Surface),
									s.BorderWidth(1),
									s.BorderColor(pal.BorderSubtle),
									s.NoShrink(true),
								).Children(func() {
									ui.Text(pairingCode).Style(
										s.Font(pal.EffectiveMonoFont()),
										s.FontSize(11),
										s.FontWeight(components.WeightMedium),
										s.TextColor(pal.Text),
										s.SingleLine(true),
									)
								})
							})
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								components.SecondaryButton(pal, a.t("settings.general.mobileSyncShowQR"), icons.qrCode).Key("set-mobile-qr").OnClick(func() {
									a.MobileQRModalOpen = true
									a.markOverlays()
									a.refreshTailscaleAsync()
								})
								components.SecondaryButton(pal, a.t("settings.general.mobileSyncCopy"), icons.copyIcon).Key("set-mobile-copy").OnClick(func() {
									c.WriteClipboard(a.RemotePairingURL())
									c.Toast(a.RemotePairingURL())
								})
								components.SecondaryButton(pal, a.t("settings.general.mobileSyncNewCode"), icons.refresh).Key("set-mobile-newcode").OnClick(func() {
									a.RegenerateRemotePairingCode()
								})
							})
						})
						a.renderMobileSyncNetworkRow(pal, "set-mobile-net", false)
						a.renderMobileSyncScopeAndDevices(pal)
					})
				})
			} else if a.MobileSyncEnabled && a.RemoteError() != "" {
				components.Inset(pal).Style(
					s.Width(s.Fill),
					s.Padding(10, 12),
					s.Margin(8, 0, 8, 0),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
						ui.Text(a.RemoteError()).Style(s.FontSize(11), s.TextColor(pal.Danger), s.Grow(1), s.MinWidth(0))
						components.SecondaryButton(pal, a.t("settings.general.mobileSyncNewCode"), icons.refresh).Key("set-mobile-start").OnClick(func() {
							_ = a.SetMobileSyncEnabled(true)
						})
					})
				})
			}
		}

		if showTailscale {
			a.renderMobileSyncTailscaleRow(pal)
		}

		if showCustom {
			a.renderMobileSyncCustomRow(pal)
		}

		if showRelay {
			a.renderMobileSyncRelayRow(pal, readOnly)
		}
	}

	ui.Column().Key("sec-remote").Style(s.Width(s.Fill)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.remote"), a.t("settings.remote.subtitle"))
		if showDevices {
			a.renderHostSettings(pal)
			if rw := a.remoteWorkspace(); rw != nil {
				rw.renderRemoteHostSettingsSection(pal)
			}
		}
		if !showSync {
			return
		}
		if readOnly {
			ui.Text(a.t("settings.remote.localOnly")).Style(s.Width(s.Fill), s.Margin(18, 0, 0, 0), s.FontSize(12), s.TextColor(pal.TextSecondary))
		}
		ui.Column().Key("local-sync").Disabled(readOnly).Style(s.Width(s.Fill), s.Disabled(s.Opacity(0.8))).Children(renderSync)
	})
	return true
}

func (a *App) renderSettingsAppearance(pal components.Palette, q string) bool {
	themeTitle, themeDesc := a.t("settings.appearance.theme"), a.t("settings.appearance.themeDesc")
	densTitle, densDesc := a.t("settings.appearance.density"), a.t("settings.appearance.densityDesc")
	diffTitle, diffDesc := a.t("settings.appearance.diffLayout"), a.t("settings.appearance.diffLayoutDesc")
	sizeTitle, sizeDesc := a.t("settings.appearance.fontSize"), a.t("settings.appearance.fontSizeDesc")
	uiFontTitle, uiFontDesc := a.t("settings.appearance.uiFont"), a.t("settings.appearance.uiFontDesc")
	monoFontTitle, monoFontDesc := a.t("settings.appearance.monoFont"), a.t("settings.appearance.monoFontDesc")

	showTheme := matchesQuery(q, themeTitle, themeDesc, "light", "dark", "system")
	showDens := matchesQuery(q, densTitle, densDesc, "compact", "comfortable")
	showDiff := matchesQuery(q, diffTitle, diffDesc, "unified", "split", "diff")
	showSize := matchesQuery(q, sizeTitle, sizeDesc, "font", "size", "zoom", "scale", "typography", "字号", "字体", "大小")
	showUIFont := matchesQuery(q, uiFontTitle, uiFontDesc, a.UIFont, "font", "family", "typeface", "interface", "sans", "字体")
	showMonoFont := matchesQuery(q, monoFontTitle, monoFontDesc, a.MonoFont, "font", "code", "mono", "monospace", "terminal", "代码", "等宽", "字体")
	if !showTheme && !showDens && !showDiff && !showSize && !showUIFont && !showMonoFont {
		return false
	}

	ui.Column().Key("sec-appearance").Style(s.Width(s.Fill)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.appearance"), a.t("settings.appearance.subtitle"))

		if showTheme {
			components.SettingRow(pal, themeTitle, themeDesc, func() {
				// Map ThemeMode (0 System, 1 Light, 2 Dark) to visual order: Light | Dark | System.
				ui.Watch(a.sig.themeSeg.Get, func(idx, _ int) {
					nextMode := segmentToThemeMode(idx)
					if a.ThemeMode != nextMode {
						a.ThemeMode = nextMode
						a.sig.themeMode.Set(nextMode)
						a.savePreferences()
					}
				})
				components.Segmented(pal, a.sig.themeSeg, false,
					a.t("settings.appearance.themeLight"),
					a.t("settings.appearance.themeDark"),
					a.t("settings.appearance.themeSystem"),
				)
			})
		}

		if showDens {
			components.SettingRow(pal, densTitle, densDesc, func() {
				ui.Watch(a.sig.densitySeg.Get, func(idx, _ int) {
					next := idx == 1
					if a.CompactDensity != next {
						a.CompactDensity = next
						a.sig.compactDensity.Set(next)
						a.savePreferences()
					}
				})
				components.Segmented(pal, a.sig.densitySeg, false,
					a.t("settings.appearance.comfortable"),
					a.t("settings.appearance.compact"),
				)
			})
		}

		if showDiff {
			components.SettingRow(pal, diffTitle, diffDesc, func() {
				ui.Watch(a.sig.diffLayout.Get, func(idx, _ int) {
					if a.DiffLayout != idx {
						a.DiffLayout = idx
						a.savePreferences()
					}
				})
				components.Segmented(pal, a.sig.diffLayout, false, a.t("diff.unified"), a.t("diff.split"))
			})
		}

		if showSize {
			curSize := a.EffectiveFontSize()
			components.SettingRow(pal, sizeTitle, sizeDesc, func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					if curSize != config.DefaultFontSize {
						components.GhostButton(pal, a.t("settings.appearance.fontSizeReset"), nil, pal.TextMuted, false).
							Key("set-font-size-reset").
							OnClick(func() { a.ResetFontSize() })
					}
					ui.Row().Style(
						s.Padding(2),
						s.Gap(2),
						s.Radius(components.RadiusControl),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.BorderColor(pal.Border),
						s.Align(s.Center),
					).Children(func() {
						canDec := curSize > config.MinFontSize
						decAttrs := []s.Attr{
							s.Width(26),
							s.Height(26),
							s.Radius(7),
							s.Align(s.Center),
							s.Justify(s.Center),
						}
						if canDec {
							decAttrs = append(decAttrs,
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(pal.SurfaceHover)),
								components.HoverTransition,
								components.PressScale(0.94),
							)
						}
						decBtn := ui.ButtonBase().Key("set-font-size-dec").
							Label(a.t("settings.appearance.fontSizeDecrease")).
							Disabled(!canDec).
							Style(decAttrs...)
						if canDec {
							decBtn.OnClick(func() { a.AdjustFontSize(-1) })
						}
						decBtn.Children(func() {
							fg := pal.Text
							if !canDec {
								fg = pal.TextMuted.Alpha(0.45)
							}
							ui.Icon(icons.minus).Style(s.FontSize(12), s.TextColor(fg))
						})

						ui.Box().Style(s.MinWidth(48), s.Align(s.Center), s.Justify(s.Center), s.Padding(0, 4)).Children(func() {
							ui.Text(fmt.Sprintf("%d px", curSize)).Style(
								s.FontSize(12),
								s.FontWeight(components.WeightMedium),
								s.FontFeatures(components.TabularNums),
								s.TextColor(pal.Text),
								s.SingleLine(true),
							)
						})

						canInc := curSize < config.MaxFontSize
						incAttrs := []s.Attr{
							s.Width(26),
							s.Height(26),
							s.Radius(7),
							s.Align(s.Center),
							s.Justify(s.Center),
						}
						if canInc {
							incAttrs = append(incAttrs,
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(pal.SurfaceHover)),
								components.HoverTransition,
								components.PressScale(0.94),
							)
						}
						incBtn := ui.ButtonBase().Key("set-font-size-inc").
							Label(a.t("settings.appearance.fontSizeIncrease")).
							Disabled(!canInc).
							Style(incAttrs...)
						if canInc {
							incBtn.OnClick(func() { a.AdjustFontSize(1) })
						}
						incBtn.Children(func() {
							fg := pal.Text
							if !canInc {
								fg = pal.TextMuted.Alpha(0.45)
							}
							ui.Icon(icons.plus).Style(s.FontSize(12), s.TextColor(fg))
						})
					})
				})
			})
		}

		if showUIFont {
			components.SettingRow(pal, uiFontTitle, uiFontDesc, func() {
				curLabel := a.UIFont
				if curLabel == "" {
					curLabel = a.t("settings.appearance.fontDefault")
				}
				open := a.FontPicker.Open && !a.FontPicker.MonospacedOnly
				trigAttrs := []s.Attr{
					s.MinWidth(216),
					s.MaxWidth(280),
					s.Padding(7, 11),
					s.Radius(components.RadiusControl),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.Justify(s.SpaceBetween),
					s.Align(s.Center),
					s.Gap(10),
					s.Cursor(s.CursorPointer),
					components.HoverTransition,
				}
				if open {
					trigAttrs = append(trigAttrs, s.BorderColor(pal.BorderStrong))
				} else {
					trigAttrs = append(trigAttrs, s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
				}
				var trig ui.Element
				trig = ui.ButtonBase().Key("set-ui-font-trig").
					Label(uiFontTitle + " " + curLabel).
					Style(trigAttrs...).
					OnClick(func() {
						a.openFontPicker(false, trig.Bounds())
					})
				trig.Children(func() {
					ui.Text(curLabel).Style(
						s.Font(pal.EffectiveUIFont()),
						s.FontSize(12),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.Grow(1),
						s.MinWidth(0),
					)
					ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
			})
		}

		if showMonoFont {
			components.SettingRow(pal, monoFontTitle, monoFontDesc, func() {
				curLabel := a.MonoFont
				if curLabel == "" {
					curLabel = a.t("settings.appearance.fontDefault")
				}
				open := a.FontPicker.Open && a.FontPicker.MonospacedOnly
				trigAttrs := []s.Attr{
					s.MinWidth(216),
					s.MaxWidth(280),
					s.Padding(7, 11),
					s.Radius(components.RadiusControl),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.Justify(s.SpaceBetween),
					s.Align(s.Center),
					s.Gap(10),
					s.Cursor(s.CursorPointer),
					components.HoverTransition,
				}
				if open {
					trigAttrs = append(trigAttrs, s.BorderColor(pal.BorderStrong))
				} else {
					trigAttrs = append(trigAttrs, s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
				}
				var trig ui.Element
				trig = ui.ButtonBase().Key("set-mono-font-trig").
					Label(monoFontTitle + " " + curLabel).
					Style(trigAttrs...).
					OnClick(func() {
						a.openFontPicker(true, trig.Bounds())
					})
				trig.Children(func() {
					ui.Text(curLabel).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(12),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.Grow(1),
						s.MinWidth(0),
					)
					ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
			})
		}

		if showSize || showUIFont || showMonoFont {
			ui.Box().Style(s.Width(s.Fill), s.Padding(14, 0, 0, 0)).Children(func() {
				components.Inset(pal).Key("settings-font-preview").Style(s.Padding(12, 14), s.Gap(6)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
						ui.Text(a.t("settings.appearance.fontPreview")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
						ui.Text(fmt.Sprintf("%d px", a.EffectiveFontSize())).Style(s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true))
					})
					ui.Text(a.t("settings.appearance.fontPreviewText")).Style(
						s.Font(pal.EffectiveUIFont()),
						s.FontSize(13),
						s.TextColor(pal.Text),
					)
					ui.Text(`git worktree add ~/.worktrees/feat/typography -b feat/typography`).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(12),
						s.TextColor(pal.TextSecondary),
						s.SingleLine(true),
					)
				})
			})
		}
	})
	return true
}

func (a *App) renderAgentToggle(pal components.Palette, m modelOption) {
	prov := m.Provider
	_, installed := a.isCLIInstalled(prov)
	// A missing CLI appears off while its saved preference survives re-detection.
	enabled := installed && a.EnabledAgents[prov]
	ui.Box().Key("agent-toggle").Disabled(!installed).Style(s.NoShrink(true)).Children(func() {
		swSig := ui.NewSignal(enabled)
		components.Switch(pal, "sw-agent-"+string(prov), swSig, a.tf("settings.agents.toggle", map[string]any{"agent": m.Name}), func(next bool) {
			if !next && a.enabledAgentCount() <= 1 {
				swSig.Set(true)
				a.toast(a.t("settings.agents.keepOne"))
				return
			}
			a.EnabledAgents[prov] = next
			a.updateEngineHostSettings(core.HostSettingsUpdate{EnabledAgents: a.enabledAgentIDs()})
			if next {
				a.offerHistory(prov)
			}
			a.savePreferences()
			a.markSettings()
		})
	})
}

func (a *App) renderAgentModelPickerButton(pal components.Palette, m modelOption) {
	prov := m.Provider
	defaultModelLabel := a.t("settings.agents.defaultModel")
	modelText, modelIcon, modelIconColor := a.settingsDefaultModelDisplay(pal, prov)
	pickerOpen := a.ModelPicker.Open && a.ModelPicker.ForSettings && a.ModelPicker.Provider == prov
	ui.Box().Key("agent-model-wrap-" + string(prov)).Style(s.NoShrink(true)).Children(func() {
		trigAttrs := []s.Attr{
			s.MinWidth(204),
			s.MaxWidth(268),
			s.Padding(5, 10),
			s.Radius(components.RadiusControl),
			s.Background(pal.Surface),
			s.BorderWidth(1),
			s.Justify(s.SpaceBetween),
			s.Align(s.Center),
			s.Gap(8),
			s.Cursor(s.CursorPointer),
			components.HoverTransition,
		}
		if pickerOpen {
			trigAttrs = append(trigAttrs, s.BorderColor(pal.BorderStrong))
		} else {
			trigAttrs = append(trigAttrs, s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
		}
		var modelTrig ui.Element
		modelTrig = ui.ButtonBase().Key("set-agent-model-" + string(prov)).
			Label(m.Name + " " + defaultModelLabel).
			Style(trigAttrs...).
			OnClick(func() {
				a.openSettingsModelPicker(prov, modelTrig.Bounds())
			})
		modelTrig.Children(func() {
			ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				renderBrandIcon(modelIcon, 13, modelIconColor)
				ui.Text(modelText).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
			ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
	})
}

func (a *App) renderSettingsAgents(pal components.Palette, q string) bool {
	if a.Win != nil && !a.agentUpdateChecked {
		ui.Current().Post(func() {
			if !a.agentUpdateChecked {
				a.CheckAgentUpdates(false)
			}
		})
	}
	defaultModelLabel := a.t("settings.agents.defaultModel")
	quotaMatch := matchesQuery(q, a.t("quota.title"), a.t("quota.tracking"), "quota", "usage")
	anyMatch := false
	for _, m := range availableModels {
		modelText, _, _ := a.settingsDefaultModelDisplay(pal, m.Provider)
		if quotaMatch || matchesQuery(q, m.Name, m.CLI, a.t(m.DescKey), defaultModelLabel, modelText, a.t("history.import"), "agent", "model", "default", "update", "version", "install", "更新", "版本", "安装") {
			anyMatch = true
			break
		}
	}
	if !anyMatch {
		return false
	}

	availUpdates := a.availableAgentUpdates()
	checkingAny := a.isAnyAgentChecking()

	ui.Column().Key("sec-agents").Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Padding(0, 0, 6, 0), s.Wrap(true)).Children(func() {
			ui.Column().Style(s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(a.t("settings.nav.agents")).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
				ui.Text(a.t("settings.agents.subtitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true), s.Wrap(true)).Children(func() {
				if len(availUpdates) >= 2 {
					components.PrimaryButton(pal, a.tf("settings.agents.updateAll", map[string]any{"count": len(availUpdates)}), icons.download).
						Key("agents-update-all").
						OnClick(func() { a.UpdateAllAgents() })
				}
				checkLabel := a.t("settings.agents.checkUpdates")
				checkAttrs := []s.Attr{
					s.Padding(6, 11),
					s.Radius(components.RadiusControl),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.BorderColor(pal.Border),
					s.Gap(6),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					components.HoverTransition,
				}
				if !checkingAny {
					checkAttrs = append(checkAttrs,
						s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft})),
						components.PressScale(0.975),
					)
				}
				checkBtn := ui.ButtonBase().Key("agents-check-updates").Label(checkLabel).Style(checkAttrs...)
				if !checkingAny {
					checkBtn.OnClick(func() { a.CheckAgentUpdates(true) })
				}
				checkBtn.Children(func() {
					if checkingAny {
						ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						ui.Text(a.t("settings.agents.checking")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					} else {
						ui.Icon(icons.refresh).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
						ui.Text(checkLabel).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					}
				})
				components.GhostButton(pal, a.t("settings.agents.redetect"), nil, pal.TextMuted, false).
					Key("agents-redetect").
					OnClick(func() {
						a.RefreshCLIStatus()
						a.markSettings()
					})
			})
		})

		a.renderQuotaControls(pal)

		for _, item := range availableModels {
			m := item
			desc := a.t(m.DescKey)
			prov := m.Provider
			modelText, _, _ := a.settingsDefaultModelDisplay(pal, prov)
			if !quotaMatch && !matchesQuery(q, m.Name, m.CLI, desc, defaultModelLabel, modelText, a.t("history.import"), "agent", "model", "default", "update", "version", "install", "更新", "版本", "安装") {
				continue
			}
			known, installed := a.isCLIInstalled(prov)
			updEntry := a.AgentUpdates[prov]
			inWSL := a.CLIStatus[agent.Provider(prov)].InWSL()

			ui.Column().Key("agent-row-"+string(prov)).Style(
				s.Width(s.Fill),
				s.Padding(11, 0),
				s.BorderColor(pal.BorderSubtle),
				s.Gap(8),
				s.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				// Row 1: Identity + inline version/update state on the left; contextual action + toggle on the right.
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(16)).Children(func() {
					ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Box().Style(
							s.Width(32),
							s.Height(32),
							s.Radius(9),
							s.Background(pal.Surface),
							s.BorderWidth(1),
							s.BorderColor(pal.BorderSubtle),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.NoShrink(true),
						).Children(func() {
							renderProviderIcon(prov, 17, pal)
						})
						ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text(m.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
								ui.Box().Style(s.Padding(1, 6), s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle), s.NoShrink(true)).Children(func() {
									ui.Text(m.CLI).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
								})
								if installed && !inWSL {
									a.renderAgentInlineVersionMeta(pal, updEntry)
									if auth, ok := a.CLIAuth[agent.Provider(prov)]; ok {
										switch auth.State {
										case agent.AuthStateAuthenticated:
											components.Badge(pal.SuccessBg, pal.Success, a.t("settings.agents.authReady"))
										case agent.AuthStateUnauthenticated:
											components.Badge(pal.WarningBg, pal.Warning, a.t("settings.agents.authMissing"))
										}
									}
								} else if !installed && !inWSL && known {
									a.renderAgentInlineInstallMeta(pal, updEntry)
								}
							})
							ui.Text(desc).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
					})
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if inWSL {
							components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
						} else if installed {
							a.renderAgentInlineUpdateControls(pal, m, known, updEntry)
						} else if known {
							a.renderAgentInlineInstallControls(pal, m, updEntry)
						}
						a.renderAgentToggle(pal, m)
					})
				})

				// Row 2: Default model selector (omitted for uninstalled CLIs to keep the list compact).
				if installed {
					ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 44), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(16)).Children(func() {
						ui.Text(defaultModelLabel).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true))
						a.renderAgentModelPickerButton(pal, m)
					})
				}
				if known && installed {
					ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 44), s.Align(s.Center)).Children(func() {
						a.renderHistoryImportAction(pal, prov)
					})
				}
				a.renderAgentQuota(pal, m, installed)
			})
		}
	})
	return true
}

// renderAgentInlineVersionMeta draws compact version/method/status metadata
// right beside the CLI pill on row 1, avoiding a dedicated third row.
func (a *App) renderAgentInlineVersionMeta(pal components.Palette, entry *AgentUpdateEntry) {
	if entry == nil {
		return
	}
	methodLbl := agentInstallMethodLabel(entry.InstallMethod)

	switch entry.Phase {
	case AgentUpdateChecking:
		ui.Spinner().Style(s.FontSize(10), s.TextColor(pal.TextMuted))
		ui.Text(a.t("settings.agents.checking")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))

	case AgentUpdateAvailable:
		curV := formatAgentVersion(entry.CurrentVersion)
		latV := formatAgentVersion(entry.LatestVersion)
		trans := a.tf("update.versionTransition", map[string]any{"current": curV, "latest": latV})
		ui.Box().Style(s.Padding(1, 6), s.Radius(components.RadiusPill), s.Background(pal.SuccessBg), s.NoShrink(true)).Children(func() {
			ui.Text(trans).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success), s.SingleLine(true))
		})
		if methodLbl != "" {
			ui.Text(methodLbl).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		}

	case AgentUpdateUpdating:
		ui.Spinner().Style(s.FontSize(10), s.TextColor(pal.TextSecondary))
		ui.Text(a.t("settings.agents.updating")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))

	case AgentUpdateUpdated:
		ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
		ver := formatAgentVersion(entry.CurrentVersion)
		ui.Text(a.tf("settings.agents.updatedTo", map[string]any{"version": ver})).Style(
			s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success), s.SingleLine(true),
		)

	case AgentUpdateInstalled:
		ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
		ver := formatAgentVersion(entry.CurrentVersion)
		lbl := a.t("cli.installed")
		if ver != "" {
			lbl = a.tf("settings.agents.installedVersion", map[string]any{"version": ver})
		}
		ui.Text(lbl).Style(
			s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success), s.SingleLine(true),
		)

	case AgentUpdateUpToDate:
		meta := formatAgentVersion(entry.CurrentVersion)
		if methodLbl != "" && meta != "" {
			meta += " · " + methodLbl
		} else if methodLbl != "" {
			meta = methodLbl
		}
		if meta != "" {
			ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		}

	case AgentUpdateError:
		ui.Icon(icons.alertCircle).Style(s.FontSize(11), s.TextColor(pal.Danger))
		ui.Text(a.t("settings.agents.updateFailed")).Style(s.FontSize(11), s.TextColor(pal.Danger), s.SingleLine(true))

	default:
		if entry.CurrentVersion != "" {
			meta := formatAgentVersion(entry.CurrentVersion)
			if methodLbl != "" {
				meta += " · " + methodLbl
			}
			ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		}
	}
}

// renderAgentInlineUpdateControls draws compact update actions (Update / Cancel
// / Retry / Check / Logs / Release Notes) right beside the enable toggle.
func (a *App) renderAgentInlineUpdateControls(pal components.Palette, m modelOption, known bool, entry *AgentUpdateEntry) {
	prov := m.Provider
	phase := AgentUpdateIdle
	if entry != nil {
		phase = entry.Phase
	}

	a.renderAgentLogsButton(pal, m, entry)

	if entry != nil && entry.ReleaseURL != "" && (phase == AgentUpdateAvailable || phase == AgentUpdateUpdated) {
		notesBtn := ui.ButtonBase().Key("agent-upd-notes-"+string(prov)).
			Label(a.tf("settings.agents.releaseNotesLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Width(24),
				s.Height(24),
				s.Radius(7),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			OnClick(func() {
				a.openExternalURL(entry.ReleaseURL)
			})
		notesBtn.Children(func() {
			ui.Icon(icons.external).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
	}

	switch phase {
	case AgentUpdateAvailable:
		updBtn := ui.ButtonBase().Key("agent-upd-run-"+string(prov)).
			Label(a.tf("settings.agents.updateAgentLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 10),
				s.Radius(8),
				s.Background(pal.PrimaryBg),
				s.TextColor(pal.PrimaryText),
				s.Gap(5),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft}),
				s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88))),
				components.HoverTransition,
				components.PressScale(0.97),
			).
			OnClick(func() {
				a.UpdateAgent(prov)
			})
		updBtn.Children(func() {
			ui.Icon(icons.download).Style(s.FontSize(11), s.TextColor(pal.PrimaryText))
			ui.Text(a.t("settings.agents.updateNow")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
		})

	case AgentUpdateUpdating:
		cancelBtn := ui.ButtonBase().Key("agent-upd-cancel-"+string(prov)).
			Label(a.tf("settings.agents.cancelUpdateLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 9),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
			).
			OnClick(func() {
				a.CancelAgentUpdate(prov)
			})
		cancelBtn.Children(func() {
			ui.Text(a.t("rename.cancel")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		})

	case AgentUpdateError:
		retryBtn := ui.ButtonBase().Key("agent-upd-retry-"+string(prov)).
			Label(a.tf("settings.agents.retryAgentLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 9),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Gap(4),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
			).
			OnClick(func() {
				if entry != nil && entry.LatestVersion != "" && agent.IsNewerVersion(entry.CurrentVersion, entry.LatestVersion) {
					a.UpdateAgent(prov)
				} else {
					a.CheckAgentUpdate(prov, true)
				}
			})
		retryBtn.Children(func() {
			ui.Icon(icons.refresh).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("update.retry")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		})

	case AgentUpdateChecking:
		// Inline spinner already shown beside the CLI pill.

	case AgentUpdateUpToDate:
		components.Badge(pal.SuccessBg, pal.Success, a.t("settings.agents.upToDate"))
		a.renderAgentCheckIconButton(pal, m)

	case AgentUpdateUpdated, AgentUpdateInstalled:
		a.renderAgentCheckIconButton(pal, m)

	default:
		if known {
			components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
		}
		a.renderAgentCheckIconButton(pal, m)
	}
}

func (a *App) renderAgentCheckIconButton(pal components.Palette, m modelOption) {
	prov := m.Provider
	chkBtn := ui.ButtonBase().Key("agent-upd-check-"+string(prov)).
		Label(a.tf("settings.agents.checkAgentLabel", map[string]any{"agent": m.Name})).
		Style(
			s.Width(24),
			s.Height(24),
			s.Radius(7),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).
		OnClick(func() {
			a.CheckAgentUpdate(prov, true)
		})
	chkBtn.Children(func() {
		ui.Icon(icons.refresh).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
	})
}

func (a *App) renderAgentInlineInstallMeta(pal components.Palette, entry *AgentUpdateEntry) {
	phase := AgentUpdateIdle
	if entry != nil {
		phase = entry.Phase
	}
	switch phase {
	case AgentUpdateInstalling:
		ui.Spinner().Style(s.FontSize(10), s.TextColor(pal.TextSecondary))
		ui.Text(a.t("settings.agents.installing")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
	case AgentUpdateError:
		ui.Icon(icons.alertCircle).Style(s.FontSize(11), s.TextColor(pal.Danger))
		ui.Text(a.t("settings.agents.installFailed")).Style(s.FontSize(11), s.TextColor(pal.Danger), s.SingleLine(true))
	default:
		ui.Text(a.t("cli.missing")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
	}
}

func (a *App) renderAgentInlineInstallControls(pal components.Palette, m modelOption, entry *AgentUpdateEntry) {
	c := ui.Current()
	prov := m.Provider
	phase := AgentUpdateIdle
	if entry != nil {
		phase = entry.Phase
	}

	a.renderAgentLogsButton(pal, m, entry)

	if phase != AgentUpdateInstalling {
		if installCmd := a.AgentInstallCommandPreview(prov); installCmd != "" {
			copyKey := "copy-install-cmd-" + string(prov)
			copied := a.isCopied(copyKey)
			copyBtn := ui.ButtonBase().Key("agent-inst-copy-"+string(prov)).
				Label(a.tf("settings.agents.copyInstallCmdLabel", map[string]any{"agent": m.Name})).
				Style(
					s.Width(24),
					s.Height(24),
					s.Radius(7),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).
				OnClick(func() {
					c.WriteClipboard(installCmd)
					a.markCopied(copyKey)
					c.Toast(a.t("toast.installCmdCopied"))
				})
			copyBtn.Children(func() {
				ic := icons.copyIcon
				col := pal.TextMuted
				if copied {
					ic = icons.check
					col = pal.Success
				}
				ui.Icon(ic).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(12), s.TextColor(col))
			})
		}
	}

	switch phase {
	case AgentUpdateInstalling:
		cancelBtn := ui.ButtonBase().Key("agent-inst-cancel-"+string(prov)).
			Label(a.tf("settings.agents.cancelInstallLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 9),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
			).
			OnClick(func() {
				a.CancelAgentInstall(prov)
			})
		cancelBtn.Children(func() {
			ui.Text(a.t("rename.cancel")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		})

	case AgentUpdateError:
		retryBtn := ui.ButtonBase().Key("agent-inst-retry-"+string(prov)).
			Label(a.tf("settings.agents.retryInstallLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 9),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Gap(4),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
			).
			OnClick(func() {
				a.InstallAgent(prov)
			})
		retryBtn.Children(func() {
			ui.Icon(icons.refresh).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("update.retry")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		})

	default:
		instBtn := ui.ButtonBase().Key("agent-inst-run-"+string(prov)).
			Label(a.tf("settings.agents.installAgentLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 10),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Gap(5),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft})),
				components.HoverTransition,
				components.PressScale(0.97),
			).
			OnClick(func() {
				a.InstallAgent(prov)
			})
		instBtn.Children(func() {
			ui.Icon(icons.download).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("settings.agents.installNow")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
		})
	}
}

func (a *App) renderAgentLogsButton(pal components.Palette, m modelOption, entry *AgentUpdateEntry) {
	if !agentUpdateHasLogs(entry) {
		return
	}
	prov := m.Provider
	logLbl := a.t("settings.agents.showLogs")
	logBtn := ui.ButtonBase().Key("agent-upd-logs-open-"+string(prov)).
		Label(m.Name+" "+logLbl).
		Style(
			s.Padding(3, 8),
			s.Radius(7),
			s.Gap(4),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).
		OnClick(func() {
			a.openAgentLogModal(prov)
		})
	logBtn.Children(func() {
		ui.Icon(icons.terminal).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		ui.Text(logLbl).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
	})
}

func (a *App) renderSettingsWorktrees(pal components.Palette, q string) bool {
	rootT, rootD := a.t("settings.worktrees.root"), a.t("settings.worktrees.rootDesc")
	baseT, baseD := a.t("settings.worktrees.baseBranch"), a.t("settings.worktrees.baseBranchDesc")
	setupT, setupD := a.t("settings.worktrees.setupScript"), a.t("settings.worktrees.setupScriptDesc")

	sRoot := matchesQuery(q, rootT, rootD, "worktree", "git")
	sBase := matchesQuery(q, baseT, baseD, "branch", "main")
	sSetup := matchesQuery(q, setupT, setupD, "setup.sh")
	if !sRoot && !sBase && !sSetup {
		return false
	}

	ui.Column().Key("sec-worktrees").Style(s.Width(s.Fill)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.worktrees"), a.t("settings.worktrees.subtitle"))

		if sRoot {
			components.SettingRow(pal, rootT, rootD, func() {
				ui.Box().Style(s.Width(250)).Children(func() {
					components.TextField(pal, "set-wt-root", a.sig.worktreeRoot, "~/.worktrees").OnSubmit(func() {
						a.WorktreeRoot = a.sig.worktreeRoot.Peek()
						root := a.WorktreeRoot
						a.updateEngineHostSettings(core.HostSettingsUpdate{WorktreeRoot: &root})
						a.savePreferences()
					})
				})
			})
		}
		if sBase {
			components.SettingRow(pal, baseT, baseD, func() {
				ui.Box().Style(s.Width(250)).Children(func() {
					components.TextField(pal, "set-base-branch", a.sig.defaultBaseBranch, "main").OnSubmit(func() {
						a.DefaultBaseBranch = a.sig.defaultBaseBranch.Peek()
						a.savePreferences()
					})
				})
			})
		}
		if sSetup {
			components.SettingRow(pal, setupT, setupD, func() {
				components.Switch(pal, "sw-setup", a.sig.runSetupScript, setupT, func(next bool) {
					a.RunSetupScript = next
					setup := next
					a.updateEngineHostSettings(core.HostSettingsUpdate{RunSetupScript: &setup})
					a.savePreferences()
				})
			})
		}
	})
	return true
}

func (a *App) claudeHookSnippet() string {
	baseURL := "http://127.0.0.1:" + a.HookPort
	if transportURL := a.hookTransportURL(); transportURL != "" {
		baseURL = transportURL
	}
	return `{
  "hooks": {
    "PreToolUse": [{
      "hooks": [{
        "type": "command",
        "command": "curl -sS -X POST \"${COVE_HOOK_URL:-` + baseURL + `/hook/default}?wait=1\" -H 'Content-Type: application/json' -d @-"
      }]
    }],
    "Stop": [{
      "hooks": [{
        "type": "command",
        "command": "curl -sS -X POST \"${COVE_HOOK_URL:-` + baseURL + `/hook/default}\" -H 'Content-Type: application/json' -d '{\"event\":\"Stop\"}'"
      }]
    }]
  }
}`
}

func (a *App) renderSettingsChat(pal components.Palette, q string) bool {
	shT, shD := a.t("settings.chat.showHookOutput"), a.t("settings.chat.showHookOutputDesc")

	sSh := matchesQuery(q, shT, shD, "hook", "output", "runs", "chat", "reply", "钩子", "输出", "对话")
	if !sSh {
		return false
	}

	ui.Column().Key("sec-chat").Style(s.Width(s.Fill)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.chat"), a.t("settings.chat.subtitle"))

		if sSh {
			components.SettingRow(pal, shT, shD, func() {
				components.Switch(pal, "sw-show-hook-output", a.sig.showHookOutput, a.tf("settings.toggleOption", map[string]any{"label": shT}), func(on bool) {
					if a.HideHookOutput == !on {
						return
					}
					a.HideHookOutput = !on
					a.savePreferences()
					a.markChat()
				})
			})
		}
	})
	return true
}

func (a *App) renderSettingsNotifications(pal components.Palette, q string) bool {
	c := ui.Current()
	apT, apD := a.t("settings.notifications.approval"), a.t("settings.notifications.approvalDesc")
	cpT, cpD := a.t("settings.notifications.complete"), a.t("settings.notifications.completeDesc")
	ptT, ptD := a.t("settings.notifications.hookPort"), a.t("settings.notifications.hookPortDesc")
	hkT, hkD := a.t("settings.notifications.hookSetup"), a.t("settings.notifications.hookSetupDesc")

	sAp := matchesQuery(q, apT, apD, "approval", "hook")
	sCp := matchesQuery(q, cpT, cpD, "complete")
	sPt := matchesQuery(q, ptT, ptD, "port", "hook")
	sHk := matchesQuery(q, hkT, hkD, "hook", "claude", "json")
	if !sAp && !sCp && !sPt && !sHk {
		return false
	}

	ui.Column().Key("sec-notifications").Style(s.Width(s.Fill)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.notifications"), a.t("settings.notifications.subtitle"))

		if sAp {
			components.SettingRow(pal, apT, apD, func() {
				components.Switch(pal, "sw-notify-ap", a.sig.notifyApproval, apT, func(next bool) {
					a.NotifyApproval = next
					a.savePreferences()
				})
			})
		}
		if sCp {
			components.SettingRow(pal, cpT, cpD, func() {
				components.Switch(pal, "sw-notify-cp", a.sig.notifyComplete, cpT, func(next bool) {
					a.NotifyComplete = next
					a.savePreferences()
				})
			})
		}
		if sPt {
			components.SettingRow(pal, ptT, ptD, func() {
				ui.Box().Style(s.Width(140)).Children(func() {
					components.TextField(pal, "set-hook-port", a.sig.hookPort, "54912").OnSubmit(func() {
						a.HookPort = a.sig.hookPort.Peek()
						a.savePreferences()
					})
				})
			})
		}
		if sHk {
			endpoint := "http://127.0.0.1:" + a.HookPort + "/hook/<thread-id>"
			if transportURL := a.hookTransportURL(); transportURL != "" {
				endpoint = transportURL + "/hook/<thread-id>"
			}
			components.SettingRow(pal, hkT, hkD+"\n"+endpoint, func() {
				hookCopied := a.isCopied("copy-hook-json")
				btnAttrs := []s.Attr{
					s.Padding(6, 11),
					s.Radius(components.RadiusControl),
					s.BorderWidth(1),
					s.Gap(6),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					components.PressScale(0.97),
					components.StatusMorphTransition,
				}
				if hookCopied {
					btnAttrs = append(btnAttrs, s.Background(pal.SuccessBg), s.BorderColor(pal.Success.Alpha(0.35)))
				} else {
					btnAttrs = append(btnAttrs, s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft})))
				}
				copyBtn := ui.ButtonBase().Key("copy-hook-json").Label(a.t("settings.notifications.copyHookConfig")).Style(btnAttrs...).OnClick(func() {
					c.WriteClipboard(a.claudeHookSnippet())
					a.markCopied("copy-hook-json")
				})
				copyBtn.Children(func() {
					ic := icons.copyIcon
					fg := pal.Text
					icCol := pal.TextMuted
					lbl := a.t("settings.notifications.copyHookConfig")
					if hookCopied {
						ic = icons.check
						fg = pal.Success
						icCol = pal.Success
						lbl = a.t("common.copied")
					}
					ui.Icon(ic).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(13), s.TextColor(icCol))
					ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
				})
			})
		}
	})
	return true
}

// renderMobileSyncNetworkRow shows the Relay / Tailscale / LAN pairing switch
// when remote routes are available, or (when showMissingHint is true, such as
// inside the QR modal) a Tailscale hint with a re-detect action otherwise.
// keyPrefix scopes widget keys because Settings and the QR modal render this
// row at the same time.
func (a *App) renderMobileSyncNetworkRow(pal components.Palette, keyPrefix string, showMissingHint bool) {
	tsURL := a.RemoteTailscaleURL()
	customURL := a.RemoteCustomURL()
	relayURL := a.RemoteRelayURL()
	if tsURL == "" && customURL == "" && relayURL == "" {
		if !showMissingHint {
			return
		}
		ui.Row().Key(keyPrefix+"-missing").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Text(a.t("settings.general.mobileSyncTailscaleMissing")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.Grow(1), s.MinWidth(0))
			components.GhostButton(pal, a.t("settings.general.mobileSyncDetect"), icons.refresh, pal.TextSecondary, false).Key(keyPrefix + "-detect").OnClick(func() {
				a.refreshTailscaleAsync()
			})
		})
		return
	}

	type netChoice struct {
		mode  string
		label string
	}
	var choices []netChoice
	if relayURL != "" {
		choices = append(choices, netChoice{mode: mobileSyncNetworkRelay, label: a.t("settings.general.mobileSyncViaRelay")})
	}
	if customURL != "" {
		choices = append(choices, netChoice{mode: mobileSyncNetworkCustom, label: a.t("settings.remote.mobileSyncViaCustom")})
	}
	if tsURL != "" {
		tsMode := ""
		if relayURL != "" || customURL != "" {
			tsMode = mobileSyncNetworkTailscale
		}
		choices = append(choices, netChoice{mode: tsMode, label: a.t("settings.general.mobileSyncViaTailscale")})
	}
	choices = append(choices, netChoice{mode: mobileSyncNetworkLAN, label: a.t("settings.general.mobileSyncViaLAN")})

	activeIdx := 0
	activeURL := a.RemotePairingURL()
	for i, ch := range choices {
		switch ch.mode {
		case mobileSyncNetworkRelay:
			if activeURL == relayURL {
				activeIdx = i
			}
		case mobileSyncNetworkCustom:
			if activeURL == customURL {
				activeIdx = i
			}
		case mobileSyncNetworkLAN:
			if activeURL == a.RemoteLANURL() {
				activeIdx = i
			}
		default:
			if activeURL == tsURL {
				activeIdx = i
			}
		}
	}

	labels := make([]string, len(choices))
	for i, ch := range choices {
		labels[i] = ch.label
	}

	ui.Column().Key(keyPrefix).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Text(a.t("settings.general.mobileSyncVia")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			netSeg := ui.NewSignal(activeIdx)
			ui.Watch(netSeg.Get, func(next, _ int) {
				if next >= 0 && next < len(choices) {
					a.SetMobileSyncNetwork(choices[next].mode)
				}
			})
			components.Segmented(pal, netSeg, false, labels...)
		})
		// Plain-HTTP tailnet URLs work, but HTTPS via `tailscale serve` avoids
		// iOS ATS edge cases, so nudge users toward it until it is detected.
		if showMissingHint && tsURL != "" && activeURL == tsURL && strings.HasPrefix(tsURL, "http://") {
			ui.Text(a.tf("settings.general.mobileSyncServeTip", map[string]any{"port": a.remoteListenPort()})).
				Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		}
	})
}

func (a *App) renderMobileSyncTailscaleRow(pal components.Palette) {
	tsURL := a.RemoteTailscaleURL()
	statusText := a.t("settings.remote.tailscaleStatusMissing")
	statusCol := pal.TextMuted
	desc := a.t("settings.general.mobileSyncTailscaleMissing")
	if tsURL != "" {
		statusText = a.t("settings.remote.tailscaleStatusReady")
		statusCol = pal.Success
		desc = a.tf("settings.remote.tailscaleDetected", map[string]any{"url": tsURL})
		if strings.HasPrefix(tsURL, "http://") {
			desc += "\n" + a.tf("settings.general.mobileSyncServeTip", map[string]any{"port": a.remoteListenPort()})
		}
	}

	ui.Column().Key("set-mobile-tailscale").Style(s.Width(s.Fill)).Children(func() {
		components.SettingRow(pal, a.t("settings.remote.tailscaleTitle"), desc, func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
					ui.Box().Style(
						s.Width(6),
						s.Height(6),
						s.Radius(components.RadiusPill),
						s.Background(statusCol),
						s.NoShrink(true),
					)
					ui.Text(statusText).Style(
						s.FontSize(11),
						s.TextColor(statusCol),
						s.SingleLine(true),
					)
				})
				components.SecondaryButton(pal, a.t("settings.general.mobileSyncDetect"), icons.refresh).Key("set-ts-detect").OnClick(func() {
					a.refreshTailscaleAsync()
				})
			})
		})
	})
}

func (a *App) renderMobileSyncCustomRow(pal components.Palette) {
	customURL := a.RemoteCustomURL()
	statusText := a.t("settings.remote.customStatusOff")
	statusCol := pal.TextMuted
	if customURL != "" {
		statusText = a.t("settings.remote.customStatusReady")
		statusCol = pal.Success
	}
	applyCustom := func() {
		_ = a.ConfigureCustomSyncURL(a.sig.customSyncURL.Peek())
	}

	ui.Column().Key("set-mobile-custom").Style(s.Width(s.Fill)).Children(func() {
		components.SettingRow(pal, a.t("settings.remote.customTitle"), a.tf("settings.remote.customDesc", map[string]any{"port": a.remoteListenPort()}), func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
				ui.Box().Style(
					s.Width(6),
					s.Height(6),
					s.Radius(components.RadiusPill),
					s.Background(statusCol),
					s.NoShrink(true),
				)
				ui.Text(statusText).Style(
					s.FontSize(11),
					s.TextColor(statusCol),
					s.SingleLine(true),
				)
			})
		})

		components.Inset(pal).Key("set-custom-card").Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Margin(8, 0, 8, 0),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Row().Key("set-custom-form").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						components.TextField(pal, "set-custom-url", a.sig.customSyncURL, a.t("settings.remote.customURLPlaceholder")).OnSubmit(applyCustom)
					})
					components.SecondaryButton(pal, a.t("settings.remote.customApply"), icons.check).Key("set-custom-apply").OnClick(applyCustom)
					if customURL != "" {
						components.GhostButton(pal, a.t("settings.remote.customClear"), icons.closeX, pal.TextMuted, false).Key("set-custom-clear").OnClick(func() {
							_ = a.ConfigureCustomSyncURL("")
						})
					}
				})
				if errMsg := a.RemoteCustomError(); errMsg != "" {
					ui.Text(errMsg).Style(s.FontSize(11), s.TextColor(pal.Danger))
				}
			})
		})
	})
}

func (a *App) renderMobileSyncRelayRow(pal components.Palette, readOnly bool) {
	st := a.RemoteRelayStatus()
	statusText := a.t("settings.general.relayStatusOff")
	statusCol := pal.TextMuted
	if a.RelayEnabled {
		switch st.State {
		case remote.RelayConnected:
			statusText = a.t("settings.general.relayStatusConnected")
			statusCol = pal.Success
		case remote.RelayConnecting:
			statusText = a.t("settings.general.relayStatusConnecting")
			statusCol = pal.Warning
		case remote.RelayReconnecting:
			statusText = a.t("settings.general.relayStatusReconnecting")
			statusCol = pal.Warning
		case remote.RelayAuthError:
			statusText = a.t("settings.general.relayStatusAuthError")
			statusCol = pal.Danger
		}
	}

	ui.Column().Key("set-mobile-relay").Style(s.Width(s.Fill)).Children(func() {
		components.SettingRow(pal, a.t("settings.general.relayTitle"), a.t("settings.general.relayDesc"), func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
					ui.Box().Style(
						s.Width(6),
						s.Height(6),
						s.Radius(components.RadiusPill),
						s.Background(statusCol),
						s.NoShrink(true),
					)
					ui.Text(statusText).Style(
						s.FontSize(11),
						s.TextColor(statusCol),
						s.SingleLine(true),
					)
				})
				relaySig := ui.NewSignal(a.RelayEnabled)
				components.Switch(pal, "set-relay-toggle", relaySig, a.t("settings.general.relayTitle"), func(on bool) {
					if on {
						a.RelayEnabled = true
						a.savePreferences()
						if strings.TrimSpace(a.RelayURL) != "" && strings.TrimSpace(a.RelaySecret) != "" {
							_ = a.ConfigureRelay(a.RelayURL, a.RelaySecret, true)
						} else {
							a.markSettings()
						}
					} else {
						_ = a.ConfigureRelay(a.RelayURL, a.RelaySecret, false)
					}
				})
			})
		})

		if a.RelayEnabled {
			applyRelay := func() {
				_ = a.ConfigureRelay(a.sig.relayURL.Peek(), a.sig.relaySecret.Peek(), true)
			}
			components.Inset(pal).Key("set-relay-card").Style(
				s.Width(s.Fill),
				s.Padding(10, 12),
				s.Margin(8, 0, 8, 0),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.Row().Key("set-relay-form").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							components.TextField(pal, "set-relay-url", a.sig.relayURL, a.t("settings.general.relayURLPlaceholder")).OnSubmit(applyRelay)
						})
						ui.Box().Style(s.Width(180), s.NoShrink(true)).Children(func() {
							secret := a.sig.relaySecret
							if readOnly {
								secret = ui.NewSignal("••••••")
							}
							components.TextField(pal, "set-relay-secret", secret, a.t("settings.general.relaySecretPlaceholder")).OnSubmit(applyRelay)
						})
						btnLabel := a.t("settings.general.relayConnect")
						if st.State == remote.RelayConnected || st.State == remote.RelayReconnecting {
							btnLabel = a.t("settings.general.relayReconnect")
						}
						components.SecondaryButton(pal, btnLabel, icons.refresh).Key("set-relay-apply").OnClick(applyRelay)
					})
					if errMsg := a.RemoteRelayError(); errMsg != "" {
						ui.Text(errMsg).Style(s.FontSize(11), s.TextColor(pal.Danger))
					}
				})
			})
		}
	})
}
