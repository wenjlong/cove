package coveui

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

func seedSidecarChatThread(t *testing.T, app *App, id string, msgs ...core.Message) core.Thread {
	t.Helper()
	repo := seedThreadWorkspaceRepo(t, app, "repo-"+id, "Project "+id)
	th := seedThreadWorkspaceThread(t, app, core.Thread{
		ID: id, RepoID: repo.ID, RepoName: repo.Name,
		Title: "Thread " + id, Branch: "feat/" + id,
		WorktreePath: filepath.Join(repo.Path, id), Workspace: "worktree",
		Status: "ready", Provider: "claude", Messages: msgs,
	})
	return th
}

func TestChatTranscriptAndComposerRenderFromCanonicalReadsAndSidecars(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()

			long := strings.Repeat("A long synthetic paragraph for scroll positioning. ", 24)
			th := seedSidecarChatThread(t, app, "th-chat",
				core.Message{ID: "msg-u1", Role: "user", Text: "First prompt"},
				core.Message{
					ID: "msg-a1", Role: "assistant", Text: long, WorkDuration: "2s",
					ReasoningSteps: []string{"checking the transcript"},
					Tools:          []core.ToolCall{{ID: "tool-1", Kind: "command", Label: "Run tests", Output: "ok"}},
				},
				core.Message{ID: "msg-u2", Role: "user", Text: "Second prompt"},
				core.Message{ID: "msg-a2", Role: "assistant", Text: "Second answer"},
			)
			second := seedSidecarChatThread(t, app, "th-other",
				core.Message{ID: "other-1", Role: "user", Text: "Other prompt"},
				core.Message{ID: "other-2", Role: "assistant", Text: "Other reply"},
			)
			app.selectThread(second.ID)
			frameUntil(t, tester, "second thread rendered", func() bool { return tester.HasText("Other reply") })
			otherView := app.threadByID(second.ID)
			otherMsg := otherView.Messages[0]
			otherRev := app.sidecarStore().message(second.ID, "other-1").revision
			otherThreadRev := app.sidecarStore().thread(second.ID).revision

			app.selectThread(th.ID)
			frameUntil(t, tester, "transcript rendered", func() bool {
				return tester.HasText("First prompt") && tester.HasText("Second answer")
			})
			tab := app.activeTab()
			view := app.threadByID(th.ID)
			if len(view.Messages) != 4 {
				t.Fatalf("composed message count = %d", len(view.Messages))
			}
			store := app.sidecarStore()
			msg1SC := store.message(th.ID, "msg-u1")
			msg2SC := store.message(th.ID, "msg-a1")
			if msg1SC == nil || msg2SC == nil || !msg2SC.loaded {
				t.Fatalf("message sidecars were not lazily created/loaded: %+v %+v", msg1SC, msg2SC)
			}
			if msg1SC.revision == 0 || msg2SC.revision == 0 {
				t.Fatalf("message sidecar revisions = %d/%d", msg1SC.revision, msg2SC.revision)
			}

			// Composer draft is owned by the thread Sidecar and reconciles with
			// the tab's retained composer field.
			tab.ComposerInput = "unfinished draft"
			app.Sync()
			tester.Frame()
			if got := store.thread(th.ID).ComposerDraft; got != "unfinished draft" {
				t.Fatalf("thread sidecar composer draft = %q", got)
			}
			store.thread(th.ID).ComposerDraft = "draft from sidecar"
			app.Sync()
			tester.Frame()
			if tab.ComposerInput != "draft from sidecar" {
				t.Fatalf("tab composer did not adopt sidecar draft: %q", tab.ComposerInput)
			}
			tab.ComposerInput = "draft survives updates"
			app.Sync()
			tester.Frame()

			// Scroll position lives on the thread Sidecar and is bound to the tab.
			scroll := tab.chatScroll()
			if store.thread(th.ID).ChatScroll != scroll {
				t.Fatal("tab scroll state was not bound to its thread sidecar")
			}

			// Expand/collapse flags belong to the message Sidecar.
			view = app.threadByID(th.ID)
			assistant := view.Messages[1]
			assistant.WorkOpen = true
			assistant.Tools.Open = true
			if assistant.Reasoning != nil {
				assistant.Reasoning.Open = true
			}
			if assistant.Tools != nil && len(assistant.Tools.Items) > 0 {
				assistant.Tools.Items[0].Open = true
			}
			app.Sync()
			tester.Frame()
			msg2SC = store.message(th.ID, "msg-a1")
			if !msg2SC.WorkOpen || !msg2SC.ToolsOpen || !msg2SC.ReasoningOpen {
				t.Fatalf("message sidecar flags not captured: %+v", msg2SC)
			}
			if len(assistant.Tools.Items) == 0 || !msg2SC.ToolOpen[assistant.Tools.Items[0].ID] {
				t.Fatalf("tool disclosure flag not stored in message sidecar: %+v", msg2SC.ToolOpen)
			}
			frameUntil(t, tester, "chat scroll measurable", func() bool { return scroll.MaxY() > 120 })
			scroll.ScrollTo(0, 60)
			tester.Frame()
			scrollY := scroll.Y()
			if scrollY <= 0 {
				t.Fatalf("expected manual scroll position, got %v", scrollY)
			}

			// Markdown cache starts on the message Sidecar.
			raw := "See [example](https://example.com) for details"
			firstRender := assistant.formatDisplayMarkdown(raw, th.WorktreePath, false)
			if msg2SC.mdDisplayOut != firstRender {
				t.Fatalf("markdown cache not stored on sidecar: %q vs %q", msg2SC.mdDisplayOut, firstRender)
			}
			unchangedViewMsg := view.Messages[0]
			unchangedSCRev := store.message(th.ID, "msg-u1").revision
			changedSCRev := store.message(th.ID, "msg-a1").revision
			msgSliceBefore := view.Messages

			// Change only msg-a1's canonical presentation metadata while leaving
			// msg-u1 unchanged.
			changedFiles := []core.DiffFile{{ID: "a.go", Name: "a.go", Path: "a.go", ChangeKind: "M", Added: 1}}
			if _, err := app.workspaceMutator().SetMessageChangedFiles(context.Background(), th.ID, "msg-a1", changedFiles); err != nil {
				t.Fatalf("SetMessageChangedFiles: %v", err)
			}
			frameUntil(t, tester, "streamed transcript addition rendered", func() bool {
				cur := app.threadByID(th.ID)
				return len(cur.Messages) == 4 && cur.Messages[1].InlineDiff != nil &&
					len(cur.Messages[1].InlineDiff.Files) == 1
			})
			view = app.threadByID(th.ID)
			if view.Messages[0] != unchangedViewMsg {
				t.Fatal("unchanged message was rebuilt during a single-message update")
			}
			if &view.Messages[0] != &msgSliceBefore[0] {
				t.Fatal("transcript slice was cloned during a single-message update")
			}
			if got := store.message(th.ID, "msg-u1").revision; got != unchangedSCRev {
				t.Fatalf("unchanged message revision moved: %d -> %d", unchangedSCRev, got)
			}
			if got := store.message(th.ID, "msg-a1").revision; got == changedSCRev {
				t.Fatal("changed message revision did not advance")
			}
			// Sidecar-owned ephemeral state survives the canonical update.
			assistant = view.Messages[1]
			msg2SC = store.message(th.ID, "msg-a1")
			if !assistant.WorkOpen || !assistant.Tools.Open || !msg2SC.WorkOpen || !msg2SC.ToolsOpen {
				t.Fatalf("ephemeral flags lost after stream update: view=%+v sidecar=%+v", assistant, msg2SC)
			}
			if msg2SC.mdDisplayOut != firstRender {
				// The cache key still matches the same raw text; a streaming
				// canonical change recomputes only when asked to render it.
				if assistant.mdDisplayIn != "" {
					t.Fatalf("markdown cache unexpectedly reset: %q", assistant.mdDisplayIn)
				}
			}
			if tab.ComposerInput != "draft survives updates" || store.thread(th.ID).ComposerDraft != "draft survives updates" {
				t.Fatalf("draft lost after update: tab=%q sidecar=%q", tab.ComposerInput, store.thread(th.ID).ComposerDraft)
			}
			if tab.chatScroll() != scroll || store.thread(th.ID).ChatScroll != scroll {
				t.Fatal("scroll state replaced after update")
			}
			if got := scroll.Y(); got != scrollY {
				t.Fatalf("scroll position changed after update: %v -> %v", scrollY, got)
			}
			if got := store.thread(th.ID).revision; got == 0 {
				t.Fatal("thread sidecar revision not recorded")
			}
			// Unrelated thread and its message sidecar were not rebuilt.
			if app.threadByID(second.ID) != otherView || app.threadByID(second.ID).Messages[0] != otherMsg {
				t.Fatal("unrelated thread view was rebuilt during another thread's update")
			}
			if store.message(second.ID, "other-1").revision != otherRev || store.thread(second.ID).revision != otherThreadRev {
				t.Fatal("unrelated thread/message sidecar revisions moved")
			}
		})
	}
}

