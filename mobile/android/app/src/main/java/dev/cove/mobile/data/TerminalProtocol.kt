package dev.cove.mobile.data

import dev.cove.mobile.model.TerminalControlFrame
import kotlinx.serialization.json.Json
import java.nio.ByteBuffer
import java.nio.CharBuffer
import java.nio.charset.CodingErrorAction

sealed interface TerminalWsFrame {
    data class Data(val bytes: ByteArray) : TerminalWsFrame {
        override fun equals(other: Any?): Boolean =
            this === other || (other is Data && bytes.contentEquals(other.bytes))

        override fun hashCode(): Int = bytes.contentHashCode()
    }

    data class Control(val frame: TerminalControlFrame) : TerminalWsFrame
}

/**
 * Binary WebSocket frame codec matching the host's `internal/remote/pty_manager.go`:
 * first byte `0x00` marks raw PTY output/input bytes, `0x01` marks a JSON control frame.
 */
object TerminalFrameCodec {
    const val FRAME_DATA: Byte = 0x00
    const val FRAME_CONTROL: Byte = 0x01

    private val json = Json {
        ignoreUnknownKeys = true
        encodeDefaults = false
    }

    fun encodeData(data: ByteArray): ByteArray {
        val out = ByteArray(data.size + 1)
        out[0] = FRAME_DATA
        System.arraycopy(data, 0, out, 1, data.size)
        return out
    }

    fun encodeControl(frame: TerminalControlFrame): ByteArray {
        val raw = json.encodeToString(TerminalControlFrame.serializer(), frame).toByteArray(Charsets.UTF_8)
        val out = ByteArray(raw.size + 1)
        out[0] = FRAME_CONTROL
        System.arraycopy(raw, 0, out, 1, raw.size)
        return out
    }

    fun decode(message: ByteArray): TerminalWsFrame? {
        if (message.isEmpty()) return null
        return when (message[0]) {
            FRAME_DATA -> TerminalWsFrame.Data(message.copyOfRange(1, message.size))
            FRAME_CONTROL -> {
                if (message.size <= 1) return null
                val raw = String(message, 1, message.size - 1, Charsets.UTF_8)
                val frame = runCatching {
                    json.decodeFromString(TerminalControlFrame.serializer(), raw)
                }.getOrNull() ?: return null
                TerminalWsFrame.Control(frame)
            }
            else -> null
        }
    }
}

/**
 * Pure native terminal output buffer. Decodes incremental UTF-8 chunks, strips ANSI/VT
 * escape sequences, and keeps a bounded monospaced line grid with basic cursor edits.
 */
