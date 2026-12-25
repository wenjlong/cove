package coveui

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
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

// applyEngineThreadHeader updates thread metadata from a canonical header read
// while preserving ephemeral desktop UI sidecars (terminals, signals, diffs,
// and transcript composition state).
func applyEngineThreadHeader(dst *Thread, src core.Thread) *Thread {
	if dst == nil {
		dst = &Thread{ID: src.ID}
	}
	dst.ID = src.ID
	dst.RepoID = src.RepoID
	// Canonical reads expose generated and custom titles separately.
	dst.Title = src.Title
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
	if src.TUIStartedAt != "" {
		if ts, err := time.Parse(time.RFC3339Nano, src.TUIStartedAt); err == nil {
			dst.tuiStartedAt = ts
			dst.tuiUsed = true
		}
	}

	applyEngineQueuedMessages(dst, src.QueuedMessages)

	setIfDiff(dst.statusSig, dst.Status)
	return dst
}

// applyEngineQueuedMessages projects canonical queued messages onto the
// transient thread view while preserving matching UI-only sidecar fields.
func applyEngineQueuedMessages(dst *Thread, queued []core.Message) {
	if dst == nil {
		return
	}
	prevQueue := make(map[string]QueuedMessage, len(dst.Queue))
	for _, q := range dst.Queue {
		if q.ID != "" {
			prevQueue[q.ID] = q
		}
	}
	queue := make([]QueuedMessage, 0, len(queued))
	for _, q := range queued {
		if prev, ok := prevQueue[q.ID]; ok {
			if prev.Text == "" {
				prev.Text = q.Text
			}
			if prev.PermissionMode == "" && q.PermissionMode != "" {
				prev.PermissionMode = q.PermissionMode
			}
			if len(prev.QuotedRefs) == 0 && len(q.QuotedFiles) > 0 {
				prev.QuotedRefs = slices.Clone(q.QuotedFiles)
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
			QuotedRefs:     slices.Clone(q.QuotedFiles),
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

// applyEngineThreadView updates dst (or allocates a new UI Thread) from a full
// canonical thread read while preserving ephemeral desktop UI sidecars.
func applyEngineThreadView(dst *Thread, src core.Thread) *Thread {
	dst = applyEngineThreadHeader(dst, src)
	if src.Messages != nil {
		prevByID := make(map[string]*Message, len(dst.Messages))
		for _, m := range dst.Messages {
			if m != nil && m.ID != "" {
				prevByID[m.ID] = m
			}
		}
		msgs := make([]*Message, 0, len(src.Messages))
		for _, sm := range src.Messages {
			msgs = append(msgs, applyEngineMessageView(prevByID[sm.ID], sm))
		}
		dst.Messages = msgs
		if dst.Provider == ProviderCodex {
			for _, m := range dst.Messages {
				migrateCodexDirectives(m)
			}
		}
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
	return dst
}

// renderEngineApprovalRequested ensures an inline ApprovalCard exists for a
// pending core.Approval emitted by Engine.
func renderEngineApprovalRequested(th *Thread, ap core.Approval) {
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
}

// renderReposFromWorkspace touches repository Sidecars for the current
// workspace index. Repository views themselves are composed transiently on
// render from workspace reads plus Sidecars by repo ID.
func (a *App) renderReposFromWorkspace() {
	if a == nil {
		return
	}
	for _, repo := range a.repos() {
		a.sidecarStore().repo(repo.ID)
	}
}

// removeRenderedThreads drops Sidecar-owned views and closes any open tabs
// referencing deleted thread IDs.
func (a *App) removeRenderedThreads(ids []string) {
	if a == nil || len(ids) == 0 {
		return
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		if sc := a.sidecarStore().lookupThread(id); sc != nil && sc.view != nil {
			th := sc.view
			if th.Term != nil {
				th.Term.Close()
				th.Term = nil
			}
			th.closeAgentTUI()
			a.cleanupThreadState(th.ID, th.WorktreePath)
		}
		a.removeThreadView(id)
		a.removeThreadFromTabs(id)
		if a.ActiveThreadID == id {
			a.ActiveThreadID = ""
		}
	}
}

// renderEngineApprovalResolved applies a resolved core.Approval decision onto any
// matching inline ApprovalCard (matched by ID or HookApprovalID).
func renderEngineApprovalResolved(th *Thread, ap core.Approval) bool {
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
	return updated
}

// applyEngineMessageView updates dst (or allocates a new UI Message) from src while
// preserving UI signals, markdown caches, and collapsible open flags.
func applyEngineMessageView(dst *Message, src core.Message) *Message {
	if dst == nil {
		dst = &Message{ID: src.ID}
	}
	dst.syncEphemeralSidecar()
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
	if src.Outcome == string(agent.TurnFailed) && dst.lastError == "" {
		if i := strings.LastIndex(src.Text, "\n\nError: "); i >= 0 {
			dst.lastError = src.Text[i+len("\n\nError: "):]
		} else if trimmed, ok := strings.CutPrefix(src.Text, "Error: "); ok {
			dst.lastError = trimmed
		}
	}
	if len(src.ChangedFiles) > 0 {
		paths := make([]string, 0, len(src.ChangedFiles))
		files := make([]*DiffFile, 0, len(src.ChangedFiles))
		for _, cf := range src.ChangedFiles {
			paths = append(paths, cf.Path)
			files = append(files, &DiffFile{
				Name:       cf.Name,
				Path:       cf.Path,
				ChangeKind: cf.ChangeKind,
				Added:      cf.Added,
				Deleted:    cf.Deleted,
			})
		}
		collapsed := dst.InlineDiff != nil && dst.InlineDiff.Collapsed
		dst.InlineDiff = &InlineDiffBlock{Paths: paths, Files: files, Collapsed: collapsed}
	}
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

	toolSource := src.Activities()
	if len(toolSource) > 0 {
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
		items := make([]*ToolCallItem, len(toolSource))
		for i, tl := range toolSource {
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

	if len(src.SavedQuestions) > 0 && len(dst.LiveQuestions) == 0 && dst.Questions == nil {
		dst.restoreQuestions(src.SavedQuestions)
	}
	renderEngineQuestions(dst, src)

	dst.applyEphemeralSidecar()
	dst.syncSignals()
	return dst
}

// migrateCodexDirectives cleans legacy persisted Codex ::browser-complete
// directives into work-log status rows.
func migrateCodexDirectives(m *Message) {
	if m == nil || m.IsUser || !strings.Contains(m.Text, "::") {
		return
	}
	clean, dirs := agent.ExtractCodexDirectives(m.Text)
	if len(dirs) == 0 {
		return
	}
	m.Text = clean
	for _, d := range dirs {
		if d.Title == "" {
			continue
		}
		if m.Tools == nil {
			m.Tools = &ToolCallGroup{}
		}
		if !slices.ContainsFunc(m.Tools.Items, func(it *ToolCallItem) bool {
			return it != nil && it.Kind == "status" && it.Label == d.Title
		}) {
			m.Tools.Items = append(m.Tools.Items, &ToolCallItem{
				ID:    "status-" + d.Title,
				Kind:  "status",
				Label: d.Title,
			})
		}
	}
	updateToolGroupLabel(m.Tools)
}

// renderEngineQuestions projects Engine-owned questionnaires onto UI question
// cards while preserving in-progress selection state and historical cards.
func renderEngineQuestions(dst *Message, src core.Message) {
	if dst == nil {
		return
	}
	existing := make(map[string]*QuestionCardState)
	for _, card := range dst.LiveQuestions {
		if card == nil {
			continue
		}
		if card.engineQuestionID != "" {
			existing[card.engineQuestionID] = card
		}
		if card.ReplyAsMessage {
			existing[questionCardID(dst, card)] = card
		}
	}
	if dst.Questions != nil && dst.Questions.engineQuestionID != "" {
		existing[dst.Questions.engineQuestionID] = dst.Questions
	}
	buildCard := func(q core.Questionnaire) *QuestionCardState {
		card := existing[q.ID]
		if card == nil {
			card = newQuestionCardState(q.Items, true)
		} else {
			// Refresh items while retaining the user's current selections.
			card.Questions = slices.Clone(q.Items)
			card.ensureAnswerSlices()
		}
		card.engineQuestionID = q.ID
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
			card.ID = strings.TrimPrefix(q.ID, dst.ID+"-")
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

// renderThreadFromEngine refreshes one canonical thread's transient UI view
// from the workspace read seam using revision-driven per-ID pulls.
func (a *App) renderThreadFromEngine(threadID string) bool {
	if a == nil || threadID == "" {
		return false
	}
	return a.syncThreadView(threadID, false) != nil
}

// reloadThreadFromEngine force-reloads one thread's canonical fields and
// transcript from the workspace read seam (used to restore the last committed
// canonical value after a failed mutation).
func (a *App) reloadThreadFromEngine(threadID string) bool {
	if a == nil || threadID == "" {
		return false
	}
	return a.syncThreadView(threadID, true) != nil
}

// renderThreadsFromEngine refreshes transient thread views from per-ID
// workspace reads, skipping unchanged thread revisions.
func (a *App) renderThreadsFromEngine() {
	if a == nil {
		return
	}
	a.syncThreadViewRevisions()
}
