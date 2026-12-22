import SwiftUI

/// Primary Bots Hub tab: pinned Needs-You approvals/decisions, segmented filter,
/// grouped persistent Bots list, and multi-bot collaborative Groups.
public struct BotsHomeView: View {
    @Bindable var store: CoveStore
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n
    @State private var pendingDeleteBot: BotModel? = nil

    public init(store: CoveStore) {
        self.store = store
    }

    public var body: some View {
        VStack(spacing: 0) {
            headerBar

            CoveConnectionBanner(state: store.connectionState) {
                Task { await store.reconnectNow() }
            }

            if store.isLiveMode && store.botsSupported {
                CoveSegmented(
                    options: BotsFilter.allCases,
                    selection: $store.botsFilter
                ) { filter in
                    switch filter {
                    case .all:
                        l10n.tf("bots.filterAll", ["count": "\(store.bots.count)"])
                    case .needsYou:
                        l10n.tf("bots.filterNeeds", ["count": "\(store.botsWithNeedsYouCount)"])
                    case .running:
                        l10n.tf("bots.filterRunning", ["count": "\(store.runningBotCount)"])
                    }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 10)
                .background(pal.stage)
                .overlay(alignment: .bottom) {
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                }
            }

            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 12) {
                    if !store.isLiveMode {
                        unpairedCard
                    } else if !store.botsSupported {
                        unsupportedHostCard
                    } else {
                        if !store.allPendingBotItems.isEmpty {
                            needsYouSection
                        }

                        botsSection

                        if store.botsFilter == .all {
                            groupsSection
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 112)
            }
            .refreshable {
                await store.refreshBotsSnapshot(silent: true)
            }
        }
        .background(pal.stage)
        .alert(
            pendingDeleteBot.map { l10n.tf("bots.deleteConfirmTitle", ["name": $0.name]) } ?? l10n.t("bots.deleteBot"),
            isPresented: Binding(
                get: { pendingDeleteBot != nil },
                set: { if !$0 { pendingDeleteBot = nil } }
            )
        ) {
            Button(l10n.t("common.cancel"), role: .cancel) {
                pendingDeleteBot = nil
            }
            if let bot = pendingDeleteBot {
                Button(l10n.t("bots.deleteBot"), role: .destructive) {
                    let id = bot.id
                    pendingDeleteBot = nil
                    Task { await store.deleteBot(id: id) }
                }
            }
        } message: {
            Text(l10n.t("bots.deleteConfirmDesc"))
        }
    }

    private var headerBar: some View {
        HStack(alignment: .bottom, spacing: 10) {
            Text(l10n.t("bots.title"))
                .font(.system(size: 28, weight: .bold))
                .tracking(-0.6)
                .foregroundStyle(pal.text)

            Spacer()

            Button {
                switch store.connectionState {
                case .disconnected:
                    store.showQRPairingSheet = true
                case .reconnecting, .offline:
                    Task { await store.reconnectNow() }
                case .live:
                    withAnimation(CoveMotion.spring) {
                        store.activeTab = .host
                    }
                }
            } label: {
                let conn = store.connectionState
                let dotColor: Color = switch conn {
                case .live: pal.success
                case .reconnecting: pal.warning
                case .offline: pal.danger
                case .disconnected: pal.borderStrong
                }
                let pillText: String = switch conn {
                case .live:
                    store.host.map { "\($0.name) · \($0.latencyMs)ms" } ?? l10n.t("conn.connectedFallback")
                case .reconnecting: l10n.t("conn.reconnecting")
                case .offline: l10n.t("conn.offline")
                case .disconnected: l10n.t("conn.unpairedPill")
                }
                HStack(spacing: 6) {
                    Circle().fill(dotColor).frame(width: 7, height: 7)
                    Text(pillText)
                        .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(conn == .reconnecting ? pal.warning : (conn == .offline ? pal.danger : pal.textSecondary))
                        .lineLimit(1)
                }
                .padding(.horizontal, 11)
                .frame(height: 30)
                .background(
                    Capsule()
                        .fill(pal.surface)
                        .overlay(Capsule().strokeBorder(conn == .reconnecting ? pal.warningBorder : pal.border, lineWidth: 1))
                )
            }
            .buttonStyle(CovePressButtonStyle(pressedScale: 0.96))
        }
        .padding(.horizontal, 18)
        .padding(.top, 10)
        .padding(.bottom, 12)
    }

