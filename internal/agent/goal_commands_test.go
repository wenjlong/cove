package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGoalControls(t *testing.T) {
	for _, tc := range []struct {
		providers []Provider
		want      string
	}{
		{[]Provider{ProviderClaude, ProviderCodeBuddy}, "/goal,/goal clear"},
		{[]Provider{ProviderCodex, ProviderOpenCode, ProviderHermes, ProviderQwen, ProviderDSH, ProviderOhMyPi, ProviderPi}, "/goal,/goal pause,/goal resume,/goal clear"},
		{[]Provider{ProviderGrok}, "/goal,/goal pause,/goal resume"},
		{[]Provider{ProviderKimi}, "/goal,/goal pause,/goal resume,/goal cancel"},
		{[]Provider{ProviderKiro, ProviderMiMoCode}, "/goal clear"},
		{[]Provider{ProviderCline}, "/goal status,/goal off"},
		{[]Provider{ProviderZCode}, "/goal resume"},
		{[]Provider{ProviderCopilot}, "/goal off"},
		{[]Provider{ProviderAntigravity, ProviderCursor, ProviderDroid}, ""},
	} {
		for _, provider := range tc.providers {
			var prompts []string
			for _, control := range GoalControls(provider) {
				prompts = append(prompts, control.Prompt)
			}
			if strings.Join(prompts, ",") != tc.want {
				t.Errorf("%s controls %v", provider, prompts)
			}
		}
	}
}

func TestACPGoalRouting(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const args = "Verify mock files  --example\nand build"
	for _, tc := range []struct {
		provider         Provider
		advertised, want string
	}{
		{ProviderCopilot, "autopilot", "/autopilot " + args},
		{ProviderKiro, "kiro", "goal=" + args},
		{ProviderOpenCode, "goal", "/goal " + args},
		{ProviderGrok, "goal", "/goal " + args},
		{ProviderKimi, "none", ""},
		{ProviderCline, "none", ""},
		{ProviderHermes, "none", ""},
		{ProviderDroid, "missions", ""},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			t.Setenv("COVE_TEST_GOALS", tc.advertised)
			pool := newACPSessionPool()
			if tc.provider == ProviderGrok {
				pool = nil
			}
			defer pool.CloseAll()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			req := RunRequest{Provider: tc.provider, WorktreePath: t.TempDir(), ThreadID: "mock-thread", Prompt: "/goal " + args}
			for i := 0; i < 2; i++ {
				if i == 1 {
					req.SessionID = "mock-session"
					pool.CloseThread(req.ThreadID)
				}
				ch := make(chan Event, 32)
				h, err := startACPWithPool(ctx, pool, exe, acpConfig{Args: []string{"-test.run=^TestHelperGoalACP$"}}, req, func(e Event) { ch <- e })
				if err != nil {
					t.Fatal(err)
				}
				<-h.Done()
				close(ch)
				var text string
				var commands, goals []string
				fallback := false
				for e := range ch {
					switch e.Kind {
					case EventGoal:
						if e.SessionID != "mock-session" {
							t.Fatal("foreign goal")
						}
						if e.Goal == nil {
							goals = append(goals, "clear")
						} else {
							if tc.provider == ProviderGrok && (e.Goal.TimeUsedSeconds != 4 || e.Goal.TokensUsed != 12 || e.Goal.TokenBudget != 200) {
								t.Fatalf("missing counters: %+v", e.Goal)
							}
							goals = append(goals, e.Goal.Status+" "+e.Goal.Objective)
						}
					case EventCommands:
						for _, c := range e.Commands {
							commands = append(commands, c.Name)
						}
					case EventText:
						text += e.Text
					case EventGoalFallback:
						if e.Text == req.Prompt {
							fallback = true
						}
					case EventError:
						t.Fatal(e.Err)
					}
				}
				if tc.advertised == "goal" && !slices.Equal(goals, []string{"active mock", "paused mock", "clear"}) {
					t.Errorf("goal transitions %v", goals)
				}
				if text != tc.want || fallback != (tc.want == "") || slices.Contains(commands, "child-command") {
					t.Fatalf("got text %q commands %v fallback %t", text, commands, fallback)
				}
			}
		})
	}
}

