// Package harness defines the neutral contract between the Cove Workspace
// Engine and per-Harness agent adapters. It is a leaf package and depends only
// on the Go standard library.
package harness

import (
	"context"
	"errors"
)

// ID is the persisted and wire Harness identifier, for example "claude".
type ID string

// Display holds the user-facing names of a Harness.
type Display struct {
	Name  string // short name, e.g. "Claude"
	Label string // descriptive label, e.g. "Claude Code"
}

// Status reports how a Harness executable is installed on the host.
type Status struct {
	Installed bool
	Path      string // resolved executable path when installed
	InWSL     bool   // executable is reached through WSL
}

var (
	ErrUnknownHarness     = errors.New("harness: unknown harness")
	ErrUnsupported        = errors.New("harness: unsupported operation")
	ErrInvalidOption      = errors.New("harness: invalid option")
	ErrInvalidSession     = errors.New("harness: invalid session reference")
	ErrSessionNotFound    = errors.New("harness: session not found")
	ErrInvalidInteraction = errors.New("harness: invalid interaction")
)

// Adapter is the per-Harness implementation of the neutral contract.
type Adapter interface {
	ID() ID
	Aliases() []string
	Display() Display
	Status(ctx context.Context) Status
	Capabilities() Capabilities

	Catalog(ctx context.Context, scope CatalogScope) (Catalog, error)
	DiscoverCommands(ctx context.Context, scope CommandScope) ([]Command, error)

	BeginTurn(ctx context.Context, req TurnRequest, emit func(Event)) (Run, error)
	ReleaseThread(ctx context.Context, threadID string)

	ResolveInteraction(ctx context.Context, ref InteractionRef, response InteractionResponse) (ResolutionStatus, error)
	SubscribeInteractions(observer func(InteractionRequest)) (unsubscribe func())

	ListNativeSessions(ctx context.Context, q NativeSessionQuery) ([]NativeSessionSummary, error)
	ExportSession(ctx context.Context, ref SessionRef) (SessionTranscript, error)
}

// Registry resolves persisted and wire Harness identifiers to adapters and owns
// the host-facing lifecycle and out-of-band interaction subscription.
type Registry interface {
	Resolve(id string) (Adapter, error) // canonical ID or alias
	All() []Adapter
	SubscribeInteractions(observer func(InteractionRequest)) (unsubscribe func())
	Close(ctx context.Context) error // host-owned lifecycle
}
