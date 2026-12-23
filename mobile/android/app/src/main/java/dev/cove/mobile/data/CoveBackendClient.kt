package dev.cove.mobile.data

import dev.cove.mobile.model.*

data class WorkspaceSnapshot(
    val host: HostProfile,
    val repos: List<HostRepo>,
    val agents: List<HostAgent>,
    val threads: List<AgentThread>,
    val approvals: List<ApprovalGate>
)

interface CoveBackendClient {
    suspend fun fetchSnapshot(refreshDiffs: Boolean = false): WorkspaceSnapshot
    suspend fun fetchThread(id: String): AgentThread
    suspend fun fetchThreadDiffs(id: String): List<DiffFile>
    suspend fun listDirectory(path: String = ""): HostDirListing
    suspend fun registerRepo(path: String): HostRepo
    suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?)
    suspend fun resolveApproval(id: String, decision: ApprovalDecision)
    suspend fun sendMessage(
        threadID: String,
        text: String,
        chips: List<ComposerChip>,
        mode: PermissionMode
    ): String

    suspend fun cancelThread(threadID: String) {}
    suspend fun createThread(draft: NewTaskDraft): AgentThread
    suspend fun updateThreadModel(
        threadID: String,
        modelID: String,
        modelLabel: String,
        effort: String
    ): AgentThread

    suspend fun updateThreadServiceTier(threadID: String, serviceTier: String): AgentThread =
        throw CoveRemoteException.NotConnected()

    // PR & Git API (`/api/v1/threads/{id}/pr*` and `/api/v1/threads/{id}/git/*`)
    suspend fun fetchThreadPR(threadID: String): PRDetails = PRDetails(found = false)
    suspend fun refreshThreadPR(threadID: String): PRDetails = PRDetails(found = false)
    suspend fun fetchPRRunLogs(threadID: String, runID: String): String = ""
    suspend fun rerunPRRun(threadID: String, runID: String): GitCommitResult = GitCommitResult(ok = false)
    suspend fun commitThreadChanges(threadID: String, message: String): GitCommitResult = GitCommitResult(ok = false)
    suspend fun createThreadPR(threadID: String, title: String, body: String): GitPRResult =
        throw CoveRemoteException.NotConnected()

    suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean = false)
    suspend fun fetchDevices(): List<PairedDeviceInfo> = emptyList()
    suspend fun revokeDevice(id: String) {}
    suspend fun fetchHostQuota(): List<HostQuotaEntry>? = null

    // Thread files & review notes (`/api/v1/threads/{id}/files|file|review-notes`)
    suspend fun listThreadFiles(threadID: String, path: String = ""): List<HostFileEntry> = emptyList()
    suspend fun readThreadFile(threadID: String, path: String): HostFileContent =
        throw CoveRemoteException.NotConnected()
    suspend fun writeThreadFile(threadID: String, path: String, content: String, force: Boolean = false) {}
    suspend fun upsertReviewNote(threadID: String, note: ReviewNote): List<ReviewNote> = emptyList()
    suspend fun deleteReviewNote(threadID: String, noteID: String): List<ReviewNote> = emptyList()

    // Remote PTY terminals (`/api/v1/terminals*`)
    suspend fun listTerminals(threadID: String = ""): List<TerminalInfo> = emptyList()
    suspend fun createTerminal(input: TerminalCreateInput): TerminalInfo =
        throw CoveRemoteException.NotConnected()
    suspend fun deleteTerminal(id: String) {}
    suspend fun takeTerminalControl(id: String): TerminalInfo =
        throw CoveRemoteException.NotConnected()
    suspend fun openTerminalSocket(id: String, callbacks: TerminalSocketCallbacks): TerminalSocketHandle? = null

    // Bots API (`/api/v1/bots/*`)
    suspend fun fetchBotsSnapshot(): BotsSnapshot = BotsSnapshot()
    suspend fun createBot(draft: BotCreateDraft): BotModel = BotModel(
        id = java.util.UUID.randomUUID().toString(),
        name = draft.name,
        slug = draft.name.lowercase(),
        avatar = draft.avatar,
        purpose = draft.purpose,
        provider = draft.provider.apiId,
        model = draft.model,
        permissionMode = draft.permissionMode,
        allowedRepos = draft.allowedRepos
    )
    suspend fun deleteBot(id: String) {}
    suspend fun toggleBotPause(id: String): Boolean = false
    suspend fun patchBot(id: String, patch: BotPatchDraft): BotModel = BotModel(id = id, name = id, slug = id)
    suspend fun createBotChat(botId: String, title: String = ""): BotChat = BotChat(id = java.util.UUID.randomUUID().toString(), title = title.ifBlank { "Chat" })
    suspend fun deleteBotChat(botId: String, chatId: String) {}
    suspend fun resetBotChat(botId: String, chatId: String) {}
    suspend fun sendBotChatMessage(botId: String, chatId: String, text: String) {}
    suspend fun sendBotChatMessageWithAttachments(
        botId: String,
        chatId: String,
        text: String,
        attachments: List<ComposerChip>
    ) = sendBotChatMessage(botId, chatId, text)

    suspend fun cancelBotChat(botId: String, chatId: String) {}
    suspend fun dispatchBotWorker(botId: String, chatId: String, repo: String, prompt: String): BotWorker = BotWorker(
        id = java.util.UUID.randomUUID().toString(),
        botId = botId,
        chatId = chatId,
        repoName = repo,
        branch = "bot/task",
        title = prompt,
        status = "running"
    )
    suspend fun fetchBotWorkerDiff(botId: String, workerId: String): List<DiffFile> = emptyList()
    suspend fun sendBotWorkerMessage(botId: String, workerId: String, text: String) {}
    suspend fun sendBotWorkerMessageWithAttachments(
        botId: String,
        workerId: String,
        text: String,
        attachments: List<ComposerChip>
    ) = sendBotWorkerMessage(botId, workerId, text)

    suspend fun cancelBotWorker(botId: String, workerId: String) {}
    suspend fun resolveBotItem(botId: String, itemId: String, decision: String) {}
    suspend fun changeBotGoal(botId: String, change: BotGoalChange) {}
    suspend fun addBotAutomation(botId: String, draft: BotAutomationDraft): BotAutomation = BotAutomation(
        id = java.util.UUID.randomUUID().toString(),
        trigger = draft.trigger,
        title = draft.title,
        prompt = draft.prompt,
        schedule = draft.schedule,
        cronExpr = draft.cronExpr,
        precheck = draft.precheck,
        silentWhenOK = draft.silentWhenOK,
        enabled = true,
        once = draft.once,
        runAt = draft.runAt,
        eventSource = draft.eventSource,
        eventFilter = draft.eventFilter
    )
    suspend fun updateBotAutomation(botId: String, autoId: String, draft: BotAutomationDraft): BotAutomation = BotAutomation(
        id = autoId,
        trigger = draft.trigger,
        title = draft.title,
        prompt = draft.prompt,
        schedule = draft.schedule,
        cronExpr = draft.cronExpr,
        precheck = draft.precheck,
        silentWhenOK = draft.silentWhenOK,
        enabled = true,
        once = draft.once,
        runAt = draft.runAt,
        eventSource = draft.eventSource,
        eventFilter = draft.eventFilter
    )
    suspend fun deleteBotAutomation(botId: String, autoId: String) {}
    suspend fun toggleBotAutomation(botId: String, autoId: String): Boolean = true
    suspend fun runBotAutomation(botId: String, autoId: String) {}
    suspend fun addBotMemory(botId: String, fact: String): BotMemoryEntry = BotMemoryEntry(java.util.UUID.randomUUID().toString(), "today", fact)
    suspend fun updateBotMemory(botId: String, memId: String, fact: String) {}
    suspend fun forgetBotMemory(botId: String, memId: String) {}
    suspend fun tidyBotMemory(botId: String) {}
    suspend fun undoBotMemoryTidy(botId: String) {}
    suspend fun configureBotConnector(botId: String, connector: BotConnector, secret: String = "") {}
    suspend fun removeBotConnector(botId: String, kind: String, id: String = "") {}
    suspend fun allowBlockedBotSender(botId: String, messageId: String) {}
    suspend fun addBotAllowedUser(botId: String, user: BotAllowedUser) {}
    suspend fun keepOnlyBotOwner(botId: String) {}
    suspend fun createBotGroup(name: String, memberBotIds: List<String>, routingMode: String): BotGroup = BotGroup(
        id = java.util.UUID.randomUUID().toString(),
        name = name,
        memberBotIds = memberBotIds,
        replyMode = routingMode
    )
    suspend fun deleteBotGroup(id: String) {}
    suspend fun sendBotGroupMessage(groupId: String, text: String) {}
    suspend fun sendBotGroupMessageWithAttachments(
        groupId: String,
        text: String,
        attachments: List<ComposerChip>
    ) = sendBotGroupMessage(groupId, text)
}

internal suspend fun CoveBackendClient.devicesAfterPairing(
    current: PairedHostCredentials,
    previous: PairedHostCredentials?
): List<PairedDeviceInfo> {
    val devices = fetchDevices()
    // Older pairings may have no client ID. Only retire the exact local credential on this host.
    if (previous == null || previous.baseURL != current.baseURL || previous.deviceID == current.deviceID ||
        devices.none { it.id == previous.deviceID && !it.isCurrentDevice }
    ) return devices
    return try {
        revokeDevice(previous.deviceID)
        devices.filterNot { it.id == previous.deviceID }
    } catch (e: kotlinx.coroutines.CancellationException) {
        throw e
    } catch (_: Exception) {
        devices
    }
}
