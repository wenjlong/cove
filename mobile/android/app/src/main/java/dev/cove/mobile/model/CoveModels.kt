package dev.cove.mobile.model

import java.util.UUID
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

enum class AgentProvider(
    val apiId: String,
    val displayName: String,
    val defaultModel: String,
    val isMonochrome: Boolean
) {
    CLAUDE("claude", "Claude", "Claude Code", false),
    CODEX("codex", "Codex", "Codex", true),
    ANTIGRAVITY("antigravity", "Antigravity", "Antigravity", false),
    OPENCODE("opencode", "OpenCode", "OpenCode", true),
    HERMES("hermes", "Hermes", "Hermes", true),
    ZCODE("zcode", "ZCode", "ZCode", true),
    PI("pi", "Pi", "Pi", true),
    GROK("grok", "Grok Build", "Grok Build", true),
    MIMOCODE("mimocode", "MiMo Code", "MiMo Code", true),
    KIMI("kimi", "Kimi", "Kimi Code", true),
    DSH("dsh", "DSH", "DeepSeek Harness", true),
    DROID("droid", "Droid", "Factory Droid", true),
    OH_MY_PI("ohmypi", "Oh My Pi", "Oh My Pi", true),
    CODEBUDDY("codebuddy", "CodeBuddy", "CodeBuddy", true),
    CURSOR("cursor", "Cursor Agent", "Cursor Agent", true),
    COPILOT("copilot", "GitHub Copilot CLI", "GitHub Copilot CLI", true),
    QWEN("qwen", "Qwen Code", "Qwen Code", true),
    KIRO("kiro", "Kiro", "Kiro", true),
    CLINE("cline", "Cline", "Cline", true);

    companion object {
        fun fromApiId(raw: String): AgentProvider = when (raw.lowercase().trim()) {
            "claude", "claude_code" -> CLAUDE
            "codex" -> CODEX
            "antigravity", "agy" -> ANTIGRAVITY
            "opencode" -> OPENCODE
            "hermes" -> HERMES
            "zcode" -> ZCODE
            "pi" -> PI
            "grok" -> GROK
            "mimocode" -> MIMOCODE
            "kimi", "kimi-code", "kimicode" -> KIMI
            "dsh", "deepseek", "deepseek-harness" -> DSH
            "droid", "factory", "factory-droid", "factorydroid" -> DROID
            "ohmypi", "oh-my-pi", "oh my pi", "omp" -> OH_MY_PI
            "codebuddy", "codebuddy-code", "cbc" -> CODEBUDDY
            "cursor", "cursor-agent", "cursor agent" -> CURSOR
            "copilot", "github copilot", "github copilot cli", "github-copilot" -> COPILOT
            "qwen", "qwen code", "qwen-code", "qwencode" -> QWEN
            "kiro", "kiro-cli", "kiro cli" -> KIRO
            "cline" -> CLINE
            else -> CLAUDE
        }
    }
}

enum class ThreadStatus {
    WAITING,
    RUNNING,
    READY;

    companion object {
        fun fromApi(raw: String): ThreadStatus = when (raw.lowercase().trim()) {
            "waiting" -> WAITING
            "running" -> RUNNING
            else -> READY
        }
    }
}

enum class ApprovalDecision(val wireValue: String) {
    APPROVED("approved"),
    ALWAYS_ALLOWED("always_allowed"),
    DENIED("denied");

    companion object {
        fun fromApi(raw: String?): ApprovalDecision? = when (raw?.lowercase()?.trim()) {
            "approved" -> APPROVED
            "always_allowed", "always" -> ALWAYS_ALLOWED
            "denied" -> DENIED
            else -> null
        }
    }
}

