import Foundation

// MARK: - Bot Filters, Tabs & Navigation

public enum BotsFilter: String, CaseIterable, Identifiable, Sendable {
    case all
    case needsYou
    case running

    public var id: String { rawValue }
}

public enum BotDetailTab: String, CaseIterable, Identifiable, Sendable {
    case chat
    case work
    case config

    public var id: String { rawValue }
}

public enum BotConfigSection: String, CaseIterable, Identifiable, Sendable {
    case profile
    case connectors
    case memory
    case security

    public var id: String { rawValue }
}

public enum BotMemoryFileTab: String, CaseIterable, Identifiable, Sendable {
    case memory
    case soul
    case heartbeat

    public var id: String { rawValue }

    public var fileName: String {
        switch self {
        case .memory: "MEMORY.md"
        case .soul: "SOUL.md"
        case .heartbeat: "HEARTBEAT.md"
        }
    }
}

public enum BotWorkerTab: String, CaseIterable, Identifiable, Sendable {
    case diff
    case chat

    public var id: String { rawValue }
}

/// Push navigation target for Bot, Group, and isolated Worker detail screens.
public enum BotRoute: Hashable, Sendable {
    case bot(id: String, initialTab: BotDetailTab = .chat, initialChatID: String? = nil)
    case group(id: String)
    case worker(botID: String, workerID: String, initialTab: BotWorkerTab = .diff)
}

// MARK: - Domain Models (aligned with internal/remote/bots_wire.go & internal/bots/types.go)

public struct BotAllowedUser: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var name: String
    public var role: String
    public var source: String
    public var channel: String

    public init(id: String, name: String, role: String, source: String, channel: String = "") {
        self.id = id
        self.name = name
        self.role = role
        self.source = source
        self.channel = channel
    }
}

public struct BotMemoryEntry: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var date: String
    public var fact: String

    public init(id: String, date: String, fact: String) {
        self.id = id
        self.date = date
        self.fact = fact
    }
}

public struct BotItem: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var num: Int
    public var botID: String
    public var status: String // "needs_you" | "waiting" | "in_progress" | "closed"
    public var kind: String // "approval" | "decision"
    public var assignee: String
    public var title: String
    public var detail: String
    public var origin: String
    public var waitReason: String
    public var suggestions: [String]
    public var resolved: String
    public var chatID: String
    public var workerID: String
    public var createdAtText: String

    public var isPendingNeedsYou: Bool {
        status == "needs_you" && resolved.isEmpty
    }

    public init(
        id: String,
        num: Int,
        botID: String,
        status: String,
        kind: String,
        assignee: String = "",
        title: String,
        detail: String = "",
        origin: String = "",
        waitReason: String = "",
        suggestions: [String] = [],
        resolved: String = "",
        chatID: String = "",
        workerID: String = "",
        createdAtText: String = ""
    ) {
        self.id = id
        self.num = num
        self.botID = botID
        self.status = status
        self.kind = kind
        self.assignee = assignee
        self.title = title
        self.detail = detail
        self.origin = origin
        self.waitReason = waitReason
        self.suggestions = suggestions
        self.resolved = resolved
        self.chatID = chatID
        self.workerID = workerID
        self.createdAtText = createdAtText
    }
}

public struct BotPermissionOption: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var label: String
    public var description: String
    public var labelKey: String
    public var descKey: String
    public var danger: Bool
    public var current: Bool

    public init(
        id: String,
        label: String = "",
        description: String = "",
        labelKey: String = "",
        descKey: String = "",
        danger: Bool = false,
        current: Bool = false
    ) {
        self.id = id
        self.label = label
        self.description = description
        self.labelKey = labelKey
        self.descKey = descKey
        self.danger = danger
        self.current = current
    }
}

public struct BotAutomation: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var trigger: String
    public var title: String
    public var prompt: String
    public var schedule: String
    public var cronExpr: String
    public var once: Bool
    public var runAt: String
    public var eventSource: String
    public var eventFilter: String
    public var precheck: String
    public var silentWhenOK: Bool
    public var enabled: Bool
    public var lastRun: String

    public init(
        id: String,
        trigger: String,
        title: String,
        prompt: String = "",
        schedule: String,
        cronExpr: String = "",
        once: Bool = false,
        runAt: String = "",
        eventSource: String = "",
        eventFilter: String = "",
        precheck: String = "",
        silentWhenOK: Bool = false,
        enabled: Bool,
        lastRun: String = ""
    ) {
        self.id = id
        self.trigger = trigger
        self.title = title
        self.prompt = prompt
        self.schedule = schedule
        self.cronExpr = cronExpr
        self.once = once
        self.runAt = runAt
        self.eventSource = eventSource
        self.eventFilter = eventFilter
        self.precheck = precheck
        self.silentWhenOK = silentWhenOK
        self.enabled = enabled
        self.lastRun = lastRun
    }
}

