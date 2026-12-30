package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sqlite3 "github.com/ncruces/go-sqlite3"
)

func TestLoadSessionTranscriptClaude(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)

	worktree := filepath.Join(t.TempDir(), "sample-repo")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(cfgDir, "projects", "-tmp-sample-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionID := "sess-claude-001"
	sessionPath := filepath.Join(projDir, sessionID+".jsonl")
	lines := []string{
		`{"type":"queue-operation","operation":"enqueue","sessionId":"sess-claude-001"}`,
		`{"type":"user","isSidechain":false,"cwd":` + mustJSON(t, worktree) + `,"sessionId":"sess-claude-001","message":{"role":"user","content":"<local-command-caveat>ignored</local-command-caveat>"}}`,
		`{"type":"user","isSidechain":false,"cwd":` + mustJSON(t, worktree) + `,"sessionId":"sess-claude-001","message":{"role":"user","content":[{"type":"text","text":"Fix the parser bug"}]}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"sess-claude-001","message":{"id":"msg_1","role":"assistant","content":[{"type":"thinking","thinking":"Inspecting parser logic."}]}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"sess-claude-001","message":{"id":"msg_1","role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"parser.go"}}]}}`,
		`{"type":"user","isSidechain":false,"sessionId":"sess-claude-001","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package parser","is_error":false}]}}`,
		`{"type":"assistant","isSidechain":true,"sessionId":"sess-claude-001","message":{"id":"msg_side","role":"assistant","content":[{"type":"text","text":"Sidechain text should be ignored"}]}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"sess-claude-001","message":{"id":"msg_2","role":"assistant","content":[{"type":"text","text":"I fixed the parser bug."}]}}`,
		`{"type":"user","isMeta":true,"sessionId":"sess-claude-001","message":{"role":"user","content":"Internal meta prompt"}}`,
		`{"type":"user","isSidechain":false,"cwd":` + mustJSON(t, worktree) + `,"sessionId":"sess-claude-001","message":{"role":"user","content":"Add a regression test"}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"sess-claude-001","message":{"id":"msg_3","role":"assistant","content":[{"type":"text","text":"Added TestParserRegression."}]}}`,
	}
	if err := os.WriteFile(sessionPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
		Provider:     ProviderClaude,
		WorktreePath: worktree,
		SessionID:    sessionID,
	})
	if err != nil {
		t.Fatalf("LoadSessionTranscript: %v", err)
	}
	if tr.SessionID != sessionID {
		t.Fatalf("SessionID = %q, want %q", tr.SessionID, sessionID)
	}
	if len(tr.Turns) != 4 {
		t.Fatalf("turns = %d, want 4: %+v", len(tr.Turns), tr.Turns)
	}
	if !tr.Turns[0].IsUser || tr.Turns[0].Text != "Fix the parser bug" {
		t.Fatalf("turn 0 = %+v", tr.Turns[0])
	}
	if tr.Turns[1].IsUser || tr.Turns[1].Text != "I fixed the parser bug." {
		t.Fatalf("turn 1 = %+v", tr.Turns[1])
	}
	if len(tr.Turns[1].Reasoning) != 1 || tr.Turns[1].Reasoning[0] != "Inspecting parser logic." {
		t.Fatalf("turn 1 thinking = %+v", tr.Turns[1].Reasoning)
	}
	if len(tr.Turns[1].Tools) != 1 || tr.Turns[1].Tools[0].Action != ToolActionRead || tr.Turns[1].Tools[0].Detail != "package parser" {
		t.Fatalf("turn 1 tools = %+v", tr.Turns[1].Tools)
	}
	if !tr.Turns[2].IsUser || tr.Turns[2].Text != "Add a regression test" {
		t.Fatalf("turn 2 = %+v", tr.Turns[2])
	}
	if tr.Turns[3].IsUser || tr.Turns[3].Text != "Added TestParserRegression." {
		t.Fatalf("turn 3 = %+v", tr.Turns[3])
	}

	// Verify fresh-session discovery when SessionID is empty.
	discovered, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
		Provider:        ProviderClaude,
		WorktreePath:    worktree,
		DiscoveredAfter: time.Now().Add(-time.Minute),
	})
	if err != nil {
		t.Fatalf("discover Claude session: %v", err)
	}
	if discovered.SessionID != sessionID || len(discovered.Turns) != 4 {
		t.Fatalf("discovered = %+v", discovered)
	}
}

