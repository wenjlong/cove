package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"cove/internal/harness"
)

// SyntheticTurn is a fixture/testing seam. After an adapter validates and
// normalizes a TurnRequest, it delegates execution to the synthetic turn
// implementation instead of spawning a CLI process.
type SyntheticTurn interface {
	BeginSyntheticTurn(ctx context.Context, adapterID harness.ID, req harness.TurnRequest, host SyntheticTurnHost) (harness.Run, error)
}

// SyntheticTurnHost lets a synthetic backend emit events and participate in the
// adapter's interaction hub while still receiving the adapter's serialization,
// observation, and exactly-once completion guarantees.
type SyntheticTurnHost interface {
	Emit(event harness.Event)
	RegisterInteraction(request harness.InteractionRequest, deliver func(harness.InteractionResponse) bool, afterResolved func()) error
	NotifyClosed(ref harness.InteractionRef)
	Complete(completion harness.Completion)
	Done() <-chan harness.Completion
	Ended() bool
}

type syntheticRuntimeAttacher interface {
	AttachSyntheticRuntime(adapterID harness.ID, publish func(harness.InteractionRequest, func(harness.InteractionResponse) bool) error)
}

type syntheticReleaseRecorder interface {
	RecordSyntheticRelease(threadID string)
}

func attachSyntheticRuntime(synthetic SyntheticTurn, id harness.ID, hub *interactionHub) {
	if synthetic == nil || hub == nil {
		return
	}
	if attacher, ok := synthetic.(syntheticRuntimeAttacher); ok {
		attacher.AttachSyntheticRuntime(id, hub.publishOutOfBand)
	}
}

// eventSink serializes adapter -> Engine event delivery and owns the Run's
// exactly-once Completion channel.
type eventSink struct {
	mu        sync.Mutex
	ended     bool
	emit      func(harness.Event)
	observe   func(harness.Event)
	done      chan harness.Completion
	closeOnce sync.Once
}

func newEventSink(emit func(harness.Event), observe func(harness.Event)) *eventSink {
	if emit == nil {
		emit = func(harness.Event) {}
	}
	return &eventSink{
		emit:    emit,
		observe: observe,
		done:    make(chan harness.Completion, 1),
	}
}

func (s *eventSink) Emit(event harness.Event) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.emitLocked(event)
}

func (s *eventSink) emitLocked(event harness.Event) {
	if s.observe != nil {
		s.observe(event)
	}
	s.emit(event)
}

// Complete emits any final interaction-closed events (via before, while the
// sink is still open) and then delivers the Completion and closes Done once.
func (s *eventSink) Complete(completion harness.Completion, before func(emitLocked func(harness.Event))) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return false
	}
	if before != nil {
		before(s.emitLocked)
	}
	s.ended = true
	if completion.Outcome == "" {
		completion.Outcome = harness.OutcomeCompleted
	}
	s.done <- completion
	s.closeOnce.Do(func() { close(s.done) })
	return true
}

func (s *eventSink) Ended() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

func (s *eventSink) EmitInteractionClosed(ref harness.InteractionRef) {
	s.Emit(harness.InteractionClosed{Ref: ref})
}

func (s *eventSink) Done() <-chan harness.Completion {
	if s == nil {
		ch := make(chan harness.Completion, 1)
		ch <- harness.Completion{Outcome: harness.OutcomeCompleted}
		close(ch)
		return ch
	}
	return s.done
}

func completeRunSink(sink *eventSink, hub *interactionHub, runToken string, completion harness.Completion) {
	if sink == nil {
		return
	}
	sink.Complete(completion, func(emitLocked func(harness.Event)) {
		if hub == nil || runToken == "" {
			return
		}
		for _, ref := range hub.detachRun(runToken) {
			emitLocked(harness.InteractionClosed{Ref: ref})
		}
	})
}

// interactionHub owns pending approvals/questions for one adapter. Pending
// interactions are addressable by InteractionRef alone and resolution is
// idempotent across in-turn and out-of-band requests.
type interactionHub struct {
	id        harness.ID
	approvals bool
	questions bool

	mu           sync.Mutex
	pending      map[harness.InteractionRef]*pendingInteraction
	observers    map[int]func(harness.InteractionRequest)
	nextObserver int
	nextFallback uint64
}

type pendingInteraction struct {
	request       harness.InteractionRequest
	runToken      string
	resolved      bool
	deliver       func(harness.InteractionResponse) bool
	notifyClosed  func(harness.InteractionRef)
	afterResolved func()
}

