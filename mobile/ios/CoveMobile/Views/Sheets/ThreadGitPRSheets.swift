import SwiftUI
import UIKit

private func safeWebURL(_ raw: String) -> URL? {
    let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty,
          let url = URL(string: trimmed),
          let scheme = url.scheme?.lowercased(),
          scheme == "http" || scheme == "https",
          url.host != nil else {
        return nil
    }
    return url
}

private struct RunLogTarget: Identifiable {
    var id: String { runID }
    let runID: String
    let checkName: String
}

/// Sheet showing Pull Request status, CI checks (with log viewer & rerun),
/// and review comments for a workspace thread.
public struct ThreadPRSheet: View {
    @Bindable var store: CoveStore
    public let threadID: String
    public var onRequestCreatePR: (() -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var selectedRunLog: RunLogTarget?

    public init(store: CoveStore, threadID: String, onRequestCreatePR: (() -> Void)? = nil) {
        self.store = store
        self.threadID = threadID
        self.onRequestCreatePR = onRequestCreatePR
    }

    private var thread: AgentThread? {
        store.thread(id: threadID)
    }

    private var pr: PRDetails? {
        store.threadPRsByID[threadID]
    }

    private var isLoading: Bool {
        store.loadingPRThreadIDs.contains(threadID)
    }

    private var errorMessage: String? {
        store.prErrorByThreadID[threadID]
    }

    public var body: some View {
        VStack(spacing: 0) {
            // Header
            HStack(spacing: 10) {
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(l10n.t("pr.title"))
                        .font(.system(size: 17, weight: .bold))
                        .foregroundStyle(pal.text)
                    if let thread {
                        Text("\(thread.repoName) · \(thread.branch)")
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                            .lineLimit(1)
                    }
                }
                Spacer(minLength: 6)

                Button {
                    Task {
                        await store.loadThreadPR(threadID: threadID, refresh: true)
                    }
                } label: {
                    Group {
                        if isLoading {
                            CoveSpinner(size: 13, lineWidth: 1.8)
                                .foregroundStyle(pal.textSecondary)
                        } else {
                            Image(systemName: "arrow.clockwise")
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(pal.textSecondary)
                        }
                    }
                    .frame(width: 32, height: 32)
                    .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
                .disabled(isLoading)
                .accessibilityLabel(l10n.t("pr.refresh"))

                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 32, height: 32)
                        .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(l10n.t("common.close"))
            }
            .padding(.horizontal, 18)
            .padding(.top, 18)
            .padding(.bottom, 12)
            .overlay(alignment: .bottom) {
                Rectangle().fill(pal.borderSubtle).frame(height: 1)
            }

            // Content
            if isLoading && pr == nil {
                VStack(spacing: 10) {
                    Spacer()
                    ProgressView()
                    Text(l10n.t("pr.loading"))
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let errorMessage, pr == nil {
                VStack(spacing: 12) {
                    Spacer()
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 28, weight: .light))
                        .foregroundStyle(pal.warning)
                    Text(errorMessage)
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textSecondary)
                        .multilineTextAlignment(.center)
                    CoveSecondaryButton(l10n.t("common.retry")) {
                        Task { await store.loadThreadPR(threadID: threadID, refresh: true) }
                    }
                    .frame(width: 140)
                    Spacer()
                }
                .padding(.horizontal, 24)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let pr, pr.found {
                ScrollView(showsIndicators: false) {
                    VStack(alignment: .leading, spacing: 14) {
                        if let errorMessage {
                            inlineErrorBanner(errorMessage)
                        }
                        if pr.partial {
                            partialBanner
                        }
                        summaryCard(pr)
                        checksSection(pr)
                        commentsSection(pr)
                    }
                    .padding(16)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                VStack(spacing: 12) {
                    Spacer()
                    Image(systemName: "arrow.triangle.pull")
                        .font(.system(size: 30, weight: .light))
                        .foregroundStyle(pal.textMuted)
                    Text(l10n.t("pr.emptyTitle"))
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(pal.text)
                    Text(l10n.t("pr.emptyDesc"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(pal.textSecondary)
                        .multilineTextAlignment(.center)
                    if let onRequestCreatePR, store.supportsPRGitActions, thread?.workspace != "quick" {
                        CovePrimaryButton(l10n.t("git.createPR"), systemImage: "arrow.triangle.pull") {
                            dismiss()
                            onRequestCreatePR()
                        }
                        .frame(maxWidth: 220)
                        .padding(.top, 4)
                    }
                    Spacer()
                }
                .padding(.horizontal, 28)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .background(pal.background.ignoresSafeArea())
        .task {
            await store.loadThreadPR(threadID: threadID, refresh: false)
        }
        .sheet(item: $selectedRunLog) { target in
            PRRunLogsSheet(
                store: store,
                threadID: threadID,
                runID: target.runID,
                checkName: target.checkName
            )
            .presentationDetents([.large])
            .presentationDragIndicator(.visible)
            .presentationCornerRadius(24)
        }
    }

    private var partialBanner: some View {
        HStack(spacing: 8) {
            Image(systemName: "info.circle")
                .font(.system(size: 13))
                .foregroundStyle(pal.warning)
            Text(l10n.t("pr.partialNotice"))
                .font(.system(size: 12))
                .foregroundStyle(pal.textSecondary)
            Spacer(minLength: 0)
        }
        .padding(11)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(pal.warningBg)
                .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(pal.warningBorder, lineWidth: 1))
        )
    }

    private func inlineErrorBanner(_ message: String) -> some View {
        HStack(alignment: .top, spacing: 8) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 13))
                .foregroundStyle(pal.danger)
            Text(message)
                .font(.system(size: 12))
                .foregroundStyle(pal.danger)
            Spacer(minLength: 0)
        }
        .padding(11)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(pal.dangerBg)
        )
    }

    private func summaryCard(_ pr: PRDetails) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                if !pr.number.isEmpty {
                    Text("#\(pr.number)")
                        .font(.system(size: 12, weight: .bold, design: .monospaced))
                        .foregroundStyle(pal.text)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(Capsule().fill(pal.surfaceMuted))
                }
                if !pr.state.isEmpty {
                    stateBadge(pr.state)
                }
                if pr.isDraft {
                    Text(l10n.t("pr.draft"))
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(pal.textSecondary)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(Capsule().fill(pal.surfaceMuted))
                }
                Spacer(minLength: 4)
                if !pr.ci.isEmpty {
                    ciBadge(pr.ci)
                }
            }

            if !pr.title.isEmpty {
                Text(pr.title)
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(pal.text)
            }

            HStack(spacing: 10) {
                if !pr.headRefName.isEmpty {
                    let sha = pr.headRefOID.isEmpty ? "" : " (\(String(pr.headRefOID.prefix(7))))"
                    Text("\(pr.headRefName)\(sha)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                }
                Spacer(minLength: 4)
                if !pr.reviewDecision.isEmpty {
                    reviewDecisionBadge(pr.reviewDecision)
                }
            }

            if let webURL = safeWebURL(pr.url) {
                Link(destination: webURL) {
                    HStack(spacing: 5) {
                        Image(systemName: "arrow.up.right.square")
                            .font(.system(size: 12, weight: .semibold))
                        Text(l10n.t("pr.openBrowser"))
                            .font(.system(size: 12.5, weight: .medium))
                    }
                    .foregroundStyle(pal.text)
                    .padding(.horizontal, 12)
                    .frame(height: 34)
                    .background(
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .fill(pal.surfaceMuted)
                            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                    )
                }
            }
        }
        .padding(14)
        .background(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .fill(pal.surface)
                .overlay(RoundedRectangle(cornerRadius: 16, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
        )
    }

    private func checksSection(_ pr: PRDetails) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(l10n.tf("pr.checksTitle", ["count": "\(pr.checks.count)"]))
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(pal.textMuted)

            if pr.checks.isEmpty {
                Text(l10n.t("pr.noChecks"))
                    .font(.system(size: 12.5))
                    .foregroundStyle(pal.textMuted)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(13)
                    .background(
                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                            .fill(pal.surface)
                            .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                    )
            } else {
                VStack(spacing: 0) {
                    ForEach(Array(pr.checks.enumerated()), id: \.offset) { idx, check in
                        checkRow(check)
                        if idx < pr.checks.count - 1 {
                            Rectangle().fill(pal.borderSubtle).frame(height: 1)
                        }
                    }
                }
                .background(
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .fill(pal.surface)
                        .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                )
            }
        }
    }

    private func checkRow(_ check: PRCheck) -> some View {
        let st = check.normalizedState
        let isRerunning = store.rerunningPRRunIDs.contains(check.runID)
        return HStack(spacing: 10) {
            checkIcon(st)
            VStack(alignment: .leading, spacing: 2) {
                Text(check.name.isEmpty ? l10n.t("pr.unnamedCheck") : check.name)
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(pal.text)
                    .lineLimit(2)
                Text(checkStateLabel(st))
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(checkColor(st))
            }
            Spacer(minLength: 4)

            if !check.runID.isEmpty {
                Button {
                    selectedRunLog = RunLogTarget(runID: check.runID, checkName: check.name)
                } label: {
                    Text(l10n.t("pr.viewLogs"))
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .padding(.horizontal, 9)
                        .frame(height: 28)
                        .background(
                            Capsule()
                                .fill(pal.surfaceMuted)
                                .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                        )
                }
                .buttonStyle(CovePressButtonStyle(pressedScale: 0.95))

                if st == "failed" || st == "failure" || st == "error" {
                    Button {
                        Task { await store.rerunPRRun(threadID: threadID, runID: check.runID) }
                    } label: {
                        Group {
                            if isRerunning {
                                CoveSpinner(size: 11, lineWidth: 1.5)
                                    .foregroundStyle(pal.danger)
                            } else {
                                Text(l10n.t("pr.rerun"))
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(pal.danger)
                            }
                        }
                        .padding(.horizontal, 9)
                        .frame(height: 28)
                        .background(Capsule().fill(pal.dangerBg))
                    }
                    .buttonStyle(CovePressButtonStyle(pressedScale: 0.95))
                    .disabled(isRerunning)
                }
            }

            if let checkURL = safeWebURL(check.url) {
                Link(destination: checkURL) {
                    Image(systemName: "arrow.up.right")
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(pal.textMuted)
                        .frame(width: 28, height: 28)
                }
                .accessibilityLabel(l10n.t("pr.openBrowser"))
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
    }

    private func commentsSection(_ pr: PRDetails) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(l10n.tf("pr.commentsTitle", ["count": "\(pr.comments.count)"]))
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(pal.textMuted)

            if pr.comments.isEmpty {
                Text(l10n.t("pr.noComments"))
                    .font(.system(size: 12.5))
                    .foregroundStyle(pal.textMuted)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(13)
                    .background(
                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                            .fill(pal.surface)
                            .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                    )
            } else {
                VStack(spacing: 8) {
                    ForEach(Array(pr.comments.enumerated()), id: \.offset) { _, comment in
                        VStack(alignment: .leading, spacing: 6) {
                            HStack(spacing: 6) {
                                if !comment.path.isEmpty {
                                    let location = comment.line > 0 ? "\(comment.path):\(comment.line)" : comment.path
                                    Text(location)
                                        .font(.system(size: 11, weight: .medium, design: .monospaced))
                                        .foregroundStyle(pal.textSecondary)
                                        .lineLimit(1)
                                        .truncationMode(.middle)
                                }
                                Spacer(minLength: 4)
                                if comment.outdated {
                                    Text(l10n.t("pr.outdated"))
                                        .font(.system(size: 10, weight: .semibold))
                                        .foregroundStyle(pal.textMuted)
                                        .padding(.horizontal, 6)
                                        .padding(.vertical, 2)
                                        .background(Capsule().fill(pal.surfaceMuted))
                                }
                                if let commentURL = safeWebURL(comment.url) {
                                    Link(destination: commentURL) {
                                        Image(systemName: "arrow.up.right")
                                            .font(.system(size: 11, weight: .semibold))
                                            .foregroundStyle(pal.textMuted)
                                    }
                                }
                            }
                            Text(comment.body)
                                .font(.system(size: 13))
                                .foregroundStyle(pal.text)
                                .textSelection(.enabled)
                        }
                        .padding(12)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(
                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                .fill(pal.surface)
                                .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                        )
                    }
                }
            }
        }
    }

    private func stateBadge(_ raw: String) -> some View {
        let lower = raw.lowercased()
        let fg: Color = switch lower {
        case "open": pal.success
        case "merged": pal.text
        case "closed": pal.danger
        default: pal.textSecondary
        }
        let bg: Color = switch lower {
        case "open": pal.successBg
        case "merged": pal.surfaceMuted
        case "closed": pal.dangerBg
        default: pal.surfaceMuted
        }
        let label: String = switch lower {
        case "open": l10n.t("pr.stateOpen")
        case "merged": l10n.t("pr.stateMerged")
        case "closed": l10n.t("pr.stateClosed")
        default: raw
        }
        return Text(label)
            .font(.system(size: 10.5, weight: .semibold))
            .foregroundStyle(fg)
            .padding(.horizontal, 7)
            .padding(.vertical, 3)
            .background(Capsule().fill(bg))
    }

    private func ciBadge(_ raw: String) -> some View {
        let lower = raw.lowercased()
        return HStack(spacing: 4) {
            checkIcon(lower, size: 10.5)
            Text(checkStateLabel(lower))
                .font(.system(size: 10.5, weight: .semibold))
        }
        .foregroundStyle(checkColor(lower))
        .padding(.horizontal, 8)
        .padding(.vertical, 3)
        .background(Capsule().fill(checkBackground(lower)))
    }

    private func reviewDecisionBadge(_ raw: String) -> some View {
        let upper = raw.uppercased()
        let fg: Color = switch upper {
        case "APPROVED": pal.success
        case "CHANGES_REQUESTED": pal.danger
        default: pal.warning
        }
        let label: String = switch upper {
        case "APPROVED": l10n.t("pr.reviewApproved")
        case "CHANGES_REQUESTED": l10n.t("pr.reviewChangesRequested")
        case "REVIEW_REQUIRED": l10n.t("pr.reviewRequired")
        default: raw
        }
        return Text(label)
            .font(.system(size: 10.5, weight: .semibold))
            .foregroundStyle(fg)
            .padding(.horizontal, 7)
            .padding(.vertical, 2.5)
            .background(Capsule().fill(fg.opacity(0.12)))
    }

    private func checkIcon(_ state: String, size: CGFloat = 14) -> some View {
        let symbol: String = switch state {
        case "passed", "success": "checkmark.circle.fill"
        case "failed", "failure", "error": "xmark.circle.fill"
        case "pending", "in_progress", "queued": "clock.fill"
        default: "minus.circle.fill"
        }
        return Image(systemName: symbol)
            .font(.system(size: size, weight: .semibold))
            .foregroundStyle(checkColor(state))
    }

    private func checkColor(_ state: String) -> Color {
        switch state {
        case "passed", "success": pal.success
        case "failed", "failure", "error": pal.danger
        case "pending", "in_progress", "queued": pal.warning
        default: pal.textMuted
        }
    }

    private func checkBackground(_ state: String) -> Color {
        switch state {
        case "passed", "success": pal.successBg
        case "failed", "failure", "error": pal.dangerBg
        case "pending", "in_progress", "queued": pal.warningBg
        default: pal.surfaceMuted
        }
    }

    private func checkStateLabel(_ state: String) -> String {
        switch state {
        case "passed", "success": l10n.t("pr.checkPassed")
        case "failed", "failure", "error": l10n.t("pr.checkFailed")
        case "pending", "in_progress", "queued": l10n.t("pr.checkPending")
        case "skipped", "neutral": l10n.t("pr.checkSkipped")
        default: state
        }
    }
}

