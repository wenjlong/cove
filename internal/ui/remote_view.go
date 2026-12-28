package coveui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/core"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func (r *remoteWorkspace) cachedAgentCommands(provider string) []agent.SlashCommand {
	p := strings.ToLower(strings.TrimSpace(provider))
	for _, ag := range r.snapshot.Agents {
		if strings.ToLower(strings.TrimSpace(ag.ID)) == p && len(ag.AvailableCommands) > 0 {
			return ag.AvailableCommands
		}
	}
	return nil
}

func (r *remoteWorkspace) disabled() bool {
	r.status.Get()
	return !r.writable()
}

func (r *remoteWorkspace) unsupported(p components.Palette, key string, icon *ui.SVG) {
	components.IconButton(p, r.app.t(key), icon, false).Key("disabled-" + key).Disabled(true).Tooltip(r.app.t("hosts.unsupported"))
}

// renderRemoteTabBody renders one remote thread (or new-chat canvas) inside a
// unified cross-host ChatPane with pane/tab-scoped keys.
func (r *remoteWorkspace) renderRemoteTabBody(p components.Palette, pane *ChatPane, tab *ChatTab) {
	a := r.app
	if tab == nil {
		return
	}
	id := tab.ThreadID
	keyPrefix := "rtab-" + pane.ID + "-" + tab.ID

	// Dependent fields belong to the selected host repository and provider.
	repo, provider := r.repo.Peek(), r.provider.Peek()
	ui.Effect(func() {
		if next := r.repo.Get(); next != repo {
			repo = next
			r.branch.Set("")
			r.selectedWorktree.Set("")
			for _, rp := range r.snapshot.Repos {
				if repoLabel(rp) == next {
					r.loadWorktrees(rp.ID)
					break
				}
			}
		}
		if next := r.provider.Get(); next != provider {
			provider = next
			r.model.Set("")
		}
	})

	paneCol := ui.Column().Key(keyPrefix).Style(s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Align(s.Center), s.Background(p.Background))
	size := paneCol.Size()
	compact := func() bool { return size.Get().Width < 480 }

	paneCol.Children(func() {
		// Connection / error / multi-client soft-control conflict banner.
		ui.Dynamic(func() {
			r.status.Get()
			if r.conflict != nil && (r.conflictThreadID == "" || r.conflictThreadID == id) {
				ui.Row().Key(keyPrefix+"-conflict").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(6, 16), s.Background(p.WarningBg)).Children(func() {
					ui.Text(a.tf("remote.controlConflict", map[string]any{"name": r.conflict.Controller.DeviceName})).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.Text), s.SingleLine(true))
					components.PrimaryButton(p, a.t("remote.takeControlAndRetry"), nil).Key(keyPrefix + "-take-retry").OnClick(func() {
						r.takeThreadControl(id)
					})
					components.IconButton(p, a.t("menu.close"), icons.closeX, false).Key(keyPrefix + "-conflict-close").OnClick(func() {
						r.conflict = nil
						r.conflictRetry = nil
						r.problem = ""
						bumpSig(r.status)
					})
				})
				return
			}
			if r.problem != "" {
				ui.Row().Key(keyPrefix+"-problem").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(6, 16), s.Background(p.WarningBg)).Children(func() {
					ui.Text(r.problem).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.Text), s.SingleLine(true)).Tooltip(r.problem)
					if !r.online {
						components.GhostButton(p, a.t("chat.retryResponse"), icons.refresh, p.Text, false).OnClick(func() { a.ensureRemoteSession(r.host) })
					} else {
						components.IconButton(p, a.t("menu.close"), icons.closeX, false).OnClick(func() { r.problem = ""; bumpSig(r.status) })
					}
				})
			}
		})

		if id == "" {
			r.newChat(p, keyPrefix)
			r.composer(p, keyPrefix, tab, "", compact)
			return
		}

		// Subheader with branch pill, PR badge, multi-client controller presence, Chat/TUI switch, Stop.
		ui.Dynamic(func() {
			r.content.Get()
			r.status.Get()
			th := r.details[id]
			if th == nil {
				return
			}
			ui.Row().Key(keyPrefix+"-subhdr").Style(s.Width(s.Fill), s.Padding(5, 12), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderSubtle)).Children(func() {
				branch := th.Branch
				if branch == "" {
					branch = th.RepoName
				}
				if branch == "" {
					branch = a.t("blank.modeQuickChat")
				}
				ui.Row().Tooltip(th.WorktreePath).Style(s.Gap(5), s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Padding(3, 8), s.Radius(components.RadiusPill), s.Background(p.SurfaceMuted)).Children(func() {
					ui.Icon(icons.branch).Style(s.FontSize(12), s.TextColor(p.TextMuted))
					ui.Text(branch).Style(s.MinWidth(0), s.SingleLine(true), s.Font(p.EffectiveMonoFont()), s.FontSize(11), s.TextColor(p.TextSecondary))
				})
				if th.PRNumber != "" {
					components.GhostButton(p, th.PRNumber, icons.pullRequest, p.Link, false).Key(keyPrefix + "-pr-btn").OnClick(func() {
						tab.RemoteInspectorTab = 2
						a.ShowDiff = true
						a.sig.showDiff.Set(true)
						r.loadPR(id, false)
						a.markDiff()
					})
				}
				// Multi-client thread controller presence badge.
				if ctrl, ok := r.controllers[id]; ok && ctrl.DeviceID != "" && (!r.meLoaded || ctrl.DeviceID != r.me.ID) {
					components.Badge(p.WarningBg, p.Warning, a.tf("remote.controlledByBadge", map[string]any{"name": ctrl.DeviceName}))
					components.GhostButton(p, a.t("remote.takeControl"), nil, p.TextSecondary, false).Key(keyPrefix + "-ctrl-take").OnClick(func() {
						r.takeThreadControl(id)
					})
				}
				ui.Box().Style(s.Grow(1))
				components.IconButton(p, a.t("menu.pin"), icons.pin, th.Pinned).Key(keyPrefix + "-pin").Disabled(r.disabled).OnClick(func() {
					r.togglePinThread(id, !th.Pinned)
				})
				modeSig := tab.ensureViewModeSig()
				components.Segmented(p, modeSig, false, a.t("chat.modeChat"), a.t("chat.modeTUI"))
				ui.Effect(func() {
					vm := modeSig.Get()
					if vm != tab.ViewMode {
						wasTUI := tab.ViewMode == 1
						tab.ViewMode = vm
						if wasTUI && vm == 0 {
							r.refresh(true)
						}
						a.markTabs()
					}
				})
				if compact() {
					r.unsupported(p, "header.ide", icons.external)
				} else {
					components.GhostButton(p, a.t("header.ide"), icons.external, p.TextMuted, false).Disabled(true).Tooltip(a.t("hosts.unsupported"))
				}
				if th.Status == "running" || th.Status == "waiting" {
					components.SecondaryButton(p, a.t("chat.stop"), icons.stopSquare).Key(keyPrefix + "-stop").Disabled(r.disabled).OnClick(func() {
						h := r.host
						r.write(func(ctx context.Context) error { return h.Cancel(ctx, id) }, nil)
					})
				}
			})
		})

		if tab.ViewMode == 1 {
			r.renderAgentTUI(p, pane, tab)
			return
		}

		// Rich remote message transcript.
		list := ui.List(func() []core.Message {
			r.content.Get()
			if th := r.details[id]; th != nil {
				return th.Messages
			}
			return nil
		}, func(m core.Message) string { return m.ID }, func(m core.Message, _ ui.ListRow) {
			r.renderRemoteMessage(p, keyPrefix, tab, id, m)
		}).RowStyle(s.Width(s.Fill)).EstimatedRowHeight(110).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(20, 22), s.Gap(18))
		list.FollowEnd().Key(keyPrefix + "-history-" + id)

		ui.Dynamic(func() {
			r.content.Get()
			if th := r.details[id]; th != nil {
				r.pending(p, keyPrefix, th)
			}
		})

		// Slide-up Remote Terminal Tray.
		ui.Show(func() bool { return tab.ensureShowTraySig().Get() }, func() {
			r.renderTerminalTray(p, pane, tab)
		})

		r.composer(p, keyPrefix, tab, id, compact)
	})
}

