package bots

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// CreateBotInput captures parameters for creating a new persistent Bot.
type CreateBotInput struct {
	Name           string
	Avatar         string
	Host           string
	TemplateID     string
	Purpose        string
	WelcomeText    string
	Provider       string
	Model          string
	Effort         string
	ServiceTier    string
	PermissionMode string
	AllowedRepos   []string
	OwnerName      string
}

// InboundResult reports what happened when an external event reached a Bot.
type InboundResult struct {
	Allowed   bool
	ChatID    string
	MessageID string
	ReplyText string
}

// AgentExecutor runs a single non-interactive Bot turn against a local CLI
// provider (e.g. Claude Code, Codex, Antigravity) and returns the assistant text.
type AgentExecutor func(ctx context.Context, bot *Bot, prompt, workDir string) (string, error)

// WorkerLauncher dispatches a real isolated Git worktree coding worker for a Bot.
type WorkerLauncher func(botID, chatID, repoName, prompt string) (BotWorker, error)

// Manager owns the in-memory & persisted state of all Bots, Groups, Items,
// Automations, Security Guardrails, Secrets, Scheduler, Connectors, and WebhookHandler.
type Manager struct {
	goals             map[string]GoalBoard
	goalRuns          map[string]*goalRun
	goalWG            sync.WaitGroup
	bgWG              sync.WaitGroup
	goalExecutor      AgentExecutor
	mu                sync.RWMutex
	editLock          *os.File
	readOnlyRoot      bool
	revision          string
	reconcilePending  bool
	deliveries        []delivery
	store             *Store
	secrets           SecretStore
	bots              []*Bot
	groups            []BotGroup
	sharedConnectors  map[ConnectorKind]SharedConnectorProfile
	scheduler         *Scheduler
	connectors        *ConnectorSupervisor
	webhooks          *WebhookHandler
	control           *ControlServer
	executor          AgentExecutor
	workerLauncher    WorkerLauncher
	onChange          func()
	onDelivery        func(bot *Bot, chatID, title, body string)
	onNeedsYou        func(bot *Bot, item BotItem)
	distillBusy       map[string]bool
	lastDistillAt     map[string]time.Time
	distillStatus     map[string]DistillStatus
	feishuDedupMu     sync.Mutex
	feishuSeenEvents  map[string]time.Time
	oauthRefreshMu    sync.Mutex
	oauthRefreshLocks map[string]*sync.Mutex
	oauthRefreshState map[string]oauthRefreshFailure
}

const mcpOAuthTransientBackoff = 60 * time.Second

type oauthRefreshFailure struct {
	tokenHash  string
	permanent  bool
	retryAfter time.Time
}

func mcpRefreshTokenHash(tok string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(tok)))
	return hex.EncodeToString(sum[:])
}

// oauthRefreshLock returns a per-SecretRef mutex so concurrent bot turns,
// automations, and look-arounds serialize OAuth 2.1 token refreshes instead of
// racing on single-use rotating refresh tokens (which causes invalid_grant).
func (m *Manager) oauthRefreshLock(secretRef string) *sync.Mutex {
	m.oauthRefreshMu.Lock()
	defer m.oauthRefreshMu.Unlock()
	if m.oauthRefreshLocks == nil {
		m.oauthRefreshLocks = make(map[string]*sync.Mutex)
	}
	lk := m.oauthRefreshLocks[secretRef]
	if lk == nil {
		lk = &sync.Mutex{}
		m.oauthRefreshLocks[secretRef] = lk
	}
	return lk
}

func (m *Manager) getOAuthRefreshFailure(secretRef string) (oauthRefreshFailure, bool) {
	m.oauthRefreshMu.Lock()
	defer m.oauthRefreshMu.Unlock()
	st, ok := m.oauthRefreshState[secretRef]
	return st, ok
}

