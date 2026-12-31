import Foundation

// MARK: - Terminal DTOs (`internal/remote/pty_manager.go`)

/// Metadata for one persistent host-side PTY session (`TerminalInfo`).
public struct RemoteTerminalInfo: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    public var threadID: String
    public var kind: String
    public var cwd: String
    public var cols: Int
    public var rows: Int
    public var running: Bool
    public var exitCode: Int
    public var controllerID: String
    public var controllerName: String
    public var viewers: Int
    public var createdAt: String

    public init(
        id: String,
        threadID: String = "",
        kind: String = "shell",
        cwd: String = "",
        cols: Int = 100,
        rows: Int = 28,
        running: Bool = true,
        exitCode: Int = 0,
        controllerID: String = "",
        controllerName: String = "",
        viewers: Int = 0,
        createdAt: String = ""
    ) {
        self.id = id
        self.threadID = threadID
        self.kind = kind
        self.cwd = cwd
        self.cols = cols
        self.rows = rows
        self.running = running
        self.exitCode = exitCode
        self.controllerID = controllerID
        self.controllerName = controllerName
        self.viewers = viewers
        self.createdAt = createdAt
    }

    private enum CodingKeys: String, CodingKey {
        case id
        case threadID = "thread_id"
        case kind, cwd, cols, rows, running
        case exitCode = "exit_code"
        case controllerID = "controller_id"
        case controllerName = "controller_name"
        case viewers
        case createdAt = "created_at"
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        self.threadID = try c.decodeIfPresent(String.self, forKey: .threadID) ?? ""
        self.kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? "shell"
        self.cwd = try c.decodeIfPresent(String.self, forKey: .cwd) ?? ""
        self.cols = try c.decodeIfPresent(Int.self, forKey: .cols) ?? 100
        self.rows = try c.decodeIfPresent(Int.self, forKey: .rows) ?? 28
        self.running = try c.decodeIfPresent(Bool.self, forKey: .running) ?? false
        self.exitCode = try c.decodeIfPresent(Int.self, forKey: .exitCode) ?? 0
        self.controllerID = try c.decodeIfPresent(String.self, forKey: .controllerID) ?? ""
        self.controllerName = try c.decodeIfPresent(String.self, forKey: .controllerName) ?? ""
        self.viewers = try c.decodeIfPresent(Int.self, forKey: .viewers) ?? 0
        self.createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(id, forKey: .id)
        try c.encode(threadID, forKey: .threadID)
        try c.encode(kind, forKey: .kind)
        try c.encode(cwd, forKey: .cwd)
        try c.encode(cols, forKey: .cols)
        try c.encode(rows, forKey: .rows)
        try c.encode(running, forKey: .running)
        try c.encode(exitCode, forKey: .exitCode)
        try c.encode(controllerID, forKey: .controllerID)
        try c.encode(controllerName, forKey: .controllerName)
        try c.encode(viewers, forKey: .viewers)
        try c.encode(createdAt, forKey: .createdAt)
    }
}

/// JSON payload carried inside `0x01` WebSocket control frames (`TerminalControlFrame`).
public struct TerminalControlFrame: Equatable, Sendable {
    public var type: String
    public var sessionID: String?
    public var cols: Int?
    public var rows: Int?
    public var width: Int?
    public var height: Int?
    public var controllerID: String?
    public var controllerName: String?
    public var isController: Bool?
    public var viewers: Int?
    public var running: Bool?
    public var exitCode: Int?
    public var rejected: Bool?
    public var message: String?

    public init(
        type: String,
        sessionID: String? = nil,
        cols: Int? = nil,
        rows: Int? = nil,
        width: Int? = nil,
        height: Int? = nil,
        controllerID: String? = nil,
        controllerName: String? = nil,
        isController: Bool? = nil,
        viewers: Int? = nil,
        running: Bool? = nil,
        exitCode: Int? = nil,
        rejected: Bool? = nil,
        message: String? = nil
    ) {
        self.type = type
        self.sessionID = sessionID
        self.cols = cols
        self.rows = rows
        self.width = width
        self.height = height
        self.controllerID = controllerID
        self.controllerName = controllerName
        self.isController = isController
        self.viewers = viewers
        self.running = running
        self.exitCode = exitCode
        self.rejected = rejected
        self.message = message
    }
}

