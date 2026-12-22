package coveui

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
)

func uiThreadStatusFromCore(status string) ThreadStatus {
	switch status {
	case "running":
		return StatusRunning
	case "waiting":
		return StatusWaiting
	default:
		return StatusReady
	}
}

func uiWorkspaceModeFromCore(mode string) WorkspaceMode {
	switch WorkspaceMode(mode) {
	case WorkspaceMainRepo:
		return WorkspaceMainRepo
	case WorkspaceQuick:
		return WorkspaceQuick
	default:
		return WorkspaceWorktree
	}
}

// projectCoreThread updates dst (or allocates a new UI Thread) from src while
// preserving ephemeral desktop UI sidecars (signals, terminals, diff editor
// buffers, markdown caches, and collapsible expand/collapse flags).
func projectCoreThread(dst *Thread, src core.Thread) *Thread {
	if dst == nil {
		dst = &Thread{ID: src.ID}
	}
	dst.ID = src.ID
	dst.RepoID = src.RepoID
	// core.Thread snapshots use the custom title as their display Title. Preserve
	// the UI's underlying generated/session title when a custom override is set.
	if src.CustomTitle == "" || dst.Title == "" {
		dst.Title = src.Title
	}
	dst.CustomTitle = src.CustomTitle
	dst.Branch = src.Branch
	dst.BaseBranch = src.BaseBranch
	dst.WorktreePath = src.WorktreePath
	dst.Workspace = uiWorkspaceModeFromCore(src.Workspace)
	dst.Provider = Provider(src.Provider)
	dst.ModelLabel = src.Model
	dst.ModelID = src.ModelID
	dst.Effort = src.Effort
	dst.ServiceTier = src.ServiceTier
	dst.ServiceTiers = slices.Clone(src.ServiceTiers)
	dst.CurrentTier = src.CurrentTier
	dst.ContextWindowID = src.ContextWindowID
	if src.ContextOptions != nil {
		dst.ContextOptions = src.ContextOptions
	}
	dst.ContextUsed = src.ContextUsed
	dst.ContextWindow = src.ContextWindow
	dst.SessionID = src.SessionID
	dst.ForkPending = src.ForkPending
	dst.Mode = src.PermissionMode
	if src.AvailableCommands != nil {
		dst.AvailableCommands = slices.Clone(src.AvailableCommands)
	}
	dst.Unread = src.Unread
	dst.Pinned = src.Pinned
	dst.Status = uiThreadStatusFromCore(src.Status)
	dst.ReviewNotes = slices.Clone(src.ReviewNotes)
	dst.HandoffSource = src.HandoffSource
	dst.HandoffGoal = src.HandoffGoal
	dst.ImportedDir = src.ImportedDir
	dst.cacheGeneration = src.CacheGeneration
	dst.ExternalSource = src.ExternalSource
	dst.ExternalID = src.ExternalID
	dst.ExternalUpdatedAt = src.ExternalUpdatedAt
	dst.ExternalMsgCount = src.ExternalMsgCount
	if src.Goal != nil {
		g := agent.Goal(*src.Goal)
		dst.goal = &g
	} else {
		dst.goal = nil
	}
	if src.Tasks != nil {
		dst.tasks = slices.Clone(src.Tasks)
	} else {
		dst.tasks = nil
	}
	if !src.UpdatedAt.IsZero() {
		dst.updatedAt = src.UpdatedAt
	}

	if src.Messages != nil {
		prevByID := make(map[string]*Message, len(dst.Messages))
		for _, m := range dst.Messages {
			if m != nil && m.ID != "" {
				prevByID[m.ID] = m
			}
		}
		msgs := make([]*Message, 0, len(src.Messages))
		for _, sm := range src.Messages {
			msgs = append(msgs, projectCoreMessage(prevByID[sm.ID], sm))
		}
		dst.Messages = msgs
	}
	if dst.background == nil {
		var running *Message
		for i := len(dst.Messages) - 1; i >= 0; i-- {
			if m := dst.Messages[i]; m != nil && m.ThinkingLive {
				running = m
				break
			}
		}
		dst.runningMessage = running
	}

	if src.QueuedMessages != nil {
		prevQueue := make(map[string]QueuedMessage, len(dst.Queue))
		for _, q := range dst.Queue {
			if q.ID != "" {
				prevQueue[q.ID] = q
			}
		}
		queue := make([]QueuedMessage, 0, len(src.QueuedMessages))
		for _, q := range src.QueuedMessages {
			if prev, ok := prevQueue[q.ID]; ok {
				if prev.Text == "" {
					prev.Text = q.Text
				}
				if prev.PermissionMode == "" && q.PermissionMode != "" {
					prev.PermissionMode = q.PermissionMode
				}
				if len(prev.Attachments) == 0 && (len(q.AttachmentFiles) > 0 || len(q.ImageFiles) > 0) {
					for _, p := range q.ImageFiles {
						prev.Attachments = append(prev.Attachments, Attachment{Name: filepath.Base(p), Path: p, IsImage: true})
					}
					for _, p := range q.AttachmentFiles {
						prev.Attachments = append(prev.Attachments, Attachment{Name: filepath.Base(p), Path: p, IsImage: false})
					}
				}
				queue = append(queue, prev)
				continue
			}
			qm := QueuedMessage{
				ID:             q.ID,
				Text:           q.Text,
				PermissionMode: q.PermissionMode,
			}
			for _, p := range q.ImageFiles {
				qm.Attachments = append(qm.Attachments, Attachment{Name: filepath.Base(p), Path: p, IsImage: true})
			}
			for _, p := range q.AttachmentFiles {
				qm.Attachments = append(qm.Attachments, Attachment{Name: filepath.Base(p), Path: p, IsImage: false})
			}
			queue = append(queue, qm)
		}
		dst.Queue = queue
	}

	setIfDiff(dst.statusSig, dst.Status)
	return dst
}

