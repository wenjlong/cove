package bots

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// DispatchWorker launches an isolated coding worker for botID using the attached
// WorkerLauncher, or records a queued BotWorker entry when no live launcher is bound.
func (m *Manager) DispatchWorker(botID, chatID, repoName, prompt string) (BotWorker, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return BotWorker{}, errors.New("worker prompt is required")
	}
	m.mu.RLock()
	bot := m.findBotLocked(botID)
	launcher := m.workerLauncher
	var resolvedBotID, resolvedChatID string
	if bot != nil {
		resolvedBotID = bot.ID
		resolvedChatID = strings.TrimSpace(chatID)
		if resolvedChatID == "" && len(bot.Chats) > 0 {
			resolvedChatID = bot.Chats[0].ID
		}
		if strings.TrimSpace(repoName) == "" && len(bot.AllowedRepos) > 0 {
			repoName = bot.AllowedRepos[0]
		}
	}
	m.mu.RUnlock()
	if resolvedBotID == "" {
		return BotWorker{}, errors.New("bot not found")
	}
	if launcher != nil {
		return launcher(resolvedBotID, resolvedChatID, strings.TrimSpace(repoName), prompt)
	}
	return m.RegisterWorker(resolvedBotID, BotWorker{
		ChatID:   resolvedChatID,
		RepoName: strings.TrimSpace(repoName),
		Title:    prompt,
		Status:   "queued",
		Summary:  prompt,
	})
}

