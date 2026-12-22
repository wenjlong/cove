import Foundation

/// Underlying CLI coding agent provider aligned with Cove Go's `internal/agent`.
public enum AgentProvider: String, CaseIterable, Identifiable, Codable, Sendable {
    case claude
    case codex
    case antigravity
    case opencode
    case hermes
    case zcode
    case pi
    case grok
    case mimocode
    case kimi
    case dsh
    case droid
    case ohmypi
    case codebuddy
    case cursor
    case copilot
    case qwen
    case kiro
    case cline

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .claude: "Claude"
        case .codex: "Codex"
        case .antigravity: "Antigravity"
        case .opencode: "OpenCode"
        case .hermes: "Hermes"
        case .zcode: "ZCode"
        case .pi: "Pi"
        case .grok: "Grok Build"
        case .mimocode: "MiMo Code"
        case .kimi: "Kimi"
        case .dsh: "DSH"
        case .droid: "Droid"
        case .ohmypi: "Oh My Pi"
        case .codebuddy: "CodeBuddy"
        case .cursor: "Cursor Agent"
        case .copilot: "GitHub Copilot CLI"
        case .qwen: "Qwen Code"
        case .kiro: "Kiro"
        case .cline: "Cline"
        }
    }

    public var defaultModel: String {
        switch self {
        case .claude: "Claude Code"
        case .codex: "Codex"
        case .antigravity: "Antigravity"
        case .opencode: "OpenCode"
        case .hermes: "Hermes"
        case .zcode: "ZCode"
        case .pi: "Pi"
        case .grok: "Grok Build"
        case .mimocode: "MiMo Code"
        case .kimi: "Kimi Code"
        case .dsh: "DeepSeek Harness"
        case .droid: "Factory Droid"
        case .ohmypi, .codebuddy, .cursor, .copilot, .qwen, .kiro, .cline: displayName
        }
    }

    public var assetName: String? {
        switch self {
        case .claude: "agent-claude"
        case .codex: "agent-codex"
        case .antigravity: "agent-antigravity"
        case .opencode: "agent-opencode"
        case .hermes: "agent-hermes"
        case .zcode, .pi, .grok, .mimocode, .kimi, .dsh, .droid, .ohmypi, .codebuddy, .cursor, .copilot, .qwen, .kiro, .cline: nil
        }
    }

    /// Monochrome brand marks inherit the active theme foreground color.
    public var isTemplateIcon: Bool {
        switch self {
        case .codex, .opencode, .hermes, .zcode, .pi, .grok, .mimocode, .kimi, .dsh, .droid, .ohmypi, .codebuddy, .cursor, .copilot, .qwen, .kiro, .cline: true
        case .claude, .antigravity: false
        }
    }

    public static func from(apiID: String) -> AgentProvider {
        switch apiID.lowercased() {
        case "claude", "claude_code": return .claude
        case "codex": return .codex
        case "antigravity", "agy": return .antigravity
        case "opencode": return .opencode
        case "hermes": return .hermes
        case "zcode": return .zcode
        case "pi": return .pi
        case "grok": return .grok
        case "mimocode": return .mimocode
        case "kimi", "kimi-code", "kimicode": return .kimi
        case "dsh", "deepseek", "deepseek-harness": return .dsh
        case "droid", "factory", "factory-droid", "factorydroid": return .droid
        case "ohmypi", "oh-my-pi", "oh my pi", "omp": return .ohmypi
        case "codebuddy", "codebuddy-code", "cbc": return .codebuddy
        case "cursor", "cursor-agent", "cursor agent": return .cursor
        case "copilot", "github copilot", "github copilot cli", "github-copilot": return .copilot
        case "qwen", "qwen code", "qwen-code", "qwencode": return .qwen
        case "kiro", "kiro-cli", "kiro cli": return .kiro
        case "cline": return .cline
        default: return .claude
        }
    }
}

public enum ThreadStatus: String, Codable, Hashable, Sendable {
    case waiting
    case running
    case ready
}

public enum ApprovalDecision: String, Codable, Hashable, Sendable {
    case approved
    case alwaysAllowed
    case denied
}

public struct PermissionMode: Identifiable, Hashable, Codable, Sendable {
    public let rawValue: String
    let wireValue: String
    private let label: String
    private let localizationKey: String?
    public var id: String { rawValue }

