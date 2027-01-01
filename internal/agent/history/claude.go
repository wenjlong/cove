package history

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"cove/internal/harness"
)

// ---------------------------------------------------------------------------
// Claude Code (~/.claude/projects/*/<session-id>.jsonl)
// ---------------------------------------------------------------------------

func claudeConfigRoot() string {
	if d := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// FindClaudeSessionFile locates the JSONL transcript file for req.
func FindClaudeSessionFile(ctx context.Context, req Request) (string, string) {
	if ctx.Err() != nil {
		return "", req.SessionID
	}
	root := claudeConfigRoot()
	if root == "" {
		return "", req.SessionID
	}
	projectsDir := filepath.Join(root, "projects")
	projEntries, err := os.ReadDir(projectsDir)
	if err != nil {
		return "", req.SessionID
	}
	if req.SessionID != "" && !strings.ContainsAny(req.SessionID, `/\`) {
		fileName := req.SessionID + ".jsonl"
		for _, pe := range projEntries {
			if ctx.Err() != nil {
				return "", req.SessionID
			}
			if !pe.IsDir() {
				continue
			}
			cand := filepath.Join(projectsDir, pe.Name(), fileName)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, req.SessionID
			}
		}
		return "", req.SessionID
	}
	if req.DiscoveredAfter.IsZero() || strings.TrimSpace(req.WorktreePath) == "" {
		return "", ""
	}
	cutoff := req.DiscoveredAfter.Add(-2 * time.Second)
	type candidate struct {
		path    string
		id      string
		modTime time.Time
	}
	var cands []candidate
	for _, pe := range projEntries {
		if ctx.Err() != nil {
			return "", ""
		}
		if !pe.IsDir() {
			continue
		}
		dir := filepath.Join(projectsDir, pe.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fe := range files {
			if fe.IsDir() || !strings.HasSuffix(fe.Name(), ".jsonl") {
				continue
			}
			info, err := fe.Info()
			if err != nil || info.ModTime().Before(cutoff) {
				continue
			}
			cands = append(cands, candidate{
				path:    filepath.Join(dir, fe.Name()),
				id:      strings.TrimSuffix(fe.Name(), ".jsonl"),
				modTime: info.ModTime(),
			})
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].modTime.After(cands[j].modTime) })
	for _, c := range cands {
		if ctx.Err() != nil {
			return "", ""
		}
		if claudeSessionMatchesCWD(ctx, c.path, req.WorktreePath) {
			return c.path, c.id
		}
	}
	return "", ""
}

func claudeSessionMatchesCWD(parent context.Context, path, worktree string) bool {
	matched := false
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	linesRead := 0
	_ = ReadJSONLLines(ctx, path, defaultAgentLineLimit, func(raw []byte) {
		linesRead++
		if linesRead > 40 {
			cancel()
			return
		}
		var hdr struct {
			CWD         string `json:"cwd"`
			IsSidechain bool   `json:"isSidechain"`
		}
		if json.Unmarshal(raw, &hdr) == nil && !hdr.IsSidechain && hdr.CWD != "" {
			if SameWorkspaceDir(hdr.CWD, worktree) {
				matched = true
			}
			cancel()
		}
	})
	return matched
}

func loadClaudeSessionTranscript(ctx context.Context, req Request, deps Deps) (Transcript, error) {
	path, sid := FindClaudeSessionFile(ctx, req)
	if path == "" {
		return Transcript{SessionID: sid}, nil
	}
	return ReadClaudeTranscript(ctx, path, sid, deps)
}

// ReadClaudeTranscript parses a Claude JSONL transcript file.
func ReadClaudeTranscript(ctx context.Context, path, sid string, deps Deps) (Transcript, error) {
	var b TranscriptBuilder
	var title, autoTitle string
	seenAssistantText := make(map[string]map[string]bool)
	err := ReadJSONLLines(ctx, path, defaultAgentLineLimit, func(raw []byte) {
		var row struct {
			CustomTitle string `json:"customTitle"`
			AutoTitle   string `json:"autoTitle"`
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			IsMeta      bool   `json:"isMeta"`
			SessionID   string `json:"sessionId"`
			Message     struct {
				Usage   json.RawMessage `json:"usage"`
				ID      string          `json:"id"`
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(raw, &row) != nil || row.IsSidechain || row.IsMeta {
			return
		}
		title = firstNonEmpty(row.CustomTitle, title)
		autoTitle = firstNonEmpty(row.AutoTitle, autoTitle)
		if sid == "" && row.SessionID != "" {
			sid = row.SessionID
		}
		switch row.Type {
		case "user":
			handleClaudeUserRow(&b, row.Message.Content)
		case "assistant":
			handleClaudeAssistantRow(&b, row.Message.ID, row.Message.Content, seenAssistantText, deps)
			var u claudeUsage
			if json.Unmarshal(row.Message.Usage, &u) == nil {
				b.SetUsage(harness.Usage{InputTokens: u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens, OutputTokens: u.OutputTokens, CachedTokens: u.CacheReadInputTokens})
			}
		}
	})
	if err != nil {
		return Transcript{}, err
	}
	return Transcript{SessionID: sid, Title: firstNonEmpty(title, autoTitle), Turns: b.Build()}, nil
}

func handleClaudeUserRow(b *TranscriptBuilder, content json.RawMessage) {
	if len(content) == 0 {
		return
	}
	var str string
	if json.Unmarshal(content, &str) == nil {
		if text := cleanClaudeUserText(str); text != "" {
			b.AddUser(text)
		}
		return
	}
	var blocks []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		ToolUseID string          `json:"tool_use_id"`
		IsError   bool            `json:"is_error"`
		Content   json.RawMessage `json:"content"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return
	}
	var userParts []string
	for _, blk := range blocks {
		switch blk.Type {
		case "tool_result":
			b.AttachToolResult(blk.ToolUseID, extractRawText(blk.Content), blk.IsError)
		case "text":
			if text := cleanClaudeUserText(blk.Text); text != "" {
				userParts = append(userParts, text)
			}
		}
	}
	if len(userParts) > 0 {
		b.AddUser(strings.Join(userParts, "\n"))
	}
}

func cleanClaudeUserText(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	// Skip Claude Code synthetic system/command wrapper rows that are not user prompts.
	for _, prefix := range []string{
		"<local-command-caveat>",
		"<local-command-stdout>",
		"<system-reminder>",
		"<task-notification>",
		"<command-message>",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return ""
		}
	}
	if strings.HasPrefix(trimmed, "<command-name>") {
		name := extractXMLTagValue(trimmed, "command-name")
		args := extractXMLTagValue(trimmed, "command-args")
		if name != "" {
			if args != "" {
				return name + " " + args
			}
			return name
		}
		return ""
	}
	return trimmed
}

