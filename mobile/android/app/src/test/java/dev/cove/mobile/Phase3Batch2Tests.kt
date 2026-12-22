package dev.cove.mobile

import dev.cove.mobile.data.CoveBackendClient
import dev.cove.mobile.data.CoveBiometricAuthenticator
import dev.cove.mobile.data.CoveRemoteException
import dev.cove.mobile.data.InMemoryPrefsStore
import dev.cove.mobile.data.LiveCoveServeClient
import dev.cove.mobile.data.WorkspaceSnapshot
import dev.cove.mobile.data.formatRemoteError
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.AgentProvider
import dev.cove.mobile.model.AgentQuestionAnswer
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.AppLanguage
import dev.cove.mobile.model.ApprovalDecision
import dev.cove.mobile.model.ChatTurn
import dev.cove.mobile.model.ComposerChip
import dev.cove.mobile.model.DiffFile
import dev.cove.mobile.model.GitCommitResult
import dev.cove.mobile.model.GitPRResult
import dev.cove.mobile.model.HostAgent
import dev.cove.mobile.model.HostDirListing
import dev.cove.mobile.model.HostModelOption
import dev.cove.mobile.model.HostProfile
import dev.cove.mobile.model.HostRepo
import dev.cove.mobile.model.NewTaskDraft
import dev.cove.mobile.model.PairedHostCredentials
import dev.cove.mobile.model.PRCheck
import dev.cove.mobile.model.PRComment
import dev.cove.mobile.model.PRDetails
import dev.cove.mobile.model.PermissionMode
import dev.cove.mobile.model.ServiceTierOption
import dev.cove.mobile.model.SlashCommand
import dev.cove.mobile.model.ThreadStatus
import dev.cove.mobile.model.WorkspaceMode
import dev.cove.mobile.model.filterSlashCommands
import dev.cove.mobile.store.CoveStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

private val BATCH2_LOCALE_KEYS = listOf(
    "dir.parent", "dir.title", "dir.useCurrent", "newTask.promptOptional",
    "newTask.baseBranchLabel", "newTask.effortLabel",
    "error.controlConflict",
    "git.commitAction", "git.commitFailed", "git.commitMessageLabel", "git.commitMessagePlaceholder",
    "git.commitSubmit", "git.commitSuccess", "git.commitTitle", "git.committing",
    "git.createPR", "git.createPRFailed", "git.createPRSubmit", "git.createPRTitle", "git.creatingPR",
    "git.prBodyLabel", "git.prBodyPlaceholder", "git.prCreated", "git.prTitleLabel", "git.prTitlePlaceholder",
    "pr.actionLabel", "pr.checksCount", "pr.ciBadge", "pr.commentsCount", "pr.draft",
    "pr.logs", "pr.logsEmpty", "pr.logsFailed", "pr.logsTitle", "pr.noPRDesc", "pr.noPRTitle",
    "pr.openOnGitHub", "pr.outdated", "pr.partialHint", "pr.refresh", "pr.refreshFailed",
    "pr.rerun", "pr.rerunFailed", "pr.rerunSuccess", "pr.sheetTitle", "pr.sheetTitleNumber",
    "pr.stateFailed", "pr.statePassed", "pr.statePending", "pr.stateSkipped",
    "tier.default", "toast.serviceTierFail", "toast.serviceTierSwitched"
)

private class Phase3Biometric : CoveBiometricAuthenticator {
    override suspend fun authenticate(title: String, subtitle: String): Boolean = true
}

private fun phase3LocalesDir(): File =
    listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }

