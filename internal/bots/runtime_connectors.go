package bots

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// findConnectorForConfig locates the existing connector entry that cfg updates.
// For multi-instance kinds (e.g. ConnectorMCP), an empty cfg.ID intentionally
// signals creating a brand-new instance rather than overwriting an existing one.
func findConnectorForConfig(bot *Bot, cfg ConnectorConfig) (int, ConnectorConfig, bool) {
	if bot == nil {
		return -1, ConnectorConfig{}, false
	}
	if IsMultiInstanceConnectorKind(cfg.Kind) {
		id := strings.TrimSpace(cfg.ID)
		if id == "" {
			return -1, ConnectorConfig{}, false
		}
		for i, existing := range bot.Connectors {
			if existing.Kind == cfg.Kind && existing.Key() == id {
				return i, existing, true
			}
		}
		return -1, ConnectorConfig{}, false
	}
	for i, existing := range bot.Connectors {
		if existing.Kind == cfg.Kind {
			return i, existing, true
		}
	}
	return -1, ConnectorConfig{}, false
}

func newConnectorInstanceID(bot *Bot, kind ConnectorKind) string {
	used := map[string]bool{}
	if bot != nil {
		for _, c := range bot.Connectors {
			if id := strings.TrimSpace(c.ID); id != "" {
				used[id] = true
			}
		}
	}
	for {
		cand := string(kind) + "_" + newID()[:8]
		if !used[cand] {
			return cand
		}
	}
}

// ConfigureConnectorWithEndpointSecrets configures cfg while merging an optional
// shared default token and per-endpoint token overrides into SecretStore so previously
// stored tokens for other active endpoints are preserved when editing.
func (m *Manager) ConfigureConnectorWithEndpointSecrets(botID string, cfg ConnectorConfig, defaultSecret string, endpointSecrets map[string]string) (ConnectorConfig, error) {
	if len(endpointSecrets) == 0 {
		return m.ConfigureConnector(botID, cfg, defaultSecret)
	}
	var existingRaw string
	m.mu.RLock()
	if bot := m.findBotLocked(botID); bot != nil && m.secrets != nil {
		ref := cfg.SecretRef
		if ref == "" {
			if _, existing, ok := findConnectorForConfig(bot, cfg); ok && existing.SecretRef != "" {
				ref = existing.SecretRef
			}
		}
		if ref == "" {
			if IsReusableConnectorKind(cfg.Kind) {
				ref = sharedConnectorSecretRef(cfg.Kind)
			} else if IsMultiInstanceConnectorKind(cfg.Kind) {
				if id := strings.TrimSpace(cfg.ID); id != "" {
					ref = fmt.Sprintf("bot/%s/connector/%s/%s", bot.Slug, cfg.Kind, id)
				}
			} else {
				ref = fmt.Sprintf("bot/%s/connector/%s", bot.Slug, cfg.Kind)
			}
		}
		if ref != "" {
			if raw, err := m.secrets.Get(ref); err == nil {
				existingRaw = raw
			}
		}
	}
	m.mu.RUnlock()
	merged := MergeMCPSecretValue(existingRaw, defaultSecret, endpointSecrets, MCPURLsFromConfig(cfg))
	return m.ConfigureConnector(botID, cfg, merged)
}