data class PermissionMode private constructor(
    val key: String,
    val wireValue: String,
    val i18nKey: String? = null,
    val label: String = key
) {
    companion object {
        val HOST = PermissionMode("host", "", "perm.host")
        val ASK = PermissionMode("ask", "ask", "perm.ask")
        val AUTO_EDIT = PermissionMode("autoEdit", "auto_edit", "perm.autoEdit")
        val PLAN_ONLY = PermissionMode("planOnly", "plan_only", "perm.planOnly")
        val entries = listOf(HOST, ASK, AUTO_EDIT, PLAN_ONLY)

        fun fromKey(raw: String?): PermissionMode = entries.firstOrNull { it.key == raw } ?: HOST
        fun native(id: String, label: String): PermissionMode = PermissionMode(id, id, label = label)
    }
}

enum class WorkspaceMode(val apiValue: String, val i18nKey: String) {
    WORKTREE("worktree", "ws.worktree"),
    MAIN_REPO("main", "ws.mainRepo"),
    QUICK("quick", "ws.quick")
}

enum class InboxFilter { ALL, ACTIVE, READY }

enum class DetailTab { CHAT, DIFF }

enum class RootTab(val i18nKey: String) {
    INBOX("tab.inbox"),
    BOTS("tab.bots"),
    PROJECTS("tab.projects"),
    HOST("tab.host")
}

enum class AppThemeMode(val key: String, val i18nKey: String) {
    SYSTEM("system", "theme.system"),
    LIGHT("light", "theme.light"),
    DARK("dark", "theme.dark");

    companion object {
        fun fromKey(raw: String?): AppThemeMode = entries.firstOrNull { it.key == raw } ?: SYSTEM
    }
}

enum class AppLanguage(val tag: String, val nativeName: String) {
    SYSTEM("system", "System"),
    EN("en", "English"),
    ZH_HANS("zh-Hans", "简体中文"),
    ZH_HANT("zh-Hant", "繁體中文"),
    JA("ja", "日本語"),
    KO("ko", "한국어"),
    DE("de", "Deutsch"),
    ES("es", "Español"),
    FR("fr", "Français");

    companion object {
        val bundledLocales: List<AppLanguage> = entries.filter { it != SYSTEM }
        fun fromTag(raw: String?): AppLanguage = entries.firstOrNull { it.tag == raw } ?: SYSTEM
    }
}

enum class HostConnectionState {
    DISCONNECTED,
    LIVE,
    RECONNECTING,
    OFFLINE
}

data class PairedHostCredentials(
    val baseURL: String,
    val token: String,
    val deviceID: String,
    val hostName: String
)

data class SavedHost(
    val id: String,
    val credentials: PairedHostCredentials
) {
    val hostName: String get() = credentials.hostName
    val baseURL: String get() = credentials.baseURL
    val deviceID: String get() = credentials.deviceID
}

data class HostProfile(
    val id: String,
    val name: String,
    val tailscaleHost: String,
    val latencyMs: Int,
    val isOnline: Boolean,
    val sseConnected: Boolean,
    val version: String,
    val latencyHistory: List<Double>,
    val capabilities: List<String> = emptyList()
) {
    fun hasCapability(cap: String): Boolean = capabilities.contains(cap)
    val supportsApns: Boolean get() = hasCapability("push_apns")
    val supportsTerminals: Boolean get() = hasCapability("terminals")
    val supportsFileRange: Boolean get() = hasCapability("file_range")
    val supportsPR: Boolean
        get() = hasCapability("pr") || capabilities.none { it == "files" || it == "review_notes" || it == "service_tier" }
    val advertisesBots: Boolean get() = hasCapability("bots")
    val supportsBotAttachments: Boolean get() = hasCapability("bot_attachments")
    val supportsFiles: Boolean get() = capabilities.isEmpty() || hasCapability("files")
    val supportsReviewNotes: Boolean get() = capabilities.isEmpty() || hasCapability("review_notes")
}

data class HostRepo(
    val id: String,
    val name: String,
    val path: String,
    val baseBranch: String = "main",
    val branches: List<String> = emptyList()
)

data class HostModelOption(
    val id: String,
    val label: String,
    val defaultEffort: String = "",
    val efforts: List<String> = emptyList()
) {
    val effectiveDefaultEffort: String
        get() = defaultEffort.ifEmpty { efforts.firstOrNull().orEmpty() }
}