public struct BotAutomationDraft: Sendable {
    public var title: String
    public var prompt: String
    public var trigger: String
    public var schedule: String
    public var cronExpr: String
    public var once: Bool
    public var runAt: String
    public var eventSource: String
    public var eventFilter: String
    public var precheck: String
    public var silentWhenOK: Bool

    public init(
        title: String,
        prompt: String,
        trigger: String = "Schedule",
        schedule: String = "",
        cronExpr: String = "",
        once: Bool = false,
        runAt: String = "",
        eventSource: String = "",
        eventFilter: String = "",
        precheck: String = "",
        silentWhenOK: Bool = false
    ) {
        self.title = title
        self.prompt = prompt
        self.trigger = trigger
        self.schedule = schedule
        self.cronExpr = cronExpr
        self.once = once
        self.runAt = runAt
        self.eventSource = eventSource
        self.eventFilter = eventFilter
        self.precheck = precheck
        self.silentWhenOK = silentWhenOK
    }
}

public struct BotActivityEntry: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var timeText: String
    public var trigger: String
    public var summary: String
    public var status: String // "ok" | "warn" | "error"

    public init(id: String, timeText: String, trigger: String, summary: String, status: String) {
        self.id = id
        self.timeText = timeText
        self.trigger = trigger
        self.summary = summary
        self.status = status
    }
}

public struct BotConnector: Identifiable, Hashable, Codable, Sendable {
    public var id: String {
        connectorID.isEmpty ? "\(kind)-\(hookID)-\(target)" : connectorID
    }
    public var connectorID: String
    public var kind: String
    public var enabled: Bool
    public var target: String
    public var workspace: String
    public var hookID: String
    public var secretRef: String
    public var settings: [String: String]

    public static let knownKinds: [String] = [
        "github", "feishu", "telegram", "slack", "discord",
        "linear", "notion", "sentry", "datadog", "posthog",
        "gitlab", "vercel", "cloudflare", "supabase", "neon",
        "netlify", "atlassian", "clickup", "google", "intercom",
        "zendesk", "composio", "context7", "webhook", "mcp"
    ]

    public init(
        kind: String,
        enabled: Bool,
        target: String = "",
        workspace: String = "",
        hookID: String = "",
        secretRef: String = "",
        settings: [String: String] = [:],
        connectorID: String = ""
    ) {
        self.connectorID = connectorID
        self.kind = kind
        self.enabled = enabled
        self.target = target
        self.workspace = workspace
        self.hookID = hookID
        self.secretRef = secretRef
        self.settings = settings
    }

    public var displayName: String {
        switch kind.lowercased() {
        case "github": "GitHub"
        case "vercel": "Vercel"
        case "cloudflare": "Cloudflare"
        case "supabase": "Supabase"
        case "neon": "Neon"
        case "netlify": "Netlify"
        case "gitlab": "GitLab"
        case "context7": "Context7"
        case "slack": "Slack"
        case "sentry": "Sentry"
        case "datadog": "Datadog"
        case "posthog": "PostHog"
        case "linear": "Linear"
        case "atlassian": "Atlassian"
        case "notion": "Notion"
        case "clickup": "ClickUp"
        case "feishu": "Feishu / Lark"
        case "telegram": "Telegram"
        case "discord": "Discord"
        case "google": "Google"
        case "intercom": "Intercom"
        case "zendesk": "Zendesk"
        case "composio": "Composio"
        case "webhook": "Webhook"
        case "mcp": settings["name"] ?? "Custom MCP"
        default: kind.capitalized
        }
    }

    public var shortMonogram: String {
        switch kind.lowercased() {
        case "github": "GH"
        case "feishu": "FS"
        case "telegram": "TG"
        case "slack": "SL"
        case "discord": "DC"
        case "linear": "LN"
        case "sentry": "SE"
        case "webhook": "WH"
        case "mcp": "MC"
        default: String(kind.prefix(2)).uppercased()
        }
    }

