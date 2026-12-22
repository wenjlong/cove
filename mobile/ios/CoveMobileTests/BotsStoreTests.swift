import Foundation
import Testing
@testable import CoveMobile

private final class StubBotAuthenticator: CoveBiometricAuthenticator, @unchecked Sendable {
    var shouldApprove = true
    var promptCount = 0

    func authenticate(reason: String) async -> Bool {
        promptCount += 1
        return shouldApprove
    }
}

private final class SyntheticBotsBackend: CoveBackendClient, @unchecked Sendable {
    var botsSupported = true
    var snapshot: BotsSnapshot
    var workerDiffs: [DiffFile] = [
        BotDiffBuilder.buildDiffFile(
            name: "sample.go",
            path: "internal/sample.go",
            changeKind: "M",
            oldContent: "line1\noldLine\nline3",
            newContent: "line1\nnewLine\naddedLine\nline3"
        )
    ]
    var resolvedDecisions: [(String, String, String)] = []
    var sentChatMessages: [(String, String, String)] = []
    var goalChanges: [(String, BotGoalChange)] = []
    var groupMessages: [(String, String)] = []
    var failFetchBotsSnapshot = false
    var failResolveBotItem = false
    var failSendBotChat = false
    var failSendBotWorker = false
    var failSendBotGroup = false

    init() {
        let item = BotItem(
            id: "item-1",
            num: 7,
            botID: "bot-1",
            status: "needs_you",
            kind: "approval",
            title: "Run synthetic release check",
            detail: "Synthetic approval detail",
            origin: "Feishu",
            suggestions: ["Approve", "Deny"]
        )
        let worker = BotWorker(
            id: "wk-1",
            botID: "bot-1",
            chatID: "ch-1",
            repoName: "demo-repo",
            branch: "bot/demo-task",
            title: "Synthetic worker task",
            status: "ready",
            added: 2,
            removed: 1,
            filesCount: 1
        )
        let bot1 = BotModel(
            id: "bot-1",
            name: "Alpha Bot",
            slug: "alpha-bot",
            avatar: "whale",
            purpose: "Monitor synthetic CI",
            paused: false,
            provider: "claude",
            allowedRepos: ["demo-repo"],
            connectors: [BotConnector(kind: "feishu", enabled: true, target: "#ops")],
            automations: [BotAutomation(id: "au-1", trigger: "Schedule", title: "Daily summary", schedule: "09:00", enabled: true)],
            items: [item],
            chats: [BotChat(id: "ch-1", title: "Home", messages: [BotMessage(id: "m1", kind: "assistant", text: "Ready.")])],
            workers: [worker],
            memories: [BotMemoryEntry(id: "mem-1", date: "2026-12-15", fact: "Always run unit tests")]
        )
        let bot2 = BotModel(
            id: "bot-2",
            name: "Beta Bot",
            slug: "beta-bot",
            avatar: "owl",
            purpose: "Audit code",
            paused: true,
            provider: "codex",
            chats: [BotChat(id: "ch-2", title: "Home")]
        )
        let group = BotGroup(id: "grp-1", name: "Synthetic Crew", memberBotIDs: ["bot-1", "bot-2"], replyMode: "mention")
        self.snapshot = BotsSnapshot(
            bots: [bot1, bot2],
            groups: [group],
            goals: ["bot-1": BotGoalBoard(mode: "suggest", limit: 6, used: 2, goals: [BotGoal(id: "g-1", objective: "Keep CI green")])],
            activeRuns: ["chat:bot-1:ch-1"],
            repos: ["demo-repo", "extra-repo"]
        )
    }

    func fetchSnapshot(refreshDiffs: Bool) async throws -> WorkspaceSnapshot {
        WorkspaceSnapshot(
            host: HostProfile(id: "h1", name: "Synth-Host", tailscaleHost: "http://127.0.0.1:8420", latencyMs: 10, isOnline: true, sseConnected: true, version: "v1.0.0", latencyHistory: [10]),
            repos: [HostRepo(id: "r1", name: "demo-repo", path: "/tmp/demo-repo", baseBranch: "main", branches: ["main"])],
            agents: [HostAgent(id: "claude", provider: .claude, name: "Claude", label: "Claude", enabled: true, installed: true, defaultModel: "Claude")],
            threads: [],
            approvals: [
                ApprovalGate(id: "ap-1", threadID: "th-1", repoName: "demo-repo", branch: "main", worktreeRelativePath: ".", provider: .claude, toolName: "Bash", command: "echo hi", timestampText: "now")
            ]
        )
    }

    func listDirectory(path: String) async throws -> HostDirListing { HostDirListing(currentPath: "/", parentPath: "/", isGitRepo: false, entries: []) }
    func registerRepo(path: String) async throws -> HostRepo { HostRepo(id: "r", name: "r", path: path, baseBranch: "main", branches: ["main"]) }
    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws {}
    func resolveApproval(id: String, decision: ApprovalDecision) async throws {}
    func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String { "ok" }
    func createThread(draft: NewTaskDraft) async throws -> AgentThread {
        AgentThread(id: "th-new", title: "New", snippet: "", repoName: "demo", branch: "main", baseBranch: "main", provider: .claude, model: "Claude", status: .ready, timeLabel: "now", added: 0, deleted: 0, prNumber: nil, messages: [], diffs: [])
    }
    func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread {
        try await createThread(draft: NewTaskDraft())
    }
    func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws {}
    func pairHost(qrPayload: String) async throws -> HostProfile { try await fetchSnapshot(refreshDiffs: false).host }

