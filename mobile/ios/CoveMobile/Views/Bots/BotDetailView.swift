import CoreTransferable
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers
#if canImport(UIKit)
import UIKit
#endif

/// Bot Detail Workspace: sticky header + 3-segment switcher (`Chat | Work | Config`).
public struct BotDetailView: View {
    @Bindable var store: CoveStore
    public let botID: String

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var activeTab: BotDetailTab
    @State private var activeChatID: String
    @State private var configSection: BotConfigSection = .connectors
    @State private var memoryFileTab: BotMemoryFileTab = .memory
    @State private var expandedWorklogIDs: Set<String> = []
    @State private var soulDraft: String = ""
    @State private var heartbeatDraft: String = ""
    @State private var lastSyncedSoul: String = ""
    @State private var lastSyncedHeartbeat: String = ""
    @State private var showDispatchWorkerSheet = false
    @State private var showNewGoalSheet = false
    @State private var showNewAutomationSheet = false
    @State private var showAddMemorySheet = false
    @State private var editingMemory: BotMemoryEntry? = nil
    @State private var showAddCallerSheet = false
    @State private var showEditProfileSheet = false
    @State private var editingAutomation: BotAutomation? = nil
    @State private var showAddConnectorSheet = false
    @State private var editingConnector: BotConnector? = nil
    @State private var goalAnswerDrafts: [String: String] = [:]
    @State private var confirmDeleteBot = false
    @State private var pendingDeleteAutomation: BotAutomation? = nil
    @State private var pendingRemoveConnector: BotConnector? = nil
    @State private var pendingForgetMemory: BotMemoryEntry? = nil
    @State private var pendingResetChat: BotChat? = nil
    @State private var pendingDeleteChat: BotChat? = nil
    @State private var showPhotoPicker = false
    @State private var showFilePicker = false
    @State private var selectedPhoto: PhotosPickerItem? = nil
    @State private var loadingAttachment = false
    @FocusState private var composerFocused: Bool

    public init(store: CoveStore, botID: String, initialTab: BotDetailTab = .chat, initialChatID: String? = nil) {
        self.store = store
        self.botID = botID
        _activeTab = State(initialValue: initialTab)
        _activeChatID = State(initialValue: initialChatID ?? store.bot(id: botID)?.chats.first?.id ?? "")
    }

    private var bot: BotModel? {
        store.bot(id: botID)
    }

