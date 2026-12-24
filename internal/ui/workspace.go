package coveui

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

// workspaceReader is the UI-owned read seam over canonical Workspace values.
// Reads are ordered identities plus per-ID immutable pulls; rendering never
// owns or persists domain state.
type workspaceReader interface {
	Repos() []core.Repo
	ThreadIDs() []string
	ThreadByID(threadID string) (core.Thread, error)
	IndexRevision() uint64
	ThreadRevision(threadID string) uint64
}

// workspaceMutator is the UI-owned typed semantic mutation seam. Mutations
// commit and persist before returning and before observers observe their
// invalidation. Callers use the returned canonical value rather than patching
// speculative UI copies.
type workspaceMutator interface {
	UpsertRepo(ctx context.Context, in core.Repo) (core.Repo, error)
	RemoveRepo(ctx context.Context, repoID string) error

	RegisterThread(ctx context.Context, in core.Thread) (core.Thread, error)
	UpdateThread(ctx context.Context, threadID string, in core.UpdateThreadInput) (core.Thread, error)
	RenameThread(ctx context.Context, threadID, customTitle string) (core.Thread, error)
	SetThreadModel(ctx context.Context, threadID, modelID, modelLabel, effort, serviceTier string) (core.Thread, error)
	SetThreadPermission(ctx context.Context, threadID, mode string) (core.Thread, error)
	SetThreadSession(ctx context.Context, threadID, sessionID string, forkPending bool) (core.Thread, error)
	SetThreadUnread(ctx context.Context, threadID string, unread bool) (core.Thread, error)
	SetThreadPinned(ctx context.Context, threadID string, pinned bool) (core.Thread, error)
	SetThreadGoal(ctx context.Context, threadID string, goal *config.SavedGoal) (core.Thread, error)
	UpdateThreadPermissions(threadID string, permissions []core.PermissionOption) bool
	SetThreadCacheGeneration(threadID, generation string)
	PatchThread(threadID string, in core.ThreadPatch) (core.Thread, error)
	ReplaceThreadTranscript(threadID string, msgs []core.Message) error
	ReplaceThreadQueue(threadID string, msgs []core.Message) error
	PatchMessagePresentation(threadID, messageID string, in core.MessagePatch) error
	AnnounceThreadCreated(threadID string)
	TouchThread(threadID string)
	DeleteThread(ctx context.Context, threadID string, removeWorktree, discardIgnored bool) error

	SendMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error)
	AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) error
	ResolveApproval(approvalID, decision string) (core.Approval, error)
	UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error)
	MoveQueuedMessage(ctx context.Context, threadID, messageID string, index int) (bool, error)
	ClearQueue(ctx context.Context, threadID string) (bool, error)
	SteerThread(threadID, prompt string) bool
	StopTask(threadID, taskID string) bool
	CancelThread(threadID string) error
	ApplyCIResult(threadID string, in core.CIResult) (bool, error)
	HasActiveRun(threadID string) bool
}

// workspace combines the read and mutation seams and adds routing ownership.
// Views depend only on workspaceReader; mutation handlers depend only on
// workspaceMutator. The composite implementation routes by ID ownership.
type workspace interface {
	workspaceReader
	workspaceMutator
	OwnsRepo(repoID string) bool
	OwnsThread(threadID string) bool
}

var errWorkspaceUnavailable = errors.New("workspace engine unavailable")

func normalizeWorkspaceContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// engineWorkspaceAdapter adapts *core.Engine to the UI workspace seam.
type engineWorkspaceAdapter struct {
	engine *core.Engine
}

func (w *engineWorkspaceAdapter) active() (*core.Engine, error) {
	if w == nil || w.engine == nil {
		return nil, errWorkspaceUnavailable
	}
	return w.engine, nil
}

func (w *engineWorkspaceAdapter) Repos() []core.Repo {
	eng, err := w.active()
	if err != nil {
		return nil
	}
	return eng.Repos()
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

func (w *engineWorkspaceAdapter) hasRepo(repoID string) bool {
	eng, err := w.active()
	if err != nil {
		return false
	}
	return eng.HasRepo(repoID)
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
	eng, err := w.active()
	if err != nil {
		return core.Repo{}, err
	}
	return eng.UpsertRepo(in), nil
}

func (w *engineWorkspaceAdapter) RemoveRepo(ctx context.Context, repoID string) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.RemoveRepo(normalizeWorkspaceContext(ctx), repoID)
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

func (w *engineWorkspaceAdapter) UpdateThread(ctx context.Context, threadID string, in core.UpdateThreadInput) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.UpdateThread(normalizeWorkspaceContext(ctx), threadID, in); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) RenameThread(ctx context.Context, threadID, customTitle string) (core.Thread, error) {
	title := customTitle
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{CustomTitle: &title})
}

