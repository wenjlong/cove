package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/git"
)

const (
	maxRemoteFileReadBytes  = 512 * 1024
	maxRemoteFileWriteBytes = 2 * 1024 * 1024
)

// UpdateQueue promotes, steers (cancels current run and starts queued prompt), or
// removes a queued follow-up message on a headless engine thread.
func (e *Engine) UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	idx := -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return false, nil
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "promote":
		if idx > 0 {
			item := th.queue[idx]
			th.queue = append([]queuedMessage{item}, append(th.queue[:idx], th.queue[idx+1:]...)...)
		}
		e.persistLocked()
		e.mu.Unlock()
		e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
		return true, nil
	case "remove":
		th.queue = append(th.queue[:idx], th.queue[idx+1:]...)
		e.persistLocked()
		e.mu.Unlock()
		e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
		return true, nil
	case "steer":
		if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
			e.mu.Unlock()
			return false, ErrWorktreeBusy
		}
		if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
			e.mu.Unlock()
			return false, ErrQuestionPending
		}
		item := th.queue[idx]
		active := e.activeRuns[threadID]
		var handle *agent.RunHandle
		if active != nil {
			handle = active.handle
		}
		allowSteer := true
		if raw := strings.TrimSpace(item.input.PermissionMode); raw != "" {
			provider := NormalizeProvider(th.Provider)
			want := agent.NormalizePermissionMode(provider, ParsePermissionMode(raw))
			if want != th.PermissionMode {
				allowSteer = false
			}
		}
		if !allowSteer || active == nil || handle == nil || !handle.CanSteer() {
			e.mu.Unlock()
			return false, nil
		}
		prompt := item.message.Text
		if len(item.input.QuotedFiles) > 0 {
			prompt = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(item.input.QuotedFiles, ", "), prompt)
		}
		prompt, images, _ := AttachmentPrompt(prompt, item.attachments)
		e.mu.Unlock()
		if !handle.Steer(prompt, images) {
			return false, nil
		}
		e.mu.Lock()
		th = e.findThreadLocked(threadID)
		if th == nil {
			e.mu.Unlock()
			return false, ErrThreadNotFound
		}
		if e.activeRuns[threadID] != active {
			e.mu.Unlock()
			return false, nil
		}
		idx = -1
		for i, q := range th.queue {
			if q.message.ID == messageID {
				idx = i
				break
			}
		}
		if idx < 0 {
			e.mu.Unlock()
			return true, nil
		}
		th.queue = append(th.queue[:idx], th.queue[idx+1:]...)
		now := time.Now().UTC()
		if n := len(th.Messages); n > 0 && th.Messages[n-1].Role == "assistant" {
			th.Messages[n-1].IsStreaming = false
		}
		assistantID := "msg-" + randomHex(4)
		th.Messages = append(th.Messages, item.message, Message{
			ID: assistantID, Role: "assistant", IsStreaming: true,
		})
		e.bumpTailMessageRevisionsLocked(threadID, th, 3)
		th.Status = "running"
		th.Snippet = "工作中…"
		th.UpdatedAt = now
		active.messageID = assistantID
		active.stream = agent.TurnStream{}
		active.userMsg = item.message
		active.input = item.input
		active.attachments = item.attachments
		_ = e.persistThreadMessagesLocked(th)
		e.persistLocked()
		e.mu.Unlock()
		e.deltas.flushThread(threadID)
		e.publishEvent("message.created", map[string]any{"thread_id": threadID, "message": item.message})
		e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
		return true, nil
	case "send":
		if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
			e.mu.Unlock()
			return false, ErrWorktreeBusy
		}
		if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
			e.mu.Unlock()
			return false, ErrQuestionPending
		}
		steer := e.onQueueSteer
		e.mu.Unlock()
		if steer != nil && steer(ctx, threadID, messageID) {
			e.mu.Lock()
			if th = e.findThreadLocked(threadID); th != nil {
				th.queue = slices.DeleteFunc(th.queue, func(q queuedMessage) bool { return q.message.ID == messageID })
				e.persistLocked()
			}
			e.mu.Unlock()
			e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
			return true, nil
		}
		e.mu.Lock()
		th = e.findThreadLocked(threadID)
		if th == nil {
			e.mu.Unlock()
			return false, ErrThreadNotFound
		}
		idx = -1
		for i, q := range th.queue {
			if q.message.ID == messageID {
				idx = i
				break
			}
		}
		if idx < 0 {
			e.mu.Unlock()
			return false, nil
		}
		item := th.queue[idx]
		th.queue = append(th.queue[:idx], th.queue[idx+1:]...)
		active := e.activeRuns[threadID]
		var handle *agent.RunHandle
		if active != nil {
			handle = active.handle
		}
		// A queued prompt with a different permission mode must start a fresh turn.
		allowSteer := true
		if raw := strings.TrimSpace(item.input.PermissionMode); raw != "" {
			provider := NormalizeProvider(th.Provider)
			want := agent.NormalizePermissionMode(provider, ParsePermissionMode(raw))
			if want != th.PermissionMode {
				allowSteer = false
			}
		}
		e.persistLocked()
		// Try native live steering before cancelling the active turn.
		if allowSteer && handle != nil {
			prompt := item.message.Text
			if len(item.input.QuotedFiles) > 0 {
				prompt = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(item.input.QuotedFiles, ", "), prompt)
			}
			prompt, images, _ := AttachmentPrompt(prompt, item.attachments)
			e.mu.Unlock()
			if handle.Steer(prompt, images) {
				e.mu.Lock()
				if th = e.findThreadLocked(threadID); th != nil {
					now := time.Now().UTC()
					if n := len(th.Messages); n > 0 && th.Messages[n-1].Role == "assistant" {
						th.Messages[n-1].IsStreaming = false
					}
					assistantID := "msg-" + randomHex(4)
					th.Messages = append(th.Messages, item.message, Message{
						ID: assistantID, Role: "assistant", IsStreaming: true,
					})
					e.bumpTailMessageRevisionsLocked(threadID, th, 3)
					th.Status = "running"
					th.Snippet = "工作中…"
					th.UpdatedAt = now
					if cur := e.activeRuns[threadID]; cur == active {
						cur.messageID = assistantID
						cur.stream = agent.TurnStream{}
						cur.userMsg = item.message
						cur.input = item.input
						cur.attachments = item.attachments
					}
					_ = e.persistThreadMessagesLocked(th)
					e.persistLocked()
				}
				e.mu.Unlock()
				e.deltas.flushThread(threadID)
				e.publishEvent("message.created", map[string]any{"thread_id": threadID, "message": item.message})
				e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
				return true, nil
			}
			e.mu.Lock()
			th = e.findThreadLocked(threadID)
			if th == nil {
				e.mu.Unlock()
				return false, ErrThreadNotFound
			}
			active = e.activeRuns[threadID]
		}
		if active != nil {
			delete(e.activeRuns, threadID)
			th.Status = "ready"
			if len(th.Messages) > 0 {
				last := &th.Messages[len(th.Messages)-1]
				last.IsStreaming = false
				removed := slices.Clone(last.Questions)
				cancelPendingQuestions(removed)
				last.Questions = nil
				if len(removed) > 0 {
					e.recordSkippedQuestionsLocked(threadID, last, removed)
				} else {
					e.bumpMessageRevision(threadID, last.ID)
				}
			}
		} else if len(th.Messages) > 0 {
			if last := &th.Messages[len(th.Messages)-1]; last.IsStreaming {
				last.IsStreaming = false
				removed := slices.Clone(last.Questions)
				cancelPendingQuestions(removed)
				last.Questions = nil
				if len(removed) > 0 {
					e.recordSkippedQuestionsLocked(threadID, last, removed)
				} else {
					e.bumpMessageRevision(threadID, last.ID)
				}
			}
		}
		startErr := e.startTurnLocked(ctx, th, item.message, item.input, item.attachments, false)
		active.stop()
		if startErr != nil {
			e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
			return true, startErr
		}
		e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
		return true, nil
	default:
		e.mu.Unlock()
		return false, fmt.Errorf("unsupported queue action %q", action)
	}
}

