package core

import (
	"slices"
	"strings"

	"cove/internal/harness"
)

// legacyJournalRunRequest converts the neutral Engine request into the legacy
// runner wire shape persisted by desktop background runs. This temporary seam
// keeps journal/background-run JSON and the detached desktop service compatible
// until #67/#68 migrate the journal contract.
func (e *Engine) legacyJournalRunRequest(adapter harness.Adapter, req harness.TurnRequest) JournalRunRequest {
	provider := string(req.Session.Ref.Harness)
	if adapter != nil {
		provider = string(adapter.ID())
	}
	legacy := JournalRunRequest{
		MonitorTasks:  true,
		Provider:      provider,
		WorktreePath:  req.WorkspaceDir,
		Prompt:        req.Prompt,
		Model:         string(req.Model),
		Effort:        string(req.Effort),
		ServiceTier:   string(req.ServiceTier),
		Mode:          req.PermissionMode,
		AddDirs:       slices.Clone(req.AddDirs),
		ThreadID:      req.ThreadID,
		ContextWindow: string(req.ContextWindow),
	}
	if legacy.Model == "default" {
		legacy.Model = ""
	}
	switch req.Session.Mode {
	case harness.SessionResume:
		legacy.SessionID = req.Session.Ref.ID
		legacy.RequireResume = req.Session.RequireExisting
	case harness.SessionFork:
		legacy.SessionID = req.Session.Ref.ID
		legacy.ForkSession = true
		legacy.RequireResume = req.Session.RequireExisting
	}
	for _, attachment := range req.Attachments {
		switch attachment.Kind {
		case harness.AttachmentImage:
			legacy.Images = append(legacy.Images, attachment.Path)
		case harness.AttachmentFile:
			legacy.Files = append(legacy.Files, attachment.Path)
		}
	}
	if len(req.MCPServers) > 0 {
		legacy.MCPServers = make([]map[string]any, 0, len(req.MCPServers))
		for _, server := range req.MCPServers {
			legacy.MCPServers = append(legacy.MCPServers, map[string]any(server))
		}
	}
	if e != nil {
		legacy.SessionCacheGeneration = e.sessionCacheGeneration
	}
	return legacy
}

