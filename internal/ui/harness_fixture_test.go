package coveui

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"cove/internal/agent"
	"cove/internal/agent/agenttest"
	"cove/internal/harness"
)

var syntheticApprovalSeq atomic.Int64

// syntheticHookTransport provides a deterministic harness.HookTransport for
// headless UI tests without opening loopback sockets. It records approval
// decisions resolved through handleHookEvent.
type syntheticHookTransport struct {
	mu             sync.Mutex
	baseURL        string
	handler        func(harness.HookEvent)
	approvals      map[string]bool
	approvalSeq    []string
	ensuredEnglish int
}

func newSyntheticHookTransport() *syntheticHookTransport {
	return &syntheticHookTransport{approvals: map[string]bool{}}
}

func (t *syntheticHookTransport) EnsureHookTransport(port string, handler func(harness.HookEvent)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if handler != nil {
		t.handler = handler
	}
	if strings.TrimSpace(port) == "" {
		port = "0"
	}
	if t.baseURL == "" {
		t.baseURL = "http://127.0.0.1:" + port
		if port == "0" {
			t.baseURL = "http://127.0.0.1:49152"
		}
	}
	t.ensuredEnglish++
	return nil
}

func (t *syntheticHookTransport) HookURL(threadID string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.baseURL == "" {
		return ""
	}
	return t.baseURL + "/hook/" + threadID
}

func (t *syntheticHookTransport) HookURLFor(provider, threadID string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.baseURL == "" {
		return ""
	}
	base := t.baseURL + "/hook/" + threadID
	if strings.TrimSpace(provider) == "" {
		return base
	}
	return base + "?provider=" + provider
}

func (t *syntheticHookTransport) HookTransportURL() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.baseURL
}

func (t *syntheticHookTransport) BaseURL() string { return t.HookTransportURL() }

func (t *syntheticHookTransport) ThreadURL(threadID string) string { return t.HookURL(threadID) }

func (t *syntheticHookTransport) ThreadURLFor(provider, threadID string) string {
	return t.HookURLFor(provider, threadID)
}

func (t *syntheticHookTransport) approval(approvalID string) (bool, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	approved, ok := t.approvals[approvalID]
	return approved, ok
}

func (t *syntheticHookTransport) resetApprovals() {
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.approvals)
	t.approvalSeq = nil
}

// fireBlockingPreToolUse delivers a blocking PreToolUse hook event through the
// synthetic transport handler and returns its approval ID so tests can assert
// the resolved decision without opening loopback sockets.
func (t *syntheticHookTransport) fireBlockingPreToolUse(threadID, sessionToken, command string) string {
	id := fmt.Sprintf("hook-ap-test-%d", syntheticApprovalSeq.Add(1))
	t.emit(harness.HookEvent{
		ThreadID:     threadID,
		EventName:    "PreToolUse",
		SessionToken: sessionToken,
		ToolName:     "Bash",
		Command:      command,
		ApprovalID:   id,
		Blocking:     true,
	})
	return id
}

func (t *syntheticHookTransport) ResolveHookApproval(approvalID string, approved bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if strings.TrimSpace(approvalID) == "" {
		return false
	}
	t.approvals[approvalID] = approved
	t.approvalSeq = append(t.approvalSeq, approvalID)
	return true
}

func (t *syntheticHookTransport) resolvedApprovals() map[string]bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]bool, len(t.approvals))
	for k, v := range t.approvals {
		out[k] = v
	}
	return out
}

func (t *syntheticHookTransport) emit(ev harness.HookEvent) {
	t.mu.Lock()
	handler := t.handler
	t.mu.Unlock()
	if handler != nil {
		handler(ev)
	}
}

// combinedHarnessRegistry exposes a Registry plus an optional synthetic
// hook transport capability for App's harness.HookTransport type assertion.
type combinedHarnessRegistry struct {
	harness.Registry
	transport *syntheticHookTransport
}

func (r *combinedHarnessRegistry) EnsureHookTransport(port string, handler func(harness.HookEvent)) error {
	return r.transport.EnsureHookTransport(port, handler)
}

func (r *combinedHarnessRegistry) HookURL(threadID string) string {
	return r.transport.HookURL(threadID)
}

func (r *combinedHarnessRegistry) HookURLFor(provider, threadID string) string {
	return r.transport.HookURLFor(provider, threadID)
}

func (r *combinedHarnessRegistry) HookTransportURL() string { return r.transport.HookTransportURL() }

func (r *combinedHarnessRegistry) ResolveHookApproval(approvalID string, approved bool) bool {
	return r.transport.ResolveHookApproval(approvalID, approved)
}

func testHookTransport(a *App) *syntheticHookTransport {
	if a == nil {
		return nil
	}
	if registry, ok := a.Harnesses.(*combinedHarnessRegistry); ok {
		return registry.transport
	}
	return nil
}

func init() {
	headlessHarnessRegistry = func(a *App) harness.Registry {
		transport := newSyntheticHookTransport()
		base := agenttest.OverlayLegacyRunnerRegistry(agenttest.NewRegistry(), agenttest.RunnerOverlayOptions{
			Runner: func() agent.Runner { return a.Runner },
			HookURL: func(threadID string) string {
				return a.hookThreadURL(threadID)
			},
			SessionCacheGeneration: func(threadID string) string {
				eng := a.engineSnapshot()
				if eng == nil {
					return ""
				}
				gen := eng.SessionCacheGeneration()
				if th, err := eng.ThreadByID(threadID); err == nil && th.CacheGeneration != "" {
					gen += th.CacheGeneration
				}
				return gen
			},
			ThreadCommands: func(threadID string) []agent.SlashCommand {
				eng := a.engineSnapshot()
				if eng == nil {
					return nil
				}
				if th, err := eng.ThreadByID(threadID); err == nil {
					return th.AvailableCommands
				}
				return nil
			},
		})
		return &combinedHarnessRegistry{Registry: base, transport: transport}
	}
}
