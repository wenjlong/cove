package coveui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"
	"cove/internal/core"
	"cove/internal/remote"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

type remoteBotsState struct {
	goals       botGoalEditor
	rev         *ui.Signal[int]
	snap        remote.BotsSnapshot
	loaded      bool
	unsupported bool
	errText     string
	refreshing  bool
	dirty       bool

	viewKind    botViewKind
	activeBotID string
	activeChat  string
	activeWkID  string
	activeGrpID string

	searchQuery   *ui.Signal[string]
	filterSeg     *ui.Signal[int]
	inspectorOpen bool
	inspectorTab  *ui.Signal[int]
	memoryFileTab *ui.Signal[int]

	composerDraft    *ui.Signal[string]
	soulDraft        *ui.Signal[string]
	soulDraftBot     string
	hbDraft          *ui.Signal[string]
	hbDraftBot       string
	newUserDraft     *ui.Signal[string]
	memory           botMemoryState
	tidyBusy         bool
	distillDismissed map[string]time.Time
	scrollStates     map[string]*ui.ScrollState
	transcriptHold   func()
	forceScroll      map[string]bool
	expandedWorklog  map[string]bool
	diffWorkerID     string
	diffFiles        []*DiffFile
	diffSelected     int
	diffLayout       *ui.Signal[int]
	diffLoading      bool
	diffRequestSeq   int

	// Remote modals & floating popovers
	createOpen         *ui.Signal[bool]
	createAvatar       string
	createAvatarPick   bool
	createAvatarAnchor ui.Rect
	createName         *ui.Signal[string]
	createPurpose      *ui.Signal[string]
	createProv         string
	createProvPick     bool
	createProvAnchor   ui.Rect
	createLinkedRepos  map[string]bool
	createRepoPick     bool
	createRepoAnchor   ui.Rect

	permPickBotID  string
	permPickAnchor ui.Rect

	autoOpen         *ui.Signal[bool]
	autoMode         string
	autoEventSource  string
	autoEventFilter  *ui.Signal[string]
	autoTitle        *ui.Signal[string]
	autoTime         *ui.Signal[string]
	autoCron         *ui.Signal[string]
	autoOnceBy       *ui.Signal[string]
	autoPrecheck     *ui.Signal[string]
	autoSilentWhenOK *ui.Signal[bool]
	autoPrompt       *ui.Signal[string]

	groupOpen    *ui.Signal[bool]
	groupName    *ui.Signal[string]
	groupMembers map[string]bool

	connOpen   *ui.Signal[bool]
	connKind   bots.ConnectorKind
	connEditID string
	connURL    *ui.Signal[string]
	connCmd    *ui.Signal[string]
	connArgs   *ui.Signal[string]
	connToken  *ui.Signal[string]
	connMode   *ui.Signal[int] // 0 HTTP URL, 1 stdio
	connName   *ui.Signal[string]
	connSearch *ui.Signal[string]
}

func (r *remoteWorkspace) ensureBots() *remoteBotsState {
	if r.bots == nil {
		r.bots = &remoteBotsState{
			rev:               ui.NewSignal(0),
			searchQuery:       ui.NewSignal(""),
			filterSeg:         ui.NewSignal(0),
			inspectorOpen:     true,
			inspectorTab:      ui.NewSignal(botInspHome),
			memoryFileTab:     ui.NewSignal(botMemSoul),
			composerDraft:     ui.NewSignal(""),
			soulDraft:         ui.NewSignal(""),
			hbDraft:           ui.NewSignal(""),
			newUserDraft:      ui.NewSignal(""),
			scrollStates:      map[string]*ui.ScrollState{},
			forceScroll:       map[string]bool{},
			expandedWorklog:   map[string]bool{},
			diffLayout:        ui.NewSignal(0),
			createOpen:        ui.NewSignal(false),
			createAvatar:      "penguin",
			createName:        ui.NewSignal(""),
			createPurpose:     ui.NewSignal(""),
			createProv:        "",
			createLinkedRepos: map[string]bool{},
			autoOpen:          ui.NewSignal(false),
			autoMode:          "weekdays",
			autoEventSource:   bots.EventGitHubReviewRequested,
			autoEventFilter:   ui.NewSignal(""),
			autoTitle:         ui.NewSignal(""),
			autoTime:          ui.NewSignal("09:00"),
			autoCron:          ui.NewSignal("0 9 * * 1-5"),
			autoOnceBy:        ui.NewSignal("+30m"),
			autoPrecheck:      ui.NewSignal(""),
			autoSilentWhenOK:  ui.NewSignal(false),
			autoPrompt:        ui.NewSignal(""),
			groupOpen:         ui.NewSignal(false),
			groupName:         ui.NewSignal(""),
			groupMembers:      map[string]bool{},
			connOpen:          ui.NewSignal(false),
			connKind:          bots.ConnectorMCP,
			connURL:           ui.NewSignal(""),
			connCmd:           ui.NewSignal(""),
			connArgs:          ui.NewSignal(""),
			connToken:         ui.NewSignal(""),
			connMode:          ui.NewSignal(0),
			connName:          ui.NewSignal(""),
			connSearch:        ui.NewSignal(""),
		}
	}
	return r.bots
}

func (r *remoteWorkspace) toggleBotsInspector() {
	rb := r.ensureBots()
	rb.inspectorOpen = !rb.inspectorOpen
	bumpSig(rb.rev)
}

func (r *remoteWorkspace) botsDotTone() string {
	rb := r.ensureBots()
	rb.rev.Get()
	for _, b := range rb.snap.Bots {
		if botNeedsCount(b) > 0 {
			return "warning"
		}
	}
	return ""
}

func (r *remoteWorkspace) connectBots(ctx context.Context, h remote.Host) {
	delay := time.Second
	for ctx.Err() == nil {
		snap, err := h.BotsSnapshot(ctx)
		if err == nil {
			delay = time.Second
			r.post(ctx, func() {
				rb := r.ensureBots()
				rb.loaded = true
				rb.unsupported = false
				rb.errText = ""
				rb.applySnapshot(snap)
				r.syncRemoteBotCreateProvider()
				bumpSig(rb.rev)
			})
			err = h.WatchBots(ctx, func(kind string) {
				r.post(ctx, func() {
					r.refreshBots()
				})
			})
		} else if errors.Is(err, remote.ErrBotsUnsupported) {
			r.post(ctx, func() {
				rb := r.ensureBots()
				rb.loaded = true
				rb.unsupported = true
				rb.errText = ""
				bumpSig(rb.rev)
			})
			return
		} else if errors.Is(err, remote.ErrUnauthorized) {
			return
		} else {
			r.post(ctx, func() {
				rb := r.ensureBots()
				rb.errText = err.Error()
				bumpSig(rb.rev)
			})
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			if delay < 10*time.Second {
				delay *= 2
			}
		}
	}
}

func (r *remoteWorkspace) refreshBots() {
	if r.ctx == nil || r.ctx.Err() != nil {
		return
	}
	rb := r.ensureBots()
	if rb.refreshing {
		rb.dirty = true
		return
	}
	rb.refreshing = true
	rb.dirty = false
	ctx := r.ctx
	h := r.host
	go func() {
		snap, err := h.BotsSnapshot(ctx)
		r.post(ctx, func() {
			rb := r.ensureBots()
			rb.refreshing = false
			if err == nil {
				rb.loaded = true
				rb.unsupported = false
				rb.errText = ""
				rb.applySnapshot(snap)
				r.syncRemoteBotCreateProvider()
				bumpSig(rb.rev)
			} else if errors.Is(err, remote.ErrBotsUnsupported) {
				rb.loaded = true
				rb.unsupported = true
				bumpSig(rb.rev)
			}
			if rb.dirty {
				rb.dirty = false
				r.refreshBots()
			}
		})
	}()
}

func (rb *remoteBotsState) applySnapshot(snap remote.BotsSnapshot) {
	rb.snap = snap
	if len(snap.Bots) == 0 {
		rb.activeBotID = ""
		rb.activeChat = ""
		rb.activeWkID = ""
		bumpSig(rb.rev)
		return
	}
	cur := rb.botByID(rb.activeBotID)
	if cur == nil {
		cur = snap.Bots[0]
		rb.activeBotID = cur.ID
		rb.viewKind = botViewChat
		if len(cur.Chats) > 0 {
			rb.activeChat = cur.Chats[0].ID
		}
	} else {
		foundChat := false
		for _, ch := range cur.Chats {
			if ch.ID == rb.activeChat {
				foundChat = true
				break
			}
		}
		if !foundChat && len(cur.Chats) > 0 {
			rb.activeChat = cur.Chats[0].ID
		}
	}
	if rb.soulDraftBot != cur.ID {
		rb.soulDraftBot = cur.ID
		rb.soulDraft.Set(cur.Soul)
	}
	if rb.hbDraftBot != cur.ID {
		rb.hbDraftBot = cur.ID
		rb.hbDraft.Set(cur.Heartbeat)
	}
	bumpSig(rb.rev)
}

func (rb *remoteBotsState) botByID(id string) *bots.Bot {
	for _, b := range rb.snap.Bots {
		if b.ID == id {
			return b
		}
	}
	return nil
}

func (rb *remoteBotsState) groupByID(id string) *bots.BotGroup {
	for i := range rb.snap.Groups {
		if rb.snap.Groups[i].ID == id {
			return &rb.snap.Groups[i]
		}
	}
	return nil
}

func (rb *remoteBotsState) isRunActive(key string) bool {
	return slices.Contains(rb.snap.ActiveRuns, key)
}

func (rb *remoteBotsState) scrollState(key string) *ui.ScrollState {
	if sc, ok := rb.scrollStates[key]; ok && sc != nil {
		return sc
	}
	sc := ui.NewScrollState()
	rb.scrollStates[key] = sc
	return sc
}

func (r *remoteWorkspace) runRemoteBotAction(fn func(ctx context.Context, h remote.Host) error, onOK func()) {
	ctx := r.ctx
	h := r.host
	if ctx == nil || ctx.Err() != nil {
		return
	}
	go func() {
		err := fn(ctx, h)
		r.post(ctx, func() {
			if err != nil {
				r.app.showToast(err.Error())
				return
			}
			if onOK != nil {
				onOK()
			}
			r.refreshBots()
		})
	}()
}

func (r *remoteWorkspace) loadRemoteBotDiff(botID, workerID string) {
	r.loadRemoteBotDiffAsync(botID, workerID, true)
}

func (r *remoteWorkspace) loadRemoteBotDiffAsync(botID, workerID string, notifyNow bool) {
	rb := r.ensureBots()
	if botID == "" || workerID == "" {
		rb.diffFiles = nil
		rb.diffWorkerID = ""
		rb.diffLoading = false
		return
	}
	rb.diffWorkerID = workerID
	rb.diffLoading = true
	rb.diffRequestSeq++
	seq := rb.diffRequestSeq
	ctx := r.ctx
	h := r.host
	if notifyNow {
		bumpSig(rb.rev)
	}
	go func() {
		changes, err := h.BotWorkerDiff(ctx, botID, workerID)
		var out []*DiffFile
		if err == nil {
			for _, fc := range changes {
				name := filepath.Base(fc.Path)
				if name == "." || name == "/" || name == "" {
					name = fc.Path
				}
				out = append(out, newDiffFile(name, fc.Path, fc.ChangeKind, fc.OldContent, fc.NewContent))
			}
		}
		r.post(ctx, func() {
			if rb.diffRequestSeq != seq {
				return
			}
			rb.diffLoading = false
			rb.diffFiles = out
			if rb.diffSelected >= len(out) {
				rb.diffSelected = 0
			}
			bumpSig(rb.rev)
		})
	}()
}

func (r *remoteWorkspace) hostLabel() string {
	if strings.TrimSpace(r.host.Name) != "" {
		return r.host.Name
	}
	if r.bots != nil && strings.TrimSpace(r.bots.snap.HostName) != "" {
		return r.bots.snap.HostName
	}
	return r.host.URL
}