    public static let host = Self(key: "host", wireValue: "")
    public static let ask = Self(key: "ask", wireValue: "ask")
    public static let autoEdit = Self(key: "autoEdit", wireValue: "auto_edit")
    public static let planOnly = Self(key: "planOnly", wireValue: "plan_only")
    public static let allCases: [Self] = [.host, .ask, .autoEdit, .planOnly]

    private init(key: String, wireValue: String) {
        self.rawValue = key
        self.wireValue = wireValue
        self.label = key
        self.localizationKey = "perm.\(key)"
    }

    public init?(rawValue: String) {
        guard let mode = Self.allCases.first(where: { $0.rawValue == rawValue }) else { return nil }
        self = mode
    }

    init(nativeID: String, label: String) {
        self.rawValue = nativeID
        self.wireValue = nativeID
        self.label = label
        self.localizationKey = nil
    }

    public func localizedTitle(_ l10n: CoveL10n) -> String {
        localizationKey.map { l10n.t($0) } ?? label
    }
}

public enum WorkspaceMode: String, CaseIterable, Identifiable, Codable, Sendable {
    case worktree
    case mainRepo
    case quick

    public var id: String { rawValue }

    public var title: String {
        localizedTitle(.current)
    }

    public func localizedTitle(_ l10n: CoveL10n) -> String {
        switch self {
        case .worktree: l10n.t("ws.worktree")
        case .mainRepo: l10n.t("ws.mainRepo")
        case .quick: l10n.t("ws.quick")
        }
    }

    public var apiValue: String {
        switch self {
        case .worktree: "worktree"
        case .mainRepo: "main"
        case .quick: "quick"
        }
    }
}

public enum InboxFilter: String, CaseIterable, Identifiable, Sendable {
    case all
    case active
    case ready

    public var id: String { rawValue }
}

public enum DetailTab: String, CaseIterable, Identifiable, Sendable {
    case chat
    case diff

    public var id: String { rawValue }
}

public enum AppThemeMode: String, CaseIterable, Identifiable, Codable, Sendable {
    case system
    case light
    case dark

    public var id: String { rawValue }

    public var title: String {
        localizedTitle(.current)
    }

    public func localizedTitle(_ l10n: CoveL10n) -> String {
        switch self {
        case .system: l10n.t("theme.system")
        case .light: l10n.t("theme.light")
        case .dark: l10n.t("theme.dark")
        }
    }
}

public enum PushChannel: String, CaseIterable, Identifiable, Codable, Sendable {
    case apnsDirect
    case bark
    case ntfy

    public var id: String { rawValue }

    public var title: String {
        localizedTitle(.current)
    }

    public func localizedTitle(_ l10n: CoveL10n) -> String {
        switch self {
        case .apnsDirect: l10n.t("push.apns")
        case .bark: l10n.t("push.bark")
        case .ntfy: l10n.t("push.ntfy")
        }
    }
}

public struct PlanStep: Identifiable, Hashable, Codable, Sendable {
    public enum Status: String, Codable, Hashable, Sendable {
        case pending
        case inProgress
        case done
    }

    public let id: String
    public var title: String
    public var status: Status

    public init(id: String = UUID().uuidString, title: String, status: Status) {
        self.id = id
        self.title = title
        self.status = status
    }
}

public struct ToolCallRecord: Identifiable, Hashable, Codable, Sendable {
    public enum Kind: String, Codable, Hashable, Sendable {
        case read
        case edit
        case command
        case reasoning
        case status
    }

    public let id: String
    public var kind: Kind
    public var label: String
    public var durationText: String
    public var isRunning: Bool
    public var output: String
    public var failed: Bool?
    public var hookName: String?

    public init(
        id: String = UUID().uuidString,
        kind: Kind,
        label: String,
        durationText: String,
        isRunning: Bool = false,
        output: String,
        failed: Bool? = nil,
        hookName: String? = nil
    ) {
        self.id = id
        self.kind = kind
        self.label = label
        self.durationText = durationText
        self.isRunning = isRunning
        self.output = output
        self.failed = failed
        self.hookName = hookName
    }
}

public struct ApprovalGate: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let threadID: String
    public var repoName: String
    public var branch: String
    public var worktreeRelativePath: String
    public var provider: AgentProvider
    public var toolName: String
    public var command: String
    public var timestampText: String
    public var decision: ApprovalDecision?

    public var isPending: Bool { decision == nil }
}

public struct DiffLine: Identifiable, Hashable, Codable, Sendable {
    public enum Kind: String, Codable, Hashable, Sendable {
        case context
        case addition
        case deletion
    }

    public let id: String
    public let kind: Kind
    public let lineNumber: Int
    public let text: String

