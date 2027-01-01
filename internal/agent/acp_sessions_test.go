package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func startACPSessionFixture(t *testing.T, provider Provider, scenario string) string {
	t.Helper()
	binDir, worktree := t.TempDir(), t.TempDir()
	bin := BinaryName(provider)
	installFixtureACPBinary(t, binDir, bin)
	t.Setenv("PATH", binDir)
	t.Setenv("COVE_TEST_ACP_BINARY", bin)
	t.Setenv("COVE_TEST_ACP_WORKTREE", worktree)
	t.Setenv("COVE_TEST_ACP_SCENARIO", "session_features_"+scenario)
	return worktree
}

func runACPSessionFixture() {
	scenario := os.Getenv("COVE_TEST_ACP_SCENARIO")
	sid := "mock-acp-session"
	enc := json.NewEncoder(os.Stdout)
	reply := func(id json.RawMessage, result any) {
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	update := func(sessionID string, payload map[string]any) {
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sessionID, "update": payload}})
	}
	text := func(sessionID, kind, value string) {
		update(sessionID, map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": value}})
	}
	sc := bufio.NewScanner(os.Stdin)
	var promptID json.RawMessage
	cursor := scenario == "session_features_cursor"
	commands := scenario == "session_features_commands"
	kiro := scenario == "session_features_kiro"
	cline := scenario == "session_features_cline"
	var effort string
	isConfig := scenario == "session_features_config"
	mode, model, window := "default", "mock/short", ""
	configOptions := func() []map[string]any {
		opts := []map[string]any{
			{"id": "mode", "category": "mode", "currentValue": mode},
			{"id": "model", "category": "model", "currentValue": model},
		}
		if model == "mock/long" {
			opts = append(opts, map[string]any{
				"id": "context_window", "type": "select", "currentValue": window,
				"options": []map[string]string{{"value": "200000", "name": "200K"}, {"value": "1000000", "name": "1M"}},
			})
		}
		return opts
	}
	for sc.Scan() {
		var req acpMessage
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			return
		}
		switch req.Method {
		case "initialize":
			if cursor && !strings.Contains(string(req.Params), `"parameterizedModelPicker":true`) {
				return
			}
			reply(req.ID, map[string]any{
				"protocolVersion": 1,
				"_meta":           map[string]any{"steering": map[string]bool{"supported": scenario != "session_features_no_steering"}},
			})
		case "cursor/list_available_models":
			reply(req.ID, json.RawMessage(`{"models":[{"value":"mock-model","name":"Mock Model","configOptions":[{"id":"effort","category":"thought_level","currentValue":"low","options":[{"value":"low"},{"value":"high"}]}]},{"value":"mock-basic","name":"Basic"}]}`))
		case "session/resume":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "Unsupported"}})
		case "session/new", "session/load":
			if kiro && strings.Contains(string(req.Params), "mock-replacement") {
				sid = "mock-replacement"
				// The replacement session has no commands and sends no notification.
			} else if kiro {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "_kiro.dev/commands/available", "params": map[string]any{"sessionId": sid, "commands": []any{
					map[string]any{"name": "/effort", "meta": map[string]any{"hint": "level"}},
					map[string]any{"name": "/quit", "meta": map[string]any{"local": true}},
				}}})
			}
			if cline {
				update(sid, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]string{{"name": "mock-remote"}}})
				if os.Getenv("CLINE_SESSION_BACKEND_MODE") != "local" {
					return
				}
				reply(req.ID, json.RawMessage(`{"sessionId":"mock-acp-session","modes":{"currentModeId":"act","availableModes":[{"id":"act","name":"Act"},{"id":"plan","name":"Plan"}]}}`))
				continue
			}
			if cursor || commands {
				if req.Method == "session/load" {
					text(sid, "agent_message_chunk", "mock replay")
				}
				update(sid, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{map[string]any{"name": "Mock:Check", "input": map[string]string{"hint": "target"}}}})
			}
			reply(req.ID, map[string]any{"sessionId": sid, "configOptions": configOptions(), "models": map[string]any{"availableModels": []map[string]string{{"modelId": "mock/short", "name": "Short"}}}})
		case "session/set_mode":
			var params struct{ ModeID string }
			_ = json.Unmarshal(req.Params, &params)
			mode = params.ModeID
			reply(req.ID, map[string]any{})
		case "_kiro.dev/commands/execute":
			var params struct {
				SessionID string
				Command   struct {
					Command string
					Args    struct{ Value string }
				}
			}
			if !kiro || json.Unmarshal(req.Params, &params) != nil || params.SessionID != sid {
				return
			}
			reply(req.ID, map[string]string{"message": params.Command.Command + "=" + params.Command.Args.Value})
		case "session/set_config_option":
			var params struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(req.Params, &params)
			switch params.ConfigID {
			case "mode":
				mode = params.Value
			case "model":
				model = params.Value
				window = ""
				if model == "mock/long" {
					window = "200000"
				}
			case "effort":
				effort = params.Value
			case "context_window":
				if model != "mock/long" {
					return
				}
				window = params.Value
			}
			options := configOptions()
			if cursor && model == "mock-model" {
				options = append(options, map[string]any{"id": "effort", "category": "thought_level"})
			}
			reply(req.ID, map[string]any{"configOptions": options})
		case "session/prompt":
			promptID = req.ID
			if cursor || commands || kiro || cline {
				var params struct{ Prompt []struct{ Text string } }
				if json.Unmarshal(req.Params, &params) != nil || len(params.Prompt) != 1 {
					return
				}
				update("mock-other", map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{map[string]string{"name": "unrelated"}}})
				text(sid, "agent_message_chunk", mode+" "+model+" "+effort+" "+params.Prompt[0].Text)
				reply(promptID, map[string]string{"stopReason": "end_turn"})
				continue
			}
			if isConfig {
				text(sid, "agent_message_chunk", "budget="+window)
				update(sid, map[string]any{"sessionUpdate": "config_option_update", "configOptions": configOptions()})
				update("mock-other-session", map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "other"})
				update(sid, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "default"})
				reply(promptID, map[string]string{"stopReason": "end_turn"})
				continue
			}
			text(sid, "agent_message_chunk", "mock turn ready")
			if scenario == "session_features_no_steering" {
				reply(promptID, map[string]string{"stopReason": "end_turn"})
			}
		case "_session/steering":
			var params struct {
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Text string `json:"text"`
				}
			}
			_ = json.Unmarshal(req.Params, &params)
			if params.SessionID != sid || len(params.Prompt) != 1 || params.Prompt[0].Text != "Change mock target" || promptID == nil {
				reply(req.ID, map[string]string{"outcome": "failed"})
				continue
			}
			outcome := "injected"
			if scenario == "session_features_refused_steering" {
				outcome = "promptRequired"
			}
			reply(req.ID, map[string]string{"outcome": outcome})
			text(sid, "agent_message_chunk", "mock original turn continued")
			reply(promptID, map[string]string{"stopReason": "end_turn"})
		default:
			return
		}
	}
}

