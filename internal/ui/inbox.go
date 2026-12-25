package coveui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"cove/internal/components"
	"cove/internal/remote"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (th *Thread) actionState() string {
	if th.pendingApproval() != nil {
		return "authorize"
	}
	if th.Status == StatusWaiting {
		return "input"
	}
	if m := th.runningMessage; m != nil {
		for _, q := range m.LiveQuestions {
			// Dismissed questions stay in the transcript without a submitted answer.
			if !q.Submitted && (q.engineQuestionID != "" || q.Responder != nil && q.Responder.Pending()) {
				return "input"
			}
		}
	}
	return ""
}

// Only check the full approval history for live requests. An optional
// question can still be answered on the last message after the turn ends.
func (a *App) inboxState(th *Thread) string {
	if th == nil || !a.engineBackedThread(th) {
		return ""
	}
	// A live request changes the turn without rebuilding the sidebar.
	unread := th.watchUnread()
	if th.Status == StatusWaiting || th.runningMessage != nil {
		if action := th.actionState(); action != "" {
			return action
		}
	}
	if th.pendingAsyncQuestions() > 0 {
		return "async"
	}
	if unread {
		return "unread"
	}
	return ""
}

func (a *App) hasInboxItems() bool {
	return a.inboxDotTone() != ""
}

// inboxDotTone distinguishes blocking approvals/questions from passive unread
// chats so the left-rail indicator communicates urgency at a glance.
func (a *App) inboxDotTone() string {
	a.sig.sidebarRev.Get()
	a.sig.botsRev.Get()
	if a.totalBotNeeds() > 0 {
		return "warning"
	}
	tone := ""
	for _, th := range a.threads() {
		state := a.inboxState(th)
		if state == "" {
			continue
		}
		if state == "unread" {
			if tone == "" {
				tone = "unread"
			}
		} else {
			return "warning"
		}
	}
	for _, rw := range a.hosts.sessions {
		if rw == nil || !rw.online {
			continue
		}
		rw.sidebarRev.Get()
		for _, ap := range rw.snapshot.Approvals {
			if ap.Decision == "" {
				return "warning"
			}
		}
		for _, th := range rw.snapshot.Threads {
			if th.Status == "waiting" {
				return "warning"
			}
			if th.Unread && tone == "" {
				tone = "unread"
			}
		}
	}
	return tone
}

type inboxItem struct {
	key, title, subtitle, state string
	updatedAt                   time.Time
	thread                      *Thread
	remoteHost                  remote.Host
	remoteThreadID              string
	remoteProvider              Provider
	botID, botChatID            string
}

// inboxPriority orders blocking gates first (0), non-blocking actionable items
// second (1), and passive unread threads last (2).
func inboxPriority(state string) int {
	switch state {
	case "authorize", "input":
		return 0
	case "unread":
		return 2
	default:
		return 1
	}
}

func compareInboxItems(a, b inboxItem) int {
	if c := cmp.Compare(inboxPriority(a.state), inboxPriority(b.state)); c != 0 {
		return c
	}
	// Keep missing timestamps after known timestamps within the same priority group
	// so untimestamped/legacy items never float above active ones.
	if a.updatedAt.IsZero() != b.updatedAt.IsZero() {
		if a.updatedAt.IsZero() {
			return 1
		}
		return -1
	}
	if c := b.updatedAt.Compare(a.updatedAt); c != 0 {
		return c
	}
	return cmp.Compare(a.key, b.key)
}

