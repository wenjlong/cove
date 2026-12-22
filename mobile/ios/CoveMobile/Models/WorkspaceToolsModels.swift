import Foundation

// MARK: - Thread File Browser / Editor DTOs (`internal/core/remote_types.go`)

/// One file or subdirectory inside a thread's workspace root (`core.FileEntry`).
public struct ThreadFileEntry: Identifiable, Hashable, Codable, Sendable {
    public var id: String { path }
    public let name: String
    public let path: String
    public let isDir: Bool
    public let size: Int64

    public init(name: String, path: String, isDir: Bool, size: Int64 = 0) {
        self.name = name
        self.path = path
        self.isDir = isDir
        self.size = size
    }

    private enum CodingKeys: String, CodingKey {
        case name, path
        case isDir = "is_dir"
        case size
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        self.isDir = try c.decodeIfPresent(Bool.self, forKey: .isDir) ?? false
        self.size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(name, forKey: .name)
        try c.encode(path, forKey: .path)
        try c.encode(isDir, forKey: .isDir)
        try c.encode(size, forKey: .size)
    }

    public var symbolName: String {
        if isDir { return "folder" }
        let ext = (name as NSString).pathExtension.lowercased()
        switch ext {
        case "png", "jpg", "jpeg", "gif", "webp", "bmp", "svg", "heic": return "photo"
        case "md", "markdown", "txt", "log": return "doc.text"
        case "swift", "go", "js", "ts", "tsx", "jsx", "py", "rb", "rs", "java", "kt", "c", "cc", "cpp", "h", "hpp", "json", "yaml", "yml", "toml", "xml", "html", "css", "sh": return "chevron.left.forwardslash.chevron.right"
        default: return "doc"
        }
    }

    public var formattedSize: String? {
        guard !isDir, size > 0 else { return nil }
        return ByteCountFormatter.string(fromByteCount: size, countStyle: .file)
    }
}

/// Content of a file read from a thread's workspace root (`core.FileContent`).
public struct ThreadFileContent: Hashable, Codable, Sendable {
    public let path: String
    public let content: String
    public let size: Int64
    public let binary: Bool
    public let truncated: Bool
    public let readOnly: Bool

    public init(
        path: String,
        content: String = "",
        size: Int64 = 0,
        binary: Bool = false,
        truncated: Bool = false,
        readOnly: Bool = false
    ) {
        self.path = path
        self.content = content
        self.size = size
        self.binary = binary
        self.truncated = truncated
        self.readOnly = readOnly
    }

    private enum CodingKeys: String, CodingKey {
        case path, content, size, binary, truncated
        case readOnly = "read_only"
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        self.content = try c.decodeIfPresent(String.self, forKey: .content) ?? ""
        self.size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        self.binary = try c.decodeIfPresent(Bool.self, forKey: .binary) ?? false
        self.truncated = try c.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        self.readOnly = try c.decodeIfPresent(Bool.self, forKey: .readOnly) ?? false
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(path, forKey: .path)
        try c.encode(content, forKey: .content)
        try c.encode(size, forKey: .size)
        try c.encode(binary, forKey: .binary)
        try c.encode(truncated, forKey: .truncated)
        try c.encode(readOnly, forKey: .readOnly)
    }

    /// Binary, truncated, and host-flagged read-only files are never editable.
    public var isEditable: Bool {
        !binary && !truncated && !readOnly
    }
}

// MARK: - Review Notes DTOs (`config.SavedReviewNote`)

public struct ReviewNoteAnchor: Hashable, Codable, Sendable {
    public var path: String
    public var old: Bool
    public var start: Int
    public var end: Int
    public var offset: Int
    public var context: [String]
    public var digest: String

    public init(
        path: String = "",
        old: Bool = false,
        start: Int = 0,
        end: Int = 0,
        offset: Int = 0,
        context: [String] = [],
        digest: String = ""
    ) {
        self.path = path
        self.old = old
        self.start = start
        self.end = end
        self.offset = offset
        self.context = context
        self.digest = digest
    }

    private enum CodingKeys: String, CodingKey {
        case path, old, start, end, offset, context, digest
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        self.old = try c.decodeIfPresent(Bool.self, forKey: .old) ?? false
        self.start = try c.decodeIfPresent(Int.self, forKey: .start) ?? 0
        self.end = try c.decodeIfPresent(Int.self, forKey: .end) ?? 0
        self.offset = try c.decodeIfPresent(Int.self, forKey: .offset) ?? 0
        self.context = try c.decodeIfPresent([String].self, forKey: .context) ?? []
        self.digest = try c.decodeIfPresent(String.self, forKey: .digest) ?? ""
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(path, forKey: .path)
        try c.encode(old, forKey: .old)
        try c.encode(start, forKey: .start)
        try c.encode(end, forKey: .end)
        try c.encode(offset, forKey: .offset)
        try c.encode(context, forKey: .context)
        try c.encode(digest, forKey: .digest)
    }

    public var wireDictionary: [String: Any] {
        [
            "path": path,
            "old": old,
            "start": start,
            "end": end,
            "offset": offset,
            "context": context,
            "digest": digest
        ]
    }
}

public struct ReviewNote: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var anchor: ReviewNoteAnchor
    public var text: String
    public var resolved: Bool

    public init(
        id: String = "",
        anchor: ReviewNoteAnchor = ReviewNoteAnchor(),
        text: String,
        resolved: Bool = false
    ) {
        self.id = id
        self.anchor = anchor
        self.text = text
        self.resolved = resolved
    }

    private enum CodingKeys: String, CodingKey {
        case id, anchor, text, resolved
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        self.anchor = try c.decodeIfPresent(ReviewNoteAnchor.self, forKey: .anchor) ?? ReviewNoteAnchor()
        self.text = try c.decodeIfPresent(String.self, forKey: .text) ?? ""
        self.resolved = try c.decodeIfPresent(Bool.self, forKey: .resolved) ?? false
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(id, forKey: .id)
        try c.encode(anchor, forKey: .anchor)
        try c.encode(text, forKey: .text)
        try c.encode(resolved, forKey: .resolved)
    }

    public var wireDictionary: [String: Any] {
        [
            "id": id,
            "anchor": anchor.wireDictionary,
            "text": text,
            "resolved": resolved
        ]
    }

    public var lineLabel: String {
        let start = anchor.start
        let end = anchor.end
        if end > start, start > 0 {
            return "\(start)-\(end)"
        }
        return "\(max(start, end))"
    }
}
