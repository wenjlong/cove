import Foundation
import SwiftUI
import UIKit

/// Thread-scoped file browser and monospaced editor backed by
/// `GET/PUT /api/v1/threads/{id}/file`, surfacing binary/truncated/read-only states
/// and soft-control `control_conflict` errors.
struct ThreadFileBrowserSheet: View {
    @Bindable var store: CoveStore
    let threadID: String

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var currentPath: String = ""
    @State private var entries: [ThreadFileEntry] = []
    @State private var isLoading = false
    @State private var errorMessage: String? = nil
    @State private var openedFile: OpenedThreadFile? = nil
    @State private var openingPath: String? = nil

    private struct OpenedThreadFile: Identifiable {
        let id: String
        let content: ThreadFileContent
    }

    init(store: CoveStore, threadID: String) {
        self.store = store
        self.threadID = threadID
    }

    private var breadcrumb: String {
        currentPath.isEmpty ? "/" : "/" + currentPath
    }

    private var parentPath: String? {
        guard !currentPath.isEmpty else { return nil }
        let parts = currentPath.split(separator: "/").map(String.init)
        guard parts.count > 1 else { return "" }
        return parts.dropLast().joined(separator: "/")
    }

    var body: some View {
        VStack(spacing: 0) {
            header

            if let openedFile {
                ThreadFileEditorView(store: store, threadID: threadID, file: openedFile.content)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                fileList
            }
        }
        .background(pal.background.ignoresSafeArea())
        .task {
            if entries.isEmpty && openedFile == nil {
                await reload()
            }
        }
    }

