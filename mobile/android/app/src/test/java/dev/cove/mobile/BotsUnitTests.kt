package dev.cove.mobile

import dev.cove.mobile.data.*
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.*
import dev.cove.mobile.store.*
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.*
import org.junit.Test
import java.io.File
import java.util.Locale

private class SyntheticBotsBackend : CoveBackendClient {
    var botsSupported = true
    var snapshot = BotsSnapshot(
        bots = listOf(
            BotModel(
                id = "bot-1",
                name = "Alpha Bot",
                slug = "alpha-bot",
                avatar = "whale",
                purpose = "Monitor synthetic CI",
                paused = false,
                provider = "claude",
                allowedRepos = listOf("demo-repo"),
                connectors = listOf(BotConnector("feishu", true, "#ops")),
                automations = listOf(BotAutomation("au-1", "Schedule", "Daily summary", "", "09:00", enabled = true)),
                items = listOf(
                    BotItem(
                        id = "item-1",
                        num = 7,
                        botId = "bot-1",
                        status = "needs_you",
                        kind = "approval",
                        title = "Run synthetic release check",
                        origin = "Feishu",
                        suggestions = listOf("Approve", "Deny")
                    )
                ),
                chats = listOf(BotChat("ch-1", "Home", messages = listOf(BotMessage(id = "m1", kind = "assistant", text = "Ready.")))),
                workers = listOf(BotWorker("wk-1", "bot-1", "ch-1", "demo-repo", "bot/demo", "Synthetic task", status = "ready", added = 2, removed = 1, filesCount = 1)),
                memories = listOf(BotMemoryEntry("mem-1", "2026-12-15", "Always run unit tests"))
            ),
            BotModel(id = "bot-2", name = "Beta Bot", slug = "beta-bot", avatar = "owl", paused = true, provider = "codex")
        ),
        groups = listOf(BotGroup("grp-1", "Synthetic Crew", listOf("bot-1", "bot-2"), "mention")),
        goals = mapOf("bot-1" to BotGoalBoard("suggest", 6, "", 2, listOf(BotGoal("g-1", "Keep CI green")))),
        activeRuns = listOf("chat:bot-1:ch-1"),
        repos = listOf("demo-repo", "extra-repo")
    )
    val resolvedDecisions = mutableListOf<Triple<String, String, String>>()
    val sentChatMessages = mutableListOf<Triple<String, String, String>>()
    val sentGroupMessages = mutableListOf<Pair<String, String>>()

    override suspend fun fetchSnapshot(refreshDiffs: Boolean) = WorkspaceSnapshot(
        host = HostProfile("h1", "Synth-Host", "http://127.0.0.1:8420", 10, true, true, "v1.0.0", listOf(10.0)),
        repos = listOf(HostRepo("r1", "demo-repo", "/tmp/demo-repo", "main")),
        agents = listOf(HostAgent("claude", AgentProvider.CLAUDE, "Claude", "Claude", true, true, "Claude")),
        threads = emptyList(),
        approvals = listOf(ApprovalGate("ap-1", "th-1", "demo-repo", "main", ".", AgentProvider.CLAUDE, "Bash", "echo hi", "now"))
    )

