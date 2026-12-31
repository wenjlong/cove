import Foundation
import Testing
@testable import CoveMobile

private final class BotAttachStubBackend: CoveBackendClient, @unchecked Sendable {
    var snapshot: WorkspaceSnapshot
    var botsSnapshot: BotsSnapshot
    var chatUploads: [(botID: String, chatID: String, text: String, attachments: [BotAttachmentUpload])] = []
    var workerUploads: [(botID: String, workerID: String, text: String, attachments: [BotAttachmentUpload])] = []
    var groupUploads: [(groupID: String, text: String, attachments: [BotAttachmentUpload])] = []
    var failChat = false
    var failWorker = false
    var failGroup = false

    init(capabilities: [String] = ["bots", "bot_attachments"]) {
        let message = BotMessage(id: "m1", kind: "assistant", text: "Ready")
        let worker = BotWorker(id: "wk-1", botID: "bot-1", chatID: "ch-1", repoName: "demo", branch: "bot/task", title: "Task", status: "ready")
        let bot = BotModel(
            id: "bot-1",
            name: "Alpha Bot",
            slug: "alpha-bot",
            chats: [BotChat(id: "ch-1", title: "Home", messages: [message])],
            workers: [worker]
        )
        let group = BotGroup(id: "grp-1", name: "Crew", memberBotIDs: ["bot-1", "bot-2"])
        self.botsSnapshot = BotsSnapshot(bots: [bot], groups: [group])
        self.snapshot = WorkspaceSnapshot(
            host: HostProfile(
                id: "host-attach",
                name: "Attach Host",
                tailscaleHost: "http://127.0.0.1:8420",
                latencyMs: 4,
                isOnline: true,
                sseConnected: true,
                version: "v0.6.0",
                latencyHistory: [4],
                capabilities: capabilities
            ),
            repos: [HostRepo(id: "r1", name: "demo", path: "/synthetic/demo", baseBranch: "main", branches: ["main"])],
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
    func fetchBotsSnapshot() async throws -> BotsSnapshot { botsSnapshot }

    func sendBotChatMessageAttachments(botID: String, chatID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        if failChat { throw CoveRemoteError.httpError(500, "chat upload failed") }
        chatUploads.append((botID, chatID, text, attachments))
    }
    func sendBotWorkerMessageAttachments(botID: String, workerID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        if failWorker { throw CoveRemoteError.httpError(500, "worker upload failed") }
        workerUploads.append((botID, workerID, text, attachments))
    }
    func sendBotGroupMessageAttachments(groupID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        if failGroup { throw CoveRemoteError.httpError(500, "group upload failed") }
        groupUploads.append((groupID, text, attachments))
    }
}

private final class MockBotAttachmentURLProtocol: URLProtocol, @unchecked Sendable {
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

private func readBotAttachmentRequestBody(_ request: URLRequest) -> Data? {
    if let body = request.httpBody { return body }
    guard let stream = request.httpBodyStream else { return nil }
    stream.open()
    defer { stream.close() }
    var data = Data()
    let chunkSize = 4096
    let buffer = UnsafeMutablePointer<UInt8>.allocate(capacity: chunkSize)
    defer { buffer.deallocate() }
    while stream.hasBytesAvailable {
        let read = stream.read(buffer, maxLength: chunkSize)
        if read <= 0 { break }
        data.append(buffer, count: read)
    }
    return data
}

private func makeBotAttachmentClient(session: URLSession) throws -> LiveCoveServeClient {
    try LiveCoveServeClient(
        credentials: PairedHostCredentials(
            baseURL: "http://127.0.0.1:8420",
            token: "attach-token",
            deviceID: "dev-attach",
            hostName: "Attach Host"
        ),
        session: session
    )
}

@Suite(.serialized)
struct BotAttachmentsTests {
    // MARK: - DTOs & capability gating

    @Test func decodesBotAttachmentMetaAndAdaptsToSharedChatModels() throws {
        #expect(HostProfile(
            id: "h", name: "H", tailscaleHost: "http://127.0.0.1", latencyMs: 1,
            isOnline: true, sseConnected: true, version: "v1", latencyHistory: [], capabilities: ["bot_attachments"]
        ).supportsBotAttachments)
        #expect(!HostProfile(
            id: "h", name: "H", tailscaleHost: "http://127.0.0.1", latencyMs: 1,
            isOnline: true, sseConnected: true, version: "v1", latencyHistory: [], capabilities: ["bots"]
        ).supportsBotAttachments)

