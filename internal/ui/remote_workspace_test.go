package coveui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/remote"
	"github.com/egoist/mygo/ui"
)

func TestRemoteWorkspace(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			app, tester := newHeadlessApp(locale != "en", locale)
			remoteMode := false
			app.OnRemoteModeChanged = func(active bool) { remoteMode = active }
			local := app.activeThread()
			id := local.ID // Host IDs can overlap with local threads.
			before := len(local.Messages)
			mux := http.NewServeMux()
			var sent, streams atomic.Int32
			var committed, pr, registered, created atomic.Bool
			th := core.Thread{ID: id, RepoID: "r1", RepoName: "Example", Title: "Remote sample", Branch: "feat/sample", Provider: "codex", Model: "Example", Status: "ready"}
			mux.HandleFunc("POST /api/v1/pair", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"host":{"name":"Mock desktop"},"token":"synthetic"}`)
			})
			mux.HandleFunc("GET /api/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
				snap := core.Snapshot{Host: core.HostInfo{Name: "Mock desktop"}, Threads: []core.Thread{th}, Repos: []core.Repo{{ID: "r1", Name: "Example", BaseBranch: "main"}}, Agents: []core.AgentInfo{{ID: "codex", Name: "Synthetic", Enabled: true, Installed: true}}, EventSeq: 7}
				if registered.Load() {
					snap.Repos = append(snap.Repos, core.Repo{ID: "r2", Name: "Sample", Path: "/sample"})
				}
				if created.Load() {
					snap.Threads = append(snap.Threads, core.Thread{ID: "new", Title: "Sample thread"})
				}
				json.NewEncoder(w).Encode(snap)
			})
			mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
				if streams.Add(1) == 1 {
					return
				}
				fmt.Fprint(w, ": connected\n\n")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			})
			mux.HandleFunc("GET /api/v1/threads/"+id, func(w http.ResponseWriter, r *http.Request) {
				detail := th
				detail.Messages = []core.Message{{ID: "user", Role: "user", Text: "Review the sample project"}, {ID: "reply", Role: "assistant", Text: "The sample is ready for review."}}
				json.NewEncoder(w).Encode(detail)
			})
			mux.HandleFunc("POST /api/v1/threads/"+id+"/messages", func(w http.ResponseWriter, r *http.Request) {
				var msg core.SendMessageInput
				if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Text != "follow up" || r.Header.Get("Authorization") != "Bearer synthetic" {
					t.Error("wrong remote request")
				}
				sent.Add(1)
				fmt.Fprint(w, "{}")
			})
			mux.HandleFunc("GET /api/v1/threads/"+id+"/diff", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"files":[{"path":"sample.go","added":1,"lines":[{"kind":"addition","text":"var example = true"}]}]}`)
			})
			mux.HandleFunc("POST /api/v1/threads/"+id+"/git/{action}", func(w http.ResponseWriter, req *http.Request) {
				var in map[string]string
				json.NewDecoder(req.Body).Decode(&in)
				if req.PathValue("action") == "commit" {
					committed.Store(in["message"] == "Example change")
				} else if req.PathValue("action") == "pr" {
					pr.Store(in["title"] == "Example change")
				}
				fmt.Fprint(w, `{"url":"https://example.test/sample"}`)
			})
			mux.HandleFunc("POST /api/v1/repos", func(w http.ResponseWriter, req *http.Request) {
				var in core.Repo
				json.NewDecoder(req.Body).Decode(&in)
				registered.Store(in.Path == "/sample")
				fmt.Fprint(w, `{"id":"r2","path":"/sample","name":"Sample"}`)
			})
			mux.HandleFunc("POST /api/v1/threads", func(w http.ResponseWriter, req *http.Request) {
				var in core.CreateThreadInput
				json.NewDecoder(req.Body).Decode(&in)
				created.Store(in.RepoName == "r2" && in.WorkspaceMode == "worktree" && in.Prompt == "Do sample" && in.Provider == "codex")
				fmt.Fprint(w, `{"id":"new","title":"Sample thread"}`)
			})
			mux.HandleFunc("GET /api/v1/threads/new", func(w http.ResponseWriter, req *http.Request) { fmt.Fprint(w, `{"id":"new","title":"Sample thread"}`) })
			server := httptest.NewServer(mux)
			defer server.Close()
			defer app.Close()
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			shot := func(name string) {
				tester.Advance(300 * time.Millisecond)
				if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "remote-"+name+"-"+locale+".png"), tester.Image())
				}
			}
			click(app.t("settings.title"))
			click(app.t("settings.nav.remote"))
			shot("devices")
			click(app.t("hosts.add"))
			shot("hosts")
			app.hosts.address.Set(server.URL)
			app.hosts.code.Set("TESTCODE")
			tester.Frame()
			click(app.t("hosts.pair"))
			frameUntil(t, tester, "remote thread and stream reconnection", func() bool {
				r := app.remoteWorkspace()
				return r != nil && r.online && streams.Load() >= 2 && r.details[id] != nil
			})
			r := app.remoteWorkspace()
			localTab := app.Panes[0].Tabs[0]
			tester.Key(ui.Ctrl, ui.KeyBackquote)
			tester.Key(ui.Cmd, ui.KeyK)
			if !remoteMode || app.CommandPalette.Open || localTab.ShowTray || !app.activeTab().ShowTray {
				t.Fatal("remote shortcuts leaked locally or failed to open remote terminal tray")
			}
			tester.Key(ui.Ctrl, ui.KeyBackquote) // close remote terminal tray before diff layout assertions
			r.draft(id).Set("follow up")
			tester.Frame()
			click(app.t("chat.send"))
			frameUntil(t, tester, "send", func() bool { return sent.Load() == 1 && r.draft(id).Peek() == "" })
			tester.Key(ui.Cmd, ui.KeyD)
			frameUntil(t, tester, "diff", func() bool { return len(r.files) == 1 })
			shot("chat")
			tester.Resize(880, 580)
			shot("narrow")
			send, sentOK := tester.Find(app.t("chat.send"))
			diff, diffOK := tester.Find(app.t("diff.unified"))
			if !sentOK || !diffOK || send.X+send.W > diff.X {
				t.Errorf("composer overlaps inspector: send %v, diff %v", send, diff)
			}
			tester.Resize(1320, 840)
			tester.Frame()
			// Local-only IDE launch remains disabled on remote threads.
			if node, ok := tester.AccessNamed(app.t("header.ide")); !ok || !node.Disabled {
				t.Errorf("expected disabled control header.ide")
			}
			// Newly enabled Phase 3/4 remote controls must be interactive.
			for _, key := range []string{"agents.title", "inbox.title", "quota.shortcut", "chat.attachFiles", "chat.modeTUI", "chat.terminal", "review.add", "diff.deleteWorktree"} {
				node, ok := tester.AccessNamed(app.t(key))
				if !ok || node.Disabled {
					t.Errorf("expected enabled remote control %s (ok=%v disabled=%v)", key, ok, node.Disabled)
				}
			}
			for _, key := range []string{"settings.title", "sidebar.filterAll", "sidebar.filterRunning", "tab.toggleLangLabel", "tab.toggleThemeLabel"} {
				if _, ok := tester.Find(app.t(key)); !ok {
					t.Errorf("missing workspace control %s", key)
				}
			}
			for _, action := range []struct {
				button, field string
				received      *atomic.Bool
			}{{"diff.commitPush", "commit.placeholder", &committed}, {"hosts.pr", "hosts.prTitle", &pr}} {
				click(app.t(action.button))
				tester.Advance(300 * time.Millisecond)
				if err := tester.Focus(app.t(action.field)); err != nil {
					t.Fatal(err)
				}
				tester.Type("Example change")
				click(app.t(action.button))
				frameUntil(t, tester, "git action", func() bool { return action.received.Load() && !r.busy && !r.loadingDiff })
				tester.Advance(300 * time.Millisecond)
			}
			tester.Key(ui.Cmd, ui.KeyD)
			row, ok := tester.Find("Remote sample")
			if !ok {
				t.Fatal("remote sidebar row missing")
			}
			// Sample the row's trailing padding, away from text and icons.
			x, y := int(row.X+row.W-6), int(row.Center().Y)
			selected := tester.Image().At(x, y)
			tester.Key(ui.Cmd, ui.KeyT)
			tester.Advance(6 * time.Second)
			shot("new")
			if node, ok := tester.AccessNamed(app.t("blank.modeExistingWorktree")); !ok || node.Disabled {
				t.Error("existing worktree should be enabled on remote host")
			}
			click(app.t("sidebar.filterRunning"))
			if r.filter.Peek() != 2 {
				t.Error("remote status filter not applied")
			}
			click(app.t("sidebar.filterAll"))
			tester.Frame()
			if cur := app.activeTab(); cur == nil || cur.HostURL != server.URL || cur.ThreadID != "" {
				t.Fatal("new tab was not opened as a remote blank tab")
			}
			if tester.Image().At(x, y) == selected {
				t.Fatal("previous thread still highlighted in the sidebar")
			}
			click(app.t("sidebar.addRepo"))
			tester.Advance(300 * time.Millisecond)
			if err := tester.Focus(app.t("hosts.path")); err != nil {
				t.Fatal(err)
			}
			tester.Type("/sample")
			click(app.t("blank.addRepoCTA"))
			frameUntil(t, tester, "add remote repo", func() bool { return registered.Load() && len(r.snapshot.Repos) == 2 })
			tester.Advance(300 * time.Millisecond)
			r.draft("").Set("Do sample")
			tester.Frame()
			click(app.t("blank.startShort"))
			frameUntil(t, tester, "create worktree", func() bool { return created.Load() && r.active == "new" && len(r.snapshot.Threads) == 2 })
			tester.Key(ui.Cmd, ui.KeyBackslash)
			tester.Frame()
			if len(app.Panes) < 2 {
				t.Fatal("remote split did not open")
			}
			shot("split")
			tester.Key(ui.Cmd, ui.KeyBackslash)
			tester.Key(ui.Cmd, ui.KeyT)
			r.draft("").Set("unsent")
			click(app.t("settings.title"))
			shot("sync")
			checkHostSettings := func(disabled bool) {
				t.Helper()
				for _, label := range []string{
					app.tf("settings.toggleOption", map[string]any{"label": app.t("settings.general.mobileSync")}),
					app.t("settings.general.mobileSyncDetect"),
					app.t("settings.remote.customApply"),
					app.t("settings.general.relayTitle"),
				} {
					button, ok := tester.AccessByRole(ui.RoleButton, label)
					if !ok || button.Disabled != disabled {
						t.Errorf("%q present=%v, disabled=%v, want visible with disabled=%v", label, ok, button.Disabled, disabled)
					}
				}
			}
			checkHostSettings(true)
			if err := tester.Focus(app.t("settings.searchPlaceholder")); err != nil {
				t.Fatal(err)
			}
			tester.Type("tailscale")
			tester.Frame()
			if button, ok := tester.AccessByRole(ui.RoleButton, app.t("settings.general.mobileSyncDetect")); !ok || !button.Disabled {
				t.Error("remote search must retain disabled Tailscale settings")
			}
			click(app.t("settings.clearSearch"))
			click(app.t("hosts.local"))
			if remoteMode || app.remoteWorkspace() != nil || app.activeThread() != local || len(local.Messages) != before {
				t.Fatal("local workspace changed")
			}
			click(app.t("settings.title"))
			checkHostSettings(false)
			click("Mock desktop")
			if app.remoteWorkspace() != r || r.draft("").Peek() != "unsent" {
				t.Fatal("lost remote draft")
			}
		})
	}
}

