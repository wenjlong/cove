package harness

import (
	"slices"
	"testing"
)

type streamActivity struct {
	kind       string
	blockID    string
	afterBlock string
	offset     int
	text       string
}

type streamHarness struct {
	stream TurnStream
	text   string
	items  []streamActivity
}

func (h *streamHarness) applyText(textID, blockID, text string, replace bool) {
	h.text = h.stream.ApplyTextDelta(h.text, textID, blockID, text, replace, len(h.items), func(i int) (string, string, *int) {
		return h.items[i].kind, h.items[i].afterBlock, &h.items[i].offset
	})
}

func (h *streamHarness) appendTool(blockID, label string) {
	after, offset, idx := h.stream.AnchorActivity(len(h.text), blockID, len(h.items), func(i int) string {
		return h.items[i].blockID
	})
	h.items = slices.Insert(h.items, idx, streamActivity{
		kind:       "tool",
		blockID:    blockID,
		afterBlock: after,
		offset:     offset,
		text:       label,
	})
}

func (h *streamHarness) applyReasoning(blockID, text string, replace bool) bool {
	return h.stream.ApplyReasoningDelta(len(h.text), blockID, text, replace, ReasoningOps{
		Count: func() int { return len(h.items) },
		Item: func(i int) ReasoningItem {
			it := h.items[i]
			return ReasoningItem{
				IsReasoning: it.kind == "reasoning",
				BlockID:     it.blockID,
				Text:        it.text,
				TextOffset:  it.offset,
			}
		},
		Set:    func(i int, text string) { h.items[i].text = text },
		Delete: func(i int) { h.items = slices.Delete(h.items, i, i+1) },
		Insert: func(insertAt int, blockID, afterBlock string, textOffset int, text string) {
			h.items = slices.Insert(h.items, insertAt, streamActivity{
				kind:       "reasoning",
				blockID:    blockID,
				afterBlock: afterBlock,
				offset:     textOffset,
				text:       text,
			})
		},
	})
}

func TestTurnStreamTextAnchorsAndReset(t *testing.T) {
	var h streamHarness
	h.appendTool("b-030", "late-tool")
	if !h.stream.UsedBlocks() {
		t.Fatal("expected keyed AnchorActivity to enable UsedBlocks")
	}

	h.applyText("", "b-010", "First", false)
	if got := h.items[0].offset; got != len("First") {
		t.Fatalf("expected early tool anchored at %d, got %d", len("First"), got)
	}

	h.applyReasoning("b-020", "Middle thought", false)
	if len(h.items) != 2 || h.items[0].blockID != "b-020" || h.items[1].blockID != "b-030" {
		t.Fatalf("expected sorted block order [b-020 b-030], got %+v", h.items)
	}

	h.applyText("", "b-010", "Expanded first", true)
	if want := len("Expanded first"); h.items[0].offset != want || h.items[1].offset != want {
		t.Fatalf("expected both activities re-anchored to %d, got %+v", want, h.items)
	}

	h.applyText("", "", "Short", true)
	if h.stream.UsedBlocks() {
		t.Fatal("expected unkeyed replace to clear UsedBlocks")
	}
	if h.text != "Short" {
		t.Fatalf("text = %q, want %q", h.text, "Short")
	}
	if h.items[0].offset != len("Short") || h.items[1].offset != len("Short") {
		t.Fatalf("expected offsets clamped to %d, got %+v", len("Short"), h.items)
	}

	h.applyText("", "", "next", false)
	if h.text != "Short\n\nnext" {
		t.Fatalf("text = %q, want %q", h.text, "Short\n\nnext")
	}

	h.stream.Reset()
	if h.stream.UsedBlocks() {
		t.Fatal("expected Reset to clear UsedBlocks")
	}
}

func TestTurnStreamReasoningCoalescingAndReset(t *testing.T) {
	var h streamHarness
	if h.applyReasoning("", "   ", false) {
		t.Fatal("expected blank unkeyed reasoning ignored")
	}
	if !h.applyReasoning("", "Step 1", false) {
		t.Fatal("expected first unkeyed reasoning inserted")
	}
	if !h.applyReasoning("", " more", false) {
		t.Fatal("expected trailing unkeyed reasoning at same offset to coalesce")
	}
	if len(h.items) != 1 || h.items[0].text != "Step 1 more" {
		t.Fatalf("unexpected coalesced reasoning: %+v", h.items)
	}

	h.appendTool("b-010", "tool")
	if !h.applyReasoning("b-010", "Keyed thought", false) {
		t.Fatal("expected keyed reasoning separate from tool with same blockID")
	}
	if h.applyReasoning("b-010", "Keyed thought", true) {
		t.Fatal("expected identical keyed replace to report unchanged")
	}
	if !h.applyReasoning("b-010", "", true) {
		t.Fatal("expected empty keyed replace to delete keyed reasoning")
	}
	if len(h.items) != 2 {
		t.Fatalf("expected 2 items remaining, got %+v", h.items)
	}

	if !h.applyReasoning("", "Final thought", true) {
		t.Fatal("expected unkeyed replace to consolidate reasoning")
	}
	if len(h.items) != 2 || h.items[0].kind != "tool" || h.items[1].text != "Final thought" {
		t.Fatalf("expected tool preserved and single reasoning block, got %+v", h.items)
	}
	if h.applyReasoning("", "Final thought", true) {
		t.Fatal("expected identical unkeyed replace to report unchanged")
	}
	if !h.applyReasoning("", "", true) {
		t.Fatal("expected empty unkeyed replace to clear reasoning")
	}
	if len(h.items) != 1 || h.items[0].kind != "tool" {
		t.Fatalf("expected only tool remaining, got %+v", h.items)
	}
}
