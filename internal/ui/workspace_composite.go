package coveui

import (
	"context"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

// compositeWorkspace routes real IDs to *core.Engine and Demo Fixture IDs to
// the UI-local in-memory adapter. Views never branch on a demo flag.
type compositeWorkspace struct {
	engine       *engineWorkspaceAdapter
	demo         *demoWorkspaceAdapter
	ensureEngine func() *core.Engine
}

func newCompositeWorkspace(demo *demoWorkspaceAdapter) *compositeWorkspace {
	if demo == nil {
		demo = newDemoWorkspaceAdapter()
	}
	return &compositeWorkspace{engine: &engineWorkspaceAdapter{}, demo: demo}
}

func (w *compositeWorkspace) setEngine(eng *core.Engine) {
	if w == nil || w.engine == nil {
		return
	}
	w.engine.setEngine(eng)
}

func (w *compositeWorkspace) setEnsureEngine(fn func() *core.Engine) {
	if w == nil {
		return
	}
	w.ensureEngine = fn
}

func (w *compositeWorkspace) engineAvailable() bool {
	if w == nil || w.engine == nil {
		return false
	}
	_, err := w.engine.active()
	return err == nil
}

func (w *compositeWorkspace) engineOwnsRepo(repoID string) bool {
	return w != nil && w.engine != nil && w.engine.hasRepo(repoID)
}

func (w *compositeWorkspace) ownsDemoRepo(repoID string) bool {
	if w == nil || w.demo == nil || repoID == "" || w.engineOwnsRepo(repoID) {
		return false
	}
	return w.demo.hasRepo(repoID)
}

func (w *compositeWorkspace) engineOwnsThread(threadID string) bool {
	return w != nil && w.engine != nil && w.engine.hasThread(threadID)
}

func (w *compositeWorkspace) ownsDemoThread(threadID string) bool {
	if w == nil || w.demo == nil || threadID == "" || w.engineOwnsThread(threadID) {
		return false
	}
	return w.demo.hasThread(threadID)
}

func (w *compositeWorkspace) threadBackedByEngine(threadID string) bool {
	return w != nil && !w.ownsDemoThread(threadID)
}

func (w *compositeWorkspace) repoBackedByEngine(repoID string) bool {
	return w != nil && !w.ownsDemoRepo(repoID)
}

func (w *compositeWorkspace) adoptRealRepo(ctx context.Context, in core.Repo) (core.Repo, error) {
	if w == nil || w.engine == nil {
		return core.Repo{}, errWorkspaceUnavailable
	}
	if !w.engineOwnsRepo(in.ID) && w.demo != nil && w.demo.hasRepo(in.ID) {
		// A live repository ID supersedes an onboarding fixture that reused it.
		_ = w.demo.RemoveRepo(ctx, in.ID)
	}
	return w.engine.UpsertRepo(ctx, in)
}

func (w *compositeWorkspace) adoptRealThread(ctx context.Context, in core.Thread) (core.Thread, error) {
	if w == nil || w.engine == nil {
		return core.Thread{}, errWorkspaceUnavailable
	}
	if !w.engineOwnsThread(in.ID) && w.demo != nil && w.demo.hasThread(in.ID) {
		// A live thread ID supersedes an onboarding fixture that reused it.
		_ = w.demo.DeleteThread(ctx, in.ID, false, false)
	}
	return w.engine.RegisterThread(ctx, in)
}

func (w *compositeWorkspace) routeThread(threadID string) workspaceMutator {
	if w.ownsDemoThread(threadID) {
		return w.demo
	}
	return w.engine
}

func (w *compositeWorkspace) routeRepo(repoID string) workspaceMutator {
	if w.ownsDemoRepo(repoID) {
		return w.demo
	}
	return w.engine
}

func (w *compositeWorkspace) Repos() []core.Repo {
	engineRepos := w.engine.Repos()
	demoRepos := w.demo.Repos()
	engineIDs := make(map[string]bool, len(engineRepos))
	out := make([]core.Repo, 0, len(engineRepos)+len(demoRepos))
	for _, repo := range engineRepos {
		engineIDs[repo.ID] = true
		out = append(out, repo)
	}
	for _, repo := range demoRepos {
		if !engineIDs[repo.ID] {
			out = append(out, repo)
		}
	}
	return out
}

func (w *compositeWorkspace) RepoByID(repoID string) (core.Repo, error) {
	if w.ownsDemoRepo(repoID) {
		return w.demo.RepoByID(repoID)
	}
	return w.engine.RepoByID(repoID)
}

func (w *compositeWorkspace) RepoRevision(repoID string) uint64 {
	if w.ownsDemoRepo(repoID) {
		return w.demo.RepoRevision(repoID)
	}
	return w.engine.RepoRevision(repoID)
}

func (w *compositeWorkspace) ThreadIDs() []string {
	engineIDs := w.engine.ThreadIDs()
	demoIDs := w.demo.ThreadIDs()
	seen := make(map[string]bool, len(engineIDs))
	out := make([]string, 0, len(engineIDs)+len(demoIDs))
	for _, id := range engineIDs {
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range demoIDs {
		if !seen[id] {
			out = append(out, id)
		}
	}
	return out
}

func (w *compositeWorkspace) HasThread(threadID string) bool {
	if w == nil {
		return false
	}
	return w.engineOwnsThread(threadID) || (w.demo != nil && w.demo.hasThread(threadID))
}

func (w *compositeWorkspace) ThreadByID(threadID string) (core.Thread, error) {
	if w.ownsDemoThread(threadID) {
		return w.demo.ThreadByID(threadID)
	}
	return w.engine.ThreadByID(threadID)
}

func (w *compositeWorkspace) ThreadHeaderByID(threadID string) (core.Thread, error) {
	if w.ownsDemoThread(threadID) {
		return w.demo.ThreadHeaderByID(threadID)
	}
	return w.engine.ThreadHeaderByID(threadID)
}

func (w *compositeWorkspace) ThreadMessageIDs(threadID string) []string {
	if w.ownsDemoThread(threadID) {
		return w.demo.ThreadMessageIDs(threadID)
	}
	return w.engine.ThreadMessageIDs(threadID)
}

func (w *compositeWorkspace) ThreadMessageByID(threadID, messageID string) (core.Message, error) {
	if w.ownsDemoThread(threadID) {
		return w.demo.ThreadMessageByID(threadID, messageID)
	}
	return w.engine.ThreadMessageByID(threadID, messageID)
}

func (w *compositeWorkspace) PendingApprovals(threadID string) []core.Approval {
	if w.ownsDemoThread(threadID) {
		return w.demo.PendingApprovals(threadID)
	}
	return w.engine.PendingApprovals(threadID)
}

func (w *compositeWorkspace) MessageRevision(threadID, messageID string) uint64 {
	if w.ownsDemoThread(threadID) {
		return w.demo.MessageRevision(threadID, messageID)
	}
	return w.engine.MessageRevision(threadID, messageID)
}

func (w *compositeWorkspace) IndexRevision() uint64 {
	// Combine both revisions so creation/deletion in either adapter invalidates
	// the rendered workspace index.
	return w.engine.IndexRevision() ^ (w.demo.IndexRevision() << 32)
}

func (w *compositeWorkspace) ThreadRevision(threadID string) uint64 {
	if w.ownsDemoThread(threadID) {
		return w.demo.ThreadRevision(threadID)
	}
	return w.engine.ThreadRevision(threadID)
}

func (w *compositeWorkspace) UpsertRepo(ctx context.Context, in core.Repo) (core.Repo, error) {
	if w.ownsDemoRepo(in.ID) || !w.engineAvailable() {
		return w.demo.UpsertRepo(ctx, in)
	}
	return w.engine.UpsertRepo(ctx, in)
}

func (w *compositeWorkspace) RenameRepo(ctx context.Context, repoID, name string) (core.Repo, error) {
	return w.routeRepo(repoID).RenameRepo(ctx, repoID, name)
}

func (w *compositeWorkspace) ReorderRepo(ctx context.Context, repoID string, index int) error {
	return w.routeRepo(repoID).ReorderRepo(ctx, repoID, index)
}

func (w *compositeWorkspace) RemoveRepo(ctx context.Context, repoID string) error {
	return w.routeRepo(repoID).RemoveRepo(ctx, repoID)
}

func (w *compositeWorkspace) CreateThread(ctx context.Context, in threadCreationInput) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, errWorkspaceUnavailable
	}
	if w.ownsDemoThread(in.ID) {
		return w.demo.CreateThread(ctx, in)
	}
	wantEngine := !w.ownsDemoRepo(in.RepoID) && (in.RepoID != "" || in.PreferEngine || w.engineAvailable())
	if w.ownsDemoRepo(in.RepoID) && w.engineOwnsThreadForWorktree(in.RepoID, in.WorktreePath) {
		wantEngine = true
	}
	if wantEngine {
		if !w.engineAvailable() && w.ensureEngine != nil {
			w.ensureEngine()
		}
		if w.engineAvailable() {
			// Engine-owned threads start with an empty canonical transcript;
			// their initial turn path writes the transcript.
			in.Messages = nil
			in.QueuedMessages = nil
			return w.engine.CreateThread(ctx, in)
		}
	}
	return w.demo.CreateThread(ctx, in)
}

