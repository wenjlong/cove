package dev.cove.mobile.data

import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.*
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.Request
import java.io.IOException
import java.util.UUID

private fun mapBotsException(e: Throwable): Throwable =
    if (e is CoveRemoteException.HttpError && (e.code == 404 || e.code == 501)) {
        CoveRemoteException.BotsUnsupported()
    } else e

internal suspend fun LiveCoveServeClient.fetchBotsSnapshotImpl(): BotsSnapshot = withContext(Dispatchers.IO) {
    try {
        val body = send("GET", listOf("api", "v1", "bots", "snapshot"), emptyMap(), null)
        LiveCoveServeClient.json.decodeFromString(BotsSnapshotDTO.serializer(), body).toDomain(l10nProvider?.invoke())
    } catch (e: Throwable) {
        throw mapBotsException(e)
    }
}

fun LiveCoveServeClient.streamBotsEvents(onConnected: () -> Unit = {}): Flow<CoveSSEFrame> = callbackFlow {
    val url = baseUrl.newBuilder().addPathSegments("api/v1/bots/events").build()
    val req = Request.Builder()
        .url(url)
        .header("Authorization", "Bearer ${credentials.token}")
        .header("Accept", "text/event-stream")
        .header("Cache-Control", "no-cache")
        .get()
        .build()

    val call = sseClient.newCall(req)
    val readerThread = Thread {
        try {
            call.execute().use { resp ->
                if (resp.code == 401) {
                    close(CoveRemoteException.Unauthorized())
                    return@use
                }
                if (resp.code == 404 || resp.code == 501) {
                    close(CoveRemoteException.BotsUnsupported())
                    return@use
                }
                if (resp.code !in 200..299) {
                    close(CoveRemoteException.HttpError(resp.code, "Bots SSE connect failed"))
                    return@use
                }
                onConnected()
                val stream = resp.body?.byteStream() ?: run {
                    close()
                    return@use
                }
                val parser = CoveSSEParser(initialSeq = 0L)
                val buf = ByteArray(1024)
                while (!Thread.currentThread().isInterrupted) {
                    val read = stream.read(buf)
                    if (read < 0) break
                    for (i in 0 until read) {
                        val frame = parser.feed(buf[i].toInt() and 0xFF)
                        if (frame != null) trySend(frame)
                    }
                }
                close()
            }
        } catch (e: IOException) {
            close(e)
        } catch (e: Exception) {
            close(e)
        }
    }
    readerThread.isDaemon = true
    readerThread.start()

    awaitClose {
        call.cancel()
        readerThread.interrupt()
    }
}

internal suspend fun LiveCoveServeClient.createBotImpl(draft: BotCreateDraft): BotModel = withContext(Dispatchers.IO) {
    // Exact Go field names matching un-tagged `bots.CreateBotInput` in `internal/bots/runtime.go`.
    val payload = buildJsonObject {
        put("Name", draft.name)
        put("Avatar", draft.avatar)
        put("Purpose", draft.purpose)
        put("Provider", draft.provider.apiId)
        put("PermissionMode", draft.permissionMode)
        if (draft.templateId.isNotEmpty()) put("TemplateID", draft.templateId)
        if (draft.model.isNotEmpty()) put("Model", draft.model)
        put("AllowedRepos", buildJsonArray { draft.allowedRepos.forEach { add(JsonPrimitive(it)) } })
    }
    val body = send("POST", listOf("api", "v1", "bots"), emptyMap(), payload)
    LiveCoveServeClient.json.decodeFromString(WireBotDTO.serializer(), body).toDomain(l10nProvider?.invoke())
}

internal suspend fun LiveCoveServeClient.deleteBotImpl(id: String) {
    withContext(Dispatchers.IO) {
        send("DELETE", listOf("api", "v1", "bots", id), emptyMap(), null)
    }
}

internal suspend fun LiveCoveServeClient.toggleBotPauseImpl(id: String): Boolean = withContext(Dispatchers.IO) {
    val body = send("POST", listOf("api", "v1", "bots", id, "pause"), emptyMap(), buildJsonObject {})
    LiveCoveServeClient.json.decodeFromString(BotPauseDTO.serializer(), body).paused
}