    public init(id: String = UUID().uuidString, kind: Kind, lineNumber: Int, text: String) {
        self.id = id
        self.kind = kind
        self.lineNumber = lineNumber
        self.text = text
    }
}

public struct DiffFile: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let name: String
    public let path: String
    public let changeKind: String // "M", "A", "D"
    public let added: Int
    public let deleted: Int
    public let hunkHeader: String
    public let lines: [DiffLine]
}

public struct AgentQuestionnaire: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let items: [AgentQuestion]
    public let can_cancel: Bool
    public let async: Bool?
    public let before_text: String?
    public let after_text: String?

    func canSubmit(_ answers: [AgentQuestionAnswer]) -> Bool {
        let answered = answers.map { !$0.selected.isEmpty || !$0.other.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
        return answers.count == items.count && answered.contains(true) && zip(items, answered).allSatisfy { !$0.0.required || $0.1 }
    }
}

public struct AgentQuestion: Hashable, Codable, Sendable {
    public struct Option: Hashable, Codable, Sendable {
        public let label: String
        public let description: String
        public let recommended: Bool
    }

    public let prompt: String
    public let options: [Option]?
    public let multi_select: Bool
    public let has_other: Bool
    public let required: Bool
    public let is_secret: Bool?
}

public struct AgentQuestionAnswer: Hashable, Sendable {
    var selected: [Int] = []
    var other: String = ""
}

public struct ChatImage: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let alt: String
    public let url: URL?
    public let markdown: String?
    public let width: Int?
    public let height: Int?

    public init(
        id: String,
        alt: String,
        url: URL? = nil,
        markdown: String? = nil,
        width: Int? = nil,
        height: Int? = nil
    ) {
        self.id = id
        self.alt = alt
        self.url = url
        self.markdown = markdown
        self.width = width
        self.height = height
    }

    var clampedAspectRatio: CGFloat? {
        guard let width, let height, width > 0, height > 0 else { return nil }
        return min(max(CGFloat(width) / CGFloat(height), 0.35), 3.5)
    }
}

