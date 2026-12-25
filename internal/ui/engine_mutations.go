package coveui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"
)

func (a *App) muteEngineEcho(fn func()) {
	if a == nil {
		fn()
		return
	}
	prev := a.suppressEngineEcho.Swap(true)
	defer a.suppressEngineEcho.Store(prev)
	fn()
}

// withEngineThreadEchoMuted runs a semantic thread mutation while the caller
// applies its returned canonical values locally, avoiding a duplicate
// invalidation render.
func (a *App) withEngineThreadEchoMuted(fn func() (core.Thread, error)) (core.Thread, error) {
	var value core.Thread
	var err error
	a.muteEngineEcho(func() { value, err = fn() })
	return value, err
}

func engineRepoRecord(r Repo) core.Repo {
	return core.Repo{
		ID:             r.ID,
		Name:           r.Name,
		Path:           r.Path,
		BaseBranch:     r.BaseBranch,
		CurrentBranch:  r.CurrentBranch,
		DetachedHead:   r.DetachedHead,
		Branches:       slices.Clone(r.Branches),
		NonGit:         r.NonGit,
		SubRepos:       slices.Clone(r.SubRepos),
		RemoteHost:     r.RemoteHost,
		RemoteSlug:     r.RemoteSlug,
		AvatarPath:     r.AvatarPath,
		Pinned:         r.Pinned,
		ExternalSource: r.ExternalSource,
		ExternalID:     r.ExternalID,
	}
}

func engineThreadRecord(a *App, th *Thread) core.Thread {
	repoName := ""
	if a != nil {
		if r := a.repoByID(th.RepoID); r != nil && !r.IsDemo {
			repoName = r.Name
		}
	}
	status := "ready"
	switch th.Status {
	case StatusRunning:
		status = "running"
	case StatusWaiting:
		status = "waiting"
	}
	prNumber, prURL := "", ""
	if a != nil {
		if pr := a.currentPR(th); pr != nil {
			prNumber, prURL = pr.Number, pr.URL
		}
	}
	tuiStartedAt := ""
	if !th.tuiStartedAt.IsZero() && (th.tuiUsed || th.AgentTerm != nil || th.cancelTUIStart != nil) {
		tuiStartedAt = th.tuiStartedAt.UTC().Format(time.RFC3339Nano)
	}
	var permissions []core.PermissionOption
	if a != nil {
		if catalog := a.modeCatalog(th.Provider, a.effectiveWorkDir(th)); catalog != nil && len(catalog.modes) > 0 {
			permissions = core.ConvertPermissions(agent.WorkspacePermissions(agent.Provider(th.Provider), catalog.modes), a.t)
		}
	}
	return core.Thread{
		ID:                th.ID,
		RepoID:            th.RepoID,
		RepoName:          repoName,
		Title:             th.Title,
		CustomTitle:       th.CustomTitle,
		Branch:            th.Branch,
		BaseBranch:        th.BaseBranch,
		WorktreePath:      th.WorktreePath,
		Workspace:         string(th.Workspace),
		Provider:          string(th.Provider),
		Model:             th.ModelLabel,
		ModelID:           th.ModelID,
		Effort:            th.Effort,
		ServiceTier:       th.ServiceTier,
		ServiceTiers:      slices.Clone(th.ServiceTiers),
		CurrentTier:       th.CurrentTier,
		PermissionMode:    th.Mode,
		SessionID:         th.SessionID,
		TUIStartedAt:      tuiStartedAt,
		ForkPending:       th.ForkPending,
		ContextWindowID:   th.ContextWindowID,
		ContextOptions:    th.ContextOptions,
		ContextUsed:       th.ContextUsed,
		ContextWindow:     th.ContextWindow,
		Goal:              (*config.SavedGoal)(th.goal),
		AvailableCommands: slices.Clone(th.AvailableCommands),
		CacheGeneration:   th.cacheGeneration,
		ImportedDir:       th.ImportedDir,
		HandoffSource:     th.HandoffSource,
		HandoffGoal:       th.HandoffGoal,
		Unread:            th.Unread,
		Pinned:            th.Pinned,
		Status:            status,
		UpdatedAt:         th.updatedAt,
		PRNumber:          prNumber,
		PRURL:             prURL,
		ReviewNotes:       slices.Clone(th.ReviewNotes),
		Tasks:             slices.Clone(th.tasks),
		ExternalSource:    th.ExternalSource,
		ExternalID:        th.ExternalID,
		ExternalUpdatedAt: th.ExternalUpdatedAt,
		ExternalMsgCount:  th.ExternalMsgCount,
		Messages:          engineMessagesFromView(th),
		QueuedMessages:    engineQueueMessagesFromView(th),
		Permissions:       permissions,
	}
}