// renderBots renders the full Remote Bots 3-column workspace driven entirely by
// the paired remote cove-serve host (strictly isolated from local ~/.cove/bots).
func (r *remoteWorkspace) renderBots(pal components.Palette) {
	a := r.app
	rb := r.ensureBots()

	ui.Row().Key("remote-bots-root-"+r.host.URL).Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background),
	).Children(func() {
		// 1. Left Remote Bots Sidebar (respects Cmd+B r.hidden toggle)
		ui.Show(func() bool { return !r.hidden.Get() }, func() {
			r.renderRemoteBotsSidebar(pal, rb)
		})

		// 2. Center Stage (Chat / Worker / Group / Unsupported / Empty)
		a.renderBotSplit(func() {
			r.renderRemoteBotsTopBar(pal, rb)
			stageKey := func() string {
				rb.rev.Get()
				if rb.unsupported {
					return "unsupported"
				}
				if !rb.loaded {
					return "loading"
				}
				if len(rb.snap.Bots) == 0 && len(rb.snap.Groups) == 0 {
					return "empty"
				}
				switch rb.viewKind {
				case botViewGroup:
					if g := rb.groupByID(rb.activeGrpID); g != nil {
						return "grp:" + g.ID
					}
				case botViewWorker:
					if b := rb.botByID(rb.activeBotID); b != nil {
						return "wk:" + b.ID + ":" + rb.activeWkID
					}
				}
				if b := rb.botByID(rb.activeBotID); b != nil {
					return "chat:" + b.ID + ":" + rb.activeChat
				}
				return "empty"
			}
			ui.DynamicOn(stageKey, func(_ string) {
				switch {
				case rb.unsupported:
					r.renderRemoteBotsUnsupported(pal)
				case !rb.loaded:
					ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
						ui.Spinner().Style(s.FontSize(16), s.TextColor(pal.TextMuted))
						ui.Text(a.t("bots.remote.connecting")).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
					})
				case len(rb.snap.Bots) == 0 && len(rb.snap.Groups) == 0:
					r.renderRemoteBotsEmpty(pal, rb)
				case rb.viewKind == botViewGroup:
					if g := rb.groupByID(rb.activeGrpID); g != nil {
						r.renderRemoteBotGroupStage(pal, rb, g.ID)
						return
					}
					r.renderRemoteBotsEmpty(pal, rb)
				case rb.viewKind == botViewWorker:
					if b := rb.botByID(rb.activeBotID); b != nil {
						r.renderRemoteBotWorkerStage(pal, rb, b.ID, rb.activeWkID)
						return
					}
					r.renderRemoteBotsEmpty(pal, rb)
				default:
					if b := rb.botByID(rb.activeBotID); b != nil {
						r.renderRemoteBotChatStage(pal, rb, b.ID, rb.activeChat)
						return
					}
					r.renderRemoteBotsEmpty(pal, rb)
				}
			})
		}, func() *bots.Bot {
			rb.rev.Get()
			if !rb.inspectorOpen || rb.unsupported || !rb.loaded {
				return nil
			}
			return rb.botByID(rb.activeBotID)
		}, func(b *bots.Bot) {
			r.renderRemoteBotInspector(pal, rb, b)
		})
	})

	// Remote Bots Modals & Floating Popovers
	r.renderRemotePermPopover(pal, rb)
	r.renderRemoteCreateBotModal(pal, rb)
	r.renderRemoteCreateAvatarPopover(pal, rb)
	r.renderRemoteCreateProvPopover(pal, rb)
	r.renderRemoteCreateRepoPopover(pal, rb)
	r.renderRemoteAutomationModal(pal, rb)
	r.renderRemoteCreateGroupModal(pal, rb)
	r.renderRemoteConnectorModal(pal, rb)
}

func (r *remoteWorkspace) renderRemoteBotsTopBar(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	ui.Row().DragWindow().Style(
		s.Width(s.Fill), s.Height(panelHeaderHeight), s.Padding(0, 14),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
		s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
	).Children(func() {
		ui.Dynamic(func() {
			rb.rev.Get()
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
				if r.hidden.Get() {
					components.IconButton(pal, a.t("app.menu.toggleSidebar"), icons.panelLeft, false).Key("rb-show-sb").OnClick(func() {
						r.hidden.Set(false)
					})
				}
				components.Badge(pal.SuccessBg, pal.Success, a.tf("bots.remote.hostBadge", map[string]any{"host": r.hostLabel()}))
				if b := rb.botByID(rb.activeBotID); b != nil && rb.viewKind != botViewGroup {
					ui.Text(b.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				} else if g := rb.groupByID(rb.activeGrpID); g != nil && rb.viewKind == botViewGroup {
					ui.Text("# "+g.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				}
			})
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			components.IconButton(pal, a.t("bots.diff.refresh"), icons.refresh, false).Key("rb-refresh").OnClick(func() {
				r.refreshBots()
			})
			components.IconButton(pal, a.t("bots.toggleInspector"), icons.panelRight, false).Key("rb-toggle-insp").OnClick(func() {
				r.toggleBotsInspector()
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteBotsUnsupported(pal components.Palette) {
	a := r.app
	ui.Column().Key("rb-unsupported").Style(
		s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(10),
	).Children(func() {
		ui.Icon(icons.bot).Style(s.FontSize(28), s.TextColor(pal.TextMuted))
		ui.Text(a.t("bots.remote.unsupportedTitle")).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
		ui.Text(a.tf("bots.remote.unsupportedDesc", map[string]any{"host": r.hostLabel()})).Style(
			s.MaxWidth(440), s.FontSize(12), s.TextColor(pal.TextSecondary), s.TextAlign(s.Center),
		)
		components.SecondaryButton(pal, a.t("bots.remote.retry"), icons.refresh).Key("rb-retry").OnClick(func() {
			r.refreshBots()
		})
	})
}

func (r *remoteWorkspace) remoteBotAgentCatalog() ([]core.AgentInfo, bool) {
	if r == nil {
		return nil, false
	}
	if r.bots != nil && len(r.bots.snap.Agents) > 0 {
		return r.bots.snap.Agents, true
	}
	// Backward compatibility: older cove-serve hosts omit Agents from
	// /api/v1/bots/snapshot, so fall back to /api/v1/snapshot.
	if len(r.snapshot.Agents) > 0 {
		return r.snapshot.Agents, true
	}
	if r.bots != nil && r.bots.loaded && r.started {
		return nil, true
	}
	return nil, false
}

func (r *remoteWorkspace) remoteBotSelectableAgents() ([]modelOption, bool) {
	catalog, known := r.remoteBotAgentCatalog()
	if !known {
		return nil, false
	}
	return remoteBotAgentsFromCatalog(catalog), true
}

func (r *remoteWorkspace) syncRemoteBotCreateProvider() {
	if r == nil || r.bots == nil {
		return
	}
	rb := r.bots
	agents, known := r.remoteBotSelectableAgents()
	if !known {
		return
	}
	for _, ag := range agents {
		if string(ag.Provider) == rb.createProv {
			return
		}
	}
	if len(agents) > 0 {
		rb.createProv = string(agents[0].Provider)
	} else {
		rb.createProv = ""
	}
}

func (r *remoteWorkspace) openCreateBot() {
	rb := r.ensureBots()
	rb.createName.Set("")
	rb.createPurpose.Set("")
	rb.createAvatarPick = false
	rb.createProvPick = false
	rb.createRepoPick = false
	clear(rb.createLinkedRepos)
	rb.createProv = ""
	r.syncRemoteBotCreateProvider()
	rb.createOpen.Set(true)
	bumpSig(rb.rev)
}

func (r *remoteWorkspace) renderRemoteBotsEmpty(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	ui.Column().Key("rb-empty").Style(
		s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(10),
	).Children(func() {
		ui.Icon(icons.bot).Style(s.FontSize(28), s.TextColor(pal.TextMuted))
		ui.Text(a.tf("bots.remote.emptyTitle", map[string]any{"host": r.hostLabel()})).Style(
			s.FontSize(16), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text),
		)
		ui.Text(a.t("bots.remote.emptySubtitle")).Style(
			s.MaxWidth(440), s.FontSize(12), s.TextColor(pal.TextSecondary), s.TextAlign(s.Center),
		)
		components.PrimaryButton(pal, a.t("bots.createFirst"), icons.plus).Key("rb-empty-create").OnClick(r.openCreateBot)
	})
}

func (r *remoteWorkspace) renderRemoteBotsSidebar(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	ui.Column().Key("rb-sidebar").Style(
		s.Width(268), s.NoShrink(true), s.Height(s.Fill),
		s.Background(pal.Surface), s.BorderWidth(0, 1, 0, 0), s.BorderColor(pal.BorderSubtle),
	).Children(func() {
		// Sidebar header
		ui.Row().DragWindow().Style(
			s.Width(s.Fill), s.Height(panelHeaderHeight), s.Padding(0, 12),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6), s.NoShrink(true),
		).Children(func() {
			ui.Text(a.t("bots.title")).Style(s.FontSize(14), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				components.SecondaryButton(pal, a.t("bots.new"), icons.plus).Key("rb-new-bot").OnClick(r.openCreateBot)
				components.IconButton(pal, a.t("bots.menu.newGroup"), icons.chatIcon, false).Key("rb-new-grp").Tooltip(a.t("bots.menu.newGroup")).OnClick(func() {
					rb.groupName.Set("")
					rb.groupMembers = map[string]bool{}
					for i, b := range rb.snap.Bots {
						if i < 2 {
							rb.groupMembers[b.ID] = true
						}
					}
					rb.groupOpen.Set(true)
					bumpSig(rb.rev)
				})
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 10, 8, 10), s.Gap(8), s.NoShrink(true)).Children(func() {
			components.SearchInput(pal, rb.searchQuery, a.t("bots.searchPlaceholder"), icons.search).Key("rb-search")
			components.Segmented(pal, rb.filterSeg, true, a.t("bots.filterAll"), a.t("bots.filterNeeds"), a.t("bots.filterRunning"))
		})

		ui.ScrollView().Key("rb-sb-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(0, 8, 12, 8)).Children(func() {
			ui.Dynamic(func() {
				rb.rev.Get()
				q := strings.ToLower(strings.TrimSpace(rb.searchQuery.Get()))
				filter := rb.filterSeg.Get()

				// Groups section
				if len(rb.snap.Groups) > 0 && filter == 0 {
					ui.Row().Key("rb-sec-grps").Style(s.Width(s.Fill), s.Padding(6, 8, 4, 8), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text(a.t("bots.sectionGroups")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
						ui.Text(strconv.Itoa(len(rb.snap.Groups))).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
					})
					for _, gItem := range rb.snap.Groups {
						g := gItem
						if q != "" && !strings.Contains(strings.ToLower(g.Name), q) {
							continue
						}
						active := rb.viewKind == botViewGroup && rb.activeGrpID == g.ID
						btn := ui.ButtonBase().Key("rb-grp-"+g.ID).Group().Label(g.Name).Style(
							s.Width(s.Fill), s.Padding(7, 10), s.Radius(10), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
						).OnClick(func() {
							rb.viewKind = botViewGroup
							rb.activeGrpID = g.ID
							bumpSig(rb.rev)
						})
						if active {
							btn.Style(s.Background(pal.SurfaceActive))
						} else {
							btn.Style(s.Hover(s.Background(pal.SurfaceHover)))
						}
						btn.Children(func() {
							ui.Icon(icons.chatIcon).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
							ui.Text("# "+g.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
							del := ui.ButtonBase().Key("rb-grp-del-"+g.ID).Label(a.t("bots.deleteGroup")).Style(
								s.Width(20), s.Height(20), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
								s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(pal.DangerBg)),
							).OnClick(func() {
								r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
									return h.DeleteBotGroup(ctx, g.ID)
								}, func() {
									if rb.activeGrpID == g.ID {
										rb.viewKind = botViewChat
										rb.activeGrpID = ""
									}
								})
							})
							del.Children(func() { ui.Icon(icons.closeX).Style(s.FontSize(11), s.TextColor(pal.TextMuted)) })
						})
					}
				}

				// Bots section
				ui.Row().Key("rb-sec-bots").Style(s.Width(s.Fill), s.Padding(8, 8, 4, 8), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Text(a.t("bots.sectionBots")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
					ui.Text(strconv.Itoa(len(rb.snap.Bots))).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
				})
				for _, bItem := range rb.snap.Bots {
					b := bItem
					needs := botNeedsCount(b)
					hasRun := false
					for _, w := range b.Workers {
						if w.Status == "running" {
							hasRun = true
							break
						}
					}
					if filter == 1 && needs == 0 {
						continue
					}
					if filter == 2 && !hasRun {
						continue
					}
					if q != "" && !strings.Contains(strings.ToLower(b.Name+" "+b.Slug), q) {
						continue
					}
					firstChat := ""
					if len(b.Chats) > 0 {
						firstChat = b.Chats[0].ID
					}
					selected := rb.viewKind == botViewChat && rb.activeBotID == b.ID && rb.activeChat == firstChat
					row := ui.ButtonBase().Key("rb-bot-"+b.ID).Label(b.Name).Style(
						s.Width(s.Fill), s.Padding(7, 10), s.Radius(10), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
					).OnClick(func() {
						rb.viewKind = botViewChat
						rb.activeBotID = b.ID
						rb.activeChat = firstChat
						rb.soulDraftBot = b.ID
						rb.soulDraft.Set(b.Soul)
						rb.hbDraftBot = b.ID
						rb.hbDraft.Set(b.Heartbeat)
						bumpSig(rb.rev)
					})
					if selected {
						row.Style(s.Background(pal.SurfaceActive))
					} else {
						row.Style(s.Hover(s.Background(pal.SurfaceHover)))
					}
					row.Children(func() {
						dot := pal.Success
						if b.Paused {
							dot = pal.TextMuted
						} else if needs > 0 {
							dot = pal.Warning
						}
						a.renderBotAvatar(pal, b.Avatar, 26, &dot)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
								ui.Text(b.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
								ui.Text(b.Provider).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
							})
							ui.Text(r.hostLabel()).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
						if needs > 0 {
							components.Badge(pal.WarningBg, pal.Warning, strconv.Itoa(needs))
						}
						components.IconButton(pal, a.t("bots.newChat"), icons.plus, false).Key("rb-new-ch-" + b.ID).Tooltip(a.t("bots.newChat")).OnClick(func() {
							r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
								ch, err := h.CreateBotChat(ctx, b.ID, "")
								if err == nil {
									r.post(ctx, func() {
										rb.viewKind = botViewChat
										rb.activeBotID = b.ID
										rb.activeChat = ch.ID
										bumpSig(rb.rev)
									})
								}
								return err
							}, nil)
						})
					})

					// Nested Chats & Workers
					ui.Column().Key("rb-ch-list-"+b.ID).Style(s.Width(s.Fill), s.Padding(2, 0, 6, 14), s.Gap(2)).Children(func() {
						for ci, chItem := range b.Chats {
							ch := chItem
							isHome := ci == 0
							chActive := rb.viewKind == botViewChat && rb.activeBotID == b.ID && rb.activeChat == ch.ID
							chBtn := ui.ButtonBase().Key("rb-ch-"+b.ID+"-"+ch.ID).Group().Label(ch.Title).Style(
								s.Width(s.Fill), s.Padding(5, 8), s.Radius(8), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
							).OnClick(func() {
								rb.viewKind = botViewChat
								rb.activeBotID = b.ID
								rb.activeChat = ch.ID
								bumpSig(rb.rev)
							})
							if chActive {
								chBtn.Style(s.Background(pal.SurfaceActive))
							} else {
								chBtn.Style(s.Hover(s.Background(pal.SurfaceHover)))
							}
							chBtn.Children(func() {
								components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.botChatOriginLabel(ch.Origin))
								ui.Text(a.botChatTitleLabel(ch.Title)).Style(s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
								if !isHome {
									delBtn := ui.ButtonBase().Key("rb-ch-del-"+b.ID+"-"+ch.ID).Label(a.t("bots.deleteChat")).Style(
										s.Width(20), s.Height(20), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
										s.Hover(s.Background(pal.DangerBg)),
									).OnClick(func() {
										r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
											return h.DeleteBotChat(ctx, b.ID, ch.ID)
										}, func() {
											if rb.activeBotID == b.ID && rb.activeChat == ch.ID && len(b.Chats) > 0 {
												rb.activeChat = b.Chats[0].ID
											}
											a.showToast(a.t("bots.toastChatDeleted"))
										})
									})
									if !chActive {
										delBtn.Style(s.Opacity(0), s.GroupHover(s.Opacity(1)))
									}
									delBtn.Children(func() { ui.Icon(icons.closeX).Style(s.FontSize(11), s.TextColor(pal.TextMuted)) })
								}
							})

							for _, wkItem := range b.Workers {
								if wkItem.ChatID != ch.ID {
									continue
								}
								wk := wkItem
								wkActive := rb.viewKind == botViewWorker && rb.activeBotID == b.ID && rb.activeWkID == wk.ID
								wkBtn := ui.ButtonBase().Key("rb-wk-"+b.ID+"-"+wk.ID).Label(wk.Branch).Style(
									s.Width(s.Fill), s.Padding(4, 8, 4, 18), s.Radius(7), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
								).OnClick(func() {
									rb.viewKind = botViewWorker
									rb.activeBotID = b.ID
									rb.activeWkID = wk.ID
									r.loadRemoteBotDiff(b.ID, wk.ID)
									bumpSig(rb.rev)
								})
								if wkActive {
									wkBtn.Style(s.Background(pal.SurfaceActive))
								} else {
									wkBtn.Style(s.Hover(s.Background(pal.SurfaceHover)))
								}
								wkBtn.Children(func() {
									wkDot := pal.Success
									if wk.Status == "running" {
										wkDot = pal.Link
									}
									ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(wkDot), s.NoShrink(true))
									ui.Text(wk.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
								})
							}
						}
					})
				}
			})
		})

		// Footer status strip
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
				dot := pal.Success
				if !r.online && (!rb.loaded || rb.unsupported) {
					dot = pal.Warning
				}
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(dot), s.NoShrink(true))
				ui.Text(r.hostLabel()).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
			components.GhostButton(pal, a.t("hosts.title"), nil, pal.TextSecondary, false).Key("rb-switch-host").OnClick(func() {
				a.SettingsSection = settingsSecRemote
				a.OpenSettings()
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteBotTranscript(pal components.Palette, rb *remoteBotsState, scrollKey string, msgsFn func() []bots.BotMessage, botForRow func() *bots.Bot) {
	a := r.app
	scrollSt := rb.scrollState(scrollKey)
	ui.Box().Key("rb-scroll-wrap-"+scrollKey).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		// Memoize the row ID list with slices.Equal so streaming chunks that mutate
		// an existing row never mark the virtual list stale and wipe measured heights
		// (which would cause upward wheel scrolls to snap back to the bottom).
		idsMemo := ui.NewMemoFunc(func() []string {
			rb.rev.Get()
			msgs := msgsFn()
			ids := make([]string, len(msgs))
			for i, m := range msgs {
				ids[i] = m.ID
			}
			return ids
		}, slices.Equal)
		list := ui.List(idsMemo.Get, func(id string) string { return id }, func(msgID string, _ ui.ListRow) {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
					r.renderRemoteBotMessageRow(pal, rb, msgID, func() (*bots.Bot, bots.BotMessage, bool) {
						b := botForRow()
						for _, m := range msgsFn() {
							if m.ID == msgID {
								return b, m, true
							}
						}
						return b, bots.BotMessage{}, false
					})
				})
			})
		}).RowStyle(s.Width(s.Fill)).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(18, 24, 24, 24), s.Gap(14)).EstimatedRowHeight(96)
		list.FollowEnd().Key("rb-scroll-" + scrollKey).TrackScroll(scrollSt)
		if ui.Untrack(func() bool { return scrollSt.Y() < scrollSt.MaxY() }) {
			list.HoldPlace()
		}
		rb.transcriptHold = list.HoldPlace
		ui.OnCleanup(func() {
			rb.transcriptHold = nil
		})
		ui.Effect(func() {
			rb.rev.Get()
			if rb.forceScroll[scrollKey] {
				scrollSt.ScrollTo(0, math.MaxFloat32)
				list.ScrollToEnd()
				delete(rb.forceScroll, scrollKey)
			}
		})
	})
	_ = a
}

