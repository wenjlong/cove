package bots

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// CreateBot creates a new persistent Bot from a template or from scratch.
func (m *Manager) CreateBot(in CreateBotInput) (*Bot, error) {
	name := strings.TrimSpace(in.Name)
	var tpl *BotTemplate
	if in.TemplateID != "" {
		for _, candidate := range BuiltInTemplates() {
			if candidate.ID == in.TemplateID {
				c := candidate
				tpl = &c
				break
			}
		}
	}
	if name == "" {
		if tpl != nil {
			name = tpl.Name
		} else {
			name = "Assistant"
		}
	}
	baseSlug := SanitizeSlug(name)
	slug := baseSlug
	if err := m.beginEdit(); err != nil {
		return nil, err
	}
	exists := func(s string) bool {
		for _, b := range m.bots {
			if b.Slug == s {
				return true
			}
		}
		return false
	}
	if exists(slug) {
		slug = baseSlug + "-" + newID()[:4]
	}

	provider := strings.TrimSpace(in.Provider)
	if provider == "" {
		provider = "claude"
	}
	perm := strings.TrimSpace(in.PermissionMode)
	if perm == "" {
		perm = "Ask for approval"
	}
	owner := strings.TrimSpace(in.OwnerName)
	if owner == "" {
		owner = "Owner"
	}

	soul := strings.TrimSpace(in.Purpose)
	heartbeat := "# HEARTBEAT.md\n- Check pending Needs-You items and active worktrees when idle"
	var abilities []string
	var autos []Automation
	if tpl != nil {
		if soul == "" {
			soul = tpl.Soul
		} else {
			soul = fmt.Sprintf("# %s\n\n%s\n\n%s", name, soul, tpl.Soul)
		}
		heartbeat = tpl.Heartbeat
		abilities = slices.Clone(tpl.Abilities)
		for _, a := range tpl.Automations {
			cp := a
			cp.ID = a.ID + "-" + newID()[:4]
			cp.Enabled = false // Template automations start paused by design.
			autos = append(autos, cp)
		}
	} else {
		if soul == "" {
			soul = fmt.Sprintf("# %s\n\nYou are %s, a persistent teammate running locally in Cove.", name, name)
		} else {
			soul = fmt.Sprintf("# %s\n\n%s", name, soul)
		}
	}

	avatar := strings.TrimSpace(in.Avatar)
	if avatar == "" && tpl != nil {
		avatar = tpl.Avatar
	}
	if avatar == "" {
		avatar = "whale"
	}
	host := strings.TrimSpace(in.Host)
	if host == "" {
		host = "local"
	}

	welcomeText := strings.TrimSpace(in.WelcomeText)
	if welcomeText == "" {
		welcomeText = fmt.Sprintf("Hello, I'm **%s**. Tell me your first real task — code changes always run in an isolated git worktree, and template schedules stay paused until you toggle them on.", name)
	}

	now := time.Now().UTC()
	bot := &Bot{
		ID:             slug,
		Name:           name,
		Slug:           slug,
		Avatar:         avatar,
		Host:           host,
		Purpose:        strings.TrimSpace(in.Purpose),
		Provider:       provider,
		Model:          strings.TrimSpace(in.Model),
		Effort:         strings.TrimSpace(in.Effort),
		ServiceTier:    strings.TrimSpace(in.ServiceTier),
		PermissionMode: perm,
		AllowedRepos:   slices.Clone(in.AllowedRepos),
		Abilities:      abilities,
		TidyUp:         true,
		LookAround:     false,
		AutoMemory:     true,
		WhoCanAsk: []AllowedUser{
			{ID: "owner", Name: owner, Role: "Owner", Source: "All channels"},
		},
		Automations: autos,
		Memories: []MemoryEntry{
			{
				ID:   "mem-init",
				Date: now.Format("2006-01-02"),
				Fact: fmt.Sprintf("Initialized bot home at %s", m.store.BotDir(slug)),
			},
		},
		Soul:      soul,
		Heartbeat: heartbeat,
		Chats: []BotChat{
			{
				ID:        "home-" + slug,
				Title:     "Home Chat",
				Origin:    "Home",
				UpdatedAt: now,
				Messages: []BotMessage{
					{
						ID:        "msg-" + newID(),
						Kind:      "assistant",
						BotID:     slug,
						Text:      welcomeText,
						CreatedAt: now,
					},
				},
			},
		},
	}

	if err := m.store.SaveBot(bot); err != nil {
		m.endEdit()
		return nil, err
	}
	_ = m.store.AppendActivity(bot.Slug, ActivityEntry{
		Trigger: "Created",
		Summary: fmt.Sprintf("Initialized %s (%s) in %s", bot.Name, bot.Provider, m.store.BotDir(bot.Slug)),
		Status:  "ok",
	})
	bot.Activity = m.store.loadActivityLocked(m.store.BotDir(bot.Slug), 50)

	m.bots = append(m.bots, bot)
	m.endEdit()
	m.notifyChange()
	return bot, nil
}

// ImportFromDir imports a bot read-only from Orca or OpenClaw and registers it in Manager.
func (m *Manager) ImportFromDir(source, dir, ownerName, provider, model string) (*Bot, ImportCandidate, error) {
	if err := m.beginEdit(); err != nil {
		return nil, ImportCandidate{}, err
	}
	bot, cand, err := ImportBotFromDir(m.store, source, dir, ownerName, provider, model)
	if err != nil {
		m.endEdit()
		return nil, cand, err
	}
	m.bots = append(m.bots, bot)
	m.endEdit()
	m.notifyChange()
	return bot, cand, nil
}