func engineMessagesFromView(th *Thread) []core.Message {
	if th == nil {
		return nil
	}
	out := make([]core.Message, 0, len(th.Messages))
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		message := engineMessageFromView(m)
		last := m == th.Messages[len(th.Messages)-1]
		if last || th.background != nil {
			for _, card := range th.pendingQuestionCards(m) {
				if card.ReplyAsMessage {
					message.AddAsyncQuestion(questionCardID(m, card), card.Questions, card.SourceText, card.SourceEnd)
				} else {
					message.Questions = append(message.Questions, core.NewQuestionnaire(questionCardID(m, card), card.Questions, card.Responder))
				}
			}
		}
		if last {
			if prompt, _ := pendingTextQuestion(m, th); prompt != nil {
				message.PresentTextQuestion(*prompt)
			}
		}
		out = append(out, message)
	}
	return out
}

func engineQueueMessagesFromView(th *Thread) []core.Message {
	if th == nil {
		return nil
	}
	out := make([]core.Message, 0, len(th.Queue))
	for _, q := range th.Queue {
		cm := engineMessageFromView(&Message{
			ID:          q.ID,
			IsUser:      true,
			Text:        formatPromptDisplay(q.Text, q.QuotedRefs),
			Attachments: q.Attachments,
		})
		cm.Text = strings.TrimSpace(q.Text)
		cm.QuotedFiles = slices.Clone(q.QuotedRefs)
		cm.PermissionMode = q.PermissionMode
		cm.StagedAttachments = savedAttachmentsFromView(q.Attachments)
		out = append(out, cm)
	}
	return out
}

func savedAttachmentsFromView(atts []Attachment) []core.StagedAttachment {
	if len(atts) == 0 {
		return nil
	}
	out := make([]core.StagedAttachment, 0, len(atts))
	for _, att := range atts {
		out = append(out, config.SavedAttachment{
			ID:      att.ID,
			Name:    att.Name,
			Path:    att.Path,
			Size:    att.Size,
			IsImage: att.IsImage,
			IsDir:   att.IsDir,
		})
	}
	return out
}