internal suspend fun LiveCoveServeClient.patchBotImpl(id: String, patch: BotPatchDraft): BotModel = withContext(Dispatchers.IO) {
    val payload = buildJsonObject {
        patch.soul?.let { put("soul", it) }
        patch.heartbeat?.let { put("heartbeat", it) }
        patch.provider?.let { put("provider", it) }
        patch.model?.let { put("model", it) }
        patch.permissionMode?.let { put("permission_mode", it) }
        patch.avatar?.let { put("avatar", it) }
        patch.allowedRepos?.let { repos ->
            put("allowed_repos", buildJsonArray { repos.forEach { add(JsonPrimitive(it)) } })
        }
        patch.toggleUpkeep?.let { put("toggle_upkeep", it) }
    }
    val body = send("PATCH", listOf("api", "v1", "bots", id), emptyMap(), payload)
    LiveCoveServeClient.json.decodeFromString(WireBotDTO.serializer(), body).toDomain(l10nProvider?.invoke())
}

internal suspend fun LiveCoveServeClient.createBotChatImpl(botId: String, title: String): BotChat = withContext(Dispatchers.IO) {
    val body = send("POST", listOf("api", "v1", "bots", botId, "chats"), emptyMap(), buildJsonObject { put("title", title) })
    LiveCoveServeClient.json.decodeFromString(WireBotChatDTO.serializer(), body).toDomain(l10nProvider?.invoke())
}

internal suspend fun LiveCoveServeClient.deleteBotChatImpl(botId: String, chatId: String) {
    withContext(Dispatchers.IO) {
        send("DELETE", listOf("api", "v1", "bots", botId, "chats", chatId), emptyMap(), null)
    }
}

internal suspend fun LiveCoveServeClient.resetBotChatImpl(botId: String, chatId: String) {
    withContext(Dispatchers.IO) {
        send("POST", listOf("api", "v1", "bots", botId, "chats", chatId, "reset"), emptyMap(), buildJsonObject {})
    }
}

internal suspend fun LiveCoveServeClient.sendBotChatMessageImpl(botId: String, chatId: String, text: String) {
    withContext(Dispatchers.IO) {
        send(
            "POST",
            listOf("api", "v1", "bots", botId, "chats", chatId, "messages"),
            emptyMap(),
            buildJsonObject { put("text", text) }
        )
    }
}

internal suspend fun LiveCoveServeClient.cancelBotChatImpl(botId: String, chatId: String) {
    withContext(Dispatchers.IO) {
        send("POST", listOf("api", "v1", "bots", botId, "chats", chatId, "cancel"), emptyMap(), buildJsonObject {})
    }
}

internal suspend fun LiveCoveServeClient.dispatchBotWorkerImpl(
    botId: String,
    chatId: String,
    repo: String,
    prompt: String
): BotWorker = withContext(Dispatchers.IO) {
    val payload = buildJsonObject {
        if (chatId.isNotEmpty()) put("chat_id", chatId)
        if (repo.isNotEmpty()) put("repo", repo)
        put("prompt", prompt)
    }
    val body = send("POST", listOf("api", "v1", "bots", botId, "workers"), emptyMap(), payload)
    LiveCoveServeClient.json.decodeFromString(WireBotWorkerDTO.serializer(), body).toDomain(l10nProvider?.invoke())
}

internal suspend fun LiveCoveServeClient.fetchBotWorkerDiffImpl(botId: String, workerId: String): List<DiffFile> =
    withContext(Dispatchers.IO) {
        val body = send("GET", listOf("api", "v1", "bots", botId, "workers", workerId, "diff"), emptyMap(), null)
        val dto = LiveCoveServeClient.json.decodeFromString(BotWorkerDiffResponseDTO.serializer(), body)
        val l10n = l10nProvider?.invoke()
        dto.files.orEmpty().map { it.toDomain(l10n) }
    }

internal suspend fun LiveCoveServeClient.sendBotWorkerMessageImpl(botId: String, workerId: String, text: String) {
    withContext(Dispatchers.IO) {
        send(
            "POST",
            listOf("api", "v1", "bots", botId, "workers", workerId, "messages"),
            emptyMap(),
            buildJsonObject { put("text", text) }
        )
    }
}

internal suspend fun LiveCoveServeClient.cancelBotWorkerImpl(botId: String, workerId: String) {
    withContext(Dispatchers.IO) {
        send("POST", listOf("api", "v1", "bots", botId, "workers", workerId, "cancel"), emptyMap(), buildJsonObject {})
    }
}

