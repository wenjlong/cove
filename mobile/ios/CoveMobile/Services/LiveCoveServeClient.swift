import CryptoKit
import Foundation

/// Parsed SSE frame delivered by `GET /api/v1/events`.
public struct CoveSSEFrame: Equatable, Sendable {
    public let seq: UInt64
    public let event: String
    public let data: Data

    public init(seq: UInt64, event: String, data: Data) {
        self.seq = seq
        self.event = event
        self.data = data
    }
}

public enum CoveRemoteError: LocalizedError, Equatable {
    case invalidURL
    case insecurePublicHTTP
    case invalidPairingInput
    case notConnected
    case httpError(Int, String)
    case forbiddenScope(String, String)
    case worktreeIgnored(Int, String)
    case controlConflict(String, String)
    case botsUnsupported
    case unauthorized

    public var errorDescription: String? {
        localizedDescription(using: .current)
    }

    func localizedDescription(using l10n: CoveL10n) -> String {
        switch self {
        case .invalidURL: l10n.t("errors.invalidURL")
        case .insecurePublicHTTP: l10n.t("errors.insecurePublicHTTP")
        case .invalidPairingInput: l10n.t("errors.invalidPairingInput")
        case .notConnected: l10n.t("errors.notConnected")
        case .unauthorized: l10n.t("errors.unauthorized")
        case .forbiddenScope(let scope, _): l10n.tf("errors.forbiddenScope", ["scope": scope])
        case .worktreeIgnored(_, let message): message
        case .controlConflict(let controller, let message):
            controller.isEmpty ? message : l10n.tf("errors.controlConflict", ["device": controller])
        case .botsUnsupported: l10n.t("bots.unsupportedTitle")
        case .httpError(let code, let msg): l10n.tf("errors.http", ["code": "\(code)", "message": msg])
        }
    }
}

/// Transport policy allowing plain HTTP only for localhost, RFC1918 private networks,
/// and Tailscale CGNAT (`100.64.0.0/10`) while requiring HTTPS for public hostnames.
public enum CoveTransportPolicy {
    public static func isPlainHTTPAllowed(host rawHost: String) -> Bool {
        var host = rawHost.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if host.hasPrefix("[") && host.hasSuffix("]") {
            host = String(host.dropFirst().dropLast())
        }
        if host.isEmpty { return false }
        if host == "localhost" || host.hasSuffix(".localhost") || host == "::1" {
            return true
        }
        if let octets = parseIPv4(host) {
            let a = octets[0], b = octets[1]
            if a == 127 { return true }                          // 127.0.0.0/8 loopback
            if a == 10 { return true }                           // 10.0.0.0/8 RFC1918
            if a == 172 && (16...31).contains(b) { return true } // 172.16.0.0/12 RFC1918
            if a == 192 && b == 168 { return true }              // 192.168.0.0/16 RFC1918
            if a == 100 && (64...127).contains(b) { return true } // 100.64.0.0/10 Tailscale CGNAT
            if a == 169 && b == 254 { return true }              // 169.254.0.0/16 link-local
            return false
        }
        // IPv6 ULA (fc00::/7) and link-local (fe80::/10)
        if host.contains(":") {
            let first = host.split(separator: ":", maxSplits: 1).first.map(String.init) ?? ""
            if let value = UInt16(first, radix: 16) {
                if (value & 0xFE00) == 0xFC00 { return true }
                if (value & 0xFFC0) == 0xFE80 { return true }
            }
        }
        return false
    }

    public static func isInsecureHTTP(_ url: URL) -> Bool {
        url.scheme?.lowercased() == "http"
    }

    public static func isInsecureHTTP(rawHost: String) -> Bool {
        guard let url = LiveCoveServeClient.normalizeBaseURL(rawHost) else { return false }
        return isInsecureHTTP(url)
    }

    public static func validate(_ url: URL) throws {
        if isInsecureHTTP(url) {
            guard let host = url.host, isPlainHTTPAllowed(host: host) else {
                throw CoveRemoteError.insecurePublicHTTP
            }
        }
    }

    private static func parseIPv4(_ host: String) -> [Int]? {
        let parts = host.split(separator: ".", omittingEmptySubsequences: false)
        guard parts.count == 4 else { return nil }
        var out: [Int] = []
        out.reserveCapacity(4)
        for p in parts {
            guard let v = Int(p), (0...255).contains(v) else { return nil }
            out.append(v)
        }
        return out
    }
}

/// Incremental byte-level Server-Sent Events parser.
/// NOTE: Do NOT replace with `URLSession.AsyncBytes.lines` — Foundation's
/// `AsyncLineSequence` omits blank lines, which silently swallows SSE `\n\n`
/// event terminators and prevents frames from ever being emitted.
public struct CoveSSEParser: Sendable {
    private var lineBuffer: [UInt8] = []
    private var currentID: UInt64
    private var currentEvent: String = "message"
    private var dataLines: [String] = []

    public init(initialSeq: UInt64 = 0) {
        self.currentID = initialSeq
    }

    public mutating func feed(_ byte: UInt8) -> CoveSSEFrame? {
        if byte == 0x0A { // '\n'
            if lineBuffer.last == 0x0D { // strip optional '\r'
                lineBuffer.removeLast()
            }
            let line = String(decoding: lineBuffer, as: UTF8.self)
            lineBuffer.removeAll(keepingCapacity: true)
            return processLine(line)
        }
        lineBuffer.append(byte)
        return nil
    }

    private mutating func processLine(_ line: String) -> CoveSSEFrame? {
        if line.isEmpty {
            guard !dataLines.isEmpty else { return nil }
            let joined = dataLines.joined(separator: "\n")
            let frame = CoveSSEFrame(seq: currentID, event: currentEvent, data: Data(joined.utf8))
            currentEvent = "message"
            dataLines.removeAll(keepingCapacity: true)
            return frame
        }
        if line.hasPrefix(":") {
            return nil // SSE comment / heartbeat ping
        }
        if line.hasPrefix("id:") {
            let v = line.dropFirst(3).trimmingCharacters(in: .whitespaces)
            if let parsed = UInt64(v) { currentID = parsed }
        } else if line.hasPrefix("event:") {
            currentEvent = line.dropFirst(6).trimmingCharacters(in: .whitespaces)
        } else if line.hasPrefix("data:") {
            var payload = line.dropFirst(5)
            if payload.first == " " { payload = payload.dropFirst() }
            dataLines.append(String(payload))
        }
        return nil
    }
}