func TestLoadSessionTranscriptCodexModernAndClassic(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)

	worktree := filepath.Join(t.TempDir(), "codex-worktree")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	sessDir := filepath.Join(codexHome, "sessions", "2026", "12", "14")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("modern item_completed without duplicating response_item", func(t *testing.T) {
		sid := "019a-modern-codex"
		path := filepath.Join(sessDir, "rollout-2026-12-14T10-00-00-"+sid+".jsonl")
		lines := []string{
			`{"type":"session_meta","payload":{"id":"` + sid + `","cwd":` + mustJSON(t, worktree) + `}}`,
			`{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"system rules"}]}}`,
			`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>cwd</environment_context>"}]}}`,
			`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Check the build"}]}}`,
			`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"Check the build"}]}}}`,
			`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Reasoning","id":"r1","summary_text":["Running go test."]}}}`,
			`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"c1","command":["go","test","./..."],"status":"completed","aggregated_output":"ok","exit_code":0}}}`,
			`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Build is green."}]}}`,
			`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"a1","content":[{"type":"text","text":"Build is green."}]}}}`,
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		tr, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
			Provider:     ProviderCodex,
			WorktreePath: worktree,
			SessionID:    sid,
		})
		if err != nil {
			t.Fatalf("LoadSessionTranscript: %v", err)
		}
		if len(tr.Turns) != 2 {
			t.Fatalf("turns = %d, want 2: %+v", len(tr.Turns), tr.Turns)
		}
		if !tr.Turns[0].IsUser || tr.Turns[0].Text != "Check the build" {
			t.Fatalf("turn 0 = %+v", tr.Turns[0])
		}
		if tr.Turns[1].IsUser || tr.Turns[1].Text != "Build is green." {
			t.Fatalf("turn 1 = %+v", tr.Turns[1])
		}
		if len(tr.Turns[1].Reasoning) != 1 || tr.Turns[1].Reasoning[0] != "Running go test." {
			t.Fatalf("thinking = %+v", tr.Turns[1].Reasoning)
		}
		if len(tr.Turns[1].Tools) != 1 || tr.Turns[1].Tools[0].Action != ToolActionCommand || tr.Turns[1].Tools[0].Detail != "ok" {
			t.Fatalf("tools = %+v", tr.Turns[1].Tools)
		}

		// Subagent rollout written later must not steal discovery from the parent session.
		subPath := filepath.Join(sessDir, "rollout-2026-12-14T10-01-00-sub-1.jsonl")
		subLine := `{"type":"session_meta","payload":{"id":"sub-1","parent_thread_id":"` + sid + `","cwd":` + mustJSON(t, worktree) + `}}` + "\n"
		if err := os.WriteFile(subPath, []byte(subLine), 0o644); err != nil {
			t.Fatal(err)
		}
		discovered, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
			Provider:        ProviderCodex,
			WorktreePath:    worktree,
			DiscoveredAfter: time.Now().Add(-time.Minute),
		})
		if err != nil {
			t.Fatalf("discover Codex session: %v", err)
		}
		if discovered.SessionID != sid {
			t.Fatalf("discovered SessionID = %q, want %q", discovered.SessionID, sid)
		}
	})

	t.Run("classic response_item fallback", func(t *testing.T) {
		sid := "019a-classic-codex"
		path := filepath.Join(sessDir, "rollout-2026-12-13T10-00-00-"+sid+".jsonl")
		lines := []string{
			`{"type":"session_meta","payload":{"id":"` + sid + `","cwd":` + mustJSON(t, worktree) + `}}`,
			`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for repo"}]}}`,
			`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Summarize changes"}]}}`,
			`{"type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Checking git diff."}]}}`,
			`{"type":"response_item","payload":{"type":"function_call","call_id":"call_1","name":"shell_command","arguments":"{\"command\":\"git status\"}"}}`,
			`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"clean tree"}}`,
			`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Working tree is clean."}]}}`,
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		tr, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
			Provider:     ProviderCodex,
			WorktreePath: worktree,
			SessionID:    sid,
		})
		if err != nil {
			t.Fatalf("LoadSessionTranscript classic: %v", err)
		}
		if len(tr.Turns) != 2 || tr.Turns[0].Text != "Summarize changes" || tr.Turns[1].Text != "Working tree is clean." {
			t.Fatalf("classic turns = %+v", tr.Turns)
		}
		if len(tr.Turns[1].Tools) != 1 || tr.Turns[1].Tools[0].Detail != "clean tree" {
			t.Fatalf("classic tools = %+v", tr.Turns[1].Tools)
		}
	})
}