func TestRemoteWriteGuard(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	app.switchHost(remote.Host{URL: "http://127.0.0.1:0", Name: "Test"})
	r := app.remoteWorkspace()
	called := make(chan bool, 1)
	r.write(func(context.Context) error { called <- true; return nil }, nil)
	if r.busy || len(called) > 0 {
		t.Fatal("offline write was accepted")
	}
}

func TestRemoteActionsAndRevocation(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	mux := http.NewServeMux()
	var approved, answered, promoted atomic.Bool
	events := make(chan string, 1)
	mux.HandleFunc("GET /api/v1/snapshot", func(w http.ResponseWriter, req *http.Request) {
		snap := core.Snapshot{Threads: []core.Thread{{ID: "chat", Title: "First"}, {ID: "other", Title: "Second"}}}
		if !approved.Load() {
			snap.Approvals = []core.Approval{{ID: "gate", ThreadID: "chat", ToolName: "Example", Command: "check"}}
		}
		json.NewEncoder(w).Encode(snap)
	})
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, ": connected\n\n")
		w.(http.Flusher).Flush()
		for {
			select {
			case <-req.Context().Done():
				return
			case kind := <-events:
				fmt.Fprintf(w, "event: %s\ndata: {}\n\n", kind)
				w.(http.Flusher).Flush()
			}
		}
	})
	mux.HandleFunc("GET /api/v1/threads/{id}", func(w http.ResponseWriter, req *http.Request) {
		th := core.Thread{ID: req.PathValue("id"), Status: "waiting", CanManageQueue: true}
		if th.ID == "chat" {
			if !promoted.Load() {
				th.QueuedMessages = []core.Message{{ID: "item", Text: "Try sample"}}
			}
			if !answered.Load() {
				th.Messages = []core.Message{{ID: "prompt", Role: "assistant", Questions: []core.Questionnaire{{ID: "choice", Items: []agent.QuestionItem{{Prompt: "Choose a sample", Required: true, Options: []agent.QuestionOption{{Number: 1, Label: "Option A"}}}}}}}}
			}
		}
		json.NewEncoder(w).Encode(th)
	})
	mux.HandleFunc("POST /api/v1/approvals/gate", func(w http.ResponseWriter, req *http.Request) {
		var choice struct{ Decision string }
		json.NewDecoder(req.Body).Decode(&choice)
		approved.Store(choice.Decision == "approved")
	})
	mux.HandleFunc("POST /api/v1/threads/chat/questions/choice", func(w http.ResponseWriter, req *http.Request) {
		var in core.AnswerQuestionInput
		json.NewDecoder(req.Body).Decode(&in)
		answered.Store(len(in.Answers) == 1 && slices.Equal(in.Answers[0].Selected, []int{0}))
	})
	mux.HandleFunc("POST /api/v1/threads/chat/queue/item/promote", func(w http.ResponseWriter, req *http.Request) { promoted.Store(true) })
	mux.HandleFunc("POST /api/v1/threads/chat/messages", func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer a.Close()
	a.switchHost(remote.Host{Name: "Test", URL: srv.URL, Token: "fake"})
	r := a.remoteWorkspace()
	frameUntil(t, tester, "ready", func() bool { return r.details["chat"] != nil })
	click := func(s string) {
		t.Helper()
		if err := tester.Click(s); err != nil {
			t.Fatal(err)
		}
	}
	click(a.t("chat.approve"))
	frameUntil(t, tester, "approval", func() bool { return approved.Load() && len(r.snapshot.Approvals) == 0 })
	click("1. Option A")
	click(a.t("chat.questionSubmit"))
	frameUntil(t, tester, "answer", func() bool { return answered.Load() && len(r.details["chat"].Messages) == 0 })
	click(a.t("chat.queuePromote"))
	frameUntil(t, tester, "queue", func() bool { return promoted.Load() && len(r.details["chat"].QueuedMessages) == 0 })
	tester.Key(ui.Cmd, ui.KeyBackslash)
	frameUntil(t, tester, "split", func() bool { return len(a.Panes) > 1 && r.details["other"] != nil })
	previous := r.details["other"]
	events <- "message.delta"
	frameUntil(t, tester, "SSE", func() bool { return r.details["other"] != previous })
	r.draft("chat").Set("not acknowledged")
	r.send("chat")
	frameUntil(t, tester, "revocation", func() bool { return !r.busy })
	if r.writable() || r.draft("chat").Peek() == "" {
		t.Fatal("revoked credentials still active or draft discarded")
	}
}

