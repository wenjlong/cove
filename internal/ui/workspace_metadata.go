package coveui

import (
	"context"
	"slices"

	"cove/internal/config"
	"cove/internal/core"
)

// ensureSeamThread makes sure the thread view is addressable through the
// workspace mutation seam. Demo Fixtures stay in the UI-local adapter; real
// threads are adopted into the Workspace Engine on first use.
func (a *App) ensureSeamThread(t *Thread) error {
	if a == nil || t == nil || t.ID == "" {
		return core.ErrThreadNotFound
	}
	ws := a.workspaceAdapter()
	if ws.HasThread(t.ID) {
		if a.engineBackedThread(t) {
			a.ensureEngine()
		}
		return nil
	}
	if ws.ownsDemoRepo(t.RepoID) || !ws.engineAvailable() && !a.engineBackedThread(t) {
		_, err := ws.RegisterThread(context.Background(), initialThreadRecord(a, t, true))
		return err
	}
	if !ws.engineAvailable() && t.RepoID == "" && a.Runner == nil && !a.usingBackgroundClient() && a.hasOnlyDemoRepos() {
		_, err := ws.RegisterThread(context.Background(), initialThreadRecord(a, t, true))
		return err
	}
	_, err := a.ensureEngineThread(t)
	return err
}

func (a *App) mutateThreadThroughSeam(t *Thread, fn func(context.Context, workspaceMutator, string) (core.Thread, error)) (core.Thread, bool) {
	if err := a.ensureSeamThread(t); err != nil {
		a.reportMutationFailure(t, err)
		return core.Thread{}, false
	}
	var updated core.Thread
	var err error
	a.muteEngineEcho(func() {
		updated, err = fn(context.Background(), a.workspaceMutator(), t.ID)
	})
	if err != nil {
		a.reportMutationFailure(t, err)
		return core.Thread{}, false
	}
	a.markThreadViewSynced(t.ID)
	return updated, true
}

func (a *App) mutateMessageThroughSeam(t *Thread, msg *Message, fn func(context.Context, workspaceMutator, string, string) (core.Message, error)) (core.Message, bool) {
	if t == nil || msg == nil || msg.ID == "" {
		a.reportMutationFailure(t, core.ErrMessageNotFound)
		return core.Message{}, false
	}
	if err := a.ensureSeamThread(t); err != nil {
		a.reportMutationFailure(t, err)
		return core.Message{}, false
	}
	var updated core.Message
	var err error
	a.muteEngineEcho(func() {
		updated, err = fn(context.Background(), a.workspaceMutator(), t.ID, msg.ID)
	})
	if err != nil {
		a.reportMutationFailure(t, err)
		return core.Message{}, false
	}
	a.markThreadViewSynced(t.ID)
	return updated, true
}

func (a *App) applyThreadMetadataToView(t *Thread, updated core.Thread) {
	if t != nil {
		t.Branch = updated.Branch
		t.ReviewNotes = slices.Clone(updated.ReviewNotes)
	}
	if cur := a.threadByID(t.ID); cur != nil && cur != t {
		cur.Branch = updated.Branch
		cur.ReviewNotes = slices.Clone(updated.ReviewNotes)
	}
}

func (a *App) applyMessageMetadataToView(t *Thread, msg *Message, updated core.Message) {
	target := msg
	if cur := threadMessageByID(a.threadByID(t.ID), msg.ID); cur != nil {
		target = cur
	}
	if target == nil {
		return
	}
	target.CI = slices.Clone(updated.CI)
	if updated.CreatedPR != nil {
		target.CreatedPR = &PRBadge{
			Repo: updated.CreatedPR.Repo, Number: updated.CreatedPR.Number,
			Title: updated.CreatedPR.Title, URL: updated.CreatedPR.URL,
		}
	} else {
		target.CreatedPR = nil
	}
	if target != msg {
		msg.CI = slices.Clone(updated.CI)
		if updated.CreatedPR != nil {
			msg.CreatedPR = &PRBadge{
				Repo: updated.CreatedPR.Repo, Number: updated.CreatedPR.Number,
				Title: updated.CreatedPR.Title, URL: updated.CreatedPR.URL,
			}
		} else {
			msg.CreatedPR = nil
		}
	}
}

func (a *App) setThreadBranchCanonical(t *Thread, branch string) bool {
	updated, ok := a.mutateThreadThroughSeam(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadBranch(ctx, id, branch)
	})
	if !ok {
		return false
	}
	a.applyThreadMetadataToView(t, updated)
	return true
}

func (a *App) setThreadWorktreeCanonical(t *Thread, worktreePath string) bool {
	updated, ok := a.mutateThreadThroughSeam(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadWorktree(ctx, id, worktreePath)
	})
	if !ok {
		return false
	}
	if t != nil {
		t.WorktreePath = updated.WorktreePath
	}
	if cur := a.threadByID(t.ID); cur != nil && cur != t {
		cur.WorktreePath = updated.WorktreePath
	}
	return true
}

func (a *App) setThreadImportedDirCanonical(t *Thread, dir string) bool {
	updated, ok := a.mutateThreadThroughSeam(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadImportedDir(ctx, id, dir)
	})
	if !ok {
		return false
	}
	if t != nil {
		t.ImportedDir = cloneStringPtr(updated.ImportedDir)
	}
	if cur := a.threadByID(t.ID); cur != nil && cur != t {
		cur.ImportedDir = cloneStringPtr(updated.ImportedDir)
	}
	return true
}

