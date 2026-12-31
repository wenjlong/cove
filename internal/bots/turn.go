package bots

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cove/internal/agent"
)

const (
	defaultTurnStoppedText     = "(Stopped)"
	defaultTurnEmptyOutputText = "(Completed with no text output)"
	defaultGoalTUIOnlyText     = "Goal commands are unavailable in this chat."
)

// TurnPromptOptions configures first-turn context assembly for a Bot Turn.
type TurnPromptOptions struct {
	// Locale is the optional UI locale hint (for example "en" or "zh-Hans").
	Locale string
	// IsFirstTurn controls whether Bot identity, memory, CLI guidance, and
	// instructions are prepended. Non-first turns return input unchanged.
	IsFirstTurn bool
	// InputLabel labels the final prompt body (defaults to "User message:").
	// Unattended Bot Turns pass "Task:".
	InputLabel string
}

// BuildTurnPrompt assembles the first-turn prompt for a Bot Turn so every host
// (desktop, remote, and resident daemon) delivers identical Bot identity,
// soul, memory, connected CLI guidance, full Self-Management CLI reference,
// conditional auto-memory instructions, and locale guidance.
func BuildTurnPrompt(b *Bot, input string, opts TurnPromptOptions) string {
	if !opts.IsFirstTurn || b == nil {
		return input
	}
	var sb strings.Builder
	sb.WriteString("You are acting as a persistent Cove Bot.\n")
	if strings.TrimSpace(b.Soul) != "" {
		sb.WriteString("\n<bot_soul>\n")
		sb.WriteString(strings.TrimSpace(b.Soul))
		sb.WriteString("\n</bot_soul>\n")
	}
	if len(b.Memories) > 0 {
		sb.WriteString("\n<bot_memory>\n")
		for _, m := range b.Memories {
			sb.WriteString("- [")
			sb.WriteString(m.Date)
			sb.WriteString("] ")
			sb.WriteString(m.Fact)
			sb.WriteByte('\n')
		}
		sb.WriteString("</bot_memory>\n")
	}
	if len(b.AllowedRepos) > 0 {
		sb.WriteString("\nAuthorized repositories: ")
		sb.WriteString(strings.Join(b.AllowedRepos, ", "))
		sb.WriteByte('\n')
	}
	if cliPrompt := FormatConnectedCLIsPrompt(b); cliPrompt != "" {
		sb.WriteString(cliPrompt)
	}
	sb.WriteString("\nCurrent local time: ")
	sb.WriteString(time.Now().Format(time.RFC3339))
	sb.WriteString("\n")
	sb.WriteString(`
<cove_bot_cli>
You have the local ` + "`cove`" + ` CLI available in your shell (pre-configured for this bot via COVE_BOT_ID / COVE_BOT_API).
Use these commands whenever the owner asks to create/manage schedules, event triggers, reminders, memory, decision cards, worktree tasks, MCP tools, or collaborating bots—never hand-edit automations.json or MEMORY.md:
- Recurring schedule: cove automations create --name "<title>" --trigger "daily|weekdays|weekly|hourly|<5-field cron>" [--time HH:MM] [--day 0-6] [--precheck "<shell cmd>"] [--silent] --prompt "<task>"
- One-shot reminder: cove automations create --name "<title>" --once --by "+10m|<RFC3339|YYYY-MM-DD HH:MM>" [--silent] --prompt "<task>"
- Local event trigger: cove automations create --name "<title>" --on "github.review_requested|github.ci_failed|linear.assigned" [--filter "owner/repo"] [--silent] --prompt "<task>"
- Manage schedules: cove automations list | edit --id <id> [--silent|--no-silent] ... | toggle --id <id> | remove --id <id> | run --id <id> (use --silent for monitoring/polling checks that should stay quiet in Home Chat when nothing requires attention)
- Memory: cove bot memory add --fact "<fact>" | list | forget --fact "<words>"
- Needs-you card: cove bot item create --title "<question>" [--detail "<context>"] [--options "Approve,Deny"] | list | reassign --id <id> --to <bot-slug|me>
- Isolated git worktree worker: cove bot worker create [--repo <repo>] --prompt "<coding task>" | list
- Connectors & MCP tools: cove bot connectors | cove bot connectors --offer <github|vercel|linear|notion|slack|...> [--reason "..."] (propose an inline Connect card in chat whenever the owner needs an unconnected service) | cove bot tools list | add --url "https://..." [--name "<name>"] | add --command "<cmd>" [--args "<args>"] [--name "<name>"] | rm --kind <kind>
- Collaborate with other bots: cove bot list | cove bot ask --to <bot-slug> --prompt "<question>" | cove bot create --offer --name "<name>" --purpose "<purpose>" [--template <id>] [--provider <claude|codex|...>]
</cove_bot_cli>
`)
	if b.AutoMemory {
		sb.WriteString("\nWhen the owner shares a durable preference, repository rule, or team convention worth remembering across sessions, you may optionally include `<remember>concise fact</remember>` in your reply (or call `cove bot memory add`). Only save durable facts, never secrets.\n")
	}
	if strings.TrimSpace(opts.Locale) != "" {
		sb.WriteString("\nUser interface locale: ")
		sb.WriteString(opts.Locale)
		sb.WriteString(" (respond in the same language as the user's message).\n")
	} else {
		sb.WriteString("\nRespond directly and helpfully in the same language as the user.\n")
	}
	label := strings.TrimSpace(opts.InputLabel)
	if label == "" {
		label = "User message:"
	}
	sb.WriteByte('\n')
	sb.WriteString(label)
	sb.WriteByte('\n')
	sb.WriteString(input)
	return sb.String()
}

