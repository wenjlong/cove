package bots

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
)

// ToggleAutomation enables or pauses one automation rule.
func (m *Manager) ToggleAutomation(botID, autoID string) (bool, error) {
	if err := m.beginEdit(botID); err != nil {
		return false, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return false, errors.New("bot not found")
	}
	enabled := false
	found := false
	for i := range bot.Automations {
		if bot.Automations[i].ID == autoID {
			bot.Automations[i].Enabled = !bot.Automations[i].Enabled
			enabled = bot.Automations[i].Enabled
			found = true
			break
		}
	}
	if !found {
		m.endEdit()
		return false, errors.New("automation not found")
	}
	err := m.store.SaveBotAutomations(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return enabled, err
}

// AddAutomation appends a new scheduled or event automation to a bot.
func (m *Manager) AddAutomation(botID string, auto Automation) (Automation, error) {
	if err := m.beginEdit(botID); err != nil {
		return Automation{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return Automation{}, errors.New("bot not found")
	}
	if auto.ID == "" {
		auto.ID = "au-" + newID()[:6]
	}
	if auto.Trigger == "" {
		if auto.Once {
			auto.Trigger = "Once"
		} else {
			auto.Trigger = "Schedule"
		}
	}
	bot.Automations = append([]Automation{auto}, bot.Automations...)
	err := m.store.SaveBotAutomations(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return auto, err
}

// UpdateAutomation edits an existing automation rule in place and persists it.
func (m *Manager) UpdateAutomation(botID, autoID string, mutate func(*Automation)) (Automation, error) {
	if err := m.beginEdit(botID); err != nil {
		return Automation{}, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return Automation{}, errors.New("bot not found")
	}
	var updated Automation
	found := false
	for i := range bot.Automations {
		if bot.Automations[i].ID == autoID {
			if mutate != nil {
				mutate(&bot.Automations[i])
			}
			updated = bot.Automations[i]
			found = true
			break
		}
	}
	if !found {
		m.endEdit()
		return Automation{}, errors.New("automation not found")
	}
	err := m.store.SaveBotAutomations(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return updated, err
}

// DeleteAutomation removes an automation rule by ID.
func (m *Manager) DeleteAutomation(botID, autoID string) error {
	if err := m.beginEdit(botID); err != nil {
		return err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return errors.New("bot not found")
	}
	before := len(bot.Automations)
	bot.Automations = slices.DeleteFunc(bot.Automations, func(a Automation) bool { return a.ID == autoID })
	if len(bot.Automations) == before {
		m.endEdit()
		return errors.New("automation not found")
	}
	err := m.store.SaveBotAutomations(bot)
	m.endEdit()
	if err == nil {
		m.notifyChange()
	}
	return err
}

// SyncBotSidecars reloads automations.json, MEMORY.md, and items.json from disk
// for botID when an external CLI or sandboxed agent wrote them directly, updating
// in-memory state and notifying UI subscribers if anything changed.
func (m *Manager) SyncBotSidecars(botID string) bool {
	m.mu.RLock()
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.mu.RUnlock()
		return false
	}
	slug := bot.Slug
	m.mu.RUnlock()
	return m.syncSlugSidecars(slug)
}

// SyncAllSidecars refreshes sidecar files across all loaded bots so the background
// Scheduler and UI stay in sync even when a sandboxed agent writes directly to disk.
func (m *Manager) SyncAllSidecars() bool {
	refreshed := m.SyncWorkspace()
	m.mu.RLock()
	slugs := make([]string, 0, len(m.bots))
	for _, b := range m.bots {
		slugs = append(slugs, b.Slug)
	}
	m.mu.RUnlock()
	changed := refreshed
	for _, slug := range slugs {
		if m.syncSlugSidecars(slug) {
			changed = true
		}
	}
	return changed
}

func (m *Manager) syncSlugSidecars(slug string) bool {
	changed := false
	// Drain any connector offer cards queued by sandboxed agents (when 127.0.0.1 was blocked).
	for _, off := range m.store.DrainPendingOffers(slug) {
		if off.Kind != "" {
			if _, already, err := m.OfferConnector(slug, off.ChatID, off.Kind, off.Reason); err == nil && !already {
				changed = true
			}
		}
	}
	m.mu.Lock()
	var notices []BotMessage
	var home string
	bot := m.findBotLocked(slug)
	if bot != nil {
		if m.syncGoalsLocked(bot) {
			changed = true
		}
		// Goal edits can advance the local revision before the resident writes the chat.
		if latest := m.goals[bot.ID].NoticeID; latest != "" && len(bot.Chats) > 0 && !slices.ContainsFunc(bot.Chats[0].Messages, func(msg BotMessage) bool { return msg.ID == latest }) {
			home = bot.Chats[0].ID
			notices = m.store.syncGoalNotices(bot)
			changed = changed || len(notices) > 0
		}
		if refreshed, err := m.store.refreshSidecars(bot); err == nil && refreshed {
			changed = true
		}
	}
	m.mu.Unlock()
	for _, msg := range notices {
		m.notifyDelivery(bot, home, bot.Name, msg.Text)
	}
	if changed {
		m.notifyChange()
	}
	return changed
}

func runPrecheckCommand(ctx context.Context, cmdStr, workDir string) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", cmdStr)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", cmdStr)
	}
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = workDir
	}
	return cmd.Run()
}