func (m *Manager) setOAuthRefreshFailure(secretRef string, st oauthRefreshFailure) {
	m.oauthRefreshMu.Lock()
	defer m.oauthRefreshMu.Unlock()
	if m.oauthRefreshState == nil {
		m.oauthRefreshState = make(map[string]oauthRefreshFailure)
	}
	m.oauthRefreshState[secretRef] = st
}

func (m *Manager) clearOAuthRefreshFailure(secretRef string) {
	if secretRef == "" {
		return
	}
	m.oauthRefreshMu.Lock()
	delete(m.oauthRefreshState, secretRef)
	m.oauthRefreshMu.Unlock()
}

// NewManager loads all Bots & Groups from storeDir.
func NewManager(storeDir string, secrets SecretStore) (*Manager, error) {
	return newManager(storeDir, secrets, false)
}

func newManager(storeDir string, secrets SecretStore, readOnlyRoot bool) (*Manager, error) {
	st, err := NewStore(storeDir)
	if err != nil {
		return nil, err
	}
	if secrets == nil {
		secrets = NewLocalSecretStore(st.Root())
	}
	m := &Manager{
		readOnlyRoot: readOnlyRoot,
		goalRuns:     make(map[string]*goalRun),
		store:        st,
		secrets:      secrets,
	}
	if err := m.Reload(); err != nil {
		return nil, err
	}
	m.scheduler = NewScheduler(m, 10*time.Second)
	m.connectors = NewConnectorSupervisor(m)
	m.webhooks = NewWebhookHandler(m)
	return m, nil
}

// SetExecutor attaches a live CLI runner executor used by Automations,
// Look-around heartbeats, and Inbound Connector events.
func (m *Manager) SetExecutor(exec AgentExecutor) {
	m.mu.Lock()
	m.executor = exec
	m.mu.Unlock()
}

func (m *Manager) getExecutor() AgentExecutor {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.executor
}

// SetWorkerLauncher attaches a callback that creates a real Git worktree worker
// and starts its agent turn when invoked via `cove bot worker create`.
func (m *Manager) SetWorkerLauncher(fn WorkerLauncher) {
	m.mu.Lock()
	m.workerLauncher = fn
	m.mu.Unlock()
}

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

// Connectors returns the live Telegram/Feishu connector supervisor.
func (m *Manager) Connectors() *ConnectorSupervisor { return m.connectors }

func (m *Manager) reconcileConnectors() {
	if m.connectors != nil {
		m.connectors.Reconcile()
	}
}

// SetOnChange registers a callback fired whenever Bot state mutates.
func (m *Manager) SetOnChange(fn func()) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

// SetOnDelivery registers a callback fired whenever a background automation,
// reminder, event trigger, look-around finding, or inbound channel delivers a message.
func (m *Manager) SetOnDelivery(fn func(bot *Bot, chatID, title, body string)) {
	m.mu.Lock()
	m.onDelivery = fn
	m.mu.Unlock()
}

// SetOnNeedsYou registers a callback fired whenever a Bot creates a new Needs-You approval/question card.
func (m *Manager) SetOnNeedsYou(fn func(bot *Bot, item BotItem)) {
	m.mu.Lock()
	m.onNeedsYou = fn
	m.mu.Unlock()
}

func (m *Manager) notifyDelivery(bot *Bot, chatID, title, body string) {
	m.mu.RLock()
	fn := m.onDelivery
	m.mu.RUnlock()
	if fn != nil && bot != nil {
		fn(bot, chatID, title, body)
	}
}

func (m *Manager) notifyNeedsYou(bot *Bot, item BotItem) {
	m.mu.RLock()
	fn := m.onNeedsYou
	m.mu.RUnlock()
	if fn != nil && bot != nil {
		fn(bot, item)
	}
}