func TestHelperGoalACP(t *testing.T) {
	cmd := os.Getenv("COVE_TEST_GOALS")
	if cmd == "" {
		return
	}
	const sid = "mock-session"
	enc := json.NewEncoder(os.Stdout)
	send := func(method string, params any) { _ = enc.Encode(map[string]any{"method": method, "params": params}) }
	update := func(id string, u any) { send("session/update", map[string]any{"sessionId": id, "update": u}) }
	advertise := func(id string, names ...string) {
		entries := []map[string]string{}
		for _, name := range names {
			entries = append(entries, map[string]string{"name": name})
		}
		update(id, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": entries})
	}
	notifyGoal := func(id, status string) {
		val := any(map[string]string{"id": "mock-id", "objective": "mock", "status": status})
		if status == "cleared" {
			val = nil
		}
		update(id, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"opencode/goal": val}})
		if status == "paused" {
			status = "no_progress_paused"
		}
		update(id, map[string]any{"sessionUpdate": "goal_updated", "status": status, "objective": "mock", "goal_id": "test-id", "elapsed_ms": 4500, "tokens_used": 12, "token_budget": 200})
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var m acpMessage
		_ = json.Unmarshal(sc.Bytes(), &m)
		reply := func(v any) { _ = enc.Encode(map[string]any{"id": m.ID, "result": v}) }
		switch m.Method {
		case "initialize":
			reply(map[string]int{"protocolVersion": 1})
		case "session/resume", "session/new", "session/load":
			advertise("child", "goal", "child-command")
			if cmd == "goal" {
				notifyGoal(sid, "active")
				notifyGoal("child", "cleared")
			}
			if m.Method == "session/new" {
				reply(map[string]string{"sessionId": sid})
			}
			switch cmd {
			case "kiro":
				send("_kiro.dev/commands/available", map[string]any{"sessionId": sid, "commands": []map[string]string{{"name": "/goal"}}})
			case "none":
				advertise(sid)
			default:
				advertise(sid, cmd)
			}
			if m.Method != "session/new" {
				reply(map[string]string{"sessionId": sid})
			}
		case "_kiro.dev/commands/execute":
			var p struct {
				Command struct {
					Command string
					Args    struct{ Value string }
				}
			}
			_ = json.Unmarshal(m.Params, &p)
			reply(map[string]string{"message": p.Command.Command + "=" + p.Command.Args.Value})
		case "session/prompt":
			if cmd == "goal" {
				notifyGoal("child", "complete")
				notifyGoal(sid, "paused")
				notifyGoal(sid, "unknown")
				update(sid, map[string]any{"sessionUpdate": "session_info_update", "title": "mock"})
				notifyGoal(sid, "cleared")
			}
			var p struct{ Prompt []struct{ Text string } }
			_ = json.Unmarshal(m.Params, &p)
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "text": p.Prompt[0].Text})
			reply(map[string]string{"stopReason": "end_turn"})
		default:
			reply(map[string]any{})
		}
	}
}

func TestGoalPluginDiscovery(t *testing.T) {
	for _, p := range []Provider{ProviderPi, ProviderZCode} {
		req := RunRequest{Provider: p, Prompt: "/goal Check mock data"}
		if unsupportedGoal(req, []SlashCommand{{Name: "goal"}}, nil) != nil {
			t.Fatalf("%s blocked an advertised command", p)
		}
		var events []Event
		h := unsupportedGoal(req, []SlashCommand{{Name: "other"}}, func(e Event) { events = append(events, e) })
		if h == nil || len(events) != 2 || events[0].Text != req.Prompt || events[1].Kind != EventDone {
			t.Fatalf("%s invalid fallback %+v", p, events)
		}
		<-h.Done()
	}
}

