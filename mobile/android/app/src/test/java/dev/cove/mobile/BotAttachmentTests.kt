package dev.cove.mobile

import dev.cove.mobile.data.CoveBackendClient
import dev.cove.mobile.data.CoveBiometricAuthenticator
import dev.cove.mobile.data.CoveRemoteException
import dev.cove.mobile.data.LiveCoveServeClient
import dev.cove.mobile.data.WorkspaceSnapshot
import dev.cove.mobile.data.downloadBotAttachment
import dev.cove.mobile.data.fetchBotAttachmentImage
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.AgentQuestionAnswer
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.ApprovalDecision
import dev.cove.mobile.model.BotAttachment
import dev.cove.mobile.model.BotChat
import dev.cove.mobile.model.BotGroup
import dev.cove.mobile.model.BotLaneKey
import dev.cove.mobile.model.BotMessage
import dev.cove.mobile.model.BotModel
import dev.cove.mobile.model.BotWorker
import dev.cove.mobile.model.BotsSnapshot
import dev.cove.mobile.model.ComposerChip
import dev.cove.mobile.model.DiffFile
import dev.cove.mobile.model.HostDirListing
import dev.cove.mobile.model.HostProfile
import dev.cove.mobile.model.HostRepo
import dev.cove.mobile.model.NewTaskDraft
import dev.cove.mobile.model.PairedHostCredentials
import dev.cove.mobile.model.PermissionMode
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.addBotChatAttachment
import dev.cove.mobile.store.addBotGroupAttachment
import dev.cove.mobile.store.addBotWorkerAttachment
import dev.cove.mobile.store.refreshBotsSnapshot
import dev.cove.mobile.store.sendBotChatMessage
import dev.cove.mobile.store.sendBotGroupMessage
import dev.cove.mobile.store.sendBotWorkerMessage
import dev.cove.mobile.store.setBotChatDraft
import dev.cove.mobile.store.setBotGroupDraft
import dev.cove.mobile.store.setBotWorkerDraft
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.io.IOException

private fun botAttachLocalesDir(): File =
    listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }

private class BotAttachBiometric : CoveBiometricAuthenticator {
    override suspend fun authenticate(title: String, subtitle: String): Boolean = true
}

private data class RecordedBotSend(
    val kind: String,
    val target: String,
    val text: String,
    val attachments: List<ComposerChip>
)

