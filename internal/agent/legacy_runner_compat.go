package agent

import (
	"context"
	"fmt"
	"mime"
	"path/filepath"
	"strings"
	"sync"

	"cove/internal/harness"
)

// LegacyOverlayOptions configures the host compatibility seam that lets a
// legacy Runner (used by desktop tests and direct-runner consumers) execute
// Engine turns through a harness.Registry without Engine importing internal/agent.
type LegacyOverlayOptions struct {
	// Runner returns the current legacy runner. A nil *ExecRunner result
	// delegates to the underlying adapter instead.
	Runner func() Runner
	// HookURL optionally preserves the legacy RunRequest.HookURL field.
	HookURL func(threadID string) string
	// SessionCacheGeneration optionally preserves the legacy per-thread cache
	// generation field.
	SessionCacheGeneration func(threadID string) string
	// ThreadCommands optionally supplies the canonical thread command catalog
	// for legacy slash expansion compatibility in host tests.
	ThreadCommands func(threadID string) []SlashCommand
}

// OverlayLegacyRunnerRegistry wraps base adapters so turns use a legacy Runner
// while identity, catalogs, and persistence stay on the supplied Registry.
// Production hosts wire the production registry directly; this seam keeps UI
// and remote characterization tests on synthetic legacy runners during the
// adapter migration.
func OverlayLegacyRunnerRegistry(base harness.Registry, opts LegacyOverlayOptions) harness.Registry {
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
		wrapped.hub = newInteractionHub(adapter.ID(), adapter.Capabilities())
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
	return append([]harness.Adapter(nil), r.adapters...)
}

func (r *legacyOverlayRegistry) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return r.base.SubscribeInteractions(observer)
}

func (r *legacyOverlayRegistry) Close(ctx context.Context) error {
	return r.base.Close(ctx)
}

func (r *legacyOverlayRegistry) HookServer() *HookServer {
	if provider, ok := r.base.(interface{ HookServer() *HookServer }); ok {
		return provider.HookServer()
	}
	return nil
}

func (r *legacyOverlayRegistry) HookURL(threadID string) string {
	if provider, ok := r.base.(interface{ HookURL(string) string }); ok {
		return provider.HookURL(threadID)
	}
	return ""
}

func (r *legacyOverlayRegistry) HookURLFor(providerID, threadID string) string {
	if provider, ok := r.base.(interface{ HookURLFor(string, string) string }); ok {
		return provider.HookURLFor(providerID, threadID)
	}
	return ""
}

func (r *legacyOverlayRegistry) EnsureHookTransport(port string, handler func(HookEvent)) error {
	if provider, ok := r.base.(interface {
		EnsureHookTransport(string, func(HookEvent)) error
	}); ok {
		return provider.EnsureHookTransport(port, handler)
	}
	return nil
}

type legacyOverlayAdapter struct {
	harness.Adapter
	opts           LegacyOverlayOptions
	hub            *interactionHub
	mu             sync.Mutex
	threadCommands map[string][]harness.Command
	goals          map[string]harness.Goal
	scopedRefs     map[harness.InteractionRef]harness.InteractionRef
	unscopedRefs   map[harness.InteractionRef]harness.InteractionRef
}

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