extension TerminalControlFrame: Codable {
    private enum CodingKeys: String, CodingKey {
        case type
        case sessionID = "session_id"
        case cols, rows, width, height
        case controllerID = "controller_id"
        case controllerName = "controller_name"
        case isController = "is_controller"
        case viewers, running
        case exitCode = "exit_code"
        case rejected, message
    }

    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.type = try c.decodeIfPresent(String.self, forKey: .type) ?? ""
        self.sessionID = try c.decodeIfPresent(String.self, forKey: .sessionID)
        self.cols = try c.decodeIfPresent(Int.self, forKey: .cols)
        self.rows = try c.decodeIfPresent(Int.self, forKey: .rows)
        self.width = try c.decodeIfPresent(Int.self, forKey: .width)
        self.height = try c.decodeIfPresent(Int.self, forKey: .height)
        self.controllerID = try c.decodeIfPresent(String.self, forKey: .controllerID)
        self.controllerName = try c.decodeIfPresent(String.self, forKey: .controllerName)
        self.isController = try c.decodeIfPresent(Bool.self, forKey: .isController)
        self.viewers = try c.decodeIfPresent(Int.self, forKey: .viewers)
        self.running = try c.decodeIfPresent(Bool.self, forKey: .running)
        self.exitCode = try c.decodeIfPresent(Int.self, forKey: .exitCode)
        self.rejected = try c.decodeIfPresent(Bool.self, forKey: .rejected)
        self.message = try c.decodeIfPresent(String.self, forKey: .message)
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(type, forKey: .type)
        try c.encodeIfPresent(sessionID, forKey: .sessionID)
        try c.encodeIfPresent(cols, forKey: .cols)
        try c.encodeIfPresent(rows, forKey: .rows)
        try c.encodeIfPresent(width, forKey: .width)
        try c.encodeIfPresent(height, forKey: .height)
        try c.encodeIfPresent(controllerID, forKey: .controllerID)
        try c.encodeIfPresent(controllerName, forKey: .controllerName)
        try c.encodeIfPresent(isController, forKey: .isController)
        try c.encodeIfPresent(viewers, forKey: .viewers)
        try c.encodeIfPresent(running, forKey: .running)
        try c.encodeIfPresent(exitCode, forKey: .exitCode)
        try c.encodeIfPresent(rejected, forKey: .rejected)
        try c.encodeIfPresent(message, forKey: .message)
    }
}

// MARK: - Binary WebSocket Frame Protocol

/// One decoded terminal WebSocket binary message:
/// `0x00` followed by raw PTY bytes, or `0x01` followed by a JSON control frame.
public enum TerminalFrame: Equatable, Sendable {
    case data(Data)
    case control(TerminalControlFrame)
}

public enum TerminalFrameCodec {
    public static let dataMarker: UInt8 = 0x00
    public static let controlMarker: UInt8 = 0x01

    public static func encodeData(_ data: Data) -> Data {
        var frame = Data(capacity: data.count + 1)
        frame.append(dataMarker)
        frame.append(data)
        return frame
    }

    public static func encodeControl(_ control: TerminalControlFrame) throws -> Data {
        let json = try JSONEncoder().encode(control)
        var frame = Data(capacity: json.count + 1)
        frame.append(controlMarker)
        frame.append(json)
        return frame
    }

    public static func decode(_ frame: Data) -> TerminalFrame? {
        guard let marker = frame.first else { return nil }
        let payload = Data(frame.dropFirst())
        switch marker {
        case dataMarker:
            return .data(payload)
        case controlMarker:
            guard !payload.isEmpty, let control = try? JSONDecoder().decode(TerminalControlFrame.self, from: payload) else {
                return nil
            }
            return .control(control)
        default:
            return nil
        }
    }

    public static func decodeControl(_ frame: Data) -> TerminalControlFrame? {
        if case .control(let control) = decode(frame) {
            return control
        }
        return nil
    }
}

/// Special keys exposed by the soft input bar.
public enum TerminalSpecialKey: String, CaseIterable, Identifiable, Sendable {
    case escape
    case tab
    case ctrlC
    case up
    case down
    case left
    case right

    public var id: String { rawValue }

    public var bytes: [UInt8] {
        switch self {
        case .escape: [0x1B]
        case .tab: [0x09]
        case .ctrlC: [0x03]
        case .up: [0x1B, 0x5B, 0x41]
        case .down: [0x1B, 0x5B, 0x42]
        case .right: [0x1B, 0x5B, 0x43]
        case .left: [0x1B, 0x5B, 0x44]
        }
    }

