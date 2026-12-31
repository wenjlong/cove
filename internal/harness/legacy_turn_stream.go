package harness

// ApplyText applies a LegacyEventText to current and updates Activity Text
// Anchors. Prefer ApplyTextDelta for new callers.
func (s *TurnStream) ApplyText(
	current string,
	ev LegacyEvent,
	count int,
	activity func(i int) (kind string, anchor string, offset *int),
) string {
	return s.ApplyTextDelta(current, ev.TextID, ev.BlockID, ev.Text, ev.ReplaceBlock, count, activity)
}

// ApplyReasoning reduces a LegacyEventThinking into a consumer's Activity slice
// and reports whether the slice changed. Prefer ApplyReasoningDelta for new
// callers.
func (s *TurnStream) ApplyReasoning(textLen int, ev LegacyEvent, ops ReasoningOps) bool {
	return s.ApplyReasoningDelta(textLen, ev.BlockID, ev.Text, ev.ReplaceBlock, ops)
}