func TestACPCLISessionConfig(t *testing.T) {
	for _, tc := range []struct {
		provider               Provider
		model, requested, want string
	}{
		{ProviderOhMyPi, "", "", ""},
		{ProviderCodeBuddy, "mock/long", "1000000", "1000000"},
		{ProviderCodeBuddy, "mock/short", "1000000", ""},
	} {
		t.Run(string(tc.provider)+"/"+tc.model, func(t *testing.T) {
			cwd := startACPSessionFixture(t, tc.provider, "config")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			runner := NewExecRunner()
			defer runner.Close()
			events := make(chan Event, 24)
			h, err := runner.Start(ctx, RunRequest{
				Provider: tc.provider, WorktreePath: cwd, ThreadID: "mock-config-thread",
				Mode: ModePlan, Prompt: "Review mock project", Model: tc.model, ContextWindow: tc.requested,
			}, func(e Event) { events <- e })
			if err != nil {
				t.Fatal(err)
			}
			defer h.Cancel()
			select {
			case <-h.Done():
			case <-ctx.Done():
				t.Fatal("fixture prompt did not finish")
			}
			close(events)
			var text string
			var sawPlan bool
			var lastMode PermissionMode
			var window *ContextWindowConfig
			for e := range events {
				switch e.Kind {
				case EventText:
					text += e.Text
				case EventSessionConfig:
					if e.SessionConfig.Mode != "" {
						lastMode = e.SessionConfig.Mode
						sawPlan = sawPlan || lastMode == ModePlan
						if lastMode == "other" {
							t.Fatal("reported settings for another session")
						}
					}
					if e.SessionConfig.ContextWindow != nil {
						window = e.SessionConfig.ContextWindow
					}
				case EventError:
					t.Fatal(e.Err)
				}
			}
			if !sawPlan || lastMode != "default" || text != "budget="+tc.want {
				t.Fatalf("saw plan=%t, last mode=%q, response=%q, want budget %q", sawPlan, lastMode, text, tc.want)
			}
			if tc.want != "" && (window == nil || window.Current != tc.want || len(window.Choices) != 2) {
				t.Fatalf("missing context options: %+v", window)
			}
		})
	}
}

