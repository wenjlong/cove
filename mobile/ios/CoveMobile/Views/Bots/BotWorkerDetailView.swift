import SwiftUI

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

        return ScrollView(showsIndicators: false) {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    CoveDiffSquares(added: totalAdded, deleted: totalDeleted)
                    HStack(spacing: 5) {
                        Text("+\(totalAdded)").foregroundStyle(pal.success)
                        Text("-\(totalDeleted)").foregroundStyle(pal.danger)
                    }
                    .font(.system(size: 12, weight: .semibold, design: .monospaced))
                    Spacer()
                    Button {
                        Task { await store.loadBotWorkerDiff(botID: botID, workerID: workerID) }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(pal.textSecondary)
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 9)
                .background(
                    RoundedRectangle(cornerRadius: 11, style: .continuous)
                        .fill(pal.surfaceMuted)
                        .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                )

                if store.loadingWorkerDiffIDs.contains(workerID) && diffFiles.isEmpty {
                    HStack(spacing: 8) {
                        CoveSpinner(size: 14, lineWidth: 1.8)
                        Text(l10n.t("dirPicker.loading"))
                            .font(.system(size: 12.5))
                            .foregroundStyle(pal.textMuted)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 40)
                } else if diffFiles.isEmpty {
                    VStack(spacing: 8) {
                        Text(l10n.t("diff.emptyTitle"))
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(pal.text)
                        Text(l10n.t("diff.emptyDesc"))
                            .font(.system(size: 12))
                            .foregroundStyle(pal.textSecondary)
                            .multilineTextAlignment(.center)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 36)
                } else {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(diffFiles) { file in
                                let selected = file.id == activeFile?.id
                                Button {
                                    selectedFileID = file.id
                                } label: {
                                    Text(file.name)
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

                    if let file = activeFile {
                        VStack(alignment: .leading, spacing: 0) {
                            Text("\(file.hunkHeader) · \(file.path)")
                                .font(.system(size: 11, design: .monospaced))
                                .foregroundStyle(pal.textMuted)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(pal.diffHunkBg)

                            ForEach(file.lines) { line in
                                let bg: Color = switch line.kind {
                                case .addition: pal.diffAddBg
                                case .deletion: pal.diffDelBg
                                case .context: .clear
                                }
                                let fg: Color = switch line.kind {
                                case .addition: pal.success
                                case .deletion: pal.danger
                                case .context: pal.textSecondary
                                }
                                let prefix: String = switch line.kind {
                                case .addition: "+"
                                case .deletion: "-"
                                case .context: " "
                                }
                                HStack(alignment: .top, spacing: 8) {
                                    Text("\(line.lineNumber)")
                                        .font(.system(size: 10.5, design: .monospaced))
                                        .foregroundStyle(pal.textMuted)
                                        .frame(width: 28, alignment: .trailing)
                                    Text("\(prefix) \(line.text)")
                                        .font(.system(size: 11.5, design: .monospaced))
                                        .foregroundStyle(fg)
                                        .frame(maxWidth: .infinity, alignment: .leading)
                                }
                                .padding(.horizontal, 8)
                                .padding(.vertical, 2)
                                .background(bg)
                            }
                        }
                        .background(pal.codeBg)
                        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                .strokeBorder(pal.border, lineWidth: 1)
                        )
                    }
                }
            }
            .padding(14)
        }
    }

    private func chatBody(bot: BotModel, worker: BotWorker) -> some View {
        let isStreaming = store.isBotWorkerStreaming(botID: bot.id, workerID: worker.id)
        return VStack(spacing: 0) {
            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 14) {
                    if !worker.summary.isEmpty && worker.messages.isEmpty {
                        CoveMarkdownView(worker.summary, baseFontSize: 14)
                    }
                    ForEach(worker.messages) { msg in
                        if msg.kind == "user" {
                            Text(msg.text)
                                .font(.system(size: 14))
                                .foregroundStyle(pal.text)
                                .padding(.horizontal, 13)
                                .padding(.vertical, 10)
                                .background(RoundedRectangle(cornerRadius: 18, style: .continuous).fill(pal.surfaceMuted))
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
                            }
                        }
                    }
                }
                .padding(14)
            }

            HStack(spacing: 8) {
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

                if isStreaming {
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
                    let canSend = !currentDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    Button {
                        let text = currentDraft
                        store.setBotWorkerDraft("", botID: bot.id, workerID: worker.id)
                        Task { await store.sendBotWorkerMessage(botID: bot.id, workerID: worker.id, text: text) }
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
            .padding(.vertical, 9)
            .overlay(alignment: .top) {
                Rectangle().fill(pal.borderSubtle).frame(height: 1)
            }
        }
    }
}
