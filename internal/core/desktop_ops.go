package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
)

// ThreadPatch carries desktop-originated metadata and transcript-sidecar
// mutations that are not part of the remote UpdateThread contract. Nil fields
// are left unchanged; Clear flags explicitly remove optional values.
type ThreadPatch struct {
	Title             *string
	Branch            *string
	BaseBranch        *string
	WorktreePath      *string
	Provider          *string
	SessionID         *string
	ForkPending       *bool
	TUIStartedAt      *string
	ContextWindowID   *string
	ContextUsed       *int
	ContextWindow     *int
	ServiceTiers      *[]agent.ServiceTier
	CurrentTier       *string
	Goal              *config.SavedGoal
	ClearGoal         bool
	HandoffSource     *string
	HandoffGoal       *string
	ImportedDir       *string
	ClearImportedDir  bool
	ExternalSource    *string
	ExternalID        *string
	ExternalUpdatedAt *string
	ExternalMsgCount  *int
	PRNumber          *string
	PRURL             *string
	ReviewNotes       *[]config.SavedReviewNote
	Status            *string
}

// MessagePatch carries desktop presentation metadata that belongs to a
// persisted transcript message (turn-scoped diff cards, CI/PR badges, approval
// history, and serialized question state).
type MessagePatch struct {
	ChangedFiles   *[]DiffFile
	CI             *[]config.SavedCI
	CreatedPR      *config.SavedPRBadge
	Approvals      *[]config.SavedApproval
	SavedQuestions *[]byte
}

// RegisterDesktopThread adopts a desktop-created or imported thread record with
// its explicit ID into the Engine. It is idempotent: an existing thread is
// returned unchanged so active Engine state is never overwritten.
func (e *Engine) RegisterDesktopThread(in Thread) (Thread, error) {
	if e == nil || strings.TrimSpace(in.ID) == "" {
		return Thread{}, errors.New("thread id is required")
	}
	e.mu.Lock()
	if existing := e.findThreadLocked(in.ID); existing != nil {
		snapshot := cloneThread(existing, true)
		e.mu.Unlock()
		return snapshot, nil
	}
	if e.threads == nil {
		e.threads = []*Thread{}
	}
	th := &Thread{
		ID:                in.ID,
		RepoID:            in.RepoID,
		RepoName:          in.RepoName,
		Title:             in.Title,
		CustomTitle:       in.CustomTitle,
		customTitle:       in.CustomTitle,
		Pinned:            in.Pinned,
		Snippet:           in.Snippet,
		Branch:            in.Branch,
		BaseBranch:        in.BaseBranch,
		WorktreePath:      in.WorktreePath,
		Workspace:         in.Workspace,
		Provider:          in.Provider,
		Model:             in.Model,
		ModelID:           in.ModelID,
		Effort:            in.Effort,
		ServiceTier:       in.ServiceTier,
		serviceTier:       in.ServiceTier,
		ServiceTiers:      slices.Clone(in.ServiceTiers),
		CurrentTier:       in.CurrentTier,
		ContextWindowID:   in.ContextWindowID,
		ContextOptions:    in.ContextOptions,
		ContextUsed:       in.ContextUsed,
		ContextWindow:     in.ContextWindow,
		Goal:              cloneSavedGoal(in.Goal),
		CacheGeneration:   in.CacheGeneration,
		ForkPending:       in.ForkPending,
		Tasks:             slices.Clone(in.Tasks),
		HandoffSource:     in.HandoffSource,
		HandoffGoal:       in.HandoffGoal,
		ImportedDir:       in.ImportedDir,
		ExternalSource:    in.ExternalSource,
		ExternalID:        in.ExternalID,
		ExternalUpdatedAt: in.ExternalUpdatedAt,
		ExternalMsgCount:  in.ExternalMsgCount,
		SessionID:         in.SessionID,
		TUIStartedAt:      in.TUIStartedAt,
		Unread:            in.Unread,
		Status:            firstNonEmptyStr(strings.TrimSpace(in.Status), "ready"),
		UpdatedAt:         in.UpdatedAt,
		Added:             in.Added,
		Deleted:           in.Deleted,
		PRNumber:          in.PRNumber,
		PRURL:             in.PRURL,
		Messages:          cloneMessages(in.Messages),
		Diffs:             slices.Clone(in.Diffs),
		PermissionMode:    in.PermissionMode,
		Permissions:       slices.Clone(in.Permissions),
		AvailableCommands: slices.Clone(in.AvailableCommands),
		ReviewNotes:       slices.Clone(in.ReviewNotes),
		reviewNotes:       slices.Clone(in.ReviewNotes),
	}
	if strings.TrimSpace(th.RepoName) == "" {
		for _, r := range e.repos {
			if r.ID == th.RepoID || r.Name == th.RepoID {
				th.RepoName = r.Name
				break
			}
		}
		if th.RepoName == "" && th.WorktreePath != "" {
			th.RepoName = filepath.Base(th.WorktreePath)
		}
	}
	if th.UpdatedAt.IsZero() {
		th.UpdatedAt = time.Now().UTC()
	}
	if th.Snippet == "" {
		th.Snippet = cleanSnippet(th.Messages)
	}
	th.queue = make([]queuedMessage, 0, len(in.QueuedMessages))
	for _, q := range in.QueuedMessages {
		msg := cloneNotificationMessage(q)
		if msg.Role == "" {
			msg.Role = "user"
		}
		attachments := slices.Clone(q.StagedAttachments)
		if len(attachments) == 0 {
			for _, p := range q.ImageFiles {
				attachments = append(attachments, StagedAttachment{Name: filepath.Base(p), Path: p, IsImage: true})
			}
			for _, p := range q.AttachmentFiles {
				attachments = append(attachments, StagedAttachment{Name: filepath.Base(p), Path: p})
			}
		}
		th.queue = append(th.queue, queuedMessage{
			message: msg,
			input: SendMessageInput{
				Text:            msg.Text,
				QuotedFiles:     slices.Clone(q.QuotedFiles),
				PermissionMode:  string(q.PermissionMode),
				AttachedSummary: msg.AttachedSummary,
			},
			attachments: attachments,
		})
	}
	if in.ReviewNotes == nil {
		th.ReviewNotes = slices.Clone(th.reviewNotes)
	}
	e.threads = append([]*Thread{th}, e.threads...)
	if len(th.Messages) > 0 {
		_ = e.persistThreadMessagesLocked(th)
	}
	_ = e.persistLocked()
	snapshot := cloneThread(th, true)
	e.bumpIndexRevision()
	e.bumpThreadRevision(th.ID)
	e.bumpMessageRevisions(th.ID, th.Messages)
	e.mu.Unlock()
	return snapshot, nil
}

