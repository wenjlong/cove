package coveui

import (
		"path/filepath"
	"strings"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

func TestSemanticMessageMutationsUILightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()
			runner := newDesktopEngineRunner()
			app.Runner = runner

			th := seedSidecarChatThread(t, app, "th-semantic-flow",
				core.Message{ID: "flow-u1", Role: "user", Text: "Original first prompt"},
				core.Message{ID: "flow-a1", Role: "assistant", Text: "First answer"},
				core.Message{ID: "flow-u2", Role: "user", Text: "Original second prompt"},
				core.Message{ID: "flow-a2", Role: "assistant", Text: "Second answer"},
			)
			app.selectThread(th.ID)
			frameUntil(t, tester, "seeded transcript rendered", func() bool {
				return tester.HasText("Original second prompt") && tester.HasText("Second answer")
			})
			tester.Frame()
			view := app.threadByID(th.ID)

			// Retry re-dispatches the last user prompt through the Engine seam.
			if err := tester.Hover("Second answer"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if err := tester.Click(app.t("chat.retryResponse")); err != nil {
				t.Fatalf("click retry: %v", err)
			}
			turn := nextDesktopEngineTurn(t, tester, runner)
			if turn.req.Prompt != "Original second prompt" || turn.req.ThreadID != th.ID {
				t.Fatalf("retry request = %+v", turn.req)
			}
			if view.RunHandle != nil {
				t.Fatal("retry owned a local RunHandle")
			}
			turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "Retried answer"})
			turn.finish()
			frameUntil(t, tester, "retried turn finished", func() bool {
				return view.Status == StatusReady && tester.HasText("Retried answer")
			})
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) != 6 ||
				canonical.Messages[4].Text != "Original second prompt" || canonical.Messages[5].Text != "Retried answer" {
				t.Fatalf("canonical after retry = %+v, %v", canonical.Messages, err)
			}

			// Edit rewrites the last turn through the Engine seam and keeps the
			// preserved composer draft.
			tab := app.activeTab()
			tab.ComposerInput = "Preserved draft"
			app.Sync()
			tester.Frame()
			if err := tester.Hover("Original second prompt"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if err := tester.Click(app.t("chat.editLast")); err != nil {
				t.Fatalf("click edit: %v", err)
			}
			if tab.edit == nil || tab.ComposerInput != "Original second prompt" {
				t.Fatalf("edit did not load last user prompt: edit=%v composer=%q", tab.edit != nil, tab.ComposerInput)
			}
			tab.ComposerInput = "Edited prompt"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			editedTurn := nextDesktopEngineTurn(t, tester, runner)
			if editedTurn.req.ThreadID != th.ID || editedTurn.req.SessionID != "" || editedTurn.req.ForkSession ||
				!strings.Contains(editedTurn.req.Prompt, "Edited prompt") {
				t.Fatalf("edit request = %+v", editedTurn.req)
			}
			editedTurn.emitEvent(agent.Event{Kind: agent.EventText, Text: "Edited answer"})
			editedTurn.finish()
			frameUntil(t, tester, "edited turn finished", func() bool {
				return view.Status == StatusReady && tester.HasText("Edited prompt") && tester.HasText("Edited answer") && !tester.HasText("Retried answer")
			})
			canonical, err = app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) != 6 ||
				canonical.Messages[4].Text != "Edited prompt" || canonical.Messages[5].Text != "Edited answer" {
				t.Fatalf("canonical after edit = %+v, %v", canonical.Messages, err)
			}
			if tab.ComposerInput != "Preserved draft" {
				t.Fatalf("edit lost preserved draft: %q", tab.ComposerInput)
			}

			// Delete a message through the seam-backed UI action.
			delTh := seedSidecarChatThread(t, app, "th-semantic-delete",
				core.Message{ID: "del-u1", Role: "user", Text: "Delete me"},
				core.Message{ID: "del-a1", Role: "assistant", Text: "Keep reply"},
			)
			app.selectThread(delTh.ID)
			frameUntil(t, tester, "delete thread rendered", func() bool {
				return tester.HasText("Delete me") && tester.HasText("Keep reply")
			})
			tester.Frame()
			if err := tester.Hover("Delete me"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if err := tester.Click(app.t("chat.deleteMessage")); err != nil {
				t.Fatalf("click delete message: %v", err)
			}
			frameUntil(t, tester, "message deleted from canonical thread", func() bool {
				cur, err := app.workspaceReader().ThreadByID(delTh.ID)
				return err == nil && len(cur.Messages) == 1 && cur.Messages[0].ID == "del-a1" && tester.HasText("Keep reply") && !tester.HasText("Delete me")
			})
			tester.Frame()
			if got := app.threadByID(delTh.ID); got == nil || len(got.Messages) != 1 || got.Messages[0].Text != "Keep reply" {
				t.Fatalf("rendered deleted thread = %+v", got)
			}
		})
	}
}