func TestLoadSessionTranscriptAntigravity(t *testing.T) {
	brainRoot := t.TempDir()
	prev := agyBrainRootsOverride
	agyBrainRootsOverride = []string{brainRoot}
	t.Cleanup(func() { agyBrainRootsOverride = prev })

	convID := "conv-agy-sync-1"
	logDir := filepath.Join(brainRoot, convID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	compact := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","content":"Inspect README"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","input_tokens":5,"output_tokens":2,"thinking":"short...","truncated_fields":["thinking"],"tool_calls":[{"name":"read_file","args":{"Path":"README.md"}}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","source":"MODEL","input_tokens":8,"output_tokens":3,"cache_read_tokens":4,"content":"trunc...","truncated_fields":["content"]}`,
	}, "\n") + "\n"
	full := strings.Join([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","thinking":"Full reasoning trace from transcript_full."}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","content":"README describes the project structure in detail."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), []byte(compact), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "transcript_full.jsonl"), []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}

	tr, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
		Provider:  ProviderAntigravity,
		SessionID: convID,
	})
	if err != nil {
		t.Fatalf("LoadSessionTranscript agy: %v", err)
	}
	if len(tr.Turns) != 2 {
		t.Fatalf("turns = %d, want 2: %+v", len(tr.Turns), tr.Turns)
	}
	if !tr.Turns[0].IsUser || tr.Turns[0].Text != "Inspect README" {
		t.Fatalf("turn 0 = %+v", tr.Turns[0])
	}
	if tr.Turns[1].Text != "README describes the project structure in detail." {
		t.Fatalf("turn 1 text = %q", tr.Turns[1].Text)
	}
	if u := tr.Turns[1].Usage; u == nil || u.InputTokens != 13 || u.OutputTokens != 5 || u.CachedTokens != 4 || u.TotalTokens != 18 {
		t.Fatalf("turn usage = %+v", u)
	}
	if len(tr.Turns[1].Reasoning) != 1 || tr.Turns[1].Reasoning[0] != "Full reasoning trace from transcript_full." {
		t.Fatalf("turn 1 thinking = %+v", tr.Turns[1].Reasoning)
	}
	if len(tr.Turns[1].Tools) != 1 || tr.Turns[1].Tools[0].Action != ToolActionRead {
		t.Fatalf("turn 1 tools = %+v", tr.Turns[1].Tools)
	}
}

