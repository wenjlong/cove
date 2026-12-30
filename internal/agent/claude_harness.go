package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"cove/internal/harness"
)

func init() {
	registerHarnessAdapter(harness.ID(ProviderClaude), func(rt *adapterRuntime) harness.Adapter {
		return newClaudeHarnessAdapter(claudeAdapterOptions{runtime: rt})
	})
}

type claudeAdapterOptions struct {
	runtime   *adapterRuntime
	synthetic SyntheticTurn
	start     func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
}

var _ harness.Adapter = (*claudeAdapter)(nil)

type claudeAdapter struct {
	runtime   *adapterRuntime
	id        harness.ID
	caps      harness.Capabilities
	hub       *interactionHub
	synthetic SyntheticTurn
	start     func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)

	mu                 sync.Mutex
	commandsByWorktree map[string][]harness.Command
	knownSessions      map[string]struct{}
	goals              map[string]harness.Goal
}

func newClaudeHarnessAdapter(opts claudeAdapterOptions) *claudeAdapter {
	rt := opts.runtime
	if rt == nil {
		rt = &adapterRuntime{resolveCLI: ResolveCLI}
	}
	caps := claudeCapabilities()
	a := &claudeAdapter{
		runtime:            rt,
		id:                 harness.ID(ProviderClaude),
		caps:               caps,
		hub:                newInteractionHub(harness.ID(ProviderClaude), caps),
		synthetic:          opts.synthetic,
		start:              opts.start,
		commandsByWorktree: make(map[string][]harness.Command),
		knownSessions:      make(map[string]struct{}),
		goals:              make(map[string]harness.Goal),
	}
	if a.start == nil {
		a.start = startClaudeStream
	}
	attachSyntheticRuntime(a.synthetic, a.id, a.hub)
	rt.addHookSink(a)
	return a
}

func (rt *adapterRuntime) addHookSink(sink hookEventSink) {
	if rt == nil || sink == nil {
		return
	}
	if rt.hook == nil {
		rt.hook = &hookTransport{}
	}
	rt.hook.addSink(sink)
}

func claudeCapabilities() harness.Capabilities {
	return harness.Capabilities{
		Sessions: harness.SessionCapabilities{
			Resume:                true,
			Fork:                  true,
			RequireExistingResume: true,
		},
		Controls: harness.RunControls{Steer: true, StopTask: true},
		Commands: harness.CommandCapabilities{Discovery: true},
		Interactions: harness.InteractionCapabilities{
			Approvals: true,
			Questions: true,
			OutOfBand: true,
		},
		NativeSessions: harness.NativeSessionCapabilities{List: true, Export: true},
		Inputs: harness.InputCapabilities{
			Images:        true,
			Files:         true,
			ExtraDirs:     true,
			MCPServers:    true,
			Handoff:       true,
			Usage:         true,
			ContextWindow: true,
		},
	}
}

func (a *claudeAdapter) ID() harness.ID    { return a.id }
func (a *claudeAdapter) Aliases() []string { return []string{"claude code", "claude-code"} }
func (a *claudeAdapter) Display() harness.Display {
	return harness.Display{Name: "Claude", Label: "Claude Code"}
}
func (a *claudeAdapter) Capabilities() harness.Capabilities {
	return a.caps
}

func (a *claudeAdapter) Status(ctx context.Context) harness.Status {
	if ctx != nil && ctx.Err() != nil {
		return harness.Status{}
	}
	bin := BinaryName(ProviderClaude)
	resolve := ResolveCLI
	if a.runtime != nil && a.runtime.resolveCLI != nil {
		resolve = a.runtime.resolveCLI
	}
	if path, err := resolve(bin); err == nil && path != "" {
		return harness.Status{Installed: true, Path: path}
	}
	if a.runtime != nil && a.runtime.probeWSL != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if status, ok := a.runtime.probeWSL(ctx)[ProviderClaude]; ok && status.Installed {
			return harness.Status{Installed: true, Path: status.Path, InWSL: status.InWSL()}
		}
	}
	return harness.Status{}
}

func (a *claudeAdapter) Catalog(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.Catalog{}, err
		}
	}
	return claudeCatalog(scope.WorkspaceDir), nil
}

