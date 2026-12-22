package dev.cove.mobile.store

import dev.cove.mobile.data.CoveRemoteException
import dev.cove.mobile.data.CoveSSEFrame
import dev.cove.mobile.data.LiveCoveServeClient
import dev.cove.mobile.data.formatRemoteError
import dev.cove.mobile.data.streamBotsEvents
import dev.cove.mobile.model.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.util.UUID

private val BOT_DENIAL_DECISIONS = setOf(
    "deny", "denied", "reject", "rejected",
    "cancel", "cancelled", "canceled",
    "decline", "declined"
)

private fun mergeBotDraft(failedDraft: String, currentDraft: String): String = when {
    currentDraft.isEmpty() -> failedDraft
    currentDraft == failedDraft -> currentDraft
    else -> "$failedDraft\n$currentDraft"
}

// MARK: - Per-session in-memory drafts

fun CoveStore.setBotChatDraft(botId: String, chatId: String, text: String) {
    if (chatId.isEmpty()) return
    val key = BotLaneKey(botId, chatId)
    _state.update { cur ->
        val next = if (text.isEmpty()) cur.botChatDrafts - key else cur.botChatDrafts + (key to text)
        cur.copy(botChatDrafts = next)
    }
}

fun CoveStore.setBotGroupDraft(groupId: String, text: String) {
    _state.update { cur ->
        val next = if (text.isEmpty()) cur.botGroupDrafts - groupId else cur.botGroupDrafts + (groupId to text)
        cur.copy(botGroupDrafts = next)
    }
}

fun CoveStore.setBotWorkerDraft(botId: String, workerId: String, text: String) {
    val key = BotLaneKey(botId, workerId)
    _state.update { cur ->
        val next = if (text.isEmpty()) cur.botWorkerDrafts - key else cur.botWorkerDrafts + (key to text)
        cur.copy(botWorkerDrafts = next)
    }
}

private fun botChatAttachmentKey(botId: String, chatId: String) = "chat:$botId:$chatId"
private fun botGroupAttachmentKey(groupId: String) = "group:$groupId"
private fun botWorkerAttachmentKey(botId: String, workerId: String) = "worker:$botId:$workerId"

private fun botAttachmentPayloadAllowed(existing: List<ComposerChip>, data: ByteArray): Boolean {
    if (data.isEmpty()) return false
    val uploads = existing.filter { it.attachmentData != null }
    if (uploads.size >= 10) return false
    return uploads.sumOf { it.attachmentData?.size ?: 0 } + data.size <= ComposerChip.MAX_ATTACHMENT_BYTES
}

private fun newBotAttachmentChip(laneKey: String, name: String, data: ByteArray, isImage: Boolean) =
    ComposerChip(
        label = name,
        kind = if (isImage) ComposerChip.Kind.IMAGE else ComposerChip.Kind.FILE,
        attachmentData = data,
        attachmentThreadId = laneKey
    )

fun CoveStore.addBotChatAttachment(botId: String, chatId: String, name: String, data: ByteArray, isImage: Boolean) {
    val state = _state.value
    if (!state.supportsBotAttachments || chatId.isEmpty()) return
    val key = BotLaneKey(botId, chatId)
    val existing = state.botChatAttachments[key].orEmpty()
    if (!botAttachmentPayloadAllowed(existing, data)) {
        showToast(l10n.t("detail.attach"), l10n.t("detail.attachmentLimit"))
        return
    }
    val chip = newBotAttachmentChip(botChatAttachmentKey(botId, chatId), name, data, isImage)
    _state.update { cur ->
        cur.copy(botChatAttachments = cur.botChatAttachments + (key to (cur.botChatAttachments[key].orEmpty() + chip)))
    }
}

fun CoveStore.removeBotChatAttachment(botId: String, chatId: String, chipId: String) {
    val key = BotLaneKey(botId, chatId)
    _state.update { cur ->
        val next = cur.botChatAttachments[key].orEmpty().filterNot { it.id == chipId }
        cur.copy(
            botChatAttachments = if (next.isEmpty()) cur.botChatAttachments - key else cur.botChatAttachments + (key to next)
        )
    }
}

