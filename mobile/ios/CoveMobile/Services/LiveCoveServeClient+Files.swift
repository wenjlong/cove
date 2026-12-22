import Foundation

extension LiveCoveServeClient {
    // MARK: - Thread File Browser / Editor (`internal/remote/server_ext.go`)

    public func listThreadFiles(threadID: String, path: String) async throws -> [ThreadFileEntry] {
        let query = path.isEmpty ? [] : [URLQueryItem(name: "path", value: path)]
        let data = try await send(
            method: "GET",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/files",
            queryItems: query,
            body: nil
        )
        let dto = try Self.makeDecoder().decode(ThreadFilesEnvelopeDTO.self, from: data)
        return dto.entries ?? []
    }

    public func readThreadFile(threadID: String, path: String) async throws -> ThreadFileContent {
        let data = try await send(
            method: "GET",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/file",
            queryItems: [URLQueryItem(name: "path", value: path)],
            body: nil
        )
        return try Self.makeDecoder().decode(ThreadFileContent.self, from: data)
    }

    public func writeThreadFile(threadID: String, path: String, content: String) async throws {
        _ = try await send(
            method: "PUT",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/file",
            body: ["path": path, "content": content],
            headers: Self.softControlHeaders
        )
    }

    // MARK: - Review Notes (`internal/remote/server_ext.go`)

    public func upsertReviewNote(threadID: String, note: ReviewNote) async throws -> [ReviewNote] {
        let data = try await send(
            method: "POST",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/review-notes",
            body: note.wireDictionary,
            headers: Self.softControlHeaders
        )
        let dto = try Self.makeDecoder().decode(ReviewNotesEnvelopeDTO.self, from: data)
        return dto.notes ?? []
    }

    public func deleteReviewNote(threadID: String, noteID: String) async throws -> [ReviewNote] {
        let data = try await send(
            method: "DELETE",
            path: "api/v1/threads/\(Self.encodePathSegment(threadID))/review-notes/\(Self.encodePathSegment(noteID))",
            body: nil,
            headers: Self.softControlHeaders
        )
        let dto = try Self.makeDecoder().decode(ReviewNotesEnvelopeDTO.self, from: data)
        return dto.notes ?? []
    }
}

private struct ThreadFilesEnvelopeDTO: Decodable {
    let entries: [ThreadFileEntry]?
}

private struct ReviewNotesEnvelopeDTO: Decodable {
    let notes: [ReviewNote]?
}