data class HostAgent(
    val id: String,
    val provider: AgentProvider,
    val name: String,
    val label: String,
    val enabled: Boolean,
    val installed: Boolean,
    val defaultModel: String,
    val models: List<HostModelOption> = emptyList(),
    val permissions: List<PermissionMode>? = null,
    val availableCommands: List<SlashCommand> = emptyList()
)

data class HostDirEntry(
    val name: String,
    val path: String,
    val isGitRepo: Boolean
)

data class HostDirListing(
    val currentPath: String,
    val parentPath: String,
    val isGitRepo: Boolean,
    val entries: List<HostDirEntry>
)

data class PlanStep(
    val id: String = UUID.randomUUID().toString(),
    val title: String,
    val status: Status
) {
    enum class Status { PENDING, IN_PROGRESS, DONE }
}

data class ToolCallRecord(
    val id: String = UUID.randomUUID().toString(),
    val kind: Kind,
    val label: String,
    val durationText: String,
    val isRunning: Boolean = false,
    val output: String = "",
    val failed: Boolean = false,
    val hookName: String? = null
) {
    enum class Kind { READ, EDIT, COMMAND, REASONING, STATUS }
}

sealed interface ChatTimelineEntry {
    val id: String

    data class Text(override val id: String, val text: String) : ChatTimelineEntry
    data class Activity(override val id: String, val tools: List<ToolCallRecord>) : ChatTimelineEntry
    data class Question(override val id: String, val questionId: String) : ChatTimelineEntry
}

@Serializable
data class AgentQuestionnaire(
    val id: String,
    val items: List<AgentQuestion>,
    @SerialName("can_cancel") val canCancel: Boolean,
    @SerialName("before_text") val beforeText: String? = null,
    @SerialName("after_text") val afterText: String? = null,
    @SerialName("async") val isAsync: Boolean = false
) {
    fun canSubmit(answers: List<AgentQuestionAnswer>): Boolean {
        val answered = answers.map { it.selected.isNotEmpty() || it.other.isNotBlank() }
        return answers.size == items.size && answered.any { it } && items.zip(answered).all { (item, hasAnswer) ->
            !item.required || hasAnswer
        }
    }
}

@Serializable
data class AgentQuestion(
    val prompt: String,
    val options: List<Option>? = null,
    @SerialName("multi_select") val multiSelect: Boolean,
    @SerialName("has_other") val hasOther: Boolean,
    val required: Boolean,
    @SerialName("is_secret") val isSecret: Boolean = false
) {
    @Serializable
    data class Option(val label: String, val description: String, val recommended: Boolean)
}

@Serializable
data class AgentQuestionAnswer(val selected: List<Int> = emptyList(), val other: String = "")

@Serializable
data class ChatImage(
    val id: String,
    val alt: String,
    val url: String? = null,
    val markdown: String? = null,
    val width: Int = 0,
    val height: Int = 0
) {
    val clampedAspectRatio: Float?
        get() = if (width > 0 && height > 0) {
            (width.toFloat() / height.toFloat()).coerceIn(0.35f, 3.5f)
        } else null
}

