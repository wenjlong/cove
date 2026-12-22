package dev.cove.mobile.model

import dev.cove.mobile.i18n.CoveL10n
import java.util.UUID

data class BotLaneKey(val botId: String, val laneId: String)

enum class BotsFilter { ALL, NEEDS_YOU, RUNNING }

enum class BotDetailTab { CHAT, WORK, CONFIG }

enum class BotConfigSection { CONNECTORS, MEMORY, SECURITY }

enum class BotMemoryFileTab(val fileName: String) {
    MEMORY("MEMORY.md"),
    SOUL("SOUL.md"),
    HEARTBEAT("HEARTBEAT.md")
}

enum class BotWorkerTab { DIFF, CHAT }

sealed interface BotRoute {
    data class Bot(
        val id: String,
        val initialTab: BotDetailTab = BotDetailTab.CHAT,
        val initialChatId: String? = null
    ) : BotRoute

    data class Group(val id: String) : BotRoute

    data class Worker(
        val botId: String,
        val workerId: String,
        val initialTab: BotWorkerTab = BotWorkerTab.DIFF
    ) : BotRoute
}

data class BotAllowedUser(
    val id: String,
    val name: String,
    val role: String,
    val source: String,
    val channel: String = ""
)

data class BotMemoryEntry(
    val id: String,
    val date: String,
    val fact: String
)

data class BotItem(
    val id: String,
    val num: Int,
    val botId: String,
    val status: String, // "needs_you" | "waiting" | "in_progress" | "closed"
    val kind: String, // "approval" | "decision"
    val assignee: String = "",
    val title: String,
    val detail: String = "",
    val origin: String = "",
    val waitReason: String = "",
    val suggestions: List<String> = emptyList(),
    val resolved: String = "",
    val chatId: String = "",
    val workerId: String = "",
    val createdAtText: String = ""
) {
    val isPendingNeedsYou: Boolean
        get() = status == "needs_you" && resolved.isEmpty()
}

data class BotPermissionOption(
    val id: String,
    val label: String = "",
    val description: String = "",
    val labelKey: String = "",
    val descKey: String = "",
    val danger: Boolean = false,
    val current: Boolean = false
)

data class BotAutomation(
    val id: String,
    val trigger: String,
    val title: String,
    val prompt: String = "",
    val schedule: String,
    val cronExpr: String = "",
    val precheck: String = "",
    val silentWhenOK: Boolean = false,
    val enabled: Boolean,
    val lastRun: String = "",
    val once: Boolean = false,
    val runAt: String = "",
    val eventSource: String = "",
    val eventFilter: String = ""
)

data class BotAutomationDraft(
    val title: String,
    val prompt: String,
    val trigger: String = "Schedule",
    val schedule: String = "",
    val cronExpr: String = "",
    val precheck: String = "",
    val silentWhenOK: Boolean = false,
    val once: Boolean = false,
    val runAt: String = "",
    val eventSource: String = "",
    val eventFilter: String = ""
)

data class BotActivityEntry(
    val id: String,
    val timeText: String,
    val trigger: String,
    val summary: String,
    val status: String // "ok" | "warn" | "error"
)

