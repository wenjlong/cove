package coveui

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/remote"
)

// backgroundRunJournal adapts the detached background-run client service to
// core.RunJournal so background-client turns execute through the Workspace
// Engine's single turn lifecycle, persistence, approvals, questions, and events.
type backgroundRunJournal struct {
	app    *App
	client backgroundClient
}

func newBackgroundRunJournal(a *App, client backgroundClient) *backgroundRunJournal {
	if client == nil {
		return nil
	}
	return &backgroundRunJournal{app: a, client: client}
}

func (j *backgroundRunJournal) Submit(ctx context.Context, id string, req agent.RunRequest) error {
	if j == nil || j.client == nil {
		return errors.New("background run client unavailable")
	}
	baseline := j.captureBaseline(ctx, req)
	return j.client.Start(ctx, id, remote.DesktopRunRequest{RunRequest: req, Baseline: &baseline})
}

// captureBaseline snapshots git state before the detached run starts, matching
// the legacy background path so inline turn diffs stay scoped to this turn.
func (j *backgroundRunJournal) captureBaseline(ctx context.Context, req agent.RunRequest) core.JournalDiffBaseline {
	baseline := core.JournalDiffBaseline{StartedAt: time.Now().UTC()}
	if j == nil || j.app == nil || req.WorktreePath == "" {
		return baseline
	}
	reader := j.app.workspaceReader()
	baseBranch := ""
	isMultiRepo := false
	var multiSubRepos []string
	hasGitDiffs := true
	if th, err := reader.ThreadByID(req.ThreadID); err == nil {
		baseBranch = th.BaseBranch
		for _, repo := range reader.Repos() {
			if repo.ID != th.RepoID {
				continue
			}
			hasGitDiffs = !repo.NonGit || len(repo.SubRepos) > 0
			isMultiRepo = repo.NonGit && len(repo.SubRepos) > 0
			multiSubRepos = append([]string(nil), repo.SubRepos...)
			break
		}
	}
	if !hasGitDiffs {
		return baseline
	}
	wtPath := expandHome(req.WorktreePath)
	if acquireDiffWorker(ctx) != nil {
		return baseline
	}
	defer releaseDiffWorker()
	if isMultiRepo {
		if changes, err := git.MultiRepoStatusAndDiffs(ctx, wtPath, multiSubRepos); err == nil {
			baseline.Snap = fileChangesSnapshot(changes)
			baseline.Valid = true
		}
	} else {
		baseline.Head = git.HeadSHA(ctx, wtPath)
		baseline.ReflogCount = git.HeadReflogCount(ctx, wtPath)
		if changes, err := git.StatusAndDiffs(ctx, wtPath, baseBranch); err == nil {
			baseline.Snap = fileChangesSnapshot(changes)
			baseline.Valid = true
		}
	}
	return baseline
}

func (j *backgroundRunJournal) ReadRun(ctx context.Context, _ string, saved *config.SavedAgentRun, emit func(core.JournalEvent)) error {
	if j == nil || j.client == nil || saved == nil {
		return errors.New("background run journal unavailable")
	}
	err := j.client.Watch(ctx, saved.ID, emit)
	if errors.Is(err, remote.ErrDesktopRunMissing) && ctx.Err() == nil {
		// The service released the journal after the desktop died. Re-submit the
		// persisted request under the same run ID so recovery never duplicates work.
		var req agent.RunRequest
		if unmarshalErr := json.Unmarshal(saved.Request, &req); unmarshalErr == nil {
			startErr := j.client.Start(ctx, saved.ID, remote.DesktopRunRequest{RunRequest: req})
			if startErr == nil || errors.Is(startErr, remote.ErrDesktopStartUnknown) {
				err = j.client.Watch(ctx, saved.ID, emit)
			} else {
				err = startErr
			}
		}
	}
	return err
}

func (j *backgroundRunJournal) Action(ctx context.Context, id string, action core.JournalAction) error {
	if j == nil || j.client == nil {
		return errors.New("background run journal unavailable")
	}
	return j.client.Action(ctx, id, remote.DesktopAction(action))
}

func (j *backgroundRunJournal) Acknowledge(id string) {
	if j != nil && j.client != nil {
		j.client.Acknowledge(id)
	}
}

// backgroundRunJournalForEngine returns the active background journal when
// background-client mode is enabled for persisted desktop turns.
func (a *App) backgroundRunJournalForEngine() core.RunJournal {
	if a == nil || !a.usingBackgroundClient() {
		return nil
	}
	return newBackgroundRunJournal(a, a.background.client)
}
