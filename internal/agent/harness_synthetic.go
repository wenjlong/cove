package agent

import (
	"context"
	"sync/atomic"

	"cove/internal/harness"
)

// SyntheticTurn is a fixture/testing seam. After an adapter validates and
// normalizes a TurnRequest, it delegates execution to the synthetic turn
// implementation instead of spawning a CLI process.
type SyntheticTurn interface {
	BeginSyntheticTurn(ctx context.Context, adapterID harness.ID, req harness.TurnRequest, host SyntheticTurnHost) (harness.Run, error)
}

// SyntheticTurnHost lets a synthetic backend emit events and participate in the
// adapter's interaction hub while still receiving the adapter's serialization,
// observation, and exactly-once completion guarantees.
type SyntheticTurnHost interface {
	Emit(event harness.Event)
	RegisterInteraction(request harness.InteractionRequest, deliver func(harness.InteractionResponse) bool, afterResolved func()) error
	NotifyClosed(ref harness.InteractionRef)
	Complete(completion harness.Completion)
	Done() <-chan harness.Completion
	Ended() bool
}

type syntheticRuntimeAttacher interface {
	AttachSyntheticRuntime(adapterID harness.ID, publish func(harness.InteractionRequest, func(harness.InteractionResponse) bool) error)
}

type syntheticReleaseRecorder interface {
	RecordSyntheticRelease(threadID string)
}

func attachSyntheticRuntime(synthetic SyntheticTurn, id harness.ID, hub *interactionHub) {
	if synthetic == nil || hub == nil {
		return
	}
	if attacher, ok := synthetic.(syntheticRuntimeAttacher); ok {
		attacher.AttachSyntheticRuntime(id, hub.publishOutOfBand)
	}
}

// Synthetic host implementation shared by adapters using the synthetic seam.
type syntheticTurnHost struct {
	sink     *eventSink
	hub      *interactionHub
	runToken string
}

func (h *syntheticTurnHost) Emit(event harness.Event) {
	if requested, ok := event.(harness.InteractionRequested); ok &&
		requested.Request.Ref.Harness == "" && h.hub != nil {
		requested.Request.Ref.Harness = h.hub.id
		event = requested
	}
	h.sink.Emit(event)
}

func (h *syntheticTurnHost) RegisterInteraction(request harness.InteractionRequest, deliver func(harness.InteractionResponse) bool, afterResolved func()) error {
	return h.hub.registerInTurn(h.runToken, request, deliver, h.NotifyClosed, afterResolved)
}

func (h *syntheticTurnHost) NotifyClosed(ref harness.InteractionRef) {
	h.sink.Emit(harness.InteractionClosed{Ref: ref})
}

func (h *syntheticTurnHost) Complete(completion harness.Completion) {
	completeRunSink(h.sink, h.hub, h.runToken, completion)
}

func (h *syntheticTurnHost) Done() <-chan harness.Completion { return h.sink.Done() }

func (h *syntheticTurnHost) Ended() bool { return h.sink.Ended() }

// capabilityRun gates synthetic Run controls with the adapter capability
// descriptor, matching the contract's advisory preflight behavior.
type capabilityRun struct {
	run  harness.Run
	caps harness.Capabilities
}

func gateSyntheticRun(run harness.Run, caps harness.Capabilities) harness.Run {
	if run == nil {
		return nil
	}
	return &capabilityRun{run: run, caps: caps}
}

func (r *capabilityRun) Cancel()                         { r.run.Cancel() }
func (r *capabilityRun) Done() <-chan harness.Completion { return r.run.Done() }
func (r *capabilityRun) Steer(prompt string, attachments []harness.Attachment) bool {
	if !r.caps.Controls.Steer {
		return false
	}
	return r.run.Steer(prompt, attachments)
}
func (r *capabilityRun) StopTask(taskID string) bool {
	if !r.caps.Controls.StopTask || taskID == "" {
		return false
	}
	return r.run.StopTask(taskID)
}

// legacyRunSeq assigns unique run tokens across synthetic adapter runs and legacy bridge runs.
var legacyRunSeq atomic.Uint64
