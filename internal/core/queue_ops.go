package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
)

// AddQueuedMessage appends one follow-up prompt to the thread's canonical
// queue without starting a turn. It validates the prompt, preserves staged
// attachment paths, persists before publishing queue invalidation, and returns
// the committed queued message.
func (e *Engine) AddQueuedMessage(ctx context.Context, threadID string, in SendMessageInput) (Message, error) {
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	text := strings.TrimSpace(in.Text)
	if text == "" && len(in.LocalAttachments) == 0 && len(in.Attachments) == 0 {
		return Message{}, errors.New("message text is required")
	}
	attachments, cleanup, err := e.stageQueueAttachments(in)
	if err != nil {
		return Message{}, err
	}
	accepted := false
	defer func() {
		if !accepted && cleanup != nil {
			cleanup()
		}
	}()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Message{}, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
		e.mu.Unlock()
		return Message{}, ErrWorktreeBusy
	}
	if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
		e.mu.Unlock()
		return Message{}, ErrQuestionPending
	}
	userMsg, err := e.buildQueuedUserMessage(ctx, th, text, in, attachments)
	if err != nil {
		e.mu.Unlock()
		return Message{}, err
	}
	threadSnap := cloneThreadForRollback(th)
	if th.Unread {
		th.Unread = false
	}
	in.Attachments = nil
	in.QuotedFiles = slices.Clone(in.QuotedFiles)
	th.queue = append(th.queue, queuedMessage{
		message:     userMsg,
		input:       in,
		attachments: attachments,
	})
	if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
		e.mu.Unlock()
		return Message{}, err
	}
	e.mu.Unlock()
	accepted = true
	e.publishEvent("thread.queue", map[string]any{"thread_id": threadID})
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return cloneQueuedMessage(queuedMessage{message: userMsg, input: in, attachments: attachments}), nil
}

func cloneQueuedMessage(q queuedMessage) Message {
	m := cloneNotificationMessage(q.message)
	m.QuotedFiles = slices.Clone(q.input.QuotedFiles)
	m.StagedAttachments = slices.Clone(q.attachments)
	return m
}

// EditQueuedMessage updates one queued follow-up in place, preserving its ID
// and queue position. Validation and persistence complete before invalidation.
func (e *Engine) EditQueuedMessage(ctx context.Context, threadID, messageID string, in SendMessageInput) (Message, error) {
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	if threadID == "" || messageID == "" {
		return Message{}, ErrMessageNotFound
	}
	text := strings.TrimSpace(in.Text)
	attachments, cleanup, err := e.stageQueueAttachments(in)
	if err != nil {
		return Message{}, err
	}
	accepted := false
	defer func() {
		if !accepted && cleanup != nil {
			cleanup()
		}
	}()

	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	idx := -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return Message{}, ErrMessageNotFound
	}
	old := th.queue[idx]
	if text == "" && len(attachments) == 0 && len(old.attachments) == 0 {
		e.mu.Unlock()
		return Message{}, errors.New("message text is required")
	}
	updated, err := e.buildQueuedUserMessage(ctx, th, text, in, attachments)
	if err != nil {
		e.mu.Unlock()
		return Message{}, err
	}
	updated.ID = old.message.ID
	updated.Role = old.message.Role
	if updated.Role == "" {
		updated.Role = "user"
	}
	nextAttachments := attachments
	if len(nextAttachments) == 0 {
		nextAttachments = old.attachments
		updated.ImageFiles = slices.Clone(old.message.ImageFiles)
		updated.AttachmentFiles = slices.Clone(old.message.AttachmentFiles)
	}
	if len(attachments) == 0 {
		updated.AttachedSummary = old.message.AttachedSummary
	}
	if in.Handoff == nil {
		updated.HandoffFrom = old.message.HandoffFrom
		updated.HandoffTo = old.message.HandoffTo
	}
	input := old.input
	input.Attachments = nil
	input.Text = text
	input.QuotedFiles = slices.Clone(in.QuotedFiles)
	input.PermissionMode = string(updated.PermissionMode)
	input.AttachedSummary = updated.AttachedSummary
	if in.Handoff != nil {
		input.Handoff = in.Handoff
	}
	threadSnap := cloneThreadForRollback(th)
	th.queue[idx] = queuedMessage{
		message:     updated,
		input:       input,
		attachments: nextAttachments,
	}
	if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
		e.mu.Unlock()
		return Message{}, err
	}
	e.mu.Unlock()
	accepted = true
	e.publishEvent("thread.queue", map[string]any{"thread_id": threadID})
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return cloneQueuedMessage(th.queue[idx]), nil
}

