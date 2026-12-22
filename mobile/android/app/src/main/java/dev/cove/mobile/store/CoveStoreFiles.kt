package dev.cove.mobile.store

import dev.cove.mobile.data.CoveRemoteException
import dev.cove.mobile.data.formatRemoteError
import dev.cove.mobile.model.ReviewNote
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.update

// MARK: - Thread file browser & editor

suspend fun CoveStore.loadThreadFiles(threadId: String, path: String? = null) {
    val activeClient = client ?: return
    val targetPath = path ?: _state.value.threadFilesByThread[threadId]?.path.orEmpty()
    _state.update { cur ->
        val prev = cur.threadFilesByThread[threadId]
        val loadingState = if (prev != null && prev.path == targetPath) {
            prev.copy(loading = true, error = null)
        } else {
            ThreadFilesState(path = targetPath, loading = true)
        }
        cur.copy(threadFilesByThread = cur.threadFilesByThread + (threadId to loadingState))
    }
    try {
        val entries = activeClient.listThreadFiles(threadId, targetPath)
        _state.update { cur ->
            val prev = cur.threadFilesByThread[threadId] ?: ThreadFilesState()
            cur.copy(
                threadFilesByThread = cur.threadFilesByThread + (
                    threadId to prev.copy(
                        path = targetPath,
                        entries = entries,
                        loading = false,
                        error = null
                    )
                )
            )
        }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        val message = formatRemoteError(e, l10n)
        _state.update { cur ->
            val prev = cur.threadFilesByThread[threadId] ?: ThreadFilesState(path = targetPath)
            cur.copy(
                threadFilesByThread = cur.threadFilesByThread + (
                    threadId to prev.copy(path = targetPath, loading = false, error = message)
                )
            )
        }
    }
}

suspend fun CoveStore.openThreadFile(threadId: String, path: String) {
    val activeClient = client ?: return
    _state.update { cur ->
        val prev = cur.threadFileEditorsByThread[threadId]
        val loadingState = if (prev != null && prev.path == path) {
            prev.copy(loading = true, error = null, conflictController = null)
        } else {
            ThreadFileEditorState(path = path, loading = true)
        }
        cur.copy(threadFileEditorsByThread = cur.threadFileEditorsByThread + (threadId to loadingState))
    }
    try {
        val content = activeClient.readThreadFile(threadId, path)
        _state.update { cur ->
            val editor = ThreadFileEditorState(
                path = content.path.ifBlank { path },
                original = content,
                draft = if (content.binary) "" else content.content,
                loading = false
            )
            cur.copy(threadFileEditorsByThread = cur.threadFileEditorsByThread + (threadId to editor))
        }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        val message = formatRemoteError(e, l10n)
        _state.update { cur ->
            val prev = cur.threadFileEditorsByThread[threadId] ?: ThreadFileEditorState(path = path)
            cur.copy(
                threadFileEditorsByThread = cur.threadFileEditorsByThread + (
                    threadId to prev.copy(path = path, loading = false, error = message)
                )
            )
        }
    }
}

fun CoveStore.setThreadFileDraft(threadId: String, text: String) {
    _state.update { cur ->
        val editor = cur.threadFileEditorsByThread[threadId] ?: return@update cur
        if (editor.isReadOnly) return@update cur
        cur.copy(
            threadFileEditorsByThread = cur.threadFileEditorsByThread + (
                threadId to editor.copy(draft = text, error = null)
            )
        )
    }
}

fun CoveStore.closeThreadFileEditor(threadId: String) {
    _state.update { cur ->
        cur.copy(threadFileEditorsByThread = cur.threadFileEditorsByThread - threadId)
    }
}

suspend fun CoveStore.saveThreadFile(threadId: String, force: Boolean = false): Boolean {
    val activeClient = client ?: return false
    val editor = _state.value.threadFileEditorsByThread[threadId] ?: return false
    val original = editor.original ?: return false
    if (editor.loading || editor.saving || editor.isReadOnly) return false
    val path = editor.path
    val draft = editor.draft
    _state.update { cur ->
        val current = cur.threadFileEditorsByThread[threadId] ?: return@update cur
        cur.copy(
            threadFileEditorsByThread = cur.threadFileEditorsByThread + (
                threadId to current.copy(saving = true, error = null)
            )
        )
    }
    try {
        activeClient.writeThreadFile(threadId, path, draft, force)
        _state.update { cur ->
            val current = cur.threadFileEditorsByThread[threadId] ?: return@update cur
            val updatedOriginal = (current.original ?: original).copy(
                path = path,
                content = draft,
                size = draft.toByteArray(Charsets.UTF_8).size.toLong()
            )
            cur.copy(
                threadFileEditorsByThread = cur.threadFileEditorsByThread + (
                    threadId to current.copy(
                        original = updatedOriginal,
                        draft = draft,
                        saving = false,
                        error = null,
                        conflictController = null
                    )
                )
            )
        }
        showToast(l10n.t("files.savedTitle"), path)
        return true
    } catch (e: CancellationException) {
        throw e
    } catch (e: CoveRemoteException.ControlConflict) {
        val message = formatRemoteError(e, l10n)
        _state.update { cur ->
            val current = cur.threadFileEditorsByThread[threadId] ?: return@update cur
            cur.copy(
                threadFileEditorsByThread = cur.threadFileEditorsByThread + (
                    threadId to current.copy(
                        saving = false,
                        error = message,
                        conflictController = e.controllerName.ifBlank { "" }
                    )
                )
            )
        }
        return false
    } catch (e: Exception) {
        val message = formatRemoteError(e, l10n)
        _state.update { cur ->
            val current = cur.threadFileEditorsByThread[threadId] ?: return@update cur
            cur.copy(
                threadFileEditorsByThread = cur.threadFileEditorsByThread + (
                    threadId to current.copy(saving = false, error = message)
                )
            )
        }
        showToast(l10n.t("files.saveFailed"), message)
        return false
    }
}

// MARK: - Review notes CRUD

suspend fun CoveStore.upsertReviewNote(threadId: String, note: ReviewNote): Boolean {
    val activeClient = client ?: return false
    return try {
        val notes = activeClient.upsertReviewNote(threadId, note)
        _state.update { cur ->
            cur.copy(
                threads = cur.threads.map { th ->
                    if (th.id != threadId) th else th.copy(reviewNotes = notes)
                }
            )
        }
        showToast(l10n.t("notes.savedTitle"), note.anchor.path)
        true
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        showToast(l10n.t("notes.actionFailed"), formatRemoteError(e, l10n))
        false
    }
}

suspend fun CoveStore.deleteReviewNote(threadId: String, noteId: String): Boolean {
    val activeClient = client ?: return false
    val note = _state.value.thread(threadId)?.reviewNotes?.firstOrNull { it.id == noteId }
    return try {
        val notes = activeClient.deleteReviewNote(threadId, noteId)
        _state.update { cur ->
            cur.copy(
                threads = cur.threads.map { th ->
                    if (th.id != threadId) th else th.copy(reviewNotes = notes)
                }
            )
        }
        showToast(l10n.t("notes.deletedTitle"), note?.anchor?.path.orEmpty())
        true
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        showToast(l10n.t("notes.actionFailed"), formatRemoteError(e, l10n))
        false
    }
}
