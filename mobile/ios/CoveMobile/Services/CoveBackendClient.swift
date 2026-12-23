import Foundation

/// Snapshot payload returned by `GET /api/v1/snapshot` on `cove serve`.
public struct WorkspaceSnapshot: Sendable {
    public var host: HostProfile
    public var repos: [HostRepo]
    public var agents: [HostAgent]
    public var threads: [AgentThread]
    public var approvals: [ApprovalGate]

    public init(
        host: HostProfile,
        repos: [HostRepo],
        agents: [HostAgent],
        threads: [AgentThread],
        approvals: [ApprovalGate]
    ) {
        self.host = host
        self.repos = repos
        self.agents = agents
        self.threads = threads
        self.approvals = approvals
    }
}

/// Transport abstraction between Cove Mobile and `cove serve`.
public protocol CoveBackendClient: Sendable {
    func fetchSnapshot(refreshDiffs: Bool) async throws -> WorkspaceSnapshot
    func listDirectory(path: String) async throws -> HostDirListing
    func registerRepo(path: String) async throws -> HostRepo
    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws
    func resolveApproval(id: String, decision: ApprovalDecision) async throws
    func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String
    func cancelThread(threadID: String) async throws
    func createThread(draft: NewTaskDraft) async throws -> AgentThread
    func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread
    func updateThreadServiceTier(threadID: String, serviceTier: String) async throws -> AgentThread
    func fetchThreadPR(threadID: String) async throws -> PRDetails
    func refreshThreadPR(threadID: String) async throws -> PRDetails
    func fetchPRRunLogs(threadID: String, runID: String) async throws -> String
    func rerunPRRun(threadID: String, runID: String) async throws -> PRRunRerunResult
    func commitThreadChanges(threadID: String, message: String) async throws -> GitCommitResult
    func createThreadPR(threadID: String, title: String, body: String) async throws -> CreatePRResult
    func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws
    func fetchDevices() async throws -> [PairedDeviceInfo]
    func revokeDevice(id: String) async throws
    func fetchHostQuota() async throws -> [HostQuotaEntry]?
    func pairHost(qrPayload: String) async throws -> HostProfile

    // Bots API (`/api/v1/bots/*`)
    func fetchBotsSnapshot() async throws -> BotsSnapshot
    func createBot(draft: BotCreateDraft) async throws -> BotModel
    func deleteBot(id: String) async throws
    func toggleBotPause(id: String) async throws -> Bool
    func patchBot(id: String, patch: BotPatchDraft) async throws -> BotModel
    func createBotChat(botID: String, title: String) async throws -> BotChat
    func deleteBotChat(botID: String, chatID: String) async throws
    func resetBotChat(botID: String, chatID: String) async throws
    func sendBotChatMessage(botID: String, chatID: String, text: String) async throws
    func cancelBotChat(botID: String, chatID: String) async throws
    func dispatchBotWorker(botID: String, chatID: String, repo: String, prompt: String) async throws -> BotWorker
    func fetchBotWorkerDiff(botID: String, workerID: String) async throws -> [DiffFile]
    func sendBotWorkerMessage(botID: String, workerID: String, text: String) async throws
    func cancelBotWorker(botID: String, workerID: String) async throws
    func resolveBotItem(botID: String, itemID: String, decision: String) async throws
    func changeBotGoal(botID: String, change: BotGoalChange) async throws
    func addBotAutomation(botID: String, draft: BotAutomationDraft) async throws -> BotAutomation
    func updateBotAutomation(botID: String, autoID: String, draft: BotAutomationDraft) async throws -> BotAutomation
    func deleteBotAutomation(botID: String, autoID: String) async throws
    func toggleBotAutomation(botID: String, autoID: String) async throws -> Bool
    func runBotAutomation(botID: String, autoID: String) async throws
    func addBotMemory(botID: String, fact: String) async throws -> BotMemoryEntry
    func updateBotMemory(botID: String, memID: String, fact: String) async throws
    func forgetBotMemory(botID: String, memID: String) async throws
    func tidyBotMemory(botID: String) async throws
    func undoBotMemoryTidy(botID: String) async throws
    func configureBotConnector(botID: String, connector: BotConnector, secret: String) async throws
    func removeBotConnector(botID: String, kind: String) async throws
    func removeBotConnector(botID: String, kind: String, connectorID: String) async throws
    func allowBlockedBotSender(botID: String, messageID: String) async throws
    func addBotAllowedUser(botID: String, user: BotAllowedUser) async throws
    func keepOnlyBotOwner(botID: String) async throws
    func createBotGroup(name: String, memberBotIDs: [String], routingMode: String) async throws -> BotGroup
    func deleteBotGroup(id: String) async throws
    func sendBotGroupMessage(groupID: String, text: String) async throws
    func sendBotChatMessageAttachments(botID: String, chatID: String, text: String, attachments: [BotAttachmentUpload]) async throws
    func sendBotWorkerMessageAttachments(botID: String, workerID: String, text: String, attachments: [BotAttachmentUpload]) async throws
    func sendBotGroupMessageAttachments(groupID: String, text: String, attachments: [BotAttachmentUpload]) async throws