func TestLoadSessionTranscriptAntigravityDiscovery(t *testing.T) {
	baseRoot := t.TempDir()
	brainRoot := filepath.Join(baseRoot, "brain")
	prev := agyBrainRootsOverride
	agyBrainRootsOverride = []string{brainRoot}
	t.Cleanup(func() { agyBrainRootsOverride = prev })

	worktree := filepath.Join(t.TempDir(), "sample-worktree")
	otherWorktree := filepath.Join(t.TempDir(), "other-worktree")
	for _, dir := range []string{worktree, otherWorktree} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	targetID := "conv-agy-discovered-1"
	logDir := filepath.Join(brainRoot, targetID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","content":"Draft migration plan"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","content":"Migration plan ready."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(baseRoot, "conversation_summaries.db")
	conn, err := sqlite3.Open(dbPath)
	if err != nil {
		t.Fatalf("open synthetic sqlite db: %v", err)
	}
	if err := conn.Exec(`
		CREATE TABLE conversation_summaries (
			conversation_id TEXT PRIMARY KEY,
			workspace_uris TEXT NOT NULL,
			last_modified_time TEXT NOT NULL,
			parent_conversation_id TEXT NOT NULL DEFAULT '',
			nesting_depth INTEGER NOT NULL DEFAULT 0
		)
	`); err != nil {
		t.Fatal(err)
	}
	toFileURI := func(p string) string {
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(p)}
		if !strings.HasPrefix(u.Path, "/") {
			u.Path = "/" + u.Path
		}
		return mustJSON(t, []string{u.String()})
	}
	now := time.Now().UTC()
	rows := []struct {
		id     string
		uris   string
		mod    time.Time
		parent string
		depth  int
	}{
		{"conv-too-old", toFileURI(worktree), now.Add(-10 * time.Minute), "", 0},
		{targetID, toFileURI(worktree), now.Add(5 * time.Second), "", 0},
		{"conv-subagent", toFileURI(worktree), now.Add(15 * time.Second), targetID, 1},
		{"conv-other-ws", toFileURI(otherWorktree), now.Add(20 * time.Second), "", 0},
	}
	stmt, _, err := conn.Prepare(`INSERT INTO conversation_summaries (conversation_id, workspace_uris, last_modified_time, parent_conversation_id, nesting_depth) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		stmt.Reset()
		stmt.BindText(1, r.id)
		stmt.BindText(2, r.uris)
		stmt.BindText(3, r.mod.Format("2006-01-02 15:04:05.999999+00:00"))
		stmt.BindText(4, r.parent)
		stmt.BindInt(5, r.depth)
		if err := stmt.Exec(); err != nil {
			t.Fatal(err)
		}
	}
	_ = stmt.Close()
	_ = conn.Close()

	tr, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
		Provider:        ProviderAntigravity,
		WorktreePath:    worktree,
		DiscoveredAfter: now,
	})
	if err != nil {
		t.Fatalf("LoadSessionTranscript agy discovery: %v", err)
	}
	sessions, err := ListLocalSessions(t.Context(), ProviderAntigravity)
	if err != nil || len(sessions) != 1 || sessions[0].ID != targetID || sessions[0].Dir != worktree {
		t.Fatalf("session metadata %#v, %v", sessions, err)
	}
	if tr.SessionID != targetID {
		t.Fatalf("discovered SessionID = %q, want %q", tr.SessionID, targetID)
	}
	if len(tr.Turns) != 2 || tr.Turns[0].Text != "Draft migration plan" || tr.Turns[1].Text != "Migration plan ready." {
		t.Fatalf("discovered turns = %+v", tr.Turns)
	}
}

func TestLoadSessionTranscriptPi(t *testing.T) {
	piDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	worktree := filepath.Join(t.TempDir(), "pi-repo")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	sessDir := filepath.Join(piDir, "sessions", "worktree")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sid := "pi-sess-42"
	path := filepath.Join(sessDir, "2026-12-14T10-00-00_"+sid+".jsonl")
	lines := []string{
		`{"type":"session","id":"` + sid + `","cwd":` + mustJSON(t, worktree) + `}`,
		`{"type":"message","id":"m1","parentId":"","message":{"role":"user","content":[{"type":"text","text":"List files"}]}}`,
		`{"type":"message","id":"m2","parentId":"m1","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Checking directory"},{"type":"toolCall","id":"tc1","name":"bash","arguments":{"command":"ls"}}]}}`,
		`{"type":"message","id":"m3","parentId":"m2","message":{"role":"toolResult","toolCallId":"tc1","content":[{"type":"text","text":"main.go"}],"isError":false}}`,
		`{"type":"message","id":"m4","parentId":"m3","message":{"role":"assistant","content":[{"type":"text","text":"Found main.go."}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
		Provider:     ProviderPi,
		WorktreePath: worktree,
		SessionID:    sid,
	})
	if err != nil {
		t.Fatalf("LoadSessionTranscript pi: %v", err)
	}
	if len(tr.Turns) != 2 || tr.Turns[0].Text != "List files" || tr.Turns[1].Text != "Found main.go." {
		t.Fatalf("pi turns = %+v", tr.Turns)
	}
	if len(tr.Turns[1].Reasoning) != 1 || tr.Turns[1].Reasoning[0] != "Checking directory" {
		t.Fatalf("pi thinking = %+v", tr.Turns[1].Reasoning)
	}
	if len(tr.Turns[1].Tools) != 1 || tr.Turns[1].Tools[0].Detail != "main.go" {
		t.Fatalf("pi tools = %+v", tr.Turns[1].Tools)
	}
}

