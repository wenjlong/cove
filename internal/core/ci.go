package core

import "strings"

// CIResult describes an observed CI check result for a pushed commit. HasPR
// reports whether the result came from a resolved pull request (so an empty
// URL can be attributed to Branch); late commit-only responses leave it false.
type CIResult struct {
	URL    string
	Head   string
	Branch string
	Result string
	HasPR  bool
}

// ApplyCIResult records a CI check result on the matching persisted message
// sidecars and owns the unread transition when a terminal result lands. The UI
// only renders the resulting thread state.
func (e *Engine) ApplyCIResult(threadID string, in CIResult) (bool, error) {
	if e == nil {
		return false, ErrThreadNotFound
	}
	if strings.TrimSpace(in.Head) == "" {
		return false, nil
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	threadSnap := cloneThreadForRollback(th)
	terminal := in.Result == "passed" || in.Result == "failed"
	changed := false
	var changedMessageIDs []string
	for mi := range th.Messages {
		msg := &th.Messages[mi]
		msgChanged := false
		for i := range msg.CI {
			watch := &msg.CI[i]
			if watch.Head != in.Head {
				continue
			}
			if in.HasPR && watch.Branch == in.Branch && watch.URL == "" {
				watch.URL = in.URL
				changed = true
				msgChanged = true
			}
			if watch.URL != in.URL || (!in.HasPR && watch.Result != "") {
				continue
			}
			if terminal && watch.Result != in.Result {
				watch.Result = in.Result
				th.Unread = true
				changed = true
				msgChanged = true
			}
		}
		if msgChanged {
			changedMessageIDs = append(changedMessageIDs, msg.ID)
		}
	}
	if changed {
		if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
			e.mu.Unlock()
			return false, err
		}
		for _, id := range changedMessageIDs {
			e.bumpMessageRevision(threadID, id)
		}
	}
	e.mu.Unlock()
	if changed {
		e.deltas.flushThread(threadID)
		e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	}
	return changed, nil
}
