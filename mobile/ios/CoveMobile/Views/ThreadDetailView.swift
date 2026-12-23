import CoreTransferable
import ImageIO
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers
import UIKit

/// Thread Detail Workspace: Segmented toggle between Chat transcript and Unified Diff,
/// collapsible Reasoning/Plan/Tools, inline Approval Gate, PopoverUp Permission Menu,
/// removable `@file` chips, and floating Scroll-to-Bottom pill.
public struct ThreadDetailView: View {
    private struct ToolID: Hashable {
        let turnID: String
        let toolID: String
    }

    private struct QuestionAnchor: Hashable {
        let id: String
    }

    @Bindable var store: CoveStore
    public let threadID: String

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var expandedReasoningIDs: Set<String> = []
    @State private var expandedPlanIDs: Set<String> = []
    @State private var expandedToolIDs: Set<ToolID> = []
    @State private var expandedHookIDs: Set<ToolID> = []
    @State private var activityDisclosure = ActivityDisclosure()
    @State private var showScrollToBottomPill = false
    @State private var showPhotoPicker = false
    @State private var showFilePicker = false
    @State private var selectedPhoto: PhotosPickerItem?
    @State private var loadingAttachment = false
    @State private var previewFileItem: PreviewedFileItem?
    @State private var shareFileItem: PreviewedFileItem?
    @State private var downloadingFileIDs: Set<String> = []
    @State private var fileErrorMessage: String?
    @State private var showPRSheet = false
    @State private var showCreatePRSheet = false
    @State private var pendingCreatePR = false
    @State private var showFileBrowser = false
    @State private var showReviewNotes = false
    @State private var showTerminal = false
    @FocusState private var composerFocused: Bool

    public init(store: CoveStore, threadID: String) {
        self.store = store
        self.threadID = threadID
    }

    private var thread: AgentThread? {
        store.thread(id: threadID)
    }

