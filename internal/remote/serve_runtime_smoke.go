//go:build smoke

package remote

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"cove/internal/agent"
	"cove/internal/agent/agenttest"
	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

const smokeFakeHarnessEnv = "COVE_SMOKE_FAKE_HARNESS"

// newServeRuntime switches cove-serve to deterministic synthetic agent and
// harness runtimes when built with `-tags smoke` and launched with
// COVE_SMOKE_FAKE_HARNESS=1. Release builds never compile this file.
func newServeRuntime(preventSleep bool) (agent.Runner, harness.Registry) {
	if strings.TrimSpace(os.Getenv(smokeFakeHarnessEnv)) == "1" {
		return newSmokeRunner(), newSmokeRegistry()
	}
	runner := agent.NewExecRunner()
	runner.SetPreventSleep(preventSleep)
	registry := agent.NewHarnessRegistry(agent.RegistryOptions{Runner: runner})
	return runner, registry
}

type smokeRunner struct {
	seq atomic.Int64
}

func newSmokeRunner() agent.Runner {
	return &smokeRunner{}
}

func formatSmokeApproval(dec agent.ApprovalDecision) string {
	switch dec {
	case agent.ApprovalAllowOnce:
		return "allow_once"
	case agent.ApprovalAllowAlways:
		return "allow_always"
	case agent.ApprovalDeny:
		return "deny"
	default:
		return fmt.Sprintf("unknown(%d)", dec)
	}
}

func (r *smokeRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	decisionCh := make(chan agent.ApprovalDecision, 1)
	needsApproval := strings.Contains(req.Prompt, "[smoke:approve]")
	approvalID := fmt.Sprintf("smoke-approval-%d", r.seq.Add(1))

	go func() {
		defer close(done)
		if !needsApproval {
			onEvent(agent.Event{
				Kind:    agent.EventText,
				BlockID: "smoke-bot-1",
				Text:    fmt.Sprintf("[smoke-runner:%s] echo: %s", req.Provider, strings.TrimSpace(req.Prompt)),
			})
			onEvent(agent.Event{Kind: agent.EventDone})
			return
		}
		onEvent(agent.Event{
			Kind:             agent.EventApproval,
			ApprovalID:       approvalID,
			ApprovalHeadline: "Run smoke command",
			ToolCommand:      "echo smoke-requires-approval",
		})
		select {
		case dec := <-decisionCh:
			onEvent(agent.Event{
				Kind:    agent.EventText,
				BlockID: "smoke-bot-1",
				Text:    fmt.Sprintf("[smoke-bot] approval=%s", formatSmokeApproval(dec)),
			})
			onEvent(agent.Event{Kind: agent.EventDone})
		case <-ctx.Done():
			onEvent(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled})
		}
	}()

	return agent.NewInteractiveRunHandle(nil, done, func(id string, decision agent.ApprovalDecision) bool {
		if !needsApproval || id != approvalID {
			return false
		}
		select {
		case decisionCh <- decision:
			return true
		default:
			return false
		}
	}), nil
}

type smokeAdapter struct {
	*harnesstest.Fake
	seq atomic.Int64
}

func (a *smokeAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := string(a.ID())
	seq := a.seq.Add(1)
	sessID := req.Session.Ref.ID
	if sessID == "" {
		sessID = fmt.Sprintf("smoke-%s-%d", id, seq)
	}
	done := make(chan harness.Completion, 1)
	go func() {
		emit(harness.SessionBound{Session: harness.SessionRef{Harness: a.ID(), ID: sessID}})
		emit(harness.TextDelta{
			TextID:  fmt.Sprintf("smoke-text-%d", seq),
			BlockID: "smoke-block-1",
			Text:    fmt.Sprintf("[smoke-harness:%s] echo: %s", id, strings.TrimSpace(req.Prompt)),
		})
		done <- harness.Completion{Outcome: harness.OutcomeCompleted}
		close(done)
	}()
	return &smokeHarnessRun{done: done}, nil
}

type smokeHarnessRun struct {
	done <-chan harness.Completion
}

func (r *smokeHarnessRun) Cancel()                                 {}
func (r *smokeHarnessRun) Steer(string, []harness.Attachment) bool { return false }
func (r *smokeHarnessRun) StopTask(string) bool                    { return false }
func (r *smokeHarnessRun) Done() <-chan harness.Completion         { return r.done }

func newSmokeRegistry() harness.Registry {
	ids := []string{"claude", "codex"}
	adapters := make([]harness.Adapter, 0, len(ids))
	for _, id := range ids {
		fake := agenttest.NewFakeFor(id)
		if fake == nil {
			continue
		}
		adapters = append(adapters, &smokeAdapter{Fake: fake})
	}
	return harnesstest.NewRegistry(adapters...)
}
