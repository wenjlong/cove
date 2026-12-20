package coveui

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const defaultBotPanelWidth float32 = 420

func (a *App) renderBotSplit(content func(), current func() *bots.Bot, inspector func(*bots.Bot)) {
	center := func() {
		ui.Column().Key("bots-center-stage").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(content)
	}
	// Only visibility changes should rebuild the split, never streaming updates.
	ui.Show(func() bool { return current() != nil }, func() {
		ui.Split(a.sig.botPanelWidth, center, func() {
			// Key the inspector by bot ID so streaming chunks and resident refreshes
			// update sections in place without remounting the ScrollView or file editors.
			ui.DynamicOn(func() string {
				if b := current(); b != nil {
					return b.ID
				}
				return ""
			}, func(botID string) {
				if botID == "" {
					return
				}
				if b := ui.Untrack(current); b != nil {
					inspector(b)
				}
			})
		}).Second().Gap(0).Reset(defaultBotPanelWidth).
			Limits(ui.SplitLimits{FirstMin: 200, SecondMin: 300}).
			Key("bots-inspector-split").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
	}, center)
}

func (a *App) renderBotInspector(pal components.Palette, b *bots.Bot) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	botID := b.ID
	inspScroll := a.botScrollStateForHost(host, "insp:"+botID)
	ui.Watch(st.inspectorTab.Get, func(tab, prev int) {
		if tab != prev {
			inspScroll.ScrollTo(0, 0)
		}
	})

	ui.Column().Key("bot-inspector-"+botID).Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(pal.Background), s.BorderWidth(0, 0, 0, 1), s.BorderColor(pal.BorderSubtle),
	).Children(func() {
		// 5-Tab Segmented Bar
		ui.Box().Style(s.Width(s.Fill), s.Padding(8, 12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(func() string {
				watchBotHost(host)
				needsCount := 0
				if cur := host.botByID(botID); cur != nil {
					needsCount = botNeedsCount(cur)
				}
				return fmt.Sprintf("%s:%d", a.sig.locale.Get(), needsCount)
			}, func(_ string) {
				needsCount := 0
				if cur := host.botByID(botID); cur != nil {
					needsCount = botNeedsCount(cur)
				}
				homeLbl := a.t("bots.insp.home")
				if needsCount > 0 {
					homeLbl = fmt.Sprintf("%s %d", homeLbl, needsCount)
				}
				components.Segmented(pal, st.inspectorTab, true,
					homeLbl,
					a.t("bots.insp.connectors"),
					a.t("bots.insp.memory"),
					a.t("bots.insp.security"),
					a.t("bots.insp.diff"),
				)
			})
		})

		// Tab Body — keep the outer ScrollView stably mounted and TrackScroll-backed
		// so revision refreshes preserve the user's reading position.
		ui.ScrollView().Key("bot-insp-scroll-"+botID).TrackScroll(inspScroll).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(12, 14)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				ui.DynamicOn(func() string {
					return fmt.Sprintf("%s:%d", a.sig.locale.Get(), st.inspectorTab.Get())
				}, func(_ string) {
					if st.inspectorTab.Peek() == botInspMemory {
						a.renderBotInspMemory(pal, botID)
						return
					}
					ui.Dynamic(func() {
						watchBotHost(host)
						cur := host.botByID(botID)
						if cur == nil {
							return
						}
						switch st.inspectorTab.Peek() {
						case botInspConnectors:
							a.renderBotInspConnectors(pal, cur)
						case botInspSecurity:
							a.renderBotInspSecurity(pal, cur)
						case botInspDiff:
							a.renderBotInspDiff(pal, cur)
						default:
							a.renderBotInspHome(pal, cur)
						}
					})
				})
			})
		})

		// Footer
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 14), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			if host.isRemote() {
				label := a.tf("bots.remote.runningOn", map[string]any{"host": host.hostLabel()})
				ui.Text(label).Tooltip(host.hostID()).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
			} else {
				dir := host.markdownWorkdir(b)
				ui.Text(shortenLocalDisplayPath(dir, "")).Tooltip(dir).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
			}
			if _, ok := host.(botSimulateHost); ok {
				ui.DynamicOn(a.sig.locale.Get, func(_ string) {
					components.SecondaryButton(pal, a.t("bots.simulateShort"), nil).Key("insp-foot-sim").OnClick(func() {
						a.openSimInboundModal()
					})
				})
			}
		})
	})
}