func newInteractionHub(id harness.ID, caps harness.Capabilities) *interactionHub {
	return &interactionHub{
		id:        id,
		approvals: caps.Interactions.Approvals,
		questions: caps.Interactions.Questions,
		pending:   make(map[harness.InteractionRef]*pendingInteraction),
		observers: make(map[int]func(harness.InteractionRequest)),
	}
}

func (h *interactionHub) setCapabilities(caps harness.Capabilities) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.approvals = caps.Interactions.Approvals
	h.questions = caps.Interactions.Questions
	h.mu.Unlock()
}

func (h *interactionHub) fallbackIDLocked() string {
	h.nextFallback++
	return fmt.Sprintf("interaction-%d", h.nextFallback)
}

func normalizeInteractionRequest(req harness.InteractionRequest) (harness.InteractionRequest, error) {
	if req.Ref.ID == "" {
		return req, harness.ErrInvalidInteraction
	}
	switch {
	case req.Kind == "" && req.Approval != nil:
		req.Kind = harness.InteractionApproval
	case req.Kind == "" && req.Question != nil:
		req.Kind = harness.InteractionQuestion
	}
	if req.Kind == harness.InteractionApproval && req.Approval == nil {
		return req, harness.ErrInvalidInteraction
	}
	if req.Kind == harness.InteractionQuestion && req.Question == nil {
		return req, harness.ErrInvalidInteraction
	}
	return req, nil
}

func (h *interactionHub) registerInTurn(runToken string, req harness.InteractionRequest, deliver func(harness.InteractionResponse) bool, notifyClosed func(harness.InteractionRef), afterResolved func()) error {
	if h == nil {
		return harness.ErrInvalidInteraction
	}
	var err error
	req, err = normalizeInteractionRequest(req)
	if err != nil {
		return err
	}
	if req.Ref.Harness == "" {
		req.Ref.Harness = h.id
	}
	h.mu.Lock()
	h.pending[req.Ref] = &pendingInteraction{
		request:       req,
		runToken:      runToken,
		deliver:       deliver,
		notifyClosed:  notifyClosed,
		afterResolved: afterResolved,
	}
	h.mu.Unlock()
	return nil
}

func (h *interactionHub) publishOutOfBand(req harness.InteractionRequest, deliver func(harness.InteractionResponse) bool) error {
	if h == nil {
		return harness.ErrInvalidInteraction
	}
	if req.Ref.Harness == "" {
		req.Ref.Harness = h.id
	}
	normalized, err := normalizeInteractionRequest(req)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.pending[normalized.Ref] = &pendingInteraction{
		request: normalized,
		deliver: deliver,
	}
	observers := make([]func(harness.InteractionRequest), 0, len(h.observers))
	for _, observer := range h.observers {
		observers = append(observers, observer)
	}
	h.mu.Unlock()
	for _, observer := range observers {
		observer(normalized)
	}
	return nil
}

func (h *interactionHub) subscribe(observer func(harness.InteractionRequest)) func() {
	if h == nil || observer == nil {
		return func() {}
	}
	h.mu.Lock()
	id := h.nextObserver
	h.nextObserver++
	h.observers[id] = observer
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.observers, id)
			h.mu.Unlock()
		})
	}
}

func validApprovalDecision(decision harness.ApprovalDecision) bool {
	switch decision {
	case harness.ApprovalAllowOnce, harness.ApprovalAllowAlways, harness.ApprovalDeny:
		return true
	default:
		return false
	}
}

func containsApprovalDecision(options []harness.ApprovalDecision, decision harness.ApprovalDecision) bool {
	return slices.Contains(options, decision)
}