private fun phase3Thread(): AgentThread = AgentThread(
    id = "t1",
    title = "Ship batch 2",
    snippet = "Ready",
    repoName = "sample-repo",
    branch = "feat/issue-20",
    baseBranch = "main",
    provider = AgentProvider.CLAUDE,
    model = "Claude Code",
    serviceTier = "default",
    currentTier = "default",
    serviceTiers = listOf(
        ServiceTierOption("default", "Standard"),
        ServiceTierOption("fast", "Fast")
    ),
    availableCommands = listOf(
        SlashCommand("review", "Review changes", "[path]"),
        SlashCommand("compact", "Compact context", "")
    ),
    status = ThreadStatus.READY,
    timeLabel = "now",
    added = 1,
    deleted = 0
)

private class Phase3FakeBackend : CoveBackendClient {
    val threads = mutableListOf(phase3Thread())
    val sentMessages = mutableListOf<Pair<String, String>>()
    val createdDrafts = mutableListOf<NewTaskDraft>()
    val serviceTierCalls = mutableListOf<Pair<String, String>>()

    override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot = WorkspaceSnapshot(
        host = HostProfile(
            id = "h1",
            name = "Host",
            tailscaleHost = "http://192.168.1.25:8420",
            latencyMs = 10,
            isOnline = true,
            sseConnected = true,
            version = "v1",
            latencyHistory = listOf(10.0),
            capabilities = listOf("files", "pr", "review_notes", "service_tier")
        ),
        repos = listOf(HostRepo("r1", "sample-repo", "/srv/sample-repo", "main", listOf("main", "develop"))),
        agents = listOf(
            HostAgent(
                id = "claude",
                provider = AgentProvider.CLAUDE,
                name = "Claude",
                label = "Claude Code",
                enabled = true,
                installed = true,
                defaultModel = "Claude Code",
                models = listOf(
                    HostModelOption("claude-opus-4-6", "Claude Opus 4.6", "high", listOf("low", "high", "max"))
                )
            )
        ),
        threads = threads.toList(),
        approvals = emptyList()
    )

    override suspend fun fetchThread(id: String): AgentThread = threads.first { it.id == id }
    override suspend fun fetchThreadDiffs(id: String): List<DiffFile> = emptyList()
    override suspend fun listDirectory(path: String): HostDirListing = HostDirListing(path, "", false, emptyList())
    override suspend fun registerRepo(path: String): HostRepo = HostRepo("r2", "repo", path, "main", listOf("main"))
    override suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?) {}
    override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {}

    override suspend fun sendMessage(
        threadID: String,
        text: String,
        chips: List<ComposerChip>,
        mode: PermissionMode
    ): String {
        sentMessages += threadID to text
        return "sent"
    }

    override suspend fun createThread(draft: NewTaskDraft): AgentThread {
        createdDrafts += draft
        return AgentThread(
            id = "new-thread",
            title = "New task",
            snippet = "",
            repoName = draft.repoName,
            branch = "feat/new",
            baseBranch = draft.baseBranch,
            provider = draft.provider,
            model = "Model",
            effort = draft.effort,
            status = ThreadStatus.READY,
            timeLabel = "now",
            added = 0,
            deleted = 0
        )
    }

    override suspend fun updateThreadModel(
        threadID: String,
        modelID: String,
        modelLabel: String,
        effort: String
    ): AgentThread = threads.first { it.id == threadID }.copy(modelID = modelID, model = modelLabel, effort = effort)

    override suspend fun updateThreadServiceTier(threadID: String, serviceTier: String): AgentThread {
        serviceTierCalls += threadID to serviceTier
        return threads.first { it.id == threadID }.copy(serviceTier = serviceTier)
    }

    override suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean) {}
}

private fun phase3Store(client: CoveBackendClient): CoveStore {
    val dir = phase3LocalesDir()
    return CoveStore(
        client = client,
        prefs = InMemoryPrefsStore(),
        authenticator = Phase3Biometric(),
        l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
        scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher())
    )
}

private fun MockWebServer.enqueueJson(code: Int, body: String) {
    enqueue(MockResponse().setResponseCode(code).setBody(body))
}

private fun JsonObject.stringField(name: String): String? = this[name]?.jsonPrimitive?.content