/// Scrollable monospaced CI run log viewer sheet.
public struct PRRunLogsSheet: View {
    @Bindable var store: CoveStore
    public let threadID: String
    public let runID: String
    public let checkName: String

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var logs: String = ""
    @State private var isLoading: Bool = true
    @State private var errorMessage: String?
    @State private var copied: Bool = false

    public init(store: CoveStore, threadID: String, runID: String, checkName: String) {
        self.store = store
        self.threadID = threadID
        self.runID = runID
        self.checkName = checkName
    }

    public var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 10) {
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(checkName.isEmpty ? l10n.t("pr.logsTitle") : checkName)
                        .font(.system(size: 16, weight: .bold))
                        .foregroundStyle(pal.text)
                        .lineLimit(1)
                    Text("#\(runID)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                }
                Spacer(minLength: 6)

                if !logs.isEmpty {
                    Button {
                        UIPasteboard.general.string = logs
                        CoveHaptics.notify(.success)
                        copied = true
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: copied ? "checkmark" : "doc.on.doc")
                                .font(.system(size: 11.5, weight: .semibold))
                            Text(copied ? l10n.t("code.copied") : l10n.t("code.copy"))
                                .font(.system(size: 11.5, weight: .semibold))
                        }
                        .foregroundStyle(pal.text)
                        .padding(.horizontal, 10)
                        .frame(height: 30)
                        .background(Capsule().fill(pal.surfaceMuted))
                    }
                    .buttonStyle(.plain)
                }

                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 30, height: 30)
                        .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(l10n.t("common.close"))
            }
            .padding(.horizontal, 18)
            .padding(.top, 18)
            .padding(.bottom, 12)
            .overlay(alignment: .bottom) {
                Rectangle().fill(pal.borderSubtle).frame(height: 1)
            }

            if isLoading {
                VStack(spacing: 10) {
                    Spacer()
                    ProgressView()
                    Text(l10n.t("pr.logsLoading"))
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let errorMessage {
                VStack(spacing: 12) {
                    Spacer()
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 26, weight: .light))
                        .foregroundStyle(pal.warning)
                    Text(errorMessage)
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textSecondary)
                        .multilineTextAlignment(.center)
                    CoveSecondaryButton(l10n.t("common.retry")) {
                        Task { await load() }
                    }
                    .frame(width: 140)
                    Spacer()
                }
                .padding(.horizontal, 24)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if logs.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                VStack(spacing: 8) {
                    Spacer()
                    Text(l10n.t("pr.logsEmpty"))
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView([.vertical, .horizontal], showsIndicators: true) {
                    Text(logs)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(pal.text)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(14)
                }
                .background(pal.codeBg)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .background(pal.background.ignoresSafeArea())
        .task {
            await load()
        }
    }

    private func load() async {
        isLoading = true
        errorMessage = nil
        copied = false
        do {
            logs = try await store.fetchPRRunLogs(threadID: threadID, runID: runID)
        } catch {
            errorMessage = error.localizedDescription
        }
        isLoading = false
    }
}

