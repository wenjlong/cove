package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The fake print process stays open until the parent closes stdin after result.
func TestClaudePrintWire(t *testing.T) {
	if os.Getenv("COVE_TEST_CLAUDE_PRINT") != "1" {
		return
	}
	var frame struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      []byte `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	input := json.NewDecoder(os.Stdin)
	imageExpected := os.Getenv("COVE_TEST_CLAUDE_IMAGE") == "1"
	contentCount := 1
	if imageExpected {
		contentCount = 2
	}
	if input.Decode(&frame) != nil || frame.Type != "user" || len(frame.Message.Content) != contentCount ||
		frame.Message.Content[0].Type != "text" || frame.Message.Content[0].Text != "Synthetic prompt" {
		os.Exit(91)
	}
	if imageExpected {
		image := frame.Message.Content[1]
		if image.Type != "image" || image.Source.Type != "base64" || image.Source.MediaType != "image/png" ||
			string(image.Source.Data) != "\x89PNG\r\n\x1a\nsynthetic" {
			os.Exit(94)
		}
	}
	_, _ = os.Stdout.WriteString("{\"type\":\"result\",\"subtype\":\"success\",\"result\":\"Synthetic reply\"}\n")
	var extra json.RawMessage
	if input.Decode(&extra) == nil {
		os.Exit(92)
	}
	os.Exit(0)
}

func TestClaudePrintClosesInputAfterResult(t *testing.T) {
	t.Run("text", func(t *testing.T) { testClaudePrint(t, false) })
	t.Run("image", func(t *testing.T) { testClaudePrint(t, true) })
}

func testClaudePrint(t *testing.T, includeImage bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	t.Setenv("COVE_TEST_CLAUDE_PRINT", "1")
	events := make(chan Event, 16)
	req := RunRequest{
		Provider: ProviderClaude, Prompt: "Synthetic prompt", WorktreePath: t.TempDir(),
	}
	if includeImage {
		t.Setenv("COVE_TEST_CLAUDE_IMAGE", "1")
		path := filepath.Join(req.WorktreePath, "synthetic.png")
		if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\nsynthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
		req.Images = []string{path}
	}
	handle, err := startClaudeStreamWithArgs(ctx, os.Args[0], []string{"-test.run=^TestClaudePrintWire$"}, req, func(ev Event) { events <- ev })
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Cancel()
	select {
	case <-handle.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(events)
	var text string
	for ev := range events {
		switch ev.Kind {
		case EventError:
			t.Fatal(ev.Err)
		case EventText:
			text += ev.Text
		}
	}
	if text != "Synthetic reply" {
		t.Fatalf("reply = %q", text)
	}
}

func TestClaudeControlCancelApprovalWire(t *testing.T) {
	if os.Getenv("COVE_TEST_CLAUDE_CANCEL_PERM") != "1" {
		return
	}
	input := json.NewDecoder(os.Stdin)
	var first json.RawMessage
	if input.Decode(&first) != nil {
		os.Exit(91)
	}
	// Send a can_use_tool approval request, cancel it, then send a second request
	// so the turn remains active while the parent attempts a late ResolveApproval on req-perm-1.
	_, _ = os.Stdout.WriteString(`{"type":"control_request","request_id":"req-perm-1","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"tu-1","input":{"command":"echo first"}}}` + "\n")
	_, _ = os.Stdout.WriteString(`{"type":"control_cancel_request","request_id":"req-perm-1"}` + "\n")
	_, _ = os.Stdout.WriteString(`{"type":"control_request","request_id":"req-perm-2","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"tu-2","input":{"command":"echo second"}}}` + "\n")

	for {
		var msg struct {
			Type     string `json:"type"`
			Response struct {
				RequestID string `json:"request_id"`
			} `json:"response"`
		}
		if err := input.Decode(&msg); err != nil {
			os.Exit(93)
		}
		if msg.Type == "control_response" {
			if msg.Response.RequestID == "req-perm-1" {
				os.Exit(95)
			}
			if msg.Response.RequestID == "req-perm-2" {
				_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success","result":"Cancelled cleanly"}` + "\n")
				break
			}
		}
	}
	var extra json.RawMessage
	for input.Decode(&extra) == nil {
	}
	os.Exit(0)
}

func TestClaudeControlCancelRequestCancelsPendingApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.Setenv("COVE_TEST_CLAUDE_CANCEL_PERM", "1")

	approvalIDs := make(chan string, 4)
	events := make(chan Event, 16)
	req := RunRequest{Provider: ProviderClaude, Prompt: "Synthetic prompt", WorktreePath: t.TempDir()}
	handle, err := startClaudeStreamWithArgs(ctx, os.Args[0], []string{"-test.run=^TestClaudeControlCancelApprovalWire$"}, req, func(ev Event) {
		if ev.Kind == EventApproval {
			approvalIDs <- ev.ApprovalID
		}
		events <- ev
	})
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Cancel()

	var firstID, secondID string
	for _, dst := range []*string{&firstID, &secondID} {
		select {
		case *dst = <-approvalIDs:
		case <-ctx.Done():
			t.Fatal("timed out waiting for EventApproval")
		}
	}

	// By the time req-perm-2 arrives, control_cancel_request for req-perm-1 has already
	// been processed on stdout while the turn is still live.
	if handle.ResolveApproval(firstID, ApprovalAllowOnce) {
		t.Fatalf("ResolveApproval(%q) returned true after control_cancel_request", firstID)
	}
	if !handle.ResolveApproval(secondID, ApprovalAllowOnce) {
		t.Fatalf("ResolveApproval(%q) returned false for live approval", secondID)
	}

	select {
	case <-handle.Done():
	case <-ctx.Done():
		t.Fatal("timed out waiting for handle.Done()")
	}
	close(events)

	var gotText string
	for ev := range events {
		if ev.Kind == EventError {
			t.Fatalf("unexpected error (e.g. stale control_response): %s", ev.Err)
		}
		if ev.Kind == EventText {
			gotText += ev.Text
		}
	}
	if gotText != "Cancelled cleanly" {
		t.Fatalf("text = %q, want %q", gotText, "Cancelled cleanly")
	}
}

