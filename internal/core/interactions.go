package core

import (
	"context"
	"slices"
	"strings"
	"time"

	"cove/internal/harness"
)

// OutOfBandInteractionResolver resolves a non-Cove-thread interaction through
// the adapter that owns its opaque InteractionRef. Resolution is idempotent and
// maps to the adapter's accepted/already-resolved/not-found status.
type OutOfBandInteractionResolver func(harness.InteractionResponse) (harness.ResolutionStatus, error)

// OutOfBandInteractionHandler lets a host handle adapter interactions whose
// ThreadID does not match a Cove thread (for example Bot/TUI hook sessions).
// Returning true transfers responsibility to the host, which must resolve the
// request through the supplied resolver. Returning false lets the Engine reject
// it per the adapter policy so no provider request hangs.
type OutOfBandInteractionHandler func(req harness.InteractionRequest, resolve OutOfBandInteractionResolver) bool

type cleanupApproval struct {
	adapter harness.Adapter
	ref     *harness.InteractionRef
}

func cleanupApprovalFrom(ap *Approval) cleanupApproval {
	if ap == nil || ap.interactionAdapter == nil || ap.interactionRef == nil {
		return cleanupApproval{}
	}
	ref := *ap.interactionRef
	return cleanupApproval{adapter: ap.interactionAdapter, ref: &ref}
}

func rejectCleanupApprovals(list []cleanupApproval) {
	for _, item := range list {
		if item.adapter == nil || item.ref == nil {
			continue
		}
		_, _ = item.adapter.ResolveInteraction(context.Background(), *item.ref, harness.InteractionResponse{
			Approval: &harness.ApprovalResponse{Decision: harness.ApprovalDeny},
		})
	}
}

func (e *Engine) adapterForRef(ref harness.InteractionRef) harness.Adapter {
	if e == nil || e.harnesses == nil || strings.TrimSpace(string(ref.Harness)) == "" {
		return nil
	}
	adapter, err := e.resolveHarness(string(ref.Harness))
	if err != nil {
		return nil
	}
	return adapter
}

func (e *Engine) interactionResolver(req harness.InteractionRequest) OutOfBandInteractionResolver {
	adapter := e.adapterForRef(req.Ref)
	return func(response harness.InteractionResponse) (harness.ResolutionStatus, error) {
		if adapter == nil {
			return "", harness.ErrUnknownHarness
		}
		return adapter.ResolveInteraction(context.Background(), req.Ref, response)
	}
}

func rejectOutOfBandInteraction(resolve OutOfBandInteractionResolver, req harness.InteractionRequest) {
	if resolve == nil {
		return
	}
	var response harness.InteractionResponse
	if req.Kind == harness.InteractionApproval || req.Approval != nil {
		response.Approval = &harness.ApprovalResponse{Decision: harness.ApprovalDeny}
	} else {
		response.Question = &harness.QuestionResponse{Cancel: true}
	}
	_, _ = resolve(response)
}

// handleOutOfBandInteraction routes adapter subscription events for the Engine's
// lifetime. Requests matching a Cove thread become canonical pending
// interactions; others go to the optional host handler or are rejected.
func (e *Engine) handleOutOfBandInteraction(req harness.InteractionRequest) {
	if e == nil || strings.TrimSpace(req.Ref.ID) == "" {
		return
	}
	resolve := e.interactionResolver(req)
	threadID := strings.TrimSpace(req.ThreadID)
	e.mu.RLock()
	closed := e.closed
	hasThread := threadID != "" && e.findThreadLocked(threadID) != nil
	handler := e.outOfBandHandler
	e.mu.RUnlock()
	if closed {
		rejectOutOfBandInteraction(resolve, req)
		return
	}
	if hasThread {
		if e.routeOutOfBandToThread(threadID, req) {
			return
		}
		rejectOutOfBandInteraction(resolve, req)
		return
	}
	if handler != nil && handler(req, resolve) {
		return
	}
	rejectOutOfBandInteraction(resolve, req)
}

func (e *Engine) routeOutOfBandToThread(threadID string, req harness.InteractionRequest) bool {
	adapter := e.adapterForRef(req.Ref)
	switch req.Kind {
	case harness.InteractionApproval:
		if req.Approval == nil {
			return false
		}
		toolName, cmd := approvalToolAndCommand(*req.Approval)
		ref := req.Ref
		return e.registerApprovalWithInteraction(threadID, "", ref.ID, toolName, cmd, req.Approval.ToolID, &ref, adapter)
	case harness.InteractionQuestion:
		if req.Question == nil || len(req.Question.Items) == 0 {
			return false
		}
		ref := req.Ref
		return e.applyOutOfBandQuestion(threadID, req.Question, &ref, adapter)
	}
	return false
}

