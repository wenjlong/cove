package bots

import (
	"context"
	"os"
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

func firstOrEmpty(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	return ss[0]
}
