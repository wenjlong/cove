package dev.cove.mobile

import dev.cove.mobile.data.CoveBackendClient
import dev.cove.mobile.data.CoveBiometricAuthenticator
import dev.cove.mobile.data.InMemoryPrefsStore
import dev.cove.mobile.data.LiveCoveServeClient
import dev.cove.mobile.data.WorkspaceSnapshot
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.AgentProvider
import dev.cove.mobile.model.AgentQuestionAnswer
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.AppLanguage
import dev.cove.mobile.model.ApprovalDecision
import dev.cove.mobile.model.ChatTurn
import dev.cove.mobile.model.ComposerChip
import dev.cove.mobile.model.DiffFile
import dev.cove.mobile.model.HostDirListing
import dev.cove.mobile.model.HostProfile
import dev.cove.mobile.model.HostQuotaEntry
import dev.cove.mobile.model.HostRepo
import dev.cove.mobile.model.MessageUsage
import dev.cove.mobile.model.NewTaskDraft
import dev.cove.mobile.model.PairedHostCredentials
import dev.cove.mobile.model.PermissionMode
import dev.cove.mobile.model.SlashCommand
import dev.cove.mobile.model.ThreadStatus
import dev.cove.mobile.model.commandQueryFor
import dev.cove.mobile.model.filterSlashCommands
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.ui.components.formatContextUsage
import dev.cove.mobile.ui.components.formatUsageSummary
import dev.cove.mobile.ui.components.slashCommandDescription
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

private fun usageLocalesDir(): File =
    listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }

private class QuotaBiometric : CoveBiometricAuthenticator {
    override suspend fun authenticate(title: String, subtitle: String): Boolean = true
}

private class QuotaFakeBackend(var quota: List<HostQuotaEntry>?) : CoveBackendClient {
    override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot = WorkspaceSnapshot(
        host = HostProfile("h", "Host", "http://127.0.0.1:8420", 1, true, true, "v1", listOf(1.0)),
        repos = emptyList(), agents = emptyList(), threads = emptyList(), approvals = emptyList()
    )

    override suspend fun fetchThread(id: String): AgentThread = error("unused")
    override suspend fun fetchThreadDiffs(id: String): List<DiffFile> = emptyList()
    override suspend fun listDirectory(path: String): HostDirListing = HostDirListing(path, "", false, emptyList())
    override suspend fun registerRepo(path: String): HostRepo = HostRepo("r", "r", path)
    override suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?) {}
    override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {}
    override suspend fun sendMessage(threadID: String, text: String, chips: List<ComposerChip>, mode: PermissionMode): String = ""
    override suspend fun createThread(draft: NewTaskDraft): AgentThread = error("unused")
    override suspend fun updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String): AgentThread = error("unused")
    override suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean) {}
    override suspend fun fetchHostQuota(): List<HostQuotaEntry>? = quota
}

private fun quotaStore(backend: CoveBackendClient): CoveStore =
    CoveStore(
        client = backend,
        prefs = InMemoryPrefsStore(),
        authenticator = QuotaBiometric(),
        l10nFactory = { lang -> CoveL10n.fromDirectory(usageLocalesDir(), lang) },
        scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher())
    )