    public var isChannelKind: Bool {
        ["feishu", "telegram", "slack", "discord", "webhook"].contains(kind.lowercased())
    }
}

public struct BotToolCall: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var label: String
    public var command: String
    public var done: Bool
    public var failed: Bool

    public init(
        id: String = UUID().uuidString,
        label: String,
        command: String = "",
        done: Bool = false,
        failed: Bool = false
    ) {
        self.id = id
        self.label = label
        self.command = command
        self.done = done
        self.failed = failed
    }
}

public struct BotCreateOffer: Hashable, Codable, Sendable {
    public var name: String
    public var purpose: String
    public var templateID: String
    public var provider: String
    public var model: String
    public var avatar: String
    public var allowedRepos: [String]
    public var createdBotID: String

    public init(
        name: String,
        purpose: String,
        templateID: String = "",
        provider: String = "",
        model: String = "",
        avatar: String = "",
        allowedRepos: [String] = [],
        createdBotID: String = ""
    ) {
        self.name = name
        self.purpose = purpose
        self.templateID = templateID
        self.provider = provider
        self.model = model
        self.avatar = avatar
        self.allowedRepos = allowedRepos
        self.createdBotID = createdBotID
    }
}

/// Host-safe attachment/deliverable metadata on a Bot message (`WireBotAttachment`).
public struct BotAttachment: Identifiable, Hashable, Codable, Sendable {
    public var index: Int
    public var name: String
    public var size: Int64
    public var mimeType: String
    public var isImage: Bool
    public var url: String

    public var id: String {
        url.isEmpty ? "att-\(index)-\(name)" : url
    }

    public init(
        index: Int,
        name: String,
        size: Int64 = 0,
        mimeType: String = "",
        isImage: Bool = false,
        url: String = ""
    ) {
        self.index = index
        self.name = name
        self.size = size
        self.mimeType = mimeType
        self.isImage = isImage
        self.url = url
    }

    private enum CodingKeys: String, CodingKey {
        case index, name, size
        case mimeType = "mime_type"
        case isImage = "is_image"
        case url
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.index = try c.decodeIfPresent(Int.self, forKey: .index) ?? 0
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        self.mimeType = try c.decodeIfPresent(String.self, forKey: .mimeType) ?? ""
        self.isImage = try c.decodeIfPresent(Bool.self, forKey: .isImage) ?? false
        self.url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(index, forKey: .index)
        try c.encode(name, forKey: .name)
        try c.encode(size, forKey: .size)
        try c.encode(mimeType, forKey: .mimeType)
        try c.encode(isImage, forKey: .isImage)
        try c.encode(url, forKey: .url)
    }

    public var fileExtension: String {
        (name as NSString).pathExtension.lowercased()
    }

    public var formattedSize: String? {
        guard size > 0 else { return nil }
        return ByteCountFormatter.string(fromByteCount: size, countStyle: .file)
    }

    public var symbolName: String {
        switch fileExtension {
        case "pdf": "doc.richtext"
        case "xls", "xlsx", "csv", "tsv", "numbers", "ods": "tablecells"
        case "ppt", "pptx", "key", "odp": "rectangle.stack"
        case "zip", "tar", "gz", "tgz", "7z", "rar": "doc.zipper"
        case "png", "jpg", "jpeg", "gif", "webp", "bmp", "svg", "heic": "photo"
        case "mp4", "mov", "webm", "mkv": "film"
        case "mp3", "wav", "m4a", "flac", "ogg": "waveform"
        default: "doc.text"
        }
    }

    /// Adapts this attachment to the shared `CoveChatFileCard` model.
    public func asChatFile(idPrefix: String) -> ChatFile {
        ChatFile(
            id: "\(idPrefix)-\(index)",
            name: name,
            path: nil,
            size: size > 0 ? size : nil,
            version: nil,
            mimeType: mimeType.isEmpty ? nil : mimeType,
            links: nil,
            attached: true
        )
    }

    /// Adapts this image attachment to the shared `ChatImage`/`ChatImagePreview` pipeline.
    public func asChatImage(idPrefix: String) -> ChatImage {
        ChatImage(id: "\(idPrefix)-\(index)", alt: name, url: nil, markdown: nil, width: nil, height: nil)
    }
}

/// Payload for multipart Bot attachment uploads.
public struct BotAttachmentUpload: Hashable, Sendable {
    public var name: String
    public var data: Data

