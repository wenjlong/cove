package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
)

// RunJournal keeps ownership of the provider process independent of the current
// workspace reader. Cancelling Watch must never cancel the provider turn.
type RunJournal interface {
	Submit(context.Context, string, JournalRunRequest) error
	ReadRun(context.Context, string, *config.SavedAgentRun, func(JournalEvent)) error
	Action(context.Context, string, JournalAction) error
	Acknowledge(string)
}

// RunJournalRouting optionally lets a host journal decline new turns while
// still owning recovery of persisted background runs. A journal that does not
// implement this interface accepts every new turn.
type RunJournalRouting interface {
	AcceptsNewTurns() bool
}

func journalForNewTurns(j RunJournal) RunJournal {
	if j == nil {
		return nil
	}
	if routing, ok := j.(RunJournalRouting); ok && !routing.AcceptsNewTurns() {
		return nil
	}
	return j
}

// JournalEvent is one frame of a background run's replayable agent stream.
type JournalEvent struct {
	Agent              *harness.LegacyEvent           `json:"agent,omitempty"`
	ApprovalID         string                         `json:"approval_id,omitempty"`
	Decision           harness.LegacyApprovalDecision `json:"decision,omitempty"`
	QuestionID         string                         `json:"question_id,omitempty"`
	Answers            []harness.QuestionAnswer       `json:"answers,omitempty"`
	QuestionReply      bool                           `json:"question_reply,omitempty"`
	StructuredQuestion bool                           `json:"structured_question,omitempty"`
	Steered            *JournalSteer                  `json:"steered,omitempty"`
	Baseline           *JournalDiffBaseline           `json:"baseline,omitempty"`
}

type JournalDiffBaseline struct {
	Head        string
	ReflogCount int
	StartedAt   time.Time
	Snap        map[string]string
	Valid       bool
}

type JournalSteer struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// JournalAction controls a run owned by the desktop's local serve process.
type JournalAction struct {
	StopTask   string                         `json:"stop_task,omitempty"`
	ApprovalID string                         `json:"approval_id,omitempty"`
	Decision   harness.LegacyApprovalDecision `json:"decision,omitempty"`
	QuestionID string                         `json:"question_id,omitempty"`
	Answers    []harness.QuestionAnswer       `json:"answers,omitempty"`
	Answer     string                         `json:"answer,omitempty"`
	Cancel     bool                           `json:"cancel,omitempty"`
	Prompt     string                         `json:"prompt,omitempty"`
	Images     []string                       `json:"images,omitempty"`
	Steer      *JournalSteer                  `json:"steer,omitempty"`
}

func newJournalRun(req JournalRunRequest, started time.Time) *config.SavedAgentRun {
	data, _ := json.Marshal(req)
	return &config.SavedAgentRun{ID: randomHex(16), StartedAt: started, Request: data}
}

func setJournalRunRequest(saved *config.SavedAgentRun, req JournalRunRequest) {
	if saved == nil {
		return
	}
	if data, err := json.Marshal(req); err == nil {
		saved.Request = data
	}
}

func (e *Engine) resumeJournals() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	journal := e.journal
	if journal == nil {
		return
	}
	for _, th := range e.threads {
		if th == nil || e.activeRuns[th.ID] != nil {
			continue
		}
		for i, m := range th.Messages {
			if m.saved == nil || m.saved.BackgroundRun == nil {
				continue
			}
			// Replay replaces the incomplete transcript prefix, including any replies
			// inserted by steering. No second provider process is started on attach.
			pending := m.saved.BackgroundRun
			th.Messages = th.Messages[:i+1]
			th.Messages[i] = Message{ID: m.ID, Role: "assistant", IsStreaming: true}
			ctx, cancel := context.WithCancel(context.Background())
			run := &activeRun{journal: pending, journalRunner: journal, messageID: m.ID, startedAt: pending.StartedAt, cancel: cancel}
			th.Status = "running"
			e.activeRuns[th.ID] = run
			e.bgWG.Add(1)
			e.attachReader(ctx, th.ID, run, journal)
			break
		}
	}
}

