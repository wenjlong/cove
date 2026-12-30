package coveui

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

// workspaceReader is the UI-owned read seam over canonical Workspace values.
// Reads are ordered identities plus per-ID immutable pulls; rendering never
// owns or persists domain state.
type workspaceReader interface {
	Repos() []core.Repo
	RepoByID(repoID string) (core.Repo, error)
	RepoRevision(repoID string) uint64
	ThreadIDs() []string
	ThreadByID(threadID string) (core.Thread, error)
	ThreadHeaderByID(threadID string) (core.Thread, error)
	ThreadMessageIDs(threadID string) []string
	ThreadMessageByID(threadID, messageID string) (core.Message, error)
	PendingApprovals(threadID string) []core.Approval
	HasThread(threadID string) bool
	IndexRevision() uint64
	ThreadRevision(threadID string) uint64
	MessageRevision(threadID, messageID string) uint64
}

// workspaceMutator is the UI-owned typed semantic mutation seam. Mutations
// commit and persist before returning and before observers observe their
// invalidation. Callers use the returned canonical value rather than patching
// speculative UI copies.
type workspaceMutator interface {
	UpsertRepo(ctx context.Context, in core.Repo) (core.Repo, error)
	RenameRepo(ctx context.Context, repoID, name string) (core.Repo, error)
	ReorderRepo(ctx context.Context, repoID string, index int) error
	RemoveRepo(ctx context.Context, repoID string) error

	CreateThread(ctx context.Context, in threadCreationInput) (core.Thread, error)
	RegisterThread(ctx context.Context, in core.Thread) (core.Thread, error)
	RenameThread(ctx context.Context, threadID, customTitle string) (core.Thread, error)
	SetThreadGeneratedTitle(ctx context.Context, threadID, title string) (core.Thread, error)
	SetThreadModel(ctx context.Context, threadID string, in threadModelSelection) (core.Thread, error)
	SetThreadServiceTier(ctx context.Context, threadID, tier string) (core.Thread, error)
	SetThreadContextWindow(ctx context.Context, threadID, windowID string) (core.Thread, error)
	SetThreadPermission(ctx context.Context, threadID, mode string) (core.Thread, error)
	SetThreadSession(ctx context.Context, threadID, sessionID string, forkPending bool) (core.Thread, error)
	SetThreadHandoff(ctx context.Context, threadID string, in threadHandoff) (core.Thread, error)
	SetThreadGoal(ctx context.Context, threadID string, goal *config.SavedGoal) (core.Thread, error)
	SetThreadUnread(ctx context.Context, threadID string, unread bool) (core.Thread, error)
	SetThreadPinned(ctx context.Context, threadID string, pinned bool) (core.Thread, error)
	SetThreadBranch(ctx context.Context, threadID, branch string) (core.Thread, error)
	SetThreadWorktree(ctx context.Context, threadID, worktreePath string) (core.Thread, error)
	SetThreadImportedDir(ctx context.Context, threadID, dir string) (core.Thread, error)
	SetThreadPullRequest(ctx context.Context, threadID, url, number string) (core.Thread, error)
	SetThreadReviewNotes(ctx context.Context, threadID string, notes []config.SavedReviewNote) (core.Thread, error)
	SetThreadDiffs(ctx context.Context, threadID string, diffs []core.DiffFile) (core.Thread, error)
	SetMessageChangedFiles(ctx context.Context, threadID, messageID string, files []core.DiffFile) (core.Message, error)
	RecordMessageCIWatch(ctx context.Context, threadID, messageID string, watch config.SavedCI) (core.Message, error)
	SetMessageCreatedPR(ctx context.Context, threadID, messageID string, pr *config.SavedPRBadge) (core.Message, error)
	SetMessageApprovals(ctx context.Context, threadID, messageID string, approvals []config.SavedApproval) (core.Message, error)
	ApplyThreadSessionConfig(ctx context.Context, threadID string, in agent.SessionConfig) (core.Thread, error)
	UpdateThreadPermissions(threadID string, permissions []core.PermissionOption) bool
	SetThreadCacheGeneration(threadID, generation string)
	AnnounceThreadCreated(threadID string)
	TouchThread(threadID string)
	DeleteThread(ctx context.Context, threadID string, removeWorktree, discardIgnored bool) error

	SendMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error)
	// PreviewTurn commits a typed UI-local preview prompt/reply turn for the
	// thread's owning adapter, returning the committed thread plus any preview
	// terminal lines to project into ephemeral UI state.
	PreviewTurn(ctx context.Context, threadID string, in core.SendMessageInput, locale string) (previewTurnResult, error)
	// PreviewHook commits a typed preview hook prompt and pending approval for
	// the thread's owning adapter and returns the committed thread.
	PreviewHook(ctx context.Context, threadID, branch, prompt string) (core.Thread, error)
	EditMessage(ctx context.Context, threadID, messageID string, in core.EditMessageInput) (core.Thread, error)
	RetryMessage(ctx context.Context, threadID, messageID string, in core.RetryMessageInput) (core.Thread, error)
	DeleteMessage(ctx context.Context, threadID, messageID string) (core.Thread, error)
	AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) (core.Message, error)
	ResolveApproval(ctx context.Context, threadID, approvalID, decision string) (core.Approval, error)
	AddQueuedMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error)
	EditQueuedMessage(ctx context.Context, threadID, messageID string, in core.SendMessageInput) (core.Message, error)
	MoveQueuedMessage(ctx context.Context, threadID, messageID string, index int) (bool, error)
	PromoteQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error)
	SendQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error)
	SteerQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error)
	RemoveQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error)
	ClearQueue(ctx context.Context, threadID string) (bool, error)
	SteerThread(threadID, prompt string) bool
	StopTask(threadID, taskID string) bool
	CancelThread(threadID string) error
	ApplyCIResult(threadID string, in core.CIResult) (bool, error)
	HasActiveRun(threadID string) bool

	SyncTUISession(ctx context.Context, threadID string, in core.TUISyncInput) (core.TUISyncResult, error)
	ImportExternalThread(ctx context.Context, in core.ExternalThreadInput) (core.Thread, error)
	SyncExternalThread(ctx context.Context, threadID string, in core.ExternalThreadSyncInput) (core.ExternalThreadSyncResult, error)
	ImportLocalSession(ctx context.Context, in core.LocalSessionImportInput) (core.Thread, error)
}

