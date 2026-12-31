package coveui

import (
	"context"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/harness"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Provider identifies the underlying local CLI coding agent attached to a worktree.
type Provider string

const (
	ProviderClaude      Provider = "claude"
	ProviderCodex       Provider = "codex"
	ProviderAntigravity Provider = "antigravity"
	ProviderOpenCode    Provider = "opencode"
	ProviderHermes      Provider = "hermes"
	ProviderZCode       Provider = "zcode"
	ProviderPi          Provider = "pi"
	ProviderGrok        Provider = Provider(agent.ProviderGrok)
	ProviderMiMoCode    Provider = Provider(agent.ProviderMiMoCode)
	ProviderKimi        Provider = Provider(agent.ProviderKimi)
	ProviderDSH         Provider = Provider(agent.ProviderDSH)
	ProviderDroid       Provider = Provider(agent.ProviderDroid)
	ProviderOhMyPi      Provider = Provider(agent.ProviderOhMyPi)
	ProviderCodeBuddy   Provider = Provider(agent.ProviderCodeBuddy)
	ProviderCursor      Provider = Provider(agent.ProviderCursor)
	ProviderCopilot     Provider = Provider(agent.ProviderCopilot)
	ProviderQwen        Provider = Provider(agent.ProviderQwen)
	ProviderKiro        Provider = Provider(agent.ProviderKiro)
	ProviderCline       Provider = Provider(agent.ProviderCline)
)

type modelOption struct {
	Provider Provider
	Name     string
	Label    string
	CLI      string
	DescKey  string
}

var availableModels = []modelOption{
	{Provider: ProviderClaude, Name: "Claude", Label: "Claude Code", CLI: "claude", DescKey: "onboarding.agentClaudeDesc"},
	{Provider: ProviderCodex, Name: "Codex", Label: "Codex CLI", CLI: "codex", DescKey: "onboarding.agentCodexDesc"},
	{Provider: ProviderAntigravity, Name: "Antigravity", Label: "Antigravity", CLI: "agy", DescKey: "onboarding.agentAntigravityDesc"},
	{Provider: ProviderOpenCode, Name: "OpenCode", Label: "OpenCode", CLI: "opencode", DescKey: "onboarding.agentOpenCodeDesc"},
	{Provider: ProviderHermes, Name: "Hermes", Label: "Hermes", CLI: "hermes", DescKey: "onboarding.agentHermesDesc"},
	{Provider: ProviderZCode, Name: "ZCode", Label: "ZCode", CLI: "zcode", DescKey: "onboarding.agentZCodeDesc"},
	{Provider: ProviderPi, Name: "Pi", Label: "Pi", CLI: "pi", DescKey: "onboarding.agentPiDesc"},
	{Provider: ProviderGrok, Name: "Grok Build", Label: "Grok Build", CLI: "grok", DescKey: "onboarding.agentGrokDesc"},
	{Provider: ProviderMiMoCode, Name: "MiMo Code", Label: "MiMo Code", CLI: "mimo", DescKey: "onboarding.agentMiMoCodeDesc"},
	{Provider: ProviderKimi, Name: "Kimi", Label: "Kimi Code", CLI: "kimi", DescKey: "onboarding.agentKimiDesc"},
	{Provider: ProviderDSH, Name: "DSH", Label: "DeepSeek Harness", CLI: "dsh", DescKey: "onboarding.agentDSHDesc"},
	{Provider: ProviderDroid, Name: "Droid", Label: "Factory Droid", CLI: "droid", DescKey: "onboarding.agentDroidDesc"},
	{Provider: ProviderOhMyPi, Name: "Oh My Pi", Label: "Oh My Pi", CLI: "omp", DescKey: "onboarding.agentOhMyPiDesc"},
	{Provider: ProviderCodeBuddy, Name: "CodeBuddy", Label: "CodeBuddy", CLI: "codebuddy", DescKey: "onboarding.agentCodeBuddyDesc"},
	{Provider: ProviderCursor, Name: "Cursor Agent", Label: "Cursor Agent", CLI: "cursor-agent", DescKey: "onboarding.agentCursorDesc"},
	{Provider: ProviderCopilot, Name: "GitHub Copilot CLI", Label: "GitHub Copilot CLI", CLI: agent.BinaryName(agent.ProviderCopilot), DescKey: "onboarding.agentCopilotDesc"},
	{Provider: ProviderQwen, Name: "Qwen Code", Label: "Qwen Code", CLI: agent.BinaryName(agent.ProviderQwen), DescKey: "onboarding.agentQwenDesc"},
	{Provider: ProviderKiro, Name: "Kiro", Label: "Kiro", CLI: agent.BinaryName(agent.ProviderKiro), DescKey: "onboarding.agentKiroDesc"},
	{Provider: ProviderCline, Name: "Cline", Label: "Cline", CLI: agent.BinaryName(agent.ProviderCline), DescKey: "onboarding.agentClineDesc"},
}

// ThreadStatus summarizes the live state of an agent running in a worktree.
type ThreadStatus int

const (
	StatusRunning ThreadStatus = iota
	StatusWaiting
	StatusReady
)

// Repo represents a registered local Git repository, multi-repo parent folder,
// or plain non-Git directory.
type Repo struct {
	ID             string
	Name           string
	Path           string
	BaseBranch     string
	CurrentBranch  string
	DetachedHead   bool
	Branches       []string
	NonGit         bool     // True when Path is not itself a Git repository
	SubRepos       []string // Slash-separated relative paths of child Git repos when NonGit is true
	RemoteHost     string
	RemoteSlug     string
	AvatarPath     string
	Pinned         bool
	ExternalSource string
	ExternalID     string
}

func (r Repo) isGitRepo() bool {
	return !r.NonGit
}

func (r Repo) isMultiRepo() bool {
	return r.NonGit && len(r.SubRepos) > 0
}

// mainDirBranch returns the branch or Jujutsu bookmark currently checked out
// in the repository's main directory. When a real repository has been scanned
// on a detached HEAD with no detectable working branch/bookmark, it returns ""
// rather than falling back to BaseBranch (which may be a stale origin/HEAD).
func (r Repo) mainDirBranch() string {
	if r.NonGit {
		return ""
	}
	if b := strings.TrimSpace(r.CurrentBranch); b != "" {
		return b
	}
	if r.DetachedHead {
		return ""
	}
	return strings.TrimSpace(r.BaseBranch)
}

// DiffFile holds both a fit-content DiffState for inline chat review and a
// DiffFile holds a changed file's diff stats and its PanelDiff editor state for
// the right-hand inspector.
type DiffFile struct {
	snapshot    *diffSnapshot
	Name        string
	Path        string
	ChangeKind  string // "A", "M", "D"
	Added       int
	Deleted     int
	PanelDiff   *editor.DiffState
	previewLine int // 1-based source line referenced by a file link
}

func newDiffFile(name, path, kind, oldText, newText string) *DiffFile {
	oldBuf := editor.NewBuffer(oldText)
	newBuf := editor.NewBuffer(newText)
	lang := editor.LanguageForText(name, newText)
	if lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}

	panel := &editor.DiffState{
		Old:           oldBuf,
		New:           newBuf,
		Layout:        editor.DiffUnified,
		Inline:        editor.DiffInlineWordAlt,
		Indicators:    editor.DiffClassic,
		LineSelection: true,
		Wrap:          true,
	}
	// DiffState.Stats subscribes to the UI signal graph. DiffPatch uses
	// the same line comparison without touching UI state on a worker.
	var added, deleted int
	for _, h := range editor.DiffPatch(path, path, oldBuf.String(), newBuf.String()).Hunks {
		for _, line := range h.Lines {
			switch line[0] {
			case '+':
				added++
			case '-':
				deleted++
			}
		}
	}
	return &DiffFile{
		Name:       name,
		Path:       path,
		ChangeKind: kind,
		Added:      added,
		Deleted:    deleted,
		PanelDiff:  panel,
	}
}

