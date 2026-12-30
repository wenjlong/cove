package remote

import (
	"cove/internal/agent/agenttest"
	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

// remoteScriptedRegistry returns a deterministic fixture registry whose turns
// emit a synthetic reply and report their neutral TurnRequest.
func remoteScriptedRegistry(requests chan<- harness.TurnRequest) harness.Registry {
	return agenttest.NewScriptedRegistry(harnesstest.TurnScript{
		Events:     []harness.Event{harness.TextDelta{Text: "Synthetic remote reply"}},
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	}, func(req harness.TurnRequest) {
		if requests != nil {
			requests <- req
		}
	})
}
