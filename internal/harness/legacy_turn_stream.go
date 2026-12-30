package harness

import "strings"

// TurnStream tracks per-turn text assembly, keyed Content Block ordering,
// Activity Text Anchors, and Reasoning Block reduction across append-only
// deltas and in-place snapshot replacements (such as Pi).
//
// Consumers keep their own Activity slices and tool/status/projection logic,
// wiring TurnStream through lightweight callbacks.
type TurnStream struct {
	textStream TextStream
	textBlocks TextBlocks
	usedBlocks bool
}

// Reset clears all transient text, Content Block, and keyed-mode state (for
// example when a run is steered into a new assistant message or finishes).
func (s *TurnStream) Reset() {
	s.textStream = TextStream{}
	s.textBlocks = nil
	s.usedBlocks = false
}

// UsedBlocks reports whether any keyed Content Block (text or Activity) has
// been observed in this turn.
func (s *TurnStream) UsedBlocks() bool {
	return s.usedBlocks
}

// ApplyText applies an LegacyEventText to current and updates Activity Text Anchors.
//
// On an unkeyed ReplaceBlock (ev.BlockID == "" && ev.ReplaceBlock), keyed state
// is cleared, current is replaced verbatim with ev.Text, and offsets past
// len(ev.Text) are clamped.
//
// Once any keyed Content Block has been seen, text events route through
// TextBlocks and every Activity with a non-empty anchor is re-anchored via
// TextBlocks.EndAt. Otherwise, TextStream.Append preserves paragraph breaks and
// keeps interrupted prose contiguous.
// ApplyTextDelta applies a neutral harness text delta.
func (s *TurnStream) ApplyTextDelta(
	current, textID, blockID, text string,
	replace bool,
	count int,
	activity func(i int) (kind string, anchor string, offset *int),
) string {
	return s.ApplyText(current, LegacyEvent{
		Kind: LegacyEventText, TextID: textID, BlockID: blockID, Text: text, ReplaceBlock: replace,
	}, count, activity)
}

// ApplyReasoningDelta applies a neutral harness reasoning delta.
func (s *TurnStream) ApplyReasoningDelta(textLen int, blockID, text string, replace bool, ops ReasoningOps) bool {
	return s.ApplyReasoning(textLen, LegacyEvent{
		Kind: LegacyEventThinking, BlockID: blockID, Text: text, ReplaceBlock: replace,
	}, ops)
}

func (s *TurnStream) ApplyText(
	current string,
	ev LegacyEvent,
	count int,
	activity func(i int) (kind string, anchor string, offset *int),
) string {
	if ev.Text == "" && !ev.ReplaceBlock {
		return current
	}
	switch {
	case ev.BlockID == "" && ev.ReplaceBlock:
		s.Reset()
		for i := range count {
			_, _, offset := activity(i)
			if *offset > len(ev.Text) {
				*offset = len(ev.Text)
			}
		}
		return ev.Text
	case ev.BlockID != "" || s.usedBlocks:
		s.usedBlocks = true
		next := s.textBlocks.Apply(current, ev)
		for i := range count {
			_, anchor, offset := activity(i)
			if anchor != "" {
				*offset = s.textBlocks.EndAt(anchor)
			}
		}
		return next
	default:
		return s.textStream.Append(current, ev, count, func(i int) (string, *int) {
			kind, _, offset := activity(i)
			return kind, offset
		})
	}
}

// AnchorActivity computes the Text Anchor (afterBlock, textOffset) and sorted
// insertion index for a new Activity with the given provider blockID.
//
// When blockID is non-empty, keyed mode becomes sticky immediately, afterBlock
// is set to blockID, textOffset is positioned at TextBlocks.EndAt(blockID), and
// insertAt points before the first existing Activity whose BlockID sorts
// strictly after blockID so late snapshot corrections preserve provider order.
// When blockID is empty, the Activity appends at count anchored to
// TextBlocks.LastID() (or textLen when no keyed text blocks exist yet).
func (s *TurnStream) AnchorActivity(
	textLen int,
	blockID string,
	count int,
	existingBlockID func(i int) string,
) (afterBlock string, textOffset int, insertAt int) {
	if blockID != "" {
		s.usedBlocks = true
		afterBlock = blockID
		textOffset = s.textBlocks.EndAt(blockID)
		insertAt = count
		for i := range count {
			if existingBlockID(i) > blockID {
				insertAt = i
				break
			}
		}
		return afterBlock, textOffset, insertAt
	}
	afterBlock = s.textBlocks.LastID()
	if afterBlock != "" {
		textOffset = s.textBlocks.EndAt(afterBlock)
	} else {
		textOffset = textLen
	}
	return afterBlock, textOffset, count
}

