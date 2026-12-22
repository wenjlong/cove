package dev.cove.mobile

import dev.cove.mobile.data.*
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.*
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.handleBotsSSEFrame
import dev.cove.mobile.ui.components.CoveMarkdownBlock
import dev.cove.mobile.ui.components.CoveMarkdownParser
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withTimeout
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Response
import okhttp3.ResponseBody.Companion.toResponseBody
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.MediaType.Companion.toMediaType
import org.junit.Assert.*
import org.junit.Test
import java.io.File
import java.time.Instant
import java.util.Locale

private class SyntheticBackend(
    private val question: AgentQuestionnaire? = null,
    private val rejectSend: Boolean = false,
    private val failUpload: Boolean = false
) : CoveBackendClient {
    val cancelledIds = mutableListOf<String>()
    val revokedIds = mutableListOf<String>()

    private val diff = DiffFile(
        id = "d1",
        name = "sample.go",
        path = "pkg/sample.go",
        changeKind = "M",
        added = 12,
        deleted = 3,
        hunkHeader = "@@ -1,3 +1,5 @@",
        lines = listOf(DiffLine(kind = DiffLine.Kind.ADDITION, lineNumber = 1, text = "package sample"))
    )

    private val threads = mutableListOf(
        AgentThread(
            id = "t1",
            title = "Fix SSE reconnect",
            snippet = "Waiting for approval",
            repoName = "sample-repo",
            branch = "fix/sse",
            baseBranch = "main",
            workspace = "worktree",
            provider = AgentProvider.CLAUDE,
            model = "Claude Code",
            status = ThreadStatus.WAITING,
            timeLabel = "刚刚",
            added = 12,
            deleted = 3,
            messages = listOf(ChatTurn(role = ChatTurn.Role.USER, text = "Fix SSE")),
            diffs = listOf(diff)
        ),
        AgentThread(
            id = "t2",
            title = "Refactor parser",
            snippet = "Running tests",
            repoName = "sample-repo",
            branch = "feat/parser",
            baseBranch = "main",
            workspace = "worktree",
            provider = AgentProvider.CODEX,
            model = "Codex",
            status = ThreadStatus.RUNNING,
            timeLabel = "1m 前",
            added = 4,
            deleted = 1
        )
    )

    private val approvals = listOf(
        ApprovalGate(
            id = "ap-1",
            threadID = "t1",
            repoName = "sample-repo",
            branch = "fix/sse",
            worktreeRelativePath = ".worktrees/fix-sse",
            provider = AgentProvider.CLAUDE,
            toolName = "Bash",
            command = "git push origin fix/sse",
            timestampText = "刚刚"
        )
    )

    private fun withQuestion(thread: AgentThread): AgentThread =
        if (thread.id == "t1" && question != null) {
            thread.copy(messages = thread.messages + ChatTurn(role = ChatTurn.Role.ASSISTANT, text = "", isStreaming = true, questions = listOf(question)))
        } else thread

    override suspend fun fetchSnapshot(refreshDiffs: Boolean) = WorkspaceSnapshot(
        host = HostProfile("h1", "Synthetic-Mac", "http://192.168.1.25:8420", 14, true, true, "dev", listOf(14.0)),
        repos = listOf(HostRepo("r1", "sample-repo", "/synthetic/sample-repo", "main")),
        agents = listOf(
            HostAgent(
                id = "claude",
                provider = AgentProvider.CLAUDE,
                name = "Claude",
                label = "Claude Code",
                enabled = true,
                installed = true,
                defaultModel = "Claude Code",
                models = listOf(HostModelOption("claude-opus-4-6", "Claude Opus 4.6", "high", listOf("low", "high", "max")))
            )
        ),
        threads = threads.map(::withQuestion),
        approvals = approvals
    )

    override suspend fun fetchThread(id: String) = withQuestion(threads.first { it.id == id })
    override suspend fun fetchThreadDiffs(id: String) = listOf(diff)
    override suspend fun listDirectory(path: String) = HostDirListing(
        currentPath = path.ifEmpty { "/synthetic" },
        parentPath = "/",
        isGitRepo = false,
        entries = listOf(HostDirEntry("sample-repo", "/synthetic/sample-repo", true))
    )

    override suspend fun registerRepo(path: String) = HostRepo("r-new", "new-repo", path, "main")
    override suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?) {}

    override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {}
    override suspend fun sendMessage(threadID: String, text: String, chips: List<ComposerChip>, mode: PermissionMode): String {
        if (failUpload) throw CoveRemoteException.HttpError(503, "Synthetic failure")
        if (rejectSend) throw CoveRemoteException.HttpError(409, "Question pending")
        return "synthetic reply (${mode.wireValue})"
    }

    override suspend fun cancelThread(threadID: String) {
        cancelledIds.add(threadID)
        val idx = threads.indexOfFirst { it.id == threadID }
        if (idx >= 0) threads[idx] = threads[idx].copy(status = ThreadStatus.READY)
    }
    override suspend fun createThread(draft: NewTaskDraft) = AgentThread(
        id = "t-new",
        title = draft.prompt.ifBlank { "New session" },
        snippet = if (draft.prompt.isBlank()) "Ready" else "Starting",
        repoName = draft.repoName.ifBlank { "Quick" },
        branch = draft.baseBranch,
        baseBranch = draft.baseBranch,
        workspace = draft.workspaceMode.apiValue,
        provider = draft.provider,
        model = draft.provider.defaultModel,
        status = if (draft.prompt.isBlank()) ThreadStatus.READY else ThreadStatus.RUNNING,
        timeLabel = "刚刚",
        added = 0,
        deleted = 0
    )

    override suspend fun updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) =
        threads.first { it.id == threadID }.copy(modelID = modelID, model = modelLabel, effort = effort)

    override suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean) {}
    override suspend fun fetchDevices() = listOf(
        PairedDeviceInfo("dev-self", "Pixel 9 Pro", "刚刚", "刚刚", isCurrentDevice = true),
        PairedDeviceInfo("dev-old", "Old Phone", "昨天", "昨天", isCurrentDevice = false)
    )

    override suspend fun revokeDevice(id: String) { revokedIds.add(id) }
}

private class StubBiometric(private val allow: Boolean) : CoveBiometricAuthenticator {
    override suspend fun authenticate(title: String, subtitle: String): Boolean = allow
}

@OptIn(ExperimentalCoroutinesApi::class)
class CoveMobileUnitTests {
    @Test fun replaceOnlyPreviousPairingOnSameHost() = runTest {
        val backend = SyntheticBackend()
        val current = PairedHostCredentials("https://host.test", "new", "dev-self", "test")
        val old = current.copy(deviceID = "dev-old")
        assertEquals(2, backend.devicesAfterPairing(current, old.copy(baseURL = "https://other.test")).size)
        assertEquals(2, backend.devicesAfterPairing(current, current).size)
        assertTrue(backend.revokedIds.isEmpty())
        assertEquals(listOf("dev-self"), backend.devicesAfterPairing(current, old).map { it.id })
        assertEquals(listOf("dev-old"), backend.revokedIds)
    }

    @Test fun pairingIdentitySurvivesPreferenceReset() {
        val first = pairingClientId(null, "synthetic-a")
        assertEquals(first, pairingClientId(null, "synthetic-a"))
        assertNotEquals(first, pairingClientId(null, "synthetic-b"))
        assertFalse(first.contains("synthetic-a"))
        assertEquals("legacy", pairingClientId("legacy", "synthetic-a"))
        val fallback = pairingClientId(null, null)
        assertTrue(fallback.isNotBlank())
        assertEquals(fallback, pairingClientId(fallback, "synthetic-a"))
    }

    @Test fun markdownImageKeepsItsPosition() {
        val image = ChatImage("img", "mock", markdown = "![mock](a.png)")
        val raw = "Before `![mock](a.png)`\n![mock](a.png)\nAfter"
        assertEquals(listOf(
            CoveMarkdownBlock.Paragraph("Before `![mock](a.png)`"),
            CoveMarkdownBlock.Image(image),
            CoveMarkdownBlock.Paragraph("After")
        ), CoveMarkdownParser.parse(raw, listOf(image)))
        val escaped = "\\![mock](a.png)"
        assertEquals(listOf(CoveMarkdownBlock.Paragraph(escaped)), CoveMarkdownParser.parse(escaped, listOf(image)))
        val web = ChatImage("web", "", "https://example.test/sample", "![](https://example.test/sample)")
        assertEquals(listOf(CoveMarkdownBlock.Image(web)), CoveMarkdownParser.parse(web.markdown!!, listOf(web)))
    }