private class BotAttachBackend(
    private val capabilities: List<String>,
    var failChat: Boolean = false,
    var failGroup: Boolean = false,
    var failWorker: Boolean = false
) : CoveBackendClient {
    val sends = mutableListOf<RecordedBotSend>()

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

    override suspend fun fetchBotsSnapshot(): BotsSnapshot = BotsSnapshot(
        bots = listOf(
            BotModel(
                id = "bot-1",
                name = "Alpha Bot",
                slug = "alpha-bot",
                chats = listOf(
                    BotChat(
                        id = "chat-1",
                        title = "Home",
                        messages = listOf(BotMessage(id = "m-assistant", kind = "assistant", text = "Ready"))
                    )
                ),
                workers = listOf(
                    BotWorker(
                        id = "wk-1",
                        botId = "bot-1",
                        chatId = "chat-1",
                        repoName = "repo",
                        branch = "bot/task",
                        title = "Synthetic task",
                        status = "running",
                        messages = listOf(BotMessage(id = "w-assistant", kind = "assistant", text = "Working"))
                    )
                )
            )
        ),
        groups = listOf(BotGroup("grp-1", "Synthetic Crew", listOf("bot-1")))
    )

    override suspend fun sendBotChatMessageWithAttachments(
        botId: String,
        chatId: String,
        text: String,
        attachments: List<ComposerChip>
    ) {
        if (failChat) throw CoveRemoteException.HttpError(500, "chat failed")
        sends += RecordedBotSend("chat", "$botId:$chatId", text, attachments)
    }

    override suspend fun sendBotWorkerMessageWithAttachments(
        botId: String,
        workerId: String,
        text: String,
        attachments: List<ComposerChip>
    ) {
        if (failWorker) throw CoveRemoteException.HttpError(500, "worker failed")
        sends += RecordedBotSend("worker", "$botId:$workerId", text, attachments)
    }

    override suspend fun sendBotGroupMessageWithAttachments(
        groupId: String,
        text: String,
        attachments: List<ComposerChip>
    ) {
        if (failGroup) throw CoveRemoteException.HttpError(500, "group failed")
        sends += RecordedBotSend("group", groupId, text, attachments)
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class BotAttachmentTests {
    private fun botStore(backend: CoveBackendClient): CoveStore {
        val dir = botAttachLocalesDir()
        return CoveStore(
            client = backend,
            authenticator = BotAttachBiometric(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher())
        )
    }

    @Test
    fun snapshotDecodesBotAttachmentMetaForChatsWorkersAndGroups() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {
                      "bots": [{
                        "id": "b1", "name": "Whale", "slug": "whale",
                        "chats": [{
                          "id": "c1", "title": "Home",
                          "messages": [{
                            "id": "m1", "kind": "user", "text": "See attached",
                            "attachment_meta": [
                              {"index": 0, "name": "photo.png", "size": 2048, "mime_type": "image/png", "is_image": true, "url": "/api/v1/bots/b1/chats/c1/messages/m1/attachments/0"},
                              {"index": 1, "name": "report.pdf", "size": 4096, "mime_type": "application/pdf", "url": "/api/v1/bots/b1/chats/c1/messages/m1/attachments/1"}
                            ]
                          }, {
                            "id": "m2", "kind": "assistant", "text": "Done [report.csv](report.csv)",
                            "attachment_meta": [
                              {"index": 0, "name": "report.csv", "size": 100, "mime_type": "text/csv; charset=utf-8", "url": "/api/v1/bots/b1/chats/c1/messages/m2/attachments/0"}
                            ]
                          }]
                        }],
                        "workers": [{
                          "id": "wk1", "bot_id": "b1", "chat_id": "c1", "repo_name": "cove", "branch": "bot/w", "title": "Task",
                          "messages": [{
                            "id": "wm1", "kind": "assistant", "text": "Worker output",
                            "attachment_meta": [{"index": 0, "name": "build.log", "size": 512, "mime_type": "text/plain", "url": "/api/v1/bots/b1/workers/wk1/messages/wm1/attachments/0"}]
                          }]
                        }]
                      }],
                      "groups": [{
                        "id": "g1", "name": "Crew", "member_bot_ids": ["b1"],
                        "messages": [{
                          "id": "gm1", "kind": "user", "text": "Group file",
                          "attachment_meta": [{"index": 0, "name": "spec.md", "size": 256, "mime_type": "text/markdown", "url": "/api/v1/bots/groups/g1/messages/gm1/attachments/0"}]
                        }]
                      }]
                    }
                    """.trimIndent()
                )
            )

            val snapshot = client.fetchBotsSnapshot()
            val chatUser = snapshot.bots.single().chats.single().messages[0]
            assertEquals(2, chatUser.attachmentMeta.size)
            assertEquals(
                BotAttachment(
                    index = 0,
                    name = "photo.png",
                    size = 2048,
                    mimeType = "image/png",
                    isImage = true,
                    url = "/api/v1/bots/b1/chats/c1/messages/m1/attachments/0"
                ),
                chatUser.attachmentMeta[0]
            )
            assertEquals(listOf("photo.png"), chatUser.imageAttachments.map { it.name })
            assertEquals(listOf("report.pdf"), chatUser.fileAttachments.map { it.name })
            val pdf = chatUser.attachmentMeta[1]
            assertTrue(pdf.isPdf)
            assertEquals("2.0 KB", pdf.formattedSize())
            val chatFile = pdf.asChatFile()
            assertEquals("report.pdf", chatFile.name)
            assertEquals(4096L, chatFile.size ?: -1L)
            assertEquals("application/pdf", chatFile.mimeType ?: "")
            assertTrue(chatFile.attached)

            val deliverable = snapshot.bots.single().chats.single().messages[1].attachmentMeta.single()
            assertFalse(deliverable.isImage)
            assertEquals("report.csv", deliverable.name)
            assertEquals("csv", deliverable.asChatFile().fileExtension)

            val workerAttachment = snapshot.bots.single().workers.single().messages.single().attachmentMeta.single()
            assertEquals("build.log", workerAttachment.name)
            assertEquals("/api/v1/bots/b1/workers/wk1/messages/wm1/attachments/0", workerAttachment.url)

            val groupAttachment = snapshot.groups.single().messages.single().attachmentMeta.single()
            assertEquals("spec.md", groupAttachment.name)
            assertEquals("/api/v1/bots/groups/g1/messages/gm1/attachments/0", groupAttachment.url)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun liveClientUploadsMultipartAttachmentsForChatWorkerAndGroup() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            repeat(3) { server.enqueue(MockResponse().setResponseCode(202).setBody("""{"ok":true}""")) }
            val chip = ComposerChip(
                label = "notes.txt",
                kind = ComposerChip.Kind.FILE,
                attachmentData = "hello-attachment".toByteArray(Charsets.UTF_8)
            )

            client.sendBotChatMessageWithAttachments("bot-1", "chat-1", "Hello chat", listOf(chip))
            val chatReq = server.takeRequest()
            assertEquals("POST", chatReq.method)
            assertEquals("/api/v1/bots/bot-1/chats/chat-1/messages/attachments", chatReq.path)
            assertEquals("Bearer tok", chatReq.getHeader("Authorization"))
            assertTrue(chatReq.getHeader("Content-Type").orEmpty().startsWith("multipart/form-data"))
            val chatBody = chatReq.body.readUtf8()
            assertTrue(chatBody.contains("name=\"metadata\""))
            assertTrue(chatBody.contains("{\"text\":\"Hello chat\"}"))
            assertTrue(chatBody.contains("name=\"file\"; filename=\"notes.txt\""))
            assertTrue(chatBody.contains("hello-attachment"))

            client.sendBotWorkerMessageWithAttachments("bot-1", "wk-1", "Hello worker", listOf(chip))
            val workerReq = server.takeRequest()
            assertEquals("POST", workerReq.method)
            assertEquals("/api/v1/bots/bot-1/workers/wk-1/messages/attachments", workerReq.path)
            val workerBody = workerReq.body.readUtf8()
            assertTrue(workerBody.contains("{\"text\":\"Hello worker\"}"))
            assertTrue(workerBody.contains("filename=\"notes.txt\""))

            client.sendBotGroupMessageWithAttachments("grp-1", "Hello group", listOf(chip))
            val groupReq = server.takeRequest()
            assertEquals("POST", groupReq.method)
            assertEquals("/api/v1/bots/groups/grp-1/messages/attachments", groupReq.path)
            val groupBody = groupReq.body.readUtf8()
            assertTrue(groupBody.contains("{\"text\":\"Hello group\"}"))
            assertTrue(groupBody.contains("hello-attachment"))

            // No uploads falls back to the plain JSON message endpoint.
            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"ok":true}"""))
            client.sendBotGroupMessageWithAttachments("grp-1", "plain", emptyList())
            val plainReq = server.takeRequest()
            assertEquals("POST", plainReq.method)
            assertEquals("/api/v1/bots/groups/grp-1/messages", plainReq.path)
            val plainBody = Json.parseToJsonElement(plainReq.body.readUtf8()).jsonObject
            assertEquals("plain", plainBody["text"]?.jsonPrimitive?.content)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun liveClientFetchesBotAttachmentImageAndDownloadsFilesWithAuth() = runTest {
        val server = MockWebServer()
        server.start()
        val cacheDir = File(System.getProperty("java.io.tmpdir"), "cove-bot-attach-test-${System.nanoTime()}").apply { mkdirs() }
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok-img", "dev-1", "Mock")
            )
            val imagePayload = "PNGDATA"
            server.enqueue(
                MockResponse()
                    .setResponseCode(200)
                    .addHeader("Content-Type", "image/png")
                    .setBody(imagePayload)
            )
            val url = "/api/v1/bots/bot-1/chats/chat-1/messages/m1/attachments/0"
            val fetched = client.fetchBotAttachmentImage(url, maxDimension = 320)
            assertTrue(imagePayload.toByteArray(Charsets.UTF_8).contentEquals(fetched))
            val imageReq = server.takeRequest()
            assertEquals("GET", imageReq.method)
            assertEquals("$url?w=320", imageReq.path)
            assertEquals("Bearer tok-img", imageReq.getHeader("Authorization"))

            val invalid = runCatching { client.fetchBotAttachmentImage("http://evil.example/api/v1/bots/x") }.exceptionOrNull()
            assertTrue(invalid is IOException)

            server.enqueue(
                MockResponse()
                    .setResponseCode(200)
                    .addHeader("Content-Type", "application/pdf")
                    .setBody("PDFDATA")
            )
            val pdf = BotAttachment(
                index = 1,
                name = "report.pdf",
                size = 7L,
                mimeType = "application/pdf",
                url = "/api/v1/bots/bot-1/chats/chat-1/messages/m1/attachments/1"
            )
            val first = client.downloadBotAttachment(pdf, cacheDir)
            assertEquals("PDFDATA", first.readText(Charsets.UTF_8))
            val dlReq = server.takeRequest()
            assertEquals("GET", dlReq.method)
            assertEquals("${pdf.url}?download=1", dlReq.path)
            assertEquals("Bearer tok-img", dlReq.getHeader("Authorization"))

            // Second call reuses the cached file without touching the network.
            val second = client.downloadBotAttachment(pdf, cacheDir)
            assertEquals(first.absolutePath, second.absolutePath)
            assertEquals("PDFDATA", second.readText(Charsets.UTF_8))
        } finally {
            server.shutdown()
            cacheDir.deleteRecursively()
        }
    }

    @Test
    fun botAttachmentsAreGatedOnCapabilityAndSendThroughEachLane() = runTest {
        val without = BotAttachBackend(capabilities = listOf("bots"))
        val gatedStore = botStore(without)
        gatedStore.refreshSnapshot(silent = true)
        gatedStore.refreshBotsSnapshot(silent = true)
        assertFalse(gatedStore.state.value.supportsBotAttachments)
        gatedStore.addBotChatAttachment("bot-1", "chat-1", "a.png", byteArrayOf(1), true)
        gatedStore.addBotGroupAttachment("grp-1", "b.pdf", byteArrayOf(2), false)
        gatedStore.addBotWorkerAttachment("bot-1", "wk-1", "c.txt", byteArrayOf(3), false)
        assertTrue(gatedStore.state.value.botChatAttachments.isEmpty())
        assertTrue(gatedStore.state.value.botGroupAttachments.isEmpty())
        assertTrue(gatedStore.state.value.botWorkerAttachments.isEmpty())

        // Even if a chip is present, sending refuses when the host lacks bot_attachments.
        gatedStore._state.update {
            it.copy(
                botChatAttachments = mapOf(
                    BotLaneKey("bot-1", "chat-1") to listOf(
                        ComposerChip(label = "a.png", kind = ComposerChip.Kind.IMAGE, attachmentData = byteArrayOf(1))
                    )
                )
            )
        }
        gatedStore.sendBotChatMessage("bot-1", "chat-1", "hello")
        assertTrue(without.sends.isEmpty())
        assertEquals(gatedStore.l10n.t("bots.attachmentsUnsupported"), gatedStore.state.value.toast?.title)
        assertEquals(1, gatedStore.state.value.botChatAttachments.size)

        val backend = BotAttachBackend(capabilities = listOf("bots", "bot_attachments"))
        val store = botStore(backend)
        store.refreshSnapshot(silent = true)
        store.refreshBotsSnapshot(silent = true)
        assertTrue(store.state.value.supportsBotAttachments)

        store.addBotChatAttachment("bot-1", "chat-1", "photo.png", byteArrayOf(1, 2), true)
        store.addBotGroupAttachment("grp-1", "spec.pdf", byteArrayOf(3), false)
        store.addBotWorkerAttachment("bot-1", "wk-1", "notes.txt", byteArrayOf(4), false)
        assertEquals(listOf("photo.png"), store.state.value.botChatAttachments[BotLaneKey("bot-1", "chat-1")].orEmpty().map { it.label })
        assertEquals(listOf("spec.pdf"), store.state.value.botGroupAttachments["grp-1"].orEmpty().map { it.label })
        assertEquals(listOf("notes.txt"), store.state.value.botWorkerAttachments[BotLaneKey("bot-1", "wk-1")].orEmpty().map { it.label })

        store.setBotChatDraft("bot-1", "chat-1", "describe this")
        store.sendBotChatMessage("bot-1", "chat-1", "describe this")
        val chatSend = backend.sends.last()
        assertEquals("chat", chatSend.kind)
        assertEquals("bot-1:chat-1", chatSend.target)
        assertEquals("describe this", chatSend.text)
        assertEquals(listOf("photo.png"), chatSend.attachments.map { it.label })
        assertTrue(store.state.value.botChatAttachments.isEmpty())
        assertTrue(store.state.value.sendingBotAttachmentKeys.isEmpty())

        store.setBotGroupDraft("grp-1", "review")
        store.sendBotGroupMessage("grp-1", "review")
        val groupSend = backend.sends.last()
        assertEquals("group", groupSend.kind)
        assertEquals("grp-1", groupSend.target)
        assertEquals(listOf("spec.pdf"), groupSend.attachments.map { it.label })
        assertTrue(store.state.value.botGroupAttachments.isEmpty())

        store.setBotWorkerDraft("bot-1", "wk-1", "fix")
        store.sendBotWorkerMessage("bot-1", "wk-1", "fix")
        val workerSend = backend.sends.last()
        assertEquals("worker", workerSend.kind)
        assertEquals("bot-1:wk-1", workerSend.target)
        assertEquals(listOf("notes.txt"), workerSend.attachments.map { it.label })
        assertTrue(store.state.value.botWorkerAttachments.isEmpty())
    }

    @Test
    fun failedBotAttachmentSendRestoresDraftAndAttachments() = runTest {
        val backend = BotAttachBackend(capabilities = listOf("bots", "bot_attachments"))
        val store = botStore(backend)
        store.refreshSnapshot(silent = true)
        store.refreshBotsSnapshot(silent = true)
        backend.failChat = true
        backend.failGroup = true
        backend.failWorker = true

        val beforeMessages = store.state.value.bot("bot-1")!!.chats.single().messages.size
        store.addBotChatAttachment("bot-1", "chat-1", "photo.png", byteArrayOf(9, 8), true)
        val chatChipId = store.state.value.botChatAttachments[BotLaneKey("bot-1", "chat-1")]!!.single().id
        store.sendBotChatMessage("bot-1", "chat-1", "retry me")
        assertEquals("retry me", store.state.value.botChatDraft("bot-1", "chat-1"))
        val restoredChat = store.state.value.botChatAttachments[BotLaneKey("bot-1", "chat-1")].orEmpty()
        assertEquals(1, restoredChat.size)
        assertEquals(chatChipId, restoredChat.single().id)
        assertTrue(restoredChat.single().attachmentData!!.contentEquals(byteArrayOf(9, 8)))
        assertEquals(beforeMessages, store.state.value.bot("bot-1")!!.chats.single().messages.size)
        assertEquals(store.l10n.t("bots.toastActionFail"), store.state.value.toast?.title)
        assertTrue(store.state.value.sendingBotAttachmentKeys.isEmpty())

        store.addBotGroupAttachment("grp-1", "spec.pdf", byteArrayOf(7), false)
        val groupChipId = store.state.value.botGroupAttachments["grp-1"]!!.single().id
        store.sendBotGroupMessage("grp-1", "group retry")
        assertEquals("group retry", store.state.value.botGroupDraft("grp-1"))
        assertEquals(groupChipId, store.state.value.botGroupAttachments["grp-1"]?.single()?.id)

        store.addBotWorkerAttachment("bot-1", "wk-1", "notes.txt", byteArrayOf(6), false)
        val workerChipId = store.state.value.botWorkerAttachments[BotLaneKey("bot-1", "wk-1")]!!.single().id
        store.sendBotWorkerMessage("bot-1", "wk-1", "worker retry")
        assertEquals("worker retry", store.state.value.botWorkerDraft("bot-1", "wk-1"))
        assertEquals(workerChipId, store.state.value.botWorkerAttachments[BotLaneKey("bot-1", "wk-1")]?.single()?.id)
        assertTrue(backend.sends.isEmpty())
    }
}