func (a *claudeAdapter) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if !a.caps.Commands.Discovery {
		return nil, harness.ErrUnsupported
	}
	key := commandCacheKey(scope.WorkspaceDir)
	a.mu.Lock()
	defer a.mu.Unlock()
	if commands, ok := a.commandsByWorktree[key]; ok {
		return cloneCommands(commands), nil
	}
	return claudeBuiltinCommands(), nil
}

func commandCacheKey(workspaceDir string) string {
	return strings.TrimSpace(workspaceDir)
}

func cloneCommands(commands []harness.Command) []harness.Command {
	if commands == nil {
		return nil
	}
	return append([]harness.Command(nil), commands...)
}

func cloneItems(items []harness.QuestionItem) []harness.QuestionItem {
	if items == nil {
		return nil
	}
	out := make([]harness.QuestionItem, len(items))
	for i, item := range items {
		out[i] = item
		if item.Options != nil {
			out[i].Options = append([]harness.QuestionOption(nil), item.Options...)
		}
		if item.TextInput != nil {
			copied := *item.TextInput
			out[i].TextInput = &copied
		}
		if item.Number != nil {
			copied := *item.Number
			out[i].Number = &copied
		}
	}
	return out
}

func (a *claudeAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	normalized, err := a.normalizeTurnRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	observe := func(ev harness.Event) {
		a.observeHarnessEvent(normalized.WorkspaceDir, ev)
	}
	if a.synthetic != nil {
		sink := newEventSink(emit, observe)
		host := &syntheticTurnHost{
			sink:     sink,
			hub:      a.hub,
			runToken: fmt.Sprintf("synth-%d", legacyRunSeq.Add(1)),
		}
		run, err := a.synthetic.BeginSyntheticTurn(ctx, a.id, normalized, host)
		if err != nil {
			return nil, err
		}
		if run == nil {
			return nil, errors.New("agent: synthetic turn returned nil Run")
		}
		return gateSyntheticRun(run, a.caps), nil
	}

	bin := BinaryName(ProviderClaude)
	resolve := ResolveCLI
	if a.runtime != nil && a.runtime.resolveCLI != nil {
		resolve = a.runtime.resolveCLI
	}
	binPath, err := resolve(bin)
	if err != nil {
		return nil, err
	}
	legacyReq, err := a.buildLegacyRunRequest(ctx, normalized)
	if err != nil {
		return nil, err
	}
	var cleanup func()
	if strings.TrimSpace(legacyReq.HandoffSnapshot) != "" {
		cleanup, err = legacyReq.attachHandoffSnapshot()
		if err != nil {
			return nil, err
		}
	}
	return beginLegacyHarnessTurn(
		ctx,
		a.id,
		normalized,
		legacyReq,
		emit,
		observe,
		a.hub,
		a.caps.Controls.Steer,
		a.caps.Controls.StopTask,
		claudeAugmentCommands,
		func(ctx context.Context, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return a.start(ctx, binPath, req, onEvent)
		},
		cleanup,
	)
}

func (a *claudeAdapter) observeHarnessEvent(workspaceDir string, ev harness.Event) {
	switch event := ev.(type) {
	case harness.SessionBound:
		if event.Session.ID == "" {
			return
		}
		a.mu.Lock()
		a.knownSessions[event.Session.ID] = struct{}{}
		a.mu.Unlock()
	case harness.CommandsChanged:
		key := commandCacheKey(workspaceDir)
		a.mu.Lock()
		a.commandsByWorktree[key] = cloneCommands(event.Commands)
		a.mu.Unlock()
	case harness.GoalChanged:
		if event.Session == nil || event.Session.ID == "" {
			return
		}
		a.mu.Lock()
		if event.Goal == nil {
			delete(a.goals, event.Session.ID)
		} else {
			a.goals[event.Session.ID] = *event.Goal
		}
		a.mu.Unlock()
	}
}

// Close releases adapter-owned runtime resources when the registry shuts down.
func (a *claudeAdapter) Close(ctx context.Context) error {
	if a.runtime != nil {
		return a.runtime.close()
	}
	return nil
}