        let fileJSON = """
        {"index":2,"name":"report.pdf","size":2048,"mime_type":"application/pdf","is_image":false,"url":"/api/v1/bots/b/chats/c/messages/m/attachments/2"}
        """
        let file = try JSONDecoder().decode(BotAttachment.self, from: Data(fileJSON.utf8))
        #expect(file.index == 2)
        #expect(file.name == "report.pdf")
        #expect(file.size == 2048)
        #expect(file.mimeType == "application/pdf")
        #expect(!file.isImage)
        #expect(file.url == "/api/v1/bots/b/chats/c/messages/m/attachments/2")
        #expect(file.formattedSize != nil)
        #expect(file.symbolName == "doc.richtext")
        let chatFile = file.asChatFile(idPrefix: "m1")
        #expect(chatFile.id == "m1-2")
        #expect(chatFile.name == "report.pdf")
        #expect(chatFile.size == 2048)
        #expect(chatFile.mimeType == "application/pdf")
        #expect(chatFile.attached == true)
        #expect(chatFile.isDeliverableDocument)

        let imageJSON = #"{"index":0,"name":"chart.png","mime_type":"image/png","is_image":true,"url":"/api/v1/bots/b/chats/c/messages/m/attachments/0"}"#
        let image = try JSONDecoder().decode(BotAttachment.self, from: Data(imageJSON.utf8))
        #expect(image.isImage)
        #expect(image.size == 0)
        #expect(image.asChatImage(idPrefix: "m1").id == "m1-0")
        #expect(image.asChatImage(idPrefix: "m1").alt == "chart.png")

        // Messages default to no attachments when constructed locally.
        let empty = BotMessage(id: "m", kind: "user", text: "hi")
        #expect(empty.attachments.isEmpty)

