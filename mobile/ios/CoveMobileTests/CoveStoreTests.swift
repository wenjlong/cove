import Foundation
import SwiftUI
import Testing
import UIKit
@testable import CoveMobile

/// Synthetic in-memory backend used exclusively in unit tests.
private struct SyntheticBackendClient: CoveBackendClient {
    var snapshot: WorkspaceSnapshot
    var rejectSend = false
    var failUpload = false
    var failApproval = false
    var unauthorizedSnapshot = false
    var quota: [HostQuotaEntry]? = nil

    init() {
        self.snapshot = Self.makeSnapshot()
    }

    func fetchHostQuota() async throws -> [HostQuotaEntry]? { quota }

    func fetchSnapshot(refreshDiffs: Bool) async throws -> WorkspaceSnapshot {
        if unauthorizedSnapshot { throw CoveRemoteError.unauthorized }
        return snapshot
    }

    func listDirectory(path: String) async throws -> HostDirListing {
        HostDirListing(
            currentPath: path.isEmpty ? "/synthetic/home" : path,
            parentPath: "/synthetic",
            isGitRepo: false,
            entries: [
                HostDirEntry(name: "demo-repo", path: "/synthetic/home/demo-repo", isGitRepo: true),
                HostDirEntry(name: "notes", path: "/synthetic/home/notes", isGitRepo: false)
            ]
        )
    }

    func registerRepo(path: String) async throws -> HostRepo {
        HostRepo(
            id: "repo-new",
            name: URL(fileURLWithPath: path).lastPathComponent,
            path: path,
            baseBranch: "main",
            branches: ["main"]
        )
    }

    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws {}

    func resolveApproval(id: String, decision: ApprovalDecision) async throws {
        if failApproval { throw CoveRemoteError.httpError(500, "Approval rejected") }
    }

    func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String {
        if failUpload { throw CoveRemoteError.httpError(503, "Synthetic failure") }
        if rejectSend { throw CoveRemoteError.httpError(409, "Question pending") }
        return "synthetic reply (\(mode.rawValue))"
    }

    func createThread(draft: NewTaskDraft) async throws -> AgentThread {
        let prompt = draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        return AgentThread(
            id: "th-new",
            title: prompt.isEmpty ? "新会话" : prompt,
            snippet: prompt.isEmpty ? "已就绪" : "starting",
            repoName: draft.repoName.isEmpty ? "快速对话" : draft.repoName,
            branch: draft.workspaceMode == .worktree ? "feat/new" : draft.baseBranch,
            baseBranch: draft.baseBranch,
            workspace: draft.workspaceMode.apiValue,
            provider: draft.provider,
            model: draft.provider.defaultModel,
            status: prompt.isEmpty ? .ready : .running,
            timeLabel: "刚刚",
            added: 0,
            deleted: 0,
            prNumber: nil,
            messages: prompt.isEmpty ? [] : [ChatTurn(role: .user, text: prompt)],
            diffs: []
        )
    }

    func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread {
        var th = snapshot.threads.first(where: { $0.id == threadID }) ?? snapshot.threads[0]
        th.modelID = modelID
        th.model = modelLabel
        th.effort = effort
        return th
    }

    func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws {}

    func fetchDevices() async throws -> [PairedDeviceInfo] {
        [
            PairedDeviceInfo(id: "dev-self", name: "Synthetic Phone", pairedAtText: "刚刚", lastSeenText: "刚刚", isCurrentDevice: true),
            PairedDeviceInfo(id: "dev-old", name: "Old Tablet", pairedAtText: "昨天", lastSeenText: "昨天", isCurrentDevice: false)
        ]
    }

    func revokeDevice(id: String) async throws {}

    func pairHost(qrPayload: String) async throws -> HostProfile {
        snapshot.host
    }

    static func makeSnapshot() -> WorkspaceSnapshot {
        let diff = DiffFile(
            id: "d1",
            name: "sample.go",
            path: "pkg/sample.go",
            changeKind: "M",
            added: 12,
            deleted: 3,
            hunkHeader: "@@ -1,3 +1,5 @@",
            lines: [
                DiffLine(kind: .addition, lineNumber: 1, text: "package sample")
            ]
        )
        return WorkspaceSnapshot(
            host: HostProfile(
                id: "host-test",
                name: "Test Host",
                tailscaleHost: "http://127.0.0.1:8420",
                latencyMs: 12,
                isOnline: true,
                sseConnected: true,
                version: "v0.5.0",
                latencyHistory: [12, 11, 12]
            ),
            repos: [
                HostRepo(id: "r1", name: "sample-repo", path: "/synthetic/sample-repo", baseBranch: "main", branches: ["main"])
            ],
            agents: [
                HostAgent(
                    id: "claude",
                    provider: .claude,
                    name: "Claude",
                    label: "Claude",
                    enabled: true,
                    installed: true,
                    defaultModel: "Claude Code",
                    models: [
                        HostModelOption(id: "", label: "Default (CLI)"),
                        HostModelOption(id: "claude-opus-4-6", label: "Claude Opus 4.6", defaultEffort: "high", efforts: ["low", "medium", "high", "max"])
                    ]
                ),
                HostAgent(id: "codex", provider: .codex, name: "Codex", label: "Codex", enabled: true, installed: true, defaultModel: "Codex"),
                HostAgent(id: "opencode", provider: .opencode, name: "OpenCode", label: "OpenCode", enabled: true, installed: false, defaultModel: "OpenCode"),
                HostAgent(id: "hermes", provider: .hermes, name: "Hermes", label: "Hermes", enabled: false, installed: false, defaultModel: "Hermes")
            ],
            threads: [
                AgentThread(
                    id: "t1",
                    title: "Fix concurrency bug",
                    snippet: "waiting approval",
                    repoName: "sample-repo",
                    branch: "fix/race",
                    baseBranch: "main",
                    provider: .claude,
                    model: "Claude Code",
                    status: .waiting,
                    timeLabel: "刚刚",
                    added: 12,
                    deleted: 3,
                    prNumber: nil,
                    messages: [
                        ChatTurn(id: "m1", role: .user, text: "Fix race"),
                        ChatTurn(id: "m2", role: .assistant, text: "Patch ready")
                    ],
                    diffs: [diff]
                ),
                AgentThread(
                    id: "t2",
                    title: "Add endpoint",
                    snippet: "running tests",
                    repoName: "sample-repo",
                    branch: "feat/api",
                    baseBranch: "main",
                    provider: .codex,
                    model: "Codex",
                    status: .running,
                    timeLabel: "2m 前",
                    added: 5,
                    deleted: 0,
                    prNumber: nil,
                    messages: [],
                    diffs: []
                ),
                AgentThread(
                    id: "t3",
                    title: "Refactor parser",
                    snippet: "done",
                    repoName: "sample-repo",
                    branch: "chore/parser",
                    baseBranch: "main",
                    provider: .opencode,
                    model: "OpenCode",
                    status: .ready,
                    timeLabel: "1h 前",
                    added: 0,
                    deleted: 0,
                    prNumber: nil,
                    messages: [],
                    diffs: []
                )
            ],
            approvals: [
                ApprovalGate(
                    id: "appr-1",
                    threadID: "t1",
                    repoName: "sample-repo",
                    branch: "fix/race",
                    worktreeRelativePath: ".worktree/fix-race",
                    provider: .claude,
                    toolName: "PreToolUse",
                    command: "git push origin fix/race",
                    timestampText: "刚刚",
                    decision: nil
                )
            ]
        )
    }
}

private struct PassBiometricAuth: CoveBiometricAuthenticator {
    func authenticate(reason: String) async -> Bool { true }
}

@MainActor
struct CoveStoreTests {
    @Test func replaceOnlyPreviousPairingOnSameHost() async throws {
        let backend = SyntheticBackendClient()
        let current = PairedHostCredentials(baseURL: "https://host.test", token: "new", deviceID: "dev-self", hostName: "test")
        var old = current
        old.deviceID = "dev-old"
        old.baseURL = "https://other.test"
        let unrelated = try await backend.devicesAfterPairing(current, previous: old)
        #expect(unrelated.count == 2)
        old.baseURL = current.baseURL
        let devices = try await backend.devicesAfterPairing(current, previous: old)
        #expect(devices.map(\.id) == ["dev-self"])
        let unchanged = try await backend.devicesAfterPairing(current, previous: current)
        #expect(unchanged.count == 2)
    }

    @Test func pairingIdentitySurvivesVendorChanges() {
        let original = CoveKeychainStore.pairingID(stored: nil, vendor: "vendor-a")
        #expect(original == "vendor-a")
        #expect(CoveKeychainStore.pairingID(stored: original, vendor: "vendor-b") == original)
        let fallback = CoveKeychainStore.pairingID(stored: nil, vendor: nil)
        #expect(!fallback.isEmpty)
        #expect(CoveKeychainStore.pairingID(stored: fallback, vendor: "vendor-a") == fallback)
    }