    override suspend fun fetchThread(id: String) = throw UnsupportedOperationException()
    override suspend fun fetchThreadDiffs(id: String) = emptyList<DiffFile>()
    override suspend fun listDirectory(path: String) = HostDirListing("/", "/", false, emptyList())
    override suspend fun registerRepo(path: String) = HostRepo("r", "r", path)
    override suspend fun answerQuestion(threadID: String, questionID: String, answers: List<AgentQuestionAnswer>?) {}
    override suspend fun resolveApproval(id: String, decision: ApprovalDecision) {}
    override suspend fun sendMessage(threadID: String, text: String, chips: List<ComposerChip>, mode: PermissionMode) = "ok"
    override suspend fun createThread(draft: NewTaskDraft) = throw UnsupportedOperationException()
    override suspend fun updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) = throw UnsupportedOperationException()
    override suspend fun deleteThread(threadID: String, removeWorktree: Boolean, discardIgnored: Boolean) {}

    override suspend fun fetchBotsSnapshot(): BotsSnapshot {
        if (!botsSupported) throw CoveRemoteException.BotsUnsupported()
        return snapshot
    }

    override suspend fun createBot(draft: BotCreateDraft): BotModel {
        val b = BotModel("bot-new", draft.name, "bot-new", draft.avatar, draft.purpose, false, draft.provider.apiId, allowedRepos = draft.allowedRepos, chats = listOf(BotChat("ch-new", "Home")))
        snapshot = snapshot.copy(bots = listOf(b) + snapshot.bots)
        return b
    }

    override suspend fun toggleBotPause(id: String): Boolean {
        var nextPaused = false
        snapshot = snapshot.copy(bots = snapshot.bots.map {
            if (it.id == id) { nextPaused = !it.paused; it.copy(paused = nextPaused) } else it
        })
        return nextPaused
    }

    override suspend fun patchBot(id: String, patch: BotPatchDraft): BotModel {
        var updated = snapshot.bots.first { it.id == id }
        patch.permissionMode?.let { updated = updated.copy(permissionMode = it) }
        patch.soul?.let { updated = updated.copy(soul = it) }
        snapshot = snapshot.copy(bots = snapshot.bots.map { if (it.id == id) updated else it })
        return updated
    }

    override suspend fun sendBotChatMessage(botId: String, chatId: String, text: String) {
        sentChatMessages += Triple(botId, chatId, text)
    }

    override suspend fun fetchBotWorkerDiff(botId: String, workerId: String) = listOf(
        BotDiffBuilder.buildDiffFile("demo.kt", "src/demo.kt", "M", "a\nb", "a\nb2\nc")
    )

    override suspend fun resolveBotItem(botId: String, itemId: String, decision: String) {
        resolvedDecisions += Triple(botId, itemId, decision)
        snapshot = snapshot.copy(bots = snapshot.bots.map { b ->
            if (b.id != botId) b else b.copy(items = b.items.map {
                if (it.id != itemId) it else it.copy(resolved = decision, status = "closed")
            })
        })
    }

    override suspend fun changeBotGoal(botId: String, change: BotGoalChange) {
        val cur = snapshot.goals[botId] ?: BotGoalBoard()
        val next = when (change.action) {
            "settings" -> cur.copy(mode = change.mode ?: cur.mode)
            "create" -> cur.copy(goals = cur.goals + BotGoal("g-new", change.objective.orEmpty()))
            else -> cur
        }
        snapshot = snapshot.copy(goals = snapshot.goals + (botId to next))
    }

    override suspend fun addBotMemory(botId: String, fact: String): BotMemoryEntry {
        val m = BotMemoryEntry("mem-new", "2026-12-15", fact)
        snapshot = snapshot.copy(bots = snapshot.bots.map { if (it.id == botId) it.copy(memories = listOf(m) + it.memories) else it })
        return m
    }

    override suspend fun createBotGroup(name: String, memberBotIds: List<String>, routingMode: String): BotGroup {
        val g = BotGroup("grp-new", name, memberBotIds, routingMode)
        snapshot = snapshot.copy(groups = listOf(g) + snapshot.groups)
        return g
    }

    override suspend fun sendBotGroupMessage(groupId: String, text: String) {
        sentGroupMessages += groupId to text
    }
}

private class StubBiometrics(var approve: Boolean = true) : CoveBiometricAuthenticator {
    var calls = 0
    override suspend fun authenticate(title: String, subtitle: String): Boolean {
        calls++
        return approve
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class BotsUnitTests {
    private fun l10nFactory(lang: AppLanguage) = CoveL10n(lang) { emptyMap() }

    @Test
    fun avatarSpecParseAndEncode() {
        val plain = BotAvatarSpec.parse("owl")
        assertFalse(plain.isBadge)
        assertEquals("owl", plain.mascotId)
        assertEquals("#E0E7FF", plain.bgHex)

        assertEquals("whale", BotAvatarSpec.encodeMascot("whale", "#CCFBF1"))
        assertEquals("whale:#FDE68A", BotAvatarSpec.encodeMascot("whale", "#FDE68A"))

        val badge = BotAvatarSpec.parse("badge:QA:#1E293B")
        assertTrue(badge.isBadge)
        assertEquals("QA", badge.badgeText)
        assertEquals("#1E293B", badge.bgHex)
    }

    @Test
    fun diffBuilderComputesAdditionsDeletionsAndContext() {
        val diff = BotDiffBuilder.buildDiffFile("demo.kt", "src/demo.kt", "M", "a\nb\nc", "a\nb2\nb3\nc")
        assertEquals("demo.kt", diff.name)
        assertEquals(2, diff.added)
        assertEquals(1, diff.deleted)
        assertTrue(diff.lines.any { it.kind == DiffLine.Kind.ADDITION && it.text == "b2" })
        assertTrue(diff.lines.any { it.kind == DiffLine.Kind.DELETION && it.text == "b" })
    }

    @Test
    fun storeBotsSyncFiltersUnifiedCountsAndActions() = runTest {
        val backend = SyntheticBotsBackend()
        val bio = StubBiometrics(approve = false)
        val store = CoveStore(
            client = backend,
            authenticator = bio,
            l10nFactory = ::l10nFactory,
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher(testScheduler))
        )

        store.refreshSnapshot(silent = true)
        store.refreshBotsSnapshot(silent = true)
        assertTrue(store.state.value.botsSupported)
        assertEquals(2, store.state.value.bots.size)
        assertEquals(1, store.state.value.allPendingBotItems.size)
        assertEquals(2, store.state.value.totalInboxPendingCount) // 1 agent + 1 bot
        assertEquals(1, store.state.value.runningBotCount)

        store.setBotsFilter(BotsFilter.NEEDS_YOU)
        assertEquals(listOf("bot-1"), store.state.value.filteredBots.map { it.id })
        store.setBotsFilter(BotsFilter.ALL)

        // Biometric gating blocks approval when denied
        store.resolveBotItem("bot-1", "item-1", "Approve")
        assertEquals(1, bio.calls)
        assertTrue(backend.resolvedDecisions.isEmpty())

        bio.approve = true
        store.resolveBotItem("bot-1", "item-1", "Approve")
        assertEquals(2, bio.calls)
        assertEquals(1, backend.resolvedDecisions.size)
        assertTrue(store.state.value.allPendingBotItems.isEmpty())

        // Create bot, pause toggle, patch, chat, worker diff, goals, memory, group
        store.createBot(BotCreateDraft("Gamma Bot", "QA", "otter", "", AgentProvider.CODEX, allowedRepos = listOf("demo-repo")))
        assertTrue(store.state.value.bots.any { it.id == "bot-new" })

        store.toggleBotPause("bot-2")
        assertEquals(false, store.state.value.bot("bot-2")?.paused)

        store.patchBot("bot-1", BotPatchDraft(permissionMode = "Accept edits"))
        assertEquals("Accept edits", store.state.value.bot("bot-1")?.permissionMode)

        store.sendBotChatMessage("bot-1", "ch-1", "Check CI")
        assertEquals(1, backend.sentChatMessages.size)

        store.loadBotWorkerDiff("bot-1", "wk-1")
        assertEquals(1, store.state.value.workerDiffsById["wk-1"]?.size)

        store.changeBotGoal("bot-1", BotGoalChange("settings", mode = "auto", limit = 6))
        assertEquals("auto", store.state.value.goalBoard("bot-1").mode)

        store.addBotMemory("bot-1", "Prefer pure Go")
        assertTrue(store.state.value.bot("bot-1")?.memories?.any { it.fact == "Prefer pure Go" } == true)

        store.createBotGroup("New Crew", listOf("bot-1", "bot-2"), "bot-1")
        assertTrue(store.state.value.botGroups.any { it.id == "grp-new" })

        store.sendBotGroupMessage("grp-1", "@Alpha Bot status")
        assertEquals(1, backend.sentGroupMessages.size)
    }

    @Test
    fun storeHandlesUnsupportedBotsHostGracefully() = runTest {
        val backend = SyntheticBotsBackend().apply { botsSupported = false }
        val store = CoveStore(
            client = backend,
            authenticator = StubBiometrics(),
            l10nFactory = ::l10nFactory,
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher(testScheduler))
        )
        store.refreshSnapshot(silent = true)
        store.refreshBotsSnapshot(silent = true)
        assertFalse(store.state.value.botsSupported)
        assertTrue(store.state.value.bots.isEmpty())
        assertEquals(1, store.state.value.approvals.size)
    }

