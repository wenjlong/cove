package core

import (
	"reflect"
	"strings"
	"sync/atomic"
)

// WorkspaceIndex is the ordered identity view of the Workspace Engine.
// RepoIDs and ThreadIDs define canonical presentation order; Revision changes
// whenever a repository or thread is created, removed, or reordered.
type WorkspaceIndex struct {
	RepoIDs   []string
	ThreadIDs []string
	Revision  uint64
}

// HasThread reports whether the Engine owns threadID without cloning it.
func (e *Engine) HasThread(threadID string) bool {
	if e == nil || threadID == "" {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.findThreadLocked(threadID) != nil
}

// HasRepo reports whether the Engine owns repoID without cloning metadata.
func (e *Engine) HasRepo(repoID string) bool {
	if e == nil || repoID == "" {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, repo := range e.repos {
		if repo.ID == repoID {
			return true
		}
	}
	return false
}

// PendingApprovals returns the canonical unresolved approval gates for one
// thread without exposing Engine interior state.
func (e *Engine) PendingApprovals(threadID string) []Approval {
	if e == nil || threadID == "" {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []Approval
	for _, a := range e.approvals {
		if a.ThreadID == threadID && a.Decision == "" {
			out = append(out, *a)
		}
	}
	return out
}

// WorkspaceThreadHeaderByID pulls the canonical thread metadata without cloning
// its transcript. Rendering composes messages separately through per-ID pulls.
func (e *Engine) WorkspaceThreadHeaderByID(id string) (Thread, error) {
	if e == nil {
		return Thread{}, ErrThreadNotFound
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.threads {
		if t.ID != id {
			continue
		}
		snapshot := cloneThread(t, false)
		snapshot.Title = t.Title
		snapshot.CustomTitle = t.customTitle
		return snapshot, nil
	}
	return Thread{}, ErrThreadNotFound
}

// WorkspaceThreadMessageIDs returns the ordered canonical message identity
// index for one thread without cloning message payloads.
func (e *Engine) WorkspaceThreadMessageIDs(threadID string) []string {
	if e == nil || threadID == "" {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.threads {
		if t.ID != threadID {
			continue
		}
		ids := make([]string, 0, len(t.Messages))
		for i := range t.Messages {
			ids = append(ids, t.Messages[i].ID)
		}
		return ids
	}
	return nil
}

// WorkspaceThreadMessageByID pulls one immutable canonical message by ID.
// Unchanged messages are never cloned by callers that use MessageRevision to
// skip their reads.
func (e *Engine) WorkspaceThreadMessageByID(threadID, messageID string) (Message, error) {
	if e == nil || threadID == "" || messageID == "" {
		return Message{}, ErrThreadNotFound
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.threads {
		if t.ID != threadID {
			continue
		}
		for i := range t.Messages {
			if t.Messages[i].ID != messageID {
				continue
			}
			if i == len(t.Messages)-1 && e.activeRuns[threadID] == nil {
				if message, ok := textQuestionMessage(t); ok {
					presentMessage(&message)
					return cloneNotificationMessage(message), nil
				}
			}
			message := cloneNotificationMessage(t.Messages[i])
			message.timelineRecorded = t.Messages[i].TimelineRecorded()
			presentMessage(&message)
			return message, nil
		}
		return Message{}, ErrMessageNotFound
	}
	return Message{}, ErrThreadNotFound
}

// MessageRevision returns the immutable per-message write revision. A UI can
// skip re-pulling a message while this value is unchanged.
func (e *Engine) MessageRevision(threadID, messageID string) uint64 {
	if e == nil || threadID == "" || messageID == "" {
		return 0
	}
	if v, ok := e.messageRevisions.Load(messageRevisionKey(threadID, messageID)); ok {
		return v.(*atomic.Uint64).Load()
	}
	return 0
}

func messageRevisionKey(threadID, messageID string) string {
	return threadID + "\x00" + messageID
}

func (e *Engine) bumpMessageRevision(threadID, messageID string) {
	if e == nil || threadID == "" || messageID == "" {
		return
	}
	v, _ := e.messageRevisions.LoadOrStore(messageRevisionKey(threadID, messageID), &atomic.Uint64{})
	v.(*atomic.Uint64).Add(1)
}

func (e *Engine) bumpMessageRevisions(threadID string, msgs []Message) {
	for i := range msgs {
		e.bumpMessageRevision(threadID, msgs[i].ID)
	}
}

func (e *Engine) bumpTailMessageRevisionsLocked(threadID string, th *Thread, n int) {
	if e == nil || th == nil || n <= 0 {
		return
	}
	start := len(th.Messages) - n
	if start < 0 {
		start = 0
	}
	for i := start; i < len(th.Messages); i++ {
		e.bumpMessageRevision(threadID, th.Messages[i].ID)
	}
}

// IsMessageNotFound reports whether err means the canonical message no longer
// exists in its thread transcript.
func IsMessageNotFound(err error) bool {
	return err == ErrMessageNotFound || (err != nil && strings.Contains(err.Error(), "message not found"))
}

// MessagesEqual compares two canonical transcript messages for revision
// bookkeeping, ignoring host-only cache pointers that carry no semantic value.
func MessagesEqual(a, b Message) bool {
	ca := cloneNotificationMessage(a)
	cb := cloneNotificationMessage(b)
	ca.timelineRecorded = a.TimelineRecorded()
	cb.timelineRecorded = b.TimelineRecorded()
	ca.activities = nil
	cb.activities = nil
	ca.saved = nil
	cb.saved = nil
	return reflect.DeepEqual(ca, cb)
}

// WorkspaceThreadByID pulls the canonical immutable read value for one thread.
// Unlike the remote-wire ThreadByID shape, generated Title and CustomTitle are
// exposed separately so desktop views derive display titles without losing the
// latest agent-generated title.
func (e *Engine) WorkspaceThreadByID(id string) (Thread, error) {
	if e == nil {
		return Thread{}, ErrThreadNotFound
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.threads {
		if t.ID != id {
			continue
		}
		snapshot := cloneThread(t, true)
		snapshot.Title = t.Title
		snapshot.CustomTitle = t.customTitle
		if e.activeRuns[id] == nil {
			if message, ok := textQuestionMessage(t); ok {
				presentMessage(&message)
				snapshot.Messages[len(snapshot.Messages)-1] = message
			}
		}
		return snapshot, nil
	}
	return Thread{}, ErrThreadNotFound
}

// cloneRepo returns an immutable read copy of a repository record.
func cloneRepo(in Repo) Repo {
	out := in
	out.Branches = append([]string(nil), in.Branches...)
	out.SubRepos = append([]string(nil), in.SubRepos...)
	return out
}

// WorkspaceRepoByID pulls the canonical immutable read value for one repository.
func (e *Engine) WorkspaceRepoByID(repoID string) (Repo, error) {
	if e == nil || repoID == "" {
		return Repo{}, ErrRepoNotFound
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, repo := range e.repos {
		if repo.ID == repoID {
			return cloneRepo(repo), nil
		}
	}
	return Repo{}, ErrRepoNotFound
}

// RepoRevision returns the per-repository immutable write revision.
func (e *Engine) RepoRevision(repoID string) uint64 {
	if e == nil || repoID == "" {
		return 0
	}
	if v, ok := e.repoRevisions.Load(repoID); ok {
		return v.(*atomic.Uint64).Load()
	}
	return 0
}

func (e *Engine) bumpRepoRevision(repoID string) {
	if e == nil || repoID == "" {
		return
	}
	v, _ := e.repoRevisions.LoadOrStore(repoID, &atomic.Uint64{})
	v.(*atomic.Uint64).Add(1)
}

// ThreadIDs returns the canonical ordered thread identity index.
func (e *Engine) ThreadIDs() []string {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	ids := make([]string, 0, len(e.threads))
	for _, th := range e.threads {
		if th != nil {
			ids = append(ids, th.ID)
		}
	}
	return ids
}

// WorkspaceIndex returns the ordered repository and thread identity view plus
// its mutation revision.
func (e *Engine) WorkspaceIndex() WorkspaceIndex {
	if e == nil {
		return WorkspaceIndex{}
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	index := WorkspaceIndex{
		RepoIDs:   make([]string, 0, len(e.repos)),
		ThreadIDs: make([]string, 0, len(e.threads)),
		Revision:  e.indexRevision.Load(),
	}
	for _, repo := range e.repos {
		index.RepoIDs = append(index.RepoIDs, repo.ID)
	}
	for _, th := range e.threads {
		if th != nil {
			index.ThreadIDs = append(index.ThreadIDs, th.ID)
		}
	}
	return index
}

// IndexRevision returns the current repository/thread identity revision.
func (e *Engine) IndexRevision() uint64 {
	if e == nil {
		return 0
	}
	return e.indexRevision.Load()
}

// ThreadRevision returns the per-thread immutable write revision. Reads of the
// same thread can be skipped while this value is unchanged.
func (e *Engine) ThreadRevision(threadID string) uint64 {
	if e == nil || threadID == "" {
		return 0
	}
	if v, ok := e.threadRevisions.Load(threadID); ok {
		return v.(*atomic.Uint64).Load()
	}
	return 0
}

func (e *Engine) bumpIndexRevision() {
	if e != nil {
		e.indexRevision.Add(1)
	}
}

func (e *Engine) bumpThreadRevision(threadID string) {
	if e == nil || threadID == "" {
		return
	}
	v, _ := e.threadRevisions.LoadOrStore(threadID, &atomic.Uint64{})
	v.(*atomic.Uint64).Add(1)
}

func (e *Engine) recordEventRevision(kind string, payload any) {
	if e == nil {
		return
	}
	switch kind {
	case "repo.added", "repo.removed":
		e.bumpIndexRevision()
		return
	case "thread.created", "thread.deleted":
		e.bumpIndexRevision()
		if id := eventThreadID(payload); id != "" {
			e.bumpThreadRevision(id)
		}
		return
	case "workspace.updated":
		e.bumpIndexRevision()
		if p, ok := payload.(map[string]any); ok {
			if ids, ok := p["deleted_thread_ids"].([]string); ok {
				for _, id := range ids {
					e.bumpThreadRevision(id)
				}
			}
			if id, ok := p["deleted_thread_id"].(string); ok {
				e.bumpThreadRevision(id)
			}
		}
		return
	}
	if id := eventThreadID(payload); id != "" {
		e.bumpThreadRevision(id)
	}
}

func eventThreadID(payload any) string {
	switch p := payload.(type) {
	case map[string]string:
		return p["thread_id"]
	case map[string]any:
		id, _ := p["thread_id"].(string)
		return id
	case Thread:
		return p.ID
	case *Thread:
		if p != nil {
			return p.ID
		}
	case Approval:
		return p.ThreadID
	case *Approval:
		if p != nil {
			return p.ThreadID
		}
	}
	return ""
}
