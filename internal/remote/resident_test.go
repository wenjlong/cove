package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harnessfixture"
)

func TestResidentRunHandoff(t *testing.T) {
	path := shortPreferences(t)
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "thread", Workspace: "quick", Provider: "codex", Pinned: true, Goal: &config.SavedGoal{Objective: "synthetic goal"}, Messages: []config.SavedMessage{{ID: "previous", Text: "prior answer", WorkDuration: "5s"}}}}
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	runner := &approvalRunner{ready: make(chan struct{})}
	auth, _ := NewAuthStore("")
	host, err := newResident(core.Options{PrefsPath: path}, auth, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()
	eng := host.engine
	if _, err = eng.SendMessage(t.Context(), "thread", core.SendMessageInput{Text: "synthetic prompt"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-runner.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("no run")
	}
	if err := host.client.stop(t.Context()); err == nil {
		t.Fatal("service stopped while turn was running")
	}
	lease, err := host.client.Attach(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	p, err = lease.Load()
	if err != nil || !p.Threads[0].Pinned || p.Threads[0].Goal == nil || p.Threads[0].Messages[0].WorkDuration != "5s" || p.Threads[0].Messages[2].BackgroundRun == nil {
		t.Fatalf("handoff lost state: %+v %v", p.Threads, err)
	}
	lease.Close()
	<-host.detached()
	next := host.engine
	_, _, events, unsub := next.Bus().Subscribe(0)
	defer unsub()
	wait := func(kind string) {
		t.Helper()
		timeout := time.After(4 * time.Second)
		for {
			select {
			case ev := <-events:
				if ev.Kind == kind {
					return
				}
			case <-timeout:
				t.Fatalf("missing %s", kind)
			}
		}
	}
	approvals := next.Snapshot().Approvals
	if len(approvals) == 0 {
		wait("approval.requested")
		approvals = next.Snapshot().Approvals
	}
	if len(approvals) != 1 {
		t.Fatalf("expected one replayed approval, got %d", len(approvals))
	}
	if _, err = next.ResolveApproval(approvals[0].ID, "allow_once"); err != nil {
		t.Fatal(err)
	}
	wait("thread.finished")
	th, err := next.ThreadByID("thread")
	if err != nil || runner.starts.Load() != 1 || len(th.Messages) != 3 || th.Messages[2].Text != "before approval after approval" {
		t.Fatalf("replay: %+v %v", th, err)
	}
}

func TestResidentExclusiveDesktop(t *testing.T) {
	path := shortPreferences(t)
	auth, _ := NewAuthStore("")
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	host, err := newResident(core.Options{PrefsPath: path, HostName: "headless"}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := host.client
	lease, err := client.Attach(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if another, err := client.Attach(ctx, "dev"); err == nil {
		another.Close()
		t.Fatal("second desktop was allowed to write")
	}
	desktop, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(), HostName: "desktop"})
	if err != nil {
		t.Fatal(err)
	}
	defer desktop.Close()
	lease.Serve(desktop)
	check := func(path, token string, code int, hostName string) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		host.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s got %d: %s", path, w.Code, w.Body)
		}
		if hostName != "" {
			var snap core.Snapshot
			if json.Unmarshal(w.Body.Bytes(), &snap) != nil || snap.Host.Name != hostName {
				t.Fatalf("bad workspace %s", w.Body)
			}
		}
	}
	check("/api/v1/snapshot", "invalid", 401, "")
	check("/runs/secret/events", token, 404, "")
	check("/api/v1/snapshot", token, 200, "desktop")
	check("/preferences", token, 404, "")
	prefs, err := lease.Load()
	if err != nil {
		t.Fatal(err)
	}
	prefs.Threads = []config.SavedThread{{ID: "saved", Workspace: "quick", Title: "synthetic"}}
	batch := config.WorkspaceUpdate{Index: prefs, Messages: map[string][]config.SavedMessage{"saved": {{ID: "reply", Text: "durable"}}}}
	if err := lease.Save(batch); err != nil {
		t.Fatal(err)
	}
	lease.Close()
	select {
	case <-host.detached():
	case <-ctx.Done():
		t.Fatal("did not detach")
	}
	check("/api/v1/snapshot", token, 200, "headless")
	if err := lease.Save(config.WorkspaceUpdate{}); err == nil {
		t.Fatal("stale client wrote after detach")
	}
	th, err := host.engine.ThreadByID("saved")
	if err != nil || len(th.Messages) != 1 || th.Messages[0].Text != "durable" {
		t.Fatalf("workspace handoff: %+v %v", th, err)
	}
}