func cloneMessages(msgs []Message) []Message {
	if msgs == nil {
		return nil
	}
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		cp := cloneNotificationMessage(m)
		if m.TimelineRecorded() {
			cp.timelineRecorded = true
		}
		out[i] = cp
	}
	return out
}

// PatchThread applies a desktop-originated thread metadata mutation under the
// Engine lock, persists it through the single writer, and emits thread.updated.
func (e *Engine) PatchThread(threadID string, in ThreadPatch) (Thread, error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	changed := false
	if in.Title != nil {
		th.Title = *in.Title
		changed = true
	}
	if in.Branch != nil {
		th.Branch = *in.Branch
		changed = true
	}
	if in.BaseBranch != nil {
		th.BaseBranch = *in.BaseBranch
		changed = true
	}
	if in.WorktreePath != nil {
		th.WorktreePath = *in.WorktreePath
		changed = true
	}
	if in.Provider != nil {
		th.Provider = string(NormalizeProvider(*in.Provider))
		changed = true
	}
	if in.SessionID != nil {
		th.SessionID = *in.SessionID
		changed = true
	}
	if in.ForkPending != nil {
		th.ForkPending = *in.ForkPending
		changed = true
	}
	if in.TUIStartedAt != nil {
		th.TUIStartedAt = strings.TrimSpace(*in.TUIStartedAt)
		changed = true
	}
	if in.ContextWindowID != nil {
		th.ContextWindowID = strings.TrimSpace(*in.ContextWindowID)
		changed = true
	}
	if in.ContextUsed != nil {
		th.ContextUsed = *in.ContextUsed
		changed = true
	}
	if in.ContextWindow != nil {
		th.ContextWindow = *in.ContextWindow
		changed = true
	}
	if in.ServiceTiers != nil {
		th.ServiceTiers = slices.Clone(*in.ServiceTiers)
		changed = true
	}
	if in.CurrentTier != nil {
		th.CurrentTier = *in.CurrentTier
		changed = true
	}
	if in.ClearGoal {
		th.Goal = nil
		changed = true
	} else if in.Goal != nil {
		th.Goal = cloneSavedGoal(in.Goal)
		changed = true
	}
	if in.HandoffSource != nil {
		th.HandoffSource = *in.HandoffSource
		changed = true
	}
	if in.HandoffGoal != nil {
		th.HandoffGoal = *in.HandoffGoal
		changed = true
	}
	if in.ClearImportedDir {
		th.ImportedDir = nil
		changed = true
	} else if in.ImportedDir != nil {
		dir := *in.ImportedDir
		th.ImportedDir = &dir
		changed = true
	}
	if in.ExternalSource != nil {
		th.ExternalSource = *in.ExternalSource
		changed = true
	}
	if in.ExternalID != nil {
		th.ExternalID = *in.ExternalID
		changed = true
	}
	if in.ExternalUpdatedAt != nil {
		th.ExternalUpdatedAt = *in.ExternalUpdatedAt
		changed = true
	}
	if in.ExternalMsgCount != nil {
		th.ExternalMsgCount = *in.ExternalMsgCount
		changed = true
	}
	if in.PRNumber != nil {
		th.PRNumber = *in.PRNumber
		changed = true
	}
	if in.PRURL != nil {
		th.PRURL = *in.PRURL
		changed = true
	}
	if in.ReviewNotes != nil {
		th.ReviewNotes = slices.Clone(*in.ReviewNotes)
		th.reviewNotes = slices.Clone(*in.ReviewNotes)
		changed = true
	}
	if in.Status != nil {
		th.Status = strings.TrimSpace(*in.Status)
		if th.Status == "" {
			th.Status = "ready"
		}
		changed = true
	}
	if !changed {
		snapshot := cloneThread(th, true)
		e.mu.Unlock()
		return snapshot, nil
	}
	th.UpdatedAt = time.Now().UTC()
	_ = e.persistLocked()
	snapshot := cloneThread(th, true)
	e.mu.Unlock()
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return snapshot, nil
}