func legacyEventToHarness(adapterID harness.ID, ev harness.LegacyEvent) harness.Event {
	switch ev.Kind {
	case harness.LegacyEventSession:
		if ev.SessionID == "" {
			return nil
		}
		return harness.SessionBound{Session: harness.SessionRef{Harness: adapterID, ID: ev.SessionID}}
	case harness.LegacyEventSessionInfo:
		var session *harness.SessionRef
		if ev.SessionID != "" {
			ref := harness.SessionRef{Harness: adapterID, ID: ev.SessionID}
			session = &ref
		}
		return harness.SessionInfo{Session: session, Title: ev.SessionTitle}
	case harness.LegacyEventThinking:
		return harness.ReasoningDelta{BlockID: ev.BlockID, Text: ev.Text, Replace: ev.ReplaceBlock}
	case harness.LegacyEventText:
		return harness.TextDelta{TextID: ev.TextID, BlockID: ev.BlockID, Text: ev.Text, Replace: ev.ReplaceBlock}
	case harness.LegacyEventToolStart, harness.LegacyEventToolUpdate, harness.LegacyEventToolEnd:
		phase := harness.ToolStarted
		switch ev.Kind {
		case harness.LegacyEventToolUpdate:
			phase = harness.ToolUpdated
		case harness.LegacyEventToolEnd:
			phase = harness.ToolFinished
		}
		return harness.ToolEvent{
			Phase:    phase,
			ID:       ev.ToolID,
			ParentID: ev.ToolParentID,
			BlockID:  ev.BlockID,
			Kind:     ev.ToolKind,
			Action:   harness.ToolAction(ev.ToolAction),
			Target:   ev.ToolTarget,
			Summary:  ev.ToolSummary,
			Label:    ev.ToolLabel,
			HookName: ev.ToolHookName,
			Command:  ev.ToolCommand,
			Output:   ev.ToolDetail,
			Meta:     ev.ToolMeta,
			ExitCode: ev.ToolExitCode,
			Failed:   ev.ToolError,
			Images:   slices.Clone(ev.ToolImages),
		}
	case harness.LegacyEventToolDiscard:
		return harness.ToolDiscarded{ID: ev.ToolID}
	case harness.LegacyEventPlan:
		return harness.PlanUpdated{Steps: slices.Clone(ev.PlanSteps)}
	case harness.LegacyEventQuestions:
		refID := firstNonEmptyStr(ev.QuestionID, ev.AsyncQuestionID)
		if len(ev.Questions) == 0 {
			if ev.QuestionRequest != nil {
				ev.QuestionRequest.Reply(nil)
			}
			if refID == "" {
				return nil
			}
			return harness.InteractionClosed{Ref: harness.InteractionRef{Harness: adapterID, ID: refID}}
		}
		return harness.InteractionRequested{Request: harness.InteractionRequest{
			Ref:      harness.InteractionRef{Harness: adapterID, ID: refID},
			Kind:     harness.InteractionQuestion,
			ThreadID: ev.SessionID,
			Question: &harness.QuestionRequest{
				Async:     ev.AsyncQuestionID != "",
				CanCancel: ev.QuestionRequest != nil || ev.QuestionID != "",
				Items:     slices.Clone(ev.Questions),
			},
		}}
	case harness.LegacyEventUsage:
		if ev.Usage == nil {
			return nil
		}
		return harness.UsageUpdated{Usage: harness.Usage(*ev.Usage)}
	case harness.LegacyEventStatus:
		args := make(map[string]any, len(ev.StatusArgs))
		for k, v := range ev.StatusArgs {
			args[k] = v
		}
		return harness.StatusNote{Key: ev.StatusKey, Args: args, Text: ev.Text}
	case harness.LegacyEventApproval:
		params := make([]harness.ApprovalParam, 0, len(ev.ApprovalParams)+2)
		hasTool, hasCommand := false, false
		for _, param := range ev.ApprovalParams {
			switch strings.ToLower(strings.TrimSpace(param.Key)) {
			case "tool":
				hasTool = true
			case "command", "cmd":
				hasCommand = true
			}
			params = append(params, harness.ApprovalParam{Key: param.Key, Value: param.Value})
		}
		if !hasTool {
			if tool := firstNonEmptyStr(ev.ToolLabel, ev.ToolKind); tool != "" {
				params = append(params, harness.ApprovalParam{Key: "tool", Value: tool})
			}
		}
		if !hasCommand && strings.TrimSpace(ev.ToolCommand) != "" {
			params = append(params, harness.ApprovalParam{Key: "command", Value: ev.ToolCommand})
		}
		var options []harness.ApprovalDecision
		for _, decision := range ev.ApprovalOptions {
			switch decision {
			case harness.LegacyApprovalAllowOnce:
				options = append(options, harness.ApprovalAllowOnce)
			case harness.LegacyApprovalAllowAlways:
				options = append(options, harness.ApprovalAllowAlways)
			case harness.LegacyApprovalDeny:
				options = append(options, harness.ApprovalDeny)
			}
		}
		return harness.InteractionRequested{Request: harness.InteractionRequest{
			Ref:      harness.InteractionRef{Harness: adapterID, ID: ev.ApprovalID},
			Kind:     harness.InteractionApproval,
			ThreadID: ev.SessionID,
			Approval: &harness.ApprovalRequest{
				ToolID:   ev.ToolID,
				Headline: ev.ApprovalHeadline,
				Risk:     ev.ApprovalRisk,
				Note:     ev.ApprovalNote,
				Params:   params,
				Options:  options,
			},
		}}
	case harness.LegacyEventLog:
		return harness.LogEntry{Name: string(adapterID), Level: "info", Text: ev.Text}
	case harness.LegacyEventCommands:
		commands := make([]harness.Command, 0, len(ev.Commands))
		for _, command := range ev.Commands {
			trigger := strings.TrimSpace(command.Trigger)
			if trigger == "" {
				trigger = "/"
			}
			commands = append(commands, harness.Command{
				Name:        command.Name,
				Description: command.Description,
				InputHint:   command.InputHint,
				Trigger:     trigger,
				Builtin:     command.Builtin,
			})
		}
		return harness.CommandsChanged{Commands: commands}
	case harness.LegacyEventSuggestions:
		return harness.SuggestionsUpdated{Suggestions: slices.Clone(ev.Suggestions)}
	case harness.LegacyEventSessionConfig:
		out := harness.SessionConfigChanged{Session: harness.SessionRef{Harness: adapterID, ID: ev.SessionID}}
		if ev.SessionConfig == nil {
			return out
		}
		for _, mode := range ev.SessionConfig.Modes {
			label := mode.Label
			if label == "" {
				label = string(mode.ID)
			}
			out.PermissionModes = append(out.PermissionModes, harness.PermissionModeOption{
				ID:             harness.PermissionModeID(mode.ID),
				LabelKey:       mode.LabelKey,
				Label:          label,
				DescriptionKey: mode.DescKey,
				Description:    mode.Description,
				Danger:         mode.Danger,
			})
		}
		out.CurrentPermissionMode = harness.PermissionModeID(ev.SessionConfig.Mode)
		for _, tier := range ev.SessionConfig.ServiceTiers {
			out.ServiceTiers = append(out.ServiceTiers, harness.ServiceTierOption{
				ID:    harness.ServiceTierID(tier.ID),
				Label: firstNonEmptyStr(tier.Name, tier.ID),
			})
		}
		out.CurrentServiceTier = harness.ServiceTierID(ev.SessionConfig.CurrentTier)
		if ev.SessionConfig.ContextWindow != nil && ev.SessionConfig.ContextWindow.Current != "" {
			label := ev.SessionConfig.ContextWindow.Current
			for _, choice := range ev.SessionConfig.ContextWindow.Choices {
				if choice.Value == ev.SessionConfig.ContextWindow.Current && choice.Label != "" {
					label = choice.Label
					break
				}
			}
			out.ContextWindow = &harness.ContextWindowOption{
				ID:    harness.ContextWindowID(ev.SessionConfig.ContextWindow.Current),
				Label: label,
			}
		}
		return out
	case harness.LegacyEventBackgroundTasks:
		return harness.BackgroundTasksChanged{Tasks: slices.Clone(ev.Tasks)}
	case harness.LegacyEventGoal:
		var session *harness.SessionRef
		if ev.SessionID != "" {
			ref := harness.SessionRef{Harness: adapterID, ID: ev.SessionID}
			session = &ref
		}
		var goal *harness.Goal
		if ev.Goal != nil {
			copied := harness.Goal(*ev.Goal)
			goal = &copied
		}
		return harness.GoalChanged{Session: session, Goal: goal, Err: ev.Err}
	case harness.LegacyEventGoalFallback:
		return harness.GoalUnsupported{Command: ev.Text}
	}
	return nil
}

func legacySteerInputCompat(prompt string, attachments []harness.Attachment) (string, []string, bool) {
	var images []string
	var fileLines []string
	for _, attachment := range attachments {
		switch attachment.Kind {
		case harness.AttachmentImage:
			images = append(images, attachment.Path)
		case harness.AttachmentFile:
			fileLines = append(fileLines, "[Attached file: "+attachment.Path+"]")
		default:
			return "", nil, false
		}
	}
	if len(fileLines) > 0 {
		if strings.TrimSpace(prompt) != "" {
			prompt = prompt + "\n\n" + strings.Join(fileLines, "\n")
		} else {
			prompt = strings.Join(fileLines, "\n")
		}
	}
	return prompt, images, true
}

func legacyTurnOutcomeCompat(outcome harness.TurnOutcome) harness.Outcome {
	switch outcome {
	case harness.TurnCancelled:
		return harness.OutcomeCancelled
	case harness.TurnInterrupted:
		return harness.OutcomeInterrupted
	case harness.TurnFailed:
		return harness.OutcomeFailed
	default:
		return ""
	}
}
