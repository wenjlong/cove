package coveui

import (
	"fmt"
	"slices"
	"time"

	"cove/internal/agent"
)

func (m *Message) applyText(ev agent.Event) {
	var items []*ToolCallItem
	if m.Tools != nil {
		items = m.Tools.Items
	}
	m.Text = m.stream.ApplyText(m.Text, ev, len(items), func(i int) (string, string, *int) {
		return items[i].Kind, items[i].afterBlock, &items[i].textOffset
	})
}

func (m *Message) appendActivity(item *ToolCallItem) {
	m.timelineRecorded = true
	afterBlock, offset, insertAt := m.stream.AnchorActivity(len(m.Text), item.blockID, len(m.Tools.Items), func(i int) string {
		return m.Tools.Items[i].blockID
	})
	item.afterBlock = afterBlock
	item.textOffset = offset
	m.Tools.Items = slices.Insert(m.Tools.Items, insertAt, item)
}

func (a *App) applyThinking(th *Thread, msg *Message, ev agent.Event) bool {
	itemCount := func() int {
		if msg.Tools == nil {
			return 0
		}
		return len(msg.Tools.Items)
	}
	changed := msg.stream.ApplyReasoning(len(msg.Text), ev, agent.ReasoningOps{
		Count: itemCount,
		Item: func(i int) agent.ReasoningItem {
			it := msg.Tools.Items[i]
			return agent.ReasoningItem{
				IsReasoning: it.Kind == "reasoning",
				BlockID:     it.blockID,
				Text:        it.Detail,
				TextOffset:  it.textOffset,
			}
		},
		Set:    func(i int, text string) { msg.Tools.Items[i].Detail = text },
		Delete: func(i int) { msg.Tools.Items = slices.Delete(msg.Tools.Items, i, i+1) },
		Insert: func(insertAt int, blockID, afterBlock string, textOffset int, text string) {
			if msg.Tools == nil {
				msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: msg.ThinkingLive}
			}
			msg.timelineRecorded = true
			id := blockID
			label := ""
			if id == "" {
				id = a.nextID("rs")
				label = "Reasoning"
			}
			msg.Tools.Items = slices.Insert(msg.Tools.Items, insertAt, &ToolCallItem{
				ID:         id,
				Kind:       "reasoning",
				Label:      label,
				Detail:     text,
				blockID:    blockID,
				afterBlock: afterBlock,
				textOffset: textOffset,
			})
		},
	})
	if !changed {
		return false
	}
	if msg.Reasoning == nil {
		msg.Reasoning = &ReasoningBlock{ID: a.nextID("rs"), Duration: "1s"}
	}
	msg.Reasoning.Steps = msg.Reasoning.Steps[:0]
	if msg.Tools != nil {
		for _, item := range msg.Tools.Items {
			if item.Kind == "reasoning" {
				msg.Reasoning.Steps = append(msg.Reasoning.Steps, item.Detail)
			}
		}
	}
	if len(msg.Reasoning.Steps) == 0 {
		msg.Reasoning = nil
	} else if !th.StartedAt.IsZero() {
		msg.Reasoning.Duration = fmt.Sprintf("%ds", max(1, int(time.Since(th.StartedAt).Seconds())))
	}
	return true
}

// A collapsed worker must not hide failures, interruptions or orphaned
// commands from partial transcripts.
func (m *Message) topLevelTools(items []*ToolCallItem) []*ToolCallItem {
	if m.Tools == nil || !slices.ContainsFunc(items, func(item *ToolCallItem) bool { return item.ParentID != "" }) {
		return items
	}
	// A parent can be in an earlier group when prose separates the calls.
	var workers map[string]bool
	for _, item := range m.Tools.Items {
		if item.ParentID == "" && item.Kind == "subagent" && item.ID != "" {
			if workers == nil {
				workers = make(map[string]bool)
			}
			workers[item.ID] = true
		}
	}
	if workers == nil {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(item *ToolCallItem) bool { return workers[item.ParentID] && !item.Failed && item.Meta != "stopped" })
}

func (m *Message) workerTools(parent *ToolCallItem) []*ToolCallItem {
	if m.Tools == nil || parent.Kind != "subagent" || parent.ID == "" || parent.ParentID != "" {
		return nil
	}
	var out []*ToolCallItem
	for _, item := range m.Tools.Items {
		if item.ParentID == parent.ID && !item.Failed && item.Meta != "stopped" {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) addStatusItem(msg *Message, label, detail string) {
	if msg.Tools == nil {
		msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: msg.ThinkingLive}
	}
	msg.appendActivity(&ToolCallItem{ID: a.nextID("st"), Kind: "status", Label: label, Detail: detail})
	updateToolGroupLabel(msg.Tools)
}

func (a *App) updateStatus(m *Message, ev agent.Event) {
	label := a.tf(ev.StatusKey, ev.StatusArgs)
	switch ev.StatusKey {
	case "pi.status.retry", "chat.retrying", "chat.rateRetry", "chat.retryDelay":
		if m.retry == nil {
			a.addStatusItem(m, label, ev.ToolDetail)
			m.retry = m.Tools.Items[len(m.Tools.Items)-1]
		}
		m.retry.Label, m.retry.Detail, m.retry.Running = label, ev.ToolDetail, true
		m.retryNeedsResult = ev.StatusKey == "pi.status.retry"
		updateToolGroupLabel(m.Tools)
	case "pi.status.retryRecovered", "pi.status.retryFailed":
		if m.retry != nil {
			m.retry.Detail = ev.ToolDetail
			a.settleRetry(m, label, ev.StatusKey == "pi.status.retryFailed")
			return
		}
		a.addStatusItem(m, label, ev.ToolDetail)
	default:
		a.addStatusItem(m, label, ev.ToolDetail)
	}
}

func (a *App) settleRetry(m *Message, label string, failed bool) {
	m.retry.Label, m.retry.Failed, m.retry.Running, m.retry.Open = label, failed, false, false
	m.retry = nil
	m.retryNeedsResult = false
	updateToolGroupLabel(m.Tools)
}
