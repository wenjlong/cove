package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
)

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
	provider := in.Provider
	modelID, effort := in.ModelID, in.Effort
	permissionMode := string(in.PermissionMode)
	serviceTier, contextWindow := in.ServiceTier, in.ContextWindowID
	e.normalizeThreadRecordFieldsBestEffort(&provider, in.WorktreePath, &modelID, &effort, &permissionMode, &serviceTier, &contextWindow)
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
		Provider:          provider,
		Model:             in.Model,
		ModelID:           modelID,
		Effort:            effort,
		ServiceTier:       serviceTier,
		serviceTier:       serviceTier,
		ServiceTiers:      slices.Clone(in.ServiceTiers),
		CurrentTier:       in.CurrentTier,
		ContextWindowID:   contextWindow,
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
		PermissionMode:    harness.PermissionModeID(permissionMode),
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
	persistSnap := e.snapshotPersistLocked()
	prevThreads := e.threads
	e.threads = append([]*Thread{th}, e.threads...)
	if len(th.Messages) > 0 {
		if err := e.persistThreadMessagesLocked(th); err != nil {
			e.threads = prevThreads
			e.restorePersistLocked(persistSnap)
			e.mu.Unlock()
			return Thread{}, wrapPersistFailure(err)
		}
	}
	if err := e.persistLocked(); err != nil {
		e.threads = prevThreads
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Thread{}, wrapPersistFailure(err)
	}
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

// UpsertRepo records a desktop-inspected repository metadata snapshot.
// UI-only demo fixtures must never be passed here.
func (e *Engine) UpsertRepo(in Repo) (Repo, error) {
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
			prevRepo := e.repos[i]
			persistSnap := e.snapshotPersistLocked()
			e.repos[i] = updated
			if err := e.persistLocked(); err != nil {
				e.repos[i] = prevRepo
				e.restorePersistLocked(persistSnap)
				e.mu.Unlock()
				return Repo{}, wrapPersistFailure(err)
			}
			out := in
			out.saved = saved
			e.bumpRepoRevision(in.ID)
			e.mu.Unlock()
			e.publishEvent("repo.added", cloneRepo(out))
			return cloneRepo(out), nil
		}
		// Same path under a repaired ID: keep the original record to avoid duplicates.
		rep := cloneRepo(e.repos[i])
		e.mu.Unlock()
		return rep, nil
	}
	cp := in
	cp.saved = saved
	persistSnap := e.snapshotPersistLocked()
	prevRepos := slices.Clone(e.repos)
	e.repos = append(e.repos, cp)
	if err := e.persistLocked(); err != nil {
		e.repos = prevRepos
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Repo{}, wrapPersistFailure(err)
	}
	e.bumpRepoRevision(in.ID)
	e.mu.Unlock()
	e.publishEvent("repo.added", cloneRepo(cp))
	return cloneRepo(cp), nil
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
			prev := e.repos[i]
			persistSnap := e.snapshotPersistLocked()
			e.repos[i].Name = name
			if err := e.persistLocked(); err != nil {
				e.repos[i] = prev
				e.restorePersistLocked(persistSnap)
				e.mu.Unlock()
				return Repo{}, wrapPersistFailure(err)
			}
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
		prevRepos := cloneReposForRollback(e.repos)
		persistSnap := e.snapshotPersistLocked()
		moved := e.repos[from]
		if index < from {
			copy(e.repos[index+1:from+1], e.repos[index:from])
		} else {
			copy(e.repos[from:index], e.repos[from+1:index+1])
		}
		e.repos[index] = moved
		if err := e.persistLocked(); err != nil {
			e.repos = prevRepos
			e.restorePersistLocked(persistSnap)
			e.mu.Unlock()
			return wrapPersistFailure(err)
		}
		e.bumpRepoRevision(repoID)
	}
	e.mu.Unlock()
	e.publishEvent("workspace.updated", nil)
	return nil
}