func TestLoadSessionTranscriptACPReplay(t *testing.T) {
	// Use the current test binary as a synthetic ACP server.
	tr, err := loadACPSessionTranscriptWithCmd(
		context.Background(),
		os.Args[0],
		[]string{"-test.run=TestHelperACPReplayProcess"},
		[]string{"COVE_TEST_ACP_REPLAY=1"},
		ProviderOpenCode,
		t.TempDir(),
		"acp-sess-99",
		nil,
	)
	if err != nil {
		t.Fatalf("loadACPSessionTranscriptWithCmd: %v", err)
	}
	if tr.SessionID != "acp-sess-99" {
		t.Fatalf("SessionID = %q", tr.SessionID)
	}
	if len(tr.Turns) != 4 {
		t.Fatalf("turns = %d, want 4: %+v", len(tr.Turns), tr.Turns)
	}
	if !tr.Turns[0].IsUser || tr.Turns[0].Text != "Explain architecture" {
		t.Fatalf("turn 0 = %+v", tr.Turns[0])
	}
	if tr.Turns[1].IsUser || tr.Turns[1].Text != "It uses pure Go." {
		t.Fatalf("turn 1 = %+v", tr.Turns[1])
	}
	if len(tr.Turns[1].Reasoning) != 1 || tr.Turns[1].Reasoning[0] != "Reading layout." {
		t.Fatalf("turn 1 thinking = %+v", tr.Turns[1].Reasoning)
	}
	if len(tr.Turns[1].Tools) != 1 || tr.Turns[1].Tools[0].Detail != "go.mod contents" {
		t.Fatalf("turn 1 tools = %+v", tr.Turns[1].Tools)
	}
	if !tr.Turns[2].IsUser || tr.Turns[2].Text != "Any CGO?" {
		t.Fatalf("turn 2 = %+v", tr.Turns[2])
	}
	if tr.Turns[3].IsUser || tr.Turns[3].Text != "None." {
		t.Fatalf("turn 3 = %+v", tr.Turns[3])
	}
}

