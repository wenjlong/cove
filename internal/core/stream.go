package core

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/harness"
	"cove/internal/harness/compat"
)

func (r *activeRun) appendActivity(m *Message, tool ToolCall) {
	m.timelineRecorded = true
	afterBlock, offset, insertAt := r.stream.AnchorActivity(len(m.Text), tool.blockID, len(m.Tools), func(i int) string {
		return m.Tools[i].blockID
	})
	tool.afterBlock = afterBlock
	tool.TextOffset = offset
	m.Tools = slices.Insert(m.Tools, insertAt, tool)
}

func (r *activeRun) applyText(m *Message, ev harness.TextDelta) {
	m.Text = r.stream.ApplyTextDelta(m.Text, ev.TextID, ev.BlockID, ev.Text, ev.Replace, len(m.Tools), func(i int) (string, string, *int) {
		return m.Tools[i].Kind, m.Tools[i].afterBlock, &m.Tools[i].TextOffset
	})
}

func (r *activeRun) applyReasoning(m *Message, ev harness.ReasoningDelta) bool {
	changed := r.stream.ApplyReasoningDelta(len(m.Text), ev.BlockID, ev.Text, ev.Replace, compat.ReasoningOps{
		Count: func() int { return len(m.Tools) },
		Item: func(i int) compat.ReasoningItem {
			tool := m.Tools[i]
			return compat.ReasoningItem{
				IsReasoning: tool.Kind == "reasoning",
				BlockID:     tool.blockID,
				Text:        tool.Output,
				TextOffset:  tool.TextOffset,
			}
		},
		Set:    func(i int, text string) { m.Tools[i].Output = text },
		Delete: func(i int) { m.Tools = slices.Delete(m.Tools, i, i+1) },
		Insert: func(insertAt int, blockID, afterBlock string, textOffset int, text string) {
			m.timelineRecorded = true
			id := blockID
			if id == "" {
				id = "reasoning-" + randomHex(6)
			}
			m.Tools = slices.Insert(m.Tools, insertAt, ToolCall{
				ID:         id,
				Kind:       "reasoning",
				Output:     text,
				blockID:    blockID,
				afterBlock: afterBlock,
				TextOffset: textOffset,
			})
		},
	})
	if !changed {
		return false
	}
	m.ReasoningSteps = nil
	for _, tool := range m.Tools {
		if tool.Kind == "reasoning" {
			m.ReasoningSteps = append(m.ReasoningSteps, tool.Output)
		}
	}
	m.ReasoningDuration = ""
	if len(m.ReasoningSteps) > 0 {
		seconds := 1
		if !r.startedAt.IsZero() {
			seconds = max(1, int(time.Since(r.startedAt).Seconds()))
		}
		m.ReasoningDuration = fmt.Sprintf("%ds", seconds)
	}
	return true
}

func (r *activeRun) applyTool(m *Message, ev harness.ToolEvent) (ToolCall, bool) {
	index := -1
	if ev.ID != "" {
		index = slices.IndexFunc(m.Tools, func(tool ToolCall) bool { return tool.Kind != "reasoning" && tool.ID == ev.ID })
	} else if ev.Phase != harness.ToolStarted {
		for i := len(m.Tools) - 1; i >= 0; i-- {
			if m.Tools[i].IsRunning {
				index = i
				break
			}
		}
	}
	if index < 0 && ev.Phase == harness.ToolUpdated {
		return ToolCall{}, false
	}

	var tool ToolCall
	if index >= 0 {
		tool = m.Tools[index]
	} else {
		tool = ToolCall{ID: ev.ID, Kind: "file", IsRunning: true, DurationText: "运行中", blockID: ev.BlockID}
		if tool.ID == "" {
			tool.ID = "tool-" + randomHex(6)
		}
	}
	if ev.ParentID != "" {
		tool.ParentID = ev.ParentID
	}
	if ev.HookName != "" {
		tool.HookName = ev.HookName
	}
	if ev.Command != "" {
		tool.Command = ev.Command
	}
	if ev.Action != "" {
		tool.Action = harness.ToolAction(ev.Action)
	}
	if ev.Target != "" {
		tool.Target = ev.Target
	}
	if ev.Summary != "" {
		tool.Summary = ev.Summary
	}
	if index < 0 || ev.Phase == harness.ToolStarted || tool.Label == "" {
		tool.Kind = firstNonEmptyStr(ev.Kind, tool.Kind)
		// Completion can supply only the raw tool name; retain its start label.
		tool.Label = firstNonEmptyStr(ev.Label, ev.Target, ev.Summary, tool.Label, tool.Kind)
	}
	if ev.Output != "" || ev.Images != nil {
		tool.Output = ev.Output
	}
	if ev.Images != nil {
		tool.Images = slices.Clone(ev.Images)
	}
	if ev.ExitCode != nil {
		code := *ev.ExitCode
		tool.ExitCode = &code
	}
	if ev.Meta != "" {
		tool.DurationText = ev.Meta
	}
	if ev.Phase == harness.ToolFinished {
		tool.IsRunning = false
		tool.Failed = ev.Failed || ev.ExitCode != nil && *ev.ExitCode != 0
		if ev.Meta == "" {
			tool.DurationText = "0.2s"
		}
	}
	if index < 0 {
		r.appendActivity(m, tool)
	} else {
		m.Tools[index] = tool
	}
	return tool, true
}

func presentMessage(m *Message) {
	if len(m.QuestionHistory) > 0 {
		m.SavedQuestions = projectSavedQuestions(m.QuestionHistory)
	}
	if len(m.Questions) > 0 {
		m.Questions = slices.Clone(m.Questions)
		for i, q := range m.Questions {
			if q.Async && q.sourceEnd > 0 && q.sourceEnd <= len(m.Text) {
				m.Questions[i].AfterText = strings.TrimLeft(m.Text[q.sourceEnd:], "\r\n")
			}
		}
	}
	m.SetTimelineActivities(slices.Clone(m.Tools), m.timelineRecorded)
	m.Tools = slices.DeleteFunc(slices.Clone(m.Tools), func(tool ToolCall) bool { return tool.Kind == "reasoning" })
}