func (a *App) renderBotInspHome(pal components.Palette, b *bots.Bot) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	reassignHost, canReassign := host.(botItemReassignHost)

	var needs, waiting, inProg, closed []bots.BotItem
	for _, it := range b.Items {
		switch {
		case it.Status == bots.ItemNeedsYou && it.Resolved == "":
			needs = append(needs, it)
		case it.Status == bots.ItemWaiting:
			waiting = append(waiting, it)
		case it.Status == bots.ItemInProgress:
			inProg = append(inProg, it)
		default:
			closed = append(closed, it)
		}
	}

	// NEEDS YOU
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.tf("bots.insp.needsYou", map[string]any{"count": len(needs)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		components.GhostButton(pal, a.t("inbox.title")+" →", nil, pal.TextSecondary, false).Key("insp-to-inbox").OnClick(func() {
			a.setActivePage("inbox")
		})
	})
	if len(needs) == 0 {
		components.Inset(pal).Style(s.Padding(12)).Children(func() {
			ui.Text(a.t("bots.insp.noNeedsYou")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
	} else {
		for _, item := range needs {
			it := item
			components.Card(pal).Style(s.Padding(10, 12)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
						components.Badge(pal.WarningBg, pal.Warning, fmt.Sprintf("#%d · %s", it.Num, a.botItemKindLabel(it.Kind)))
						if canReassign {
							// Reassign actions: transfer to another Bot (wake handoff) or Me.
							ui.Row().Style(s.Gap(4)).Children(func() {
								for _, other := range host.bots() {
									if other.ID == b.ID {
										continue
									}
									targetID := other.ID
									targetName := other.Name
									components.GhostButton(pal, "→ "+targetName, nil, pal.TextMuted, false).Key("reassign-" + it.ID + "-" + targetID).OnClick(func() {
										woke, err := reassignHost.reassignItem(b.ID, it.ID, targetID)
										if err == nil && woke {
											a.showToast(a.tf("bots.toastReassignedBot", map[string]any{"num": it.Num, "bot": targetName}))
										}
										markBotHost(host)
									})
									break
								}
								components.GhostButton(pal, "→ "+a.t("bots.meLabel"), nil, pal.TextMuted, false).Key("reassign-me-" + it.ID).OnClick(func() {
									_, _ = reassignHost.reassignItem(b.ID, it.ID, "Me")
									a.showToast(a.tf("bots.toastReassignedMe", map[string]any{"num": it.Num}))
									markBotHost(host)
								})
							})
						}
					})
					ui.Text(it.Title).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					if it.Origin != "" {
						ui.Text(it.Origin).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
					}
					ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
						for idx, sug := range it.Suggestions {
							choice := sug
							key := fmt.Sprintf("insp-resolve-%s-%d", it.ID, idx)
							if idx == 0 {
								components.PrimaryButton(pal, choice, nil).Key(key).OnClick(func() {
									host.resolveItem(b.ID, it.ID, choice, nil)
								})
							} else {
								components.SecondaryButton(pal, choice, nil).Key(key).OnClick(func() {
									host.resolveItem(b.ID, it.ID, choice, nil)
								})
							}
						}
					})
				})
			})
		}
	}

	// WAITING / IN PROGRESS / CLOSED
	if len(waiting) > 0 {
		ui.Text(a.tf("bots.insp.waiting", map[string]any{"count": len(waiting)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		for _, it := range waiting {
			components.Inset(pal).Style(s.Padding(8, 10)).Children(func() {
				ui.Column().Style(s.Gap(2)).Children(func() {
					ui.Text(fmt.Sprintf("#%d %s", it.Num, it.Title)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					ui.Text(it.WaitReason).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
				})
			})
		}
	}

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.tf("bots.insp.inProgress", map[string]any{"count": len(inProg)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		if len(closed) > 0 {
			lbl := a.tf("bots.insp.showClosed", map[string]any{"count": len(closed)})
			if st.showClosed {
				lbl = a.t("bots.insp.hideClosed")
			}
			components.GhostButton(pal, lbl, nil, pal.TextMuted, false).Key("insp-toggle-closed").OnClick(func() {
				st.showClosed = !st.showClosed
				markBotHost(host)
			})
		}
	})
	if st.showClosed {
		for _, it := range closed {
			components.Inset(pal).Style(s.Padding(6, 10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
					ui.Text(fmt.Sprintf("#%d %s", it.Num, it.Title)).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
					components.Badge(pal.SuccessBg, pal.Success, a.t("bots.doneLabel"))
				})
			})
		}
	}

	var draft *ui.Signal[string]
	if st.viewKind == botViewChat {
		draft = st.composerDraft
	}
	a.renderBotGoals(pal, b, host.goalBoard(b.ID), host.bots(), &st.goals, draft, func() { markBotHost(host) }, func(change bots.GoalChange, ok func()) {
		host.changeGoal(b.ID, change, ok)
	})

	// AUTOMATIONS (New + Edit + Switch + Run Now)
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.tf("bots.insp.automations", map[string]any{"count": len(b.Automations)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		components.GhostButton(pal, a.t("bots.auto.newBtn"), nil, pal.TextSecondary, false).Key("au-new-btn").OnClick(func() {
			a.openAutomationModal(nil)
		})
	})
	if len(b.Automations) == 0 {
		components.Inset(pal).Style(s.Padding(10)).Children(func() {
			ui.Text(a.t("bots.insp.noAutomations")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
	} else {
		components.Card(pal).Style(s.Padding(4, 12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				for _, auto := range b.Automations {
					au := auto
					onSig := ui.NewSignal(au.Enabled)
					ui.Row().Key("au-row-"+au.ID).Style(
						s.Width(s.Fill), s.Padding(8, 0), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
						s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
								components.Badge(pal.SurfaceMuted, pal.TextSecondary, au.Trigger)
								ui.Text(au.Title).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
							})
							meta := au.Schedule
							if au.SilentWhenOK {
								meta += " · " + a.t("bots.auto.silentBadge")
							}
							if au.LastRun != "" {
								meta += " · " + au.LastRun
							}
							ui.Text(meta).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
						ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
							components.IconButton(pal, a.t("bots.auto.editTip"), icons.edit, false).Key("au-edit-" + au.ID).OnClick(func() {
								cp := au
								a.openAutomationModal(&cp)
							})
							components.GhostButton(pal, a.t("bots.insp.runNow"), nil, pal.TextSecondary, false).Key("au-run-" + au.ID).OnClick(func() {
								host.runAutomation(b.ID, au.ID, func() {
									a.showToast(a.tf("bots.toastRunNow", map[string]any{"title": au.Title}))
								})
							})
							components.Switch(pal, "au-sw-"+au.ID, onSig, au.Title, func(bool) {
								host.toggleAutomation(b.ID, au.ID, nil)
							})
						})
					})
				}
			})
		})
	}

	// ACTIVITY LOG
	ui.Text(a.tf("bots.insp.activity", map[string]any{"count": len(b.Activity)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
	components.Card(pal).Style(s.Padding(6, 12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			if len(b.Activity) == 0 {
				ui.Text(a.t("bots.insp.noActivity")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				return
			}
			maxRows := min(len(b.Activity), 6)
			for i := 0; i < maxRows; i++ {
				act := b.Activity[i]
				dot := pal.Success
				if act.Status == "warn" {
					dot = pal.Warning
				} else if act.Status == "error" {
					dot = pal.Danger
				}
				ui.Column().Key(fmt.Sprintf("act-%d-%s", i, act.ID)).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(dot), s.NoShrink(true))
						ui.Text(act.Trigger).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
						ui.Text(act.Time.Local().Format("15:04")).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
					})
					ui.Text(act.Summary).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
				})
			}
		})
	})
}

