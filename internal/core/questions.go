package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/harness"
)

var (
	ErrQuestionClosed  = errors.New("question is no longer awaiting an answer")
	ErrQuestionAnswer  = errors.New("invalid questionnaire answers")
	ErrQuestionPending = errors.New("answer or dismiss the current question before sending another message")
)

type Questionnaire struct {
	Async      bool                   `json:"async,omitempty"`
	ID         string                 `json:"id"`
	Items      []harness.QuestionItem `json:"items"`
	CanCancel  bool                   `json:"can_cancel"`
	BeforeText *string                `json:"before_text,omitempty"`
	AfterText  string                 `json:"after_text,omitempty"`
	// Echo and SourceEnd preserve the provider's masked question echo for host UI.
	Echo      string `json:"-"`
	SourceEnd int    `json:"-"`
	// RunnerID is the provider-specific request id used for live reverse RPCs.
	RunnerID string `json:"-"`
	// HasResponder reports whether the question is backed by a live responder.
	HasResponder bool `json:"-"`

	// Optional responder lets host-owned live questions unblock through Engine.AnswerQuestion.
	runnerID  string
	response  harness.QuestionResponder
	sourceEnd int

	interactionRef     *harness.InteractionRef
	interactionAdapter harness.Adapter
	runMessageID       string
}

// NewQuestionnaire builds a pending Questionnaire backed by an existing
// interactive QuestionResponder (for example, a desktop-owned turn).
func NewQuestionnaire(id string, items []harness.QuestionItem, responder harness.QuestionResponder) Questionnaire {
	q := Questionnaire{
		ID:        id,
		Items:     items,
		CanCancel: responder != nil,
		response:  responder,
	}
	if responder != nil {
		q.HasResponder = true
	}
	return q
}

// PresentTextQuestion adds presentation metadata without hiding the original
// Markdown questionnaire from older remote clients.
func (m *Message) PresentTextQuestion(prompt harness.QuestionPrompt) {
	m.Questions = []Questionnaire{{
		ID: m.ID + "-text", Items: prompt.Questions, BeforeText: &prompt.BeforeText,
		AfterText: prompt.AfterText, sourceEnd: prompt.EndOffset, SourceEnd: prompt.EndOffset,
	}}
}

func textQuestionMessage(thread *Thread) (Message, bool) {
	if thread.Status != "ready" || len(thread.Messages) == 0 {
		return Message{}, false
	}
	message := thread.Messages[len(thread.Messages)-1]
	if message.Role != "assistant" || message.IsStreaming {
		return Message{}, false
	}
	prompt, ok := harness.ExtractQuestionPrompt(message.Text)
	if !ok {
		return Message{}, false
	}
	message.PresentTextQuestion(*prompt)
	return message, true
}

type AnswerQuestionInput struct {
	Answers []harness.QuestionAnswer `json:"answers"`
	Cancel  bool                     `json:"cancel"`
}

func (in AnswerQuestionInput) Validate(items []harness.QuestionItem, canCancel bool) bool {
	if in.Cancel {
		return canCancel && len(in.Answers) == 0
	}
	if len(in.Answers) != len(items) {
		return false
	}
	answered := false
	for i, item := range items {
		answer := in.Answers[i]
		other := item.TextInput != nil || strings.TrimSpace(answer.Other) != ""
		if item.Number != nil && other {
			if _, ok := item.Number.Parse(answer.Other); !ok {
				return false
			}
		}
		count := len(answer.Selected)
		if other {
			count++
		}
		if (other && item.HasOther) || (!item.MultiSelect && count > 1) || (item.Required && count == 0) {
			return false
		}
		seen := make(map[int]bool, len(answer.Selected))
		for _, choice := range answer.Selected {
			if choice < 0 || choice >= len(item.Options) || seen[choice] {
				return false
			}
			seen[choice] = true
		}
		answered = answered || count > 0
	}
	return answered
}

func isAsyncQuestionID(id string) bool {
	return strings.HasPrefix(id, "async-") || strings.HasSuffix(id, "-async") || strings.Contains(id, "-async-")
}

func (e *Engine) AnswerQuestion(ctx context.Context, threadID, questionID string, in AnswerQuestionInput) error {
	_, err := e.ResolveQuestion(ctx, threadID, questionID, in)
	return err
}

func (e *Engine) interactionResolvingLocked(ref harness.InteractionRef) bool {
	if e == nil || e.resolvingRefs == nil {
		return false
	}
	return e.resolvingRefs[ref]
}