class TerminalBuffer(
    private val maxLines: Int = MAX_BUFFER_LINES,
    private val maxLineLength: Int = MAX_LINE_LENGTH
) {
    companion object {
        const val MAX_BUFFER_LINES = 4000
        const val MAX_LINE_LENGTH = 2000
        private const val MAX_CSI_LENGTH = 64
    }

    private enum class ParseState { NORMAL, ESCAPE, CSI, OSC, OSC_ESCAPE, STRING, STRING_ESCAPE, CHARSET }

    private val lines = mutableListOf(StringBuilder())
    private var row = 0
    private var col = 0
    private var state = ParseState.NORMAL
    private val csi = StringBuilder()
    private var pendingUtf8 = ByteArray(0)

    @Synchronized
    fun feed(bytes: ByteArray) {
        if (bytes.isEmpty()) return
        val combined = if (pendingUtf8.isEmpty()) bytes else pendingUtf8 + bytes
        val decoder = Charsets.UTF_8.newDecoder()
            .onMalformedInput(CodingErrorAction.REPLACE)
            .onUnmappableCharacter(CodingErrorAction.REPLACE)
        val inBuf = ByteBuffer.wrap(combined)
        val outBuf = CharBuffer.allocate(combined.size + 8)
        val result = decoder.decode(inBuf, outBuf, false)
        pendingUtf8 = if (result.isUnderflow && inBuf.hasRemaining()) {
            ByteArray(inBuf.remaining()).also { inBuf.get(it) }
        } else {
            ByteArray(0)
        }
        outBuf.flip()
        if (outBuf.hasRemaining()) {
            val chars = CharArray(outBuf.remaining())
            outBuf.get(chars)
            processText(String(chars))
        }
    }

    @Synchronized
    fun feed(text: String) {
        if (text.isNotEmpty()) processText(text)
    }

    @Synchronized
    fun snapshot(): String = lines.joinToString("\n") { it.toString() }

    @Synchronized
    fun lineList(): List<String> = lines.map { it.toString() }

    @Synchronized
    fun clear() {
        lines.clear()
        lines.add(StringBuilder())
        row = 0
        col = 0
        state = ParseState.NORMAL
        csi.setLength(0)
        pendingUtf8 = ByteArray(0)
    }

    private fun processText(text: String) {
        for (ch in text) {
            when (state) {
                ParseState.NORMAL -> handleNormal(ch)
                ParseState.ESCAPE -> handleEscape(ch)
                ParseState.CSI -> handleCsiChar(ch)
                ParseState.OSC -> handleOsc(ch)
                ParseState.OSC_ESCAPE -> handleOscEscape(ch)
                ParseState.STRING -> if (ch == '\u001b') state = ParseState.STRING_ESCAPE
                ParseState.STRING_ESCAPE -> state = if (ch == '\\') ParseState.NORMAL else if (ch == '\u001b') ParseState.STRING_ESCAPE else ParseState.STRING
                ParseState.CHARSET -> state = if (ch == '\u001b') ParseState.ESCAPE else ParseState.NORMAL
            }
        }
    }

    private fun handleNormal(ch: Char) {
        when (ch) {
            '\u001b' -> state = ParseState.ESCAPE
            '\n' -> newline()
            '\r' -> col = 0
            '\b' -> if (col > 0) col--
            '\t' -> {
                val step = 8 - (col % 8)
                col = (col + step).coerceAtMost(maxLineLength)
            }
            '\u0007' -> Unit
            else -> {
                if (ch.code >= 0x20 && ch != '\u007f') writeChar(ch)
            }
        }
    }

    private fun handleEscape(ch: Char) {
        when (ch) {
            '[' -> {
                csi.setLength(0)
                state = ParseState.CSI
            }
            ']' -> state = ParseState.OSC
            'P', '^', '_', 'X' -> state = ParseState.STRING
            '(', ')', '*', '+', '-', '.', '/' -> state = ParseState.CHARSET
            'c' -> {
                clearLinesOnly()
                state = ParseState.NORMAL
            }
            '\u001b' -> Unit
            else -> state = ParseState.NORMAL
        }
    }

    private fun handleCsiChar(ch: Char) {
        if (ch == '\u001b') {
            csi.setLength(0)
            state = ParseState.ESCAPE
            return
        }
        val code = ch.code
        if (code in 0x40..0x7E) {
            applyCsi(ch, csi.toString())
            csi.setLength(0)
            state = ParseState.NORMAL
            return
        }
        if (code < 0x20) return
        if (csi.length < MAX_CSI_LENGTH) csi.append(ch)
    }

    private fun handleOsc(ch: Char) {
        when (ch) {
            '\u0007' -> state = ParseState.NORMAL
            '\u001b' -> state = ParseState.OSC_ESCAPE
            else -> Unit
        }
    }

    private fun handleOscEscape(ch: Char) {
        state = when (ch) {
            '\\' -> ParseState.NORMAL
            '\u001b' -> ParseState.OSC_ESCAPE
            else -> ParseState.OSC
        }
    }

    private fun parseCsiParams(raw: String): List<Int> {
        var body = raw
        while (body.isNotEmpty() && body[0] in "?>=<!") body = body.substring(1)
        if (body.isEmpty()) return emptyList()
        return body.split(';').map { part -> part.trim().toIntOrNull() ?: 0 }
    }

    private fun paramAt(params: List<Int>, index: Int, default: Int): Int {
        val value = params.getOrNull(index) ?: 0
        return if (value <= 0) default else value
    }

    private fun applyCsi(finalChar: Char, rawParams: String) {
        val params = parseCsiParams(rawParams)
        when (finalChar) {
            'm' -> Unit
            'H', 'f' -> {
                val r = paramAt(params, 0, 1) - 1
                val c = paramAt(params, 1, 1) - 1
                row = r.coerceIn(0, maxLines - 1)
                ensureLine(row)
                col = c.coerceIn(0, maxLineLength)
            }
            'A' -> row = (row - paramAt(params, 0, 1)).coerceAtLeast(0)
            'B' -> {
                row = (row + paramAt(params, 0, 1)).coerceAtMost(maxLines - 1)
                ensureLine(row)
            }
            'C' -> col = (col + paramAt(params, 0, 1)).coerceAtMost(maxLineLength)
            'D' -> col = (col - paramAt(params, 0, 1)).coerceAtLeast(0)
            'E' -> {
                row = (row + paramAt(params, 0, 1)).coerceAtMost(maxLines - 1)
                ensureLine(row)
                col = 0
            }
            'F' -> {
                row = (row - paramAt(params, 0, 1)).coerceAtLeast(0)
                col = 0
            }
            'G' -> col = (paramAt(params, 0, 1) - 1).coerceIn(0, maxLineLength)
            'd' -> {
                row = (paramAt(params, 0, 1) - 1).coerceIn(0, maxLines - 1)
                ensureLine(row)
            }
            'J' -> eraseDisplay(params.getOrNull(0) ?: 0)
            'K' -> eraseLine(params.getOrNull(0) ?: 0)
            'P' -> deleteChars(paramAt(params, 0, 1))
            '@' -> insertSpaces(paramAt(params, 0, 1))
            'L' -> insertLines(paramAt(params, 0, 1))
            'M' -> deleteLines(paramAt(params, 0, 1))
            else -> Unit
        }
    }

    private fun eraseDisplay(mode: Int) {
        when (mode) {
            0 -> {
                val line = ensureLine(row)
                val cut = col.coerceAtMost(line.length)
                line.setLength(cut)
                while (lines.size > row + 1) lines.removeAt(lines.size - 1)
            }
            1 -> {
                for (i in 0 until row.coerceAtMost(lines.size)) lines[i].setLength(0)
                val line = ensureLine(row)
                val end = col.coerceAtMost(line.length)
                for (i in 0 until end) line.setCharAt(i, ' ')
            }
            else -> clearLinesOnly()
        }
    }

    private fun eraseLine(mode: Int) {
        val line = ensureLine(row)
        when (mode) {
            0 -> line.setLength(col.coerceAtMost(line.length))
            1 -> {
                val end = col.coerceAtMost(line.length)
                for (i in 0 until end) line.setCharAt(i, ' ')
            }
            else -> line.setLength(0)
        }
    }

    private fun deleteChars(count: Int) {
        val line = ensureLine(row)
        if (col < line.length) {
            val end = (col + count).coerceAtMost(line.length)
            line.delete(col, end)
        }
    }

    private fun insertSpaces(count: Int) {
        val line = ensureLine(row)
        val n = count.coerceAtMost(maxLineLength)
        if (col > line.length) {
            while (line.length < col) line.append(' ')
        }
        val insertAt = col.coerceAtMost(line.length)
        repeat(n) { line.insert(insertAt, ' ') }
        if (line.length > maxLineLength) line.setLength(maxLineLength)
    }

    private fun insertLines(count: Int) {
        ensureLine(row)
        val n = count.coerceAtMost(maxLines - lines.size)
        repeat(n) { lines.add(row, StringBuilder()) }
        trimToMaxLines()
    }

    private fun deleteLines(count: Int) {
        if (row >= lines.size) return
        val n = count.coerceAtMost(lines.size - row)
        repeat(n) {
            if (lines.size > 1) lines.removeAt(row) else lines[0].setLength(0)
        }
    }

    private fun writeChar(ch: Char) {
        if (row >= maxLines) {
            val overflow = row - maxLines + 1
            repeat(overflow) { if (lines.isNotEmpty()) lines.removeAt(0) }
            row = (row - overflow).coerceAtLeast(0)
        }
        val line = ensureLine(row)
        if (col > maxLineLength) col = maxLineLength
        if (col > line.length) {
            while (line.length < col) line.append(' ')
        }
        if (col == line.length) line.append(ch) else line.setCharAt(col, ch)
        col++
        if (line.length > maxLineLength) line.setLength(maxLineLength)
    }

    private fun newline() {
        row++
        col = 0
        ensureLine(row)
        trimToMaxLines()
        if (row >= maxLines) {
            val overflow = row - maxLines + 1
            repeat(overflow) { if (lines.isNotEmpty()) lines.removeAt(0) }
            row = (row - overflow).coerceAtLeast(0)
        }
    }

    private fun ensureLine(index: Int): StringBuilder {
        while (lines.size <= index) lines.add(StringBuilder())
        return lines[index]
    }

    private fun trimToMaxLines() {
        while (lines.size > maxLines) lines.removeAt(0)
        if (row >= lines.size) row = lines.lastIndex.coerceAtLeast(0)
    }

    private fun clearLinesOnly() {
        lines.clear()
        lines.add(StringBuilder())
        row = 0
        col = 0
    }
}

/** Convenience helper for stripping ANSI/OSC sequences from a complete output string. */
object AnsiStripper {
    fun strip(input: String): String {
        val buffer = TerminalBuffer()
        buffer.feed(input)
        return buffer.snapshot()
    }
}
