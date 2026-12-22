import Foundation
import SwiftUI

extension CoveStore {
    // MARK: - Computed Bot Queries

    public var allPendingBotItems: [BotPendingItemRef] {
        bots.flatMap { bot in
            bot.pendingItems.map { BotPendingItemRef(bot: bot, item: $0) }
        }
    }

    public var totalInboxPendingCount: Int {
        pendingApprovals.count + allPendingBotItems.count
    }

    public var botsWithNeedsYouCount: Int {
        bots.filter { !$0.pendingItems.isEmpty }.count
    }

    public var runningBotCount: Int {
        bots.filter { isBotRunning($0) }.count
    }

    public var filteredBots: [BotModel] {
        switch botsFilter {
        case .all:
            return bots
        case .needsYou:
            return bots.filter { !$0.pendingItems.isEmpty }
        case .running:
            return bots.filter { isBotRunning($0) }
        }
    }

    public var availableBotRepos: [String] {
        var seen = Set<String>()
        var out: [String] = []
        for r in botRepos where !r.isEmpty {
            if seen.insert(r).inserted { out.append(r) }
        }
        for r in repos where !r.name.isEmpty {
            if seen.insert(r.name).inserted { out.append(r.name) }
        }
        return out
    }

    public func bot(id: String) -> BotModel? {
        bots.first(where: { $0.id == id })
    }

    public func botGroup(id: String) -> BotGroup? {
        botGroups.first(where: { $0.id == id })
    }

    public func goalBoard(for botID: String) -> BotGoalBoard {
        botGoals[botID] ?? BotGoalBoard()
    }

    /// Returns provider-native permission modes published by the host when available,
    /// falling back to the 4 localized standard Cove Bot permission policies.
    public func permissionOptions(for bot: BotModel) -> [BotPermissionOption] {
        let key = "\(bot.id)::\(bot.provider)"
        if let native = botModes[key], !native.isEmpty {
            return native
        }
        return [
            BotPermissionOption(id: "Ask for approval", label: l10n.t("bots.perm.ask")),
            BotPermissionOption(id: "Accept edits", label: l10n.t("bots.perm.acceptEdits")),
            BotPermissionOption(id: "Approve for me", label: l10n.t("bots.perm.approveForMe")),
            BotPermissionOption(id: "Full access", label: l10n.t("bots.perm.fullAccess"), danger: true)
        ]
    }

    public func permissionDisplayLabel(for option: BotPermissionOption) -> String {
        if !option.label.isEmpty { return option.label }
        if !option.labelKey.isEmpty {
            let localized = l10n.t(option.labelKey)
            if localized != option.labelKey { return localized }
        }
        switch option.id {
        case "Ask for approval": return l10n.t("bots.perm.ask")
        case "Accept edits": return l10n.t("bots.perm.acceptEdits")
        case "Approve for me": return l10n.t("bots.perm.approveForMe")
        case "Full access": return l10n.t("bots.perm.fullAccess")
        default: return option.id
        }
    }

    /// Host wire keys are `botID:connectorID` (new) and `botID:kind` (legacy).
    static func connectorStatusKeys(botID: String, kind: String, connectorID: String = "") -> [String] {
        let trimmedID = connectorID.trimmingCharacters(in: .whitespacesAndNewlines)
        var keys: [String] = []
        if !trimmedID.isEmpty {
            keys.append("\(botID):\(trimmedID)")
        }
        keys.append("\(botID):\(kind)")
        return keys
    }

    public func connectorStatusMessage(botID: String, kind: String, connectorID: String = "") -> String? {
        for key in Self.connectorStatusKeys(botID: botID, kind: kind, connectorID: connectorID) {
            let msg = botConnectorStatus[key]?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            if !msg.isEmpty { return msg }
        }
        return nil
    }

    public func isBotRunning(_ bot: BotModel) -> Bool {
        guard !bot.paused else { return false }
        let chatPrefix = "chat:\(bot.id):"
        if botActiveRuns.contains(where: { $0.hasPrefix(chatPrefix) || $0.hasSuffix(":\(bot.id)") }) {
            return true
        }
        if bot.workers.contains(where: { $0.status == "running" || botActiveRuns.contains("wk:\($0.id)") }) {
            return true
        }
        if bot.chats.contains(where: { ch in ch.messages.contains(where: \.streaming) }) {
            return true
        }
        if let board = botGoals[bot.id], board.goals.contains(where: { !$0.runID.isEmpty }) {
            return true
        }
        return false
    }

