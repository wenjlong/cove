package coveui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/remote"
	"github.com/egoist/mygo/ui/editor"
)

func TestBotHostUnreadBaselineAndUpdates(t *testing.T) {
	st := &botsUIState{}
	b1 := &bots.Bot{
		ID: "b1",
		Chats: []bots.BotChat{
			{
				ID: "c1",
				Messages: []bots.BotMessage{
					{ID: "m1", Kind: "assistant", Text: "Welcome"},
				},
			},
			{
				ID: "c2",
				Messages: []bots.BotMessage{
					{ID: "m10", Kind: "assistant", Text: "Existing"},
				},
			},
			{
				ID:       "c3",
				Messages: nil,
			},
		},
	}

	// First snapshot must only record baselines with zero unread badges.
	seedOrUpdateUnread(st, []*bots.Bot{b1}, "b1", "c1")
	if !st.unreadSeeded {
		t.Fatal("expected unreadSeeded=true after first snapshot")
	}
	if len(st.unreadChats) != 0 {
		t.Fatalf("expected no unread chats on initial snapshot, got %v", st.unreadChats)
	}

	// User-sent message in non-active chat c2 must not mark unread.
	b1.Chats[1].Messages = append(b1.Chats[1].Messages, bots.BotMessage{ID: "m11", Kind: "user", Text: "Ping"})
	seedOrUpdateUnread(st, []*bots.Bot{b1}, "b1", "c1")
	if got := st.unreadChats["b1:c2"]; got != 0 {
		t.Fatalf("expected user message not to mark unread, got %d", got)
	}

	// Assistant reply arrives in non-active chat c2 alongside another user message:
	// only the 1 non-user arrival should count.
	b1.Chats[1].Messages = append(b1.Chats[1].Messages,
		bots.BotMessage{ID: "m12", Kind: "user", Text: "Follow-up"},
		bots.BotMessage{ID: "m13", Kind: "assistant", Text: "Pong"},
	)
	// Assistant reply arrives in active chat c1: stays read.
	b1.Chats[0].Messages = append(b1.Chats[0].Messages, bots.BotMessage{ID: "m2", Kind: "assistant", Text: "Active reply"})
	// Newly appeared chat c4 with an initial greeting must not mark unread.
	b1.Chats = append(b1.Chats, bots.BotChat{
		ID:       "c4",
		Messages: []bots.BotMessage{{ID: "m40", Kind: "assistant", Text: "Hello"}},
	})
	seedOrUpdateUnread(st, []*bots.Bot{b1}, "b1", "c1")
	if got := st.unreadChats["b1:c2"]; got != 1 {
		t.Fatalf("expected unread count 1 on b1:c2, got %d", got)
	}
	if got := st.unreadChats["b1:c1"]; got != 0 {
		t.Fatalf("expected active chat b1:c1 to stay read, got %d", got)
	}
	if got := st.unreadChats["b1:c4"]; got != 0 {
		t.Fatalf("expected newly appeared initial chat b1:c4 to stay read, got %d", got)
	}

	// Same message count but replaced tail ID (non-user) marks +1 unread.
	b1.Chats[1].Messages[len(b1.Chats[1].Messages)-1] = bots.BotMessage{ID: "m13-v2", Kind: "assistant", Text: "Updated"}
	seedOrUpdateUnread(st, []*bots.Bot{b1}, "b1", "c1")
	if got := st.unreadChats["b1:c2"]; got != 2 {
		t.Fatalf("expected unread count 2 after replaced tail ID, got %d", got)
	}

	// Viewing c2 clears its unread count.
	seedOrUpdateUnread(st, []*bots.Bot{b1}, "b1", "c2")
	if got := st.unreadChats["b1:c2"]; got != 0 {
		t.Fatalf("expected viewing b1:c2 to clear unread, got %d", got)
	}

	// Deleted chat c2 is pruned from baseline and unread maps.
	b1.Chats[1].Messages = append(b1.Chats[1].Messages, bots.BotMessage{ID: "m14", Kind: "assistant", Text: "Later"})
	seedOrUpdateUnread(st, []*bots.Bot{b1}, "b1", "c1")
	if got := st.unreadChats["b1:c2"]; got != 1 {
		t.Fatalf("expected unread count 1 before deletion, got %d", got)
	}
	b1.Chats = append(b1.Chats[:1], b1.Chats[2:]...)
	seedOrUpdateUnread(st, []*bots.Bot{b1}, "b1", "c1")
	if _, ok := st.unreadChats["b1:c2"]; ok {
		t.Fatal("expected deleted chat b1:c2 to be pruned from unreadChats")
	}
	if _, ok := st.lastChatMsgIDs["b1:c2"]; ok {
		t.Fatal("expected deleted chat b1:c2 to be pruned from lastChatMsgIDs")
	}
}

