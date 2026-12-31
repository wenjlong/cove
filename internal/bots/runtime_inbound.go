package bots

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// HandleInbound validates WhoCanAsk, fences untrusted external data, routes the
// event into an existing or newly created external chat lane, and optionally replies.
func (m *Manager) HandleInbound(ctx context.Context, ev InboundEvent) (InboundResult, error) {
	return m.handleInbound(ctx, ev, false)
}

// SimulateInbound lets the desktop preview routing before a channel is configured.
func (m *Manager) SimulateInbound(ctx context.Context, ev InboundEvent) (InboundResult, error) {
	ev.ReplyFunc = nil
	return m.handleInbound(ctx, ev, true)
}

func (m *Manager) handleInbound(ctx context.Context, ev InboundEvent, simulation bool) (InboundResult, error) {
	if err := m.beginEdit(); err != nil {
		return InboundResult{}, err
	}
	bot := m.findBotLocked(ev.BotID)
	if bot == nil {
		m.endEdit()
		return InboundResult{}, errors.New("bot not found")
	}
	if bot.Paused {
		m.endEdit()
		return InboundResult{}, ErrBotPaused
	}

	// Polls and webhook requests may outlive their connector.
	if cfg, ok := findConnector(bot, ev.Connector); !simulation && (!ok || !cfg.Enabled) {
		m.endEdit()
		return InboundResult{}, ErrConnectorDisabled
	}
	caller, allowed := CheckSender(bot, string(ev.Connector), ev.SenderID, ev.SenderName)
	now := time.Now().UTC()
	if !allowed {
		// Record hard block in Home Chat and Activity log; never invoke the model.
		if len(bot.Chats) > 0 {
			bot.Chats[0].Messages = append(bot.Chats[0].Messages, BotMessage{
				ID:            "blk-" + newID(),
				Kind:          "blocked",
				SenderID:      ev.SenderID,
				ConnectorKind: ev.Connector,
				Channel:       ev.ChannelLabel,
				Sender:        ev.SenderName,
				Text:          fmt.Sprintf("Blocked request from %q via %s (not in Who can ask allowlist).", ev.SenderName, ev.ChannelLabel),
				CreatedAt:     now,
			})
		}
		if err := m.store.SaveBotChats(bot); err != nil {
			m.endEdit()
			return InboundResult{}, err
		}
		slug := bot.Slug
		m.endEdit()
		_ = m.recordActivity(slug, ActivityEntry{
			Trigger: ev.ChannelLabel,
			Summary: fmt.Sprintf("WhoCanAsk hard-blocked caller %q", ev.SenderName),
			Status:  "warn",
		})
		m.notifyChange()
		return InboundResult{Allowed: false}, ErrUnauthorizedSender
	}

	// Find or create external chat lane for this channel/thread.
	chatIdx := -1
	if ev.ExternalKey != "" {
		for i := range bot.Chats {
			if bot.Chats[i].ExternalKey == ev.ExternalKey {
				chatIdx = i
				break
			}
		}
	}
	if chatIdx < 0 {
		title := ev.ChannelLabel
		if title == "" {
			title = string(ev.Connector)
		}
		newChat := BotChat{
			ID:           "chat-" + newID()[:8],
			Title:        title,
			Origin:       connectorDisplayOrigin(ev.Connector),
			ChannelLabel: ev.ChannelLabel,
			ExternalKey:  ev.ExternalKey,
			UpdatedAt:    now,
			Messages: []BotMessage{
				{
					ID:         "orig-" + newID(),
					Kind:       "origin",
					Channel:    ev.ChannelLabel,
					Sender:     caller.Name,
					AuthStatus: "Who can ask verified (" + caller.Role + ")",
					CreatedAt:  now,
				},
			},
		}
		bot.Chats = append(bot.Chats, newChat)
		chatIdx = len(bot.Chats) - 1
	}

	userMsg := BotMessage{
		ID:        "in-" + newID(),
		Kind:      "user",
		Sender:    fmt.Sprintf("%s · %s", caller.Name, ev.ChannelLabel),
		Text:      ev.Text,
		CreatedAt: now,
	}
	exec := m.executor
	botCopy := *bot
	botCopy.Memories = slices.Clone(bot.Memories)
	botCopy.AllowedRepos = slices.Clone(bot.AllowedRepos)

	replyText := fmt.Sprintf("Received via %s (verified caller: %s). Queued in Cove with untrusted-data fencing (%s).", ev.ChannelLabel, caller.Name, bot.PermissionMode)
	replyMsg := BotMessage{
		ID:        "rep-" + newID(),
		Kind:      "assistant",
		BotID:     bot.ID,
		Text:      replyText,
		Streaming: exec != nil,
		CreatedAt: now,
	}
	if exec != nil {
		replyMsg.Text = ""
	}
	bot.Chats[chatIdx].Messages = append(bot.Chats[chatIdx].Messages, userMsg, replyMsg)
	bot.Chats[chatIdx].UpdatedAt = now
	chatID := bot.Chats[chatIdx].ID
	slug := bot.Slug
	err := m.store.SaveBotChats(bot)
	m.endEdit()
	if err != nil {
		return InboundResult{}, err
	}

	if exec != nil {
		workDir := m.store.BotDir(slug)
		_ = os.MkdirAll(workDir, 0o700)
		fencedPrompt := WrapUntrustedExternalData(ev.ChannelLabel, caller.Name, ev.Text)
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		out, runErr := exec(runCtx, &botCopy, fencedPrompt, workDir)
		cancel()
		if runErr != nil {
			replyText = fmt.Sprintf("Error running %s: %v", botCopy.Provider, runErr)
		} else if strings.TrimSpace(out) != "" {
			replyText = strings.TrimSpace(out)
		}
		if err := m.UpdateChatMessage(botCopy.ID, chatID, replyMsg.ID, func(bm *BotMessage) {
			bm.Streaming = false
			bm.Failed = runErr != nil
			bm.Text = replyText
		}, true); err != nil {
			return InboundResult{}, err
		}
		m.notifyDelivery(&botCopy, chatID, fmt.Sprintf("%s · %s", botCopy.Name, ev.ChannelLabel), replyText)
	}

	_ = m.recordActivity(slug, ActivityEntry{
		Trigger: ev.ChannelLabel,
		Summary: fmt.Sprintf("Accepted inbound message from %s (%s)", caller.Name, caller.Role),
		Status:  "ok",
	})
	var deliveryErr error
	if ev.ReplyFunc != nil && ctx.Err() == nil {
		// Persisting the completed reply above reloads peer changes made during inference.
		m.mu.RLock()
		current := m.findBotLocked(ev.BotID)
		cfg, ok := findConnector(current, ev.Connector)
		send := ok && cfg.Enabled && !current.Paused && current.CreatedAt.Equal(botCopy.CreatedAt)
		if send {
			_, send = CheckSender(current, string(ev.Connector), ev.SenderID, ev.SenderName)
		}
		m.mu.RUnlock()
		if send {
			if rErr := ev.ReplyFunc(ctx, replyText); rErr != nil {
				deliveryErr = fmt.Errorf("%w: %w", ErrReplyDelivery, rErr)
				log.Printf("bots: reply delivery failed for %s via %s: %v", slug, ev.ChannelLabel, rErr)
				_ = m.recordActivity(slug, ActivityEntry{
					Trigger: ev.ChannelLabel,
					Summary: fmt.Sprintf("Failed to deliver reply to %s: %v", caller.Name, rErr),
					Status:  "error",
				})
			}
		}
	}
	m.notifyChange()
	return InboundResult{
		Allowed:   true,
		ChatID:    chatID,
		MessageID: replyMsg.ID,
		ReplyText: replyText,
	}, deliveryErr
}