// SilentReplyToken is the explicit sentinel an unattended bot run returns when
// nothing requires user attention and no chat message or notification should be sent.
const SilentReplyToken = "NO_REPLY"

func stripSilentTokenDecorators(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "`*_\"'“”‘’[]()<>")
	s = strings.TrimRight(s, ".!。！:：")
	return strings.TrimSpace(s)
}

// IsSilentReply reports whether an unattended Look-around or silent automation
// response indicates "nothing to report" and should stay silent in Home Chat.
func IsSilentReply(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	norm := stripSilentTokenDecorators(trimmed)
	if strings.EqualFold(norm, SilentReplyToken) ||
		strings.EqualFold(norm, "HEARTBEAT_OK") ||
		strings.EqualFold(norm, "OK") {
		return true
	}
	// Belt-and-suspenders: if a provider failed to emit tool events and a brief
	// narration line precedes a standalone explicit sentinel line, treat it as silent.
	// Plain "OK" is intentionally excluded here so real alerts ending in "OK" are never dropped.
	lines := strings.Split(trimmed, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		last := stripSilentTokenDecorators(line)
		return strings.EqualFold(last, SilentReplyToken) || strings.EqualFold(last, "HEARTBEAT_OK")
	}
	return false
}

// RunAutomation executes an automation (manual RunNow or scheduled tick) and logs activity.
func (m *Manager) RunAutomation(botID, autoID string, manual bool) (ActivityEntry, error) {
	return m.RunAutomationWithContext(botID, autoID, manual, "")
}

// RunAutomationWithContext executes an automation with optional extra event context
// (e.g. a newly observed GitHub PR or Linear issue) and notifies desktop listeners.
func (m *Manager) RunAutomationWithContext(botID, autoID string, manual bool, extraContext string) (ActivityEntry, error) {
	return m.runAutomation(botID, autoID, manual, extraContext, nil)
}

// Return with the workspace locked so the launch and its bookkeeping use the same rule.
func (m *Manager) beginAutomation(botID, autoID string, manual bool) (*Bot, *Automation, error) {
	if err := m.beginEdit(botID); err != nil {
		return nil, nil, err
	}
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.endEdit()
		return nil, nil, errors.New("bot not found")
	}
	idx := slices.IndexFunc(bot.Automations, func(a Automation) bool { return a.ID == autoID })
	if idx < 0 {
		m.endEdit()
		return nil, nil, errors.New("automation not found")
	}
	target := &bot.Automations[idx]
	if !manual && (bot.Paused || !target.Enabled) {
		m.endEdit()
		return nil, nil, errors.New("bot paused or automation disabled")
	}
	return bot, target, nil
}