func (a *claudeAdapter) ReleaseThread(ctx context.Context, threadID string) {
	if recorder, ok := a.synthetic.(syntheticReleaseRecorder); ok {
		recorder.RecordSyntheticRelease(threadID)
	}
	if a.runtime != nil && a.runtime.runner != nil {
		a.runtime.runner.CloseThread(threadID)
	}
}

func (a *claudeAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	return a.hub.resolve(ctx, ref, response)
}

func (a *claudeAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return a.hub.subscribe(observer)
}

func (a *claudeAdapter) HandleHookEvent(ev HookEvent) bool {
	if ev.SessionToken != "" || !ev.Blocking || !strings.EqualFold(ev.EventName, "PreToolUse") {
		return false
	}
	if !a.caps.Interactions.Approvals || !a.caps.Interactions.OutOfBand {
		return false
	}
	refID := strings.TrimSpace(ev.ApprovalID)
	if refID == "" {
		return false
	}
	var session *harness.SessionRef
	if strings.TrimSpace(ev.SessionID) != "" {
		session = &harness.SessionRef{Harness: a.id, ID: ev.SessionID}
	}
	headline := strings.TrimSpace(ev.ToolName)
	if strings.TrimSpace(ev.Command) != "" {
		headline = "Run " + truncateLine(ev.Command, 120)
	} else if headline != "" {
		headline = "Approve " + headline
	} else {
		headline = "Approve tool action?"
	}
	params := []harness.ApprovalParam{}
	if tool := strings.TrimSpace(ev.ToolName); tool != "" {
		params = append(params, harness.ApprovalParam{Key: "Tool", Value: tool})
	}
	if cmd := strings.TrimSpace(ev.Command); cmd != "" {
		params = append(params, harness.ApprovalParam{Key: "Command", Value: cmd})
	}
	note := strings.TrimSpace(ev.Message)
	if note == "" {
		note = "Claude Code requires your confirmation before executing this action."
	}
	request := harness.InteractionRequest{
		Ref:      harness.InteractionRef{Harness: a.id, ID: refID},
		Kind:     harness.InteractionApproval,
		ThreadID: ev.ThreadID,
		Session:  session,
		Approval: &harness.ApprovalRequest{
			ToolID:   ev.ApprovalID,
			Headline: headline,
			Risk:     classifyACPApprovalRisk(ev.ToolName, "", ev.Command),
			Note:     note,
			Params:   params,
			Options:  []harness.ApprovalDecision{harness.ApprovalAllowOnce, harness.ApprovalDeny},
		},
	}
	approvalID := ev.ApprovalID
	deliver := func(resp harness.InteractionResponse) bool {
		if resp.Approval == nil {
			return false
		}
		approved := resp.Approval.Decision != harness.ApprovalDeny
		if a.runtime == nil || a.runtime.hook == nil {
			return false
		}
		return a.runtime.hook.resolveApproval(approvalID, approved)
	}
	if err := a.hub.publishOutOfBand(request, deliver); err != nil {
		return false
	}
	return true
}

func (a *claudeAdapter) ListNativeSessions(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if !a.caps.NativeSessions.List {
		return nil, harness.ErrUnsupported
	}
	runCtx := ctx
	if runCtx == nil {
		runCtx = context.Background()
	}
	sessions, err := ListLocalSessions(runCtx, ProviderClaude)
	if err != nil {
		return nil, err
	}
	out := make([]harness.NativeSessionSummary, 0, len(sessions))
	queryDir := strings.TrimSpace(q.WorkspaceDir)
	for _, session := range sessions {
		if queryDir != "" && !sameWorkspaceDir(session.Dir, queryDir) {
			continue
		}
		if !q.Since.IsZero() && session.Updated.Before(q.Since) {
			continue
		}
		workspace := session.Dir
		if queryDir != "" {
			workspace = queryDir
		}
		out = append(out, harness.NativeSessionSummary{
			Ref:          harness.SessionRef{Harness: a.id, ID: session.ID},
			Title:        session.Title,
			WorkspaceDir: workspace,
			UpdatedAt:    session.Updated,
		})
	}
	return out, nil
}

