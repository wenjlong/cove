package dev.cove.mobile

import dev.cove.mobile.data.CoveBackendClient
import dev.cove.mobile.data.CoveBiometricAuthenticator
import dev.cove.mobile.data.CovePrefsStore
import dev.cove.mobile.data.HostCredentialStore
import dev.cove.mobile.data.InMemoryPrefsStore
import dev.cove.mobile.data.PrefsBlobCipher
import dev.cove.mobile.data.PrefsKeyValue
import dev.cove.mobile.data.WorkspaceSnapshot
import dev.cove.mobile.data.savedHostId
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.AgentProvider
import dev.cove.mobile.model.AgentQuestionAnswer
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.ApprovalDecision
import dev.cove.mobile.model.BotsSnapshot
import dev.cove.mobile.model.ComposerChip
import dev.cove.mobile.model.DiffFile
import dev.cove.mobile.model.HostAgent
import dev.cove.mobile.model.HostDirListing
import dev.cove.mobile.model.HostProfile
import dev.cove.mobile.model.HostRepo
import dev.cove.mobile.model.NewTaskDraft
import dev.cove.mobile.model.PairedHostCredentials
import dev.cove.mobile.model.PermissionMode
import dev.cove.mobile.model.ThreadStatus
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.addBotChatAttachment
import dev.cove.mobile.store.setBotChatDraft
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.util.Base64

private class FakePrefsKeyValue : PrefsKeyValue {
    val values = mutableMapOf<String, String>()
    override fun getString(key: String): String? = values[key]
    override fun putString(key: String, value: String): Boolean {
        values[key] = value
        return true
    }
    override fun remove(key: String): Boolean {
        values.remove(key)
        return true
    }
}

private class FakeBlobCipher : PrefsBlobCipher {
    var encryptCalls = 0
    var failDecrypt = false
    override fun encrypt(plain: ByteArray): Pair<String, String> {
        encryptCalls++
        return "enc:" + Base64.getEncoder().encodeToString(plain) to "iv-$encryptCalls"
    }
    override fun decrypt(encryptedBase64: String, ivBase64: String): ByteArray {
        if (failDecrypt) throw IllegalArgumentException("bad gcm tag")
        require(encryptedBase64.startsWith("enc:"))
        return Base64.getDecoder().decode(encryptedBase64.removePrefix("enc:"))
    }
}

private class MultiHostBiometric : CoveBiometricAuthenticator {
    override suspend fun authenticate(title: String, subtitle: String): Boolean = true
}

private class MultiHostFakeBackend(private val credentials: PairedHostCredentials) : CoveBackendClient {
    val fetchSnapshots = mutableListOf<Boolean>()
    private val threadId = "${credentials.hostName}-thread".lowercase()

    override suspend fun fetchSnapshot(refreshDiffs: Boolean): WorkspaceSnapshot {
        fetchSnapshots += refreshDiffs
        return WorkspaceSnapshot(
            host = HostProfile(
                id = "host-${credentials.hostName}",
                name = credentials.hostName,
                tailscaleHost = credentials.baseURL,
                latencyMs = 8,
                isOnline = true,
                sseConnected = true,
                version = "v1",
                latencyHistory = listOf(8.0),
                capabilities = listOf("bots", "bot_attachments", "files", "review_notes")
            ),
            repos = listOf(HostRepo("r-$threadId", "repo-$threadId", "/srv/${credentials.hostName}", "main")),
            agents = listOf(HostAgent("claude", AgentProvider.CLAUDE, "Claude", "Claude Code", true, true, "Claude Code")),
            threads = listOf(
                AgentThread(
                    id = threadId,
                    title = "Thread on ${credentials.hostName}",
                    snippet = "Ready",
                    repoName = "repo",
                    branch = "main",
                    baseBranch = "main",
                    provider = AgentProvider.CLAUDE,
                    model = "Claude Code",
                    status = ThreadStatus.READY,
                    timeLabel = "now",
                    added = 0,
                    deleted = 0
                )
            ),
            approvals = emptyList()
        )
    }

    override suspend fun fetchThread(id: String): AgentThread =
        fetchSnapshot(false).threads.first { it.id == id }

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
}