// IsSelfManagementCommand reports whether cmd is a single, unchained
// `cove automations ...` or `cove bot ...` Self-Management CLI invocation.
func IsSelfManagementCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if !strings.HasPrefix(cmd, "cove automations ") && !strings.HasPrefix(cmd, "cove bot ") {
		return false
	}
	// Strip a single harmless trailing stderr-to-stdout redirect preceded by
	// whitespace (`cove automations create ... 2>&1`).
	if strings.HasSuffix(cmd, " 2>&1") || strings.HasSuffix(cmd, "\t2>&1") {
		cmd = strings.TrimSpace(cmd[:len(cmd)-len("2>&1")])
	}
	for _, bad := range []string{"&&", "||", ";", "|", "`", "$(", "\n", "\r", ">", "<"} {
		if strings.Contains(cmd, bad) {
			return false
		}
	}
	return true
}

// IsSelfManagementCLIApproval reports whether an EventApproval requests a
// single, unchained `cove automations` or `cove bot` Self-Management CLI call.
//
// It inspects ONLY structured command fields (ev.ToolCommand and
// ev.ApprovalParams entries keyed "command" or "cmd"). It intentionally never
// inspects ev.ApprovalHeadline so spoofed or formatted display text cannot
// bypass approval checks.
func IsSelfManagementCLIApproval(ev agent.Event) bool {
	cmd := strings.TrimSpace(ev.ToolCommand)
	if cmd == "" {
		for _, p := range ev.ApprovalParams {
			k := strings.ToLower(strings.TrimSpace(p.Key))
			if k == "command" || k == "cmd" {
				cmd = strings.TrimSpace(p.Value)
				break
			}
		}
	}
	if cmd == "" {
		return false
	}
	return IsSelfManagementCommand(cmd)
}

type turnRunEntry struct {
	gen    uint64
	cancel context.CancelFunc
}

// TurnRegistry tracks active Bot Turn cancellations with monotonic generation
// IDs and pending approval callbacks. Its zero value is ready for use.
type TurnRegistry struct {
	mu        sync.Mutex
	nextGen   uint64
	runs      map[string]turnRunEntry
	approvals map[string]func(bool)
}

// NewTurnRegistry returns an initialized TurnRegistry.
func NewTurnRegistry() *TurnRegistry {
	return &TurnRegistry{
		runs:      make(map[string]turnRunEntry),
		approvals: make(map[string]func(bool)),
	}
}

// RegisterRun stores cancel under key with a unique monotonic generation ID.
// If a previous run is registered under the same key, its cancel function is
// invoked after releasing the registry lock.
func (r *TurnRegistry) RegisterRun(key string, cancel context.CancelFunc) uint64 {
	r.mu.Lock()
	if r.runs == nil {
		r.runs = make(map[string]turnRunEntry)
	}
	prev := r.runs[key].cancel
	r.nextGen++
	gen := r.nextGen
	r.runs[key] = turnRunEntry{gen: gen, cancel: cancel}
	r.mu.Unlock()
	if prev != nil {
		prev()
	}
	return gen
}

