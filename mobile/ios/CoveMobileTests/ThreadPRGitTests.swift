import Foundation
import Testing
@testable import CoveMobile

private struct PRGitTestAuth: CoveBiometricAuthenticator {
    func authenticate(reason: String) async -> Bool { true }
}

/// Synthetic in-memory backend for Phase 3 Batch 2 store behavior tests.
private final class PRGitTestBackend: CoveBackendClient, @unchecked Sendable {
    var snapshot: WorkspaceSnapshot
    var tierUpdates: [(threadID: String, serviceTier: String)] = []
    var sentMessages: [(threadID: String, text: String)] = []
    var createdDrafts: [NewTaskDraft] = []
    var fetchPRCalls: [String] = []
    var refreshPRCalls: [String] = []
    var rerunCalls: [(threadID: String, runID: String)] = []
    var commitCalls: [(threadID: String, message: String)] = []
    var createPRCalls: [(threadID: String, title: String, body: String)] = []
    var failTierUpdate = false
    var failCommitWithConflict = false
    var failCreatePRWithConflict = false
    var prDetails = PRDetails(
        found: true,
        number: "42",
        url: "https://github.com/example/repo/pull/42",
        title: "Fix race",
        state: "open",
        reviewDecision: "REVIEW_REQUIRED",
        headRefName: "feat/x",
        headRefOID: "abcdef1234567",
        isDraft: false,
        ci: "failed",
        checks: [
            PRCheck(name: "unit", url: "https://github.com/example/repo/runs/9", runID: "run-9", state: "failed")
        ],
        comments: [
            PRComment(path: "Sources/App.swift", body: "Please add a test", url: "https://github.com/example/repo/pull/42#r1", line: 12, outdated: false)
        ],
        partial: false
    )
    var runLogs = "line 1\nline 2"
    var rerunResult = PRRunRerunResult(ok: true, output: "rerun queued")
    var commitResult = GitCommitResult(ok: true, output: "pushed to origin/feat/x")
    var createPRResult = CreatePRResult(number: "42", url: "https://github.com/example/repo/pull/42")

    init() {
        let thread = AgentThread(
            id: "t1",
            title: "PR thread",
            snippet: "Ready",
            repoName: "demo",
            branch: "feat/x",
            baseBranch: "main",
            workspace: "worktree",
            provider: .codex,
            model: "Codex",
            modelID: "gpt-5",
            effort: "high",
            status: .ready,
            timeLabel: "now",
            added: 1,
            deleted: 0,
            prNumber: nil,
            messages: [ChatTurn(id: "m1", role: .assistant, text: "Ready")],
            diffs: [],
            serviceTier: "",
            currentTier: "normal",
            serviceTiers: [
                ServiceTierOption(id: "normal", name: "Normal"),
                ServiceTierOption(id: "fast", name: "Fast")
            ],
            availableCommands: [
                SlashCommand(name: "review", description: "Review code", inputHint: "<path>"),
                SlashCommand(name: "/compact", description: "Compact context", inputHint: "")
            ]
        )
        self.snapshot = WorkspaceSnapshot(
            host: HostProfile(
                id: "host-pr",
                name: "PR Test Host",
                tailscaleHost: "http://127.0.0.1:8420",
                latencyMs: 5,
                isOnline: true,
                sseConnected: true,
                version: "v0.6.0",
                latencyHistory: [5],
                capabilities: ["files", "pr", "review_notes", "service_tier"]
            ),
            repos: [
                HostRepo(
                    id: "r1",
                    name: "demo",
                    path: "/synthetic/demo",
                    baseBranch: "main",
                    branches: ["main", "develop"]
                )
            ],
            agents: [
                HostAgent(
                    id: "codex",
                    provider: .codex,
                    name: "Codex",
                    label: "Codex",
                    enabled: true,
                    installed: true,
                    defaultModel: "Codex",
                    models: [
                        HostModelOption(id: "gpt-5", label: "Codex", defaultEffort: "high", efforts: ["low", "high"])
                    ]
                )
            ],
            threads: [thread],
            approvals: []
        )
    }

    func fetchSnapshot(refreshDiffs: Bool) async throws -> WorkspaceSnapshot { snapshot }
    func listDirectory(path: String) async throws -> HostDirListing {
        HostDirListing(currentPath: path.isEmpty ? "/synthetic" : path, parentPath: nil, isGitRepo: false, entries: [])
    }
    func registerRepo(path: String) async throws -> HostRepo {
        HostRepo(id: "r-new", name: "demo", path: path, baseBranch: "main", branches: ["main"])
    }
    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws {}
    func resolveApproval(id: String, decision: ApprovalDecision) async throws {}

