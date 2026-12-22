import Foundation
import Testing
@testable import CoveMobile

private final class FilesNotesStubBackend: CoveBackendClient, @unchecked Sendable {
    var snapshot: WorkspaceSnapshot
    var entries: [ThreadFileEntry] = [
        ThreadFileEntry(name: "Sources", path: "Sources", isDir: true, size: 0),
        ThreadFileEntry(name: "README.md", path: "README.md", isDir: false, size: 12)
    ]
    var fileContent = ThreadFileContent(path: "README.md", content: "hello\nworld", size: 11)
    var listRequests: [(threadID: String, path: String)] = []
    var readRequests: [(threadID: String, path: String)] = []
    var writes: [(threadID: String, path: String, content: String)] = []
    var noteUpserts: [(threadID: String, note: ReviewNote)] = []
    var noteDeletes: [(threadID: String, noteID: String)] = []
    var failWriteWithConflict = false
    var failNotes = false

    init() {
        let existing = ReviewNote(
            id: "rn-existing",
            anchor: ReviewNoteAnchor(path: "Sources/main.swift", old: false, start: 4, end: 4, offset: 0, context: [], digest: ""),
            text: "Existing note",
            resolved: false
        )
        let thread = AgentThread(
            id: "t1", title: "Files thread", snippet: "ready", repoName: "demo", branch: "feat/files",
            baseBranch: "main", provider: .claude, model: "Claude", status: .ready,
            timeLabel: "now", added: 0, deleted: 0, prNumber: nil, messages: [], diffs: [],
            reviewNotes: [existing]
        )
        self.snapshot = WorkspaceSnapshot(
            host: HostProfile(
                id: "host-files", name: "Files Host", tailscaleHost: "http://127.0.0.1:8420",
                latencyMs: 3, isOnline: true, sseConnected: true, version: "v0.6.0",
                latencyHistory: [3], capabilities: ["files", "pr", "review_notes", "service_tier"]
            ),
            repos: [HostRepo(id: "r1", name: "demo", path: "/synthetic/demo", baseBranch: "main", branches: ["main"])],
            agents: [],
            threads: [thread],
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

    func listThreadFiles(threadID: String, path: String) async throws -> [ThreadFileEntry] {
        listRequests.append((threadID, path))
        return entries
    }
    func readThreadFile(threadID: String, path: String) async throws -> ThreadFileContent {
        readRequests.append((threadID, path))
        return fileContent
    }
    func writeThreadFile(threadID: String, path: String, content: String) async throws {
        if failWriteWithConflict {
            throw CoveRemoteError.controlConflict("Other Phone", "thread is currently controlled by Other Phone")
        }
        writes.append((threadID, path, content))
    }
    func upsertReviewNote(threadID: String, note: ReviewNote) async throws -> [ReviewNote] {
        if failNotes { throw CoveRemoteError.httpError(500, "note save failed") }
        noteUpserts.append((threadID, note))
        var updated = note
        if updated.id.isEmpty { updated.id = "rn-new" }
        var notes = snapshot.threads[0].reviewNotes
        if let idx = notes.firstIndex(where: { $0.id == updated.id }) {
            notes[idx] = updated
        } else {
            notes.append(updated)
        }
        return notes
    }
    func deleteReviewNote(threadID: String, noteID: String) async throws -> [ReviewNote] {
        if failNotes { throw CoveRemoteError.httpError(500, "note delete failed") }
        noteDeletes.append((threadID, noteID))
        return snapshot.threads[0].reviewNotes.filter { $0.id != noteID }
    }
}

private final class MockThreadToolsURLProtocol: URLProtocol, @unchecked Sendable {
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

private func readThreadToolsRequestBody(_ request: URLRequest) -> [String: Any]? {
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

private func makeThreadToolsClient(session: URLSession) throws -> LiveCoveServeClient {
    try LiveCoveServeClient(
        credentials: PairedHostCredentials(
            baseURL: "http://127.0.0.1:8420",
            token: "tools-token",
            deviceID: "dev-tools",
            hostName: "Files Host"
        ),
        session: session
    )
}

@Suite(.serialized)
struct ThreadFilesNotesTests {
    // MARK: - DTO decoding

    @Test func decodesThreadFileAndReviewNoteDTOsWithHostDefaults() throws {
        let entry = try JSONDecoder().decode(
            ThreadFileEntry.self,
            from: Data(#"{"name":"main.swift","path":"Sources/main.swift","is_dir":true}"#.utf8)
        )
        #expect(entry.id == "Sources/main.swift")
        #expect(entry.isDir)
        #expect(entry.size == 0)
        #expect(entry.symbolName == "folder")

        let textFile = try JSONDecoder().decode(
            ThreadFileContent.self,
            from: Data(#"{"path":"README.md","content":"hi","size":2}"#.utf8)
        )
        #expect(!textFile.binary)
        #expect(!textFile.truncated)
        #expect(!textFile.readOnly)
        #expect(textFile.isEditable)

        let binaryFile = try JSONDecoder().decode(
            ThreadFileContent.self,
            from: Data(#"{"path":"logo.png","content":"","size":9,"binary":true,"read_only":true}"#.utf8)
        )
        #expect(binaryFile.binary)
        #expect(binaryFile.readOnly)
        #expect(!binaryFile.isEditable)

        let truncatedFile = try JSONDecoder().decode(
            ThreadFileContent.self,
            from: Data(#"{"path":"big.log","content":"abc","size":999999,"truncated":true,"read_only":true}"#.utf8)
        )
        #expect(truncatedFile.truncated)
        #expect(!truncatedFile.isEditable)

        let note = try JSONDecoder().decode(
            ReviewNote.self,
            from: Data(#"{"id":"rn-1","anchor":{"path":"a.swift","start":3,"end":5},"text":"Check this"}"#.utf8)
        )
        #expect(note.id == "rn-1")
        #expect(note.anchor.path == "a.swift")
        #expect(note.anchor.start == 3)
        #expect(note.anchor.end == 5)
        #expect(!note.anchor.old)
        #expect(note.anchor.context.isEmpty)
        #expect(!note.resolved)
        #expect(note.lineLabel == "3-5")

        #expect(HostProfile(
            id: "h", name: "H", tailscaleHost: "http://127.0.0.1", latencyMs: 1,
            isOnline: true, sseConnected: true, version: "v1", latencyHistory: [], capabilities: ["files", "review_notes"]
        ).supportsFiles)
        #expect(HostProfile(
            id: "h", name: "H", tailscaleHost: "http://127.0.0.1", latencyMs: 1,
            isOnline: true, sseConnected: true, version: "v1", latencyHistory: [], capabilities: ["bots"]
        ).supportsReviewNotes == false)
        #expect(HostProfile(
            id: "h", name: "H", tailscaleHost: "http://127.0.0.1", latencyMs: 1,
            isOnline: true, sseConnected: true, version: "v1", latencyHistory: []
        ).supportsFiles)
    }

    // MARK: - Live client API contracts

    @Test func liveClientReadsWritesThreadFilesAndHandlesControlConflict() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockThreadToolsURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makeThreadToolsClient(session: session)

        var requests: [(method: String, path: String, query: String, body: [String: Any]?, soft: String?, auth: String?)] = []
        var conflictMode = false
        MockThreadToolsURLProtocol.handler = { request in
            let url = request.url
            requests.append((
                request.httpMethod ?? "",
                url?.path ?? "",
                url?.query ?? "",
                readThreadToolsRequestBody(request),
                request.value(forHTTPHeaderField: "X-Cove-Control-Mode"),
                request.value(forHTTPHeaderField: "Authorization")
            ))
            switch (request.httpMethod ?? "", url?.path ?? "") {
            case ("GET", "/api/v1/threads/t1/files"):
                return (200, Data(#"{"entries":[{"name":"main.swift","path":"Sources/main.swift","is_dir":false,"size":42},{"name":"sub","path":"Sources/sub","is_dir":true}]}"#.utf8))
            case ("GET", "/api/v1/threads/t1/file"):
                let path = URLComponents(url: url!, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "path" })?.value ?? ""
                if path == "binary.bin" {
                    return (200, Data(#"{"path":"binary.bin","content":"","size":4,"binary":true,"read_only":true}"#.utf8))
                }
                return (200, Data(#"{"path":"Sources/main.swift","content":"print(1)","size":8}"#.utf8))
            case ("PUT", "/api/v1/threads/t1/file"):
                if conflictMode {
                    return (409, Data(#"{"error":"thread is currently controlled by Other Phone","code":"control_conflict","controller":{"device_name":"Other Phone"}}"#.utf8))
                }
                return (200, Data(#"{"ok":true}"#.utf8))
            default:
                return (404, Data(#"{"error":"not found"}"#.utf8))
            }
        }
        defer { MockThreadToolsURLProtocol.handler = nil }

        let entries = try await client.listThreadFiles(threadID: "t1", path: "Sources")
        #expect(entries.map(\.name) == ["main.swift", "sub"])
        #expect(entries.first?.isDir == false)
        #expect(entries.first?.size == 42)
        #expect(entries.last?.isDir == true)

        let emptyRoot = try await client.listThreadFiles(threadID: "t1", path: "")
        #expect(emptyRoot.count == 2)

        let content = try await client.readThreadFile(threadID: "t1", path: "Sources/main.swift")
        #expect(content.path == "Sources/main.swift")
        #expect(content.content == "print(1)")
        #expect(content.isEditable)

        let binary = try await client.readThreadFile(threadID: "t1", path: "binary.bin")
        #expect(binary.binary)
        #expect(binary.readOnly)
        #expect(!binary.isEditable)

        try await client.writeThreadFile(threadID: "t1", path: "Sources/main.swift", content: "print(2)")
        conflictMode = true
        do {
            try await client.writeThreadFile(threadID: "t1", path: "Sources/main.swift", content: "print(3)")
            Issue.record("expected control conflict")
        } catch let error as CoveRemoteError {
            #expect(error == .controlConflict("Other Phone", "thread is currently controlled by Other Phone"))
            #expect(error.localizedDescription.contains("Other Phone"))
        }

        func queryValue(_ query: String) -> String? {
            URLComponents(string: "http://x/?\(query)")?.queryItems?.first?.value
        }
        #expect(requests.map(\.method) == ["GET", "GET", "GET", "GET", "PUT", "PUT"])
        #expect(requests.allSatisfy { $0.auth == "Bearer tools-token" })
        #expect(requests[0].query == "path=Sources")
        #expect(requests[1].query.isEmpty)
        #expect(queryValue(requests[2].query) == "Sources/main.swift")
        #expect(queryValue(requests[3].query) == "binary.bin")
        #expect(requests[4].body?["path"] as? String == "Sources/main.swift")
        #expect(requests[4].body?["content"] as? String == "print(2)")
        #expect(requests[4].soft == "soft")
        #expect(requests[5].soft == "soft")
    }

    @Test func liveClientUpsertsDeletesReviewNotesAndDecodesThreadNotes() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockThreadToolsURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makeThreadToolsClient(session: session)

        var requests: [(method: String, path: String, body: [String: Any]?, soft: String?)] = []
        MockThreadToolsURLProtocol.handler = { request in
            let url = request.url
            requests.append((
                request.httpMethod ?? "",
                url?.path ?? "",
                readThreadToolsRequestBody(request),
                request.value(forHTTPHeaderField: "X-Cove-Control-Mode")
            ))
            switch (request.httpMethod ?? "", url?.path ?? "") {
            case ("POST", "/api/v1/threads/t1/review-notes"):
                return (200, Data(#"{"notes":[{"id":"rn-1","anchor":{"path":"Sources/main.swift","old":false,"start":2,"end":3,"offset":10,"context":["let a = 1"],"digest":"abc"},"text":"Please add a test","resolved":true}]}"#.utf8))
            case ("DELETE", "/api/v1/threads/t1/review-notes/rn-1"):
                return (200, Data(#"{"notes":[]}"#.utf8))
            case ("GET", "/api/v1/threads/t1"):
                let json = """
                {"id":"t1","repo_name":"demo","title":"Files thread","snippet":"ready","branch":"feat/files","base_branch":"main","workspace":"worktree","provider":"claude","model":"Claude","status":"ready","updated_at":"2026-12-22T00:00:00Z","added":0,"deleted":0,"messages":[],"diffs":[],"review_notes":[{"id":"rn-1","anchor":{"path":"Sources/main.swift","start":2,"end":3,"offset":10,"context":["let a = 1"],"digest":"abc"},"text":"Please add a test"}]}
                """
                return (200, Data(json.utf8))
            default:
                return (404, Data(#"{"error":"not found"}"#.utf8))
            }
        }
        defer { MockThreadToolsURLProtocol.handler = nil }

        let note = ReviewNote(
            id: "",
            anchor: ReviewNoteAnchor(path: "Sources/main.swift", start: 2, end: 3, offset: 10, context: ["let a = 1"], digest: "abc"),
            text: "Please add a test",
            resolved: false
        )
        let notes = try await client.upsertReviewNote(threadID: "t1", note: note)
        #expect(notes.count == 1)
        #expect(notes[0].id == "rn-1")
        #expect(notes[0].anchor.path == "Sources/main.swift")
        #expect(notes[0].anchor.start == 2)
        #expect(notes[0].anchor.end == 3)
        #expect(notes[0].text == "Please add a test")
        #expect(notes[0].resolved)

        let postBody = try #require(requests.first?.body)
        #expect(postBody["id"] as? String == "")
        #expect(postBody["text"] as? String == "Please add a test")
        #expect(postBody["resolved"] as? Bool == false)
        let anchor = try #require(postBody["anchor"] as? [String: Any])
        #expect(anchor["path"] as? String == "Sources/main.swift")
        #expect(anchor["start"] as? Int == 2)
        #expect(anchor["end"] as? Int == 3)
        #expect(anchor["offset"] as? Int == 10)
        #expect(anchor["context"] as? [String] == ["let a = 1"])
        #expect(anchor["digest"] as? String == "abc")
        #expect(anchor["old"] as? Bool == false)

        let remaining = try await client.deleteReviewNote(threadID: "t1", noteID: "rn-1")
        #expect(remaining.isEmpty)
        #expect(requests[0].soft == "soft")
        #expect(requests[1].method == "DELETE")
        #expect(requests[1].path == "/api/v1/threads/t1/review-notes/rn-1")
        #expect(requests[1].soft == "soft")

        let thread = try await client.fetchThread(id: "t1")
        #expect(thread.reviewNotes.count == 1)
        #expect(thread.reviewNotes.first?.id == "rn-1")
        #expect(thread.reviewNotes.first?.anchor.path == "Sources/main.swift")
        #expect(thread.reviewNotes.first?.resolved == false)
        #expect(thread.diffs.isEmpty)
    }

    // MARK: - Store behavior

    @MainActor
    @Test func storeDrivesFileBrowserAndEditorResults() async throws {
        let backend = FilesNotesStubBackend()
        let defaults = try #require(UserDefaults(suiteName: "cove.files.store.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, defaults: defaults)
        await store.refreshSnapshot(silent: true)

        let entries = try await store.loadThreadFiles(threadID: "t1", path: "Sources")
        #expect(entries.map(\.name) == ["Sources", "README.md"])
        #expect(backend.listRequests.first?.threadID == "t1")
        #expect(backend.listRequests.first?.path == "Sources")

        let content = try await store.readThreadFile(threadID: "t1", path: "README.md")
        #expect(content.content == "hello\nworld")
        #expect(backend.readRequests.first?.path == "README.md")

        // Control conflict surfaces cleanly and does not claim success.
        backend.failWriteWithConflict = true
        let conflictResult = await store.saveThreadFile(threadID: "t1", path: "README.md", content: "new")
        if case .success = conflictResult {
            Issue.record("expected save failure")
        }
        #expect(store.toast?.title == store.l10n.t("files.saveFailed"))
        #expect(store.toast?.subtitle.contains("Other Phone") == true)
        #expect(backend.writes.isEmpty)

        backend.failWriteWithConflict = false
        let saved = await store.saveThreadFile(threadID: "t1", path: "README.md", content: "updated")
        if case .failure(let error) = saved {
            Issue.record("unexpected save failure: \(error)")
        }
        #expect(backend.writes.count == 1)
        #expect(backend.writes.first?.content == "updated")
        #expect(store.toast?.title == store.l10n.t("files.savedTitle"))
        #expect(store.toast?.subtitle == store.l10n.tf("files.savedDesc", ["path": "README.md"]))
    }

    @MainActor
    @Test func storeUpsertsTogglesDeletesReviewNotesAndRollsBackOnFailure() async throws {
        let backend = FilesNotesStubBackend()
        let defaults = try #require(UserDefaults(suiteName: "cove.notes.store.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, defaults: defaults)
        await store.refreshSnapshot(silent: true)
        #expect(store.thread(id: "t1")?.reviewNotes.map(\.id) == ["rn-existing"])

        let newNote = ReviewNote(
            anchor: ReviewNoteAnchor(path: "README.md", start: 1, end: 2),
            text: "Please clarify"
        )
        let addResult = await store.upsertReviewNote(threadID: "t1", note: newNote)
        guard case .success(let added) = addResult else {
            Issue.record("expected note upsert success")
            return
        }
        #expect(added.map(\.id) == ["rn-existing", "rn-new"])
        #expect(store.thread(id: "t1")?.reviewNotes.map(\.text) == ["Existing note", "Please clarify"])
        #expect(backend.noteUpserts.last?.threadID == "t1")
        #expect(backend.noteUpserts.last?.note.id == "")

        // Update / resolve an existing note.
        var resolved = try #require(store.thread(id: "t1")?.reviewNotes.last)
        resolved.resolved = true
        let resolveResult = await store.upsertReviewNote(threadID: "t1", note: resolved)
        guard case .success = resolveResult else {
            Issue.record("expected resolve success")
            return
        }
        #expect(store.thread(id: "t1")?.reviewNotes.last?.resolved == true)
        #expect(backend.noteUpserts.last?.note.id == "rn-new")

        // Delete removes the note after host confirmation.
        let deleteResult = await store.deleteReviewNote(threadID: "t1", noteID: "rn-new")
        guard case .success(let remaining) = deleteResult else {
            Issue.record("expected delete success")
            return
        }
        #expect(remaining.map(\.id) == ["rn-existing"])
        #expect(store.thread(id: "t1")?.reviewNotes.map(\.id) == ["rn-existing"])
        #expect(backend.noteDeletes.last?.noteID == "rn-new")
        #expect(store.toast?.title == store.l10n.t("notes.deletedTitle"))

        // Host failure leaves local notes intact and reports an error toast.
        backend.failNotes = true
        let failResult = await store.upsertReviewNote(threadID: "t1", note: newNote)
        if case .success = failResult {
            Issue.record("expected note failure")
        }
        #expect(store.thread(id: "t1")?.reviewNotes.map(\.id) == ["rn-existing"])
        #expect(store.toast?.title == store.l10n.t("notes.actionFailed"))

        let failDelete = await store.deleteReviewNote(threadID: "t1", noteID: "rn-existing")
        if case .success = failDelete {
            Issue.record("expected delete failure")
        }
        #expect(store.thread(id: "t1")?.reviewNotes.map(\.id) == ["rn-existing"])
    }

    // MARK: - Locale completeness

    @Test func phase3Batch3LocaleKeysExistAcrossAllEightLocales() {
        let keys = [
            "host.secHosts", "host.addHost", "host.switchTo", "host.currentHost", "host.removeHost",
            "host.removeHostConfirmTitle", "host.toastSwitchedTitle", "host.toastSwitchedDesc",
            "bots.attach", "bots.attachPhotos", "bots.attachFiles", "bots.attachmentLimit",
            "bots.attachmentReadFailed", "bots.attachmentsUnsupported", "bots.downloadAttachmentFailed",
            "terminal.title", "terminal.newShell", "terminal.newTui", "terminal.scopeRequired",
            "terminal.takeControl", "terminal.youControl", "terminal.viewOnly", "terminal.exitCode",
            "terminal.keyEsc", "terminal.keyTab", "terminal.keyCtrlC", "terminal.keyUp", "terminal.keyDown",
            "terminal.keyLeft", "terminal.keyRight", "terminal.inputPlaceholder", "terminal.send",
            "files.title", "files.browseTitle", "files.binaryNotice", "files.truncatedNotice",
            "files.readOnlyNotice", "files.save", "files.saveFailed", "files.savedTitle", "files.savedDesc",
            "notes.title", "notes.add", "notes.edit", "notes.delete", "notes.resolve", "notes.reopen",
            "notes.path", "notes.pathPlaceholder", "notes.startLine", "notes.endLine", "notes.save",
            "notes.lines", "notes.line", "notes.pathRequired", "notes.textRequired", "notes.invalidLines",
            "detail.moreActions"
        ]
        for lang in AppLanguage.bundledLocales {
            let l10n = CoveL10n(language: lang)
            for key in keys {
                #expect(l10n.t(key) != key, "missing \(key) in \(lang.rawValue)")
            }
            #expect(l10n.tf("host.removeHostConfirmTitle", ["name": "Studio"]).contains("Studio"))
            #expect(l10n.tf("host.toastSwitchedDesc", ["name": "Studio"]).contains("Studio"))
            #expect(!l10n.tf("host.toastSwitchedDesc", ["name": "Studio"]).contains("{name}"))
            #expect(l10n.tf("bots.downloadAttachmentFailed", ["name": "a.pdf"]).contains("a.pdf"))
            #expect(l10n.tf("terminal.exitCode", ["code": "7"]).contains("7"))
            #expect(l10n.tf("terminal.viewOnly", ["name": "Phone B"]).contains("Phone B"))
            #expect(l10n.tf("terminal.viewers", ["count": "2"]).contains("2"))
            #expect(l10n.tf("files.savedDesc", ["path": "a.swift"]).contains("a.swift"))
            #expect(l10n.tf("notes.lines", ["start": "2", "end": "4"]).contains("2"))
            #expect(l10n.tf("notes.lines", ["start": "2", "end": "4"]).contains("4"))
            #expect(l10n.tf("notes.line", ["line": "9"]).contains("9"))
            #expect(l10n.t("terminal.scopeRequired").contains("required_scope: \"terminal\""))
        }
    }
}