type threadModelSelection struct {
	Provider    string
	ModelID     string
	ModelLabel  string
	Effort      string
	ServiceTier string
}

type threadHandoff struct {
	Source string
	Goal   string
}

// threadCreationInput is the typed semantic creation/registration input for a
// newly created desktop workspace thread. Creation flows construct this from
// their explicit workspace values instead of converting a transient view.
type threadCreationInput struct {
	ID                string
	RepoID            string
	RepoName          string
	Title             string
	CustomTitle       string
	Branch            string
	BaseBranch        string
	WorktreePath      string
	Workspace         string
	Provider          string
	ModelID           string
	ModelLabel        string
	Effort            string
	ServiceTier       string
	PermissionMode    string
	Status            string
	SessionID         string
	ForkPending       bool
	Pinned            bool
	Unread            bool
	HandoffSource     string
	HandoffGoal       string
	ImportedDir       *string
	Goal              *config.SavedGoal
	ReviewNotes       []config.SavedReviewNote
	Permissions       []core.PermissionOption
	AvailableCommands []agent.SlashCommand
	CacheGeneration   string
	Diffs             []core.DiffFile
	Messages          []core.Message
	QueuedMessages    []core.Message
	// PreferEngine requests Engine ownership for quick-chat creation when the
	// host has a live turn runner or background journal policy.
	PreferEngine bool
}

