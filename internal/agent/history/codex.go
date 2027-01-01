package history

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"cove/internal/harness"
)

// ---------------------------------------------------------------------------
// Codex CLI (~/.codex/sessions/YYYY/MM/DD/rollout-...-<session-id>.jsonl)
// ---------------------------------------------------------------------------

// CodexHomeRoot returns the configured Codex CLI home directory.
func CodexHomeRoot() string {
	if d := strings.TrimSpace(os.Getenv("CODEX_HOME")); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// FindCodexSessionFile locates the rollout JSONL file for req.
func FindCodexSessionFile(ctx context.Context, req Request) (string, string) {
	if ctx.Err() != nil {
		return "", req.SessionID
	}
	root := CodexHomeRoot()
	if root == "" {
		return "", req.SessionID
	}
	sessRoot := filepath.Join(root, "sessions")
	type fileEntry struct {
		path    string
		modTime time.Time
	}
	var files []fileEntry
	suffix := ""
	if req.SessionID != "" {
		suffix = req.SessionID + ".jsonl"
	}
	_ = filepath.WalkDir(sessRoot, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if suffix != "" {
			// Check filename before calling d.Info() to avoid stat'ing unrelated sessions.
			if !strings.HasSuffix(d.Name(), "-"+suffix) && d.Name() != suffix {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			files = append(files, fileEntry{path: path, modTime: info.ModTime()})
			return nil
		}
		if req.DiscoveredAfter.IsZero() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if !info.ModTime().Before(req.DiscoveredAfter.Add(-2 * time.Second)) {
			files = append(files, fileEntry{path: path, modTime: info.ModTime()})
		}
		return nil
	})
	if ctx.Err() != nil {
		return "", req.SessionID
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })
	if req.SessionID != "" {
		if len(files) > 0 {
			return files[0].path, req.SessionID
		}
		return "", req.SessionID
	}
	if strings.TrimSpace(req.WorktreePath) == "" {
		return "", ""
	}
	for _, f := range files {
		if ctx.Err() != nil {
			return "", ""
		}
		sid, cwd, parentID := readCodexSessionMeta(ctx, f.path)
		if parentID != "" || sid == "" {
			continue
		}
		if SameWorkspaceDir(cwd, req.WorktreePath) {
			return f.path, sid
		}
	}
	return "", ""
}

func readCodexSessionMeta(parent context.Context, path string) (sessionID, cwd, parentID string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	linesRead := 0
	_ = ReadJSONLLines(ctx, path, defaultAgentLineLimit, func(raw []byte) {
		linesRead++
		if linesRead > 15 {
			cancel()
			return
		}
		var env struct {
			Type    string `json:"type"`
			Payload struct {
				ID             string `json:"id"`
				SessionID      string `json:"session_id"`
				CWD            string `json:"cwd"`
				ParentThreadID string `json:"parent_thread_id"`
			} `json:"payload"`
		}
		if json.Unmarshal(raw, &env) == nil && env.Type == "session_meta" {
			sessionID = firstNonEmpty(env.Payload.ID, env.Payload.SessionID)
			cwd = env.Payload.CWD
			parentID = env.Payload.ParentThreadID
			cancel()
		}
	})
	return sessionID, cwd, parentID
}

func loadCodexSessionTranscript(ctx context.Context, req Request, deps Deps) (Transcript, error) {
	path, sid := FindCodexSessionFile(ctx, req)
	if path == "" {
		return Transcript{SessionID: sid}, nil
	}
	return ReadCodexTranscript(ctx, path, sid, deps)
}