func (h *interactionHub) resolve(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if h == nil {
		return "", harness.ErrInvalidInteraction
	}
	if ref.Harness != h.id || strings.TrimSpace(ref.ID) == "" {
		return "", harness.ErrInvalidInteraction
	}
	if (response.Approval == nil) == (response.Question == nil) {
		return "", harness.ErrInvalidInteraction
	}
	if response.Approval != nil && !validApprovalDecision(response.Approval.Decision) {
		return "", harness.ErrInvalidInteraction
	}
	if response.Question != nil && response.Question.Cancel && len(response.Question.Answers) > 0 {
		return "", harness.ErrInvalidInteraction
	}

	h.mu.Lock()
	approvals, questions := h.approvals, h.questions
	pending := h.pending[ref]
	h.mu.Unlock()
	if response.Approval != nil && !approvals {
		return "", harness.ErrUnsupported
	}
	if response.Question != nil && !questions {
		return "", harness.ErrUnsupported
	}
	if pending == nil {
		return harness.ResolutionNotFound, nil
	}

	h.mu.Lock()
	if pending.resolved {
		h.mu.Unlock()
		return harness.ResolutionAlreadyResolved, nil
	}
	if pending.request.Kind == harness.InteractionApproval && response.Approval == nil {
		h.mu.Unlock()
		return "", harness.ErrInvalidInteraction
	}
	if pending.request.Kind == harness.InteractionQuestion {
		if response.Question == nil {
			h.mu.Unlock()
			return "", harness.ErrInvalidInteraction
		}
		if response.Question.Cancel && (pending.request.Question == nil || !pending.request.Question.CanCancel) {
			h.mu.Unlock()
			return "", harness.ErrInvalidInteraction
		}
	}
	if pending.request.Kind == harness.InteractionApproval && pending.request.Approval != nil {
		if opts := pending.request.Approval.Options; len(opts) > 0 && !containsApprovalDecision(opts, response.Approval.Decision) {
			h.mu.Unlock()
			return "", harness.ErrInvalidInteraction
		}
	}
	pending.resolved = true
	deliver := pending.deliver
	notifyClosed := pending.notifyClosed
	afterResolved := pending.afterResolved
	h.mu.Unlock()

	// Emit InteractionClosed before delivering the decision/answer so a
	// provider that completes synchronously cannot close Done first.
	if notifyClosed != nil {
		notifyClosed(ref)
	}
	delivered := true
	if deliver != nil {
		delivered = deliver(response)
	}
	if !delivered {
		return harness.ResolutionNotFound, nil
	}
	if afterResolved != nil {
		afterResolved()
	}
	return harness.ResolutionAccepted, nil
}

// detachRun marks every unresolved in-turn interaction for runToken resolved
// and returns their refs so the run can emit InteractionClosed before Done.
func (h *interactionHub) detachRun(runToken string) []harness.InteractionRef {
	return h.detachRunKind(runToken, "")
}

func (h *interactionHub) detachRunKind(runToken string, kind harness.InteractionKind) []harness.InteractionRef {
	if h == nil || runToken == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var refs []harness.InteractionRef
	for ref, pending := range h.pending {
		if pending.runToken != runToken || pending.resolved {
			continue
		}
		if kind != "" && pending.request.Kind != kind {
			continue
		}
		pending.resolved = true
		refs = append(refs, ref)
	}
	return refs
}

// Synthetic host implementation shared by adapters using the synthetic seam.
type syntheticTurnHost struct {
	sink     *eventSink
	hub      *interactionHub
	runToken string
}

func (h *syntheticTurnHost) Emit(event harness.Event) {
	if requested, ok := event.(harness.InteractionRequested); ok &&
		requested.Request.Ref.Harness == "" && h.hub != nil {
		requested.Request.Ref.Harness = h.hub.id
		event = requested
	}
	h.sink.Emit(event)
}

func (h *syntheticTurnHost) RegisterInteraction(request harness.InteractionRequest, deliver func(harness.InteractionResponse) bool, afterResolved func()) error {
	return h.hub.registerInTurn(h.runToken, request, deliver, h.NotifyClosed, afterResolved)
}

func (h *syntheticTurnHost) NotifyClosed(ref harness.InteractionRef) {
	h.sink.Emit(harness.InteractionClosed{Ref: ref})
}

func (h *syntheticTurnHost) Complete(completion harness.Completion) {
	completeRunSink(h.sink, h.hub, h.runToken, completion)
}

func (h *syntheticTurnHost) Done() <-chan harness.Completion { return h.sink.Done() }

func (h *syntheticTurnHost) Ended() bool { return h.sink.Ended() }

// capabilityRun gates synthetic Run controls with the adapter capability
// descriptor, matching the contract's advisory preflight behavior.
type capabilityRun struct {
	run  harness.Run
	caps harness.Capabilities
}

func gateSyntheticRun(run harness.Run, caps harness.Capabilities) harness.Run {
	if run == nil {
		return nil
	}
	return &capabilityRun{run: run, caps: caps}
}