    public init(name: String, data: Data) {
        self.name = name
        self.data = data
    }
}

/// Identifies one Bot composer attachment lane so chips never leak across chats/groups/workers.
public enum BotAttachmentLane: Hashable, Sendable {
    case chat(botID: String, chatID: String)
    case group(groupID: String)
    case worker(botID: String, workerID: String)
}

public struct BotMessage: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var kind: String // "user" | "assistant" | "origin" | "blocked" | "offer_connect" | "offer_create_bot"
    public var triggerKind: String // "" | "automation" | "look_around"
    public var triggerLabel: String
    public var sender: String
    public var senderID: String
    public var botID: String
    public var channel: String
    public var authStatus: String
    public var text: String
    public var thinking: String
    public var toolCalls: [BotToolCall]
    public var durationMS: Int64
    public var streaming: Bool
    public var failed: Bool
    public var connectorID: String
    public var connectorKind: String
    public var offerStatus: String
    public var createBotOffer: BotCreateOffer?
    public var workerRef: String
    public var itemRef: String
    public var timeText: String
    public var attachments: [BotAttachment]

    public var imageAttachments: [BotAttachment] {
        attachments.filter(\.isImage)
    }

    public var fileAttachments: [BotAttachment] {
        attachments.filter { !$0.isImage }
    }

    public var durationLabel: String {
        guard durationMS > 0 else { return "" }
        if durationMS < 1000 { return "\(durationMS)ms" }
        return String(format: "%.1fs", Double(durationMS) / 1000.0)
    }

    /// Resolves connector kind even for imported cards that only stored `connector_id`.
    public var resolvedOfferKind: String {
        if !connectorKind.isEmpty { return connectorKind }
        return connectorID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    }

    /// Mirrors `bots.BotMessage.CanApproveSender` in Go.
    public var canApproveSender: Bool {
        guard kind == "blocked", !senderID.isEmpty, senderID != "owner", senderID != "stranger" else {
            return false
        }
        switch connectorKind.lowercased() {
        case "feishu":
            return true
        case "telegram":
            return senderID.hasPrefix("tg:") && senderID != "tg:0"
        default:
            return false
        }
    }

    /// Mirrors `bots.BotMessage.ResolveTrigger` in Go, including legacy `**[Label]**` stripping.
    public func resolvedTrigger() -> (kind: String, label: String, body: String) {
        let trimmedLabel = triggerLabel.trimmingCharacters(in: .whitespacesAndNewlines)
        if !triggerKind.isEmpty || !trimmedLabel.isEmpty {
            var resolvedKind = triggerKind
            var resolvedLabel = trimmedLabel
            if resolvedKind.isEmpty {
                resolvedKind = id.hasPrefix("look-") ? "look_around" : "automation"
            }
            if resolvedKind == "look_around", resolvedLabel.caseInsensitiveCompare("Look around") == .orderedSame {
                resolvedLabel = ""
            }
            return (resolvedKind, resolvedLabel, text)
        }
        guard kind.isEmpty || kind == "assistant" else {
            return ("", "", text)
        }
        let isAuto = id.hasPrefix("auto-")
        let isLook = id.hasPrefix("look-")
        guard isAuto || isLook else {
            return ("", "", text)
        }
        let trimmed = text.drop(while: { $0 == "\r" || $0 == "\n" })
        guard trimmed.hasPrefix("**[") else {
            return ("", "", text)
        }
        let rest = trimmed.dropFirst(3)
        guard let endRange = rest.range(of: "]**"), endRange.lowerBound > rest.startIndex else {
            return ("", "", text)
        }
        let rawLabel = String(rest[..<endRange.lowerBound])
        guard !rawLabel.contains("\n"), !rawLabel.contains("\r") else {
            return ("", "", text)
        }
        let after = rest[endRange.upperBound...]
        if let first = after.first, first != "\n", first != "\r" {
            return ("", "", text)
        }
        let cleanLabel = rawLabel.trimmingCharacters(in: .whitespacesAndNewlines)
        let body = String(after.drop(while: { $0 == "\r" || $0 == "\n" }))
        if isLook {
            let finalLabel = cleanLabel.caseInsensitiveCompare("Look around") == .orderedSame ? "" : cleanLabel
            return ("look_around", finalLabel, body)
        }
        return ("automation", cleanLabel, body)
    }

    public init(
        id: String = UUID().uuidString,
        kind: String,
        triggerKind: String = "",
        triggerLabel: String = "",
        sender: String = "",
        senderID: String = "",
        botID: String = "",
        channel: String = "",
        authStatus: String = "",
        text: String,
        thinking: String = "",
        toolCalls: [BotToolCall] = [],
        durationMS: Int64 = 0,
        streaming: Bool = false,
        failed: Bool = false,
        connectorID: String = "",
        connectorKind: String = "",
        offerStatus: String = "",
        createBotOffer: BotCreateOffer? = nil,
        workerRef: String = "",
        itemRef: String = "",
        timeText: String = "",
        attachments: [BotAttachment] = []
    ) {
        self.id = id
        self.kind = kind
        self.triggerKind = triggerKind
        self.triggerLabel = triggerLabel
        self.sender = sender
        self.senderID = senderID
        self.botID = botID
        self.channel = channel
        self.authStatus = authStatus
        self.text = text
        self.thinking = thinking
        self.toolCalls = toolCalls
        self.durationMS = durationMS
        self.streaming = streaming
        self.failed = failed
        self.connectorID = connectorID
        self.connectorKind = connectorKind
        self.offerStatus = offerStatus
        self.createBotOffer = createBotOffer
        self.workerRef = workerRef
        self.itemRef = itemRef
        self.timeText = timeText
        self.attachments = attachments
    }
}