fun CoveStore.addBotGroupAttachment(groupId: String, name: String, data: ByteArray, isImage: Boolean) {
    val state = _state.value
    if (!state.supportsBotAttachments || groupId.isEmpty()) return
    val existing = state.botGroupAttachments[groupId].orEmpty()
    if (!botAttachmentPayloadAllowed(existing, data)) {
        showToast(l10n.t("detail.attach"), l10n.t("detail.attachmentLimit"))
        return
    }
    val chip = newBotAttachmentChip(botGroupAttachmentKey(groupId), name, data, isImage)
    _state.update { cur ->
        cur.copy(botGroupAttachments = cur.botGroupAttachments + (groupId to (cur.botGroupAttachments[groupId].orEmpty() + chip)))
    }
}

fun CoveStore.removeBotGroupAttachment(groupId: String, chipId: String) {
    _state.update { cur ->
        val next = cur.botGroupAttachments[groupId].orEmpty().filterNot { it.id == chipId }
        cur.copy(
            botGroupAttachments = if (next.isEmpty()) cur.botGroupAttachments - groupId else cur.botGroupAttachments + (groupId to next)
        )
    }
}

fun CoveStore.addBotWorkerAttachment(botId: String, workerId: String, name: String, data: ByteArray, isImage: Boolean) {
    val state = _state.value
    if (!state.supportsBotAttachments || workerId.isEmpty()) return
    val key = BotLaneKey(botId, workerId)
    val existing = state.botWorkerAttachments[key].orEmpty()
    if (!botAttachmentPayloadAllowed(existing, data)) {
        showToast(l10n.t("detail.attach"), l10n.t("detail.attachmentLimit"))
        return
    }
    val chip = newBotAttachmentChip(botWorkerAttachmentKey(botId, workerId), name, data, isImage)
    _state.update { cur ->
        cur.copy(botWorkerAttachments = cur.botWorkerAttachments + (key to (cur.botWorkerAttachments[key].orEmpty() + chip)))
    }
}

fun CoveStore.removeBotWorkerAttachment(botId: String, workerId: String, chipId: String) {
    val key = BotLaneKey(botId, workerId)
    _state.update { cur ->
        val next = cur.botWorkerAttachments[key].orEmpty().filterNot { it.id == chipId }
        cur.copy(
            botWorkerAttachments = if (next.isEmpty()) cur.botWorkerAttachments - key else cur.botWorkerAttachments + (key to next)
        )
    }
}

private fun restoreBotAttachmentChips(
    current: List<ComposerChip>,
    failed: List<ComposerChip>
): List<ComposerChip> {
    if (failed.isEmpty()) return current
    val restored = failed.filter { chip -> current.none { it.id == chip.id } }
    return if (restored.isEmpty()) current else restored + current
}

// MARK: - Navigation & Sheet Controls

fun CoveStore.setBotsFilter(filter: BotsFilter) {
    _state.update { it.copy(botsFilter = filter) }
}

fun CoveStore.setShowQuickCreateSheet(show: Boolean) {
    _state.update { it.copy(showQuickCreateSheet = show) }
}

fun CoveStore.setShowCreateBotSheet(show: Boolean) {
    _state.update { it.copy(showCreateBotSheet = show) }
}

fun CoveStore.setShowCreateGroupSheet(show: Boolean) {
    _state.update { it.copy(showCreateGroupSheet = show) }
}

fun CoveStore.openBot(id: String, tab: BotDetailTab = BotDetailTab.CHAT, chatId: String? = null) {
    _state.update {
        it.copy(
            activeThreadId = null,
            activeWorkerRoute = null,
            activeBotRoute = BotRoute.Bot(id, tab, chatId)
        )
    }
}

fun CoveStore.openBotGroup(id: String) {
    _state.update {
        it.copy(
            activeThreadId = null,
            activeWorkerRoute = null,
            activeBotRoute = BotRoute.Group(id)
        )
    }
}

fun CoveStore.openBotWorker(botId: String, workerId: String, tab: BotWorkerTab = BotWorkerTab.DIFF) {
    val route = BotRoute.Worker(botId, workerId, tab)
    _state.update { cur ->
        if (cur.activeBotRoute != null) cur.copy(activeWorkerRoute = route)
        else cur.copy(activeBotRoute = route)
    }
    scope.launch { loadBotWorkerDiff(botId, workerId) }
}

fun CoveStore.closeBotRoute() {
    _state.update { cur ->
        if (cur.activeWorkerRoute != null) cur.copy(activeWorkerRoute = null)
        else cur.copy(activeBotRoute = null)
    }
}

// MARK: - Snapshot & SSE Sync