// record converts the typed creation input into the canonical registration
// record owned by the selected workspace adapter.
func (in threadCreationInput) record() core.Thread {
	status := "ready"
	if in.Status == "waiting" {
		status = "waiting"
	}
	return core.Thread{
		ID:                in.ID,
		RepoID:            in.RepoID,
		RepoName:          in.RepoName,
		Title:             in.Title,
		CustomTitle:       in.CustomTitle,
		Branch:            in.Branch,
		BaseBranch:        in.BaseBranch,
		WorktreePath:      in.WorktreePath,
		Workspace:         in.Workspace,
		Provider:          in.Provider,
		Model:             in.ModelLabel,
		ModelID:           in.ModelID,
		Effort:            in.Effort,
		ServiceTier:       in.ServiceTier,
		PermissionMode:    agent.ParsePermissionMode(in.PermissionMode),
		SessionID:         in.SessionID,
		ForkPending:       in.ForkPending,
		Pinned:            in.Pinned,
		Unread:            in.Unread,
		Status:            status,
		HandoffSource:     in.HandoffSource,
		HandoffGoal:       in.HandoffGoal,
		ImportedDir:       in.ImportedDir,
		Goal:              in.Goal,
		ReviewNotes:       core.CloneReviewNotes(in.ReviewNotes),
		Permissions:       append([]core.PermissionOption(nil), in.Permissions...),
		AvailableCommands: append([]agent.SlashCommand(nil), in.AvailableCommands...),
		CacheGeneration:   in.CacheGeneration,
		Diffs:             core.CloneDiffFiles(in.Diffs),
		Messages:          append([]core.Message(nil), in.Messages...),
		QueuedMessages:    append([]core.Message(nil), in.QueuedMessages...),
	}
}

// previewCreationMessages builds the canonical initial preview transcript for a
// newly created Demo Fixture thread from explicit semantic creation values.
func previewCreationMessages(userID, prompt string, atts []Attachment, replyID, replyText string, streaming bool) []core.Message {
	user := core.Message{ID: userID, Role: "user", Text: prompt}
	for _, att := range atts {
		if att.Path == "" {
			continue
		}
		if att.IsImage {
			user.ImageFiles = append(user.ImageFiles, att.Path)
		} else {
			user.AttachmentFiles = append(user.AttachmentFiles, att.Path)
		}
	}
	return []core.Message{
		user,
		{ID: replyID, Role: "assistant", Text: replyText, IsStreaming: streaming},
	}
}

// creationWorkDir resolves the working directory used for provider permission
// metadata on a newly created thread without reading any transient view.
func (a *App) creationWorkDir(in threadCreationInput) string {
	if in.ImportedDir != nil {
		return *in.ImportedDir
	}
	if p := strings.TrimSpace(in.WorktreePath); p != "" {
		return expandHome(p)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return ""
}

// previewTurnResult carries the committed preview thread plus preview terminal
// log lines that the UI projects into ephemeral thread Sidecar state.
type previewTurnResult struct {
	Thread       core.Thread
	TerminalLogs []string
}

// workspace combines the read and mutation seams. Views depend only on
// workspaceReader; mutation handlers depend only on workspaceMutator. The
// composite implementation routes by ID ownership.
type workspace interface {
	workspaceReader
	workspaceMutator
}

var errWorkspaceUnavailable = errors.New("workspace engine unavailable")

func normalizeWorkspaceContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// validateWorkspaceRepo rejects canonical repository records without an ID.
func validateWorkspaceRepo(in core.Repo) error {
	if in.ID == "" {
		return errors.New("repo id is required")
	}
	return nil
}

// engineWorkspaceAdapter adapts *core.Engine to the UI workspace seam.
type engineWorkspaceAdapter struct {
	mu     sync.RWMutex
	engine *core.Engine
}

func (w *engineWorkspaceAdapter) setEngine(eng *core.Engine) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.engine = eng
	w.mu.Unlock()
}

func (w *engineWorkspaceAdapter) active() (*core.Engine, error) {
	if w == nil {
		return nil, errWorkspaceUnavailable
	}
	w.mu.RLock()
	eng := w.engine
	w.mu.RUnlock()
	if eng == nil {
		return nil, errWorkspaceUnavailable
	}
	return eng, nil
}

