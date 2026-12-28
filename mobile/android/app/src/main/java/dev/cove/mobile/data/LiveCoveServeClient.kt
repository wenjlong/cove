package dev.cove.mobile.data

import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.*
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.withContext
import kotlinx.coroutines.suspendCancellableCoroutine
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Response
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.MultipartBody
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.net.Proxy
import java.security.MessageDigest
import java.net.URLDecoder
import java.time.Duration
import java.time.Instant
import java.time.OffsetDateTime
import java.time.ZoneId
import java.util.concurrent.TimeUnit

sealed class CoveRemoteException(message: String) : Exception(message) {
    class InvalidUrl : CoveRemoteException("Invalid host address")
    class InsecurePublicHttp : CoveRemoteException("Public hosts must use HTTPS")
    class InvalidPairingInput : CoveRemoteException("Invalid pairing QR or code")
    class NotConnected : CoveRemoteException("Host not connected")
    class Unauthorized : CoveRemoteException("Device authorization expired")
    class ForbiddenScope(val requiredScope: String, message: String) : CoveRemoteException(message)
    class WorktreeIgnored(val count: Int, message: String) : CoveRemoteException(message)
    class ControlConflict(val controllerName: String, message: String) : CoveRemoteException(message)
    class BotsUnsupported : CoveRemoteException("Remote host does not support Bots API")
    class HttpError(val code: Int, val body: String) : CoveRemoteException("Host error ($code): $body")
}

internal fun CoveRemoteException.localizedText(l10n: CoveL10n): String = when (this) {
    is CoveRemoteException.InvalidUrl -> l10n.t("error.invalidUrl")
    is CoveRemoteException.InsecurePublicHttp -> l10n.t("error.insecurePublicHttp")
    is CoveRemoteException.InvalidPairingInput -> l10n.t("error.invalidPairingInput")
    is CoveRemoteException.NotConnected -> l10n.t("error.notConnected")
    is CoveRemoteException.Unauthorized -> l10n.t("error.unauthorized")
    is CoveRemoteException.ForbiddenScope -> l10n.tf("error.forbiddenScope", mapOf("scope" to requiredScope))
    is CoveRemoteException.WorktreeIgnored -> message.orEmpty()
    is CoveRemoteException.ControlConflict -> if (controllerName.isNotBlank()) {
        l10n.tf("error.controlConflict", mapOf("device" to controllerName))
    } else message.orEmpty()
    is CoveRemoteException.BotsUnsupported -> l10n.t("error.botsUnsupported")
    is CoveRemoteException.HttpError -> l10n.tf("error.httpError", mapOf("code" to "$code", "body" to body))
}

/**
 * Transport policy allowing plain HTTP only for localhost, RFC1918 private networks,
 * and Tailscale CGNAT (`100.64.0.0/10`) while requiring HTTPS for public hostnames.
 * Enforced in the client & pairing layers because Android's network_security_config XML
 * does not support CIDR range rules.
 */
object CoveTransportPolicy {
    fun isPlainHttpAllowed(rawHost: String): Boolean {
        var host = rawHost.trim().lowercase()
        if (host.startsWith("[") && host.endsWith("]")) {
            host = host.substring(1, host.length - 1)
        }
        if (host.isEmpty()) return false
        if (host == "localhost" || host.endsWith(".localhost") || host == "::1") return true

        val ipv4 = parseIPv4(host)
        if (ipv4 != null) {
            val a = ipv4[0]
            val b = ipv4[1]
            if (a == 127) return true                     // 127.0.0.0/8 loopback
            if (a == 10) return true                      // 10.0.0.0/8 RFC1918
            if (a == 172 && b in 16..31) return true      // 172.16.0.0/12 RFC1918
            if (a == 192 && b == 168) return true         // 192.168.0.0/16 RFC1918
            if (a == 100 && b in 64..127) return true     // 100.64.0.0/10 Tailscale CGNAT
            if (a == 169 && b == 254) return true         // 169.254.0.0/16 link-local
            return false
        }

        if (host.contains(':')) {
            val first = host.substringBefore(':').toIntOrNull(16) ?: return false
            if ((first and 0xFE00) == 0xFC00) return true // fc00::/7 ULA
            if ((first and 0xFFC0) == 0xFE80) return true // fe80::/10 link-local
        }
        return false
    }

    fun isInsecureHttp(url: HttpUrl): Boolean = url.scheme.equals("http", ignoreCase = true)

    fun isInsecureHttp(rawHost: String): Boolean {
        val url = LiveCoveServeClient.normalizeBaseUrl(rawHost) ?: return false
        return isInsecureHttp(url)
    }

    fun validate(url: HttpUrl) {
        if (isInsecureHttp(url) && !isPlainHttpAllowed(url.host)) {
            throw CoveRemoteException.InsecurePublicHttp()
        }
    }

    private fun parseIPv4(host: String): IntArray? {
        val parts = host.split('.')
        if (parts.size != 4) return null
        val out = IntArray(4)
        for (i in 0..3) {
            val v = parts[i].toIntOrNull() ?: return null
            if (v !in 0..255) return null
            out[i] = v
        }
        return out
    }
}

internal fun formatRemoteError(error: Throwable, l10n: CoveL10n): String =
    if (error is CoveRemoteException) error.localizedText(l10n) else error.message.orEmpty()