data class BotConnector(
    val kind: String,
    val enabled: Boolean,
    val target: String = "",
    val workspace: String = "",
    val hookId: String = "",
    val secretRef: String = "",
    val settings: Map<String, String> = emptyMap(),
    val instanceId: String = ""
) {
    val id: String get() = instanceId.ifEmpty { "$kind-$hookId-$target" }

    companion object {
        val knownKinds = listOf(
            "feishu", "telegram", "slack", "discord", "webhook",
            "github", "gitlab", "linear", "atlassian", "notion", "clickup",
            "sentry", "datadog", "posthog",
            "vercel", "cloudflare", "supabase", "neon", "netlify", "context7",
            "google", "intercom", "zendesk", "composio", "mcp"
        )
    }

    val displayName: String
        get() = when (kind.lowercase()) {
            "github" -> "GitHub"
            "vercel" -> "Vercel"
            "cloudflare" -> "Cloudflare"
            "supabase" -> "Supabase"
            "neon" -> "Neon"
            "netlify" -> "Netlify"
            "gitlab" -> "GitLab"
            "context7" -> "Context7"
            "slack" -> "Slack"
            "sentry" -> "Sentry"
            "datadog" -> "Datadog"
            "posthog" -> "PostHog"
            "linear" -> "Linear"
            "atlassian" -> "Atlassian"
            "notion" -> "Notion"
            "clickup" -> "ClickUp"
            "feishu" -> "Feishu / Lark"
            "telegram" -> "Telegram"
            "discord" -> "Discord"
            "google" -> "Google"
            "intercom" -> "Intercom"
            "zendesk" -> "Zendesk"
            "composio" -> "Composio"
            "webhook" -> "Webhook"
            "mcp" -> settings["name"] ?: "Custom MCP"
            else -> kind.replaceFirstChar { it.uppercase() }
        }

    val shortMonogram: String
        get() = when (kind.lowercase()) {
            "github" -> "GH"
            "feishu" -> "FS"
            "telegram" -> "TG"
            "slack" -> "SL"
            "discord" -> "DC"
            "linear" -> "LN"
            "sentry" -> "SE"
            "webhook" -> "WH"
            "mcp" -> "MC"
            else -> kind.take(2).uppercase()
        }

    val isChannelKind: Boolean
        get() = kind.lowercase() in setOf("feishu", "telegram", "slack", "discord", "webhook")
}

data class BotToolCall(
    val id: String = UUID.randomUUID().toString(),
    val label: String,
    val command: String = "",
    val done: Boolean = false,
    val failed: Boolean = false
)

data class BotCreateOffer(
    val name: String,
    val purpose: String = "",
    val templateId: String = "",
    val provider: String = "",
    val model: String = "",
    val avatar: String = "",
    val allowedRepos: List<String> = emptyList(),
    val createdBotId: String = ""
)

data class BotResolvedTrigger(
    val kind: String,
    val label: String,
    val body: String
)

data class BotAttachment(
    val index: Int = 0,
    val name: String,
    val size: Long = 0L,
    val mimeType: String = "",
    val isImage: Boolean = false,
    val url: String = ""
) {
    val fileExtension: String
        get() = name.substringAfterLast('.', "").lowercase()

    val isPdf: Boolean
        get() = fileExtension == "pdf" || mimeType.equals("application/pdf", ignoreCase = true)

    fun formattedSize(): String? {
        if (size <= 0L) return null
        return when {
            size < 1024L -> "$size B"
            size < 1024L * 1024L -> String.format(java.util.Locale.US, "%.1f KB", size / 1024.0)
            else -> String.format(java.util.Locale.US, "%.1f MB", size / (1024.0 * 1024.0))
        }
    }

    fun asChatFile(): ChatFile = ChatFile(
        id = "bot-attachment-$index-${name.hashCode()}",
        name = name.ifBlank { "attachment" },
        path = null,
        size = size.takeIf { it > 0L },
        mimeType = mimeType.ifBlank { null },
        attached = true
    )
}