func (a *App) renderBotInspConnectors(pal components.Palette, b *bots.Bot) {
	host := a.activeBotHost()
	rotHost, canRotate := host.(botWebhookRotateHost)
	metaByKind := map[bots.ConnectorKind]bots.ConnectorMeta{}
	for _, m := range bots.ConnectorCatalog() {
		metaByKind[m.Kind] = m
	}

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.tf("bots.insp.enabledConnectors", map[string]any{"count": len(b.Connectors)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		components.PrimaryButton(pal, a.t("bots.addConnector"), icons.plus).Key("insp-add-conn").OnClick(func() {
			a.openAddConnectorModal()
		})
	})

	if len(b.Connectors) == 0 {
		components.Inset(pal).Style(s.Padding(12)).Children(func() {
			ui.Text(a.t("bots.insp.noConnectors")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		return
	}

	for _, conn := range b.Connectors {
		c := conn
		cKey := c.Key()
		meta := metaByKind[c.Kind]
		name := c.DisplayName(a.botConnectorName(c.Kind))
		transport := a.botConnectorTransport(c.Kind, meta.Transport)
		if bots.IsCLIConnector(c) {
			transport = a.tf("bots.apps.cliModeTarget", map[string]any{"bin": strings.Join(bots.CLIBinariesFromConfig(c), ", ")})
		} else if c.Kind == bots.ConnectorMCP && (strings.EqualFold(strings.TrimSpace(c.Settings["transport"]), "stdio") || strings.TrimSpace(c.Settings["command"]) != "") {
			transport = a.t("bots.apps.mcpStdio")
		} else if urls := bots.MCPURLsFromConfig(c); len(urls) > 1 {
			transport = a.tf("bots.apps.multiMCPTarget", map[string]any{"count": len(urls)})
		}
		how := a.botConnectorHowToAsk(c.Kind, meta.HowToAsk)
		how = strings.ReplaceAll(strings.ReplaceAll(how, "{slug}", b.Slug), "{name}", b.Name)
		how = strings.ReplaceAll(how, "{hook_id}", c.HookID)
		swSig := ui.NewSignal(c.Enabled)
		components.Card(pal).Key("connector-" + b.ID + "-" + cKey).Style(s.Padding(10, 12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(9), s.Grow(1), s.MinWidth(0)).Children(func() {
						renderBotAppIcon(pal, c.Kind, 28)
						ui.Column().Style(s.Gap(1), s.MinWidth(0), s.Grow(1)).Children(func() {
							ui.Text(name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
							ui.Text(transport).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
						components.Switch(pal, "conn-sw-"+cKey, swSig, name, func(on bool) {
							c.Enabled = on
							host.configureConnector(b.ID, c, "", nil)
						})
						components.IconButton(pal, a.t("bots.apps.edit")+" "+name, icons.edit, false).Key("conn-edit-" + cKey).Tooltip(a.t("bots.apps.edit")).OnClick(func() {
							a.openEditConnectorModal(b, c)
						})
						components.IconButton(pal, a.t("bots.apps.disconnect")+" "+name, icons.trash, false).Key("conn-rm-" + cKey).Tooltip(a.t("bots.apps.disconnect")).OnClick(func() {
							host.removeConnectorByID(b.ID, c.Kind, c.ID, nil)
						})
					})
				})
				if state := host.connectorState(b.ID, c); state != "" {
					color := pal.TextMuted
					switch state {
					case "connected":
						color = pal.Success
					case "missingSecret", "missingAppID", "failed", "retrying":
						color = pal.Warning
					}
					ui.Text(a.t("bots.connection."+state)).Style(s.FontSize(12), s.TextColor(color))
				}
				components.Inset(pal).Style(s.Padding(6, 9)).Children(func() {
					ui.Column().Style(s.Gap(2)).Children(func() {
						ui.Text(a.tf("bots.conn.howLabel", map[string]any{"how": how})).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary))
						if c.Target != "" {
							ui.Text(a.tf("bots.conn.targetLabel", map[string]any{"target": c.Target})).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						}
					})
				})
				if c.Kind == bots.ConnectorWebhook {
					ui.Row().Style(s.Gap(6)).Children(func() {
						components.SecondaryButton(pal, a.t("bots.copyWebhookURL"), icons.copyIcon).Key("wh-copy-" + c.HookID).OnClick(func() {
							a.copyText(c.Target)
							a.showToast(a.t("bots.toastWebhookCopied"))
						})
						if canRotate {
							components.GhostButton(pal, a.t("bots.rotateKey"), icons.refresh, pal.TextSecondary, false).Key("wh-rot-" + c.HookID).OnClick(func() {
								if _, err := rotHost.rotateWebhookSecret(b.ID); err != nil {
									a.showToast(err.Error())
								} else {
									a.showToast(a.t("bots.toastKeyRotated"))
								}
								markBotHost(host)
							})
						}
					})
				}
			})
		})
	}
}