// ResolveQuestion answers, cancels, or dismisses a pending questionnaire and
// returns the canonical transcript message carrying the committed history.
func (e *Engine) ResolveQuestion(ctx context.Context, threadID, questionID string, in AnswerQuestionInput) (Message, error) {
	if strings.HasSuffix(questionID, "-text") || isAsyncQuestionID(questionID) {
		targetID := e.questionMessageID(threadID, questionID)
		if _, err := e.sendMessage(ctx, threadID, SendMessageInput{}, questionID, in); err != nil {
			return Message{}, err
		}
		if targetID != "" {
			if msg, err := e.WorkspaceThreadMessageByID(threadID, targetID); err == nil {
				return msg, nil
			}
		}
		return Message{}, nil
	}
	e.mu.Lock()
	thread := e.findThreadLocked(threadID)
	if thread == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	if len(thread.Messages) == 0 {
		e.mu.Unlock()
		return Message{}, ErrQuestionClosed
	}
	otherLabel := e.localizeLocked("chat.questionOther")
	for mi := len(thread.Messages) - 1; mi >= 0; mi-- {
		message := &thread.Messages[mi]
		for _, question := range message.Questions {
			if question.ID != questionID || question.Async || !question.pending() {
				continue
			}
			if !in.Validate(question.Items, question.CanCancel) {
				e.mu.Unlock()
				return Message{}, ErrQuestionAnswer
			}
			adapter := question.interactionAdapter
			var ref harness.InteractionRef
			hasAdapter := adapter != nil && question.interactionRef != nil
			if hasAdapter {
				ref = *question.interactionRef
			} else if !question.replyWithOther(in, otherLabel) {
				e.mu.Unlock()
				return Message{}, ErrQuestionClosed
			}
			// Copy before mutation: thread detail can be encoding a previous snapshot.
			threadSnap := cloneThreadForRollback(thread)
			idx := -1
			for i, candidate := range message.Questions {
				if candidate.ID == question.ID {
					idx = i
					break
				}
			}
			if idx < 0 {
				e.mu.Unlock()
				return Message{}, ErrQuestionClosed
			}
			message.Questions = append(append([]Questionnaire(nil), message.Questions[:idx]...), message.Questions[idx+1:]...)
			message.QuestionHistory = append(message.QuestionHistory, questionHistoryEntry(question, in.Answers, in.Cancel))
			if !message.hasPendingQuestion() && thread.Status == "waiting" && !e.hasPendingApprovalLocked(threadID) {
				if e.activeRuns[threadID] != nil {
					thread.Status = "running"
				} else {
					thread.Status = "ready"
				}
			}
			thread.UpdatedAt = time.Now().UTC()
			if err := e.commitThreadLocked(thread, threadSnap, true); err != nil {
				e.mu.Unlock()
				return Message{}, err
			}
			e.bumpMessageRevision(threadID, message.ID)
			messageID := message.ID
			if hasAdapter {
				e.resolvingRefs[ref] = true
			}
			e.mu.Unlock()
			if hasAdapter {
				status, err := adapter.ResolveInteraction(contextOrBackground(ctx), ref, harness.InteractionResponse{
					Question: &harness.QuestionResponse{Answers: in.Answers, Cancel: in.Cancel},
				})
				e.mu.Lock()
				delete(e.resolvingRefs, ref)
				e.mu.Unlock()
				if err != nil {
					return Message{}, err
				}
				if status != harness.ResolutionAccepted && status != harness.ResolutionAlreadyResolved {
					return Message{}, ErrQuestionClosed
				}
			}
			e.publishEvent("question.resolved", map[string]string{"thread_id": threadID})
			if canonical, err := e.WorkspaceThreadMessageByID(threadID, messageID); err == nil {
				return canonical, nil
			}
			return Message{ID: messageID}, nil
		}
	}
	e.mu.Unlock()
	return Message{}, ErrQuestionClosed
}

func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (e *Engine) questionMessageID(threadID, questionID string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		return ""
	}
	for mi := len(th.Messages) - 1; mi >= 0; mi-- {
		msg := &th.Messages[mi]
		for _, q := range msg.Questions {
			if q.ID == questionID {
				return msg.ID
			}
		}
	}
	if len(th.Messages) > 0 && strings.HasSuffix(questionID, "-text") {
		return th.Messages[len(th.Messages)-1].ID
	}
	return ""
}

