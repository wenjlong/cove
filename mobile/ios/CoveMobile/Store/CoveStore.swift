import Foundation
import SwiftUI
import UIKit

@MainActor
public protocol CoveBackgroundTaskManaging: AnyObject {
    func begin(name: String, expirationHandler: @escaping @MainActor () -> Void) -> UIBackgroundTaskIdentifier
    func end(_ identifier: UIBackgroundTaskIdentifier)
}

@MainActor
public final class LiveBackgroundTaskManager: CoveBackgroundTaskManaging {
    public init() {}

    public func begin(name: String, expirationHandler: @escaping @MainActor () -> Void) -> UIBackgroundTaskIdentifier {
        UIApplication.shared.beginBackgroundTask(withName: name, expirationHandler: expirationHandler)
    }

    public func end(_ identifier: UIBackgroundTaskIdentifier) {
        UIApplication.shared.endBackgroundTask(identifier)
    }
}

public enum RootTab: Int, CaseIterable, Identifiable, Sendable {
    case inbox = 0
    case bots = 1
    case projects = 2
    case host = 3

    public var id: Int { rawValue }

    public var title: String {
        localizedTitle(.current)
    }

    public func localizedTitle(_ l10n: CoveL10n) -> String {
        switch self {
        case .inbox: l10n.t("tab.inbox")
        case .bots: l10n.t("tab.bots")
        case .projects: l10n.t("tab.projects")
        case .host: l10n.t("tab.host")
        }
    }

    public var iconName: String {
        switch self {
        case .inbox: "tray"
        case .bots: "cpu"
        case .projects: "folder"
        case .host: "desktopcomputer"
        }
    }
}

/// Single source of truth for Cove Mobile's UI state, synced directly with `cove serve`.
@MainActor
@Observable
public final class CoveStore {
    var client: (any CoveBackendClient)?
    let imageCache = ChatImageCache()

    func fetchMessageImage(threadID: String, messageID: String, image: ChatImage) async throws -> Data? {
        try await (client as? LiveCoveServeClient)?.fetchMessageImage(threadID: threadID, messageID: messageID, image: image)
    }

    func cachedMessageImage(threadID: String, messageID: String, image: ChatImage) -> UIImage? {
        let key = ChatImageCache.cacheKey(threadID: threadID, messageID: messageID, image: image)
        return imageCache.cachedImage(forKey: key)
    }

    func loadMessageImage(threadID: String, messageID: String, image: ChatImage) async -> UIImage? {
        guard let live = client as? LiveCoveServeClient else { return nil }
        let key = ChatImageCache.cacheKey(threadID: threadID, messageID: messageID, image: image)
        return await imageCache.loadImage(forKey: key) {
            try await live.fetchMessageImage(threadID: threadID, messageID: messageID, image: image)
        }
    }

    func downloadMessageFile(threadID: String, messageID: String, file: ChatFile) async throws -> URL {
        guard let live = client as? LiveCoveServeClient else {
            throw CoveRemoteError.httpError(404, "File unavailable")
        }
        return try await live.downloadMessageFile(threadID: threadID, messageID: messageID, file: file)
    }

    var liveClient: LiveCoveServeClient?
    private let defaults: UserDefaults
    let authenticator: any CoveBiometricAuthenticator
    private let backgroundTasks: any CoveBackgroundTaskManaging
    private var backgroundSyncTaskID: UIBackgroundTaskIdentifier = .invalid
    public let notifications: CoveNotificationManager
    public let liveActivities: CoveLiveActivityManager

    // Multi-host vault
    let hostVault: any CoveHostVaultStoring
    private let hostClientFactory: ((PairedHostCredentials) throws -> LiveCoveServeClient)?
    public private(set) var savedHosts: [SavedHost] = []
    public private(set) var activeHostID: String? = nil

    // Connection state
    public var isLiveMode: Bool = false
    public var isSyncing: Bool = false
    public var isPairingInProgress: Bool = false
    public var pairingErrorMessage: String? = nil
    public private(set) var requiresRePair: Bool = false
    private var hasLoadedSnapshotOnce: Bool = false

    // Navigation
    public var activeTab: RootTab = .inbox
    public var navigationPath: [String] = []
    public var detailTab: DetailTab = .chat
    public var inboxFilter: InboxFilter = .all
    public var pendingDeepLink: URL? = nil

    // Workspace state (populated strictly from the connected host)
    public var host: HostProfile? = nil
    public var repos: [HostRepo] = []
    public var agents: [HostAgent] = []
    public var threads: [AgentThread] = []
    public var approvals: [ApprovalGate] = []
    public var pairedDevices: [PairedDeviceInfo] = []
    public var hostQuota: [HostQuotaEntry] = []
    public var hostQuotaLoading: Bool = false
    public var hostQuotaError: String? = nil
    public var hostQuotaSupported: Bool = true

    // Bots state (populated from `/api/v1/bots/snapshot` + `/api/v1/bots/events`)
    public var bots: [BotModel] = []
    public var botGroups: [BotGroup] = []
    public var botGoals: [String: BotGoalBoard] = [:]
    public var botModes: [String: [BotPermissionOption]] = [:]
    public var botConnectorStatus: [String: String] = [:]
    public var botActiveRuns: [String] = []
    public var botRepos: [String] = []
    public var botsSupported: Bool = true
    public var isBotsSyncing: Bool = false
    public var botsFilter: BotsFilter = .all
    public var activeBotRoute: BotRoute? = nil
    public var activeWorkerRoute: BotRoute? = nil
    public var workerDiffsByID: [String: [DiffFile]] = [:]
    public var loadingWorkerDiffIDs: Set<String> = []
    public var botsSSETask: Task<Void, Never>?
    var botsSSESyncTask: Task<Void, Never>?
    var pendingBotsSSERefresh: Bool = false
    var lastBotsEventSeq: UInt64 = 0
    var knownPendingBotItemIDs: Set<String> = []
    var hasLoadedBotsSnapshotOnce: Bool = false

    /// PR/Commit/Create-PR actions are only offered on a live host that supports PR APIs.
    public var supportsPRGitActions: Bool {
        isLiveMode && host?.supportsPR != false
    }

    public var isConnectedOverPlainHTTP: Bool {
        guard let live = liveClient else {
            guard let addr = host?.tailscaleHost else { return false }
            return CoveTransportPolicy.isInsecureHTTP(rawHost: addr)
        }
        return CoveTransportPolicy.isInsecureHTTP(live.baseURL)
    }

    // Sheets & Overlays
    public var showQuickCreateSheet: Bool = false
    public var showCreateBotSheet: Bool = false
    public var showCreateGroupSheet: Bool = false

    // Composer & Diff state (drafts are isolated per session in memory)
    private var composerTextByThread: [String: String] = [:]
    private var composerChipsByThread: [String: [ComposerChip]] = [:]
    var botChatDrafts: [BotLaneKey: String] = [:]
    var botGroupDrafts: [String: String] = [:]
    var botWorkerDrafts: [BotLaneKey: String] = [:]
    public var composerText: String {
        get { composerTextByThread[navigationPath.last ?? ""] ?? "" }
        set { setComposerText(newValue, for: navigationPath.last ?? "") }
    }
    public var composerChips: [ComposerChip] {
        get { composerChipsByThread[navigationPath.last ?? ""] ?? [] }
        set {
            let key = navigationPath.last ?? ""
            if newValue.isEmpty {
                composerChipsByThread.removeValue(forKey: key)
            } else {
                composerChipsByThread[key] = newValue
            }
        }
    }
    private(set) var sendingAttachmentThreadIDs: Set<String> = []
    public var permissionMode: PermissionMode {
        didSet { defaults.set(permissionMode.rawValue, forKey: Self.permissionModeDefaultsKey) }
    }
    public var diffWrapLines: Bool = true
    public var selectedDiffFileIDByThread: [String: String] = [:]
    public var threadPRsByID: [String: PRDetails] = [:]
    public var loadingPRThreadIDs: Set<String> = []
    public var prErrorByThreadID: [String: String] = [:]
    public var rerunningPRRunIDs: Set<String> = []

    // Bot attachment chips and in-flight upload lanes (isolated per chat/group/worker)
    var botAttachmentChips: [BotAttachmentLane: [ComposerChip]] = [:]
    var botSendingAttachmentLanes: Set<BotAttachmentLane> = []

    // Remote PTY terminals (`/api/v1/terminals`)
    public internal(set) var terminals: [RemoteTerminalInfo] = []
    public internal(set) var activeTerminalID: String? = nil
    public var terminalBuffer = TerminalBuffer()
    public internal(set) var terminalControl = TerminalControlFrame(type: "hello")
    public internal(set) var terminalConnectionState: TerminalConnectionState = .idle
    public internal(set) var terminalError: String? = nil
    public internal(set) var terminalRequiredScope: String? = nil
    public internal(set) var isLoadingTerminals: Bool = false
    var terminalDesiredCols: Int = 100
    var terminalDesiredRows: Int = 28
    var terminalConnection: TerminalWebSocketConnection? = nil

    // Sheets & Overlays
    public var showNewTaskSheet: Bool = false
    public var showQRPairingSheet: Bool = false
    public var toast: ToastBanner? = nil