func TestHelperACPReplayProcess(t *testing.T) {
	if os.Getenv("COVE_TEST_ACP_REPLAY") != "1" {
		return
	}
	enc := json.NewEncoder(os.Stdout)
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
			} `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
		case "session/load":
			sid := req.Params.SessionID
			sendUpdate := func(upd map[string]any) {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params":  map[string]any{"sessionId": sid, "update": upd},
				})
			}
			sendUpdate(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "Explain "}})
			sendUpdate(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "architecture"}})
			sendUpdate(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Reading layout."}})
			sendUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc-1", "title": "Read go.mod", "kind": "read", "rawInput": map[string]any{"path": "go.mod"}})
			sendUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc-1", "status": "completed", "rawOutput": "go.mod contents"})
			sendUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "It uses pure Go."}})
			sendUpdate(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "Any CGO?"}})
			sendUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "None."}})
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": sid}})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestLoadCodexClassicRolloutDeduplicatesEventMsgAndResponseItem(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	sessDir := filepath.Join(codexHome, "sessions", "2026", "04", "01")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sid := "019d8000-0000-7000-8000-000000000002"
	path := filepath.Join(sessDir, "rollout-2026-04-01T10-00-00-"+sid+".jsonl")
	lines := []string{
		mustJSON(t, map[string]any{"type": "session_meta", "payload": map[string]any{"id": sid, "cwd": "/tmp/ws"}}),
		// Classic Codex writes both event_msg and response_item for the same turn.
		mustJSON(t, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "user_message", "message": "Check tests"}}),
		mustJSON(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "Check tests"}}}}),
		mustJSON(t, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "agent_message", "message": "All green."}}),
		mustJSON(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "All green."}}}}),
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tr, err := LoadSessionTranscript(context.Background(), SessionHistoryRequest{
		Provider:  ProviderCodex,
		SessionID: sid,
	})
	if err != nil {
		t.Fatalf("LoadSessionTranscript: %v", err)
	}
	if len(tr.Turns) != 2 {
		t.Fatalf("expected 2 deduplicated turns, got %d: %+v", len(tr.Turns), tr.Turns)
	}
	if !tr.Turns[0].IsUser || tr.Turns[0].Text != "Check tests" {
		t.Fatalf("unexpected user turn: %+v", tr.Turns[0])
	}
	if tr.Turns[1].IsUser || tr.Turns[1].Text != "All green." {
		t.Fatalf("unexpected assistant turn: %+v", tr.Turns[1])
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestZCodeLocalSessions(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZCODE_HOME", root)
	t.Setenv("ZCODE_DATA_BASE_DIR", "")
	dir := filepath.Join(root, "cli", "db")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite3.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE session(id TEXT, title TEXT,directory TEXT,time_updated INTEGER,parent_id TEXT,time_deleted INTEGER,time_archived INTEGER);
		CREATE TABLE message(id TEXT, session_id TEXT,sequence INTEGER,data TEXT);
		CREATE TABLE part(message_id TEXT,session_id TEXT,sequence INTEGER,data TEXT);
		INSERT INTO session VALUES
			('root','Sample','/sample',1234567890000,NULL,NULL,NULL),
			('child','Child','',1,'root',NULL,NULL),
			('deleted','Gone','',1,NULL,2,NULL),
			('empty','','',2,NULL,NULL,NULL),
			('second','','/other',10,NULL,NULL,NULL);
		INSERT INTO message VALUES
			('u','root',1,'{"role":"user"}'),
			('a','root',3,'{"role":"assistant","tokens":{"input":7,"output":3,"total":10,"cache":{"read":2}}}'),
			('hidden','root',2,'{"role":"user","synthetic":true,"visibility":"model-only"}'),
			('sub','child',1,'{"role":"user"}'),
			('u2','second',0,'{"role":"user"}'),
			('gone','deleted',1,'{"role":"user"}');
		INSERT INTO part VALUES
			('a','root',2,'{"type":"text","text":"Answer"}'),
			('u','root',0,'{"type":"text","text":"Question"}'),
			('u','root',1,'{"type":"text","text":"context","synthetic":true}'),
			('a','root',0,'{"type":"reasoning","text":"Example step"}'),
			('a','root',1,'{"type":"tool","callID":"mock-tool","tool":"read","state":{"status":"completed","input":{"path":"sample.txt"}}}'),
			('hidden','root',0,'{"type":"text","text":"private context"}'),
			('sub','child',0,'{"type":"text","text":"child"}'),
			('u2','second',0,'{"type":"text","text":"Other question"}'),
			('gone','deleted',0,'{"type":"text","text":"deleted"}');
	`); err != nil {
		t.Fatal(err)
	}
	list, err := ListLocalSessions(t.Context(), ProviderZCode)
	if err != nil || len(list) != 2 || list[0].Title != "Sample" || list[0].ID != "root" || list[0].Dir != "/sample" || list[0].Updated.UnixMilli() != 1234567890000 {
		t.Fatalf("sessions %+v err=%v", list, err)
	}
	tr, err := list[0].Load(t.Context())
	if err != nil || len(tr.Turns) != 2 || tr.Turns[0].Text != "Question" || !tr.Turns[0].IsUser || tr.Title != "Sample" {
		t.Fatalf("transcript %+v err=%v", tr, err)
	}
	a := tr.Turns[1]
	if a.Text != "Answer" || len(a.Reasoning) != 1 || len(a.Tools) != 1 || a.Tools[0].ID != "mock-tool" || a.Usage == nil || a.Usage.TotalTokens != 10 || a.Usage.CachedTokens != 2 {
		t.Fatalf("reply %+v", a)
	}
	loaded := LoadLocalSessions(t.Context(), list)
	if len(loaded) != 2 || loaded[0].Transcript.SessionID != "root" || loaded[1].Transcript.SessionID != "second" || loaded[1].Transcript.Title != "Other question" {
		t.Fatalf("batch loaded %+v", loaded)
	}
}

