package coveui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
)

type syntheticRemoteRunner struct{}

func TestDesktopRemoteProjectsAssistantTimeline(t *testing.T) {
	for _, provider := range []Provider{ProviderCodex, ProviderAntigravity} {
		t.Run(string(provider), func(t *testing.T) {
			a := &App{}
			a.DisableLiveTerminal()
			msg := &Message{ID: "mock-answer", ThinkingLive: true}
			th := &Thread{ID: "mock-thread", Provider: provider, Messages: []*Message{msg}}
			const prompt = "Which sample?\n- [1] Alpha\n- [2] Beta"
			for _, ev := range []agent.Event{
				{Kind: agent.EventText, Text: "先检查示例。"},
				{Kind: agent.EventThinking, Text: "Sample reasoning."},
				{Kind: agent.EventToolStart, ToolID: "mock-read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"},
				{Kind: agent.EventText, Text: prompt},
				{Kind: agent.EventToolEnd, ToolID: "mock-read", ToolDetail: "Sample contents."},
				{Kind: agent.EventToolEnd, ToolID: "mock-check", ToolAction: agent.ToolActionCommand, ToolTarget: "check-sample"},
				{Kind: agent.EventText, Text: "Follow-up."},
				{Kind: agent.EventDone},
			} {
				a.applyStreamFixtureEventForTest(th, msg, ev, nil, false)
			}
			want := a.remoteThreadForTest(th, nil, true).Messages[0]
			data, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				Timeline []struct {
					Kind       string
					Text       string
					Tools      []core.ToolCall
					QuestionID string `json:"question_id"`
				}
			}
			if err := json.Unmarshal(data, &wire); err != nil {
				t.Fatal(err)
			}
			if len(wire.Timeline) != 5 {
				t.Fatalf("expected five timeline entries, got %s", data)
			}
			entries := wire.Timeline
			if entries[0].Text != "先检查示例。" || strings.TrimSpace(entries[4].Text) != "Follow-up." ||
				entries[1].Kind != "activity" || len(entries[1].Tools) != 2 ||
				entries[1].Tools[0].Kind != "reasoning" || entries[1].Tools[1].Output != "Sample contents." ||
				len(entries[3].Tools) != 1 || entries[3].Tools[0].ID != "mock-check" {
				t.Fatalf("incorrect timeline: %s", data)
			}
			switch provider {
			case ProviderCodex:
				if entries[2].Kind != "text" || entries[2].Text != prompt || len(want.Questions) != 0 {
					t.Fatalf("expected Codex Markdown between activity entries: %s", data)
				}
			case ProviderAntigravity:
				if len(want.Questions) != 1 || entries[2].Kind != "question" || entries[2].QuestionID != want.Questions[0].ID {
					t.Fatalf("expected Antigravity question between activity entries: %s", data)
				}
			}
			if len(want.Tools) != 2 || len(want.ReasoningSteps) != 1 {
				t.Fatalf("legacy mobile fields were not retained: %s", data)
			}
		})
	}
}

func TestDesktopRemotePreservesActivityBeforeFirstProse(t *testing.T) {
	a := &App{}
	a.DisableLiveTerminal()
	msg := &Message{ID: "mock-prefix", ThinkingLive: true}
	th := &Thread{ID: "mock-thread", Provider: ProviderCodex, Messages: []*Message{msg}}
	for _, ev := range []agent.Event{
		{Kind: agent.EventThinking, Text: "First summary."},
		{Kind: agent.EventToolEnd, ToolID: "mock-read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"},
		{Kind: agent.EventThinking, Text: "Second summary."},
	} {
		a.applyStreamFixtureEventForTest(th, msg, ev, nil, false)
	}
	assertTimeline := func(app *App, thread *Thread) {
		t.Helper()
		data, err := json.Marshal(app.remoteThreadForTest(thread, nil, true).Messages[0])
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Timeline []core.TimelineEntry
		}
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		if len(wire.Timeline) == 0 || len(wire.Timeline[0].Tools) != 3 ||
			wire.Timeline[0].Tools[0].Output != "First summary." || wire.Timeline[0].Tools[1].ID != "mock-read" ||
			wire.Timeline[0].Tools[2].Output != "Second summary." {
			t.Fatalf("prefix activity is missing or out of order: %s", data)
		}
	}
	assertTimeline(a, th)
	a.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventText, Text: "Sample complete."}, nil, false)
	a.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
	restored := NewApp()
	restored.DisableLiveTerminal()
	restored.ApplyPreferences("", config.Preferences{Onboarded: true, Threads: []config.SavedThread{{
		ID: th.ID, Workspace: "quick", Provider: "codex", Messages: savedMessagesForTest(t, a, th),
	}}})
	assertTimeline(restored, restored.threads()[0])
}