internal suspend fun LiveCoveServeClient.resolveBotItemImpl(botId: String, itemId: String, decision: String) {
    withContext(Dispatchers.IO) {
        send(
            "POST",
            listOf("api", "v1", "bots", botId, "items", itemId, "resolve"),
            emptyMap(),
            buildJsonObject { put("decision", decision) }
        )
    }
}

internal suspend fun LiveCoveServeClient.changeBotGoalImpl(botId: String, change: BotGoalChange) {
    withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("action", change.action)
            change.id?.let { put("id", it) }
            change.objective?.let { put("objective", it) }
            change.helper?.let { put("helper", it) }
            change.mode?.let { put("mode", it) }
            change.limit?.let { put("limit", it) }
            change.text?.let { put("text", it) }
        }
        send("POST", listOf("api", "v1", "bots", botId, "goals"), emptyMap(), payload)
    }
}

internal suspend fun LiveCoveServeClient.addBotAutomationImpl(botId: String, draft: BotAutomationDraft): BotAutomation =
    withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("title", draft.title)
            put("prompt", draft.prompt)
            put("trigger", draft.trigger)
            put("schedule", draft.schedule)
            put("enabled", true)
            put("silent_when_ok", draft.silentWhenOK)
            put("once", draft.once)
            if (draft.runAt.isNotEmpty()) put("run_at", draft.runAt)
            if (draft.cronExpr.isNotEmpty()) put("cron", draft.cronExpr)
            if (draft.precheck.isNotEmpty()) put("precheck", draft.precheck)
            if (draft.eventSource.isNotEmpty()) put("event_source", draft.eventSource)
            if (draft.eventFilter.isNotEmpty()) put("event_filter", draft.eventFilter)
        }
        val body = send("POST", listOf("api", "v1", "bots", botId, "automations"), emptyMap(), payload)
        LiveCoveServeClient.json.decodeFromString(BotAutomationDTO.serializer(), body).toDomain()
    }

internal suspend fun LiveCoveServeClient.updateBotAutomationImpl(
    botId: String,
    autoId: String,
    draft: BotAutomationDraft
): BotAutomation = withContext(Dispatchers.IO) {
    val payload = buildJsonObject {
        if (draft.title.isNotEmpty()) put("title", draft.title)
        if (draft.prompt.isNotEmpty()) put("prompt", draft.prompt)
        if (draft.trigger.isNotEmpty()) put("trigger", draft.trigger)
        if (draft.schedule.isNotEmpty()) put("schedule", draft.schedule)
        // Host PATCH unconditionally overwrites these fields, so always send them explicitly.
        put("precheck", draft.precheck)
        put("silent_when_ok", draft.silentWhenOK)
        put("once", draft.once)
        if (draft.runAt.isNotEmpty()) put("run_at", draft.runAt) else put("run_at", JsonNull)
        put("cron", draft.cronExpr)
        put("event_source", draft.eventSource)
        put("event_filter", draft.eventFilter)
    }
    val body = send("PATCH", listOf("api", "v1", "bots", botId, "automations", autoId), emptyMap(), payload)
    LiveCoveServeClient.json.decodeFromString(BotAutomationDTO.serializer(), body).toDomain()
}

internal suspend fun LiveCoveServeClient.deleteBotAutomationImpl(botId: String, autoId: String) {
    withContext(Dispatchers.IO) {
        send("DELETE", listOf("api", "v1", "bots", botId, "automations", autoId), emptyMap(), null)
    }
}

internal suspend fun LiveCoveServeClient.toggleBotAutomationImpl(botId: String, autoId: String): Boolean =
    withContext(Dispatchers.IO) {
        val body = send("POST", listOf("api", "v1", "bots", botId, "automations", autoId, "toggle"), emptyMap(), buildJsonObject {})
        LiveCoveServeClient.json.decodeFromString(BotAutomationToggleDTO.serializer(), body).enabled
    }

internal suspend fun LiveCoveServeClient.runBotAutomationImpl(botId: String, autoId: String) {
    withContext(Dispatchers.IO) {
        send("POST", listOf("api", "v1", "bots", botId, "automations", autoId, "run"), emptyMap(), buildJsonObject {})
    }
}

internal suspend fun LiveCoveServeClient.addBotMemoryImpl(botId: String, fact: String): BotMemoryEntry =
    withContext(Dispatchers.IO) {
        val body = send("POST", listOf("api", "v1", "bots", botId, "memory"), emptyMap(), buildJsonObject { put("fact", fact) })
        LiveCoveServeClient.json.decodeFromString(BotMemoryEntryDTO.serializer(), body).toDomain()
    }

