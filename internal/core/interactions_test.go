package core

import (
	"errors"
	"testing"
	"time"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
	"cove/internal/harnessfixture"
)

func waitInteractionStatus(t *testing.T, fake *harnesstest.Fake, ref harness.InteractionRef, kind harness.InteractionKind, want harness.ResolutionStatus) {
	t.Helper()
	waitUntilCore(t, func() bool {
		response := harness.InteractionResponse{}
		if kind == harness.InteractionApproval {
			response.Approval = &harness.ApprovalResponse{Decision: harness.ApprovalDeny}
		} else {
			response.Question = &harness.QuestionResponse{Cancel: true}
		}
		status, err := fake.ResolveInteraction(t.Context(), ref, response)
		return err == nil && status == want
	})
}

func TestEngineOutOfBandCanonicalApprovalsAndQuestions(t *testing.T) {
	eng, h := newFakeEngine(t, "claude", nil)
	fake := h.fake
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}

	// Out-of-band approval matching a Cove thread becomes canonical and resolves
	// through the adapter's opaque InteractionRef.
	approvalRef := harness.InteractionRef{Harness: "claude", ID: "oob-approval-1"}
	fake.PublishInteraction(harness.InteractionRequest{
		Ref:      approvalRef,
		Kind:     harness.InteractionApproval,
		ThreadID: th.ID,
		Approval: &harness.ApprovalRequest{
			ToolID: "tool-1", Headline: "Run echo hi",
			Params: []harness.ApprovalParam{{Key: "tool", Value: "Bash"}, {Key: "command", Value: "echo hi"}},
		},
	})
	waitUntilCore(t, func() bool {
		snap := eng.Snapshot()
		return len(snap.Approvals) == 1 && snap.Approvals[0].ID == "oob-approval-1"
	})
	resolved, err := eng.ResolveApproval("oob-approval-1", "approved")
	if err != nil || resolved.ID != "oob-approval-1" || resolved.Decision != "approved" {
		t.Fatalf("ResolveApproval = %+v, %v", resolved, err)
	}
	waitInteractionStatus(t, fake, approvalRef, harness.InteractionApproval, harness.ResolutionAlreadyResolved)
	if _, err := eng.ResolveApproval("oob-approval-1", "approved"); !errors.Is(err, ErrApprovalResolved) {
		t.Fatalf("duplicate approval error = %v, want ErrApprovalResolved", err)
	}
	if _, err := eng.ResolveApproval("missing-approval", "approved"); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("unknown approval error = %v, want ErrApprovalNotFound", err)
	}

	// Adapter already-resolved status maps to canonical success.
	alreadyRef := harness.InteractionRef{Harness: "claude", ID: "oob-approval-already"}
	fake.PublishInteraction(harness.InteractionRequest{
		Ref:      alreadyRef,
		Kind:     harness.InteractionApproval,
		ThreadID: th.ID,
		Approval: &harness.ApprovalRequest{Headline: "Run echo already"},
	})
	waitUntilCore(t, func() bool {
		snap := eng.Snapshot()
		return len(snap.Approvals) == 1 && snap.Approvals[0].ID == "oob-approval-already"
	})
	if status, err := fake.ResolveInteraction(t.Context(), alreadyRef, harness.InteractionResponse{
		Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce},
	}); err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("external adapter resolve = %q, %v", status, err)
	}
	if _, err := eng.ResolveApproval("oob-approval-already", "approved"); err != nil {
		t.Fatalf("ResolveApproval for already-resolved adapter interaction: %v", err)
	}

	// Adapter not-found maps to the canonical not-found error.
	adapter, err := eng.resolveHarness("claude")
	if err != nil {
		t.Fatal(err)
	}
	missingRef := harness.InteractionRef{Harness: "claude", ID: "oob-approval-missing"}
	eng.mu.Lock()
	eng.approvals = append(eng.approvals, &Approval{
		ID: "oob-approval-missing", ThreadID: th.ID, Command: "echo missing",
		interactionRef: &missingRef, interactionAdapter: adapter,
	})
	eng.mu.Unlock()
	if _, err := eng.ResolveApproval("oob-approval-missing", "approved"); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("adapter not-found approval error = %v, want ErrApprovalNotFound", err)
	}
	if len(eng.Snapshot().Approvals) != 0 {
		t.Fatalf("not-found approval remained pending: %+v", eng.Snapshot().Approvals)
	}

	// Out-of-band question matching a Cove thread attaches to canonical state,
	// records history, and resolves through the adapter.
	questionRef := harness.InteractionRef{Harness: "claude", ID: "oob-question-1"}
	fake.PublishInteraction(harness.InteractionRequest{
		Ref:      questionRef,
		Kind:     harness.InteractionQuestion,
		ThreadID: th.ID,
		Question: &harness.QuestionRequest{
			CanCancel: true,
			Items: []harness.QuestionItem{{
				Prompt: "Pick color", Required: true,
				Options: []harness.QuestionOption{{Number: 1, Label: "Blue"}},
			}},
		},
	})
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		if err != nil || cur.Status != "waiting" || len(cur.Messages) == 0 {
			return false
		}
		last := cur.Messages[len(cur.Messages)-1]
		return len(last.Questions) == 1 && last.Questions[0].RunnerID == "oob-question-1"
	})
	cur, _ := eng.ThreadByID(th.ID)
	q := cur.Messages[len(cur.Messages)-1].Questions[0]
	answer := AnswerQuestionInput{Answers: []harness.QuestionAnswer{{Selected: []int{0}}}}
	msg, err := eng.ResolveQuestion(t.Context(), th.ID, q.ID, answer)
	if err != nil {
		t.Fatalf("ResolveQuestion: %v", err)
	}
	if len(msg.QuestionHistory) != 1 || !msg.QuestionHistory[0].Submitted {
		t.Fatalf("question history = %+v", msg.QuestionHistory)
	}
	waitInteractionStatus(t, fake, questionRef, harness.InteractionQuestion, harness.ResolutionAlreadyResolved)
	if _, err := eng.ResolveQuestion(t.Context(), th.ID, q.ID, answer); !errors.Is(err, ErrQuestionClosed) {
		t.Fatalf("duplicate question error = %v, want ErrQuestionClosed", err)
	}
	cur, _ = eng.ThreadByID(th.ID)
	if cur.Status != "ready" {
		t.Fatalf("thread status after OOB question = %q, want ready", cur.Status)
	}

	// Adapter already-resolved question maps to canonical success.
	alreadyQRef := harness.InteractionRef{Harness: "claude", ID: "oob-question-already"}
	fake.PublishInteraction(harness.InteractionRequest{
		Ref:      alreadyQRef,
		Kind:     harness.InteractionQuestion,
		ThreadID: th.ID,
		Question: &harness.QuestionRequest{
			CanCancel: true,
			Items: []harness.QuestionItem{{
				Prompt: "Pick shape", Required: true,
				Options: []harness.QuestionOption{{Number: 1, Label: "Circle"}},
			}},
		},
	})
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		if err != nil || len(cur.Messages) == 0 {
			return false
		}
		last := cur.Messages[len(cur.Messages)-1]
		return len(last.Questions) == 1 && last.Questions[0].RunnerID == "oob-question-already"
	})
	if status, err := fake.ResolveInteraction(t.Context(), alreadyQRef, harness.InteractionResponse{
		Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{0}}}},
	}); err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("external question resolve = %q, %v", status, err)
	}
	cur, _ = eng.ThreadByID(th.ID)
	alreadyQ := cur.Messages[len(cur.Messages)-1].Questions[0]
	if _, err := eng.ResolveQuestion(t.Context(), th.ID, alreadyQ.ID, answer); err != nil {
		t.Fatalf("ResolveQuestion for already-resolved adapter question: %v", err)
	}

	// Adapter not-found question maps to ErrQuestionClosed.
	fakeRef := harness.InteractionRef{Harness: "claude", ID: "oob-question-missing"}
	if !eng.applyOutOfBandQuestion(th.ID, &harness.QuestionRequest{
		CanCancel: true,
		Items:     []harness.QuestionItem{{Prompt: "Missing?", Required: true}},
	}, &fakeRef, adapter) {
		t.Fatal("failed to attach out-of-band question")
	}
	cur, _ = eng.ThreadByID(th.ID)
	missingQ := cur.Messages[len(cur.Messages)-1].Questions[0]
	if _, err := eng.ResolveQuestion(t.Context(), th.ID, missingQ.ID, AnswerQuestionInput{
		Answers: []harness.QuestionAnswer{{Other: "yes"}},
	}); !errors.Is(err, ErrQuestionClosed) {
		t.Fatalf("adapter not-found question error = %v, want ErrQuestionClosed", err)
	}
}

