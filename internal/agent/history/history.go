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
	"os"
	"path/filepath"
	"runtime"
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