func TestChatStreamingKeepsDraftScrollAndRunningPointerInSidecars(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	runner := newDesktopEngineRunner()
	app.Runner = runner

	th := seedSidecarChatThread(t, app, "th-stream")
	other := seedSidecarChatThread(t, app, "th-idle",
		core.Message{ID: "idle-1", Role: "user", Text: "Idle prompt"},
		core.Message{ID: "idle-2", Role: "assistant", Text: "Idle answer"},
	)
	app.selectThread(other.ID)
	frameUntil(t, tester, "idle thread rendered", func() bool { return tester.HasText("Idle answer") })
	idleView := app.threadByID(other.ID)
	idleMsg := idleView.Messages[0]
	idleRev := app.sidecarStore().message(other.ID, "idle-1").revision

	app.selectThread(th.ID)
	frameUntil(t, tester, "stream thread rendered", func() bool { return app.activeTab().ThreadID == th.ID })
	tab := app.activeTab()
	tab.ComposerInput = "Hello stream"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)

	frameUntil(t, tester, "streaming placeholder created", func() bool {
		cur := app.threadByID(th.ID)
		return len(cur.Messages) == 2 && cur.Messages[1].ThinkingLive
	})
	view := app.threadByID(th.ID)
	assistantID := view.Messages[1].ID
	if got := app.sidecarStore().thread(th.ID).RunningMessageID; got != assistantID {
		t.Fatalf("running message sidecar pointer = %q, want %q", got, assistantID)
	}

	// A draft typed while the turn streams survives every canonical delta.
	tab.ComposerInput = "next draft"
	app.Sync()
	tester.Frame()
	scroll := tab.chatScroll()
	scrollY := scroll.Y()

	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "Partial streamed reply"})
	frameUntil(t, tester, "stream delta rendered", func() bool {
		cur := app.threadByID(th.ID)
		return len(cur.Messages) == 2 && cur.Messages[1].Text == "Partial streamed reply" &&
			tester.HasText("Partial streamed reply")
	})
	if tab.ComposerInput != "next draft" || app.sidecarStore().thread(th.ID).ComposerDraft != "next draft" {
		t.Fatalf("composer draft lost during stream: tab=%q sidecar=%q", tab.ComposerInput, app.sidecarStore().thread(th.ID).ComposerDraft)
	}
	if tab.chatScroll() != scroll || tab.chatScroll().Y() != scrollY {
		t.Fatal("scroll state changed during streaming delta")
	}
	if got := app.sidecarStore().thread(th.ID).RunningMessageID; got != assistantID {
		t.Fatalf("running message pointer = %q during stream", got)
	}
	// The idle thread/message sidecar stayed untouched.
	if app.threadByID(other.ID) != idleView || app.threadByID(other.ID).Messages[0] != idleMsg {
		t.Fatal("idle thread rebuilt while another thread streamed")
	}
	if app.sidecarStore().message(other.ID, "idle-1").revision != idleRev {
		t.Fatal("idle message revision moved while another thread streamed")
	}

	turn.finish()
	frameUntil(t, tester, "stream finished", func() bool {
		cur := app.threadByID(th.ID)
		return cur.Status == StatusReady && len(cur.Messages) == 2 && !cur.Messages[1].ThinkingLive
	})
	if got := app.sidecarStore().thread(th.ID).RunningMessageID; got != "" {
		t.Fatalf("running message pointer not cleared after finish: %q", got)
	}
}