@OptIn(ExperimentalCoroutinesApi::class)
class Phase3Batch2Tests {
    @Test
    fun threadDecodesPascalCaseSlashCommandsAndServiceTiers() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            server.enqueueJson(
                200,
                """
                {
                  "id": "t1",
                  "title": "Batch 2",
                  "repo_name": "sample-repo",
                  "branch": "feat/issue-20",
                  "base_branch": "main",
                  "provider": "claude",
                  "model": "Claude Code",
                  "status": "ready",
                  "service_tier": "fast",
                  "current_tier": "default",
                  "service_tiers": [
                    {"id": "default", "name": "Standard"},
                    {"id": "fast", "name": "Fast"}
                  ],
                  "available_commands": [
                    {"Name": "review", "Description": "Review changes", "InputHint": "[path]"},
                    {"Name": "/compact", "Description": "Compact context", "InputHint": ""},
                    {"Name": "", "Description": "ignored", "InputHint": ""}
                  ],
                  "pr_number": "12",
                  "pr_url": "https://github.com/o/r/pull/12"
                }
                """.trimIndent()
            )

            val thread = client.fetchThread("t1")
            val request = server.takeRequest()
            assertEquals("GET", request.method)
            assertEquals("/api/v1/threads/t1", request.path)
            assertEquals(
                listOf(
                    SlashCommand("review", "Review changes", "[path]"),
                    SlashCommand("compact", "Compact context", "")
                ),
                thread.availableCommands
            )
            assertEquals(
                listOf(ServiceTierOption("default", "Standard"), ServiceTierOption("fast", "Fast")),
                thread.serviceTiers
            )
            assertEquals("fast", thread.serviceTier)
            assertEquals("default", thread.currentTier)
            assertEquals("fast", thread.effectiveServiceTier)
            assertEquals("12", thread.prNumber)
            assertEquals("https://github.com/o/r/pull/12", thread.prUrl)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun prDetailsDecodePascalCaseChecksAndCommentsAndEndpoints() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            server.enqueueJson(
                200,
                """
                {
                  "found": true,
                  "number": "42",
                  "url": "https://github.com/o/r/pull/42",
                  "title": "Add batch 2",
                  "state": "OPEN",
                  "review_decision": "CHANGES_REQUESTED",
                  "head_ref_name": "feat/issue-20",
                  "head_ref_oid": "abcdef1234567890",
                  "is_draft": false,
                  "ci": "failed",
                  "checks": [
                    {"Name": "build", "URL": "https://github.com/o/r/actions/runs/100", "RunID": "100", "State": "failed"},
                    {"Name": "lint", "URL": "", "RunID": "", "State": "passed"}
                  ],
                  "comments": [
                    {"Path": "app/Main.kt", "Body": "Please rename", "URL": "https://github.com/o/r/pull/42#discussion_r1", "Line": 17, "Outdated": true}
                  ],
                  "partial": true
                }
                """.trimIndent()
            )
            val details = client.fetchThreadPR("t1")
            val prRequest = server.takeRequest()
            assertEquals("GET", prRequest.method)
            assertEquals("/api/v1/threads/t1/pr", prRequest.path)
            assertEquals(
                PRDetails(
                    found = true,
                    number = "42",
                    url = "https://github.com/o/r/pull/42",
                    title = "Add batch 2",
                    state = "OPEN",
                    reviewDecision = "CHANGES_REQUESTED",
                    headRefName = "feat/issue-20",
                    headRefOid = "abcdef1234567890",
                    isDraft = false,
                    ci = "failed",
                    checks = listOf(
                        PRCheck("build", "https://github.com/o/r/actions/runs/100", "100", "failed"),
                        PRCheck("lint", "", "", "passed")
                    ),
                    comments = listOf(
                        PRComment("app/Main.kt", "Please rename", "https://github.com/o/r/pull/42#discussion_r1", 17, true)
                    ),
                    partial = true
                ),
                details
            )
            assertTrue(details.checks[0].isFailed)
            assertTrue(details.checks[0].canRerun)
            assertTrue(details.checks[1].isPassed)
            assertFalse(details.checks[1].canRerun)

