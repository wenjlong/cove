package coveui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

type contractQuestionResponder struct {
	pending bool
	replies [][]agent.QuestionAnswer
}

func (r *contractQuestionResponder) Pending() bool { return r.pending }
func (r *contractQuestionResponder) Reply(answers []agent.QuestionAnswer) bool {
	if !r.pending {
		return false
	}
	r.pending = false
	r.replies = append(r.replies, answers)
	return true
}

func seedContractThread(t *testing.T, ws workspaceContract, th core.Thread) {
	t.Helper()
	if _, err := ws.RegisterThread(context.Background(), th); err != nil {
		t.Fatalf("RegisterThread(%s): %v", th.ID, err)
	}
}

func TestWorkspaceAdapterContractMessageEditRetryDelete(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()

		seedContractThread(t, ws, core.Thread{
			ID: "th-edit", RepoID: "repo-msg", RepoName: "Messages", Title: "Generated edit title",
			Provider: "claude", Branch: "feat/edit", Status: "ready",
			SessionID: "session-old", ForkPending: true, ContextWindowID: "ctx-old",
			ContextUsed: 10, ContextWindow: 100,
			Goal:              &config.SavedGoal{Objective: "old goal", Status: "active"},
			AvailableCommands: []agent.SlashCommand{{Name: "review"}},
			Messages: []core.Message{
				{ID: "edit-u1", Role: "user", Text: "first prompt"},
				{ID: "edit-a1", Role: "assistant", Text: "first answer"},
				{ID: "edit-u2", Role: "user", Text: "second prompt"},
				{ID: "edit-a2", Role: "assistant", Text: "second answer"},
			},
		})
		seedContractThread(t, ws, core.Thread{
			ID: "th-edit-busy", RepoID: "repo-msg", RepoName: "Messages", Provider: "claude", Title: "Busy",
			Status: "running",
			Messages: []core.Message{
				{ID: "busy-u1", Role: "user", Text: "running prompt"},
			},
		})
		seedContractThread(t, ws, core.Thread{
			ID: "th-retry", RepoID: "repo-msg", RepoName: "Messages", Provider: "claude", Title: "Retry",
			Status: "ready",
			Messages: []core.Message{
				{ID: "retry-u1", Role: "user", Text: "retry prompt", AttachmentFiles: []string{filepath.Join(t.TempDir(), "fixture.txt")}},
				{ID: "retry-a1", Role: "assistant", Text: "failed answer", Outcome: "failed"},
			},
		})
		seedContractThread(t, ws, core.Thread{
			ID: "th-delete", RepoID: "repo-msg", RepoName: "Messages", Provider: "claude", Title: "Delete",
			Status: "ready",
			Messages: []core.Message{
				{ID: "del-1", Role: "user", Text: "keep me"},
				{ID: "del-2", Role: "assistant", Text: "remove me"},
				{ID: "del-3", Role: "user", Text: "keep this too"},
			},
		})

		// Validation failures leave committed state, indexes, and revisions untouched.
		beforeBusy, err := ws.ThreadByID("th-edit-busy")
		if err != nil {
			t.Fatalf("ThreadByID busy: %v", err)
		}
		busyRev := ws.ThreadRevision("th-edit-busy")
		if _, err := ws.EditMessage(ctx, "th-edit-busy", "busy-u1", core.EditMessageInput{Text: "revised"}); !errors.Is(err, core.ErrThreadBusy) {
			t.Fatalf("EditMessage busy error = %v", err)
		}
		afterBusy, err := ws.ThreadByID("th-edit-busy")
		if err != nil {
			t.Fatalf("ThreadByID busy after failure: %v", err)
		}
		if ws.ThreadRevision("th-edit-busy") != busyRev {
			t.Fatal("failed EditMessage changed thread revision")
		}
		requireThreadCanonicalUnchanged(t, "busy thread after failed edit", beforeBusy, afterBusy)

		editBefore, err := ws.ThreadByID("th-edit")
		if err != nil {
			t.Fatalf("ThreadByID edit: %v", err)
		}
		editIndexRev := ws.IndexRevision()
		editThreadRev := ws.ThreadRevision("th-edit")
		if _, err := ws.EditMessage(ctx, "missing", "missing", core.EditMessageInput{Text: "x"}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("edit missing thread error = %v", err)
		}
		if _, err := ws.EditMessage(ctx, "th-edit", "missing", core.EditMessageInput{Text: "x"}); !errors.Is(err, core.ErrMessageNotFound) {
			t.Fatalf("edit missing message error = %v", err)
		}
		if _, err := ws.EditMessage(ctx, "th-edit", "edit-a2", core.EditMessageInput{Text: "x"}); err == nil {
			t.Fatal("EditMessage accepted an assistant message")
		}
		if _, err := ws.EditMessage(ctx, "th-edit", "edit-u1", core.EditMessageInput{Text: "x"}); err == nil {
			t.Fatal("EditMessage accepted an older user message")
		}
		if _, err := ws.EditMessage(ctx, "th-edit", "edit-u2", core.EditMessageInput{Text: "   "}); err == nil {
			t.Fatal("EditMessage accepted empty text")
		}
		if _, err := ws.RetryMessage(ctx, "th-edit", "edit-a2", core.RetryMessageInput{}); err == nil {
			t.Fatal("RetryMessage accepted an assistant message")
		}
		if _, err := ws.RetryMessage(ctx, "th-edit", "edit-u1", core.RetryMessageInput{}); err == nil {
			t.Fatal("RetryMessage accepted an older user message")
		}
		if _, err := ws.DeleteMessage(ctx, "th-edit", "missing"); !errors.Is(err, core.ErrMessageNotFound) {
			t.Fatalf("delete missing message error = %v", err)
		}
		if _, err := ws.DeleteMessage(ctx, "missing", "missing"); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("delete missing thread error = %v", err)
		}
		editAfterErrors, err := ws.ThreadByID("th-edit")
		if err != nil {
			t.Fatalf("ThreadByID edit after errors: %v", err)
		}
		if ws.ThreadRevision("th-edit") != editThreadRev || ws.IndexRevision() != editIndexRev {
			t.Fatal("failed message mutations changed revisions")
		}
		requireThreadCanonicalUnchanged(t, "thread after failed message mutations", editBefore, editAfterErrors)

		// EditMessage replaces the edited turn atomically, resets session state,
		// starts the revised turn, persists, and publishes committed state.
		var observedEdit bool
		var editObservationErr error
		f.setObserver(func(ev core.Event) {
			if ev.Kind != "message.added" && ev.Kind != "thread.updated" && ev.Kind != "thread.status" {
				return
			}
			if engineEventThreadID(ev.Payload) != "th-edit" || observedEdit {
				return
			}
			observedEdit = true
			committed, readErr := ws.ThreadByID("th-edit")
			if readErr != nil {
				editObservationErr = readErr
				return
			}
			if len(committed.Messages) != 4 || committed.Messages[2].Text != "revised prompt" ||
				committed.SessionID != "" || committed.Status != "running" || committed.Goal != nil {
				editObservationErr = errors.New("observer saw uncommitted edit state")
			}
		})
		edited, err := ws.EditMessage(ctx, "th-edit", "edit-u2", core.EditMessageInput{
			Text:    "  revised prompt  ",
			Handoff: &core.Handoff{Context: "[Cove] prior history\n"},
		})
		f.setObserver(nil)
		if err != nil {
			t.Fatalf("EditMessage: %v", err)
		}
		if editObservationErr != nil {
			t.Fatal(editObservationErr)
		}
		if edited.ID != "th-edit" || edited.Status != "running" || edited.SessionID != "" ||
			edited.ForkPending || edited.ContextWindowID != "" || edited.ContextUsed != 0 ||
			edited.ContextWindow != 0 || edited.Goal != nil || len(edited.AvailableCommands) != 0 {
			t.Fatalf("edited canonical thread = %+v", edited)
		}
		if len(edited.Messages) != 4 || edited.Messages[0].ID != "edit-u1" || edited.Messages[1].ID != "edit-a1" ||
			edited.Messages[2].Role != "user" || edited.Messages[2].Text != "revised prompt" ||
			edited.Messages[3].Role != "assistant" || !edited.Messages[3].IsStreaming {
			t.Fatalf("edited transcript = %+v", edited.Messages)
		}
		if _, err := ws.ThreadMessageByID("th-edit", "edit-u2"); !core.IsMessageNotFound(err) {
			t.Fatalf("edited-away message still readable: %v", err)
		}
		if _, err := ws.ThreadMessageByID("th-edit", "edit-a2"); !core.IsMessageNotFound(err) {
			t.Fatalf("edited-away reply still readable: %v", err)
		}
		if ws.ThreadRevision("th-edit") <= editThreadRev || ws.IndexRevision() != editIndexRev {
			t.Fatal("EditMessage revisions wrong")
		}
		if f.runner != nil {
			req, ok := f.runner.lastRequest()
			if !ok || req.ThreadID != "th-edit" || req.SessionID != "" || req.ForkSession ||
				req.Prompt != "[Cove] prior history\nrevised prompt" {
				t.Fatalf("edited turn request = %+v", req)
			}
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-edit")
			if err != nil || len(saved) != 4 || saved[2].Text != "revised prompt" {
				t.Fatalf("persisted edited thread = %+v, %v", saved, err)
			}
		}

		// RetryMessage preserves the original transcript and appends a new turn
		// with the target prompt, attachments, and hidden handoff context.
		retryBefore, err := ws.ThreadByID("th-retry")
		if err != nil {
			t.Fatalf("ThreadByID retry: %v", err)
		}
		retryRev := ws.ThreadRevision("th-retry")
		if _, err := ws.RetryMessage(ctx, "th-retry", "retry-u1", core.RetryMessageInput{
			Handoff: &core.Handoff{Context: "[Cove] retry context\n"},
		}); err != nil {
			t.Fatalf("RetryMessage: %v", err)
		}
		retried, err := ws.ThreadByID("th-retry")
		if err != nil {
			t.Fatalf("ThreadByID retried: %v", err)
		}
		if retried.Status != "running" || len(retried.Messages) != len(retryBefore.Messages)+2 ||
			retried.Messages[0].ID != "retry-u1" || retried.Messages[1].ID != "retry-a1" ||
			retried.Messages[2].Role != "user" || retried.Messages[2].Text != "retry prompt" ||
			retried.Messages[2].HandoffFrom != "" || retried.Messages[3].Role != "assistant" ||
			!retried.Messages[3].IsStreaming {
			t.Fatalf("retried transcript = %+v", retried)
		}
		if ws.ThreadRevision("th-retry") <= retryRev {
			t.Fatal("RetryMessage did not advance thread revision")
		}
		if f.runner != nil {
			req, ok := f.runner.lastRequest()
			if !ok || req.ThreadID != "th-retry" || !strings.HasPrefix(req.Prompt, "[Cove] retry context\nretry prompt") ||
				len(req.Files) != 1 || req.Files[0] != retryBefore.Messages[0].AttachmentFiles[0] {
				t.Fatalf("retried turn request = %+v", req)
			}
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-retry")
			if err != nil || len(saved) != 4 || saved[2].Text != "retry prompt" {
				t.Fatalf("persisted retried thread = %+v, %v", saved, err)
			}
		}

		// DeleteMessage removes only the target message, persists, and preserves
		// the ordered remainder with commit-then-publish observation.
		delRev := ws.ThreadRevision("th-delete")
		delIndexRev := ws.IndexRevision()
		var deleteObserved bool
		f.setObserver(func(ev core.Event) {
			if ev.Kind != "thread.updated" || deleteObserved || engineEventThreadID(ev.Payload) != "th-delete" {
				return
			}
			deleteObserved = true
			if _, err := ws.ThreadMessageByID("th-delete", "del-2"); !core.IsMessageNotFound(err) {
				t.Errorf("observer saw uncommitted delete: %v", err)
			}
		})
		deleted, err := ws.DeleteMessage(ctx, "th-delete", "del-2")
		f.setObserver(nil)
		if err != nil {
			t.Fatalf("DeleteMessage: %v", err)
		}
		if deleted.ID != "th-delete" || len(deleted.Messages) != 2 ||
			!slices.Equal(workspaceMessageIDs(deleted.Messages), []string{"del-1", "del-3"}) {
			t.Fatalf("deleted transcript = %+v", deleted.Messages)
		}
		if _, err := ws.ThreadMessageByID("th-delete", "del-2"); !core.IsMessageNotFound(err) {
			t.Fatalf("deleted message still readable: %v", err)
		}
		if ws.ThreadRevision("th-delete") <= delRev || ws.IndexRevision() != delIndexRev {
			t.Fatal("DeleteMessage revisions wrong")
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-delete")
			if err != nil || len(saved) != 2 || saved[0].ID != "del-1" || saved[1].ID != "del-3" {
				t.Fatalf("persisted deleted thread = %+v, %v", saved, err)
			}
		}
	})
}

