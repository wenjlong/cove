package dev.cove.mobile

import dev.cove.mobile.data.LiveCoveServeClient
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.AgentProvider
import dev.cove.mobile.model.PairedHostCredentials
import dev.cove.mobile.model.SlashCommand
import dev.cove.mobile.model.effectiveSlashCommands
import dev.cove.mobile.model.filterSlashCommands
import dev.cove.mobile.ui.components.slashCommandDescription
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

private fun slashLocalesDir(): File =
    listOf(File("src/main/assets/locales"), File("app/src/main/assets/locales")).first { it.isDirectory }

class NewTaskSlashCommandTests {
    @Test
    fun effectiveSlashCommandsMatchesProviderBuiltins() {
        val codex = effectiveSlashCommands(AgentProvider.CODEX)
        assertEquals(listOf("goal", "compact", "review"), codex.map { it.name })
        assertEquals(listOf("goal", "compact", "review"), codex.map { it.builtin })

        val claude = effectiveSlashCommands(AgentProvider.CLAUDE)
        assertEquals(listOf("compact", "review"), claude.map { it.name })

        val pi = effectiveSlashCommands(AgentProvider.PI)
        assertEquals(listOf("compact", "review"), pi.map { it.name })

        val openCode = effectiveSlashCommands(AgentProvider.OPENCODE)
        assertEquals(listOf("review"), openCode.map { it.name })
    }

    @Test
    fun effectiveSlashCommandsPreservesNativeAdvertisedAndDedupes() {
        val codex = effectiveSlashCommands(
            AgentProvider.CODEX,
            listOf(
                SlashCommand(name = "review", description = "Native review"),
                SlashCommand(name = "/deploy", description = "Deploy preview"),
                SlashCommand(name = "DEPLOY", description = "Duplicate")
            )
        )
        assertEquals(listOf("goal", "review", "deploy", "compact"), codex.map { it.name })
        val review = codex.first { it.name == "review" }
        assertEquals("", review.builtin)
        assertEquals("Native review", review.description)
    }

    @Test
    fun newTaskSlashFilterAndLocalizedDescriptionsWork() {
        val l10n = CoveL10n.fromDirectory(slashLocalesDir(), dev.cove.mobile.model.AppLanguage.EN)
        val codex = effectiveSlashCommands(AgentProvider.CODEX)

        assertEquals(listOf("goal", "compact", "review"), filterSlashCommands(codex, "/").map { it.name })
        assertEquals(listOf("review"), filterSlashCommands(codex, "/re").map { it.name })
        assertTrue(filterSlashCommands(codex, "/review arg").isEmpty())
        assertTrue(slashCommandDescription(codex.first { it.name == "review" }, l10n).isNotBlank())
        assertTrue(slashCommandDescription(codex.first { it.name == "compact" }, l10n).isNotBlank())
        assertTrue(slashCommandDescription(codex.first { it.name == "goal" }, l10n).isNotBlank())
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test
    fun snapshotDecodesCachedAgentAvailableCommands() = runTest {
        val server = MockWebServer()
        server.start()
        try {
            val client = LiveCoveServeClient(PairedHostCredentials(server.url("/").toString(), "tok", "dev", "Mock"))
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """
                    {
                      "host": {"name": "Host", "online": true},
                      "repos": [],
                      "agents": [
                        {
                          "id": "codex", "name": "Codex", "label": "Codex",
                          "enabled": true, "installed": true,
                          "available_commands": [
                            {"Name": "deploy", "Description": "Deploy preview"},
                            {"Name": "skill:ship", "Description": "Ship it", "trigger": "@"}
                          ]
                        }
                      ],
                      "threads": [],
                      "approvals": []
                    }
                    """.trimIndent()
                )
            )
            val snap = client.fetchSnapshot(false)
            val codex = snap.agents.first { it.provider == AgentProvider.CODEX }
            assertEquals(listOf("deploy", "skill:ship"), codex.availableCommands.map { it.name })
            val merged = effectiveSlashCommands(codex.provider, codex.availableCommands)
            assertEquals(listOf("goal", "deploy", "skill:ship", "compact", "review"), merged.map { it.name })
        } finally {
            server.shutdown()
        }
    }
}