            server.enqueueJson(200, """{"found": false}""")
            val refreshed = client.refreshThreadPR("t1")
            val refreshRequest = server.takeRequest()
            assertEquals("POST", refreshRequest.method)
            assertEquals("/api/v1/threads/t1/pr/refresh", refreshRequest.path)
            assertFalse(refreshed.found)

            server.enqueueJson(200, """{"logs": "step failed\nline 2"}""")
            val logs = client.fetchPRRunLogs("t1", "100")
            val logsRequest = server.takeRequest()
            assertEquals("GET", logsRequest.method)
            assertEquals("/api/v1/threads/t1/pr/runs/100/logs", logsRequest.path)
            assertEquals("step failed\nline 2", logs)

            server.enqueueJson(200, """{"ok": true, "output": "rerun started"}""")
            val rerun = client.rerunPRRun("t1", "100")
            val rerunRequest = server.takeRequest()
            assertEquals("POST", rerunRequest.method)
            assertEquals("/api/v1/threads/t1/pr/runs/100/rerun", rerunRequest.path)
            assertEquals(GitCommitResult(true, "rerun started"), rerun)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun gitCommitCreatePRAndControlConflictAreHandledCleanly() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            val en = CoveL10n.fromDirectory(phase3LocalesDir(), AppLanguage.EN)

            server.enqueueJson(200, """{"ok": true, "output": "pushed to origin"}""")
            val commitResult = client.commitThreadChanges("t 1", "Fix batch 2")
            val commitRequest = server.takeRequest()
            assertEquals("POST", commitRequest.method)
            assertEquals("/api/v1/threads/t%201/git/commit", commitRequest.path)
            val commitBody = Json.parseToJsonElement(commitRequest.body.readUtf8()).jsonObject
            assertEquals("Fix batch 2", commitBody.stringField("message"))
            assertEquals("soft", commitRequest.getHeader("X-Cove-Control-Mode"))
            assertEquals(GitCommitResult(true, "pushed to origin"), commitResult)

            server.enqueueJson(201, """{"number": "77", "url": "https://github.com/o/r/pull/77"}""")
            val prResult = client.createThreadPR("t 1", "My PR", "PR body")
            val createRequest = server.takeRequest()
            assertEquals("POST", createRequest.method)
            assertEquals("/api/v1/threads/t%201/git/pr", createRequest.path)
            val createBody = Json.parseToJsonElement(createRequest.body.readUtf8()).jsonObject
            assertEquals("My PR", createBody.stringField("title"))
            assertEquals("PR body", createBody.stringField("body"))
            assertEquals("soft", createRequest.getHeader("X-Cove-Control-Mode"))
            assertEquals("77", prResult.number)
            assertEquals("https://github.com/o/r/pull/77", prResult.url)