// ClearQueue removes every queued follow-up message on threadID atomically.
func (e *Engine) ClearQueue(ctx context.Context, threadID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	if len(th.queue) == 0 {
		e.mu.Unlock()
		return true, nil
	}
	th.queue = nil
	e.persistLocked()
	e.mu.Unlock()
	e.publishEvent("thread.queue", map[string]any{"thread_id": threadID})
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return true, nil
}

// MoveQueuedMessage reorders a queued follow-up to final position index.
func (e *Engine) MoveQueuedMessage(ctx context.Context, threadID, messageID string, index int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	from := -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			from = i
			break
		}
	}
	if from < 0 {
		e.mu.Unlock()
		return false, nil
	}
	item := th.queue[from]
	next := slices.Delete(slices.Clone(th.queue), from, from+1)
	if index < 0 {
		index = 0
	}
	if index > len(next) {
		index = len(next)
	}
	th.queue = slices.Insert(next, index, item)
	e.persistLocked()
	e.mu.Unlock()
	e.publishEvent("thread.queue", map[string]string{"thread_id": threadID})
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return true, nil
}

// SteerThread sends a live in-turn prompt (such as a Codex goal control) to
// the active run without queueing it or cancelling the turn on failure.
func (e *Engine) SteerThread(threadID, prompt string) bool {
	if strings.TrimSpace(prompt) == "" {
		return false
	}
	e.mu.RLock()
	run := e.activeRuns[threadID]
	var handle *agent.RunHandle
	if run != nil {
		handle = run.handle
	}
	e.mu.RUnlock()
	if handle == nil || !handle.CanSteer() {
		return false
	}
	return handle.Steer(prompt, nil)
}