func (a *App) inboxItems() []inboxItem {
	a.sig.sidebarRev.Get()
	a.sig.botsRev.Get()
	var items []inboxItem
	if a.bots != nil && a.bots.mgr != nil {
		for _, bi := range a.bots.mgr.NeedsYouItems() {
			state := "input"
			if bi.Kind == "approval" {
				state = "authorize"
			}
			botName := bi.BotID
			chatID := bi.ChatID
			if b := a.bots.mgr.BotByID(bi.BotID); b != nil {
				botName = b.Name
				if chatID == "" && len(b.Chats) > 0 {
					chatID = b.Chats[0].ID
				}
			}
			sub := bi.Origin
			if sub == "" {
				sub = botName
			}
			items = append(items, inboxItem{
				key:       "bot-" + bi.BotID + "-" + bi.ID,
				title:     "#" + strconv.Itoa(bi.Num) + " " + bi.Title,
				subtitle:  joinNotificationParts(botName, sub),
				state:     state,
				updatedAt: bi.UpdatedAt,
				botID:     bi.BotID,
				botChatID: chatID,
			})
		}
	}
	for _, th := range a.threads() {
		state := a.inboxState(th)
		if state == "" {
			continue
		}
		label := providerDisplayName(th.Provider)
		location := a.threadNotificationLocation(th)
		if th.isQuickChat() {
			location = a.t("sidebar.quickChats")
		}
		title := a.threadNotificationTaskTitle(th, label)
		if title == "" {
			title = th.Title
		}
		if title == "" {
			title = label
		}
		items = append(items, inboxItem{
			key: "chat-" + th.ID, title: title, state: state,
			subtitle:  joinNotificationParts(label, location),
			updatedAt: th.activityTime(),
			thread:    th,
		})
	}
	// Include actionable items from all connected remote hosts (unified Inbox).
	for _, rw := range a.hosts.sessions {
		if rw == nil || !rw.online {
			continue
		}
		rw.sidebarRev.Get()
		approvalThreads := map[string]bool{}
		for _, ap := range rw.snapshot.Approvals {
			if ap.Decision == "" {
				approvalThreads[ap.ThreadID] = true
			}
		}
		for _, th := range rw.snapshot.Threads {
			state := ""
			switch {
			case approvalThreads[th.ID]:
				state = "authorize"
			case th.Status == "waiting":
				state = "input"
			case th.Unread:
				state = "unread"
			}
			if state == "" {
				continue
			}
			title := firstNonEmpty(th.Title, th.Branch, th.RepoName, th.Provider)
			sub := joinNotificationParts(rw.host.Name, th.RepoName, th.Branch)
			items = append(items, inboxItem{
				key:            "rchat-" + rw.host.URL + "-" + th.ID,
				title:          title,
				subtitle:       sub,
				state:          state,
				updatedAt:      th.UpdatedAt,
				remoteHost:     rw.host,
				remoteThreadID: th.ID,
				remoteProvider: Provider(th.Provider),
			})
		}
	}
	slices.SortStableFunc(items, compareInboxItems)
	return items
}

const (
	inboxAll = iota
	inboxApprovals
	inboxFollowUp
	inboxUnread
)

var inboxCategories = [...]struct {
	label string
	icon  *ui.SVG
}{
	inboxAll:       {"inbox.all", icons.inbox},
	inboxApprovals: {"inbox.approvals", icons.hand},
	inboxFollowUp:  {"inbox.followUp", icons.refresh},
	inboxUnread:    {"inbox.unread", icons.chatIcon},
}

func (item inboxItem) category() int {
	switch item.state {
	case "authorize":
		return inboxApprovals
	case "unread":
		return inboxUnread
	default:
		return inboxFollowUp
	}
}

func (a *App) renderInbox(p components.Palette) {
	if a.inboxCategory == nil {
		a.inboxCategory = ui.NewSignal(inboxAll)
	}
	if a.inboxQuery == nil {
		a.inboxQuery = ui.NewSignal("")
	}
	selected := a.inboxCategory
	collapsed := a.ensureInboxCollapsed()
	query := a.inboxQuery
	items := ui.NewMemoFunc(a.inboxItems, nil)
	hasItems := func() bool { return len(items.Get()) > 0 }
	counts := ui.NewMemo(func() inboxCounts { return countInboxItems(items.Get()) })
	ui.Watch(hasItems, func(available, _ bool) {
		if !available {
			query.Set("")
		}
	})
	toggle := func() {
		title := a.t("tab.toggleSidebarLabel")
		components.IconButton(p, title, icons.panelLeft, false).Key("inbox-toggle").Tooltip(title).OnClick(func() { collapsed.Set(!collapsed.Peek()) })
	}
	contentHeader := panelContentHeader(p, collapsed)
	renderSidebar := func() {
		ui.Column().Key("inbox-sidebar").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Stage),
			components.SidePanelLeftTransition,
		).Children(func() {
			a.renderSidebarTitleBar(p, "inbox-toggle", func() { collapsed.Set(!collapsed.Peek()) })
			ui.Column().Key("inbox-sidebar-content").Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Background(p.Background), s.Radius(14, 0, 0, 0),
				s.BorderWidth(1, 1, 0, 1), s.BorderColor(p.BorderSubtle),
			).Children(func() {
				ui.Text(a.t("inbox.title")).Style(
					s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading),
					s.TextColor(p.Text), s.SingleLine(true), s.Padding(14, 14, 2, 22), s.NoShrink(true),
				)
				a.renderInboxCategories(p, counts, query)
			})
		})
	}
	renderContent := func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().DragWindow().Style(contentHeader).Children(func() {
				ui.Show(collapsed.Get, func() {
					toggle()
					a.renderNavHistoryButtons(p)
					ui.Icon(icons.inbox).Style(s.FontSize(15), s.TextColor(p.TextSecondary), s.NoShrink(true))
					ui.Text(a.t("inbox.title")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
				})
				ui.Box().Style(s.Grow(1))
			})
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Padding(34, 28, 20, 28)).Children(func() {
				a.renderInboxHeading(p, counts, query)
				ui.Box().Style(s.Height(24))
				ui.Box().Style(s.Width(s.Fill), s.MaxWidth(720)).Children(func() { components.Divider(p) })
				ui.Dynamic(func() {
					a.renderInboxResults(p, items.Get(), query, selected.Get())
				})
			})
		})
	}
	a.renderResizableSidebarLayout(collapsed, renderSidebar, renderContent)
}