// projectCoreApprovalRequested ensures an inline ApprovalCard exists for a
// pending core.Approval emitted by Engine.
func projectCoreApprovalRequested(th *Thread, ap core.Approval) {
	if th == nil || ap.ID == "" {
		return
	}
	if len(th.Messages) == 0 {
		return
	}
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		for _, card := range m.Approvals {
			if card != nil && (card.ID == ap.ID || (ap.HookApprovalID != "" && card.HookApprovalID == ap.HookApprovalID)) {
				return
			}
		}
	}
	last := th.Messages[len(th.Messages)-1]
	if last == nil {
		return
	}
	var params []ApprovalParam
	if ap.Command != "" {
		params = append(params, ApprovalParam{Key: "command", Value: ap.Command})
	}
	last.Approvals = append(last.Approvals, &ApprovalCard{
		ID:             ap.ID,
		HookApprovalID: ap.HookApprovalID,
		Headline:       ap.Command,
		Params:         params,
		State:          ApprovalPending,
	})
	th.Status = StatusWaiting
	setIfDiff(th.statusSig, th.Status)
	th.refreshRequestStatus()
}

// syncReposFromEngine updates non-demo repos in App.Repos from core.Engine
// while keeping all demo fixtures intact.
func (a *App) syncReposFromEngine(repos []core.Repo) {
	if a == nil {
		return
	}
	prevByID := make(map[string]Repo, len(a.Repos))
	var demos []Repo
	for _, r := range a.Repos {
		if r.IsDemo {
			demos = append(demos, r)
			continue
		}
		prevByID[r.ID] = r
	}
	next := make([]Repo, 0, len(repos)+len(demos))
	for _, cr := range repos {
		ui := prevByID[cr.ID]
		ui.ID = cr.ID
		ui.Name = cr.Name
		ui.Path = cr.Path
		ui.BaseBranch = cr.BaseBranch
		ui.CurrentBranch = cr.CurrentBranch
		ui.DetachedHead = cr.DetachedHead
		ui.Branches = slices.Clone(cr.Branches)
		ui.NonGit = cr.NonGit
		ui.SubRepos = slices.Clone(cr.SubRepos)
		ui.RemoteHost = cr.RemoteHost
		ui.RemoteSlug = cr.RemoteSlug
		ui.AvatarPath = cr.AvatarPath
		ui.Pinned = cr.Pinned
		ui.ExternalSource = cr.ExternalSource
		ui.ExternalID = cr.ExternalID
		ui.IsDemo = false
		next = append(next, ui)
	}
	next = append(next, demos...)
	a.Repos = next
}

