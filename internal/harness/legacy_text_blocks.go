package harness

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TextStream assembles append-only deltas and keeps activity outside interrupted prose.
type TextStream struct {
	lastID string
}

func (s *TextStream) Append(text string, ev LegacyEvent, count int, activity func(int) (string, *int)) string {
	if ev.Text == "" {
		return text
	}
	previousID := s.lastID
	s.lastID = ev.TextID
	if count == 0 || text == "" || strings.HasSuffix(text, "\n") || strings.HasPrefix(ev.Text, "\n") {
		return text + ev.Text
	}

	first := count
	statusOnly := true
	for first > 0 {
		kind, offset := activity(first - 1)
		if *offset != len(text) {
			break
		}
		statusOnly = statusOnly && kind == "status"
		first--
	}
	if first == count || strings.TrimSpace(text) == "" {
		return text + ev.Text
	}

	// A hook or parallel command can arrive between two deltas of one message.
	// Without message IDs, only join a word interrupted by status updates.
	continues := previousID != "" && previousID == ev.TextID
	if previousID == "" && ev.TextID == "" && statusOnly {
		left, _ := utf8.DecodeLastRuneInString(text)
		right, _ := utf8.DecodeRuneInString(ev.Text)
		continues = unicode.IsLetter(left) && unicode.IsLetter(right)
	}
	if !continues {
		return text + "\n\n" + ev.Text
	}

	// Move the whole interruption before the paragraph so the Markdown renderer
	// and saved history both see one uninterrupted span.
	start := max(0, strings.LastIndex(text, "\n\n"))
	if first > 0 {
		_, previous := activity(first - 1)
		start = max(start, *previous)
	}
	for i := first; i < count; i++ {
		_, offset := activity(i)
		*offset = start
	}
	return text + ev.Text
}

type textBlock struct {
	id   string
	text string
	end  int
}

// TextBlocks assembles provider text blocks that can be corrected by a final snapshot.
type TextBlocks []textBlock

func (b *TextBlocks) Apply(current string, ev LegacyEvent) string {
	index, found := slices.BinarySearchFunc(*b, ev.BlockID, compareTextBlockID)
	if !ev.ReplaceBlock && found && index == len(*b)-1 && (*b)[index].text != "" {
		(*b)[index].text += ev.Text
		current += ev.Text
		(*b)[index].end = len(current)
		return current
	}
	if !found {
		*b = slices.Insert(*b, index, textBlock{id: ev.BlockID, text: ev.Text})
	} else if ev.ReplaceBlock {
		(*b)[index].text = ev.Text
	} else {
		(*b)[index].text += ev.Text
	}

	var text strings.Builder
	endsInNewline := false
	for i := range *b {
		block := &(*b)[i]
		if block.text != "" {
			if text.Len() > 0 && !endsInNewline && !strings.HasPrefix(block.text, "\n") {
				text.WriteString("\n\n")
			}
			text.WriteString(block.text)
			endsInNewline = strings.HasSuffix(block.text, "\n")
		}
		block.end = text.Len()
	}
	return text.String()
}

func (b TextBlocks) LastID() string {
	if len(b) == 0 {
		return ""
	}
	return b[len(b)-1].id
}

// EndAt finds the latest text boundary at a content position. A Pi snapshot
// may supply a block after later ones arrived, so use provider position here.
func (b TextBlocks) EndAt(id string) int {
	i, found := slices.BinarySearchFunc(b, id, compareTextBlockID)
	if found {
		return b[i].end
	}
	if i > 0 {
		return b[i-1].end
	}
	return 0
}

func compareTextBlockID(block textBlock, id string) int {
	return strings.Compare(block.id, id)
}

// TextBuffer tracks streamed text or thinking output across both append-only
// deltas (BlockID == "") and keyed snapshot replacements (BlockID != "" or
// ReplaceBlock == true, including empty retry resets).
type TextBuffer struct {
	blocks TextBlocks
	text   string
}

// Apply incorporates ev into the buffer and reports whether the accumulated
// text changed.
func (b *TextBuffer) Apply(ev LegacyEvent) bool {
	if ev.Text == "" && !ev.ReplaceBlock {
		return false
	}
	var next string
	if ev.BlockID == "" && ev.ReplaceBlock {
		// An unkeyed replacement resets the whole buffer instead of leaving
		// stale keyed blocks behind.
		b.blocks = nil
		if ev.Text != "" {
			next = b.blocks.Apply("", ev)
		}
	} else {
		next = b.blocks.Apply(b.text, ev)
	}
	if next == b.text {
		return false
	}
	b.text = next
	return true
}

func (b *TextBuffer) String() string { return b.text }
func (b *TextBuffer) Len() int       { return len(b.text) }

// FinalTextCollector isolates a turn's final assistant reply from pre-tool
// narration ("I will check...") emitted before tool calls in multi-step runs.
// Unattended bot runs (Look-around heartbeats, silent automations) need only
// the post-tool answer so pre-tool commentary never leaks into chat or defeats
// silent-reply detection.
type FinalTextCollector struct {
	all       TextBuffer
	afterTool TextBuffer
	sawTool   bool
}

// Apply processes stream events, resetting the post-tool buffer whenever a tool
// call starts or finishes so only text emitted after the final tool call is kept.
func (c *FinalTextCollector) Apply(ev LegacyEvent) {
	switch ev.Kind {
	case LegacyEventToolStart, LegacyEventToolEnd:
		// Reset on both start and end: providers like Pi can emit a final
		// snapshot for the pre-tool message between proposed tool start and
		// tool_execution_end, and resetting on end discards that stale narration.
		c.sawTool = true
		c.afterTool = TextBuffer{}
	case LegacyEventText:
		c.all.Apply(ev)
		if c.sawTool {
			c.afterTool.Apply(ev)
		}
	}
}

// String returns the trimmed final assistant reply.
func (c *FinalTextCollector) String() string {
	if c.sawTool {
		return strings.TrimSpace(c.afterTool.String())
	}
	return strings.TrimSpace(c.all.String())
}
