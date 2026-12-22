package dev.cove.mobile.store

import dev.cove.mobile.data.CoveRemoteException
import dev.cove.mobile.data.TerminalBuffer
import dev.cove.mobile.data.TerminalSocketCallbacks
import dev.cove.mobile.data.formatRemoteError
import dev.cove.mobile.model.TerminalControlFrame
import dev.cove.mobile.model.TerminalCreateInput
import dev.cove.mobile.model.TerminalInfo
import dev.cove.mobile.model.TerminalKeys
import dev.cove.mobile.model.TerminalUiState
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

private fun CoveStore.updateTerminal(transform: (TerminalUiState) -> TerminalUiState) {
    _state.update { cur -> cur.copy(terminal = transform(cur.terminal)) }
}

private fun upsertTerminalSession(sessions: List<TerminalInfo>, session: TerminalInfo): List<TerminalInfo> {
    val index = sessions.indexOfFirst { it.id == session.id }
    return if (index >= 0) {
        sessions.toMutableList().also { it[index] = session }
    } else {
        sessions + session
    }
}

private fun CoveStore.updateTerminalSession(sessionId: String, transform: (TerminalInfo) -> TerminalInfo) {
    updateTerminal { cur ->
        cur.copy(sessions = cur.sessions.map { if (it.id == sessionId) transform(it) else it })
    }
}

private fun CoveStore.recordTerminalFailure(error: Exception, toast: Boolean) {
    val message = formatRemoteError(error, l10n)
    val requiredScope = (error as? CoveRemoteException.ForbiddenScope)?.requiredScope
    updateTerminal {
        it.copy(
            loading = false,
            connecting = false,
            error = message,
            requiredScope = requiredScope ?: it.requiredScope
        )
    }
    if (toast) showToast(l10n.t("terminal.actionFailed"), message)
}

internal fun CoveStore.detachTerminalSocket() {
    terminalConnectionSeq++
    val socket = terminalSocket
    terminalSocket = null
    runCatching { socket?.close() }
}

fun CoveStore.openTerminals(threadId: String? = null) {
    val targetThread = threadId ?: _state.value.activeThreadId
    _state.update { cur ->
        cur.copy(
            showTerminals = true,
            terminal = cur.terminal.copy(
                originThreadId = targetThread.orEmpty(),
                error = null,
                requiredScope = null
            )
        )
    }
    scope.launch { refreshTerminals() }
}

fun CoveStore.closeTerminals() {
    detachTerminalSocket()
    terminalBuffers.clear()
    _state.update { it.copy(showTerminals = false, terminal = TerminalUiState()) }
}

fun CoveStore.closeTerminalSession() {
    val activeId = _state.value.terminal.activeSessionId
    detachTerminalSocket()
    if (activeId != null) terminalBuffers.remove(activeId)
    updateTerminal {
        it.copy(
            activeSessionId = null,
            connecting = false,
            connected = false,
            output = "",
            error = null,
            requiredScope = null,
            controlRejected = false
        )
    }
}

suspend fun CoveStore.refreshTerminals() {
    val activeClient = client
    if (activeClient == null || !_state.value.supportsTerminals) {
        updateTerminal { it.copy(loading = false) }
        return
    }
    updateTerminal { it.copy(loading = true, error = null, requiredScope = null) }
    try {
        val sessions = activeClient.listTerminals(_state.value.terminal.originThreadId)
        updateTerminal { it.copy(sessions = sessions, loading = false, error = null, requiredScope = null) }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        recordTerminalFailure(e, toast = false)
    }
}

suspend fun CoveStore.createTerminal(kind: String = "shell", threadId: String? = null) {
    val activeClient = client ?: return
    if (!_state.value.supportsTerminals) return
    val targetThread = threadId ?: _state.value.terminal.originThreadId
    updateTerminal { it.copy(loading = true, error = null, requiredScope = null) }
    try {
        val info = activeClient.createTerminal(
            TerminalCreateInput(
                threadId = targetThread,
                kind = kind.ifBlank { "shell" },
                cols = 80,
                rows = 24,
                reuse = true
            )
        )
        updateTerminal {
            it.copy(
                loading = false,
                sessions = upsertTerminalSession(it.sessions, info),
                error = null,
                requiredScope = null
            )
        }
        attachTerminal(info)
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        recordTerminalFailure(e, toast = true)
    }
}

suspend fun CoveStore.deleteTerminal(id: String? = null) {
    val activeClient = client ?: return
    val targetId = id ?: _state.value.terminal.activeSessionId ?: return
    try {
        activeClient.deleteTerminal(targetId)
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        recordTerminalFailure(e, toast = true)
        return
    }
    if (_state.value.terminal.activeSessionId == targetId) {
        closeTerminalSession()
    }
    updateTerminal { cur ->
        cur.copy(sessions = cur.sessions.filterNot { it.id == targetId })
    }
}

suspend fun CoveStore.takeTerminalControl(id: String? = null) {
    val activeClient = client ?: return
    val targetId = id ?: _state.value.terminal.activeSessionId ?: return
    try {
        val info = activeClient.takeTerminalControl(targetId)
        updateTerminal { cur ->
            val isActive = cur.activeSessionId == targetId
            cur.copy(
                sessions = upsertTerminalSession(cur.sessions, info),
                isController = if (isActive) true else cur.isController,
                controllerName = info.controllerName,
                viewers = info.viewers,
                error = if (isActive) null else cur.error,
                controlRejected = if (isActive) false else cur.controlRejected
            )
        }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        recordTerminalFailure(e, toast = true)
    }
}

