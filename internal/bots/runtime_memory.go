package bots

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// MemoryEntries returns a snapshot for readers that outlive the manager lock.
func (m *Manager) MemoryEntries(botID string) []MemoryEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if b := m.findBotLocked(botID); b != nil {
		return slices.Clone(b.Memories)
	}
	return nil
}

// AddMemory prepends a dated fact to MEMORY.md.
func (m *Manager) AddMemory(botID, fact string) (MemoryEntry, error) {
	fact = strings.TrimSpace(fact)
	if fact == "" {
		return MemoryEntry{}, errors.New("empty memory fact")
	}
	entry := MemoryEntry{
		ID:   "mem-" + newID(),
		Date: time.Now().Format("2006-01-02"),
		Fact: fact,
	}
	err := m.changeMemory(botID, func(entries []MemoryEntry) ([]MemoryEntry, error) {
		return append([]MemoryEntry{entry}, entries...), nil
	})
	if err != nil {
		return MemoryEntry{}, err
	}
	return entry, nil
}

// UpdateMemory preserves the original date and position of a dated bullet.
func (m *Manager) UpdateMemory(botID, memID, fact string) error {
	fact = strings.TrimSpace(fact)
	if fact == "" {
		return errors.New("empty memory fact")
	}
	return m.changeMemory(botID, func(entries []MemoryEntry) ([]MemoryEntry, error) {
		for i, entry := range entries {
			if entry.ID == memID {
				entries = slices.Clone(entries)
				entries[i].Fact = fact
				return entries, nil
			}
		}
		return nil, errors.New("memory not found")
	})
}

// ForgetMemory removes one fact from MEMORY.md by ID.
func (m *Manager) ForgetMemory(botID, memID string) error {
	return m.changeMemory(botID, func(entries []MemoryEntry) ([]MemoryEntry, error) {
		return slices.DeleteFunc(slices.Clone(entries), func(e MemoryEntry) bool { return e.ID == memID }), nil
	})
}

func (m *Manager) changeMemory(botID string, change func([]MemoryEntry) ([]MemoryEntry, error)) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	// Publish the new list only after the atomic file replacement succeeds.
	entries, err := change(bot.Memories)
	if err == nil {
		err = m.store.SaveBotMemory(&Bot{Slug: bot.Slug, Name: bot.Name, Memories: entries})
	}
	if err == nil {
		bot.Memories = entries
	}
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// ForgetMemoryByFact removes memory entries matching an exact ID or case-insensitive
// fact substring, matching `cove bot memory forget --fact "..."`.
func (m *Manager) ForgetMemoryByFact(botID, factOrID string) (int, error) {
	needle := strings.TrimSpace(factOrID)
	if needle == "" {
		return 0, errors.New("fact or memory id is required")
	}
	needleLower := strings.ToLower(needle)
	if err := m.beginEdit(botID); err != nil {
		return 0, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return 0, errors.New("bot not found")
	}
	before := len(bot.Memories)
	bot.Memories = slices.DeleteFunc(bot.Memories, func(e MemoryEntry) bool {
		if e.ID == needle {
			return true
		}
		return strings.Contains(strings.ToLower(e.Fact), needleLower)
	})
	removed := before - len(bot.Memories)
	var err error
	if removed > 0 {
		err = m.store.SaveBotMemory(bot)
	}
	m.endEdit()
	if err == nil && removed > 0 {
		m.notifyChange()
	}
	return removed, err
}

// TidyUpBotMemory deduplicates & semantically consolidates MEMORY.md and writes an undo snapshot.
func (m *Manager) TidyUpBotMemory(botID string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := m.TidyUpBotMemoryWithContext(ctx, botID)
	if err != nil {
		return 0, err
	}
	return res.Removed, nil
}

// UndoTidyUp restores MEMORY.md from the most recent tidy-up snapshot.
func (m *Manager) UndoTidyUp(botID string) error {
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	entries, err := m.store.UndoTidyUp(bot.Slug)
	if err != nil {
		m.endEdit()
		return err
	}
	bot.Memories = entries
	m.endEdit()
	m.notifyChange()
	return nil
}

var rememberTagRe = regexp.MustCompile(`(?is)<remember>\s*(.+?)\s*</remember>`)