func questionHistoryEntry(q Questionnaire, answers []harness.QuestionAnswer, cancel bool) QuestionHistoryEntry {
	entry := QuestionHistoryEntry{
		ID:        q.ID,
		Items:     harness.PublicQuestions(q.Items),
		Echo:      q.Echo,
		Async:     q.Async,
		Submitted: !cancel,
		Skipped:   cancel,
	}
	if !cancel {
		entry.Answers = harness.PublicAnswers(q.Items, answers)
	}
	return entry
}

// appendSkippedQuestions records dismissed questionnaires without advancing
// revisions yet, letting the caller bump only after a successful commit.
func appendSkippedQuestions(msg *Message, removed []Questionnaire) {
	if msg == nil || len(removed) == 0 {
		return
	}
	for _, q := range removed {
		msg.QuestionHistory = append(msg.QuestionHistory, questionHistoryEntry(q, nil, true))
	}
}

// recordSkippedQuestionsLocked records every pending question in removed as
// dismissed history and preserves the message's canonical history order.
func (e *Engine) recordSkippedQuestionsLocked(threadID string, msg *Message, removed []Questionnaire) {
	if msg == nil || len(removed) == 0 {
		return
	}
	appendSkippedQuestions(msg, removed)
	if threadID != "" {
		e.bumpMessageRevision(threadID, msg.ID)
	}
}

func (q Questionnaire) pending() bool {
	return q.response == nil || q.response.Pending()
}

func (m Message) hasPendingQuestion() bool {
	for _, question := range m.Questions {
		if !question.Async && question.pending() {
			return true
		}
	}
	return false
}

// HasPendingQuestion reports whether an assistant message still has a blocking
// questionnaire awaiting an answer. It lets adapters mirror Engine queue
// validation without accessing internal question state.
func (m Message) HasPendingQuestion() bool {
	return m.hasPendingQuestion()
}

func (e *Engine) hasPendingApprovalLocked(threadID string) bool {
	for _, approval := range e.approvals {
		if approval.ThreadID == threadID && approval.Decision == "" {
			return true
		}
	}
	return false
}

func (q Questionnaire) reply(handle interface{}, in AnswerQuestionInput) bool {
	_ = handle
	return q.replyWithOther(in, "Other")
}

func (q Questionnaire) replyWithOther(in AnswerQuestionInput, otherLabel string) bool {
	_ = otherLabel
	if q.response == nil {
		return false
	}
	if in.Cancel {
		return q.response.Reply(nil)
	}
	return q.response.Reply(in.Answers)
}

func cancelPendingQuestions(questions []Questionnaire) {
	for _, q := range questions {
		if q.response != nil && q.response.Pending() {
			q.response.Reply(nil)
		}
	}
}

// cancelQuestionInteractions resolves adapter-backed questions as cancelled
// outside the Engine lock so providers never wait on detached responders.
func cancelQuestionInteractions(questions []Questionnaire) {
	for _, q := range questions {
		if q.interactionAdapter == nil || q.interactionRef == nil {
			continue
		}
		_, _ = q.interactionAdapter.ResolveInteraction(context.Background(), *q.interactionRef, harness.InteractionResponse{
			Question: &harness.QuestionResponse{Cancel: true},
		})
	}
}

// resolveQuestionInteraction delivers an async question answer/cancel through
// the adapter that owns the opaque InteractionRef.
func resolveQuestionInteraction(q *Questionnaire, in AnswerQuestionInput) {
	if q == nil || q.interactionAdapter == nil || q.interactionRef == nil {
		return
	}
	response := harness.QuestionResponse{Cancel: in.Cancel}
	if !in.Cancel {
		response.Answers = in.Answers
	}
	_, _ = q.interactionAdapter.ResolveInteraction(context.Background(), *q.interactionRef, harness.InteractionResponse{
		Question: &response,
	})
}

