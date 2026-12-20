package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// TidyUpResult summarizes a semantic or exact-dedup memory consolidation pass.
type TidyUpResult struct {
	BeforeCount int
	AfterCount  int
	Removed     int
	Added       int
	UsedLLM     bool
	Summary     string
}

var secretFactPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{12,}`),
	regexp.MustCompile(`(?i)\bgithub_pat_[A-Za-z0-9_]{16,}`),
	regexp.MustCompile(`(?i)\bsk-(proj-|ant-)?[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`(?i)\bxox[baprs]-[A-Za-z0-9-]{12,}`),
	regexp.MustCompile(`(?i)\blin_api_[A-Za-z0-9]{12,}`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._-]{16,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)\b(api[_-]?key|access[_-]?token|client[_-]?secret|password|passwd)\s*[:=]\s*\S{8,}`),
}

// LooksLikeSecretFact reports whether a candidate memory entry appears to contain
// a credential, API token, or private key so MEMORY.md never stores secrets.
func LooksLikeSecretFact(fact string) bool {
	s := strings.TrimSpace(fact)
	if s == "" {
		return false
	}
	for _, re := range secretFactPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func sanitizeMemoryFact(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	if s == "" || len([]rune(s)) > 240 || LooksLikeSecretFact(s) {
		return ""
	}
	return s
}

func extractJSONObject(raw string) string {
	trimmed := strings.TrimSpace(raw)
	// Strip markdown ```json ... ``` fences if present.
	if idx := strings.Index(trimmed, "```"); idx >= 0 {
		rest := trimmed[idx+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			trimmed = strings.TrimSpace(rest[:end])
		}
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start >= 0 && end > start {
		return trimmed[start : end+1]
	}
	return ""
}

func (m *Manager) acquireDistillSlot(botID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.distillBusy == nil {
		m.distillBusy = map[string]bool{}
	}
	if m.distillBusy[botID] {
		return false
	}
	m.distillBusy[botID] = true
	return true
}

func (m *Manager) releaseDistillSlot(botID string) {
	m.mu.Lock()
	delete(m.distillBusy, botID)
	m.mu.Unlock()
}

