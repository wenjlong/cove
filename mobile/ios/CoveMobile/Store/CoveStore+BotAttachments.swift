import Foundation
import SwiftUI
import UIKit

extension CoveStore {
    // MARK: - Capability Gating

    /// Bot attachment picking/upload UI is only offered when the host advertises `bot_attachments`.
    public var supportsBotAttachments: Bool {
        host?.supportsBotAttachments == true
    }

    // MARK: - Per-Lane Attachment Chips

    public func botChips(for lane: BotAttachmentLane) -> [ComposerChip] {
        botAttachmentChips[lane] ?? []
    }

    public func isSendingBotAttachment(lane: BotAttachmentLane) -> Bool {
        botSendingAttachmentLanes.contains(lane)
    }

    @discardableResult
    public func addBotAttachment(lane: BotAttachmentLane, name: String, data: Data, isImage: Bool) -> Bool {
        guard supportsBotAttachments else {
            showToast(title: l10n.t("bots.attach"), subtitle: l10n.t("bots.attachmentsUnsupported"))
            return false
        }
        let uploads = botChips(for: lane).compactMap(\.attachmentData)
        guard !data.isEmpty, uploads.count < 10,
              data.count + uploads.reduce(0, { $0 + $1.count }) <= ComposerChip.maxAttachmentBytes else {
            showToast(title: l10n.t("bots.attach"), subtitle: l10n.t("bots.attachmentLimit"))
            return false
        }
        var list = botAttachmentChips[lane] ?? []
        guard !list.contains(where: { $0.label == name && $0.attachmentData == data }) else { return true }
        list.append(ComposerChip(
            label: name,
            kind: isImage ? .image : .file,
            attachmentData: data,
            attachmentThreadID: nil
        ))
        withAnimation(CoveMotion.chip) {
            botAttachmentChips[lane] = list
        }
        return true
    }

    public func removeBotChip(id: String, from lane: BotAttachmentLane) {
        withAnimation(CoveMotion.chip) {
            guard var list = botAttachmentChips[lane] else { return }
            list.removeAll { $0.id == id }
            if list.isEmpty {
                botAttachmentChips.removeValue(forKey: lane)
            } else {
                botAttachmentChips[lane] = list
            }
        }
    }

    public func clearBotChips(for lane: BotAttachmentLane) {
        botAttachmentChips.removeValue(forKey: lane)
    }

    func resetBotAttachmentStateForHostChange() {
        botAttachmentChips = [:]
        botSendingAttachmentLanes = []
    }

    func removeBotAttachmentState(forBotID botID: String) {
        let matches: (BotAttachmentLane) -> Bool = { lane in
            switch lane {
            case .chat(let id, _), .worker(let id, _): return id == botID
            case .group: return false
            }
        }
        botAttachmentChips = botAttachmentChips.filter { !matches($0.key) }
        botSendingAttachmentLanes = botSendingAttachmentLanes.filter { !matches($0) }
    }

    func removeBotAttachmentState(botID: String, chatID: String) {
        let lane = BotAttachmentLane.chat(botID: botID, chatID: chatID)
        botAttachmentChips.removeValue(forKey: lane)
        botSendingAttachmentLanes.remove(lane)
    }

    func removeBotAttachmentState(groupID: String) {
        let lane = BotAttachmentLane.group(groupID: groupID)
        botAttachmentChips.removeValue(forKey: lane)
        botSendingAttachmentLanes.remove(lane)
    }

    static func attachmentUploads(from chips: [ComposerChip]) -> [BotAttachmentUpload] {
        chips.compactMap { chip in
            chip.attachmentData.map { BotAttachmentUpload(name: chip.label, data: $0) }
        }
    }

    /// Restores unsent chips after a failed attachment send, preserving anything typed/picked meanwhile.
    func restoreBotChips(_ chips: [ComposerChip], to lane: BotAttachmentLane) {
        let restorable = chips.filter { $0.attachmentData != nil }
        guard !restorable.isEmpty else { return }
        var existing = botAttachmentChips[lane] ?? []
        let existingIDs = Set(existing.map(\.id))
        let existingPayloads = Set(existing.compactMap(\.attachmentData))
        let restored = restorable.filter { chip in
            if existingIDs.contains(chip.id) { return false }
            if let data = chip.attachmentData, existingPayloads.contains(data) { return false }
            return true
        }
        guard !restored.isEmpty else { return }
        existing.insert(contentsOf: restored, at: 0)
        botAttachmentChips[lane] = existing
    }

    // MARK: - Image Cache & Downloads (reuses ChatImageCache + QuickLook)

    private func botAttachmentCacheKey(botScope: String, messageID: String, attachment: BotAttachment) -> String {
        ChatImageCache.cacheKey(
            threadID: botScope,
            messageID: messageID,
            image: attachment.asChatImage(idPrefix: "att")
        )
    }

    public func cachedBotAttachmentImage(botScope: String, messageID: String, attachment: BotAttachment) -> UIImage? {
        imageCache.cachedImage(forKey: botAttachmentCacheKey(botScope: botScope, messageID: messageID, attachment: attachment))
    }

    public func loadBotAttachmentImage(botScope: String, messageID: String, attachment: BotAttachment) async -> UIImage? {
        guard let live = client as? LiveCoveServeClient, !attachment.url.isEmpty else { return nil }
        let key = botAttachmentCacheKey(botScope: botScope, messageID: messageID, attachment: attachment)
        let urlString = attachment.url
        return await imageCache.loadImage(forKey: key) {
            try await live.fetchBotAttachmentData(urlString: urlString, maxBytes: 10 * 1024 * 1024)
        }
    }

    public func downloadBotAttachment(messageID: String, attachment: BotAttachment) async throws -> URL {
        guard let live = client as? LiveCoveServeClient else {
            throw CoveRemoteError.notConnected
        }
        return try await live.downloadBotAttachment(
            urlString: attachment.url,
            name: attachment.name,
            size: attachment.size,
            cacheKey: "\(messageID):\(attachment.index):\(attachment.url)"
        )
    }
}