    private var needsYouSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(l10n.t("bots.needsYouTitle"))
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
                Spacer()
                Text(l10n.tf("bots.pendingCount", ["count": "\(store.allPendingBotItems.count)"]))
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(pal.warning)
                    .padding(.horizontal, 8.5)
                    .padding(.vertical, 3.5)
                    .background(Capsule().fill(pal.warningBg))
            }
            .padding(.horizontal, 4)

            ForEach(store.allPendingBotItems) { entry in
                BotNeedsYouCard(
                    bot: entry.bot,
                    item: entry.item,
                    showBotHeader: true,
                    onTapHeader: { store.openBot(id: entry.bot.id, tab: .chat) },
                    onResolve: { choice in
                        Task { await store.resolveBotItem(botID: entry.bot.id, itemID: entry.item.id, decision: choice) }
                    }
                )
            }
        }
    }

    private var botsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(l10n.t("bots.myBots"))
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
                Spacer()
                Button {
                    store.showCreateBotSheet = true
                } label: {
                    Text("+ \(l10n.t("bots.newBot"))")
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 4)

            if store.filteredBots.isEmpty {
                VStack(spacing: 10) {
                    Image(systemName: "cpu")
                        .font(.system(size: 26, weight: .light))
                        .foregroundStyle(pal.textMuted)
                    Text(store.bots.isEmpty ? l10n.t("bots.emptyTitle") : l10n.t("bots.emptyFilterTitle"))
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(pal.text)
                    Text(store.bots.isEmpty ? l10n.t("bots.emptyDesc") : l10n.t("bots.emptyFilterDesc"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(pal.textSecondary)
                        .multilineTextAlignment(.center)
                    if store.bots.isEmpty {
                        CovePrimaryButton(l10n.t("bots.newBot"), systemImage: "plus") {
                            store.showCreateBotSheet = true
                        }
                        .padding(.top, 4)
                    }
                }
                .frame(maxWidth: .infinity)
                .padding(.horizontal, 20)
                .padding(.vertical, 28)
                .background(cardSurface)
            } else {
                VStack(spacing: 0) {
                    ForEach(Array(store.filteredBots.enumerated()), id: \.element.id) { idx, bot in
                        Button {
                            store.openBot(id: bot.id, tab: .chat)
                        } label: {
                            botRow(bot)
                        }
                        .buttonStyle(.plain)
                        .contextMenu {
                            Button {
                                Task { await store.toggleBotPause(id: bot.id) }
                            } label: {
                                Label(
                                    l10n.t(bot.paused ? "bots.resume" : "bots.pause"),
                                    systemImage: bot.paused ? "play.fill" : "pause.fill"
                                )
                            }
                            Button(role: .destructive) {
                                pendingDeleteBot = bot
                            } label: {
                                Label(l10n.t("bots.deleteBot"), systemImage: "trash")
                            }
                        }

                        if idx < store.filteredBots.count - 1 {
                            Rectangle()
                                .fill(pal.borderSubtle)
                                .frame(height: 1)
                                .padding(.leading, 66)
                                .padding(.trailing, 14)
                        }
                    }
                }
                .background(cardSurface)
            }
        }
    }

    private func botRow(_ bot: BotModel) -> some View {
        let running = store.isBotRunning(bot)
        let pendingCount = bot.pendingItems.count
        let board = store.goalBoard(for: bot.id)
        // Match desktop presence semantics (`internal/ui/bots.go`): green = online/ready,
        // amber = needs attention, grey = paused or host offline.
        let isOffline = store.connectionState != .live
        let dotColor: Color = (bot.paused || isOffline) ? pal.borderStrong : (pendingCount > 0 ? pal.warning : pal.success)

        return HStack(spacing: 12) {
            BotMascotAvatarView(avatarSpec: bot.avatar, size: 44, statusColor: dotColor, paused: bot.paused)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(bot.name)
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .lineLimit(1)
                    Text(bot.providerEnum.displayName)
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(pal.textSecondary)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Capsule().fill(pal.surfaceMuted))
                    Spacer(minLength: 4)
                    if !bot.latestTimeText.isEmpty {
                        Text(bot.latestTimeText)
                            .font(.system(size: 10.5, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                    }
                }

                Text(bot.paused ? l10n.t("bots.pausedHint") : bot.latestPreviewText)
                    .font(.system(size: 12.5))
                    .foregroundStyle(pal.textSecondary)
                    .lineLimit(1)

                HStack(spacing: 6) {
                    if bot.paused {
                        microTag(l10n.t("bots.statusPaused"), tone: .muted)
                    } else if running {
                        microTag(l10n.t("bots.statusRunning"), tone: .success)
                    } else {
                        microTag(l10n.t("bots.statusIdle"), tone: .muted)
                    }
                    if bot.enabledChannelCount > 0 {
                        microTag(l10n.tf("bots.channelsCount", ["count": "\(bot.enabledChannelCount)"]), tone: .muted)
                    }
                    if !bot.workers.isEmpty {
                        microTag(l10n.tf("bots.workersBadge", ["count": "\(bot.workers.count)"]), tone: .muted)
                    }
                    if !board.goals.isEmpty {
                        microTag(l10n.tf("bots.goalsBudgetShort", ["used": "\(board.used)", "limit": "\(board.limit)"]), tone: .muted)
                    }
                }
                .padding(.top, 1)
            }

            if pendingCount > 0 {
                Text(l10n.tf("bots.pendingShort", ["count": "\(pendingCount)"]))
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(pal.warning)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 4)
                    .background(Capsule().fill(pal.warningBg))
            } else {
                Image(systemName: "chevron.right")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 13)
        .contentShape(Rectangle())
    }

    private var groupsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(l10n.t("bots.groupsTitle"))
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
                Spacer()
                Button {
                    store.showCreateGroupSheet = true
                } label: {
                    Text("+ \(l10n.t("bots.newGroup"))")
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 4)
            .padding(.top, 4)

            if store.botGroups.isEmpty {
                HStack {
                    Text(l10n.t("bots.groupsEmpty"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                }
                .padding(14)
                .background(cardSurface)
            } else {
                VStack(spacing: 0) {
                    ForEach(Array(store.botGroups.enumerated()), id: \.element.id) { idx, grp in
                        let memberAvatars = grp.memberBotIDs.compactMap { store.bot(id: $0)?.avatar }
                        let modeLabel = grp.replyMode == "mention"
                            ? l10n.t("bots.groupModeMention")
                            : l10n.tf("bots.groupModeCoordinator", ["name": store.bot(id: grp.replyMode)?.name ?? ""])
                        let lastMsg = grp.messages.last?.text ?? ""

                        Button {
                            store.openBotGroup(id: grp.id)
                        } label: {
                            HStack(spacing: 12) {
                                BotGroupAvatarStack(avatars: memberAvatars, size: 42)
                                VStack(alignment: .leading, spacing: 3) {
                                    HStack {
                                        Text(grp.name)
                                            .font(.system(size: 14.5, weight: .semibold))
                                            .foregroundStyle(pal.text)
                                            .lineLimit(1)
                                        Spacer()
                                        Text(grp.updatedAtText)
                                            .font(.system(size: 10.5, design: .monospaced))
                                            .foregroundStyle(pal.textMuted)
                                    }
                                    if !lastMsg.isEmpty {
                                        Text(lastMsg)
                                            .font(.system(size: 12.5))
                                            .foregroundStyle(pal.textSecondary)
                                            .lineLimit(1)
                                    }
                                    HStack(spacing: 6) {
                                        microTag(l10n.tf("bots.groupMembersCount", ["count": "\(grp.memberBotIDs.count)"]), tone: .muted)
                                        microTag(modeLabel, tone: .muted)
                                    }
                                }
                                Image(systemName: "chevron.right")
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(pal.textMuted)
                            }
                            .padding(.horizontal, 14)
                            .padding(.vertical, 13)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        if idx < store.botGroups.count - 1 {
                            Rectangle()
                                .fill(pal.borderSubtle)
                                .frame(height: 1)
                                .padding(.leading, 66)
                                .padding(.trailing, 14)
                        }
                    }
                }
                .background(cardSurface)
            }
        }
    }

    private var unpairedCard: some View {
        VStack(spacing: 12) {
            Image(systemName: "cpu")
                .font(.system(size: 28, weight: .light))
                .foregroundStyle(pal.textMuted)
            Text(l10n.t("bots.unpairedTitle"))
                .font(.system(size: 15.5, weight: .semibold))
                .foregroundStyle(pal.text)
            Text(l10n.t("bots.unpairedDesc"))
                .font(.system(size: 12.5))
                .foregroundStyle(pal.textSecondary)
                .multilineTextAlignment(.center)
            CovePrimaryButton(l10n.t("inbox.connectCTA"), systemImage: "qrcode.viewfinder") {
                store.showQRPairingSheet = true
            }
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 22)
        .padding(.vertical, 30)
        .background(cardSurface)
    }

    private var unsupportedHostCard: some View {
        VStack(spacing: 10) {
            Image(systemName: "arrow.triangle.2.circlepath")
                .font(.system(size: 26, weight: .light))
                .foregroundStyle(pal.textMuted)
            Text(l10n.t("bots.unsupportedTitle"))
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(pal.text)
            Text(l10n.t("bots.unsupportedDesc"))
                .font(.system(size: 12.5))
                .foregroundStyle(pal.textSecondary)
                .multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 22)
        .padding(.vertical, 30)
        .background(cardSurface)
    }

    private enum TagTone { case muted, success }

    private func microTag(_ text: String, tone: TagTone) -> some View {
        Text(text)
            .font(.system(size: 10.5, weight: .medium, design: .monospaced))
            .foregroundStyle(tone == .success ? pal.success : pal.textMuted)
            .padding(.horizontal, 6.5)
            .padding(.vertical, 2)
            .background(
                RoundedRectangle(cornerRadius: 6, style: .continuous)
                    .fill(tone == .success ? pal.successBg : pal.surfaceMuted)
            )
    }

    private var cardSurface: some View {
        RoundedRectangle(cornerRadius: 18, style: .continuous)
            .fill(pal.surface)
            .overlay(
                RoundedRectangle(cornerRadius: 18, style: .continuous)
                    .strokeBorder(pal.border, lineWidth: 1)
            )
            .shadow(color: .black.opacity(pal.isDark ? 0.25 : 0.04), radius: 5, y: 2)
    }
}