            server.enqueueJson(
                409,
                """
                {
                  "error": "thread is currently controlled by Pixel 9",
                  "code": "control_conflict",
                  "controller": {
                    "thread_id": "t 1",
                    "device_id": "dev-other",
                    "device_name": "Pixel 9"
                  }
                }
                """.trimIndent()
            )
            val failure = runCatching { client.commitThreadChanges("t 1", "Again") }.exceptionOrNull()
            assertTrue(failure is CoveRemoteException.ControlConflict)
            val conflict = failure as CoveRemoteException.ControlConflict
            assertEquals("Pixel 9", conflict.controllerName)
            val localized = formatRemoteError(conflict, en)
            assertEquals(en.tf("error.controlConflict", mapOf("device" to "Pixel 9")), localized)
            assertTrue(localized.contains("Pixel 9"))
            assertEquals(
                "Thread busy",
                formatRemoteError(CoveRemoteException.ControlConflict("", "Thread busy"), en)
            )
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun serviceTierPushesPatchAndStoreRollsBackOnFailure() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            server.enqueueJson(
                200,
                """
                {
                  "id": "t1",
                  "status": "ready",
                  "service_tier": "fast",
                  "current_tier": "fast",
                  "service_tiers": [{"id": "fast", "name": "Fast"}]
                }
                """.trimIndent()
            )
            val updated = client.updateThreadServiceTier("t1", "fast")
            val patchRequest = server.takeRequest()
            assertEquals("PATCH", patchRequest.method)
            assertEquals("/api/v1/threads/t1", patchRequest.path)
            val patchBody = Json.parseToJsonElement(patchRequest.body.readUtf8()).jsonObject
            assertEquals("fast", patchBody.stringField("service_tier"))
            assertEquals("fast", updated.serviceTier)
            assertEquals("fast", updated.effectiveServiceTier)