func TestRemoteNewThreadSelection(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	a.switchHost(remote.Host{URL: "http://127.0.0.1:0", Name: "Test"})
	r := a.remoteWorkspace()
	r.applySnapshot(core.Snapshot{
		Repos:  []core.Repo{{ID: "one", Name: "Same", Path: "/one"}, {ID: "two", Name: "Same", Path: "/two"}},
		Agents: []core.AgentInfo{{ID: "agent-a", Installed: true, Enabled: true, Models: []core.ModelOption{{ID: "model-a"}}}, {ID: "agent-b", Installed: true, Enabled: true}},
	})
	tester.Frame()
	r.model.Set("model-a")
	r.branch.Set("sample")
	tester.Frame()
	r.repo.Set("/two")
	r.provider.Set("agent-b")
	tester.Frame()
	in, ok := r.creation()
	if !ok || in.ModelID != nil || in.BaseBranch != "" || in.RepoName != "two" || in.WorkspaceMode != "worktree" {
		t.Fatalf("stale selection %+v", in)
	}
}

func TestRemoteCreationFocusDuringUpdates(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	a.switchHost(remote.Host{URL: "http://127.0.0.1:0", Name: "Test"})
	r := a.remoteWorkspace()
	snap := core.Snapshot{Repos: []core.Repo{{ID: "repo", Name: "Example"}}}
	r.applySnapshot(snap)
	tester.Frame()
	if err := tester.Focus(a.t("picker.selectBranch")); err != nil {
		t.Fatal(err)
	}
	tester.Type("sample")
	r.applySnapshot(snap)
	tester.Frame()
	tester.Type("-base")
	if r.branch.Peek() != "sample-base" {
		t.Fatal("lost input focus after an unrelated event", r.branch.Peek())
	}
}