// newPreviewFile creates a read-only full-file DiffFile for inspecting an
// unchanged file inside the right-hand panel without adding it to Thread.Files
// (keeping Diff counts, sidebar stats, and Commit dialogs accurate).
func newPreviewFile(name, path, content string) *DiffFile {
	oldBuf := editor.NewBuffer(content)
	newBuf := editor.NewBuffer(content)
	lang := editor.LanguageForText(name, content)
	if lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	panel := &editor.DiffState{
		Old:             oldBuf,
		New:             newBuf,
		Layout:          editor.DiffUnified,
		Inline:          editor.DiffInlineWordAlt,
		Indicators:      editor.DiffClassic,
		LineSelection:   true,
		Wrap:            true,
		ExpandUnchanged: true,
	}
	return &DiffFile{
		Name:      name,
		Path:      path,
		PanelDiff: panel,
	}
}

// ReasoningBlock mirrors Arc UI's collapsible thinking block inside a chat turn.
type ReasoningBlock struct {
	ID       string
	Duration string
	Steps    []string
	Open     bool
}

// ToolCallItem is one tool execution row inside a grouped ToolCallGroup.
type ToolCallItem struct {
	ID       string
	ParentID string
	Kind     string           // "reasoning", "file", "edit", "delete", "search", "find", "command", "web", "subagent", "plan", "mcp", "status"
	Action   agent.ToolAction // Canonical semantic action ("read", "edit", "write", "search", "command", etc.)
	Target   string           // Clean primary subject (path, pattern · scope, unwrapped command, URL, role, etc.)
	Summary  string           // Optional human-readable intent (e.g. Bash description / run_command toolSummary)
	Label    string
	HookName string
	Meta     string
	Approval string // "", "approved", "denied"
	Running  bool
	Failed   bool
	Detail   string
	Images   []string
	ExitCode *int
	Open     bool
	command  string

	fullOutput string
	textOffset int    // Byte offset in the turn's text where the activity first appeared.
	afterBlock string // Text position anchor, including for activities without a provider block.
	blockID    string // Provider content order, when supplied.
	groupOpen  *bool  // Nil uses the group's default for the current turn state.

	workerText    string
	hookGroupOpen bool

	cachedDisplayKey toolDisplayCacheKey
	cachedDisplay    resolvedToolDisplay
	hasCachedDisplay bool
	sidecar          *MessageSidecar
}