internal suspend fun LiveCoveServeClient.updateBotMemoryImpl(botId: String, memId: String, fact: String) {
    withContext(Dispatchers.IO) {
        send("PATCH", listOf("api", "v1", "bots", botId, "memory", memId), emptyMap(), buildJsonObject { put("fact", fact) })
    }
}

internal suspend fun LiveCoveServeClient.forgetBotMemoryImpl(botId: String, memId: String) {
    withContext(Dispatchers.IO) {
        send("DELETE", listOf("api", "v1", "bots", botId, "memory", memId), emptyMap(), null)
    }
}

internal suspend fun LiveCoveServeClient.tidyBotMemoryImpl(botId: String) {
    withContext(Dispatchers.IO) {
        send("POST", listOf("api", "v1", "bots", botId, "memory", "tidy"), emptyMap(), buildJsonObject {})
    }
}

internal suspend fun LiveCoveServeClient.undoBotMemoryTidyImpl(botId: String) {
    withContext(Dispatchers.IO) {
        send("POST", listOf("api", "v1", "bots", botId, "memory", "undo"), emptyMap(), buildJsonObject {})
    }
}

internal suspend fun LiveCoveServeClient.configureBotConnectorImpl(
    botId: String,
    connector: BotConnector,
    secret: String
) {
    withContext(Dispatchers.IO) {
        val cfg = buildJsonObject {
            if (connector.instanceId.isNotEmpty()) put("id", connector.instanceId)
            put("kind", connector.kind)
            put("enabled", connector.enabled)
            if (connector.target.isNotEmpty()) put("target", connector.target)
            if (connector.workspace.isNotEmpty()) put("workspace", connector.workspace)
            if (connector.hookId.isNotEmpty()) put("hook_id", connector.hookId)
            if (connector.secretRef.isNotEmpty()) put("secret_ref", connector.secretRef)
            if (connector.settings.isNotEmpty()) {
                put("settings", buildJsonObject {
                    connector.settings.forEach { (k, v) -> put(k, v) }
                })
            }
        }
        val payload = buildJsonObject {
            put("config", cfg)
            if (secret.isNotEmpty()) put("secret", secret)
        }
        send("POST", listOf("api", "v1", "bots", botId, "connectors"), emptyMap(), payload)
    }
}

internal suspend fun LiveCoveServeClient.removeBotConnectorImpl(botId: String, kind: String, id: String = "") {
    withContext(Dispatchers.IO) {
        val query = if (id.isNotEmpty()) mapOf("id" to id) else emptyMap()
        send("DELETE", listOf("api", "v1", "bots", botId, "connectors", kind), query, null)
    }
}

internal suspend fun LiveCoveServeClient.allowBlockedBotSenderImpl(botId: String, messageId: String) {
    withContext(Dispatchers.IO) {
        send(
            "POST",
            listOf("api", "v1", "bots", botId, "allow-blocked"),
            emptyMap(),
            buildJsonObject { put("message_id", messageId) }
        )
    }
}

internal suspend fun LiveCoveServeClient.addBotAllowedUserImpl(botId: String, user: BotAllowedUser) {
    withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("id", user.id)
            put("name", user.name)
            put("role", user.role.ifBlank { "Member" })
            put("source", user.source.ifBlank { "Channels" })
            if (user.channel.isNotEmpty()) put("channel", user.channel)
        }
        send("POST", listOf("api", "v1", "bots", botId, "allowed-users"), emptyMap(), payload)
    }
}

internal suspend fun LiveCoveServeClient.keepOnlyBotOwnerImpl(botId: String) {
    withContext(Dispatchers.IO) {
        send("POST", listOf("api", "v1", "bots", botId, "keep-only-owner"), emptyMap(), buildJsonObject {})
    }
}

internal suspend fun LiveCoveServeClient.createBotGroupImpl(
    name: String,
    memberBotIds: List<String>,
    routingMode: String
): BotGroup = withContext(Dispatchers.IO) {
    val payload = buildJsonObject {
        put("name", name)
        put("member_bot_ids", buildJsonArray { memberBotIds.forEach { add(JsonPrimitive(it)) } })
        put("routing_mode", routingMode)
    }
    val body = send("POST", listOf("api", "v1", "bots", "groups"), emptyMap(), payload)
    LiveCoveServeClient.json.decodeFromString(WireBotGroupDTO.serializer(), body).toDomain(l10nProvider?.invoke())
}