func TestChatConcurrentThreadUpdatesKeepSidecarStateIndependent(t *testing.T) {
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

			thA := seedSidecarChatThread(t, app, "th-concurrent-a",
				core.Message{ID: "a-u1", Role: "user", Text: "Prompt A"},
				core.Message{ID: "a-a1", Role: "assistant", Text: "Reply A"},
			)
			thB := seedSidecarChatThread(t, app, "th-concurrent-b",
				core.Message{ID: "b-u1", Role: "user", Text: "Prompt B"},
				core.Message{ID: "b-a1", Role: "assistant", Text: "Reply B"},
			)
			app.selectThread(thA.ID)
			frameUntil(t, tester, "thread A rendered", func() bool { return tester.HasText("Reply A") })
			revAU := app.sidecarStore().message(thA.ID, "a-u1").revision
			tabA := app.activeTab()
			tabA.ComposerInput = "first A"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tabA)
			turnA := nextDesktopEngineTurn(t, tester, runner)

			app.selectThread(thB.ID)
			frameUntil(t, tester, "thread B rendered", func() bool { return tester.HasText("Reply B") })
			revBU := app.sidecarStore().message(thB.ID, "b-u1").revision
			tabB := app.activeTab()
			tabB.ComposerInput = "first B"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tabB)
			turnB := nextDesktopEngineTurn(t, tester, runner)

			frameUntil(t, tester, "both turns started", func() bool {
				return len(app.threadByID(thA.ID).Messages) == 4 && len(app.threadByID(thB.ID).Messages) == 4
			})
			tabA.ComposerInput = "draft A"
			tabB.ComposerInput = "draft B"
			app.Sync()
			tester.Frame()
			scrollA := tabA.chatScroll()
			scrollB := tabB.chatScroll()

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				turnA.emitEvent(agent.Event{Kind: agent.EventText, Text: "concurrent alpha"})
			}()
			go func() {
				defer wg.Done()
				turnB.emitEvent(agent.Event{Kind: agent.EventText, Text: "concurrent beta"})
			}()
			wg.Wait()
			frameUntil(t, tester, "concurrent deltas rendered", func() bool {
				va, vb := app.threadByID(thA.ID), app.threadByID(thB.ID)
				return len(va.Messages) == 4 && len(vb.Messages) == 4 &&
					va.Messages[3].Text == "concurrent alpha" && vb.Messages[3].Text == "concurrent beta"
			})
			if app.sidecarStore().thread(thA.ID).ComposerDraft != "draft A" ||
				app.sidecarStore().thread(thB.ID).ComposerDraft != "draft B" {
				t.Fatal("concurrent updates corrupted thread composer drafts")
			}
			if tabA.ComposerInput != "draft A" || tabB.ComposerInput != "draft B" {
				t.Fatal("concurrent updates corrupted tab composer drafts")
			}
			if tabA.chatScroll() != scrollA || tabB.chatScroll() != scrollB {
				t.Fatal("concurrent updates replaced sidecar scroll state")
			}
			if got := app.sidecarStore().message(thA.ID, "a-u1").revision; got != revAU {
				t.Fatalf("thread A unchanged message revision moved: %d -> %d", revAU, got)
			}
			if got := app.sidecarStore().message(thB.ID, "b-u1").revision; got != revBU {
				t.Fatalf("thread B unchanged message revision moved: %d -> %d", revBU, got)
			}
			if app.sidecarStore().thread(thA.ID).RunningMessageID != app.threadByID(thA.ID).Messages[3].ID ||
				app.sidecarStore().thread(thB.ID).RunningMessageID != app.threadByID(thB.ID).Messages[3].ID {
				t.Fatal("concurrent updates crossed running message pointers")
			}

			wg.Add(2)
			go func() { defer wg.Done(); turnA.finish() }()
			go func() { defer wg.Done(); turnB.finish() }()
			wg.Wait()
			frameUntil(t, tester, "both turns finished", func() bool {
				return app.threadByID(thA.ID).Status == StatusReady && app.threadByID(thB.ID).Status == StatusReady
			})
			if app.sidecarStore().thread(thA.ID).RunningMessageID != "" ||
				app.sidecarStore().thread(thB.ID).RunningMessageID != "" {
				t.Fatal("finished concurrent turns left running message pointers")
			}
			if app.sidecarStore().thread(thA.ID).ComposerDraft != "draft A" ||
				app.sidecarStore().thread(thB.ID).ComposerDraft != "draft B" {
				t.Fatal("completion corrupted sidecar drafts")
			}
		})
	}
}