/// Sheet for committing and pushing thread worktree changes.
public struct GitCommitSheet: View {
    @Bindable var store: CoveStore
    public let thread: AgentThread

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var message: String = ""
    @State private var isSubmitting: Bool = false
    @State private var errorMessage: String?

    public init(store: CoveStore, thread: AgentThread) {
        self.store = store
        self.thread = thread
    }

    private var canSubmit: Bool {
        !isSubmitting && !message.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(l10n.t("git.commitTitle"))
                        .font(.system(size: 17, weight: .bold))
                        .foregroundStyle(pal.text)
                    Text("\(thread.branch) · \(l10n.tf("diff.filesCount", ["count": "\(thread.diffs.count)"])) (+\(thread.added) -\(thread.deleted))")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                }
                Spacer()
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 30, height: 30)
                        .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(l10n.t("common.close"))
            }
            .padding(.horizontal, 18)
            .padding(.top, 18)
            .padding(.bottom, 12)

            VStack(alignment: .leading, spacing: 12) {
                if let errorMessage {
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 13))
                            .foregroundStyle(pal.danger)
                        Text(errorMessage)
                            .font(.system(size: 12.5))
                            .foregroundStyle(pal.danger)
                        Spacer(minLength: 0)
                    }
                    .padding(11)
                    .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(pal.dangerBg))
                }

                Text(l10n.t("git.commitMessageLabel"))
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(pal.textMuted)

                TextEditor(text: $message)
                    .font(.system(size: 14))
                    .foregroundStyle(pal.text)
                    .scrollContentBackground(.hidden)
                    .padding(10)
                    .frame(minHeight: 110, maxHeight: 180)
                    .background(
                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                            .fill(pal.background)
                            .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                    )
                    .overlay(alignment: .topLeading) {
                        if message.isEmpty {
                            Text(l10n.t("git.commitMessagePlaceholder"))
                                .font(.system(size: 13.5))
                                .foregroundStyle(pal.textMuted)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 18)
                                .allowsHitTesting(false)
                        }
                    }

                Spacer(minLength: 0)

                CovePrimaryButton(
                    isSubmitting ? l10n.t("git.committing") : l10n.t("git.commitSubmit"),
                    systemImage: isSubmitting ? nil : "arrow.up.circle",
                    minHeight: 48
                ) {
                    guard canSubmit else { return }
                    let trimmed = message.trimmingCharacters(in: .whitespacesAndNewlines)
                    isSubmitting = true
                    errorMessage = nil
                    Task {
                        let result = await store.commitThreadChanges(threadID: thread.id, message: trimmed)
                        isSubmitting = false
                        switch result {
                        case .success:
                            dismiss()
                        case .failure(let err):
                            errorMessage = err.localizedDescription
                        }
                    }
                }
                .opacity(canSubmit ? 1.0 : 0.45)
                .disabled(!canSubmit)
            }
            .padding(.horizontal, 18)
            .padding(.bottom, 18)
        }
        .background(pal.surface.ignoresSafeArea())
    }
}

