package dev.cove.mobile.store

import android.os.Build
import androidx.compose.ui.graphics.ImageBitmap
import dev.cove.mobile.data.*
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.*
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.io.File
import java.util.UUID

data class ThreadFilesState(
    val path: String = "",
    val entries: List<HostFileEntry> = emptyList(),
    val loading: Boolean = false,
    val error: String? = null
)

data class ThreadFileEditorState(
    val path: String = "",
    val original: HostFileContent? = null,
    val draft: String = "",
    val loading: Boolean = false,
    val saving: Boolean = false,
    val error: String? = null,
    val conflictController: String? = null
) {
    val isDirty: Boolean get() = original != null && draft != original.content
    val isReadOnly: Boolean get() = original?.let { it.binary || it.truncated || it.readOnly } == true
    val isBinary: Boolean get() = original?.binary == true
    val isTruncated: Boolean get() = original?.truncated == true
}

data class CoveUiState(
    val isLiveMode: Boolean = false,
    val isSyncing: Boolean = false,
    val isPairingInProgress: Boolean = false,
    val pairingErrorMessage: String? = null,
    val authExpired: Boolean = false,

    val activeTab: RootTab = RootTab.INBOX,
    val activeThreadId: String? = null,
    val detailTab: DetailTab = DetailTab.CHAT,
    val inboxFilter: InboxFilter = InboxFilter.ALL,

    val host: HostProfile? = null,
    val repos: List<HostRepo> = emptyList(),
    val agents: List<HostAgent> = emptyList(),
    val threads: List<AgentThread> = emptyList(),
    val approvals: List<ApprovalGate> = emptyList(),
    val pairedDevices: List<PairedDeviceInfo> = emptyList(),
    val hostQuota: List<HostQuotaEntry> = emptyList(),
    val hostQuotaLoading: Boolean = false,
    val hostQuotaError: String? = null,
    val hostQuotaSupported: Boolean = true,
    val savedHosts: List<SavedHost> = emptyList(),
    val activeHostId: String? = null,

    // Bots state (`/api/v1/bots/*`)
    val bots: List<BotModel> = emptyList(),
    val botGroups: List<BotGroup> = emptyList(),
    val botGoals: Map<String, BotGoalBoard> = emptyMap(),
    val botModes: Map<String, List<BotPermissionOption>> = emptyMap(),
    val botConnectorStatus: Map<String, String> = emptyMap(),
    val botActiveRuns: List<String> = emptyList(),
    val botRepos: List<String> = emptyList(),
    val botsSupported: Boolean = true,
    val isBotsSyncing: Boolean = false,
    val botsFilter: BotsFilter = BotsFilter.ALL,
    val activeBotRoute: BotRoute? = null,
    val activeWorkerRoute: BotRoute.Worker? = null,
    val workerDiffsById: Map<String, List<DiffFile>> = emptyMap(),
    val loadingWorkerDiffIds: Set<String> = emptySet(),

    val threadDrafts: Map<String, String> = emptyMap(),
    val threadDraftChips: Map<String, List<ComposerChip>> = emptyMap(),
    val botChatDrafts: Map<BotLaneKey, String> = emptyMap(),
    val botGroupDrafts: Map<String, String> = emptyMap(),
    val botWorkerDrafts: Map<BotLaneKey, String> = emptyMap(),
    val botChatAttachments: Map<BotLaneKey, List<ComposerChip>> = emptyMap(),
    val botGroupAttachments: Map<String, List<ComposerChip>> = emptyMap(),
    val botWorkerAttachments: Map<BotLaneKey, List<ComposerChip>> = emptyMap(),
    val sendingBotAttachmentKeys: Set<String> = emptySet(),
    val sendingAttachmentThreadIds: Set<String> = emptySet(),
    val permissionMode: PermissionMode = PermissionMode.HOST,
    val threadPermissionOverrides: Map<String, String> = emptyMap(),
    val taskPermissions: Map<AgentProvider, String> = emptyMap(),
    val diffWrapLines: Boolean = true,
    val selectedDiffFileIdByThread: Map<String, String> = emptyMap(),
    val prDetailsByThread: Map<String, PRDetails> = emptyMap(),
    val loadingPRThreadIds: Set<String> = emptySet(),
    val prErrorByThread: Map<String, String> = emptyMap(),
    val threadFilesByThread: Map<String, ThreadFilesState> = emptyMap(),
    val threadFileEditorsByThread: Map<String, ThreadFileEditorState> = emptyMap(),

    val showTerminals: Boolean = false,
    val terminal: TerminalUiState = TerminalUiState(),

    val showNewTaskSheet: Boolean = false,
    val showQRPairingSheet: Boolean = false,
    val showQuickCreateSheet: Boolean = false,
    val showCreateBotSheet: Boolean = false,
    val showCreateGroupSheet: Boolean = false,
    val toast: ToastBanner? = null,

    val themeMode: AppThemeMode = AppThemeMode.SYSTEM,
    val language: AppLanguage = AppLanguage.SYSTEM,
    val notifyApprovals: Boolean = true,
    val backgroundKeepAlive: Boolean = false,
    val requireBiometrics: Boolean = true,

    val appVersion: String = "0.1.0",
    val updateState: AppUpdateState = AppUpdateState.Idle
) {
    val connectionState: HostConnectionState
        get() {
            val h = host ?: return HostConnectionState.DISCONNECTED
            if (!isLiveMode) return HostConnectionState.DISCONNECTED
            if (!h.isOnline) return HostConnectionState.OFFLINE
            return if (h.sseConnected) HostConnectionState.LIVE else HostConnectionState.RECONNECTING
        }

    val isConnectedOverPlainHttp: Boolean
        get() = host?.tailscaleHost?.let { dev.cove.mobile.data.CoveTransportPolicy.isInsecureHttp(it) } == true

    val supportsBotAttachments: Boolean
        get() = isLiveMode && host?.supportsBotAttachments == true

    val supportsTerminals: Boolean
        get() = isLiveMode && host?.supportsTerminals == true

    val supportsFiles: Boolean
        get() = isLiveMode && host?.supportsFiles == true

    val supportsReviewNotes: Boolean
        get() = isLiveMode && host?.supportsReviewNotes == true

    val pendingApprovals: List<ApprovalGate>
        get() = approvals.filter { it.isPending }

    val runningThreadCount: Int
        get() = threads.count { it.status == ThreadStatus.RUNNING || it.status == ThreadStatus.WAITING }

    val readyThreadCount: Int
        get() = threads.count { it.status == ThreadStatus.READY }

    val filteredActiveThreads: List<AgentThread>
        get() = if (inboxFilter == InboxFilter.READY) emptyList()
        else threads.filter { it.status == ThreadStatus.WAITING || it.status == ThreadStatus.RUNNING }

    val filteredReadyThreads: List<AgentThread>
        get() = if (inboxFilter == InboxFilter.ACTIVE) emptyList()
        else threads.filter { it.status == ThreadStatus.READY }

    val enabledAgents: List<HostAgent>
        get() {
            val en = agents.filter { it.enabled }
            if (en.isNotEmpty()) return en
            if (agents.isNotEmpty()) return agents
            return AgentProvider.entries.map { p ->
                HostAgent(p.apiId, p, p.displayName, p.displayName, true, false, p.defaultModel)
            }
        }

    val composerText: String
        get() = activeThreadId?.let { threadDrafts[it] }.orEmpty()

    val composerChips: List<ComposerChip>
        get() = activeThreadId?.let { threadDraftChips[it] }.orEmpty()

    fun composerTextFor(threadId: String): String = threadDrafts[threadId].orEmpty()

    fun chipsFor(threadId: String): List<ComposerChip> = threadDraftChips[threadId].orEmpty()

    fun botChatDraft(botId: String, chatId: String): String = botChatDrafts[BotLaneKey(botId, chatId)].orEmpty()

    fun botGroupDraft(groupId: String): String = botGroupDrafts[groupId].orEmpty()

    fun botWorkerDraft(botId: String, workerId: String): String = botWorkerDrafts[BotLaneKey(botId, workerId)].orEmpty()

    fun permissionChoices(provider: AgentProvider, legacy: Boolean = false): List<PermissionMode> {
        val choices = agents.firstOrNull { it.provider == provider }?.permissions
        if (choices != null) return listOf(PermissionMode.HOST) + choices
        // Older hosts only understand the legacy composer options.
        return if (legacy) PermissionMode.entries else listOf(PermissionMode.HOST)
    }

    fun permissionSelection(provider: AgentProvider): PermissionMode {
        val choices = permissionChoices(provider)
        return choices.firstOrNull { it.key == taskPermissions[provider] } ?: PermissionMode.HOST
    }

    fun composerChoices(thread: AgentThread): List<PermissionMode> =
        thread.permissions?.let { listOf(PermissionMode.HOST) + it }
            ?: permissionChoices(thread.provider, legacy = true)

    fun composerPermission(thread: AgentThread): PermissionMode {
        val choices = composerChoices(thread)
        if (choices == PermissionMode.entries) return permissionMode
        val override = threadPermissionOverrides[thread.id]
        return choices.firstOrNull { it.key == override } ?: PermissionMode.HOST
    }

    fun thread(id: String): AgentThread? = threads.firstOrNull { it.id == id }

    fun approvalsFor(threadId: String): List<ApprovalGate> = approvals.filter { it.threadID == threadId }

    fun modelsFor(provider: AgentProvider): List<HostModelOption> {
        val m = agents.firstOrNull { it.provider == provider }?.models
        return if (!m.isNullOrEmpty()) m else listOf(HostModelOption("", "Default (CLI)"))
    }

    fun selectedDiffFile(thread: AgentThread): DiffFile? {
        val saved = selectedDiffFileIdByThread[thread.id]
        return thread.diffs.firstOrNull { it.id == saved } ?: thread.diffs.firstOrNull()
    }

    // Bots computed queries
    val allPendingBotItems: List<BotPendingItemRef>
        get() = bots.flatMap { bot -> bot.pendingItems.map { BotPendingItemRef(bot, it) } }

    val totalInboxPendingCount: Int
        get() = pendingApprovals.size + allPendingBotItems.size

    val botsWithNeedsYouCount: Int
        get() = bots.count { it.pendingItems.isNotEmpty() }

    val runningBotCount: Int
        get() = bots.count { isBotRunning(it) }

    val filteredBots: List<BotModel>
        get() = when (botsFilter) {
            BotsFilter.ALL -> bots
            BotsFilter.NEEDS_YOU -> bots.filter { it.pendingItems.isNotEmpty() }
            BotsFilter.RUNNING -> bots.filter { isBotRunning(it) }
        }

    val availableBotRepos: List<String>
        get() = (botRepos + repos.map { it.name }).filter { it.isNotBlank() }.distinct()

    fun bot(id: String): BotModel? = bots.firstOrNull { it.id == id }
    fun botGroup(id: String): BotGroup? = botGroups.firstOrNull { it.id == id }
    fun goalBoard(botId: String): BotGoalBoard = botGoals[botId] ?: BotGoalBoard()

    fun permissionOptions(bot: BotModel, l10n: CoveL10n): List<BotPermissionOption> {
        val native = botModes["${bot.id}::${bot.provider}"]
        if (!native.isNullOrEmpty()) return native
        return listOf(
            BotPermissionOption("Ask for approval", l10n.t("bots.perm.ask")),
            BotPermissionOption("Accept edits", l10n.t("bots.perm.acceptEdits")),
            BotPermissionOption("Approve for me", l10n.t("bots.perm.approveForMe")),
            BotPermissionOption("Full access", l10n.t("bots.perm.fullAccess"), danger = true)
        )
    }

    fun permissionDisplayLabel(option: BotPermissionOption, l10n: CoveL10n): String {
        if (option.label.isNotEmpty()) return option.label
        if (option.labelKey.isNotEmpty()) {
            val localized = l10n.t(option.labelKey)
            if (localized != option.labelKey) return localized
        }
        return when (option.id) {
            "Ask for approval" -> l10n.t("bots.perm.ask")
            "Accept edits" -> l10n.t("bots.perm.acceptEdits")
            "Approve for me" -> l10n.t("bots.perm.approveForMe")
            "Full access" -> l10n.t("bots.perm.fullAccess")
            else -> option.id
        }
    }

    /** Host wire keys are `botId:connectorId` (new) and `botId:kind` (legacy). */
    private fun connectorStatusKeys(botId: String, kind: String, id: String): List<String> {
        val trimmedId = id.trim()
        return if (trimmedId.isNotEmpty()) listOf("$botId:$trimmedId", "$botId:$kind") else listOf("$botId:$kind")
    }

    fun connectorStatusMessage(botId: String, kind: String, id: String = ""): String? {
        for (key in connectorStatusKeys(botId, kind, id)) {
            botConnectorStatus[key]?.trim()?.ifEmpty { null }?.let { return it }
        }
        return null
    }

    fun isBotRunning(bot: BotModel): Boolean {
        if (bot.paused) return false
        val chatPrefix = "chat:${bot.id}:"
        if (botActiveRuns.any { it.startsWith(chatPrefix) || it.endsWith(":${bot.id}") }) return true
        if (bot.workers.any { it.status == "running" || "wk:${it.id}" in botActiveRuns }) return true
        if (bot.chats.any { ch -> ch.messages.any { it.streaming } }) return true
        if (botGoals[bot.id]?.goals?.any { it.runId.isNotEmpty() } == true) return true
        return false
    }

    fun isBotChatStreaming(botId: String, chatId: String): Boolean {
        if ("chat:$botId:$chatId" in botActiveRuns) return true
        return bot(botId)?.chats?.firstOrNull { it.id == chatId }?.messages?.any { it.streaming } == true
    }

    fun isBotWorkerStreaming(botId: String, workerId: String): Boolean {
        if ("wk:$workerId" in botActiveRuns) return true
        return bot(botId)?.workers?.firstOrNull { it.id == workerId }?.messages?.any { it.streaming } == true
    }
}