func (a *App) renderInboxHeading(p components.Palette, counts *ui.Memo[inboxCounts], query *ui.Signal[string]) {
	ui.Row().Style(s.Width(s.Fill), s.MaxWidth(720), s.Align(s.Center), s.Gap(14), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(48), s.Height(48), s.Radius(14), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(icons.inbox).Style(s.FontSize(24), s.TextColor(p.Text))
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Dynamic(func() {
				current := a.inboxCategory.Get()
				title := a.t(inboxCategories[current].label)
				ui.Text(title).Style(s.FontSize(18), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(p.Text), s.SingleLine(true), s.Width(s.Fill))
				count := counts.Get()[current]
				ui.Text(a.tf("inbox.count", map[string]any{"count": count})).Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.FontFeatures(components.TabularNums))
			})
		})
		ui.Show(func() bool { return counts.Get()[inboxAll] > 0 }, func() {
			ui.Box().Style(s.Width(s.Percent(44)), s.MaxWidth(272)).Children(func() {
				components.SearchInput(p, query, a.t("inbox.search"), icons.search).Key("inbox-search")
			})
		})
	})
}

type inboxCounts [len(inboxCategories)]int

func countInboxItems(items []inboxItem) inboxCounts {
	var counts inboxCounts
	counts[inboxAll] = len(items)
	for _, item := range items {
		counts[item.category()]++
	}
	return counts
}

func (a *App) renderInboxCategories(p components.Palette, counts *ui.Memo[inboxCounts], query *ui.Signal[string]) {
	selected := a.inboxCategory
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.Padding(8, 10, 16, 10), s.Gap(3)).Children(func() {
		for i, category := range inboxCategories {
			if i == inboxUnread {
				ui.Box().Key("inbox-cat-divider").Style(s.Padding(8, 10), s.Width(s.Fill)).Children(func() { components.Divider(p) })
			}
			ui.Box().Key(category.label).Style(s.Width(s.Fill)).Children(func() {
				components.NavItem(p, "inbox", "nav-"+category.label, category.icon, a.t(category.label), func() bool { return selected.Get() == i }).Style(s.Padding(10, 36, 10, 12)).OnClick(func() {
					selected.Set(i)
					query.Set("")
				})
				ui.Row().PassThrough(true).Style(s.Position(s.Absolute), s.Right(12), s.Top(0), s.Bottom(0), s.Align(s.Center), s.ZIndex(2)).Children(func() {
					ui.Dynamic(func() {
						ui.Text(strconv.Itoa(counts.Get()[i])).PassThrough(true).Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.FontFeatures(components.TabularNums))
					})
				})
			})
		}
	})
}