    func fetchBotsSnapshot() async throws -> BotsSnapshot {
        if !botsSupported { throw CoveRemoteError.botsUnsupported }
        if failFetchBotsSnapshot { throw CoveRemoteError.httpError(503, "Offline") }
        return snapshot
    }

    func createBot(draft: BotCreateDraft) async throws -> BotModel {
        let created = BotModel(
            id: "bot-new",
            name: draft.name,
            slug: "bot-new",
            avatar: draft.avatar,
            purpose: draft.purpose,
            provider: draft.provider.rawValue,
            allowedRepos: draft.allowedRepos,
            chats: [BotChat(id: "ch-new", title: "Home")]
        )
        snapshot.bots.insert(created, at: 0)
        return created
    }

    func deleteBot(id: String) async throws {
        snapshot.bots.removeAll { $0.id == id }
    }

    func toggleBotPause(id: String) async throws -> Bool {
        guard let idx = snapshot.bots.firstIndex(where: { $0.id == id }) else { return false }
        snapshot.bots[idx].paused.toggle()
        return snapshot.bots[idx].paused
    }

    func patchBot(id: String, patch: BotPatchDraft) async throws -> BotModel {
        guard let idx = snapshot.bots.firstIndex(where: { $0.id == id }) else {
            return BotModel(id: id, name: id, slug: id)
        }
        if let soul = patch.soul { snapshot.bots[idx].soul = soul }
        if let perm = patch.permissionMode { snapshot.bots[idx].permissionMode = perm }
        if let repos = patch.allowedRepos { snapshot.bots[idx].allowedRepos = repos }
        return snapshot.bots[idx]
    }

    func sendBotChatMessage(botID: String, chatID: String, text: String) async throws {
        if failSendBotChat { throw CoveRemoteError.httpError(500, "Chat send failed") }
        sentChatMessages.append((botID, chatID, text))
    }

    func sendBotWorkerMessage(botID: String, workerID: String, text: String) async throws {
        if failSendBotWorker { throw CoveRemoteError.httpError(500, "Worker send failed") }
    }

    func dispatchBotWorker(botID: String, chatID: String, repo: String, prompt: String) async throws -> BotWorker {
        let wk = BotWorker(id: "wk-new", botID: botID, chatID: chatID, repoName: repo, branch: "bot/new", title: prompt, status: "running")
        if let idx = snapshot.bots.firstIndex(where: { $0.id == botID }) {
            snapshot.bots[idx].workers.insert(wk, at: 0)
        }
        return wk
    }

    func fetchBotWorkerDiff(botID: String, workerID: String) async throws -> [DiffFile] {
        workerDiffs
    }

    func resolveBotItem(botID: String, itemID: String, decision: String) async throws {
        if failResolveBotItem { throw CoveRemoteError.httpError(500, "Resolve failed") }
        resolvedDecisions.append((botID, itemID, decision))
        if let bIdx = snapshot.bots.firstIndex(where: { $0.id == botID }),
           let iIdx = snapshot.bots[bIdx].items.firstIndex(where: { $0.id == itemID }) {
            snapshot.bots[bIdx].items[iIdx].resolved = decision
            snapshot.bots[bIdx].items[iIdx].status = "closed"
        }
    }

    func changeBotGoal(botID: String, change: BotGoalChange) async throws {
        goalChanges.append((botID, change))
        var board = snapshot.goals[botID] ?? BotGoalBoard()
        if change.action == "settings", let mode = change.mode {
            board.mode = mode
        } else if change.action == "create", let obj = change.objective {
            board.goals.append(BotGoal(id: "g-new", objective: obj))
        }
        snapshot.goals[botID] = board
    }

    func toggleBotAutomation(botID: String, autoID: String) async throws -> Bool {
        guard let bIdx = snapshot.bots.firstIndex(where: { $0.id == botID }),
              let aIdx = snapshot.bots[bIdx].automations.firstIndex(where: { $0.id == autoID }) else { return false }
        snapshot.bots[bIdx].automations[aIdx].enabled.toggle()
        return snapshot.bots[bIdx].automations[aIdx].enabled
    }

    func addBotMemory(botID: String, fact: String) async throws -> BotMemoryEntry {
        let entry = BotMemoryEntry(id: "mem-new", date: "2026-12-15", fact: fact)
        if let idx = snapshot.bots.firstIndex(where: { $0.id == botID }) {
            snapshot.bots[idx].memories.insert(entry, at: 0)
        }
        return entry
    }

    func forgetBotMemory(botID: String, memID: String) async throws {
        if let idx = snapshot.bots.firstIndex(where: { $0.id == botID }) {
            snapshot.bots[idx].memories.removeAll { $0.id == memID }
        }
    }

    func createBotGroup(name: String, memberBotIDs: [String], routingMode: String) async throws -> BotGroup {
        let grp = BotGroup(id: "grp-new", name: name, memberBotIDs: memberBotIDs, replyMode: routingMode)
        snapshot.groups.insert(grp, at: 0)
        return grp
    }

    func sendBotGroupMessage(groupID: String, text: String) async throws {
        if failSendBotGroup { throw CoveRemoteError.httpError(500, "Group send failed") }
        groupMessages.append((groupID, text))
    }
}