func TestRemoteHostIsolation(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	for _, k := range []string{"settings.title", "settings.nav.remote", "hosts.add"} {
		if err := tester.Click(a.t(k)); err != nil {
			t.Fatal(err)
		}
	}
	if !a.hasBlockingOverlayOpen() {
		t.Error("local approval shortcuts are active behind the host picker")
	}
	tester.Key(0, ui.KeyEscape)
	if a.hosts.open.Peek() {
		t.Error("host picker did not close")
	}
	h := remote.Host{URL: "http://127.0.0.1:0", Name: "First host", Token: "first"}
	a.switchHost(h)
	first := a.remoteWorkspace()
	first.draft("").Set("private draft")
	tester.Frame()
	if _, ok := tester.Find("Divider"); !ok {
		t.Error("missing resizable host sidebar")
	}
	h.Token, h.Name = "second", "Second host"
	a.switchHost(h)
	tester.Frame()
	if r := a.remoteWorkspace(); r == first || r.draft("").Peek() != "" {
		t.Error("re-pairing reused a previous session")
	}
	if _, ok := tester.Find(h.Name); !ok {
		t.Error("host header still bound to the previous session")
	}
}

func TestRemoteLocalUnread(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	host := remote.Host{URL: "http://127.0.0.1:0", Name: "Synthetic host"}
	th := a.activeThread()
	a.setThreadUnread(th, false)
	a.OpenSettings()
	a.markThreadUnreadAuto(th, false, false)
	a.switchHost(host)
	tester.Frame()
	if !th.Unread {
		t.Error("connecting from settings cleared unread on the hidden local tab")
	}

	a.setThreadUnread(th, false)
	msg := &Message{ID: "synthetic-reply"}
	th.Messages, th.Status = []*Message{msg}, StatusRunning
	a.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
	if !th.Unread || a.threadIsVisible(th.ID) {
		t.Error("local completion treated as visible in a remote workspace")
	}
	tester.SetWindowActive(false)
	tester.Frame()
	tester.SetWindowActive(true)
	tester.Frame()
	a.OpenSettings()
	a.ToggleSettings()
	if !th.Unread {
		t.Error("refocusing the remote workspace or closing settings cleared local unread")
	}

	a.OpenSettings()
	a.switchHost(remote.Host{})
	if th.Unread || !a.threadIsVisible(th.ID) {
		t.Fatal("returning to the visible local tab should clear automatic unread")
	}
	a.setThreadUnread(th, true)
	a.switchHost(host)
	a.switchHost(remote.Host{})
	if !th.Unread {
		t.Fatal("switching devices cleared manual unread")
	}
}

