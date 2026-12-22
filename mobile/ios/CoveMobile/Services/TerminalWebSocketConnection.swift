import Foundation

/// Native `URLSessionWebSocketTask` transport for the remote PTY binary frame protocol.
/// Decodes incoming `0x00` data / `0x01` control frames and delivers them on the main actor.
@MainActor
public final class TerminalWebSocketConnection {
    public typealias EventHandler = @MainActor (TerminalSocketEvent) -> Void

    private let session: URLSession
    private let task: URLSessionWebSocketTask
    private let onEvent: EventHandler
    private var receiveTask: Task<Void, Never>?
    private var isClosed = false

    public init(request: URLRequest, session: URLSession? = nil, onEvent: @escaping EventHandler) {
        let resolvedSession: URLSession
        if let session {
            resolvedSession = session
        } else {
            let config = URLSessionConfiguration.ephemeral
            config.timeoutIntervalForRequest = 86_400
            config.timeoutIntervalForResource = 86_400
            config.waitsForConnectivity = false
            resolvedSession = URLSession(configuration: config)
        }
        let wsTask = resolvedSession.webSocketTask(with: request)
        wsTask.maximumMessageSize = 1024 * 1024
        self.session = resolvedSession
        self.task = wsTask
        self.onEvent = onEvent
    }

    public func connect() {
        guard !isClosed else { return }
        task.resume()
        onEvent(.connected)
        receiveTask = Task { @MainActor [weak self] in
            while !Task.isCancelled {
                guard let self, !self.isClosed else { return }
                do {
                    let message = try await self.task.receive()
                    if self.isClosed { return }
                    switch message {
                    case .data(let data):
                        if let decoded = TerminalFrameCodec.decode(data) {
                            self.onEvent(.frame(decoded))
                        }
                    case .string(let text):
                        let data = Data(text.utf8)
                        if let decoded = TerminalFrameCodec.decode(data) {
                            self.onEvent(.frame(decoded))
                        } else {
                            self.onEvent(.frame(.data(data)))
                        }
                    @unknown default:
                        break
                    }
                } catch {
                    if self.isClosed || Task.isCancelled { return }
                    self.onEvent(.disconnected(error.localizedDescription))
                    return
                }
            }
        }
    }

    public func send(_ data: Data) async throws {
        guard !isClosed else { throw URLError(.cancelled) }
        try await task.send(.data(data))
    }

    /// Sends raw user input wrapped in a `0x00` data frame.
    public func sendDataPayload(_ payload: Data) async throws {
        try await send(TerminalFrameCodec.encodeData(payload))
    }

    /// Sends a JSON control frame wrapped in a `0x01` control marker.
    public func sendControl(_ control: TerminalControlFrame) async throws {
        try await send(TerminalFrameCodec.encodeControl(control))
    }

    public func close() {
        guard !isClosed else { return }
        isClosed = true
        receiveTask?.cancel()
        receiveTask = nil
        task.cancel(with: .normalClosure, reason: nil)
        session.invalidateAndCancel()
    }
}