// removeThreadsFromEngine removes deleted real thread IDs from App.Threads and
// closes any open tabs referencing them.
func (a *App) removeThreadsFromEngine(ids []string) {
	if a == nil || len(ids) == 0 {
		return
	}
	drop := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			drop[id] = true
		}
	}
	a.Threads = slices.DeleteFunc(a.Threads, func(th *Thread) bool {
		return th != nil && !th.IsDemo && drop[th.ID]
	})
	for _, id := range ids {
		if a.ActiveThreadID == id {
			a.ActiveThreadID = ""
		}
	}
}

func convertDesktopMessagesWithQuestions(th *Thread) []core.Message {
	out := make([]core.Message, 0, len(th.Messages))
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		message := convertDesktopMessage(m)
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

func (a *App) convertDesktopThread(th *Thread, repoNameByID map[string]string, includeDetail bool) core.Thread {
	repoName := repoNameByID[th.RepoID]
	if repoName == "" {
		if r := a.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}
	}
	if repoName == "" && th.WorktreePath != "" {
		repoName = filepath.Base(expandHome(th.WorktreePath))
	}
	if repoName == "" {
		repoName = "快速对话"
	}

	status := "ready"
	switch th.Status {
	case StatusRunning:
		status = "running"
	case StatusWaiting:
		status = "waiting"
	}

	added, deleted := 0, 0
	for _, f := range th.Files {
		if f != nil {
			added += f.Added
			deleted += f.Deleted
		}
	}

	prNumber, prURL := "", ""
	if pr := a.currentPR(th); pr != nil {
		prNumber, prURL = pr.Number, pr.URL
	}
	snippet := ""
	for i := len(th.Messages) - 1; i >= 0; i-- {
		m := th.Messages[i]
		if m == nil {
			continue
		}
		if snippet == "" && strings.TrimSpace(m.Text) != "" {
			snippet = collapseRemoteSnippet(m.Text)
		}
	}
	if snippet == "" {
		if status == "running" {
			snippet = "Agent 正在运行中…"
		} else if status == "waiting" {
			snippet = "等待批准执行命令…"
		} else {
			snippet = "已就绪"
		}
	}

	updatedAt := th.StartedAt
	if updatedAt.IsZero() && !th.updatedAt.IsZero() {
		updatedAt = th.updatedAt
	}
	if updatedAt.IsZero() && a.PrefsPath != "" {
		if st, err := os.Stat(filepath.Join(filepath.Dir(a.PrefsPath), "threads", th.ID+".json")); err == nil {
			th.updatedAt = st.ModTime().UTC()
			updatedAt = th.updatedAt
		}
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	model := strings.TrimSpace(th.ModelLabel)
	if model == "" {
		model = strings.TrimSpace(th.ModelID)
	}
	ws := string(th.Workspace)
	if ws == "" {
		ws = "worktree"
	}

	out := core.Thread{
		Unread:            th.Unread,
		ID:                th.ID,
		RepoID:            th.RepoID,
		RepoName:          repoName,
		Title:             th.displayTitle(),
		CustomTitle:       th.CustomTitle,
		Pinned:            th.Pinned,
		Snippet:           snippet,
		Branch:            th.Branch,
		BaseBranch:        th.BaseBranch,
		WorktreePath:      th.WorktreePath,
		Workspace:         ws,
		Provider:          string(th.Provider),
		Model:             model,
		ModelID:           th.ModelID,
		Effort:            th.Effort,
		ServiceTier:       th.ServiceTier,
		PermissionMode:    agent.NormalizePermissionMode(agent.Provider(th.Provider), th.Mode),
		AvailableCommands: slices.Clone(th.AvailableCommands),
		ReviewNotes:       slices.Clone(th.ReviewNotes),
		SessionID:         th.SessionID,
		ForkPending:       th.ForkPending,
		ContextWindowID:   th.ContextWindowID,
		Goal:              (*config.SavedGoal)(th.goal),
		CacheGeneration:   th.cacheGeneration,
		ImportedDir:       th.ImportedDir,
		HandoffSource:     th.HandoffSource,
		HandoffGoal:       th.HandoffGoal,
		Status:            status,
		UpdatedAt:         updatedAt,
		Added:             added,
		Deleted:           deleted,
		PRNumber:          prNumber,
		PRURL:             prURL,
		Tasks:             slices.Clone(th.tasks),
	}

	if catalog := a.modeCatalog(th.Provider, a.effectiveWorkDir(th)); catalog != nil && len(catalog.modes) > 0 {
		out.Permissions = core.ConvertPermissions(agent.WorkspacePermissions(agent.Provider(th.Provider), catalog.modes), a.t)
	}
	out.CanManageQueue = true
	out.QueuedMessages = make([]core.Message, 0, len(th.Queue))
	for _, msg := range th.Queue {
		out.QueuedMessages = append(out.QueuedMessages, remoteQueuedMessage(msg))
	}
	if includeDetail {
		out.Messages = convertDesktopMessagesWithQuestions(th)
		out.Diffs = convertDesktopDiffs(th.Files)
	} else {
		out.Diffs = make([]core.DiffFile, 0, len(th.Files))
		for i, f := range th.Files {
			if f == nil {
				continue
			}
			out.Diffs = append(out.Diffs, core.DiffFile{
				ID:         fmt.Sprintf("df-%d", i+1),
				Name:       f.Name,
				Path:       f.Path,
				ChangeKind: f.ChangeKind,
				Added:      f.Added,
				Deleted:    f.Deleted,
			})
		}
	}
	return out
}

func remoteQueuedMessage(msg QueuedMessage) core.Message {
	return convertDesktopMessage(&Message{ID: msg.ID, IsUser: true, Text: formatPromptDisplay(msg.Text, msg.QuotedRefs), Attachments: msg.Attachments})
}

// syncQueuedMessageForEngine converts a desktop queue item losslessly so
// Engine persistence keeps quoted files, attachments, and permission mode.
func syncQueuedMessageForEngine(msg QueuedMessage) core.Message {
	cm := remoteQueuedMessage(msg)
	cm.Text = strings.TrimSpace(msg.Text)
	cm.QuotedFiles = slices.Clone(msg.QuotedRefs)
	cm.PermissionMode = msg.PermissionMode
	cm.StagedAttachments = savedAttachmentsFromUI(msg.Attachments)
	return cm
}

func convertDesktopMessage(m *Message) core.Message {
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
			if it == nil || it.Kind == "reasoning" {
				continue
			}
			cm.Tools = append(cm.Tools, convertDesktopTool(it))
			cm.ImageFiles = append(cm.ImageFiles, it.Images...)
		}
	}
	if m.Tools != nil {
		activities := make([]core.ToolCall, 0, len(m.Tools.Items))
		for _, item := range m.Tools.Items {
			if item == nil {
				continue
			}
			activities = append(activities, convertDesktopTool(item))
		}
		cm.SetTimelineActivities(activities, m.timelineRecorded)
	}
	return cm
}