func cloneStringPtr(in *string) *string {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}

func (a *App) setThreadPullRequestCanonical(t *Thread, url, number string) bool {
	_, ok := a.mutateThreadThroughSeam(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadPullRequest(ctx, id, url, number)
	})
	return ok
}

func (a *App) setThreadReviewNotesCanonical(t *Thread, notes []config.SavedReviewNote) bool {
	updated, ok := a.mutateThreadThroughSeam(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadReviewNotes(ctx, id, notes)
	})
	if !ok {
		return false
	}
	if t != nil {
		t.ReviewNotes = slices.Clone(updated.ReviewNotes)
	}
	if cur := a.threadByID(t.ID); cur != nil && cur != t {
		cur.ReviewNotes = slices.Clone(updated.ReviewNotes)
	}
	a.markDiff()
	return true
}

func coreDiffFilesFromViewFiles(files []*DiffFile) []core.DiffFile {
	if len(files) == 0 {
		return nil
	}
	out := make([]core.DiffFile, 0, len(files))
	for _, f := range files {
		if f == nil || f.Path == "" {
			continue
		}
		out = append(out, core.DiffFile{
			ID: f.Path, Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind,
			Added: f.Added, Deleted: f.Deleted,
		})
	}
	return out
}

func coreDiffFilesFromInlineBlock(block *InlineDiffBlock) []core.DiffFile {
	if block == nil {
		return nil
	}
	return coreDiffFilesFromViewFiles(block.Files)
}

func (a *App) setThreadDiffsCanonical(t *Thread, files []*DiffFile) bool {
	_, ok := a.mutateThreadThroughSeam(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadDiffs(ctx, id, coreDiffFilesFromViewFiles(files))
	})
	return ok
}

func (a *App) setMessageChangedFilesCanonical(t *Thread, msg *Message, files []core.DiffFile) bool {
	_, ok := a.mutateMessageThroughSeam(t, msg, func(ctx context.Context, ws workspaceMutator, threadID, messageID string) (core.Message, error) {
		return ws.SetMessageChangedFiles(ctx, threadID, messageID, files)
	})
	return ok
}

func (a *App) recordMessageCIWatchCanonical(t *Thread, msg *Message, watch config.SavedCI) bool {
	updated, ok := a.mutateMessageThroughSeam(t, msg, func(ctx context.Context, ws workspaceMutator, threadID, messageID string) (core.Message, error) {
		return ws.RecordMessageCIWatch(ctx, threadID, messageID, watch)
	})
	if !ok {
		return false
	}
	target := msg
	if cur := threadMessageByID(a.threadByID(t.ID), msg.ID); cur != nil {
		target = cur
	}
	if target != nil {
		target.CI = slices.Clone(updated.CI)
	}
	if target != msg {
		msg.CI = slices.Clone(updated.CI)
	}
	return true
}

func savedPRBadgeFromView(pr *PRBadge) *config.SavedPRBadge {
	if pr == nil {
		return nil
	}
	return &config.SavedPRBadge{Repo: pr.Repo, Number: pr.Number, Title: pr.Title, URL: pr.URL}
}

func (a *App) setMessageCreatedPRCanonical(t *Thread, msg *Message, pr *PRBadge) bool {
	updated, ok := a.mutateMessageThroughSeam(t, msg, func(ctx context.Context, ws workspaceMutator, threadID, messageID string) (core.Message, error) {
		return ws.SetMessageCreatedPR(ctx, threadID, messageID, savedPRBadgeFromView(pr))
	})
	if !ok {
		return false
	}
	a.applyMessageMetadataToView(t, msg, updated)
	return true
}

func savedApprovalsFromCards(cards []*ApprovalCard, override *ApprovalCard, overrideOutcome string) []config.SavedApproval {
	out := make([]config.SavedApproval, 0, len(cards))
	for _, card := range cards {
		if card == nil {
			continue
		}
		decision := ""
		if card == override {
			decision = overrideOutcome
		} else {
			switch card.State {
			case ApprovalApproved:
				decision = "approved"
			case ApprovalDenied:
				decision = "denied"
			case ApprovalCancelled:
				decision = "cancelled"
			}
		}
		if decision == "" {
			continue
		}
		out = append(out, config.SavedApproval{ToolID: card.ToolID, Headline: card.Headline, Decision: decision})
	}
	return out
}

func savedApprovalsFromMessage(m *Message) []config.SavedApproval {
	if m == nil {
		return nil
	}
	return savedApprovalsFromCards(m.Approvals, nil, "")
}

func (a *App) setMessageApprovalsCanonical(t *Thread, msg *Message, approvals []config.SavedApproval) bool {
	_, ok := a.mutateMessageThroughSeam(t, msg, func(ctx context.Context, ws workspaceMutator, threadID, messageID string) (core.Message, error) {
		return ws.SetMessageApprovals(ctx, threadID, messageID, approvals)
	})
	return ok
}

// persistResolvedApprovalHistory writes resolved approval cards back into the
// canonical message history so decisions made by any client survive reload.
func (a *App) persistResolvedApprovalHistory(th *Thread) {
	if a == nil || th == nil {
		return
	}
	targets := make([]*Message, 0, len(th.Messages))
	for _, m := range th.Messages {
		if m != nil && m.ID != "" {
			targets = append(targets, m)
		}
	}
	for _, msg := range targets {
		history := savedApprovalsFromMessage(msg)
		if len(history) == 0 {
			continue
		}
		a.setMessageApprovalsCanonical(th, msg, history)
	}
}