// ClearRun removes key only if its stored generation matches gen, ensuring an
// older finishing turn never clears a newer turn registered under the same key.
func (r *TurnRegistry) ClearRun(key string, gen uint64) {
	r.mu.Lock()
	if cur, ok := r.runs[key]; ok && cur.gen == gen {
		delete(r.runs, key)
	}
	r.mu.Unlock()
}

// CancelRun removes and cancels the run registered under key.
func (r *TurnRegistry) CancelRun(key string) bool {
	r.mu.Lock()
	entry, ok := r.runs[key]
	if ok {
		delete(r.runs, key)
	}
	r.mu.Unlock()
	if ok && entry.cancel != nil {
		entry.cancel()
		return true
	}
	return false
}

// CancelAll cancels every registered run and denies every pending approval
// outside the registry lock.
func (r *TurnRegistry) CancelAll() {
	r.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(r.runs))
	for k, entry := range r.runs {
		if entry.cancel != nil {
			cancels = append(cancels, entry.cancel)
		}
		delete(r.runs, k)
	}
	pending := make([]func(bool), 0, len(r.approvals))
	for id, fn := range r.approvals {
		if fn != nil {
			pending = append(pending, fn)
		}
		delete(r.approvals, id)
	}
	r.mu.Unlock()
	for _, fn := range pending {
		fn(false)
	}
	for _, fn := range cancels {
		fn()
	}
}

// HasRun reports whether a run is currently registered under key.
func (r *TurnRegistry) HasRun(key string) bool {
	r.mu.Lock()
	_, ok := r.runs[key]
	r.mu.Unlock()
	return ok
}

// ActiveRunKeys returns a sorted snapshot of keys with currently registered runs.
func (r *TurnRegistry) ActiveRunKeys() []string {
	r.mu.Lock()
	keys := make([]string, 0, len(r.runs))
	for k := range r.runs {
		keys = append(keys, k)
	}
	r.mu.Unlock()
	slices.Sort(keys)
	return keys
}

// CancelPrefix removes and cancels every run whose key starts with prefix.
// Cancellations run outside the registry lock. Returns the number of runs cancelled.
func (r *TurnRegistry) CancelPrefix(prefix string) int {
	if prefix == "" {
		return 0
	}
	return r.cancelWhere(func(k string) bool { return strings.HasPrefix(k, prefix) })
}

// CancelMatching removes and cancels every run whose key contains substr.
// Cancellations run outside the registry lock. Returns the number of runs cancelled.
func (r *TurnRegistry) CancelMatching(substr string) int {
	if substr == "" {
		return 0
	}
	return r.cancelWhere(func(k string) bool { return strings.Contains(k, substr) })
}

func (r *TurnRegistry) cancelWhere(match func(string) bool) int {
	r.mu.Lock()
	var cancels []context.CancelFunc
	for k, entry := range r.runs {
		if !match(k) {
			continue
		}
		delete(r.runs, k)
		if entry.cancel != nil {
			cancels = append(cancels, entry.cancel)
		}
	}
	r.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	return len(cancels)
}

// RegisterApproval stores a callback under id for later resolution.
func (r *TurnRegistry) RegisterApproval(id string, fn func(bool)) {
	if id == "" || fn == nil {
		return
	}
	r.mu.Lock()
	if r.approvals == nil {
		r.approvals = make(map[string]func(bool))
	}
	r.approvals[id] = fn
	r.mu.Unlock()
}

// UnregisterApproval removes any pending approval callback registered under id.
func (r *TurnRegistry) UnregisterApproval(id string) {
	if id == "" {
		return
	}
	r.mu.Lock()
	delete(r.approvals, id)
	r.mu.Unlock()
}

// ResolveApproval removes the callback registered under id under lock and
// invokes it outside the lock. Returns false if no callback was registered.
func (r *TurnRegistry) ResolveApproval(id string, allow bool) bool {
	if id == "" {
		return false
	}
	r.mu.Lock()
	fn := r.approvals[id]
	delete(r.approvals, id)
	r.mu.Unlock()
	if fn != nil {
		fn(allow)
		return true
	}
	return false
}