/// Real REST + SSE client connecting Cove Mobile directly to `cove serve` over LAN (or HTTPS).
public final class LiveCoveServeClient: CoveBackendClient, Sendable {
    public let credentials: PairedHostCredentials
    let baseURL: URL
    let session: URLSession
    let sseSession: URLSession

    public init(credentials: PairedHostCredentials, session: URLSession = .shared, sseSession: URLSession? = nil) throws {
        guard let url = Self.normalizeBaseURL(credentials.baseURL) else {
            throw CoveRemoteError.invalidURL
        }
        try CoveTransportPolicy.validate(url)
        self.credentials = credentials
        self.baseURL = url
        self.session = session

        if let sseSession {
            self.sseSession = sseSession
        } else {
            let sseCfg = URLSessionConfiguration.ephemeral
            // Apple's CFNetwork rejects Double.infinity as an immediate timeout; use a finite 24h ceiling.
            sseCfg.timeoutIntervalForRequest = 86_400
            sseCfg.timeoutIntervalForResource = 86_400
            sseCfg.requestCachePolicy = .reloadIgnoringLocalCacheData
            self.sseSession = URLSession(configuration: sseCfg)
        }
    }

    // MARK: - URL & Pairing Helpers

    public static func normalizeBaseURL(_ raw: String) -> URL? {
        var trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        if !trimmed.hasPrefix("http://") && !trimmed.hasPrefix("https://") {
            trimmed = "http://" + trimmed
        }
        while trimmed.hasSuffix("/") {
            trimmed.removeLast()
        }
        guard let url = URL(string: trimmed), url.host != nil else {
            return nil
        }
        return url
    }

