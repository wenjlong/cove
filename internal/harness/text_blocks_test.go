package harness

import "testing"

func TestTextStreamAppendDelta(t *testing.T) {
	t.Run("continues-word-across-status-and-shifts-anchor", func(t *testing.T) {
		var s TextStream
		offset := len("Hello wor")
		text := s.AppendDelta("Hello wor", "", "ld", 1, func(int) (string, *int) {
			return "status", &offset
		})
		if text != "Hello world" {
			t.Fatalf("text = %q, want %q", text, "Hello world")
		}
		if offset != 0 {
			t.Fatalf("expected status offset shifted to paragraph start 0, got %d", offset)
		}
	})

	t.Run("separates-paragraph-on-tool-interruption-without-matching-id", func(t *testing.T) {
		var s TextStream
		offset := len("First")
		text := s.AppendDelta("First", "msg-1", "Second", 1, func(int) (string, *int) {
			return "tool", &offset
		})
		if text != "First\n\nSecond" {
			t.Fatalf("text = %q, want %q", text, "First\n\nSecond")
		}
	})

	t.Run("joins-same-text-id-and-moves-interruption-before-paragraph", func(t *testing.T) {
		var s TextStream
		_ = s.AppendDelta("Intro", "msg-1", " text", 0, nil)
		offset := len("Intro text")
		text := s.AppendDelta("Intro text", "msg-1", " more", 1, func(int) (string, *int) {
			return "tool", &offset
		})
		if text != "Intro text more" {
			t.Fatalf("text = %q, want %q", text, "Intro text more")
		}
		if offset != 0 {
			t.Fatalf("expected interruption moved to 0, got %d", offset)
		}
	})

	t.Run("respects-previous-paragraph-and-activity-boundary", func(t *testing.T) {
		var s TextStream
		base := "Para 1\n\nPara 2"
		_ = s.AppendDelta("Para 1\n\n", "msg-2", "Para 2", 0, nil)
		prevOffset := len("Para 1\n\n") + 2
		curOffset := len(base)
		text := s.AppendDelta(base, "msg-2", " tail", 2, func(i int) (string, *int) {
			if i == 0 {
				return "tool", &prevOffset
			}
			return "status", &curOffset
		})
		if text != "Para 1\n\nPara 2 tail" {
			t.Fatalf("text = %q, want %q", text, "Para 1\n\nPara 2 tail")
		}
		if curOffset != prevOffset {
			t.Fatalf("expected curOffset clamped to prevOffset %d, got %d", prevOffset, curOffset)
		}
	})
}

func TestTextBlocksApplyDeltaOrderingAndReplacement(t *testing.T) {
	var blocks TextBlocks
	text := blocks.ApplyDelta("", "b-020", "Second", false)
	text = blocks.ApplyDelta(text, "b-010", "First", true)
	if text != "First\n\nSecond" {
		t.Fatalf("text = %q, want %q", text, "First\n\nSecond")
	}
	if blocks.LastID() != "b-020" {
		t.Fatalf("LastID() = %q, want %q", blocks.LastID(), "b-020")
	}
	if got := blocks.EndAt("b-010"); got != len("First") {
		t.Fatalf("EndAt(b-010) = %d, want %d", got, len("First"))
	}
	if got := blocks.EndAt("b-015"); got != len("First") {
		t.Fatalf("EndAt(b-015) = %d, want %d", got, len("First"))
	}
	if got := blocks.EndAt("b-001"); got != 0 {
		t.Fatalf("EndAt(b-001) = %d, want 0", got)
	}

	// In-place replacement of an earlier block shifts later boundaries.
	text = blocks.ApplyDelta(text, "b-010", "Updated first", true)
	if text != "Updated first\n\nSecond" {
		t.Fatalf("after replace text = %q", text)
	}
	if got := blocks.EndAt("b-020"); got != len(text) {
		t.Fatalf("EndAt(b-020) = %d, want %d", got, len(text))
	}

	// Append fast path on trailing non-empty block.
	text = blocks.ApplyDelta(text, "b-020", "!", false)
	if text != "Updated first\n\nSecond!" {
		t.Fatalf("after append text = %q", text)
	}
}

func TestTextBufferApplyDelta(t *testing.T) {
	var buf TextBuffer
	if buf.ApplyDelta("", "", false) {
		t.Fatal("empty non-replace delta should report unchanged")
	}
	if !buf.ApplyDelta("", "Hello", false) || !buf.ApplyDelta("", " world", false) {
		t.Fatal("expected deltas to report change")
	}
	if buf.String() != "Hello world" || buf.Len() != len("Hello world") {
		t.Fatalf("got %q (len %d)", buf.String(), buf.Len())
	}
	if !buf.ApplyDelta("b-010", "keyed", true) {
		t.Fatal("expected keyed replace to report change")
	}
	if buf.ApplyDelta("b-010", "keyed", true) {
		t.Fatal("expected identical keyed replace to report unchanged")
	}
	if !buf.ApplyDelta("", "", true) || buf.String() != "" {
		t.Fatalf("expected unkeyed empty replace to clear buffer, got %q", buf.String())
	}
	// Verify stale keyed blocks were discarded by unkeyed reset.
	if !buf.ApplyDelta("", "fresh", true) || buf.String() != "fresh" {
		t.Fatalf("expected fresh text after reset, got %q", buf.String())
	}
}

func TestFinalTextCollectorNeutralAPI(t *testing.T) {
	t.Run("no-tools-keeps-all-text", func(t *testing.T) {
		var c FinalTextCollector
		c.ApplyText("", "All clear", false)
		c.ApplyText("", ".", false)
		if got := c.String(); got != "All clear." {
			t.Fatalf("got %q, want %q", got, "All clear.")
		}
	})

	t.Run("resets-on-tool-start-and-end", func(t *testing.T) {
		var c FinalTextCollector
		c.ApplyText("b-010", "Checking...", false)
		c.OnToolStart()
		c.ApplyText("b-010", "Checking items...", true)
		if got := c.String(); got != "Checking items..." {
			t.Fatalf("before tool end got %q", got)
		}
		c.OnToolEnd()
		if got := c.String(); got != "" {
			t.Fatalf("after tool end with no post-tool text got %q, want empty", got)
		}
		c.ApplyText("b-020", "  Done  ", true)
		if got := c.String(); got != "Done" {
			t.Fatalf("got %q, want %q", got, "Done")
		}
	})
}
