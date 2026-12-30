package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"cove/internal/harness"
)

func init() {
	registerHarnessAdapter(harness.ID(ProviderCodex), func(rt *adapterRuntime) harness.Adapter {
		return newCodexHarnessAdapter(codexAdapterOptions{runtime: rt})
	})
}

type codexAdapterOptions struct {
	runtime   *adapterRuntime
	synthetic SyntheticTurn
	start     func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	// goalResearch mirrors the legacy RunRequest.GoalResearch flag for
	// unattended bot research turns. The neutral contract has no per-turn field
	// for it yet, so hosts construct a research adapter when needed.
	goalResearch bool
}

var _ harness.Adapter = (*codexAdapter)(nil)

type codexAdapter struct {
	runtime      *adapterRuntime
	id           harness.ID
	caps         harness.Capabilities
	hub          *interactionHub
	synthetic    SyntheticTurn
	start        func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	goalResearch bool

	mu                 sync.Mutex
	commandsByWorktree map[string][]harness.Command
	knownSessions      map[string]struct{}
	goals              map[string]harness.Goal
}

func newCodexHarnessAdapter(opts codexAdapterOptions) *codexAdapter {
	rt := opts.runtime
	if rt == nil {
		rt = &adapterRuntime{resolveCLI: ResolveCLI}
	}
	caps := codexCapabilities()
	a := &codexAdapter{
		runtime:            rt,
		id:                 harness.ID(ProviderCodex),
		caps:               caps,
		hub:                newInteractionHub(harness.ID(ProviderCodex), caps),
		synthetic:          opts.synthetic,
		start:              opts.start,
		goalResearch:       opts.goalResearch,
		commandsByWorktree: make(map[string][]harness.Command),
		knownSessions:      make(map[string]struct{}),
		goals:              make(map[string]harness.Goal),
	}
	if a.start == nil {
		a.start = startCodexHarnessTurn
	}
	attachSyntheticRuntime(a.synthetic, a.id, a.hub)
	rt.addHookSink(a)
	return a
}

func codexCapabilities() harness.Capabilities {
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

// startCodexHarnessTurn mirrors ExecRunner's Codex dispatch: ordinary turns
// use the bidirectional app-server protocol, while goal research uses the
// one-way exec subprocess because app-server merges MCP tables with user config.
func startCodexHarnessTurn(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	if req.GoalResearch {
		return startSubprocess(ctx, binPath, buildCodexArgs(req), req, strings.NewReader(req.Prompt), newCodexParser(), onEvent)
	}
	return startCodexAppServer(ctx, binPath, req, onEvent)
}

func (a *codexAdapter) ID() harness.ID    { return a.id }
func (a *codexAdapter) Aliases() []string { return []string{"codex cli", "codex-cli"} }
func (a *codexAdapter) Display() harness.Display {
	return harness.Display{Name: "Codex", Label: "Codex CLI"}
}
func (a *codexAdapter) Capabilities() harness.Capabilities {
	return a.caps
}

func (a *codexAdapter) Status(ctx context.Context) harness.Status {
	if ctx != nil && ctx.Err() != nil {
		return harness.Status{}
	}
	bin := BinaryName(ProviderCodex)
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
		if status, ok := a.runtime.probeWSL(ctx)[ProviderCodex]; ok && status.Installed {
			return harness.Status{Installed: true, Path: status.Path, InWSL: status.InWSL()}
		}
	}
	return harness.Status{}
}

func (a *codexAdapter) Catalog(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.Catalog{}, err
		}
	}
	return codexCatalog(scope.WorkspaceDir), nil
}

func (a *codexAdapter) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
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
	return codexBuiltinCommands(), nil
}

func (a *codexAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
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

	bin := BinaryName(ProviderCodex)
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
		codexAugmentCommands,
		func(ctx context.Context, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return a.start(ctx, binPath, req, onEvent)
		},
		cleanup,
	)
}

