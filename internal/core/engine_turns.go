package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
)

type queuedMessage struct {
	message     Message
	input       SendMessageInput
	attachments []StagedAttachment
}

type activeRun struct {
	journal          *config.SavedAgentRun
	journalRunner    RunJournal
	journalHandle    *journalRunHandle
	journalQuestions map[string]harness.QuestionResponder
	messageID        string
	cancel           context.CancelFunc
	adapter          harness.Adapter
	run              harness.Run // Set under Engine.mu while this run still owns the thread.
	outcome          harness.Outcome
	errText          string
	reason           string
	startedAt        time.Time
	stream           harness.TurnStream
	afterTurn        func()
	input            SendMessageInput
	userMsg          Message
	attachments      []StagedAttachment
	forkSession      bool
}

func (r *activeRun) stop() {
	if r != nil {
		if r.cancel != nil {
			r.cancel()
		}
		if r.run != nil {
			r.run.Cancel()
		}
		if r.journalHandle != nil {
			r.journalHandle.Cancel()
		}
	}
}

func (r *activeRun) steer(prompt string, attachments []harness.Attachment) bool {
	if r == nil {
		return false
	}
	if r.run != nil {
		return r.run.Steer(prompt, attachments)
	}
	if r.journalHandle != nil {
		_, images, ok := journalSteerInput(prompt, attachments)
		if !ok {
			return false
		}
		return r.journalHandle.Steer(prompt, images)
	}
	return false
}

func (r *activeRun) canSteer() bool {
	if r == nil {
		return false
	}
	if r.run != nil {
		return true
	}
	return r.journalHandle != nil && r.journalHandle.CanSteer()
}

func (r *activeRun) stopTask(taskID string) bool {
	if r == nil || taskID == "" {
		return false
	}
	if r.run != nil {
		return r.run.StopTask(taskID)
	}
	if r.journalHandle != nil {
		return r.journalHandle.StopTask(taskID)
	}
	return false
}

// SendMessage appends a user turn and starts a streaming agent run in the background.
func (e *Engine) SendMessage(ctx context.Context, threadID string, in SendMessageInput) (Message, error) {
	return e.sendMessage(ctx, threadID, in, "", AnswerQuestionInput{})
}