// ReasoningItem exposes the fields TurnStream.ApplyReasoning inspects for an
// existing Activity entry.
type ReasoningItem struct {
	IsReasoning bool
	BlockID     string
	Text        string
	TextOffset  int
}

// ReasoningOps connects TurnStream.ApplyReasoning to a consumer's Activity slice.
type ReasoningOps struct {
	Count  func() int
	Item   func(i int) ReasoningItem
	Set    func(i int, text string)
	Delete func(i int)
	Insert func(insertAt int, blockID, afterBlock string, textOffset int, text string)
}

// ApplyReasoning reduces an LegacyEventThinking into a consumer's Activity slice and
// reports whether the slice changed.
//
// Rules:
//   - Empty non-replace events are ignored.
//   - Unkeyed ReplaceBlock clears all existing Reasoning Blocks (keeping other
//     Activities in place) and inserts a single replacement block if non-blank.
//   - Keyed events match existing (IsReasoning, BlockID) entries; updates in
//     place (suppressing identical ReplaceBlock writes), deletes on empty
//     ReplaceBlock, and ignores blank text when inserting a new block.
//   - Unkeyed deltas coalesce into the trailing Activity only when it is an
//     unkeyed Reasoning Block at the current textLen; blank new blocks are
//     ignored.
func (s *TurnStream) ApplyReasoning(textLen int, ev LegacyEvent, ops ReasoningOps) bool {
	if ev.Text == "" && !ev.ReplaceBlock {
		return false
	}
	if ev.BlockID == "" && ev.ReplaceBlock {
		count := ops.Count()
		reasoningCount := 0
		singleIdx := -1
		for i := range count {
			if ops.Item(i).IsReasoning {
				reasoningCount++
				singleIdx = i
			}
		}
		if reasoningCount == 0 && strings.TrimSpace(ev.Text) == "" {
			return false
		}
		if reasoningCount == 1 {
			item := ops.Item(singleIdx)
			if item.BlockID == "" && item.Text == ev.Text && strings.TrimSpace(ev.Text) != "" {
				return false
			}
		}
		changed := false
		for i := count - 1; i >= 0; i-- {
			if ops.Item(i).IsReasoning {
				ops.Delete(i)
				changed = true
			}
		}
		if strings.TrimSpace(ev.Text) != "" {
			afterBlock, offset, insertAt := s.AnchorActivity(textLen, "", ops.Count(), func(i int) string {
				return ops.Item(i).BlockID
			})
			ops.Insert(insertAt, "", afterBlock, offset, ev.Text)
			changed = true
		}
		return changed
	}

	count := ops.Count()
	index := -1
	if ev.BlockID != "" {
		for i := range count {
			item := ops.Item(i)
			if item.IsReasoning && item.BlockID == ev.BlockID {
				index = i
				break
			}
		}
	} else if count > 0 {
		last := ops.Item(count - 1)
		if last.IsReasoning && last.BlockID == "" && last.TextOffset == textLen {
			index = count - 1
		}
	}

	if index < 0 {
		if strings.TrimSpace(ev.Text) == "" {
			return false
		}
		afterBlock, offset, insertAt := s.AnchorActivity(textLen, ev.BlockID, count, func(i int) string {
			return ops.Item(i).BlockID
		})
		ops.Insert(insertAt, ev.BlockID, afterBlock, offset, ev.Text)
		return true
	}

	if ev.ReplaceBlock {
		if ev.Text == "" {
			ops.Delete(index)
			return true
		}
		if ops.Item(index).Text == ev.Text {
			return false
		}
		ops.Set(index, ev.Text)
		return true
	}
	if ev.Text == "" {
		return false
	}
	ops.Set(index, ops.Item(index).Text+ev.Text)
	return true
}
