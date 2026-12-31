// Package core implements Cove's UI-agnostic workspace engine for headless
// daemon execution (`cove serve`) and shared remote/desktop orchestration.
// It owns repository metadata, worktree threads, live CLI agent runs, loopback
// hook approvals, Git diffs/commits/PRs, and an incremental event ring buffer.
package core

import (
	"encoding/json"
	"slices"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
)

// HostInfo describes the Cove host serving remote mobile clients over Tailscale.
type HostInfo struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	TailscaleHost string   `json:"tailscale_host"`
	Version       string   `json:"version"`
	Online        bool     `json:"online"`
	Capabilities  []string `json:"capabilities,omitempty"`
}

// Repo describes a local Git repository or workspace folder registered in Cove.
type Repo struct {
	saved *config.SavedRepo
	ID    string `json:"id"`
	Name  string `json:"name"`
	Path  string `json:"path"`
	// Older iOS clients require this key even when the workspace has no Git branch.
	BaseBranch     string   `json:"base_branch"`
	CurrentBranch  string   `json:"current_branch,omitempty"`
	DetachedHead   bool     `json:"detached_head,omitempty"`
	Branches       []string `json:"branches,omitempty"`
	NonGit         bool     `json:"non_git,omitempty"`
	SubRepos       []string `json:"sub_repos,omitempty"`
	RemoteHost     string   `json:"remote_host,omitempty"`
	RemoteSlug     string   `json:"remote_slug,omitempty"`
	AvatarPath     string   `json:"avatar_path,omitempty"`
	Pinned         bool     `json:"pinned,omitempty"`
	ExternalSource string   `json:"external_source,omitempty"`
	ExternalID     string   `json:"external_id,omitempty"`
}

// PlanStep represents one checklist item inside an assistant turn.
type PlanStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // "pending", "in_progress", "done", "failed", "skipped"
}

// ToolCall represents one tool invocation inside an assistant turn.
type ToolCall struct {
	ID           string   `json:"id"`
	ParentID     string   `json:"parent_id,omitempty"`
	Kind         string   `json:"kind"` // "read", "edit", "command", etc.
	Target       string   `json:"target,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	Approval     string   `json:"approval,omitempty"`
	Label        string   `json:"label"`
	HookName     string   `json:"hook_name,omitempty"`
	Command      string   `json:"command,omitempty"`
	DurationText string   `json:"duration_text"`
	IsRunning    bool     `json:"is_running"`
	Failed       bool     `json:"failed,omitempty"`
	Output       string   `json:"output"`
	Images       []string `json:"images,omitempty"`
	ExitCode     *int     `json:"exit_code,omitempty"`

	TextOffset int                `json:"-"`
	Action     harness.ToolAction `json:"-"`
	blockID    string
	afterBlock string
}

// MessageImage describes a preview in a mobile chat turn.
type MessageImage struct {
	ID       string `json:"id"`
	Alt      string `json:"alt"`
	URL      string `json:"url,omitempty"`
	Markdown string `json:"markdown,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}

// MessageFile describes a downloadable local file referenced by or attached to a chat turn.
type MessageFile struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Path     string   `json:"path,omitempty"`
	Size     int64    `json:"size,omitempty"`
	Version  string   `json:"version,omitempty"`
	MIMEType string   `json:"mime_type,omitempty"`
	Links    []string `json:"links,omitempty"`
	Attached bool     `json:"attached,omitempty"`
}

