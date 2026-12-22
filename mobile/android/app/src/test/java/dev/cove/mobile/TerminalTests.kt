package dev.cove.mobile

import dev.cove.mobile.data.AnsiStripper
import dev.cove.mobile.data.CoveBackendClient
import dev.cove.mobile.data.CoveBiometricAuthenticator
import dev.cove.mobile.data.CoveRemoteException
import dev.cove.mobile.data.LiveCoveServeClient
import dev.cove.mobile.data.TerminalBuffer
import dev.cove.mobile.data.TerminalFrameCodec
import dev.cove.mobile.data.TerminalSocketCallbacks
import dev.cove.mobile.data.TerminalSocketHandle
import dev.cove.mobile.data.TerminalWsFrame
import dev.cove.mobile.data.WorkspaceSnapshot
import dev.cove.mobile.data.formatRemoteError
import dev.cove.mobile.data.terminalWebSocketRequest
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.AgentQuestionAnswer
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.AppLanguage
import dev.cove.mobile.model.ApprovalDecision
import dev.cove.mobile.model.BotsSnapshot
import dev.cove.mobile.model.ComposerChip
import dev.cove.mobile.model.DiffFile
import dev.cove.mobile.model.HostDirListing
import dev.cove.mobile.model.HostProfile
import dev.cove.mobile.model.HostRepo
import dev.cove.mobile.model.NewTaskDraft
import dev.cove.mobile.model.PairedHostCredentials
import dev.cove.mobile.model.PermissionMode
import dev.cove.mobile.model.TerminalControlFrame
import dev.cove.mobile.model.TerminalCreateInput
import dev.cove.mobile.model.TerminalInfo
import dev.cove.mobile.model.TerminalKeys
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.attachTerminal
import dev.cove.mobile.store.createTerminal
import dev.cove.mobile.store.deleteTerminal
import dev.cove.mobile.store.refreshTerminals
import dev.cove.mobile.store.resizeTerminal
import dev.cove.mobile.store.sendTerminalLine
import dev.cove.mobile.store.sendTerminalSpecialKey
import dev.cove.mobile.store.takeTerminalControl
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.boolean
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

private fun terminalLocalesDir(): File =
    listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }

private class TerminalBiometric : CoveBiometricAuthenticator {
    override suspend fun authenticate(title: String, subtitle: String): Boolean = true
}

private class FakeTerminalHandle : TerminalSocketHandle {
    var closed = false
    val inputs = mutableListOf<ByteArray>()
    val controls = mutableListOf<TerminalControlFrame>()

    override fun sendInput(data: ByteArray) {
        inputs += data.copyOf()
    }

    override fun sendControl(frame: TerminalControlFrame) {
        controls += frame
    }

    override fun close() {
        closed = true
    }
}

private class TerminalFakeBackend(private val capabilities: List<String>) : CoveBackendClient {
    val sessions = mutableListOf(
        TerminalInfo(id = "term-1", kind = "shell", cwd = "/work", cols = 100, rows = 28, running = true, controllerName = "Pixel 9", viewers = 1)
    )
    val handles = mutableListOf<FakeTerminalHandle>()
    var lastCallbacks: TerminalSocketCallbacks? = null
    var listCalls = 0
    var createCalls = 0
    var failScope = false
    private var createdCounter = 1
    val createdInputs = mutableListOf<TerminalCreateInput>()
    val deletedIds = mutableListOf<String>()
    val takeControlCalls = mutableListOf<String>()

    override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot = WorkspaceSnapshot(
        host = HostProfile(
            id = "h1",
            name = "Synth",
            tailscaleHost = "http://127.0.0.1:8420",
            latencyMs = 5,
            isOnline = true,
            sseConnected = true,
            version = "v1",
            latencyHistory = listOf(5.0),
            capabilities = capabilities
        ),
        repos = emptyList(),
        agents = emptyList(),
        threads = emptyList(),
        approvals = emptyList()
    )