func extractXMLTagValue(s, tag string) string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	start := strings.Index(s, openTag)
	if start < 0 {
		return ""
	}
	start += len(openTag)
	end := strings.Index(s[start:], closeTag)
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(s[start : start+end])
}

func handleClaudeAssistantRow(b *TranscriptBuilder, msgID string, content json.RawMessage, seenText map[string]map[string]bool, deps Deps) {
	var blocks []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Thinking string          `json:"thinking"`
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		Input    json.RawMessage `json:"input"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		b.AppendAssistantText(extractRawText(content), true)
		return
	}
	for _, blk := range blocks {
		switch blk.Type {
		case "thinking":
			b.AppendThinking(blk.Thinking)
		case "text":
			trimmed := strings.TrimSpace(blk.Text)
			if trimmed == "" {
				continue
			}
			// Some Claude JSONL writers emit cumulative snapshots sharing message.id.
			if msgID != "" {
				if seenText[msgID] == nil {
					seenText[msgID] = make(map[string]bool)
				}
				if seenText[msgID][trimmed] {
					continue
				}
				seenText[msgID][trimmed] = true
			}
			b.AppendAssistantText(trimmed, true)
		case "tool_use":
			sem := deps.semanticize(blk.Name, "", "", blk.Input)
			label, _ := deps.formatClaudeTool(blk.Name, blk.Input)
			if label == "" {
				label = sem.Label
			}
			b.AddOrUpdateTool(harness.SessionToolCall{
				ID:      blk.ID,
				Kind:    sem.Kind,
				Action:  sem.Action,
				Target:  sem.Target,
				Summary: sem.Summary,
				Label:   label,
			})
		}
	}
}

func extractRawText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &arr) == nil {
		var parts []string
		for _, item := range arr {
			if strings.TrimSpace(item.Text) != "" {
				parts = append(parts, item.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

