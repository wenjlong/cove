package harness

type InteractionRef struct {
	Harness ID
	ID      string
}

type InteractionKind string

const (
	InteractionApproval InteractionKind = "approval"
	InteractionQuestion InteractionKind = "question"
)

type InteractionRequest struct {
	Ref          InteractionRef
	Kind         InteractionKind
	ThreadID     string      // correlation token supplied by TurnRequest; may be empty for external sessions
	Session      *SessionRef // native session when known
	WorkspaceDir string
	Approval     *ApprovalRequest
	Question     *QuestionRequest
}

type ApprovalRequest struct {
	ToolID   string
	Headline string
	Risk     string // "high", "medium", "low", or empty
	Note     string
	Params   []ApprovalParam
	Options  []ApprovalDecision // nil = allow_once/allow_always/deny
}

type ApprovalParam struct {
	Key   string
	Value string
}

type ApprovalDecision string

const (
	ApprovalAllowOnce   ApprovalDecision = "allow_once"
	ApprovalAllowAlways ApprovalDecision = "allow_always"
	ApprovalDeny        ApprovalDecision = "deny"
)

type QuestionRequest struct {
	Async     bool // non-blocking follow-up item answered with the next user prompt
	CanCancel bool
	Items     []QuestionItem
}

type InteractionResponse struct {
	Approval *ApprovalResponse
	Question *QuestionResponse
}

type ApprovalResponse struct{ Decision ApprovalDecision }

type QuestionResponse struct {
	Answers []QuestionAnswer
	Cancel  bool
}

type ResolutionStatus string

const (
	ResolutionAccepted        ResolutionStatus = "accepted"
	ResolutionAlreadyResolved ResolutionStatus = "already_resolved"
	ResolutionNotFound        ResolutionStatus = "not_found"
)