    /// Parses `cove://pair?host=http://192.168.1.8:8420&code=ABCDEF12`.
    public static func parsePairingURI(_ raw: String) -> (baseURL: String, code: String)? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              comps.scheme?.lowercased() == "cove",
              comps.host?.lowercased() == "pair",
              comps.path.isEmpty || comps.path == "/" else {
            return nil
        }
        let host = comps.queryItems?.first(where: { $0.name == "host" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let code = comps.queryItems?.first(where: { $0.name == "code" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        guard !host.isEmpty,
              !code.isEmpty,
              let hostURL = URL(string: host),
              let hostScheme = hostURL.scheme?.lowercased(),
              hostScheme == "http" || hostScheme == "https",
              let parsedHost = hostURL.host,
              !parsedHost.isEmpty else {
            return nil
        }
        return (host, code)
    }

    /// Exchanges a one-time pairing code with `POST /api/v1/pair`.
    public static func pair(
        rawHost: String,
        code: String,
        deviceName: String,
        clientID: String = "",
        session: URLSession = .shared
    ) async throws -> (PairedHostCredentials, HostProfile) {
        guard let base = normalizeBaseURL(rawHost) else {
            throw CoveRemoteError.invalidURL
        }
        try CoveTransportPolicy.validate(base)
        let cleanCode = code.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanCode.isEmpty else {
            throw CoveRemoteError.invalidPairingInput
        }

        let endpoint = base.appendingPathComponent("api/v1/pair")
        var req = URLRequest(url: endpoint)
        req.httpMethod = "POST"
        req.timeoutInterval = 10
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let id = clientID.isEmpty ? await CoveKeychainStore.clientID() : clientID
        let payload = [
            "code": cleanCode,
            "device_name": deviceName,
            "client_id": id
        ]
        req.httpBody = try JSONSerialization.data(withJSONObject: payload)

        let start = Date()
        let (data, resp) = try await session.data(for: req)
        let latencyMs = max(1, Int(Date().timeIntervalSince(start) * 1000))
        try validateHTTP(resp, data: data)

        let decoded = try JSONDecoder().decode(PairResponseDTO.self, from: data)
        let creds = PairedHostCredentials(
            baseURL: base.absoluteString,
            token: decoded.token,
            deviceID: decoded.device_id,
            hostName: decoded.host.name
        )
        let hostProfile = HostProfile(
            id: decoded.host.id,
            name: decoded.host.name,
            tailscaleHost: decoded.host.tailscale_host.isEmpty ? base.absoluteString : decoded.host.tailscale_host,
            latencyMs: latencyMs,
            isOnline: true,
            sseConnected: true,
            version: decoded.host.version,
            latencyHistory: Array(repeating: Double(latencyMs), count: 10),
            capabilities: decoded.host.capabilities ?? []
        )
        return (creds, hostProfile)
    }

    // MARK: - CoveBackendClient Conformance

    public func fetchSnapshot(refreshDiffs: Bool = false) async throws -> WorkspaceSnapshot {
        let start = Date()
        let query = refreshDiffs ? [URLQueryItem(name: "refresh", value: "1")] : []
        let data = try await send(method: "GET", path: "api/v1/snapshot", queryItems: query, body: nil)
        let latencyMs = max(1, Int(Date().timeIntervalSince(start) * 1000))
        let dto = try Self.makeDecoder().decode(SnapshotDTO.self, from: data)
        return dto.toDomain(baseURL: baseURL.absoluteString, latencyMs: latencyMs)
    }

    public func listDirectory(path: String) async throws -> HostDirListing {
        let query = path.isEmpty ? [] : [URLQueryItem(name: "path", value: path)]
        let data = try await send(method: "GET", path: "api/v1/fs/list", queryItems: query, body: nil)
        let dto = try Self.makeDecoder().decode(DirListingDTO.self, from: data)
        return dto.toDomain()
    }

    public func registerRepo(path: String) async throws -> HostRepo {
        let data = try await send(method: "POST", path: "api/v1/repos", body: ["path": path])
        let dto = try Self.makeDecoder().decode(RepoDTO.self, from: data)
        return dto.toDomain()
    }

    public func fetchThread(id: String) async throws -> AgentThread {
        let data = try await send(method: "GET", path: "api/v1/threads/\(id)", body: nil)
        let dto = try Self.makeDecoder().decode(ThreadDTO.self, from: data)
        return dto.toDomain()
    }

    func fetchMessageImage(
        threadID: String,
        messageID: String,
        image: ChatImage,
        maxDimension: Int = ChatImageCache.defaultMaxPixelSize
    ) async throws -> Data {
        let limit = 10 * 1024 * 1024
        if let url = image.url {
            guard url.scheme == "https" else { throw URLError(.unsupportedURL) }
            // Read in native network chunks via delegate rather than byte-by-byte AsyncBytes
            // while still aborting immediately if MIME or byte count violates our bounds.
            let delegate = BoundedImageDelegate(limit: limit)
            do {
                let (data, response) = try await session.data(
                    for: URLRequest(url: url, timeoutInterval: 20),
                    delegate: delegate
                )
                guard let http = response as? HTTPURLResponse, http.statusCode == 200,
                      response.mimeType?.hasPrefix("image/") == true else {
                    throw URLError(.badServerResponse)
                }
                guard data.count <= limit else { throw URLError(.dataLengthExceedsMaximum) }
                return data
            } catch {
                if let rejected = delegate.rejectionError {
                    throw rejected
                }
                throw error
            }
        }
        let path = "api/v1/threads/\(threadID)/messages/\(messageID)/images/\(image.id)"
        let query = maxDimension > 0 ? [URLQueryItem(name: "w", value: String(maxDimension))] : []
        let data = try await send(method: "GET", path: path, queryItems: query, body: nil)
        guard data.count <= limit else { throw URLError(.dataLengthExceedsMaximum) }
        return data
    }

    /// Streams a host message file to a host-scoped cache location preserving its
    /// filename/extension so QuickLook and iOS Share Sheet display the exact file name.
    func downloadMessageFile(
        threadID: String,
        messageID: String,
        file: ChatFile,
        cacheBaseDirectory: URL? = nil
    ) async throws -> URL {
        let maxBytes: Int64 = 50 * 1024 * 1024
        let rootDir = cacheBaseDirectory ?? FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first!
        let hostDigest = SHA256.hash(data: Data(credentials.baseURL.utf8))
            .prefix(8)
            .map { String(format: "%02x", $0) }
            .joined()
        let safeSegment: (String) -> String = { raw in
            let cleaned = raw.unicodeScalars.map { scalar -> Character in
                let c = Character(scalar)
                if CharacterSet.controlCharacters.contains(scalar) || c == "/" || c == "\\" || c == ":" {
                    return "_"
                }
                return c
            }
            let str = String(cleaned).trimmingCharacters(in: .whitespacesAndNewlines)
            return str.isEmpty || str == "." || str == ".." ? "file" : str
        }
        let versionTag = safeSegment(file.version ?? messageID)
        let slotDir = rootDir
            .appendingPathComponent("CoveDownloadedFiles", isDirectory: true)
            .appendingPathComponent(hostDigest, isDirectory: true)
            .appendingPathComponent("\(safeSegment(threadID))-\(safeSegment(file.id))-\(versionTag)", isDirectory: true)
        let targetURL = slotDir.appendingPathComponent(safeSegment(file.name), isDirectory: false)

        if let attrs = try? FileManager.default.attributesOfItem(atPath: targetURL.path),
           let existingSize = attrs[.size] as? Int64,
           existingSize > 0,
           file.size == nil || existingSize == file.size {
            return targetURL
        }

        let allowed = CharacterSet.urlPathAllowed.subtracting(CharacterSet(charactersIn: "/"))
        let encThread = threadID.addingPercentEncoding(withAllowedCharacters: allowed) ?? threadID
        let encMsg = messageID.addingPercentEncoding(withAllowedCharacters: allowed) ?? messageID
        let encFile = file.id.addingPercentEncoding(withAllowedCharacters: allowed) ?? file.id
        let filePath = "api/v1/threads/\(encThread)/messages/\(encMsg)/files/\(encFile)"
        let rawURL = baseURL.appendingPathComponent(filePath)
        let url: URL
        if var comps = URLComponents(url: rawURL, resolvingAgainstBaseURL: false) {
            comps.queryItems = [URLQueryItem(name: "download", value: "1")]
            url = comps.url ?? rawURL
        } else {
            url = rawURL
        }
        var req = URLRequest(url: url, timeoutInterval: 120)
        req.httpMethod = "GET"
        req.setValue("Bearer \(credentials.token)", forHTTPHeaderField: "Authorization")

        let (tempURL, response) = try await session.download(for: req)
        defer { try? FileManager.default.removeItem(at: tempURL) }
        guard let http = response as? HTTPURLResponse else {
            throw URLError(.badServerResponse)
        }
        guard (200..<300).contains(http.statusCode) else {
            let errData = (try? Data(contentsOf: tempURL, options: .mappedIfSafe))?.prefix(4096) ?? Data()
            try Self.validateHTTP(http, data: Data(errData))
            throw URLError(.badServerResponse)
        }
        let attrs = try FileManager.default.attributesOfItem(atPath: tempURL.path)
        let downloadedSize = (attrs[.size] as? Int64) ?? 0
        guard downloadedSize > 0, downloadedSize <= maxBytes else {
            throw URLError(.dataLengthExceedsMaximum)
        }
        try FileManager.default.createDirectory(at: slotDir, withIntermediateDirectories: true)
        if FileManager.default.fileExists(atPath: targetURL.path) {
            try FileManager.default.removeItem(at: targetURL)
        }
        try FileManager.default.moveItem(at: tempURL, to: targetURL)
        return targetURL
    }

    public func fetchThreadDiffs(id: String) async throws -> [DiffFile] {
        let data = try await send(method: "GET", path: "api/v1/threads/\(id)/diff", body: nil)
        let dto = try Self.makeDecoder().decode(DiffListDTO.self, from: data)
        return dto.files.map { $0.toDomain() }
    }

    public func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws {
        _ = try await send(
            method: "POST",
            path: "api/v1/threads/\(threadID)/questions/\(questionID)",
            body: ["cancel": answers == nil, "answers": (answers ?? []).map { ["selected": $0.selected, "other": $0.other] }]
        )
    }

    public func resolveApproval(id: String, decision: ApprovalDecision) async throws {
        let decisionWire: String = switch decision {
        case .approved: "approved"
        case .alwaysAllowed: "always_allowed"
        case .denied: "denied"
        }
        _ = try await send(
            method: "POST",
            path: "api/v1/approvals/\(id)",
            body: ["decision": decisionWire]
        )
    }

    public func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String {
        let quotedFiles = chips.filter { $0.kind == .file && $0.attachmentData == nil }.map(\.label)
        let attachedSummary = chips.isEmpty
            ? ""
            : chips.map(\.summaryLabel).joined(separator: " · ")

        let uploads: [(name: String, data: Data)] = chips.compactMap { chip in
            chip.attachmentData.map { (chip.label, $0) }
        }
        let metadata: [String: Any] = [
            "text": text,
            "attached_summary": attachedSummary,
            "quoted_files": quotedFiles,
            "permission_mode": mode.wireValue
        ]
        if uploads.isEmpty {
            _ = try await send(method: "POST", path: "api/v1/threads/\(threadID)/messages", body: metadata)
            // Live streaming updates arrive incrementally over SSE (`streamEvents`).
            return ""
        }
        do {
            _ = try await sendMultipartAttachments(
                path: "api/v1/threads/\(threadID)/messages/attachments",
                metadata: metadata,
                uploads: uploads
            )
            return ""
        } catch CoveRemoteError.httpError(400, let msg) where msg.localizedCaseInsensitiveContains("invalid attachment message") {
            // Fall back to legacy JSON+Base64 when paired with an older cove-serve host.
            var legacy = metadata
            legacy["attachments"] = uploads.map { ["name": $0.name, "data": $0.data.base64EncodedString()] }
            _ = try await send(method: "POST", path: "api/v1/threads/\(threadID)/messages/attachments", body: legacy)
            return ""
        }
    }

    func sendMultipartAttachments(
        path: String,
        metadata: [String: Any],
        uploads: [(name: String, data: Data)]
    ) async throws -> Data {
        let boundary = "CoveBoundary-\(UUID().uuidString)"
        let metaBytes = try JSONSerialization.data(withJSONObject: metadata)
        var payload = Data()
        payload.append(Data("--\(boundary)\r\n".utf8))
        payload.append(Data("Content-Disposition: form-data; name=\"metadata\"\r\n".utf8))
        payload.append(Data("Content-Type: application/json\r\n\r\n".utf8))
        payload.append(metaBytes)
        payload.append(Data("\r\n".utf8))

        for upload in uploads {
            let safeName = upload.name
                .replacingOccurrences(of: "\\", with: "_")
                .replacingOccurrences(of: "\"", with: "_")
                .replacingOccurrences(of: "\r", with: "")
                .replacingOccurrences(of: "\n", with: "")
            payload.append(Data("--\(boundary)\r\n".utf8))
            payload.append(Data("Content-Disposition: form-data; name=\"file\"; filename=\"\(safeName)\"\r\n".utf8))
            payload.append(Data("Content-Type: application/octet-stream\r\n\r\n".utf8))
            payload.append(upload.data)
            payload.append(Data("\r\n".utf8))
        }
        payload.append(Data("--\(boundary)--\r\n".utf8))

        var req = URLRequest(url: baseURL.appendingPathComponent(path))
        req.httpMethod = "POST"
        req.timeoutInterval = 30
        req.setValue("Bearer \(credentials.token)", forHTTPHeaderField: "Authorization")
        req.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
        req.httpBody = payload
        let (data, resp) = try await session.data(for: req)
        try Self.validateHTTP(resp, data: data)
        return data
    }

    func updateQueue(threadID: String, messageID: String, action: QueueAction) async throws {
        _ = try await send(method: "POST", path: "api/v1/threads/\(threadID)/queue/\(messageID)/\(action.rawValue)", body: nil)
    }

    public func cancelThread(threadID: String) async throws {
        _ = try await send(
            method: "POST",
            path: "api/v1/threads/\(threadID)/cancel",
            body: nil
        )
    }

    static func createThreadPayload(from draft: NewTaskDraft) -> [String: Any] {
        var payload: [String: Any] = [
            "workspace_mode": draft.workspaceMode.apiValue,
            "base_branch": draft.baseBranch,
            "provider": draft.provider.rawValue,
            "prompt": draft.prompt
        ]
        if !draft.permissionMode.wireValue.isEmpty {
            payload["permission_mode"] = draft.permissionMode.wireValue
        }
        let explicitEffort = draft.effort.trimmingCharacters(in: .whitespacesAndNewlines)
        if let model = draft.model {
            payload["model_label"] = model.label
            payload["model_id"] = model.id
            let modelEffort = model.defaultEffort.isEmpty ? (model.efforts.first ?? "") : model.defaultEffort
            let resolvedEffort = explicitEffort.isEmpty ? modelEffort : explicitEffort
            if !resolvedEffort.isEmpty {
                payload["effort"] = resolvedEffort
            }
        } else if !explicitEffort.isEmpty {
            payload["effort"] = explicitEffort
        }
        let tier = draft.serviceTier.trimmingCharacters(in: .whitespacesAndNewlines)
        if !tier.isEmpty {
            payload["service_tier"] = tier
        }
        if !draft.repoPath.isEmpty {
            payload["repo_path"] = draft.repoPath
        }
        if !draft.repoName.isEmpty {
            payload["repo_name"] = draft.repoName
        }
        return payload
    }

    public func createThread(draft: NewTaskDraft) async throws -> AgentThread {
        let data = try await send(
            method: "POST",
            path: "api/v1/threads",
            body: Self.createThreadPayload(from: draft)
        )
        let dto = try Self.makeDecoder().decode(ThreadDTO.self, from: data)
        return dto.toDomain()
    }

    public func setThreadUnread(threadID: String, unread: Bool) async throws {
        _ = try await send(
            method: "PUT",
            path: "api/v1/threads/\(threadID)/unread",
            body: ["unread": unread]
        )
    }

    public func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread {
        let data = try await send(
            method: "PATCH",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))",
            body: [
                "model_id": modelID,
                "model_label": modelLabel,
                "effort": effort
            ]
        )
        let dto = try Self.makeDecoder().decode(ThreadDTO.self, from: data)
        return dto.toDomain()
    }

    public func updateThreadServiceTier(threadID: String, serviceTier: String) async throws -> AgentThread {
        let data = try await send(
            method: "PATCH",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))",
            body: [
                "service_tier": serviceTier
            ],
            headers: Self.softControlHeaders
        )
        let dto = try Self.makeDecoder().decode(ThreadDTO.self, from: data)
        return dto.toDomain()
    }

    public func fetchThreadPR(threadID: String) async throws -> PRDetails {
        let data = try await send(
            method: "GET",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/pr",
            body: nil
        )
        return try Self.makeDecoder().decode(PRDetails.self, from: data)
    }

    public func refreshThreadPR(threadID: String) async throws -> PRDetails {
        let data = try await send(
            method: "POST",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/pr/refresh",
            body: [:]
        )
        return try Self.makeDecoder().decode(PRDetails.self, from: data)
    }

    public func fetchPRRunLogs(threadID: String, runID: String) async throws -> String {
        let data = try await send(
            method: "GET",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/pr/runs/\(Self.encodePathSegment(runID))/logs",
            body: nil
        )
        let dto = try Self.makeDecoder().decode(PRRunLogsDTO.self, from: data)
        return dto.logs ?? ""
    }

    public func rerunPRRun(threadID: String, runID: String) async throws -> PRRunRerunResult {
        let data = try await send(
            method: "POST",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/pr/runs/\(Self.encodePathSegment(runID))/rerun",
            body: [:]
        )
        return try Self.makeDecoder().decode(PRRunRerunResult.self, from: data)
    }

    public func commitThreadChanges(threadID: String, message: String) async throws -> GitCommitResult {
        let data = try await send(
            method: "POST",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/git/commit",
            body: ["message": message],
            headers: Self.softControlHeaders
        )
        return try Self.makeDecoder().decode(GitCommitResult.self, from: data)
    }

    public func createThreadPR(threadID: String, title: String, body: String) async throws -> CreatePRResult {
        let data = try await send(
            method: "POST",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/git/pr",
            body: ["title": title, "body": body],
            headers: Self.softControlHeaders
        )
        return try Self.makeDecoder().decode(CreatePRResult.self, from: data)
    }

    static let softControlHeaders = ["X-Cove-Control-Mode": "soft"]

    static func encodePathSegment(_ raw: String) -> String {
        let allowed = CharacterSet.urlPathAllowed.subtracting(CharacterSet(charactersIn: "/"))
        return raw.addingPercentEncoding(withAllowedCharacters: allowed) ?? raw
    }

    public func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws {
        var query = removeWorktree ? [URLQueryItem(name: "remove_worktree", value: "1")] : []
        if removeWorktree && discardIgnored {
            query.append(URLQueryItem(name: "discard_ignored", value: "1"))
        }
        _ = try await send(
            method: "DELETE",
            path: "api/v1/threads/\(threadID)",
            queryItems: query,
            body: nil
        )
    }

    public func fetchDevices() async throws -> [PairedDeviceInfo] {
        let data = try await send(method: "GET", path: "api/v1/devices", body: nil)
        let dto = try Self.makeDecoder().decode(DevicesListDTO.self, from: data)
        return (dto.devices ?? []).map { $0.toDomain(currentDeviceID: credentials.deviceID) }
    }

    public func revokeDevice(id: String) async throws {
        _ = try await send(method: "DELETE", path: "api/v1/devices/\(id)", body: nil)
    }

    public func fetchHostQuota() async throws -> [HostQuotaEntry]? {
        do {
            let data = try await send(method: "GET", path: "api/v1/host/quota", body: nil)
            let dto = try Self.makeDecoder().decode(HostQuotaResponseDTO.self, from: data)
            return dto.quotas ?? []
        } catch CoveRemoteError.httpError(let code, _) where code == 501 || code == 404 {
            return nil
        }
    }

    public func pairHost(qrPayload: String) async throws -> HostProfile {
        guard let parsed = Self.parsePairingURI(qrPayload) else {
            throw CoveRemoteError.invalidPairingInput
        }
        let (_, host) = try await Self.pair(rawHost: parsed.baseURL, code: parsed.code, deviceName: "iPhone", session: session)
        return host
    }

    public func registerPushTokens(apnsToken: String?, liveActivityToken: String?) async throws {
        _ = try await send(
            method: "POST",
            path: "api/v1/devices/push-tokens",
            body: [
                "apns_device_token": apnsToken ?? "",
                "live_activity_push_token": liveActivityToken ?? ""
            ]
        )
    }

    // MARK: - Real SSE Event Stream

    /// Opens `GET /api/v1/events?since=<seq>` and yields parsed SSE frames until canceled.
    public func streamEvents(
        since seq: UInt64,
        onConnected: (@Sendable () -> Void)? = nil
    ) -> AsyncThrowingStream<CoveSSEFrame, Error> {
        AsyncThrowingStream { continuation in
            let task = Task {
                do {
                    var comps = URLComponents(url: baseURL.appendingPathComponent("api/v1/events"), resolvingAgainstBaseURL: false)!
                    if seq > 0 {
                        comps.queryItems = [URLQueryItem(name: "since", value: String(seq))]
                    }
                    var req = URLRequest(url: comps.url!)
                    req.httpMethod = "GET"
                    req.timeoutInterval = 86_400
                    req.cachePolicy = .reloadIgnoringLocalCacheData
                    req.setValue("Bearer \(credentials.token)", forHTTPHeaderField: "Authorization")
                    req.setValue("text/event-stream", forHTTPHeaderField: "Accept")

                    let (bytes, resp) = try await sseSession.bytes(for: req)
                    if let http = resp as? HTTPURLResponse {
                        if http.statusCode == 401 {
                            throw CoveRemoteError.unauthorized
                        }
                        if http.statusCode >= 300 {
                            throw CoveRemoteError.httpError(http.statusCode, "SSE connect failed")
                        }
                    }
                    onConnected?()

                    var parser = CoveSSEParser(initialSeq: seq)
                    for try await byte in bytes {
                        if Task.isCancelled { break }
                        if let frame = parser.feed(byte) {
                            continuation.yield(frame)
                        }
                    }
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
            }
            continuation.onTermination = { _ in task.cancel() }
        }
    }

    // MARK: - HTTP Core

    func send(
        method: String,
        path: String,
        queryItems: [URLQueryItem] = [],
        body: [String: Any]?,
        headers: [String: String] = [:]
    ) async throws -> Data {
        let targetURL: URL
        if queryItems.isEmpty {
            targetURL = baseURL.appendingPathComponent(path)
        } else {
            var comps = URLComponents(url: baseURL.appendingPathComponent(path), resolvingAgainstBaseURL: false)!
            comps.queryItems = queryItems
            targetURL = comps.url ?? baseURL.appendingPathComponent(path)
        }
        var req = URLRequest(url: targetURL)
        req.httpMethod = method
        req.timeoutInterval = 20
        req.setValue("Bearer \(credentials.token)", forHTTPHeaderField: "Authorization")
        for (name, value) in headers {
            req.setValue(value, forHTTPHeaderField: name)
        }
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let (data, resp) = try await session.data(for: req)
        try Self.validateHTTP(resp, data: data)
        return data
    }

    static func validateHTTP(_ resp: URLResponse, data: Data) throws {
        guard let http = resp as? HTTPURLResponse else { return }
        if http.statusCode == 401 {
            throw CoveRemoteError.unauthorized
        }
        if http.statusCode >= 300 {
            let error = try? JSONDecoder().decode(ErrorDTO.self, from: data)
            let msg = error?.error
                ?? String(data: data, encoding: .utf8)
                ?? "unknown error"
            if http.statusCode == 403, let scope = error?.required_scope, !scope.isEmpty {
                throw CoveRemoteError.forbiddenScope(scope, msg)
            }
            if http.statusCode == 409, error?.code == "control_conflict" {
                let controller = error?.controller?.device_name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                throw CoveRemoteError.controlConflict(controller, msg)
            }
            if http.statusCode == 409, let count = error?.ignored_paths, count > 0 {
                throw CoveRemoteError.worktreeIgnored(count, msg)
            }
            throw CoveRemoteError.httpError(http.statusCode, msg)
        }
    }

    public static func makeDecoder() -> JSONDecoder {
        JSONDecoder()
    }
}

