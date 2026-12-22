package dev.cove.mobile

import dev.cove.mobile.data.CoveBackendClient
import dev.cove.mobile.data.CoveBiometricAuthenticator
import dev.cove.mobile.data.CoveRemoteException
import dev.cove.mobile.data.LiveCoveServeClient
import dev.cove.mobile.data.WorkspaceSnapshot
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.AgentProvider
import dev.cove.mobile.model.AgentQuestionAnswer
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.AppLanguage
import dev.cove.mobile.model.ApprovalDecision
import dev.cove.mobile.model.BotsSnapshot
import dev.cove.mobile.model.ComposerChip
import dev.cove.mobile.model.DiffFile
import dev.cove.mobile.model.HostDirListing
import dev.cove.mobile.model.HostFileContent
import dev.cove.mobile.model.HostFileEntry
import dev.cove.mobile.model.HostProfile
import dev.cove.mobile.model.HostRepo
import dev.cove.mobile.model.NewTaskDraft
import dev.cove.mobile.model.PairedHostCredentials
import dev.cove.mobile.model.PermissionMode
import dev.cove.mobile.model.ReviewNote
import dev.cove.mobile.model.ReviewNoteAnchor
import dev.cove.mobile.model.ThreadStatus
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.deleteReviewNote
import dev.cove.mobile.store.loadThreadFiles
import dev.cove.mobile.store.openThreadFile
import dev.cove.mobile.store.saveThreadFile
import dev.cove.mobile.store.setThreadFileDraft
import dev.cove.mobile.store.upsertReviewNote
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.int
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

private fun filesLocalesDir(): File =
    listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }

private class FilesBiometric : CoveBiometricAuthenticator {
    override suspend fun authenticate(title: String, subtitle: String): Boolean = true
}

private data class RecordedWrite(val path: String, val content: String, val force: Boolean)