func (r *capabilityRun) Cancel()                         { r.run.Cancel() }
func (r *capabilityRun) Done() <-chan harness.Completion { return r.run.Done() }
func (r *capabilityRun) Steer(prompt string, attachments []harness.Attachment) bool {
	if !r.caps.Controls.Steer {
		return false
	}
	return r.run.Steer(prompt, attachments)
}
func (r *capabilityRun) StopTask(taskID string) bool {
	if !r.caps.Controls.StopTask || taskID == "" {
		return false
	}
	return r.run.StopTask(taskID)
}

var legacyRunSeq atomic.Uint64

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

// formatHandoffTurns renders neutral handoff context into a portable snapshot
// that adapters can materialize outside the workspace.
func formatHandoffTurns(handoff harness.HandoffContext) string {
	var b strings.Builder
	for _, turn := range handoff.Turns {
		role := "Assistant"
		if turn.IsUser {
			role = "User"
		}
		b.WriteString("## ")
		b.WriteString(role)
		b.WriteString("\n")
		if text := strings.TrimSpace(turn.Text); text != "" {
			b.WriteString(text)
			b.WriteString("\n")
		}
		for _, reasoning := range turn.Reasoning {
			if trimmed := strings.TrimSpace(reasoning); trimmed != "" {
				b.WriteString("[reasoning] ")
				b.WriteString(trimmed)
				b.WriteString("\n")
			}
		}
		for _, tool := range turn.Tools {
			label := firstNonEmptyString(tool.Label, tool.Summary, string(tool.Action), tool.Kind, "tool")
			b.WriteString("[tool] ")
			b.WriteString(label)
			if target := strings.TrimSpace(tool.Target); target != "" {
				b.WriteString(" · ")
				b.WriteString(target)
			}
			b.WriteString("\n")
		}
		if turn.Usage != nil {
			fmt.Fprintf(&b, "[usage] input=%d output=%d total=%d\n", turn.Usage.InputTokens, turn.Usage.OutputTokens, turn.Usage.TotalTokens)
		}
		b.WriteString("\n")
	}
	if note := strings.TrimSpace(handoff.Note); note != "" {
		b.WriteString("## Note\n")
		b.WriteString(note)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// formatAttachmentPrompt mirrors the legacy attachment notice lines so
// adapters move the decoration from Engine into the adapter boundary.
func formatAttachmentPrompt(prompt string, lines []string) string {
	if len(lines) == 0 {
		return prompt
	}
	if strings.TrimSpace(prompt) != "" {
		return prompt + "\n\n" + strings.Join(lines, "\n")
	}
	return strings.Join(lines, "\n")
}

const claudeReviewPrompt = "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files."

// expandClaudeSlashPrompt applies the built-in /review fallback unless Claude
// advertised a native review command for this workspace.
func expandClaudeSlashPrompt(prompt string, commands []harness.Command) string {
	name, args := SplitSlashCommand(prompt)
	if name != "review" {
		return prompt
	}
	for _, command := range commands {
		if command.Name == name && command.Builtin != "review" {
			return prompt
		}
	}
	if args != "" {
		return claudeReviewPrompt + "\n\n" + args
	}
	return claudeReviewPrompt
}

func claudeAugmentCommands(commands []harness.Command) []harness.Command {
	seen := map[string]bool{}
	out := make([]harness.Command, 0, len(commands)+2)
	add := func(command harness.Command) {
		command.Name = strings.TrimSpace(command.Name)
		command.Name = strings.TrimPrefix(command.Name, normalizeCommandTrigger(command.Trigger))
		if command.Name == "" {
			return
		}
		command.Trigger = normalizeCommandTrigger(command.Trigger)
		key := strings.ToLower(command.Trigger) + "\x00" + strings.ToLower(command.Name)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, command)
	}
	for _, command := range commands {
		command.Trigger = normalizeCommandTrigger(command.Trigger)
		if command.Builtin == "" && IsGoalCommand(ProviderClaude, "/"+command.Name) {
			command.Builtin = "goal"
		}
		add(command)
	}
	add(harness.Command{Name: "compact", Trigger: "/", Builtin: "compact"})
	add(harness.Command{Name: "review", Trigger: "/", Builtin: "review"})
	return out
}

func normalizeCommandTrigger(raw string) string {
	if trigger := strings.TrimSpace(raw); trigger != "" {
		return trigger
	}
	return "/"
}

func claudeBuiltinCommands() []harness.Command {
	return claudeAugmentCommands(nil)
}