type toolDisplayCacheKey struct {
	kind     string
	action   agent.ToolAction
	target   string
	summary  string
	label    string
	hookName string
	command  string
	detail   string
	running  bool
	worktree string
	locale   string
}

// PlanStep is one item in a turn's live task / plan checklist.
type PlanStep struct {
	Title  string
	Status string // "pending", "in_progress", "done", "failed", "skipped"
}

// MessageUsage stores token accounting and optional USD cost for an assistant turn.
type MessageUsage struct {
	InputTokens    int
	OutputTokens   int
	CachedTokens   int
	ThinkingTokens int
	TotalTokens    int
	ContextUsed    int
	ContextWindow  int
	CostUSD        float64
}

// PRBadge summarizes a newly created pull request detected from a turn's tool output.
type PRBadge struct {
	Repo   string
	Number string
	Title  string
	URL    string
}

// ToolCallGroup mirrors Arc UI's grouped collapsible Tool call card.
type ToolCallGroup struct {
	ID    string
	Label string
	Open  bool
	Items []*ToolCallItem
}

// InlineDiffBlock attaches a compact changed-files summary card directly to an
// assistant turn. Files stores a self-contained snapshot of that turn's edits
// so the card remains visible even after commits or app restarts.
type InlineDiffBlock struct {
	Active    int
	Paths     []string
	Files     []*DiffFile
	Collapsed bool

	// listScroll keeps per-pane scroll positions across layout reparenting (e.g.,
	// toggling the right Diff drawer) without sharing one ScrollState across split panes.
	listScroll map[string]*ui.ScrollState
}