func (e *Engine) stageQueueAttachments(in SendMessageInput) ([]StagedAttachment, func(), error) {
	if len(in.Attachments) == 0 && len(in.LocalAttachments) == 0 {
		return nil, nil, nil
	}
	root := AttachmentCacheDir()
	e.mu.RLock()
	if e.attachmentCacheDir != "" {
		root = e.attachmentCacheDir
	} else if e.prefsPath != "" {
		root = filepath.Join(filepath.Dir(e.prefsPath), "attachments")
	}
	e.mu.RUnlock()
	var attachments []StagedAttachment
	if len(in.LocalAttachments) > 0 {
		attachments = append(attachments, in.LocalAttachments...)
	}
	var cleanup func()
	if len(in.Attachments) > 0 {
		staged, stagedCleanup, err := StageAttachments(root, in.Attachments)
		if err != nil {
			return nil, nil, err
		}
		attachments = append(attachments, staged...)
		cleanup = stagedCleanup
	}
	return attachments, cleanup, nil
}

func (e *Engine) buildQueuedUserMessage(ctx context.Context, th *Thread, text string, in SendMessageInput, attachments []StagedAttachment) (Message, error) {
	attachedSummary := strings.TrimSpace(in.AttachedSummary)
	if attachedSummary == "" && len(attachments) > 0 {
		names := make([]string, 0, len(attachments))
		for _, a := range attachments {
			if a.Name != "" {
				names = append(names, a.Name)
			}
		}
		attachedSummary = strings.Join(names, ", ")
	}
	permissionMode, err := e.normalizedMessagePermission(ctx, th, in.PermissionMode)
	if err != nil {
		return Message{}, err
	}
	userMsg := Message{
		ID:              "msg-" + randomHex(4),
		Role:            "user",
		Text:            text,
		AttachedSummary: attachedSummary,
		PermissionMode:  permissionMode,
	}
	if in.Handoff != nil {
		userMsg.HandoffFrom = in.Handoff.From
		userMsg.HandoffTo = in.Handoff.To
	}
	for _, attachment := range attachments {
		if attachment.IsImage {
			userMsg.ImageFiles = append(userMsg.ImageFiles, attachment.Path)
		} else if attachment.Path != "" {
			userMsg.AttachmentFiles = append(userMsg.AttachmentFiles, attachment.Path)
		}
	}
	return userMsg, nil
}

// PromoteQueuedMessage moves one queued follow-up to the front without
// cancelling the active turn.
func (e *Engine) PromoteQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	idx := -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return false, nil
	}
	threadSnap := cloneThreadForRollback(th)
	if idx > 0 {
		item := th.queue[idx]
		th.queue = append([]queuedMessage{item}, append(th.queue[:idx], th.queue[idx+1:]...)...)
	}
	if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
		e.mu.Unlock()
		return false, err
	}
	e.mu.Unlock()
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return true, nil
}

// RemoveQueuedMessage deletes one queued follow-up without touching the
// transcript or active run.
func (e *Engine) RemoveQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	idx := -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return false, nil
	}
	threadSnap := cloneThreadForRollback(th)
	th.queue = append(th.queue[:idx], th.queue[idx+1:]...)
	if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
		e.mu.Unlock()
		return false, err
	}
	e.mu.Unlock()
	e.publishEvent("thread.queue", map[string]any{"thread_id": threadID})
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return true, nil
}

