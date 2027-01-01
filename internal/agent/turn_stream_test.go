package agent

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"cove/internal/agent/media"
)

// Tiny valid 1x1 transparent PNG.
const synthetic1x1PNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

type fakeActivity struct {
	kind       string
	blockID    string
	afterBlock string
	offset     int
	text       string
}

func (f *fakeActivity) isReasoning() bool { return f.kind == "reasoning" }

type fakeTurn struct {
	stream TurnStream
	text   string
	items  []fakeActivity
}

func (t *fakeTurn) applyText(ev Event) {
	t.text = t.stream.ApplyTextDelta(t.text, ev.TextID, ev.BlockID, ev.Text, ev.ReplaceBlock, len(t.items), func(i int) (string, string, *int) {
		return t.items[i].kind, t.items[i].afterBlock, &t.items[i].offset
	})
}

func (t *fakeTurn) appendTool(blockID, label string) {
	after, offset, idx := t.stream.AnchorActivity(len(t.text), blockID, len(t.items), func(i int) string {
		return t.items[i].blockID
	})
	t.items = slices.Insert(t.items, idx, fakeActivity{
		kind:       "tool",
		blockID:    blockID,
		afterBlock: after,
		offset:     offset,
		text:       label,
	})
}

func (t *fakeTurn) applyReasoning(ev Event) bool {
	return t.stream.ApplyReasoningDelta(len(t.text), ev.BlockID, ev.Text, ev.ReplaceBlock, ReasoningOps{
		Count: func() int { return len(t.items) },
		Item: func(i int) ReasoningItem {
			it := t.items[i]
			return ReasoningItem{
				IsReasoning: it.isReasoning(),
				BlockID:     it.blockID,
				Text:        it.text,
				TextOffset:  it.offset,
			}
		},
		Set:    func(i int, text string) { t.items[i].text = text },
		Delete: func(i int) { t.items = slices.Delete(t.items, i, i+1) },
		Insert: func(insertAt int, blockID, afterBlock string, textOffset int, text string) {
			t.items = slices.Insert(t.items, insertAt, fakeActivity{
				kind:       "reasoning",
				blockID:    blockID,
				afterBlock: afterBlock,
				offset:     textOffset,
				text:       text,
			})
		},
	})
}

func TestTurnStreamEarlyKeyedActivityReanchorsAndOrders(t *testing.T) {
	var turn fakeTurn
	turn.appendTool("b-030", "late tool")
	if !turn.stream.UsedBlocks() {
		t.Fatal("expected keyed activity to enable usedBlocks")
	}
	if turn.items[0].afterBlock != "b-030" || turn.items[0].offset != 0 {
		t.Fatalf("unexpected early anchor: %+v", turn.items[0])
	}

	turn.applyText(Event{Kind: EventText, BlockID: "b-010", Text: "First paragraph."})
	if want := len("First paragraph."); turn.items[0].offset != want {
		t.Fatalf("expected early keyed tool to re-anchor to %d, got %d", want, turn.items[0].offset)
	}

	turn.applyReasoning(Event{Kind: EventThinking, BlockID: "b-020", Text: "Mid reasoning."})
	if len(turn.items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(turn.items))
	}
	if turn.items[0].blockID != "b-020" || turn.items[1].blockID != "b-030" {
		t.Fatalf("expected sorted block order [b-020 b-030], got %+v", turn.items)
	}
	if want := len("First paragraph."); turn.items[0].offset != want || turn.items[1].offset != want {
		t.Fatalf("expected both activities anchored at %d, got %+v", want, turn.items)
	}

	// Expanding b-010 shifts both anchored items.
	turn.applyText(Event{Kind: EventText, BlockID: "b-010", Text: "Expanded first paragraph.", ReplaceBlock: true})
	if want := len("Expanded first paragraph."); turn.items[0].offset != want || turn.items[1].offset != want {
		t.Fatalf("expected re-anchor to %d, got %+v", want, turn.items)
	}
}