    // Settings (persisted in UserDefaults)
    public var themeMode: AppThemeMode {
        didSet { defaults.set(themeMode.rawValue, forKey: Self.themeModeDefaultsKey) }
    }
    public var language: AppLanguage {
        didSet {
            defaults.set(language.rawValue, forKey: CoveL10n.languageDefaultsKey)
            notifications.configureCategories(
                approveTitle: l10n.t("approval.allow"),
                denyTitle: l10n.t("approval.deny")
            )
        }
    }
    public var notifyApprovals: Bool {
        didSet { defaults.set(notifyApprovals, forKey: Self.notifyApprovalsDefaultsKey) }
    }
    public var enableLiveActivities: Bool {
        didSet { defaults.set(enableLiveActivities, forKey: Self.liveActivitiesDefaultsKey) }
    }
    public var requireFaceIDForApprovals: Bool {
        didSet { defaults.set(requireFaceIDForApprovals, forKey: Self.requireFaceIDDefaultsKey) }
    }

    private static let themeModeDefaultsKey = "cove.mobile.themeMode"
    private static let notifyApprovalsDefaultsKey = "cove.mobile.notifyApprovals"
    private static let liveActivitiesDefaultsKey = "cove.mobile.liveActivities"
    private static let requireFaceIDDefaultsKey = "cove.mobile.requireFaceID"
    private var threadPermissionOverrides: [String: String] = [:]
    private var taskPermissions: [String: String]
    private static let taskPermissionsKey = "cove.mobile.taskPermissions"
    private static let permissionModeDefaultsKey = "cove.mobile.permissionMode"

    public var l10n: CoveL10n {
        CoveL10n(language: language)
    }

    private var toastDismissTask: Task<Void, Never>?
    private var sseTask: Task<Void, Never>?
    internal var sseSyncTask: Task<Void, Never>?
    private var pendingSSENeedsThread = false
    private var pendingSSENeedsSnapshot = false
    private var pendingSSENeedsDiffs = false
    private var pendingSSEAckThreadIDs: Set<String> = []
    internal var pendingSSEApprovalRequested = false
    internal var pendingSSEFinishedThreadIDs: Set<String> = []
    private var lastEventSeq: UInt64 = 0
    internal var notifiedApprovalIDs: Set<String> = []

    public init(
        client: (any CoveBackendClient)? = nil,
        notifications: CoveNotificationManager = CoveNotificationManager(),
        liveActivities: CoveLiveActivityManager = CoveLiveActivityManager(),
        authenticator: any CoveBiometricAuthenticator = LiveBiometricAuthenticator(),
        defaults: UserDefaults = .standard,
        backgroundTasks: any CoveBackgroundTaskManaging = LiveBackgroundTaskManager(),
        hostVault: (any CoveHostVaultStoring)? = nil,
        hostClientFactory: ((PairedHostCredentials) throws -> LiveCoveServeClient)? = nil
    ) {
        let vault = hostVault ?? CoveKeychainHostVault.shared
        self.client = client
        self.notifications = notifications
        self.liveActivities = liveActivities
        self.authenticator = authenticator
        self.defaults = defaults
        self.backgroundTasks = backgroundTasks
        self.hostVault = vault
        self.hostClientFactory = hostClientFactory
        self.taskPermissions = defaults.dictionary(forKey: Self.taskPermissionsKey) as? [String: String] ?? [:]

        if let savedLang = defaults.string(forKey: CoveL10n.languageDefaultsKey),
           let parsed = AppLanguage(rawValue: savedLang) {
            self.language = parsed
        } else {
            self.language = .system
        }
        if let savedTheme = defaults.string(forKey: Self.themeModeDefaultsKey),
           let parsed = AppThemeMode(rawValue: savedTheme) {
            self.themeMode = parsed
        } else {
            self.themeMode = .system
        }
        if let savedPerm = defaults.string(forKey: Self.permissionModeDefaultsKey),
           let parsed = PermissionMode(rawValue: savedPerm) {
            self.permissionMode = parsed
        } else {
            self.permissionMode = .host
        }
        self.notifyApprovals = defaults.object(forKey: Self.notifyApprovalsDefaultsKey) as? Bool ?? true
        self.enableLiveActivities = defaults.object(forKey: Self.liveActivitiesDefaultsKey) as? Bool ?? true
        self.requireFaceIDForApprovals = defaults.object(forKey: Self.requireFaceIDDefaultsKey) as? Bool ?? true

        if client != nil {
            self.isLiveMode = true
        }

        self.notifications.onApprovalAction = { [weak self] approvalID, decision in
            self?.resolveApproval(id: approvalID, decision: decision)
        }
        self.notifications.onOpenThread = { [weak self] threadID in
            self?.openThread(id: threadID)
        }
        self.notifications.onDeviceTokenRegistered = { [weak self] token in
            Task { [weak self] in
                guard let live = self?.liveClient else { return }
                try? await live.registerPushTokens(apnsToken: token, liveActivityToken: nil)
            }
        }
        self.liveActivities.onPushTokenUpdated = { [weak self] token in
            Task { [weak self] in
                guard let live = self?.liveClient else { return }
                try? await live.registerPushTokens(apnsToken: nil, liveActivityToken: token)
            }
        }
        syncSavedHostsFromVault()
    }

    public func bootstrap() async {
        notifications.configureCategories(
            approveTitle: l10n.t("approval.allow"),
            denyTitle: l10n.t("approval.deny")
        )
        syncSavedHostsFromVault()
        if client == nil,
           let saved = hostVault.loadActiveHost(),
           let live = try? makeLiveClient(saved) {
            attachLiveClient(live)
        }
        if client != nil {
            await refreshSnapshot(silent: true, forceDiffs: false)
            await refreshBotsSnapshot(silent: true)
            await refreshDevices()
            consumePendingDeepLink()
        }
    }

    func syncSavedHostsFromVault() {
        savedHosts = hostVault.loadHosts()
        activeHostID = hostVault.activeHostID()
    }

    private func makeLiveClient(_ credentials: PairedHostCredentials) throws -> LiveCoveServeClient {
        if let hostClientFactory {
            return try hostClientFactory(credentials)
        }
        return try LiveCoveServeClient(credentials: credentials)
    }

    public func refreshSnapshot(silent: Bool = false, forceDiffs: Bool = false) async {
        guard let activeClient = client else { return }
        isSyncing = true
        defer { isSyncing = false }

        do {
            let snap = try await activeClient.fetchSnapshot(refreshDiffs: forceDiffs)
            var updatedHost = snap.host
            var history = host?.latencyHistory ?? []
            if history.count >= 10 { history.removeFirst() }
            history.append(Double(updatedHost.latencyMs))
            updatedHost.latencyHistory = history
            // When connected via LiveCoveServeClient, only the live SSE loop owns
            // `sseConnected`; REST snapshot refreshes must not mask a broken stream.
            if liveClient != nil {
                updatedHost.sseConnected = host?.sseConnected ?? false
            }
            host = updatedHost
            repos = snap.repos
            agents = snap.agents

            // Preserve already-fetched full message transcripts and diff lines while
            // always taking live metadata (status, added/deleted, snippet, timeLabel, prNumber).
            let existingByID = Dictionary(uniqueKeysWithValues: threads.map { ($0.id, $0) })
            threads = snap.threads.map { incoming in
                var merged = incoming
                if let prev = existingByID[incoming.id] {
                    if merged.messages.isEmpty { merged.messages = prev.messages }
                    if merged.queuedMessages == nil { merged.queuedMessages = prev.queuedMessages }
                    if merged.diffs.allSatisfy({ $0.lines.isEmpty }) && !prev.diffs.isEmpty {
                        merged.diffs = prev.diffs
                    }
                }
                return merged
            }
            approvals = snap.approvals
            requiresRePair = false
            hasLoadedSnapshotOnce = true

            syncLiveActivity()
            if host?.supportsAPNS == true {
                notifications.registerForRemoteNotificationsIfSupported(hostSupportsAPNS: true)
            }
            consumePendingDeepLink()
            if !silent {
                CoveHaptics.notify(.success)
                showToast(title: l10n.t("toast.syncedTitle"), subtitle: "\(updatedHost.name) · \(updatedHost.latencyMs)ms")
            }
        } catch CoveRemoteError.unauthorized {
            handleSSEUnauthorized()
        } catch {
            host?.isOnline = false
            host?.sseConnected = false
            if !silent {
                showToast(title: l10n.t("toast.connectFailTitle"), subtitle: l10n.t("toast.connectFailDesc"))
            }
        }
    }

    private func attachLiveClient(_ live: LiveCoveServeClient) {
        imageCache.setHostScope(live.credentials.baseURL)
        liveClient = live
        client = live
        isLiveMode = true
        requiresRePair = false
        botsSupported = true
        startSSELoop(live)
        startBotsSSELoop(live)
    }

    internal func handleSSEUnauthorized() {
        sseTask?.cancel()
        sseTask = nil
        botsSSETask?.cancel()
        botsSSETask = nil
        requiresRePair = true
        host?.isOnline = false
        host?.sseConnected = false
        showToast(title: l10n.t("toast.authExpiredTitle"), subtitle: l10n.t("toast.authExpiredDesc"))
    }