// SteerQueuedMessage delivers one queued prompt through the active handle's
// native steer path. It never cancels the active run on failure.
func (e *Engine) SteerQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	idx := -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return false, nil
	}
	if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
		e.mu.Unlock()
		return false, ErrWorktreeBusy
	}
	if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
		e.mu.Unlock()
		return false, ErrQuestionPending
	}
	item := th.queue[idx]
	active := e.activeRuns[threadID]
	var handle *agent.RunHandle
	if active != nil {
		handle = active.handle
	}
	allowSteer := true
	if raw := strings.TrimSpace(item.input.PermissionMode); raw != "" {
		want, normErr := e.normalizedMessagePermission(ctx, th, raw)
		if normErr != nil || want != th.PermissionMode {
			allowSteer = false
		}
	}
	if !allowSteer || active == nil || handle == nil || !handle.CanSteer() {
		e.mu.Unlock()
		return false, nil
	}
	prompt := item.message.Text
	if len(item.input.QuotedFiles) > 0 {
		prompt = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(item.input.QuotedFiles, ", "), prompt)
	}
	prompt, images, _ := AttachmentPrompt(prompt, item.attachments)
	e.mu.Unlock()
	if !handle.Steer(prompt, images) {
		return false, nil
	}
	e.mu.Lock()
	th = e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	if e.activeRuns[threadID] != active {
		e.mu.Unlock()
		return false, nil
	}
	idx = -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return true, nil
	}
	threadSnap := cloneThreadForRollback(th)
	activeSnap := *active
	th.queue = append(th.queue[:idx], th.queue[idx+1:]...)
	now := time.Now().UTC()
	if n := len(th.Messages); n > 0 && th.Messages[n-1].Role == "assistant" {
		th.Messages[n-1].IsStreaming = false
	}
	assistantID := "msg-" + randomHex(4)
	th.Messages = append(th.Messages, item.message, Message{
		ID: assistantID, Role: "assistant", IsStreaming: true,
	})
	th.Status = "running"
	th.Snippet = "工作中…"
	th.UpdatedAt = now
	active.messageID = assistantID
	active.stream = agent.TurnStream{}
	active.userMsg = item.message
	active.input = item.input
	active.attachments = item.attachments
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		if cur := e.activeRuns[threadID]; cur == active {
			*cur = activeSnap
		}
		e.mu.Unlock()
		return false, err
	}
	e.bumpTailMessageRevisionsLocked(threadID, th, 3)
	e.mu.Unlock()
	e.deltas.flushThread(threadID)
	e.publishEvent("message.created", map[string]any{"thread_id": threadID, "message": item.message})
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return true, nil
}