type stubDiffHost struct {
	botHost
	callbacks []func(files []*DiffFile, err error)
}

func (s *stubDiffHost) loadWorkerDiff(_, _ string, onResult func(files []*DiffFile, err error)) {
	s.callbacks = append(s.callbacks, onResult)
}

func TestBotHostDiffRequestSeqDiscardsStaleResponses(t *testing.T) {
	host := &stubDiffHost{}
	st := &botsUIState{diffLayout: nil}
	notifies := 0
	notify := func() { notifies++ }

	// Overlapping requests for the exact same workerID; notifyNow=false suppresses sync notify.
	requestBotWorkerDiff(host, st, "b1", "wk1", false, notify)
	if notifies != 0 {
		t.Fatalf("expected notifyNow=false to skip sync notify, got %d", notifies)
	}
	if !st.diffLoading || st.diffWorkerID != "wk1" {
		t.Fatalf("expected loading state for wk1, got loading=%v worker=%q", st.diffLoading, st.diffWorkerID)
	}
	requestBotWorkerDiff(host, st, "b1", "wk1", true, notify)
	if notifies != 1 {
		t.Fatalf("expected notifyNow=true to fire sync notify once, got %d", notifies)
	}
	if len(host.callbacks) != 2 {
		t.Fatalf("expected 2 in-flight diff requests, got %d", len(host.callbacks))
	}

	newer := []*DiffFile{newDiffFile("new.go", "new.go", "M", "a\n", "b\n")}
	older := []*DiffFile{newDiffFile("old.go", "old.go", "M", "x\n", "y\n")}

	// Request 2 completes first.
	host.callbacks[1](newer, nil)
	if st.diffLoading {
		t.Fatal("expected diffLoading=false after latest response")
	}
	if len(st.diffFiles) != 1 || st.diffFiles[0].Path != "new.go" {
		t.Fatalf("expected newer diff file, got %+v", st.diffFiles)
	}
	if notifies != 2 {
		t.Fatalf("expected notify on completion, got %d", notifies)
	}

	// Request 1 arrives late and must be discarded.
	host.callbacks[0](older, nil)
	if len(st.diffFiles) != 1 || st.diffFiles[0].Path != "new.go" {
		t.Fatalf("stale response overwrote newer diff: %+v", st.diffFiles)
	}
	if notifies != 2 {
		t.Fatalf("expected stale response not to notify, got %d", notifies)
	}

	// Clearing workerID invalidates subsequent in-flight callbacks.
	requestBotWorkerDiff(host, st, "b1", "wk2", false, notify)
	requestBotWorkerDiff(host, st, "b1", "", false, notify)
	host.callbacks[2](older, nil)
	if st.diffWorkerID != "" || len(st.diffFiles) != 0 || st.diffLoading {
		t.Fatalf("expected cleared diff state after late callback, got worker=%q files=%d loading=%v", st.diffWorkerID, len(st.diffFiles), st.diffLoading)
	}
}

func TestBotHostDiffStateForFileDoesNotMutateOriginal(t *testing.T) {
	df := newDiffFile("app.go", "app.go", "M", "old\n", "new\n")
	orig := df.PanelDiff
	origLayout := orig.Layout
	origFont := orig.Font.Family

	split := diffStateForFile(df, 1, "JetBrains Mono")
	if split == nil || split.Layout != editor.DiffSplit || split.Font.Family != "JetBrains Mono" {
		t.Fatalf("unexpected derived DiffState: %+v", split)
	}
	if df.PanelDiff != orig {
		t.Fatal("diffStateForFile replaced df.PanelDiff pointer")
	}
	if df.PanelDiff.Layout != origLayout || df.PanelDiff.Font.Family != origFont {
		t.Fatal("diffStateForFile mutated original df.PanelDiff fields")
	}

	reused := diffStateForFile(df, 0, origFont)
	if reused != orig {
		t.Fatal("expected matching layout and font to reuse original DiffState")
	}
}