func (a *claudeAdapter) ExportSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.SessionTranscript{}, err
		}
	}
	if !a.caps.NativeSessions.Export {
		return harness.SessionTranscript{}, harness.ErrUnsupported
	}
	if ref.Harness != a.id || strings.TrimSpace(ref.ID) == "" || strings.ContainsAny(ref.ID, `/\`) {
		return harness.SessionTranscript{}, harness.ErrInvalidSession
	}
	runCtx := ctx
	if runCtx == nil {
		runCtx = context.Background()
	}
	path, sid := findClaudeSessionFile(runCtx, SessionHistoryRequest{Provider: ProviderClaude, SessionID: ref.ID})
	if path == "" {
		return harness.SessionTranscript{}, harness.ErrSessionNotFound
	}
	legacy, err := readClaudeTranscript(runCtx, path, sid)
	if err != nil {
		if os.IsNotExist(err) {
			return harness.SessionTranscript{}, harness.ErrSessionNotFound
		}
		return harness.SessionTranscript{}, err
	}
	title := legacy.Title
	if strings.TrimSpace(title) == "" {
		for _, turn := range legacy.Turns {
			if turn.IsUser && strings.TrimSpace(turn.Text) != "" {
				title = sessionPreviewTitle(turn.Text)
				break
			}
		}
	}
	turns := make([]harness.SessionTurn, 0, len(legacy.Turns))
	for _, turn := range legacy.Turns {
		converted := harness.SessionTurn{
			IsUser:    turn.IsUser,
			Text:      turn.Text,
			Reasoning: append([]string(nil), turn.Reasoning...),
			Tools:     append([]harness.SessionToolCall(nil), turn.Tools...),
		}
		if turn.Usage != nil {
			usage := *turn.Usage
			converted.Usage = &usage
		}
		turns = append(turns, converted)
	}
	return harness.SessionTranscript{
		Ref:   ref,
		Title: title,
		Turns: turns,
	}, nil
}

// normalizeTurnRequest validates and normalizes a neutral TurnRequest against
// Claude's catalog and session rules before any backend work starts.
func (a *claudeAdapter) normalizeTurnRequest(ctx context.Context, req harness.TurnRequest) (harness.TurnRequest, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.TurnRequest{}, err
		}
	}
	normalized := cloneHarnessTurnRequest(req)

	for _, attachment := range normalized.Attachments {
		switch attachment.Kind {
		case harness.AttachmentImage:
			if !a.caps.Inputs.Images {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
		case harness.AttachmentFile:
			if !a.caps.Inputs.Files {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
		default:
			return harness.TurnRequest{}, harness.ErrInvalidOption
		}
	}
	if len(normalized.AddDirs) > 0 && !a.caps.Inputs.ExtraDirs {
		return harness.TurnRequest{}, harness.ErrUnsupported
	}
	if len(normalized.MCPServers) > 0 && !a.caps.Inputs.MCPServers {
		return harness.TurnRequest{}, harness.ErrUnsupported
	}
	if normalized.Handoff != nil && !a.caps.Inputs.Handoff {
		return harness.TurnRequest{}, harness.ErrUnsupported
	}
	if normalized.ContextWindow != "" && !a.caps.Inputs.ContextWindow {
		return harness.TurnRequest{}, harness.ErrUnsupported
	}

	switch normalized.Session.Mode {
	case harness.SessionNew:
	case harness.SessionResume:
		if !a.caps.Sessions.Resume {
			return harness.TurnRequest{}, harness.ErrUnsupported
		}
		if err := a.validateSessionRef(normalized.Session.Ref); err != nil {
			return harness.TurnRequest{}, err
		}
		if normalized.Session.RequireExisting {
			if !a.caps.Sessions.RequireExistingResume {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
			if !a.sessionExists(ctx, normalized.Session.Ref.ID) {
				return harness.TurnRequest{}, harness.ErrSessionNotFound
			}
		}
	case harness.SessionFork:
		if !a.caps.Sessions.Fork {
			return harness.TurnRequest{}, harness.ErrUnsupported
		}
		if err := a.validateSessionRef(normalized.Session.Ref); err != nil {
			return harness.TurnRequest{}, err
		}
		if normalized.Session.RequireExisting {
			if !a.caps.Sessions.RequireExistingResume {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
			if !a.sessionExists(ctx, normalized.Session.Ref.ID) {
				return harness.TurnRequest{}, harness.ErrSessionNotFound
			}
		}
	default:
		return harness.TurnRequest{}, harness.ErrInvalidSession
	}

	catalog := claudeCatalog(normalized.WorkspaceDir)
	if normalized.Model != "" {
		model, err := normalizeClaudeModel(normalized.Model, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.Model = model
	}
	if normalized.Effort != "" {
		effort, err := normalizeClaudeEffort(normalized.Effort, normalized.Model, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.Effort = effort
	}
	if normalized.PermissionMode != "" {
		mode, err := normalizeClaudePermissionMode(normalized.PermissionMode, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.PermissionMode = mode
	}
	if normalized.ServiceTier != "" {
		tier, err := normalizeClaudeServiceTier(normalized.ServiceTier, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.ServiceTier = tier
	}
	if normalized.ContextWindow != "" {
		window, err := normalizeClaudeContextWindow(normalized.ContextWindow, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.ContextWindow = window
	}
	return normalized, nil
}

func (a *claudeAdapter) validateSessionRef(ref harness.SessionRef) error {
	if ref.Harness != a.id || strings.TrimSpace(ref.ID) == "" {
		return harness.ErrInvalidSession
	}
	return nil
}

func (a *claudeAdapter) sessionExists(ctx context.Context, sessionID string) bool {
	a.mu.Lock()
	_, known := a.knownSessions[sessionID]
	a.mu.Unlock()
	if known {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	path, _ := findClaudeSessionFile(ctx, SessionHistoryRequest{Provider: ProviderClaude, SessionID: sessionID})
	return path != ""
}

func cloneHarnessTurnRequest(req harness.TurnRequest) harness.TurnRequest {
	req.Attachments = append([]harness.Attachment(nil), req.Attachments...)
	req.AddDirs = append([]string(nil), req.AddDirs...)
	if req.MCPServers != nil {
		servers := make([]harness.MCPServer, len(req.MCPServers))
		for i, server := range req.MCPServers {
			servers[i] = cloneMCPServer(server)
		}
		req.MCPServers = servers
	}
	if req.Handoff != nil {
		copied := *req.Handoff
		copied.Turns = append([]harness.SessionTurn(nil), copied.Turns...)
		req.Handoff = &copied
	}
	return req
}

func cloneMCPServer(server harness.MCPServer) harness.MCPServer {
	if server == nil {
		return nil
	}
	out := make(harness.MCPServer, len(server))
	for k, v := range server {
		out[k] = v
	}
	return out
}

func (a *claudeAdapter) buildLegacyRunRequest(ctx context.Context, normalized harness.TurnRequest) (RunRequest, error) {
	commands, err := turnReviewCommands(ctx, a, normalized.WorkspaceDir, normalized.Prompt)
	if err != nil {
		return RunRequest{}, err
	}
	prompt := expandClaudeSlashPrompt(normalized.Prompt, commands)

	var images, files, lines []string
	for _, attachment := range normalized.Attachments {
		switch attachment.Kind {
		case harness.AttachmentImage:
			images = append(images, attachment.Path)
			lines = append(lines, fmt.Sprintf("[Attached image: %s]", attachment.Path))
		case harness.AttachmentFile:
			files = append(files, attachment.Path)
			lines = append(lines, fmt.Sprintf("[Attached file: %s]", attachment.Path))
		}
	}
	prompt = formatAttachmentPrompt(prompt, lines)

	req := RunRequest{
		MonitorTasks:  true,
		Provider:      ProviderClaude,
		WorktreePath:  normalized.WorkspaceDir,
		Prompt:        prompt,
		Images:        images,
		Files:         files,
		Model:         claudeLegacyModel(normalized.Model),
		Effort:        string(normalized.Effort),
		ServiceTier:   string(normalized.ServiceTier),
		Mode:          PermissionMode(normalized.PermissionMode),
		AddDirs:       append([]string(nil), normalized.AddDirs...),
		ThreadID:      normalized.ThreadID,
		ContextWindow: string(normalized.ContextWindow),
	}
	switch normalized.Session.Mode {
	case harness.SessionResume:
		req.SessionID = normalized.Session.Ref.ID
		req.RequireResume = normalized.Session.RequireExisting
	case harness.SessionFork:
		req.SessionID = normalized.Session.Ref.ID
		req.ForkSession = true
		req.RequireResume = normalized.Session.RequireExisting
	}
	if len(normalized.MCPServers) > 0 {
		req.MCPServers = make([]map[string]any, 0, len(normalized.MCPServers))
		for _, server := range normalized.MCPServers {
			req.MCPServers = append(req.MCPServers, map[string]any(server))
		}
	}
	if normalized.Handoff != nil {
		req.HandoffSnapshot = formatHandoffTurns(*normalized.Handoff)
	}
	if req.SessionID != "" && !req.ForkSession && req.SessionGoal == nil {
		a.mu.Lock()
		if goal, ok := a.goals[req.SessionID]; ok {
			copied := goal
			req.SessionGoal = &copied
		}
		a.mu.Unlock()
	}
	return req, nil
}

func claudeLegacyModel(model harness.ModelID) string {
	if model == "default" {
		return ""
	}
	return string(model)
}

func claudeCatalog(workspaceDir string) harness.Catalog {
	return harness.Catalog{
		PermissionModes: claudePermissionModeOptions(),
		Models:          claudeModelOptions(workspaceDir),
		ServiceTiers:    claudeServiceTierOptions(),
		ContextWindows:  claudeContextWindowOptions(),
		Goal:            claudeGoalSupport(),
	}
}

func claudePermissionModeOptions() []harness.PermissionModeOption {
	choices := PermissionChoices(ProviderClaude)
	defaultMode := DefaultPermissionMode(ProviderClaude)
	labels := map[PermissionMode]struct{ label, description string }{
		ModeClaudeAuto:        {"Auto", "Automatically review and approve safe edits & shell commands."},
		ModeClaudeAcceptEdits: {"Accept Edits", "Auto-approve file edits; ask before running shell commands."},
		ModeClaudeManual:      {"Manual", "Ask for confirmation before file edits and shell commands."},
		ModeClaudePlan:        {"Plan", "Read-only planning & analysis without modifying files."},
		ModeClaudeDontAsk:     {"Don't Ask", "Deny any tool not explicitly pre-approved without prompting."},
		ModeClaudeBypass:      {"Bypass", "Skip all permission checks (recommended only in sandboxes)."},
	}
	out := make([]harness.PermissionModeOption, 0, len(choices))
	for _, choice := range choices {
		label := choice.Label
		description := choice.Description
		if meta, ok := labels[choice.ID]; ok {
			if label == "" {
				label = meta.label
			}
			if description == "" {
				description = meta.description
			}
		}
		if label == "" {
			label = string(choice.ID)
		}
		out = append(out, harness.PermissionModeOption{
			ID:                harness.PermissionModeID(choice.ID),
			LabelKey:          choice.LabelKey,
			Label:             label,
			DescriptionKey:    choice.DescKey,
			Description:       description,
			Danger:            choice.Danger,
			Default:           choice.ID == defaultMode,
			AutoApprovesTools: IsAutoApproveMode(ProviderClaude, choice.ID),
			ReadOnly:          choice.ID == ModeClaudePlan,
		})
	}
	return out
}

func claudeModelOptions(workspaceDir string) []harness.ModelOption {
	choices, err := fetchClaudeModels(workspaceDir)
	if err != nil || len(choices) == 0 {
		choices = DefaultModels(ProviderClaude)
	}
	out := make([]harness.ModelOption, 0, len(choices))
	seen := map[harness.ModelID]bool{}
	for _, choice := range choices {
		id := strings.TrimSpace(choice.ID)
		if id == "" {
			id = "default"
		}
		modelID := harness.ModelID(id)
		if seen[modelID] {
			continue
		}
		seen[modelID] = true
		label := strings.TrimSpace(choice.Label)
		if label == "" {
			label = id
		}
		efforts := make([]harness.EffortOption, 0, len(choice.Efforts))
		seenEffort := map[harness.EffortID]bool{}
		for _, effort := range choice.Efforts {
			level := strings.TrimSpace(effort.Level)
			if level == "" {
				continue
			}
			effortID := harness.EffortID(level)
			if seenEffort[effortID] {
				continue
			}
			seenEffort[effortID] = true
			effortLabel := strings.TrimSpace(effort.Label)
			if effortLabel == "" {
				effortLabel = EffortDisplayLabel(level)
			}
			efforts = append(efforts, harness.EffortOption{ID: effortID, Label: effortLabel})
		}
		if len(efforts) == 0 {
			for _, effort := range claudeEfforts(true) {
				efforts = append(efforts, harness.EffortOption{
					ID:    harness.EffortID(effort.Level),
					Label: effort.Label,
				})
			}
		}
		defaultEffort := harness.EffortID(choice.DefaultEffort)
		if defaultEffort != "" {
			found := false
			for _, effort := range efforts {
				if effort.ID == defaultEffort {
					found = true
					break
				}
			}
			if !found {
				defaultEffort = ""
			}
		}
		out = append(out, harness.ModelOption{
			ID:            modelID,
			Label:         label,
			DefaultEffort: defaultEffort,
			Efforts:       efforts,
		})
	}
	return out
}

func claudeServiceTierOptions() []harness.ServiceTierOption {
	return []harness.ServiceTierOption{
		{ID: "default", Label: "Default"},
		{ID: "fast", Label: "Fast"},
	}
}

func claudeContextWindowOptions() []harness.ContextWindowOption {
	return []harness.ContextWindowOption{
		{ID: "200k", Label: "200K"},
		{ID: "1m", Label: "1M"},
	}
}

func claudeGoalSupport() harness.GoalSupport {
	support := harness.GoalSupport{Command: "goal"}
	for _, control := range GoalControls(ProviderClaude) {
		support.Controls = append(support.Controls, harness.GoalControl{
			Action:   goalActionForCommand(control.Prompt),
			LabelKey: control.LabelKey,
			Command:  control.Prompt,
		})
	}
	return support
}

func goalActionForCommand(command string) string {
	_, args := SplitSlashCommand(command)
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return "status"
	}
	switch strings.ToLower(fields[0]) {
	case "clear", "cancel":
		return "clear"
	case "pause":
		return "pause"
	case "resume":
		return "resume"
	case "off":
		return "off"
	case "status":
		return "status"
	default:
		return strings.ToLower(fields[0])
	}
}

func normalizeClaudeModel(raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "claude-opus", "claude-opus-cli":
		value = "opus"
	case "claude-sonnet", "claude-sonnet-cli":
		value = "sonnet"
	case "claude-haiku", "claude-haiku-cli":
		value = "haiku"
	case "claude-fable":
		value = "fable"
	}
	for _, model := range catalog.Models {
		if strings.ToLower(string(model.ID)) == value {
			return model.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeClaudeEffort(raw harness.EffortID, modelID harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "extra-high", "extra_high", "extrahigh", "x-high":
		value = "xhigh"
	case "ultra":
		value = "max"
	}
	for _, model := range catalog.Models {
		if modelID != "" && model.ID != modelID {
			continue
		}
		for _, effort := range model.Efforts {
			if strings.ToLower(string(effort.ID)) == value {
				return effort.ID, nil
			}
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeClaudePermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	canonical := value
	switch value {
	case "auto", "auto-edit", "auto_edit", "autoedit":
		canonical = "auto"
	case "accept-edits", "acceptedits", "accept_edits", "workspace-write", "edit":
		canonical = "acceptedits"
	case "manual", "ask", "default", "guarded":
		canonical = "manual"
	case "plan", "plan-only", "plan_only", "read-only", "readonly":
		canonical = "plan"
	case "dontask", "dont-ask", "dont_ask":
		canonical = "dontask"
	case "bypass", "bypasspermissions", "bypass-permissions", "yolo", "allow-all", "allowall":
		canonical = "bypasspermissions"
	}
	for _, option := range catalog.PermissionModes {
		if strings.ToLower(string(option.ID)) == canonical {
			return option.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeClaudeServiceTier(raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "standard", "standard-mode":
		value = "default"
	case "fast-mode", "fastmode":
		value = "fast"
	}
	for _, tier := range catalog.ServiceTiers {
		if strings.ToLower(string(tier.ID)) == value {
			return tier.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeClaudeContextWindow(raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	for _, window := range catalog.ContextWindows {
		if strings.ToLower(string(window.ID)) == value {
			return window.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}