func convertDesktopTool(item *ToolCallItem) core.ToolCall {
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

type rawDesktopDiff struct {
	id         string
	name       string
	path       string
	changeKind string
	added      int
	deleted    int
	oldText    string
	newText    string
}

func snapshotRawDesktopDiffs(files []*DiffFile) []rawDesktopDiff {
	out := make([]rawDesktopDiff, 0, len(files))
	for i, f := range files {
		if f == nil {
			continue
		}
		var oldText, newText string
		if f.PanelDiff != nil {
			if f.PanelDiff.Old != nil {
				oldText = f.PanelDiff.Old.String()
			}
			if f.PanelDiff.New != nil {
				newText = f.PanelDiff.New.String()
			}
		}
		out = append(out, rawDesktopDiff{
			id:         fmt.Sprintf("df-%d", i+1),
			name:       f.Name,
			path:       f.Path,
			changeKind: f.ChangeKind,
			added:      f.Added,
			deleted:    f.Deleted,
			oldText:    oldText,
			newText:    newText,
		})
	}
	return out
}

func buildRemoteDiffs(raws []rawDesktopDiff) []core.DiffFile {
	out := make([]core.DiffFile, 0, len(raws))
	for _, r := range raws {
		df := core.BuildDiffFile(r.id, git.FileChange{
			Name:       r.name,
			Path:       r.path,
			ChangeKind: r.changeKind,
			OldContent: r.oldText,
			NewContent: r.newText,
		})
		if df.Added == 0 && df.Deleted == 0 {
			df.Added = r.added
			df.Deleted = r.deleted
		}
		out = append(out, df)
	}
	return out
}

func convertDesktopDiffs(files []*DiffFile) []core.DiffFile {
	return buildRemoteDiffs(snapshotRawDesktopDiffs(files))
}

func collapseRemoteSnippet(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	return truncateRunes(s, 72)
}

// projectCoreApprovalState applies a resolved core.Approval decision onto any
// matching inline ApprovalCard (matched by ID or HookApprovalID).
func projectCoreApprovalState(th *Thread, ap core.Approval) bool {
	if th == nil || ap.Decision == "" {
		return false
	}
	targetState := ApprovalApproved
	outcome := "approved"
	if ap.Decision == "denied" {
		targetState = ApprovalDenied
		outcome = "denied"
	}
	updated := false
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		for _, card := range m.Approvals {
			if card == nil {
				continue
			}
			if card.ID == ap.ID ||
				(ap.HookApprovalID != "" && card.HookApprovalID == ap.HookApprovalID) ||
				(card.HookApprovalID != "" && card.HookApprovalID == ap.ID) {
				if card.State != targetState {
					card.State = targetState
					if tool := approvalTool(m, card); tool != nil {
						tool.Approval = outcome
					}
					updated = true
				}
			}
		}
	}
	if updated {
		th.refreshRequestStatus()
	}
	return updated
}