    private func makeLoadedStore() async -> CoveStore {
        let suite = UserDefaults(suiteName: "cove.test.\(UUID().uuidString)")!
        let store = CoveStore(client: SyntheticBackendClient(), authenticator: PassBiometricAuth(), defaults: suite)
        await store.refreshSnapshot(silent: true)
        return store
    }

    @Test func usageContextAndMentionFormatting() {
        let l10n = CoveL10n(language: .en)
        let usage = MessageUsage(
            thinkingTokens: 500,
            totalTokens: 10000,
            contextUsed: 10000,
            contextWindow: 200000,
            costUsd: 0.02
        )
        let summary = coveFormatUsageSummary(usage, l10n: l10n)
        #expect(summary.contains("10.0k tokens"))
        #expect(summary.contains("500 reasoning tokens"))
        #expect(summary.contains("10.0k/200.0k (5%)"))
        #expect(summary.contains("$0.02"))
        #expect(coveFormatUsageSummary(nil, l10n: l10n).isEmpty)
        #expect(coveFormatContextUsage(used: 10000, window: 200000, l10n: l10n) == "Context 10.0k/200.0k (5%)")

        let commands = [
            SlashCommand(name: "review", builtin: "review"),
            SlashCommand(name: "skill:release", description: "Prepare release", trigger: "@"),
        ]
        #expect(SlashCommand.matching(for: "please @rel", in: commands).map(\.cleanName) == ["skill:release"])
        #expect(SlashCommand.matching(for: "please @release now", in: commands).isEmpty)
        #expect(SlashCommand.matching(for: "/", in: commands).map(\.cleanName) == ["review"])
        let query = composerCommandQuery(for: "please @rel")
        #expect(query?.trigger == "@")
        #expect(query?.query == "rel")
        #expect(query?.start == 7)
        #expect(composerCommandQuery(for: "email@example.com") == nil)
        #expect(coveSlashCommandDescription(commands[0], l10n: l10n) == "Review changes in the current branch")

        let fallbackThread = AgentThread(
            id: "t",
            title: "t",
            snippet: "",
            repoName: "",
            branch: "main",
            baseBranch: "main",
            provider: .claude,
            model: "Claude",
            status: .ready,
            timeLabel: "",
            added: 0,
            deleted: 0,
            messages: [
                ChatTurn(
                    id: "a1",
                    role: .assistant,
                    text: "done",
                    usage: MessageUsage(contextUsed: 5000, contextWindow: 100000)
                )
            ],
            diffs: []
        )
        #expect(fallbackThread.contextUsage?.used == 5000)
        #expect(fallbackThread.contextUsage?.window == 100000)
    }

    @Test func hostQuotaRefreshHidesUnsupportedHosts() async {
        var backend = SyntheticBackendClient()
        backend.quota = [HostQuotaEntry(provider: "codex", label: "Codex CLI", status: "ok", summary: "Pro · 22%", usedPercent: 22, resetText: "14:00")]
        let suite = UserDefaults(suiteName: "cove.test.\(UUID().uuidString)")!
        let store = CoveStore(client: backend, authenticator: PassBiometricAuth(), defaults: suite)
        await store.refreshSnapshot(silent: true)
        await store.refreshHostQuota()
        #expect(store.hostQuotaSupported)
        #expect(store.hostQuota.first?.summary == "Pro · 22%")
        #expect(!store.hostQuotaLoading)

        var unsupported = SyntheticBackendClient()
        unsupported.quota = nil
        let store2 = CoveStore(client: unsupported, authenticator: PassBiometricAuth(), defaults: UserDefaults(suiteName: "cove.test.\(UUID().uuidString)")!)
        await store2.refreshSnapshot(silent: true)
        await store2.refreshHostQuota()
        #expect(!store2.hostQuotaSupported)
        #expect(store2.hostQuota.isEmpty)
    }

    @Test func prGitActionsRequireLiveModeAndHostSupport() async {
        let store = await makeLoadedStore()
        #expect(store.supportsPRGitActions)
        store.host?.capabilities = ["files"]
        #expect(!store.supportsPRGitActions)
        store.host?.capabilities = ["pr"]
        #expect(store.supportsPRGitActions)
        store.isLiveMode = false
        #expect(!store.supportsPRGitActions)
    }

    @Test func backendProtocolDefaultsRejectUnsupportedPRAndGitCalls() async {
        let backend = SyntheticBackendClient()
        let calls: [(String, () async throws -> Void)] = [
            ("fetchThreadPR", { _ = try await backend.fetchThreadPR(threadID: "t1") }),
            ("refreshThreadPR", { _ = try await backend.refreshThreadPR(threadID: "t1") }),
            ("fetchPRRunLogs", { _ = try await backend.fetchPRRunLogs(threadID: "t1", runID: "r1") }),
            ("rerunPRRun", { _ = try await backend.rerunPRRun(threadID: "t1", runID: "r1") }),
            ("commitThreadChanges", { _ = try await backend.commitThreadChanges(threadID: "t1", message: "fix") }),
            ("createThreadPR", { _ = try await backend.createThreadPR(threadID: "t1", title: "Fix", body: "Body") })
        ]
        for (name, call) in calls {
            do {
                try await call()
                Issue.record("expected \(name) default to throw")
            } catch let error as CoveRemoteError {
                guard case .httpError(let code, _) = error else {
                    Issue.record("unexpected \(name) error: \(error)")
                    continue
                }
                #expect(code == 501)
            } catch {
                Issue.record("unexpected \(name) error: \(error)")
            }
        }
    }

    @Test func unpairedStoreStartsCleanWithoutMockData() {
        let store = CoveStore()
        #expect(!store.isLiveMode)
        #expect(store.host == nil)
        #expect(store.threads.isEmpty)
        #expect(store.repos.isEmpty)
        #expect(store.approvals.isEmpty)
    }

    @Test func snapshotHydratesThreadsApprovalsReposAndEnabledAgents() async {
        let store = await makeLoadedStore()
        #expect(store.pendingApprovals.count == 1)
        #expect(store.runningThreadCount == 2)
        #expect(store.readyThreadCount == 1)
        #expect(store.repos.count == 1)
        #expect(store.enabledAgents.map(\.provider) == [.claude, .codex, .opencode])
    }

    @Test func approvingGateUnblocksThreadAndSupportsUndo() async {
        let store = await makeLoadedStore()
        let gateID = store.pendingApprovals[0].id

        store.resolveApproval(id: gateID, decision: .approved)
        #expect(store.pendingApprovals.isEmpty)
        #expect(store.thread(id: "t1")?.status == .running)

        store.undoApproval(id: gateID)
        #expect(store.pendingApprovals.count == 1)
        #expect(store.thread(id: "t1")?.status == .waiting)
    }

    @Test func denyingGatePausesThreadToReady() async {
        let store = await makeLoadedStore()
        let gateID = store.pendingApprovals[0].id

        store.resolveApproval(id: gateID, decision: .denied)
        #expect(store.pendingApprovals.isEmpty)
        #expect(store.thread(id: "t1")?.status == .ready)
    }

    @Test func inboxFilterNarrowsVisibleSections() async {
        let store = await makeLoadedStore()

        store.inboxFilter = .active
        #expect(store.filteredActiveThreads.count == 2)
        #expect(store.filteredReadyThreads.isEmpty)

        store.inboxFilter = .ready
        #expect(store.filteredActiveThreads.isEmpty)
        #expect(store.filteredReadyThreads.count == 1)
    }

    @Test func quoteFileInChatSwitchesTabAndAddsDeduplicatedChip() async {
        let store = await makeLoadedStore()
        let thread = store.thread(id: "t1")!
        let file = thread.diffs[0]
        store.detailTab = .diff

        store.quoteFileInChat(threadID: thread.id, file: file)
        store.quoteFileInChat(threadID: thread.id, file: file)

        #expect(store.detailTab == .chat)
        #expect(store.composerChips(for: thread.id).count == 1)
        #expect(store.composerChips(for: thread.id)[0].label == file.path)
        #expect(store.composerChips(for: thread.id)[0].kind == .file)

        store.removeChip(id: store.composerChips(for: thread.id)[0].id, for: thread.id)
        #expect(store.composerChips(for: thread.id).isEmpty)
    }

    @Test func sendComposerMessageAppendsUserAndAssistantTurnsAndClearsDraft() async {
        let store = await makeLoadedStore()
        let beforeCount = store.thread(id: "t1")!.messages.count
        #expect(store.permissionMode == .host)
        store.addChip(label: "pkg/sample.go", kind: .file, for: "t1")
        store.setComposerText("Add timeout option", for: "t1")

        await store.sendComposerMessage(threadID: "t1")

        let updated = store.thread(id: "t1")!
        #expect(updated.messages.count == beforeCount + 2)
        #expect(updated.messages[beforeCount].role == .user)
        #expect(updated.messages[beforeCount].attachedSummary == "@pkg/sample.go")
        #expect(updated.messages[beforeCount + 1].role == .assistant)
        #expect(updated.messages[beforeCount + 1].text == "synthetic reply (host)")
        #expect(store.composerText(for: "t1").isEmpty)
        #expect(store.composerChips(for: "t1").isEmpty)
    }