            server.enqueueJson(
                200,
                """
                {
                  "id": "t1",
                  "status": "ready",
                  "service_tier": "",
                  "current_tier": "fast",
                  "service_tiers": [{"id": "fast", "name": "Fast"}]
                }
                """.trimIndent()
            )
            val cleared = client.updateThreadServiceTier("t1", "")
            val clearRequest = server.takeRequest()
            assertEquals("PATCH", clearRequest.method)
            val clearBody = Json.parseToJsonElement(clearRequest.body.readUtf8()).jsonObject
            assertEquals("", clearBody.stringField("service_tier"))
            assertEquals("", cleared.serviceTier)
            assertEquals("fast", cleared.effectiveServiceTier)
        } finally {
            server.shutdown()
        }

        val backend = Phase3FakeBackend()
        val store = phase3Store(backend)
        store.refreshSnapshot(silent = true)
        assertEquals("default", store.state.value.thread("t1")?.serviceTier)

        store.updateThreadServiceTier("t1", "fast")
        assertEquals(listOf("t1" to "fast"), backend.serviceTierCalls)
        assertEquals("fast", store.state.value.thread("t1")?.serviceTier)
        assertEquals("fast", store.state.value.thread("t1")?.effectiveServiceTier)
        assertEquals(store.l10n.t("toast.serviceTierSwitched"), store.state.value.toast?.title)
        assertEquals("Fast", store.state.value.toast?.subtitle)

        store.updateThreadServiceTier("t1", "")
        assertEquals(listOf("t1" to "fast", "t1" to ""), backend.serviceTierCalls)
        assertEquals("", store.state.value.thread("t1")?.serviceTier)
        assertEquals(store.l10n.t("toast.serviceTierSwitched"), store.state.value.toast?.title)
        assertEquals(store.l10n.t("tier.default"), store.state.value.toast?.subtitle)

        val failingBackend = object : CoveBackendClient by backend {
            override suspend fun updateThreadServiceTier(threadID: String, serviceTier: String): AgentThread {
                throw CoveRemoteException.ControlConflict("Other Phone", "busy")
            }
        }
        val failingStore = phase3Store(failingBackend)
        failingStore.refreshSnapshot(silent = true)
        failingStore.updateThreadServiceTier("t1", "fast")
        assertEquals("default", failingStore.state.value.thread("t1")?.serviceTier)
        assertEquals(failingStore.l10n.t("toast.serviceTierFail"), failingStore.state.value.toast?.title)
        assertTrue(failingStore.state.value.toast?.subtitle?.contains("Other Phone") == true)
    }

    @Test
    fun newTaskForwardsBaseBranchAndEffort() = runTest {
        assertEquals(
            "low",
            HostModelOption("m", "Model", "", listOf("low", "high")).effectiveDefaultEffort
        )
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(
                PairedHostCredentials(server.url("/").toString(), "tok", "dev-1", "Mock")
            )
            server.enqueueJson(201, """{"id": "created-1", "status": "ready"}""")
            val created = client.createThread(
                NewTaskDraft(
                    repoName = "sample-repo",
                    repoPath = "/srv/sample-repo",
                    workspaceMode = WorkspaceMode.WORKTREE,
                    baseBranch = "develop",
                    provider = AgentProvider.CODEX,
                    prompt = "",
                    model = HostModelOption("gpt-5-codex", "GPT-5 Codex", "high", listOf("low", "medium", "high")),
                    effort = "medium"
                )
            )
            assertEquals("created-1", created.id)
            val request = server.takeRequest()
            assertEquals("POST", request.method)
            assertEquals("/api/v1/threads", request.path)
            val body = Json.parseToJsonElement(request.body.readUtf8()).jsonObject
            assertEquals("develop", body.stringField("base_branch"))
            assertEquals("medium", body.stringField("effort"))
            assertEquals("gpt-5-codex", body.stringField("model_id"))
            assertEquals("GPT-5 Codex", body.stringField("model_label"))
            assertEquals("codex", body.stringField("provider"))

            server.enqueueJson(201, """{"id": "created-2", "status": "ready"}""")
            client.createThread(
                NewTaskDraft(
                    repoName = "sample-repo",
                    repoPath = "/srv/sample-repo",
                    baseBranch = "release",
                    provider = AgentProvider.CLAUDE,
                    model = HostModelOption("claude-opus-4-6", "Claude Opus 4.6", "high", listOf("low", "high")),
                    effort = ""
                )
            )
            val secondRequest = server.takeRequest()
            val secondBody = Json.parseToJsonElement(secondRequest.body.readUtf8()).jsonObject
            assertEquals("release", secondBody.stringField("base_branch"))
            assertEquals("high", secondBody.stringField("effort"))
        } finally {
            server.shutdown()
        }

        val backend = Phase3FakeBackend()
        val store = phase3Store(backend)
        store.refreshSnapshot(silent = true)
        val draft = store.newTaskDraft().copy(
            baseBranch = "develop",
            model = HostModelOption("claude-opus-4-6", "Claude Opus 4.6", "high", listOf("low", "high")),
            effort = "low"
        )
        store.createNewTask(draft)
        val forwarded = backend.createdDrafts.single()
        assertEquals("develop", forwarded.baseBranch)
        assertEquals("low", forwarded.effort)
        assertEquals("claude-opus-4-6", forwarded.model?.id)
        assertEquals("new-thread", store.state.value.activeThreadId)
    }

    @Test
    fun slashCommandsFilterAndSubmitAsPlainMessage() = runTest {
        val commands = listOf(
            SlashCommand("review", "Review changes", "[path]"),
            SlashCommand("compact", "Compact context", ""),
            SlashCommand("fix", "Fix failing tests", "")
        )
        assertEquals(commands, filterSlashCommands(commands, "/"))
        assertEquals(listOf(commands[0]), filterSlashCommands(commands, "/RE"))
        assertEquals(listOf(commands[0]), filterSlashCommands(commands, "/changes"))
        assertTrue(filterSlashCommands(commands, "/review src").isEmpty())
        assertTrue(filterSlashCommands(commands, "/unknown").isEmpty())
        assertTrue(filterSlashCommands(commands, "review").isEmpty())
        assertTrue(filterSlashCommands(emptyList(), "/").isEmpty())

        val backend = Phase3FakeBackend()
        val store = phase3Store(backend)
        store.refreshSnapshot(silent = true)
        store.openThread("t1")
        assertEquals(
            listOf("review", "compact"),
            store.state.value.thread("t1")?.availableCommands?.map { it.name }
        )
        store.setComposerText("t1", "/review src/Main.kt --strict")
        store.sendComposerMessage("t1")
        assertEquals(listOf("t1" to "/review src/Main.kt --strict"), backend.sentMessages)
        assertEquals("", store.state.value.composerTextFor("t1"))
        assertTrue(
            store.state.value.thread("t1")?.messages?.any {
                it.role == ChatTurn.Role.USER && it.text == "/review src/Main.kt --strict"
            } == true
        )
    }

    @Test
    fun storeLoadsPrDetailsRerunsChecksAndSurfacesGitConflicts() = runTest {
        val details = PRDetails(
            found = true,
            number = "42",
            url = "https://github.com/o/r/pull/42",
            title = "Add batch 2",
            state = "OPEN",
            ci = "failed",
            checks = listOf(PRCheck("build", "https://github.com/o/r/actions/runs/100", "100", "failed"))
        )
        val base = Phase3FakeBackend()
        var refreshCalls = 0
        var rerunCalls = 0
        val backend = object : CoveBackendClient by base {
            override suspend fun fetchThreadPR(threadID: String): PRDetails = details
            override suspend fun refreshThreadPR(threadID: String): PRDetails {
                refreshCalls++
                return details
            }
            override suspend fun fetchPRRunLogs(threadID: String, runID: String): String = "logs for $runID"
            override suspend fun rerunPRRun(threadID: String, runID: String): GitCommitResult {
                rerunCalls++
                return GitCommitResult(true, "rerun started")
            }
        }
        val store = phase3Store(backend)
        store.refreshSnapshot(silent = true)
        store.loadThreadPR("t1")
        assertEquals(details, store.state.value.prDetailsByThread["t1"])
        assertEquals("42", store.state.value.thread("t1")?.prNumber)
        assertFalse(store.state.value.loadingPRThreadIds.contains("t1"))
        assertEquals("logs for 100", store.fetchPRRunLogs("t1", "100").getOrNull())

        assertTrue(store.rerunPRRun("t1", "100"))
        assertEquals(1, rerunCalls)
        assertEquals(1, refreshCalls)
        assertEquals(store.l10n.t("pr.rerunSuccess"), store.state.value.toast?.title)

        val failing = object : CoveBackendClient by base {
            override suspend fun commitThreadChanges(threadID: String, message: String): GitCommitResult =
                throw CoveRemoteException.ControlConflict("Other Phone", "busy")
            override suspend fun createThreadPR(threadID: String, title: String, body: String): GitPRResult =
                throw CoveRemoteException.ControlConflict("Other Phone", "busy")
        }
        val failingStore = phase3Store(failing)
        failingStore.refreshSnapshot(silent = true)
        assertTrue(failingStore.commitThreadChanges("t1", "Fix").isFailure)
        assertEquals(failingStore.l10n.t("git.commitFailed"), failingStore.state.value.toast?.title)
        assertTrue(failingStore.state.value.toast?.subtitle?.contains("Other Phone") == true)
        assertTrue(failingStore.createThreadPR("t1", "Title", "Body").isFailure)
        assertEquals(failingStore.l10n.t("git.createPRFailed"), failingStore.state.value.toast?.title)
        assertTrue(failingStore.state.value.toast?.subtitle?.contains("Other Phone") == true)
    }

    @Test
    fun batch2LocaleCatalogsCoverNewKeysWithPlaceholderParity() {
        val dir = phase3LocalesDir()
        val en = CoveL10n.parseCatalog(File(dir, "cove-locale-en.json").readText(Charsets.UTF_8))
        val placeholderRegex = Regex("\\{([a-zA-Z0-9_]+)\\}")
        for (lang in AppLanguage.bundledLocales) {
            val catalog = CoveL10n.parseCatalog(
                File(dir, "cove-locale-${lang.tag}.json").readText(Charsets.UTF_8)
            )
            assertEquals("Key mismatch for ${lang.tag}", en.keys, catalog.keys)
            for (key in BATCH2_LOCALE_KEYS) {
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