func TestResidentSyncIsIndependentOfDesktop(t *testing.T) {
	path := shortPreferences(t)
	auth, _ := NewAuthStore("")
	host, err := newResident(core.Options{PrefsPath: path}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()
	if duplicate, err := newResident(core.Options{PrefsPath: path}, auth, &approvalRunner{}); err == nil {
		duplicate.close()
		t.Fatal("two services acquired the same workspace")
	}

	settings := SyncSettings{Enabled: true, Pair: true}
	info, err := host.client.Sync(t.Context(), &settings)
	if err != nil || info.Addr == "" || info.PairCode == "" {
		t.Fatalf("start sync: %+v %v", info, err)
	}
	if _, _, err = auth.ExchangePairingCode(info.PairCode, "fixture"); err != nil {
		t.Fatal(err)
	}
	lease, err := host.client.Attach(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	lease.Close()
	<-host.detached()
	current, err := host.client.Sync(t.Context(), nil)
	if err != nil || current.Addr != info.Addr || current.Devices != 1 {
		t.Fatalf("lost listener or device: %+v %v", current, err)
	}
	current, err = host.client.Sync(t.Context(), &SyncSettings{})
	if err != nil || current.Addr != "" {
		t.Fatalf("stop: %+v %v", current, err)
	}
	if err := host.client.ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func shortPreferences(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "preferences.json")
}

func TestResidentQueuedPromptSurvivesAttach(t *testing.T) {
	path := shortPreferences(t)
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "thread", Workspace: "quick", Provider: "codex"}}
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	auth, _ := NewAuthStore("")
	runner := &approvalRunner{ready: make(chan struct{})}
	h, err := newResident(core.Options{PrefsPath: path}, auth, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	for _, text := range []string{"first", "second"} {
		if _, err = h.engine.SendMessage(t.Context(), "thread", core.SendMessageInput{Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	c, err := h.client.Attach(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	<-h.detached()
	th, err := h.engine.ThreadByID("thread")
	if err != nil || len(th.QueuedMessages) != 1 || th.QueuedMessages[0].Text != "second" {
		t.Fatalf("queue lost after switch: %+v %v", th.QueuedMessages, err)
	}
}

func TestResidentStopOnlyWhenIdle(t *testing.T) {
	auth, _ := NewAuthStore("")
	h, err := newResident(core.Options{PrefsPath: shortPreferences(t)}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	lease, err := h.client.Attach(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	if err = h.client.stop(t.Context()); err == nil {
		t.Fatal("stop interrupted desktop")
	}
	lease.Close()
	<-h.detached()
	if err = h.client.stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.stopRequested:
	default:
		t.Fatal("stop not requested")
	}
}

type flushCheckResponseWriter struct {
	*httptest.ResponseRecorder
	onFlush func()
}

func (w *flushCheckResponseWriter) Flush() {
	if w.onFlush != nil {
		w.onFlush()
	}
	w.ResponseRecorder.Flush()
}

func TestResidentStopSignalsBeforeFlushingResponse(t *testing.T) {
	auth, _ := NewAuthStore("")
	h, err := newResident(core.Options{PrefsPath: shortPreferences(t)}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()

	flushed := false
	stoppedBeforeFlush := false
	w := &flushCheckResponseWriter{
		ResponseRecorder: httptest.NewRecorder(),
		onFlush: func() {
			flushed = true
			select {
			case <-h.stopRequested:
				stoppedBeforeFlush = true
			default:
			}
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/stop", nil)
	h.requestStop(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusNoContent)
	}
	if !flushed {
		t.Fatal("response was not flushed")
	}
	if !stoppedBeforeFlush {
		t.Fatal("stopRequested must be closed before flushing 204 response")
	}
}

func TestResidentStopDeliversResponseDuringImmediateClose(t *testing.T) {
	auth, _ := NewAuthStore("")
	h, err := newResident(core.Options{PrefsPath: shortPreferences(t)}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		<-h.stopRequested
		h.close()
	}()
	t.Cleanup(func() {
		select {
		case <-closed:
		default:
			h.close()
		}
	})

	if err := h.client.stop(t.Context()); err != nil {
		t.Fatalf("stop failed while immediate close waited on stopRequested: %v", err)
	}
	select {
	case <-h.stopRequested:
	default:
		t.Fatal("stop not requested")
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("resident close did not complete")
	}
}

func newResident(opts core.Options, auth *AuthStore, runner agent.Runner) (*resident, error) {
	if opts.Harnesses == nil {
		opts.Harnesses = harnessfixture.NewRegistry()
	}
	client := NewDesktopClient(opts.PrefsPath, "")
	lock, err := acquireService(client.root)
	if err != nil {
		return nil, err
	}
	prefs, err := config.Load(opts.PrefsPath)
	if err != nil {
		lock.Close()
		return nil, err
	}
	return startResident(opts, auth, runner, lock, startup{threads: prefs.Threads, addr: "127.0.0.1:0"})
}

func TestResidentRecoversPendingSubmission(t *testing.T) {
	path := shortPreferences(t)
	p := config.DefaultPreferences()
	req, _ := json.Marshal(agent.RunRequest{Provider: agent.ProviderCodex, ThreadID: "thread", Prompt: "synthetic prompt"})
	p.Threads = []config.SavedThread{{ID: "thread", Workspace: "quick", Provider: "codex", Messages: []config.SavedMessage{
		{ID: "user", IsUser: true, Text: "synthetic prompt"},
		{ID: "reply", BackgroundRun: &config.SavedAgentRun{ID: NewDesktopRunID(), Request: req}},
	}}}
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	auth, _ := NewAuthStore("")
	runner := &approvalRunner{ready: make(chan struct{})}
	h, err := newResident(core.Options{PrefsPath: path}, auth, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	select {
	case <-runner.ready:
	case <-time.After(2 * time.Second):
		t.Fatal("pending turn lost between persistence and submission")
	}
}

func TestResidentMigratesInlineHistoryBeforeIndexWrite(t *testing.T) {
	path := shortPreferences(t)
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "legacy", Workspace: "quick", Messages: []config.SavedMessage{{ID: "reply", Text: "old transcript"}}}}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	auth, _ := NewAuthStore("")
	h, err := newResident(core.Options{PrefsPath: path}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	if _, err = h.engine.RegisterRepo(t.Context(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(path)
	if err != nil || len(loaded.Threads[0].Messages) != 1 {
		t.Fatalf("lost inline transcript: %v", err)
	}
}

func TestResidentRejectsPublicControl(t *testing.T) {
	auth, _ := NewAuthStore("")
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	h, err := newResident(core.Options{PrefsPath: shortPreferences(t)}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	for _, path := range []string{"/stop", "/upgrade", "/workspace", "/sync"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("public control %s: %d", path, w.Code)
		}
	}
}

// Each provider process starts its own approval counter at the same value.
type parallelApprovalRunner struct{}

func (parallelApprovalRunner) Start(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	runner := &approvalRunner{ready: make(chan struct{})}
	return runner.Start(ctx, req, emit)
}

func TestResidentParallelApprovalsAcrossHandoff(t *testing.T) {
	path := shortPreferences(t)
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "alpha", Workspace: "quick", Provider: "codex"}, {ID: "beta", Workspace: "quick", Provider: "codex"}}
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	auth, _ := NewAuthStore("")
	h, err := newResident(core.Options{PrefsPath: path}, auth, parallelApprovalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	_, _, events, unsub := h.engine.Bus().Subscribe(0)
	defer unsub()
	for _, th := range p.Threads {
		if _, err := h.engine.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "synthetic prompt"}); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]string{}
	for len(ids) < 2 {
		select {
		case ev := <-events:
			if ev.Kind == "approval.requested" {
				ap := ev.Payload.(core.Approval)
				ids[ap.ThreadID] = ap.ID
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if ids["alpha"] == ids["beta"] {
		t.Fatalf("two pending approvals share the mobile ID %q", ids["alpha"])
	}
	lease, err := h.client.Attach(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	prefs, err := lease.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range prefs.Threads {
		run := th.Messages[len(th.Messages)-1].BackgroundRun
		if run == nil {
			t.Fatal("pending run missing")
		}
		reader, stop := context.WithCancel(ctx)
		var key string
		err := h.client.Watch(reader, run.ID, func(ev DesktopEvent) {
			if ev.Agent != nil && ev.Agent.Kind == agent.EventApproval {
				key = ev.Agent.ApprovalID
				stop()
			}
		})
		stop()
		if key != ids[th.ID] {
			t.Fatalf("approval changed on attach: %q -> %q (%v)", ids[th.ID], key, err)
		}
		if th.ID == "alpha" {
			if err := h.client.Action(ctx, run.ID, DesktopAction{ApprovalID: ids["beta"], Decision: agent.ApprovalAllowOnce}); err != ErrDesktopActionUnavailable {
				t.Fatalf("wrong-run approval: %v", err)
			}
		}
		if err := h.client.Action(ctx, run.ID, DesktopAction{ApprovalID: key, Decision: agent.ApprovalAllowOnce}); err != nil {
			t.Fatal(err)
		}
		var resolved string
		if err := h.client.Watch(ctx, run.ID, func(ev DesktopEvent) {
			if ev.ApprovalID != "" {
				resolved = ev.ApprovalID
			}
		}); err != nil {
			t.Fatal(err)
		}
		if resolved != key {
			t.Fatalf("journal replay resolved %q, want %q", resolved, key)
		}
	}
}

func TestResidentBotExecutorAutoAllowsNonClaudeAndRejectsCustomOpenCodeYolo(t *testing.T) {
	cases := []struct {
		provider string
		perm     string
		want     agent.ApprovalDecision
	}{
		{provider: "codex", perm: "Full access", want: agent.ApprovalAllowOnce},
		{provider: "codex", perm: "Approve for me", want: agent.ApprovalAllowOnce},
		{provider: "opencode", perm: "Full access", want: agent.ApprovalAllowOnce},
		{provider: "opencode", perm: "Approve for me", want: agent.ApprovalAllowOnce},
		{provider: "opencode", perm: "opencode:yolo", want: agent.ApprovalDeny},
		{provider: "hermes", perm: "Full access", want: agent.ApprovalAllowOnce},
		{provider: "hermes", perm: "Approve for me", want: agent.ApprovalAllowOnce},
		{provider: "zcode", perm: "Full access", want: agent.ApprovalAllowOnce},
		{provider: "zcode", perm: "Approve for me", want: agent.ApprovalAllowOnce},
		{provider: "droid", perm: "Full access", want: agent.ApprovalAllowOnce},
		{provider: "droid", perm: "Approve for me", want: agent.ApprovalAllowOnce},
		{provider: "kimi", perm: "Full access", want: agent.ApprovalAllowOnce},
		{provider: "kimi", perm: "Approve for me", want: agent.ApprovalAllowOnce},
		{provider: "antigravity", perm: "Full access", want: agent.ApprovalAllowOnce},
		{provider: "antigravity", perm: "Approve for me", want: agent.ApprovalAllowOnce},
		{provider: "codex", perm: "Ask for approval", want: agent.ApprovalDeny},
	}

	for _, tc := range cases {
		t.Run(tc.provider+"/"+tc.perm, func(t *testing.T) {
			var got agent.ApprovalDecision
			runner := &approvalFuncRunner{
				onStart: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
					done := make(chan struct{})
					decCh := make(chan agent.ApprovalDecision, 1)
					handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
						decCh <- dec
						return true
					})
					go func() {
						defer close(done)
						onEvent(agent.Event{
							Kind:             agent.EventApproval,
							ApprovalID:       "ap-res",
							ApprovalHeadline: "Run rm -rf ./dist",
							ApprovalParams:   []agent.ApprovalParam{{Key: "Command", Value: "rm -rf ./dist"}},
						})
						select {
						case got = <-decCh:
							onEvent(agent.Event{Kind: agent.EventText, Text: "done"})
						case <-ctx.Done():
						}
					}()
					return handle, nil
				},
			}
			exec := newResidentBotExecutor(runner, nil)
			_, err := exec(t.Context(), &bots.Bot{
				ID:             "bot-syn",
				Name:           "Syn",
				Provider:       tc.provider,
				PermissionMode: tc.perm,
			}, "Run check", t.TempDir())
			if err != nil {
				t.Fatalf("executor error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("%s (%s): decision = %v, want %v", tc.provider, tc.perm, got, tc.want)
			}
		})
	}
}