// StopTask asks the active run on threadID to stop one background task.
func (e *Engine) StopTask(threadID, taskID string) bool {
	e.mu.RLock()
	run := e.activeRuns[threadID]
	var handle *agent.RunHandle
	if run != nil {
		handle = run.handle
	}
	e.mu.RUnlock()
	if handle == nil {
		return false
	}
	return handle.StopTask(taskID)
}

// RemoveRepo unregisters a repository from the workspace without deleting files
// on disk. Threads that belong to the removed repository are removed from the
// canonical index as well so desktop and remote views never show orphans.
func (e *Engine) RemoveRepo(_ context.Context, repoID string) error {
	e.mu.Lock()
	idx := -1
	for i, r := range e.repos {
		if r.ID == repoID || r.Name == repoID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return ErrRepoNotFound
	}
	removedRepo := e.repos[idx]
	e.repos = append(e.repos[:idx], e.repos[idx+1:]...)
	var removedThreadIDs []string
	var stoppedRuns []*activeRun
	removeThread := func(id string) {
		if id == "" {
			return
		}
		removedThreadIDs = append(removedThreadIDs, id)
		if run := e.activeRuns[id]; run != nil {
			stoppedRuns = append(stoppedRuns, run)
		}
		delete(e.activeRuns, id)
		delete(e.dirtyThreads, id)
		e.bumpThreadRevision(id)
	}
	e.threads = slices.DeleteFunc(e.threads, func(t *Thread) bool {
		matches := t.RepoID == removedRepo.ID || t.RepoID == repoID ||
			(removedRepo.Name != "" && (t.RepoName == removedRepo.Name || t.RepoID == removedRepo.Name))
		if matches {
			removeThread(t.ID)
		}
		return matches
	})
	e.prunePending = true
	e.persistLocked()
	e.bumpRepoRevision(removedRepo.ID)
	e.bumpIndexRevision()
	e.mu.Unlock()
	for _, run := range stoppedRuns {
		run.stop()
	}
	e.publishEvent("repo.removed", map[string]string{"repo_id": removedRepo.ID})
	if len(removedThreadIDs) > 0 {
		slices.Sort(removedThreadIDs)
		e.publishEvent("workspace.updated", map[string]any{
			"deleted_thread_ids": removedThreadIDs,
		})
	}
	return nil
}

