package dev.cove.mobile.data

import dev.cove.mobile.model.TerminalControlFrame
import dev.cove.mobile.model.TerminalCreateInput
import dev.cove.mobile.model.TerminalInfo
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.HttpUrl
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

interface TerminalSocketCallbacks {
    fun onConnected()
    fun onData(bytes: ByteArray)
    fun onControl(frame: TerminalControlFrame)
    fun onDisconnected(error: String?)
}

interface TerminalSocketHandle {
    fun sendInput(data: ByteArray)
    fun sendControl(frame: TerminalControlFrame)
    fun close()
}

internal fun terminalWebSocketUrl(baseUrl: HttpUrl, sessionId: String): HttpUrl =
    baseUrl.newBuilder()
        .addPathSegments("api/v1/terminals")
        .addPathSegment(sessionId)
        .addPathSegment("ws")
        .build()

internal fun terminalWebSocketRequest(baseUrl: HttpUrl, token: String, sessionId: String): Request {
    val builder = Request.Builder().url(terminalWebSocketUrl(baseUrl, sessionId))
    if (token.isNotEmpty()) builder.header("Authorization", "Bearer $token")
    return builder.build()
}

private class OkHttpTerminalSocket(
    private val webSocket: WebSocket
) : TerminalSocketHandle {
    override fun sendInput(data: ByteArray) {
        webSocket.send(TerminalFrameCodec.encodeData(data).toByteString())
    }

    override fun sendControl(frame: TerminalControlFrame) {
        webSocket.send(TerminalFrameCodec.encodeControl(frame).toByteString())
    }

    override fun close() {
        webSocket.close(1000, null)
    }
}

internal fun LiveCoveServeClient.openTerminalSocketImpl(
    id: String,
    callbacks: TerminalSocketCallbacks
): TerminalSocketHandle {
    val request = terminalWebSocketRequest(baseUrl, credentials.token, id)
    val notified = AtomicBoolean(false)
    fun notifyDisconnected(error: String?) {
        if (notified.compareAndSet(false, true)) callbacks.onDisconnected(error)
    }
    val listener = object : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            callbacks.onConnected()
        }

        override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
            when (val frame = TerminalFrameCodec.decode(bytes.toByteArray())) {
                is TerminalWsFrame.Data -> callbacks.onData(frame.bytes)
                is TerminalWsFrame.Control -> callbacks.onControl(frame.frame)
                null -> Unit
            }
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            webSocket.close(1000, null)
            notifyDisconnected(null)
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            notifyDisconnected(null)
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            notifyDisconnected(t.message ?: response?.message ?: "connection failed")
        }
    }
    // Long-lived PTY streams must not be cut by the REST read timeout on idle prompts.
    val socketClient = httpClient.newBuilder()
        .readTimeout(0, TimeUnit.MILLISECONDS)
        .pingInterval(20, TimeUnit.SECONDS)
        .build()
    val webSocket = socketClient.newWebSocket(request, listener)
    return OkHttpTerminalSocket(webSocket)
}

@Serializable
private data class TerminalInfoDTO(
    val id: String = "",
    @kotlinx.serialization.SerialName("thread_id") val threadId: String = "",
    val kind: String = "shell",
    val cwd: String = "",
    val cols: Int = 80,
    val rows: Int = 24,
    val running: Boolean = true,
    @kotlinx.serialization.SerialName("exit_code") val exitCode: Int = 0,
    @kotlinx.serialization.SerialName("controller_id") val controllerId: String = "",
    @kotlinx.serialization.SerialName("controller_name") val controllerName: String = "",
    val viewers: Int = 0,
    @kotlinx.serialization.SerialName("created_at") val createdAt: String = ""
) {
    fun toDomain() = TerminalInfo(
        id = id,
        threadId = threadId,
        kind = kind.ifBlank { "shell" },
        cwd = cwd,
        cols = if (cols > 0) cols else 80,
        rows = if (rows > 0) rows else 24,
        running = running,
        exitCode = exitCode,
        controllerId = controllerId,
        controllerName = controllerName,
        viewers = viewers,
        createdAt = createdAt
    )
}

@Serializable
private data class TerminalListDTO(val terminals: List<TerminalInfoDTO>? = null)

internal suspend fun LiveCoveServeClient.listTerminalsImpl(threadID: String): List<TerminalInfo> =
    withContext(Dispatchers.IO) {
        val query = if (threadID.isNotBlank()) mapOf("thread_id" to threadID) else emptyMap()
        val body = send("GET", listOf("api", "v1", "terminals"), query, null)
        LiveCoveServeClient.json.decodeFromString(TerminalListDTO.serializer(), body)
            .terminals.orEmpty().map { it.toDomain() }
    }

internal suspend fun LiveCoveServeClient.createTerminalImpl(input: TerminalCreateInput): TerminalInfo =
    withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            if (input.threadId.isNotBlank()) put("thread_id", input.threadId)
            put("kind", input.kind.ifBlank { "shell" })
            put("cols", input.cols)
            put("rows", input.rows)
            put("reuse", input.reuse)
        }
        val body = send("POST", listOf("api", "v1", "terminals"), emptyMap(), payload)
        LiveCoveServeClient.json.decodeFromString(TerminalInfoDTO.serializer(), body).toDomain()
    }

internal suspend fun LiveCoveServeClient.deleteTerminalImpl(id: String) {
    withContext(Dispatchers.IO) {
        send("DELETE", listOf("api", "v1", "terminals", id), emptyMap(), null)
    }
}

internal suspend fun LiveCoveServeClient.takeTerminalControlImpl(id: String): TerminalInfo =
    withContext(Dispatchers.IO) {
        val body = send("POST", listOf("api", "v1", "terminals", id, "control"), emptyMap(), buildJsonObject {})
        LiveCoveServeClient.json.decodeFromString(TerminalInfoDTO.serializer(), body).toDomain()
    }