suspend fun CoveStore.refreshBotsSnapshot(silent: Boolean = true) {
    val activeClient = client ?: return
    _state.update { it.copy(isBotsSyncing = true) }
    try {
        val snap = activeClient.fetchBotsSnapshot()
        val previousPendingIds = knownPendingBotItemIds
        val wasLoadedBefore = hasLoadedBotsSnapshotOnce
        _state.update {
            it.copy(
                isBotsSyncing = false,
                botsSupported = true,
                bots = snap.bots,
                botGroups = snap.groups,
                botGoals = snap.goals,
                botModes = snap.modes,
                botConnectorStatus = snap.connectorStatus,
                botActiveRuns = snap.activeRuns,
                botRepos = snap.repos
            )
        }
        if (snap.eventSeq > lastBotsEventSeq) {
            lastBotsEventSeq = snap.eventSeq
        }
        val currentPending = _state.value.allPendingBotItems
        knownPendingBotItemIds = currentPending.map { it.id }.toSet()
        hasLoadedBotsSnapshotOnce = true
        syncKeepAlive()
        if (wasLoadedBefore && _state.value.isLiveMode && _state.value.notifyApprovals) {
            currentPending.filter { it.id !in previousPendingIds }.forEach { ref ->
                notifier.notify(
                    id = ("bot-item-" + ref.item.id).hashCode(),
                    title = "${ref.bot.name} · #${ref.item.num}",
                    body = ref.item.title,
                    threadId = null
                )
            }
        }
    } catch (_: CoveRemoteException.BotsUnsupported) {
        _state.update {
            it.copy(
                isBotsSyncing = false,
                botsSupported = false,
                bots = emptyList(),
                botGroups = emptyList(),
                botGoals = emptyMap(),
                botModes = emptyMap(),
                botConnectorStatus = emptyMap(),
                botActiveRuns = emptyList()
            )
        }
    } catch (e: Exception) {
        _state.update { it.copy(isBotsSyncing = false) }
        if (!silent) {
            showToast(l10n.t("bots.toastSyncFail"), formatRemoteError(e, l10n))
        }
    }
}

internal fun botsEventSeqFromFrame(frame: CoveSSEFrame): Long {
    if (frame.seq > 0L) return frame.seq
    val match = Regex("\"seq\"\\s*:\\s*(\\d+)").find(frame.data)
    return match?.groupValues?.getOrNull(1)?.toLongOrNull() ?: 0L
}

internal fun CoveStore.handleBotsSSEFrame(frame: CoveSSEFrame) {
    if (frame.event != "bots.changed" && frame.event != "bots.ready") return
    val seq = botsEventSeqFromFrame(frame)
    if (frame.event == "bots.ready" && seq < lastBotsEventSeq) {
        // Host restarted and reset its monotonic sequence counter.
        lastBotsEventSeq = seq
        scheduleBotsSSESync()
        return
    }
    if (seq > 0L && hasLoadedBotsSnapshotOnce && seq <= lastBotsEventSeq) return
    if (seq > lastBotsEventSeq) {
        lastBotsEventSeq = seq
    }
    scheduleBotsSSESync()
}

internal fun CoveStore.startBotsSSELoop(live: LiveCoveServeClient) {
    botsSseJob?.cancel()
    botsSseJob = scope.launch {
        var backoffMs = 600L
        while (isActive) {
            try {
                live.streamBotsEvents().collect { frame ->
                    backoffMs = 600L
                    handleBotsSSEFrame(frame)
                }
            } catch (_: CancellationException) {
                break
            } catch (_: CoveRemoteException.BotsUnsupported) {
                _state.update { it.copy(botsSupported = false) }
                break
            } catch (_: CoveRemoteException.Unauthorized) {
                break
            } catch (_: Exception) {
                // Transient disconnect; back off and retry.
            }
            delay(backoffMs)
            backoffMs = (backoffMs * 2).coerceAtMost(5000L)
        }
    }
}

private fun CoveStore.scheduleBotsSSESync() {
    pendingBotsSseRefresh = true
    if (botsSseSyncJob?.isActive == true) return
    botsSseSyncJob = scope.launch {
        try {
            while (isActive && pendingBotsSseRefresh) {
                pendingBotsSseRefresh = false
                refreshBotsSnapshot(silent = true)
                if (pendingBotsSseRefresh) delay(120)
            }
        } finally {
            botsSseSyncJob = null
        }
    }
}

// MARK: - Bot Actions