    public func isBotChatStreaming(botID: String, chatID: String) -> Bool {
        if botActiveRuns.contains("chat:\(botID):\(chatID)") { return true }
        return bot(id: botID)?.chats.first(where: { $0.id == chatID })?.messages.contains(where: \.streaming) == true
    }

    public func isBotWorkerStreaming(botID: String, workerID: String) -> Bool {
        if botActiveRuns.contains("wk:\(workerID)") { return true }
        return bot(id: botID)?.workers.first(where: { $0.id == workerID })?.messages.contains(where: \.streaming) == true
    }

    // MARK: - Navigation Helpers

    public func openBot(id: String, tab: BotDetailTab = .chat, chatID: String? = nil) {
        activeWorkerRoute = nil
        activeBotRoute = .bot(id: id, initialTab: tab, initialChatID: chatID)
    }

    public func openBotGroup(id: String) {
        activeWorkerRoute = nil
        activeBotRoute = .group(id: id)
    }

    public func openBotWorker(botID: String, workerID: String, tab: BotWorkerTab = .diff) {
        let route = BotRoute.worker(botID: botID, workerID: workerID, initialTab: tab)
        if activeBotRoute != nil {
            activeWorkerRoute = route
        } else {
            activeBotRoute = route
        }
        Task {
            await loadBotWorkerDiff(botID: botID, workerID: workerID)
        }
    }

    // MARK: - Snapshot & SSE Sync

    public func refreshBotsSnapshot(silent: Bool = true) async {
        guard let activeClient = client else { return }
        isBotsSyncing = true
        defer { isBotsSyncing = false }

        do {
            let snap = try await activeClient.fetchBotsSnapshot()
            let previousPendingIDs = knownPendingBotItemIDs
            let wasLoadedBefore = hasLoadedBotsSnapshotOnce
            botsSupported = true
            bots = snap.bots
            botGroups = snap.groups
            botGoals = snap.goals
            botModes = snap.modes
            botConnectorStatus = snap.connectorStatus
            botActiveRuns = snap.activeRuns
            botRepos = snap.repos
            if snap.eventSeq > lastBotsEventSeq {
                lastBotsEventSeq = snap.eventSeq
            }
            let currentPending = allPendingBotItems
            knownPendingBotItemIDs = Set(currentPending.map(\.id))
            hasLoadedBotsSnapshotOnce = true
            if wasLoadedBefore && isLiveMode {
                for ref in currentPending where !previousPendingIDs.contains(ref.id) {
                    notifications.scheduleThreadNotification(
                        id: "cove-bot-item-\(ref.item.id)",
                        threadID: nil,
                        title: "\(ref.bot.name) · #\(ref.item.num)",
                        subtitle: l10n.t("bots.filterNeedsYou"),
                        body: ref.item.title
                    )
                }
            }
            syncLiveActivity()
        } catch CoveRemoteError.botsUnsupported {
            botsSupported = false
            bots = []
            botGroups = []
            botGoals = [:]
            botModes = [:]
            botConnectorStatus = [:]
            botActiveRuns = []
        } catch {
            if !silent {
                showToast(title: l10n.t("bots.toastSyncFail"), subtitle: error.localizedDescription)
            }
        }
    }

    static func botsEventSeq(from frame: CoveSSEFrame) -> UInt64 {
        if frame.seq > 0 { return frame.seq }
        struct SeqPayload: Decodable { let seq: UInt64? }
        if let decoded = try? JSONDecoder().decode(SeqPayload.self, from: frame.data),
           let seq = decoded.seq {
            return seq
        }
        return 0
    }

    func handleBotsSSEFrame(_ frame: CoveSSEFrame) {
        guard frame.event == "bots.changed" || frame.event == "bots.ready" else { return }
        let seq = Self.botsEventSeq(from: frame)
        if frame.event == "bots.ready" && seq < lastBotsEventSeq {
            // Host restarted and reset its monotonic sequence counter.
            lastBotsEventSeq = seq
            scheduleBotsSSESync()
            return
        }
        if seq > 0 && hasLoadedBotsSnapshotOnce && seq <= lastBotsEventSeq {
            return
        }
        if seq > lastBotsEventSeq {
            lastBotsEventSeq = seq
        }
        scheduleBotsSSESync()
    }

