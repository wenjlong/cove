package core

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/git"
	"cove/internal/harness"
)

// ThreadByID returns a full copy of thread id including full message transcript and diff metadata.
func (e *Engine) ThreadByID(id string) (Thread, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.threads {
		if t.ID == id {
			snapshot := cloneThread(t, true)
			e.attachCachedCommandsLocked(&snapshot)
			if e.activeRuns[id] == nil {
				if message, ok := textQuestionMessage(t); ok {
					presentMessage(&message)
					snapshot.Messages[len(snapshot.Messages)-1] = message
				}
			}
			return snapshot, nil
		}
	}
	return Thread{}, ErrThreadNotFound
}

// CreateThread creates a new task thread (with an isolated Git worktree when requested),
// persists it, and launches the initial agent turn when Prompt is non-empty.
func (e *Engine) CreateThread(ctx context.Context, in CreateThreadInput) (Thread, error) {
	adapter, err := e.resolveHarness(in.Provider)
	if err != nil {
		return Thread{}, err
	}
	provider := adapter.ID()
	workspaceMode := strings.TrimSpace(in.WorkspaceMode)
	if workspaceMode == "" {
		workspaceMode = "worktree"
	}

	var targetRepo *Repo
	customPath := strings.TrimSpace(in.RepoPath)
	if workspaceMode != "quick" && customPath != "" {
		expanded := expandHomeDir(customPath)
		if reg, err := e.RegisterRepo(ctx, expanded); err == nil {
			targetRepo = &reg
		} else {
			// Allow launching directly in a non-git folder in main mode.
			abs, absErr := filepath.Abs(expanded)
			if absErr == nil {
				targetRepo = &Repo{
					Name:       filepath.Base(abs),
					Path:       abs,
					BaseBranch: "main",
				}
				workspaceMode = "main"
			}
		}
	}

	e.mu.RLock()
	if targetRepo == nil && workspaceMode != "quick" && in.RepoName != "" {
		for i := range e.repos {
			if e.repos[i].Name == in.RepoName || e.repos[i].ID == in.RepoName || filepath.Base(e.repos[i].Path) == in.RepoName {
				r := e.repos[i]
				targetRepo = &r
				break
			}
		}
	}
	wtRoot := e.prefs.WorktreeRoot
	runSetup := e.prefs.RunSetupScript
	e.mu.RUnlock()

	if targetRepo == nil && workspaceMode != "quick" && in.RepoName != "" {
		return Thread{}, ErrRepoNotFound
	}

	if targetRepo != nil && targetRepo.NonGit && workspaceMode == "worktree" {
		// Non-Git and multi-repo parent folders cannot create Git worktrees; run directly in the directory.
		workspaceMode = "main"
	}

	baseBranch := strings.TrimSpace(in.BaseBranch)
	if baseBranch == "" && targetRepo != nil {
		baseBranch = targetRepo.BaseBranch
	}
	if baseBranch == "" && (targetRepo == nil || !targetRepo.NonGit) {
		baseBranch = "main"
	}

	prompt := strings.TrimSpace(in.Prompt)
	title := strings.Join(strings.Fields(prompt), " ")
	if title == "" {
		title = "新会话"
	}
	if rs := []rune(title); len(rs) > 42 {
		title = string(rs[:42])
	}

	branch := baseBranch
	worktreePath := ""
	repoID := ""
	repoName := in.RepoName

	if targetRepo != nil {
		repoID = targetRepo.ID
		repoName = targetRepo.Name
		if workspaceMode == "existing" && strings.TrimSpace(in.WorktreePath) != "" {
			wtPath := expandHomeDir(strings.TrimSpace(in.WorktreePath))
			info, err := git.InspectRepo(ctx, wtPath)
			if err != nil {
				return Thread{}, fmt.Errorf("inspect existing worktree: %w", err)
			}
			worktreePath = info.Root
			if info.CurrentBranch != "" {
				branch = info.CurrentBranch
			}
			workspaceMode = "worktree"
		} else if workspaceMode == "worktree" {
			slug := shortSlug(title)
			if slug == "" {
				slug = randomHex(3)
			}
			desiredBranch := "feat/" + slug
			desiredPath := filepath.Join(expandHomeDir(wtRoot), filepath.Base(targetRepo.Path), slug)
			actualBranch, actualPath, _, err := git.CreateWorktree(ctx, targetRepo.Path, desiredPath, desiredBranch, baseBranch, runSetup)
			if err != nil {
				return Thread{}, fmt.Errorf("create worktree: %w", err)
			}
			worktreePath = actualPath
			branch = actualBranch
		} else {
			worktreePath = targetRepo.Path
		}
	}

	modelID := ""
	if in.ModelID != nil {
		modelID = strings.TrimSpace(*in.ModelID)
	}
	serviceTier := ""
	if in.ServiceTier != nil {
		serviceTier = strings.TrimSpace(*in.ServiceTier)
	}
	selection, err := e.normalizeThreadSelection(ctx, adapter, harness.CatalogScope{WorkspaceDir: worktreePath}, harness.OptionSelection{
		Model:          harness.ModelID(modelID),
		Effort:         harness.EffortID(strings.TrimSpace(in.Effort)),
		PermissionMode: harness.PermissionModeID(strings.TrimSpace(in.PermissionMode)),
		ServiceTier:    harness.ServiceTierID(serviceTier),
	}, true)
	if err != nil {
		return Thread{}, err
	}
	modelLabel := strings.TrimSpace(in.Model)
	if in.ModelID != nil {
		modelLabel = strings.TrimSpace(in.ModelLabel)
		if modelLabel == "" {
			modelLabel = string(selection.Model)
		}
	}
	discoveredCommands := e.discoverCommandsForAdapter(ctx, adapter, worktreePath)
	th := &Thread{
		ID:             "th-" + randomHex(4),
		RepoID:         repoID,
		RepoName:       repoName,
		Title:          title,
		Snippet:        "已创建工作区，准备启动…",
		Branch:         branch,
		BaseBranch:     baseBranch,
		WorktreePath:   worktreePath,
		Workspace:      workspaceMode,
		Provider:       string(provider),
		Model:          modelLabel,
		ModelID:        string(selection.Model),
		Effort:         string(selection.Effort),
		ServiceTier:    string(selection.ServiceTier),
		serviceTier:    string(selection.ServiceTier),
		PermissionMode: harness.PermissionModeID(selection.PermissionMode),
		Status:         "ready",
		UpdatedAt:      time.Now().UTC(),
	}

	e.mu.Lock()
	if len(discoveredCommands) > 0 {
		th.AvailableCommands = append([]harness.SlashCommand{}, discoveredCommands...)
		e.recordCachedCommandsLocked(string(provider), worktreePath, discoveredCommands)
	}
	persistSnap := e.snapshotPersistLocked()
	prevThreads := e.threads
	e.threads = append([]*Thread{th}, e.threads...)
	if err := e.persistLocked(); err != nil {
		e.threads = prevThreads
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Thread{}, wrapPersistFailure(err)
	}
	created := cloneThread(th, true)
	e.attachCachedCommandsLocked(&created)
	e.mu.Unlock()

	e.publishEvent("thread.created", created)

	if prompt != "" {
		if _, err := e.SendMessage(ctx, th.ID, SendMessageInput{Text: prompt}); err != nil {
			return created, err
		}
		return e.ThreadByID(th.ID)
	}
	return created, nil
}

