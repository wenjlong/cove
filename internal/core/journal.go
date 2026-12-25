package core

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
)

// RunJournal keeps ownership of the provider process independent of the current
// workspace reader. Cancelling Watch must never cancel the provider turn.
type RunJournal interface {
	Submit(context.Context, string, agent.RunRequest) error
	ReadRun(context.Context, string, *config.SavedAgentRun, func(JournalEvent)) error
	Action(context.Context, string, JournalAction) error
	Acknowledge(string)
}

// JournalEvent is one frame of a background run's replayable agent stream.
type JournalEvent struct {
	Agent              *agent.Event           `json:"agent,omitempty"`
	ApprovalID         string                 `json:"approval_id,omitempty"`
	Decision           agent.ApprovalDecision `json:"decision,omitempty"`
	QuestionID         string                 `json:"question_id,omitempty"`
	Answers            []agent.QuestionAnswer `json:"answers,omitempty"`
	QuestionReply      bool                   `json:"question_reply,omitempty"`
	StructuredQuestion bool                   `json:"structured_question,omitempty"`
	Steered            *JournalSteer          `json:"steered,omitempty"`
	Baseline           *JournalDiffBaseline   `json:"baseline,omitempty"`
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
	StopTask   string                 `json:"stop_task,omitempty"`
	ApprovalID string                 `json:"approval_id,omitempty"`
	Decision   agent.ApprovalDecision `json:"decision,omitempty"`
	QuestionID string                 `json:"question_id,omitempty"`
	Answers    []agent.QuestionAnswer `json:"answers,omitempty"`
	Answer     string                 `json:"answer,omitempty"`
	Cancel     bool                   `json:"cancel,omitempty"`
	Prompt     string                 `json:"prompt,omitempty"`
	Images     []string               `json:"images,omitempty"`
	Steer      *JournalSteer          `json:"steer,omitempty"`
}

func newJournalRun(req agent.RunRequest, started time.Time) *config.SavedAgentRun {
	data, _ := json.Marshal(req)
	return &config.SavedAgentRun{ID: randomHex(16), StartedAt: started, Request: data}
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
		e.mu.Unlock()
		// Cancellation may win while the private start request is in flight.
		if !closed && journal != nil {
			_ = journal.Action(context.Background(), run.journal.ID, JournalAction{Cancel: true})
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
		return journal != nil && journal.Action(ctx, id, a) == nil
	}
	run.handle = agent.NewInteractiveRunHandle(func() {
		if journal != nil {
			_ = journal.Action(context.Background(), id, JournalAction{Cancel: true})
		}
	}, done, func(key string, decision agent.ApprovalDecision) bool {
		return action(JournalAction{ApprovalID: key, Decision: decision})
	}).WithUserInputResolver(func(key, text string) bool {
		return action(JournalAction{QuestionID: key, Answer: text})
	})
	go func() {
		defer e.bgWG.Done()
		defer run.cancel()
		defer close(done)
		if journal == nil {
			e.applyAgentEvent(threadID, run.messageID, agent.Event{Kind: agent.EventError, Err: "run journal unavailable"})
			e.finishTurn(threadID, run)
			return
		}
		err := journal.ReadRun(ctx, threadID, run.journal, func(frame JournalEvent) {
			if frame.Agent != nil {
				ev := *frame.Agent
				if frame.StructuredQuestion {
					ev.QuestionRequest = journalQuestion(func(answers []agent.QuestionAnswer) bool {
						return action(JournalAction{QuestionID: ev.QuestionID, Answers: answers})
					})
				}
				e.applyAgentEvent(threadID, run.messageID, ev)
			} else if frame.ApprovalID != "" || frame.QuestionID != "" || frame.Steered != nil {
				e.applyJournalUpdate(threadID, run, frame)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			e.applyAgentEvent(threadID, run.messageID, agent.Event{Kind: agent.EventError, Err: err.Error()})
		}
		e.finishTurn(threadID, run)
	}()
}

type journalQuestion func([]agent.QuestionAnswer) bool

func (q journalQuestion) Pending() bool                       { return true }
func (q journalQuestion) Reply(a []agent.QuestionAnswer) bool { return q(a) }

func (e *Engine) applyJournalUpdate(threadID string, run *activeRun, frame JournalEvent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.activeRuns[threadID] != run {
		return
	}
	th := e.findThreadLocked(threadID)
	if steer := frame.Steered; steer != nil {
		th.Messages[len(th.Messages)-1].IsStreaming = false
		th.Messages = append(th.Messages, Message{ID: "msg-u-" + steer.ID, Role: "user", Text: steer.Text}, Message{ID: "msg-a-" + steer.ID, Role: "assistant", IsStreaming: true})
		run.stream.Reset()
		return
	}
	if frame.ApprovalID != "" {
		for _, a := range e.approvals {
			if a.ID == frame.ApprovalID && a.ThreadID == threadID {
				a.Decision = "approved"
				if frame.Decision == agent.ApprovalDeny {
					a.Decision = "denied"
				} else if frame.Decision == agent.ApprovalAllowAlways {
					a.Decision = "always_allowed"
				}
			}
		}
	}
	pending := e.hasPendingApprovalLocked(threadID)
	for i := range th.Messages {
		m := &th.Messages[i]
		if frame.QuestionID != "" {
			var removed []Questionnaire
			m.Questions = slices.DeleteFunc(m.Questions, func(q Questionnaire) bool {
				if q.runnerID == frame.QuestionID {
					removed = append(removed, q)
					return true
				}
				return false
			})
			e.recordSkippedQuestionsLocked(threadID, m, removed)
		}
		pending = pending || m.hasPendingQuestion()
	}
	if !pending && th.Status == "waiting" {
		th.Status = "running"
	}
}