    @Test func asyncQuestionAllowsFollowUps() throws {
        let raw = #"{"id":"mock-async","async":true,"can_cancel":true,"items":[]}"#
        let question = try JSONDecoder().decode(AgentQuestionnaire.self, from: Data(raw.utf8))
        var thread = try #require(SyntheticBackendClient().snapshot.threads.first)
        thread.messages.append(ChatTurn(role: .assistant, text: "", isStreaming: true, questions: [question]))
        #expect(!thread.hasPendingQuestion)
    }

    @Test func liveQuestionKeepsComposerDraft() async throws {
        var backend = SyntheticBackendClient()
        let raw = #"{"id":"mock-q","can_cancel":true,"items":[{"prompt":"Which color?","multi_select":false,"has_other":false,"required":true}]}"#
        let questionnaire = try JSONDecoder().decode(AgentQuestionnaire.self, from: Data(raw.utf8))
        let index = try #require(backend.snapshot.threads.firstIndex { $0.id == "t1" })
        backend.snapshot.threads[index].messages.append(ChatTurn(role: .assistant, text: "", isStreaming: true, questions: [questionnaire]))
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        store.setComposerText("Keep this draft", for: "t1")
        await store.sendComposerMessage(threadID: "t1")
        #expect(store.composerText(for: "t1") == "Keep this draft")
        #expect(store.thread(id: "t1")?.messages.last?.questions == [questionnaire])
    }

    @Test func questionConflictRestoresDraftAndRemovesUnsentTurn() async throws {
        var backend = SyntheticBackendClient()
        backend.rejectSend = true
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        store.openThread(id: "t1")
        let thread = try #require(store.thread(id: "t1"))
        let file = try #require(thread.diffs.first)
        store.quoteFileInChat(threadID: thread.id, file: file)
        let chips = store.composerChips
        store.composerText = "  Keep this draft  "
        await store.sendComposerMessage(threadID: thread.id)

        #expect(store.composerText == "  Keep this draft  ")
        #expect(store.composerChips == chips)
        #expect(store.thread(id: thread.id)?.messages == thread.messages)
    }

    @Test func failedAttachmentOnlySendRestoresDraft() async throws {
        var backend = SyntheticBackendClient()
        backend.failUpload = true
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        store.openThread(id: "t1")
        store.addAttachment(threadID: "t1", name: "trace.log", data: Data([1]), isImage: false)
        let original = store.thread(id: "t1")?.messages
        await store.sendComposerMessage(threadID: "t1")
        #expect(store.composerChips(for: "t1").first?.attachmentData == Data([1]))
        #expect(store.thread(id: "t1")?.messages == original)
        #expect(store.toast != nil)
    }

    @Test func createNewTaskWithDirectoryAndQuickMode() async {
        let store = await makeLoadedStore()
        let initialCount = store.threads.count

        await store.createNewTask(NewTaskDraft(
            repoName: "demo-repo",
            repoPath: "/synthetic/home/demo-repo",
            workspaceMode: .worktree,
            baseBranch: "main",
            provider: .hermes,
            prompt: "Add health endpoint"
        ))

        #expect(store.threads.count == initialCount + 1)
        #expect(store.threads[0].status == .running)
        #expect(store.threads[0].provider == .hermes)
        #expect(store.navigationPath == [store.threads[0].id])
    }

    @Test func listDirectoryAndDisconnectHostWorkCleanly() async throws {
        let store = await makeLoadedStore()
        let listing = try await store.listDirectory(path: "/synthetic/home")
        #expect(listing.entries.count == 2)
        #expect(listing.entries[0].isGitRepo)

        store.disconnectHost()
        #expect(!store.isLiveMode)
        #expect(store.host == nil)
        #expect(store.threads.isEmpty)
        #expect(store.repos.isEmpty)
    }

    @Test func deepLinksAndProviderMapping() async {
        let store = await makeLoadedStore()

        store.handleDeepLink(URL(string: "cove://thread/t1?tab=diff")!)
        #expect(store.navigationPath == ["t1"])
        #expect(store.detailTab == .diff)

        store.handleDeepLink(URL(string: "cove://tab/host")!)
        #expect(store.navigationPath.isEmpty)
        #expect(store.activeTab == .host)

        store.handleDeepLink(URL(string: "cove://tab/bots")!)
        #expect(store.navigationPath.isEmpty)
        #expect(store.activeTab == .bots)

        #expect(AgentProvider.from(apiID: "claude") == .claude)
        #expect(AgentProvider.from(apiID: "codex") == .codex)
        #expect(AgentProvider.from(apiID: "agy") == .antigravity)
        #expect(AgentProvider.from(apiID: "opencode") == .opencode)
        #expect(AgentProvider.from(apiID: "hermes") == .hermes)
        #expect(AgentProvider.from(apiID: "mimocode").id == "mimocode")
        #expect(AgentProvider.from(apiID: "omp").id == "ohmypi")
        #expect(AgentProvider.from(apiID: "ohmypi").id == "ohmypi")
        #expect(AgentProvider.from(apiID: "cursor-agent").id == "cursor")
        #expect(AgentProvider.from(apiID: "GitHub Copilot CLI").id == "copilot")
        #expect(AgentProvider.from(apiID: "Qwen Code").id == "qwen")
        #expect(AgentProvider.from(apiID: "kiro-cli").id == "kiro")
        #expect(AgentProvider.from(apiID: "Cline").id == "cline")
        #expect(AgentProvider.from(apiID: "codebuddy").id == "codebuddy")
    }

    @Test func liveClientNormalizesLANAddressesAndParsesPairingURI() {
        #expect(LiveCoveServeClient.normalizeBaseURL("192.168.1.25:8420/")?.absoluteString == "http://192.168.1.25:8420")
        #expect(LiveCoveServeClient.normalizeBaseURL("https://mac.local:8420")?.absoluteString == "https://mac.local:8420")
        #expect(LiveCoveServeClient.normalizeBaseURL("") == nil)

        let parsed = LiveCoveServeClient.parsePairingURI("cove://pair?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34")
        #expect(parsed?.baseURL == "http://192.168.1.25:8420")
        #expect(parsed?.code == "AB12CD34")

        let slashPath = LiveCoveServeClient.parsePairingURI("COVE://PAIR/?host=https%3A%2F%2Fmac.local%3A8420&code=%20XYZ9%20")
        #expect(slashPath?.baseURL == "https://mac.local:8420")
        #expect(slashPath?.code == "XYZ9")

        #expect(LiveCoveServeClient.parsePairingURI("https://example.com") == nil)
        #expect(LiveCoveServeClient.parsePairingURI("cove://pair/extra?host=http://192.168.1.25:8420&code=AB12CD34") == nil)
        #expect(LiveCoveServeClient.parsePairingURI("cove://pair?host=ftp://192.168.1.25:8420&code=AB12CD34") == nil)
        #expect(LiveCoveServeClient.parsePairingURI("cove://pair?host=http://&code=AB12CD34") == nil)
        #expect(LiveCoveServeClient.parsePairingURI("cove://pair?host=192.168.1.25:8420&code=AB12CD34") == nil)
        #expect(LiveCoveServeClient.parsePairingURI("cove://pair?host=http://192.168.1.25:8420&code=%20%20") == nil)
    }

    @Test func liveClientDecodesSnapshotWithBranchlessWorkspace() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [SnapshotFixtureProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try LiveCoveServeClient(
            credentials: PairedHostCredentials(baseURL: "https://mock-host.invalid", token: "mock-token", deviceID: "mock-device", hostName: "Mock host"),
            session: session
        )

        let snapshot = try await client.fetchSnapshot()
        #expect(snapshot.host.isOnline)
        #expect(snapshot.repos.map(\.id) == ["notes", "drafts", "project"])
        #expect(snapshot.repos.map(\.baseBranch) == ["main", "main", "develop"])
    }

    @Test func sseByteParserEmitsFramesAcrossBlankLineDelimiters() {
        let stream =
            ": ping\n\n" +
            "id: 7\nevent: message.delta\ndata: {\"thread_id\":\"t1\"}\n\n" +
            "id: 8\r\nevent: thread.finished\r\ndata: {\"thread_id\":\"t1\",\"text\":\"完成\"}\r\n\r\n"

        var parser = CoveSSEParser()
        var frames: [CoveSSEFrame] = []
        for b in stream.utf8 {
            if let f = parser.feed(b) {
                frames.append(f)
            }
        }

        #expect(frames.count == 2)
        #expect(frames[0].seq == 7)
        #expect(frames[0].event == "message.delta")
        #expect(String(data: frames[0].data, encoding: .utf8) == "{\"thread_id\":\"t1\"}")
        #expect(frames[1].seq == 8)
        #expect(frames[1].event == "thread.finished")
        #expect(String(data: frames[1].data, encoding: .utf8) == "{\"thread_id\":\"t1\",\"text\":\"完成\"}")
    }

