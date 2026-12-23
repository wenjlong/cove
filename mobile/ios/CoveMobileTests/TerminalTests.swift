import Foundation
import Testing
@testable import CoveMobile

private final class TerminalStubBackend: CoveBackendClient, @unchecked Sendable {
    var snapshot: WorkspaceSnapshot
    var listed: [RemoteTerminalInfo]
    var threadScopedListed: [RemoteTerminalInfo] = []
    var listCalls: [String?] = []
    var deletedIDs: [String] = []
    var takenControlIDs: [String] = []
    var includeTerminalsCapability: Bool
    var throwTerminalScope = false

    init(includeTerminalsCapability: Bool = true) {
        self.includeTerminalsCapability = includeTerminalsCapability
        self.listed = [
            RemoteTerminalInfo(
                id: "term-1", threadID: "t1", kind: "shell", cwd: "/synthetic/work",
                cols: 100, rows: 28, running: true, exitCode: 0,
                controllerID: "dev-other", controllerName: "Other Phone", viewers: 1
            )
        ]
        self.snapshot = WorkspaceSnapshot(
            host: HostProfile(
                id: "host-term",
                name: "Terminal Host",
                tailscaleHost: "http://127.0.0.1:8420",
                latencyMs: 3,
                isOnline: true,
                sseConnected: true,
                version: "v0.6.0",
                latencyHistory: [3],
                capabilities: includeTerminalsCapability ? ["files", "terminals"] : ["files"]
            ),
            repos: [],
            agents: [],
            threads: [
                AgentThread(
                    id: "t1", title: "Thread", snippet: "ready", repoName: "demo", branch: "main",
                    baseBranch: "main", provider: .claude, model: "Claude", status: .ready,
                    timeLabel: "now", added: 0, deleted: 0, prNumber: nil, messages: [], diffs: []
                )
            ],
            approvals: []
        )
    }

    func fetchSnapshot(refreshDiffs: Bool) async throws -> WorkspaceSnapshot { snapshot }
    func listDirectory(path: String) async throws -> HostDirListing {
        HostDirListing(currentPath: path, parentPath: nil, isGitRepo: false, entries: [])
    }
    func registerRepo(path: String) async throws -> HostRepo {
        HostRepo(id: "r", name: "demo", path: path, baseBranch: "main", branches: ["main"])
    }
    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws {}
    func resolveApproval(id: String, decision: ApprovalDecision) async throws {}
    func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String { "" }
    func createThread(draft: NewTaskDraft) async throws -> AgentThread { snapshot.threads[0] }
    func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread {
        snapshot.threads[0]
    }
    func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws {}
    func pairHost(qrPayload: String) async throws -> HostProfile { snapshot.host }

    func listTerminals(threadID: String?) async throws -> [RemoteTerminalInfo] {
        listCalls.append(threadID)
        if throwTerminalScope {
            throw CoveRemoteError.forbiddenScope("terminal", "missing required scope: terminal")
        }
        if let threadID, !threadID.isEmpty {
            return threadScopedListed
        }
        return listed
    }
    func deleteTerminal(id: String) async throws {
        deletedIDs.append(id)
    }
    func takeTerminalControl(id: String) async throws -> RemoteTerminalInfo {
        takenControlIDs.append(id)
        let base = listed.first(where: { $0.id == id }) ?? listed[0]
        return RemoteTerminalInfo(
            id: id, threadID: base.threadID, kind: base.kind, cwd: base.cwd,
            cols: base.cols, rows: base.rows, running: base.running, exitCode: base.exitCode,
            controllerID: "dev-self", controllerName: "This Phone",
            viewers: base.viewers, createdAt: base.createdAt
        )
    }
}