func (a *App) renderBotInspMemory(pal components.Palette, botID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	agentsHost, canAgentsMD := host.(botAgentsMDHost)
	abilitiesHost, canAbilities := host.(botAbilitiesHost)

	tabIDs := []int{botMemSoul, botMemMemory, botMemHeartbeat}
	tabLabels := []string{"SOUL", "MEMORY", "HEARTBEAT"}
	if canAgentsMD {
		tabIDs = append(tabIDs, botMemAgents)
		tabLabels = append(tabLabels, "AGENTS")
	}
	tabIDs = append(tabIDs, botMemJSON)
	tabLabels = append(tabLabels, "JSON")

	curTab := st.memoryFileTab.Peek()
	segIdx := slices.Index(tabIDs, curTab)
	if segIdx < 0 {
		segIdx = 0
		st.memoryFileTab.Set(tabIDs[0])
	}
	segSig := ui.NewSignal(segIdx)
	ui.Watch(st.memoryFileTab.Get, func(tab, _ int) {
		if idx := slices.Index(tabIDs, tab); idx >= 0 && segSig.Peek() != idx {
			segSig.Set(idx)
		}
	})
	ui.Watch(segSig.Get, func(idx, prev int) {
		if idx != prev && idx >= 0 && idx < len(tabIDs) && st.memoryFileTab.Peek() != tabIDs[idx] {
			st.memoryFileTab.Set(tabIDs[idx])
		}
	})
	components.CompactSegmented(pal, segSig, tabLabels...)

	// Mount file editors outside host.rev() so chat streaming and refreshes
	// never remount SOUL.md / HEARTBEAT.md / AGENTS.md / bot.json or reset their scroll.
	ui.DynamicOn(st.memoryFileTab.Get, func(tab int) {
		switch tab {
		case botMemSoul, botMemHeartbeat:
			key, name, draft := "soul-editor-", "SOUL.md", st.soulDraft
			update := func(val string, done func()) {
				host.updateSoul(botID, val, done)
			}
			storedFn := func() string {
				watchBotHost(host)
				if cur := host.botByID(botID); cur != nil {
					return cur.Soul
				}
				return ""
			}
			if tab == botMemHeartbeat {
				key, name, draft = "hb-editor-", "HEARTBEAT.md", st.heartbeatDraft
				update = func(val string, done func()) {
					host.updateHeartbeat(botID, val, done)
				}
				storedFn = func() string {
					watchBotHost(host)
					if cur := host.botByID(botID); cur != nil {
						return cur.Heartbeat
					}
					return ""
				}
			}
			a.renderBotReactiveFile(pal, key+botID, name, draft, storedFn, update)
		case botMemMemory:
			entriesMemo := ui.NewMemoFunc(func() []bots.MemoryEntry {
				watchBotHost(host)
				return host.memoryEntries(botID)
			}, slices.Equal)
			ui.Dynamic(func() {
				a.renderBotMemories(pal, &st.memory, botID, entriesMemo.Get(), func(change memoryChange, done func(error)) {
					switch {
					case change.forget:
						host.forgetMemory(botID, change.ID, done)
					case change.ID != "":
						host.updateMemory(botID, change.ID, change.Fact, done)
					default:
						host.addMemory(botID, change.Fact, func(_ bots.MemoryEntry, err error) { done(err) })
					}
				})
			})
		case botMemAgents:
			if !canAgentsMD {
				return
			}
			a.renderBotReactiveFile(pal, "agents-view-"+botID, "AGENTS.md", nil, func() string {
				watchBotHost(host)
				if cur := host.botByID(botID); cur != nil {
					return agentsHost.renderAgentsMD(cur)
				}
				return ""
			}, nil)
		default:
			a.renderBotReactiveFile(pal, "json-view-"+botID, "bot.json", nil, func() string {
				watchBotHost(host)
				if cur := host.botByID(botID); cur != nil {
					raw, _ := json.MarshalIndent(cur, "", "  ")
					return string(raw)
				}
				return ""
			}, nil)
		}
	})

	// Abilities (SKILL.md) — hidden when host lacks botAbilitiesHost.
	if canAbilities {
		ui.Dynamic(func() {
			watchBotHost(host)
			b := host.botByID(botID)
			if b == nil {
				return
			}
			ui.Text(a.tf("bots.insp.abilities", map[string]any{"count": len(b.Abilities)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
			if len(b.Abilities) > 0 {
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, abItem := range b.Abilities {
						ab := abItem
						components.RemovableChip(pal, "rm-ab-"+b.ID+"-"+ab, ab, icons.closeX).OnClick(func() {
							if err := abilitiesHost.removeAbility(b.ID, ab); err != nil {
								a.showToast(err.Error())
							} else {
								a.showToast(a.tf("bots.toastAbilityRemoved", map[string]any{"name": ab}))
							}
							markBotHost(host)
						})
					}
				})
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			components.TextField(pal, "add-ab-input", st.newAbilityDraft, a.t("bots.addAbilityPlaceholder")).Style(s.Grow(1))
			components.SecondaryButton(pal, a.t("bots.add"), nil).Key("add-ab-btn").OnClick(func() {
				name := strings.TrimSpace(st.newAbilityDraft.Peek())
				if name == "" {
					return
				}
				st.newAbilityDraft.Set("")
				if err := abilitiesHost.addAbility(botID, name, ""); err == nil {
					a.showToast(a.tf("bots.toastAbilityAdded", map[string]any{"name": name}))
				} else {
					a.showToast(err.Error())
				}
				markBotHost(host)
			})
		})
	}

	// Upkeep switches + Tidy buttons
	ui.Dynamic(func() {
		watchBotHost(host)
		b := host.botByID(botID)
		if b == nil {
			return
		}
		tidySig := ui.NewSignal(b.TidyUp)
		lookSig := ui.NewSignal(b.LookAround)
		autoMemSig := ui.NewSignal(b.AutoMemory)
		components.Card(pal).Style(s.Padding(4, 12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				components.SettingRow(pal, a.t("bots.autoMemoryTitle"), a.t("bots.autoMemoryDesc"), func() {
					components.Switch(pal, "sw-automem-"+b.ID, autoMemSig, a.t("bots.autoMemoryTitle"), func(bool) {
						host.toggleUpkeep(b.ID, "auto_memory", nil)
					})
				})
				a.renderBotDistillSettingsAndStatus(pal, "bots-", b, host.distillStatus(b.ID), func(prov, model string) {
					host.setDistillModel(b.ID, prov, model, nil)
				})
				components.SettingRow(pal, a.t("bots.tidyUpTitle"), a.t("bots.tidyUpDesc"), func() {
					components.Switch(pal, "sw-tidy-"+b.ID, tidySig, a.t("bots.tidyUpTitle"), func(bool) {
						host.toggleUpkeep(b.ID, "tidy_up", nil)
					})
				})
				components.SettingRow(pal, a.t("bots.lookAroundTitle"), a.t("bots.lookAroundDesc"), func() {
					components.Switch(pal, "sw-look-"+b.ID, lookSig, a.t("bots.lookAroundTitle"), func(bool) {
						host.toggleUpkeep(b.ID, "look_around", nil)
					})
				})
			})
		})
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			if st.tidyBusy {
				ui.Row().Key("btn-run-tidy-busy").Style(s.Padding(6, 12), s.Radius(components.RadiusControl), s.Background(pal.SurfaceMuted), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
					ui.Text(a.t("bots.tidyingUp")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
				})
			} else {
				components.SecondaryButton(pal, a.t("bots.runTidyUp"), nil).Key("btn-run-tidy").OnClick(func() {
					if !host.isRemote() && a.Runner == nil {
						if mgr := a.ensureBotsManager(); mgr != nil {
							removed, _ := mgr.TidyUpBotMemory(b.ID)
							a.showToast(a.tf("bots.toastTidyDone", map[string]any{"count": removed}))
							markBotHost(host)
						}
						return
					}
					st.tidyBusy = true
					markBotHost(host)
					host.tidyUpMemory(botID, func(res bots.TidyUpResult) {
						st.tidyBusy = false
						if res.UsedLLM {
							a.showToast(a.tf("bots.toastTidySemantic", map[string]any{"before": res.BeforeCount, "after": res.AfterCount}))
						} else {
							a.showToast(a.tf("bots.toastTidyDone", map[string]any{"count": res.Removed}))
						}
						markBotHost(host)
					})
				})
			}
			components.GhostButton(pal, a.t("bots.undoTidyUp"), nil, pal.TextSecondary, false).Key("btn-undo-tidy").OnClick(func() {
				host.undoTidyUp(b.ID, func() {
					a.showToast(a.t("bots.toastUndoDone"))
				})
			})
		})
	})
}