private final class BoundedImageDelegate: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    private let limit: Int
    private let lock = NSLock()
    private var received = 0
    private var rejection: URLError.Code?

    init(limit: Int) {
        self.limit = limit
    }

    var rejectionError: URLError? {
        lock.lock()
        defer { lock.unlock() }
        return rejection.map { URLError($0) }
    }

    func urlSession(
        _ session: URLSession,
        dataTask: URLSessionDataTask,
        didReceive response: URLResponse,
        completionHandler: @escaping (URLSession.ResponseDisposition) -> Void
    ) {
        guard let http = response as? HTTPURLResponse, http.statusCode == 200,
              response.mimeType?.hasPrefix("image/") == true else {
            lock.lock()
            rejection = .badServerResponse
            lock.unlock()
            completionHandler(.cancel)
            return
        }
        if response.expectedContentLength > Int64(limit) {
            lock.lock()
            rejection = .dataLengthExceedsMaximum
            lock.unlock()
            completionHandler(.cancel)
            return
        }
        completionHandler(.allow)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        lock.lock()
        received += data.count
        let exceeded = received > limit
        if exceeded { rejection = .dataLengthExceedsMaximum }
        lock.unlock()
        if exceeded {
            dataTask.cancel()
        }
    }
}

// MARK: - Relative Time Formatting