// custom title, or shared unread state.
func (e *Engine) UpdateThread(ctx context.Context, threadID string, in UpdateThreadInput) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return Thread{}, ErrThreadNotFound
	}
	providerRaw, worktreePath := th.Provider, th.WorktreePath
	e.mu.RUnlock()
	adapter, err := e.resolveHarness(providerRaw)
	if err != nil {
		return Thread{}, err
	}
	scope := harness.CatalogScope{WorkspaceDir: worktreePath}
	metaOnly := in.Unread != nil || in.Pinned != nil || in.CustomTitle != nil || in.PermissionMode != nil || in.ServiceTier != nil
	var normalizedPermission *string
	if in.PermissionMode != nil {
		mode, err := e.normalizePermissionInput(ctx, adapter, scope, *in.PermissionMode)
		if err != nil {
			return Thread{}, err
		}
		value := string(mode)
		normalizedPermission = &value
	}
	var normalizedTier *string
	if in.ServiceTier != nil {
		selection, err := normalizeHarnessSelection(ctx, adapter, scope, harness.OptionSelection{
			ServiceTier: harness.ServiceTierID(strings.TrimSpace(*in.ServiceTier)),
		})
		if err != nil {
			return Thread{}, err
		}
		value := string(selection.ServiceTier)
		normalizedTier = &value
	}
	modelBlock := !metaOnly || strings.TrimSpace(in.ModelID) != "" || strings.TrimSpace(in.ModelLabel) != "" || strings.TrimSpace(in.Effort) != ""
	var normalizedModelID, normalizedEffort string
	if modelBlock {
		selection, err := normalizeHarnessSelection(ctx, adapter, scope, harness.OptionSelection{
			Model:  harness.ModelID(strings.TrimSpace(in.ModelID)),
			Effort: harness.EffortID(strings.TrimSpace(in.Effort)),
		})
		if err != nil {
			return Thread{}, err
		}
		normalizedModelID = string(selection.Model)
		normalizedEffort = string(selection.Effort)
	}

	e.mu.Lock()
	th = e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	threadSnap := cloneThreadForRollback(th)
	if in.Unread != nil {
		th.Unread = *in.Unread
	}
	if in.Pinned != nil {
		th.Pinned = *in.Pinned
	}
	if in.CustomTitle != nil {
		th.customTitle = strings.TrimSpace(*in.CustomTitle)
		th.CustomTitle = th.customTitle
	}
	if normalizedPermission != nil {
		th.PermissionMode = harness.PermissionModeID(*normalizedPermission)
	}
	if modelBlock {
		if th.ModelID != normalizedModelID {
			th.serviceTier = ""
			th.ServiceTier = ""
		}
		th.Provider = string(adapter.ID())
		th.ModelID = normalizedModelID
		if lbl := strings.TrimSpace(in.ModelLabel); lbl != "" {
			th.Model = lbl
		} else if th.ModelID != "" {
			th.Model = th.ModelID
		} else {
			th.Model = adapter.Display().Label
		}
		th.Effort = normalizedEffort
	}
	if normalizedTier != nil {
		th.serviceTier = *normalizedTier
		th.ServiceTier = *normalizedTier
	}
	if !metaOnly || in.CustomTitle != nil || in.PermissionMode != nil || in.ServiceTier != nil {
		th.UpdatedAt = time.Now().UTC()
	}
	if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	updated := cloneThread(th, true)
	e.mu.Unlock()

	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return updated, nil
}