    @Test
    fun mapsMiMoCodeProvider() {
        assertEquals("mimocode", AgentProvider.fromApiId("mimocode").apiId)
    }

    @Test
    fun mapsOhMyPiAndCodeBuddyProviders() {
        assertEquals("ohmypi", AgentProvider.fromApiId("omp").apiId)
        assertEquals("ohmypi", AgentProvider.fromApiId("ohmypi").apiId)
        assertEquals("cursor", AgentProvider.fromApiId("cursor-agent").apiId)
        assertEquals("copilot", AgentProvider.fromApiId("GitHub Copilot CLI").apiId)
        assertEquals("qwen", AgentProvider.fromApiId("Qwen Code").apiId)
        assertEquals("kiro", AgentProvider.fromApiId("kiro-cli").apiId)
        assertEquals("cline", AgentProvider.fromApiId("Cline").apiId)
        assertEquals("codebuddy", AgentProvider.fromApiId("codebuddy").apiId)
    }

    @Test
    fun remoteTimelineReplacesLegacyAssistantProse() = runTest {
        val raw = """
            {
              "id": "mock-thread",
              "messages": [
                {"id": "mock-turn",
                 "text": "Aggregate prose for older clients", "is_streaming": true,
                 "images": [{"id": "mock-image", "alt": "Mock preview"}],
                 "timeline": [
                   {"id": "mock-text-1", "kind": "text", "text": "Before tools"},
                   {"id": "mock-group", "kind": "activity",
                    "tools": [
                      {"id": "mock-reasoning", "kind": "reasoning", "output": "Inspect the sample"},
                      {"id": "mock-status", "kind": "status", "label": "Updating", "hook_name": "MockEvent", "output": "Sample progress"},
                      {"id": "mock-tool", "kind": "read", "label": "sample.txt", "failed": true},
                      {"id": "mock-file", "kind": "file", "label": "another-sample.txt"},
                      {"id": "mock-write", "kind": "write", "label": "notes.txt"},
                      {"id": "mock-delete", "kind": "delete", "label": "temporary.txt"}
                    ]},
                   {"id": "mock-question-anchor", "kind": "question", "question_id": "mock-question"},
                   {"id": "mock-text-2", "kind": "text", "text": "After tools"}
                 ],
                 "questions": [
                   {"id": "mock-question", "items": [], "can_cancel": true},
                   {"id": "mock-unplaced", "items": [], "can_cancel": true}
                 ]},
                {"id": "mock-legacy", "text": "Legacy prose"},
                {"id": "mock-empty", "text": "Empty timeline prose", "timeline": []}
              ]
            }
        """.trimIndent()
        val httpClient = OkHttpClient.Builder().addInterceptor { chain ->
            val request = chain.request()
            val imageRequest = request.url.encodedPath == "/api/v1/threads/mock-thread/messages/mock-turn/images/mock-image"
            if (imageRequest) assertEquals("Bearer mock-token", request.header("Authorization"))
            Response.Builder()
                .request(chain.request())
                .protocol(Protocol.HTTP_1_1)
                .code(200)
                .message("OK")
                .body(if (imageRequest) "mock bytes".toResponseBody("image/png".toMediaType()) else raw.toResponseBody())
                .build()
        }.build()
        val credentials = PairedHostCredentials("https://example.test", "mock-token", "mock-device", "Mock Host")
        val client = LiveCoveServeClient(credentials, httpClient)
        val (turn, legacy, empty) = client.fetchThread("mock-thread").messages
        val image = turn.images.single()
        assertEquals("Mock preview", image.alt)
        assertEquals("mock bytes", client.fetchMessageImage("mock-thread", turn.id, image).decodeToString())
        assertTrue(legacy.images.isEmpty())

        assertEquals("", turn.assistantProse)
        assertEquals(
            listOf("mock-text-1", "mock-group", "mock-question-anchor", "mock-text-2"),
            turn.timeline.map { it.id }
        )
        assertEquals(
            listOf("Before tools", "After tools"),
            turn.timeline.filterIsInstance<ChatTimelineEntry.Text>().map { it.text }
        )
        val tools = turn.timeline.filterIsInstance<ChatTimelineEntry.Activity>().single().tools
        assertEquals(
            listOf(
                ToolCallRecord.Kind.REASONING, ToolCallRecord.Kind.STATUS, ToolCallRecord.Kind.READ,
                ToolCallRecord.Kind.READ, ToolCallRecord.Kind.EDIT, ToolCallRecord.Kind.EDIT
            ),
            tools.map { it.kind }
        )
        assertEquals("Inspect the sample", tools[0].output)
        assertEquals("Updating", tools[1].label)
        assertEquals("Sample progress", tools[1].output)
        val hook = tools[1]
        assertEquals("MockEvent", hook.hookName)
        assertNull(tools[0].hookName)
        val rows = listOf(hook, hook.copy(id = "mock-hook-2"), tools[0], hook).groupedHookRuns()
        assertEquals(listOf(2, 1, 1), rows.map { it.size })
        assertEquals("mock-hook-2", rows.first().last().id)
        assertTrue(tools[2].failed)
        assertEquals("mock-question", turn.timeline.filterIsInstance<ChatTimelineEntry.Question>().single().questionId)
        assertEquals(listOf("mock-unplaced"), turn.unplacedQuestions.map { it.id })
        assertNull(turn.pendingTimelineQuestionId)
        val anchored = turn.copy(questions = listOf(turn.questions.first()))
        assertEquals("mock-question", anchored.pendingTimelineQuestionId)
        assertNull(anchored.copy(isStreaming = false).pendingTimelineQuestionId)
        assertEquals("Legacy prose", legacy.assistantProse)
        assertEquals("Empty timeline prose", empty.assistantProse)
    }

    @Test
    fun timelineDisclosureKeepsManualChoicesWhenStreamingAddsGroups() {
        val command = ToolCallRecord("mock-tool", ToolCallRecord.Kind.COMMAND, "sample command", "")
        val first = ChatTimelineEntry.Activity("mock-first", listOf(command))
        val second = ChatTimelineEntry.Activity("mock-second", listOf(command))
        val turn = ChatTurn(id = "mock-turn", role = ChatTurn.Role.ASSISTANT, text = "", timeline = listOf(first, second))

        assertFalse(turn.isActivityExpanded(first.id, emptyMap()))
        assertTrue(turn.isActivityExpanded(second.id, emptyMap()))
        val overrides = mapOf((turn.id to first.id) to true, (turn.id to second.id) to false)
        val third = ChatTimelineEntry.Activity("mock-third", listOf(command.copy(output = "sample result")))
        val refreshed = turn.copy(timeline = turn.timeline + third + ChatTimelineEntry.Text("mock-tail", "After tools"))

        assertFalse(refreshed.isActivityExpanded(second.id, emptyMap()))
        assertTrue(refreshed.isActivityExpanded(first.id, overrides))
        assertFalse(turn.isActivityExpanded(second.id, overrides))
        assertFalse(refreshed.isActivityExpanded(second.id, overrides))
        assertTrue(refreshed.isActivityExpanded(third.id, overrides))
        assertFalse(refreshed.copy(id = "mock-other-turn").isActivityExpanded(first.id, overrides))
    }

    @Test
    fun remoteQuestionDecodingAndRequiredAnswers() {
        val raw = """{"id":"mock-q","can_cancel":true,"before_text":"","after_text":"Thanks.","items":[{"prompt":"Which color?","multi_select":false,"has_other":false,"required":true,"is_secret":true,"options":null}]}"""
        val questionnaire = kotlinx.serialization.json.Json.decodeFromString(AgentQuestionnaire.serializer(), raw)
        assertNull(questionnaire.items.single().options)
        assertTrue(questionnaire.items.single().isSecret)
        assertEquals("Thanks.", questionnaire.afterText)
        assertEquals("", ChatTurn(role = ChatTurn.Role.ASSISTANT, text = "Full transcript", questions = listOf(questionnaire)).assistantProse)
        assertFalse(questionnaire.canSubmit(listOf(AgentQuestionAnswer())))
        assertTrue(questionnaire.canSubmit(listOf(AgentQuestionAnswer(other = "Blue"))))
    }

    @Test
    fun asyncQuestionAllowsFollowUps() = runTest {
        val raw = """{"id":"mock-async","async":true,"can_cancel":true,"items":[]}"""
        val question = kotlinx.serialization.json.Json.decodeFromString(AgentQuestionnaire.serializer(), raw)
        val thread = SyntheticBackend(question).fetchSnapshot(false).threads.first { it.id == "t1" }
        assertFalse(thread.hasPendingQuestion)
    }