// TurnTextResolver supplies optional localized copy for Interactive Bot Turn
// lifecycle messages. Nil fields fall back to English defaults matching
// internal/i18n/locales/en.json.
type TurnTextResolver struct {
	FormatStatus func(key string, args map[string]any) string
	Stopped      func() string
	EmptyOutput  func() string
	StartFailed  func(provider agent.Provider, err error) string
	GoalTUIOnly  func() string
}

func (t TurnTextResolver) formatStatus(key string, args map[string]any) string {
	if t.FormatStatus != nil {
		return strings.TrimSpace(t.FormatStatus(key, args))
	}
	return ""
}

func (t TurnTextResolver) stopped() string {
	if t.Stopped != nil {
		if s := t.Stopped(); s != "" {
			return s
		}
	}
	return defaultTurnStoppedText
}

func (t TurnTextResolver) emptyOutput() string {
	if t.EmptyOutput != nil {
		if s := t.EmptyOutput(); s != "" {
			return s
		}
	}
	return defaultTurnEmptyOutputText
}

func (t TurnTextResolver) startFailed(provider agent.Provider, err error) string {
	if t.StartFailed != nil {
		if s := t.StartFailed(provider, err); s != "" {
			return s
		}
	}
	return fmt.Sprintf("Failed to start %s: %v", provider, err)
}

func (t TurnTextResolver) goalTUIOnly() string {
	if t.GoalTUIOnly != nil {
		if s := t.GoalTUIOnly(); s != "" {
			return s
		}
	}
	return defaultGoalTUIOnlyText
}

// InteractiveTurnConfig configures a single Interactive Bot Turn.
type InteractiveTurnConfig struct {
	Registry          *TurnRegistry
	Runner            agent.Runner
	Manager           *Manager
	RunKey            string
	BotID             string
	ChatID            string
	PermissionMode    string
	Request           agent.RunRequest
	MessageID         string
	Message           *BotMessage
	StartedAt         time.Time
	Prepare           func(ctx context.Context, req *agent.RunRequest) error
	SyncToolDisplay   bool
	FormatToolDisplay func(label, cmd string) string
	OnQuestions       func(ctx context.Context, ev agent.Event)
	OnApproval        func(ctx context.Context, ev agent.Event, decide func(allow bool))
	OnSessionConfig   func(opts []agent.PermissionOption)
	OnSession         func(sessionID string)
	OnUpdate          func(msg BotMessage)
	OnDone            func(msg BotMessage, failed bool)
	Text              TurnTextResolver
}

// ApplyTurnSnapshot copies streaming turn fields from snap onto m.
// It is safe to call on a nil receiver.
func (m *BotMessage) ApplyTurnSnapshot(snap BotMessage) {
	if m == nil {
		return
	}
	m.Text = snap.Text
	m.Thinking = snap.Thinking
	m.Tools = slices.Clone(snap.Tools)
	m.ToolCalls = slices.Clone(snap.ToolCalls)
	m.Worklog = slices.Clone(snap.Worklog)
	m.Streaming = snap.Streaming
	m.Failed = snap.Failed
	m.DurationMS = snap.DurationMS
}

func cloneBotMessage(m BotMessage) BotMessage {
	m.Tools = slices.Clone(m.Tools)
	m.ToolCalls = slices.Clone(m.ToolCalls)
	m.Worklog = slices.Clone(m.Worklog)
	m.Attachments = slices.Clone(m.Attachments)
	if m.CreateBotOffer != nil {
		offer := *m.CreateBotOffer
		offer.AllowedRepos = slices.Clone(offer.AllowedRepos)
		m.CreateBotOffer = &offer
	}
	return m
}

func hasMeaningfulToolUpdate(ev agent.Event) bool {
	return strings.TrimSpace(ev.ToolLabel) != "" ||
		strings.TrimSpace(ev.ToolCommand) != "" ||
		ev.ToolAction != "" ||
		strings.TrimSpace(ev.ToolTarget) != "" ||
		strings.TrimSpace(ev.ToolSummary) != ""
}

func eventErrorText(ev agent.Event) string {
	msg := strings.TrimSpace(ev.Err)
	if msg == "" {
		msg = strings.TrimSpace(ev.Text)
	}
	return msg
}