    override suspend fun fetchThread(id: String): AgentThread = throw UnsupportedOperationException()
    override suspend fun fetchThreadDiffs(id: String): List<DiffFile> = emptyList()
    override suspend fun listDirectory(path: String): HostDirListing = HostDirListing(path, "", false, emptyList())
    override suspend fun registerRepo(path: String): HostRepo = HostRepo("r", "repo", path)
    override suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?) {}
    override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {}
    override suspend fun sendMessage(threadID: String, text: String, chips: List<ComposerChip>, mode: PermissionMode): String = "ok"
    override suspend fun createThread(draft: NewTaskDraft): AgentThread = throw UnsupportedOperationException()
    override suspend fun updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String): AgentThread =
        throw UnsupportedOperationException()
    override suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean) {}
    override suspend fun fetchBotsSnapshot(): BotsSnapshot = BotsSnapshot()

    override suspend fun listTerminals(threadID: String): List<TerminalInfo> {
        listCalls++
        if (failScope) throw CoveRemoteException.ForbiddenScope("terminal", "missing required scope: terminal")
        return sessions.toList()
    }

    override suspend fun createTerminal(input: TerminalCreateInput): TerminalInfo {
        createCalls++
        if (failScope) throw CoveRemoteException.ForbiddenScope("terminal", "missing required scope: terminal")
        createdInputs += input
        createdCounter++
        val info = TerminalInfo(
            id = "term-$createdCounter",
            threadId = input.threadId,
            kind = input.kind,
            cols = input.cols,
            rows = input.rows,
            running = true
        )
        sessions += info
        return info
    }

    override suspend fun deleteTerminal(id: String) {
        deletedIds += id
        sessions.removeAll { it.id == id }
    }

    override suspend fun takeTerminalControl(id: String): TerminalInfo {
        takeControlCalls += id
        val updated = TerminalInfo(
            id = id,
            kind = "shell",
            cols = 100,
            rows = 28,
            running = true,
            controllerId = "dev-1",
            controllerName = "Pixel 9",
            viewers = 1
        )
        val idx = sessions.indexOfFirst { it.id == id }
        if (idx >= 0) sessions[idx] = sessions[idx].copy(controllerId = "dev-1", controllerName = "Pixel 9")
        return updated
    }

    override suspend fun openTerminalSocket(id: String, callbacks: TerminalSocketCallbacks): TerminalSocketHandle {
        lastCallbacks = callbacks
        val handle = FakeTerminalHandle()
        handles += handle
        return handle
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class TerminalTests {
    private fun terminalStore(backend: CoveBackendClient): CoveStore {
        val dir = terminalLocalesDir()
        return CoveStore(
            client = backend,
            authenticator = TerminalBiometric(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher())
        )
    }

    @Test
    fun frameCodecRoundTripsDataAndControlFramesWithHostWireNames() {
        val data = byteArrayOf(0, 1, 2, 27, -1, 10)
        val dataFrame = TerminalFrameCodec.encodeData(data)
        assertTrue(dataFrame[0] == TerminalFrameCodec.FRAME_DATA)
        assertEquals(TerminalWsFrame.Data(data), TerminalFrameCodec.decode(dataFrame))
        assertEquals(TerminalWsFrame.Data(ByteArray(0)), TerminalFrameCodec.decode(byteArrayOf(TerminalFrameCodec.FRAME_DATA)))

        val resize = TerminalControlFrame(type = "resize", sessionId = "term-1", cols = 120, rows = 40)
        val encoded = TerminalFrameCodec.encodeControl(resize)
        assertTrue(encoded[0] == TerminalFrameCodec.FRAME_CONTROL)
        val jsonText = String(encoded, 1, encoded.size - 1, Charsets.UTF_8)
        assertTrue(jsonText.contains("\"session_id\":\"term-1\""))
        assertFalse(jsonText.contains("sessionId"))
        val decoded = TerminalFrameCodec.decode(encoded)
        assertTrue(decoded is TerminalWsFrame.Control)
        val frame = (decoded as TerminalWsFrame.Control).frame
        assertEquals("resize", frame.type)
        assertEquals("term-1", frame.sessionId)
        assertEquals(120, frame.cols)
        assertEquals(40, frame.rows)

        val hello = TerminalControlFrame(
            type = "hello",
            sessionId = "term-1",
            cols = 100,
            rows = 28,
            controllerId = "dev-1",
            controllerName = "Pixel 9",
            isController = true,
            viewers = 2,
            running = true
        )
        val helloJson = String(
            TerminalFrameCodec.encodeControl(hello),
            1,
            TerminalFrameCodec.encodeControl(hello).size - 1,
            Charsets.UTF_8
        )
        assertTrue(helloJson.contains("\"is_controller\":true"))
        assertTrue(helloJson.contains("\"controller_name\":\"Pixel 9\""))
        val helloDecoded = (TerminalFrameCodec.decode(TerminalFrameCodec.encodeControl(hello)) as TerminalWsFrame.Control).frame
        assertEquals(hello, helloDecoded)

        val exit = TerminalControlFrame(type = "exit", sessionId = "term-1", exitCode = 7, running = false)
        val exitJson = String(
            TerminalFrameCodec.encodeControl(exit),
            1,
            TerminalFrameCodec.encodeControl(exit).size - 1,
            Charsets.UTF_8
        )
        assertTrue(exitJson.contains("\"exit_code\":7"))
        assertEquals(exit, (TerminalFrameCodec.decode(TerminalFrameCodec.encodeControl(exit)) as TerminalWsFrame.Control).frame)

        assertNull(TerminalFrameCodec.decode(ByteArray(0)))
        assertNull(TerminalFrameCodec.decode(byteArrayOf(0x02, 0x41)))
        assertNull(TerminalFrameCodec.decode(byteArrayOf(0x01) + "{not json".toByteArray(Charsets.UTF_8)))
    }

    @Test
    fun terminalBufferStripsAnsiAndAppliesTerminalControlChars() {
        val buffer = TerminalBuffer()
        buffer.feed("\u001b[31mred\u001b[0m plain\r\n")
        buffer.feed("progress 10%\rprogress 100%")
        val out = buffer.snapshot()
        assertTrue(out.contains("red plain"))
        assertTrue(out.contains("progress 100%"))
        assertFalse(out.contains("\u001b"))

        val osc = TerminalBuffer()
        osc.feed("a\u001b]0;secret window title\u0007b")
        assertEquals("ab", osc.snapshot())

        val backspace = TerminalBuffer()
        backspace.feed("hello\b\bXY")
        assertEquals("helXY", backspace.snapshot())

        val clear = TerminalBuffer()
        clear.feed("first\nsecond")
        clear.feed("\u001b[2J\u001b[Hfresh")
        assertEquals("fresh", clear.snapshot())

        // Escape sequences split across WebSocket chunks decode cleanly.
        val split = TerminalBuffer()
        val bytes = "\u001b[32mok\u001b[0m".toByteArray(Charsets.UTF_8)
        split.feed(bytes.copyOfRange(0, 2))
        split.feed(bytes.copyOfRange(2, bytes.size))
        assertEquals("ok", split.snapshot())

        // Incremental UTF-8 decoding preserves multi-byte glyphs split across chunks.
        val utf8 = TerminalBuffer()
        val glyphs = "终端".toByteArray(Charsets.UTF_8)
        utf8.feed(glyphs.copyOfRange(0, 2))
        utf8.feed(glyphs.copyOfRange(2, glyphs.size))
        assertEquals("终端", utf8.snapshot())

        assertEquals(
            "red plain\nhello",
            AnsiStripper.strip("\u001b[31mred\u001b[0m plain\r\n\u001b[1mhello\u001b[0m")
        )
    }

    @Test
    fun terminalBufferBoundsScrollbackLines() {
        val bounded = TerminalBuffer(maxLines = 3)
        bounded.feed("1\n2\n3\n4\n5")
        assertEquals("3\n4\n5", bounded.snapshot())
    }

    @Test
    fun liveClientTerminalRestCallsAndScopeGuidance() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {"terminals":[{"id":"term-1","thread_id":"t1","kind":"shell","cwd":"/work","cols":100,"rows":28,"running":true,"viewers":2,"controller_id":"dev-2","controller_name":"Pixel 9","created_at":"2026-01-01T00:00:00Z"}]}
                    """.trimIndent()
                )
            )
            val listed = client.listTerminals("t1")
            val listReq = server.takeRequest()
            assertEquals("GET", listReq.method)
            assertEquals("/api/v1/terminals?thread_id=t1", listReq.path)
            assertEquals("Bearer tok", listReq.getHeader("Authorization"))
            val info = listed.single()
            assertEquals("term-1", info.id)
            assertEquals("t1", info.threadId)
            assertEquals("shell", info.kind)
            assertEquals("/work", info.cwd)
            assertEquals(100, info.cols)
            assertEquals(28, info.rows)
            assertTrue(info.running)
            assertEquals(2, info.viewers)
            assertEquals("Pixel 9", info.controllerName)
            assertEquals("2026-01-01T00:00:00Z", info.createdAt)

            server.enqueue(
                MockResponse().setResponseCode(201).setBody(
                    """{"id":"term-2","thread_id":"t1","kind":"shell","cwd":"/work","cols":80,"rows":24,"running":true,"viewers":1}"""
                )
            )
            val created = client.createTerminal(
                TerminalCreateInput(threadId = "t1", kind = "shell", cols = 80, rows = 24, reuse = true)
            )
            val createReq = server.takeRequest()
            assertEquals("POST", createReq.method)
            assertEquals("/api/v1/terminals", createReq.path)
            val createBody = Json.parseToJsonElement(createReq.body.readUtf8()).jsonObject
            assertEquals("t1", createBody["thread_id"]?.jsonPrimitive?.content)
            assertEquals("shell", createBody["kind"]?.jsonPrimitive?.content)
            assertEquals(80, createBody["cols"]?.jsonPrimitive?.int ?: -1)
            assertEquals(24, createBody["rows"]?.jsonPrimitive?.int ?: -1)
            assertTrue(createBody["reuse"]?.jsonPrimitive?.boolean == true)
            assertEquals("term-2", created.id)
            assertEquals("t1", created.threadId)

            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"ok":true}"""))
            client.deleteTerminal("term 2")
            val deleteReq = server.takeRequest()
            assertEquals("DELETE", deleteReq.method)
            assertEquals("/api/v1/terminals/term%202", deleteReq.path)

            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """{"id":"term-1","kind":"shell","cols":100,"rows":28,"running":true,"controller_id":"dev-1","controller_name":"Pixel","viewers":1}"""
                )
            )
            val taken = client.takeTerminalControl("term-1")
            val controlReq = server.takeRequest()
            assertEquals("POST", controlReq.method)
            assertEquals("/api/v1/terminals/term-1/control", controlReq.path)
            assertEquals("Pixel", taken.controllerName)
            assertEquals("dev-1", taken.controllerId)

            server.enqueue(
                MockResponse().setResponseCode(403).setBody(
                    """{"error":"missing required scope: terminal","required_scope":"terminal"}"""
                )
            )
            val error = runCatching { client.listTerminals() }.exceptionOrNull()
            assertTrue(error is CoveRemoteException.ForbiddenScope)
            val forbidden = error as CoveRemoteException.ForbiddenScope
            assertEquals("terminal", forbidden.requiredScope)
            val en = CoveL10n.fromDirectory(terminalLocalesDir(), AppLanguage.EN)
            val message = formatRemoteError(forbidden, en)
            assertTrue(message.contains("terminal"))
            assertEquals(en.tf("error.forbiddenScope", mapOf("scope" to "terminal")), message)

            val wsRequest = terminalWebSocketRequest(client.baseUrl, "tok-ws", "term 1")
            assertEquals("/api/v1/terminals/term%201/ws", wsRequest.url.encodedPath)
            assertEquals("Bearer tok-ws", wsRequest.header("Authorization"))
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun storeDrivesTerminalSessionStateOverSocketAndRestCalls() = runTest {
        val backend = TerminalFakeBackend(capabilities = listOf("terminals"))
        val store = terminalStore(backend)
        store.refreshSnapshot(silent = true)
        assertTrue(store.state.value.supportsTerminals)

        store.refreshTerminals()
        assertEquals(listOf("term-1"), store.state.value.terminal.sessions.map { it.id })
        val initial = store.state.value.terminal.sessions.single()

        store.attachTerminal(initial)
        val handle = backend.handles.single()
        val callbacks = backend.lastCallbacks
        assertNotNull(callbacks)
        val socketCallbacks = callbacks!!

        socketCallbacks.onConnected()
        assertTrue(store.state.value.terminal.connected)
        socketCallbacks.onControl(
            TerminalControlFrame(
                type = "hello",
                sessionId = "term-1",
                cols = 120,
                rows = 40,
                controllerId = "dev-1",
                controllerName = "Pixel 9",
                isController = true,
                viewers = 1,
                running = true
            )
        )
        var terminal = store.state.value.terminal
        assertEquals(120, terminal.cols)
        assertEquals(40, terminal.rows)
        assertTrue(terminal.isController)
        assertEquals("Pixel 9", terminal.controllerName)
        assertEquals(1, terminal.viewers)
        assertTrue(terminal.connected)
        assertFalse(terminal.connecting)

        socketCallbacks.onData("\u001b[31mhello\u001b[0m\r\nworld".toByteArray(Charsets.UTF_8))
        terminal = store.state.value.terminal
        assertTrue(terminal.output.contains("hello"))
        assertTrue(terminal.output.contains("world"))
        assertFalse(terminal.output.contains("\u001b"))

        store.sendTerminalLine("ls -la")
        assertTrue(handle.inputs.last().contentEquals("ls -la\r".toByteArray(Charsets.UTF_8)))
        store.sendTerminalSpecialKey(TerminalKeys.CTRL_C)
        assertTrue(handle.inputs.last().contentEquals(byteArrayOf(TerminalKeys.CTRL_C[0].code.toByte())))
        store.sendTerminalSpecialKey(TerminalKeys.ARROW_UP)
        assertTrue(handle.inputs.last().contentEquals(TerminalKeys.ARROW_UP.toByteArray(Charsets.UTF_8)))
        store.sendTerminalSpecialKey(TerminalKeys.TAB)
        assertTrue(handle.inputs.last().contentEquals("\t".toByteArray(Charsets.UTF_8)))

        socketCallbacks.onControl(TerminalControlFrame(type = "ping", sessionId = "term-1"))
        assertEquals("pong", handle.controls.last().type)
        assertEquals("term-1", handle.controls.last().sessionId)

        store.resizeTerminal(100, 30)
        val resize = handle.controls.last()
        assertEquals("resize", resize.type)
        assertEquals("term-1", resize.sessionId)
        assertEquals(100, resize.cols)
        assertEquals(30, resize.rows)
        assertEquals(100, store.state.value.terminal.cols)
        assertEquals(30, store.state.value.terminal.rows)

        store.takeTerminalControl()
        assertEquals(listOf("term-1"), backend.takeControlCalls)
        assertTrue(store.state.value.terminal.isController)
        assertEquals("Pixel 9", store.state.value.terminal.controllerName)

        socketCallbacks.onControl(TerminalControlFrame(type = "exit", sessionId = "term-1", exitCode = 3))
        assertFalse(store.state.value.terminal.running)
        assertEquals(3, store.state.value.terminal.exitCode)

        socketCallbacks.onControl(
            TerminalControlFrame(
                type = "control",
                sessionId = "term-1",
                cols = 100,
                rows = 30,
                controllerName = "Other Phone",
                isController = false,
                viewers = 2,
                running = false,
                rejected = true
            )
        )
        terminal = store.state.value.terminal
        assertTrue(terminal.controlRejected)
        assertFalse(terminal.isController)
        assertEquals("Other Phone", terminal.controllerName)
        assertNotNull(terminal.error)

        store.deleteTerminal("term-1")
        assertEquals(listOf("term-1"), backend.deletedIds)
        assertTrue(handle.closed)
        assertNull(store.state.value.terminal.activeSessionId)
        assertTrue(store.state.value.terminal.sessions.none { it.id == "term-1" })

        store.createTerminal(kind = "shell", threadId = "t1")
        val input = backend.createdInputs.single()
        assertEquals("t1", input.threadId)
        assertEquals("shell", input.kind)
        assertEquals(80, input.cols)
        assertEquals(24, input.rows)
        assertTrue(input.reuse)
        assertEquals("term-2", store.state.value.terminal.activeSessionId)
    }

    @Test
    fun missingTerminalScopeSurfacesRequiredScopeGuidance() = runTest {
        val backend = TerminalFakeBackend(capabilities = listOf("terminals")).apply { failScope = true }
        val store = terminalStore(backend)
        store.setLanguage(AppLanguage.EN)
        store.refreshSnapshot(silent = true)

        store.refreshTerminals()
        val terminal = store.state.value.terminal
        assertEquals("terminal", terminal.requiredScope)
        assertNotNull(terminal.error)
        assertTrue(terminal.error.orEmpty().contains("terminal"))
        assertEquals(
            store.l10n.tf("error.forbiddenScope", mapOf("scope" to "terminal")),
            terminal.error
        )
        assertEquals(1, backend.listCalls)

        store.createTerminal(kind = "shell")
        assertEquals(1, backend.createCalls)
        assertEquals("terminal", store.state.value.terminal.requiredScope)
        assertEquals(store.l10n.t("terminal.actionFailed"), store.state.value.toast?.title)
    }

    @Test
    fun terminalsEntryIsGatedOnHostCapability() = runTest {
        val backend = TerminalFakeBackend(capabilities = listOf("bots", "files"))
        val store = terminalStore(backend)
        store.refreshSnapshot(silent = true)
        assertFalse(store.state.value.supportsTerminals)

        store.refreshTerminals()
        store.createTerminal(kind = "shell")
        assertEquals(0, backend.listCalls)
        assertEquals(0, backend.createCalls)
        assertTrue(store.state.value.terminal.sessions.isEmpty())
        assertNull(store.state.value.terminal.requiredScope)
    }
}