suspend fun CoveStore.attachTerminal(session: TerminalInfo) {
    val activeClient = client ?: return
    terminalConnectionSeq++
    val token = terminalConnectionSeq
    val previous = terminalSocket
    terminalSocket = null
    runCatching { previous?.close() }
    val buffer = TerminalBuffer()
    terminalBuffers[session.id] = buffer
    _state.update { cur ->
        cur.copy(
            terminal = cur.terminal.copy(
                activeSessionId = session.id,
                sessions = upsertTerminalSession(cur.terminal.sessions, session),
                connecting = true,
                connected = false,
                running = session.running,
                exitCode = session.exitCode,
                isController = false,
                controllerName = session.controllerName,
                viewers = session.viewers,
                cols = if (session.cols > 0) session.cols else 80,
                rows = if (session.rows > 0) session.rows else 24,
                output = "",
                error = null,
                requiredScope = null,
                controlRejected = false
            )
        )
    }
    val store = this
    val callbacks = object : TerminalSocketCallbacks {
        override fun onConnected() {
            if (store.terminalConnectionSeq != token) return
            store.updateTerminal { it.copy(connecting = false, connected = true, error = null) }
        }

        override fun onData(bytes: ByteArray) {
            if (store.terminalConnectionSeq != token) return
            buffer.feed(bytes)
            val snapshot = buffer.snapshot()
            store.updateTerminal { it.copy(output = snapshot) }
        }

        override fun onControl(frame: TerminalControlFrame) {
            if (store.terminalConnectionSeq != token) return
            store.handleTerminalControl(session.id, frame)
        }

        override fun onDisconnected(error: String?) {
            if (store.terminalConnectionSeq != token) return
            store.updateTerminal { cur ->
                val lost = store.l10n.t("terminal.connectionLost")
                val wasActive = cur.connected || cur.connecting
                val message = when {
                    !error.isNullOrBlank() -> lost
                    wasActive && cur.running -> lost
                    else -> cur.error
                }
                cur.copy(connecting = false, connected = false, error = message ?: cur.error)
            }
        }
    }
    val handle = try {
        activeClient.openTerminalSocket(session.id, callbacks)
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        recordTerminalFailure(e, toast = true)
        return
    }
    if (terminalConnectionSeq != token) {
        runCatching { handle?.close() }
        return
    }
    terminalSocket = handle
    if (handle == null) {
        updateTerminal { it.copy(connecting = false, connected = false, error = l10n.t("terminal.connectionLost")) }
    }
}

private fun CoveStore.handleTerminalControl(sessionId: String, frame: TerminalControlFrame) {
    when (frame.type) {
        "hello", "control" -> {
            updateTerminal { cur ->
                cur.copy(
                    connecting = false,
                    connected = true,
                    cols = if (frame.cols > 0) frame.cols else cur.cols,
                    rows = if (frame.rows > 0) frame.rows else cur.rows,
                    controllerName = frame.controllerName,
                    isController = frame.isController,
                    viewers = frame.viewers,
                    running = frame.running,
                    exitCode = frame.exitCode,
                    controlRejected = if (frame.rejected) true else cur.controlRejected,
                    error = if (frame.rejected) l10n.t("terminal.controlRejected") else cur.error
                )
            }
            updateTerminalSession(sessionId) { info ->
                info.copy(
                    cols = if (frame.cols > 0) frame.cols else info.cols,
                    rows = if (frame.rows > 0) frame.rows else info.rows,
                    controllerName = frame.controllerName,
                    viewers = frame.viewers,
                    running = frame.running,
                    exitCode = frame.exitCode
                )
            }
        }
        "resized" -> {
            updateTerminal { cur ->
                cur.copy(
                    cols = if (frame.cols > 0) frame.cols else cur.cols,
                    rows = if (frame.rows > 0) frame.rows else cur.rows
                )
            }
            updateTerminalSession(sessionId) { info ->
                info.copy(
                    cols = if (frame.cols > 0) frame.cols else info.cols,
                    rows = if (frame.rows > 0) frame.rows else info.rows
                )
            }
        }
        "exit" -> {
            updateTerminal { cur ->
                cur.copy(running = false, exitCode = frame.exitCode)
            }
            updateTerminalSession(sessionId) { info ->
                info.copy(running = false, exitCode = frame.exitCode)
            }
        }
        "ping" -> {
            terminalSocket?.sendControl(TerminalControlFrame(type = "pong", sessionId = sessionId))
        }
        else -> Unit
    }
}

fun CoveStore.reconnectTerminal() {
    val id = _state.value.terminal.activeSessionId ?: return
    val info = _state.value.terminal.sessions.firstOrNull { it.id == id } ?: TerminalInfo(id = id)
    scope.launch { attachTerminal(info) }
}

fun CoveStore.sendTerminalInput(text: String) {
    if (text.isEmpty()) return
    val socket = terminalSocket ?: return
    if (!_state.value.terminal.connected) return
    socket.sendInput(text.toByteArray(Charsets.UTF_8))
}

fun CoveStore.sendTerminalLine(text: String) {
    sendTerminalInput(text + TerminalKeys.ENTER)
}

fun CoveStore.sendTerminalSpecialKey(sequence: String) {
    sendTerminalInput(sequence)
}

fun CoveStore.resizeTerminal(cols: Int, rows: Int) {
    if (cols <= 0 || rows <= 0) return
    updateTerminal { it.copy(cols = cols, rows = rows) }
    val id = _state.value.terminal.activeSessionId ?: return
    terminalSocket?.sendControl(
        TerminalControlFrame(type = "resize", sessionId = id, cols = cols, rows = rows)
    )
}