func TestWorkspaceAdapterContractQuestionAndApprovalMutations(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()

		// Pending question resolution records canonical history and rejects
		// invalid answers without changing state.
		items := []agent.QuestionItem{{
			Prompt: "Pick one", Required: true,
			Options: []agent.QuestionOption{{Number: 1, Label: "Amber"}, {Number: 2, Label: "Blue"}},
		}}
		responder := &contractQuestionResponder{pending: true}
		seedContractThread(t, ws, core.Thread{
			ID: "th-question", Provider: "claude", Title: "Question", Status: "waiting",
			Messages: []core.Message{{
				ID: "msg-q", Role: "assistant", Text: "Pick one", IsStreaming: true,
				Questions: []core.Questionnaire{core.NewQuestionnaire("q-contract", items, responder)},
			}},
		})
		beforeInvalid, err := ws.ThreadMessageByID("th-question", "msg-q")
		if err != nil {
			t.Fatalf("ThreadMessageByID before question: %v", err)
		}
		invalidRev := ws.MessageRevision("th-question", "msg-q")
		if _, err := ws.AnswerQuestion(ctx, "th-question", "q-contract", core.AnswerQuestionInput{
			Answers: []agent.QuestionAnswer{{Selected: []int{9}}},
		}); !errors.Is(err, core.ErrQuestionAnswer) {
			t.Fatalf("invalid question answer error = %v", err)
		}
		afterInvalid, err := ws.ThreadMessageByID("th-question", "msg-q")
		if err != nil {
			t.Fatalf("ThreadMessageByID after invalid question: %v", err)
		}
		if ws.MessageRevision("th-question", "msg-q") != invalidRev ||
			len(afterInvalid.Questions) != len(beforeInvalid.Questions) ||
			len(afterInvalid.QuestionHistory) != len(beforeInvalid.QuestionHistory) {
			t.Fatal("failed question answer changed canonical state")
		}
		questionRev := ws.ThreadRevision("th-question")
		resolvedMsg, err := ws.AnswerQuestion(ctx, "th-question", "q-contract", core.AnswerQuestionInput{
			Answers: []agent.QuestionAnswer{{Selected: []int{1}}},
		})
		if err != nil {
			t.Fatalf("AnswerQuestion: %v", err)
		}
		if resolvedMsg.ID != "msg-q" || len(resolvedMsg.Questions) != 0 || len(resolvedMsg.QuestionHistory) != 1 {
			t.Fatalf("resolved question message = %+v", resolvedMsg)
		}
		entry := resolvedMsg.QuestionHistory[0]
		if entry.ID != "q-contract" || !entry.Submitted || entry.Skipped || len(entry.Answers) != 1 || !slices.Equal(entry.Answers[0].Selected, []int{1}) {
			t.Fatalf("question history entry = %+v", entry)
		}
		if ws.MessageRevision("th-question", "msg-q") <= invalidRev || ws.ThreadRevision("th-question") <= questionRev {
			t.Fatal("question resolution did not advance revisions")
		}
		threadNow, err := ws.ThreadByID("th-question")
		if err != nil {
			t.Fatalf("ThreadByID question: %v", err)
		}
		if threadNow.Status == "waiting" {
			t.Fatal("question resolution left thread waiting")
		}
		pulled, err := ws.ThreadMessageByID("th-question", "msg-q")
		if err != nil || len(pulled.QuestionHistory) != 1 || pulled.QuestionHistory[0].ID != "q-contract" {
			t.Fatalf("pulled question history = %+v, %v", pulled, err)
		}
		if _, err := ws.AnswerQuestion(ctx, "th-question", "q-contract", core.AnswerQuestionInput{
			Answers: []agent.QuestionAnswer{{Selected: []int{0}}},
		}); !errors.Is(err, core.ErrQuestionClosed) {
			t.Fatalf("resolved question error = %v", err)
		}

		// Pending approvals resolve through typed mutations and append canonical
		// approval history to the owning message.
		approvalThreadID := "th-approval"
		approvalMessageID := "msg-approval"
		approvalID := "ap-contract"
		if f.engine != nil {
			seedContractThread(t, ws, core.Thread{
				ID: approvalThreadID, Provider: "claude", Title: "Approval", Status: "ready",
				Messages: []core.Message{{ID: "approval-u1", Role: "user", Text: "run check"}},
			})
			f.runner.mu.Lock()
			f.runner.approvalOnNext = &agent.Event{
				Kind: agent.EventApproval, ApprovalID: approvalID,
				ToolLabel: "Bash", ToolCommand: "echo contract",
			}
			f.runner.mu.Unlock()
			if _, err := ws.SendMessage(ctx, approvalThreadID, core.SendMessageInput{Text: "run check"}); err != nil {
				t.Fatalf("SendMessage approval setup: %v", err)
			}
		} else {
			seedContractThread(t, ws, core.Thread{
				ID: approvalThreadID, Provider: "claude", Title: "Approval", Status: "waiting",
				Messages: []core.Message{{
					ID: approvalMessageID, Role: "assistant", Text: "Run tool",
					Tools: []core.ToolCall{{ID: "tool-contract", Kind: "command", Command: "echo contract"}},
				}},
			})
			f.demo.seedPendingApproval(core.Approval{
				ID: approvalID, ThreadID: approvalThreadID, MessageID: approvalMessageID,
				Command: "echo contract",
			})
		}
		pending := ws.PendingApprovals(approvalThreadID)
		if len(pending) != 1 || pending[0].ID != approvalID {
			t.Fatalf("pending approvals = %+v", pending)
		}
		if _, err := ws.ResolveApproval(ctx, approvalThreadID, "missing", "approved"); !errors.Is(err, core.ErrApprovalNotFound) {
			t.Fatalf("missing approval error = %v", err)
		}
		approvalThread, err := ws.ThreadByID(approvalThreadID)
		if err != nil {
			t.Fatalf("ThreadByID approval: %v", err)
		}
		approvalMsgID := approvalThread.Messages[len(approvalThread.Messages)-1].ID
		approvalRev := ws.ThreadRevision(approvalThreadID)
		approvalMsgRev := ws.MessageRevision(approvalThreadID, approvalMsgID)
		resolvedApproval, err := ws.ResolveApproval(ctx, approvalThreadID, approvalID, "approved")
		if err != nil {
			t.Fatalf("ResolveApproval: %v", err)
		}
		if resolvedApproval.ID != approvalID || resolvedApproval.Decision != "approved" {
			t.Fatalf("resolved approval = %+v", resolvedApproval)
		}
		if got := ws.PendingApprovals(approvalThreadID); len(got) != 0 {
			t.Fatalf("pending approvals after resolve = %+v", got)
		}
		if _, err := ws.ResolveApproval(ctx, approvalThreadID, approvalID, "denied"); !errors.Is(err, core.ErrApprovalResolved) {
			t.Fatalf("resolved approval error = %v", err)
		}
		if ws.ThreadRevision(approvalThreadID) <= approvalRev || ws.MessageRevision(approvalThreadID, approvalMsgID) <= approvalMsgRev {
			t.Fatal("approval resolution did not advance revisions")
		}
		approvalMsg, err := ws.ThreadMessageByID(approvalThreadID, approvalMsgID)
		if err != nil || len(approvalMsg.Approvals) != 1 {
			t.Fatalf("approval history message = %+v, %v", approvalMsg, err)
		}
		savedApproval := approvalMsg.Approvals[0]
		if savedApproval.Headline != "echo contract" || savedApproval.Decision != "approved" {
			t.Fatalf("saved approval history = %+v", savedApproval)
		}
		approvalThread, err = ws.ThreadByID(approvalThreadID)
		if err != nil || approvalThread.Status == "waiting" {
			t.Fatalf("approval thread after resolve = %+v, %v", approvalThread, err)
		}
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, approvalThreadID)
			if err != nil || len(saved) == 0 || len(saved[len(saved)-1].Approvals) != 1 ||
				saved[len(saved)-1].Approvals[0].Decision != "approved" {
				t.Fatalf("persisted approval history = %+v, %v", saved, err)
			}
		}

		// Question history persists through the canonical Engine write path.
		if f.prefsPath != "" {
			saved, err := config.LoadThreadMessages(f.prefsPath, "th-question")
			if err != nil || len(saved) != 1 || string(saved[0].Questions) == "" {
				t.Fatalf("persisted question history = %+v, %v", saved, err)
			}
		}
	})
}

