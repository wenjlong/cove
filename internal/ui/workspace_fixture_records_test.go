package coveui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

// The helpers in this file build synthetic canonical inputs for headless UI
// tests. They are test-only fixtures: production code never converts desktop
// views back into canonical records.

func fixtureRepoRecord(r Repo) core.Repo {
	return core.Repo{
		ID:             r.ID,
		Name:           r.Name,
		Path:           r.Path,
		BaseBranch:     r.BaseBranch,
		CurrentBranch:  r.CurrentBranch,
		DetachedHead:   r.DetachedHead,
		Branches:       slices.Clone(r.Branches),
		NonGit:         r.NonGit,
		SubRepos:       slices.Clone(r.SubRepos),
		RemoteHost:     r.RemoteHost,
		RemoteSlug:     r.RemoteSlug,
		AvatarPath:     r.AvatarPath,
		Pinned:         r.Pinned,
		ExternalSource: r.ExternalSource,
		ExternalID:     r.ExternalID,
	}
}

func fixtureThreadRecord(a *App, th *Thread) core.Thread {
	repoName := ""
	if a != nil {
		if r := a.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}
	}
	status := "ready"
	switch th.Status {
	case StatusRunning:
		if th.runningMessage != nil || len(th.Queue) > 0 || slices.ContainsFunc(th.Messages, func(m *Message) bool {
			return m != nil && m.ThinkingLive
		}) {
			status = "running"
		}
	case StatusWaiting:
		status = "waiting"
	}
	prNumber, prURL := "", ""
	if a != nil {
		if pr := a.currentPR(th); pr != nil {
			prNumber, prURL = pr.Number, pr.URL
		}
	}
	tuiStartedAt := ""
	if !th.tuiStartedAt.IsZero() && (th.tuiUsed || th.AgentTerm != nil || th.cancelTUIStart != nil) {
		tuiStartedAt = th.tuiStartedAt.UTC().Format(time.RFC3339Nano)
	}
	var permissions []core.PermissionOption
	if a != nil {
		if catalog := a.modeCatalog(th.Provider, a.effectiveWorkDir(th)); catalog != nil && len(catalog.modes) > 0 {
			permissions = core.ConvertPermissions(agent.WorkspacePermissions(agent.Provider(th.Provider), catalog.modes), a.t)
		}
	}
	return core.Thread{
		ID:                th.ID,
		RepoID:            th.RepoID,
		RepoName:          repoName,
		Title:             th.Title,
		CustomTitle:       th.CustomTitle,
		Branch:            th.Branch,
		BaseBranch:        th.BaseBranch,
		WorktreePath:      th.WorktreePath,
		Workspace:         string(th.Workspace),
		Provider:          string(th.Provider),
		Model:             th.ModelLabel,
		ModelID:           th.ModelID,
		Effort:            th.Effort,
		ServiceTier:       th.ServiceTier,
		ServiceTiers:      slices.Clone(th.ServiceTiers),
		CurrentTier:       th.CurrentTier,
		PermissionMode:    th.Mode,
		SessionID:         th.SessionID,
		TUIStartedAt:      tuiStartedAt,
		ForkPending:       th.ForkPending,
		ContextWindowID:   th.ContextWindowID,
		ContextOptions:    th.ContextOptions,
		ContextUsed:       th.ContextUsed,
		ContextWindow:     th.ContextWindow,
		Goal:              (*config.SavedGoal)(th.goal),
		AvailableCommands: slices.Clone(th.AvailableCommands),
		CacheGeneration:   th.cacheGeneration,
		ImportedDir:       th.ImportedDir,
		HandoffSource:     th.HandoffSource,
		HandoffGoal:       th.HandoffGoal,
		Unread:            th.Unread,
		Pinned:            th.Pinned,
		Status:            status,
		UpdatedAt:         th.updatedAt,
		PRNumber:          prNumber,
		PRURL:             prURL,
		ReviewNotes:       slices.Clone(th.ReviewNotes),
		Tasks:             slices.Clone(th.tasks),
		ExternalSource:    th.ExternalSource,
		ExternalID:        th.ExternalID,
		ExternalUpdatedAt: th.ExternalUpdatedAt,
		ExternalMsgCount:  th.ExternalMsgCount,
		Messages:          fixtureMessagesFromView(th),
		QueuedMessages:    fixtureQueueMessagesFromView(th),
		Permissions:       permissions,
	}
}

func fixtureMessagesFromView(th *Thread) []core.Message {
	if th == nil {
		return nil
	}
	out := make([]core.Message, 0, len(th.Messages))
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		message := fixtureMessageFromView(m)
		message.QuestionHistory = questionHistoryFromViewForTest(m)
		last := m == th.Messages[len(th.Messages)-1]
		if last {
			for _, card := range th.pendingQuestionCards(m) {
				if card.ReplyAsMessage {
					message.AddAsyncQuestion(questionCardID(m, card), card.Questions, card.SourceText, card.SourceEnd)
				} else {
					message.Questions = append(message.Questions, core.NewQuestionnaire(questionCardID(m, card), card.Questions, card.Responder))
				}
			}
		}
		if last {
			if prompt, _ := pendingTextQuestion(m, th); prompt != nil {
				message.PresentTextQuestion(*prompt)
			}
		}
		out = append(out, message)
	}
	return out
}

