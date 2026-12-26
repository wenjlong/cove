package coveui

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"
)

// demoWorkspaceAdapter owns UI-local Demo Fixture canonical values. It never
// touches *core.Engine, persistence, or remote sync.
type demoWorkspaceAdapter struct {
	mu               sync.RWMutex
	repos            []core.Repo
	repoRevisions    map[string]*atomic.Uint64
	threads          map[string]core.Thread
	threadOrder      []string
	threadRevs       map[string]*atomic.Uint64
	messageRevs      map[string]map[string]*atomic.Uint64
	pendingApprovals map[string]core.Approval
	indexRevision    atomic.Uint64
}

func newDemoWorkspaceAdapter() *demoWorkspaceAdapter {
	return &demoWorkspaceAdapter{
		repoRevisions:    make(map[string]*atomic.Uint64),
		threads:          make(map[string]core.Thread),
		threadRevs:       make(map[string]*atomic.Uint64),
		messageRevs:      make(map[string]map[string]*atomic.Uint64),
		pendingApprovals: make(map[string]core.Approval),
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
	w.messageRevs = make(map[string]map[string]*atomic.Uint64)
	w.pendingApprovals = make(map[string]core.Approval)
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
	w.messageRevs = make(map[string]map[string]*atomic.Uint64, len(threads))
	for id, th := range threads {
		w.threadRevs[id] = &atomic.Uint64{}
		if len(th.Messages) > 0 {
			revs := make(map[string]*atomic.Uint64, len(th.Messages))
			for _, m := range th.Messages {
				if m.ID != "" {
					revs[m.ID] = &atomic.Uint64{}
				}
			}
			w.messageRevs[id] = revs
		}
	}
	w.pendingApprovals = make(map[string]core.Approval)
	for id, ap := range other.pendingApprovals {
		w.pendingApprovals[id] = ap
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
	if len(in.Messages) > 0 {
		if w.messageRevs == nil {
			w.messageRevs = make(map[string]map[string]*atomic.Uint64)
		}
		revs := w.messageRevs[in.ID]
		if revs == nil {
			revs = make(map[string]*atomic.Uint64, len(in.Messages))
			w.messageRevs[in.ID] = revs
		}
		for _, m := range in.Messages {
			if m.ID == "" {
				continue
			}
			if revs[m.ID] == nil {
				revs[m.ID] = &atomic.Uint64{}
			}
			revs[m.ID].Add(1)
		}
	}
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

func (w *demoWorkspaceAdapter) bumpMessageRevisionLocked(threadID, messageID string) {
	if threadID == "" || messageID == "" {
		return
	}
	if w.messageRevs == nil {
		w.messageRevs = make(map[string]map[string]*atomic.Uint64)
	}
	revs := w.messageRevs[threadID]
	if revs == nil {
		revs = make(map[string]*atomic.Uint64)
		w.messageRevs[threadID] = revs
	}
	rev := revs[messageID]
	if rev == nil {
		rev = &atomic.Uint64{}
		revs[messageID] = rev
	}
	rev.Add(1)
}

func cloneCoreRepo(in core.Repo) core.Repo {
	cp := in
	cp.Branches = append([]string(nil), in.Branches...)
	cp.SubRepos = append([]string(nil), in.SubRepos...)
	return cp
}

func cloneCoreMessage(m core.Message) core.Message {
	mc := m
	mc.ReasoningSteps = append([]string(nil), m.ReasoningSteps...)
	mc.PlanSteps = append([]core.PlanStep(nil), m.PlanSteps...)
	mc.Tools = make([]core.ToolCall, len(m.Tools))
	for i, tool := range m.Tools {
		mc.Tools[i] = tool
		mc.Tools[i].Images = append([]string(nil), tool.Images...)
		if tool.ExitCode != nil {
			code := *tool.ExitCode
			mc.Tools[i].ExitCode = &code
		}
	}
	mc.Questions = append([]core.Questionnaire(nil), m.Questions...)
	mc.SavedQuestions = append([]byte(nil), m.SavedQuestions...)
	mc.QuestionHistory = append([]core.QuestionHistoryEntry(nil), m.QuestionHistory...)
	for i := range mc.QuestionHistory {
		mc.QuestionHistory[i].Items = append([]agent.QuestionItem(nil), m.QuestionHistory[i].Items...)
		mc.QuestionHistory[i].Answers = append([]agent.QuestionAnswer(nil), m.QuestionHistory[i].Answers...)
	}
	mc.ChangedFiles = core.CloneDiffFiles(m.ChangedFiles)
	mc.CI = append([]config.SavedCI(nil), m.CI...)
	mc.Images = append([]core.MessageImage(nil), m.Images...)
	mc.ImageFiles = append([]string(nil), m.ImageFiles...)
	mc.Files = append([]core.MessageFile(nil), m.Files...)
	mc.AttachmentFiles = append([]string(nil), m.AttachmentFiles...)
	mc.Suggestions = append([]string(nil), m.Suggestions...)
	mc.QuotedFiles = append([]string(nil), m.QuotedFiles...)
	mc.StagedAttachments = append([]core.StagedAttachment(nil), m.StagedAttachments...)
	mc.Approvals = append([]config.SavedApproval(nil), m.Approvals...)
	if m.Usage != nil {
		usage := *m.Usage
		mc.Usage = &usage
	}
	if m.CreatedPR != nil {
		pr := *m.CreatedPR
		mc.CreatedPR = &pr
	}
	if m.BackgroundRun != nil {
		run := *m.BackgroundRun
		mc.BackgroundRun = &run
	}
	return mc
}

func cloneCoreThreadView(in core.Thread) core.Thread {
	cp := in
	cp.ServiceTiers = append([]agent.ServiceTier(nil), in.ServiceTiers...)
	cp.AvailableCommands = append([]agent.SlashCommand(nil), in.AvailableCommands...)
	cp.Permissions = append([]core.PermissionOption(nil), in.Permissions...)
	cp.ReviewNotes = core.CloneReviewNotes(in.ReviewNotes)
	cp.QueuedMessages = append([]core.Message(nil), in.QueuedMessages...)
	cp.Diffs = core.CloneDiffFiles(in.Diffs)
	cp.Messages = make([]core.Message, 0, len(in.Messages))
	for _, m := range in.Messages {
		cp.Messages = append(cp.Messages, cloneCoreMessage(m))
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

func (w *demoWorkspaceAdapter) RepoByID(repoID string) (core.Repo, error) {
	if w == nil || repoID == "" {
		return core.Repo{}, core.ErrRepoNotFound
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	for _, repo := range w.repos {
		if repo.ID == repoID {
			return cloneCoreRepo(repo), nil
		}
	}
	return core.Repo{}, core.ErrRepoNotFound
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

func (w *demoWorkspaceAdapter) ThreadHeaderByID(threadID string) (core.Thread, error) {
	if w == nil || threadID == "" {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	out := th
	out.ServiceTiers = append([]agent.ServiceTier(nil), th.ServiceTiers...)
	out.AvailableCommands = append([]agent.SlashCommand(nil), th.AvailableCommands...)
	out.Permissions = append([]core.PermissionOption(nil), th.Permissions...)
	out.ReviewNotes = core.CloneReviewNotes(th.ReviewNotes)
	out.QueuedMessages = append([]core.Message(nil), th.QueuedMessages...)
	out.Diffs = core.CloneDiffFiles(th.Diffs)
	out.Messages = nil
	return out, nil
}

func (w *demoWorkspaceAdapter) ThreadMessageIDs(threadID string) []string {
	if w == nil || threadID == "" {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	th, ok := w.threads[threadID]
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(th.Messages))
	for i := range th.Messages {
		ids = append(ids, th.Messages[i].ID)
	}
	return ids
}

func (w *demoWorkspaceAdapter) ThreadMessageByID(threadID, messageID string) (core.Message, error) {
	if w == nil || threadID == "" || messageID == "" {
		return core.Message{}, core.ErrThreadNotFound
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	for i := range th.Messages {
		if th.Messages[i].ID == messageID {
			return cloneCoreMessage(th.Messages[i]), nil
		}
	}
	return core.Message{}, core.ErrMessageNotFound
}

func (w *demoWorkspaceAdapter) MessageRevision(threadID, messageID string) uint64 {
	if w == nil || threadID == "" || messageID == "" {
		return 0
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if revs := w.messageRevs[threadID]; revs != nil {
		if rev := revs[messageID]; rev != nil {
			return rev.Load()
		}
	}
	return 0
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

func (w *demoWorkspaceAdapter) HasThread(threadID string) bool {
	return w.hasThread(threadID)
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

func (w *demoWorkspaceAdapter) RepoRevision(repoID string) uint64 {
	if w == nil || repoID == "" {
		return 0
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if rev := w.repoRevisions[repoID]; rev != nil {
		return rev.Load()
	}
	return 0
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
			w.indexRevision.Add(1)
			return cloneCoreRepo(w.repos[i]), nil
		}
	}
	w.repos = append(w.repos, cloneCoreRepo(in))
	w.repoRevisions[in.ID] = &atomic.Uint64{}
	w.bumpRepoRevision(in.ID)
	w.indexRevision.Add(1)
	return cloneCoreRepo(in), nil
}

func (w *demoWorkspaceAdapter) RenameRepo(_ context.Context, repoID, name string) (core.Repo, error) {
	if w == nil || repoID == "" {
		return core.Repo{}, core.ErrRepoNotFound
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return core.Repo{}, errors.New("repo name is required")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.repos {
		if w.repos[i].ID == repoID {
			w.repos[i].Name = name
			w.bumpRepoRevision(repoID)
			w.indexRevision.Add(1)
			return cloneCoreRepo(w.repos[i]), nil
		}
	}
	return core.Repo{}, core.ErrRepoNotFound
}

func (w *demoWorkspaceAdapter) ReorderRepo(_ context.Context, repoID string, index int) error {
	if w == nil || repoID == "" {
		return core.ErrRepoNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	from := -1
	for i := range w.repos {
		if w.repos[i].ID == repoID {
			from = i
			break
		}
	}
	if from < 0 {
		return core.ErrRepoNotFound
	}
	if index < 0 {
		index = 0
	}
	if index >= len(w.repos) {
		index = len(w.repos) - 1
	}
	if from != index {
		moved := w.repos[from]
		if index < from {
			copy(w.repos[index+1:from+1], w.repos[index:from])
		} else {
			copy(w.repos[from:index], w.repos[from+1:index+1])
		}
		w.repos[index] = moved
		w.bumpRepoRevision(repoID)
		w.indexRevision.Add(1)
	}
	return nil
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
			w.bumpThreadRevision(id)
			delete(w.threads, id)
			delete(w.messageRevs, id)
			for apID, ap := range w.pendingApprovals {
				if ap.ThreadID == id {
					delete(w.pendingApprovals, apID)
				}
			}
		}
	}
	w.indexRevision.Add(1)
	return nil
}

func (w *demoWorkspaceAdapter) CreateThread(ctx context.Context, in threadCreationInput) (core.Thread, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return core.Thread{}, err
		}
	}
	return w.RegisterThread(ctx, in.record())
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
	for _, m := range in.Messages {
		w.bumpMessageRevisionLocked(in.ID, m.ID)
	}
	w.indexRevision.Add(1)
	return cloneCoreThreadView(in), nil
}

func (w *demoWorkspaceAdapter) renameThreadLocked(th *core.Thread, customTitle string) (core.Thread, bool) {
	title := strings.TrimSpace(customTitle)
	if th.CustomTitle == title {
		return cloneCoreThreadView(*th), false
	}
	th.CustomTitle = title
	return cloneCoreThreadView(*th), true
}

func (w *demoWorkspaceAdapter) RenameThread(_ context.Context, threadID, customTitle string) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	updated, changed := w.renameThreadLocked(&th, customTitle)
	if changed {
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return updated, nil
}

func (w *demoWorkspaceAdapter) SetThreadGeneratedTitle(_ context.Context, threadID, title string) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	title = strings.TrimSpace(title)
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if th.Title == title {
		return cloneCoreThreadView(th), nil
	}
	th.Title = title
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func demoModelLabel(provider agent.Provider, modelID, label, fallback string) string {
	if label = strings.TrimSpace(label); label != "" {
		return label
	}
	if modelID != "" {
		return modelID
	}
	return fallback
}

func applyDemoThreadModel(th *core.Thread, in threadModelSelection) bool {
	changed := false
	provider := core.NormalizeProvider(th.Provider)
	if raw := strings.TrimSpace(in.Provider); raw != "" {
		next := core.NormalizeProvider(raw)
		if next != provider {
			provider = next
			th.Provider = string(provider)
			th.ServiceTier = ""
			th.ServiceTiers = nil
			th.CurrentTier = ""
			th.ContextWindowID = ""
			th.ContextOptions = nil
			th.ContextWindow = 0
			th.ContextUsed = 0
			th.PermissionMode = agent.NormalizePermissionMode(provider, th.PermissionMode)
			changed = true
		}
	}
	modelID := strings.TrimSpace(in.ModelID)
	if th.ModelID != modelID {
		th.ServiceTier = ""
		if provider == agent.ProviderCodeBuddy {
			th.ContextWindowID = ""
			th.ContextOptions = nil
			th.ContextWindow = 0
			th.ContextUsed = 0
		}
		th.ModelID = modelID
		changed = true
	}
	if label := demoModelLabel(provider, modelID, in.ModelLabel, th.Model); th.Model != label {
		th.Model = label
		changed = true
	}
	if effort := strings.TrimSpace(in.Effort); th.Effort != effort {
		th.Effort = effort
		changed = true
	}
	if tier := strings.TrimSpace(in.ServiceTier); th.ServiceTier != tier {
		th.ServiceTier = tier
		changed = true
	}
	return changed
}

func (w *demoWorkspaceAdapter) SetThreadModel(_ context.Context, threadID string, in threadModelSelection) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if applyDemoThreadModel(&th, in) {
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadServiceTier(_ context.Context, threadID, tier string) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	tier = strings.TrimSpace(tier)
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if tier != "" && len(th.ServiceTiers) > 0 && !agent.HasServiceTier(th.ServiceTiers, tier) {
		return core.Thread{}, errors.New("service tier is not available for this thread")
	}
	if th.ServiceTier != tier {
		th.ServiceTier = tier
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadContextWindow(_ context.Context, threadID, windowID string) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	windowID = strings.TrimSpace(windowID)
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if windowID != "" && th.ContextOptions != nil && len(th.ContextOptions.Choices) > 0 {
		valid := false
		for _, choice := range th.ContextOptions.Choices {
			if strings.TrimSpace(choice.Value) == windowID {
				valid = true
				break
			}
		}
		if !valid {
			return core.Thread{}, errors.New("context window choice is not available for this thread")
		}
	}
	if th.ContextWindowID != windowID {
		th.ContextWindowID = windowID
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadPermission(_ context.Context, threadID, mode string) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	next := agent.NormalizePermissionMode(core.NormalizeProvider(th.Provider), core.ParsePermissionMode(mode))
	if th.PermissionMode != next {
		th.PermissionMode = next
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func applyDemoThreadSessionLocked(th *core.Thread, sessionID string, forkPending bool) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		forkPending = false
	}
	changed := false
	if th.SessionID != sessionID {
		prev := th.SessionID
		provider := core.NormalizeProvider(th.Provider)
		th.SessionID = sessionID
		if prev != "" && provider != agent.ProviderPi && provider != agent.ProviderZCode {
			th.AvailableCommands = nil
		}
		th.Goal = nil
		th.ServiceTiers = nil
		th.CurrentTier = ""
		th.ContextOptions = nil
		if provider == agent.ProviderCodeBuddy {
			th.ContextWindow = 0
			th.ContextUsed = 0
		}
		th.Permissions = nil
		if prev != "" {
			th.CacheGeneration = rand.Text()
		}
		changed = true
	}
	if th.ForkPending != forkPending {
		th.ForkPending = forkPending
		changed = true
	}
	return changed
}

func (w *demoWorkspaceAdapter) SetThreadSession(_ context.Context, threadID, sessionID string, forkPending bool) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if applyDemoThreadSessionLocked(&th, sessionID, forkPending) {
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadHandoff(_ context.Context, threadID string, in threadHandoff) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	source := strings.TrimSpace(in.Source)
	goal := strings.TrimSpace(in.Goal)
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if source != "" && source == th.ID {
		return core.Thread{}, errors.New("handoff source cannot be the same thread")
	}
	if th.HandoffSource != source || th.HandoffGoal != goal {
		th.HandoffSource = source
		th.HandoffGoal = goal
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadGoal(_ context.Context, threadID string, goal *config.SavedGoal) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	var next *config.SavedGoal
	if goal != nil {
		cp := *goal
		cp.ID = strings.TrimSpace(cp.ID)
		cp.Objective = strings.TrimSpace(cp.Objective)
		cp.Status = strings.TrimSpace(cp.Status)
		provider := core.NormalizeProvider(th.Provider)
		if prev := th.Goal; prev != nil && prev.ID == cp.ID && prev.Objective == cp.Objective &&
			cp.TimeUsedSeconds == 0 && (provider == agent.ProviderClaude || provider == agent.ProviderOpenCode) {
			cp.TimeUsedSeconds = prev.TimeUsedSeconds
		}
		next = &cp
	}
	prev := th.Goal
	changed := (prev == nil) != (next == nil) || prev != nil && next != nil && *prev != *next
	if changed {
		th.Goal = next
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadUnread(_ context.Context, threadID string, unread bool) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if th.Unread != unread {
		th.Unread = unread
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadPinned(_ context.Context, threadID string, pinned bool) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if th.Pinned != pinned {
		th.Pinned = pinned
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func cloneContextWindowConfig(in *agent.ContextWindowConfig) *agent.ContextWindowConfig {
	if in == nil {
		return nil
	}
	cp := *in
	cp.Choices = append([]agent.ContextWindowChoice(nil), in.Choices...)
	return &cp
}

func contextWindowConfigEqual(a, b *agent.ContextWindowConfig) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.Current != b.Current || len(a.Choices) != len(b.Choices) {
		return false
	}
	for i := range a.Choices {
		if a.Choices[i] != b.Choices[i] {
			return false
		}
	}
	return true
}

func applyDemoThreadSessionConfig(th *core.Thread, in agent.SessionConfig) bool {
	changed := false
	provider := core.NormalizeProvider(th.Provider)
	if choices := agent.WorkspacePermissions(provider, in.Modes); len(choices) > 0 {
		perms := core.ConvertPermissions(choices, func(key string) string { return key })
		if len(th.Permissions) != len(perms) {
			th.Permissions = perms
			changed = true
		} else {
			for i := range perms {
				if th.Permissions[i] != perms[i] {
					th.Permissions = perms
					changed = true
					break
				}
			}
		}
	}
	tiers := append([]agent.ServiceTier(nil), in.ServiceTiers...)
	current := strings.TrimSpace(in.CurrentTier)
	if provider == agent.ProviderHermes {
		if len(th.ServiceTiers) != len(tiers) || th.CurrentTier != current {
			th.ServiceTiers = tiers
			th.CurrentTier = current
			changed = true
		} else {
			for i := range tiers {
				if th.ServiceTiers[i] != tiers[i] {
					th.ServiceTiers = tiers
					th.CurrentTier = current
					changed = true
					break
				}
			}
		}
		if !agent.HasServiceTier(th.ServiceTiers, th.ServiceTier) && th.ServiceTier != "" {
			th.ServiceTier = ""
			changed = true
		}
	} else if len(tiers) > 0 || current != "" {
		if len(th.ServiceTiers) != len(tiers) || th.CurrentTier != current {
			th.ServiceTiers = tiers
			th.CurrentTier = current
			changed = true
		} else {
			for i := range tiers {
				if th.ServiceTiers[i] != tiers[i] {
					th.ServiceTiers = tiers
					th.CurrentTier = current
					changed = true
					break
				}
			}
		}
	}
	if provider == agent.ProviderCodeBuddy && in.ContextWindow != nil {
		window := cloneContextWindowConfig(in.ContextWindow)
		if !contextWindowConfigEqual(th.ContextOptions, window) {
			th.ContextOptions = window
			changed = true
		}
		if size, err := strconv.Atoi(strings.TrimSpace(window.Current)); err == nil && size > 0 && th.ContextWindow != size {
			th.ContextWindow = size
			changed = true
		}
	}
	return changed
}

func (w *demoWorkspaceAdapter) ApplyThreadSessionConfig(_ context.Context, threadID string, in agent.SessionConfig) (core.Thread, error) {
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if applyDemoThreadSessionConfig(&th, in) {
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadBranch(ctx context.Context, threadID, branch string) (core.Thread, error) {
	if err := ctx.Err(); err != nil {
		return core.Thread{}, err
	}
	branch = strings.TrimSpace(branch)
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if th.Branch == branch {
		return cloneCoreThreadView(th), nil
	}
	th.Branch = branch
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadWorktree(ctx context.Context, threadID, worktreePath string) (core.Thread, error) {
	if err := ctx.Err(); err != nil {
		return core.Thread{}, err
	}
	worktreePath = strings.TrimSpace(worktreePath)
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if th.WorktreePath == worktreePath {
		return cloneCoreThreadView(th), nil
	}
	th.WorktreePath = worktreePath
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadImportedDir(ctx context.Context, threadID, dir string) (core.Thread, error) {
	if err := ctx.Err(); err != nil {
		return core.Thread{}, err
	}
	dir = strings.TrimSpace(dir)
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if dir == "" {
		if th.ImportedDir == nil {
			return cloneCoreThreadView(th), nil
		}
		th.ImportedDir = nil
	} else {
		if th.ImportedDir != nil && *th.ImportedDir == dir {
			return cloneCoreThreadView(th), nil
		}
		next := dir
		th.ImportedDir = &next
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadPullRequest(ctx context.Context, threadID, url, number string) (core.Thread, error) {
	if err := ctx.Err(); err != nil {
		return core.Thread{}, err
	}
	url = strings.TrimSpace(url)
	number = strings.TrimSpace(number)
	if (url == "") != (number == "") {
		return core.Thread{}, errors.New("pull request url and number are required together")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if th.PRURL == url && th.PRNumber == number {
		return cloneCoreThreadView(th), nil
	}
	th.PRURL = url
	th.PRNumber = number
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadReviewNotes(ctx context.Context, threadID string, notes []config.SavedReviewNote) (core.Thread, error) {
	if err := ctx.Err(); err != nil {
		return core.Thread{}, err
	}
	normalized, err := core.NormalizeReviewNotes(notes)
	if err != nil {
		return core.Thread{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if slices.EqualFunc(th.ReviewNotes, normalized, func(a, b config.SavedReviewNote) bool {
		return reflect.DeepEqual(a, b)
	}) {
		return cloneCoreThreadView(th), nil
	}
	th.ReviewNotes = core.CloneReviewNotes(normalized)
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SetThreadDiffs(ctx context.Context, threadID string, diffs []core.DiffFile) (core.Thread, error) {
	if err := ctx.Err(); err != nil {
		return core.Thread{}, err
	}
	normalized, err := core.NormalizeDiffFiles(diffs)
	if err != nil {
		return core.Thread{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	totalAdd, totalDel := 0, 0
	for _, d := range normalized {
		totalAdd += d.Added
		totalDel += d.Deleted
	}
	th.Diffs = core.CloneDiffFiles(normalized)
	th.Added = totalAdd
	th.Deleted = totalDel
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) findMessageLocked(th *core.Thread, messageID string) *core.Message {
	if th == nil || messageID == "" {
		return nil
	}
	for i := range th.Messages {
		if th.Messages[i].ID == messageID {
			return &th.Messages[i]
		}
	}
	return nil
}

func (w *demoWorkspaceAdapter) SetMessageChangedFiles(ctx context.Context, threadID, messageID string, files []core.DiffFile) (core.Message, error) {
	if err := ctx.Err(); err != nil {
		return core.Message{}, err
	}
	normalized, err := core.NormalizeDiffFiles(files)
	if err != nil {
		return core.Message{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	msg := w.findMessageLocked(&th, messageID)
	if msg == nil {
		return core.Message{}, core.ErrMessageNotFound
	}
	if slices.EqualFunc(msg.ChangedFiles, normalized, func(a, b core.DiffFile) bool {
		return reflect.DeepEqual(a, b)
	}) {
		return cloneCoreMessage(*msg), nil
	}
	msg.ChangedFiles = core.CloneDiffFiles(normalized)
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, messageID)
	w.bumpThreadRevision(threadID)
	return cloneCoreMessage(*msg), nil
}

func (w *demoWorkspaceAdapter) RecordMessageCIWatch(ctx context.Context, threadID, messageID string, watch config.SavedCI) (core.Message, error) {
	if err := ctx.Err(); err != nil {
		return core.Message{}, err
	}
	watch, err := core.NormalizeCIWatch(watch)
	if err != nil {
		return core.Message{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	msg := w.findMessageLocked(&th, messageID)
	if msg == nil {
		return core.Message{}, core.ErrMessageNotFound
	}
	changed := false
	for i := range msg.CI {
		prev := &msg.CI[i]
		if prev.Branch == watch.Branch && prev.Head == watch.Head &&
			(prev.URL == watch.URL || prev.URL == "" || watch.URL == "") {
			if prev.URL == "" && watch.URL != "" {
				prev.URL = watch.URL
				changed = true
			}
			if !changed {
				return cloneCoreMessage(*msg), nil
			}
			break
		}
	}
	if !changed {
		msg.CI = append(msg.CI, watch)
	}
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, messageID)
	w.bumpThreadRevision(threadID)
	return cloneCoreMessage(*msg), nil
}

func (w *demoWorkspaceAdapter) SetMessageCreatedPR(ctx context.Context, threadID, messageID string, pr *config.SavedPRBadge) (core.Message, error) {
	if err := ctx.Err(); err != nil {
		return core.Message{}, err
	}
	normalized, err := core.NormalizeSavedPRBadge(pr)
	if err != nil {
		return core.Message{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	msg := w.findMessageLocked(&th, messageID)
	if msg == nil {
		return core.Message{}, core.ErrMessageNotFound
	}
	same := (msg.CreatedPR == nil) == (normalized == nil)
	if same && normalized != nil && msg.CreatedPR != nil {
		same = *msg.CreatedPR == *normalized
	}
	if same {
		return cloneCoreMessage(*msg), nil
	}
	if normalized == nil {
		msg.CreatedPR = nil
	} else {
		cp := *normalized
		msg.CreatedPR = &cp
	}
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, messageID)
	w.bumpThreadRevision(threadID)
	return cloneCoreMessage(*msg), nil
}

func (w *demoWorkspaceAdapter) SetMessageApprovals(ctx context.Context, threadID, messageID string, approvals []config.SavedApproval) (core.Message, error) {
	if err := ctx.Err(); err != nil {
		return core.Message{}, err
	}
	normalized, err := core.NormalizeApprovalHistory(approvals)
	if err != nil {
		return core.Message{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	msg := w.findMessageLocked(&th, messageID)
	if msg == nil {
		return core.Message{}, core.ErrMessageNotFound
	}
	if slices.Equal(msg.Approvals, normalized) {
		return cloneCoreMessage(*msg), nil
	}
	msg.Approvals = core.CloneApprovals(normalized)
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, messageID)
	w.bumpThreadRevision(threadID)
	return cloneCoreMessage(*msg), nil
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

func (w *demoWorkspaceAdapter) AnnounceThreadCreated(string) {}
func (w *demoWorkspaceAdapter) TouchThread(string)           {}

func (w *demoWorkspaceAdapter) DeleteThread(_ context.Context, threadID string, _, _ bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.threads[threadID]; !ok {
		return core.ErrThreadNotFound
	}
	delete(w.threads, threadID)
	delete(w.messageRevs, threadID)
	for apID, ap := range w.pendingApprovals {
		if ap.ThreadID == threadID {
			delete(w.pendingApprovals, apID)
		}
	}
	w.bumpThreadRevision(threadID)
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
		w.bumpMessageRevisionLocked(threadID, msg.ID)
	}
	th.UpdatedAt = time.Now().UTC()
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return msg, nil
}

func nextDemoMessageIDForThread(th core.Thread) string {
	used := make(map[string]bool, len(th.Messages)+len(th.QueuedMessages))
	for _, m := range th.Messages {
		used[m.ID] = true
	}
	for _, m := range th.QueuedMessages {
		used[m.ID] = true
	}
	for n := len(th.Messages) + len(th.QueuedMessages) + 1; ; n++ {
		id := "msg-demo-" + strconv.Itoa(n)
		if !used[id] {
			return id
		}
	}
}

func previewDemoTargetFile(th core.Thread) string {
	for _, d := range th.Diffs {
		if strings.TrimSpace(d.Name) != "" {
			return d.Name
		}
		if strings.TrimSpace(d.Path) != "" {
			return filepath.Base(d.Path)
		}
	}
	return "main.go"
}

// PreviewTurn synthesizes a UI-local Demo Fixture preview prompt/reply turn
// from the typed semantic send input and commits it to the demo adapter's own
// state. It never touches the Workspace Engine, persistence, or remote sync.
func (w *demoWorkspaceAdapter) PreviewTurn(ctx context.Context, threadID string, in core.SendMessageInput, locale string) (previewTurnResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return previewTurnResult{}, err
		}
	}
	if w == nil {
		return previewTurnResult{}, core.ErrThreadNotFound
	}
	text := strings.TrimSpace(in.Text)
	atts := slices.Clone(in.LocalAttachments)
	if text == "" && len(atts) == 0 && len(in.Attachments) == 0 {
		return previewTurnResult{}, errors.New("message text is required")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return previewTurnResult{}, core.ErrThreadNotFound
	}
	displayText := formatPromptDisplay(text, in.QuotedFiles)
	userID := nextDemoMessageIDForThread(th)
	userMsg := core.Message{
		ID:                userID,
		Role:              "user",
		Text:              displayText,
		StagedAttachments: slices.Clone(atts),
	}
	if in.Handoff != nil {
		userMsg.AutoHandoff = in.Handoff.AutoNote
		userMsg.HandoffFrom = in.Handoff.From
		userMsg.HandoffTo = in.Handoff.To
	}
	for _, att := range atts {
		if att.IsImage {
			userMsg.ImageFiles = append(userMsg.ImageFiles, att.Path)
		} else if att.Path != "" {
			userMsg.AttachmentFiles = append(userMsg.AttachmentFiles, att.Path)
		}
	}
	th.Messages = append(th.Messages, userMsg)
	targetFile := previewDemoTargetFile(th)
	if len(th.Diffs) > 0 {
		th.Diffs[0].Added += 3
	}
	if strings.TrimSpace(locale) == "" {
		locale = "en"
	}
	replyText := i18n.Tf(locale, "reply.updatedFile", map[string]any{"file": targetFile})
	replyID := nextDemoMessageIDForThread(th)
	reply := core.Message{
		ID:                replyID,
		Role:              "assistant",
		Text:              replyText,
		ReasoningDuration: "2s",
		ReasoningSteps: []string{
			"分析补充指令：" + text,
			"更新 " + targetFile + " 并复跑当前 worktree 测试。",
		},
		Tools: []core.ToolCall{
			{ID: "tg-demo-1", Kind: "edit", Label: "Edited " + targetFile, DurationText: "0.8s", Output: "Applied follow-up changes in worktree."},
			{ID: "tg-demo-2", Kind: "file", Label: "Verified tests in worktree", DurationText: "1.1s", Output: "All checks passed."},
		},
	}
	th.Messages = append(th.Messages, reply)
	th.Status = "ready"
	th.UpdatedAt = time.Now().UTC()
	if len(th.Messages) > 0 {
		th.Snippet = core.CleanSnippet(th.Messages)
	}
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, userMsg.ID)
	w.bumpMessageRevisionLocked(threadID, reply.ID)
	w.bumpThreadRevision(threadID)
	logs := []string{
		fmt.Sprintf("$ %s %q", th.Provider, text),
		"✓ Updated " + targetFile + " and verified tests.",
	}
	return previewTurnResult{Thread: cloneCoreThreadView(th), TerminalLogs: logs}, nil
}

// PreviewHook synthesizes the UI-local Demo Fixture hook prompt and pending
// approval from semantic branch/prompt inputs and commits them locally.
func (w *demoWorkspaceAdapter) PreviewHook(ctx context.Context, threadID, branch, prompt string) (core.Thread, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return core.Thread{}, err
		}
	}
	if w == nil {
		return core.Thread{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	message := core.Message{
		ID:   nextDemoMessageIDForThread(th),
		Role: "assistant",
		Text: prompt,
	}
	th.Messages = append(th.Messages, message)
	w.bumpMessageRevisionLocked(threadID, message.ID)
	approval := core.Approval{
		ID:        "ap-demo-" + strconv.FormatInt(time.Now().UnixNano(), 36),
		ThreadID:  threadID,
		Branch:    branch,
		ToolName:  "PreToolUse",
		Command:   "Run git push -u origin " + branch,
		MessageID: message.ID,
	}
	if w.pendingApprovals == nil {
		w.pendingApprovals = make(map[string]core.Approval)
	}
	w.pendingApprovals[approval.ID] = approval
	th.Status = "waiting"
	th.Unread = true
	th.Snippet = core.CleanSnippet(th.Messages)
	th.UpdatedAt = time.Now().UTC()
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) nextDemoMessageID(threadID string) string {
	return nextDemoMessageIDForThread(w.threads[threadID])
}

func demoQueuedMessage(id, text string, in core.SendMessageInput, prevAttachments []core.StagedAttachment, replaceAttachments bool) core.Message {
	attachments := prevAttachments
	if replaceAttachments {
		attachments = nil
		for _, a := range in.LocalAttachments {
			attachments = append(attachments, a)
		}
		for _, a := range in.Attachments {
			attachments = append(attachments, core.StagedAttachment{Name: a.Name})
		}
	}
	summary := strings.TrimSpace(in.AttachedSummary)
	if summary == "" && (len(in.LocalAttachments) > 0 || len(in.Attachments) > 0) {
		names := make([]string, 0, len(in.LocalAttachments)+len(in.Attachments))
		for _, a := range in.LocalAttachments {
			if a.Name != "" {
				names = append(names, a.Name)
			}
		}
		for _, a := range in.Attachments {
			if a.Name != "" {
				names = append(names, a.Name)
			}
		}
		summary = strings.Join(names, ", ")
	}
	msg := core.Message{
		ID:              id,
		Role:            "user",
		Text:            text,
		AttachedSummary: summary,
		PermissionMode:  core.ParsePermissionMode(in.PermissionMode),
		QuotedFiles:     append([]string(nil), in.QuotedFiles...),
	}
	if in.Handoff != nil {
		msg.HandoffFrom = in.Handoff.From
		msg.HandoffTo = in.Handoff.To
	}
	for _, a := range attachments {
		if a.IsImage {
			msg.ImageFiles = append(msg.ImageFiles, a.Path)
		} else if a.Path != "" {
			msg.AttachmentFiles = append(msg.AttachmentFiles, a.Path)
		}
	}
	return msg
}

func (w *demoWorkspaceAdapter) AddQueuedMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	if err := ctx.Err(); err != nil {
		return core.Message{}, err
	}
	text := strings.TrimSpace(in.Text)
	if text == "" && len(in.LocalAttachments) == 0 && len(in.Attachments) == 0 {
		return core.Message{}, errors.New("message text is required")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].HasPendingQuestion() {
		return core.Message{}, core.ErrQuestionPending
	}
	msg := demoQueuedMessage(w.nextDemoMessageID(threadID), text, in, nil, true)
	th.QueuedMessages = append(th.QueuedMessages, msg)
	th.Unread = false
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreMessage(msg), nil
}

func (w *demoWorkspaceAdapter) EditQueuedMessage(ctx context.Context, threadID, messageID string, in core.SendMessageInput) (core.Message, error) {
	if err := ctx.Err(); err != nil {
		return core.Message{}, err
	}
	if threadID == "" || messageID == "" {
		return core.Message{}, core.ErrMessageNotFound
	}
	text := strings.TrimSpace(in.Text)
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	idx := -1
	for i, msg := range th.QueuedMessages {
		if msg.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return core.Message{}, core.ErrMessageNotFound
	}
	old := th.QueuedMessages[idx]
	hasNewAttachments := len(in.LocalAttachments) > 0 || len(in.Attachments) > 0
	if text == "" && !hasNewAttachments && len(old.ImageFiles) == 0 && len(old.AttachmentFiles) == 0 && len(old.StagedAttachments) == 0 {
		return core.Message{}, errors.New("message text is required")
	}
	prevAttachments := make([]core.StagedAttachment, 0, len(old.ImageFiles)+len(old.AttachmentFiles))
	for _, p := range old.ImageFiles {
		prevAttachments = append(prevAttachments, core.StagedAttachment{Name: p, Path: p, IsImage: true})
	}
	for _, p := range old.AttachmentFiles {
		prevAttachments = append(prevAttachments, core.StagedAttachment{Name: p, Path: p})
	}
	updated := demoQueuedMessage(old.ID, text, in, prevAttachments, hasNewAttachments)
	if !hasNewAttachments {
		updated.AttachedSummary = old.AttachedSummary
	}
	if updated.AttachedSummary == "" && text == "" {
		updated.AttachedSummary = old.AttachedSummary
	}
	if in.Handoff == nil {
		updated.HandoffFrom = old.HandoffFrom
		updated.HandoffTo = old.HandoffTo
	}
	th.QueuedMessages[idx] = updated
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return cloneCoreMessage(updated), nil
}

func (w *demoWorkspaceAdapter) AnswerQuestion(_ context.Context, threadID, questionID string, in core.AnswerQuestionInput) (core.Message, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Message{}, core.ErrThreadNotFound
	}
	for mi := range th.Messages {
		msg := &th.Messages[mi]
		for qi := range msg.Questions {
			q := &msg.Questions[qi]
			if q.ID != questionID && q.ID+"-text" != questionID {
				continue
			}
			canCancel := q.CanCancel || q.Async
			if !in.Validate(q.Items, canCancel) {
				return core.Message{}, core.ErrQuestionAnswer
			}
			entry := core.QuestionHistoryEntry{
				ID: q.ID, Items: agent.PublicQuestions(q.Items),
				Async: q.Async, Echo: q.Echo,
				Submitted: !in.Cancel, Skipped: in.Cancel,
			}
			if !in.Cancel {
				entry.Answers = agent.PublicAnswers(q.Items, in.Answers)
			}
			msg.QuestionHistory = append(msg.QuestionHistory, entry)
			msg.Questions = append(msg.Questions[:qi], msg.Questions[qi+1:]...)
			w.bumpMessageRevisionLocked(threadID, msg.ID)
			if th.Status == "waiting" {
				hasPending := len(msg.Questions) > 0
				for _, ap := range w.pendingApprovals {
					if ap.ThreadID == threadID && ap.Decision == "" {
						hasPending = true
						break
					}
				}
				if !hasPending {
					th.Status = "ready"
				}
			}
			w.threads[threadID] = th
			w.bumpThreadRevision(threadID)
			return cloneCoreMessage(*msg), nil
		}
	}
	return core.Message{}, core.ErrQuestionClosed
}

func (w *demoWorkspaceAdapter) ResolveApproval(_ context.Context, threadID, approvalID, decision string) (core.Approval, error) {
	norm := "approved"
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "always", "always_allowed", "alwaysallowed":
		norm = "always_allowed"
	case "deny", "denied":
		norm = "denied"
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pendingApprovals == nil {
		w.pendingApprovals = make(map[string]core.Approval)
	}
	foundID := ""
	var target core.Approval
	for id, ap := range w.pendingApprovals {
		if ap.ID == approvalID || (ap.HookApprovalID != "" && ap.HookApprovalID == approvalID) {
			if threadID != "" && ap.ThreadID != threadID {
				continue
			}
			foundID = id
			target = ap
			break
		}
	}
	if foundID == "" {
		return core.Approval{}, core.ErrApprovalNotFound
	}
	if target.Decision != "" {
		return core.Approval{}, core.ErrApprovalResolved
	}
	target.Decision = norm
	w.pendingApprovals[foundID] = target
	th, ok := w.threads[target.ThreadID]
	if !ok {
		return core.Approval{}, core.ErrThreadNotFound
	}
	historyID := target.MessageID
	var msg *core.Message
	for i := range th.Messages {
		if th.Messages[i].ID == historyID {
			msg = &th.Messages[i]
			break
		}
	}
	if msg == nil && len(th.Messages) > 0 {
		msg = &th.Messages[len(th.Messages)-1]
	}
	if msg != nil {
		msg.Approvals = append(msg.Approvals, config.SavedApproval{
			ToolID: target.ToolID, Headline: target.Command, Decision: norm,
		})
		outcome := "approved"
		if norm == "denied" {
			outcome = "denied"
		}
		for i := range msg.Tools {
			tool := &msg.Tools[i]
			if target.ToolID != "" && tool.ID == target.ToolID ||
				target.ToolID == "" && target.Command != "" && (tool.Command == target.Command || tool.Label == target.Command) {
				tool.Approval = outcome
			}
		}
		w.bumpMessageRevisionLocked(threadID, msg.ID)
	}
	hasPending := false
	for _, ap := range w.pendingApprovals {
		if ap.ThreadID == threadID && ap.Decision == "" {
			hasPending = true
			break
		}
	}
	if !hasPending && len(th.Messages) > 0 && len(th.Messages[len(th.Messages)-1].Questions) > 0 {
		hasPending = true
	}
	if th.Status == "waiting" {
		if hasPending {
			th.Status = "waiting"
		} else {
			th.Status = "ready"
		}
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return target, nil
}

func (w *demoWorkspaceAdapter) seedPendingApproval(ap core.Approval) {
	if w == nil || ap.ID == "" || ap.ThreadID == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pendingApprovals == nil {
		w.pendingApprovals = make(map[string]core.Approval)
	}
	w.pendingApprovals[ap.ID] = ap
}

func (w *demoWorkspaceAdapter) PendingApprovals(threadID string) []core.Approval {
	if w == nil || threadID == "" {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	var out []core.Approval
	for _, ap := range w.pendingApprovals {
		if ap.ThreadID == threadID && ap.Decision == "" {
			out = append(out, ap)
		}
	}
	slices.SortFunc(out, func(a, b core.Approval) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func demoResetSessionFields(th *core.Thread) {
	th.SessionID = ""
	th.ForkPending = false
	th.CacheGeneration = "demo-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	th.ContextWindowID = ""
	th.ContextOptions = nil
	th.ContextUsed = 0
	th.ContextWindow = 0
	th.AvailableCommands = nil
	th.Goal = nil
	th.Tasks = nil
	th.TUIStartedAt = ""
}

func demoIncomingUserMessage(th *core.Thread, text string, in core.SendMessageInput, attachments []core.StagedAttachment) core.Message {
	text = strings.TrimSpace(text)
	summary := strings.TrimSpace(in.AttachedSummary)
	if summary == "" && len(attachments) > 0 {
		names := make([]string, 0, len(attachments))
		for _, a := range attachments {
			if a.Name != "" {
				names = append(names, a.Name)
			}
		}
		summary = strings.Join(names, ", ")
	}
	msg := core.Message{
		ID:              wNextDemoMessageID(th),
		Role:            "user",
		Text:            text,
		AttachedSummary: summary,
		PermissionMode:  core.ParsePermissionMode(in.PermissionMode),
	}
	if in.Handoff != nil {
		msg.HandoffFrom = in.Handoff.From
		msg.HandoffTo = in.Handoff.To
	}
	for _, a := range attachments {
		if a.IsImage {
			msg.ImageFiles = append(msg.ImageFiles, a.Path)
		} else if a.Path != "" {
			msg.AttachmentFiles = append(msg.AttachmentFiles, a.Path)
		}
	}
	return msg
}

func wNextDemoMessageID(th *core.Thread) string {
	return "msg-demo-" + strconv.Itoa(len(th.Messages)+len(th.QueuedMessages)+1)
}

func (w *demoWorkspaceAdapter) validateDemoEditableLocked(th *core.Thread) error {
	if th == nil {
		return core.ErrThreadNotFound
	}
	if th.Status != "" && th.Status != "ready" || len(th.QueuedMessages) > 0 {
		return core.ErrThreadBusy
	}
	if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].IsStreaming {
		return core.ErrThreadBusy
	}
	return nil
}

func demoFindUserMessage(th *core.Thread, messageID string) (int, int, error) {
	idx, lastUser := -1, -1
	for i := range th.Messages {
		if th.Messages[i].ID == messageID {
			idx = i
		}
		if th.Messages[i].Role == "user" {
			lastUser = i
		}
	}
	if idx < 0 {
		return -1, -1, core.ErrMessageNotFound
	}
	if th.Messages[idx].Role != "user" {
		return -1, -1, errors.New("only user messages can be edited or retried")
	}
	return idx, lastUser, nil
}

func (w *demoWorkspaceAdapter) EditMessage(_ context.Context, threadID, messageID string, in core.EditMessageInput) (core.Thread, error) {
	attachments := append([]core.StagedAttachment(nil), in.LocalAttachments...)
	text := strings.TrimSpace(in.Text)
	if text == "" && len(attachments) == 0 {
		return core.Thread{}, errors.New("message text is required")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if err := w.validateDemoEditableLocked(&th); err != nil {
		return core.Thread{}, err
	}
	idx, lastUser, err := demoFindUserMessage(&th, messageID)
	if err != nil {
		return core.Thread{}, err
	}
	if idx != lastUser {
		return core.Thread{}, errors.New("only the latest user message can be edited")
	}
	sendIn := core.SendMessageInput{
		Text: text, LocalAttachments: attachments, QuotedFiles: in.QuotedFiles,
		PermissionMode: in.PermissionMode, AttachedSummary: in.AttachedSummary, Handoff: in.Handoff,
	}
	th.Messages = append([]core.Message(nil), th.Messages[:idx]...)
	userMsg := demoIncomingUserMessage(&th, text, sendIn, attachments)
	demoResetSessionFields(&th)
	assistant := core.Message{ID: wNextDemoMessageIDWithOffset(&th, 1), Role: "assistant", IsStreaming: true}
	th.Messages = append(th.Messages, userMsg, assistant)
	th.Status = "running"
	th.Snippet = "工作中…"
	th.UpdatedAt = time.Now().UTC()
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, userMsg.ID)
	w.bumpMessageRevisionLocked(threadID, assistant.ID)
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) RetryMessage(_ context.Context, threadID, messageID string, in core.RetryMessageInput) (core.Thread, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if err := w.validateDemoEditableLocked(&th); err != nil {
		return core.Thread{}, err
	}
	idx, lastUser, err := demoFindUserMessage(&th, messageID)
	if err != nil {
		return core.Thread{}, err
	}
	if idx != lastUser {
		return core.Thread{}, errors.New("only the latest user message can be retried")
	}
	target := th.Messages[idx]
	var attachments []core.StagedAttachment
	for _, p := range target.ImageFiles {
		if strings.TrimSpace(p) != "" {
			attachments = append(attachments, core.StagedAttachment{Name: filepath.Base(p), Path: p, IsImage: true})
		}
	}
	for _, p := range target.AttachmentFiles {
		if strings.TrimSpace(p) != "" {
			attachments = append(attachments, core.StagedAttachment{Name: filepath.Base(p), Path: p})
		}
	}
	if strings.TrimSpace(target.Text) == "" && len(attachments) == 0 {
		return core.Thread{}, errors.New("message text is required")
	}
	sendIn := core.SendMessageInput{
		Text: target.Text, LocalAttachments: attachments, QuotedFiles: slices.Clone(target.QuotedFiles),
		AttachedSummary: target.AttachedSummary, PermissionMode: in.PermissionMode,
	}
	userMsg := demoIncomingUserMessage(&th, target.Text, sendIn, attachments)
	userMsg.HandoffFrom, userMsg.HandoffTo = "", ""
	assistant := core.Message{ID: wNextDemoMessageIDWithOffset(&th, 1), Role: "assistant", IsStreaming: true}
	th.Messages = append(th.Messages, userMsg, assistant)
	th.Status = "running"
	th.Snippet = "工作中…"
	th.UpdatedAt = time.Now().UTC()
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, userMsg.ID)
	w.bumpMessageRevisionLocked(threadID, assistant.ID)
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func wNextDemoMessageIDWithOffset(th *core.Thread, offset int) string {
	return "msg-demo-" + strconv.Itoa(len(th.Messages)+len(th.QueuedMessages)+1+offset)
}

func (w *demoWorkspaceAdapter) DeleteMessage(_ context.Context, threadID, messageID string) (core.Thread, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if th.Status == "running" || th.Status == "waiting" || len(th.QueuedMessages) > 0 {
		return core.Thread{}, core.ErrThreadBusy
	}
	idx := -1
	for i := range th.Messages {
		if th.Messages[i].ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return core.Thread{}, core.ErrMessageNotFound
	}
	if th.Messages[idx].IsStreaming {
		return core.Thread{}, core.ErrThreadBusy
	}
	th.Messages = append(th.Messages[:idx], th.Messages[idx+1:]...)
	th.UpdatedAt = time.Now().UTC()
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, messageID)
	w.bumpThreadRevision(threadID)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) PromoteQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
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
	if idx > 0 {
		msg := th.QueuedMessages[idx]
		th.QueuedMessages = append([]core.Message{msg}, append(th.QueuedMessages[:idx], th.QueuedMessages[idx+1:]...)...)
	}
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return true, nil
}

func (w *demoWorkspaceAdapter) RemoveQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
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
	th.QueuedMessages = append(th.QueuedMessages[:idx], th.QueuedMessages[idx+1:]...)
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return true, nil
}

func (w *demoWorkspaceAdapter) SendQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	return w.drainDemoQueuedMessage(ctx, threadID, messageID)
}

func (w *demoWorkspaceAdapter) SteerQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	return w.drainDemoQueuedMessage(ctx, threadID, messageID)
}

func (w *demoWorkspaceAdapter) drainDemoQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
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
	msg := th.QueuedMessages[idx]
	th.QueuedMessages = append(th.QueuedMessages[:idx], th.QueuedMessages[idx+1:]...)
	if msg.Role == "" {
		msg.Role = "user"
	}
	th.Messages = append(th.Messages, msg)
	th.Status = "running"
	th.UpdatedAt = time.Now().UTC()
	w.threads[threadID] = th
	w.bumpMessageRevisionLocked(threadID, msg.ID)
	w.bumpThreadRevision(threadID)
	return true, nil
}

func (w *demoWorkspaceAdapter) MoveQueuedMessage(ctx context.Context, threadID, messageID string, index int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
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
	if from < 0 {
		return false, nil
	}
	msg := th.QueuedMessages[from]
	next := append(append([]core.Message(nil), th.QueuedMessages[:from]...), th.QueuedMessages[from+1:]...)
	if index < 0 {
		index = 0
	}
	if index > len(next) {
		index = len(next)
	}
	next = append(next, core.Message{})
	copy(next[index+1:], next[index:])
	next[index] = msg
	th.QueuedMessages = next
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return true, nil
}

func (w *demoWorkspaceAdapter) ClearQueue(ctx context.Context, threadID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return false, core.ErrThreadNotFound
	}
	if len(th.QueuedMessages) == 0 {
		return true, nil
	}
	th.QueuedMessages = nil
	w.threads[threadID] = th
	w.bumpThreadRevision(threadID)
	return true, nil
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
	msgID := "msg-demo-steer-" + strconv.Itoa(len(th.Messages)+1)
	th.Messages = append(th.Messages, core.Message{ID: msgID, Role: "user", Text: strings.TrimSpace(prompt)})
	w.bumpMessageRevisionLocked(threadID, msgID)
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
		w.bumpMessageRevisionLocked(threadID, th.Messages[n-1].ID)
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
	if strings.TrimSpace(in.Head) == "" {
		return false, nil
	}
	terminal := in.Result == "passed" || in.Result == "failed"
	changed := false
	for mi := range th.Messages {
		msgChanged := false
		for ci := range th.Messages[mi].CI {
			watch := &th.Messages[mi].CI[ci]
			if watch.Head != in.Head {
				continue
			}
			if in.HasPR && watch.Branch == in.Branch && watch.URL == "" {
				watch.URL = in.URL
				changed = true
				msgChanged = true
			}
			if watch.URL != in.URL || (!in.HasPR && watch.Result != "") {
				continue
			}
			if terminal && watch.Result != in.Result {
				watch.Result = in.Result
				th.Unread = true
				changed = true
				msgChanged = true
			}
		}
		if msgChanged {
			w.bumpMessageRevisionLocked(threadID, th.Messages[mi].ID)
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

func (w *demoWorkspaceAdapter) SyncTUISession(ctx context.Context, threadID string, in core.TUISyncInput) (core.TUISyncResult, error) {
	if err := ctx.Err(); err != nil {
		return core.TUISyncResult{}, err
	}
	if w == nil {
		return core.TUISyncResult{}, core.ErrThreadNotFound
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.TUISyncResult{}, core.ErrThreadNotFound
	}
	if th.Status == "running" {
		return core.TUISyncResult{}, core.ErrThreadBusy
	}
	changed := false
	transcriptChanged := false
	sessionBound := false
	titleChanged := false
	if sid := strings.TrimSpace(in.SessionID); sid != "" && strings.TrimSpace(th.SessionID) == "" {
		if applyDemoThreadSessionLocked(&th, sid, false) {
			changed = true
			sessionBound = true
		}
	}
	hadMessages := len(th.Messages) > 0
	if len(in.Turns) > 0 {
		merged, mergedChanged := core.MergeSessionTurns(th.Messages, in.Turns)
		if mergedChanged {
			oldByID := make(map[string]core.Message, len(th.Messages))
			for _, m := range th.Messages {
				if m.ID != "" {
					oldByID[m.ID] = m
				}
			}
			th.Messages = merged
			for _, m := range th.Messages {
				if old, ok := oldByID[m.ID]; ok && core.MessagesEqual(old, m) {
					continue
				}
				w.bumpMessageRevisionLocked(threadID, m.ID)
			}
			if len(th.Messages) > 0 {
				th.Snippet = core.CleanSnippet(th.Messages)
			}
			transcriptChanged = true
			changed = true
			if !hadMessages {
				if title, ok := core.UpgradeSessionTitle(th.Title, th.Branch, th.Messages); ok {
					th.Title = title
					titleChanged = true
				}
			}
		}
	}
	tui := strings.TrimSpace(in.TUIStartedAt)
	if th.TUIStartedAt != tui {
		th.TUIStartedAt = tui
		changed = true
	}
	if gen := strings.TrimSpace(in.CacheGeneration); gen != "" && th.CacheGeneration != gen {
		th.CacheGeneration = gen
		changed = true
	}
	if changed {
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return core.TUISyncResult{
		Thread:            cloneCoreThreadView(th),
		TranscriptChanged: transcriptChanged,
		SessionBound:      sessionBound,
		TitleChanged:      titleChanged,
	}, nil
}

func demoExternalThreadFromInput(in core.ExternalThreadInput, id string) core.Thread {
	worktreePath := strings.TrimSpace(in.WorktreePath)
	provider := core.NormalizeProvider(in.Provider)
	workspace := strings.TrimSpace(in.Workspace)
	if workspace == "" {
		workspace = "worktree"
	}
	baseBranch := strings.TrimSpace(in.BaseBranch)
	if baseBranch == "" {
		baseBranch = "main"
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = strings.TrimSpace(in.Branch)
	}
	if title == "" {
		title = filepath.Base(worktreePath)
	}
	modelLabel := strings.TrimSpace(in.ModelLabel)
	if modelLabel == "" {
		modelLabel = strings.TrimSpace(in.ModelID)
	}
	if modelLabel == "" {
		modelLabel = string(provider)
	}
	permissionMode := agent.DefaultPermissionMode(provider)
	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		permissionMode = agent.NormalizePermissionMode(provider, core.ParsePermissionMode(raw))
	}
	updatedAt := in.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	msgs := core.MessagesFromExternalInput(in.Messages)
	return core.Thread{
		ID:                id,
		RepoID:            strings.TrimSpace(in.RepoID),
		RepoName:          strings.TrimSpace(in.RepoName),
		Title:             title,
		Branch:            strings.TrimSpace(in.Branch),
		BaseBranch:        baseBranch,
		WorktreePath:      worktreePath,
		Workspace:         workspace,
		Provider:          string(provider),
		Model:             modelLabel,
		ModelID:           strings.TrimSpace(in.ModelID),
		Effort:            strings.TrimSpace(in.Effort),
		ServiceTier:       strings.TrimSpace(in.ServiceTier),
		SessionID:         strings.TrimSpace(in.SessionID),
		PermissionMode:    permissionMode,
		Pinned:            in.Pinned,
		Status:            "ready",
		UpdatedAt:         updatedAt,
		ExternalSource:    strings.TrimSpace(in.ExternalSource),
		ExternalID:        strings.TrimSpace(in.ExternalID),
		ExternalUpdatedAt: strings.TrimSpace(in.ExternalUpdatedAt),
		ExternalMsgCount:  len(msgs),
		Messages:          msgs,
		Snippet:           core.CleanSnippet(msgs),
	}
}

func (w *demoWorkspaceAdapter) ImportExternalThread(ctx context.Context, in core.ExternalThreadInput) (core.Thread, error) {
	if err := ctx.Err(); err != nil {
		return core.Thread{}, err
	}
	if strings.TrimSpace(in.ExternalSource) == "" || strings.TrimSpace(in.ExternalID) == "" {
		return core.Thread{}, errors.New("external source and id are required")
	}
	if strings.TrimSpace(in.WorktreePath) == "" {
		return core.Thread{}, errors.New("worktree path is required")
	}
	if strings.TrimSpace(in.Provider) == "" {
		return core.Thread{}, errors.New("provider is required")
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = "th-" + rand.Text()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.threads[id]; exists {
		return core.Thread{}, errors.New("thread already exists")
	}
	th := demoExternalThreadFromInput(in, id)
	w.threadOrder = append([]string{th.ID}, w.threadOrder...)
	w.threads[th.ID] = cloneCoreThreadView(th)
	w.bumpThreadRevision(th.ID)
	for _, m := range th.Messages {
		w.bumpMessageRevisionLocked(th.ID, m.ID)
	}
	w.indexRevision.Add(1)
	return cloneCoreThreadView(th), nil
}

func (w *demoWorkspaceAdapter) SyncExternalThread(ctx context.Context, threadID string, in core.ExternalThreadSyncInput) (core.ExternalThreadSyncResult, error) {
	if err := ctx.Err(); err != nil {
		return core.ExternalThreadSyncResult{}, err
	}
	if strings.TrimSpace(in.ExternalSource) == "" || strings.TrimSpace(in.ExternalID) == "" {
		return core.ExternalThreadSyncResult{}, errors.New("external source and id are required")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	th, ok := w.threads[threadID]
	if !ok {
		return core.ExternalThreadSyncResult{}, core.ErrThreadNotFound
	}
	if th.Status == "running" {
		return core.ExternalThreadSyncResult{Thread: cloneCoreThreadView(th)}, nil
	}
	changed := false
	extSource := strings.TrimSpace(in.ExternalSource)
	extID := strings.TrimSpace(in.ExternalID)
	if th.ExternalSource == "" {
		th.ExternalSource = extSource
		th.ExternalID = extID
		changed = true
	}
	if th.SessionID == "" && strings.TrimSpace(in.NativeSessionID) != "" {
		if applyDemoThreadSessionLocked(&th, in.NativeSessionID, false) {
			changed = true
		}
	}
	if th.Branch == "" && strings.TrimSpace(in.Branch) != "" {
		th.Branch = strings.TrimSpace(in.Branch)
		changed = true
	}
	if th.ModelID == "" && strings.TrimSpace(in.ModelID) != "" {
		th.ModelID = strings.TrimSpace(in.ModelID)
		if th.Model == "" {
			th.Model = strings.TrimSpace(in.ModelLabel)
			if th.Model == "" {
				th.Model = th.ModelID
			}
		}
		changed = true
	}
	if th.Effort == "" && strings.TrimSpace(in.Effort) != "" {
		th.Effort = strings.TrimSpace(in.Effort)
		changed = true
	}
	if th.ServiceTier == "" && strings.TrimSpace(in.ServiceTier) != "" {
		th.ServiceTier = strings.TrimSpace(in.ServiceTier)
		changed = true
	}
	if th.CustomTitle == "" && strings.TrimSpace(in.Title) != "" && th.Title != strings.TrimSpace(in.Title) {
		th.Title = strings.TrimSpace(in.Title)
		changed = true
	}
	extUpdated := strings.TrimSpace(in.ExternalUpdatedAt)
	localUntouched := len(th.Messages) == 0 || len(th.Messages) <= th.ExternalMsgCount
	if localUntouched && len(in.Messages) > 0 {
		hasNewer := len(in.Messages) > len(th.Messages) ||
			(extUpdated != "" && extUpdated != th.ExternalUpdatedAt && len(in.Messages) >= len(th.Messages))
		if hasNewer {
			oldByID := make(map[string]core.Message, len(th.Messages))
			for _, m := range th.Messages {
				if m.ID != "" {
					oldByID[m.ID] = m
				}
			}
			th.Messages = core.MessagesFromExternalInput(in.Messages)
			for _, m := range th.Messages {
				if old, ok := oldByID[m.ID]; ok && core.MessagesEqual(old, m) {
					continue
				}
				w.bumpMessageRevisionLocked(threadID, m.ID)
			}
			th.ExternalMsgCount = len(th.Messages)
			th.ExternalUpdatedAt = extUpdated
			if len(th.Messages) > 0 {
				th.Snippet = core.CleanSnippet(th.Messages)
			}
			changed = true
		}
	}
	if changed {
		th.UpdatedAt = time.Now().UTC()
		w.threads[threadID] = th
		w.bumpThreadRevision(threadID)
	}
	return core.ExternalThreadSyncResult{Thread: cloneCoreThreadView(th), Updated: changed}, nil
}

func (w *demoWorkspaceAdapter) ImportLocalSession(ctx context.Context, in core.LocalSessionImportInput) (core.Thread, error) {
	if err := ctx.Err(); err != nil {
		return core.Thread{}, err
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" {
		return core.Thread{}, errors.New("session id is required")
	}
	if strings.TrimSpace(in.Provider) == "" {
		return core.Thread{}, errors.New("provider is required")
	}
	provider := core.NormalizeProvider(in.Provider)
	msgs := core.MessagesFromSessionTurns(in.Turns)
	if len(msgs) == 0 {
		return core.Thread{}, errors.New("session transcript is empty")
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = "th-" + rand.Text()
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		for _, m := range msgs {
			if m.Role == "user" && strings.TrimSpace(m.Text) != "" {
				title = strings.TrimSpace(m.Text)
				if rs := []rune(title); len(rs) > 44 {
					title = string(rs[:44]) + "…"
				}
				break
			}
		}
	}
	if title == "" {
		title = "Session"
	}
	modelLabel := strings.TrimSpace(in.ModelLabel)
	if modelLabel == "" {
		modelLabel = strings.TrimSpace(in.ModelID)
	}
	if modelLabel == "" {
		modelLabel = string(provider)
	}
	permissionMode := agent.DefaultPermissionMode(provider)
	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		permissionMode = agent.NormalizePermissionMode(provider, core.ParsePermissionMode(raw))
	}
	updatedAt := in.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	var importedDir *string
	if dir := strings.TrimSpace(in.ImportedDir); dir != "" {
		importedDir = &dir
	}
	th := core.Thread{
		ID:             id,
		Title:          title,
		Workspace:      "quick",
		Provider:       string(provider),
		Model:          modelLabel,
		ModelID:        strings.TrimSpace(in.ModelID),
		Effort:         strings.TrimSpace(in.Effort),
		SessionID:      sessionID,
		ImportedDir:    importedDir,
		PermissionMode: permissionMode,
		Status:         "ready",
		UpdatedAt:      updatedAt,
		Messages:       msgs,
		Snippet:        core.CleanSnippet(msgs),
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.threads[id]; exists {
		return core.Thread{}, errors.New("thread already exists")
	}
	for _, existing := range w.threads {
		if core.NormalizeProvider(existing.Provider) == provider && strings.TrimSpace(existing.SessionID) == sessionID {
			return core.Thread{}, core.ErrSessionAlreadyImported
		}
	}
	w.threadOrder = append([]string{th.ID}, w.threadOrder...)
	w.threads[th.ID] = cloneCoreThreadView(th)
	w.bumpThreadRevision(th.ID)
	for _, m := range th.Messages {
		w.bumpMessageRevisionLocked(th.ID, m.ID)
	}
	w.indexRevision.Add(1)
	return cloneCoreThreadView(th), nil
}