type remoteBotSpeakerSnapshot struct {
	show     bool
	botID    string
	name     string
	avatar   string
	provider string
}

type remoteBotBodySnapshot struct {
	locale     string
	bodyText   string
	tailText   string
	streaming  bool
	failed     bool
	workerRef  string
	workerStat string
}

// renderRemoteBotMessageRow keeps remote assistant message containers and their
// worklog toggle ButtonBase stably mounted across rb.rev streaming updates so
// hovering the worklog label never flickers while a remote bot is working.
func (r *remoteWorkspace) renderRemoteBotMessageRow(pal components.Palette, rb *remoteBotsState, msgID string, lookup func() (*bots.Bot, bots.BotMessage, bool)) {
	a := r.app
	kindMemo := ui.NewMemo(func() string {
		rb.rev.Get()
		_, m, ok := lookup()
		if !ok {
			return "__missing"
		}
		switch m.Kind {
		case bots.MessageKindContextReset, "origin", "blocked", "user":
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
			ui.Dynamic(func() {
				rb.rev.Get()
				b, m, ok := lookup()
				if !ok {
					return
				}
				r.renderRemoteBotMessage(pal, rb, b, m)
			})
			return
		}

		// Keep rb-amsg container and worklog toggle outside per-delta body rebuilds.
		ui.Column().Key("rb-amsg-"+msgID).Group().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.DynamicOn(func() remoteBotSpeakerSnapshot {
				rb.rev.Get()
				_, m, ok := lookup()
				if !ok || rb.viewKind != botViewGroup || m.BotID == "" {
					return remoteBotSpeakerSnapshot{}
				}
				sb := rb.botByID(m.BotID)
				if sb == nil {
					return remoteBotSpeakerSnapshot{}
				}
				return remoteBotSpeakerSnapshot{
					show:     true,
					botID:    sb.ID,
					name:     sb.Name,
					avatar:   sb.Avatar,
					provider: sb.Provider,
				}
			}, func(sp remoteBotSpeakerSnapshot) {
				if !sp.show {
					return
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					a.renderBotAvatar(pal, sp.avatar, 20, nil)
					ui.Text(sp.name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					components.Badge(pal.SurfaceMuted, pal.TextMuted, sp.provider)
				})
			})

			ui.DynamicOn(func() botTriggerSnapshot {
				rb.rev.Get()
				_, m, ok := lookup()
				if !ok {
					return botTriggerSnapshot{}
				}
				triggerKind, triggerLabel, _ := m.ResolveTrigger(m.Text)
				return botTriggerSnapshot{
					locale:       a.sig.locale.Get(),
					triggerKind:  triggerKind,
					triggerLabel: triggerLabel,
					createdAt:    m.CreatedAt.UnixNano(),
				}
			}, func(ts botTriggerSnapshot) {
				_, m, ok := lookup()
				if !ok {
					return
				}
				a.renderBotTriggerHeader(pal, "rb", m, ts.triggerKind, ts.triggerLabel)
			})

			a.renderBotWorkStatusReactive(pal, msgID, func() { rb.rev.Get() }, func() (bots.BotMessage, bool) {
				_, m, ok := lookup()
				return m, ok
			})

			// Keep remote worklog disclosures isolated from local bots state and mounted
			// outside per-delta body rebuilds so hover highlights stay stable.
			a.renderBotTimelineGroupsReactive(pal, msgID, func() { rb.rev.Get() }, func() (bots.BotMessage, string, string, string, bool) {
				_, m, ok := lookup()
				if !ok {
					return bots.BotMessage{}, "", "", "", false
				}
				_, _, bodyText := m.ResolveTrigger(m.Text)
				return m, m.Text, bodyText, "", true
			}, func(groupKey string, isFirst bool) bool {
				return isBotWorklogGroupExpanded(rb.expandedWorklog, msgID, groupKey, isFirst)
			}, func(groupKey string, isFirst bool) {
				if rb.expandedWorklog == nil {
					rb.expandedWorklog = map[string]bool{}
				}
				toggleBotWorklogGroupExpanded(rb.expandedWorklog, msgID, groupKey, isFirst)
				if rb.transcriptHold != nil {
					rb.transcriptHold()
				}
				bumpSig(rb.rev)
			}, func(prose, _ string) {
				// Remote Markdown must never resolve host paths or bare #N references
				// against the local filesystem or hidden local workspace.
				markdown.View(prose, a.remoteMarkdownOptions()).Style(s.FontWeight(components.WeightRegular))
			})

			ui.DynamicOn(func() remoteBotBodySnapshot {
				rb.rev.Get()
				b, m, ok := lookup()
				if !ok {
					return remoteBotBodySnapshot{}
				}
				_, _, bodyText := m.ResolveTrigger(m.Text)
				tl := buildBotTimeline(m, m.Text, bodyText)
				snap := remoteBotBodySnapshot{
					locale:    a.sig.locale.Get(),
					bodyText:  bodyText,
					tailText:  tl.tail,
					streaming: m.Streaming,
					failed:    m.Failed,
					workerRef: m.WorkerRef,
				}
				if b != nil && m.WorkerRef != "" {
					for _, wk := range b.Workers {
						if wk.ID == m.WorkerRef {
							snap.workerStat = wk.RepoName + ":" + wk.Branch
							break
						}
					}
				}
				return snap
			}, func(snap remoteBotBodySnapshot) {
				b, m, ok := lookup()
				if !ok {
					return
				}
				r.renderRemoteBotAssistantTail(pal, rb, b, m, snap.bodyText, snap.tailText)
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteBotAssistantTail(pal components.Palette, rb *remoteBotsState, b *bots.Bot, m bots.BotMessage, fullBodyText, tailText string) {
	a := r.app
	if strings.TrimSpace(tailText) != "" {
		if m.Failed {
			ui.Text(tailText).Selectable().Style(s.FontSize(13), s.TextColor(pal.Danger))
		} else {
			// Remote Markdown must never resolve host paths or bare #N references
			// against the local filesystem or hidden local workspace.
			markdown.View(tailText, a.remoteMarkdownOptions()).Style(s.FontWeight(components.WeightRegular))
		}
	}
	if !m.Streaming && strings.TrimSpace(fullBodyText) != "" {
		a.renderBotMessageCopyAction(pal, "rb-a-"+m.ID, fullBodyText, false)
	}
	if b != nil && m.WorkerRef != "" {
		for _, wk := range b.Workers {
			if wk.ID == m.WorkerRef {
				w := wk
				components.Card(pal).Style(s.Padding(10, 14)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1)).Children(func() {
							ui.Icon(icons.branch).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
							ui.Text(w.RepoName+" · "+w.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11.5), s.TextColor(pal.Text), s.SingleLine(true))
						})
						components.SecondaryButton(pal, a.t("bots.stepIn"), nil).Key("rb-wk-step-" + m.ID).OnClick(func() {
							rb.viewKind = botViewWorker
							rb.activeBotID = b.ID
							rb.activeWkID = w.ID
							r.loadRemoteBotDiff(b.ID, w.ID)
							bumpSig(rb.rev)
						})
					})
				})
				break
			}
		}
	}
}

