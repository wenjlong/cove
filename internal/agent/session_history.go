package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"cove/internal/agent/history"
)

// SessionTranscript is a normalized conversation snapshot recovered from a CLI
// agent's native session storage (disk JSONL, SQLite, or ACP session/load replay).
type SessionTranscript = history.Transcript

// SessionHistoryRequest identifies the provider session to read or discover.
type SessionHistoryRequest struct {
	Provider     Provider
	WorktreePath string
	SessionID    string
	// DiscoveredAfter optionally allows discovering a brand-new session created
	// inside WorktreePath at or after this timestamp when SessionID is empty.
	DiscoveredAfter time.Time
	CLI             CLIStatus
}

func (r SessionHistoryRequest) toHistory() history.Request {
	return history.Request{
		Provider:        string(r.Provider),
		WorktreePath:    r.WorktreePath,
		SessionID:       r.SessionID,
		DiscoveredAfter: r.DiscoveredAfter,
		CLIPath:         r.CLI.Path,
		InWSL:           r.CLI.InWSL(),
	}
}

// LocalSession keeps the exact file discovered during listing.
type LocalSession = history.LocalSession

// LoadedSession pairs a discovered local session with its parsed transcript.
type LoadedSession = history.LoadedSession

func defaultHistoryDeps() history.Deps {
	return history.Deps{
		SemanticizeToolCall: func(name, rawTitle, rawKind string, rawInput json.RawMessage) history.SemanticTool {
			sem := SemanticizeToolCall(name, rawTitle, rawKind, rawInput)
			return history.SemanticTool{
				Kind:    sem.Kind,
				Action:  sem.Action,
				Target:  sem.Target,
				Summary: sem.Summary,
				Label:   sem.Label,
			}
		},
		KindForAction:        KindForAction,
		UnwrapShellCommand:   UnwrapShellCommand,
		FormatClaudeToolCall: formatClaudeToolCall,
		FormatAgyToolCall:    formatAgyToolCall,
		AgyBrainRoots:        agyBrainRoots,
		FindAgyTranscriptDir: findAgyTranscriptDir,
	}
}

// SupportsLocalSessions reports whether provider stores listable local sessions.
func SupportsLocalSessions(p Provider) bool {
	return history.SupportsLocalSessions(string(p))
}

// ListLocalSessions never starts a CLI or loads credentials.
func ListLocalSessions(ctx context.Context, p Provider) ([]LocalSession, error) {
	return history.ListLocalSessions(ctx, string(p), defaultHistoryDeps())
}

// LoadLocalSessions reads one picker selection, sharing a single SQLite snapshot
// across sessions from the same database.
func LoadLocalSessions(ctx context.Context, chosen []LocalSession) []LoadedSession {
	return history.LoadLocalSessions(ctx, chosen, defaultHistoryDeps())
}

// LoadSessionTranscript loads the conversation transcript for req from local
// CLI storage (Claude, Codex, Antigravity, Pi) or via ACP `session/load`
// replay for ACP-backed CLIs.
func LoadSessionTranscript(ctx context.Context, req SessionHistoryRequest) (SessionTranscript, error) {
	deps := defaultHistoryDeps()
	deps.LoadACP = func(ctx context.Context, hReq history.Request) (history.Transcript, error) {
		return loadACPSessionTranscript(ctx, SessionHistoryRequest{
			Provider:        Provider(hReq.Provider),
			WorktreePath:    hReq.WorktreePath,
			SessionID:       hReq.SessionID,
			DiscoveredAfter: hReq.DiscoveredAfter,
			CLI:             req.CLI,
		})
	}
	return history.LoadSessionTranscript(ctx, req.toHistory(), deps)
}

func sameWorkspaceDir(a, b string) bool {
	return history.SameWorkspaceDir(a, b)
}

func sessionPreviewTitle(first string) string {
	return history.SessionPreviewTitle(first)
}

func findClaudeSessionFile(ctx context.Context, req SessionHistoryRequest) (string, string) {
	return history.FindClaudeSessionFile(ctx, req.toHistory())
}

func readClaudeTranscript(ctx context.Context, path, sid string) (SessionTranscript, error) {
	return history.ReadClaudeTranscript(ctx, path, sid, defaultHistoryDeps())
}

func findCodexSessionFile(ctx context.Context, req SessionHistoryRequest) (string, string) {
	return history.FindCodexSessionFile(ctx, req.toHistory())
}

func readCodexTranscript(ctx context.Context, path, sid string) (SessionTranscript, error) {
	return history.ReadCodexTranscript(ctx, path, sid, defaultHistoryDeps())
}