/// Custom URLProtocol for hermetic LiveCoveServeClient Bots wire-format tests.
private final class MockBotsURLProtocol: URLProtocol, @unchecked Sendable {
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
            let resp = HTTPURLResponse(url: request.url!, statusCode: status, httpVersion: nil, headerFields: ["Content-Type": "application/json"])!
            client?.urlProtocol(self, didReceive: resp, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }

    override func stopLoading() {}
}

@Suite(.serialized)
struct BotsStoreTests {
    @Test func avatarSpecParseAndEncode() {
        let plain = BotAvatarSpec.parse("owl")
        #expect(plain.kind == .mascot)
        #expect(plain.mascotID == "owl")
        #expect(plain.bgHex == "#E0E7FF")

        let customBg = BotAvatarSpec.parse("whale:#FDE68A")
        #expect(customBg.mascotID == "whale")
        #expect(customBg.bgHex == "#FDE68A")
        #expect(BotAvatarSpec.encodeMascot("whale", bgHex: "#CCFBF1") == "whale")
        #expect(BotAvatarSpec.encodeMascot("whale", bgHex: "#FDE68A") == "whale:#FDE68A")

        let badge = BotAvatarSpec.parse("badge:QA:#1E293B")
        #expect(badge.kind == .badge)
        #expect(badge.badgeText == "QA")
        #expect(badge.bgHex == "#1E293B")
    }

    @Test func diffBuilderProducesAddedDeletedAndContext() {
        let diff = BotDiffBuilder.buildDiffFile(
            name: "demo.swift",
            path: "Sources/demo.swift",
            changeKind: "M",
            oldContent: "a\nb\nc",
            newContent: "a\nb2\nb3\nc"
        )
        #expect(diff.name == "demo.swift")
        #expect(diff.added == 2)
        #expect(diff.deleted == 1)
        #expect(diff.lines.contains(where: { $0.kind == .addition && $0.text == "b2" }))
        #expect(diff.lines.contains(where: { $0.kind == .deletion && $0.text == "b" }))
    }