/// Reusable Needs-You approval / decision card used in BotsHomeView, InboxView, and BotDetailView.
public struct BotNeedsYouCard: View {
    public let bot: BotModel
    public let item: BotItem
    public var showBotHeader: Bool = true
    public var onTapHeader: (() -> Void)? = nil
    public let onResolve: (String) -> Void

    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    public init(
        bot: BotModel,
        item: BotItem,
        showBotHeader: Bool = true,
        onTapHeader: (() -> Void)? = nil,
        onResolve: @escaping (String) -> Void
    ) {
        self.bot = bot
        self.item = item
        self.showBotHeader = showBotHeader
        self.onTapHeader = onTapHeader
        self.onResolve = onResolve
    }

    public var body: some View {
        let kindLabel = item.kind == "approval" ? l10n.t("bots.itemApproval") : l10n.t("bots.itemDecision")
        let choices = item.suggestions.isEmpty ? [l10n.t("approval.allow"), l10n.t("approval.deny")] : item.suggestions

        VStack(alignment: .leading, spacing: 9) {
            HStack(spacing: 8) {
                Button {
                    onTapHeader?()
                } label: {
                    HStack(spacing: 8) {
                        if showBotHeader {
                            BotMascotAvatarView(avatarSpec: bot.avatar, size: 28)
                        }
                        VStack(alignment: .leading, spacing: 1) {
                            Text(showBotHeader ? bot.name : l10n.tf("bots.itemNumber", ["num": "\(item.num)"]))
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                                .lineLimit(1)
                            if !item.origin.isEmpty {
                                Text(item.origin)
                                    .font(.system(size: 10.5, design: .monospaced))
                                    .foregroundStyle(pal.textMuted)
                                    .lineLimit(1)
                            }
                        }
                    }
                }
                .buttonStyle(.plain)

                Spacer(minLength: 6)

                Text("#\(item.num) · \(kindLabel)")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(pal.warning)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3.5)
                    .background(Capsule().fill(pal.warningBg))
            }

            Text(item.title)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(pal.text)
                .fixedSize(horizontal: false, vertical: true)

            if !item.detail.isEmpty {
                Text(item.detail)
                    .font(.system(size: 12))
                    .foregroundStyle(pal.textSecondary)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .fill(pal.surfaceMuted)
                            .overlay(
                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                    .strokeBorder(pal.borderSubtle, lineWidth: 1)
                            )
                    )
            }