func TestExplicitGoalAlias(t *testing.T) {
	var c acpCommandSet
	c.current.commands = []acpAvailableCommand{{Name: "goal"}, {Name: "autopilot"}}
	req := RunRequest{Provider: ProviderCopilot, Prompt: "/autopilot off"}
	if !c.prepareGoal(t.Context(), &req, nil) || req.Prompt != "/autopilot off" {
		t.Fatalf("explicit command changed to %q", req.Prompt)
	}
}

func TestDiscoverGoalCommandsCachesPerWorkspace(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	discover := func(context.Context, string, RunRequest) ([]SlashCommand, error) {
		calls++
		return []SlashCommand{{Name: "goal"}}, nil
	}
	req := RunRequest{Provider: ProviderPi, WorktreePath: dir, Prompt: "hello"}
	var emitted int
	emit := func(ev Event) {
		if ev.Kind == EventCommands {
			emitted++
		}
	}
	if h := discoverGoalCommands(t.Context(), "/mock/pi", req, emit, discover); h != nil {
		t.Fatalf("expected nil handle for normal prompt")
	}
	if h := discoverGoalCommands(t.Context(), "/mock/pi", req, emit, discover); h != nil {
		t.Fatalf("expected nil handle on cached follow-up prompt")
	}
	if calls != 1 {
		t.Fatalf("expected discover to run once and cache, got %d calls", calls)
	}
	if emitted != 2 {
		t.Fatalf("expected EventCommands emitted on both turns, got %d", emitted)
	}
}

func TestClaudeSlashCommands(t *testing.T) {
	const init = `{"type":"system","subtype":"init","slash_commands":["compact","/Check-Example","quit","two words"],"terminal_slash_commands":["/quit"]}`
	var commands []SlashCommand
	newClaudeParser()(init, func(ev Event) {
		if ev.Kind == EventCommands {
			commands = ev.Commands
		}
	})
	want := []SlashCommand{{Name: "compact"}, {Name: "Check-Example"}}
	if !slices.Equal(commands, want) {
		t.Fatalf("Claude command list = %+v, want %+v", commands, want)
	}
}

func TestZCodeSlashCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix shell fixture")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "zcode")
	script := `#!/bin/sh
set -eu
if [ "$*" = 'commands list --json' ]; then
  printf '%s\n' '{"commands":[{"name":"mock:check","description":"Check example","argumentHint":"[example]"},{"name":"terminal-only","disableNonInteractive":true}]}'
  exit 0
fi
while IFS= read -r request; do
  case "$request" in
    *session/create*) printf '%s\n' '{"id":1,"result":{"sessionId":"test-session"}}' ;;
    *session/subscribe*) printf '%s\n' '{"id":2,"result":{}}' ;;
    *session/send*\/mock:check*)
      printf '%s\n' '{"id":3,"result":{"turnId":"test-turn"}}'
      printf '%s\n' '{"method":"session/event","params":{"sessionId":"test-session","event":{"type":"turn.completed"}}}' ;;
    *) exit 1 ;;
  esac
done
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	events := make(chan Event, 24)
	h, err := NewExecRunner().Start(t.Context(), RunRequest{Provider: ProviderZCode, WorktreePath: root, Prompt: "/mock:check"}, func(ev Event) { events <- ev })
	if err != nil {
		t.Fatal(err)
	}
	<-h.Done()
	close(events)
	var commands []SlashCommand
	for ev := range events {
		switch ev.Kind {
		case EventCommands:
			commands = ev.Commands
		case EventError:
			t.Fatal(ev.Err)
		}
	}
	want := []SlashCommand{{Name: "mock:check", Description: "Check example", InputHint: "[example]"}}
	if !slices.Equal(commands, want) {
		t.Fatalf("ZCode command list = %+v, want %+v", commands, want)
	}
}

func TestCodexSlashCommands(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COVE_TEST_CODEX_SLASH", "1")
	for _, tc := range []struct {
		prompt string
		want   string
	}{
		{"/compact", "compacted"},
		{"/review Check example", "reviewed example"},
		{"/review Duplicate example", "reviewed example"},
		{"/skill:check-example sample", "ran example skill"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			events := make(chan Event, 32)
			h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperCodexSlashCommands$"}, RunRequest{
				Provider: ProviderCodex, WorktreePath: t.TempDir(), SessionID: "test-thread", Prompt: tc.prompt,
			}, func(ev Event) { events <- ev })
			if err != nil {
				t.Fatal(err)
			}
			<-h.Done()
			close(events)
			var commands []SlashCommand
			var result string
			for ev := range events {
				switch ev.Kind {
				case EventCommands:
					commands = ev.Commands
				case EventText:
					result += ev.Text
				case EventError:
					t.Fatalf("Codex turn failed: %s", ev.Err)
				}
			}
			wantCommands := []SlashCommand{{Name: "skill:check-example", Description: "Check example"}}
			if !slices.Equal(commands, wantCommands) || result != tc.want {
				t.Fatalf("Codex command list = %+v, result = %q, want %+v and %q", commands, result, wantCommands, tc.want)
			}
		})
	}
}

func TestHelperCodexSlashCommands(t *testing.T) {
	if os.Getenv("COVE_TEST_CODEX_SLASH") != "1" {
		return
	}
	scan := bufio.NewScanner(os.Stdin)
	write := func(v any) { _ = json.NewEncoder(os.Stdout).Encode(v) }
	for scan.Scan() {
		var msg codexRPCMessage
		if json.Unmarshal(scan.Bytes(), &msg) != nil {
			continue
		}
		respond := func(result string) {
			write(map[string]any{"id": msg.ID, "result": json.RawMessage(result)})
		}
		var output string
		var review string
		switch msg.Method {
		case "initialize":
			respond(`{}`)
			continue
		case "thread/resume":
			respond(`{"thread":{"id":"test-thread"}}`)
			continue
		case "skills/list":
			respond(`{"data":[{"skills":[{"name":"check-example","path":"/mock/check-example/SKILL.md","description":"Check example","enabled":true},{"name":"disabled-example","path":"/mock/disabled/SKILL.md","enabled":false}]}]}`)
			continue
		case "thread/compact/start":
			respond(`{}`)
			output = "compacted"
		case "review/start":
			var p struct {
				Target map[string]string `json:"target"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if p.Target["type"] == "custom" {
				switch p.Target["instructions"] {
				case "Check example":
					review = "reviewed example"
				case "Duplicate example":
					review = "reviewed example"
					output = review
				}
			}
			respond(`{"turn":{"id":"test-turn"}}`)
		case "turn/start":
			var p struct {
				Input []map[string]string `json:"input"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if len(p.Input) == 2 && p.Input[0]["text"] == "$check-example sample" &&
				p.Input[1]["type"] == "skill" && p.Input[1]["path"] == "/mock/check-example/SKILL.md" {
				output = "ran example skill"
			}
			respond(`{"turn":{"id":"test-turn"}}`)
		default:
			continue
		}
		if review != "" {
			write(map[string]any{"method": "item/completed", "params": map[string]any{"item": map[string]string{"id": "test-review", "type": "exitedReviewMode", "review": review}}})
		}
		if output != "" {
			write(map[string]any{"method": "item/agentMessage/delta", "params": map[string]string{"itemId": "test-item", "delta": output}})
		}
		write(map[string]any{"method": "turn/completed", "params": json.RawMessage(`{"turn":{"id":"test-turn","status":"completed"}}`)})
	}
	if err := scan.Err(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
	}
}