func (a *legacyOverlayAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if normalizer, ok := a.Adapter.(harness.OptionNormalizer); ok {
		return normalizer.NormalizeOptions(ctx, scope, in)
	}
	catalog, err := a.Adapter.Catalog(ctx, scope)
	if err != nil {
		return harness.OptionSelection{}, err
	}
	out := in
	out.LegacyMode = nil
	find := func(raw string, match func(string) bool) bool {
		if raw == "" {
			return true
		}
		return match(strings.ToLower(strings.TrimSpace(raw)))
	}
	if out.Model != "" {
		found := harness.ModelID("")
		for _, model := range catalog.Models {
			if find(string(out.Model), func(s string) bool {
				return s == strings.ToLower(string(model.ID)) || s == strings.ToLower(model.Label)
			}) {
				found = model.ID
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		out.Model = found
	}
	if out.Effort != "" {
		found := harness.EffortID("")
		for _, model := range catalog.Models {
			if out.Model != "" && model.ID != out.Model {
				continue
			}
			for _, effort := range model.Efforts {
				if find(string(out.Effort), func(s string) bool {
					return s == strings.ToLower(string(effort.ID)) || s == strings.ToLower(effort.Label)
				}) {
					found = effort.ID
					break
				}
			}
			if found != "" {
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		out.Effort = found
	}
	if out.PermissionMode != "" {
		found := harness.PermissionModeID("")
		for _, option := range catalog.PermissionModes {
			if find(string(out.PermissionMode), func(s string) bool {
				return s == strings.ToLower(string(option.ID)) || s == strings.ToLower(option.Label)
			}) {
				found = option.ID
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		out.PermissionMode = found
	}
	if out.ServiceTier != "" {
		found := harness.ServiceTierID("")
		for _, tier := range catalog.ServiceTiers {
			if find(string(out.ServiceTier), func(s string) bool { return s == strings.ToLower(string(tier.ID)) || s == strings.ToLower(tier.Label) }) {
				found = tier.ID
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		out.ServiceTier = found
	}
	if out.ContextWindow != "" {
		found := harness.ContextWindowID("")
		for _, window := range catalog.ContextWindows {
			if find(string(out.ContextWindow), func(s string) bool {
				return s == strings.ToLower(string(window.ID)) || s == strings.ToLower(window.Label)
			}) {
				found = window.ID
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		out.ContextWindow = found
	}
	return out, nil
}

func (a *legacyOverlayAdapter) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
	if a.currentRunner() != nil {
		return nil, harness.ErrUnsupported
	}
	return a.Adapter.DiscoverCommands(ctx, scope)
}

func (a *legacyOverlayAdapter) currentRunner() Runner {
	if a.opts.Runner == nil {
		return nil
	}
	runner := a.opts.Runner()
	if runner == nil {
		return nil
	}
	if _, ok := runner.(*ExecRunner); ok {
		return nil
	}
	return runner
}

func (a *legacyOverlayAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	runner := a.currentRunner()
	if runner == nil {
		return a.Adapter.BeginTurn(ctx, req, emit)
	}
	legacyReq := a.legacyRunRequest(req)
	observe := func(ev harness.Event) { a.observe(req.ThreadID, ev) }
	wrappedEmit := func(ev harness.Event) { a.wrapEvent(ev, emit) }
	caps := a.Adapter.Capabilities()
	return beginLegacyHarnessTurn(
		ctx,
		a.Adapter.ID(),
		req,
		legacyReq,
		wrappedEmit,
		observe,
		a.hub,
		caps.Controls.Steer,
		caps.Controls.StopTask,
		nil,
		func(ctx context.Context, legacyReq RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return runner.Start(ctx, legacyReq, onEvent)
		},
		nil,
	)
}

func (a *legacyOverlayAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	a.mu.Lock()
	scoped, ok := a.scopedRefs[ref]
	a.mu.Unlock()
	if ok {
		ref = scoped
	}
	status, err := a.hub.resolve(ctx, ref, response)
	if err != nil {
		return status, err
	}
	if status == harness.ResolutionNotFound {
		if a.currentRunner() != nil {
			// Legacy test/characterization runners may not install an interactive
			// resolver; their canonical resolution still succeeded in Engine.
			return harness.ResolutionAccepted, nil
		}
		return a.Adapter.ResolveInteraction(ctx, ref, response)
	}
	return status, nil
}

func (a *legacyOverlayAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	unsubBase := a.Adapter.SubscribeInteractions(observer)
	unsubHub := a.hub.subscribe(observer)
	return func() {
		unsubBase()
		unsubHub()
	}
}

func (a *legacyOverlayAdapter) ReleaseThread(ctx context.Context, threadID string) {
	a.Adapter.ReleaseThread(ctx, threadID)
	if runner := a.currentRunner(); runner != nil {
		if closer, ok := runner.(interface{ CloseThread(string) }); ok {
			closer.CloseThread(threadID)
		}
	}
}

func (a *legacyOverlayAdapter) observe(threadID string, ev harness.Event) {
	switch typed := ev.(type) {
	case harness.CommandsChanged:
		a.mu.Lock()
		a.threadCommands[threadID] = append([]harness.Command(nil), typed.Commands...)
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

func (a *legacyOverlayAdapter) legacyRunRequest(req harness.TurnRequest) RunRequest {
	provider := Provider(a.Adapter.ID())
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
	a.mu.Lock()
	commands := append([]harness.Command(nil), a.threadCommands[req.ThreadID]...)
	a.mu.Unlock()
	var legacyCommands []SlashCommand
	if a.opts.ThreadCommands != nil {
		legacyCommands = a.opts.ThreadCommands(req.ThreadID)
	}
	if len(legacyCommands) > 0 {
		prompt = ExpandSlashCommandPrompt(provider, legacyCommands, prompt)
	} else if len(commands) > 0 {
		prompt = expandLegacyPrompt(provider, commands, prompt)
	} else if provider != ProviderCodex {
		prompt = expandLegacyPrompt(provider, nil, prompt)
	}
	if req.Handoff != nil {
		if req.Handoff.Note != "" {
			prompt = req.Handoff.Note + prompt
		}
	}
	legacy := RunRequest{
		MonitorTasks:  true,
		Provider:      provider,
		WorktreePath:  req.WorkspaceDir,
		Prompt:        prompt,
		Images:        images,
		Files:         files,
		Model:         string(req.Model),
		Effort:        string(req.Effort),
		ServiceTier:   string(req.ServiceTier),
		Mode:          PermissionMode(req.PermissionMode),
		AddDirs:       append([]string(nil), req.AddDirs...),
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

func expandLegacyPrompt(provider Provider, commands []harness.Command, prompt string) string {
	legacy := make([]SlashCommand, 0, len(commands))
	for _, command := range commands {
		legacy = append(legacy, SlashCommand{
			Name:        command.Name,
			Description: command.Description,
			InputHint:   command.InputHint,
			Trigger:     command.Trigger,
			Builtin:     command.Builtin,
		})
	}
	return ExpandSlashCommandPrompt(provider, legacy, prompt)
}

func attachmentMIMEType(attachment harness.Attachment) string {
	if strings.TrimSpace(attachment.MIMEType) != "" {
		return attachment.MIMEType
	}
	if mimeType := mime.TypeByExtension(filepath.Ext(attachment.Path)); mimeType != "" {
		return mimeType
	}
	return ""
}
