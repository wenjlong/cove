package coveui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/core"

	"github.com/egoist/mygo/ui"
)

func TestSidecarOwnsTerminalTUIAndDiffStateAcrossUpdates(t *testing.T) {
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

			th := seedSidecarChatThread(t, app, "th-ephemeral",
				core.Message{ID: "msg-u1", Role: "user", Text: "Initial prompt"},
				core.Message{ID: "msg-a1", Role: "assistant", Text: "Initial reply", WorkDuration: "2s"},
			)
			app.selectThread(th.ID)
			frameUntil(t, tester, "thread rendered", func() bool { return tester.HasText("Initial reply") })

			view := app.threadByID(th.ID)
			editFile := newDiffFile("sample.go", "sample.go", "M", "old\n", "new\n")
			editFile.PanelDiff.SetScrollY(3)
			view.Files = []*DiffFile{editFile}
			if view.diffScroll == nil {
				view.diffScroll = ui.NewScrollState()
			}
			view.tuiUsed = true
			view.tuiStartedAt = time.Now()
			view.AgentTermCmd = "claude --resume"
			view.agentTermToken = "tok-1"
			view.appendTerminalLog("terminal line one")
			startCancelled, syncCancelled := false, false
			view.cancelTUIStart = func() { startCancelled = true }
			view.cancelTUISync = func() { syncCancelled = true }
			app.Sync()
			tester.Frame()

			store := app.sidecarStore()
			sc := store.thread(th.ID)
			if sc == nil || len(sc.Files) != 1 || sc.Files[0] != editFile || sc.Files[0].PanelDiff != editFile.PanelDiff {
				t.Fatalf("diff editor buffer not owned by thread sidecar: %+v", sc)
			}
			if sc.diffScroll == nil || sc.diffScroll != view.diffScroll {
				t.Fatal("diff list scroll state not owned by thread sidecar")
			}
			if !sc.tuiUsed || sc.AgentTermCmd != "claude --resume" || sc.agentTermToken != "tok-1" {
				t.Fatalf("TUI capture flags not owned by thread sidecar: %+v", sc)
			}
			if len(sc.TerminalLogs) != 1 || sc.TerminalLogs[0] != "terminal line one" {
				t.Fatalf("terminal logs not owned by thread sidecar: %+v", sc.TerminalLogs)
			}
			if sc.cancelTUIStart == nil || sc.cancelTUISync == nil {
				t.Fatal("TUI cancellation state not owned by thread sidecar")
			}
			sc.cancelTUIStart()
			sc.cancelTUISync()
			if !startCancelled || !syncCancelled {
				t.Fatal("sidecar TUI cancellation funcs were not the view's cancellation state")
			}

			// A canonical transcript update must not reset the sidecar-owned
			// terminal, TUI, or diff editor state, nor replace the view objects.
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil {
				t.Fatalf("ThreadByID: %v", err)
			}
			next := append([]core.Message(nil), canonical.Messages...)
			for i := range next {
				if next[i].ID == "msg-a1" {
					next[i].Text = "Updated streamed reply"
				}
			}
			if err := app.workspaceMutator().ReplaceThreadTranscript(th.ID, next); err != nil {
				t.Fatalf("ReplaceThreadTranscript: %v", err)
			}
			frameUntil(t, tester, "updated reply rendered", func() bool { return tester.HasText("Updated streamed reply") })

			view = app.threadByID(th.ID)
			if len(view.Files) != 1 || view.Files[0] != editFile || editFile.PanelDiff.ScrollY() != 3 {
				t.Fatalf("diff editor buffer lost after canonical update: %+v", view.Files)
			}
			if len(sc.TerminalLogs) != 1 || sc.TerminalLogs[0] != "terminal line one" || !sc.tuiUsed ||
				sc.AgentTermCmd != "claude --resume" || sc.cancelTUIStart == nil || sc.cancelTUISync == nil {
				t.Fatalf("ephemeral terminal/TUI state lost after canonical update: %+v", sc)
			}

			// Sidecar changes converge back onto the rendered view.
			sc.tuiUsed = false
			sc.AgentTermCmd = "from sidecar"
			sc.TerminalLogs = append(sc.TerminalLogs, "sidecar line")
			view = app.threadByID(th.ID)
			if view.tuiUsed || view.AgentTermCmd != "from sidecar" || len(view.TerminalLogs) != 2 {
				t.Fatalf("sidecar ephemeral state did not project onto thread view: %+v", view)
			}
			app.Sync()
			tester.Frame()
		})
	}
}

