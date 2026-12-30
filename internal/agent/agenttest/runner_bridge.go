package agenttest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"cove/internal/agent"
	"cove/internal/harness"
)

// RunnerOverlayOptions configures a test-only bridge that drives a legacy
// scripted agent.Runner through a harness.Adapter's BeginTurn seam. Tests use
// this to keep synthetic legacy runner fixtures while production Engine turns
// always route through injected adapters.
type RunnerOverlayOptions struct {
	Runner                 func() agent.Runner
	HookURL                func(threadID string) string
	SessionCacheGeneration func(threadID string) string
	ThreadCommands         func(threadID string) []agent.SlashCommand
}

// OverlayLegacyRunnerRegistry wraps base adapters so their turns use a legacy
// agent.Runner when opts.Runner returns a non-ExecRunner scripted test runner.
// It is test support only and is never wired by production hosts.
func OverlayLegacyRunnerRegistry(base harness.Registry, opts RunnerOverlayOptions) harness.Registry {
	if base == nil {
		return nil
	}
	if opts.Runner == nil {
		return base
	}
	overlay := &legacyOverlayRegistry{base: base, byID: map[string]harness.Adapter{}}
	for _, adapter := range base.All() {
		if adapter == nil {
			continue
		}
		wrapped := &legacyOverlayAdapter{
			Adapter:        adapter,
			opts:           opts,
			threadCommands: map[string][]harness.Command{},
			goals:          map[string]harness.Goal{},
		}
		overlay.adapters = append(overlay.adapters, wrapped)
		overlay.byID[string(adapter.ID())] = wrapped
	}
	return overlay
}

type legacyOverlayRegistry struct {
	base     harness.Registry
	adapters []harness.Adapter
	byID     map[string]harness.Adapter
}

func (r *legacyOverlayRegistry) Resolve(id string) (harness.Adapter, error) {
	adapter, err := r.base.Resolve(id)
	if err != nil {
		return nil, err
	}
	if wrapped, ok := r.byID[string(adapter.ID())]; ok {
		return wrapped, nil
	}
	return adapter, nil
}

func (r *legacyOverlayRegistry) All() []harness.Adapter {
	return slices.Clone(r.adapters)
}

func (r *legacyOverlayRegistry) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return r.base.SubscribeInteractions(observer)
}

func (r *legacyOverlayRegistry) Close(ctx context.Context) error {
	return r.base.Close(ctx)
}

type legacyOverlayAdapter struct {
	harness.Adapter
	opts           RunnerOverlayOptions
	mu             sync.Mutex
	threadCommands map[string][]harness.Command
	goals          map[string]harness.Goal
	runs           []*bridgeRun
	scopedRefs     map[harness.InteractionRef]harness.InteractionRef
	unscopedRefs   map[harness.InteractionRef]harness.InteractionRef
}

// unwrapRef maps a test bridge's run-scoped interaction ref back to the
// legacy ID the scripted runner and Engine tests use, remembering the mapping
// so ResolveInteraction can route back to the scoped resolver.
func (a *legacyOverlayAdapter) unwrapRef(ref harness.InteractionRef) (harness.InteractionRef, bool) {
	if !strings.HasPrefix(ref.ID, "run-") {
		return ref, false
	}
	idx := strings.Index(ref.ID, ":")
	if idx < 0 {
		return ref, false
	}
	unscoped := ref
	unscoped.ID = ref.ID[idx+1:]
	a.mu.Lock()
	if a.scopedRefs == nil {
		a.scopedRefs = map[harness.InteractionRef]harness.InteractionRef{}
		a.unscopedRefs = map[harness.InteractionRef]harness.InteractionRef{}
	}
	a.scopedRefs[unscoped] = ref
	a.unscopedRefs[ref] = unscoped
	a.mu.Unlock()
	return unscoped, true
}

func (a *legacyOverlayAdapter) scopedRef(ref harness.InteractionRef) harness.InteractionRef {
	a.mu.Lock()
	defer a.mu.Unlock()
	if scoped, ok := a.scopedRefs[ref]; ok {
		return scoped
	}
	return ref
}

