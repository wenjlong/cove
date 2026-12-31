package agent

import (
	"context"
	"errors"
	"testing"

	"cove/internal/harness"
)

func TestEventSinkCompletesOnceAndSuppressesPostEndEvents(t *testing.T) {
	var order []string
	sink := newEventSink(
		func(ev harness.Event) {
			if note, ok := ev.(harness.StatusNote); ok {
				order = append(order, "emit:"+note.Text)
			}
		},
		func(ev harness.Event) {
			if note, ok := ev.(harness.StatusNote); ok {
				order = append(order, "observe:"+note.Text)
			}
		},
	)

	sink.Emit(harness.StatusNote{Text: "before"})

	beforeCalls := 0
	if !sink.Complete(harness.Completion{}, func(emitLocked func(harness.Event)) {
		beforeCalls++
		emitLocked(harness.StatusNote{Text: "closing"})
	}) {
		t.Fatal("expected first Complete to succeed")
	}
	if !sink.Ended() {
		t.Fatal("expected sink to report ended after Complete")
	}

	sink.Emit(harness.StatusNote{Text: "after"})
	if sink.Complete(harness.Completion{Outcome: harness.OutcomeFailed, Err: "late"}, func(emitLocked func(harness.Event)) {
		beforeCalls++
		emitLocked(harness.StatusNote{Text: "late-closing"})
	}) {
		t.Fatal("expected second Complete to return false")
	}

	completion, ok := <-sink.Done()
	if !ok {
		t.Fatal("expected completion value on Done channel")
	}
	if completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("got outcome %q, want %q", completion.Outcome, harness.OutcomeCompleted)
	}
	if _, ok := <-sink.Done(); ok {
		t.Fatal("expected Done channel to be closed after single completion")
	}

	if beforeCalls != 1 {
		t.Fatalf("got %d before callbacks, want 1", beforeCalls)
	}
	wantOrder := []string{"observe:before", "emit:before", "observe:closing", "emit:closing"}
	if len(order) != len(wantOrder) {
		t.Fatalf("got order %v, want %v", order, wantOrder)
	}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Fatalf("order[%d] = %q, want %q (full: %v)", i, order[i], wantOrder[i], order)
		}
	}

	var nilSink *eventSink
	if !nilSink.Ended() {
		t.Fatal("expected nil eventSink to report ended")
	}
	nilCompletion, ok := <-nilSink.Done()
	if !ok || nilCompletion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("nil eventSink Done() = (%+v, %v), want completed", nilCompletion, ok)
	}
}