func fixtureQueueMessagesFromView(th *Thread) []core.Message {
	// Queue fixtures are mapped below with typed core inputs.
	if th == nil {
		return nil
	}
	out := make([]core.Message, 0, len(th.Queue))
	for _, q := range th.Queue {
		cm := fixtureMessageFromView(&Message{
			ID:          q.ID,
			IsUser:      true,
			Text:        formatPromptDisplay(q.Text, q.QuotedRefs),
			Attachments: q.Attachments,
		})
		cm.Text = strings.TrimSpace(q.Text)
		cm.QuotedFiles = slices.Clone(q.QuotedRefs)
		cm.PermissionMode = q.PermissionMode
		cm.StagedAttachments = savedAttachmentsFromView(q.Attachments)
		out = append(out, cm)
	}
	return out
}

func fixtureMessageFromView(m *Message) core.Message {
	role := "assistant"
	if m.IsUser {
		role = "user"
	}
	cm := core.Message{
		ID:           m.ID,
		Role:         role,
		Text:         m.Text,
		IsStreaming:  m.ThinkingLive,
		AutoHandoff:  m.autoHandoff,
		Outcome:      string(m.outcome),
		WorkDuration: m.WorkDuration,
		HandoffFrom:  string(m.HandoffFrom),
		HandoffTo:    string(m.HandoffTo),
	}
	for _, card := range m.Approvals {
		if card == nil {
			continue
		}
		var decision string
		switch card.State {
		case ApprovalApproved:
			decision = "approved"
		case ApprovalDenied:
			decision = "denied"
		case ApprovalCancelled:
			decision = "cancelled"
		default:
			continue
		}
		cm.Approvals = append(cm.Approvals, config.SavedApproval{
			ToolID: card.ToolID, Headline: card.Headline, Decision: decision,
		})
	}
	if m.InlineDiff != nil {
		for _, f := range m.InlineDiff.Files {
			if f != nil {
				cm.ChangedFiles = append(cm.ChangedFiles, core.DiffFile{
					ID: f.Path, Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind,
					Added: f.Added, Deleted: f.Deleted,
				})
			}
		}
	}
	if len(m.Attachments) != 0 {
		var names []string
		for _, attachment := range m.Attachments {
			names = append(names, attachment.Name)
			if attachment.Path != "" {
				if attachment.IsImage {
					cm.ImageFiles = append(cm.ImageFiles, attachment.Path)
				} else {
					cm.AttachmentFiles = append(cm.AttachmentFiles, attachment.Path)
				}
			}
		}
		cm.AttachedSummary = strings.Join(names, " · ")
	}
	if m.Reasoning != nil {
		cm.ReasoningDuration = m.Reasoning.Duration
		cm.ReasoningSteps = append([]string(nil), m.Reasoning.Steps...)
	}
	if m.Usage != nil {
		cm.Usage = (*config.SavedUsage)(m.Usage)
	}
	if m.CreatedPR != nil {
		cm.CreatedPR = &config.SavedPRBadge{
			Repo: m.CreatedPR.Repo, Number: m.CreatedPR.Number, Title: m.CreatedPR.Title, URL: m.CreatedPR.URL,
		}
	}
	if len(m.Suggestions) > 0 {
		cm.Suggestions = slices.Clone(m.Suggestions)
	}
	if len(m.CI) > 0 {
		cm.CI = slices.Clone(m.CI)
	}
	for i, ps := range m.PlanSteps {
		cm.PlanSteps = append(cm.PlanSteps, core.PlanStep{
			ID:     fmt.Sprintf("%s-p%d", m.ID, i+1),
			Title:  ps.Title,
			Status: ps.Status,
		})
	}
	if m.Tools != nil {
		for _, it := range m.Tools.Items {
			if it == nil {
				continue
			}
			cm.Tools = append(cm.Tools, fixtureToolFromView(it))
			cm.ImageFiles = append(cm.ImageFiles, it.Images...)
		}
		activities := make([]core.ToolCall, 0, len(m.Tools.Items))
		for _, item := range m.Tools.Items {
			if item == nil {
				continue
			}
			activities = append(activities, fixtureToolFromView(item))
		}
		cm.SetTimelineActivities(activities, m.timelineRecorded)
	}
	return cm
}

func fixtureToolFromView(item *ToolCallItem) core.ToolCall {
	return core.ToolCall{
		ID: item.ID, Kind: item.Kind,
		Target: item.Target, Summary: item.Summary, Approval: item.Approval,
		Label:        cmp.Or(strings.TrimSpace(item.Label), strings.TrimSpace(item.Target), strings.TrimSpace(item.Summary), item.Kind),
		HookName:     hookName(item),
		Command:      item.command,
		DurationText: item.Meta, IsRunning: item.Running, Failed: item.Failed,
		Output: item.Detail, Images: slices.Clone(item.Images), ExitCode: item.ExitCode,
		TextOffset: item.textOffset, Action: item.Action,
		ParentID: item.ParentID,
	}
}

func questionHistoryFromViewForTest(m *Message) []core.QuestionHistoryEntry {
	if m == nil {
		return nil
	}
	var out []core.QuestionHistoryEntry
	for _, c := range m.questionCards() {
		if c == nil || (!c.Submitted && !c.Skipped) {
			continue
		}
		entry := core.QuestionHistoryEntry{
			ID:        questionCardID(m, c),
			Items:     agent.PublicQuestions(c.Questions),
			Submitted: c.Submitted,
			Skipped:   c.Skipped,
			Async:     c.ReplyAsMessage,
			Echo:      c.SourceText,
			Offset:    c.offset,
			ToolIndex: c.toolIndex,
		}
		if c.Submitted {
			entry.Answers = agent.PublicAnswers(entry.Items, c.questionAnswers())
		}
		out = append(out, entry)
	}
	return out
}
