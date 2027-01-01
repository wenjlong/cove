// Package history reads and discovers local CLI coding agent transcripts and
// session lists from disk JSONL files and read-only SQLite snapshots.
package history

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"cove/internal/harness"
)

const (
	ProviderClaude      = "claude"
	ProviderCodex       = "codex"
	ProviderAntigravity = "antigravity"
	ProviderOpenCode    = "opencode"
	ProviderHermes      = "hermes"
	ProviderZCode       = "zcode"
	ProviderPi          = "pi"
)

const defaultAgentLineLimit = 4 * 1024 * 1024

// SemanticTool holds normalized tool invocation metadata supplied by host deps.
type SemanticTool struct {
	Kind    string
	Action  harness.ToolAction
	Target  string
	Summary string
	Label   string
}

// Request identifies the provider session to read or discover.
type Request struct {
	Provider        string
	WorktreePath    string
	SessionID       string
	DiscoveredAfter time.Time
	CLIPath         string
	InWSL           bool
}

// Transcript is a normalized conversation snapshot recovered from a CLI
// agent's native session storage (disk JSONL, SQLite, or ACP session/load replay).
type Transcript struct {
	Title     string
	SessionID string
	Turns     []harness.SessionTurn
}

// Deps supplies host-owned ACP replay, tool semanticization, and Antigravity
// brain root discovery without importing internal/agent.
type Deps struct {
	LoadACP              func(ctx context.Context, req Request) (Transcript, error)
	SemanticizeToolCall  func(name, rawTitle, rawKind string, rawInput json.RawMessage) SemanticTool
	KindForAction        func(action harness.ToolAction, fallback string) string
	UnwrapShellCommand   func(cmd string) string
	FormatClaudeToolCall func(name string, rawInput json.RawMessage) (string, string)
	FormatAgyToolCall    func(name string, rawInput json.RawMessage) (string, string)
	AgyBrainRoots        func() []string
	FindAgyTranscriptDir func(convID string) string
}

func (d Deps) semanticize(name, rawTitle, rawKind string, rawInput json.RawMessage) SemanticTool {
	if d.SemanticizeToolCall != nil {
		return d.SemanticizeToolCall(name, rawTitle, rawKind, rawInput)
	}
	return SemanticTool{
		Kind:   d.kindForAction(harness.ToolActionTool, "tool"),
		Action: harness.ToolActionTool,
		Label:  firstNonEmpty(rawTitle, name),
	}
}

func (d Deps) kindForAction(action harness.ToolAction, fallback string) string {
	if d.KindForAction != nil {
		return d.KindForAction(action, fallback)
	}
	return harness.KindForAction(action, fallback)
}

func (d Deps) unwrapShell(cmd string) string {
	if d.UnwrapShellCommand != nil {
		return d.UnwrapShellCommand(cmd)
	}
	return strings.TrimSpace(cmd)
}

func (d Deps) formatClaudeTool(name string, rawInput json.RawMessage) (string, string) {
	if d.FormatClaudeToolCall != nil {
		return d.FormatClaudeToolCall(name, rawInput)
	}
	return "", ""
}

func (d Deps) formatAgyTool(name string, rawInput json.RawMessage) (string, string) {
	if d.FormatAgyToolCall != nil {
		return d.FormatAgyToolCall(name, rawInput)
	}
	return "", ""
}

func (d Deps) agyBrainRoots() []string {
	if d.AgyBrainRoots != nil {
		return d.AgyBrainRoots()
	}
	return nil
}

func (d Deps) findAgyTranscriptDir(convID string) string {
	if d.FindAgyTranscriptDir != nil {
		return d.FindAgyTranscriptDir(convID)
	}
	return ""
}