            BotFlowWrap(spacing: 7) {
                ForEach(Array(choices.enumerated()), id: \.offset) { idx, choice in
                    Button {
                        onResolve(choice)
                    } label: {
                        Text(choice)
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(idx == 0 ? pal.primaryText : pal.text)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 7)
                            .background(
                                RoundedRectangle(cornerRadius: 9, style: .continuous)
                                    .fill(idx == 0 ? pal.primaryBg : pal.surface)
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                                            .strokeBorder(idx == 0 ? Color.clear : pal.border, lineWidth: 1)
                                    )
                            )
                    }
                    .buttonStyle(CovePressButtonStyle(pressedScale: 0.96))
                }
            }
        }
        .padding(13)
        .background(
            RoundedRectangle(cornerRadius: 17, style: .continuous)
                .fill(pal.surface)
                .overlay(
                    RoundedRectangle(cornerRadius: 17, style: .continuous)
                        .strokeBorder(pal.warningBorder, lineWidth: 1)
                )
                .shadow(color: .black.opacity(pal.isDark ? 0.28 : 0.04), radius: 5, y: 2)
        )
    }
}

/// Simple horizontal wrapping layout for variable-width action buttons and repo chips.
public struct BotFlowWrap: Layout {
    public var spacing: CGFloat

    public init(spacing: CGFloat = 6) {
        self.spacing = spacing
    }