func TestBotHostCapabilitiesAndMarkdownIsolation(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	app.InitBotsManager(mgr)
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "LocalBot", Provider: "codex"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}

	local := app.localBotHost()
	if local.isRemote() {
		t.Fatal("expected localBotHost.isRemote() == false")
	}
	if got := local.markdownWorkdir(b); got == "" {
		t.Fatal("expected localBotHost.markdownWorkdir to return bot directory")
	}
	if local.markdownOptions(app, &Thread{WorktreePath: local.markdownWorkdir(b)}) == nil {
		t.Fatal("expected localBotHost.markdownOptions to be non-nil")
	}

	// Local host implements all 16 optional capability sub-interfaces.
	assertCap := func(name string, ok bool, want bool) {
		t.Helper()
		if ok != want {
			t.Errorf("%s capability = %v, want %v", name, ok, want)
		}
	}
	_, ok := local.(botTemplatesHost)
	assertCap("local templates", ok, true)
	_, ok = local.(botImportHost)
	assertCap("local import", ok, true)
	_, ok = local.(botSimulateHost)
	assertCap("local simulate", ok, true)
	_, ok = local.(botAdvancedConnectorsHost)
	assertCap("local advancedConnectors", ok, true)
	_, ok = local.(botWebhookRotateHost)
	assertCap("local webhookRotate", ok, true)
	_, ok = local.(botItemReassignHost)
	assertCap("local itemReassign", ok, true)
	_, ok = local.(botAvatarImageHost)
	assertCap("local avatarImage", ok, true)
	_, ok = local.(botAgentsMDHost)
	assertCap("local agentsMD", ok, true)
	_, ok = local.(botWorkerPRHost)
	assertCap("local workerPR", ok, true)
	_, ok = local.(botMoveWorkerHost)
	assertCap("local moveWorker", ok, true)
	_, ok = local.(botQuestionsHost)
	assertCap("local questions", ok, true)
	_, ok = local.(botInlineOffersHost)
	assertCap("local inlineOffers", ok, true)
	_, ok = local.(botMentionHost)
	assertCap("local mention", ok, true)
	_, ok = local.(botAttachmentsHost)
	assertCap("local attachments", ok, true)
	_, ok = local.(botGroupModeEditHost)
	assertCap("local groupModeEdit", ok, true)
	_, ok = local.(botAbilitiesHost)
	assertCap("local abilities", ok, true)

	// Remote host isolates Markdown and implements none of the local-only capabilities.
	rw := &remoteWorkspace{app: app, host: remote.Host{URL: "http://127.0.0.1:0", Name: "Remote"}}
	rem := rw.ensureBotsHost()
	if !rem.isRemote() {
		t.Fatal("expected remoteBotHost.isRemote() == true")
	}
	if got := rem.markdownWorkdir(b); got != "" {
		t.Fatalf("expected remoteBotHost.markdownWorkdir to always be empty, got %q", got)
	}
	rmOpts := rem.markdownOptions(app, &Thread{WorktreePath: "/etc"})
	if rmOpts == nil {
		t.Fatal("expected remoteBotHost.markdownOptions to be non-nil")
	}
	if rmOpts.LoadImage != nil || rmOpts.Block != nil || rmOpts.HTML != nil || rmOpts.CodeLink != nil || rmOpts.Resolve != nil || rmOpts.Preview != nil || rmOpts.LinkIcon != nil {
		t.Fatal("remoteBotHost.markdownOptions leaked local filesystem/workspace handlers")
	}

	var remHost botHost = rem
	_, ok = remHost.(botTemplatesHost)
	assertCap("remote templates", ok, false)
	_, ok = remHost.(botImportHost)
	assertCap("remote import", ok, false)
	_, ok = remHost.(botSimulateHost)
	assertCap("remote simulate", ok, false)
	_, ok = remHost.(botAdvancedConnectorsHost)
	assertCap("remote advancedConnectors", ok, false)
	_, ok = remHost.(botWebhookRotateHost)
	assertCap("remote webhookRotate", ok, false)
	_, ok = remHost.(botItemReassignHost)
	assertCap("remote itemReassign", ok, false)
	_, ok = remHost.(botAvatarImageHost)
	assertCap("remote avatarImage", ok, false)
	_, ok = remHost.(botAgentsMDHost)
	assertCap("remote agentsMD", ok, false)
	_, ok = remHost.(botWorkerPRHost)
	assertCap("remote workerPR", ok, false)
	_, ok = remHost.(botMoveWorkerHost)
	assertCap("remote moveWorker", ok, false)
	_, ok = remHost.(botQuestionsHost)
	assertCap("remote questions", ok, false)
	_, ok = remHost.(botInlineOffersHost)
	assertCap("remote inlineOffers", ok, false)
	_, ok = remHost.(botMentionHost)
	assertCap("remote mention", ok, false)
	_, ok = remHost.(botAttachmentsHost)
	assertCap("remote attachments", ok, false)
	_, ok = remHost.(botGroupModeEditHost)
	assertCap("remote groupModeEdit", ok, false)
	_, ok = remHost.(botAbilitiesHost)
	assertCap("remote abilities", ok, false)
}