func (w *engineWorkspaceAdapter) SetThreadModel(ctx context.Context, threadID, modelID, modelLabel, effort, serviceTier string) (core.Thread, error) {
	tier := serviceTier
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{
		ModelID: modelID, ModelLabel: modelLabel, Effort: effort, ServiceTier: &tier,
	})
}

func (w *engineWorkspaceAdapter) SetThreadPermission(ctx context.Context, threadID, mode string) (core.Thread, error) {
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{PermissionMode: &mode})
}

func (w *engineWorkspaceAdapter) SetThreadSession(_ context.Context, threadID, sessionID string, forkPending bool) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.PatchThread(threadID, core.ThreadPatch{SessionID: &sessionID, ForkPending: &forkPending}); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) SetThreadUnread(ctx context.Context, threadID string, unread bool) (core.Thread, error) {
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{Unread: &unread})
}

func (w *engineWorkspaceAdapter) SetThreadPinned(ctx context.Context, threadID string, pinned bool) (core.Thread, error) {
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{Pinned: &pinned})
}

func (w *engineWorkspaceAdapter) SetThreadGoal(_ context.Context, threadID string, goal *config.SavedGoal) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	patch := core.ThreadPatch{ClearGoal: goal == nil}
	if goal != nil {
		patch.Goal = goal
	}
	if _, err := eng.PatchThread(threadID, patch); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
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

func (w *engineWorkspaceAdapter) PatchThread(threadID string, in core.ThreadPatch) (core.Thread, error) {
	eng, err := w.active()
	if err != nil {
		return core.Thread{}, err
	}
	if _, err := eng.PatchThread(threadID, in); err != nil {
		return core.Thread{}, err
	}
	return w.canonicalThread(threadID)
}

func (w *engineWorkspaceAdapter) ReplaceThreadTranscript(threadID string, msgs []core.Message) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.ReplaceThreadTranscript(threadID, msgs)
}

func (w *engineWorkspaceAdapter) ReplaceThreadQueue(threadID string, msgs []core.Message) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.ReplaceThreadQueue(threadID, msgs)
}

func (w *engineWorkspaceAdapter) PatchMessagePresentation(threadID, messageID string, in core.MessagePatch) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.PatchMessagePresentation(threadID, messageID, in)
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

func (w *engineWorkspaceAdapter) AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) error {
	eng, err := w.active()
	if err != nil {
		return err
	}
	return eng.AnswerQuestion(normalizeWorkspaceContext(ctx), threadID, questionID, in)
}

func (w *engineWorkspaceAdapter) ResolveApproval(approvalID, decision string) (core.Approval, error) {
	eng, err := w.active()
	if err != nil {
		return core.Approval{}, err
	}
	return eng.ResolveApproval(approvalID, decision)
}

func (w *engineWorkspaceAdapter) UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.UpdateQueue(normalizeWorkspaceContext(ctx), threadID, messageID, action)
}

func (w *engineWorkspaceAdapter) MoveQueuedMessage(ctx context.Context, threadID, messageID string, index int) (bool, error) {
	eng, err := w.active()
	if err != nil {
		return false, err
	}
	return eng.MoveQueuedMessage(normalizeWorkspaceContext(ctx), threadID, messageID, index)
}

func (w *engineWorkspaceAdapter) ClearQueue(ctx context.Context, threadID string) (bool, error) {
	if _, err := w.active(); err != nil {
		return false, err
	}
	th, err := w.ThreadByID(threadID)
	if err != nil {
		return false, err
	}
	for _, queued := range th.QueuedMessages {
		if queued.ID == "" {
			continue
		}
		if _, err := w.UpdateQueue(ctx, threadID, queued.ID, "remove"); err != nil {
			return false, err
		}
	}
	return true, nil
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

// demoWorkspaceAdapter owns UI-local Demo Fixture canonical values. It never
// touches *core.Engine, persistence, or remote sync.
type demoWorkspaceAdapter struct {
	mu            sync.RWMutex
	repos         []core.Repo
	repoRevisions map[string]*atomic.Uint64
	threads       map[string]core.Thread
	threadOrder   []string
	threadRevs    map[string]*atomic.Uint64
	indexRevision atomic.Uint64
}

func newDemoWorkspaceAdapter() *demoWorkspaceAdapter {
	return &demoWorkspaceAdapter{
		repoRevisions: make(map[string]*atomic.Uint64),
		threads:       make(map[string]core.Thread),
		threadRevs:    make(map[string]*atomic.Uint64),
	}
}

// Clear removes every Demo Fixture and bumps the index revision so UI views,
// selection, tabs, and Sidecars reconcile cleanly when entering a live workspace.
func (w *demoWorkspaceAdapter) Clear() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.repos) == 0 && len(w.threads) == 0 {
		return false
	}
	w.repos = nil
	w.repoRevisions = make(map[string]*atomic.Uint64)
	w.threads = make(map[string]core.Thread)
	w.threadOrder = nil
	w.threadRevs = make(map[string]*atomic.Uint64)
	w.indexRevision.Add(1)
	return true
}