    // Remote PTY terminals (`/api/v1/terminals`, gated on `terminals` capability + `terminal` scope)
    func listTerminals(threadID: String?) async throws -> [RemoteTerminalInfo]
    func createTerminal(threadID: String?, kind: String, cols: Int, rows: Int, reuse: Bool) async throws -> RemoteTerminalInfo
    func deleteTerminal(id: String) async throws
    func takeTerminalControl(id: String) async throws -> RemoteTerminalInfo

    // Thread file browser/editor & review notes
    func listThreadFiles(threadID: String, path: String) async throws -> [ThreadFileEntry]
    func readThreadFile(threadID: String, path: String) async throws -> ThreadFileContent
    func writeThreadFile(threadID: String, path: String, content: String) async throws
    func upsertReviewNote(threadID: String, note: ReviewNote) async throws -> [ReviewNote]
    func deleteReviewNote(threadID: String, noteID: String) async throws -> [ReviewNote]
}

public extension CoveBackendClient {
    func cancelThread(threadID: String) async throws {}
    func updateThreadServiceTier(threadID: String, serviceTier: String) async throws -> AgentThread {
        throw CoveRemoteError.httpError(501, "Service tier switching unsupported")
    }
    func fetchThreadPR(threadID: String) async throws -> PRDetails {
        throw CoveRemoteError.httpError(501, "Pull request status unsupported")
    }
    func refreshThreadPR(threadID: String) async throws -> PRDetails {
        throw CoveRemoteError.httpError(501, "Pull request refresh unsupported")
    }
    func fetchPRRunLogs(threadID: String, runID: String) async throws -> String {
        throw CoveRemoteError.httpError(501, "Pull request run logs unsupported")
    }
    func rerunPRRun(threadID: String, runID: String) async throws -> PRRunRerunResult {
        throw CoveRemoteError.httpError(501, "Pull request rerun unsupported")
    }
    func commitThreadChanges(threadID: String, message: String) async throws -> GitCommitResult {
        throw CoveRemoteError.httpError(501, "Git commit unsupported")
    }
    func createThreadPR(threadID: String, title: String, body: String) async throws -> CreatePRResult {
        throw CoveRemoteError.httpError(501, "Pull request creation unsupported")
    }
    func fetchDevices() async throws -> [PairedDeviceInfo] { [] }
    func revokeDevice(id: String) async throws {}
    func fetchHostQuota() async throws -> [HostQuotaEntry]? { nil }