func TestHelperTaskServer(t *testing.T) {
	if os.Getenv("COVE_TEST_TASKS") != "1" {
		return
	}
	stopped := false
	write := func(v any) { data, _ := json.Marshal(v); fmt.Println(string(data)) }
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		var req codexRPCMessage
		_ = json.Unmarshal(input.Bytes(), &req)
		reply := func(result any) { write(map[string]any{"id": req.ID, "result": result}) }
		switch req.Method {
		case "initialize":
			var init struct {
				Capabilities struct{ ExperimentalAPI bool }
			}
			if json.Unmarshal(req.Params, &init) != nil || !init.Capabilities.ExperimentalAPI {
				write(map[string]any{"id": req.ID, "error": map[string]any{"code": -32600, "message": "background terminals require experimentalApi"}})
				continue
			}
			reply(map[string]any{})
		case "skills/list":
			reply(map[string]any{})
		case "thread/start":
			reply(map[string]any{"thread": map[string]string{"id": "mock-thread"}})
		case "turn/start":
			var params struct{ ApprovalPolicy string }
			if json.Unmarshal(req.Params, &params) != nil || params.ApprovalPolicy == "" {
				write(map[string]any{"id": req.ID, "error": map[string]any{"code": -32602, "message": "missing approval settings"}})
				continue
			}
			reply(json.RawMessage(`{"turn":{"id":"mock-turn"}}`))
			write(json.RawMessage(`{"method":"item/started","params":{"item":{"type":"commandExecution","command":"mock-serve","id":"mock-item","processId":"mock-process"}}}`))
			write(json.RawMessage(`{"method":"item/commandExecution/outputDelta","params":{"itemId":"mock-item","delta":"mock output"}}`))
			write(json.RawMessage(`{"method":"turn/completed","params":{"turn":{"id":"mock-turn","status":"completed"}}}`))
		case "thread/backgroundTerminals/list":
			if stopped {
				reply(json.RawMessage(`{"data":[]}`))
			} else {
				reply(json.RawMessage(`{"data":[{"processId":"mock-other","itemId":"other","command":"unrelated"},{"processId":"mock-process","itemId":"mock-item","command":"mock-serve"}]}`))
			}
		case "thread/backgroundTerminals/terminate":
			var p struct{ ThreadID, ProcessID string }
			_ = json.Unmarshal(req.Params, &p)
			stopped = p.ThreadID == "mock-thread" && p.ProcessID == "mock-process"
			reply(map[string]bool{"terminated": stopped})
		}
	}
}