public struct BotChat: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var title: String
    public var origin: String
    public var channelLabel: String
    public var sessionID: String
    public var messages: [BotMessage]
    public var updatedAtText: String

    public init(
        id: String,
        title: String,
        origin: String = "Home",
        channelLabel: String = "",
        sessionID: String = "",
        messages: [BotMessage] = [],
        updatedAtText: String = ""
    ) {
        self.id = id
        self.title = title
        self.origin = origin
        self.channelLabel = channelLabel
        self.sessionID = sessionID
        self.messages = messages
        self.updatedAtText = updatedAtText
    }
}

public struct BotWorker: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var botID: String
    public var chatID: String
    public var repoName: String
    public var branch: String
    public var title: String
    public var agentLabel: String
    public var status: String // "running" | "waiting" | "ready" | "error"
    public var added: Int
    public var removed: Int
    public var filesCount: Int
    public var summary: String
    public var messages: [BotMessage]
    public var updatedAtText: String

    public init(
        id: String,
        botID: String,
        chatID: String = "",
        repoName: String,
        branch: String,
        title: String,
        agentLabel: String = "",
        status: String = "running",
        added: Int = 0,
        removed: Int = 0,
        filesCount: Int = 0,
        summary: String = "",
        messages: [BotMessage] = [],
        updatedAtText: String = ""
    ) {
        self.id = id
        self.botID = botID
        self.chatID = chatID
        self.repoName = repoName
        self.branch = branch
        self.title = title
        self.agentLabel = agentLabel
        self.status = status
        self.added = added
        self.removed = removed
        self.filesCount = filesCount
        self.summary = summary
        self.messages = messages
        self.updatedAtText = updatedAtText
    }
}

public struct BotGoalEntry: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var atText: String
    public var plan: String
    public var progress: String
    public var finding: String

    public init(id: String = UUID().uuidString, atText: String = "", plan: String = "", progress: String = "", finding: String = "") {
        self.id = id
        self.atText = atText
        self.plan = plan
        self.progress = progress
        self.finding = finding
    }
}

public struct BotGoal: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var objective: String
    public var status: String // "active" | "paused" | "stopped" | "done"
    public var helper: String
    public var runID: String
    public var error: String
    public var skill: String
    public var ask: String
    public var answer: String
    public var journal: [BotGoalEntry]

    public init(
        id: String,
        objective: String,
        status: String = "active",
        helper: String = "",
        runID: String = "",
        error: String = "",
        skill: String = "",
        ask: String = "",
        answer: String = "",
        journal: [BotGoalEntry] = []
    ) {
        self.id = id
        self.objective = objective
        self.status = status
        self.helper = helper
        self.runID = runID
        self.error = error
        self.skill = skill
        self.ask = ask
        self.answer = answer
        self.journal = journal
    }
}

public struct BotGoalBoard: Hashable, Codable, Sendable {
    public var mode: String // "passive" | "suggest" | "auto"
    public var limit: Int
    public var day: String
    public var used: Int
    public var goals: [BotGoal]