func (r *remoteWorkspace) renderRemoteMessage(p components.Palette, keyPrefix string, tab *ChatTab, threadID string, m core.Message) {
	a := r.app
	msgKey := keyPrefix + "-msg-" + m.ID
	ui.Column().Key(msgKey).Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(720), s.Align(s.Start), s.Gap(10)).Children(func() {
			if m.Role == "user" {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(6)).Children(func() {
					if m.AttachedSummary != "" {
						components.Badge(p.SurfaceMuted, p.TextSecondary, m.AttachedSummary)
					}
					if len(m.Images) > 0 {
						r.renderRemoteMessageImages(p, msgKey, threadID, m)
					}
					if strings.TrimSpace(m.Text) != "" {
						ui.Text(m.Text).Style(s.MaxWidth(s.Percent(92)), s.Background(p.SurfaceMuted), s.Radius(16), s.Padding(11, 15), s.TextColor(p.Text), s.FontSize(13))
					}
					r.renderRemoteFileCards(p, msgKey, threadID, m)
				})
				return
			}

			// Assistant reasoning disclosure (state stored on r.expanded so streaming never collapses it).
			if len(m.ReasoningSteps) > 0 {
				rKey := "reason:" + threadID + ":" + m.ID
				lbl := a.t("chat.thinking")
				if m.ReasoningDuration != "" {
					lbl = a.tf("chat.thoughtFor", map[string]any{"duration": m.ReasoningDuration})
				}
				components.GhostButton(p, lbl, icons.chevronR, p.TextMuted, false).Key(msgKey + "-reason-btn").OnClick(func() {
					r.expanded[rKey] = !r.expanded[rKey]
					bumpSig(r.expandedRev)
				})
				ui.Show(func() bool { r.expandedRev.Get(); return r.expanded[rKey] }, func() {
					ui.Column().Key(msgKey+"-reason-body").Style(
						s.Width(s.Fill), s.Padding(6, 12), s.Gap(4),
						s.BorderWidth(0, 0, 0, 2), s.BorderColor(p.Border),
					).Children(func() {
						for i, step := range m.ReasoningSteps {
							ui.Text(step).Key(fmt.Sprintf("%s-rs-%d", msgKey, i)).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
						}
					})
				})
			}

			// Plan steps checklist.
			if len(m.PlanSteps) > 0 {
				components.Inset(p).Key(msgKey+"-plan").Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(5)).Children(func() {
					for i, st := range m.PlanSteps {
						tone := p.TextSecondary
						marker := "○"
						switch st.Status {
						case "done":
							tone = p.Success
							marker = "✓"
						case "in_progress":
							tone = p.Text
							marker = "◉"
						case "failed":
							tone = p.Danger
							marker = "×"
						}
						ui.Row().Key(fmt.Sprintf("%s-ps-%d", msgKey, i)).Style(s.Align(s.Center), s.Gap(6)).Children(func() {
							ui.Text(marker).Style(s.Font(p.EffectiveMonoFont()), s.FontSize(11), s.TextColor(tone))
							ui.Text(st.Title).Style(s.FontSize(12), s.TextColor(tone))
						})
					}
				})
			}

			// Collapsible tool call group.
			if len(m.Tools) > 0 {
				components.Card(p).Key(msgKey+"-tools").Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(4)).Children(func() {
					for i, tool := range m.Tools {
						tl := tool
						tKey := fmt.Sprintf("tool:%s:%s:%d", threadID, m.ID, i)
						ui.Column().Key(fmt.Sprintf("%s-tool-%d", msgKey, i)).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.ButtonBase().Label(tl.Label).Style(
								s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Padding(4, 4), s.Radius(6),
								s.Hover(s.Background(p.SurfaceHover)),
							).OnClick(func() {
								if tl.Output != "" {
									r.expanded[tKey] = !r.expanded[tKey]
									bumpSig(r.expandedRev)
								}
							}).Children(func() {
								icon := icons.check
								tint := p.Success
								if tl.Failed {
									icon = icons.alertCircle
									tint = p.Danger
								} else if tl.IsRunning {
									icon = icons.wrench
									tint = p.TextMuted
								}
								ui.Icon(icon).Style(s.FontSize(12), s.TextColor(tint))
								ui.Text(tl.Label).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(p.Text))
								if tl.DurationText != "" {
									ui.Text(tl.DurationText).Style(s.Font(p.EffectiveMonoFont()), s.FontSize(11), s.TextColor(p.TextMuted))
								}
							})
							ui.Show(func() bool { r.expandedRev.Get(); return r.expanded[tKey] }, func() {
								components.Inset(p).Style(s.Width(s.Fill), s.Padding(8, 10)).Children(func() {
									ui.Text(tl.Output).Style(s.Font(p.EffectiveMonoFont()), s.FontSize(11), s.TextColor(p.TextSecondary))
								})
							})
						})
					}
				})
			}

			// Assistant markdown body (resolves file links through the host's scoped download API).
			if m.Text != "" {
				markdown.View(m.Text, r.messageMarkdownOptions(threadID, m)).Style(s.Width(s.Fill), s.FontWeight(components.WeightRegular))
			}

			// Inline images returned by the agent.
			if len(m.Images) > 0 {
				r.renderRemoteMessageImages(p, msgKey, threadID, m)
			}

			// Downloadable document/attachment cards.
			r.renderRemoteFileCards(p, msgKey, threadID, m)

			// Per-turn changed files chips (clicking opens remote File Browser).
			if len(m.ChangedFiles) > 0 {
				ui.Row().Key(msgKey+"-changed").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
					for i, cf := range m.ChangedFiles {
						f := cf
						components.GhostButton(p, fmt.Sprintf("%s +%d −%d", f.Path, f.Added, f.Deleted), icons.fileDiff, p.TextSecondary, false).Key(fmt.Sprintf("%s-cf-%d", msgKey, i)).OnClick(func() {
							r.openFileInInspector(tab, f.Path)
						})
					}
				})
			}

			if m.IsStreaming {
				ui.Text(a.t("chat.thinking")).Style(s.FontSize(11), s.TextColor(p.TextMuted))
			}

			for _, q := range m.Questions {
				r.question(p, keyPrefix, threadID, m.ID, q)
			}
		})
	})
}