func (m *Manager) runAutomation(botID, autoID string, manual bool, extraContext string, seenEvents []string) (ActivityEntry, error) {
	bot, target, err := m.beginAutomation(botID, autoID, manual)
	if err != nil {
		return ActivityEntry{}, err
	}
	precheck := strings.TrimSpace(target.Precheck)
	slug, label := bot.Slug, target.Title
	workDir := m.store.BotDir(slug)

	// Optional cheap shell precheck gate: non-zero exit skips LLM invocation without burning tokens.
	if !manual && precheck != "" {
		m.endEdit()
		preCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		preErr := runPrecheckCommand(preCtx, precheck, workDir)
		cancel()
		if preErr != nil {
			now := time.Now().UTC()
			entry := ActivityEntry{
				ID:      "act-" + newID(),
				Time:    now,
				Trigger: "Precheck skipped · " + label,
				Summary: fmt.Sprintf("Skipped automation %q (skipped_precheck: %v).", label, preErr),
				Status:  "ok",
			}
			_ = m.recordActivity(slug, entry)
			m.notifyChange()
			return entry, nil
		}
		// A precheck may take a minute. The owner can pause the bot while it runs.
		bot, target, err = m.beginAutomation(botID, autoID, manual)
		if err != nil {
			return ActivityEntry{}, err
		}
	}
	// A cancelled poll must not consume events that can run after resume.
	if seenEvents != nil {
		target.SeenEvents = seenEvents
	}
	now := time.Now().UTC()
	target.LastRunAt = now
	if manual {
		target.LastRun = "Just now (manual)"
	} else {
		target.LastRun = now.Format("15:04")
	}
	label = target.Title
	silentWhenOK := target.SilentWhenOK
	prompt := strings.TrimSpace(target.Prompt)
	if prompt == "" {
		prompt = label
	}
	slug = bot.Slug
	botCopy := *bot
	botCopy.Memories = slices.Clone(bot.Memories)
	botCopy.AllowedRepos = slices.Clone(bot.AllowedRepos)
	homeChatID := ""
	if len(bot.Chats) > 0 {
		homeChatID = bot.Chats[0].ID
	}
	execFn := m.executor
	var msgID string
	// Silent automations must not pre-insert a placeholder bubble in Home Chat;
	// only append a message after the run confirms actionable output or an error.
	if execFn != nil && homeChatID != "" && !silentWhenOK {
		msg := BotMessage{
			ID:           "auto-" + newID(),
			Kind:         "assistant",
			TriggerKind:  TriggerAutomation,
			TriggerLabel: label,
			BotID:        bot.ID,
			Streaming:    true,
			CreatedAt:    now,
		}
		msgID = msg.ID
		bot.Chats[0].Messages = append(bot.Chats[0].Messages, msg)
		bot.Chats[0].UpdatedAt = now
	}
	err = m.store.SaveBot(bot)
	m.endEdit()
	if err != nil {
		return ActivityEntry{}, err
	}
	prefix := "Schedule"
	if manual {
		prefix = "Manual run"
	}
	if execFn != nil {
		fullPrompt := fmt.Sprintf("Scheduled automation [%s]:\n%s", label, prompt)
		if strings.TrimSpace(extraContext) != "" {
			fullPrompt = fmt.Sprintf("Event-triggered automation [%s]:\n%s\n\n%s", label, strings.TrimSpace(extraContext), prompt)
		}
		if silentWhenOK {
			fullPrompt += "\n\nSilent mode is enabled: do not emit pre-tool narration or routine status updates. Only reply if there is something actionable or abnormal to report; otherwise reply with exactly " + SilentReplyToken + "."
		}
		m.bgWG.Add(1)
		go func(bSnap Bot, bID, cID, mID, trigLabel, pText, wDir string, silent bool) {
			defer m.bgWG.Done()
			runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			out, runErr := execFn(runCtx, &bSnap, pText, wDir)
			if runErr == nil {
				// Strip and persist <remember> tags before evaluating silence so saving
				// a memory during a quiet check does not force a chat notification.
				out, _ = m.ExtractAndSaveAutoMemories(bID, out)
				if silent && IsSilentReply(out) {
					_ = m.recordActivity(bSnap.Slug, ActivityEntry{
						Trigger: prefix + " · " + trigLabel,
						Summary: fmt.Sprintf("Silent · automation %q found nothing to report.", trigLabel),
						Status:  "ok",
					})
					m.notifyChange()
					return
				}
			}
			status := "ok"
			summary := fmt.Sprintf("Completed automation %q via %s.", trigLabel, bSnap.Provider)
			if runErr != nil {
				status = "error"
				summary = fmt.Sprintf("Automation %q failed: %v", trigLabel, runErr)
				if strings.TrimSpace(out) == "" {
					out = summary
				}
			} else if strings.TrimSpace(out) == "" {
				out = summary
			}
			finalText := strings.TrimSpace(out)
			if cID != "" {
				if mID != "" {
					_ = m.UpdateChatMessage(bID, cID, mID, func(bm *BotMessage) {
						bm.Streaming = false
						bm.Failed = runErr != nil
						bm.TriggerKind = TriggerAutomation
						bm.TriggerLabel = trigLabel
						bm.Text = finalText
					}, true)
				} else {
					_, _ = m.AppendChatMessage(bID, cID, BotMessage{
						ID:           "auto-" + newID(),
						Kind:         "assistant",
						TriggerKind:  TriggerAutomation,
						TriggerLabel: trigLabel,
						BotID:        bID,
						Failed:       runErr != nil,
						Text:         finalText,
					})
				}
			}
			_ = m.recordActivity(bSnap.Slug, ActivityEntry{
				Trigger: prefix + " · " + trigLabel,
				Summary: summary,
				Status:  status,
			})
			m.notifyDelivery(&bSnap, cID, bSnap.Name+" · "+trigLabel, strings.TrimSpace(out))
			m.notifyChange()
		}(botCopy, botCopy.ID, homeChatID, msgID, label, fullPrompt, workDir, silentWhenOK)
		entry := ActivityEntry{
			ID:      "act-" + newID(),
			Time:    now,
			Trigger: prefix + " · " + label,
			Summary: fmt.Sprintf("Started live automation %q (%s).", label, botCopy.Provider),
			Status:  "ok",
		}
		_ = m.recordActivity(slug, entry)
		m.notifyChange()
		return entry, nil
	}
	entry := ActivityEntry{
		ID:      "act-" + newID(),
		Time:    now,
		Trigger: prefix + " · " + label,
		Summary: fmt.Sprintf("Completed automation %q on local cove-serve runtime.", label),
		Status:  "ok",
	}
	_ = m.recordActivity(slug, entry)
	m.notifyChange()
	return entry, nil
}