    func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String {
        sentMessages.append((threadID, text))
        return "ok"
    }

    func createThread(draft: NewTaskDraft) async throws -> AgentThread {
        createdDrafts.append(draft)
        return AgentThread(
            id: "th-new",
            title: draft.prompt.isEmpty ? "Session" : draft.prompt,
            snippet: "ready",
            repoName: draft.repoName.isEmpty ? "demo" : draft.repoName,
            branch: draft.workspaceMode == .worktree ? "feat/new" : draft.baseBranch,
            baseBranch: draft.baseBranch,
            workspace: draft.workspaceMode.apiValue,
            provider: draft.provider,
            model: draft.model?.label ?? draft.provider.defaultModel,
            status: .ready,
            timeLabel: "now",
            added: 0,
            deleted: 0,
            prNumber: nil,
            messages: [],
            diffs: []
        )
    }

    func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread {
        guard let idx = snapshot.threads.firstIndex(where: { $0.id == threadID }) else { return snapshot.threads[0] }
        snapshot.threads[idx].modelID = modelID
        snapshot.threads[idx].model = modelLabel
        snapshot.threads[idx].effort = effort
        return snapshot.threads[idx]
    }

    func updateThreadServiceTier(threadID: String, serviceTier: String) async throws -> AgentThread {
        tierUpdates.append((threadID, serviceTier))
        if failTierUpdate {
            throw CoveRemoteError.httpError(500, "Tier update failed")
        }
        guard let idx = snapshot.threads.firstIndex(where: { $0.id == threadID }) else { return snapshot.threads[0] }
        snapshot.threads[idx].serviceTier = serviceTier
        if !serviceTier.isEmpty {
            snapshot.threads[idx].currentTier = serviceTier
        }
        return snapshot.threads[idx]
    }

    func fetchThreadPR(threadID: String) async throws -> PRDetails {
        fetchPRCalls.append(threadID)
        return prDetails
    }

    func refreshThreadPR(threadID: String) async throws -> PRDetails {
        refreshPRCalls.append(threadID)
        return prDetails
    }

    func fetchPRRunLogs(threadID: String, runID: String) async throws -> String {
        runLogs
    }

    func rerunPRRun(threadID: String, runID: String) async throws -> PRRunRerunResult {
        rerunCalls.append((threadID, runID))
        return rerunResult
    }

    func commitThreadChanges(threadID: String, message: String) async throws -> GitCommitResult {
        commitCalls.append((threadID, message))
        if failCommitWithConflict {
            throw CoveRemoteError.controlConflict("Other Phone", "thread is currently controlled by Other Phone")
        }
        return commitResult
    }

    func createThreadPR(threadID: String, title: String, body: String) async throws -> CreatePRResult {
        createPRCalls.append((threadID, title, body))
        if failCreatePRWithConflict {
            throw CoveRemoteError.controlConflict("Other Phone", "thread is currently controlled by Other Phone")
        }
        return createPRResult
    }

    func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws {}

    func pairHost(qrPayload: String) async throws -> HostProfile { snapshot.host }
}