func (a *legacyOverlayAdapter) wrapEvent(ev harness.Event, emit func(harness.Event)) {
	switch typed := ev.(type) {
	case harness.InteractionRequested:
		if unscoped, ok := a.unwrapRef(typed.Request.Ref); ok {
			typed.Request.Ref = unscoped
			emit(typed)
			return
		}
	case harness.InteractionClosed:
		a.mu.Lock()
		unscoped, ok := a.unscopedRefs[typed.Ref]
		a.mu.Unlock()
		if ok {
			typed.Ref = unscoped
			emit(typed)
			return
		}
	}
	emit(ev)
}

func (a *legacyOverlayAdapter) currentRunner() agent.Runner {
	if a.opts.Runner == nil {
		return nil
	}
	runner := a.opts.Runner()
	if runner == nil {
		return nil
	}
	if _, ok := runner.(*agent.ExecRunner); ok {
		return nil
	}
	return runner
}

func (a *legacyOverlayAdapter) Catalog(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
	catalog, err := a.Adapter.Catalog(ctx, scope)
	if err != nil || string(a.Adapter.ID()) != "grok" || scope.Session == nil || scope.Session.ID == "" {
		return catalog, err
	}
	a.mu.Lock()
	_, hasGoal := a.goals[scope.Session.ID]
	hasClear := false
	for _, control := range catalog.Goal.Controls {
		if control.Action == "clear" {
			hasClear = true
			break
		}
	}
	a.mu.Unlock()
	if hasGoal && !hasClear {
		catalog.Goal.Controls = append(catalog.Goal.Controls, harness.GoalControl{
			Action: "clear", LabelKey: "goal.clear", Command: "/goal clear",
		})
	}
	return catalog, nil
}

func (a *legacyOverlayAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if normalizer, ok := a.Adapter.(harness.OptionNormalizer); ok {
		return normalizer.NormalizeOptions(ctx, scope, in)
	}
	return in, harness.ErrUnsupported
}

func (a *legacyOverlayAdapter) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
	return a.Adapter.DiscoverCommands(ctx, scope)
}

func (a *legacyOverlayAdapter) ReleaseThread(ctx context.Context, threadID string) {
	a.Adapter.ReleaseThread(ctx, threadID)
	if runner := a.currentRunner(); runner != nil {
		if closer, ok := runner.(interface{ CloseThread(string) }); ok {
			closer.CloseThread(threadID)
		}
	}
}

func (a *legacyOverlayAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	runner := a.currentRunner()
	if runner == nil {
		return a.Adapter.BeginTurn(ctx, req, emit)
	}
	token := fmt.Sprintf("run-%d", legacyRunSeq.Add(1))
	run := &bridgeRun{
		adapter:        a,
		adapterID:      a.Adapter.ID(),
		threadID:       req.ThreadID,
		workspaceDir:   req.WorkspaceDir,
		runToken:       token,
		emit:           emit,
		done:           make(chan harness.Completion, 1),
		handleReady:    make(chan struct{}),
		resolvers:      map[string]*bridgeResolver{},
		initialSession: req.Session.Ref.ID,
	}
	legacyReq := a.legacyRunRequest(req)
	handle, err := runner.Start(ctx, legacyReq, func(ev agent.Event) {
		run.handleLegacyEvent(ev)
	})
	if err != nil {
		return nil, err
	}
	if handle == nil {
		return nil, fmt.Errorf("%w: legacy runner returned nil handle", harness.ErrUnsupported)
	}
	a.mu.Lock()
	a.runs = append(a.runs, run)
	a.mu.Unlock()
	run.attachHandle(handle)
	go run.waitDone(handle)
	return run, nil
}

func (a *legacyOverlayAdapter) observe(threadID string, ev harness.Event) {
	switch typed := ev.(type) {
	case harness.CommandsChanged:
		a.mu.Lock()
		a.threadCommands[threadID] = slices.Clone(typed.Commands)
		a.mu.Unlock()
	case harness.GoalChanged:
		if typed.Session != nil && typed.Session.ID != "" {
			a.mu.Lock()
			if typed.Goal == nil {
				delete(a.goals, typed.Session.ID)
			} else {
				a.goals[typed.Session.ID] = *typed.Goal
			}
			a.mu.Unlock()
		}
	}
}