    public var body: some View {
        Group {
            if let thread {
                VStack(spacing: 0) {
                    headerBar(thread)

                    CoveConnectionBanner(state: store.connectionState) {
                        Task { await store.reconnectNow() }
                    }

                    ZStack(alignment: .bottom) {
                        if store.detailTab == .chat {
                            chatBody(thread)
                        } else {
                            DiffReviewView(store: store, thread: thread)
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
                .animation(CoveMotion.panel, value: store.connectionState)
                .background(pal.background.ignoresSafeArea())
            } else {
                ContentUnavailableView(l10n.t("detail.notFound"), systemImage: "bubble.left.and.exclamationmark.bubble.right")
            }
        }
        .enableNativePopGesture()
        .toolbar(.hidden, for: .navigationBar)
        .sheet(item: $previewFileItem) { item in
            CoveQuickLookPreview(url: item.url)
                .ignoresSafeArea()
        }
        .sheet(item: $shareFileItem) { item in
            CoveActivityShareSheet(url: item.url)
                .presentationDetents([.medium, .large])
        }
        .sheet(isPresented: $showPRSheet, onDismiss: {
            if pendingCreatePR {
                pendingCreatePR = false
                showCreatePRSheet = true
            }
        }) {
            ThreadPRSheet(
                store: store,
                threadID: threadID,
                onRequestCreatePR: {
                    pendingCreatePR = true
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationCornerRadius(24)
        }
        .sheet(isPresented: $showCreatePRSheet) {
            if let thread {
                CreatePRSheet(store: store, thread: thread)
                    .presentationDetents([.medium, .large])
                    .presentationDragIndicator(.visible)
                    .presentationCornerRadius(24)
            }
        }
        .onChange(of: store.supportsPRGitActions) { _, allowed in
            if !allowed {
                showPRSheet = false
                showCreatePRSheet = false
                pendingCreatePR = false
            }
        }
        .sheet(isPresented: $showFileBrowser) {
            ThreadFileBrowserSheet(store: store, threadID: threadID)
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
                .presentationCornerRadius(24)
        }
        .sheet(isPresented: $showReviewNotes) {
            ReviewNotesSheet(store: store, threadID: threadID)
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
                .presentationCornerRadius(24)
        }
        .fullScreenCover(isPresented: $showTerminal) {
            RemoteTerminalSheet(store: store, threadID: threadID)
        }
        .alert(
            l10n.t("file.download"),
            isPresented: Binding(
                get: { fileErrorMessage != nil },
                set: { if !$0 { fileErrorMessage = nil } }
            )
        ) {
            Button(l10n.t("common.ok"), role: .cancel) { fileErrorMessage = nil }
        } message: {
            Text(fileErrorMessage ?? "")
        }
        .photosPicker(isPresented: $showPhotoPicker, selection: $selectedPhoto, matching: .images, preferredItemEncoding: .compatible)
        .onChange(of: selectedPhoto) { _, item in
            guard let item else { return }
            importAttachment {
                guard let photo = try await item.loadTransferable(type: PickedAttachment.self) else {
                    throw CocoaError(.fileReadUnknown)
                }
                return photo
            }
            selectedPhoto = nil
        }
        .fileImporter(isPresented: $showFilePicker, allowedContentTypes: [.item]) { result in
            importAttachment {
                let url = try result.get()
                return try await Task.detached {
                    let scoped = url.startAccessingSecurityScopedResource()
                    defer { if scoped { url.stopAccessingSecurityScopedResource() } }
                    return try PickedAttachment.read(url)
                }.value
            }
        }
    }

    private func headerBar(_ thread: AgentThread) -> some View {
        VStack(spacing: 10) {
            HStack(spacing: 8) {
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "chevron.left")
                        .font(.system(size: 18, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .frame(width: 36, height: 36)
                        .contentShape(Rectangle())
                }
                .buttonStyle(CovePressButtonStyle(pressedScale: 0.92))
                .accessibilityLabel(l10n.t("detail.back"))

                VStack(alignment: .leading, spacing: 1.5) {
                    Text(thread.title)
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .lineLimit(1)
                    HStack(spacing: 5) {
                        let dotColor: Color = switch store.connectionState {
                        case .live: pal.success
                        case .reconnecting: pal.warning
                        case .offline: pal.danger
                        case .disconnected: pal.borderStrong
                        }
                        Circle()
                            .fill(dotColor)
                            .frame(width: 6, height: 6)
                        Text("\(thread.repoName) · \(thread.branch) · \(thread.provider.displayName) \(thread.model)")
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 6)

                if store.isLiveMode, let hostProfile = store.host,
                   hostProfile.supportsFiles || hostProfile.supportsReviewNotes || hostProfile.supportsTerminals {
                    Menu {
                        if hostProfile.supportsFiles {
                            Button(l10n.t("files.browseTitle"), systemImage: "folder") {
                                showFileBrowser = true
                            }
                        }
                        if hostProfile.supportsReviewNotes {
                            Button(l10n.t("notes.title"), systemImage: "note.text") {
                                showReviewNotes = true
                            }
                        }
                        if hostProfile.supportsTerminals {
                            Button(l10n.t("terminal.title"), systemImage: "terminal") {
                                showTerminal = true
                            }
                        }
                    } label: {
                        Image(systemName: "ellipsis.circle")
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(pal.textSecondary)
                            .frame(width: 30, height: 30)
                            .background(Circle().fill(pal.surfaceMuted))
                    }
                    .buttonStyle(CovePressButtonStyle(pressedScale: 0.92))
                    .accessibilityLabel(l10n.t("detail.moreActions"))
                }

                if store.supportsPRGitActions, thread.workspace != "quick" {
                    if thread.prNumber != nil {
                        Button {
                            showPRSheet = true
                        } label: {
                            CoveStatusPill(status: thread.status, prNumber: thread.prNumber)
                        }
                        .buttonStyle(CovePressButtonStyle(pressedScale: 0.95))
                        .accessibilityLabel(l10n.t("pr.title"))
                    } else {
                        Button {
                            showPRSheet = true
                        } label: {
                            Image(systemName: "arrow.triangle.pull")
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(pal.textSecondary)
                                .frame(width: 30, height: 30)
                                .background(Circle().fill(pal.surfaceMuted))
                        }
                        .buttonStyle(CovePressButtonStyle(pressedScale: 0.92))
                        .accessibilityLabel(l10n.t("pr.title"))

                        CoveStatusPill(status: thread.status, prNumber: thread.prNumber)
                    }
                } else {
                    CoveStatusPill(status: thread.status, prNumber: thread.prNumber)
                }
            }

            if let usage = thread.contextUsage {
                let contextText = coveFormatContextUsage(used: usage.used, window: usage.window, l10n: l10n)
                if !contextText.isEmpty {
                    HStack {
                        Text(contextText)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                            .padding(.horizontal, 9)
                            .padding(.vertical, 4)
                            .background(Capsule().fill(pal.surfaceMuted))
                        Spacer(minLength: 0)
                    }
                }
            }

            CoveSegmented(
                options: DetailTab.allCases,
                selection: $store.detailTab
            ) { tab in
                switch tab {
                case .chat: l10n.t("detail.tabChat")
                case .diff: l10n.tf("detail.tabDiff", ["count": "\(thread.diffs.count)"])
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
        .contentShape(Rectangle())
        .simultaneousGesture(
            TapGesture().onEnded {
                if composerFocused {
                    dismissComposerFocus()
                }
            }
        )
    }

    private func chatBody(_ thread: AgentThread) -> some View {
        let lastAssistantID = thread.messages.last(where: { $0.role == .assistant })?.id
        let lastMessage = thread.messages.last
        let questions = thread.messages.flatMap { $0.questions ?? [] }
        let unplacedQuestions = thread.messages.flatMap(\.unplacedQuestions)

        return ScrollViewReader { proxy in
            ScrollView(showsIndicators: false) {
                LazyVStack(alignment: .leading, spacing: 16) {
                    ForEach(thread.messages) { turn in
                        if turn.role == .user {
                            userBubble(turn, threadID: thread.id)
                        } else {
                            assistantTurnView(turn, thread: thread, isLastAssistant: turn.id == lastAssistantID)
                        }
                    }

                    ForEach(unplacedQuestions) { question in
                        questionCard(question, threadID: thread.id)
                        if let text = question.after_text, !text.isEmpty {
                            CoveMarkdownView(text, baseFontSize: 14.5)
                        }
                    }

                    // Synced inline Approval Gates for this thread
                    ForEach(store.approvals(for: thread.id)) { gate in
                        if gate.isPending {
                            ApprovalGateHeroCard(gate: gate) { decision in
                                Task {
                                    await store.resolveApprovalWithAuth(id: gate.id, decision: decision)
                                }
                            }
                        } else {
                            ResolvedApprovalBar(gate: gate)
                        }
                    }

                    // Bottom sentinel sits AFTER breathing space so scrolling to it
                    // always reveals the full last message cleanly above the composer.
                    Color.clear
                        .frame(height: 16)
                        .id("chat-bottom-anchor")
                        .onAppear {
                            withAnimation(CoveMotion.panel) {
                                showScrollToBottomPill = false
                            }
                        }
                        .onDisappear {
                            withAnimation(CoveMotion.panel) {
                                showScrollToBottomPill = true
                            }
                        }
                }
                .padding(.horizontal, 15)
                .padding(.top, 16)
            }
            .defaultScrollAnchor(.bottom)
            .scrollDismissesKeyboard(.interactively)
            .contentShape(Rectangle())
            .simultaneousGesture(
                TapGesture().onEnded {
                    if composerFocused {
                        dismissComposerFocus()
                    }
                }
            )
            .safeAreaInset(edge: .bottom, spacing: 0) {
                // Using safeAreaInset lets SwiftUI automatically reserve the exact live
                // height of the floating composer (even with chips or multi-line input)
                // so scroll-to-bottom never lands behind the input box.
                composerDock(thread: thread)
                    .overlay(alignment: .top) {
                        if showScrollToBottomPill {
                            Button {
                                scrollToBottom(proxy: proxy, animated: true)
                            } label: {
                                HStack(spacing: 5) {
                                    Image(systemName: "arrow.down")
                                        .font(.system(size: 11, weight: .bold))
                                    Text(l10n.t("detail.scrollBottom"))
                                        .font(.system(size: 11.5, weight: .semibold))
                                }
                                .foregroundStyle(pal.text)
                                .padding(.horizontal, 13)
                                .frame(height: 32)
                                .background(
                                    Capsule()
                                        .fill(pal.surface)
                                        .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                                        .shadow(color: .black.opacity(pal.isDark ? 0.42 : 0.10), radius: 12, y: 4)
                                )
                            }
                            .buttonStyle(CovePressButtonStyle(pressedScale: 0.96))
                            .offset(y: -42)
                            .transition(.offset(y: 8).combined(with: .scale(scale: 0.94)).combined(with: .opacity))
                        }
                    }
            }
            .onAppear {
                scrollToBottom(proxy: proxy, animated: false, settle: true)
            }
            .onChange(of: questions.map(\.id)) { _, ids in
                guard let id = ids.last else { return }
                if unplacedQuestions.contains(where: { $0.id == id }) {
                    proxy.scrollTo("chat-bottom-anchor", anchor: .bottom)
                } else {
                    proxy.scrollTo(QuestionAnchor(id: id), anchor: .bottom)
                }
            }
            .onChange(of: thread.messages.count) { _, _ in
                scrollToBottom(proxy: proxy, animated: true, settle: true)
            }
            .onChange(of: lastMessage?.id) { _, _ in
                scrollToBottom(proxy: proxy, animated: false, settle: true)
            }
            .onChange(of: lastMessage) { previous, current in
                if previous?.id == current?.id, previous?.questions == current?.questions, !showScrollToBottomPill {
                    scrollToBottom(proxy: proxy, animated: false)
                }
            }
            .onChange(of: store.detailTab) { _, newTab in
                dismissComposerFocus()
                if newTab == .chat {
                    scrollToBottom(proxy: proxy, animated: false, settle: true)
                }
            }
            .onChange(of: composerFocused) { _, focused in
                if focused && !showScrollToBottomPill {
                    scrollToBottom(proxy: proxy, animated: true, settle: true)
                }
            }
        }
    }

    private func prose(_ blocks: [CoveMarkdownBlock], turn: ChatTurn, threadID: String) -> some View {
        CoveMarkdownView(
            blocks: blocks,
            compact: turn.role == .user,
            cache: store.imageCache,
            cacheKey: { image in
                ChatImageCache.cacheKey(threadID: threadID, messageID: turn.id, image: image)
            },
            onLinkTap: { url in
                if let file = turn.matchFile(for: url) {
                    openMessageFile(threadID: threadID, messageID: turn.id, file: file, shareOnly: false)
                    return .handled
                }
                if let scheme = url.scheme?.lowercased(),
                   scheme == "http" || scheme == "https" || scheme == "mailto" || scheme == "cove" {
                    return .systemAction
                }
                return .discarded
            }
        ) { image in
            await store.loadMessageImage(threadID: threadID, messageID: turn.id, image: image)
        }
    }

    @ViewBuilder
    private func fileCards(_ turn: ChatTurn, threadID: String) -> some View {
        let files = turn.cardFiles
        if !files.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                ForEach(files) { file in
                    CoveChatFileCard(
                        file: file,
                        isDownloading: downloadingFileIDs.contains(file.id),
                        onPreview: { openMessageFile(threadID: threadID, messageID: turn.id, file: file, shareOnly: false) },
                        onDownload: { openMessageFile(threadID: threadID, messageID: turn.id, file: file, shareOnly: true) }
                    )
                }
            }
        }
    }

    private func openMessageFile(threadID: String, messageID: String, file: ChatFile, shareOnly: Bool) {
        guard !downloadingFileIDs.contains(file.id) else { return }
        downloadingFileIDs.insert(file.id)
        Task {
            defer { downloadingFileIDs.remove(file.id) }
            do {
                let localURL = try await store.downloadMessageFile(threadID: threadID, messageID: messageID, file: file)
                if shareOnly {
                    shareFileItem = PreviewedFileItem(url: localURL)
                } else {
                    previewFileItem = PreviewedFileItem(url: localURL)
                }
            } catch {
                fileErrorMessage = l10n.tf("file.downloadFailed", ["name": file.name])
            }
        }
    }

    private func remainingImages(_ turn: ChatTurn, threadID: String, blocks: [CoveMarkdownBlock]) -> some View {
        let placed = Set(blocks.compactMap { block -> String? in
            if case .image(let image) = block { return image.id }
            return nil
        })
        return ForEach((turn.images ?? []).filter { !placed.contains($0.id) }) { image in
            ChatImagePreview(
                image: image,
                cacheKey: ChatImageCache.cacheKey(threadID: threadID, messageID: turn.id, image: image),
                cache: store.imageCache
            ) {
                await store.loadMessageImage(threadID: threadID, messageID: turn.id, image: image)
            }
        }
    }

    private func userBubble(_ turn: ChatTurn, threadID: String) -> some View {
        let blocks = CoveMarkdownParser.parse(turn.text, images: turn.images ?? [])
        return HStack {
            Spacer(minLength: 44)
            VStack(alignment: .leading, spacing: 5) {
                if let attached = turn.attachedSummary {
                    Text(attached)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                }
                if !turn.text.isEmpty {
                    prose(blocks, turn: turn, threadID: threadID)
                }
                remainingImages(turn, threadID: threadID, blocks: blocks)
                fileCards(turn, threadID: threadID)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 11)
            .background(
                UnevenRoundedRectangle(
                    topLeadingRadius: 18,
                    bottomLeadingRadius: 18,
                    bottomTrailingRadius: 5,
                    topTrailingRadius: 18,
                    style: .continuous
                )
                .fill(pal.surfaceMuted)
            )
        }
    }

    private func scrollToBottom(proxy: ScrollViewProxy, animated: Bool, settle: Bool = false) {
        let perform = {
            if animated {
                withAnimation(CoveMotion.panel) {
                    proxy.scrollTo("chat-bottom-anchor", anchor: .bottom)
                }
            } else {
                proxy.scrollTo("chat-bottom-anchor", anchor: .bottom)
            }
        }
        DispatchQueue.main.async(execute: perform)
        if settle {
            // Re-pin once after initial markdown layout finishes measuring tall messages.
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) {
                proxy.scrollTo("chat-bottom-anchor", anchor: .bottom)
            }
        }
    }

    private func assistantTurnView(_ turn: ChatTurn, thread: AgentThread, isLastAssistant: Bool) -> some View {
        let timeline = turn.timeline ?? []
        let images = turn.images ?? []
        let blocks = timeline.isEmpty ? CoveMarkdownParser.parse(turn.assistantProse, images: images) : []
        var sections: [String: [CoveMarkdownBlock]] = [:]
        for entry in timeline {
            if case .text(let text) = entry.content {
                sections[entry.id] = CoveMarkdownParser.parse(text, images: images)
            }
        }
        let latestActivityID = turn.latestActivityID

        return VStack(alignment: .leading, spacing: 10) {
            // Provider byline
            HStack(spacing: 7) {
                ProviderBrandIcon(provider: thread.provider, size: 14)
                Text(thread.provider.displayName)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(pal.textSecondary)

                if turn.isStreaming {
                    CoveSpinner(size: 10, lineWidth: 1.5)
                        .foregroundStyle(pal.textMuted)
                    CoveTextShimmer(l10n.t("detail.working"), font: .system(size: 11.5, weight: .medium))
                } else {
                    Text(thread.model)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                }
            }

            // Reasoning disclosure
            if timeline.isEmpty, let duration = turn.reasoningDuration, !turn.reasoningSteps.isEmpty {
                let isOpen = expandedReasoningIDs.contains(turn.id)
                VStack(alignment: .leading, spacing: 6) {
                    Button {
                        withAnimation(CoveMotion.disclosure) {
                            toggle(&expandedReasoningIDs, id: turn.id)
                        }
                    } label: {
                        HStack(spacing: 5) {
                            CoveAnimatedChevron(isExpanded: isOpen, size: 10.5)
                            Text(l10n.tf("detail.thoughtFor", ["duration": duration]))
                                .font(.system(size: 12, weight: .medium))
                        }
                        .foregroundStyle(pal.textMuted)
                        .padding(.vertical, 2)
                    }
                    .buttonStyle(.plain)

                    if isOpen {
                        VStack(alignment: .leading, spacing: 5) {
                            ForEach(Array(turn.reasoningSteps.enumerated()), id: \.offset) { idx, step in
                                Text("\(idx + 1). \(step)")
                                    .font(.system(size: 12))
                                    .foregroundStyle(pal.textSecondary)
                                    .lineSpacing(3)
                            }
                        }
                        .padding(.leading, 12)
                        .overlay(alignment: .leading) {
                            Rectangle()
                                .fill(pal.borderStrong)
                                .frame(width: 2)
                                .padding(.leading, 3)
                        }
                        .transition(.opacity.combined(with: .offset(y: -4)))
                    }
                }
            }

            // Plan checklist card
            if !turn.planSteps.isEmpty {
                let isOpen = expandedPlanIDs.contains(turn.id)
                let doneCount = turn.planSteps.filter { $0.status == .done }.count
                VStack(spacing: 0) {
                    Button {
                        withAnimation(CoveMotion.disclosure) {
                            toggle(&expandedPlanIDs, id: turn.id)
                        }
                    } label: {
                        HStack(spacing: 7) {
                            Image(systemName: "checklist")
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(pal.textSecondary)
                            Text(l10n.t("detail.plan"))
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(pal.text)
                            Text("\(doneCount)/\(turn.planSteps.count)")
                                .font(.system(size: 11, design: .monospaced))
                                .foregroundStyle(pal.textMuted)
                            Spacer()
                            CoveAnimatedChevron(isExpanded: isOpen, size: 10.5)
                                .foregroundStyle(pal.textMuted)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 10)
                    }
                    .buttonStyle(.plain)

                    if isOpen {
                        Rectangle().fill(pal.borderSubtle).frame(height: 1)
                        VStack(alignment: .leading, spacing: 8) {
                            ForEach(turn.planSteps) { step in
                                HStack(spacing: 8) {
                                    switch step.status {
                                    case .done:
                                        Image(systemName: "checkmark")
                                            .font(.system(size: 10.5, weight: .bold))
                                            .foregroundStyle(pal.success)
                                    case .inProgress:
                                        CoveSpinner(size: 10, lineWidth: 1.5)
                                            .foregroundStyle(pal.text)
                                    case .pending:
                                        Circle()
                                            .strokeBorder(pal.borderStrong, lineWidth: 1.5)
                                            .frame(width: 10, height: 10)
                                    }

                                    if step.status == .inProgress {
                                        CoveTextShimmer(step.title, font: .system(size: 12, weight: .medium))
                                    } else {
                                        Text(step.title)
                                            .font(.system(size: 12))
                                            .strikethrough(step.status == .done)
                                            .foregroundStyle(step.status == .done ? pal.textMuted : pal.textSecondary)
                                    }
                                }
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 10)
                        .transition(.opacity.combined(with: .offset(y: -4)))
                    }
                }
                .background(
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .fill(pal.surface)
                        .overlay(
                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                .strokeBorder(pal.border, lineWidth: 1)
                        )
                )
            }

            if timeline.isEmpty {
                if !turn.tools.isEmpty {
                    toolRows(turn.tools, turnID: turn.id)
                        .background(toolCardBackground)
                }
                if !turn.assistantProse.isEmpty {
                    prose(blocks, turn: turn, threadID: thread.id)
                }
            } else {
                ForEach(timeline) { entry in
                    switch entry.content {
                    case .text:
                        prose(sections[entry.id] ?? [], turn: turn, threadID: thread.id)
                    case .activity(let tools):
                        activityGroup(tools, id: .init(turnID: turn.id, entryID: entry.id), latestID: latestActivityID)
                    case .question(let id):
                        if let question = turn.questions?.first(where: { $0.id == id }) {
                            // The host splits the surrounding prose into timeline entries.
                            questionCard(question, threadID: thread.id)
                                .id(QuestionAnchor(id: id))
                        }
                    }
                }
            }

            remainingImages(turn, threadID: thread.id, blocks: blocks + sections.values.flatMap { $0 })
            fileCards(turn, threadID: thread.id)

            if let files = turn.changedFiles, !files.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    Text(l10n.tf("detail.filesChanged", ["count": "\(files.count)"]))
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(pal.text)
                    ForEach(files) { file in
                        HStack(spacing: 8) {
                            Text(file.changeKind).foregroundStyle(pal.textSecondary)
                            Text(file.path).foregroundStyle(pal.text)
                            Spacer(minLength: 4)
                            Text("+\(file.added)").foregroundStyle(pal.success)
                            Text("-\(file.deleted)").foregroundStyle(pal.danger)
                        }
                        .font(.system(size: 11, design: .monospaced))
                    }
                }
                .padding(12)
                .background(pal.surface, in: RoundedRectangle(cornerRadius: 15))
            } else if isLastAssistant, !thread.diffs.isEmpty {
                Button {
                    withAnimation(CoveMotion.spring) {
                        store.detailTab = .diff
                    }
                } label: {
                    HStack(spacing: 10) {
                        CoveDiffSquares(added: thread.added, deleted: thread.deleted)
                        VStack(alignment: .leading, spacing: 1.5) {
                            Text(l10n.tf("detail.filesChanged", ["count": "\(thread.diffs.count)"]))
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(pal.text)
                            HStack(spacing: 5) {
                                Text("+\(thread.added)").foregroundStyle(pal.success)
                                Text("-\(thread.deleted)").foregroundStyle(pal.danger)
                            }
                            .font(.system(size: 11, weight: .semibold, design: .monospaced))
                        }
                        Spacer()
                        Text(l10n.t("detail.reviewDiff"))
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(pal.textSecondary)
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 12)
                    .background(
                        RoundedRectangle(cornerRadius: 15, style: .continuous)
                            .fill(pal.surface)
                            .overlay(
                                RoundedRectangle(cornerRadius: 15, style: .continuous)
                                    .strokeBorder(pal.border, lineWidth: 1)
                            )
                            .shadow(color: .black.opacity(pal.isDark ? 0.22 : 0.035), radius: 5, y: 2)
                    )
                }
                .buttonStyle(CovePressButtonStyle(pressedScale: 0.98))
            }

            let usageSummary = coveFormatUsageSummary(turn.usage, l10n: l10n)
            if !usageSummary.isEmpty {
                Text(usageSummary)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(pal.textMuted)
            }
        }
    }

    private func questionCard(_ question: AgentQuestionnaire, threadID: String) -> some View {
        AgentQuestionCard(question: question) { answers in
            await store.answerQuestion(threadID: threadID, questionID: question.id, answers: answers)
        }
    }

    private func activityGroup(_ tools: [ToolCallRecord], id: ActivityDisclosure.Group, latestID: String?) -> some View {
        let isOpen = activityDisclosure.isExpanded(id, latestID: latestID)

        return VStack(spacing: 0) {
            Button {
                withAnimation(CoveMotion.disclosure) {
                    activityDisclosure.toggle(id, latestID: latestID)
                }
            } label: {
                HStack(spacing: 8) {
                    Label(l10n.t("detail.activity"), systemImage: "wrench")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(pal.text)
                    Text(tools.count, format: .number)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                    if !isOpen && tools.contains(where: \.isRunning) {
                        CoveSpinner(size: 11, lineWidth: 1.5)
                            .foregroundStyle(pal.textMuted)
                            .accessibilityLabel(l10n.t("detail.toolRunning"))
                    }
                    CoveAnimatedChevron(isExpanded: isOpen, size: 10.5)
                        .foregroundStyle(pal.textMuted)
                        .accessibilityHidden(true)
                }
                .padding(.horizontal, 12)
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if isOpen {
                Rectangle().fill(pal.borderSubtle).frame(height: 1)
                toolRows(tools, turnID: id.turnID)
                    .transition(.opacity.combined(with: .offset(y: -4)))
            }
        }
        .background(toolCardBackground)
    }

    private func toolRows(_ tools: [ToolCallRecord], turnID: String) -> some View {
        let rows = tools.groupedHookRuns()
        return VStack(spacing: 0) {
            ForEach(Array(zip(rows.map { $0[0].id }, rows).enumerated()), id: \.element.0) { index, row in
                let runs = row.1
                let tool = runs[0]
                if runs.count > 1 {
                    hookGroup(runs, turnID: turnID)
                } else if tool.kind == .reasoning {
                    VStack(alignment: .leading, spacing: 5) {
                        Label(l10n.t("detail.reasoning"), systemImage: "brain")
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(pal.textSecondary)
                        if !tool.output.isEmpty {
                            CoveMarkdownView(tool.output, baseFontSize: 12, compact: true)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                } else {
                    toolRow(tool, turnID: turnID)
                }
                if index < rows.count - 1 {
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                }
            }
        }
    }

    private func hookGroup(_ runs: [ToolCallRecord], turnID: String) -> some View {
        let first = runs[0]
        let id = ToolID(turnID: turnID, toolID: first.id)
        let isOpen = expandedHookIDs.contains(id)
        return VStack(spacing: 0) {
            Button {
                withAnimation(CoveMotion.disclosure) {
                    toggle(&expandedHookIDs, id: id)
                }
            } label: {
                HStack(spacing: 8) {
                    Label(first.hookName ?? first.label, systemImage: "info.circle")
                        .foregroundStyle(pal.text)
                        .lineLimit(1)
                    Text(runs.count, format: .number)
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                    if runs.contains(where: \.isRunning) {
                        CoveSpinner(size: 11, lineWidth: 1.5)
                            .accessibilityLabel(l10n.t("detail.toolRunning"))
                    }
                    if runs.contains(where: { $0.failed == true }) {
                        Text(l10n.t("detail.toolFailed")).foregroundStyle(pal.danger)
                    }
                    CoveAnimatedChevron(isExpanded: isOpen, size: 10.5)
                        .accessibilityHidden(true)
                }
                .font(.system(size: 12))
                .foregroundStyle(pal.textMuted)
                .padding(.horizontal, 12)
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if isOpen {
                ForEach(runs) { run in
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                    toolRow(run, turnID: turnID)
                }
            }
        }
    }

    private func toolRow(_ tool: ToolCallRecord, turnID: String) -> some View {
        let id = ToolID(turnID: turnID, toolID: tool.id)
        let isOpen = expandedToolIDs.contains(id)
        let isNotice = tool.kind == .status
        let hasDetail = !isNotice || !tool.output.isEmpty
        let row = HStack(spacing: 8) {
            if tool.isRunning {
                CoveSpinner(size: 11, lineWidth: 1.5)
                    .foregroundStyle(pal.textMuted)
                CoveTextShimmer(tool.label, font: .system(size: 11.5, weight: .medium), monospaced: !isNotice)
            } else {
                Image(systemName: toolSymbol(tool.kind))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(pal.textSecondary)
                Text(tool.label)
                    .font(.system(size: 11.5, weight: .medium, design: isNotice ? .default : .monospaced))
                    .foregroundStyle(pal.text)
                    .lineLimit(isNotice ? nil : 1)
            }

            Spacer(minLength: 6)

            if tool.isRunning {
                Text(l10n.t("detail.toolRunning"))
                    .foregroundStyle(pal.textMuted)
            } else if tool.failed == true {
                Text(l10n.t("detail.toolFailed"))
                    .foregroundStyle(pal.danger)
            } else if tool.hookName != nil && ["denied", "stopped"].contains(tool.durationText) {
                Text(tool.durationText).foregroundStyle(pal.textMuted)
            } else if !isNotice || tool.hookName != nil {
                Text("\(tool.durationText) ✓")
                    .foregroundStyle(pal.success)
            }

            if hasDetail {
                CoveAnimatedChevron(isExpanded: isOpen, size: 10)
                    .foregroundStyle(pal.textMuted)
            }
        }
        .font(.system(size: 11, design: .monospaced))
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .contentShape(Rectangle())

        return VStack(spacing: 0) {
            if hasDetail {
                Button {
                    withAnimation(CoveMotion.disclosure) {
                        toggle(&expandedToolIDs, id: id)
                    }
                } label: { row }
                .buttonStyle(.plain)
            } else {
                row
            }

            if isOpen && hasDetail {
                Text(tool.output)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(pal.textSecondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 9)
                    .background(pal.codeBg)
                    .transition(.opacity.combined(with: .offset(y: -4)))
            }
        }
    }

    private var toolCardBackground: some View {
        RoundedRectangle(cornerRadius: 15, style: .continuous)
            .fill(pal.surface)
            .overlay(RoundedRectangle(cornerRadius: 15, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
    }

    private func composerDock(thread: AgentThread) -> some View {
        let chips = store.composerChips(for: thread.id)
        let sendingAttachment = store.sendingAttachmentThreadIDs.contains(thread.id)
        let choices = store.composerChoices(for: thread)
        let selected = store.composerPermission(for: thread)
        let active = selected == .host ? choices.first { $0.wireValue == thread.hostPermissionMode } ?? selected : selected
        let matchedCommands = SlashCommand.matching(
            for: store.composerText(for: thread.id),
            in: thread.availableCommands ?? []
        )
        return VStack(alignment: .leading, spacing: 7) {
            if !matchedCommands.isEmpty {
                slashCommandMenu(matchedCommands, threadID: thread.id)
            }

            if let queued = thread.queuedMessages, !queued.isEmpty {
                DisclosureGroup {
                    ScrollView {
                        VStack(alignment: .leading, spacing: 6) {
                            ForEach(queued) { message in
                                HStack(spacing: 8) {
                                    Text(message.text.isEmpty ? message.attachedSummary ?? "" : message.text)
                                        .font(.subheadline)
                                        .foregroundStyle(pal.text)
                                        .lineLimit(2)
                                        .frame(maxWidth: .infinity, alignment: .leading)

                                    if thread.canManageQueue == true {
                                        Menu {
                                            ForEach(QueueAction.allCases, id: \.self) { action in
                                                Button(
                                                    l10n.t(action.label(isRunning: thread.status != .ready)),
                                                    role: action == .remove ? .destructive : nil
                                                ) {
                                                    Task { await store.updateQueue(threadID: thread.id, messageID: message.id, action: action) }
                                                }
                                                .disabled(action == .send && thread.hasPendingQuestion)
                                            }
                                        } label: {
                                            Image(systemName: "ellipsis")
                                                .foregroundStyle(pal.textSecondary)
                                                .frame(width: 44, height: 44)
                                        }
                                        .accessibilityLabel(l10n.t("chat.queue"))
                                    }
                                }
                            }
                        }
                        .padding(.top, 6)
                    }
                    .frame(height: min(CGFloat(queued.count) * 44, 132))
                } label: {
                    Label(l10n.tf("chat.queueHeader", ["count": String(queued.count)]), systemImage: "list.bullet")
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(pal.textSecondary)
                }
            }

            if !chips.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(chips) { chip in
                            CoveRemovableChip(chip: chip) {
                                store.removeChip(id: chip.id, for: thread.id)
                            }
                        }
                    }
                }
            }

            TextField(
                l10n.t("detail.composerPlaceholder"),
                text: Binding(
                    get: { store.composerText(for: thread.id) },
                    set: { store.setComposerText($0, for: thread.id) }
                ),
                axis: .vertical
            )
                .lineLimit(1...4)
                .font(.system(size: 14.5))
                .foregroundStyle(pal.text)
                .focused($composerFocused)
                .submitLabel(.send)
                .onSubmit {
                    submitMessage(threadID: thread.id)
                }

            HStack(spacing: 6) {
                Menu {
                    Button(l10n.t("detail.attachPhotos"), systemImage: "photo") { showPhotoPicker = true }
                    Button(l10n.t("detail.attachFiles"), systemImage: "folder") { showFilePicker = true }
                } label: {
                    Group {
                        if loadingAttachment {
                            ProgressView().controlSize(.small)
                        } else {
                            Image(systemName: "paperclip")
                                .font(.system(size: 15, weight: .medium))
                        }
                    }
                    .foregroundStyle(pal.textSecondary)
                    .frame(width: 32, height: 34)
                }
                .disabled(loadingAttachment || sendingAttachment)
                .accessibilityLabel(l10n.t("detail.attach"))

                // Model & effort, optional speed/service tier, and permission controls
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        modelPickerMenu(thread: thread)

                        if let tiers = thread.serviceTiers, !tiers.isEmpty {
                            serviceTierPickerMenu(thread: thread, tiers: tiers)
                        }

                        Menu {
                            ForEach(choices) { mode in
                                Button {
                                    store.selectComposerPermission(mode, for: thread)
                                } label: {
                                    if selected == mode {
                                        Label(mode.localizedTitle(l10n), systemImage: "checkmark")
                                    } else {
                                        Text(mode.localizedTitle(l10n))
                                    }
                                }
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Text(active.localizedTitle(l10n))
                                    .font(.system(size: 11.5, weight: .medium))
                                    .lineLimit(1)
                                Image(systemName: "chevron.up")
                                    .font(.system(size: 9.5, weight: .semibold))
                            }
                            .foregroundStyle(pal.textSecondary)
                            .padding(.horizontal, 10)
                            .frame(height: 28)
                            .background(
                                Capsule()
                                    .fill(pal.surface)
                                    .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                            )
                        }
                        .buttonStyle(.plain)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                let queueDraft = store.isLiveMode && thread.status != .ready
                let hasDraft = !store.composerText(for: thread.id).trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    || chips.contains { $0.attachmentData != nil }
                if sendingAttachment {
                    ProgressView().frame(width: 34, height: 34)
                        .accessibilityLabel(l10n.t("detail.send"))
                } else if thread.hasPendingQuestion || (thread.status == .running && !hasDraft) {
                    Button {
                        Task {
                            await store.cancelThread(threadID: thread.id)
                        }
                    } label: {
                        Image(systemName: "stop.fill")
                            .font(.system(size: 12, weight: .bold))
                            .foregroundStyle(.white)
                            .frame(width: 34, height: 34)
                            .background(Circle().fill(pal.danger))
                    }
                    .buttonStyle(CovePressButtonStyle(pressedScale: 0.92, haptic: true))
                    .accessibilityLabel(l10n.t("detail.stop"))
                } else {
                    Button {
                        submitMessage(threadID: thread.id)
                    } label: {
                        Group {
                            if queueDraft && hasDraft {
                                Text(l10n.t("chat.queue"))
                                    .font(.system(size: 12, weight: .semibold))
                                    .lineLimit(1)
                                    .padding(.horizontal, 10)
                            } else {
                                Image(systemName: "arrow.up")
                                    .font(.system(size: 15, weight: .bold))
                            }
                        }
                        .foregroundStyle(pal.primaryText)
                        .frame(minWidth: 34)
                        .frame(height: 34)
                        .background(Capsule().fill(pal.primaryBg))
                        .opacity(hasDraft ? 1.0 : 0.38)
                    }
                    .buttonStyle(CovePressButtonStyle(pressedScale: 0.92, haptic: true))
                    .disabled(!hasDraft || loadingAttachment)
                    .accessibilityLabel(l10n.t(queueDraft && hasDraft ? "chat.queue" : "detail.send"))
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.top, 11)
        .padding(.bottom, 9)
        .background {
            RoundedRectangle(cornerRadius: 22, style: .continuous)
                .fill(.ultraThinMaterial)
                .overlay(
                    RoundedRectangle(cornerRadius: 22, style: .continuous)
                        .fill(pal.surface.opacity(pal.isDark ? 0.60 : 0.78))
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 22, style: .continuous)
                        .strokeBorder(pal.border, lineWidth: 1)
                )
                .shadow(color: .black.opacity(pal.isDark ? 0.45 : 0.10), radius: 16, y: 6)
        }
        .padding(.horizontal, 12)
        .padding(.top, 6)
        .padding(.bottom, 10)
        .background(
            LinearGradient(
                colors: [pal.background.opacity(0), pal.background.opacity(0.92), pal.background],
                startPoint: .top,
                endPoint: .bottom
            )
            .allowsHitTesting(false)
        )
    }

    private func slashCommandMenu(_ commands: [SlashCommand], threadID: String) -> some View {
        ScrollView(showsIndicators: false) {
            VStack(spacing: 0) {
                ForEach(Array(commands.enumerated()), id: \.offset) { idx, cmd in
                    let description = coveSlashCommandDescription(cmd, l10n: l10n)
                    Button {
                        let text = store.composerText(for: threadID)
                        if cmd.effectiveTrigger == "@",
                           let query = composerCommandQuery(for: text),
                           query.trigger == "@" {
                            let idx = text.index(text.startIndex, offsetBy: query.start)
                            store.setComposerText(
                                String(text[..<idx]) + cmd.effectiveTrigger + cmd.cleanName + " ",
                                for: threadID
                            )
                        } else {
                            store.setComposerText(cmd.insertionText, for: threadID)
                        }
                        composerFocused = true
                    } label: {
                        HStack(alignment: .center, spacing: 8) {
                            Text(cmd.label)
                                .font(.system(size: 12.5, weight: .semibold, design: .monospaced))
                                .foregroundStyle(pal.text)
                            if !cmd.inputHint.isEmpty {
                                Text(cmd.inputHint)
                                    .font(.system(size: 11, design: .monospaced))
                                    .foregroundStyle(pal.textMuted)
                                    .lineLimit(1)
                            }
                            Spacer(minLength: 4)
                            if !description.isEmpty {
                                Text(description)
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(pal.textSecondary)
                                    .lineLimit(1)
                            }
                        }
                        .padding(.horizontal, 12)
                        .frame(minHeight: 38)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    if idx < commands.count - 1 {
                        Rectangle().fill(pal.borderSubtle).frame(height: 1)
                    }
                }
            }
        }
        .frame(maxHeight: 180)
        .fixedSize(horizontal: false, vertical: true)
        .background(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .fill(pal.surface)
                .overlay(
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .strokeBorder(pal.border, lineWidth: 1)
                )
        )
    }

    @ViewBuilder
    private func serviceTierPickerMenu(thread: AgentThread, tiers: [ServiceTierOption]) -> some View {
        let selectedTier = thread.effectiveServiceTier
        let activeLabel = selectedTier.isEmpty
            ? l10n.t("tier.default")
            : (tiers.first(where: { $0.id == selectedTier })?.displayName ?? selectedTier)

        Menu {
            Button {
                Task {
                    await store.updateThreadServiceTier(threadID: thread.id, serviceTier: "")
                }
            } label: {
                if selectedTier.isEmpty {
                    Label(l10n.t("tier.default"), systemImage: "checkmark")
                } else {
                    Text(l10n.t("tier.default"))
                }
            }

            Divider()

            ForEach(Array(tiers.enumerated()), id: \.offset) { _, tier in
                Button {
                    Task {
                        await store.updateThreadServiceTier(threadID: thread.id, serviceTier: tier.id)
                    }
                } label: {
                    if selectedTier == tier.id {
                        Label(tier.displayName, systemImage: "checkmark")
                    } else {
                        Text(tier.displayName)
                    }
                }
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: "bolt.fill")
                    .font(.system(size: 9.5, weight: .semibold))
                Text(activeLabel)
                    .font(.system(size: 11.5, weight: .medium))
                    .lineLimit(1)
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 9, weight: .semibold))
            }
            .foregroundStyle(pal.textSecondary)
            .padding(.horizontal, 9.5)
            .frame(height: 28)
            .background(
                Capsule()
                    .fill(pal.surface)
                    .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
            )
        }
        .buttonStyle(.plain)
        .accessibilityLabel(l10n.t("tier.pickerTitle"))
    }

    @ViewBuilder
    private func modelPickerMenu(thread: AgentThread) -> some View {
        let options = store.models(for: thread.provider)
        let activeTitle: String = {
            let base = thread.model.isEmpty ? thread.provider.displayName : thread.model
            return thread.effort.isEmpty ? base : "\(base) · \(coveEffortDisplayLabel(thread.effort, l10n: l10n))"
        }()

        Menu {
            ForEach(Array(options.enumerated()), id: \.offset) { _, opt in
                if !opt.efforts.isEmpty {
                    Menu {
                        ForEach(opt.efforts, id: \.self) { level in
                            let isSelected = thread.modelID == opt.id && thread.effort.lowercased() == level.lowercased()
                            Button {
                                Task {
                                    await store.updateThreadModel(
                                        threadID: thread.id,
                                        modelID: opt.id,
                                        modelLabel: opt.label,
                                        effort: level
                                    )
                                }
                            } label: {
                                if isSelected {
                                    Label(coveEffortDisplayLabel(level, l10n: l10n), systemImage: "checkmark")
                                } else {
                                    Text(coveEffortDisplayLabel(level, l10n: l10n))
                                }
                            }
                        }
                    } label: {
                        if thread.modelID == opt.id {
                            Label(opt.label, systemImage: "checkmark")
                        } else {
                            Text(opt.label)
                        }
                    }
                } else {
                    let isSelected = thread.modelID == opt.id && (opt.id.isEmpty ? thread.modelID.isEmpty : true)
                    Button {
                        Task {
                            await store.updateThreadModel(
                                threadID: thread.id,
                                modelID: opt.id,
                                modelLabel: opt.label,
                                effort: opt.defaultEffort
                            )
                        }
                    } label: {
                        if isSelected {
                            Label(opt.label, systemImage: "checkmark")
                        } else {
                            Text(opt.label)
                        }
                    }
                }
            }
        } label: {
            HStack(spacing: 5) {
                ProviderBrandIcon(provider: thread.provider, size: 12)
                Text(activeTitle)
                    .font(.system(size: 11.5, weight: .medium))
                    .lineLimit(1)
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 9, weight: .semibold))
            }
            .foregroundStyle(pal.textSecondary)
            .padding(.horizontal, 9.5)
            .frame(height: 28)
            .background(
                Capsule()
                    .fill(pal.surface)
                    .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
            )
        }
        .buttonStyle(.plain)
    }

    private func dismissComposerFocus() {
        composerFocused = false
        UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
    }

    private func importAttachment(_ load: @escaping () async throws -> PickedAttachment) {
        loadingAttachment = true
        Task {
            defer { loadingAttachment = false }
            do {
                let item = try await load()
                store.addAttachment(threadID: threadID, name: item.name, data: item.data, isImage: item.isImage)
            } catch {
                guard store.navigationPath.last == threadID else { return }
                let key = (error as? CocoaError)?.code == .fileReadTooLarge
                    ? "detail.attachmentLimit" : "detail.attachmentReadFailed"
                store.showToast(title: l10n.t("detail.attach"), subtitle: l10n.t(key))
            }
        }
    }

    private func submitMessage(threadID: String) {
        guard !loadingAttachment else { return }
        dismissComposerFocus()
        Task {
            await store.sendComposerMessage(threadID: threadID)
        }
    }

    private func toolSymbol(_ kind: ToolCallRecord.Kind) -> String {
        switch kind {
        case .read: "doc.text"
        case .edit: "pencil"
        case .command: "terminal"
        case .reasoning: "brain"
        case .status: "info.circle"
        }
    }

    private func toggle<ID: Hashable>(_ set: inout Set<ID>, id: ID) {
        if set.contains(id) { set.remove(id) } else { set.insert(id) }
    }
}

private struct AgentQuestionCard: View {
    let question: AgentQuestionnaire
    let onAnswer: ([AgentQuestionAnswer]?) async -> Void
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n
    @State private var answers: [AgentQuestionAnswer]
    @State private var sending = false

    init(question: AgentQuestionnaire, onAnswer: @escaping ([AgentQuestionAnswer]?) async -> Void) {
        self.question = question
        self.onAnswer = onAnswer
        _answers = State(initialValue: question.items.map { _ in AgentQuestionAnswer() })
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            ForEach(question.items.indices, id: \.self) { index in
                let item = question.items[index]
                let options = item.options ?? []
                VStack(alignment: .leading, spacing: 8) {
                    Text(item.prompt).font(.subheadline.weight(.medium)).foregroundStyle(pal.text)
                    ForEach(options.indices, id: \.self) { choice in
                        let option = options[choice]
                        let selected = answers[index].selected.contains(choice)
                        Button {
                            if selected {
                                answers[index].selected.removeAll { $0 == choice }
                            } else if item.multi_select {
                                answers[index].selected.append(choice)
                            } else {
                                answers[index] = AgentQuestionAnswer(selected: [choice])
                            }
                        } label: {
                            HStack(alignment: .top, spacing: 8) {
                                Image(systemName: item.multi_select
                                    ? (selected ? "checkmark.square.fill" : "square")
                                    : (selected ? "largecircle.fill.circle" : "circle"))
                                    .accessibilityHidden(true)
                                VStack(alignment: .leading, spacing: 3) {
                                    Text(option.label)
                                    if option.recommended {
                                        Text(l10n.t("chat.questionRecommended")).font(.caption).foregroundStyle(pal.textSecondary)
                                    }
                                    if !option.description.isEmpty {
                                        Text(option.description).font(.caption).foregroundStyle(pal.textSecondary)
                                    }
                                }
                                Spacer(minLength: 0)
                            }
                            .font(.subheadline)
                            .foregroundStyle(pal.text)
                            .padding(10)
                            .frame(minHeight: 44)
                            .background(selected ? pal.surfaceMuted : pal.surface, in: RoundedRectangle(cornerRadius: 10))
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityAddTraits(selected ? .isSelected : [])
                    }
                    if !item.has_other {
                        Group {
                            if item.is_secret == true {
                                SecureField(l10n.t("chat.questionOtherPlaceholder"), text: $answers[index].other)
                            } else {
                                TextField(l10n.t("chat.questionOtherPlaceholder"), text: $answers[index].other, axis: .vertical)
                            }
                        }
                            .font(.subheadline)
                            .padding(10)
                            .background(pal.surfaceMuted, in: RoundedRectangle(cornerRadius: 10))
                            .onChange(of: answers[index].other) { _, other in
                                if !item.multi_select && !other.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                    answers[index].selected = []
                                }
                            }
                    }
                }
            }
            HStack(spacing: 8) {
                if question.can_cancel {
                    CoveSecondaryButton(l10n.t("common.cancel")) { submit(nil) }
                }
                CovePrimaryButton(l10n.t("chat.questionSubmit")) { submit(answers) }
                    .disabled(!question.canSubmit(answers))
                    .opacity(question.canSubmit(answers) ? 1 : 0.5)
            }
        }
        .padding(14)
        .background(pal.surface, in: RoundedRectangle(cornerRadius: 16))
        .overlay { RoundedRectangle(cornerRadius: 16).strokeBorder(pal.borderSubtle) }
        .disabled(sending)
    }

    private func submit(_ answers: [AgentQuestionAnswer]?) {
        guard !sending else { return }
        sending = true
        Task {
            await onAnswer(answers)
            sending = false
        }
    }
}

struct ChatImagePreview: View {
    let image: ChatImage
    private let cacheKey: String?
    private let cache: ChatImageCache?
    private let loadPreview: () async -> UIImage?
    @State private var preview: UIImage?
    @State private var loadedKey: String?
    @State private var visible = false

    init(image: ChatImage, cacheKey: String, cache: ChatImageCache, load: @escaping () async -> UIImage?) {
        self.image = image
        self.cacheKey = cacheKey
        self.cache = cache
        self.loadPreview = load
    }

    init(image: ChatImage, load: @escaping () async throws -> Data?) {
        self.image = image
        self.cacheKey = nil
        self.cache = nil
        self.loadPreview = {
            guard let data = try? await load(), !Task.isCancelled else { return nil }
            // Decode off the main actor so standalone previews also avoid stalling scroll frames.
            return await Task.detached(priority: .userInitiated) {
                ChatImageCache.decodeThumbnail(data: data)
            }.value
        }
    }

    var body: some View {
        let effectiveKey = cacheKey ?? image.id
        let localPreview = (loadedKey == effectiveKey) ? preview : nil
        let displayed = localPreview ?? cacheKey.flatMap { cache?.cachedImage(forKey: $0) }
        let target = (displayed == nil && visible) ? effectiveKey : nil
        let previewBox = ZStack(alignment: .leading) {
            Color.clear
            if let displayed {
                Image(uiImage: displayed)
                    .resizable()
                    .scaledToFit()
                    .clipShape(.rect(cornerRadius: 10))
                    .accessibilityLabel(Text(verbatim: image.alt))
            } else if !image.alt.isEmpty {
                Text(verbatim: image.alt)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        }
        // Keep the visibility target stable while the preview loads; use host-provided dimensions
        // when available so aspect ratios match naturally with zero layout shift.
        return Group {
            if let ratio = image.clampedAspectRatio {
                previewBox
                    .aspectRatio(ratio, contentMode: .fit)
                    .frame(maxWidth: 480, maxHeight: 280, alignment: .leading)
            } else {
                previewBox
                    .frame(maxWidth: 480)
                    .frame(height: 180, alignment: .leading)
            }
        }
        .onScrollVisibilityChange(threshold: 0.01) { isVisible in
            // Skip state churn once the decoded image is cached so scrolling stays zero-allocation.
            guard displayed == nil else { return }
            if visible != isVisible {
                visible = isVisible
            }
        }
        .task(id: target) {
            guard let target else { return }
            if let loaded = await loadPreview(), !Task.isCancelled {
                loadedKey = target
                preview = loaded
            }
        }
    }
}

struct PickedAttachment: Transferable, Sendable {
    let name: String
    let data: Data
    let isImage: Bool

    static var transferRepresentation: some TransferRepresentation {
        FileRepresentation(importedContentType: .image) { file in
            try read(file.file, photo: true)
        }
    }

    static func read(_ url: URL, photo: Bool = false) throws -> Self {
        let resource = try url.resourceValues(forKeys: [.isRegularFileKey])
        guard resource.isRegularFile == true else { throw CocoaError(.fileReadUnknown) }
        let handle = try FileHandle(forReadingFrom: url)
        defer { try? handle.close() }
        let data = try handle.read(upToCount: ComposerChip.maxAttachmentBytes + 1) ?? Data()
        guard data.count <= ComposerChip.maxAttachmentBytes else { throw CocoaError(.fileReadTooLarge) }
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              let identifier = CGImageSourceGetType(source) else {
            if photo { throw CocoaError(.fileReadCorruptFile) }
            return Self(name: url.lastPathComponent, data: data, isImage: false)
        }
        let type = UTType(identifier as String)
        if type == .gif {
            return Self(name: url.lastPathComponent, data: data, isImage: true)
        }
        let maxUploadDimension = 2048
        let compressThresholdBytes = 1536 * 1024
        let props = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any]
        let pixelWidth = (props?[kCGImagePropertyPixelWidth] as? NSNumber)?.intValue ?? 0
        let pixelHeight = (props?[kCGImagePropertyPixelHeight] as? NSNumber)?.intValue ?? 0
        let needsResize = max(pixelWidth, pixelHeight) > maxUploadDimension
        let isWebCompatible = (type == .jpeg || type == .png || type == .webP)
        if isWebCompatible && !needsResize && data.count <= compressThresholdBytes {
            return Self(name: url.lastPathComponent, data: data, isImage: true)
        }
        // Downsample and re-encode oversized photos or HEIC inputs into an orientation-correct JPEG
        // to cut upload bandwidth while preserving crisp detail for vision-capable coding agents.
        guard let image = CGImageSourceCreateThumbnailAtIndex(source, 0, [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: maxUploadDimension
        ] as CFDictionary), let jpeg = UIImage(cgImage: image).jpegData(compressionQuality: 0.85) else {
            if isWebCompatible {
                return Self(name: url.lastPathComponent, data: data, isImage: true)
            }
            throw CocoaError(.fileReadCorruptFile)
        }
        if isWebCompatible && !needsResize && jpeg.count >= data.count {
            return Self(name: url.lastPathComponent, data: data, isImage: true)
        }
        return Self(name: url.deletingPathExtension().lastPathComponent + ".jpg", data: jpeg, isImage: true)
    }
}
