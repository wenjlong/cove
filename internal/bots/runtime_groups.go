package bots

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// AppendGroupMessage appends a message to a BotGroup and persists registry.json.
func (m *Manager) AppendGroupMessage(groupID string, msg BotMessage) (BotMessage, error) {
	if err := m.beginEdit(); err != nil {
		return BotMessage{}, err
	}
	idx := -1
	for i := range m.groups {
		if m.groups[i].ID == groupID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.endEdit()
		return BotMessage{}, errors.New("group not found")
	}
	if msg.ID == "" {
		msg.ID = "gmsg-" + newID()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	m.groups[idx].Messages = append(m.groups[idx].Messages, msg)
	m.groups[idx].UpdatedAt = msg.CreatedAt
	err := m.saveGroupsLocked()
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return msg, err
}

// UpdateGroupMessage mutates a streamed message inside a BotGroup.
func (m *Manager) UpdateGroupMessage(groupID, msgID string, mutate func(*BotMessage), persist bool) error {
	if persist {
		if err := m.beginEdit(); err != nil {
			return err
		}
	} else {
		m.mu.Lock()
	}
	found := false
	for gi := range m.groups {
		if m.groups[gi].ID != groupID {
			continue
		}
		for mi := range m.groups[gi].Messages {
			if m.groups[gi].Messages[mi].ID == msgID {
				mutate(&m.groups[gi].Messages[mi])
				m.groups[gi].UpdatedAt = time.Now().UTC()
				found = true
				break
			}
		}
		break
	}
	if !found {
		m.endEdit()
		return errors.New("group message not found")
	}
	var err error
	if persist {
		err = m.saveGroupsLocked()
	}
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// ExtractMentionedBots returns the non-paused member bots explicitly addressed
// in text via @all / @全体 / @全体成员 / @everyone or @<Name> / @<Slug>.
func ExtractMentionedBots(members []*Bot, text string) ([]*Bot, bool) {
	lower := strings.ToLower(text)
	allTokens := []string{"@all", "@everyone", "@全体成员", "@全体"}
	for _, tok := range allTokens {
		if idx := strings.Index(lower, tok); idx >= 0 {
			end := idx + len(tok)
			if end == len(lower) || lower[end] == ' ' || lower[end] == '\t' || lower[end] == '\n' || lower[end] == ',' || lower[end] == ':' {
				var active []*Bot
				for _, b := range members {
					if b != nil && !b.Paused {
						active = append(active, b)
					}
				}
				return active, true
			}
			// Also match CJK punctuation directly following @全体 / @全体成员.
			if strings.HasPrefix(lower[end:], "，") || strings.HasPrefix(lower[end:], "：") {
				var active []*Bot
				for _, b := range members {
					if b != nil && !b.Paused {
						active = append(active, b)
					}
				}
				return active, true
			}
		}
	}
	var out []*Bot
	seen := make(map[string]bool, len(members))
	for _, b := range members {
		if b == nil || b.Paused || seen[b.ID] {
			continue
		}
		nameMatch := strings.TrimSpace(b.Name) != "" && strings.Contains(lower, "@"+strings.ToLower(b.Name))
		slugMatch := strings.TrimSpace(b.Slug) != "" && strings.Contains(lower, "@"+strings.ToLower(b.Slug))
		if nameMatch || slugMatch {
			seen[b.ID] = true
			out = append(out, b)
		}
	}
	return out, false
}

// ResolveGroupResponders returns the bots that should respond to text in groupID.
func (m *Manager) ResolveGroupResponders(groupID, text string) []*Bot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var g *BotGroup
	for i := range m.groups {
		if m.groups[i].ID == groupID {
			g = &m.groups[i]
			break
		}
	}
	if g == nil {
		return nil
	}
	var members []*Bot
	for _, mid := range g.MemberBotIDs {
		if b := m.findBotLocked(mid); b != nil {
			members = append(members, b)
		}
	}
	responders, _ := ExtractMentionedBots(members, text)
	if len(responders) == 0 && len(g.MemberBotIDs) > 0 {
		targetID := g.MemberBotIDs[0]
		if g.ReplyMode != "" && g.ReplyMode != "mention" {
			targetID = g.ReplyMode
		}
		if b := m.findBotLocked(targetID); b != nil && !b.Paused {
			responders = append(responders, b)
		}
	}
	return responders
}

// CreateGroup creates a multi-bot collaborative room persisted in registry.json.
func (m *Manager) CreateGroup(name string, memberBotIDs []string, replyMode string) (BotGroup, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Bot Group"
	}
	if replyMode == "" {
		replyMode = "mention"
	}
	now := time.Now().UTC()
	grp := BotGroup{
		ID:           "grp-" + newID()[:6],
		Name:         name,
		MemberBotIDs: slices.Clone(memberBotIDs),
		ReplyMode:    replyMode,
		CreatedAt:    now,
		UpdatedAt:    now,
		Messages: []BotMessage{
			{
				ID:        "gmsg-" + newID(),
				Kind:      "assistant",
				BotID:     firstOrEmpty(memberBotIDs),
				Text:      fmt.Sprintf("Group **#%s** is ready. Mention `@BotName` to route tasks or coordinate across bots.", name),
				CreatedAt: now,
			},
		},
	}
	if err := m.beginEdit(); err != nil {
		return BotGroup{}, err
	}
	m.groups = append(m.groups, grp)
	err := m.saveGroupsLocked()
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return grp, err
}