func (d Deps) loadACP(ctx context.Context, req Request) (Transcript, error) {
	if d.LoadACP != nil {
		return d.LoadACP(ctx, req)
	}
	return Transcript{SessionID: req.SessionID}, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncateBlock(s string, maxRunes int) string {
	return clipBlock(normalizeBlock(s), maxRunes)
}

func normalizeBlock(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimRight(s, " \t\n")
	return strings.TrimLeft(s, "\n")
}

func clipBlock(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

type claudeUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

type codexUsage struct {
	InputTokens       int `json:"input_tokens"`
	CachedInputTokens int `json:"cached_input_tokens"`
	OutputTokens      int `json:"output_tokens"`
	ThinkingTokens    int `json:"reasoning_output_tokens"`
	TotalTokens       int `json:"total_tokens"`
}

func (u codexUsage) tokenCount() int {
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.InputTokens + u.OutputTokens
}

type agyUsage struct {
	InputTokens     int `json:"input_tokens"`
	OutputTokens    int `json:"output_tokens"`
	ThinkingTokens  int `json:"thinking_tokens"`
	CacheReadTokens int `json:"cache_read_tokens"`
	TotalTokens     int `json:"total_tokens"`
}

// LoadSessionTranscript loads the conversation transcript for req from local
// CLI storage (Claude, Codex, Antigravity, Pi) or via deps.LoadACP replay for
// ACP-backed CLIs.
func LoadSessionTranscript(ctx context.Context, req Request, deps Deps) (Transcript, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Transcript{}, err
	}
	req.SessionID = strings.TrimSpace(req.SessionID)
	switch req.Provider {
	case ProviderClaude:
		return loadClaudeSessionTranscript(ctx, req, deps)
	case ProviderCodex:
		return loadCodexSessionTranscript(ctx, req, deps)
	case ProviderAntigravity:
		tr, err := loadAntigravitySessionTranscript(ctx, req, deps)
		if err == nil && len(tr.Turns) > 0 {
			return tr, nil
		}
		if sid := firstNonEmpty(req.SessionID, tr.SessionID); sid != "" {
			acpReq := req
			acpReq.SessionID = sid
			if acpTr, acpErr := deps.loadACP(ctx, acpReq); acpErr == nil && len(acpTr.Turns) > 0 {
				return acpTr, nil
			}
		}
		return tr, err
	case ProviderPi:
		return loadPiSessionTranscript(ctx, req, deps)
	default:
		if req.SessionID == "" {
			return Transcript{}, nil
		}
		return deps.loadACP(ctx, req)
	}
}

// TranscriptBuilder incrementally assembles normalized session turns.
type TranscriptBuilder struct {
	turns      []harness.SessionTurn
	toolLookup map[string]struct{ turnIdx, toolIdx int }
}

func (b *TranscriptBuilder) AddUser(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	b.turns = append(b.turns, harness.SessionTurn{IsUser: true, Text: text})
}

func (b *TranscriptBuilder) ensureAssistant() *harness.SessionTurn {
	if len(b.turns) == 0 || b.turns[len(b.turns)-1].IsUser {
		b.turns = append(b.turns, harness.SessionTurn{IsUser: false})
	}
	return &b.turns[len(b.turns)-1]
}

func (b *TranscriptBuilder) AppendAssistantText(text string, paragraphBreak bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	t := b.ensureAssistant()
	if t.Text == "" {
		t.Text = trimmed
		return
	}
	if paragraphBreak {
		t.Text = strings.TrimRight(t.Text, "\n") + "\n\n" + trimmed
	} else {
		t.Text += text
	}
}

func (b *TranscriptBuilder) AppendThinking(text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	t := b.ensureAssistant()
	if len(t.Reasoning) > 0 && t.Reasoning[len(t.Reasoning)-1] == trimmed {
		return
	}
	t.Reasoning = append(t.Reasoning, trimmed)
}

func (b *TranscriptBuilder) AddOrUpdateTool(tc harness.SessionToolCall) {
	t := b.ensureAssistant()
	turnIdx := len(b.turns) - 1
	if tc.ID != "" && b.toolLookup != nil {
		if loc, ok := b.toolLookup[tc.ID]; ok && loc.turnIdx == turnIdx && loc.toolIdx < len(t.Tools) {
			cur := &t.Tools[loc.toolIdx]
			if tc.Kind != "" {
				cur.Kind = tc.Kind
			}
			if tc.Action != "" {
				cur.Action = tc.Action
			}
			if tc.Target != "" {
				cur.Target = tc.Target
			}
			if tc.Summary != "" {
				cur.Summary = tc.Summary
			}
			if tc.Label != "" {
				cur.Label = tc.Label
			}
			if tc.Detail != "" {
				cur.Detail = tc.Detail
			}
			if tc.Failed {
				cur.Failed = true
			}
			return
		}
	}
	if tc.Kind == "" {
		tc.Kind = harness.KindForAction(tc.Action, "file")
	}
	t.Tools = append(t.Tools, tc)
	if tc.ID != "" {
		if b.toolLookup == nil {
			b.toolLookup = make(map[string]struct{ turnIdx, toolIdx int })
		}
		b.toolLookup[tc.ID] = struct{ turnIdx, toolIdx int }{turnIdx, len(t.Tools) - 1}
	}
}

func (b *TranscriptBuilder) AttachToolResult(id, detail string, failed bool) {
	if id == "" || b.toolLookup == nil {
		return
	}
	loc, ok := b.toolLookup[id]
	if !ok || loc.turnIdx >= len(b.turns) || loc.toolIdx >= len(b.turns[loc.turnIdx].Tools) {
		return
	}
	tc := &b.turns[loc.turnIdx].Tools[loc.toolIdx]
	if detail = strings.TrimSpace(detail); detail != "" {
		tc.Detail = truncateBlock(detail, 4000)
	}
	if failed {
		tc.Failed = true
	}
}

func (b *TranscriptBuilder) SetUsage(u harness.Usage) {
	if u.TotalTokens == 0 {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}
	if u.TotalTokens > 0 && len(b.turns) > 0 && !b.turns[len(b.turns)-1].IsUser {
		b.turns[len(b.turns)-1].Usage = &u
	}
}

func (b *TranscriptBuilder) Build() []harness.SessionTurn {
	out := make([]harness.SessionTurn, 0, len(b.turns))
	for _, t := range b.turns {
		t.Text = strings.TrimSpace(t.Text)
		if t.IsUser && t.Text == "" {
			continue
		}
		if !t.IsUser && t.Text == "" && len(t.Reasoning) == 0 && len(t.Tools) == 0 {
			continue
		}
		out = append(out, t)
	}
	return out
}

// SameWorkspaceDir reports whether a and b refer to the same directory after
// cleaning and symlink resolution.
func SameWorkspaceDir(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if sameCleanPath(ca, cb) {
		return true
	}
	// Resolve symlinks (e.g. macOS /var -> /private/var) so worktree paths match CLI cwd metadata.
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return sameCleanPath(ca, cb)
}

func sameCleanPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ReadJSONLLines streams trimmed non-empty JSONL lines up to maxLine bytes.
func ReadJSONLLines(ctx context.Context, path string, maxLine int, fn func([]byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, 64*1024)
	var line []byte
	skipping := false
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		part, err := reader.ReadSlice('\n')
		if !skipping {
			if len(line)+len(part) > maxLine {
				skipping = true
			} else {
				line = append(line, part...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if !skipping && len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				fn(trimmed)
			}
		}
		line = line[:0]
		skipping = false
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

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