// ReadCodexTranscript parses a Codex rollout JSONL file.
func ReadCodexTranscript(ctx context.Context, path, sid string, deps Deps) (Transcript, error) {
	// Codex rollout logs can emit overlapping streams for the same turn:
	// modern `event_msg.item_completed`, classic `response_item`, and legacy
	// `event_msg` (`user_message`/`agent_message`/`agent_reasoning`). Build each
	// independently in one pass and pick the richest non-empty stream so turns
	// are never duplicated.
	var modern, respItems, eventMsgs TranscriptBuilder
	hasModernMsg := false

	err := ReadJSONLLines(ctx, path, defaultAgentLineLimit, func(raw []byte) {
		var env struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(raw, &env) != nil {
			return
		}
		switch env.Type {
		case "session_meta":
			var meta struct {
				ID        string `json:"id"`
				SessionID string `json:"session_id"`
			}
			if json.Unmarshal(env.Payload, &meta) == nil && sid == "" {
				sid = firstNonEmpty(meta.ID, meta.SessionID)
			}
		case "event_msg":
			var ev struct {
				Type    string          `json:"type"`
				Message string          `json:"message"`
				Text    string          `json:"text"`
				Item    json.RawMessage `json:"item"`
			}
			if json.Unmarshal(env.Payload, &ev) != nil {
				return
			}
			switch ev.Type {
			case "token_count":
				var count struct {
					Info struct {
						Total  codexUsage `json:"total_token_usage"`
						Last   codexUsage `json:"last_token_usage"`
						Window int        `json:"model_context_window"`
					} `json:"info"`
				}
				if json.Unmarshal(env.Payload, &count) != nil {
					return
				}
				// Match thread/tokenUsage/updated. The latest model call describes
				// context occupancy, while the displayed token count is cumulative.
				u := count.Info.Total
				if u.tokenCount() == 0 {
					u = count.Info.Last
				}
				usage := harness.Usage{
					InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
					CachedTokens: u.CachedInputTokens, ThinkingTokens: u.ThinkingTokens,
					TotalTokens: u.tokenCount(), ContextUsed: count.Info.Last.tokenCount(),
					ContextWindow: count.Info.Window,
				}
				if usage.ContextUsed == 0 {
					usage.ContextUsed = u.InputTokens
				}
				for _, b := range []*TranscriptBuilder{&modern, &respItems, &eventMsgs} {
					b.SetUsage(usage)
				}
			case "item_completed":
				if applyCodexCompletedItem(&modern, ev.Item, deps) {
					hasModernMsg = true
				}
			case "user_message":
				if txt := cleanCodexUserText(firstNonEmpty(ev.Message, ev.Text)); txt != "" {
					eventMsgs.AddUser(txt)
				}
			case "agent_message":
				if txt := strings.TrimSpace(firstNonEmpty(ev.Message, ev.Text)); txt != "" {
					eventMsgs.AppendAssistantText(txt, true)
				}
			case "agent_reasoning":
				if txt := strings.TrimSpace(firstNonEmpty(ev.Text, ev.Message)); txt != "" {
					eventMsgs.AppendThinking(txt)
				}
			}
		case "response_item":
			applyCodexResponseItem(&respItems, env.Payload, deps)
		}
	})
	if err != nil {
		return Transcript{}, err
	}
	if hasModernMsg {
		return Transcript{SessionID: sid, Turns: modern.Build()}, nil
	}
	if turns := respItems.Build(); len(turns) > 0 {
		return Transcript{SessionID: sid, Turns: turns}, nil
	}
	return Transcript{SessionID: sid, Turns: eventMsgs.Build()}, nil
}