    public var data: Data { Data(bytes) }

    public var localizationKey: String {
        switch self {
        case .escape: "terminal.keyEsc"
        case .tab: "terminal.keyTab"
        case .ctrlC: "terminal.keyCtrlC"
        case .up: "terminal.keyUp"
        case .down: "terminal.keyDown"
        case .left: "terminal.keyLeft"
        case .right: "terminal.keyRight"
        }
    }
}

public enum TerminalWebSocketURL {
    /// Maps an HTTP(S) host base URL to the `ws(s)://.../api/v1/terminals/{id}/ws` upgrade URL.
    public static func build(baseURL: URL, sessionID: String) -> URL? {
        guard var comps = URLComponents(url: baseURL, resolvingAgainstBaseURL: false) else { return nil }
        switch comps.scheme?.lowercased() {
        case "https": comps.scheme = "wss"
        case "http": comps.scheme = "ws"
        default: return nil
        }
        let allowed = CharacterSet.urlPathAllowed.subtracting(CharacterSet(charactersIn: "/"))
        let escaped = sessionID.addingPercentEncoding(withAllowedCharacters: allowed) ?? sessionID
        let basePath = comps.percentEncodedPath.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        let prefix = basePath.isEmpty ? "" : "/" + basePath
        comps.percentEncodedPath = prefix + "/api/v1/terminals/\(escaped)/ws"
        comps.query = nil
        comps.fragment = nil
        return comps.url
    }
}

public enum TerminalConnectionState: Equatable, Sendable {
    case idle
    case connecting
    case connected
    case reconnecting
    case exited
    case failed
}

public enum TerminalSocketEvent: Equatable, Sendable {
    case connected
    case frame(TerminalFrame)
    case disconnected(String?)
}

// MARK: - ANSI stripping & native terminal buffer

public enum TerminalANSI {
    /// Removes CSI/OSC/DCS and two-byte ESC sequences while preserving printable text.
    public static func strip(_ input: String) -> String {
        let scalars = Array(input.unicodeScalars)
        var out = ""
        var i = 0
        while i < scalars.count {
            let value = scalars[i].value
            if value == 0x1B {
                i += 1
                guard i < scalars.count else { break }
                let next = scalars[i].value
                if next == 0x5B { // '['
                    i += 1
                    while i < scalars.count && !(0x40...0x7E).contains(scalars[i].value) { i += 1 }
                    if i < scalars.count { i += 1 }
                } else if next == 0x5D { // ']' OSC ... BEL or ST
                    i += 1
                    while i < scalars.count {
                        if scalars[i].value == 0x07 { i += 1; break }
                        if scalars[i].value == 0x1B, i + 1 < scalars.count, scalars[i + 1].value == 0x5C {
                            i += 2
                            break
                        }
                        i += 1
                    }
                } else if next == 0x28 || next == 0x29 || next == 0x2A || next == 0x2B {
                    i += 2 // charset designation consumes one more scalar
                } else if next == 0x50 || next == 0x5E || next == 0x5F || next == 0x58 {
                    i += 1
                    while i < scalars.count {
                        if scalars[i].value == 0x1B, i + 1 < scalars.count, scalars[i + 1].value == 0x5C {
                            i += 2
                            break
                        }
                        i += 1
                    }
                } else {
                    i += 1
                }
                continue
            }
            out.unicodeScalars.append(scalars[i])
            i += 1
        }
        return out
    }
}

/// Pure native terminal screen buffer fed by raw PTY output and replayed scrollback.
/// Handles UTF-8 chunk boundaries, CR/LF/backspace/tab, common CSI cursor/erase
/// sequences, SGR colors (ignored), and OSC title/other string sequences.
public struct TerminalBuffer: Equatable, Sendable {
    public static let defaultColumns = 100
    public static let defaultMaxLines = 2000
    public static let defaultMaxColumns = 600

    private enum EscapeState: Equatable, Sendable {
        case normal
        case escape
        case csi
        case osc
        case oscEscape
        case skipString
        case skipStringEscape
        case charset
    }

    private static let replacementScalar: Unicode.Scalar = "\u{FFFD}"

    private var lines: [[Character]] = [[]]
    private var row: Int = 0
    private var col: Int = 0
    private var escapeState: EscapeState = .normal
    private var csiBuffer: String = ""
    private var pendingUTF8: [UInt8] = []