func (a *codexAdapter) observeHarnessEvent(workspaceDir string, ev harness.Event) {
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
func (a *codexAdapter) Close(ctx context.Context) error {
	if a.runtime != nil {
		return a.runtime.close()
	}
	return nil
}

func (a *codexAdapter) ReleaseThread(ctx context.Context, threadID string) {
	if recorder, ok := a.synthetic.(syntheticReleaseRecorder); ok {
		recorder.RecordSyntheticRelease(threadID)
	}
	if a.runtime != nil && a.runtime.runner != nil {
		a.runtime.runner.CloseThread(threadID)
	}
}

func (a *codexAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	return a.hub.resolve(ctx, ref, response)
}

func (a *codexAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return a.hub.subscribe(observer)
}

// HandleHookEvent maps blocking Codex PreToolUse hook callbacks onto the
// neutral approval interaction model.
func (a *codexAdapter) HandleHookEvent(ev HookEvent) bool {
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
		note = "Codex CLI requires your confirmation before executing this action."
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

func (a *codexAdapter) ListNativeSessions(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error) {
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
	sessions, err := ListLocalSessions(runCtx, ProviderCodex)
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

func (a *codexAdapter) ExportSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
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
	path, sid := findCodexSessionFile(runCtx, SessionHistoryRequest{Provider: ProviderCodex, SessionID: ref.ID})
	if path == "" {
		return harness.SessionTranscript{}, harness.ErrSessionNotFound
	}
	legacy, err := readCodexTranscript(runCtx, path, sid)
	if err != nil {
		if os.IsNotExist(err) {
			return harness.SessionTranscript{}, harness.ErrSessionNotFound
		}
		return harness.SessionTranscript{}, err
	}
	title := legacy.Title
	if strings.TrimSpace(title) == "" {
		title = codexSessionIndexTitle(runCtx, ref.ID)
	}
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

func codexSessionIndexTitle(ctx context.Context, id string) string {
	if strings.TrimSpace(id) == "" {
		return ""
	}
	root := codexHomeRoot()
	if root == "" {
		return ""
	}
	index := filepath.Join(root, "session_index.jsonl")
	if st, err := os.Stat(index); err != nil || st.IsDir() {
		return ""
	}
	title := ""
	_ = readJSONLLines(ctx, index, 1<<20, func(line []byte) {
		var row struct {
			ID   string
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(line, &row) == nil && row.ID == id && row.Name != "" {
			title = row.Name
		}
	})
	return title
}

// normalizeTurnRequest validates and normalizes a neutral TurnRequest against
// Codex's catalog and session rules before any backend work starts.
func (a *codexAdapter) normalizeTurnRequest(ctx context.Context, req harness.TurnRequest) (harness.TurnRequest, error) {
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

	catalog := codexCatalog(normalized.WorkspaceDir)
	if normalized.Model != "" {
		model, err := normalizeCodexModel(normalized.Model, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.Model = model
	}
	if normalized.Effort != "" {
		effort, err := normalizeCodexEffort(normalized.Effort, normalized.Model, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.Effort = effort
	}
	if normalized.PermissionMode != "" {
		mode, err := normalizeCodexPermissionMode(normalized.PermissionMode, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.PermissionMode = mode
	}
	if normalized.ServiceTier != "" {
		tier, err := normalizeCodexServiceTier(normalized.ServiceTier, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.ServiceTier = tier
	}
	if normalized.ContextWindow != "" {
		window, err := normalizeCodexContextWindow(normalized.ContextWindow, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.ContextWindow = window
	}
	return normalized, nil
}

func (a *codexAdapter) validateSessionRef(ref harness.SessionRef) error {
	if ref.Harness != a.id || strings.TrimSpace(ref.ID) == "" || strings.ContainsAny(ref.ID, `/\`) {
		return harness.ErrInvalidSession
	}
	return nil
}

func (a *codexAdapter) sessionExists(ctx context.Context, sessionID string) bool {
	a.mu.Lock()
	_, known := a.knownSessions[sessionID]
	a.mu.Unlock()
	if known {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	path, _ := findCodexSessionFile(ctx, SessionHistoryRequest{Provider: ProviderCodex, SessionID: sessionID})
	return path != ""
}

func (a *codexAdapter) buildLegacyRunRequest(_ context.Context, normalized harness.TurnRequest) (RunRequest, error) {
	// The adapter owns slash-command interpretation by passing the raw composer
	// text through; Codex app-server routes /goal, /compact, /review, and
	// skill:* commands natively using its discovered command catalog.
	prompt := normalized.Prompt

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
		GoalResearch:  a.goalResearch,
		MonitorTasks:  true,
		Provider:      ProviderCodex,
		WorktreePath:  normalized.WorkspaceDir,
		Prompt:        prompt,
		Images:        images,
		Files:         files,
		Model:         codexLegacyModel(normalized.Model),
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

func codexLegacyModel(model harness.ModelID) string {
	if model == "default" {
		return ""
	}
	return string(model)
}

func codexCatalog(workspaceDir string) harness.Catalog {
	choices := codexModelChoices()
	return harness.Catalog{
		PermissionModes: codexPermissionModeOptions(),
		Models:          codexModelOptionsFromChoices(choices),
		ServiceTiers:    codexServiceTierOptionsFromChoices(choices),
		ContextWindows:  codexContextWindowOptions(),
		Goal:            codexGoalSupport(),
	}
}

func codexModelChoices() []ModelChoice {
	choices, err := FetchCodexModels()
	if err != nil || len(choices) == 0 {
		return DefaultModels(ProviderCodex)
	}
	return choices
}

func codexPermissionModeOptions() []harness.PermissionModeOption {
	choices := PermissionChoices(ProviderCodex)
	defaultMode := DefaultPermissionMode(ProviderCodex)
	labels := map[PermissionMode]struct{ label, description string }{
		ModeCodexApproveForMe:   {"Approve For Me", "Automatically review and approve safe tool actions."},
		ModeCodexWorkspaceWrite: {"Workspace Write", "Allow edits inside the workspace; ask before broader actions."},
		ModeCodexReadOnly:       {"Read Only", "Inspect files and run read-only commands without modifying the workspace."},
		ModeCodexFullAccess:     {"Full Access", "Run without sandboxing but still ask before running tools."},
		ModeCodexBypass:         {"Bypass", "Skip sandbox and approval checks (recommended only in sandboxes)."},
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
			AutoApprovesTools: IsAutoApproveMode(ProviderCodex, choice.ID),
			ReadOnly:          choice.ID == ModeCodexReadOnly,
		})
	}
	return out
}

func codexModelOptionsFromChoices(choices []ModelChoice) []harness.ModelOption {
	out := make([]harness.ModelOption, 0, len(choices))
	seen := map[harness.ModelID]bool{}
	for _, choice := range choices {
		id := strings.TrimSpace(choice.ID)
		if id == "" {
			id = string(codexDefaultModelID)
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
			efforts = codexDefaultEfforts()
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
	if len(out) == 0 {
		out = append(out, harness.ModelOption{
			ID:      codexDefaultModelID,
			Label:   "Default (CLI)",
			Efforts: codexDefaultEfforts(),
		})
	}
	return out
}

func codexDefaultEfforts() []harness.EffortOption {
	standard := standardEfforts(true)
	out := make([]harness.EffortOption, 0, len(standard))
	for _, effort := range standard {
		out = append(out, harness.EffortOption{
			ID:    harness.EffortID(effort.Level),
			Label: effort.Label,
		})
	}
	return out
}

func codexServiceTierOptionsFromChoices(choices []ModelChoice) []harness.ServiceTierOption {
	out := make([]harness.ServiceTierOption, 0, 4)
	seen := map[harness.ServiceTierID]bool{}
	add := func(id, label string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		tierID := harness.ServiceTierID(id)
		if seen[tierID] {
			return
		}
		if strings.TrimSpace(label) == "" {
			label = codexServiceTierLabel(id)
		}
		seen[tierID] = true
		out = append(out, harness.ServiceTierOption{ID: tierID, Label: label})
	}
	add("default", "Default")
	add("fast", "Fast")
	add("priority", "Priority")
	for _, choice := range choices {
		for _, tier := range choice.ServiceTiers {
			add(tier.ID, tier.Name)
		}
	}
	return out
}

func codexServiceTierLabel(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "default":
		return "Default"
	case "fast":
		return "Fast"
	case "priority":
		return "Priority"
	case "ultrafast":
		return "Ultrafast"
	default:
		return id
	}
}

func codexContextWindowOptions() []harness.ContextWindowOption {
	return []harness.ContextWindowOption{
		{ID: codexAutoContextWindowID, Label: "Auto"},
	}
}

func codexGoalSupport() harness.GoalSupport {
	support := harness.GoalSupport{Command: "goal"}
	for _, control := range GoalControls(ProviderCodex) {
		support.Controls = append(support.Controls, harness.GoalControl{
			Action:   goalActionForCommand(control.Prompt),
			LabelKey: control.LabelKey,
			Command:  control.Prompt,
		})
	}
	return support
}

const (
	codexDefaultModelID      harness.ModelID         = "default"
	codexAutoContextWindowID harness.ContextWindowID = "auto"
)

func normalizeCodexModel(raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "default (cli)", "default(cli)", "default_cli", "cli", "codex-default", "auto":
		value = string(codexDefaultModelID)
	}
	for _, model := range catalog.Models {
		if strings.ToLower(string(model.ID)) == value {
			return model.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeCodexEffort(raw harness.EffortID, modelID harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "extra-high", "extra_high", "extrahigh", "x-high", "x_high":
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

func normalizeCodexPermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	canonical := value
	switch value {
	case "plan", "plan-only", "plan_only", "read-only", "readonly", "read only":
		canonical = string(ModeCodexReadOnly)
	case "ask", "manual", "accept-edits", "acceptedits", "accept_edits", "workspace-write",
		"workspacewrite", "workspace write", "edit", "auto-edit", "auto_edit":
		canonical = string(ModeCodexWorkspaceWrite)
	case "full-access", "fullaccess", "full_access", "danger-full-access", "dangerfullaccess", "danger_full_access":
		canonical = string(ModeCodexFullAccess)
	case "bypass", "bypasspermissions", "bypass-permissions", "bypass_permissions", "yolo", "allow-all", "allowall":
		canonical = string(ModeCodexBypass)
	case "approve-for-me", "approveforme", "approve_for_me", "approve for me", "auto", "default":
		canonical = string(ModeCodexApproveForMe)
	}
	for _, option := range catalog.PermissionModes {
		if strings.ToLower(string(option.ID)) == canonical {
			return option.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeCodexServiceTier(raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "standard", "standard-mode", "standard_mode":
		value = "default"
	case "fast-mode", "fastmode", "fast_mode":
		value = "fast"
	case "priority-mode", "prioritymode", "priority_mode":
		value = "priority"
	}
	for _, tier := range catalog.ServiceTiers {
		if strings.ToLower(string(tier.ID)) == value {
			return tier.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeCodexContextWindow(raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "default", "model", "automatic":
		value = string(codexAutoContextWindowID)
	}
	for _, window := range catalog.ContextWindows {
		if strings.ToLower(string(window.ID)) == value {
			return window.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func codexAugmentCommands(commands []harness.Command) []harness.Command {
	seen := map[string]bool{}
	out := make([]harness.Command, 0, len(commands)+3)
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
	add(harness.Command{Name: "goal", Trigger: "/", Builtin: "goal"})
	for _, command := range commands {
		command.Trigger = normalizeCommandTrigger(command.Trigger)
		add(command)
	}
	add(harness.Command{Name: "compact", Trigger: "/", Builtin: "compact"})
	add(harness.Command{Name: "review", Trigger: "/", Builtin: "review"})
	return out
}

func codexBuiltinCommands() []harness.Command {
	return codexAugmentCommands(nil)
}