    public func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxWidth = proposal.width ?? .infinity
        let childProposal = maxWidth.isFinite ? ProposedViewSize(width: maxWidth, height: nil) : .unspecified
        var x: CGFloat = 0
        var y: CGFloat = 0
        var rowHeight: CGFloat = 0
        var maxRowWidth: CGFloat = 0
        for sub in subviews {
            let raw = sub.sizeThatFits(childProposal)
            let w = maxWidth.isFinite ? min(raw.width, maxWidth) : raw.width
            let h = raw.height
            if x > 0 && x + w > maxWidth {
                x = 0
                y += rowHeight + spacing
                rowHeight = 0
            }
            let rightEdge = x + w
            maxRowWidth = max(maxRowWidth, rightEdge)
            x = rightEdge + spacing
            rowHeight = max(rowHeight, h)
        }
        // Return the proposed width when finite so parent cards never shrink to the last row's width
        // and cause extra wrapping/overflow during placeSubviews.
        let finalWidth = maxWidth.isFinite ? maxWidth : maxRowWidth
        return CGSize(width: finalWidth, height: y + rowHeight)
    }

    public func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let maxWidth = bounds.width
        let childProposal = ProposedViewSize(width: maxWidth, height: nil)
        var x = bounds.minX
        var y = bounds.minY
        var rowHeight: CGFloat = 0
        for sub in subviews {
            let raw = sub.sizeThatFits(childProposal)
            let w = min(raw.width, maxWidth)
            let h = raw.height
            if x > bounds.minX && x + w > bounds.maxX + 0.5 {
                x = bounds.minX
                y += rowHeight + spacing
                rowHeight = 0
            }
            sub.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(width: w, height: h))
            x += w + spacing
            rowHeight = max(rowHeight, h)
        }
    }
}