    @Test
    fun liveQuestionKeepsComposerDraft() = runTest {
        val question = AgentQuestionnaire(
            "mock-q", listOf(AgentQuestion("Which color?", multiSelect = false, hasOther = false, required = true)),
            canCancel = true
        )
        val store = makeStore(client = SyntheticBackend(question))
        store.refreshSnapshot(silent = true)
        store.openThread("t1")
        store.setComposerText("Keep this draft")
        store.sendComposerMessage("t1")
        assertEquals("Keep this draft", store.state.value.composerText)
        assertEquals(listOf(question), store.state.value.thread("t1")?.messages?.lastOrNull()?.questions)
    }

    @Test
    fun questionConflictRestoresDraftAndRemovesUnsentTurn() = runTest {
        val store = makeStore(client = SyntheticBackend(rejectSend = true))
        store.refreshSnapshot(silent = true)
        store.openThread("t1")
        val thread = checkNotNull(store.state.value.thread("t1"))
        store.quoteFileInChat(thread.diffs.first())
        val chips = store.state.value.composerChips
        store.setComposerText("  Keep this draft  ")
        store.sendComposerMessage("t1")

        val state = store.state.value
        assertEquals("  Keep this draft  ", state.composerText)
        assertEquals(chips, state.composerChips)
        assertEquals(thread.messages, state.thread("t1")?.messages)
    }


    @Test
    fun failedAttachmentOnlySendRestoresDraft() = runTest {
        val store = makeStore(client = SyntheticBackend(failUpload = true))
        store.refreshSnapshot(silent = true)
        store.openThread("t1")
        store.addAttachment("t1", "trace.log", byteArrayOf(1), isImage = false)
        val original = store.state.value.thread("t1")?.messages
        store.sendComposerMessage("t1")
        assertArrayEquals(byteArrayOf(1), store.state.value.chipsFor("t1").single().attachmentData)
        assertEquals(original, store.state.value.thread("t1")?.messages)
        assertNotNull(store.state.value.toast)
    }

    private fun localesDir(): File {
        val candidates = listOf(
            File("src/main/assets/locales"),
            File("app/src/main/assets/locales")
        )
        return candidates.first { it.isDirectory }
    }

