import CoreTransferable
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// Isolated Git Worktree Worker detail view: Unified Diff inspection + follow-up Worker chat.
public struct BotWorkerDetailView: View {
    @Bindable var store: CoveStore
    public let botID: String
    public let workerID: String

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var activeTab: BotWorkerTab
    @State private var selectedFileID: String = ""
    @State private var showPhotoPicker = false
    @State private var showFilePicker = false
    @State private var selectedPhoto: PhotosPickerItem? = nil
    @State private var loadingAttachment = false

    public init(store: CoveStore, botID: String, workerID: String, initialTab: BotWorkerTab = .diff) {
        self.store = store
        self.botID = botID
        self.workerID = workerID
        _activeTab = State(initialValue: initialTab)
    }

    private var bot: BotModel? { store.bot(id: botID) }
    private var worker: BotWorker? { bot?.workers.first(where: { $0.id == workerID }) }
    private var diffFiles: [DiffFile] { store.workerDiffsByID[workerID] ?? [] }

    public var body: some View {
        Group {
            if let bot, let worker {
                VStack(spacing: 0) {
                    headerBar(bot: bot, worker: worker)

                    CoveConnectionBanner(state: store.connectionState) {
                        Task { await store.reconnectNow() }
                    }

                    if activeTab == .diff {
                        diffBody(worker: worker)
                    } else {
                        chatBody(bot: bot, worker: worker)
                    }
                }
                .background(pal.background.ignoresSafeArea())
                .task {
                    if store.workerDiffsByID[workerID] == nil {
                        await store.loadBotWorkerDiff(botID: botID, workerID: workerID)
                    }
                }
            } else {
                ContentUnavailableView(l10n.t("bots.notFound"), systemImage: "arrow.triangle.branch")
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
        guard store.supportsBotAttachments, bot != nil, worker != nil else { return }
        let lane = BotAttachmentLane.worker(botID: botID, workerID: workerID)
        loadingAttachment = true
        Task {
            defer { loadingAttachment = false }
            do {
                let item = try await load()
                guard bot != nil, worker != nil else { return }
                store.addBotAttachment(lane: lane, name: item.name, data: item.data, isImage: item.isImage)
            } catch {
                let key = (error as? CocoaError)?.code == .fileReadTooLarge
                    ? "bots.attachmentLimit" : "bots.attachmentReadFailed"
                store.showToast(title: l10n.t("bots.attach"), subtitle: l10n.t(key))
            }
        }
    }

    private func headerBar(bot: BotModel, worker: BotWorker) -> some View {
        let isReady = worker.status == "ready"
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

                BotMascotAvatarView(avatarSpec: bot.avatar, size: 30)

                VStack(alignment: .leading, spacing: 1.5) {
                    Text(worker.title)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .lineLimit(1)
                    Text("\(worker.repoName) · \(worker.branch)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                }

                Spacer(minLength: 4)

                Text(isReady ? l10n.t("status.ready") : l10n.t("status.running"))
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(isReady ? pal.success : pal.textSecondary)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3.5)
                    .background(Capsule().fill(isReady ? pal.successBg : pal.surfaceMuted))
            }

            CoveSegmented(options: BotWorkerTab.allCases, selection: $activeTab) { tab in
                switch tab {
                case .diff: l10n.tf("detail.tabDiff", ["count": "\(max(diffFiles.count, worker.filesCount))"])
                case .chat: l10n.t("bots.workerChat")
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

    private func diffBody(worker: BotWorker) -> some View {
        let activeFile = diffFiles.first(where: { $0.id == selectedFileID }) ?? diffFiles.first
        let totalAdded = diffFiles.isEmpty ? worker.added : diffFiles.reduce(0) { $0 + $1.added }
        let totalDeleted = diffFiles.isEmpty ? worker.removed : diffFiles.reduce(0) { $0 + $1.deleted }

        return VStack(spacing: 0) {
            // Toolbar matching DiffReviewView: stats + wrap toggle + refresh
            HStack(spacing: 8) {
                HStack(spacing: 6) {
                    Text(l10n.tf("diff.filesCount", ["count": "\(max(diffFiles.count, worker.filesCount))"]))
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                    Text("+\(totalAdded)")
                        .font(.system(size: 12, weight: .semibold, design: .monospaced))
                        .foregroundStyle(pal.success)
                    Text("-\(totalDeleted)")
                        .font(.system(size: 12, weight: .semibold, design: .monospaced))
                        .foregroundStyle(pal.danger)
                    CoveDiffSquares(added: totalAdded, deleted: totalDeleted)
                }

                Spacer(minLength: 4)

                if activeFile != nil {
                    Button {
                        withAnimation(CoveMotion.fast) {
                            store.diffWrapLines.toggle()
                        }
                    } label: {
                        Text(store.diffWrapLines ? l10n.t("diff.wrapOn") : l10n.t("diff.wrapOff"))
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(pal.textSecondary)
                            .padding(.horizontal, 10)
                            .frame(height: 28)
                            .background(
                                Capsule()
                                    .fill(pal.surface)
                                    .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                            )
                    }
                    .buttonStyle(CovePressButtonStyle(pressedScale: 0.96))
                }

                Button {
                    Task { await store.loadBotWorkerDiff(botID: botID, workerID: workerID) }
                } label: {
                    Image(systemName: "arrow.clockwise")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 28, height: 28)
                        .background(
                            Capsule()
                                .fill(pal.surface)
                                .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                        )
                }
                .buttonStyle(CovePressButtonStyle(pressedScale: 0.96))
            }
            .padding(.horizontal, 14)
            .padding(.top, 10)
            .padding(.bottom, 8)
            .overlay(alignment: .bottom) {
                if diffFiles.isEmpty {
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                }
            }

            if !diffFiles.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(diffFiles) { file in
                            let selected = file.id == activeFile?.id
                            Button {
                                withAnimation(CoveMotion.fast) {
                                    selectedFileID = file.id
                                }
                            } label: {
                                HStack(spacing: 6) {
                                    Text(file.changeKind)
                                        .font(.system(size: 10, weight: .bold, design: .monospaced))
                                        .frame(width: 16, height: 16)
                                        .background(
                                            RoundedRectangle(cornerRadius: 4, style: .continuous)
                                                .fill(kindBg(file.changeKind, selected: selected))
                                        )
                                        .foregroundStyle(kindFg(file.changeKind, selected: selected))

                                    Text(file.name)
                                        .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                                    Text("+\(file.added) -\(file.deleted)")
                                        .font(.system(size: 11, design: .monospaced))
                                        .opacity(0.72)
                                }
                                .foregroundStyle(selected ? pal.primaryText : pal.textSecondary)
                                .padding(.horizontal, 11)
                                .frame(height: 32)
                                .background(
                                    Capsule()
                                        .fill(selected ? pal.primaryBg : pal.surface)
                                        .overlay(
                                            Capsule()
                                                .strokeBorder(selected ? Color.clear : pal.border, lineWidth: 1)
                                        )
                                )
                            }
                            .buttonStyle(CovePressButtonStyle(pressedScale: 0.96))
                        }
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 6)
                }
                .overlay(alignment: .bottom) {
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                }
            }

            if store.loadingWorkerDiffIDs.contains(workerID) && diffFiles.isEmpty {
                HStack(spacing: 8) {
                    CoveSpinner(size: 14, lineWidth: 1.8)
                    Text(l10n.t("dirPicker.loading"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(pal.textMuted)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .padding(.vertical, 40)
            } else if let file = activeFile {
                ScrollView(store.diffWrapLines ? .vertical : [.vertical, .horizontal], showsIndicators: true) {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        Text("\(file.path) · \(file.hunkHeader)")
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 7)
                            .background(pal.diffHunkBg)
                            .overlay(alignment: .bottom) {
                                Rectangle().fill(pal.borderSubtle).frame(height: 1)
                            }

                        let fileExt = URL(fileURLWithPath: file.name).pathExtension
                        ForEach(file.lines) { line in
                            diffLineRow(line, language: fileExt)
                        }
                    }
                    .padding(.bottom, 24)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                VStack(spacing: 8) {
                    Spacer(minLength: 24)
                    Image(systemName: "checkmark.circle")
                        .font(.system(size: 30, weight: .light))
                        .foregroundStyle(pal.textMuted)
                    Text(l10n.t("diff.emptyTitle"))
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(pal.text)
                    Text(l10n.t("diff.emptyDesc"))
                        .font(.system(size: 12))
                        .foregroundStyle(pal.textSecondary)
                        .multilineTextAlignment(.center)
                    Spacer(minLength: 24)
                }
                .padding(.horizontal, 28)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
    }

    private func diffLineRow(_ line: DiffLine, language: String) -> some View {
        let sign: String = switch line.kind {
        case .addition: "+"
        case .deletion: "-"
        case .context: " "
        }

        let rowBg: Color = switch line.kind {
        case .addition: pal.diffAddBg
        case .deletion: pal.diffDelBg
        case .context: .clear
        }

        let signColor: Color = switch line.kind {
        case .addition: pal.success
        case .deletion: pal.danger
        case .context: pal.textMuted
        }

        return HStack(alignment: .top, spacing: 0) {
            Text("\(line.lineNumber)")
                .font(.system(size: 11, design: .monospaced))
                .foregroundStyle(pal.textMuted.opacity(0.65))
                .frame(width: 32, alignment: .trailing)
                .padding(.trailing, 8)

            Text(sign)
                .font(.system(size: 11.5, weight: .bold, design: .monospaced))
                .foregroundStyle(signColor)
                .frame(width: 14, alignment: .leading)

            Text(CoveSyntaxHighlighter.highlightLine(line.text, language: language, palette: pal))
                .font(.system(size: 11.5, design: .monospaced))
                .fixedSize(horizontal: !store.diffWrapLines, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
                .textSelection(.enabled)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 2.5)
        .background(rowBg)
    }

    private func kindBg(_ kind: String, selected: Bool) -> Color {
        if selected { return .white.opacity(0.18) }
        if kind == "A" { return pal.successBg }
        if kind == "D" { return pal.dangerBg }
        return pal.warningBg
    }

    private func kindFg(_ kind: String, selected: Bool) -> Color {
        if selected { return pal.primaryText }
        if kind == "A" { return pal.success }
        if kind == "D" { return pal.danger }
        return pal.warning
    }

    private func chatBody(bot: BotModel, worker: BotWorker) -> some View {
        let isStreaming = store.isBotWorkerStreaming(botID: bot.id, workerID: worker.id)
        let lane = BotAttachmentLane.worker(botID: bot.id, workerID: worker.id)
        let chips = store.botChips(for: lane)
        let sendingAttachment = store.isSendingBotAttachment(lane: lane)
        let supportsAttachments = store.supportsBotAttachments
        let hasUploads = chips.contains { $0.attachmentData != nil }
        let scope = "bot:\(bot.id):worker:\(worker.id)"
        return VStack(spacing: 0) {
            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 14) {
                    if !worker.summary.isEmpty && worker.messages.isEmpty {
                        CoveMarkdownView(worker.summary, baseFontSize: 14)
                    }
                    ForEach(worker.messages) { msg in
                        if msg.kind == "user" {
                            VStack(alignment: .trailing, spacing: 5) {
                                if !msg.text.isEmpty {
                                    Text(msg.text)
                                        .font(.system(size: 14))
                                        .foregroundStyle(pal.text)
                                        .padding(.horizontal, 13)
                                        .padding(.vertical, 10)
                                        .background(RoundedRectangle(cornerRadius: 18, style: .continuous).fill(pal.surfaceMuted))
                                }
                                if !msg.attachments.isEmpty {
                                    BotMessageAttachmentsView(
                                        store: store,
                                        botScope: scope,
                                        messageID: msg.id,
                                        attachments: msg.attachments
                                    )
                                }
                            }
                            .frame(maxWidth: .infinity, alignment: .trailing)
                        } else {
                            VStack(alignment: .leading, spacing: 6) {
                                HStack(spacing: 6) {
                                    BotMascotAvatarView(avatarSpec: bot.avatar, size: 22)
                                    Text("\(bot.name) · Worker")
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(pal.text)
                                }
                                if msg.streaming && msg.text.isEmpty {
                                    HStack(spacing: 6) {
                                        CoveSpinner(size: 12, lineWidth: 1.5)
                                        Text(l10n.t("detail.working")).font(.system(size: 12.5)).foregroundStyle(pal.textMuted)
                                    }
                                } else {
                                    CoveMarkdownView(msg.text, baseFontSize: 14)
                                }
                                if !msg.attachments.isEmpty {
                                    BotMessageAttachmentsView(
                                        store: store,
                                        botScope: scope,
                                        messageID: msg.id,
                                        attachments: msg.attachments
                                    )
                                }
                            }
                        }
                    }
                }
                .padding(14)
            }

            VStack(spacing: 6) {
                if supportsAttachments {
                    BotAttachmentChipsRow(store: store, lane: lane)
                        .padding(.horizontal, 4)
                }
                HStack(spacing: 8) {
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
                            .frame(width: 28, height: 30)
                        }
                        .buttonStyle(.plain)
                        .disabled(loadingAttachment || sendingAttachment)
                        .accessibilityLabel(l10n.t("bots.attach"))
                    }
                    TextField(
                        l10n.t("bots.workerComposerPlaceholder"),
                        text: Binding(
                            get: { store.botWorkerDraft(botID: bot.id, workerID: worker.id) },
                            set: { store.setBotWorkerDraft($0, botID: bot.id, workerID: worker.id) }
                        ),
                        axis: .vertical
                    )
                        .font(.system(size: 14))
                        .foregroundStyle(pal.text)
                        .lineLimit(1...3)

                    if sendingAttachment {
                        ProgressView()
                            .controlSize(.small)
                            .frame(width: 30, height: 30)
                            .accessibilityLabel(l10n.t("detail.send"))
                    } else if isStreaming {
                        Button {
                            Task { await store.cancelBotWorker(botID: bot.id, workerID: worker.id) }
                        } label: {
                            Image(systemName: "stop.fill")
                                .font(.system(size: 11, weight: .bold))
                                .foregroundStyle(.white)
                                .frame(width: 30, height: 30)
                                .background(Circle().fill(pal.danger))
                        }
                        .buttonStyle(.plain)
                    } else {
                        let currentDraft = store.botWorkerDraft(botID: bot.id, workerID: worker.id)
                        let canSend = (!currentDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || hasUploads)
                            && !loadingAttachment && !sendingAttachment
                        Button {
                            let text = currentDraft
                            let pendingChips = store.botChips(for: lane)
                            store.setBotWorkerDraft("", botID: bot.id, workerID: worker.id)
                            store.clearBotChips(for: lane)
                            Task { await store.sendBotWorkerMessage(botID: bot.id, workerID: worker.id, text: text, chips: pendingChips) }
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
                .padding(.horizontal, 13)
                .padding(.vertical, 9)
                .background(
                    RoundedRectangle(cornerRadius: 20, style: .continuous)
                        .fill(pal.surface)
                        .overlay(RoundedRectangle(cornerRadius: 20, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                )
                .padding(.horizontal, 12)
                .padding(.top, 9)
            }
            .padding(.bottom, 9)
            .background(pal.background)
            .overlay(alignment: .top) {
                Rectangle().fill(pal.borderSubtle).frame(height: 1)
            }
        }
    }
}
