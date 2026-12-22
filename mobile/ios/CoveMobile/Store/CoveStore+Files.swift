import Foundation
import SwiftUI

extension CoveStore {
    // MARK: - Thread File Browser / Editor

    public func loadThreadFiles(threadID: String, path: String) async throws -> [ThreadFileEntry] {
        guard let activeClient = client else { throw CoveRemoteError.notConnected }
        return try await activeClient.listThreadFiles(threadID: threadID, path: path)
    }

    public func readThreadFile(threadID: String, path: String) async throws -> ThreadFileContent {
        guard let activeClient = client else { throw CoveRemoteError.notConnected }
        return try await activeClient.readThreadFile(threadID: threadID, path: path)
    }

    @discardableResult
    public func saveThreadFile(threadID: String, path: String, content: String) async -> Result<Void, Error> {
        guard let activeClient = client else {
            let error = CoveRemoteError.notConnected
            showToast(title: l10n.t("files.saveFailed"), subtitle: error.localizedDescription)
            return .failure(error)
        }
        do {
            try await activeClient.writeThreadFile(threadID: threadID, path: path, content: content)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("files.savedTitle"), subtitle: l10n.tf("files.savedDesc", ["path": path]))
            await loadThreadDetailIfLive(id: threadID)
            return .success(())
        } catch {
            showToast(title: l10n.t("files.saveFailed"), subtitle: error.localizedDescription)
            return .failure(error)
        }
    }

    // MARK: - Review Notes CRUD

    @discardableResult
    public func upsertReviewNote(threadID: String, note: ReviewNote) async -> Result<[ReviewNote], Error> {
        guard let activeClient = client else {
            return .failure(CoveRemoteError.notConnected)
        }
        do {
            let notes = try await activeClient.upsertReviewNote(threadID: threadID, note: note)
            applyReviewNotes(notes, threadID: threadID)
            CoveHaptics.notify(.success)
            showToast(title: l10n.t("notes.createdTitle"), subtitle: note.anchor.path)
            return .success(notes)
        } catch {
            showToast(title: l10n.t("notes.actionFailed"), subtitle: error.localizedDescription)
            return .failure(error)
        }
    }

    @discardableResult
    public func deleteReviewNote(threadID: String, noteID: String) async -> Result<[ReviewNote], Error> {
        guard let activeClient = client else {
            return .failure(CoveRemoteError.notConnected)
        }
        do {
            let notes = try await activeClient.deleteReviewNote(threadID: threadID, noteID: noteID)
            applyReviewNotes(notes, threadID: threadID)
            CoveHaptics.selection()
            showToast(title: l10n.t("notes.deletedTitle"), subtitle: "")
            return .success(notes)
        } catch {
            showToast(title: l10n.t("notes.actionFailed"), subtitle: error.localizedDescription)
            return .failure(error)
        }
    }

    func applyReviewNotes(_ notes: [ReviewNote], threadID: String) {
        guard let idx = threads.firstIndex(where: { $0.id == threadID }) else { return }
        threads[idx].reviewNotes = notes
    }
}