func TestLocalDatabaseImports(t *testing.T) {
	for _, p := range []Provider{ProviderOpenCode, ProviderHermes} {
		t.Run(string(p), func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HERMES_HOME", root)
			t.Setenv("OPENCODE_DB", filepath.Join(root, "opencode.db"))
			path := os.Getenv("OPENCODE_DB")
			schema := `
			CREATE TABLE session(id TEXT,title TEXT,directory TEXT,time_updated INTEGER,parent_id TEXT,time_archived INTEGER);
			CREATE TABLE message(id TEXT,session_id TEXT,time_created INTEGER,data TEXT);
			CREATE TABLE part(id TEXT,message_id TEXT,session_id TEXT,time_created INTEGER,data TEXT);
			INSERT INTO session VALUES ('primary','Example','/mock',1700000000000,NULL,NULL);
			INSERT INTO message VALUES ('u','primary',1,'{"role":"user"}'),
				('a','primary',2,'{"role":"assistant","tokens":{"input":3,"output":2,"cache":{"read":4}}}');
			INSERT INTO part VALUES
				('t2','a','primary',2,'{"type":"text","text":"Answer"}'),
				('t1','u','primary',1,'{"type":"text","text":"Prompt"}');
		`
			if p == ProviderHermes {
				path = filepath.Join(root, "state.db")
				schema = `
				CREATE TABLE sessions(id TEXT,title TEXT,cwd TEXT,started_at REAL,parent_session_id TEXT,source TEXT,hidden INTEGER,archived INTEGER,created_source TEXT);
				CREATE TABLE messages(id INTEGER,session_id TEXT,role TEXT,content TEXT,timestamp REAL,active INTEGER,reasoning TEXT,tool_calls TEXT,tool_call_id TEXT);
				INSERT INTO sessions VALUES
					('primary','Example','/mock',1700000000,NULL,'local',0,0,'tui'),
					('hidden','Private','',1,NULL,'cli',1,0,NULL),
					('other','Other','',1,NULL,'local',0,0,'telegram');
				INSERT INTO messages VALUES
					(0,'primary','system','ignore',1,1,NULL,NULL,NULL),
					(1,'primary','user','Prompt',2,1,NULL,NULL,NULL),
					(2,'primary','assistant','Old',3,0,NULL,NULL,NULL),
					(3,'primary','assistant','Answer',4,1,'sample',NULL,NULL),
					(4,'hidden','user','skip',5,1,NULL,NULL,NULL),
					(5,'other','user','skip',6,1,NULL,NULL,NULL);
			`
			}
			db, err := sqlite3.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.Exec("PRAGMA journal_mode=WAL;" + schema); err != nil {
				t.Fatal(err)
			}
			sessions, err := ListLocalSessions(t.Context(), p)
			if err != nil || len(sessions) != 1 || sessions[0].ID != "primary" || sessions[0].Dir != "/mock" || sessions[0].Title != "Example" || sessions[0].Updated.Unix() != 1700000000 {
				t.Fatalf("sessions=%+v, err=%v", sessions, err)
			}
			loaded := LoadLocalSessions(t.Context(), sessions)
			if len(loaded) != 1 {
				t.Fatalf("loaded %+v", loaded)
			}
			turns := loaded[0].Transcript.Turns
			if len(turns) != 2 || !turns[0].IsUser || turns[0].Text != "Prompt" || turns[1].Text != "Answer" {
				t.Fatalf("turns %+v", turns)
			}
			if p == ProviderOpenCode && (turns[1].Usage == nil || turns[1].Usage.TotalTokens != 9) {
				t.Fatalf("usage %+v", turns[1].Usage)
			}
		})
	}
}

func TestOpenCodeV2LocalSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	t.Setenv("OPENCODE_DB", path)
	db, err := sqlite3.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Exec(`
		CREATE TABLE session_v2(id TEXT,title TEXT,directory TEXT,time_updated INTEGER,parent_id TEXT,time_archived INTEGER);
		CREATE TABLE session_message(id TEXT,session_id TEXT,seq INTEGER,type TEXT,data TEXT);
		CREATE TABLE session_part(message_id TEXT,session_id TEXT,ordinal INTEGER,type TEXT,data TEXT);
		INSERT INTO session_v2 VALUES ('local','','/mock',1700000000000,NULL,NULL);
		INSERT INTO session_message VALUES ('m0','local',0,'user','{"text":"Prompt"}'),
			('m1','local',1,'assistant','{"tokens":{"input":3,"output":4}}'),
			('m2','local',2,'idle','{}');
		INSERT INTO session_part VALUES ('m1','local',0,'text','{"type":"text","text":"Response"}');
	`); err != nil {
		t.Fatal(err)
	}
	list, err := ListLocalSessions(t.Context(), ProviderOpenCode)
	if err != nil || len(list) != 1 {
		t.Fatalf("list %+v err %v", list, err)
	}
	tr, err := list[0].Load(t.Context())
	if err != nil || tr.Title != "Prompt" || len(tr.Turns) != 2 || tr.Turns[1].Text != "Response" || tr.Turns[1].Usage == nil || tr.Turns[1].Usage.TotalTokens != 7 {
		t.Fatalf("tr %+v err %v", tr, err)
	}
}