private class FilesFakeBackend : CoveBackendClient {
    var thread = AgentThread(
        id = "t1",
        title = "Files thread",
        snippet = "Ready",
        repoName = "repo",
        branch = "feat/files",
        baseBranch = "main",
        provider = AgentProvider.CLAUDE,
        model = "Claude Code",
        status = ThreadStatus.READY,
        timeLabel = "now",
        added = 0,
        deleted = 0,
        reviewNotes = listOf(
            ReviewNote(
                id = "rn-1",
                anchor = ReviewNoteAnchor(path = "src/a.kt", start = 1, end = 1),
                text = "Initial note"
            )
        )
    )
    val fileLists = mutableMapOf<String, List<HostFileEntry>>()
    val fileContents = mutableMapOf<String, HostFileContent>()
    var listError: Exception? = null
    var readError: Exception? = null
    var writeError: Exception? = null
    var failControlConflictOnce = false
    val listedPaths = mutableListOf<String>()
    val readPaths = mutableListOf<String>()
    val writes = mutableListOf<RecordedWrite>()
    val upsertedNotes = mutableListOf<ReviewNote>()
    val deletedNoteIds = mutableListOf<String>()
    private var noteCounter = 0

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
            capabilities = listOf("files", "review_notes", "pr", "service_tier")
        ),
        repos = emptyList(),
        agents = emptyList(),
        threads = listOf(thread),
        approvals = emptyList()
    )

    override suspend fun fetchThread(id: String): AgentThread = thread
    override suspend fun fetchBotsSnapshot(): BotsSnapshot = BotsSnapshot()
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

    override suspend fun listThreadFiles(threadID: String, path: String): List<HostFileEntry> {
        listedPaths += path
        listError?.let { throw it }
        return fileLists[path].orEmpty()
    }

    override suspend fun readThreadFile(threadID: String, path: String): HostFileContent {
        readPaths += path
        readError?.let { throw it }
        return fileContents[path] ?: HostFileContent(path = path, content = "content of $path", size = 15)
    }

    override suspend fun writeThreadFile(threadID: String, path: String, content: String, force: Boolean) {
        writes += RecordedWrite(path, content, force)
        if (failControlConflictOnce && !force) {
            failControlConflictOnce = false
            throw CoveRemoteException.ControlConflict("Pixel 9", "thread is currently controlled by Pixel 9")
        }
        writeError?.let { throw it }
    }

    override suspend fun upsertReviewNote(threadID: String, note: ReviewNote): List<ReviewNote> {
        upsertedNotes += note
        val saved = if (note.id.isBlank()) note.copy(id = "rn-new-${++noteCounter}") else note
        val existing = thread.reviewNotes.toMutableList()
        val idx = existing.indexOfFirst { it.id == saved.id }
        if (idx >= 0) existing[idx] = saved else existing.add(saved)
        thread = thread.copy(reviewNotes = existing)
        return existing.toList()
    }

    override suspend fun deleteReviewNote(threadID: String, noteID: String): List<ReviewNote> {
        deletedNoteIds += noteID
        thread = thread.copy(reviewNotes = thread.reviewNotes.filterNot { it.id == noteID })
        return thread.reviewNotes
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class ThreadFilesNotesTests {
    private fun filesStore(backend: CoveBackendClient): CoveStore {
        val dir = filesLocalesDir()
        return CoveStore(
            client = backend,
            authenticator = FilesBiometric(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher())
        )
    }

    private fun JsonObject.string(name: String): String? = this[name]?.jsonPrimitive?.content

    @Test
    fun liveClientThreadFileEndpointsDecodeFlagsAndEncodeControlHeaders() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {"entries":[
                      {"name":"src","path":"src","is_dir":true},
                      {"name":"README.md","path":"src dir/README.md","is_dir":false,"size":2048}
                    ]}
                    """.trimIndent()
                )
            )
            val entries = client.listThreadFiles("t1", "src dir")
            val listReq = server.takeRequest()
            assertEquals("GET", listReq.method)
            assertEquals("/api/v1/threads/t1/files", listReq.requestUrl?.encodedPath)
            assertEquals("src dir", listReq.requestUrl?.queryParameter("path"))
            assertEquals("Bearer tok", listReq.getHeader("Authorization"))
            assertEquals(
                listOf(
                    HostFileEntry("src", "src", isDir = true, size = 0),
                    HostFileEntry("README.md", "src dir/README.md", isDir = false, size = 2048)
                ),
                entries
            )

            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {"path":"src/Main.kt","content":"fun main() {}","size":13,"binary":false,"truncated":false,"read_only":false}
                    """.trimIndent()
                )
            )
            val content = client.readThreadFile("t1", "src/Main.kt")
            val readReq = server.takeRequest()
            assertEquals("GET", readReq.method)
            assertEquals("/api/v1/threads/t1/file", readReq.requestUrl?.encodedPath)
            assertEquals("src/Main.kt", readReq.requestUrl?.queryParameter("path"))
            assertEquals(
                HostFileContent(
                    path = "src/Main.kt",
                    content = "fun main() {}",
                    size = 13,
                    binary = false,
                    truncated = false,
                    readOnly = false
                ),
                content
            )
            assertTrue(content.isEditable)

            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """{"path":"blob.bin","content":"","size":99,"binary":true,"truncated":true,"read_only":true}"""
                )
            )
            val binary = client.readThreadFile("t1", "blob.bin")
            server.takeRequest()
            assertTrue(binary.binary)
            assertTrue(binary.truncated)
            assertTrue(binary.readOnly)
            assertFalse(binary.isEditable)

            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"ok":true}"""))
            client.writeThreadFile("t1", "src/Main.kt", "fun main() = 1")
            var writeReq = server.takeRequest()
            assertEquals("PUT", writeReq.method)
            assertEquals("/api/v1/threads/t1/file", writeReq.path)
            assertEquals("soft", writeReq.getHeader("X-Cove-Control-Mode"))
            assertNull(writeReq.getHeader("X-Cove-Force-Control"))
            var writeBody = Json.parseToJsonElement(writeReq.body.readUtf8()).jsonObject
            assertEquals("src/Main.kt", writeBody.string("path"))
            assertEquals("fun main() = 1", writeBody.string("content"))

            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"ok":true}"""))
            client.writeThreadFile("t1", "src/Main.kt", "forced", force = true)
            writeReq = server.takeRequest()
            assertEquals("soft", writeReq.getHeader("X-Cove-Control-Mode"))
            assertEquals("1", writeReq.getHeader("X-Cove-Force-Control"))

            server.enqueue(
                MockResponse().setResponseCode(409).setBody(
                    """
                    {"error":"thread is currently controlled by Pixel 9","code":"control_conflict","controller":{"thread_id":"t1","device_id":"dev-2","device_name":"Pixel 9"}}
                    """.trimIndent()
                )
            )
            val conflict = runCatching { client.writeThreadFile("t1", "src/Main.kt", "x") }.exceptionOrNull()
            assertTrue(conflict is CoveRemoteException.ControlConflict)
            assertEquals("Pixel 9", (conflict as CoveRemoteException.ControlConflict).controllerName)
            server.takeRequest()

            // Review notes upsert and delete use the same soft-control headers and return the note list.
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {"notes":[{"id":"rn-1","anchor":{"path":"src/Main.kt","old":false,"start":4,"end":6,"offset":11,"context":["a","b"],"digest":"d1"},"text":"Rename this","resolved":true}]}
                    """.trimIndent()
                )
            )
            val notes = client.upsertReviewNote(
                "t1",
                ReviewNote(
                    id = "",
                    anchor = ReviewNoteAnchor(path = "src/Main.kt", start = 4, end = 6, offset = 11),
                    text = "Rename this",
                    resolved = true
                )
            )
            val upsertReq = server.takeRequest()
            assertEquals("POST", upsertReq.method)
            assertEquals("/api/v1/threads/t1/review-notes", upsertReq.path)
            assertEquals("soft", upsertReq.getHeader("X-Cove-Control-Mode"))
            val noteBody = Json.parseToJsonElement(upsertReq.body.readUtf8()).jsonObject
            assertEquals("", noteBody.string("id"))
            assertEquals("Rename this", noteBody.string("text"))
            assertTrue(noteBody["resolved"]?.jsonPrimitive?.boolean == true)
            val anchorBody = noteBody["anchor"]!!.jsonObject
            assertEquals("src/Main.kt", anchorBody.string("path"))
            assertEquals(4, anchorBody["start"]?.jsonPrimitive?.int ?: -1)
            assertEquals(6, anchorBody["end"]?.jsonPrimitive?.int ?: -1)
            assertEquals(11, anchorBody["offset"]?.jsonPrimitive?.int ?: -1)
            assertEquals(0, anchorBody["context"]?.jsonArray?.size ?: -1)
            assertEquals(
                listOf(
                    ReviewNote(
                        id = "rn-1",
                        anchor = ReviewNoteAnchor(
                            path = "src/Main.kt",
                            old = false,
                            start = 4,
                            end = 6,
                            offset = 11,
                            context = listOf("a", "b"),
                            digest = "d1"
                        ),
                        text = "Rename this",
                        resolved = true
                    )
                ),
                notes
            )

            server.enqueue(
                MockResponse().setResponseCode(200).setBody("""{"notes":[]}""")
            )
            val afterDelete = client.deleteReviewNote("t1", "rn 1")
            val deleteReq = server.takeRequest()
            assertEquals("DELETE", deleteReq.method)
            assertEquals("/api/v1/threads/t1/review-notes/rn%201", deleteReq.path)
            assertEquals("soft", deleteReq.getHeader("X-Cove-Control-Mode"))
            assertTrue(afterDelete.isEmpty())
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun liveClientDecodesThreadReviewNotes() = runTest {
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
                      "id": "t1",
                      "title": "Notes",
                      "provider": "claude",
                      "status": "ready",
                      "review_notes": [{
                        "id": "rn-1",
                        "anchor": {
                          "path": "src/a.kt", "old": true, "start": 3, "end": 5,
                          "offset": 12, "context": ["a", "b"], "digest": "abc"
                        },
                        "text": "Check this",
                        "resolved": true
                      }]
                    }
                    """.trimIndent()
                )
            )
            val thread = client.fetchThread("t1")
            assertEquals(
                listOf(
                    ReviewNote(
                        id = "rn-1",
                        anchor = ReviewNoteAnchor(
                            path = "src/a.kt",
                            old = true,
                            start = 3,
                            end = 5,
                            offset = 12,
                            context = listOf("a", "b"),
                            digest = "abc"
                        ),
                        text = "Check this",
                        resolved = true
                    )
                ),
                thread.reviewNotes
            )
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun storeBrowsesEditsSavesAndHandlesReadOnlyAndControlConflicts() = runTest {
        val backend = FilesFakeBackend().apply {
            fileLists[""] = listOf(
                HostFileEntry("src", "src", isDir = true),
                HostFileEntry("README.md", "README.md", isDir = false, size = 12)
            )
            fileLists["src"] = listOf(
                HostFileEntry("Main.kt", "src/Main.kt", isDir = false, size = 120),
                HostFileEntry("blob.bin", "src/blob.bin", isDir = false, size = 99)
            )
            fileContents["src/Main.kt"] = HostFileContent(
                path = "src/Main.kt",
                content = "fun main() {}\n",
                size = 14,
                binary = false,
                truncated = false,
                readOnly = false
            )
            fileContents["src/blob.bin"] = HostFileContent(
                path = "src/blob.bin",
                content = "",
                size = 99,
                binary = true,
                truncated = false,
                readOnly = true
            )
            fileContents["big.log"] = HostFileContent(
                path = "big.log",
                content = "partial",
                size = 900000,
                binary = false,
                truncated = true,
                readOnly = true
            )
        }
        val store = filesStore(backend)
        store.setLanguage(AppLanguage.EN)
        store.refreshSnapshot(silent = true)
        assertTrue(store.state.value.supportsFiles)
        assertTrue(store.state.value.supportsReviewNotes)

        store.loadThreadFiles("t1", "")
        var listing = store.state.value.threadFilesByThread.getValue("t1")
        assertEquals("", listing.path)
        assertEquals(listOf("src", "README.md"), listing.entries.map { it.name })
        assertFalse(listing.loading)
        assertNull(listing.error)

        store.loadThreadFiles("t1", "src")
        listing = store.state.value.threadFilesByThread.getValue("t1")
        assertEquals("src", listing.path)
        assertEquals(listOf("src/Main.kt", "src/blob.bin"), listing.entries.map { it.path })

        backend.listError = CoveRemoteException.HttpError(400, "not a directory")
        store.loadThreadFiles("t1", "missing")
        val failedList = store.state.value.threadFilesByThread.getValue("t1")
        assertFalse(failedList.loading)
        assertTrue(failedList.error.orEmpty().contains("not a directory"))
        backend.listError = null

        store.openThreadFile("t1", "src/Main.kt")
        var editor = store.state.value.threadFileEditorsByThread.getValue("t1")
        assertEquals("src/Main.kt", editor.path)
        assertEquals("fun main() {}\n", editor.draft)
        assertFalse(editor.isDirty)
        assertFalse(editor.isReadOnly)
        assertFalse(editor.saving)

        store.setThreadFileDraft("t1", "fun main() = 42\n")
        editor = store.state.value.threadFileEditorsByThread.getValue("t1")
        assertTrue(editor.isDirty)
        assertEquals("fun main() = 42\n", editor.draft)

        assertTrue(store.saveThreadFile("t1"))
        assertEquals(listOf(RecordedWrite("src/Main.kt", "fun main() = 42\n", false)), backend.writes)
        editor = store.state.value.threadFileEditorsByThread.getValue("t1")
        assertFalse(editor.isDirty)
        assertFalse(editor.saving)
        assertEquals("fun main() = 42\n", editor.original?.content)
        assertEquals(store.l10n.t("files.savedTitle"), store.state.value.toast?.title)

        // Binary and truncated files are read-only and cannot be edited or saved.
        store.openThreadFile("t1", "src/blob.bin")
        editor = store.state.value.threadFileEditorsByThread.getValue("t1")
        assertTrue(editor.isBinary)
        assertTrue(editor.isReadOnly)
        assertEquals("", editor.draft)
        store.setThreadFileDraft("t1", "should be ignored")
        assertEquals("", store.state.value.threadFileEditorsByThread.getValue("t1").draft)
        assertFalse(store.saveThreadFile("t1"))
        assertEquals(1, backend.writes.size)

        store.openThreadFile("t1", "big.log")
        editor = store.state.value.threadFileEditorsByThread.getValue("t1")
        assertTrue(editor.isTruncated)
        assertTrue(editor.isReadOnly)
        assertFalse(store.saveThreadFile("t1"))
        assertEquals(1, backend.writes.size)

        // Control conflict keeps the draft and retries with force when the user confirms.
        store.openThreadFile("t1", "src/Main.kt")
        store.setThreadFileDraft("t1", "conflicting edit")
        backend.failControlConflictOnce = true
        assertFalse(store.saveThreadFile("t1"))
        editor = store.state.value.threadFileEditorsByThread.getValue("t1")
        assertEquals("Pixel 9", editor.conflictController)
        assertTrue(editor.error.orEmpty().contains("Pixel 9"))
        assertEquals("conflicting edit", editor.draft)
        assertTrue(editor.isDirty)
        assertFalse(editor.saving)
        val lastWrite = backend.writes.last()
        assertFalse(lastWrite.force)

        assertTrue(store.saveThreadFile("t1", force = true))
        assertTrue(backend.writes.last().force)
        editor = store.state.value.threadFileEditorsByThread.getValue("t1")
        assertNull(editor.conflictController)
        assertNull(editor.error)
        assertEquals("conflicting edit", editor.original?.content)
        assertFalse(editor.isDirty)

        // A generic write failure rolls back saving state but preserves the draft.
        backend.writeError = CoveRemoteException.HttpError(400, "permission denied")
        store.setThreadFileDraft("t1", "broken save")
        assertFalse(store.saveThreadFile("t1"))
        editor = store.state.value.threadFileEditorsByThread.getValue("t1")
        assertTrue(editor.error.orEmpty().contains("permission denied"))
        assertEquals("broken save", editor.draft)
        assertTrue(editor.isDirty)
        assertEquals(store.l10n.t("files.saveFailed"), store.state.value.toast?.title)
        backend.writeError = null
    }

    @Test
    fun storeUpsertsAndDeletesReviewNotesFromThreadState() = runTest {
        val backend = FilesFakeBackend()
        val store = filesStore(backend)
        store.setLanguage(AppLanguage.EN)
        store.refreshSnapshot(silent = true)
        assertEquals(listOf("rn-1"), store.state.value.thread("t1")?.reviewNotes?.map { it.id })

        val note = ReviewNote(
            id = "",
            anchor = ReviewNoteAnchor(path = "src/a.kt", start = 7, end = 7),
            text = "Fix this branch"
        )
        assertTrue(store.upsertReviewNote("t1", note))
        assertEquals(listOf(note), backend.upsertedNotes)
        val afterUpsert = store.state.value.thread("t1")?.reviewNotes.orEmpty()
        assertEquals(2, afterUpsert.size)
        assertTrue(afterUpsert.any { it.id == "rn-new-1" && it.text == "Fix this branch" && it.anchor.start == 7 })
        assertEquals(store.l10n.t("notes.savedTitle"), store.state.value.toast?.title)

        assertTrue(store.deleteReviewNote("t1", "rn-1"))
        assertEquals(listOf("rn-1"), backend.deletedNoteIds)
        assertEquals(listOf("rn-new-1"), store.state.value.thread("t1")?.reviewNotes?.map { it.id })
        assertEquals(store.l10n.t("notes.deletedTitle"), store.state.value.toast?.title)

        val failing = object : CoveBackendClient by backend {
            override suspend fun upsertReviewNote(threadID: String, note: ReviewNote): List<ReviewNote> {
                throw CoveRemoteException.HttpError(500, "notes failed")
            }
            override suspend fun deleteReviewNote(threadID: String, noteID: String): List<ReviewNote> {
                throw CoveRemoteException.HttpError(500, "notes failed")
            }
        }
        val failingStore = filesStore(failing)
        failingStore.setLanguage(AppLanguage.EN)
        failingStore.refreshSnapshot(silent = true)
        assertFalse(failingStore.upsertReviewNote("t1", note))
        assertEquals(failingStore.l10n.t("notes.actionFailed"), failingStore.state.value.toast?.title)
        assertFalse(failingStore.deleteReviewNote("t1", "rn-1"))
        assertEquals(failingStore.l10n.t("notes.actionFailed"), failingStore.state.value.toast?.title)
    }

    @Test
    fun batch3LocaleCatalogsCoverAllNewKeysAcrossEightLocales() {
        val dir = filesLocalesDir()
        val en = CoveL10n.parseCatalog(File(dir, "cove-locale-en.json").readText(Charsets.UTF_8))
        val placeholderRegex = Regex("\\{([a-zA-Z0-9_]+)\\}")
        val required = buildSet {
            add("bots.attachmentsUnsupported")
            addAll(listOf(
                "host.savedHostsTitle", "host.currentHost", "host.connectHost", "host.removeHost",
                "host.removeHostConfirmTitle", "host.removeHostConfirmDesc", "host.addHost",
                "toast.hostSwitchedTitle", "toast.hostSwitchFailTitle", "toast.hostNotFound",
                "toast.hostRemovedTitle", "toast.hostRemoveFailTitle"
            ))
            addAll(en.keys.filter { it.startsWith("files.") || it.startsWith("notes.") || it.startsWith("terminal.") })
        }
        assertTrue(required.contains("terminal.scopeRequiredDesc"))
        assertTrue(required.contains("files.controlConflictDesc"))
        assertTrue(required.contains("notes.lineRange"))
        for (lang in AppLanguage.bundledLocales) {
            val catalog = CoveL10n.parseCatalog(
                File(dir, "cove-locale-${lang.tag}.json").readText(Charsets.UTF_8)
            )
            assertEquals("Key mismatch for ${lang.tag}", en.keys, catalog.keys)
            for (key in required) {
                assertTrue("Missing $key for ${lang.tag}", catalog.containsKey(key))
                val enValue = en.getValue(key)
                val localeValue = catalog.getValue(key)
                assertTrue("Blank $key for ${lang.tag}", localeValue.isNotBlank())
                assertEquals(
                    "Placeholder mismatch for ${lang.tag} key $key",
                    placeholderRegex.findAll(enValue).map { it.groupValues[1] }.toSet(),
                    placeholderRegex.findAll(localeValue).map { it.groupValues[1] }.toSet()
                )
            }
        }
    }
}
