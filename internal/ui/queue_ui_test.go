package coveui

import (
	"strings"
	"testing"

	"cove/internal/agent"
	"cove/internal/core"

	"github.com/egoist/mygo/ui"
)

func seedQueueUIThread(t *testing.T, app *App) *Thread {
	t.Helper()
	app.PrefsPath = t.TempDir() + "/preferences.json"
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-queue-ui", "Queue UI Project")
	in := core.Thread{
		ID: "th-queue-ui", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Queue UI Thread", Branch: "feat/queue-ui",
		WorktreePath: repo.Path, Workspace: "worktree",
		Provider: string(ProviderClaude), Model: "Claude", ModelID: "claude-synthetic",
		PermissionMode: agent.ModeAsk, Status: "ready",
	}
	seedThreadWorkspaceThread(t, app, in)
	app.selectThread(in.ID)
	th := app.threadByID(in.ID)
	if th == nil {
		t.Fatalf("seeded thread %q not rendered", in.ID)
	}
	return th
}

func TestDesktopQueueUIInLightAndDarkThemes(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			runner := newDesktopEngineRunner()
			app.Runner = runner
			th := seedQueueUIThread(t, app)
			frameUntil(t, tester, "seeded queue thread rendered", func() bool {
				return tester.HasText("Queue UI Thread")
			})
			tab := app.activeTab()
			canonicalQueue := func() []string {
				t.Helper()
				ct, err := app.workspaceReader().ThreadByID(th.ID)
				if err != nil {
					t.Fatalf("ThreadByID(%s): %v", th.ID, err)
				}
				return workspaceMessageIDs(ct.QueuedMessages)
			}
			visibleQueue := func() []string {
				ids := make([]string, len(th.Queue))
				for i, q := range th.Queue {
					ids[i] = q.ID
				}
				return ids
			}

			// Start a real Engine turn through the desktop composer.
			tab.ComposerInput = "first task"
			app.Sync()
			tester.Frame()
			if err := tester.Click(app.t("chat.send")); err != nil {
				t.Fatalf("click send: %v", err)
			}
			turn := nextDesktopEngineTurn(t, tester, runner)
			frameUntil(t, tester, "first turn running", func() bool {
				return th.Status == StatusRunning && len(th.Messages) >= 2 && th.Messages[len(th.Messages)-1].ThinkingLive
			})

			// Queue two follow-ups from the composer.
			for _, text := range []string{"second prompt", "third prompt"} {
				tab.ComposerInput = text
				app.Sync()
				tester.Frame()
				if err := tester.Click(app.t("chat.queue")); err != nil {
					t.Fatalf("click queue for %q: %v", text, err)
				}
				frameUntil(t, tester, "queued "+text, func() bool {
					ct, err := app.workspaceReader().ThreadByID(th.ID)
					return err == nil && len(ct.QueuedMessages) >= 1 &&
						ct.QueuedMessages[len(ct.QueuedMessages)-1].Text == text
				})
			}
			queueIDs := canonicalQueue()
			if len(queueIDs) != 2 {
				t.Fatalf("canonical queue IDs = %v", queueIDs)
			}
			if got := visibleQueue(); len(got) != 2 || got[0] != queueIDs[0] || got[1] != queueIDs[1] {
				t.Fatalf("visible queue = %v, canonical = %v", got, queueIDs)
			}
			frameUntil(t, tester, "queue strip rendered", func() bool {
				return tester.HasText("second prompt") && tester.HasText("third prompt")
			})

			// Drag-and-drop "third prompt" onto "second prompt" reorders through
			// the semantic move mutation and keeps the visible queue canonical.
			src, ok := tester.Find("third prompt")
			if !ok {
				t.Fatal("missing third prompt row for drag")
			}
			dst, ok := tester.Find("second prompt")
			if !ok {
				t.Fatal("missing second prompt row for drag")
			}
			sx, sy := src.X+src.W/2, src.Y+src.H/2
			dx, dy := dst.X+dst.W/2, dst.Y+dst.H/2
			tester.Press(ui.Point{X: sx, Y: sy}, 0)
			tester.MoveTo(ui.Point{X: sx, Y: sy - 8})
			tester.MoveTo(ui.Point{X: dx, Y: dy})
			tester.Release(ui.Point{X: dx, Y: dy})
			frameUntil(t, tester, "queue drag reorder", func() bool {
				ct, err := app.workspaceReader().ThreadByID(th.ID)
				if err != nil || len(ct.QueuedMessages) != 2 {
					return false
				}
				return ct.QueuedMessages[0].Text == "third prompt" && ct.QueuedMessages[1].Text == "second prompt"
			})
			ct, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(ct.QueuedMessages) != 2 {
				t.Fatalf("canonical queue after drag = %+v, %v", ct.QueuedMessages, err)
			}
			if len(th.Queue) != 2 || th.Queue[0].ID != ct.QueuedMessages[0].ID || th.Queue[1].ID != ct.QueuedMessages[1].ID {
				t.Fatalf("visible queue after drag = %+v, canonical = %+v", th.Queue, ct.QueuedMessages)
			}

			// Edit removes the selected queued item through the semantic
			// mutation and restores its draft into the composer.
			app.editQueuedMessage(tab, th, 1)
			frameUntil(t, tester, "queued message edited into composer", func() bool {
				ct, err := app.workspaceReader().ThreadByID(th.ID)
				return err == nil && len(ct.QueuedMessages) == 1 && tab.ComposerInput == "second prompt"
			})
			ct, err = app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(ct.QueuedMessages) != 1 || ct.QueuedMessages[0].Text != "third prompt" {
				t.Fatalf("canonical queue after edit = %+v, %v", ct.QueuedMessages, err)
			}

			// Re-queue a second item and clear the canonical queue from the strip.
			tab.ComposerInput = "fourth prompt"
			app.Sync()
			tester.Frame()
			if err := tester.Click(app.t("chat.queue")); err != nil {
				t.Fatalf("click queue fourth prompt: %v", err)
			}
			frameUntil(t, tester, "two queued items before clear", func() bool {
				ct, err := app.workspaceReader().ThreadByID(th.ID)
				return err == nil && len(ct.QueuedMessages) == 2
			})
			if err := tester.Click(app.t("chat.queueClear")); err != nil {
				t.Fatalf("click clear queue: %v", err)
			}
			frameUntil(t, tester, "queue clear", func() bool {
				ct, err := app.workspaceReader().ThreadByID(th.ID)
				return err == nil && len(ct.QueuedMessages) == 0 && len(th.Queue) == 0
			})

			// Queue one more prompt and steer it into the active turn from the
			// queue strip ("Steer now").
			tab.ComposerInput = "steer this prompt"
			app.Sync()
			tester.Frame()
			if err := tester.Click(app.t("chat.queue")); err != nil {
				t.Fatalf("click queue steer prompt: %v", err)
			}
			frameUntil(t, tester, "steer prompt queued", func() bool {
				ct, err := app.workspaceReader().ThreadByID(th.ID)
				return err == nil && len(ct.QueuedMessages) == 1 && tester.HasText("steer this prompt")
			})
			if err := tester.Click(app.t("chat.queueSteerNow")); err != nil {
				t.Fatalf("click steer now: %v", err)
			}
			var gotSteered string
			steerSeen := false
			frameUntil(t, tester, "queued steer reached the active Engine turn", func() bool {
				if steerSeen {
					return true
				}
				select {
				case gotSteered = <-turn.steered:
					steerSeen = true
					return true
				default:
					return false
				}
			})
			if gotSteered != "steer this prompt" {
				t.Fatalf("steered prompt = %q", gotSteered)
			}
			frameUntil(t, tester, "steered prompt committed", func() bool {
				ct, err := app.workspaceReader().ThreadByID(th.ID)
				if err != nil || len(ct.QueuedMessages) != 0 || len(th.Queue) != 0 {
					return false
				}
				for _, m := range ct.Messages {
					if m.ID == "" {
						continue
					}
					if m.Role == "user" && m.Text == "steer this prompt" {
						return true
					}
				}
				return false
			})
			turn.finish()
			frameUntil(t, tester, "turn finished ready", func() bool { return th.Status == StatusReady })
		})
	}
}

