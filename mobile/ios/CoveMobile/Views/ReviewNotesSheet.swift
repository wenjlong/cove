import Foundation
import SwiftUI

/// Review notes CRUD sheet backed by `POST/DELETE /api/v1/threads/{id}/review-notes`
/// and hydrated from `Thread.review_notes`.
struct ReviewNotesSheet: View {
    @Bindable var store: CoveStore
    let threadID: String

    @Environment(\.dismiss) private var dismiss
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n

    @State private var showEditor = false
    @State private var editingNote: ReviewNote? = nil
    @State private var noteText = ""
    @State private var pathText = ""
    @State private var startText = "1"
    @State private var endText = "1"
    @State private var isSaving = false
    @State private var errorMessage: String? = nil
    @State private var pendingDelete: ReviewNote? = nil

    init(store: CoveStore, threadID: String) {
        self.store = store
        self.threadID = threadID
    }

    private var thread: AgentThread? {
        store.thread(id: threadID)
    }

    private var notes: [ReviewNote] {
        thread?.reviewNotes ?? []
    }

    var body: some View {
        VStack(spacing: 0) {
            header

            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 12) {
                    if let errorMessage {
                        HStack(alignment: .top, spacing: 6) {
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
                    }

                    if showEditor {
                        editorCard
                    }

                    if notes.isEmpty && !showEditor {
                        VStack(spacing: 8) {
                            Image(systemName: "note.text")
                                .font(.system(size: 28, weight: .light))
                                .foregroundStyle(pal.textMuted)
                            Text(l10n.t("notes.empty"))
                                .font(.system(size: 13))
                                .foregroundStyle(pal.textMuted)
                        }
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 44)
                    } else {
                        ForEach(notes) { note in
                            noteCard(note)
                        }
                    }
                }
                .padding(16)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .background(pal.background.ignoresSafeArea())
        .alert(
            l10n.t("notes.deleteConfirmTitle"),
            isPresented: Binding(
                get: { pendingDelete != nil },
                set: { if !$0 { pendingDelete = nil } }
            )
        ) {
            Button(l10n.t("common.cancel"), role: .cancel) {
                pendingDelete = nil
            }
            if let note = pendingDelete {
                Button(l10n.t("notes.delete"), role: .destructive) {
                    let noteID = note.id
                    pendingDelete = nil
                    Task { await delete(noteID: noteID) }
                }
            }
        } message: {
            Text(l10n.t("notes.deleteConfirmDesc"))
        }
    }

    private var header: some View {
        HStack(spacing: 10) {
            Button {
                dismiss()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 13, weight: .bold))
                    .foregroundStyle(pal.textSecondary)
                    .frame(width: 34, height: 34)
                    .background(Circle().fill(pal.surfaceMuted))
            }
            .buttonStyle(.plain)
            .accessibilityLabel(l10n.t("common.close"))