// ListWorktrees lists existing linked Git worktrees for a registered repository.
func (e *Engine) ListWorktrees(ctx context.Context, repoID string) ([]WorktreeEntry, error) {
	e.mu.RLock()
	var repo *Repo
	for i := range e.repos {
		if e.repos[i].ID == repoID || e.repos[i].Name == repoID {
			r := e.repos[i]
			repo = &r
			break
		}
	}
	e.mu.RUnlock()
	if repo == nil {
		return nil, ErrRepoNotFound
	}
	return ListRepoWorktrees(ctx, repo.Path, repo.NonGit)
}

// ListRepoWorktrees returns linked Git worktrees for repoPath, or nil for non-git workspaces.
func ListRepoWorktrees(ctx context.Context, repoPath string, nonGit bool) ([]WorktreeEntry, error) {
	if nonGit {
		return nil, nil
	}
	wts, err := git.ListWorktrees(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	out := make([]WorktreeEntry, 0, len(wts))
	for _, wt := range wts {
		out = append(out, WorktreeEntry{Path: wt.Path, Branch: wt.Branch})
	}
	return out, nil
}

// InspectWorktreeRemoval inspects uncommitted/ignored/unmerged state before deleting a thread worktree.
func (e *Engine) InspectWorktreeRemoval(ctx context.Context, threadID string) (WorktreeRemovalInfo, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return WorktreeRemovalInfo{}, ErrThreadNotFound
	}
	wtPath, branch, base := th.WorktreePath, th.Branch, th.BaseBranch
	repoRoot := ""
	for _, r := range e.repos {
		if r.ID == th.RepoID || r.Name == th.RepoName {
			repoRoot = r.Path
			break
		}
	}
	busySiblings := 0
	for _, other := range e.threads {
		if other.ID != th.ID && other.WorktreePath == wtPath && (other.Status == "running" || other.Status == "waiting") {
			busySiblings++
		}
	}
	e.mu.RUnlock()

	return InspectWorktreeRemovalInfo(ctx, repoRoot, wtPath, branch, base, busySiblings)
}

// InspectWorktreeRemovalInfo summarizes uncommitted, ignored, detached, and unmerged
// state before removing a linked Git worktree.
func InspectWorktreeRemovalInfo(ctx context.Context, repoRoot, wtPath, branch, base string, busySiblings int) (WorktreeRemovalInfo, error) {
	info := WorktreeRemovalInfo{
		WorktreePath: wtPath,
		Branch:       branch,
		BusySiblings: busySiblings,
	}
	if repoRoot == "" || wtPath == "" || repoRoot == wtPath {
		return info, nil
	}
	rem, err := git.InspectWorktreeRemoval(ctx, repoRoot, wtPath, base)
	if err != nil {
		return info, err
	}
	info.Branch = firstNonEmptyStr(rem.Branch, branch)
	info.Dirty = rem.Uncommitted > 0 || rem.Ignored > 0
	info.DirtyCount = rem.Uncommitted + rem.Ignored
	info.Detached = rem.DetachedAtRisk
	info.Unmerged = rem.Unmerged > 0
	info.BranchKept = rem.PreserveBranch
	return info, nil
}

func (e *Engine) threadWorkspaceRoot(threadID string) (string, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		return "", ErrThreadNotFound
	}
	if th.WorktreePath != "" {
		return expandHomeDir(th.WorktreePath), nil
	}
	for _, r := range e.repos {
		if r.ID == th.RepoID && r.Path != "" {
			return expandHomeDir(r.Path), nil
		}
	}
	return "", errors.New("thread has no workspace directory")
}

// ListThreadFiles lists entries inside relDir under the thread's workspace root.
func (e *Engine) ListThreadFiles(_ context.Context, threadID, relDir string) ([]FileEntry, error) {
	rootPath, err := e.threadWorkspaceRoot(threadID)
	if err != nil {
		return nil, err
	}
	return ListWorkspaceFiles(rootPath, relDir)
}

// ReadThreadFile reads a file safely confined to the thread's workspace root.
func (e *Engine) ReadThreadFile(_ context.Context, threadID, relPath string) (FileContent, error) {
	rootPath, err := e.threadWorkspaceRoot(threadID)
	if err != nil {
		return FileContent{}, err
	}
	return ReadWorkspaceFile(rootPath, relPath)
}

