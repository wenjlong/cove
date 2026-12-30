package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"cove/internal/harness"
)

func newLegacyGeneralAdapter(t *testing.T, provider Provider, start func(context.Context, string, RunRequest, func(Event)) (*RunHandle, error)) *acpGeneralAdapter {
	t.Helper()
	rt := &adapterRuntime{resolveCLI: func(bin string) (string, error) { return "/synthetic/bin/" + bin, nil }}
	switch provider {
	case ProviderAntigravity:
		return newAntigravityHarnessAdapter(antigravityAdapterOptions{runtime: rt, start: start})
	case ProviderOpenCode:
		return newOpenCodeHarnessAdapter(opencodeAdapterOptions{runtime: rt, start: start})
	case ProviderHermes:
		return newHermesHarnessAdapter(hermesAdapterOptions{runtime: rt, start: start})
	case ProviderGrok:
		return newGrokHarnessAdapter(grokAdapterOptions{runtime: rt, start: start})
	}
	t.Fatalf("unsupported provider %q", provider)
	return nil
}

func TestAntigravityHarnessCatalogAndRunRequest(t *testing.T) {
	workspace := t.TempDir()
	var mu sync.Mutex
	var captured []RunRequest
	adapter := newLegacyGeneralAdapter(t, ProviderAntigravity, func(_ context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		onEvent(Event{Kind: EventSession, SessionID: "agy-session"})
		return NewRunHandle(func() {}, closedDone()), nil
	})
	catalog, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(catalog.PermissionModes) != 4 {
		t.Fatalf("permission modes = %+v", catalog.PermissionModes)
	}
	modes := map[harness.PermissionModeID]harness.PermissionModeOption{}
	for _, mode := range catalog.PermissionModes {
		modes[mode.ID] = mode
	}
	if !modes["auto"].Default || !modes["auto"].AutoApprovesTools || !modes["plan"].ReadOnly || !modes["bypass"].Danger || !modes["bypass"].AutoApprovesTools {
		t.Fatalf("mode traits = %+v", catalog.PermissionModes)
	}
	if modes["plan"].LabelKey != "perm.agy.plan" || modes["bypass"].Label != "Skip Permissions" {
		t.Fatalf("mode labels = %+v", catalog.PermissionModes)
	}
	if len(catalog.Models) == 0 || catalog.Models[0].ID != "default" {
		t.Fatalf("models = %+v", catalog.Models)
	}
	if len(catalog.Models) < 2 || catalog.Models[1].ID != "gemini-4-neon-high" || catalog.Models[1].DefaultEffort != "high" {
		t.Fatalf("models = %+v", catalog.Models)
	}
	if len(catalog.Goal.Controls) != 0 || catalog.Goal.Command != "" {
		t.Fatalf("goal support = %+v", catalog.Goal)
	}
	if !adapter.Capabilities().Inputs.ExtraDirs {
		t.Fatal("Antigravity should advertise extra dirs")
	}

	run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID:       "agy-thread",
		WorkspaceDir:   workspace,
		Prompt:         "/review focus on tests",
		Attachments:    []harness.Attachment{{Kind: harness.AttachmentImage, Path: "/synthetic/img.png"}, {Kind: harness.AttachmentFile, Path: "/synthetic/note.txt"}},
		AddDirs:        []string{"/synthetic/extra"},
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		Model:          "gemini-4-neon-high",
		Effort:         "low",
		PermissionMode: "bypass",
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}
	mu.Lock()
	req := captured[len(captured)-1]
	mu.Unlock()
	if req.Provider != ProviderAntigravity || req.WorktreePath != workspace || req.ThreadID != "agy-thread" {
		t.Fatalf("legacy request identity = %+v", req)
	}
	if req.Model != "gemini-4-neon-low" || req.Effort != "low" {
		t.Fatalf("legacy model/effort = %q/%q", req.Model, req.Effort)
	}
	if req.Mode != ModeAgyBypass {
		t.Fatalf("legacy mode = %q", req.Mode)
	}
	if req.Prompt != claudeReviewPrompt+"\n\nfocus on tests\n\n[Attached image: /synthetic/img.png]\n[Attached file: /synthetic/note.txt]" {
		t.Fatalf("legacy prompt = %q", req.Prompt)
	}
	args := buildAntigravityACPArgs(req)
	if !strings.Contains(strings.Join(args, " "), "--dangerously-skip-permissions --add-dir /synthetic/extra") {
		t.Fatalf("legacy args = %v", args)
	}

	// Invalid options and unsupported input kinds fail synchronously.
	for _, tc := range []struct {
		name string
		req  harness.TurnRequest
		want error
	}{
		{"mode", harness.TurnRequest{WorkspaceDir: workspace, Prompt: "x", Session: harness.SessionIntent{Mode: harness.SessionNew}, PermissionMode: "synthetic-invalid-mode"}, harness.ErrInvalidOption},
		{"model", harness.TurnRequest{WorkspaceDir: workspace, Prompt: "x", Session: harness.SessionIntent{Mode: harness.SessionNew}, Model: "synthetic-invalid-model"}, harness.ErrInvalidOption},
		{"effort", harness.TurnRequest{WorkspaceDir: workspace, Prompt: "x", Session: harness.SessionIntent{Mode: harness.SessionNew}, Effort: "max"}, harness.ErrInvalidOption},
		{"context_window", harness.TurnRequest{WorkspaceDir: workspace, Prompt: "x", Session: harness.SessionIntent{Mode: harness.SessionNew}, ContextWindow: "200k"}, harness.ErrUnsupported},
		{"attachment", harness.TurnRequest{WorkspaceDir: workspace, Prompt: "x", Session: harness.SessionIntent{Mode: harness.SessionNew}, Attachments: []harness.Attachment{{Kind: "directory", Path: "/x"}}}, harness.ErrInvalidOption},
	} {
		if _, err := adapter.BeginTurn(t.Context(), tc.req, func(harness.Event) {}); !errors.Is(err, tc.want) {
			t.Fatalf("%s error = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestGeneralACPAdaptersLegacyInteractionsAndGoals(t *testing.T) {
	workspace := t.TempDir()
	done := make(chan struct{})
	resolvedApproval := make(chan ApprovalDecision, 1)
	responder := newRecordingQuestionResponder()
	adapter := newLegacyGeneralAdapter(t, ProviderAntigravity, func(_ context.Context, _ string, _ RunRequest, onEvent func(Event)) (*RunHandle, error) {
		onEvent(Event{Kind: EventSession, SessionID: "interactive-session"})
		onEvent(Event{Kind: EventApproval, ApprovalID: "ap-1", ToolID: "tool-1", ApprovalHeadline: "Approve synthetic?", ApprovalRisk: "high", ApprovalOptions: []ApprovalDecision{ApprovalAllowOnce, ApprovalAllowAlways, ApprovalDeny}})
		onEvent(Event{Kind: EventQuestions, QuestionID: "q-1", Questions: []QuestionItem{{Prompt: "Pick one", Options: []QuestionOption{{Number: 1, Label: "One"}}}}, QuestionRequest: responder})
		handle := NewInteractiveRunHandle(func() {}, done, func(id string, decision ApprovalDecision) bool {
			if id != "ap-1" {
				return false
			}
			resolvedApproval <- decision
			return true
		})
		return handle.WithUserInputResolver(func(id string, answer string) bool { return false }), nil
	})
	var events []harness.Event
	run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID: "interactive-thread", WorkspaceDir: workspace, Prompt: "interact",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(ev harness.Event) { events = append(events, ev) })
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("events after start = %+v", events)
	}
	approvalReq, ok := events[1].(harness.InteractionRequested)
	if !ok || approvalReq.Request.Kind != harness.InteractionApproval || approvalReq.Request.Approval == nil {
		t.Fatalf("approval event = %+v", events[1])
	}
	questionReq, ok := events[2].(harness.InteractionRequested)
	if !ok || questionReq.Request.Kind != harness.InteractionQuestion || questionReq.Request.Question == nil {
		t.Fatalf("question event = %+v", events[2])
	}
	status, err := adapter.ResolveInteraction(t.Context(), approvalReq.Request.Ref, harness.InteractionResponse{Approval: &harness.ApprovalResponse{Decision: harness.ApprovalAllowAlways}})
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("resolve approval = %q, %v", status, err)
	}
	if got := <-resolvedApproval; got != ApprovalAllowAlways {
		t.Fatalf("legacy approval decision = %v", got)
	}
	status, err = adapter.ResolveInteraction(t.Context(), questionReq.Request.Ref, harness.InteractionResponse{Question: &harness.QuestionResponse{Answers: []harness.QuestionAnswer{{Selected: []int{0}}}}})
	if err != nil || status != harness.ResolutionAccepted {
		t.Fatalf("resolve question = %q, %v", status, err)
	}
	calls, answers := responder.snapshot()
	if calls != 1 || len(answers) != 1 || len(answers[0].Selected) != 1 || answers[0].Selected[0] != 0 {
		t.Fatalf("question responder = %d %+v", calls, answers)
	}
	close(done)
	if completion := <-run.Done(); completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", completion)
	}
}