func (m *Manager) notifyChange() {
	m.mu.RLock()
	fn := m.onChange
	m.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// Store returns the underlying file store.
func (m *Manager) Store() *Store { return m.store }

// Secrets returns the Keychain/SecretStore used by connectors.
func (m *Manager) Secrets() SecretStore { return m.secrets }

// Scheduler returns the cron/tidy-up scheduler.
func (m *Manager) Scheduler() *Scheduler { return m.scheduler }

// WebhookHandler returns the HTTP handler for POST /api/bots/{slug}/hooks/{hookID}.
func (m *Manager) WebhookHandler() *WebhookHandler { return m.webhooks }

// Reload refreshes bots and groups from disk.
func (m *Manager) Reload() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, rev, err := m.lockWorkspace()
	if err != nil {
		return err
	}
	defer f.Close()
	if err = m.reloadLocked(); err != nil {
		return err
	}
	m.revision = rev
	return nil
}

func (m *Manager) reloadLocked() error {
	reg, err := m.store.LoadRegistry()
	if err != nil {
		return err
	}
	loaded, err := m.store.ListBots()
	if err != nil {
		return err
	}
	m.restoreStreams(loaded, reg.Groups)
	m.collectDeliveries(loaded)
	m.bots = loaded
	m.goals = make(map[string]GoalBoard)
	for _, b := range loaded {
		m.syncGoalsLocked(b)
	}
	m.groups = reg.Groups
	if len(reg.SharedConnectors) > 0 {
		m.sharedConnectors = make(map[ConnectorKind]SharedConnectorProfile, len(reg.SharedConnectors))
		for k, v := range reg.SharedConnectors {
			m.sharedConnectors[k] = v
		}
	} else {
		m.sharedConnectors = map[ConnectorKind]SharedConnectorProfile{}
	}
	return nil
}

// Bots returns a shallow snapshot slice of all bots.
func (m *Manager) Bots() []*Bot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Bot, len(m.bots))
	copy(out, m.bots)
	return out
}

// Groups returns a copy of all multi-bot groups.
func (m *Manager) Groups() []BotGroup {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]BotGroup, len(m.groups))
	copy(out, m.groups)
	return out
}

// BotByID finds a bot by ID or slug.
func (m *Manager) BotByID(id string) *Bot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, b := range m.bots {
		if b.ID == id || b.Slug == id {
			return b
		}
	}
	return nil
}

// BotBySlug finds a bot by slug.
func (m *Manager) BotBySlug(slug string) *Bot {
	return m.BotByID(SanitizeSlug(slug))
}

// GroupByID finds a bot group by ID.
func (m *Manager) GroupByID(id string) *BotGroup {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for i := range m.groups {
		if m.groups[i].ID == id {
			cp := m.groups[i]
			return &cp
		}
	}
	return nil
}

// NeedsYouItems returns all unresolved Needs-You items across all bots.
func (m *Manager) NeedsYouItems() []BotItem {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []BotItem
	for _, b := range m.bots {
		for _, it := range b.Items {
			if it.Status == ItemNeedsYou && it.Resolved == "" {
				out = append(out, it)
			}
		}
	}
	return out
}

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