// UpdateSoul saves a bot's SOUL.md atomically.
func (m *Manager) UpdateSoul(botID, soul string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	previous := bot.Soul
	bot.Soul = soul
	err := m.store.SaveBot(bot)
	if err != nil {
		bot.Soul = previous
	}
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// UpdateHeartbeat saves a bot's HEARTBEAT.md atomically.
func (m *Manager) UpdateHeartbeat(botID, hb string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	previous := bot.Heartbeat
	bot.Heartbeat = hb
	err := m.store.SaveBot(bot)
	if err != nil {
		bot.Heartbeat = previous
	}
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// TogglePause pauses or resumes a bot.
func (m *Manager) TogglePause(botID string) (bool, error) {
	if err := m.beginEdit(botID); err != nil {
		return false, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return false, errors.New("bot not found")
	}
	bot.Paused = !bot.Paused
	paused := bot.Paused
	if paused {
		m.cancelGoalsLocked(bot.ID)
	}
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.reconcileConnectors()
		m.notifyChange()
	}
	return paused, err
}

// SetPermissionMode updates a bot's permission guardrail.
func (m *Manager) SetPermissionMode(botID, mode string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	bot.PermissionMode = mode
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// SetAllowedRepos updates the list of repository names this Bot is authorized to access.
func (m *Manager) SetAllowedRepos(botID string, repos []string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	clean := make([]string, 0, len(repos))
	seen := make(map[string]bool, len(repos))
	for _, r := range repos {
		r = strings.TrimSpace(r)
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		clean = append(clean, r)
	}
	bot.AllowedRepos = clean
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// AddAbility registers a reusable Bot skill and writes abilities/<slug>/SKILL.md on disk.
func (m *Manager) AddAbility(botID, name, instructions string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("empty ability name")
	}
	slug := SanitizeSlug(name)
	if err := m.beginEdit(); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	err := m.store.addAbility(bot, name, slug, instructions)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// RemoveAbility removes a skill tag and deletes its abilities/<slug>/ directory.
func (m *Manager) RemoveAbility(botID, name string) error {
	slug := SanitizeSlug(name)
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	bot.Abilities = slices.DeleteFunc(bot.Abilities, func(v string) bool {
		return v == name || SanitizeSlug(v) == slug
	})
	_ = os.RemoveAll(filepath.Join(m.store.BotDir(bot.Slug), "abilities", slug))
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// SetAgentAndModel updates a bot's provider, model, thinking effort, and speed tier.
// If the provider changes, existing CLI session IDs are cleared so the next turn starts cleanly.
func (m *Manager) SetAgentAndModel(botID, provider, model, effort, serviceTier string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	serviceTier = strings.TrimSpace(serviceTier)
	providerChanged := provider != "" && !strings.EqualFold(bot.Provider, provider)
	if provider != "" {
		bot.Provider = provider
	}
	bot.Model = model
	bot.Effort = effort
	bot.ServiceTier = serviceTier
	if providerChanged {
		for i := range bot.Chats {
			bot.Chats[i].SessionID = ""
		}
		for i := range bot.Workers {
			bot.Workers[i].SessionID = ""
		}
	}
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// SetDistillModel updates the optional provider and model used for background
// memory distillation. Passing empty provider and model restores "follow bot model".
func (m *Manager) SetDistillModel(botID, provider, model string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	bot.DistillProvider = strings.TrimSpace(provider)
	bot.DistillModel = strings.TrimSpace(model)
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// ToggleUpkeep toggles TidyUp, LookAround, or AutoMemory on a bot.
func (m *Manager) ToggleUpkeep(botID, field string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	switch field {
	case "tidy_up":
		bot.TidyUp = !bot.TidyUp
	case "look_around":
		bot.LookAround = !bot.LookAround
	case "auto_memory":
		bot.AutoMemory = !bot.AutoMemory
	}
	err := m.store.SaveBot(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// DeleteBot removes a bot from disk and memory, and prunes it from any BotGroup memberships.
func (m *Manager) DeleteBot(botID string) error {
	if err := m.beginEdit(); err != nil {
		return err
	}
	idx := -1
	var target *Bot
	for i, b := range m.bots {
		if b.ID == botID || b.Slug == botID {
			idx = i
			target = b
			break
		}
	}
	if idx < 0 || target == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	slug := target.Slug
	id := target.ID
	if err := m.store.DeleteBot(slug); err != nil {
		m.endEdit()
		return err
	}
	m.cancelGoalsLocked(id)
	delete(m.goals, id)
	delete(m.distillStatus, id)
	m.bots = slices.Delete(m.bots, idx, idx+1)

	groupsChanged := false
	for gi := range m.groups {
		prevLen := len(m.groups[gi].MemberBotIDs)
		m.groups[gi].MemberBotIDs = slices.DeleteFunc(m.groups[gi].MemberBotIDs, func(mid string) bool {
			return mid == id || mid == slug
		})
		if len(m.groups[gi].MemberBotIDs) != prevLen {
			groupsChanged = true
		}
		if m.groups[gi].ReplyMode == id || m.groups[gi].ReplyMode == slug {
			m.groups[gi].ReplyMode = "mention"
			groupsChanged = true
		}
	}
	var saveErr error
	if groupsChanged {
		saveErr = m.saveGroupsLocked()
	}
	m.endEdit()
	if saveErr != nil {
		return saveErr
	}
	m.reconcileConnectors()
	m.notifyChange()
	return nil
}