    func startBotsSSELoop(_ live: LiveCoveServeClient) {
        botsSSETask?.cancel()
        botsSSETask = Task { [weak self] in
            var backoffMs: UInt64 = 600
            while !Task.isCancelled {
                guard let self else { return }
                do {
                    let stream = live.streamBotsEvents()
                    for try await frame in stream {
                        if Task.isCancelled { break }
                        backoffMs = 600
                        self.handleBotsSSEFrame(frame)
                    }
                } catch CoveRemoteError.botsUnsupported {
                    self.botsSupported = false
                    return
                } catch CoveRemoteError.unauthorized {
                    return
                } catch {
                    // Transient disconnect; back off and retry while paired.
                }
                try? await Task.sleep(for: .milliseconds(backoffMs))
                backoffMs = min(backoffMs * 2, 5000)
            }
        }
    }

    private func scheduleBotsSSESync() {
        pendingBotsSSERefresh = true
        if botsSSESyncTask != nil { return }
        botsSSESyncTask = Task { [weak self] in
            guard let self else { return }
            defer { self.botsSSESyncTask = nil }
            while !Task.isCancelled && self.pendingBotsSSERefresh {
                self.pendingBotsSSERefresh = false
                await self.refreshBotsSnapshot(silent: true)
                if self.pendingBotsSSERefresh {
                    try? await Task.sleep(for: .milliseconds(120))
                }
            }
        }
    }

    // MARK: - Bot CRUD & Settings Actions