// projectCoreMessage updates dst (or allocates a new UI Message) from src while
// preserving UI signals, markdown caches, and collapsible open flags.
func projectCoreMessage(dst *Message, src core.Message) *Message {
	if dst == nil {
		dst = &Message{ID: src.ID}
	}
	dst.ID = src.ID
	dst.IsUser = src.Role == "user"
	dst.Text = src.Text
	dst.ThinkingLive = src.IsStreaming
	dst.HandoffFrom = Provider(src.HandoffFrom)
	dst.HandoffTo = Provider(src.HandoffTo)
	dst.autoHandoff = src.AutoHandoff
	dst.outcome = agent.TurnOutcome(src.Outcome)
	dst.WorkDuration = src.WorkDuration
	dst.timelineRecorded = src.TimelineRecorded()
	if src.BackgroundRun != nil {
		run := *src.BackgroundRun
		dst.backgroundRun = &run
	}
	if len(src.Approvals) > 0 && len(dst.Approvals) == 0 {
		for _, saved := range src.Approvals {
			var state ApprovalState
			switch saved.Decision {
			case "approved":
				state = ApprovalApproved
			case "denied":
				state = ApprovalDenied
			case "cancelled":
				state = ApprovalCancelled
			default:
				continue
			}
			dst.Approvals = append(dst.Approvals, &ApprovalCard{
				ToolID: saved.ToolID, Headline: saved.Headline, State: state,
			})
		}
	}

	if len(src.ReasoningSteps) > 0 || src.ReasoningDuration != "" {
		open := dst.Reasoning != nil && dst.Reasoning.Open
		id := "reason-" + src.ID
		if dst.Reasoning != nil && dst.Reasoning.ID != "" {
			id = dst.Reasoning.ID
		}
		dst.Reasoning = &ReasoningBlock{
			ID:       id,
			Duration: src.ReasoningDuration,
			Steps:    slices.Clone(src.ReasoningSteps),
			Open:     open,
		}
	}

	if len(src.PlanSteps) > 0 {
		plan := make([]PlanStep, len(src.PlanSteps))
		for i, ps := range src.PlanSteps {
			plan[i] = PlanStep{Title: ps.Title, Status: ps.Status}
		}
		dst.PlanSteps = plan
	}

	if len(src.Tools) > 0 {
		prevTools := make(map[string]*ToolCallItem)
		groupOpen := false
		groupID := "tools-" + src.ID
		groupLabel := ""
		if dst.Tools != nil {
			groupOpen = dst.Tools.Open
			if dst.Tools.ID != "" {
				groupID = dst.Tools.ID
			}
			groupLabel = dst.Tools.Label
			for _, it := range dst.Tools.Items {
				if it != nil && it.ID != "" {
					prevTools[it.ID] = it
				}
			}
		}
		items := make([]*ToolCallItem, len(src.Tools))
		for i, tl := range src.Tools {
			it := prevTools[tl.ID]
			if it == nil {
				it = &ToolCallItem{ID: tl.ID}
			}
			it.ID = tl.ID
			it.ParentID = tl.ParentID
			it.Kind = tl.Kind
			it.Action = tl.Action
			it.Target = tl.Target
			it.Summary = tl.Summary
			it.Approval = tl.Approval
			it.Label = tl.Label
			it.HookName = tl.HookName
			it.command = tl.Command
			it.Meta = tl.DurationText
			it.Running = tl.IsRunning
			it.Failed = tl.Failed
			it.Detail = tl.Output
			if tl.Images != nil {
				it.Images = slices.Clone(tl.Images)
			}
			if tl.ExitCode != nil {
				code := *tl.ExitCode
				it.ExitCode = &code
			}
			it.textOffset = tl.TextOffset
			items[i] = it
		}
		dst.Tools = &ToolCallGroup{
			ID:    groupID,
			Label: groupLabel,
			Open:  groupOpen,
			Items: items,
		}
	}

	if src.Usage != nil {
		dst.Usage = &MessageUsage{
			InputTokens:    src.Usage.InputTokens,
			OutputTokens:   src.Usage.OutputTokens,
			CachedTokens:   src.Usage.CachedTokens,
			ThinkingTokens: src.Usage.ThinkingTokens,
			TotalTokens:    src.Usage.TotalTokens,
			ContextUsed:    src.Usage.ContextUsed,
			ContextWindow:  src.Usage.ContextWindow,
			CostUSD:        src.Usage.CostUSD,
		}
	}

	if len(src.Suggestions) > 0 {
		dst.Suggestions = slices.Clone(src.Suggestions)
	}

	if src.CreatedPR != nil {
		dst.CreatedPR = &PRBadge{
			Repo:   src.CreatedPR.Repo,
			Number: src.CreatedPR.Number,
			Title:  src.CreatedPR.Title,
			URL:    src.CreatedPR.URL,
		}
	}

	if len(src.CI) > 0 {
		dst.CI = slices.Clone(src.CI)
	}

	if len(dst.Attachments) == 0 && (len(src.AttachmentFiles) > 0 || len(src.ImageFiles) > 0) {
		for _, p := range src.ImageFiles {
			dst.Attachments = append(dst.Attachments, Attachment{Name: filepath.Base(p), Path: p, IsImage: true})
		}
		for _, p := range src.AttachmentFiles {
			dst.Attachments = append(dst.Attachments, Attachment{Name: filepath.Base(p), Path: p, IsImage: false})
		}
	}

	syncCoreQuestionsToUI(dst, src)

	dst.syncSignals()
	return dst
}