func (r *remoteWorkspace) renderRemoteMessageImages(p components.Palette, msgKey, threadID string, m core.Message) {
	ui.Dynamic(func() {
		r.imageRev.Get()
		ui.Row().Key(msgKey+"-imgs").Style(s.Wrap(true), s.Gap(8)).Children(func() {
			for _, im := range m.Images {
				src := r.fetchMessageImage(threadID, m.ID, im.ID)
				if src == nil {
					components.Badge(p.SurfaceMuted, p.TextMuted, firstNonEmpty(im.Alt, im.ID))
					continue
				}
				imgSrc := src
				ui.Image(func() ui.ImageSource { return imgSrc }).Key(msgKey+"-img-"+im.ID).Style(s.MaxWidth(260), s.MaxHeight(180), s.Radius(10))
			}
		})
	})
}

func (r *remoteWorkspace) question(p components.Palette, keyPrefix, id, message string, q core.Questionnaire) {
	if len(q.Items) == 0 {
		return
	}
	key := id + "-" + message + "-" + q.ID
	card := r.questions[key]
	if card == nil {
		card = newQuestionCardState(q.Items, true)
		card.ReplyAsMessage = q.Async
		r.questions[key] = card
	}
	answer := func(cancel bool) {
		in := core.AnswerQuestionInput{Cancel: cancel}
		if !cancel {
			in.Answers = card.questionAnswers()
		}
		if !in.Validate(q.Items, q.CanCancel || q.Async) {
			return
		}
		h := r.host
		r.write(func(ctx context.Context) error { return h.Answer(ctx, id, q.ID, in) }, func() { delete(r.questions, key) })
	}
	actions := questionActions{focus: func() {}, submit: func() { answer(false) }}
	if q.CanCancel || q.Async {
		actions.cancel = func() { answer(true) }
	}
	ui.Column().Key(keyPrefix + "-question-" + key).Disabled(r.disabled).Style(s.Width(s.Fill)).Children(func() {
		r.app.questionForm(p, keyPrefix+"-"+id, key, nil, card, true, actions)
	})
}