func dispatchApproval(handleReady <-chan struct{}, handleRef *atomic.Pointer[agent.RunHandle], approvalID string, allow bool) {
	dec := agent.ApprovalDeny
	if allow {
		dec = agent.ApprovalAllowOnce
	}
	resolve := func() {
		if h := handleRef.Load(); h != nil {
			h.ResolveApproval(approvalID, dec)
		}
	}
	select {
	case <-handleReady:
		resolve()
	default:
		go func() {
			<-handleReady
			resolve()
		}()
	}
}

func markToolCallsDone(msg *BotMessage) {
	for i := range msg.ToolCalls {
		msg.ToolCalls[i].Done = true
	}
}

func finalizeEarlyTurn(msg *BotMessage, startedAt time.Time, failed bool, fallbackText string, cfg InteractiveTurnConfig) {
	msg.Streaming = false
	msg.DurationMS = time.Since(startedAt).Milliseconds()
	markToolCallsDone(msg)
	if failed {
		msg.Failed = true
	}
	if strings.TrimSpace(msg.Text) == "" && fallbackText != "" {
		msg.Text = fallbackText
	}
	snap := cloneBotMessage(*msg)
	if cfg.OnUpdate != nil {
		cfg.OnUpdate(snap)
	}
	if cfg.OnDone != nil {
		cfg.OnDone(snap, msg.Failed)
	}
}

// StartInteractiveTurn registers a cancellable Interactive Bot Turn in
// cfg.Registry (when provided), runs RunInteractiveTurn on a goroutine, clears
// the registry entry using its generation ID on exit, and closes done.
func StartInteractiveTurn(parentCtx context.Context, cfg InteractiveTurnConfig) (uint64, <-chan struct{}) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	var gen uint64
	if cfg.Registry != nil && cfg.RunKey != "" {
		gen = cfg.Registry.RegisterRun(cfg.RunKey, cancel)
	}
	done := make(chan struct{})
	go func() {
		defer func() {
			cancel()
			if cfg.Registry != nil && cfg.RunKey != "" {
				cfg.Registry.ClearRun(cfg.RunKey, gen)
			}
			close(done)
		}()
		RunInteractiveTurn(ctx, cfg)
	}()
	return gen, done
}

