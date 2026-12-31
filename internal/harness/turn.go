package harness

type SessionRef struct {
	Harness ID
	ID      string
}

type SessionMode string

const (
	SessionNew    SessionMode = "new"
	SessionResume SessionMode = "resume"
	SessionFork   SessionMode = "fork"
)

type SessionIntent struct {
	Mode            SessionMode
	Ref             SessionRef // required for resume/fork
	RequireExisting bool       // strict resume/fork: fail with ErrSessionNotFound, never start fresh
}

type AttachmentKind string

const (
	AttachmentImage AttachmentKind = "image"
	AttachmentFile  AttachmentKind = "file"
)

type Attachment struct {
	Kind     AttachmentKind
	Path     string
	Name     string
	MIMEType string
}

type MCPServer map[string]any // Engine passes MCP configuration; adapter translates per Harness

type HandoffContext struct {
	Turns []SessionTurn // ordered prior conversation
	Note  string        // optional neutral reference note
}

type TurnRequest struct {
	ThreadID       string // opaque correlation token for pooling, ReleaseThread, and out-of-band interactions
	WorkspaceDir   string
	Prompt         string // raw user text; adapter owns slash command resolution
	Attachments    []Attachment
	AddDirs        []string
	Session        SessionIntent
	Model          ModelID
	Effort         EffortID
	PermissionMode PermissionModeID
	ServiceTier    ServiceTierID
	ContextWindow  ContextWindowID
	MCPServers     []MCPServer
	Handoff        *HandoffContext
}

type Outcome string

const (
	OutcomeCompleted   Outcome = "completed"
	OutcomeFailed      Outcome = "failed"
	OutcomeCancelled   Outcome = "cancelled"
	OutcomeInterrupted Outcome = "interrupted"
)

type Completion struct {
	Outcome Outcome
	Err     string // adapter-neutral error text; empty when not failed
	Reason  string // optional stop/failure reason
}

type Run interface {
	Cancel()                                            // idempotent
	Steer(prompt string, attachments []Attachment) bool // false when unsupported/idle
	StopTask(taskID string) bool                        // false when unsupported/unknown
	Done() <-chan Completion                            // closed exactly once after all events
}