@OptIn(ExperimentalCoroutinesApi::class)
class MobileUsageQuotaTests {
    @Test
    fun threadAndMessageDecodeUsageContextAndCommandMetadata() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(PairedHostCredentials(server.url("/").toString(), "tok", "dev", "Mock"))
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {
                      "id": "t1", "title": "Task", "repo_name": "repo", "branch": "main", "base_branch": "main",
                      "provider": "claude", "model": "Claude", "status": "ready",
                      "context_used": 12000, "context_window": 200000,
                      "available_commands": [
                        {"Name": "review", "Description": "", "InputHint": "", "trigger": "/", "builtin": "review"},
                        {"Name": "skill:release", "Description": "Prepare release", "InputHint": "", "trigger": "@", "builtin": ""}
                      ],
                      "messages": [
                        {"id": "u1", "role": "user", "text": "go"},
                        {"id": "a1", "role": "assistant", "text": "done", "usage": {
                          "input_tokens": 8000, "output_tokens": 2000, "thinking_tokens": 500,
                          "total_tokens": 10000, "context_used": 10000, "context_window": 200000, "cost_usd": 0.02
                        }}
                      ]
                    }
                    """.trimIndent()
                )
            )
            val thread = client.fetchThread("t1")
            assertEquals(12000, thread.contextUsed)
            assertEquals(200000, thread.contextWindow)
            assertEquals(12000 to 200000, thread.contextUsage)
            assertEquals(2, thread.availableCommands.size)
            assertEquals("@", thread.availableCommands[1].trigger)
            assertEquals("review", thread.availableCommands[0].builtin)
            val usage = thread.messages[1].usage
            assertEquals(10000, usage?.totalTokens)
            assertEquals(500, usage?.thinkingTokens)
            assertEquals(0.02, usage?.costUsd ?: 0.0, 0.0001)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun contextUsageFallsBackToLastMessageUsage() {
        val turn = ChatTurn(
            role = ChatTurn.Role.ASSISTANT,
            text = "done",
            usage = MessageUsage(totalTokens = 100, contextUsed = 5000, contextWindow = 100000)
        )
        val thread = AgentThread(
            id = "t", title = "t", snippet = "", repoName = "", branch = "main", baseBranch = "main",
            provider = AgentProvider.CLAUDE, model = "Claude", status = ThreadStatus.READY, timeLabel = "",
            added = 0, deleted = 0, messages = listOf(turn)
        )
        assertEquals(5000 to 100000, thread.contextUsage)
    }

    @Test
    fun usageAndContextFormattingMatchesDesktopSummary() {
        val l10n = CoveL10n.fromDirectory(usageLocalesDir(), AppLanguage.EN)
        val usage = MessageUsage(
            totalTokens = 10000, thinkingTokens = 500,
            contextUsed = 10000, contextWindow = 200000, costUsd = 0.02
        )
        val summary = formatUsageSummary(usage, l10n)
        assertTrue(summary.contains("10.0k tokens"))
        assertTrue(summary.contains("500 reasoning tokens"))
        assertTrue(summary.contains("10.0k/200.0k (5%)"))
        assertTrue(summary.contains("\$0.02"))
        assertEquals("Context 10.0k/200.0k (5%)", formatContextUsage(10000 to 200000, l10n))
        assertTrue(formatUsageSummary(null, l10n).isEmpty())
    }

    @Test
    fun mentionCommandsFilterAndLocalizeBuiltins() {
        val l10n = CoveL10n.fromDirectory(usageLocalesDir(), AppLanguage.EN)
        val commands = listOf(
            SlashCommand("review", "", "", "/", "review"),
            SlashCommand("skill:release", "Prepare release", "", "@", "")
        )
        assertEquals(listOf("skill:release"), filterSlashCommands(commands, "please @rel").map { it.name })
        assertTrue(filterSlashCommands(commands, "please @release now").isEmpty())
        assertTrue(filterSlashCommands(commands, "/").any { it.name == "review" })
        val q = commandQueryFor("please @rel")!!
        assertEquals("@", q.trigger)
        assertEquals("rel", q.query)
        assertEquals(7, q.start)
        assertNull(commandQueryFor("email@example.com"))
        assertEquals("Review changes in the current branch", slashCommandDescription(commands[0], l10n))
    }

    @Test
    fun hostQuotaRefreshHidesUnsupportedHosts() = runTest {
        val backend = QuotaFakeBackend(listOf(HostQuotaEntry("codex", "Codex CLI", "ok", "Pro · 22%", 22.0, "14:00")))
        val store = quotaStore(backend)
        store.refreshSnapshot(silent = true)
        store.refreshHostQuota()
        assertTrue(store.state.value.hostQuotaSupported)
        assertEquals("Pro · 22%", store.state.value.hostQuota.single().summary)
        assertEquals(false, store.state.value.hostQuotaLoading)

        backend.quota = null
        store.refreshHostQuota()
        assertFalse(store.state.value.hostQuotaSupported)
        assertTrue(store.state.value.hostQuota.isEmpty())
    }

    @Test
    fun liveQuotaEndpointTreats501AsUnsupported() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(PairedHostCredentials(server.url("/").toString(), "tok", "dev", "Mock"))
            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"quotas":[{"provider":"codex","label":"Codex CLI","status":"ok","summary":"Pro · 22%","used_percent":22,"reset_text":"14:00"}]}"""))
            val ok = client.fetchHostQuota()
            assertEquals("/api/v1/host/quota", server.takeRequest().path)
            assertEquals("Pro · 22%", ok?.single()?.summary)

            server.enqueue(MockResponse().setResponseCode(501).setBody("""{"error":"host quota unsupported"}"""))
            assertNull(client.fetchHostQuota())
        } finally {
            server.shutdown()
        }
    }
}