func TestInteractionHubResolveAndDetachAreIdempotent(t *testing.T) {
	caps := harness.Capabilities{
		Interactions: harness.InteractionCapabilities{Approvals: true, Questions: true},
	}
	hub := newInteractionHub("test-harness", caps)

	var events []string
	approvalRef := harness.InteractionRef{Harness: "test-harness", ID: "run-1:a1"}
	approvalReq := harness.InteractionRequest{
		Ref:  approvalRef,
		Kind: harness.InteractionApproval,
		Approval: &harness.ApprovalRequest{
			Headline: "Approve command",
			Options:  []harness.ApprovalDecision{harness.ApprovalAllowOnce, harness.ApprovalDeny},
		},
	}
	if err := hub.registerInTurn(
		"run-1",
		approvalReq,
		func(harness.InteractionResponse) bool {
			events = append(events, "deliver")
			return true
		},
		func(ref harness.InteractionRef) {
			events = append(events, "closed:"+ref.ID)
		},
		func() {
			events = append(events, "after")
		},
	); err != nil {
		t.Fatalf("registerInTurn approval: %v", err)
	}

	// Disallowed decision option is rejected without marking pending resolved.
	if _, err := hub.resolve(context.Background(), approvalRef, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowAlways},
	}); !errors.Is(err, harness.ErrInvalidInteraction) {
		t.Fatalf("disallowed option err = %v, want ErrInvalidInteraction", err)
	}

	status, err := hub.resolve(context.Background(), approvalRef, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
	})
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("first resolve = (%q, %v), want (%q, nil)", status, err, harness.ResolutionAccepted)
	}
	wantEvents := []string{"closed:run-1:a1", "deliver", "after"}
	if len(events) != len(wantEvents) {
		t.Fatalf("events = %v, want %v", events, wantEvents)
	}
	for i := range wantEvents {
		if events[i] != wantEvents[i] {
			t.Fatalf("events[%d] = %q, want %q", i, events[i], wantEvents[i])
		}
	}

	status, err = hub.resolve(context.Background(), approvalRef, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
	})
	if err != nil || status != harness.ResolutionAlreadyResolved {
		t.Fatalf("second resolve = (%q, %v), want (%q, nil)", status, err, harness.ResolutionAlreadyResolved)
	}
	if len(events) != len(wantEvents) {
		t.Fatalf("duplicate resolve triggered callbacks: %v", events)
	}

	status, err = hub.resolve(context.Background(), harness.InteractionRef{Harness: "test-harness", ID: "missing"}, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
	})
	if err != nil || status != harness.ResolutionNotFound {
		t.Fatalf("missing resolve = (%q, %v), want (%q, nil)", status, err, harness.ResolutionNotFound)
	}

	// Register one approval and one question on run-2, plus one out-of-band approval.
	qRef := harness.InteractionRef{Harness: "test-harness", ID: "run-2:q1"}
	aRef := harness.InteractionRef{Harness: "test-harness", ID: "run-2:a2"}
	oobRef := harness.InteractionRef{Harness: "test-harness", ID: "oob:a1"}
	if err := hub.registerInTurn("run-2", harness.InteractionRequest{
		Ref:      qRef,
		Kind:     harness.InteractionQuestion,
		Question: &harness.QuestionRequest{CanCancel: true},
	}, nil, nil, nil); err != nil {
		t.Fatalf("register question: %v", err)
	}
	if err := hub.registerInTurn("run-2", harness.InteractionRequest{
		Ref:      aRef,
		Kind:     harness.InteractionApproval,
		Approval: &harness.ApprovalRequest{Headline: "Approve 2"},
	}, nil, nil, nil); err != nil {
		t.Fatalf("register approval 2: %v", err)
	}
	if err := hub.publishOutOfBand(harness.InteractionRequest{
		Ref:      oobRef,
		Kind:     harness.InteractionApproval,
		Approval: &harness.ApprovalRequest{Headline: "OOB"},
	}, nil); err != nil {
		t.Fatalf("publishOutOfBand: %v", err)
	}

	detachedQuestions := hub.detachRunKind("run-2", harness.InteractionQuestion)
	if len(detachedQuestions) != 1 || detachedQuestions[0] != qRef {
		t.Fatalf("detachRunKind(question) = %v, want [%v]", detachedQuestions, qRef)
	}
	if again := hub.detachRunKind("run-2", harness.InteractionQuestion); len(again) != 0 {
		t.Fatalf("second detachRunKind(question) = %v, want empty", again)
	}

	detachedRest := hub.detachRun("run-2")
	if len(detachedRest) != 1 || detachedRest[0] != aRef {
		t.Fatalf("detachRun(run-2) = %v, want [%v]", detachedRest, aRef)
	}
	if again := hub.detachRun("run-2"); len(again) != 0 {
		t.Fatalf("second detachRun(run-2) = %v, want empty", again)
	}

	// Out-of-band interaction remains pending and resolvable.
	status, err = hub.resolve(context.Background(), oobRef, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalDeny},
	})
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("oob resolve = (%q, %v), want (%q, nil)", status, err, harness.ResolutionAccepted)
	}
}

func TestLegacyTurnOutcomeMapsUnknownNonEmptyToFailed(t *testing.T) {
	cases := []struct {
		in   TurnOutcome
		want harness.Outcome
	}{
		{in: "", want: ""},
		{in: TurnCancelled, want: harness.OutcomeCancelled},
		{in: TurnInterrupted, want: harness.OutcomeInterrupted},
		{in: TurnFailed, want: harness.OutcomeFailed},
		{in: TurnOutcome("unexpected-outcome"), want: harness.OutcomeFailed},
	}
	for _, tc := range cases {
		if got := legacyTurnOutcome(tc.in); got != tc.want {
			t.Errorf("legacyTurnOutcome(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatHandoffTurnsUsesMiddleDotSeparator(t *testing.T) {
	got := formatHandoffTurns(harness.HandoffContext{
		Turns: []harness.SessionTurn{
			{
				Tools: []harness.SessionToolCall{
					{Label: "Read", Target: "main.go"},
				},
			},
		},
	})
	want := "## Assistant\n[tool] Read \u00b7 main.go"
	if got != want {
		t.Fatalf("formatHandoffTurns() = %q, want %q", got, want)
	}
}
