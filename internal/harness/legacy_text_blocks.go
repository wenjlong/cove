package harness

// Append incorporates ev into text using the legacy event wrapper.
// Prefer AppendDelta for new callers.
func (s *TextStream) Append(text string, ev LegacyEvent, count int, activity func(int) (string, *int)) string {
	return s.AppendDelta(text, ev.TextID, ev.Text, count, activity)
}

// Apply incorporates ev into b using the legacy event wrapper.
// Prefer ApplyDelta for new callers.
func (b *TextBlocks) Apply(current string, ev LegacyEvent) string {
	return b.ApplyDelta(current, ev.BlockID, ev.Text, ev.ReplaceBlock)
}

// Apply incorporates ev into the buffer and reports whether the accumulated
// text changed. Prefer ApplyDelta for new callers.
func (b *TextBuffer) Apply(ev LegacyEvent) bool {
	return b.ApplyDelta(ev.BlockID, ev.Text, ev.ReplaceBlock)
}

// Apply processes legacy stream events, resetting the post-tool buffer whenever
// a tool call starts or finishes. Prefer OnToolStart, OnToolEnd, and ApplyText
// for new callers.
func (c *FinalTextCollector) Apply(ev LegacyEvent) {
	switch ev.Kind {
	case LegacyEventToolStart:
		c.OnToolStart()
	case LegacyEventToolEnd:
		c.OnToolEnd()
	case LegacyEventText:
		c.ApplyText(ev.BlockID, ev.Text, ev.ReplaceBlock)
	}
}