func connectorDisplayOrigin(k ConnectorKind) string {
	switch k {
	case ConnectorFeishu:
		return "Feishu"
	case ConnectorTelegram:
		return "Telegram"
	case ConnectorWebhook:
		return "Webhook"
	case ConnectorSlack:
		return "Slack"
	case ConnectorGitHub:
		return "GitHub"
	case ConnectorLinear:
		return "Linear"
	case ConnectorDiscord:
		return "Discord"
	default:
		return string(k)
	}
}

// AskBot delegates a question from fromBotID to targetBotID via the live AgentExecutor,
// logging the exchange on the target bot and returning its reply cleanly.
func (m *Manager) AskBot(ctx context.Context, fromBotID, targetBotID, prompt string) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", errors.New("prompt is required")
	}
	m.mu.RLock()
	target := m.findBotLocked(targetBotID)
	caller := m.findBotLocked(fromBotID)
	execFn := m.executor
	if target == nil {
		m.mu.RUnlock()
		return "", fmt.Errorf("target bot %q not found", targetBotID)
	}
	if caller != nil && caller.ID == target.ID {
		m.mu.RUnlock()
		return "", errors.New("cannot ask the same bot recursively")
	}
	if target.Paused {
		m.mu.RUnlock()
		return "", fmt.Errorf("target bot %q is paused", target.Name)
	}
	targetSnap := *target
	targetSnap.Memories = slices.Clone(target.Memories)
	targetSnap.AllowedRepos = slices.Clone(target.AllowedRepos)
	callerName := fromBotID
	if caller != nil {
		callerName = caller.Name
	}
	m.mu.RUnlock()

	if execFn == nil {
		return "", errors.New("no live agent executor available to answer inter-bot ask")
	}
	workDir := m.store.BotDir(targetSnap.Slug)
	_ = os.MkdirAll(workDir, 0o700)
	wrapped := fmt.Sprintf("Inter-bot request from Cove Bot %q:\n%s\n\nAnswer concisely and factually.", callerName, prompt)
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	reply, err := execFn(runCtx, &targetSnap, wrapped, workDir)
	if err != nil {
		_ = m.recordActivity(targetSnap.Slug, ActivityEntry{
			Trigger: "Ask · " + callerName,
			Summary: fmt.Sprintf("Failed inter-bot ask from %s: %v", callerName, err),
			Status:  "error",
		})
		return "", err
	}
	reply, _ = m.ExtractAndSaveAutoMemories(targetSnap.ID, reply)
	_ = m.recordActivity(targetSnap.Slug, ActivityEntry{
		Trigger: "Ask · " + callerName,
		Summary: fmt.Sprintf("Answered request from %s (%d chars).", callerName, len([]rune(strings.TrimSpace(reply)))),
		Status:  "ok",
	})
	m.notifyChange()
	return strings.TrimSpace(reply), nil
}