enum RelativeTimeFormatter {
    static func format(isoString: String?, l10n: CoveL10n = .current, now: Date = Date()) -> String {
        guard let raw = isoString, !raw.isEmpty else { return "" }
        let date = parseISO8601(raw)
        guard let date else { return "" }

        let elapsed = now.timeIntervalSince(date)
        if elapsed < 60 { return l10n.t("common.justNow") }
        if elapsed < 3600 { return l10n.tf("common.minAgo", ["n": "\(Int(elapsed / 60))"]) }
        if elapsed < 86_400 { return l10n.tf("common.hourAgo", ["n": "\(Int(elapsed / 3600))"]) }
        if elapsed < 172_800 { return l10n.t("common.yesterday") }
        if elapsed < 604_800 { return l10n.tf("common.daysAgo", ["n": "\(Int(elapsed / 86_400))"]) }

        let cal = Calendar.current
        let m = cal.component(.month, from: date)
        let d = cal.component(.day, from: date)
        return "\(m)/\(d)"
    }

    private static func parseISO8601(_ raw: String) -> Date? {
        let withFrac = ISO8601DateFormatter()
        withFrac.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let d = withFrac.date(from: raw) { return d }

        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        return plain.date(from: raw)
    }
}

// MARK: - Wire DTOs aligned 1:1 with `internal/core/types.go`

