package coveui

import (
	"slices"
)

func (m *Message) appendActivity(item *ToolCallItem) {
	m.timelineRecorded = true
	afterBlock, offset, insertAt := m.stream.AnchorActivity(len(m.Text), item.blockID, len(m.Tools.Items), func(i int) string {
		return m.Tools.Items[i].blockID
	})
	item.afterBlock = afterBlock
	item.textOffset = offset
	m.Tools.Items = slices.Insert(m.Tools.Items, insertAt, item)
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
