package core

import (
	"errors"
	"slices"

	"cove/internal/config"
	"cove/internal/harness"
)

// persistFailure marks an error caused by writing Engine state so callers can
// distinguish it from provider/turn errors and roll back outer mutations.
type persistFailure struct{ err error }

func (p persistFailure) Error() string { return p.err.Error() }
func (p persistFailure) Unwrap() error { return p.err }

func wrapPersistFailure(err error) error {
	if err == nil {
		return nil
	}
	var existing persistFailure
	if errors.As(err, &existing) {
		return err
	}
	return persistFailure{err: err}
}

// enginePersistSnapshot captures persistence bookkeeping so a failed save can
// restore the last committed state without leaking dirty/prune markers.
type enginePersistSnapshot struct {
	prefs config.Preferences
	dirty map[string]bool
	prune bool
}

func (e *Engine) snapshotPersistLocked() enginePersistSnapshot {
	dirty := make(map[string]bool, len(e.dirtyThreads))
	for id, dirtyFlag := range e.dirtyThreads {
		dirty[id] = dirtyFlag
	}
	return enginePersistSnapshot{prefs: e.prefs, dirty: dirty, prune: e.prunePending}
}

func (e *Engine) restorePersistLocked(snap enginePersistSnapshot) {
	e.prefs = snap.prefs
	e.dirtyThreads = snap.dirty
	e.prunePending = snap.prune
}

// rewriteThreadMessagesBestEffortLocked restores the persisted transcript
// file after a commit rollback when the transcript write succeeded but the
// index write failed.
func (e *Engine) rewriteThreadMessagesBestEffortLocked(th *Thread) {
	if th == nil || e.saveDelegate != nil || e.prefsPath == "" {
		return
	}
	if err := config.SaveThreadMessages(e.prefsPath, th.ID, e.savedThreadMessagesLocked(th)); err == nil {
		delete(e.dirtyThreads, th.ID)
	}
}

// commitThreadLocked persists one thread mutation (transcript first when it
// changed, then the workspace index). On failure the thread and persistence
// bookkeeping are restored and the error is returned before any event publish.
func (e *Engine) commitThreadLocked(th *Thread, prev Thread, transcriptChanged bool) error {
	if th == nil {
		return ErrThreadNotFound
	}
	snap := e.snapshotPersistLocked()
	if transcriptChanged {
		if err := e.persistThreadMessagesLocked(th); err != nil {
			*th = prev
			e.restorePersistLocked(snap)
			return wrapPersistFailure(err)
		}
	}
	if err := e.persistLocked(); err != nil {
		*th = prev
		e.restorePersistLocked(snap)
		if transcriptChanged {
			e.rewriteThreadMessagesBestEffortLocked(th)
		}
		return wrapPersistFailure(err)
	}
	return nil
}

func cloneToolCalls(in []ToolCall) []ToolCall {
	if in == nil {
		return nil
	}
	out := make([]ToolCall, len(in))
	for i, tool := range in {
		out[i] = tool
		out[i].Images = slices.Clone(tool.Images)
		if tool.ExitCode != nil {
			code := *tool.ExitCode
			out[i].ExitCode = &code
		}
	}
	return out
}

func cloneTimelineEntries(in []TimelineEntry) []TimelineEntry {
	if in == nil {
		return nil
	}
	out := make([]TimelineEntry, len(in))
	for i, entry := range in {
		out[i] = entry
		out[i].Tools = cloneToolCalls(entry.Tools)
	}
	return out
}

func cloneMessageForRollback(m Message) Message {
	cp := cloneNotificationMessage(m)
	cp.Timeline = cloneTimelineEntries(m.Timeline)
	cp.activities = cloneToolCalls(m.activities)
	cp.QuotedFiles = slices.Clone(m.QuotedFiles)
	cp.StagedAttachments = slices.Clone(m.StagedAttachments)
	cp.saved = m.saved
	return cp
}

func cloneSendInput(in SendMessageInput) SendMessageInput {
	cp := in
	cp.Attachments = append([]AttachmentUpload(nil), in.Attachments...)
	for i := range cp.Attachments {
		cp.Attachments[i].Data = slices.Clone(in.Attachments[i].Data)
	}
	cp.QuotedFiles = slices.Clone(in.QuotedFiles)
	cp.LocalAttachments = slices.Clone(in.LocalAttachments)
	if in.Handoff != nil {
		h := *in.Handoff
		cp.Handoff = &h
	}
	return cp
}

func cloneQueueForRollback(in []queuedMessage) []queuedMessage {
	if in == nil {
		return nil
	}
	out := make([]queuedMessage, len(in))
	for i, q := range in {
		out[i] = queuedMessage{
			message:     cloneMessageForRollback(q.message),
			input:       cloneSendInput(q.input),
			attachments: slices.Clone(q.attachments),
		}
	}
	return out
}

func cloneStringPtrForRollback(in *string) *string {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}

func cloneThreadForRollback(th *Thread) Thread {
	if th == nil {
		return Thread{}
	}
	cp := *th
	cp.ServiceTiers = slices.Clone(th.ServiceTiers)
	cp.Tasks = append([]harness.BackgroundTask(nil), th.Tasks...)
	cp.Permissions = slices.Clone(th.Permissions)
	cp.AvailableCommands = slices.Clone(th.AvailableCommands)
	cp.ReviewNotes = CloneReviewNotes(th.ReviewNotes)
	cp.reviewNotes = CloneReviewNotes(th.reviewNotes)
	cp.Diffs = CloneDiffFiles(th.Diffs)
	cp.ContextOptions = cloneContextWindowConfig(th.ContextOptions)
	cp.Goal = cloneSavedGoal(th.Goal)
	cp.ImportedDir = cloneStringPtrForRollback(th.ImportedDir)
	cp.queue = cloneQueueForRollback(th.queue)
	cp.Messages = make([]Message, len(th.Messages))
	for i := range th.Messages {
		cp.Messages[i] = cloneMessageForRollback(th.Messages[i])
	}
	return cp
}

func cloneRepoForRollback(in Repo) Repo {
	cp := in
	cp.Branches = slices.Clone(in.Branches)
	cp.SubRepos = slices.Clone(in.SubRepos)
	return cp
}

func cloneReposForRollback(in []Repo) []Repo {
	if in == nil {
		return nil
	}
	out := make([]Repo, len(in))
	for i := range in {
		out[i] = cloneRepoForRollback(in[i])
	}
	return out
}

func cloneApprovalsForRollback(in []*Approval) []*Approval {
	if in == nil {
		return nil
	}
	out := make([]*Approval, len(in))
	for i, ap := range in {
		if ap != nil {
			cp := *ap
			out[i] = &cp
		}
	}
	return out
}