    @Test
    fun liveClientWireProtocolMatchesGoBotsApi() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val baseUrl = server.url("/").toString().trimEnd('/')
            val client = LiveCoveServeClient(
                PairedHostCredentials(baseUrl, "tok-1", "dev-1", "Synth"),
                httpClient = OkHttpClient()
            )

            // 1. GET /api/v1/bots/snapshot
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {
                      "bots": [{
                        "id": "b1", "name": "Whale", "slug": "whale", "avatar": "whale",
                        "provider": "claude", "permission_mode": "Ask for approval",
                        "allowed_repos": ["cove"],
                        "items": [{"id": "i1", "num": 3, "bot_id": "b1", "status": "needs_you", "kind": "approval", "title": "Ship", "suggestions": ["Approve"]}],
                        "chats": [{"id": "c1", "title": "Home", "origin": "Home", "messages": [{"id": "m1", "kind": "assistant", "text": "Hi", "streaming": true}]}]
                      }],
                      "groups": [{"id": "g1", "name": "Crew", "member_bot_ids": ["b1"], "reply_mode": "mention"}],
                      "goals": {"b1": {"mode": "auto", "limit": 6, "used": 1, "goals": [{"id": "gl1", "objective": "Green CI", "status": "active"}]}},
                      "active_runs": ["chat:b1:c1"],
                      "repos": ["cove"]
                    }
                    """.trimIndent()
                )
            )
            val snap = client.fetchBotsSnapshot()
            assertEquals(1, snap.bots.size)
            assertTrue(snap.bots[0].items[0].isPendingNeedsYou)
            assertTrue(snap.bots[0].chats[0].messages[0].streaming)
            assertEquals("auto", snap.goals["b1"]?.mode)

            // 2. POST /api/v1/bots verifies PascalCase CreateBotInput field names
            server.enqueue(MockResponse().setResponseCode(201).setBody("""{"id":"b2","name":"Otter","slug":"otter","avatar":"otter","provider":"codex"}"""))
            val created = client.createBot(BotCreateDraft("Otter", "Test", "otter", "", AgentProvider.CODEX, allowedRepos = listOf("cove")))
            assertEquals("b2", created.id)
            val req = server.takeRequest() // snapshot
            assertEquals("/api/v1/bots/snapshot", req.path)
            val createReq = server.takeRequest()
            assertEquals("/api/v1/bots", createReq.path)
            val bodyStr = createReq.body.readUtf8()
            assertTrue(bodyStr.contains("\"Name\":\"Otter\""))
            assertTrue(bodyStr.contains("\"AllowedRepos\":[\"cove\"]"))

            // 3. GET worker diff decodes Go git.FileChange fields
            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"files":[{"Name":"a.go","Path":"pkg/a.go","ChangeKind":"M","OldContent":"old","NewContent":"new"}]}"""))
            val diffs = client.fetchBotWorkerDiff("b1", "w1")
            assertEquals(1, diffs.size)
            assertEquals(1, diffs[0].added)
            assertEquals(1, diffs[0].deleted)

            // 4. 404 maps to BotsUnsupported
            server.enqueue(MockResponse().setResponseCode(404).setBody("""{"error":"not found"}"""))
            try {
                client.fetchBotsSnapshot()
                fail("Expected BotsUnsupported")
            } catch (_: CoveRemoteException.BotsUnsupported) {
                // expected
            }
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun triggerResolutionAndBlockedSenderRulesMatchGoBackend() {
        val explicit = BotMessage(id = "m1", kind = "assistant", triggerKind = "automation", triggerLabel = "Morning digest", text = "All green")
        val r1 = explicit.resolvedTrigger()
        assertEquals("automation", r1.kind)
        assertEquals("Morning digest", r1.label)
        assertEquals("All green", r1.body)

        val legacyAuto = BotMessage(id = "auto-1", kind = "assistant", text = "**[CI Watch]**\n\nBuild passed.")
        val r2 = legacyAuto.resolvedTrigger()
        assertEquals("automation", r2.kind)
        assertEquals("CI Watch", r2.label)
        assertEquals("Build passed.", r2.body)

        val legacyLook = BotMessage(id = "look-1", kind = "assistant", text = "**[Look around]**\n\nNo new alerts.")
        val r3 = legacyLook.resolvedTrigger()
        assertEquals("look_around", r3.kind)
        assertEquals("", r3.label)
        assertEquals("No new alerts.", r3.body)

        assertTrue(BotMessage(id = "b1", kind = "blocked", senderId = "tg:42", text = "hi", connectorKind = "telegram").canApproveSender)
        assertFalse(BotMessage(id = "b2", kind = "blocked", senderId = "tg:0", text = "hi", connectorKind = "telegram").canApproveSender)
        assertFalse(BotMessage(id = "b3", kind = "blocked", senderId = "hook-1", text = "hi", connectorKind = "webhook").canApproveSender)

        val bot = BotModel(
            id = "bot-1",
            name = "Alpha",
            slug = "alpha",
            whoCanAsk = listOf(BotAllowedUser("42", "42", "Member", "Telegram", "telegram"))
        )
        assertTrue(bot.isSenderAllowed("telegram", "tg:42"))
        assertFalse(bot.isSenderAllowed("feishu", "ou_999"))
    }

    @Test
    fun liveClientDecodesV040WireFieldsAndCallsNewEndpoints() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val baseUrl = server.url("/").toString().trimEnd('/')
            val client = LiveCoveServeClient(
                PairedHostCredentials(baseUrl, "tok-1", "dev-1", "Synth"),
                httpClient = OkHttpClient()
            )
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {
                      "modes": {"b1::opencode": [{"ID": "plan", "Label": "Plan Mode", "Danger": false}]},
                      "connector_status": {"b1:telegram": "connection error"},
                      "bots": [{
                        "id": "b1", "name": "Whale", "slug": "whale", "provider": "opencode",
                        "automations": [{"id": "a1", "trigger": "Schedule", "title": "Ping", "schedule": "0 9 * * *", "silent_when_ok": true, "enabled": true}],
                        "chats": [{"id": "c1", "title": "Home", "messages": [
                          {"id": "m1", "kind": "assistant", "trigger_kind": "automation", "trigger_label": "Ping", "text": "Done", "tool_calls": [{"id": "tc1", "label": "Bash", "command": "exit 1", "done": true, "failed": true}]},
                          {"id": "m2", "kind": "offer_create_bot", "text": "Create helper", "create_bot_offer": {"name": "Helper", "purpose": "QA", "avatar": "owl"}}
                        ]}]
                      }],
                      "goals": {"b1": {"mode": "suggest", "limit": 6, "goals": [{"id": "g1", "objective": "Watch", "status": "active", "skill": "Check logs first"}]}},
                      "groups": []
                    }
                    """.trimIndent()
                )
            )
            val snap = client.fetchBotsSnapshot()
            assertEquals("Plan Mode", snap.modes["b1::opencode"]?.firstOrNull()?.label)
            assertEquals("connection error", snap.connectorStatus["b1:telegram"])
            assertTrue(snap.bots[0].automations.first().silentWhenOK)
            assertTrue(snap.bots[0].chats[0].messages[0].toolCalls.first().failed)
            assertEquals("Helper", snap.bots[0].chats[0].messages[1].createBotOffer?.name)
            assertEquals("Check logs first", snap.goals["b1"]?.goals?.firstOrNull()?.skill)
            server.takeRequest()

            repeat(5) { server.enqueue(MockResponse().setResponseCode(200).setBody("""{"ok":true}""")) }
            server.enqueue(MockResponse().setResponseCode(201).setBody("""{"id":"a2","trigger":"Schedule","title":"Nightly","schedule":"0 0 * * *","silent_when_ok":true,"enabled":true}"""))

            client.allowBlockedBotSender("b1", "blk-1")
            client.addBotAllowedUser("b1", BotAllowedUser("tg:9", "SynthUser", "Member", "Telegram", "telegram"))
            client.keepOnlyBotOwner("b1")
            client.updateBotMemory("b1", "mem-1", "Updated fact")
            client.deleteBotAutomation("b1", "a2")
            client.addBotAutomation("b1", BotAutomationDraft("Nightly", "Check", schedule = "0 0 * * *", silentWhenOK = true))

            assertEquals("/api/v1/bots/b1/allow-blocked", server.takeRequest().path)
            assertEquals("/api/v1/bots/b1/allowed-users", server.takeRequest().path)
            assertEquals("/api/v1/bots/b1/keep-only-owner", server.takeRequest().path)
            assertEquals("/api/v1/bots/b1/memory/mem-1", server.takeRequest().path)
            assertEquals("/api/v1/bots/b1/automations/a2", server.takeRequest().path)
            assertEquals("/api/v1/bots/b1/automations", server.takeRequest().path)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun storeNotifiesOnNewlyArrivedBotNeedsYouItem() = runTest {
        val notified = mutableListOf<Pair<String, String>>()
        val fakeNotifier = object : CoveNotifier {
            override fun hasPermission() = true
            override fun notify(id: Int, title: String, body: String, threadId: String?) {
                notified += title to body
            }
        }
        val backend = SyntheticBotsBackend()
        val store = CoveStore(
            client = backend,
            authenticator = StubBiometrics(),
            notifier = fakeNotifier,
            l10nFactory = ::l10nFactory,
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher(testScheduler))
        )

        // Initial snapshot populates baseline without spamming notifications
        store.refreshBotsSnapshot(silent = true)
        assertTrue(notified.isEmpty())

        // Subsequent SSE refresh with a newly arrived Needs You item triggers local notification
        val newItem = BotItem(id = "item-2", num = 8, botId = "bot-1", status = "needs_you", kind = "approval", title = "Deploy staging")
        backend.snapshot = backend.snapshot.copy(
            bots = backend.snapshot.bots.map { b ->
                if (b.id != "bot-1") b else b.copy(items = b.items + newItem)
            }
        )
        store.refreshBotsSnapshot(silent = true)
        assertEquals(1, notified.size)
        assertTrue(notified[0].first.contains("Alpha Bot"))
        assertEquals("Deploy staging", notified[0].second)
    }

    @Test
    fun diffBuilderMarksTruncationForInputAndOutputCaps() {
        val dir = listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }
        val en = CoveL10n.fromDirectory(dir, AppLanguage.EN)
        val zh = CoveL10n.fromDirectory(dir, AppLanguage.ZH_HANS)

        // Input cap: >300 lines
        val bigOld = (1..350).joinToString("\n") { "line-$it" }
        val bigNew = (1..320).joinToString("\n") { "line-$it" }
        val inputTrunc = BotDiffBuilder.buildDiffFile("big.kt", "src/big.kt", "M", bigOld, bigNew, en)
        assertFalse(inputTrunc.hunkHeader.contains("truncated"))
        assertEquals("@@ -1,300 +1,300 @@", inputTrunc.hunkHeader)
        assertEquals(en.tf("bots.diffTruncated", mapOf("shown" to "300", "total" to "350")), inputTrunc.lines.last().text)

        val inputTruncZh = BotDiffBuilder.buildDiffFile("big.kt", "src/big.kt", "M", bigOld, bigNew, zh)
        assertFalse(inputTruncZh.hunkHeader.contains("truncated"))
        assertEquals(zh.tf("bots.diffTruncated", mapOf("shown" to "300", "total" to "350")), inputTruncZh.lines.last().text)

        // Output cap: <=300 old & <=300 new totally different lines -> 400 emitted + truncation marker
        val oldDisjoint = (1..250).joinToString("\n") { "old-$it" }
        val newDisjoint = (1..250).joinToString("\n") { "new-$it" }
        val outTrunc = BotDiffBuilder.buildDiffFile("out.kt", "src/out.kt", "M", oldDisjoint, newDisjoint, en)
        assertEquals(BotDiffBuilder.MAX_OUTPUT_LINES + 1, outTrunc.lines.size)
        assertEquals(en.tf("bots.diffTruncated", mapOf("shown" to "400", "total" to "500")), outTrunc.lines.last().text)
        assertFalse(outTrunc.hunkHeader.contains("truncated"))
    }

    @Test
    fun botLaneKeyPreventsDelimiterCollisionsAndDraftsAreIsolated() = runTest {
        val k1 = BotLaneKey("a::b", "c")
        val k2 = BotLaneKey("a", "b::c")
        assertNotEquals(k1, k2)

        val backend = SyntheticBotsBackend()
        val store = CoveStore(
            client = backend,
            authenticator = StubBiometrics(),
            l10nFactory = ::l10nFactory,
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher(testScheduler))
        )
        store.setBotChatDraft("a::b", "c", "first")
        store.setBotChatDraft("a", "b::c", "second")
        assertEquals("first", store.state.value.botChatDraft("a::b", "c"))
        assertEquals("second", store.state.value.botChatDraft("a", "b::c"))
    }

    @Test
    fun botsStoreFormatsRemoteErrorsWithActiveLocale() = runTest {
        val dir = listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }
        val backend = SyntheticBotsBackend()
        val failingClient = object : CoveBackendClient by backend {
            override suspend fun fetchBotsSnapshot(): BotsSnapshot {
                throw CoveRemoteException.HttpError(502, "Bad gateway")
            }
            override suspend fun sendBotChatMessage(botId: String, chatId: String, text: String) {
                throw CoveRemoteException.Unauthorized()
            }
            override suspend fun sendBotChatMessageWithAttachments(
                botId: String,
                chatId: String,
                text: String,
                attachments: List<ComposerChip>
            ) {
                throw CoveRemoteException.Unauthorized()
            }
        }
        val store = CoveStore(
            client = failingClient,
            authenticator = StubBiometrics(),
            l10nFactory = { lang -> CoveL10n.fromDirectory(dir, lang) },
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher(testScheduler))
        )
        store.setLanguage(AppLanguage.ZH_HANS)

        store.refreshBotsSnapshot(silent = false)
        assertEquals(
            store.l10n.tf("error.httpError", mapOf("code" to "502", "body" to "Bad gateway")),
            store.state.value.toast?.subtitle
        )

        store.sendBotChatMessage("bot-1", "ch-1", "ping")
        assertEquals(store.l10n.t("error.unauthorized"), store.state.value.toast?.subtitle)
    }

    @Test
    fun botDraftsAreIsolatedAndSendFailuresRollBack() = runTest {
        val backend = SyntheticBotsBackend()
        val failingClient = object : CoveBackendClient by backend {
            override suspend fun sendBotChatMessage(botId: String, chatId: String, text: String) {
                throw CoveRemoteException.HttpError(500, "chat failed")
            }
            override suspend fun sendBotChatMessageWithAttachments(
                botId: String,
                chatId: String,
                text: String,
                attachments: List<ComposerChip>
            ) {
                throw CoveRemoteException.HttpError(500, "chat failed")
            }
            override suspend fun sendBotGroupMessage(groupId: String, text: String) {
                throw CoveRemoteException.HttpError(500, "group failed")
            }
            override suspend fun sendBotGroupMessageWithAttachments(
                groupId: String,
                text: String,
                attachments: List<ComposerChip>
            ) {
                throw CoveRemoteException.HttpError(500, "group failed")
            }
            override suspend fun sendBotWorkerMessage(botId: String, workerId: String, text: String) {
                throw CoveRemoteException.HttpError(500, "worker failed")
            }
            override suspend fun sendBotWorkerMessageWithAttachments(
                botId: String,
                workerId: String,
                text: String,
                attachments: List<ComposerChip>
            ) {
                throw CoveRemoteException.HttpError(500, "worker failed")
            }
        }
        val store = CoveStore(
            client = failingClient,
            authenticator = StubBiometrics(),
            l10nFactory = ::l10nFactory,
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher(testScheduler))
        )
        store.refreshBotsSnapshot(silent = true)

        // Draft isolation across bot chats
        store.setBotChatDraft("bot-1", "ch-1", "lane 1 draft")
        store.setBotChatDraft("bot-1", "ch-2", "lane 2 draft")
        store.setBotGroupDraft("grp-1", "group draft")
        store.setBotWorkerDraft("bot-1", "wk-1", "worker draft")
        assertEquals("lane 1 draft", store.state.value.botChatDraft("bot-1", "ch-1"))
        assertEquals("lane 2 draft", store.state.value.botChatDraft("bot-1", "ch-2"))
        assertEquals("group draft", store.state.value.botGroupDraft("grp-1"))
        assertEquals("worker draft", store.state.value.botWorkerDraft("bot-1", "wk-1"))

        val beforeChatCount = store.state.value.bot("bot-1")!!.chats.first { it.id == "ch-1" }.messages.size
        store.sendBotChatMessage("bot-1", "ch-1", "lane 1 draft")
        assertEquals("lane 1 draft", store.state.value.botChatDraft("bot-1", "ch-1"))
        assertEquals(beforeChatCount, store.state.value.bot("bot-1")!!.chats.first { it.id == "ch-1" }.messages.size)
        assertNotNull(store.state.value.toast)

        val beforeGroupCount = store.state.value.botGroup("grp-1")!!.messages.size
        store.sendBotGroupMessage("grp-1", "group draft")
        assertEquals("group draft", store.state.value.botGroupDraft("grp-1"))
        assertEquals(beforeGroupCount, store.state.value.botGroup("grp-1")!!.messages.size)

        store.sendBotWorkerMessage("bot-1", "wk-1", "worker draft")
        assertEquals("worker draft", store.state.value.botWorkerDraft("bot-1", "wk-1"))
    }

    @Test
    fun resolveBotItemIsFailSafeOnBiometricsAndRollsBackOnError() = runTest {
        val backend = SyntheticBotsBackend()
        val bio = StubBiometrics(approve = false)
        val failingClient = object : CoveBackendClient by backend {
            override suspend fun resolveBotItem(botId: String, itemId: String, decision: String) {
                throw CoveRemoteException.HttpError(500, "resolve failed")
            }
        }
        val store = CoveStore(
            client = failingClient,
            authenticator = bio,
            l10nFactory = ::l10nFactory,
            scope = CoroutineScope(SupervisorJob() + UnconfinedTestDispatcher(testScheduler))
        )
        store.refreshBotsSnapshot(silent = true)
        val originalItem = store.state.value.bot("bot-1")!!.items.first()

        // Localized / unknown decisions MUST require biometrics (fail-safe)
        store.resolveBotItem("bot-1", "item-1", "拒绝")
        store.resolveBotItem("bot-1", "item-1", "取消")
        store.resolveBotItem("bot-1", "item-1", "暂缓")
        store.resolveBotItem("bot-1", "item-1", "Approve later")
        assertEquals(4, bio.calls)
        assertEquals(originalItem, store.state.value.bot("bot-1")!!.items.first())

        // Exact semantic denial skips biometrics and rolls back on failure with toast
        store.resolveBotItem("bot-1", "item-1", "DENIED")
        assertEquals(4, bio.calls)
        assertEquals(originalItem, store.state.value.bot("bot-1")!!.items.first())
        assertNotNull(store.state.value.toast)
    }

    @Test
    fun updateBotAutomationSendsFullOverwritePayload() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val baseUrl = server.url("/").toString().trimEnd('/')
            val client = LiveCoveServeClient(
                PairedHostCredentials(baseUrl, "tok-1", "dev-1", "Synth"),
                httpClient = OkHttpClient()
            )

            // 1. Clearing fields must explicitly send all overwritten keys so host PATCH clears them
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """{"id":"a1","trigger":"Schedule","title":"Morning","prompt":"Run","schedule":"0 9 * * *","cron":"","precheck":"","silent_when_ok":false,"once":false,"event_source":"","event_filter":"","enabled":true}"""
                )
            )
            val cleared = client.updateBotAutomation(
                "b1",
                "a1",
                BotAutomationDraft(
                    title = "Morning",
                    prompt = "Run",
                    trigger = "Schedule",
                    schedule = "0 9 * * *",
                    cronExpr = "",
                    precheck = "",
                    silentWhenOK = false,
                    once = false,
                    runAt = "",
                    eventSource = "",
                    eventFilter = ""
                )
            )
            assertEquals("a1", cleared.id)
            assertFalse(cleared.once)
            assertFalse(cleared.silentWhenOK)

            val req1 = server.takeRequest()
            assertEquals("PATCH", req1.method)
            assertEquals("/api/v1/bots/b1/automations/a1", req1.path)
            val body1 = req1.body.readUtf8()
            assertTrue(body1.contains("\"precheck\":\"\""))
            assertTrue(body1.contains("\"silent_when_ok\":false"))
            assertTrue(body1.contains("\"once\":false"))
            assertTrue(body1.contains("\"run_at\":null"))
            assertTrue(body1.contains("\"cron\":\"\""))
            assertTrue(body1.contains("\"event_source\":\"\""))
            assertTrue(body1.contains("\"event_filter\":\"\""))

            // 2. Populated event/once fields are encoded and decoded back into BotAutomation
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """{"id":"a2","trigger":"Once","title":"Release","prompt":"Ship","schedule":"","once":true,"run_at":"2026-12-25T09:00:00Z","event_source":"github.ci_failed","event_filter":"org/repo","precheck":"git status","silent_when_ok":true,"enabled":true}"""
                )
            )
            val updated = client.updateBotAutomation(
                "b1",
                "a2",
                BotAutomationDraft(
                    title = "Release",
                    prompt = "Ship",
                    trigger = "Once",
                    schedule = "",
                    cronExpr = "",
                    precheck = "git status",
                    silentWhenOK = true,
                    once = true,
                    runAt = "2026-12-25T09:00:00Z",
                    eventSource = "github.ci_failed",
                    eventFilter = "org/repo"
                )
            )
            assertTrue(updated.once)
            assertEquals("2026-12-25T09:00:00Z", updated.runAt)
            assertEquals("github.ci_failed", updated.eventSource)
            assertEquals("org/repo", updated.eventFilter)
            assertEquals("git status", updated.precheck)
            assertTrue(updated.silentWhenOK)

            val req2 = server.takeRequest()
            val body2 = req2.body.readUtf8()
            assertTrue(body2.contains("\"once\":true"))
            assertTrue(body2.contains("\"run_at\":\"2026-12-25T09:00:00Z\""))
            assertTrue(body2.contains("\"event_source\":\"github.ci_failed\""))
            assertTrue(body2.contains("\"event_filter\":\"org/repo\""))
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun goalAnswerRequestSendsActionAnswerAndText() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val baseUrl = server.url("/").toString().trimEnd('/')
            val client = LiveCoveServeClient(
                PairedHostCredentials(baseUrl, "tok-1", "dev-1", "Synth"),
                httpClient = OkHttpClient()
            )
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {
                      "bots": [{"id": "b1", "name": "Alpha", "slug": "alpha"}],
                      "goals": {
                        "b1": {
                          "mode": "suggest",
                          "limit": 6,
                          "goals": [{
                            "id": "g1",
                            "objective": "Ship release",
                            "status": "active",
                            "ask": "Should I deploy v2?",
                            "answer": "Wait for green CI"
                          }]
                        }
                      },
                      "groups": []
                    }
                    """.trimIndent()
                )
            )
            val snap = client.fetchBotsSnapshot()
            val goal = snap.goals["b1"]!!.goals.first()
            assertEquals("Should I deploy v2?", goal.ask)
            assertEquals("Wait for green CI", goal.answer)
            server.takeRequest()

            server.enqueue(MockResponse().setResponseCode(200).setBody("""{}"""))
            client.changeBotGoal("b1", BotGoalChange(action = "answer", id = "g1", text = "Proceed with v2"))
            val req = server.takeRequest()
            assertEquals("POST", req.method)
            assertEquals("/api/v1/bots/b1/goals", req.path)
            val body = req.body.readUtf8()
            assertTrue(body.contains("\"action\":\"answer\""))
            assertTrue(body.contains("\"id\":\"g1\""))
            assertTrue(body.contains("\"text\":\"Proceed with v2\""))
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun connectorStatusLookupPrefersInstanceIdWithFallback() {
        val state = CoveUiState(
            botConnectorStatus = mapOf(
                "b1:mcp_2" to "error: timeout",
                "b1:tg-main" to "connected",
                "b1:telegram" to "retrying",
                "b1:mcp" to "connected",
                "b1:discord" to "   "
            )
        )
        assertEquals("error: timeout", state.connectorStatusMessage("b1", "mcp", "mcp_2"))
        assertEquals("connected", state.connectorStatusMessage("b1", "mcp", "mcp-3"))
        assertEquals("connected", state.connectorStatusMessage("b1", "mcp"))
        assertEquals("connected", state.connectorStatusMessage("b1", "telegram", "tg-main"))
        assertEquals("retrying", state.connectorStatusMessage("b1", "telegram", ""))
        assertNull(state.connectorStatusMessage("b1", "discord", ""))
        assertNull(state.connectorStatusMessage("b1", "slack", ""))
    }

    @Test
    fun goalAwaitsAnswerOnlyWhileOpenAndUnanswered() {
        val open = BotGoal(id = "g1", objective = "Ship release", status = "active", ask = "Deploy?")
        assertTrue(open.awaitsAnswer)
        assertTrue(open.copy(status = "paused").awaitsAnswer)
        assertFalse(open.copy(answer = "Yes").awaitsAnswer)
        assertFalse(open.copy(status = "stopped").awaitsAnswer)
        assertFalse(open.copy(status = "done").awaitsAnswer)
        assertFalse(open.copy(ask = "").awaitsAnswer)
        assertTrue(open.copy(status = "stopped").isClosed)
        assertFalse(open.isClosed)
    }

    @Test
    fun configureAndRemoveConnectorIncludeInstanceId() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val baseUrl = server.url("/").toString().trimEnd('/')
            val client = LiveCoveServeClient(
                PairedHostCredentials(baseUrl, "tok-1", "dev-1", "Synth"),
                httpClient = OkHttpClient()
            )
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {
                      "bots": [{
                        "id": "b1", "name": "Alpha", "slug": "alpha",
                        "connectors": [{"id": "mcp-2", "kind": "mcp", "enabled": true, "target": "https://example.test", "settings": {"name": "Linear MCP"}}]
                      }],
                      "groups": []
                    }
                    """.trimIndent()
                )
            )
            val snap = client.fetchBotsSnapshot()
            val conn = snap.bots.first().connectors.first()
            assertEquals("mcp-2", conn.instanceId)
            assertEquals("mcp-2", conn.id)
            assertEquals("Linear MCP", conn.displayName)
            server.takeRequest()

            server.enqueue(MockResponse().setResponseCode(200).setBody("""{}"""))
            client.configureBotConnector("b1", conn, secret = "s3cr3t")
            val cfgReq = server.takeRequest()
            assertEquals("POST", cfgReq.method)
            assertEquals("/api/v1/bots/b1/connectors", cfgReq.path)
            val cfgBody = cfgReq.body.readUtf8()
            assertTrue(cfgBody.contains("\"id\":\"mcp-2\""))
            assertTrue(cfgBody.contains("\"secret\":\"s3cr3t\""))

            server.enqueue(MockResponse().setResponseCode(200).setBody("""{"removed":"mcp","id":"mcp-2"}"""))
            client.removeBotConnector("b1", "mcp", "mcp-2")
            val delReq = server.takeRequest()
            assertEquals("DELETE", delReq.method)
            assertEquals("/api/v1/bots/b1/connectors/mcp?id=mcp-2", delReq.path)
        } finally {
            server.shutdown()
        }
    }
}