func codexHomeRoot() string {
	return history.CodexHomeRoot()
}

func readJSONLLines(ctx context.Context, path string, maxLine int, fn func([]byte)) error {
	return history.ReadJSONLLines(ctx, path, maxLine, fn)
}

const (
	acpHistoryTimeout      = 15 * time.Second
	maxACPHistoryLineBytes = 16 * 1024 * 1024
)

func acpHistoryConfig(req RunRequest) (acpConfig, bool) {
	if supportsACPCLISessions(req.Provider) {
		cfg := acpCLIConfig(req)
		return cfg, len(cfg.Args) > 0
	}
	switch req.Provider {
	case ProviderAntigravity:
		return acpConfig{
			Label:          "agy acp",
			ProviderName:   "Antigravity",
			Args:           buildAntigravityACPArgs(req),
			FormatToolCall: formatAgyToolCall,
		}, true
	case ProviderOpenCode:
		return acpConfig{
			Label:          "opencode acp",
			ProviderName:   "OpenCode",
			Args:           buildOpenCodeACPArgs(req),
			ExtraEnv:       buildOpenCodeACPEnv(req),
			FormatToolCall: formatToolCall,
		}, true
	case ProviderMiMoCode:
		return miMoCodeACPConfig(req, nil), true
	case ProviderHermes:
		return acpConfig{
			Label:          "hermes acp",
			ProviderName:   "Hermes",
			Args:           []string{"acp"},
			ExtraEnv:       buildHermesACPEnv(req),
			FormatToolCall: formatHermesToolCall,
		}, true
	case ProviderGrok:
		return grokACPConfig(req), true
	case ProviderKimi:
		return acpConfig{
			Label:          "kimi acp",
			ProviderName:   "Kimi Code",
			Args:           []string{"acp"},
			FormatToolCall: formatToolCall,
		}, true
	case ProviderDSH:
		return acpConfig{
			Label:          "dsh --profile acp",
			ProviderName:   "DSH",
			Args:           []string{"--profile", "acp"},
			FormatToolCall: formatToolCall,
		}, true
	case ProviderDroid:
		return acpConfig{
			Label:          "droid exec --output-format acp",
			ProviderName:   "Factory Droid",
			Args:           []string{"exec", "--output-format", "acp"},
			FormatToolCall: formatToolCall,
		}, true
	default:
		return acpConfig{}, false
	}
}

func loadACPSessionTranscript(ctx context.Context, req SessionHistoryRequest) (SessionTranscript, error) {
	if req.SessionID == "" {
		return SessionTranscript{}, nil
	}
	runReq := RunRequest{
		Provider:     req.Provider,
		WorktreePath: req.WorktreePath,
		SessionID:    req.SessionID,
	}
	cfg, ok := acpHistoryConfig(runReq)
	if !ok {
		return SessionTranscript{SessionID: req.SessionID}, nil
	}

	binPath := req.CLI.Path
	var err error
	if !req.CLI.InWSL() {
		if strings.TrimSpace(binPath) == "" {
			binPath, err = ResolveCLI(BinaryName(req.Provider))
			if err != nil {
				return SessionTranscript{SessionID: req.SessionID}, nil
			}
		}
		binPath, cfg.Args, err = resolveCLICommand(runReq, binPath, cfg.Args, false)
		if err != nil {
			return SessionTranscript{SessionID: req.SessionID}, nil
		}
	} else {
		runReq, err = req.CLI.wsl.linuxRequest(ctx, runReq)
		if err != nil {
			return SessionTranscript{SessionID: req.SessionID}, nil
		}
		cmd, err := newCLIProcess(runReq, binPath, cfg.Args, cfg.ExtraEnv)
		if err != nil {
			return SessionTranscript{SessionID: req.SessionID}, nil
		}
		return loadACPSessionTranscriptWithProcess(ctx, cmd, req.Provider, runReq.WorktreePath, req.SessionID, cfg.AuthMethod)
	}

	return loadACPSessionTranscriptWithCmd(
		ctx,
		binPath,
		cfg.Args,
		cfg.ExtraEnv,
		req.Provider,
		req.WorktreePath,
		req.SessionID,
		cfg.AuthMethod,
	)
}

