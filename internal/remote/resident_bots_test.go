package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/config"
	"cove/internal/core"
)

func TestResidentBotVisibility(t *testing.T) {
	t.Setenv("COVE_DISABLE_KEYCHAIN", "1")
	t.Setenv("COVE_BOTS_DIR", "")
	path := shortPreferences(t)
	root := filepath.Join(filepath.Dir(path), "bots")
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ok":true,"result":[]}`) }))
	defer mock.Close()
	desktop, err := bots.NewManager(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	bot, err := desktop.CreateBot(bots.CreateBotInput{Name: "Synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := NewAuthStore("")
	host, err := newResident(core.Options{PrefsPath: path}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()
	m := host.botsMgr
	if m == nil || m.Store().Root() != root || m.BotByID(bot.ID) == nil {
		t.Fatal("resident did not load desktop bots")
	}
	_, err = desktop.ConfigureConnector(bot.ID, bots.ConnectorConfig{Kind: bots.ConnectorTelegram, Enabled: true, Settings: map[string]string{"api_base": mock.URL}}, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	second, err := desktop.CreateBot(bots.CreateBotInput{Name: "SyntheticTwo"})
	if err != nil {
		t.Fatal(err)
	}
	syncBots := func(want int) {
		t.Helper()
		if _, err := host.client.Sync(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		if m.BotByID(second.ID) == nil || m.Connectors().ActiveCount() != want {
			t.Fatalf("resident has %d bots and %d active connectors, want 2 and %d", len(m.Bots()), m.Connectors().ActiveCount(), want)
		}
	}
	syncBots(1)
	if _, err := desktop.TogglePause(bot.ID); err != nil {
		t.Fatal(err)
	}
	syncBots(0)
	if _, err := desktop.TogglePause(bot.ID); err != nil {
		t.Fatal(err)
	}
	syncBots(1)
	lease, err := host.client.Attach(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	off := false
	if err := lease.Save(config.WorkspaceUpdate{Index: config.Preferences{BotsResidentEnabled: &off}}); err != nil {
		t.Fatal(err)
	}
	syncBots(1)
	lease.Close()
	<-host.detached()
	syncBots(0)
	next, err := host.client.Attach(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	syncBots(1)
	if err := desktop.RemoveConnector(bot.ID, bots.ConnectorTelegram); err != nil {
		t.Fatal(err)
	}
	syncBots(0)
}

type desktopBotApprovalCall struct {
	botID          string
	itemID         string
	hookApprovalID string
	allow          bool
}

type desktopAttachedTestBackend struct {
	WorkspaceBackend
	repos     []core.Repo
	agents    []core.AgentInfo
	onResolve func(desktopBotApprovalCall) bool
}

func (b *desktopAttachedTestBackend) Snapshot() core.Snapshot {
	return core.Snapshot{
		Host:   core.HostInfo{Name: "desktop-attached", Version: "dev"},
		Repos:  b.repos,
		Agents: b.agents,
	}
}

func (b *desktopAttachedTestBackend) ResolveBotApproval(_ context.Context, botID, itemID, hookApprovalID string, allow bool) bool {
	if b.onResolve != nil {
		return b.onResolve(desktopBotApprovalCall{
			botID:          botID,
			itemID:         itemID,
			hookApprovalID: hookApprovalID,
			allow:          allow,
		})
	}
	return false
}

func TestResidentDesktopAttachedBotsReposAndWorker(t *testing.T) {
	t.Setenv("COVE_DISABLE_KEYCHAIN", "1")
	t.Setenv("COVE_BOTS_DIR", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	path := shortPreferences(t)
	botsRoot := filepath.Join(filepath.Dir(path), "bots")

	// Create one valid committed git repo and one empty git repo (no commits -> worktree creation fails).
	tmp := t.TempDir()
	alphaRepo := filepath.Join(tmp, "alpha-repo")
	if err := os.MkdirAll(alphaRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s failed: %s (%v)", args, dir, out, err)
		}
	}
	runGit(alphaRepo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(alphaRepo, "hello.txt"), []byte("synthetic\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(alphaRepo, "add", "hello.txt")
	runGit(alphaRepo, "commit", "-m", "initial")

	brokenRepo := filepath.Join(tmp, "broken-repo")
	if err := os.MkdirAll(brokenRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	// Corrupted .git pointer so repo looks like a git checkout but git worktree add fails.
	if err := os.WriteFile(filepath.Join(brokenRepo, ".git"), []byte("gitdir: /nonexistent/cove-broken-gitdir\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dupOne := filepath.Join(tmp, "one", "dup")
	dupTwo := filepath.Join(tmp, "two", "dup")

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(5*time.Minute), "Synthetic Mobile")
	if err != nil {
		t.Fatal(err)
	}

	host, err := newResident(core.Options{PrefsPath: path, HostName: "resident-host"}, auth, stubRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()

	lease, err := host.client.Attach(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()

	// Confirm resident drained its headless engine while desktop is attached.
	host.transition.Lock()
	engIsNil := host.engine == nil
	host.transition.Unlock()
	if !engIsNil {
		t.Fatal("expected resident engine to be nil while desktop is attached")
	}

	lease.Serve(&desktopAttachedTestBackend{
		repos: []core.Repo{
			{ID: "r-broken", Name: "broken-repo", Path: brokenRepo},
			{ID: "r-alpha", Name: "alpha-repo", Path: alphaRepo},
			{ID: "r-dup-1", Name: "dup", Path: dupOne},
			{ID: "r-dup-2", Name: "dup", Path: dupTwo},
		},
		agents: []core.AgentInfo{
			{ID: "claude", Name: "Claude", Enabled: true, Installed: true},
			{ID: "codex", Name: "Codex", Enabled: true, Installed: false},
		},
	})

	// Create a bot from a peer manager (simulating Desktop or CLI) without syncing resident manually.
	desktopMgr, err := bots.NewManager(botsRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	peerBot, err := desktopMgr.CreateBot(bots.CreateBotInput{
		Name:         "Peer Attached Bot",
		AllowedRepos: []string{"alpha-repo", "broken-repo"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. GET /api/v1/bots/snapshot while h.engine == nil must return Desktop repos & peer-created bot.
	snapReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/bots/snapshot", nil)
	snapReq.Header.Set("Authorization", "Bearer "+token)
	snapRec := httptest.NewRecorder()
	host.ServeHTTP(snapRec, snapReq)
	if snapRec.Code != http.StatusOK {
		t.Fatalf("bots snapshot status=%d body=%s", snapRec.Code, snapRec.Body.String())
	}
	var snap BotsSnapshot
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	wantRepos := []string{"broken-repo", "alpha-repo", dupOne, dupTwo}
	if !slices.Equal(snap.Repos, wantRepos) {
		t.Fatalf("BotsSnapshot.Repos = %v, want %v", snap.Repos, wantRepos)
	}
	if len(snap.Agents) != 2 || snap.Agents[0].ID != "claude" || !snap.Agents[0].Installed || snap.Agents[1].ID != "codex" || snap.Agents[1].Installed {
		t.Fatalf("BotsSnapshot.Agents = %+v, want claude(installed) and codex(not installed)", snap.Agents)
	}
	if len(snap.Bots) != 1 || snap.Bots[0].ID != peerBot.ID {
		t.Fatalf("BotsSnapshot.Bots did not sync peer-created bot: %+v", snap.Bots)
	}

	// 2. POST /api/v1/bots/{id}/workers must resolve repo name from Desktop and create a real git worktree.
	wkPayload, _ := json.Marshal(BotWorkerInput{Repo: "alpha-repo", Prompt: "Fix synthetic bug"})
	wkReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/bots/"+peerBot.ID+"/workers", bytes.NewReader(wkPayload))
	wkReq.Header.Set("Authorization", "Bearer "+token)
	wkRec := httptest.NewRecorder()
	host.ServeHTTP(wkRec, wkReq)
	if wkRec.Code != http.StatusCreated {
		t.Fatalf("dispatch worker status=%d body=%s", wkRec.Code, wkRec.Body.String())
	}
	var wk bots.BotWorker
	if err := json.Unmarshal(wkRec.Body.Bytes(), &wk); err != nil {
		t.Fatal(err)
	}
	if wk.RepoPath != alphaRepo {
		t.Fatalf("worker RepoPath = %q, want %q", wk.RepoPath, alphaRepo)
	}
	if _, err := os.Stat(filepath.Join(wk.WorktreePath, "hello.txt")); err != nil {
		t.Fatalf("expected real git worktree at %q with hello.txt: %v", wk.WorktreePath, err)
	}

	// 3. Resident CLI WorkerLauncher (DispatchWorker) must also resolve repo name while Desktop is attached.
	cliWk, err := host.botsMgr.DispatchWorker(peerBot.ID, "", "alpha-repo", "CLI synthetic task")
	if err != nil {
		t.Fatalf("DispatchWorker while attached: %v", err)
	}
	if cliWk.RepoPath != alphaRepo {
		t.Fatalf("CLI worker RepoPath = %q, want %q", cliWk.RepoPath, alphaRepo)
	}
	if _, err := os.Stat(filepath.Join(cliWk.WorktreePath, "hello.txt")); err != nil {
		t.Fatalf("expected real git worktree for CLI worker at %q: %v", cliWk.WorktreePath, err)
	}

	// 4. When git.CreateWorktree fails on a real git repo (no commits), launchWorker must return an error.
	badPayload, _ := json.Marshal(BotWorkerInput{Repo: "broken-repo", Prompt: "Should fail worktree"})
	badReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/bots/"+peerBot.ID+"/workers", bytes.NewReader(badPayload))
	badReq.Header.Set("Authorization", "Bearer "+token)
	badRec := httptest.NewRecorder()
	host.ServeHTTP(badRec, badReq)
	if badRec.Code == http.StatusCreated {
		t.Fatalf("expected worktree failure on broken git repo to return error, got 201: %s", badRec.Body.String())
	}
}

func TestResidentDesktopCrossProcessBotApprovals(t *testing.T) {
	t.Setenv("COVE_DISABLE_KEYCHAIN", "1")
	t.Setenv("COVE_BOTS_DIR", "")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	path := shortPreferences(t)
	botsRoot := filepath.Join(filepath.Dir(path), "bots")

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(5*time.Minute), "Synthetic Mobile")
	if err != nil {
		t.Fatal(err)
	}

	runner := &approvalTestRunner{
		safeDecision:     make(chan agent.ApprovalDecision, 1),
		externalDecision: make(chan agent.ApprovalDecision, 1),
	}
	host, err := newResident(core.Options{PrefsPath: path, HostName: "resident-host"}, auth, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()

	lease, err := host.client.Attach(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()

	desktopResolved := make(chan desktopBotApprovalCall, 1)
	lease.Serve(&desktopAttachedTestBackend{
		onResolve: func(call desktopBotApprovalCall) bool {
			desktopResolved <- call
			return true
		},
	})

	// Wait for the server-side attach transition to finish installing the public
	// handler so we verify 404 rather than racing the 503 switching window.
	host.transition.Lock()
	host.transition.Unlock()

	// Public API must not expose the internal yamux approval bridge endpoint.
	privReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/internal/bots/resolve-approval", bytes.NewBufferString(`{"item_id":"x","allow":true}`))
	privReq.Header.Set("Authorization", "Bearer "+token)
	privRec := httptest.NewRecorder()
	host.ServeHTTP(privRec, privReq)
	if privRec.Code != http.StatusNotFound {
		t.Fatalf("internal approval endpoint must return 404 on public handler, got %d", privRec.Code)
	}

	desktopMgr, err := bots.NewManager(botsRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	bot, err := desktopMgr.CreateBot(bots.CreateBotInput{Name: "Approval Bridge Bot", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}

	// Direction 1: Remote resolves a Desktop-started approval item -> Resident forwards over yamux to Desktop.
	desktopItem, err := desktopMgr.CreateItem(bot.ID, bots.BotItem{
		Kind:           bots.ItemKindApproval,
		Status:         bots.ItemNeedsYou,
		Title:          "Approve desktop tool",
		Detail:         "rm -rf ./tmp",
		HookApprovalID: "stream:desktop-ap-1",
		Suggestions:    []string{"Approve", "Deny"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/bots/"+bot.ID+"/items/"+desktopItem.ID+"/resolve", bytes.NewBufferString(`{"decision":"Approve"}`))
	resReq.Header.Set("Authorization", "Bearer "+token)
	resRec := httptest.NewRecorder()
	host.ServeHTTP(resRec, resReq)
	if resRec.Code != http.StatusOK {
		t.Fatalf("remote resolve status=%d body=%s", resRec.Code, resRec.Body.String())
	}
	select {
	case got := <-desktopResolved:
		if got.botID != bot.ID || got.itemID != desktopItem.ID || got.hookApprovalID != "stream:desktop-ap-1" || !got.allow {
			t.Fatalf("unexpected forwarded desktop approval: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Resident to forward remote approval to Desktop")
	}

	// Direction 2: Desktop resolves a Resident-started approval item -> Desktop notifies Resident over core.sock.
	msgPayload, _ := json.Marshal(BotMessageInput{Text: "Run cleanup"})
	msgReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/bots/"+bot.ID+"/chats/"+bot.Chats[0].ID+"/messages", bytes.NewReader(msgPayload))
	msgReq.Header.Set("Authorization", "Bearer "+token)
	msgRec := httptest.NewRecorder()
	host.ServeHTTP(msgRec, msgReq)
	if msgRec.Code != http.StatusAccepted {
		t.Fatalf("send chat message status=%d body=%s", msgRec.Code, msgRec.Body.String())
	}

	select {
	case dec := <-runner.safeDecision:
		if dec != agent.ApprovalAllowOnce {
			t.Fatalf("safe decision = %v, want AllowOnce", dec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for safe auto-approval")
	}

	// Wait for Resident's external approval item to appear on disk and be observed by Desktop's peer manager.
	var residentItemID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		desktopMgr.SyncWorkspace()
		if b := desktopMgr.BotByID(bot.ID); b != nil {
			for _, it := range b.Items {
				if it.Status == bots.ItemNeedsYou && it.Kind == bots.ItemKindApproval && it.ID != desktopItem.ID {
					residentItemID = it.ID
					break
				}
			}
		}
		if residentItemID != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if residentItemID == "" {
		t.Fatal("timed out waiting for Resident approval item on disk")
	}

	if _, err := desktopMgr.ResolveItem(bot.ID, residentItemID, "Approve"); err != nil {
		t.Fatalf("desktop ResolveItem: %v", err)
	}
	if err := host.client.ResolveBotApproval(ctx, bot.ID, residentItemID, true); err != nil {
		t.Fatalf("DesktopClient.ResolveBotApproval: %v", err)
	}
	select {
	case dec := <-runner.externalDecision:
		if dec != agent.ApprovalAllowOnce {
			t.Fatalf("resident external decision = %v, want AllowOnce", dec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Resident approval callback to unblock after Desktop resolution")
	}
}

func TestResidentBotExecutorBlocksErrorsAndOutcome(t *testing.T) {
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	bot := &bots.Bot{ID: "mock", Provider: "pi"}

	t.Run("replace-block-and-retry-clear", func(t *testing.T) {
		execFn := newResidentBotExecutor(scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventText, BlockID: "b-1", Text: "stale partial"},
			{Kind: agent.EventText, BlockID: "b-1", Text: "", ReplaceBlock: true},
			{Kind: agent.EventText, BlockID: "b-2", Text: "draft"},
			{Kind: agent.EventText, BlockID: "b-2", Text: "clean output", ReplaceBlock: true},
			{Kind: agent.EventDone},
		}}, mgr)
		out, err := execFn(t.Context(), bot, "synthetic task", t.TempDir())
		if err != nil || out != "clean output" {
			t.Fatalf("got (%q, %v), want (%q, nil)", out, err, "clean output")
		}
	})

	t.Run("error-after-partial-text-returns-error", func(t *testing.T) {
		execFn := newResidentBotExecutor(scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventText, Text: "partial answer before crash"},
			{Kind: agent.EventError, Err: "upstream rate limit"},
			{Kind: agent.EventDone, Outcome: agent.TurnFailed},
		}}, mgr)
		out, err := execFn(t.Context(), bot, "synthetic task", t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "upstream rate limit") || out != "" {
			t.Fatalf("expected error with empty output, got (%q, %v)", out, err)
		}
	})

	t.Run("error-text-fallback-after-partial-text", func(t *testing.T) {
		execFn := newResidentBotExecutor(scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventText, Text: "partial"},
			{Kind: agent.EventError, Text: "fallback error detail"},
			{Kind: agent.EventDone},
		}}, mgr)
		_, err := execFn(t.Context(), bot, "synthetic task", t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "fallback error detail") {
			t.Fatalf("expected fallback error detail, got %v", err)
		}
	})

	t.Run("outcome-without-event-error-returns-error", func(t *testing.T) {
		execFn := newResidentBotExecutor(scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventText, Text: "truncated reply"},
			{Kind: agent.EventDone, Outcome: agent.TurnInterrupted},
		}}, mgr)
		out, err := execFn(t.Context(), bot, "synthetic task", t.TempDir())
		if err == nil || !strings.Contains(err.Error(), string(agent.TurnInterrupted)) || out != "" {
			t.Fatalf("expected outcome error, got (%q, %v)", out, err)
		}
	})

	t.Run("drops-pre-tool-narration-for-silent-replies", func(t *testing.T) {
		execFn := newResidentBotExecutor(scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventText, Text: "I will verify pending items first."},
			{Kind: agent.EventToolStart, ToolID: "t1", ToolLabel: "shell"},
			{Kind: agent.EventToolEnd, ToolID: "t1"},
			{Kind: agent.EventText, Text: "OK"},
			{Kind: agent.EventDone},
		}}, mgr)
		out, err := execFn(t.Context(), bot, "synthetic task", t.TempDir())
		if err != nil || out != "OK" {
			t.Fatalf("got (%q, %v), want (%q, nil)", out, err, "OK")
		}
	})

	t.Run("drops-pre-tool-narration-when-no-post-tool-text", func(t *testing.T) {
		execFn := newResidentBotExecutor(scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventText, Text: "Checking inbox with verify workflow."},
			{Kind: agent.EventToolStart, ToolID: "t1", ToolLabel: "mcp"},
			{Kind: agent.EventToolEnd, ToolID: "t1"},
			{Kind: agent.EventDone},
		}}, mgr)
		out, err := execFn(t.Context(), bot, "synthetic task", t.TempDir())
		if err != nil || out != "" {
			t.Fatalf("got (%q, %v), want (\"\", nil)", out, err)
		}
	})
}
