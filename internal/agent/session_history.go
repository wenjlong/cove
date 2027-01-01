package agent

import (
	"context"
	"encoding/json"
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

func defaultHistoryDeps(origReq ...SessionHistoryRequest) history.Deps {
	var orig *SessionHistoryRequest
	if len(origReq) > 0 {
		r := origReq[0]
		orig = &r
	}
	return history.Deps{
		LoadACP: func(ctx context.Context, req history.Request) (history.Transcript, error) {
			acpReq := SessionHistoryRequest{
				Provider:        Provider(req.Provider),
				WorktreePath:    req.WorktreePath,
				SessionID:       req.SessionID,
				DiscoveredAfter: req.DiscoveredAfter,
			}
			if orig != nil {
				acpReq.CLI = orig.CLI
			} else {
				acpReq.CLI = CLIStatus{Path: req.CLIPath}
			}
			return loadACPSessionTranscript(ctx, acpReq)
		},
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
	return history.LoadSessionTranscript(ctx, req.toHistory(), defaultHistoryDeps(req))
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