func (e *Engine) sendMessage(ctx context.Context, threadID string, in SendMessageInput, questionID string, answer AnswerQuestionInput) (Message, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" && questionID == "" && len(in.Attachments) == 0 && len(in.LocalAttachments) == 0 {
		return Message{}, errors.New("message text is required")
	}

	root := AttachmentCacheDir()
	e.mu.RLock()
	if e.attachmentCacheDir != "" {
		root = e.attachmentCacheDir
	} else if e.prefsPath != "" {
		root = filepath.Join(filepath.Dir(e.prefsPath), "attachments")
	}
	e.mu.RUnlock()
	var (
		attachments []StagedAttachment
		cleanup     = func() {}
		err         error
	)
	if len(in.LocalAttachments) > 0 {
		attachments = append(attachments, in.LocalAttachments...)
	}
	if len(in.Attachments) > 0 {
		staged, stagedCleanup, stageErr := StageAttachments(root, in.Attachments)
		if stageErr != nil {
			return Message{}, stageErr
		}
		attachments = append(attachments, staged...)
		prevCleanup := cleanup
		cleanup = func() {
			prevCleanup()
			if stagedCleanup != nil {
				stagedCleanup()
			}
		}
	}
	accepted := false
	defer func() {
		if !accepted {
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
	threadSnap := cloneThreadForRollback(th)
	transcriptChanged := false
	var bumpedMessageIDs []string
	resolvedQuestion := false
	var asyncInteraction *Questionnaire
	if isAsyncQuestionID(questionID) && len(th.Messages) > 0 {
		answered := false
		answeredMessageID := ""
		for mi := len(th.Messages) - 1; mi >= 0; mi-- {
			replyText, resolvedQ, qErr := th.Messages[mi].takeAsyncAnswer(questionID, answer)
			if qErr == ErrQuestionClosed {
				continue
			}
			err = qErr
			answered = true
			answeredMessageID = th.Messages[mi].ID
			if qErr == nil {
				text = replyText
				th.Messages[mi].QuestionHistory = append(th.Messages[mi].QuestionHistory,
					questionHistoryEntry(resolvedQ, answer.Answers, answer.Cancel))
				if resolvedQ.interactionAdapter != nil && resolvedQ.interactionRef != nil {
					copied := resolvedQ
					asyncInteraction = &copied
				}
			}
			break
		}
		if !answered {
			err = ErrQuestionClosed
		}
		if err != nil {
			e.mu.Unlock()
			return Message{}, err
		}
		transcriptChanged = true
		bumpedMessageIDs = append(bumpedMessageIDs, answeredMessageID)
		if answer.Cancel {
			if commitErr := e.commitThreadLocked(th, threadSnap, true); commitErr != nil {
				e.mu.Unlock()
				return Message{}, commitErr
			}
			e.bumpMessageRevision(threadID, answeredMessageID)
			e.mu.Unlock()
			resolveQuestionInteraction(asyncInteraction, answer)
			e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
			return Message{}, nil
		}
		resolvedQuestion = true
	} else if questionID != "" {
		message, ok := textQuestionMessage(th)
		if !ok || e.activeRuns[threadID] != nil || message.Questions[0].ID != questionID {
			e.mu.Unlock()
			return Message{}, ErrQuestionClosed
		}
		question := message.Questions[0]
		if !answer.Validate(question.Items, false) {
			e.mu.Unlock()
			return Message{}, ErrQuestionAnswer
		}
		text = formatQuestionReply(question.Items, answer.Answers, e.localizeLocked("chat.questionOther"))
		realLast := &th.Messages[len(th.Messages)-1]
		realLast.QuestionHistory = append(realLast.QuestionHistory,
			questionHistoryEntry(question, answer.Answers, false))
		transcriptChanged = true
		bumpedMessageIDs = append(bumpedMessageIDs, realLast.ID)
		resolvedQuestion = true
	} else if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
		e.mu.Unlock()
		return Message{}, ErrQuestionPending
	}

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
	var normalizedPermission harness.PermissionModeID
	if strings.TrimSpace(in.PermissionMode) != "" {
		adapter, resolveErr := resolveHarnessFromRegistry(e.harnesses, th.Provider)
		if resolveErr != nil {
			e.mu.Unlock()
			return Message{}, resolveErr
		}
		mode, normErr := e.normalizePermissionInput(ctx, adapter, harness.CatalogScope{WorkspaceDir: th.WorktreePath}, in.PermissionMode)
		if normErr != nil {
			e.mu.Unlock()
			return Message{}, normErr
		}
		normalizedPermission = mode
	}
	userMsg := Message{
		ID:              "msg-" + randomHex(4),
		Role:            "user",
		Text:            text,
		AttachedSummary: attachedSummary,
		PermissionMode:  normalizedPermission,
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
	// Keep only staged paths in the queue so accepted uploads survive the request.
	in.Attachments = nil
	if th.Unread {
		th.Unread = false
	}
	if e.activeRuns[threadID] != nil || th.Status == "running" {
		in.QuotedFiles = slices.Clone(in.QuotedFiles)
		th.queue = append(th.queue, queuedMessage{message: userMsg, input: in, attachments: attachments})
		if commitErr := e.commitThreadLocked(th, threadSnap, transcriptChanged); commitErr != nil {
			e.mu.Unlock()
			return Message{}, commitErr
		}
		accepted = true
		for _, id := range bumpedMessageIDs {
			e.bumpMessageRevision(threadID, id)
		}
		e.mu.Unlock()
		resolveQuestionInteraction(asyncInteraction, answer)
		if resolvedQuestion {
			e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
		}
		e.publishEvent("thread.queue", map[string]string{"thread_id": threadID})
		return userMsg, nil
	}
	accepted = true
	startErr := e.startTurnLocked(ctx, th, userMsg, in, attachments, resolvedQuestion, &threadSnap)
	resolveQuestionInteraction(asyncInteraction, answer)
	return userMsg, startErr
}

// startTurnLocked reserves the turn before releasing e.mu so concurrent sends queue behind it.
func (e *Engine) startTurnLocked(ctx context.Context, th *Thread, userMsg Message, in SendMessageInput, attachments []StagedAttachment, resolvedQuestion bool, rollback *Thread) error {
	newTurnJournal := journalForNewTurns(e.journal)
	adapter, err := e.resolveHarness(th.Provider)
	if err != nil {
		e.mu.Unlock()
		if resolvedQuestion {
			e.publishEvent("question.resolved", map[string]string{"thread_id": th.ID})
		}
		return err
	}
	threadSnap := cloneThreadForRollback(th)
	if rollback != nil {
		threadSnap = *rollback
	}
	threadID := th.ID
	assistantID := "msg-" + randomHex(4)
	assistantMsg := Message{
		ID:          assistantID,
		Role:        "assistant",
		IsStreaming: true,
	}
	// Optional questions stay actionable only on the latest reply.
	skippedQuestionMessageID := ""
	if n := len(th.Messages); n > 0 {
		if len(th.Messages[n-1].Questions) > 0 {
			removed := slices.Clone(th.Messages[n-1].Questions)
			th.Messages[n-1].Questions = nil
			appendSkippedQuestions(&th.Messages[n-1], removed)
			skippedQuestionMessageID = th.Messages[n-1].ID
			expired := slices.Clone(removed)
			go cancelQuestionInteractions(expired)
		}
	}
	th.Messages = append(th.Messages, userMsg, assistantMsg)
	th.Status = "running"
	th.Snippet = "工作中…"
	th.UpdatedAt = time.Now().UTC()

	if userMsg.PermissionMode != "" {
		th.PermissionMode = userMsg.PermissionMode
	}
	forkSession := th.ForkPending && strings.TrimSpace(th.SessionID) != ""
	if forkSession {
		th.ForkPending = false
	}
	req := e.buildTurnRequest(adapter, th, userMsg, in, attachments, forkSession)
	// Register the turn before BeginTurn, which may block or emit events synchronously.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	run := &activeRun{
		messageID: assistantID, cancel: cancel, startedAt: th.UpdatedAt,
		input: in, userMsg: userMsg, attachments: attachments, forkSession: forkSession,
	}
	if newTurnJournal != nil {
		legacyReq := e.journalRunRequest(adapter, req)
		run.journal = newJournalRun(legacyReq, run.startedAt)
		run.journalRunner = newTurnJournal
	} else {
		run.adapter = adapter
	}
	beforeTurn := e.beforeTurn
	e.activeRuns[threadID] = run
	e.bgWG.Add(1)

	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		if e.activeRuns[threadID] == run {
			delete(e.activeRuns, threadID)
		}
		e.bgWG.Done()
		cancel()
		e.mu.Unlock()
		return err
	}
	e.bumpMessageRevision(threadID, userMsg.ID)
	e.bumpMessageRevision(threadID, assistantID)
	if skippedQuestionMessageID != "" {
		e.bumpMessageRevision(threadID, skippedQuestionMessageID)
	}
	e.mu.Unlock()

	if resolvedQuestion {
		e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
	}
	e.publishEvent("message.added", map[string]any{
		"thread_id": threadID,
		"message":   userMsg,
	})
	e.publishEvent("thread.status", map[string]any{
		"thread_id": threadID,
		"status":    "running",
		"snippet":   "工作中…",
	})

	if run.journal != nil {
		if hook := e.onTurnStart; hook != nil && beforeTurn == nil {
			hook(threadID, assistantID, cloneTurnRequest(req))
		}
		journal := run.journalRunner
		journalID := run.journal.ID
		if journal == nil {
			e.applyTurnBeginError(threadID, assistantID, errors.New("run journal unavailable"))
			e.finishTurn(threadID, run)
			cancel()
			e.bgWG.Done()
			return nil
		}
		// Run the same pre-turn hook and baseline capture as foreground turns,
		// then persist the final decorated request before submitting it off the
		// engine/UI caller thread. Failures surface through the normal lifecycle.
		go func() {
			currentAdapter := adapter
			if beforeTurn != nil {
				preview := cloneTurnRequest(req)
				after := beforeTurn(runCtx, threadID, &preview)
				if after != nil {
					e.mu.Lock()
					if e.activeRuns[threadID] == run {
						run.afterTurn = after
					}
					e.mu.Unlock()
				}
				if runCtx.Err() != nil {
					e.finishTurn(threadID, run)
					cancel()
					e.bgWG.Done()
					return
				}
				e.mu.Lock()
				var persistErr error
				if cur := e.findThreadLocked(threadID); cur != nil {
					if resolved, resolveErr := e.resolveHarness(cur.Provider); resolveErr == nil {
						currentAdapter = resolved
					}
					req = e.buildTurnRequest(currentAdapter, cur, run.userMsg, run.input, run.attachments, run.forkSession)
					if e.activeRuns[threadID] == run && run.journal != nil {
						threadSnap := cloneThreadForRollback(cur)
						setJournalRunRequest(run.journal, e.journalRunRequest(currentAdapter, req))
						persistErr = e.commitThreadLocked(cur, threadSnap, true)
					}
				}
				e.mu.Unlock()
				if persistErr != nil {
					e.applyTurnBeginError(threadID, assistantID, persistErr)
					e.finishTurn(threadID, run)
					cancel()
					e.bgWG.Done()
					return
				}
			}
			if hook := e.onTurnStart; hook != nil && runCtx.Err() == nil {
				hook(threadID, assistantID, cloneTurnRequest(req))
			}
			if err := journal.Submit(runCtx, journalID, e.journalRunRequest(currentAdapter, req)); err != nil {
				e.applyTurnBeginError(threadID, assistantID, err)
				e.finishTurn(threadID, run)
				cancel()
				e.bgWG.Done()
				return
			}
			e.watchJournal(runCtx, threadID, run)
		}()
		return nil
	}
	launch := func(req harness.TurnRequest) error {
		if beforeTurn != nil {
			preview := cloneTurnRequest(req)
			after := beforeTurn(runCtx, threadID, &preview)
			if after != nil {
				e.mu.Lock()
				if e.activeRuns[threadID] == run {
					run.afterTurn = after
				}
				e.mu.Unlock()
			}
			if runCtx.Err() != nil {
				e.finishTurn(threadID, run)
				cancel()
				e.bgWG.Done()
				return runCtx.Err()
			}
			// Rebuild after side-effect hooks (for example TUI close) so the
			// Engine remains the only owner of request construction.
			e.mu.RLock()
			if cur := e.findThreadLocked(threadID); cur != nil {
				curAdapter := adapter
				if resolved, resolveErr := e.resolveHarness(cur.Provider); resolveErr == nil {
					curAdapter = resolved
				}
				req = e.buildTurnRequest(curAdapter, cur, run.userMsg, run.input, run.attachments, run.forkSession)
			}
			e.mu.RUnlock()
		}
		if hook := e.onTurnStart; hook != nil && runCtx.Err() == nil {
			hook(threadID, assistantID, cloneTurnRequest(req))
		}
		handle, err := adapter.BeginTurn(runCtx, req, func(ev harness.Event) {
			e.mu.RLock()
			messageID := ""
			if cur := e.activeRuns[threadID]; cur == run {
				messageID = cur.messageID
			}
			e.mu.RUnlock()
			if messageID != "" {
				e.applyEngineEvent(threadID, messageID, ev)
			}
		})
		if err != nil {
			defer e.bgWG.Done()
			defer cancel()
			if forkSession {
				e.mu.Lock()
				if cur := e.findThreadLocked(threadID); cur != nil && e.activeRuns[threadID] == run {
					cur.ForkPending = true
				}
				e.mu.Unlock()
			}
			e.applyTurnBeginError(threadID, assistantID, err)
			e.finishTurn(threadID, run)
			return err
		}

		e.mu.Lock()
		stillActive := e.activeRuns[threadID] == run
		if stillActive {
			run.run = handle
		}
		e.mu.Unlock()
		if !stillActive && handle != nil {
			handle.Cancel()
		}

		go func() {
			defer e.bgWG.Done()
			defer cancel()
			var completion harness.Completion
			if handle != nil {
				completion = <-handle.Done()
			} else {
				completion = harness.Completion{Outcome: harness.OutcomeFailed, Err: "harness returned nil run"}
			}
			e.applyCompletion(threadID, assistantID, run, completion)
			e.finishTurn(threadID, run)
		}()
		return nil
	}
	if beforeTurn != nil {
		go func() { _ = launch(req) }()
		return nil
	}
	return launch(req)
}