public struct ChatFile: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let name: String
    public let path: String?
    public let size: Int64?
    public let version: String?
    public let mimeType: String?
    public let links: [String]?
    public let attached: Bool?

    enum CodingKeys: String, CodingKey {
        case id, name, path, size, version
        case mimeType = "mime_type"
        case links, attached
    }

    public init(
        id: String,
        name: String,
        path: String? = nil,
        size: Int64? = nil,
        version: String? = nil,
        mimeType: String? = nil,
        links: [String]? = nil,
        attached: Bool? = nil
    ) {
        self.id = id
        self.name = name
        self.path = path
        self.size = size
        self.version = version
        self.mimeType = mimeType
        self.links = links
        self.attached = attached
    }

    private static let deliverableExtensions: Set<String> = [
        "pdf",
        "doc", "docx", "xls", "xlsx", "ppt", "pptx",
        "csv", "tsv", "rtf", "epub",
        "odt", "ods", "odp", "pages", "numbers", "key",
        "zip", "tar", "gz", "tgz", "7z", "rar",
        "mp3", "wav", "m4a", "flac", "ogg",
        "mp4", "mov", "webm", "mkv",
        "html", "htm",
        "apk", "dmg", "pkg", "msi", "exe",
        "ics", "vcf",
    ]

    public var fileExtension: String {
        (name as NSString).pathExtension.lowercased()
    }

    public var isDeliverableDocument: Bool {
        Self.deliverableExtensions.contains(fileExtension)
    }

    public var formattedSize: String? {
        guard let size, size > 0 else { return nil }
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

    static func normalizeMatchKey(_ raw: String) -> String {
        var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !s.isEmpty else { return "" }
        if s.hasPrefix("<"), s.hasSuffix(">"), s.count > 2 {
            s = String(s.dropFirst().dropLast()).trimmingCharacters(in: .whitespacesAndNewlines)
        }
        if s.lowercased().hasPrefix("file://"), let parsed = URL(string: s) {
            s = parsed.path
        }
        if let hash = s.firstIndex(of: "#") {
            s = String(s[..<hash])
        }
        if let query = s.firstIndex(of: "?") {
            s = String(s[..<query])
        }
        if let decoded = s.removingPercentEncoding {
            s = decoded
        }
        s = stripColonLineSuffix(s)
        s = s.replacingOccurrences(of: "\\", with: "/")
        while s.hasPrefix("./") {
            s = String(s.dropFirst(2))
        }
        return s.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private static func stripColonLineSuffix(_ input: String) -> String {
        var current = input
        while let idx = current.lastIndex(of: ":") {
            let offset = current.distance(from: current.startIndex, to: idx)
            if offset <= 1 { break }
            let suffix = String(current[current.index(after: idx)...])
            let parts = suffix.split(separator: "-", omittingEmptySubsequences: false)
            guard parts.count <= 2, !parts.isEmpty,
                  parts.allSatisfy({ !$0.isEmpty && $0.allSatisfy(\.isNumber) }) else {
                break
            }
            current = String(current[..<idx])
        }
        return current
    }
}

public struct ChatTurn: Identifiable, Hashable, Codable, Sendable {
    public enum Role: String, Codable, Hashable, Sendable {
        case user
        case assistant
    }

    public let id: String
    public let role: Role
    public var text: String
    public var attachedSummary: String?
    public var reasoningDuration: String?
    public var reasoningSteps: [String]
    public var planSteps: [PlanStep]
    public var tools: [ToolCallRecord]
    public var isStreaming: Bool
    public var questions: [AgentQuestionnaire]?
    public var changedFiles: [DiffFile]?
    public var images: [ChatImage]?
    public var files: [ChatFile]?
    public var timeline: [ChatTimelineEntry]?

    var assistantProse: String { questions?.first?.before_text ?? text }

    public var cardFiles: [ChatFile] {
        Array((files ?? []).filter { ($0.attached ?? false) || $0.isDeliverableDocument }.prefix(8))
    }

    public func matchFile(for url: URL) -> ChatFile? {
        if let scheme = url.scheme?.lowercased(),
           scheme == "http" || scheme == "https" || scheme == "mailto" || scheme == "cove" {
            return nil
        }
        if let hit = matchFile(for: url.absoluteString) {
            return hit
        }
        if url.isFileURL {
            return matchFile(for: url.path)
        }
        return matchFile(for: url.relativeString)
    }

    public func matchFile(for rawDest: String) -> ChatFile? {
        guard let files, !files.isEmpty else { return nil }
        let trimmed = rawDest.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, !trimmed.hasPrefix("#") else { return nil }
        let lower = trimmed.lowercased()
        if lower.hasPrefix("http://") || lower.hasPrefix("https://")
            || lower.hasPrefix("mailto:") || lower.hasPrefix("cove://") {
            return nil
        }
        for file in files {
            if let links = file.links, links.contains(trimmed) {
                return file
            }
        }
        let normDest = ChatFile.normalizeMatchKey(trimmed)
        guard !normDest.isEmpty else { return nil }
        for file in files {
            if let links = file.links, links.contains(where: { ChatFile.normalizeMatchKey($0) == normDest }) {
                return file
            }
            if let p = file.path {
                let normPath = ChatFile.normalizeMatchKey(p)
                if normPath == normDest || (!normPath.isEmpty && normDest.hasSuffix("/" + normPath)) {
                    return file
                }
            }
            if ChatFile.normalizeMatchKey(file.name) == normDest {
                return file
            }
        }
        return nil
    }

    public init(
        id: String = UUID().uuidString,
        role: Role,
        text: String,
        attachedSummary: String? = nil,
        reasoningDuration: String? = nil,
        reasoningSteps: [String] = [],
        planSteps: [PlanStep] = [],
        tools: [ToolCallRecord] = [],
        isStreaming: Bool = false,
        questions: [AgentQuestionnaire]? = nil,
        timeline: [ChatTimelineEntry]? = nil,
        images: [ChatImage]? = nil,
        files: [ChatFile]? = nil,
        changedFiles: [DiffFile]? = nil
    ) {
        self.id = id
        self.role = role
        self.text = text
        self.attachedSummary = attachedSummary
        self.reasoningDuration = reasoningDuration
        self.reasoningSteps = reasoningSteps
        self.planSteps = planSteps
        self.tools = tools
        self.isStreaming = isStreaming
        self.questions = questions
        self.timeline = timeline
        self.images = images
        self.files = files
        self.changedFiles = changedFiles
    }
}

enum QueueAction: String, CaseIterable {
    case promote
    case send
    case remove

    func label(isRunning: Bool) -> String {
        switch self {
        case .promote: "chat.queuePromote"
        case .send: isRunning ? "chat.queueSteerNow" : "chat.queueSendNow"
        case .remove: "chat.queueRemove"
        }
    }
}

public struct SlashCommand: Identifiable, Hashable, Codable, Sendable {
    public var id: String { name }
    public let name: String
    public let description: String
    public let inputHint: String

    public init(name: String, description: String = "", inputHint: String = "") {
        self.name = name
        self.description = description
        self.inputHint = inputHint
    }

    private enum CodingKeys: String, CodingKey {
        case name = "Name"
        case description = "Description"
        case inputHint = "InputHint"
        case nameLower = "name"
        case descriptionLower = "description"
        case inputHintLower = "input_hint"
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.name = try c.decodeIfPresent(String.self, forKey: .name)
            ?? c.decodeIfPresent(String.self, forKey: .nameLower)
            ?? ""
        self.description = try c.decodeIfPresent(String.self, forKey: .description)
            ?? c.decodeIfPresent(String.self, forKey: .descriptionLower)
            ?? ""
        self.inputHint = try c.decodeIfPresent(String.self, forKey: .inputHint)
            ?? c.decodeIfPresent(String.self, forKey: .inputHintLower)
            ?? ""
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(name, forKey: .name)
        try c.encode(description, forKey: .description)
        try c.encode(inputHint, forKey: .inputHint)
    }

    public var cleanName: String {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.hasPrefix("/") ? String(trimmed.dropFirst()) : trimmed
    }

    public var insertionText: String {
        "/\(cleanName) "
    }

    public static func matching(for composerText: String, in commands: [SlashCommand]) -> [SlashCommand] {
        guard !commands.isEmpty, composerText.hasPrefix("/") else { return [] }
        let afterSlash = String(composerText.dropFirst())
        if afterSlash.contains(where: \.isWhitespace) {
            return []
        }
        let valid = commands.filter { !$0.cleanName.isEmpty }
        if afterSlash.isEmpty {
            return valid
        }
        let query = afterSlash.lowercased()
        let prefixMatches = valid.filter { $0.cleanName.lowercased().hasPrefix(query) }
        let prefixKeys = Set(prefixMatches.map { $0.cleanName.lowercased() })
        let containsMatches = valid.filter { cmd in
            let lower = cmd.cleanName.lowercased()
            guard !prefixKeys.contains(lower) else { return false }
            return lower.contains(query) || cmd.description.lowercased().contains(query)
        }
        return prefixMatches + containsMatches
    }
}

public struct ServiceTierOption: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public let name: String

    public init(id: String, name: String) {
        self.id = id
        self.name = name
    }

    public var displayName: String {
        name.isEmpty ? id : name
    }
}