func (syntheticRemoteRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventText, Text: "Live synced reply for: " + req.Prompt})
		onEvent(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestDesktopRemoteBidirectionalRealtimeSync(t *testing.T) {
	tmp := t.TempDir()
	app := NewApp()
	app.DisableLiveTerminal()
	app.Runner = syntheticRemoteRunner{}
	setTestRepos(t, app, Repo{ID: "r1", Name: "demo", Path: tmp, BaseBranch: "main"})
	setTestThreads(app, &Thread{
		ID:           "th-live-1",
		RepoID:       "r1",
		Title:        "Live sync test",
		Branch:       "main",
		BaseBranch:   "main",
		WorktreePath: tmp,
		Workspace:    WorkspaceMainRepo,
		Provider:     ProviderClaude,
		ModelLabel:   "Claude Code",
		Status:       StatusReady,
	})
	app.ActiveThreadID = "th-live-1"
	defer app.Close()

	auth, err := remote.NewAuthStore(filepath.Join(tmp, "remote-devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	_, token, err := auth.ExchangePairingCode(code, "Synthetic Phone")
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(app.RemoteHandler(auth))
	defer ts.Close()

	// 1. Open SSE stream from "mobile" BEFORE desktop sends a prompt.
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelSSE()

	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	sseReq.Header.Set("Authorization", "Bearer "+token)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil || sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE open failed: err=%v resp=%v", err, sseResp)
	}
	defer sseResp.Body.Close()

	eventsCh := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: ") {
				eventsCh <- strings.TrimPrefix(line, "event: ")
			}
		}
	}()

	// 2. Desktop sends a message -> mobile MUST receive real-time SSE events immediately.
	app.dispatchPromptToThread(nil, app.threads()[0], "hello from desktop", nil, nil)

	seen := map[string]bool{}
	deadline := time.After(2 * time.Second)
	for !(seen["message.added"] && seen["thread.finished"]) {
		select {
		case ev := <-eventsCh:
			seen[ev] = true
		case <-deadline:
			t.Fatalf("timed out waiting for desktop->mobile SSE events, saw=%v", seen)
		}
	}

	// Verify mobile GET /api/v1/threads/{id} sees both desktop user prompt and live reply.
	getReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/threads/th-live-1", nil)
	getReq.Header.Set("Authorization", "Bearer "+token)
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil || getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET thread failed: %v %v", err, getResp)
	}
	var remoteTh core.Thread
	_ = json.NewDecoder(getResp.Body).Decode(&remoteTh)
	getResp.Body.Close()
	if len(remoteTh.Messages) < 2 || remoteTh.Messages[0].Text != "hello from desktop" {
		t.Fatalf("unexpected remote thread messages: %+v", remoteTh.Messages)
	}

	// 3. Mobile sends a message -> desktop app.threads() MUST update immediately.
	postReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/threads/th-live-1/messages",
		strings.NewReader(`{"text":"hello from phone","permission_mode":"ask"}`))
	postReq.Header.Set("Authorization", "Bearer "+token)
	postReq.Header.Set("Content-Type", "application/json")
	postResp, err := http.DefaultClient.Do(postReq)
	if err != nil || postResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST mobile message failed: %v %v", err, postResp)
	}
	postResp.Body.Close()

	// Wait briefly for the synthetic runner turn to complete on desktop.
	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		app.testMu.Lock()
		n := len(app.threads()[0].Messages)
		lastText := ""
		if n > 0 {
			lastText = app.threads()[0].Messages[n-1].Text
		}
		app.testMu.Unlock()
		if n >= 4 && strings.Contains(lastText, "hello from phone") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	app.testMu.Lock()
	msgs := app.threads()[0].Messages
	app.testMu.Unlock()
	if len(msgs) < 4 || msgs[2].Text != "hello from phone" || !strings.Contains(msgs[3].Text, "hello from phone") {
		t.Fatalf("expected mobile prompt and reply synced into desktop App, got len=%d", len(msgs))
	}

	// 4. Mobile resolves a live engine pending approval card in real time.
	apRunner := newWBContractRunner()
	apRunner.onStart = func(runCtx context.Context, req agent.RunRequest, onEvent func(agent.Event)) {
		onEvent(agent.Event{
			Kind:             agent.EventApproval,
			ApprovalID:       "ap-sync-1",
			ApprovalHeadline: "Run git push",
			ToolLabel:        "Bash",
			ToolCommand:      "git push",
		})
		<-runCtx.Done()
	}
	app.Runner = apRunner
	app.Engine.SetRunner(apRunner)
	apSendReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/threads/th-live-1/messages",
		strings.NewReader(`{"text":"trigger approval"}`))
	apSendReq.Header.Set("Authorization", "Bearer "+token)
	apSendReq.Header.Set("Content-Type", "application/json")
	apSendResp, err := http.DefaultClient.Do(apSendReq)
	if err != nil || apSendResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST approval trigger failed: %v %v", err, apSendResp)
	}
	apSendResp.Body.Close()
	apDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(apDeadline) {
		if len(app.Engine.Snapshot().Approvals) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	apReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/approvals/ap-sync-1",
		strings.NewReader(`{"decision":"approved"}`))
	apReq.Header.Set("Authorization", "Bearer "+token)
	apReq.Header.Set("Content-Type", "application/json")
	apResp, err := http.DefaultClient.Do(apReq)
	if err != nil || apResp.StatusCode != http.StatusOK {
		t.Fatalf("POST approval resolve failed: %v %v", err, apResp)
	}
	apResp.Body.Close()

	var state ApprovalState
	stateDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(stateDeadline) {
		app.testMu.Lock()
		for _, m := range app.threads()[0].Messages {
			if m == nil {
				continue
			}
			for _, card := range m.Approvals {
				if card != nil && card.ID == "ap-sync-1" {
					state = card.State
				}
			}
		}
		app.testMu.Unlock()
		if state == ApprovalApproved {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state != ApprovalApproved {
		t.Fatalf("expected desktop ApprovalCard to become ApprovalApproved, got %v", state)
	}
	_ = app.Engine.CancelThread("th-live-1")

	// 5. Mobile switches thread model via PATCH /api/v1/threads/{id}.
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/threads/th-live-1",
		strings.NewReader(`{"model_id":"claude-opus-4-6","model_label":"Claude Opus 4.6","effort":"high"}`))
	patchReq.Header.Set("Authorization", "Bearer "+token)
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil || patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH thread model failed: %v %v", err, patchResp)
	}
	patchResp.Body.Close()

	app.testMu.Lock()
	gotModelID, gotModelLabel, gotEffort := app.threads()[0].ModelID, app.threads()[0].ModelLabel, app.threads()[0].Effort
	app.testMu.Unlock()
	if gotModelID != "claude-opus-4-6" || gotModelLabel != "Claude Opus 4.6" || gotEffort != "high" {
		t.Fatalf("expected model updated on desktop, got id=%q label=%q effort=%q", gotModelID, gotModelLabel, gotEffort)
	}

	// 6. Mobile deletes thread via DELETE /api/v1/threads/{id}.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/threads/th-live-1", nil)
	delReq.Header.Set("Authorization", "Bearer "+token)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE thread failed: %v %v", err, delResp)
	}
	delResp.Body.Close()

	app.testMu.Lock()
	remaining := len(app.threads())
	app.testMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected thread deleted from desktop App, still have %d", remaining)
	}
}

func TestDesktopEngineSSEDeliversCoalescedEventsOnce(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.engineDeltaCoalesceWindow = time.Hour
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th := &Thread{
		ID:        "th-sse-once",
		Workspace: WorkspaceQuick,
		Provider:  ProviderClaude,
		Status:    StatusReady,
	}
	setTestThreads(app, th)
	app.ActiveThreadID = th.ID
	app.ensureEngine()

	auth, err := remote.NewAuthStore(filepath.Join(t.TempDir(), "remote-devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Synthetic Phone")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.RemoteHandler(auth))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE open failed: err=%v resp=%v", err, resp)
	}
	defer resp.Body.Close()

	type sseEvent struct {
		kind string
		data string
	}
	eventsCh := make(chan sseEvent, 32)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		var kind string
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: ") {
				kind = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				eventsCh <- sseEvent{kind: kind, data: strings.TrimPrefix(line, "data: ")}
			}
		}
	}()

	app.dispatchPromptToThread(nil, th, "stream once", nil, nil)
	var turn *desktopEngineTurn
	frameUntil(t, tester, "SSE scripted turn", func() bool {
		select {
		case turn = <-runner.turns:
			return true
		default:
			return false
		}
	})
	for _, chunk := range []string{"Hel", "lo", " world", "!"} {
		turn.emitEvent(agent.Event{Kind: agent.EventText, Text: chunk})
	}
	turn.finish()

	var collected []sseEvent
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
collect:
	for {
		select {
		case ev := <-eventsCh:
			collected = append(collected, ev)
			if ev.kind == "thread.finished" {
				break collect
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for SSE lifecycle events")
		}
	}
	counts := map[string]int{}
	first := map[string]int{}
	for i, ev := range collected {
		counts[ev.kind]++
		if _, ok := first[ev.kind]; !ok {
			first[ev.kind] = i
		}
	}
	if counts["message.delta"] != 1 || counts["thread.finished"] != 1 {
		t.Fatalf("SSE event counts = %v, events=%+v", counts, collected)
	}
	if first["message.delta"] > first["thread.finished"] {
		t.Fatalf("SSE delta arrived after thread.finished: %+v", collected)
	}
	for _, ev := range collected {
		if ev.kind != "message.delta" {
			continue
		}
		var envelope struct {
			Payload map[string]any `json:"payload"`
		}
		if err := json.Unmarshal([]byte(ev.data), &envelope); err != nil {
			t.Fatalf("decode delta data %q: %v", ev.data, err)
		}
		if envelope.Payload["thread_id"] != th.ID || envelope.Payload["delta"] != "Hello world!" {
			t.Fatalf("SSE coalesced delta payload = %#v", envelope.Payload)
		}
		break
	}
}