func (a *App) botDistillTargetDisplay(provStr, modelID string) string {
	prov := Provider(agent.ParseProvider(provStr))
	return a.botAgentModelDisplay(prov, strings.TrimSpace(modelID), "")
}

func (a *App) botDistillStatusLabel(st bots.DistillStatus) string {
	modelLbl := a.botDistillTargetDisplay(st.Provider, st.Model)
	switch st.State {
	case bots.DistillStateRunning:
		return a.tf("bots.distill.statusRunning", map[string]any{"model": modelLbl})
	case bots.DistillStateDone:
		switch {
		case st.Added > 0 && st.Forgotten > 0:
			return a.tf("bots.distill.statusDoneChanged", map[string]any{"added": st.Added, "forgotten": st.Forgotten, "model": modelLbl})
		case st.Added > 0:
			return a.tf("bots.distill.statusDoneAdded", map[string]any{"added": st.Added, "model": modelLbl})
		case st.Forgotten > 0:
			return a.tf("bots.distill.statusDoneForgotten", map[string]any{"forgotten": st.Forgotten, "model": modelLbl})
		default:
			return a.tf("bots.distill.statusDoneNoChange", map[string]any{"model": modelLbl})
		}
	case bots.DistillStateError:
		return a.tf("bots.distill.statusError", map[string]any{"model": modelLbl, "err": truncateRunes(strings.TrimSpace(st.Error), 96)})
	default:
		return ""
	}
}