private final class MockTerminalURLProtocol: URLProtocol, @unchecked Sendable {
    nonisolated(unsafe) static var handler: ((URLRequest) throws -> (Int, Data))?

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        guard let handler = Self.handler else {
            client?.urlProtocol(self, didFailWithError: URLError(.badURL))
            return
        }
        do {
            let (status, data) = try handler(request)
            let resp = HTTPURLResponse(
                url: request.url!,
                statusCode: status,
                httpVersion: nil,
                headerFields: ["Content-Type": "application/json"]
            )!
            client?.urlProtocol(self, didReceive: resp, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }

    override func stopLoading() {}
}

private func readTerminalRequestBody(_ request: URLRequest) -> [String: Any]? {
    let data: Data?
    if let body = request.httpBody {
        data = body
    } else if let stream = request.httpBodyStream {
        stream.open()
        defer { stream.close() }
        var buf = Data()
        let temp = UnsafeMutablePointer<UInt8>.allocate(capacity: 4096)
        defer { temp.deallocate() }
        while stream.hasBytesAvailable {
            let read = stream.read(temp, maxLength: 4096)
            if read <= 0 { break }
            buf.append(temp, count: read)
        }
        data = buf
    } else {
        data = nil
    }
    guard let data, !data.isEmpty else { return nil }
    return (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
}

@Suite(.serialized)
struct TerminalTests {
    // MARK: - Binary frame codec

    @Test func binaryFrameCodecRoundTripsDataAndControlFrames() throws {
        let dataPayload = Data("hello\r\n".utf8)
        let encodedData = TerminalFrameCodec.encodeData(dataPayload)
        #expect(encodedData.first == TerminalFrameCodec.dataMarker)
        #expect(encodedData == Data([0x00]) + dataPayload)
        #expect(TerminalFrameCodec.decode(encodedData) == .data(dataPayload))
        #expect(TerminalFrameCodec.decode(TerminalFrameCodec.encodeData(Data())) == .data(Data()))

        let control = TerminalControlFrame(
            type: "hello",
            sessionID: "term-1",
            cols: 120,
            rows: 36,
            width: 960,
            height: 576,
            controllerID: "dev-1",
            controllerName: "Phone A",
            isController: true,
            viewers: 2,
            running: true,
            exitCode: 0,
            rejected: false,
            message: "ready"
        )
        let encodedControl = try TerminalFrameCodec.encodeControl(control)
        #expect(encodedControl.first == TerminalFrameCodec.controlMarker)
        let jsonObject = try #require(JSONSerialization.jsonObject(with: encodedControl.dropFirst()) as? [String: Any])
        #expect(jsonObject["type"] as? String == "hello")
        #expect(jsonObject["session_id"] as? String == "term-1")
        #expect(jsonObject["controller_name"] as? String == "Phone A")
        #expect(jsonObject["is_controller"] as? Bool == true)
        #expect(jsonObject["exit_code"] as? Int == 0)
        #expect(TerminalFrameCodec.decode(encodedControl) == .control(control))
        #expect(TerminalFrameCodec.decodeControl(encodedControl) == control)
        #expect(TerminalFrameCodec.decodeControl(encodedData) == nil)

        // Decodes minimal server control JSON with omitted optional fields.
        let minimal = Data([0x01]) + Data(#"{"type":"exit","session_id":"s","exit_code":7}"#.utf8)
        let decoded = try #require(TerminalFrameCodec.decodeControl(minimal))
        #expect(decoded.type == "exit")
        #expect(decoded.exitCode == 7)
        #expect(decoded.cols == nil)
        #expect(decoded.isController == nil)

        #expect(TerminalFrameCodec.decode(Data()) == nil)
        #expect(TerminalFrameCodec.decode(Data([0x09, 0x01])) == nil)
        #expect(TerminalFrameCodec.decode(Data([0x01]) + Data("not-json".utf8)) == nil)
    }

    @Test func specialKeysMapToExpectedTerminalBytes() {
        #expect(TerminalSpecialKey.escape.bytes == [0x1B])
        #expect(TerminalSpecialKey.tab.bytes == [0x09])
        #expect(TerminalSpecialKey.ctrlC.bytes == [0x03])
        #expect(TerminalSpecialKey.up.bytes == [0x1B, 0x5B, 0x41])
        #expect(TerminalSpecialKey.down.bytes == [0x1B, 0x5B, 0x42])
        #expect(TerminalSpecialKey.right.bytes == [0x1B, 0x5B, 0x43])
        #expect(TerminalSpecialKey.left.bytes == [0x1B, 0x5B, 0x44])
        #expect(TerminalSpecialKey.ctrlC.data == Data([0x03]))
        #expect(TerminalSpecialKey.allCases.count == 7)
        #expect(TerminalSpecialKey.ctrlC.localizationKey == "terminal.keyCtrlC")
    }

    @Test func websocketURLBuilderMapsSchemesAndEscapesSessionID() {
        let wss = TerminalWebSocketURL.build(baseURL: URL(string: "https://cove.example:8420")!, sessionID: "term-1")
        #expect(wss?.absoluteString == "wss://cove.example:8420/api/v1/terminals/term-1/ws")
        let ws = TerminalWebSocketURL.build(baseURL: URL(string: "http://127.0.0.1:8420")!, sessionID: "term/with space")
        #expect(ws?.scheme == "ws")
        #expect(ws?.absoluteString.contains("term%2Fwith%20space") == true)
        #expect(TerminalWebSocketURL.build(baseURL: URL(string: "ftp://127.0.0.1:8420")!, sessionID: "term-1") == nil)
    }

    // MARK: - ANSI stripping & native buffer

    @Test func ansiStripperRemovesCSIAndOSCSequences() {
        let colored = "\u{1B}[31mred\u{1B}[0m and \u{1B}[1;32mgreen\u{1B}[0m"
        #expect(TerminalANSI.strip(colored) == "red and green")

        let oscBEL = "\u{1B}]0;Window Title\u{07}body"
        #expect(TerminalANSI.strip(oscBEL) == "body")

        let oscST = "\u{1B}]8;;https://example.test\u{1B}\\link\u{1B}]8;;\u{1B}\\ tail"
        #expect(TerminalANSI.strip(oscST) == "link tail")

        let dcs = "\u{1B}P1;2;3qpayload\u{1B}\\after"
        #expect(TerminalANSI.strip(dcs) == "after")

        #expect(TerminalANSI.strip("plain\r\ntext") == "plain\r\ntext")
    }

    @Test func terminalBufferRendersColorsCarriageReturnsCursorMovesAndScrollback() {
        var buffer = TerminalBuffer(columns: 80, maxLines: 3, maxColumns: 100)
        #expect(buffer.isEmpty)
        #expect(buffer.text == "")

        buffer.feed("\u{1B}[32mhello\u{1B}[0m")
        #expect(buffer.text == "hello")
        buffer.feed("\rH")
        #expect(buffer.text == "Hello")
        buffer.feed("\nworld")
        #expect(buffer.text == "Hello\nworld")

        buffer.feed("\u{1B}[2J\u{1B}[Hreset")
        #expect(buffer.text == "reset")

        // CSI cursor movement + overwrite.
        buffer.feed("\r\u{1B}[2C\u{1B}[K")
        #expect(buffer.text == "re")

        buffer.feed("\u{1B}[Habc\u{1B}[2D!")
        #expect(buffer.text == "a!c")

        // Tab to next 8-column stop and backspace.
        buffer.feed("\u{1B}[2J\u{1B}[Hab\tcd")
        #expect(buffer.text == "ab      cd")
        buffer.feed("\u{1B}[2J\u{1B}[Hab\u{8}X")
        #expect(buffer.text == "aX")

        // OSC title sequences are consumed silently.
        buffer.feed("\u{1B}[2J\u{1B}[H\u{1B}]0;My Title\u{07}ok")
        #expect(buffer.text == "ok")

        // Scrollback keeps only the newest maxLines rows.
        buffer.feed("\u{1B}[2J\u{1B}[Hl1\nl2\nl3\nl4")
        #expect(buffer.text == "l2\nl3\nl4")
    }

    @Test func terminalBufferHandlesSplitUTF8ChunksAndCSIEraseLine() {
        var buffer = TerminalBuffer()
        let data = Data("héllo ✓".utf8)
        buffer.feed(data.prefix(2)) // "h" + first byte of "é"
        buffer.feed(data.dropFirst(2))
        #expect(buffer.text == "héllo ✓")

        buffer.feed("\r\u{1B}[2K")
        #expect(buffer.text == "")

        buffer.feed("abcdef\u{1B}[3D\u{1B}[K")
        // Move left 3 (col 3), erase from cursor to end of line.
        #expect(buffer.text == "abc")

        buffer.feed("\u{1B}[2J\u{1B}[Habcdef\u{1B}[3D\u{1B}[1K")
        // Erase from start of line to cursor replaces the prefix with blanks.
        #expect(buffer.text == "   def")

        buffer.resize(columns: 120)
        #expect(buffer.columns == 120)
        buffer.reset()
        #expect(buffer.isEmpty)
    }

    // MARK: - REST API client

    @Test func liveClientManagesTerminalsOverRESTWithScopeErrorMapping() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockTerminalURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try LiveCoveServeClient(
            credentials: PairedHostCredentials(
                baseURL: "http://127.0.0.1:8420",
                token: "term-token",
                deviceID: "dev-self",
                hostName: "Terminal Host"
            ),
            session: session
        )

        let infoJSON = """
        {"id":"term-1","thread_id":"t1","kind":"shell","cwd":"/synthetic/work","cols":120,"rows":32,"running":true,"viewers":2,"controller_id":"dev-other","controller_name":"Other Phone","created_at":"2026-12-22T00:00:00Z"}
        """
        var requests: [(method: String, path: String, query: String, body: [String: Any]?, auth: String?)] = []
        MockTerminalURLProtocol.handler = { request in
            let url = request.url
            requests.append((
                request.httpMethod ?? "",
                url?.path ?? "",
                url?.query ?? "",
                readTerminalRequestBody(request),
                request.value(forHTTPHeaderField: "Authorization")
            ))
            switch (request.httpMethod ?? "", url?.path ?? "") {
            case ("GET", "/api/v1/terminals"):
                return (200, Data(#"{"terminals":["#.utf8) + Data(infoJSON.utf8) + Data("]}".utf8))
            case ("POST", "/api/v1/terminals"):
                return (201, Data(infoJSON.utf8))
            case ("POST", "/api/v1/terminals/term-1/control"):
                return (200, Data(infoJSON.utf8))
            case ("DELETE", "/api/v1/terminals/term-1"):
                return (200, Data(#"{"ok":true}"#.utf8))
            default:
                return (404, Data(#"{"error":"not found"}"#.utf8))
            }
        }
        defer { MockTerminalURLProtocol.handler = nil }

        let listed = try await client.listTerminals(threadID: "t1")
        #expect(listed.count == 1)
        #expect(listed[0].id == "term-1")
        #expect(listed[0].threadID == "t1")
        #expect(listed[0].kind == "shell")
        #expect(listed[0].cwd == "/synthetic/work")
        #expect(listed[0].cols == 120)
        #expect(listed[0].rows == 32)
        #expect(listed[0].running)
        #expect(listed[0].viewers == 2)
        #expect(listed[0].controllerName == "Other Phone")

        let created = try await client.createTerminal(threadID: "t1", kind: "shell", cols: 120, rows: 32, reuse: true)
        #expect(created.id == "term-1")

        let controlled = try await client.takeTerminalControl(id: "term-1")
        #expect(controlled.controllerName == "Other Phone")

        try await client.deleteTerminal(id: "term-1")

        #expect(requests.map(\.method) == ["GET", "POST", "POST", "DELETE"])
        #expect(requests.map(\.path) == [
            "/api/v1/terminals",
            "/api/v1/terminals",
            "/api/v1/terminals/term-1/control",
            "/api/v1/terminals/term-1"
        ])
        #expect(requests[0].query == "thread_id=t1")
        #expect(requests.allSatisfy { $0.auth == "Bearer term-token" })
        let createBody = try #require(requests[1].body)
        #expect(createBody["thread_id"] as? String == "t1")
        #expect(createBody["kind"] as? String == "shell")
        #expect(createBody["cols"] as? Int == 120)
        #expect(createBody["rows"] as? Int == 32)
        #expect(createBody["reuse"] as? Bool == true)

        // Missing device scope surfaces `required_scope: "terminal"`.
        MockTerminalURLProtocol.handler = { _ in
            (403, Data(#"{"error":"missing required scope: terminal","required_scope":"terminal"}"#.utf8))
        }
        do {
            _ = try await client.listTerminals(threadID: nil)
            Issue.record("expected forbiddenScope error")
        } catch let error as CoveRemoteError {
            #expect(error == .forbiddenScope("terminal", "missing required scope: terminal"))
        }
    }

    // MARK: - Store gating, scope guidance & frame handling

    @MainActor
    @Test func storeGatesTerminalsOnCapabilityAndSurfacesTerminalScopeGuidance() async throws {
        let gatedBackend = TerminalStubBackend(includeTerminalsCapability: false)
        let gatedDefaults = try #require(UserDefaults(suiteName: "cove.term.gated.\(UUID().uuidString)"))
        let gatedStore = CoveStore(client: gatedBackend, defaults: gatedDefaults)
        await gatedStore.refreshSnapshot(silent: true)
        #expect(!gatedStore.supportsTerminals)
        await gatedStore.loadTerminals(threadID: nil)
        #expect(gatedBackend.listCalls.isEmpty)
        #expect(gatedStore.terminals.isEmpty)

        let scopedBackend = TerminalStubBackend(includeTerminalsCapability: true)
        scopedBackend.throwTerminalScope = true
        let scopedDefaults = try #require(UserDefaults(suiteName: "cove.term.scope.\(UUID().uuidString)"))
        let scopedStore = CoveStore(client: scopedBackend, defaults: scopedDefaults)
        await scopedStore.refreshSnapshot(silent: true)
        #expect(scopedStore.supportsTerminals)
        await scopedStore.loadTerminals(threadID: nil)
        #expect(scopedBackend.listCalls == [nil])
        #expect(scopedStore.terminalRequiredScope == "terminal")
        #expect(scopedStore.terminalError == scopedStore.l10n.t("terminal.scopeRequired"))
        #expect(scopedStore.terminalError?.contains("required_scope: \"terminal\"") == true)
        #expect(scopedStore.terminalScopeGuidance == scopedStore.l10n.t("terminal.scopeRequired"))
        #expect(scopedStore.terminals.isEmpty)
    }

    @MainActor
    @Test func storeLoadsDeletesAndTakesControlOfTerminals() async throws {
        let backend = TerminalStubBackend(includeTerminalsCapability: true)
        backend.threadScopedListed = [
            RemoteTerminalInfo(id: "term-t", threadID: "t1", kind: "tui", cwd: "/synthetic/work", running: true, controllerName: "Other Phone")
        ]
        let defaults = try #require(UserDefaults(suiteName: "cove.term.rest.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, defaults: defaults)
        await store.refreshSnapshot(silent: true)

        await store.loadTerminals(threadID: "t1")
        #expect(backend.listCalls == ["t1"])
        #expect(store.terminals.map(\.id) == ["term-t"])
        #expect(store.terminalRequiredScope == nil)

        await store.takeTerminalControl(id: "term-t")
        #expect(backend.takenControlIDs == ["term-t"])
        #expect(store.terminals.first?.controllerName == "This Phone")

        await store.deleteTerminal(id: "term-t")
        #expect(backend.deletedIDs == ["term-t"])
        #expect(store.terminals.isEmpty)
        #expect(store.activeTerminalID == nil)
        #expect(store.terminalConnectionState == .idle)
    }

    @MainActor
    @Test func storeAppliesTerminalDataAndControlFramesToBufferAndState() async throws {
        let backend = TerminalStubBackend(includeTerminalsCapability: true)
        let defaults = try #require(UserDefaults(suiteName: "cove.term.frames.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, defaults: defaults)
        await store.refreshSnapshot(silent: true)

        store.handleTerminalEvent(.connected)
        #expect(store.terminalConnectionState == .connected)

        store.handleTerminalEvent(.frame(.data(Data("\u{1B}[31mhello\u{1B}[0m\r\nworld".utf8))))
        #expect(store.terminalBuffer.text == "hello\nworld")

        store.handleTerminalEvent(.frame(.control(TerminalControlFrame(
            type: "hello", sessionID: "term-1", cols: 60, rows: 20,
            controllerID: "dev-other", controllerName: "Other Phone",
            isController: false, viewers: 2, running: true, exitCode: 0
        ))))
        #expect(!store.terminalIsController)
        #expect(store.terminalControllerName == "Other Phone")
        #expect(store.terminalViewers == 2)
        #expect(store.terminalRunning)
        #expect(store.terminalBuffer.columns == 60)

        store.handleTerminalEvent(.frame(.control(TerminalControlFrame(
            type: "resized", sessionID: "term-1", cols: 90, rows: 30
        ))))
        #expect(store.terminalBuffer.columns == 90)

        store.handleTerminalEvent(.frame(.control(TerminalControlFrame(
            type: "control", sessionID: "term-1", controllerID: "dev-self", controllerName: "",
            isController: true, viewers: 3, running: true
        ))))
        #expect(store.terminalIsController)
        #expect(store.terminalViewers == 3)

        // Rejected keystrokes roll control state back and show clear guidance.
        store.handleTerminalEvent(.frame(.control(TerminalControlFrame(
            type: "control", sessionID: "term-1", controllerID: "dev-other", controllerName: "Other Phone",
            isController: false, viewers: 2, running: true, rejected: true
        ))))
        #expect(!store.terminalIsController)
        #expect(store.toast?.title == store.l10n.t("terminal.controlFailed"))
        #expect(store.toast?.subtitle == store.l10n.t("terminal.controlRejected"))

        store.handleTerminalEvent(.frame(.control(TerminalControlFrame(type: "ping", sessionID: "term-1"))))
        store.handleTerminalEvent(.frame(.control(TerminalControlFrame(type: "replay_done", sessionID: "term-1"))))
        #expect(store.terminalConnectionState == .connected)

        store.handleTerminalEvent(.frame(.control(TerminalControlFrame(
            type: "exit", sessionID: "term-1", running: false, exitCode: 7
        ))))
        #expect(store.terminalConnectionState == .exited)
        #expect(!store.terminalRunning)
        #expect(store.terminalExitCode == 7)

        // Special keys are safe no-ops when no live socket is attached.
        store.sendTerminalSpecialKey(.ctrlC)
        store.sendTerminalInput("ls", appendReturn: true)
        store.detachTerminal()
        #expect(store.terminalConnectionState == .idle)
        #expect(store.activeTerminalID == nil)
    }
}
