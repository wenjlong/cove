package harness

// SlashCommand describes a composer command available through a CLI agent.
// It is the legacy wire/persistence shape; adapter-facing contracts use Command.
type SlashCommand struct {
	Name        string
	Description string
	InputHint   string
	Trigger     string `json:"trigger,omitempty"`
	Builtin     string `json:"builtin,omitempty"`
}

// TurnOutcome describes a turn that ended without completing normally.
type TurnOutcome string

const (
	TurnFailed      TurnOutcome = "failed"
	TurnCancelled   TurnOutcome = "cancelled"
	TurnInterrupted TurnOutcome = "interrupted"
)

type ContextWindowChoice struct {
	Value string
	Label string
}

type ContextWindowConfig struct {
	Current string
	Choices []ContextWindowChoice
}

// ServiceTier keeps provider-specific wire IDs separate from display names.
type ServiceTier struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PermissionOption describes one selectable native permission mode.
type PermissionOption struct {
	Label       string
	Description string
	Current     bool
	ID          PermissionModeID
	FlagHint    string
	LabelKey    string
	DescKey     string
	Danger      bool
}

type SessionConfig struct {
	Modes         []PermissionOption
	ServiceTiers  []ServiceTier
	CurrentTier   string
	Mode          PermissionModeID
	ContextWindow *ContextWindowConfig
}