func engineMessageFromView(m *Message) core.Message {
	role := "assistant"
	if m.IsUser {
		role = "user"
	}
	cm := core.Message{
		ID:             m.ID,
		Role:           role,
		Text:           m.Text,
		IsStreaming:    m.ThinkingLive,
		AutoHandoff:    m.autoHandoff,
		Outcome:        string(m.outcome),
		WorkDuration:   m.WorkDuration,
		HandoffFrom:    string(m.HandoffFrom),
		HandoffTo:      string(m.HandoffTo),
		SavedQuestions: append([]byte(nil), m.savedQuestions()...),
	}
	if m.backgroundRun != nil {
		run := *m.backgroundRun
		cm.BackgroundRun = &run
	}
	for _, card := range m.Approvals {
		if card == nil {
			continue
		}
		var decision string
		switch card.State {
		case ApprovalApproved:
			decision = "approved"
		case ApprovalDenied:
			decision = "denied"
		case ApprovalCancelled:
			decision = "cancelled"
		default:
			continue
		}
		cm.Approvals = append(cm.Approvals, config.SavedApproval{
			ToolID: card.ToolID, Headline: card.Headline, Decision: decision,
		})
	}
	if m.InlineDiff != nil {
		for _, f := range m.InlineDiff.Files {
			if f != nil {
				cm.ChangedFiles = append(cm.ChangedFiles, core.DiffFile{
					ID: f.Path, Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind,
					Added: f.Added, Deleted: f.Deleted,
				})
			}
		}
	}
	if len(m.Attachments) != 0 {
		var names []string
		for _, attachment := range m.Attachments {
			names = append(names, attachment.Name)
			if attachment.Path != "" {
				if attachment.IsImage {
					cm.ImageFiles = append(cm.ImageFiles, attachment.Path)
				} else {
					cm.AttachmentFiles = append(cm.AttachmentFiles, attachment.Path)
				}
			}
		}
		cm.AttachedSummary = strings.Join(names, " · ")
	}
	if m.Reasoning != nil {
		cm.ReasoningDuration = m.Reasoning.Duration
		cm.ReasoningSteps = append([]string(nil), m.Reasoning.Steps...)
	}
	if m.Usage != nil {
		cm.Usage = (*config.SavedUsage)(m.Usage)
	}
	if m.CreatedPR != nil {
		cm.CreatedPR = &config.SavedPRBadge{
			Repo: m.CreatedPR.Repo, Number: m.CreatedPR.Number, Title: m.CreatedPR.Title, URL: m.CreatedPR.URL,
		}
	}
	if len(m.Suggestions) > 0 {
		cm.Suggestions = slices.Clone(m.Suggestions)
	}
	if len(m.CI) > 0 {
		cm.CI = slices.Clone(m.CI)
	}
	for i, ps := range m.PlanSteps {
		cm.PlanSteps = append(cm.PlanSteps, core.PlanStep{
			ID:     fmt.Sprintf("%s-p%d", m.ID, i+1),
			Title:  ps.Title,
			Status: ps.Status,
		})
	}
	if m.Tools != nil {
		for _, it := range m.Tools.Items {
			if it == nil {
				continue
			}
			cm.Tools = append(cm.Tools, engineToolFromView(it))
			cm.ImageFiles = append(cm.ImageFiles, it.Images...)
		}
		activities := make([]core.ToolCall, 0, len(m.Tools.Items))
		for _, item := range m.Tools.Items {
			if item == nil {
				continue
			}
			activities = append(activities, engineToolFromView(item))
		}
		cm.SetTimelineActivities(activities, m.timelineRecorded)
	}
	return cm
}

func engineToolFromView(item *ToolCallItem) core.ToolCall {
	return core.ToolCall{
		ID: item.ID, Kind: item.Kind,
		Target: item.Target, Summary: item.Summary, Approval: item.Approval,
		Label:        cmp.Or(strings.TrimSpace(item.Label), strings.TrimSpace(item.Target), strings.TrimSpace(item.Summary), item.Kind),
		HookName:     hookName(item),
		Command:      item.command,
		DurationText: item.Meta, IsRunning: item.Running, Failed: item.Failed,
		Output: item.Detail, Images: slices.Clone(item.Images), ExitCode: item.ExitCode,
		TextOffset: item.textOffset, Action: item.Action,
		ParentID: item.ParentID,
	}
}

// adoptDesktopThreadsIntoEngine carries pre-existing desktop-owned thread views
// into a newly created Engine once. Repositories are never copied from desktop
// state: persisted repositories are restored exclusively through Engine
// hydration.
func (a *App) adoptDesktopThreadsIntoEngine(eng *core.Engine) {
	if a == nil || eng == nil {
		return
	}
	a.seedEngineHostSettings(eng)
	ws := a.workspaceAdapter()
	for _, th := range a.threads() {
		if th == nil || th.IsDemo {
			continue
		}
		if ws.engineOwnsThread(th.ID) {
			continue
		}
		_, _ = ws.adoptRealThread(context.Background(), engineThreadRecord(a, th))
	}
}

// ensureEngineThread returns the Engine that owns t, registering a
// desktop-created/imported thread on first use without overwriting live Engine
// state for threads it already owns.
func (a *App) ensureEngineThread(t *Thread) (*core.Engine, error) {
	if a == nil || t == nil || t.IsDemo {
		return nil, errors.New("thread is not eligible for Engine state")
	}
	eng := a.ensureEngine()
	if eng == nil {
		return nil, errors.New(i18n.T(a.currentLocaleTag(), "error.workspaceEngineUnavailable"))
	}
	a.configureEnginePersistence(eng)
	ws := a.workspaceAdapter()
	if ws.engineOwnsThread(t.ID) {
		return eng, nil
	}
	if _, err := ws.adoptRealThread(context.Background(), engineThreadRecord(a, t)); err != nil {
		return nil, err
	}
	return eng, nil
}

// prepareEngineThreadForTurn ensures the Engine owns t and carries its current
// desktop-editable metadata before the Engine decorates the outgoing request.
func (a *App) prepareEngineThreadForTurn(t *Thread) *core.Engine {
	return a.prepareEngineThreadForTurnWithStatus(t, false)
}