    private var header: some View {
        HStack(spacing: 10) {
            Button {
                if openedFile != nil {
                    openedFile = nil
                } else {
                    dismiss()
                }
            } label: {
                Image(systemName: openedFile == nil ? "xmark" : "chevron.left")
                    .font(.system(size: 13, weight: .bold))
                    .foregroundStyle(pal.textSecondary)
                    .frame(width: 34, height: 34)
                    .background(Circle().fill(pal.surfaceMuted))
            }
            .buttonStyle(.plain)
            .accessibilityLabel(openedFile == nil ? l10n.t("common.close") : l10n.t("detail.back"))

            VStack(alignment: .leading, spacing: 1.5) {
                Text(openedFile == nil ? l10n.t("files.title") : URL(fileURLWithPath: openedFile?.content.path ?? "").lastPathComponent)
                    .font(.system(size: 17, weight: .bold))
                    .foregroundStyle(pal.text)
                    .lineLimit(1)
                Text(openedFile?.content.path ?? breadcrumb)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(pal.textMuted)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }

            Spacer(minLength: 6)

            if openedFile == nil {
                Button {
                    Task { await reload() }
                } label: {
                    Group {
                        if isLoading {
                            CoveSpinner(size: 13, lineWidth: 1.8)
                                .foregroundStyle(pal.textSecondary)
                        } else {
                            Image(systemName: "arrow.clockwise")
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(pal.textSecondary)
                        }
                    }
                    .frame(width: 34, height: 34)
                    .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
                .disabled(isLoading)
                .accessibilityLabel(l10n.t("files.refresh"))
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 16)
        .padding(.bottom, 12)
        .overlay(alignment: .bottom) {
            Rectangle().fill(pal.borderSubtle).frame(height: 1)
        }
    }

    private var fileList: some View {
        Group {
            if isLoading && entries.isEmpty {
                VStack(spacing: 10) {
                    Spacer()
                    ProgressView()
                    Text(l10n.t("files.loading"))
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let errorMessage, entries.isEmpty {
                VStack(spacing: 12) {
                    Spacer()
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 28, weight: .light))
                        .foregroundStyle(pal.warning)
                    Text(l10n.t("files.loadFailed"))
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(pal.text)
                    Text(errorMessage)
                        .font(.system(size: 12.5))
                        .foregroundStyle(pal.textSecondary)
                        .multilineTextAlignment(.center)
                    CoveSecondaryButton(l10n.t("common.retry")) {
                        Task { await reload() }
                    }
                    .frame(width: 140)
                    Spacer()
                }
                .padding(.horizontal, 24)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView(showsIndicators: false) {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        if let errorMessage {
                            HStack(spacing: 6) {
                                Image(systemName: "exclamationmark.triangle.fill")
                                    .font(.system(size: 12))
                                Text(errorMessage)
                                    .font(.system(size: 12))
                                    .lineLimit(2)
                            }
                            .foregroundStyle(pal.danger)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 9)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(RoundedRectangle(cornerRadius: 11, style: .continuous).fill(pal.dangerBg))
                            .padding(.horizontal, 14)
                            .padding(.top, 10)
                        }

                        if let parentPath {
                            Button {
                                navigate(to: parentPath)
                            } label: {
                                row(icon: "arrow.up.left", iconColor: pal.textSecondary, title: l10n.t("files.up"), subtitle: nil, trailing: nil)
                            }
                            .buttonStyle(.plain)
                            Rectangle().fill(pal.borderSubtle).frame(height: 1).padding(.horizontal, 14)
                        }

                        if entries.isEmpty {
                            VStack(spacing: 8) {
                                Image(systemName: "folder")
                                    .font(.system(size: 28, weight: .light))
                                    .foregroundStyle(pal.textMuted)
                                Text(l10n.t("files.empty"))
                                    .font(.system(size: 13))
                                    .foregroundStyle(pal.textMuted)
                            }
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 44)
                        } else {
                            ForEach(Array(entries.enumerated()), id: \.element.id) { idx, entry in
                                Button {
                                    if entry.isDir {
                                        navigate(to: entry.path)
                                    } else {
                                        open(entry)
                                    }
                                } label: {
                                    row(
                                        icon: entry.symbolName,
                                        iconColor: entry.isDir ? pal.warning : pal.textSecondary,
                                        title: entry.name,
                                        subtitle: entry.formattedSize,
                                        trailing: entry.isDir ? "chevron.right" : nil,
                                        loading: openingPath == entry.path
                                    )
                                }
                                .buttonStyle(.plain)
                                .disabled(openingPath != nil)
                                if idx < entries.count - 1 {
                                    Rectangle().fill(pal.borderSubtle).frame(height: 1).padding(.horizontal, 14)
                                }
                            }
                        }
                    }
                    .padding(.bottom, 24)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
    }

    private func row(icon: String, iconColor: Color, title: String, subtitle: String?, trailing: String?, loading: Bool = false) -> some View {
        HStack(spacing: 10) {
            Image(systemName: icon)
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(iconColor)
                .frame(width: 24)
            VStack(alignment: .leading, spacing: 1.5) {
                Text(title)
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(pal.text)
                    .lineLimit(1)
                    .truncationMode(.middle)
                if let subtitle, !subtitle.isEmpty {
                    Text(subtitle)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                }
            }
            Spacer(minLength: 6)
            if loading {
                CoveSpinner(size: 13, lineWidth: 1.6)
                    .foregroundStyle(pal.textSecondary)
            } else if let trailing {
                Image(systemName: trailing)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 11)
        .contentShape(Rectangle())
    }

    private func navigate(to path: String) {
        currentPath = path
        entries = []
        errorMessage = nil
        Task { await reload() }
    }

    private func reload() async {
        isLoading = true
        defer { isLoading = false }
        do {
            let list = try await store.loadThreadFiles(threadID: threadID, path: currentPath)
            entries = list
            errorMessage = nil
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func open(_ entry: ThreadFileEntry) {
        guard openingPath == nil else { return }
        openingPath = entry.path
        errorMessage = nil
        Task {
            defer { openingPath = nil }
            do {
                let content = try await store.readThreadFile(threadID: threadID, path: entry.path)
                openedFile = OpenedThreadFile(id: content.path.isEmpty ? entry.path : content.path, content: content)
            } catch {
                errorMessage = error.localizedDescription
                store.showToast(title: l10n.t("files.readFailed"), subtitle: error.localizedDescription)
            }
        }
    }
}

private struct ThreadFileEditorView: View {
    @Bindable var store: CoveStore
    let threadID: String
    let file: ThreadFileContent

    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n
    @State private var draft: String
    @State private var baseline: String
    @State private var isSaving = false
    @State private var errorMessage: String? = nil

    init(store: CoveStore, threadID: String, file: ThreadFileContent) {
        self.store = store
        self.threadID = threadID
        self.file = file
        _draft = State(initialValue: file.content)
        _baseline = State(initialValue: file.content)
    }

    private var isDirty: Bool {
        draft != baseline
    }

    var body: some View {
        VStack(spacing: 0) {
            if let notice = noticeText {
                noticeBanner(notice)
                    .padding(.horizontal, 14)
                    .padding(.top, 10)
            }
            if let errorMessage {
                HStack(spacing: 6) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 12))
                    Text(errorMessage)
                        .font(.system(size: 12))
                        .fixedSize(horizontal: false, vertical: true)
                    Spacer(minLength: 0)
                }
                .foregroundStyle(pal.danger)
                .padding(.horizontal, 12)
                .padding(.vertical, 9)
                .background(RoundedRectangle(cornerRadius: 11, style: .continuous).fill(pal.dangerBg))
                .padding(.horizontal, 14)
                .padding(.top, 10)
            }

            if file.binary {
                VStack(spacing: 10) {
                    Spacer()
                    Image(systemName: "doc.zipper")
                        .font(.system(size: 30, weight: .light))
                        .foregroundStyle(pal.textMuted)
                    Text(l10n.t("files.binaryNotice"))
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textSecondary)
                        .multilineTextAlignment(.center)
                    if file.size > 0 {
                        Text(ByteCountFormatter.string(fromByteCount: file.size, countStyle: .file))
                            .font(.system(size: 11.5, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                    }
                    Spacer()
                }
                .padding(.horizontal, 24)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if file.isEditable {
                TextEditor(text: $draft)
                    .font(.system(size: 13, design: .monospaced))
                    .foregroundStyle(pal.text)
                    .scrollContentBackground(.hidden)
                    .background(pal.background)
                    .padding(.horizontal, 8)
                    .padding(.top, 6)
                    .autocorrectionDisabled()
                    .textInputAutocapitalization(.never)
            } else {
                ScrollView([.vertical, .horizontal], showsIndicators: true) {
                    Text(draft.isEmpty ? " " : draft)
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(pal.text)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: true, vertical: true)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(12)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }

            if file.isEditable {
                HStack(spacing: 10) {
                    if isDirty {
                        Text(l10n.t("files.unsavedChanges"))
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(pal.warning)
                    }
                    Spacer()
                    CovePrimaryButton(
                        isSaving ? l10n.t("files.saving") : l10n.t("files.save"),
                        systemImage: "square.and.arrow.down"
                    ) {
                        save()
                    }
                    .disabled(!isDirty || isSaving)
                    .opacity((!isDirty || isSaving) ? 0.45 : 1)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
                .background(pal.surface)
                .overlay(alignment: .top) {
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                }
            }
        }
    }

    private var noticeText: String? {
        if file.binary { return l10n.t("files.binaryNotice") }
        if file.truncated { return l10n.t("files.truncatedNotice") }
        if file.readOnly { return l10n.t("files.readOnlyNotice") }
        return nil
    }

    private func noticeBanner(_ text: String) -> some View {
        HStack(alignment: .top, spacing: 8) {
            Image(systemName: "info.circle.fill")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(pal.warning)
            Text(text)
                .font(.system(size: 11.5))
                .foregroundStyle(pal.textSecondary)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 11)
        .padding(.vertical, 9)
        .background(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .fill(pal.warningBg)
                .overlay(
                    RoundedRectangle(cornerRadius: 11, style: .continuous)
                        .strokeBorder(pal.warning.opacity(0.28), lineWidth: 1)
                )
        )
    }

    private func save() {
        guard file.isEditable, isDirty, !isSaving else { return }
        let content = draft
        isSaving = true
        errorMessage = nil
        Task {
            let result = await store.saveThreadFile(threadID: threadID, path: file.path, content: content)
            isSaving = false
            switch result {
            case .success:
                baseline = content
            case .failure(let error):
                errorMessage = error.localizedDescription
            }
        }
    }
}