internal suspend fun LiveCoveServeClient.deleteBotGroupImpl(id: String) {
    withContext(Dispatchers.IO) {
        send("DELETE", listOf("api", "v1", "bots", "groups", id), emptyMap(), null)
    }
}

internal suspend fun LiveCoveServeClient.sendBotGroupMessageImpl(groupId: String, text: String) {
    withContext(Dispatchers.IO) {
        send("POST", listOf("api", "v1", "bots", "groups", groupId, "messages"), emptyMap(), buildJsonObject { put("text", text) })
    }
}

// MARK: - Wire DTOs

@Serializable private data class BotPauseDTO(val paused: Boolean = false)
@Serializable private data class BotAutomationToggleDTO(val enabled: Boolean = false)

@Serializable
private data class BotAllowedUserDTO(
    val id: String = "",
    val name: String = "",
    val role: String = "Member",
    val source: String = "",
    val channel: String = ""
) {
    fun toDomain() = BotAllowedUser(id.ifEmpty { UUID.randomUUID().toString() }, name, role, source, channel)
}

@Serializable
private data class BotMemoryEntryDTO(
    val id: String = "",
    val date: String = "",
    val fact: String = ""
) {
    fun toDomain() = BotMemoryEntry(id.ifEmpty { UUID.randomUUID().toString() }, date, fact)
}

@Serializable
private data class BotItemDTO(
    val id: String = "",
    val num: Int = 0,
    @SerialName("bot_id") val botId: String = "",
    val status: String = "needs_you",
    val kind: String = "decision",
    val assignee: String = "",
    val title: String = "",
    val detail: String = "",
    val origin: String = "",
    @SerialName("wait_reason") val waitReason: String = "",
    val suggestions: List<String>? = null,
    val resolved: String = "",
    @SerialName("chat_id") val chatId: String = "",
    @SerialName("worker_id") val workerId: String = "",
    @SerialName("created_at") val createdAt: String = ""
) {
    fun toDomain(l10n: CoveL10n? = null) = BotItem(
        id = id.ifEmpty { UUID.randomUUID().toString() },
        num = num,
        botId = botId,
        status = status,
        kind = kind,
        assignee = assignee,
        title = title,
        detail = detail,
        origin = origin,
        waitReason = waitReason,
        suggestions = suggestions.orEmpty(),
        resolved = resolved,
        chatId = chatId,
        workerId = workerId,
        createdAtText = RelativeTimeFormatter.format(createdAt, l10n)
    )
}

@Serializable
private data class BotPermissionOptionDTO(
    // Go's agent.PermissionOption omits json struct tags, so keys are PascalCase.
    @SerialName("ID") val id: String = "",
    @SerialName("Label") val label: String = "",
    @SerialName("Description") val description: String = "",
    @SerialName("LabelKey") val labelKey: String = "",
    @SerialName("DescKey") val descKey: String = "",
    @SerialName("Danger") val danger: Boolean = false,
    @SerialName("Current") val current: Boolean = false
) {
    fun toDomain() = BotPermissionOption(id, label, description, labelKey, descKey, danger, current)
}

@Serializable
private data class BotAutomationDTO(
    val id: String = "",
    val trigger: String = "Schedule",
    val title: String = "",
    val prompt: String = "",
    val schedule: String = "",
    val cron: String = "",
    val once: Boolean = false,
    @SerialName("run_at") val runAt: String = "",
    @SerialName("event_source") val eventSource: String = "",
    @SerialName("event_filter") val eventFilter: String = "",
    val precheck: String = "",
    @SerialName("silent_when_ok") val silentWhenOK: Boolean = false,
    val enabled: Boolean = false,
    @SerialName("last_run") val lastRun: String = ""
) {
    fun toDomain() = BotAutomation(
        id = id.ifEmpty { UUID.randomUUID().toString() },
        trigger = trigger,
        title = title,
        prompt = prompt,
        schedule = schedule,
        cronExpr = cron,
        precheck = precheck,
        silentWhenOK = silentWhenOK,
        enabled = enabled,
        lastRun = lastRun,
        once = once,
        runAt = runAt,
        eventSource = eventSource,
        eventFilter = eventFilter
    )
}

@Serializable
private data class BotActivityEntryDTO(
    val id: String = "",
    val time: String = "",
    val trigger: String = "",
    val summary: String = "",
    val status: String = "ok"
) {
    fun toDomain(l10n: CoveL10n? = null) = BotActivityEntry(id.ifEmpty { UUID.randomUUID().toString() }, RelativeTimeFormatter.format(time, l10n), trigger, summary, status)
}

