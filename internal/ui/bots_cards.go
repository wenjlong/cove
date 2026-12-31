package coveui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderInlineOfferConnectCard(pal components.Palette, b *bots.Bot, m bots.BotMessage) {
	st := a.ensureBotsState()
	mgr := a.ensureBotsManager()
	kind := m.OfferKind()
	var meta bots.ConnectorMeta
	hasMeta := false
	for _, item := range bots.ConnectorCatalog() {
		if item.Kind == kind {
			meta = item
			hasMeta = true
			break
		}
	}
	appName := a.t("bots.offerConnect")
	if kind != "" {
		appName = a.botConnectorName(kind)
	}

	isConnected := mgr != nil && mgr.Connectors().Connected(b, kind)
	isDismissed := !isConnected && m.OfferStatus == "dismissed"
	hasShared := !isConnected && mgr != nil && kind != "" && mgr.HasReusableConnector(kind)
	isBusy := st.offerBusyMsgID == m.ID

	// Compact collapsed row once user clicked "Not now".
	if isDismissed {
		components.Inset(pal).Key("offer-card-"+m.ID).Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
					if kind != "" {
						renderBotAppIcon(pal, kind, 20)
					}
					ui.Text(a.tf("bots.offer.dismissedLabel", map[string]any{"name": appName})).Style(
						s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true),
					)
				})
				components.GhostButton(pal, a.t("bots.offer.reconnect"), nil, pal.TextSecondary, false).Key("offer-reopen-" + m.ID).OnClick(func() {
					if mgr != nil && b != nil {
						_ = mgr.UpdateOfferConnectStatus(b.ID, st.activeChat, m.ID, "pending")
					}
				})
			})
		})
		return
	}

	primaryDesc := strings.TrimSpace(m.Text)
	if primaryDesc == "" && hasMeta {
		primaryDesc = a.botConnectorDesc(meta.Kind, meta.Desc)
	}
	secondaryHint := ""
	switch {
	case hasShared && meta.AuthMode != bots.ConnectorAuthNone:
		secondaryHint = a.t("bots.offer.hintShared")
	case meta.AuthMode == bots.ConnectorAuthLocalCLI:
		secondaryHint = a.t("bots.offer.hintLocalCLI")
	case meta.AuthMode == bots.ConnectorAuthOAuth:
		secondaryHint = a.t("bots.offer.hintLocalOAuth")
	case meta.AuthMode == bots.ConnectorAuthNone:
		secondaryHint = a.t("bots.offer.hintZeroAuth")
	default:
		secondaryHint = a.t("bots.offer.hintManual")
	}

	openDrawerForKind := func() {
		a.openAddConnectorModal()
		if kind != "" && hasMeta {
			a.prepareConnectorForm(st, b, meta, "")
		}
	}

	triggerConnect := func() {
		if mgr == nil || b == nil || kind == "" || !hasMeta {
			a.openAddConnectorModal()
			return
		}
		// 1. Reuse existing host-level credentials in 1 click.
		if hasShared {
			if _, err := mgr.AttachSharedConnector(b.ID, kind); err == nil {
				a.showToast(a.tf("bots.apps.reusedToast", map[string]any{"kind": appName}))
				a.markBots()
				return
			}
		}
		// 2. Zero-auth MCP (e.g. Context7): connect immediately in 1 click.
		if meta.AuthMode == bots.ConnectorAuthNone && meta.DefaultMCPURL != "" {
			_, _ = mgr.ConfigureConnector(b.ID, bots.ConnectorConfig{
				Kind:     kind,
				Enabled:  true,
				Target:   meta.DefaultMCPURL,
				Settings: map[string]string{"url": meta.DefaultMCPURL, "auth": "none"},
			}, "")
			a.showToast(a.tf("bots.toastConnectorEnabled", map[string]any{"kind": appName}))
			a.markBots()
			return
		}
		// 3. Local CLI auth (GitHub `gh auth token`): import directly off UI thread.
		if meta.AuthMode == bots.ConnectorAuthLocalCLI {
			if st.offerAuthCancel != nil {
				st.offerAuthCancel()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			st.offerAuthCancel = cancel
			st.offerBusyMsgID = m.ID
			botID := b.ID
			a.markBots()
			go func() {
				defer cancel()
				_, err := mgr.ConnectLocalCLIConnector(ctx, botID, kind, meta.DefaultMCPURL, nil)
				a.postOnUI(func() {
					if st.offerBusyMsgID == m.ID {
						st.offerBusyMsgID = ""
						st.offerAuthCancel = nil
					}
					if err != nil {
						a.showToast(a.tf("bots.apps.localCLIFailed", map[string]any{"err": err.Error()}))
						openDrawerForKind()
					} else {
						a.showToast(a.tf("bots.apps.oauthDone", map[string]any{"kind": appName}))
					}
					a.markBots()
				})
			}()
			return
		}
		// 4. Local OAuth 2.1 + PKCE: start browser login directly from the inline card.
		if meta.AuthMode == bots.ConnectorAuthOAuth && meta.DefaultMCPURL != "" {
			if st.offerAuthCancel != nil {
				st.offerAuthCancel()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			st.offerAuthCancel = cancel
			st.offerBusyMsgID = m.ID
			botID := b.ID
			a.markBots()
			go func() {
				defer cancel()
				_, err := mgr.AuthorizeMCPConnector(ctx, botID, kind, meta.DefaultMCPURL, "", nil, nil)
				a.postOnUI(func() {
					if st.offerBusyMsgID == m.ID {
						st.offerBusyMsgID = ""
						st.offerAuthCancel = nil
					}
					if err != nil {
						if !errors.Is(err, context.Canceled) {
							a.showToast(a.tf("bots.apps.oauthFailed", map[string]any{"err": err.Error()}))
						}
					} else {
						a.showToast(a.tf("bots.apps.oauthDone", map[string]any{"kind": appName}))
					}
					a.markBots()
				})
			}()
			return
		}
		// 5. Native / manual-token connectors: open connector modal pre-selected to this app.
		openDrawerForKind()
	}

	components.Card(pal).Key("offer-card-"+m.ID).Style(s.Width(s.Fill), s.Radius(14), s.Padding(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			// Upper body: brand icon + "Connect service" header + service name + description + local hint
			ui.Row().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.Align(s.Start)).Children(func() {
				if kind != "" {
					renderBotAppIcon(pal, kind, 36)
				} else {
					ui.Box().Style(
						s.Width(36), s.Height(36), s.Radius(10), s.Background(pal.SurfaceMuted),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Icon(icons.sparkles).Style(s.FontSize(16), s.TextColor(pal.TextSecondary))
					})
				}
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(a.t("bots.offer.header")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						if hasShared && meta.AuthMode != bots.ConnectorAuthNone {
							components.Badge(pal.SuccessBg, pal.Success, a.t("bots.apps.savedBadge"))
						}
					})
					ui.Text(appName).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					if primaryDesc != "" {
						ui.Text(primaryDesc).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
					}
					if secondaryHint != "" && !isConnected {
						ui.Text(secondaryHint).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
					}
				})
			})

			// Footer action bar (Orca-style separated footer with "Not now" + Primary "Connect <App>")
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(10, 16), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center), s.Justify(s.End), s.Gap(8),
			).Children(func() {
				switch {
				case isConnected:
					ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
						ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
						ui.Text(a.tf("bots.offer.connectedLabel", map[string]any{"name": appName})).Style(
							s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success),
						)
					})
				case isBusy:
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
							ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
							ui.Text(a.t("bots.apps.oauthWaiting")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
						})
						components.GhostButton(pal, a.t("bots.apps.oauthCancel"), nil, pal.Danger, false).Key("offer-cancel-" + m.ID).OnClick(func() {
							if st.offerAuthCancel != nil {
								st.offerAuthCancel()
								st.offerAuthCancel = nil
							}
							st.offerBusyMsgID = ""
							a.markBots()
						})
					})
				default:
					components.SecondaryButton(pal, a.t("bots.offer.notNow"), nil).Key("offer-dismiss-" + m.ID).OnClick(func() {
						if mgr != nil && b != nil {
							_ = mgr.UpdateOfferConnectStatus(b.ID, st.activeChat, m.ID, "dismissed")
						}
					})
					connectLbl := a.tf("bots.offer.connectBtn", map[string]any{"name": appName})
					components.PrimaryButton(pal, connectLbl, nil).Key("offer-connect-" + m.ID).OnClick(triggerConnect)
				}
			})
		})
	})
}