public struct PRCheck: Identifiable, Hashable, Codable, Sendable {
    public var id: String { "\(name)|\(runID)|\(url)" }
    public let name: String
    public let url: String
    public let runID: String
    public let state: String

    public init(name: String, url: String = "", runID: String = "", state: String = "") {
        self.name = name
        self.url = url
        self.runID = runID
        self.state = state
    }

    private enum CodingKeys: String, CodingKey {
        case name = "Name"
        case url = "URL"
        case runID = "RunID"
        case state = "State"
        case nameLower = "name"
        case urlLower = "url"
        case runIDLower = "run_id"
        case stateLower = "state"
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.name = try c.decodeIfPresent(String.self, forKey: .name)
            ?? c.decodeIfPresent(String.self, forKey: .nameLower)
            ?? ""
        self.url = try c.decodeIfPresent(String.self, forKey: .url)
            ?? c.decodeIfPresent(String.self, forKey: .urlLower)
            ?? ""
        self.runID = try c.decodeIfPresent(String.self, forKey: .runID)
            ?? c.decodeIfPresent(String.self, forKey: .runIDLower)
            ?? ""
        self.state = try c.decodeIfPresent(String.self, forKey: .state)
            ?? c.decodeIfPresent(String.self, forKey: .stateLower)
            ?? ""
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(name, forKey: .name)
        try c.encode(url, forKey: .url)
        try c.encode(runID, forKey: .runID)
        try c.encode(state, forKey: .state)
    }

    public var normalizedState: String {
        state.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    }
}

public struct PRComment: Identifiable, Hashable, Codable, Sendable {
    public var id: String { "\(path):\(line):\(url):\(body.prefix(24))" }
    public let path: String
    public let body: String
    public let url: String
    public let line: Int
    public let outdated: Bool

    public init(path: String = "", body: String, url: String = "", line: Int = 0, outdated: Bool = false) {
        self.path = path
        self.body = body
        self.url = url
        self.line = line
        self.outdated = outdated
    }