// RouteGroupMessage resolves which member bots should answer a group message
// based on @mentions or coordinator replyMode, appends user + responder messages,
// and persists the group.
func (m *Manager) RouteGroupMessage(groupID, senderName, text string) ([]string, error) {
	_, responderIDs, err := m.RouteGroupMessageWithAttachments(groupID, senderName, text, nil)
	return responderIDs, err
}

// RouteGroupMessageWithAttachments is RouteGroupMessage with optional persisted
// attachment paths on the appended user message. Empty text is permitted when
// at least one attachment is attached.
func (m *Manager) RouteGroupMessageWithAttachments(groupID, senderName, text string, attachments []string) (BotMessage, []string, error) {
	text = strings.TrimSpace(text)
	if text == "" && len(attachments) == 0 {
		return BotMessage{}, nil, errors.New("empty group message")
	}
	if err := m.beginEdit(); err != nil {
		return BotMessage{}, nil, err
	}
	idx := -1
	for i := range m.groups {
		if m.groups[i].ID == groupID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.endEdit()
		return BotMessage{}, nil, errors.New("group not found")
	}
	g := &m.groups[idx]
	now := time.Now().UTC()
	userMsg := BotMessage{
		ID:          "gu-" + newID(),
		Kind:        "user",
		Sender:      senderName,
		Text:        text,
		Attachments: slices.Clone(attachments),
		CreatedAt:   now,
	}
	g.Messages = append(g.Messages, userMsg)

	var members []*Bot
	for _, mid := range g.MemberBotIDs {
		if b := m.findBotLocked(mid); b != nil {
			members = append(members, b)
		}
	}
	responders, _ := ExtractMentionedBots(members, text)
	if len(responders) == 0 && len(g.MemberBotIDs) > 0 {
		targetID := g.MemberBotIDs[0]
		if g.ReplyMode != "" && g.ReplyMode != "mention" {
			targetID = g.ReplyMode
		}
		if b := m.findBotLocked(targetID); b != nil && !b.Paused {
			responders = append(responders, b)
		}
	}

	var responderIDs []string
	for _, b := range responders {
		responderIDs = append(responderIDs, b.ID)
		g.Messages = append(g.Messages, BotMessage{
			ID:        "ga-" + newID(),
			Kind:      "assistant",
			BotID:     b.ID,
			Text:      fmt.Sprintf("Acknowledged by **%s** (%s) — taking my part in #%s.", b.Name, b.Provider, g.Name),
			CreatedAt: time.Now().UTC(),
		})
	}
	g.UpdatedAt = time.Now().UTC()
	err := m.saveGroupsLocked()
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return userMsg, responderIDs, err
}

// SetGroupReplyMode switches a group between "mention" and a coordinator bot ID.
func (m *Manager) SetGroupReplyMode(groupID, mode string) error {
	if err := m.beginEdit(); err != nil {
		return err
	}
	for i := range m.groups {
		if m.groups[i].ID == groupID {
			m.groups[i].ReplyMode = mode
			err := m.saveGroupsLocked()
			m.endEdit()
			if err == nil {
				m.notifyChange()
			}
			return err
		}
	}
	m.endEdit()
	return errors.New("group not found")
}

// DeleteGroup deletes a multi-bot group from registry.json without deleting its member bots.
func (m *Manager) DeleteGroup(groupID string) error {
	if err := m.beginEdit(); err != nil {
		return err
	}
	idx := -1
	for i := range m.groups {
		if m.groups[i].ID == groupID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.endEdit()
		return errors.New("group not found")
	}
	m.groups = slices.Delete(m.groups, idx, idx+1)
	err := m.saveGroupsLocked()
	m.endEdit()
	if err != nil {
		return err
	}
	m.notifyChange()
	return nil
}