// ExtractAndSaveAutoMemories parses any `<remember>...</remember>` hints emitted
// by a Bot turn, strips those tags from the visible reply text, and — when
// AutoMemory is enabled — deduplicates and appends them to MEMORY.md.
func (m *Manager) ExtractAndSaveAutoMemories(botID, rawText string) (string, []MemoryEntry) {
	matches := rememberTagRe.FindAllStringSubmatch(rawText, -1)
	if len(matches) == 0 {
		return rawText, nil
	}
	cleaned := strings.TrimSpace(rememberTagRe.ReplaceAllString(rawText, ""))
	if err := m.beginEdit(botID); err != nil {
		return cleaned, nil
	}
	bot := m.findBotLocked(botID)
	if bot == nil || !bot.AutoMemory {
		m.endEdit()
		return cleaned, nil
	}
	existing := make(map[string]bool, len(bot.Memories))
	for _, e := range bot.Memories {
		existing[strings.ToLower(strings.TrimSpace(e.Fact))] = true
	}
	var added []MemoryEntry
	today := time.Now().Format("2006-01-02")
	for _, mt := range matches {
		fact := sanitizeMemoryFact(mt[1])
		if fact == "" {
			continue
		}
		key := strings.ToLower(fact)
		if existing[key] {
			continue
		}
		existing[key] = true
		entry := MemoryEntry{
			ID:   "mem-" + newID(),
			Date: today,
			Fact: fact,
		}
		bot.Memories = append([]MemoryEntry{entry}, bot.Memories...)
		added = append(added, entry)
	}
	var err error
	if len(added) > 0 {
		err = m.store.SaveBotMemory(bot)
	}
	m.endEdit()
	if err == nil && len(added) > 0 {
		m.notifyChange()
	}
	return cleaned, added
}

// AddAllowedUser appends a caller to WhoCanAsk.
func (m *Manager) AddAllowedUser(botID string, user AllowedUser) error {
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	return m.addAllowedUserLocked(bot, user)
}

