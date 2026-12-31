package core

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"cove/internal/git"
)

// worktree path so inbox +/- line counters are accurate immediately on launch.
func (e *Engine) RefreshAllThreadDiffs(ctx context.Context) {
	e.mu.RLock()
	ids := make([]string, 0, len(e.threads))
	for _, t := range e.threads {
		if strings.TrimSpace(t.WorktreePath) != "" {
			ids = append(ids, t.ID)
		}
	}
	e.mu.RUnlock()

	if len(ids) == 0 {
		return
	}

	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func(tid string) {
			defer wg.Done()
			defer func() { <-sem }()
			scanCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			_, _ = e.RefreshThreadDiffs(scanCtx, tid)
		}(id)
	}
	wg.Wait()
	e.publishEvent("workspace.updated", nil)
}

// ListDirectory lists subdirectories under dir (defaulting to the user's home
// ListDirectory lists visible subdirectories under dir (defaulting to the user's home
// directory) and marks which directories are Git repositories so mobile users

// ThreadFileDiff computes live Git changes for threadID and returns the single
// structured DiffFile matching relPath (rejecting path traversal attempts).
func (e *Engine) ThreadFileDiff(ctx context.Context, threadID, relPath string) (DiffFile, error) {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") || strings.HasPrefix(cleaned, "/") {
		return DiffFile{}, ErrInvalidFilePath
	}
	diffs, err := e.RefreshThreadDiffs(ctx, threadID)
	if err != nil {
		return DiffFile{}, err
	}
	for _, d := range diffs {
		if filepath.ToSlash(filepath.Clean(d.Path)) == cleaned {
			return d, nil
		}
	}
	return DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

// RefreshThreadDiffs inspects live git status/diff in threadID's worktree.
func (e *Engine) RefreshThreadDiffs(ctx context.Context, threadID string) ([]DiffFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return nil, ErrThreadNotFound
	}
	wtPath := expandHomeDir(th.WorktreePath)
	baseBranch := th.BaseBranch
	isQuick := th.Workspace == "quick"
	var nonGit bool
	var subRepos []string
	for i := range e.repos {
		if e.repos[i].ID == th.RepoID || (th.RepoID != "" && e.repos[i].Name == th.RepoID) {
			nonGit = e.repos[i].NonGit
			subRepos = slices.Clone(e.repos[i].SubRepos)
			break
		}
	}
	throttle := e.diffThrottle
	diffObs := e.diffObserver
	e.mu.RUnlock()

	if isQuick || strings.TrimSpace(wtPath) == "" {
		return []DiffFile{}, nil
	}
	if nonGit && len(subRepos) == 0 {
		return []DiffFile{}, nil
	}

	if throttle != nil {
		release, err := throttle(ctx)
		if err != nil {
			return nil, err
		}
		if release != nil {
			defer release()
		}
	}

	var (
		changes []git.FileChange
		err     error
	)
	if nonGit {
		changes, err = git.MultiRepoStatusAndDiffs(ctx, wtPath, subRepos)
	} else {
		changes, err = git.StatusAndDiffs(ctx, wtPath, baseBranch)
	}
	if err != nil {
		return nil, err
	}

	diffs := make([]DiffFile, 0, len(changes))
	totalAdd, totalDel := 0, 0
	for i, ch := range changes {
		df := BuildDiffFile(fmt.Sprintf("df-%d", i+1), ch)
		totalAdd += df.Added
		totalDel += df.Deleted
		diffs = append(diffs, df)
	}

	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		th.Diffs = diffs
		th.Added = totalAdd
		th.Deleted = totalDel
	}
	e.mu.Unlock()

	if diffObs != nil {
		diffObs(threadID, changes)
	}
	e.publishEvent("diff.updated", map[string]any{
		"thread_id": threadID,
		"added":     totalAdd,
		"deleted":   totalDel,
		"files":     len(diffs),
	})
	return diffs, nil
}

// CommitAndPush stages, commits, and pushes changes inside threadID's worktree.
func (e *Engine) CommitAndPush(ctx context.Context, threadID, message string) (string, error) {
	out, _, err := e.CommitAndPushWithStatus(ctx, threadID, message, false)
	return out, err
}

// CommitAndPushWithStatus stages, commits, and pushes changes inside threadID's
// worktree, returning whether a push succeeded so desktop hosts can start CI watches.
func (e *Engine) CommitAndPushWithStatus(ctx context.Context, threadID, message string, allowEmpty bool) (string, bool, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return "", false, ErrThreadNotFound
	}
	wtPath, branch := expandHomeDir(th.WorktreePath), th.Branch
	e.mu.RUnlock()

	var (
		out    string
		pushed bool
		err    error
	)
	if allowEmpty {
		out, pushed, err = git.CommitWithPushStatus(ctx, wtPath, branch, message, true)
	} else {
		out, err = git.CommitAndPush(ctx, wtPath, branch, message)
		pushed = err == nil
	}
	if err != nil {
		return "", false, err
	}
	_, _ = e.RefreshThreadDiffs(ctx, threadID)
	return out, pushed, nil
}

// CreatePR creates a GitHub pull request from threadID's branch into BaseBranch.
func (e *Engine) CreatePR(ctx context.Context, threadID, title, body string) (PRResult, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return PRResult{}, ErrThreadNotFound
	}
	wtPath, baseBranch := expandHomeDir(th.WorktreePath), th.BaseBranch
	if baseBranch == "" {
		baseBranch = "main"
	}
	fn := e.createPRFunc
	e.mu.RUnlock()

	res, err := fn(ctx, wtPath, baseBranch, title, body)
	if err != nil {
		return PRResult{}, err
	}

	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		threadSnap := cloneThreadForRollback(th)
		th.PRNumber = res.Number
		th.PRURL = res.URL
		th.Status = "ready"
		th.Snippet = fmt.Sprintf("PR %s 已创建", res.Number)
		th.UpdatedAt = time.Now().UTC()
		if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
			e.mu.Unlock()
			return PRResult{}, err
		}
	}
	e.mu.Unlock()

	e.publishEvent("thread.pr_created", map[string]any{
		"thread_id": threadID,
		"number":    res.Number,
		"url":       res.URL,
	})
	return res, nil
}

// CreatePRViaGH creates a GitHub pull request using the local `gh` CLI.
func CreatePRViaGH(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error) {
	args := []string{"pr", "create", "--base", baseBranch, "--title", title}
	if strings.TrimSpace(body) != "" {
		args = append(args, "--body", body)
	} else {
		args = append(args, "--fill")
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = worktreePath
	out, err := cmd.CombinedOutput()
	if err != nil {
		return PRResult{}, fmt.Errorf("gh pr create failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	urlStr := strings.TrimSpace(string(out))
	num := "#1"
	if idx := strings.LastIndex(urlStr, "/pull/"); idx >= 0 {
		num = "#" + strings.TrimSpace(urlStr[idx+len("/pull/"):])
	}
	return PRResult{Number: num, URL: urlStr}, nil
}