data class BotMessage(
    val id: String = UUID.randomUUID().toString(),
    val kind: String, // "user" | "assistant" | "origin" | "blocked" | "offer_connect" | "offer_create_bot"
    val triggerKind: String = "",
    val triggerLabel: String = "",
    val sender: String = "",
    val senderId: String = "",
    val botId: String = "",
    val channel: String = "",
    val authStatus: String = "",
    val text: String,
    val thinking: String = "",
    val toolCalls: List<BotToolCall> = emptyList(),
    val durationMs: Long = 0L,
    val streaming: Boolean = false,
    val failed: Boolean = false,
    val connectorId: String = "",
    val connectorKind: String = "",
    val offerStatus: String = "",
    val createBotOffer: BotCreateOffer? = null,
    val workerRef: String = "",
    val itemRef: String = "",
    val timeText: String = "",
    val attachmentMeta: List<BotAttachment> = emptyList()
) {
    val imageAttachments: List<BotAttachment>
        get() = attachmentMeta.filter { it.isImage }

    val fileAttachments: List<BotAttachment>
        get() = attachmentMeta.filterNot { it.isImage }

    val durationLabel: String
        get() = when {
            durationMs <= 0L -> ""
            durationMs < 1000L -> "${durationMs}ms"
            else -> String.format("%.1fs", durationMs / 1000.0)
        }

    val resolvedOfferKind: String
        get() = connectorKind.ifEmpty { connectorId.trim().lowercase() }

    /** Mirrors `bots.BotMessage.CanApproveSender` in Go. */
    val canApproveSender: Boolean
        get() {
            if (kind != "blocked" || senderId.isEmpty() || senderId == "owner" || senderId == "stranger") return false
            return when (connectorKind.lowercase()) {
                "feishu" -> true
                "telegram" -> senderId.startsWith("tg:") && senderId != "tg:0"
                else -> false
            }
        }

    /** Mirrors `bots.BotMessage.ResolveTrigger` in Go, including legacy `**[Label]**` stripping. */
    fun resolvedTrigger(): BotResolvedTrigger {
        val trimmedLabel = triggerLabel.trim()
        if (triggerKind.isNotEmpty() || trimmedLabel.isNotEmpty()) {
            val k = triggerKind.ifEmpty { if (id.startsWith("look-")) "look_around" else "automation" }
            val lbl = if (k == "look_around" && trimmedLabel.equals("Look around", ignoreCase = true)) "" else trimmedLabel
            return BotResolvedTrigger(k, lbl, text)
        }
        if (kind.isNotEmpty() && kind != "assistant") return BotResolvedTrigger("", "", text)
        val isAuto = id.startsWith("auto-")
        val isLook = id.startsWith("look-")
        if (!isAuto && !isLook) return BotResolvedTrigger("", "", text)
        val trimmed = text.trimStart('\r', '\n')
        if (!trimmed.startsWith("**[")) return BotResolvedTrigger("", "", text)
        val rest = trimmed.removePrefix("**[")
        val end = rest.indexOf("]**")
        if (end <= 0) return BotResolvedTrigger("", "", text)
        val rawLabel = rest.substring(0, end)
        if ('\n' in rawLabel || '\r' in rawLabel) return BotResolvedTrigger("", "", text)
        val after = rest.substring(end + 3)
        if (after.isNotEmpty() && after[0] != '\n' && after[0] != '\r') return BotResolvedTrigger("", "", text)
        val cleanLabel = rawLabel.trim()
        val body = after.trimStart('\r', '\n')
        return if (isLook) {
            BotResolvedTrigger("look_around", if (cleanLabel.equals("Look around", ignoreCase = true)) "" else cleanLabel, body)
        } else {
            BotResolvedTrigger("automation", cleanLabel, body)
        }
    }
}

data class BotChat(
    val id: String,
    val title: String,
    val origin: String = "Home",
    val channelLabel: String = "",
    val sessionId: String = "",
    val messages: List<BotMessage> = emptyList(),
    val updatedAtText: String = ""
)

data class BotWorker(
    val id: String,
    val botId: String,
    val chatId: String = "",
    val repoName: String,
    val branch: String,
    val title: String,
    val agentLabel: String = "",
    val status: String = "running",
    val added: Int = 0,
    val removed: Int = 0,
    val filesCount: Int = 0,
    val summary: String = "",
    val messages: List<BotMessage> = emptyList(),
    val updatedAtText: String = ""
)

data class BotGoalEntry(
    val id: String = UUID.randomUUID().toString(),
    val atText: String = "",
    val plan: String = "",
    val progress: String = "",
    val finding: String = ""
)

