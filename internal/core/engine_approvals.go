package core

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
)

// ResolveBotApproval delegates remote Bot approval decisions to an optional
// host-installed resolver. Headless engines without a resolver return false.
func (e *Engine) ResolveBotApproval(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool {
	e.mu.RLock()
	fn := e.botApprovalResolver
	e.mu.RUnlock()
	if fn == nil {
		return false
	}
	return fn(ctx, botID, itemID, hookApprovalID, allow)
}

// ResolveApproval answers an open interactive or out-of-band approval gate.
// Adapter-backed approvals resolve through the opaque InteractionRef with
// idempotent accepted/already-resolved/not-found status mapping; journal-backed
// approvals deliver through their legacy control handle.
func (e *Engine) ResolveApproval(approvalID, decision string) (Approval, error) {
	norm := normalizeDecision(decision)
	journalDec := JournalApprovalAllowOnce
	harnessDec := harness.ApprovalAllowOnce
	approvedBool := true
	switch norm {
	case "always_allowed":
		journalDec = JournalApprovalAllowAlways
		harnessDec = harness.ApprovalAllowAlways
	case "denied":
		journalDec = JournalApprovalDeny
		harnessDec = harness.ApprovalDeny
		approvedBool = false
	}

	findTarget := func() *Approval {
		for _, a := range e.approvals {
			if a.ID == approvalID {
				return a
			}
		}
		return nil
	}

	e.mu.Lock()
	target := findTarget()
	if target == nil {
		e.mu.Unlock()
		return Approval{}, ErrApprovalNotFound
	}
	if target.Decision != "" {
		e.mu.Unlock()
		return Approval{}, ErrApprovalResolved
	}
	var (
		interactionAdapter harness.Adapter
		interactionRef     *harness.InteractionRef
		journalHandle      *journalRunHandle
	)
	if target.interactionAdapter != nil && target.interactionRef != nil {
		interactionAdapter = target.interactionAdapter
		ref := *target.interactionRef
		interactionRef = &ref
	}
	if run := e.activeRuns[target.ThreadID]; run != nil && run.journalHandle != nil {
		journalHandle = run.journalHandle
	}
	if interactionAdapter != nil && interactionRef != nil {
		e.resolvingRefs[*interactionRef] = true
		e.mu.Unlock()
		status, resolveErr := interactionAdapter.ResolveInteraction(context.Background(), *interactionRef, harness.InteractionResponse{
			Approval: &harness.ApprovalResponse{Decision: harnessDec},
		})
		e.mu.Lock()
		delete(e.resolvingRefs, *interactionRef)
		if resolveErr != nil {
			e.mu.Unlock()
			return Approval{}, resolveErr
		}
		switch status {
		case harness.ResolutionAccepted, harness.ResolutionAlreadyResolved:
		case harness.ResolutionNotFound:
			prevApprovals := cloneApprovalsForRollback(e.approvals)
			persistSnap := e.snapshotPersistLocked()
			e.approvals = slices.DeleteFunc(slices.Clone(e.approvals), func(a *Approval) bool { return a != nil && a.ID == approvalID })
			if err := e.persistLocked(); err != nil {
				e.approvals = prevApprovals
				e.restorePersistLocked(persistSnap)
				e.mu.Unlock()
				return Approval{}, wrapPersistFailure(err)
			}
			e.mu.Unlock()
			return Approval{}, ErrApprovalNotFound
		default:
			e.mu.Unlock()
			return Approval{}, ErrApprovalNotFound
		}
		target = findTarget()
		if target == nil {
			e.mu.Unlock()
			return Approval{}, ErrApprovalNotFound
		}
		if target.Decision != "" {
			e.mu.Unlock()
			return Approval{}, ErrApprovalResolved
		}
	}
	persistSnap := e.snapshotPersistLocked()
	prevDecision := target.Decision
	th := e.findThreadLocked(target.ThreadID)
	var threadSnap Thread
	if th != nil {
		threadSnap = cloneThreadForRollback(th)
	}
	target.Decision = norm
	threadID := target.ThreadID
	resolved := *target
	deliveryApprovalID := target.ID
	if deliveryApprovalID == "" {
		deliveryApprovalID = approvalID
	}
	outcome := "approved"
	if norm == "denied" {
		outcome = "denied"
	}
	messageID := ""

	if th != nil {
		historyMessageID := target.MessageID
		var msg *Message
		for i := range th.Messages {
			if th.Messages[i].ID == historyMessageID {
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
			messageID = msg.ID
			for i := range msg.Tools {
				tool := &msg.Tools[i]
				if target.ToolID != "" && tool.ID == target.ToolID ||
					target.ToolID == "" && target.Command != "" && (tool.Command == target.Command || tool.Label == target.Command) {
					tool.Approval = outcome
				}
			}
		}
		active := e.activeRuns[threadID] != nil
		stillWaiting := e.hasPendingApprovalLocked(threadID) ||
			len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion()
		switch {
		case active && stillWaiting:
			th.Status = "waiting"
		case active:
			th.Status = "running"
			if approvedBool {
				th.Snippet = "已允许执行，Agent 继续运行中…"
			} else {
				th.Snippet = "命令已拒绝，Agent 继续运行中…"
			}
		default:
			th.Status = "ready"
			if approvedBool {
				th.Snippet = "已允许执行，Agent 继续运行中…"
			} else {
				th.Snippet = "命令已拒绝，等待进一步指示"
			}
		}
		th.UpdatedAt = time.Now().UTC()
		if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
			target.Decision = prevDecision
			e.restorePersistLocked(persistSnap)
			e.mu.Unlock()
			return Approval{}, err
		}
		if messageID != "" {
			e.bumpMessageRevision(threadID, messageID)
		}
	} else if err := e.persistLocked(); err != nil {
		target.Decision = prevDecision
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Approval{}, wrapPersistFailure(err)
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	thSnap := e.findThreadSnapshotLocked(threadID)
	e.mu.Unlock()

	if interactionAdapter == nil || interactionRef == nil {
		if journalHandle != nil {
			_ = journalHandle.ResolveApproval(deliveryApprovalID, journalDec)
		}
	}

	e.deltas.flushThread(threadID)
	e.publishEvent("approval.resolved", resolved)
	if thSnap != nil {
		e.publishEvent("thread.status", map[string]any{
			"thread_id": thSnap.ID,
			"status":    thSnap.Status,
			"snippet":   thSnap.Snippet,
		})
		if notifier != nil {
			notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
		}
	}
	return resolved, nil
}

func (e *Engine) registerApprovalWithInteraction(threadID, assistantID, approvalID, toolName, command, toolID string, ref *harness.InteractionRef, adapter harness.Adapter) bool {
	if approvalID == "" && ref != nil {
		approvalID = ref.ID
	}
	if approvalID == "" {
		approvalID = "appr-" + randomHex(4)
	}
	if toolName == "" {
		toolName = "PreToolUse"
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return false
	}
	if run := e.activeRuns[threadID]; assistantID != "" && (run == nil || run.messageID != assistantID) {
		e.mu.Unlock()
		return false
	}
	th := e.findThreadLocked(threadID)
	repoName, branch, relPath, provider := "cove", "main", ".", ""
	var thSnap *Thread
	var threadSnap Thread
	prevApprovals := cloneApprovalsForRollback(e.approvals)
	persistSnap := e.snapshotPersistLocked()
	if th != nil {
		threadSnap = cloneThreadForRollback(th)
		repoName = th.RepoName
		branch = th.Branch
		provider = th.Provider
		if th.WorktreePath != "" {
			relPath = filepath.Base(th.WorktreePath)
		}
		th.Status = "waiting"
		th.Unread = true
		th.Snippet = "等待批准 " + truncate(command, 36)
		th.UpdatedAt = time.Now().UTC()
	}

	runMessageID := assistantID
	messageID := assistantID
	if run := e.activeRuns[threadID]; run != nil {
		if runMessageID == "" {
			runMessageID = run.messageID
		}
		if messageID == "" {
			messageID = run.messageID
		}
	}
	if messageID == "" && th != nil && len(th.Messages) > 0 {
		messageID = th.Messages[len(th.Messages)-1].ID
	}
	ap := &Approval{
		ID:                   approvalID,
		ThreadID:             threadID,
		RepoName:             repoName,
		Branch:               branch,
		WorktreeRelativePath: relPath,
		Provider:             provider,
		ToolName:             toolName,
		Command:              command,
		CreatedAt:            time.Now().UTC(),
		MessageID:            messageID,
		ToolID:               toolID,
		runMessageID:         runMessageID,
	}
	if ref != nil {
		copied := *ref
		ap.interactionRef = &copied
		ap.interactionAdapter = adapter
	}
	e.approvals = append([]*Approval{ap}, e.approvals...)
	if th != nil {
		if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
			e.approvals = prevApprovals
			e.mu.Unlock()
			return false
		}
		snap := cloneThread(th, false)
		thSnap = &snap
	} else if err := e.persistLocked(); err != nil {
		e.approvals = prevApprovals
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return false
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	apCopy := *ap
	e.mu.Unlock()

	e.deltas.flushThread(threadID)
	if thSnap != nil {
		e.publishEvent("thread.status", map[string]any{
			"thread_id": thSnap.ID,
			"status":    thSnap.Status,
			"snippet":   thSnap.Snippet,
		})
	}
	e.publishEvent("approval.requested", apCopy)
	if notifier != nil {
		notifier.OnApprovalRequested(apCopy, runCount, pendCount)
	}
	return true
}

func approvalToolAndCommand(req harness.ApprovalRequest) (toolName, cmd string) {
	toolName = strings.TrimSpace(req.Headline)
	cmd = strings.TrimSpace(req.Headline)
	foundTool := false
	foundCmd := false
	for _, param := range req.Params {
		key := strings.ToLower(strings.TrimSpace(param.Key))
		value := strings.TrimSpace(param.Value)
		if value == "" {
			continue
		}
		if key == "tool" && !foundTool {
			toolName = value
			foundTool = true
		}
		if (key == "command" || key == "cmd") && !foundCmd {
			cmd = value
			foundCmd = true
		}
	}
	if !foundTool && strings.TrimSpace(req.Headline) == "" {
		toolName = ""
	}
	return toolName, cmd
}

func (e *Engine) applyInteractionClosed(ref harness.InteractionRef) {
	if ref.ID == "" {
		return
	}
	e.mu.Lock()
	if e.interactionResolvingLocked(ref) {
		e.mu.Unlock()
		return
	}
	var (
		th             *Thread
		changed        bool
		persistIndex   bool
		messageID      string
		publishKind    string
		publishPayload any
	)
	for _, candidate := range e.threads {
		if candidate == nil {
			continue
		}
		for mi := range candidate.Messages {
			msg := &candidate.Messages[mi]
			idx := -1
			for i, q := range msg.Questions {
				if q.Async {
					// Non-blocking follow-up items stay actionable until the next
					// user prompt even after the originating turn closes.
					continue
				}
				if q.interactionRef != nil && *q.interactionRef == ref {
					idx = i
					break
				}
			}
			if idx < 0 {
				continue
			}
			q := msg.Questions[idx]
			cancelPendingQuestions([]Questionnaire{q})
			threadSnap := cloneThreadForRollback(candidate)
			msg.Questions = slices.Delete(slices.Clone(msg.Questions), idx, idx+1)
			appendSkippedQuestions(msg, []Questionnaire{q})
			if !msg.hasPendingQuestion() && candidate.Status == "waiting" && !e.hasPendingApprovalLocked(candidate.ID) {
				if e.activeRuns[candidate.ID] != nil {
					candidate.Status = "running"
				} else {
					candidate.Status = "ready"
				}
			}
			candidate.UpdatedAt = time.Now().UTC()
			if err := e.commitThreadLocked(candidate, threadSnap, true); err != nil {
				e.mu.Unlock()
				return
			}
			e.bumpMessageRevision(candidate.ID, msg.ID)
			th = candidate
			changed = true
			messageID = msg.ID
			publishKind = "question.resolved"
			publishPayload = map[string]string{"thread_id": candidate.ID}
			goto questionClosed
		}
	}
questionClosed:
	_ = messageID
	if !changed {
		// Pending approvals are removed when the adapter closes an unresolved
		// interaction (for example at turn completion/cancellation).
		for i, a := range e.approvals {
			if a.interactionRef != nil && *a.interactionRef == ref && a.Decision == "" {
				prevApprovals := cloneApprovalsForRollback(e.approvals)
				persistSnap := e.snapshotPersistLocked()
				e.approvals = append(append([]*Approval{}, e.approvals[:i]...), e.approvals[i+1:]...)
				th = e.findThreadLocked(a.ThreadID)
				var threadSnap Thread
				if th != nil {
					threadSnap = cloneThreadForRollback(th)
					if th.Status == "waiting" && !e.hasPendingApprovalLocked(th.ID) &&
						!(len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion()) {
						if e.activeRuns[th.ID] != nil {
							th.Status = "running"
						} else {
							th.Status = "ready"
						}
						th.UpdatedAt = time.Now().UTC()
					}
				}
				var persistErr error
				if th != nil {
					persistErr = e.commitThreadLocked(th, threadSnap, false)
				} else {
					persistErr = e.persistLocked()
				}
				if persistErr != nil {
					e.approvals = prevApprovals
					e.restorePersistLocked(persistSnap)
				} else {
					changed = true
					persistIndex = true
					publishKind = "thread.updated"
					publishPayload = map[string]string{"thread_id": a.ThreadID}
				}
				break
			}
		}
	}
	_ = persistIndex
	var thSnap *Thread
	if changed && th != nil {
		thSnap = e.findThreadSnapshotLocked(th.ID)
		runCount, pendCount := e.countsLocked()
		notifier := e.notifier
		e.mu.Unlock()
		if publishKind != "" {
			e.publishEvent(publishKind, publishPayload)
		}
		if thSnap != nil && notifier != nil {
			notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
		}
		return
	}
	e.mu.Unlock()
}
