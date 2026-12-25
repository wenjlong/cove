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
	if !a.workspaceReader().HasThread(t.ID) {
		return core.ErrThreadNotFound
	}
	if a.workspaceAdapter().engineOwnsThread(t.ID) {
		a.ensureEngine()
	}
	return nil
}

// runThreadMutation ensures the thread is addressable through the seam and
// invokes one typed semantic thread mutation.
func (a *App) runThreadMutation(t *Thread, fn func(context.Context, workspaceMutator, string) (core.Thread, error)) (core.Thread, error) {
	if a == nil || t == nil || t.ID == "" {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if err := a.ensureSeamThread(t); err != nil {
		return core.Thread{}, err
	}
	return fn(context.Background(), a.workspaceMutator(), t.ID)
}

// mutateThreadThroughSeam reports semantic mutation failures through the
// shared feedback helper before returning handled=false.
func (a *App) mutateThreadThroughSeam(t *Thread, fn func(context.Context, workspaceMutator, string) (core.Thread, error)) (core.Thread, bool) {
	updated, err := a.runThreadMutation(t, fn)
	if err != nil {
		a.reportMutationFailure(t, err)
		return core.Thread{}, false
	}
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
	updated, err := fn(context.Background(), a.workspaceMutator(), t.ID, msg.ID)
	if err != nil {
		a.reportMutationFailure(t, err)
		return core.Message{}, false
	}
	return updated, true
}

// threadViewMirrors returns the distinct transient views sharing thread ID:
// the caller's view and, when different, the currently resolved view.
func (a *App) threadViewMirrors(t *Thread) []*Thread {
	if t == nil {
		return nil
	}
	views := []*Thread{t}
	if cur := a.threadByID(t.ID); cur != nil && cur != t {
		views = append(views, cur)
	}
	return views
}

func applyThreadMetadataToView(t *Thread, updated core.Thread) {
	if t == nil {
		return
	}
	t.Branch = updated.Branch
	t.ReviewNotes = slices.Clone(updated.ReviewNotes)
}

// applyThreadMetadataToView mirrors committed branch and review-note metadata
// onto the caller's transient view and the currently resolved view.
func (a *App) applyThreadMetadataToView(t *Thread, updated core.Thread) {
	for _, view := range a.threadViewMirrors(t) {
		applyThreadMetadataToView(view, updated)
	}
}

func applyCIMetadataToView(target, original *Message, updated core.Message) {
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
	if original != nil && target != original {
		applyCIMetadataToView(original, nil, updated)
	}
}

func (a *App) applyMessageMetadataToView(t *Thread, msg *Message, updated core.Message) {
	if msg == nil {
		return
	}
	target := msg
	if t != nil {
		if cur := threadMessageByID(a.threadByID(t.ID), msg.ID); cur != nil {
			target = cur
		}
	}
	applyCIMetadataToView(target, msg, updated)
}

// mutateThreadView runs one typed thread mutation, preserves the existing
// mutation-failure feedback path, and mirrors the committed result onto the
// caller's view and sibling transient view.
func (a *App) mutateThreadView(t *Thread, fn func(context.Context, workspaceMutator, string) (core.Thread, error), apply func(*Thread, core.Thread)) (core.Thread, bool) {
	updated, ok := a.mutateThreadThroughSeam(t, fn)
	if !ok {
		return core.Thread{}, false
	}
	for _, view := range a.threadViewMirrors(t) {
		if apply != nil {
			apply(view, updated)
		}
	}
	return updated, true
}

func (a *App) setThreadBranchCanonical(t *Thread, branch string) bool {
	_, ok := a.mutateThreadView(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadBranch(ctx, id, branch)
	}, func(view *Thread, updated core.Thread) {
		view.Branch = updated.Branch
		view.ReviewNotes = slices.Clone(updated.ReviewNotes)
	})
	return ok
}

func (a *App) setThreadWorktreeCanonical(t *Thread, worktreePath string) bool {
	_, ok := a.mutateThreadView(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadWorktree(ctx, id, worktreePath)
	}, func(view *Thread, updated core.Thread) {
		view.WorktreePath = updated.WorktreePath
	})
	return ok
}

func (a *App) setThreadImportedDirCanonical(t *Thread, dir string) bool {
	_, ok := a.mutateThreadView(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadImportedDir(ctx, id, dir)
	}, func(view *Thread, updated core.Thread) {
		view.ImportedDir = cloneStringPtr(updated.ImportedDir)
	})
	return ok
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
	_, ok := a.mutateThreadView(t, func(ctx context.Context, ws workspaceMutator, id string) (core.Thread, error) {
		return ws.SetThreadReviewNotes(ctx, id, notes)
	}, func(view *Thread, updated core.Thread) {
		view.ReviewNotes = slices.Clone(updated.ReviewNotes)
	})
	if !ok {
		return false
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
	a.applyMessageMetadataToView(t, msg, updated)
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