private fun multiHostLocalesDir(): File =
    listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }

@OptIn(ExperimentalCoroutinesApi::class)
class MultiHostPrefsTests {
    @Test
    fun legacyEncryptedCredentialsMigrateToHostListAndPreserveClientId() {
        val kv = FakePrefsKeyValue()
        val cipher = FakeBlobCipher()
        kv.putString("client_id", "legacy-client-uuid")
        kv.putString("theme_mode", "dark")
        val legacy = PairedHostCredentials("http://192.168.1.5:8420", "tok-legacy", "dev-legacy", "Studio Mac")
        val legacyPlain = """{"baseURL":"${legacy.baseURL}","token":"${legacy.token}","deviceID":"${legacy.deviceID}","hostName":"${legacy.hostName}"}"""
            .toByteArray(Charsets.UTF_8)
        val (enc, iv) = cipher.encrypt(legacyPlain)
        kv.putString(HostCredentialStore.PREF_CREDS_ENC, enc)
        kv.putString(HostCredentialStore.PREF_CREDS_IV, iv)

        val store = HostCredentialStore(kv, cipher)

        assertEquals(legacy, store.loadCredentials())
        val hosts = store.loadSavedHosts()
        assertEquals(1, hosts.size)
        assertEquals("http://192.168.1.5:8420", hosts.single().id)
        assertEquals(legacy, hosts.single().credentials)
        assertEquals(hosts.single().id, store.loadActiveHostId())
        assertEquals("legacy-client-uuid", kv.getString("client_id"))
        assertEquals("dark", kv.getString("theme_mode"))
        assertNull(kv.getString(HostCredentialStore.PREF_CREDS_ENC))
        assertNull(kv.getString(HostCredentialStore.PREF_CREDS_IV))
        assertNotNull(kv.getString(HostCredentialStore.PREF_HOSTS_ENC))
        assertNotNull(kv.getString(HostCredentialStore.PREF_HOSTS_IV))
        assertFalse(kv.values.values.any { it.contains("tok-legacy") })

        // Re-opening after migration is stable and doesn't duplicate the host.
        val reopened = HostCredentialStore(kv, cipher)
        assertEquals(legacy, reopened.loadCredentials())
        assertEquals(1, reopened.loadSavedHosts().size)
        assertEquals("legacy-client-uuid", kv.getString("client_id"))
    }

    @Test
    fun corruptedEncryptedCredentialsSurfaceFailureInsteadOfSilentLogout() {
        val kv = FakePrefsKeyValue()
        val cipher = FakeBlobCipher()
        kv.putString(HostCredentialStore.PREF_CREDS_ENC, "enc:invalid")
        kv.putString(HostCredentialStore.PREF_CREDS_IV, "iv")
        cipher.failDecrypt = true
        val store = HostCredentialStore(kv, cipher)
        val error = runCatching { store.loadCredentials() }.exceptionOrNull()
        assertTrue(error is IllegalStateException)
        assertTrue(error?.message.orEmpty().contains("decrypt", ignoreCase = true))

        val envelopeKv = FakePrefsKeyValue()
        val envelopeCipher = FakeBlobCipher()
        val seed = HostCredentialStore(envelopeKv, envelopeCipher)
        seed.saveHost(
            savedHostId(PairedHostCredentials("http://192.168.1.5:8420", "tok", "d1", "Host")),
            PairedHostCredentials("http://192.168.1.5:8420", "tok", "d1", "Host")
        )
        envelopeCipher.failDecrypt = true
        val error2 = runCatching { HostCredentialStore(envelopeKv, envelopeCipher).loadSavedHosts() }.exceptionOrNull()
        assertTrue(error2 is IllegalStateException)
        assertTrue(error2?.message.orEmpty().contains("decrypt", ignoreCase = true))
    }