func (a *legacyOverlayAdapter) legacyRunRequest(req harness.TurnRequest) agent.RunRequest {
	provider := agent.Provider(a.Adapter.ID())
	prompt := req.Prompt
	var images, files, lines []string
	for _, attachment := range req.Attachments {
		if attachment.Kind == harness.AttachmentFile && strings.EqualFold(attachment.MIMEType, "inode/directory") {
			lines = append(lines, fmt.Sprintf("[Attached folder: %s]", attachment.Path))
			continue
		}
		switch attachment.Kind {
		case harness.AttachmentImage:
			images = append(images, attachment.Path)
			lines = append(lines, fmt.Sprintf("[Attached image: %s]", attachment.Path))
		case harness.AttachmentFile:
			files = append(files, attachment.Path)
			lines = append(lines, fmt.Sprintf("[Attached file: %s]", attachment.Path))
		}
	}
	if len(lines) > 0 {
		prompt = formatAttachmentPrompt(prompt, lines)
	}
	if provider != agent.ProviderCodex {
		var commands []agent.SlashCommand
		if a.opts.ThreadCommands != nil {
			commands = a.opts.ThreadCommands(req.ThreadID)
		}
		if len(commands) > 0 {
			prompt = expandSlashPrompt(provider, commands, prompt)
		} else {
			a.mu.Lock()
			harnessCommands := slices.Clone(a.threadCommands[req.ThreadID])
			a.mu.Unlock()
			legacy := make([]agent.SlashCommand, 0, len(harnessCommands))
			for _, command := range harnessCommands {
				legacy = append(legacy, agent.SlashCommand{
					Name: command.Name, Description: command.Description, InputHint: command.InputHint,
					Trigger: command.Trigger, Builtin: command.Builtin,
				})
			}
			prompt = expandSlashPrompt(provider, legacy, prompt)
		}
	}
	if req.Handoff != nil && req.Handoff.Note != "" {
		prompt = req.Handoff.Note + prompt
	}
	legacy := agent.RunRequest{
		MonitorTasks:  true,
		Provider:      provider,
		WorktreePath:  req.WorkspaceDir,
		Prompt:        prompt,
		Images:        images,
		Files:         files,
		Model:         string(req.Model),
		Effort:        string(req.Effort),
		ServiceTier:   string(req.ServiceTier),
		Mode:          agent.PermissionMode(req.PermissionMode),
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
	if len(req.MCPServers) > 0 {
		legacy.MCPServers = make([]map[string]any, 0, len(req.MCPServers))
		for _, server := range req.MCPServers {
			legacy.MCPServers = append(legacy.MCPServers, map[string]any(server))
		}
	}
	if req.Handoff != nil {
		legacy.HandoffSnapshot = formatHandoffTurns(*req.Handoff)
	}
	if legacy.SessionID != "" && !legacy.ForkSession {
		a.mu.Lock()
		if goal, ok := a.goals[legacy.SessionID]; ok {
			copied := goal
			legacy.SessionGoal = &copied
		}
		a.mu.Unlock()
	}
	if a.opts.HookURL != nil {
		legacy.HookURL = a.opts.HookURL(req.ThreadID)
	}
	if a.opts.SessionCacheGeneration != nil {
		legacy.SessionCacheGeneration = a.opts.SessionCacheGeneration(req.ThreadID)
	} else {
		legacy.SessionCacheGeneration = "legacy-" + req.ThreadID
	}
	return legacy
}

var legacyRunSeq atomic.Int64

type bridgeResolver struct {
	kind      harness.InteractionKind
	resolve   func(harness.InteractionResponse) bool
	resolved  bool
	delivered bool
}

type bridgeRun struct {
	adapter      *legacyOverlayAdapter
	adapterID    harness.ID
	threadID     string
	workspaceDir string
	runToken     string

	emitMu  sync.Mutex
	ended   bool
	emit    func(harness.Event)
	session *harness.SessionRef

	mu          sync.Mutex
	handle      *agent.RunHandle
	handleReady chan struct{}
	resolvers   map[string]*bridgeResolver

	initialSession string
	errorText      string
	outcome        harness.Outcome
	cancelOnce     sync.Once
	cancelled      bool
	done           chan harness.Completion
	doneOnce       sync.Once
}

func (r *bridgeRun) attachHandle(handle *agent.RunHandle) {
	r.mu.Lock()
	r.handle = handle
	r.mu.Unlock()
	close(r.handleReady)
}

func (r *bridgeRun) legacyHandle() *agent.RunHandle {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.handle
}

func (r *bridgeRun) waitDone(handle *agent.RunHandle) {
	<-handle.Done()
	r.mu.Lock()
	outcome := r.outcome
	errorText := r.errorText
	cancelled := r.cancelled
	r.mu.Unlock()
	completion := harness.Completion{Outcome: harness.OutcomeCompleted}
	switch {
	case outcome == harness.OutcomeInterrupted:
		completion = harness.Completion{Outcome: harness.OutcomeInterrupted}
	case errorText != "" || outcome == harness.OutcomeFailed:
		completion = harness.Completion{Outcome: harness.OutcomeFailed, Err: errorText}
	case cancelled || outcome == harness.OutcomeCancelled:
		completion = harness.Completion{Outcome: harness.OutcomeCancelled}
	}
	r.emitMu.Lock()
	if r.ended {
		r.emitMu.Unlock()
		return
	}
	r.ended = true
	r.emitMu.Unlock()
	r.doneOnce.Do(func() {
		r.done <- completion
		close(r.done)
	})
}

func (r *bridgeRun) emitEvent(ev harness.Event) {
	if ev == nil {
		return
	}
	if reset, ok := ev.(harness.SessionBound); ok && reset.Session.ID != "" {
		session := reset.Session
		r.mu.Lock()
		r.session = &session
		r.mu.Unlock()
	}
	r.adapter.observe(r.threadID, ev)
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	if r.ended {
		return
	}
	if r.emit != nil {
		r.adapter.wrapEvent(ev, r.emit)
	}
}

func (r *bridgeRun) handleLegacyEvent(ev agent.Event) {
	switch ev.Kind {
	case agent.EventDone:
		r.mu.Lock()
		if outcome := legacyTurnOutcome(ev.Outcome); outcome != "" {
			r.outcome = outcome
		}
		r.mu.Unlock()
		return
	case agent.EventError:
		r.mu.Lock()
		r.errorText = ev.Err
		if outcome := legacyTurnOutcome(ev.Outcome); outcome != "" {
			r.outcome = outcome
		}
		r.mu.Unlock()
		return
	case agent.EventTurnCompleted:
		return
	case agent.EventApproval:
		r.handleLegacyApproval(ev)
		return
	case agent.EventQuestions:
		r.handleLegacyQuestions(ev)
		return
	}
	if converted := legacyEventToHarness(r.adapterID, ev); converted != nil {
		r.emitEvent(converted)
	}
}

func (r *bridgeRun) sessionCopy() *harness.SessionRef {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session == nil {
		return nil
	}
	copied := *r.session
	return &copied
}

func (r *bridgeRun) scopedID(original string) string {
	if strings.TrimSpace(original) == "" {
		original = fmt.Sprintf("i%d", len(r.resolvers)+1)
	}
	return r.runToken + ":" + original
}

func (r *bridgeRun) handleLegacyApproval(ev agent.Event) {
	legacyID := ev.ApprovalID
	ref := harness.InteractionRef{Harness: r.adapterID, ID: r.scopedID(legacyID)}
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
		if tool := firstNonEmpty(ev.ToolLabel, ev.ToolKind); tool != "" {
			params = append(params, harness.ApprovalParam{Key: "tool", Value: tool})
		}
	}
	if !hasCommand && strings.TrimSpace(ev.ToolCommand) != "" {
		params = append(params, harness.ApprovalParam{Key: "command", Value: ev.ToolCommand})
	}
	var options []harness.ApprovalDecision
	for _, decision := range ev.ApprovalOptions {
		switch decision {
		case agent.ApprovalAllowOnce:
			options = append(options, harness.ApprovalAllowOnce)
		case agent.ApprovalAllowAlways:
			options = append(options, harness.ApprovalAllowAlways)
		case agent.ApprovalDeny:
			options = append(options, harness.ApprovalDeny)
		}
	}
	request := harness.InteractionRequest{
		Ref:          ref,
		Kind:         harness.InteractionApproval,
		ThreadID:     r.threadID,
		Session:      r.sessionCopy(),
		WorkspaceDir: r.workspaceDir,
		Approval: &harness.ApprovalRequest{
			ToolID: ev.ToolID, Headline: ev.ApprovalHeadline, Risk: ev.ApprovalRisk,
			Note: ev.ApprovalNote, Params: params, Options: options,
		},
	}
	resolver := &bridgeResolver{
		kind: harness.InteractionApproval,
		resolve: func(response harness.InteractionResponse) bool {
			if response.Approval == nil {
				return false
			}
			decision, ok := harnessToLegacyApproval(response.Approval.Decision)
			if !ok {
				return false
			}
			handle := r.waitHandle()
			if handle == nil {
				return false
			}
			return handle.ResolveApproval(legacyID, decision)
		},
	}
	r.mu.Lock()
	if r.resolvers == nil {
		r.resolvers = map[string]*bridgeResolver{}
	}
	r.resolvers[ref.ID] = resolver
	r.mu.Unlock()
	r.emitEvent(harness.InteractionRequested{Request: request})
}