    public private(set) var columns: Int
    public let maxLines: Int
    public let maxColumns: Int

    public init(
        columns: Int = TerminalBuffer.defaultColumns,
        maxLines: Int = TerminalBuffer.defaultMaxLines,
        maxColumns: Int = TerminalBuffer.defaultMaxColumns
    ) {
        self.columns = max(20, columns)
        self.maxLines = max(1, maxLines)
        self.maxColumns = max(20, maxColumns)
    }

    /// Rendered screen as plain text (ANSI stripped).
    public var text: String {
        lines.map { String($0) }.joined(separator: "\n")
    }

    public var isEmpty: Bool {
        lines.allSatisfy { $0.isEmpty }
    }

    public mutating func reset() {
        lines = [[]]
        row = 0
        col = 0
        escapeState = .normal
        csiBuffer = ""
        pendingUTF8.removeAll(keepingCapacity: true)
    }

    public mutating func resize(columns: Int) {
        self.columns = min(maxColumns, max(20, columns))
    }

    /// Feeds raw PTY bytes; incomplete multi-byte UTF-8 sequences are buffered
    /// until the next chunk arrives.
    public mutating func feed(_ data: Data) {
        guard !data.isEmpty else { return }
        pendingUTF8.append(contentsOf: data)
        var idx = 0
        let bytes = pendingUTF8
        while idx < bytes.count {
            let b = bytes[idx]
            if b < 0x80 {
                process(scalar: Unicode.Scalar(b))
                idx += 1
                continue
            }
            let needed: Int
            if b & 0xE0 == 0xC0 {
                needed = 2
            } else if b & 0xF0 == 0xE0 {
                needed = 3
            } else if b & 0xF8 == 0xF0 {
                needed = 4
            } else {
                process(scalar: Self.replacementScalar)
                idx += 1
                continue
            }
            if idx + needed > bytes.count {
                break
            }
            let slice = Array(bytes[idx..<(idx + needed)])
            if let str = String(bytes: slice, encoding: .utf8), str.unicodeScalars.count == 1,
               let scalar = str.unicodeScalars.first {
                process(scalar: scalar)
                idx += needed
            } else {
                process(scalar: Self.replacementScalar)
                idx += 1
            }
        }
        if idx > 0 {
            pendingUTF8.removeFirst(idx)
        }
        if pendingUTF8.count > 8 {
            // Malformed trailing bytes: emit a replacement and keep draining.
            process(scalar: Self.replacementScalar)
            pendingUTF8.removeFirst()
        }
    }

    public mutating func feed(_ text: String) {
        for scalar in text.unicodeScalars {
            process(scalar: scalar)
        }
    }

    private mutating func process(scalar: Unicode.Scalar) {
        switch escapeState {
        case .normal:
            break
        case .escape:
            switch scalar.value {
            case 0x5B: // [
                escapeState = .csi
                csiBuffer = ""
            case 0x5D: // ]
                escapeState = .osc
            case 0x28, 0x29, 0x2A, 0x2B:
                escapeState = .charset
            case 0x50, 0x5E, 0x5F, 0x58: // P ^ _ X
                escapeState = .skipString
            case 0x63: // c (RIS full reset)
                reset()
            case 0x44: // D index -> line feed without carriage return semantics
                escapeState = .normal
                newline()
                return
            case 0x45: // E next line
                escapeState = .normal
                newline()
                return
            case 0x4D: // M reverse index
                escapeState = .normal
                if row > 0 { row -= 1 }
                return
            default:
                escapeState = .normal
            }
            return
        case .csi:
            let value = scalar.value
            if value >= 0x40 && value <= 0x7E {
                executeCSI(final: scalar, params: csiBuffer)
                csiBuffer = ""
                escapeState = .normal
            } else if csiBuffer.count < 64 {
                csiBuffer.unicodeScalars.append(scalar)
            }
            return
        case .osc:
            if scalar.value == 0x07 {
                escapeState = .normal
            } else if scalar.value == 0x1B {
                escapeState = .oscEscape
            }
            return
        case .oscEscape:
            if scalar.value == 0x5C { // backslash -> ST
                escapeState = .normal
            } else if scalar.value != 0x1B {
                escapeState = .osc
            }
            return
        case .skipString:
            if scalar.value == 0x1B {
                escapeState = .skipStringEscape
            }
            return
        case .skipStringEscape:
            if scalar.value == 0x5C {
                escapeState = .normal
            } else if scalar.value != 0x1B {
                escapeState = .skipString
            }
            return
        case .charset:
            escapeState = .normal
            return
        }

        // Normal state
        switch scalar.value {
        case 0x1B:
            escapeState = .escape
        case 0x0D: // CR
            col = 0
        case 0x0A: // LF
            newline()
        case 0x08: // BS
            if col > 0 { col -= 1 }
        case 0x09: // TAB
            let nextStop = min(maxColumns, ((col / 8) + 1) * 8)
            ensureLine()
            while lines[row].count < nextStop {
                lines[row].append(" ")
            }
            col = nextStop
        case 0x07:
            break // BEL
        default:
            if scalar.value < 0x20 || scalar.value == 0x7F {
                return
            }
            put(Character(String(scalar)))
        }
    }

