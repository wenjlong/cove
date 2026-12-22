import SwiftUI

/// Mobile single-column Unified Diff inspector with subtle Go syntax highlighting,
/// desktop-parity "+ 引用到对话" quoting, line-wrap toggle, and sticky Commit/PR actions.
public struct DiffReviewView: View {
    @Bindable var store: CoveStore
    public let thread: AgentThread
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n
    @State private var showCommitSheet = false
    @State private var showCreatePRSheet = false
    @State private var showPRSheet = false
    @State private var pendingCreatePR = false
    @State private var showReviewNotes = false

    public init(store: CoveStore, thread: AgentThread) {
        self.store = store
        self.thread = thread
    }

    private var activeFile: DiffFile? {
        store.selectedDiffFile(for: thread)
    }

    public var body: some View {
        ZStack(alignment: .bottom) {
            VStack(spacing: 0) {
                // Toolbar: stats + quote in chat + line wrap
                HStack(spacing: 8) {
                    HStack(spacing: 6) {
                        Text(l10n.tf("diff.filesCount", ["count": "\(thread.diffs.count)"]))
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(pal.textSecondary)
                        Text("+\(thread.added)")
                            .font(.system(size: 12, weight: .semibold, design: .monospaced))
                            .foregroundStyle(pal.success)
                        Text("-\(thread.deleted)")
                            .font(.system(size: 12, weight: .semibold, design: .monospaced))
                            .foregroundStyle(pal.danger)
                        CoveDiffSquares(added: thread.added, deleted: thread.deleted)
                    }

                    Spacer(minLength: 4)

                    if store.host?.supportsReviewNotes != false {
                        Button {
                            showReviewNotes = true
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "note.text")
                                    .font(.system(size: 11, weight: .semibold))
                                Text(thread.reviewNotes.isEmpty
                                    ? l10n.t("notes.shortLabel")
                                    : "\(thread.reviewNotes.count)")
                                    .font(.system(size: 11, weight: .medium))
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
                        .buttonStyle(CovePressButtonStyle(pressedScale: 0.96))
                        .accessibilityLabel(l10n.t("notes.title"))
                    }

                    if let file = activeFile {
                        Button {
                            store.quoteFileInChat(threadID: thread.id, file: file)
                        } label: {
                            Text(l10n.t("diff.quoteInChat"))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(pal.text)
                                .padding(.horizontal, 10)
                                .frame(height: 28)
                                .background(
                                    Capsule()
                                        .fill(pal.surface)
                                        .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                                )
                        }
                        .buttonStyle(CovePressButtonStyle(pressedScale: 0.96, haptic: true))
                    }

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
                }
                .padding(.horizontal, 14)
                .padding(.top, 10)
                .padding(.bottom, 8)
                .overlay(alignment: .bottom) {
                    if thread.diffs.isEmpty {
                        Rectangle().fill(pal.borderSubtle).frame(height: 1)
                    }
                }

                // File selector strip (only rendered when changed files exist)
                if !thread.diffs.isEmpty {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(thread.diffs) { file in
                                let isSelected = file.id == activeFile?.id
                                Button {
                                    withAnimation(CoveMotion.fast) {
                                        store.selectedDiffFileIDByThread[thread.id] = file.id
                                    }
                                } label: {
                                    HStack(spacing: 6) {
                                        Text(file.changeKind)
                                            .font(.system(size: 10, weight: .bold, design: .monospaced))
                                            .frame(width: 16, height: 16)
                                            .background(
                                                RoundedRectangle(cornerRadius: 4, style: .continuous)
                                                    .fill(kindBg(file.changeKind, selected: isSelected))
                                            )
                                            .foregroundStyle(kindFg(file.changeKind, selected: isSelected))

                                        Text(file.name)
                                            .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                                        Text("+\(file.added) -\(file.deleted)")
                                            .font(.system(size: 11, design: .monospaced))
                                            .opacity(0.72)
                                    }
                                    .foregroundStyle(isSelected ? pal.primaryText : pal.textSecondary)
                                    .padding(.horizontal, 11)
                                    .frame(height: 32)
                                    .background(
                                        Capsule()
                                            .fill(isSelected ? pal.primaryBg : pal.surface)
                                            .overlay(
                                                Capsule()
                                                    .strokeBorder(isSelected ? Color.clear : pal.border, lineWidth: 1)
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

                // Unified Diff viewport or full-height empty state
                if let file = activeFile {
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
                        .padding(.bottom, 102)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    VStack(spacing: 12) {
                        Spacer(minLength: 24)
                        Image(systemName: "checkmark.circle")
                            .font(.system(size: 30, weight: .light))
                            .foregroundStyle(pal.textMuted)
                        Text(l10n.t("diff.emptyTitle"))
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(pal.text)
                        Text(l10n.t("diff.emptyDesc"))
                            .font(.system(size: 12.5))
                            .foregroundStyle(pal.textSecondary)
                            .multilineTextAlignment(.center)
                        Button {
                            Task {
                                await store.loadThreadDetailIfLive(id: thread.id)
                            }
                        } label: {
                            HStack(spacing: 6) {
                                Image(systemName: "arrow.clockwise")
                                    .font(.system(size: 12, weight: .semibold))
                                Text(l10n.t("diff.refreshStatus"))
                                    .font(.system(size: 12.5, weight: .medium))
                            }
                            .foregroundStyle(pal.text)
                            .padding(.horizontal, 14)
                            .frame(height: 36)
                            .background(
                                Capsule()
                                    .fill(pal.surface)
                                    .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                            )
                        }
                        .buttonStyle(CovePressButtonStyle(pressedScale: 0.96))
                        .padding(.top, 4)
                        Spacer(minLength: 96)
                    }
                    .padding(.horizontal, 28)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)

            if store.supportsPRGitActions, thread.workspace != "quick" {
                stickyGitActionBar
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(pal.background)
        .onChange(of: store.supportsPRGitActions) { _, allowed in
            if !allowed {
                showCommitSheet = false
                showCreatePRSheet = false
                showPRSheet = false
                pendingCreatePR = false
            }
        }
        .sheet(isPresented: $showCommitSheet) {
            GitCommitSheet(store: store, thread: thread)
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
                .presentationCornerRadius(24)
        }
        .sheet(isPresented: $showCreatePRSheet) {
            CreatePRSheet(store: store, thread: thread)
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
                .presentationCornerRadius(24)
        }
        .sheet(isPresented: $showReviewNotes) {
            ReviewNotesSheet(store: store, threadID: thread.id)
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
                .presentationCornerRadius(24)
        }
        .sheet(isPresented: $showPRSheet, onDismiss: {
            if pendingCreatePR {
                pendingCreatePR = false
                showCreatePRSheet = true
            }
        }) {
            ThreadPRSheet(
                store: store,
                threadID: thread.id,
                onRequestCreatePR: {
                    pendingCreatePR = true
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationCornerRadius(24)
        }
    }

    private var stickyGitActionBar: some View {
        HStack(spacing: 8) {
            Button {
                showPRSheet = true
            } label: {
                HStack(spacing: 5) {
                    Image(systemName: "arrow.triangle.pull")
                        .font(.system(size: 12, weight: .semibold))
                    Text(thread.prNumber.map { l10n.tf("status.pr", ["number": $0]) } ?? l10n.t("pr.shortLabel"))
                        .font(.system(size: 12.5, weight: .semibold))
                        .lineLimit(1)
                }
                .foregroundStyle(pal.text)
                .padding(.horizontal, 12)
                .frame(height: 44)
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(pal.surface)
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(pal.border, lineWidth: 1)
                        )
                )
            }
            .buttonStyle(CovePressButtonStyle(pressedScale: 0.96, haptic: true))

            CoveSecondaryButton(l10n.t("git.commitShort")) {
                showCommitSheet = true
            }
            .disabled(thread.diffs.isEmpty)
            .opacity(thread.diffs.isEmpty ? 0.45 : 1.0)

            if thread.prNumber == nil {
                CovePrimaryButton(l10n.t("git.createPR"), systemImage: "arrow.triangle.pull") {
                    showCreatePRSheet = true
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.top, 10)
        .padding(.bottom, 12)
        .background(
            pal.background.opacity(0.95)
                .overlay(alignment: .top) {
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                }
        )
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
        return kind == "A" ? pal.successBg : pal.warningBg
    }

    private func kindFg(_ kind: String, selected: Bool) -> Color {
        if selected { return pal.primaryText }
        return kind == "A" ? pal.success : pal.warning
    }
}