    @Test func connectionStateUnifiesOnlineAndSSEStatus() async {
        let unpaired = CoveStore()
        #expect(unpaired.connectionState == .disconnected)

        let store = await makeLoadedStore()
        #expect(store.connectionState == .live)

        store.host?.sseConnected = false
        #expect(store.connectionState == .reconnecting)

        store.host?.isOnline = false
        #expect(store.connectionState == .offline)

        store.host?.isOnline = true
        store.host?.sseConnected = true
        #expect(store.connectionState == .live)
    }

    @Test func switchModelCreateEmptyThreadAndDeleteThread() async {
        let store = await makeLoadedStore()
        #expect(store.models(for: .claude).count == 2)

        await store.updateThreadModel(threadID: "t1", modelID: "claude-opus-4-6", modelLabel: "Claude Opus 4.6", effort: "max")
        #expect(store.thread(id: "t1")?.modelID == "claude-opus-4-6")
        #expect(store.thread(id: "t1")?.model == "Claude Opus 4.6")
        #expect(store.thread(id: "t1")?.effort == "max")

        // Creating a task with empty prompt creates a ready blank session.
        await store.createNewTask(NewTaskDraft(repoName: "sample-repo", repoPath: "/synthetic/sample-repo", workspaceMode: .worktree, provider: .claude, prompt: ""))
        #expect(store.threads[0].status == .ready)
        #expect(store.threads[0].messages.isEmpty)

        // Deleting a thread removes it and clears navigationPath if open.
        let newID = store.threads[0].id
        #expect(store.navigationPath == [newID])
        await store.deleteThread(threadID: newID, removeWorktree: false)
        #expect(store.thread(id: newID) == nil)
        #expect(store.navigationPath.isEmpty)
    }

    @Test func l10nCatalogsHaveFullParityAcrossAllEightLocales() throws {
        let base = CoveL10n.loadCatalog(for: .en)
        #expect(!base.isEmpty)

        let placeholderRegex = try NSRegularExpression(pattern: #"\{[A-Za-z0-9_]+\}"#)
        func placeholders(in text: String) -> Set<String> {
            let range = NSRange(text.startIndex..., in: text)
            let matches = placeholderRegex.matches(in: text, range: range)
            return Set(matches.compactMap { match in
                Range(match.range, in: text).map { String(text[$0]) }
            })
        }

        for lang in AppLanguage.bundledLocales {
            let catalog = CoveL10n.loadCatalog(for: lang)
            #expect(Set(catalog.keys) == Set(base.keys), "key mismatch for \(lang.rawValue)")
            for (key, baseValue) in base {
                let localizedValue = try #require(catalog[key], "missing key \(key) in \(lang.rawValue)")
                #expect(
                    placeholders(in: localizedValue) == placeholders(in: baseValue),
                    "placeholder mismatch for \(lang.rawValue).\(key): \(localizedValue) vs \(baseValue)"
                )
            }
        }

        #expect(CoveL10n.resolveLocale(override: .system, preferredLanguages: ["zh-Hans-CN"]) == .zhHans)
        #expect(CoveL10n.resolveLocale(override: .system, preferredLanguages: ["zh-TW"]) == .zhHant)
        #expect(CoveL10n.resolveLocale(override: .system, preferredLanguages: ["ja-JP"]) == .ja)
        #expect(CoveL10n.resolveLocale(override: .system, preferredLanguages: ["ko-KR"]) == .ko)
        #expect(CoveL10n.resolveLocale(override: .system, preferredLanguages: ["pt-BR"]) == .en)
        #expect(CoveL10n(language: .en).t("tab.inbox") == "Inbox")
        #expect(CoveL10n(language: .zhHans).t("tab.inbox") == "收件箱")
        #expect(CoveL10n(language: .ja).t("tab.inbox") == "受信トレイ")
    }

    @Test func relativeTimeFormatterUsesLocalizedCatalog() {
        let now = Date(timeIntervalSince1970: 1_700_000_000)
        let iso = ISO8601DateFormatter()
        let en = CoveL10n(language: .en)
        let zh = CoveL10n(language: .zhHans)
        let ja = CoveL10n(language: .ja)

        let secsAgo = iso.string(from: now.addingTimeInterval(-10))
        let minsAgo = iso.string(from: now.addingTimeInterval(-5 * 60))
        let hoursAgo = iso.string(from: now.addingTimeInterval(-3 * 3600))
        let yesterday = iso.string(from: now.addingTimeInterval(-30 * 3600))
        let daysAgo = iso.string(from: now.addingTimeInterval(-4 * 86_400))

        #expect(RelativeTimeFormatter.format(isoString: secsAgo, l10n: en, now: now) == "just now")
        #expect(RelativeTimeFormatter.format(isoString: secsAgo, l10n: zh, now: now) == "刚刚")
        #expect(RelativeTimeFormatter.format(isoString: minsAgo, l10n: en, now: now) == "5m ago")
        #expect(RelativeTimeFormatter.format(isoString: hoursAgo, l10n: zh, now: now) == "3h 前")
        #expect(RelativeTimeFormatter.format(isoString: yesterday, l10n: en, now: now) == "Yesterday")
        #expect(RelativeTimeFormatter.format(isoString: yesterday, l10n: ja, now: now) == ja.t("common.yesterday"))
        #expect(RelativeTimeFormatter.format(isoString: daysAgo, l10n: en, now: now) == "4d ago")
        #expect(RelativeTimeFormatter.format(isoString: daysAgo, l10n: zh, now: now) == "4天前")
        #expect(RelativeTimeFormatter.format(isoString: nil, l10n: en, now: now).isEmpty)
        #expect(RelativeTimeFormatter.format(isoString: "invalid", l10n: en, now: now).isEmpty)
    }

