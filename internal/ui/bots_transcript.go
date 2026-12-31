package coveui

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"cove/internal/bots"
	"cove/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type botTriggerSnapshot struct {
	locale       string
	triggerKind  string
	triggerLabel string
	createdAt    int64
}

type botAssistantBodySnapshot struct {
	locale       string
	workdir      string
	bodyText     string
	tailText     string
	streaming    bool
	failed       bool
	questionIDs  string
	workerRef    string
	workerStat   string
	itemRef      string
	itemResolved string
}

func (a *App) snapshotBotAssistantBody(host botHost, b *bots.Bot, m bots.BotMessage, workdir string) botAssistantBodySnapshot {
	st := a.botsStateForHost(host)
	rawText := a.botMessageText(host, m)
	_, _, bodyText := m.ResolveTrigger(rawText)
	tl := buildBotTimeline(m, rawText, bodyText)
	snap := botAssistantBodySnapshot{
		locale:    a.sig.locale.Get(),
		workdir:   workdir,
		bodyText:  bodyText,
		tailText:  tl.tail,
		streaming: m.Streaming,
		failed:    m.Failed,
		workerRef: m.WorkerRef,
		itemRef:   m.ItemRef,
	}
	if _, ok := host.(botQuestionsHost); ok {
		if q := st.questions[m.ID]; q != nil {
			q.cards = slices.DeleteFunc(q.cards, func(card *QuestionCardState) bool {
				return card.Submitted || card.Skipped || (!card.ReplyAsMessage && !card.Responder.Pending())
			})
			for _, card := range q.cards {
				snap.questionIDs += card.ID + " "
			}
			if len(q.cards) == 0 {
				delete(st.questions, m.ID)
			}
		}
	}
	if b != nil && m.WorkerRef != "" {
		for _, wk := range b.Workers {
			if wk.ID == m.WorkerRef {
				snap.workerStat = fmt.Sprintf("%s:%s:%d:%d", wk.RepoName, wk.Branch, wk.Added, wk.Removed)
				break
			}
		}
	}
	if b != nil && m.ItemRef != "" {
		for _, it := range b.Items {
			if it.ID == m.ItemRef {
				snap.itemResolved = fmt.Sprintf("%s:%s:%s", it.Status, it.Resolved, it.Title)
				break
			}
		}
	}
	return snap
}

func snapshotBotWorklogKey(m bots.BotMessage) string {
	entries := m.ResolvedWorklog()
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Kind == bots.WorklogKindThinking {
			parts = append(parts, fmt.Sprintf("T|%d|%s", entry.TextOffset, entry.Text))
		} else {
			tc := entry.Tool
			parts = append(parts, fmt.Sprintf("C|%d|%s|%s|%s|%s|%s|%s|%s|%v|%v",
				entry.TextOffset, tc.ID, tc.Label, tc.Command, tc.Kind, tc.Action, tc.Target, tc.Summary, tc.Done, tc.Failed))
		}
	}
	return strings.Join(parts, "\x00")
}

type botMsgSnapshot struct {
	id              string
	kind            string
	triggerKind     string
	triggerLabel    string
	createdAt       int64
	sender          string
	channel         string
	authStatus      string
	senderAllowed   bool
	botID           string
	text            string
	thinking        string
	streaming       bool
	failed          bool
	toolsKey        string
	toolCallsKey    string
	worklogKey      string
	durationMS      int64
	worklogExpanded string
	attachmentsKey  string
	connectorKind   bots.ConnectorKind
	offerStatus     string
	offerLive       string
	createBotLive   string
	workerRef       string
	workerStat      string
	itemRef         string
	itemResolved    string
	questionIDs     string
}