// ConfigureConnector enables/updates a connector and stores any provided secret strictly in SecretStore.
func (m *Manager) ConfigureConnector(botID string, cfg ConnectorConfig, secretValue string) (ConnectorConfig, error) {
	if err := m.beginEdit(botID); err != nil {
		return ConnectorConfig{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return ConnectorConfig{}, errors.New("bot not found")
	}
	cfg.ID = strings.TrimSpace(cfg.ID)
	existingIdx, prev, hasPrev := findConnectorForConfig(bot, cfg)
	if IsMultiInstanceConnectorKind(cfg.Kind) && cfg.ID == "" {
		cfg.ID = newConnectorInstanceID(bot, cfg.Kind)
	}
	if hasPrev {
		if cfg.HookID == "" && prev.HookID != "" {
			cfg.HookID = prev.HookID
		}
		if cfg.SecretRef == "" && prev.SecretRef != "" {
			cfg.SecretRef = prev.SecretRef
		}
	}
	if cfg.Kind == ConnectorWebhook && cfg.HookID == "" {
		cfg.HookID = "hk_" + newID()[:8]
	}
	if cfg.SecretRef == "" {
		if IsReusableConnectorKind(cfg.Kind) {
			// Share one SecretStore entry across all Bots for this catalog app so
			// other Bots attach in 1 click and rotating OAuth refresh tokens stay in sync.
			cfg.SecretRef = sharedConnectorSecretRef(cfg.Kind)
		} else if IsMultiInstanceConnectorKind(cfg.Kind) {
			cfg.SecretRef = fmt.Sprintf("bot/%s/connector/%s/%s", bot.Slug, cfg.Kind, cfg.ID)
		} else {
			cfg.SecretRef = fmt.Sprintf("bot/%s/connector/%s", bot.Slug, cfg.Kind)
		}
	}
	if cfg.Kind == ConnectorWebhook && strings.TrimSpace(secretValue) == "" {
		if _, err := m.secrets.Get(cfg.SecretRef); err != nil {
			secretValue = GenerateSecret()
		}
	}
	if strings.TrimSpace(secretValue) != "" {
		if err := m.secrets.Set(cfg.SecretRef, strings.TrimSpace(secretValue)); err != nil {
			m.endEdit()
			return ConnectorConfig{}, fmt.Errorf("store connector secret: %w", err)
		}
		m.clearOAuthRefreshFailure(cfg.SecretRef)
	}
	if cfg.Kind == ConnectorWebhook && cfg.Target == "" {
		cfg.Target = fmt.Sprintf("/api/bots/%s/hooks/%s", bot.Slug, cfg.HookID)
	}
	prevConnectors := slices.Clone(bot.Connectors)
	if hasPrev {
		bot.Connectors[existingIdx] = cfg
	} else {
		bot.Connectors = append(bot.Connectors, cfg)
	}
	if cfg.Enabled && !liveChannel(cfg.Kind) {
		markOfferCardsConnectedLocked(bot, cfg.Kind)
	}
	err := m.store.SaveBot(bot)
	if err != nil {
		bot.Connectors = prevConnectors
	}
	if err == nil && cfg.Enabled && IsReusableConnectorKind(cfg.Kind) {
		isCLIMode := IsCLIConnector(cfg)
		hasCred := strings.TrimSpace(secretValue) != "" || cfg.Kind == ConnectorContext7 || cfg.Settings["auth"] == "none" || isCLIMode
		if !hasCred && m.secrets != nil && cfg.SecretRef != "" {
			if raw, gErr := m.secrets.Get(cfg.SecretRef); gErr == nil && strings.TrimSpace(raw) != "" {
				hasCred = true
			}
		}
		if hasCred {
			if m.sharedConnectors == nil {
				m.sharedConnectors = map[ConnectorKind]SharedConnectorProfile{}
			}
			m.sharedConnectors[cfg.Kind] = SharedConnectorProfile{
				Kind:      cfg.Kind,
				Target:    cfg.Target,
				SecretRef: cfg.SecretRef,
				Settings:  cloneStringMap(cfg.Settings),
				UpdatedAt: time.Now().UTC(),
			}
			_ = m.saveRegistryLocked()
		}
	}
	m.endEdit()
	if err == nil {
		m.reconcileConnectors()
		m.notifyChange()
	}
	return cfg, err
}

func sharedConnectorSecretRef(kind ConnectorKind) string {
	return "shared/connector/" + string(kind)
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// ReusableConnector reports whether kind already has host-level saved login or
// configuration (either in Registry.SharedConnectors or on another existing Bot)
// that can be attached to another Bot in 1 click without re-authenticating.
func (m *Manager) ReusableConnector(kind ConnectorKind) (SharedConnectorProfile, bool) {
	if !IsReusableConnectorKind(kind) {
		return SharedConnectorProfile{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.reusableConnectorLocked(kind)
}

// HasReusableConnector is a convenience check for UI badges and 1-click attach buttons.
func (m *Manager) HasReusableConnector(kind ConnectorKind) bool {
	_, ok := m.ReusableConnector(kind)
	return ok
}

func (m *Manager) reusableConnectorLocked(kind ConnectorKind) (SharedConnectorProfile, bool) {
	if !IsReusableConnectorKind(kind) {
		return SharedConnectorProfile{}, false
	}
	isUsable := func(secretRef string, settings map[string]string) bool {
		if kind == ConnectorContext7 || settings["auth"] == "none" {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(settings["transport"]), "cli") && len(CLIBinariesFromConfig(ConnectorConfig{Enabled: true, Settings: settings})) > 0 {
			return true
		}
		if m.secrets == nil || secretRef == "" {
			return false
		}
		raw, err := m.secrets.Get(secretRef)
		return err == nil && strings.TrimSpace(raw) != ""
	}
	if prof, ok := m.sharedConnectors[kind]; ok && isUsable(prof.SecretRef, prof.Settings) {
		prof.Settings = cloneStringMap(prof.Settings)
		return prof, true
	}
	// Backwards-compat fallback: reuse credentials already stored on any existing Bot.
	for _, b := range m.bots {
		for _, c := range b.Connectors {
			if c.Kind == kind && c.Enabled && isUsable(c.SecretRef, c.Settings) {
				return SharedConnectorProfile{
					Kind:      kind,
					Target:    c.Target,
					SecretRef: c.SecretRef,
					Settings:  cloneStringMap(c.Settings),
				}, true
			}
		}
	}
	return SharedConnectorProfile{}, false
}

// AttachSharedConnector attaches an already signed-in / configured host-level
// connector to botID in 1 click without repeating browser OAuth or token entry.
func (m *Manager) AttachSharedConnector(botID string, kind ConnectorKind) (ConnectorConfig, error) {
	if err := m.beginEdit(botID); err != nil {
		return ConnectorConfig{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return ConnectorConfig{}, errors.New("bot not found")
	}
	prof, ok := m.reusableConnectorLocked(kind)
	if !ok {
		m.endEdit()
		return ConnectorConfig{}, fmt.Errorf("no saved credentials found for %s", kind)
	}
	sharedRef := sharedConnectorSecretRef(kind)
	// Migrate legacy per-bot SecretRef into the shared ref so both Bots stay synced.
	if prof.SecretRef != "" && prof.SecretRef != sharedRef && m.secrets != nil {
		if raw, err := m.secrets.Get(prof.SecretRef); err == nil && strings.TrimSpace(raw) != "" {
			if err := m.secrets.Set(sharedRef, strings.TrimSpace(raw)); err == nil {
				m.clearOAuthRefreshFailure(sharedRef)
				prof.SecretRef = sharedRef
			}
		}
	}
	if prof.SecretRef == "" {
		prof.SecretRef = sharedRef
	}
	cfg := ConnectorConfig{
		Kind:      kind,
		Enabled:   true,
		Target:    prof.Target,
		SecretRef: prof.SecretRef,
		Settings:  cloneStringMap(prof.Settings),
	}
	replaced := false
	for i := range bot.Connectors {
		if bot.Connectors[i].Kind == kind {
			bot.Connectors[i] = cfg
			replaced = true
			break
		}
	}
	if !replaced {
		bot.Connectors = append(bot.Connectors, cfg)
	}
	markOfferCardsConnectedLocked(bot, kind)
	if m.sharedConnectors == nil {
		m.sharedConnectors = map[ConnectorKind]SharedConnectorProfile{}
	}
	prof.UpdatedAt = time.Now().UTC()
	m.sharedConnectors[kind] = prof
	err := m.store.SaveBot(bot)
	if err == nil {
		_ = m.saveRegistryLocked()
	}
	m.endEdit()
	if err == nil {
		m.reconcileConnectors()
		m.notifyChange()
	}
	return cfg, err
}

func markOfferCardsConnectedLocked(bot *Bot, kind ConnectorKind) bool {
	if bot == nil || kind == "" {
		return false
	}
	changed := false
	for ci := range bot.Chats {
		for mi := range bot.Chats[ci].Messages {
			msg := &bot.Chats[ci].Messages[mi]
			if msg.Kind == "offer_connect" && msg.OfferKind() == kind && msg.OfferStatus != "connected" {
				msg.OfferStatus = "connected"
				changed = true
			}
		}
	}
	return changed
}

// OfferConnector inserts an inline "Connect Service" card into chatID (or the bot's
// Home Chat when chatID is empty). If the bot is already connected, it returns
// alreadyConnected=true and inserts no card. Pending duplicate offers for the same
// service in the same chat are updated in place instead of spamming cards.
func (m *Manager) OfferConnector(botID, chatID string, kind ConnectorKind, reason string) (BotMessage, bool, error) {
	if kind == "" {
		return BotMessage{}, false, errors.New("connector kind is required")
	}
	if err := m.beginEdit(); err != nil {
		return BotMessage{}, false, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return BotMessage{}, false, errors.New("bot not found")
	}
	if m.connectors.Connected(bot, kind) {
		m.endEdit()
		return BotMessage{}, true, nil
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
	reason = strings.TrimSpace(reason)
	// Deduplicate an existing pending card for the same service in the same chat.
	for i := len(bot.Chats[chatIdx].Messages) - 1; i >= 0; i-- {
		existing := &bot.Chats[chatIdx].Messages[i]
		if existing.Kind == "offer_connect" && existing.OfferKind() == kind && (existing.OfferStatus == "" || existing.OfferStatus == "pending" || (liveChannel(kind) && existing.OfferStatus == "connected")) {
			existing.OfferStatus = "pending"
			if reason != "" {
				existing.Text = reason
			}
			msgCopy := *existing
			err := m.store.SaveBotChats(bot)
			m.endEdit()
			if err == nil {
				m.notifyChange()
			}
			return msgCopy, false, err
		}
	}
	msg := BotMessage{
		ID:            "msg-" + newID(),
		Kind:          "offer_connect",
		BotID:         bot.ID,
		ConnectorKind: kind,
		OfferStatus:   "pending",
		Text:          reason,
		CreatedAt:     time.Now().UTC(),
	}
	// If a streaming assistant placeholder is currently the last message in this chat,
	// insert the offer card directly ABOVE it (matching Orca's card-above-reply UX).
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
	return msg, false, err
}

// UpdateOfferConnectStatus updates an inline offer_connect card's status
// ("dismissed", "pending", or "connected") and persists chats.json.
func (m *Manager) UpdateOfferConnectStatus(botID, chatID, msgID, status string) error {
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	found := false
	for ci := range bot.Chats {
		if chatID != "" && bot.Chats[ci].ID != chatID {
			continue
		}
		for mi := range bot.Chats[ci].Messages {
			if bot.Chats[ci].Messages[mi].ID == msgID {
				bot.Chats[ci].Messages[mi].OfferStatus = status
				bot.Chats[ci].UpdatedAt = time.Now().UTC()
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	if !found {
		m.endEdit()
		return errors.New("offer card not found")
	}
	err := m.store.SaveBotChats(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// RemoveConnector deletes all configured connectors of kind from a bot and reconciles live loops.
func (m *Manager) RemoveConnector(botID string, kind ConnectorKind) error {
	return m.RemoveConnectorByID(botID, kind, "")
}

// RemoveConnectorByID deletes one specific connector instance when id is non-empty,
// or all connectors matching kind when id is empty.
func (m *Manager) RemoveConnectorByID(botID string, kind ConnectorKind, id string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	id = strings.TrimSpace(id)
	bot.Connectors = slices.DeleteFunc(bot.Connectors, func(c ConnectorConfig) bool {
		if id != "" {
			if kind != "" && c.Kind != kind {
				return false
			}
			return c.Key() == id
		}
		return c.Kind == kind
	})
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.reconcileConnectors()
		m.notifyChange()
	}
	return err
}

// RotateWebhookSecret generates a new HMAC-SHA256 signing secret in SecretStore.
func (m *Manager) RotateWebhookSecret(botID string) (string, error) {
	if err := m.beginEdit(botID); err != nil {
		return "", err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return "", errors.New("bot not found")
	}
	idx := -1
	for i := range bot.Connectors {
		if bot.Connectors[i].Kind == ConnectorWebhook {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.endEdit()
		return "", errors.New("webhook connector not configured")
	}
	ref := bot.Connectors[idx].SecretRef
	needSave := false
	if ref == "" {
		// Persist the generated SecretRef so peers and WebhookHandler resolve the rotated secret from connectors.json.
		ref = fmt.Sprintf("bot/%s/connector/%s", bot.Slug, ConnectorWebhook)
		bot.Connectors[idx].SecretRef = ref
		needSave = true
	}
	newSec := GenerateSecret()
	if err := m.secrets.Set(ref, newSec); err != nil {
		m.endEdit()
		return "", err
	}
	if needSave {
		if err := m.store.SaveBot(bot); err != nil {
			m.endEdit()
			return "", err
		}
	}
	slug := bot.Slug
	m.endEdit()
	_ = m.recordActivity(slug, ActivityEntry{
		Trigger: "Webhook security",
		Summary: "Rotated HMAC-SHA256 signing secret in OS Keychain",
		Status:  "ok",
	})
	m.notifyChange()
	return newSec, nil
}