func TestCompositeWorkspaceRoutesSemanticMutationsToDemoAdapter(t *testing.T) {
	eng, _, _, _ := newWorkspaceContractEngine(t, func(core.Event) {})
	defer eng.Close()
	demo := newDemoWorkspaceAdapter()
	composite := newCompositeWorkspace(demo)
	composite.setEngine(eng)
	ctx := context.Background()
	demo.seedRepo(core.Repo{ID: "demo-repo", Name: "Demo", Path: "/demo"})

	demo.seedThread(core.Thread{
		ID: "demo-edit", RepoID: "demo-repo", RepoName: "Demo", Title: "Demo Edit", Status: "ready",
		Messages: []core.Message{
			{ID: "de-u0", Role: "user", Text: "earlier"},
			{ID: "de-a0", Role: "assistant", Text: "earlier reply"},
			{ID: "de-u1", Role: "user", Text: "old prompt"},
			{ID: "de-a1", Role: "assistant", Text: "old reply"},
		},
	})
	edited, err := composite.EditMessage(ctx, "demo-edit", "de-u1", core.EditMessageInput{Text: "demo revised"})
	if err != nil || edited.ID != "demo-edit" || edited.Status != "running" || len(edited.Messages) != 4 ||
		edited.Messages[2].Text != "demo revised" || !edited.Messages[3].IsStreaming {
		t.Fatalf("composite demo EditMessage = %+v, %v", edited, err)
	}
	if _, err := composite.DeleteMessage(ctx, "demo-edit", "de-a1"); !errors.Is(err, core.ErrThreadBusy) {
		t.Fatalf("demo delete busy error = %v", err)
	}

	demo.seedThread(core.Thread{
		ID: "demo-retry", RepoID: "demo-repo", RepoName: "Demo", Title: "Demo Retry", Status: "ready",
		Messages: []core.Message{{ID: "dr-u1", Role: "user", Text: "retry demo"}},
	})
	retried, err := composite.RetryMessage(ctx, "demo-retry", "dr-u1", core.RetryMessageInput{})
	if err != nil || retried.ID != "demo-retry" || retried.Status != "running" || len(retried.Messages) != 3 ||
		retried.Messages[1].Role != "user" || retried.Messages[1].Text != "retry demo" || !retried.Messages[2].IsStreaming {
		t.Fatalf("composite demo RetryMessage = %+v, %v", retried, err)
	}

	demo.seedThread(core.Thread{
		ID: "demo-delete", RepoID: "demo-repo", RepoName: "Demo", Title: "Demo Delete", Status: "ready",
		Messages: []core.Message{
			{ID: "dd-1", Role: "user", Text: "keep"},
			{ID: "dd-2", Role: "assistant", Text: "remove"},
		},
	})
	deleted, err := composite.DeleteMessage(ctx, "demo-delete", "dd-2")
	if err != nil || deleted.ID != "demo-delete" || len(deleted.Messages) != 1 || deleted.Messages[0].ID != "dd-1" {
		t.Fatalf("composite demo DeleteMessage = %+v, %v", deleted, err)
	}

	items := []agent.QuestionItem{{
		Prompt: "Demo pick", Required: true,
		Options: []agent.QuestionOption{{Number: 1, Label: "A"}, {Number: 2, Label: "B"}},
	}}
	responder := &contractQuestionResponder{pending: true}
	demo.seedThread(core.Thread{
		ID: "demo-question", RepoID: "demo-repo", RepoName: "Demo", Title: "Demo Question", Status: "waiting",
		Messages: []core.Message{{
			ID: "dq-1", Role: "assistant", Text: "Demo pick", IsStreaming: true,
			Questions: []core.Questionnaire{core.NewQuestionnaire("dq-q", items, responder)},
		}},
	})
	answered, err := composite.AnswerQuestion(ctx, "demo-question", "dq-q", core.AnswerQuestionInput{
		Answers: []agent.QuestionAnswer{{Selected: []int{0}}},
	})
	if err != nil || answered.ID != "dq-1" || len(answered.QuestionHistory) != 1 || !answered.QuestionHistory[0].Submitted {
		t.Fatalf("composite demo AnswerQuestion = %+v, %v", answered, err)
	}

	demo.seedThread(core.Thread{
		ID: "demo-approval", RepoID: "demo-repo", RepoName: "Demo", Title: "Demo Approval", Status: "waiting",
		Messages: []core.Message{{ID: "da-1", Role: "assistant", Text: "Run demo tool"}},
	})
	demo.seedPendingApproval(core.Approval{
		ID: "demo-ap", ThreadID: "demo-approval", MessageID: "da-1", Command: "echo demo-approval",
	})
	if pending := composite.PendingApprovals("demo-approval"); len(pending) != 1 || pending[0].ID != "demo-ap" {
		t.Fatalf("composite demo PendingApprovals = %+v", pending)
	}
	resolved, err := composite.ResolveApproval(ctx, "demo-approval", "demo-ap", "denied")
	if err != nil || resolved.Decision != "denied" {
		t.Fatalf("composite demo ResolveApproval = %+v, %v", resolved, err)
	}
	approvalMsg, err := composite.ThreadMessageByID("demo-approval", "da-1")
	if err != nil || len(approvalMsg.Approvals) != 1 || approvalMsg.Approvals[0].Decision != "denied" {
		t.Fatalf("composite demo approval history = %+v, %v", approvalMsg, err)
	}
	if ids := eng.ThreadIDs(); len(ids) != 0 {
		t.Fatalf("demo mutations entered Engine state: %v", ids)
	}
}