// MCPURLsFromConfig returns all configured HTTP MCP endpoint URLs for cfg,
// supporting both multi-URL `urls` (newline/comma separated) and single `url`.
func MCPURLsFromConfig(cfg ConnectorConfig) []string {
	if len(cfg.Settings) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	addRaw := func(raw string) {
		for _, line := range strings.Split(raw, "\n") {
			for _, part := range strings.Split(line, ",") {
				u := strings.TrimSpace(part)
				if u == "" || seen[u] {
					continue
				}
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	addRaw(cfg.Settings["urls"])
	addRaw(cfg.Settings["url"])
	return out
}

// ResolveMCPServers returns live MCP server descriptors for all enabled MCP-backed
// apps attached to botID, resolving Bearer tokens from SecretStore at runtime so
// credentials never touch bot.json or prompt text.
func (m *Manager) ResolveMCPServers(botID string) []map[string]any {
	return m.ResolveMCPServersContext(context.Background(), botID)
}

// ResolveMCPServersContext resolves enabled MCP servers for botID while honoring
// ctx cancellation for Keychain/OAuth work so interactive turns can abort cleanly.
func (m *Manager) ResolveMCPServersContext(ctx context.Context, botID string) []map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	m.mu.RLock()
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.mu.RUnlock()
		return nil
	}
	botSlug := bot.Slug
	conns := slices.Clone(bot.Connectors)
	m.mu.RUnlock()

	defaults := map[ConnectorKind]string{}
	presetIDByURL := map[ConnectorKind]map[string]string{}
	authHeaderByKind := map[ConnectorKind]string{}
	authModeByKind := map[ConnectorKind]ConnectorAuthMode{}
	for _, meta := range ConnectorCatalog() {
		if meta.DefaultMCPURL != "" {
			defaults[meta.Kind] = meta.DefaultMCPURL
		}
		if meta.AuthHeader != "" {
			authHeaderByKind[meta.Kind] = meta.AuthHeader
		}
		authModeByKind[meta.Kind] = meta.AuthMode
		if len(meta.MCPPresets) > 0 {
			pm := map[string]string{}
			for _, p := range meta.MCPPresets {
				pm[strings.TrimSpace(p.URL)] = p.ID
			}
			presetIDByURL[meta.Kind] = pm
		}
	}

	recordMCPWarn := func(connName, summary string) {
		log.Printf("bots: mcp %s (%s): %s", connName, botSlug, summary)
		// Do not call notifyChange here: ResolveMCPServers runs on the agent startup path
		// and emitting change broadcasts could re-trigger workspace refreshes in a loop.
		_ = m.recordActivity(botSlug, ActivityEntry{
			Trigger: "MCP · " + connName,
			Summary: summary,
			Status:  "warn",
		})
	}

	// Track server names across all connectors on the bot so multiple custom MCPs
	// with empty or colliding names never overwrite each other in downstream CLI configs.
	usedNames := map[string]bool{}
	claimServerName := func(base string) string {
		base = strings.TrimSpace(base)
		if base == "" {
			base = "mcp"
		}
		if !usedNames[base] {
			usedNames[base] = true
			return base
		}
		for n := 2; ; n++ {
			cand := fmt.Sprintf("%s-%d", base, n)
			if !usedNames[cand] {
				usedNames[cand] = true
				return cand
			}
		}
	}

	var servers []map[string]any
	for _, c := range conns {
		if ctx.Err() != nil {
			return nil
		}
		if !c.Enabled {
			continue
		}
		name := strings.TrimSpace(c.Settings["name"])
		if name == "" {
			name = string(c.Kind)
		}
		// CLI-mode connectors run via local shell executables (injected via FormatConnectedCLIsPrompt)
		// and must not fall back to an unauthenticated default remote MCP URL.
		if strings.EqualFold(strings.TrimSpace(c.Settings["transport"]), "cli") {
			continue
		}
		// Local stdio MCP server (e.g. `npx -y @modelcontextprotocol/server-filesystem /tmp`).
		if strings.EqualFold(strings.TrimSpace(c.Settings["transport"]), "stdio") || strings.TrimSpace(c.Settings["command"]) != "" {
			cmd := strings.TrimSpace(c.Settings["command"])
			if cmd == "" {
				continue
			}
			srvName := claimServerName(name)
			entry := map[string]any{
				"name":    srvName,
				"type":    "stdio",
				"command": cmd,
			}
			if rawArgs := strings.TrimSpace(c.Settings["args"]); rawArgs != "" {
				entry["args"] = splitCommandArgs(rawArgs)
			}
			if c.SecretRef != "" && m.secrets != nil {
				rawEnv, err := m.secrets.Get(c.SecretRef)
				if err != nil {
					if !errors.Is(err, os.ErrNotExist) {
						recordMCPWarn(name, fmt.Sprintf("Failed to read MCP stdio credentials for %s: %v", name, err))
					}
				} else if strings.TrimSpace(rawEnv) != "" {
					if envMap := parseMCPStdioEnv(rawEnv); len(envMap) > 0 {
						entry["env"] = envMap
					}
				}
			}
			servers = append(servers, entry)
			continue
		}
		urls := MCPURLsFromConfig(c)
		if len(urls) == 0 && defaults[c.Kind] != "" {
			urls = []string{defaults[c.Kind]}
		}
		if len(urls) == 0 {
			continue
		}
		// Resolve and auto-refresh the shared Keychain credential (and any per-endpoint overrides) once for c.
		var defaultSecret string
		var endpointSecrets map[string]string
		var isOAuth bool
		skipDeadOAuthServer := false
		if c.SecretRef != "" && m.secrets != nil {
			noAuth := c.Settings["auth"] == "none" || authModeByKind[c.Kind] == ConnectorAuthNone
			rawSec, err := m.secrets.Get(c.SecretRef)
			if err != nil {
				if !noAuth || !errors.Is(err, os.ErrNotExist) {
					recordMCPWarn(name, fmt.Sprintf("Unable to read MCP credentials for %s: %v", name, err))
				}
			} else if strings.TrimSpace(rawSec) != "" {
				defTok, epToks, oauthTok := ParseStoredMCPSecretBundle(rawSec)
				if oauthTok != nil {
					isOAuth = true
					now := time.Now().UTC()
					if !oauthTok.ExpiresAt.IsZero() && now.Add(60*time.Second).After(oauthTok.ExpiresAt) && oauthTok.RefreshToken != "" {
						// Serialize refreshes per SecretRef and re-read under lock so concurrent
						// callers reuse a newly rotated token instead of burning a single-use
						// refresh_token, and circuit-break permanent invalid_grant failures.
						refLock := m.oauthRefreshLock(c.SecretRef)
						refLock.Lock()
						if ctx.Err() != nil {
							refLock.Unlock()
							return nil
						}
						if latestRaw, rErr := m.secrets.Get(c.SecretRef); rErr == nil && strings.TrimSpace(latestRaw) != "" {
							latestDef, latestEp, latestOAuth := ParseStoredMCPSecretBundle(latestRaw)
							if latestOAuth != nil {
								defTok, epToks, oauthTok = latestDef, latestEp, latestOAuth
							}
						}
						now = time.Now().UTC()
						needsRefresh := oauthTok != nil && !oauthTok.ExpiresAt.IsZero() && now.Add(60*time.Second).After(oauthTok.ExpiresAt) && oauthTok.RefreshToken != ""
						if needsRefresh {
							tokHash := mcpRefreshTokenHash(oauthTok.RefreshToken)
							failSt, hasFail := m.getOAuthRefreshFailure(c.SecretRef)
							if hasFail && failSt.tokenHash == tokHash && (failSt.permanent || now.Before(failSt.retryAfter)) {
								if failSt.permanent && now.After(oauthTok.ExpiresAt) {
									skipDeadOAuthServer = true
								}
							} else {
								refCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
								refreshed, rErr := RefreshMCPOAuthToken(refCtx, nil, *oauthTok)
								cancel()
								if rErr != nil {
									if ctx.Err() != nil {
										refLock.Unlock()
										return nil
									}
									var exErr *MCPOAuthExchangeError
									perm := errors.As(rErr, &exErr) && exErr.IsPermanent()
									m.setOAuthRefreshFailure(c.SecretRef, oauthRefreshFailure{
										tokenHash:  tokHash,
										permanent:  perm,
										retryAfter: time.Now().UTC().Add(mcpOAuthTransientBackoff),
									})
									recordMCPWarn(name, fmt.Sprintf("MCP OAuth token refresh failed for %s: %v", name, rErr))
									if perm && time.Now().UTC().After(oauthTok.ExpiresAt) {
										skipDeadOAuthServer = true
									}
								} else if refreshed.AccessToken != "" {
									m.clearOAuthRefreshFailure(c.SecretRef)
									defTok = refreshed.AccessToken
									if rawRef, mErr := json.Marshal(refreshed); mErr == nil {
										if sErr := m.secrets.Set(c.SecretRef, string(rawRef)); sErr != nil {
											recordMCPWarn(name, fmt.Sprintf("Failed to store refreshed MCP OAuth token for %s: %v", name, sErr))
										}
									}
								}
							}
						}
						refLock.Unlock()
					}
				}
				defaultSecret = strings.TrimSpace(defTok)
				endpointSecrets = epToks
			}
		}
		if skipDeadOAuthServer {
			continue
		}
		authHeader := authHeaderByKind[c.Kind]
		for i, mcpURL := range urls {
			srvName := name
			if pid := presetIDByURL[c.Kind][mcpURL]; pid != "" {
				srvName = name + "-" + pid
			} else if len(urls) > 1 {
				srvName = fmt.Sprintf("%s-%d", name, i+1)
			}
			srvName = claimServerName(srvName)
			entry := map[string]any{
				"name": srvName,
				"type": "http",
				"url":  mcpURL,
			}
			var hdrs map[string]string
			if epTok := strings.TrimSpace(endpointSecrets[mcpURL]); epTok != "" {
				hdrs = BuildMCPAuthHeaders(epTok, authHeader, false)
			} else if defaultSecret != "" {
				hdrs = BuildMCPAuthHeaders(defaultSecret, authHeader, isOAuth)
			}
			if len(hdrs) > 0 {
				entry["headers"] = hdrs
			}
			servers = append(servers, entry)
		}
	}
	return servers
}

func splitCommandArgs(raw string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func parseMCPStdioEnv(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "{") {
		var m map[string]string
		if json.Unmarshal([]byte(raw), &m) == nil && len(m) > 0 {
			return m
		}
	}
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, "="); ok {
			k = strings.TrimSpace(k)
			if k != "" {
				out[k] = strings.TrimSpace(v)
			}
		}
	}
	return out
}

