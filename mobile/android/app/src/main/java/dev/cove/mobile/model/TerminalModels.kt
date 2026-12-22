package dev.cove.mobile.model

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

data class TerminalInfo(
    val id: String,
    val threadId: String = "",
    val kind: String = "shell", // "shell" or "tui"
    val cwd: String = "",
    val cols: Int = 80,
    val rows: Int = 24,
    val running: Boolean = true,
    val exitCode: Int = 0,
    val controllerId: String = "",
    val controllerName: String = "",
    val viewers: Int = 0,
    val createdAt: String = ""
) {
    val isTui: Boolean get() = kind.equals("tui", ignoreCase = true)
}

data class TerminalCreateInput(
    val threadId: String = "",
    val kind: String = "shell",
    val cols: Int = 80,
    val rows: Int = 24,
    val reuse: Boolean = true
)

@Serializable
data class TerminalControlFrame(
    val type: String,
    @SerialName("session_id") val sessionId: String = "",
    val cols: Int = 0,
    val rows: Int = 0,
    val width: Int = 0,
    val height: Int = 0,
    @SerialName("controller_id") val controllerId: String = "",
    @SerialName("controller_name") val controllerName: String = "",
    @SerialName("is_controller") val isController: Boolean = false,
    val viewers: Int = 0,
    val running: Boolean = false,
    @SerialName("exit_code") val exitCode: Int = 0,
    val rejected: Boolean = false,
    val message: String = ""
)

data class TerminalUiState(
    val sessions: List<TerminalInfo> = emptyList(),
    val activeSessionId: String? = null,
    val originThreadId: String = "",
    val loading: Boolean = false,
    val connecting: Boolean = false,
    val connected: Boolean = false,
    val running: Boolean = true,
    val exitCode: Int = 0,
    val isController: Boolean = false,
    val controllerName: String = "",
    val viewers: Int = 0,
    val cols: Int = 80,
    val rows: Int = 24,
    val output: String = "",
    val error: String? = null,
    val requiredScope: String? = null,
    val controlRejected: Boolean = false
)

/** Control byte sequences sent to the remote PTY for the native special-key row. */
object TerminalKeys {
    const val ESC = "\u001b"
    const val TAB = "\t"
    const val CTRL_C = "\u0003"
    const val CTRL_D = "\u0004"
    const val ENTER = "\r"
    const val ARROW_UP = "\u001b[A"
    const val ARROW_DOWN = "\u001b[B"
    const val ARROW_RIGHT = "\u001b[C"
    const val ARROW_LEFT = "\u001b[D"
}