func formatWorklogDuration(ms int64) string {
	if ms < 1000 {
		return "<1s"
	}
	secs := int(ms / 1000)
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	rem := secs % 60
	if rem == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dm %ds", mins, rem)
}

func isHookTelemetryTool(label string) bool {
	low := strings.ToLower(strings.TrimSpace(label))
	return strings.HasPrefix(low, "sessionstart") ||
		strings.HasPrefix(low, "userpromptsubmit") ||
		strings.HasPrefix(low, "posttooluse") ||
		strings.HasPrefix(low, "pretooluse") ||
		strings.HasPrefix(low, "stop ·")
}

func botToolLabelRedundantWithCommand(label, cmd string) bool {
	label = strings.TrimSpace(label)
	cmd = strings.TrimSpace(cmd)
	if label == "" || cmd == "" {
		return false
	}
	unwrapped := strings.TrimSpace(agent.UnwrapShellCommand(cmd))
	if strings.EqualFold(label, cmd) || strings.EqualFold(label, unwrapped) {
		return true
	}
	if prefix, ok := strings.CutSuffix(label, "…"); ok && prefix != "" {
		return strings.HasPrefix(cmd, prefix) || strings.HasPrefix(unwrapped, prefix)
	}
	return false
}

func formatBotToolDisplay(label, cmd string) string {
	label = strings.TrimSpace(label)
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return label
	}
	if label == "" || botToolLabelRedundantWithCommand(label, cmd) {
		return truncateRunes(agent.UnwrapShellCommand(cmd), 48)
	}
	return label + ": " + truncateRunes(cmd, 48)
}