func (e *Engine) applyQuestionRequestLocked(thread *Thread, message *Message, req *harness.QuestionRequest, ref *harness.InteractionRef, adapter harness.Adapter, responder harness.QuestionResponder, echo string, end int) (Questionnaire, bool) {
	if req == nil || len(req.Items) == 0 || message == nil {
		return Questionnaire{}, false
	}
	runMessageID := ""
	if run := e.activeRuns[thread.ID]; run != nil {
		runMessageID = run.messageID
	}
	runnerID := ""
	var refCopy *harness.InteractionRef
	if ref != nil {
		runnerID = ref.ID
		copied := *ref
		refCopy = &copied
	}
	if req.Async {
		id := fmt.Sprintf("%s-%s-async", message.ID, randomHex(8))
		message.AddAsyncQuestion(id, req.Items, echo, end)
		for i := len(message.Questions) - 1; i >= 0; i-- {
			if message.Questions[i].ID == id {
				message.Questions[i].runnerID = runnerID
				message.Questions[i].RunnerID = runnerID
				message.Questions[i].interactionRef = refCopy
				message.Questions[i].interactionAdapter = adapter
				message.Questions[i].runMessageID = runMessageID
				return cloneNotificationQuestion(message.Questions[i]), true
			}
		}
		return Questionnaire{}, false
	}
	// In-turn questions attach to the streaming assistant message; out-of-band
	// questions may attach to a dedicated non-streaming assistant message.
	canCancel := req.CanCancel || responder != nil
	question := Questionnaire{
		ID:                 fmt.Sprintf("%s-%s", message.ID, randomHex(8)),
		Items:              req.Items,
		CanCancel:          canCancel,
		runnerID:           runnerID,
		RunnerID:           runnerID,
		response:           responder,
		interactionRef:     refCopy,
		interactionAdapter: adapter,
		HasResponder:       responder != nil || req.CanCancel,
		runMessageID:       runMessageID,
	}
	message.Questions = append(message.Questions, question)
	thread.Status = "waiting"
	return cloneNotificationQuestion(question), true
}

func (m *Message) takeAsyncAnswer(id string, in AnswerQuestionInput) (string, Questionnaire, error) {
	for i, q := range m.Questions {
		if !q.Async || q.ID != id {
			continue
		}
		if !in.Validate(q.Items, true) {
			return "", Questionnaire{}, ErrQuestionAnswer
		}
		text := formatAsyncReply(q.Items, in.Answers)
		if !in.Cancel && strings.TrimSpace(text) == "" {
			return "", Questionnaire{}, ErrQuestionAnswer
		}
		m.Questions = slices.Delete(slices.Clone(m.Questions), i, i+1)
		return text, q, nil
	}
	return "", Questionnaire{}, ErrQuestionClosed
}

// AddAsyncQuestion leaves the original text intact for older clients. The
// optional split only hides an exact provider echo at the recorded offset.
func (m *Message) AddAsyncQuestion(id string, items []harness.QuestionItem, echo string, end int) {
	q := Questionnaire{ID: id, Items: items, Async: true, CanCancel: true}
	if echo != "" && end >= len(echo) && end <= len(m.Text) && strings.HasSuffix(m.Text[:end], echo) {
		before := strings.TrimRight(m.Text[:end-len(echo)], "\r\n")
		q.BeforeText = &before
		q.sourceEnd = end
		q.SourceEnd = end
		q.Echo = echo
		q.AfterText = strings.TrimLeft(m.Text[end:], "\r\n")
	}
	m.Questions = append(m.Questions, q)
}

// formatQuestionReply renders a resolved questionnaire answer into the
// canonical follow-up transcript/prompt text owned by Engine. Adapters receive
// structured QuestionResponse values through ResolveInteraction; this is host
// presentation, not provider protocol formatting.
func formatQuestionReply(items []harness.QuestionItem, answers []harness.QuestionAnswer, otherLabel string) string {
	var blocks []string
	for i, item := range items {
		var chosen []string
		for _, index := range answers[i].Selected {
			if index < 0 || index >= len(item.Options) {
				continue
			}
			option := item.Options[index]
			chosen = append(chosen, fmt.Sprintf("[%d] %s", option.Number, option.Label))
		}
		if other := strings.TrimSpace(answers[i].Other); other != "" {
			chosen = append(chosen, fmt.Sprintf("%s: %s", otherLabel, other))
		}
		if len(chosen) == 0 {
			continue
		}
		if len(items) > 1 {
			chosen = append([]string{fmt.Sprintf("%d. %s", i+1, item.Prompt)}, chosen...)
		}
		blocks = append(blocks, strings.Join(chosen, "\n"))
	}
	return strings.Join(blocks, "\n\n")
}

// formatAsyncReply renders a non-blocking follow-up answer without exposing
// secret prompts or values.
func formatAsyncReply(items []harness.QuestionItem, answers []harness.QuestionAnswer) string {
	var blocks []string
	for i, answer := range answers {
		if i >= len(items) || items[i].IsSecret {
			continue
		}
		q := items[i]
		text := answer.Other
		if len(answer.Selected) > 0 && answer.Selected[0] >= 0 && answer.Selected[0] < len(q.Options) {
			text = q.Options[answer.Selected[0]].Label
		}
		if text != "" {
			blocks = append(blocks, "> "+strings.Join(strings.Fields(q.Prompt), " ")+"\n\n"+text)
		}
	}
	return strings.Join(blocks, "\n\n")
}
