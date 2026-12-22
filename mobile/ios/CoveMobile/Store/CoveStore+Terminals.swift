import Foundation
import SwiftUI

extension CoveStore {
    // MARK: - Capability & Scope State

    /// Remote terminals are gated on the host `terminals` capability and the device `terminal` scope.
    public var supportsTerminals: Bool {
        host?.supportsTerminals == true
    }

    public var activeTerminal: RemoteTerminalInfo? {
        guard let activeTerminalID else { return nil }
        return terminals.first(where: { $0.id == activeTerminalID })
    }

    public var terminalIsController: Bool {
        terminalControl.isController == true
    }

    public var terminalRunning: Bool {
        terminalControl.running ?? activeTerminal?.running ?? false
    }

    public var terminalViewers: Int {
        terminalControl.viewers ?? activeTerminal?.viewers ?? 0
    }

    public var terminalControllerName: String {
        let name = terminalControl.controllerName ?? activeTerminal?.controllerName ?? ""
        return name.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    public var terminalExitCode: Int {
        terminalControl.exitCode ?? activeTerminal?.exitCode ?? 0
    }

    public var terminalScopeGuidance: String? {
        guard terminalRequiredScope != nil else { return nil }
        return l10n.t("terminal.scopeRequired")
    }

    // MARK: - REST Session Management

    public func loadTerminals(threadID: String? = nil) async {
        guard supportsTerminals else {
            terminals = []
            return
        }
        guard let activeClient = client else {
            terminalError = CoveRemoteError.notConnected.localizedDescription
            return
        }
        isLoadingTerminals = true
        defer { isLoadingTerminals = false }
        do {
            terminals = try await activeClient.listTerminals(threadID: threadID)
            terminalError = nil
            terminalRequiredScope = nil
        } catch CoveRemoteError.forbiddenScope(let scope, _) where scope == "terminal" {
            terminalRequiredScope = scope
            terminalError = l10n.t("terminal.scopeRequired")
            terminals = []
        } catch {
            terminalError = error.localizedDescription
        }
    }

    public func createTerminal(
        threadID: String? = nil,
        kind: String = "shell",
        cols: Int? = nil,
        rows: Int? = nil,
        reuse: Bool = true
    ) async {
        guard supportsTerminals else {
            terminalError = l10n.t("terminal.unavailable")
            return
        }
        guard let activeClient = client else {
            terminalError = CoveRemoteError.notConnected.localizedDescription
            return
        }
        let useCols = max(20, cols ?? terminalDesiredCols)
        let useRows = max(6, rows ?? terminalDesiredRows)
        do {
            let info = try await activeClient.createTerminal(
                threadID: threadID,
                kind: kind,
                cols: useCols,
                rows: useRows,
                reuse: reuse
            )
            if let idx = terminals.firstIndex(where: { $0.id == info.id }) {
                terminals[idx] = info
            } else {
                terminals.append(info)
            }
            terminalError = nil
            terminalRequiredScope = nil
            attachTerminal(id: info.id)
        } catch CoveRemoteError.forbiddenScope(let scope, _) where scope == "terminal" {
            terminalRequiredScope = scope
            terminalError = l10n.t("terminal.scopeRequired")
        } catch {
            terminalError = error.localizedDescription
            showToast(title: l10n.t("terminal.createFailed"), subtitle: error.localizedDescription)
        }
    }

    public func deleteTerminal(id: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.deleteTerminal(id: id)
            terminals.removeAll { $0.id == id }
            if activeTerminalID == id {
                closeTerminalSocket()
                activeTerminalID = nil
                terminalConnectionState = .idle
                terminalControl = TerminalControlFrame(type: "hello")
                terminalBuffer.reset()
            }
        } catch {
            showToast(title: l10n.t("terminal.deleteFailed"), subtitle: error.localizedDescription)
        }
    }

    public func takeTerminalControl(id: String? = nil) async {
        guard let targetID = id ?? activeTerminalID, let activeClient = client else { return }
        do {
            let info = try await activeClient.takeTerminalControl(id: targetID)
            if let idx = terminals.firstIndex(where: { $0.id == targetID }) {
                terminals[idx] = info
            }
            if activeTerminalID == targetID {
                terminalControl.controllerID = info.controllerID
                terminalControl.controllerName = info.controllerName
                terminalControl.viewers = info.viewers
                if let live = liveClient, info.controllerID == live.credentials.deviceID {
                    terminalControl.isController = true
                }
            }
            terminalError = nil
        } catch CoveRemoteError.forbiddenScope(let scope, _) where scope == "terminal" {
            terminalRequiredScope = scope
            terminalError = l10n.t("terminal.scopeRequired")
        } catch {
            showToast(title: l10n.t("terminal.controlFailed"), subtitle: error.localizedDescription)
        }
    }

    // MARK: - WebSocket Attachment & Frame Handling

    public func attachTerminal(id: String) {
        guard let live = liveClient else {
            terminalError = CoveRemoteError.notConnected.localizedDescription
            return
        }
        closeTerminalSocket()
        guard let info = terminals.first(where: { $0.id == id }) else {
            terminalError = l10n.t("terminal.loadFailed")
            return
        }
        activeTerminalID = id
        terminalBuffer = TerminalBuffer(columns: max(20, terminalDesiredCols > 0 ? terminalDesiredCols : info.cols))
        terminalControl = TerminalControlFrame(
            type: "hello",
            sessionID: id,
            cols: info.cols,
            rows: info.rows,
            controllerID: info.controllerID,
            controllerName: info.controllerName,
            isController: nil,
            viewers: info.viewers,
            running: info.running,
            exitCode: info.exitCode
        )
        terminalConnectionState = .connecting
        terminalError = nil
        guard let connection = live.makeTerminalConnection(sessionID: id, onEvent: { [weak self] event in
            self?.handleTerminalEvent(event)
        }) else {
            terminalConnectionState = .failed
            terminalError = l10n.t("terminal.loadFailed")
            return
        }
        terminalConnection = connection
        connection.connect()
    }