class LiveCoveServeClient(
    val credentials: PairedHostCredentials,
    internal val httpClient: OkHttpClient = defaultHttpClient(),
    internal val sseClient: OkHttpClient = defaultSSEClient(),
    internal val l10nProvider: (() -> CoveL10n?)? = null
) : CoveBackendClient {

    internal val baseUrl: HttpUrl = (normalizeBaseUrl(credentials.baseURL)
        ?: throw CoveRemoteException.InvalidUrl()).also { CoveTransportPolicy.validate(it) }

    companion object {
        private val jsonMedia = "application/json; charset=utf-8".toMediaType()
        private val octetMedia = "application/octet-stream".toMediaType()
        val json = Json {
            ignoreUnknownKeys = true
            coerceInputValues = true
            isLenient = true
        }

        // Bypass system HTTP proxy (e.g. Clash/Surge on phone or emulator) so direct
        // LAN and Tailscale connections never get routed to an unreachable proxy or buffered.
        fun defaultHttpClient(): OkHttpClient = OkHttpClient.Builder()
            .proxy(Proxy.NO_PROXY)
            .connectTimeout(10, TimeUnit.SECONDS)
            .readTimeout(25, TimeUnit.SECONDS)
            .writeTimeout(25, TimeUnit.SECONDS)
            .build()

        fun defaultSSEClient(): OkHttpClient = OkHttpClient.Builder()
            .proxy(Proxy.NO_PROXY)
            .connectTimeout(10, TimeUnit.SECONDS)
            .readTimeout(0, TimeUnit.MILLISECONDS) // Long-lived SSE stream
            .retryOnConnectionFailure(true)
            .build()

        fun normalizeBaseUrl(raw: String): HttpUrl? {
            var trimmed = raw.trim()
            if (trimmed.isEmpty()) return null
            if (!trimmed.startsWith("http://", ignoreCase = true) && !trimmed.startsWith("https://", ignoreCase = true)) {
                trimmed = "http://$trimmed"
            }
            while (trimmed.endsWith("/")) {
                trimmed = trimmed.dropLast(1)
            }
            val parsed = trimmed.toHttpUrlOrNull() ?: return null
            return if (parsed.host.isNotBlank()) parsed else null
        }

        fun parsePairingUri(raw: String): Pair<String, String>? {
            val trimmed = raw.trim()
            if (trimmed.isEmpty()) return null
            val uri = runCatching { java.net.URI(trimmed) }.getOrNull() ?: return null
            if (!uri.scheme.equals("cove", ignoreCase = true)) return null
            if (!uri.host.equals("pair", ignoreCase = true)) return null
            if (uri.userInfo != null || uri.port != -1) return null
            val path = uri.rawPath.orEmpty()
            if (path.isNotEmpty() && path != "/") return null
            val rawQuery = uri.rawQuery?.takeIf { it.isNotEmpty() } ?: return null
            var host = ""
            var code = ""
            for (part in rawQuery.split('&')) {
                val eq = part.indexOf('=')
                if (eq <= 0) continue
                val k = runCatching { URLDecoder.decode(part.substring(0, eq), "UTF-8") }.getOrNull() ?: return null
                val v = runCatching { URLDecoder.decode(part.substring(eq + 1), "UTF-8").trim() }.getOrNull() ?: return null
                when (k) {
                    "host" -> host = v
                    "code" -> code = v
                }
            }
            if (host.isEmpty() || code.isEmpty()) return null
            if (host.any { it.isWhitespace() }) return null
            val hasScheme = host.contains("://")
            if (hasScheme && !host.startsWith("http://", ignoreCase = true) && !host.startsWith("https://", ignoreCase = true)) {
                return null
            }
            val normalized = normalizeBaseUrl(host) ?: return null
            if (normalized.scheme != "http" && normalized.scheme != "https") return null
            return host to code
        }

        suspend fun pair(
            rawHost: String,
            code: String,
            deviceName: String,
            clientID: String = "",
            httpClient: OkHttpClient = defaultHttpClient()
        ): Pair<PairedHostCredentials, HostProfile> = withContext(Dispatchers.IO) {
            val base = normalizeBaseUrl(rawHost) ?: throw CoveRemoteException.InvalidUrl()
            CoveTransportPolicy.validate(base)
            val cleanCode = code.trim()
            if (cleanCode.isEmpty()) throw CoveRemoteException.InvalidPairingInput()

            val payload = buildJsonObject {
                put("code", cleanCode)
                put("device_name", deviceName)
                if (clientID.isNotEmpty()) put("client_id", clientID)
            }.toString()

            val url = base.newBuilder().addPathSegments("api/v1/pair").build()
            val req = Request.Builder()
                .url(url)
                .post(payload.toRequestBody(jsonMedia))
                .build()

            val startNs = System.nanoTime()
            httpClient.newCall(req).execute().use { resp ->
                val bodyStr = resp.body?.string().orEmpty()
                val latencyMs = maxOf(1, ((System.nanoTime() - startNs) / 1_000_000L).toInt())
                validateResponse(resp.code, bodyStr)
                val dto = json.decodeFromString(PairResponseDTO.serializer(), bodyStr)
                val creds = PairedHostCredentials(
                    baseURL = base.toString().trimEnd('/'),
                    token = dto.token,
                    deviceID = dto.deviceId,
                    hostName = dto.host.name
                )
                val profile = HostProfile(
                    id = dto.host.id,
                    name = dto.host.name,
                    tailscaleHost = dto.host.tailscaleHost.ifEmpty { creds.baseURL },
                    latencyMs = latencyMs,
                    isOnline = true,
                    sseConnected = true,
                    version = dto.host.version,
                    latencyHistory = List(10) { latencyMs.toDouble() },
                    capabilities = dto.host.capabilities.orEmpty()
                )
                creds to profile
            }
        }

        internal fun validateResponse(code: Int, bodyStr: String) {
            if (code == 401) throw CoveRemoteException.Unauthorized()
            if (code !in 200..299) {
                val error = runCatching { json.decodeFromString(ErrorDTO.serializer(), bodyStr) }.getOrNull()
                val errMsg = error?.error?.takeIf { it.isNotBlank() } ?: bodyStr.ifBlank { "HTTP $code" }
                val requiredScope = error?.requiredScope.orEmpty()
                if (code == 403 && requiredScope.isNotEmpty()) {
                    throw CoveRemoteException.ForbiddenScope(requiredScope, errMsg)
                }
                val ignored = error?.ignoredPaths ?: 0
                if (code == 409 && ignored > 0) throw CoveRemoteException.WorktreeIgnored(ignored, errMsg)
                if (code == 409 && error?.code == "control_conflict") {
                    throw CoveRemoteException.ControlConflict(error.controller?.deviceName.orEmpty(), errMsg)
                }
                throw CoveRemoteException.HttpError(code, errMsg)
            }
        }
    }

    override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot = withContext(Dispatchers.IO) {
        val startNs = System.nanoTime()
        val query = if (refreshDiffs) mapOf("refresh" to "1") else emptyMap()
        val body = send("GET", listOf("api", "v1", "snapshot"), query, null)
        val latencyMs = maxOf(1, ((System.nanoTime() - startNs) / 1_000_000L).toInt())
        val dto = json.decodeFromString(SnapshotDTO.serializer(), body)
        dto.toDomain(baseUrl.toString().trimEnd('/'), latencyMs, l10nProvider?.invoke())
    }

    override suspend fun fetchThread(id: String): AgentThread = withContext(Dispatchers.IO) {
        val body = send("GET", listOf("api", "v1", "threads", id), emptyMap(), null)
        json.decodeFromString(ThreadDTO.serializer(), body).toDomain(l10nProvider?.invoke())
    }

    internal suspend fun fetchMessageImage(
        threadID: String,
        messageID: String,
        image: ChatImage,
        maxDimension: Int = DEFAULT_CHAT_IMAGE_MAX_PIXELS
    ): ByteArray =
        suspendCancellableCoroutine { continuation ->
            val limit = 10L * 1024 * 1024
            val request = Request.Builder()
            if (image.url != null) {
                val url = image.url.toHttpUrlOrNull()
                if (url == null || !url.isHttps) {
                    continuation.resumeWith(Result.failure(IOException("Invalid image URL")))
                    return@suspendCancellableCoroutine
                }
                request.url(url)
            } else {
                val urlBuilder = baseUrl.newBuilder().addPathSegments("api/v1/threads")
                    .addPathSegment(threadID).addPathSegment("messages")
                    .addPathSegment(messageID).addPathSegment("images")
                    .addPathSegment(image.id)
                if (maxDimension > 0) {
                    urlBuilder.addQueryParameter("w", maxDimension.toString())
                }
                request.url(urlBuilder.build())
                    .header("Authorization", "Bearer ${credentials.token}")
            }
            val call = httpClient.newCall(request.build())
            continuation.invokeOnCancellation { call.cancel() }
            call.enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) {
                    continuation.resumeWith(Result.failure(e))
                }

                override fun onResponse(call: Call, response: Response) {
                    continuation.resumeWith(runCatching {
                        response.use {
                            val body = it.body
                            if (!it.isSuccessful || body == null || body.contentType()?.type != "image") {
                                throw IOException("Image unavailable")
                            }
                            val source = body.source()
                            if (source.request(limit + 1)) throw IOException("Image too large")
                            source.readByteArray()
                        }
                    })
                }
            })
        }

    internal suspend fun downloadMessageFile(
        threadID: String,
        messageID: String,
        file: ChatFile,
        cacheDir: File
    ): File = withContext(Dispatchers.IO) {
        val maxBytes = 50L * 1024 * 1024
        val hostDigest = MessageDigest.getInstance("SHA-256")
            .digest(credentials.baseURL.toByteArray(Charsets.UTF_8))
            .take(8)
            .joinToString("") { "%02x".format(it) }
        fun safeSeg(raw: String): String {
            val cleaned = raw.trim().map { ch ->
                if (ch.isISOControl() || ch == '/' || ch == '\\' || ch == ':' || ch == '*' || ch == '?' || ch == '"' || ch == '<' || ch == '>' || ch == '|') '_' else ch
            }.joinToString("")
            return if (cleaned.isEmpty() || cleaned == "." || cleaned == "..") "file" else cleaned
        }
        val versionTag = safeSeg(file.version?.takeIf { it.isNotBlank() } ?: messageID)
        val slotDir = File(File(File(cacheDir, "downloads"), hostDigest), "${safeSeg(threadID)}-${safeSeg(file.id)}-$versionTag")
        val target = File(slotDir, safeSeg(file.name))
        if (target.isFile && target.length() > 0L && (file.size == null || file.size <= 0L || target.length() == file.size)) {
            return@withContext target
        }

        val url = baseUrl.newBuilder()
            .addPathSegments("api/v1/threads")
            .addPathSegment(threadID)
            .addPathSegment("messages")
            .addPathSegment(messageID)
            .addPathSegment("files")
            .addPathSegment(file.id)
            .addQueryParameter("download", "1")
            .build()
        val request = Request.Builder()
            .url(url)
            .header("Authorization", "Bearer ${credentials.token}")
            .build()

        val downloadClient = httpClient.newBuilder()
            .readTimeout(120, TimeUnit.SECONDS)
            .build()

        suspendCancellableCoroutine { continuation ->
            val call = downloadClient.newCall(request)
            continuation.invokeOnCancellation { call.cancel() }
            call.enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) {
                    continuation.resumeWith(Result.failure(e))
                }

                override fun onResponse(call: Call, response: Response) {
                    continuation.resumeWith(runCatching {
                        response.use { res ->
                            val body = res.body
                            if (!res.isSuccessful || body == null) {
                                throw IOException("File unavailable (${res.code})")
                            }
                            if (!slotDir.exists() && !slotDir.mkdirs()) {
                                throw IOException("Could not create cache directory")
                            }
                            val tmp = File.createTempFile(".part-", ".tmp", slotDir)
                            try {
                                var total = 0L
                                val buf = ByteArray(16 * 1024)
                                body.byteStream().use { input ->
                                    FileOutputStream(tmp).use { out ->
                                        while (true) {
                                            val n = input.read(buf)
                                            if (n < 0) break
                                            total += n
                                            if (total > maxBytes) {
                                                throw IOException("File exceeds 50 MiB limit")
                                            }
                                            out.write(buf, 0, n)
                                        }
                                    }
                                }
                                if (total <= 0L) {
                                    throw IOException("Empty file")
                                }
                                if (target.exists()) target.delete()
                                if (!tmp.renameTo(target)) {
                                    tmp.copyTo(target, overwrite = true)
                                    tmp.delete()
                                }
                                target
                            } catch (e: Exception) {
                                tmp.delete()
                                throw e
                            }
                        }
                    })
                }
            })
        }
    }

    override suspend fun fetchThreadDiffs(id: String): List<DiffFile> = withContext(Dispatchers.IO) {
        val body = send("GET", listOf("api", "v1", "threads", id, "diff"), emptyMap(), null)
        json.decodeFromString(DiffListDTO.serializer(), body).files.map { it.toDomain() }
    }

    override suspend fun listDirectory(path: String): HostDirListing = withContext(Dispatchers.IO) {
        val query = if (path.isNotEmpty()) mapOf("path" to path) else emptyMap()
        val body = send("GET", listOf("api", "v1", "fs", "list"), query, null)
        json.decodeFromString(DirListingDTO.serializer(), body).toDomain()
    }

    override suspend fun registerRepo(path: String): HostRepo = withContext(Dispatchers.IO) {
        val payload = buildJsonObject { put("path", path) }
        val body = send("POST", listOf("api", "v1", "repos"), emptyMap(), payload)
        json.decodeFromString(RepoDTO.serializer(), body).toDomain()
    }

    override suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?) {
        withContext(Dispatchers.IO) {
            val payload = buildJsonObject {
                put("cancel", answers == null)
                put("answers", buildJsonArray {
                    for (answer in answers.orEmpty()) {
                        add(buildJsonObject {
                            put("selected", buildJsonArray { answer.selected.forEach { add(JsonPrimitive(it)) } })
                            put("other", answer.other)
                        })
                    }
                })
            }
            send("POST", listOf("api", "v1", "threads", threadID, "questions", questionID), emptyMap(), payload)
        }
    }

    override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {
        withContext(Dispatchers.IO) {
            val payload = buildJsonObject { put("decision", decision.wireValue) }
            send("POST", listOf("api", "v1", "approvals", id), emptyMap(), payload)
        }
    }

    override suspend fun sendMessage(
        threadID: String,
        text: String,
        chips: List<ComposerChip>,
        mode: PermissionMode
    ): String = withContext(Dispatchers.IO) {
        val quoted = chips.filter { it.kind == ComposerChip.Kind.FILE && it.attachmentData == null }.map { it.label }
        val attachedSummary = if (chips.isEmpty()) "" else chips.joinToString(" · ") { it.summaryLabel }
        val attachments = chips.filter { it.attachmentData != null }
        val metadata = buildJsonObject {
            put("text", text)
            put("attached_summary", attachedSummary)
            put("quoted_files", buildJsonArray { quoted.forEach { add(JsonPrimitive(it)) } })
            put("permission_mode", mode.wireValue)
        }
        if (attachments.isEmpty()) {
            send("POST", listOf("api", "v1", "threads", threadID, "messages"), emptyMap(), metadata)
            return@withContext ""
        }
        try {
            sendMultipartAttachments(listOf("api", "v1", "threads", threadID, "messages", "attachments"), metadata, attachments)
        } catch (e: CoveRemoteException.HttpError) {
            if (e.code != 400 || !e.body.contains("invalid attachment message", ignoreCase = true)) {
                throw e
            }
            // Fall back to legacy JSON+Base64 when paired with an older cove-serve host.
            val legacy = buildJsonObject {
                put("text", text)
                put("attached_summary", attachedSummary)
                put("quoted_files", buildJsonArray { quoted.forEach { add(JsonPrimitive(it)) } })
                put("permission_mode", mode.wireValue)
                put("attachments", buildJsonArray {
                    attachments.forEach { chip ->
                        add(buildJsonObject {
                            put("name", chip.label)
                            put("data", java.util.Base64.getEncoder().encodeToString(checkNotNull(chip.attachmentData)))
                        })
                    }
                })
            }
            send("POST", listOf("api", "v1", "threads", threadID, "messages", "attachments"), emptyMap(), legacy)
        }
        ""
    }

    private fun sendMultipartAttachments(pathSegments: List<String>, metadata: JsonObject, attachments: List<ComposerChip>): String {
        val multipart = MultipartBody.Builder().setType(MultipartBody.FORM)
            .addFormDataPart("metadata", null, metadata.toString().toRequestBody(jsonMedia))
        attachments.forEach { chip ->
            val safeName = chip.label.replace('\\', '_').replace('"', '_').replace("\r", "").replace("\n", "")
            multipart.addFormDataPart("file", safeName, checkNotNull(chip.attachmentData).toRequestBody(octetMedia))
        }
        val ub = baseUrl.newBuilder()
        pathSegments.forEach { ub.addPathSegment(it) }
        val req = Request.Builder()
            .url(ub.build())
            .header("Authorization", "Bearer ${credentials.token}")
            .post(multipart.build())
            .build()
        httpClient.newCall(req).execute().use { resp ->
            val str = resp.body?.string().orEmpty()
            validateResponse(resp.code, str)
            return str
        }
    }

    internal suspend fun updateQueue(threadId: String, messageId: String, action: QueueAction) {
        withContext(Dispatchers.IO) {
            send("POST", listOf("api", "v1", "threads", threadId, "queue", messageId, action.wireValue), emptyMap(), null)
        }
    }

    override suspend fun cancelThread(threadID: String) {
        withContext(Dispatchers.IO) {
            send("POST", listOf("api", "v1", "threads", threadID, "cancel"), emptyMap(), buildJsonObject {})
        }
    }

    override suspend fun createThread(draft: NewTaskDraft): AgentThread = withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("workspace_mode", draft.workspaceMode.apiValue)
            put("base_branch", draft.baseBranch)
            put("provider", draft.provider.apiId)
            put("prompt", draft.prompt)
            if (draft.permissionMode.wireValue.isNotEmpty()) put("permission_mode", draft.permissionMode.wireValue)
            val chosenEffort = draft.effort.ifEmpty { draft.model?.effectiveDefaultEffort.orEmpty() }
            draft.model?.let { model ->
                put("model_label", model.label)
                put("model_id", model.id)
            }
            if (chosenEffort.isNotEmpty() || draft.model != null) {
                put("effort", chosenEffort)
            }
            if (draft.repoPath.isNotEmpty()) put("repo_path", draft.repoPath)
            if (draft.repoName.isNotEmpty()) put("repo_name", draft.repoName)
        }
        val body = send("POST", listOf("api", "v1", "threads"), emptyMap(), payload)
        json.decodeFromString(ThreadDTO.serializer(), body).toDomain(l10nProvider?.invoke())
    }

    suspend fun setThreadUnread(threadId: String, unread: Boolean) {
        withContext(Dispatchers.IO) {
            val payload = buildJsonObject { put("unread", unread) }
            send("PUT", listOf("api", "v1", "threads", threadId, "unread"), emptyMap(), payload)
        }
    }

    override suspend fun updateThreadModel(
        threadID: String,
        modelID: String,
        modelLabel: String,
        effort: String
    ): AgentThread = withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("model_id", modelID)
            put("model_label", modelLabel)
            put("effort", effort)
        }
        val body = send("PATCH", listOf("api", "v1", "threads", threadID), emptyMap(), payload)
        json.decodeFromString(ThreadDTO.serializer(), body).toDomain(l10nProvider?.invoke())
    }

    override suspend fun updateThreadServiceTier(threadID: String, serviceTier: String): AgentThread = withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("service_tier", serviceTier)
        }
        val body = send("PATCH", listOf("api", "v1", "threads", threadID), emptyMap(), payload)
        json.decodeFromString(ThreadDTO.serializer(), body).toDomain(l10nProvider?.invoke())
    }

    override suspend fun fetchThreadPR(threadID: String): PRDetails = withContext(Dispatchers.IO) {
        val body = send("GET", listOf("api", "v1", "threads", threadID, "pr"), emptyMap(), null)
        json.decodeFromString(PRDetailsDTO.serializer(), body).toDomain()
    }

    override suspend fun refreshThreadPR(threadID: String): PRDetails = withContext(Dispatchers.IO) {
        val body = send("POST", listOf("api", "v1", "threads", threadID, "pr", "refresh"), emptyMap(), buildJsonObject {})
        json.decodeFromString(PRDetailsDTO.serializer(), body).toDomain()
    }

    override suspend fun fetchPRRunLogs(threadID: String, runID: String): String = withContext(Dispatchers.IO) {
        val body = send("GET", listOf("api", "v1", "threads", threadID, "pr", "runs", runID, "logs"), emptyMap(), null)
        json.decodeFromString(PRRunLogsDTO.serializer(), body).logs
    }

    override suspend fun rerunPRRun(threadID: String, runID: String): GitCommitResult = withContext(Dispatchers.IO) {
        val body = send("POST", listOf("api", "v1", "threads", threadID, "pr", "runs", runID, "rerun"), emptyMap(), buildJsonObject {})
        val dto = json.decodeFromString(GitActionResultDTO.serializer(), body)
        GitCommitResult(ok = dto.ok, output = dto.output)
    }

    override suspend fun commitThreadChanges(threadID: String, message: String): GitCommitResult = withContext(Dispatchers.IO) {
        val payload = buildJsonObject { put("message", message) }
        val body = send(
            "POST",
            listOf("api", "v1", "threads", threadID, "git", "commit"),
            emptyMap(),
            payload,
            softControlHeaders()
        )
        val dto = json.decodeFromString(GitActionResultDTO.serializer(), body)
        GitCommitResult(ok = dto.ok, output = dto.output)
    }

    override suspend fun createThreadPR(threadID: String, title: String, body: String): GitPRResult = withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("title", title)
            put("body", body)
        }
        val resp = send(
            "POST",
            listOf("api", "v1", "threads", threadID, "git", "pr"),
            emptyMap(),
            payload,
            softControlHeaders()
        )
        val dto = json.decodeFromString(GitPRResultDTO.serializer(), resp)
        GitPRResult(number = dto.number, url = dto.url)
    }

    override suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean) {
        withContext(Dispatchers.IO) {
            val query = buildMap {
                if (removeWorktree) put("remove_worktree", "1")
                if (removeWorktree && discardIgnored) put("discard_ignored", "1")
            }
            send("DELETE", listOf("api", "v1", "threads", threadID), query, null)
        }
    }

    override suspend fun listThreadFiles(threadID: String, path: String): List<HostFileEntry> =
        listThreadFilesImpl(threadID, path)

    override suspend fun readThreadFile(threadID: String, path: String): HostFileContent =
        readThreadFileImpl(threadID, path)

    override suspend fun writeThreadFile(threadID: String, path: String, content: String, force: Boolean) =
        writeThreadFileImpl(threadID, path, content, force)

    override suspend fun upsertReviewNote(threadID: String, note: ReviewNote): List<ReviewNote> =
        upsertReviewNoteImpl(threadID, note)

    override suspend fun deleteReviewNote(threadID: String, noteID: String): List<ReviewNote> =
        deleteReviewNoteImpl(threadID, noteID)

    override suspend fun listTerminals(threadID: String): List<TerminalInfo> = listTerminalsImpl(threadID)

    override suspend fun createTerminal(input: TerminalCreateInput): TerminalInfo = createTerminalImpl(input)

    override suspend fun deleteTerminal(id: String) = deleteTerminalImpl(id)

    override suspend fun takeTerminalControl(id: String): TerminalInfo = takeTerminalControlImpl(id)

    override suspend fun openTerminalSocket(id: String, callbacks: TerminalSocketCallbacks): TerminalSocketHandle =
        openTerminalSocketImpl(id, callbacks)

    override suspend fun fetchDevices(): List<PairedDeviceInfo> = withContext(Dispatchers.IO) {
        val body = send("GET", listOf("api", "v1", "devices"), emptyMap(), null)
        val dto = json.decodeFromString(DevicesListDTO.serializer(), body)
        dto.devices.orEmpty().map { it.toDomain(credentials.deviceID, l10nProvider?.invoke()) }
    }

    override suspend fun revokeDevice(id: String) {
        withContext(Dispatchers.IO) {
            send("DELETE", listOf("api", "v1", "devices", id), emptyMap(), null)
        }
    }

    override suspend fun fetchHostQuota(): List<HostQuotaEntry>? = withContext(Dispatchers.IO) {
        try {
            val body = send("GET", listOf("api", "v1", "host", "quota"), emptyMap(), null)
            val dto = json.decodeFromString(HostQuotaResponseDTO.serializer(), body)
            dto.quotas.orEmpty().map { it.toDomain() }
        } catch (e: CoveRemoteException.HttpError) {
            if (e.code == 501 || e.code == 404) null else throw e
        }
    }

    override suspend fun fetchBotsSnapshot(): BotsSnapshot = fetchBotsSnapshotImpl()
    override suspend fun createBot(draft: BotCreateDraft): BotModel = createBotImpl(draft)
    override suspend fun deleteBot(id: String) = deleteBotImpl(id)
    override suspend fun toggleBotPause(id: String): Boolean = toggleBotPauseImpl(id)
    override suspend fun patchBot(id: String, patch: BotPatchDraft): BotModel = patchBotImpl(id, patch)
    override suspend fun createBotChat(botId: String, title: String): BotChat = createBotChatImpl(botId, title)
    override suspend fun deleteBotChat(botId: String, chatId: String) = deleteBotChatImpl(botId, chatId)
    override suspend fun resetBotChat(botId: String, chatId: String) = resetBotChatImpl(botId, chatId)
    override suspend fun sendBotChatMessage(botId: String, chatId: String, text: String) = sendBotChatMessageImpl(botId, chatId, text)
    override suspend fun sendBotChatMessageWithAttachments(
        botId: String,
        chatId: String,
        text: String,
        attachments: List<ComposerChip>
    ) = sendBotChatMessageWithAttachmentsImpl(botId, chatId, text, attachments)

    override suspend fun cancelBotChat(botId: String, chatId: String) = cancelBotChatImpl(botId, chatId)
    override suspend fun dispatchBotWorker(botId: String, chatId: String, repo: String, prompt: String): BotWorker = dispatchBotWorkerImpl(botId, chatId, repo, prompt)
    override suspend fun fetchBotWorkerDiff(botId: String, workerId: String): List<DiffFile> = fetchBotWorkerDiffImpl(botId, workerId)
    override suspend fun sendBotWorkerMessage(botId: String, workerId: String, text: String) = sendBotWorkerMessageImpl(botId, workerId, text)
    override suspend fun sendBotWorkerMessageWithAttachments(
        botId: String,
        workerId: String,
        text: String,
        attachments: List<ComposerChip>
    ) = sendBotWorkerMessageWithAttachmentsImpl(botId, workerId, text, attachments)

    override suspend fun cancelBotWorker(botId: String, workerId: String) = cancelBotWorkerImpl(botId, workerId)
    override suspend fun resolveBotItem(botId: String, itemId: String, decision: String) = resolveBotItemImpl(botId, itemId, decision)
    override suspend fun changeBotGoal(botId: String, change: BotGoalChange) = changeBotGoalImpl(botId, change)
    override suspend fun addBotAutomation(botId: String, draft: BotAutomationDraft): BotAutomation = addBotAutomationImpl(botId, draft)
    override suspend fun updateBotAutomation(botId: String, autoId: String, draft: BotAutomationDraft): BotAutomation = updateBotAutomationImpl(botId, autoId, draft)
    override suspend fun deleteBotAutomation(botId: String, autoId: String) = deleteBotAutomationImpl(botId, autoId)
    override suspend fun toggleBotAutomation(botId: String, autoId: String): Boolean = toggleBotAutomationImpl(botId, autoId)
    override suspend fun runBotAutomation(botId: String, autoId: String) = runBotAutomationImpl(botId, autoId)
    override suspend fun addBotMemory(botId: String, fact: String): BotMemoryEntry = addBotMemoryImpl(botId, fact)
    override suspend fun updateBotMemory(botId: String, memId: String, fact: String) = updateBotMemoryImpl(botId, memId, fact)
    override suspend fun forgetBotMemory(botId: String, memId: String) = forgetBotMemoryImpl(botId, memId)
    override suspend fun tidyBotMemory(botId: String) = tidyBotMemoryImpl(botId)
    override suspend fun undoBotMemoryTidy(botId: String) = undoBotMemoryTidyImpl(botId)
    override suspend fun configureBotConnector(botId: String, connector: BotConnector, secret: String) = configureBotConnectorImpl(botId, connector, secret)
    override suspend fun removeBotConnector(botId: String, kind: String, id: String) = removeBotConnectorImpl(botId, kind, id)
    override suspend fun allowBlockedBotSender(botId: String, messageId: String) = allowBlockedBotSenderImpl(botId, messageId)
    override suspend fun addBotAllowedUser(botId: String, user: BotAllowedUser) = addBotAllowedUserImpl(botId, user)
    override suspend fun keepOnlyBotOwner(botId: String) = keepOnlyBotOwnerImpl(botId)
    override suspend fun createBotGroup(name: String, memberBotIds: List<String>, routingMode: String): BotGroup = createBotGroupImpl(name, memberBotIds, routingMode)
    override suspend fun deleteBotGroup(id: String) = deleteBotGroupImpl(id)
    override suspend fun sendBotGroupMessage(groupId: String, text: String) = sendBotGroupMessageImpl(groupId, text)
    override suspend fun sendBotGroupMessageWithAttachments(
        groupId: String,
        text: String,
        attachments: List<ComposerChip>
    ) = sendBotGroupMessageWithAttachmentsImpl(groupId, text, attachments)

    fun streamEvents(sinceSeq: Long, onConnected: () -> Unit): Flow<CoveSSEFrame> = callbackFlow {
        val urlBuilder = baseUrl.newBuilder().addPathSegments("api/v1/events")
        if (sinceSeq > 0) {
            urlBuilder.addQueryParameter("since", sinceSeq.toString())
        }
        val req = Request.Builder()
            .url(urlBuilder.build())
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
                    if (resp.code !in 200..299) {
                        close(CoveRemoteException.HttpError(resp.code, "SSE connect failed"))
                        return@use
                    }
                    onConnected()
                    val stream = resp.body?.byteStream() ?: run {
                        close()
                        return@use
                    }
                    val parser = CoveSSEParser(initialSeq = sinceSeq)
                    val buf = ByteArray(1024)
                    while (!Thread.currentThread().isInterrupted) {
                        val read = stream.read(buf)
                        if (read < 0) break
                        for (i in 0 until read) {
                            val frame = parser.feed(buf[i].toInt() and 0xFF)
                            if (frame != null) {
                                trySend(frame)
                            }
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

    internal fun send(
        method: String,
        pathSegments: List<String>,
        query: Map<String, String>,
        body: JsonObject?,
        headers: Map<String, String> = emptyMap()
    ): String {
        val ub = baseUrl.newBuilder()
        pathSegments.forEach { ub.addPathSegment(it) }
        query.forEach { (k, v) -> ub.addQueryParameter(k, v) }
        val rb = Request.Builder()
            .url(ub.build())
            .header("Authorization", "Bearer ${credentials.token}")
        headers.forEach { (k, v) -> rb.header(k, v) }

        when (method) {
            "GET" -> rb.get()
            "DELETE" -> if (body != null) rb.delete(body.toString().toRequestBody(jsonMedia)) else rb.delete()
            "POST" -> rb.post((body?.toString() ?: "{}").toRequestBody(jsonMedia))
            "PATCH" -> rb.patch((body?.toString() ?: "{}").toRequestBody(jsonMedia))
            else -> rb.method(method, body?.toString()?.toRequestBody(jsonMedia))
        }

        httpClient.newCall(rb.build()).execute().use { resp ->
            val str = resp.body?.string().orEmpty()
            validateResponse(resp.code, str)
            return str
        }
    }
}

// MARK: - Relative Time Formatter

internal object RelativeTimeFormatter {
    fun format(
        isoString: String?,
        l10n: CoveL10n? = null,
        now: Instant = Instant.now()
    ): String {
        if (isoString.isNullOrBlank()) return ""
        val instant = runCatching { Instant.parse(isoString) }.getOrNull()
            ?: runCatching { OffsetDateTime.parse(isoString).toInstant() }.getOrNull()
            ?: return ""
        val elapsedSec = Duration.between(instant, now).seconds
        return when {
            elapsedSec < 60 -> l10n?.t("common.justNow") ?: "just now"
            elapsedSec < 3600 -> {
                val n = "${elapsedSec / 60}"
                l10n?.tf("common.minAgo", mapOf("n" to n)) ?: "${n}m ago"
            }
            elapsedSec < 86_400 -> {
                val n = "${elapsedSec / 3600}"
                l10n?.tf("common.hourAgo", mapOf("n" to n)) ?: "${n}h ago"
            }
            elapsedSec < 172_800 -> l10n?.t("common.yesterday") ?: "Yesterday"
            elapsedSec < 604_800 -> {
                val n = "${elapsedSec / 86_400}"
                l10n?.tf("common.daysAgo", mapOf("n" to n)) ?: "${n}d ago"
            }
            else -> {
                val zdt = instant.atZone(ZoneId.systemDefault())
                "${zdt.monthValue}/${zdt.dayOfMonth}"
            }
        }
    }
}

// MARK: - Wire DTOs aligned 1:1 with internal/core/types.go

@Serializable
private data class ErrorControllerDTO(
    @SerialName("device_name") val deviceName: String = ""
)

@Serializable
private data class ErrorDTO(
    val error: String = "",
    val code: String = "",
    val controller: ErrorControllerDTO? = null,
    @SerialName("ignored_paths") val ignoredPaths: Int = 0,
    @SerialName("required_scope") val requiredScope: String = ""
)

@Serializable
private data class HostInfoDTO(
    val id: String = "",
    val name: String = "",
    @SerialName("tailscale_host") val tailscaleHost: String = "",
    val version: String = "",
    val online: Boolean = true,
    val capabilities: List<String>? = null
)

@Serializable
private data class PairResponseDTO(
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("device_name") val deviceName: String = "",
    val token: String = "",
    val host: HostInfoDTO = HostInfoDTO()
)

@Serializable
private data class RepoDTO(
    val id: String = "",
    val name: String = "",
    val path: String = "",
    @SerialName("base_branch") val baseBranch: String = "main",
    val branches: List<String>? = null
) {
    fun toDomain() = HostRepo(
        id = id,
        name = name,
        path = path,
        baseBranch = baseBranch.ifEmpty { "main" },
        branches = branches.orEmpty()
    )
}

@Serializable
private data class ModelOptionDTO(
    val id: String = "",
    val label: String = "",
    @SerialName("default_effort") val defaultEffort: String = "",
    val efforts: List<String>? = null
) {
    fun toDomain() = HostModelOption(
        id = id,
        label = label.ifEmpty { id },
        defaultEffort = defaultEffort,
        efforts = efforts.orEmpty()
    )
}

@Serializable
private data class PermissionOptionDTO(val id: String, val label: String) {
    fun toDomain() = PermissionMode.native(id, label)
}

@Serializable
private data class AgentInfoDTO(
    val id: String = "",
    val name: String = "",
    val label: String = "",
    val enabled: Boolean = true,
    val installed: Boolean = false,
    @SerialName("default_model") val defaultModel: String = "",
    val models: List<ModelOptionDTO>? = null,
    val permissions: List<PermissionOptionDTO>? = null,
    @SerialName("available_commands") val availableCommands: List<SlashCommandDTO>? = null
) {
    fun toDomain(): HostAgent {
        val prov = AgentProvider.fromApiId(id)
        return HostAgent(
            id = id,
            provider = prov,
            name = name.ifEmpty { prov.displayName },
            label = label.ifEmpty { prov.displayName },
            enabled = enabled,
            installed = installed,
            defaultModel = defaultModel.ifEmpty { prov.defaultModel },
            models = models.orEmpty().map { it.toDomain() },
            permissions = permissions?.map { it.toDomain() },
            availableCommands = availableCommands.orEmpty().mapNotNull { it.toDomain() }
        )
    }
}

@Serializable
private data class DirEntryDTO(
    val name: String = "",
    val path: String = "",
    @SerialName("is_git_repo") val isGitRepo: Boolean = false
)

@Serializable
private data class DirListingDTO(
    @SerialName("current_path") val currentPath: String = "",
    @SerialName("parent_path") val parentPath: String = "",
    @SerialName("is_git_repo") val isGitRepo: Boolean = false,
    val entries: List<DirEntryDTO>? = null
) {
    fun toDomain() = HostDirListing(
        currentPath = currentPath,
        parentPath = parentPath,
        isGitRepo = isGitRepo,
        entries = entries.orEmpty().map { HostDirEntry(it.name, it.path, it.isGitRepo) }
    )
}

@Serializable
private data class PlanStepDTO(
    val id: String = "",
    val title: String = "",
    val status: String = "pending"
) {
    fun toDomain() = PlanStep(
        id = id.ifEmpty { title },
        title = title,
        status = when (status.lowercase()) {
            "done", "completed" -> PlanStep.Status.DONE
            "in_progress", "running" -> PlanStep.Status.IN_PROGRESS
            else -> PlanStep.Status.PENDING
        }
    )
}

@Serializable
private data class ToolCallDTO(
    val id: String = "",
    val kind: String = "command",
    val label: String = "",
    @SerialName("duration_text") val durationText: String = "",
    @SerialName("is_running") val isRunning: Boolean = false,
    val output: String = "",
    val failed: Boolean = false,
    @SerialName("hook_name") val hookName: String? = null
) {
    fun toDomain() = ToolCallRecord(
        id = id.ifEmpty { label },
        kind = when (kind.lowercase()) {
            "read", "file" -> ToolCallRecord.Kind.READ
            "edit", "write", "delete" -> ToolCallRecord.Kind.EDIT
            "reasoning" -> ToolCallRecord.Kind.REASONING
            "status" -> ToolCallRecord.Kind.STATUS
            else -> ToolCallRecord.Kind.COMMAND
        },
        label = label,
        durationText = durationText,
        isRunning = isRunning,
        output = output,
        failed = failed,
        hookName = hookName
    )
}

@Serializable
private data class TimelineEntryDTO(
    val id: String,
    val kind: String,
    val text: String = "",
    val tools: List<ToolCallDTO>? = null,
    @SerialName("question_id") val questionId: String = ""
) {
    fun toDomain(): ChatTimelineEntry? = when (kind) {
        "text" -> ChatTimelineEntry.Text(id, text)
        "activity" -> ChatTimelineEntry.Activity(id, tools.orEmpty().map { it.toDomain() })
        "question" -> ChatTimelineEntry.Question(id, questionId)
        else -> null
    }
}

@Serializable
private data class UsageDTO(
    @SerialName("input_tokens") val inputTokens: Int = 0,
    @SerialName("output_tokens") val outputTokens: Int = 0,
    @SerialName("cached_tokens") val cachedTokens: Int = 0,
    @SerialName("thinking_tokens") val thinkingTokens: Int = 0,
    @SerialName("total_tokens") val totalTokens: Int = 0,
    @SerialName("context_used") val contextUsed: Int = 0,
    @SerialName("context_window") val contextWindow: Int = 0,
    @SerialName("cost_usd") val costUsd: Double = 0.0
) {
    fun toDomain() = MessageUsage(
        inputTokens = inputTokens,
        outputTokens = outputTokens,
        cachedTokens = cachedTokens,
        thinkingTokens = thinkingTokens,
        totalTokens = totalTokens,
        contextUsed = contextUsed,
        contextWindow = contextWindow,
        costUsd = costUsd
    )
}

@Serializable
private data class MessageDTO(
    val id: String = "",
    val role: String = "assistant",
    val text: String = "",
    @SerialName("attached_summary") val attachedSummary: String = "",
    @SerialName("reasoning_duration") val reasoningDuration: String = "",
    @SerialName("reasoning_steps") val reasoningSteps: List<String>? = null,
    @SerialName("plan_steps") val planSteps: List<PlanStepDTO>? = null,
    val tools: List<ToolCallDTO>? = null,
    @SerialName("is_streaming") val isStreaming: Boolean = false,
    val questions: List<AgentQuestionnaire>? = null,
    val timeline: List<TimelineEntryDTO>? = null,
    val images: List<ChatImage>? = null,
    val files: List<ChatFile>? = null,
    @SerialName("changed_files") val changedFiles: List<DiffFileDTO>? = null,
    val usage: UsageDTO? = null
) {
    fun toDomain() = ChatTurn(
        id = id.ifEmpty { java.util.UUID.randomUUID().toString() },
        role = if (role.equals("user", ignoreCase = true)) ChatTurn.Role.USER else ChatTurn.Role.ASSISTANT,
        text = text,
        attachedSummary = attachedSummary.ifEmpty { null },
        reasoningDuration = reasoningDuration.ifEmpty { null },
        reasoningSteps = reasoningSteps.orEmpty(),
        planSteps = planSteps.orEmpty().map { it.toDomain() },
        tools = tools.orEmpty().map { it.toDomain() },
        isStreaming = isStreaming,
        questions = questions.orEmpty(),
        timeline = timeline.orEmpty().mapNotNull { it.toDomain() },
        images = images.orEmpty(),
        files = files.orEmpty(),
        changedFiles = changedFiles.orEmpty().map { it.toDomain() },
        usage = usage?.toDomain()
    )
}

@Serializable
private data class DiffLineDTO(
    val kind: String = "context",
    @SerialName("line_number") val lineNumber: Int = 0,
    val text: String = ""
) {
    fun toDomain() = DiffLine(
        id = "$lineNumber-$kind-${text.hashCode()}",
        kind = when (kind.lowercase()) {
            "addition", "add", "+" -> DiffLine.Kind.ADDITION
            "deletion", "del", "-" -> DiffLine.Kind.DELETION
            else -> DiffLine.Kind.CONTEXT
        },
        lineNumber = lineNumber,
        text = text
    )
}

@Serializable
private data class DiffFileDTO(
    val id: String = "",
    val name: String = "",
    val path: String = "",
    @SerialName("change_kind") val changeKind: String = "M",
    val added: Int = 0,
    val deleted: Int = 0,
    @SerialName("hunk_header") val hunkHeader: String = "",
    val lines: List<DiffLineDTO>? = null
) {
    fun toDomain() = DiffFile(
        id = id.ifEmpty { path.ifEmpty { name } },
        name = name.ifEmpty { path.substringAfterLast('/') },
        path = path.ifEmpty { name },
        changeKind = changeKind.ifEmpty { "M" },
        added = added,
        deleted = deleted,
        hunkHeader = hunkHeader,
        lines = lines.orEmpty().map { it.toDomain() }
    )
}

@Serializable
private data class DiffListDTO(val files: List<DiffFileDTO> = emptyList())

@Serializable
private data class SlashCommandDTO(
    @SerialName("Name") val name: String = "",
    @SerialName("Description") val description: String = "",
    @SerialName("InputHint") val inputHint: String = "",
    @SerialName("trigger") val trigger: String = "",
    @SerialName("builtin") val builtin: String = ""
) {
    fun toDomain(): SlashCommand? {
        val trig = trigger.ifBlank { "/" }
        val clean = name.trim().removePrefix(trig).removePrefix("/")
        if (clean.isEmpty()) return null
        return SlashCommand(name = clean, description = description, inputHint = inputHint, trigger = trig, builtin = builtin)
    }
}

@Serializable
private data class ServiceTierDTO(
    val id: String = "",
    val name: String = ""
) {
    fun toDomain(): ServiceTierOption? =
        if (id.isBlank()) null else ServiceTierOption(id = id, name = name.ifBlank { id })
}

@Serializable
private data class PRCheckDTO(
    @SerialName("Name") val name: String = "",
    @SerialName("URL") val url: String = "",
    @SerialName("RunID") val runId: String = "",
    @SerialName("State") val state: String = ""
) {
    fun toDomain() = PRCheck(name = name, url = url, runId = runId, state = state)
}

@Serializable
private data class PRCommentDTO(
    @SerialName("Path") val path: String = "",
    @SerialName("Body") val body: String = "",
    @SerialName("URL") val url: String = "",
    @SerialName("Line") val line: Int = 0,
    @SerialName("Outdated") val outdated: Boolean = false
) {
    fun toDomain() = PRComment(path = path, body = body, url = url, line = line, outdated = outdated)
}

@Serializable
private data class PRDetailsDTO(
    val found: Boolean = false,
    val number: String = "",
    val url: String = "",
    val title: String = "",
    val state: String = "",
    @SerialName("review_decision") val reviewDecision: String = "",
    @SerialName("head_ref_name") val headRefName: String = "",
    @SerialName("head_ref_oid") val headRefOid: String = "",
    @SerialName("is_draft") val isDraft: Boolean = false,
    val ci: String = "",
    val checks: List<PRCheckDTO>? = null,
    val comments: List<PRCommentDTO>? = null,
    val partial: Boolean = false
) {
    fun toDomain() = PRDetails(
        found = found,
        number = number,
        url = url,
        title = title,
        state = state,
        reviewDecision = reviewDecision,
        headRefName = headRefName,
        headRefOid = headRefOid,
        isDraft = isDraft,
        ci = ci,
        checks = checks.orEmpty().map { it.toDomain() },
        comments = comments.orEmpty().map { it.toDomain() },
        partial = partial
    )
}

@Serializable
private data class PRRunLogsDTO(val logs: String = "")

@Serializable
private data class GitActionResultDTO(val ok: Boolean = false, val output: String = "")

@Serializable
private data class GitPRResultDTO(val number: String = "", val url: String = "")

@Serializable
private data class ThreadDTO(
    val id: String = "",
    val title: String = "",
    val snippet: String = "",
    @SerialName("repo_name") val repoName: String = "",
    val branch: String = "",
    @SerialName("base_branch") val baseBranch: String = "main",
    val workspace: String = "worktree",
    val provider: String = "claude",
    @SerialName("model_id") val modelId: String = "",
    val model: String = "",
    val effort: String = "",
    @SerialName("service_tier") val serviceTier: String = "",
    @SerialName("current_tier") val currentTier: String = "",
    @SerialName("service_tiers") val serviceTiers: List<ServiceTierDTO>? = null,
    @SerialName("context_used") val contextUsed: Int = 0,
    @SerialName("context_window") val contextWindow: Int = 0,
    @SerialName("available_commands") val availableCommands: List<SlashCommandDTO>? = null,
    @SerialName("permission_mode") val permissionMode: String? = null,
    val permissions: List<PermissionOptionDTO>? = null,
    val status: String = "ready",
    @SerialName("updated_at") val updatedAt: String = "",
    val added: Int = 0,
    val deleted: Int = 0,
    @SerialName("pr_number") val prNumber: String = "",
    @SerialName("pr_url") val prUrl: String = "",
    val messages: List<MessageDTO>? = null,
    @SerialName("queued_messages") val queuedMessages: List<MessageDTO>? = null,
    @SerialName("can_manage_queue") val canManageQueue: Boolean = false,
    val diffs: List<DiffFileDTO>? = null,
    @SerialName("review_notes") val reviewNotes: List<ReviewNoteDTO>? = null,
    val unread: Boolean = false
) {
    fun toDomain(l10n: CoveL10n? = null): AgentThread {
        val prov = AgentProvider.fromApiId(provider)
        val ts = RelativeTimeFormatter.format(updatedAt, l10n)
        return AgentThread(
            id = id,
            title = title.ifEmpty { branch.ifEmpty { prov.displayName } },
            snippet = snippet,
            repoName = repoName,
            branch = branch,
            baseBranch = baseBranch.ifEmpty { "main" },
            workspace = workspace.ifEmpty { "worktree" },
            provider = prov,
            modelID = modelId,
            model = model.ifEmpty { prov.defaultModel },
            effort = effort,
            serviceTier = serviceTier,
            currentTier = currentTier,
            serviceTiers = serviceTiers.orEmpty().mapNotNull { it.toDomain() },
            contextUsed = contextUsed,
            contextWindow = contextWindow,
            availableCommands = availableCommands.orEmpty().mapNotNull { it.toDomain() },
            hostPermissionMode = permissionMode,
            permissions = permissions?.map { it.toDomain() },
            status = ThreadStatus.fromApi(status),
            timeLabel = ts,
            added = added,
            deleted = deleted,
            prNumber = prNumber.ifEmpty { null },
            prUrl = prUrl.ifEmpty { null },
            messages = messages.orEmpty().map { it.toDomain() },
            diffs = diffs.orEmpty().map { it.toDomain() },
            reviewNotes = reviewNotes.orEmpty().map { it.toDomain() },
            queuedMessages = queuedMessages?.map { it.toDomain() },
            canManageQueue = canManageQueue,
            unread = unread
        )
    }
}

@Serializable
private data class ApprovalDTO(
    val id: String = "",
    @SerialName("thread_id") val threadId: String = "",
    @SerialName("repo_name") val repoName: String = "",
    val branch: String = "",
    @SerialName("worktree_relative_path") val worktreeRelativePath: String = "",
    val provider: String = "claude",
    @SerialName("tool_name") val toolName: String = "PreToolUse",
    val command: String = "",
    @SerialName("created_at") val createdAt: String = "",
    val decision: String? = null
) {
    fun toDomain(l10n: CoveL10n? = null) = ApprovalGate(
        id = id,
        threadID = threadId,
        repoName = repoName,
        branch = branch,
        worktreeRelativePath = worktreeRelativePath,
        provider = AgentProvider.fromApiId(provider),
        toolName = toolName.ifEmpty { "PreToolUse" },
        command = command,
        timestampText = RelativeTimeFormatter.format(createdAt, l10n).ifEmpty { l10n?.t("common.justNow") ?: "just now" },
        decision = ApprovalDecision.fromApi(decision)
    )
}

@Serializable
private data class SnapshotDTO(
    val host: HostInfoDTO = HostInfoDTO(),
    val repos: List<RepoDTO>? = null,
    val agents: List<AgentInfoDTO>? = null,
    val threads: List<ThreadDTO>? = null,
    val approvals: List<ApprovalDTO>? = null
) {
    fun toDomain(baseUrl: String, latencyMs: Int, l10n: CoveL10n? = null): WorkspaceSnapshot {
        val profile = HostProfile(
            id = host.id,
            name = host.name,
            tailscaleHost = host.tailscaleHost.ifEmpty { baseUrl },
            latencyMs = latencyMs,
            isOnline = host.online,
            sseConnected = true,
            version = host.version,
            latencyHistory = List(10) { latencyMs.toDouble() },
            capabilities = host.capabilities.orEmpty()
        )
        return WorkspaceSnapshot(
            host = profile,
            repos = repos.orEmpty().map { it.toDomain() },
            agents = agents.orEmpty().map { it.toDomain() },
            threads = threads.orEmpty().map { it.toDomain(l10n) },
            approvals = approvals.orEmpty().map { it.toDomain(l10n) }
        )
    }
}

@Serializable
private data class HostQuotaResponseDTO(val quotas: List<HostQuotaDTO>? = null)

@Serializable
private data class HostQuotaDTO(
    val provider: String = "",
    val label: String = "",
    val status: String = "",
    val summary: String = "",
    @SerialName("used_percent") val usedPercent: Double = 0.0,
    @SerialName("reset_text") val resetText: String = "",
    val error: String = ""
) {
    fun toDomain() = HostQuotaEntry(
        provider = provider,
        label = label.ifBlank { provider },
        status = status,
        summary = summary,
        usedPercent = usedPercent,
        resetText = resetText,
        error = error
    )
}

@Serializable
private data class DevicesListDTO(val devices: List<PairedDeviceDTO>? = null)

@Serializable
private data class PairedDeviceDTO(
    val id: String = "",
    val name: String = "",
    @SerialName("paired_at") val pairedAt: String = "",
    @SerialName("last_seen_at") val lastSeenAt: String = ""
) {
    fun toDomain(currentDeviceId: String, l10n: CoveL10n? = null) = PairedDeviceInfo(
        id = id,
        name = name.ifEmpty { id },
        pairedAtText = RelativeTimeFormatter.format(pairedAt, l10n),
        lastSeenText = RelativeTimeFormatter.format(lastSeenAt, l10n),
        isCurrentDevice = id == currentDeviceId
    )
}