    @Test
    fun hostListSupportsUpsertSwitchAndActiveRemovalWithoutLosingOthers() {
        val kv = FakePrefsKeyValue()
        val cipher = FakeBlobCipher()
        val store = HostCredentialStore(kv, cipher)
        val studio = PairedHostCredentials("http://192.168.1.5:8420", "tok-a", "dev-a", "Studio")
        val laptop = PairedHostCredentials("http://100.70.1.9:8420/", "tok-b", "dev-b", "Laptop")

        store.saveHost(savedHostId(studio), studio)
        store.saveHost(savedHostId(laptop), laptop)

        assertEquals(
            listOf("http://192.168.1.5:8420", "http://100.70.1.9:8420"),
            store.loadSavedHosts().map { it.id }
        )
        assertEquals(laptop, store.loadCredentials())
        assertEquals("http://100.70.1.9:8420", store.loadActiveHostId())

        // Upserting the same host replaces credentials instead of duplicating it.
        val studioRotated = studio.copy(token = "tok-a2")
        store.saveHost(savedHostId(studioRotated), studioRotated)
        assertEquals(2, store.loadSavedHosts().size)
        assertEquals(studioRotated, store.loadCredentials())

        // Switching preserves the other host's credentials.
        assertEquals(studioRotated, store.setActiveHost(savedHostId(studio)))
        assertEquals(studioRotated, store.loadCredentials())

        // Removing a non-active host keeps the active host selected.
        assertTrue(store.removeHost(savedHostId(laptop)))
        assertEquals(studioRotated, store.loadCredentials())
        assertEquals(listOf(savedHostId(studio)), store.loadSavedHosts().map { it.id })

        // Removing the active host clears the active selection but keeps other saved hosts.
        store.saveHost(savedHostId(laptop), laptop)
        assertTrue(store.removeHost(savedHostId(laptop)))
        assertNull(store.loadCredentials())
        assertNull(store.loadActiveHostId())
        assertEquals(listOf(savedHostId(studio)), store.loadSavedHosts().map { it.id })
        assertEquals(studioRotated, store.setActiveHost(savedHostId(studio)))

        store.clearCredentials()
        assertTrue(store.loadSavedHosts().isEmpty())
        assertNull(store.loadCredentials())
    }

    @Test
    fun inMemoryPrefsStoreMatchesMultiHostSemantics() {
        val prefs: CovePrefsStore = InMemoryPrefsStore()
        val a = PairedHostCredentials("http://192.168.1.5:8420", "tok-a", "dev-a", "Studio")
        val b = PairedHostCredentials("http://100.70.1.9:8420", "tok-b", "dev-b", "Laptop")
        prefs.saveHost(savedHostId(a), a)
        prefs.saveHost(savedHostId(b), b)
        assertEquals(2, prefs.loadSavedHosts().size)
        assertEquals(b, prefs.loadCredentials())
        assertEquals(a, prefs.setActiveHost(savedHostId(a)))
        assertEquals(a, prefs.loadCredentials())
        assertTrue(prefs.removeHost(savedHostId(b)))
        assertEquals(listOf(savedHostId(a)), prefs.loadSavedHosts().map { it.id })
        assertTrue(prefs.removeHost(savedHostId(a)))
        assertNull(prefs.loadCredentials())
        assertTrue(prefs.loadSavedHosts().isEmpty())
    }