func (b *InlineDiffBlock) scrollState(paneID string) *ui.ScrollState {
	if b.listScroll == nil {
		b.listScroll = make(map[string]*ui.ScrollState)
	}
	if st := b.listScroll[paneID]; st != nil {
		return st
	}
	st := ui.NewScrollState()
	b.listScroll[paneID] = st
	return st
}

// ApprovalState tracks whether an inline permission gate is still pending.
type ApprovalState int

const (
	ApprovalPending ApprovalState = iota
	ApprovalApproved
	ApprovalDenied
	ApprovalCancelled
)

// ApprovalParam is a key-value entry in the muted inset block of an ApprovalCard.
type ApprovalParam struct {
	Key   string
	Value string
}

// ApprovalCard embeds an interactive permission gate inline in chat.
type ApprovalCard struct {
	ID             string
	HookApprovalID string
	ToolID         string
	Risk           string // "high", "medium", "low"
	Headline       string
	Note           string
	Params         []ApprovalParam
	Options        []agent.ApprovalDecision
	State          ApprovalState
}

// Message is one user or assistant turn in a worktree conversation.
type Message struct {
	HandoffFrom        Provider
	HandoffTo          Provider
	autoHandoff        bool
	handoff            *handoffInput
	ID                 string
	IsUser             bool
	Text               string
	Attachments        []Attachment
	ThinkingLive       bool
	WorkOpen           bool   // Expands the outer "Worked for Xs" work-log section after completion
	WorkLiveCollapsed  bool   // Tracks explicit user collapse while ThinkingLive is true without mutating post-turn default
	WorkDuration       string // Elapsed duration displayed in the work-log header
	Reasoning          *ReasoningBlock
	Tools              *ToolCallGroup
	retry              *ToolCallItem
	retryNeedsResult   bool
	PlanSteps          []PlanStep
	PlanOpen           bool
	planSeen           bool // Sidecar: first live plan opens automatically.
	Questions          *QuestionCardState
	LiveQuestions      []*QuestionCardState
	Usage              *MessageUsage
	Suggestions        []string
	InlineDiff         *InlineDiffBlock
	CreatedPR          *PRBadge
	CI                 []config.SavedCI
	Approvals          []*ApprovalCard
	activityComplete   bool
	tuiSynced          bool
	outcome            agent.TurnOutcome
	lastError          string
	stream             agent.TurnStream
	timelineRecorded   bool
	mdDisplayIn        string // Cached raw display text used to avoid re-parsing Markdown link rewrites every frame
	mdDisplayWorktree  string
	mdDisplayStreaming bool
	mdDisplayOut       string

	textSig     *ui.Signal[string]
	doneSig     *ui.Signal[bool]
	activityRev *ui.Signal[int]
	sidecar     *MessageSidecar
}

func (m *Message) ensureTextSig() *ui.Signal[string] {
	if m.textSig == nil {
		m.textSig = ui.NewSignal(m.Text)
	}
	return m.textSig
}

func (m *Message) ensureDoneSig() *ui.Signal[bool] {
	if m.doneSig == nil {
		m.doneSig = ui.NewSignal(!m.ThinkingLive)
	}
	return m.doneSig
}

func (m *Message) syncSignals() {
	if m.textSig != nil && m.textSig.Peek() != m.Text {
		m.textSig.Set(m.Text)
	}
	done := !m.ThinkingLive
	if m.doneSig != nil && m.doneSig.Peek() != done {
		m.doneSig.Set(done)
	}
}

