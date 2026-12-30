package harness

// HookEvent is a non-blocking provider hook notification delivered to the host
// outside the Interaction contract (for example Stop, Notification, TUI
// session-token sync, or legacy direct-runner Bot PreToolUse fallbacks).
type HookEvent struct {
	ThreadID     string
	Provider     string // adapter ID from provider-qualified hook URLs
	EventName    string // "PreToolUse", "Notification", "Stop"
	SessionID    string
	SessionToken string
	ToolName     string
	Command      string
	Message      string
	ApprovalID   string
	Blocking     bool
}

// HookTransport is an optional host-facing capability implemented by a
// production Registry that owns provider hook servers and per-thread callback
// URLs. Hosts discover it through a type assertion on their injected Registry
// so the core Registry interface stays minimal and deterministic fixtures can
// supply a synthetic transport without opening loopback sockets.
type HookTransport interface {
	// EnsureHookTransport starts (idempotently) the registry-owned loopback
	// hook transport on port and installs handler for events no adapter mapped
	// to an interaction. Empty port selects an ephemeral port.
	EnsureHookTransport(port string, handler func(HookEvent)) error
	// HookURL returns the per-thread hook callback URL or "" when unavailable.
	HookURL(threadID string) string
	// HookURLFor returns a provider-qualified per-thread callback URL.
	HookURLFor(provider, threadID string) string
	// HookTransportURL returns the loopback base URL or "" when unavailable.
	HookTransportURL() string
	// ResolveHookApproval resolves a blocking host-owned hook approval.
	ResolveHookApproval(approvalID string, approved bool) bool
}