@Serializable
data class ChatFile(
    val id: String,
    val name: String,
    val path: String? = null,
    val size: Long? = null,
    val version: String? = null,
    @SerialName("mime_type") val mimeType: String? = null,
    val links: List<String> = emptyList(),
    val attached: Boolean = false
) {
    val fileExtension: String
        get() = name.substringAfterLast('.', "").lowercase()

    val isDeliverableDocument: Boolean
        get() = fileExtension in DELIVERABLE_EXTENSIONS

    val isPdf: Boolean
        get() = fileExtension == "pdf" || mimeType?.equals("application/pdf", ignoreCase = true) == true

    fun formattedSize(): String? {
        val bytes = size ?: return null
        if (bytes <= 0L) return null
        return when {
            bytes < 1024L -> "$bytes B"
            bytes < 1024L * 1024L -> String.format(java.util.Locale.US, "%.1f KB", bytes / 1024.0)
            else -> String.format(java.util.Locale.US, "%.1f MB", bytes / (1024.0 * 1024.0))
        }
    }

    companion object {
        private val DELIVERABLE_EXTENSIONS = setOf(
            "pdf",
            "doc", "docx", "xls", "xlsx", "ppt", "pptx",
            "csv", "tsv", "rtf", "epub",
            "odt", "ods", "odp", "pages", "numbers", "key",
            "zip", "tar", "gz", "tgz", "7z", "rar",
            "mp3", "wav", "m4a", "flac", "ogg",
            "mp4", "mov", "webm", "mkv",
            "html", "htm",
            "apk", "dmg", "pkg", "msi", "exe",
            "ics", "vcf"
        )

        fun normalizeMatchKey(raw: String): String {
            var s = raw.trim()
            if (s.isEmpty()) return ""
            if (s.startsWith("<") && s.endsWith(">") && s.length > 2) {
                s = s.substring(1, s.length - 1).trim()
            }
            if (s.lowercase().startsWith("file://")) {
                s = runCatching { java.net.URI(s).path }.getOrNull() ?: s.removePrefix("file://")
            }
            val hashIdx = s.indexOf('#')
            if (hashIdx >= 0) s = s.substring(0, hashIdx)
            val queryIdx = s.indexOf('?')
            if (queryIdx >= 0) s = s.substring(0, queryIdx)
            s = runCatching { java.net.URLDecoder.decode(s.replace("+", "%2B"), "UTF-8") }.getOrDefault(s)
            s = stripColonLineSuffix(s)
            s = s.replace('\\', '/')
            while (s.startsWith("./")) {
                s = s.removePrefix("./")
            }
            return s.trim()
        }

        private fun stripColonLineSuffix(input: String): String {
            var cur = input
            while (true) {
                val idx = cur.lastIndexOf(':')
                if (idx <= 1) return cur
                val suffix = cur.substring(idx + 1)
                val parts = suffix.split('-')
                if (parts.isEmpty() || parts.size > 2 || parts.any { p -> p.isEmpty() || p.any { !it.isDigit() } }) {
                    return cur
                }
                cur = cur.substring(0, idx)
            }
        }
    }
}

data class MessageUsage(
    val inputTokens: Int = 0,
    val outputTokens: Int = 0,
    val cachedTokens: Int = 0,
    val thinkingTokens: Int = 0,
    val totalTokens: Int = 0,
    val contextUsed: Int = 0,
    val contextWindow: Int = 0,
    val costUsd: Double = 0.0
)