func (m *Manager) addAllowedUserLocked(bot *Bot, user AllowedUser) error {
	user.ID = strings.TrimSpace(user.ID)
	user.Name = strings.TrimSpace(user.Name)
	user.Channel = strings.TrimSpace(user.Channel)
	if user.ID == "" {
		switch {
		case strings.HasPrefix(user.Name, "ou_"):
			user.ID, user.Channel = user.Name, string(ConnectorFeishu)
		case strings.HasPrefix(user.Name, "tg:"):
			user.ID, user.Channel = user.Name, string(ConnectorTelegram)
		default:
			// Preserve raw platform IDs (Feishu user_id, bare numeric Telegram ID, @username)
			// verbatim instead of lowercasing/hyphenating with SanitizeSlug, because CheckSender
			// compares platform IDs directly.
			user.ID = user.Name
		}
	}
	if user.ID == "" {
		m.endEdit()
		return errors.New("allowed user id or name is required")
	}
	if user.Name == "" {
		user.Name = user.ID
	}
	if user.Role == "" {
		user.Role = "Member"
	}
	for _, old := range bot.WhoCanAsk {
		if old.ID == user.ID && old.Channel == user.Channel {
			m.endEdit()
			return nil
		}
	}
	previous := bot.WhoCanAsk
	bot.WhoCanAsk = append(bot.WhoCanAsk, user)
	err := m.store.saveAllowlist(bot)
	if err != nil {
		bot.WhoCanAsk = previous
	}
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// KeepOnlyOwner revokes all non-owner entries in WhoCanAsk.
func (m *Manager) KeepOnlyOwner(botID string) (int, error) {
	if err := m.beginEdit(); err != nil {
		return 0, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return 0, errors.New("bot not found")
	}
	previous := bot.WhoCanAsk
	removed := KeepOnlyOwner(bot)
	err := m.store.saveAllowlist(bot)
	if err != nil {
		bot.WhoCanAsk = previous
	}
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return removed, err
}

// CreateItem creates a structured BotItem (e.g. Needs you approval/decision).
func (m *Manager) CreateItem(botID string, item BotItem) (BotItem, error) {
	if err := m.beginEdit(botID); err != nil {
		return BotItem{}, err
	}
	num, err := m.store.NextItemNumber()
	if err != nil {
		m.endEdit()
		return BotItem{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return BotItem{}, errors.New("bot not found")
	}
	now := time.Now().UTC()
	if item.ID == "" {
		item.ID = fmt.Sprintf("item-%d", num)
	}
	item.Num = num
	item.BotID = bot.ID
	if item.Assignee == "" {
		item.Assignee = bot.Name
	}
	if item.Status == "" {
		item.Status = ItemNeedsYou
	}
	item.CreatedAt = now
	item.UpdatedAt = now
	bot.Items = append([]BotItem{item}, bot.Items...)
	botCopy := *bot
	err = m.store.SaveBotItems(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
		m.notifyNeedsYou(&botCopy, item)
	}
	return item, err
}

// ResolveItem resolves a Needs-You item with the owner's decision and logs activity.
func (m *Manager) ResolveItem(botID, itemID, answer string) (BotItem, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return BotItem{}, errors.New("empty decision")
	}
	if err := m.beginEdit(botID); err != nil {
		return BotItem{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return BotItem{}, errors.New("bot not found")
	}
	var resolved BotItem
	found := false
	for i := range bot.Items {
		if bot.Items[i].ID == itemID {
			bot.Items[i].Resolved = answer
			bot.Items[i].Status = ItemClosed
			bot.Items[i].UpdatedAt = time.Now().UTC()
			resolved = bot.Items[i]
			found = true
			break
		}
	}
	if !found {
		m.endEdit()
		return BotItem{}, errors.New("item not found")
	}
	if resolved.ChatID != "" {
		for i := range bot.Chats {
			if bot.Chats[i].ID == resolved.ChatID {
				bot.Chats[i].Messages = append(bot.Chats[i].Messages, BotMessage{
					ID:        "msg-" + newID(),
					Kind:      "assistant",
					BotID:     bot.ID,
					Text:      fmt.Sprintf("Resolved **#%d** with decision: **%s**.", resolved.Num, answer),
					CreatedAt: time.Now().UTC(),
				})
				break
			}
		}
	}
	err := m.store.SaveBot(bot)
	slug := bot.Slug
	m.endEdit()
	if err != nil {
		return BotItem{}, err
	}
	_ = m.recordActivity(slug, ActivityEntry{
		Trigger: fmt.Sprintf("Needs you #%d", resolved.Num),
		Summary: fmt.Sprintf("Resolved with %q", answer),
		Status:  "ok",
	})
	m.notifyChange()
	return resolved, nil
}

// ReassignItem transfers an item to another Bot (waking it up with a handoff message)
// or to "Me" (silently without waking any bot).
func (m *Manager) ReassignItem(fromBotID, itemID, targetBotOrMe string) (wokeTarget bool, err error) {
	if err := m.beginEdit(fromBotID, targetBotOrMe); err != nil {
		return false, err
	}
	src := m.findBotLocked(fromBotID)
	if src == nil {
		m.endEdit()
		return false, errors.New("source bot not found")
	}
	idx := -1
	for i := range src.Items {
		if src.Items[i].ID == itemID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.endEdit()
		return false, errors.New("item not found")
	}
	it := src.Items[idx]

	if strings.EqualFold(targetBotOrMe, "me") {
		src.Items[idx].Assignee = "Me"
		src.Items[idx].UpdatedAt = time.Now().UTC()
		err = m.store.SaveBot(src)
		m.endEdit()
		if err == nil {
			m.notifyChange()
		}
		return false, err
	}

	dst := m.findBotLocked(targetBotOrMe)
	if dst == nil {
		m.endEdit()
		return false, fmt.Errorf("target bot not found: %s", targetBotOrMe)
	}
	if dst.ID == src.ID {
		m.endEdit()
		return false, nil
	}
	// Move item from src to dst and post a wake-up handoff message in dst's Home Chat.
	src.Items = slices.Delete(src.Items, idx, idx+1)
	it.BotID = dst.ID
	it.Assignee = dst.Name
	it.UpdatedAt = time.Now().UTC()
	dst.Items = append([]BotItem{it}, dst.Items...)
	if len(dst.Chats) > 0 {
		dst.Chats[0].Messages = append(dst.Chats[0].Messages, BotMessage{
			ID:        "msg-" + newID(),
			Kind:      "assistant",
			BotID:     dst.ID,
			Text:      fmt.Sprintf("Picked up reassigned item **#%d %s** handed over from **%s**.", it.Num, it.Title, src.Name),
			ItemRef:   it.ID,
			CreatedAt: time.Now().UTC(),
		})
	}
	if err = m.store.SaveBot(src); err != nil {
		m.endEdit()
		return false, err
	}
	if err = m.store.SaveBot(dst); err != nil {
		m.endEdit()
		return false, err
	}
	dstSlug := dst.Slug
	srcName := src.Name
	m.endEdit()

	_ = m.recordActivity(dstSlug, ActivityEntry{
		Trigger: fmt.Sprintf("Handoff from %s", srcName),
		Summary: fmt.Sprintf("Woke up to take over item #%d: %s", it.Num, it.Title),
		Status:  "ok",
	})
	m.notifyChange()
	return true, nil
}