func TestChatFailedMutationRestoresCommittedCanonicalTranscript(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	runner := newDesktopEngineRunner()
	app.Runner = runner

	th := seedSidecarChatThread(t, app, "th-fail",
		core.Message{ID: "fail-u1", Role: "user", Text: "Committed prompt"},
		core.Message{ID: "fail-a1", Role: "assistant", Text: "Committed reply"},
	)
	app.selectThread(th.ID)
	frameUntil(t, tester, "thread rendered", func() bool { return tester.HasText("Committed reply") })
	tab := app.activeTab()

	// Start a streaming Engine turn so semantic message mutations are rejected
	// by the canonical Engine while the UI attempts a speculative edit.
	tab.ComposerInput = "start turn"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	_ = nextDesktopEngineTurn(t, tester, runner)
	frameUntil(t, tester, "turn started", func() bool {
		cur := app.threadByID(th.ID)
		return len(cur.Messages) == 4 && cur.Messages[3].ThinkingLive
	})
	view := app.threadByID(th.ID)
	app.pendingToast = ""
	app.deleteThreadMessage(view, view.Messages[0])
	tester.Frame()
	if app.pendingToast == "" && !tester.HasText("thread is busy") && !tester.HasText("busy") {
		t.Fatal("failed mutation did not surface feedback")
	}
	if got := app.threadByID(th.ID).Messages[0].Text; got != "Committed prompt" {
		t.Fatalf("failed mutation left speculative transcript text: %q", got)
	}
	canonical, err := app.workspaceReader().ThreadByID(th.ID)
	if err != nil || canonical.Messages[0].Text != "Committed prompt" {
		t.Fatalf("canonical transcript changed: %+v, %v", canonical.Messages, err)
	}
}

