package core

import (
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