func TestDesktopRemoteSnapshotIncludesBaseBranchForNonGitWorkspace(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	setTestRepos(t, app, Repo{ID: "notes", Name: "Notes", Path: t.TempDir(), NonGit: true})
	auth, err := remote.NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Synthetic Phone")
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/snapshot", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	app.RemoteHandler(auth).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("snapshot returned HTTP %d", response.Code)
	}
	var snapshot struct {
		Repos []struct {
			BaseBranch *string `json:"base_branch"`
			NonGit     bool    `json:"non_git"`
		} `json:"repos"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Repos) != 1 || !snapshot.Repos[0].NonGit {
		t.Fatalf("expected one non-Git workspace, got %+v", snapshot.Repos)
	}
	if branch := snapshot.Repos[0].BaseBranch; branch == nil || *branch != "" {
		t.Fatal("non-Git workspace must serialize base_branch as an empty string")
	}
}

func TestMobileSyncTogglePersistenceAndQRModal(t *testing.T) {
	tmp := t.TempDir()
	prefsPath := filepath.Join(tmp, "preferences.json")
	devicesPath := filepath.Join(tmp, "remote-devices.json")

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.PrefsPath = prefsPath
	defer app.Close()

	// Start on an ephemeral loopback port so tests never collide with port 8420.
	if err := app.setMobileSyncEnabledAt(true, "127.0.0.1:0", devicesPath); err != nil {
		t.Fatalf("enable mobile sync: %v", err)
	}
	if !app.RemoteRunning() || !app.MobileSyncEnabled {
		t.Fatalf("expected remote server running and enabled")
	}

	qr1 := app.RemoteQRSVG()
	if qr1 == nil {
		t.Fatalf("expected non-nil QR SVG while server is running")
	}
	if qrCached := app.RemoteQRSVG(); qrCached != qr1 {
		t.Fatalf("expected RemoteQRSVG to return cached pointer for unchanged pairing URI")
	}

	oldCode := app.RemotePairingCode()
	newCode := app.RegenerateRemotePairingCode()
	if newCode == "" || newCode == oldCode {
		t.Fatalf("expected regenerated pairing code to change, old=%q new=%q", oldCode, newCode)
	}
	qr2 := app.RemoteQRSVG()
	if qr2 == nil || qr2 == qr1 {
		t.Fatalf("expected RemoteQRSVG to regenerate after code rotation")
	}

	// Render Settings -> Remote & Mobile and open the QR modal via button click.
	app.SettingsSection = settingsSecRemote
	app.OpenSettings()
	tester.Frame()
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "settings-mobile-sync-light.png"), tester.Image())
	}

	if err := tester.Click("显示二维码"); err != nil {
		t.Fatalf("click Show QR button: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if !app.MobileQRModalOpen {
		t.Fatalf("expected MobileQRModalOpen=true after clicking Show QR")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mobile-qr-modal-light.png"), tester.Image())
	}

	// Render in Dark mode too so we verify white QR matte contrast.
	app.ThemeMode = 2
	app.Sync()
	tester.Frame()
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mobile-qr-modal-dark.png"), tester.Image())
	}

	// Escape should dismiss the QR modal without closing Settings.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.MobileQRModalOpen {
		t.Fatalf("expected Escape to dismiss QR modal")
	}
	if !app.ShowSettings {
		t.Fatalf("expected Settings to remain open when Escape closes QR modal")
	}

	// Re-open QR modal, then disable sync via Switch and verify server stops + prefs persist.
	if err := tester.Click("显示二维码"); err != nil {
		t.Fatalf("re-open QR modal: %v", err)
	}
	if err := tester.Click("完成"); err != nil {
		t.Fatalf("close QR modal via Done button: %v", err)
	}
	if app.MobileQRModalOpen {
		t.Fatalf("expected MobileQRModalOpen=false after Done click")
	}

	if err := tester.Click(app.tf("settings.toggleOption", map[string]any{"label": app.t("settings.general.mobileSync")})); err != nil {
		t.Fatalf("toggle mobile sync switch off: %v", err)
	}
	if app.MobileSyncEnabled || app.RemoteRunning() {
		t.Fatalf("expected mobile sync disabled and server stopped, enabled=%v running=%v", app.MobileSyncEnabled, app.RemoteRunning())
	}
	app.persistWG.Wait()

	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load saved prefs: %v", err)
	}
	if saved.MobileSyncOn() {
		t.Fatalf("expected persisted MobileSyncOn()=false after toggling off")
	}
}

func TestMobileSyncAdvertisesTailscaleURLAndLANSwitch(t *testing.T) {
	tmp := t.TempDir()
	prefsPath := filepath.Join(tmp, "preferences.json")
	devicesPath := filepath.Join(tmp, "remote-devices.json")

	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = prefsPath
	defer app.Close()
	// Synthetic detector: headless tests must never exec the real tailscale CLI.
	app.tailscaleDetect = func(port string) remote.TailscaleStatus {
		return remote.TailscaleStatus{Available: true, DNSName: "devbox.example-tailnet.ts.net", IPv4: "100.101.102.103"}
	}

	if err := app.setMobileSyncEnabledAt(true, "127.0.0.1:0", devicesPath); err != nil {
		t.Fatalf("enable mobile sync: %v", err)
	}
	app.refreshTailscaleStatus()

	_, port, _ := strings.Cut(app.RemoteLANURL()[len("http://"):], ":")
	wantTS := "http://100.101.102.103:" + port
	tester.Frame()
	if got := app.RemoteTailscaleURL(); got != wantTS {
		t.Fatalf("RemoteTailscaleURL=%q want %q", got, wantTS)
	}
	if got := app.RemotePairingURL(); got != wantTS {
		t.Fatalf("expected pairing URL to prefer Tailscale, got %q", got)
	}
	if uri := app.RemotePairingURI(); !strings.Contains(uri, url.QueryEscape(wantTS)) || !strings.Contains(uri, app.RemotePairingCode()) {
		t.Fatalf("pairing URI should embed Tailscale URL and code, got %q", uri)
	}
	snap := app.ensureEngine().Snapshot()
	if snap.Host.TailscaleHost != "100.101.102.103:"+port {
		t.Fatalf("snapshot TailscaleHost=%q", snap.Host.TailscaleHost)
	}

	app.SettingsSection = settingsSecRemote
	app.OpenSettings()
	tester.Frame()
	if !tester.HasExactText(wantTS) {
		t.Fatalf("expected Settings to show Tailscale URL %q", wantTS)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "settings-mobile-sync-tailscale-light.png"), tester.Image())
	}

	codeBefore := app.RemotePairingCode()
	if err := tester.Click("LAN"); err != nil {
		t.Fatalf("click LAN segment: %v", err)
	}
	tester.Frame()
	if app.MobileSyncNetwork != mobileSyncNetworkLAN {
		t.Fatalf("expected MobileSyncNetwork=lan, got %q", app.MobileSyncNetwork)
	}
	if got := app.RemotePairingURL(); got != app.RemoteLANURL() {
		t.Fatalf("expected LAN pairing URL after switching, got %q", got)
	}
	if app.RemotePairingCode() != codeBefore || !strings.Contains(app.RemotePairingURI(), url.QueryEscape(app.RemoteLANURL())) {
		t.Fatalf("switching network must keep the code and swap the URI host, got %q", app.RemotePairingURI())
	}
	app.persistWG.Wait()
	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load saved prefs: %v", err)
	}
	if saved.MobileSyncNetwork != mobileSyncNetworkLAN {
		t.Fatalf("expected persisted mobile_sync_network=lan, got %q", saved.MobileSyncNetwork)
	}

	// A re-detection must not override the user's explicit LAN choice.
	app.refreshTailscaleStatus()
	if got := app.RemotePairingURL(); got != app.RemoteLANURL() {
		t.Fatalf("re-detect overrode LAN choice: %q", got)
	}

	if err := tester.Click("Tailscale"); err != nil {
		t.Fatalf("click Tailscale segment: %v", err)
	}
	tester.Frame()
	if got := app.RemotePairingURL(); got != wantTS {
		t.Fatalf("expected Tailscale URL after switching back, got %q", got)
	}

	if err := tester.Click("Show QR"); err != nil {
		t.Fatalf("open QR modal: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if !tester.HasText(app.t("settings.general.mobileSyncQRHintTailscale")) {
		t.Fatalf("expected Tailscale-specific QR hint in modal")
	}
	app.ThemeMode = 2
	app.Sync()
	tester.Frame()
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mobile-qr-modal-tailscale-dark.png"), tester.Image())
	}
}

func TestMobileSyncWithoutTailscaleShowsHintAndUsesLAN(t *testing.T) {
	tmp := t.TempDir()
	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = filepath.Join(tmp, "preferences.json")
	defer app.Close()
	detectCalls := 0
	app.tailscaleDetect = func(port string) remote.TailscaleStatus {
		detectCalls++
		return remote.TailscaleStatus{}
	}

	if err := app.setMobileSyncEnabledAt(true, "127.0.0.1:0", filepath.Join(tmp, "remote-devices.json")); err != nil {
		t.Fatalf("enable mobile sync: %v", err)
	}
	app.refreshTailscaleStatus()
	if app.RemoteTailscaleURL() != "" || app.RemotePairingURL() != app.RemoteLANURL() {
		t.Fatalf("expected LAN-only pairing without Tailscale, ts=%q pair=%q", app.RemoteTailscaleURL(), app.RemotePairingURL())
	}

	app.SettingsSection = settingsSecRemote
	app.OpenSettings()
	tester.Frame()
	if !tester.HasText(app.t("settings.general.mobileSyncTailscaleMissing")) {
		t.Fatalf("expected Tailscale-missing hint in Settings")
	}
	if tester.HasExactText("LAN") {
		t.Fatalf("network switch should be hidden when Tailscale is unavailable")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "settings-mobile-sync-no-tailscale-light.png"), tester.Image())
	}
}

func TestRemoteQuestionSnapshotAndAnswer(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	reply := &captureQuestionReply{pending: true}
	app.ensureEngine()
	if _, err := app.workspaceMutator().RegisterThread(context.Background(), core.Thread{
		ID: "mock-thread", Provider: string(ProviderCodex), Status: "waiting",
		Messages: []core.Message{{
			ID: "mock-message", Role: "assistant", IsStreaming: true,
			Questions: []core.Questionnaire{core.NewQuestionnaire("mock-question", []agent.QuestionItem{{
				Prompt: "Which color?", Required: true,
				Options: []agent.QuestionOption{{Number: 1, Label: "Blue"}},
			}}, reply)},
		}},
	}); err != nil {
		t.Fatalf("RegisterThread: %v", err)
	}
	app.renderThreadFromEngine("mock-thread")
	thread := app.threadByID("mock-thread")
	if thread == nil || len(thread.Messages) != 1 || len(thread.Messages[0].LiveQuestions) != 1 {
		t.Fatalf("canonical question view = %+v", thread)
	}
	auth, err := remote.NewAuthStore(filepath.Join(t.TempDir(), "remote-devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Mock phone")
	if err != nil {
		t.Fatal(err)
	}
	handler := app.RemoteHandler(auth)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	const path = "/api/v1/threads/mock-thread"
	w := request("GET", path, "")
	var detail struct {
		Messages []struct {
			Questions []struct{ ID string } `json:"questions"`
		} `json:"messages"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || len(detail.Messages) != 1 || len(detail.Messages[0].Questions) != 1 {
		t.Fatalf("pending question missing from thread detail: %s", w.Body.String())
	}
	answerPath := path + "/questions/" + detail.Messages[0].Questions[0].ID
	if w := request("POST", path+"/messages", `{"text":"Premature follow-up"}`); w.Code != http.StatusConflict {
		t.Fatalf("message during live question: status %d (%s)", w.Code, w.Body)
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"answers":[{"selected":[99]}]}`, 400},
		{`{"answers":[{"selected":[0]}]}`, 200},
		{`{"answers":[{"selected":[0]}]}`, 409},
	} {
		if w := request("POST", answerPath, tc.body); w.Code != tc.status {
			t.Fatalf("answer %s: status %d, want %d (%s)", tc.body, w.Code, tc.status, w.Body)
		}
	}
	if reply.pending || len(reply.answers) != 1 || len(thread.Messages) != 1 || len(thread.Queue) != 0 {
		t.Fatalf("answer did not resume the existing turn: %+v", reply)
	}
}

func TestDesktopPhoneAttachmentMessage(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.attachmentDir = t.TempDir()
	app.Runner = newWBContractRunner()
	setTestThreads(app, &Thread{ID: "synthetic-thread", Provider: ProviderCodex, Status: StatusReady})
	defer app.Close()

	eng := app.ensureEngine()
	msg, err := eng.SendMessage(t.Context(), "synthetic-thread", core.SendMessageInput{
		Attachments: []core.AttachmentUpload{{Name: "mock.log", Data: []byte("synthetic")}},
	})
	if err != nil || msg.AttachedSummary != "mock.log" {
		t.Fatalf("unexpected user message: %+v, %v", msg, err)
	}
	attachment := app.threads()[0].Messages[0].Attachments[0]
	if data, err := os.ReadFile(attachment.Path); err != nil || string(data) != "synthetic" {
		t.Fatalf("desktop attachment contents: %q, %v", data, err)
	}
}

func TestRemoteSendQueuesDuringActiveTurn(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.attachmentDir = t.TempDir()
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	ctx := t.Context()
	eng := app.ensureEngine()
	created, err := eng.CreateThread(ctx, core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
	if err != nil {
		t.Fatal(err)
	}
	waitTurn := func() *desktopEngineTurn {
		t.Helper()
		select {
		case turn := <-runner.turns:
			return turn
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for Engine turn")
			return nil
		}
	}
	if _, err := eng.SendMessage(ctx, created.ID, core.SendMessageInput{Text: "Start"}); err != nil {
		t.Fatal(err)
	}
	first := waitTurn()
	uiThread := app.threadByID(created.ID)
	if uiThread == nil {
		t.Fatalf("desktop did not project Engine-created thread: %+v", app.threads())
	}
	waitUntil(t, "active Engine turn projected", func() bool {
		return uiThread.Status == StatusRunning && len(uiThread.Messages) >= 2 && uiThread.Messages[len(uiThread.Messages)-1].ThinkingLive
	})
	activeBefore := uiThread.Mode
	msg, err := eng.SendMessage(ctx, created.ID, core.SendMessageInput{
		Text: "Follow-up", QuotedFiles: []string{"sample.txt"}, PermissionMode: "plan_only",
		Attachments: []core.AttachmentUpload{{Name: "queued.log", Data: []byte("synthetic")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "queued follow-up projected", func() bool {
		return len(uiThread.Queue) == 1 && uiThread.Queue[0].ID == msg.ID
	})
	if !uiThread.Messages[len(uiThread.Messages)-1].ThinkingLive {
		t.Fatal("queued follow-up ended the active turn early")
	}
	if msg.Text != "Follow-up" || msg.ID != uiThread.Queue[0].ID {
		t.Fatalf("unexpected queued message receipt: %+v", msg)
	}
	if uiThread.Mode != activeBefore {
		t.Fatalf("queued permission mode changed active turn: %q", uiThread.Mode)
	}
	detail, err := eng.ThreadByID(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Queued []core.Message `json:"queued_messages"`
	}
	if err := json.Unmarshal(payload, &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Queued) != 1 || response.Queued[0].ID != msg.ID || response.Queued[0].Text != msg.Text || response.Queued[0].AttachedSummary != "queued.log" {
		t.Fatalf("remote detail did not expose desktop queue: %s", payload)
	}
	summary := eng.Snapshot().Threads[0]
	if len(summary.QueuedMessages) != 1 || summary.QueuedMessages[0].ID != msg.ID || len(summary.Messages) != 0 {
		t.Fatalf("remote snapshot did not include the queue separately from the transcript: %+v", summary)
	}
	first.finish()
	second := waitTurn()
	wantMode := agent.NormalizePermissionMode(agent.ProviderCodex, core.ParsePermissionMode("plan_only"))
	waitUntil(t, "queued follow-up drained into Engine turn", func() bool {
		snap, err := eng.ThreadByID(created.ID)
		return err == nil && len(snap.QueuedMessages) == 0 && snap.PermissionMode == wantMode && len(snap.Messages) >= 4
	})
	waitUntil(t, "drained queued message projected to desktop", func() bool {
		if len(uiThread.Queue) != 0 || uiThread.Mode != wantMode {
			return false
		}
		for _, m := range uiThread.Messages {
			if m != nil && m.IsUser && m.Text == "Follow-up" {
				return len(m.Attachments) == 1
			}
		}
		return false
	})
	var followUp *Message
	for _, m := range uiThread.Messages {
		if m != nil && m.IsUser && m.Text == "Follow-up" {
			followUp = m
			break
		}
	}
	if followUp == nil || len(followUp.Attachments) != 1 {
		t.Fatalf("dispatched turn lost the staged attachment: %+v", followUp)
	}
	if data, err := os.ReadFile(followUp.Attachments[0].Path); err != nil || string(data) != "synthetic" {
		t.Fatalf("dispatched attachment content: %q, %v", data, err)
	}
	if queue := eng.Snapshot().Threads[0].QueuedMessages; queue == nil || len(queue) != 0 {
		t.Fatalf("remote snapshot did not publish an explicit empty queue: %#v", queue)
	}
	second.finish()
	waitUntil(t, "queued turn finished", func() bool {
		snap, err := eng.ThreadByID(created.ID)
		return err == nil && snap.Status == "ready"
	})
}

type queueActionTestRunner struct {
	mu      sync.Mutex
	steered string
	started chan struct{}
}

func (r *queueActionTestRunner) Start(_ context.Context, _ agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	var once sync.Once
	cancel := func() { once.Do(func() { close(done) }) }
	if r.started != nil {
		select {
		case r.started <- struct{}{}:
		default:
		}
	}
	return agent.NewInteractiveRunHandle(cancel, done, nil).WithSteer(func(prompt string, _ []string) bool {
		r.mu.Lock()
		r.steered = prompt
		r.mu.Unlock()
		return true
	}), nil
}

func TestRemoteQueueActions(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	runner := &queueActionTestRunner{started: make(chan struct{}, 1)}
	app.Runner = runner
	active := &Message{ID: "mock-active", ThinkingLive: true}
	thread := &Thread{
		ID: "mock-thread", Provider: ProviderCodex, Status: StatusRunning, Messages: []*Message{active},
		Queue: []QueuedMessage{{ID: "mock-first", Text: "First"}, {ID: "mock-second", Text: "Second"}, {ID: "mock-third", Text: "Third"}},
	}
	setTestThreads(app, thread)
	auth, err := remote.NewAuthStore(filepath.Join(t.TempDir(), "remote-devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Mock phone")
	if err != nil {
		t.Fatal(err)
	}
	handler := app.RemoteHandler(auth)
	request := func(id, action string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/threads/mock-thread/queue/"+id+"/"+action, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: HTTP %d, want %d: %s", action, id, w.Code, want, w.Body)
		}
	}
	request("mock-third", "promote", http.StatusOK)
	request("mock-second", "remove", http.StatusOK)
	request("mock-second", "send", http.StatusNotFound)
	snap := app.ensureEngine().Snapshot().Threads[0]
	if !snap.CanManageQueue || len(snap.QueuedMessages) != 2 || snap.QueuedMessages[0].ID != "mock-third" || snap.QueuedMessages[1].ID != "mock-first" || !active.ThinkingLive {
		t.Fatalf("unexpected queue after reorder and removal: %+v", snap)
	}
	request("mock-third", "send", http.StatusOK)
	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("queued send did not start the runner")
	}
	if active.ThinkingLive || len(thread.Queue) != 1 || thread.Queue[0].ID != "mock-first" ||
		len(thread.Messages) != 3 || thread.Messages[1].ID != "mock-third" {
		t.Fatalf("send did not interrupt and dispatch the selected item: queue=%+v messages=%+v", thread.Queue, thread.Messages)
	}

	bus := app.ensureEngine().Bus()
	seq := bus.Seq()
	request("mock-first", "send", http.StatusOK)
	replay, _, _, unsubscribe := bus.Subscribe(seq)
	defer unsubscribe()
	runner.mu.Lock()
	steered := runner.steered
	runner.mu.Unlock()
	if steered != "First" || len(thread.Queue) != 0 || thread.Messages[len(thread.Messages)-2].ID != "mock-first" {
		t.Fatalf("native steer did not dispatch the selected item: prompt=%q queue=%+v", steered, thread.Queue)
	}
	if !slices.ContainsFunc(replay, func(event core.Event) bool { return event.Kind == "message.created" }) {
		t.Fatalf("native steer did not publish the transcript change: %+v", replay)
	}
}

func TestRemoteCreateThreadKeepsSelectedModel(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	var input core.CreateThreadInput
	if err := json.Unmarshal([]byte(`{"workspace_mode":"quick","provider":"codex","model_label":"Mock Model","model_id":"mock-model","effort":"high"}`), &input); err != nil {
		t.Fatal(err)
	}
	thread, err := app.ensureEngine().CreateThread(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if thread.Model != "Mock Model" || thread.ModelID != "mock-model" || thread.Effort != "high" {
		t.Fatalf("unexpected model settings: %q / %q / %q", thread.Model, thread.ModelID, thread.Effort)
	}
}

func TestRemoteToolIncludesHookName(t *testing.T) {
	item := &ToolCallItem{ID: "mock-hook", Kind: "status", HookName: "MockEvent"}
	payload, err := json.Marshal(remoteToolForTest(item))
	if err != nil {
		t.Fatal(err)
	}
	var tool map[string]any
	if err := json.Unmarshal(payload, &tool); err != nil {
		t.Fatal(err)
	}
	if got := tool["hook_name"]; got != "MockEvent" {
		t.Fatalf("hook_name = %v, want MockEvent", got)
	}
}

func TestDesktopThreadUnreadSync(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	dir := t.TempDir()
	app.PrefsPath = filepath.Join(dir, "preferences.json")
	thread := &Thread{ID: "synthetic-thread", Provider: ProviderCodex, ModelID: "synthetic-model", Workspace: WorkspaceQuick}
	setTestThreads(app, thread)
	auth, err := remote.NewAuthStore(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Synthetic Phone")
	if err != nil {
		t.Fatal(err)
	}
	handler := app.RemoteHandler(auth)
	request := httptest.NewRequest(http.MethodPut, "/api/v1/threads/"+thread.ID+"/unread", strings.NewReader(`{"unread":true}`))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("mark unread: HTTP %d, %s", response.Code, response.Body)
	}
	var updated core.Thread
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil || !updated.Unread || updated.ModelID != "synthetic-model" {
		t.Fatalf("mark unread = %+v, %v", updated, err)
	}
	app.persistWG.Wait()
	prefs, err := config.Load(app.PrefsPath)
	if err != nil || len(prefs.Threads) != 1 || !prefs.Threads[0].Unread {
		t.Fatalf("persist unread = %+v, %v", prefs.Threads, err)
	}
	app.openThreadInPane(app.focusedPane(), thread.ID)
	request = httptest.NewRequest(http.MethodGet, "/api/v1/threads/"+thread.ID, nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	updated = core.Thread{}
	if err := json.Unmarshal(response.Body.Bytes(), &updated); response.Code != http.StatusOK || err != nil || updated.Unread {
		t.Fatalf("open thread = HTTP %d, %+v, %v", response.Code, updated, err)
	}
}

func TestDesktopRemoteProjectsTurnChangedFiles(t *testing.T) {
	msg := &Message{ID: "mock-answer", InlineDiff: &InlineDiffBlock{
		Files: []*DiffFile{newDiffFile("sample.txt", "src/sample.txt", "A", "", "sample\n")},
	}}
	data, err := json.Marshal(remoteMessageForTest(msg))
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Files []core.DiffFile `json:"changed_files"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Files) != 1 || wire.Files[0].Path != "src/sample.txt" ||
		wire.Files[0].ChangeKind != "A" || wire.Files[0].Added != 1 || len(wire.Files[0].Lines) != 0 {
		t.Fatalf("expected per-turn file summary, got %s", data)
	}
}