    @Test func remoteErrorLocalizesAcrossLocales() {
        let en = CoveL10n(language: .en)
        let zh = CoveL10n(language: .zhHans)

        #expect(CoveRemoteError.invalidURL.localizedDescription(using: en) == en.t("errors.invalidURL"))
        #expect(CoveRemoteError.invalidPairingInput.localizedDescription(using: en) == en.t("errors.invalidPairingInput"))
        #expect(CoveRemoteError.notConnected.localizedDescription(using: en) == en.t("errors.notConnected"))
        #expect(CoveRemoteError.unauthorized.localizedDescription(using: zh) == zh.t("errors.unauthorized"))
        #expect(CoveRemoteError.botsUnsupported.localizedDescription(using: en) == en.t("bots.unsupportedTitle"))
        #expect(
            CoveRemoteError.httpError(502, "bad gateway").localizedDescription(using: en)
                == "Host returned error (502): bad gateway"
        )
        #expect(
            CoveRemoteError.httpError(502, "bad gateway").localizedDescription(using: zh)
                == "宿主机返回错误 (502)：bad gateway"
        )
        #expect(
            CoveRemoteError.worktreeIgnored(2, "2 ignored paths").localizedDescription(using: en)
                == "2 ignored paths"
        )
    }

    @Test func syntaxHighlighterCachesRegexAndColorsTokens() {
        let pal = CovePalette(isDark: true)
        let sample = #"func greet() -> Int { let url = "http://example.test"; return 42 } // note"#

        let first = CoveSyntaxHighlighter.highlight(sample, language: "swift", palette: pal)
        let second = CoveSyntaxHighlighter.highlight(sample, language: "swift", palette: pal)
        #expect(first == second)

        func color(of substring: String, in attr: AttributedString) -> Color? {
            guard let range = attr.range(of: substring) else { return nil }
            return attr[range].foregroundColor
        }

        let line = CoveSyntaxHighlighter.highlightLine(sample, language: "swift", palette: pal)
        #expect(color(of: "func", in: line) == pal.syntaxKeyword)
        #expect(color(of: "return", in: line) == pal.syntaxKeyword)
        #expect(color(of: "\"http://example.test\"", in: line) == pal.syntaxString)
        #expect(color(of: "42", in: line) == pal.syntaxNumber)
        #expect(color(of: "// note", in: line) == pal.syntaxComment)
    }

    @Test func composerUsesThreadModes() throws {
        let suite = "cove.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = CoveStore(defaults: defaults)
        var thread = try #require(SyntheticBackendClient().snapshot.threads.first)
        thread.provider = .opencode
        let mode = PermissionMode(nativeID: "opencode:yolo", label: "Sample")
        thread.permissions = [mode]
        store.selectComposerPermission(mode, for: thread)
        #expect(store.composerPermission(for: thread) == mode)
        thread.permissions = [.planOnly]
        #expect(store.composerPermission(for: thread) == .host)
        #expect(store.permissionSelection(for: .opencode) == .host)
    }

    @Test func newTaskRestoresSelectionsAndFallsBackWhenUnavailable() throws {
        let suiteName = "cove.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let first = HostRepo(id: "r1", name: "first", path: "/synthetic/first", baseBranch: "main", branches: [])
        let recent = HostRepo(id: "r2", name: "recent", path: "/synthetic/recent", baseBranch: "develop", branches: [])
        let original = CoveStore(defaults: defaults)
        original.rememberTaskRepo(recent.path)
        original.rememberTaskAgent(.codex)
        let readOnly = PermissionMode(nativeID: "read-only", label: "Read only")
        original.rememberPermission(readOnly, for: .codex)

        let reopened = CoveStore(defaults: defaults)
        reopened.repos = [first, recent]
        reopened.agents = [HostAgent(id: "codex", provider: .codex, name: "Codex", label: "Codex", enabled: true, installed: true, defaultModel: "", permissions: [readOnly])]
        let draft = reopened.newTaskDraft()
        #expect(draft.repoPath == recent.path)
        #expect(draft.repoName == recent.name)
        #expect(draft.baseBranch == "develop")
        #expect(draft.provider == .codex)
        #expect(draft.permissionMode == readOnly)

        reopened.repos = [first]
        reopened.agents = [
            HostAgent(id: "claude", provider: .claude, name: "Claude", label: "Claude", enabled: true, installed: true, defaultModel: ""),
            HostAgent(id: "codex", provider: .codex, name: "Codex", label: "Codex", enabled: false, installed: true, defaultModel: "")
        ]
        let fallback = reopened.newTaskDraft()
        #expect(fallback.repoPath == first.path)
        #expect(fallback.provider == .claude)
        #expect(fallback.permissionMode == .host)
    }

    @Test func settingsPersistAcrossStoreInstances() {
        let suiteName = "cove.tests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let store1 = CoveStore(defaults: defaults)
        store1.themeMode = .dark
        store1.language = .ja
        store1.notifyApprovals = false
        store1.enableLiveActivities = false
        store1.requireFaceIDForApprovals = false
        store1.permissionMode = .autoEdit

        let store2 = CoveStore(defaults: defaults)
        #expect(store2.themeMode == .dark)
        #expect(store2.language == .ja)
        #expect(store2.notifyApprovals == false)
        #expect(store2.enableLiveActivities == false)
        #expect(store2.requireFaceIDForApprovals == false)
        #expect(store2.permissionMode == .autoEdit)
    }

    @Test func biometricGateProtectsApprovals() async {
        struct StubAuth: CoveBiometricAuthenticator {
            let allow: Bool
            func authenticate(reason: String) async -> Bool { allow }
        }

        let suiteName = "cove.tests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        // 1. Cancelled Face ID blocks approval allow and PR creation, but still allows safe deny.
        let blocked = CoveStore(client: SyntheticBackendClient(), authenticator: StubAuth(allow: false), defaults: defaults)
        await blocked.refreshSnapshot(silent: true)
        blocked.requireFaceIDForApprovals = true

        let gateID = blocked.pendingApprovals[0].id
        await blocked.resolveApprovalWithAuth(id: gateID, decision: .approved)
        #expect(blocked.approvals.first(where: { $0.id == gateID })?.decision == nil)

        await blocked.resolveApprovalWithAuth(id: gateID, decision: .denied)
        #expect(blocked.approvals.first(where: { $0.id == gateID })?.decision == .denied)

        // 2. Passing Face ID permits approval and PR creation.
        let allowed = CoveStore(client: SyntheticBackendClient(), authenticator: StubAuth(allow: true), defaults: defaults)
        await allowed.refreshSnapshot(silent: true)
        allowed.requireFaceIDForApprovals = true

        await allowed.resolveApprovalWithAuth(id: gateID, decision: .approved)
        #expect(allowed.approvals.first(where: { $0.id == gateID })?.decision == .approved)
    }

    @Test func cancelRunningThreadAndManagePairedDevices() async {
        let store = await makeLoadedStore()

        // Cancel running thread t2 -> transitions cleanly to ready.
        #expect(store.thread(id: "t2")?.status == .running)
        await store.cancelThread(threadID: "t2")
        #expect(store.thread(id: "t2")?.status == .ready)

        // Fetch and revoke a non-current paired device.
        await store.refreshDevices()
        #expect(store.pairedDevices.count == 2)
        await store.revokeDevice(id: "dev-old")
        #expect(store.pairedDevices.count == 1)
        #expect(store.pairedDevices[0].id == "dev-self")
    }

    @Test func markdownParserHandlesBlocksTablesTasksAndStreamingFences() {
        let sample = """
        ## Summary

        Here is a paragraph with `inline.go` and **bold** text.

        - [x] Fix scroll freeze
        - [ ] Polish markdown
          - Nested detail

        1. First step
        2. Second step

        > Quoted note
        > second line

        | File | Status | Lines |
        | :--- | :---: | ---: |
        | `app.go` | Ready | +12 |

        ---

        ```swift
        let url = "http://localhost:8420" // comment
        func greet() -> Int { return 42 }
        ```

        ```go
        func streamingUnclosed() {
        """

        let blocks = CoveMarkdownParser.parse(sample)
        #expect(blocks.count == 9)

        #expect(blocks[0] == .heading(level: 2, text: "Summary"))
        #expect(blocks[1] == .paragraph("Here is a paragraph with `inline.go` and **bold** text."))
        #expect(blocks[2] == .unorderedList([
            .init(indent: 0, checked: true, text: "Fix scroll freeze"),
            .init(indent: 0, checked: false, text: "Polish markdown"),
            .init(indent: 1, checked: nil, text: "Nested detail")
        ]))
        #expect(blocks[3] == .orderedList([
            .init(indent: 0, number: "1", text: "First step"),
            .init(indent: 0, number: "2", text: "Second step")
        ]))
        #expect(blocks[4] == .blockquote(["Quoted note", "second line"]))
        #expect(blocks[5] == .table(
            headers: ["File", "Status", "Lines"],
            alignments: [.leading, .center, .trailing],
            rows: [["`app.go`", "Ready", "+12"]]
        ))
        #expect(blocks[6] == .thematicBreak)
        #expect(blocks[7] == .codeBlock(
            language: "swift",
            code: "let url = \"http://localhost:8420\" // comment\nfunc greet() -> Int { return 42 }",
            isClosed: true
        ))
        #expect(blocks[8] == .codeBlock(
            language: "go",
            code: "func streamingUnclosed() {",
            isClosed: false
        ))
    }
}

@Test func remoteQuestionDecodingAndRequiredAnswers() throws {
    let json = """
    {"id":"mock-q","can_cancel":true,"before_text":"","after_text":"Thanks.","items":[{"prompt":"Which color?","multi_select":false,"has_other":false,"required":true,"is_secret":true,"options":null}]}
    """
    let question = try JSONDecoder().decode(AgentQuestionnaire.self, from: Data(json.utf8))
    #expect(question.items.first?.options == nil)
    #expect(question.items.first?.is_secret == true)
    #expect(question.after_text == "Thanks.")
    #expect(ChatTurn(role: .assistant, text: "Full transcript", questions: [question]).assistantProse.isEmpty)
    #expect(!question.canSubmit([AgentQuestionAnswer()]))
    #expect(question.canSubmit([AgentQuestionAnswer(other: "Blue")]))
}

private final class SnapshotFixtureProtocol: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool {
        request.url?.host == "mock-host.invalid" && request.url?.path == "/api/v1/snapshot"
    }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        guard let url = request.url, let client,
              let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: nil, headerFields: nil) else { return }
        let body = """
        {
          "host":{"id":"mock-host","name":"Mock host","tailscale_host":"","version":"v0.20.0","online":true},
          "repos":[
            {"id":"notes","name":"Notes","path":"/synthetic/notes","non_git":true},
            {"id":"drafts","name":"Drafts","path":"/synthetic/drafts","non_git":true,"base_branch":""},
            {"id":"project","name":"Project","path":"/synthetic/project","base_branch":"develop","branches":["develop"]}
          ],
          "event_seq":0
        }
        """
        client.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client.urlProtocol(self, didLoad: Data(body.utf8))
        client.urlProtocolDidFinishLoading(self)
    }

    override func stopLoading() {}
}

private final class QueueFixtureProtocol: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool {
        request.url?.host == "mock-host.invalid"
    }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        guard let url = request.url, let client else { return }
        let queue: String
        switch url.lastPathComponent {
        case "active":
            queue = #", "queued_messages":[{"id":"q1","role":"user","text":"First follow-up"},{"id":"q2","role":"user","text":"Second follow-up"}]"#
        case "drained":
            queue = #", "queued_messages":[]"#
        default:
            queue = ""
        }
        let body = """
        {"id":"sample","repo_name":"","title":"Sample","snippet":"","branch":"","base_branch":"main","provider":"codex","model":"","status":"running","added":0,"deleted":0,"messages":[{"id":"active","role":"assistant","text":"","is_streaming":true}]\(queue)}
        """
        guard let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: nil, headerFields: nil) else { return }
        client.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client.urlProtocol(self, didLoad: Data(body.utf8))
        client.urlProtocolDidFinishLoading(self)
    }

    override func stopLoading() {}
}