    @MainActor
    @Test func storeBotsSyncFiltersAndUnifiedInboxCount() async {
        let backend = SyntheticBotsBackend()
        let auth = StubBotAuthenticator()
        let suite = UserDefaults(suiteName: "bots.test.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, authenticator: auth, defaults: suite)

        await store.refreshSnapshot(silent: true)
        await store.refreshBotsSnapshot(silent: true)

        #expect(store.botsSupported)
        #expect(store.bots.count == 2)
        #expect(store.botGroups.count == 1)
        #expect(store.allPendingBotItems.count == 1)
        #expect(store.totalInboxPendingCount == 2) // 1 agent approval + 1 bot Needs You
        #expect(store.runningBotCount == 1)

        store.botsFilter = .needsYou
        #expect(store.filteredBots.map(\.id) == ["bot-1"])
        store.botsFilter = .running
        #expect(store.filteredBots.map(\.id) == ["bot-1"])
        store.botsFilter = .all
        #expect(store.filteredBots.count == 2)
    }

    @MainActor
    @Test func storeBotsActionsAndBiometricApprovalGating() async {
        let backend = SyntheticBotsBackend()
        let auth = StubBotAuthenticator()
        let suite = UserDefaults(suiteName: "bots.actions.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, authenticator: auth, defaults: suite)
        store.requireFaceIDForApprovals = true

        await store.refreshSnapshot(silent: true)
        await store.refreshBotsSnapshot(silent: true)

        // Approving a blocking approval triggers biometric verification
        auth.shouldApprove = false
        await store.resolveBotItem(botID: "bot-1", itemID: "item-1", decision: "Approve")
        #expect(auth.promptCount == 1)
        #expect(backend.resolvedDecisions.isEmpty)

        auth.shouldApprove = true
        await store.resolveBotItem(botID: "bot-1", itemID: "item-1", decision: "Approve")
        #expect(auth.promptCount == 2)
        #expect(backend.resolvedDecisions.count == 1)
        #expect(store.allPendingBotItems.isEmpty)

        // Create bot, patch, send message, worker diff, goals, memory, group
        await store.createBot(BotCreateDraft(name: "Gamma Bot", purpose: "QA", avatar: "otter", provider: .codex, allowedRepos: ["demo-repo"]))
        #expect(store.bots.contains(where: { $0.id == "bot-new" }))

        await store.toggleBotPause(id: "bot-2")
        #expect(store.bot(id: "bot-2")?.paused == false)

        await store.patchBot(id: "bot-1", patch: BotPatchDraft(permissionMode: "Accept edits"))
        #expect(store.bot(id: "bot-1")?.permissionMode == "Accept edits")

        await store.sendBotChatMessage(botID: "bot-1", chatID: "ch-1", text: "Check build")
        #expect(backend.sentChatMessages.count == 1)

        await store.loadBotWorkerDiff(botID: "bot-1", workerID: "wk-1")
        #expect(store.workerDiffsByID["wk-1"]?.count == 1)

        await store.changeBotGoal(botID: "bot-1", change: BotGoalChange(action: "settings", mode: "auto", limit: 6))
        #expect(store.goalBoard(for: "bot-1").mode == "auto")

        await store.addBotMemory(botID: "bot-1", fact: "Prefer pure Go")
        #expect(store.bot(id: "bot-1")?.memories.contains(where: { $0.fact == "Prefer pure Go" }) == true)

        await store.createBotGroup(name: "New Crew", memberBotIDs: ["bot-1", "bot-2"], routingMode: "bot-1")
        #expect(store.botGroups.contains(where: { $0.id == "grp-new" }))

        await store.sendBotGroupMessage(groupID: "grp-1", text: "@Alpha Bot status")
        #expect(backend.groupMessages.count == 1)
    }

    @MainActor
    @Test func storeHandlesUnsupportedBotsHostGracefully() async {
        let backend = SyntheticBotsBackend()
        backend.botsSupported = false
        let suite = UserDefaults(suiteName: "bots.unsup.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, defaults: suite)

        await store.refreshSnapshot(silent: true)
        await store.refreshBotsSnapshot(silent: true)
        #expect(!store.botsSupported)
        #expect(store.bots.isEmpty)
        #expect(store.approvals.count == 1) // Existing Inbox approvals unaffected
    }

    @Test func liveClientDecodesBotsSnapshotAndHandles404() async throws {
        let cfg = URLSessionConfiguration.ephemeral
        cfg.protocolClasses = [MockBotsURLProtocol.self]
        let session = URLSession(configuration: cfg)
        let creds = PairedHostCredentials(baseURL: "http://127.0.0.1:8420", token: "tok", deviceID: "dev1", hostName: "Synth")
        let client = try LiveCoveServeClient(credentials: creds, session: session)

        MockBotsURLProtocol.handler = { req in
            if req.url?.path == "/api/v1/bots/snapshot" {
                let json = """
                {
                  "bots": [{
                    "id": "b1", "name": "Whale", "slug": "whale", "avatar": "whale",
                    "provider": "claude", "permission_mode": "Ask for approval",
                    "allowed_repos": ["cove"],
                    "items": [{"id": "i1", "num": 3, "bot_id": "b1", "status": "needs_you", "kind": "approval", "title": "Ship it", "suggestions": ["Approve", "Deny"]}],
                    "chats": [{"id": "c1", "title": "Home", "origin": "Home", "messages": [{"id": "m1", "kind": "assistant", "text": "Hi", "streaming": true}]}]
                  }],
                  "groups": [{"id": "g1", "name": "Crew", "member_bot_ids": ["b1"], "reply_mode": "mention"}],
                  "goals": {"b1": {"mode": "auto", "limit": 6, "used": 1, "goals": [{"id": "gl1", "objective": "Stay green", "status": "active"}]}},
                  "active_runs": ["chat:b1:c1"],
                  "repos": ["cove"]
                }
                """
                return (200, Data(json.utf8))
            }
            if req.url?.path == "/api/v1/bots/b1/workers/w1/diff" {
                let json = """
                {"files":[{"Name":"a.go","Path":"pkg/a.go","ChangeKind":"M","OldContent":"old","NewContent":"new"}]}
                """
                return (200, Data(json.utf8))
            }
            return (404, Data("{\"error\":\"not found\"}".utf8))
        }

        let snap = try await client.fetchBotsSnapshot()
        #expect(snap.bots.count == 1)
        #expect(snap.bots[0].items.first?.isPendingNeedsYou == true)
        #expect(snap.bots[0].chats.first?.messages.first?.streaming == true)
        #expect(snap.goals["b1"]?.mode == "auto")
        #expect(snap.groups.count == 1)

        let diffs = try await client.fetchBotWorkerDiff(botID: "b1", workerID: "w1")
        #expect(diffs.count == 1)
        #expect(diffs[0].added == 1)
        #expect(diffs[0].deleted == 1)

        MockBotsURLProtocol.handler = { _ in (404, Data("{\"error\":\"not found\"}".utf8)) }
        await #expect(throws: CoveRemoteError.self) {
            _ = try await client.fetchBotsSnapshot()
        }
    }

    @Test func triggerResolutionAndBlockedSenderRulesMatchGoBackend() {
        let explicit = BotMessage(id: "m1", kind: "assistant", triggerKind: "automation", triggerLabel: "Morning digest", text: "All green")
        let r1 = explicit.resolvedTrigger()
        #expect(r1.kind == "automation")
        #expect(r1.label == "Morning digest")
        #expect(r1.body == "All green")

        let legacyAuto = BotMessage(id: "auto-1", kind: "assistant", text: "**[CI Watch]**\n\nBuild passed.")
        let r2 = legacyAuto.resolvedTrigger()
        #expect(r2.kind == "automation")
        #expect(r2.label == "CI Watch")
        #expect(r2.body == "Build passed.")

        let legacyLook = BotMessage(id: "look-1", kind: "assistant", text: "**[Look around]**\n\nNo new alerts.")
        let r3 = legacyLook.resolvedTrigger()
        #expect(r3.kind == "look_around")
        #expect(r3.label == "")
        #expect(r3.body == "No new alerts.")

        let blockedTg = BotMessage(id: "b1", kind: "blocked", senderID: "tg:42", text: "hi", connectorKind: "telegram")
        #expect(blockedTg.canApproveSender)
        let blockedZero = BotMessage(id: "b2", kind: "blocked", senderID: "tg:0", text: "hi", connectorKind: "telegram")
        #expect(!blockedZero.canApproveSender)
        let blockedWebhook = BotMessage(id: "b3", kind: "blocked", senderID: "hook-1", text: "hi", connectorKind: "webhook")
        #expect(!blockedWebhook.canApproveSender)

        let bot = BotModel(
            id: "bot-1",
            name: "Alpha",
            slug: "alpha",
            whoCanAsk: [BotAllowedUser(id: "42", name: "42", role: "Member", source: "Telegram", channel: "telegram")]
        )
        #expect(bot.isSenderAllowed(channel: "telegram", senderID: "tg:42"))
        #expect(!bot.isSenderAllowed(channel: "feishu", senderID: "ou_999"))
    }

    @Test func liveClientDecodesV040WireFieldsAndCallsNewEndpoints() async throws {
        let cfg = URLSessionConfiguration.ephemeral
        cfg.protocolClasses = [MockBotsURLProtocol.self]
        let session = URLSession(configuration: cfg)
        let creds = PairedHostCredentials(baseURL: "http://127.0.0.1:8420", token: "tok", deviceID: "dev1", hostName: "Synth")
        let client = try LiveCoveServeClient(credentials: creds, session: session)

        var seenPaths: [String] = []
        MockBotsURLProtocol.handler = { req in
            let path = "\(req.httpMethod ?? "GET") \(req.url?.path ?? "")"
            seenPaths.append(path)
            if path == "GET /api/v1/bots/snapshot" {
                let json = """
                {
                  "modes": {"b1::opencode": [{"ID": "plan", "Label": "Plan Mode", "Danger": false}]},
                  "connector_status": {"b1:telegram": "connection error"},
                  "bots": [{
                    "id": "b1", "name": "Whale", "slug": "whale", "provider": "opencode",
                    "automations": [{"id": "a1", "trigger": "Schedule", "title": "Ping", "schedule": "0 9 * * *", "silent_when_ok": true, "enabled": true}],
                    "chats": [{"id": "c1", "title": "Home", "messages": [
                      {"id": "m1", "kind": "assistant", "trigger_kind": "automation", "trigger_label": "Ping", "text": "Done", "tool_calls": [{"id": "tc1", "label": "Bash", "command": "exit 1", "done": true, "failed": true}]},
                      {"id": "m2", "kind": "offer_create_bot", "text": "Create helper", "create_bot_offer": {"name": "Helper", "purpose": "QA", "avatar": "owl"}}
                    ]}]
                  }],
                  "goals": {"b1": {"mode": "suggest", "limit": 6, "goals": [{"id": "g1", "objective": "Watch", "status": "active", "skill": "Check logs first"}]}},
                  "groups": []
                }
                """
                return (200, Data(json.utf8))
            }
            if path == "POST /api/v1/bots/b1/automations" {
                return (201, Data("""
                {"id":"a2","trigger":"Schedule","title":"Nightly","schedule":"0 0 * * *","silent_when_ok":true,"enabled":true}
                """.utf8))
            }
            return (200, Data("{\"ok\":true}".utf8))
        }

        let snap = try await client.fetchBotsSnapshot()
        #expect(snap.modes["b1::opencode"]?.first?.label == "Plan Mode")
        #expect(snap.connectorStatus["b1:telegram"] == "connection error")
        #expect(snap.bots[0].automations.first?.silentWhenOK == true)
        #expect(snap.bots[0].chats[0].messages[0].toolCalls.first?.failed == true)
        #expect(snap.bots[0].chats[0].messages[1].createBotOffer?.name == "Helper")
        #expect(snap.goals["b1"]?.goals.first?.skill == "Check logs first")

        try await client.allowBlockedBotSender(botID: "b1", messageID: "blk-1")
        try await client.addBotAllowedUser(botID: "b1", user: BotAllowedUser(id: "tg:9", name: "SynthUser", role: "Member", source: "Telegram", channel: "telegram"))
        try await client.keepOnlyBotOwner(botID: "b1")
        try await client.updateBotMemory(botID: "b1", memID: "mem-1", fact: "Updated fact")
        _ = try await client.addBotAutomation(botID: "b1", draft: BotAutomationDraft(title: "Nightly", prompt: "Check", schedule: "0 0 * * *", silentWhenOK: true))
        try await client.deleteBotAutomation(botID: "b1", autoID: "a2")

        #expect(seenPaths.contains("POST /api/v1/bots/b1/allow-blocked"))
        #expect(seenPaths.contains("POST /api/v1/bots/b1/allowed-users"))
        #expect(seenPaths.contains("POST /api/v1/bots/b1/keep-only-owner"))
        #expect(seenPaths.contains("PATCH /api/v1/bots/b1/memory/mem-1"))
        #expect(seenPaths.contains("POST /api/v1/bots/b1/automations"))
        #expect(seenPaths.contains("DELETE /api/v1/bots/b1/automations/a2"))
    }

    @Test func diffBuilderEmitsTruncationMarkerAndAccurateHunkHeader() {
        let en = CoveL10n(language: .en)
        let zh = CoveL10n(language: .zhHans)

        let exact = (1...400).map { "line \($0)" }.joined(separator: "\n")
        let exactDiff = BotDiffBuilder.buildDiffFile(
            name: "exact.swift",
            path: "exact.swift",
            changeKind: "M",
            oldContent: exact,
            newContent: exact,
            l10n: en
        )
        #expect(exactDiff.lines.count == 400)
        #expect(exactDiff.hunkHeader == "@@ -1,400 +1,400 @@")

        let large = (1...450).map { "line \($0)" }.joined(separator: "\n")
        let truncatedDiff = BotDiffBuilder.buildDiffFile(
            name: "large.swift",
            path: "large.swift",
            changeKind: "M",
            oldContent: large,
            newContent: large,
            l10n: en
        )
        #expect(truncatedDiff.lines.count == 401)
        #expect(truncatedDiff.lines.last?.text == en.tf("bots.diffTruncated", ["shown": "400", "total": "450"]))
        #expect(truncatedDiff.hunkHeader == "@@ -1,400 +1,400 @@")

        let truncatedZh = BotDiffBuilder.buildDiffFile(
            name: "large.swift",
            path: "large.swift",
            changeKind: "M",
            oldContent: large,
            newContent: large,
            l10n: zh
        )
        #expect(truncatedZh.lines.last?.text == zh.tf("bots.diffTruncated", ["shown": "400", "total": "450"]))
        #expect(truncatedZh.hunkHeader == "@@ -1,400 +1,400 @@")
    }

    @MainActor
    @Test func botLaneKeyPreventsDelimiterCollisions() {
        let k1 = BotLaneKey(botID: "a::b", laneID: "c")
        let k2 = BotLaneKey(botID: "a", laneID: "b::c")
        #expect(k1 != k2)

        let suite = UserDefaults(suiteName: "bots.keys.\(UUID().uuidString)")!
        let store = CoveStore(client: SyntheticBotsBackend(), defaults: suite)
        store.setBotChatDraft("first", botID: "a::b", chatID: "c")
        store.setBotChatDraft("second", botID: "a", chatID: "b::c")
        #expect(store.botChatDraft(botID: "a::b", chatID: "c") == "first")
        #expect(store.botChatDraft(botID: "a", chatID: "b::c") == "second")
    }

    @MainActor
    @Test func botDraftMergePreservesFailedDraftWhenUserTypedMore() async {
        let backend = SyntheticBotsBackend()
        backend.failSendBotChat = true
        backend.failSendBotGroup = true
        backend.failSendBotWorker = true
        let suite = UserDefaults(suiteName: "bots.merge.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, defaults: suite)
        await store.refreshBotsSnapshot(silent: true)

        store.setBotChatDraft("newer chat", botID: "bot-1", chatID: "ch-1")
        await store.sendBotChatMessage(botID: "bot-1", chatID: "ch-1", text: "  failed chat  ")
        #expect(store.botChatDraft(botID: "bot-1", chatID: "ch-1") == "failed chat\nnewer chat")

        store.setBotGroupDraft("newer group", groupID: "grp-1")
        await store.sendBotGroupMessage(groupID: "grp-1", text: "  failed group  ")
        #expect(store.botGroupDraft(groupID: "grp-1") == "failed group\nnewer group")

        store.setBotWorkerDraft("newer worker", botID: "bot-1", workerID: "wk-1")
        await store.sendBotWorkerMessage(botID: "bot-1", workerID: "wk-1", text: "  failed worker  ")
        #expect(store.botWorkerDraft(botID: "bot-1", workerID: "wk-1") == "failed worker\nnewer worker")
    }

    @MainActor
    @Test func botDraftsAreIsolatedAndSendFailuresRollBack() async {
        let backend = SyntheticBotsBackend()
        let suite = UserDefaults(suiteName: "bots.drafts.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, defaults: suite)
        await store.refreshBotsSnapshot(silent: true)

        store.setBotChatDraft("lane 1", botID: "bot-1", chatID: "ch-1")
        store.setBotChatDraft("lane 2", botID: "bot-1", chatID: "ch-2")
        store.setBotGroupDraft("group draft", groupID: "grp-1")
        store.setBotWorkerDraft("worker draft", botID: "bot-1", workerID: "wk-1")

        #expect(store.botChatDraft(botID: "bot-1", chatID: "ch-1") == "lane 1")
        #expect(store.botChatDraft(botID: "bot-1", chatID: "ch-2") == "lane 2")
        #expect(store.botGroupDraft(groupID: "grp-1") == "group draft")
        #expect(store.botWorkerDraft(botID: "bot-1", workerID: "wk-1") == "worker draft")

        backend.failSendBotChat = true
        backend.failSendBotGroup = true
        backend.failSendBotWorker = true
        let initialChatCount = store.bot(id: "bot-1")?.chats.first(where: { $0.id == "ch-1" })?.messages.count ?? 0
        let initialGroupCount = store.botGroup(id: "grp-1")?.messages.count ?? 0

        store.setBotChatDraft("", botID: "bot-1", chatID: "ch-1")
        await store.sendBotChatMessage(botID: "bot-1", chatID: "ch-1", text: "lost chat")
        #expect(store.botChatDraft(botID: "bot-1", chatID: "ch-1") == "lost chat")
        #expect((store.bot(id: "bot-1")?.chats.first(where: { $0.id == "ch-1" })?.messages.count ?? -1) == initialChatCount)
        #expect(store.toast != nil)

        store.setBotGroupDraft("", groupID: "grp-1")
        await store.sendBotGroupMessage(groupID: "grp-1", text: "lost group")
        #expect(store.botGroupDraft(groupID: "grp-1") == "lost group")
        #expect((store.botGroup(id: "grp-1")?.messages.count ?? -1) == initialGroupCount)

        store.setBotWorkerDraft("", botID: "bot-1", workerID: "wk-1")
        await store.sendBotWorkerMessage(botID: "bot-1", workerID: "wk-1", text: "lost worker")
        #expect(store.botWorkerDraft(botID: "bot-1", workerID: "wk-1") == "lost worker")
    }

    @MainActor
    @Test func resolveBotItemFailureExplicitlyRollsBackState() async {
        let backend = SyntheticBotsBackend()
        let auth = StubBotAuthenticator()
        let suite = UserDefaults(suiteName: "bots.rollback.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, authenticator: auth, defaults: suite)
        await store.refreshBotsSnapshot(silent: true)

        backend.failResolveBotItem = true
        backend.failFetchBotsSnapshot = true

        await store.resolveBotItem(botID: "bot-1", itemID: "item-1", decision: "Approve")
        let item = store.bot(id: "bot-1")?.items.first(where: { $0.id == "item-1" })
        #expect(item?.status == "needs_you")
        #expect(item?.resolved == "")
        #expect(store.toast != nil)
    }

    @MainActor
    @Test func botBiometricSkipOnlyAllowsExplicitSemanticDenials() async {
        let backend = SyntheticBotsBackend()
        let auth = StubBotAuthenticator()
        auth.shouldApprove = false
        let suite = UserDefaults(suiteName: "bots.bio.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, authenticator: auth, defaults: suite)
        store.requireFaceIDForApprovals = true
        await store.refreshBotsSnapshot(silent: true)

        // Localized strings, negated phrases, and unknown labels MUST fail safe and require biometrics.
        for label in ["拒绝", "取消", "暂缓", "Do not deny", "Custom action"] {
            let before = auth.promptCount
            await store.resolveBotItem(botID: "bot-1", itemID: "item-1", decision: label)
            #expect(auth.promptCount == before + 1, "expected biometric prompt for \(label)")
        }

        // Explicit semantic denial/cancel identifiers skip biometrics.
        for label in ["Deny", "denied", "reject", "rejected", "cancel", "cancelled", "canceled", "decline", "declined"] {
            await store.refreshBotsSnapshot(silent: true)
            let before = auth.promptCount
            await store.resolveBotItem(botID: "bot-1", itemID: "item-1", decision: label)
            #expect(auth.promptCount == before, "expected biometric skip for \(label)")
        }
    }

    private static func readRequestBody(_ request: URLRequest) -> [String: Any]? {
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

    @Test func liveClientUpdateBotAutomationSendsFullPatchPayloadAndDecodesFields() async throws {
        let cfg = URLSessionConfiguration.ephemeral
        cfg.protocolClasses = [MockBotsURLProtocol.self]
        let session = URLSession(configuration: cfg)
        let creds = PairedHostCredentials(baseURL: "http://127.0.0.1:8420", token: "tok", deviceID: "dev1", hostName: "Synth")
        let client = try LiveCoveServeClient(credentials: creds, session: session)

        var capturedBodies: [[String: Any]] = []
        var capturedMethods: [String] = []
        var capturedPaths: [String] = []

        MockBotsURLProtocol.handler = { req in
            capturedMethods.append(req.httpMethod ?? "")
            capturedPaths.append(req.url?.path ?? "")
            if let body = Self.readRequestBody(req) {
                capturedBodies.append(body)
            }
            let json = """
            {
              "id": "a1",
              "trigger": "Event",
              "title": "CI Watch",
              "prompt": "Report failures",
              "schedule": "github.ci_failed",
              "cron": "",
              "once": false,
              "run_at": "0001-01-01T00:00:00Z",
              "event_source": "github.ci_failed",
              "event_filter": "wenjlong/cove",
              "precheck": "gh run list",
              "silent_when_ok": false,
              "enabled": true
            }
            """
            return (200, Data(json.utf8))
        }

        let updated = try await client.updateBotAutomation(
            botID: "b1",
            autoID: "a1",
            draft: BotAutomationDraft(
                title: "CI Watch",
                prompt: "Report failures",
                trigger: "Event",
                schedule: "github.ci_failed",
                cronExpr: "",
                once: false,
                runAt: "",
                eventSource: "github.ci_failed",
                eventFilter: "wenjlong/cove",
                precheck: "gh run list",
                silentWhenOK: false
            )
        )

        #expect(capturedMethods.first == "PATCH")
        #expect(capturedPaths.first == "/api/v1/bots/b1/automations/a1")
        let sent = try #require(capturedBodies.first)
        #expect(sent["precheck"] as? String == "gh run list")
        #expect(sent["silent_when_ok"] as? Bool == false)
        #expect(sent["once"] as? Bool == false)
        #expect(sent["run_at"] as? String == "0001-01-01T00:00:00Z")
        #expect(sent["cron"] as? String == "")
        #expect(sent["event_source"] as? String == "github.ci_failed")
        #expect(sent["event_filter"] as? String == "wenjlong/cove")

        #expect(updated.id == "a1")
        #expect(updated.eventSource == "github.ci_failed")
        #expect(updated.eventFilter == "wenjlong/cove")
        #expect(updated.precheck == "gh run list")
        #expect(updated.silentWhenOK == false)
        #expect(updated.once == false)
        #expect(updated.runAt == "")
    }

    @Test func liveClientGoalAnswerAndConnectorMultiInstanceWireContracts() async throws {
        let cfg = URLSessionConfiguration.ephemeral
        cfg.protocolClasses = [MockBotsURLProtocol.self]
        let session = URLSession(configuration: cfg)
        let creds = PairedHostCredentials(baseURL: "http://127.0.0.1:8420", token: "tok", deviceID: "dev1", hostName: "Synth")
        let client = try LiveCoveServeClient(credentials: creds, session: session)

        var capturedRequests: [(method: String, path: String, query: String, body: [String: Any]?)] = []

        MockBotsURLProtocol.handler = { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            let query = req.url?.query ?? ""
            capturedRequests.append((method, path, query, Self.readRequestBody(req)))

            if method == "GET" && path == "/api/v1/bots/snapshot" {
                let json = """
                {
                  "connector_status": {
                    "b1:mcp:mcp_2": "auth expired",
                    "b1:mcp": "legacy status",
                    "b1:telegram": "connected"
                  },
                  "bots": [{
                    "id": "b1", "name": "Whale", "slug": "whale", "provider": "claude",
                    "connectors": [
                      {"id": "mcp_2", "kind": "mcp", "enabled": true, "target": "https://mcp.example/sse", "settings": {"name": "Custom Docs"}},
                      {"kind": "telegram", "enabled": true, "target": "@bot"}
                    ]
                  }],
                  "goals": {
                    "b1": {
                      "mode": "suggest",
                      "limit": 6,
                      "goals": [{"id": "g1", "objective": "Release v1", "status": "active", "ask": "Which branch?", "answer": "main"}]
                    }
                  },
                  "groups": []
                }
                """
                return (200, Data(json.utf8))
            }
            return (200, Data("{\"ok\":true}".utf8))
        }

        let snap = try await client.fetchBotsSnapshot()
        #expect(snap.goals["b1"]?.goals.first?.ask == "Which branch?")
        #expect(snap.goals["b1"]?.goals.first?.answer == "main")
        #expect(snap.bots[0].connectors.count == 2)
        #expect(snap.bots[0].connectors[0].connectorID == "mcp_2")
        #expect(snap.bots[0].connectors[0].id == "mcp_2")
        #expect(snap.bots[0].connectors[1].connectorID == "")

        try await client.changeBotGoal(
            botID: "b1",
            change: BotGoalChange(action: "answer", id: "g1", text: "Use main branch")
        )
        let conn = BotConnector(
            kind: "mcp",
            enabled: true,
            target: "https://mcp.example/sse",
            workspace: "team-1",
            settings: ["name": "Docs"],
            connectorID: "mcp_2"
        )
        try await client.configureBotConnector(botID: "b1", connector: conn, secret: "tok-123")
        try await client.removeBotConnector(botID: "b1", kind: "mcp", connectorID: "mcp_2")
        try await client.removeBotConnector(botID: "b1", kind: "telegram")

        let goalReq = try #require(capturedRequests.first(where: { $0.path == "/api/v1/bots/b1/goals" }))
        #expect(goalReq.method == "POST")
        #expect(goalReq.body?["action"] as? String == "answer")
        #expect(goalReq.body?["id"] as? String == "g1")
        #expect(goalReq.body?["text"] as? String == "Use main branch")

        let cfgReq = try #require(capturedRequests.first(where: { $0.method == "POST" && $0.path == "/api/v1/bots/b1/connectors" }))
        let cfgDict = try #require(cfgReq.body?["config"] as? [String: Any])
        #expect(cfgDict["id"] as? String == "mcp_2")
        #expect(cfgDict["kind"] as? String == "mcp")
        #expect(cfgDict["workspace"] as? String == "team-1")
        #expect((cfgDict["settings"] as? [String: String])?["name"] == "Docs")
        #expect(cfgReq.body?["secret"] as? String == "tok-123")

        let delScoped = try #require(capturedRequests.first(where: { $0.method == "DELETE" && $0.path == "/api/v1/bots/b1/connectors/mcp" }))
        #expect(delScoped.query == "id=mcp_2")

        let delLegacy = try #require(capturedRequests.first(where: { $0.method == "DELETE" && $0.path == "/api/v1/bots/b1/connectors/telegram" }))
        #expect(delLegacy.query.isEmpty)
    }

    @MainActor
    @Test func connectorStatusLookupPrefersInstanceIDAndFallsBackToKind() {
        let suite = UserDefaults(suiteName: "bots.connstatus.\(UUID().uuidString)")!
        let store = CoveStore(client: SyntheticBotsBackend(), defaults: suite)
        store.botConnectorStatus = [
            "b1:mcp_2": "auth expired",
            "b1:tg-main": "connected",
            "b1:telegram": "retrying",
            "b1:mcp": "legacy status",
            "b1:slack": "   "
        ]

        #expect(store.connectorStatusMessage(botID: "b1", kind: "mcp", connectorID: "mcp_2") == "auth expired")
        #expect(store.connectorStatusMessage(botID: "b1", kind: "mcp", connectorID: "mcp_missing") == "legacy status")
        #expect(store.connectorStatusMessage(botID: "b1", kind: "mcp") == "legacy status")
        #expect(store.connectorStatusMessage(botID: "b1", kind: "telegram", connectorID: "tg-main") == "connected")
        #expect(store.connectorStatusMessage(botID: "b1", kind: "telegram") == "retrying")
        #expect(store.connectorStatusMessage(botID: "b1", kind: "slack") == nil)
        #expect(store.connectorStatusMessage(botID: "b1", kind: "github") == nil)
    }
}