func (r *remoteWorkspace) renderRemoteBotMessage(pal components.Palette, rb *remoteBotsState, b *bots.Bot, m bots.BotMessage) {
	a := r.app
	switch m.Kind {
	case bots.MessageKindContextReset:
		a.renderBotContextResetDivider(pal, "rb-", m)
	case "origin":
		components.Inset(pal).Key("rb-orig-" + m.ID).Style(s.Padding(8, 12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					components.Badge(pal.Surface, pal.Text, m.Channel)
					ui.Text(fmt.Sprintf("%s · %s", m.Sender, m.AuthStatus)).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
				})
			})
		})
	case "blocked":
		ui.Row().Key("rb-blk-"+m.ID).Style(
			s.Width(s.Fill), s.Padding(10, 14), s.Radius(14), s.Background(pal.DangerBg),
			s.BorderWidth(1), s.BorderColor(pal.Danger), s.Gap(8), s.Align(s.Start),
		).Children(func() {
			ui.Icon(icons.shield).Style(s.FontSize(14), s.TextColor(pal.Danger), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Text(a.t("bots.blockedTitle")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Danger))
				if !m.CanApproveSender() {
					ui.Text(m.Text).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
					return
				}
				ui.Text(a.botConnectorName(m.ConnectorKind)+" · "+m.SenderID).Selectable().Style(s.FontSize(12), s.TextColor(pal.Text))
				if b != nil {
					if _, ok := bots.CheckSender(b, string(m.ConnectorKind), m.SenderID, m.Sender); ok {
						ui.Text(a.t("bots.senderAllowed")).Style(s.FontSize(12), s.TextColor(pal.Success))
					} else {
						msg := m
						botID := b.ID
						ui.Row().Style(s.Padding(4, 0, 0, 0)).Children(func() {
							components.SecondaryButton(pal, a.t("bots.allowSender"), nil).Key("rb-allow-" + botID + "-" + msg.ID).OnClick(func() {
								r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
									return h.AllowBlockedBotSender(ctx, botID, remote.BotAllowBlockedInput{
										MessageID: msg.ID,
										Channel:   string(msg.ConnectorKind),
										SenderID:  msg.SenderID,
										Label:     msg.Sender,
									})
								}, nil)
							})
						})
					}
				}
			})
		})
	case "user":
		ui.Column().Key("rb-umsg-"+m.ID).Group().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(3)).Children(func() {
			if m.Sender != "" {
				ui.Text(a.botSenderLabel(m.Sender)).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			}
			ui.Box().Style(
				s.MaxWidth(s.Percent(82)), s.Padding(10, 14), s.Radius(18),
				s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
			).Children(func() {
				ui.Text(m.Text).Selectable().Style(s.FontSize(13), s.TextColor(pal.Text))
			})
			a.renderBotMessageCopyAction(pal, "rb-u-"+m.ID, m.Text, true)
		})
	default:
		ui.Column().Key("rb-amsg-"+m.ID).Group().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			if rb.viewKind == botViewGroup && m.BotID != "" {
				if sb := rb.botByID(m.BotID); sb != nil {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						a.renderBotAvatar(pal, sb.Avatar, 20, nil)
						ui.Text(sb.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						components.Badge(pal.SurfaceMuted, pal.TextMuted, sb.Provider)
					})
				}
			}
			if rb.expandedWorklog == nil {
				rb.expandedWorklog = map[string]bool{}
			}
			triggerKind, triggerLabel, bodyText := m.ResolveTrigger(m.Text)
			a.renderBotTriggerHeader(pal, "rb", m, triggerKind, triggerLabel)
			// Keep remote worklog disclosure isolated from local bots state and bump
			// rb.rev so this remote transcript row re-renders on click.
			tailText := a.renderBotTimelineStatic(pal, m, m.Text, bodyText, "", rb.expandedWorklog, func() {
				if rb.transcriptHold != nil {
					rb.transcriptHold()
				}
				bumpSig(rb.rev)
			}, func(prose string) {
				markdown.View(prose, a.remoteMarkdownOptions()).Style(s.FontWeight(components.WeightRegular))
			})
			r.renderRemoteBotAssistantTail(pal, rb, b, m, bodyText, tailText)
		})
	}
}