func TestChatSidecarsStayOutOfCanonicalPersistence(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = prefsPath
	app.clearDemoData()
	th := seedSidecarChatThread(t, app, "th-persist",
		core.Message{ID: "persist-1", Role: "user", Text: "Prompt"},
		core.Message{ID: "persist-2", Role: "assistant", Text: "Reply"},
	)
	app.selectThread(th.ID)
	frameUntil(t, tester, "persisted thread rendered", func() bool { return tester.HasText("Reply") })
	app.activeTab().ComposerInput = "ephemeral draft"
	if _, err := app.workspaceMutator().SetMessageApprovals(context.Background(), th.ID, "persist-2", []config.SavedApproval{
		{ToolID: "tool-1", Headline: "Approve synthetic", Decision: "approved"},
	}); err != nil {
		t.Fatalf("SetMessageApprovals: %v", err)
	}
	app.Sync()
	tester.Frame()
	app.sidecarStore().message(th.ID, "persist-2").WorkOpen = true
	app.savePreferences()

	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if len(loaded.Threads) != 1 || len(loaded.Threads[0].Messages) != 2 {
		t.Fatalf("persisted threads = %+v", loaded.Threads)
	}
	if len(loaded.Threads[0].Messages[1].Approvals) != 1 || loaded.Threads[0].Messages[1].Approvals[0].Headline != "Approve synthetic" {
		t.Fatalf("canonical update not persisted: %+v", loaded.Threads[0].Messages)
	}
	raw, err := config.LoadThreadMessages(prefsPath, th.ID)
	if err != nil {
		t.Fatalf("config.LoadThreadMessages: %v", err)
	}
	for _, saved := range raw {
		if strings.Contains(saved.Text, "ephemeral draft") || strings.Contains(saved.Text, "persist-2") {
			t.Fatalf("ephemeral sidecar state leaked into persisted transcript: %+v", saved)
		}
	}
	app.Close()
}