func TestBotHostRemoteLifecycleErrorsUnsupportedAndRetry(t *testing.T) {
	var mode atomic.Int32 // 0=501 unsupported, 1=ok initial, 2=500 error, 3=ok with reply
	var snapshotHits atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/bots/snapshot":
			snapshotHits.Add(1)
			switch mode.Load() {
			case 0:
				w.WriteHeader(http.StatusNotImplemented)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "unsupported"})
			case 2:
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "boom"})
			case 1, 3:
				c2Msgs := []map[string]any{
					{"id": "m20", "kind": "assistant", "text": "Existing"},
				}
				if mode.Load() == 3 {
					c2Msgs = append(c2Msgs, map[string]any{
						"id": "m21", "kind": "assistant", "text": "New arrival",
					})
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"host_name": "Remote Box",
					"bots": []map[string]any{
						{
							"id":       "b1",
							"name":     "Alpha",
							"provider": "codex",
							"chats": []map[string]any{
								{
									"id":       "c1",
									"title":    "Home chat",
									"messages": []map[string]any{{"id": "m1", "kind": "assistant", "text": "Hi"}},
								},
								{
									"id":       "c2",
									"title":    "Second",
									"messages": c2Msgs,
								},
							},
						},
					},
					"groups": []any{},
				})
			}
		case "/api/v1/bots/events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				_, _ = w.Write([]byte("event: bots.ready\n\n"))
				fl.Flush()
			}
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	app, tester := newHeadlessApp(false, "en")
	defer app.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rw := &remoteWorkspace{
		app:  app,
		host: remote.Host{URL: ts.URL, Token: "tok", Name: "Test Remote"},
		ctx:  ctx,
	}
	rem := rw.ensureBotsHost()
	connectDone := make(chan struct{})
	go func() {
		defer close(connectDone)
		rem.connect(ctx, rw.host)
	}()

	// 1. ErrBotsUnsupported sets loaded=true, unsupported=true, errText="" and stops loop.
	frameUntil(t, tester, "unsupported status", func() bool {
		st := rem.status()
		return st.loaded && st.unsupported
	})
	<-connectDone
	st := rem.status()
	if st.errText != "" || st.reconnecting {
		t.Fatalf("expected clean unsupported state, got %+v", st)
	}

	// 2. Upgrade server and retry(): clears unsupported and seeds unread baseline without storm.
	mode.Store(1)
	rem.retry()
	frameUntil(t, tester, "loaded after retry", func() bool {
		st := rem.status()
		return st.loaded && !st.unsupported && len(rem.bots()) == 1
	})
	if st := rem.status(); st.reconnecting || st.errText != "" {
		t.Fatalf("expected healthy status after retry, got %+v", st)
	}
	if len(rw.botsUI.unreadChats) != 0 {
		t.Fatalf("expected no unread storm on first remote snapshot, got %v", rw.botsUI.unreadChats)
	}

	// 3. Failed refresh() must surface errText, set reconnecting=true, and bump rev().
	mode.Store(2)
	revBefore := rem.rev().Peek()
	rem.refresh()
	frameUntil(t, tester, "refresh error surfaced", func() bool {
		st := rem.status()
		return st.reconnecting && st.errText != ""
	})
	if rem.rev().Peek() <= revBefore {
		t.Fatal("expected rev bump on refresh error")
	}

	// 4. Subsequent successful refresh clears error and marks new non-active message unread.
	mode.Store(3)
	rem.refresh()
	frameUntil(t, tester, "refresh recovered", func() bool {
		st := rem.status()
		return !st.reconnecting && st.errText == "" && !st.unsupported
	})
	if got := rw.botsUI.unreadChats["b1:c2"]; got != 1 {
		t.Fatalf("expected unread count 1 on b1:c2 after recovery, got %d (%v)", got, rw.botsUI.unreadChats)
	}
}

