import CryptoKit
import Foundation

extension LiveCoveServeClient {
    // MARK: - Bots REST API (`/api/v1/bots/*`)

    private func botEndpoint(_ botID: String, suffix: String = "") -> String {
        let escaped = Self.encodePathSegment(botID)
        return "api/v1/bots/\(escaped)\(suffix)"
    }

    private func mapBotsError(_ error: Error) -> Error {
        if case let CoveRemoteError.httpError(code, _) = error, code == 404 || code == 501 {
            return CoveRemoteError.botsUnsupported
        }
        return error
    }

    public func fetchBotsSnapshot() async throws -> BotsSnapshot {
        do {
            let data = try await send(method: "GET", path: "api/v1/bots/snapshot", body: nil)
            let dto = try Self.makeDecoder().decode(BotsSnapshotDTO.self, from: data)
            return dto.toDomain()
        } catch {
            throw mapBotsError(error)
        }
    }

    /// Opens `GET /api/v1/bots/events` and yields SSE frames (`bots.ready`, `bots.changed`).
    public func streamBotsEvents(
        onConnected: (@Sendable () -> Void)? = nil
    ) -> AsyncThrowingStream<CoveSSEFrame, Error> {
        AsyncThrowingStream { continuation in
            let task = Task {
                do {
                    var req = URLRequest(url: baseURL.appendingPathComponent("api/v1/bots/events"))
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
                        if http.statusCode == 404 || http.statusCode == 501 {
                            throw CoveRemoteError.botsUnsupported
                        }
                        if http.statusCode >= 300 {
                            throw CoveRemoteError.httpError(http.statusCode, "Bots SSE connect failed")
                        }
                    }
                    onConnected?()

                    var parser = CoveSSEParser(initialSeq: 0)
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

    public func createBot(draft: BotCreateDraft) async throws -> BotModel {
        // Go's bots.CreateBotInput omits json struct tags, so send exact Go field names
        // (matching `internal/bots/runtime.go`) for lossless decoding of AllowedRepos/PermissionMode/TemplateID.
        var body: [String: Any] = [
            "Name": draft.name,
            "Avatar": draft.avatar,
            "Purpose": draft.purpose,
            "Provider": draft.provider.rawValue,
            "PermissionMode": draft.permissionMode,
            "AllowedRepos": draft.allowedRepos
        ]
        if !draft.templateID.isEmpty { body["TemplateID"] = draft.templateID }
        if !draft.model.isEmpty { body["Model"] = draft.model }
        let data = try await send(method: "POST", path: "api/v1/bots", body: body)
        return try Self.makeDecoder().decode(WireBotDTO.self, from: data).toDomain()
    }

    public func deleteBot(id: String) async throws {
        _ = try await send(method: "DELETE", path: botEndpoint(id), body: nil)
    }

    public func toggleBotPause(id: String) async throws -> Bool {
        let data = try await send(method: "POST", path: botEndpoint(id, suffix: "/pause"), body: [:])
        let dto = try Self.makeDecoder().decode(BotPauseResponseDTO.self, from: data)
        return dto.paused
    }

    public func patchBot(id: String, patch: BotPatchDraft) async throws -> BotModel {
        var body: [String: Any] = [:]
        if let soul = patch.soul { body["soul"] = soul }
        if let heartbeat = patch.heartbeat { body["heartbeat"] = heartbeat }
        if let provider = patch.provider { body["provider"] = provider }
        if let model = patch.model { body["model"] = model }
        if let permissionMode = patch.permissionMode { body["permission_mode"] = permissionMode }
        if let avatar = patch.avatar { body["avatar"] = avatar }
        if let allowedRepos = patch.allowedRepos { body["allowed_repos"] = allowedRepos }
        if let toggleUpkeep = patch.toggleUpkeep { body["toggle_upkeep"] = toggleUpkeep }
        let data = try await send(method: "PATCH", path: botEndpoint(id), body: body)
        return try Self.makeDecoder().decode(WireBotDTO.self, from: data).toDomain()
    }

    public func createBotChat(botID: String, title: String) async throws -> BotChat {
        let data = try await send(method: "POST", path: botEndpoint(botID, suffix: "/chats"), body: ["title": title])
        return try Self.makeDecoder().decode(WireBotChatDTO.self, from: data).toDomain()
    }

    public func deleteBotChat(botID: String, chatID: String) async throws {
        let escapedChat = chatID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? chatID
        _ = try await send(method: "DELETE", path: botEndpoint(botID, suffix: "/chats/\(escapedChat)"), body: nil)
    }

    public func resetBotChat(botID: String, chatID: String) async throws {
        let escapedChat = chatID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? chatID
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/chats/\(escapedChat)/reset"), body: [:])
    }

    public func sendBotChatMessage(botID: String, chatID: String, text: String) async throws {
        let escapedChat = chatID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? chatID
        _ = try await send(
            method: "POST",
            path: botEndpoint(botID, suffix: "/chats/\(escapedChat)/messages"),
            body: ["text": text]
        )
    }

    public func cancelBotChat(botID: String, chatID: String) async throws {
        let escapedChat = chatID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? chatID
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/chats/\(escapedChat)/cancel"), body: [:])
    }

    public func dispatchBotWorker(botID: String, chatID: String, repo: String, prompt: String) async throws -> BotWorker {
        var body: [String: Any] = ["prompt": prompt]
        if !chatID.isEmpty { body["chat_id"] = chatID }
        if !repo.isEmpty { body["repo"] = repo }
        let data = try await send(method: "POST", path: botEndpoint(botID, suffix: "/workers"), body: body)
        return try Self.makeDecoder().decode(WireBotWorkerDTO.self, from: data).toDomain()
    }

    public func fetchBotWorkerDiff(botID: String, workerID: String) async throws -> [DiffFile] {
        let escapedWorker = workerID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? workerID
        let data = try await send(method: "GET", path: botEndpoint(botID, suffix: "/workers/\(escapedWorker)/diff"), body: nil)
        let dto = try Self.makeDecoder().decode(BotWorkerDiffResponseDTO.self, from: data)
        return (dto.files ?? []).map { $0.toDomain() }
    }

    public func sendBotWorkerMessage(botID: String, workerID: String, text: String) async throws {
        let escapedWorker = workerID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? workerID
        _ = try await send(
            method: "POST",
            path: botEndpoint(botID, suffix: "/workers/\(escapedWorker)/messages"),
            body: ["text": text]
        )
    }

    public func cancelBotWorker(botID: String, workerID: String) async throws {
        let escapedWorker = workerID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? workerID
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/workers/\(escapedWorker)/cancel"), body: [:])
    }

    public func resolveBotItem(botID: String, itemID: String, decision: String) async throws {
        let escapedItem = itemID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? itemID
        _ = try await send(
            method: "POST",
            path: botEndpoint(botID, suffix: "/items/\(escapedItem)/resolve"),
            body: ["decision": decision]
        )
    }

    public func changeBotGoal(botID: String, change: BotGoalChange) async throws {
        var body: [String: Any] = ["action": change.action]
        if let id = change.id { body["id"] = id }
        if let objective = change.objective { body["objective"] = objective }
        if let helper = change.helper { body["helper"] = helper }
        if let mode = change.mode { body["mode"] = mode }
        if let limit = change.limit { body["limit"] = limit }
        if let text = change.text { body["text"] = text }
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/goals"), body: body)
    }

    public func addBotAutomation(botID: String, draft: BotAutomationDraft) async throws -> BotAutomation {
        var body: [String: Any] = [
            "title": draft.title,
            "prompt": draft.prompt,
            "trigger": draft.trigger,
            "schedule": draft.schedule,
            "enabled": true,
            "once": draft.once,
            "silent_when_ok": draft.silentWhenOK
        ]
        if !draft.cronExpr.isEmpty { body["cron"] = draft.cronExpr }
        let trimmedRunAt = draft.runAt.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmedRunAt.isEmpty { body["run_at"] = trimmedRunAt }
        if !draft.eventSource.isEmpty { body["event_source"] = draft.eventSource }
        if !draft.eventFilter.isEmpty { body["event_filter"] = draft.eventFilter }
        if !draft.precheck.isEmpty { body["precheck"] = draft.precheck }
        let data = try await send(method: "POST", path: botEndpoint(botID, suffix: "/automations"), body: body)
        return try Self.makeDecoder().decode(BotAutomationDTO.self, from: data).toDomain()
    }

    public func updateBotAutomation(botID: String, autoID: String, draft: BotAutomationDraft) async throws -> BotAutomation {
        let escapedAuto = autoID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? autoID
        let trimmedRunAt = draft.runAt.trimmingCharacters(in: .whitespacesAndNewlines)
        // Host PATCH unconditionally overwrites precheck, silent_when_ok, once, run_at,
        // cron, event_source, and event_filter, so always transmit the full set.
        // Go's time.Time rejects empty string "", so use RFC3339 zero time when unset.
        var body: [String: Any] = [
            "precheck": draft.precheck,
            "silent_when_ok": draft.silentWhenOK,
            "once": draft.once,
            "run_at": trimmedRunAt.isEmpty ? "0001-01-01T00:00:00Z" : trimmedRunAt,
            "cron": draft.cronExpr,
            "event_source": draft.eventSource,
            "event_filter": draft.eventFilter
        ]
        let trimmedTitle = draft.title.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedPrompt = draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedTrigger = draft.trigger.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedSchedule = draft.schedule.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmedTitle.isEmpty { body["title"] = trimmedTitle }
        if !trimmedPrompt.isEmpty { body["prompt"] = trimmedPrompt }
        if !trimmedTrigger.isEmpty { body["trigger"] = trimmedTrigger }
        if !trimmedSchedule.isEmpty { body["schedule"] = trimmedSchedule }
        let data = try await send(method: "PATCH", path: botEndpoint(botID, suffix: "/automations/\(escapedAuto)"), body: body)
        return try Self.makeDecoder().decode(BotAutomationDTO.self, from: data).toDomain()
    }

    public func deleteBotAutomation(botID: String, autoID: String) async throws {
        let escapedAuto = autoID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? autoID
        _ = try await send(method: "DELETE", path: botEndpoint(botID, suffix: "/automations/\(escapedAuto)"), body: nil)
    }

    public func toggleBotAutomation(botID: String, autoID: String) async throws -> Bool {
        let escapedAuto = autoID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? autoID
        let data = try await send(method: "POST", path: botEndpoint(botID, suffix: "/automations/\(escapedAuto)/toggle"), body: [:])
        let dto = try Self.makeDecoder().decode(BotAutomationToggleDTO.self, from: data)
        return dto.enabled
    }

    public func runBotAutomation(botID: String, autoID: String) async throws {
        let escapedAuto = autoID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? autoID
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/automations/\(escapedAuto)/run"), body: [:])
    }

    public func addBotMemory(botID: String, fact: String) async throws -> BotMemoryEntry {
        let data = try await send(method: "POST", path: botEndpoint(botID, suffix: "/memory"), body: ["fact": fact])
        return try Self.makeDecoder().decode(BotMemoryEntryDTO.self, from: data).toDomain()
    }

    public func updateBotMemory(botID: String, memID: String, fact: String) async throws {
        let escapedMem = memID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? memID
        _ = try await send(method: "PATCH", path: botEndpoint(botID, suffix: "/memory/\(escapedMem)"), body: ["fact": fact])
    }

    public func forgetBotMemory(botID: String, memID: String) async throws {
        let escapedMem = memID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? memID
        _ = try await send(method: "DELETE", path: botEndpoint(botID, suffix: "/memory/\(escapedMem)"), body: nil)
    }

    public func tidyBotMemory(botID: String) async throws {
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/memory/tidy"), body: [:])
    }

    public func undoBotMemoryTidy(botID: String) async throws {
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/memory/undo"), body: [:])
    }

    public func configureBotConnector(botID: String, connector: BotConnector, secret: String) async throws {
        var cfg: [String: Any] = [
            "kind": connector.kind,
            "enabled": connector.enabled
        ]
        let trimmedID = connector.connectorID.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmedID.isEmpty { cfg["id"] = trimmedID }
        if !connector.target.isEmpty { cfg["target"] = connector.target }
        if !connector.workspace.isEmpty { cfg["workspace"] = connector.workspace }
        if !connector.hookID.isEmpty { cfg["hook_id"] = connector.hookID }
        if !connector.secretRef.isEmpty { cfg["secret_ref"] = connector.secretRef }
        if !connector.settings.isEmpty { cfg["settings"] = connector.settings }
        var body: [String: Any] = ["config": cfg]
        if !secret.isEmpty { body["secret"] = secret }
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/connectors"), body: body)
    }

    public func removeBotConnector(botID: String, kind: String) async throws {
        try await removeBotConnector(botID: botID, kind: kind, connectorID: "")
    }

    public func removeBotConnector(botID: String, kind: String, connectorID: String) async throws {
        let escapedKind = kind.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? kind
        let trimmedID = connectorID.trimmingCharacters(in: .whitespacesAndNewlines)
        let queryItems = trimmedID.isEmpty ? [] : [URLQueryItem(name: "id", value: trimmedID)]
        _ = try await send(
            method: "DELETE",
            path: botEndpoint(botID, suffix: "/connectors/\(escapedKind)"),
            queryItems: queryItems,
            body: nil
        )
    }

    public func allowBlockedBotSender(botID: String, messageID: String) async throws {
        _ = try await send(
            method: "POST",
            path: botEndpoint(botID, suffix: "/allow-blocked"),
            body: ["message_id": messageID]
        )
    }

    public func addBotAllowedUser(botID: String, user: BotAllowedUser) async throws {
        var body: [String: Any] = [
            "id": user.id,
            "name": user.name,
            "role": user.role.isEmpty ? "Member" : user.role,
            "source": user.source.isEmpty ? "Channels" : user.source
        ]
        if !user.channel.isEmpty { body["channel"] = user.channel }
        _ = try await send(
            method: "POST",
            path: botEndpoint(botID, suffix: "/allowed-users"),
            body: body
        )
    }

    public func keepOnlyBotOwner(botID: String) async throws {
        _ = try await send(method: "POST", path: botEndpoint(botID, suffix: "/keep-only-owner"), body: [:])
    }

    public func createBotGroup(name: String, memberBotIDs: [String], routingMode: String) async throws -> BotGroup {
        let body: [String: Any] = [
            "name": name,
            "member_bot_ids": memberBotIDs,
            "routing_mode": routingMode
        ]
        let data = try await send(method: "POST", path: "api/v1/bots/groups", body: body)
        return try Self.makeDecoder().decode(WireBotGroupDTO.self, from: data).toDomain()
    }

    public func deleteBotGroup(id: String) async throws {
        let escaped = id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? id
        _ = try await send(method: "DELETE", path: "api/v1/bots/groups/\(escaped)", body: nil)
    }

    public func sendBotGroupMessage(groupID: String, text: String) async throws {
        let escaped = groupID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? groupID
        _ = try await send(method: "POST", path: "api/v1/bots/groups/\(escaped)/messages", body: ["text": text])
    }

    // MARK: - Bot Attachments (`internal/remote/bots_attachments.go`)

    private func encodeSegment(_ raw: String) -> String {
        Self.encodePathSegment(raw)
    }

    public func sendBotChatMessageAttachments(botID: String, chatID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        guard !attachments.isEmpty else {
            try await sendBotChatMessage(botID: botID, chatID: chatID, text: text)
            return
        }
        let path = botEndpoint(botID, suffix: "/chats/\(encodeSegment(chatID))/messages/attachments")
        _ = try await sendMultipartAttachments(
            path: path,
            metadata: ["text": text],
            uploads: attachments.map { ($0.name, $0.data) }
        )
    }

    public func sendBotWorkerMessageAttachments(botID: String, workerID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        guard !attachments.isEmpty else {
            try await sendBotWorkerMessage(botID: botID, workerID: workerID, text: text)
            return
        }
        let path = botEndpoint(botID, suffix: "/workers/\(encodeSegment(workerID))/messages/attachments")
        _ = try await sendMultipartAttachments(
            path: path,
            metadata: ["text": text],
            uploads: attachments.map { ($0.name, $0.data) }
        )
    }

    public func sendBotGroupMessageAttachments(groupID: String, text: String, attachments: [BotAttachmentUpload]) async throws {
        guard !attachments.isEmpty else {
            try await sendBotGroupMessage(groupID: groupID, text: text)
            return
        }
        let path = "api/v1/bots/groups/\(encodeSegment(groupID))/messages/attachments"
        _ = try await sendMultipartAttachments(
            path: path,
            metadata: ["text": text],
            uploads: attachments.map { ($0.name, $0.data) }
        )
    }

    /// Resolves a host-relative attachment `url` (e.g. `/api/v1/bots/...`) against the paired base URL.
    func resolveHostResourceURL(_ raw: String) -> URL? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        if let absolute = URL(string: trimmed), let scheme = absolute.scheme?.lowercased(),
           scheme == "http" || scheme == "https" {
            return absolute
        }
        let relative = trimmed.hasPrefix("/") ? trimmed : "/\(trimmed)"
        return URL(string: relative, relativeTo: baseURL)?.absoluteURL
    }

    /// Fetches an authenticated host attachment (image preview or deliverable bytes) with a byte cap.
    func fetchBotAttachmentData(urlString: String, maxBytes: Int = 10 * 1024 * 1024) async throws -> Data {
        guard let url = resolveHostResourceURL(urlString) else {
            throw CoveRemoteError.invalidURL
        }
        var req = URLRequest(url: url, timeoutInterval: 30)
        req.setValue("Bearer \(credentials.token)", forHTTPHeaderField: "Authorization")
        let (data, resp) = try await session.data(for: req)
        try Self.validateHTTP(resp, data: data)
        guard data.count <= maxBytes else { throw URLError(.dataLengthExceedsMaximum) }
        return data
    }

    /// Streams a Bot attachment/deliverable into the host-scoped cache preserving its filename.
    func downloadBotAttachment(
        urlString: String,
        name: String,
        size: Int64 = 0,
        cacheKey: String,
        cacheBaseDirectory: URL? = nil
    ) async throws -> URL {
        let maxBytes: Int64 = 50 * 1024 * 1024
        guard let url = resolveHostResourceURL(urlString) else {
            throw CoveRemoteError.invalidURL
        }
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
        let rootDir = cacheBaseDirectory ?? FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first!
        let hostDigest = SHA256.hash(data: Data(credentials.baseURL.utf8))
            .prefix(8)
            .map { String(format: "%02x", $0) }
            .joined()
        let keyDigest = SHA256.hash(data: Data(cacheKey.utf8))
            .prefix(8)
            .map { String(format: "%02x", $0) }
            .joined()
        let slotDir = rootDir
            .appendingPathComponent("CoveDownloadedFiles", isDirectory: true)
            .appendingPathComponent(hostDigest, isDirectory: true)
            .appendingPathComponent("bot-\(keyDigest)", isDirectory: true)
        let targetURL = slotDir.appendingPathComponent(safeSegment(name), isDirectory: false)

        if let attrs = try? FileManager.default.attributesOfItem(atPath: targetURL.path),
           let existingSize = attrs[.size] as? Int64,
           existingSize > 0,
           size <= 0 || existingSize == size {
            return targetURL
        }

        var req = URLRequest(url: url, timeoutInterval: 120)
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
}

// MARK: - Wire DTOs (`internal/remote/bots_wire.go`)

private struct BotPauseResponseDTO: Decodable {
    let paused: Bool
}

private struct BotAutomationToggleDTO: Decodable {
    let enabled: Bool
}

private struct BotAllowedUserDTO: Decodable {
    let id: String?
    let name: String?
    let role: String?
    let source: String?
    let channel: String?

    func toDomain() -> BotAllowedUser {
        BotAllowedUser(
            id: id ?? UUID().uuidString,
            name: name ?? "",
            role: role ?? "Member",
            source: source ?? "",
            channel: channel ?? ""
        )
    }
}

private struct BotMemoryEntryDTO: Decodable {
    let id: String?
    let date: String?
    let fact: String?

    func toDomain() -> BotMemoryEntry {
        BotMemoryEntry(id: id ?? UUID().uuidString, date: date ?? "", fact: fact ?? "")
    }
}

private struct BotItemDTO: Decodable {
    let id: String?
    let num: Int?
    let bot_id: String?
    let status: String?
    let kind: String?
    let assignee: String?
    let title: String?
    let detail: String?
    let origin: String?
    let wait_reason: String?
    let suggestions: [String]?
    let resolved: String?
    let chat_id: String?
    let worker_id: String?
    let created_at: String?

    func toDomain() -> BotItem {
        BotItem(
            id: id ?? UUID().uuidString,
            num: num ?? 0,
            botID: bot_id ?? "",
            status: status ?? "needs_you",
            kind: kind ?? "decision",
            assignee: assignee ?? "",
            title: title ?? "",
            detail: detail ?? "",
            origin: origin ?? "",
            waitReason: wait_reason ?? "",
            suggestions: suggestions ?? [],
            resolved: resolved ?? "",
            chatID: chat_id ?? "",
            workerID: worker_id ?? "",
            createdAtText: RelativeTimeFormatter.format(isoString: created_at)
        )
    }
}

private struct BotPermissionOptionDTO: Decodable {
    // Go's agent.PermissionOption omits json struct tags, so keys are PascalCase.
    let ID: String?
    let Label: String?
    let Description: String?
    let LabelKey: String?
    let DescKey: String?
    let Danger: Bool?
    let Current: Bool?

    func toDomain() -> BotPermissionOption {
        BotPermissionOption(
            id: ID ?? "",
            label: Label ?? "",
            description: Description ?? "",
            labelKey: LabelKey ?? "",
            descKey: DescKey ?? "",
            danger: Danger ?? false,
            current: Current ?? false
        )
    }
}

private struct BotAutomationDTO: Decodable {
    let id: String?
    let trigger: String?
    let title: String?
    let prompt: String?
    let schedule: String?
    let cron: String?
    let once: Bool?
    let run_at: String?
    let event_source: String?
    let event_filter: String?
    let precheck: String?
    let silent_when_ok: Bool?
    let enabled: Bool?
    let last_run: String?

    func toDomain() -> BotAutomation {
        let rawRunAt = (run_at ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let normalizedRunAt = rawRunAt.hasPrefix("0001-01-01") ? "" : rawRunAt
        return BotAutomation(
            id: id ?? UUID().uuidString,
            trigger: trigger ?? "Schedule",
            title: title ?? "",
            prompt: prompt ?? "",
            schedule: schedule ?? "",
            cronExpr: cron ?? "",
            once: once ?? false,
            runAt: normalizedRunAt,
            eventSource: event_source ?? "",
            eventFilter: event_filter ?? "",
            precheck: precheck ?? "",
            silentWhenOK: silent_when_ok ?? false,
            enabled: enabled ?? false,
            lastRun: last_run ?? ""
        )
    }
}

private struct BotActivityEntryDTO: Decodable {
    let id: String?
    let time: String?
    let trigger: String?
    let summary: String?
    let status: String?

    func toDomain() -> BotActivityEntry {
        BotActivityEntry(
            id: id ?? UUID().uuidString,
            timeText: RelativeTimeFormatter.format(isoString: time),
            trigger: trigger ?? "",
            summary: summary ?? "",
            status: status ?? "ok"
        )
    }
}

private struct BotConnectorDTO: Decodable {
    let id: String?
    let kind: String?
    let enabled: Bool?
    let target: String?
    let workspace: String?
    let hook_id: String?
    let secret_ref: String?
    let settings: [String: String]?

    func toDomain() -> BotConnector {
        BotConnector(
            kind: kind ?? "",
            enabled: enabled ?? false,
            target: target ?? "",
            workspace: workspace ?? "",
            hookID: hook_id ?? "",
            secretRef: secret_ref ?? "",
            settings: settings ?? [:],
            connectorID: id ?? ""
        )
    }
}

private struct BotToolCallDTO: Decodable {
    let id: String?
    let label: String?
    let command: String?
    let done: Bool?
    let failed: Bool?

    func toDomain(index: Int) -> BotToolCall {
        BotToolCall(
            id: (id?.isEmpty == false ? id! : "tc-\(index)-\(label ?? "")"),
            label: label ?? "",
            command: command ?? "",
            done: done ?? false,
            failed: failed ?? false
        )
    }
}

private struct BotCreateOfferDTO: Decodable {
    let name: String?
    let purpose: String?
    let template_id: String?
    let provider: String?
    let model: String?
    let avatar: String?
    let allowed_repos: [String]?
    let created_bot_id: String?

    func toDomain() -> BotCreateOffer {
        BotCreateOffer(
            name: name ?? "",
            purpose: purpose ?? "",
            templateID: template_id ?? "",
            provider: provider ?? "",
            model: model ?? "",
            avatar: avatar ?? "",
            allowedRepos: allowed_repos ?? [],
            createdBotID: created_bot_id ?? ""
        )
    }
}

private struct WireBotMessageDTO: Decodable {
    let id: String?
    let kind: String?
    let trigger_kind: String?
    let trigger_label: String?
    let sender: String?
    let sender_id: String?
    let bot_id: String?
    let channel: String?
    let auth_status: String?
    let text: String?
    let thinking: String?
    let tool_calls: [BotToolCallDTO]?
    let duration_ms: Int64?
    let streaming: Bool?
    let failed: Bool?
    let connector_id: String?
    let connector_kind: String?
    let offer_status: String?
    let create_bot_offer: BotCreateOfferDTO?
    let worker_ref: String?
    let item_ref: String?
    let created_at: String?
    let attachment_meta: [BotAttachment]?

    func toDomain() -> BotMessage {
        BotMessage(
            id: id ?? UUID().uuidString,
            kind: kind ?? "assistant",
            triggerKind: trigger_kind ?? "",
            triggerLabel: trigger_label ?? "",
            sender: sender ?? "",
            senderID: sender_id ?? "",
            botID: bot_id ?? "",
            channel: channel ?? "",
            authStatus: auth_status ?? "",
            text: text ?? "",
            thinking: thinking ?? "",
            toolCalls: (tool_calls ?? []).enumerated().map { $0.element.toDomain(index: $0.offset) },
            durationMS: duration_ms ?? 0,
            streaming: streaming ?? false,
            failed: failed ?? false,
            connectorID: connector_id ?? "",
            connectorKind: connector_kind ?? "",
            offerStatus: offer_status ?? "",
            createBotOffer: create_bot_offer?.toDomain(),
            workerRef: worker_ref ?? "",
            itemRef: item_ref ?? "",
            timeText: RelativeTimeFormatter.format(isoString: created_at),
            attachments: attachment_meta ?? []
        )
    }
}

private struct WireBotChatDTO: Decodable {
    let id: String?
    let title: String?
    let origin: String?
    let channel_label: String?
    let session_id: String?
    let messages: [WireBotMessageDTO]?
    let updated_at: String?

    func toDomain() -> BotChat {
        BotChat(
            id: id ?? UUID().uuidString,
            title: title?.isEmpty == false ? title! : "Home",
            origin: origin ?? "Home",
            channelLabel: channel_label ?? "",
            sessionID: session_id ?? "",
            messages: (messages ?? []).map { $0.toDomain() },
            updatedAtText: RelativeTimeFormatter.format(isoString: updated_at)
        )
    }
}

private struct WireBotWorkerDTO: Decodable {
    let id: String?
    let bot_id: String?
    let chat_id: String?
    let repo_name: String?
    let branch: String?
    let title: String?
    let agent_label: String?
    let status: String?
    let added: Int?
    let removed: Int?
    let files_count: Int?
    let summary: String?
    let messages: [WireBotMessageDTO]?
    let updated_at: String?

    func toDomain() -> BotWorker {
        BotWorker(
            id: id ?? UUID().uuidString,
            botID: bot_id ?? "",
            chatID: chat_id ?? "",
            repoName: repo_name ?? "",
            branch: branch ?? "",
            title: title ?? "",
            agentLabel: agent_label ?? "",
            status: status ?? "running",
            added: added ?? 0,
            removed: removed ?? 0,
            filesCount: files_count ?? 0,
            summary: summary ?? "",
            messages: (messages ?? []).map { $0.toDomain() },
            updatedAtText: RelativeTimeFormatter.format(isoString: updated_at)
        )
    }
}

private struct BotGoalEntryDTO: Decodable {
    let at: String?
    let plan: String?
    let progress: String?
    let finding: String?

    func toDomain(index: Int) -> BotGoalEntry {
        BotGoalEntry(
            id: "ge-\(index)-\(at ?? "")",
            atText: RelativeTimeFormatter.format(isoString: at),
            plan: plan ?? "",
            progress: progress ?? "",
            finding: finding ?? ""
        )
    }
}

private struct BotGoalDTO: Decodable {
    let id: String?
    let objective: String?
    let status: String?
    let helper: String?
    let run_id: String?
    let error: String?
    let skill: String?
    let ask: String?
    let answer: String?
    let journal: [BotGoalEntryDTO]?

    func toDomain() -> BotGoal {
        BotGoal(
            id: id ?? UUID().uuidString,
            objective: objective ?? "",
            status: status ?? "active",
            helper: helper ?? "",
            runID: run_id ?? "",
            error: error ?? "",
            skill: skill ?? "",
            ask: ask ?? "",
            answer: answer ?? "",
            journal: (journal ?? []).enumerated().map { $0.element.toDomain(index: $0.offset) }
        )
    }
}

private struct BotGoalBoardDTO: Decodable {
    let mode: String?
    let limit: Int?
    let day: String?
    let used: Int?
    let goals: [BotGoalDTO]?

    func toDomain() -> BotGoalBoard {
        BotGoalBoard(
            mode: mode?.isEmpty == false ? mode! : "suggest",
            limit: (limit ?? 0) > 0 ? limit! : 6,
            day: day ?? "",
            used: used ?? 0,
            goals: (goals ?? []).map { $0.toDomain() }
        )
    }
}

private struct WireBotDTO: Decodable {
    let id: String
    let name: String?
    let slug: String?
    let avatar: String?
    let purpose: String?
    let paused: Bool?
    let provider: String?
    let model: String?
    let effort: String?
    let permission_mode: String?
    let allowed_repos: [String]?
    let abilities: [String]?
    let tidy_up: Bool?
    let look_around: Bool?
    let auto_memory: Bool?
    let who_can_ask: [BotAllowedUserDTO]?
    let connectors: [BotConnectorDTO]?
    let automations: [BotAutomationDTO]?
    let items: [BotItemDTO]?
    let chats: [WireBotChatDTO]?
    let workers: [WireBotWorkerDTO]?
    let memories: [BotMemoryEntryDTO]?
    let activity: [BotActivityEntryDTO]?
    let soul: String?
    let heartbeat: String?
    let updated_at: String?

    func toDomain() -> BotModel {
        BotModel(
            id: id,
            name: name?.isEmpty == false ? name! : id,
            slug: slug ?? id,
            avatar: avatar?.isEmpty == false ? avatar! : "whale",
            purpose: purpose ?? "",
            paused: paused ?? false,
            provider: provider?.isEmpty == false ? provider! : "claude",
            model: model ?? "",
            effort: effort ?? "",
            permissionMode: permission_mode?.isEmpty == false ? permission_mode! : "Ask for approval",
            allowedRepos: allowed_repos ?? [],
            abilities: abilities ?? [],
            tidyUp: tidy_up ?? true,
            lookAround: look_around ?? false,
            autoMemory: auto_memory ?? true,
            whoCanAsk: (who_can_ask ?? []).map { $0.toDomain() },
            connectors: (connectors ?? []).map { $0.toDomain() },
            automations: (automations ?? []).map { $0.toDomain() },
            items: (items ?? []).map { $0.toDomain() },
            chats: (chats ?? []).map { $0.toDomain() },
            workers: (workers ?? []).map { $0.toDomain() },
            memories: (memories ?? []).map { $0.toDomain() },
            activity: (activity ?? []).map { $0.toDomain() },
            soul: soul ?? "",
            heartbeat: heartbeat ?? "",
            updatedAtText: RelativeTimeFormatter.format(isoString: updated_at)
        )
    }
}

private struct WireBotGroupDTO: Decodable {
    let id: String
    let name: String?
    let member_bot_ids: [String]?
    let reply_mode: String?
    let messages: [WireBotMessageDTO]?
    let updated_at: String?

    func toDomain() -> BotGroup {
        BotGroup(
            id: id,
            name: name?.isEmpty == false ? name! : "Group",
            memberBotIDs: member_bot_ids ?? [],
            replyMode: reply_mode?.isEmpty == false ? reply_mode! : "mention",
            messages: (messages ?? []).map { $0.toDomain() },
            updatedAtText: RelativeTimeFormatter.format(isoString: updated_at)
        )
    }
}

private struct BotsSnapshotDTO: Decodable {
    let modes: [String: [BotPermissionOptionDTO]]?
    let goals: [String: BotGoalBoardDTO]?
    let connector_status: [String: String]?
    let bots: [WireBotDTO]?
    let groups: [WireBotGroupDTO]?
    let active_runs: [String]?
    let repos: [String]?
    let event_seq: UInt64?

    func toDomain() -> BotsSnapshot {
        var goalMap: [String: BotGoalBoard] = [:]
        for (k, v) in goals ?? [:] {
            goalMap[k] = v.toDomain()
        }
        var modeMap: [String: [BotPermissionOption]] = [:]
        for (k, v) in modes ?? [:] {
            modeMap[k] = v.map { $0.toDomain() }.filter { !$0.id.isEmpty }
        }
        return BotsSnapshot(
            bots: (bots ?? []).map { $0.toDomain() },
            groups: (groups ?? []).map { $0.toDomain() },
            goals: goalMap,
            modes: modeMap,
            connectorStatus: connector_status ?? [:],
            activeRuns: active_runs ?? [],
            repos: repos ?? [],
            eventSeq: event_seq ?? 0
        )
    }
}

private struct BotWorkerFileChangeDTO: Decodable {
    // Matches Go's un-tagged `git.FileChange` fields (`Name`, `Path`, `ChangeKind`, `OldContent`, `NewContent`)
    let Name: String?
    let Path: String?
    let ChangeKind: String?
    let OldContent: String?
    let NewContent: String?

    func toDomain() -> DiffFile {
        BotDiffBuilder.buildDiffFile(
            name: Name ?? "",
            path: Path ?? "",
            changeKind: ChangeKind ?? "M",
            oldContent: OldContent ?? "",
            newContent: NewContent ?? ""
        )
    }
}

private struct BotWorkerDiffResponseDTO: Decodable {
    let files: [BotWorkerFileChangeDTO]?
}