    private fun makeStore(
        client: CoveBackendClient? = SyntheticBackend(),
        prefs: CovePrefsStore = InMemoryPrefsStore(),
        allowAuth: Boolean = true
    ): CoveStore {
        val dir = localesDir()
        val dispatcher = UnconfinedTestDispatcher()
        return CoveStore(
            client = client,
            prefs = prefs,
            authenticator = StubBiometric(allowAuth),
            notifier = NoOpNotifier(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
            scope = CoroutineScope(SupervisorJob() + dispatcher)
        )
    }

    @Test
    fun composerUsesThreadModes() = runTest {
        val store = makeStore()
        val mode = PermissionMode.native("opencode:yolo", "Sample")
        val thread = SyntheticBackend().fetchSnapshot(false).threads.first().copy(
            provider = AgentProvider.OPENCODE, permissions = listOf(mode)
        )
        store.selectComposerPermission(mode, thread)
        assertEquals(mode, store.state.value.composerPermission(thread))
        assertEquals(PermissionMode.HOST, store.state.value.composerPermission(thread.copy(permissions = listOf(PermissionMode.PLAN_ONLY))))
        assertEquals(PermissionMode.HOST, store.state.value.permissionSelection(AgentProvider.OPENCODE))
    }

    @Test
    fun newTaskRestoresSelectionsAndFallsBackWhenUnavailable() = runTest {
        val prefs = InMemoryPrefsStore()
        val backend = SyntheticBackend()
        val recent = HostRepo("r2", "recent", "/synthetic/recent", "develop")
        val original = makeStore(prefs = prefs)
        original.rememberTaskRepo(recent.path)
        original.rememberTaskAgent(AgentProvider.CODEX)
        val readOnly = PermissionMode.native("read-only", "Read only")
        original.rememberPermission(readOnly, AgentProvider.CODEX)

        val reopened = makeStore(
            client = object : CoveBackendClient by backend {
                override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot {
                    val snapshot = backend.fetchSnapshot(refreshDiffs)
                    val codex = snapshot.agents.first().copy(
                        id = "codex", provider = AgentProvider.CODEX, permissions = listOf(readOnly)
                    )
                    return snapshot.copy(repos = snapshot.repos + recent, agents = snapshot.agents + codex)
                }
            },
            prefs = prefs
        )
        reopened.refreshSnapshot()
        val draft = reopened.newTaskDraft()
        assertEquals(recent.path, draft.repoPath)
        assertEquals(recent.name, draft.repoName)
        assertEquals("develop", draft.baseBranch)
        assertEquals(AgentProvider.CODEX, draft.provider)
        assertEquals(readOnly, draft.permissionMode)

        val fallback = makeStore(prefs = prefs)
        fallback.refreshSnapshot()
        assertEquals("/synthetic/sample-repo", fallback.newTaskDraft().repoPath)
        assertEquals(AgentProvider.CLAUDE, fallback.newTaskDraft().provider)
        assertEquals(PermissionMode.HOST, fallback.newTaskDraft().permissionMode)
    }

    @Test
    fun sseByteParserEmitsFramesAcrossBlankLineDelimiters() {
        val wire = ": connected\n\nid: 7\nevent: message.delta\ndata: {\"thread_id\":\"t1\"}\n\n" +
            "id: 8\r\nevent: thread.finished\r\ndata: {\"thread_id\":\"t1\"}\r\n\r\n"
        val parser = CoveSSEParser()
        val frames = mutableListOf<CoveSSEFrame>()
        for (b in wire.toByteArray(Charsets.UTF_8)) {
            parser.feed(b.toInt() and 0xFF)?.let { frames.add(it) }
        }
        assertEquals(2, frames.size)
        assertEquals(7L, frames[0].seq)
        assertEquals("message.delta", frames[0].event)
        assertEquals("{\"thread_id\":\"t1\"}", frames[0].data)
        assertEquals(8L, frames[1].seq)
        assertEquals("thread.finished", frames[1].event)
    }

    @Test
    fun markdownParserHandlesBlocksTablesTasksAndStreamingFences() {
        val sample = """
            ## Summary

            Paragraph with `inline.kt` and **bold** text.

            - [x] Done item
            - [ ] Todo item
              - Nested bullet

            1. Step one
            2. Step two

            > Quoted note

            | File | Status | Lines |
            | :--- | :---: | ---: |
            | `app.kt` | Ready | +10 |

            ---

            ```kotlin
            val url = "http://localhost:8420" // comment
            fun hello() = 42
            ```

            ```go
            func unclosedStream() {
        """.trimIndent()

        val blocks = CoveMarkdownParser.parse(sample)
        assertEquals(9, blocks.size)
        assertEquals(CoveMarkdownBlock.Heading(2, "Summary"), blocks[0])
        assertEquals(CoveMarkdownBlock.Paragraph("Paragraph with `inline.kt` and **bold** text."), blocks[1])
        assertEquals(
            CoveMarkdownBlock.UnorderedList(
                listOf(
                    CoveMarkdownBlock.ListItem(0, true, "Done item"),
                    CoveMarkdownBlock.ListItem(0, false, "Todo item"),
                    CoveMarkdownBlock.ListItem(1, null, "Nested bullet")
                )
            ),
            blocks[2]
        )
        assertEquals(
            CoveMarkdownBlock.OrderedList(
                listOf(
                    CoveMarkdownBlock.OrderedItem(0, "1", "Step one"),
                    CoveMarkdownBlock.OrderedItem(0, "2", "Step two")
                )
            ),
            blocks[3]
        )
        assertEquals(CoveMarkdownBlock.Blockquote(listOf("Quoted note")), blocks[4])
        assertEquals(
            CoveMarkdownBlock.Table(
                headers = listOf("File", "Status", "Lines"),
                alignments = listOf(
                    CoveMarkdownBlock.TableAlignment.LEADING,
                    CoveMarkdownBlock.TableAlignment.CENTER,
                    CoveMarkdownBlock.TableAlignment.TRAILING
                ),
                rows = listOf(listOf("`app.kt`", "Ready", "+10"))
            ),
            blocks[5]
        )
        assertEquals(CoveMarkdownBlock.ThematicBreak, blocks[6])
        assertEquals(
            CoveMarkdownBlock.CodeBlock(
                "kotlin",
                "val url = \"http://localhost:8420\" // comment\nfun hello() = 42",
                true
            ),
            blocks[7]
        )
        assertEquals(
            CoveMarkdownBlock.CodeBlock("go", "func unclosedStream() {", false),
            blocks[8]
        )
    }

    @Test
    fun lanUrlNormalizationAndPairingUriParsing() {
        assertEquals("http://192.168.1.25:8420/", LiveCoveServeClient.normalizeBaseUrl("192.168.1.25:8420/")?.toString())
        assertEquals("http://192.168.1.25:8080/", LiveCoveServeClient.normalizeBaseUrl("HTTP://192.168.1.25:8080")?.toString())
        assertEquals("https://mac.local:8420/", LiveCoveServeClient.normalizeBaseUrl("HTTPS://mac.local:8420/")?.toString())
        val parsed = LiveCoveServeClient.parsePairingUri("cove://pair?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34")
        assertNotNull(parsed)
        assertEquals("http://192.168.1.25:8420", parsed?.first)
        assertEquals("AB12CD34", parsed?.second)
        val withSlash = LiveCoveServeClient.parsePairingUri("cove://pair/?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34")
        assertNotNull(withSlash)
        assertNull(LiveCoveServeClient.parsePairingUri("https://example.com"))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://pair-evil?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34"))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://pair/extra?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34"))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://pair?host=ftp%3A%2F%2Fevil.test&code=AB12CD34"))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://pair?host=http%3A%2F%2Fbad+host&code=AB12CD34"))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://pair?host=http%3A%2F%2F192.168.1.25%3A8420&code=%ZZ"))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://pair?host=&code=AB12CD34"))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://pair?host=http%3A%2F%2F192.168.1.25%3A8420&code="))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://user@pair?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34"))
        assertNull(LiveCoveServeClient.parsePairingUri("cove://pair:8080?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34"))
    }

    @Test
    fun l10nCatalogsHaveFullParityAcrossAllEightLocales() {
        val dir = localesDir()
        val enRaw = File(dir, "cove-locale-en.json").readText(Charsets.UTF_8)
        val enCatalog = CoveL10n.parseCatalog(enRaw)
        val enKeys = enCatalog.keys
        assertTrue(enKeys.size >= 220)
        val placeholderRegex = Regex("\\{([a-zA-Z0-9_]+)\\}")

        for (lang in AppLanguage.bundledLocales) {
            val raw = File(dir, "cove-locale-${lang.tag}.json").readText(Charsets.UTF_8)
            val catalog = CoveL10n.parseCatalog(raw)
            assertEquals("Key mismatch for ${lang.tag}", enKeys, catalog.keys)
            for ((key, enValue) in enCatalog) {
                val enPlaceholders = placeholderRegex.findAll(enValue).map { it.groupValues[1] }.toSet()
                val localePlaceholders = placeholderRegex.findAll(catalog.getValue(key)).map { it.groupValues[1] }.toSet()
                assertEquals("Placeholder mismatch for ${lang.tag} key $key", enPlaceholders, localePlaceholders)
            }
        }

        assertEquals(AppLanguage.ZH_HANS, CoveL10n.resolveLocale(AppLanguage.SYSTEM, Locale.forLanguageTag("zh-CN")))
        assertEquals(AppLanguage.ZH_HANT, CoveL10n.resolveLocale(AppLanguage.SYSTEM, Locale.forLanguageTag("zh-TW")))
        assertEquals(AppLanguage.JA, CoveL10n.resolveLocale(AppLanguage.SYSTEM, Locale.JAPAN))
        assertEquals(AppLanguage.EN, CoveL10n.resolveLocale(AppLanguage.SYSTEM, Locale.forLanguageTag("pt-BR")))
    }

    @Test
    fun relativeTimeFormatterUsesLocalizedCatalogAndEnglishFallback() {
        val dir = localesDir()
        val en = CoveL10n.fromDirectory(dir, AppLanguage.EN)
        val zh = CoveL10n.fromDirectory(dir, AppLanguage.ZH_HANS)
        val now = Instant.parse("2026-04-01T12:00:00Z")

        assertEquals("just now", RelativeTimeFormatter.format("2026-04-01T11:59:30Z", null, now))
        assertEquals("5m ago", RelativeTimeFormatter.format("2026-04-01T11:55:00Z", en, now))
        assertEquals("2h ago", RelativeTimeFormatter.format("2026-04-01T10:00:00Z", en, now))
        assertEquals("Yesterday", RelativeTimeFormatter.format("2026-03-31T10:00:00Z", en, now))
        assertEquals("3d ago", RelativeTimeFormatter.format("2026-03-29T10:00:00Z", en, now))

        assertEquals(zh.t("common.justNow"), RelativeTimeFormatter.format("2026-04-01T11:59:30Z", zh, now))
        assertEquals(zh.tf("common.minAgo", mapOf("n" to "5")), RelativeTimeFormatter.format("2026-04-01T11:55:00Z", zh, now))
        assertEquals(zh.tf("common.hourAgo", mapOf("n" to "2")), RelativeTimeFormatter.format("2026-04-01T10:00:00Z", zh, now))
        assertEquals(zh.t("common.yesterday"), RelativeTimeFormatter.format("2026-03-31T10:00:00Z", zh, now))
        assertEquals(zh.tf("common.daysAgo", mapOf("n" to "3")), RelativeTimeFormatter.format("2026-03-29T10:00:00Z", zh, now))
        assertEquals("", RelativeTimeFormatter.format("not-a-timestamp", zh, now))
    }

    @Test
    fun coveRemoteExceptionLocalizedMessageUsesCatalog() {
        val dir = localesDir()
        val zh = CoveL10n.fromDirectory(dir, AppLanguage.ZH_HANS)

        assertEquals(zh.t("error.invalidUrl"), formatRemoteError(CoveRemoteException.InvalidUrl(), zh))
        assertEquals(zh.t("error.invalidPairingInput"), formatRemoteError(CoveRemoteException.InvalidPairingInput(), zh))
        assertEquals(zh.t("error.notConnected"), formatRemoteError(CoveRemoteException.NotConnected(), zh))
        assertEquals(zh.t("error.unauthorized"), formatRemoteError(CoveRemoteException.Unauthorized(), zh))
        assertEquals(zh.t("error.botsUnsupported"), formatRemoteError(CoveRemoteException.BotsUnsupported(), zh))
        assertEquals(
            zh.tf("error.httpError", mapOf("code" to "502", "body" to "Bad gateway")),
            formatRemoteError(CoveRemoteException.HttpError(502, "Bad gateway"), zh)
        )
        assertEquals("Host rejected", formatRemoteError(CoveRemoteException.WorktreeIgnored(2, "Host rejected"), zh))
    }

    @Test
    fun settingsPersistAcrossStoreInstances() {
        val prefs = InMemoryPrefsStore()
        val s1 = makeStore(client = null, prefs = prefs)
        s1.setThemeMode(AppThemeMode.DARK)
        s1.setLanguage(AppLanguage.JA)
        s1.setNotifyApprovals(false)
        s1.setRequireBiometrics(false)
        s1.setPermissionMode(PermissionMode.AUTO_EDIT)

        val s2 = makeStore(client = null, prefs = prefs)
        val st = s2.state.value
        assertEquals(AppThemeMode.DARK, st.themeMode)
        assertEquals(AppLanguage.JA, st.language)
        assertFalse(st.notifyApprovals)
        assertFalse(st.requireBiometrics)
        assertEquals(PermissionMode.AUTO_EDIT, st.permissionMode)
    }

    @Test
    fun biometricGateProtectsApprovals() = runTest {
        val blocked = makeStore(allowAuth = false)
        blocked.refreshSnapshot(silent = true)
        blocked.setRequireBiometrics(true)

        blocked.resolveApprovalWithAuth("ap-1", ApprovalDecision.APPROVED)
        assertNull(blocked.state.value.approvals.first { it.id == "ap-1" }.decision)

        // Safe deny works without biometric confirmation
        blocked.resolveApprovalWithAuth("ap-1", ApprovalDecision.DENIED)
        assertEquals(ApprovalDecision.DENIED, blocked.state.value.approvals.first { it.id == "ap-1" }.decision)

        val allowed = makeStore(allowAuth = true)
        allowed.refreshSnapshot(silent = true)
        allowed.setRequireBiometrics(true)
        allowed.resolveApprovalWithAuth("ap-1", ApprovalDecision.APPROVED)
        assertEquals(ApprovalDecision.APPROVED, allowed.state.value.approvals.first { it.id == "ap-1" }.decision)    }

    @Test
    fun cancelModelSwitchCreateDeleteAndDevicesFlows() = runTest {
        val backend = SyntheticBackend()
        val store = makeStore(client = backend)
        store.refreshSnapshot(silent = true)

        assertEquals(HostConnectionState.LIVE, store.state.value.connectionState)
        assertEquals(2, store.state.value.threads.size)

        // Cancel running thread t2
        store.cancelThread("t2")
        assertEquals(listOf("t2"), backend.cancelledIds)
        assertEquals(ThreadStatus.READY, store.state.value.thread("t2")?.status)

        // Switch model
        store.updateThreadModel("t1", "claude-opus-4-6", "Claude Opus 4.6", "max")
        assertEquals("Claude Opus 4.6", store.state.value.thread("t1")?.model)
        assertEquals("max", store.state.value.thread("t1")?.effort)

        // Create empty session (optional prompt) & delete it
        store.createNewTask(NewTaskDraft(repoName = "sample-repo", repoPath = "/synthetic/sample-repo", prompt = ""))
        assertEquals("t-new", store.state.value.activeThreadId)
        assertEquals(ThreadStatus.READY, store.state.value.thread("t-new")?.status)
        store.deleteThread("t-new", removeWorktree = false)
        assertNull(store.state.value.thread("t-new"))
        assertNull(store.state.value.activeThreadId)

        // Devices fetch & revoke
        store.refreshDevices()
        assertEquals(2, store.state.value.pairedDevices.size)
        store.revokeDevice("dev-old")
        assertEquals(1, store.state.value.pairedDevices.size)
        assertEquals(listOf("dev-old"), backend.revokedIds)
    }

    @Test
    fun liveClientPairsWithMockWebServerAndSendsClientId() = runTest {
        val server = MockWebServer()
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody(
                    """
                    {
                      "device_id": "dev-99",
                      "device_name": "Pixel 9 Pro",
                      "token": "cove_test_token",
                      "host": {
                        "id": "host-1",
                        "name": "Test-Mac",
                        "tailscale_host": "192.168.1.25:8420",
                        "version": "v0.2.0",
                        "online": true
                      }
                    }
                    """.trimIndent()
                )
        )
        server.start()
        try {
            val baseUrl = server.url("/").toString()
            val (creds, host) = LiveCoveServeClient.pair(
                rawHost = baseUrl,
                code = "ABCD1234",
                deviceName = "Pixel 9 Pro",
                clientID = "android-client-uuid-1"
            )
            assertEquals("dev-99", creds.deviceID)
            assertEquals("cove_test_token", creds.token)
            assertEquals("Test-Mac", host.name)

            val recorded = server.takeRequest()
            val body = recorded.body.readUtf8()
            assertTrue(body.contains("android-client-uuid-1"))
            assertTrue(body.contains("ABCD1234"))
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun snapshotRefreshReplacesQueueAndPreservesTranscript() = runTest {
        MockWebServer().use { server ->
            server.start()
            val client = LiveCoveServeClient(PairedHostCredentials(server.url("/").toString(), "mock-token", "mock-device", "Mock host"))
            val store = makeStore(client = client)
            server.enqueue(MockResponse().setBody("""
                {"threads":[{"id":"sample","messages":[{"id":"active","role":"assistant","text":"Working"}],
                "queued_messages":[{"id":"q1","role":"user","text":"First follow-up"}]}]}
            """.trimIndent()))
            server.enqueue(MockResponse().setBody("""{"threads":[{"id":"sample"}]}"""))
            server.enqueue(MockResponse().setBody("""{"threads":[{"id":"sample","queued_messages":[]}]}"""))

            store.refreshSnapshot(silent = true)
            assertEquals(listOf("q1"), store.state.value.thread("sample")?.queuedMessages?.map { it.id })
            store.refreshSnapshot(silent = true)
            assertEquals(listOf("q1"), store.state.value.thread("sample")?.queuedMessages?.map { it.id })
            store.refreshSnapshot(silent = true)
            assertEquals(emptyList<ChatTurn>(), store.state.value.thread("sample")?.queuedMessages)
            assertEquals(listOf("active"), store.state.value.thread("sample")?.messages?.map { it.id })
        }
    }

    @Test
    fun remoteThreadDecodesQueueSeparatelyFromTranscript() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(PairedHostCredentials(server.url("/").toString(), "mock-token", "mock-device", "Mock host"))
            server.enqueue(MockResponse().setBody("""
                {
                  "id":"sample",
                  "messages":[{"id":"active","role":"assistant","text":"","is_streaming":true}],
                  "queued_messages":[{"id":"q1","role":"user","text":"First follow-up"},{"id":"q2","role":"user","text":"Second follow-up"}]
                }
            """.trimIndent()))
            server.enqueue(MockResponse().setBody("""{"id":"sample","queued_messages":[],"messages":[{"id":"q1","role":"user","text":"First follow-up"}]}"""))
            server.enqueue(MockResponse().setBody("""{"id":"sample"}"""))

            val active = client.fetchThread("sample")
            assertEquals(listOf("active"), active.messages.map { it.id })
            assertEquals(listOf("q1", "q2"), active.queuedMessages?.map { it.id })
            assertEquals(emptyList<ChatTurn>(), client.fetchThread("sample").queuedMessages)
            assertNull(client.fetchThread("sample").queuedMessages)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun appUpdaterSelectsHighestApkReleaseAndVerifiesSha256() = runTest {
        assertTrue(CoveSemVer.isNewer("v0.2.0", "0.1.0"))
        assertTrue(CoveSemVer.isNewer("android-v0.2.5", "0.2.0"))
        assertTrue(CoveSemVer.isNewer("mobile-v0.3.0", "0.3.0-rc.1"))
        assertFalse(CoveSemVer.isNewer("v0.2.0-beta.1", "0.2.0"))

        val fakeApkBytes = "synthetic-apk-payload-v0.2.5".toByteArray(Charsets.UTF_8)
        val expectedSha = java.security.MessageDigest.getInstance("SHA-256")
            .digest(fakeApkBytes)
            .joinToString("") { "%02x".format(it) }

        val server = MockWebServer()
        server.start()
        try {
            val base = server.url("/").toString().trimEnd('/')
            // 1. Releases listing: includes desktop-only v0.3.0 (no APK), prerelease v0.4.0-rc.1,
            //    bundled v0.2.0, and standalone android-v0.2.5 -> updater MUST pick android-v0.2.5!
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    [
                      {
                        "tag_name": "v0.4.0-rc.1",
                        "prerelease": true,
                        "assets": [{"name": "Cove-v0.4.0-rc.1-android.apk", "size": 10, "browser_download_url": "$base/pre.apk"}]
                      },
                      {
                        "tag_name": "v0.3.0",
                        "prerelease": false,
                        "assets": [{"name": "Cove-v0.3.0-macos-arm64.zip", "size": 10, "browser_download_url": "$base/mac.zip"}]
                      },
                      {
                        "tag_name": "android-v0.2.5",
                        "prerelease": false,
                        "body": "Android fix",
                        "html_url": "https://example.com/rel/android-v0.2.5",
                        "assets": [
                          {"name": "Cove-android-v0.2.5-android.apk", "size": ${fakeApkBytes.size}, "browser_download_url": "$base/dl/android-v0.2.5.apk"},
                          {"name": "SHA256SUMS.txt", "size": 90, "browser_download_url": "$base/dl/SHA256SUMS.txt"}
                        ]
                      },
                      {
                        "tag_name": "v0.2.0",
                        "prerelease": false,
                        "assets": [{"name": "Cove-v0.2.0-android.apk", "size": 10, "browser_download_url": "$base/old.apk"}]
                      }
                    ]
                    """.trimIndent()
                )
            )
            // 2. Valid SHA256SUMS.txt + valid APK download
            server.enqueue(MockResponse().setResponseCode(200).setBody("$expectedSha  Cove-android-v0.2.5-android.apk\n"))
            server.enqueue(MockResponse().setResponseCode(200).setBody(okio.Buffer().write(fakeApkBytes)))
            // 3. Mismatched SHA256SUMS.txt + APK download -> must throw SecurityException
            server.enqueue(MockResponse().setResponseCode(200).setBody("${"0".repeat(64)}  Cove-android-v0.2.5-android.apk\n"))
            server.enqueue(MockResponse().setResponseCode(200).setBody(okio.Buffer().write(fakeApkBytes)))

            val updater = CoveAppUpdater(repoSlug = "synthetic/cove", apiBaseUrl = base)
            val found = updater.checkForUpdate("0.1.0")
            assertNotNull(found)
            assertEquals("android-v0.2.5", found!!.tag)
            assertEquals("0.2.5", found.version)

            val tmpDir = kotlin.io.path.createTempDirectory("cove-upd-test").toFile()
            try {
                var lastPct = 0f
                val apkFile = updater.downloadAndVerify(found, tmpDir) { lastPct = it }
                assertTrue(apkFile.exists())
                assertEquals(1f, lastPct, 0.001f)
                assertArrayEquals(fakeApkBytes, apkFile.readBytes())

                var failedWithSecurity = false
                try {
                    updater.downloadAndVerify(found, tmpDir) {}
                } catch (_: SecurityException) {
                    failedWithSecurity = true
                }
                assertTrue("Expected SHA-256 mismatch to throw SecurityException", failedWithSecurity)
            } finally {
                tmpDir.deleteRecursively()
            }
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun appUpdaterPaginatesPastDesktopOnlyReleases() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val base = server.url("").toString().trimEnd('/')
            // Page 1: full page of desktop-only releases (no .apk assets).
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    [
                      {"tag_name": "v0.15.0", "prerelease": false, "assets": [{"name": "Cove-v0.15.0-macos-arm64.zip", "size": 10, "browser_download_url": "$base/m15.zip"}]},
                      {"tag_name": "v0.14.0", "prerelease": false, "assets": [{"name": "Cove-v0.14.0-macos-arm64.zip", "size": 10, "browser_download_url": "$base/m14.zip"}]}
                    ]
                    """.trimIndent()
                )
            )
            // Page 2: standalone Android release discovered past the desktop releases.
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    [
                      {"tag_name": "android-v0.2.0", "prerelease": false, "assets": [{"name": "Cove-android-v0.2.0-android.apk", "size": 42, "browser_download_url": "$base/a020.apk"}]}
                    ]
                    """.trimIndent()
                )
            )

            val updater = CoveAppUpdater(repoSlug = "synthetic/cove", apiBaseUrl = base, perPage = 2, maxPages = 3)
            val found = updater.checkForUpdate("0.1.0")
            assertNotNull(found)
            assertEquals("android-v0.2.0", found!!.tag)
            assertEquals("0.2.0", found.version)
            assertEquals(2, server.requestCount)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun appUpdaterFailsClosedWithoutValidSha256() = runTest {
        assertNull(CoveAppUpdater.parseSha256Sums("${"z".repeat(64)}  app.apk\n", "app.apk"))
        assertEquals("a".repeat(64), CoveAppUpdater.parseSha256Sums("${"A".repeat(64)}  app.apk\n", "app.apk"))

        val server = MockWebServer()
        server.start()
        val tmpDir = kotlin.io.path.createTempDirectory("cove-upd-failclosed").toFile()
        try {
            val base = server.url("/").toString().trimEnd('/')
            val updater = CoveAppUpdater(repoSlug = "synthetic/cove", apiBaseUrl = base)
            val apkUrl = "$base/app.apk"

            fun release(checksumsUrl: String?) = AppReleaseInfo(
                tag = "android-v0.3.0",
                version = "0.3.0",
                assetName = "app.apk",
                apkDownloadUrl = apkUrl,
                apkSizeBytes = 10,
                checksumsUrl = checksumsUrl,
                releaseNotes = "",
                htmlUrl = "$base/rel"
            )

            // 1. Missing checksumsUrl -> refused before any network request
            var threw = false
            try { updater.downloadAndVerify(release(null), tmpDir) {} } catch (_: SecurityException) { threw = true }
            assertTrue("Expected SecurityException for null checksumsUrl", threw)
            assertEquals(0, server.requestCount)

            // 2. Blank checksumsUrl -> refused
            threw = false
            try { updater.downloadAndVerify(release("   "), tmpDir) {} } catch (_: SecurityException) { threw = true }
            assertTrue("Expected SecurityException for blank checksumsUrl", threw)
            assertEquals(0, server.requestCount)

            // 3. Non-2xx SHA256SUMS.txt -> refused
            server.enqueue(MockResponse().setResponseCode(404))
            threw = false
            try { updater.downloadAndVerify(release("$base/SHA256SUMS.txt"), tmpDir) {} } catch (_: SecurityException) { threw = true }
            assertTrue("Expected SecurityException for 404 checksums", threw)

            // 4. Missing asset entry -> refused
            server.enqueue(MockResponse().setResponseCode(200).setBody("${"a".repeat(64)}  other.apk\n"))
            threw = false
            try { updater.downloadAndVerify(release("$base/SHA256SUMS.txt"), tmpDir) {} } catch (_: SecurityException) { threw = true }
            assertTrue("Expected SecurityException for missing checksum entry", threw)

            // 5. Non-hex 64-char hash -> refused
            server.enqueue(MockResponse().setResponseCode(200).setBody("${"g".repeat(64)}  app.apk\n"))
            threw = false
            try { updater.downloadAndVerify(release("$base/SHA256SUMS.txt"), tmpDir) {} } catch (_: SecurityException) { threw = true }
            assertTrue("Expected SecurityException for invalid hex hash", threw)
        } finally {
            tmpDir.deleteRecursively()
            server.shutdown()
        }
    }

    @Test
    fun sseParserHandlesBareCrAndBoundsOversizedLinesAndFrames() {
        fun feedAll(parser: CoveSSEParser, text: String): List<CoveSSEFrame> {
            val out = mutableListOf<CoveSSEFrame>()
            for (b in text.toByteArray(Charsets.UTF_8)) {
                parser.feed(b.toInt() and 0xFF)?.let { out += it }
            }
            return out
        }

        // Bare \r and \r\r
        val crFrames = feedAll(CoveSSEParser(), "id: 7\revent: ping\rdata: one\rdata: two\r\r")
        assertEquals(listOf(CoveSSEFrame(7L, "ping", "one\ntwo")), crFrames)

        // \r\n\r\n and mixed \r\r\n
        val mixedFrames = feedAll(CoveSSEParser(), "id: 8\r\ndata: crlf\r\n\r\ndata: mixed\r\r\ndata: last\n\n")
        assertEquals(
            listOf(
                CoveSSEFrame(8L, "message", "crlf"),
                CoveSSEFrame(8L, "message", "mixed"),
                CoveSSEFrame(8L, "message", "last")
            ),
            mixedFrames
        )

        // Oversized line is discarded and parser recovers cleanly on next frame
        val lineBounded = feedAll(
            CoveSSEParser(maxLineBytes = 16, maxFrameBytes = 64),
            "id: 1\ndata: 0123456789abcdefX\n\ndata: ok\n\n"
        )
        assertEquals(listOf(CoveSSEFrame(1L, "message", "ok")), lineBounded)

        // Oversized frame is discarded and parser recovers cleanly on next frame
        val frameBounded = feedAll(
            CoveSSEParser(maxLineBytes = 64, maxFrameBytes = 12),
            "data: 123456\ndata: 7890123\n\ndata: ok\n\n"
        )
        assertEquals(listOf(CoveSSEFrame(0L, "message", "ok")), frameBounded)
    }

    @Test
    fun liveClientEncodesPathSegmentsSafelyWithoutDoubleEncoding() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val base = server.url("/").toString().trimEnd('/')
            val client = LiveCoveServeClient(
                PairedHostCredentials(base, "tok", "dev-1", "Synth"),
                httpClient = OkHttpClient()
            )
            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"id":"x"}"""))
            client.fetchThread("t 1/a%20b")
            val req1 = server.takeRequest()
            assertEquals("/api/v1/threads/t%201%2Fa%2520b", req1.path)

            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"files":[]}"""))
            client.fetchBotWorkerDiff("bot/1", "wk 2")
            val req2 = server.takeRequest()
            assertEquals("/api/v1/bots/bot%2F1/workers/wk%202/diff", req2.path)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun threadDraftsAndChipsAreIsolatedAndSendFailureRollsBackCleanly() = runTest {
        val base = SyntheticBackend()
        val store = makeStore(client = object : CoveBackendClient by base {
            override suspend fun sendMessage(
                threadID: String,
                text: String,
                chips: List<ComposerChip>,
                mode: PermissionMode
            ): String {
                throw CoveRemoteException.HttpError(500, "Server exploded")
            }
        })
        store.refreshSnapshot(silent = true)

        store.openThread("t1")
        val t1Diff = checkNotNull(store.state.value.thread("t1")).diffs.first()
        store.setComposerText("t1", "draft one")
        store.quoteFileInChat(t1Diff, "t1")

        // Switching to t2 must NOT leak t1's draft or @file chip
        store.openThread("t2")
        assertEquals("", store.state.value.composerText)
        assertTrue(store.state.value.composerChips.isEmpty())
        store.setComposerText("t2", "draft two")

        // Back on t1, original draft & chip remain intact
        store.openThread("t1")
        assertEquals("draft one", store.state.value.composerText)
        assertEquals(1, store.state.value.composerChips.size)

        // Plain-text non-409 send failure (when !waitsForHost) rolls back draft, chips, messages, status, snippet, and shows toast
        val before = checkNotNull(store.state.value.thread("t1"))
        val savedChips = store.state.value.chipsFor("t1")
        store.sendComposerMessage("t1")

        val after = checkNotNull(store.state.value.thread("t1"))
        assertEquals("draft one", store.state.value.composerTextFor("t1"))
        assertEquals(savedChips, store.state.value.chipsFor("t1"))
        assertEquals(before.messages, after.messages)
        assertEquals(before.status, after.status)
        assertEquals(before.snippet, after.snippet)
        assertNotNull(store.state.value.toast)
    }

    @Test
    fun sendFailureMergesNewlyTypedDraftInsteadOfOverwriting() = runTest {
        val base = SyntheticBackend()
        val gate = CompletableDeferred<Unit>()
        val scope = CoroutineScope(SupervisorJob() + StandardTestDispatcher(testScheduler))
        val dir = localesDir()
        val store = CoveStore(
            client = object : CoveBackendClient by base {
                override suspend fun sendMessage(
                    threadID: String,
                    text: String,
                    chips: List<ComposerChip>,
                    mode: PermissionMode
                ): String {
                    gate.await()
                    throw CoveRemoteException.HttpError(500, "Failed")
                }
            },
            authenticator = StubBiometric(true),
            l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
            scope = scope
        )
        store.refreshSnapshot(silent = true)
        store.openThread("t1")
        store.setComposerText("t1", "first")
        val job = store.scope.launch { store.sendComposerMessage("t1") }
        runCurrent()
        store.setComposerText("t1", "second")
        gate.complete(Unit)
        job.join()
        assertEquals("first\nsecond", store.state.value.composerTextFor("t1"))
    }

    @Test
    fun resolveApprovalFailureRollsBackStateAndShowsToast() = runTest {
        val base = SyntheticBackend()
        val store = makeStore(client = object : CoveBackendClient by base {
            override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {
                throw CoveRemoteException.HttpError(500, "Approval rejected by host")
            }
        })
        store.refreshSnapshot(silent = true)
        val beforeGate = store.state.value.approvals.first()
        val beforeThread = checkNotNull(store.state.value.thread(beforeGate.threadID))

        store.resolveApproval(beforeGate.id, ApprovalDecision.APPROVED)

        val afterGate = store.state.value.approvals.first { it.id == beforeGate.id }
        val afterThread = checkNotNull(store.state.value.thread(beforeGate.threadID))
        assertEquals(beforeGate, afterGate)
        assertEquals(beforeThread.status, afterThread.status)
        assertEquals(beforeThread.snippet, afterThread.snippet)
        assertEquals(store.l10n.t("toast.sendFailTitle"), store.state.value.toast?.title)
    }

    @Test
    fun deepLinksQueueColdStartThreadAndSwitchToBotsTab() = runTest {
        val store = makeStore(client = SyntheticBackend())
        // Cold start before bootstrap has loaded threads
        store.handleDeepLink("cove://thread/t1?tab=diff#msg-9")
        assertNull(store.state.value.activeThreadId)
        assertEquals("cove://thread/t1?tab=diff#msg-9", store.pendingDeepLink)

        // Bootstrap hydrates snapshot and consumes pending deep link
        store.bootstrap()
        assertNull(store.pendingDeepLink)
        assertEquals(RootTab.INBOX, store.state.value.activeTab)
        assertEquals("t1", store.state.value.activeThreadId)
        assertEquals(DetailTab.DIFF, store.state.value.detailTab)

        // Bots tab deep link
        store.handleDeepLink("cove://tab/bots?source=push")
        assertEquals(RootTab.BOTS, store.state.value.activeTab)
        assertNull(store.state.value.activeThreadId)
        assertNull(store.pendingDeepLink)

        // After initial snapshot load, unresolved thread links must NOT remain armed
        store.handleDeepLink("cove://thread/nonexistent-id")
        assertNull(store.pendingDeepLink)

        // A cold-start pending thread link is cleared by a subsequent tab link
        val coldStore = makeStore(client = SyntheticBackend())
        coldStore.handleDeepLink("cove://thread/t1?tab=diff")
        assertEquals("cove://thread/t1?tab=diff", coldStore.pendingDeepLink)
        coldStore.handleDeepLink("cove://tab/bots")
        assertNull(coldStore.pendingDeepLink)
        assertEquals(RootTab.BOTS, coldStore.state.value.activeTab)

        // An unresolved cold-start link is consumed and cleared on initial refresh
        val unresolvedStore = makeStore(client = SyntheticBackend())
        unresolvedStore.handleDeepLink("cove://thread/missing-thread")
        assertEquals("cove://thread/missing-thread", unresolvedStore.pendingDeepLink)
        unresolvedStore.refreshSnapshot(silent = true)
        assertNull(unresolvedStore.pendingDeepLink)
        assertNull(unresolvedStore.state.value.activeThreadId)
    }

    @Test
    fun mainSseLoopStopsImmediatelyOnUnauthorized() = runBlocking {
        val server = MockWebServer()
        server.start()
        try {
            server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"unauthorized"}"""))
            val base = server.url("/").toString().trimEnd('/')
            val live = LiveCoveServeClient(
                PairedHostCredentials(base, "expired", "dev-1", "Synth"),
                httpClient = OkHttpClient(),
                sseClient = OkHttpClient()
            )
            val dir = localesDir()
            val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
            val store = CoveStore(
                client = live,
                authenticator = StubBiometric(true),
                l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
                scope = scope
            )
            store._state.update {
                it.copy(
                    isLiveMode = true,
                    host = HostProfile("h1", "Synth", base, 10, true, true, "v1", listOf(10.0))
                )
            }
            store.startSSELoop(live)
            val expiredState = withTimeout(5000) {
                store.state.first { it.pairingErrorMessage != null }
            }
            assertEquals(false, expiredState.host?.isOnline)
            assertEquals(false, expiredState.host?.sseConnected)
            assertTrue(expiredState.authExpired)
            assertFalse(expiredState.showQRPairingSheet)
            assertEquals(1, server.requestCount)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun sseSyncCoalescesApprovalAndFinishedNotifications() = runTest {
        val base = SyntheticBackend()
        val gate = CompletableDeferred<Unit>()
        var blockNextSnapshot = false
        val notified = mutableListOf<String?>()
        val fakeNotifier = object : CoveNotifier {
            override fun hasPermission() = true
            override fun notify(id: Int, title: String, body: String, threadId: String?) {
                notified += threadId
            }
        }
        val dir = localesDir()
        val store = CoveStore(
            client = object : CoveBackendClient by base {
                override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot {
                    if (blockNextSnapshot) gate.await()
                    return base.fetchSnapshot(refreshDiffs)
                }
            },
            authenticator = StubBiometric(true),
            notifier = fakeNotifier,
            l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
            scope = CoroutineScope(SupervisorJob() + StandardTestDispatcher(testScheduler))
        )
        store.refreshSnapshot(silent = true)

        // Block first sync loop iteration so subsequent frames coalesce while sseSyncJob is active
        blockNextSnapshot = true
        store.handleSSEFrame(CoveSSEFrame(1, "message.updated", """{"thread_id":"t1"}"""))
        runCurrent()
        store.handleSSEFrame(CoveSSEFrame(2, "approval.requested", """{"thread_id":"t1"}"""))
        store.handleSSEFrame(CoveSSEFrame(3, "thread.finished", """{"thread_id":"t2"}"""))

        blockNextSnapshot = false
        gate.complete(Unit)
        advanceUntilIdle()

        assertTrue("Expected approval notification for t1, got $notified", "t1" in notified)
        assertTrue("Expected finished notification for t2, got $notified", "t2" in notified)
    }

    @Test
    fun disconnectHostClearsAllTransientStateAndPrefs() = runTest {
        val prefs = InMemoryPrefsStore()
        prefs.lastTaskRepoPath = "/tmp/repo"
        prefs.lastTaskAgent = "codex"
        prefs.permissionMode = PermissionMode.AUTO_EDIT
        prefs.saveTaskPermission(AgentProvider.CLAUDE, "ask")

        val store = makeStore(client = SyntheticBackend(), prefs = prefs)
        store.refreshSnapshot(silent = true)
        store.openThread("t1", DetailTab.DIFF)
        store.setInboxFilter(InboxFilter.ACTIVE)
        store.setComposerText("t1", "draft")
        store.quoteFileInChat(checkNotNull(store.state.value.thread("t1")).diffs.first(), "t1")
        store.selectDiffFile("t1", "d1")
        store.setShowNewTaskSheet(true)
        store.setShowQRPairingSheet(true)
        store.knownPendingBotItemIds = setOf("item-1")
        store.hasLoadedBotsSnapshotOnce = true
        store.pendingDeepLink = "cove://thread/t1"
        store._state.update {
            it.copy(
                isSyncing = true,
                isBotsSyncing = true,
                isPairingInProgress = true,
                pairingErrorMessage = "err",
                botModes = mapOf("b::p" to emptyList()),
                botConnectorStatus = mapOf("b:tg" to "ok"),
                botsFilter = BotsFilter.NEEDS_YOU,
                botChatDrafts = mapOf(BotLaneKey("b", "c") to "hi"),
                botGroupDrafts = mapOf("g" to "yo"),
                botWorkerDrafts = mapOf(BotLaneKey("b", "w") to "fix"),
                sendingAttachmentThreadIds = setOf("t1"),
                showQuickCreateSheet = true,
                showCreateBotSheet = true,
                showCreateGroupSheet = true
            )
        }

        store.disconnectHost()

        val s = store.state.value
        assertFalse(s.isLiveMode)
        assertFalse(s.isSyncing)
        assertFalse(s.isBotsSyncing)
        assertFalse(s.isPairingInProgress)
        assertNull(s.pairingErrorMessage)
        assertNull(s.host)
        assertNull(s.activeThreadId)
        assertEquals(DetailTab.CHAT, s.detailTab)
        assertEquals(InboxFilter.ALL, s.inboxFilter)
        assertEquals(BotsFilter.ALL, s.botsFilter)
        assertEquals(PermissionMode.HOST, s.permissionMode)
        assertTrue(s.taskPermissions.isEmpty())
        assertTrue(s.botModes.isEmpty())
        assertTrue(s.botConnectorStatus.isEmpty())
        assertTrue(s.sendingAttachmentThreadIds.isEmpty())
        assertTrue(s.selectedDiffFileIdByThread.isEmpty())
        assertTrue(s.threadDrafts.isEmpty())
        assertTrue(s.threadDraftChips.isEmpty())
        assertTrue(s.botChatDrafts.isEmpty())
        assertTrue(s.botGroupDrafts.isEmpty())
        assertTrue(s.botWorkerDrafts.isEmpty())
        assertFalse(s.showNewTaskSheet)
        assertFalse(s.showQRPairingSheet)
        assertFalse(s.showQuickCreateSheet)
        assertFalse(s.showCreateBotSheet)
        assertFalse(s.showCreateGroupSheet)
        assertTrue(store.knownPendingBotItemIds.isEmpty())
        assertFalse(store.hasLoadedBotsSnapshotOnce)
        assertNull(store.pendingDeepLink)
        assertNull(prefs.lastTaskRepoPath)
        assertNull(prefs.lastTaskAgent)
        assertEquals(PermissionMode.HOST, prefs.permissionMode)
        assertEquals("", prefs.taskPermission(AgentProvider.CLAUDE))
        assertEquals(store.l10n.t("toast.disconnectedTitle"), s.toast?.title)
    }

    @Test
    fun bootstrapSurfacesCredentialLoadFailureWithoutCrashing() = runTest {
        val delegate = InMemoryPrefsStore()
        val failingPrefs = object : CovePrefsStore by delegate {
            override fun loadCredentials(): PairedHostCredentials? {
                throw IllegalStateException("Keystore key invalidated")
            }
        }
        val store = makeStore(client = null, prefs = failingPrefs)
        store.bootstrap()

        assertFalse(store.state.value.isLiveMode)
        assertEquals(store.l10n.t("error.storageReadFailed"), store.state.value.toast?.title)
    }

    @Test
    fun pairWithLanHostDoesNotSucceedWhenCredentialSaveFails() = runTest {
        val server = MockWebServer()
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .addHeader("Content-Type", "application/json")
                .setBody("""{"device_id":"d1","device_name":"Pixel","token":"tok-1","host":{"id":"h1","name":"Mac","tailscale_host":"","version":"0.1.0","online":true}}""")
        )
        server.start()
        try {
            val delegate = InMemoryPrefsStore()
            val failingPrefs = object : CovePrefsStore by delegate {
                override fun saveCredentials(creds: PairedHostCredentials) {
                    throw IllegalStateException("Keystore write failed")
                }
            }
            val store = makeStore(client = null, prefs = failingPrefs)
            store.pairWithLANHost(server.url("/").toString(), "123456")

            assertFalse(store.state.value.isLiveMode)
            assertFalse(store.state.value.isPairingInProgress)
            assertEquals("Keystore write failed", store.state.value.pairingErrorMessage)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun transportPolicyAllowsPrivateTailscaleAndBlocksPublicHttp() {
        assertTrue(CoveTransportPolicy.isPlainHttpAllowed("localhost"))
        assertTrue(CoveTransportPolicy.isPlainHttpAllowed("127.0.0.1"))
        assertTrue(CoveTransportPolicy.isPlainHttpAllowed("::1"))
        assertTrue(CoveTransportPolicy.isPlainHttpAllowed("10.0.0.5"))
        assertTrue(CoveTransportPolicy.isPlainHttpAllowed("172.16.4.2"))
        assertTrue(CoveTransportPolicy.isPlainHttpAllowed("192.168.1.42"))
        assertTrue(CoveTransportPolicy.isPlainHttpAllowed("100.64.0.1"))
        assertTrue(CoveTransportPolicy.isPlainHttpAllowed("100.127.255.254"))
        assertFalse(CoveTransportPolicy.isPlainHttpAllowed("example.com"))
        assertFalse(CoveTransportPolicy.isPlainHttpAllowed("100.63.0.1"))
        assertFalse(CoveTransportPolicy.isPlainHttpAllowed("172.32.0.1"))
        assertFalse(CoveTransportPolicy.isPlainHttpAllowed("8.8.8.8"))

        val rejected = runCatching {
            LiveCoveServeClient(PairedHostCredentials("http://cove.example.com", "tok", "d1", "Pub"))
        }.exceptionOrNull()
        assertTrue(rejected is CoveRemoteException.InsecurePublicHttp)

        val allowedHttps = runCatching {
            LiveCoveServeClient(PairedHostCredentials("https://cove.example.com", "tok", "d1", "Pub"))
        }.getOrNull()
        assertNotNull(allowedHttps)

        val allowedTailscale = runCatching {
            LiveCoveServeClient(PairedHostCredentials("http://100.101.102.103:8420", "tok", "d1", "TS"))
        }.getOrNull()
        assertNotNull(allowedTailscale)
    }

    @Test
    fun keepAlivePolicyAndCapabilitiesAndForbiddenScope() = runTest {
        assertFalse(dev.cove.mobile.service.shouldRunKeepAlive(false, true, 1, 1))
        assertFalse(dev.cove.mobile.service.shouldRunKeepAlive(true, false, 0, 0))
        assertTrue(dev.cove.mobile.service.shouldRunKeepAlive(true, true, 0, 0))
        assertTrue(dev.cove.mobile.service.shouldRunKeepAlive(true, false, 1, 0))
        assertTrue(dev.cove.mobile.service.shouldRunKeepAlive(true, false, 0, 1))

        val host = HostProfile("h1", "Host", "http://127.0.0.1:8420", 12, true, true, "v1", listOf(12.0), listOf("bots", "push_apns"))
        assertTrue(host.advertisesBots)
        assertTrue(host.supportsApns)
        assertFalse(host.supportsTerminals)

        val en = CoveL10n.fromDirectory(localesDir(), AppLanguage.EN)
        val msg = formatRemoteError(CoveRemoteException.ForbiddenScope("admin", "missing required scope: admin"), en)
        assertTrue(msg.contains("admin"))
    }

    @Test
    fun botsEventSeqDeduplicatesRedundantRefreshes() = runTest {
        val store = makeStore()
        store.hasLoadedBotsSnapshotOnce = true
        store.lastBotsEventSeq = 5L

        store.handleBotsSSEFrame(CoveSSEFrame(5L, "bots.changed", """{"seq":5}"""))
        assertFalse(store.pendingBotsSseRefresh)

        store.handleBotsSSEFrame(CoveSSEFrame(0L, "bots.changed", """{"seq":7}"""))
        assertEquals(7L, store.lastBotsEventSeq)

        // Host restart resets seq on bots.ready so subsequent events are not dropped.
        store.handleBotsSSEFrame(CoveSSEFrame(1L, "bots.ready", """{"seq":1}"""))
        assertEquals(1L, store.lastBotsEventSeq)
    }
}