func (w *compositeWorkspace) RegisterThread(ctx context.Context, in core.Thread) (core.Thread, error) {
	if w.ownsDemoThread(in.ID) || !w.engineAvailable() {
		return w.demo.RegisterThread(ctx, in)
	}
	if w.ownsDemoRepo(in.RepoID) && !w.engineOwnsThreadForWorktree(in.RepoID, in.WorktreePath) {
		return w.demo.RegisterThread(ctx, in)
	}
	return w.engine.RegisterThread(ctx, in)
}

// ClearDemoFixtures drops all UI-local Demo Fixture values and advances the
// composite index revision so views, tabs, selection, and Sidecars can
// reconcile against the live workspace index.
func (w *compositeWorkspace) ClearDemoFixtures() bool {
	if w == nil || w.demo == nil {
		return false
	}
	return w.demo.Clear()
}

// engineOwnsThreadForWorktree reports whether the Workspace Engine already owns
// a session in the same repository/worktree. New sessions opened beside a live
// Engine session belong to the same live workspace ownership.
func (w *compositeWorkspace) engineOwnsThreadForWorktree(repoID, worktreePath string) bool {
	if w == nil || w.engine == nil || repoID == "" {
		return false
	}
	for _, id := range w.engine.ThreadIDs() {
		th, err := w.engine.ThreadHeaderByID(id)
		if err == nil && th.RepoID == repoID && th.WorktreePath == worktreePath {
			return true
		}
	}
	return false
}