func (a *App) snapshotBotMessage(host botHost, b *bots.Bot, m bots.BotMessage) botMsgSnapshot {
	st := a.botsStateForHost(host)
	var tcParts []string
	for _, tc := range m.ToolCalls {
		tcParts = append(tcParts, fmt.Sprintf("%s|%s|%s|%s|%s|%v|%v", tc.ID, tc.Label, tc.Command, tc.Action, tc.Target, tc.Done, tc.Failed))
	}
	snap := botMsgSnapshot{
		id:              m.ID,
		kind:            m.Kind,
		triggerKind:     m.TriggerKind,
		triggerLabel:    m.TriggerLabel,
		createdAt:       m.CreatedAt.UnixNano(),
		sender:          m.Sender,
		channel:         m.Channel,
		authStatus:      m.AuthStatus,
		botID:           m.BotID,
		text:            m.Text,
		thinking:        m.Thinking,
		streaming:       m.Streaming,
		failed:          m.Failed,
		toolsKey:        strings.Join(m.Tools, "\x00"),
		toolCallsKey:    strings.Join(tcParts, "\x00"),
		worklogKey:      snapshotBotWorklogKey(m),
		durationMS:      m.DurationMS,
		worklogExpanded: botExpandedWorklogKey(st.expandedWorklog, m.ID),
		attachmentsKey:  strings.Join(m.Attachments, "\x00"),
		connectorKind:   m.ConnectorKind,
		offerStatus:     m.OfferStatus,
		workerRef:       m.WorkerRef,
		itemRef:         m.ItemRef,
	}
	if _, ok := host.(botQuestionsHost); ok {
		if q := st.questions[m.ID]; q != nil {
			q.cards = slices.DeleteFunc(q.cards, func(card *QuestionCardState) bool {
				return card.Submitted || card.Skipped || (!card.ReplyAsMessage && !card.Responder.Pending())
			})
			for _, card := range q.cards {
				snap.questionIDs += card.ID + " "
			}
			if len(q.cards) == 0 {
				delete(st.questions, m.ID)
			}
		}
	}
	if m.Kind == "blocked" {
		_, snap.senderAllowed = bots.CheckSender(b, string(m.ConnectorKind), m.SenderID, m.Sender)
	}
	if m.Kind == "offer_create_bot" && m.CreateBotOffer != nil {
		snap.createBotLive = fmt.Sprintf("%s:%s:%s:%s", m.OfferStatus, m.CreateBotOffer.Name, m.CreateBotOffer.Provider, m.CreateBotOffer.CreatedBotID)
	}
	if m.Kind == "offer_connect" {
		if _, ok := host.(botInlineOffersHost); ok {
			kind := m.OfferKind()
			isConn := b != nil && host.connectorConnected(b.ID, kind)
			hasShared := false
			if adv, ok := host.(botAdvancedConnectorsHost); ok && kind != "" {
				hasShared = adv.hasReusableConnector(kind)
			}
			isBusy := st.offerBusyMsgID == m.ID
			snap.offerLive = fmt.Sprintf("%v:%v:%v", isConn, hasShared, isBusy)
		}
	}
	if b != nil && m.WorkerRef != "" {
		for _, wk := range b.Workers {
			if wk.ID == m.WorkerRef {
				snap.workerStat = fmt.Sprintf("%s:%s:%d:%d", wk.RepoName, wk.Branch, wk.Added, wk.Removed)
				break
			}
		}
	}
	if b != nil && m.ItemRef != "" {
		for _, it := range b.Items {
			if it.ID == m.ItemRef {
				snap.itemResolved = fmt.Sprintf("%s:%s:%s", it.Status, it.Resolved, it.Title)
				break
			}
		}
	}
	return snap
}

func (a *App) renderBotTranscriptList(pal components.Palette, host botHost, scrollKey string, idsFn func() []string, rowFn func(id string)) {
	st := a.botsStateForHost(host)
	scrollSt := a.botScrollStateForHost(host, scrollKey)
	// Memoize the ID slice with slices.Equal so streaming chunks and background
	// revision ticks that only mutate existing rows do not mark ui.List stale and
	// clear its measured row heights (which otherwise causes upward wheel scrolls
	// inside a tall anchor row to advance anchor downward back to FollowEnd).
	idsMemo := ui.NewMemoFunc(idsFn, slices.Equal)
	wrap := ui.Box().Key("bots-scroll-wrap-"+scrollKey).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	wrap.Children(func() {
		list := ui.List(idsMemo, func(id string) string {
			return id
		}, func(id string, _ ui.ListRow) {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(740)).Children(func() {
					rowFn(id)
				})
			})
		}).RowStyle(s.Width(s.Fill)).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(18, 24, 24, 24), s.Gap(14)).EstimatedRowHeight(96)
		list.FollowEnd().Key("bots-scroll-" + scrollKey).TrackScroll(scrollSt)
		hold := list.HoldPlace
		st.transcriptHold = hold
		ui.OnCleanup(func() {
			st.transcriptHold = nil
		})
		if ui.Untrack(func() bool { return scrollSt.Y() < scrollSt.MaxY() }) {
			list.HoldPlace()
		}
		ui.Effect(func() {
			watchBotHost(host)
			if st.forceScroll[scrollKey] {
				scrollSt.ScrollTo(0, math.MaxFloat32)
				list.ScrollToEnd()
				delete(st.forceScroll, scrollKey)
			}
		})
		ui.Show(func() bool {
			return scrollSt.MaxY() > 40 && scrollSt.Y() < scrollSt.MaxY()-48
		}, func() {
			ui.Row().Key("bots-jump-bottom-wrap-"+scrollKey).PassThrough(true).Style(
				s.Position(s.Absolute),
				s.Bottom(12),
				s.Left(0),
				s.Right(0),
				s.ZIndex(10),
				s.Justify(s.Center),
				s.Align(s.Center),
				s.Padding(0, 12),
			).Children(func() {
				jump := ui.ButtonBase().Key("bots-jump-bottom-"+scrollKey).Style(
					s.Padding(5, 12),
					s.Radius(components.RadiusPill),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.BorderColor(pal.Border),
					s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: 0, Color: pal.ShadowSoft}),
					s.Gap(5),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)),
					components.FloatingPillTransition,
					components.PressScale(0.96),
				).Label(a.t("chat.scrollToBottom"))
				jump.Children(func() {
					ui.Icon(icons.arrowDown).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.NoShrink(true))
					ui.Text(a.t("chat.scrollToBottom")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				})
				jump.OnClick(func() {
					scrollSt.ScrollTo(0, math.MaxFloat32)
					list.ScrollToEnd()
				})
			})
		})
	})
}