            VStack(alignment: .leading, spacing: 1.5) {
                Text(l10n.t("notes.title"))
                    .font(.system(size: 17, weight: .bold))
                    .foregroundStyle(pal.text)
                if let thread {
                    Text("\(thread.repoName) · \(thread.branch)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                }
            }

            Spacer(minLength: 6)

            Button {
                beginAdd()
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "plus")
                        .font(.system(size: 11.5, weight: .bold))
                    Text(l10n.t("notes.add"))
                        .font(.system(size: 12, weight: .semibold))
                }
                .foregroundStyle(pal.primaryText)
                .padding(.horizontal, 11)
                .frame(height: 32)
                .background(Capsule().fill(pal.primaryBg))
            }
            .buttonStyle(CovePressButtonStyle(pressedScale: 0.95))
            .disabled(isSaving)
            .accessibilityLabel(l10n.t("notes.add"))
        }
        .padding(.horizontal, 16)
        .padding(.top, 16)
        .padding(.bottom, 12)
        .overlay(alignment: .bottom) {
            Rectangle().fill(pal.borderSubtle).frame(height: 1)
        }
    }

    private var editorCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text(l10n.t(editingNote == nil ? "notes.add" : "notes.edit"))
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(pal.text)

            VStack(alignment: .leading, spacing: 4) {
                Text(l10n.t("notes.path"))
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
                TextField(l10n.t("notes.pathPlaceholder"), text: $pathText)
                    .font(.system(size: 12.5, design: .monospaced))
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .foregroundStyle(pal.text)
                    .padding(.horizontal, 11)
                    .frame(height: 38)
                    .background(
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .fill(pal.background)
                            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                    )
            }

            HStack(spacing: 10) {
                VStack(alignment: .leading, spacing: 4) {
                    Text(l10n.t("notes.startLine"))
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(pal.textMuted)
                    TextField("1", text: $startText)
                        .keyboardType(.numberPad)
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(pal.text)
                        .padding(.horizontal, 11)
                        .frame(height: 38)
                        .background(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .fill(pal.background)
                                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                        )
                }
                VStack(alignment: .leading, spacing: 4) {
                    Text(l10n.t("notes.endLine"))
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(pal.textMuted)
                    TextField("1", text: $endText)
                        .keyboardType(.numberPad)
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(pal.text)
                        .padding(.horizontal, 11)
                        .frame(height: 38)
                        .background(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .fill(pal.background)
                                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                        )
                }
            }

            VStack(alignment: .leading, spacing: 4) {
                Text(l10n.t("notes.placeholder"))
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
                TextField(l10n.t("notes.placeholder"), text: $noteText, axis: .vertical)
                    .lineLimit(3...6)
                    .font(.system(size: 13.5))
                    .foregroundStyle(pal.text)
                    .padding(.horizontal, 11)
                    .padding(.vertical, 9)
                    .background(
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .fill(pal.background)
                            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(pal.borderSubtle, lineWidth: 1))
                    )
            }

            HStack(spacing: 10) {
                CoveSecondaryButton(l10n.t("common.cancel")) {
                    showEditor = false
                    editingNote = nil
                    errorMessage = nil
                }
                .disabled(isSaving)
                CovePrimaryButton(isSaving ? l10n.t("files.saving") : l10n.t("notes.save")) {
                    submit()
                }
                .disabled(isSaving)
                .opacity(isSaving ? 0.5 : 1)
            }
        }
        .padding(14)
        .background(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .fill(pal.surface)
                .overlay(RoundedRectangle(cornerRadius: 16, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
        )
    }

    private func noteCard(_ note: ReviewNote) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: "note.text")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(pal.textSecondary)
                Text(note.anchor.path.isEmpty ? "—" : note.anchor.path)
                    .font(.system(size: 11.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(pal.text)
                    .lineLimit(1)
                    .truncationMode(.middle)
                Text(lineLabel(note))
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(pal.textMuted)
                Spacer(minLength: 4)
                if note.resolved {
                    Text(l10n.t("notes.resolvedBadge"))
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(pal.success)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Capsule().fill(pal.successBg))
                }
            }

            Text(note.text)
                .font(.system(size: 13.5))
                .foregroundStyle(pal.text)
                .frame(maxWidth: .infinity, alignment: .leading)

            HStack(spacing: 12) {
                Button {
                    Task { await toggleResolved(note) }
                } label: {
                    Text(l10n.t(note.resolved ? "notes.reopen" : "notes.resolve"))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(note.resolved ? pal.textSecondary : pal.success)
                }
                .buttonStyle(.plain)
                .disabled(isSaving)

                Button {
                    beginEdit(note)
                } label: {
                    Text(l10n.t("notes.edit"))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(pal.textSecondary)
                }
                .buttonStyle(.plain)
                .disabled(isSaving)

                Spacer(minLength: 4)

                Button {
                    pendingDelete = note
                } label: {
                    Image(systemName: "trash")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(pal.danger)
                        .frame(width: 28, height: 28)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isSaving)
                .accessibilityLabel(l10n.t("notes.delete"))
            }
        }
        .padding(13)
        .background(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .fill(pal.surface)
                .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(pal.border, lineWidth: 1))
        )
    }

    private func lineLabel(_ note: ReviewNote) -> String {
        let start = max(note.anchor.start, note.anchor.end)
        let end = max(note.anchor.start, note.anchor.end)
        if note.anchor.end > note.anchor.start, note.anchor.start > 0 {
            return l10n.tf("notes.lines", ["start": "\(note.anchor.start)", "end": "\(note.anchor.end)"])
        }
        return l10n.tf("notes.line", ["line": "\(start > 0 ? start : end)"])
    }

    private func beginAdd() {
        editingNote = nil
        noteText = ""
        pathText = defaultPath()
        startText = "1"
        endText = "1"
        errorMessage = nil
        showEditor = true
    }

    private func beginEdit(_ note: ReviewNote) {
        editingNote = note
        noteText = note.text
        pathText = note.anchor.path
        let start = max(note.anchor.start, 1)
        startText = "\(start)"
        endText = "\(max(note.anchor.end, start))"
        errorMessage = nil
        showEditor = true
    }

    private func defaultPath() -> String {
        if let selected = thread.flatMap({ store.selectedDiffFile(for: $0) })?.path, !selected.isEmpty {
            return selected
        }
        return thread?.diffs.first?.path ?? ""
    }

    private func submit() {
        guard !isSaving else { return }
        let trimmedPath = pathText.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedText = noteText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedPath.isEmpty else {
            errorMessage = l10n.t("notes.pathRequired")
            return
        }
        guard !trimmedText.isEmpty else {
            errorMessage = l10n.t("notes.textRequired")
            return
        }
        guard let start = Int(startText.trimmingCharacters(in: .whitespacesAndNewlines)), start > 0,
              let rawEnd = Int(endText.trimmingCharacters(in: .whitespacesAndNewlines)), rawEnd > 0 else {
            errorMessage = l10n.t("notes.invalidLines")
            return
        }
        let end = max(rawEnd, start)
        var anchor = editingNote?.anchor ?? ReviewNoteAnchor()
        anchor.path = trimmedPath
        anchor.start = start
        anchor.end = end
        let note = ReviewNote(
            id: editingNote?.id ?? "",
            anchor: anchor,
            text: trimmedText,
            resolved: editingNote?.resolved ?? false
        )
        errorMessage = nil
        isSaving = true
        Task {
            let result = await store.upsertReviewNote(threadID: threadID, note: note)
            isSaving = false
            switch result {
            case .success:
                showEditor = false
                editingNote = nil
                noteText = ""
            case .failure(let error):
                errorMessage = error.localizedDescription
            }
        }
    }

    private func toggleResolved(_ note: ReviewNote) async {
        guard !isSaving else { return }
        var updated = note
        updated.resolved.toggle()
        errorMessage = nil
        isSaving = true
        let result = await store.upsertReviewNote(threadID: threadID, note: updated)
        isSaving = false
        if case .failure(let error) = result {
            errorMessage = error.localizedDescription
        }
    }

    private func delete(noteID: String) async {
        guard !isSaving else { return }
        errorMessage = nil
        isSaving = true
        let result = await store.deleteReviewNote(threadID: threadID, noteID: noteID)
        isSaving = false
        if case .failure(let error) = result {
            errorMessage = error.localizedDescription
        }
    }
}
