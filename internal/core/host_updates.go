package core

import "slices"

// TouchThread publishes thread.updated for a thread whose metadata or
// transcript was synchronized by a host-side mutation (for example desktop TUI
// capture or a host-side edit mirrored into the Engine).
func (e *Engine) TouchThread(threadID string) {
	if e == nil || threadID == "" {
		return
	}
	e.mu.RLock()
	exists := e.findThreadLocked(threadID) != nil
	e.mu.RUnlock()
	if !exists {
		return
	}
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
}

// AnnounceThreadCreated publishes thread.created for a host-created thread that
// has just been registered with the Engine, once its canonical snapshot exists.
func (e *Engine) AnnounceThreadCreated(threadID string) {
	if e == nil || threadID == "" {
		return
	}
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	var created Thread
	if th != nil {
		created = cloneThread(th, false)
	}
	e.mu.RUnlock()
	if th == nil {
		return
	}
	e.publishEvent("thread.created", created)
}

// UpdateThreadPermissions replaces a thread's advertised workspace permission
// modes and publishes thread.updated when they change.
func (e *Engine) UpdateThreadPermissions(threadID string, permissions []PermissionOption) bool {
	if e == nil || threadID == "" {
		return false
	}
	next := slices.Clone(permissions)
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false
	}
	if slices.Equal(th.Permissions, next) {
		e.mu.Unlock()
		return false
	}
	th.Permissions = next
	e.mu.Unlock()
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return true
}
