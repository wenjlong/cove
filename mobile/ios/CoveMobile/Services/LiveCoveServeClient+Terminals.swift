import Foundation

extension LiveCoveServeClient {
    // MARK: - Remote PTY Terminals (`internal/remote/pty_ws.go`)

    public func listTerminals(threadID: String?) async throws -> [RemoteTerminalInfo] {
        let query: [URLQueryItem]
        if let threadID, !threadID.isEmpty {
            query = [URLQueryItem(name: "thread_id", value: threadID)]
        } else {
            query = []
        }
        let data = try await send(method: "GET", path: "api/v1/terminals", queryItems: query, body: nil)
        let dto = try Self.makeDecoder().decode(TerminalListResponseDTO.self, from: data)
        return dto.terminals ?? []
    }

    public func createTerminal(threadID: String?, kind: String, cols: Int, rows: Int, reuse: Bool) async throws -> RemoteTerminalInfo {
        var body: [String: Any] = [
            "kind": kind,
            "cols": cols,
            "rows": rows
        ]
        if let threadID, !threadID.isEmpty {
            body["thread_id"] = threadID
        }
        if reuse {
            body["reuse"] = true
        }
        let data = try await send(method: "POST", path: "api/v1/terminals", body: body)
        return try Self.makeDecoder().decode(RemoteTerminalInfo.self, from: data)
    }

    public func deleteTerminal(id: String) async throws {
        _ = try await send(
            method: "DELETE",
            path: "api/v1/terminals/\(Self.encodePathSegment(id))",
            body: nil
        )
    }

    public func takeTerminalControl(id: String) async throws -> RemoteTerminalInfo {
        let data = try await send(
            method: "POST",
            path: "api/v1/terminals/\(Self.encodePathSegment(id))/control",
            body: [:]
        )
        return try Self.makeDecoder().decode(RemoteTerminalInfo.self, from: data)
    }

    /// Builds the authenticated WebSocket upgrade connection for a host PTY session.
    @MainActor
    func makeTerminalConnection(
        sessionID: String,
        onEvent: @escaping TerminalWebSocketConnection.EventHandler
    ) -> TerminalWebSocketConnection? {
        guard let url = TerminalWebSocketURL.build(baseURL: baseURL, sessionID: sessionID) else {
            return nil
        }
        var request = URLRequest(url: url)
        request.timeoutInterval = 86_400
        request.setValue("Bearer \(credentials.token)", forHTTPHeaderField: "Authorization")
        return TerminalWebSocketConnection(request: request, onEvent: onEvent)
    }
}

private struct TerminalListResponseDTO: Decodable {
    let terminals: [RemoteTerminalInfo]?
}