// AuthorizeMCPConnector performs a 100% local OAuth 2.1 + PKCE + Dynamic Client
// Registration login against mcpURL via an ephemeral 127.0.0.1 callback server,
// stores the resulting token blob strictly in SecretStore, and enables the connector.
func (m *Manager) AuthorizeMCPConnector(ctx context.Context, botID string, kind ConnectorKind, mcpURL, customName string, httpClient *http.Client, openBrowser func(string) error) (ConnectorConfig, error) {
	return m.AuthorizeMCPConnectorWithID(ctx, botID, kind, "", mcpURL, customName, httpClient, openBrowser)
}

// AuthorizeMCPConnectorWithID is like AuthorizeMCPConnector, targeting a specific
// connector instance ID when editing an existing multi-instance Custom MCP.
func (m *Manager) AuthorizeMCPConnectorWithID(ctx context.Context, botID string, kind ConnectorKind, connectorID, mcpURL, customName string, httpClient *http.Client, openBrowser func(string) error) (ConnectorConfig, error) {
	mcpURL = strings.TrimSpace(mcpURL)
	if mcpURL == "" {
		for _, meta := range ConnectorCatalog() {
			if meta.Kind == kind && meta.DefaultMCPURL != "" {
				mcpURL = meta.DefaultMCPURL
				break
			}
		}
	}
	if mcpURL == "" {
		return ConnectorConfig{}, errors.New("MCP server URL is required for browser OAuth")
	}
	tok, err := RunMCPOAuthLogin(ctx, httpClient, mcpURL, openBrowser)
	if err != nil {
		return ConnectorConfig{}, err
	}
	rawTok, err := json.Marshal(tok)
	if err != nil {
		return ConnectorConfig{}, err
	}
	settings := map[string]string{
		"url":  mcpURL,
		"auth": "oauth2.1",
	}
	if strings.TrimSpace(customName) != "" && kind == ConnectorMCP {
		settings["name"] = strings.TrimSpace(customName)
	}
	return m.ConfigureConnector(botID, ConnectorConfig{
		ID:       strings.TrimSpace(connectorID),
		Kind:     kind,
		Enabled:  true,
		Target:   mcpURL,
		Settings: settings,
	}, string(rawTok))
}