func TestRemoteLocalNotification(t *testing.T) {
	a, tester := newHeadlessApp(true, "en")
	defer a.Close()
	previous, target := a.activeThread(), a.threads()[len(a.threads())-1]
	host := remote.Host{URL: "http://127.0.0.1:0", Name: "Synthetic host"}
	a.switchHost(host)
	r := a.remoteWorkspace()
	r.draft("").Set("unsent")
	previous.Unread, target.Unread = true, true
	a.OpenSettings()
	tester.Frame()
	a.HandleNotificationClick(threadNotificationID("missing-thread", "status"))
	tester.Frame()
	if a.remoteWorkspace() != r || !a.ShowSettings {
		t.Fatal("stale notification interrupted remote work")
	}
	a.HandleNotificationClick(threadNotificationID(target.ID, "status"))
	tester.Frame()
	if a.remoteWorkspace() != nil || a.ShowSettings || a.activeThread() != target || target.Unread {
		t.Fatal("notification did not open the target local thread")
	}
	if !previous.Unread {
		t.Fatal("notification marked the previous tab read")
	}
	// Remote connection stays alive while its cross-host tab remains open,
	// and cleans up cleanly once that remote tab is closed.
	for _, p := range a.Panes {
		for i := len(p.Tabs) - 1; i >= 0; i-- {
			if p.Tabs[i].HostURL == host.URL {
				a.closeTab(p, i)
			}
		}
	}
	if r.ctx.Err() == nil {
		t.Fatal("idle remote connection was not pruned after closing its tabs")
	}
	a.switchHost(host)
	if a.remoteWorkspace() != r || r.draft("").Peek() != "unsent" {
		t.Fatal("local notification discarded the remote draft")
	}
}