func (r *remoteWorkspace) pending(p components.Palette, keyPrefix string, th *core.Thread) {
	a, h, id := r.app, r.host, th.ID
	var approvals []core.Approval
	for _, ap := range r.snapshot.Approvals {
		if ap.ThreadID == id && ap.Decision == "" {
			approvals = append(approvals, ap)
		}
	}
	if len(approvals)+len(th.QueuedMessages) == 0 {
		return
	}
	ui.ScrollView().Key(keyPrefix+"-pending-"+id).Style(s.Width(s.Fill), s.MaxWidth(740), s.MaxHeight(185), s.Padding(6, 16), s.Gap(6)).Children(func() {
		for _, ap := range approvals {
			approval := ap
			components.Card(p).Key(keyPrefix+"-approval-"+approval.ID).Style(s.Width(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
				ui.Text(approval.ToolName).Style(s.FontSize(13), s.TextColor(p.Warning))
				ui.Text(approval.Command).Style(s.Width(s.Fill), s.Font(p.EffectiveMonoFont()), s.FontSize(12), s.TextColor(p.Text))
				ui.Row().Style(s.Gap(6)).Children(func() {
					for _, d := range []struct{ label, value string }{{"chat.deny", "denied"}, {"chat.alwaysAllow", "always_allowed"}, {"chat.approve", "approved"}} {
						dec := d
						components.SecondaryButton(p, a.t(dec.label), nil).Key(keyPrefix + approval.ID + dec.value).Disabled(r.disabled).OnClick(func() {
							r.write(func(ctx context.Context) error { return h.Decide(ctx, approval.ID, dec.value) }, nil)
						})
					}
				})
			})
		}
		for _, m := range th.QueuedMessages {
			qm := m
			ui.Row().Key(keyPrefix+"-queue-"+qm.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Text(qm.Text).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.SingleLine(true), s.TextColor(p.TextSecondary))
				for _, action := range []struct {
					name, label string
					icon        *ui.SVG
				}{{"promote", "chat.queuePromote", icons.arrowUp}, {"send", "chat.queueSendNow", icons.send}, {"remove", "chat.queueRemove", icons.closeX}} {
					act := action
					label := a.t(act.label)
					tip := label
					if !th.CanManageQueue {
						tip = a.t("hosts.unsupported")
					}
					components.IconButton(p, label, act.icon, false).Key(keyPrefix + qm.ID + act.name).Tooltip(tip).Disabled(func() bool { return !th.CanManageQueue || r.disabled() }).OnClick(func() {
						if th.CanManageQueue {
							r.write(func(ctx context.Context) error { return h.Queue(ctx, id, qm.ID, act.name) }, nil)
						}
					})
				}
			})
		}
	})
}

