package dev.cove.mobile.data

import java.io.ByteArrayOutputStream

data class CoveSSEFrame(
    val seq: Long,
    val event: String,
    val data: String
)

/**
 * Incremental byte-level Server-Sent Events parser.
 * Mirrors iOS's CoveSSEParser so blank-line (`\n\n`) frame terminators are always
 * honored immediately even across arbitrary chunk boundaries.
 */
class CoveSSEParser(
    initialSeq: Long = 0L,
    private val maxLineBytes: Int = MAX_LINE_BYTES,
    private val maxFrameBytes: Int = MAX_FRAME_BYTES
) {
    private val lineBuffer = ByteArrayOutputStream(128)
    private var currentId: Long = initialSeq
    private var currentEvent: String = "message"
    private val dataLines = mutableListOf<String>()
    private var currentFrameBytes: Int = 0
    private var pendingCR: Boolean = false
    private var droppingLine: Boolean = false
    private var droppingFrame: Boolean = false

    fun feed(byteVal: Int): CoveSSEFrame? {
        if (byteVal == '\r'.code) {
            val frame = finishLine()
            pendingCR = true
            return frame
        }
        if (byteVal == '\n'.code) {
            if (pendingCR) {
                pendingCR = false
                return null
            }
            return finishLine()
        }
        pendingCR = false
        if (droppingLine) return null
        if (lineBuffer.size() >= maxLineBytes) {
            lineBuffer.reset()
            droppingLine = true
            droppingFrame = true
            dataLines.clear()
            currentFrameBytes = 0
            return null
        }
        lineBuffer.write(byteVal)
        return null
    }

    private fun finishLine(): CoveSSEFrame? {
        if (droppingLine) {
            lineBuffer.reset()
            droppingLine = false
            return null
        }
        val raw = lineBuffer.toByteArray()
        lineBuffer.reset()
        val line = String(raw, 0, raw.size, Charsets.UTF_8)
        return processLine(line)
    }

    private fun processLine(line: String): CoveSSEFrame? {
        if (line.isEmpty()) {
            if (droppingFrame) {
                droppingFrame = false
                currentEvent = "message"
                dataLines.clear()
                currentFrameBytes = 0
                return null
            }
            if (dataLines.isEmpty()) return null
            val payload = dataLines.joinToString("\n")
            val frame = CoveSSEFrame(seq = currentId, event = currentEvent, data = payload)
            currentEvent = "message"
            dataLines.clear()
            currentFrameBytes = 0
            return frame
        }
        if (droppingFrame || line.startsWith(":")) {
            return null // discarded oversized frame or comment / heartbeat ping
        }
        when {
            line.startsWith("id:") -> {
                line.substring(3).trim().toLongOrNull()?.let { currentId = it }
            }
            line.startsWith("event:") -> {
                currentEvent = line.substring(6).trim().ifEmpty { "message" }
            }
            line.startsWith("data:") -> {
                var payload = line.substring(5)
                if (payload.startsWith(" ")) payload = payload.substring(1)
                val addedBytes = payload.toByteArray(Charsets.UTF_8).size + if (dataLines.isEmpty()) 0 else 1
                if (currentFrameBytes + addedBytes > maxFrameBytes) {
                    droppingFrame = true
                    dataLines.clear()
                    currentFrameBytes = 0
                    return null
                }
                currentFrameBytes += addedBytes
                dataLines.add(payload)
            }
        }
        return null
    }

    companion object {
        const val MAX_LINE_BYTES: Int = 1024 * 1024 // 1 MiB
        const val MAX_FRAME_BYTES: Int = 4 * 1024 * 1024 // 4 MiB
    }
}