private struct ControllerDTO: Decodable {
    let device_name: String?
}

private struct ErrorDTO: Decodable {
    let error: String
    let code: String?
    let ignored_paths: Int?
    let required_scope: String?
    let controller: ControllerDTO?
}

private struct PRRunLogsDTO: Decodable {
    let logs: String?
}

private struct HostInfoDTO: Decodable {
    let id: String
    let name: String
    let tailscale_host: String
    let version: String
    let online: Bool
    let capabilities: [String]?
}

private struct PairResponseDTO: Decodable {
    let device_id: String
    let device_name: String
    let token: String
    let host: HostInfoDTO
}

private struct RepoDTO: Decodable {
    let id: String
    let name: String
    let path: String
    // Some desktop releases omit this key for non-Git workspaces.
    let base_branch: String?
    let branches: [String]?

    func toDomain() -> HostRepo {
        let branch = base_branch ?? ""
        return HostRepo(
            id: id,
            name: name,
            path: path,
            baseBranch: branch.isEmpty ? "main" : branch,
            branches: branches ?? []
        )
    }
}

private struct ModelOptionDTO: Decodable {
    let id: String
    let label: String
    let default_effort: String?
    let efforts: [String]?

    func toDomain() -> HostModelOption {
        HostModelOption(
            id: id,
            label: label.isEmpty ? id : label,
            defaultEffort: default_effort ?? "",
            efforts: efforts ?? []
        )
    }
}