data class BotGoal(
    val id: String,
    val objective: String,
    val status: String = "active",
    val helper: String = "",
    val runId: String = "",
    val error: String = "",
    val skill: String = "",
    val ask: String = "",
    val answer: String = "",
    val journal: List<BotGoalEntry> = emptyList()
) {
    val isClosed: Boolean get() = status == "stopped" || status == "done"
    val awaitsAnswer: Boolean get() = ask.isNotEmpty() && answer.isEmpty() && !isClosed
}

data class BotGoalBoard(
    val mode: String = "suggest",
    val limit: Int = 6,
    val day: String = "",
    val used: Int = 0,
    val goals: List<BotGoal> = emptyList()
)

data class BotModel(
    val id: String,
    val name: String,
    val slug: String,
    val avatar: String = "whale",
    val purpose: String = "",
    val paused: Boolean = false,
    val provider: String = "claude",
    val model: String = "",
    val effort: String = "",
    val permissionMode: String = "Ask for approval",
    val allowedRepos: List<String> = emptyList(),
    val abilities: List<String> = emptyList(),
    val tidyUp: Boolean = true,
    val lookAround: Boolean = false,
    val autoMemory: Boolean = true,
    val whoCanAsk: List<BotAllowedUser> = emptyList(),
    val connectors: List<BotConnector> = emptyList(),
    val automations: List<BotAutomation> = emptyList(),
    val items: List<BotItem> = emptyList(),
    val chats: List<BotChat> = emptyList(),
    val workers: List<BotWorker> = emptyList(),
    val memories: List<BotMemoryEntry> = emptyList(),
    val activity: List<BotActivityEntry> = emptyList(),
    val soul: String = "",
    val heartbeat: String = "",
    val updatedAtText: String = ""
) {
    val pendingItems: List<BotItem> get() = items.filter { it.isPendingNeedsYou }
    val enabledChannelCount: Int get() = connectors.count { it.enabled && it.isChannelKind }
    val providerEnum: AgentProvider get() = AgentProvider.fromApiId(provider)

    val latestPreviewText: String
        get() {
            val msg = chats.firstOrNull()?.messages?.lastOrNull {
                (it.kind == "assistant" || it.kind == "user") && it.text.isNotEmpty()
            }
            return msg?.text?.replace("**", "")?.replace("`", "")?.replace("\n", " ") ?: purpose
        }

    val latestTimeText: String
        get() = chats.firstOrNull()?.messages?.lastOrNull { it.timeText.isNotEmpty() }?.timeText ?: updatedAtText

    /** Mirrors `bots.CheckSender` in Go. */
    fun isSenderAllowed(channel: String, senderId: String, senderName: String = ""): Boolean {
        val wantId = senderId.trim().lowercase()
        val wantName = senderName.trim().lowercase()
        val wantChan = channel.trim().lowercase()
        if (wantId.isEmpty() && wantName.isEmpty()) return false
        for (u in whoCanAsk) {
            if (u.channel.isNotEmpty() && !u.channel.equals(wantChan, ignoreCase = true)) continue
            if (wantChan == "telegram" || wantChan == "feishu") {
                val rawId = senderId.trim()
                val legacy = u.channel.isEmpty() && !u.role.equals("owner", ignoreCase = true) && rawId == u.name &&
                    ((wantChan == "feishu" && rawId.startsWith("ou_")) || (wantChan == "telegram" && rawId.startsWith("tg:")))
                val bareTg = wantChan == "telegram" && wantId.startsWith("tg:") &&
                    (u.id.equals(wantId.removePrefix("tg:"), ignoreCase = true) || u.name.equals(wantId.removePrefix("tg:"), ignoreCase = true))
                if (u.id.equals(wantId, ignoreCase = true) || legacy || bareTg) return true
            } else {
                if ((wantId.isNotEmpty() && u.id.equals(wantId, ignoreCase = true)) ||
                    (wantName.isNotEmpty() && u.name.equals(wantName, ignoreCase = true))
                ) return true
            }
        }
        return false
    }
}

data class BotGroup(
    val id: String,
    val name: String,
    val memberBotIds: List<String>,
    val replyMode: String = "mention",
    val messages: List<BotMessage> = emptyList(),
    val updatedAtText: String = ""
)