func (r *bridgeRun) handleLegacyQuestions(ev agent.Event) {
	if len(ev.Questions) == 0 {
		if ev.QuestionRequest != nil {
			ev.QuestionRequest.Reply(nil)
		}
		if ev.QuestionRequest == nil && ev.QuestionID == "" && ev.AsyncQuestionID == "" {
			r.mu.Lock()
			var closed []harness.InteractionRef
			for id, resolver := range r.resolvers {
				if resolver != nil && resolver.kind == harness.InteractionQuestion {
					delete(r.resolvers, id)
					closed = append(closed, harness.InteractionRef{Harness: r.adapterID, ID: id})
				}
			}
			r.mu.Unlock()
			for _, ref := range closed {
				r.emitEvent(harness.InteractionClosed{Ref: ref})
			}
			return
		}
		refID := firstNonEmpty(ev.QuestionID, ev.AsyncQuestionID)
		if refID != "" {
			r.emitEvent(harness.InteractionClosed{Ref: harness.InteractionRef{Harness: r.adapterID, ID: r.scopedID(refID)}})
		}
		return
	}
	originalID := firstNonEmpty(ev.QuestionID, ev.AsyncQuestionID)
	ref := harness.InteractionRef{Harness: r.adapterID, ID: r.scopedID(originalID)}
	responder := ev.QuestionRequest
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
	resolver := &bridgeResolver{
		kind: harness.InteractionQuestion,
		resolve: func(response harness.InteractionResponse) bool {
			if response.Question == nil {
				return false
			}
			if responder != nil {
				if response.Question.Cancel {
					if responder.Pending() {
						return responder.Reply(nil)
					}
					return false
				}
				if !responder.Pending() {
					return false
				}
				return responder.Reply(response.Question.Answers)
			}
			handle := r.waitHandle()
			if handle == nil {
				return false
			}
			if response.Question.Cancel {
				_ = handle.ResolveUserInput(originalID, "")
				return true
			}
			text := harness.FormatQuestionReply(ev.Questions, response.Question.Answers, "Other")
			_ = handle.ResolveUserInput(originalID, text)
			return true
		},
	}
	r.mu.Lock()
	if r.resolvers == nil {
		r.resolvers = map[string]*bridgeResolver{}
	}
	r.resolvers[ref.ID] = resolver
	r.mu.Unlock()
	r.emitEvent(harness.InteractionRequested{Request: request})
}
func (r *bridgeRun) waitHandle() *agent.RunHandle {
	select {
	case <-r.handleReady:
		return r.legacyHandle()
	default:
	}
	<-r.handleReady
	return r.legacyHandle()
}

