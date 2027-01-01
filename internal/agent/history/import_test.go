package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalSessions(t *testing.T) {
	for _, tc := range []struct {
		provider                   string
		env, path, id, title, data string
	}{
		{ProviderClaude, "CLAUDE_CONFIG_DIR", "projects/mock/mock-id.jsonl", "mock-id", "Mock name", `{"type":"user","sessionId":"mock-id","cwd":"/mock","message":{"content":"hello"}}
invalid line
{"type":"assistant","message":{"content":[{"type":"text","text":"world"}],"usage":{"input_tokens":3,"output_tokens":4}}}
{"type":"custom-title","customTitle":"Mock name"}`},
		{ProviderCodex, "CODEX_HOME", "sessions/2025/01/rollout-mock-id.jsonl", "mock-id", "Named thread", `{"type":"session_meta","payload":{"id":"mock-id","cwd":"/mock"}}
{"type":"event_msg","payload":{"type":"user_message","message":"hello"}}
{"type":"event_msg","payload":{"type":"agent_message","message":"world"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":3,"output_tokens":4}}}}`},
		{ProviderPi, "PI_CODING_AGENT_DIR", "sessions/mock/mock-id.jsonl", "mock-id", "Pi name", `{"type":"session","id":"mock-id","cwd":"/mock"}
{"type":"message","id":"a","message":{"role":"user","content":"hello"}}
{"type":"message","id":"b","parentId":"a","message":{"role":"assistant","content":"world","usage":{"input":3,"output":4}}}
{"type":"session_info","id":"c","parentId":"b","name":"Pi name"}`},
		{ProviderAntigravity, "", "mock-id/.system_generated/logs/transcript.jsonl", "mock-id", "hello", `{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"<USER_REQUEST>\nhello\n</USER_REQUEST>\n<ADDITIONAL_METADATA>mock</ADDITIONAL_METADATA>\n<USER_SETTINGS_CHANGE>sample</USER_SETTINGS_CHANGE>"}
{"type":"PLANNER_RESPONSE","content":"world","input_tokens":3,"cache_read_tokens":2,"output_tokens":4}`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			root := t.TempDir()
			deps := testDeps()
			if tc.env != "" {
				t.Setenv(tc.env, root)
			} else {
				deps = testDeps(root)
			}
			write := func(path, body string) {
				path = filepath.Join(root, path)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(tc.path, tc.data)
			write(filepath.Join(filepath.Dir(tc.path), "junk.jsonl"), "corrupt")
			if tc.provider == ProviderCodex {
				write("session_index.jsonl", `{"id":"mock-id","thread_name":"Named thread"}`)
				write("sessions/child.jsonl", `{"type":"session_meta","payload":{"id":"child","parent_thread_id":"mock-id"}}`)
			}
			if tc.provider == ProviderClaude {
				write("projects/mock/subagents/mock-sub.jsonl", tc.data)
				write("projects/mock/agent-mock.jsonl", `{"type":"user","isSidechain":true,"message":{"content":"skip"}}`)
			}
			list, err := ListLocalSessions(t.Context(), tc.provider, deps)
			if err != nil || len(list) != 1 || list[0].ID != tc.id || list[0].Title != tc.title {
				t.Fatalf("sessions %#v, %v", list, err)
			}
			tr, err := list[0].Load(t.Context())
			if err != nil || len(tr.Turns) != 2 || !tr.Turns[0].IsUser || tr.Turns[0].Text != "hello" || tr.Turns[1].Text != "world" {
				t.Fatalf("transcript %#v, %v", tr, err)
			}
			if tc.provider != ProviderAntigravity && list[0].Dir != "/mock" {
				t.Fatalf("directory %q", list[0].Dir)
			}
			if usage := tr.Turns[1].Usage; usage == nil || usage.TotalTokens != 7 || (tc.provider == ProviderAntigravity && usage.CachedTokens != 2) {
				t.Fatalf("metadata %#v, %#v", list, tr.Turns[1])
			}
			got, err := os.ReadFile(filepath.Join(root, tc.path))
			if err != nil || string(got) != tc.data {
				t.Fatal("source changed")
			}
		})
	}
}

func TestLocalSessionLargeRecords(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	dir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	header := `{"type":"session_meta","payload":{"id":"mock-long","cwd":"/mock","source":"cli","instructions":"` + strings.Repeat("x", 160<<10) + `"}}`
	body := header + "\n" + `{"type":"event_msg","payload":{"type":"user_message","message":"Original prompt"}}`
	if err := os.WriteFile(filepath.Join(dir, "long.jsonl"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	sessions, err := ListLocalSessions(t.Context(), ProviderCodex, testDeps())
	if err != nil || len(sessions) != 1 || sessions[0].Title != "Original prompt" {
		t.Fatalf("large header lost %#v, %v", sessions, err)
	}
}

func TestLocalSessionTitleFromFullTranscript(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	dir := filepath.Join(root, "projects", "mock")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	filler := strings.Repeat(`{"type":"metadata","note":"mock"}`+"\n", 5000)
	data := `{"type":"user","sessionId":"mock","message":{"content":"First prompt"}}` + "\n" + filler + `{"type":"custom-title","customTitle":"Original title"}` + "\n" + filler
	if err := os.WriteFile(filepath.Join(dir, "mock.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	sessions, err := ListLocalSessions(t.Context(), ProviderClaude, testDeps())
	if err != nil || len(sessions) != 1 {
		t.Fatalf("missing session %v", err)
	}
	tr, err := sessions[0].Load(t.Context())
	if err != nil || tr.Title != "Original title" {
		t.Fatalf("title lost %#v, %v", tr, err)
	}
}

func TestLocalSessionPlainTextFallback(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	dir := filepath.Join(root, "projects", "mock")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"assistant","sessionId":"mock","message":{"content":"Sample reply","usage":"unavailable"}}`
	if err := os.WriteFile(filepath.Join(dir, "mock.jsonl"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	sessions, err := ListLocalSessions(t.Context(), ProviderClaude, testDeps())
	if err != nil || len(sessions) != 1 || sessions[0].Title != sessions[0].Updated.Format("2006-01-02") {
		t.Fatalf("no date fallback %#v, %v", sessions, err)
	}
	tr, err := sessions[0].Load(t.Context())
	if err != nil || len(tr.Turns) != 1 || tr.Turns[0].Text != "Sample reply" {
		t.Fatalf("plain reply lost %#v, %v", tr, err)
	}
}
