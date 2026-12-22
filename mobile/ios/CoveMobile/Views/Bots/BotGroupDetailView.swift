import CoreTransferable
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers
#if canImport(UIKit)
import UIKit
#endif

/// Multi-bot collaborative group room with `@mention` quick pills, interactive `@` picker,
/// and coordinator / mention routing visibility.
public struct BotGroupDetailView: View {
    @Bindable var store: CoveStore
    public let groupID: String

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var showMentionPicker: Bool = false
    @State private var confirmDelete: Bool = false
    @State private var showPhotoPicker = false
    @State private var showFilePicker = false
    @State private var selectedPhoto: PhotosPickerItem? = nil
    @State private var loadingAttachment = false

    public init(store: CoveStore, groupID: String) {
        self.store = store
        self.groupID = groupID
    }

    private var group: BotGroup? {
        store.botGroup(id: groupID)
    }

    public var body: some View {
        Group {
            if let group {
                let members = group.memberBotIDs.compactMap { store.bot(id: $0) }
                let modeLabel = group.replyMode == "mention"
                    ? l10n.t("bots.groupModeMention")
                    : l10n.tf("bots.groupModeCoordinator", ["name": store.bot(id: group.replyMode)?.name ?? ""])

                VStack(spacing: 0) {
                    // Header
                    HStack(spacing: 8) {
                        Button {
                            dismiss()
                        } label: {
                            Image(systemName: "chevron.left")
                                .font(.system(size: 18, weight: .semibold))
                                .foregroundStyle(pal.text)
                                .frame(width: 34, height: 34)
                        }
                        .buttonStyle(CovePressButtonStyle(pressedScale: 0.92))

                        VStack(alignment: .leading, spacing: 1.5) {
                            Text(group.name)
                                .font(.system(size: 15.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                                .lineLimit(1)
                            Text("\(l10n.tf("bots.groupMembersCount", ["count": "\(members.count)"])) · \(modeLabel)")
                                .font(.system(size: 11, design: .monospaced))
                                .foregroundStyle(pal.textMuted)
                                .lineLimit(1)
                        }

                        Spacer()

                        Button {
                            confirmDelete = true
                        } label: {
                            Image(systemName: "trash")
                                .font(.system(size: 14, weight: .medium))
                                .foregroundStyle(pal.textSecondary)
                                .frame(width: 34, height: 34)
                                .background(
                                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                                        .fill(pal.surface)
                                        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                                )
                        }
                        .buttonStyle(.plain)
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(pal.background)
                    .overlay(alignment: .bottom) {
                        Rectangle().fill(pal.borderSubtle).frame(height: 1)
                    }

                    CoveConnectionBanner(state: store.connectionState) {
                        Task { await store.reconnectNow() }
                    }

                    // Member @mention quick strip
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(members) { member in
                                Button {
                                    insertMention(member.name)
                                } label: {
                                    HStack(spacing: 5) {
                                        BotMascotAvatarView(avatarSpec: member.avatar, size: 20)
                                        Text("@\(member.name)")
                                            .font(.system(size: 11.5, weight: .medium))
                                            .foregroundStyle(pal.text)
                                    }
                                    .padding(.leading, 4)
                                    .padding(.trailing, 9)
                                    .frame(height: 28)
                                    .background(
                                        Capsule()
                                            .fill(pal.surface)
                                            .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                                    )
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.horizontal, 14)
                        .padding(.vertical, 8)
                    }
                    .background(pal.stage)
                    .overlay(alignment: .bottom) {
                        Rectangle().fill(pal.borderSubtle).frame(height: 1)
                    }

                    // Messages
                    ScrollViewReader { proxy in
                        ScrollView(showsIndicators: false) {
                            VStack(alignment: .leading, spacing: 14) {
                                ForEach(group.messages) { msg in
                                    if msg.kind == "user" {
                                        VStack(alignment: .trailing, spacing: 5) {
                                            if !msg.text.isEmpty {
                                                Text(msg.text)
                                                    .font(.system(size: 14))
                                                    .foregroundStyle(pal.text)
                                                    .padding(.horizontal, 13)
                                                    .padding(.vertical, 10)
                                                    .background(
                                                        RoundedRectangle(cornerRadius: 18, style: .continuous)
                                                            .fill(pal.surfaceMuted)
                                                            .overlay(RoundedRectangle(cornerRadius: 18, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                                                    )
                                                    .contextMenu {
                                                        Button {
                                                            UIPasteboard.general.string = msg.text
                                                            store.showToast(title: l10n.t("bots.copied"), subtitle: "")
                                                        } label: {
                                                            Label(l10n.t("bots.copyMessage"), systemImage: "doc.on.doc")
                                                        }
                                                    }
                                            }
                                            if !msg.attachments.isEmpty {
                                                BotMessageAttachmentsView(
                                                    store: store,
                                                    botScope: "bot:group:\(group.id)",
                                                    messageID: msg.id,
                                                    attachments: msg.attachments
                                                )
                                            }
                                        }
                                        .frame(maxWidth: .infinity, alignment: .trailing)
                                    } else {
                                        let senderBot = store.bot(id: msg.botID) ?? members.first
                                        VStack(alignment: .leading, spacing: 6) {
                                            HStack(spacing: 7) {
                                                if let senderBot {
                                                    BotMascotAvatarView(avatarSpec: senderBot.avatar, size: 24)
                                                    Text(senderBot.name)
                                                        .font(.system(size: 12.5, weight: .semibold))
                                                        .foregroundStyle(pal.text)
                                                    Text(senderBot.providerEnum.displayName)
                                                        .font(.system(size: 10, weight: .semibold))
                                                        .foregroundStyle(pal.textSecondary)
                                                        .padding(.horizontal, 6)
                                                        .padding(.vertical, 2)
                                                        .background(Capsule().fill(pal.surfaceMuted))
                                                }
                                                if !msg.timeText.isEmpty {
                                                    Text(msg.timeText)
                                                        .font(.system(size: 10.5, design: .monospaced))
                                                        .foregroundStyle(pal.textMuted)
                                                }
                                            }
                                            if msg.streaming && msg.text.isEmpty {
                                                HStack(spacing: 6) {
                                                    CoveSpinner(size: 12, lineWidth: 1.5)
                                                    Text(l10n.t("detail.working"))
                                                        .font(.system(size: 12.5))
                                                        .foregroundStyle(pal.textMuted)
                                                }
                                            } else if msg.failed {
                                                Text(msg.text)
                                                    .font(.system(size: 13.5))
                                                    .foregroundStyle(pal.danger)
                                                    .padding(10)
                                                    .frame(maxWidth: .infinity, alignment: .leading)
                                                    .background(
                                                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                                                            .fill(pal.dangerBg)
                                                            .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(pal.danger.opacity(0.45), lineWidth: 1))
                                                    )
                                            } else {
                                                CoveMarkdownView(msg.text, baseFontSize: 14)
                                            }
                                            if !msg.attachments.isEmpty {
                                                BotMessageAttachmentsView(
                                                    store: store,
                                                    botScope: "bot:group:\(group.id)",
                                                    messageID: msg.id,
                                                    attachments: msg.attachments
                                                )
                                            }
                                        }
                                        .contextMenu {
                                            if !msg.text.isEmpty {
                                                Button {
                                                    UIPasteboard.general.string = msg.text
                                                    store.showToast(title: l10n.t("bots.copied"), subtitle: "")
                                                } label: {
                                                    Label(l10n.t("bots.copyMessage"), systemImage: "doc.on.doc")
                                                }
                                            }
                                        }
                                    }
                                }
                                Color.clear.frame(height: 12).id("group-bottom")
                            }
                            .padding(.horizontal, 14)
                            .padding(.top, 14)
                        }
                        .scrollDismissesKeyboard(.interactively)
                        .background(pal.background)
                        .onAppear {
                            proxy.scrollTo("group-bottom", anchor: .bottom)
                        }
                        .onChange(of: group.messages.count) { _, _ in
                            withAnimation(CoveMotion.panel) {
                                proxy.scrollTo("group-bottom", anchor: .bottom)
                            }
                        }
                    }

                    // Mention Popover + Composer
                    VStack(spacing: 0) {
                        if showMentionPicker && !members.isEmpty {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(l10n.t("bots.pickMention"))
                                    .font(.system(size: 10.5, weight: .semibold))
                                    .foregroundStyle(pal.textMuted)
                                    .padding(.horizontal, 10)
                                    .padding(.top, 6)
                                ForEach(members) { member in
                                    Button {
                                        insertMention(member.name)
                                    } label: {
                                        HStack(spacing: 9) {
                                            BotMascotAvatarView(avatarSpec: member.avatar, size: 26)
                                            VStack(alignment: .leading, spacing: 1) {
                                                Text(member.name)
                                                    .font(.system(size: 13, weight: .semibold))
                                                    .foregroundStyle(pal.text)
                                                if !member.purpose.isEmpty {
                                                    Text(member.purpose)
                                                        .font(.system(size: 11))
                                                        .foregroundStyle(pal.textMuted)
                                                        .lineLimit(1)
                                                }
                                            }
                                            Spacer()
                                        }
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 7)
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                            .padding(.bottom, 6)
                            .background(
                                RoundedRectangle(cornerRadius: 14, style: .continuous)
                                    .fill(pal.surface)
                                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                            )
                            .padding(.horizontal, 12)
                            .padding(.bottom, 6)
                        }

                        VStack(spacing: 6) {
                            let lane = BotAttachmentLane.group(groupID: group.id)
                            let chips = store.botChips(for: lane)
                            let sendingAttachment = store.isSendingBotAttachment(lane: lane)
                            let supportsAttachments = store.supportsBotAttachments
                            let hasUploads = chips.contains { $0.attachmentData != nil }
                            if supportsAttachments {
                                BotAttachmentChipsRow(store: store, lane: lane)
                            }
                            TextField(
                                l10n.t("bots.groupComposerPlaceholder"),
                                text: Binding(
                                    get: { store.botGroupDraft(groupID: group.id) },
                                    set: { store.setBotGroupDraft($0, groupID: group.id) }
                                ),
                                axis: .vertical
                            )
                                .font(.system(size: 14))
                                .foregroundStyle(pal.text)
                                .lineLimit(1...4)
                                .onChange(of: store.botGroupDraft(groupID: group.id)) { _, val in
                                    showMentionPicker = val.hasSuffix("@")
                                }

                            HStack(spacing: 6) {
                                if supportsAttachments {
                                    Menu {
                                        Button(l10n.t("bots.attachPhotos"), systemImage: "photo") {
                                            showPhotoPicker = true
                                        }
                                        Button(l10n.t("bots.attachFiles"), systemImage: "folder") {
                                            showFilePicker = true
                                        }
                                    } label: {
                                        Group {
                                            if loadingAttachment {
                                                ProgressView().controlSize(.small)
                                            } else {
                                                Image(systemName: "paperclip")
                                                    .font(.system(size: 14, weight: .medium))
                                            }
                                        }
                                        .foregroundStyle(pal.textSecondary)
                                        .frame(width: 26, height: 26)
                                    }
                                    .buttonStyle(.plain)
                                    .disabled(loadingAttachment || sendingAttachment)
                                    .accessibilityLabel(l10n.t("bots.attach"))
                                }
                                Button {
                                    showMentionPicker.toggle()
                                } label: {
                                    Text("@ \(l10n.t("bots.mentionBtn"))")
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(pal.textSecondary)
                                        .padding(.horizontal, 9)
                                        .frame(height: 26)
                                        .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(pal.surfaceMuted))
                                }
                                .buttonStyle(.plain)

                                Spacer()

                                if sendingAttachment {
                                    ProgressView()
                                        .controlSize(.small)
                                        .frame(width: 30, height: 30)
                                        .accessibilityLabel(l10n.t("detail.send"))
                                } else {
                                    let currentDraft = store.botGroupDraft(groupID: group.id)
                                    let canSend = (!currentDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || hasUploads)
                                        && !loadingAttachment && !sendingAttachment
                                    Button {
                                        let text = currentDraft
                                        let pendingChips = store.botChips(for: lane)
                                        store.setBotGroupDraft("", groupID: group.id)
                                        store.clearBotChips(for: lane)
                                        showMentionPicker = false
                                        Task { await store.sendBotGroupMessage(groupID: group.id, text: text, chips: pendingChips) }
                                    } label: {
                                        Image(systemName: "arrow.up")
                                            .font(.system(size: 13, weight: .bold))
                                            .foregroundStyle(pal.primaryText)
                                            .frame(width: 30, height: 30)
                                            .background(Circle().fill(pal.primaryBg.opacity(canSend ? 1 : 0.35)))
                                    }
                                    .disabled(!canSend)
                                    .buttonStyle(.plain)
                                }
                            }
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 9)
                        .background(
                            RoundedRectangle(cornerRadius: 20, style: .continuous)
                                .fill(pal.surface)
                                .overlay(RoundedRectangle(cornerRadius: 20, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
                        )
                        .padding(.horizontal, 12)
                        .padding(.vertical, 9)
                    }
                    .background(pal.background)
                    .overlay(alignment: .top) {
                        Rectangle().fill(pal.borderSubtle).frame(height: 1)
                    }
                }
                .background(pal.background.ignoresSafeArea())
                .alert(l10n.tf("bots.deleteGroupConfirmTitle", ["name": group.name]), isPresented: $confirmDelete) {
                    Button(l10n.t("common.cancel"), role: .cancel) {}
                    Button(l10n.t("inbox.delete"), role: .destructive) {
                        Task { await store.deleteBotGroup(id: group.id) }
                    }
                }
            } else {
                ContentUnavailableView(l10n.t("bots.notFound"), systemImage: "person.3")
            }
        }
        .enableNativePopGesture()
        .toolbar(.hidden, for: .navigationBar)
        .photosPicker(isPresented: $showPhotoPicker, selection: $selectedPhoto, matching: .images, preferredItemEncoding: .compatible)
        .onChange(of: selectedPhoto) { _, item in
            guard let item else { return }
            importBotAttachment {
                guard let photo = try await item.loadTransferable(type: PickedAttachment.self) else {
                    throw CocoaError(.fileReadUnknown)
                }
                return photo
            }
            selectedPhoto = nil
        }
        .fileImporter(isPresented: $showFilePicker, allowedContentTypes: [.item]) { result in
            importBotAttachment {
                let url = try result.get()
                return try await Task.detached {
                    let scoped = url.startAccessingSecurityScopedResource()
                    defer { if scoped { url.stopAccessingSecurityScopedResource() } }
                    return try PickedAttachment.read(url)
                }.value
            }
        }
    }

    private func importBotAttachment(_ load: @escaping () async throws -> PickedAttachment) {
        guard store.supportsBotAttachments, store.botGroup(id: groupID) != nil else { return }
        let lane = BotAttachmentLane.group(groupID: groupID)
        loadingAttachment = true
        Task {
            defer { loadingAttachment = false }
            do {
                let item = try await load()
                guard store.botGroup(id: groupID) != nil else { return }
                store.addBotAttachment(lane: lane, name: item.name, data: item.data, isImage: item.isImage)
            } catch {
                let key = (error as? CocoaError)?.code == .fileReadTooLarge
                    ? "bots.attachmentLimit" : "bots.attachmentReadFailed"
                store.showToast(title: l10n.t("bots.attach"), subtitle: l10n.t(key))
            }
        }
    }

    private func insertMention(_ name: String) {
        var draft = store.botGroupDraft(groupID: groupID)
        if draft.hasSuffix("@") {
            draft += "\(name) "
        } else {
            let prefix = draft.isEmpty || draft.hasSuffix(" ") ? "" : " "
            draft += "\(prefix)@\(name) "
        }
        store.setBotGroupDraft(draft, groupID: groupID)
        showMentionPicker = false
    }
}
