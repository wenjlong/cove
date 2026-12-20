package remote

import (
	"context"
	"path/filepath"

	"cove/internal/config"
	"cove/internal/core"
)

// WorkspaceBackend is the minimal interface required by remote.Server.
// Both headless *core.Engine (`cove serve`) and desktop Cove's live in-process
// bridge implement this interface so mobile clients can sync directly with
// whichever host runtime is active.
type WorkspaceBackend interface {
	Bus() *core.EventBus
	Snapshot() core.Snapshot
	RefreshAllThreadDiffs(ctx context.Context)
	ListDirectory(dir string) (core.DirListing, error)
	RegisterRepo(ctx context.Context, path string) (core.Repo, error)
	CreateThread(ctx context.Context, in core.CreateThreadInput) (core.Thread, error)
	UpdateThread(ctx context.Context, id string, in core.UpdateThreadInput) (core.Thread, error)
	DeleteThread(ctx context.Context, id string, removeWorktree, discardIgnored bool) error
	ThreadByID(id string) (core.Thread, error)
	RefreshThreadDiffs(ctx context.Context, id string) ([]core.DiffFile, error)
	ThreadFileDiff(ctx context.Context, id, file string) (core.DiffFile, error)
	SendMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error)
	CancelThread(id string) error
	AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) error
	ResolveApproval(id, decision string) (core.Approval, error)
	CommitAndPush(ctx context.Context, threadID, message string) (string, error)
	CreatePR(ctx context.Context, threadID, title, body string) (core.PRResult, error)
}

// Desktop hosts support editing the queue shared with the local workspace.
type queueBackend interface {
	UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error)
}

// extendedWorkspaceBackend adds repo removal, existing worktree management,
// workspace-confined file I/O, inline diff review notes, and PR/CI tracking.
type extendedWorkspaceBackend interface {
	RemoveRepo(ctx context.Context, repoID string) error
	ListWorktrees(ctx context.Context, repoID string) ([]core.WorktreeEntry, error)
	InspectWorktreeRemoval(ctx context.Context, threadID string) (core.WorktreeRemovalInfo, error)
	ListThreadFiles(ctx context.Context, threadID, relDir string) ([]core.FileEntry, error)
	ReadThreadFile(ctx context.Context, threadID, relPath string) (core.FileContent, error)
	WriteThreadFile(ctx context.Context, threadID, relPath, content string) error
	UpsertReviewNote(ctx context.Context, threadID string, note config.SavedReviewNote) ([]config.SavedReviewNote, error)
	DeleteReviewNote(ctx context.Context, threadID, noteID string) ([]config.SavedReviewNote, error)
	ThreadPR(ctx context.Context, threadID string, refresh bool) (core.PRDetails, error)
	PRFailedRun(ctx context.Context, threadID, runID string, rerun bool) (string, error)
}

// hostAdminBackend exposes host settings, CLI agent management, and quota queries.
type hostAdminBackend interface {
	HostSettings(ctx context.Context) (core.HostSettings, error)
	UpdateHostSettings(ctx context.Context, in core.HostSettingsUpdate) (core.HostSettings, error)
	HostAgents(ctx context.Context) ([]core.HostAgentStatus, error)
	HostAgentAction(ctx context.Context, provider, action string) (string, error)
	HostQuota(ctx context.Context) ([]core.HostQuotaEntry, error)
}

// botApprovalBackend is implemented by the attached desktop workspace so the
// resident can unblock desktop-owned Bot tool approvals resolved remotely.
type botApprovalBackend interface {
	ResolveBotApproval(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool
}

var (
	_ WorkspaceBackend         = (*core.Engine)(nil)
	_ queueBackend             = (*core.Engine)(nil)
	_ extendedWorkspaceBackend = (*core.Engine)(nil)
	_ hostAdminBackend         = (*core.Engine)(nil)
	_ botApprovalBackend       = (*core.Engine)(nil)
)

// DefaultAuthPath returns the shared paired-devices store path used by both
// desktop Cove and headless `cove serve` so paired phones stay authenticated.
func DefaultAuthPath() (string, error) {
	prefsPath, err := config.DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(prefsPath), "remote-devices.json"), nil
}