func (a *legacyOverlayAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	scoped := a.scopedRef(ref)
	if run := a.findRun(scoped); run != nil {
		run.mu.Lock()
		resolver := run.resolvers[scoped.ID]
		if resolver == nil {
			run.mu.Unlock()
			return a.resolveBaseOrNotFound(ctx, scoped, response)
		}
		if resolver.resolved {
			run.mu.Unlock()
			return harness.ResolutionAlreadyResolved, nil
		}
		resolver.resolved = true
		run.mu.Unlock()
		if !resolver.resolve(response) {
			run.mu.Lock()
			resolver.resolved = false
			run.mu.Unlock()
			return a.resolveBaseOrNotFound(ctx, scoped, response)
		}
		run.emitEvent(harness.InteractionClosed{Ref: scoped})
		return harness.ResolutionAccepted, nil
	}
	return a.resolveBaseOrNotFound(ctx, scoped, response)
}

func (a *legacyOverlayAdapter) findRun(ref harness.InteractionRef) *bridgeRun {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, run := range a.runs {
		if run == nil {
			continue
		}
		run.mu.Lock()
		_, ok := run.resolvers[ref.ID]
		run.mu.Unlock()
		if ok {
			return run
		}
	}
	return nil
}

func (a *legacyOverlayAdapter) resolveBaseOrNotFound(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	if a.currentRunner() != nil {
		// Legacy scripted test runners may not install an interactive resolver;
		// mimic the historical host bridge which accepted canonical resolution.
		return harness.ResolutionAccepted, nil
	}
	return a.Adapter.ResolveInteraction(ctx, ref, response)
}
func (a *legacyOverlayAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return a.Adapter.SubscribeInteractions(observer)
}

