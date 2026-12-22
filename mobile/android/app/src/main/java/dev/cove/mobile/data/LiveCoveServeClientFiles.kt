package dev.cove.mobile.data

import dev.cove.mobile.model.HostFileContent
import dev.cove.mobile.model.HostFileEntry
import dev.cove.mobile.model.ReviewNote
import dev.cove.mobile.model.ReviewNoteAnchor
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
private data class FileEntryDTO(
    val name: String = "",
    val path: String = "",
    @SerialName("is_dir") val isDir: Boolean = false,
    val size: Long = 0L
) {
    fun toDomain() = HostFileEntry(name = name, path = path, isDir = isDir, size = size)
}

@Serializable
private data class FileListingDTO(val entries: List<FileEntryDTO>? = null)

@Serializable
private data class FileContentDTO(
    val path: String = "",
    val content: String = "",
    val size: Long = 0L,
    val binary: Boolean = false,
    val truncated: Boolean = false,
    @SerialName("read_only") val readOnly: Boolean = false
) {
    fun toDomain() = HostFileContent(
        path = path,
        content = content,
        size = size,
        binary = binary,
        truncated = truncated,
        readOnly = readOnly
    )
}

@Serializable
internal data class ReviewNoteAnchorDTO(
    val path: String = "",
    val old: Boolean = false,
    val start: Int = 0,
    val end: Int = 0,
    val offset: Int = 0,
    val context: List<String>? = null,
    val digest: String = ""
) {
    fun toDomain() = ReviewNoteAnchor(
        path = path,
        old = old,
        start = start,
        end = end,
        offset = offset,
        context = context.orEmpty(),
        digest = digest
    )
}

@Serializable
internal data class ReviewNoteDTO(
    val id: String = "",
    val anchor: ReviewNoteAnchorDTO = ReviewNoteAnchorDTO(),
    val text: String = "",
    val resolved: Boolean = false
) {
    fun toDomain() = ReviewNote(
        id = id,
        anchor = anchor.toDomain(),
        text = text,
        resolved = resolved
    )
}

@Serializable
private data class ReviewNotesResponseDTO(val notes: List<ReviewNoteDTO>? = null)

internal fun reviewNoteToJson(note: ReviewNote) = buildJsonObject {
    put("id", note.id)
    put("anchor", buildJsonObject {
        put("path", note.anchor.path)
        put("old", note.anchor.old)
        put("start", note.anchor.start)
        put("end", note.anchor.end)
        put("offset", note.anchor.offset)
        put("context", buildJsonArray {
            note.anchor.context.forEach { add(JsonPrimitive(it)) }
        })
        put("digest", note.anchor.digest)
    })
    put("text", note.text)
    put("resolved", note.resolved)
}

internal fun softControlHeaders(force: Boolean = false): Map<String, String> = buildMap {
    put("X-Cove-Control-Mode", "soft")
    if (force) put("X-Cove-Force-Control", "1")
}

internal suspend fun LiveCoveServeClient.listThreadFilesImpl(
    threadID: String,
    path: String
): List<HostFileEntry> = withContext(Dispatchers.IO) {
    val query = if (path.isNotBlank()) mapOf("path" to path) else emptyMap()
    val body = send("GET", listOf("api", "v1", "threads", threadID, "files"), query, null)
    LiveCoveServeClient.json.decodeFromString(FileListingDTO.serializer(), body)
        .entries.orEmpty().map { it.toDomain() }
}

internal suspend fun LiveCoveServeClient.readThreadFileImpl(
    threadID: String,
    path: String
): HostFileContent = withContext(Dispatchers.IO) {
    val body = send(
        "GET",
        listOf("api", "v1", "threads", threadID, "file"),
        mapOf("path" to path),
        null
    )
    LiveCoveServeClient.json.decodeFromString(FileContentDTO.serializer(), body).toDomain()
}

internal suspend fun LiveCoveServeClient.writeThreadFileImpl(
    threadID: String,
    path: String,
    content: String,
    force: Boolean
) {
    withContext(Dispatchers.IO) {
        val payload = buildJsonObject {
            put("path", path)
            put("content", content)
        }
        send(
            "PUT",
            listOf("api", "v1", "threads", threadID, "file"),
            emptyMap(),
            payload,
            softControlHeaders(force)
        )
    }
}

internal suspend fun LiveCoveServeClient.upsertReviewNoteImpl(
    threadID: String,
    note: ReviewNote
): List<ReviewNote> = withContext(Dispatchers.IO) {
    val body = send(
        "POST",
        listOf("api", "v1", "threads", threadID, "review-notes"),
        emptyMap(),
        reviewNoteToJson(note),
        softControlHeaders()
    )
    LiveCoveServeClient.json.decodeFromString(ReviewNotesResponseDTO.serializer(), body)
        .notes.orEmpty().map { it.toDomain() }
}

internal suspend fun LiveCoveServeClient.deleteReviewNoteImpl(
    threadID: String,
    noteID: String
): List<ReviewNote> = withContext(Dispatchers.IO) {
    val body = send(
        "DELETE",
        listOf("api", "v1", "threads", threadID, "review-notes", noteID),
        emptyMap(),
        null,
        softControlHeaders()
    )
    LiveCoveServeClient.json.decodeFromString(ReviewNotesResponseDTO.serializer(), body)
        .notes.orEmpty().map { it.toDomain() }
}