func TestDesktopQueueFailedMutationKeepsCanonicalQueueAndShowsFeedback(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			th := seedQueueUIThread(t, app)
			frameUntil(t, tester, "seeded failure thread rendered", func() bool {
				return tester.HasText("Queue UI Thread")
			})
			kept, err := app.workspaceMutator().AddQueuedMessage(t.Context(), th.ID, core.SendMessageInput{Text: "committed queued prompt"})
			if err != nil {
				t.Fatalf("seed AddQueuedMessage: %v", err)
			}
			app.renderThreadFromEngine(th.ID)
			frameUntil(t, tester, "seeded queued prompt rendered", func() bool {
				return tester.HasText("committed queued prompt")
			})

			// Closing the Engine rejects further mutations; the failed add must
			// not optimistically alter the visible queue and must show feedback.
			eng := app.ensureEngine()
			if err := eng.Close(); err != nil {
				t.Fatalf("close engine: %v", err)
			}
			app.pendingToast = ""
			if _, ok := app.addQueuedMessage(th, QueuedMessage{Text: "rejected prompt"}); ok {
				t.Fatal("queue add succeeded after Engine close")
			}
			tester.Frame()
			feedback := app.pendingToast
			if feedback == "" {
				for _, text := range tester.Texts() {
					if strings.Contains(text, "engine is closed") || strings.Contains(text, "Agent error") {
						feedback = text
						break
					}
				}
			}
			if !strings.Contains(feedback, "engine is closed") {
				t.Fatalf("failed queue mutation did not surface feedback: pendingToast=%q texts=%q", app.pendingToast, tester.Texts())
			}
			if len(th.Queue) != 1 || th.Queue[0].ID != kept.ID || th.Queue[0].Text != "committed queued prompt" {
				t.Fatalf("visible queue after failed mutation = %+v", th.Queue)
			}
			ct, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(ct.QueuedMessages) != 1 || ct.QueuedMessages[0].ID != kept.ID {
				t.Fatalf("canonical queue after failed mutation = %+v, %v", ct.QueuedMessages, err)
			}
		})
	}
}
