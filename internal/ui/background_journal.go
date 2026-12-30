package coveui

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/remote"
)

// backgroundClient is the narrow port to the detached desktop-run service.
// Every background turn flows through the Engine journal adapter below; no UI
// code owns background run state, recovery, acknowledgement, or cancellation.
type backgroundClient interface {
	Start(context.Context, string, remote.DesktopRunRequest) error
	Watch(context.Context, string, func(remote.DesktopEvent)) error
	Action(context.Context, string, remote.DesktopAction) error
	Acknowledge(string)
	CloseThread(string)
}

// backgroundRunJournal adapts the detached background-run client service to
// core.RunJournal so background-client turns execute through the Workspace
// Engine's single turn lifecycle, persistence, approvals, questions, and events.
// It also owns the background client port and session cache generation.
type backgroundRunJournal struct {
	app    *App
	mu     sync.Mutex
	client backgroundClient
	gen    string
}

func newBackgroundRunJournal(a *App) *backgroundRunJournal {
	return &backgroundRunJournal{app: a, gen: rand.Text()}
}

func (j *backgroundRunJournal) setClient(client backgroundClient) string {
	j.mu.Lock()
	j.client = client
	j.gen = rand.Text()
	gen := j.gen
	j.mu.Unlock()
	return gen
}

func (j *backgroundRunJournal) currentClient() backgroundClient {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	client := j.client
	j.mu.Unlock()
	return client
}

func (j *backgroundRunJournal) hasClient() bool {
	return j.currentClient() != nil
}

func (j *backgroundRunJournal) sessionCacheGeneration() string {
	if j == nil {
		return ""
	}
	j.mu.Lock()
	gen := j.gen
	j.mu.Unlock()
	return gen
}

func (j *backgroundRunJournal) rotateSessionCacheGeneration() string {
	if j == nil {
		return ""
	}
	j.mu.Lock()
	j.gen = rand.Text()
	gen := j.gen
	j.mu.Unlock()
	return gen
}

// AcceptsNewTurns reports whether new turns should route through the journal.
// Persisted background runs still recover while the preference prefers local
// turns; only new submissions are gated.
func (j *backgroundRunJournal) AcceptsNewTurns() bool {
	if j == nil || j.app == nil {
		return false
	}
	return j.app.usingBackgroundClient() && j.hasClient()
}