    private mutating func ensureLine() {
        if row < 0 { row = 0 }
        while lines.count <= row {
            lines.append([])
        }
    }

    private mutating func newline() {
        row += 1
        if row >= lines.count {
            lines.append([])
        }
        col = 0
        if lines.count > maxLines {
            let drop = lines.count - maxLines
            lines.removeFirst(drop)
            row = max(0, row - drop)
        }
    }

    private mutating func put(_ character: Character) {
        ensureLine()
        if col >= maxColumns {
            newline()
            ensureLine()
        }
        if col > lines[row].count {
            lines[row].append(contentsOf: Array(repeating: " ", count: col - lines[row].count))
        }
        if col == lines[row].count {
            lines[row].append(character)
        } else {
            lines[row][col] = character
        }
        col += 1
    }

    private mutating func executeCSI(final: Unicode.Scalar, params: String) {
        let raw = params.filter { $0.isNumber || $0 == ";" || $0 == "?" }
        let parts = raw.split(separator: ";", omittingEmptySubsequences: false).map { part -> Int? in
            let cleaned = part.filter(\.isNumber)
            return cleaned.isEmpty ? nil : Int(cleaned)
        }
        func param(_ index: Int, default fallback: Int) -> Int {
            guard index < parts.count, let value = parts[index] else { return fallback }
            return value
        }
        switch String(final) {
        case "m", "n", "h", "l", "r":
            return // SGR colors/modes and scroll region changes are not rendered
        case "H", "f":
            let targetRow = max(1, param(0, default: 1)) - 1
            let targetCol = max(1, param(1, default: 1)) - 1
            row = min(targetRow, max(0, maxLines - 1))
            col = min(targetCol, maxColumns - 1)
            ensureLine()
        case "A":
            row = max(0, row - max(1, param(0, default: 1)))
        case "B":
            row = min(maxLines - 1, row + max(1, param(0, default: 1)))
            ensureLine()
        case "C":
            col = min(maxColumns, col + max(1, param(0, default: 1)))
        case "D":
            col = max(0, col - max(1, param(0, default: 1)))
        case "G":
            col = min(maxColumns - 1, max(0, param(0, default: 1) - 1))
        case "d":
            row = min(maxLines - 1, max(0, param(0, default: 1) - 1))
            ensureLine()
        case "J":
            eraseDisplay(mode: param(0, default: 0))
        case "K":
            eraseLine(mode: param(0, default: 0))
        default:
            return
        }
    }

    private mutating func eraseDisplay(mode: Int) {
        ensureLine()
        switch mode {
        case 2, 3:
            lines = [[]]
            row = 0
            col = 0
        case 1:
            for r in 0..<row {
                lines[r] = []
            }
            let current = lines[row]
            let limit = min(col, current.count)
            lines[row] = Array(repeating: " ", count: limit) + Array(current.dropFirst(limit))
        default:
            let prefix = Array(lines[row].prefix(col))
            lines[row] = prefix
            if row + 1 < lines.count {
                lines.removeSubrange((row + 1)..<lines.count)
            }
        }
    }

    private mutating func eraseLine(mode: Int) {
        ensureLine()
        switch mode {
        case 1:
            let current = lines[row]
            let limit = min(col, current.count)
            lines[row] = Array(repeating: " ", count: limit) + Array(current.dropFirst(limit))
        case 2:
            lines[row] = []
        default:
            lines[row] = Array(lines[row].prefix(col))
        }
    }
}
