package coveui

import (
	"slices"

	"cove/internal/config"
)

func savedMessagesStart(th *Thread) int {
	// An imported transcript must remain readable even after the source disappears.
	if th.ImportedDir != nil {
		return 0
	}
	start := max(0, len(th.Messages)-60)
	for i, message := range th.Messages[:start] {
		if message.backgroundRun != nil {
			return max(0, i-1)
		}
	}
	if start > 0 && th.Messages[start].backgroundRun != nil {
		return start - 1
	}
	return start
}

func buildSavedMessages(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	start := savedMessagesStart(th)
	savedMsgs := make([]config.SavedMessage, 0, len(th.Messages)-start)
	for _, m := range th.Messages[start:] {
		sm := config.SavedMessage{
			ID:               m.ID,
			HandoffFrom:      string(m.HandoffFrom),
			HandoffTo:        string(m.HandoffTo),
			AutoHandoff:      m.autoHandoff,
			Outcome:          string(m.outcome),
			IsUser:           m.IsUser,
			Text:             m.Text,
			WorkDuration:     m.WorkDuration,
			BackgroundRun:    m.backgroundRun,
			Questions:        m.savedQuestions(),
			Usage:            (*config.SavedUsage)(m.Usage),
			CreatedPR:        (*config.SavedPRBadge)(m.CreatedPR),
			CI:               slices.Clone(m.CI),
			TimelineRecorded: m.timelineRecorded,
		}
		if m.InlineDiff != nil {
			for _, f := range inlineDiffFiles(th, m.InlineDiff) {
				sm.ChangedFiles = append(sm.ChangedFiles, config.SavedChangedFile{
					Name:       f.Name,
					Path:       f.Path,
					ChangeKind: f.ChangeKind,
					Added:      f.Added,
					Deleted:    f.Deleted,
				})
			}
		}
		for _, step := range m.PlanSteps {
			sm.Plan = append(sm.Plan, config.SavedPlanStep(step))
		}
		for _, ap := range m.Approvals {
			var decision string
			switch ap.State {
			case ApprovalApproved:
				decision = "approved"
			case ApprovalDenied:
				decision = "denied"
			case ApprovalCancelled:
				decision = "cancelled"
			default:
				continue
			}
			sm.Approvals = append(sm.Approvals, config.SavedApproval{
				ToolID: ap.ToolID, Headline: ap.Headline, Decision: decision,
			})
		}
		if m.Reasoning != nil && len(m.Reasoning.Steps) > 0 {
			sm.ReasoningDuration = m.Reasoning.Duration
			sm.ReasoningSteps = append([]string(nil), m.Reasoning.Steps...)
		}
		if m.Tools != nil && len(m.Tools.Items) > 0 {
			for _, it := range m.Tools.Items {
				sm.Tools = append(sm.Tools, config.SavedToolItem{
					ID:         it.ID,
					ParentID:   it.ParentID,
					Kind:       it.Kind,
					Action:     string(it.Action),
					Target:     it.Target,
					Summary:    it.Summary,
					Command:    it.command,
					Failed:     it.Failed,
					Approval:   it.Approval,
					Label:      it.Label,
					HookName:   it.HookName,
					Meta:       it.Meta,
					Detail:     truncateRunes(it.Detail, 6000),
					Images:     it.Images,
					ExitCode:   it.ExitCode,
					TextOffset: it.textOffset,
				})
			}
		}
		savedMsgs = append(savedMsgs, sm)
	}
	return savedMsgs
}