    public init(mode: String = "suggest", limit: Int = 6, day: String = "", used: Int = 0, goals: [BotGoal] = []) {
        self.mode = mode
        self.limit = limit
        self.day = day
        self.used = used
        self.goals = goals
    }
}

public struct BotModel: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var name: String
    public var slug: String
    public var avatar: String
    public var purpose: String
    public var paused: Bool
    public var provider: String
    public var model: String
    public var effort: String
    public var permissionMode: String
    public var allowedRepos: [String]
    public var abilities: [String]
    public var tidyUp: Bool
    public var lookAround: Bool
    public var autoMemory: Bool
    public var whoCanAsk: [BotAllowedUser]
    public var connectors: [BotConnector]
    public var automations: [BotAutomation]
    public var items: [BotItem]
    public var chats: [BotChat]
    public var workers: [BotWorker]
    public var memories: [BotMemoryEntry]
    public var activity: [BotActivityEntry]
    public var soul: String
    public var heartbeat: String
    public var updatedAtText: String

    public var pendingItems: [BotItem] {
        items.filter(\.isPendingNeedsYou)
    }

    public var enabledChannelCount: Int {
        connectors.filter { $0.enabled && $0.isChannelKind }.count
    }

    public var providerEnum: AgentProvider {
        AgentProvider.from(apiID: provider)
    }

    public var latestPreviewText: String {
        if let msg = chats.first?.messages.last(where: { ($0.kind == "assistant" || $0.kind == "user") && !$0.text.isEmpty }) {
            return msg.text
                .replacingOccurrences(of: "**", with: "")
                .replacingOccurrences(of: "`", with: "")
                .replacingOccurrences(of: "\n", with: " ")
        }
        return purpose
    }

    public var latestTimeText: String {
        chats.first?.messages.last(where: { !$0.timeText.isEmpty })?.timeText ?? updatedAtText
    }

    /// Mirrors `bots.CheckSender` for checking whether a blocked sender has already been granted access.
    public func isSenderAllowed(channel: String, senderID: String, senderName: String = "") -> Bool {
        let wantID = senderID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let wantName = senderName.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let wantChan = channel.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !wantID.isEmpty || !wantName.isEmpty else { return false }
        for u in whoCanAsk {
            if !u.channel.isEmpty && u.channel.lowercased() != wantChan { continue }
            if wantChan == "telegram" || wantChan == "feishu" {
                let rawID = senderID.trimmingCharacters(in: .whitespacesAndNewlines)
                let legacy = u.channel.isEmpty && u.role.lowercased() != "owner" && rawID == u.name &&
                    ((wantChan == "feishu" && rawID.hasPrefix("ou_")) || (wantChan == "telegram" && rawID.hasPrefix("tg:")))
                let bareTg = wantChan == "telegram" && wantID.hasPrefix("tg:") &&
                    (u.id.lowercased() == String(wantID.dropFirst(3)) || u.name.lowercased() == String(wantID.dropFirst(3)))
                if u.id.lowercased() == wantID || legacy || bareTg { return true }
            } else {
                if (!wantID.isEmpty && u.id.lowercased() == wantID) || (!wantName.isEmpty && u.name.lowercased() == wantName) {
                    return true
                }
            }
        }
        return false
    }

    public init(
        id: String,
        name: String,
        slug: String,
        avatar: String = "whale",
        purpose: String = "",
        paused: Bool = false,
        provider: String = "claude",
        model: String = "",
        effort: String = "",
        permissionMode: String = "Ask for approval",
        allowedRepos: [String] = [],
        abilities: [String] = [],
        tidyUp: Bool = true,
        lookAround: Bool = false,
        autoMemory: Bool = true,
        whoCanAsk: [BotAllowedUser] = [],
        connectors: [BotConnector] = [],
        automations: [BotAutomation] = [],
        items: [BotItem] = [],
        chats: [BotChat] = [],
        workers: [BotWorker] = [],
        memories: [BotMemoryEntry] = [],
        activity: [BotActivityEntry] = [],
        soul: String = "",
        heartbeat: String = "",
        updatedAtText: String = ""
    ) {
        self.id = id
        self.name = name
        self.slug = slug
        self.avatar = avatar
        self.purpose = purpose
        self.paused = paused
        self.provider = provider
        self.model = model
        self.effort = effort
        self.permissionMode = permissionMode
        self.allowedRepos = allowedRepos
        self.abilities = abilities
        self.tidyUp = tidyUp
        self.lookAround = lookAround
        self.autoMemory = autoMemory
        self.whoCanAsk = whoCanAsk
        self.connectors = connectors
        self.automations = automations
        self.items = items
        self.chats = chats
        self.workers = workers
        self.memories = memories
        self.activity = activity
        self.soul = soul
        self.heartbeat = heartbeat
        self.updatedAtText = updatedAtText
    }
}