    func fetchBotsSnapshot() async throws -> BotsSnapshot { BotsSnapshot() }
    func createBot(draft: BotCreateDraft) async throws -> BotModel {
        BotModel(id: UUID().uuidString, name: draft.name, slug: draft.name.lowercased(), avatar: draft.avatar, purpose: draft.purpose, provider: draft.provider.rawValue, model: draft.model, permissionMode: draft.permissionMode, allowedRepos: draft.allowedRepos)
    }
    func deleteBot(id: String) async throws {}
    func toggleBotPause(id: String) async throws -> Bool { false }
    func patchBot(id: String, patch: BotPatchDraft) async throws -> BotModel { BotModel(id: id, name: id, slug: id) }
    func createBotChat(botID: String, title: String) async throws -> BotChat { BotChat(id: UUID().uuidString, title: title.isEmpty ? "Chat" : title) }
    func deleteBotChat(botID: String, chatID: String) async throws {}
    func resetBotChat(botID: String, chatID: String) async throws {}
    func sendBotChatMessage(botID: String, chatID: String, text: String) async throws {}
    func cancelBotChat(botID: String, chatID: String) async throws {}
    func dispatchBotWorker(botID: String, chatID: String, repo: String, prompt: String) async throws -> BotWorker {
        BotWorker(id: UUID().uuidString, botID: botID, chatID: chatID, repoName: repo, branch: "bot/task", title: prompt, status: "running")
    }
    func fetchBotWorkerDiff(botID: String, workerID: String) async throws -> [DiffFile] { [] }
    func sendBotWorkerMessage(botID: String, workerID: String, text: String) async throws {}
    func cancelBotWorker(botID: String, workerID: String) async throws {}
    func resolveBotItem(botID: String, itemID: String, decision: String) async throws {}
    func changeBotGoal(botID: String, change: BotGoalChange) async throws {}
    func addBotAutomation(botID: String, draft: BotAutomationDraft) async throws -> BotAutomation {
        BotAutomation(
            id: UUID().uuidString,
            trigger: draft.trigger,
            title: draft.title,
            prompt: draft.prompt,
            schedule: draft.schedule,
            cronExpr: draft.cronExpr,
            once: draft.once,
            runAt: draft.runAt,
            eventSource: draft.eventSource,
            eventFilter: draft.eventFilter,
            precheck: draft.precheck,
            silentWhenOK: draft.silentWhenOK,
            enabled: true
        )
    }
    func updateBotAutomation(botID: String, autoID: String, draft: BotAutomationDraft) async throws -> BotAutomation {
        BotAutomation(
            id: autoID,
            trigger: draft.trigger,
            title: draft.title,
            prompt: draft.prompt,
            schedule: draft.schedule,
            cronExpr: draft.cronExpr,
            once: draft.once,
            runAt: draft.runAt,
            eventSource: draft.eventSource,
            eventFilter: draft.eventFilter,
            precheck: draft.precheck,
            silentWhenOK: draft.silentWhenOK,
            enabled: true
        )
    }
    func deleteBotAutomation(botID: String, autoID: String) async throws {}
    func toggleBotAutomation(botID: String, autoID: String) async throws -> Bool { true }
    func runBotAutomation(botID: String, autoID: String) async throws {}
    func addBotMemory(botID: String, fact: String) async throws -> BotMemoryEntry { BotMemoryEntry(id: UUID().uuidString, date: "today", fact: fact) }
    func updateBotMemory(botID: String, memID: String, fact: String) async throws {}
    func forgetBotMemory(botID: String, memID: String) async throws {}
    func tidyBotMemory(botID: String) async throws {}
    func undoBotMemoryTidy(botID: String) async throws {}
    func configureBotConnector(botID: String, connector: BotConnector, secret: String) async throws {}
    func removeBotConnector(botID: String, kind: String) async throws {}
    func removeBotConnector(botID: String, kind: String, connectorID: String) async throws {
        try await removeBotConnector(botID: botID, kind: kind)
    }
    func allowBlockedBotSender(botID: String, messageID: String) async throws {}
    func addBotAllowedUser(botID: String, user: BotAllowedUser) async throws {}
    func keepOnlyBotOwner(botID: String) async throws {}
    func createBotGroup(name: String, memberBotIDs: [String], routingMode: String) async throws -> BotGroup {
        BotGroup(id: UUID().uuidString, name: name, memberBotIDs: memberBotIDs, replyMode: routingMode)
    }
    func deleteBotGroup(id: String) async throws {}
    func sendBotGroupMessage(groupID: String, text: String) async throws {}