func (w *compositeWorkspace) RenameThread(ctx context.Context, threadID, customTitle string) (core.Thread, error) {
	return w.routeThread(threadID).RenameThread(ctx, threadID, customTitle)
}

func (w *compositeWorkspace) SetThreadGeneratedTitle(ctx context.Context, threadID, title string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadGeneratedTitle(ctx, threadID, title)
}

func (w *compositeWorkspace) SetThreadModel(ctx context.Context, threadID string, in threadModelSelection) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadModel(ctx, threadID, in)
}

func (w *compositeWorkspace) SetThreadServiceTier(ctx context.Context, threadID, tier string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadServiceTier(ctx, threadID, tier)
}

func (w *compositeWorkspace) SetThreadContextWindow(ctx context.Context, threadID, windowID string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadContextWindow(ctx, threadID, windowID)
}

func (w *compositeWorkspace) SetThreadPermission(ctx context.Context, threadID, mode string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadPermission(ctx, threadID, mode)
}

func (w *compositeWorkspace) SetThreadSession(ctx context.Context, threadID, sessionID string, forkPending bool) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadSession(ctx, threadID, sessionID, forkPending)
}

func (w *compositeWorkspace) SetThreadHandoff(ctx context.Context, threadID string, in threadHandoff) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadHandoff(ctx, threadID, in)
}

func (w *compositeWorkspace) SetThreadGoal(ctx context.Context, threadID string, goal *config.SavedGoal) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadGoal(ctx, threadID, goal)
}

func (w *compositeWorkspace) SetThreadUnread(ctx context.Context, threadID string, unread bool) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadUnread(ctx, threadID, unread)
}

