package core

import (
	"maps"
	"slices"

	"cove/internal/agent"
)

// Observation hooks configured on Options (Observer, EventObserver, OnTurnStart,
// OnTurnFinish, OnPlan, OnBackgroundTasks, OnGoal, and OnToolFinished) are called
// after Engine commits canonical state and receive detached snapshots. They may
// update host UI sidecars but must not mutate transcript, queue, or run state.
// BeforeTurn remains the pre-turn side-effect seam; its request pointer is a
// detached copy and Engine rebuilds the outgoing request after it returns.

// cloneAgentEvent gives observation hooks a detached copy of a stream event.
// Mutating handles such as QuestionRequest are removed so hooks cannot resolve
// approvals/questions or otherwise alter a live turn.
func cloneAgentEvent(ev agent.Event) agent.Event {
	cp := ev
	cp.QuestionRequest = nil
	if ev.Goal != nil {
		goal := *ev.Goal
		cp.Goal = &goal
	}
	cp.Tasks = slices.Clone(ev.Tasks)
	cp.PlanSteps = slices.Clone(ev.PlanSteps)
	if ev.Questions != nil {
		cp.Questions = make([]agent.QuestionItem, len(ev.Questions))
		for i, q := range ev.Questions {
			cp.Questions[i] = cloneQuestionItem(q)
		}
	}
	if ev.Usage != nil {
		usage := *ev.Usage
		cp.Usage = &usage
	}
	cp.ApprovalParams = slices.Clone(ev.ApprovalParams)
	cp.ApprovalOptions = slices.Clone(ev.ApprovalOptions)
	cp.Commands = slices.Clone(ev.Commands)
	cp.Suggestions = slices.Clone(ev.Suggestions)
	cp.ToolImages = slices.Clone(ev.ToolImages)
	cp.StatusArgs = maps.Clone(ev.StatusArgs)
	if ev.SessionConfig != nil {
		cfg := *ev.SessionConfig
		cfg.Modes = slices.Clone(ev.SessionConfig.Modes)
		cfg.ServiceTiers = slices.Clone(ev.SessionConfig.ServiceTiers)
		if ev.SessionConfig.ContextWindow != nil {
			window := *ev.SessionConfig.ContextWindow
			window.Choices = slices.Clone(ev.SessionConfig.ContextWindow.Choices)
			cfg.ContextWindow = &window
		}
		cp.SessionConfig = &cfg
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