func TestSidecarOwnsWorklogStateAndRichRenderingCaches(t *testing.T) {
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

			th := seedSidecarChatThread(t, app, "th-render",
				core.Message{ID: "msg-r1", Role: "user", Text: "Do work"},
				core.Message{
					ID: "msg-r2", Role: "assistant", Text: "See [docs](https://example.com)", WorkDuration: "2s",
					Tools: []core.ToolCall{{ID: "tool-r1", Kind: "command", Label: "Run tests", Output: "ok"}},
				},
			)
			app.selectThread(th.ID)
			frameUntil(t, tester, "worklog rendered", func() bool {
				return tester.HasText("Do work") && app.threadByID(th.ID).Messages[1].WorkDuration == "2s"
			})

			view := app.threadByID(th.ID)
			assistant := view.Messages[1]
			assistant.WorkOpen = true
			assistant.Tools.Open = true
			assistant.Tools.Items[0].Open = true
			raw := "See [docs](https://example.com)"
			rendered := assistant.formatDisplayMarkdown(raw, th.WorktreePath, false)
			disp := app.resolveToolDisplay(assistant.Tools.Items[0])
			if disp.AccessibleLabel == "" {
				t.Fatal("tool display resolution returned empty label")
			}
			app.Sync()
			tester.Frame()

			msgSC := app.sidecarStore().message(th.ID, "msg-r2")
			if msgSC == nil || !msgSC.WorkOpen || !msgSC.ToolsOpen {
				t.Fatalf("expanded work-log state not owned by message sidecar: %+v", msgSC)
			}
			if msgSC.mdDisplayIn != raw || msgSC.mdDisplayOut != rendered {
				t.Fatalf("markdown rendering cache not owned by message sidecar: %+v", msgSC)
			}
			entry, ok := msgSC.toolDisplay("tool-r1")
			if !ok || entry.display.AccessibleLabel != disp.AccessibleLabel {
				t.Fatalf("tool rendering cache not owned by message sidecar: %+v", entry)
			}

			// A streaming/canonical update keeps the expanded worklog and caches.
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil {
				t.Fatalf("ThreadByID: %v", err)
			}
			next := append([]core.Message(nil), canonical.Messages...)
			for i := range next {
				if next[i].ID == "msg-r2" {
					next[i].Text += " and more"
				}
			}
			if err := app.workspaceMutator().ReplaceThreadTranscript(th.ID, next); err != nil {
				t.Fatalf("ReplaceThreadTranscript: %v", err)
			}
			frameUntil(t, tester, "updated assistant rendered", func() bool {
				return strings.Contains(app.threadByID(th.ID).Messages[1].Text, "and more")
			})
			view = app.threadByID(th.ID)
			assistant = view.Messages[1]
			if !assistant.WorkOpen || !assistant.Tools.Open || !assistant.Tools.Items[0].Open {
				t.Fatalf("expanded work-log state lost after update: %+v", assistant)
			}
			if msgSC.WorkOpen != true || !assistant.Tools.Open || msgSC.mdDisplayIn == "" || msgSC.mdDisplayOut == "" {
				t.Fatalf("message sidecar work-log/cache state reset after update: %+v", msgSC)
			}
			if msgSC.mdDisplayIn != assistant.Text {
				t.Fatalf("markdown cache did not track updated canonical text: %q vs %q", msgSC.mdDisplayIn, assistant.Text)
			}
			if _, ok := msgSC.toolDisplay("tool-r1"); !ok {
				t.Fatal("tool rendering cache pruned unexpectedly after update")
			}
		})
	}
}