func (r *remoteWorkspace) composer(p components.Palette, keyPrefix string, tab *ChatTab, id string, compact func() bool) {
	a := r.app
	draft := r.draft(id)
	modelMenuOpen := ui.NewSignal(false)
	modeMenuOpen := ui.NewSignal(false)

	ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760), s.Padding(8, 16, 18, 16), s.NoShrink(true), s.Gap(6)).Children(func() {
		// Command/skill autocomplete popup when typing "/" or "@" on a remote
		// thread or new-chat composer.
		ui.Dynamic(func() {
			r.content.Get()
			text := draft.Get()
			var th *core.Thread
			if id != "" {
				th = r.details[id]
			} else {
				prov := r.provider.Get()
				th = &core.Thread{Provider: prov, AvailableCommands: r.cachedAgentCommands(prov)}
			}
			matches := filterRemoteSlashCommands(th, text)
			if len(matches) == 0 {
				return
			}
			provider := Provider(th.Provider)
			components.Card(p).Key(keyPrefix+"-slash-menu").Style(s.Width(s.Fill), s.Padding(6), s.Gap(2)).Children(func() {
				for i, cmd := range matches {
					if i >= 6 {
						break
					}
					c := cmd
					trigger := normalizeCommandTrigger(c.Trigger)
					label := trigger + c.Name
					desc := a.builtinCommandDescription(c.Builtin, provider, c.Description)
					insert := func() {
						if trigger == "@" {
							if cq, ok := composerCommandQueryFor(draft.Peek()); ok && cq.Trigger == "@" {
								cur := draft.Peek()
								draft.Set(cur[:cq.Start] + trigger + c.Name + " ")
								return
							}
						}
						draft.Set(trigger + c.Name + " ")
					}
					ui.ButtonBase().Key(fmt.Sprintf("%s-sc-%s-%s", keyPrefix, trigger, c.Name)).Label(label).Style(
						s.Width(s.Fill), s.Padding(5, 8), s.Radius(8), s.Gap(8), s.Align(s.Center),
						s.Hover(s.Background(p.SurfaceHover)),
					).OnClick(insert).Children(func() {
						ui.Text(label).Style(s.Font(p.EffectiveMonoFont()), s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(p.Text))
						if desc != "" {
							ui.Text(desc).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(11), s.TextColor(p.TextMuted))
						}
					})
				}
			})
		})

		// Quoted refs & attachment chips.
		ui.Dynamic(func() {
			r.content.Get()
			refs := r.quoted[id]
			atts := r.attachments[id]
			if len(refs) == 0 && len(atts) == 0 {
				return
			}
			ui.Row().Key(keyPrefix+"-chips").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
				for _, ref := range refs {
					rf := ref
					components.RemovableChip(p, keyPrefix+"-q-"+rf, "@"+rf, icons.closeX).OnClick(func() { r.removeQuotedRef(id, rf) })
				}
				for i, att := range atts {
					idx := i
					components.RemovableChip(p, fmt.Sprintf("%s-att-%d", keyPrefix, i), att.Name, icons.closeX).OnClick(func() {
						cur := r.attachments[id]
						if idx >= 0 && idx < len(cur) {
							r.attachments[id] = append(cur[:idx], cur[idx+1:]...)
							bumpSig(r.content)
						}
					})
				}
			})
		})

		components.ComposerSurface(p).Children(func() {
			var area *ui.TextAreaElement
			area = ui.TextAreaBase(draft).Placeholder(func() string {
				if id != "" {
					return a.t("chat.composerPlaceholderQuick")
				}
				switch NewSessionMode(r.mode.Get()) {
				case NewSessionWorktree:
					return a.t("blank.placeholder")
				case NewSessionExistingWorktree:
					return a.t("blank.placeholderExisting")
				case NewSessionMainRepo:
					return a.t("chat.composerPlaceholderMainRepo")
				default:
					return a.t("blank.placeholderQuick")
				}
			}).Lines(2, 5).OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyTab && k.Mods == 0 {
					txt := draft.Peek()
					var th *core.Thread
					if id != "" {
						th = r.details[id]
					} else {
						prov := r.provider.Peek()
						th = &core.Thread{Provider: prov, AvailableCommands: r.cachedAgentCommands(prov)}
					}
					if th != nil {
						if matches := filterRemoteSlashCommands(th, txt); len(matches) > 0 {
							cmd := matches[0]
							trigger := normalizeCommandTrigger(cmd.Trigger)
							if q, ok := composerCommandQueryFor(txt); trigger == "@" && ok && q.Trigger == "@" {
								draft.Set(txt[:q.Start] + trigger + cmd.Name + " ")
							} else {
								draft.Set(trigger + cmd.Name + " ")
							}
							return true
						}
					}
				}
				if k.Key != ui.KeyEnter {
					return false
				}
				if k.Mods == ui.Cmd {
					start, end := area.TextSelection()
					area.ReplaceText(start, end, "\n")
				} else if k.Mods == 0 {
					r.send(id)
				} else {
					return false
				}
				return true
			})
			area.Key(keyPrefix+"-composer-"+id).Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(p.Text))

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
				r.composerTools(p, keyPrefix, tab, id, compact, modelMenuOpen, modeMenuOpen)
				ui.Dynamic(func() {
					r.content.Get()
					title := a.t("chat.send")
					if id == "" {
						title = a.t("blank.startShort")
					} else if th := r.details[id]; th != nil && th.Status == "running" {
						title = a.t("chat.queue")
					}
					components.PrimaryButton(p, title, icons.send).Key(keyPrefix + "-send-" + id).Disabled(func() bool {
						if r.disabled() {
							return true
						}
						if strings.TrimSpace(draft.Get()) == "" && len(r.attachments[id]) == 0 {
							return true
						}
						if id != "" {
							return r.details[id] == nil
						}
						r.repo.Get()
						r.provider.Get()
						r.mode.Get()
						r.selectedWorktree.Get()
						_, ok := r.creation()
						return !ok
					}).OnClick(func() { r.send(id) })
				})
			})
		})

		// Inline model selector modal/drawer for active remote thread.
		if id != "" {
			r.modelPickerModal(p, keyPrefix, id, modelMenuOpen)
			r.modePickerModal(p, keyPrefix, id, modeMenuOpen)
		}
	})
}