func TestSemanticApprovalAndQuestionResolutionUILightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()
			runner := newDesktopEngineRunner()
			app.Runner = runner

			th := seedSidecarChatThread(t, app, "th-semantic-approval")
			app.selectThread(th.ID)
			frameUntil(t, tester, "seeded approval thread rendered", func() bool {
				return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
			})
			view := app.threadByID(th.ID)
			tab := app.activeTab()
			tab.ComposerInput = "Run check"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			turn := nextDesktopEngineTurn(t, tester, runner)

			turn.emitEvent(agent.Event{
				Kind:             agent.EventApproval,
				ApprovalID:       "ap-ui-seam",
				ApprovalHeadline: "Run synthetic check",
				ToolLabel:        "Bash",
				ToolCommand:      "echo seam-approval",
			})
			frameUntil(t, tester, "canonical pending approval rendered", func() bool {
				pending := app.workspaceReader().PendingApprovals(th.ID)
				return view.Status == StatusWaiting && len(pending) == 1 && tester.HasText("echo seam-approval")
			})
			tester.Frame()
			if err := tester.Click(app.t("chat.approveToolLabel")); err != nil {
				t.Fatalf("click approve: %v", err)
			}
			frameUntil(t, tester, "approval resolved and persisted canonically", func() bool {
				if len(app.workspaceReader().PendingApprovals(th.ID)) != 0 {
					return false
				}
				canonical, err := app.workspaceReader().ThreadByID(th.ID)
				if err != nil || len(canonical.Messages) < 2 {
					return false
				}
				last := canonical.Messages[len(canonical.Messages)-1]
				return len(last.Approvals) == 1 && last.Approvals[0].Decision == "approved" &&
					last.Approvals[0].Headline == "echo seam-approval"
			})

			turn.emitEvent(agent.Event{
				Kind:       agent.EventQuestions,
				QuestionID: "q-ui-seam",
				Questions: []agent.QuestionItem{{
					Prompt: "Pick color", Required: true,
					Options: []agent.QuestionOption{{Number: 1, Label: "Amber"}, {Number: 2, Label: "Blue"}},
				}},
			})
			frameUntil(t, tester, "canonical pending question rendered", func() bool {
				if view.Status != StatusWaiting || len(view.Messages) < 2 {
					return false
				}
				last := view.Messages[len(view.Messages)-1]
				return last.Questions != nil && last.Questions.engineQuestionID != "" && tester.HasText("Pick color")
			})
			tester.Frame()
			if err := tester.Click("2. Blue"); err != nil {
				t.Fatalf("select question option: %v", err)
			}
			tester.Frame()
			if err := tester.Click(app.t("chat.questionSubmit")); err != nil {
				t.Fatalf("submit question: %v", err)
			}
			frameUntil(t, tester, "question resolution persisted canonically", func() bool {
				if view.Status != StatusRunning {
					return false
				}
				canonical, err := app.workspaceReader().ThreadByID(th.ID)
				if err != nil || len(canonical.Messages) < 2 {
					return false
				}
				last := canonical.Messages[len(canonical.Messages)-1]
				return len(last.Questions) == 0 && len(last.QuestionHistory) == 1 &&
					last.QuestionHistory[0].Submitted && len(last.QuestionHistory[0].Answers) == 1 &&
					len(last.QuestionHistory[0].Answers[0].Selected) == 1 && last.QuestionHistory[0].Answers[0].Selected[0] == 1
			})
			turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "All set after resolution"})
			turn.finish()
			frameUntil(t, tester, "approval and question turn finished", func() bool {
				return view.Status == StatusReady && tester.HasText("All set after resolution")
			})
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) < 2 {
				t.Fatalf("canonical final thread = %+v, %v", canonical, err)
			}
			last := canonical.Messages[len(canonical.Messages)-1]
			if len(last.Approvals) != 1 || last.Approvals[0].Decision != "approved" ||
				len(last.QuestionHistory) != 1 || !last.QuestionHistory[0].Submitted {
				t.Fatalf("canonical approval/question history = %+v", last)
			}
			saved, err := config.LoadThreadMessages(app.PrefsPath, th.ID)
			if err != nil || len(saved) < 2 {
				t.Fatalf("persisted messages = %+v, %v", saved, err)
			}
			persistedLast := saved[len(saved)-1]
			if len(persistedLast.Approvals) != 1 || string(persistedLast.Questions) == "" {
				t.Fatalf("persisted approval/question history = %+v", persistedLast)
			}
		})
	}
}

func TestSemanticMutationFailureKeepsCommittedTranscriptLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()
			runner := newDesktopEngineRunner()
			app.Runner = runner
			th := seedSidecarChatThread(t, app, "th-semantic-failure",
				core.Message{ID: "fail-u1", Role: "user", Text: "Committed prompt"},
				core.Message{ID: "fail-a1", Role: "assistant", Text: "Committed reply"},
			)
			app.selectThread(th.ID)
			frameUntil(t, tester, "thread rendered before failure", func() bool {
				return tester.HasText("Committed prompt") && tester.HasText("Committed reply")
			})
			eng := app.ensureEngine()
			if err := eng.Close(); err != nil {
				t.Fatalf("close engine: %v", err)
			}
			app.pendingToast = ""
			view := app.threadByID(th.ID)
			app.deleteThreadMessage(view, view.Messages[1])
			tester.Frame()
			if app.pendingToast == "" && !tester.HasText("engine is closed") {
				t.Fatal("failed semantic mutation did not show feedback")
			}
			view = app.threadByID(th.ID)
			if view == nil || len(view.Messages) != 2 ||
				view.Messages[0].Text != "Committed prompt" || view.Messages[1].Text != "Committed reply" {
				t.Fatalf("failed mutation altered visible transcript: %+v", view)
			}
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) != 2 ||
				canonical.Messages[0].Text != "Committed prompt" || canonical.Messages[1].Text != "Committed reply" {
				t.Fatalf("failed mutation altered canonical transcript: %+v, %v", canonical, err)
			}
		})
	}
}