func (m *Message) formatDisplayMarkdown(raw, worktreePath string, streaming bool) string {
	if m == nil {
		return formatMarkdownLinks(raw, worktreePath, streaming)
	}
	if sc := m.sidecar; sc != nil {
		if sc.mdDisplayIn == raw && sc.mdDisplayWorktree == worktreePath && sc.mdDisplayStreaming == streaming && (raw == "" || sc.mdDisplayOut != "") {
			return sc.mdDisplayOut
		}
		sc.mdDisplayIn = raw
		sc.mdDisplayWorktree = worktreePath
		sc.mdDisplayStreaming = streaming
		sc.mdDisplayOut = formatMarkdownLinks(raw, worktreePath, streaming)
		return sc.mdDisplayOut
	}
	if m.mdDisplayIn == raw && m.mdDisplayWorktree == worktreePath && m.mdDisplayStreaming == streaming && (raw == "" || m.mdDisplayOut != "") {
		return m.mdDisplayOut
	}
	m.mdDisplayIn = raw
	m.mdDisplayWorktree = worktreePath
	m.mdDisplayStreaming = streaming
	m.mdDisplayOut = formatMarkdownLinks(raw, worktreePath, streaming)
	return m.mdDisplayOut
}

// QueuedMessage is a pending user prompt waiting to execute once the active
// agent turn finishes, or ready to interrupt/steer immediately.
type QueuedMessage struct {
	handoff        *handoffInput
	ID             string
	Text           string
	QuotedRefs     []string
	Attachments    []Attachment
	PermissionMode agent.PermissionMode
	asyncAnswer    *QuestionCardState
}

// WorkspaceMode identifies where a Thread runs on disk.
type WorkspaceMode string

const (
	// WorkspaceWorktree runs in an isolated linked Git worktree (default when empty).
	WorkspaceWorktree WorkspaceMode = "worktree"
	// WorkspaceMainRepo runs directly inside the registered repository's main checkout.
	WorkspaceMainRepo WorkspaceMode = "main"
	// WorkspaceQuick is a lightweight standalone conversation without a repo or worktree.
	WorkspaceQuick WorkspaceMode = "quick"
)

// Thread maps an agent conversation (and optional native terminal) to either an
// isolated Git worktree, a repository's main directory, or a lightweight quick chat.
type Thread struct {
	// A non-nil empty directory means the imported CLI did not record a cwd.
	ImportedDir *string
	checkingDir bool

	HandoffSource     string
	HandoffGoal       string
	cacheGeneration   string
	Unread            bool
	ID                string
	RepoID            string
	Title             string
	CustomTitle       string
	Branch            string
	BaseBranch        string
	WorktreePath      string
	Workspace         WorkspaceMode
	Provider          Provider
	ModelID           string
	Effort            string
	ServiceTier       string
	ServiceTiers      []agent.ServiceTier
	CurrentTier       string
	ModelLabel        string
	SessionID         string
	ForkPending       bool // Next turn forks SessionID into a new child session
	Mode              agent.PermissionMode
	SessionMode       agent.PermissionMode
	ContextWindowID   string
	ContextOptions    *agent.ContextWindowConfig
	AvailableCommands []agent.SlashCommand
	goalSupport       harness.GoalSupport
	goalSupportKey    goalCatalogKey
	goalSupportLoaded bool
	goal              *agent.Goal
	goalAt            time.Time
	pendingGoal       string
	goalRev           *ui.Signal[int]
	resumeOnQuota     bool
	goalUnsupported   bool
	goalFallback      string
	ContextUsed       int
	ContextWindow     int
	Status            ThreadStatus
	Elapsed           string
	StartedAt         time.Time
	lastActivity      time.Time // Runtime-only: updated on turn start, approval/question prompts, and turn completion; not persisted.
	Pinned            bool
	WorktreeCreating  bool // True while git worktree add is still running on disk
	worktreeMissing   bool
	Files             []*DiffFile
	diffScroll        *ui.ScrollState
	ReviewNotes       []config.SavedReviewNote
	Messages          []*Message
	Queue             []QueuedMessage
	TerminalLogs      []string
	Term              *terminal.Terminal
	TermErr           string
	termOpening       bool
	AgentTerm         *terminal.Terminal
	cancelTUIStart    context.CancelFunc
	tuiUsed           bool
	tuiStartedAt      time.Time
	tuiSyncSeq        uint64
	cancelTUISync     context.CancelFunc
	sessionRelease    <-chan struct{} // A stopped chat or closing PTY may still be writing the session.
	agentTermToken    string
	AgentTermCmd      string
	AgentTermErr      string
	RunHandle         *agent.RunHandle
	runningMessage    *Message
	tasks             []agent.BackgroundTask
	statusSig         *ui.Signal[ThreadStatus]
	turnRev           *ui.Signal[int]
	filesRev          *ui.Signal[int]
	sessionRev        *ui.Signal[int]
	outputRev         *ui.Signal[int]
	terminalRev       *ui.Signal[int]
	updatedAt         time.Time // Cached last-modified timestamp for mobile snapshots (avoids UI-thread os.Stat)
	ExternalSource    string
	ExternalID        string
	ExternalUpdatedAt string
	ExternalMsgCount  int

	// sidecar links this transient view to its Sidecar-owned ephemeral state.
	sidecar *ThreadSidecar
}

