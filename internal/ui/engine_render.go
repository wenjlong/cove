package coveui

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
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
	dst.ContextOptions = cloneContextWindowConfig(src.ContextOptions)
	dst.ContextUsed = src.ContextUsed
	dst.ContextWindow = src.ContextWindow
	dst.SessionID = src.SessionID
	dst.ForkPending = src.ForkPending
	dst.Mode = src.PermissionMode
	if src.AvailableCommands != nil {
		dst.AvailableCommands = slices.Clone(src.AvailableCommands)
	} else {
		dst.AvailableCommands = nil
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
	var running *Message
	for i := len(dst.Messages) - 1; i >= 0; i-- {
		if m := dst.Messages[i]; m != nil && m.ThinkingLive {
			running = m
			break
		}
	}
	dst.runningMessage = running
	return dst
}

// applyEngineMessageApprovals rebuilds persisted approval history from the
// canonical transcript while preserving matching card pointers for in-place
// state reconciliation.
func applyEngineMessageApprovals(dst *Message, saved []config.SavedApproval) {
	if dst == nil {
		return
	}
	if len(saved) == 0 {
		kept := dst.Approvals[:0]
		for _, card := range dst.Approvals {
			if card != nil && card.State == ApprovalPending {
				kept = append(kept, card)
			}
		}
		if len(kept) == 0 {
			dst.Approvals = nil
		} else {
			dst.Approvals = kept
		}
		return
	}
	existing := dst.Approvals
	used := make([]bool, len(existing))
	next := make([]*ApprovalCard, 0, len(saved))
	for _, entry := range saved {
		var state ApprovalState
		switch entry.Decision {
		case "approved", "always_allowed":
			state = ApprovalApproved
		case "denied":
			state = ApprovalDenied
		case "cancelled":
			state = ApprovalCancelled
		default:
			continue
		}
		matchIdx := -1
		for i, card := range existing {
			if used[i] || card == nil {
				continue
			}
			if entry.ToolID != "" && card.ToolID == entry.ToolID {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 && entry.Headline != "" {
			for i, card := range existing {
				if used[i] || card == nil {
					continue
				}
				if card.Headline == entry.Headline {
					matchIdx = i
					break
				}
			}
		}
		if matchIdx >= 0 {
			card := existing[matchIdx]
			used[matchIdx] = true
			card.State = state
			if card.Headline == "" {
				card.Headline = entry.Headline
			}
			if card.ToolID == "" {
				card.ToolID = entry.ToolID
			}
			next = append(next, card)
			continue
		}
		next = append(next, &ApprovalCard{
			ToolID: entry.ToolID, Headline: entry.Headline, State: state,
		})
	}
	dst.Approvals = next
}

// applyThreadPendingApprovals projects the canonical unresolved approval
// gates onto the thread view. Pending cards not backed by a canonical gate are
// removed; matching existing cards are updated in place.
func applyThreadPendingApprovals(th *Thread, pending []core.Approval) {
	if th == nil {
		return
	}
	byKey := make(map[string]bool, len(pending)*2)
	for _, ap := range pending {
		if ap.ID != "" {
			byKey[ap.ID] = true
		}
		if ap.HookApprovalID != "" {
			byKey[ap.HookApprovalID] = true
		}
	}
	existing := make(map[string]*ApprovalCard)
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		kept := m.Approvals[:0]
		for _, card := range m.Approvals {
			if card == nil {
				continue
			}
			if card.State != ApprovalPending {
				kept = append(kept, card)
				continue
			}
			if byKey[card.ID] || card.HookApprovalID != "" && byKey[card.HookApprovalID] {
				existing[card.ID] = card
				if card.HookApprovalID != "" {
					existing[card.HookApprovalID] = card
				}
				kept = append(kept, card)
			}
		}
		m.Approvals = kept
	}
	if len(th.Messages) == 0 {
		return
	}
	for _, ap := range pending {
		if ap.ID == "" {
			continue
		}
		if existing[ap.ID] != nil {
			existing[ap.ID].State = ApprovalPending
			continue
		}
		target := th.Messages[len(th.Messages)-1]
		for _, m := range th.Messages {
			if m != nil && ap.MessageID != "" && m.ID == ap.MessageID {
				target = m
				break
			}
		}
		if target == nil {
			continue
		}
		var params []ApprovalParam
		if ap.Command != "" {
			params = append(params, ApprovalParam{Key: "command", Value: ap.Command})
		}
		headline := ap.Command
		if headline == "" {
			headline = ap.ToolName
		}
		card := &ApprovalCard{
			ID:             ap.ID,
			HookApprovalID: ap.HookApprovalID,
			ToolID:         ap.ToolID,
			Headline:       headline,
			Params:         params,
			State:          ApprovalPending,
		}
		target.Approvals = append(target.Approvals, card)
		existing[ap.ID] = card
		if ap.HookApprovalID != "" {
			existing[ap.HookApprovalID] = card
		}
	}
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
		prevFiles := make(map[string]*DiffFile)
		if dst.InlineDiff != nil {
			for _, f := range dst.InlineDiff.Files {
				if f != nil && f.Path != "" {
					prevFiles[f.Path] = f
				}
			}
		}
		if dst.sidecar != nil && dst.sidecar.InlineDiff != nil {
			for _, f := range dst.sidecar.InlineDiff.Files {
				if f != nil && f.Path != "" {
					if _, ok := prevFiles[f.Path]; !ok {
						prevFiles[f.Path] = f
					}
				}
			}
		}
		for _, cf := range src.ChangedFiles {
			paths = append(paths, cf.Path)
			file := prevFiles[cf.Path]
			if file == nil {
				file = &DiffFile{Path: cf.Path}
			}
			file.Name = cf.Name
			file.Path = cf.Path
			file.ChangeKind = cf.ChangeKind
			file.Added = cf.Added
			file.Deleted = cf.Deleted
			files = append(files, file)
		}
		collapsed := dst.InlineDiff != nil && dst.InlineDiff.Collapsed
		prevBlock := dst.InlineDiff
		if prevBlock == nil && dst.sidecar != nil {
			prevBlock = dst.sidecar.InlineDiff
		}
		block := &InlineDiffBlock{Paths: paths, Files: files, Collapsed: collapsed}
		if prevBlock != nil {
			block.Active = prevBlock.Active
			block.listScroll = prevBlock.listScroll
		}
		dst.InlineDiff = block
		if dst.sidecar != nil {
			dst.sidecar.InlineDiff = block
			dst.sidecar.mirrorInlineDiff = block
			dst.sidecar.InlineDiffCollapsed = collapsed
		}
	}
	applyEngineMessageApprovals(dst, src.Approvals)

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
			it.sidecar = dst.sidecar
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

// renderEngineQuestions projects canonical pending questionnaires and saved
// question history onto transient UI cards. Cards are derived only from the
// Engine read value; existing pending cards keep user selection state.
func renderEngineQuestions(dst *Message, src core.Message) {
	if dst == nil {
		return
	}
	existingByID := make(map[string]*QuestionCardState)
	for _, card := range dst.LiveQuestions {
		if card == nil {
			continue
		}
		if card.engineQuestionID != "" {
			existingByID[card.engineQuestionID] = card
		} else if card.ID != "" || card.QuestionID != "" {
			existingByID[questionCardID(dst, card)] = card
		}
	}
	if dst.Questions != nil {
		if dst.Questions.engineQuestionID != "" {
			existingByID[dst.Questions.engineQuestionID] = dst.Questions
		} else if dst.Questions.ID != "" || dst.Questions.QuestionID != "" {
			existingByID[questionCardID(dst, dst.Questions)] = dst.Questions
		}
	}
	if len(src.QuestionHistory) == 0 && len(src.Questions) == 0 {
		// No canonical question state on this message: drop any non-canonical
		// card state instead of repairing it from the UI transcript.
		if dst.Questions != nil && dst.Questions.engineQuestionID != "" {
			dst.Questions = nil
		}
		dst.LiveQuestions = nil
		return
	}

	cardFor := func(id string, items []agent.QuestionItem) *QuestionCardState {
		card := existingByID[id]
		if card == nil {
			card = newQuestionCardState(items, true)
		} else {
			card.Questions = slices.Clone(items)
			card.ensureAnswerSlices()
		}
		return card
	}

	var live []*QuestionCardState
	var primary *QuestionCardState
	// Historical cards are always read-only transcript records.
	for _, h := range src.QuestionHistory {
		card := cardFor(h.ID, h.Items)
		card.engineQuestionID = h.ID
		card.Structured = true
		card.Parsed = true
		card.engineCanCancel = false
		card.ReplyAsMessage = h.Async
		card.BeforeText, card.AfterText = "", ""
		card.SourceText = h.Echo
		if h.Offset > 0 {
			card.SourceEnd = h.Offset
		}
		if h.Async {
			card.ID = strings.TrimPrefix(h.ID, dst.ID+"-")
			if card.SourceText == "" {
				card.SourceText = h.Echo
			}
		} else if strings.HasSuffix(h.ID, "-text") {
			if card.SourceText == "" {
				card.SourceText = src.Text
			}
		}
		card.Responder = nil
		if h.Skipped {
			card.setAnswers(nil, true)
		} else {
			card.setAnswers(h.Answers, false)
			card.Submitted = h.Submitted || !h.Skipped
			card.Skipped = false
		}
		card.Collapsed = true
		if !h.Async && strings.HasSuffix(h.ID, "-text") {
			primary = card
			continue
		}
		live = append(live, card)
	}
	// Pending cards come from the canonical Questionnaire list.
	for _, q := range src.Questions {
		card := cardFor(q.ID, q.Items)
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
		if q.Async {
			card.ID = strings.TrimPrefix(q.ID, dst.ID+"-")
		}
		if card.ReplyAsMessage {
			if card.SourceText == "" {
				card.SourceText = q.Echo
			}
		} else if strings.HasSuffix(q.ID, "-text") {
			card.SourceText = src.Text
		} else if q.RunnerID != "" {
			card.QuestionID = q.RunnerID
		}
		card.Submitted, card.Skipped = false, false
		if !q.Async && (!q.HasResponder || strings.HasSuffix(q.ID, "-text")) {
			primary = card
			continue
		}
		live = append(live, card)
	}
	if primary != nil {
		dst.Questions = primary
	} else {
		dst.Questions = nil
	}
	dst.LiveQuestions = live
}

// syncThreadStatusFromWorkspace projects the committed canonical status onto
// the transient view after a UI-local side effect that cannot change status.
func (a *App) syncThreadStatusFromWorkspace(th *Thread) {
	if a == nil || th == nil || th.ID == "" {
		return
	}
	header, err := a.workspaceReader().ThreadHeaderByID(th.ID)
	if err != nil {
		return
	}
	next := uiThreadStatusFromCore(header.Status)
	th.Status = next
	if cur := a.threadByID(th.ID); cur != nil && cur != th {
		cur.Status = next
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