    @Test
    fun storeSwitchingHostsResetsTransientStateAndKeepsSavedCredentials() = runTest {
        val prefs = InMemoryPrefsStore()
        val studio = PairedHostCredentials("http://192.168.1.5:8420", "tok-a", "dev-a", "Studio")
        val laptop = PairedHostCredentials("http://100.70.1.9:8420", "tok-b", "dev-b", "Laptop")
        prefs.saveHost(savedHostId(studio), studio)
        prefs.saveHost(savedHostId(laptop), laptop)

        val createdBackends = mutableMapOf<String, MultiHostFakeBackend>()
        val store = CoveStore(
            client = null,
            prefs = prefs,
            authenticator = MultiHostBiometric(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(multiHostLocalesDir(), lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher()),
            hostClientFactory = { creds, _ ->
                MultiHostFakeBackend(creds).also { createdBackends[creds.hostName] = it }
            }
        )
        store.bootstrap()

        assertEquals(2, store.state.value.savedHosts.size)
        assertEquals(savedHostId(laptop), store.state.value.activeHostId)
        assertEquals("Laptop", store.state.value.host?.name)
        assertEquals(1, createdBackends.size)

        // Populate host-scoped transient state on the active host.
        store.openThread("laptop-thread")
        store.setComposerText("laptop-thread", "unsent draft")
        store.setBotChatDraft("bot-1", "chat-1", "bot draft")
        store.addBotChatAttachment("bot-1", "chat-1", "shot.png", byteArrayOf(1, 2, 3), true)
        store.setShowNewTaskSheet(true)
        store.setShowQRPairingSheet(true)
        assertTrue(store.state.value.threadDrafts.isNotEmpty())
        assertTrue(store.state.value.botChatAttachments.isNotEmpty())

        store.switchHost(savedHostId(studio))

        val state = store.state.value
        assertEquals(savedHostId(studio), state.activeHostId)
        assertEquals("Studio", state.host?.name)
        assertEquals(2, state.savedHosts.size)
        assertTrue(createdBackends.containsKey("Studio"))
        assertTrue(createdBackends.getValue("Studio").fetchSnapshots.isNotEmpty())
        assertNull(state.activeThreadId)
        assertTrue(state.threadDrafts.isEmpty())
        assertTrue(state.botChatDrafts.isEmpty())
        assertTrue(state.botChatAttachments.isEmpty())
        assertFalse(state.showNewTaskSheet)
        assertFalse(state.showQRPairingSheet)
        assertTrue(state.threadFilesByThread.isEmpty())
        assertFalse(state.showTerminals)
        assertEquals(store.l10n.t("toast.hostSwitchedTitle"), state.toast?.title)
        assertEquals("Studio", state.toast?.subtitle)
        assertTrue(prefs.loadSavedHosts().any { it.id == savedHostId(laptop) })
        assertEquals(savedHostId(studio), prefs.loadActiveHostId())
        assertEquals("tok-a", prefs.loadCredentials()?.token)
    }

    @Test
    fun disconnectRemovesOnlyActiveHostAndKeepsOtherSavedHosts() = runTest {
        val prefs = InMemoryPrefsStore()
        val studio = PairedHostCredentials("http://192.168.1.5:8420", "tok-a", "dev-a", "Studio")
        val laptop = PairedHostCredentials("http://100.70.1.9:8420", "tok-b", "dev-b", "Laptop")
        prefs.saveHost(savedHostId(laptop), laptop)
        prefs.saveHost(savedHostId(studio), studio)

        val store = CoveStore(
            client = null,
            prefs = prefs,
            authenticator = MultiHostBiometric(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(multiHostLocalesDir(), lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher()),
            hostClientFactory = { creds, _ -> MultiHostFakeBackend(creds) }
        )
        store.bootstrap()
        assertEquals("Studio", store.state.value.host?.name)

        store.disconnectHost()

        assertFalse(store.state.value.isLiveMode)
        assertNull(store.state.value.host)
        assertNull(store.state.value.activeHostId)
        assertEquals(listOf(savedHostId(laptop)), store.state.value.savedHosts.map { it.id })
        assertEquals(listOf(savedHostId(laptop)), prefs.loadSavedHosts().map { it.id })
        assertNull(prefs.loadActiveHostId())
        assertNull(prefs.loadCredentials())

        // The remaining host can still be switched to.
        store.switchHost(savedHostId(laptop))
        assertEquals("Laptop", store.state.value.host?.name)
        assertEquals(savedHostId(laptop), store.state.value.activeHostId)
        assertEquals("Laptop", store.state.value.toast?.subtitle)
    }

    @Test
    fun removeNonActiveHostKeepsCurrentHostConnected() = runTest {
        val prefs = InMemoryPrefsStore()
        val studio = PairedHostCredentials("http://192.168.1.5:8420", "tok-a", "dev-a", "Studio")
        val laptop = PairedHostCredentials("http://100.70.1.9:8420", "tok-b", "dev-b", "Laptop")
        prefs.saveHost(savedHostId(laptop), laptop)
        prefs.saveHost(savedHostId(studio), studio)
        val store = CoveStore(
            client = null,
            prefs = prefs,
            authenticator = MultiHostBiometric(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(multiHostLocalesDir(), lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher()),
            hostClientFactory = { creds, _ -> MultiHostFakeBackend(creds) }
        )
        store.bootstrap()
        assertEquals("Studio", store.state.value.host?.name)

        store.removeSavedHost(savedHostId(laptop))

        assertEquals("Studio", store.state.value.host?.name)
        assertTrue(store.state.value.isLiveMode)
        assertEquals(savedHostId(studio), store.state.value.activeHostId)
        assertEquals(listOf(savedHostId(studio)), store.state.value.savedHosts.map { it.id })
        assertEquals(listOf(savedHostId(studio)), prefs.loadSavedHosts().map { it.id })
        assertEquals(savedHostId(studio), prefs.loadActiveHostId())
        assertEquals(store.l10n.t("toast.hostRemovedTitle"), store.state.value.toast?.title)
        assertEquals("Laptop", store.state.value.toast?.subtitle)

        // Removing the active host disconnects it.
        store.removeSavedHost(savedHostId(studio))
        assertFalse(store.state.value.isLiveMode)
        assertNull(store.state.value.host)
        assertTrue(store.state.value.savedHosts.isEmpty())
    }

    @Test
    fun pairingAdditionalHostAppendsToSavedHostsAndResetsTransientState() = runTest {
        val prefs = InMemoryPrefsStore()
        val studio = PairedHostCredentials("http://192.168.1.5:8420", "tok-a", "dev-a", "Studio")
        prefs.saveHost(savedHostId(studio), studio)
        val store = CoveStore(
            client = null,
            prefs = prefs,
            authenticator = MultiHostBiometric(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(multiHostLocalesDir(), lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher()),
            hostClientFactory = { creds, _ -> MultiHostFakeBackend(creds) }
        )
        store.bootstrap()
        store.openThread("studio-thread")
        store.setComposerText("studio-thread", "studio draft")
        assertTrue(store.state.value.threadDrafts.isNotEmpty())

        val server = MockWebServer()
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .addHeader("Content-Type", "application/json")
                .setBody("""{"device_id":"d1","device_name":"Pixel","token":"tok-new","host":{"id":"h2","name":"Mac","tailscale_host":"","version":"0.1.0","online":true}}""")
        )
        server.start()
        try {
            val host = server.url("/").toString()
            val expectedCreds = PairedHostCredentials(host.trimEnd('/'), "tok-new", "d1", "Mac")
            store.pairWithLANHost(host, "123456")

            val state = store.state.value
            assertTrue(state.isLiveMode)
            assertFalse(state.isPairingInProgress)
            assertNull(state.activeThreadId)
            assertTrue(state.threadDrafts.isEmpty())
            assertEquals(2, state.savedHosts.size)
            assertEquals(
                setOf(savedHostId(studio), savedHostId(expectedCreds)),
                state.savedHosts.map { it.id }.toSet()
            )
            assertEquals(savedHostId(expectedCreds), state.activeHostId)
            assertEquals("Mac", state.host?.name)
            assertEquals("tok-new", prefs.loadCredentials()?.token)
            assertEquals("tok-new", prefs.loadSavedHosts().first { it.id == savedHostId(expectedCreds) }.credentials.token)
            assertTrue(prefs.loadSavedHosts().any { it.id == savedHostId(studio) && it.credentials.token == "tok-a" })
            assertEquals(store.l10n.t("toast.pairedTitle"), state.toast?.title)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun switchToMissingHostFailsWithoutDroppingCurrentHost() = runTest {
        val prefs = InMemoryPrefsStore()
        val studio = PairedHostCredentials("http://192.168.1.5:8420", "tok-a", "dev-a", "Studio")
        prefs.saveHost(savedHostId(studio), studio)
        val store = CoveStore(
            client = null,
            prefs = prefs,
            authenticator = MultiHostBiometric(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(multiHostLocalesDir(), lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher()),
            hostClientFactory = { creds, _ -> MultiHostFakeBackend(creds) }
        )
        store.bootstrap()

        store.switchHost("http://missing.example:8420")

        assertEquals("Studio", store.state.value.host?.name)
        assertEquals(savedHostId(studio), store.state.value.activeHostId)
        assertEquals(store.l10n.t("toast.hostNotFound"), store.state.value.toast?.subtitle)
        assertEquals(store.l10n.t("toast.hostSwitchFailTitle"), store.state.value.toast?.title)
    }
}