    public func detachTerminal() {
        closeTerminalSocket()
        activeTerminalID = nil
        terminalConnectionState = .idle
        terminalControl = TerminalControlFrame(type: "hello")
    }

    func closeTerminalSocket() {
        terminalConnection?.close()
        terminalConnection = nil
    }

    func resetRemoteToolsForHostChange() {
        closeTerminalSocket()
        terminals = []
        activeTerminalID = nil
        terminalBuffer = TerminalBuffer()
        terminalControl = TerminalControlFrame(type: "hello")
        terminalConnectionState = .idle
        terminalError = nil
        terminalRequiredScope = nil
        isLoadingTerminals = false
        terminalDesiredCols = 100
        terminalDesiredRows = 28
    }

    internal func handleTerminalEvent(_ event: TerminalSocketEvent) {
        switch event {
        case .connected:
            terminalConnectionState = .connected
            sendTerminalResize()
        case .frame(let frame):
            switch frame {
            case .data(let data):
                terminalBuffer.feed(data)
            case .control(let control):
                handleTerminalControl(control)
            }
        case .disconnected(let message):
            guard activeTerminalID != nil else { return }
            if terminalConnectionState == .exited || terminalConnectionState == .idle { return }
            terminalConnectionState = .failed
            if let message, !message.isEmpty {
                terminalError = message
            }
        }
    }

    internal func handleTerminalControl(_ control: TerminalControlFrame) {
        switch control.type {
        case "hello", "control":
            terminalControl = control
            if let cols = control.cols {
                terminalBuffer.resize(columns: cols)
            }
            syncActiveTerminalInfo(from: control)
            if control.rejected == true {
                showToast(title: l10n.t("terminal.controlFailed"), subtitle: l10n.t("terminal.controlRejected"))
            }
            if control.running == false {
                terminalConnectionState = .exited
            }
        case "resized":
            if let cols = control.cols {
                terminalBuffer.resize(columns: cols)
            }
            if let cols = control.cols, let rows = control.rows,
               let id = activeTerminalID, let idx = terminals.firstIndex(where: { $0.id == id }) {
                terminals[idx].cols = cols
                terminals[idx].rows = rows
            }
        case "exit":
            terminalControl.running = false
            if let code = control.exitCode { terminalControl.exitCode = code }
            syncActiveTerminalInfo(from: control)
            if let id = activeTerminalID, let idx = terminals.firstIndex(where: { $0.id == id }) {
                terminals[idx].running = false
                if let code = control.exitCode { terminals[idx].exitCode = code }
            }
            terminalConnectionState = .exited
        case "ping":
            let sessionID = control.sessionID ?? activeTerminalID
            let connection = terminalConnection
            Task { @MainActor in
                try? await connection?.sendControl(TerminalControlFrame(type: "pong", sessionID: sessionID))
            }
        case "pong", "replay_done":
            break
        default:
            break
        }
    }

    private func syncActiveTerminalInfo(from control: TerminalControlFrame) {
        guard let id = activeTerminalID, let idx = terminals.firstIndex(where: { $0.id == id }) else { return }
        if let cols = control.cols { terminals[idx].cols = cols }
        if let rows = control.rows { terminals[idx].rows = rows }
        if let running = control.running { terminals[idx].running = running }
        if let code = control.exitCode { terminals[idx].exitCode = code }
        if let controllerID = control.controllerID { terminals[idx].controllerID = controllerID }
        if let controllerName = control.controllerName { terminals[idx].controllerName = controllerName }
        if let viewers = control.viewers { terminals[idx].viewers = viewers }
    }

    // MARK: - Input & Resize

    public func sendTerminalInput(_ text: String, appendReturn: Bool = false) {
        guard !text.isEmpty || appendReturn else { return }
        var payload = Data(text.utf8)
        if appendReturn {
            payload.append(0x0D)
        }
        sendTerminalPayload(payload)
    }

    public func sendTerminalSpecialKey(_ key: TerminalSpecialKey) {
        sendTerminalPayload(key.data)
    }

    private func sendTerminalPayload(_ payload: Data) {
        guard !payload.isEmpty else { return }
        if terminalControl.isController == false {
            showToast(title: l10n.t("terminal.controlFailed"), subtitle: l10n.t("terminal.controlRejected"))
            return
        }
        guard let connection = terminalConnection else { return }
        Task { @MainActor [weak self] in
            do {
                try await connection.sendDataPayload(payload)
            } catch {
                self?.terminalError = error.localizedDescription
            }
        }
    }

    public func updateTerminalSize(cols: Int, rows: Int) {
        let clampedCols = max(20, min(240, cols))
        let clampedRows = max(6, min(120, rows))
        terminalDesiredCols = clampedCols
        terminalDesiredRows = clampedRows
        terminalBuffer.resize(columns: clampedCols)
        sendTerminalResize()
    }

    private func sendTerminalResize() {
        guard let connection = terminalConnection, let id = activeTerminalID else { return }
        let cols = terminalDesiredCols
        let rows = terminalDesiredRows
        Task { @MainActor in
            try? await connection.sendControl(TerminalControlFrame(
                type: "resize",
                sessionID: id,
                cols: cols,
                rows: rows
            ))
        }
    }
}