func TestMobileSyncSelfHostedRelayEndToEndAndUI(t *testing.T) {
	const relaySecret = "synthetic-relay-secret-99"

	relay := remote.NewRelayServer(remote.RelayServerOptions{
		Secret:            relaySecret,
		Version:           "v0.9.0-test",
		KeepAliveInterval: 2 * time.Second,
	})
	defer relay.Close()
	relayTS := httptest.NewServer(relay)
	defer relayTS.Close()

	tmp := t.TempDir()
	prefsPath := filepath.Join(tmp, "preferences.json")
	devicesPath := filepath.Join(tmp, "remote-devices.json")

	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = prefsPath
	app.WorkspaceName = "Synthetic Mac"
	defer app.Close()

	if err := app.setMobileSyncEnabledAt(true, "127.0.0.1:0", devicesPath); err != nil {
		t.Fatalf("enable mobile sync: %v", err)
	}
	if err := app.ConfigureRelay(relayTS.URL, relaySecret, true); err != nil {
		t.Fatalf("ConfigureRelay: %v", err)
	}

	frameUntil(t, tester, "test relay connection", func() bool {
		return app.RemoteRelayStatus().State == remote.RelayConnected
	})

	relayPubURL := app.RemoteRelayURL()
	if !strings.HasPrefix(relayPubURL, relayTS.URL+"/h/host-") {
		t.Fatalf("unexpected relay public URL %q", relayPubURL)
	}
	if app.RemotePairingURL() != relayPubURL {
		t.Fatalf("expected pairing URL to advertise relay %q, got %q", relayPubURL, app.RemotePairingURL())
	}

	// Secret must live in 0600 relay-secret file and never leak into preferences.json.
	app.persistWG.Wait()
	prefsBytes, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatalf("read preferences.json: %v", err)
	}
	if strings.Contains(string(prefsBytes), relaySecret) {
		t.Fatalf("relay secret leaked into preferences.json")
	}
	savedSec, err := remote.LoadRelaySecret(filepath.Join(tmp, "relay-secret"))
	if err != nil || savedSec != relaySecret {
		t.Fatalf("LoadRelaySecret = %q, %v", savedSec, err)
	}

	// Synthetic phone pairs and pulls snapshot straight through the relay tunnel.
	pairPayload, _ := json.Marshal(map[string]string{
		"code":        app.RemotePairingCode(),
		"device_name": "Synthetic Phone",
	})
	pairResp, err := http.Post(relayPubURL+"/api/v1/pair", "application/json", bytes.NewReader(pairPayload))
	if err != nil {
		t.Fatalf("pair via relay: %v", err)
	}
	defer pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusOK {
		t.Fatalf("pair via relay status = %d", pairResp.StatusCode)
	}
	var paired struct {
		Token string        `json:"token"`
		Host  core.HostInfo `json:"host"`
	}
	if err := json.NewDecoder(pairResp.Body).Decode(&paired); err != nil {
		t.Fatalf("decode pair response: %v", err)
	}
	if paired.Token == "" || paired.Host.Name != "Synthetic Mac" {
		t.Fatalf("unexpected pair payload: %+v", paired)
	}

	snapReq, _ := http.NewRequest(http.MethodGet, relayPubURL+"/api/v1/snapshot", nil)
	snapReq.Header.Set("Authorization", "Bearer "+paired.Token)
	snapResp, err := http.DefaultClient.Do(snapReq)
	if err != nil {
		t.Fatalf("snapshot via relay: %v", err)
	}
	defer snapResp.Body.Close()
	if snapResp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot via relay status = %d", snapResp.StatusCode)
	}

	// Exercise Settings -> Remote & Mobile nav click & QR Modal in both Light and Dark themes.
	app.OpenSettings()
	tester.Frame()
	if err := tester.Click(app.t("settings.nav.remote")); err != nil {
		t.Fatalf("click Remote & Mobile settings nav: %v", err)
	}
	tester.Frame()
	if !tester.HasExactText(app.t("settings.general.relayTitle")) {
		t.Fatalf("expected Settings to display relay section")
	}
	if !tester.HasExactText(app.t("settings.general.relayStatusConnected")) {
		t.Fatalf("expected Settings to display Connected relay status")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "settings-mobile-sync-relay-light.png"), tester.Image())
	}

	if err := tester.Click("Show QR"); err != nil {
		t.Fatalf("open QR modal: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if !tester.HasText(app.t("settings.general.mobileSyncQRHintRelay")) {
		t.Fatalf("expected relay-specific QR hint in modal")
	}
	app.ThemeMode = 2
	app.Sync()
	tester.Frame()
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mobile-qr-modal-relay-dark.png"), tester.Image())
	}

	// Switching to LAN inside the QR modal preserves code and swaps host.
	codeBefore := app.RemotePairingCode()
	if err := tester.Click("LAN"); err != nil {
		t.Fatalf("switch to LAN: %v", err)
	}
	tester.Frame()
	if app.RemotePairingURL() != app.RemoteLANURL() || app.RemotePairingCode() != codeBefore {
		t.Fatalf("LAN switch failed: url=%q code=%q", app.RemotePairingURL(), app.RemotePairingCode())
	}

	// Disabling relay tears down the tunnel cleanly.
	if err := app.SetRelayEnabled(false); err != nil {
		t.Fatalf("disable relay: %v", err)
	}
	if app.RemoteRelayURL() != "" || app.RemoteRelayStatus().State != remote.RelayDisconnected {
		t.Fatalf("expected relay disconnected after disabling, url=%q status=%+v", app.RemoteRelayURL(), app.RemoteRelayStatus())
	}
}