func TestGeneralACPGoalRestoredOnResumeNotFork(t *testing.T) {
	workspace := t.TempDir()
	var mu sync.Mutex
	var captured []RunRequest
	adapter := newLegacyGeneralAdapter(t, ProviderAntigravity, func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		if req.Prompt == "start" {
			onEvent(Event{Kind: EventSession, SessionID: "goal-session"})
			onEvent(Event{Kind: EventGoal, SessionID: "goal-session", Goal: &Goal{Objective: "Ship it", Status: "active"}})
		}
		return NewRunHandle(func() {}, closedDone()), nil
	})
	first, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "start",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	<-first.Done()
	for _, mode := range []harness.SessionMode{harness.SessionResume, harness.SessionFork} {
		run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: "continue",
			Session: harness.SessionIntent{
				Mode:            mode,
				Ref:             harness.SessionRef{Harness: "antigravity", ID: "goal-session"},
				RequireExisting: true,
			},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		<-run.Done()
		mu.Lock()
		req := captured[len(captured)-1]
		mu.Unlock()
		if mode == harness.SessionResume {
			if req.SessionGoal == nil || req.SessionGoal.Objective != "Ship it" {
				t.Fatalf("resume goal = %+v", req.SessionGoal)
			}
			if !req.RequireResume || req.ForkSession {
				t.Fatalf("resume legacy session = %+v", req)
			}
		} else if req.SessionGoal != nil || !req.ForkSession || !req.RequireResume {
			t.Fatalf("fork legacy request = %+v", req)
		}
	}
}