func (r *remoteWorkspace) composerTools(p components.Palette, keyPrefix string, tab *ChatTab, id string, compact func() bool, modelMenuOpen, modeMenuOpen *ui.Signal[bool]) {
	a := r.app
	ui.ScrollView().Scrollbars(false).Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.MinWidth(0), s.Grow(1), s.Height(30)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
			// Attach files (multipart upload to remote host).
			components.IconButton(p, a.t("chat.attachFiles"), icons.paperclip, false).Key(keyPrefix + "-attach").Disabled(func() bool { return r.disabled() || id == "" }).OnClick(func() {
				if a.Win == nil {
					return
				}
				go func() {
					paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.Win, Title: a.t("chat.attachFiles"), Multiple: true})
					if err != nil || len(paths) == 0 {
						return
					}
					a.postOnUI(func() {
						for _, fp := range paths {
							r.attachments[id] = append(r.attachments[id], Attachment{
								Name: filepath.Base(fp),
								Path: fp,
							})
						}
						bumpSig(r.content)
					})
				}()
			})

			// Remote Terminal Tray toggle.
			toggleTerm := func() {
				if tab == nil || id == "" {
					return
				}
				tab.ShowTray = !tab.ShowTray
				tab.ensureShowTraySig().Set(tab.ShowTray)
				if tab.ShowTray {
					r.ensureTerminal(id, "shell", false)
				}
			}
			ui.Show(compact, func() {
				components.IconButton(p, a.t("chat.terminal"), icons.terminal, tab != nil && tab.ShowTray).Key(keyPrefix + "-term-sm").Disabled(func() bool { return id == "" }).OnClick(toggleTerm)
			}, func() {
				components.GhostButton(p, a.t("chat.terminal"), icons.terminal, p.TextSecondary, tab != nil && tab.ShowTray).Key(keyPrefix + "-term").Disabled(func() bool { return id == "" }).OnClick(toggleTerm)
			})

			if id == "" {
				return
			}
			ui.Dynamic(func() {
				r.content.Get()
				th := r.details[id]
				if th == nil {
					return
				}
				provider := Provider(th.Provider)
				label := th.Model
				if label == "" {
					label = th.Provider
				}
				brandGhostButton(p, label+" ▾", provider, false).Key(keyPrefix + "-model-btn").Disabled(r.disabled).OnClick(func() {
					modelMenuOpen.Set(true)
				})
				modeLabel, _ := a.composerMode(provider, th.PermissionMode, "", "")
				for _, choice := range th.Permissions {
					if choice.ID == th.PermissionMode {
						modeLabel = choice.Label
						break
					}
				}
				components.GhostButton(p, modeLabel+" ▾", icons.shield, p.TextSecondary, false).Key(keyPrefix + "-mode-btn").Disabled(r.disabled).OnClick(func() {
					modeMenuOpen.Set(true)
				})
				components.GhostButton(p, "@git-diff", nil, p.TextSecondary, false).Key(keyPrefix + "-gitdiff").Disabled(r.disabled).OnClick(func() {
					r.addQuotedRef(id, "git-diff")
				})
			})
		})
	})
}

func (r *remoteWorkspace) modelPickerModal(p components.Palette, keyPrefix, id string, open *ui.Signal[bool]) {
	a := r.app
	components.Modal(p, open, 420, a.t("model.pickerTitle"), func() {
		th := r.details[id]
		if th == nil {
			return
		}
		var models []core.ModelOption
		for _, ag := range r.snapshot.Agents {
			if ag.ID == th.Provider {
				models = ag.Models
				break
			}
		}
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(260)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for _, opt := range models {
					m := opt
					active := th.ModelID == m.ID
					bg := s.Transparent
					if active {
						bg = p.SurfaceActive
					}
					ui.Column().Key(keyPrefix+"-mwrap-"+m.ID).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						ui.ButtonBase().Key(keyPrefix+"-mopt-"+m.ID).Label(firstNonEmpty(m.Label, m.ID)).Style(
							s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Align(s.Center), s.Justify(s.SpaceBetween),
							s.Background(bg), s.Hover(s.Background(p.SurfaceHover)),
						).OnClick(func() {
							r.updateThreadModel(id, m.ID, firstNonEmpty(m.Label, m.ID), m.DefaultEffort)
							open.Set(false)
						}).Children(func() {
							ui.Text(firstNonEmpty(m.Label, m.ID)).Style(s.FontSize(13), s.TextColor(p.Text))
							if active {
								ui.Icon(icons.check).Style(s.FontSize(13), s.TextColor(p.Success))
							}
						})
						if active && len(m.Efforts) > 0 {
							ui.Row().Style(s.Padding(0, 10, 4, 10), s.Gap(4), s.Wrap(true)).Children(func() {
								for _, eff := range m.Efforts {
									e := eff
									selected := strings.EqualFold(th.Effort, e)
									components.SecondaryButton(p, e, nil).Key(keyPrefix+"-eff-"+m.ID+"-"+e).Style(
										s.Padding(3, 8),
										s.Background(func() s.Color {
											if selected {
												return p.SurfaceActive
											}
											return p.Surface
										}),
									).OnClick(func() {
										r.updateThreadModel(id, m.ID, firstNonEmpty(m.Label, m.ID), e)
										open.Set(false)
									})
								}
							})
						}
					})
				}
			})
		})
	})
}