// ReplaceThreadTranscript replaces a thread's message transcript for
// desktop-owned host mutations (TUI capture, message edit, background-run
// client mode) while no Engine turn is active. The Engine remains the single
// writer and persists the resulting transcript.
func (e *Engine) ReplaceThreadTranscript(threadID string, msgs []Message) error {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	if e.activeRuns[threadID] != nil {
		e.mu.Unlock()
		return errors.New("thread has an active run")
	}
	oldByID := make(map[string]Message, len(th.Messages))
	for _, m := range th.Messages {
		if m.ID != "" {
			oldByID[m.ID] = m
		}
	}
	th.Messages = cloneMessages(msgs)
	for _, m := range th.Messages {
		if old, ok := oldByID[m.ID]; ok && MessagesEqual(old, m) {
			continue
		}
		e.bumpMessageRevision(threadID, m.ID)
	}
	if len(th.Messages) > 0 {
		th.Snippet = cleanSnippet(th.Messages)
	}
	th.UpdatedAt = time.Now().UTC()
	e.markThreadDirtyLocked(threadID)
	_ = e.persistThreadMessagesLocked(th)
	_ = e.persistLocked()
	e.mu.Unlock()
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return nil
}

// ReplaceThreadQueue replaces a host-maintained queue (background-run client
// mode). Engine-owned queues must be updated through UpdateQueue instead.
func (e *Engine) ReplaceThreadQueue(threadID string, msgs []Message) error {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	if e.activeRuns[threadID] != nil {
		e.mu.Unlock()
		return errors.New("thread has an active run")
	}
	next := make([]queuedMessage, 0, len(msgs))
	for _, m := range msgs {
		msg := cloneNotificationMessage(m)
		if msg.Role == "" {
			msg.Role = "user"
		}
		attachments := slices.Clone(m.StagedAttachments)
		if len(attachments) == 0 {
			for _, p := range m.ImageFiles {
				attachments = append(attachments, StagedAttachment{Name: filepath.Base(p), Path: p, IsImage: true})
			}
			for _, p := range m.AttachmentFiles {
				attachments = append(attachments, StagedAttachment{Name: filepath.Base(p), Path: p})
			}
		}
		next = append(next, queuedMessage{
			message: msg,
			input: SendMessageInput{
				Text:            msg.Text,
				QuotedFiles:     slices.Clone(m.QuotedFiles),
				PermissionMode:  string(m.PermissionMode),
				AttachedSummary: msg.AttachedSummary,
			},
			attachments: attachments,
		})
	}
	th.queue = next
	_ = e.persistLocked()
	e.mu.Unlock()
	e.publishEvent("thread.queue", map[string]any{"thread_id": threadID})
	return nil
}