@Serializable
private data class BotConnectorDTO(
    val id: String = "",
    val kind: String = "",
    val enabled: Boolean = false,
    val target: String = "",
    val workspace: String = "",
    @SerialName("hook_id") val hookId: String = "",
    @SerialName("secret_ref") val secretRef: String = "",
    val settings: Map<String, String>? = null
) {
    fun toDomain() = BotConnector(kind, enabled, target, workspace, hookId, secretRef, settings.orEmpty(), id)
}

@Serializable
private data class BotToolCallDTO(
    val id: String = "",
    val label: String = "",
    val command: String = "",
    val done: Boolean = false,
    val failed: Boolean = false
) {
    fun toDomain(index: Int) = BotToolCall(
        id = id.ifEmpty { "tc-$index-$label" },
        label = label,
        command = command,
        done = done,
        failed = failed
    )
}

@Serializable
private data class BotCreateOfferDTO(
    val name: String = "",
    val purpose: String = "",
    @SerialName("template_id") val templateId: String = "",
    val provider: String = "",
    val model: String = "",
    val avatar: String = "",
    @SerialName("allowed_repos") val allowedRepos: List<String>? = null,
    @SerialName("created_bot_id") val createdBotId: String = ""
) {
    fun toDomain() = BotCreateOffer(
        name = name,
        purpose = purpose,
        templateId = templateId,
        provider = provider,
        model = model,
        avatar = avatar,
        allowedRepos = allowedRepos.orEmpty(),
        createdBotId = createdBotId
    )
}

@Serializable
private data class WireBotAttachmentDTO(
    val index: Int = 0,
    val name: String = "",
    val size: Long = 0L,
    @SerialName("mime_type") val mimeType: String = "",
    @SerialName("is_image") val isImage: Boolean = false,
    val url: String = ""
) {
    fun toDomain() = BotAttachment(
        index = index,
        name = name,
        size = size,
        mimeType = mimeType,
        isImage = isImage,
        url = url
    )
}

@Serializable
private data class WireBotMessageDTO(
    val id: String = "",
    val kind: String = "assistant",
    @SerialName("trigger_kind") val triggerKind: String = "",
    @SerialName("trigger_label") val triggerLabel: String = "",
    val sender: String = "",
    @SerialName("sender_id") val senderId: String = "",
    @SerialName("bot_id") val botId: String = "",
    val channel: String = "",
    @SerialName("auth_status") val authStatus: String = "",
    val text: String = "",
    val thinking: String = "",
    @SerialName("tool_calls") val toolCalls: List<BotToolCallDTO>? = null,
    @SerialName("duration_ms") val durationMs: Long = 0L,
    val streaming: Boolean = false,
    val failed: Boolean = false,
    @SerialName("connector_id") val connectorId: String = "",
    @SerialName("connector_kind") val connectorKind: String = "",
    @SerialName("offer_status") val offerStatus: String = "",
    @SerialName("create_bot_offer") val createBotOffer: BotCreateOfferDTO? = null,
    @SerialName("worker_ref") val workerRef: String = "",
    @SerialName("item_ref") val itemRef: String = "",
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("attachment_meta") val attachmentMeta: List<WireBotAttachmentDTO>? = null
) {
    fun toDomain(l10n: CoveL10n? = null) = BotMessage(
        id = id.ifEmpty { UUID.randomUUID().toString() },
        kind = kind,
        triggerKind = triggerKind,
        triggerLabel = triggerLabel,
        sender = sender,
        senderId = senderId,
        botId = botId,
        channel = channel,
        authStatus = authStatus,
        text = text,
        thinking = thinking,
        toolCalls = toolCalls.orEmpty().mapIndexed { idx, tc -> tc.toDomain(idx) },
        durationMs = durationMs,
        streaming = streaming,
        failed = failed,
        connectorId = connectorId,
        connectorKind = connectorKind,
        offerStatus = offerStatus,
        createBotOffer = createBotOffer?.toDomain(),
        workerRef = workerRef,
        itemRef = itemRef,
        timeText = RelativeTimeFormatter.format(createdAt, l10n),
        attachmentMeta = attachmentMeta.orEmpty().map { it.toDomain() }
    )
}