// Message represents one user or assistant turn in a thread transcript.
type Message struct {
	saved             *config.SavedMessage
	ID                string                 `json:"id"`
	Role              string                 `json:"role"` // "user", "assistant"
	Text              string                 `json:"text"`
	AttachedSummary   string                 `json:"attached_summary,omitempty"`
	AutoHandoff       bool                   `json:"auto_handoff,omitempty"`
	Outcome           string                 `json:"outcome,omitempty"`
	WorkDuration      string                 `json:"work_duration,omitempty"`
	ReasoningDuration string                 `json:"reasoning_duration,omitempty"`
	ReasoningSteps    []string               `json:"reasoning_steps,omitempty"`
	PlanSteps         []PlanStep             `json:"plan_steps,omitempty"`
	Tools             []ToolCall             `json:"tools,omitempty"`
	Timeline          []TimelineEntry        `json:"timeline,omitempty"`
	IsStreaming       bool                   `json:"is_streaming,omitempty"`
	Questions         []Questionnaire        `json:"questions,omitempty"`
	ChangedFiles      []DiffFile             `json:"changed_files,omitempty"`
	CI                []config.SavedCI       `json:"ci,omitempty"`
	Images            []MessageImage         `json:"images,omitempty"`
	ImageFiles        []string               `json:"-"` // Host-only attachment paths.
	Files             []MessageFile          `json:"files,omitempty"`
	AttachmentFiles   []string               `json:"-"` // Host-only non-image attachment paths.
	HandoffFrom       string                 `json:"handoff_from,omitempty"`
	HandoffTo         string                 `json:"handoff_to,omitempty"`
	Usage             *config.SavedUsage     `json:"usage,omitempty"`
	Suggestions       []string               `json:"suggestions,omitempty"`
	CreatedPR         *config.SavedPRBadge   `json:"created_pr,omitempty"`
	Approvals         []config.SavedApproval `json:"approvals,omitempty"`
	BackgroundRun     *config.SavedAgentRun  `json:"-"`
	QuotedFiles       []string               `json:"-"`
	StagedAttachments []StagedAttachment     `json:"-"`

	// SavedQuestions preserves the pre-QuestionHistory public wire field. It is
	// a serialization projection of canonical QuestionHistory, not storage.
	SavedQuestions   []byte                 // Wire-compatible JSON projection of QuestionHistory.
	QuestionHistory  []QuestionHistoryEntry `json:"-"` // Canonical resolved/dismissed questionnaire history.
	activities       []ToolCall
	timelineRecorded bool
	tuiSynced        bool                     // Created or updated by TUI session capture.
	PermissionMode   harness.PermissionModeID `json:"-"` // Preserved on queued messages for UI projection.
}

// TimelineRecorded reports whether timeline entries were recorded directly by
// the turn stream rather than synthesized from legacy flat tool/text fields.
func (m Message) TimelineRecorded() bool {
	return m.timelineRecorded
}

// DiffLine is one line in a structured unified diff returned to mobile clients.
type DiffLine struct {
	Kind       string `json:"kind"` // "context", "addition", "deletion"
	LineNumber int    `json:"line_number"`
	Text       string `json:"text"`
}

// DiffFile is a structured per-file unified diff.
type DiffFile struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Path       string     `json:"path"`
	ChangeKind string     `json:"change_kind"` // "A", "M", "D"
	Added      int        `json:"added"`
	Deleted    int        `json:"deleted"`
	HunkHeader string     `json:"hunk_header"`
	Lines      []DiffLine `json:"lines,omitempty"`
}

// Thread is a live or persisted agent conversation attached to a worktree or repo.
type Thread struct {
	saved             *config.SavedThread
	ID                string                       `json:"id"`
	RepoID            string                       `json:"repo_id,omitempty"`
	RepoName          string                       `json:"repo_name"`
	Title             string                       `json:"title"`
	CustomTitle       string                       `json:"custom_title,omitempty"`
	Pinned            bool                         `json:"pinned,omitempty"`
	Snippet           string                       `json:"snippet"`
	Branch            string                       `json:"branch"`
	BaseBranch        string                       `json:"base_branch"`
	WorktreePath      string                       `json:"worktree_path,omitempty"`
	Workspace         string                       `json:"workspace,omitempty"` // "worktree", "main", "quick"
	Provider          string                       `json:"provider"`
	Model             string                       `json:"model"`
	ModelID           string                       `json:"model_id,omitempty"`
	Effort            string                       `json:"effort,omitempty"`
	ServiceTier       string                       `json:"service_tier,omitempty"`
	ServiceTiers      []harness.ServiceTier        `json:"service_tiers,omitempty"`
	CurrentTier       string                       `json:"current_tier,omitempty"`
	ContextWindowID   string                       `json:"context_window_id,omitempty"`
	ContextOptions    *harness.ContextWindowConfig `json:"-"`
	ContextUsed       int                          `json:"context_used,omitempty"`
	ContextWindow     int                          `json:"context_window,omitempty"`
	Goal              *config.SavedGoal            `json:"goal,omitempty"`
	CacheGeneration   string                       `json:"-"`
	ForkPending       bool                         `json:"fork_pending,omitempty"`
	Tasks             []harness.BackgroundTask     `json:"tasks,omitempty"`
	HandoffSource     string                       `json:"handoff_source,omitempty"`
	HandoffGoal       string                       `json:"handoff_goal,omitempty"`
	ImportedDir       *string                      `json:"imported_dir,omitempty"`
	ExternalSource    string                       `json:"external_source,omitempty"`
	ExternalID        string                       `json:"external_id,omitempty"`
	ExternalUpdatedAt string                       `json:"external_updated_at,omitempty"`
	ExternalMsgCount  int                          `json:"external_msg_count,omitempty"`
	SessionID         string                       `json:"session_id,omitempty"`
	TUIStartedAt      string                       `json:"tui_started_at,omitempty"`
	Unread            bool                         `json:"unread,omitempty"`
	Status            string                       `json:"status"` // "waiting", "running", "ready"
	UpdatedAt         time.Time                    `json:"updated_at"`
	Added             int                          `json:"added"`
	Deleted           int                          `json:"deleted"`
	PRNumber          string                       `json:"pr_number,omitempty"`
	PRURL             string                       `json:"pr_url,omitempty"`
	Messages          []Message                    `json:"messages,omitempty"`
	CanManageQueue    bool                         `json:"can_manage_queue,omitempty"`
	QueuedMessages    []Message                    `json:"queued_messages"`
	Diffs             []DiffFile                   `json:"diffs,omitempty"`
	PermissionMode    harness.PermissionModeID     `json:"permission_mode,omitempty"`
	Permissions       []PermissionOption           `json:"permissions,omitempty"`
	AvailableCommands []harness.SlashCommand       `json:"available_commands,omitempty"`
	ReviewNotes       []config.SavedReviewNote     `json:"review_notes,omitempty"`
	customTitle       string
	serviceTier       string
	cachedCommands    []harness.SlashCommand
	queue             []queuedMessage
	reviewNotes       []config.SavedReviewNote
}