// RunInteractiveTurn executes an Interactive Bot Turn synchronously until the
// underlying runner finishes or ctx is cancelled.
//
// Memory extraction, sidecar syncing, and auto-distillation run strictly when
// the turn finishes via EventDone/EventTurnCompleted with no failure, empty
// terminal outcome, and ctx.Err() == nil. Cancelled, failed, or incomplete
// exits still emit final OnUpdate/OnDone notifications without touching memory.
func RunInteractiveTurn(ctx context.Context, cfg InteractiveTurnConfig) {
	if ctx == nil {
		ctx = context.Background()
	}
	startedAt := cfg.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	var msg BotMessage
	if cfg.Message != nil {
		msg = cloneBotMessage(*cfg.Message)
	}
	if msg.ID == "" && cfg.MessageID != "" {
		msg.ID = cfg.MessageID
	}
	if msg.BotID == "" && cfg.BotID != "" {
		msg.BotID = cfg.BotID
	}
	req := cfg.Request

	if cfg.Prepare != nil {
		prepErr := cfg.Prepare(ctx, &req)
		if ctx.Err() != nil {
			finalizeEarlyTurn(&msg, startedAt, false, cfg.Text.stopped(), cfg)
			return
		}
		if prepErr != nil {
			finalizeEarlyTurn(&msg, startedAt, true, prepErr.Error(), cfg)
			return
		}
	}

	if cfg.Runner == nil {
		msg.Text = cfg.Text.startFailed(req.Provider, errors.New("agent runner unavailable"))
		finalizeEarlyTurn(&msg, startedAt, true, "", cfg)
		return
	}

	var mu sync.Mutex
	var streamTracker BotStreamTracker
	var textLen int
	var lastStatus string
	var sawTerminal, failed bool
	var terminalOutcome agent.TurnOutcome
	var handleRef atomic.Pointer[agent.RunHandle]
	handleReady := make(chan struct{})

	handle, startErr := cfg.Runner.Start(ctx, req, func(ev agent.Event) {
		switch ev.Kind {
		case agent.EventQuestions:
			if ev.QuestionRequest != nil && len(ev.Questions) == 0 {
				ev.QuestionRequest.Reply(nil)
				return
			}
			if cfg.OnQuestions == nil {
				if ev.QuestionRequest != nil {
					ev.QuestionRequest.Reply(nil)
				}
				return
			}
			cfg.OnQuestions(ctx, ev)

		case agent.EventApproval:
			apID := strings.TrimSpace(ev.ApprovalID)
			if apID == "" {
				return
			}
			var decideOnce sync.Once
			decide := func(allow bool) {
				decideOnce.Do(func() {
					dispatchApproval(handleReady, &handleRef, apID, allow)
				})
			}
			if IsSelfManagementCLIApproval(ev) || AutoAllowsApprovals(cfg.PermissionMode, req.Provider, req.Mode) {
				decide(true)
				return
			}
			if cfg.OnApproval == nil {
				decide(false)
				return
			}
			cfg.OnApproval(ctx, ev, decide)

		case agent.EventSessionConfig:
			if ev.SessionConfig != nil && len(ev.SessionConfig.Modes) > 0 && agent.UsesWorkspaceModes(req.Provider) {
				if cfg.OnSessionConfig != nil {
					cfg.OnSessionConfig(slices.Clone(ev.SessionConfig.Modes))
				}
			}

		case agent.EventSession:
			sid := strings.TrimSpace(ev.SessionID)
			if sid == "" {
				sid = strings.TrimSpace(ev.Text)
			}
			if sid != "" && cfg.OnSession != nil {
				cfg.OnSession(sid)
			}

		case agent.EventThinking:
			mu.Lock()
			changed := streamTracker.ApplyThinking(&msg, ev)
			var snap BotMessage
			if changed {
				snap = cloneBotMessage(msg)
			}
			mu.Unlock()
			if changed && cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventText:
			if ev.Text == "" && !ev.ReplaceBlock {
				return
			}
			mu.Lock()
			if textLen == 0 && lastStatus != "" && msg.Text == lastStatus {
				msg.Text = ""
			}
			if streamTracker.ApplyText(&msg, ev) {
				textLen = len(msg.Text)
			}
			snap := cloneBotMessage(msg)
			mu.Unlock()
			if cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventToolStart:
			mu.Lock()
			streamTracker.ApplyToolStart(&msg, ev, cfg.SyncToolDisplay, cfg.FormatToolDisplay)
			snap := cloneBotMessage(msg)
			mu.Unlock()
			if cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventToolUpdate:
			// ACP providers like OpenCode emit empty tool input on start and
			// deliver command/label metadata later; skip pure progress chunks.
			if !hasMeaningfulToolUpdate(ev) {
				return
			}
			mu.Lock()
			changed := msg.ApplyToolUpdate(ev, cfg.SyncToolDisplay, cfg.FormatToolDisplay)
			var snap BotMessage
			if changed {
				snap = cloneBotMessage(msg)
			}
			mu.Unlock()
			if changed && cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventToolEnd:
			mu.Lock()
			msg.ApplyToolEnd(ev, cfg.SyncToolDisplay, cfg.FormatToolDisplay)
			snap := cloneBotMessage(msg)
			mu.Unlock()
			if cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventToolDiscard:
			mu.Lock()
			msg.DiscardTool(ev.ToolID)
			snap := cloneBotMessage(msg)
			mu.Unlock()
			if cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventStatus:
			label := strings.TrimSpace(ev.Text)
			if ev.StatusKey != "" {
				if resolved := cfg.Text.formatStatus(ev.StatusKey, ev.StatusArgs); resolved != "" {
					label = resolved
				}
			}
			if label == "" {
				return
			}
			mu.Lock()
			lastStatus = label
			emit := textLen == 0 && !failed
			var snap BotMessage
			if emit {
				msg.Text = label
				snap = cloneBotMessage(msg)
			}
			mu.Unlock()
			if emit && cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventGoalFallback:
			fallback := cfg.Text.goalTUIOnly()
			mu.Lock()
			failed = true
			terminalOutcome = agent.TurnFailed
			msg.Failed = true
			msg.Text = fallback
			snap := cloneBotMessage(msg)
			mu.Unlock()
			if cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventError:
			errMsg := eventErrorText(ev)
			mu.Lock()
			failed = true
			msg.Failed = true
			if ev.Outcome != "" {
				terminalOutcome = ev.Outcome
			}
			var snap BotMessage
			emit := errMsg != ""
			if emit {
				if msg.Text == "" {
					msg.Text = errMsg
				} else {
					msg.Text += "\n\n" + errMsg
				}
				snap = cloneBotMessage(msg)
			}
			mu.Unlock()
			if emit && cfg.OnUpdate != nil {
				cfg.OnUpdate(snap)
			}

		case agent.EventDone, agent.EventTurnCompleted:
			mu.Lock()
			sawTerminal = true
			if ev.Outcome != "" {
				terminalOutcome = ev.Outcome
				failed = true
				msg.Failed = true
			}
			mu.Unlock()
		}
	})
	if startErr != nil {
		close(handleReady)
		msg.Text = cfg.Text.startFailed(req.Provider, startErr)
		finalizeEarlyTurn(&msg, startedAt, true, "", cfg)
		return
	}
	handleRef.Store(handle)
	close(handleReady)
	defer handle.Cancel()

	select {
	case <-handle.Done():
	case <-ctx.Done():
		handle.Cancel()
		<-handle.Done()
	}

	// Finalize after handle.Done() so a clean EventTurnCompleted followed by a
	// failing EventDone or EventError never triggers memory side effects or
	// reports success prematurely.
	elapsedMS := time.Since(startedAt).Milliseconds()
	mu.Lock()
	msg.Streaming = false
	msg.DurationMS = elapsedMS
	markToolCallsDone(&msg)
	isFailed := failed || msg.Failed || terminalOutcome != ""
	if isFailed {
		msg.Failed = true
	}
	if strings.TrimSpace(msg.Text) == "" {
		if ctx.Err() != nil {
			msg.Text = cfg.Text.stopped()
		} else if sawTerminal && !msg.Failed {
			if lastStatus != "" {
				msg.Text = lastStatus
			} else {
				msg.Text = cfg.Text.emptyOutput()
			}
		}
	}
	finalText := msg.Text
	runMemory := sawTerminal && !isFailed && ctx.Err() == nil && terminalOutcome == ""
	mu.Unlock()

	if runMemory && cfg.Manager != nil && cfg.BotID != "" {
		var addedInline []MemoryEntry
		if finalText != "" {
			cleaned, added := cfg.Manager.ExtractAndSaveAutoMemories(cfg.BotID, finalText)
			addedInline = added
			if cleaned != finalText && cleaned != "" {
				mu.Lock()
				msg.Text = cleaned
				mu.Unlock()
			}
		}
		cfg.Manager.SyncAllSidecars()
		if len(addedInline) == 0 && cfg.ChatID != "" {
			cfg.Manager.ScheduleAutoDistill(cfg.BotID, cfg.ChatID)
		}
	}

	mu.Lock()
	snap := cloneBotMessage(msg)
	mu.Unlock()
	if cfg.OnUpdate != nil {
		cfg.OnUpdate(snap)
	}
	if cfg.OnDone != nil {
		cfg.OnDone(snap, isFailed)
	}
}