// replaceWith swaps this adapter's demo state in place while preserving the
// adapter identity so concurrent readers never observe a torn pointer.
func (w *demoWorkspaceAdapter) replaceWith(other *demoWorkspaceAdapter) {
	if w == nil || other == nil || w == other {
		return
	}
	repos := other.Repos()
	ids := other.ThreadIDs()
	threads := make(map[string]core.Thread, len(ids))
	for _, id := range ids {
		if th, err := other.ThreadByID(id); err == nil {
			threads[id] = th
		}
	}
	w.mu.Lock()
	w.repos = repos
	w.repoRevisions = make(map[string]*atomic.Uint64, len(repos))
	for _, repo := range repos {
		w.repoRevisions[repo.ID] = &atomic.Uint64{}
	}
	w.threads = threads
	w.threadOrder = ids
	w.threadRevs = make(map[string]*atomic.Uint64, len(threads))
	for id := range threads {
		w.threadRevs[id] = &atomic.Uint64{}
	}
	w.mu.Unlock()
	w.indexRevision.Add(1)
}

func (w *demoWorkspaceAdapter) seedRepo(in core.Repo) {
	if w == nil || in.ID == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.repos {
		if w.repos[i].ID == in.ID {
			w.repos[i] = cloneCoreRepo(in)
			w.bumpRepoRevision(in.ID)
			return
		}
	}
	w.repos = append(w.repos, cloneCoreRepo(in))
	w.repoRevisions[in.ID] = &atomic.Uint64{}
	w.indexRevision.Add(1)
}

func (w *demoWorkspaceAdapter) seedThread(in core.Thread) {
	if w == nil || in.ID == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.threads[in.ID]; !exists {
		w.threadOrder = append(w.threadOrder, in.ID)
	}
	w.threads[in.ID] = cloneCoreThreadView(in)
	if w.threadRevs[in.ID] == nil {
		w.threadRevs[in.ID] = &atomic.Uint64{}
	}
	w.threadRevs[in.ID].Add(1)
	w.indexRevision.Add(1)
}

func (w *demoWorkspaceAdapter) bumpRepoRevision(repoID string) {
	if w.repoRevisions == nil {
		w.repoRevisions = make(map[string]*atomic.Uint64)
	}
	rev := w.repoRevisions[repoID]
	if rev == nil {
		rev = &atomic.Uint64{}
		w.repoRevisions[repoID] = rev
	}
	rev.Add(1)
}

func (w *demoWorkspaceAdapter) bumpThreadRevision(threadID string) {
	if w.threadRevs == nil {
		w.threadRevs = make(map[string]*atomic.Uint64)
	}
	rev := w.threadRevs[threadID]
	if rev == nil {
		rev = &atomic.Uint64{}
		w.threadRevs[threadID] = rev
	}
	rev.Add(1)
}

func cloneCoreRepo(in core.Repo) core.Repo {
	cp := in
	cp.Branches = append([]string(nil), in.Branches...)
	cp.SubRepos = append([]string(nil), in.SubRepos...)
	return cp
}

func cloneCoreThreadView(in core.Thread) core.Thread {
	cp := in
	cp.ServiceTiers = append([]agent.ServiceTier(nil), in.ServiceTiers...)
	cp.AvailableCommands = append([]agent.SlashCommand(nil), in.AvailableCommands...)
	cp.Permissions = append([]core.PermissionOption(nil), in.Permissions...)
	cp.ReviewNotes = append([]config.SavedReviewNote(nil), in.ReviewNotes...)
	cp.QueuedMessages = append([]core.Message(nil), in.QueuedMessages...)
	cp.ReviewNotes = append([]config.SavedReviewNote(nil), in.ReviewNotes...)
	cp.Diffs = append([]core.DiffFile(nil), in.Diffs...)
	cp.Messages = make([]core.Message, 0, len(in.Messages))
	for _, m := range in.Messages {
		mc := m
		mc.Questions = append([]core.Questionnaire(nil), m.Questions...)
		mc.ChangedFiles = append([]core.DiffFile(nil), m.ChangedFiles...)
		mc.CI = append([]config.SavedCI(nil), m.CI...)
		mc.Images = append([]core.MessageImage(nil), m.Images...)
		mc.Files = append([]core.MessageFile(nil), m.Files...)
		mc.Suggestions = append([]string(nil), m.Suggestions...)
		cp.Messages = append(cp.Messages, mc)
	}
	return cp
}