// SendQueuedMessage sends one queued prompt immediately: native steering is
// attempted first when allowed, otherwise the active turn is interrupted and
// the queued prompt starts a fresh turn.
func (e *Engine) SendQueuedMessage(ctx context.Context, threadID, messageID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	idx := -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return false, nil
	}
	if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
		e.mu.Unlock()
		return false, ErrWorktreeBusy
	}
	if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
		e.mu.Unlock()
		return false, ErrQuestionPending
	}
	steer := e.onQueueSteer
	e.mu.Unlock()
	if steer != nil && steer(ctx, threadID, messageID) {
		e.mu.Lock()
		if th = e.findThreadLocked(threadID); th != nil {
			threadSnap := cloneThreadForRollback(th)
			th.queue = slices.DeleteFunc(th.queue, func(q queuedMessage) bool { return q.message.ID == messageID })
			if err := e.commitThreadLocked(th, threadSnap, false); err != nil {
				e.mu.Unlock()
				return false, err
			}
		}
		e.mu.Unlock()
		e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
		return true, nil
	}
	e.mu.Lock()
	th = e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return false, ErrThreadNotFound
	}
	idx = -1
	for i, q := range th.queue {
		if q.message.ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return false, nil
	}
	item := th.queue[idx]
	queueSnap := cloneThreadForRollback(th)
	th.queue = append(th.queue[:idx], th.queue[idx+1:]...)
	active := e.activeRuns[threadID]
	var handle *agent.RunHandle
	if active != nil {
		handle = active.handle
	}
	// A queued prompt with a different permission mode must start a fresh turn.
	allowSteer := true
	if raw := strings.TrimSpace(item.input.PermissionMode); raw != "" {
		want, normErr := e.normalizedMessagePermission(ctx, th, raw)
		if normErr != nil || want != th.PermissionMode {
			allowSteer = false
		}
	}
	if err := e.commitThreadLocked(th, queueSnap, false); err != nil {
		e.mu.Unlock()
		return false, err
	}
	// Try native live steering before cancelling the active turn.
	if allowSteer && handle != nil {
		prompt := item.message.Text
		if len(item.input.QuotedFiles) > 0 {
			prompt = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(item.input.QuotedFiles, ", "), prompt)
		}
		prompt, images, _ := AttachmentPrompt(prompt, item.attachments)
		e.mu.Unlock()
		if handle.Steer(prompt, images) {
			e.mu.Lock()
			if th = e.findThreadLocked(threadID); th != nil {
				threadSnap := cloneThreadForRollback(th)
				var activeSnap *activeRun
				if cur := e.activeRuns[threadID]; cur == active {
					cp := *cur
					activeSnap = &cp
				}
				now := time.Now().UTC()
				if n := len(th.Messages); n > 0 && th.Messages[n-1].Role == "assistant" {
					th.Messages[n-1].IsStreaming = false
				}
				assistantID := "msg-" + randomHex(4)
				th.Messages = append(th.Messages, item.message, Message{
					ID: assistantID, Role: "assistant", IsStreaming: true,
				})
				th.Status = "running"
				th.Snippet = "工作中…"
				th.UpdatedAt = now
				if cur := e.activeRuns[threadID]; cur == active {
					cur.messageID = assistantID
					cur.stream = agent.TurnStream{}
					cur.userMsg = item.message
					cur.input = item.input
					cur.attachments = item.attachments
				}
				if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
					if activeSnap != nil {
						if cur := e.activeRuns[threadID]; cur == active {
							*cur = *activeSnap
						}
					}
					e.mu.Unlock()
					return false, err
				}
				e.bumpTailMessageRevisionsLocked(threadID, th, 3)
			}
			e.mu.Unlock()
			e.deltas.flushThread(threadID)
			e.publishEvent("message.created", map[string]any{"thread_id": threadID, "message": item.message})
			e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
			return true, nil
		}
		e.mu.Lock()
		th = e.findThreadLocked(threadID)
		if th == nil {
			e.mu.Unlock()
			return false, ErrThreadNotFound
		}
		active = e.activeRuns[threadID]
	}
	preCancelSnap := cloneThreadForRollback(th)
	cancelMsgID := ""
	if active != nil {
		delete(e.activeRuns, threadID)
		th.Status = "ready"
		if len(th.Messages) > 0 {
			last := &th.Messages[len(th.Messages)-1]
			last.IsStreaming = false
			removed := slices.Clone(last.Questions)
			cancelPendingQuestions(removed)
			last.Questions = nil
			if len(removed) > 0 {
				appendSkippedQuestions(last, removed)
			}
			cancelMsgID = last.ID
		}
	} else if len(th.Messages) > 0 {
		if last := &th.Messages[len(th.Messages)-1]; last.IsStreaming {
			last.IsStreaming = false
			removed := slices.Clone(last.Questions)
			cancelPendingQuestions(removed)
			last.Questions = nil
			if len(removed) > 0 {
				appendSkippedQuestions(last, removed)
			}
			cancelMsgID = last.ID
		}
	}
	startErr := e.startTurnLocked(ctx, th, item.message, item.input, item.attachments, false, &preCancelSnap)
	if startErr != nil {
		var pf persistFailure
		if errors.As(startErr, &pf) {
			if active != nil {
				e.mu.Lock()
				e.activeRuns[threadID] = active
				e.mu.Unlock()
			}
			return false, startErr
		}
		if active != nil {
			active.stop()
		}
		e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
		return true, startErr
	}
	if active != nil {
		active.stop()
	}
	if cancelMsgID != "" {
		e.bumpMessageRevision(threadID, cancelMsgID)
	}
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return true, nil
}