// applyOutOfBandQuestion attaches a registry question request to a Cove thread
// without an in-turn streaming message. When no turn is active it creates a
// dedicated assistant message so canonical presentation/history/validation stay
// identical to in-turn questions.
func (e *Engine) applyOutOfBandQuestion(threadID string, req *harness.QuestionRequest, ref *harness.InteractionRef, adapter harness.Adapter) bool {
	if req == nil || len(req.Items) == 0 {
		return false
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return false
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false
	}
	threadSnap := cloneThreadForRollback(th)
	var msg *Message
	runMessageID := ""
	if run := e.activeRuns[threadID]; run != nil {
		runMessageID = run.messageID
		for i := range th.Messages {
			if th.Messages[i].ID == run.messageID {
				msg = &th.Messages[i]
				break
			}
		}
	}
	if msg == nil {
		if len(th.Messages) > 0 {
			last := &th.Messages[len(th.Messages)-1]
			if last.Role == "assistant" && last.IsStreaming {
				msg = last
			}
		}
	}
	if msg == nil {
		th.Messages = append(th.Messages, Message{
			ID:   "msg-" + randomHex(4),
			Role: "assistant",
		})
		msg = &th.Messages[len(th.Messages)-1]
	}
	q, added := e.applyQuestionRequestLocked(th, msg, req, ref, adapter, nil, "", len(msg.Text))
	if !added {
		e.mu.Unlock()
		return false
	}
	if q.runMessageID == "" {
		q.runMessageID = runMessageID
	}
	// applyQuestionRequestLocked returns a clone for notifications; update the
	// canonical stored questionnaire with the owning run context when needed.
	for i := range msg.Questions {
		if msg.Questions[i].ID == q.ID {
			msg.Questions[i].runMessageID = runMessageID
			break
		}
	}
	th.Unread = true
	if !q.Async && th.Status != "running" {
		th.Status = "waiting"
	}
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		e.mu.Unlock()
		return false
	}
	e.bumpMessageRevision(threadID, msg.ID)
	questionCopy := cloneNotificationQuestion(q)
	notifyThread := cloneThread(th, false)
	notifyMessage := cloneNotificationMessage(*msg)
	notifier := e.notifier
	e.mu.Unlock()

	e.publishEvent("question.updated", map[string]string{"thread_id": threadID})
	if notifier != nil {
		notifier.OnThreadNotification(ThreadNotification{
			Kind:             ThreadNotificationQuestion,
			Thread:           notifyThread,
			Message:          notifyMessage,
			Question:         questionCopy,
			QuestionOptional: questionCopy.Async,
		})
	}
	return true
}

func (e *Engine) clearPendingApprovalsLocked(filter func(*Approval) bool) []cleanupApproval {
	if len(e.approvals) == 0 {
		return nil
	}
	var removed []cleanupApproval
	kept := e.approvals[:0]
	for _, ap := range e.approvals {
		if ap != nil && ap.Decision == "" && filter(ap) {
			removed = append(removed, cleanupApprovalFrom(ap))
			continue
		}
		kept = append(kept, ap)
	}
	if len(removed) == 0 {
		return nil
	}
	e.approvals = slices.Clone(kept)
	return removed
}

// MarkExternalSessionStopped applies the canonical ready/unread/notification
// transition for a host-owned Stop hook callback (interactive TUI/external
// session) without Engine owning any HTTP hook transport. Active Engine turns
// still own their own completion lifecycle and are left untouched.
func (e *Engine) MarkExternalSessionStopped(threadID, message string) {
	if e == nil || threadID == "" {
		return
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil || e.closed || e.activeRuns[threadID] != nil {
		e.mu.Unlock()
		return
	}
	threadSnap := cloneThreadForRollback(th)
	th.Status = "ready"
	th.Unread = true
	if strings.TrimSpace(message) != "" {
		th.Snippet = message
	}
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
		e.mu.Unlock()
		return
	}
	thSnap := cloneThread(th, false)
	var latest Message
	for i := len(th.Messages) - 1; i >= 0; i-- {
		if th.Messages[i].Role != "user" {
			latest = cloneNotificationMessage(th.Messages[i])
			break
		}
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	e.mu.Unlock()

	e.deltas.flushThread(threadID)
	e.publishEvent("thread.status", map[string]any{
		"thread_id": thSnap.ID,
		"status":    thSnap.Status,
		"snippet":   thSnap.Snippet,
	})
	e.publishEvent("thread.finished", map[string]any{
		"thread_id": thSnap.ID,
		"status":    thSnap.Status,
		"snippet":   thSnap.Snippet,
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(thSnap, runCount, pendCount)
		notifier.OnThreadNotification(ThreadNotification{
			Kind:    ThreadNotificationCompleted,
			Thread:  thSnap,
			Message: latest,
		})
	}
}

func (e *Engine) clearRunApprovalsLocked(threadID, runMessageID string) []cleanupApproval {
	return e.clearPendingApprovalsLocked(func(ap *Approval) bool {
		if ap.interactionRef != nil && e.resolvingRefs[*ap.interactionRef] {
			// A resolution is in flight; let it commit canonical state first.
			return false
		}
		return ap.ThreadID == threadID && (runMessageID == "" || ap.runMessageID == runMessageID)
	})
}