func TestBotHostRemoteReadsAndMutationsNoOptimisticWrite(t *testing.T) {
	var patchCalled atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/snapshot":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"host_name": "Remote Host",
				"repos":     []string{"repo-a"},
				"modes": map[string]any{
					remote.BotModeKey("b1", "wk1", agent.ProviderOpenCode): []map[string]any{
						{"id": "build", "label": "Build"},
					},
				},
				"connector_status": map[string]string{
					"b1:slack":   "connected",
					"b1:tg-main": "connected",
					"b1:discord": "mystery-state",
				},
				"active_runs": []string{"0:b1:c1"},
				"bots": []map[string]any{
					{
						"id":              "b1",
						"name":            "Scout",
						"provider":        "opencode",
						"permission_mode": "Ask for approval",
						"connectors": []map[string]any{
							{"id": "conn-1", "kind": "slack", "enabled": true},
							{"id": "conn-2", "kind": "discord", "enabled": true},
						},
						"chats": []map[string]any{
							{"id": "c1", "title": "Home chat"},
						},
					},
				},
				"groups": []map[string]any{
					{"id": "g1", "name": "Ops", "member_bot_ids": []string{"b1"}},
				},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/bots/b1":
			patchCalled.Store(true)
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "permission denied"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	app, tester := newHeadlessApp(false, "en")
	defer app.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rw := &remoteWorkspace{
		app:  app,
		host: remote.Host{URL: ts.URL, Token: "tok", Name: "Test Remote"},
		ctx:  ctx,
		snapshot: core.Snapshot{
			Agents: []core.AgentInfo{{ID: "codex", Name: "Codex", Enabled: true, Installed: true}},
		},
	}
	rem := rw.ensureBotsHost()
	rem.refresh()
	frameUntil(t, tester, "remote snapshot loaded", func() bool {
		return rem.status().loaded && len(rem.bots()) == 1
	})

	if got := rem.repos(); len(got) != 1 || got[0] != "repo-a" {
		t.Fatalf("unexpected repos: %v", got)
	}
	if !rem.isRunActive("0:b1:c1") || rem.isRunActive("0:b1:other") {
		t.Fatal("unexpected isRunActive results")
	}
	if g := rem.groupByID("g1"); g == nil || g.Name != "Ops" {
		t.Fatalf("unexpected groupByID: %+v", g)
	}
	// Connector status prefers botID:connectorKey, falls back to legacy botID:kind,
	// and filters unknown states.
	if got := rem.connectorState("b1", bots.ConnectorConfig{Kind: bots.ConnectorSlack}); got != "connected" {
		t.Fatalf("expected slack connected, got %q", got)
	}
	if got := rem.connectorState("b1", bots.ConnectorConfig{ID: "tg-main", Kind: bots.ConnectorTelegram}); got != "connected" {
		t.Fatalf("expected keyed tg-main connected, got %q", got)
	}
	if got := rem.connectorState("b1", bots.ConnectorConfig{ID: "slack-main", Kind: bots.ConnectorSlack}); got != "connected" {
		t.Fatalf("expected legacy slack fallback connected, got %q", got)
	}
	if got := rem.connectorState("b1", bots.ConnectorConfig{Kind: bots.ConnectorDiscord}); got != "" {
		t.Fatalf("expected unknown status filtered to empty, got %q", got)
	}
	if !rem.connectorConnected("b1", bots.ConnectorSlack) {
		t.Fatal("expected slack connectorConnected=true")
	}
	// Permission modes use remote.BotModeKey.
	modes := rem.permissionOptions("b1", "wk1", agent.ProviderOpenCode)
	if len(modes) != 1 || modes[0].ID != "build" {
		t.Fatalf("unexpected permissionOptions: %+v", modes)
	}
	// Legacy agentCatalog falls back to rw.snapshot.Agents.
	agents, known := rem.agentCatalog()
	if !known || len(agents) != 1 || agents[0].ID != "codex" {
		t.Fatalf("expected legacy agent fallback, got known=%v agents=%+v", known, agents)
	}

	// Failed mutation shows error without speculatively modifying snapshot state.
	okCalled := false
	revBefore := rem.rev().Peek()
	rem.setPermissionMode("b1", "Full access", func() { okCalled = true })
	frameUntil(t, tester, "failed patch processed", func() bool {
		return patchCalled.Load() && rem.rev().Peek() > revBefore
	})
	if okCalled {
		t.Fatal("expected onOK not to be called when mutation fails")
	}
	if got := rem.botByID("b1").PermissionMode; got != "Ask for approval" {
		t.Fatalf("expected no optimistic write on failed mutation, got %q", got)
	}

	// T1 App helpers return local safely and resolve botHostForURL.
	if app.activeBotHost().isRemote() {
		t.Fatal("expected T1 activeBotHost() to remain local")
	}
	if app.activeBotsState() != app.ensureBotsState() {
		t.Fatal("expected T1 activeBotsState() to remain local")
	}
	if app.botHostForURL("").isRemote() {
		t.Fatal("expected botHostForURL(\"\") to return local host")
	}
	app.hosts.sessions = map[string]*remoteWorkspace{ts.URL: rw}
	if got := app.botHostForURL(ts.URL); got != rem {
		t.Fatalf("expected botHostForURL(%q) to return remote host", ts.URL)
	}
}
