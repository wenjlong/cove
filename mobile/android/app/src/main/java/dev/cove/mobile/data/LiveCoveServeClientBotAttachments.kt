package dev.cove.mobile.data

import dev.cove.mobile.model.BotAttachment
import dev.cove.mobile.model.ComposerChip
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.Call
import okhttp3.Callback
import okhttp3.HttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.MultipartBody
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.security.MessageDigest
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

private val botJsonMedia = "application/json; charset=utf-8".toMediaType()
private val botOctetMedia = "application/octet-stream".toMediaType()

private const val BOT_ATTACHMENT_MAX_BYTES = 50L * 1024 * 1024
private const val BOT_IMAGE_MAX_BYTES = 10L * 1024 * 1024

private fun LiveCoveServeClient.postBotAttachments(
    pathSegments: List<String>,
    text: String,
    attachments: List<ComposerChip>
) {
    val uploads = attachments.filter { it.attachmentData != null }
    require(uploads.isNotEmpty()) { "attachments required" }
    val metadata = buildJsonObject { put("text", text) }
    val multipart = MultipartBody.Builder().setType(MultipartBody.FORM)
        .addFormDataPart("metadata", null, metadata.toString().toRequestBody(botJsonMedia))
    uploads.forEach { chip ->
        val safeName = chip.label.replace('\\', '_').replace('"', '_').replace("\r", "").replace("\n", "")
        multipart.addFormDataPart(
            "file",
            safeName.ifBlank { "attachment" },
            checkNotNull(chip.attachmentData).toRequestBody(botOctetMedia)
        )
    }
    val ub = baseUrl.newBuilder()
    pathSegments.forEach { ub.addPathSegment(it) }
    val request = Request.Builder()
        .url(ub.build())
        .header("Authorization", "Bearer ${credentials.token}")
        .post(multipart.build())
        .build()
    httpClient.newCall(request).execute().use { resp ->
        val str = resp.body?.string().orEmpty()
        LiveCoveServeClient.validateResponse(resp.code, str)
    }
}

internal suspend fun LiveCoveServeClient.sendBotChatMessageWithAttachmentsImpl(
    botId: String,
    chatId: String,
    text: String,
    attachments: List<ComposerChip>
) {
    if (attachments.none { it.attachmentData != null }) {
        sendBotChatMessageImpl(botId, chatId, text)
        return
    }
    withContext(Dispatchers.IO) {
        postBotAttachments(
            listOf("api", "v1", "bots", botId, "chats", chatId, "messages", "attachments"),
            text,
            attachments
        )
    }
}

internal suspend fun LiveCoveServeClient.sendBotWorkerMessageWithAttachmentsImpl(
    botId: String,
    workerId: String,
    text: String,
    attachments: List<ComposerChip>
) {
    if (attachments.none { it.attachmentData != null }) {
        sendBotWorkerMessageImpl(botId, workerId, text)
        return
    }
    withContext(Dispatchers.IO) {
        postBotAttachments(
            listOf("api", "v1", "bots", botId, "workers", workerId, "messages", "attachments"),
            text,
            attachments
        )
    }
}

internal suspend fun LiveCoveServeClient.sendBotGroupMessageWithAttachmentsImpl(
    groupId: String,
    text: String,
    attachments: List<ComposerChip>
) {
    if (attachments.none { it.attachmentData != null }) {
        sendBotGroupMessageImpl(groupId, text)
        return
    }
    withContext(Dispatchers.IO) {
        postBotAttachments(
            listOf("api", "v1", "bots", "groups", groupId, "messages", "attachments"),
            text,
            attachments
        )
    }
}

private fun resolveBotAttachmentUrl(baseUrl: HttpUrl, raw: String): HttpUrl? {
    val trimmed = raw.trim()
    if (trimmed.isEmpty()) return null
    val resolved = baseUrl.resolve(trimmed) ?: return null
    if (resolved.scheme != baseUrl.scheme || resolved.host != baseUrl.host || resolved.port != baseUrl.port) {
        return null
    }
    if (!resolved.encodedPath.startsWith("/api/v1/")) return null
    return resolved
}