@Serializable
private data class WireBotChatDTO(
    val id: String = "",
    val title: String = "Home",
    val origin: String = "Home",
    @SerialName("channel_label") val channelLabel: String = "",
    @SerialName("session_id") val sessionId: String = "",
    val messages: List<WireBotMessageDTO>? = null,
    @SerialName("updated_at") val updatedAt: String = ""
) {
    fun toDomain(l10n: CoveL10n? = null) = BotChat(
        id = id.ifEmpty { UUID.randomUUID().toString() },
        title = title.ifBlank { "Home" },
        origin = origin,
        channelLabel = channelLabel,
        sessionId = sessionId,
        messages = messages.orEmpty().map { it.toDomain(l10n) },
        updatedAtText = RelativeTimeFormatter.format(updatedAt, l10n)
    )
}

@Serializable
private data class WireBotWorkerDTO(
    val id: String = "",
    @SerialName("bot_id") val botId: String = "",
    @SerialName("chat_id") val chatId: String = "",
    @SerialName("repo_name") val repoName: String = "",
    val branch: String = "",
    val title: String = "",
    @SerialName("agent_label") val agentLabel: String = "",
    val status: String = "running",
    val added: Int = 0,
    val removed: Int = 0,
    @SerialName("files_count") val filesCount: Int = 0,
    val summary: String = "",
    val messages: List<WireBotMessageDTO>? = null,
    @SerialName("updated_at") val updatedAt: String = ""
) {
    fun toDomain(l10n: CoveL10n? = null) = BotWorker(
        id = id.ifEmpty { UUID.randomUUID().toString() },
        botId = botId,
        chatId = chatId,
        repoName = repoName,
        branch = branch,
        title = title,
        agentLabel = agentLabel,
        status = status,
        added = added,
        removed = removed,
        filesCount = filesCount,
        summary = summary,
        messages = messages.orEmpty().map { it.toDomain(l10n) },
        updatedAtText = RelativeTimeFormatter.format(updatedAt, l10n)
    )
}

@Serializable
private data class BotGoalEntryDTO(
    val at: String = "",
    val plan: String = "",
    val progress: String = "",
    val finding: String = ""
) {
    fun toDomain(index: Int, l10n: CoveL10n? = null) = BotGoalEntry("ge-$index-$at", RelativeTimeFormatter.format(at, l10n), plan, progress, finding)
}

@Serializable
private data class BotGoalDTO(
    val id: String = "",
    val objective: String = "",
    val status: String = "active",
    val helper: String = "",
    @SerialName("run_id") val runId: String = "",
    val error: String = "",
    val skill: String = "",
    val ask: String = "",
    val answer: String = "",
    val journal: List<BotGoalEntryDTO>? = null
) {
    fun toDomain(l10n: CoveL10n? = null) = BotGoal(
        id = id.ifEmpty { UUID.randomUUID().toString() },
        objective = objective,
        status = status,
        helper = helper,
        runId = runId,
        error = error,
        skill = skill,
        ask = ask,
        answer = answer,
        journal = journal.orEmpty().mapIndexed { i, e -> e.toDomain(i, l10n) }
    )
}

@Serializable
private data class BotGoalBoardDTO(
    val mode: String = "suggest",
    val limit: Int = 6,
    val day: String = "",
    val used: Int = 0,
    val goals: List<BotGoalDTO>? = null
) {
    fun toDomain(l10n: CoveL10n? = null) = BotGoalBoard(
        mode = mode.ifBlank { "suggest" },
        limit = if (limit > 0) limit else 6,
        day = day,
        used = used,
        goals = goals.orEmpty().map { it.toDomain(l10n) }
    )
}

