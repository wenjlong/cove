import Foundation
import SwiftUI

/// Remote PTY terminal sheet: REST session list/create/delete/take-control plus a
/// native monospaced buffer fed by the binary WebSocket frame protocol.
/// Gated on the host `terminals` capability and the device `terminal` scope.
struct RemoteTerminalSheet: View {
    @Bindable var store: CoveStore
    let threadID: String?

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var inputText = ""
    @State private var showDeleteConfirm = false
    @State private var pendingDeleteID: String? = nil
    @FocusState private var inputFocused: Bool

    init(store: CoveStore, threadID: String? = nil) {
        self.store = store
        self.threadID = threadID
    }

    var body: some View {
        VStack(spacing: 0) {
            header

            if !store.supportsTerminals {
                centeredNotice(
                    icon: "terminal",
                    title: l10n.t("terminal.unavailable"),
                    message: nil,
                    retry: nil
                )
            } else if let guidance = store.terminalScopeGuidance {
                centeredNotice(
                    icon: "lock.fill",
                    title: l10n.t("terminal.title"),
                    message: guidance,
                    retry: { Task { await store.loadTerminals(threadID: threadID) } }
                )
            } else {
                sessionStrip
                if store.activeTerminalID != nil {
                    terminalViewport
                    controlBar
                    softInputBar
                } else {
                    noSessionView
                }
            }
        }
        .background(pal.background.ignoresSafeArea())
        .task {
            await store.loadTerminals(threadID: threadID)
            if store.supportsTerminals, store.terminalRequiredScope == nil, store.activeTerminalID == nil,
               let first = store.terminals.first(where: { $0.running }) {
                store.attachTerminal(id: first.id)
            }
        }
        .onDisappear {
            store.detachTerminal()
        }
        .alert(l10n.t("terminal.deleteConfirmTitle"), isPresented: $showDeleteConfirm) {
            Button(l10n.t("common.cancel"), role: .cancel) {
                pendingDeleteID = nil
            }
            if let id = pendingDeleteID {
                Button(l10n.t("terminal.delete"), role: .destructive) {
                    let target = id
                    pendingDeleteID = nil
                    Task { await store.deleteTerminal(id: target) }
                }
            }
        } message: {
            Text(l10n.t("terminal.deleteConfirmDesc"))
        }
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 10) {
            Button {
                dismiss()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 13, weight: .bold))
                    .foregroundStyle(pal.textSecondary)
                    .frame(width: 34, height: 34)
                    .background(Circle().fill(pal.surfaceMuted))
            }
            .buttonStyle(.plain)
            .accessibilityLabel(l10n.t("common.close"))

            VStack(alignment: .leading, spacing: 1.5) {
                Text(l10n.t("terminal.title"))
                    .font(.system(size: 17, weight: .bold))
                    .foregroundStyle(pal.text)
                if let thread = threadID.flatMap({ store.thread(id: $0) }) {
                    Text("\(thread.repoName) · \(thread.branch)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                } else if let cwd = store.activeTerminal?.cwd, !cwd.isEmpty {
                    Text(cwd)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
            }

            Spacer(minLength: 6)

            if store.supportsTerminals, store.terminalRequiredScope == nil {
                statusPill
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 16)
        .padding(.bottom, 12)
        .overlay(alignment: .bottom) {
            Rectangle().fill(pal.borderSubtle).frame(height: 1)
        }
    }

    private var statusPill: some View {
        let color: Color = switch store.terminalConnectionState {
        case .connected: store.terminalRunning ? pal.success : pal.textMuted
        case .connecting, .reconnecting: pal.warning
        case .failed: pal.danger
        case .idle, .exited: pal.textMuted
        }
        let background: Color = switch store.terminalConnectionState {
        case .connected: store.terminalRunning ? pal.successBg : pal.surfaceMuted
        case .connecting, .reconnecting: pal.warningBg
        case .failed: pal.dangerBg
        case .idle, .exited: pal.surfaceMuted
        }
        return HStack(spacing: 5) {
            Circle()
                .fill(color)
                .frame(width: 6, height: 6)
            Text(statusLabel)
                .font(.system(size: 11, weight: .semibold))
                .lineLimit(1)
        }
        .foregroundStyle(color)
        .padding(.horizontal, 9)
        .padding(.vertical, 4)
        .background(Capsule().fill(background))
    }

    private var statusLabel: String {
        switch store.terminalConnectionState {
        case .idle: l10n.t("terminal.disconnected")
        case .connecting: l10n.t("terminal.connecting")
        case .reconnecting: l10n.t("terminal.reconnecting")
        case .connected:
            store.terminalRunning ? l10n.t("terminal.connected") : l10n.tf("terminal.exitCode", ["code": "\(store.terminalExitCode)"])
        case .exited:
            l10n.tf("terminal.exitCode", ["code": "\(store.terminalExitCode)"])
        case .failed:
            l10n.t("terminal.disconnected")
        }
    }

    // MARK: - Sessions

    private var sessionStrip: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(store.terminals) { terminal in
                    let selected = terminal.id == store.activeTerminalID
                    Button {
                        store.attachTerminal(id: terminal.id)
                    } label: {
                        HStack(spacing: 5) {
                            Circle()
                                .fill(terminal.running ? pal.success : pal.textMuted)
                                .frame(width: 6, height: 6)
                            Text(sessionLabel(terminal))
                                .font(.system(size: 11.5, weight: selected ? .semibold : .medium, design: .monospaced))
                                .lineLimit(1)
                        }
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
                    .accessibilityLabel(sessionLabel(terminal))
                }

                Button {
                    Task { await store.createTerminal(threadID: threadID, kind: "shell") }
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: "plus")
                            .font(.system(size: 10.5, weight: .bold))
                        Text(l10n.t("terminal.newShell"))
                            .font(.system(size: 11.5, weight: .medium))
                    }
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
                .accessibilityLabel(l10n.t("terminal.newShell"))

                if let threadID, !threadID.isEmpty {
                    Button {
                        Task { await store.createTerminal(threadID: threadID, kind: "tui", reuse: false) }
                    } label: {
                        Text(l10n.t("terminal.newTui"))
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
                    .accessibilityLabel(l10n.t("terminal.newTui"))
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
        }
        .background(pal.stage)
        .overlay(alignment: .bottom) {
            Rectangle().fill(pal.borderSubtle).frame(height: 1)
        }
    }

    private func sessionLabel(_ terminal: RemoteTerminalInfo) -> String {
        if terminal.kind == "tui" {
            return l10n.t("terminal.newTui")
        }
        let cwd = terminal.cwd.trimmingCharacters(in: CharacterSet(charactersIn: "/\\"))
        if cwd.isEmpty { return terminal.id }
        return URL(fileURLWithPath: terminal.cwd).lastPathComponent.isEmpty ? terminal.id : URL(fileURLWithPath: terminal.cwd).lastPathComponent
    }

    // MARK: - Viewport

    private var terminalViewport: some View {
        GeometryReader { geo in
            let cols = max(20, Int((geo.size.width - 24) / 7.4))
            let rows = max(6, Int((geo.size.height - 16) / 16.5))
            ScrollViewReader { proxy in
                ScrollView([.vertical, .horizontal], showsIndicators: true) {
                    VStack(alignment: .leading, spacing: 0) {
                        Text(store.terminalBuffer.text.isEmpty ? " " : store.terminalBuffer.text)
                            .font(.system(size: 12, design: .monospaced))
                            .foregroundStyle(pal.text)
                            .textSelection(.enabled)
                            .fixedSize(horizontal: true, vertical: true)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(12)
                        Color.clear
                            .frame(height: 1)
                            .id("terminal-bottom")
                    }
                }
                .onChange(of: store.terminalBuffer) { _, _ in
                    proxy.scrollTo("terminal-bottom", anchor: .bottom)
                }
            }
            .background(pal.stage)
            .onAppear {
                store.updateTerminalSize(cols: cols, rows: rows)
            }
            .onChange(of: cols) { _, newCols in
                store.updateTerminalSize(cols: newCols, rows: rows)
            }
            .onChange(of: rows) { _, newRows in
                store.updateTerminalSize(cols: cols, rows: newRows)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var controlBar: some View {
        VStack(alignment: .leading, spacing: 6) {
            if let error = store.terminalError, !error.isEmpty {
                HStack(spacing: 6) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 11))
                    Text(error)
                        .font(.system(size: 11.5))
                        .lineLimit(2)
                    Spacer(minLength: 0)
                }
                .foregroundStyle(pal.danger)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(RoundedRectangle(cornerRadius: 9, style: .continuous).fill(pal.dangerBg))
            }
            HStack(spacing: 8) {
                Image(systemName: store.terminalIsController ? "hand.tap.fill" : "eye.fill")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(store.terminalIsController ? pal.success : pal.warning)
                if store.terminalIsController {
                    Text(l10n.t("terminal.youControl"))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(pal.success)
                } else if !store.terminalControllerName.isEmpty {
                    Text(l10n.tf("terminal.viewOnly", ["name": store.terminalControllerName]))
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                        .lineLimit(1)
                } else {
                    Text(l10n.t("terminal.viewOnlyUnknown"))
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                        .lineLimit(1)
                }

                if store.terminalViewers > 0 {
                    Text(l10n.tf("terminal.viewers", ["count": "\(store.terminalViewers)"]))
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                }

                Spacer(minLength: 4)

                if !store.terminalIsController, store.terminalRunning {
                    Button {
                        Task { await store.takeTerminalControl() }
                    } label: {
                        Text(l10n.t("terminal.takeControl"))
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(pal.primaryText)
                            .padding(.horizontal, 10)
                            .frame(height: 28)
                            .background(Capsule().fill(pal.primaryBg))
                    }
                    .buttonStyle(CovePressButtonStyle(pressedScale: 0.95, haptic: true))
                }

                Button {
                    pendingDeleteID = store.activeTerminalID
                    showDeleteConfirm = pendingDeleteID != nil
                } label: {
                    Image(systemName: "trash")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(pal.danger)
                        .frame(width: 30, height: 30)
                        .background(Circle().fill(pal.dangerBg))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(l10n.t("terminal.delete"))
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(pal.surface)
        .overlay(alignment: .top) {
            Rectangle().fill(pal.borderSubtle).frame(height: 1)
        }
    }

    private var softInputBar: some View {
        let canType = store.terminalIsController && store.terminalRunning
        let canSend = canType && !inputText.isEmpty
        return VStack(spacing: 6) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(TerminalSpecialKey.allCases) { key in
                        Button {
                            store.sendTerminalSpecialKey(key)
                        } label: {
                            Text(l10n.t(key.localizationKey))
                                .font(.system(size: 11.5, weight: .semibold, design: .monospaced))
                                .foregroundStyle(canType ? pal.text : pal.textMuted)
                                .padding(.horizontal, 10)
                                .frame(height: 30)
                                .background(
                                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                                        .fill(pal.surface)
                                        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                                )
                        }
                        .buttonStyle(CovePressButtonStyle(pressedScale: 0.95))
                        .disabled(!canType)
                        .accessibilityLabel(l10n.t(key.localizationKey))
                    }
                }
                .padding(.horizontal, 12)
            }

            HStack(spacing: 8) {
                TextField(l10n.t("terminal.inputPlaceholder"), text: $inputText)
                    .font(.system(size: 13, design: .monospaced))
                    .foregroundStyle(pal.text)
                    .focused($inputFocused)
                    .autocorrectionDisabled()
                    .textInputAutocapitalization(.never)
                    .submitLabel(.send)
                    .onSubmit {
                        sendInput()
                    }
                    .disabled(!canType)
                    .padding(.horizontal, 11)
                    .frame(height: 38)
                    .background(
                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                            .fill(pal.surfaceMuted)
                            .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                    )

                Button {
                    sendInput()
                } label: {
                    Image(systemName: "arrow.up")
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(pal.primaryText)
                        .frame(width: 32, height: 32)
                        .background(Circle().fill(pal.primaryBg.opacity(canSend ? 1 : 0.35)))
                }
                .buttonStyle(CovePressButtonStyle(pressedScale: 0.92, haptic: true))
                .disabled(!canSend)
                .accessibilityLabel(l10n.t("terminal.send"))
            }
            .padding(.horizontal, 12)
        }
        .padding(.vertical, 8)
        .background(pal.background)
        .overlay(alignment: .top) {
            Rectangle().fill(pal.borderSubtle).frame(height: 1)
        }
    }

    private func sendInput() {
        let text = inputText
        guard !text.isEmpty, store.terminalIsController, store.terminalRunning else { return }
        store.sendTerminalInput(text, appendReturn: true)
        inputText = ""
    }

    // MARK: - Empty & Notice States

    private var noSessionView: some View {
        VStack(spacing: 12) {
            Spacer()
            if store.isLoadingTerminals {
                ProgressView()
                Text(l10n.t("files.loading"))
                    .font(.system(size: 13))
                    .foregroundStyle(pal.textMuted)
            } else {
                Image(systemName: "terminal")
                    .font(.system(size: 30, weight: .light))
                    .foregroundStyle(pal.textMuted)
                Text(l10n.t("terminal.noSessions"))
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(pal.textSecondary)
                if let error = store.terminalError, !error.isEmpty {
                    Text(error)
                        .font(.system(size: 12))
                        .foregroundStyle(pal.danger)
                        .multilineTextAlignment(.center)
                }
                HStack(spacing: 10) {
                    CovePrimaryButton(l10n.t("terminal.newShell"), systemImage: "plus") {
                        Task { await store.createTerminal(threadID: threadID, kind: "shell") }
                    }
                    if let threadID, !threadID.isEmpty {
                        CoveSecondaryButton(l10n.t("terminal.newTui")) {
                            Task { await store.createTerminal(threadID: threadID, kind: "tui", reuse: false) }
                        }
                    }
                }
                .padding(.top, 4)
            }
            Spacer()
        }
        .padding(.horizontal, 24)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func centeredNotice(icon: String, title: String, message: String?, retry: (() -> Void)?) -> some View {
        VStack(spacing: 12) {
            Spacer()
            Image(systemName: icon)
                .font(.system(size: 30, weight: .light))
                .foregroundStyle(pal.textMuted)
            Text(title)
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(pal.text)
            if let message {
                Text(message)
                    .font(.system(size: 12.5))
                    .foregroundStyle(pal.textSecondary)
                    .multilineTextAlignment(.center)
            }
            if let retry {
                CoveSecondaryButton(l10n.t("common.retry")) {
                    retry()
                }
                .frame(width: 140)
            }
            Spacer()
        }
        .padding(.horizontal, 24)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}