private struct PermissionOptionDTO: Decodable {
    let id: String
    let label: String

    func toDomain() -> PermissionMode {
        PermissionMode(nativeID: id, label: label)
    }
}

private struct AgentInfoDTO: Decodable {
    let id: String
    let name: String
    let label: String
    let enabled: Bool
    let installed: Bool
    let default_model: String?
    let models: [ModelOptionDTO]?
    let permissions: [PermissionOptionDTO]?
    let available_commands: [SlashCommand]?

    func toDomain() -> HostAgent {
        let prov = AgentProvider.from(apiID: id)
        return HostAgent(
            id: id,
            provider: prov,
            name: name.isEmpty ? prov.displayName : name,
            label: label.isEmpty ? prov.displayName : label,
            enabled: enabled,
            installed: installed,
            defaultModel: (default_model?.isEmpty == false) ? default_model! : prov.defaultModel,
            models: (models ?? []).map { $0.toDomain() },
            permissions: permissions?.map { $0.toDomain() },
            availableCommands: available_commands
        )
    }
}

private struct DirEntryDTO: Decodable {
    let name: String
    let path: String
    let is_git_repo: Bool

    func toDomain() -> HostDirEntry {
        HostDirEntry(name: name, path: path, isGitRepo: is_git_repo)
    }
}

private struct DirListingDTO: Decodable {
    let current_path: String
    let parent_path: String?
    let is_git_repo: Bool
    let entries: [DirEntryDTO]?

    func toDomain() -> HostDirListing {
        HostDirListing(
            currentPath: current_path,
            parentPath: (parent_path?.isEmpty == false) ? parent_path : nil,
            isGitRepo: is_git_repo,
            entries: (entries ?? []).map { $0.toDomain() }
        )
    }
}

private struct PlanStepDTO: Decodable {
    let id: String
    let title: String
    let status: String

    func toDomain() -> PlanStep {
        let st: PlanStep.Status = switch status {
        case "done": .done
        case "in_progress": .inProgress
        default: .pending
        }
        return PlanStep(id: id, title: title, status: st)
    }
}

private struct ToolCallDTO: Decodable {
    let id: String
    let kind: String
    let label: String
    let duration_text: String
    let is_running: Bool
    let output: String
    let failed: Bool?
    let hook_name: String?

    func toDomain() -> ToolCallRecord {
        let k: ToolCallRecord.Kind = switch kind {
        case "edit", "write", "delete": .edit
        case "command": .command
        case "reasoning": .reasoning
        case "status": .status
        default: .read
        }
        return ToolCallRecord(
            id: id,
            kind: k,
            label: label.isEmpty ? kind : label,
            durationText: duration_text,
            isRunning: is_running,
            output: output,
            failed: failed,
            hookName: hook_name
        )
    }
}

private struct ChatTimelineEntryDTO: Decodable {
    let id: String
    let kind: String
    let text: String?
    let tools: [ToolCallDTO]?
    let question_id: String?

    func toDomain() -> ChatTimelineEntry? {
        let content: ChatTimelineEntry.Content
        switch kind {
        case "text":
            guard let text, !text.isEmpty else { return nil }
            content = .text(text)
        case "activity":
            guard let tools, !tools.isEmpty else { return nil }
            content = .activity(tools.map { $0.toDomain() })
        case "question":
            guard let question_id, !question_id.isEmpty else { return nil }
            content = .question(question_id)
        default:
            return nil
        }
        return ChatTimelineEntry(id: id, content: content)
    }
}

private struct MessageUsageDTO: Decodable {
    let input_tokens: Int?
    let output_tokens: Int?
    let cached_tokens: Int?
    let thinking_tokens: Int?
    let total_tokens: Int?
    let context_used: Int?
    let context_window: Int?
    let cost_usd: Double?

    func toDomain() -> MessageUsage {
        MessageUsage(
            inputTokens: input_tokens ?? 0,
            outputTokens: output_tokens ?? 0,
            cachedTokens: cached_tokens ?? 0,
            thinkingTokens: thinking_tokens ?? 0,
            totalTokens: total_tokens ?? 0,
            contextUsed: context_used ?? 0,
            contextWindow: context_window ?? 0,
            costUsd: cost_usd ?? 0
        )
    }
}

private struct MessageDTO: Decodable {
    let id: String
    let role: String
    let text: String
    let attached_summary: String?
    let reasoning_duration: String?
    let reasoning_steps: [String]?
    let plan_steps: [PlanStepDTO]?
    let tools: [ToolCallDTO]?
    let is_streaming: Bool?
    let questions: [AgentQuestionnaire]?
    let timeline: [ChatTimelineEntryDTO]?
    let images: [ChatImage]?
    let files: [ChatFile]?
    let changed_files: [DiffFileDTO]?
    let usage: MessageUsageDTO?

    func toDomain() -> ChatTurn {
        ChatTurn(
            id: id,
            role: role == "user" ? .user : .assistant,
            text: text,
            attachedSummary: attached_summary,
            reasoningDuration: reasoning_duration,
            reasoningSteps: reasoning_steps ?? [],
            planSteps: (plan_steps ?? []).map { $0.toDomain() },
            tools: (tools ?? []).map { $0.toDomain() },
            isStreaming: is_streaming ?? false,
            questions: questions,
            timeline: timeline?.compactMap { $0.toDomain() },
            images: images,
            files: files,
            changedFiles: changed_files?.map { $0.toDomain() },
            usage: usage?.toDomain()
        )
    }
}

private struct DiffLineDTO: Decodable {
    let kind: String
    let line_number: Int
    let text: String

    func toDomain() -> DiffLine {
        let k: DiffLine.Kind = switch kind {
        case "addition": .addition
        case "deletion": .deletion
        default: .context
        }
        return DiffLine(kind: k, lineNumber: line_number, text: text)
    }
}