func TestMobileSyncCustomURLForwardingAndUI(t *testing.T) {
	tmp := t.TempDir()
	prefsPath := filepath.Join(tmp, "preferences.json")
	devicesPath := filepath.Join(tmp, "remote-devices.json")

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.PrefsPath = prefsPath
	app.WorkspaceName = "我的 Mac 工作站"
	defer app.Close()

	if err := app.setMobileSyncEnabledAt(true, "127.0.0.1:0", devicesPath); err != nil {
		t.Fatalf("enable mobile sync: %v", err)
	}

	// Invalid scheme is rejected cleanly and surfaced via RemoteCustomError.
	if err := app.ConfigureCustomSyncURL("ftp://home.example.com"); err == nil {
		t.Fatalf("expected error for unsupported scheme")
	}
	if app.RemoteCustomError() == "" || app.RemoteCustomURL() != "" {
		t.Fatalf("expected custom error without setting custom URL, err=%q url=%q", app.RemoteCustomError(), app.RemoteCustomURL())
	}

	// Bare IP:port (typical frp / SSH port-forward target) normalizes to http://
	// and updates the pairing URL/URI without rotating the active pairing code.
	codeBefore := app.RemotePairingCode()
	if err := app.ConfigureCustomSyncURL("198.51.100.10:18420/"); err != nil {
		t.Fatalf("ConfigureCustomSyncURL: %v", err)
	}
	const wantCustom = "http://198.51.100.10:18420"
	if app.RemoteCustomURL() != wantCustom || app.RemotePairingURL() != wantCustom {
		t.Fatalf("custom=%q pairing=%q want %q", app.RemoteCustomURL(), app.RemotePairingURL(), wantCustom)
	}
	if app.RemotePairingCode() != codeBefore {
		t.Fatalf("pairing code rotated unexpectedly: %q -> %q", codeBefore, app.RemotePairingCode())
	}
	if !strings.Contains(app.RemotePairingURI(), url.QueryEscape(wantCustom)) {
		t.Fatalf("pairing URI missing custom URL: %q", app.RemotePairingURI())
	}

	app.persistWG.Wait()
	saved, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load saved prefs: %v", err)
	}
	if saved.CustomSyncURL != wantCustom || saved.MobileSyncNetwork != mobileSyncNetworkCustom {
		t.Fatalf("persisted custom=%q net=%q", saved.CustomSyncURL, saved.MobileSyncNetwork)
	}

	// Render Settings -> Remote & Mobile in Light and Dark themes + QR modal.
	app.SettingsSection = settingsSecRemote
	app.OpenSettings()
	tester.Advance(300 * time.Millisecond)
	if !tester.HasExactText(app.t("settings.remote.customTitle")) {
		t.Fatalf("expected custom address section in Remote & Mobile settings")
	}
	if !tester.HasExactText(app.t("settings.remote.customStatusReady")) {
		t.Fatalf("expected configured status badge for custom address")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "settings-remote-custom-zh-light.png"), tester.Image())
	}

	if err := tester.Click(app.t("settings.general.mobileSyncShowQR")); err != nil {
		t.Fatalf("open QR modal: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if !tester.HasText(app.t("settings.remote.mobileSyncQRHintCustom")) {
		t.Fatalf("expected custom-specific QR hint in modal")
	}
	app.ThemeMode = 2
	app.Sync()
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mobile-qr-modal-custom-zh-dark.png"), tester.Image())
	}

	// Switch to LAN inside QR modal, then back to Custom.
	if err := tester.Click(app.t("settings.general.mobileSyncViaLAN")); err != nil {
		t.Fatalf("switch to LAN: %v", err)
	}
	tester.Frame()
	if app.RemotePairingURL() != app.RemoteLANURL() {
		t.Fatalf("expected LAN URL, got %q", app.RemotePairingURL())
	}
	if err := tester.Click(app.t("settings.remote.mobileSyncViaCustom")); err != nil {
		t.Fatalf("switch back to Custom: %v", err)
	}
	tester.Frame()
	if app.RemotePairingURL() != wantCustom {
		t.Fatalf("expected Custom URL after switching back, got %q", app.RemotePairingURL())
	}

	// Clearing custom URL falls back cleanly to LAN and persists empty value.
	if err := app.ConfigureCustomSyncURL(""); err != nil {
		t.Fatalf("clear custom URL: %v", err)
	}
	if app.RemoteCustomURL() != "" || app.RemotePairingURL() != app.RemoteLANURL() {
		t.Fatalf("expected LAN fallback after clear, custom=%q pairing=%q", app.RemoteCustomURL(), app.RemotePairingURL())
	}
}