func (r *remoteWorkspace) modePickerModal(p components.Palette, keyPrefix, id string, open *ui.Signal[bool]) {
	a := r.app
	components.Modal(p, open, 380, a.t("chat.permissionMode"), func() {
		th := r.details[id]
		if th == nil {
			return
		}
		choices := th.Permissions
		if len(choices) == 0 {
			for _, ag := range r.snapshot.Agents {
				if ag.ID == th.Provider {
					choices = ag.Permissions
					break
				}
			}
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			for _, ch := range choices {
				c := ch
				active := th.PermissionMode == c.ID
				bg := s.Transparent
				if active {
					bg = p.SurfaceActive
				}
				ui.ButtonBase().Key(keyPrefix+"-popt-"+string(c.ID)).Label(c.Label).Style(
					s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Background(bg), s.Hover(s.Background(p.SurfaceHover)),
				).OnClick(func() {
					r.updateThreadPermissionMode(id, string(c.ID))
					open.Set(false)
				}).Children(func() {
					ui.Text(c.Label).Style(s.FontSize(13), s.TextColor(p.Text))
					if active {
						ui.Icon(icons.check).Style(s.FontSize(13), s.TextColor(p.Success))
					}
				})
			}
		})
	})
}

func (r *remoteWorkspace) newChat(p components.Palette, keyPrefix string) {
	a := r.app
	ui.ScrollView().Key(keyPrefix+"-new").Style(s.Grow(1), s.Width(s.Fill), s.MaxWidth(610), s.Padding(24), s.Gap(14)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(28, 0, 6, 0), s.Gap(16)).Children(func() {
			ui.Dynamic(func() {
				icon, title := icons.chatIcon, "blank.title"
				switch NewSessionMode(r.mode.Get()) {
				case NewSessionExistingWorktree:
					icon, title = icons.branch, "blank.titleExistingWorktree"
				case NewSessionMainRepo:
					icon, title = icons.folder, "blank.titleMainRepo"
				case NewSessionQuick:
					title = "blank.titleQuickChat"
				}
				renderNewChatHeading(p, icon, a.t(title), a.tf("hosts.runOn", map[string]any{"name": r.host.Name}))
			})
			ui.ScrollView().Scrollbars(false).Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.MaxWidth(s.Percent(100))).Children(func() {
				components.Segmented(p, r.mode, false, a.t("blank.modeNewWorktree"), a.t("blank.modeExistingWorktree"), a.t("blank.modeMainRepo"), a.t("blank.modeQuickChat"))
			})
		})
		ui.Dynamic(func() {
			r.catalog.Get()
			r.worktreeRev.Get()
			curMode := NewSessionMode(r.mode.Get())
			if curMode != NewSessionQuick {
				var names []string
				var activeRepo *core.Repo
				for i := range r.snapshot.Repos {
					rp := r.snapshot.Repos[i]
					lbl := repoLabel(rp)
					names = append(names, lbl)
					if lbl == r.repo.Get() {
						activeRepo = &rp
					}
				}
				ui.Text(a.t("picker.selectRepo")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
				ui.Select(r.repo, names).Key(keyPrefix + "-repo").Disabled(len(names) == 0).Style(s.Width(s.Fill))

				if activeRepo != nil && curMode == NewSessionWorktree {
					if activeRepo.NonGit {
						ui.Text(a.t("hosts.unsupported")).Style(s.TextColor(p.TextMuted), s.FontSize(12))
					} else {
						hint := a.t("picker.selectBranch")
						if activeRepo.BaseBranch != "" {
							hint += " · " + activeRepo.BaseBranch
						}
						components.TextField(p, keyPrefix+"-base", r.branch, hint)
					}
				}
				if activeRepo != nil && curMode == NewSessionExistingWorktree {
					wts := r.worktrees[activeRepo.ID]
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text(a.t("blank.modeExistingWorktree")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
						components.IconButton(p, a.t("diff.refresh"), icons.refresh, false).Key(keyPrefix + "-wt-refresh").OnClick(func() {
							r.loadWorktrees(activeRepo.ID)
						})
					})
					if len(wts) == 0 {
						ui.Text(a.t("remote.noWorktrees")).Style(s.FontSize(12), s.TextColor(p.TextMuted))
					} else {
						opts := make([]string, 0, len(wts))
						for _, wt := range wts {
							opts = append(opts, wt.Path)
						}
						ui.Select(r.selectedWorktree, opts).Key(keyPrefix + "-wt-select").Style(s.Width(s.Fill))
					}
				}
			}
			var providers, models []string
			for _, ag := range r.snapshot.Agents {
				if !ag.Enabled || !ag.Installed {
					continue
				}
				providers = append(providers, ag.ID)
				if ag.ID == r.provider.Get() {
					for _, m := range ag.Models {
						if m.ID != "" {
							models = append(models, m.ID)
						}
					}
				}
			}
			ui.Text(a.t("newWorktree.agentLabel")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
			if len(providers) == 0 {
				ui.Text(a.t("hosts.noAgent")).Style(s.FontSize(12), s.TextColor(p.TextMuted))
				return
			}
			ui.Select(r.provider, providers).Key(keyPrefix + "-agent").Style(s.Width(s.Fill))
			if len(models) > 0 {
				ui.Text(a.t("model.pickerTitle")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
				ui.Combobox(r.model, models).Placeholder(a.t("newWorktree.effortDefault")).Key(keyPrefix + "-model").Style(s.Width(s.Fill))
			}
		})
	})
}