    public var connectionState: HostConnectionState {
        guard isLiveMode, let host else { return .disconnected }
        if !host.isOnline { return .offline }
        return host.sseConnected ? .live : .reconnecting
    }

    public func reconnectNow() async {
        if let live = liveClient {
            startSSELoop(live)
            startBotsSSELoop(live)
        }
        await refreshSnapshot(silent: false)
        await refreshBotsSnapshot(silent: true)
        if let openID = navigationPath.last {
            await loadThreadDetailIfLive(id: openID)
        }
    }

    private func startSSELoop(_ live: LiveCoveServeClient) {
        sseTask?.cancel()
        sseTask = Task { [weak self] in
            var backoffMs: UInt64 = 500
            while !Task.isCancelled {
                guard let self else { return }
                let since = self.lastEventSeq
                do {
                    let stream = live.streamEvents(since: since) { [weak self] in
                        Task { @MainActor [weak self] in
                            guard let self else { return }
                            self.host?.sseConnected = true
                            self.host?.isOnline = true
                        }
                    }
                    for try await frame in stream {
                        if Task.isCancelled { break }
                        backoffMs = 500
                        self.host?.sseConnected = true
                        self.host?.isOnline = true
                        if frame.seq > self.lastEventSeq {
                            self.lastEventSeq = frame.seq
                        }
                        await self.handleSSEFrame(frame)
                    }
                    self.host?.sseConnected = false
                } catch CoveRemoteError.unauthorized {
                    self.handleSSEUnauthorized()
                    return
                } catch {
                    self.host?.sseConnected = false
                }
                if Task.isCancelled { return }
                try? await Task.sleep(for: .milliseconds(backoffMs))
                backoffMs = min(backoffMs * 2, 5000)
            }
        }
    }

    public func handleSceneBecameActive() async {
        endBackgroundSyncTask()
        guard isLiveMode else { return }
        await refreshSnapshot(silent: true)
        await refreshBotsSnapshot(silent: true)
        if let openID = navigationPath.last {
            // Returning to an already-open thread clears background-generated unread markers.
            await loadThreadDetailIfLive(id: openID, opened: true)
        }
    }

    /// Requests a short (~30s) iOS background execution grace window when leaving the app
    /// while agents are active so the live SSE stream can keep updating the Live Activity
    /// without requiring an APNs push gateway.
    public func handleSceneDidEnterBackground() {
        guard isLiveMode, enableLiveActivities, (runningThreadCount > 0 || !pendingApprovals.isEmpty) else {
            endBackgroundSyncTask()
            return
        }
        beginBackgroundSyncTask()
        syncLiveActivity()
    }

    private func beginBackgroundSyncTask() {
        endBackgroundSyncTask()
        let taskID = backgroundTasks.begin(name: "dev.cove.live-activity-sync") { [weak self] in
            self?.endBackgroundSyncTask()
        }
        backgroundSyncTaskID = taskID
    }

    private func endBackgroundSyncTask() {
        let id = backgroundSyncTaskID
        guard id != .invalid else { return }
        backgroundSyncTaskID = .invalid
        backgroundTasks.end(id)
    }

    internal func handleSSEFrame(_ frame: CoveSSEFrame) async {
        // Coalesce rapid streaming frames onto a single non-blocking sync worker
        // so the SSE stream never stalls and every trailing delta or completion
        // event is guaranteed to trigger a follow-up fetch.
        pendingSSENeedsThread = true
        let isLightDelta = frame.event == "message.delta"
        if !isLightDelta || navigationPath.isEmpty {
            pendingSSENeedsSnapshot = true
        }
        if frame.event == "diff.updated" || frame.event == "thread.finished" || frame.event == "resync_required" {
            pendingSSENeedsDiffs = true
        }
        if frame.event == "thread.finished", let tid = extractSSEThreadID(from: frame.data) {
            pendingSSEFinishedThreadIDs.insert(tid)
        }
        if frame.event == "approval.requested" {
            pendingSSEApprovalRequested = true
        }
        if frame.event == "thread.finished" || frame.event == "approval.requested" || frame.event == "question.updated",
           let eventTID = extractSSEThreadID(from: frame.data),
           navigationPath.last == eventTID,
           UIApplication.shared.applicationState == .active {
            // Track foreground completion/input events explicitly so a coalesced
            // refreshSnapshot updating thread.status first cannot suppress unread clearing.
            pendingSSEAckThreadIDs.insert(eventTID)
        }

        if sseSyncTask != nil {
            return
        }
        sseSyncTask = Task { [weak self] in
            guard let self else { return }
            defer { self.sseSyncTask = nil }
            repeat {
                let needThread = self.pendingSSENeedsThread
                let needSnap = self.pendingSSENeedsSnapshot
                let needDiffs = self.pendingSSENeedsDiffs
                let approvalRequested = self.pendingSSEApprovalRequested
                let finishedThreadIDs = self.pendingSSEFinishedThreadIDs
                self.pendingSSENeedsThread = false
                self.pendingSSENeedsSnapshot = false
                self.pendingSSENeedsDiffs = false
                self.pendingSSEApprovalRequested = false
                self.pendingSSEFinishedThreadIDs.removeAll()

                if needThread, let openID = self.navigationPath.last {
                    let ack = self.pendingSSEAckThreadIDs.remove(openID) != nil
                    if needDiffs {
                        await self.loadThreadDetailIfLive(id: openID, opened: ack)
                    } else {
                        await self.loadThreadMessagesOnlyIfLive(id: openID, opened: ack)
                    }
                }
                if needSnap {
                    await self.refreshSnapshot(silent: true)
                }
                if self.notifyApprovals {
                    if approvalRequested {
                        for gate in self.pendingApprovals where !self.notifiedApprovalIDs.contains(gate.id) {
                            self.notifiedApprovalIDs.insert(gate.id)
                            self.notifications.schedulePreviewApprovalNotification(gate: gate, delay: 0.2)
                        }
                    }
                    for tid in finishedThreadIDs where self.navigationPath.last != tid {
                        if let th = self.thread(id: tid) {
                            self.notifications.scheduleThreadNotification(
                                id: "cove-done-\(tid)-\(self.lastEventSeq)",
                                threadID: tid,
                                title: self.l10n.tf("notif.finishedTitle", ["title": th.title]),
                                subtitle: "\(th.repoName) · \(th.branch)",
                                body: th.snippet.isEmpty ? self.l10n.t("notif.finishedBody") : th.snippet,
                                delay: 0.2
                            )
                        }
                    }
                }
                // Short coalesce window if another delta arrived while fetching.
                let hasMorePending = self.pendingSSENeedsThread
                    || self.pendingSSENeedsSnapshot
                    || self.pendingSSENeedsDiffs
                    || self.pendingSSEApprovalRequested
                    || !self.pendingSSEFinishedThreadIDs.isEmpty
                if hasMorePending {
                    try? await Task.sleep(for: .milliseconds(50))
                }
            } while !Task.isCancelled && (
                self.pendingSSENeedsThread
                || self.pendingSSENeedsSnapshot
                || self.pendingSSENeedsDiffs
                || self.pendingSSEApprovalRequested
                || !self.pendingSSEFinishedThreadIDs.isEmpty
            )
        }
    }