data class ChatTurn(
    val id: String = UUID.randomUUID().toString(),
    val role: Role,
    val text: String,
    val attachedSummary: String? = null,
    val reasoningDuration: String? = null,
    val reasoningSteps: List<String> = emptyList(),
    val planSteps: List<PlanStep> = emptyList(),
    val tools: List<ToolCallRecord> = emptyList(),
    val isStreaming: Boolean = false,
    val questions: List<AgentQuestionnaire> = emptyList(),
    val timeline: List<ChatTimelineEntry> = emptyList(),
    val images: List<ChatImage> = emptyList(),
    val files: List<ChatFile> = emptyList(),
    val changedFiles: List<DiffFile> = emptyList(),
    val usage: MessageUsage? = null
) {
    val cardFiles: List<ChatFile>
        get() = files.filter { it.attached || it.isDeliverableDocument }.take(8)

    fun matchFile(rawDest: String): ChatFile? {
        if (files.isEmpty()) return null
        val trimmed = rawDest.trim()
        if (trimmed.isEmpty() || trimmed.startsWith("#")) return null
        val lower = trimmed.lowercase()
        if (lower.startsWith("http://") || lower.startsWith("https://") ||
            lower.startsWith("mailto:") || lower.startsWith("cove://")
        ) {
            return null
        }
        files.firstOrNull { trimmed in it.links }?.let { return it }
        val normDest = ChatFile.normalizeMatchKey(trimmed)
        if (normDest.isEmpty()) return null
        for (file in files) {
            if (file.links.any { ChatFile.normalizeMatchKey(it) == normDest }) return file
            val p = file.path
            if (!p.isNullOrBlank()) {
                val normPath = ChatFile.normalizeMatchKey(p)
                if (normPath == normDest || (normPath.isNotEmpty() && normDest.endsWith("/$normPath"))) {
                    return file
                }
            }
            if (ChatFile.normalizeMatchKey(file.name) == normDest) return file
        }
        return null
    }
    val assistantProse: String
        get() = if (timeline.isEmpty()) questions.firstOrNull()?.beforeText ?: text else ""

    val unplacedQuestions: List<AgentQuestionnaire>
        get() {
            val placed = timeline.filterIsInstance<ChatTimelineEntry.Question>().mapTo(mutableSetOf()) { it.questionId }
            return questions.filterNot { it.id in placed }
        }

    val pendingTimelineQuestionId: String?
        get() {
            if (!isStreaming) return null
            val pendingId = questions.lastOrNull()?.id ?: return null
            return pendingId.takeIf { timeline.any { it is ChatTimelineEntry.Question && it.questionId == pendingId } }
        }

    private val latestActivityId = timeline.lastOrNull { it is ChatTimelineEntry.Activity && it.tools.isNotEmpty() }?.id

    // Recompute the default from each snapshot so only an explicit toggle survives a new group.
    fun isActivityExpanded(activityId: String, overrides: Map<Pair<String, String>, Boolean>): Boolean =
        overrides[id to activityId] ?: (activityId == latestActivityId)

    enum class Role { USER, ASSISTANT }
}

data class DiffLine(
    val id: String = UUID.randomUUID().toString(),
    val kind: Kind,
    val lineNumber: Int,
    val text: String
) {
    enum class Kind { CONTEXT, ADDITION, DELETION }
}

data class DiffFile(
    val id: String,
    val name: String,
    val path: String,
    val changeKind: String,
    val added: Int,
    val deleted: Int,
    val hunkHeader: String,
    val lines: List<DiffLine>
)

internal enum class QueueAction(val wireValue: String) {
    PROMOTE("promote"),
    SEND("send"),
    REMOVE("remove");

    fun label(isRunning: Boolean): String = when (this) {
        PROMOTE -> "chat.queuePromote"
        SEND -> if (isRunning) "chat.queueSteerNow" else "chat.queueSendNow"
        REMOVE -> "chat.queueRemove"
    }
}

data class SlashCommand(
    val name: String,
    val description: String = "",
    val inputHint: String = "",
    val trigger: String = "/",
    val builtin: String = ""
) {
    val effectiveTrigger: String get() = trigger.ifBlank { "/" }
    val label: String get() = effectiveTrigger + name
}

data class CommandQuery(
    val trigger: String,
    val query: String,
    val start: Int
)

fun commandQueryFor(input: String): CommandQuery? {
    val raw = input.trimStart(' ', '\t')
    if (raw.startsWith("/")) {
        val rest = raw.substring(1)
        if (rest.any { it.isWhitespace() }) return null
        return CommandQuery("/", rest.lowercase(), input.length - raw.length)
    }
    var idx = 0
    for (i in input.indices) {
        if (input[i].isWhitespace()) idx = i + 1
    }
    val token = input.substring(idx)
    if (!token.startsWith("@")) return null
    return CommandQuery("@", token.substring(1).lowercase(), idx)
}

fun filterSlashCommands(commands: List<SlashCommand>, input: String): List<SlashCommand> {
    if (commands.isEmpty()) return emptyList()
    val q = commandQueryFor(input) ?: return emptyList()
    return commands.filter { cmd ->
        if (cmd.effectiveTrigger != q.trigger) return@filter false
        if (q.query.isEmpty()) return@filter true
        val normalized = cmd.name.lowercase()
        normalized.startsWith(q.query) || normalized.contains(q.query) || cmd.description.lowercase().contains(q.query)
    }
}