func loadACPSessionTranscriptWithCmd(
	ctx context.Context,
	binPath string,
	args []string,
	extraEnv []string,
	provider Provider,
	cwd string,
	sessionID string,
	authMethod func(json.RawMessage) (string, error),
) (SessionTranscript, error) {
	if strings.TrimSpace(binPath) == "" || strings.TrimSpace(sessionID) == "" {
		return SessionTranscript{SessionID: sessionID}, nil
	}
	if strings.TrimSpace(cwd) == "" {
		cwd = os.TempDir()
	}
	cmd := newAgentProcess(exec.Command(binPath, args...))
	cmd.Dir = cwd
	if len(extraEnv) > 0 {
		cmd.Env = append(cmd.Environ(), extraEnv...)
	}
	return loadACPSessionTranscriptWithProcess(ctx, cmd, provider, cwd, sessionID, authMethod)
}

func loadACPSessionTranscriptWithProcess(
	ctx context.Context,
	cmd *agentProcess,
	provider Provider,
	cwd string,
	sessionID string,
	authMethod func(json.RawMessage) (string, error),
) (SessionTranscript, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, acpHistoryTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return SessionTranscript{}, err
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return SessionTranscript{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return SessionTranscript{}, err
	}
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return SessionTranscript{}, err
	}

	var killOnce sync.Once
	killProcess := func() {
		killOnce.Do(func() {
			_ = cmd.kill()
		})
	}
	readDone := make(chan error, 1)
	readFinished := make(chan struct{})
	defer func() {
		_ = stdin.Close()
		killProcess()
		// Honor os/exec.Cmd.StdoutPipe contract: drain/exit the reader goroutine
		// before cmd.Wait closes the pipe FD.
		<-readFinished
		_ = cmd.Wait()
	}()

	stopWatch := context.AfterFunc(ctx, killProcess)
	defer stopWatch()

	var (
		writeMu sync.Mutex
		nextID  = 1
		replay  acpReplayCollector
	)
	type rpcReply struct {
		result json.RawMessage
		err    error
	}
	var (
		waitMu  sync.Mutex
		waiters = make(map[string]chan rpcReply)
	)

	sendJSON := func(payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = stdin.Write(append(raw, '\n'))
		return err
	}

	go func() {
		defer close(readFinished)
		reader := bufio.NewReaderSize(stdout, 64*1024)
		var line []byte
		skipping := false
		for {
			part, rErr := reader.ReadSlice('\n')
			if !skipping {
				if len(line)+len(part) > maxACPHistoryLineBytes {
					skipping = true
				} else {
					line = append(line, part...)
				}
			}
			if rErr == bufio.ErrBufferFull {
				continue
			}
			if !skipping && len(line) > 0 {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					var msg acpMessage
					if json.Unmarshal(trimmed, &msg) == nil {
						if msg.Method == "" && len(msg.ID) > 0 {
							key := strings.Trim(strings.TrimSpace(string(msg.ID)), `"`)
							waitMu.Lock()
							ch := waiters[key]
							delete(waiters, key)
							waitMu.Unlock()
							if ch != nil {
								if msg.Error != nil {
									ch <- rpcReply{err: errors.New(msg.Error.Message)}
								} else {
									ch <- rpcReply{result: msg.Result}
								}
							}
						} else if msg.Method == "session/update" {
							replay.handleParams(sessionID, msg.Params)
						} else if msg.Method != "" && len(msg.ID) > 0 {
							// Decline any server-initiated RPC during read-only replay so the probe never blocks.
							_ = sendJSON(map[string]any{
								"jsonrpc": "2.0",
								"id":      msg.ID,
								"error":   map[string]any{"code": -32601, "message": "read-only history load"},
							})
						}
					}
				}
			}
			line = line[:0]
			skipping = false
			if rErr != nil {
				if errors.Is(rErr, io.EOF) {
					readDone <- nil
				} else {
					readDone <- rErr
				}
				return
			}
		}
	}()

	call := func(method string, params any) (json.RawMessage, error) {
		id := nextID
		nextID++
		key := fmt.Sprintf("%d", id)
		ch := make(chan rpcReply, 1)
		waitMu.Lock()
		waiters[key] = ch
		waitMu.Unlock()
		if err := sendJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
			"params":  params,
		}); err != nil {
			waitMu.Lock()
			delete(waiters, key)
			waitMu.Unlock()
			return nil, err
		}
		select {
		case rep := <-ch:
			return rep.result, rep.err
		case rErr := <-readDone:
			// The reader delivers the reply before signaling EOF; prefer an
			// already-queued reply over the stream ending on the same turn.
			select {
			case rep := <-ch:
				return rep.result, rep.err
			default:
			}
			if rErr != nil {
				return nil, rErr
			}
			return nil, io.EOF
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	capabilities := map[string]any{}
	if provider == ProviderCursor {
		capabilities["_meta"] = cursorModelCapabilities()
	}
	initRes, err := call("initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": capabilities,
		"clientInfo":         map[string]any{"name": "cove", "version": "1.0.0"},
	})
	if err != nil {
		return SessionTranscript{}, err
	}
	if authMethod != nil {
		method, err := authMethod(initRes)
		if err != nil {
			return SessionTranscript{}, err
		}
		if method != "" {
			if _, err := call("authenticate", map[string]any{
				"methodId": method,
				"_meta":    map[string]bool{"headless": true},
			}); err != nil {
				return SessionTranscript{}, err
			}
		}
	}
	if _, err := call("session/load", map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": []any{},
	}); err != nil {
		return SessionTranscript{}, err
	}
	return SessionTranscript{SessionID: sessionID, Turns: replay.build()}, nil
}