/// Hermetic URLProtocol for LiveCoveServeClient Phase 3 Batch 2 wire tests.
private final class MockPRGitURLProtocol: URLProtocol, @unchecked Sendable {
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

private func readPRGitRequestBody(_ request: URLRequest) -> [String: Any]? {
    let data: Data?
    if let body = request.httpBody {
        data = body
    } else if let stream = request.httpBodyStream {
        stream.open()
        defer { stream.close() }
        var buf = Data()
        let chunkSize = 4096
        let temp = UnsafeMutablePointer<UInt8>.allocate(capacity: chunkSize)
        defer { temp.deallocate() }
        while stream.hasBytesAvailable {
            let read = stream.read(temp, maxLength: chunkSize)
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

private func makePRGitClient(session: URLSession) throws -> LiveCoveServeClient {
    try LiveCoveServeClient(
        credentials: PairedHostCredentials(
            baseURL: "https://mock-pr.invalid",
            token: "mock-token",
            deviceID: "mock-device",
            hostName: "Mock Host"
        ),
        session: session
    )
}

@Suite(.serialized)
struct ThreadPRGitTests {
    // MARK: - Wire DTO decoding

    @Test func decodesPascalCasePRChecksCommentsAndSlashCommands() throws {
        let checkData = Data(#"{"Name":"unit","URL":"https://example.test/runs/9","RunID":"run-9","State":"failed"}"#.utf8)
        let check = try JSONDecoder().decode(PRCheck.self, from: checkData)
        #expect(check.name == "unit")
        #expect(check.url == "https://example.test/runs/9")
        #expect(check.runID == "run-9")
        #expect(check.state == "failed")
        #expect(check.normalizedState == "failed")

        let commentData = Data(#"{"Path":"Sources/App.swift","Body":"Please add a test","URL":"https://example.test/pull/42#r1","Line":12,"Outdated":true}"#.utf8)
        let comment = try JSONDecoder().decode(PRComment.self, from: commentData)
        #expect(comment.path == "Sources/App.swift")
        #expect(comment.body == "Please add a test")
        #expect(comment.url == "https://example.test/pull/42#r1")
        #expect(comment.line == 12)
        #expect(comment.outdated)

        let commandData = Data(#"{"Name":"/review","Description":"Review code","InputHint":"<path>"}"#.utf8)
        let command = try JSONDecoder().decode(SlashCommand.self, from: commandData)
        #expect(command.name == "/review")
        #expect(command.cleanName == "review")
        #expect(command.insertionText == "/review ")
        #expect(command.description == "Review code")
        #expect(command.inputHint == "<path>")
    }

    @Test func liveClientDecodesPRDetailsChecksCommentsLogsAndRerun() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockPRGitURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makePRGitClient(session: session)

        let prJSON = """
        {
          "found": true,
          "number": "42",
          "url": "https://github.com/example/repo/pull/42",
          "title": "Fix race",
          "state": "open",
          "review_decision": "REVIEW_REQUIRED",
          "head_ref_name": "feat/x",
          "head_ref_oid": "abcdef1234567",
          "is_draft": false,
          "ci": "failed",
          "checks": [
            {"Name": "unit", "URL": "https://github.com/example/repo/runs/9", "RunID": "run-9", "State": "failed"},
            {"Name": "lint", "URL": "", "RunID": "run-10", "State": "passed"}
          ],
          "comments": [
            {"Path": "Sources/App.swift", "Body": "Please add a test", "URL": "https://github.com/example/repo/pull/42#r1", "Line": 12, "Outdated": false}
          ],
          "partial": true
        }
        """
        var requests: [(method: String, path: String)] = []
        MockPRGitURLProtocol.handler = { request in
            let method = request.httpMethod ?? ""
            let path = request.url?.path ?? ""
            requests.append((method, path))
            switch (method, path) {
            case ("GET", "/api/v1/threads/t1/pr"), ("POST", "/api/v1/threads/t1/pr/refresh"):
                return (200, Data(prJSON.utf8))
            case ("GET", "/api/v1/threads/t1/pr/runs/run-9/logs"):
                return (200, Data(#"{"logs":"failure line 1\nline 2"}"#.utf8))
            case ("POST", "/api/v1/threads/t1/pr/runs/run-9/rerun"):
                return (200, Data(#"{"ok":true,"output":"rerun queued"}"#.utf8))
            default:
                return (404, Data(#"{"error":"not found"}"#.utf8))
            }
        }
        defer { MockPRGitURLProtocol.handler = nil }

        let details = try await client.fetchThreadPR(threadID: "t1")
        #expect(details.found)
        #expect(details.number == "42")
        #expect(details.url == "https://github.com/example/repo/pull/42")
        #expect(details.title == "Fix race")
        #expect(details.state == "open")
        #expect(details.reviewDecision == "REVIEW_REQUIRED")
        #expect(details.headRefName == "feat/x")
        #expect(details.headRefOID == "abcdef1234567")
        #expect(details.ci == "failed")
        #expect(details.partial)
        #expect(details.checks.map(\.runID) == ["run-9", "run-10"])
        #expect(details.checks.first?.name == "unit")
        #expect(details.checks.first?.normalizedState == "failed")
        #expect(details.comments.count == 1)
        #expect(details.comments.first?.path == "Sources/App.swift")
        #expect(details.comments.first?.line == 12)
        #expect(details.comments.first?.outdated == false)

        let refreshed = try await client.refreshThreadPR(threadID: "t1")
        #expect(refreshed.number == "42")

        let logs = try await client.fetchPRRunLogs(threadID: "t1", runID: "run-9")
        #expect(logs == "failure line 1\nline 2")

        let rerun = try await client.rerunPRRun(threadID: "t1", runID: "run-9")
        #expect(rerun.ok)
        #expect(rerun.output == "rerun queued")

        #expect(requests.map { $0.method } == ["GET", "POST", "GET", "POST"])
        #expect(requests.map { $0.path } == [
            "/api/v1/threads/t1/pr",
            "/api/v1/threads/t1/pr/refresh",
            "/api/v1/threads/t1/pr/runs/run-9/logs",
            "/api/v1/threads/t1/pr/runs/run-9/rerun"
        ])
    }

    @Test func liveClientDecodesThreadCommandsTiersAndPatchesServiceTier() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockPRGitURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makePRGitClient(session: session)

        let threadJSON = """
        {
          "id": "t1",
          "repo_name": "demo",
          "title": "PR thread",
          "snippet": "Ready",
          "branch": "feat/x",
          "base_branch": "main",
          "workspace": "worktree",
          "provider": "codex",
          "model": "Codex",
          "model_id": "gpt-5",
          "effort": "high",
          "service_tier": "fast",
          "current_tier": "normal",
          "service_tiers": [{"id": "normal", "name": "Normal"}, {"id": "fast", "name": "Fast"}],
          "context_used": 12000,
          "context_window": 200000,
          "available_commands": [
            {"Name": "review", "Description": "Review code", "InputHint": "<path>", "trigger": "/", "builtin": "review"},
            {"Name": "/compact", "Description": "Compact context", "InputHint": ""},
            {"Name": "skill:release", "Description": "Prepare release", "InputHint": "", "trigger": "@", "builtin": ""}
          ],
          "status": "ready",
          "updated_at": "2026-12-19T00:00:00Z",
          "added": 0,
          "deleted": 0,
          "messages": [
            {"id": "u1", "role": "user", "text": "go"},
            {"id": "a1", "role": "assistant", "text": "done", "usage": {
              "input_tokens": 8000, "output_tokens": 2000, "thinking_tokens": 500,
              "total_tokens": 10000, "context_used": 10000, "context_window": 200000, "cost_usd": 0.02
            }}
          ],
          "diffs": []
        }
        """
        var requests: [(method: String, path: String, body: [String: Any]?, soft: String?)] = []
        MockPRGitURLProtocol.handler = { request in
            requests.append((
                request.httpMethod ?? "",
                request.url?.path ?? "",
                readPRGitRequestBody(request),
                request.value(forHTTPHeaderField: "X-Cove-Control-Mode")
            ))
            return (200, Data(threadJSON.utf8))
        }
        defer { MockPRGitURLProtocol.handler = nil }

        let thread = try await client.fetchThread(id: "t1")
        #expect(thread.serviceTier == "fast")
        #expect(thread.currentTier == "normal")
        #expect(thread.effectiveServiceTier == "fast")
        #expect(thread.serviceTiers?.map(\.id) == ["normal", "fast"])
        #expect(thread.serviceTiers?.map(\.displayName) == ["Normal", "Fast"])
        #expect(thread.availableCommands?.map(\.name) == ["review", "/compact", "skill:release"])
        #expect(thread.availableCommands?.first?.description == "Review code")
        #expect(thread.availableCommands?.first?.inputHint == "<path>")
        #expect(thread.availableCommands?.first?.builtin == "review")
        #expect(thread.availableCommands?[1].cleanName == "compact")
        #expect(thread.availableCommands?.last?.trigger == "@")
        #expect(thread.contextUsed == 12000)
        #expect(thread.contextWindow == 200000)
        #expect(thread.messages.last?.usage?.totalTokens == 10000)
        #expect(thread.messages.last?.usage?.thinkingTokens == 500)
        #expect(thread.messages.last?.usage?.costUsd == 0.02)

        _ = try await client.updateThreadServiceTier(threadID: "t1", serviceTier: "normal")
        #expect(requests.count == 2)
        #expect(requests[1].method == "PATCH")
        #expect(requests[1].path == "/api/v1/threads/t1")
        #expect(requests[1].body?["service_tier"] as? String == "normal")
        #expect(requests[1].soft == "soft")
    }

    @Test func liveClientForwardsNewTaskBaseBranchEffortAndServiceTier() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockPRGitURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makePRGitClient(session: session)

        let createdJSON = """
        {
          "id": "new-1",
          "repo_name": "demo",
          "title": "Ship it",
          "snippet": "ready",
          "branch": "feat/new",
          "base_branch": "develop",
          "workspace": "worktree",
          "provider": "claude",
          "model": "Claude Opus 4.6",
          "status": "running",
          "updated_at": "2026-12-19T00:00:00Z",
          "added": 0,
          "deleted": 0,
          "messages": []
        }
        """
        var capturedMethod = ""
        var capturedPath = ""
        var capturedBody: [String: Any]?
        MockPRGitURLProtocol.handler = { request in
            capturedMethod = request.httpMethod ?? ""
            capturedPath = request.url?.path ?? ""
            capturedBody = readPRGitRequestBody(request)
            return (201, Data(createdJSON.utf8))
        }
        defer { MockPRGitURLProtocol.handler = nil }

        let model = HostModelOption(
            id: "claude-opus-4-6",
            label: "Claude Opus 4.6",
            defaultEffort: "high",
            efforts: ["low", "high", "max"]
        )
        let draft = NewTaskDraft(
            repoName: "demo",
            repoPath: "/synthetic/demo",
            workspaceMode: .worktree,
            baseBranch: "develop",
            provider: .claude,
            prompt: "Ship it",
            permissionMode: .host,
            model: model,
            effort: "max",
            serviceTier: "fast"
        )
        let created = try await client.createThread(draft: draft)
        #expect(created.id == "new-1")
        #expect(created.baseBranch == "develop")
        #expect(capturedMethod == "POST")
        #expect(capturedPath == "/api/v1/threads")
        #expect(capturedBody?["base_branch"] as? String == "develop")
        #expect(capturedBody?["effort"] as? String == "max")
        #expect(capturedBody?["service_tier"] as? String == "fast")
        #expect(capturedBody?["model_id"] as? String == "claude-opus-4-6")
        #expect(capturedBody?["model_label"] as? String == "Claude Opus 4.6")

        // When no explicit effort is chosen, the selected model's default effort is forwarded.
        let defaulted = LiveCoveServeClient.createThreadPayload(from: NewTaskDraft(
            repoName: "demo",
            workspaceMode: .worktree,
            baseBranch: "main",
            provider: .claude,
            prompt: "Default effort",
            model: model
        ))
        #expect(defaulted["effort"] as? String == "high")
        #expect(defaulted["service_tier"] == nil)

        // Models without a default effort fall back to their first supported effort.
        let firstEffort = LiveCoveServeClient.createThreadPayload(from: NewTaskDraft(
            repoName: "demo",
            workspaceMode: .worktree,
            baseBranch: "main",
            provider: .claude,
            prompt: "First effort",
            model: HostModelOption(id: "m", label: "Model", efforts: ["low", "high"])
        ))
        #expect(firstEffort["effort"] as? String == "low")
    }

    @Test func liveClientCommitsAndCreatesPR() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockPRGitURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makePRGitClient(session: session)

        var requests: [(method: String, path: String, body: [String: Any]?, soft: String?)] = []
        MockPRGitURLProtocol.handler = { request in
            let method = request.httpMethod ?? ""
            let path = request.url?.path ?? ""
            requests.append((
                method,
                path,
                readPRGitRequestBody(request),
                request.value(forHTTPHeaderField: "X-Cove-Control-Mode")
            ))
            if path == "/api/v1/threads/t1/git/commit" {
                return (200, Data(#"{"ok":true,"output":"pushed to origin/feat/x"}"#.utf8))
            }
            if path == "/api/v1/threads/t1/git/pr" {
                return (201, Data(#"{"number":"42","url":"https://github.com/example/repo/pull/42"}"#.utf8))
            }
            return (404, Data(#"{"error":"not found"}"#.utf8))
        }
        defer { MockPRGitURLProtocol.handler = nil }

        let commit = try await client.commitThreadChanges(threadID: "t1", message: "Fix race")
        #expect(commit.ok)
        #expect(commit.output == "pushed to origin/feat/x")

        let pr = try await client.createThreadPR(threadID: "t1", title: "Fix race", body: "Adds a regression test.")
        #expect(pr.number == "42")
        #expect(pr.url == "https://github.com/example/repo/pull/42")

        #expect(requests.count == 2)
        #expect(requests[0].method == "POST")
        #expect(requests[0].path == "/api/v1/threads/t1/git/commit")
        #expect(requests[0].body?["message"] as? String == "Fix race")
        #expect(requests[0].soft == "soft")
        #expect(requests[1].method == "POST")
        #expect(requests[1].path == "/api/v1/threads/t1/git/pr")
        #expect(requests[1].body?["title"] as? String == "Fix race")
        #expect(requests[1].body?["body"] as? String == "Adds a regression test.")
        #expect(requests[1].soft == "soft")
    }

    @Test func liveClientSurfacesControlConflictDeviceName() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockPRGitURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try makePRGitClient(session: session)

        MockPRGitURLProtocol.handler = { _ in
            let conflict = """
            {
              "error": "thread is currently controlled by Other Phone",
              "code": "control_conflict",
              "controller": {
                "thread_id": "t1",
                "device_id": "dev-2",
                "device_name": "Other Phone",
                "acquired_at": "2026-12-19T00:00:00Z",
                "last_seen_at": "2026-12-19T00:00:00Z"
              }
            }
            """
            return (409, Data(conflict.utf8))
        }
        defer { MockPRGitURLProtocol.handler = nil }

        do {
            _ = try await client.commitThreadChanges(threadID: "t1", message: "Fix race")
            Issue.record("expected controlConflict error")
        } catch let error as CoveRemoteError {
            guard case .controlConflict(let device, _) = error else {
                Issue.record("unexpected error: \(error)")
                return
            }
            #expect(device == "Other Phone")
            let en = CoveL10n(language: .en)
            let localized = error.localizedDescription(using: en)
            #expect(localized.contains("Other Phone"))
            #expect(localized == en.tf("errors.controlConflict", ["device": "Other Phone"]))
        } catch {
            Issue.record("unexpected error type: \(error)")
        }
    }

    // MARK: - Slash command filtering

    @Test func slashCommandMatchingFiltersByPrefixAndCaseInsensitively() {
        let commands = [
            SlashCommand(name: "review", description: "Review path changes", inputHint: "<path>"),
            SlashCommand(name: "preview", description: "Preview", inputHint: ""),
            SlashCommand(name: "/compact", description: "Compact", inputHint: ""),
            SlashCommand(name: "", description: "Invalid", inputHint: "")
        ]

        // No leading slash or a space after the command hides the menu.
        #expect(SlashCommand.matching(for: "", in: commands).isEmpty)
        #expect(SlashCommand.matching(for: "review", in: commands).isEmpty)
        #expect(SlashCommand.matching(for: "/review Sources/App.swift", in: commands).isEmpty)

        // A bare slash lists all valid commands and ignores blank names.
        #expect(SlashCommand.matching(for: "/", in: commands).map(\.cleanName) == ["review", "preview", "compact"])

        // Prefix matches rank ahead of substring matches and matching is case-insensitive.
        let re = SlashCommand.matching(for: "/RE", in: commands)
        #expect(re.map(\.cleanName) == ["review", "preview"])
        #expect(SlashCommand.matching(for: "/comp", in: commands).map(\.cleanName) == ["compact"])
        // Descriptions participate in matching too.
        #expect(SlashCommand.matching(for: "/path", in: commands).map(\.cleanName) == ["review"])
        #expect(SlashCommand.matching(for: "/zzz", in: commands).isEmpty)
    }

    @Test func effectiveSlashCommandsMatchesProviderBuiltinsAndDedupes() {
        let codex = SlashCommand.effective(for: .codex)
        #expect(codex.map(\.cleanName) == ["goal", "compact", "review"])
        #expect(codex.map(\.builtin) == ["goal", "compact", "review"])
        #expect(SlashCommand.effective(for: .claude).map(\.cleanName) == ["compact", "review"])
        #expect(SlashCommand.effective(for: .pi).map(\.cleanName) == ["compact", "review"])
        #expect(SlashCommand.effective(for: .opencode).map(\.cleanName) == ["review"])

        let custom = SlashCommand.effective(for: .codex, advertised: [
            SlashCommand(name: "review", description: "Native review"),
            SlashCommand(name: "/deploy", description: "Deploy preview"),
            SlashCommand(name: "DEPLOY", description: "Duplicate")
        ])
        #expect(custom.map(\.cleanName) == ["goal", "review", "deploy", "compact"])
        #expect(custom.first(where: { $0.cleanName == "review" })?.builtin == "")
        #expect(SlashCommand.matching(for: "/re", in: codex).map(\.cleanName) == ["review"])
    }

    @Test func hostAgentDecodesCachedAvailableCommandsForNewTask() throws {
        let json = """
        {
          "id": "codex",
          "provider": "codex",
          "name": "Codex",
          "label": "Codex",
          "enabled": true,
          "installed": true,
          "defaultModel": "Codex",
          "availableCommands": [
            {"Name": "deploy", "Description": "Deploy preview"},
            {"Name": "skill:ship", "Description": "Ship it", "trigger": "@"}
          ]
        }
        """.data(using: .utf8)!
        let agent = try JSONDecoder().decode(HostAgent.self, from: json)
        let merged = SlashCommand.effective(for: agent.provider, advertised: agent.availableCommands ?? [])
        #expect(merged.map(\.cleanName) == ["goal", "deploy", "skill:ship", "compact", "review"])
    }

    // MARK: - Store behavior

    @MainActor
    private func makeStore(_ backend: PRGitTestBackend) async -> CoveStore {
        let defaults = UserDefaults(suiteName: "cove.prgit.test.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, authenticator: PRGitTestAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        return store
    }

    @MainActor
    @Test func slashCommandSubmitsAsPlainMessage() async {
        let backend = PRGitTestBackend()
        let store = await makeStore(backend)

        store.setComposerText("/review Sources/App.swift", for: "t1")
        await store.sendComposerMessage(threadID: "t1")

        #expect(backend.sentMessages.count == 1)
        #expect(backend.sentMessages.first?.threadID == "t1")
        #expect(backend.sentMessages.first?.text == "/review Sources/App.swift")
        #expect(store.composerText(for: "t1").isEmpty)
    }

    @Test func agentThreadEffectiveServiceTierFallsBackToHostCurrentTier() {
        let backend = PRGitTestBackend()
        var thread = backend.snapshot.threads[0]
        #expect(thread.serviceTier.isEmpty)
        #expect(thread.currentTier == "normal")
        #expect(thread.effectiveServiceTier == "normal")

        thread.serviceTier = "fast"
        #expect(thread.effectiveServiceTier == "fast")

        thread.serviceTier = ""
        #expect(thread.effectiveServiceTier == "normal")
    }

    @MainActor
    @Test func updateThreadServiceTierAppliesClearsAndRollsBackOnFailure() async {
        let backend = PRGitTestBackend()
        let store = await makeStore(backend)

        await store.updateThreadServiceTier(threadID: "t1", serviceTier: "fast")
        #expect(backend.tierUpdates.count == 1)
        #expect(backend.tierUpdates.first?.threadID == "t1")
        #expect(backend.tierUpdates.first?.serviceTier == "fast")
        #expect(store.thread(id: "t1")?.serviceTier == "fast")
        #expect(store.thread(id: "t1")?.effectiveServiceTier == "fast")
        #expect(store.thread(id: "t1")?.messages.count == 1)
        #expect(store.toast?.title == store.l10n.t("toast.tierSwitched"))

        // Selecting Default clears the explicit tier and falls back to host current tier.
        await store.updateThreadServiceTier(threadID: "t1", serviceTier: "")
        #expect(backend.tierUpdates.count == 2)
        #expect(backend.tierUpdates.last?.serviceTier == "")
        #expect(store.thread(id: "t1")?.serviceTier == "")
        #expect(store.thread(id: "t1")?.effectiveServiceTier == "normal")
        #expect(store.toast?.subtitle == store.l10n.t("tier.default"))

        backend.failTierUpdate = true
        await store.updateThreadServiceTier(threadID: "t1", serviceTier: "normal")
        #expect(backend.tierUpdates.count == 3)
        #expect(backend.tierUpdates.last?.serviceTier == "normal")
        #expect(store.thread(id: "t1")?.serviceTier == "")
        #expect(store.toast?.title == store.l10n.t("toast.tierSwitchFail"))
    }

    @MainActor
    @Test func newTaskForwardsBaseBranchEffortAndServiceTier() async {
        let backend = PRGitTestBackend()
        let store = await makeStore(backend)
        let model = HostModelOption(
            id: "gpt-5",
            label: "Codex",
            defaultEffort: "high",
            efforts: ["low", "high"]
        )
        let draft = NewTaskDraft(
            repoName: "demo",
            repoPath: "/synthetic/demo",
            workspaceMode: .worktree,
            baseBranch: "develop",
            provider: .codex,
            prompt: "Ship it",
            permissionMode: .host,
            model: model,
            effort: "low",
            serviceTier: "fast"
        )

        await store.createNewTask(draft)

        #expect(backend.createdDrafts.count == 1)
        #expect(backend.createdDrafts.first?.baseBranch == "develop")
        #expect(backend.createdDrafts.first?.effort == "low")
        #expect(backend.createdDrafts.first?.serviceTier == "fast")
        #expect(backend.createdDrafts.first?.model?.id == "gpt-5")
        #expect(store.threads.contains(where: { $0.id == "th-new" }))
    }

    @MainActor
    @Test func storeLoadsPRRefreshesLogsRerunsCommitAndCreatesPR() async throws {
        let backend = PRGitTestBackend()
        let store = await makeStore(backend)

        await store.loadThreadPR(threadID: "t1")
        #expect(backend.fetchPRCalls == ["t1"])
        #expect(store.threadPRsByID["t1"]?.number == "42")
        #expect(store.threadPRsByID["t1"]?.checks.first?.runID == "run-9")
        #expect(store.thread(id: "t1")?.prNumber == "42")
        #expect(!store.loadingPRThreadIDs.contains("t1"))
        #expect(store.prErrorByThreadID["t1"] == nil)

        await store.loadThreadPR(threadID: "t1", refresh: true)
        #expect(backend.refreshPRCalls == ["t1"])

        let logs = try await store.fetchPRRunLogs(threadID: "t1", runID: "run-9")
        #expect(logs == "line 1\nline 2")

        await store.rerunPRRun(threadID: "t1", runID: "run-9")
        #expect(backend.rerunCalls.count == 1)
        #expect(backend.rerunCalls.first?.runID == "run-9")
        #expect(backend.refreshPRCalls.count == 2)
        #expect(store.toast?.title == store.l10n.t("pr.rerunQueued"))
        #expect(store.rerunningPRRunIDs.isEmpty)

        let commit = await store.commitThreadChanges(threadID: "t1", message: "Fix race")
        guard case .success(let commitResult) = commit else {
            Issue.record("expected commit success")
            return
        }
        #expect(commitResult.output == "pushed to origin/feat/x")
        #expect(backend.commitCalls.first?.threadID == "t1")
        #expect(backend.commitCalls.first?.message == "Fix race")
        #expect(store.toast?.title == store.l10n.t("git.commitSuccess"))

        let created = await store.createThreadPR(threadID: "t1", title: "Fix race", body: "Adds a test")
        guard case .success(let prResult) = created else {
            Issue.record("expected create PR success")
            return
        }
        #expect(prResult.number == "42")
        #expect(backend.createPRCalls.count == 1)
        #expect(backend.createPRCalls.first?.title == "Fix race")
        #expect(backend.createPRCalls.first?.body == "Adds a test")
        #expect(store.thread(id: "t1")?.prNumber == "42")
        #expect(store.toast?.title == store.l10n.t("git.prCreated"))
    }

    @MainActor
    @Test func storeSurfacesControlConflictOnCommit() async {
        let backend = PRGitTestBackend()
        let store = await makeStore(backend)
        backend.failCommitWithConflict = true

        let result = await store.commitThreadChanges(threadID: "t1", message: "Fix race")
        guard case .failure(let error) = result else {
            Issue.record("expected commit failure")
            return
        }
        let en = CoveL10n(language: .en)
        let message = (error as? CoveRemoteError)?.localizedDescription(using: en) ?? error.localizedDescription
        #expect(message.contains("Other Phone"))
        #expect(store.toast?.title == store.l10n.t("git.commitFailed"))
        #expect(store.toast?.subtitle.contains("Other Phone") == true)

        backend.failCreatePRWithConflict = true
        let prResult = await store.createThreadPR(threadID: "t1", title: "Fix race", body: "Body")
        guard case .failure(let prError) = prResult else {
            Issue.record("expected create PR failure")
            return
        }
        let prMessage = (prError as? CoveRemoteError)?.localizedDescription(using: en) ?? prError.localizedDescription
        #expect(prMessage.contains("Other Phone"))
        #expect(store.toast?.title == store.l10n.t("git.prCreateFailed"))
        #expect(store.toast?.subtitle.contains("Other Phone") == true)
    }

    // MARK: - Locale completeness

    @Test func phase3Batch2LocaleKeysExistAcrossAllEightLocales() {
        let keys = [
            "errors.controlConflict",
            "git.commitShort",
            "git.createPRTitle",
            "newTask.baseBranch",
            "newTask.effort",
            "pr.checksTitle",
            "pr.rerunQueued",
            "pr.title",
            "tier.pickerTitle",
            "toast.tierSwitched"
        ]
        for lang in AppLanguage.bundledLocales {
            let l10n = CoveL10n(language: lang)
            for key in keys {
                #expect(l10n.t(key) != key, "missing \(key) in \(lang.rawValue)")
            }
            let rendered = l10n.tf("errors.controlConflict", ["device": "Phone A"])
            #expect(rendered.contains("Phone A"))
            #expect(!rendered.contains("{device}"))
        }
    }
}