// PatchMessagePresentation updates persisted presentation metadata on a
// transcript message without changing turn/run ownership.
func (e *Engine) PatchMessagePresentation(threadID, messageID string, in MessagePatch) error {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	var target *Message
	for i := range th.Messages {
		if th.Messages[i].ID == messageID {
			target = &th.Messages[i]
			break
		}
	}
	if target == nil {
		e.mu.Unlock()
		return errors.New("message not found")
	}
	if in.ChangedFiles != nil {
		target.ChangedFiles = slices.Clone(*in.ChangedFiles)
	}
	if in.CI != nil {
		target.CI = slices.Clone(*in.CI)
	}
	if in.CreatedPR != nil {
		pr := *in.CreatedPR
		target.CreatedPR = &pr
	}
	if in.Approvals != nil {
		target.Approvals = slices.Clone(*in.Approvals)
	}
	if in.SavedQuestions != nil {
		target.SavedQuestions = slices.Clone(*in.SavedQuestions)
	}
	e.markThreadDirtyLocked(threadID)
	_ = e.persistThreadMessagesLocked(th)
	e.bumpThreadRevision(threadID)
	e.bumpMessageRevision(threadID, messageID)
	e.mu.Unlock()
	return nil
}

// UpsertRepo records a desktop-inspected repository metadata snapshot.
// UI-only demo fixtures must never be passed here.
func (e *Engine) UpsertRepo(in Repo) Repo {
	e.mu.Lock()
	var saved *config.SavedRepo
	for i := range e.repos {
		samePath := in.Path != "" && e.repos[i].Path != "" && filepath.Clean(e.repos[i].Path) == filepath.Clean(in.Path)
		if e.repos[i].ID != in.ID && !samePath {
			continue
		}
		if e.repos[i].ID == in.ID {
			saved = e.repos[i].saved
			updated := in
			updated.saved = saved
			e.repos[i] = updated
		} else {
			// Same path under a repaired ID: keep the original record to avoid duplicates.
			rep := e.repos[i]
			e.mu.Unlock()
			return rep
		}
		out := in
		out.saved = saved
		e.persistLocked()
		e.bumpRepoRevision(in.ID)
		e.mu.Unlock()
		e.publishEvent("repo.added", cloneRepo(out))
		return cloneRepo(out)
	}
	cp := in
	cp.saved = saved
	e.repos = append(e.repos, cp)
	e.persistLocked()
	e.bumpRepoRevision(in.ID)
	e.mu.Unlock()
	e.publishEvent("repo.added", cloneRepo(cp))
	return cloneRepo(cp)
}

// RenameRepo changes a repository's display name and persists the change.
func (e *Engine) RenameRepo(_ context.Context, repoID, name string) (Repo, error) {
	if e == nil {
		return Repo{}, ErrRepoNotFound
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Repo{}, errors.New("repo name is required")
	}
	e.mu.Lock()
	var updated *Repo
	for i := range e.repos {
		if e.repos[i].ID == repoID {
			e.repos[i].Name = name
			e.persistLocked()
			e.bumpRepoRevision(repoID)
			cp := cloneRepo(e.repos[i])
			updated = &cp
			break
		}
	}
	e.mu.Unlock()
	if updated == nil {
		return Repo{}, ErrRepoNotFound
	}
	e.publishEvent("repo.added", cloneRepo(*updated))
	return cloneRepo(*updated), nil
}

// ReorderRepo moves repoID to index in canonical presentation order and
// persists the resulting repository index.
func (e *Engine) ReorderRepo(_ context.Context, repoID string, index int) error {
	if e == nil {
		return ErrRepoNotFound
	}
	e.mu.Lock()
	from := -1
	for i := range e.repos {
		if e.repos[i].ID == repoID {
			from = i
			break
		}
	}
	if from < 0 {
		e.mu.Unlock()
		return ErrRepoNotFound
	}
	if index < 0 {
		index = 0
	}
	if index >= len(e.repos) {
		index = len(e.repos) - 1
	}
	if from != index {
		moved := e.repos[from]
		if index < from {
			copy(e.repos[index+1:from+1], e.repos[index:from])
		} else {
			copy(e.repos[from:index], e.repos[from+1:index+1])
		}
		e.repos[index] = moved
		e.bumpRepoRevision(repoID)
		e.persistLocked()
	}
	e.mu.Unlock()
	e.publishEvent("workspace.updated", nil)
	return nil
}