func (a *App) renderBotDistillChatStrip(
	pal components.Palette,
	keyPrefix string,
	b *bots.Bot,
	chatID string,
	status bots.DistillStatus,
	dismissedAt time.Time,
	onOpenMemory func(),
	onDismiss func(time.Time),
) {
	if b == nil || status.State == bots.DistillStateIdle {
		return
	}
	if status.ChatID != "" && chatID != "" && status.ChatID != chatID {
		return
	}
	stamp := status.FinishedAt
	if stamp.IsZero() {
		stamp = status.StartedAt
	}
	if status.State != bots.DistillStateRunning && !dismissedAt.IsZero() && !stamp.After(dismissedAt) {
		return
	}

	bg := pal.SurfaceMuted
	textCol := pal.TextSecondary
	if status.State == bots.DistillStateError {
		bg = pal.DangerBg
		textCol = pal.Danger
	}
	label := a.botDistillStatusLabel(status)

	ui.Row().Key(keyPrefix+"distill-strip-"+b.ID).Style(
		s.Width(s.Fill), s.Padding(6, 16), s.Background(bg),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
		s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
			switch status.State {
			case bots.DistillStateRunning:
				ui.Spinner().Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.NoShrink(true))
			case bots.DistillStateDone:
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
			case bots.DistillStateError:
				ui.Icon(icons.alertCircle).Style(s.FontSize(12), s.TextColor(pal.Danger), s.NoShrink(true))
			}
			ui.Text(label).Style(s.FontSize(11.5), s.TextColor(textCol), s.SingleLine(true), s.MinWidth(0))
			if status.State != bots.DistillStateRunning && !status.FinishedAt.IsZero() {
				ui.Text(status.FinishedAt.Local().Format("15:04")).Style(
					s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted), s.NoShrink(true),
				)
			}
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			if onOpenMemory != nil {
				components.GhostButton(pal, a.t("bots.distill.viewMemory"), nil, pal.TextSecondary, false).
					Key(keyPrefix + "distill-open-mem-" + b.ID).
					OnClick(onOpenMemory)
			}
			if status.State != bots.DistillStateRunning && onDismiss != nil {
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).
					Key(keyPrefix + "distill-dismiss-" + b.ID).
					OnClick(func() {
						ts := stamp
						if ts.IsZero() {
							ts = time.Now().UTC()
						}
						onDismiss(ts)
					})
			}
		})
	})
}

func (a *App) renderBotDistillSettingsAndStatus(
	pal components.Palette,
	keyPrefix string,
	b *bots.Bot,
	status bots.DistillStatus,
	onSelectModel func(prov, model string),
) {
	if b == nil {
		return
	}
	effProvStr, effModel, _, _ := b.EffectiveDistillTarget()
	effProv := Provider(agent.ParseProvider(effProvStr))
	effLabel := a.botDistillTargetDisplay(effProvStr, effModel)
	isFollow := strings.TrimSpace(b.DistillProvider) == "" && strings.TrimSpace(b.DistillModel) == ""

	desc := a.tf("bots.distill.modelCustomDesc", map[string]any{"model": effLabel})
	btnLabel := effLabel
	if isFollow {
		desc = a.tf("bots.distill.modelFollowDesc", map[string]any{"model": effLabel})
		btnLabel = a.t("bots.distill.followBot")
	}

	components.SettingRow(pal, a.t("bots.distill.modelTitle"), desc, func() {
		var mdlBtn ui.Element
		active := a.ModelPicker.Open && a.ModelPicker.ForBots && a.ModelPicker.BotTarget == "distill" && a.ModelPicker.BotID == b.ID
		bg := pal.Surface
		borderCol := pal.Border
		if active {
			bg = pal.SurfaceActive
			borderCol = pal.BorderStrong
		}
		mdlBtn = ui.ButtonBase().Key(keyPrefix+"distill-model-"+b.ID).Label(btnLabel).Tooltip(effLabel).Style(
			s.MaxWidth(168), s.Padding(5, 9), s.Radius(8),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol),
			s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)), components.HoverTransition,
		).OnClick(func() {
			a.openBotDistillModelPicker(b, mdlBtn.Bounds(), onSelectModel)
		})
		mdlBtn.Children(func() {
			renderProviderIcon(effProv, 13, pal)
			ui.Text(btnLabel).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
			ui.Icon(icons.chevronD).Style(s.FontSize(10), s.TextColor(pal.TextMuted), s.NoShrink(true))
		})
	})

	if status.State != bots.DistillStateIdle {
		ui.Box().Key(keyPrefix+"distill-insp-status-"+b.ID).Style(
			s.Width(s.Fill), s.Padding(8, 0), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
		).Children(func() {
			components.Inset(pal).Style(s.Width(s.Fill), s.Padding(7, 10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
						switch status.State {
						case bots.DistillStateRunning:
							ui.Spinner().Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.NoShrink(true))
						case bots.DistillStateDone:
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
						case bots.DistillStateError:
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Danger), s.NoShrink(true))
						}
						col := pal.TextSecondary
						if status.State == bots.DistillStateError {
							col = pal.Danger
						}
						ui.Text(a.botDistillStatusLabel(status)).Style(s.FontSize(11), s.TextColor(col), s.MinWidth(0))
					})
					if status.State != bots.DistillStateRunning && !status.FinishedAt.IsZero() {
						ui.Text(status.FinishedAt.Local().Format("15:04")).Style(
							s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontFeatures(components.TabularNums),
							s.TextColor(pal.TextMuted), s.NoShrink(true),
						)
					}
				})
			})
		})
	}
}