    private enum CodingKeys: String, CodingKey {
        case path = "Path"
        case body = "Body"
        case url = "URL"
        case line = "Line"
        case outdated = "Outdated"
        case pathLower = "path"
        case bodyLower = "body"
        case urlLower = "url"
        case lineLower = "line"
        case outdatedLower = "outdated"
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.path = try c.decodeIfPresent(String.self, forKey: .path)
            ?? c.decodeIfPresent(String.self, forKey: .pathLower)
            ?? ""
        self.body = try c.decodeIfPresent(String.self, forKey: .body)
            ?? c.decodeIfPresent(String.self, forKey: .bodyLower)
            ?? ""
        self.url = try c.decodeIfPresent(String.self, forKey: .url)
            ?? c.decodeIfPresent(String.self, forKey: .urlLower)
            ?? ""
        self.line = try c.decodeIfPresent(Int.self, forKey: .line)
            ?? c.decodeIfPresent(Int.self, forKey: .lineLower)
            ?? 0
        self.outdated = try c.decodeIfPresent(Bool.self, forKey: .outdated)
            ?? c.decodeIfPresent(Bool.self, forKey: .outdatedLower)
            ?? false
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(path, forKey: .path)
        try c.encode(body, forKey: .body)
        try c.encode(url, forKey: .url)
        try c.encode(line, forKey: .line)
        try c.encode(outdated, forKey: .outdated)
    }
}

public struct PRDetails: Hashable, Codable, Sendable {
    public let found: Bool
    public let number: String
    public let url: String
    public let title: String
    public let state: String
    public let reviewDecision: String
    public let headRefName: String
    public let headRefOID: String
    public let isDraft: Bool
    public let ci: String
    public let checks: [PRCheck]
    public let comments: [PRComment]
    public let partial: Bool

    public init(
        found: Bool = false,
        number: String = "",
        url: String = "",
        title: String = "",
        state: String = "",
        reviewDecision: String = "",
        headRefName: String = "",
        headRefOID: String = "",
        isDraft: Bool = false,
        ci: String = "",
        checks: [PRCheck] = [],
        comments: [PRComment] = [],
        partial: Bool = false
    ) {
        self.found = found
        self.number = number
        self.url = url
        self.title = title
        self.state = state
        self.reviewDecision = reviewDecision
        self.headRefName = headRefName
        self.headRefOID = headRefOID
        self.isDraft = isDraft
        self.ci = ci
        self.checks = checks
        self.comments = comments
        self.partial = partial
    }

    private enum CodingKeys: String, CodingKey {
        case found, number, url, title, state, ci, checks, comments, partial
        case reviewDecision = "review_decision"
        case headRefName = "head_ref_name"
        case headRefOID = "head_ref_oid"
        case isDraft = "is_draft"
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.found = try c.decodeIfPresent(Bool.self, forKey: .found) ?? false
        self.number = try c.decodeIfPresent(String.self, forKey: .number) ?? ""
        self.url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
        self.title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        self.state = try c.decodeIfPresent(String.self, forKey: .state) ?? ""
        self.reviewDecision = try c.decodeIfPresent(String.self, forKey: .reviewDecision) ?? ""
        self.headRefName = try c.decodeIfPresent(String.self, forKey: .headRefName) ?? ""
        self.headRefOID = try c.decodeIfPresent(String.self, forKey: .headRefOID) ?? ""
        self.isDraft = try c.decodeIfPresent(Bool.self, forKey: .isDraft) ?? false
        self.ci = try c.decodeIfPresent(String.self, forKey: .ci) ?? ""
        self.checks = try c.decodeIfPresent([PRCheck].self, forKey: .checks) ?? []
        self.comments = try c.decodeIfPresent([PRComment].self, forKey: .comments) ?? []
        self.partial = try c.decodeIfPresent(Bool.self, forKey: .partial) ?? false
    }
}

public struct PRRunRerunResult: Hashable, Codable, Sendable {
    public let ok: Bool
    public let output: String

    public init(ok: Bool = true, output: String = "") {
        self.ok = ok
        self.output = output
    }

    private enum CodingKeys: String, CodingKey { case ok, output }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.ok = try c.decodeIfPresent(Bool.self, forKey: .ok) ?? false
        self.output = try c.decodeIfPresent(String.self, forKey: .output) ?? ""
    }
}

public struct GitCommitResult: Hashable, Codable, Sendable {
    public let ok: Bool
    public let output: String

    public init(ok: Bool = true, output: String = "") {
        self.ok = ok
        self.output = output
    }