type acpReplayCollector struct {
	mu           sync.Mutex
	b            history.TranscriptBuilder
	userBuf      strings.Builder
	thoughtBuf   strings.Builder
	assistantBuf strings.Builder
}

func (c *acpReplayCollector) flushUserLocked() {
	if c.userBuf.Len() > 0 {
		c.b.AddUser(c.userBuf.String())
		c.userBuf.Reset()
	}
}

func (c *acpReplayCollector) flushThoughtLocked() {
	if c.thoughtBuf.Len() > 0 {
		c.b.AppendThinking(c.thoughtBuf.String())
		c.thoughtBuf.Reset()
	}
}

func (c *acpReplayCollector) flushAssistantTextLocked() {
	if c.assistantBuf.Len() > 0 {
		c.b.AppendAssistantText(c.assistantBuf.String(), true)
		c.assistantBuf.Reset()
	}
}

func (c *acpReplayCollector) handleParams(wantSession string, raw json.RawMessage) {
	var env struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string          `json:"sessionUpdate"`
			Content       json.RawMessage `json:"content"`
			Text          string          `json:"text"`
			ToolCallID    string          `json:"toolCallId"`
			Title         string          `json:"title"`
			Kind          string          `json:"kind"`
			Status        string          `json:"status"`
			RawInput      json.RawMessage `json:"rawInput"`
			RawOutput     json.RawMessage `json:"rawOutput"`
		} `json:"update"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return
	}
	if wantSession != "" && env.SessionID != "" && env.SessionID != wantSession {
		return
	}
	upd := env.Update

	c.mu.Lock()
	defer c.mu.Unlock()

	switch upd.SessionUpdate {
	case "user_message_chunk":
		c.flushThoughtLocked()
		c.flushAssistantTextLocked()
		if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
			c.userBuf.WriteString(txt)
		}
	case "agent_thought_chunk":
		c.flushUserLocked()
		c.flushAssistantTextLocked()
		if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
			c.thoughtBuf.WriteString(txt)
		}
	case "agent_message_chunk":
		c.flushUserLocked()
		c.flushThoughtLocked()
		if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
			c.assistantBuf.WriteString(txt)
		}
	case "tool_call":
		c.flushUserLocked()
		c.flushThoughtLocked()
		c.flushAssistantTextLocked()
		sem := SemanticizeToolCall(upd.Title, upd.Title, upd.Kind, upd.RawInput)
		c.b.AddOrUpdateTool(SessionToolCall{
			ID:      upd.ToolCallID,
			Kind:    sem.Kind,
			Action:  sem.Action,
			Target:  sem.Target,
			Summary: sem.Summary,
			Label:   firstNonEmpty(sem.Label, upd.Title),
			Detail:  extractACPToolOutput(upd.Content, upd.RawOutput),
			Failed:  strings.EqualFold(upd.Status, "failed"),
		})
	case "tool_call_update":
		c.flushUserLocked()
		c.flushThoughtLocked()
		c.flushAssistantTextLocked()
		detail := extractACPToolOutput(upd.Content, upd.RawOutput)
		failed := strings.EqualFold(upd.Status, "failed")
		if upd.Title != "" || len(upd.RawInput) > 0 {
			sem := SemanticizeToolCall(upd.Title, upd.Title, upd.Kind, upd.RawInput)
			c.b.AddOrUpdateTool(SessionToolCall{
				ID:      upd.ToolCallID,
				Kind:    sem.Kind,
				Action:  sem.Action,
				Target:  sem.Target,
				Summary: sem.Summary,
				Label:   firstNonEmpty(sem.Label, upd.Title),
				Detail:  detail,
				Failed:  failed,
			})
		} else {
			c.b.AttachToolResult(upd.ToolCallID, detail, failed)
		}
	}
}

func (c *acpReplayCollector) build() []SessionTurn {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushUserLocked()
	c.flushThoughtLocked()
	c.flushAssistantTextLocked()
	return c.b.Build()
}