// HasActiveRun reports whether threadID currently has an active turn owned by this engine.
func (e *Engine) HasActiveRun(threadID string) bool {
	e.mu.RLock()
	_, ok := e.activeRuns[threadID]
	e.mu.RUnlock()
	return ok
}

// CancelThread terminates an active background agent run on threadID.
func (e *Engine) CancelThread(threadID string) error {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	run := e.activeRuns[threadID]
	messageID := ""
	if run != nil {
		messageID = run.messageID
	}
	threadSnap := cloneThreadForRollback(th)
	prevApprovals := cloneApprovalsForRollback(e.approvals)
	delete(e.activeRuns, threadID)
	th.Status = "ready"
	th.Snippet = "已取消运行"
	th.Tasks = nil
	th.UpdatedAt = time.Now().UTC()
	bumpedMessageIDs := []string{}
	var cancelledQuestions []Questionnaire
	if len(th.Messages) > 0 {
		message := &th.Messages[len(th.Messages)-1]
		message.IsStreaming = false
		removed := slices.Clone(message.Questions)
		cancelPendingQuestions(removed)
		cancelledQuestions = removed
		message.Questions = nil
		if len(removed) > 0 {
			appendSkippedQuestions(message, removed)
		}
		bumpedMessageIDs = append(bumpedMessageIDs, message.ID)
	}
	cleanupApprovals := e.clearPendingApprovalsLocked(func(ap *Approval) bool { return ap.ThreadID == threadID })
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		if run != nil {
			e.activeRuns[threadID] = run
		}
		e.approvals = prevApprovals
		e.mu.Unlock()
		return err
	}
	for _, id := range bumpedMessageIDs {
		e.bumpMessageRevision(threadID, id)
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	stopped := cloneThread(th, false)
	e.mu.Unlock()

	run.stop()
	rejectCleanupApprovals(cleanupApprovals)
	cancelQuestionInteractions(cancelledQuestions)
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.status", map[string]any{
		"thread_id": threadID,
		"status":    "ready",
		"snippet":   "已取消运行",
	})
	e.publishEvent("thread.finished", map[string]any{
		"thread_id": threadID,
		"status":    "ready",
		"snippet":   "已取消运行",
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(stopped, runCount, pendCount)
	}
	if messageID != "" && e.onTurnFinish != nil {
		e.onTurnFinish(threadID, messageID, harness.OutcomeCancelled)
	}
	return nil
}

// UpdateThread updates thread metadata, model/effort, permission mode, pin state,

func (e *Engine) releaseThreads(ctx context.Context, threadIDs []string, providers map[string]string) {
	if e == nil || e.harnesses == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, threadID := range threadIDs {
		provider := providers[threadID]
		if strings.TrimSpace(provider) == "" {
			continue
		}
		adapter, err := e.resolveHarness(provider)
		if err != nil || adapter == nil {
			continue
		}
		adapter.ReleaseThread(ctx, threadID)
	}
}

// ReleaseThread asks the thread's Harness adapter to release any pooled
// process/state bound to threadID (for example after closing a TUI worker).
func (e *Engine) ReleaseThread(threadID string) {
	if e == nil || threadID == "" {
		return
	}
	e.mu.RLock()
	provider := ""
	if th := e.findThreadLocked(threadID); th != nil {
		provider = th.Provider
	}
	e.mu.RUnlock()
	if provider == "" {
		return
	}
	e.releaseThreads(context.Background(), []string{threadID}, map[string]string{threadID: provider})
}