func TestSidecarDeletionReconcilesTerminalsAndPrunesState(t *testing.T) {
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
			ws := app.workspaceMutator()
			ctx := context.Background()

			repo := seedThreadWorkspaceRepo(t, app, "repo-sidecar-"+tc.name, "Sidecar Repo")
			th := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-sidecar-del-" + tc.name, RepoID: repo.ID, RepoName: repo.Name,
				Title: "Ephemeral thread", Branch: "feat/ephemeral",
				WorktreePath: filepath.Join(repo.Path, "ephemeral"), Workspace: "worktree", Status: "ready",
				Provider: "claude",
				Messages: []core.Message{
					{ID: "msg-keep", Role: "user", Text: "Keep me"},
					{ID: "msg-drop", Role: "assistant", Text: "Drop me", WorkDuration: "1s"},
				},
			})
			app.selectThread(th.ID)
			frameUntil(t, tester, "thread rendered", func() bool { return tester.HasText("Drop me") })

			store := app.sidecarStore()
			sc := store.thread(th.ID)
			startCancelled, syncCancelled := 0, 0
			sc.cancelTUIStart = func() { startCancelled++ }
			sc.cancelTUISync = func() { syncCancelled++ }
			sc.tuiUsed = true
			sc.TerminalLogs = []string{"ephemeral log"}
			sc.Files = []*DiffFile{newDiffFile("ephemeral.go", "ephemeral.go", "M", "a\n", "b\n")}
			sc.PreviewFile = newDiffFile("preview.go", "preview.go", "", "preview", "preview")
			app.setPreviewFile(th.ID, sc.PreviewFile)
			msgSC := store.message(th.ID, "msg-drop")
			msgSC.WorkOpen = true
			msgSC.ComposerDraft = "ephemeral draft"
			msgSC.InlineDiff = &InlineDiffBlock{Files: []*DiffFile{newDiffFile("msg.go", "msg.go", "M", "x\n", "y\n")}}
			keepSC := store.message(th.ID, "msg-keep")
			keepSC.ComposerDraft = "keep draft"
			tester.Frame()

			// Message deletion is driven by transcript reconciliation and prunes
			// only the vanished message sidecar.
			if _, err := ws.DeleteMessage(ctx, th.ID, "msg-drop"); err != nil {
				t.Fatalf("DeleteMessage: %v", err)
			}
			frameUntil(t, tester, "deleted message sidecar pruned", func() bool {
				_, gone := store.messages[th.ID]["msg-drop"]
				return gone && store.messages[th.ID]["msg-keep"] != nil
			})
			if got := store.message(th.ID, "msg-keep").ComposerDraft; got != "keep draft" {
				t.Fatalf("surviving message sidecar draft = %q", got)
			}

			// Thread deletion reconciles the index, calls TUI cancellation
			// state, clears associated terminals, and prunes all sidecars.
			if err := ws.DeleteThread(ctx, th.ID, false, false); err != nil {
				t.Fatalf("DeleteThread: %v", err)
			}
			frameUntil(t, tester, "deleted thread sidecar pruned", func() bool {
				_, threadGone := store.threads[th.ID]
				_, msgsGone := store.messages[th.ID]
				return threadGone == false && msgsGone == false && startCancelled == 1 && syncCancelled == 1
			})
			if sc.Term != nil || sc.AgentTerm != nil || sc.cancelTUIStart != nil || sc.cancelTUISync != nil {
				t.Fatalf("deleted thread sidecar retained terminal/cancellation state: %+v", sc)
			}
			if app.PreviewThreadID == th.ID || app.activePreviewFile() != nil {
				t.Fatal("deleted thread preview buffer was not cleared")
			}

			// Repository deletion prunes associated thread sidecars in the same
			// index-driven reconciliation pass.
			repo2 := seedThreadWorkspaceRepo(t, app, "repo-sidecar-rm-"+tc.name, "Removed Repo")
			th2 := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-sidecar-repo-" + tc.name, RepoID: repo2.ID, RepoName: repo2.Name,
				Title: "Repo thread", Branch: "feat/repo", WorktreePath: filepath.Join(repo2.Path, "wt"),
				Workspace: "worktree", Status: "ready", Provider: "claude",
				Messages: []core.Message{{ID: "msg-repo", Role: "user", Text: "Repo prompt"}},
			})
			app.selectThread(th2.ID)
			frameUntil(t, tester, "repo thread rendered", func() bool { return tester.HasText("Repo prompt") })
			repoCancelled := 0
			repoSC := store.thread(th2.ID)
			repoSC.cancelTUIStart = func() { repoCancelled++ }
			repoSC.TerminalLogs = []string{"repo log"}
			store.message(th2.ID, "msg-repo").WorkOpen = true
			tester.Frame()

			if err := ws.RemoveRepo(ctx, repo2.ID); err != nil {
				t.Fatalf("RemoveRepo: %v", err)
			}
			frameUntil(t, tester, "repo removal pruned sidecars", func() bool {
				_, repoGone := store.repos[repo2.ID]
				_, thGone := store.threads[th2.ID]
				_, msgGone := store.messages[th2.ID]
				return !repoGone && !thGone && !msgGone && repoCancelled == 1
			})
		})
	}
}

