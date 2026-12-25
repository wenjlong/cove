package coveui

import (
	"slices"

	"cove/internal/core"
)

// RepoSidecar stores ephemeral desktop state attached to one repository ID.
// It is never persisted, synced, or treated as domain truth.
type RepoSidecar struct {
	ScanSeq            uint64
	Collapsed          bool
	WorktreeNames      map[string]string
	CollapsedWorktrees map[string]bool
	Selected           bool
}

// ThreadSidecar stores ephemeral desktop state attached to one canonical
// thread ID. Canonical fields (title, status, queue, goal, metadata) live only
// in the Workspace Engine read value, never here.
type ThreadSidecar struct {
	ManualUnread bool
}

// MessageSidecar stores ephemeral desktop state attached to one message ID.
type MessageSidecar struct {
	ComposerDraft string
}

type sidecarPruneResult struct {
	Repos   []string
	Threads []string
}

// sidecarStore is the single UI-thread-confined store for ephemeral Sidecars.
// It lazily creates entries keyed by repository, thread, and message IDs and
// prunes orphans whenever the workspace index invalidates.
type sidecarStore struct {
	repos    map[string]*RepoSidecar
	threads  map[string]*ThreadSidecar
	messages map[string]map[string]*MessageSidecar
}

func newSidecarStore() *sidecarStore {
	return &sidecarStore{
		repos:    make(map[string]*RepoSidecar),
		threads:  make(map[string]*ThreadSidecar),
		messages: make(map[string]map[string]*MessageSidecar),
	}
}

func (s *sidecarStore) repo(id string) *RepoSidecar {
	if s == nil || id == "" {
		return nil
	}
	if s.repos == nil {
		s.repos = make(map[string]*RepoSidecar)
	}
	if sc := s.repos[id]; sc != nil {
		return sc
	}
	sc := &RepoSidecar{}
	s.repos[id] = sc
	return sc
}

func (s *sidecarStore) thread(id string) *ThreadSidecar {
	if s == nil || id == "" {
		return nil
	}
	if s.threads == nil {
		s.threads = make(map[string]*ThreadSidecar)
	}
	if sc := s.threads[id]; sc != nil {
		return sc
	}
	sc := &ThreadSidecar{}
	s.threads[id] = sc
	return sc
}

func (s *sidecarStore) message(threadID, messageID string) *MessageSidecar {
	if s == nil || threadID == "" || messageID == "" {
		return nil
	}
	if s.messages == nil {
		s.messages = make(map[string]map[string]*MessageSidecar)
	}
	threadMsgs := s.messages[threadID]
	if threadMsgs == nil {
		threadMsgs = make(map[string]*MessageSidecar)
		s.messages[threadID] = threadMsgs
	}
	if sc := threadMsgs[messageID]; sc != nil {
		return sc
	}
	sc := &MessageSidecar{}
	threadMsgs[messageID] = sc
	return sc
}

func (s *sidecarStore) deleteRepo(id string) {
	if s == nil {
		return
	}
	delete(s.repos, id)
}

func (s *sidecarStore) deleteThread(id string) {
	if s == nil {
		return
	}
	delete(s.threads, id)
	delete(s.messages, id)
}

func (s *sidecarStore) len() (repos, threads, messages int) {
	if s == nil {
		return 0, 0, 0
	}
	for _, msgs := range s.messages {
		messages += len(msgs)
	}
	return len(s.repos), len(s.threads), messages
}

// pruneThreadMessages removes message Sidecars that no longer exist in the
// canonical transcript for threadID.
func (s *sidecarStore) pruneThreadMessages(threadID string, msgs []core.Message) {
	if s == nil || threadID == "" {
		return
	}
	threadMsgs := s.messages[threadID]
	if len(threadMsgs) == 0 {
		return
	}
	alive := make(map[string]bool, len(msgs))
	for _, msg := range msgs {
		if msg.ID != "" {
			alive[msg.ID] = true
		}
	}
	for messageID := range threadMsgs {
		if !alive[messageID] {
			delete(threadMsgs, messageID)
		}
	}
	if len(threadMsgs) == 0 {
		delete(s.messages, threadID)
	}
}

// reconcile prunes sidecars whose canonical IDs vanished from the workspace
// reader and also prunes message sidecars missing from their canonical thread.
// Callers invoke it on the UI thread whenever the workspace index invalidates.
func (s *sidecarStore) reconcile(reader workspaceReader) sidecarPruneResult {
	var result sidecarPruneResult
	if s == nil || reader == nil {
		return result
	}
	aliveRepos := make(map[string]bool)
	for _, repo := range reader.Repos() {
		if repo.ID != "" {
			aliveRepos[repo.ID] = true
		}
	}
	for id := range s.repos {
		if !aliveRepos[id] {
			delete(s.repos, id)
			result.Repos = append(result.Repos, id)
		}
	}
	aliveThreads := make(map[string]bool)
	for _, id := range reader.ThreadIDs() {
		if id == "" {
			continue
		}
		aliveThreads[id] = true
	}
	for id := range s.threads {
		if !aliveThreads[id] {
			delete(s.threads, id)
			delete(s.messages, id)
			result.Threads = append(result.Threads, id)
		}
	}
	for threadID, msgs := range s.messages {
		if !aliveThreads[threadID] {
			delete(s.messages, threadID)
			continue
		}
		th, err := reader.ThreadByID(threadID)
		if err != nil {
			delete(s.messages, threadID)
			delete(s.threads, threadID)
			if !slices.Contains(result.Threads, threadID) {
				result.Threads = append(result.Threads, threadID)
			}
			continue
		}
		aliveMessages := make(map[string]bool, len(th.Messages))
		for _, msg := range th.Messages {
			if msg.ID != "" {
				aliveMessages[msg.ID] = true
			}
		}
		for messageID := range msgs {
			if !aliveMessages[messageID] {
				delete(msgs, messageID)
			}
		}
		if len(msgs) == 0 {
			delete(s.messages, threadID)
		}
	}
	return result
}

// fallbackSelection returns preferred when it still exists in ids, otherwise
// the first surviving ID (or "" when empty).
func fallbackSelection(preferred string, ids []string) string {
	if preferred != "" && slices.Contains(ids, preferred) {
		return preferred
	}
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}