class CoveStore(
    internal var client: CoveBackendClient? = null,
    private val prefs: CovePrefsStore = InMemoryPrefsStore(),
    internal val authenticator: CoveBiometricAuthenticator,
    internal val notifier: CoveNotifier = NoOpNotifier(),
    private val updater: CoveAppUpdater = CoveAppUpdater(),
    private val appVersion: String = "0.1.0",
    private val updatesDirProvider: () -> java.io.File = { java.io.File(System.getProperty("java.io.tmpdir"), "cove-updates") },
    private val imageCacheDirProvider: () -> java.io.File? = { null },
    private val l10nFactory: (AppLanguage) -> CoveL10n,
    internal val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate),
    private val onKeepAliveChanged: ((dev.cove.mobile.service.KeepAliveSnapshot) -> Unit)? = null,
    private val hostClientFactory: ((PairedHostCredentials, () -> CoveL10n) -> CoveBackendClient)? = null
) {
    internal val imageCache = BoundedImageCache<ImageBitmap> { bitmap ->
        (bitmap.width * bitmap.height * 4).coerceAtLeast(1)
    }
    internal val diskImageCache = DiskImageCache(imageCacheDirProvider)

    internal suspend fun fetchMessageImage(threadID: String, messageID: String, image: ChatImage): ByteArray? =
        (client as? LiveCoveServeClient)?.fetchMessageImage(threadID, messageID, image)

    internal suspend fun fetchBotAttachmentImage(url: String): ByteArray? =
        (client as? LiveCoveServeClient)?.fetchBotAttachmentImage(url)

    internal suspend fun downloadMessageFile(
        threadID: String,
        messageID: String,
        file: ChatFile,
        cacheDir: File
    ): File {
        val live = client as? LiveCoveServeClient ?: throw java.io.IOException("File unavailable")
        return live.downloadMessageFile(threadID, messageID, file, cacheDir)
    }

    internal suspend fun downloadBotAttachment(attachment: BotAttachment, cacheDir: File): File {
        val live = client as? LiveCoveServeClient ?: throw java.io.IOException("Attachment unavailable")
        return live.downloadBotAttachment(attachment, cacheDir)
    }

    internal fun cachedMessageImage(threadID: String, messageID: String, image: ChatImage): ImageBitmap? =
        imageCache.get(chatImageCacheKey(threadID, messageID, image))

    internal fun cachedBotAttachmentImage(url: String): ImageBitmap? =
        imageCache.get("bot-attachment:$url")

    internal suspend fun loadMessageImage(threadID: String, messageID: String, image: ChatImage): ImageBitmap? {
        val key = chatImageCacheKey(threadID, messageID, image)
        return imageCache.getOrLoad(key) {
            val diskBytes = withContext(Dispatchers.IO) { diskImageCache.read(key) }
            if (diskBytes != null) {
                val decoded = withContext(Dispatchers.Default) { decodeChatImageBitmap(diskBytes) }
                if (decoded != null) return@getOrLoad decoded
            }
            val bytes = fetchMessageImage(threadID, messageID, image) ?: return@getOrLoad null
            val decoded = withContext(Dispatchers.Default) { decodeChatImageBitmap(bytes) }
            if (decoded != null) {
                withContext(Dispatchers.IO) { diskImageCache.write(key, bytes) }
            }
            decoded
        }
    }

    internal suspend fun loadBotAttachmentImage(url: String): ImageBitmap? {
        val key = "bot-attachment:$url"
        return imageCache.getOrLoad(key) {
            val diskBytes = withContext(Dispatchers.IO) { diskImageCache.read(key) }
            if (diskBytes != null) {
                val decoded = withContext(Dispatchers.Default) { decodeChatImageBitmap(diskBytes) }
                if (decoded != null) return@getOrLoad decoded
            }
            val bytes = fetchBotAttachmentImage(url) ?: return@getOrLoad null
            val decoded = withContext(Dispatchers.Default) { decodeChatImageBitmap(bytes) }
            if (decoded != null) {
                withContext(Dispatchers.IO) { diskImageCache.write(key, bytes) }
            }
            decoded
        }
    }

    private var liveClient: LiveCoveServeClient? = null
    internal var terminalSocket: TerminalSocketHandle? = null
    internal var terminalConnectionSeq: Long = 0L
    internal val terminalBuffers = mutableMapOf<String, TerminalBuffer>()
    private var sseJob: Job? = null
    private var sseSyncJob: Job? = null
    internal var botsSseJob: Job? = null
    internal var botsSseSyncJob: Job? = null
    @Volatile internal var pendingBotsSseRefresh: Boolean = false
    internal var lastBotsEventSeq: Long = 0L
    internal var knownPendingBotItemIds: Set<String> = emptySet()
    internal var hasLoadedBotsSnapshotOnce: Boolean = false
    private var toastJob: Job? = null
    private var lastEventSeq: Long = 0L

    var inForeground = false
    @Volatile private var pendingThreadSync = false
    @Volatile private var pendingSnapshotSync = false
    @Volatile private var pendingDiffSync = false
    @Volatile private var pendingApprovalNotification = false
    internal var hasLoadedSnapshotOnce: Boolean = false
    internal var pendingDeepLink: String? = null
    private val pendingFinishedThreadIds = java.util.Collections.synchronizedSet(mutableSetOf<String>())
    private val pendingAckThreadIds = java.util.Collections.synchronizedSet(mutableSetOf<String>())
    private val notifiedApprovalIds = mutableSetOf<String>()
    private val json = Json { ignoreUnknownKeys = true }

    internal val _state = MutableStateFlow(
        CoveUiState(
            isLiveMode = client != null,
            themeMode = prefs.themeMode,
            language = prefs.language,
            notifyApprovals = prefs.notifyApprovals,
            backgroundKeepAlive = prefs.backgroundKeepAlive,
            requireBiometrics = prefs.requireBiometrics,
            permissionMode = prefs.permissionMode,
            taskPermissions = AgentProvider.entries.mapNotNull { provider ->
                prefs.taskPermission(provider)?.let { provider to it }
            }.toMap(),
            appVersion = appVersion
        )
    )
    val state: StateFlow<CoveUiState> = _state.asStateFlow()

    val l10n: CoveL10n
        get() = l10nFactory(_state.value.language)

    suspend fun bootstrap() {
        var reportedStorageFailure = false
        val savedHosts = runCatching { prefs.loadSavedHosts() }
            .onFailure { e ->
                reportedStorageFailure = true
                showToast(l10n.t("error.storageReadFailed"), e.message.orEmpty())
            }
            .getOrDefault(emptyList())
        val saved = runCatching { prefs.loadCredentials() }
            .onFailure { e ->
                if (!reportedStorageFailure) {
                    reportedStorageFailure = true
                    showToast(l10n.t("error.storageReadFailed"), e.message.orEmpty())
                }
            }
            .getOrNull()
        val storedActive = runCatching { prefs.loadActiveHostId() }.getOrNull()
        val activeId = storedActive ?: saved?.let(::savedHostId)
        _state.update {
            it.copy(
                savedHosts = savedHosts,
                activeHostId = if (saved != null) activeId else null
            )
        }
        if (client == null && saved != null) {
            runCatching { buildHostClient(saved) }.getOrNull()?.let { (backend, live) ->
                attachHostClient(backend, live, saved.baseURL)
            }
        }
        if (client != null) {
            refreshSnapshot(silent = true, forceDiffs = false)
            refreshBotsSnapshot(silent = true)
            refreshDevices()
        }
        consumePendingDeepLink()
    }

    private fun loadSavedHostsSafe(): List<SavedHost> =
        runCatching { prefs.loadSavedHosts() }.getOrDefault(emptyList())

    private fun loadActiveHostIdSafe(): String? =
        runCatching { prefs.loadActiveHostId() }.getOrNull()

    private fun buildHostClient(creds: PairedHostCredentials): Pair<CoveBackendClient, LiveCoveServeClient?> {
        val factory = hostClientFactory
        if (factory != null) return factory(creds, { l10n }) to null
        val live = LiveCoveServeClient(creds, l10nProvider = { l10n })
        return live to live
    }

    private fun attachHostClient(backend: CoveBackendClient, live: LiveCoveServeClient?, baseURL: String) {
        val previousBase = (client as? LiveCoveServeClient)?.credentials?.baseURL
        if (previousBase != null && previousBase != baseURL) {
            imageCache.clear()
        }
        diskImageCache.setHostScope(baseURL)
        liveClient = live
        client = backend
        _state.update { it.copy(isLiveMode = true, botsSupported = true, authExpired = false, pairingErrorMessage = null) }
        if (live != null) {
            startSSELoop(live)
            startBotsSSELoop(live)
        }
    }

    suspend fun refreshSnapshot(silent: Boolean = false, forceDiffs: Boolean = false) {
        val activeClient = client ?: return
        _state.update { it.copy(isSyncing = true) }
        try {
            val snap = activeClient.fetchSnapshot(refreshDiffs = forceDiffs)
            _state.update { cur ->
                val history = cur.host?.latencyHistory.orEmpty().toMutableList()
                if (history.size >= 10) history.removeAt(0)
                history.add(snap.host.latencyMs.toDouble())
                val updatedHost = snap.host.copy(
                    latencyHistory = history,
                    sseConnected = if (liveClient != null) (cur.host?.sseConnected ?: false) else snap.host.sseConnected
                )
                val existingById = cur.threads.associateBy { it.id }
                val mergedThreads = snap.threads.map { incoming ->
                    val prev = existingById[incoming.id]
                    if (prev != null) {
                        incoming.copy(
                            messages = if (incoming.messages.isEmpty()) prev.messages else incoming.messages,
                            queuedMessages = incoming.queuedMessages ?: prev.queuedMessages,
                            diffs = if (incoming.diffs.all { it.lines.isEmpty() } && prev.diffs.isNotEmpty()) prev.diffs else incoming.diffs
                        )
                    } else incoming
                }
                cur.copy(
                    isSyncing = false,
                    authExpired = false,
                    host = updatedHost,
                    repos = snap.repos,
                    agents = snap.agents,
                    threads = mergedThreads,
                    approvals = snap.approvals
                )
            }
            hasLoadedSnapshotOnce = true
            syncKeepAlive()
            if (!silent) {
                val h = _state.value.host
                if (h != null) {
                    showToast(l10n.t("toast.syncedTitle"), "${h.name} · ${h.latencyMs}ms")
                }
            }
            consumePendingDeepLink()
        } catch (_: CoveRemoteException.Unauthorized) {
            handleUnauthorized(cancelMainSse = true)
        } catch (_: Exception) {
            _state.update { cur ->
                cur.copy(
                    isSyncing = false,
                    host = cur.host?.copy(isOnline = false, sseConnected = false)
                )
            }
            if (!silent) {
                showToast(l10n.t("toast.connectFailTitle"), l10n.t("toast.connectFailDesc"))
            }
        }
    }

    suspend fun reconnectNow() {
        _state.update { it.copy(authExpired = false) }
        liveClient?.let {
            startSSELoop(it)
            startBotsSSELoop(it)
        }
        refreshSnapshot(silent = false)
        refreshBotsSnapshot(silent = true)
        _state.value.activeThreadId?.let { loadThreadDetailIfLive(it) }
    }

    suspend fun onForegroundResume() {
        if (!_state.value.isLiveMode) return
        refreshSnapshot(silent = true)
        refreshBotsSnapshot(silent = true)
        // Returning to an already-open thread clears background-generated unread markers.
        _state.value.activeThreadId?.let { loadThreadDetailIfLive(it, opened = true) }
    }

    internal fun handleUnauthorized(cancelMainSse: Boolean = true) {
        if (cancelMainSse) sseJob?.cancel()
        sseJob = null
        botsSseJob?.cancel()
        botsSseJob = null
        var wasExpired = false
        _state.update { cur ->
            wasExpired = cur.authExpired
            cur.copy(
                isSyncing = false,
                authExpired = true,
                host = cur.host?.copy(isOnline = false, sseConnected = false),
                pairingErrorMessage = l10n.t("toast.authExpiredDesc")
            )
        }
        if (!wasExpired) {
            showToast(l10n.t("toast.authExpiredTitle"), l10n.t("toast.authExpiredDesc"))
        }
    }

    internal fun startSSELoop(live: LiveCoveServeClient) {
        sseJob?.cancel()
        sseJob = scope.launch {
            var backoffMs = 500L
            while (isActive) {
                try {
                    live.streamEvents(sinceSeq = lastEventSeq) {
                        _state.update { cur ->
                            cur.copy(host = cur.host?.copy(sseConnected = true, isOnline = true))
                        }
                    }.collect { frame ->
                        backoffMs = 500L
                        _state.update { cur ->
                            cur.copy(host = cur.host?.copy(sseConnected = true, isOnline = true))
                        }
                        if (frame.seq > lastEventSeq) lastEventSeq = frame.seq
                        handleSSEFrame(frame)
                    }
                    _state.update { cur -> cur.copy(host = cur.host?.copy(sseConnected = false)) }
                } catch (_: CancellationException) {
                    break
                } catch (_: CoveRemoteException.Unauthorized) {
                    handleUnauthorized(cancelMainSse = false)
                    break
                } catch (_: Exception) {
                    _state.update { cur -> cur.copy(host = cur.host?.copy(sseConnected = false)) }
                }
                delay(backoffMs)
                backoffMs = (backoffMs * 2).coerceAtMost(5000L)
            }
        }
    }

    internal fun handleSSEFrame(frame: CoveSSEFrame) {
        pendingThreadSync = true
        val isLightDelta = frame.event == "message.delta"
        if (!isLightDelta || _state.value.activeThreadId == null) {
            pendingSnapshotSync = true
        }
        if (frame.event == "diff.updated" || frame.event == "thread.finished" || frame.event == "resync_required") {
            pendingDiffSync = true
        }
        if (frame.event == "approval.requested") {
            pendingApprovalNotification = true
        }
        if (frame.event == "thread.finished") {
            extractSSEThreadId(frame.data)?.let { pendingFinishedThreadIds.add(it) }
        }
        if (frame.event == "thread.finished" || frame.event == "approval.requested" || frame.event == "question.updated") {
            val eventTid = extractSSEThreadId(frame.data)
            if (eventTid != null && inForeground && _state.value.activeThreadId == eventTid) {
                // Track foreground completion/input events explicitly so a coalesced
                // refreshSnapshot updating thread.status first cannot suppress unread clearing.
                pendingAckThreadIds.add(eventTid)
            }
        }

        if (sseSyncJob?.isActive == true) return
        sseSyncJob = scope.launch {
            try {
                do {
                    val needThread = pendingThreadSync
                    val needSnap = pendingSnapshotSync
                    val needDiffs = pendingDiffSync
                    val needApprovalNotif = pendingApprovalNotification
                    val finishedIds = synchronized(pendingFinishedThreadIds) {
                        val copy = pendingFinishedThreadIds.toList()
                        pendingFinishedThreadIds.clear()
                        copy
                    }
                    pendingThreadSync = false
                    pendingSnapshotSync = false
                    pendingDiffSync = false
                    pendingApprovalNotification = false

                    val openId = _state.value.activeThreadId
                    if (needThread && openId != null) {
                        val ack = pendingAckThreadIds.remove(openId)
                        if (needDiffs) loadThreadDetailIfLive(openId, opened = ack)
                        else loadThreadMessagesOnlyIfLive(openId, opened = ack)
                    }
                    if (needSnap) {
                        refreshSnapshot(silent = true)
                    }

                    if (_state.value.notifyApprovals) {
                        if (needApprovalNotif) {
                            for (gate in _state.value.pendingApprovals) {
                                if (notifiedApprovalIds.add(gate.id)) {
                                    notifier.notify(
                                        id = gate.id.hashCode(),
                                        title = "${gate.provider.displayName} · ${gate.toolName}",
                                        body = "$ ${gate.command}",
                                        threadId = gate.threadID
                                    )
                                }
                            }
                        }
                        for (finishedTid in finishedIds) {
                            if (_state.value.activeThreadId != finishedTid) {
                                val th = _state.value.thread(finishedTid)
                                if (th != null) {
                                    notifier.notify(
                                        id = finishedTid.hashCode(),
                                        title = l10n.tf("notif.finishedTitle", mapOf("title" to th.title)),
                                        body = th.snippet.ifBlank { l10n.t("notif.finishedBody") },
                                        threadId = finishedTid
                                    )
                                }
                            }
                        }
                    }

                    if (pendingThreadSync || pendingSnapshotSync || pendingDiffSync || pendingApprovalNotification || pendingFinishedThreadIds.isNotEmpty()) {
                        delay(50)
                    }
                } while (isActive && (pendingThreadSync || pendingSnapshotSync || pendingDiffSync || pendingApprovalNotification || pendingFinishedThreadIds.isNotEmpty()))
            } finally {
                sseSyncJob = null
            }
        }
    }

    private fun extractSSEThreadId(raw: String): String? = runCatching {
        val obj = json.parseToJsonElement(raw).jsonObject
        obj["thread_id"]?.jsonPrimitive?.content ?: obj["id"]?.jsonPrimitive?.content
    }.getOrNull()

    private suspend fun loadThreadMessagesOnlyIfLive(id: String, opened: Boolean = false) {
        val activeClient = client ?: return
        val full = runCatching { activeClient.fetchThread(id) }.getOrNull() ?: return
        val previousStatus = _state.value.thread(id)?.status
        _state.update { cur ->
            val updated = cur.threads.map { existing ->
                if (existing.id != id) existing
                else full.copy(
                    diffs = if (full.diffs.all { it.lines.isEmpty() } && existing.diffs.isNotEmpty()) existing.diffs else full.diffs
                )
            }
            cur.copy(threads = updated)
        }
        acknowledgeUnread(full, previousStatus, opened)
    }

    suspend fun loadThreadDetailIfLive(id: String, opened: Boolean = false) {
        val activeClient = client ?: return
        val full = runCatching { activeClient.fetchThread(id) }.getOrNull() ?: return
        val diffs = runCatching { activeClient.fetchThreadDiffs(id) }.getOrNull()
        val merged = if (diffs != null) {
            full.copy(
                diffs = diffs,
                added = diffs.sumOf { it.added },
                deleted = diffs.sumOf { it.deleted }
            )
        } else full
        val previousStatus = _state.value.thread(id)?.status
        _state.update { cur ->
            cur.copy(threads = cur.threads.map { if (it.id == id) merged else it })
        }
        acknowledgeUnread(merged, previousStatus, opened)
    }

    private suspend fun acknowledgeUnread(thread: AgentThread, previousStatus: ThreadStatus?, opened: Boolean = false) {
        val justFinished = previousStatus != null && previousStatus != ThreadStatus.READY && thread.status == ThreadStatus.READY
        if ((opened || justFinished) && thread.unread && inForeground && _state.value.activeThreadId == thread.id) {
            setThreadUnread(thread.id, false)
        }
    }

    // MARK: - Navigation & Deep Links

    fun setActiveTab(tab: RootTab) = _state.update { it.copy(activeTab = tab) }
    fun setInboxFilter(filter: InboxFilter) = _state.update { it.copy(inboxFilter = filter) }
    fun setDetailTab(tab: DetailTab) = _state.update { it.copy(detailTab = tab) }
    fun setShowNewTaskSheet(show: Boolean) = _state.update { it.copy(showNewTaskSheet = show) }
    fun setShowQRPairingSheet(show: Boolean) = _state.update { it.copy(showQRPairingSheet = show, pairingErrorMessage = if (show) null else it.pairingErrorMessage) }
    fun setComposerText(text: String) {
        val tid = _state.value.activeThreadId ?: return
        setComposerText(tid, text)
    }

    fun setComposerText(threadId: String, text: String) {
        _state.update { cur ->
            val nextDrafts = if (text.isEmpty()) cur.threadDrafts - threadId else cur.threadDrafts + (threadId to text)
            cur.copy(threadDrafts = nextDrafts)
        }
    }
    fun toggleDiffWrapLines() = _state.update { it.copy(diffWrapLines = !it.diffWrapLines) }
    fun selectDiffFile(threadId: String, fileId: String) = _state.update {
        it.copy(selectedDiffFileIdByThread = it.selectedDiffFileIdByThread + (threadId to fileId))
    }

    suspend fun setThreadUnread(id: String, unread: Boolean) {
        val previous = _state.value.thread(id)?.unread ?: false
        setThreadUnread(id, unread, rollbackTo = previous)
    }

    private suspend fun setThreadUnread(id: String, unread: Boolean, rollbackTo: Boolean) {
        val live = client as? LiveCoveServeClient ?: return
        _state.update { cur ->
            cur.copy(threads = cur.threads.map { if (it.id == id) it.copy(unread = unread) else it })
        }
        try {
            live.setThreadUnread(id, unread)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { if (it.id == id) it.copy(unread = rollbackTo) else it })
            }
            showToast(l10n.t("inbox.readStateFailed"), formatRemoteError(e, l10n))
        }
    }

    fun openThread(id: String, tab: DetailTab = DetailTab.CHAT) {
        val wasUnread = _state.value.isLiveMode && _state.value.thread(id)?.unread == true
        _state.update { cur ->
            cur.copy(
                activeThreadId = id,
                detailTab = tab,
                threads = if (wasUnread) {
                    cur.threads.map { if (it.id == id) it.copy(unread = false) else it }
                } else cur.threads
            )
        }
        if (_state.value.isLiveMode) {
            scope.launch {
                // Clear unread before fetching detail so quickly peeking and backing out
                // still marks the thread read and the subsequent fetch sees unread=false.
                if (wasUnread) {
                    setThreadUnread(id, false, rollbackTo = true)
                }
                loadThreadDetailIfLive(id, opened = true)
            }
        }
    }

    fun closeThread() {
        _state.update { it.copy(activeThreadId = null) }
    }

    fun handleDeepLink(rawUri: String) {
        val uri = runCatching { java.net.URI(rawUri.trim()) }.getOrNull() ?: return
        if (!uri.scheme.equals("cove", ignoreCase = true)) return
        val host = uri.host?.lowercase().orEmpty()
        val path = uri.path.orEmpty()
        val rawQuery = uri.rawQuery.orEmpty()
        when (host) {
            "pair" -> {
                pendingDeepLink = null
                _state.update { it.copy(activeTab = RootTab.HOST) }
                scope.launch { pairHost(rawUri) }
            }
            "thread" -> {
                val tid = path.trim('/').substringBefore('/').trim()
                if (tid.isEmpty()) return
                val params = parseQueryParams(rawQuery)
                val wantDiff = params["tab"].equals("diff", ignoreCase = true)
                if (_state.value.thread(tid) != null) {
                    pendingDeepLink = null
                    _state.update { it.copy(activeTab = RootTab.INBOX) }
                    openThread(tid, if (wantDiff) DetailTab.DIFF else DetailTab.CHAT)
                } else if (!hasLoadedSnapshotOnce) {
                    pendingDeepLink = rawUri
                }
            }
            "tab" -> {
                pendingDeepLink = null
                val tabName = path.trim('/').substringBefore('/').lowercase()
                val target = when (tabName) {
                    "projects" -> RootTab.PROJECTS
                    "bots" -> RootTab.BOTS
                    "host" -> RootTab.HOST
                    else -> RootTab.INBOX
                }
                _state.update {
                    it.copy(
                        activeThreadId = null,
                        activeBotRoute = null,
                        activeWorkerRoute = null,
                        activeTab = target
                    )
                }
            }
        }
    }

    internal fun consumePendingDeepLink() {
        val pending = pendingDeepLink ?: return
        pendingDeepLink = null
        val uri = runCatching { java.net.URI(pending.trim()) }.getOrNull() ?: return
        if (uri.scheme.equals("cove", ignoreCase = true) && uri.host.equals("thread", ignoreCase = true)) {
            val tid = uri.path.orEmpty().trim('/').substringBefore('/').trim()
            if (tid.isNotEmpty() && _state.value.thread(tid) != null) {
                handleDeepLink(pending)
            }
        } else {
            handleDeepLink(pending)
        }
    }

    private fun parseQueryParams(rawQuery: String): Map<String, String> {
        if (rawQuery.isEmpty()) return emptyMap()
        val result = mutableMapOf<String, String>()
        for (part in rawQuery.split('&')) {
            val eq = part.indexOf('=')
            if (eq <= 0) continue
            val k = runCatching { java.net.URLDecoder.decode(part.substring(0, eq), "UTF-8") }.getOrNull() ?: continue
            val v = runCatching { java.net.URLDecoder.decode(part.substring(eq + 1), "UTF-8") }.getOrNull() ?: continue
            result[k] = v
        }
        return result
    }

    // MARK: - Settings

    fun setThemeMode(mode: AppThemeMode) {
        prefs.themeMode = mode
        _state.update { it.copy(themeMode = mode) }
    }

    fun setLanguage(lang: AppLanguage) {
        prefs.language = lang
        _state.update { it.copy(language = lang) }
    }

    fun setNotifyApprovals(enabled: Boolean) {
        prefs.notifyApprovals = enabled
        _state.update { it.copy(notifyApprovals = enabled) }
    }

    fun setBackgroundKeepAlive(enabled: Boolean) {
        prefs.backgroundKeepAlive = enabled
        _state.update { it.copy(backgroundKeepAlive = enabled) }
        syncKeepAlive()
    }

    internal fun syncKeepAlive() {
        val cb = onKeepAliveChanged ?: return
        val cur = _state.value
        val running = cur.runningThreadCount + cur.runningBotCount
        val pending = cur.pendingApprovals.size + cur.allPendingBotItems.size
        val active = dev.cove.mobile.service.shouldRunKeepAlive(
            isLiveMode = cur.isLiveMode,
            userEnabled = cur.backgroundKeepAlive,
            runningCount = running,
            pendingApprovalCount = pending
        )
        val title = cur.host?.name?.ifBlank { null } ?: l10n.t("keepAlive.title")
        val body = if (running > 0 || pending > 0) {
            l10n.tf("keepAlive.runningBody", mapOf("running" to "$running", "pending" to "$pending"))
        } else {
            l10n.t("keepAlive.idleBody")
        }
        cb(dev.cove.mobile.service.KeepAliveSnapshot(active = active, title = title, body = body))
    }

    fun setRequireBiometrics(enabled: Boolean) {
        prefs.requireBiometrics = enabled
        _state.update { it.copy(requireBiometrics = enabled) }
    }

    fun setPermissionMode(mode: PermissionMode) {
        prefs.permissionMode = mode
        _state.update { it.copy(permissionMode = mode) }
    }

    // MARK: - Directory & Repo Registration

    suspend fun listDirectory(path: String = ""): HostDirListing {
        val activeClient = client ?: throw CoveRemoteException.NotConnected()
        return activeClient.listDirectory(path)
    }

    suspend fun registerRepo(path: String): HostRepo {
        val activeClient = client ?: throw CoveRemoteException.NotConnected()
        val repo = activeClient.registerRepo(path)
        _state.update { cur ->
            if (cur.repos.any { it.path == repo.path }) cur else cur.copy(repos = cur.repos + repo)
        }
        return repo
    }

    // MARK: - Approvals (with Biometric Guard)

    suspend fun resolveApprovalWithAuth(id: String, decision: ApprovalDecision) {
        if (_state.value.requireBiometrics && decision != ApprovalDecision.DENIED) {
            val ok = authenticator.authenticate(l10n.t("toast.authCancelledTitle"), l10n.t("auth.reasonApproval"))
            if (!ok) {
                showToast(l10n.t("toast.authCancelledTitle"), l10n.t("toast.authCancelledDesc"))
                return
            }
        }
        resolveApproval(id, decision)
    }

    fun resolveApproval(id: String, decision: ApprovalDecision) {
        val gate = _state.value.approvals.firstOrNull { it.id == id } ?: return
        val prevThread = _state.value.thread(gate.threadID)
        val allowed = decision != ApprovalDecision.DENIED
        _state.update { cur ->
            cur.copy(
                approvals = cur.approvals.map { if (it.id == id) it.copy(decision = decision) else it },
                threads = cur.threads.map { th ->
                    if (th.id != gate.threadID) th
                    else th.copy(
                        status = if (allowed) ThreadStatus.RUNNING else ThreadStatus.READY,
                        snippet = if (allowed) l10n.t("toast.approvalResumed") else l10n.t("toast.approvalPaused")
                    )
                }
            )
        }
        val title = when (decision) {
            ApprovalDecision.ALWAYS_ALLOWED -> l10n.t("toast.approvalAlways")
            ApprovalDecision.APPROVED -> l10n.t("toast.approvalAllowed")
            ApprovalDecision.DENIED -> l10n.t("toast.approvalDenied")
        }
        showToast(title, if (allowed) l10n.t("toast.approvalResumed") else l10n.t("toast.approvalPaused"))
        client?.let { activeClient ->
            scope.launch {
                try {
                    activeClient.resolveApproval(id, decision)
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    _state.update { cur ->
                        cur.copy(
                            approvals = cur.approvals.map { if (it.id == id) gate else it },
                            threads = if (prevThread == null) cur.threads else cur.threads.map { th ->
                                if (th.id == prevThread.id) th.copy(status = prevThread.status, snippet = prevThread.snippet) else th
                            }
                        )
                    }
                    showToast(l10n.t("toast.sendFailTitle"), formatRemoteError(e, l10n))
                }
            }
        }
    }

    // MARK: - Composer, Chips, Stop, Model Switch, Delete

    fun quoteFileInChat(file: DiffFile, threadId: String? = null) {
        val tid = threadId ?: _state.value.activeThreadId ?: return
        _state.update { cur ->
            val existing = cur.threadDraftChips[tid].orEmpty()
            val exists = existing.any { it.label == file.path && it.kind == ComposerChip.Kind.FILE && it.attachmentData == null }
            val nextChips = if (exists) existing else existing + ComposerChip(
                label = file.path,
                kind = ComposerChip.Kind.FILE,
                attachmentThreadId = tid
            )
            cur.copy(threadDraftChips = cur.threadDraftChips + (tid to nextChips), detailTab = DetailTab.CHAT)
        }
        showToast(l10n.t("toast.quotedTitle"), l10n.tf("toast.quotedDesc", mapOf("path" to file.path)))
    }

    fun addAttachment(threadId: String, name: String, data: ByteArray, isImage: Boolean) {
        val state = _state.value
        if (state.activeThreadId != threadId || threadId in state.sendingAttachmentThreadIds) return
        val uploads = state.chipsFor(threadId).mapNotNull { it.attachmentData }
        if (data.isEmpty() || uploads.size >= 10 || data.size + uploads.sumOf { it.size } > ComposerChip.MAX_ATTACHMENT_BYTES) {
            showToast(l10n.t("detail.attach"), l10n.t("detail.attachmentLimit"))
            return
        }
        val chip = ComposerChip(
            label = name,
            kind = if (isImage) ComposerChip.Kind.IMAGE else ComposerChip.Kind.FILE,
            attachmentData = data,
            attachmentThreadId = threadId
        )
        _state.update { cur ->
            val existing = cur.threadDraftChips[threadId].orEmpty()
            cur.copy(threadDraftChips = cur.threadDraftChips + (threadId to (existing + chip)))
        }
    }

    fun removeChip(id: String, threadId: String? = null) {
        val tid = threadId ?: _state.value.activeThreadId ?: return
        _state.update { cur ->
            val next = cur.threadDraftChips[tid].orEmpty().filterNot { it.id == id }
            cur.copy(
                threadDraftChips = if (next.isEmpty()) cur.threadDraftChips - tid else cur.threadDraftChips + (tid to next)
            )
        }
    }

    suspend fun answerQuestion(threadId: String, questionId: String, answers: List<AgentQuestionAnswer>?) {
        val activeClient = client ?: run {
            showToast(l10n.t("toast.notConnectedTitle"), l10n.t("toast.notConnectedDesc"))
            return
        }
        try {
            activeClient.answerQuestion(threadId, questionId, answers)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Exception) {
            showToast(l10n.t("toast.sendFailTitle"), formatRemoteError(e, l10n))
        }
        loadThreadMessagesOnlyIfLive(threadId)
    }

    fun submitComposerMessage(threadId: String) {
        scope.launch { sendComposerMessage(threadId) }
    }

    suspend fun sendComposerMessage(threadId: String) {
        val activeClient = client ?: run {
            showToast(l10n.t("toast.notConnectedTitle"), l10n.t("toast.notConnectedDesc"))
            return
        }
        val state = _state.value
        val thread = state.thread(threadId) ?: return
        val originalDraft = state.composerTextFor(threadId)
        val trimmed = originalDraft.trim()
        val chips = state.chipsFor(threadId)
        val hasUploads = chips.any { it.attachmentData != null }
        if ((trimmed.isEmpty() && !hasUploads) || thread.hasPendingQuestion || threadId in state.sendingAttachmentThreadIds) return

        val waitsForHost = liveClient != null && thread.status != ThreadStatus.READY
        val prevStatus = thread.status
        val prevSnippet = thread.snippet
        val summary = if (chips.isEmpty()) null else chips.joinToString(" · ") { it.summaryLabel }
        val userTurn = ChatTurn(role = ChatTurn.Role.USER, text = trimmed, attachedSummary = summary)
        val assistantId = UUID.randomUUID().toString()
        val placeholder = ChatTurn(id = assistantId, role = ChatTurn.Role.ASSISTANT, text = "", isStreaming = true)

        _state.update { cur ->
            cur.copy(
                threadDrafts = cur.threadDrafts - threadId,
                threadDraftChips = cur.threadDraftChips - threadId,
                sendingAttachmentThreadIds = if (hasUploads) cur.sendingAttachmentThreadIds + threadId else cur.sendingAttachmentThreadIds,
                threads = cur.threads.map { th ->
                    if (th.id != threadId || waitsForHost) th
                    else th.copy(status = ThreadStatus.RUNNING, messages = th.messages + userTurn + placeholder)
                }
            )
        }

        try {
            val mode = state.composerPermission(thread)
            val reply = activeClient.sendMessage(threadId, trimmed, chips, mode)
            _state.update { cur ->
                if (cur.threadPermissionOverrides[threadId] != mode.key) cur
                else cur.copy(
                    threadPermissionOverrides = cur.threadPermissionOverrides - threadId,
                    threads = cur.threads.map { if (it.id == threadId) it.copy(hostPermissionMode = mode.wireValue) else it }
                )
            }
            if (reply.isNotEmpty()) {
                _state.update { cur ->
                    cur.copy(threads = cur.threads.map { th ->
                        if (th.id != threadId) th
                        else th.copy(
                            snippet = reply,
                            messages = th.messages.map { m ->
                                if (m.id == assistantId) m.copy(text = reply, isStreaming = false) else m
                            }
                        )
                    })
                }
            } else {
                loadThreadMessagesOnlyIfLive(threadId)
            }
        } catch (e: Exception) {
            val questionPending = e is CoveRemoteException.HttpError && e.code == 409
            _state.update { cur ->
                val threadExists = cur.thread(threadId) != null
                val nextDrafts = if (!threadExists || originalDraft.isEmpty()) {
                    cur.threadDrafts
                } else {
                    val existingDraft = cur.threadDrafts[threadId].orEmpty()
                    val mergedDraft = when {
                        existingDraft.isEmpty() -> originalDraft
                        existingDraft == originalDraft -> existingDraft
                        else -> "$originalDraft\n$existingDraft"
                    }
                    cur.threadDrafts + (threadId to mergedDraft)
                }
                val nextChipsMap = if (!threadExists || chips.isEmpty()) {
                    cur.threadDraftChips
                } else {
                    val existingChips = cur.threadDraftChips[threadId].orEmpty()
                    val toRestore = chips.filter { chip -> existingChips.none { it.id == chip.id } }
                    if (toRestore.isEmpty()) cur.threadDraftChips
                    else cur.threadDraftChips + (threadId to (toRestore + existingChips))
                }
                cur.copy(
                    threadDrafts = nextDrafts,
                    threadDraftChips = nextChipsMap,
                    threads = cur.threads.map { th ->
                        if (th.id != threadId || th.messages.none { it.id == assistantId || it.id == userTurn.id }) th
                        else th.copy(
                            status = prevStatus,
                            snippet = prevSnippet,
                            messages = th.messages.filterNot { it.id == assistantId || it.id == userTurn.id }
                        )
                    }
                )
            }
            if (e is CancellationException) throw e
            if (questionPending) loadThreadMessagesOnlyIfLive(threadId)
            showToast(l10n.t("toast.sendFailTitle"), formatRemoteError(e, l10n))
        } finally {
            if (hasUploads) _state.update { it.copy(sendingAttachmentThreadIds = it.sendingAttachmentThreadIds - threadId) }
        }
    }

    internal suspend fun updateQueue(threadId: String, messageId: String, action: QueueAction) {
        val live = client as? LiveCoveServeClient ?: return
        try {
            live.updateQueue(threadId, messageId, action)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            showToast(l10n.t("toast.queueActionFailed"), formatRemoteError(e, l10n))
        }
        loadThreadMessagesOnlyIfLive(threadId)
    }

    suspend fun cancelThread(threadId: String) {
        val activeClient = client ?: return
        try {
            activeClient.cancelThread(threadId)
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { th ->
                    if (th.id != threadId) th
                    else th.copy(
                        status = ThreadStatus.READY,
                        messages = th.messages.mapIndexed { idx, m ->
                            if (idx == th.messages.lastIndex) m.copy(isStreaming = false) else m
                        }
                    )
                })
            }
            showToast(l10n.t("toast.stoppedTitle"), _state.value.thread(threadId)?.title.orEmpty())
            loadThreadDetailIfLive(threadId)
        } catch (e: Exception) {
            showToast(l10n.t("toast.stopFail"), formatRemoteError(e, l10n))
        }
    }

    fun rememberPermission(mode: PermissionMode, provider: AgentProvider) {
        prefs.saveTaskPermission(provider, mode.key)
        _state.update { it.copy(taskPermissions = it.taskPermissions + (provider to mode.key)) }
    }

    fun selectComposerPermission(mode: PermissionMode, thread: AgentThread) {
        if (_state.value.composerChoices(thread) == PermissionMode.entries) {
            setPermissionMode(mode)
        } else {
            // A remembered default for new tasks must never override another existing thread.
            _state.update { cur ->
                val overrides = cur.threadPermissionOverrides
                cur.copy(threadPermissionOverrides = if (mode == PermissionMode.HOST) overrides - thread.id else overrides + (thread.id to mode.key))
            }
            if (thread.permissions == null) rememberPermission(mode, thread.provider)
        }
    }

    fun newTaskDraft(): NewTaskDraft {
        val current = _state.value
        val savedRepo = prefs.lastTaskRepoPath
        val savedAgent = prefs.lastTaskAgent
        val repo = current.repos.firstOrNull { it.path == savedRepo } ?: current.repos.firstOrNull()
        val options = current.enabledAgents
        val agent = options.firstOrNull { it.provider.apiId == savedAgent } ?: options.firstOrNull()
        val provider = agent?.provider ?: AgentProvider.CLAUDE
        return NewTaskDraft(
            repoName = repo?.name.orEmpty(),
            repoPath = repo?.path.orEmpty(),
            baseBranch = repo?.baseBranch ?: "main",
            provider = provider,
            permissionMode = current.permissionSelection(provider)
        )
    }

    fun rememberTaskRepo(path: String) {
        prefs.lastTaskRepoPath = path
    }

    fun rememberTaskAgent(provider: AgentProvider) {
        prefs.lastTaskAgent = provider.apiId
    }

    suspend fun createNewTask(draft: NewTaskDraft) {
        val activeClient = client ?: run {
            showToast(l10n.t("toast.notConnectedTitle"), l10n.t("toast.notConnectedDesc"))
            return
        }
        try {
            val permission = _state.value.permissionChoices(draft.provider)
                .firstOrNull { it.key == draft.permissionMode.key } ?: PermissionMode.HOST
            val created = activeClient.createThread(draft.copy(permissionMode = permission))
            _state.update { cur ->
                cur.copy(
                    threads = listOf(created) + cur.threads,
                    showNewTaskSheet = false
                )
            }
            val hasPrompt = draft.prompt.trim().isNotEmpty()
            showToast(
                if (hasPrompt) l10n.t("toast.taskStarted") else l10n.t("toast.sessionCreated"),
                "${created.repoName} · ${created.provider.displayName}"
            )
            openThread(created.id)
        } catch (e: Exception) {
            showToast(l10n.t("toast.createFail"), formatRemoteError(e, l10n))
        }
    }

    suspend fun updateThreadModel(threadId: String, modelId: String, modelLabel: String, effort: String) {
        val activeClient = client ?: return
        _state.update { cur ->
            cur.copy(threads = cur.threads.map { th ->
                if (th.id != threadId) th
                else th.copy(modelID = modelId, model = modelLabel.ifEmpty { th.provider.defaultModel }, effort = effort)
            })
        }
        try {
            val updated = activeClient.updateThreadModel(threadId, modelId, modelLabel, effort)
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { th ->
                    if (th.id != threadId) th
                    else updated.copy(
                        messages = if (updated.messages.isEmpty()) th.messages else updated.messages,
                        queuedMessages = updated.queuedMessages ?: th.queuedMessages,
                        diffs = if (updated.diffs.all { it.lines.isEmpty() } && th.diffs.isNotEmpty()) th.diffs else updated.diffs
                    )
                })
            }
            val suffix = if (effort.isEmpty()) "" else " · $effort"
            showToast(l10n.t("toast.modelSwitched"), "$modelLabel$suffix")
        } catch (e: Exception) {
            showToast(l10n.t("toast.modelSwitchFail"), formatRemoteError(e, l10n))
        }
    }

    suspend fun updateThreadServiceTier(threadId: String, serviceTier: String) {
        val activeClient = client ?: return
        val prev = _state.value.thread(threadId) ?: return
        _state.update { cur ->
            cur.copy(threads = cur.threads.map { th ->
                if (th.id != threadId) th else th.copy(serviceTier = serviceTier)
            })
        }
        try {
            val updated = activeClient.updateThreadServiceTier(threadId, serviceTier)
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { th ->
                    if (th.id != threadId) th
                    else updated.copy(
                        messages = if (updated.messages.isEmpty()) th.messages else updated.messages,
                        queuedMessages = updated.queuedMessages ?: th.queuedMessages,
                        diffs = if (updated.diffs.all { it.lines.isEmpty() } && th.diffs.isNotEmpty()) th.diffs else updated.diffs
                    )
                })
            }
            val label = prev.serviceTiers.firstOrNull { it.id == serviceTier }?.name
                ?: serviceTier.ifEmpty { l10n.t("tier.default") }
            showToast(l10n.t("toast.serviceTierSwitched"), label)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { th ->
                    if (th.id != threadId) th else th.copy(serviceTier = prev.serviceTier)
                })
            }
            showToast(l10n.t("toast.serviceTierFail"), formatRemoteError(e, l10n))
        }
    }

    suspend fun loadThreadPR(threadId: String, refresh: Boolean = false) {
        val activeClient = client ?: return
        _state.update { cur ->
            cur.copy(
                loadingPRThreadIds = cur.loadingPRThreadIds + threadId,
                prErrorByThread = cur.prErrorByThread - threadId
            )
        }
        try {
            val details = if (refresh) activeClient.refreshThreadPR(threadId) else activeClient.fetchThreadPR(threadId)
            _state.update { cur ->
                val nextThreads = if (details.found && details.number.isNotBlank()) {
                    cur.threads.map { th ->
                        if (th.id != threadId) th
                        else th.copy(
                            prNumber = details.number,
                            prUrl = details.url.ifBlank { th.prUrl }
                        )
                    }
                } else cur.threads
                cur.copy(
                    threads = nextThreads,
                    prDetailsByThread = cur.prDetailsByThread + (threadId to details)
                )
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            val msg = formatRemoteError(e, l10n)
            _state.update { cur ->
                cur.copy(prErrorByThread = cur.prErrorByThread + (threadId to msg))
            }
            if (refresh) {
                showToast(l10n.t("pr.refreshFailed"), msg)
            }
        } finally {
            _state.update { cur ->
                cur.copy(loadingPRThreadIds = cur.loadingPRThreadIds - threadId)
            }
        }
    }

    suspend fun fetchPRRunLogs(threadId: String, runId: String): Result<String> {
        val activeClient = client ?: return Result.failure(CoveRemoteException.NotConnected())
        return try {
            Result.success(activeClient.fetchPRRunLogs(threadId, runId))
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Result.failure(e)
        }
    }

    suspend fun rerunPRRun(threadId: String, runId: String): Boolean {
        val activeClient = client ?: return false
        return try {
            val result = activeClient.rerunPRRun(threadId, runId)
            if (result.ok) {
                showToast(l10n.t("pr.rerunSuccess"), result.output.ifBlank { runId })
                loadThreadPR(threadId, refresh = true)
                true
            } else {
                showToast(l10n.t("pr.rerunFailed"), result.output)
                false
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            showToast(l10n.t("pr.rerunFailed"), formatRemoteError(e, l10n))
            false
        }
    }

    suspend fun commitThreadChanges(threadId: String, message: String): Result<GitCommitResult> {
        val activeClient = client ?: return Result.failure(CoveRemoteException.NotConnected())
        return try {
            val result = activeClient.commitThreadChanges(threadId, message.trim())
            if (result.ok) {
                showToast(l10n.t("git.commitSuccess"), result.output.ifBlank { message.trim() })
                loadThreadDetailIfLive(threadId)
            } else {
                showToast(l10n.t("git.commitFailed"), result.output)
            }
            Result.success(result)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            showToast(l10n.t("git.commitFailed"), formatRemoteError(e, l10n))
            Result.failure(e)
        }
    }

    suspend fun createThreadPR(threadId: String, title: String, body: String): Result<GitPRResult> {
        val activeClient = client ?: return Result.failure(CoveRemoteException.NotConnected())
        return try {
            val created = activeClient.createThreadPR(threadId, title.trim(), body.trim())
            _state.update { cur ->
                cur.copy(threads = cur.threads.map { th ->
                    if (th.id != threadId) th
                    else th.copy(
                        prNumber = created.number.ifBlank { th.prNumber },
                        prUrl = created.url.ifBlank { th.prUrl }
                    )
                })
            }
            showToast(
                l10n.t("git.prCreated"),
                if (created.number.isNotBlank()) l10n.tf("status.pr", mapOf("number" to created.number)) else created.url
            )
            loadThreadPR(threadId, refresh = true)
            Result.success(created)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            showToast(l10n.t("git.createPRFailed"), formatRemoteError(e, l10n))
            Result.failure(e)
        }
    }

    suspend fun deleteThread(threadId: String, removeWorktree: Boolean, discardIgnored: Boolean = false): Int? {
        val activeClient = client ?: return null
        val title = _state.value.thread(threadId)?.title.orEmpty()
        try {
            activeClient.deleteThread(threadId, removeWorktree, discardIgnored)
            _state.update { cur ->
                cur.copy(
                    threads = cur.threads.filterNot { it.id == threadId },
                    threadDrafts = cur.threadDrafts - threadId,
                    threadDraftChips = cur.threadDraftChips - threadId,
                    threadPermissionOverrides = cur.threadPermissionOverrides - threadId,
                    approvals = cur.approvals.filterNot { it.threadID == threadId },
                    prDetailsByThread = cur.prDetailsByThread - threadId,
                    loadingPRThreadIds = cur.loadingPRThreadIds - threadId,
                    prErrorByThread = cur.prErrorByThread - threadId,
                    activeThreadId = if (cur.activeThreadId == threadId) null else cur.activeThreadId
                )
            }
            showToast(
                if (removeWorktree) l10n.t("toast.deletedWorktree") else l10n.t("toast.deletedSession"),
                title
            )
        } catch (e: Exception) {
            if (e is CoveRemoteException.WorktreeIgnored && removeWorktree && !discardIgnored) return e.count
            showToast(l10n.t("toast.deleteFail"), formatRemoteError(e, l10n))
        }
        return null
    }

    // MARK: - Pairing, Devices & Test Notification

    suspend fun pairWithLANHost(rawHost: String, code: String) {
        _state.update { it.copy(pairingErrorMessage = null, isPairingInProgress = true) }
        try {
            val previous = loadSavedHostsSafe()
                .firstOrNull { sameHostBaseUrl(it.credentials.baseURL, rawHost) }?.credentials
                ?: runCatching { prefs.loadCredentials() }.getOrNull()
            val deviceName = readableAndroidDeviceName()
            val clientId = prefs.getOrCreateClientId()
            val (creds, pairedHost) = LiveCoveServeClient.pair(
                rawHost = rawHost,
                code = code,
                deviceName = deviceName,
                clientID = clientId
            )
            val built = buildHostClient(creds)
            val hostId = savedHostId(creds)
            // saveCredentials upserts into the saved host list and activates this host.
            prefs.saveCredentials(creds)
            resetHostSessionState()
            _state.update {
                it.copy(
                    savedHosts = loadSavedHostsSafe(),
                    activeHostId = loadActiveHostIdSafe() ?: hostId
                )
            }
            val (backend, live) = built
            attachHostClient(backend, live, creds.baseURL)
            _state.update { it.copy(host = pairedHost) }
            refreshSnapshot(silent = true, forceDiffs = true)
            refreshBotsSnapshot(silent = true)
            runCatching { backend.devicesAfterPairing(creds, previous) }.getOrNull()?.let { devices ->
                if (client === backend) _state.update { it.copy(pairedDevices = devices) }
            }
            _state.update {
                it.copy(
                    showQRPairingSheet = false,
                    isPairingInProgress = false,
                    savedHosts = loadSavedHostsSafe(),
                    activeHostId = loadActiveHostIdSafe() ?: hostId
                )
            }
            showToast(
                l10n.t("toast.pairedTitle"),
                l10n.tf("toast.pairedDesc", mapOf("name" to pairedHost.name, "ms" to "${pairedHost.latencyMs}"))
            )
        } catch (e: Exception) {
            val msg = formatRemoteError(e, l10n).ifBlank { l10n.t("error.pairingFailed") }
            _state.update { it.copy(isPairingInProgress = false, pairingErrorMessage = msg) }
        }
    }

    suspend fun pairHost(qrPayload: String) {
        val parsed = LiveCoveServeClient.parsePairingUri(qrPayload)
        if (parsed != null) {
            pairWithLANHost(parsed.first, parsed.second)
        } else {
            _state.update { it.copy(pairingErrorMessage = l10n.t("error.invalidPairingInput")) }
        }
    }

    suspend fun switchHost(hostId: String) {
        val current = _state.value
        if (hostId == current.activeHostId && liveClient != null) return
        val saved = loadSavedHostsSafe().firstOrNull { it.id == hostId }
        if (saved == null) {
            _state.update { it.copy(savedHosts = loadSavedHostsSafe()) }
            showToast(l10n.t("toast.hostSwitchFailTitle"), l10n.t("toast.hostNotFound"))
            return
        }
        val built = try {
            buildHostClient(saved.credentials)
        } catch (e: Exception) {
            showToast(l10n.t("toast.hostSwitchFailTitle"), formatRemoteError(e, l10n))
            return
        }
        val creds = try {
            prefs.setActiveHost(hostId)
        } catch (e: Exception) {
            showToast(l10n.t("toast.hostSwitchFailTitle"), formatRemoteError(e, l10n))
            return
        }
        if (creds == null) {
            _state.update { it.copy(savedHosts = loadSavedHostsSafe()) }
            showToast(l10n.t("toast.hostSwitchFailTitle"), l10n.t("toast.hostNotFound"))
            return
        }
        resetHostSessionState()
        _state.update { it.copy(savedHosts = loadSavedHostsSafe(), activeHostId = hostId) }
        val (backend, live) = built
        attachHostClient(backend, live, creds.baseURL)
        refreshSnapshot(silent = true)
        refreshBotsSnapshot(silent = true)
        refreshDevices()
        _state.update {
            it.copy(
                savedHosts = loadSavedHostsSafe(),
                activeHostId = loadActiveHostIdSafe() ?: hostId
            )
        }
        showToast(l10n.t("toast.hostSwitchedTitle"), creds.hostName.ifBlank { creds.baseURL })
    }

    suspend fun removeSavedHost(hostId: String) {
        if (hostId == _state.value.activeHostId) {
            disconnectHost()
            return
        }
        val removed = _state.value.savedHosts.firstOrNull { it.id == hostId }
        try {
            prefs.removeHost(hostId)
        } catch (e: Exception) {
            showToast(l10n.t("toast.hostRemoveFailTitle"), formatRemoteError(e, l10n))
            return
        }
        val remaining = loadSavedHostsSafe()
        val storedActive = loadActiveHostIdSafe()
        val nextActive = storedActive?.takeIf { id -> remaining.any { it.id == id } }
            ?: _state.value.activeHostId?.takeIf { id -> remaining.any { it.id == id } }
        _state.update { it.copy(savedHosts = remaining, activeHostId = nextActive) }
        showToast(l10n.t("toast.hostRemovedTitle"), removed?.hostName?.ifBlank { removed.baseURL } ?: hostId)
    }

    fun disconnectHost() {
        val saved = loadSavedHostsSafe()
        val activeId = loadActiveHostIdSafe() ?: _state.value.activeHostId
        if (activeId != null && saved.any { it.id == activeId }) {
            runCatching { prefs.removeHost(activeId) }
        } else if (saved.isEmpty()) {
            prefs.clearCredentials()
        }
        resetHostSessionState()
        val remaining = loadSavedHostsSafe()
        val nextActive = loadActiveHostIdSafe()?.takeIf { id -> remaining.any { it.id == id } }
        _state.update { it.copy(savedHosts = remaining, activeHostId = nextActive) }
        showToast(l10n.t("toast.disconnectedTitle"), l10n.t("toast.disconnectedDesc"))
    }

    /** Cancels host-scoped loops/caches and clears all transient state before switching hosts. */
    internal fun resetHostSessionState() {
        sseJob?.cancel(); sseJob = null
        sseSyncJob?.cancel(); sseSyncJob = null
        botsSseJob?.cancel(); botsSseJob = null
        botsSseSyncJob?.cancel(); botsSseSyncJob = null
        toastJob?.cancel(); toastJob = null
        pendingBotsSseRefresh = false
        lastBotsEventSeq = 0L
        knownPendingBotItemIds = emptySet()
        hasLoadedBotsSnapshotOnce = false
        pendingThreadSync = false
        pendingSnapshotSync = false
        pendingDiffSync = false
        pendingApprovalNotification = false
        hasLoadedSnapshotOnce = false
        pendingDeepLink = null
        pendingFinishedThreadIds.clear()
        terminalConnectionSeq++
        runCatching { terminalSocket?.close() }
        terminalSocket = null
        terminalBuffers.clear()
        liveClient = null
        client = null
        imageCache.clear()
        diskImageCache.clear()
        lastEventSeq = 0L
        pendingAckThreadIds.clear()
        notifiedApprovalIds.clear()
        syncKeepAlive()
        prefs.lastTaskRepoPath = null
        prefs.lastTaskAgent = null
        prefs.permissionMode = PermissionMode.HOST
        AgentProvider.entries.forEach { prefs.saveTaskPermission(it, "") }
        _state.update {
            it.copy(
                isLiveMode = false,
                isSyncing = false,
                isBotsSyncing = false,
                isPairingInProgress = false,
                authExpired = false,
                pairingErrorMessage = null,
                detailTab = DetailTab.CHAT,
                inboxFilter = InboxFilter.ALL,
                host = null,
                repos = emptyList(),
                agents = emptyList(),
                threads = emptyList(),
                threadPermissionOverrides = emptyMap(),
                taskPermissions = emptyMap(),
                permissionMode = PermissionMode.HOST,
                approvals = emptyList(),
                pairedDevices = emptyList(),
                hostQuota = emptyList(),
                hostQuotaLoading = false,
                hostQuotaError = null,
                hostQuotaSupported = true,
                bots = emptyList(),
                botGroups = emptyList(),
                botGoals = emptyMap(),
                botModes = emptyMap(),
                botConnectorStatus = emptyMap(),
                botActiveRuns = emptyList(),
                botRepos = emptyList(),
                botsSupported = true,
                botsFilter = BotsFilter.ALL,
                activeBotRoute = null,
                activeWorkerRoute = null,
                workerDiffsById = emptyMap(),
                loadingWorkerDiffIds = emptySet(),
                botChatAttachments = emptyMap(),
                botGroupAttachments = emptyMap(),
                botWorkerAttachments = emptyMap(),
                sendingBotAttachmentKeys = emptySet(),
                sendingAttachmentThreadIds = emptySet(),
                selectedDiffFileIdByThread = emptyMap(),
                prDetailsByThread = emptyMap(),
                loadingPRThreadIds = emptySet(),
                prErrorByThread = emptyMap(),
                threadFilesByThread = emptyMap(),
                threadFileEditorsByThread = emptyMap(),
                showTerminals = false,
                terminal = TerminalUiState(),
                threadDrafts = emptyMap(),
                threadDraftChips = emptyMap(),
                botChatDrafts = emptyMap(),
                botGroupDrafts = emptyMap(),
                botWorkerDrafts = emptyMap(),
                showNewTaskSheet = false,
                showQRPairingSheet = false,
                showQuickCreateSheet = false,
                showCreateBotSheet = false,
                showCreateGroupSheet = false,
                toast = null,
                activeThreadId = null
            )
        }
    }

    suspend fun refreshDevices() {
        val activeClient = client ?: return
        runCatching { activeClient.fetchDevices() }.getOrNull()?.let { list ->
            _state.update { it.copy(pairedDevices = list) }
        }
    }

    suspend fun refreshHostQuota() {
        val activeClient = client ?: return
        _state.update { it.copy(hostQuotaLoading = true, hostQuotaError = null) }
        try {
            val list = activeClient.fetchHostQuota()
            if (list == null) {
                _state.update {
                    it.copy(
                        hostQuota = emptyList(),
                        hostQuotaLoading = false,
                        hostQuotaError = null,
                        hostQuotaSupported = false
                    )
                }
            } else {
                _state.update {
                    it.copy(
                        hostQuota = list,
                        hostQuotaLoading = false,
                        hostQuotaError = null,
                        hostQuotaSupported = true
                    )
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            _state.update {
                it.copy(hostQuotaLoading = false, hostQuotaError = formatRemoteError(e, l10n))
            }
        }
    }

    suspend fun revokeDevice(id: String) {
        val activeClient = client ?: return
        val target = _state.value.pairedDevices.firstOrNull { it.id == id }
        try {
            activeClient.revokeDevice(id)
            if (target?.isCurrentDevice == true) {
                disconnectHost()
                return
            }
            _state.update { cur -> cur.copy(pairedDevices = cur.pairedDevices.filterNot { it.id == id }) }
            showToast(l10n.t("toast.deviceRevokedTitle"), target?.name ?: id)
        } catch (e: Exception) {
            showToast(l10n.t("toast.deviceRevokeFail"), formatRemoteError(e, l10n))
        }
    }

    fun triggerTestNotification() {
        if (!notifier.hasPermission()) {
            showToast(l10n.t("toast.notifDeniedTitle"), l10n.t("toast.notifDeniedDesc"))
            return
        }
        val gate = _state.value.pendingApprovals.firstOrNull()
        if (gate != null) {
            notifier.notify(
                id = gate.id.hashCode(),
                title = "${gate.provider.displayName} · ${gate.toolName}",
                body = "$ ${gate.command}",
                threadId = gate.threadID
            )
        } else {
            notifier.notify(
                id = 9001,
                title = l10n.t("notif.testTitle"),
                body = l10n.t("notif.testBody"),
                threadId = _state.value.threads.firstOrNull()?.id
            )
        }
        showToast(l10n.t("toast.testPushTitle"), l10n.t("toast.testPushDesc"))
    }

    // MARK: - In-App Software Updates

    suspend fun checkForAppUpdate(manual: Boolean = true) {
        if (_state.value.updateState is AppUpdateState.Checking || _state.value.updateState is AppUpdateState.Downloading) {
            return
        }
        _state.update { it.copy(updateState = AppUpdateState.Checking) }
        try {
            val found = updater.checkForUpdate(_state.value.appVersion)
            if (found != null) {
                _state.update { it.copy(updateState = AppUpdateState.Available(found)) }
                if (manual) {
                    showToast(l10n.tf("update.availableTitle", mapOf("version" to found.version)), found.tag)
                }
            } else {
                _state.update { it.copy(updateState = AppUpdateState.UpToDate(_state.value.appVersion)) }
                if (manual) {
                    showToast(l10n.t("update.upToDate"), "v${_state.value.appVersion}")
                }
            }
        } catch (e: Exception) {
            val msg = e.message ?: l10n.t("update.checkFail")
            _state.update { it.copy(updateState = AppUpdateState.Error(msg)) }
            if (manual) {
                showToast(l10n.t("update.checkFail"), msg)
            }
        }
    }

    suspend fun downloadAppUpdate(release: AppReleaseInfo): java.io.File? {
        _state.update { it.copy(updateState = AppUpdateState.Downloading(release, 0f)) }
        return try {
            val file = updater.downloadAndVerify(release, updatesDirProvider()) { pct ->
                _state.update { it.copy(updateState = AppUpdateState.Downloading(release, pct)) }
            }
            _state.update { it.copy(updateState = AppUpdateState.ReadyToInstall(release, file)) }
            file
        } catch (e: Exception) {
            val msg = e.message ?: l10n.t("update.checkFail")
            _state.update { it.copy(updateState = AppUpdateState.Error(msg)) }
            showToast(l10n.t("update.checkFail"), msg)
            null
        }
    }

    fun showToast(title: String, subtitle: String, targetThreadId: String? = null) {
        val banner = ToastBanner(title = title, subtitle = subtitle, targetThreadID = targetThreadId)
        _state.update { it.copy(toast = banner) }
        toastJob?.cancel()
        toastJob = scope.launch {
            delay(2600)
            _state.update { cur -> if (cur.toast?.id == banner.id) cur.copy(toast = null) else cur }
        }
    }

    private fun readableAndroidDeviceName(): String {
        val mfg = Build.MANUFACTURER?.trim().orEmpty()
        val model = Build.MODEL?.trim().orEmpty()
        return when {
            model.isEmpty() -> "Android"
            mfg.isNotEmpty() && !model.startsWith(mfg, ignoreCase = true) ->
                "${mfg.replaceFirstChar { it.uppercase() }} $model"
            else -> model
        }
    }
}