func (w *engineWorkspaceAdapter) Repos() []core.Repo {
	eng, err := w.active()
	if err != nil {
		return nil
	}
	return eng.Repos()
}

func (w *engineWorkspaceAdapter) RepoByID(repoID string) (core.Repo, error) {
	eng, err := w.active()
	if err != nil {
		return core.Repo{}, err
	}
	return eng.WorkspaceRepoByID(repoID)
}

func (w *engineWorkspaceAdapter) RepoRevision(repoID string) uint64 {
	eng, err := w.active()
	if err != nil {
		return 0
	}
	return eng.RepoRevision(repoID)
}

func (w *engineWorkspaceAdapter) ThreadIDs() []string {
	eng, err := w.active()
	if err != nil {
		return nil
	}
	return eng.ThreadIDs()
}

func (w *engineWorkspaceAdapter) ThreadByID(threadID string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	return eng.WorkspaceThreadByID(threadID)
}

func (w *engineWorkspaceAdapter) ThreadHeaderByID(threadID string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	return eng.WorkspaceThreadHeaderByID(threadID)
}

func (w *engineWorkspaceAdapter) ThreadMessageIDs(threadID string) []string {
	eng, err := w.active()
	if err != nil {
		return nil
	}
	return eng.WorkspaceThreadMessageIDs(threadID)
}

func (w *engineWorkspaceAdapter) ThreadMessageByID(threadID, messageID string) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	return eng.WorkspaceThreadMessageByID(threadID, messageID)
}

func (w *engineWorkspaceAdapter) MessageRevision(threadID, messageID string) uint64 {
	eng, err := w.active()
	if err != nil {
		return 0
	}
	return eng.MessageRevision(threadID, messageID)
}

func (w *engineWorkspaceAdapter) hasRepo(repoID string) bool {
	eng, err := w.active()
	if err != nil {
		return false
	}
	return eng.HasRepo(repoID)
}

func (w *engineWorkspaceAdapter) HasThread(threadID string) bool {
	return w.hasThread(threadID)
}

func (w *engineWorkspaceAdapter) hasThread(threadID string) bool {
	eng, err := w.active()
	if err != nil {
		return false
	}
	return eng.HasThread(threadID)
}

func (w *engineWorkspaceAdapter) canonicalThread(threadID string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	return eng.WorkspaceThreadByID(threadID)
}

func (w *engineWorkspaceAdapter) IndexRevision() uint64 {
	eng, err := w.active()
	if err != nil {
		return 0
	}
	return eng.IndexRevision()
}

func (w *engineWorkspaceAdapter) ThreadRevision(threadID string) uint64 {
	eng, err := w.active()
	if err != nil {
		return 0
	}
	return eng.ThreadRevision(threadID)
}

func (w *engineWorkspaceAdapter) UpsertRepo(_ context.Context, in core.Repo) (core.Repo, error) {
	if err := validateWorkspaceRepo(in); err != nil {
		return core.Repo{}, err
	}
	eng, err := w.active()
	if err != nil {
		return core.Repo{}, err
	}
	return eng.UpsertRepo(in)
}

func (w *engineWorkspaceAdapter) RenameRepo(ctx context.Context, repoID, name string) (core.Repo, error) {
	eng, err := w.active()
	if err != nil {
		return core.Repo{}, err
	}
	return eng.RenameRepo(normalizeWorkspaceContext(ctx), repoID, name)
}

func (w *engineWorkspaceAdapter) ReorderRepo(ctx context.Context, repoID string, index int) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.ReorderRepo(normalizeWorkspaceContext(ctx), repoID, index)
}

func (w *engineWorkspaceAdapter) RemoveRepo(ctx context.Context, repoID string) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.RemoveRepo(normalizeWorkspaceContext(ctx), repoID)
}

func (w *engineWorkspaceAdapter) CreateThread(_ context.Context, in threadCreationInput) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.RegisterDesktopThread(in.record()); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(in.ID)
}

