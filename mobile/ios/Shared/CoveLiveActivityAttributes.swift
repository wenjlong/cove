import ActivityKit
import Foundation

/// Shared ActivityKit payload rendered on the iOS Lock Screen and Dynamic Island.
/// Mirrors Cove's live workspace counts so future APNs push-to-update payloads
/// from `cove serve` can update this activity without changing the schema.
public struct CoveLiveActivityAttributes: ActivityAttributes, Equatable, Sendable {
    public struct ContentState: Codable, Hashable, Sendable {
        public var runningCount: Int
        public var pendingApprovalCount: Int
        public var headline: String
        public var activeRepo: String
        public var activeBranch: String
        public var activeProvider: String
        public var latencyMs: Int
        public var progress: Double
        public var activeThreadID: String?

        public init(
            runningCount: Int,
            pendingApprovalCount: Int,
            headline: String,
            activeRepo: String,
            activeBranch: String,
            activeProvider: String,
            latencyMs: Int,
            progress: Double,
            activeThreadID: String? = nil
        ) {
            self.runningCount = runningCount
            self.pendingApprovalCount = pendingApprovalCount
            self.headline = headline
            self.activeRepo = activeRepo
            self.activeBranch = activeBranch
            self.activeProvider = activeProvider
            self.latencyMs = latencyMs
            self.progress = progress
            self.activeThreadID = activeThreadID
        }

        public init(from decoder: any Decoder) throws {
            let container = try decoder.container(keyedBy: CodingKeys.self)
            self.runningCount = try container.decodeIfPresent(Int.self, forKey: .runningCount) ?? 0
            self.pendingApprovalCount = try container.decodeIfPresent(Int.self, forKey: .pendingApprovalCount) ?? 0
            self.headline = try container.decodeIfPresent(String.self, forKey: .headline) ?? ""
            self.activeRepo = try container.decodeIfPresent(String.self, forKey: .activeRepo) ?? ""
            self.activeBranch = try container.decodeIfPresent(String.self, forKey: .activeBranch) ?? ""
            self.activeProvider = try container.decodeIfPresent(String.self, forKey: .activeProvider) ?? ""
            self.latencyMs = try container.decodeIfPresent(Int.self, forKey: .latencyMs) ?? 0
            self.progress = try container.decodeIfPresent(Double.self, forKey: .progress) ?? 0.0
            self.activeThreadID = try container.decodeIfPresent(String.self, forKey: .activeThreadID)
        }

        public var deepLinkURL: URL? {
            if let threadID = activeThreadID?.trimmingCharacters(in: .whitespacesAndNewlines),
               !threadID.isEmpty {
                var components = URLComponents()
                components.scheme = "cove"
                components.host = "thread"
                components.path = "/\(threadID)"
                if let url = components.url {
                    return url
                }
            }
            return URL(string: "cove://tab/inbox")
        }
    }

    public var hostName: String
    public var tailscaleHost: String

    public init(hostName: String, tailscaleHost: String) {
        self.hostName = hostName
        self.tailscaleHost = tailscaleHost
    }
}