@Test func remoteThreadDecodesQueueSeparatelyFromTranscript() async throws {
    let config = URLSessionConfiguration.ephemeral
    config.protocolClasses = [QueueFixtureProtocol.self]
    let session = URLSession(configuration: config)
    defer { session.invalidateAndCancel() }
    let client = try LiveCoveServeClient(
        credentials: PairedHostCredentials(baseURL: "https://mock-host.invalid", token: "mock-token", deviceID: "mock-device", hostName: "Mock host"),
        session: session
    )
    let active = try await client.fetchThread(id: "active")
    #expect(active.messages.map(\.id) == ["active"])
    #expect(active.queuedMessages?.map(\.id) == ["q1", "q2"])
    let drained = try await client.fetchThread(id: "drained")
    #expect(drained.queuedMessages?.isEmpty == true)
    let legacy = try await client.fetchThread(id: "legacy")
    #expect(legacy.queuedMessages == nil)
}

@Test func qrScanResumesAfterPairingAttempt() {
    var scan = QRScanGate()
    let first = "cove://pair?code=TEST0001"
    let second = "cove://pair?code=TEST0002"
    let initial = scan.begin(first, at: 0)
    #expect(initial)
    let whilePairing = !scan.begin(second, at: 0.1)
    #expect(whilePairing)
    scan.finish()
    let stillVisible = !scan.begin(first, at: 0.2)
    #expect(stillVisible)
    let differentCode = scan.begin(second, at: 0.3)
    #expect(differentCode)
    scan.finish()
    let sameCodeHeld = !scan.begin(second, at: 0.9)
    #expect(sameCodeHeld)
    let sameCodeReturned = scan.begin(second, at: 2)
    #expect(sameCodeReturned)
}

private final class SyntheticLiveActivityDriver: CoveLiveActivityDriver, @unchecked Sendable {
    private let lock = NSLock()
    var enabled = true
    var activities: [LiveActivitySnapshot] = []
    var requested: [(id: String, attributes: CoveLiveActivityAttributes, state: CoveLiveActivityAttributes.ContentState, useRemotePush: Bool)] = []
    var updated: [(id: String, state: CoveLiveActivityAttributes.ContentState)] = []
    var endAllCount = 0
    private var nextSeq = 1

    func areActivitiesEnabled() -> Bool {
        lock.withLock { enabled }
    }

    func currentActivities() -> [LiveActivitySnapshot] {
        lock.withLock { activities }
    }

    func request(
        attributes: CoveLiveActivityAttributes,
        state: CoveLiveActivityAttributes.ContentState,
        useRemotePush: Bool,
        onPushToken: (@Sendable (String) -> Void)?
    ) throws -> String {
        lock.withLock {
            let id = "act-\(nextSeq)"
            nextSeq += 1
            activities.append(LiveActivitySnapshot(id: id, attributes: attributes, isAlive: true))
            requested.append((id: id, attributes: attributes, state: state, useRemotePush: useRemotePush))
            if useRemotePush {
                onPushToken?("deadbeeflive")
            }
            return id
        }
    }

    func update(id: String, state: CoveLiveActivityAttributes.ContentState) async {
        lock.withLock {
            updated.append((id: id, state: state))
        }
    }

    func endAll() async {
        lock.withLock {
            endAllCount += 1
            activities.removeAll()
        }
    }

    func simulateSystemDismiss(id: String) {
        lock.withLock {
            if let idx = activities.firstIndex(where: { $0.id == id }) {
                let old = activities[idx]
                activities[idx] = LiveActivitySnapshot(id: old.id, attributes: old.attributes, isAlive: false)
            }
        }
    }

    func simulateSystemRemoveAll() {
        lock.withLock {
            activities.removeAll()
        }
    }
}

@MainActor
private final class SyntheticBackgroundTaskManager: CoveBackgroundTaskManaging {
    var begunNames: [String] = []
    var endedIDs: [UIBackgroundTaskIdentifier] = []
    private var nextRaw = 100
    private var handlers: [UIBackgroundTaskIdentifier: @MainActor () -> Void] = [:]

    func begin(name: String, expirationHandler: @escaping @MainActor () -> Void) -> UIBackgroundTaskIdentifier {
        let id = UIBackgroundTaskIdentifier(rawValue: nextRaw)
        nextRaw += 1
        begunNames.append(name)
        handlers[id] = expirationHandler
        return id
    }

    func end(_ identifier: UIBackgroundTaskIdentifier) {
        endedIDs.append(identifier)
        handlers.removeValue(forKey: identifier)
    }

    func triggerExpiration(for identifier: UIBackgroundTaskIdentifier) {
        handlers[identifier]?()
    }
}

@MainActor
struct CoveLiveActivityAndBackgroundTests {
    private func makeHost(name: String = "Test Host", tailscaleHost: String = "http://127.0.0.1:8420") -> HostProfile {
        HostProfile(
            id: "host-test",
            name: name,
            tailscaleHost: tailscaleHost,
            latencyMs: 12,
            isOnline: true,
            sseConnected: true,
            version: "v0.20.0",
            latencyHistory: [12]
        )
    }

    @Test func contentStateDecodesWithoutActiveThreadIDAndBuildsDeepLink() throws {
        let legacyJSON = """
        {"runningCount":1,"pendingApprovalCount":0,"headline":"Working","activeRepo":"cove","activeBranch":"main","activeProvider":"Claude","latencyMs":15,"progress":0.45}
        """
        let decoded = try JSONDecoder().decode(CoveLiveActivityAttributes.ContentState.self, from: Data(legacyJSON.utf8))
        #expect(decoded.activeThreadID == nil)
        #expect(decoded.deepLinkURL == URL(string: "cove://tab/inbox"))

        let withThread = CoveLiveActivityAttributes.ContentState(
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Working",
            activeRepo: "cove",
            activeBranch: "main",
            activeProvider: "Claude",
            latencyMs: 15,
            progress: 0.45,
            activeThreadID: "t2"
        )
        #expect(withThread.deepLinkURL == URL(string: "cove://thread/t2"))
    }