func (r *remoteWorkspace) renderRemoteBotChatStage(pal components.Palette, rb *remoteBotsState, botID, chatID string) {
	a := r.app
	scrollKey := "chat:" + botID + ":" + chatID
	lookup := func() (*bots.Bot, *bots.BotChat) {
		b := rb.botByID(botID)
		if b == nil {
			return nil, nil
		}
		for i := range b.Chats {
			if b.Chats[i].ID == chatID {
				return b, &b.Chats[i]
			}
		}
		if len(b.Chats) > 0 {
			return b, &b.Chats[0]
		}
		return b, nil
	}

	ui.Dynamic(func() {
		rb.rev.Get()
		b, ch := lookup()
		if b == nil {
			return
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(44), s.Padding(0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1), s.Overflow(s.Clip)).Children(func() {
				a.renderBotAvatar(pal, b.Avatar, 24, nil)
				ui.Text(b.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.NoShrink(true))
				if ch != nil {
					components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.botChatTitleLabel(ch.Title))
				}
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				components.Badge(pal.SurfaceMuted, pal.TextSecondary, b.Provider)
				var hdrPermBtn ui.Element
				hdrPermBtn = ui.ButtonBase().Key("rb-hdr-perm").Label(a.botPermissionLabel(b.PermissionMode)).Style(
					s.Padding(3, 8), s.Radius(components.RadiusPill), s.Background(pal.WarningBg),
					s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
				).OnClick(func() {
					if rb.permPickBotID == b.ID {
						rb.permPickBotID = ""
					} else {
						rb.permPickBotID = b.ID
						rb.permPickAnchor = hdrPermBtn.Bounds()
					}
					bumpSig(rb.rev)
				})
				hdrPermBtn.Children(func() {
					ui.Text(a.botPermissionLabel(b.PermissionMode)).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Warning), s.SingleLine(true))
					ui.Icon(icons.chevronD).Style(s.FontSize(10), s.TextColor(pal.Warning), s.NoShrink(true))
				})
				components.IconButton(pal, a.t("bots.resetContext"), icons.refresh, false).Key("rb-reset-ctx").Tooltip(a.t("bots.resetContext")).OnClick(func() {
					if ch == nil {
						return
					}
					rb.forceScroll[scrollKey] = true
					r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
						return h.ResetBotChat(ctx, b.ID, ch.ID)
					}, func() { a.showToast(a.t("bots.toastContextReset")) })
				})
			})
		})

		curChatID := chatID
		if ch != nil {
			curChatID = ch.ID
		}
		var dismissedAt time.Time
		if rb.distillDismissed != nil {
			dismissedAt = rb.distillDismissed[b.ID]
		}
		a.renderBotDistillChatStrip(pal, "rb-", b, curChatID, rb.snap.DistillStatus[b.ID], dismissedAt, func() {
			rb.inspectorOpen = true
			rb.inspectorTab.Set(botInspMemory)
			rb.memoryFileTab.Set(botMemMemory)
			bumpSig(rb.rev)
		}, func(ts time.Time) {
			if rb.distillDismissed == nil {
				rb.distillDismissed = map[string]time.Time{}
			}
			rb.distillDismissed[b.ID] = ts
			bumpSig(rb.rev)
		})
	})

	r.renderRemoteBotTranscript(pal, rb, scrollKey, func() []bots.BotMessage {
		_, ch := lookup()
		if ch == nil {
			return nil
		}
		return ch.Messages
	}, func() *bots.Bot {
		b, _ := lookup()
		return b
	})

	sendMsg := func() {
		txt := strings.TrimSpace(rb.composerDraft.Peek())
		if txt == "" {
			return
		}
		rb.composerDraft.Set("")
		rb.forceScroll[scrollKey] = true
		r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
			return h.SendBotChatMessage(ctx, botID, chatID, txt)
		}, nil)
	}

	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
			components.ComposerSurface(pal).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					b, _ := lookup()
					name := ""
					if b != nil {
						name = b.Name
					}
					area := ui.TextAreaBase(rb.composerDraft)
					area.Placeholder(a.tf("bots.composerPlaceholder", map[string]any{"name": name})).
						Lines(2, 5).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key != ui.KeyEnter {
								return false
							}
							if k.Mods == ui.Cmd {
								st0, st1 := area.TextSelection()
								area.ReplaceText(st0, st1, "\n")
								return true
							}
							if k.Mods != 0 {
								return false
							}
							sendMsg()
							return true
						}).
						Key("rb-composer-input").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))

					ui.Dynamic(func() {
						rb.rev.Get()
						runKey := "chat:" + botID + ":" + chatID
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								components.IconButton(pal, a.t("bots.quickWorker"), icons.branch, false).Key("rb-quick-wk").Tooltip(a.t("bots.quickWorker")).OnClick(func() {
									cur := strings.TrimSpace(rb.composerDraft.Peek())
									if cur == "" {
										rb.composerDraft.Set("/worker ")
										return
									}
									rb.composerDraft.Set("")
									r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
										_, err := h.DispatchBotWorker(ctx, botID, remote.BotWorkerInput{ChatID: chatID, Prompt: cur})
										return err
									}, nil)
								})
								ui.Text(a.tf("bots.remote.runningOn", map[string]any{"host": r.hostLabel()})).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
							})
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								if rb.isRunActive(runKey) {
									components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).Key("rb-composer-stop").OnClick(func() {
										r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
											return h.CancelBotChat(ctx, botID, chatID)
										}, nil)
									})
								} else {
									components.Keycap(pal, "↵", false)
									components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("rb-composer-send").OnClick(sendMsg)
								}
							})
						})
					})
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteBotWorkerStage(pal components.Palette, rb *remoteBotsState, botID, workerID string) {
	a := r.app
	scrollKey := "wk:" + workerID
	lookup := func() (*bots.Bot, *bots.BotWorker) {
		b := rb.botByID(botID)
		if b == nil {
			return nil, nil
		}
		for i := range b.Workers {
			if b.Workers[i].ID == workerID {
				return b, &b.Workers[i]
			}
		}
		return b, nil
	}

	ui.Dynamic(func() {
		rb.rev.Get()
		_, wk := lookup()
		if wk == nil {
			return
		}
		ui.Row().Style(
			s.Width(s.Fill), s.Height(44), s.Padding(0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Icon(icons.branch).Style(s.FontSize(14), s.TextColor(pal.TextSecondary))
				ui.Text(wk.RepoName+" · "+wk.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.TextColor(pal.Text))
			})
			components.SecondaryButton(pal, a.t("bots.insp.diff"), icons.fileDiff).Key("rb-wk-open-diff").OnClick(func() {
				rb.inspectorOpen = true
				rb.inspectorTab.Set(botInspDiff)
				r.loadRemoteBotDiff(botID, workerID)
				bumpSig(rb.rev)
			})
		})
	})

	r.renderRemoteBotTranscript(pal, rb, scrollKey, func() []bots.BotMessage {
		_, wk := lookup()
		if wk == nil {
			return nil
		}
		return wk.Messages
	}, func() *bots.Bot {
		b, _ := lookup()
		return b
	})

	sendStepIn := func() {
		txt := strings.TrimSpace(rb.composerDraft.Peek())
		if txt == "" {
			return
		}
		rb.composerDraft.Set("")
		rb.forceScroll[scrollKey] = true
		r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
			return h.SendBotWorkerMessage(ctx, botID, workerID, txt)
		}, nil)
	}
	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
			components.ComposerSurface(pal).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					ui.TextAreaBase(rb.composerDraft).Placeholder(a.t("bots.workerPlaceholder")).Lines(2, 4).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter && k.Mods == 0 {
								sendStepIn()
								return true
							}
							return false
						}).
						Key("rb-wk-input").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(6)).Children(func() {
						if rb.isRunActive("wk:" + workerID) {
							components.PrimaryButton(pal, a.t("chat.stop"), icons.stopSquare).Key("rb-wk-stop").OnClick(func() {
								r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
									return h.CancelBotWorker(ctx, botID, workerID)
								}, nil)
							})
						} else {
							components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("rb-wk-send").OnClick(sendStepIn)
						}
					})
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteBotGroupStage(pal components.Palette, rb *remoteBotsState, groupID string) {
	a := r.app
	scrollKey := "grp:" + groupID
	r.renderRemoteBotTranscript(pal, rb, scrollKey, func() []bots.BotMessage {
		g := rb.groupByID(groupID)
		if g == nil {
			return nil
		}
		return g.Messages
	}, func() *bots.Bot { return nil })

	sendGrp := func() {
		txt := strings.TrimSpace(rb.composerDraft.Peek())
		if txt == "" {
			return
		}
		rb.composerDraft.Set("")
		rb.forceScroll[scrollKey] = true
		r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
			return h.SendBotGroupMessage(ctx, groupID, txt)
		}, nil)
	}
	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 20, 16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
			components.ComposerSurface(pal).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 10, 14), s.Gap(8)).Children(func() {
					ui.TextAreaBase(rb.composerDraft).Placeholder(a.t("bots.groupPlaceholder")).Lines(2, 4).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter && k.Mods == 0 {
								sendGrp()
								return true
							}
							return false
						}).
						Key("rb-grp-input").
						Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted))
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
						components.PrimaryButton(pal, a.t("chat.send"), icons.send).Key("rb-grp-send").OnClick(sendGrp)
					})
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteBotInspector(pal components.Palette, rb *remoteBotsState, b *bots.Bot) {
	a := r.app
	botID := b.ID
	inspScroll := rb.scrollState("insp:" + botID)
	ui.Watch(rb.inspectorTab.Get, func(tab, prev int) {
		if tab != prev {
			inspScroll.ScrollTo(0, 0)
		}
	})

	ui.Column().Key("rb-insp-"+botID).Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(pal.Background), s.BorderWidth(0, 0, 0, 1), s.BorderColor(pal.BorderSubtle),
	).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(8, 12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(func() string {
				rb.rev.Get()
				needs := 0
				if cur := rb.botByID(botID); cur != nil {
					needs = botNeedsCount(cur)
				}
				return fmt.Sprintf("%s:%d", a.sig.locale.Get(), needs)
			}, func(_ string) {
				needs := 0
				if cur := rb.botByID(botID); cur != nil {
					needs = botNeedsCount(cur)
				}
				homeLbl := a.t("bots.insp.home")
				if needs > 0 {
					homeLbl = fmt.Sprintf("%s %d", homeLbl, needs)
				}
				components.Segmented(pal, rb.inspectorTab, true,
					homeLbl, a.t("bots.insp.connectors"), a.t("bots.insp.memory"), a.t("bots.insp.security"), a.t("bots.insp.diff"),
				)
			})
		})
		ui.ScrollView().Key("rb-insp-scroll-"+botID).TrackScroll(inspScroll).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(12)).Children(func() {
				ui.DynamicOn(func() string {
					return fmt.Sprintf("%s:%d", a.sig.locale.Get(), rb.inspectorTab.Get())
				}, func(_ string) {
					if rb.inspectorTab.Peek() == botInspMemory {
						r.renderRemoteInspMemory(pal, rb, botID)
						return
					}
					ui.Dynamic(func() {
						rb.rev.Get()
						cur := rb.botByID(botID)
						if cur == nil {
							return
						}
						switch rb.inspectorTab.Peek() {
						case botInspHome:
							r.renderRemoteInspHome(pal, rb, cur)
						case botInspConnectors:
							r.renderRemoteInspConnectors(pal, rb, cur)
						case botInspSecurity:
							r.renderRemoteInspSecurity(pal, rb, cur)
						default:
							r.renderRemoteInspDiff(pal, rb, cur)
						}
					})
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteInspHome(pal components.Palette, rb *remoteBotsState, b *bots.Bot) {
	a := r.app
	var pending []bots.BotItem
	for _, it := range b.Items {
		if it.Status == bots.ItemNeedsYou && it.Resolved == "" {
			pending = append(pending, it)
		}
	}
	ui.Text(a.tf("bots.insp.needsYou", map[string]any{"count": len(pending)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
	if len(pending) == 0 {
		components.Inset(pal).Style(s.Padding(10, 12)).Children(func() {
			ui.Text(a.t("bots.insp.noNeedsYou")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
	} else {
		for _, itemVal := range pending {
			it := itemVal
			components.Card(pal).Key("rb-item-" + it.ID).Style(s.Padding(10, 12)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text(it.Title).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					if strings.TrimSpace(it.Detail) != "" {
						ui.Text(it.Detail).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
					}
					opts := it.Suggestions
					if len(opts) == 0 {
						opts = []string{"Approve", "Deny"}
					}
					ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
						for oi, optStr := range opts {
							dec := optStr
							if oi == 0 {
								components.PrimaryButton(pal, dec, nil).Key("rb-it-opt-" + it.ID + "-" + dec).OnClick(func() {
									r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
										return h.ResolveBotItem(ctx, b.ID, it.ID, dec)
									}, nil)
								})
							} else {
								components.SecondaryButton(pal, dec, nil).Key("rb-it-opt-" + it.ID + "-" + dec).OnClick(func() {
									r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
										return h.ResolveBotItem(ctx, b.ID, it.ID, dec)
									}, nil)
								})
							}
						}
					})
				})
			})
		}
	}

	var draft *ui.Signal[string]
	if rb.viewKind == botViewChat {
		draft = rb.composerDraft
	}
	a.renderBotGoals(pal, b, rb.snap.Goals[b.ID], rb.snap.Bots, &rb.goals, draft, func() { bumpSig(rb.rev) }, func(change bots.GoalChange, ok func()) {
		r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error { return h.ChangeBotGoal(ctx, b.ID, change) }, ok)
	})
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.tf("bots.insp.automations", map[string]any{"count": len(b.Automations)})).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		components.GhostButton(pal, "+ "+a.t("bots.new"), nil, pal.TextSecondary, false).Key("rb-auto-new").OnClick(func() {
			rb.autoTitle.Set("")
			rb.autoPrompt.Set("")
			rb.autoSilentWhenOK.Set(false)
			rb.autoOpen.Set(true)
			bumpSig(rb.rev)
		})
	})
	for _, auItem := range b.Automations {
		au := auItem
		enSig := ui.NewSignal(au.Enabled)
		components.Card(pal).Key("rb-au-" + au.ID).Style(s.Padding(9, 12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(au.Title).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					meta := au.Schedule
					if au.SilentWhenOK {
						meta += " · " + a.t("bots.auto.silentBadge")
					}
					ui.Text(meta).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
					components.GhostButton(pal, a.t("bots.insp.runNow"), nil, pal.TextSecondary, false).Key("rb-au-run-" + au.ID).OnClick(func() {
						r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
							return h.RunBotAutomation(ctx, b.ID, au.ID)
						}, func() { a.showToast(a.tf("bots.toastRunNow", map[string]any{"title": au.Title})) })
					})
					components.Switch(pal, "rb-au-sw-"+au.ID, enSig, au.Title, func(bool) {
						r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
							_, err := h.ToggleBotAutomation(ctx, b.ID, au.ID)
							return err
						}, nil)
					})
					components.IconButton(pal, a.t("bots.auto.deleteBtn"), icons.trash, false).Key("rb-au-del-" + au.ID).OnClick(func() {
						r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
							return h.DeleteBotAutomation(ctx, b.ID, au.ID)
						}, nil)
					})
				})
			})
		})
	}
}

func (r *remoteWorkspace) renderRemoteInspConnectors(pal components.Palette, rb *remoteBotsState, b *bots.Bot) {
	a := r.app
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.t("bots.insp.connectors")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		components.SecondaryButton(pal, a.t("bots.add"), icons.plus).Key("rb-add-conn").OnClick(func() {
			rb.connKind = bots.ConnectorMCP
			rb.connEditID = ""
			rb.connMode.Set(0)
			rb.connURL.Set("")
			rb.connCmd.Set("")
			rb.connArgs.Set("")
			rb.connToken.Set("")
			rb.connName.Set("")
			rb.connOpen.Set(true)
			bumpSig(rb.rev)
		})
	})
	if len(b.Connectors) == 0 {
		components.Inset(pal).Style(s.Padding(10, 12)).Children(func() {
			ui.Text(a.t("bots.insp.noConnectors")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		return
	}
	for _, cItem := range b.Connectors {
		cn := cItem
		cKey := cn.Key()
		dispName := cn.DisplayName(a.botConnectorName(cn.Kind))
		components.Card(pal).Key("rb-cn-" + cKey).Style(s.Padding(9, 12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
						renderBotAppIcon(pal, cn.Kind, 28)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(dispName).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
							if strings.TrimSpace(cn.Target) != "" {
								ui.Text(cn.Target).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
							}
						})
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
						if cn.Kind == bots.ConnectorMCP {
							components.IconButton(pal, a.t("bots.apps.edit")+" "+dispName, icons.edit, false).Key("rb-cn-edit-" + cKey).Tooltip(a.t("bots.apps.edit")).OnClick(func() {
								rb.connKind = cn.Kind
								rb.connEditID = cn.ID
								rb.connName.Set(cn.Settings["name"])
								rb.connToken.Set("")
								if strings.EqualFold(strings.TrimSpace(cn.Settings["transport"]), "stdio") || strings.TrimSpace(cn.Settings["command"]) != "" {
									rb.connMode.Set(1)
									rb.connCmd.Set(cn.Settings["command"])
									rb.connArgs.Set(cn.Settings["args"])
									rb.connURL.Set("")
								} else {
									rb.connMode.Set(0)
									rb.connURL.Set(cn.Settings["url"])
									rb.connCmd.Set("")
									rb.connArgs.Set("")
								}
								rb.connOpen.Set(true)
								bumpSig(rb.rev)
							})
						}
						components.GhostButton(pal, a.t("bots.apps.disconnect"), icons.trash, pal.Danger, false).Key("rb-cn-rm-" + cKey).OnClick(func() {
							r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
								return h.RemoveBotConnectorByID(ctx, b.ID, cn.Kind, cn.ID)
							}, nil)
						})
					})
				})
				if state := remoteConnectorState(rb.snap.ConnectorStatus, b, cn); state != "" {
					bg, fg := pal.SurfaceMuted, pal.TextMuted
					switch state {
					case "connected":
						bg, fg = pal.SuccessBg, pal.Success
					case "missingSecret", "missingAppID", "failed", "retrying":
						bg, fg = pal.WarningBg, pal.Warning
					}
					ui.Row().Key("rb-cn-st-" + b.ID + "-" + cKey).Style(s.Align(s.Center)).Children(func() {
						components.Badge(bg, fg, a.t("bots.connection."+state))
					})
				}
			})
		})
	}
}

func remoteConnectorState(statuses map[string]string, b *bots.Bot, c bots.ConnectorConfig) string {
	if b == nil {
		return ""
	}
	state := statuses[b.ID+":"+string(c.Kind)]
	switch state {
	case "connected", "connecting", "offline", "paused", "retrying", "failed", "missingSecret", "missingAppID":
		return state
	default:
		return ""
	}
}