func TestRemoteNativeMenuIsolation(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	defer a.Close()
	local := a.activeTab()
	a.switchHost(remote.Host{URL: "http://127.0.0.1:0", Name: "Synthetic host"})
	a.openRemoteTabInPane(a.focusedPane(), remote.Host{URL: "http://127.0.0.1:0", Name: "Synthetic host"}, "two")
	remoteTab := a.activeTab()
	a.ToggleCommandPalette()
	a.ToggleTerminalTray()
	if a.CommandPalette.Open || local.ShowTray || !remoteTab.ShowTray {
		t.Error("remote actions leaked onto local tab")
	}
	a.CloseActiveTab()
	if a.activeTab() == remoteTab || !slices.Contains(a.focusedPane().Tabs, local) {
		t.Error("closing remote tab should preserve local tabs")
	}
}

func TestRemoteDevicesInSettings(t *testing.T) {
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()
	a.hosts.path = filepath.Join(t.TempDir(), "remote-hosts.json")
	devices := []remote.Host{{URL: "http://127.0.0.1:0/one", Name: "First", Token: "one"}, {URL: "http://127.0.0.1:0/two", Name: "Second", Token: "two"}}
	a.saveHosts(devices)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(320 * time.Millisecond)
	}
	click(a.t("settings.title"))
	click(a.t("settings.nav.remote"))
	click("First")
	first := a.remoteWorkspace()
	if first == nil || a.ShowSettings {
		t.Fatal("not connected from settings")
	}
	first.draft("").Set("local draft for first")
	a.remote.server = &http.Server{}
	a.remote.pairingURL = "http://127.0.0.1:8420"
	a.remote.pairingCode = "SAMPLE-CODE"
	a.MobileSyncEnabled = true
	a.RelayEnabled, a.RelaySecret = true, "sample-relay-secret"
	tt.Key(ui.Cmd, ui.KeyComma)
	tt.Frame()
	if !a.ShowSettings || a.SettingsSection != settingsSecRemote {
		t.Fatal("remote settings unreachable")
	}
	qr, ok := tt.AccessByRole(ui.RoleButton, a.t("settings.general.mobileSyncShowQR"))
	if !ok || !qr.Disabled {
		t.Fatal("local pairing actions must stay visible and disabled")
	}
	tt.ClickAt(qr.Bounds.Center())
	tt.Frame()
	if a.MobileQRModalOpen || !a.MobileSyncEnabled || !a.RelayEnabled {
		t.Fatal("remote settings changed local hosting state")
	}
	for _, secret := range []string{a.remote.pairingCode, a.RelaySecret} {
		if _, visible := tt.Find(secret); visible {
			t.Fatal("local credential shown in the remote workspace")
		}
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "remote-devices-paired.png"), tt.Image())
	}
	if err := tt.Focus(a.t("settings.searchPlaceholder")); err != nil {
		t.Fatal(err)
	}
	tt.Type("second")
	tt.Frame()
	click("Second")
	if a.remoteWorkspace() == first || a.remoteWorkspace().draft("").Peek() != "" {
		t.Fatal("host isolation")
	}
	click(a.t("settings.title"))
	click("First")
	if a.remoteWorkspace() != first || first.draft("").Peek() != "local draft for first" {
		t.Fatal("lost draft")
	}
	click(a.t("settings.title"))
	click(a.t("hosts.rename") + " First")
	if err := tt.Focus(a.t("hosts.name")); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("Renamed")
	click(a.t("rename.save"))
	click(a.t("hosts.forget") + " Second")
	click(a.t("hosts.forget"))
	list, err := remote.LoadHosts(a.hosts.path)
	if err != nil || len(list) != 1 || list[0].Name != "Renamed" || list[0].Token != "one" || first != a.remoteWorkspace() {
		t.Fatal("unexpected saved devices", err)
	}
	click(a.t("hosts.local"))
	click(a.t("settings.title"))
	click("Renamed")
	if a.remoteWorkspace() != first || first.draft("").Peek() != "local draft for first" {
		t.Fatal("renaming a host lost draft")
	}
	click(a.t("settings.title"))
	click(a.t("hosts.forget") + " Renamed")
	tt.Key(0, ui.KeyEscape)
	tt.Advance(350 * time.Millisecond)
	if !a.ShowSettings || len(a.hosts.saved) != 1 {
		t.Fatal("cancel removed device or closed settings")
	}
	click(a.t("hosts.forget") + " Renamed")
	click(a.t("hosts.forget"))
	if len(a.hosts.saved) != 0 || len(a.hosts.sessions) != 0 {
		t.Fatal("active device not forgotten")
	}
	if a.remoteWorkspace() != nil || a.ShowSettings {
		t.Fatal("could not return to local workspace")
	}
}

func TestRemotePairAfterDeviceListChanges(t *testing.T) {
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()
	a.hosts.path = filepath.Join(t.TempDir(), "remote-hosts.json")
	a.saveHosts([]remote.Host{{URL: "https://example.test", Name: "First", Token: "one"}})
	resume := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		<-resume
		fmt.Fprint(w, `{"host":{"name":"Second"},"token":"two"}`)
	}))
	defer server.Close()
	a.hosts.address.Set(server.URL)
	a.hosts.code.Set("TESTCODE")
	a.pairHost()
	// A dismissed pairing dialog leaves the device list editable.
	a.saveHosts(nil)
	close(resume)
	frameUntil(t, tt, "pairing", func() bool { return !a.hosts.pairing.Peek() })
	if len(a.hosts.saved) != 1 || a.hosts.saved[0].URL != server.URL || a.remoteWorkspace() != nil {
		t.Fatal("background pairing restored a forgotten device or switched workspaces")
	}
}