    @Test func liveActivityManagerRecreatesAfterDismissalDeduplicatesAndHandlesHostChange() async {
        let driver = SyntheticLiveActivityDriver()
        let manager = CoveLiveActivityManager(driver: driver)
        let hostA = makeHost(name: "Host A", tailscaleHost: "http://10.0.0.1:8420")

        manager.sync(
            enabled: true,
            host: hostA,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Running tests",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.requested.count == 1)
        #expect(driver.requested[0].id == "act-1")
        #expect(driver.requested[0].state.activeThreadID == "t2")
        #expect(driver.updated.isEmpty)

        // Identical state while activity is alive should skip redundant update.
        manager.sync(
            enabled: true,
            host: hostA,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Running tests",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.requested.count == 1)
        #expect(driver.updated.isEmpty)

        // Changed state updates the active activity in place.
        manager.sync(
            enabled: true,
            host: hostA,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Writing patch",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.updated.count == 1)
        #expect(driver.updated[0].id == "act-1")
        #expect(driver.updated[0].state.headline == "Writing patch")

        // If user dismisses the Live Activity on Lock Screen, next sync must recreate it.
        driver.simulateSystemDismiss(id: "act-1")
        manager.sync(
            enabled: true,
            host: hostA,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Writing patch",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.requested.count == 2)
        #expect(driver.requested[1].id == "act-2")

        // Changing host attributes ends previous activity and creates a new one.
        let hostB = makeHost(name: "Host B", tailscaleHost: "http://10.0.0.2:8420")
        manager.sync(
            enabled: true,
            host: hostB,
            runningCount: 1,
            pendingApprovalCount: 0,
            headline: "Writing patch",
            activeRepo: "sample-repo",
            activeBranch: "feat/api",
            activeProvider: "Codex",
            activeThreadID: "t2"
        )
        await manager.waitForPendingOperations()
        #expect(driver.endAllCount >= 1)
        #expect(driver.requested.count == 3)
        #expect(driver.requested[2].attributes.hostName == "Host B")

        // Going idle ends all activities cleanly.
        manager.sync(
            enabled: true,
            host: hostB,
            runningCount: 0,
            pendingApprovalCount: 0,
            headline: "Idle",
            activeRepo: "sample-repo",
            activeBranch: "main",
            activeProvider: "Codex",
            activeThreadID: nil
        )
        await manager.waitForPendingOperations()
        #expect(driver.activities.isEmpty)
    }

    @Test func storeBackgroundGraceWindowStartsOnActiveWorkAndEndsPromptly() async throws {
        let suiteName = "cove.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let driver = SyntheticLiveActivityDriver()
        let bgTasks = SyntheticBackgroundTaskManager()
        let store = CoveStore(
            client: SyntheticBackendClient(),
            liveActivities: CoveLiveActivityManager(driver: driver),
            authenticator: PassBiometricAuth(),
            defaults: defaults,
            backgroundTasks: bgTasks
        )
        await store.refreshSnapshot(silent: true)
        await store.liveActivities.waitForPendingOperations()

        // Pending approval on t1 drives activeThreadID to t1.
        #expect(driver.requested.last?.state.activeThreadID == "t1")

        // Entering background with active tasks starts one background grace task.
        store.handleSceneDidEnterBackground()
        #expect(bgTasks.begunNames.count == 1)
        #expect(bgTasks.endedIDs.isEmpty)

        // Returning to foreground immediately ends the background grace task.
        await store.handleSceneBecameActive()
        #expect(bgTasks.endedIDs.count == 1)

        // Entering background again and letting expiration handler fire ends it once.
        store.handleSceneDidEnterBackground()
        #expect(bgTasks.begunNames.count == 2)
        bgTasks.triggerExpiration(for: UIBackgroundTaskIdentifier(rawValue: 101))
        #expect(bgTasks.endedIDs.count == 2)

        // Entering background and finishing all active tasks proactively ends the background task.
        store.handleSceneDidEnterBackground()
        #expect(bgTasks.begunNames.count == 3)
        store.resolveApproval(id: "appr-1", decision: .denied)
        await store.liveActivities.waitForPendingOperations()
        // t2 is still running, so activeThreadID switches to t2 and background task stays active.
        #expect(driver.updated.last?.state.activeThreadID == "t2")
        #expect(bgTasks.endedIDs.count == 2)

        await store.cancelThread(threadID: "t2")
        await store.liveActivities.waitForPendingOperations()
        // All work finished -> background task ended proactively and Live Activity ended.
        #expect(bgTasks.endedIDs.count == 3)
        #expect(driver.activities.isEmpty)

        // Entering background when idle does not start a background task.
        store.handleSceneDidEnterBackground()
        #expect(bgTasks.begunNames.count == 3)
    }

    @Test func foregroundDetailUpdateRefreshesLiveActivitySnippet() async throws {
        let suiteName = "cove.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let driver = SyntheticLiveActivityDriver()
        let store = CoveStore(
            client: SyntheticBackendClient(),
            liveActivities: CoveLiveActivityManager(driver: driver),
            authenticator: PassBiometricAuth(),
            defaults: defaults
        )
        await store.refreshSnapshot(silent: true)
        await store.liveActivities.waitForPendingOperations()

        // Deny approval on t1 so t2 is the focus thread, then send a message on t2 (updates snippet immediately).
        store.resolveApproval(id: "appr-1", decision: .denied)
        await store.liveActivities.waitForPendingOperations()

        store.setComposerText("Run integration tests", for: "t2")
        await store.sendComposerMessage(threadID: "t2")
        await store.liveActivities.waitForPendingOperations()

        let lastHeadline = driver.updated.last?.state.headline ?? ""
        #expect(lastHeadline.contains("synthetic reply"))
        #expect(driver.updated.last?.state.activeThreadID == "t2")

        // Streaming detail updates via applyThreadDetail also refresh the Live Activity directly.
        let t2Index = try #require(store.threads.firstIndex(where: { $0.id == "t2" }))
        var streamed = store.threads[t2Index]
        streamed.snippet = "Streaming step 3/5..."
        await store.applyThreadDetail(streamed, at: t2Index)
        await store.liveActivities.waitForPendingOperations()

        #expect(driver.updated.last?.state.headline.contains("Streaming step 3/5...") == true)
        #expect(driver.updated.last?.state.activeThreadID == "t2")
    }

    @Test func threadDraftsAndChipsAreIsolatedPerThread() async throws {
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: SyntheticBackendClient(), authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        store.setComposerText("Draft one", for: "t1")
        store.addChip(label: "pkg/one.go", kind: .file, for: "t1")
        store.setComposerText("Draft two", for: "t2")
        store.addChip(label: "pkg/two.go", kind: .file, for: "t2")

        #expect(store.composerText(for: "t1") == "Draft one")
        #expect(store.composerText(for: "t2") == "Draft two")
        #expect(store.composerChips(for: "t1").map(\.label) == ["pkg/one.go"])
        #expect(store.composerChips(for: "t2").map(\.label) == ["pkg/two.go"])

        await store.deleteThread(threadID: "t1", removeWorktree: false)
        #expect(store.composerText(for: "t1").isEmpty)
        #expect(store.composerChips(for: "t1").isEmpty)
        #expect(store.composerText(for: "t2") == "Draft two")
        #expect(store.composerChips(for: "t2").map(\.label) == ["pkg/two.go"])
    }

    @Test func plainTextSendFailureRollsBackOptimisticTurnsAndRestoresDraft() async throws {
        var backend = SyntheticBackendClient()
        backend.failUpload = true
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)

        let original = try #require(store.thread(id: "t3"))
        store.addChip(label: "pkg/sample.go", kind: .file, for: "t3")
        let chips = store.composerChips(for: "t3")
        store.setComposerText("Retry this message", for: "t3")

        await store.sendComposerMessage(threadID: "t3")

        let after = try #require(store.thread(id: "t3"))
        #expect(after.messages == original.messages)
        #expect(after.status == original.status)
        #expect(after.snippet == original.snippet)
        #expect(store.composerText(for: "t3") == "Retry this message")
        #expect(store.composerChips(for: "t3") == chips)
        #expect(store.toast != nil)
    }

    @Test func resolveApprovalFailureRollsBackDecisionThreadAndPlanStep() async throws {
        var backend = SyntheticBackendClient()
        backend.failApproval = true
        let step = PlanStep(id: "step-1", title: "Push branch", status: .inProgress)
        let t1Idx = try #require(backend.snapshot.threads.firstIndex(where: { $0.id == "t1" }))
        backend.snapshot.threads[t1Idx].messages[1].planSteps = [step]

        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)

        await store.resolveApprovalWithAuth(id: "appr-1", decision: .approved)

        #expect(store.approvals.first(where: { $0.id == "appr-1" })?.decision == nil)
        #expect(store.thread(id: "t1")?.status == .waiting)
        #expect(store.thread(id: "t1")?.snippet == "waiting approval")
        #expect(store.thread(id: "t1")?.messages[1].planSteps[0].status == .inProgress)
        #expect(store.toast != nil)
    }

    @Test func deepLinkDeferredUntilInitialSnapshotHydrates() async throws {
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: SyntheticBackendClient(), authenticator: PassBiometricAuth(), defaults: defaults)

        let url = try #require(URL(string: "cove://thread/t1?tab=diff"))
        store.handleDeepLink(url)
        #expect(store.navigationPath.isEmpty)
        #expect(store.pendingDeepLink == url)

        await store.refreshSnapshot(silent: true)
        #expect(store.pendingDeepLink == nil)
        #expect(store.activeTab == .inbox)
        #expect(store.navigationPath == ["t1"])
        #expect(store.detailTab == .diff)

        // A subsequent cove://tab/* link clears any staged cold-start deep link.
        let coldStore = CoveStore(client: SyntheticBackendClient(), authenticator: PassBiometricAuth(), defaults: defaults)
        coldStore.handleDeepLink(url)
        #expect(coldStore.pendingDeepLink == url)
        coldStore.handleDeepLink(try #require(URL(string: "cove://tab/bots")))
        #expect(coldStore.pendingDeepLink == nil)
        #expect(coldStore.activeTab == .bots)
    }

    @Test func disconnectHostResetsAllSessionDraftAndPrefState() async throws {
        let suiteName = "cove.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let store = CoveStore(client: SyntheticBackendClient(), authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)

        store.botModes = ["b1::claude": [BotPermissionOption(id: "ask", label: "Ask")]]
        store.botConnectorStatus = ["b1:feishu": "ok"]
        store.knownPendingBotItemIDs = ["item-1"]
        store.hasLoadedBotsSnapshotOnce = true
        store.isBotsSyncing = true
        store.botsFilter = .needsYou
        store.inboxFilter = .ready
        store.detailTab = .diff
        store.selectedDiffFileIDByThread = ["t1": "d1"]
        store.setComposerText("draft", for: "t1")
        store.addChip(label: "pkg/a.go", kind: .file, for: "t1")
        store.setBotChatDraft("bot draft", botID: "b1", chatID: "c1")
        store.setBotGroupDraft("group draft", groupID: "g1")
        store.setBotWorkerDraft("worker draft", botID: "b1", workerID: "w1")
        store.pendingDeepLink = URL(string: "cove://thread/t1")
        store.isSyncing = true
        store.isPairingInProgress = true
        store.pairingErrorMessage = "err"
        store.permissionMode = .autoEdit
        store.rememberPermission(.planOnly, for: .claude)
        store.rememberTaskRepo("/synthetic/sample-repo")
        store.rememberTaskAgent(.codex)
        store.showToast(title: "stale", subtitle: "toast")

        store.disconnectHost()

        #expect(store.botModes.isEmpty)
        #expect(store.botConnectorStatus.isEmpty)
        #expect(store.knownPendingBotItemIDs.isEmpty)
        #expect(!store.hasLoadedBotsSnapshotOnce)
        #expect(!store.isBotsSyncing)
        #expect(store.botsFilter == .all)
        #expect(store.inboxFilter == .all)
        #expect(store.detailTab == .chat)
        #expect(store.selectedDiffFileIDByThread.isEmpty)
        #expect(store.composerText(for: "t1").isEmpty)
        #expect(store.composerChips(for: "t1").isEmpty)
        #expect(store.botChatDraft(botID: "b1", chatID: "c1").isEmpty)
        #expect(store.botGroupDraft(groupID: "g1").isEmpty)
        #expect(store.botWorkerDraft(botID: "b1", workerID: "w1").isEmpty)
        #expect(store.pendingDeepLink == nil)
        #expect(!store.isSyncing)
        #expect(!store.isPairingInProgress)
        #expect(store.pairingErrorMessage == nil)
        #expect(!store.requiresRePair)
        #expect(store.permissionMode == .host)
        #expect(store.newTaskDraft().repoPath.isEmpty)
        #expect(store.toast?.title == store.l10n.t("toast.disconnectedTitle"))
    }

    @Test func sseUnauthorizedTransitionsToRePairOfflineState() async throws {
        var backend = SyntheticBackendClient()
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)
        #expect(store.connectionState == .live)
        #expect(!store.requiresRePair)

        store.handleSSEUnauthorized()
        #expect(store.requiresRePair)
        #expect(store.connectionState == .offline)
        #expect(store.toast?.title == store.l10n.t("toast.authExpiredTitle"))

        backend.unauthorizedSnapshot = true
        let store2 = CoveStore(client: backend, authenticator: PassBiometricAuth(), defaults: defaults)
        await store2.refreshSnapshot(silent: true)
        #expect(store2.requiresRePair)
    }

    @Test func sseFrameCoalescingAccumulatesNotificationsAcrossFrames() async throws {
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: SyntheticBackendClient(), authenticator: PassBiometricAuth(), defaults: defaults)
        await store.refreshSnapshot(silent: true)

        var scheduledIDs: [String] = []
        store.notifications.onScheduledNotification = { id, _ in
            scheduledIDs.append(id)
        }

        // First frame spawns sseSyncTask; subsequent frames arrive while it is active.
        await store.handleSSEFrame(CoveSSEFrame(seq: 1, event: "message.delta", data: Data(#"{"thread_id":"t1"}"#.utf8)))
        await store.handleSSEFrame(CoveSSEFrame(seq: 2, event: "approval.requested", data: Data(#"{"thread_id":"t1"}"#.utf8)))
        await store.handleSSEFrame(CoveSSEFrame(seq: 3, event: "thread.finished", data: Data(#"{"thread_id":"t2"}"#.utf8)))

        await store.sseSyncTask?.value

        #expect(scheduledIDs.contains("cove-approval-appr-1"))
        #expect(scheduledIDs.contains(where: { $0.hasPrefix("cove-done-t2-") }))
        #expect(!store.pendingSSEApprovalRequested)
        #expect(store.pendingSSEFinishedThreadIDs.isEmpty)
    }

    @Test func transportPolicyAllowsPrivateTailscaleAndBlocksPublicHTTP() {
        #expect(CoveTransportPolicy.isPlainHTTPAllowed(host: "localhost"))
        #expect(CoveTransportPolicy.isPlainHTTPAllowed(host: "127.0.0.1"))
        #expect(CoveTransportPolicy.isPlainHTTPAllowed(host: "::1"))
        #expect(CoveTransportPolicy.isPlainHTTPAllowed(host: "10.0.0.5"))
        #expect(CoveTransportPolicy.isPlainHTTPAllowed(host: "172.16.4.2"))
        #expect(CoveTransportPolicy.isPlainHTTPAllowed(host: "192.168.1.42"))
        #expect(CoveTransportPolicy.isPlainHTTPAllowed(host: "100.64.0.1"))
        #expect(CoveTransportPolicy.isPlainHTTPAllowed(host: "100.127.255.254"))
        #expect(!CoveTransportPolicy.isPlainHTTPAllowed(host: "example.com"))
        #expect(!CoveTransportPolicy.isPlainHTTPAllowed(host: "100.63.0.1"))
        #expect(!CoveTransportPolicy.isPlainHTTPAllowed(host: "172.32.0.1"))
        #expect(!CoveTransportPolicy.isPlainHTTPAllowed(host: "8.8.8.8"))

        #expect(throws: CoveRemoteError.insecurePublicHTTP) {
            try LiveCoveServeClient(credentials: PairedHostCredentials(baseURL: "http://cove.example.com", token: "tok", deviceID: "d1", hostName: "Pub"))
        }
        let httpsClient = try? LiveCoveServeClient(credentials: PairedHostCredentials(baseURL: "https://cove.example.com", token: "tok", deviceID: "d1", hostName: "Pub"))
        #expect(httpsClient != nil)
        let tailscaleClient = try? LiveCoveServeClient(credentials: PairedHostCredentials(baseURL: "http://100.101.102.103:8420", token: "tok", deviceID: "d1", hostName: "TS"))
        #expect(tailscaleClient != nil)
    }

    @Test func liveActivityRemotePushAndFallbackHonorAPNSCapability() async throws {
        let driver = SyntheticLiveActivityDriver()
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let mgr = CoveLiveActivityManager(driver: driver)
        let store = CoveStore(client: SyntheticBackendClient(), liveActivities: mgr, authenticator: PassBiometricAuth(), defaults: defaults)

        var host = HostProfile(id: "h1", name: "Host", tailscaleHost: "http://127.0.0.1:8420", latencyMs: 12, isOnline: true, sseConnected: true, version: "v1.0.0", latencyHistory: [12], capabilities: [])
        #expect(!host.supportsAPNS)
        mgr.sync(enabled: true, host: host, runningCount: 1, pendingApprovalCount: 0, headline: "Running", activeRepo: "cove", activeBranch: "main", activeProvider: "claude", useRemotePush: host.supportsAPNS)
        await mgr.waitForPendingOperations()
        #expect(driver.requested.last?.useRemotePush == false)

        mgr.endAll()
        await mgr.waitForPendingOperations()
        host.capabilities = ["bots", "push_apns"]
        #expect(host.supportsAPNS)
        store.host = host
        mgr.sync(enabled: true, host: host, runningCount: 1, pendingApprovalCount: 0, headline: "Running", activeRepo: "cove", activeBranch: "main", activeProvider: "claude", useRemotePush: host.supportsAPNS)
        await mgr.waitForPendingOperations()
        #expect(driver.requested.last?.useRemotePush == true)
    }

    @Test func botsEventSeqDeduplicatesRedundantRefreshesAndDecodesDefaults() async throws {
        let defaults = try #require(UserDefaults(suiteName: "cove.test.\(UUID().uuidString)"))
        let store = CoveStore(client: SyntheticBackendClient(), authenticator: PassBiometricAuth(), defaults: defaults)
        store.hasLoadedBotsSnapshotOnce = true
        store.lastBotsEventSeq = 5

        // Stale seq <= 5 is ignored.
        store.handleBotsSSEFrame(CoveSSEFrame(seq: 5, event: "bots.changed", data: Data(#"{"seq":5}"#.utf8)))
        #expect(!store.pendingBotsSSERefresh)

        // Newer seq via JSON payload advances lastBotsEventSeq and triggers refresh.
        store.handleBotsSSEFrame(CoveSSEFrame(seq: 0, event: "bots.changed", data: Data(#"{"seq":7}"#.utf8)))
        #expect(store.lastBotsEventSeq == 7)
        await store.botsSSESyncTask?.value

        // Host restart resets seq on bots.ready so subsequent events are not dropped.
        store.handleBotsSSEFrame(CoveSSEFrame(seq: 1, event: "bots.ready", data: Data(#"{"seq":1}"#.utf8)))
        #expect(store.lastBotsEventSeq == 1)
        await store.botsSSESyncTask?.value

        // Resilient LiveActivity ContentState decoding when host omits optional metrics.
        let decoded = try JSONDecoder().decode(
            CoveLiveActivityAttributes.ContentState.self,
            from: Data(#"{"runningCount":2,"pendingApprovalCount":1,"headline":"Wait","activeRepo":"cove","activeBranch":"main","activeProvider":"claude"}"#.utf8)
        )
        #expect(decoded.latencyMs == 0)
        #expect(decoded.progress == 0.0)
        #expect(decoded.runningCount == 2)

        // Structured 403 required_scope localization.
        let msg = CoveRemoteError.forbiddenScope("admin", "missing required scope: admin").localizedDescription(using: CoveL10n(language: .en))
        #expect(msg.contains("admin"))
    }
}