func TestTurnStreamUnkeyedReplaceBlockAndReset(t *testing.T) {
	var turn fakeTurn
	turn.applyText(Event{Kind: EventText, BlockID: "b-010", Text: "Long initial text block."})
	turn.appendTool("b-020", "tool")
	if turn.items[0].offset != len("Long initial text block.") {
		t.Fatalf("unexpected initial offset: %d", turn.items[0].offset)
	}

	turn.applyText(Event{Kind: EventText, Text: "Short", ReplaceBlock: true})
	if turn.stream.UsedBlocks() {
		t.Fatal("expected unkeyed ReplaceBlock to clear usedBlocks")
	}
	if turn.text != "Short" {
		t.Fatalf("text = %q, want %q", turn.text, "Short")
	}
	if turn.items[0].offset != len("Short") {
		t.Fatalf("expected offset clamped to %d, got %d", len("Short"), turn.items[0].offset)
	}

	// Subsequent unkeyed text routes through TextStream, separating prose across
	// the clamped tool anchor with a paragraph break.
	turn.applyText(Event{Kind: EventText, Text: "tail"})
	if turn.text != "Short\n\ntail" {
		t.Fatalf("text = %q, want %q", turn.text, "Short\n\ntail")
	}

	turn.stream.Reset()
	if turn.stream.UsedBlocks() {
		t.Fatal("expected Reset to clear usedBlocks")
	}
}

func TestTurnStreamApplyReasoningRules(t *testing.T) {
	var turn fakeTurn

	// Blank new reasoning is ignored.
	if turn.applyReasoning(Event{Kind: EventThinking, Text: "   "}) {
		t.Fatal("expected whitespace-only unkeyed reasoning to be ignored")
	}
	if turn.applyReasoning(Event{Kind: EventThinking, BlockID: "b-010", Text: "   ", ReplaceBlock: true}) {
		t.Fatal("expected whitespace-only keyed reasoning insert to be ignored")
	}
	if len(turn.items) != 0 {
		t.Fatalf("expected no items, got %+v", turn.items)
	}

	// Keyed tool with same blockID must not collide with keyed reasoning matching.
	turn.appendTool("b-010", "tool-1")
	if !turn.applyReasoning(Event{Kind: EventThinking, BlockID: "b-010", Text: "Thought 1"}) {
		t.Fatal("expected keyed reasoning to insert separately from tool")
	}
	if len(turn.items) != 2 {
		t.Fatalf("expected 2 items, got %+v", turn.items)
	}

	// Identical keyed ReplaceBlock is a no-op.
	if turn.applyReasoning(Event{Kind: EventThinking, BlockID: "b-010", Text: "Thought 1", ReplaceBlock: true}) {
		t.Fatal("expected identical keyed ReplaceBlock to report changed=false")
	}

	// Unkeyed delta must NOT coalesce into a keyed trailing reasoning block.
	if !turn.applyReasoning(Event{Kind: EventThinking, Text: "Unkeyed delta"}) {
		t.Fatal("expected unkeyed delta to create a new reasoning item")
	}
	if len(turn.items) != 3 || turn.items[2].blockID != "" || turn.items[2].text != "Unkeyed delta" {
		t.Fatalf("expected separate unkeyed item, got %+v", turn.items)
	}

	// Unkeyed ReplaceBlock clears all reasoning blocks while keeping tools.
	if !turn.applyReasoning(Event{Kind: EventThinking, Text: "Consolidated thought", ReplaceBlock: true}) {
		t.Fatal("expected unkeyed ReplaceBlock to replace reasoning blocks")
	}
	if len(turn.items) != 2 || turn.items[0].kind != "tool" || turn.items[1].kind != "reasoning" || turn.items[1].text != "Consolidated thought" {
		t.Fatalf("unexpected items after unkeyed ReplaceBlock: %+v", turn.items)
	}
	// Repeating the same unkeyed ReplaceBlock is a no-op.
	if turn.applyReasoning(Event{Kind: EventThinking, Text: "Consolidated thought", ReplaceBlock: true}) {
		t.Fatal("expected duplicate unkeyed ReplaceBlock to report changed=false")
	}

	// Empty unkeyed ReplaceBlock deletes remaining reasoning blocks while keeping tools.
	if !turn.applyReasoning(Event{Kind: EventThinking, Text: "", ReplaceBlock: true}) {
		t.Fatal("expected empty unkeyed ReplaceBlock to delete reasoning")
	}
	if len(turn.items) != 1 || turn.items[0].kind != "tool" {
		t.Fatalf("expected only tool to remain, got %+v", turn.items)
	}
	if turn.applyReasoning(Event{Kind: EventThinking, Text: "", ReplaceBlock: true}) {
		t.Fatal("expected second empty unkeyed ReplaceBlock to report changed=false")
	}
}