    public func createBot(_ draft: BotCreateDraft) async {
        guard let activeClient = client else { return }
        let trimmedName = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedName.isEmpty else { return }
        var clean = draft
        clean.name = trimmedName
        do {
            let created = try await activeClient.createBot(draft: clean)
            withAnimation(CoveMotion.disclosure) {
                if !bots.contains(where: { $0.id == created.id }) {
                    bots.insert(created, at: 0)
                }
            }
            showCreateBotSheet = false
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastCreated"), subtitle: created.name)
            await refreshBotsSnapshot(silent: true)
            openBot(id: created.id)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func deleteBot(id: String) async {
        guard let activeClient = client else { return }
        let name = bot(id: id)?.name ?? id
        do {
            try await activeClient.deleteBot(id: id)
            withAnimation(CoveMotion.disclosure) {
                bots.removeAll { $0.id == id }
                botChatDrafts = botChatDrafts.filter { $0.key.botID != id }
                botWorkerDrafts = botWorkerDrafts.filter { $0.key.botID != id }
                removeBotAttachmentState(forBotID: id)
                if case .bot(let activeID, _, _) = activeBotRoute, activeID == id {
                    activeBotRoute = nil
                }
            }
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastDeleted"), subtitle: name)
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func toggleBotPause(id: String) async {
        guard let activeClient = client else { return }
        do {
            let paused = try await activeClient.toggleBotPause(id: id)
            if let idx = bots.firstIndex(where: { $0.id == id }) {
                bots[idx].paused = paused
            }
            CoveHaptics.selection()
            let titleKey = paused ? "bots.toastPaused" : "bots.toastResumed"
            showToast(title: l10n.t(titleKey), subtitle: bot(id: id)?.name ?? "")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func patchBot(id: String, patch: BotPatchDraft, toastTitle: String? = nil) async {
        guard let activeClient = client else { return }
        do {
            let updated = try await activeClient.patchBot(id: id, patch: patch)
            if let idx = bots.firstIndex(where: { $0.id == id }) {
                bots[idx] = updated
            }
            CoveHaptics.notify(.success)
            if let toastTitle {
                showToast(title: toastTitle, subtitle: updated.name)
            }
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    // MARK: - In-Memory Bot Composer Drafts

    private static let botApprovalDenialIdentifiers: Set<String> = [
        "deny", "denied", "reject", "rejected", "cancel", "cancelled", "canceled", "decline", "declined"
    ]

    static func isBotApprovalDenialDecision(_ decision: String) -> Bool {
        let normalized = decision.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return botApprovalDenialIdentifiers.contains(normalized)
    }

    private static func mergeBotDraft(failedDraft: String, trimmed: String, currentDraft: String) -> String {
        if currentDraft.isEmpty { return failedDraft }
        if currentDraft == failedDraft || currentDraft == trimmed { return currentDraft }
        return "\(trimmed)\n\(currentDraft)"
    }

    public func botChatDraft(botID: String, chatID: String) -> String {
        botChatDrafts[BotLaneKey(botID: botID, laneID: chatID)] ?? ""
    }

    public func setBotChatDraft(_ text: String, botID: String, chatID: String) {
        let key = BotLaneKey(botID: botID, laneID: chatID)
        if text.isEmpty {
            botChatDrafts.removeValue(forKey: key)
        } else {
            botChatDrafts[key] = text
        }
    }

    public func botGroupDraft(groupID: String) -> String {
        botGroupDrafts[groupID] ?? ""
    }

    public func setBotGroupDraft(_ text: String, groupID: String) {
        if text.isEmpty {
            botGroupDrafts.removeValue(forKey: groupID)
        } else {
            botGroupDrafts[groupID] = text
        }
    }

    public func botWorkerDraft(botID: String, workerID: String) -> String {
        botWorkerDrafts[BotLaneKey(botID: botID, laneID: workerID)] ?? ""
    }

    public func setBotWorkerDraft(_ text: String, botID: String, workerID: String) {
        let key = BotLaneKey(botID: botID, laneID: workerID)
        if text.isEmpty {
            botWorkerDrafts.removeValue(forKey: key)
        } else {
            botWorkerDrafts[key] = text
        }
    }

    // MARK: - Bot Chats

    public func createBotChat(botID: String, title: String = "") async -> BotChat? {
        guard let activeClient = client else { return nil }
        do {
            let created = try await activeClient.createBotChat(botID: botID, title: title)
            await refreshBotsSnapshot(silent: true)
            return created
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            return nil
        }
    }

    public func sendBotChatMessage(botID: String, chatID: String, text: String, chips: [ComposerChip] = []) async {
        guard let activeClient = client else { return }
        let lane = BotAttachmentLane.chat(botID: botID, chatID: chatID)
        let uploads = Self.attachmentUploads(from: chips)
        guard supportsBotAttachments || uploads.isEmpty else {
            showToast(title: l10n.t("bots.attach"), subtitle: l10n.t("bots.attachmentsUnsupported"))
            return
        }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty || !uploads.isEmpty else { return }
        let hasAttachments = !uploads.isEmpty
        let optimisticText = trimmed.isEmpty
            ? chips.map { "[\($0.label)]" }.joined(separator: " ")
            : trimmed
        if hasAttachments { botSendingAttachmentLanes.insert(lane) }
        defer { if hasAttachments { botSendingAttachmentLanes.remove(lane) } }

        // Optimistic user turn so mobile chat feels instantaneous.
        let optimisticID = UUID().uuidString
        var appendedOptimistic = false
        if let bIdx = bots.firstIndex(where: { $0.id == botID }),
           let cIdx = bots[bIdx].chats.firstIndex(where: { $0.id == chatID }) {
            bots[bIdx].chats[cIdx].messages.append(
                BotMessage(id: optimisticID, kind: "user", sender: "Owner", text: optimisticText, timeText: l10n.t("common.justNow"))
            )
            appendedOptimistic = true
        }
        do {
            if hasAttachments {
                try await activeClient.sendBotChatMessageAttachments(botID: botID, chatID: chatID, text: trimmed, attachments: uploads)
            } else {
                try await activeClient.sendBotChatMessage(botID: botID, chatID: chatID, text: trimmed)
            }
            await refreshBotsSnapshot(silent: true)
        } catch {
            if appendedOptimistic,
               let bIdx = bots.firstIndex(where: { $0.id == botID }),
               let cIdx = bots[bIdx].chats.firstIndex(where: { $0.id == chatID }) {
                bots[bIdx].chats[cIdx].messages.removeAll { $0.id == optimisticID }
            }
            if bot(id: botID)?.chats.contains(where: { $0.id == chatID }) == true {
                if !trimmed.isEmpty {
                    let existing = botChatDraft(botID: botID, chatID: chatID)
                    setBotChatDraft(Self.mergeBotDraft(failedDraft: text, trimmed: trimmed, currentDraft: existing), botID: botID, chatID: chatID)
                }
                restoreBotChips(chips, to: lane)
            }
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            await refreshBotsSnapshot(silent: true)
        }
    }

    public func cancelBotChat(botID: String, chatID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.cancelBotChat(botID: botID, chatID: chatID)
            CoveHaptics.impact(.medium)
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func resetBotChat(botID: String, chatID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.resetBotChat(botID: botID, chatID: chatID)
            showToast(title: l10n.t("bots.toastChatReset"), subtitle: bot(id: botID)?.name ?? "")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func deleteBotChat(botID: String, chatID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.deleteBotChat(botID: botID, chatID: chatID)
            if let bIdx = bots.firstIndex(where: { $0.id == botID }) {
                bots[bIdx].chats.removeAll { $0.id == chatID }
            }
            botChatDrafts.removeValue(forKey: BotLaneKey(botID: botID, laneID: chatID))
            removeBotAttachmentState(botID: botID, chatID: chatID)
            showToast(title: l10n.t("bots.toastChatDeleted"), subtitle: bot(id: botID)?.name ?? "")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    // MARK: - Bot Workers & Diff

    public func dispatchBotWorker(botID: String, chatID: String, repo: String, prompt: String) async -> BotWorker? {
        guard let activeClient = client else { return nil }
        let trimmed = prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        do {
            let wk = try await activeClient.dispatchBotWorker(botID: botID, chatID: chatID, repo: repo, prompt: trimmed)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastWorkerDispatched"), subtitle: "\(wk.repoName) · \(wk.branch)")
            await refreshBotsSnapshot(silent: true)
            return wk
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            return nil
        }
    }

    public func loadBotWorkerDiff(botID: String, workerID: String) async {
        guard let activeClient = client else { return }
        loadingWorkerDiffIDs.insert(workerID)
        defer { loadingWorkerDiffIDs.remove(workerID) }
        do {
            let files = try await activeClient.fetchBotWorkerDiff(botID: botID, workerID: workerID)
            workerDiffsByID[workerID] = files
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func sendBotWorkerMessage(botID: String, workerID: String, text: String, chips: [ComposerChip] = []) async {
        guard let activeClient = client else { return }
        let lane = BotAttachmentLane.worker(botID: botID, workerID: workerID)
        let uploads = Self.attachmentUploads(from: chips)
        guard supportsBotAttachments || uploads.isEmpty else {
            showToast(title: l10n.t("bots.attach"), subtitle: l10n.t("bots.attachmentsUnsupported"))
            return
        }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty || !uploads.isEmpty else { return }
        let hasAttachments = !uploads.isEmpty
        let optimisticText = trimmed.isEmpty
            ? chips.map { "[\($0.label)]" }.joined(separator: " ")
            : trimmed
        let optimisticID = UUID().uuidString
        var appendedOptimistic = false
        if hasAttachments {
            botSendingAttachmentLanes.insert(lane)
            if let bIdx = bots.firstIndex(where: { $0.id == botID }),
               let wIdx = bots[bIdx].workers.firstIndex(where: { $0.id == workerID }) {
                bots[bIdx].workers[wIdx].messages.append(
                    BotMessage(id: optimisticID, kind: "user", sender: "Owner", text: optimisticText, timeText: l10n.t("common.justNow"))
                )
                appendedOptimistic = true
            }
        }
        defer { if hasAttachments { botSendingAttachmentLanes.remove(lane) } }
        do {
            if hasAttachments {
                try await activeClient.sendBotWorkerMessageAttachments(botID: botID, workerID: workerID, text: trimmed, attachments: uploads)
            } else {
                try await activeClient.sendBotWorkerMessage(botID: botID, workerID: workerID, text: trimmed)
            }
            await refreshBotsSnapshot(silent: true)
        } catch {
            if appendedOptimistic,
               let bIdx = bots.firstIndex(where: { $0.id == botID }),
               let wIdx = bots[bIdx].workers.firstIndex(where: { $0.id == workerID }) {
                bots[bIdx].workers[wIdx].messages.removeAll { $0.id == optimisticID }
            }
            if bot(id: botID)?.workers.contains(where: { $0.id == workerID }) == true {
                if !trimmed.isEmpty {
                    let existing = botWorkerDraft(botID: botID, workerID: workerID)
                    setBotWorkerDraft(Self.mergeBotDraft(failedDraft: text, trimmed: trimmed, currentDraft: existing), botID: botID, workerID: workerID)
                }
                restoreBotChips(chips, to: lane)
            }
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            await refreshBotsSnapshot(silent: true)
        }
    }

    public func cancelBotWorker(botID: String, workerID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.cancelBotWorker(botID: botID, workerID: workerID)
            CoveHaptics.impact(.medium)
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    // MARK: - Needs You Items, Goals, Automations, Memory, Connectors

    public func resolveBotItem(botID: String, itemID: String, decision: String) async {
        guard let activeClient = client else { return }
        let targetItem = bot(id: botID)?.items.first(where: { $0.id == itemID })
        let isDenial = Self.isBotApprovalDenialDecision(decision)
        if requireFaceIDForApprovals && targetItem?.kind == "approval" && !isDenial {
            let ok = await authenticator.authenticate(reason: l10n.t("auth.reasonApproval"))
            guard ok else { return }
        }
        // Snapshot pre-mutation state for explicit rollback on failure.
        let previousResolved = targetItem?.resolved
        let previousStatus = targetItem?.status
        if let bIdx = bots.firstIndex(where: { $0.id == botID }),
           let iIdx = bots[bIdx].items.firstIndex(where: { $0.id == itemID }) {
            withAnimation(CoveMotion.spring) {
                bots[bIdx].items[iIdx].resolved = decision
                bots[bIdx].items[iIdx].status = "closed"
            }
        }
        do {
            try await activeClient.resolveBotItem(botID: botID, itemID: itemID, decision: decision)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastItemResolved"), subtitle: decision)
            syncLiveActivity()
            await refreshBotsSnapshot(silent: true)
        } catch {
            if let previousResolved, let previousStatus,
               let bIdx = bots.firstIndex(where: { $0.id == botID }),
               let iIdx = bots[bIdx].items.firstIndex(where: { $0.id == itemID }) {
                withAnimation(CoveMotion.spring) {
                    bots[bIdx].items[iIdx].resolved = previousResolved
                    bots[bIdx].items[iIdx].status = previousStatus
                }
                syncLiveActivity()
            }
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            await refreshBotsSnapshot(silent: true)
        }
    }

    @discardableResult
    public func changeBotGoal(botID: String, change: BotGoalChange, toastTitle: String? = nil) async -> Bool {
        guard let activeClient = client else { return false }
        do {
            try await activeClient.changeBotGoal(botID: botID, change: change)
            CoveHaptics.selection()
            if let toastTitle {
                showToast(title: toastTitle, subtitle: bot(id: botID)?.name ?? "")
            }
            await refreshBotsSnapshot(silent: true)
            return true
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            return false
        }
    }

    @discardableResult
    public func addBotAutomation(botID: String, draft: BotAutomationDraft) async -> Bool {
        guard let activeClient = client else { return false }
        let cleanTitle = draft.title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanTitle.isEmpty else { return false }
        do {
            _ = try await activeClient.addBotAutomation(botID: botID, draft: draft)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastAutoCreated"), subtitle: cleanTitle)
            await refreshBotsSnapshot(silent: true)
            return true
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            return false
        }
    }

    @discardableResult
    public func updateBotAutomation(botID: String, autoID: String, draft: BotAutomationDraft) async -> Bool {
        guard let activeClient = client else { return false }
        let cleanTitle = draft.title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanTitle.isEmpty else { return false }
        do {
            let updated = try await activeClient.updateBotAutomation(botID: botID, autoID: autoID, draft: draft)
            if let bIdx = bots.firstIndex(where: { $0.id == botID }),
               let aIdx = bots[bIdx].automations.firstIndex(where: { $0.id == autoID }) {
                bots[bIdx].automations[aIdx] = updated
            }
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastAutoUpdated"), subtitle: cleanTitle)
            await refreshBotsSnapshot(silent: true)
            return true
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            return false
        }
    }

    public func deleteBotAutomation(botID: String, autoID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.deleteBotAutomation(botID: botID, autoID: autoID)
            if let bIdx = bots.firstIndex(where: { $0.id == botID }) {
                bots[bIdx].automations.removeAll { $0.id == autoID }
            }
            showToast(title: l10n.t("bots.toastAutoDeleted"), subtitle: bot(id: botID)?.name ?? "")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func toggleBotAutomation(botID: String, autoID: String) async {
        guard let activeClient = client else { return }
        do {
            let enabled = try await activeClient.toggleBotAutomation(botID: botID, autoID: autoID)
            if let bIdx = bots.firstIndex(where: { $0.id == botID }),
               let aIdx = bots[bIdx].automations.firstIndex(where: { $0.id == autoID }) {
                bots[bIdx].automations[aIdx].enabled = enabled
            }
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func runBotAutomation(botID: String, autoID: String, title: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.runBotAutomation(botID: botID, autoID: autoID)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastAutoTriggered"), subtitle: title)
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func addBotMemory(botID: String, fact: String) async {
        guard let activeClient = client else { return }
        let trimmed = fact.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        do {
            _ = try await activeClient.addBotMemory(botID: botID, fact: trimmed)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastMemorySaved"), subtitle: "MEMORY.md")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func updateBotMemory(botID: String, memID: String, fact: String) async {
        guard let activeClient = client else { return }
        let trimmed = fact.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        do {
            try await activeClient.updateBotMemory(botID: botID, memID: memID, fact: trimmed)
            if let bIdx = bots.firstIndex(where: { $0.id == botID }),
               let mIdx = bots[bIdx].memories.firstIndex(where: { $0.id == memID }) {
                bots[bIdx].memories[mIdx].fact = trimmed
            }
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastMemorySaved"), subtitle: "MEMORY.md")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func forgetBotMemory(botID: String, memID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.forgetBotMemory(botID: botID, memID: memID)
            if let bIdx = bots.firstIndex(where: { $0.id == botID }) {
                bots[bIdx].memories.removeAll { $0.id == memID }
            }
            showToast(title: l10n.t("bots.toastMemoryForgotten"), subtitle: "MEMORY.md")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func tidyBotMemory(botID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.tidyBotMemory(botID: botID)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastMemoryTidied"), subtitle: "MEMORY.md")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func undoBotMemoryTidy(botID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.undoBotMemoryTidy(botID: botID)
            showToast(title: l10n.t("bots.toastMemoryUndone"), subtitle: "MEMORY.md")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    @discardableResult
    public func saveBotConnector(botID: String, connector: BotConnector, secret: String) async -> Bool {
        guard let activeClient = client else { return false }
        do {
            try await activeClient.configureBotConnector(botID: botID, connector: connector, secret: secret)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastConnectorSaved"), subtitle: connector.displayName)
            await refreshBotsSnapshot(silent: true)
            return true
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            return false
        }
    }

    public func toggleBotConnector(botID: String, connector: BotConnector) async {
        guard let activeClient = client else { return }
        var updated = connector
        updated.enabled.toggle()
        do {
            try await activeClient.configureBotConnector(botID: botID, connector: updated, secret: "")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func removeBotConnector(botID: String, kind: String, connectorID: String = "") async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.removeBotConnector(botID: botID, kind: kind, connectorID: connectorID)
            CoveHaptics.selection()
            showToast(title: l10n.t("bots.toastConnectorRemoved"), subtitle: kind)
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func allowBlockedBotSender(botID: String, messageID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.allowBlockedBotSender(botID: botID, messageID: messageID)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastSenderAllowed"), subtitle: bot(id: botID)?.name ?? "")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func addBotAllowedUser(botID: String, name: String, userID: String, channel: String = "") async {
        guard let activeClient = client else { return }
        let cleanName = name.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanID = userID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanName.isEmpty || !cleanID.isEmpty else { return }
        let user = BotAllowedUser(
            id: cleanID.isEmpty ? cleanName.lowercased().replacingOccurrences(of: " ", with: "-") : cleanID,
            name: cleanName.isEmpty ? cleanID : cleanName,
            role: "Member",
            source: channel.isEmpty ? "Channels" : channel,
            channel: channel.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        )
        do {
            try await activeClient.addBotAllowedUser(botID: botID, user: user)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastCallerAdded"), subtitle: user.name)
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func keepOnlyBotOwner(botID: String) async {
        guard let activeClient = client else { return }
        do {
            try await activeClient.keepOnlyBotOwner(botID: botID)
            CoveHaptics.selection()
            showToast(title: l10n.t("bots.toastOnlyOwnerKept"), subtitle: bot(id: botID)?.name ?? "")
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func acceptCreateBotOffer(_ offer: BotCreateOffer) async {
        let draft = BotCreateDraft(
            name: offer.name,
            purpose: offer.purpose,
            avatar: offer.avatar.isEmpty ? "otter" : offer.avatar,
            templateID: offer.templateID,
            provider: offer.provider.isEmpty ? .claude : AgentProvider.from(apiID: offer.provider),
            model: offer.model,
            allowedRepos: offer.allowedRepos
        )
        await createBot(draft)
    }

    // MARK: - Multi-Bot Groups

    public func createBotGroup(name: String, memberBotIDs: [String], routingMode: String) async {
        guard let activeClient = client else { return }
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, memberBotIDs.count >= 2 else { return }
        do {
            let grp = try await activeClient.createBotGroup(name: trimmed, memberBotIDs: memberBotIDs, routingMode: routingMode)
            withAnimation(CoveMotion.disclosure) {
                if !botGroups.contains(where: { $0.id == grp.id }) {
                    botGroups.insert(grp, at: 0)
                }
            }
            showCreateGroupSheet = false
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("bots.toastGroupCreated"), subtitle: grp.name)
            await refreshBotsSnapshot(silent: true)
            openBotGroup(id: grp.id)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func deleteBotGroup(id: String) async {
        guard let activeClient = client else { return }
        let name = botGroup(id: id)?.name ?? id
        do {
            try await activeClient.deleteBotGroup(id: id)
            withAnimation(CoveMotion.disclosure) {
                botGroups.removeAll { $0.id == id }
                botGroupDrafts.removeValue(forKey: id)
                removeBotAttachmentState(groupID: id)
                if case .group(let activeID) = activeBotRoute, activeID == id {
                    activeBotRoute = nil
                }
            }
            showToast(title: l10n.t("bots.toastGroupDeleted"), subtitle: name)
            await refreshBotsSnapshot(silent: true)
        } catch {
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
        }
    }

    public func sendBotGroupMessage(groupID: String, text: String, chips: [ComposerChip] = []) async {
        guard let activeClient = client else { return }
        let lane = BotAttachmentLane.group(groupID: groupID)
        let uploads = Self.attachmentUploads(from: chips)
        guard supportsBotAttachments || uploads.isEmpty else {
            showToast(title: l10n.t("bots.attach"), subtitle: l10n.t("bots.attachmentsUnsupported"))
            return
        }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty || !uploads.isEmpty else { return }
        let hasAttachments = !uploads.isEmpty
        let optimisticText = trimmed.isEmpty
            ? chips.map { "[\($0.label)]" }.joined(separator: " ")
            : trimmed
        if hasAttachments { botSendingAttachmentLanes.insert(lane) }
        defer { if hasAttachments { botSendingAttachmentLanes.remove(lane) } }
        let optimisticID = UUID().uuidString
        var appendedOptimistic = false
        if let idx = botGroups.firstIndex(where: { $0.id == groupID }) {
            botGroups[idx].messages.append(
                BotMessage(id: optimisticID, kind: "user", sender: "Owner", text: optimisticText, timeText: l10n.t("common.justNow"))
            )
            appendedOptimistic = true
        }
        do {
            if hasAttachments {
                try await activeClient.sendBotGroupMessageAttachments(groupID: groupID, text: trimmed, attachments: uploads)
            } else {
                try await activeClient.sendBotGroupMessage(groupID: groupID, text: trimmed)
            }
            await refreshBotsSnapshot(silent: true)
        } catch {
            if appendedOptimistic,
               let idx = botGroups.firstIndex(where: { $0.id == groupID }) {
                botGroups[idx].messages.removeAll { $0.id == optimisticID }
            }
            if botGroup(id: groupID) != nil {
                if !trimmed.isEmpty {
                    let existing = botGroupDraft(groupID: groupID)
                    setBotGroupDraft(Self.mergeBotDraft(failedDraft: text, trimmed: trimmed, currentDraft: existing), groupID: groupID)
                }
                restoreBotChips(chips, to: lane)
            }
            showToast(title: l10n.t("bots.toastActionFail"), subtitle: error.localizedDescription)
            await refreshBotsSnapshot(silent: true)
        }
    }
}