public struct BotGroup: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var name: String
    public var memberBotIDs: [String]
    public var replyMode: String // "mention" | "<coordinator_bot_id>"
    public var messages: [BotMessage]
    public var updatedAtText: String

    public init(
        id: String,
        name: String,
        memberBotIDs: [String],
        replyMode: String = "mention",
        messages: [BotMessage] = [],
        updatedAtText: String = ""
    ) {
        self.id = id
        self.name = name
        self.memberBotIDs = memberBotIDs
        self.replyMode = replyMode
        self.messages = messages
        self.updatedAtText = updatedAtText
    }
}

public struct BotsSnapshot: Sendable {
    public var bots: [BotModel]
    public var groups: [BotGroup]
    public var goals: [String: BotGoalBoard]
    public var modes: [String: [BotPermissionOption]]
    public var connectorStatus: [String: String]
    public var activeRuns: [String]
    public var repos: [String]
    public var eventSeq: UInt64

    public init(
        bots: [BotModel] = [],
        groups: [BotGroup] = [],
        goals: [String: BotGoalBoard] = [:],
        modes: [String: [BotPermissionOption]] = [:],
        connectorStatus: [String: String] = [:],
        activeRuns: [String] = [],
        repos: [String] = [],
        eventSeq: UInt64 = 0
    ) {
        self.bots = bots
        self.groups = groups
        self.goals = goals
        self.modes = modes
        self.connectorStatus = connectorStatus
        self.activeRuns = activeRuns
        self.repos = repos
        self.eventSeq = eventSeq
    }
}

public struct BotCreateDraft: Sendable {
    public var name: String
    public var purpose: String
    public var avatar: String
    public var templateID: String
    public var provider: AgentProvider
    public var model: String
    public var permissionMode: String
    public var allowedRepos: [String]

    public init(
        name: String = "",
        purpose: String = "",
        avatar: String = "otter",
        templateID: String = "",
        provider: AgentProvider = .claude,
        model: String = "",
        permissionMode: String = "Ask for approval",
        allowedRepos: [String] = []
    ) {
        self.name = name
        self.purpose = purpose
        self.avatar = avatar
        self.templateID = templateID
        self.provider = provider
        self.model = model
        self.permissionMode = permissionMode
        self.allowedRepos = allowedRepos
    }
}

public struct BotPatchDraft: Sendable {
    public var soul: String?
    public var heartbeat: String?
    public var provider: String?
    public var model: String?
    public var permissionMode: String?
    public var avatar: String?
    public var allowedRepos: [String]?
    public var toggleUpkeep: String?

    public init(
        soul: String? = nil,
        heartbeat: String? = nil,
        provider: String? = nil,
        model: String? = nil,
        permissionMode: String? = nil,
        avatar: String? = nil,
        allowedRepos: [String]? = nil,
        toggleUpkeep: String? = nil
    ) {
        self.soul = soul
        self.heartbeat = heartbeat
        self.provider = provider
        self.model = model
        self.permissionMode = permissionMode
        self.avatar = avatar
        self.allowedRepos = allowedRepos
        self.toggleUpkeep = toggleUpkeep
    }
}

public struct BotGoalChange: Sendable {
    public var action: String
    public var id: String?
    public var objective: String?
    public var helper: String?
    public var mode: String?
    public var limit: Int?
    public var text: String?

    public init(
        action: String,
        id: String? = nil,
        objective: String? = nil,
        helper: String? = nil,
        mode: String? = nil,
        limit: Int? = nil,
        text: String? = nil
    ) {
        self.action = action
        self.id = id
        self.objective = objective
        self.helper = helper
        self.mode = mode
        self.limit = limit
        self.text = text
    }
}

public struct BotLaneKey: Hashable, Sendable {
    public let botID: String
    public let laneID: String

    public init(botID: String, laneID: String) {
        self.botID = botID
        self.laneID = laneID
    }
}