// UnattendedExecutorConfig configures the shared Unattended Bot Turn executor
// used by Automations, Look-around heartbeats, and inbound connectors.
type UnattendedExecutorConfig struct {
	Runner       agent.Runner
	Manager      *Manager
	Locale       string
	DefaultModel func(prov agent.Provider) string
	HookURL      func(threadID string) string
	ThreadID     func(bot *Bot) string
	GoalTUIOnly  func() string
}

// NewUnattendedExecutor returns an AgentExecutor that runs Unattended Bot Turns
// using the canonical provider parser, permission normalization, context-aware
// MCP resolution, first-turn prompt assembly ("Task:" label), structured
// Self-Management CLI approval guard, question auto-dismissal, and strict
// error/outcome failure semantics.
func NewUnattendedExecutor(cfg UnattendedExecutorConfig) AgentExecutor {
	return func(ctx context.Context, b *Bot, prompt, workDir string) (string, error) {
		if cfg.Runner == nil || b == nil {
			return "", errors.New("agent runner unavailable")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		prov := agent.ParseProvider(b.Provider)
		mode := ParsePermissionMode(prov, b.PermissionMode)
		model := strings.TrimSpace(b.Model)
		if model == "" && cfg.DefaultModel != nil {
			model = strings.TrimSpace(cfg.DefaultModel(prov))
		}
		threadID := "bot::" + b.ID + "::auto"
		if cfg.ThreadID != nil {
			if custom := strings.TrimSpace(cfg.ThreadID(b)); custom != "" {
				threadID = custom
			}
		}
		var mcpServers []map[string]any
		var ctrlEnv []string
		if cfg.Manager != nil {
			mcpServers = cfg.Manager.ResolveMCPServersContext(ctx, b.ID)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			homeChatID := ""
			if len(b.Chats) > 0 {
				homeChatID = b.Chats[0].ID
			}
			ctrlEnv = cfg.Manager.ControlEnv(b.ID, homeChatID, nil)
		}
		req := agent.RunRequest{
			Provider:     prov,
			WorktreePath: workDir,
			Prompt: BuildTurnPrompt(b, prompt, TurnPromptOptions{
				Locale:      cfg.Locale,
				IsFirstTurn: true,
				InputLabel:  "Task:",
			}),
			Model:       model,
			Effort:      strings.TrimSpace(b.Effort),
			ServiceTier: strings.TrimSpace(b.ServiceTier),
			Mode:        mode,
			ThreadID:    threadID,
			MCPServers:  mcpServers,
			Environment: ctrlEnv,
		}
		if cfg.HookURL != nil {
			req.HookURL = cfg.HookURL(threadID)
		}
		goalFallback := defaultGoalTUIOnlyText
		if cfg.GoalTUIOnly != nil {
			if s := cfg.GoalTUIOnly(); s != "" {
				goalFallback = s
			}
		}

		var outMu sync.Mutex
		var outBuf agent.FinalTextCollector
		var lastErr string
		var outcome agent.TurnOutcome
		var handleRef atomic.Pointer[agent.RunHandle]
		handleReady := make(chan struct{})

		handle, err := cfg.Runner.Start(ctx, req, func(ev agent.Event) {
			switch ev.Kind {
			case agent.EventQuestions:
				if ev.QuestionRequest != nil {
					ev.QuestionRequest.Reply(nil)
				}
			case agent.EventApproval:
				apID := strings.TrimSpace(ev.ApprovalID)
				if apID == "" {
					return
				}
				allow := IsSelfManagementCLIApproval(ev) || AutoAllowsApprovals(b.PermissionMode, prov, mode)
				dispatchApproval(handleReady, &handleRef, apID, allow)
			default:
				outMu.Lock()
				defer outMu.Unlock()
				switch ev.Kind {
				case agent.EventText:
					outBuf.ApplyText(ev.BlockID, ev.Text, ev.ReplaceBlock)
				case agent.EventToolStart:
					outBuf.OnToolStart()
				case agent.EventToolEnd:
					outBuf.OnToolEnd()
				case agent.EventGoalFallback:
					lastErr = goalFallback
					outcome = agent.TurnFailed
				case agent.EventError:
					msg := eventErrorText(ev)
					if msg != "" {
						lastErr = msg
					} else if lastErr == "" {
						lastErr = "agent error"
					}
					if ev.Outcome != "" {
						outcome = ev.Outcome
					}
				case agent.EventDone, agent.EventTurnCompleted:
					if ev.Outcome != "" {
						outcome = ev.Outcome
					}
				}
			}
		})
		if err != nil {
			close(handleReady)
			return "", err
		}
		handleRef.Store(handle)
		close(handleReady)
		defer handle.Cancel()

		select {
		case <-handle.Done():
		case <-ctx.Done():
			handle.Cancel()
			<-handle.Done()
			return "", ctx.Err()
		}

		outMu.Lock()
		text := strings.TrimSpace(outBuf.String())
		errStr := lastErr
		doneOutcome := outcome
		outMu.Unlock()
		// Fail even if partial text arrived before the error or terminal outcome
		// so unattended callers never treat truncated output as success.
		if errStr != "" {
			return "", errors.New(errStr)
		}
		if doneOutcome != "" {
			return "", fmt.Errorf("bot turn %s", doneOutcome)
		}
		return text, nil
	}
}
