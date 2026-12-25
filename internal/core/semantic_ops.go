package core

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
)

// CloneDiffFiles returns a deep copy of diff metadata so callers can never
// alias canonical values or their line slices.
func CloneDiffFiles(in []DiffFile) []DiffFile {
	if in == nil {
		return nil
	}
	out := make([]DiffFile, len(in))
	for i, d := range in {
		out[i] = d
		if d.Lines != nil {
			out[i].Lines = slices.Clone(d.Lines)
		}
	}
	return out
}

// CloneReviewNotes returns a deep copy of review notes including anchor
// context lines.
func CloneReviewNotes(in []config.SavedReviewNote) []config.SavedReviewNote {
	if in == nil {
		return nil
	}
	out := make([]config.SavedReviewNote, len(in))
	for i, n := range in {
		out[i] = n
		out[i].Anchor.Context = slices.Clone(n.Anchor.Context)
	}
	return out
}

// CloneApprovals returns a copy of saved approval history.
func CloneApprovals(in []config.SavedApproval) []config.SavedApproval {
	if in == nil {
		return nil
	}
	return slices.Clone(in)
}

// NormalizeDiffFiles validates and deep-copies diff metadata.
func NormalizeDiffFiles(in []DiffFile) ([]DiffFile, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]DiffFile, 0, len(in))
	for _, raw := range in {
		d := raw
		d.Path = strings.TrimSpace(d.Path)
		d.Name = strings.TrimSpace(d.Name)
		d.ID = strings.TrimSpace(d.ID)
		d.ChangeKind = strings.TrimSpace(d.ChangeKind)
		if d.Path == "" {
			return nil, errors.New("diff file path is required")
		}
		if d.ID == "" {
			d.ID = d.Path
		}
		if d.Name == "" {
			d.Name = d.Path
		}
		d.Lines = slices.Clone(raw.Lines)
		out = append(out, d)
	}
	return out, nil
}

// NormalizeReviewNotes validates and deep-copies review notes.
func NormalizeReviewNotes(in []config.SavedReviewNote) ([]config.SavedReviewNote, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]config.SavedReviewNote, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		n := raw
		n.ID = strings.TrimSpace(n.ID)
		n.Text = strings.TrimSpace(n.Text)
		if n.ID == "" {
			return nil, errors.New("review note id is required")
		}
		if seen[n.ID] {
			return nil, fmt.Errorf("duplicate review note id %q", n.ID)
		}
		if n.Text == "" {
			return nil, errors.New("review note text is required")
		}
		n.Anchor.Path = strings.TrimSpace(n.Anchor.Path)
		n.Anchor.Context = slices.Clone(raw.Anchor.Context)
		seen[n.ID] = true
		out = append(out, n)
	}
	return out, nil
}

// NormalizeApprovalHistory validates and copies persisted approval history.
func NormalizeApprovalHistory(in []config.SavedApproval) ([]config.SavedApproval, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]config.SavedApproval, 0, len(in))
	for _, raw := range in {
		a := raw
		a.ToolID = strings.TrimSpace(a.ToolID)
		a.Headline = strings.TrimSpace(a.Headline)
		a.Decision = strings.ToLower(strings.TrimSpace(a.Decision))
		switch a.Decision {
		case "approved", "denied", "cancelled":
		case "always_allowed", "allow_always":
			a.Decision = "approved"
		default:
			return nil, fmt.Errorf("invalid approval decision %q", raw.Decision)
		}
		out = append(out, a)
	}
	return out, nil
}

// NormalizeCIWatch validates a CI watch attached to a transcript message.
func NormalizeCIWatch(in config.SavedCI) (config.SavedCI, error) {
	in.Head = strings.TrimSpace(in.Head)
	in.Branch = strings.TrimSpace(in.Branch)
	in.URL = strings.TrimSpace(in.URL)
	in.Result = strings.ToLower(strings.TrimSpace(in.Result))
	if in.Head == "" {
		return config.SavedCI{}, errors.New("ci head is required")
	}
	switch in.Result {
	case "", "pending", "passed", "failed":
	default:
		return config.SavedCI{}, fmt.Errorf("invalid ci result %q", in.Result)
	}
	return in, nil
}

