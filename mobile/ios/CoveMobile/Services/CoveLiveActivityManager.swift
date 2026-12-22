import ActivityKit
import Foundation

public struct LiveActivitySnapshot: Equatable, Sendable {
    public let id: String
    public let attributes: CoveLiveActivityAttributes
    public let isAlive: Bool

    public init(id: String, attributes: CoveLiveActivityAttributes, isAlive: Bool) {
        self.id = id
        self.attributes = attributes
        self.isAlive = isAlive
    }
}

public protocol CoveLiveActivityDriver: Sendable {
    func areActivitiesEnabled() -> Bool
    func currentActivities() -> [LiveActivitySnapshot]
    func request(
        attributes: CoveLiveActivityAttributes,
        state: CoveLiveActivityAttributes.ContentState,
        useRemotePush: Bool,
        onPushToken: (@Sendable (String) -> Void)?
    ) throws -> String
    func update(id: String, state: CoveLiveActivityAttributes.ContentState) async
    func endAll() async
}

public struct ActivityKitLiveActivityDriver: CoveLiveActivityDriver {
    public init() {}

    public func areActivitiesEnabled() -> Bool {
        ActivityAuthorizationInfo().areActivitiesEnabled
    }

    public func currentActivities() -> [LiveActivitySnapshot] {
        Activity<CoveLiveActivityAttributes>.activities.map { activity in
            LiveActivitySnapshot(
                id: activity.id,
                attributes: activity.attributes,
                isAlive: activity.activityState == .active || activity.activityState == .stale
            )
        }
    }

    public func request(
        attributes: CoveLiveActivityAttributes,
        state: CoveLiveActivityAttributes.ContentState,
        useRemotePush: Bool,
        onPushToken: (@Sendable (String) -> Void)?
    ) throws -> String {
        // Request remote push-to-update token when the paired host advertises APNs
        // (`push_apns`); otherwise stay on local updates with zero push gateway (ADR-0003).
        let requested = try Activity.request(
            attributes: attributes,
            content: ActivityContent(state: state, staleDate: nil),
            pushType: useRemotePush ? .token : nil
        )
        let requestedID = requested.id
        if useRemotePush, let onPushToken {
            Task.detached {
                guard let activity = Activity<CoveLiveActivityAttributes>.activities.first(where: { $0.id == requestedID }) else {
                    return
                }
                for await tokenData in activity.pushTokenUpdates {
                    let hex = tokenData.map { String(format: "%02x", $0) }.joined()
                    onPushToken(hex)
                }
            }
        }
        return requestedID
    }

    // Performing ActivityKit async mutations inside a nonisolated Sendable driver avoids
    // sending non-Sendable Activity<T> references across MainActor boundaries under Swift 6.
    public func update(id: String, state: CoveLiveActivityAttributes.ContentState) async {
        guard let activity = Activity<CoveLiveActivityAttributes>.activities.first(where: {
            $0.id == id && ($0.activityState == .active || $0.activityState == .stale)
        }) else {
            return
        }
        await activity.update(ActivityContent(state: state, staleDate: nil))
    }

    public func endAll() async {
        for activity in Activity<CoveLiveActivityAttributes>.activities {
            await activity.end(nil, dismissalPolicy: .immediate)
        }
    }
}

/// Coordinates iOS Live Activities (Dynamic Island & Lock Screen) with CoveStore's live counts.
/// Gracefully no-ops in unit tests or when the user disables Live Activities in Settings.
@MainActor
public final class CoveLiveActivityManager {
    private let driver: any CoveLiveActivityDriver
    public var onPushTokenUpdated: ((String) -> Void)?
    private var currentActivityID: String?
    private var lastSyncedState: CoveLiveActivityAttributes.ContentState?
    private var pendingOperation: Task<Void, Never>?

    public init(driver: any CoveLiveActivityDriver = ActivityKitLiveActivityDriver()) {
        self.driver = driver
    }

    public func sync(
        enabled: Bool,
        host: HostProfile,
        runningCount: Int,
        pendingApprovalCount: Int,
        headline: String,
        activeRepo: String,
        activeBranch: String,
        activeProvider: String,
        activeThreadID: String? = nil,
        useRemotePush: Bool = false
    ) {
        if !enabled || (runningCount == 0 && pendingApprovalCount == 0) {
            endAll()
            return
        }

        let attributes = CoveLiveActivityAttributes(
            hostName: host.name,
            tailscaleHost: host.tailscaleHost
        )
        let state = CoveLiveActivityAttributes.ContentState(
            runningCount: runningCount,
            pendingApprovalCount: pendingApprovalCount,
            headline: headline,
            activeRepo: activeRepo,
            activeBranch: activeBranch,
            activeProvider: activeProvider,
            latencyMs: host.latencyMs,
            progress: pendingApprovalCount > 0 ? 0.65 : 0.45,
            activeThreadID: activeThreadID
        )

        enqueue { [weak self] in
            await self?.reconcile(attributes: attributes, state: state, useRemotePush: useRemotePush)
        }
    }

    public func endAll() {
        enqueue { [weak self] in
            guard let self else { return }
            self.currentActivityID = nil
            self.lastSyncedState = nil
            await self.driver.endAll()
        }
    }

    internal func waitForPendingOperations() async {
        await pendingOperation?.value
    }

    // Serialize ActivityKit mutations so an in-flight endAll() never races with a
    // subsequent request() or update(), and stale IDs after Lock Screen dismissal
    // are always detected against live activities before deciding to update vs. request.
    private func enqueue(_ operation: @escaping @MainActor () async -> Void) {
        let previous = pendingOperation
        pendingOperation = Task { @MainActor in
            await previous?.value
            await operation()
        }
    }

    private func reconcile(
        attributes: CoveLiveActivityAttributes,
        state: CoveLiveActivityAttributes.ContentState,
        useRemotePush: Bool
    ) async {
        guard driver.areActivitiesEnabled() else { return }

        let activities = driver.currentActivities()
        let matchingAlive = activities.first(where: {
            $0.isAlive && $0.id == currentActivityID && $0.attributes == attributes
        }) ?? activities.first(where: {
            $0.isAlive && $0.attributes == attributes
        })

        if let existing = matchingAlive {
            if currentActivityID == existing.id && lastSyncedState == state {
                return
            }
            currentActivityID = existing.id
            lastSyncedState = state
            await driver.update(id: existing.id, state: state)
            return
        }

        if activities.contains(where: \.isAlive) {
            await driver.endAll()
        }
        currentActivityID = nil
        lastSyncedState = nil

        do {
            let requestedID = try driver.request(
                attributes: attributes,
                state: state,
                useRemotePush: useRemotePush,
                onPushToken: { [weak self] token in
                    Task { @MainActor in
                        self?.onPushTokenUpdated?(token)
                    }
                }
            )
            currentActivityID = requestedID
            lastSyncedState = state
        } catch {
            // Activity.request fails in headless tests or when called from background;
            // leaving currentActivityID nil ensures the next foreground sync retries.
        }
    }
}
