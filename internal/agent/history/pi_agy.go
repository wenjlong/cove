package history

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"cove/internal/harness"
)

// ---------------------------------------------------------------------------
// Antigravity (~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/)
// ---------------------------------------------------------------------------

type agyFullTranscriptRow struct {
	agyUsage
	StepIndex       int      `json:"step_index"`
	Type            string   `json:"type"`
	Source          string   `json:"source"`
	Content         string   `json:"content"`
	Thinking        string   `json:"thinking"`
	TruncatedFields []string `json:"truncated_fields"`
	ToolCalls       []struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"tool_calls"`
}

func cleanAgyUserText(text string) string {
	// CLI logs append workspace and settings metadata outside the user's request.
	body, wrapped := strings.CutPrefix(strings.TrimSpace(text), "<USER_REQUEST>")
	if !wrapped {
		return text
	}
	const end = "</USER_REQUEST>"
	i := strings.LastIndex(body, end)
	if i < 0 {
		return text
	}
	tail := strings.TrimSpace(body[i+len(end):])
	if tail != "" && !strings.HasPrefix(tail, "<ADDITIONAL_METADATA>") && !strings.HasPrefix(tail, "<USER_SETTINGS_CHANGE>") {
		return text
	}
	return strings.TrimSpace(body[:i])
}

func loadAntigravitySessionTranscript(ctx context.Context, req Request, deps Deps) (Transcript, error) {
	sid := req.SessionID
	if sid == "" && !req.DiscoveredAfter.IsZero() && strings.TrimSpace(req.WorktreePath) != "" {
		sid = discoverAntigravitySession(ctx, req.WorktreePath, req.DiscoveredAfter, deps)
	}
	if sid == "" {
		return Transcript{}, nil
	}
	logDir := deps.findAgyTranscriptDir(sid)
	if logDir == "" {
		return Transcript{SessionID: sid}, nil
	}
	return readAntigravityTranscript(ctx, logDir, sid, deps)
}

func readAntigravityTranscript(ctx context.Context, logDir, sid string, deps Deps) (Transcript, error) {
	compactPath := filepath.Join(logDir, "transcript.jsonl")
	fullPath := filepath.Join(logDir, "transcript_full.jsonl")

	// Parse compact transcript first and only scan transcript_full.jsonl for
	// step indices whose conversation content or thinking was actually truncated.
	var compactRows []agyFullTranscriptRow
	needFullSteps := make(map[int]bool)
	err := ReadJSONLLines(ctx, compactPath, defaultAgentLineLimit, func(raw []byte) {
		var row agyFullTranscriptRow
		if json.Unmarshal(raw, &row) != nil {
			return
		}
		if row.Type != "USER_INPUT" && row.Type != "PLANNER_RESPONSE" {
			return
		}
		if slices.Contains(row.TruncatedFields, "content") || slices.Contains(row.TruncatedFields, "thinking") {
			needFullSteps[row.StepIndex] = true
		}
		compactRows = append(compactRows, row)
	})
	if err != nil {
		return Transcript{}, err
	}

	var fullByStep map[int]agyFullTranscriptRow
	if len(needFullSteps) > 0 {
		fullByStep = make(map[int]agyFullTranscriptRow, len(needFullSteps))
		_ = ReadJSONLLines(ctx, fullPath, 16*1024*1024, func(raw []byte) {
			var row agyFullTranscriptRow
			if json.Unmarshal(raw, &row) == nil && needFullSteps[row.StepIndex] {
				fullByStep[row.StepIndex] = row
			}
		})
	}

	var b TranscriptBuilder
	var usage harness.Usage
	for _, row := range compactRows {
		if full, ok := fullByStep[row.StepIndex]; ok {
			if slices.Contains(row.TruncatedFields, "content") && strings.TrimSpace(full.Content) != "" {
				row.Content = full.Content
			}
			if slices.Contains(row.TruncatedFields, "thinking") && strings.TrimSpace(full.Thinking) != "" {
				row.Thinking = full.Thinking
			}
		}
		switch row.Type {
		case "USER_INPUT":
			if row.Source == "" || row.Source == "USER_EXPLICIT" {
				b.AddUser(cleanAgyUserText(row.Content))
				usage = harness.Usage{}
			}
		case "PLANNER_RESPONSE":
			b.AppendThinking(row.Thinking)
			for _, tc := range row.ToolCalls {
				sem := deps.semanticize(tc.Name, "", "", tc.Args)
				label, _ := deps.formatAgyTool(tc.Name, tc.Args)
				if label == "" {
					label = sem.Label
				}
				b.AddOrUpdateTool(harness.SessionToolCall{
					Kind:    sem.Kind,
					Action:  sem.Action,
					Target:  sem.Target,
					Summary: sem.Summary,
					Label:   label,
				})
			}
			b.AppendAssistantText(row.Content, true)
			// Each planner step reports its own usage, including steps that only call tools.
			usage.InputTokens += row.InputTokens
			usage.OutputTokens += row.OutputTokens
			usage.CachedTokens += row.CacheReadTokens
			usage.ThinkingTokens += row.ThinkingTokens
			b.SetUsage(usage)
		}
	}
	return Transcript{SessionID: sid, Turns: b.Build()}, nil
}

// ---------------------------------------------------------------------------
// Pi (~/.pi/agent/sessions/*/*.jsonl)
// ---------------------------------------------------------------------------

func piSessionsRoot() string {
	if d := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); d != "" {
		return filepath.Join(d, "sessions")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".pi", "agent", "sessions")
}

func findPiSessionFile(ctx context.Context, req Request) (string, string) {
	if ctx.Err() != nil {
		return "", req.SessionID
	}
	if req.SessionID != "" {
		if st, err := os.Stat(req.SessionID); err == nil && !st.IsDir() {
			return req.SessionID, req.SessionID
		}
	}
	root := piSessionsRoot()
	if root == "" {
		return "", req.SessionID
	}
	type fileEntry struct {
		path    string
		modTime time.Time
	}
	var files []fileEntry
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if req.SessionID != "" {
			if !strings.Contains(d.Name(), req.SessionID) {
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
		sid, cwd := readPiSessionHeader(ctx, f.path)
		if sid != "" && SameWorkspaceDir(cwd, req.WorktreePath) {
			return f.path, sid
		}
	}
	return "", ""
}

func readPiSessionHeader(parent context.Context, path string) (sessionID, cwd string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	_ = ReadJSONLLines(ctx, path, defaultAgentLineLimit, func(raw []byte) {
		var hdr struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			CWD  string `json:"cwd"`
		}
		if json.Unmarshal(raw, &hdr) == nil && hdr.Type == "session" {
			sessionID = hdr.ID
			cwd = hdr.CWD
		}
		cancel()
	})
	return sessionID, cwd
}

type piSessionRow struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	ID       string `json:"id"`
	ParentID string `json:"parentId"`
	Message  struct {
		Role       string          `json:"role"`
		ToolCallID string          `json:"toolCallId"`
		Usage      json.RawMessage `json:"usage"`
		IsError    bool            `json:"isError"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

func loadPiSessionTranscript(ctx context.Context, req Request, deps Deps) (Transcript, error) {
	path, sid := findPiSessionFile(ctx, req)
	if path == "" {
		return Transcript{SessionID: sid}, nil
	}
	return readPiTranscript(ctx, path, sid, deps)
}

func readPiTranscript(ctx context.Context, path, sid string, deps Deps) (Transcript, error) {
	byID := make(map[string]piSessionRow)
	var ordered []piSessionRow
	var lastID, title string

	err := ReadJSONLLines(ctx, path, 24*1024*1024, func(raw []byte) {
		var row piSessionRow
		if json.Unmarshal(raw, &row) != nil {
			return
		}
		if row.Type == "session_info" {
			title = firstNonEmpty(row.Name, title)
		}
		if row.Type == "session" && sid == "" && row.ID != "" {
			sid = row.ID
			return
		}
		if row.ID != "" {
			byID[row.ID] = row
			lastID = row.ID
		}
		if row.Type == "message" {
			ordered = append(ordered, row)
		}
	})
	if err != nil {
		return Transcript{}, err
	}

	// Follow the active branch via parentId when Pi recorded tree links.
	var active []piSessionRow
	if lastID != "" && len(byID) > 0 {
		seen := make(map[string]bool, len(byID))
		for cur := lastID; cur != "" && !seen[cur]; {
			seen[cur] = true
			row, ok := byID[cur]
			if !ok {
				break
			}
			if row.Type == "message" {
				active = append(active, row)
			}
			cur = row.ParentID
		}
		slices.Reverse(active)
	}
	if len(active) == 0 {
		active = ordered
	}

	var b TranscriptBuilder
	for _, row := range active {
		switch row.Message.Role {
		case "user":
			b.AddUser(extractRawText(row.Message.Content))
		case "toolResult":
			b.AttachToolResult(row.Message.ToolCallID, extractRawText(row.Message.Content), row.Message.IsError)
		case "assistant":
			var blocks []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				Thinking  string          `json:"thinking"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(row.Message.Content, &blocks) != nil {
				if txt := extractRawText(row.Message.Content); txt != "" {
					b.AppendAssistantText(txt, true)
				}
				blocks = nil
			}
			for _, blk := range blocks {
				switch blk.Type {
				case "thinking":
					b.AppendThinking(blk.Thinking)
				case "text":
					b.AppendAssistantText(blk.Text, true)
				case "toolCall":
					sem := deps.semanticize(blk.Name, "", "", blk.Arguments)
					b.AddOrUpdateTool(harness.SessionToolCall{
						ID:      blk.ID,
						Kind:    sem.Kind,
						Action:  sem.Action,
						Target:  sem.Target,
						Summary: sem.Summary,
						Label:   sem.Label,
					})
				}
			}
			var u struct{ Input, Output, CacheRead, CacheWrite, TotalTokens int }
			if json.Unmarshal(row.Message.Usage, &u) == nil {
				b.SetUsage(harness.Usage{InputTokens: u.Input + u.CacheRead + u.CacheWrite, OutputTokens: u.Output, CachedTokens: u.CacheRead, TotalTokens: u.TotalTokens})
			}
		}
	}
	return Transcript{SessionID: sid, Title: title, Turns: b.Build()}, nil
}