func TestEngineInTurnInteractionsAndAsyncQuestion(t *testing.T) {
	t.Run("interactive_approval_and_question", func(t *testing.T) {
		eng, h := newFakeEngine(t, "claude", nil)
		fake := h.fake
		th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		approvalRef := harness.InteractionRef{Harness: "claude", ID: "in-turn-approval"}
		questionRef := harness.InteractionRef{Harness: "claude", ID: "in-turn-question"}
		script := harnessTurnScript(
			harness.InteractionRequested{Request: harness.InteractionRequest{
				Ref: approvalRef, Kind: harness.InteractionApproval, ThreadID: th.ID,
				Approval: &harness.ApprovalRequest{Headline: "Run ls", Params: []harness.ApprovalParam{{Key: "command", Value: "ls"}}},
			}},
			harness.InteractionRequested{Request: harness.InteractionRequest{
				Ref: questionRef, Kind: harness.InteractionQuestion, ThreadID: th.ID,
				Question: &harness.QuestionRequest{
					CanCancel: true,
					Items: []harness.QuestionItem{{
						Prompt: "Pick", Required: true,
						Options: []harness.QuestionOption{{Number: 1, Label: "A"}},
					}},
				},
			}},
		)
		script.Hold = true
		fake.QueueTurn(script)
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "run"}); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			if len(eng.Snapshot().Approvals) != 1 {
				return false
			}
			cur, err := eng.ThreadByID(th.ID)
			if err != nil || len(cur.Messages) == 0 {
				return false
			}
			return len(cur.Messages[len(cur.Messages)-1].Questions) == 1
		})
		cur, _ := eng.ThreadByID(th.ID)
		q := cur.Messages[len(cur.Messages)-1].Questions[0]
		if _, err := eng.ResolveQuestion(t.Context(), th.ID, q.ID, AnswerQuestionInput{
			Answers: []harness.QuestionAnswer{{Selected: []int{0}}},
		}); err != nil {
			t.Fatalf("ResolveQuestion: %v", err)
		}
		if _, err := eng.ResolveApproval("in-turn-approval", "always_allowed"); err != nil {
			t.Fatalf("ResolveApproval: %v", err)
		}
		waitInteractionStatus(t, fake, approvalRef, harness.InteractionApproval, harness.ResolutionAlreadyResolved)
		waitInteractionStatus(t, fake, questionRef, harness.InteractionQuestion, harness.ResolutionAlreadyResolved)
		if err := eng.CancelThread(th.ID); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			return err == nil && cur.Status == "ready"
		})
	})

	t.Run("async_question", func(t *testing.T) {
		eng, h := newFakeEngine(t, "claude", nil)
		fake := h.fake
		th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		asyncRef := harness.InteractionRef{Harness: "claude", ID: "async-1"}
		script := harnessTurnScript(harness.InteractionRequested{Request: harness.InteractionRequest{
			Ref: asyncRef, Kind: harness.InteractionQuestion, ThreadID: th.ID,
			Question: &harness.QuestionRequest{
				Async: true, CanCancel: true,
				Items: []harness.QuestionItem{{Prompt: "Mock color?", Options: []harness.QuestionOption{{Label: "Blue"}}}},
			},
		}})
		script.Hold = true
		fake.QueueTurn(script)
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "ask"}); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			if err != nil || cur.Status != "running" || len(cur.Messages) == 0 {
				return false
			}
			last := cur.Messages[len(cur.Messages)-1]
			return len(last.Questions) == 1 && last.Questions[0].Async
		})
		cur, _ := eng.ThreadByID(th.ID)
		q := cur.Messages[len(cur.Messages)-1].Questions[0]
		if err := eng.AnswerQuestion(t.Context(), th.ID, q.ID, AnswerQuestionInput{
			Answers: []harness.QuestionAnswer{{Selected: []int{0}}},
		}); err != nil {
			t.Fatalf("AnswerQuestion: %v", err)
		}
		waitInteractionStatus(t, fake, asyncRef, harness.InteractionQuestion, harness.ResolutionAlreadyResolved)
		cur, _ = eng.ThreadByID(th.ID)
		if len(cur.QueuedMessages) != 1 {
			t.Fatalf("async answer queued = %+v, want one prompt", cur.QueuedMessages)
		}
		if err := eng.CancelThread(th.ID); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEngineInteractionCleanupOnCancelErrorCloseAndClosedEvent(t *testing.T) {
	scriptWithInteractions := func(threadID string, hold bool, completion harness.Completion) harnesstest.TurnScript {
		approvalRef := harness.InteractionRef{Harness: "claude", ID: "cleanup-approval"}
		questionRef := harness.InteractionRef{Harness: "claude", ID: "cleanup-question"}
		script := harnesstest.TurnScript{
			Events: []harness.Event{
				harness.InteractionRequested{Request: harness.InteractionRequest{
					Ref: approvalRef, Kind: harness.InteractionApproval, ThreadID: threadID,
					Approval: &harness.ApprovalRequest{Headline: "Run cleanup"},
				}},
				harness.InteractionRequested{Request: harness.InteractionRequest{
					Ref: questionRef, Kind: harness.InteractionQuestion, ThreadID: threadID,
					Question: &harness.QuestionRequest{
						CanCancel: true,
						Items:     []harness.QuestionItem{{Prompt: "Cleanup?", Required: true}},
					},
				}},
			},
			Completion: completion,
			Hold:       hold,
		}
		return script
	}

	assertClean := func(t *testing.T, eng *Engine, thID string, fake *harnesstest.Fake) {
		t.Helper()
		if approvals := eng.Snapshot().Approvals; len(approvals) != 0 {
			t.Fatalf("pending approvals remained: %+v", approvals)
		}
		cur, err := eng.ThreadByID(thID)
		if err != nil {
			t.Fatal(err)
		}
		last := cur.Messages[len(cur.Messages)-1]
		if len(last.Questions) != 0 {
			t.Fatalf("pending questions remained: %+v", last.Questions)
		}
		if len(last.QuestionHistory) == 0 || !last.QuestionHistory[len(last.QuestionHistory)-1].Skipped {
			t.Fatalf("question close history = %+v, want skipped entry", last.QuestionHistory)
		}
		for _, ref := range []harness.InteractionRef{
			{Harness: "claude", ID: "cleanup-approval"},
			{Harness: "claude", ID: "cleanup-question"},
		} {
			kind := harness.InteractionApproval
			if ref.ID == "cleanup-question" {
				kind = harness.InteractionQuestion
			}
			waitInteractionStatus(t, fake, ref, kind, harness.ResolutionAlreadyResolved)
		}
	}

	t.Run("failure_completion", func(t *testing.T) {
		eng, h := newFakeEngine(t, "claude", nil)
		th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		h.fake.QueueTurn(scriptWithInteractions(th.ID, false, harness.Completion{Outcome: harness.OutcomeFailed, Err: "synthetic failure"}))
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "fail"}); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			return err == nil && cur.Status == "ready" && len(eng.Snapshot().Approvals) == 0
		})
		eng.bgWG.Wait()
		assertClean(t, eng, th.ID, h.fake)
	})

	t.Run("cancel_thread", func(t *testing.T) {
		eng, h := newFakeEngine(t, "claude", nil)
		th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		h.fake.QueueTurn(scriptWithInteractions(th.ID, true, harness.Completion{}))
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "cancel"}); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			if err != nil || len(eng.Snapshot().Approvals) != 1 || len(cur.Messages) == 0 {
				return false
			}
			return len(cur.Messages[len(cur.Messages)-1].Questions) == 1
		})
		if err := eng.CancelThread(th.ID); err != nil {
			t.Fatal(err)
		}
		assertClean(t, eng, th.ID, h.fake)
	})

	t.Run("engine_close", func(t *testing.T) {
		fake, registry := harnessfixture.NewRegistryWithFake("claude")
		eng, err := NewEngine(Options{Harnesses: registry, DisableStartupRefresh: true})
		if err != nil {
			t.Fatal(err)
		}
		th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		fake.QueueTurn(scriptWithInteractions(th.ID, true, harness.Completion{}))
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "close"}); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			if err != nil || len(eng.Snapshot().Approvals) != 1 || len(cur.Messages) == 0 {
				return false
			}
			return len(cur.Messages[len(cur.Messages)-1].Questions) == 1
		})
		if err := eng.Close(); err != nil {
			t.Fatal(err)
		}
		for _, ref := range []harness.InteractionRef{
			{Harness: "claude", ID: "cleanup-approval"},
			{Harness: "claude", ID: "cleanup-question"},
		} {
			kind := harness.InteractionApproval
			if ref.ID == "cleanup-question" {
				kind = harness.InteractionQuestion
			}
			waitInteractionStatus(t, fake, ref, kind, harness.ResolutionAlreadyResolved)
		}
	})

	t.Run("interaction_closed_event", func(t *testing.T) {
		eng, h := newFakeEngine(t, "claude", nil)
		th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		approvalRef := harness.InteractionRef{Harness: "claude", ID: "closed-approval"}
		questionRef := harness.InteractionRef{Harness: "claude", ID: "closed-question"}
		h.fake.QueueTurn(harnessTurnScript(
			harness.InteractionRequested{Request: harness.InteractionRequest{
				Ref: approvalRef, Kind: harness.InteractionApproval, ThreadID: th.ID,
				Approval: &harness.ApprovalRequest{Headline: "Run closed"},
			}},
			harness.InteractionClosed{Ref: approvalRef},
			harness.InteractionRequested{Request: harness.InteractionRequest{
				Ref: questionRef, Kind: harness.InteractionQuestion, ThreadID: th.ID,
				Question: &harness.QuestionRequest{
					CanCancel: true,
					Items:     []harness.QuestionItem{{Prompt: "Closed?", Required: true}},
				},
			}},
			harness.InteractionClosed{Ref: questionRef},
		))
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "close via event"}); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			if err != nil || cur.Status != "ready" || len(eng.Snapshot().Approvals) != 0 || len(cur.Messages) == 0 {
				return false
			}
			last := cur.Messages[len(cur.Messages)-1]
			return len(last.Questions) == 0 && len(last.QuestionHistory) == 1 && last.QuestionHistory[0].Skipped
		})
	})
}