func (w *compositeWorkspace) SetThreadPinned(ctx context.Context, threadID string, pinned bool) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadPinned(ctx, threadID, pinned)
}

func (w *compositeWorkspace) ApplyThreadSessionConfig(ctx context.Context, threadID string, in agent.SessionConfig) (core.Thread, error) {
	return w.routeThread(threadID).ApplyThreadSessionConfig(ctx, threadID, in)
}

func (w *compositeWorkspace) SetThreadBranch(ctx context.Context, threadID, branch string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadBranch(ctx, threadID, branch)
}

func (w *compositeWorkspace) SetThreadWorktree(ctx context.Context, threadID, worktreePath string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadWorktree(ctx, threadID, worktreePath)
}

func (w *compositeWorkspace) SetThreadImportedDir(ctx context.Context, threadID, dir string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadImportedDir(ctx, threadID, dir)
}

func (w *compositeWorkspace) SetThreadPullRequest(ctx context.Context, threadID, url, number string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadPullRequest(ctx, threadID, url, number)
}

func (w *compositeWorkspace) SetThreadReviewNotes(ctx context.Context, threadID string, notes []config.SavedReviewNote) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadReviewNotes(ctx, threadID, notes)
}

func (w *compositeWorkspace) SetThreadDiffs(ctx context.Context, threadID string, diffs []core.DiffFile) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadDiffs(ctx, threadID, diffs)
}

func (w *compositeWorkspace) SetMessageChangedFiles(ctx context.Context, threadID, messageID string, files []core.DiffFile) (core.Message, error) {
	return w.routeThread(threadID).SetMessageChangedFiles(ctx, threadID, messageID, files)
}

func (w *compositeWorkspace) RecordMessageCIWatch(ctx context.Context, threadID, messageID string, watch config.SavedCI) (core.Message, error) {
	return w.routeThread(threadID).RecordMessageCIWatch(ctx, threadID, messageID, watch)
}

func (w *compositeWorkspace) SetMessageCreatedPR(ctx context.Context, threadID, messageID string, pr *config.SavedPRBadge) (core.Message, error) {
	return w.routeThread(threadID).SetMessageCreatedPR(ctx, threadID, messageID, pr)
}

func (w *compositeWorkspace) SetMessageApprovals(ctx context.Context, threadID, messageID string, approvals []config.SavedApproval) (core.Message, error) {
	return w.routeThread(threadID).SetMessageApprovals(ctx, threadID, messageID, approvals)
}

func (w *compositeWorkspace) UpdateThreadPermissions(threadID string, permissions []core.PermissionOption) bool {
	return w.routeThread(threadID).UpdateThreadPermissions(threadID, permissions)
}

func (w *compositeWorkspace) SetThreadCacheGeneration(threadID, generation string) {
	w.routeThread(threadID).SetThreadCacheGeneration(threadID, generation)
}

func (w *compositeWorkspace) AnnounceThreadCreated(threadID string) {
	w.routeThread(threadID).AnnounceThreadCreated(threadID)
}

func (w *compositeWorkspace) TouchThread(threadID string) {
	w.routeThread(threadID).TouchThread(threadID)
}

func (w *compositeWorkspace) DeleteThread(ctx context.Context, threadID string, removeWorktree, discardIgnored bool) error {
	return w.routeThread(threadID).DeleteThread(ctx, threadID, removeWorktree, discardIgnored)
}

func (w *compositeWorkspace) SendMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	return w.routeThread(threadID).SendMessage(ctx, threadID, in)
}

func (w *compositeWorkspace) PreviewTurn(ctx context.Context, threadID string, in core.SendMessageInput, locale string) (previewTurnResult, error) {
	return w.routeThread(threadID).PreviewTurn(ctx, threadID, in, locale)
}

func (w *compositeWorkspace) PreviewHook(ctx context.Context, threadID, branch, prompt string) (core.Thread, error) {
	return w.routeThread(threadID).PreviewHook(ctx, threadID, branch, prompt)
}

func (w *compositeWorkspace) EditMessage(ctx context.Context, threadID, messageID string, in core.EditMessageInput) (core.Thread, error) {
	return w.routeThread(threadID).EditMessage(ctx, threadID, messageID, in)
}

