package agent

import "testing"

func TestTextBufferDeltasAndReplaceBlock(t *testing.T) {
	t.Run("plain-deltas", func(t *testing.T) {
		var buf TextBuffer
		if buf.ApplyDelta("", "", false) {
			t.Fatal("empty non-replace delta should not report change")
		}
		if !buf.ApplyDelta("", "Hello", false) {
			t.Fatal("expected change on first delta")
		}
		if !buf.ApplyDelta("", " world", false) {
			t.Fatal("expected change on second delta")
		}
		if got := buf.String(); got != "Hello world" || buf.Len() != len("Hello world") {
			t.Fatalf("got %q (len %d)", got, buf.Len())
		}
		if !buf.ApplyDelta("", "", true) {
			t.Fatal("unkeyed empty replace should clear buffer")
		}
		if buf.String() != "" {
			t.Fatalf("expected empty buffer after unkeyed clear, got %q", buf.String())
		}
	})

	t.Run("keyed-replace-and-retry-clear", func(t *testing.T) {
		var buf TextBuffer
		buf.ApplyDelta("b-001", "draft ", false)
		buf.ApplyDelta("b-001", "text", false)
		if got := buf.String(); got != "draft text" {
			t.Fatalf("after deltas = %q", got)
		}
		// Snapshot correction replaces the block instead of concatenating.
		if !buf.ApplyDelta("b-001", "final text", true) {
			t.Fatal("expected snapshot correction to report change")
		}
		if got := buf.String(); got != "final text" {
			t.Fatalf("after snapshot replace = %q", got)
		}
		// Retry clears partial text with replace: true, text: "".
		if !buf.ApplyDelta("b-001", "", true) {
			t.Fatal("expected empty replace to clear text")
		}
		if got := buf.String(); got != "" {
			t.Fatalf("after retry clear = %q, want empty", got)
		}
		// New block after retry plus earlier out-of-order block correction.
		buf.ApplyDelta("b-003", "Second paragraph.", false)
		buf.ApplyDelta("b-002", "First paragraph.", true)
		if got := buf.String(); got != "First paragraph.\n\nSecond paragraph." {
			t.Fatalf("after ordered blocks = %q", got)
		}
	})
}

func TestFinalTextCollector(t *testing.T) {
	t.Run("no-tools-preserves-full-reply", func(t *testing.T) {
		var c FinalTextCollector
		c.ApplyText("", "All clear", false)
		c.ApplyText("", ".", false)
		if got := c.String(); got != "All clear." {
			t.Fatalf("got %q, want %q", got, "All clear.")
		}
	})

	t.Run("drops-pre-tool-narration-before-ok", func(t *testing.T) {
		var c FinalTextCollector
		c.ApplyText("", "I will verify pending items first.", false)
		c.OnToolStart()
		c.OnToolEnd()
		c.ApplyText("", "OK", false)
		if got := c.String(); got != "OK" {
			t.Fatalf("got %q, want %q", got, "OK")
		}
	})

	t.Run("drops-pre-tool-narration-when-post-tool-is-empty", func(t *testing.T) {
		var c FinalTextCollector
		c.ApplyText("", "Checking inbox with verify workflow.", false)
		c.OnToolStart()
		c.OnToolEnd()
		if got := c.String(); got != "" {
			t.Fatalf("got %q, want empty string", got)
		}
	})

	t.Run("multi-round-tools-keeps-only-final-segment", func(t *testing.T) {
		var c FinalTextCollector
		c.ApplyText("", "Step 1 narration", false)
		c.OnToolStart()
		c.OnToolEnd()
		c.ApplyText("", "Step 2 narration", false)
		c.OnToolStart()
		c.OnToolEnd()
		c.ApplyText("", "Found 1 urgent alert.", false)
		if got := c.String(); got != "Found 1 urgent alert." {
			t.Fatalf("got %q, want %q", got, "Found 1 urgent alert.")
		}
	})

	t.Run("pi-keyed-message-end-before-tool-end", func(t *testing.T) {
		var c FinalTextCollector
		c.ApplyText("pi-1-0", "Checking...", false)
		c.OnToolStart()
		c.ApplyText("pi-1-0", "Checking items...", true)
		c.OnToolEnd()
		c.ApplyText("pi-2-0", "NO_REPLY", true)
		if got := c.String(); got != "NO_REPLY" {
			t.Fatalf("got %q, want %q", got, "NO_REPLY")
		}
	})
}