func TestEngineMarkExternalSessionStopped(t *testing.T) {
	eng, _ := newFakeEngine(t, "claude", nil)
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	eng.mu.Lock()
	cur := eng.findThreadLocked(th.ID)
	cur.Status = "waiting"
	eng.mu.Unlock()
	eng.MarkExternalSessionStopped(th.ID, "external stop")
	got, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" || !got.Unread || got.Snippet != "external stop" {
		t.Fatalf("external stop state = %+v", got)
	}
}

func TestEngineOutOfBandHostHandlerPolicy(t *testing.T) {
	fake, registry := harnessfixture.NewRegistryWithFake("claude")
	type call struct {
		req     harness.InteractionRequest
		resolve OutOfBandInteractionResolver
	}
	calls := make(chan call, 4)
	eng, err := NewEngine(Options{
		Harnesses:             registry,
		DisableStartupRefresh: true,
		OutOfBandInteractions: func(req harness.InteractionRequest, resolve OutOfBandInteractionResolver) bool {
			if req.ThreadID == "bot::auto" {
				// Host-owned unattended policy auto-allows safely and denies others.
				decision := harness.ApprovalDeny
				if req.Approval != nil && req.Approval.Headline == "Run safe" {
					decision = harness.ApprovalAllowOnce
				}
				_, _ = resolve(harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: decision}})
				return true
			}
			if req.ThreadID == "bot::interactive" {
				calls <- call{req: req, resolve: resolve}
				return true
			}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	fake.PublishInteraction(harness.InteractionRequest{
		Ref:      harness.InteractionRef{Harness: "claude", ID: "bot-safe"},
		Kind:     harness.InteractionApproval,
		ThreadID: "bot::auto",
		Approval: &harness.ApprovalRequest{Headline: "Run safe"},
	})
	fake.PublishInteraction(harness.InteractionRequest{
		Ref:      harness.InteractionRef{Harness: "claude", ID: "bot-unsafe"},
		Kind:     harness.InteractionApproval,
		ThreadID: "bot::auto",
		Approval: &harness.ApprovalRequest{Headline: "Run rm -rf"},
	})
	waitInteractionStatus(t, fake, harness.InteractionRef{Harness: "claude", ID: "bot-safe"}, harness.InteractionApproval, harness.ResolutionAlreadyResolved)
	waitInteractionStatus(t, fake, harness.InteractionRef{Harness: "claude", ID: "bot-unsafe"}, harness.InteractionApproval, harness.ResolutionAlreadyResolved)

	fake.PublishInteraction(harness.InteractionRequest{
		Ref:      harness.InteractionRef{Harness: "claude", ID: "bot-interactive"},
		Kind:     harness.InteractionApproval,
		ThreadID: "bot::interactive",
		Approval: &harness.ApprovalRequest{Headline: "Run interactive"},
	})
	var got call
	select {
	case got = <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for interactive host handler call")
	}
	if len(eng.Snapshot().Approvals) != 0 {
		t.Fatalf("host-handled requests created canonical approvals: %+v", eng.Snapshot().Approvals)
	}
	status, err := got.resolve(harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}})
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("host resolver = %q, %v", status, err)
	}

	// A handler that returns false lets Engine reject the adapter request.
	fake.PublishInteraction(harness.InteractionRequest{
		Ref:      harness.InteractionRef{Harness: "claude", ID: "bot-unhandled"},
		Kind:     harness.InteractionApproval,
		ThreadID: "other::session",
		Approval: &harness.ApprovalRequest{Headline: "Run unhandled"},
	})
	waitInteractionStatus(t, fake, harness.InteractionRef{Harness: "claude", ID: "bot-unhandled"}, harness.InteractionApproval, harness.ResolutionAlreadyResolved)
}
