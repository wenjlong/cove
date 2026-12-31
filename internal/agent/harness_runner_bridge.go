package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"cove/internal/harness"
)

// legacyBridgeRun adapts a legacy agent RunHandle + Event stream to the
// harness Run contract: serialized emit, translated sealed events, and
// exactly-once Completion after all events.
type legacyBridgeRun struct {
	adapterID       harness.ID
	hub             *interactionHub
	sink            *eventSink
	runToken        string
	threadID        string
	workspaceDir    string
	steerEnabled    bool
	stopEnabled     bool
	augmentCommands func([]harness.Command) []harness.Command

	mu                 sync.Mutex
	handle             *RunHandle
	cancelRequested    bool
	cancelSent         bool
	deferredApprovals  []deferredApproval
	currentSession     *harness.SessionRef
	errorText          string
	errorOutcome       harness.Outcome
	doneOutcome        harness.Outcome
	interactionSeq     int
	questionResponders []QuestionResponder
	cleanup            func()
}

type deferredApproval struct {
	id       string
	decision ApprovalDecision
}

func beginLegacyHarnessTurn(
	ctx context.Context,
	adapterID harness.ID,
	req harness.TurnRequest,
	legacyReq RunRequest,
	emit func(harness.Event),
	observe func(harness.Event),
	hub *interactionHub,
	steerEnabled bool,
	stopEnabled bool,
	augmentCommands func([]harness.Command) []harness.Command,
	start func(context.Context, RunRequest, func(Event)) (*RunHandle, error),
	cleanup func(),
) (harness.Run, error) {
	if err := ctx.Err(); err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	sink := newEventSink(emit, observe)
	run := &legacyBridgeRun{
		adapterID:       adapterID,
		hub:             hub,
		sink:            sink,
		runToken:        fmt.Sprintf("run-%d", legacyRunSeq.Add(1)),
		threadID:        req.ThreadID,
		workspaceDir:    req.WorkspaceDir,
		steerEnabled:    steerEnabled,
		stopEnabled:     stopEnabled,
		augmentCommands: augmentCommands,
		cleanup:         cleanup,
	}
	handle, err := start(ctx, legacyReq, run.onLegacyEvent)
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	if handle == nil {
		handle = NewRunHandle(func() {}, make(chan struct{}))
	}
	run.attachHandle(handle)
	go func() {
		<-handle.Done()
		run.finish()
	}()
	return run, nil
}

func (r *legacyBridgeRun) attachHandle(handle *RunHandle) {
	r.mu.Lock()
	r.handle = handle
	cancel := r.cancelRequested
	deferred := r.deferredApprovals
	r.deferredApprovals = nil
	r.mu.Unlock()
	if cancel {
		r.sendCancel(handle)
	}
	for _, item := range deferred {
		handle.ResolveApproval(item.id, item.decision)
	}
}

func (r *legacyBridgeRun) sendCancel(handle *RunHandle) {
	r.mu.Lock()
	if r.cancelSent || handle == nil {
		r.mu.Unlock()
		return
	}
	r.cancelSent = true
	r.mu.Unlock()
	handle.Cancel()
}

func (r *legacyBridgeRun) Cancel() {
	if r.sink.Ended() {
		return
	}
	r.mu.Lock()
	if r.cancelRequested {
		handle := r.handle
		sent := r.cancelSent
		r.mu.Unlock()
		if handle != nil && !sent {
			r.sendCancel(handle)
		}
		return
	}
	r.cancelRequested = true
	handle := r.handle
	r.mu.Unlock()
	if handle != nil {
		r.sendCancel(handle)
	}
}

func (r *legacyBridgeRun) Steer(prompt string, attachments []harness.Attachment) bool {
	if !r.steerEnabled || r.sink.Ended() {
		return false
	}
	prompt, images, ok := legacySteerInput(prompt, attachments)
	if !ok {
		return false
	}
	r.mu.Lock()
	handle := r.handle
	r.mu.Unlock()
	if handle == nil {
		return false
	}
	return handle.Steer(prompt, images)
}