func (a *App) prepareEngineThreadForTurnWithStatus(t *Thread, includeStatus bool) *core.Engine {
	eng, err := a.ensureEngineThread(t)
	if err != nil || eng == nil {
		return nil
	}
	ws := a.workspaceMutator()
	cur, err := a.workspaceReader().ThreadByID(t.ID)
	if err != nil {
		return nil
	}
	patch := core.ThreadPatch{}
	dirty := false
	if cur.Branch != t.Branch {
		v := t.Branch
		patch.Branch = &v
		dirty = true
	}
	if cur.BaseBranch != t.BaseBranch {
		v := t.BaseBranch
		patch.BaseBranch = &v
		dirty = true
	}
	if cur.WorktreePath != t.WorktreePath {
		v := t.WorktreePath
		patch.WorktreePath = &v
		dirty = true
	}
	if cur.Provider != string(t.Provider) {
		v := string(t.Provider)
		patch.Provider = &v
		dirty = true
	}
	if cur.SessionID != t.SessionID {
		v := t.SessionID
		patch.SessionID = &v
		dirty = true
	}
	if cur.ForkPending != t.ForkPending {
		v := t.ForkPending
		patch.ForkPending = &v
		dirty = true
	}
	if cur.ContextWindowID != t.ContextWindowID {
		v := t.ContextWindowID
		patch.ContextWindowID = &v
		dirty = true
	}
	if cur.ContextUsed != t.ContextUsed {
		v := t.ContextUsed
		patch.ContextUsed = &v
		dirty = true
	}
	if cur.ContextWindow != t.ContextWindow {
		v := t.ContextWindow
		patch.ContextWindow = &v
		dirty = true
	}
	if cur.CacheGeneration != t.cacheGeneration {
		ws.SetThreadCacheGeneration(t.ID, t.cacheGeneration)
	}
	curGoal := (*agent.Goal)(cur.Goal)
	if (curGoal == nil) != (t.goal == nil) || curGoal != nil && t.goal != nil && *curGoal != *t.goal {
		if t.goal != nil {
			g := *t.goal
			patch.Goal = (*config.SavedGoal)(&g)
		} else {
			patch.ClearGoal = true
		}
		dirty = true
	}
	if !slices.Equal(cur.AvailableCommands, t.AvailableCommands) && t.AvailableCommands != nil {
		// AvailableCommands are Engine-owned capabilities; only the registration
		// snapshot copies them. Desktop commands edits flow through the Engine.
	}
	if cur.Title != t.Title && t.CustomTitle == "" {
		v := t.Title
		patch.Title = &v
		dirty = true
	}
	if cur.ImportedDir == nil && t.ImportedDir != nil {
		v := *t.ImportedDir
		patch.ImportedDir = &v
		dirty = true
	}
	if cur.HandoffSource != t.HandoffSource {
		v := t.HandoffSource
		patch.HandoffSource = &v
		dirty = true
	}
	if cur.HandoffGoal != t.HandoffGoal {
		v := t.HandoffGoal
		patch.HandoffGoal = &v
		dirty = true
	}
	if !slices.Equal(cur.ServiceTiers, t.ServiceTiers) {
		v := slices.Clone(t.ServiceTiers)
		patch.ServiceTiers = &v
		dirty = true
	}
	if cur.CurrentTier != t.CurrentTier {
		v := t.CurrentTier
		patch.CurrentTier = &v
		dirty = true
	}
	if includeStatus {
		status := "ready"
		switch t.Status {
		case StatusRunning:
			status = "running"
		case StatusWaiting:
			status = "waiting"
		}
		if cur.Status != status {
			patch.Status = &status
			dirty = true
		}
	} else if cur.Status == "running" && !threadHasLiveMessage(t) && !ws.HasActiveRun(t.ID) {
		// A desktop-created thread defaults to StatusRunning(0) before any turn
		// starts; the Engine must not treat it as an already-active queue owner.
		ready := "ready"
		patch.Status = &ready
		dirty = true
	}
	if dirty {
		a.muteEngineEcho(func() {
			_, _ = ws.PatchThread(t.ID, patch)
		})
	}
	// Model/mode/tier fields go through UpdateThread so serviceTier clearing and
	// normalization stay canonical.
	upd := core.UpdateThreadInput{}
	updDirty := false
	if cur.ModelID != t.ModelID || cur.Effort != t.Effort || cur.Model != t.ModelLabel {
		upd.ModelID = t.ModelID
		upd.ModelLabel = t.ModelLabel
		upd.Effort = t.Effort
		updDirty = true
	}
	if cur.ServiceTier != t.ServiceTier {
		v := t.ServiceTier
		upd.ServiceTier = &v
		updDirty = true
	}
	if cur.PermissionMode != t.Mode {
		v := string(t.Mode)
		upd.PermissionMode = &v
		updDirty = true
	}
	if cur.CustomTitle != t.CustomTitle {
		v := t.CustomTitle
		upd.CustomTitle = &v
		updDirty = true
	}
	if cur.Unread != t.Unread {
		v := t.Unread
		upd.Unread = &v
		updDirty = true
	}
	if cur.Pinned != t.Pinned {
		v := t.Pinned
		upd.Pinned = &v
		updDirty = true
	}
	if updDirty {
		a.muteEngineEcho(func() {
			_, _ = ws.UpdateThread(context.Background(), t.ID, upd)
		})
	}
	return eng
}