// repoDialog provides both manual host path entry AND an interactive remote
// directory browser powered by GET /api/v1/fs/list.
func (r *remoteWorkspace) repoDialog(p components.Palette, open *ui.Signal[bool]) {
	a, h := r.app, r.host
	path := ui.NewSignal("")
	listing := ui.NewSignal[*core.DirListing](nil)
	browsing := ui.NewSignal(false)
	browse := func(dir string) {
		if !r.online {
			return
		}
		browsing.Set(true)
		ctx := r.ctx
		go func() {
			res, err := h.ListDirectory(ctx, dir)
			r.post(ctx, func() {
				browsing.Set(false)
				if err == nil {
					listing.Set(&res)
					if path.Peek() == "" || dir != "" {
						path.Set(res.CurrentPath)
					}
				}
			})
		}()
	}
	components.Modal(p, open, 500, a.t("blank.addRepoCTA"), func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(h.Name).Style(s.TextColor(p.TextSecondary), s.FontSize(12), s.SingleLine(true))
			components.SecondaryButton(p, a.t("remote.browseHostDirs"), icons.folder).Key("remote-browse-dirs").Disabled(browsing).OnClick(func() {
				browse(strings.TrimSpace(path.Peek()))
			})
		})
		submit := func() {
			dir := strings.TrimSpace(path.Peek())
			if dir == "" {
				return
			}
			var repo core.Repo
			r.write(func(ctx context.Context) error {
				var err error
				repo, err = h.RegisterRepo(ctx, dir)
				return err
			}, func() {
				open.Set(false)
				r.startInRepo(repo)
			})
		}
		components.TextField(p, "remote-repo-path", path, a.t("hosts.path")).OnSubmit(submit)
		ui.Dynamic(func() {
			cur := listing.Get()
			if cur == nil {
				return
			}
			components.Inset(p).Key("remote-dir-browser").Style(s.Width(s.Fill), s.Padding(8), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					if cur.ParentPath != "" {
						components.IconButton(p, a.t("remote.parentDir"), icons.arrowLeft, false).Key("rdir-up").OnClick(func() {
							browse(cur.ParentPath)
						})
					}
					ui.Text(cur.CurrentPath).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Font(p.EffectiveMonoFont()), s.FontSize(11), s.TextColor(p.TextSecondary))
					if cur.IsGitRepo {
						components.Badge(p.SuccessBg, p.Success, "Git")
					}
				})
				ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(160)).Children(func() {
					for _, ent := range cur.Entries {
						e := ent
						ui.ButtonBase().Key("rdir-"+e.Path).Label(e.Name).Style(
							s.Width(s.Fill), s.Padding(5, 8), s.Radius(6), s.Gap(6), s.Align(s.Center),
							s.Hover(s.Background(p.SurfaceHover)),
						).OnClick(func() {
							path.Set(e.Path)
							browse(e.Path)
						}).Children(func() {
							ui.Icon(icons.folder).Style(s.FontSize(12), s.TextColor(p.TextMuted))
							ui.Text(e.Name).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(p.Text))
							if e.IsGitRepo {
								components.Badge(p.SuccessBg, p.Success, "Git")
							}
						})
					}
				})
			})
		})
		ui.Dynamic(func() {
			r.status.Get()
			if r.problem != "" {
				ui.Text(r.problem).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.Danger))
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
			components.SecondaryButton(p, a.t("rename.cancel"), nil).OnClick(func() { open.Set(false) })
			components.PrimaryButton(p, a.t("blank.addRepoCTA"), nil).Disabled(func() bool { return r.disabled() || strings.TrimSpace(path.Get()) == "" }).OnClick(submit)
		})
	})
}

func (r *remoteWorkspace) startInRepo(repo core.Repo) {
	r.repo.Set(repoLabel(repo))
	r.loadWorktrees(repo.ID)
	if repo.NonGit {
		r.mode.Set(int(NewSessionMainRepo))
	} else {
		r.mode.Set(int(NewSessionWorktree))
	}
	r.selectTab("")
}

func (r *remoteWorkspace) startInExistingWorktree(repo core.Repo, wtPath string) {
	r.repo.Set(repoLabel(repo))
	r.selectedWorktree.Set(wtPath)
	r.mode.Set(int(NewSessionExistingWorktree))
	r.selectTab("")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