func (w *engineWorkspaceAdapter) RegisterThread(_ context.Context, in core.Thread) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.RegisterDesktopThread(in); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(in.ID)
}

func (w *engineWorkspaceAdapter) RenameThread(ctx context.Context, threadID, customTitle string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.RenameThread(normalizeWorkspaceContext(ctx), threadID, customTitle); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadGeneratedTitle(ctx context.Context, threadID, title string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadGeneratedTitle(normalizeWorkspaceContext(ctx), threadID, title); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadModel(ctx context.Context, threadID string, in threadModelSelection) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadModel(normalizeWorkspaceContext(ctx), threadID, core.ThreadModelInput{
		Provider: in.Provider, ModelID: in.ModelID, ModelLabel: in.ModelLabel, Effort: in.Effort, ServiceTier: in.ServiceTier,
	}); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadServiceTier(ctx context.Context, threadID, tier string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadServiceTier(normalizeWorkspaceContext(ctx), threadID, tier); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadContextWindow(ctx context.Context, threadID, windowID string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadContextWindow(normalizeWorkspaceContext(ctx), threadID, windowID); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadPermission(ctx context.Context, threadID, mode string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadPermission(normalizeWorkspaceContext(ctx), threadID, mode); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadSession(ctx context.Context, threadID, sessionID string, forkPending bool) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadSession(normalizeWorkspaceContext(ctx), threadID, sessionID, forkPending); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadHandoff(ctx context.Context, threadID string, in threadHandoff) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadHandoff(normalizeWorkspaceContext(ctx), threadID, core.ThreadHandoffInput{
		Source: in.Source, Goal: in.Goal,
	}); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadGoal(ctx context.Context, threadID string, goal *config.SavedGoal) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadGoal(normalizeWorkspaceContext(ctx), threadID, goal); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadUnread(ctx context.Context, threadID string, unread bool) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadUnread(normalizeWorkspaceContext(ctx), threadID, unread); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadPinned(ctx context.Context, threadID string, pinned bool) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadPinned(normalizeWorkspaceContext(ctx), threadID, pinned); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) ApplyThreadSessionConfig(ctx context.Context, threadID string, in agent.SessionConfig) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.ApplyThreadSessionConfig(normalizeWorkspaceContext(ctx), threadID, in); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadBranch(ctx context.Context, threadID, branch string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadBranch(normalizeWorkspaceContext(ctx), threadID, branch); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadWorktree(ctx context.Context, threadID, worktreePath string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadWorktree(normalizeWorkspaceContext(ctx), threadID, worktreePath); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadImportedDir(ctx context.Context, threadID, dir string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadImportedDir(normalizeWorkspaceContext(ctx), threadID, dir); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadPullRequest(ctx context.Context, threadID, url, number string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadPullRequest(normalizeWorkspaceContext(ctx), threadID, url, number); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadReviewNotes(ctx context.Context, threadID string, notes []config.SavedReviewNote) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadReviewNotes(normalizeWorkspaceContext(ctx), threadID, notes); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadDiffs(ctx context.Context, threadID string, diffs []core.DiffFile) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.SetThreadDiffs(normalizeWorkspaceContext(ctx), threadID, diffs); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetMessageChangedFiles(ctx context.Context, threadID, messageID string, files []core.DiffFile) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	if _, err := eng.SetMessageChangedFiles(normalizeWorkspaceContext(ctx), threadID, messageID, files); err != nil {
		return core.Message{}, err
	}
	return eng.WorkspaceThreadMessageByID(threadID, messageID)
}

func (w *engineWorkspaceAdapter) RecordMessageCIWatch(ctx context.Context, threadID, messageID string, watch config.SavedCI) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	if _, err := eng.RecordMessageCIWatch(normalizeWorkspaceContext(ctx), threadID, messageID, watch); err != nil {
		return core.Message{}, err
	}
	return eng.WorkspaceThreadMessageByID(threadID, messageID)
}

func (w *engineWorkspaceAdapter) SetMessageCreatedPR(ctx context.Context, threadID, messageID string, pr *config.SavedPRBadge) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	if _, err := eng.SetMessageCreatedPR(normalizeWorkspaceContext(ctx), threadID, messageID, pr); err != nil {
		return core.Message{}, err
	}
	return eng.WorkspaceThreadMessageByID(threadID, messageID)
}

func (w *engineWorkspaceAdapter) SetMessageApprovals(ctx context.Context, threadID, messageID string, approvals []config.SavedApproval) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	if _, err := eng.SetMessageApprovals(normalizeWorkspaceContext(ctx), threadID, messageID, approvals); err != nil {
		return core.Message{}, err
	}
	return eng.WorkspaceThreadMessageByID(threadID, messageID)
}

func (w *engineWorkspaceAdapter) UpdateThreadPermissions(threadID string, permissions []core.PermissionOption) bool {
	eng, err := w.active()
	if err != nil {
		return false
	}
	return eng.UpdateThreadPermissions(threadID, permissions)
}

func (w *engineWorkspaceAdapter) SetThreadCacheGeneration(threadID, generation string) {
	if eng, err := w.active(); err == nil {
		eng.SetThreadCacheGeneration(threadID, generation)
	}
}

func (w *engineWorkspaceAdapter) AnnounceThreadCreated(threadID string) {
	if eng, err := w.active(); err == nil {
		eng.AnnounceThreadCreated(threadID)
	}
}

func (w *engineWorkspaceAdapter) TouchThread(threadID string) {
	if eng, err := w.active(); err == nil {
		eng.TouchThread(threadID)
	}
}

func (w *engineWorkspaceAdapter) DeleteThread(ctx context.Context, threadID string, removeWorktree, discardIgnored bool) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.DeleteThread(normalizeWorkspaceContext(ctx), threadID, removeWorktree, discardIgnored)
}

func (w *engineWorkspaceAdapter) SendMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	return eng.SendMessage(normalizeWorkspaceContext(ctx), threadID, in)
}

// PreviewTurn on an Engine-owned thread executes the typed send-turn semantic
// operation through the Workspace Engine; preview UI synthesis itself belongs
// to the Demo Fixture adapter.
func (w *engineWorkspaceAdapter) PreviewTurn(ctx context.Context, threadID string, in core.SendMessageInput, _ string) (previewTurnResult, error) {
	if _, err := w.SendMessage(ctx, threadID, in); err != nil {
		return previewTurnResult{}, err
	}
	th, err := w.canonicalThread(threadID)
	if err != nil {
		return previewTurnResult{}, err
	}
	return previewTurnResult{Thread: th}, nil
}

// PreviewHook on an Engine-owned thread records a canonical pending hook
// approval preview through the Workspace Engine semantic operation.
func (w *engineWorkspaceAdapter) PreviewHook(ctx context.Context, threadID, branch, prompt string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.PreviewHookPrompt(normalizeWorkspaceContext(ctx), threadID, branch, prompt); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) EditMessage(ctx context.Context, threadID, messageID string, in core.EditMessageInput) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	return eng.EditMessage(normalizeWorkspaceContext(ctx), threadID, messageID, in)
}

func (w *engineWorkspaceAdapter) RetryMessage(ctx context.Context, threadID, messageID string, in core.RetryMessageInput) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	return eng.RetryMessage(normalizeWorkspaceContext(ctx), threadID, messageID, in)
}