func (a *App) renderInboxResults(p components.Palette, items []inboxItem, query *ui.Signal[string], category int) {
	q := strings.ToLower(strings.TrimSpace(query.Get()))
	var visible []inboxItem
	for _, item := range items {
		if category != inboxAll && item.category() != category {
			continue
		}
		if q != "" {
			haystack := item.title + " " + item.subtitle
			if item.thread != nil {
				haystack += " " + item.thread.Title + " " + item.thread.Branch
			}
			if !strings.Contains(strings.ToLower(haystack), q) {
				continue
			}
		}
		visible = append(visible, item)
	}
	if len(visible) > 0 {
		listItems := visible
		ui.List(func() []inboxItem { return listItems }, func(it inboxItem) string { return it.key }, func(it inboxItem, _ ui.ListRow) {
			a.renderInboxItem(p, it)
		}).EstimatedRowHeight(66).Key("inbox-list-"+strconv.Itoa(category)).Style(s.Width(s.Fill), s.MaxWidth(720), s.Grow(1), s.MinHeight(0))
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Justify(s.Center), s.Align(s.Center), s.Padding(0, 0, 64, 0), s.Gap(10)).Children(func() {
		if q != "" {
			ui.Icon(icons.search).Style(s.FontSize(24), s.TextColor(p.TextMuted))
			ui.Text(a.t("inbox.noResults")).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
			components.SecondaryButton(p, a.t("inbox.clear"), nil).Key("inbox-clear-search").OnClick(func() { query.Set("") })
			return
		}
		ui.Icon(icons.inboxClear).Style(s.TextColor(p.TextMuted), s.FontSize(40))
		if category != inboxAll {
			ui.Text(a.t("inbox.categoryEmpty")).Style(s.FontSize(13), s.TextColor(p.TextSecondary))
			components.SecondaryButton(p, a.t("inbox.showAll"), nil).Key("inbox-show-all").OnClick(func() { a.inboxCategory.Set(inboxAll) })
			return
		}
		ui.Text(a.t("inbox.empty")).Style(s.FontSize(16), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(p.Text))
		ui.Text(a.t("inbox.hint")).Style(s.MaxWidth(440), s.FontSize(13), s.TextColor(p.TextSecondary), s.TextAlign(s.Center))
		ui.Box().Style(s.Padding(8, 0, 0, 0)).Children(func() {
			components.SecondaryButton(p, a.t("inbox.workspace"), icons.chatIcon).Key("inbox-empty-workspace").OnClick(func() { a.setActivePage("") })
		})
	})
}

func (a *App) renderInboxItem(p components.Palette, item inboxItem) {
	row := ui.ButtonBase().Key(item.key).Label(item.title).Tooltip(tooltipText(item.title)).Style(
		s.Width(s.Fill), s.Padding(15, 10), s.Align(s.Center), s.Gap(12), s.Radius(8), s.Cursor(s.CursorPointer),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BorderSubtle), s.Hover(s.Background(p.SurfaceHover)), s.Focused(s.Background(p.SurfaceHover)), components.HoverTransition,
	).OnClick(func() {
		if item.remoteThreadID != "" {
			a.openRemoteTabInPane(a.focusedPane(), item.remoteHost, item.remoteThreadID)
			return
		}
		if item.botID != "" {
			if item.remoteHost.URL != "" {
				a.switchHost(item.remoteHost)
				a.openBotChatOnHost(a.activeBotHost(), item.botID, item.botChatID)
			} else {
				a.openBotChatOnHost(a.localBotHost(), item.botID, item.botChatID)
				if a.remoteWorkspace() != nil {
					a.switchHost(remote.Host{})
				}
			}
			return
		}
		if item.thread == nil {
			return
		}
		a.selectThread(item.thread.ID)
		if item.state == "async" {
			a.revealThreadQuestion(item.thread, "")
		}
	})
	row.Children(func() {
		if item.remoteThreadID != "" {
			renderProviderIcon(item.remoteProvider, 17, p)
		} else if item.botID != "" {
			ui.Icon(icons.bot).Style(s.FontSize(17), s.TextColor(p.Text), s.NoShrink(true))
		} else if item.thread != nil {
			renderProviderIcon(item.thread.Provider, 17, p)
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Text(item.title).Style(s.Width(s.Fill), s.SingleLine(true), s.TextColor(p.Text), s.FontSize(14), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading))
			ui.Text(item.subtitle).Style(s.Width(s.Fill), s.SingleLine(true), s.TextColor(p.TextSecondary), s.FontSize(12))
		})
		switch item.state {
		case "async":
			count := 0
			if item.thread != nil {
				count = item.thread.pendingAsyncQuestions()
			}
			label := a.tf("chat.pendingQuestions", map[string]any{"count": count})
			components.Badge(p.WarningBg, p.Warning, label)
		case "unread":
			ui.Box().Style(s.Width(8), s.Height(8), s.Radius(components.RadiusPill), s.Background(p.Unread), s.NoShrink(true))
		default:
			components.Badge(p.WarningBg, p.Warning, a.t("inbox."+item.state))
		}
		ui.Icon(icons.chevronR).Style(s.FontSize(13), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
}