func (e *Engine) watchJournal(ctx context.Context, threadID string, run *activeRun) {
	e.mu.Lock()
	if e.activeRuns[threadID] != run {
		closed := e.closed
		journal := run.journalRunner
		id := ""
		if run.journal != nil {
			id = run.journal.ID
		}
		e.mu.Unlock()
		// Cancellation may win while the private start request is in flight.
		if !closed && journal != nil && id != "" {
			_ = journal.Action(context.Background(), id, JournalAction{Cancel: true})
		}
		run.cancel()
		e.bgWG.Done()
		return
	}
	journal := run.journalRunner
	e.attachReader(ctx, threadID, run, journal)
	e.mu.Unlock()
}

func (e *Engine) attachReader(ctx context.Context, threadID string, run *activeRun, journal RunJournal) {
	done := make(chan struct{})
	id := run.journal.ID
	action := func(a JournalAction) bool {
		if journal == nil || ctx.Err() != nil {
			return false
		}
		return journal.Action(ctx, id, a) == nil
	}
	run.journalHandle = &journalRunHandle{
		cancel: func() {
			if journal != nil {
				_ = journal.Action(context.Background(), id, JournalAction{Cancel: true})
			}
		},
		resolveApproval: func(key string, decision harness.LegacyApprovalDecision) bool {
			return action(JournalAction{ApprovalID: key, Decision: decision})
		},
		resolveUserInput: func(key, text string) bool {
			return action(JournalAction{QuestionID: key, Answer: text})
		},
		steer: func(prompt string, images []string) bool {
			if strings.TrimSpace(prompt) == "" {
				return false
			}
			return action(JournalAction{
				Steer:  &JournalSteer{ID: "steer-" + randomHex(8), Text: prompt},
				Prompt: prompt,
				Images: slices.Clone(images),
			})
		},
		canSteer: func() bool {
			return journal != nil && ctx.Err() == nil
		},
		stopTask: func(taskID string) bool {
			return taskID != "" && action(JournalAction{StopTask: taskID})
		},
	}
	go func() {
		defer e.bgWG.Done()
		defer run.cancel()
		defer close(done)
		if journal == nil {
			e.mu.RLock()
			messageID := run.messageID
			e.mu.RUnlock()
			e.applyTurnBeginError(threadID, messageID, errors.New("run journal unavailable"))
			e.finishTurn(threadID, run)
			return
		}
		err := journal.ReadRun(ctx, threadID, run.journal, func(frame JournalEvent) {
			if frame.Agent != nil {
				ev := *frame.Agent
				if frame.StructuredQuestion {
					questionID := ev.QuestionID
					responder := journalQuestion(func(answers []harness.QuestionAnswer) bool {
						return action(JournalAction{QuestionID: questionID, Answers: answers})
					})
					e.mu.Lock()
					if run.journalQuestions == nil {
						run.journalQuestions = map[string]harness.QuestionResponder{}
					}
					run.journalQuestions[questionID] = responder
					e.mu.Unlock()
				}
				e.mu.RLock()
				messageID := run.messageID
				threadProvider := ""
				if cur := e.findThreadLocked(threadID); cur != nil {
					threadProvider = cur.Provider
				}
				e.mu.RUnlock()
				adapterID := harness.ID(threadProvider)
				if resolved, resolveErr := e.resolveHarness(threadProvider); resolveErr == nil {
					adapterID = resolved.ID()
				}
				switch ev.Kind {
				case harness.LegacyEventError:
					e.applyJournalLegacyError(threadID, messageID, ev.Err, ev.Outcome)
				case harness.LegacyEventDone:
					e.applyJournalLegacyDone(threadID, messageID, run, ev)
				case harness.LegacyEventTurnCompleted:
				default:
					if converted := legacyEventToHarness(adapterID, ev); converted != nil {
						e.applyEngineEvent(threadID, messageID, converted)
					}
				}
			} else if frame.ApprovalID != "" || frame.QuestionID != "" || frame.Steered != nil {
				e.applyJournalUpdate(threadID, run, frame)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			e.mu.RLock()
			messageID := run.messageID
			e.mu.RUnlock()
			e.applyJournalLegacyError(threadID, messageID, err.Error(), harness.TurnFailed)
		}
		e.finishTurn(threadID, run)
	}()
}

func (e *Engine) applyJournalLegacyError(threadID, messageID, errText string, outcome harness.TurnOutcome) {
	e.mu.Lock()
	if e.activeRuns[threadID] == nil || e.activeRuns[threadID].messageID != messageID {
		e.mu.Unlock()
		return
	}
	run := e.activeRuns[threadID]
	th := e.findThreadLocked(threadID)
	if th == nil || len(th.Messages) == 0 {
		e.mu.Unlock()
		return
	}
	msg := &th.Messages[len(th.Messages)-1]
	mapped := legacyTurnOutcomeCompat(outcome)
	if mapped != "" {
		run.outcome = mapped
	} else if run.outcome == "" {
		run.outcome = harness.OutcomeFailed
	}
	errText = strings.TrimSpace(errText)
	if errText != "" {
		run.errText = errText
		msg.Outcome = string(run.outcome)
		msg.IsStreaming = false
		removedQuestions := slices.Clone(msg.Questions)
		cancelPendingQuestions(removedQuestions)
		msg.Questions = nil
		if len(removedQuestions) > 0 {
			e.recordSkippedQuestionsLocked(threadID, msg, removedQuestions)
		}
		if msg.Text != "" {
			msg.Text += "\n\n"
		}
		msg.Text += "Error: " + errText
		th.Status = "ready"
		th.Snippet = "执行失败: " + truncate(errText, 48)
		th.UpdatedAt = time.Now().UTC()
		e.bumpMessageRevision(threadID, messageID)
		e.mu.Unlock()
		e.deltas.flushThread(threadID)
		e.publishEvent("thread.error", map[string]any{"thread_id": threadID, "message_id": messageID, "error": errText})
		return
	}
	msg.Outcome = string(run.outcome)
	e.mu.Unlock()
}

func (e *Engine) applyJournalLegacyDone(threadID, messageID string, run *activeRun, ev harness.LegacyEvent) {
	e.mu.Lock()
	if e.activeRuns[threadID] != run || run.messageID != messageID {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	if th == nil || len(th.Messages) == 0 {
		e.mu.Unlock()
		return
	}
	mapped := legacyTurnOutcomeCompat(ev.Outcome)
	if mapped != "" || run.outcome == "" {
		run.outcome = mapped
	}
	if strings.TrimSpace(ev.Text) != "" {
		run.reason = strings.TrimSpace(ev.Text)
	}
	th.Messages[len(th.Messages)-1].Outcome = string(run.outcome)
	e.mu.Unlock()
}

type journalRunHandle struct {
	cancel           func()
	resolveApproval  func(string, harness.LegacyApprovalDecision) bool
	resolveUserInput func(string, string) bool
	steer            func(string, []string) bool
	canSteer         func() bool
	stopTask         func(string) bool
}

func (h *journalRunHandle) Cancel() {
	if h != nil && h.cancel != nil {
		h.cancel()
	}
}

func (h *journalRunHandle) ResolveApproval(id string, decision harness.LegacyApprovalDecision) bool {
	return h != nil && h.resolveApproval != nil && h.resolveApproval(id, decision)
}

func (h *journalRunHandle) ResolveUserInput(id, answer string) bool {
	return h != nil && h.resolveUserInput != nil && h.resolveUserInput(id, answer)
}

func (h *journalRunHandle) Steer(prompt string, images []string) bool {
	return h != nil && h.steer != nil && h.steer(prompt, images)
}

func (h *journalRunHandle) CanSteer() bool {
	return h != nil && h.steer != nil && (h.canSteer == nil || h.canSteer())
}

func (h *journalRunHandle) StopTask(id string) bool {
	return id != "" && h != nil && h.stopTask != nil && h.stopTask(id)
}

type journalQuestion func([]harness.QuestionAnswer) bool

func (q journalQuestion) Pending() bool                         { return true }
func (q journalQuestion) Reply(a []harness.QuestionAnswer) bool { return q(a) }

func (e *Engine) applyJournalUpdate(threadID string, run *activeRun, frame JournalEvent) {
	type publishedEvent struct {
		kind    string
		payload any
	}
	var (
		events       []publishedEvent
		notifier     Notifier
		thSnap       *Thread
		runCount     int
		pendCount    int
		statusChange bool
	)
	e.mu.Lock()
	if e.activeRuns[threadID] != run {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return
	}
	threadSnap := cloneThreadForRollback(th)
	var bumpedMessageIDs []string
	beforeStatus := th.Status
	if frame.Steered != nil {
		// Engine.SteerQueuedMessage/SendQueuedMessage already appended the user
		// and assistant messages before sending the journal action. The service's
		// Steered frame is an acknowledgement, not a second transcript write.
		e.mu.Unlock()
		return
	}
	changed := false
	if frame.ApprovalID != "" {
		decision := "approved"
		switch frame.Decision {
		case harness.LegacyApprovalDeny:
			decision = "denied"
		case harness.LegacyApprovalAllowAlways:
			decision = "always_allowed"
		}
		for _, a := range e.approvals {
			if a.ThreadID != threadID || (a.ID != frame.ApprovalID && a.HookApprovalID != frame.ApprovalID) {
				continue
			}
			if a.Decision == "" {
				a.Decision = decision
				var msg *Message
				for i := range th.Messages {
					if th.Messages[i].ID == a.MessageID {
						msg = &th.Messages[i]
						break
					}
				}
				if msg == nil && len(th.Messages) > 0 {
					msg = &th.Messages[len(th.Messages)-1]
				}
				if msg != nil {
					msg.Approvals = append(msg.Approvals, config.SavedApproval{
						ToolID: a.ToolID, Headline: a.Command, Decision: decision,
					})
					outcome := "approved"
					if decision == "denied" {
						outcome = "denied"
					}
					for i := range msg.Tools {
						tool := &msg.Tools[i]
						if a.ToolID != "" && tool.ID == a.ToolID ||
							a.ToolID == "" && a.Command != "" && (tool.Command == a.Command || tool.Label == a.Command) {
							tool.Approval = outcome
						}
					}
					bumpedMessageIDs = append(bumpedMessageIDs, msg.ID)
				}
				changed = true
				apCopy := *a
				events = append(events, publishedEvent{"approval.resolved", apCopy})
			}
			break
		}
	}
	if frame.QuestionID != "" {
		cancel := !frame.QuestionReply
		answers := frame.Answers
		if cancel {
			answers = nil
		}
		for i := range th.Messages {
			m := &th.Messages[i]
			idx := slices.IndexFunc(m.Questions, func(q Questionnaire) bool {
				return q.runnerID == frame.QuestionID || q.ID == frame.QuestionID
			})
			if idx < 0 {
				continue
			}
			q := m.Questions[idx]
			m.Questions = slices.Delete(slices.Clone(m.Questions), idx, idx+1)
			m.QuestionHistory = append(m.QuestionHistory, questionHistoryEntry(q, answers, cancel))
			bumpedMessageIDs = append(bumpedMessageIDs, m.ID)
			changed = true
			events = append(events, publishedEvent{"question.resolved", map[string]string{"thread_id": threadID}})
			break
		}
	}
	pending := e.hasPendingApprovalLocked(threadID)
	for i := range th.Messages {
		if th.Messages[i].hasPendingQuestion() {
			pending = true
			break
		}
	}
	if !pending && th.Status == "waiting" {
		th.Status = "running"
		changed = true
	}
	if changed {
		th.UpdatedAt = time.Now().UTC()
		if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
			e.mu.Unlock()
			return
		}
		for _, id := range bumpedMessageIDs {
			e.bumpMessageRevision(threadID, id)
		}
		snap := cloneThread(th, false)
		thSnap = &snap
		runCount, pendCount = e.countsLocked()
		notifier = e.notifier
		statusChange = beforeStatus != th.Status
		if statusChange {
			events = append(events, publishedEvent{"thread.status", map[string]any{
				"thread_id": thSnap.ID,
				"status":    thSnap.Status,
				"snippet":   thSnap.Snippet,
			}})
		}
	}
	e.mu.Unlock()
	for _, ev := range events {
		e.publishEvent(ev.kind, ev.payload)
	}
	if thSnap != nil && notifier != nil {
		notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
	}
}