func (j *backgroundRunJournal) Submit(ctx context.Context, id string, req core.JournalRunRequest) error {
	client := j.currentClient()
	if j == nil || client == nil {
		return errors.New("background run client unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	baseline := j.captureBaseline(ctx, req)
	if err := ctx.Err(); err != nil {
		return err
	}
	legacy := legacyRunRequestFromJournal(req)
	err := client.Start(ctx, id, remote.DesktopRunRequest{RunRequest: legacy, Baseline: &baseline})
	if errors.Is(err, remote.ErrDesktopStartUnknown) {
		return nil
	}
	return err
}

// legacyRunRequestFromJournal converts the neutral Engine journal request into
// the historical desktop-run wire DTO without changing its JSON field names.
func legacyRunRequestFromJournal(req core.JournalRunRequest) agent.RunRequest {
	return agent.RunRequest{
		GoalResearch:           req.GoalResearch,
		SessionGoal:            req.SessionGoal,
		MonitorTasks:           req.MonitorTasks,
		Provider:               agent.Provider(req.Provider),
		WorktreePath:           req.WorktreePath,
		Prompt:                 req.Prompt,
		Images:                 req.Images,
		Files:                  req.Files,
		SessionID:              req.SessionID,
		ForkSession:            req.ForkSession,
		Model:                  req.Model,
		ServiceTier:            req.ServiceTier,
		Effort:                 req.Effort,
		Mode:                   agent.PermissionMode(req.Mode),
		AddDirs:                req.AddDirs,
		WebSearch:              req.WebSearch,
		HookURL:                req.HookURL,
		ThreadID:               req.ThreadID,
		MCPServers:             req.MCPServers,
		AuthMode:               req.AuthMode,
		Environment:            req.Environment,
		HandoffSnapshot:        req.HandoffSnapshot,
		RequireResume:          req.RequireResume,
		SessionCacheGeneration: req.SessionCacheGeneration,
		ContextWindow:          req.ContextWindow,
	}
}

// captureBaseline snapshots git state before the detached run starts so the
// service request carries the same turn diff baseline as foreground turns.
func (j *backgroundRunJournal) captureBaseline(ctx context.Context, req core.JournalRunRequest) core.JournalDiffBaseline {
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
	client := j.currentClient()
	if j == nil || client == nil || saved == nil {
		return errors.New("background run journal unavailable")
	}
	err := client.Watch(ctx, saved.ID, emit)
	if errors.Is(err, remote.ErrDesktopRunMissing) && ctx.Err() == nil {
		// The service released the journal after the desktop died. Re-submit the
		// persisted request under the same run ID so recovery never duplicates work.
		var req agent.RunRequest
		if unmarshalErr := json.Unmarshal(saved.Request, &req); unmarshalErr == nil {
			startErr := client.Start(ctx, saved.ID, remote.DesktopRunRequest{RunRequest: req})
			if startErr == nil || errors.Is(startErr, remote.ErrDesktopStartUnknown) {
				err = client.Watch(ctx, saved.ID, emit)
			} else {
				err = startErr
			}
		}
	}
	return err
}

func (j *backgroundRunJournal) Action(ctx context.Context, id string, action core.JournalAction) error {
	client := j.currentClient()
	if j == nil || client == nil {
		return errors.New("background run journal unavailable")
	}
	return client.Action(ctx, id, remote.DesktopAction(action))
}

func (j *backgroundRunJournal) Acknowledge(id string) {
	if client := j.currentClient(); client != nil {
		client.Acknowledge(id)
	}
}

func (j *backgroundRunJournal) CloseThread(threadID string) {
	if threadID == "" {
		return
	}
	if client := j.currentClient(); client != nil {
		go client.CloseThread(threadID)
	}
}

// EnableBackgroundRuns connects eligible desktop chat turns to the local serve
// process through the Engine journal adapter.
func (a *App) EnableBackgroundRuns(client backgroundClient) {
	if a == nil {
		return
	}
	j := a.backgroundRunJournal()
	gen := j.setClient(client)
	if eng := a.engineSnapshot(); eng != nil {
		eng.SetSessionCacheGeneration(gen)
		eng.SetJournal(a.backgroundRunJournalForEngine())
	}
}

func (a *App) setBackgroundRuns(on bool) {
	a.BackgroundRuns = on
	// Each runtime can retain an idle ACP process with this session ID. A
	// subsequent turn after a switch must load the latest provider history.
	j := a.backgroundRunJournal()
	gen := j.rotateSessionCacheGeneration()
	if eng := a.engineSnapshot(); eng != nil {
		eng.SetSessionCacheGeneration(gen)
		eng.SetJournal(a.backgroundRunJournalForEngine())
	}
	a.savePreferences()
}

// ResumeBackgroundRuns attaches to persisted background runs after the window
// opens. The current setting applies at submission time, so previously
// submitted turns still reconnect through the Engine journal adapter.
func (a *App) ResumeBackgroundRuns() {
	if a == nil {
		return
	}
	j := a.backgroundRunJournal()
	if !j.hasClient() {
		return
	}
	if eng := a.ensureEngine(); eng != nil {
		eng.SetJournal(a.backgroundRunJournalForEngine())
		a.renderThreadsFromEngine()
		a.markChat()
		a.markSidebar()
	}
}

// backgroundRunJournal returns the App's single Engine journal adapter. It is
// created lazily and owns the background client port and cache generation.
func (a *App) backgroundRunJournal() *backgroundRunJournal {
	if a == nil {
		return nil
	}
	a.backgroundMu.Lock()
	if a.backgroundJournal == nil {
		a.backgroundJournal = newBackgroundRunJournal(a)
	}
	j := a.backgroundJournal
	a.backgroundMu.Unlock()
	return j
}

// backgroundRunJournalForEngine returns the Engine journal adapter whenever a
// background-service client is attached. Recovery of persisted runs works even
// when the preference routes new turns locally; AcceptsNewTurns gates only new
// submissions.
func (a *App) backgroundRunJournalForEngine() core.RunJournal {
	if a == nil || a.PrefsPath == "" {
		return nil
	}
	j := a.backgroundRunJournal()
	if j == nil || !j.hasClient() {
		return nil
	}
	return j
}

// backgroundSessionCacheGeneration returns the generation prefix owned by the
// background journal adapter for Engine construction.
func (a *App) backgroundSessionCacheGeneration() string {
	if j := a.backgroundRunJournal(); j != nil {
		return j.sessionCacheGeneration()
	}
	return ""
}