func (w *engineWorkspaceAdapter) DeleteMessage(ctx context.Context, threadID, messageID string) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	return eng.DeleteMessage(normalizeWorkspaceContext(ctx), threadID, messageID)
}

func (w *engineWorkspaceAdapter) PendingApprovals(threadID string) []core.Approval {
	eng, err := w.active()
	if err != nil {
		return nil
	}
	return eng.PendingApprovals(threadID)
}

func (w *engineWorkspaceAdapter) AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	return eng.ResolveQuestion(normalizeWorkspaceContext(ctx), threadID, questionID, in)
}

func (w *engineWorkspaceAdapter) ResolveApproval(ctx context.Context, threadID, approvalID, decision string) (core.Approval, error) {
	eng, err := w.active()
	if err != nil {
		return core.Approval{}, err
	}
	return eng.ResolveApproval(approvalID, decision)
}

func (w *engineWorkspaceAdapter) AddQueuedMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	return eng.AddQueuedMessage(normalizeWorkspaceContext(ctx), threadID, in)
}

func (w *engineWorkspaceAdapter) EditQueuedMessage(ctx context.Context, threadID, messageID string, in core.SendMessageInput) (core.Message, error) {
	eng, err := w.active()
	if err != nil {
		return core.Message{}, err
	}
	return eng.EditQueuedMessage(normalizeWorkspaceContext(ctx), threadID, messageID, in)
}