func applyCodexCompletedItem(b *TranscriptBuilder, raw json.RawMessage, deps Deps) bool {
	var item struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		SummaryText      []string                   `json:"summary_text"`
		RawContent       []string                   `json:"raw_content"`
		Command          []string                   `json:"command"`
		Status           string                     `json:"status"`
		AggregatedOutput string                     `json:"aggregated_output"`
		ExitCode         *int                       `json:"exit_code"`
		Changes          map[string]json.RawMessage `json:"changes"`
		Path             string                     `json:"path"`
		Server           string                     `json:"server"`
		Tool             string                     `json:"tool"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return false
	}
	switch item.Type {
	case "UserMessage":
		var parts []string
		for _, c := range item.Content {
			if strings.TrimSpace(c.Text) != "" {
				parts = append(parts, c.Text)
			}
		}
		if len(parts) > 0 {
			b.AddUser(strings.Join(parts, "\n"))
			return true
		}
	case "AgentMessage":
		var parts []string
		for _, c := range item.Content {
			if strings.TrimSpace(c.Text) != "" {
				parts = append(parts, c.Text)
			}
		}
		if len(parts) > 0 {
			b.AppendAssistantText(strings.Join(parts, "\n"), true)
			return true
		}
	case "Reasoning":
		src := item.SummaryText
		if len(src) == 0 {
			src = item.RawContent
		}
		for _, s := range src {
			b.AppendThinking(s)
		}
	case "CommandExecution":
		cmd := deps.unwrapShell(strings.Join(item.Command, " "))
		failed := strings.EqualFold(item.Status, "failed") || (item.ExitCode != nil && *item.ExitCode != 0)
		b.AddOrUpdateTool(harness.SessionToolCall{
			ID:     item.ID,
			Kind:   "command",
			Action: harness.ToolActionCommand,
			Target: cmd,
			Label:  cmd,
			Detail: truncateBlock(item.AggregatedOutput, 4000),
			Failed: failed,
		})
	case "FileChange":
		paths := make([]string, 0, len(item.Changes))
		for p := range item.Changes {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		target := strings.Join(paths, ", ")
		b.AddOrUpdateTool(harness.SessionToolCall{
			ID:     item.ID,
			Kind:   "edit",
			Action: harness.ToolActionEdit,
			Target: target,
			Label:  target,
			Failed: strings.EqualFold(item.Status, "failed"),
		})
	case "McpToolCall":
		label := strings.Trim(item.Server+"/"+item.Tool, "/")
		b.AddOrUpdateTool(harness.SessionToolCall{
			ID:     item.ID,
			Kind:   "mcp",
			Action: harness.ToolActionMCP,
			Target: label,
			Label:  label,
			Failed: strings.EqualFold(item.Status, "failed"),
		})
	case "ImageView":
		if item.Path != "" {
			b.AddOrUpdateTool(harness.SessionToolCall{
				ID:     item.ID,
				Kind:   "file",
				Action: harness.ToolActionRead,
				Target: item.Path,
				Label:  item.Path,
			})
		}
	}
	return false
}

func applyCodexResponseItem(b *TranscriptBuilder, raw json.RawMessage, deps Deps) {
	var item struct {
		Type      string `json:"type"`
		Role      string `json:"role"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		Input     string `json:"input"`
		Output    string `json:"output"`
		Content   []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Summary []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"summary"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return
	}
	switch item.Type {
	case "message":
		switch item.Role {
		case "user":
			var parts []string
			for _, c := range item.Content {
				if c.Type == "input_text" || c.Type == "text" {
					if txt := cleanCodexUserText(c.Text); txt != "" {
						parts = append(parts, txt)
					}
				}
			}
			if len(parts) > 0 {
				b.AddUser(strings.Join(parts, "\n"))
			}
		case "assistant":
			var parts []string
			for _, c := range item.Content {
				if c.Type == "output_text" || c.Type == "text" {
					if strings.TrimSpace(c.Text) != "" {
						parts = append(parts, c.Text)
					}
				}
			}
			if len(parts) > 0 {
				b.AppendAssistantText(strings.Join(parts, "\n"), true)
			}
		}
	case "reasoning":
		for _, s := range item.Summary {
			b.AppendThinking(s.Text)
		}
	case "function_call", "custom_tool_call":
		rawIn := json.RawMessage(item.Arguments)
		if len(rawIn) == 0 && strings.TrimSpace(item.Input) != "" {
			rawIn = json.RawMessage(item.Input)
		}
		sem := deps.semanticize(item.Name, "", "", rawIn)
		b.AddOrUpdateTool(harness.SessionToolCall{
			ID:      item.CallID,
			Kind:    sem.Kind,
			Action:  sem.Action,
			Target:  sem.Target,
			Summary: sem.Summary,
			Label:   sem.Label,
		})
	case "function_call_output", "custom_tool_call_output":
		b.AttachToolResult(item.CallID, item.Output, false)
	}
}

func cleanCodexUserText(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	for _, prefix := range []string{
		"# AGENTS.md",
		"<environment_context>",
		"<permissions instructions>",
		"<collaboration_mode>",
		"<user_instructions>",
		"<guardian_",
		"<node_repl_",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return ""
		}
	}
	return trimmed
}