fun effectiveSlashCommands(
    provider: AgentProvider,
    advertised: List<SlashCommand> = emptyList()
): List<SlashCommand> {
    val seen = mutableSetOf<String>()
    val out = mutableListOf<SlashCommand>()
    fun add(raw: SlashCommand) {
        val trigger = raw.effectiveTrigger
        val clean = raw.name.trim().removePrefix(trigger)
        if (clean.isEmpty()) return
        val key = trigger.lowercase() + clean.lowercase()
        if (!seen.add(key)) return
        out += raw.copy(name = clean, trigger = trigger)
    }
    if (provider == AgentProvider.CODEX) {
        add(SlashCommand(name = "goal", trigger = "/", builtin = "goal"))
    }
    advertised.forEach(::add)
    when (provider) {
        AgentProvider.CLAUDE, AgentProvider.CODEX, AgentProvider.PI -> {
            add(SlashCommand(name = "compact", trigger = "/", builtin = "compact"))
        }
        else -> {}
    }
    add(SlashCommand(name = "review", trigger = "/", builtin = "review"))
    return out
}

data class ServiceTierOption(
    val id: String,
    val name: String
)

data class PRCheck(
    val name: String,
    val url: String = "",
    val runId: String = "",
    val state: String = ""
) {
    val isFailed: Boolean get() = state.equals("failed", ignoreCase = true)
    val isPassed: Boolean get() = state.equals("passed", ignoreCase = true)
    val isPending: Boolean get() = state.equals("pending", ignoreCase = true)
    val canRerun: Boolean get() = isFailed && runId.isNotBlank()
}

data class PRComment(
    val path: String,
    val body: String,
    val url: String = "",
    val line: Int = 0,
    val outdated: Boolean = false
)

data class PRDetails(
    val found: Boolean = false,
    val number: String = "",
    val url: String = "",
    val title: String = "",
    val state: String = "",
    val reviewDecision: String = "",
    val headRefName: String = "",
    val headRefOid: String = "",
    val isDraft: Boolean = false,
    val ci: String = "",
    val checks: List<PRCheck> = emptyList(),
    val comments: List<PRComment> = emptyList(),
    val partial: Boolean = false
)

data class GitCommitResult(
    val ok: Boolean,
    val output: String = ""
)

data class GitPRResult(
    val number: String,
    val url: String
)

data class HostFileEntry(
    val name: String,
    val path: String,
    val isDir: Boolean,
    val size: Long = 0L
) {
    val isFile: Boolean get() = !isDir

    fun formattedSize(): String? {
        if (isDir || size <= 0L) return null
        return when {
            size < 1024L -> "$size B"
            size < 1024L * 1024L -> String.format(java.util.Locale.US, "%.1f KB", size / 1024.0)
            else -> String.format(java.util.Locale.US, "%.1f MB", size / (1024.0 * 1024.0))
        }
    }
}

data class HostFileContent(
    val path: String,
    val content: String = "",
    val size: Long = 0L,
    val binary: Boolean = false,
    val truncated: Boolean = false,
    val readOnly: Boolean = false
) {
    val isEditable: Boolean get() = !binary && !truncated && !readOnly
}

data class ReviewNoteAnchor(
    val path: String,
    val old: Boolean = false,
    val start: Int = 0,
    val end: Int = 0,
    val offset: Int = 0,
    val context: List<String> = emptyList(),
    val digest: String = ""
)

data class ReviewNote(
    val id: String = "",
    val anchor: ReviewNoteAnchor = ReviewNoteAnchor(path = ""),
    val text: String = "",
    val resolved: Boolean = false
)