// syncCoreQuestionsToUI projects Engine-owned questionnaires onto UI question
// cards while preserving in-progress selection state and historical cards.
func syncCoreQuestionsToUI(dst *Message, src core.Message) {
	if dst == nil {
		return
	}
	existing := make(map[string]*QuestionCardState)
	for _, card := range dst.LiveQuestions {
		if card != nil && card.engineQuestionID != "" {
			existing[card.engineQuestionID] = card
		}
	}
	if dst.Questions != nil && dst.Questions.engineQuestionID != "" {
		existing[dst.Questions.engineQuestionID] = dst.Questions
	}
	buildCard := func(q core.Questionnaire) *QuestionCardState {
		card := existing[q.ID]
		if card == nil {
			card = newQuestionCardState(q.Items, true)
			card.engineQuestionID = q.ID
		} else {
			// Refresh items while retaining the user's current selections.
			card.Questions = slices.Clone(q.Items)
			card.ensureAnswerSlices()
		}
		card.Structured = true
		card.Parsed = true
		card.engineCanCancel = q.CanCancel || q.Async
		card.ReplyAsMessage = q.Async
		card.BeforeText = ""
		if q.BeforeText != nil {
			card.BeforeText = *q.BeforeText
		}
		card.AfterText = q.AfterText
		if q.SourceEnd > 0 {
			card.SourceEnd = q.SourceEnd
		}
		if q.Echo != "" {
			card.SourceText = q.Echo
		}
		if card.ReplyAsMessage {
			card.ID = q.ID
			if card.SourceText == "" {
				card.SourceText = q.Echo
			}
		} else if strings.HasSuffix(q.ID, "-text") {
			card.SourceText = src.Text
		} else if q.RunnerID != "" {
			card.QuestionID = q.RunnerID
		}
		return card
	}
	wanted := make(map[string]bool, len(src.Questions))
	var live []*QuestionCardState
	for _, card := range dst.LiveQuestions {
		if card != nil && card.engineQuestionID == "" {
			live = append(live, card)
		}
	}
	for _, q := range src.Questions {
		wanted[q.ID] = true
		card := buildCard(q)
		if !q.Async && (!q.HasResponder || strings.HasSuffix(q.ID, "-text")) {
			dst.Questions = card
			continue
		}
		if !slices.Contains(live, card) {
			live = append(live, card)
		}
	}
	// Keep historical Engine question cards visible after resolution.
	for _, card := range dst.LiveQuestions {
		if card == nil || card.engineQuestionID == "" || wanted[card.engineQuestionID] {
			continue
		}
		if !card.Submitted && !card.Skipped {
			card.Skipped = true
			clear(card.Answers)
		}
		card.Responder = nil
		card.backgroundPending = false
		if !slices.Contains(live, card) {
			live = append(live, card)
		}
	}
	dst.LiveQuestions = live
	// Legacy UI-built async cards mirrored into Engine have no engineQuestionID.
	// Once the canonical question disappears, keep the card visible as answered.
	for _, card := range dst.LiveQuestions {
		if card == nil || card.engineQuestionID != "" || !card.ReplyAsMessage || card.Submitted || card.Skipped {
			continue
		}
		if !wanted[questionCardID(dst, card)] {
			card.Submitted = true
		}
	}
	if dst.Questions != nil && dst.Questions.engineQuestionID != "" && !wanted[dst.Questions.engineQuestionID] {
		if !dst.Questions.Submitted && !dst.Questions.Skipped {
			dst.Questions.Skipped = true
			clear(dst.Questions.Answers)
		}
		dst.Questions.Responder = nil
		dst.Questions.backgroundPending = false
	}
}