// Approval represents an interactive tool permission gate (PreToolUse hook or ACP).
type Approval struct {
	ID                   string    `json:"id"`
	HookApprovalID       string    `json:"hook_approval_id,omitempty"`
	ThreadID             string    `json:"thread_id"`
	RepoName             string    `json:"repo_name"`
	Branch               string    `json:"branch"`
	WorktreeRelativePath string    `json:"worktree_relative_path"`
	Provider             string    `json:"provider"`
	ToolName             string    `json:"tool_name"`
	Command              string    `json:"command"`
	CreatedAt            time.Time `json:"created_at"`
	Decision             string    `json:"decision,omitempty"` // "", "approved", "always_allowed", "denied"
	MessageID            string    `json:"-"`                  // Transcript message that owns this approval gate.
	ToolID               string    `json:"-"`                  // Work-log tool row that requested approval.
	interactionRef       *harness.InteractionRef
	interactionAdapter   harness.Adapter
	// runMessageID ties an in-turn/OOB approval to the active run whose
	// message ID matched when the request arrived, so turn completion can
	// clean only interactions owned by that run.
	runMessageID string
}

// QuestionHistoryEntry is the canonical presentation record of a resolved,
// submitted, or dismissed questionnaire attached to a transcript message.
type QuestionHistoryEntry struct {
	ID        string                   `json:"id"`
	Items     []harness.QuestionItem   `json:"items"`
	Answers   []harness.QuestionAnswer `json:"answers,omitempty"`
	Submitted bool                     `json:"submitted,omitempty"`
	Skipped   bool                     `json:"skipped,omitempty"`
	Async     bool                     `json:"async,omitempty"`
	Echo      string                   `json:"echo,omitempty"`
	Offset    int                      `json:"offset,omitempty"`
	ToolIndex int                      `json:"tool_index,omitempty"`
}

func cloneQuestionHistoryEntry(in QuestionHistoryEntry) QuestionHistoryEntry {
	cp := in
	cp.Items = make([]harness.QuestionItem, len(in.Items))
	for i, item := range in.Items {
		cp.Items[i] = cloneQuestionItem(item)
	}
	cp.Answers = make([]harness.QuestionAnswer, len(in.Answers))
	for i, ans := range in.Answers {
		cp.Answers[i] = harness.QuestionAnswer{
			Selected: slices.Clone(ans.Selected),
			Other:    ans.Other,
		}
	}
	return cp
}

func cloneQuestionHistory(entries []QuestionHistoryEntry) []QuestionHistoryEntry {
	if entries == nil {
		return nil
	}
	out := make([]QuestionHistoryEntry, len(entries))
	for i, entry := range entries {
		out[i] = cloneQuestionHistoryEntry(entry)
	}
	return out
}

// projectSavedQuestions serializes canonical question history into the legacy
// SavedQuestions wire bytes without storing it as canonical state.
func projectSavedQuestions(history []QuestionHistoryEntry) []byte {
	if len(history) == 0 {
		return nil
	}
	raw, err := json.Marshal(history)
	if err != nil {
		return nil
	}
	return raw
}

// ModelOption describes one selectable LLM model for a CLI agent provider.
type ModelOption struct {
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
}

