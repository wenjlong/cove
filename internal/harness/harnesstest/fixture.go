package harnesstest

import (
	"testing"
	"time"

	"cove/internal/harness"
)

// OptionField identifies a TurnRequest option field for legacy normalization
// checks.
type OptionField string

const (
	OptionModel          OptionField = "model"
	OptionEffort         OptionField = "effort"
	OptionPermissionMode OptionField = "permission_mode"
	OptionServiceTier    OptionField = "service_tier"
	OptionContextWindow  OptionField = "context_window"
)

// LegacyOption declares a legacy stored option ID that an adapter must accept
// and normalize to a canonical catalog ID.
type LegacyOption struct {
	Field       OptionField
	LegacyID    string
	CanonicalID string
}

// Fixture supplies a synthetic adapter, registry, and scripted backend controls
// to RunConformance. Real adapter fixtures wire Driver methods to their injected
// fake transport and seed at least one synthetic native session in WorkspaceDir
// when the NativeSessions capability is advertised.
type Fixture struct {
	Adapter       harness.Adapter
	Registry      harness.Registry
	Driver        Driver
	WorkspaceDir  string
	Prompt        string
	ThreadID      string
	TaskID        string
	LegacyOptions []LegacyOption
	// WaitReady, when set, is called after BeginTurn returns a held run and
	// before the suite invokes Steer/StopTask/Cancel or resolves interactions.
	WaitReady func()
}

// NewFixture returns a Fake-backed conformance fixture with a temporary
// workspace and synthetic native session data.
func NewFixture(t testing.TB) Fixture {
	t.Helper()
	workspace := t.TempDir()
	fake := NewFake()
	ref := harness.SessionRef{Harness: fake.ID(), ID: "native-1"}
	updated := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	fake.Sessions = []harness.NativeSessionSummary{{
		Ref:          ref,
		Title:        "Synthetic native session",
		WorkspaceDir: workspace,
		UpdatedAt:    updated,
	}}
	fake.Transcripts = map[harness.SessionRef]harness.SessionTranscript{
		ref: {
			Ref:   ref,
			Title: "Synthetic native session",
			Turns: []harness.SessionTurn{
				{IsUser: true, Text: "Hello synthetic"},
				{
					IsUser:    false,
					Text:      "Done synthetic",
					Reasoning: []string{"Synthetic reasoning"},
					Tools: []harness.SessionToolCall{{
						ID:      "tool-1",
						Kind:    "command",
						Action:  harness.ToolActionCommand,
						Target:  "echo synthetic",
						Summary: "Run synthetic command",
						Label:   "Command",
						Detail:  "synthetic output",
					}},
					Usage: &harness.Usage{
						InputTokens:  10,
						OutputTokens: 5,
						TotalTokens:  15,
					},
				},
			},
		},
	}
	return Fixture{
		Adapter:      fake,
		Registry:     NewRegistry(fake),
		Driver:       fake,
		WorkspaceDir: workspace,
		Prompt:       "Synthetic conformance prompt",
		ThreadID:     "conformance-thread",
		TaskID:       "conformance-task",
		LegacyOptions: []LegacyOption{
			{Field: OptionPermissionMode, LegacyID: "legacy-plan", CanonicalID: "plan"},
			{Field: OptionModel, LegacyID: "legacy-model", CanonicalID: "fake-model"},
			{Field: OptionEffort, LegacyID: "legacy-medium", CanonicalID: "medium"},
			{Field: OptionServiceTier, LegacyID: "legacy-standard", CanonicalID: "standard"},
			{Field: OptionContextWindow, LegacyID: "legacy-128k", CanonicalID: "128k"},
		},
	}
}

// ValidTurnRequest builds a minimal syntactically valid turn request for the
// fixture.
func ValidTurnRequest(fixture Fixture) harness.TurnRequest {
	threadID := fixture.ThreadID
	if threadID == "" {
		threadID = "conformance-thread"
	}
	prompt := fixture.Prompt
	if prompt == "" {
		prompt = "Synthetic conformance prompt"
	}
	return harness.TurnRequest{
		ThreadID:     threadID,
		WorkspaceDir: fixture.WorkspaceDir,
		Prompt:       prompt,
		Session:      harness.SessionIntent{Mode: harness.SessionNew},
	}
}