func (w *demoWorkspaceAdapter) Repos() []core.Repo {
	if w == nil {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]core.Repo, len(w.repos))
	for i, repo := range w.repos {
		out[i] = cloneCoreRepo(repo)
	}
	return out
}

func (w *demoWorkspaceAdapter) ThreadIDs() []string {
	if w == nil {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]string, 0, len(w.threadOrder))
	for _, id := range w.threadOrder {
		if _, ok := w.threads[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (w *demoWorkspaceAdapter) ThreadByID(threadID string) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) hasRepo(repoID string) bool {
	if w == nil || repoID == "" {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	for _, repo := range w.repos {
		if repo.ID == repoID {
			return true
		}
	}
	return false
}

func (w *demoWorkspaceAdapter) hasThread(threadID string) bool {
	if w == nil || threadID == "" {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	_, ok := w.threads[threadID]
	return ok
}

func (w *demoWorkspaceAdapter) IndexRevision() uint64 {
	if w == nil {
		return 0
	}
	return w.indexRevision.Load()
}

func (w *demoWorkspaceAdapter) ThreadRevision(threadID string) uint64 {
	if w == nil {
		return 0
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if rev := w.threadRevs[threadID]; rev != nil {
		return rev.Load()
	}
	return 0
}

func (w *demoWorkspaceAdapter) UpsertRepo(_ context.Context, in core.Repo) (core.Repo, error) {
	if err := validateWorkspaceRepo(in); err != nil {
		return core.Repo{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.repos {
		if w.repos[i].ID == in.ID {
			w.repos[i] = cloneCoreRepo(in)
			w.bumpRepoRevision(in.ID)
			return cloneCoreRepo(w.repos[i]), nil
		}
	}
	w.repos = append([]core.Repo{cloneCoreRepo(in)}, w.repos...)
	w.repoRevisions[in.ID] = &atomic.Uint64{}
	w.bumpRepoRevision(in.ID)
	w.indexRevision.Add(1)
	return cloneCoreRepo(in), nil
}

func (w *demoWorkspaceAdapter) RemoveRepo(_ context.Context, repoID string) error {
	if w == nil || repoID == "" {
		return core.ErrRepoNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	found := false
	for i := range w.repos {
		if w.repos[i].ID == repoID {
			w.repos = append(w.repos[:i], w.repos[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return core.ErrRepoNotFound
	}
	delete(w.repoRevisions, repoID)
	for _, id := range w.threadOrder {
		if th, ok := w.threads[id]; ok && th.RepoID == repoID {
			delete(w.threads, id)
			delete(w.threadRevs, id)
			w.bumpThreadRevision(id)
		}
	}
	w.indexRevision.Add(1)
	return nil
}

func validateWorkspaceRepo(in core.Repo) error {
	if in.ID == "" {
		return errors.New("repo id is required")
	}
	return nil
}

func (w *demoWorkspaceAdapter) RegisterThread(_ context.Context, in core.Thread) (core.Thread, error) {
	if w == nil || in.ID == "" {
		return core.Thread{}, errors.New("thread id is required")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if existing, exists := w.threads[in.ID]; exists {
		return cloneCoreThreadView(existing), nil
	}
	if in.Status == "" {
		in.Status = "ready"
	}
	w.threadOrder = append([]string{in.ID}, w.threadOrder...)
	w.threads[in.ID] = cloneCoreThreadView(in)
	w.bumpThreadRevision(in.ID)
	w.indexRevision.Add(1)
	return cloneCoreThreadView(in), nil
}

func (w *demoWorkspaceAdapter) UpdateThread(_ context.Context, threadID string, in core.UpdateThreadInput) (core.Thread, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if in.Unread != nil {
		th.Unread = *in.Unread
	}
	if in.Pinned != nil {
		th.Pinned = *in.Pinned
	}
	if in.CustomTitle != nil {
		th.CustomTitle = strings.TrimSpace(*in.CustomTitle)
	}
	if in.PermissionMode != nil {
		th.PermissionMode = agent.NormalizePermissionMode(core.NormalizeProvider(th.Provider), core.ParsePermissionMode(*in.PermissionMode))
	}
	if in.ModelID != "" || in.ModelLabel != "" || in.Effort != "" || in.ServiceTier != nil {
		if th.ModelID != strings.TrimSpace(in.ModelID) {
			th.ServiceTier = ""
		}
		th.ModelID = strings.TrimSpace(in.ModelID)
		if lbl := strings.TrimSpace(in.ModelLabel); lbl != "" {
			th.Model = lbl
		} else if th.ModelID != "" {
			th.Model = th.ModelID
		}
		th.Effort = strings.TrimSpace(in.Effort)
	}
	if in.ServiceTier != nil {
		th.ServiceTier = strings.TrimSpace(*in.ServiceTier)
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) RenameThread(ctx context.Context, threadID, customTitle string) (core.Thread, error) {
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{CustomTitle: &customTitle})
}

func (w *demoWorkspaceAdapter) SetThreadModel(ctx context.Context, threadID, modelID, modelLabel, effort, serviceTier string) (core.Thread, error) {
	tier := serviceTier
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{ModelID: modelID, ModelLabel: modelLabel, Effort: effort, ServiceTier: &tier})
}

func (w *demoWorkspaceAdapter) SetThreadPermission(ctx context.Context, threadID, mode string) (core.Thread, error) {
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{PermissionMode: &mode})
}

func (w *demoWorkspaceAdapter) SetThreadSession(_ context.Context, threadID, sessionID string, forkPending bool) (core.Thread, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	th.SessionID = sessionID
	th.ForkPending = forkPending
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadUnread(ctx context.Context, threadID string, unread bool) (core.Thread, error) {
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{Unread: &unread})
}

func (w *demoWorkspaceAdapter) SetThreadPinned(ctx context.Context, threadID string, pinned bool) (core.Thread, error) {
	return w.UpdateThread(ctx, threadID, core.UpdateThreadInput{Pinned: &pinned})
}

func (w *demoWorkspaceAdapter) SetThreadGoal(_ context.Context, threadID string, goal *config.SavedGoal) (core.Thread, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if goal == nil {
		th.Goal = nil
	} else {
		cp := *goal
		th.Goal = &cp
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) UpdateThreadPermissions(threadID string, permissions []core.PermissionOption) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return false
	}
	th.Permissions = append([]core.PermissionOption(nil), permissions...)
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return true
}

func (w *demoWorkspaceAdapter) SetThreadCacheGeneration(threadID, generation string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return
	}
	th.CacheGeneration = strings.TrimSpace(generation)
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
}

func (w *demoWorkspaceAdapter) PatchThread(threadID string, in core.ThreadPatch) (core.Thread, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if in.Title != nil {
		th.Title = *in.Title
	}
	if in.Branch != nil {
		th.Branch = *in.Branch
	}
	if in.BaseBranch != nil {
		th.BaseBranch = *in.BaseBranch
	}
	if in.WorktreePath != nil {
		th.WorktreePath = *in.WorktreePath
	}
	if in.Provider != nil {
		th.Provider = string(core.NormalizeProvider(*in.Provider))
	}
	if in.SessionID != nil {
		th.SessionID = *in.SessionID
	}
	if in.ForkPending != nil {
		th.ForkPending = *in.ForkPending
	}
	if in.TUIStartedAt != nil {
		th.TUIStartedAt = *in.TUIStartedAt
	}
	if in.ContextWindowID != nil {
		th.ContextWindowID = *in.ContextWindowID
	}
	if in.ContextUsed != nil {
		th.ContextUsed = *in.ContextUsed
	}
	if in.ContextWindow != nil {
		th.ContextWindow = *in.ContextWindow
	}
	if in.ServiceTiers != nil {
		th.ServiceTiers = append([]agent.ServiceTier(nil), (*in.ServiceTiers)...)
	}
	if in.CurrentTier != nil {
		th.CurrentTier = *in.CurrentTier
	}
	if in.ClearGoal {
		th.Goal = nil
	} else if in.Goal != nil {
		cp := *in.Goal
		th.Goal = &cp
	}
	if in.HandoffSource != nil {
		th.HandoffSource = *in.HandoffSource
	}
	if in.HandoffGoal != nil {
		th.HandoffGoal = *in.HandoffGoal
	}
	if in.ClearImportedDir {
		th.ImportedDir = nil
	} else if in.ImportedDir != nil {
		dir := *in.ImportedDir
		th.ImportedDir = &dir
	}
	if in.ExternalSource != nil {
		th.ExternalSource = *in.ExternalSource
	}
	if in.ExternalID != nil {
		th.ExternalID = *in.ExternalID
	}
	if in.ExternalUpdatedAt != nil {
		th.ExternalUpdatedAt = *in.ExternalUpdatedAt
	}
	if in.ExternalMsgCount != nil {
		th.ExternalMsgCount = *in.ExternalMsgCount
	}
	if in.PRNumber != nil {
		th.PRNumber = *in.PRNumber
	}
	if in.PRURL != nil {
		th.PRURL = *in.PRURL
	}
	if in.ReviewNotes != nil {
		th.ReviewNotes = append([]config.SavedReviewNote(nil), (*in.ReviewNotes)...)
	}
	if in.Status != nil {
		th.Status = strings.TrimSpace(*in.Status)
		if th.Status == "" {
			th.Status = "ready"
		}
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) ReplaceThreadTranscript(threadID string, msgs []core.Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.ErrThreadNotFound
	}
	th.Messages = make([]core.Message, len(msgs))
	for i := range msgs {
		th.Messages[i] = msgs[i]
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return nil
}

func (w *demoWorkspaceAdapter) ReplaceThreadQueue(threadID string, msgs []core.Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.ErrThreadNotFound
	}
	th.QueuedMessages = append([]core.Message(nil), msgs...)
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return nil
}

func (w *demoWorkspaceAdapter) PatchMessagePresentation(threadID, messageID string, in core.MessagePatch) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.ErrThreadNotFound
	}
	for i := range th.Messages {
		m := &th.Messages[i]
		if m.ID != messageID {
			continue
		}
		if in.ChangedFiles != nil {
			m.ChangedFiles = append([]core.DiffFile(nil), (*in.ChangedFiles)...)
		}
		if in.CI != nil {
			m.CI = append([]config.SavedCI(nil), (*in.CI)...)
		}
		if in.CreatedPR != nil {
			pr := *in.CreatedPR
			m.CreatedPR = &pr
		}
		if in.Approvals != nil {
			m.Approvals = append([]config.SavedApproval(nil), (*in.Approvals)...)
		}
		if in.SavedQuestions != nil {
			m.SavedQuestions = append([]byte(nil), (*in.SavedQuestions)...)
		}
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
		return nil
	}
	return errors.New("message not found")
}

func (w *demoWorkspaceAdapter) AnnounceThreadCreated(string) {}
func (w *demoWorkspaceAdapter) TouchThread(string)           {}

func (w *demoWorkspaceAdapter) DeleteThread(_ context.Context, threadID string, _, _ bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.threads[threadID]; !ok {
		return core.ErrThreadNotFound
	}
	delete(w.threads, threadID)
	delete(w.threadRevs, threadID)
	for i, id := range w.threadOrder {
		if id == threadID {
			w.threadOrder = append(w.threadOrder[:i], w.threadOrder[i+1:]...)
			break
		}
	}
	w.indexRevision.Add(1)
	return nil
}

func (w *demoWorkspaceAdapter) SendMessage(_ context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	text := strings.TrimSpace(in.Text)
	if text == "" && len(in.LocalAttachments) == 0 && len(in.Attachments) == 0 {
		return core.Message{}, errors.New("message text is required")
	}
	msg := core.Message{
		ID:             w.nextDemoMessageID(threadID),
		Role:           "user",
		Text:           text,
		PermissionMode: core.ParsePermissionMode(in.PermissionMode),
	}
	if th.Status == "running" || len(th.QueuedMessages) > 0 {
		th.QueuedMessages = append(th.QueuedMessages, msg)
	} else {
		th.Messages = append(th.Messages, msg)
		th.Status = "running"
	}
	th.UpdatedAt = time.Now().UTC()
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return msg, nil
}

func (w *demoWorkspaceAdapter) nextDemoMessageID(threadID string) string {
	th := w.threads[threadID]
	return "msg-demo-" + strconv.Itoa(len(th.Messages)+len(th.QueuedMessages)+1)
}

func (w *demoWorkspaceAdapter) AnswerQuestion(_ context.Context, threadID, questionID string, in core.AnswerQuestionInput) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.ErrThreadNotFound
	}
	found := false
	for mi := range th.Messages {
		msg := &th.Messages[mi]
		for qi := range msg.Questions {
			q := &msg.Questions[qi]
			if q.ID != questionID && q.ID != questionID+"-text" {
				continue
			}
			found = true
			if in.Cancel {
				msg.Questions = append(msg.Questions[:qi], msg.Questions[qi+1:]...)
			}
			break
		}
	}
	if !found {
		return core.ErrQuestionClosed
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return nil
}

func (w *demoWorkspaceAdapter) ResolveApproval(approvalID, decision string) (core.Approval, error) {
	return core.Approval{}, core.ErrApprovalNotFound
}

func (w *demoWorkspaceAdapter) UpdateQueue(_ context.Context, threadID, messageID, action string) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return false, core.ErrThreadNotFound
	}
	idx := -1
	for i, msg := range th.QueuedMessages {
		if msg.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	switch action {
	case "remove":
		th.QueuedMessages = append(th.QueuedMessages[:idx], th.QueuedMessages[idx+1:]...)
	case "promote":
		msg := th.QueuedMessages[idx]
		th.QueuedMessages = append(th.QueuedMessages[:idx], th.QueuedMessages[idx+1:]...)
		th.QueuedMessages = append([]core.Message{msg}, th.QueuedMessages...)
	case "send", "steer":
		msg := th.QueuedMessages[idx]
		th.QueuedMessages = append(th.QueuedMessages[:idx], th.QueuedMessages[idx+1:]...)
		th.Messages = append(th.Messages, msg)
		th.Status = "running"
	default:
		return false, nil
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return true, nil
}

func (w *demoWorkspaceAdapter) MoveQueuedMessage(_ context.Context, threadID, messageID string, index int) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return false, core.ErrThreadNotFound
	}
	from := -1
	for i, msg := range th.QueuedMessages {
		if msg.ID == messageID {
			from = i
			break
		}
	}
	if from < 0 || index < 0 || index >= len(th.QueuedMessages) {
		return false, nil
	}
	msg := th.QueuedMessages[from]
	th.QueuedMessages = append(th.QueuedMessages[:from], th.QueuedMessages[from+1:]...)
	th.QueuedMessages = append(th.QueuedMessages, core.Message{})
	copy(th.QueuedMessages[index+1:], th.QueuedMessages[index:])
	th.QueuedMessages[index] = msg
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return true, nil
}

func (w *demoWorkspaceAdapter) ClearQueue(ctx context.Context, threadID string) (bool, error) {
	for {
		th, err := w.ThreadByID(threadID)
		if err != nil {
			return false, err
		}
		if len(th.QueuedMessages) == 0 {
			return true, nil
		}
		if ok, err := w.UpdateQueue(ctx, threadID, th.QueuedMessages[0].ID, "remove"); err != nil || !ok {
			return ok, err
		}
	}
}

func (w *demoWorkspaceAdapter) SteerThread(threadID, prompt string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok || strings.TrimSpace(prompt) == "" {
		return false
	}
	if th.Status != "running" {
		return false
	}
	th.Messages = append(th.Messages, core.Message{ID: "msg-demo-steer-" + strconv.Itoa(len(th.Messages)+1), Role: "user", Text: strings.TrimSpace(prompt)})
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return true
}

func (w *demoWorkspaceAdapter) StopTask(string, string) bool { return false }

func (w *demoWorkspaceAdapter) CancelThread(threadID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.ErrThreadNotFound
	}
	th.Status = "ready"
	if n := len(th.Messages); n > 0 {
		th.Messages[n-1].IsStreaming = false
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return nil
}

func (w *demoWorkspaceAdapter) ApplyCIResult(threadID string, in core.CIResult) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return false, core.ErrThreadNotFound
	}
	changed := false
	for mi := range th.Messages {
		for ci := range th.Messages[mi].CI {
			watch := &th.Messages[mi].CI[ci]
			if watch.Head != in.Head {
				continue
			}
			if in.Result == "passed" || in.Result == "failed" {
				if watch.Result != in.Result {
					watch.Result = in.Result
					th.Unread = true
					changed = true
				}
			}
		}
	}
	if changed {
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return changed, nil
}

func (w *demoWorkspaceAdapter) HasActiveRun(threadID string) bool {
	if w == nil {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	th, ok := w.threads[threadID]
	return ok && th.Status == "running"
}

// compositeWorkspace routes real IDs to *core.Engine and Demo Fixture IDs to
// the UI-local in-memory adapter. Views never branch on a demo flag.
type compositeWorkspace struct {
	engine *engineWorkspaceAdapter
	demo   *demoWorkspaceAdapter
}

func newCompositeWorkspace(demo *demoWorkspaceAdapter) *compositeWorkspace {
	if demo == nil {
		demo = newDemoWorkspaceAdapter()
	}
	return &compositeWorkspace{engine: &engineWorkspaceAdapter{}, demo: demo}
}

func (w *compositeWorkspace) setEngine(eng *core.Engine) {
	if w == nil {
		return
	}
	w.engine.engine = eng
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

func (w *compositeWorkspace) OwnsRepo(repoID string) bool {
	return w.ownsDemoRepo(repoID)
}

func (w *compositeWorkspace) OwnsThread(threadID string) bool {
	return w.ownsDemoThread(threadID)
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

func (w *compositeWorkspace) ThreadByID(threadID string) (core.Thread, error) {
	if w.ownsDemoThread(threadID) {
		return w.demo.ThreadByID(threadID)
	}
	return w.engine.ThreadByID(threadID)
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
	if w.ownsDemoRepo(in.ID) {
		return w.demo.UpsertRepo(ctx, in)
	}
	return w.engine.UpsertRepo(ctx, in)
}

func (w *compositeWorkspace) RemoveRepo(ctx context.Context, repoID string) error {
	return w.routeRepo(repoID).RemoveRepo(ctx, repoID)
}

func (w *compositeWorkspace) RegisterThread(ctx context.Context, in core.Thread) (core.Thread, error) {
	if w.ownsDemoThread(in.ID) {
		return w.demo.RegisterThread(ctx, in)
	}
	return w.engine.RegisterThread(ctx, in)
}

func (w *compositeWorkspace) UpdateThread(ctx context.Context, threadID string, in core.UpdateThreadInput) (core.Thread, error) {
	return w.routeThread(threadID).UpdateThread(ctx, threadID, in)
}

func (w *compositeWorkspace) RenameThread(ctx context.Context, threadID, customTitle string) (core.Thread, error) {
	return w.routeThread(threadID).RenameThread(ctx, threadID, customTitle)
}

func (w *compositeWorkspace) SetThreadModel(ctx context.Context, threadID, modelID, modelLabel, effort, serviceTier string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadModel(ctx, threadID, modelID, modelLabel, effort, serviceTier)
}

func (w *compositeWorkspace) SetThreadPermission(ctx context.Context, threadID, mode string) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadPermission(ctx, threadID, mode)
}

func (w *compositeWorkspace) SetThreadSession(ctx context.Context, threadID, sessionID string, forkPending bool) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadSession(ctx, threadID, sessionID, forkPending)
}

func (w *compositeWorkspace) SetThreadUnread(ctx context.Context, threadID string, unread bool) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadUnread(ctx, threadID, unread)
}

func (w *compositeWorkspace) SetThreadPinned(ctx context.Context, threadID string, pinned bool) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadPinned(ctx, threadID, pinned)
}