// NormalizeSavedPRBadge validates and copies a persisted PR badge.
func NormalizeSavedPRBadge(pr *config.SavedPRBadge) (*config.SavedPRBadge, error) {
	if pr == nil {
		return nil, nil
	}
	cp := *pr
	cp.Repo = strings.TrimSpace(cp.Repo)
	cp.Number = strings.TrimSpace(cp.Number)
	cp.Title = strings.TrimSpace(cp.Title)
	cp.URL = strings.TrimSpace(cp.URL)
	if cp.URL == "" || cp.Number == "" {
		return nil, errors.New("pull request url and number are required")
	}
	return &cp, nil
}

func semanticContextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// SetThreadBranch updates the checkout branch recorded for a thread.
func (e *Engine) SetThreadBranch(ctx context.Context, threadID, branch string) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	if e == nil {
		return Thread{}, ErrThreadNotFound
	}
	branch = strings.TrimSpace(branch)
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if th.Branch == branch {
		snapshot := cloneThread(th, true)
		e.mu.Unlock()
		return snapshot, nil
	}
	prev := cloneThreadForRollback(th)
	th.Branch = branch
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, prev, false); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	snapshot := cloneThread(th, true)
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}

// SetThreadWorktree records the checkout directory associated with a thread.
func (e *Engine) SetThreadWorktree(ctx context.Context, threadID, worktreePath string) (Thread, error) {
	worktreePath = strings.TrimSpace(worktreePath)
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		if th.WorktreePath == worktreePath {
			return false, nil
		}
		th.WorktreePath = worktreePath
		return true, nil
	})
}

// SetThreadImportedDir records the directory of an imported local session.
// An empty directory clears the imported binding.
func (e *Engine) SetThreadImportedDir(ctx context.Context, threadID, dir string) (Thread, error) {
	dir = strings.TrimSpace(dir)
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		if dir == "" {
			if th.ImportedDir == nil {
				return false, nil
			}
			th.ImportedDir = nil
			return true, nil
		}
		if th.ImportedDir != nil && *th.ImportedDir == dir {
			return false, nil
		}
		next := dir
		th.ImportedDir = &next
		return true, nil
	})
}

// SetThreadPullRequest records discovered pull request metadata for a thread.
func (e *Engine) SetThreadPullRequest(ctx context.Context, threadID, url, number string) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	if e == nil {
		return Thread{}, ErrThreadNotFound
	}
	url = strings.TrimSpace(url)
	number = strings.TrimSpace(number)
	if (url == "") != (number == "") {
		return Thread{}, errors.New("pull request url and number are required together")
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if th.PRURL == url && th.PRNumber == number {
		snapshot := cloneThread(th, true)
		e.mu.Unlock()
		return snapshot, nil
	}
	prev := cloneThreadForRollback(th)
	th.PRURL = url
	th.PRNumber = number
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, prev, false); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	snapshot := cloneThread(th, true)
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}

// SetThreadReviewNotes replaces a thread's inline review notes and persists
// them through the Engine single writer.
func (e *Engine) SetThreadReviewNotes(ctx context.Context, threadID string, notes []config.SavedReviewNote) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	if e == nil {
		return Thread{}, ErrThreadNotFound
	}
	normalized, err := NormalizeReviewNotes(notes)
	if err != nil {
		return Thread{}, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if slices.EqualFunc(th.reviewNotes, normalized, func(a, b config.SavedReviewNote) bool {
		return reflect.DeepEqual(a, b)
	}) {
		snapshot := cloneThread(th, true)
		e.mu.Unlock()
		return snapshot, nil
	}
	prev := cloneThreadForRollback(th)
	th.reviewNotes = CloneReviewNotes(normalized)
	th.ReviewNotes = CloneReviewNotes(normalized)
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, prev, false); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	snapshot := cloneThread(th, true)
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}