// syncThreadFromEngine projects a single real thread (including full message
// transcript) from App.Engine into App.Threads while preserving UI sidecars.
// Demo fixture threads are never modified or removed.
func (a *App) syncThreadFromEngine(threadID string) bool {
	if a == nil || a.Engine == nil || threadID == "" {
		return false
	}
	src, err := a.Engine.ThreadByID(threadID)
	if err != nil {
		return false
	}
	for i, th := range a.Threads {
		if th != nil && th.ID == threadID {
			if th.IsDemo {
				return false
			}
			a.Threads[i] = projectCoreThread(th, src)
			return true
		}
	}
	a.Threads = append([]*Thread{projectCoreThread(nil, src)}, a.Threads...)
	return true
}

// syncThreadsFromEngine projects all real threads from App.Engine into
// App.Threads while preserving existing UI sidecars and all IsDemo fixtures.
func (a *App) syncThreadsFromEngine() {
	if a == nil || a.Engine == nil {
		return
	}
	snap := a.Engine.Snapshot()
	prevByID := make(map[string]*Thread, len(a.Threads))
	var demos []*Thread
	for _, th := range a.Threads {
		if th == nil {
			continue
		}
		if th.IsDemo {
			demos = append(demos, th)
			continue
		}
		prevByID[th.ID] = th
	}
	next := make([]*Thread, 0, len(snap.Threads)+len(demos))
	for _, st := range snap.Threads {
		next = append(next, projectCoreThread(prevByID[st.ID], st))
	}
	next = append(next, demos...)
	a.Threads = next
}