// RunLookAround executes a Bot's HEARTBEAT.md idle check when LookAround and a live executor are enabled.
func (m *Manager) RunLookAround(botID string) error {
	m.mu.RLock()
	bot := m.findBotLocked(botID)
	exec := m.executor
	if bot == nil || bot.Paused || !bot.LookAround || exec == nil {
		m.mu.RUnlock()
		return nil
	}
	hb := strings.TrimSpace(bot.Heartbeat)
	if hb == "" {
		m.mu.RUnlock()
		return nil
	}
	botCopy := *bot
	botCopy.Memories = slices.Clone(bot.Memories)
	botCopy.AllowedRepos = slices.Clone(bot.AllowedRepos)
	homeChatID := ""
	if len(bot.Chats) > 0 {
		homeChatID = bot.Chats[0].ID
	}
	m.mu.RUnlock()

	workDir := m.store.BotDir(botCopy.Slug)
	_ = os.MkdirAll(workDir, 0o700)
	m.bgWG.Add(1)
	go func() {
		defer m.bgWG.Done()
		runCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		out, err := exec(runCtx, &botCopy, "Idle Look-around checklist (HEARTBEAT.md). Only report actionable items; do not emit pre-tool narration or status updates. If nothing needs attention, reply with exactly "+SilentReplyToken+".\n\n"+hb, workDir)
		status := "ok"
		summary := "Silent · nothing needed attention"
		if err != nil {
			status = "warn"
			summary = fmt.Sprintf("Look-around error: %v", err)
		} else {
			out, _ = m.ExtractAndSaveAutoMemories(botCopy.ID, out)
			if trimmed := strings.TrimSpace(out); !IsSilentReply(trimmed) && homeChatID != "" {
				_, _ = m.AppendChatMessage(botCopy.ID, homeChatID, BotMessage{
					ID:          "look-" + newID(),
					Kind:        "assistant",
					TriggerKind: TriggerLookAround,
					BotID:       botCopy.ID,
					Text:        trimmed,
				})
				m.notifyDelivery(&botCopy, homeChatID, botCopy.Name+" · Look around", trimmed)
				summary = "Reported Look-around findings to Home Chat"
			}
		}
		_ = m.recordActivity(botCopy.Slug, ActivityEntry{
			Trigger: "Look around",
			Summary: summary,
			Status:  status,
		})
		m.notifyChange()
	}()
	return nil
}

// WaitBackgroundRuns blocks until all in-flight asynchronous automation and look-around
// goroutines finish persisting their trailing activity records.
func (m *Manager) WaitBackgroundRuns() {
	m.bgWG.Wait()
}