func TestPreventSleepReleasedOnCancellation(t *testing.T) {
	worktree := startACPSessionFixture(t, ProviderOhMyPi, "steering")
	runner := NewExecRunner()
	defer runner.Close()
	held := make(chan context.Context, 1)
	runner.sleep.Inhibit = func(ctx context.Context) error {
		held <- ctx
		<-ctx.Done()
		return nil
	}
	runner.SetPreventSleep(true)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	handle, err := runner.Start(ctx, RunRequest{
		Provider: ProviderOhMyPi, WorktreePath: worktree, ThreadID: "mock-thread", Prompt: "Mock task",
	}, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	var hold context.Context
	select {
	case hold = <-held:
	case <-ctx.Done():
		t.Fatal("task did not request sleep prevention")
	}
	handle.Cancel()
	select {
	case <-hold.Done():
	case <-ctx.Done():
		t.Fatal("cancelled task kept the computer awake")
	}
}

func TestClaudeAndCodexParsersEmitMarkdownForToolResultImages(t *testing.T) {
	t.Cleanup(media.SetDirOverride(t.TempDir()))

	// Claude tool_result containing an inline base64 PNG.
	var claudeEvents []Event
	cParse := newClaudeParser()
	cLine := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-1","content":[{"type":"text","text":"ok"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + synthetic1x1PNGBase64 + `"}}]}]}}`
	cParse(cLine, func(ev Event) { claudeEvents = append(claudeEvents, ev) })

	foundClaudeImg := false
	for _, ev := range claudeEvents {
		if ev.Kind == EventText && strings.Contains(ev.Text, "![image](file://") {
			foundClaudeImg = true
		}
	}
	if !foundClaudeImg {
		t.Fatalf("expected Claude parser to emit inline Markdown image for base64 tool_result, got %+v", claudeEvents)
	}

	// Codex mcp_tool_call completed with an inline base64 PNG.
	var codexEvents []Event
	xParse := newCodexParser()
	xLine := `{"type":"item.completed","item":{"id":"it-1","type":"mcp_tool_call","server":"browser","tool":"screenshot","status":"completed","result":{"content":[{"type":"image","mimeType":"image/png","data":"` + synthetic1x1PNGBase64 + `"}]}}}`
	xParse(xLine, func(ev Event) { codexEvents = append(codexEvents, ev) })

	foundCodexImg := false
	for _, ev := range codexEvents {
		if ev.Kind == EventText && strings.Contains(ev.Text, "![image](file://") {
			foundCodexImg = true
		}
	}
	if !foundCodexImg {
		t.Fatalf("expected Codex parser to emit inline Markdown image for MCP image result, got %+v", codexEvents)
	}
}

func TestBuildCodexAppServerArgsWithMCP(t *testing.T) {
	// Codex app-server args must keep default when empty and prepend -c overrides when set.
	if def := buildCodexAppServerArgs(RunRequest{}); !slices.Equal(def, []string{"app-server", "--stdio"}) {
		t.Fatalf("unexpected default codex app-server args: %v", def)
	}
	servers := []map[string]any{
		{
			"name": "context7",
			"type": "http",
			"url":  "https://mcp.context7.com/mcp",
		},
		{
			"name": "Internal Docs",
			"type": "http",
			"url":  "https://docs.example.test/mcp",
			"headers": map[string]string{
				"Authorization": "Bearer sec_synthetic_mcp_token",
				"X-Tenant":      "acme",
			},
		},
	}
	withMCP := buildCodexAppServerArgs(RunRequest{MCPServers: servers})
	if len(withMCP) < 4 || withMCP[len(withMCP)-2] != "app-server" || withMCP[len(withMCP)-1] != "--stdio" {
		t.Fatalf("expected app-server --stdio at end of codex args, got %v", withMCP)
	}
}

func TestHandoffSnapshot(t *testing.T) {
	req := RunRequest{Prompt: "new prompt", HandoffSnapshot: "older context", Files: []string{"example.txt"}}
	cleanup, err := req.attachHandoffSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(req.Files) != 2 {
		t.Fatal(req.Files)
	}
	file := req.Files[1]
	b, err := os.ReadFile(file)
	if err != nil || string(b) != "older context" || !strings.Contains(req.Prompt, file) || !strings.HasSuffix(req.Prompt, "new prompt") || req.HandoffSnapshot != "" {
		t.Fatal("wrong attachment", err)
	}
	cleanup()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("retained snapshot")
	}
}

func TestClaudeRetry(t *testing.T) {
	parse := newClaudeParser()
	var updates []Event
	parse(`{"type":"system","subtype":"api_retry","attempt":2,"max_retries":4,"retry_delay_ms":1000,"error_status":429}`, func(e Event) {
		if e.Kind == EventStatus {
			updates = append(updates, e)
		}
	})
	if len(updates) != 1 || updates[0].StatusArgs["attempt"] != 2 || updates[0].StatusArgs["max"] != 4 || updates[0].StatusKey == "" {
		t.Fatalf("retry events %+v", updates)
	}
}

func TestCodexLongOutputKeepsError(t *testing.T) {
	line, _ := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]any{"id": "mock-cmd", "type": "command_execution", "command": "mock-check", "exit_code": 1, "aggregated_output": "start" + strings.Repeat("mock-line\n", 750) + "MOCK_ERROR_AT_END"}})
	var end Event
	newCodexParser()(string(line), func(e Event) {
		if e.Kind == EventToolEnd {
			end = e
		}
	})
	if !end.ToolError || !strings.HasPrefix(end.ToolDetail, "start") || !strings.HasSuffix(end.ToolDetail, "MOCK_ERROR_AT_END") || len([]rune(end.ToolDetail)) > 6000 {
		t.Fatalf("bad command preview %d runes", len([]rune(end.ToolDetail)))
	}
}

func TestFeedCommandBuffer(t *testing.T) {
	var b commandBuffer
	b.append("mock start\n")
	b.append(strings.Repeat("测", maxCommandOutput))
	b.append("\nmock end")
	if !strings.HasPrefix(b.output(), "mock start") || !strings.HasSuffix(b.output(), "mock end") || len([]rune(b.output())) > 6000 {
		t.Fatal("tail lost after buffer filled")
	}
	if _, full := commandOutput(b.output()); full != "" {
		t.Fatal("clipped output offered as complete")
	}
}

func TestClaudeLongCommandOutput(t *testing.T) {
	parse := newClaudeParser()
	parse(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"mock-tool","input":{"command":"mock-run"}}]}}`, func(Event) {})
	raw := "start" + strings.Repeat("abcd", 1900) + "end"
	var end Event
	parse(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"mock-tool","content":"`+raw+`"}]}}`, func(e Event) {
		if e.Kind == EventToolEnd {
			end = e
		}
	})
	if !strings.HasSuffix(end.ToolDetail, "end") || len([]rune(end.ToolDetail)) > 6000 || end.ToolFullOutput != raw {
		t.Fatalf("bad preview %d, full %d", len(end.ToolDetail), len(end.ToolFullOutput))
	}
}