func (w *compositeWorkspace) RetryMessage(ctx context.Context, threadID, messageID string, in core.RetryMessageInput) (core.Thread, error) {
	return w.routeThread(threadID).RetryMessage(ctx, threadID, messageID, in)
}

func (w *compositeWorkspace) DeleteMessage(ctx context.Context, threadID, messageID string) (core.Thread, error) {
	return w.routeThread(threadID).DeleteMessage(ctx, threadID, messageID)
}

func (w *compositeWorkspace) AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) (core.Message, error) {
	return w.routeThread(threadID).AnswerQuestion(ctx, threadID, questionID, in)
}

func (w *compositeWorkspace) ResolveApproval(ctx context.Context, threadID, approvalID, decision string) (core.Approval, error) {
	return w.routeThread(threadID).ResolveApproval(ctx, threadID, approvalID, decision)
}

func (w *compositeWorkspace) AddQueuedMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	return w.routeThread(threadID).AddQueuedMessage(ctx, threadID, in)
}

func (w *compositeWorkspace) EditQueuedMessage(ctx context.Context, threadID, messageID string, in core.SendMessageInput) (core.Message, error) {
	return w.routeThread(threadID).EditQueuedMessage(ctx, threadID, messageID, in)
}

func (w *compositeWorkspace) MoveQueuedMessage(ctx context.Context, threadID, messageID string, index int) (bool, error) {
	return w.routeThread(threadID).MoveQueuedMessage(ctx, threadID, messageID, index)
}

func (w *compositeWorkspace) PromoteQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	return w.routeThread(threadID).PromoteQueuedMessage(ctx, threadID, messageID)
}

func (w *compositeWorkspace) SendQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	return w.routeThread(threadID).SendQueuedMessage(ctx, threadID, messageID)
}

func (w *compositeWorkspace) SteerQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	return w.routeThread(threadID).SteerQueuedMessage(ctx, threadID, messageID)
}

func (w *compositeWorkspace) RemoveQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	return w.routeThread(threadID).RemoveQueuedMessage(ctx, threadID, messageID)
}

func (w *compositeWorkspace) ClearQueue(ctx context.Context, threadID string) (bool, error) {
	return w.routeThread(threadID).ClearQueue(ctx, threadID)
}

func (w *compositeWorkspace) SteerThread(threadID, prompt string) bool {
	return w.routeThread(threadID).SteerThread(threadID, prompt)
}

func (w *compositeWorkspace) StopTask(threadID, taskID string) bool {
	return w.routeThread(threadID).StopTask(threadID, taskID)
}

func (w *compositeWorkspace) CancelThread(threadID string) error {
	return w.routeThread(threadID).CancelThread(threadID)
}

func (w *compositeWorkspace) ApplyCIResult(threadID string, in core.CIResult) (bool, error) {
	return w.routeThread(threadID).ApplyCIResult(threadID, in)
}

func (w *compositeWorkspace) HasActiveRun(threadID string) bool {
	return w.routeThread(threadID).HasActiveRun(threadID)
}

func (w *compositeWorkspace) SyncTUISession(ctx context.Context, threadID string, in core.TUISyncInput) (core.TUISyncResult, error) {
	return w.routeThread(threadID).SyncTUISession(ctx, threadID, in)
}

func (w *compositeWorkspace) ImportExternalThread(ctx context.Context, in core.ExternalThreadInput) (core.Thread, error) {
	if w.ownsDemoThread(in.ID) || !w.engineAvailable() {
		return w.demo.ImportExternalThread(ctx, in)
	}
	return w.engine.ImportExternalThread(ctx, in)
}

func (w *compositeWorkspace) SyncExternalThread(ctx context.Context, threadID string, in core.ExternalThreadSyncInput) (core.ExternalThreadSyncResult, error) {
	return w.routeThread(threadID).SyncExternalThread(ctx, threadID, in)
}

func (w *compositeWorkspace) ImportLocalSession(ctx context.Context, in core.LocalSessionImportInput) (core.Thread, error) {
	if w.ownsDemoThread(in.ID) || !w.engineAvailable() {
		return w.demo.ImportLocalSession(ctx, in)
	}
	return w.engine.ImportLocalSession(ctx, in)
}