    public var body: some View {
        Group {
            if let bot {
                VStack(spacing: 0) {
                    headerBar(bot)

                    CoveConnectionBanner(state: store.connectionState) {
                        Task { await store.reconnectNow() }
                    }

                    switch activeTab {
                    case .chat:
                        chatBody(bot)
                    case .work:
                        workBody(bot)
                    case .config:
                        configBody(bot)
                    }
                }
                .background(activeTab == .chat ? pal.background.ignoresSafeArea() : pal.stage.ignoresSafeArea())
                .onAppear {
                    if activeChatID.isEmpty, let first = bot.chats.first?.id {
                        activeChatID = first
                    }
                    soulDraft = bot.soul
                    lastSyncedSoul = bot.soul
                    heartbeatDraft = bot.heartbeat
                    lastSyncedHeartbeat = bot.heartbeat
                }
                .onChange(of: bot.soul) { _, newVal in
                    // Sync remote edits when local draft has not diverged from last synced snapshot.
                    if soulDraft == lastSyncedSoul {
                        soulDraft = newVal
                    }
                    lastSyncedSoul = newVal
                }
                .onChange(of: bot.heartbeat) { _, newVal in
                    if heartbeatDraft == lastSyncedHeartbeat {
                        heartbeatDraft = newVal
                    }
                    lastSyncedHeartbeat = newVal
                }
                .sheet(isPresented: $showDispatchWorkerSheet) {
                    DispatchWorkerSheet(store: store, bot: bot, chatID: currentChat(for: bot)?.id ?? "")
                        .presentationDetents([.medium, .large])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(isPresented: $showNewGoalSheet) {
                    NewBotGoalSheet(store: store, bot: bot)
                        .presentationDetents([.medium])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(isPresented: $showNewAutomationSheet) {
                    NewBotAutomationSheet(store: store, bot: bot)
                        .presentationDetents([.large])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(isPresented: $showAddMemorySheet) {
                    AddBotMemorySheet(store: store, bot: bot)
                        .presentationDetents([.medium])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(item: $editingMemory) { entry in
                    EditBotMemorySheet(store: store, bot: bot, entry: entry)
                        .presentationDetents([.medium])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(isPresented: $showAddCallerSheet) {
                    AddBotAllowedUserSheet(store: store, bot: bot)
                        .presentationDetents([.medium])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(isPresented: $showEditProfileSheet) {
                    EditBotProfileSheet(store: store, bot: bot)
                        .presentationDetents([.large])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(item: $editingAutomation) { auto in
                    NewBotAutomationSheet(store: store, bot: bot, existing: auto)
                        .presentationDetents([.large])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(isPresented: $showAddConnectorSheet) {
                    BotConnectorSheet(store: store, bot: bot)
                        .presentationDetents([.large])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .sheet(item: $editingConnector) { conn in
                    BotConnectorSheet(store: store, bot: bot, existing: conn)
                        .presentationDetents([.large])
                        .presentationDragIndicator(.visible)
                        .presentationCornerRadius(28)
                }
                .alert(l10n.tf("bots.deleteConfirmTitle", ["name": bot.name]), isPresented: $confirmDeleteBot) {
                    Button(l10n.t("common.cancel"), role: .cancel) {}
                    Button(l10n.t("bots.deleteBot"), role: .destructive) {
                        Task { await store.deleteBot(id: bot.id) }
                    }
                } message: {
                    Text(l10n.t("bots.deleteConfirmDesc"))
                }
                .alert(
                    pendingDeleteAutomation.map { l10n.tf("bots.deleteAutoConfirmTitle", ["title": $0.title]) } ?? l10n.t("inbox.delete"),
                    isPresented: Binding(
                        get: { pendingDeleteAutomation != nil },
                        set: { if !$0 { pendingDeleteAutomation = nil } }
                    )
                ) {
                    Button(l10n.t("common.cancel"), role: .cancel) {
                        pendingDeleteAutomation = nil
                    }
                    if let auto = pendingDeleteAutomation {
                        Button(l10n.t("inbox.delete"), role: .destructive) {
                            let autoID = auto.id
                            pendingDeleteAutomation = nil
                            Task { await store.deleteBotAutomation(botID: bot.id, autoID: autoID) }
                        }
                    }
                } message: {
                    Text(l10n.t("bots.deleteAutoConfirmDesc"))
                }
                .alert(
                    pendingRemoveConnector.map { l10n.tf("bots.removeConnectorConfirmTitle", ["name": $0.displayName]) } ?? l10n.t("inbox.delete"),
                    isPresented: Binding(
                        get: { pendingRemoveConnector != nil },
                        set: { if !$0 { pendingRemoveConnector = nil } }
                    )
                ) {
                    Button(l10n.t("common.cancel"), role: .cancel) {
                        pendingRemoveConnector = nil
                    }
                    if let conn = pendingRemoveConnector {
                        Button(l10n.t("inbox.delete"), role: .destructive) {
                            let kind = conn.kind
                            let connID = conn.connectorID
                            pendingRemoveConnector = nil
                            Task { await store.removeBotConnector(botID: bot.id, kind: kind, connectorID: connID) }
                        }
                    }
                } message: {
                    Text(l10n.t("bots.removeConnectorConfirmDesc"))
                }
                .alert(
                    l10n.t("bots.forgetMemoryConfirmTitle"),
                    isPresented: Binding(
                        get: { pendingForgetMemory != nil },
                        set: { if !$0 { pendingForgetMemory = nil } }
                    )
                ) {
                    Button(l10n.t("common.cancel"), role: .cancel) {
                        pendingForgetMemory = nil
                    }
                    if let entry = pendingForgetMemory {
                        Button(l10n.t("bots.forget"), role: .destructive) {
                            let memID = entry.id
                            pendingForgetMemory = nil
                            Task { await store.forgetBotMemory(botID: bot.id, memID: memID) }
                        }
                    }
                } message: {
                    Text(l10n.t("bots.forgetMemoryConfirmDesc"))
                }
                .alert(
                    l10n.t("bots.resetChatConfirmTitle"),
                    isPresented: Binding(
                        get: { pendingResetChat != nil },
                        set: { if !$0 { pendingResetChat = nil } }
                    )
                ) {
                    Button(l10n.t("common.cancel"), role: .cancel) {
                        pendingResetChat = nil
                    }
                    if let chat = pendingResetChat {
                        Button(l10n.t("bots.resetChat"), role: .destructive) {
                            let chatID = chat.id
                            pendingResetChat = nil
                            Task { await store.resetBotChat(botID: bot.id, chatID: chatID) }
                        }
                    }
                } message: {
                    Text(l10n.tf("bots.resetChatConfirmDesc", ["title": pendingResetChat?.title ?? ""]))
                }
                .alert(
                    pendingDeleteChat.map { l10n.tf("bots.deleteChatConfirmTitle", ["title": $0.title]) } ?? l10n.t("bots.deleteChat"),
                    isPresented: Binding(
                        get: { pendingDeleteChat != nil },
                        set: { if !$0 { pendingDeleteChat = nil } }
                    )
                ) {
                    Button(l10n.t("common.cancel"), role: .cancel) {
                        pendingDeleteChat = nil
                    }
                    if let chat = pendingDeleteChat {
                        Button(l10n.t("bots.deleteChat"), role: .destructive) {
                            let chatID = chat.id
                            pendingDeleteChat = nil
                            Task {
                                await store.deleteBotChat(botID: bot.id, chatID: chatID)
                                if activeChatID == chatID {
                                    activeChatID = bot.chats.first(where: { $0.id != chatID })?.id ?? ""
                                }
                            }
                        }
                    }
                } message: {
                    Text(l10n.t("bots.deleteChatConfirmDesc"))
                }
                .navigationDestination(item: $store.activeWorkerRoute) { route in
                    if case let .worker(bID, wID, tab) = route {
                        BotWorkerDetailView(store: store, botID: bID, workerID: wID, initialTab: tab)
                    }
                }
            } else {
                ContentUnavailableView(l10n.t("bots.notFound"), systemImage: "cpu")
            }
        }
        .enableNativePopGesture()
        .toolbar(.hidden, for: .navigationBar)
        .photosPicker(isPresented: $showPhotoPicker, selection: $selectedPhoto, matching: .images, preferredItemEncoding: .compatible)
        .onChange(of: selectedPhoto) { _, item in
            guard let item else { return }
            importBotAttachment {
                guard let photo = try await item.loadTransferable(type: PickedAttachment.self) else {
                    throw CocoaError(.fileReadUnknown)
                }
                return photo
            }
            selectedPhoto = nil
        }
        .fileImporter(isPresented: $showFilePicker, allowedContentTypes: [.item]) { result in
            importBotAttachment {
                let url = try result.get()
                return try await Task.detached {
                    let scoped = url.startAccessingSecurityScopedResource()
                    defer { if scoped { url.stopAccessingSecurityScopedResource() } }
                    return try PickedAttachment.read(url)
                }.value
            }
        }
    }

    private func importBotAttachment(_ load: @escaping () async throws -> PickedAttachment) {
        guard let bot = bot else { return }
        let chatID = currentChat(for: bot)?.id ?? ""
        guard !chatID.isEmpty, store.supportsBotAttachments else { return }
        let lane = BotAttachmentLane.chat(botID: bot.id, chatID: chatID)
        loadingAttachment = true
        Task {
            defer { loadingAttachment = false }
            do {
                let item = try await load()
                guard store.bot(id: bot.id) != nil else { return }
                store.addBotAttachment(lane: lane, name: item.name, data: item.data, isImage: item.isImage)
            } catch {
                let key = (error as? CocoaError)?.code == .fileReadTooLarge
                    ? "bots.attachmentLimit" : "bots.attachmentReadFailed"
                store.showToast(title: l10n.t("bots.attach"), subtitle: l10n.t(key))
            }
        }
    }

    private func currentChat(for bot: BotModel) -> BotChat? {
        bot.chats.first(where: { $0.id == activeChatID }) ?? bot.chats.first
    }

    // MARK: - Header

    private func headerBar(_ bot: BotModel) -> some View {
        let running = store.isBotRunning(bot)
        let pendingCount = bot.pendingItems.count
        let workCount = pendingCount + bot.workers.count
        let isOffline = store.connectionState != .live
        let dotColor: Color = (bot.paused || isOffline) ? pal.borderStrong : (pendingCount > 0 ? pal.warning : pal.success)
        let statusText = bot.paused ? l10n.t("bots.statusPaused") : (running ? l10n.t("bots.statusRunning") : l10n.t("bots.statusIdle"))

        return VStack(spacing: 10) {
            HStack(spacing: 8) {
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "chevron.left")
                        .font(.system(size: 18, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .frame(width: 34, height: 34)
                }
                .buttonStyle(CovePressButtonStyle(pressedScale: 0.92))
                .accessibilityLabel(l10n.t("detail.back"))

                BotMascotAvatarView(avatarSpec: bot.avatar, size: 34, paused: bot.paused)

                VStack(alignment: .leading, spacing: 1.5) {
                    Text(bot.name)
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .lineLimit(1)
                    HStack(spacing: 5) {
                        Circle().fill(dotColor).frame(width: 6, height: 6)
                        let modelSuffix = bot.model.isEmpty ? "" : " \(bot.model)"
                        Text("\(bot.providerEnum.displayName)\(modelSuffix) · \(statusText)")
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 4)

                Button {
                    Task { await store.toggleBotPause(id: bot.id) }
                } label: {
                    Image(systemName: bot.paused ? "play.fill" : "pause.fill")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .frame(width: 34, height: 34)
                        .background(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .fill(pal.surface)
                                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                        )
                }
                .buttonStyle(CovePressButtonStyle(pressedScale: 0.94))
                .accessibilityLabel(l10n.t(bot.paused ? "bots.resume" : "bots.pause"))
            }

            CoveSegmented(
                options: BotDetailTab.allCases,
                selection: $activeTab
            ) { tab in
                switch tab {
                case .chat: l10n.t("bots.tabChat")
                case .work: workCount > 0 ? l10n.tf("bots.tabWorkCount", ["count": "\(workCount)"]) : l10n.t("bots.tabWork")
                case .config: l10n.t("bots.tabConfig")
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.top, 6)
        .padding(.bottom, 10)
        .background(pal.background)
        .overlay(alignment: .bottom) {
            Rectangle().fill(pal.borderSubtle).frame(height: 1)
        }
    }

    // MARK: - Tab 1: Chat (Multi-Channel Lanes)

    private func chatBody(_ bot: BotModel) -> some View {
        let chat = currentChat(for: bot)
        let chatID = chat?.id ?? ""
        let isStreaming = store.isBotChatStreaming(botID: bot.id, chatID: chatID)

        return VStack(spacing: 0) {
            // Horizontal channel lane strip
            HStack(spacing: 0) {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(bot.chats) { lane in
                            let selected = lane.id == chatID
                            let isHome = lane.origin.caseInsensitiveCompare("Home") == .orderedSame && bot.chats.first?.id == lane.id
                            Button {
                                activeChatID = lane.id
                            } label: {
                                Text(lane.title)
                                    .font(.system(size: 11.5, weight: selected ? .semibold : .medium))
                                    .foregroundStyle(selected ? pal.primaryText : pal.textSecondary)
                                    .padding(.horizontal, 11)
                                    .frame(height: 28)
                                    .background(
                                        Capsule()
                                            .fill(selected ? pal.primaryBg : pal.surface)
                                            .overlay(Capsule().strokeBorder(selected ? Color.clear : pal.border, lineWidth: 1))
                                    )
                            }
                            .buttonStyle(.plain)
                            .contextMenu {
                                Button {
                                    pendingResetChat = lane
                                } label: {
                                    Label(l10n.t("bots.resetChat"), systemImage: "arrow.counterclockwise")
                                }
                                if !isHome {
                                    Button(role: .destructive) {
                                        pendingDeleteChat = lane
                                    } label: {
                                        Label(l10n.t("bots.deleteChat"), systemImage: "trash")
                                    }
                                }
                            }
                        }

                        Button {
                            Task {
                                if let created = await store.createBotChat(botID: bot.id) {
                                    activeChatID = created.id
                                }
                            }
                        } label: {
                            Text("+ \(l10n.t("bots.newChat"))")
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(pal.textSecondary)
                                .padding(.horizontal, 10)
                                .frame(height: 28)
                                .background(
                                    Capsule()
                                        .fill(pal.surface)
                                        .overlay(Capsule().strokeBorder(pal.border, style: StrokeStyle(lineWidth: 1, dash: [4, 3])))
                                )
                        }
                        .buttonStyle(.plain)
                    }
                    .padding(.leading, 14)
                    .padding(.trailing, 8)
                    .padding(.vertical, 8)
                }

                if let active = chat {
                    let isHome = active.origin.caseInsensitiveCompare("Home") == .orderedSame && bot.chats.first?.id == active.id
                    Menu {
                        Button {
                            pendingResetChat = active
                        } label: {
                            Label(l10n.t("bots.resetChat"), systemImage: "arrow.counterclockwise")
                        }
                        if !isHome {
                            Button(role: .destructive) {
                                pendingDeleteChat = active
                            } label: {
                                Label(l10n.t("bots.deleteChat"), systemImage: "trash")
                            }
                        }
                    } label: {
                        Image(systemName: "ellipsis")
                            .font(.system(size: 13, weight: .semibold))
                            .foregroundStyle(pal.textSecondary)
                            .frame(width: 34, height: 28)
                            .padding(.trailing, 6)
                    }
                }
            }
            .background(pal.stage)
            .overlay(alignment: .bottom) {
                Rectangle().fill(pal.borderSubtle).frame(height: 1)
            }

            // Messages stream
            ScrollViewReader { proxy in
                ScrollView(showsIndicators: false) {
                    VStack(alignment: .leading, spacing: 14) {
                        if let chat, !chat.channelLabel.isEmpty {
                            HStack(spacing: 8) {
                                Text(chat.channelLabel)
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(pal.textSecondary)
                                    .lineLimit(2)
                                Spacer()
                                Text(l10n.t("bots.authorized"))
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(pal.success)
                                    .padding(.horizontal, 7)
                                    .padding(.vertical, 3)
                                    .background(Capsule().fill(pal.successBg))
                            }
                            .padding(.horizontal, 11)
                            .padding(.vertical, 8)
                            .background(
                                RoundedRectangle(cornerRadius: 11, style: .continuous)
                                    .fill(pal.surfaceMuted)
                                    .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                            )
                        }

                        if let chat, !chat.messages.isEmpty {
                            ForEach(chat.messages) { msg in
                                botMessageRow(msg, bot: bot, chatID: chat.id)
                            }
                        } else {
                            VStack(spacing: 8) {
                                BotMascotAvatarView(avatarSpec: bot.avatar, size: 52, paused: bot.paused)
                                Text(bot.name)
                                    .font(.system(size: 16, weight: .semibold))
                                    .foregroundStyle(pal.text)
                                if !bot.purpose.isEmpty {
                                    Text(bot.purpose)
                                        .font(.system(size: 13))
                                        .foregroundStyle(pal.textSecondary)
                                        .multilineTextAlignment(.center)
                                }
                            }
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 44)
                            .padding(.horizontal, 20)
                        }

                        Color.clear.frame(height: 12).id("bot-chat-bottom")
                    }
                    .padding(.horizontal, 14)
                    .padding(.top, 14)
                }
                .scrollDismissesKeyboard(.interactively)
                .background(pal.background)
                .onTapGesture {
                    composerFocused = false
                }
                .onAppear {
                    proxy.scrollTo("bot-chat-bottom", anchor: .bottom)
                }
                .onChange(of: activeChatID) { _, _ in
                    proxy.scrollTo("bot-chat-bottom", anchor: .bottom)
                }
                .onChange(of: chat?.messages.count ?? 0) { _, _ in
                    withAnimation(CoveMotion.panel) {
                        proxy.scrollTo("bot-chat-bottom", anchor: .bottom)
                    }
                }
            }

            // Composer
            botComposer(bot: bot, chatID: chatID, isStreaming: isStreaming)
        }
    }

    @ViewBuilder
    private func botMessageRow(_ msg: BotMessage, bot: BotModel, chatID: String) -> some View {
        let attachmentScope = "bot:\(bot.id):chat:\(chatID)"
        switch msg.kind {
        case "origin":
            HStack(spacing: 8) {
                if !msg.channel.isEmpty {
                    Text(msg.channel)
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(Capsule().fill(pal.surface))
                }
                Text([msg.sender, msg.authStatus].filter { !$0.isEmpty }.joined(separator: " · "))
                    .font(.system(size: 11.5))
                    .foregroundStyle(pal.textSecondary)
                Spacer()
            }
            .padding(.horizontal, 11)
            .padding(.vertical, 8)
            .background(
                RoundedRectangle(cornerRadius: 11, style: .continuous)
                    .fill(pal.surfaceMuted)
                    .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
            )

        case "blocked":
            HStack(alignment: .top, spacing: 9) {
                Image(systemName: "shield.slash.fill")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(pal.danger)
                    .padding(.top, 2)
                VStack(alignment: .leading, spacing: 5) {
                    Text(l10n.t("bots.blockedTitle"))
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(pal.danger)
                    if msg.canApproveSender {
                        let connName = BotConnector(kind: msg.connectorKind, enabled: true).displayName
                        Text("\(connName) · \(msg.senderID)")
                            .font(.system(size: 12, design: .monospaced))
                            .foregroundStyle(pal.text)
                        if bot.isSenderAllowed(channel: msg.connectorKind, senderID: msg.senderID, senderName: msg.sender) {
                            Text(l10n.t("bots.senderAllowed"))
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(pal.success)
                        } else {
                            Button(l10n.t("bots.allowSender")) {
                                Task { await store.allowBlockedBotSender(botID: bot.id, messageID: msg.id) }
                            }
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(pal.text)
                            .padding(.horizontal, 11)
                            .padding(.vertical, 6)
                            .background(
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(pal.surface)
                                    .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                            )
                            .buttonStyle(.plain)
                        }
                    } else {
                        Text(msg.text)
                            .font(.system(size: 12.5))
                            .foregroundStyle(pal.text)
                    }
                }
                Spacer(minLength: 0)
            }
            .padding(12)
            .background(
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .fill(pal.dangerBg)
                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.danger.opacity(0.6), lineWidth: 1))
            )

        case "offer_connect":
            let kind = msg.resolvedOfferKind
            let conn = BotConnector(kind: kind.isEmpty ? "mcp" : kind, enabled: false)
            let isConnected = !kind.isEmpty && bot.connectors.contains(where: { $0.kind.caseInsensitiveCompare(kind) == .orderedSame && $0.enabled })
            if msg.offerStatus == "dismissed" && !isConnected {
                HStack(spacing: 8) {
                    BotConnectorIconView(kind: conn.kind, size: 24)
                    Text(l10n.tf("bots.offerDismissed", ["name": conn.displayName]))
                        .font(.system(size: 12))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                }
                .padding(.horizontal, 11)
                .padding(.vertical, 8)
                .background(RoundedRectangle(cornerRadius: 11, style: .continuous).fill(pal.surfaceMuted))
            } else {
                VStack(alignment: .leading, spacing: 9) {
                    HStack(alignment: .top, spacing: 10) {
                        BotConnectorIconView(kind: conn.kind, size: 36)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(l10n.t("bots.offerConnectHeader"))
                                .font(.system(size: 10.5, weight: .semibold))
                                .foregroundStyle(pal.textMuted)
                            Text(conn.displayName)
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                            if !msg.text.isEmpty {
                                Text(msg.text)
                                    .font(.system(size: 12))
                                    .foregroundStyle(pal.textSecondary)
                            }
                        }
                        Spacer(minLength: 0)
                    }
                    HStack {
                        if isConnected {
                            Text("✓ \(l10n.t("bots.connectedBadge"))")
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(pal.success)
                        } else {
                            Button(l10n.t("bots.openConnectors")) {
                                activeTab = .config
                                configSection = .connectors
                            }
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(pal.primaryText)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.primaryBg))
                            .buttonStyle(.plain)
                        }
                        Spacer()
                    }
                }
                .padding(12)
                .background(surfaceCard)
            }

        case "offer_create_bot":
            if let offer = msg.createBotOffer {
                let alreadyCreated = !offer.createdBotID.isEmpty || msg.offerStatus == "created"
                VStack(alignment: .leading, spacing: 9) {
                    HStack(alignment: .top, spacing: 10) {
                        BotMascotAvatarView(avatarSpec: offer.avatar.isEmpty ? "otter" : offer.avatar, size: 36)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(l10n.t("bots.offerCreateBotHeader"))
                                .font(.system(size: 10.5, weight: .semibold))
                                .foregroundStyle(pal.textMuted)
                            Text(offer.name)
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                            if !offer.purpose.isEmpty {
                                Text(offer.purpose)
                                    .font(.system(size: 12))
                                    .foregroundStyle(pal.textSecondary)
                            }
                        }
                        Spacer(minLength: 0)
                    }
                    HStack(spacing: 8) {
                        if alreadyCreated {
                            Text("✓ \(l10n.t("bots.botCreatedBadge"))")
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(pal.success)
                            if !offer.createdBotID.isEmpty, store.bot(id: offer.createdBotID) != nil {
                                Button(l10n.t("bots.openBot")) {
                                    store.openBot(id: offer.createdBotID)
                                }
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                                .buttonStyle(.plain)
                            }
                        } else {
                            Button(l10n.t("bots.createSubmit")) {
                                Task { await store.acceptCreateBotOffer(offer) }
                            }
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(pal.primaryText)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.primaryBg))
                            .buttonStyle(.plain)
                        }
                        Spacer()
                    }
                }
                .padding(12)
                .background(surfaceCard)
            } else if !msg.text.isEmpty {
                CoveMarkdownView(msg.text, baseFontSize: 14)
            }

        case "user":
            VStack(alignment: .trailing, spacing: 5) {
                if !msg.sender.isEmpty && msg.sender != "Owner" {
                    Text("\(msg.sender)\(msg.timeText.isEmpty ? "" : " · \(msg.timeText)")")
                        .font(.system(size: 10.5))
                        .foregroundStyle(pal.textMuted)
                }
                if !msg.text.isEmpty {
                    Text(msg.text)
                        .font(.system(size: 14))
                        .foregroundStyle(pal.text)
                        .padding(.horizontal, 13)
                        .padding(.vertical, 10)
                        .background(
                            RoundedRectangle(cornerRadius: 18, style: .continuous)
                                .fill(pal.surfaceMuted)
                                .overlay(RoundedRectangle(cornerRadius: 18, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                        )
                        .contextMenu {
                            Button {
                                UIPasteboard.general.string = msg.text
                                store.showToast(title: l10n.t("bots.copied"), subtitle: "")
                            } label: {
                                Label(l10n.t("bots.copyMessage"), systemImage: "doc.on.doc")
                            }
                        }
                }
                if !msg.attachments.isEmpty {
                    BotMessageAttachmentsView(
                        store: store,
                        botScope: attachmentScope,
                        messageID: msg.id,
                        attachments: msg.attachments
                    )
                }
            }
            .frame(maxWidth: .infinity, alignment: .trailing)

        default:
            let trigger = msg.resolvedTrigger()
            VStack(alignment: .leading, spacing: 8) {
                if !trigger.kind.isEmpty {
                    let isLook = trigger.kind == "look_around"
                    let headerText = trigger.label.isEmpty
                        ? l10n.t(isLook ? "bots.lookAroundTitle" : "bots.automationTrigger")
                        : trigger.label
                    HStack(spacing: 5) {
                        Image(systemName: isLook ? "eye" : "clock")
                            .font(.system(size: 10.5, weight: .semibold))
                        Text(headerText)
                            .font(.system(size: 11, weight: .semibold))
                    }
                    .foregroundStyle(pal.textSecondary)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3.5)
                    .background(Capsule().fill(pal.surfaceMuted))
                }

                HStack(spacing: 7) {
                    BotMascotAvatarView(avatarSpec: bot.avatar, size: 22)
                    Text(bot.name)
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(pal.text)
                    if !msg.timeText.isEmpty {
                        Text(msg.timeText)
                            .font(.system(size: 10.5, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                    }
                }

                // Collapsible Thinking & Tool Call Worklog
                if !msg.thinking.isEmpty || !msg.toolCalls.isEmpty {
                    let expanded = expandedWorklogIDs.contains(msg.id)
                    Button {
                        withAnimation(CoveMotion.spring) {
                            if expanded { expandedWorklogIDs.remove(msg.id) }
                            else { expandedWorklogIDs.insert(msg.id) }
                        }
                    } label: {
                        HStack(spacing: 5) {
                            Image(systemName: expanded ? "chevron.down" : "chevron.right")
                                .font(.system(size: 10, weight: .semibold))
                            let dur = msg.durationLabel.isEmpty ? "" : "\(msg.durationLabel) · "
                            Text("\(dur)\(l10n.tf("bots.toolSteps", ["count": "\(msg.toolCalls.count)"]))")
                                .font(.system(size: 11.5, weight: .medium))
                        }
                        .foregroundStyle(pal.textSecondary)
                        .padding(.horizontal, 9)
                        .padding(.vertical, 5)
                        .background(RoundedRectangle(cornerRadius: 9, style: .continuous).fill(pal.surfaceMuted))
                    }
                    .buttonStyle(.plain)

                    if expanded {
                        VStack(alignment: .leading, spacing: 6) {
                            if !msg.thinking.isEmpty {
                                Text(msg.thinking)
                                    .font(.system(size: 12))
                                    .foregroundStyle(pal.textMuted)
                            }
                            ForEach(msg.toolCalls) { tc in
                                HStack(spacing: 7) {
                                    let iconName = tc.done ? (tc.failed ? "xmark" : "checkmark") : "ellipsis"
                                    let iconColor = tc.done ? (tc.failed ? pal.danger : pal.success) : pal.textMuted
                                    Image(systemName: iconName)
                                        .font(.system(size: 10, weight: .bold))
                                        .foregroundStyle(iconColor)
                                    VStack(alignment: .leading, spacing: 1) {
                                        Text(tc.label)
                                            .font(.system(size: 11.5, weight: .semibold))
                                            .foregroundStyle(tc.failed ? pal.danger : pal.text)
                                        if !tc.command.isEmpty {
                                            Text(tc.command)
                                                .font(.system(size: 10.5, design: .monospaced))
                                                .foregroundStyle(pal.textSecondary)
                                                .lineLimit(1)
                                        }
                                    }
                                }
                                .padding(.horizontal, 9)
                                .padding(.vertical, 6)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(
                                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                                        .fill(tc.failed ? pal.dangerBg.opacity(0.6) : pal.surface)
                                        .overlay(RoundedRectangle(cornerRadius: 9, style: .continuous).strokeBorder(tc.failed ? pal.danger.opacity(0.4) : pal.borderSubtle, lineWidth: 1))
                                )
                            }
                        }
                        .padding(.leading, 10)
                        .overlay(alignment: .leading) {
                            Rectangle().fill(pal.borderStrong).frame(width: 2)
                        }
                    }
                }

                if msg.streaming && trigger.body.isEmpty {
                    HStack(spacing: 6) {
                        CoveSpinner(size: 12, lineWidth: 1.6)
                        Text(l10n.t("detail.working"))
                            .font(.system(size: 12.5))
                            .foregroundStyle(pal.textMuted)
                    }
                } else if !trigger.body.isEmpty {
                    if msg.failed {
                        Text(trigger.body)
                            .font(.system(size: 13.5))
                            .foregroundStyle(pal.danger)
                            .padding(10)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(
                                RoundedRectangle(cornerRadius: 12, style: .continuous)
                                    .fill(pal.dangerBg)
                                    .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(pal.danger.opacity(0.45), lineWidth: 1))
                            )
                    } else {
                        CoveMarkdownView(trigger.body, baseFontSize: 14)
                    }
                }

                if !msg.attachments.isEmpty {
                    BotMessageAttachmentsView(
                        store: store,
                        botScope: attachmentScope,
                        messageID: msg.id,
                        attachments: msg.attachments
                    )
                }

                // Linked Worker inline card
                if !msg.workerRef.isEmpty, let worker = bot.workers.first(where: { $0.id == msg.workerRef }) {
                    workerCard(worker, bot: bot)
                }

                // Linked Needs You inline card
                if !msg.itemRef.isEmpty, let item = bot.items.first(where: { $0.id == msg.itemRef }) {
                    if item.isPendingNeedsYou {
                        BotNeedsYouCard(bot: bot, item: item, showBotHeader: false) { choice in
                            Task { await store.resolveBotItem(botID: bot.id, itemID: item.id, decision: choice) }
                        }
                    } else if !item.resolved.isEmpty {
                        HStack(spacing: 6) {
                            Text("✓ #\(item.num)")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(pal.success)
                                .padding(.horizontal, 7)
                                .padding(.vertical, 3)
                                .background(Capsule().fill(pal.successBg))
                            Text(item.resolved)
                                .font(.system(size: 12))
                                .foregroundStyle(pal.textSecondary)
                            Spacer()
                        }
                        .padding(.horizontal, 11)
                        .padding(.vertical, 8)
                        .background(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .fill(pal.surfaceMuted)
                        )
                    }
                }
            }
            .contextMenu {
                if !trigger.body.isEmpty {
                    Button {
                        UIPasteboard.general.string = trigger.body
                        store.showToast(title: l10n.t("bots.copied"), subtitle: "")
                    } label: {
                        Label(l10n.t("bots.copyMessage"), systemImage: "doc.on.doc")
                    }
                }
            }
        }
    }

    private func botComposer(bot: BotModel, chatID: String, isStreaming: Bool) -> some View {
        let lane = BotAttachmentLane.chat(botID: bot.id, chatID: chatID)
        let chips = store.botChips(for: lane)
        let sendingAttachment = store.isSendingBotAttachment(lane: lane)
        let supportsAttachments = store.supportsBotAttachments && !chatID.isEmpty
        let hasUploads = chips.contains { $0.attachmentData != nil }
        return VStack(spacing: 6) {
            if supportsAttachments {
                BotAttachmentChipsRow(store: store, lane: lane)
            }
            TextField(
                l10n.tf("bots.composerPlaceholder", ["name": bot.name]),
                text: Binding(
                    get: { store.botChatDraft(botID: bot.id, chatID: chatID) },
                    set: { store.setBotChatDraft($0, botID: bot.id, chatID: chatID) }
                ),
                axis: .vertical
            )
                .font(.system(size: 14))
                .foregroundStyle(pal.text)
                .lineLimit(1...4)
                .focused($composerFocused)
                .padding(.horizontal, 4)

            HStack(spacing: 6) {
                if supportsAttachments {
                    Menu {
                        Button(l10n.t("bots.attachPhotos"), systemImage: "photo") {
                            showPhotoPicker = true
                        }
                        Button(l10n.t("bots.attachFiles"), systemImage: "folder") {
                            showFilePicker = true
                        }
                    } label: {
                        Group {
                            if loadingAttachment {
                                ProgressView().controlSize(.small)
                            } else {
                                Image(systemName: "paperclip")
                                    .font(.system(size: 14, weight: .medium))
                            }
                        }
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 26, height: 26)
                    }
                    .buttonStyle(.plain)
                    .disabled(loadingAttachment || sendingAttachment)
                    .accessibilityLabel(l10n.t("bots.attach"))
                }

                Button {
                    showDispatchWorkerSheet = true
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: "arrow.triangle.branch")
                            .font(.system(size: 11, weight: .semibold))
                        Text(l10n.t("bots.dispatchWorker"))
                            .font(.system(size: 11, weight: .medium))
                    }
                    .foregroundStyle(pal.textSecondary)
                    .padding(.horizontal, 8.5)
                    .frame(height: 26)
                    .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)

                Button {
                    activeTab = .config
                    configSection = .security
                } label: {
                    let permLabel = store.permissionDisplayLabel(for: BotPermissionOption(id: bot.permissionMode))
                    Text(permLabel)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                        .lineLimit(1)
                        .padding(.horizontal, 8.5)
                        .frame(height: 26)
                        .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)

                Spacer()

                if sendingAttachment {
                    ProgressView()
                        .controlSize(.small)
                        .frame(width: 30, height: 30)
                        .accessibilityLabel(l10n.t("detail.send"))
                } else if isStreaming {
                    Button {
                        Task { await store.cancelBotChat(botID: bot.id, chatID: chatID) }
                    } label: {
                        Image(systemName: "stop.fill")
                            .font(.system(size: 11, weight: .bold))
                            .foregroundStyle(.white)
                            .frame(width: 30, height: 30)
                            .background(Circle().fill(pal.danger))
                    }
                    .buttonStyle(.plain)
                } else {
                    let currentDraft = store.botChatDraft(botID: bot.id, chatID: chatID)
                    let canSend = (!currentDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || hasUploads)
                        && !chatID.isEmpty && !loadingAttachment && !sendingAttachment
                    Button {
                        let text = currentDraft
                        let pendingChips = store.botChips(for: lane)
                        store.setBotChatDraft("", botID: bot.id, chatID: chatID)
                        store.clearBotChips(for: lane)
                        Task { await store.sendBotChatMessage(botID: bot.id, chatID: chatID, text: text, chips: pendingChips) }
                    } label: {
                        Image(systemName: "arrow.up")
                            .font(.system(size: 13, weight: .bold))
                            .foregroundStyle(pal.primaryText)
                            .frame(width: 30, height: 30)
                            .background(Circle().fill(pal.primaryBg.opacity(canSend ? 1 : 0.35)))
                    }
                    .disabled(!canSend)
                    .buttonStyle(.plain)
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .fill(pal.surface)
                .overlay(RoundedRectangle(cornerRadius: 20, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                .shadow(color: .black.opacity(pal.isDark ? 0.22 : 0.05), radius: 8, y: 3)
        )
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(pal.background)
        .overlay(alignment: .top) {
            Rectangle().fill(pal.borderSubtle).frame(height: 1)
        }
    }

    // MARK: - Tab 2: Work Hub (Needs You, Workers, Goals, Automations, Activity)

    private func workBody(_ bot: BotModel) -> some View {
        let pending = bot.pendingItems
        let board = store.goalBoard(for: bot.id)
        let pct = min(1.0, Double(board.used) / Double(max(board.limit, 1)))

        return ScrollView(showsIndicators: false) {
            VStack(alignment: .leading, spacing: 14) {
                // Needs You
                sectionHeader(l10n.tf("bots.needsYouCount", ["count": "\(pending.count)"]))
                if pending.isEmpty {
                    insetEmpty(l10n.t("bots.noNeedsYou"))
                } else {
                    ForEach(pending) { item in
                        BotNeedsYouCard(bot: bot, item: item, showBotHeader: false) { choice in
                            Task { await store.resolveBotItem(botID: bot.id, itemID: item.id, decision: choice) }
                        }
                    }
                }

                // Isolated Worktree Workers
                HStack {
                    sectionHeader(l10n.tf("bots.workersCount", ["count": "\(bot.workers.count)"]))
                    Spacer()
                    Button("+ \(l10n.t("bots.dispatchWorker"))") {
                        showDispatchWorkerSheet = true
                    }
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(pal.textSecondary)
                }
                if bot.workers.isEmpty {
                    insetEmpty(l10n.t("bots.noWorkers"))
                } else {
                    ForEach(bot.workers) { worker in
                        workerCard(worker, bot: bot)
                    }
                }

                // Autonomous Goals Board
                HStack {
                    sectionHeader(l10n.t("bots.goalsTitle"))
                    Spacer()
                    Button("+ \(l10n.t("bots.newGoal"))") {
                        showNewGoalSheet = true
                    }
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(pal.textSecondary)
                }

                VStack(alignment: .leading, spacing: 10) {
                    HStack {
                        Text(goalModeLabel(board.mode))
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(pal.text)
                        Spacer()
                        Text(l10n.tf("bots.goalsBudget", ["used": "\(board.used)", "limit": "\(board.limit)"]))
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                    }
                    GeometryReader { geo in
                        ZStack(alignment: .leading) {
                            Capsule().fill(pal.surfaceMuted)
                            Capsule().fill(pal.primaryBg).frame(width: geo.size.width * pct)
                        }
                    }
                    .frame(height: 5)

                    HStack(spacing: 6) {
                        ForEach(["passive", "suggest", "auto"], id: \.self) { mode in
                            let selected = board.mode == mode
                            Button {
                                Task {
                                    await store.changeBotGoal(
                                        botID: bot.id,
                                        change: BotGoalChange(action: "settings", mode: mode, limit: max(1, board.limit))
                                    )
                                }
                            } label: {
                                Text(goalModeLabel(mode))
                                    .font(.system(size: 11.5, weight: selected ? .semibold : .medium))
                                    .foregroundStyle(selected ? pal.primaryText : pal.textSecondary)
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 30)
                                    .background(
                                        Capsule()
                                            .fill(selected ? pal.primaryBg : pal.surfaceMuted)
                                    )
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
                .padding(13)
                .background(surfaceCard)

                ForEach(board.goals) { goal in
                    let isClosed = goal.status == "stopped" || goal.status == "done"
                    VStack(alignment: .leading, spacing: 8) {
                        HStack(alignment: .top, spacing: 8) {
                            Text(goal.objective)
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                            Spacer()
                            Text(goalStatusLabel(goal))
                                .font(.system(size: 10.5, weight: .semibold))
                                .foregroundStyle(goal.status == "paused" || goal.status == "stopped" ? pal.textMuted : pal.success)
                                .padding(.horizontal, 8)
                                .padding(.vertical, 3)
                                .background(Capsule().fill(goal.status == "paused" || goal.status == "stopped" ? pal.surfaceMuted : pal.successBg))
                        }
                        if !goal.helper.isEmpty {
                            let helperName = store.bot(id: goal.helper)?.name ?? goal.helper
                            Text("\(l10n.t("bots.goalHelper")): @\(helperName)")
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(pal.textSecondary)
                        }
                        if !goal.error.isEmpty {
                            Text(goal.error)
                                .font(.system(size: 11.5))
                                .foregroundStyle(pal.danger)
                                .padding(8)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(RoundedRectangle(cornerRadius: 9, style: .continuous).fill(pal.dangerBg))
                        }
                        if let latest = goal.journal.last, !latest.progress.isEmpty {
                            Text(latest.progress)
                                .font(.system(size: 12))
                                .foregroundStyle(pal.textSecondary)
                                .padding(9)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(RoundedRectangle(cornerRadius: 10, style: .continuous).fill(pal.surfaceMuted))
                        }
                        if !goal.ask.isEmpty || !goal.answer.isEmpty {
                            VStack(alignment: .leading, spacing: 7) {
                                if !goal.ask.isEmpty {
                                    HStack(alignment: .top, spacing: 7) {
                                        Image(systemName: "questionmark.bubble.fill")
                                            .font(.system(size: 12.5, weight: .semibold))
                                            .foregroundStyle(pal.warning)
                                            .padding(.top, 1)
                                        VStack(alignment: .leading, spacing: 2) {
                                            Text(l10n.t("bots.goalAskTitle"))
                                                .font(.system(size: 10.5, weight: .semibold))
                                                .foregroundStyle(pal.warning)
                                            Text(goal.ask)
                                                .font(.system(size: 12.5))
                                                .foregroundStyle(pal.text)
                                        }
                                        Spacer(minLength: 0)
                                    }
                                }

                                if !goal.answer.isEmpty {
                                    HStack(alignment: .top, spacing: 7) {
                                        Image(systemName: "checkmark.bubble")
                                            .font(.system(size: 12, weight: .semibold))
                                            .foregroundStyle(pal.success)
                                            .padding(.top, 1)
                                        VStack(alignment: .leading, spacing: 1.5) {
                                            Text(l10n.t("bots.goalAnswerLabel"))
                                                .font(.system(size: 10.5, weight: .semibold))
                                                .foregroundStyle(pal.success)
                                            Text(goal.answer)
                                                .font(.system(size: 12))
                                                .foregroundStyle(pal.textSecondary)
                                        }
                                        Spacer(minLength: 0)
                                    }
                                }

                                if !goal.ask.isEmpty && goal.answer.isEmpty && !isClosed {
                                    let currentAnswer = goalAnswerDrafts[goal.id] ?? ""
                                    let canAnswer = !currentAnswer.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                                    HStack(spacing: 7) {
                                        TextField(
                                            l10n.t("bots.goalAnswerPlaceholder"),
                                            text: Binding(
                                                get: { goalAnswerDrafts[goal.id] ?? "" },
                                                set: { goalAnswerDrafts[goal.id] = $0 }
                                            )
                                        )
                                        .font(.system(size: 12.5))
                                        .foregroundStyle(pal.text)
                                        .padding(.horizontal, 10)
                                        .frame(height: 34)
                                        .background(
                                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                                .fill(pal.surface)
                                                .overlay(RoundedRectangle(cornerRadius: 9, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                                        )

                                        Button(l10n.t("bots.goalAnswerSubmit")) {
                                            let trimmed = currentAnswer.trimmingCharacters(in: .whitespacesAndNewlines)
                                            guard !trimmed.isEmpty else { return }
                                            Task {
                                                let ok = await store.changeBotGoal(
                                                    botID: bot.id,
                                                    change: BotGoalChange(action: "answer", id: goal.id, text: trimmed),
                                                    toastTitle: l10n.t("bots.toastGoalAnswered")
                                                )
                                                if ok {
                                                    goalAnswerDrafts.removeValue(forKey: goal.id)
                                                }
                                            }
                                        }
                                        .font(.system(size: 11.5, weight: .semibold))
                                        .foregroundStyle(pal.primaryText)
                                        .padding(.horizontal, 11)
                                        .frame(height: 34)
                                        .background(
                                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                                .fill(pal.primaryBg.opacity(canAnswer ? 1 : 0.4))
                                        )
                                        .disabled(!canAnswer)
                                        .buttonStyle(.plain)
                                    }
                                }
                            }
                            .padding(10)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(
                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                    .fill(goal.answer.isEmpty && !goal.ask.isEmpty ? pal.warningBg : pal.surfaceMuted)
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                                            .strokeBorder(goal.answer.isEmpty && !goal.ask.isEmpty ? pal.warningBorder : pal.borderSubtle, lineWidth: 1)
                                    )
                            )
                        }
                        if !goal.skill.isEmpty {
                            VStack(alignment: .leading, spacing: 6) {
                                Text(l10n.t("bots.skillProposalTitle"))
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(pal.text)
                                Text(goal.skill)
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(pal.textSecondary)
                                    .lineLimit(3)
                                HStack(spacing: 8) {
                                    Button(l10n.t("bots.acceptSkill")) {
                                        Task { await store.changeBotGoal(botID: bot.id, change: BotGoalChange(action: "accept", id: goal.id, text: goal.skill)) }
                                    }
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(pal.primaryText)
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 5)
                                    .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.primaryBg))
                                    .buttonStyle(.plain)

                                    Button(l10n.t("bots.dismissSkill")) {
                                        Task { await store.changeBotGoal(botID: bot.id, change: BotGoalChange(action: "dismiss", id: goal.id, text: goal.skill)) }
                                    }
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(pal.textSecondary)
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 5)
                                    .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.surfaceMuted))
                                    .buttonStyle(.plain)
                                }
                            }
                            .padding(10)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(RoundedRectangle(cornerRadius: 10, style: .continuous).fill(pal.surfaceMuted))
                        }
                        HStack(spacing: 8) {
                            Spacer()
                            if isClosed {
                                Button(l10n.t("inbox.delete")) {
                                    Task { await store.changeBotGoal(botID: bot.id, change: BotGoalChange(action: "remove", id: goal.id)) }
                                }
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(pal.danger)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.dangerBg))
                                .buttonStyle(.plain)
                            } else {
                                Button(l10n.t(goal.status == "paused" ? "bots.resume" : "bots.pause")) {
                                    let act = goal.status == "paused" ? "resume" : "pause"
                                    Task { await store.changeBotGoal(botID: bot.id, change: BotGoalChange(action: act, id: goal.id)) }
                                }
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(
                                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                                        .fill(pal.surface)
                                        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                                )
                                .buttonStyle(.plain)

                                Button(l10n.t("bots.stopGoal")) {
                                    Task { await store.changeBotGoal(botID: bot.id, change: BotGoalChange(action: "stop", id: goal.id)) }
                                }
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(pal.textSecondary)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.surfaceMuted))
                                .buttonStyle(.plain)
                            }
                        }
                    }
                    .padding(13)
                    .background(surfaceCard)
                }

                // Automations
                HStack {
                    sectionHeader(l10n.tf("bots.automationsCount", ["count": "\(bot.automations.count)"]))
                    Spacer()
                    Button("+ \(l10n.t("bots.newAutomation"))") {
                        showNewAutomationSheet = true
                    }
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(pal.textSecondary)
                }
                if bot.automations.isEmpty {
                    insetEmpty(l10n.t("bots.noAutomations"))
                } else {
                    VStack(spacing: 0) {
                        ForEach(Array(bot.automations.enumerated()), id: \.element.id) { idx, auto in
                            HStack(spacing: 10) {
                                VStack(alignment: .leading, spacing: 3) {
                                    HStack(spacing: 5) {
                                        Text(auto.trigger)
                                            .font(.system(size: 10, weight: .semibold))
                                            .foregroundStyle(pal.textSecondary)
                                            .padding(.horizontal, 6)
                                            .padding(.vertical, 2)
                                            .background(Capsule().fill(pal.surfaceMuted))
                                        if auto.silentWhenOK {
                                            Text(l10n.t("bots.silentWhenOKBadge"))
                                                .font(.system(size: 9.5, weight: .semibold))
                                                .foregroundStyle(pal.textMuted)
                                                .padding(.horizontal, 5.5)
                                                .padding(.vertical, 2)
                                                .background(Capsule().fill(pal.surfaceMuted))
                                        }
                                        Text(auto.title)
                                            .font(.system(size: 13, weight: .semibold))
                                            .foregroundStyle(pal.text)
                                            .lineLimit(1)
                                    }
                                    Text(auto.lastRun.isEmpty ? auto.schedule : "\(auto.schedule) · \(auto.lastRun)")
                                        .font(.system(size: 11, design: .monospaced))
                                        .foregroundStyle(pal.textMuted)
                                        .lineLimit(1)
                                }
                                Spacer(minLength: 4)
                                Button(l10n.t("bots.edit")) {
                                    editingAutomation = auto
                                }
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(pal.textSecondary)
                                .buttonStyle(.plain)

                                Button(l10n.t("bots.runNow")) {
                                    Task { await store.runBotAutomation(botID: bot.id, autoID: auto.id, title: auto.title) }
                                }
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(pal.text)
                                .padding(.horizontal, 8)
                                .padding(.vertical, 5)
                                .background(
                                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                                        .fill(pal.surface)
                                        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                                )
                                .buttonStyle(.plain)

                                Toggle("", isOn: Binding(
                                    get: { auto.enabled },
                                    set: { _ in Task { await store.toggleBotAutomation(botID: bot.id, autoID: auto.id) } }
                                ))
                                .labelsHidden()
                                .tint(pal.primaryBg)
                            }
                            .padding(.horizontal, 14)
                            .padding(.vertical, 11)
                            .contentShape(Rectangle())
                            .onTapGesture {
                                editingAutomation = auto
                            }
                            .contextMenu {
                                Button {
                                    editingAutomation = auto
                                } label: {
                                    Label(l10n.t("bots.edit"), systemImage: "pencil")
                                }
                                Button(role: .destructive) {
                                    pendingDeleteAutomation = auto
                                } label: {
                                    Label(l10n.t("inbox.delete"), systemImage: "trash")
                                }
                            }

                            if idx < bot.automations.count - 1 {
                                Rectangle().fill(pal.borderSubtle).frame(height: 1).padding(.horizontal, 14)
                            }
                        }
                    }
                    .background(surfaceCard)
                }

                // Recent Activity
                if !bot.activity.isEmpty {
                    sectionHeader(l10n.t("bots.activityTitle"))
                    VStack(alignment: .leading, spacing: 10) {
                        ForEach(bot.activity.prefix(8)) { entry in
                            VStack(alignment: .leading, spacing: 2) {
                                HStack(spacing: 6) {
                                    Circle()
                                        .fill(entry.status == "warn" ? pal.warning : (entry.status == "error" ? pal.danger : pal.success))
                                        .frame(width: 6, height: 6)
                                    Text(entry.trigger)
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(pal.text)
                                    Spacer()
                                    Text(entry.timeText)
                                        .font(.system(size: 10.5, design: .monospaced))
                                        .foregroundStyle(pal.textMuted)
                                }
                                Text(entry.summary)
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(pal.textSecondary)
                                    .padding(.leading, 12)
                            }
                        }
                    }
                    .padding(13)
                    .background(surfaceCard)
                }
            }
            .padding(.horizontal, 16)
            .padding(.top, 14)
            .padding(.bottom, 36)
        }
    }

    private func workerCard(_ worker: BotWorker, bot: BotModel) -> some View {
        Button {
            store.openBotWorker(botID: bot.id, workerID: worker.id, tab: .diff)
        } label: {
            VStack(alignment: .leading, spacing: 7) {
                HStack {
                    HStack(spacing: 5) {
                        Image(systemName: "arrow.triangle.branch")
                            .font(.system(size: 11))
                        Text("\(worker.repoName) · \(worker.branch)")
                            .font(.system(size: 11, design: .monospaced))
                            .lineLimit(1)
                    }
                    .foregroundStyle(pal.textSecondary)
                    Spacer()
                    let isReady = worker.status == "ready"
                    Text(isReady ? l10n.t("status.ready") : l10n.t("status.running"))
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(isReady ? pal.success : pal.textSecondary)
                        .padding(.horizontal, 7.5)
                        .padding(.vertical, 3)
                        .background(Capsule().fill(isReady ? pal.successBg : pal.surfaceMuted))
                }

                Text(worker.title)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(pal.text)
                    .multilineTextAlignment(.leading)

                if !worker.summary.isEmpty {
                    Text(worker.summary)
                        .font(.system(size: 12))
                        .foregroundStyle(pal.textSecondary)
                        .lineLimit(2)
                        .multilineTextAlignment(.leading)
                }

                HStack {
                    CoveDiffSquares(added: worker.added, deleted: worker.removed)
                    HStack(spacing: 4) {
                        Text("+\(worker.added)").foregroundStyle(pal.success)
                        Text("-\(worker.removed)").foregroundStyle(pal.danger)
                    }
                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    if worker.filesCount > 0 {
                        Text(l10n.tf("diff.filesCount", ["count": "\(worker.filesCount)"]))
                            .font(.system(size: 11))
                            .foregroundStyle(pal.textMuted)
                    }
                    Spacer()
                    Text(l10n.t("detail.reviewDiff"))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(pal.text)
                }
                .padding(.top, 2)
            }
            .padding(12)
            .background(surfaceCard)
        }
        .buttonStyle(.plain)
    }

    // MARK: - Tab 3: Config (Connectors, Memory/SOUL, Security)

    private func configBody(_ bot: BotModel) -> some View {
        VStack(spacing: 0) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(BotConfigSection.allCases) { sec in
                        let selected = configSection == sec
                        Button {
                            configSection = sec
                        } label: {
                            Text(configSectionLabel(sec, bot: bot))
                                .font(.system(size: 11.5, weight: selected ? .semibold : .medium))
                                .foregroundStyle(selected ? pal.primaryText : pal.textSecondary)
                                .padding(.horizontal, 12)
                                .frame(height: 28)
                                .background(
                                    Capsule()
                                        .fill(selected ? pal.primaryBg : pal.surface)
                                        .overlay(Capsule().strokeBorder(selected ? Color.clear : pal.border, lineWidth: 1))
                                )
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
            }
            .background(pal.stage)
            .overlay(alignment: .bottom) {
                Rectangle().fill(pal.borderSubtle).frame(height: 1)
            }

            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 14) {
                    switch configSection {
                    case .profile:
                        profileConfig(bot)
                    case .connectors:
                        connectorsConfig(bot)
                    case .memory:
                        memoryConfig(bot)
                    case .security:
                        securityConfig(bot)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 14)
                .padding(.bottom, 36)
            }
        }
    }

    @ViewBuilder
    private func profileConfig(_ bot: BotModel) -> some View {
        sectionHeader(l10n.t("bots.profileCardTitle"))
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 12) {
                BotMascotAvatarView(avatarSpec: bot.avatar, size: 54, paused: bot.paused)
                VStack(alignment: .leading, spacing: 3) {
                    Text(bot.name)
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(pal.text)
                    Text(bot.providerEnum.displayName)
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                    Text(bot.model.isEmpty ? l10n.t("bots.modelDefault") : bot.model)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                }
                Spacer(minLength: 4)
            }

            CovePrimaryButton(l10n.t("bots.editProfile"), systemImage: "slider.horizontal.3") {
                showEditProfileSheet = true
            }
        }
        .padding(14)
        .background(surfaceCard)
    }

    @ViewBuilder
    private func connectorsConfig(_ bot: BotModel) -> some View {
        HStack {
            sectionHeader(l10n.tf("bots.connectorsCount", ["count": "\(bot.connectors.count)"]))
            Spacer()
            Button("+ \(l10n.t("bots.addConnector"))") {
                showAddConnectorSheet = true
            }
            .font(.system(size: 12, weight: .medium))
            .foregroundStyle(pal.textSecondary)
        }
        if bot.connectors.isEmpty {
            insetEmpty(l10n.t("bots.noConnectors"))
        } else {
            VStack(spacing: 0) {
                ForEach(Array(bot.connectors.enumerated()), id: \.element.id) { idx, conn in
                    let statusText = store.connectorStatusMessage(botID: bot.id, kind: conn.kind, connectorID: conn.connectorID)
                    let isStatusErr = statusText.map {
                        let lo = $0.lowercased()
                        return lo.contains("err") || lo.contains("fail") || lo.contains("disconnect") || lo.contains("denied") || lo.contains("invalid")
                    } ?? false
                    HStack(spacing: 11) {
                        BotConnectorIconView(kind: conn.kind, size: 36)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(conn.displayName)
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                            if !conn.target.isEmpty {
                                Text(conn.target)
                                    .font(.system(size: 11, design: .monospaced))
                                    .foregroundStyle(pal.textMuted)
                                    .lineLimit(1)
                            }
                            if let statusText {
                                Text(statusText)
                                    .font(.system(size: 11))
                                    .foregroundStyle(isStatusErr ? pal.danger : pal.textSecondary)
                                    .lineLimit(2)
                            }
                        }
                        Spacer()
                        Toggle("", isOn: Binding(
                            get: { conn.enabled },
                            set: { _ in Task { await store.toggleBotConnector(botID: bot.id, connector: conn) } }
                        ))
                        .labelsHidden()
                        .tint(pal.primaryBg)
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 11)
                    .contentShape(Rectangle())
                    .onTapGesture {
                        editingConnector = conn
                    }
                    .contextMenu {
                        Button {
                            editingConnector = conn
                        } label: {
                            Label(l10n.t("bots.edit"), systemImage: "pencil")
                        }
                        Button(role: .destructive) {
                            pendingRemoveConnector = conn
                        } label: {
                            Label(l10n.t("inbox.delete"), systemImage: "trash")
                        }
                    }

                    if idx < bot.connectors.count - 1 {
                        Rectangle().fill(pal.borderSubtle).frame(height: 1).padding(.horizontal, 14)
                    }
                }
            }
            .background(surfaceCard)
        }
        insetEmpty(l10n.t("bots.keychainHint"))
    }

    @ViewBuilder
    private func memoryConfig(_ bot: BotModel) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(BotMemoryFileTab.allCases) { tab in
                    let selected = memoryFileTab == tab
                    Button {
                        memoryFileTab = tab
                    } label: {
                        Text(tab == .memory ? "MEMORY.md (\(bot.memories.count))" : tab.fileName)
                            .font(.system(size: 11.5, weight: selected ? .semibold : .medium, design: .monospaced))
                            .foregroundStyle(selected ? pal.primaryText : pal.textSecondary)
                            .padding(.horizontal, 10)
                            .frame(height: 28)
                            .background(
                                Capsule()
                                    .fill(selected ? pal.primaryBg : pal.surface)
                                    .overlay(Capsule().strokeBorder(selected ? Color.clear : pal.border, lineWidth: 1))
                            )
                    }
                    .buttonStyle(.plain)
                }
            }
        }

        if memoryFileTab == .memory {
            if bot.memories.isEmpty {
                insetEmpty(l10n.t("bots.noMemories"))
            } else {
                VStack(spacing: 0) {
                    ForEach(Array(bot.memories.enumerated()), id: \.element.id) { idx, entry in
                        HStack(alignment: .top, spacing: 10) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(entry.date)
                                    .font(.system(size: 10.5, design: .monospaced))
                                    .foregroundStyle(pal.textMuted)
                                Text(entry.fact)
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(pal.text)
                            }
                            Spacer()
                            HStack(spacing: 10) {
                                Button(l10n.t("bots.edit")) {
                                    editingMemory = entry
                                }
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(pal.textSecondary)
                                .buttonStyle(.plain)

                                Button(l10n.t("bots.forget")) {
                                    pendingForgetMemory = entry
                                }
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(pal.danger)
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(12)

                        if idx < bot.memories.count - 1 {
                            Rectangle().fill(pal.borderSubtle).frame(height: 1).padding(.horizontal, 12)
                        }
                    }
                }
                .background(surfaceCard)
            }

            HStack(spacing: 8) {
                CovePrimaryButton("+ \(l10n.t("bots.addMemory"))") {
                    showAddMemorySheet = true
                }
                .frame(maxWidth: .infinity)

                Button(l10n.t("bots.tidyMemory")) {
                    Task { await store.tidyBotMemory(botID: bot.id) }
                }
                .font(.system(size: 12.5, weight: .semibold))
                .foregroundStyle(pal.text)
                .padding(.horizontal, 11)
                .frame(height: 36)
                .background(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(pal.surface)
                        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                )
                .buttonStyle(.plain)

                Button(l10n.t("bots.undoTidy")) {
                    Task { await store.undoBotMemoryTidy(botID: bot.id) }
                }
                .font(.system(size: 12.5, weight: .medium))
                .foregroundStyle(pal.textSecondary)
                .padding(.horizontal, 10)
                .frame(height: 36)
                .background(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(pal.surface)
                        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                )
                .buttonStyle(.plain)
            }
        } else {
            let binding = memoryFileTab == .soul ? $soulDraft : $heartbeatDraft
            let isDirty = memoryFileTab == .soul ? (soulDraft != bot.soul) : (heartbeatDraft != bot.heartbeat)
            TextEditor(text: binding)
                .font(.system(size: 12, design: .monospaced))
                .foregroundStyle(pal.text)
                .scrollContentBackground(.hidden)
                .frame(minHeight: 150)
                .padding(10)
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(pal.codeBg)
                        .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                )

            HStack {
                if isDirty {
                    Text(l10n.t("bots.unsavedChanges"))
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(pal.warning)
                }
                Spacer()
                CovePrimaryButton(l10n.t("bots.saveToHost")) {
                    let patch = memoryFileTab == .soul
                        ? BotPatchDraft(soul: soulDraft)
                        : BotPatchDraft(heartbeat: heartbeatDraft)
                    Task { await store.patchBot(id: bot.id, patch: patch, toastTitle: l10n.t("bots.toastSaved")) }
                }
                .disabled(!isDirty)
                .opacity(isDirty ? 1 : 0.45)
            }
        }

        sectionHeader(l10n.t("bots.memoryUpkeep"))
        VStack(spacing: 0) {
            upkeepRow(title: l10n.t("bots.autoMemoryTitle"), desc: l10n.t("bots.autoMemoryDesc"), isOn: bot.autoMemory) {
                Task { await store.patchBot(id: bot.id, patch: BotPatchDraft(toggleUpkeep: "auto_memory")) }
            }
            Rectangle().fill(pal.borderSubtle).frame(height: 1).padding(.horizontal, 14)
            upkeepRow(title: l10n.t("bots.tidyUpTitle"), desc: l10n.t("bots.tidyUpDesc"), isOn: bot.tidyUp) {
                Task { await store.patchBot(id: bot.id, patch: BotPatchDraft(toggleUpkeep: "tidy_up")) }
            }
            Rectangle().fill(pal.borderSubtle).frame(height: 1).padding(.horizontal, 14)
            upkeepRow(title: l10n.t("bots.lookAroundTitle"), desc: l10n.t("bots.lookAroundDesc"), isOn: bot.lookAround) {
                Task { await store.patchBot(id: bot.id, patch: BotPatchDraft(toggleUpkeep: "look_around")) }
            }
        }
        .background(surfaceCard)
    }

    @ViewBuilder
    private func securityConfig(_ bot: BotModel) -> some View {
        let permOptions = store.permissionOptions(for: bot)

        sectionHeader(l10n.t("bots.allowedReposTitle"))
        VStack(alignment: .leading, spacing: 10) {
            Text(l10n.t("bots.allowedReposDesc"))
                .font(.system(size: 12))
                .foregroundStyle(pal.textSecondary)

            BotFlowWrap(spacing: 6) {
                ForEach(store.availableBotRepos, id: \.self) { repo in
                    let on = bot.allowedRepos.contains(repo)
                    Button {
                        var next = bot.allowedRepos
                        if on { next.removeAll { $0 == repo } }
                        else { next.append(repo) }
                        Task { await store.patchBot(id: bot.id, patch: BotPatchDraft(allowedRepos: next)) }
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: on ? "checkmark" : "plus")
                                .font(.system(size: 10, weight: .bold))
                                .foregroundStyle(on ? pal.success : pal.textMuted)
                            Text(repo)
                                .font(.system(size: 12, weight: on ? .semibold : .medium))
                                .foregroundStyle(on ? pal.text : pal.textSecondary)
                                .lineLimit(1)
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                        .background(
                            Capsule()
                                .fill(on ? pal.surfaceMuted : pal.surface)
                                .overlay(Capsule().strokeBorder(on ? pal.borderStrong : pal.border, lineWidth: 1))
                        )
                    }
                    .buttonStyle(.plain)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(13)
        .background(surfaceCard)

        sectionHeader(l10n.t("bots.permissionModeTitle"))
        LazyVGrid(columns: [GridItem(.flexible()), GridItem(.flexible())], spacing: 8) {
            ForEach(permOptions) { opt in
                let selected = bot.permissionMode.caseInsensitiveCompare(opt.id) == .orderedSame
                let label = store.permissionDisplayLabel(for: opt)
                Button {
                    Task {
                        await store.patchBot(
                            id: bot.id,
                            patch: BotPatchDraft(permissionMode: opt.id),
                            toastTitle: l10n.t("bots.toastPermUpdated")
                        )
                    }
                } label: {
                    Text(label)
                        .font(.system(size: 12, weight: selected ? .semibold : .medium))
                        .foregroundStyle(selected ? pal.primaryText : (opt.danger ? pal.danger : pal.text))
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                        .padding(.horizontal, 8)
                        .frame(maxWidth: .infinity)
                        .frame(height: 36)
                        .background(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .fill(selected ? pal.primaryBg : pal.surface)
                                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(selected ? Color.clear : pal.border, lineWidth: 1))
                        )
                }
                .buttonStyle(.plain)
            }
        }
        .padding(13)
        .background(surfaceCard)

        HStack {
            sectionHeader(l10n.t("bots.whoCanAskTitle"))
            Spacer()
            Button("+ \(l10n.t("bots.addCaller"))") {
                showAddCallerSheet = true
            }
            .font(.system(size: 12, weight: .medium))
            .foregroundStyle(pal.textSecondary)
        }
        VStack(spacing: 0) {
            if bot.whoCanAsk.isEmpty {
                Text(l10n.t("bots.onlyOwnerAllowed"))
                    .font(.system(size: 12))
                    .foregroundStyle(pal.textMuted)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(14)
            } else {
                ForEach(Array(bot.whoCanAsk.enumerated()), id: \.element.id) { idx, user in
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(user.name)
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(pal.text)
                            let meta = [user.source, user.channel].filter { !$0.isEmpty }.joined(separator: " · ")
                            if !meta.isEmpty {
                                Text(meta)
                                    .font(.system(size: 11))
                                    .foregroundStyle(pal.textMuted)
                            }
                        }
                        Spacer()
                        let isOwner = user.role.caseInsensitiveCompare("owner") == .orderedSame
                        Text(isOwner ? l10n.t("bots.roleOwner") : l10n.t("bots.roleMember"))
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(isOwner ? pal.success : pal.textSecondary)
                            .padding(.horizontal, 8)
                            .padding(.vertical, 3)
                            .background(Capsule().fill(isOwner ? pal.successBg : pal.surfaceMuted))
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 11)

                    if idx < bot.whoCanAsk.count - 1 {
                        Rectangle().fill(pal.borderSubtle).frame(height: 1).padding(.horizontal, 14)
                    }
                }
            }
        }
        .background(surfaceCard)

        let hasExtraCallers = bot.whoCanAsk.contains { $0.role.caseInsensitiveCompare("owner") != .orderedSame }
        if hasExtraCallers {
            Button(l10n.t("bots.keepOnlyOwner")) {
                Task { await store.keepOnlyBotOwner(botID: bot.id) }
            }
            .font(.system(size: 12.5, weight: .semibold))
            .foregroundStyle(pal.danger)
            .frame(maxWidth: .infinity)
            .frame(height: 36)
            .background(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .fill(pal.surface)
                    .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
            )
            .buttonStyle(.plain)
        }

        HStack(spacing: 10) {
            Button {
                Task { await store.toggleBotPause(id: bot.id) }
            } label: {
                Text(l10n.t(bot.paused ? "bots.resume" : "bots.pause"))
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(pal.text)
                    .frame(maxWidth: .infinity)
                    .frame(height: 40)
                    .background(
                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                            .fill(pal.surface)
                            .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                    )
            }
            .buttonStyle(.plain)

            Button {
                confirmDeleteBot = true
            } label: {
                Text(l10n.t("bots.deleteBot"))
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(pal.danger)
                    .padding(.horizontal, 16)
                    .frame(height: 40)
                    .background(RoundedRectangle(cornerRadius: 11, style: .continuous).fill(pal.dangerBg))
            }
            .buttonStyle(.plain)
        }
    }

    // MARK: - Helpers

    private func configSectionLabel(_ sec: BotConfigSection, bot: BotModel) -> String {
        switch sec {
        case .profile: l10n.t("bots.cfgProfile")
        case .connectors: l10n.tf("bots.cfgConnectors", ["count": "\(bot.connectors.count)"])
        case .memory: l10n.t("bots.cfgMemory")
        case .security: l10n.t("bots.cfgSecurity")
        }
    }

    private func goalModeLabel(_ mode: String) -> String {
        switch mode {
        case "passive": l10n.t("bots.goalPassive")
        case "auto": l10n.t("bots.goalAuto")
        default: l10n.t("bots.goalSuggest")
        }
    }

    private func goalStatusLabel(_ goal: BotGoal) -> String {
        if !goal.runID.isEmpty { return l10n.t("status.running") }
        switch goal.status {
        case "paused": return l10n.t("bots.statusPaused")
        case "stopped": return l10n.t("bots.goalStopped")
        case "done": return l10n.t("status.ready")
        default: return l10n.t("bots.goalActive")
        }
    }

    private func upkeepRow(title: String, desc: String, isOn: Bool, onToggle: @escaping () -> Void) -> some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title).font(.system(size: 13, weight: .semibold)).foregroundStyle(pal.text)
                Text(desc).font(.system(size: 11.5)).foregroundStyle(pal.textMuted)
            }
            Spacer()
            Toggle("", isOn: Binding(get: { isOn }, set: { _ in onToggle() }))
                .labelsHidden()
                .tint(pal.primaryBg)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 11)
    }

    private func sectionHeader(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(pal.textMuted)
            .padding(.horizontal, 4)
    }

    private func insetEmpty(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 12))
            .foregroundStyle(pal.textMuted)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(12)
            .background(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(pal.surfaceMuted)
                    .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
            )
    }

    private var surfaceCard: some View {
        RoundedRectangle(cornerRadius: 16, style: .continuous)
            .fill(pal.surface)
            .overlay(RoundedRectangle(cornerRadius: 16, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
            .shadow(color: .black.opacity(pal.isDark ? 0.25 : 0.04), radius: 5, y: 2)
    }
}