func TestCanceledDiffRefreshDoesNotStartWork(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	th := a.activeThread()
	th.WorktreePath = t.TempDir()
	promoteTestThread(a, th)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a.seedThreadViewForTest(th)
	eng := a.ensureEngine()
	if _, err := eng.RefreshThreadDiffs(ctx, th.ID); err != context.Canceled {
		t.Fatalf("canceled refresh should exit before starting Git, got %v", err)
	}
}

func TestRemoteWorkspaceModes(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	defer a.Close()
	th := a.activeThread()
	th.Provider, th.WorktreePath = ProviderOpenCode, t.TempDir()
	a.applySessionConfig(th, &Message{}, &agent.SessionConfig{Modes: []agent.PermissionOption{{ID: "allow-all", Label: "Sample"}, {ID: "plan", Label: "Review"}}})
	remote := a.remoteThreadForTest(th, nil, true)
	if len(remote.Permissions) < 2 || remote.Permissions[0].ID != "opencode:allow-all" || remote.Permissions[1].ID != "plan" {
		t.Fatalf("remote modes=%v", remote.Permissions)
	}
	th.WorktreePath = t.TempDir()
	if got := a.remoteThreadForTest(th, nil, false); len(got.Permissions) != 0 {
		t.Fatalf("other workspace modes=%v", got.Permissions)
	}
}