    private enum CodingKeys: String, CodingKey { case ok, output }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.ok = try c.decodeIfPresent(Bool.self, forKey: .ok) ?? false
        self.output = try c.decodeIfPresent(String.self, forKey: .output) ?? ""
    }
}

public struct CreatePRResult: Hashable, Codable, Sendable {
    public let number: String
    public let url: String

    public init(number: String, url: String = "") {
        self.number = number
        self.url = url
    }

    private enum CodingKeys: String, CodingKey { case number, url }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.number = try c.decodeIfPresent(String.self, forKey: .number) ?? ""
        self.url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
    }
}

public func coveEffortDisplayLabel(_ raw: String, l10n: CoveL10n = .current) -> String {
    switch raw.lowercased() {
    case "low": l10n.t("model.effort.low")
    case "medium": l10n.t("model.effort.medium")
    case "high": l10n.t("model.effort.high")
    case "xhigh", "extra_high", "extra-high": l10n.t("model.effort.xhigh")
    case "max": l10n.t("model.effort.max")
    case "ultra": l10n.t("model.effort.ultra")
    default: raw
    }
}

public struct AgentThread: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var title: String
    public var snippet: String
    public var repoName: String
    public var branch: String
    public var baseBranch: String
    public var workspace: String = "worktree"
    public var provider: AgentProvider
    public var model: String
    public var modelID: String = ""
    public var effort: String = ""
    public var hostPermissionMode: String? = nil
    public var permissions: [PermissionMode]? = nil
    public var status: ThreadStatus
    public var timeLabel: String
    public var added: Int
    public var deleted: Int
    public var prNumber: String?
    public var messages: [ChatTurn]
    public var diffs: [DiffFile]
    public var queuedMessages: [ChatTurn]? = nil
    public var canManageQueue: Bool? = nil
    public var unread: Bool? = nil
    public var serviceTier: String = ""
    public var currentTier: String = ""
    public var serviceTiers: [ServiceTierOption]? = nil
    public var availableCommands: [SlashCommand]? = nil
    public var reviewNotes: [ReviewNote] = []

    /// Mirrors Android's `effectiveServiceTier`: explicit selection wins over host-reported current tier.
    public var effectiveServiceTier: String {
        serviceTier.isEmpty ? currentTier : serviceTier
    }

    var hasPendingQuestion: Bool {
        messages.last.map { $0.isStreaming && $0.questions?.contains { $0.async != true } == true } ?? false
    }
}

public enum HostConnectionState: Equatable, Sendable {
    case disconnected
    case live
    case reconnecting
    case offline
}

public struct HostProfile: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var name: String
    public var tailscaleHost: String
    public var latencyMs: Int
    public var isOnline: Bool
    public var sseConnected: Bool
    public var version: String
    public var latencyHistory: [Double]
    public var capabilities: [String]

    public init(
        id: String,
        name: String,
        tailscaleHost: String,
        latencyMs: Int,
        isOnline: Bool,
        sseConnected: Bool,
        version: String,
        latencyHistory: [Double],
        capabilities: [String] = []
    ) {
        self.id = id
        self.name = name
        self.tailscaleHost = tailscaleHost
        self.latencyMs = latencyMs
        self.isOnline = isOnline
        self.sseConnected = sseConnected
        self.version = version
        self.latencyHistory = latencyHistory
        self.capabilities = capabilities
    }

    public func hasCapability(_ cap: String) -> Bool {
        capabilities.contains(cap)
    }

    public var supportsAPNS: Bool { hasCapability("push_apns") }
    public var supportsTerminals: Bool { hasCapability("terminals") }
    public var supportsFileRange: Bool { hasCapability("file_range") }
    public var advertisesBots: Bool { hasCapability("bots") }
    public var supportsBotAttachments: Bool { hasCapability("bot_attachments") }
    /// Older hosts predating capability negotiation omit `capabilities`; keep file/notes entry points available there.
    public var supportsFiles: Bool { hasCapability("files") || capabilities.isEmpty }
    public var supportsReviewNotes: Bool { hasCapability("review_notes") || capabilities.isEmpty }
    public var supportsPR: Bool {
        hasCapability("pr")
            || capabilities.isEmpty
            || (!hasCapability("files") && !hasCapability("review_notes") && !hasCapability("service_tier"))
    }
    public var supportsServiceTier: Bool {
        hasCapability("service_tier")
            || capabilities.isEmpty
            || (!hasCapability("files") && !hasCapability("pr") && !hasCapability("review_notes"))
    }
}