    func sendBotChatMessageAttachments(botID: String, chatID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        if attachments.isEmpty {
            try await sendBotChatMessage(botID: botID, chatID: chatID, text: text)
            return
        }
        throw CoveRemoteError.httpError(501, "Bot attachments unsupported")
    }
    func sendBotWorkerMessageAttachments(botID: String, workerID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        if attachments.isEmpty {
            try await sendBotWorkerMessage(botID: botID, workerID: workerID, text: text)
            return
        }
        throw CoveRemoteError.httpError(501, "Bot attachments unsupported")
    }
    func sendBotGroupMessageAttachments(groupID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        if attachments.isEmpty {
            try await sendBotGroupMessage(groupID: groupID, text: text)
            return
        }
        throw CoveRemoteError.httpError(501, "Bot attachments unsupported")
    }

    func sendBotChatMessage(botID: String, chatID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        try await sendBotChatMessageAttachments(botID: botID, chatID: chatID, text: text, attachments: attachments)
    }
    func sendBotWorkerMessage(botID: String, workerID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        try await sendBotWorkerMessageAttachments(botID: botID, workerID: workerID, text: text, attachments: attachments)
    }
    func sendBotGroupMessage(groupID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        try await sendBotGroupMessageAttachments(groupID: groupID, text: text, attachments: attachments)
    }

    func listTerminals(threadID: String?) async throws -> [RemoteTerminalInfo] {
        throw CoveRemoteError.httpError(501, "Remote terminals unsupported")
    }
    func createTerminal(threadID: String?, kind: String, cols: Int, rows: Int, reuse: Bool) async throws -> RemoteTerminalInfo {
        throw CoveRemoteError.httpError(501, "Remote terminals unsupported")
    }
    func deleteTerminal(id: String) async throws {
        throw CoveRemoteError.httpError(501, "Remote terminals unsupported")
    }
    func takeTerminalControl(id: String) async throws -> RemoteTerminalInfo {
        throw CoveRemoteError.httpError(501, "Remote terminals unsupported")
    }

    func listThreadFiles(threadID: String, path: String) async throws -> [ThreadFileEntry] {
        throw CoveRemoteError.httpError(501, "File browsing unsupported")
    }
    func readThreadFile(threadID: String, path: String) async throws -> ThreadFileContent {
        throw CoveRemoteError.httpError(501, "File reading unsupported")
    }
    func writeThreadFile(threadID: String, path: String, content: String) async throws {
        throw CoveRemoteError.httpError(501, "File writing unsupported")
    }
    func upsertReviewNote(threadID: String, note: ReviewNote) async throws -> [ReviewNote] {
        throw CoveRemoteError.httpError(501, "Review notes unsupported")
    }
    func deleteReviewNote(threadID: String, noteID: String) async throws -> [ReviewNote] {
        throw CoveRemoteError.httpError(501, "Review notes unsupported")
    }
}

extension CoveBackendClient {
    func devicesAfterPairing(_ current: PairedHostCredentials, previous: PairedHostCredentials?) async throws -> [PairedDeviceInfo] {
        let devices = try await fetchDevices()
        // Older pairings may have no client ID. Only retire the exact local credential on this host.
        guard let previous, previous.baseURL == current.baseURL,
              previous.deviceID != current.deviceID,
              devices.contains(where: { $0.id == previous.deviceID && !$0.isCurrentDevice }) else {
            return devices
        }
        do {
            try await revokeDevice(id: previous.deviceID)
            return devices.filter { $0.id != previous.deviceID }
        } catch {
            return devices
        }
    }
}