func TestDesktopRemoteBotApprovalBridge(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	defer a.Close()

	mgr, err := bots.NewManager(filepath.Join(t.TempDir(), "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	a.InitBotsManager(mgr)
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "Bridge Bot"})
	if err != nil {
		t.Fatal(err)
	}

	// Direction 1: Remote -> Desktop via core.Engine.ResolveBotApproval.
	desktopAllow := make(chan bool, 1)
	a.handleBotStreamApproval("bot::"+b.ID+"::"+b.Chats[0].ID, agent.Event{
		Kind:             agent.EventApproval,
		ApprovalID:       "ap-ui-1",
		ApprovalHeadline: "Run synthetic check",
	}, func(allow bool) {
		desktopAllow <- allow
	})
	liveBot := mgr.BotByID(b.ID)
	if liveBot == nil || len(liveBot.Items) == 0 {
		t.Fatal("expected Needs-You item from handleBotStreamApproval")
	}
	streamItem := liveBot.Items[0]
	eng := a.ensureEngine()
	if !eng.ResolveBotApproval(context.Background(), b.ID, streamItem.ID, streamItem.HookApprovalID, true) {
		t.Fatal("expected ResolveBotApproval to resolve Desktop-owned stream approval")
	}
	select {
	case got := <-desktopAllow:
		if !got {
			t.Fatal("expected desktop approval callback to receive allow=true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for desktop approval callback")
	}

	// Direction 2: Desktop -> Resident via resolveBotItem forwarding over DesktopClient.
	sockDir, err := os.MkdirTemp("", "cove-bot-ap-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	prefsPath := filepath.Join(sockDir, "preferences.json")
	bgDir := filepath.Join(sockDir, "background")
	if err := os.MkdirAll(bgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(bgDir, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	type forwardedReq struct {
		BotID  string `json:"bot_id"`
		ItemID string `json:"item_id"`
		Allow  bool   `json:"allow"`
	}
	gotForward := make(chan forwardedReq, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /bots/resolve-approval", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Cove-Desktop-Protocol", "1")
		var payload forwardedReq
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotForward <- payload
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resolved":true}`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	a.resident = &residentDesktop{client: remote.NewDesktopClient(prefsPath, "")}

	residentItem, err := mgr.CreateItem(b.ID, bots.BotItem{
		Kind:        bots.ItemKindApproval,
		Status:      bots.ItemNeedsYou,
		Title:       "Approve resident command",
		Detail:      "rm -rf ./out",
		Suggestions: []string{"Approve", "Deny"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.resolveBotItem(mgr.BotByID(b.ID), residentItem, "Deny")

	select {
	case got := <-gotForward:
		if got.BotID != b.ID || got.ItemID != residentItem.ID || got.Allow {
			t.Fatalf("unexpected forwarded resident approval: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Desktop to forward resident approval")
	}
}

func TestRemoteWorkspaceModesPublishesThreadUpdated(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th := a.activeThread()
	dir := t.TempDir()
	th.Workspace = WorkspaceQuick
	th.Provider, th.WorktreePath, th.SessionID = ProviderOpenCode, dir, "mock-sess"
	th.Messages = nil
	promoteTestThread(a, th)

	runner := newWBContractRunner()
	a.Runner = runner
	a.seedThreadViewForTest(th)
	eng := a.ensureEngine()

	bus := a.ensureRemoteBus()
	_, _, events, unsub := bus.Subscribe(bus.Seq())
	defer unsub()

	// 1. Live Engine EventSessionConfig with workspace modes publishes thread.updated.
	runner.onStart = func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) {
		emit(agent.Event{
			Kind:      agent.EventSessionConfig,
			SessionID: th.SessionID,
			SessionConfig: &agent.SessionConfig{
				Modes: []agent.PermissionOption{{ID: "allow-all", Label: "Sample"}, {ID: "plan", Label: "Review"}},
			},
		})
		emit(agent.Event{Kind: agent.EventDone})
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, core.SendMessageInput{Text: "configure"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	var got core.Event
	frameUntil(t, tester, "Engine EventSessionConfig thread.updated", func() bool {
		for {
			select {
			case ev := <-events:
				if ev.Kind == "thread.updated" {
					got = ev
					return true
				}
			default:
				return false
			}
		}
	})
	if engineEventThreadID(got.Payload) != th.ID {
		t.Fatalf("unexpected remote event from EventSessionConfig: %+v", got)
	}

	// 2. Desktop-originated workspace mode refresh updates Engine permissions and
	// publishes thread.updated through the Engine mutation path.
	a.applySessionConfig(th, &Message{}, &agent.SessionConfig{
		Modes: []agent.PermissionOption{{ID: "custom", Label: "Custom Agent"}, {ID: "plan", Label: "Review"}},
	})
	var refreshed core.Event
	frameUntil(t, tester, "UI workspace modes thread.updated", func() bool {
		for {
			select {
			case ev := <-events:
				if ev.Kind == "thread.updated" {
					refreshed = ev
					return true
				}
			default:
				return false
			}
		}
	})
	if engineEventThreadID(refreshed.Payload) != th.ID {
		t.Fatalf("unexpected remote event from desktop workspace modes: %+v", refreshed)
	}
	canonical, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(canonical.Permissions) == 0 || canonical.Permissions[0].ID != "opencode:custom" {
		t.Fatalf("Engine permissions = %+v", canonical.Permissions)
	}
}