func (r *bridgeRun) Cancel() {
	r.cancelOnce.Do(func() {
		r.mu.Lock()
		r.cancelled = true
		handle := r.handle
		r.mu.Unlock()
		if handle != nil {
			handle.Cancel()
		}
	})
}

func (r *bridgeRun) Steer(prompt string, attachments []harness.Attachment) bool {
	handle := r.legacyHandle()
	if handle == nil {
		return false
	}
	text, images, ok := legacySteerInput(prompt, attachments)
	if !ok {
		return false
	}
	return handle.Steer(text, images)
}

func (r *bridgeRun) StopTask(taskID string) bool {
	handle := r.legacyHandle()
	if handle == nil {
		return false
	}
	return handle.StopTask(taskID)
}

func (r *bridgeRun) Done() <-chan harness.Completion { return r.done }

func legacyTurnOutcome(outcome agent.TurnOutcome) harness.Outcome {
	switch outcome {
	case agent.TurnCancelled:
		return harness.OutcomeCancelled
	case agent.TurnInterrupted:
		return harness.OutcomeInterrupted
	case agent.TurnFailed:
		return harness.OutcomeFailed
	default:
		return ""
	}
}

func harnessToLegacyApproval(decision harness.ApprovalDecision) (agent.ApprovalDecision, bool) {
	switch decision {
	case harness.ApprovalAllowOnce:
		return agent.ApprovalAllowOnce, true
	case harness.ApprovalAllowAlways:
		return agent.ApprovalAllowAlways, true
	case harness.ApprovalDeny:
		return agent.ApprovalDeny, true
	default:
		return agent.ApprovalDeny, false
	}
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

func formatAttachmentPrompt(prompt string, lines []string) string {
	if len(lines) == 0 {
		return prompt
	}
	if strings.TrimSpace(prompt) != "" {
		return prompt + "\n\n" + strings.Join(lines, "\n")
	}
	return strings.Join(lines, "\n")
}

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
			label := firstNonEmpty(tool.Label, tool.Summary, string(tool.Action), tool.Kind, "tool")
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

const reviewSlashPrompt = "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files."

func expandSlashPrompt(provider agent.Provider, commands []agent.SlashCommand, prompt string) string {
	name, args := agent.SplitSlashCommand(prompt)
	if name != "review" || provider == agent.ProviderCodex {
		return prompt
	}
	for _, command := range commands {
		if command.Name == name && command.Builtin != "review" {
			return prompt
		}
	}
	if args != "" {
		return reviewSlashPrompt + "\n\n" + args
	}
	return reviewSlashPrompt
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func legacyEventToHarness(adapterID harness.ID, ev agent.Event) harness.Event {
	switch ev.Kind {
	case agent.EventSession:
		if ev.SessionID == "" {
			return nil
		}
		return harness.SessionBound{Session: harness.SessionRef{Harness: adapterID, ID: ev.SessionID}}
	case agent.EventSessionInfo:
		var session *harness.SessionRef
		if ev.SessionID != "" {
			ref := harness.SessionRef{Harness: adapterID, ID: ev.SessionID}
			session = &ref
		}
		return harness.SessionInfo{Session: session, Title: ev.SessionTitle}
	case agent.EventThinking:
		return harness.ReasoningDelta{BlockID: ev.BlockID, Text: ev.Text, Replace: ev.ReplaceBlock}
	case agent.EventText:
		return harness.TextDelta{TextID: ev.TextID, BlockID: ev.BlockID, Text: ev.Text, Replace: ev.ReplaceBlock}
	case agent.EventToolStart, agent.EventToolUpdate, agent.EventToolEnd:
		phase := harness.ToolStarted
		switch ev.Kind {
		case agent.EventToolUpdate:
			phase = harness.ToolUpdated
		case agent.EventToolEnd:
			phase = harness.ToolFinished
		}
		return harness.ToolEvent{
			Phase: phase, ID: ev.ToolID, ParentID: ev.ToolParentID, BlockID: ev.BlockID,
			Kind: ev.ToolKind, Action: harness.ToolAction(ev.ToolAction), Target: ev.ToolTarget,
			Summary: ev.ToolSummary, Label: ev.ToolLabel, HookName: ev.ToolHookName,
			Command: ev.ToolCommand, Output: ev.ToolDetail, Meta: ev.ToolMeta,
			ExitCode: ev.ToolExitCode, Failed: ev.ToolError, Images: slices.Clone(ev.ToolImages),
		}
	case agent.EventToolDiscard:
		return harness.ToolDiscarded{ID: ev.ToolID}
	case agent.EventPlan:
		return harness.PlanUpdated{Steps: slices.Clone(ev.PlanSteps)}
	case agent.EventUsage:
		if ev.Usage == nil {
			return nil
		}
		return harness.UsageUpdated{Usage: harness.Usage(*ev.Usage)}
	case agent.EventStatus:
		args := make(map[string]any, len(ev.StatusArgs))
		for k, v := range ev.StatusArgs {
			args[k] = v
		}
		return harness.StatusNote{Key: ev.StatusKey, Args: args, Text: ev.Text}
	case agent.EventLog:
		return harness.LogEntry{Name: string(adapterID), Level: "info", Text: ev.Text}
	case agent.EventCommands:
		commands := make([]harness.Command, 0, len(ev.Commands))
		for _, command := range ev.Commands {
			trigger := strings.TrimSpace(command.Trigger)
			if trigger == "" {
				trigger = "/"
			}
			commands = append(commands, harness.Command{
				Name: command.Name, Description: command.Description, InputHint: command.InputHint,
				Trigger: trigger, Builtin: command.Builtin,
			})
		}
		return harness.CommandsChanged{Commands: commands}
	case agent.EventSuggestions:
		return harness.SuggestionsUpdated{Suggestions: slices.Clone(ev.Suggestions)}
	case agent.EventSessionConfig:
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
				ID: harness.PermissionModeID(mode.ID), LabelKey: mode.LabelKey, Label: label,
				DescriptionKey: mode.DescKey, Description: mode.Description, Danger: mode.Danger,
			})
		}
		out.CurrentPermissionMode = harness.PermissionModeID(ev.SessionConfig.Mode)
		for _, tier := range ev.SessionConfig.ServiceTiers {
			out.ServiceTiers = append(out.ServiceTiers, harness.ServiceTierOption{
				ID: harness.ServiceTierID(tier.ID), Label: firstNonEmpty(tier.Name, tier.ID),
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
				ID: harness.ContextWindowID(ev.SessionConfig.ContextWindow.Current), Label: label,
			}
		}
		return out
	case agent.EventBackgroundTasks:
		return harness.BackgroundTasksChanged{Tasks: slices.Clone(ev.Tasks)}
	case agent.EventGoal:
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
	case agent.EventGoalFallback:
		return harness.GoalUnsupported{Command: ev.Text}
	}
	return nil
}