func canonicalWorktreePath(p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	// Resolve symlinks (e.g. macOS /var -> /private/var) so paths returned by
	// git.CreateWorktree and git rev-parse compare equal.
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

// DeleteThread deletes threadID from the workspace and removes its persisted
// transcript file (and optionally its isolated Git worktree when removeWorktree is true).
func (e *Engine) DeleteThread(ctx context.Context, threadID string, removeWorktree, discardIgnored bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	path := canonicalWorktreePath(th.WorktreePath)
	if e.removingWorktrees[path] {
		e.mu.Unlock()
		return ErrWorktreeBusy
	}
	removeIDs := map[string]bool{threadID: true}
	if removeWorktree && (th.Workspace == "" || th.Workspace == "worktree") {
		var repoPath string
		base := th.BaseBranch
		for _, r := range e.repos {
			if r.ID == th.RepoID {
				repoPath = r.Path
				base = firstNonEmptyStr(base, r.BaseBranch)
				break
			}
		}
		if repoPath == "" || th.WorktreePath == "" {
			e.mu.Unlock()
			return ErrInvalidFilePath
		}
		for _, other := range e.threads {
			if other.RepoID == th.RepoID && canonicalWorktreePath(other.WorktreePath) == path && (other.Workspace == "" || other.Workspace == "worktree") {
				if e.activeRuns[other.ID] != nil {
					e.mu.Unlock()
					return ErrWorktreeBusy
				}
				removeIDs[other.ID] = true
			}
		}
		if e.removingWorktrees == nil {
			e.removingWorktrees = make(map[string]bool)
		}
		e.removingWorktrees[path] = true
		e.mu.Unlock()
		// A disconnected client must not interrupt Git between removing the
		// checkout and the engine reconciling its saved sessions.
		remove := git.RemoveWorktree
		if discardIgnored {
			remove = git.RemoveWorktreeIncludingIgnored
		}
		_, err := remove(context.WithoutCancel(ctx), repoPath, path, base)
		e.mu.Lock()
		delete(e.removingWorktrees, path)
		if err != nil {
			e.mu.Unlock()
			return err
		}
	}
	persistSnap := e.snapshotPersistLocked()
	prevThreads := slices.Clone(e.threads)
	prevRuns := make(map[string]*activeRun, len(e.activeRuns))
	for id, run := range e.activeRuns {
		prevRuns[id] = run
	}
	run := e.activeRuns[threadID]
	delete(e.activeRuns, threadID)
	releaseProviders := map[string]string{}
	for _, t := range e.threads {
		if removeIDs[t.ID] {
			releaseProviders[t.ID] = t.Provider
		}
	}
	e.threads = slices.DeleteFunc(e.threads, func(t *Thread) bool { return removeIDs[t.ID] })
	e.prunePending = true
	for id := range removeIDs {
		delete(e.dirtyThreads, id)
	}
	if err := e.persistLocked(); err != nil {
		e.threads = prevThreads
		e.activeRuns = prevRuns
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return wrapPersistFailure(err)
	}
	e.mu.Unlock()

	if run != nil {
		run.stop()
	}
	deletedIDs := make([]string, 0, len(removeIDs))
	for id := range removeIDs {
		deletedIDs = append(deletedIDs, id)
	}
	slices.Sort(deletedIDs)
	if closer, ok := e.journal.(interface{ CloseThread(string) }); ok {
		for _, id := range deletedIDs {
			closer.CloseThread(id)
		}
	}
	e.releaseThreads(ctx, deletedIDs, releaseProviders)
	e.publishEvent("workspace.updated", map[string]any{
		"deleted_thread_id":  threadID,
		"deleted_thread_ids": deletedIDs,
	})
	return nil
}

func (e *Engine) findThreadLocked(id string) *Thread {
	for _, t := range e.threads {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (e *Engine) findThreadSnapshotLocked(id string) *Thread {
	if t := e.findThreadLocked(id); t != nil {
		c := cloneThread(t, false)
		return &c
	}
	return nil
}

func cloneThread(t *Thread, includeFull bool) Thread {
	cp := *t
	if t.customTitle != "" {
		cp.Title = t.customTitle
		cp.CustomTitle = t.customTitle
	}
	cp.queue = nil
	cp.CanManageQueue = true
	cp.Permissions = slices.Clone(t.Permissions)
	cp.AvailableCommands = slices.Clone(t.AvailableCommands)
	cp.ReviewNotes = CloneReviewNotes(t.reviewNotes)
	cp.ServiceTiers = slices.Clone(t.ServiceTiers)
	cp.ServiceTier = t.serviceTier
	cp.Tasks = slices.Clone(t.Tasks)
	// An empty array lets clients clear cached queues and distinguish older hosts.
	cp.QueuedMessages = make([]Message, 0, len(t.queue))
	for _, queued := range t.queue {
		qm := queued.message
		if len(queued.input.QuotedFiles) > 0 {
			qm.QuotedFiles = slices.Clone(queued.input.QuotedFiles)
		}
		if qm.PermissionMode == "" && strings.TrimSpace(queued.input.PermissionMode) != "" {
			qm.PermissionMode = parseLegacyPermissionMode(queued.input.PermissionMode)
		}
		cp.QueuedMessages = append(cp.QueuedMessages, qm)
	}
	if includeFull {
		cp.Messages = slices.Clone(t.Messages)
		for i := range cp.Messages {
			presentMessage(&cp.Messages[i])
		}
		cp.Diffs = CloneDiffFiles(t.Diffs)
	} else {
		cp.Messages = nil
		// Keep lightweight file metadata without full line arrays in global snapshots.
		if len(t.Diffs) > 0 {
			cp.Diffs = make([]DiffFile, len(t.Diffs))
			for i, d := range t.Diffs {
				d.Lines = nil
				cp.Diffs[i] = d
			}
		}
	}
	return cp
}
