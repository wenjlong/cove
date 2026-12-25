package core

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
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

func (r *activeRun) applyText(m *Message, ev agent.Event) {
	m.Text = r.stream.ApplyText(m.Text, ev, len(m.Tools), func(i int) (string, string, *int) {
		return m.Tools[i].Kind, m.Tools[i].afterBlock, &m.Tools[i].TextOffset
	})
}

func (r *activeRun) applyReasoning(m *Message, ev agent.Event) bool {
	changed := r.stream.ApplyReasoning(len(m.Text), ev, agent.ReasoningOps{
		Count: func() int { return len(m.Tools) },
		Item: func(i int) agent.ReasoningItem {
			tool := m.Tools[i]
			return agent.ReasoningItem{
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

func (r *activeRun) applyTool(m *Message, ev agent.Event) (ToolCall, bool) {
	index := -1
	if ev.ToolID != "" {
		index = slices.IndexFunc(m.Tools, func(tool ToolCall) bool { return tool.Kind != "reasoning" && tool.ID == ev.ToolID })
	} else if ev.Kind != agent.EventToolStart {
		for i := len(m.Tools) - 1; i >= 0; i-- {
			if m.Tools[i].IsRunning {
				index = i
				break
			}
		}
	}
	if index < 0 && ev.Kind == agent.EventToolUpdate {
		return ToolCall{}, false
	}

	var tool ToolCall
	if index >= 0 {
		tool = m.Tools[index]
	} else {
		tool = ToolCall{ID: ev.ToolID, Kind: "file", IsRunning: true, DurationText: "运行中", blockID: ev.BlockID}
		if tool.ID == "" {
			tool.ID = "tool-" + randomHex(6)
		}
	}
	if ev.ToolParentID != "" {
		tool.ParentID = ev.ToolParentID
	}
	if ev.ToolHookName != "" {
		tool.HookName = ev.ToolHookName
	}
	if ev.ToolCommand != "" {
		tool.Command = ev.ToolCommand
	}
	if ev.ToolAction != "" {
		tool.Action = ev.ToolAction
	}
	if index < 0 || ev.Kind == agent.EventToolStart || tool.Label == "" {
		tool.Kind = firstNonEmptyStr(ev.ToolKind, tool.Kind)
		// Completion can supply only the raw tool name; retain its start label.
		tool.Label = firstNonEmptyStr(ev.ToolLabel, ev.ToolTarget, ev.ToolSummary, tool.Label, tool.Kind)
	}
	if ev.ToolDetail != "" || ev.ToolImages != nil {
		tool.Output = ev.ToolDetail
	}
	if ev.ToolMeta != "" {
		tool.DurationText = ev.ToolMeta
	}
	if ev.Kind == agent.EventToolEnd {
		tool.IsRunning = false
		tool.Failed = ev.ToolError || ev.ToolExitCode != nil && *ev.ToolExitCode != 0
		if ev.ToolMeta == "" {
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