        let chatLane = BotAttachmentLane.chat(botID: "b", chatID: "c")
        let workerLane = BotAttachmentLane.worker(botID: "b", workerID: "w")
        let groupLane = BotAttachmentLane.group(groupID: "g")
        #expect(Set([chatLane, workerLane, groupLane]).count == 3)
    }

    @Test func liveClientDecodesAttachmentMetaAcrossChatWorkerAndGroupMessages() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockBotAttachmentURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makeBotAttachmentClient(session: session)

        let json = """
        {
          "bots": [
            {
              "id": "bot-1",
              "name": "Alpha",
              "slug": "alpha",
              "chats": [
                {
                  "id": "chat-1",
                  "title": "Home",
                  "messages": [
                    {
                      "id": "m-1",
                      "kind": "assistant",
                      "text": "Delivered [report.pdf](/tmp/report.pdf)",
                      "attachment_meta": [
                        {"index":0,"name":"report.pdf","size":2048,"mime_type":"application/pdf","url":"/api/v1/bots/bot-1/chats/chat-1/messages/m-1/attachments/0"},
                        {"index":1,"name":"chart.png","size":512,"mime_type":"image/png","is_image":true,"url":"/api/v1/bots/bot-1/chats/chat-1/messages/m-1/attachments/1"}
                      ]
                    }
                  ]
                }
              ],
              "workers": [
                {
                  "id": "wk-1",
                  "bot_id": "bot-1",
                  "messages": [
                    {"id": "w-1","kind":"user","text":"check","attachment_meta":[{"index":0,"name":"logs.txt","size":10,"mime_type":"text/plain","url":"/api/v1/bots/bot-1/workers/wk-1/messages/w-1/attachments/0"}]}
                  ]
                }
              ]
            }
          ],
          "groups": [
            {
              "id": "grp-1",
              "name": "Crew",
              "member_bot_ids": ["bot-1"],
              "messages": [
                {"id": "g-1","kind":"assistant","text":"summary","attachment_meta":[{"index":0,"name":"summary.csv","size":99,"mime_type":"text/csv","url":"/api/v1/bots/groups/grp-1/messages/g-1/attachments/0"}]}
              ]
            }
          ]
        }
        """
        MockBotAttachmentURLProtocol.handler = { request in
            guard request.url?.path == "/api/v1/bots/snapshot" else {
                return (404, Data(#"{"error":"not found"}"#.utf8))
            }
            return (200, Data(json.utf8))
        }
        defer { MockBotAttachmentURLProtocol.handler = nil }

        let snap = try await client.fetchBotsSnapshot()
        let chatMessage = try #require(snap.bots.first?.chats.first?.messages.first)
        #expect(chatMessage.attachments.count == 2)
        #expect(chatMessage.attachments[0].name == "report.pdf")
        #expect(chatMessage.attachments[0].index == 0)
        #expect(chatMessage.attachments[0].mimeType == "application/pdf")
        #expect(URL(string: chatMessage.attachments[0].url)?.lastPathComponent == "0")
        #expect(!chatMessage.attachments[0].isImage)
        #expect(chatMessage.attachments[1].isImage)
        #expect(chatMessage.imageAttachments.map(\.name) == ["chart.png"])
        #expect(chatMessage.fileAttachments.map(\.name) == ["report.pdf"])

        let workerMessage = try #require(snap.bots.first?.workers.first?.messages.first)
        #expect(workerMessage.attachments.map(\.name) == ["logs.txt"])
        let groupMessage = try #require(snap.groups.first?.messages.first)
        #expect(groupMessage.attachments.map(\.name) == ["summary.csv"])
    }

    // MARK: - Multipart uploads & authenticated serving

    @Test func liveClientUploadsAttachmentsForChatWorkerAndGroupRoutes() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockBotAttachmentURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makeBotAttachmentClient(session: session)

        var requests: [(method: String, path: String, contentType: String, body: Data?)] = []
        MockBotAttachmentURLProtocol.handler = { request in
            requests.append((
                request.httpMethod ?? "",
                request.url?.path ?? "",
                request.value(forHTTPHeaderField: "Content-Type") ?? "",
                readBotAttachmentRequestBody(request)
            ))
            guard request.value(forHTTPHeaderField: "Authorization") == "Bearer attach-token" else {
                return (401, Data(#"{"error":"unauthorized"}"#.utf8))
            }
            return (202, Data(#"{"ok":true}"#.utf8))
        }
        defer { MockBotAttachmentURLProtocol.handler = nil }

        let uploads = [
            BotAttachmentUpload(name: "photo.png", data: Data("PNG-BYTES".utf8)),
            BotAttachmentUpload(name: "report.pdf", data: Data("PDF-BYTES".utf8))
        ]
        try await client.sendBotChatMessageAttachments(botID: "bot-1", chatID: "chat-1", text: "chat text", attachments: uploads)
        try await client.sendBotWorkerMessageAttachments(botID: "bot-1", workerID: "wk-7", text: "worker text", attachments: uploads)
        try await client.sendBotGroupMessageAttachments(groupID: "grp-3", text: "group text", attachments: uploads)

        #expect(requests.map(\.method) == ["POST", "POST", "POST"])
        #expect(requests.map(\.path) == [
            "/api/v1/bots/bot-1/chats/chat-1/messages/attachments",
            "/api/v1/bots/bot-1/workers/wk-7/messages/attachments",
            "/api/v1/bots/groups/grp-3/messages/attachments"
        ])
        let expectedTexts = ["chat text", "worker text", "group text"]
        for (idx, request) in requests.enumerated() {
            #expect(request.contentType.hasPrefix("multipart/form-data; boundary="))
            let body = try #require(request.body)
            let bodyText = String(decoding: body, as: UTF8.self)
            #expect(bodyText.contains("name=\"metadata\""))
            #expect(bodyText.contains("\"text\":\"\(expectedTexts[idx])\""))
            #expect(bodyText.contains("filename=\"photo.png\""))
            #expect(bodyText.contains("filename=\"report.pdf\""))
            #expect(bodyText.contains("PNG-BYTES"))
            #expect(bodyText.contains("PDF-BYTES"))
        }

        // Empty uploads fall back to the plain JSON message route.
        MockBotAttachmentURLProtocol.handler = { request in
            requests.append((
                request.httpMethod ?? "",
                request.url?.path ?? "",
                request.value(forHTTPHeaderField: "Content-Type") ?? "",
                readBotAttachmentRequestBody(request)
            ))
            return (202, Data(#"{"ok":true}"#.utf8))
        }
        try await client.sendBotChatMessageAttachments(botID: "bot-1", chatID: "chat-1", text: "plain fallback", attachments: [])
        #expect(requests.last?.path == "/api/v1/bots/bot-1/chats/chat-1/messages")
    }

    @Test func liveClientFetchesAndDownloadsBotAttachmentWithBearerAuth() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockBotAttachmentURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makeBotAttachmentClient(session: session)

        let payload = Data("synthetic deliverable bytes".utf8)
        let servedPath = "/api/v1/bots/bot-1/chats/chat-1/messages/m-1/attachments/0"
        var seenAuth: [String?] = []
        var seenPaths: [String] = []
        MockBotAttachmentURLProtocol.handler = { request in
            seenAuth.append(request.value(forHTTPHeaderField: "Authorization"))
            seenPaths.append(request.url?.path ?? "")
            guard request.url?.path == servedPath else {
                return (404, Data(#"{"error":"attachment not found"}"#.utf8))
            }
            return (200, payload)
        }
        defer { MockBotAttachmentURLProtocol.handler = nil }

        let fetched = try await client.fetchBotAttachmentData(urlString: servedPath, maxBytes: 1024)
        #expect(fetched == payload)
        #expect(seenAuth.last == "Bearer attach-token")

        let cacheRoot = FileManager.default.temporaryDirectory
            .appendingPathComponent("cove-bot-attachment-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: cacheRoot) }
        let localURL = try await client.downloadBotAttachment(
            urlString: servedPath,
            name: "report.pdf",
            size: Int64(payload.count),
            cacheKey: "m-1:0",
            cacheBaseDirectory: cacheRoot
        )
        #expect(localURL.lastPathComponent == "report.pdf")
        #expect(try Data(contentsOf: localURL) == payload)
        #expect(seenAuth.allSatisfy { $0 == "Bearer attach-token" })
        #expect(seenPaths.allSatisfy { $0 == servedPath })

        // Oversized responses are rejected by the byte cap.
        await #expect(throws: Error.self) {
            _ = try await client.fetchBotAttachmentData(urlString: servedPath, maxBytes: 4)
        }
    }

    // MARK: - Store capability gating, lane isolation & rollback

    @MainActor
    @Test func storeGatesBotAttachmentsOnCapabilityAndIsolatesChipsPerLane() async throws {
        let backend = BotAttachStubBackend(capabilities: ["bots", "bot_attachments"])
        let defaults = try #require(UserDefaults(suiteName: "cove.botattach.lanes.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, defaults: defaults)
        await store.refreshSnapshot(silent: true)
        await store.refreshBotsSnapshot(silent: true)
        #expect(store.supportsBotAttachments)

        let chatLane = BotAttachmentLane.chat(botID: "bot-1", chatID: "ch-1")
        let groupLane = BotAttachmentLane.group(groupID: "grp-1")
        let workerLane = BotAttachmentLane.worker(botID: "bot-1", workerID: "wk-1")

        #expect(store.addBotAttachment(lane: chatLane, name: "one.png", data: Data([1, 2, 3]), isImage: true))
        #expect(store.addBotAttachment(lane: groupLane, name: "group.pdf", data: Data([4, 5]), isImage: false))
        // Duplicate payloads are ignored within the same lane.
        #expect(store.addBotAttachment(lane: chatLane, name: "one.png", data: Data([1, 2, 3]), isImage: true))
        #expect(store.botChips(for: chatLane).map(\.label) == ["one.png"])
        #expect(store.botChips(for: groupLane).map(\.label) == ["group.pdf"])
        #expect(store.botChips(for: workerLane).isEmpty)

        let chipID = try #require(store.botChips(for: chatLane).first?.id)
        store.removeBotChip(id: chipID, from: chatLane)
        #expect(store.botChips(for: chatLane).isEmpty)
        #expect(store.botChips(for: groupLane).count == 1)

        // Hosts without bot_attachments reject new chips.
        let gatedBackend = BotAttachStubBackend(capabilities: ["bots"])
        let gatedDefaults = try #require(UserDefaults(suiteName: "cove.botattach.gated.\(UUID().uuidString)"))
        let gatedStore = CoveStore(client: gatedBackend, defaults: gatedDefaults)
        await gatedStore.refreshSnapshot(silent: true)
        #expect(!gatedStore.supportsBotAttachments)
        #expect(!gatedStore.addBotAttachment(lane: chatLane, name: "blocked.png", data: Data([9]), isImage: true))
        #expect(gatedStore.botChips(for: chatLane).isEmpty)
        #expect(gatedStore.toast?.subtitle == gatedStore.l10n.t("bots.attachmentsUnsupported"))
    }

    @MainActor
    @Test func storeUploadsBotAttachmentChipsAndRollsBackDraftAndChipsOnFailure() async throws {
        let backend = BotAttachStubBackend()
        let defaults = try #require(UserDefaults(suiteName: "cove.botattach.upload.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, defaults: defaults)
        await store.refreshSnapshot(silent: true)
        await store.refreshBotsSnapshot(silent: true)

        let chatLane = BotAttachmentLane.chat(botID: "bot-1", chatID: "ch-1")
        let initialMessages = store.bot(id: "bot-1")?.chats.first(where: { $0.id == "ch-1" })?.messages.count ?? -1

        // Failed attachment upload restores both the draft text and the attachment chips.
        backend.failChat = true
        #expect(store.addBotAttachment(lane: chatLane, name: "spec.pdf", data: Data("PDF".utf8), isImage: false))
        let pending = store.botChips(for: chatLane)
        store.setBotChatDraft("", botID: "bot-1", chatID: "ch-1")
        store.clearBotChips(for: chatLane)
        await store.sendBotChatMessage(botID: "bot-1", chatID: "ch-1", text: "ship it", chips: pending)
        #expect(store.botChatDraft(botID: "bot-1", chatID: "ch-1") == "ship it")
        #expect(store.botChips(for: chatLane).map(\.label) == ["spec.pdf"])
        #expect((store.bot(id: "bot-1")?.chats.first(where: { $0.id == "ch-1" })?.messages.count ?? -1) == initialMessages)
        #expect(backend.chatUploads.isEmpty)
        #expect(store.toast != nil)

        // Successful upload forwards the multipart payload to the host route.
        backend.failChat = false
        let restoredChips = store.botChips(for: chatLane)
        store.setBotChatDraft("", botID: "bot-1", chatID: "ch-1")
        store.clearBotChips(for: chatLane)
        await store.sendBotChatMessage(botID: "bot-1", chatID: "ch-1", text: "  ship it  ", chips: restoredChips)
        #expect(backend.chatUploads.count == 1)
        #expect(backend.chatUploads.first?.botID == "bot-1")
        #expect(backend.chatUploads.first?.chatID == "ch-1")
        #expect(backend.chatUploads.first?.text == "ship it")
        #expect(backend.chatUploads.first?.attachments.map(\.name) == ["spec.pdf"])
        #expect(backend.chatUploads.first?.attachments.first?.data == Data("PDF".utf8))
        #expect(!store.isSendingBotAttachment(lane: chatLane))

        // Group and worker lanes route through their own attachment endpoints.
        let groupLane = BotAttachmentLane.group(groupID: "grp-1")
        #expect(store.addBotAttachment(lane: groupLane, name: "notes.txt", data: Data("hi".utf8), isImage: false))
        let groupChips = store.botChips(for: groupLane)
        store.clearBotChips(for: groupLane)
        await store.sendBotGroupMessage(groupID: "grp-1", text: "", chips: groupChips)
        #expect(backend.groupUploads.count == 1)
        #expect(backend.groupUploads.first?.groupID == "grp-1")
        #expect(backend.groupUploads.first?.text == "")
        #expect(backend.groupUploads.first?.attachments.map(\.name) == ["notes.txt"])

        let workerLane = BotAttachmentLane.worker(botID: "bot-1", workerID: "wk-1")
        #expect(store.addBotAttachment(lane: workerLane, name: "patch.diff", data: Data("diff".utf8), isImage: false))
        let workerChips = store.botChips(for: workerLane)
        store.clearBotChips(for: workerLane)
        await store.sendBotWorkerMessage(botID: "bot-1", workerID: "wk-1", text: "see diff", chips: workerChips)
        #expect(backend.workerUploads.count == 1)
        #expect(backend.workerUploads.first?.workerID == "wk-1")
        #expect(backend.workerUploads.first?.attachments.map(\.name) == ["patch.diff"])

        // Worker failure also restores chips and removes the optimistic bubble.
        backend.failWorker = true
        #expect(store.addBotAttachment(lane: workerLane, name: "fail.txt", data: Data("x".utf8), isImage: false))
        let failingWorkerChips = store.botChips(for: workerLane)
        let beforeWorkerMessages = store.bot(id: "bot-1")?.workers.first(where: { $0.id == "wk-1" })?.messages.count ?? -1
        store.setBotWorkerDraft("", botID: "bot-1", workerID: "wk-1")
        store.clearBotChips(for: workerLane)
        await store.sendBotWorkerMessage(botID: "bot-1", workerID: "wk-1", text: "will fail", chips: failingWorkerChips)
        #expect(store.botWorkerDraft(botID: "bot-1", workerID: "wk-1") == "will fail")
        #expect(store.botChips(for: workerLane).map(\.label) == ["fail.txt"])
        #expect((store.bot(id: "bot-1")?.workers.first(where: { $0.id == "wk-1" })?.messages.count ?? -1) == beforeWorkerMessages)
    }
}