// RegisterWorker attaches an isolated Git worktree worker under a specific bot chat.
func (m *Manager) RegisterWorker(botID string, worker BotWorker) (BotWorker, error) {
	if err := m.beginEdit(botID); err != nil {
		return BotWorker{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return BotWorker{}, errors.New("bot not found")
	}
	if worker.ID == "" {
		worker.ID = "wk-" + newID()[:5]
	}
	worker.BotID = bot.ID
	if worker.ChatID == "" && len(bot.Chats) > 0 {
		worker.ChatID = bot.Chats[0].ID
	}
	if worker.Status == "" {
		worker.Status = "running"
	}
	worker.UpdatedAt = time.Now().UTC()
	bot.Workers = append([]BotWorker{worker}, bot.Workers...)
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return worker, err
}

// MoveWorkerToChat reassigns a Worktree Worker to another chat under the same Bot ("Move to chat…").
func (m *Manager) MoveWorkerToChat(botID, workerID, targetChatID string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	chatExists := false
	for _, c := range bot.Chats {
		if c.ID == targetChatID {
			chatExists = true
			break
		}
	}
	if !chatExists {
		m.endEdit()
		return errors.New("target chat not found")
	}
	moved := false
	for i := range bot.Workers {
		if bot.Workers[i].ID == workerID {
			bot.Workers[i].ChatID = targetChatID
			bot.Workers[i].UpdatedAt = time.Now().UTC()
			moved = true
			break
		}
	}
	if !moved {
		m.endEdit()
		return errors.New("worker not found")
	}
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// AppendChatMessage persists a message onto a bot's chat lane.
func (m *Manager) AppendChatMessage(botID, chatID string, msg BotMessage) (BotMessage, error) {
	// Persist only chats.json (matching UpdateChatMessage) so sending messages
	// neither rewrites 11 unrelated files on the UI thread nor clobbers
	// sandbox-written sidecars like automations.json.
	if err := m.beginEdit(); err != nil {
		return BotMessage{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return BotMessage{}, errors.New("bot not found")
	}
	if msg.ID == "" {
		msg.ID = "msg-" + newID()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	idx := -1
	for i := range bot.Chats {
		if bot.Chats[i].ID == chatID {
			idx = i
			break
		}
	}
	if idx < 0 && len(bot.Chats) > 0 {
		idx = 0
	}
	if idx < 0 {
		m.endEdit()
		return BotMessage{}, errors.New("chat not found")
	}
	bot.Chats[idx].Messages = append(bot.Chats[idx].Messages, msg)
	bot.Chats[idx].UpdatedAt = msg.CreatedAt
	err := m.store.SaveBotChats(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return msg, err
}

// UpdateChatMessage mutates a streamed chat message in place and optionally persists to disk.
func (m *Manager) UpdateChatMessage(botID, chatID, msgID string, mutate func(*BotMessage), persist bool) error {
	if persist {
		if err := m.beginEdit(); err != nil {
			return err
		}
	} else {
		m.mu.Lock()
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	found := false
	for ci := range bot.Chats {
		if bot.Chats[ci].ID != chatID {
			continue
		}
		for mi := range bot.Chats[ci].Messages {
			if bot.Chats[ci].Messages[mi].ID == msgID {
				mutate(&bot.Chats[ci].Messages[mi])
				bot.Chats[ci].UpdatedAt = time.Now().UTC()
				found = true
				break
			}
		}
		break
	}
	if !found {
		m.endEdit()
		return errors.New("message not found")
	}
	var err error
	if persist {
		err = m.store.SaveBotChats(bot)
	}
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// SetChatSessionID persists the CLI agent session ID for multi-turn resume on a bot chat.
func (m *Manager) SetChatSessionID(botID, chatID, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	for ci := range bot.Chats {
		if bot.Chats[ci].ID == chatID {
			if bot.Chats[ci].SessionID == sessionID {
				m.endEdit()
				return nil
			}
			bot.Chats[ci].SessionID = sessionID
			err := m.store.SaveBotChats(bot)
			m.endEdit()
			return err
		}
	}
	m.endEdit()
	return nil
}

// AppendWorkerMessage appends a Step-in message to a worktree worker transcript.
func (m *Manager) AppendWorkerMessage(botID, workerID string, msg BotMessage) (BotMessage, error) {
	if err := m.beginEdit(); err != nil {
		return BotMessage{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return BotMessage{}, errors.New("bot not found")
	}
	if msg.ID == "" {
		msg.ID = "wmsg-" + newID()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	found := false
	for i := range bot.Workers {
		if bot.Workers[i].ID == workerID {
			bot.Workers[i].Messages = append(bot.Workers[i].Messages, msg)
			bot.Workers[i].UpdatedAt = msg.CreatedAt
			found = true
			break
		}
	}
	if !found {
		m.endEdit()
		return BotMessage{}, errors.New("worker not found")
	}
	err := m.store.SaveBotWorkers(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return msg, err
}

// UpdateWorkerMessage mutates a streamed worker message in place.
func (m *Manager) UpdateWorkerMessage(botID, workerID, msgID string, mutate func(*BotMessage), persist bool) error {
	if persist {
		if err := m.beginEdit(); err != nil {
			return err
		}
	} else {
		m.mu.Lock()
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	found := false
	for wi := range bot.Workers {
		if bot.Workers[wi].ID != workerID {
			continue
		}
		for mi := range bot.Workers[wi].Messages {
			if bot.Workers[wi].Messages[mi].ID == msgID {
				mutate(&bot.Workers[wi].Messages[mi])
				bot.Workers[wi].UpdatedAt = time.Now().UTC()
				found = true
				break
			}
		}
		break
	}
	if !found {
		m.endEdit()
		return errors.New("worker message not found")
	}
	var err error
	if persist {
		err = m.store.SaveBotWorkers(bot)
	}
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// SetWorkerSessionID persists the CLI agent session ID for a worktree worker.
func (m *Manager) SetWorkerSessionID(botID, workerID, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	for wi := range bot.Workers {
		if bot.Workers[wi].ID == workerID {
			if bot.Workers[wi].SessionID == sessionID {
				m.endEdit()
				return nil
			}
			bot.Workers[wi].SessionID = sessionID
			err := m.store.SaveBotWorkers(bot)
			m.endEdit()
			return err
		}
	}
	m.endEdit()
	return nil
}

// UpdateWorkerStatus updates a worktree worker's status and diff summary counters.
func (m *Manager) UpdateWorkerStatus(botID, workerID, status string, added, removed, filesCount int) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	found := false
	for wi := range bot.Workers {
		if bot.Workers[wi].ID == workerID {
			if strings.TrimSpace(status) != "" {
				bot.Workers[wi].Status = strings.TrimSpace(status)
			}
			bot.Workers[wi].Added = added
			bot.Workers[wi].Removed = removed
			bot.Workers[wi].FilesCount = filesCount
			bot.Workers[wi].UpdatedAt = time.Now().UTC()
			found = true
			break
		}
	}
	if !found {
		m.endEdit()
		return errors.New("worker not found")
	}
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// CreateChat opens a new independent chat thread under botID.
func (m *Manager) CreateChat(botID, title string) (BotChat, error) {
	if err := m.beginEdit(); err != nil {
		return BotChat{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return BotChat{}, errors.New("bot not found")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = fmt.Sprintf("Chat %d", len(bot.Chats)+1)
	}
	ch := BotChat{
		ID:        "chat-" + newID()[:8],
		Title:     title,
		Origin:    "Cove",
		UpdatedAt: time.Now().UTC(),
	}
	bot.Chats = append(bot.Chats, ch)
	err := m.store.SaveBotChats(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return ch, err
}

// RenameChat updates the display title of a non-home chat thread.
func (m *Manager) RenameChat(botID, chatID, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return errors.New("chat title is required")
	}
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	found := false
	for i := range bot.Chats {
		if bot.Chats[i].ID == chatID {
			bot.Chats[i].Title = title
			bot.Chats[i].UpdatedAt = time.Now().UTC()
			found = true
			break
		}
	}
	if !found {
		m.endEdit()
		return errors.New("chat not found")
	}
	err := m.store.SaveBotChats(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// DeleteChat removes a secondary chat thread from botID (Home Chat at index 0 is preserved).
func (m *Manager) DeleteChat(botID, chatID string) error {
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	idx := -1
	for i := range bot.Chats {
		if bot.Chats[i].ID == chatID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		m.endEdit()
		return errors.New("cannot delete primary home chat")
	}
	bot.Chats = slices.Delete(bot.Chats, idx, idx+1)
	err := m.store.SaveBotChats(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// ResetChatSession clears the CLI resume SessionID (and optionally messages when clearMessages is true)
// so the next turn begins a fresh context window with updated SOUL.md, MEMORY.md, and MCP servers.
func (m *Manager) ResetChatSession(botID, chatID string, clearMessages bool) error {
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	found := false
	now := time.Now().UTC()
	for i := range bot.Chats {
		if bot.Chats[i].ID == chatID {
			bot.Chats[i].SessionID = ""
			if clearMessages {
				bot.Chats[i].Messages = nil
			} else if msgs := bot.Chats[i].Messages; len(msgs) > 0 && msgs[len(msgs)-1].Kind != MessageKindContextReset {
				// Persist a single boundary marker between old and new context turns;
				// skip empty chats and avoid stacking duplicate consecutive dividers.
				bot.Chats[i].Messages = append(msgs, BotMessage{
					ID:        "ctx-" + newID(),
					Kind:      MessageKindContextReset,
					BotID:     bot.ID,
					CreatedAt: now,
				})
			}
			bot.Chats[i].UpdatedAt = now
			found = true
			break
		}
	}
	if !found {
		m.endEdit()
		return errors.New("chat not found")
	}
	err := m.store.SaveBotChats(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
		if !clearMessages {
			// Distill durable facts from the just-finished session in the background
			// so resetting context never drops learned preferences.
			m.ScheduleAutoDistill(botID, chatID)
		}
	}
	return err
}