// DistillStatus returns the latest background memory distillation state for botID.
func (m *Manager) DistillStatus(botID string) DistillStatus {
	if m == nil || botID == "" {
		return DistillStatus{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if st, ok := m.distillStatus[botID]; ok {
		return st
	}
	if b := m.findBotLocked(botID); b != nil {
		return m.distillStatus[b.ID]
	}
	return DistillStatus{}
}

// DistillStatuses returns a shallow copy of all non-idle per-bot distillation statuses.
func (m *Manager) DistillStatuses() map[string]DistillStatus {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.distillStatus) == 0 {
		return nil
	}
	out := make(map[string]DistillStatus, len(m.distillStatus))
	for k, v := range m.distillStatus {
		if v.State != DistillStateIdle {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (m *Manager) setDistillStatus(botID string, st DistillStatus) {
	if m == nil || botID == "" {
		return
	}
	m.mu.Lock()
	if m.distillStatus == nil {
		m.distillStatus = map[string]DistillStatus{}
	}
	m.distillStatus[botID] = st
	m.mu.Unlock()
	m.notifyChange()
}

// ScheduleAutoDistill triggers an asynchronous, per-chat throttled LLM memory
// distillation pass after a completed chat turn when AutoMemory is enabled.
func (m *Manager) ScheduleAutoDistill(botID, chatID string) {
	if m == nil || botID == "" || chatID == "" {
		return
	}
	m.mu.Lock()
	bot := m.findBotLocked(botID)
	if bot == nil || !bot.AutoMemory || bot.Paused || m.executor == nil {
		m.mu.Unlock()
		return
	}
	key := bot.ID + ":" + chatID
	if m.lastDistillAt == nil {
		m.lastDistillAt = map[string]time.Time{}
	}
	if time.Since(m.lastDistillAt[key]) < 90*time.Second {
		m.mu.Unlock()
		return
	}
	m.lastDistillAt[key] = time.Now()
	resolvedID := bot.ID
	m.mu.Unlock()

	m.bgWG.Add(1)
	go func() {
		defer m.bgWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		_, _, _ = m.DistillChatMemories(ctx, resolvedID, chatID)
	}()
}

type distillDeltaResponse struct {
	Add    []string `json:"add"`
	Forget []string `json:"forget"`
}

// DistillChatMemories inspects undistilled user/assistant exchanges in a chat
// using the Bot's local CLI executor to extract durable cross-session preferences
// or repo rules into MEMORY.md and drop facts explicitly superseded by the owner.
func (m *Manager) DistillChatMemories(ctx context.Context, botID, chatID string) (added int, forgotten int, err error) {
	m.mu.RLock()
	bot := m.findBotLocked(botID)
	exec := m.executor
	if bot == nil {
		m.mu.RUnlock()
		return 0, 0, errors.New("bot not found")
	}
	if !bot.AutoMemory || bot.Paused || exec == nil {
		m.mu.RUnlock()
		return 0, 0, nil
	}
	var chat *BotChat
	for i := range bot.Chats {
		if bot.Chats[i].ID == chatID || (chatID == "" && i == 0) {
			cp := bot.Chats[i]
			chat = &cp
			break
		}
	}
	if chat == nil {
		m.mu.RUnlock()
		return 0, 0, nil
	}
	botCopy := *bot
	botCopy.Memories = slices.Clone(bot.Memories)
	botCopy.AllowedRepos = slices.Clone(bot.AllowedRepos)
	m.mu.RUnlock()

	// Collect undistilled completed user/assistant messages.
	startIdx := 0
	if chat.LastDistilledMsgID != "" {
		for i, msg := range chat.Messages {
			if msg.ID == chat.LastDistilledMsgID {
				startIdx = i + 1
				break
			}
		}
	}
	var pending []BotMessage
	lastMsgID := ""
	userCount := 0
	for i := startIdx; i < len(chat.Messages); i++ {
		msg := chat.Messages[i]
		if msg.Streaming || strings.TrimSpace(msg.Text) == "" {
			continue
		}
		if msg.Kind != "user" && msg.Kind != "assistant" {
			continue
		}
		pending = append(pending, msg)
		lastMsgID = msg.ID
		if msg.Kind == "user" {
			userCount++
		}
	}
	if userCount == 0 || len(pending) < 2 {
		return 0, 0, nil
	}
	if len(pending) > 16 {
		pending = pending[len(pending)-16:]
	}

	if !m.acquireDistillSlot(botCopy.ID) {
		return 0, 0, nil
	}
	defer m.releaseDistillSlot(botCopy.ID)

	distillProv, distillModel, distillEffort, distillTier := botCopy.EffectiveDistillTarget()
	execBot := botCopy
	execBot.Provider = distillProv
	execBot.Model = distillModel
	execBot.Effort = distillEffort
	execBot.ServiceTier = distillTier

	startedAt := time.Now().UTC()
	m.setDistillStatus(botCopy.ID, DistillStatus{
		State:     DistillStateRunning,
		ChatID:    chat.ID,
		Provider:  distillProv,
		Model:     distillModel,
		StartedAt: startedAt,
	})
	reportDone := func(addedCount, forgottenCount int) {
		m.setDistillStatus(botCopy.ID, DistillStatus{
			State:      DistillStateDone,
			ChatID:     chat.ID,
			Provider:   distillProv,
			Model:      distillModel,
			StartedAt:  startedAt,
			FinishedAt: time.Now().UTC(),
			Added:      addedCount,
			Forgotten:  forgottenCount,
		})
	}
	reportErr := func(err error) {
		msg := ""
		if err != nil {
			msg = strings.TrimSpace(err.Error())
		}
		m.setDistillStatus(botCopy.ID, DistillStatus{
			State:      DistillStateError,
			ChatID:     chat.ID,
			Provider:   distillProv,
			Model:      distillModel,
			StartedAt:  startedAt,
			FinishedAt: time.Now().UTC(),
			Error:      msg,
		})
	}

	prompt := buildMemoryDistillPrompt(botCopy.Memories, pending)
	workDir := m.store.BotDir(botCopy.Slug)
	_ = os.MkdirAll(workDir, 0o700)
	out, execErr := exec(ctx, &execBot, prompt, workDir)
	if execErr != nil {
		reportErr(execErr)
		return 0, 0, execErr
	}
	jsonPayload := extractJSONObject(out)
	if jsonPayload == "" {
		// Advance cursor even on empty/no-op text so we don't re-run endlessly on chatter.
		m.markChatDistilled(botCopy.ID, chat.ID, lastMsgID)
		reportDone(0, 0)
		return 0, 0, nil
	}
	var parsed distillDeltaResponse
	if jErr := json.Unmarshal([]byte(jsonPayload), &parsed); jErr != nil {
		parseErr := fmt.Errorf("parse distill json: %w", jErr)
		reportErr(parseErr)
		return 0, 0, parseErr
	}

	today := time.Now().Format("2006-01-02")
	if err := m.beginEdit(botID); err != nil {
		reportErr(err)
		return 0, 0, err
	}
	live := m.findBotLocked(botCopy.ID)
	if live == nil {
		m.endEdit()
		reportDone(0, 0)
		return 0, 0, nil
	}
	forgetSet := make(map[string]bool, len(parsed.Forget))
	for _, f := range parsed.Forget {
		if norm := strings.ToLower(strings.TrimSpace(f)); norm != "" {
			forgetSet[norm] = true
		}
	}
	if len(forgetSet) > 0 {
		kept := live.Memories[:0]
		for _, e := range live.Memories {
			if forgetSet[strings.ToLower(strings.TrimSpace(e.Fact))] {
				forgotten++
				continue
			}
			kept = append(kept, e)
		}
		live.Memories = kept
	}

	existing := make(map[string]bool, len(live.Memories))
	for _, e := range live.Memories {
		existing[strings.ToLower(strings.TrimSpace(e.Fact))] = true
	}
	for _, rawFact := range parsed.Add {
		fact := sanitizeMemoryFact(rawFact)
		if fact == "" {
			continue
		}
		key := strings.ToLower(fact)
		if existing[key] {
			continue
		}
		existing[key] = true
		live.Memories = append(live.Memories, MemoryEntry{
			ID:   "m-" + newID()[:5],
			Date: today,
			Fact: fact,
		})
		added++
	}
	for i := range live.Chats {
		if live.Chats[i].ID == chat.ID {
			live.Chats[i].LastDistilledMsgID = lastMsgID
			break
		}
	}
	var saveErr error
	if added > 0 || forgotten > 0 {
		saveErr = m.store.SaveBotMemory(live)
	}
	_ = m.store.SaveBotChats(live)
	slug := live.Slug
	m.endEdit()

	if saveErr != nil {
		reportErr(saveErr)
		return 0, 0, saveErr
	}
	if added > 0 || forgotten > 0 {
		_ = m.recordActivity(slug, ActivityEntry{
			Trigger: "Auto memory",
			Summary: fmt.Sprintf("Distilled memory from chat (+%d added, -%d superseded)", added, forgotten),
			Status:  "ok",
		})
	}
	reportDone(added, forgotten)
	return added, forgotten, nil
}

func (m *Manager) markChatDistilled(botID, chatID, lastMsgID string) {
	if lastMsgID == "" {
		return
	}
	if err := m.beginEdit(); err != nil {
		return
	}
	defer m.endEdit()
	if live := m.findBotLocked(botID); live != nil {
		for i := range live.Chats {
			if live.Chats[i].ID == chatID {
				live.Chats[i].LastDistilledMsgID = lastMsgID
				_ = m.store.SaveBotChats(live)
				break
			}
		}
	}
}

type semanticTidyResponse struct {
	Entries []struct {
		Date string `json:"date"`
		Fact string `json:"fact"`
	} `json:"entries"`
	Summary string `json:"summary"`
}

// TidyUpBotMemoryWithContext performs a safe, undoable memory consolidation pass:
//  1. Saves an atomic undo snapshot of MEMORY.md (restorable via UndoTidyUp).
//  2. Removes exact duplicates immediately (works offline / without an executor).
//  3. When a local CLI executor is available, semantically merges redundant rules,
//     prunes contradicted facts, and harvests missed durable preferences from recent
//     undistilled chat exchanges—guarded against secrets and accidental memory wipes.
func (m *Manager) TidyUpBotMemoryWithContext(ctx context.Context, botID string) (TidyUpResult, error) {
	m.mu.RLock()
	bot := m.findBotLocked(botID)
	exec := m.executor
	if bot == nil {
		m.mu.RUnlock()
		return TidyUpResult{}, errors.New("bot not found")
	}
	botCopy := *bot
	botCopy.Memories = slices.Clone(bot.Memories)
	botCopy.Chats = slices.Clone(bot.Chats)
	m.mu.RUnlock()

	beforeCount := len(botCopy.Memories)
	exactDeduped := make([]MemoryEntry, 0, len(botCopy.Memories))
	seen := make(map[string]bool, len(botCopy.Memories))
	for _, e := range botCopy.Memories {
		fact := sanitizeMemoryFact(e.Fact)
		if fact == "" {
			continue
		}
		norm := strings.ToLower(fact)
		if seen[norm] {
			continue
		}
		seen[norm] = true
		e.Fact = fact
		exactDeduped = append(exactDeduped, e)
	}

	// Collect recent undistilled chat messages across all chats for semantic harvesting.
	var recentMsgs []BotMessage
	latestByChat := map[string]string{}
	for _, ch := range botCopy.Chats {
		startIdx := 0
		if ch.LastDistilledMsgID != "" {
			for i, msg := range ch.Messages {
				if msg.ID == ch.LastDistilledMsgID {
					startIdx = i + 1
					break
				}
			}
		}
		for i := startIdx; i < len(ch.Messages); i++ {
			msg := ch.Messages[i]
			if msg.Streaming || strings.TrimSpace(msg.Text) == "" {
				continue
			}
			if msg.Kind != "user" && msg.Kind != "assistant" {
				continue
			}
			recentMsgs = append(recentMsgs, msg)
			latestByChat[ch.ID] = msg.ID
		}
	}
	if len(recentMsgs) > 24 {
		recentMsgs = recentMsgs[len(recentMsgs)-24:]
	}

	finalEntries := exactDeduped
	usedLLM := false
	llmSummary := ""

	if exec != nil && (len(exactDeduped) >= 2 || len(recentMsgs) >= 2) && m.acquireDistillSlot(botCopy.ID) {
		defer m.releaseDistillSlot(botCopy.ID)
		distillProv, distillModel, distillEffort, distillTier := botCopy.EffectiveDistillTarget()
		execBot := botCopy
		execBot.Provider = distillProv
		execBot.Model = distillModel
		execBot.Effort = distillEffort
		execBot.ServiceTier = distillTier
		prompt := buildSemanticTidyPrompt(exactDeduped, recentMsgs)
		workDir := m.store.BotDir(botCopy.Slug)
		_ = os.MkdirAll(workDir, 0o700)
		if out, execErr := exec(ctx, &execBot, prompt, workDir); execErr == nil {
			if payload := extractJSONObject(out); payload != "" {
				var parsed semanticTidyResponse
				if json.Unmarshal([]byte(payload), &parsed) == nil {
					today := time.Now().Format("2006-01-02")
					candidate := make([]MemoryEntry, 0, len(parsed.Entries))
					cSeen := make(map[string]bool, len(parsed.Entries))
					for _, item := range parsed.Entries {
						fact := sanitizeMemoryFact(item.Fact)
						if fact == "" {
							continue
						}
						norm := strings.ToLower(fact)
						if cSeen[norm] {
							continue
						}
						cSeen[norm] = true
						date := strings.TrimSpace(item.Date)
						if len(date) != 10 {
							date = today
						}
						candidate = append(candidate, MemoryEntry{
							ID:   "m-" + newID()[:5],
							Date: date,
							Fact: fact,
						})
					}
					// Guard against hallucinated memory wipes: accept LLM consolidation only
					// if it kept at least 25% of existing entries (when >=4 existed) or had
					// nothing prior to protect.
					wipeGuardOK := len(exactDeduped) < 4 || len(candidate)*4 >= len(exactDeduped)
					nonEmptyOK := len(exactDeduped) == 0 || len(candidate) > 0
					if wipeGuardOK && nonEmptyOK {
						finalEntries = candidate
						usedLLM = true
						llmSummary = strings.TrimSpace(parsed.Summary)
					}
				}
			}
		}
	}

	if err := m.beginEdit(botID); err != nil {
		return TidyUpResult{}, err
	}
	live := m.findBotLocked(botCopy.ID)
	if live == nil {
		m.endEdit()
		return TidyUpResult{}, errors.New("bot not found")
	}
	// Consolidation replaces the whole file. Never overwrite edits made during inference.
	if !live.CreatedAt.Equal(botCopy.CreatedAt) || FormatMemoryMarkdown(live.Memories) != FormatMemoryMarkdown(botCopy.Memories) {
		m.endEdit()
		return TidyUpResult{}, errors.New("bot memory changed during tidy-up")
	}
	if err := m.store.SnapshotMemoryForUndo(live.Slug); err != nil {
		m.endEdit()
		return TidyUpResult{}, err
	}
	live.Memories = finalEntries
	if usedLLM && len(latestByChat) > 0 {
		for i := range live.Chats {
			if lastID, ok := latestByChat[live.Chats[i].ID]; ok {
				live.Chats[i].LastDistilledMsgID = lastID
			}
		}
		_ = m.store.SaveBotChats(live)
	}
	saveErr := m.store.SaveBotMemory(live)
	slug := live.Slug
	m.endEdit()
	if saveErr != nil {
		return TidyUpResult{}, saveErr
	}

	removed := 0
	added := 0
	if beforeCount > len(finalEntries) {
		removed = beforeCount - len(finalEntries)
	} else if len(finalEntries) > beforeCount {
		added = len(finalEntries) - beforeCount
	}
	summary := llmSummary
	if summary == "" {
		if usedLLM {
			summary = fmt.Sprintf("Semantically consolidated MEMORY.md (%d → %d entries; undo snapshot saved)", beforeCount, len(finalEntries))
		} else {
			summary = fmt.Sprintf("Deduplicated MEMORY.md (%d duplicate entries removed; undo snapshot saved)", removed)
		}
	}
	_ = m.recordActivity(slug, ActivityEntry{
		Trigger: "Memory tidy-up",
		Summary: summary,
		Status:  "ok",
	})
	m.notifyChange()
	return TidyUpResult{
		BeforeCount: beforeCount,
		AfterCount:  len(finalEntries),
		Removed:     removed,
		Added:       added,
		UsedLLM:     usedLLM,
		Summary:     summary,
	}, nil
}

func buildMemoryDistillPrompt(existing []MemoryEntry, messages []BotMessage) string {
	var sb strings.Builder
	sb.WriteString("You are the memory distiller for a Cove Bot. Do NOT run shell commands or tools.\n")
	sb.WriteString("Inspect the recent conversation and current MEMORY.md entries, then extract ONLY durable cross-session facts worth remembering (owner preferences, repo/coding conventions, workflow rules, recurring constraints).\n")
	sb.WriteString("Rules:\n")
	sb.WriteString("- NEVER save one-off tasks, temporary debugging output, greetings, or any secrets/tokens/passwords.\n")
	sb.WriteString("- NEVER duplicate a fact already covered in current MEMORY.md (even if worded slightly differently).\n")
	sb.WriteString("- Keep each fact concise (under 140 characters) in the same language as the conversation.\n")
	sb.WriteString("- If a new preference explicitly replaces an existing entry, put the exact old fact string in \"forget\".\n")
	sb.WriteString("- Respond with ONLY valid JSON: {\"add\": [\"...\"], \"forget\": [\"...\"]}. Use empty arrays if nothing durable was learned.\n\n")

	sb.WriteString("<current_memory>\n")
	if len(existing) == 0 {
		sb.WriteString("(empty)\n")
	} else {
		for _, e := range existing {
			fmt.Fprintf(&sb, "- [%s] %s\n", e.Date, e.Fact)
		}
	}
	sb.WriteString("</current_memory>\n\n<recent_chat>\n")
	for _, msg := range messages {
		role := "Assistant"
		if msg.Kind == "user" {
			role = "Owner"
		}
		txt := strings.TrimSpace(msg.Text)
		if len([]rune(txt)) > 600 {
			txt = string([]rune(txt)[:600]) + "…"
		}
		fmt.Fprintf(&sb, "%s: %s\n", role, txt)
	}
	sb.WriteString("</recent_chat>\n")
	return sb.String()
}

func buildSemanticTidyPrompt(existing []MemoryEntry, recentMsgs []BotMessage) string {
	var sb strings.Builder
	sb.WriteString("You are performing nightly semantic memory tidy-up for a Cove Bot. Do NOT run shell commands or tools.\n")
	sb.WriteString("Consolidate <current_memory> and harvest any missed durable facts from <recent_chat>:\n")
	sb.WriteString("1. Merge semantically duplicate or overlapping memories into one clear, concise fact (preserve the most recent YYYY-MM-DD date).\n")
	sb.WriteString("2. Resolve contradictions by keeping the newer preference and dropping obsolete ones.\n")
	sb.WriteString("3. Preserve all distinct valid memories—do NOT drop unrelated facts.\n")
	sb.WriteString("4. NEVER include secrets, API keys, tokens, passwords, or transient task chatter.\n")
	sb.WriteString("5. Respond with ONLY valid JSON:\n")
	sb.WriteString("{\"entries\": [{\"date\": \"YYYY-MM-DD\", \"fact\": \"...\"}], \"summary\": \"short 1-line summary\"}\n\n")

	sb.WriteString("<current_memory>\n")
	if len(existing) == 0 {
		sb.WriteString("(empty)\n")
	} else {
		for _, e := range existing {
			fmt.Fprintf(&sb, "- [%s] %s\n", e.Date, e.Fact)
		}
	}
	sb.WriteString("</current_memory>\n")
	if len(recentMsgs) > 0 {
		sb.WriteString("\n<recent_chat>\n")
		for _, msg := range recentMsgs {
			role := "Assistant"
			if msg.Kind == "user" {
				role = "Owner"
			}
			txt := strings.TrimSpace(msg.Text)
			if len([]rune(txt)) > 500 {
				txt = string([]rune(txt)[:500]) + "…"
			}
			fmt.Fprintf(&sb, "%s: %s\n", role, txt)
		}
		sb.WriteString("</recent_chat>\n")
	}
	return sb.String()
}
