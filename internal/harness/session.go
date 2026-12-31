package harness

import "time"

type NativeSessionQuery struct {
	WorkspaceDir string
	Since        time.Time // zero = all
}

type NativeSessionSummary struct {
	Ref          SessionRef
	Title        string
	WorkspaceDir string
	UpdatedAt    time.Time
}

type SessionTranscript struct {
	Ref   SessionRef
	Title string
	Turns []SessionTurn
}

type SessionTurn struct {
	IsUser    bool
	Text      string
	Reasoning []string
	Tools     []SessionToolCall
	Usage     *Usage
}

type SessionToolCall struct {
	ID      string
	Kind    string
	Action  ToolAction
	Target  string
	Summary string
	Label   string
	Detail  string
	Failed  bool
}