// OfferCreateBot inserts an inline "offer_create_bot" proposal card into chatID.
// Nothing is created until the owner clicks "Create <Name>" on the card.
func (m *Manager) OfferCreateBot(botID, chatID string, offer CreateBotOffer) (BotMessage, error) {
	offer.Name = strings.TrimSpace(offer.Name)
	offer.Purpose = strings.TrimSpace(offer.Purpose)
	if offer.Name == "" {
		return BotMessage{}, errors.New("proposed bot --name is required")
	}
	if offer.Purpose == "" {
		return BotMessage{}, errors.New("proposed bot --purpose is required")
	}
	if err := m.beginEdit(); err != nil {
		return BotMessage{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return BotMessage{}, errors.New("bot not found")
	}
	if offer.Provider == "" {
		offer.Provider = bot.Provider
	}
	if offer.Avatar == "" {
		offer.Avatar = "whale"
		if offer.TemplateID != "" {
			for _, tpl := range BuiltInTemplates() {
				if tpl.ID == offer.TemplateID && tpl.Avatar != "" {
					offer.Avatar = tpl.Avatar
					break
				}
			}
		}
	}
	if len(bot.Chats) == 0 {
		bot.Chats = []BotChat{{ID: "home", Title: "Home Chat", Origin: "Home", UpdatedAt: time.Now().UTC()}}
	}
	chatIdx := 0
	if strings.TrimSpace(chatID) != "" {
		for i := range bot.Chats {
			if bot.Chats[i].ID == chatID {
				chatIdx = i
				break
			}
		}
	}
	offerCopy := offer
	msg := BotMessage{
		ID:             "msg-" + newID(),
		Kind:           "offer_create_bot",
		BotID:          bot.ID,
		OfferStatus:    "pending",
		Text:           offer.Purpose,
		CreateBotOffer: &offerCopy,
		CreatedAt:      time.Now().UTC(),
	}
	msgs := bot.Chats[chatIdx].Messages
	if n := len(msgs); n > 0 && msgs[n-1].Kind == "assistant" && msgs[n-1].Streaming {
		msgs = append(msgs[:n-1], msg, msgs[n-1])
	} else {
		msgs = append(msgs, msg)
	}
	bot.Chats[chatIdx].Messages = msgs
	bot.Chats[chatIdx].UpdatedAt = msg.CreatedAt
	err := m.store.SaveBotChats(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return msg, err
}

// AcceptCreateBotOffer materializes a proposed bot from an inline offer_create_bot card
// and marks the card as "created" with CreatedBotID so the UI can jump straight to it.
func (m *Manager) AcceptCreateBotOffer(botID, chatID, msgID, ownerName string) (*Bot, error) {
	m.mu.RLock()
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.mu.RUnlock()
		return nil, errors.New("bot not found")
	}
	var offer *CreateBotOffer
	for ci := range bot.Chats {
		if chatID != "" && bot.Chats[ci].ID != chatID {
			continue
		}
		for mi := range bot.Chats[ci].Messages {
			if bot.Chats[ci].Messages[mi].ID == msgID && bot.Chats[ci].Messages[mi].CreateBotOffer != nil {
				cp := *bot.Chats[ci].Messages[mi].CreateBotOffer
				offer = &cp
				break
			}
		}
		if offer != nil {
			break
		}
	}
	m.mu.RUnlock()
	if offer == nil {
		return nil, errors.New("create-bot proposal not found")
	}
	created, err := m.CreateBot(CreateBotInput{
		Name:         offer.Name,
		Avatar:       offer.Avatar,
		TemplateID:   offer.TemplateID,
		Purpose:      offer.Purpose,
		Provider:     offer.Provider,
		Model:        offer.Model,
		AllowedRepos: offer.AllowedRepos,
		OwnerName:    ownerName,
	})
	if err != nil {
		return nil, err
	}
	if err := m.beginEdit(); err != nil {
		return created, err
	}
	if b := m.findBotLocked(botID); b != nil {
		for ci := range b.Chats {
			for mi := range b.Chats[ci].Messages {
				if b.Chats[ci].Messages[mi].ID == msgID {
					b.Chats[ci].Messages[mi].OfferStatus = "created"
					if b.Chats[ci].Messages[mi].CreateBotOffer != nil {
						b.Chats[ci].Messages[mi].CreateBotOffer.CreatedBotID = created.ID
					}
					break
				}
			}
		}
		_ = m.store.SaveBotChats(b)
	}
	m.endEdit()
	m.notifyChange()
	return created, nil
}

// UpdateAvatar updates a Bot's avatar specification (mascot, mascot:#hex,
// badge:<text>:#hex, or file:<path>) and persists bot.json.
func (m *Manager) UpdateAvatar(botID, avatarSpec string) error {
	spec := strings.TrimSpace(avatarSpec)
	if spec == "" {
		return errors.New("avatar specification is empty")
	}
	if strings.HasPrefix(spec, "file:") {
		src := strings.TrimSpace(strings.TrimPrefix(spec, "file:"))
		if _, err := m.SetBotAvatarFile(botID, src); err != nil {
			return err
		}
		return nil
	}
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	bot.Avatar = spec
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// SetBotAvatarFile copies a local image (PNG/JPG/WebP/GIF, <=8 MiB) into the
// bot's home directory so moving the source file never breaks the avatar.
func (m *Manager) SetBotAvatarFile(botID, srcPath string) (string, error) {
	srcPath = strings.TrimSpace(srcPath)
	if srcPath == "" {
		return "", errors.New("image path is empty")
	}
	ext := strings.ToLower(filepath.Ext(srcPath))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
	default:
		return "", fmt.Errorf("unsupported avatar image format %q", ext)
	}
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() || info.Size() <= 0 || info.Size() > 8<<20 {
		return "", errors.New("avatar image must be a non-empty file under 8 MiB")
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return "", err
	}

	if err := m.beginEdit(botID); err != nil {
		return "", err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return "", errors.New("bot not found")
	}
	dir := m.store.BotDir(bot.Slug)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.endEdit()
		return "", err
	}
	// Include a short unique suffix so image caches immediately pick up replacements.
	dst := filepath.Join(dir, "avatar-"+newID()[:6]+ext)
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		m.endEdit()
		return "", err
	}
	// Best-effort cleanup of previous managed avatar-* files in this bot folder.
	if entries, rErr := os.ReadDir(dir); rErr == nil {
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), "avatar-") && filepath.Join(dir, ent.Name()) != dst {
				_ = os.Remove(filepath.Join(dir, ent.Name()))
			}
		}
	}
	spec := "file:" + dst
	bot.Avatar = spec
	saveErr := m.store.SaveBot(bot)
	m.endEdit()
	if saveErr != nil {
		return "", saveErr
	}
	m.notifyChange()
	return spec, nil
}