suspend fun CoveStore.createBot(draft: BotCreateDraft) {
    val activeClient = client ?: return
    val name = draft.name.trim()
    if (name.isEmpty()) return
    try {
        val created = activeClient.createBot(draft.copy(name = name))
        _state.update { cur ->
            val next = if (cur.bots.any { it.id == created.id }) cur.bots else listOf(created) + cur.bots
            cur.copy(bots = next, showCreateBotSheet = false)
        }
        showToast(l10n.t("bots.toastCreated"), created.name)
        refreshBotsSnapshot(silent = true)
        openBot(created.id)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.deleteBot(id: String) {
    val activeClient = client ?: return
    val name = _state.value.bot(id)?.name ?: id
    try {
        activeClient.deleteBot(id)
        _state.update { cur ->
            val clearRoute = (cur.activeBotRoute as? BotRoute.Bot)?.id == id
            cur.copy(
                bots = cur.bots.filterNot { it.id == id },
                botChatDrafts = cur.botChatDrafts.filterKeys { it.botId != id },
                botWorkerDrafts = cur.botWorkerDrafts.filterKeys { it.botId != id },
                activeBotRoute = if (clearRoute) null else cur.activeBotRoute,
                activeWorkerRoute = if (clearRoute) null else cur.activeWorkerRoute
            )
        }
        showToast(l10n.t("bots.toastDeleted"), name)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.toggleBotPause(id: String) {
    val activeClient = client ?: return
    try {
        val paused = activeClient.toggleBotPause(id)
        _state.update { cur ->
            cur.copy(bots = cur.bots.map { if (it.id == id) it.copy(paused = paused) else it })
        }
        val key = if (paused) "bots.toastPaused" else "bots.toastResumed"
        showToast(l10n.t(key), _state.value.bot(id)?.name.orEmpty())
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.patchBot(id: String, patch: BotPatchDraft, toastTitle: String? = null) {
    val activeClient = client ?: return
    try {
        val updated = activeClient.patchBot(id, patch)
        _state.update { cur ->
            cur.copy(bots = cur.bots.map { if (it.id == id) updated else it })
        }
        if (toastTitle != null) showToast(toastTitle, updated.name)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.createBotChat(botId: String, title: String = ""): BotChat? {
    val activeClient = client ?: return null
    return try {
        val created = activeClient.createBotChat(botId, title)
        refreshBotsSnapshot(silent = true)
        created
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
        null
    }
}

suspend fun CoveStore.sendBotChatMessage(botId: String, chatId: String, text: String) {
    val activeClient = client ?: return
    val trimmed = text.trim()
    val key = BotLaneKey(botId, chatId)
    val chips = _state.value.botChatAttachments[key].orEmpty()
    val uploads = chips.filter { it.attachmentData != null }
    if (trimmed.isEmpty() && uploads.isEmpty()) return
    if (uploads.isNotEmpty() && !_state.value.supportsBotAttachments) {
        showToast(l10n.t("bots.attachmentsUnsupported"), "")
        return
    }
    val laneKey = botChatAttachmentKey(botId, chatId)
    val optimisticId = UUID.randomUUID().toString()
    val addOptimistic = trimmed.isNotEmpty()
    // Optimistic local append and clear draft + attachments
    _state.update { cur ->
        cur.copy(
            botChatDrafts = cur.botChatDrafts - key,
            botChatAttachments = if (chips.isEmpty()) cur.botChatAttachments else cur.botChatAttachments - key,
            sendingBotAttachmentKeys = if (uploads.isNotEmpty()) cur.sendingBotAttachmentKeys + laneKey else cur.sendingBotAttachmentKeys,
            bots = if (!addOptimistic) cur.bots else cur.bots.map { b ->
                if (b.id != botId) b else b.copy(chats = b.chats.map { ch ->
                    if (ch.id != chatId) ch else ch.copy(
                        messages = ch.messages + BotMessage(
                            id = optimisticId,
                            kind = "user",
                            sender = "Owner",
                            text = trimmed,
                            timeText = l10n.t("common.justNow")
                        )
                    )
                })
            }
        )
    }
    try {
        activeClient.sendBotChatMessageWithAttachments(botId, chatId, trimmed, chips)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        _state.update { cur ->
            val chatExists = cur.bot(botId)?.chats?.any { it.id == chatId } == true
            val nextDrafts = if (!chatExists) {
                cur.botChatDrafts
            } else {
                cur.botChatDrafts + (key to mergeBotDraft(text, cur.botChatDrafts[key].orEmpty()))
            }
            val existingChips = cur.botChatAttachments[key].orEmpty()
            val restoredChips = restoreBotAttachmentChips(existingChips, chips)
            val nextAttachments = when {
                restoredChips.isEmpty() -> cur.botChatAttachments
                else -> cur.botChatAttachments + (key to restoredChips)
            }
            cur.copy(
                botChatDrafts = nextDrafts,
                botChatAttachments = nextAttachments,
                bots = cur.bots.map { b ->
                    if (b.id != botId || !addOptimistic) b else b.copy(chats = b.chats.map { ch ->
                        if (ch.id != chatId) ch else ch.copy(
                            messages = ch.messages.filterNot { it.id == optimisticId }
                        )
                    })
                }
            )
        }
        if (e is CancellationException) throw e
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    } finally {
        if (uploads.isNotEmpty()) {
            _state.update { cur ->
                cur.copy(sendingBotAttachmentKeys = cur.sendingBotAttachmentKeys - laneKey)
            }
        }
    }
}

suspend fun CoveStore.cancelBotChat(botId: String, chatId: String) {
    val activeClient = client ?: return
    try {
        activeClient.cancelBotChat(botId, chatId)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.resetBotChat(botId: String, chatId: String) {
    val activeClient = client ?: return
    try {
        activeClient.resetBotChat(botId, chatId)
        showToast(l10n.t("bots.toastChatReset"), _state.value.bot(botId)?.name.orEmpty())
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.deleteBotChat(botId: String, chatId: String) {
    val activeClient = client ?: return
    try {
        activeClient.deleteBotChat(botId, chatId)
        _state.update { cur ->
            cur.copy(
                botChatDrafts = cur.botChatDrafts - BotLaneKey(botId, chatId),
                bots = cur.bots.map { b ->
                    if (b.id != botId) b else b.copy(chats = b.chats.filterNot { it.id == chatId })
                }
            )
        }
        showToast(l10n.t("bots.toastChatDeleted"), _state.value.bot(botId)?.name.orEmpty())
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.dispatchBotWorker(botId: String, chatId: String, repo: String, prompt: String): BotWorker? {
    val activeClient = client ?: return null
    val trimmed = prompt.trim()
    if (trimmed.isEmpty()) return null
    return try {
        val wk = activeClient.dispatchBotWorker(botId, chatId, repo, trimmed)
        showToast(l10n.t("bots.toastWorkerDispatched"), "${wk.repoName} · ${wk.branch}")
        refreshBotsSnapshot(silent = true)
        wk
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
        null
    }
}

suspend fun CoveStore.loadBotWorkerDiff(botId: String, workerId: String) {
    val activeClient = client ?: return
    _state.update { it.copy(loadingWorkerDiffIds = it.loadingWorkerDiffIds + workerId) }
    try {
        val files = activeClient.fetchBotWorkerDiff(botId, workerId)
        _state.update {
            it.copy(
                workerDiffsById = it.workerDiffsById + (workerId to files),
                loadingWorkerDiffIds = it.loadingWorkerDiffIds - workerId
            )
        }
    } catch (e: Exception) {
        _state.update { it.copy(loadingWorkerDiffIds = it.loadingWorkerDiffIds - workerId) }
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.sendBotWorkerMessage(botId: String, workerId: String, text: String) {
    val activeClient = client ?: return
    val trimmed = text.trim()
    val key = BotLaneKey(botId, workerId)
    val chips = _state.value.botWorkerAttachments[key].orEmpty()
    val uploads = chips.filter { it.attachmentData != null }
    if (trimmed.isEmpty() && uploads.isEmpty()) return
    if (uploads.isNotEmpty() && !_state.value.supportsBotAttachments) {
        showToast(l10n.t("bots.attachmentsUnsupported"), "")
        return
    }
    val laneKey = botWorkerAttachmentKey(botId, workerId)
    _state.update { cur ->
        cur.copy(
            botWorkerDrafts = cur.botWorkerDrafts - key,
            botWorkerAttachments = if (chips.isEmpty()) cur.botWorkerAttachments else cur.botWorkerAttachments - key,
            sendingBotAttachmentKeys = if (uploads.isNotEmpty()) cur.sendingBotAttachmentKeys + laneKey else cur.sendingBotAttachmentKeys
        )
    }
    try {
        activeClient.sendBotWorkerMessageWithAttachments(botId, workerId, trimmed, chips)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        _state.update { cur ->
            val workerExists = cur.bot(botId)?.workers?.any { it.id == workerId } == true
            if (!workerExists) {
                cur
            } else {
                val existingChips = cur.botWorkerAttachments[key].orEmpty()
                val restoredChips = restoreBotAttachmentChips(existingChips, chips)
                cur.copy(
                    botWorkerDrafts = cur.botWorkerDrafts + (key to mergeBotDraft(text, cur.botWorkerDrafts[key].orEmpty())),
                    botWorkerAttachments = if (restoredChips.isEmpty()) cur.botWorkerAttachments else cur.botWorkerAttachments + (key to restoredChips)
                )
            }
        }
        if (e is CancellationException) throw e
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    } finally {
        if (uploads.isNotEmpty()) {
            _state.update { cur ->
                cur.copy(sendingBotAttachmentKeys = cur.sendingBotAttachmentKeys - laneKey)
            }
        }
    }
}

suspend fun CoveStore.cancelBotWorker(botId: String, workerId: String) {
    val activeClient = client ?: return
    try {
        activeClient.cancelBotWorker(botId, workerId)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.resolveBotItem(botId: String, itemId: String, decision: String) {
    val activeClient = client ?: return
    val item = _state.value.bot(botId)?.items?.firstOrNull { it.id == itemId }
    val normalized = decision.trim().lowercase()
    val isDenial = normalized in BOT_DENIAL_DECISIONS
    if (_state.value.requireBiometrics && item?.kind == "approval" && !isDenial) {
        val ok = authenticator.authenticate(l10n.t("auth.reasonApproval"), item.title)
        if (!ok) return
    }
    _state.update { cur ->
        cur.copy(bots = cur.bots.map { b ->
            if (b.id != botId) b else b.copy(items = b.items.map { it2 ->
                if (it2.id != itemId) it2 else it2.copy(resolved = decision, status = "closed")
            })
        })
    }
    try {
        activeClient.resolveBotItem(botId, itemId, decision)
        showToast(l10n.t("bots.toastItemResolved"), decision)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        if (item != null) {
            _state.update { cur ->
                cur.copy(bots = cur.bots.map { b ->
                    if (b.id != botId) b else b.copy(items = b.items.map { it2 ->
                        if (it2.id != itemId) it2 else item
                    })
                })
            }
        }
        if (e is CancellationException) throw e
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.changeBotGoal(botId: String, change: BotGoalChange, toastTitle: String? = null) {
    val activeClient = client ?: return
    try {
        activeClient.changeBotGoal(botId, change)
        if (toastTitle != null) showToast(toastTitle, _state.value.bot(botId)?.name.orEmpty())
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.addBotAutomation(botId: String, draft: BotAutomationDraft) {
    val activeClient = client ?: return
    val cleanTitle = draft.title.trim()
    if (cleanTitle.isEmpty()) return
    try {
        activeClient.addBotAutomation(botId, draft.copy(title = cleanTitle))
        showToast(l10n.t("bots.toastAutoCreated"), cleanTitle)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.updateBotAutomation(botId: String, autoId: String, draft: BotAutomationDraft) {
    val activeClient = client ?: return
    val cleanTitle = draft.title.trim()
    if (cleanTitle.isEmpty()) return
    try {
        val updated = activeClient.updateBotAutomation(botId, autoId, draft.copy(title = cleanTitle))
        _state.update { cur ->
            cur.copy(bots = cur.bots.map { b ->
                if (b.id != botId) b else b.copy(automations = b.automations.map { au ->
                    if (au.id == autoId) updated else au
                })
            })
        }
        showToast(l10n.t("bots.toastAutoUpdated"), cleanTitle)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.deleteBotAutomation(botId: String, autoId: String) {
    val activeClient = client ?: return
    try {
        activeClient.deleteBotAutomation(botId, autoId)
        _state.update { cur ->
            cur.copy(bots = cur.bots.map { b ->
                if (b.id != botId) b else b.copy(automations = b.automations.filterNot { it.id == autoId })
            })
        }
        showToast(l10n.t("bots.toastAutoDeleted"), _state.value.bot(botId)?.name.orEmpty())
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.toggleBotAutomation(botId: String, autoId: String) {
    val activeClient = client ?: return
    try {
        val enabled = activeClient.toggleBotAutomation(botId, autoId)
        _state.update { cur ->
            cur.copy(bots = cur.bots.map { b ->
                if (b.id != botId) b else b.copy(automations = b.automations.map { au ->
                    if (au.id == autoId) au.copy(enabled = enabled) else au
                })
            })
        }
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.runBotAutomation(botId: String, autoId: String, title: String) {
    val activeClient = client ?: return
    try {
        activeClient.runBotAutomation(botId, autoId)
        showToast(l10n.t("bots.toastAutoTriggered"), title)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.addBotMemory(botId: String, fact: String) {
    val activeClient = client ?: return
    val trimmed = fact.trim()
    if (trimmed.isEmpty()) return
    try {
        activeClient.addBotMemory(botId, trimmed)
        showToast(l10n.t("bots.toastMemorySaved"), "MEMORY.md")
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.updateBotMemory(botId: String, memId: String, fact: String) {
    val activeClient = client ?: return
    val trimmed = fact.trim()
    if (trimmed.isEmpty()) return
    try {
        activeClient.updateBotMemory(botId, memId, trimmed)
        _state.update { cur ->
            cur.copy(bots = cur.bots.map { b ->
                if (b.id != botId) b else b.copy(memories = b.memories.map { m ->
                    if (m.id == memId) m.copy(fact = trimmed) else m
                })
            })
        }
        showToast(l10n.t("bots.toastMemorySaved"), "MEMORY.md")
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.forgetBotMemory(botId: String, memId: String) {
    val activeClient = client ?: return
    try {
        activeClient.forgetBotMemory(botId, memId)
        _state.update { cur ->
            cur.copy(bots = cur.bots.map { b ->
                if (b.id != botId) b else b.copy(memories = b.memories.filterNot { it.id == memId })
            })
        }
        showToast(l10n.t("bots.toastMemoryForgotten"), "MEMORY.md")
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.tidyBotMemory(botId: String) {
    val activeClient = client ?: return
    try {
        activeClient.tidyBotMemory(botId)
        showToast(l10n.t("bots.toastMemoryTidied"), "MEMORY.md")
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.undoBotMemoryTidy(botId: String) {
    val activeClient = client ?: return
    try {
        activeClient.undoBotMemoryTidy(botId)
        showToast(l10n.t("bots.toastMemoryUndone"), "MEMORY.md")
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.configureBotConnector(botId: String, connector: BotConnector, secret: String = "") {
    val activeClient = client ?: return
    try {
        activeClient.configureBotConnector(botId, connector, secret)
        showToast(l10n.t("bots.toastConnectorSaved"), connector.displayName)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.toggleBotConnector(botId: String, connector: BotConnector) {
    val activeClient = client ?: return
    try {
        activeClient.configureBotConnector(botId, connector.copy(enabled = !connector.enabled), "")
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.removeBotConnector(botId: String, kind: String, id: String = "") {
    val activeClient = client ?: return
    try {
        activeClient.removeBotConnector(botId, kind, id)
        showToast(l10n.t("bots.toastConnectorRemoved"), kind)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.allowBlockedBotSender(botId: String, messageId: String) {
    val activeClient = client ?: return
    try {
        activeClient.allowBlockedBotSender(botId, messageId)
        showToast(l10n.t("bots.toastSenderAllowed"), _state.value.bot(botId)?.name.orEmpty())
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.addBotAllowedUser(botId: String, name: String, userId: String, channel: String = "") {
    val activeClient = client ?: return
    val cleanName = name.trim()
    val cleanId = userId.trim()
    if (cleanName.isEmpty() && cleanId.isEmpty()) return
    val user = BotAllowedUser(
        id = cleanId.ifEmpty { cleanName.lowercase().replace(" ", "-") },
        name = cleanName.ifEmpty { cleanId },
        role = "Member",
        source = channel.ifEmpty { "Channels" },
        channel = channel.trim().lowercase()
    )
    try {
        activeClient.addBotAllowedUser(botId, user)
        showToast(l10n.t("bots.toastCallerAdded"), user.name)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.keepOnlyBotOwner(botId: String) {
    val activeClient = client ?: return
    try {
        activeClient.keepOnlyBotOwner(botId)
        showToast(l10n.t("bots.toastOnlyOwnerKept"), _state.value.bot(botId)?.name.orEmpty())
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.acceptCreateBotOffer(offer: BotCreateOffer) {
    val draft = BotCreateDraft(
        name = offer.name,
        purpose = offer.purpose,
        avatar = offer.avatar.ifEmpty { "otter" },
        templateId = offer.templateId,
        provider = if (offer.provider.isEmpty()) AgentProvider.CLAUDE else AgentProvider.fromApiId(offer.provider),
        model = offer.model,
        allowedRepos = offer.allowedRepos
    )
    createBot(draft)
}

suspend fun CoveStore.createBotGroup(name: String, memberBotIds: List<String>, routingMode: String) {
    val activeClient = client ?: return
    val trimmed = name.trim()
    if (trimmed.isEmpty() || memberBotIds.size < 2) return
    try {
        val grp = activeClient.createBotGroup(trimmed, memberBotIds, routingMode)
        _state.update { cur ->
            val next = if (cur.botGroups.any { it.id == grp.id }) cur.botGroups else listOf(grp) + cur.botGroups
            cur.copy(botGroups = next, showCreateGroupSheet = false)
        }
        showToast(l10n.t("bots.toastGroupCreated"), grp.name)
        refreshBotsSnapshot(silent = true)
        openBotGroup(grp.id)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.deleteBotGroup(id: String) {
    val activeClient = client ?: return
    val name = _state.value.botGroup(id)?.name ?: id
    try {
        activeClient.deleteBotGroup(id)
        _state.update { cur ->
            val clearRoute = (cur.activeBotRoute as? BotRoute.Group)?.id == id
            cur.copy(
                botGroups = cur.botGroups.filterNot { it.id == id },
                botGroupDrafts = cur.botGroupDrafts - id,
                activeBotRoute = if (clearRoute) null else cur.activeBotRoute
            )
        }
        showToast(l10n.t("bots.toastGroupDeleted"), name)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    }
}

suspend fun CoveStore.sendBotGroupMessage(groupId: String, text: String) {
    val activeClient = client ?: return
    val trimmed = text.trim()
    val chips = _state.value.botGroupAttachments[groupId].orEmpty()
    val uploads = chips.filter { it.attachmentData != null }
    if (trimmed.isEmpty() && uploads.isEmpty()) return
    if (uploads.isNotEmpty() && !_state.value.supportsBotAttachments) {
        showToast(l10n.t("bots.attachmentsUnsupported"), "")
        return
    }
    val laneKey = botGroupAttachmentKey(groupId)
    val optimisticId = UUID.randomUUID().toString()
    val addOptimistic = trimmed.isNotEmpty()
    _state.update { cur ->
        cur.copy(
            botGroupDrafts = cur.botGroupDrafts - groupId,
            botGroupAttachments = if (chips.isEmpty()) cur.botGroupAttachments else cur.botGroupAttachments - groupId,
            sendingBotAttachmentKeys = if (uploads.isNotEmpty()) cur.sendingBotAttachmentKeys + laneKey else cur.sendingBotAttachmentKeys,
            botGroups = if (!addOptimistic) cur.botGroups else cur.botGroups.map { g ->
                if (g.id != groupId) g else g.copy(
                    messages = g.messages + BotMessage(
                        id = optimisticId,
                        kind = "user",
                        sender = "Owner",
                        text = trimmed,
                        timeText = l10n.t("common.justNow")
                    )
                )
            }
        )
    }
    try {
        activeClient.sendBotGroupMessageWithAttachments(groupId, trimmed, chips)
        refreshBotsSnapshot(silent = true)
    } catch (e: Exception) {
        _state.update { cur ->
            val groupExists = cur.botGroup(groupId) != null
            val nextDrafts = if (!groupExists) {
                cur.botGroupDrafts
            } else {
                cur.botGroupDrafts + (groupId to mergeBotDraft(text, cur.botGroupDrafts[groupId].orEmpty()))
            }
            val existingChips = cur.botGroupAttachments[groupId].orEmpty()
            val restoredChips = restoreBotAttachmentChips(existingChips, chips)
            val nextAttachments = when {
                !groupExists || restoredChips.isEmpty() -> cur.botGroupAttachments
                else -> cur.botGroupAttachments + (groupId to restoredChips)
            }
            cur.copy(
                botGroupDrafts = nextDrafts,
                botGroupAttachments = nextAttachments,
                botGroups = cur.botGroups.map { g ->
                    if (g.id != groupId || !addOptimistic) g else g.copy(
                        messages = g.messages.filterNot { it.id == optimisticId }
                    )
                }
            )
        }
        if (e is CancellationException) throw e
        showToast(l10n.t("bots.toastActionFail"), formatRemoteError(e, l10n))
    } finally {
        if (uploads.isNotEmpty()) {
            _state.update { cur ->
                cur.copy(sendingBotAttachmentKeys = cur.sendingBotAttachmentKeys - laneKey)
            }
        }
    }
}
