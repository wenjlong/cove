import Foundation
import SwiftUI

/// Reusable attachment/deliverable strip for Bot chats, groups, and workers.
/// Reuses `ChatImageCache`/`ChatImagePreview` for images and `CoveChatFileCard` +
/// `CoveQuickLookPreview`/`CoveActivityShareSheet` for files, gated by host capability at picker time.
struct BotMessageAttachmentsView: View {
    @Bindable var store: CoveStore
    let botScope: String
    let messageID: String
    let attachments: [BotAttachment]

    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n
    @State private var previewFileItem: PreviewedFileItem? = nil
    @State private var shareFileItem: PreviewedFileItem? = nil
    @State private var downloadingIDs: Set<String> = []
    @State private var errorMessage: String? = nil

    init(store: CoveStore, botScope: String, messageID: String, attachments: [BotAttachment]) {
        self.store = store
        self.botScope = botScope
        self.messageID = messageID
        self.attachments = attachments
    }

    var body: some View {
        if !attachments.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                let images = attachments.filter(\.isImage)
                if !images.isEmpty {
                    ForEach(images) { attachment in
                        let chatImage = attachment.asChatImage(idPrefix: "att")
                        ChatImagePreview(
                            image: chatImage,
                            cacheKey: ChatImageCache.cacheKey(
                                threadID: botScope,
                                messageID: messageID,
                                image: chatImage
                            ),
                            cache: store.imageCache
                        ) {
                            await store.loadBotAttachmentImage(
                                botScope: botScope,
                                messageID: messageID,
                                attachment: attachment
                            )
                        }
                    }
                }
                let files = attachments.filter { !$0.isImage }
                if !files.isEmpty {
                    VStack(alignment: .leading, spacing: 6) {
                        ForEach(files) { attachment in
                            CoveChatFileCard(
                                file: attachment.asChatFile(idPrefix: "\(messageID)-att"),
                                isDownloading: downloadingIDs.contains(attachment.id),
                                onPreview: { openAttachment(attachment, shareOnly: false) },
                                onDownload: { openAttachment(attachment, shareOnly: true) }
                            )
                        }
                    }
                }
            }
            .sheet(item: $previewFileItem) { item in
                CoveQuickLookPreview(url: item.url)
                    .ignoresSafeArea()
            }
            .sheet(item: $shareFileItem) { item in
                CoveActivityShareSheet(url: item.url)
                    .presentationDetents([.medium, .large])
            }
            .alert(
                l10n.t("file.download"),
                isPresented: Binding(
                    get: { errorMessage != nil },
                    set: { if !$0 { errorMessage = nil } }
                )
            ) {
                Button(l10n.t("common.ok"), role: .cancel) { errorMessage = nil }
            } message: {
                Text(errorMessage ?? "")
            }
        }
    }

    private func openAttachment(_ attachment: BotAttachment, shareOnly: Bool) {
        guard !downloadingIDs.contains(attachment.id) else { return }
        downloadingIDs.insert(attachment.id)
        Task {
            defer { downloadingIDs.remove(attachment.id) }
            do {
                let localURL = try await store.downloadBotAttachment(messageID: messageID, attachment: attachment)
                if shareOnly {
                    shareFileItem = PreviewedFileItem(url: localURL)
                } else {
                    previewFileItem = PreviewedFileItem(url: localURL)
                }
            } catch {
                errorMessage = l10n.tf("bots.downloadAttachmentFailed", ["name": attachment.name])
            }
        }
    }
}

/// Horizontal row of pending Bot composer attachment chips for one lane.
struct BotAttachmentChipsRow: View {
    @Bindable var store: CoveStore
    let lane: BotAttachmentLane
    @Environment(\.covePalette) private var pal

    init(store: CoveStore, lane: BotAttachmentLane) {
        self.store = store
        self.lane = lane
    }

    var body: some View {
        let chips = store.botChips(for: lane)
        if !chips.isEmpty {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(chips) { chip in
                        CoveRemovableChip(chip: chip) {
                            store.removeBotChip(id: chip.id, from: lane)
                        }
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}