func (r *remoteWorkspace) renderRemoteInspMemory(pal components.Palette, rb *remoteBotsState, botID string) {
	a := r.app
	components.CompactSegmented(pal, rb.memoryFileTab, "SOUL", "MEMORY", "HEARTBEAT")
	ui.DynamicOn(rb.memoryFileTab.Get, func(tab int) {
		switch tab {
		case botMemSoul, botMemHeartbeat:
			heartbeat := tab == botMemHeartbeat
			key, name, draft := "rb-soul-", "SOUL.md", rb.soulDraft
			storedFn := func() string {
				rb.rev.Get()
				if cur := rb.botByID(botID); cur != nil {
					return cur.Soul
				}
				return ""
			}
			if heartbeat {
				key, name, draft = "rb-hb-", "HEARTBEAT.md", rb.hbDraft
				storedFn = func() string {
					rb.rev.Get()
					if cur := rb.botByID(botID); cur != nil {
						return cur.Heartbeat
					}
					return ""
				}
			}
			a.renderBotReactiveFile(pal, key+botID, name, draft, storedFn, func(value string, done func()) {
				patch := remote.BotPatchInput{Soul: &value}
				if heartbeat {
					patch = remote.BotPatchInput{Heartbeat: &value}
				}
				r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
					_, err := h.PatchBot(ctx, botID, patch)
					return err
				}, done)
			})
		case botMemMemory:
			entriesMemo := ui.NewMemoFunc(func() []bots.MemoryEntry {
				rb.rev.Get()
				if cur := rb.botByID(botID); cur != nil {
					return cur.Memories
				}
				return nil
			}, slices.Equal)
			ui.Dynamic(func() {
				a.renderBotMemories(pal, &rb.memory, botID, entriesMemo.Get(), func(change memoryChange, done func(error)) {
					ctx, h := r.ctx, r.host
					go func() {
						var err error
						switch {
						case change.forget:
							err = h.ForgetBotMemory(ctx, botID, change.ID)
						case change.ID != "":
							err = h.UpdateBotMemory(ctx, botID, change.ID, change.Fact)
						default:
							_, err = h.AddBotMemory(ctx, botID, change.Fact)
						}
						r.post(ctx, func() {
							done(err)
							if err == nil {
								r.refreshBots()
							}
						})
					}()
				})
			})
		}
	})

	ui.Dynamic(func() {
		rb.rev.Get()
		b := rb.botByID(botID)
		if b == nil {
			return
		}
		autoSig := ui.NewSignal(b.AutoMemory)
		tidySig := ui.NewSignal(b.TidyUp)
		lookSig := ui.NewSignal(b.LookAround)
		toggleUpkeep := func(key string) {
			k := key
			r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
				_, err := h.PatchBot(ctx, botID, remote.BotPatchInput{ToggleUpkeep: &k})
				return err
			}, nil)
		}
		components.Card(pal).Style(s.Padding(4, 12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				components.SettingRow(pal, a.t("bots.autoMemoryTitle"), a.t("bots.autoMemoryDesc"), func() {
					components.Switch(pal, "rb-sw-am-"+b.ID, autoSig, a.t("bots.autoMemoryTitle"), func(bool) { toggleUpkeep("auto_memory") })
				})
				a.renderBotDistillSettingsAndStatus(pal, "rb-", b, rb.snap.DistillStatus[b.ID], func(prov, model string) {
					dp, dm := prov, model
					r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
						_, err := h.PatchBot(ctx, botID, remote.BotPatchInput{
							DistillProvider: &dp,
							DistillModel:    &dm,
						})
						return err
					}, nil)
				})
				components.SettingRow(pal, a.t("bots.tidyUpTitle"), a.t("bots.tidyUpDesc"), func() {
					components.Switch(pal, "rb-sw-td-"+b.ID, tidySig, a.t("bots.tidyUpTitle"), func(bool) { toggleUpkeep("tidy_up") })
				})
				components.SettingRow(pal, a.t("bots.lookAroundTitle"), a.t("bots.lookAroundDesc"), func() {
					components.Switch(pal, "rb-sw-lk-"+b.ID, lookSig, a.t("bots.lookAroundTitle"), func(bool) { toggleUpkeep("look_around") })
				})
			})
		})

		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			if rb.tidyBusy {
				ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
				ui.Text(a.t("bots.tidyingUp")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
			} else {
				components.SecondaryButton(pal, a.t("bots.runTidyUp"), nil).Key("rb-run-tidy").OnClick(func() {
					rb.tidyBusy = true
					bumpSig(rb.rev)
					r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
						res, err := h.TidyUpBotMemory(ctx, botID)
						r.post(ctx, func() {
							rb.tidyBusy = false
							if err == nil {
								if res.UsedLLM {
									a.showToast(a.tf("bots.toastTidySemantic", map[string]any{"before": res.BeforeCount, "after": res.AfterCount}))
								} else {
									a.showToast(a.tf("bots.toastTidyDone", map[string]any{"count": res.Removed}))
								}
							}
							bumpSig(rb.rev)
						})
						return err
					}, nil)
				})
			}
			components.GhostButton(pal, a.t("bots.undoTidyUp"), nil, pal.TextSecondary, false).Key("rb-undo-tidy").OnClick(func() {
				r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
					return h.UndoBotMemoryTidyUp(ctx, botID)
				}, func() { a.showToast(a.t("bots.toastUndoDone")) })
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteInspSecurity(pal components.Palette, rb *remoteBotsState, b *bots.Bot) {
	a := r.app
	components.Card(pal).Style(s.Padding(10, 12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Text(a.t("bots.permissionMode")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
			var permBtn ui.Element
			isDanger := strings.EqualFold(b.PermissionMode, "Full Access")
			fg := pal.Text
			if isDanger {
				fg = pal.Danger
			}
			permBtn = ui.ButtonBase().Key("rb-sec-perm-dd").Label(a.botPermissionLabel(b.PermissionMode)).Style(
				s.Padding(5, 10), s.Radius(8), s.BorderWidth(1), s.BorderColor(pal.Border),
				s.Background(pal.Surface), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)), components.HoverTransition,
			).OnClick(func() {
				if rb.permPickBotID == b.ID {
					rb.permPickBotID = ""
				} else {
					rb.permPickBotID = b.ID
					rb.permPickAnchor = permBtn.Bounds()
				}
				bumpSig(rb.rev)
			})
			permBtn.Children(func() {
				ui.Icon(icons.shield).Style(s.FontSize(12), s.TextColor(fg), s.NoShrink(true))
				ui.Text(a.botPermissionLabel(b.PermissionMode)).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
				ui.Icon(icons.chevronD).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
			})
		})
	})

	// Who can ask + Keep only me
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(a.t("bots.insp.whoCanAsk")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
		components.GhostButton(pal, a.t("bots.keepOnlyMe"), nil, pal.Danger, false).Key("rb-btn-keep-only-me").OnClick(func() {
			r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
				_, err := h.KeepOnlyBotOwner(ctx, b.ID)
				return err
			}, func() { a.showToast(a.t("bots.toastKeepOnlyMe")) })
		})
	})
	components.Card(pal).Style(s.Padding(10, 12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			for i, u := range b.WhoCanAsk {
				ui.Row().Key(fmt.Sprintf("rb-who-%d-%s-%s", i, u.Channel, u.ID)).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					label := a.botSenderLabel(u.Name)
					if strings.TrimSpace(u.Source) != "" {
						label += " · " + u.Source
					}
					ui.Text(label).Style(s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
					if strings.EqualFold(u.Role, "owner") {
						components.Badge(pal.SuccessBg, pal.Success, a.botRoleLabel(u.Role))
					} else {
						components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.botRoleLabel(u.Role))
					}
				})
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				components.TextField(pal, "rb-who-add-input", rb.newUserDraft, a.t("bots.addCallerPlaceholder")).Style(s.Grow(1))
				components.SecondaryButton(pal, a.t("bots.add"), nil).Key("rb-who-add-btn").OnClick(func() {
					name := strings.TrimSpace(rb.newUserDraft.Peek())
					if name == "" {
						return
					}
					rb.newUserDraft.Set("")
					r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
						return h.AddBotAllowedUser(ctx, b.ID, bots.AllowedUser{Name: name, Role: "Member", Source: "Channels"})
					}, nil)
				})
			})
			components.Inset(pal).Style(s.Padding(8, 10)).Children(func() {
				ui.Text(a.t("bots.whoCanAskHint")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
			})
		})
	})

	ui.Row().Style(s.Gap(8)).Children(func() {
		lbl, icon := a.t("bots.pauseTitle"), icons.pause
		if b.Paused {
			lbl, icon = a.t("bots.resume"), icons.resume
		}
		components.SecondaryButton(pal, lbl, icon).Key("rb-sec-pause").OnClick(func() {
			r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
				_, err := h.ToggleBotPause(ctx, b.ID)
				return err
			}, nil)
		})
		components.GhostButton(pal, a.t("bots.deleteBot"), icons.trash, pal.Danger, false).Key("rb-sec-delete").OnClick(func() {
			r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
				return h.DeleteBot(ctx, b.ID)
			}, func() {
				rb.activeBotID = ""
				bumpSig(rb.rev)
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteInspDiff(pal components.Palette, rb *remoteBotsState, b *bots.Bot) {
	a := r.app
	wkID := rb.activeWkID
	if wkID == "" && len(b.Workers) > 0 {
		wkID = b.Workers[0].ID
	}
	if wkID == "" {
		components.Inset(pal).Style(s.Padding(12)).Children(func() {
			ui.Text(a.t("bots.diff.clean")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		return
	}
	if rb.diffWorkerID != wkID && !rb.diffLoading {
		// Pass notifyNow=false so we never mutate rb.rev synchronously during render.
		r.loadRemoteBotDiffAsync(b.ID, wkID, false)
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
		components.Segmented(pal, rb.diffLayout, false, a.t("diff.unified"), a.t("diff.split"))
		components.IconButton(pal, a.t("bots.diff.refresh"), icons.refresh, false).Key("rb-diff-refresh").OnClick(func() {
			r.loadRemoteBotDiff(b.ID, wkID)
		})
	})
	if rb.diffLoading {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			ui.Text(a.t("status.running")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		return
	}
	if len(rb.diffFiles) == 0 {
		components.Inset(pal).Style(s.Padding(12)).Children(func() {
			ui.Text(a.t("bots.diff.clean")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Children(func() {
		for idx, f := range rb.diffFiles {
			i := idx
			df := f
			sel := rb.diffSelected == i
			btn := ui.ButtonBase().Key(fmt.Sprintf("rb-df-%d", i)).Label(df.Path).Style(
				s.Padding(4, 8), s.Radius(7), s.BorderWidth(1), s.Cursor(s.CursorPointer),
			).OnClick(func() {
				rb.diffSelected = i
				bumpSig(rb.rev)
			})
			fg := pal.TextSecondary
			if sel {
				btn.Style(s.Background(pal.PrimaryBg), s.BorderColor(pal.PrimaryBg))
				fg = pal.PrimaryText
			} else {
				btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border))
			}
			btn.Children(func() {
				ui.Text(df.Path).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.TextColor(fg))
			})
		}
	})
	selFile := rb.diffFiles[rb.diffSelected]
	if selFile != nil && selFile.PanelDiff != nil {
		wantLayout := editor.DiffUnified
		if rb.diffLayout.Get() == 1 {
			wantLayout = editor.DiffSplit
		}
		prev := selFile.PanelDiff
		next := &editor.DiffState{
			Old:             prev.Old,
			New:             prev.New,
			Layout:          wantLayout,
			Inline:          prev.Inline,
			Indicators:      prev.Indicators,
			LineSelection:   prev.LineSelection,
			Wrap:            prev.Wrap,
			ExpandUnchanged: prev.ExpandUnchanged,
			Font:            prev.Font,
		}
		next.Font.Family = pal.EffectiveMonoFont()
		selFile.PanelDiff = next
		components.Card(pal).Key("rb-diffview-"+selFile.Path).Style(s.Width(s.Fill), s.Height(360), s.Overflow(s.Clip)).Children(func() {
			editor.DiffView(next).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	}
}

func (r *remoteWorkspace) renderRemotePermPopover(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	ui.Dynamic(func() {
		rb.rev.Get()
		if rb.permPickBotID == "" {
			return
		}
		b := rb.botByID(rb.permPickBotID)
		if b == nil {
			return
		}
		dismiss := func() {
			rb.permPickBotID = ""
			bumpSig(rb.rev)
		}
		prov := agent.ParseProvider(b.Provider)
		workerID := ""
		if rb.viewKind == botViewWorker {
			workerID = rb.activeWkID
		}
		modes := rb.snap.Modes[remote.BotModeKey(b.ID, workerID, prov)]
		choices, curMode := a.botPermChoices(prov, b.PermissionMode, modes)
		a.renderBotPermissionMenu(pal, rb.permPickAnchor, choices, curMode, dismiss, func(opt botPermChoice) {
			dismiss()
			r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
				_, err := h.PatchBot(ctx, b.ID, remote.BotPatchInput{PermissionMode: &opt.canonical})
				return err
			}, nil)
		})
	})
}

func (r *remoteWorkspace) renderRemoteCreateBotModal(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	components.Modal(pal, rb.createOpen, 500, "", func() {
		ui.Dynamic(func() {
			rb.rev.Get()
			closeCreate := func() {
				rb.createAvatarPick = false
				rb.createProvPick = false
				rb.createRepoPick = false
				rb.createOpen.Set(false)
			}
			submitCreate := func() {
				r.syncRemoteBotCreateProvider()
				_, agentsKnown := r.remoteBotSelectableAgents()
				if strings.TrimSpace(rb.createProv) == "" {
					if !agentsKnown {
						a.showToast(a.t("hosts.connecting"))
					} else {
						a.showToast(a.t("hosts.noAgent"))
					}
					return
				}
				name := strings.TrimSpace(rb.createName.Peek())
				if name == "" {
					name = a.t("bots.defaultBotName")
				}
				var allowed []string
				for _, rn := range rb.snap.Repos {
					if rb.createLinkedRepos[rn] {
						allowed = append(allowed, rn)
					}
				}
				in := bots.CreateBotInput{
					Name:         name,
					Avatar:       rb.createAvatar,
					Purpose:      strings.TrimSpace(rb.createPurpose.Peek()),
					Provider:     rb.createProv,
					AllowedRepos: allowed,
					WelcomeText:  a.tf("bots.welcomeMessage", map[string]any{"name": name}),
					OwnerName:    "Owner",
				}
				r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
					created, err := h.CreateBot(ctx, in)
					if err == nil && created != nil {
						r.post(ctx, func() {
							rb.activeBotID = created.ID
							if len(created.Chats) > 0 {
								rb.activeChat = created.Chats[0].ID
							}
							rb.viewKind = botViewChat
							closeCreate()
							a.showToast(a.tf("bots.toastCreated", map[string]any{"name": created.Name}))
						})
					}
					return err
				}, nil)
			}

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(a.t("bots.modal.createTitle")).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("rb-cr-x").OnClick(closeCreate)
			})

			components.ModalFields(func() {
				// Hero row: 64x64 avatar with pencil badge (opens floating popover) + borderless Name input
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16), s.Padding(4, 0, 2, 0)).Children(func() {
					var avWrap ui.Element
					toggleAv := func() {
						rb.createAvatarPick = !rb.createAvatarPick
						if rb.createAvatarPick {
							rb.createAvatarAnchor = avWrap.Bounds()
							rb.createProvPick = false
							rb.createRepoPick = false
						}
						bumpSig(rb.rev)
					}
					avWrap = ui.Box().Style(s.Width(68), s.Height(68), s.NoShrink(true)).Children(func() {
						ui.ButtonBase().Key("rb-cr-av-btn").Label(a.t("bots.modal.changeAvatar")).Style(
							s.Width(64), s.Height(64), s.Cursor(s.CursorPointer), components.PressScale(0.96),
						).OnClick(toggleAv).Children(func() {
							a.renderBotAvatar(pal, rb.createAvatar, 64, nil)
						})
						ui.ButtonBase().Key("rb-cr-av-edit").Label(a.t("bots.modal.changeAvatar")).Style(
							s.Position(s.Absolute), s.Right(0), s.Bottom(0),
							s.Width(24), s.Height(24), s.Radius(components.RadiusPill),
							s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border),
							s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
						).OnClick(toggleAv).Children(func() {
							ui.Icon(icons.edit).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						})
					})
					ui.TextInputBase(rb.createName).
						Placeholder(a.t("bots.modal.namePlaceholder")).
						OnSubmit(submitCreate).
						Key("rb-cr-name").
						Style(
							s.Grow(1), s.MinWidth(0), s.FontSize(20), s.FontWeight(components.WeightMedium),
							s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted),
							s.Padding(6, 2),
						)
				})

				a.renderBotPrompt(pal, "rb-cr-purpose", rb.createPurpose, "bots.modal.purposeLabel", "bots.modal.purposePlaceholder")

				// Two-column Host badge & Agent dropdown
				ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
						ui.Text(a.t("bots.modal.hostLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						ui.Row().Style(
							s.Width(s.Fill), s.Height(36), s.Padding(0, 11), s.Radius(10),
							s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
							s.Align(s.Center), s.Gap(7),
						).Children(func() {
							ui.Icon(icons.globe).Style(s.FontSize(13), s.TextColor(pal.Success), s.NoShrink(true))
							ui.Text(r.hostLabel()).Style(s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true))
						})
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
						ui.Text(a.t("bots.modal.agentLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						r.syncRemoteBotCreateProvider()
						agents, agentsKnown := r.remoteBotSelectableAgents()
						provLabel := ""
						if rb.createProv != "" {
							provLabel = providerDisplayName(Provider(rb.createProv))
							for _, ag := range agents {
								if string(ag.Provider) == rb.createProv && ag.Name != "" {
									provLabel = ag.Name
									break
								}
							}
						} else if !agentsKnown {
							provLabel = a.t("hosts.connecting")
						} else {
							provLabel = a.t("cli.noAvailableAgent")
						}
						var pvBtn ui.Element
						pvBtn = ui.ButtonBase().Key("rb-cr-pv-dd").Label(provLabel).Style(
							s.Width(s.Fill), s.Height(36), s.Padding(0, 11), s.Radius(10),
							s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border),
							s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Cursor(s.CursorPointer),
							s.Hover(s.BorderColor(pal.BorderStrong)), components.HoverTransition,
						).OnClick(func() {
							rb.createProvPick = !rb.createProvPick
							if rb.createProvPick {
								rb.createProvAnchor = pvBtn.Bounds()
								rb.createAvatarPick = false
								rb.createRepoPick = false
							}
							bumpSig(rb.rev)
						})
						pvBtn.Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
								textColor := pal.Text
								if rb.createProv == "" && !agentsKnown {
									ui.Spinner().Style(s.FontSize(13), s.TextColor(pal.TextMuted))
									textColor = pal.TextMuted
								} else if rb.createProv == "" {
									ui.Icon(icons.bot).Style(s.FontSize(13), s.TextColor(pal.TextMuted), s.NoShrink(true))
									textColor = pal.TextMuted
								} else {
									renderProviderIcon(Provider(rb.createProv), 15, pal)
								}
								ui.Text(provLabel).Style(s.FontSize(12), s.TextColor(textColor), s.SingleLine(true))
							})
							ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
						})
					})
				})

				// "+ Link to project" pill + linked remote repo chips (opens floating popover)
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
					for _, rn := range rb.snap.Repos {
						repoName := rn
						if !rb.createLinkedRepos[repoName] {
							continue
						}
						components.RemovableChip(pal, "rb-unlink-"+repoName, botProjectLabel(repoName), icons.closeX).Tooltip(repoName).OnClick(func() {
							delete(rb.createLinkedRepos, repoName)
							bumpSig(rb.rev)
						})
					}
					var linkBtn ui.Element
					linkBtn = ui.ButtonBase().Key("rb-cr-link-repo").Label(a.t("bots.modal.linkProject")).Style(
						s.Padding(5, 11), s.Radius(components.RadiusPill), s.BorderWidth(1),
						s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), components.HoverTransition,
					).OnClick(func() {
						rb.createRepoPick = !rb.createRepoPick
						if rb.createRepoPick {
							rb.createRepoAnchor = linkBtn.Bounds()
							rb.createAvatarPick = false
							rb.createProvPick = false
						}
						bumpSig(rb.rev)
					})
					if rb.createRepoPick {
						linkBtn.Style(s.Background(pal.SurfaceActive), s.BorderColor(pal.BorderStrong))
					} else {
						linkBtn.Style(s.Background(pal.Background), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)))
					}
					linkBtn.Children(func() {
						ui.Icon(icons.plus).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						ui.Text(a.t("bots.modal.linkProject")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					})
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
				components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("rb-cr-cancel").OnClick(closeCreate)
				components.PrimaryButton(pal, a.t("bots.modal.createBtn"), icons.check).Key("rb-cr-submit").OnClick(submitCreate)
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteCreateAvatarPopover(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	ui.Dynamic(func() {
		rb.rev.Get()
		if !rb.createOpen.Get() || !rb.createAvatarPick {
			return
		}
		dismiss := func() {
			rb.createAvatarPick = false
			bumpSig(rb.rev)
		}
		const (
			cardW float32 = 280
			estH  float32 = 128
			gap   float32 = 6
			pad   float32 = 12
		)
		winBounds := a.currentWinBounds()
		anchor := rb.createAvatarAnchor
		rawX, rawY := anchor.X, anchor.Y+anchor.H+gap
		if anchor.W <= 0 {
			rawX = (winBounds.W - cardW) / 2
			rawY = winBounds.H / 3
		}
		px, py := components.ClampPosition(rawX, rawY, cardW, estH, pad, winBounds)

		ui.Overlay(func() {
			layer := ui.Box().Key("rb-cr-av-pop-layer").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismiss).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(120))
			layer.Children(func() {
				components.MenuBackdrop("rb-cr-av-pop-backdrop", 120, dismiss).Label("Dismiss remote avatar picker")
				card := components.MenuCard(pal, "rb-cr-av-pop-card", px, py, cardW, 121)
				card.Style(s.Padding(8)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(6, s.Fr(1))), s.Gap(6)).Children(func() {
						for _, m := range botMascots {
							mc := m
							sel := rb.createAvatar == mc.ID
							tile := ui.ButtonBase().Key("rb-cr-av-"+mc.ID).Label(mc.ID).Style(
								s.Padding(2), s.Radius(10), s.BorderWidth(2), s.Cursor(s.CursorPointer), s.Align(s.Center), s.Justify(s.Center),
							).OnClick(func() {
								rb.createAvatar = mc.ID
								rb.createAvatarPick = false
								bumpSig(rb.rev)
							})
							if sel {
								tile.Style(s.BorderColor(pal.Text))
							} else {
								tile.Style(s.BorderColor(s.Transparent))
							}
							tile.Children(func() { a.renderBotAvatar(pal, mc.ID, 34, nil) })
						}
					})
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteCreateProvPopover(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	ui.Dynamic(func() {
		rb.rev.Get()
		if !rb.createOpen.Get() || !rb.createProvPick {
			return
		}
		dismiss := func() {
			rb.createProvPick = false
			bumpSig(rb.rev)
		}
		agents, agentsKnown := r.remoteBotSelectableAgents()
		const (
			cardW float32 = 220
			gap   float32 = 6
			pad   float32 = 12
		)
		estH := float32(max(min(len(agents), 6), 1)*36 + 16)
		winBounds := a.currentWinBounds()
		anchor := rb.createProvAnchor
		rawX, rawY := anchor.X, anchor.Y+anchor.H+gap
		if anchor.W <= 0 {
			rawX = (winBounds.W - cardW) / 2
			rawY = winBounds.H / 2
		}
		px, py := components.ClampPosition(rawX, rawY, cardW, estH, pad, winBounds)

		ui.Overlay(func() {
			layer := ui.Box().Key("rb-cr-pv-pop-layer").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismiss).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(120))
			layer.Children(func() {
				components.MenuBackdrop("rb-cr-pv-pop-backdrop", 120, dismiss).Label("Dismiss remote agent picker")
				card := components.MenuCard(pal, "rb-cr-pv-pop-card", px, py, cardW, 121)
				card.Style(s.Padding(6), s.Gap(2)).Children(func() {
					if !agentsKnown {
						ui.Row().Style(s.Width(s.Fill), s.Padding(8, 6), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextMuted))
							ui.Text(a.t("hosts.connecting")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
						return
					}
					if len(agents) == 0 {
						ui.Box().Style(s.Width(s.Fill), s.Padding(8, 6)).Children(func() {
							ui.Text(a.t("hosts.noAgent")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
						return
					}
					ui.ScrollView().Key("rb-cr-pv-scroll").Style(s.Width(s.Fill), s.MaxHeight(220)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							for _, ag := range agents {
								pv := string(ag.Provider)
								sel := rb.createProv == pv
								row := ui.ButtonBase().Key("rb-cr-pv-"+pv).Label(ag.Name).Style(
									s.Width(s.Fill), s.Padding(7, 9), s.Radius(8),
									s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
									s.Cursor(s.CursorPointer), components.HoverTransition,
								).OnClick(func() {
									rb.createProv = pv
									rb.createProvPick = false
									bumpSig(rb.rev)
								})
								if sel {
									row.Style(s.Background(pal.SurfaceActive))
								} else {
									row.Style(s.Background(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
								}
								row.Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
										renderProviderIcon(ag.Provider, 15, pal)
										ui.Text(ag.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
									})
									if sel {
										ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
									}
								})
							}
						})
					})
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteCreateRepoPopover(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	ui.Dynamic(func() {
		rb.rev.Get()
		if !rb.createOpen.Get() || !rb.createRepoPick {
			return
		}
		dismiss := func() {
			rb.createRepoPick = false
			bumpSig(rb.rev)
		}
		const (
			cardW float32 = 260
			gap   float32 = 6
			pad   float32 = 12
		)
		estH := float32(max(len(rb.snap.Repos), 1)*38 + 20)
		if estH > 220 {
			estH = 220
		}
		winBounds := a.currentWinBounds()
		anchor := rb.createRepoAnchor
		rawX, rawY := anchor.X, anchor.Y+anchor.H+gap
		if anchor.W <= 0 {
			rawX = (winBounds.W - cardW) / 2
			rawY = winBounds.H / 2
		}
		px, py := components.ClampPosition(rawX, rawY, cardW, estH, pad, winBounds)

		ui.Overlay(func() {
			layer := ui.Box().Key("rb-cr-repo-pop-layer").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismiss).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(120))
			layer.Children(func() {
				components.MenuBackdrop("rb-cr-repo-pop-backdrop", 120, dismiss).Label("Dismiss remote project picker")
				card := components.MenuCard(pal, "rb-cr-repo-pop-card", px, py, cardW, 121)
				card.Style(s.Padding(6), s.Gap(2)).Children(func() {
					if len(rb.snap.Repos) == 0 {
						ui.Box().Style(s.Width(s.Fill), s.Padding(8, 6)).Children(func() {
							ui.Text(a.t("bots.modal.noReposToLink")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
						return
					}
					ui.ScrollView().Key("rb-cr-repo-scroll").Style(s.Width(s.Fill), s.MaxHeight(196)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							for _, rn := range rb.snap.Repos {
								repoName := rn
								sel := rb.createLinkedRepos[repoName]
								row := ui.ButtonBase().Key("rb-cr-repo-opt-"+repoName).Label("@"+repoName).Tooltip(repoName).Style(
									s.Width(s.Fill), s.Padding(7, 9), s.Radius(8),
									s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
									s.Cursor(s.CursorPointer), components.HoverTransition,
								).OnClick(func() {
									if rb.createLinkedRepos[repoName] {
										delete(rb.createLinkedRepos, repoName)
									} else {
										rb.createLinkedRepos[repoName] = true
									}
									bumpSig(rb.rev)
								})
								if sel {
									row.Style(s.Background(pal.SurfaceActive))
								} else {
									row.Style(s.Background(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
								}
								row.Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
										ui.Icon(icons.folder).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
										ui.Text(botProjectLabel(repoName)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
									})
									if sel {
										ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
									}
								})
							}
						})
					})
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteAutomationModal(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	components.Modal(pal, rb.autoOpen, 500, "", func() {
		ui.Dynamic(func() {
			rb.rev.Get()
			b := rb.botByID(rb.activeBotID)
			if b == nil {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(a.t("bots.auto.createTitle")).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("rb-au-x").OnClick(func() { rb.autoOpen.Set(false) })
			})
			components.ModalFields(func() {
				components.TextField(pal, "rb-au-title", rb.autoTitle, a.t("bots.auto.titlePlaceholder"))
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, m := range []struct{ id, key string }{
						{"weekdays", "bots.auto.modeWeekdays"},
						{"daily", "bots.auto.modeDaily"},
						{"hourly", "bots.auto.modeHourly"},
						{"once", "bots.auto.modeOnce"},
						{"event", "bots.auto.modeEvent"},
						{"cron", "bots.auto.modeCron"},
					} {
						md := m
						sel := rb.autoMode == md.id
						btn := ui.ButtonBase().Key("rb-au-md-"+md.id).Label(a.t(md.key)).Style(
							s.Padding(5, 10), s.Radius(components.RadiusPill), s.Cursor(s.CursorPointer),
						).OnClick(func() {
							rb.autoMode = md.id
							bumpSig(rb.rev)
						})
						fg := pal.TextSecondary
						if sel {
							btn.Style(s.Background(pal.PrimaryBg))
							fg = pal.PrimaryText
						} else {
							btn.Style(s.Background(pal.SurfaceMuted))
						}
						btn.Children(func() { ui.Text(a.t(md.key)).Style(s.FontSize(12), s.TextColor(fg)) })
					}
				})
				switch rb.autoMode {
				case "once":
					components.TextField(pal, "rb-au-once", rb.autoOnceBy, "+30m")
				case "cron":
					components.TextField(pal, "rb-au-cron", rb.autoCron, "0 9 * * 1-5")
				case "event":
					components.TextField(pal, "rb-au-evf", rb.autoEventFilter, "owner/repo")
				default:
					components.TextField(pal, "rb-au-time", rb.autoTime, "09:00")
				}
				a.renderBotPrompt(pal, "rb-au-prompt", rb.autoPrompt, "bots.auto.promptLabel", "bots.auto.promptPlaceholder")
				a.renderAutoSilentToggle(pal, "rb-au-silent", rb.autoSilentWhenOK)
			})

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
				components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("rb-au-cancel").OnClick(func() { rb.autoOpen.Set(false) })
				components.PrimaryButton(pal, a.t("bots.auto.saveBtn"), icons.check).Key("rb-au-save").OnClick(func() {
					title := strings.TrimSpace(rb.autoTitle.Peek())
					prompt := strings.TrimSpace(rb.autoPrompt.Peek())
					if title == "" {
						title = truncateRunes(prompt, 40)
					}
					if title == "" {
						return
					}
					if prompt == "" {
						prompt = title
					}
					au := bots.Automation{Title: title, Prompt: prompt, Precheck: strings.TrimSpace(rb.autoPrecheck.Peek()), SilentWhenOK: rb.autoSilentWhenOK.Peek(), Enabled: true}
					switch rb.autoMode {
					case "event":
						src, lbl, _ := bots.NormalizeEventSource(rb.autoEventSource)
						au.Trigger = "Event"
						au.EventSource = src
						au.EventFilter = strings.TrimSpace(rb.autoEventFilter.Peek())
						au.Schedule = lbl
					case "once":
						tAt, err := bots.ParseOneShotTime(rb.autoOnceBy.Peek(), time.Now())
						if err != nil {
							a.showToast(err.Error())
							return
						}
						au.Trigger = "Once"
						au.Once = true
						au.RunAt = tAt
						au.Schedule = "Once · " + tAt.Local().Format("2006-01-02 15:04")
					default:
						trig := rb.autoMode
						if trig == "cron" {
							trig = strings.TrimSpace(rb.autoCron.Peek())
						}
						cronExpr, lbl, err := bots.ParseSchedulePreset(trig, rb.autoTime.Peek(), 1)
						if err != nil {
							a.showToast(err.Error())
							return
						}
						au.Trigger = "Schedule"
						au.CronExpr = cronExpr
						au.Schedule = lbl
					}
					r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
						_, err := h.AddBotAutomation(ctx, b.ID, au)
						return err
					}, func() {
						rb.autoOpen.Set(false)
						a.showToast(a.tf("bots.auto.toastSaved", map[string]any{"title": au.Title}))
					})
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteCreateGroupModal(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	components.Modal(pal, rb.groupOpen, 440, "", func() {
		ui.Dynamic(func() {
			rb.rev.Get()
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(a.t("bots.modal.createGroupTitle")).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("rb-grp-x").OnClick(func() { rb.groupOpen.Set(false) })
			})
			components.TextField(pal, "rb-grp-name", rb.groupName, a.t("bots.modal.groupNamePlaceholder"))
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, bItem := range rb.snap.Bots {
					b := bItem
					sel := rb.groupMembers[b.ID]
					btn := ui.ButtonBase().Key("rb-grp-m-"+b.ID).Label(b.Name).Style(
						s.Padding(5, 10), s.Radius(components.RadiusPill), s.BorderWidth(1), s.Cursor(s.CursorPointer),
					).OnClick(func() {
						rb.groupMembers[b.ID] = !rb.groupMembers[b.ID]
						bumpSig(rb.rev)
					})
					fg := pal.TextSecondary
					if sel {
						btn.Style(s.Background(pal.PrimaryBg), s.BorderColor(pal.PrimaryBg))
						fg = pal.PrimaryText
					} else {
						btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border))
					}
					btn.Children(func() { ui.Text(b.Name).Style(s.FontSize(12), s.TextColor(fg)) })
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
				components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("rb-grp-cancel").OnClick(func() { rb.groupOpen.Set(false) })
				components.PrimaryButton(pal, a.t("bots.modal.createGroupBtn"), icons.check).Key("rb-grp-submit").OnClick(func() {
					var ids []string
					for _, b := range rb.snap.Bots {
						if rb.groupMembers[b.ID] {
							ids = append(ids, b.ID)
						}
					}
					name := strings.TrimSpace(rb.groupName.Peek())
					if name == "" || len(ids) == 0 {
						return
					}
					r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
						g, err := h.CreateBotGroup(ctx, remote.BotGroupInput{Name: name, MemberBotIDs: ids})
						if err == nil {
							r.post(ctx, func() {
								rb.groupOpen.Set(false)
								rb.viewKind = botViewGroup
								rb.activeGrpID = g.ID
							})
						}
						return err
					}, nil)
				})
			})
		})
	})
}

func (r *remoteWorkspace) renderRemoteConnectorModal(pal components.Palette, rb *remoteBotsState) {
	a := r.app
	components.Modal(pal, rb.connOpen, 480, "", func() {
		ui.Dynamic(func() {
			rb.rev.Get()
			b := rb.botByID(rb.activeBotID)
			if b == nil {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(a.tf("bots.apps.title", map[string]any{"name": b.Name})).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("rb-cn-x").OnClick(func() {
					rb.connEditID = ""
					rb.connOpen.Set(false)
				})
			})
			for _, m := range bots.ConnectorCatalog() {
				if m.Kind == bots.ConnectorMCP && m.SetupURL != "" {
					a.renderConnectorSetupLink(pal, "rb-cn-setup", m.SetupURL)
					break
				}
			}
			components.Segmented(pal, rb.connMode, false, a.t("bots.apps.mcpHTTP"), a.t("bots.apps.mcpStdio"))
			components.TextField(pal, "rb-cn-name", rb.connName, a.t("bots.apps.customNamePlaceholder"))
			if rb.connMode.Get() == 1 {
				components.TextField(pal, "rb-cn-cmd", rb.connCmd, "npx / uvx / /usr/local/bin/mcp")
				components.TextField(pal, "rb-cn-args", rb.connArgs, "-y @modelcontextprotocol/server-filesystem /path")
				components.TextField(pal, "rb-cn-env", rb.connToken, "API_KEY=... (Keychain)")
			} else {
				components.TextField(pal, "rb-cn-url", rb.connURL, "https://mcp.example.com/mcp")
				components.TextField(pal, "rb-cn-tok", rb.connToken, "Bearer token / API key (Keychain)")
			}
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
				components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("rb-cn-cancel").OnClick(func() {
					rb.connEditID = ""
					rb.connOpen.Set(false)
				})
				components.PrimaryButton(pal, a.t("bots.apps.connectSave"), icons.check).Key("rb-cn-save").OnClick(func() {
					settings := map[string]string{}
					nm := strings.TrimSpace(rb.connName.Peek())
					if nm != "" {
						settings["name"] = nm
					}
					target := ""
					if rb.connMode.Peek() == 1 {
						settings["transport"] = "stdio"
						settings["command"] = strings.TrimSpace(rb.connCmd.Peek())
						settings["args"] = strings.TrimSpace(rb.connArgs.Peek())
						target = settings["command"]
					} else {
						settings["url"] = strings.TrimSpace(rb.connURL.Peek())
						target = settings["url"]
					}
					editID := rb.connEditID
					toastName := a.botConnectorName(bots.ConnectorMCP)
					if nm != "" {
						toastName = nm
					}
					r.runRemoteBotAction(func(ctx context.Context, h remote.Host) error {
						return h.ConfigureBotConnector(ctx, b.ID, bots.ConnectorConfig{
							ID:       editID,
							Kind:     bots.ConnectorMCP,
							Enabled:  true,
							Target:   target,
							Settings: settings,
						}, rb.connToken.Peek())
					}, func() {
						rb.connEditID = ""
						rb.connOpen.Set(false)
						a.showToast(a.tf("bots.toastConnectorEnabled", map[string]any{"kind": toastName}))
					})
				})
			})
		})
	})
}