internal suspend fun LiveCoveServeClient.fetchBotAttachmentImage(
    url: String,
    maxDimension: Int = DEFAULT_CHAT_IMAGE_MAX_PIXELS
): ByteArray = suspendCancellableCoroutine { continuation ->
    val resolved = resolveBotAttachmentUrl(baseUrl, url)
    if (resolved == null) {
        continuation.resumeWithException(IOException("Invalid attachment URL"))
        return@suspendCancellableCoroutine
    }
    val builder = resolved.newBuilder()
    if (maxDimension > 0) builder.addQueryParameter("w", maxDimension.toString())
    val request = Request.Builder()
        .url(builder.build())
        .header("Authorization", "Bearer ${credentials.token}")
        .build()
    val call = httpClient.newCall(request)
    continuation.invokeOnCancellation { call.cancel() }
    call.enqueue(object : Callback {
        override fun onFailure(call: Call, e: IOException) {
            if (continuation.isActive) continuation.resumeWithException(e)
        }

        override fun onResponse(call: Call, response: Response) {
            if (!continuation.isActive) {
                response.close()
                return
            }
            val result = runCatching {
                response.use {
                    val body = it.body
                    if (!it.isSuccessful || body == null) throw IOException("Attachment unavailable")
                    val contentType = body.contentType()
                    if (contentType != null && contentType.type != "image") {
                        throw IOException("Attachment is not an image")
                    }
                    val source = body.source()
                    if (source.request(BOT_IMAGE_MAX_BYTES + 1)) throw IOException("Image too large")
                    source.readByteArray()
                }
            }
            result.fold(
                onSuccess = { continuation.resume(it) },
                onFailure = { continuation.resumeWithException(it) }
            )
        }
    })
}

private fun botSafeSegment(raw: String): String {
    val cleaned = raw.trim().map { ch ->
        if (ch.isISOControl() || ch == '/' || ch == '\\' || ch == ':' || ch == '*' || ch == '?' || ch == '"' || ch == '<' || ch == '>' || ch == '|') '_' else ch
    }.joinToString("")
    return if (cleaned.isEmpty() || cleaned == "." || cleaned == "..") "file" else cleaned
}

internal suspend fun LiveCoveServeClient.downloadBotAttachment(
    attachment: BotAttachment,
    cacheDir: File
): File = withContext(Dispatchers.IO) {
    val resolved = resolveBotAttachmentUrl(baseUrl, attachment.url)
        ?: throw IOException("Attachment unavailable")
    val hostDigest = MessageDigest.getInstance("SHA-256")
        .digest(credentials.baseURL.toByteArray(Charsets.UTF_8))
        .take(8)
        .joinToString("") { "%02x".format(it) }
    val urlDigest = MessageDigest.getInstance("SHA-256")
        .digest(attachment.url.toByteArray(Charsets.UTF_8))
        .take(8)
        .joinToString("") { "%02x".format(it) }
    val slotDir = File(File(File(cacheDir, "downloads"), hostDigest), "bot-$urlDigest")
    val target = File(slotDir, botSafeSegment(attachment.name.ifBlank { "attachment" }))
    if (target.isFile && target.length() > 0L && (attachment.size <= 0L || target.length() == attachment.size)) {
        return@withContext target
    }
    val downloadUrl = resolved.newBuilder().addQueryParameter("download", "1").build()
    val request = Request.Builder()
        .url(downloadUrl)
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
                if (continuation.isActive) continuation.resumeWithException(e)
            }

            override fun onResponse(call: Call, response: Response) {
                if (!continuation.isActive) {
                    response.close()
                    return
                }
                val result = runCatching {
                    response.use { res ->
                        val body = res.body
                        if (!res.isSuccessful || body == null) {
                            throw IOException("Attachment unavailable (${res.code})")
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
                                        if (total > BOT_ATTACHMENT_MAX_BYTES) {
                                            throw IOException("Attachment exceeds 50 MiB limit")
                                        }
                                        out.write(buf, 0, n)
                                    }
                                }
                            }
                            if (total <= 0L) throw IOException("Empty attachment")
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
                }
                result.fold(
                    onSuccess = { continuation.resume(it) },
                    onFailure = { continuation.resumeWithException(it) }
                )
            }
        })
    }
}