data class BotsSnapshot(
    val bots: List<BotModel> = emptyList(),
    val groups: List<BotGroup> = emptyList(),
    val goals: Map<String, BotGoalBoard> = emptyMap(),
    val modes: Map<String, List<BotPermissionOption>> = emptyMap(),
    val connectorStatus: Map<String, String> = emptyMap(),
    val activeRuns: List<String> = emptyList(),
    val repos: List<String> = emptyList(),
    val eventSeq: Long = 0L
)

data class BotCreateDraft(
    val name: String = "",
    val purpose: String = "",
    val avatar: String = "otter",
    val templateId: String = "",
    val provider: AgentProvider = AgentProvider.CLAUDE,
    val model: String = "",
    val permissionMode: String = "Ask for approval",
    val allowedRepos: List<String> = emptyList()
)

data class BotPatchDraft(
    val soul: String? = null,
    val heartbeat: String? = null,
    val provider: String? = null,
    val model: String? = null,
    val permissionMode: String? = null,
    val avatar: String? = null,
    val allowedRepos: List<String>? = null,
    val toggleUpkeep: String? = null
)

data class BotGoalChange(
    val action: String,
    val id: String? = null,
    val objective: String? = null,
    val helper: String? = null,
    val mode: String? = null,
    val limit: Int? = null,
    val text: String? = null
)

data class BotPendingItemRef(
    val bot: BotModel,
    val item: BotItem
) {
    val id: String get() = "${bot.id}::${item.id}"
}

data class BotTemplatePreset(
    val id: String,
    val titleKey: String,
    val purposeKey: String,
    val avatar: String,
    val bgHex: String
) {
    companion object {
        val all = listOf(
            BotTemplatePreset("release", "bots.tpl.release", "bots.tpl.releaseDesc", "whale", "#CCFBF1"),
            BotTemplatePreset("review", "bots.tpl.review", "bots.tpl.reviewDesc", "owl", "#E0E7FF"),
            BotTemplatePreset("oncall", "bots.tpl.oncall", "bots.tpl.oncallDesc", "crab", "#FFEDD5"),
            BotTemplatePreset("custom", "bots.tpl.custom", "bots.tpl.customDesc", "otter", "#FEF3C7")
        )
    }
}

object BotAvatarSpec {
    val swatches = listOf(
        "#CFEAFE", "#CCFBF1", "#DCFCE7", "#FEF3C7", "#FFEDD5",
        "#FCE7F3", "#F3E8FF", "#E0E7FF", "#E2E8F0", "#1E293B"
    )

    val mascotIds = listOf(
        "whale", "owl", "crab", "penguin", "otter", "seal",
        "octopus", "starfish", "fox", "cat", "bear", "robot"
    )

    fun defaultBgHex(mascotId: String): String = when (mascotId) {
        "penguin" -> "#CFEAFE"
        "whale" -> "#CCFBF1"
        "otter" -> "#FEF3C7"
        "seal" -> "#E2E8F0"
        "octopus" -> "#F3E8FF"
        "owl" -> "#E0E7FF"
        "crab" -> "#FFEDD5"
        "starfish" -> "#FEF9C3"
        "fox" -> "#FFEDD5"
        "cat" -> "#FCE7F3"
        "bear" -> "#FDE68A"
        "robot" -> "#DBEAFE"
        else -> "#CCFBF1"
    }

    data class Parsed(
        val isBadge: Boolean,
        val mascotId: String,
        val badgeText: String,
        val bgHex: String
    )

