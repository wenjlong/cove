package core

import (
	"maps"
	"slices"

	"cove/internal/agent"
	"cove/internal/harness"
)

// Observation hooks configured on Options (Observer, EventObserver, OnTurnStart,
// OnTurnFinish, OnPlan, OnBackgroundTasks, OnGoal, and OnToolFinished) are called
// after Engine commits canonical state and receive detached snapshots. They may
// update host UI sidecars but must not mutate transcript, queue, or run state.
// BeforeTurn remains the pre-turn side-effect seam; its request pointer is a
// detached copy and Engine rebuilds the outgoing request after it returns.

// cloneHarnessEvent gives observation hooks a detached copy of a stream event.
func cloneHarnessEvent(ev harness.Event) harness.Event {
	switch e := ev.(type) {
	case harness.SessionBound:
		return e
	case harness.SessionInfo:
		cp := e
		if e.Session != nil {
			session := *e.Session
			cp.Session = &session
		}
		return cp
	case harness.TextDelta:
		return e
	case harness.ReasoningDelta:
		return e
	case harness.ToolEvent:
		e.Images = slices.Clone(e.Images)
		if e.ExitCode != nil {
			code := *e.ExitCode
			e.ExitCode = &code
		}
		return e
	case harness.ToolDiscarded:
		return e
	case harness.PlanUpdated:
		e.Steps = slices.Clone(e.Steps)
		return e
	case harness.UsageUpdated:
		return e
	case harness.StatusNote:
		e.Args = maps.Clone(e.Args)
		return e
	case harness.CommandsChanged:
		e.Commands = slices.Clone(e.Commands)
		return e
	case harness.SessionConfigChanged:
		e.PermissionModes = slices.Clone(e.PermissionModes)
		e.ServiceTiers = slices.Clone(e.ServiceTiers)
		if e.ContextWindow != nil {
			window := *e.ContextWindow
			e.ContextWindow = &window
		}
		return e
	case harness.InteractionRequested:
		return harness.InteractionRequested{Request: cloneInteractionRequest(e.Request)}
	case harness.InteractionClosed:
		return e
	case harness.BackgroundTasksChanged:
		e.Tasks = slices.Clone(e.Tasks)
		if e.Session != nil {
			session := *e.Session
			e.Session = &session
		}
		return e
	case harness.GoalChanged:
		if e.Goal != nil {
			goal := *e.Goal
			e.Goal = &goal
		}
		if e.Session != nil {
			session := *e.Session
			e.Session = &session
		}
		return e
	case harness.GoalUnsupported:
		return e
	case harness.SuggestionsUpdated:
		e.Suggestions = slices.Clone(e.Suggestions)
		return e
	case harness.LogEntry:
		return e
	default:
		return ev
	}
}

func cloneInteractionRequest(req harness.InteractionRequest) harness.InteractionRequest {
	cp := req
	if req.Session != nil {
		session := *req.Session
		cp.Session = &session
	}
	if req.Approval != nil {
		approval := *req.Approval
		approval.Params = slices.Clone(req.Approval.Params)
		approval.Options = slices.Clone(req.Approval.Options)
		cp.Approval = &approval
	}
	if req.Question != nil {
		question := *req.Question
		question.Items = make([]harness.QuestionItem, len(req.Question.Items))
		for i, item := range req.Question.Items {
			question.Items[i] = cloneQuestionItem(item)
		}
		cp.Question = &question
	}
	return cp
}

func cloneQuestionItem(q agent.QuestionItem) agent.QuestionItem {
	cp := q
	cp.Options = slices.Clone(q.Options)
	if q.Number != nil {
		number := *q.Number
		if q.Number.Minimum != nil {
			min := *q.Number.Minimum
			number.Minimum = &min
		}
		if q.Number.Maximum != nil {
			max := *q.Number.Maximum
			number.Maximum = &max
		}
		cp.Number = &number
	}
	if q.TextInput != nil {
		text := *q.TextInput
		cp.TextInput = &text
	}
	return cp
}