func (r *legacyBridgeRun) StopTask(taskID string) bool {
	if !r.stopEnabled || taskID == "" || r.sink.Ended() {
		return false
	}
	r.mu.Lock()
	handle := r.handle
	r.mu.Unlock()
	return handle != nil && handle.StopTask(taskID)
}

func (r *legacyBridgeRun) Done() <-chan harness.Completion {
	return r.sink.Done()
}

func legacySteerInput(prompt string, attachments []harness.Attachment) (string, []string, bool) {
	var images []string
	var fileLines []string
	for _, attachment := range attachments {
		switch attachment.Kind {
		case harness.AttachmentImage:
			images = append(images, attachment.Path)
		case harness.AttachmentFile:
			fileLines = append(fileLines, fmt.Sprintf("[Attached file: %s]", attachment.Path))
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

func (r *legacyBridgeRun) resolveApproval(id string, decision ApprovalDecision) bool {
	r.mu.Lock()
	handle := r.handle
	if handle == nil {
		if r.cancelRequested {
			r.mu.Unlock()
			return false
		}
		r.deferredApprovals = append(r.deferredApprovals, deferredApproval{id: id, decision: decision})
		r.mu.Unlock()
		return true
	}
	r.mu.Unlock()
	return handle.ResolveApproval(id, decision)
}

func (r *legacyBridgeRun) nextInteractionSuffix() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.interactionSeq++
	return fmt.Sprintf("i%d", r.interactionSeq)
}

func (r *legacyBridgeRun) scopedInteractionID(original string) string {
	if strings.TrimSpace(original) == "" {
		original = r.nextInteractionSuffix()
	}
	return r.runToken + ":" + original
}

func (r *legacyBridgeRun) setCurrentSession(ref harness.SessionRef) {
	r.mu.Lock()
	copied := ref
	r.currentSession = &copied
	r.mu.Unlock()
}

func (r *legacyBridgeRun) sessionCopy() *harness.SessionRef {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.currentSession == nil {
		return nil
	}
	copied := *r.currentSession
	return &copied
}

func (r *legacyBridgeRun) finish() {
	r.mu.Lock()
	errorText := r.errorText
	errorOutcome := r.errorOutcome
	doneOutcome := r.doneOutcome
	cancelled := r.cancelRequested || errorOutcome == harness.OutcomeCancelled || doneOutcome == harness.OutcomeCancelled
	cleanup := r.cleanup
	r.questionResponders = nil
	r.mu.Unlock()

	if cleanup != nil {
		cleanup()
	}
	var completion harness.Completion
	switch {
	case cancelled:
		completion = harness.Completion{Outcome: harness.OutcomeCancelled}
	case errorOutcome == harness.OutcomeInterrupted || doneOutcome == harness.OutcomeInterrupted:
		completion = harness.Completion{Outcome: harness.OutcomeInterrupted, Reason: errorText}
	case errorOutcome == harness.OutcomeFailed || doneOutcome == harness.OutcomeFailed || errorText != "":
		if errorText == "" {
			errorText = "agent turn failed"
		}
		completion = harness.Completion{Outcome: harness.OutcomeFailed, Err: errorText}
	default:
		completion = harness.Completion{Outcome: harness.OutcomeCompleted}
	}
	completeRunSink(r.sink, r.hub, r.runToken, completion)
}

func (r *legacyBridgeRun) onLegacyEvent(ev Event) {
	if r.sink.Ended() {
		return
	}
	switch ev.Kind {
	case EventSession:
		if ev.SessionID == "" {
			return
		}
		ref := harness.SessionRef{Harness: r.adapterID, ID: ev.SessionID}
		r.setCurrentSession(ref)
		r.sink.Emit(harness.SessionBound{Session: ref})

	case EventSessionInfo:
		var session *harness.SessionRef
		current := r.sessionCopy()
		if ev.SessionID != "" && (current == nil || current.ID != ev.SessionID) {
			ref := harness.SessionRef{Harness: r.adapterID, ID: ev.SessionID}
			session = &ref
		}
		r.sink.Emit(harness.SessionInfo{Session: session, Title: ev.SessionTitle})

	case EventThinking:
		r.sink.Emit(harness.ReasoningDelta{BlockID: ev.BlockID, Text: ev.Text, Replace: ev.ReplaceBlock})

	case EventText:
		r.sink.Emit(harness.TextDelta{TextID: ev.TextID, BlockID: ev.BlockID, Text: ev.Text, Replace: ev.ReplaceBlock})

	case EventToolStart, EventToolUpdate, EventToolEnd:
		phase := harness.ToolStarted
		switch ev.Kind {
		case EventToolUpdate:
			phase = harness.ToolUpdated
		case EventToolEnd:
			phase = harness.ToolFinished
		}
		r.sink.Emit(harness.ToolEvent{
			Phase:    phase,
			ID:       ev.ToolID,
			ParentID: ev.ToolParentID,
			BlockID:  ev.BlockID,
			Kind:     ev.ToolKind,
			Action:   ev.ToolAction,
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
		})

	case EventToolDiscard:
		r.sink.Emit(harness.ToolDiscarded{ID: ev.ToolID})

	case EventPlan:
		r.sink.Emit(harness.PlanUpdated{Steps: slices.Clone(ev.PlanSteps)})

	case EventQuestions:
		r.handleLegacyQuestions(ev)

	case EventUsage:
		if ev.Usage != nil {
			r.sink.Emit(harness.UsageUpdated{Usage: *ev.Usage})
		}

	case EventStatus:
		r.sink.Emit(harness.StatusNote{
			Key:  ev.StatusKey,
			Args: cloneStatusArgs(ev.StatusArgs),
			Text: ev.Text,
		})

	case EventApproval:
		r.handleLegacyApproval(ev)

	case EventLog:
		r.sink.Emit(harness.LogEntry{Name: string(r.adapterID), Level: "info", Text: ev.Text})

	case EventError:
		r.recordError(ev)
		r.declineQuestionResponders()

	case EventDone:
		r.mu.Lock()
		r.doneOutcome = legacyTurnOutcome(ev.Outcome)
		r.mu.Unlock()

	case EventTurnCompleted:
		// Provider reported success while process cleanup may still be pending;
		// the Run completes when the legacy handle's Done closes.

	case EventCommands:
		commands := legacySlashCommandsToHarness(ev.Commands)
		if r.augmentCommands != nil {
			commands = r.augmentCommands(commands)
		}
		r.sink.Emit(harness.CommandsChanged{Commands: commands})

	case EventSuggestions:
		r.sink.Emit(harness.SuggestionsUpdated{Suggestions: slices.Clone(ev.Suggestions)})

	case EventSessionConfig:
		r.sink.Emit(r.translateSessionConfig(ev))

	case EventBackgroundTasks:
		r.sink.Emit(harness.BackgroundTasksChanged{
			Session: r.sessionCopy(),
			Tasks:   slices.Clone(ev.Tasks),
		})

	case EventGoal:
		var session *harness.SessionRef
		if ev.SessionID != "" {
			ref := harness.SessionRef{Harness: r.adapterID, ID: ev.SessionID}
			session = &ref
		}
		var goal *harness.Goal
		if ev.Goal != nil {
			copied := *ev.Goal
			goal = &copied
		}
		r.sink.Emit(harness.GoalChanged{Session: session, Goal: goal, Err: ev.Err})

	case EventGoalFallback:
		r.sink.Emit(harness.GoalUnsupported{Command: ev.Text})
	}
}

func legacyTurnOutcome(outcome TurnOutcome) harness.Outcome {
	switch outcome {
	case TurnCancelled:
		return harness.OutcomeCancelled
	case TurnInterrupted:
		return harness.OutcomeInterrupted
	case TurnFailed:
		return harness.OutcomeFailed
	case "":
		return ""
	default:
		return harness.OutcomeFailed
	}
}

func cloneStatusArgs(args map[string]any) map[string]any {
	if args == nil {
		return nil
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	return out
}

func (r *legacyBridgeRun) recordError(ev Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ev.Err != "" {
		r.errorText = ev.Err
	}
	if ev.Outcome != "" {
		r.errorOutcome = legacyTurnOutcome(ev.Outcome)
	}
}

func (r *legacyBridgeRun) errorActive() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.errorText != "" || r.errorOutcome != ""
}

func (r *legacyBridgeRun) declineQuestionResponders() {
	r.mu.Lock()
	responders := append([]QuestionResponder(nil), r.questionResponders...)
	r.questionResponders = nil
	r.mu.Unlock()
	for _, responder := range responders {
		if responder != nil && responder.Pending() {
			responder.Reply(nil)
		}
	}
}

func (r *legacyBridgeRun) handleLegacyApproval(ev Event) {
	options := make([]harness.ApprovalDecision, 0, len(ev.ApprovalOptions))
	if len(ev.ApprovalOptions) > 0 {
		for _, decision := range ev.ApprovalOptions {
			switch decision {
			case ApprovalAllowOnce:
				options = append(options, harness.ApprovalAllowOnce)
			case ApprovalAllowAlways:
				options = append(options, harness.ApprovalAllowAlways)
			case ApprovalDeny:
				options = append(options, harness.ApprovalDeny)
			}
		}
	}
	if len(options) == 0 {
		options = nil
	}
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
		if tool := firstNonEmptyString(ev.ToolLabel, ev.ToolKind); tool != "" {
			params = append(params, harness.ApprovalParam{Key: "tool", Value: tool})
		}
	}
	if !hasCommand && strings.TrimSpace(ev.ToolCommand) != "" {
		params = append(params, harness.ApprovalParam{Key: "command", Value: ev.ToolCommand})
	}
	ref := harness.InteractionRef{Harness: r.adapterID, ID: r.scopedInteractionID(ev.ApprovalID)}
	request := harness.InteractionRequest{
		Ref:          ref,
		Kind:         harness.InteractionApproval,
		ThreadID:     r.threadID,
		Session:      r.sessionCopy(),
		WorkspaceDir: r.workspaceDir,
		Approval: &harness.ApprovalRequest{
			ToolID:   ev.ToolID,
			Headline: ev.ApprovalHeadline,
			Risk:     ev.ApprovalRisk,
			Note:     ev.ApprovalNote,
			Params:   params,
			Options:  options,
		},
	}
	legacyID := ev.ApprovalID
	deliver := func(resp harness.InteractionResponse) bool {
		if resp.Approval == nil {
			return false
		}
		decision, ok := harnessToLegacyApproval(resp.Approval.Decision)
		if !ok {
			return false
		}
		return r.resolveApproval(legacyID, decision)
	}
	if err := r.hub.registerInTurn(r.runToken, request, deliver, r.sink.EmitInteractionClosed, nil); err != nil {
		return
	}
	r.sink.Emit(harness.InteractionRequested{Request: request})
}

func harnessToLegacyApproval(decision harness.ApprovalDecision) (ApprovalDecision, bool) {
	switch decision {
	case harness.ApprovalAllowOnce:
		return ApprovalAllowOnce, true
	case harness.ApprovalAllowAlways:
		return ApprovalAllowAlways, true
	case harness.ApprovalDeny:
		return ApprovalDeny, true
	default:
		return ApprovalDeny, false
	}
}

func (r *legacyBridgeRun) handleLegacyQuestions(ev Event) {
	if len(ev.Questions) == 0 {
		if ev.QuestionRequest != nil {
			ev.QuestionRequest.Reply(nil)
		}
		if ev.QuestionRequest == nil && ev.QuestionID == "" && ev.AsyncQuestionID == "" {
			for _, ref := range r.hub.detachRunKind(r.runToken, harness.InteractionQuestion) {
				r.sink.Emit(harness.InteractionClosed{Ref: ref})
			}
		}
		return
	}
	originalID := firstNonEmptyString(ev.QuestionID, ev.AsyncQuestionID)
	responder := ev.QuestionRequest
	ref := harness.InteractionRef{Harness: r.adapterID, ID: r.scopedInteractionID(originalID)}
	request := harness.InteractionRequest{
		Ref:          ref,
		Kind:         harness.InteractionQuestion,
		ThreadID:     r.threadID,
		Session:      r.sessionCopy(),
		WorkspaceDir: r.workspaceDir,
		Question: &harness.QuestionRequest{
			Async:     ev.AsyncQuestionID != "",
			CanCancel: ev.AsyncQuestionID != "" || responder != nil,
			Items:     slices.Clone(ev.Questions),
		},
	}
	if responder != nil {
		if r.errorActive() {
			responder.Reply(nil)
		} else {
			r.mu.Lock()
			r.questionResponders = append(r.questionResponders, responder)
			r.mu.Unlock()
		}
	}
	deliver := func(resp harness.InteractionResponse) bool {
		if resp.Question == nil {
			return false
		}
		if responder == nil {
			if r.handle != nil && originalID != "" {
				if resp.Question.Cancel {
					_ = r.handle.ResolveUserInput(originalID, "")
				} else {
					text := FormatQuestionReply(ev.Questions, resp.Question.Answers, "Other")
					_ = r.handle.ResolveUserInput(originalID, text)
				}
			}
			return true
		}
		if resp.Question.Cancel {
			return responder.Reply(nil)
		}
		return responder.Reply(resp.Question.Answers)
	}
	if err := r.hub.registerInTurn(r.runToken, request, deliver, r.sink.EmitInteractionClosed, nil); err != nil {
		return
	}
	r.sink.Emit(harness.InteractionRequested{Request: request})
}

func (r *legacyBridgeRun) translateSessionConfig(ev Event) harness.SessionConfigChanged {
	cfg := ev.SessionConfig
	ref := harness.SessionRef{Harness: r.adapterID, ID: ev.SessionID}
	if ref.ID == "" {
		if current := r.sessionCopy(); current != nil {
			ref = *current
		}
	}
	out := harness.SessionConfigChanged{Session: ref}
	if cfg == nil {
		return out
	}
	for _, mode := range cfg.Modes {
		option := harness.PermissionModeOption{
			ID:             harness.PermissionModeID(mode.ID),
			LabelKey:       mode.LabelKey,
			Label:          mode.Label,
			DescriptionKey: mode.DescKey,
			Description:    mode.Description,
			Danger:         mode.Danger,
		}
		if option.Label == "" {
			option.Label = string(mode.ID)
		}
		out.PermissionModes = append(out.PermissionModes, option)
	}
	out.CurrentPermissionMode = harness.PermissionModeID(cfg.Mode)
	for _, tier := range cfg.ServiceTiers {
		label := tier.Name
		if label == "" {
			label = tier.ID
		}
		out.ServiceTiers = append(out.ServiceTiers, harness.ServiceTierOption{
			ID:    harness.ServiceTierID(tier.ID),
			Label: label,
		})
	}
	out.CurrentServiceTier = harness.ServiceTierID(cfg.CurrentTier)
	if cfg.ContextWindow != nil && cfg.ContextWindow.Current != "" {
		label := cfg.ContextWindow.Current
		for _, choice := range cfg.ContextWindow.Choices {
			if choice.Value == cfg.ContextWindow.Current && choice.Label != "" {
				label = choice.Label
				break
			}
		}
		out.ContextWindow = &harness.ContextWindowOption{
			ID:    harness.ContextWindowID(cfg.ContextWindow.Current),
			Label: label,
		}
	}
	return out
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func legacySlashCommandsToHarness(commands []SlashCommand) []harness.Command {
	out := make([]harness.Command, 0, len(commands))
	for _, command := range commands {
		trigger := strings.TrimSpace(command.Trigger)
		if trigger == "" {
			trigger = "/"
		}
		out = append(out, harness.Command{
			Name:        command.Name,
			Description: command.Description,
			InputHint:   command.InputHint,
			Trigger:     trigger,
			Builtin:     command.Builtin,
		})
	}
	return out
}
