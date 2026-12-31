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

// AppendDelta appends delta to text, preserving paragraph breaks across
// interruptions and shifting status/same-message activity anchors before the
// interrupted paragraph so prose stays contiguous.
func (s *TextStream) AppendDelta(text, textID, delta string, count int, activity func(int) (string, *int)) string {
	if delta == "" {
		return text
	}
	previousID := s.lastID
	s.lastID = textID
	if count == 0 || text == "" || strings.HasSuffix(text, "\n") || strings.HasPrefix(delta, "\n") {
		return text + delta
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
		return text + delta
	}

	// A hook or parallel command can arrive between two deltas of one message.
	// Without message IDs, only join a word interrupted by status updates.
	continues := previousID != "" && previousID == textID
	if previousID == "" && textID == "" && statusOnly {
		left, _ := utf8.DecodeLastRuneInString(text)
		right, _ := utf8.DecodeRuneInString(delta)
		continues = unicode.IsLetter(left) && unicode.IsLetter(right)
	}
	if !continues {
		return text + "\n\n" + delta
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
	return text + delta
}

type textBlock struct {
	id   string
	text string
	end  int
}

// TextBlocks assembles provider text blocks that can be corrected by a final snapshot.
type TextBlocks []textBlock

// ApplyDelta appends or replaces the keyed block identified by blockID and
// returns the reassembled text while updating each block's end boundary.
func (b *TextBlocks) ApplyDelta(current, blockID, delta string, replace bool) string {
	index, found := slices.BinarySearchFunc(*b, blockID, compareTextBlockID)
	if !replace && found && index == len(*b)-1 && (*b)[index].text != "" {
		(*b)[index].text += delta
		current += delta
		(*b)[index].end = len(current)
		return current
	}
	if !found {
		*b = slices.Insert(*b, index, textBlock{id: blockID, text: delta})
	} else if replace {
		(*b)[index].text = delta
	} else {
		(*b)[index].text += delta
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
// deltas (blockID == "") and keyed snapshot replacements (blockID != "" or
// replace == true, including empty retry resets).
type TextBuffer struct {
	blocks TextBlocks
	text   string
}

// ApplyDelta incorporates a text delta or snapshot replacement into the buffer
// and reports whether the accumulated text changed.
func (b *TextBuffer) ApplyDelta(blockID, text string, replace bool) bool {
	if text == "" && !replace {
		return false
	}
	var next string
	if blockID == "" && replace {
		// An unkeyed replacement resets the whole buffer instead of leaving
		// stale keyed blocks behind.
		b.blocks = nil
		if text != "" {
			next = b.blocks.ApplyDelta("", "", text, true)
		}
	} else {
		next = b.blocks.ApplyDelta(b.text, blockID, text, replace)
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

// OnToolStart resets the post-tool buffer when a tool call begins.
func (c *FinalTextCollector) OnToolStart() {
	c.resetAfterTool()
}

// OnToolEnd resets the post-tool buffer when a tool call finishes. Providers
// like Pi can emit a final snapshot for the pre-tool message between proposed
// tool start and tool_execution_end, so resetting on end discards that stale
// narration.
func (c *FinalTextCollector) OnToolEnd() {
	c.resetAfterTool()
}

func (c *FinalTextCollector) resetAfterTool() {
	c.sawTool = true
	c.afterTool = TextBuffer{}
}

// ApplyText incorporates an assistant text delta or snapshot replacement.
func (c *FinalTextCollector) ApplyText(blockID, text string, replace bool) {
	c.all.ApplyDelta(blockID, text, replace)
	if c.sawTool {
		c.afterTool.ApplyDelta(blockID, text, replace)
	}
}

// String returns the trimmed final assistant reply.
func (c *FinalTextCollector) String() string {
	if c.sawTool {
		return strings.TrimSpace(c.afterTool.String())
	}
	return strings.TrimSpace(c.all.String())
}