@Serializable
private data class WireBotDTO(
    val id: String = "",
    val name: String = "",
    val slug: String = "",
    val avatar: String = "whale",
    val purpose: String = "",
    val paused: Boolean = false,
    val provider: String = "claude",
    val model: String = "",
    val effort: String = "",
    @SerialName("permission_mode") val permissionMode: String = "Ask for approval",
    @SerialName("allowed_repos") val allowedRepos: List<String>? = null,
    val abilities: List<String>? = null,
    @SerialName("tidy_up") val tidyUp: Boolean = true,
    @SerialName("look_around") val lookAround: Boolean = false,
    @SerialName("auto_memory") val autoMemory: Boolean = true,
    @SerialName("who_can_ask") val whoCanAsk: List<BotAllowedUserDTO>? = null,
    val connectors: List<BotConnectorDTO>? = null,
    val automations: List<BotAutomationDTO>? = null,
    val items: List<BotItemDTO>? = null,
    val chats: List<WireBotChatDTO>? = null,
    val workers: List<WireBotWorkerDTO>? = null,
    val memories: List<BotMemoryEntryDTO>? = null,
    val activity: List<BotActivityEntryDTO>? = null,
    val soul: String = "",
    val heartbeat: String = "",
    @SerialName("updated_at") val updatedAt: String = ""
) {
    fun toDomain(l10n: CoveL10n? = null) = BotModel(
        id = id,
        name = name.ifBlank { id },
        slug = slug.ifBlank { id },
        avatar = avatar.ifBlank { "whale" },
        purpose = purpose,
        paused = paused,
        provider = provider.ifBlank { "claude" },
        model = model,
        effort = effort,
        permissionMode = permissionMode.ifBlank { "Ask for approval" },
        allowedRepos = allowedRepos.orEmpty(),
        abilities = abilities.orEmpty(),
        tidyUp = tidyUp,
        lookAround = lookAround,
        autoMemory = autoMemory,
        whoCanAsk = whoCanAsk.orEmpty().map { it.toDomain() },
        connectors = connectors.orEmpty().map { it.toDomain() },
        automations = automations.orEmpty().map { it.toDomain() },
        items = items.orEmpty().map { it.toDomain(l10n) },
        chats = chats.orEmpty().map { it.toDomain(l10n) },
        workers = workers.orEmpty().map { it.toDomain(l10n) },
        memories = memories.orEmpty().map { it.toDomain() },
        activity = activity.orEmpty().map { it.toDomain(l10n) },
        soul = soul,
        heartbeat = heartbeat,
        updatedAtText = RelativeTimeFormatter.format(updatedAt, l10n)
    )
}

@Serializable
private data class WireBotGroupDTO(
    val id: String = "",
    val name: String = "Group",
    @SerialName("member_bot_ids") val memberBotIds: List<String>? = null,
    @SerialName("reply_mode") val replyMode: String = "mention",
    val messages: List<WireBotMessageDTO>? = null,
    @SerialName("updated_at") val updatedAt: String = ""
) {
    fun toDomain(l10n: CoveL10n? = null) = BotGroup(
        id = id,
        name = name.ifBlank { "Group" },
        memberBotIds = memberBotIds.orEmpty(),
        replyMode = replyMode.ifBlank { "mention" },
        messages = messages.orEmpty().map { it.toDomain(l10n) },
        updatedAtText = RelativeTimeFormatter.format(updatedAt, l10n)
    )
}

@Serializable
private data class BotsSnapshotDTO(
    val modes: Map<String, List<BotPermissionOptionDTO>>? = null,
    val goals: Map<String, BotGoalBoardDTO>? = null,
    @SerialName("connector_status") val connectorStatus: Map<String, String>? = null,
    val bots: List<WireBotDTO>? = null,
    val groups: List<WireBotGroupDTO>? = null,
    @SerialName("active_runs") val activeRuns: List<String>? = null,
    val repos: List<String>? = null,
    @SerialName("event_seq") val eventSeq: Long = 0L
) {
    fun toDomain(l10n: CoveL10n? = null) = BotsSnapshot(
        bots = bots.orEmpty().map { it.toDomain(l10n) },
        groups = groups.orEmpty().map { it.toDomain(l10n) },
        goals = goals.orEmpty().mapValues { it.value.toDomain(l10n) },
        modes = modes.orEmpty().mapValues { (_, list) -> list.map { it.toDomain() }.filter { it.id.isNotEmpty() } },
        connectorStatus = connectorStatus.orEmpty(),
        activeRuns = activeRuns.orEmpty(),
        repos = repos.orEmpty(),
        eventSeq = eventSeq
    )
}

@Serializable
private data class BotWorkerFileChangeDTO(
    @SerialName("Name") val name: String = "",
    @SerialName("Path") val path: String = "",
    @SerialName("ChangeKind") val changeKind: String = "M",
    @SerialName("OldContent") val oldContent: String = "",
    @SerialName("NewContent") val newContent: String = ""
) {
    fun toDomain(l10n: CoveL10n? = null) = BotDiffBuilder.buildDiffFile(name, path, changeKind, oldContent, newContent, l10n)
}

@Serializable
private data class BotWorkerDiffResponseDTO(
    val files: List<BotWorkerFileChangeDTO>? = null
)