func renderBotWorklogBottomCollapse[V ui.StringValue](pal components.Palette, msgID string, label V, onToggle func()) {
	ui.Column().Key("worklog-footer-"+msgID).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Start), s.Align(s.Center)).Children(func() {
			btn := ui.ButtonBase().Key("worklog-collapse-bottom-"+msgID).Label(label).Style(
				s.Padding(3, 8, 3, 2), s.Radius(7), s.Align(s.Center), s.Gap(5),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
			).OnClick(func() {
				if onToggle != nil {
					onToggle()
				}
			})
			btn.Children(func() {
				ui.Icon(icons.chevronUp).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
				ui.Text(label).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
		})
	})
}

func (a *App) renderInlineCreateBotOfferCard(pal components.Palette, b *bots.Bot, m bots.BotMessage) {
	st := a.ensureBotsState()
	mgr := a.ensureBotsManager()
	if m.CreateBotOffer == nil {
		return
	}
	offer := m.CreateBotOffer
	botName := strings.TrimSpace(offer.Name)
	if botName == "" {
		botName = a.t("bots.createOffer.defaultName")
	}
	isCreated := m.OfferStatus == "created" || strings.TrimSpace(offer.CreatedBotID) != ""
	isDismissed := !isCreated && m.OfferStatus == "dismissed"

	if isDismissed {
		components.Inset(pal).Key("create-offer-card-"+m.ID).Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
					a.renderBotAvatar(pal, offer.Avatar, 20, nil)
					ui.Text(a.tf("bots.createOffer.dismissedLabel", map[string]any{"name": botName})).Style(
						s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true),
					)
				})
				components.GhostButton(pal, a.t("bots.offer.reconnect"), nil, pal.TextSecondary, false).Key("create-offer-reopen-" + m.ID).OnClick(func() {
					if mgr != nil && b != nil {
						_ = mgr.UpdateOfferConnectStatus(b.ID, st.activeChat, m.ID, "pending")
					}
				})
			})
		})
		return
	}

	components.Card(pal).Key("create-offer-card-"+m.ID).Style(s.Width(s.Fill), s.Radius(14), s.Padding(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.Align(s.Start)).Children(func() {
				a.renderBotAvatar(pal, offer.Avatar, 36, nil)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(a.t("bots.createOffer.header")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						if strings.TrimSpace(offer.Provider) != "" {
							components.Badge(pal.SurfaceMuted, pal.TextSecondary, offer.Provider)
						}
					})
					ui.Text(botName).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					if strings.TrimSpace(offer.Purpose) != "" {
						ui.Text(offer.Purpose).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
					}
					if len(offer.AllowedRepos) > 0 {
						ui.Text(a.tf("bots.createOffer.reposHint", map[string]any{"repos": strings.Join(offer.AllowedRepos, ", ")})).Style(
							s.FontSize(11), s.TextColor(pal.TextSecondary),
						)
					}
				})
			})

			ui.Row().Style(
				s.Width(s.Fill), s.Padding(10, 16), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center), s.Justify(s.End), s.Gap(8),
			).Children(func() {
				if isCreated {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
							ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
							ui.Text(a.tf("bots.createOffer.createdLabel", map[string]any{"name": botName})).Style(
								s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success),
							)
						})
						if strings.TrimSpace(offer.CreatedBotID) != "" {
							targetID := offer.CreatedBotID
							components.SecondaryButton(pal, a.t("bots.createOffer.openBtn"), icons.arrowRight).Key("create-offer-open-" + m.ID).OnClick(func() {
								a.openBotChat(targetID, "")
							})
						}
					})
				} else {
					components.SecondaryButton(pal, a.t("bots.offer.notNow"), nil).Key("create-offer-dismiss-" + m.ID).OnClick(func() {
						if mgr != nil && b != nil {
							_ = mgr.UpdateOfferConnectStatus(b.ID, st.activeChat, m.ID, "dismissed")
						}
					})
					components.PrimaryButton(pal, a.tf("bots.createOffer.createBtn", map[string]any{"name": botName}), icons.plus).Key("create-offer-accept-" + m.ID).OnClick(func() {
						if mgr == nil || b == nil {
							return
						}
						created, err := mgr.AcceptCreateBotOffer(b.ID, st.activeChat, m.ID, "Owner")
						if err != nil {
							a.showToast(err.Error())
							return
						}
						a.showToast(a.tf("bots.toastCreated", map[string]any{"name": created.Name}))
						a.markBots()
					})
				}
			})
		})
	})
}
func (a *App) renderInlineBotItemCard(pal components.Palette, host botHost, b *bots.Bot, it bots.BotItem) {
	if it.Resolved != "" || it.Status == bots.ItemClosed {
		components.Inset(pal).Style(s.Padding(8, 12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Text(fmt.Sprintf("#%d %s", it.Num, it.Title)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
				ui.Text(a.tf("bots.resolvedWith", map[string]any{"answer": it.Resolved})).Style(s.FontSize(11), s.TextColor(pal.Success), s.NoShrink(true))
			})
		})
		return
	}
	st := a.botsStateForHost(host)
	components.Card(pal).Style(s.Padding(12, 14)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				components.Badge(pal.WarningBg, pal.Warning, a.tf("bots.needsYouNum", map[string]any{"num": it.Num}))
				ui.Text(it.Title).Selectable().Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
			})
			if it.Detail != "" {
				components.Inset(pal).Style(s.Padding(7, 10)).Children(func() {
					ui.Text(it.Detail).Selectable().Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary))
				})
			}
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for idx, sug := range it.Suggestions {
					choice := sug
					key := fmt.Sprintf("inline-item-%s-%d", it.ID, idx)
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
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				components.TextField(pal, "inline-custom-"+it.ID, st.customDecision, a.t("bots.customDecisionPlaceholder")).Style(s.Grow(1))
				components.SecondaryButton(pal, a.t("bots.reply"), nil).Key("inline-custom-send-" + it.ID).OnClick(func() {
					ans := strings.TrimSpace(st.customDecision.Peek())
					if ans == "" {
						return
					}
					st.customDecision.Set("")
					host.resolveItem(b.ID, it.ID, ans, nil)
				})
			})
		})
	})
}