data class AgentThread(
    val id: String,
    val title: String,
    val snippet: String,
    val repoName: String,
    val branch: String,
    val baseBranch: String,
    val workspace: String = "worktree",
    val provider: AgentProvider,
    val modelID: String = "",
    val model: String,
    val effort: String = "",
    val serviceTier: String = "",
    val currentTier: String = "",
    val serviceTiers: List<ServiceTierOption> = emptyList(),
    val contextUsed: Int = 0,
    val contextWindow: Int = 0,
    val availableCommands: List<SlashCommand> = emptyList(),
    val hostPermissionMode: String? = null,
    val permissions: List<PermissionMode>? = null,
    val status: ThreadStatus,
    val timeLabel: String,
    val added: Int,
    val deleted: Int,
    val prNumber: String? = null,
    val prUrl: String? = null,
    val messages: List<ChatTurn> = emptyList(),
    val diffs: List<DiffFile> = emptyList(),
    val reviewNotes: List<ReviewNote> = emptyList(),
    val queuedMessages: List<ChatTurn>? = null,
    val canManageQueue: Boolean = false,
    val unread: Boolean = false
) {
    val effectiveServiceTier: String
        get() = serviceTier.ifEmpty { currentTier }

    val contextUsage: Pair<Int, Int>?
        get() {
            if (contextUsed > 0 && contextWindow > 0) return contextUsed to contextWindow
            val u = messages.lastOrNull { (it.usage?.contextUsed ?: 0) > 0 && (it.usage?.contextWindow ?: 0) > 0 }?.usage
            return if (u != null) u.contextUsed to u.contextWindow else null
        }

    val hasPendingQuestion: Boolean
        get() = messages.lastOrNull()?.let { it.isStreaming && it.questions.any { question -> !question.isAsync } } == true
}

data class ApprovalGate(
    val id: String,
    val threadID: String,
    val repoName: String,
    val branch: String,
    val worktreeRelativePath: String,
    val provider: AgentProvider,
    val toolName: String,
    val command: String,
    val timestampText: String,
    val decision: ApprovalDecision? = null
) {
    val isPending: Boolean get() = decision == null
}

data class ComposerChip(
    val id: String = UUID.randomUUID().toString(),
    val label: String,
    val kind: Kind,
    val attachmentData: ByteArray? = null,
    val attachmentThreadId: String? = null
) {
    enum class Kind { FILE, IMAGE }

    val summaryLabel: String
        get() = if (kind == Kind.FILE && attachmentData == null) "@$label" else "[$label]"

    companion object {
        const val MAX_ATTACHMENT_BYTES = 10 * 1024 * 1024
    }
}

data class ToastBanner(
    val id: String = UUID.randomUUID().toString(),
    val title: String,
    val subtitle: String,
    val targetThreadID: String? = null
)

data class NewTaskDraft(
    val repoName: String = "",
    val repoPath: String = "",
    val workspaceMode: WorkspaceMode = WorkspaceMode.WORKTREE,
    val baseBranch: String = "main",
    val provider: AgentProvider = AgentProvider.CLAUDE,
    val prompt: String = "",
    val permissionMode: PermissionMode = PermissionMode.HOST,
    val model: HostModelOption? = null,
    val effort: String = ""
)

data class HostQuotaEntry(
    val provider: String,
    val label: String,
    val status: String = "",
    val summary: String = "",
    val usedPercent: Double = 0.0,
    val resetText: String = "",
    val error: String = ""
)

data class PairedDeviceInfo(
    val id: String,
    val name: String,
    val pairedAtText: String,
    val lastSeenText: String,
    val isCurrentDevice: Boolean = false
)

internal fun List<ToolCallRecord>.groupedHookRuns(): List<List<ToolCallRecord>> {
    val rows = mutableListOf<MutableList<ToolCallRecord>>()
    for (tool in this) {
        val previous = rows.lastOrNull()?.last()
        if (tool.kind == ToolCallRecord.Kind.STATUS && !tool.hookName.isNullOrEmpty() &&
            previous?.kind == ToolCallRecord.Kind.STATUS && previous.hookName == tool.hookName
        ) {
            rows.last().add(tool)
        } else {
            rows.add(mutableListOf(tool))
        }
    }
    return rows
}