// reportMutationFailure shows feedback for a rejected semantic mutation and
// restores the transient thread view from the last committed canonical value.
func (a *App) reportMutationFailure(th *Thread, err error) {
	if a == nil || err == nil {
		return
	}
	if th != nil && th.ID != "" {
		a.reloadThreadFromEngine(th.ID)
	}
	a.toast(i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": err.Error()}))
	a.markChat()
	a.markSidebar()
}

// persistEngineThreadTranscript writes a host-mutated transcript (TUI capture,
// message edit, background-run client mode) through the Engine single writer.
func (a *App) persistEngineThreadTranscript(t *Thread) bool {
	if t == nil || t.IsDemo {
		return false
	}
	if _, err := a.ensureEngineThread(t); err != nil {
		a.reportMutationFailure(t, err)
		return false
	}
	var err error
	a.muteEngineEcho(func() { err = a.workspaceMutator().ReplaceThreadTranscript(t.ID, engineMessagesFromView(t)) })
	if err != nil {
		a.reportMutationFailure(t, err)
		return false
	}
	return true
}

func (a *App) persistEngineThreadQueue(t *Thread) bool {
	if t == nil || t.IsDemo {
		return false
	}
	if _, err := a.ensureEngineThread(t); err != nil {
		a.reportMutationFailure(t, err)
		return false
	}
	var err error
	a.muteEngineEcho(func() {
		err = a.workspaceMutator().ReplaceThreadQueue(t.ID, engineQueueMessagesFromView(t))
	})
	if err != nil {
		a.reportMutationFailure(t, err)
		return false
	}
	return true
}

func (a *App) registerEngineThread(t *Thread) *core.Engine {
	eng, _ := a.ensureEngineThread(t)
	return eng
}

// persistBackgroundThreadState writes background-run client state through the
// Engine single writer. Background client mode keeps its own execution path but
// Engine remains the canonical persisted thread store.
func (a *App) persistBackgroundThreadState(th *Thread) {
	if a == nil || th == nil || th.IsDemo {
		return
	}
	eng := a.prepareEngineThreadForTurnWithStatus(th, true)
	if eng == nil {
		return
	}
	ws := a.workspaceMutator()
	tui := ""
	if !th.tuiStartedAt.IsZero() {
		tui = th.tuiStartedAt.UTC().Format(time.RFC3339Nano)
	}
	a.muteEngineEcho(func() {
		_, _ = ws.PatchThread(th.ID, core.ThreadPatch{TUIStartedAt: &tui})
		_ = ws.ReplaceThreadTranscript(th.ID, engineMessagesFromView(th))
		_ = ws.ReplaceThreadQueue(th.ID, engineQueueMessagesFromView(th))
	})
}

// persistEngineTUIState records desktop TUI transcript capture and session
// recovery metadata through the Engine single writer.
func (a *App) persistEngineTUIState(th *Thread) {
	if a == nil || th == nil || th.IsDemo {
		return
	}
	eng := a.prepareEngineThreadForTurn(th)
	if eng == nil {
		return
	}
	ws := a.workspaceMutator()
	tui := ""
	if !th.tuiStartedAt.IsZero() && (th.tuiUsed || th.AgentTerm != nil || th.cancelTUIStart != nil) {
		tui = th.tuiStartedAt.UTC().Format(time.RFC3339Nano)
	}
	session, title := th.SessionID, th.Title
	a.muteEngineEcho(func() {
		_, _ = ws.PatchThread(th.ID, core.ThreadPatch{TUIStartedAt: &tui, SessionID: &session, Title: &title})
		_ = ws.ReplaceThreadTranscript(th.ID, engineMessagesFromView(th))
	})
	ws.TouchThread(th.ID)
}

func (a *App) persistEngineThreadPatch(t *Thread, patch core.ThreadPatch) bool {
	if t == nil || t.IsDemo {
		return false
	}
	if _, err := a.ensureEngineThread(t); err != nil {
		return false
	}
	var patchErr error
	a.muteEngineEcho(func() { _, patchErr = a.workspaceMutator().PatchThread(t.ID, patch) })
	return patchErr == nil
}

func (a *App) persistEngineThreadUpdate(t *Thread, in core.UpdateThreadInput) (core.Thread, bool) {
	if t == nil || t.IsDemo {
		return core.Thread{}, false
	}
	if _, err := a.ensureEngineThread(t); err != nil {
		return core.Thread{}, false
	}
	var updated core.Thread
	var updateErr error
	a.muteEngineEcho(func() { updated, updateErr = a.workspaceMutator().UpdateThread(context.Background(), t.ID, in) })
	if updateErr != nil {
		return core.Thread{}, false
	}
	return updated, true
}

// engineSidecarsFromMessage returns the persisted presentation metadata the
// desktop hooks/sidecars attach to a transcript message.
func engineSidecarPatch(m *Message) core.MessagePatch {
	if m == nil {
		return core.MessagePatch{}
	}
	patch := core.MessagePatch{}
	if m.InlineDiff != nil {
		changed := make([]core.DiffFile, 0, len(m.InlineDiff.Files))
		for _, f := range m.InlineDiff.Files {
			if f == nil {
				continue
			}
			changed = append(changed, core.DiffFile{
				ID: f.Path, Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind,
				Added: f.Added, Deleted: f.Deleted,
			})
		}
		patch.ChangedFiles = &changed
	}
	if len(m.CI) > 0 || m.CreatedPR != nil {
		ci := slices.Clone(m.CI)
		patch.CI = &ci
		if m.CreatedPR != nil {
			patch.CreatedPR = &config.SavedPRBadge{
				Repo: m.CreatedPR.Repo, Number: m.CreatedPR.Number, Title: m.CreatedPR.Title, URL: m.CreatedPR.URL,
			}
		}
	}
	if rawQuestions := m.savedQuestions(); len(rawQuestions) > 0 {
		questions := append([]byte(nil), rawQuestions...)
		patch.SavedQuestions = &questions
	}
	var approvals []config.SavedApproval
	for _, card := range m.Approvals {
		if card == nil {
			continue
		}
		var decision string
		switch card.State {
		case ApprovalApproved:
			decision = "approved"
		case ApprovalDenied:
			decision = "denied"
		case ApprovalCancelled:
			decision = "cancelled"
		default:
			continue
		}
		approvals = append(approvals, config.SavedApproval{ToolID: card.ToolID, Headline: card.Headline, Decision: decision})
	}
	if len(approvals) > 0 {
		patch.Approvals = &approvals
	}
	return patch
}

func (a *App) persistEngineMessageSidecars(t *Thread, msg *Message) {
	if t == nil || t.IsDemo || msg == nil || msg.ID == "" {
		return
	}
	if _, err := a.ensureEngineThread(t); err != nil {
		return
	}
	patch := engineSidecarPatch(msg)
	if patch.ChangedFiles == nil && patch.CI == nil && patch.CreatedPR == nil && patch.SavedQuestions == nil && patch.Approvals == nil {
		return
	}
	a.muteEngineEcho(func() {
		_ = a.workspaceMutator().PatchMessagePresentation(t.ID, msg.ID, patch)
	})
}

func filepathBaseAny(paths ...string) string {
	for _, p := range paths {
		if strings.TrimSpace(p) != "" {
			return filepath.Base(p)
		}
	}
	return ""
}