    private func extractSSEThreadID(from data: Data) -> String? {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return nil
        }
        return (obj["thread_id"] as? String) ?? (obj["id"] as? String)
    }

    private func loadThreadMessagesOnlyIfLive(id: String, opened: Bool = false) async {
        guard let live = liveClient else { return }
        if let full = try? await live.fetchThread(id: id),
           let idx = threads.firstIndex(where: { $0.id == id }) {
            var updated = full
            if updated.diffs.allSatisfy({ $0.lines.isEmpty }) && !threads[idx].diffs.isEmpty {
                updated.diffs = threads[idx].diffs
            }
            await applyThreadDetail(updated, at: idx, opened: opened)
        }
    }

    public func loadThreadDetailIfLive(id: String, opened: Bool = false) async {
        guard let live = liveClient else { return }
        if let full = try? await live.fetchThread(id: id) {
            var updated = full
            if let diffs = try? await live.fetchThreadDiffs(id: id) {
                updated.diffs = diffs
                updated.added = diffs.reduce(0) { $0 + $1.added }
                updated.deleted = diffs.reduce(0) { $0 + $1.deleted }
            }
            if let currentIndex = threads.firstIndex(where: { $0.id == id }) {
                await applyThreadDetail(updated, at: currentIndex, opened: opened)
            }
        }
    }

    internal func applyThreadDetail(_ updated: AgentThread, at index: Int, opened: Bool = false) async {
        let justFinished = threads[index].status != .ready && updated.status == .ready
        threads[index] = updated
        // Keep Live Activity in sync during streaming message.delta detail fetches
        // (which skip full snapshot refreshes when viewing an open thread).
        syncLiveActivity()
        if (opened || justFinished), updated.unread == true,
           navigationPath.last == updated.id, UIApplication.shared.applicationState == .active {
            await setThreadUnread(id: updated.id, unread: false)
        }
    }

    // MARK: - Host Directory & Repo Registration

    public func listDirectory(path: String = "") async throws -> HostDirListing {
        guard let activeClient = client else {
            throw CoveRemoteError.notConnected
        }
        return try await activeClient.listDirectory(path: path)
    }

    public func registerRepo(path: String) async throws -> HostRepo {
        guard let activeClient = client else {
            throw CoveRemoteError.notConnected
        }
        let repo = try await activeClient.registerRepo(path: path)
        if !repos.contains(where: { $0.path == repo.path }) {
            repos.append(repo)
        }
        return repo
    }

    // MARK: - Derived Selectors

    /// Enabled desktop agents synced from `preferences.json`, falling back to full catalog.
    public var enabledAgents: [HostAgent] {
        let enabled = agents.filter(\.enabled)
        if !enabled.isEmpty { return enabled }
        if !agents.isEmpty { return agents }
        return AgentProvider.allCases.map { prov in
            HostAgent(
                id: prov.rawValue,
                provider: prov,
                name: prov.displayName,
                label: prov.displayName,
                enabled: true,
                installed: false,
                defaultModel: prov.defaultModel
            )
        }
    }

    public func models(for provider: AgentProvider) -> [HostModelOption] {
        if let match = agents.first(where: { $0.provider == provider }), !match.models.isEmpty {
            return match.models
        }
        return [HostModelOption(id: "", label: "Default (CLI)")]
    }

    public var pendingApprovals: [ApprovalGate] {
        approvals.filter(\.isPending)
    }

    public var runningThreadCount: Int {
        threads.filter { $0.status == .running || $0.status == .waiting }.count
    }

    public var readyThreadCount: Int {
        threads.filter { $0.status == .ready }.count
    }

    public var filteredActiveThreads: [AgentThread] {
        guard inboxFilter != .ready else { return [] }
        return threads.filter { $0.status == .waiting || $0.status == .running }
    }

    public var filteredReadyThreads: [AgentThread] {
        guard inboxFilter != .active else { return [] }
        return threads.filter { $0.status == .ready }
    }

    public func thread(id: String) -> AgentThread? {
        threads.first { $0.id == id }
    }

    public func approvals(for threadID: String) -> [ApprovalGate] {
        approvals.filter { $0.threadID == threadID }
    }

    public func selectedDiffFile(for thread: AgentThread) -> DiffFile? {
        if let saved = selectedDiffFileIDByThread[thread.id],
           let match = thread.diffs.first(where: { $0.id == saved }) {
            return match
        }
        return thread.diffs.first
    }

    // MARK: - Navigation & Deep Linking

    public func setThreadUnread(id: String, unread: Bool) async {
        let previous = threads.first(where: { $0.id == id })?.unread
        await setThreadUnread(id: id, unread: unread, rollbackTo: previous)
    }

    private func setThreadUnread(id: String, unread: Bool, rollbackTo previous: Bool?) async {
        guard let live = liveClient else { return }
        if let idx = threads.firstIndex(where: { $0.id == id }) {
            threads[idx].unread = unread
        }
        do {
            try await live.setThreadUnread(threadID: id, unread: unread)
        } catch {
            if let idx = threads.firstIndex(where: { $0.id == id }) {
                threads[idx].unread = previous
            }
            showToast(title: l10n.t("inbox.readStateFailed"), subtitle: error.localizedDescription)
        }
    }

    public func openThread(id: String, tab: DetailTab = .chat) {
        detailTab = tab
        if navigationPath.last != id {
            navigationPath = [id]
        }
        if isLiveMode {
            let wasUnread = thread(id: id)?.unread == true
            if wasUnread, let idx = threads.firstIndex(where: { $0.id == id }) {
                threads[idx].unread = false
            }
            Task {
                // Clear unread before fetching detail so quickly peeking and backing out
                // still marks the thread read and the subsequent fetch sees unread=false.
                if wasUnread {
                    await setThreadUnread(id: id, unread: false, rollbackTo: true)
                }
                await loadThreadDetailIfLive(id: id, opened: true)
            }
        }
    }

    public func consumePendingDeepLink() {
        guard let url = pendingDeepLink else { return }
        pendingDeepLink = nil
        handleDeepLink(url)
    }

    public func handleDeepLink(_ url: URL) {
        guard url.scheme?.lowercased() == "cove", let host = url.host?.lowercased() else { return }
        if host == "pair" {
            pendingDeepLink = nil
            activeTab = .host
            Task {
                await pairHost(qrPayload: url.absoluteString)
            }
        } else if host == "thread" {
            let tid = url.lastPathComponent
            guard !tid.isEmpty, tid != "/" else { return }
            if thread(id: tid) != nil {
                pendingDeepLink = nil
                activeTab = .inbox
                let comps = URLComponents(url: url, resolvingAgainstBaseURL: false)
                let tabParam = comps?.queryItems?.first(where: { $0.name == "tab" })?.value
                openThread(id: tid, tab: tabParam == "diff" ? .diff : .chat)
            } else if !hasLoadedSnapshotOnce {
                pendingDeepLink = url
            }
        } else if host == "tab" {
            pendingDeepLink = nil
            navigationPath = []
            switch url.lastPathComponent.lowercased() {
            case "bots": activeTab = .bots
            case "projects": activeTab = .projects
            case "host": activeTab = .host
            default: activeTab = .inbox
            }
        }
    }

    // MARK: - Approvals (Desktop 3-Action Parity + Biometric Guard)

    internal struct ApprovalRollbackSnapshot {
        let approvalID: String
        let previousDecision: ApprovalDecision?
        let threadID: String
        let previousStatus: ThreadStatus?
        let previousSnippet: String?
        let planMessageID: String?
        let planStepIndex: Int?
        let previousPlanStepStatus: PlanStep.Status?
    }

    public func resolveApprovalWithAuth(id: String, decision: ApprovalDecision) async {
        if requireFaceIDForApprovals && decision != .denied {
            let ok = await authenticator.authenticate(reason: l10n.t("auth.reasonApproval"))
            guard ok else {
                showToast(title: l10n.t("toast.authCancelledTitle"), subtitle: l10n.t("toast.authCancelledDesc"))
                return
            }
        }
        guard let snapshot = applyOptimisticApproval(id: id, decision: decision) else { return }
        if let activeClient = client {
            await submitApprovalResolution(activeClient: activeClient, id: id, decision: decision, rollback: snapshot)
        }
    }

    public func resolveApproval(id: String, decision: ApprovalDecision) {
        guard let snapshot = applyOptimisticApproval(id: id, decision: decision) else { return }
        if let activeClient = client {
            Task { [weak self] in
                guard let self else { return }
                await self.submitApprovalResolution(activeClient: activeClient, id: id, decision: decision, rollback: snapshot)
            }
        }
    }

    private func applyOptimisticApproval(id: String, decision: ApprovalDecision) -> ApprovalRollbackSnapshot? {
        guard let idx = approvals.firstIndex(where: { $0.id == id }) else { return nil }
        let previousDecision = approvals[idx].decision
        let threadID = approvals[idx].threadID
        let allowed = decision != .denied

        var previousStatus: ThreadStatus? = nil
        var previousSnippet: String? = nil
        var planMessageID: String? = nil
        var planStepIndex: Int? = nil
        var previousPlanStepStatus: PlanStep.Status? = nil

        if let tIdx = threads.firstIndex(where: { $0.id == threadID }) {
            previousStatus = threads[tIdx].status
            previousSnippet = threads[tIdx].snippet
            if allowed,
               let lastMsgIdx = threads[tIdx].messages.indices.last,
               let stepIdx = threads[tIdx].messages[lastMsgIdx].planSteps.firstIndex(where: { $0.status == .inProgress }) {
                planMessageID = threads[tIdx].messages[lastMsgIdx].id
                planStepIndex = stepIdx
                previousPlanStepStatus = threads[tIdx].messages[lastMsgIdx].planSteps[stepIdx].status
            }
        }

        withAnimation(CoveMotion.disclosure) {
            approvals[idx].decision = decision
        }

        if let tIdx = threads.firstIndex(where: { $0.id == threadID }) {
            withAnimation(CoveMotion.spring) {
                threads[tIdx].status = allowed ? .running : .ready
                threads[tIdx].snippet = allowed
                    ? l10n.t("thread.approvalApprovedSnippet")
                    : l10n.t("thread.approvalDeniedSnippet")
                if let msgID = planMessageID,
                   let stepIdx = planStepIndex,
                   let mIdx = threads[tIdx].messages.firstIndex(where: { $0.id == msgID }),
                   threads[tIdx].messages[mIdx].planSteps.indices.contains(stepIdx) {
                    threads[tIdx].messages[mIdx].planSteps[stepIdx].status = .done
                }
            }
        }

        let title: String = switch decision {
        case .alwaysAllowed: l10n.t("toast.approvalAlways")
        case .approved: l10n.t("toast.approvalAllowed")
        case .denied: l10n.t("toast.approvalDenied")
        }
        showToast(title: title, subtitle: allowed ? l10n.t("toast.approvalResumed") : l10n.t("toast.approvalPaused"))
        syncLiveActivity()

        return ApprovalRollbackSnapshot(
            approvalID: id,
            previousDecision: previousDecision,
            threadID: threadID,
            previousStatus: previousStatus,
            previousSnippet: previousSnippet,
            planMessageID: planMessageID,
            planStepIndex: planStepIndex,
            previousPlanStepStatus: previousPlanStepStatus
        )
    }

    internal func submitApprovalResolution(
        activeClient: any CoveBackendClient,
        id: String,
        decision: ApprovalDecision,
        rollback: ApprovalRollbackSnapshot
    ) async {
        do {
            try await activeClient.resolveApproval(id: id, decision: decision)
        } catch {
            if let aIdx = approvals.firstIndex(where: { $0.id == rollback.approvalID }) {
                withAnimation(CoveMotion.disclosure) {
                    approvals[aIdx].decision = rollback.previousDecision
                }
            }
            if let tIdx = threads.firstIndex(where: { $0.id == rollback.threadID }) {
                withAnimation(CoveMotion.spring) {
                    if let previousStatus = rollback.previousStatus {
                        threads[tIdx].status = previousStatus
                    }
                    if let previousSnippet = rollback.previousSnippet {
                        threads[tIdx].snippet = previousSnippet
                    }
                    if let msgID = rollback.planMessageID,
                       let stepIdx = rollback.planStepIndex,
                       let prevStepStatus = rollback.previousPlanStepStatus,
                       let mIdx = threads[tIdx].messages.firstIndex(where: { $0.id == msgID }),
                       threads[tIdx].messages[mIdx].planSteps.indices.contains(stepIdx) {
                        threads[tIdx].messages[mIdx].planSteps[stepIdx].status = prevStepStatus
                    }
                }
            }
            syncLiveActivity()
            showToast(title: l10n.t("toast.sendFailTitle"), subtitle: error.localizedDescription)
        }
    }

    public func undoApproval(id: String) {
        guard let idx = approvals.firstIndex(where: { $0.id == id }) else { return }
        withAnimation(CoveMotion.disclosure) {
            approvals[idx].decision = nil
        }
        let threadID = approvals[idx].threadID
        if let tIdx = threads.firstIndex(where: { $0.id == threadID }) {
            withAnimation(CoveMotion.spring) {
                threads[tIdx].status = .waiting
                threads[tIdx].snippet = l10n.tf("thread.approvalWaitingSnippet", ["command": String(approvals[idx].command.prefix(28))])
            }
        }
        syncLiveActivity()
    }

    // MARK: - Composer, Chips & Diff Quoting

    public func composerText(for threadID: String) -> String {
        composerTextByThread[threadID] ?? ""
    }

    public func setComposerText(_ text: String, for threadID: String) {
        if text.isEmpty {
            composerTextByThread.removeValue(forKey: threadID)
        } else {
            composerTextByThread[threadID] = text
        }
    }

    public func addChip(label: String, kind: ComposerChip.Kind, for threadID: String? = nil) {
        let key = threadID ?? navigationPath.last ?? ""
        var list = composerChipsByThread[key] ?? []
        guard !list.contains(where: { $0.label == label && $0.kind == kind }) else { return }
        withAnimation(CoveMotion.chip) {
            list.append(ComposerChip(label: label, kind: kind))
            composerChipsByThread[key] = list
        }
    }

    public func composerChips(for threadID: String) -> [ComposerChip] {
        composerChipsByThread[threadID] ?? []
    }

    func addAttachment(threadID: String, name: String, data: Data, isImage: Bool) {
        guard navigationPath.last == threadID, !sendingAttachmentThreadIDs.contains(threadID) else { return }
        let uploads = composerChips(for: threadID).compactMap(\.attachmentData)
        guard !data.isEmpty, uploads.count < 10,
              data.count + uploads.reduce(0, { $0 + $1.count }) <= ComposerChip.maxAttachmentBytes else {
            showToast(title: l10n.t("detail.attach"), subtitle: l10n.t("detail.attachmentLimit"))
            return
        }
        var list = composerChipsByThread[threadID] ?? []
        list.append(ComposerChip(
            label: name, kind: isImage ? .image : .file, attachmentData: data, attachmentThreadID: threadID
        ))
        composerChipsByThread[threadID] = list
    }

    public func removeChip(id: String, for threadID: String? = nil) {
        withAnimation(CoveMotion.chip) {
            if let threadID {
                composerChipsByThread[threadID]?.removeAll { $0.id == id }
                if composerChipsByThread[threadID]?.isEmpty == true {
                    composerChipsByThread.removeValue(forKey: threadID)
                }
            } else {
                for key in Array(composerChipsByThread.keys) {
                    composerChipsByThread[key]?.removeAll { $0.id == id }
                    if composerChipsByThread[key]?.isEmpty == true {
                        composerChipsByThread.removeValue(forKey: key)
                    }
                }
            }
        }
    }

    public func quoteFileInChat(threadID: String, file: DiffFile) {
        addChip(label: file.path, kind: .file, for: threadID)
        withAnimation(CoveMotion.spring) {
            detailTab = .chat
        }
        showToast(title: l10n.t("toast.quotedTitle"), subtitle: l10n.tf("toast.quotedDesc", ["path": file.path]))
    }

    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async {
        guard let activeClient = client else {
            showToast(title: l10n.t("toast.notConnectedTitle"), subtitle: l10n.t("toast.notConnectedDesc"))
            return
        }
        do {
            try await activeClient.answerQuestion(threadID: threadID, questionID: questionID, answers: answers)
        } catch {
            showToast(title: l10n.t("toast.sendFailTitle"), subtitle: error.localizedDescription)
        }
        await loadThreadMessagesOnlyIfLive(id: threadID)
    }

    public func sendComposerMessage(threadID: String) async {
        guard let activeClient = client else {
            showToast(title: l10n.t("toast.notConnectedTitle"), subtitle: l10n.t("toast.notConnectedDesc"))
            return
        }
        let draftText = composerText(for: threadID)
        let trimmed = draftText.trimmingCharacters(in: .whitespacesAndNewlines)
        let attachedChips = composerChips(for: threadID)
        let hasUploads = attachedChips.contains { $0.attachmentData != nil }
        guard (!trimmed.isEmpty || hasUploads), let tIdx = threads.firstIndex(where: { $0.id == threadID }) else { return }
        guard !threads[tIdx].hasPendingQuestion, !sendingAttachmentThreadIDs.contains(threadID) else { return }
        if hasUploads { sendingAttachmentThreadIDs.insert(threadID) }
        defer { if hasUploads { sendingAttachmentThreadIDs.remove(threadID) } }

        let mode = composerPermission(for: threads[tIdx])
        let previousStatus = threads[tIdx].status
        let previousSnippet = threads[tIdx].snippet
        let waitsForHost = liveClient != nil && previousStatus != .ready
        let summary = attachedChips.isEmpty
            ? nil
            : attachedChips.map(\.summaryLabel).joined(separator: " · ")

        let userTurn = ChatTurn(role: .user, text: trimmed, attachedSummary: summary)
        withAnimation(CoveMotion.disclosure) {
            if !waitsForHost {
                threads[tIdx].messages.append(userTurn)
                threads[tIdx].status = .running
                threads[tIdx].snippet = l10n.t("thread.thinkingSnippet")
            }
            setComposerText("", for: threadID)
            composerChipsByThread.removeValue(forKey: threadID)
        }

        let assistantID = UUID().uuidString
        let placeholder = ChatTurn(id: assistantID, role: .assistant, text: "", isStreaming: true)
        if !waitsForHost { threads[tIdx].messages.append(placeholder) }
        syncLiveActivity()

        do {
            let immediateReply = try await activeClient.sendMessage(
                threadID: threadID,
                text: trimmed,
                chips: attachedChips,
                mode: mode
            )
            if threadPermissionOverrides[threadID] == mode.rawValue {
                threadPermissionOverrides.removeValue(forKey: threadID)
                if let index = threads.firstIndex(where: { $0.id == threadID }) {
                    threads[index].hostPermissionMode = mode.wireValue
                }
            }
            if !immediateReply.isEmpty,
               let ti = threads.firstIndex(where: { $0.id == threadID }),
               let mi = threads[ti].messages.firstIndex(where: { $0.id == assistantID }) {
                threads[ti].messages[mi].text = immediateReply
                threads[ti].messages[mi].isStreaming = false
                threads[ti].snippet = immediateReply
                syncLiveActivity()
            } else {
                await loadThreadMessagesOnlyIfLive(id: threadID)
            }
        } catch {
            let questionPending: Bool
            if case CoveRemoteError.httpError(409, _) = error { questionPending = true }
            else { questionPending = false }
            if !waitsForHost, let idx = threads.firstIndex(where: { $0.id == threadID }) {
                let hadOptimistic = threads[idx].messages.contains(where: { $0.id == userTurn.id || ($0.id == assistantID && $0.isStreaming && $0.text.isEmpty) })
                if hadOptimistic {
                    threads[idx].messages.removeAll {
                        $0.id == userTurn.id || ($0.id == assistantID && $0.isStreaming && $0.text.isEmpty)
                    }
                    threads[idx].status = previousStatus
                    threads[idx].snippet = previousSnippet
                    syncLiveActivity()
                }
            }
            if client != nil, threads.contains(where: { $0.id == threadID }) {
                let currentDraft = composerText(for: threadID)
                if currentDraft.isEmpty {
                    setComposerText(draftText, for: threadID)
                } else if !draftText.isEmpty && !currentDraft.contains(draftText) {
                    setComposerText("\(draftText)\n\(currentDraft)", for: threadID)
                }
                var existing = composerChipsByThread[threadID] ?? []
                let existingIDs = Set(existing.map(\.id))
                let restored = attachedChips.filter { !existingIDs.contains($0.id) }
                if !restored.isEmpty {
                    existing.insert(contentsOf: restored, at: 0)
                    composerChipsByThread[threadID] = existing
                }
            }
            if questionPending { await loadThreadMessagesOnlyIfLive(id: threadID) }
            showToast(title: l10n.t("toast.sendFailTitle"), subtitle: error.localizedDescription)
        }
    }

    // MARK: - New Task & Host Pairing

    func permissionChoices(for provider: AgentProvider, legacy: Bool = false) -> [PermissionMode] {
        if let options = agents.first(where: { $0.provider == provider })?.permissions {
            return [.host] + options
        }
        // Older hosts only understand the legacy composer options.
        return legacy ? PermissionMode.allCases : [.host]
    }

    func permissionSelection(for provider: AgentProvider) -> PermissionMode {
        let choices = permissionChoices(for: provider)
        let stored = taskPermissions[provider.rawValue]
        return choices.first { $0.rawValue == stored } ?? .host
    }

    func rememberPermission(_ mode: PermissionMode, for provider: AgentProvider) {
        taskPermissions[provider.rawValue] = mode.rawValue
        defaults.set(taskPermissions, forKey: Self.taskPermissionsKey)
    }

    func composerChoices(for thread: AgentThread) -> [PermissionMode] {
        if let modes = thread.permissions { return [.host] + modes }
        return permissionChoices(for: thread.provider, legacy: true)
    }

    func composerPermission(for thread: AgentThread) -> PermissionMode {
        let choices = composerChoices(for: thread)
        if choices == PermissionMode.allCases { return permissionMode }
        let override = threadPermissionOverrides[thread.id]
        return choices.first { $0.rawValue == override } ?? .host
    }

    func selectComposerPermission(_ mode: PermissionMode, for thread: AgentThread) {
        if composerChoices(for: thread) == PermissionMode.allCases {
            permissionMode = mode
        } else {
            // A remembered default for new tasks must never override another existing thread.
            threadPermissionOverrides[thread.id] = mode == .host ? nil : mode.rawValue
            if thread.permissions == nil { rememberPermission(mode, for: thread.provider) }
        }
    }

    func newTaskDraft() -> NewTaskDraft {
        let savedRepo = defaults.string(forKey: "cove.mobile.lastTaskRepoPath")
        let savedAgent = defaults.string(forKey: "cove.mobile.lastTaskAgent")
        let repo = repos.first { $0.path == savedRepo } ?? repos.first
        let options = enabledAgents
        let agent = options.first { $0.provider.rawValue == savedAgent } ?? options.first
        return NewTaskDraft(
            repoName: repo?.name ?? "",
            repoPath: repo?.path ?? "",
            baseBranch: repo?.baseBranch ?? "main",
            provider: agent?.provider ?? .claude,
            permissionMode: permissionSelection(for: agent?.provider ?? .claude)
        )
    }

    func rememberTaskRepo(_ path: String) {
        defaults.set(path, forKey: "cove.mobile.lastTaskRepoPath")
    }

    func rememberTaskAgent(_ provider: AgentProvider) {
        defaults.set(provider.rawValue, forKey: "cove.mobile.lastTaskAgent")
    }

    public func createNewTask(_ draft: NewTaskDraft) async {
        guard let activeClient = client else {
            showToast(title: l10n.t("toast.notConnectedTitle"), subtitle: l10n.t("toast.notConnectedDesc"))
            return
        }
        do {
            var validated = draft
            validated.permissionMode = permissionChoices(for: draft.provider)
                .first { $0.rawValue == draft.permissionMode.rawValue } ?? .host
            let created = try await activeClient.createThread(draft: validated)
            withAnimation(CoveMotion.disclosure) {
                threads.insert(created, at: 0)
            }
            showNewTaskSheet = false
            let hasPrompt = !draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            showToast(
                title: hasPrompt ? l10n.t("toast.taskStarted") : l10n.t("toast.sessionCreated"),
                subtitle: "\(created.repoName) · \(created.provider.displayName)"
            )
            syncLiveActivity()
            openThread(id: created.id)
        } catch {
            showToast(title: l10n.t("toast.createFail"), subtitle: error.localizedDescription)
        }
    }

    public func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async {
        guard let activeClient = client else { return }
        if let idx = threads.firstIndex(where: { $0.id == threadID }) {
            threads[idx].modelID = modelID
            threads[idx].model = modelLabel.isEmpty ? threads[idx].provider.defaultModel : modelLabel
            threads[idx].effort = effort
        }
        do {
            let updated = try await activeClient.updateThreadModel(
                threadID: threadID,
                modelID: modelID,
                modelLabel: modelLabel,
                effort: effort
            )
            if let idx = threads.firstIndex(where: { $0.id == threadID }) {
                var merged = updated
                if merged.messages.isEmpty { merged.messages = threads[idx].messages }
                if merged.queuedMessages == nil { merged.queuedMessages = threads[idx].queuedMessages }
                if merged.diffs.allSatisfy({ $0.lines.isEmpty }) && !threads[idx].diffs.isEmpty {
                    merged.diffs = threads[idx].diffs
                }
                threads[idx] = merged
            }
            let suffix = effort.isEmpty ? "" : " · \(effort)"
            showToast(title: l10n.t("toast.modelSwitched"), subtitle: "\(modelLabel)\(suffix)")
        } catch {
            showToast(title: l10n.t("toast.modelSwitchFail"), subtitle: error.localizedDescription)
        }
    }

    public func updateThreadServiceTier(threadID: String, serviceTier: String) async {
        guard let activeClient = client else { return }
        let previousTier = thread(id: threadID)?.serviceTier ?? ""
        if let idx = threads.firstIndex(where: { $0.id == threadID }) {
            threads[idx].serviceTier = serviceTier
        }
        do {
            let updated = try await activeClient.updateThreadServiceTier(
                threadID: threadID,
                serviceTier: serviceTier
            )
            if let idx = threads.firstIndex(where: { $0.id == threadID }) {
                var merged = updated
                if merged.messages.isEmpty { merged.messages = threads[idx].messages }
                if merged.queuedMessages == nil { merged.queuedMessages = threads[idx].queuedMessages }
                if merged.diffs.allSatisfy({ $0.lines.isEmpty }) && !threads[idx].diffs.isEmpty {
                    merged.diffs = threads[idx].diffs
                }
                threads[idx] = merged
            }
            let tiers = thread(id: threadID)?.serviceTiers ?? []
            let label = serviceTier.isEmpty
                ? l10n.t("tier.default")
                : (tiers.first(where: { $0.id == serviceTier })?.displayName ?? serviceTier)
            showToast(title: l10n.t("toast.tierSwitched"), subtitle: label)
        } catch {
            if let idx = threads.firstIndex(where: { $0.id == threadID }) {
                threads[idx].serviceTier = previousTier
            }
            showToast(title: l10n.t("toast.tierSwitchFail"), subtitle: error.localizedDescription)
        }
    }

    public func loadThreadPR(threadID: String, refresh: Bool = false) async {
        guard let activeClient = client else {
            prErrorByThreadID[threadID] = CoveRemoteError.notConnected.localizedDescription(using: l10n)
            return
        }
        loadingPRThreadIDs.insert(threadID)
        prErrorByThreadID.removeValue(forKey: threadID)
        defer { loadingPRThreadIDs.remove(threadID) }

        do {
            let details = refresh
                ? try await activeClient.refreshThreadPR(threadID: threadID)
                : try await activeClient.fetchThreadPR(threadID: threadID)
            threadPRsByID[threadID] = details
            if details.found, !details.number.isEmpty,
               let idx = threads.firstIndex(where: { $0.id == threadID }) {
                threads[idx].prNumber = details.number
            }
        } catch {
            prErrorByThreadID[threadID] = error.localizedDescription
        }
    }

    public func fetchPRRunLogs(threadID: String, runID: String) async throws -> String {
        guard let activeClient = client else {
            throw CoveRemoteError.notConnected
        }
        return try await activeClient.fetchPRRunLogs(threadID: threadID, runID: runID)
    }

    public func rerunPRRun(threadID: String, runID: String) async {
        guard let activeClient = client, !rerunningPRRunIDs.contains(runID) else { return }
        rerunningPRRunIDs.insert(runID)
        defer { rerunningPRRunIDs.remove(runID) }

        do {
            let result = try await activeClient.rerunPRRun(threadID: threadID, runID: runID)
            if result.ok {
                showToast(title: l10n.t("pr.rerunQueued"), subtitle: result.output.isEmpty ? "#\(runID)" : result.output)
                await loadThreadPR(threadID: threadID, refresh: true)
            } else {
                showToast(title: l10n.t("pr.rerunFailed"), subtitle: result.output)
            }
        } catch {
            showToast(title: l10n.t("pr.rerunFailed"), subtitle: error.localizedDescription)
        }
    }

    public func commitThreadChanges(threadID: String, message: String) async -> Result<GitCommitResult, Error> {
        guard let activeClient = client else {
            return .failure(CoveRemoteError.notConnected)
        }
        do {
            let result = try await activeClient.commitThreadChanges(threadID: threadID, message: message)
            CoveHaptics.notify(.success)
            showToast(
                title: l10n.t("git.commitSuccess"),
                subtitle: result.output.trimmingCharacters(in: .whitespacesAndNewlines)
            )
            await loadThreadDetailIfLive(id: threadID)
            return .success(result)
        } catch {
            showToast(title: l10n.t("git.commitFailed"), subtitle: error.localizedDescription)
            return .failure(error)
        }
    }

    public func createThreadPR(threadID: String, title: String, body: String) async -> Result<CreatePRResult, Error> {
        guard let activeClient = client else {
            return .failure(CoveRemoteError.notConnected)
        }
        do {
            let result = try await activeClient.createThreadPR(threadID: threadID, title: title, body: body)
            if !result.number.isEmpty, let idx = threads.firstIndex(where: { $0.id == threadID }) {
                threads[idx].prNumber = result.number
            }
            CoveHaptics.notify(.success)
            showToast(
                title: l10n.t("git.prCreated"),
                subtitle: result.number.isEmpty ? result.url : l10n.tf("status.pr", ["number": result.number])
            )
            await loadThreadPR(threadID: threadID, refresh: true)
            await loadThreadDetailIfLive(id: threadID)
            return .success(result)
        } catch {
            showToast(title: l10n.t("git.prCreateFailed"), subtitle: error.localizedDescription)
            return .failure(error)
        }
    }

    @discardableResult
    public func deleteThread(threadID: String, removeWorktree: Bool = false, discardIgnored: Bool = false) async -> Int? {
        guard let activeClient = client else { return nil }
        let title = thread(id: threadID)?.title ?? ""
        do {
            try await activeClient.deleteThread(threadID: threadID, removeWorktree: removeWorktree, discardIgnored: discardIgnored)
            withAnimation(CoveMotion.disclosure) {
                threads.removeAll { $0.id == threadID }
                threadPermissionOverrides.removeValue(forKey: threadID)
                approvals.removeAll { $0.threadID == threadID }
                composerTextByThread.removeValue(forKey: threadID)
                composerChipsByThread.removeValue(forKey: threadID)
                selectedDiffFileIDByThread.removeValue(forKey: threadID)
                threadPRsByID.removeValue(forKey: threadID)
                loadingPRThreadIDs.remove(threadID)
                prErrorByThreadID.removeValue(forKey: threadID)
                if navigationPath.contains(threadID) {
                    navigationPath.removeAll { $0 == threadID }
                }
            }
            syncLiveActivity()
            CoveHaptics.notify(.success)
            showToast(title: removeWorktree ? l10n.t("toast.deletedWorktree") : l10n.t("toast.deletedSession"), subtitle: title)
        } catch CoveRemoteError.worktreeIgnored(let count, _) where removeWorktree && !discardIgnored {
            return count
        } catch {
            showToast(title: l10n.t("toast.deleteFail"), subtitle: error.localizedDescription)
        }
        return nil
    }

    func updateQueue(threadID: String, messageID: String, action: QueueAction) async {
        guard let live = liveClient else { return }
        do {
            try await live.updateQueue(threadID: threadID, messageID: messageID, action: action)
        } catch {
            showToast(title: l10n.t("toast.queueActionFailed"), subtitle: error.localizedDescription)
        }
        await loadThreadMessagesOnlyIfLive(id: threadID)
    }

    public func cancelThread(threadID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.cancelThread(threadID: threadID)
            if let idx = threads.firstIndex(where: { $0.id == threadID }) {
                withAnimation(CoveMotion.spring) {
                    threads[idx].status = .ready
                    if let lastIdx = threads[idx].messages.indices.last {
                        threads[idx].messages[lastIdx].isStreaming = false
                    }
                }
            }
            syncLiveActivity()
            CoveHaptics.impact(.medium)
            showToast(title: l10n.t("toast.stoppedTitle"), subtitle: thread(id: threadID)?.title ?? "")
            await loadThreadDetailIfLive(id: threadID)
        } catch {
            showToast(title: l10n.t("toast.stopFail"), subtitle: error.localizedDescription)
        }
    }

    public func refreshDevices() async {
        guard let activeClient = client else { return }
        if let list = try? await activeClient.fetchDevices() {
            pairedDevices = list
        }
    }

    public func refreshHostQuota() async {
        guard let activeClient = client else { return }
        hostQuotaLoading = true
        hostQuotaError = nil
        do {
            let list = try await activeClient.fetchHostQuota()
            if let list {
                hostQuota = list
                hostQuotaSupported = true
                hostQuotaError = nil
            } else {
                hostQuota = []
                hostQuotaSupported = false
                hostQuotaError = nil
            }
        } catch {
            hostQuotaError = error.localizedDescription
        }
        hostQuotaLoading = false
    }

    public func revokeDevice(id: String) async {
        guard let activeClient = client else { return }
        let target = pairedDevices.first(where: { $0.id == id })
        do {
            try await activeClient.revokeDevice(id: id)
            if target?.isCurrentDevice == true {
                disconnectHost()
                return
            }
            withAnimation(CoveMotion.disclosure) {
                pairedDevices.removeAll { $0.id == id }
            }
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("toast.deviceRevokedTitle"), subtitle: target?.name ?? id)
        } catch {
            showToast(title: l10n.t("toast.deviceRevokeFail"), subtitle: error.localizedDescription)
        }
    }

    public func pairWithLANHost(rawHost: String, code: String) async {
        pairingErrorMessage = nil
        isPairingInProgress = true
        defer { isPairingInProgress = false }

        do {
            let normalizedHost = LiveCoveServeClient.normalizeBaseURL(rawHost)?.absoluteString ?? rawHost
            let previous = hostVault.credentials(matchingBaseURL: normalizedHost)
            let deviceName = Self.readableDeviceName()
            let (creds, pairedHost) = try await LiveCoveServeClient.pair(
                rawHost: rawHost,
                code: code,
                deviceName: deviceName
            )
            let live = try makeLiveClient(creds)
            hostVault.saveHost(creds)
            syncSavedHostsFromVault()
            resetHostSessionState()
            host = pairedHost
            lastEventSeq = 0
            attachLiveClient(live)
            if let apnsTok = notifications.apnsDeviceTokenHex {
                try? await live.registerPushTokens(apnsToken: apnsTok, liveActivityToken: nil)
            } else if pairedHost.supportsAPNS {
                notifications.registerForRemoteNotificationsIfSupported(hostSupportsAPNS: true)
            }
            await refreshSnapshot(silent: true, forceDiffs: true)
            await refreshBotsSnapshot(silent: true)
            if let devices = try? await live.devicesAfterPairing(creds, previous: previous), liveClient === live {
                pairedDevices = devices
            }
            showQRPairingSheet = false
            CoveHaptics.notify(.success)
            showToast(
                title: l10n.t("toast.pairedTitle"),
                subtitle: l10n.tf("toast.pairedDesc", ["name": pairedHost.name, "ms": "\(pairedHost.latencyMs)"])
            )
        } catch {
            pairingErrorMessage = error.localizedDescription
        }
    }

    /// Switches the live session to another saved host, resetting all transient host-scoped state.
    public func switchHost(id: String) async {
        guard let target = savedHosts.first(where: { $0.id == id }) ?? hostVault.loadHosts().first(where: { $0.id == id }) else {
            showToast(title: l10n.t("host.toastSwitchFail"), subtitle: l10n.t("host.toastHostNotFound"))
            return
        }
        if activeHostID == id, liveClient != nil, client != nil {
            // Already active: just refresh connectivity instead of tearing down local drafts.
            await reconnectNow()
            return
        }
        guard let live = try? makeLiveClient(target.credentials) else {
            showToast(title: l10n.t("host.toastSwitchFail"), subtitle: target.displayName)
            return
        }
        _ = hostVault.activateHost(id: id)
        resetHostSessionState()
        syncSavedHostsFromVault()
        attachLiveClient(live)
        await refreshSnapshot(silent: true, forceDiffs: true)
        await refreshBotsSnapshot(silent: true)
        await refreshDevices()
        if let apnsTok = notifications.apnsDeviceTokenHex {
            try? await live.registerPushTokens(apnsToken: apnsTok, liveActivityToken: nil)
        } else if host?.supportsAPNS == true {
            notifications.registerForRemoteNotificationsIfSupported(hostSupportsAPNS: true)
        }
        guard liveClient === live else { return }
        if requiresRePair {
            showToast(title: l10n.t("toast.authExpiredTitle"), subtitle: l10n.t("toast.authExpiredDesc"))
        } else {
            CoveHaptics.notify(.success)
            showToast(
                title: l10n.t("host.toastSwitchedTitle"),
                subtitle: l10n.tf("host.toastSwitchedDesc", ["name": target.displayName])
            )
        }
    }

    /// Removes a saved host. Removing the active host follows the single-host disconnect path.
    public func removeHost(id: String) async {
        let target = savedHosts.first(where: { $0.id == id })
        if activeHostID == id {
            disconnectHost()
            return
        }
        hostVault.removeHost(id: id)
        syncSavedHostsFromVault()
        CoveHaptics.selection()
        showToast(
            title: l10n.t("host.toastHostRemovedTitle"),
            subtitle: l10n.tf("host.toastHostRemovedDesc", ["name": target?.displayName ?? id])
        )
    }

    public func pairHost(qrPayload: String) async {
        if let parsed = LiveCoveServeClient.parsePairingURI(qrPayload) {
            await pairWithLANHost(rawHost: parsed.baseURL, code: parsed.code)
            return
        }
        pairingErrorMessage = CoveRemoteError.invalidPairingInput.localizedDescription
    }

    /// Unpairs the active host (removing only its saved vault entry) and resets all session state.
    /// Other saved hosts keep their credentials so the user can switch back without re-pairing.
    public func disconnectHost() {
        if let active = activeHostID {
            hostVault.removeHost(id: active)
        } else if let current = liveClient?.credentials {
            hostVault.removeHost(id: HostVaultState.hostKey(for: current.baseURL))
        }
        resetHostSessionState()
        syncSavedHostsFromVault()
        isPairingInProgress = false
        showToast(title: l10n.t("toast.disconnectedTitle"), subtitle: l10n.t("toast.disconnectedDesc"))
    }

    /// Clears every transient host-scoped value (connection, caches, drafts, routes, terminals, sheets)
    /// without touching the saved host vault or global user preferences.
    func resetHostSessionState() {
        sseTask?.cancel()
        sseTask = nil
        sseSyncTask?.cancel()
        sseSyncTask = nil
        botsSSETask?.cancel()
        botsSSETask = nil
        botsSSESyncTask?.cancel()
        botsSSESyncTask = nil
        pendingBotsSSERefresh = false
        lastBotsEventSeq = 0
        pendingSSENeedsThread = false
        pendingSSENeedsSnapshot = false
        pendingSSENeedsDiffs = false
        pendingSSEAckThreadIDs.removeAll()
        pendingSSEApprovalRequested = false
        pendingSSEFinishedThreadIDs.removeAll()
        isSyncing = false
        isBotsSyncing = false
        pairingErrorMessage = nil
        requiresRePair = false
        hasLoadedSnapshotOnce = false
        hasLoadedBotsSnapshotOnce = false
        resetRemoteToolsForHostChange()
        liveClient = nil
        client = nil
        imageCache.clear()
        isLiveMode = false
        lastEventSeq = 0
        host = nil
        repos = []
        agents = []
        threads = []
        threadPermissionOverrides = [:]
        approvals = []
        pairedDevices = []
        hostQuota = []
        hostQuotaLoading = false
        hostQuotaError = nil
        hostQuotaSupported = true
        bots = []
        botGroups = []
        botGoals = [:]
        botModes = [:]
        botConnectorStatus = [:]
        botActiveRuns = []
        botRepos = []
        knownPendingBotItemIDs = []
        botsSupported = true
        botsFilter = .all
        inboxFilter = .all
        detailTab = .chat
        activeBotRoute = nil
        activeWorkerRoute = nil
        workerDiffsByID = [:]
        loadingWorkerDiffIDs = []
        notifiedApprovalIDs = []
        selectedDiffFileIDByThread = [:]
        threadPRsByID = [:]
        loadingPRThreadIDs = []
        prErrorByThreadID = [:]
        rerunningPRRunIDs = []
        composerTextByThread = [:]
        composerChipsByThread = [:]
        sendingAttachmentThreadIDs = []
        botChatDrafts = [:]
        botGroupDrafts = [:]
        botWorkerDrafts = [:]
        resetBotAttachmentStateForHostChange()
        pendingDeepLink = nil
        navigationPath = []
        showNewTaskSheet = false
        showQuickCreateSheet = false
        showCreateBotSheet = false
        showCreateGroupSheet = false
        taskPermissions = [:]
        defaults.removeObject(forKey: Self.taskPermissionsKey)
        defaults.removeObject(forKey: "cove.mobile.lastTaskRepoPath")
        defaults.removeObject(forKey: "cove.mobile.lastTaskAgent")
        permissionMode = .host
        toastDismissTask?.cancel()
        toastDismissTask = nil
        toast = nil
        endBackgroundSyncTask()
        liveActivities.endAll()
    }

    // MARK: - Live Activity & Toast Helpers

    public func triggerPreviewApprovalNotification() async {
        let granted = await notifications.requestAuthorization()
        guard granted else {
            showToast(title: l10n.t("toast.notifDeniedTitle"), subtitle: l10n.t("toast.notifDeniedDesc"))
            return
        }
        if let gate = pendingApprovals.first {
            notifications.schedulePreviewApprovalNotification(gate: gate, delay: 1.5)
        } else {
            notifications.scheduleThreadNotification(
                id: "cove-test-\(UUID().uuidString)",
                threadID: threads.first?.id,
                title: l10n.t("notif.testTitle"),
                subtitle: host?.name ?? "Cove",
                body: l10n.t("notif.testBody"),
                delay: 1.5
            )
        }
        showToast(title: l10n.t("toast.testPushTitle"), subtitle: l10n.t("toast.testPushDesc"))
    }

    public func syncLiveActivity() {
        guard let host else {
            endBackgroundSyncTask()
            liveActivities.endAll()
            return
        }
        let pendingGate = pendingApprovals.first
        let gateThread = pendingGate.flatMap { gate in threads.first(where: { $0.id == gate.threadID }) }
        let focusThread = gateThread
            ?? threads.first(where: { $0.status == .waiting })
            ?? threads.first(where: { $0.status == .running })
            ?? threads.first
        let headline: String
        if let gate = pendingGate {
            headline = l10n.tf("liveActivity.waitingApproval", ["provider": gate.provider.displayName, "command": gate.command])
        } else if let t = focusThread {
            headline = "\(t.provider.displayName) · \(t.snippet)"
        } else {
            headline = l10n.t("liveActivity.idle")
        }

        let runningCount = runningThreadCount + runningBotCount
        let pendingCount = pendingApprovals.count + allPendingBotItems.count
        if !enableLiveActivities || (runningCount == 0 && pendingCount == 0) {
            endBackgroundSyncTask()
        }

        liveActivities.sync(
            enabled: enableLiveActivities,
            host: host,
            runningCount: runningCount,
            pendingApprovalCount: pendingCount,
            headline: headline,
            activeRepo: pendingGate?.repoName ?? focusThread?.repoName ?? "workspace",
            activeBranch: pendingGate?.branch ?? focusThread?.branch ?? "main",
            activeProvider: pendingGate?.provider.displayName ?? focusThread?.provider.displayName ?? "Claude",
            activeThreadID: pendingGate?.threadID ?? focusThread?.id,
            useRemotePush: host.supportsAPNS
        )
    }

    public func showToast(title: String, subtitle: String, targetThreadID: String? = nil) {
        let banner = ToastBanner(title: title, subtitle: subtitle, targetThreadID: targetThreadID)
        withAnimation(CoveMotion.panel) {
            toast = banner
        }
        toastDismissTask?.cancel()
        toastDismissTask = Task {
            try? await Task.sleep(for: .milliseconds(2600))
            guard !Task.isCancelled else { return }
            withAnimation(CoveMotion.fast) {
                if self.toast?.id == banner.id {
                    self.toast = nil
                }
            }
        }
    }

    private static func readableDeviceName() -> String {
        let raw = UIDevice.current.name.trimmingCharacters(in: .whitespacesAndNewlines)
        if !raw.isEmpty && raw != "iPhone" && raw != "iPad" {
            return raw
        }
        var sys = utsname()
        uname(&sys)
        let id = withUnsafePointer(to: &sys.machine) {
            $0.withMemoryRebound(to: CChar.self, capacity: 1) { String(cString: $0) }
        }
        let known: [String: String] = [
            "iPhone15,2": "iPhone 14 Pro",
            "iPhone15,3": "iPhone 14 Pro Max",
            "iPhone15,4": "iPhone 15",
            "iPhone15,5": "iPhone 15 Plus",
            "iPhone16,1": "iPhone 15 Pro",
            "iPhone16,2": "iPhone 15 Pro Max",
            "iPhone17,1": "iPhone 16 Pro",
            "iPhone17,2": "iPhone 16 Pro Max",
            "iPhone17,3": "iPhone 16",
            "iPhone17,4": "iPhone 16 Plus",
            "iPhone17,5": "iPhone 16e",
            "iPhone18,1": "iPhone 17 Pro",
            "iPhone18,2": "iPhone 17 Pro Max",
            "iPhone18,3": "iPhone 17",
            "iPhone18,4": "iPhone Air"
        ]
        if let mapped = known[id] {
            return mapped
        }
        return raw.isEmpty ? "iPhone" : raw
    }
}