func TestOhMyPiNativeSteering(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		threadID string
		canSteer bool
		injected bool
	}{
		{"steering", "mock-thread", true, true},
		{"steering", "", true, true},
		{"refused_steering", "mock-thread", true, false},
		{"no_steering", "mock-thread", false, false},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			worktree := startACPSessionFixture(t, ProviderOhMyPi, tc.scenario)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			runner := NewExecRunner()
			defer runner.Close()
			events := make(chan Event, 24)
			h, err := runner.Start(ctx, RunRequest{
				Provider: ProviderOhMyPi, WorktreePath: worktree, ThreadID: tc.threadID, Prompt: "Inspect mock project",
			}, func(e Event) { events <- e })
			if err != nil {
				t.Fatal(err)
			}
			defer h.Cancel()

			for {
				select {
				case <-ctx.Done():
					t.Fatal("fixture prompt did not start")
				case e := <-events:
					if e.Kind == EventError {
						t.Fatal(e.Err)
					}
					if e.Kind != EventText || e.Text != "mock turn ready" {
						continue
					}
					if h.CanSteer() != tc.canSteer {
						t.Fatalf("CanSteer() = %v, want %v", h.CanSteer(), tc.canSteer)
					}
					if h.Steer("Change mock target", nil) != tc.injected {
						t.Fatalf("Steer did not match expected admission %t", tc.injected)
					}
					awaitFixtureSteeredTurn(t, ctx, h, events, tc.canSteer)
					return
				}
			}
		})
	}
}

func awaitFixtureSteeredTurn(t *testing.T, ctx context.Context, h *RunHandle, events chan Event, wantContinued bool) {
	t.Helper()
	select {
	case <-h.Done():
	case <-ctx.Done():
		t.Fatal("fixture prompt did not finish")
	}
	close(events)
	var continued bool
	for e := range events {
		if e.Kind == EventError || (e.Kind == EventDone && e.Outcome != "") {
			t.Fatalf("original turn failed: %+v", e)
		}
		continued = continued || (e.Kind == EventText && strings.Contains(e.Text, "mock original turn continued"))
	}
	if continued != wantContinued || h.CanSteer() {
		t.Fatalf("original turn continued = %v, want %v; active after turn = %v", continued, wantContinued, h.CanSteer())
	}
}

type acpPromptWriter func([]byte) (int, error)

func (w acpPromptWriter) Write(data []byte) (int, error) { return w(data) }
func (acpPromptWriter) Close() error                     { return nil }