func (w *engineWorkspaceAdapter) MoveQueuedMessage(ctx context.Context, threadID, messageID string, index int) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.MoveQueuedMessage(normalizeWorkspaceContext(ctx), threadID, messageID, index)
}

func (w *engineWorkspaceAdapter) PromoteQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.PromoteQueuedMessage(normalizeWorkspaceContext(ctx), threadID, messageID)
}

func (w *engineWorkspaceAdapter) SendQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.SendQueuedMessage(normalizeWorkspaceContext(ctx), threadID, messageID)
}

func (w *engineWorkspaceAdapter) SteerQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.SteerQueuedMessage(normalizeWorkspaceContext(ctx), threadID, messageID)
}

func (w *engineWorkspaceAdapter) RemoveQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.RemoveQueuedMessage(normalizeWorkspaceContext(ctx), threadID, messageID)
}

func (w *engineWorkspaceAdapter) ClearQueue(ctx context.Context, threadID string) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.ClearQueue(normalizeWorkspaceContext(ctx), threadID)
}

func (w *engineWorkspaceAdapter) SteerThread(threadID, prompt string) bool {
	eng, err := w.active()
	if err != nil {
		return false
	}
	return eng.SteerThread(threadID, prompt)
}

func (w *engineWorkspaceAdapter) StopTask(threadID, taskID string) bool {
	eng, err := w.active()
	if err != nil {
		return false
	}
	return eng.StopTask(threadID, taskID)
}

func (w *engineWorkspaceAdapter) CancelThread(threadID string) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.CancelThread(threadID)
}

func (w *engineWorkspaceAdapter) ApplyCIResult(threadID string, in core.CIResult) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.ApplyCIResult(threadID, in)
}

func (w *engineWorkspaceAdapter) HasActiveRun(threadID string) bool {
	eng, err := w.active()
	if err != nil {
		return false
	}
	return eng.HasActiveRun(threadID)
}

func (w *engineWorkspaceAdapter) SyncTUISession(ctx context.Context, threadID string, in core.TUISyncInput) (core.TUISyncResult, error) {
	eng, err := w.active()
	if err != nil {
		return core.TUISyncResult{}, err
	}
	return eng.SyncTUISession(normalizeWorkspaceContext(ctx), threadID, in)
}

func (w *engineWorkspaceAdapter) ImportExternalThread(ctx context.Context, in core.ExternalThreadInput) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	return eng.ImportExternalThread(normalizeWorkspaceContext(ctx), in)
}

func (w *engineWorkspaceAdapter) SyncExternalThread(ctx context.Context, threadID string, in core.ExternalThreadSyncInput) (core.ExternalThreadSyncResult, error) {
	eng, err := w.active()
	if err != nil {
		return core.ExternalThreadSyncResult{}, err
	}
	return eng.SyncExternalThread(normalizeWorkspaceContext(ctx), threadID, in)
}

func (w *engineWorkspaceAdapter) ImportLocalSession(ctx context.Context, in core.LocalSessionImportInput) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	return eng.ImportLocalSession(normalizeWorkspaceContext(ctx), in)
}