func TestSidecarEphemeralStateIsNeverPersistedOrSnapshotted(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = prefsPath
	app.clearDemoData()
	th := seedSidecarChatThread(t, app, "th-no-persist",
		core.Message{ID: "msg-np1", Role: "user", Text: "Prompt"},
		core.Message{ID: "msg-np2", Role: "assistant", Text: "Reply", WorkDuration: "1s"},
	)
	app.selectThread(th.ID)
	frameUntil(t, tester, "thread rendered", func() bool { return tester.HasText("Reply") })

	sc := app.sidecarStore().thread(th.ID)
	sc.tuiUsed = true
	sc.AgentTermCmd = "secret-terminal-command"
	sc.TerminalLogs = []string{"secret-terminal-log"}
	sc.Files = []*DiffFile{newDiffFile("secret.go", "secret.go", "M", "secret-old\n", "secret-new\n")}
	msgSC := app.sidecarStore().message(th.ID, "msg-np2")
	msgSC.WorkOpen = true
	msgSC.ComposerDraft = "secret-draft"
	msgSC.InlineDiff = &InlineDiffBlock{Files: []*DiffFile{newDiffFile("secret-inline.go", "secret-inline.go", "M", "a\n", "b\n")}}
	msgSC.mdDisplayIn = "secret-md"
	msgSC.mdDisplayOut = "secret-md-out"
	app.activeTab().ComposerInput = "secret-composer"
	app.Sync()
	tester.Frame()
	app.savePreferences()

	raw, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatalf("ReadFile prefs: %v", err)
	}
	for _, leaked := range []string{
		"secret-terminal-command", "secret-terminal-log", "secret-draft",
		"secret-composer", "secret-md-out", "secret-inline.go", "secret-old",
	} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("ephemeral sidecar state %q leaked into preferences: %s", leaked, raw)
		}
	}
	if app.Engine != nil {
		snap := app.Engine.Snapshot()
		for _, thread := range snap.Threads {
			if thread.ID != th.ID {
				continue
			}
			snapText := thread.Title + " " + thread.Branch + " " + thread.Snippet
			for _, leaked := range []string{"secret-terminal-command", "secret-draft", "secret-md-out"} {
				if strings.Contains(snapText, leaked) {
					t.Fatalf("ephemeral sidecar state %q leaked into Engine snapshot: %+v", leaked, snapText)
				}
			}
		}
	}
	app.Close()
}