func TestAgentTaskControls(t *testing.T) {
	t.Setenv("COVE_TEST_TASKS", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan Event, 64)
	req := RunRequest{Provider: ProviderCodex, WorktreePath: t.TempDir(), MonitorTasks: true}
	h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperTaskServer$"}, req, func(e Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	timeout := time.After(5 * time.Second)
	completed := 0
	stopped := false
	for {
		select {
		case e := <-events:
			switch e.Kind {
			case EventError:
				t.Fatal(e.Err)
			case EventTurnCompleted:
				completed++
				if completed == 2 {
					if h.StopTask("mock-other") || !h.StopTask("mock-process") {
						t.Fatal("expected scoped stop")
					}
					stopped = true
				}
			case EventBackgroundTasks:
				if len(e.Tasks) > 0 {
					if len(e.Tasks) != 1 || e.Tasks[0].ID != "mock-process" {
						t.Fatal("unrelated task exposed")
					}
					if completed == 1 && !h.Steer("mock follow-up", nil) {
						t.Fatal("cannot continue on this thread")
					}
				}
			case EventDone:
				if !stopped {
					t.Fatal("released provider with a live terminal")
				}
				return
			}
		case <-timeout:
			t.Fatal("terminal watch did not settle")
		}
	}
}

func TestClaudeTaskSnapshot(t *testing.T) {
	parse := newClaudeParser()
	var updates [][]BackgroundTask
	for _, line := range []string{
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"mock-job","description":"Mock job","status":"running"}]}`,
		`{"type":"system","subtype":"task_notification","task_id":"mock-job","status":"stopped"}`,
	} {
		parse(line, func(e Event) {
			if e.Kind == EventBackgroundTasks {
				updates = append(updates, e.Tasks)
			}
		})
	}
	if len(updates) != 2 || len(updates[0]) != 1 || updates[0][0].ID != "mock-job" || len(updates[1]) != 0 {
		t.Fatalf("stale Claude task after stop: %+v", updates)
	}
}

func TestClaudeTaskWire(t *testing.T) {
	if os.Getenv("COVE_TEST_CLAUDE_TASKS") != "1" {
		return
	}
	in := json.NewDecoder(os.Stdin)
	var frame json.RawMessage
	if in.Decode(&frame) != nil {
		os.Exit(91)
	}
	fmt.Println(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"mock-job","description":"Mock job"}]}`)
	fmt.Println(`{"type":"result","result":"Mock reply"}`)
	var stop struct {
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype string
			TaskID  string `json:"task_id"`
		}
	}
	if in.Decode(&stop) != nil || stop.Request.Subtype != "stop_task" || stop.Request.TaskID != "mock-job" {
		os.Exit(92)
	}
	fmt.Printf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"Mock failure"}}`+"\n", stop.RequestID)
	fmt.Println(`{"type":"system","subtype":"task_notification","task_id":"mock-job","status":"completed"}`)
	if in.Decode(&frame) == nil {
		os.Exit(93)
	}
	os.Exit(0)
}

func TestClaudeTaskStopFailure(t *testing.T) {
	t.Setenv("COVE_TEST_CLAUDE_TASKS", "1")
	events := make(chan Event, 16)
	req := RunRequest{Provider: ProviderClaude, WorktreePath: t.TempDir(), MonitorTasks: true}
	h, err := startClaudeStreamWithArgs(t.Context(), os.Args[0], []string{"-test.run=^TestClaudeTaskWire$"}, req, func(e Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	var reported, cleared bool
	timeout := time.After(5 * time.Second)
	for {
		select {
		case e := <-events:
			switch e.Kind {
			case EventTurnCompleted:
				if h.StopTask("mock-other") || !h.StopTask("mock-job") {
					t.Fatal("stop scope")
				}
			case EventStatus:
				reported = e.StatusKey == "chat.stopTaskFailed"
			case EventBackgroundTasks:
				cleared = len(e.Tasks) == 0
			case EventDone:
				if !reported || !cleared {
					t.Fatalf("stop failure reported %v, task cleared %v", reported, cleared)
				}
				return
			}
		case <-timeout:
			t.Fatal("monitor did not settle")
		}
	}
}

func TestClaudeFollowUpResult(t *testing.T) {
	parse := newClaudeParser()
	var texts []string
	for _, s := range []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Mock first"}]}}`,
		`{"type":"result","result":"Mock first"}`,
		`{"type":"result","result":"Mock follow-up"}`,
	} {
		parse(s, func(e Event) {
			if e.Kind == EventText {
				texts = append(texts, e.Text)
			}
		})
	}
	if len(texts) != 2 || texts[1] != "Mock follow-up" {
		t.Fatalf("lost follow-up: %v", texts)
	}
}