func (a *App) renderBotInspSecurity(pal components.Palette, b *bots.Bot) {
	host := a.activeBotHost()
	st := a.activeBotsState()

	// Who can ask + Keep only me
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.t("bots.insp.whoCanAsk")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		components.GhostButton(pal, a.t("bots.keepOnlyMe"), nil, pal.Danger, false).Key("btn-keep-only-me").OnClick(func() {
			host.keepOnlyOwner(b.ID, func(int) {
				a.showToast(a.t("bots.toastKeepOnlyMe"))
			})
		})
	})
	components.Card(pal).Style(s.Padding(10, 12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			for i, u := range b.WhoCanAsk {
				ui.Row().Key(fmt.Sprintf("who-%d-%s-%s", i, u.Channel, u.ID)).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Text(a.botSenderLabel(u.Name)+" · "+u.Source).Style(s.FontSize(12), s.TextColor(pal.Text))
					if strings.EqualFold(u.Role, "owner") {
						components.Badge(pal.SuccessBg, pal.Success, a.botRoleLabel(u.Role))
					} else {
						components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.botRoleLabel(u.Role))
					}
				})
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				components.TextField(pal, "who-add-input", st.newUserDraft, a.t("bots.addCallerPlaceholder")).Style(s.Grow(1))
				components.SecondaryButton(pal, a.t("bots.add"), nil).Key("who-add-btn").OnClick(func() {
					name := strings.TrimSpace(st.newUserDraft.Peek())
					if name == "" {
						return
					}
					st.newUserDraft.Set("")
					host.addAllowedUser(b.ID, bots.AllowedUser{Name: name, Role: "Member", Source: "Channels"}, nil)
				})
			})
			components.Inset(pal).Style(s.Padding(8, 10)).Children(func() {
				ui.Text(a.t("bots.whoCanAskHint")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
			})
		})
	})

	// What it can reach (with live toggleable Authorized Repositories on both local and remote)
	ui.Text(a.t("bots.insp.whatCanReach")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
	components.Card(pal).Style(s.Padding(10, 12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
			repos := strings.Join(b.AllowedRepos, ", ")
			if repos == "" {
				repos = a.t("bots.noneRepos")
			}
			ui.Text(a.tf("bots.reachRepos", map[string]any{"repos": repos})).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
			setProject := func(ref string, enabled bool) {
				var next []string
				for _, existing := range b.AllowedRepos {
					// An explicit path replaces the legacy grant for the entire basename.
					if existing == ref || (filepath.IsAbs(ref) && strings.EqualFold(existing, filepath.Base(ref))) {
						continue
					}
					next = append(next, existing)
				}
				if enabled {
					next = append(next, ref)
				}
				host.setAllowedRepos(b.ID, next, nil)
			}
			hostRepos := host.repos()
			seen := make(map[string]bool, len(hostRepos))
			var repoNames []string
			for _, rn := range hostRepos {
				if rn != "" && !seen[rn] {
					seen[rn] = true
					repoNames = append(repoNames, rn)
				}
			}
			for _, rn := range b.AllowedRepos {
				if rn != "" && !seen[rn] {
					seen[rn] = true
					repoNames = append(repoNames, rn)
				}
			}
			if len(repoNames) > 0 {
				ui.Text(a.t("bots.reachReposToggleHint")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
				allowedSet := map[string]bool{}
				for _, rn := range b.AllowedRepos {
					allowedSet[rn] = true
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
					for _, rn := range repoNames {
						rName := rn
						on := allowedSet[rName]
						btn := ui.ButtonBase().Key("bot-repo-tog-"+b.ID+"-"+rName).Label("@"+rName).Tooltip(rName).Style(
							s.Padding(4, 9), s.Radius(components.RadiusPill), s.BorderWidth(1),
							s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), components.HoverTransition,
						).OnClick(func() {
							setProject(rName, !on)
						})
						if on {
							btn.Style(s.Background(pal.SurfaceActive), s.BorderColor(pal.BorderStrong))
						} else {
							btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
						}
						btn.Children(func() {
							if on {
								ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
							}
							ui.Text(botProjectLabel(rName)).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						})
					}
					if !host.isRemote() {
						components.GhostButton(pal, a.t("bots.modal.browseFolder"), icons.plus, pal.TextSecondary, false).Key("bot-repo-browse-" + b.ID).OnClick(func() {
							a.pickBotRepoFolder(func(ref string) { setProject(ref, true) })
						})
					}
				})
			} else if !host.isRemote() {
				components.GhostButton(pal, a.t("bots.modal.browseFolder"), icons.plus, pal.TextSecondary, false).Key("bot-repo-browse-empty-" + b.ID).OnClick(func() {
					a.pickBotRepoFolder(func(ref string) { setProject(ref, true) })
				})
			}
			ui.Text(a.t("bots.reachSecrets")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
			ui.Text(a.t("bots.reachFence")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
		})
	})

	// Permission Mode + Pause
	pauseSig := ui.NewSignal(b.Paused)
	components.Card(pal).Style(s.Padding(4, 12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			components.SettingRow(pal, a.t("bots.permissionMode"), a.t("bots.permissionModeDesc"), func() {
				var permTrig ui.Element
				permTrig = ui.ButtonBase().Key("bot-perm-dropdown").Label(a.botPermissionLabel(b.PermissionMode)).Style(
					s.Padding(6, 10), s.Radius(components.RadiusControl), s.Background(pal.Surface),
					s.BorderWidth(1), s.BorderColor(pal.Border), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)), components.HoverTransition,
				).OnClick(func() {
					a.openBotPermPicker(b.ID, false, permTrig.Bounds())
				})
				permTrig.Children(func() {
					fg := pal.Text
					if strings.EqualFold(b.PermissionMode, "Full access") {
						fg = pal.Danger
					}
					ui.Text(a.botPermissionLabel(b.PermissionMode)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
					ui.Icon(icons.chevronD).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
				})
			})
			components.SettingRow(pal, a.t("bots.pauseTitle"), a.t("bots.pauseDesc"), func() {
				components.Switch(pal, "bot-pause-sw-"+b.ID, pauseSig, a.t("bots.pauseTitle"), func(bool) {
					host.togglePause(b.ID, nil)
				})
			})
		})
	})

	// Danger zone: Delete Bot
	ui.Text(a.t("bots.dangerZoneTitle")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Danger))
	components.Card(pal).Style(s.Padding(4, 12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			components.SettingRow(pal, a.t("bots.deleteBot"), a.t("bots.deleteBotDesc"), func() {
				components.GhostButton(pal, a.t("bots.deleteBot"), icons.trash, pal.Danger, false).Key("bot-insp-delete-btn").OnClick(func() {
					a.openDeleteBotConfirm(b)
				})
			})
		})
	})
}