const maxTerminalLogLines = 300

func (t *Thread) appendTerminalLog(lines ...string) {
	if t == nil || len(lines) == 0 {
		return
	}
	t.TerminalLogs = append(t.TerminalLogs, lines...)
	if len(t.TerminalLogs) > maxTerminalLogLines {
		t.TerminalLogs = append([]string(nil), t.TerminalLogs[len(t.TerminalLogs)-maxTerminalLogLines:]...)
	}
	t.syncEphemeralSidecar()
}

func (t *Thread) touchActivity() {
	if t != nil {
		t.lastActivity = time.Now()
	}
}

// activityTime returns the thread's runtime activity timestamp for inbox sorting,
// falling back to StartedAt when no live event has updated lastActivity yet.
func (t *Thread) activityTime() time.Time {
	if t == nil {
		return time.Time{}
	}
	if !t.lastActivity.IsZero() {
		return t.lastActivity
	}
	return t.StartedAt
}

func (t *Thread) workspaceMode() WorkspaceMode {
	if t == nil {
		return WorkspaceWorktree
	}
	switch t.Workspace {
	case WorkspaceMainRepo, WorkspaceQuick, WorkspaceWorktree:
		return t.Workspace
	default:
		if t.RepoID == "" && strings.TrimSpace(t.WorktreePath) == "" {
			return WorkspaceQuick
		}
		return WorkspaceWorktree
	}
}

func (t *Thread) isWorktree() bool {
	return t.workspaceMode() == WorkspaceWorktree
}

func (t *Thread) isMainRepo() bool {
	return t.workspaceMode() == WorkspaceMainRepo
}

func (t *Thread) isQuickChat() bool {
	return t.workspaceMode() == WorkspaceQuick
}

func (t *Thread) hasWorkspaceDir() bool {
	return t != nil && !t.worktreeMissing && !t.isQuickChat() && strings.TrimSpace(t.WorktreePath) != ""
}

func (t *Thread) hasGitRepo() bool {
	return t.hasWorkspaceDir()
}

func (t *Thread) diffStats() (added, deleted int) {
	for _, f := range t.Files {
		added += f.Added
		deleted += f.Deleted
	}
	return added, deleted
}

// Keep the latest agent title underneath the user's name so clearing it restores automatic updates.
func (t *Thread) displayTitle() string {
	if t.CustomTitle != "" {
		return t.CustomTitle
	}
	return t.Title
}

func shortBranchName(branch string) string {
	for _, prefix := range []string{"feat/", "fix/", "chore/", "task/"} {
		if strings.HasPrefix(branch, prefix) {
			return strings.TrimPrefix(branch, prefix)
		}
	}
	return branch
}

func (t *Thread) shortBranch() string {
	return shortBranchName(t.Branch)
}