    fun parse(raw: String): Parsed {
        val trimmed = raw.trim()
        for (prefix in listOf("badge:", "emoji:", "text:")) {
            if (trimmed.startsWith(prefix)) {
                val rest = trimmed.removePrefix(prefix)
                val idx = rest.lastIndexOf(":#")
                val glyph = (if (idx > 0) rest.substring(0, idx) else rest).trim().ifEmpty { "🤖" }
                val bg = if (idx > 0) rest.substring(idx + 1).trim() else "#CFEAFE"
                return Parsed(true, "whale", glyph, bg)
            }
        }
        val idx = trimmed.indexOf(":#")
        var id = (if (idx > 0) trimmed.substring(0, idx) else trimmed).trim()
        if (id !in mascotIds) id = "whale"
        val bg = (if (idx > 0) trimmed.substring(idx + 1).trim() else "").ifEmpty { defaultBgHex(id) }
        return Parsed(false, id, "", bg)
    }

    fun encodeMascot(mascotId: String, bgHex: String): String {
        val clean = bgHex.trim()
        return if (clean.isEmpty() || clean.equals(defaultBgHex(mascotId), ignoreCase = true)) {
            mascotId
        } else {
            "$mascotId:$clean"
        }
    }
}

object BotDiffBuilder {
    const val MAX_INPUT_LINES = 300
    const val MAX_OUTPUT_LINES = 400

    fun buildDiffFile(
        name: String,
        path: String,
        changeKind: String,
        oldContent: String,
        newContent: String,
        l10n: CoveL10n? = null
    ): DiffFile {
        val oldLines = if (oldContent.isEmpty()) emptyList() else oldContent.split("\n")
        val newLines = if (newContent.isEmpty()) emptyList() else newContent.split("\n")

        // LCS table bounded for fast mobile diff rendering.
        val m = minOf(oldLines.size, MAX_INPUT_LINES)
        val n = minOf(newLines.size, MAX_INPUT_LINES)
        val inputTruncated = oldLines.size > MAX_INPUT_LINES || newLines.size > MAX_INPUT_LINES
        val dp = Array(m + 1) { IntArray(n + 1) }
        for (i in m - 1 downTo 0) {
            for (j in n - 1 downTo 0) {
                dp[i][j] = if (oldLines[i] == newLines[j]) {
                    dp[i + 1][j + 1] + 1
                } else {
                    maxOf(dp[i + 1][j], dp[i][j + 1])
                }
            }
        }

        val lines = mutableListOf<DiffLine>()
        var added = 0
        var deleted = 0
        var i = 0
        var j = 0
        while ((i < m || j < n) && lines.size < MAX_OUTPUT_LINES) {
            when {
                i < m && j < n && oldLines[i] == newLines[j] -> {
                    lines += DiffLine(kind = DiffLine.Kind.CONTEXT, lineNumber = j + 1, text = newLines[j])
                    i++
                    j++
                }
                j < n && (i == m || dp[i][j + 1] >= dp[i + 1][j]) -> {
                    lines += DiffLine(kind = DiffLine.Kind.ADDITION, lineNumber = j + 1, text = newLines[j])
                    added++
                    j++
                }
                else -> {
                    lines += DiffLine(kind = DiffLine.Kind.DELETION, lineNumber = i + 1, text = oldLines[i])
                    deleted++
                    i++
                }
            }
        }

        val outputTruncated = i < m || j < n
        val truncated = inputTruncated || outputTruncated
        if (truncated) {
            val shown = lines.size
            val remaining = maxOf(oldLines.size - i, newLines.size - j)
            val total = shown + remaining
            val markerText = l10n?.tf(
                "bots.diffTruncated",
                mapOf("shown" to "$shown", "total" to "$total")
            ) ?: "… diff truncated ($shown of $total lines shown)"
            lines += DiffLine(
                id = "truncated-$i-$j",
                kind = DiffLine.Kind.CONTEXT,
                lineNumber = maxOf(i, j) + 1,
                text = markerText
            )
        }

        val displayName = name.ifBlank { path.substringAfterLast('/') }
        val hunkHeader = "@@ -1,$i +1,$j @@"
        return DiffFile(
            id = path.ifBlank { displayName },
            name = displayName,
            path = path.ifBlank { displayName },
            changeKind = changeKind.ifBlank { "M" },
            added = added,
            deleted = deleted,
            hunkHeader = hunkHeader,
            lines = lines
        )
    }
}