// PermissionOption is a provider-native mode and its host-localized label.
type PermissionOption struct {
	ID    harness.PermissionModeID `json:"id"`
	Label string                   `json:"label"`
}

// AgentInfo describes one CLI coding agent configured on the host.
type AgentInfo struct {
	ID                string                 `json:"id"`
	Name              string                 `json:"name"`
	Label             string                 `json:"label"`
	Enabled           bool                   `json:"enabled"`
	Installed         bool                   `json:"installed"`
	DefaultModel      string                 `json:"default_model,omitempty"`
	Models            []ModelOption          `json:"models,omitempty"`
	Permissions       []PermissionOption     `json:"permissions,omitempty"`
	AvailableCommands []harness.SlashCommand `json:"available_commands,omitempty"`
}

// DirEntry describes one subdirectory returned by the host directory browser.
type DirEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsGitRepo bool   `json:"is_git_repo"`
}

// DirListing is returned by GET /api/v1/fs/list for remote directory picking.
type DirListing struct {
	CurrentPath string     `json:"current_path"`
	ParentPath  string     `json:"parent_path,omitempty"`
	IsGitRepo   bool       `json:"is_git_repo"`
	Entries     []DirEntry `json:"entries"`
}

// Snapshot is the full workspace state returned by GET /api/v1/snapshot.
type Snapshot struct {
	Host      HostInfo    `json:"host"`
	Repos     []Repo      `json:"repos"`
	Agents    []AgentInfo `json:"agents"`
	Threads   []Thread    `json:"threads"`
	Approvals []Approval  `json:"approvals"`
	EventSeq  uint64      `json:"event_seq"`
}

// Event is a sequenced incremental update published over SSE.
type Event struct {
	Seq       uint64    `json:"seq"`
	Kind      string    `json:"kind"`
	Timestamp time.Time `json:"timestamp"`
	Payload   any       `json:"payload,omitempty"`
}

// CreateThreadInput describes a remote request to launch a new agent task.
type CreateThreadInput struct {
	RepoName       string  `json:"repo_name,omitempty"`
	RepoPath       string  `json:"repo_path,omitempty"`
	WorkspaceMode  string  `json:"workspace_mode"` // "worktree", "existing", "main", or "quick"
	WorktreePath   string  `json:"worktree_path,omitempty"`
	BaseBranch     string  `json:"base_branch,omitempty"`
	Provider       string  `json:"provider"`
	Model          string  `json:"model,omitempty"`    // Legacy model field.
	ModelID        *string `json:"model_id,omitempty"` // An explicit empty ID selects the CLI default.
	ModelLabel     string  `json:"model_label,omitempty"`
	Effort         string  `json:"effort,omitempty"`
	ServiceTier    *string `json:"service_tier,omitempty"`
	Prompt         string  `json:"prompt"`
	PermissionMode string  `json:"permission_mode,omitempty"`
}

// UpdateThreadInput updates thread metadata, model settings, permission mode,
// pin state, custom title, or shared unread state.
type UpdateThreadInput struct {
	Unread         *bool   `json:"unread,omitempty"`
	Pinned         *bool   `json:"pinned,omitempty"`
	CustomTitle    *string `json:"custom_title,omitempty"`
	PermissionMode *string `json:"permission_mode,omitempty"`
	ModelID        string  `json:"model_id,omitempty"`
	ModelLabel     string  `json:"model_label,omitempty"`
	Effort         string  `json:"effort,omitempty"`
	ServiceTier    *string `json:"service_tier,omitempty"`
}

// Handoff carries host-generated hidden context for handoff or edited turns.
// Engine converts it into neutral HandoffContext turns/note for adapters.
type Handoff struct {
	Context  string `json:"context,omitempty"`
	Snapshot string `json:"snapshot,omitempty"`
	AutoNote bool   `json:"auto_note,omitempty"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
}

// SendMessageInput describes a follow-up prompt sent to an existing thread.
type SendMessageInput struct {
	Attachments     []AttachmentUpload `json:"attachments,omitempty"`
	Text            string             `json:"text"`
	AttachedSummary string             `json:"attached_summary,omitempty"`
	QuotedFiles     []string           `json:"quoted_files,omitempty"`
	PermissionMode  string             `json:"permission_mode,omitempty"` // "ask", "auto_edit", "plan_only"
	Handoff         *Handoff           `json:"handoff,omitempty"`
	// LocalAttachments are host-local files already on disk (desktop composer).
	// They are never serialized over the remote API.
	LocalAttachments []StagedAttachment `json:"-"`
}

// PRResult reports a newly created GitHub pull request.
type PRResult struct {
	Number string `json:"number"`
	URL    string `json:"url"`
}