/// Sheet for opening a GitHub Pull Request from the thread's branch.
public struct CreatePRSheet: View {
    @Bindable var store: CoveStore
    public let thread: AgentThread

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var title: String
    @State private var bodyText: String = ""
    @State private var isSubmitting: Bool = false
    @State private var errorMessage: String?

    public init(store: CoveStore, thread: AgentThread) {
        self.store = store
        self.thread = thread
        _title = State(initialValue: thread.title)
    }

    private var canSubmit: Bool {
        !isSubmitting && !title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(l10n.t("git.createPRTitle"))
                        .font(.system(size: 17, weight: .bold))
                        .foregroundStyle(pal.text)
                    Text("\(thread.branch) → \(thread.baseBranch)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                }
                Spacer()
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 30, height: 30)
                        .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(l10n.t("common.close"))
            }
            .padding(.horizontal, 18)
            .padding(.top, 18)
            .padding(.bottom, 12)

            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 12) {
                    if let errorMessage {
                        HStack(alignment: .top, spacing: 8) {
                            Image(systemName: "exclamationmark.triangle.fill")
                                .font(.system(size: 13))
                                .foregroundStyle(pal.danger)
                            Text(errorMessage)
                                .font(.system(size: 12.5))
                                .foregroundStyle(pal.danger)
                            Spacer(minLength: 0)
                        }
                        .padding(11)
                        .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(pal.dangerBg))
                    }

                    VStack(alignment: .leading, spacing: 6) {
                        Text(l10n.t("git.prTitleLabel"))
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(pal.textMuted)
                        TextField(l10n.t("git.prTitlePlaceholder"), text: $title)
                            .font(.system(size: 14))
                            .foregroundStyle(pal.text)
                            .padding(.horizontal, 12)
                            .frame(height: 44)
                            .background(
                                RoundedRectangle(cornerRadius: 12, style: .continuous)
                                    .fill(pal.background)
                                    .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                            )
                    }

                    VStack(alignment: .leading, spacing: 6) {
                        Text(l10n.t("git.prBodyLabel"))
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(pal.textMuted)
                        TextEditor(text: $bodyText)
                            .font(.system(size: 14))
                            .foregroundStyle(pal.text)
                            .scrollContentBackground(.hidden)
                            .padding(10)
                            .frame(minHeight: 120, maxHeight: 200)
                            .background(
                                RoundedRectangle(cornerRadius: 14, style: .continuous)
                                    .fill(pal.background)
                                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                            )
                            .overlay(alignment: .topLeading) {
                                if bodyText.isEmpty {
                                    Text(l10n.t("git.prBodyPlaceholder"))
                                        .font(.system(size: 13.5))
                                        .foregroundStyle(pal.textMuted)
                                        .padding(.horizontal, 14)
                                        .padding(.vertical, 18)
                                        .allowsHitTesting(false)
                                }
                            }
                    }
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 16)
            }

            VStack(spacing: 0) {
                CovePrimaryButton(
                    isSubmitting ? l10n.t("git.creatingPR") : l10n.t("git.createPRSubmit"),
                    systemImage: isSubmitting ? nil : "arrow.triangle.pull",
                    minHeight: 48
                ) {
                    guard canSubmit else { return }
                    let trimmedTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
                    let trimmedBody = bodyText.trimmingCharacters(in: .whitespacesAndNewlines)
                    isSubmitting = true
                    errorMessage = nil
                    Task {
                        let result = await store.createThreadPR(threadID: thread.id, title: trimmedTitle, body: trimmedBody)
                        isSubmitting = false
                        switch result {
                        case .success:
                            dismiss()
                        case .failure(let err):
                            errorMessage = err.localizedDescription
                        }
                    }
                }
                .opacity(canSubmit ? 1.0 : 0.45)
                .disabled(!canSubmit)
            }
            .padding(.horizontal, 18)
            .padding(.top, 8)
            .padding(.bottom, 18)
        }
        .background(pal.surface.ignoresSafeArea())
    }
}