public struct BotPendingItemRef: Identifiable, Hashable, Sendable {
    public var id: String { "\(bot.id)::\(item.id)" }
    public let bot: BotModel
    public let item: BotItem
}

public struct BotTemplatePreset: Identifiable, Hashable, Sendable {
    public let id: String
    public let titleKey: String
    public let purposeKey: String
    public let avatar: String
    public let bgHex: String

    public static let all: [BotTemplatePreset] = [
        BotTemplatePreset(id: "release", titleKey: "bots.tpl.release", purposeKey: "bots.tpl.releaseDesc", avatar: "whale", bgHex: "#CCFBF1"),
        BotTemplatePreset(id: "review", titleKey: "bots.tpl.review", purposeKey: "bots.tpl.reviewDesc", avatar: "owl", bgHex: "#E0E7FF"),
        BotTemplatePreset(id: "oncall", titleKey: "bots.tpl.oncall", purposeKey: "bots.tpl.oncallDesc", avatar: "crab", bgHex: "#FFEDD5"),
        BotTemplatePreset(id: "custom", titleKey: "bots.tpl.custom", purposeKey: "bots.tpl.customDesc", avatar: "otter", bgHex: "#FEF3C7")
    ]
}

// MARK: - Unified Diff Builder (converts Go git.FileChange old/new content to DiffFile)

public enum BotDiffBuilder {
    public static func buildDiffFile(
        name: String,
        path: String,
        changeKind: String,
        oldContent: String,
        newContent: String,
        l10n: CoveL10n = .current
    ) -> DiffFile {
        let oldLines = oldContent.isEmpty ? [] : oldContent.components(separatedBy: "\n")
        let newLines = newContent.isEmpty ? [] : newContent.components(separatedBy: "\n")

        var lines: [DiffLine] = []
        var added = 0
        var deleted = 0

        let diff = newLines.difference(from: oldLines)
        var removedOffsets = Set<Int>()
        var insertedByOffset: [Int: String] = [:]
        for change in diff {
            switch change {
            case .remove(let offset, _, _):
                removedOffsets.insert(offset)
            case .insert(let offset, let element, _):
                insertedByOffset[offset] = element
            }
        }

        // Emit readable unified hunk preserving context around changes.
        var oi = 0
        var ni = 0
        let maxLines = 400
        while (oi < oldLines.count || ni < newLines.count) && lines.count < maxLines {
            if oi < oldLines.count && removedOffsets.contains(oi) {
                lines.append(DiffLine(kind: .deletion, lineNumber: oi + 1, text: oldLines[oi]))
                deleted += 1
                oi += 1
            } else if ni < newLines.count && insertedByOffset[ni] != nil {
                lines.append(DiffLine(kind: .addition, lineNumber: ni + 1, text: newLines[ni]))
                added += 1
                ni += 1
            } else if oi < oldLines.count && ni < newLines.count {
                lines.append(DiffLine(kind: .context, lineNumber: ni + 1, text: newLines[ni]))
                oi += 1
                ni += 1
            } else if oi < oldLines.count {
                lines.append(DiffLine(kind: .deletion, lineNumber: oi + 1, text: oldLines[oi]))
                deleted += 1
                oi += 1
            } else if ni < newLines.count {
                lines.append(DiffLine(kind: .addition, lineNumber: ni + 1, text: newLines[ni]))
                added += 1
                ni += 1
            }
        }

        let truncated = oi < oldLines.count || ni < newLines.count
        if truncated {
            let shown = lines.count
            let remaining = max(oldLines.count - oi, newLines.count - ni)
            let total = shown + remaining
            lines.append(
                DiffLine(
                    kind: .context,
                    lineNumber: max(oi, ni) + 1,
                    text: l10n.tf("bots.diffTruncated", ["shown": "\(shown)", "total": "\(total)"])
                )
            )
        }

        let displayName = name.isEmpty ? URL(fileURLWithPath: path).lastPathComponent : name
        let oldStart = oi == 0 ? 0 : 1
        let newStart = ni == 0 ? 0 : 1
        let hunk = "@@ -\(oldStart),\(oi) +\(newStart),\(ni) @@"
        return DiffFile(
            id: path.isEmpty ? displayName : path,
            name: displayName,
            path: path.isEmpty ? displayName : path,
            changeKind: changeKind.isEmpty ? "M" : changeKind,
            added: added,
            deleted: deleted,
            hunkHeader: hunk,
            lines: lines
        )
    }
}