private struct DiffFileDTO: Decodable {
    let id: String
    let name: String
    let path: String
    let change_kind: String
    let added: Int
    let deleted: Int
    let hunk_header: String
    let lines: [DiffLineDTO]?

    func toDomain() -> DiffFile {
        DiffFile(
            id: id,
            name: name,
            path: path,
            changeKind: change_kind.isEmpty ? "M" : change_kind,
            added: added,
            deleted: deleted,
            hunkHeader: hunk_header,
            lines: (lines ?? []).map { $0.toDomain() }
        )
    }
}

private struct DiffListDTO: Decodable {
    let files: [DiffFileDTO]
}

private struct ThreadDTO: Decodable {
    let id: String
    let repo_name: String
    let title: String
    let snippet: String
    let branch: String
    let base_branch: String
    let workspace: String?
    let provider: String
    let model: String
    let model_id: String?
    let effort: String?
    let service_tier: String?
    let current_tier: String?
    let service_tiers: [ServiceTierOption]?
    let context_used: Int?
    let context_window: Int?
    let available_commands: [SlashCommand]?
    let review_notes: [ReviewNote]?
    let permission_mode: String?
    let permissions: [PermissionOptionDTO]?
    let status: String
    let updated_at: String?
    let added: Int
    let deleted: Int
    let pr_number: String?
    let messages: [MessageDTO]?
    let queued_messages: [MessageDTO]?
    let can_manage_queue: Bool?
    let unread: Bool?
    let diffs: [DiffFileDTO]?

    func toDomain() -> AgentThread {
        let l10n = CoveL10n.current
        let prov = AgentProvider.from(apiID: provider)
        let st: ThreadStatus = switch status {
        case "waiting": .waiting
        case "running": .running
        default: .ready
        }
        let relTime = RelativeTimeFormatter.format(isoString: updated_at, l10n: l10n)
        return AgentThread(
            id: id,
            title: title.isEmpty ? l10n.t("thread.untitled") : title,
            snippet: snippet.isEmpty ? l10n.t("thread.readySnippet") : snippet,
            repoName: repo_name.isEmpty ? l10n.t("ws.quick") : repo_name,
            branch: branch.isEmpty ? "main" : branch,
            baseBranch: base_branch.isEmpty ? "main" : base_branch,
            workspace: (workspace?.isEmpty == false) ? workspace! : "worktree",
            provider: prov,
            model: model.isEmpty ? prov.defaultModel : model,
            modelID: model_id ?? "",
            effort: effort ?? "",
            hostPermissionMode: permission_mode,
            permissions: permissions?.map { $0.toDomain() },
            status: st,
            timeLabel: relTime.isEmpty ? l10n.t("common.justNow") : relTime,
            added: added,
            deleted: deleted,
            prNumber: (pr_number?.isEmpty == false) ? pr_number : nil,
            messages: (messages ?? []).map { $0.toDomain() },
            diffs: (diffs ?? []).map { $0.toDomain() },
            queuedMessages: queued_messages?.map { $0.toDomain() },
            canManageQueue: can_manage_queue,
            unread: unread,
            serviceTier: service_tier ?? "",
            currentTier: current_tier ?? "",
            serviceTiers: service_tiers,
            contextUsed: context_used ?? 0,
            contextWindow: context_window ?? 0,
            availableCommands: available_commands,
            reviewNotes: review_notes ?? []
        )
    }
}

private struct ApprovalDTO: Decodable {
    let id: String
    let thread_id: String
    let repo_name: String
    let branch: String
    let worktree_relative_path: String
    let provider: String
    let tool_name: String
    let command: String
    let created_at: String?
    let decision: String?

    func toDomain() -> ApprovalGate {
        let dec: ApprovalDecision? = switch decision {
        case "approved": .approved
        case "always_allowed": .alwaysAllowed
        case "denied": .denied
        default: nil
        }
        let l10n = CoveL10n.current
        let ts = RelativeTimeFormatter.format(isoString: created_at, l10n: l10n)
        return ApprovalGate(
            id: id,
            threadID: thread_id,
            repoName: repo_name,
            branch: branch,
            worktreeRelativePath: worktree_relative_path,
            provider: AgentProvider.from(apiID: provider),
            toolName: tool_name.isEmpty ? "PreToolUse" : tool_name,
            command: command,
            timestampText: ts.isEmpty ? l10n.t("common.justNow") : ts,
            decision: dec
        )
    }
}

private struct SnapshotDTO: Decodable {
    let host: HostInfoDTO
    let repos: [RepoDTO]?
    let agents: [AgentInfoDTO]?
    let threads: [ThreadDTO]?
    let approvals: [ApprovalDTO]?
    let event_seq: UInt64

    func toDomain(baseURL: String, latencyMs: Int) -> WorkspaceSnapshot {
        let displayAddr = host.tailscale_host.isEmpty ? baseURL : host.tailscale_host
        let profile = HostProfile(
            id: host.id,
            name: host.name,
            tailscaleHost: displayAddr,
            latencyMs: latencyMs,
            isOnline: host.online,
            sseConnected: true,
            version: host.version,
            latencyHistory: Array(repeating: Double(latencyMs), count: 10),
            capabilities: host.capabilities ?? []
        )
        return WorkspaceSnapshot(
            host: profile,
            repos: (repos ?? []).map { $0.toDomain() },
            agents: (agents ?? []).map { $0.toDomain() },
            threads: (threads ?? []).map { $0.toDomain() },
            approvals: (approvals ?? []).map { $0.toDomain() }
        )
    }
}

private struct HostQuotaResponseDTO: Decodable {
    let quotas: [HostQuotaEntry]?
}

private struct DevicesListDTO: Decodable {
    let devices: [PairedDeviceDTO]?
}

private struct PairedDeviceDTO: Decodable {
    let id: String
    let name: String
    let paired_at: String?
    let last_seen_at: String?

    func toDomain(currentDeviceID: String) -> PairedDeviceInfo {
        PairedDeviceInfo(
            id: id,
            name: name.isEmpty ? id : name,
            pairedAtText: RelativeTimeFormatter.format(isoString: paired_at),
            lastSeenText: RelativeTimeFormatter.format(isoString: last_seen_at),
            isCurrentDevice: id == currentDeviceID
        )
    }
}