// ConnectLocalCLIConnector imports a token from an already-authenticated local CLI
// (e.g. `gh auth token` for GitHub) directly into SecretStore and enables the connector.
// Pass a custom tokenReader in tests to stay hermetic without shelling out.
func (m *Manager) ConnectLocalCLIConnector(ctx context.Context, botID string, kind ConnectorKind, mcpURL string, tokenReader func(context.Context, ConnectorKind) (string, error)) (ConnectorConfig, error) {
	if tokenReader == nil {
		tokenReader = ReadLocalCLIToken
	}
	mcpURL = strings.TrimSpace(mcpURL)
	if mcpURL == "" {
		for _, meta := range ConnectorCatalog() {
			if meta.Kind == kind && meta.DefaultMCPURL != "" {
				mcpURL = meta.DefaultMCPURL
				break
			}
		}
	}
	tok, err := tokenReader(ctx, kind)
	if err != nil {
		return ConnectorConfig{}, err
	}
	settings := map[string]string{
		"auth": "local_cli",
	}
	if mcpURL != "" {
		settings["url"] = mcpURL
	}
	return m.ConfigureConnector(botID, ConnectorConfig{
		Kind:     kind,
		Enabled:  true,
		Target:   mcpURL,
		Settings: settings,
	}, strings.TrimSpace(tok))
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

func (m *Manager) saveGroupsLocked() error {
	return m.saveRegistryLocked()
}

func (m *Manager) saveRegistryLocked() error {
	reg, err := m.store.LoadRegistry()
	if err != nil {
		return err
	}
	reg.Groups = m.groups
	if len(m.sharedConnectors) > 0 {
		reg.SharedConnectors = make(map[ConnectorKind]SharedConnectorProfile, len(m.sharedConnectors))
		for k, v := range m.sharedConnectors {
			reg.SharedConnectors[k] = v
		}
	} else {
		reg.SharedConnectors = nil
	}
	return m.store.SaveRegistry(reg)
}

func (m *Manager) recordActivityByBotID(botID string, entry ActivityEntry) error {
	m.mu.RLock()
	b := m.findBotLocked(botID)
	slug := ""
	if b != nil {
		slug = b.Slug
	}
	m.mu.RUnlock()
	if slug == "" {
		return nil
	}
	return m.recordActivity(slug, entry)
}

// recordActivity appends to activity.jsonl under beginEdit so the workspace
// revision bumps and peer managers (e.g. Desktop) observe resident-logged activity.
// Callers must NOT hold m.mu or editLock.
func (m *Manager) recordActivity(slug string, entry ActivityEntry) error {
	if entry.ID == "" {
		entry.ID = "act-" + newID()
	}
	if entry.Time.IsZero() {
		entry.Time = time.Now().UTC()
	}
	if err := m.beginEdit(); err != nil {
		return err
	}
	defer m.endEdit()
	if err := m.store.AppendActivity(slug, entry); err != nil {
		return err
	}
	if b := m.findBotLocked(slug); b != nil {
		b.Activity = append([]ActivityEntry{entry}, b.Activity...)
		if len(b.Activity) > 50 {
			b.Activity = b.Activity[:50]
		}
	}
	return nil
}

func (m *Manager) findBotLocked(idOrSlug string) *Bot {
	for _, b := range m.bots {
		if b.ID == idOrSlug || b.Slug == idOrSlug || strings.EqualFold(b.Name, idOrSlug) {
			return b
		}
	}
	return nil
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

func firstOrEmpty(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	return ss[0]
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