func (a *App) renderBotInspDiff(pal components.Palette, b *bots.Bot) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	prHost, canPushPR := host.(botWorkerPRHost)
	_, canMoveWorker := host.(botMoveWorkerHost)
	if len(b.Workers) == 0 {
		components.Inset(pal).Style(s.Padding(14)).Children(func() {
			ui.Text(a.t("bots.insp.noDiff")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		return
	}
	w := b.Workers[0]
	foundW := false
	if st.activeWkID != "" {
		for _, wk := range b.Workers {
			if wk.ID == st.activeWkID {
				w = wk
				foundW = true
				break
			}
		}
	}
	if !foundW && st.diffWorkerID != "" {
		for _, wk := range b.Workers {
			if wk.ID == st.diffWorkerID {
				w = wk
				break
			}
		}
	}
	if st.diffWorkerID != w.ID {
		requestBotWorkerDiff(host, st, b.ID, w.ID, false, func() { markBotHost(host) })
	}

	// Header + actions
	components.Card(pal).Style(s.Padding(10, 12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(w.RepoName+" · "+w.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					added, deleted, count := w.Added, w.Removed, w.FilesCount
					if st.diffWorkerID == w.ID && len(st.diffFiles) > 0 {
						added, deleted, count = 0, 0, len(st.diffFiles)
						for _, f := range st.diffFiles {
							added += f.Added
							deleted += f.Deleted
						}
					}
					ui.Text(fmt.Sprintf("+%d -%d (%d)", added, deleted, count)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.Success))
				})
				components.GhostButton(pal, a.t("bots.diff.refresh"), icons.refresh, pal.TextSecondary, false).Key("insp-diff-refresh").OnClick(func() {
					requestBotWorkerDiff(host, st, b.ID, w.ID, true, func() { markBotHost(host) })
				})
			})
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				if canPushPR {
					components.PrimaryButton(pal, a.t("bots.diff.pushPR"), icons.pullRequest).Key("insp-diff-push").OnClick(func() {
						prHost.pushWorkerPR(b, w, false)
					})
				}
				if canMoveWorker {
					components.SecondaryButton(pal, a.t("bots.moveToChat"), nil).Key("insp-diff-move").OnClick(func() {
						a.openMoveWorktreeModal(b.ID, w.ID)
					})
				}
				components.GhostButton(pal, a.t("bots.stepIn"), nil, pal.TextSecondary, false).Key("insp-diff-step").OnClick(func() {
					a.openBotWorker(b.ID, w.ID)
				})
			})
		})
	})

	// Unified | Split switcher
	components.Segmented(pal, st.diffLayout, true, a.t("bots.diff.unified"), a.t("bots.diff.split"))

	if st.diffLoading && st.diffWorkerID == w.ID {
		components.Inset(pal).Style(s.Padding(12)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
				ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				ui.Text(a.t("bots.diff.loading")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
		})
		return
	}

	files := st.diffFiles
	if st.diffWorkerID != w.ID {
		files = nil
	}
	if len(files) == 0 {
		components.Inset(pal).Style(s.Padding(12)).Children(func() {
			ui.Column().Style(s.Gap(6)).Children(func() {
				if w.Summary != "" {
					ui.Text(w.Summary).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
				}
				ui.Text(a.t("bots.diff.clean")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			})
		})
		return
	}

	// File selector pills
	ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Children(func() {
		for idx, f := range files {
			i := idx
			cur := i == st.diffSelected
			btn := ui.ButtonBase().Key(fmt.Sprintf("bot-diff-file-%d-%s", i, f.Path)).Label(f.Name).Style(
				s.Padding(4, 8), s.Radius(8), s.BorderWidth(1), s.Cursor(s.CursorPointer), s.Gap(5), s.Align(s.Center),
			).OnClick(func() {
				st.diffSelected = i
				markBotHost(host)
			})
			if cur {
				btn.Style(s.Background(pal.SurfaceActive), s.BorderColor(pal.BorderStrong))
			} else {
				btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
			}
			btn.Children(func() {
				ui.Text(f.Name).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
				ui.Text(fmt.Sprintf("+%d -%d", f.Added, f.Deleted)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.Success), s.SingleLine(true))
			})
		}
	})

	sel := st.diffSelected
	if sel < 0 || sel >= len(files) {
		sel = 0
	}
	df := files[sel]
	if state := diffStateForFile(df, st.diffLayout.Get(), pal.EffectiveMonoFont()); state != nil {
		components.Card(pal).Style(s.Width(s.Fill), s.Height(280), s.Overflow(s.Clip)).Children(func() {
			editor.DiffView(state).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	}
}