func TestACPPromptPublishesSteeringBeforeAgentCanRespond(t *testing.T) {
	worker := &acpPersistentWorker{pendingRPC: make(map[int64]chan acpMessage)}
	steeringReady := false
	worker.stdin = acpPromptWriter(func(data []byte) (int, error) {
		var req acpMessage
		if err := json.Unmarshal(data, &req); err != nil {
			t.Fatal(err)
		}
		id, ok := parseRPCNumericID(req.ID)
		if !ok || req.Method != "session/prompt" {
			t.Fatalf("unexpected prompt request: %s", data)
		}
		// A fast provider can read the request and emit an update while
		// Write is still returning to the caller.
		if !steeringReady {
			t.Error("provider received the prompt before steering was enabled")
		}
		worker.pendingRPC[id] <- acpMessage{ID: req.ID}
		return len(data), nil
	})
	_, err := worker.callRPCWithSend(t.Context(), "session/prompt", nil, func() {
		steeringReady = true
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestACPProviderCommands(t *testing.T) {
	const args = "sample  --flag\nextra line"
	for _, tc := range []struct {
		provider                   Provider
		scenario, name, hint, want string
	}{
		{"copilot", "commands", "Mock:Check", "target", "default mock/short  /Mock:Check " + args},
		{"qwen", "commands", "Mock:Check", "target", "default mock/short  /Mock:Check " + args},
		{"kiro", "commands", "Mock:Check", "target", "default mock/short  /Mock:Check " + args},
		{"cline", "commands", "Mock:Check", "target", "default mock/short  /Mock:Check " + args},
		{"kiro", "kiro", "effort", "level", "effort=" + args},
		{"cline", "cline", "plan", "", "plan mock/short  " + args},
	} {
		t.Run(string(tc.provider)+"/"+tc.scenario, func(t *testing.T) {
			if BinaryName(tc.provider) == "claude" {
				t.Fatal("unregistered provider")
			}
			cwd := startACPSessionFixture(t, tc.provider, tc.scenario)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if tc.scenario == "commands" {
				models, err := FetchWorkspaceModels(ctx, tc.provider, DetectCLIs()[tc.provider].Path, cwd)
				if !UsesWorkspaceModels(tc.provider) || err != nil || len(models) != 2 || models[0].ID != "" || models[1].ID != "mock/short" {
					t.Fatalf("workspace models %v: %v", models, err)
				}
			}
			runner := NewExecRunner()
			defer runner.Close()
			req := RunRequest{Provider: tc.provider, ThreadID: "mock-thread", WorktreePath: cwd, Prompt: "mock start"}
			turns := 3
			if tc.scenario == "kiro" {
				turns++
			}
			for i := 0; i < turns; i++ {
				if i == 3 {
					req.SessionID = "mock-replacement"
				}
				if i == 2 {
					runner.CloseThread(req.ThreadID)
				}
				var text string
				var commands []SlashCommand
				events := make(chan Event, 32)
				h, err := runner.Start(ctx, req, func(e Event) { events <- e })
				if err != nil {
					t.Fatal(err)
				}
				select {
				case <-ctx.Done():
					h.Cancel()
					t.Fatal(ctx.Err())
				case <-h.Done():
				}
				close(events)
				for e := range events {
					switch e.Kind {
					case EventSession:
						req.SessionID = e.SessionID
					case EventCommands:
						commands = e.Commands
					case EventText:
						text += e.Text
					case EventError:
						t.Fatal(e.Err)
					}
				}
				if i == 3 {
					if len(commands) != 0 || commands == nil || !strings.HasSuffix(text, req.Prompt) {
						t.Fatalf("reused commands from previous session: %+v, %q", commands, text)
					}
					continue
				}
				if i != 1 || commands != nil {
					if tc.scenario == "cline" && len(commands) != 3 {
						t.Fatalf("want both modes and remote command, got %+v", commands)
					}
					found := false
					for _, cmd := range commands {
						if cmd.Name == "unrelated" || cmd.Name == "quit" {
							t.Fatalf("unexpected commands %+v", commands)
						}
						if cmd.Name == tc.name && cmd.InputHint == tc.hint {
							found = true
						}
					}
					if !found {
						t.Fatalf("turn %d missing %q in %+v", i, tc.name, commands)
					}
				}
				if req.SessionID != "mock-acp-session" || i > 0 && text != tc.want {
					t.Fatalf("turn %d: %s %q", i, req.SessionID, text)
				}
				req.Prompt = "/" + tc.name + " " + args
			}
		})
	}
}

func TestHistoryFacade(t *testing.T) {
	t.Run("supports_local_sessions", func(t *testing.T) {
		for _, p := range []Provider{
			ProviderClaude, ProviderCodex, ProviderPi,
			ProviderAntigravity, ProviderZCode, ProviderOpenCode, ProviderHermes,
		} {
			if !SupportsLocalSessions(p) {
				t.Errorf("SupportsLocalSessions(%q) = false, want true", p)
			}
		}
		for _, p := range []Provider{ProviderCursor, ProviderCopilot, ProviderOhMyPi, Provider("unknown")} {
			if SupportsLocalSessions(p) {
				t.Errorf("SupportsLocalSessions(%q) = true, want false", p)
			}
		}
	})

	t.Run("claude_list_and_load", func(t *testing.T) {
		home := t.TempDir()
		claudeDir := filepath.Join(home, ".claude")
		projDir := filepath.Join(claudeDir, "projects", "mock-proj")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)

		worktree := t.TempDir()
		const sid = "facade-claude-1"
		lines := []string{
			`{"type":"user","cwd":` + mustJSON(t, worktree) + `,"sessionId":"` + sid + `","message":{"role":"user","content":"Hello facade"}}`,
			`{"type":"assistant","sessionId":"` + sid + `","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Hi from fixture"}]}}`,
		}
		sessFile := filepath.Join(projDir, sid+".jsonl")
		if err := os.WriteFile(sessFile, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		sessions, err := ListLocalSessions(t.Context(), ProviderClaude)
		if err != nil {
			t.Fatalf("ListLocalSessions: %v", err)
		}
		if len(sessions) != 1 || sessions[0].ID != sid {
			t.Fatalf("ListLocalSessions = %+v, want single session %q", sessions, sid)
		}

		tr, err := LoadSessionTranscript(t.Context(), SessionHistoryRequest{
			Provider:     ProviderClaude,
			WorktreePath: worktree,
			SessionID:    sid,
		})
		if err != nil {
			t.Fatalf("LoadSessionTranscript: %v", err)
		}
		if tr.SessionID != sid || len(tr.Turns) != 2 {
			t.Fatalf("transcript = %+v, want 2 turns for %q", tr, sid)
		}
		if !tr.Turns[0].IsUser || tr.Turns[0].Text != "Hello facade" || tr.Turns[1].IsUser || tr.Turns[1].Text != "Hi from fixture" {
			t.Fatalf("unexpected turns: %+v", tr.Turns)
		}
	})

	t.Run("acp_route_via_default_deps", func(t *testing.T) {
		worktree := startACPSessionFixture(t, ProviderCursor, "cursor")
		bin, err := ResolveCLI(BinaryName(ProviderCursor))
		if err != nil {
			t.Fatalf("ResolveCLI: %v", err)
		}
		tr, err := LoadSessionTranscript(t.Context(), SessionHistoryRequest{
			Provider:     ProviderCursor,
			WorktreePath: worktree,
			SessionID:    "mock-acp-session",
			CLI: CLIStatus{
				Provider:  ProviderCursor,
				Binary:    BinaryName(ProviderCursor),
				Path:      bin,
				Installed: true,
			},
		})
		if err != nil {
			t.Fatalf("LoadSessionTranscript(cursor): %v", err)
		}
		if tr.SessionID != "mock-acp-session" || len(tr.Turns) != 1 || tr.Turns[0].IsUser || tr.Turns[0].Text != "mock replay" {
			t.Fatalf("ACP replay via LoadSessionTranscript = %+v, want assistant 'mock replay'", tr)
		}
	})
}

func TestLoadSessionTranscriptACPReplay(t *testing.T) {
	// Verify loadACPSessionTranscriptWithCmd replays ACP session/load updates into normalized turns.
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

func TestCodexImportedResumeFailure(t *testing.T) {
	t.Setenv("COVE_TEST_CODEX_APPSERVER", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	failures := make(chan string, 4)
	h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperCodexAppServer$"}, RunRequest{Provider: ProviderCodex, WorktreePath: t.TempDir(), SessionID: "mock-missing", RequireResume: true}, func(ev Event) {
		if ev.Kind == EventSession {
			t.Error("started an unrelated session")
		}
		if ev.Kind == EventError {
			failures <- ev.Err
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	select {
	case failure := <-failures:
		if !strings.Contains(failure, "resume") {
			t.Fatal(failure)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing resume error")
	}
}
