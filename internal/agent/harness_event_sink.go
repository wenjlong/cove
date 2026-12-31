package agent

import (
	"sync"

	"cove/internal/harness"
)

// eventSink serializes adapter -> Engine event delivery and owns the Run's
// exactly-once Completion channel.
type eventSink struct {
	mu        sync.Mutex
	ended     bool
	emit      func(harness.Event)
	observe   func(harness.Event)
	done      chan harness.Completion
	closeOnce sync.Once
}

func newEventSink(emit func(harness.Event), observe func(harness.Event)) *eventSink {
	if emit == nil {
		emit = func(harness.Event) {}
	}
	return &eventSink{
		emit:    emit,
		observe: observe,
		done:    make(chan harness.Completion, 1),
	}
}

func (s *eventSink) Emit(event harness.Event) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.emitLocked(event)
}

func (s *eventSink) emitLocked(event harness.Event) {
	if s.observe != nil {
		s.observe(event)
	}
	s.emit(event)
}

// Complete emits any final interaction-closed events (via before, while the
// sink is still open) and then delivers the Completion and closes Done once.
func (s *eventSink) Complete(completion harness.Completion, before func(emitLocked func(harness.Event))) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return false
	}
	if before != nil {
		before(s.emitLocked)
	}
	s.ended = true
	if completion.Outcome == "" {
		completion.Outcome = harness.OutcomeCompleted
	}
	s.done <- completion
	s.closeOnce.Do(func() { close(s.done) })
	return true
}

func (s *eventSink) Ended() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

func (s *eventSink) EmitInteractionClosed(ref harness.InteractionRef) {
	s.Emit(harness.InteractionClosed{Ref: ref})
}

func (s *eventSink) Done() <-chan harness.Completion {
	if s == nil {
		ch := make(chan harness.Completion, 1)
		ch <- harness.Completion{Outcome: harness.OutcomeCompleted}
		close(ch)
		return ch
	}
	return s.done
}

func completeRunSink(sink *eventSink, hub *interactionHub, runToken string, completion harness.Completion) {
	if sink == nil {
		return
	}
	sink.Complete(completion, func(emitLocked func(harness.Event)) {
		if hub == nil || runToken == "" {
			return
		}
		for _, ref := range hub.detachRun(runToken) {
			emitLocked(harness.InteractionClosed{Ref: ref})
		}
	})
}