// WriteThreadFile writes a text file safely confined to the thread's workspace root.
func (e *Engine) WriteThreadFile(_ context.Context, threadID, relPath, content string) error {
	rootPath, err := e.threadWorkspaceRoot(threadID)
	if err != nil {
		return err
	}
	if err := WriteWorkspaceFile(rootPath, relPath, content); err != nil {
		return err
	}
	e.publishEvent("diff.updated", map[string]string{"thread_id": threadID})
	return nil
}

// ListWorkspaceFiles lists files/directories under relDir within rootPath using os.OpenRoot confinement.
func ListWorkspaceFiles(rootPath, relDir string) ([]FileEntry, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	cleanRel := cleanRelativePath(relDir)
	target := "."
	if cleanRel != "" {
		target = cleanRel
	}
	f, err := root.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dirEntries, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(dirEntries))
	for _, ent := range dirEntries {
		name := ent.Name()
		if name == ".git" {
			continue
		}
		var sz int64
		if info, e := ent.Info(); e == nil && !ent.IsDir() {
			sz = info.Size()
		}
		rel := name
		if cleanRel != "" {
			rel = cleanRel + "/" + name
		}
		out = append(out, FileEntry{
			Name:  name,
			Path:  rel,
			IsDir: ent.IsDir(),
			Size:  sz,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// ReadWorkspaceFile reads relPath inside rootPath using os.OpenRoot so symlinks cannot escape.
func ReadWorkspaceFile(rootPath, relPath string) (FileContent, error) {
	clean := cleanRelativePath(relPath)
	if clean == "" {
		return FileContent{}, errors.New("file path is required")
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return FileContent{}, err
	}
	defer root.Close()
	f, err := root.Open(clean)
	if err != nil {
		return FileContent{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return FileContent{}, err
	}
	if info.IsDir() {
		return FileContent{}, errors.New("path is a directory")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRemoteFileReadBytes+1))
	if err != nil {
		return FileContent{}, err
	}
	truncated := false
	if len(data) > maxRemoteFileReadBytes {
		data = data[:maxRemoteFileReadBytes]
		truncated = true
	}
	isBin := bytes.IndexByte(data, 0) >= 0
	fc := FileContent{
		Path:      clean,
		Size:      info.Size(),
		Binary:    isBin,
		Truncated: truncated,
		ReadOnly:  isBin || truncated,
	}
	if !isBin {
		fc.Content = string(data)
	}
	return fc, nil
}

// WriteWorkspaceFile writes relPath inside rootPath using os.OpenRoot confinement.
func WriteWorkspaceFile(rootPath, relPath, content string) error {
	clean := cleanRelativePath(relPath)
	if clean == "" {
		return errors.New("file path is required")
	}
	if len(content) > maxRemoteFileWriteBytes {
		return errors.New("file content exceeds size limit")
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	if dir := filepath.Dir(filepath.FromSlash(clean)); dir != "." && dir != "" {
		if err := mkdirAllRoot(root, filepath.ToSlash(dir)); err != nil {
			return err
		}
	}
	f, err := root.OpenFile(clean, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(content)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func mkdirAllRoot(root *os.Root, slashDir string) error {
	parts := strings.Split(slashDir, "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur = cur + "/" + p
		}
		if err := root.Mkdir(cur, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

func cleanRelativePath(raw string) string {
	if strings.ContainsRune(raw, 0) {
		return ""
	}
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	s = strings.TrimPrefix(s, "/")
	if s == "" || s == "." {
		return ""
	}
	cleaned := filepath.ToSlash(filepath.Clean(s))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	// Block reading or modifying Git internal metadata/hooks to prevent RCE via
	// .git/config or .git/hooks injection when host runs git commands.
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".git" {
			return ""
		}
	}
	return cleaned
}

// UpsertReviewNote creates or updates an inline diff review note on threadID.
func (e *Engine) UpsertReviewNote(_ context.Context, threadID string, note config.SavedReviewNote) ([]config.SavedReviewNote, error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return nil, ErrThreadNotFound
	}
	th.reviewNotes = UpsertReviewNoteSlice(th.reviewNotes, note)
	th.ReviewNotes = slices.Clone(th.reviewNotes)
	out := slices.Clone(th.reviewNotes)
	e.persistLocked()
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return out, nil
}

// UpsertReviewNoteSlice inserts or replaces note by ID, generating a random ID when empty.
func UpsertReviewNoteSlice(notes []config.SavedReviewNote, note config.SavedReviewNote) []config.SavedReviewNote {
	if strings.TrimSpace(note.ID) == "" {
		note.ID = "rn-" + randomHex(4)
	}
	for i := range notes {
		if notes[i].ID == note.ID {
			notes[i] = note
			return notes
		}
	}
	return append(notes, note)
}

// DeleteReviewNote removes an inline diff review note from threadID.
func (e *Engine) DeleteReviewNote(_ context.Context, threadID, noteID string) ([]config.SavedReviewNote, error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return nil, ErrThreadNotFound
	}
	th.reviewNotes = DeleteReviewNoteSlice(th.reviewNotes, noteID)
	th.ReviewNotes = slices.Clone(th.reviewNotes)
	out := slices.Clone(th.reviewNotes)
	e.persistLocked()
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return out, nil
}

// DeleteReviewNoteSlice removes any review note matching noteID.
func DeleteReviewNoteSlice(notes []config.SavedReviewNote, noteID string) []config.SavedReviewNote {
	return slices.DeleteFunc(notes, func(n config.SavedReviewNote) bool {
		return n.ID == noteID
	})
}

// DiscoveredPR records a PR resolved dynamically from Git remote + branch lookup.
type DiscoveredPR struct {
	URL    string
	Number string
	Slug   string
}

// FetchThreadPR discovers (when prURL is empty) and loads PR status, CI checks,
// and review comments via gh.
func FetchThreadPR(ctx context.Context, wtPath, branch, repoSlug, prURL, prNum string) (PRDetails, *DiscoveredPR, error) {
	var discovered *DiscoveredPR
	if prURL == "" && wtPath != "" {
		if b, _, err := git.CheckoutHead(ctx, wtPath); err == nil && b != "" {
			branch = b
		}
		if repoSlug == "" {
			if info, err := git.InspectRepo(ctx, wtPath); err == nil && info.RemoteSlug != "" {
				repoSlug = info.RemoteSlug
			}
		}
		if repoSlug != "" && branch != "" {
			if found, err := git.FindBranchPR(ctx, repoSlug, branch); err == nil && found != "" {
				prURL = found
				if _, num, ok := git.ParseGitHubPR(prURL); ok {
					prNum = "#" + num
				}
				discovered = &DiscoveredPR{URL: prURL, Number: prNum, Slug: repoSlug}
			}
		}
	}
	if prURL == "" {
		return PRDetails{Found: false}, discovered, nil
	}
	pr, err := git.ReadPullRequest(ctx, prURL)
	if err != nil {
		return PRDetails{Found: true, Number: prNum, URL: prURL}, discovered, err
	}
	if prNum == "" {
		if _, num, ok := git.ParseGitHubPR(prURL); ok {
			prNum = "#" + num
		}
	}
	return PRDetails{
		Found:          true,
		Number:         prNum,
		URL:            prURL,
		Title:          pr.Title,
		State:          pr.State,
		ReviewDecision: pr.ReviewDecision,
		HeadRefName:    pr.HeadRefName,
		HeadRefOID:     pr.HeadRefOID,
		IsDraft:        pr.IsDraft,
		CI:             string(pr.CI),
		Checks:         pr.Checks,
		Comments:       pr.Comments,
		Partial:        pr.Partial,
	}, discovered, nil
}

// ThreadPR fetches Pull Request details, CI checks, and review comments for threadID via gh.
func (e *Engine) ThreadPR(ctx context.Context, threadID string, _ bool) (PRDetails, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return PRDetails{}, ErrThreadNotFound
	}
	prURL, prNum, wtPath, branch := th.PRURL, th.PRNumber, th.WorktreePath, th.Branch
	repoSlug := ""
	for _, r := range e.repos {
		if r.ID == th.RepoID {
			if r.RemoteSlug != "" {
				repoSlug = r.RemoteSlug
			} else if r.saved != nil && r.saved.RemoteSlug != "" {
				repoSlug = r.saved.RemoteSlug
			}
			break
		}
	}
	e.mu.RUnlock()

	details, discovered, err := FetchThreadPR(ctx, wtPath, branch, repoSlug, prURL, prNum)
	if discovered != nil {
		e.mu.Lock()
		if cur := e.findThreadLocked(threadID); cur != nil {
			cur.PRURL = discovered.URL
			cur.PRNumber = discovered.Number
			e.persistLocked()
		}
		e.mu.Unlock()
		e.publishEvent("pr.updated", map[string]string{"thread_id": threadID, "pr_url": discovered.URL})
	}
	return details, err
}

// PRFailedRun reads failed CI workflow logs or requests a rerun via gh.
func (e *Engine) PRFailedRun(ctx context.Context, threadID, runID string, rerun bool) (string, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return "", ErrThreadNotFound
	}
	prURL := th.PRURL
	e.mu.RUnlock()
	if prURL == "" {
		return "", errors.New("thread has no pull request")
	}
	return git.FailedRun(ctx, prURL, runID, rerun)
}

// HostSettings returns host-level workspace and agent preferences.
func (e *Engine) HostSettings(_ context.Context) (HostSettings, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return BuildHostSettings(e.prefs), nil
}

// BuildHostSettings projects persisted preferences onto the HostSettings API DTO.
func BuildHostSettings(prefs config.Preferences) HostSettings {
	defaults := make(map[string]string, len(prefs.DefaultModels))
	for k, v := range prefs.DefaultModels {
		defaults[k] = v
	}
	return HostSettings{
		WorktreeRoot:   prefs.WorktreeRoot,
		RunSetupScript: prefs.RunSetupScript,
		EnabledAgents:  slices.Clone(prefs.EnabledAgents),
		DefaultModels:  defaults,
	}
}

// ApplyHostSettingsUpdate applies partial HostSettingsUpdate changes onto prefs.
func ApplyHostSettingsUpdate(prefs *config.Preferences, in HostSettingsUpdate) {
	if in.WorktreeRoot != nil {
		prefs.WorktreeRoot = strings.TrimSpace(*in.WorktreeRoot)
	}
	if in.RunSetupScript != nil {
		prefs.RunSetupScript = *in.RunSetupScript
	}
	if in.EnabledAgents != nil {
		next := make([]string, 0, len(in.EnabledAgents))
		for _, id := range in.EnabledAgents {
			next = append(next, string(NormalizeProvider(id)))
		}
		prefs.EnabledAgents = next
	}
	if in.DefaultModels != nil {
		if prefs.DefaultModels == nil {
			prefs.DefaultModels = make(map[string]string)
		}
		for k, v := range in.DefaultModels {
			prefs.DefaultModels[string(NormalizeProvider(k))] = strings.TrimSpace(v)
		}
	}
}

// UpdateHostSettings applies partial updates to host workspace/agent settings.
func (e *Engine) UpdateHostSettings(_ context.Context, in HostSettingsUpdate) (HostSettings, error) {
	e.mu.Lock()
	ApplyHostSettingsUpdate(&e.prefs, in)
	e.persistLocked()
	out := BuildHostSettings(e.prefs)
	e.mu.Unlock()
	e.publishEvent("settings.updated", map[string]any{"host": e.host.Name})
	return out, nil
}

// HostAgents returns detailed agent CLI installation and configuration status on the host.
func (e *Engine) HostAgents(ctx context.Context) ([]HostAgentStatus, error) {
	cliMap := agent.DetectCLIs()
	e.mu.RLock()
	catalog := e.agentCatalogLocked(cliMap)
	updateCache := e.agentUpdateCache
	versionCache := e.agentVersionCache
	e.mu.RUnlock()

	return BuildHostAgentStatuses(ctx, catalog, cliMap, updateCache, versionCache), nil
}

// BuildHostAgentStatuses builds HostAgentStatus entries from catalog metadata,
// probing installed CLI versions when cachedVersion does not already supply one.
func BuildHostAgentStatuses(
	ctx context.Context,
	catalog []AgentInfo,
	cliMap map[agent.Provider]agent.CLIStatus,
	updateCache func(provider string) (latestVersion string, updateAvailable bool),
	cachedVersion func(provider string) string,
) []HostAgentStatus {
	updater := agent.NewCLIUpdater()
	out := make([]HostAgentStatus, 0, len(catalog))
	for _, info := range catalog {
		prov := NormalizeProvider(info.ID)
		st := HostAgentStatus{
			ID:           info.ID,
			Name:         info.Name,
			Label:        info.Label,
			Enabled:      info.Enabled,
			Installed:    info.Installed,
			DefaultModel: info.DefaultModel,
			Models:       info.Models,
			Permissions:  info.Permissions,
		}
		if cachedVersion != nil {
			st.Version = strings.TrimSpace(cachedVersion(info.ID))
		}
		if st.Version == "" {
			if cli, ok := cliMap[prov]; ok && cli.Installed {
				probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				if ver, err := updater.ProbeInstalledVersion(probeCtx, prov, cli.Path); err == nil {
					st.Version = ver
				}
				cancel()
			}
		}
		if updateCache != nil {
			if latest, avail := updateCache(info.ID); latest != "" || avail {
				st.LatestVersion = latest
				st.UpdateAvailable = avail
			}
		}
		out = append(out, st)
	}
	return out
}

// HostAgentAction installs or updates a CLI agent on the host and returns its log output.
func (e *Engine) HostAgentAction(ctx context.Context, providerID, action string) (string, error) {
	prov := NormalizeProvider(providerID)
	updater := agent.NewCLIUpdater()
	var plan agent.UpdatePlan
	var err error
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "install":
		plan, err = agent.ResolveInstallPlan(prov, nil)
	case "update":
		cliMap := agent.DetectCLIs()
		cli := cliMap[prov]
		method := agent.DetectInstallMethod(cli.Path)
		plan, err = agent.ResolveUpdatePlan(prov, cli.Path, method, nil)
	default:
		return "", fmt.Errorf("unsupported agent action %q", action)
	}
	if err != nil {
		return "", err
	}
	var logBuf strings.Builder
	err = updater.RunUpdate(ctx, plan, func(line string) {
		logBuf.WriteString(line)
		logBuf.WriteByte('\n')
	})
	e.publishEvent("settings.updated", map[string]any{"provider": string(prov)})
	return logBuf.String(), err
}

// HostQuota queries account usage/quota for installed quota-capable agents on the host.
func (e *Engine) HostQuota(ctx context.Context) ([]HostQuotaEntry, error) {
	cliMap := agent.DetectCLIs()
	e.mu.RLock()
	catalog := e.agentCatalogLocked(cliMap)
	e.mu.RUnlock()
	out := make([]HostQuotaEntry, 0, 4)
	for _, info := range catalog {
		prov := NormalizeProvider(info.ID)
		if !agent.SupportsQuota(prov) {
			continue
		}
		cli := cliMap[prov]
		if !cli.Installed {
			continue
		}
		entry := HostQuotaEntry{
			Provider: info.ID,
			Label:    info.Label,
		}
		qCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		q, err := agent.ReadQuota(qCtx, cli)
		cancel()
		if err != nil {
			entry.Status = "unavailable"
			entry.Error = err.Error()
		} else {
			entry.Status = "ok"
			if len(q.Windows) > 0 {
				w := q.Windows[0]
				entry.UsedPercent = w.UsedPercent
				entry.Summary = fmt.Sprintf("%.0f%%", w.UsedPercent)
				if q.Plan != "" {
					entry.Summary = q.Plan + " · " + entry.Summary
				}
				if !w.ResetsAt.IsZero() {
					entry.ResetText = w.ResetsAt.Local().Format("15:04")
				}
			} else if len(q.Details) > 0 {
				entry.Summary = strings.Join(q.Details, " · ")
			}
		}
		out = append(out, entry)
	}
	return out, nil
}