// SetThreadDiffs records canonical diff metadata for a thread and publishes
// the same diff.updated invalidation shape the Engine uses for live refreshes.
func (e *Engine) SetThreadDiffs(ctx context.Context, threadID string, diffs []DiffFile) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	if e == nil {
		return Thread{}, ErrThreadNotFound
	}
	normalized, err := NormalizeDiffFiles(diffs)
	if err != nil {
		return Thread{}, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	totalAdd, totalDel := 0, 0
	for _, d := range normalized {
		totalAdd += d.Added
		totalDel += d.Deleted
	}
	prev := cloneThreadForRollback(th)
	th.Diffs = CloneDiffFiles(normalized)
	th.Added = totalAdd
	th.Deleted = totalDel
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, prev, false); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	snapshot := cloneThread(th, true)
	e.mu.Unlock()
	e.publishEvent("diff.updated", map[string]any{
		"thread_id": threadID,
		"added":     totalAdd,
		"deleted":   totalDel,
		"files":     len(normalized),
	})
	return snapshot, nil
}

func (e *Engine) findMessageLocked(th *Thread, messageID string) *Message {
	if th == nil || messageID == "" {
		return nil
	}
	for i := range th.Messages {
		if th.Messages[i].ID == messageID {
			return &th.Messages[i]
		}
	}
	return nil
}

// SetMessageChangedFiles records inline diff card metadata for one message.
func (e *Engine) SetMessageChangedFiles(ctx context.Context, threadID, messageID string, files []DiffFile) (Message, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Message{}, err
	}
	if e == nil {
		return Message{}, ErrThreadNotFound
	}
	normalized, err := NormalizeDiffFiles(files)
	if err != nil {
		return Message{}, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	msg := e.findMessageLocked(th, messageID)
	if msg == nil {
		e.mu.Unlock()
		return Message{}, ErrMessageNotFound
	}
	if slices.EqualFunc(msg.ChangedFiles, normalized, func(a, b DiffFile) bool {
		return reflect.DeepEqual(a, b)
	}) {
		snapshot := cloneNotificationMessage(*msg)
		e.mu.Unlock()
		return snapshot, nil
	}
	prev := cloneThreadForRollback(th)
	msg.ChangedFiles = CloneDiffFiles(normalized)
	if len(msg.ChangedFiles) > 0 {
		msg.saved = nil
	}
	if err := e.commitThreadLocked(th, prev, true); err != nil {
		e.mu.Unlock()
		return Message{}, err
	}
	e.bumpMessageRevision(threadID, messageID)
	snapshot := cloneNotificationMessage(*msg)
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}

// RecordMessageCIWatch attaches a pending CI watch to one message, merging a
// matching branch/head watch instead of duplicating notices.
func (e *Engine) RecordMessageCIWatch(ctx context.Context, threadID, messageID string, watch config.SavedCI) (Message, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Message{}, err
	}
	if e == nil {
		return Message{}, ErrThreadNotFound
	}
	watch, err := NormalizeCIWatch(watch)
	if err != nil {
		return Message{}, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	msg := e.findMessageLocked(th, messageID)
	if msg == nil {
		e.mu.Unlock()
		return Message{}, ErrMessageNotFound
	}
	threadSnap := cloneThreadForRollback(th)
	changed := false
	for i := range msg.CI {
		cur := &msg.CI[i]
		if cur.Branch == watch.Branch && cur.Head == watch.Head &&
			(cur.URL == watch.URL || cur.URL == "" || watch.URL == "") {
			if cur.URL == "" && watch.URL != "" {
				cur.URL = watch.URL
				changed = true
			}
			if !changed {
				snapshot := cloneNotificationMessage(*msg)
				e.mu.Unlock()
				return snapshot, nil
			}
			break
		}
	}
	if !changed {
		msg.CI = append(msg.CI, watch)
	}
	msg.saved = nil
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		e.mu.Unlock()
		return Message{}, err
	}
	e.bumpMessageRevision(threadID, messageID)
	snapshot := cloneNotificationMessage(*msg)
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}