public struct HostRepo: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var name: String
    public var path: String
    public var baseBranch: String
    public var branches: [String]
}

public struct HostModelOption: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var label: String
    public var defaultEffort: String
    public var efforts: [String]

    public init(id: String, label: String, defaultEffort: String = "", efforts: [String] = []) {
        self.id = id
        self.label = label
        self.defaultEffort = defaultEffort
        self.efforts = efforts
    }
}

public struct HostAgent: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var provider: AgentProvider
    public var name: String
    public var label: String
    public var enabled: Bool
    public var installed: Bool
    public var defaultModel: String
    public var models: [HostModelOption] = []
    public var permissions: [PermissionMode]? = nil
}

public struct HostDirEntry: Identifiable, Hashable, Codable, Sendable {
    public var id: String { path }
    public let name: String
    public let path: String
    public let isGitRepo: Bool
}

public struct HostDirListing: Hashable, Codable, Sendable {
    public let currentPath: String
    public let parentPath: String?
    public let isGitRepo: Bool
    public let entries: [HostDirEntry]
}

public struct ComposerChip: Identifiable, Hashable, Sendable {
    public enum Kind: Hashable, Sendable {
        case file
        case image
    }

    public let id: String
    public let label: String
    public let kind: Kind
    public let attachmentData: Data?
    let attachmentThreadID: String?

    public init(id: String = UUID().uuidString, label: String, kind: Kind) {
        self.init(id: id, label: label, kind: kind, attachmentData: nil, attachmentThreadID: nil)
    }

    init(id: String = UUID().uuidString, label: String, kind: Kind, attachmentData: Data?, attachmentThreadID: String?) {
        self.id = id
        self.label = label
        self.kind = kind
        self.attachmentData = attachmentData
        self.attachmentThreadID = attachmentThreadID
    }

    static let maxAttachmentBytes = 10 * 1024 * 1024

    var summaryLabel: String {
        kind == .file && attachmentData == nil ? "@\(label)" : "[\(label)]"
    }
}

public struct ToastBanner: Equatable, Sendable {
    public let id: UUID
    public let title: String
    public let subtitle: String
    public let targetThreadID: String?

    public init(title: String, subtitle: String, targetThreadID: String? = nil) {
        self.id = UUID()
        self.title = title
        self.subtitle = subtitle
        self.targetThreadID = targetThreadID
    }
}

public struct NewTaskDraft: Sendable {
    public var repoName: String
    public var repoPath: String
    public var workspaceMode: WorkspaceMode
    public var baseBranch: String
    public var provider: AgentProvider
    public var prompt: String
    public var permissionMode: PermissionMode
    public var model: HostModelOption?
    public var effort: String
    public var serviceTier: String

    public init(
        repoName: String = "",
        repoPath: String = "",
        workspaceMode: WorkspaceMode = .worktree,
        baseBranch: String = "main",
        provider: AgentProvider = .claude,
        prompt: String = "",
        permissionMode: PermissionMode = .host,
        model: HostModelOption? = nil,
        effort: String = "",
        serviceTier: String = ""
    ) {
        self.model = model
        self.repoName = repoName
        self.repoPath = repoPath
        self.workspaceMode = workspaceMode
        self.baseBranch = baseBranch
        self.provider = provider
        self.prompt = prompt
        self.permissionMode = permissionMode
        self.effort = effort
        self.serviceTier = serviceTier
    }
}

public struct PairedDeviceInfo: Identifiable, Hashable, Sendable {
    public let id: String
    public let name: String
    public let pairedAtText: String
    public let lastSeenText: String
    public let isCurrentDevice: Bool

    public init(
        id: String,
        name: String,
        pairedAtText: String,
        lastSeenText: String,
        isCurrentDevice: Bool = false
    ) {
        self.id = id
        self.name = name
        self.pairedAtText = pairedAtText
        self.lastSeenText = lastSeenText
        self.isCurrentDevice = isCurrentDevice
    }
}

extension Array where Element == ToolCallRecord {
    func groupedHookRuns() -> [[ToolCallRecord]] {
        var rows: [[ToolCallRecord]] = []
        for tool in self {
            if tool.kind == .status, let name = tool.hookName, !name.isEmpty,
               let previous = rows.last?.last, previous.kind == .status, previous.hookName == name {
                rows[rows.count - 1].append(tool)
            } else {
                rows.append([tool])
            }
        }
        return rows
    }
}