func (w *compositeWorkspace) SetThreadGoal(ctx context.Context, threadID string, goal *config.SavedGoal) (core.Thread, error) {
	return w.routeThread(threadID).SetThreadGoal(ctx, threadID, goal)
}

func (w *compositeWorkspace) UpdateThreadPermissions(threadID string, permissions []core.PermissionOption) bool {
	return w.routeThread(threadID).UpdateThreadPermissions(threadID, permissions)
}

func (w *compositeWorkspace) SetThreadCacheGeneration(threadID, generation string) {
	w.routeThread(threadID).SetThreadCacheGeneration(threadID, generation)
}

func (w *compositeWorkspace) PatchThread(threadID string, in core.ThreadPatch) (core.Thread, error) {
	return w.routeThread(threadID).PatchThread(threadID, in)
}

func (w *compositeWorkspace) ReplaceThreadTranscript(threadID string, msgs []core.Message) error {
	return w.routeThread(threadID).ReplaceThreadTranscript(threadID, msgs)
}

func (w *compositeWorkspace) ReplaceThreadQueue(threadID string, msgs []core.Message) error {
	return w.routeThread(threadID).ReplaceThreadQueue(threadID, msgs)
}

func (w *compositeWorkspace) PatchMessagePresentation(threadID, messageID string, in core.MessagePatch) error {
	return w.routeThread(threadID).PatchMessagePresentation(threadID, messageID, in)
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

func (w *compositeWorkspace) AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) error {
	return w.routeThread(threadID).AnswerQuestion(ctx, threadID, questionID, in)
}

func (w *compositeWorkspace) ResolveApproval(approvalID, decision string) (core.Approval, error) {
	return w.engine.ResolveApproval(approvalID, decision)
}

func (w *compositeWorkspace) UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error) {
	return w.routeThread(threadID).UpdateQueue(ctx, threadID, messageID, action)
}

func (w *compositeWorkspace) MoveQueuedMessage(ctx context.Context, threadID, messageID string, index int) (bool, error) {
	return w.routeThread(threadID).MoveQueuedMessage(ctx, threadID, messageID, index)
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
