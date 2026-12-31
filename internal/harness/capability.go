package harness

// Capabilities is the static descriptor of optional adapter operations. It is
// advisory preflight; runtime results remain authoritative.
type Capabilities struct {
	Sessions       SessionCapabilities
	Controls       RunControls
	Commands       CommandCapabilities
	Interactions   InteractionCapabilities
	NativeSessions NativeSessionCapabilities
	Inputs         InputCapabilities
}

type SessionCapabilities struct {
	Resume                bool // can resume an existing Native Session
	Fork                  bool // can fork an existing Native Session
	RequireExistingResume bool // can guarantee resume never starts fresh
}

type RunControls struct {
	Steer    bool
	StopTask bool
}

type CommandCapabilities struct {
	Discovery bool // explicit/event-driven command catalog discovery
}

type InteractionCapabilities struct {
	Approvals bool
	Questions bool
	OutOfBand bool // requests not tied to a Cove-started turn
}

type NativeSessionCapabilities struct {
	List   bool
	Export bool
}

type InputCapabilities struct {
	Images        bool
	Files         bool
	ExtraDirs     bool
	MCPServers    bool
	Handoff       bool
	Usage         bool
	ContextWindow bool
}

// Option IDs are opaque Harness-defined values persisted by Engine as strings.
type (
	ModelID          string
	EffortID         string
	PermissionModeID string
	ServiceTierID    string
	ContextWindowID  string
)

type CatalogScope struct {
	WorkspaceDir string
	Session      *SessionRef // nil = workspace/host scope
}

type Catalog struct {
	PermissionModes []PermissionModeOption
	Models          []ModelOption
	ServiceTiers    []ServiceTierOption
	ContextWindows  []ContextWindowOption
	Goal            GoalSupport
}

type PermissionModeOption struct {
	ID                PermissionModeID
	LabelKey          string // i18n key when localized by host
	Label             string
	DescriptionKey    string
	Description       string
	Danger            bool
	Default           bool
	AutoApprovesTools bool // Engine/Bot policy may skip interactive approvals
	ReadOnly          bool
}

type ModelOption struct {
	ID            ModelID
	Label         string
	DefaultEffort EffortID
	Efforts       []EffortOption
}

type EffortOption struct {
	ID    EffortID
	Label string
}

type ServiceTierOption struct {
	ID    ServiceTierID
	Label string
}

type ContextWindowOption struct {
	ID    ContextWindowID
	Label string
}

type GoalSupport struct {
	Command  string // advertised goal command spelling, "" when unavailable
	Controls []GoalControl
}

type GoalControl struct {
	Action   string // "status", "pause", "resume", "clear", "off"
	LabelKey string
	Command  string // provider command text placed in the composer
}

type CommandScope struct {
	WorkspaceDir string
	Session      *SessionRef
}

type Command struct {
	Name        string // without leading trigger
	Description string
	InputHint   string
	Trigger     string // normalized trigger prefix, "/" when omitted by adapter
	Builtin     string // "", "review", "compact", "goal" (Cove display role)
}