// SetMessageCreatedPR records the pull request badge created by a turn.
func (e *Engine) SetMessageCreatedPR(ctx context.Context, threadID, messageID string, pr *config.SavedPRBadge) (Message, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Message{}, err
	}
	if e == nil {
		return Message{}, ErrThreadNotFound
	}
	normalized, err := NormalizeSavedPRBadge(pr)
	if err != nil {
		return Message{}, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	msg := e.findMessageLocked(th, messageID)
	if msg == nil {
		e.mu.Unlock()
		return Message{}, ErrMessageNotFound
	}
	same := (msg.CreatedPR == nil) == (normalized == nil)
	if same && normalized != nil && msg.CreatedPR != nil {
		same = *msg.CreatedPR == *normalized
	}
	if same {
		snapshot := cloneNotificationMessage(*msg)
		e.mu.Unlock()
		return snapshot, nil
	}
	threadSnap := cloneThreadForRollback(th)
	if normalized == nil {
		msg.CreatedPR = nil
	} else {
		cp := *normalized
		msg.CreatedPR = &cp
	}
	msg.saved = nil
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		e.mu.Unlock()
		return Message{}, err
	}
	e.bumpMessageRevision(threadID, messageID)
	snapshot := cloneNotificationMessage(*msg)
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}

// SetMessageApprovals replaces the saved approval history for one message.
func (e *Engine) SetMessageApprovals(ctx context.Context, threadID, messageID string, approvals []config.SavedApproval) (Message, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Message{}, err
	}
	if e == nil {
		return Message{}, ErrThreadNotFound
	}
	normalized, err := NormalizeApprovalHistory(approvals)
	if err != nil {
		return Message{}, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	msg := e.findMessageLocked(th, messageID)
	if msg == nil {
		e.mu.Unlock()
		return Message{}, ErrMessageNotFound
	}
	if slices.Equal(msg.Approvals, normalized) {
		snapshot := cloneNotificationMessage(*msg)
		e.mu.Unlock()
		return snapshot, nil
	}
	threadSnap := cloneThreadForRollback(th)
	msg.Approvals = CloneApprovals(normalized)
	msg.saved = nil
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		e.mu.Unlock()
		return Message{}, err
	}
	e.bumpMessageRevision(threadID, messageID)
	snapshot := cloneNotificationMessage(*msg)
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}

// PreviewHookPrompt records a canonical local hook preview message and pending
// approval on an Engine-owned thread. Validation and persistence complete
// before invalidation is published; failures leave the committed thread and
// approval state untouched.
func (e *Engine) PreviewHookPrompt(ctx context.Context, threadID, branch, prompt string) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	if e == nil {
		return Thread{}, ErrThreadNotFound
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return Thread{}, errors.New("hook prompt is required")
	}
	branch = strings.TrimSpace(branch)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Thread{}, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	threadSnap := cloneThreadForRollback(th)
	approvalsSnap := cloneApprovalsForRollback(e.approvals)
	msg := Message{
		ID:   "msg-" + randomHex(4),
		Role: "assistant",
		Text: prompt,
	}
	th.Messages = append(th.Messages, msg)
	approval := &Approval{
		ID:        "ap-" + randomHex(4),
		ThreadID:  threadID,
		Branch:    branch,
		ToolName:  "PreToolUse",
		Command:   "Run git push -u origin " + branch,
		CreatedAt: time.Now().UTC(),
		MessageID: msg.ID,
	}
	e.approvals = append([]*Approval{approval}, e.approvals...)
	th.Status = "waiting"
	th.Unread = true
	th.Snippet = cleanSnippet(th.Messages)
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		e.approvals = approvalsSnap
		e.mu.Unlock()
		return Thread{}, err
	}
	e.bumpMessageRevision(threadID, msg.ID)
	snapshot := cloneThread(th, true)
	apCopy := *approval
	e.mu.Unlock()
	e.publishEvent("approval.requested", apCopy)
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}
