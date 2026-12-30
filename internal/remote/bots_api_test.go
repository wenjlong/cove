package remote

import (
	"context"
	"encoding/json"
	"errors"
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
	"cove/internal/core"
	"cove/internal/harnessfixture"
	"cove/internal/i18n"
)

func TestRemoteBotsAuthAndUnsupported(t *testing.T) {
	ctx := context.Background()
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	// Server without SetBots simulates an older cove-serve host.
	srv := NewServer(nil, auth)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Unauthenticated request must fail with ErrUnauthorized.
	unauth := Host{URL: ts.URL}
	if _, err := unauth.BotsSnapshot(ctx); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized without token, got %v", err)
	}

	h, err := PairHost(ctx, ts.URL, code, "Synthetic Desktop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.BotsSnapshot(ctx); !errors.Is(err, ErrBotsUnsupported) {
		t.Fatalf("expected ErrBotsUnsupported on legacy server, got %v", err)
	}
	if err := h.WatchBots(ctx, func(string) {}); !errors.Is(err, ErrBotsUnsupported) {
		t.Fatalf("expected WatchBots ErrBotsUnsupported on legacy server, got %v", err)
	}
}

func TestRemoteBotsFullLifecycleAndSSE(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tmp := t.TempDir()
	mgr, err := bots.NewManager(filepath.Join(tmp, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCodeWithScopes(5*time.Minute, []string{ScopeAdmin})
	srv := NewServer(nil, auth)
	srv.SetBots(mgr, stubRunner{})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	h, err := PairHost(ctx, ts.URL, code, "Synthetic Desktop")
	if err != nil {
		t.Fatal(err)
	}

	// Start SSE watcher and wait for ready event.
	events := make(chan string, 64)
	watchCtx, cancelWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		_ = h.WatchBots(watchCtx, func(kind string) {
			select {
			case events <- kind:
			default:
			}
		})
	}()
	defer func() {
		cancelWatch()
		<-watchDone
	}()

	waitEvent := func(want string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-events:
				if ev == want {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for SSE event %q", want)
			}
		}
	}
	waitEvent("bots.ready")

	// Create a synthetic git repo so we can exercise remote Worker + Diff too.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repoDir := filepath.Join(tmp, "sample-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, out, err)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "hello.txt")
	runGit("commit", "-m", "initial")

	// 1. CreateBot & verify SSE invalidation + full wire snapshot (including Chats & Soul).
	created, err := h.CreateBot(ctx, bots.CreateBotInput{
		Name:         "PR Reviewer",
		Avatar:       "whale",
		Purpose:      "Review pull requests",
		Provider:     "claude",
		WelcomeText:  "Ready to review.",
		OwnerName:    "Owner",
		AllowedRepos: []string{repoDir},
	})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	if len(created.Chats) == 0 {
		t.Fatalf("expected CreateBot wire response to include Home chat")
	}
	waitEvent("bots.changed")

	snap, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatalf("BotsSnapshot: %v", err)
	}
	if len(snap.Bots) != 1 || snap.Bots[0].ID != created.ID || len(snap.Bots[0].Chats) == 0 {
		t.Fatalf("unexpected bots snapshot: %+v", snap.Bots)
	}

	if err := h.ChangeBotGoal(ctx, created.ID, bots.GoalChange{Action: "create", Objective: "Track mock issues"}); err != nil {
		t.Fatal(err)
	}
	snap, err = h.BotsSnapshot(ctx)
	if err != nil || len(snap.Goals[created.ID].Goals) != 1 || snap.Goals[created.ID].Goals[0].Objective != "Track mock issues" {
		t.Fatal(snap.Goals, err)
	}
	if err := h.ChangeBotGoal(ctx, created.ID, bots.GoalChange{Action: "pause", ID: snap.Goals[created.ID].Goals[0].ID}); err != nil {
		t.Fatal(err)
	}
	if mgr.GoalBoards()[created.ID].Goals[0].Status != "paused" {
		t.Fatal("remote pause not applied")
	}
	if err := h.ChangeBotGoal(ctx, created.ID, bots.GoalChange{Action: "answer", ID: snap.Goals[created.ID].Goals[0].ID, Text: "Use staging"}); err != nil {
		t.Fatal(err)
	}
	if g := mgr.GoalBoards()[created.ID].Goals[0]; g.Status != "active" || g.Answer != "Use staging" || g.Ask != "" {
		t.Fatalf("remote answer not applied: %+v", g)
	}
	if err := h.ChangeBotGoal(ctx, created.ID, bots.GoalChange{Action: "answer", ID: snap.Goals[created.ID].Goals[0].ID, Text: "  "}); err == nil {
		t.Fatal("remote empty answer should fail")
	}
	// 2. PatchBot (soul, avatar, permission, toggle upkeep).
	soul := "# Custom Soul\nBe concise."
	avatar := "owl"
	perm := "acceptEdits"
	toggle := "look_around"
	patched, err := h.PatchBot(ctx, created.ID, BotPatchInput{
		Soul:           &soul,
		Avatar:         &avatar,
		PermissionMode: &perm,
		ToggleUpkeep:   &toggle,
	})
	if err != nil {
		t.Fatalf("PatchBot: %v", err)
	}
	if patched.Avatar != "owl" || patched.PermissionMode != "acceptEdits" || !patched.LookAround || patched.Soul != soul {
		t.Fatalf("PatchBot did not persist/return fields: avatar=%q perm=%q lookAround=%v soul=%q",
			patched.Avatar, patched.PermissionMode, patched.LookAround, patched.Soul)
	}

	// 3. ToggleBotPause twice.
	paused, err := h.ToggleBotPause(ctx, created.ID)
	if err != nil || !paused {
		t.Fatalf("ToggleBotPause(1): paused=%v err=%v", paused, err)
	}
	paused, err = h.ToggleBotPause(ctx, created.ID)
	if err != nil || paused {
		t.Fatalf("ToggleBotPause(2): paused=%v err=%v", paused, err)
	}

	// 4. CreateBotChat, SendBotChatMessage (streaming via stubRunner), ResetBotChat, DeleteBotChat.
	ch, err := h.CreateBotChat(ctx, created.ID, "Release Check")
	if err != nil {
		t.Fatalf("CreateBotChat: %v", err)
	}
	if err := h.SendBotChatMessage(ctx, created.ID, ch.ID, "Check latest build"); err != nil {
		t.Fatalf("SendBotChatMessage: %v", err)
	}
	var gotReply bool
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s, err := h.BotsSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range s.Bots {
			if b.ID != created.ID {
				continue
			}
			for _, c := range b.Chats {
				if c.ID != ch.ID {
					continue
				}
				for _, m := range c.Messages {
					if m.Kind == "assistant" && strings.Contains(m.Text, "Synthetic remote reply") && !m.Streaming {
						gotReply = true
					}
				}
			}
		}
		if gotReply {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !gotReply {
		t.Fatalf("timed out waiting for streamed remote bot assistant reply")
	}
	if err := h.ResetBotChat(ctx, created.ID, ch.ID); err != nil {
		t.Fatalf("ResetBotChat: %v", err)
	}
	if err := h.DeleteBotChat(ctx, created.ID, ch.ID); err != nil {
		t.Fatalf("DeleteBotChat: %v", err)
	}

	// 5. ResolveBotItem (Needs you).
	item, err := mgr.CreateItem(created.ID, bots.BotItem{
		Kind:        bots.ItemKindDecision,
		Status:      bots.ItemNeedsYou,
		Title:       "Approve release branch push?",
		Detail:      "All checks green.",
		Suggestions: []string{"Approve", "Decline"},
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}
	if err := h.ResolveBotItem(ctx, created.ID, item.ID, "Approve"); err != nil {
		t.Fatalf("ResolveBotItem: %v", err)
	}
	if b := mgr.BotByID(created.ID); b == nil || len(b.Items) == 0 || b.Items[0].Status != bots.ItemClosed {
		t.Fatalf("expected item to be closed after resolve, got %+v", b.Items)
	}

	// 6. Automations CRUD + Toggle + Run (including SilentWhenOK round-trip).
	au, err := h.AddBotAutomation(ctx, created.ID, bots.Automation{
		Title:        "Morning Digest",
		Trigger:      "Schedule",
		CronExpr:     "0 9 * * 1-5",
		Schedule:     "Weekdays 09:00",
		Prompt:       "Summarize open PRs",
		SilentWhenOK: true,
		Enabled:      false,
	})
	if err != nil {
		t.Fatalf("AddBotAutomation: %v", err)
	}
	if !au.SilentWhenOK {
		t.Fatalf("AddBotAutomation lost SilentWhenOK: %+v", au)
	}
	en, err := h.ToggleBotAutomation(ctx, created.ID, au.ID)
	if err != nil || !en {
		t.Fatalf("ToggleBotAutomation: enabled=%v err=%v", en, err)
	}
	au.Title = "Updated Digest"
	au.SilentWhenOK = false
	if updated, err := h.UpdateBotAutomation(ctx, created.ID, au.ID, au); err != nil || updated.Title != "Updated Digest" || updated.SilentWhenOK {
		t.Fatalf("UpdateBotAutomation: %+v err=%v", updated, err)
	}
	if err := h.RunBotAutomation(ctx, created.ID, au.ID); err != nil {
		t.Fatalf("RunBotAutomation: %v", err)
	}
	if err := h.DeleteBotAutomation(ctx, created.ID, au.ID); err != nil {
		t.Fatalf("DeleteBotAutomation: %v", err)
	}

	// 7. Memory CRUD + TidyUp + Undo.
	mem1, err := h.AddBotMemory(ctx, created.ID, "Always run go test -count=1 before PR")
	if err != nil {
		t.Fatalf("AddBotMemory(1): %v", err)
	}
	if _, err := h.AddBotMemory(ctx, created.ID, "Always run go test -count=1 before PR"); err != nil {
		t.Fatalf("AddBotMemory(2): %v", err)
	}
	if err := h.UpdateBotMemory(ctx, created.ID, mem1.ID, "  Updated\n- sample  "); err != nil {
		t.Fatal(err)
	}
	updated, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := mem1
	want.Fact = "Updated\n- sample"
	if got := updated.Bots[0].Memories[1]; got != want {
		t.Fatalf("edited memory = %+v, want %+v", got, want)
	}
	if err := h.UpdateBotMemory(ctx, created.ID, mem1.ID, " "); err == nil {
		t.Fatal("accepted empty fact")
	}
	if err := h.UpdateBotMemory(ctx, created.ID, "missing", "another"); err == nil {
		t.Fatal("edited missing memory")
	}
	if err := h.UpdateBotMemory(ctx, created.ID, mem1.ID, mem1.Fact); err != nil {
		t.Fatal(err)
	}
	if _, err := h.TidyUpBotMemory(ctx, created.ID); err != nil {
		t.Fatalf("TidyUpBotMemory: %v", err)
	}
	if err := h.UndoBotMemoryTidyUp(ctx, created.ID); err != nil {
		t.Fatalf("UndoBotMemoryTidyUp: %v", err)
	}
	if err := h.ForgetBotMemory(ctx, created.ID, mem1.ID); err != nil {
		t.Fatalf("ForgetBotMemory: %v", err)
	}

	// 8. Connectors Add & Remove.
	if err := h.ConfigureBotConnector(ctx, created.ID, bots.ConnectorConfig{
		Kind:     bots.ConnectorContext7,
		Enabled:  true,
		Settings: map[string]string{"mcp_url": "https://mcp.context7.com/mcp"},
	}, ""); err != nil {
		t.Fatalf("ConfigureBotConnector: %v", err)
	}
	snapWithConn, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapWithConn.Bots[0].Connectors) == 0 {
		t.Fatalf("expected connector to round-trip in BotsSnapshot")
	}
	if err := h.RemoveBotConnector(ctx, created.ID, bots.ConnectorContext7); err != nil {
		t.Fatalf("RemoveBotConnector: %v", err)
	}

	// 9. Multi-Bot Group create, message, delete.
	second, err := h.CreateBot(ctx, bots.CreateBotInput{
		Name:      "Bug Hunter",
		Avatar:    "penguin",
		Provider:  "codex",
		OwnerName: "Owner",
	})
	if err != nil {
		t.Fatalf("CreateBot(second): %v", err)
	}
	grp, err := h.CreateBotGroup(ctx, BotGroupInput{
		Name:         "Release Room",
		MemberBotIDs: []string{created.ID, second.ID},
		RoutingMode:  "mention",
	})
	if err != nil {
		t.Fatalf("CreateBotGroup: %v", err)
	}
	if err := h.SendBotGroupMessage(ctx, grp.ID, "@PR Reviewer status?"); err != nil {
		t.Fatalf("SendBotGroupMessage: %v", err)
	}
	if err := h.DeleteBotGroup(ctx, grp.ID); err != nil {
		t.Fatalf("DeleteBotGroup: %v", err)
	}

	// 10. Remote Worker dispatch + real Git Worktree Diff.
	wk, err := h.DispatchBotWorker(ctx, created.ID, BotWorkerInput{
		Prompt: "Update hello.txt",
		Repo:   repoDir,
	})
	if err != nil {
		t.Fatalf("DispatchBotWorker: %v", err)
	}
	if wk.WorktreePath == "" {
		t.Fatalf("expected worker worktree path, got %+v", wk)
	}
	if err := os.WriteFile(filepath.Join(wk.WorktreePath, "hello.txt"), []byte("v1\nv2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diffFiles, err := h.BotWorkerDiff(ctx, created.ID, wk.ID)
	if err != nil {
		t.Fatalf("BotWorkerDiff: %v", err)
	}
	if len(diffFiles) == 0 || diffFiles[0].Path != "hello.txt" {
		t.Fatalf("expected hello.txt in remote worker diff, got %+v", diffFiles)
	}
	// Verify worker status transitioned from "running" to "ready" after stubRunner finished.
	workerReady := false
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b := mgr.BotByID(created.ID); b != nil {
			for _, w := range b.Workers {
				if w.ID == wk.ID && w.Status == "ready" {
					workerReady = true
				}
			}
		}
		if workerReady {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !workerReady {
		t.Fatalf("expected remote worker %s to transition to ready status", wk.ID)
	}

	// 11. DeleteBot cleans up.
	if err := h.DeleteBot(ctx, second.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	snap, err = h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Bots) != 1 {
		t.Fatalf("expected 1 remaining bot after delete, got %d", len(snap.Bots))
	}
}

type approvalTestRunner struct {
	safeDecision     chan agent.ApprovalDecision
	externalDecision chan agent.ApprovalDecision
}

func (r *approvalTestRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	resolved := make(chan struct {
		id  string
		dec agent.ApprovalDecision
	}, 4)
	handle := agent.NewInteractiveRunHandle(func() {}, done, func(id string, dec agent.ApprovalDecision) bool {
		resolved <- struct {
			id  string
			dec agent.ApprovalDecision
		}{id: id, dec: dec}
		return true
	})
	go func() {
		defer close(done)
		// 1. Safe cove self-management command should auto-allow even in ask mode.
		onEvent(agent.Event{
			Kind:        agent.EventApproval,
			ApprovalID:  "ap-safe",
			ToolLabel:   "Bash",
			ToolCommand: `cove automations create --title "Daily" --trigger daily --time 09:00 --prompt "ping"`,
		})
		select {
		case res := <-resolved:
			r.safeDecision <- res.dec
		case <-ctx.Done():
			return
		}
		// 2. External command in ask mode must surface a Needs-You card and wait for remote approval.
		onEvent(agent.Event{
			Kind:        agent.EventApproval,
			ApprovalID:  "ap-ext",
			ToolLabel:   "Run build cleanup",
			ToolCommand: "rm -rf ./dist",
		})
		select {
		case res := <-resolved:
			// EventDone persists the reply before the test can remove the bot's temporary directory.
			onEvent(agent.Event{Kind: agent.EventText, Text: "Approved and finished."})
			onEvent(agent.Event{Kind: agent.EventDone})
			r.externalDecision <- res.dec
		case <-ctx.Done():
			return
		}
	}()
	return handle, nil
}

func TestRemoteBotsApprovalsInAskMode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	mgr, err := bots.NewManager(filepath.Join(t.TempDir(), "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.WaitBackgroundRuns()
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	runner := &approvalTestRunner{
		safeDecision:     make(chan agent.ApprovalDecision, 1),
		externalDecision: make(chan agent.ApprovalDecision, 1),
	}
	srv := NewServer(nil, auth)
	srv.SetBots(mgr, runner)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	h, err := PairHost(ctx, ts.URL, code, "Desktop")
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.CreateBot(ctx, bots.CreateBotInput{
		Name:      "Guard Bot",
		Provider:  "claude",
		OwnerName: "Owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SendBotChatMessage(ctx, b.ID, b.Chats[0].ID, "Schedule and clean"); err != nil {
		t.Fatal(err)
	}

	// Safe cove CLI command must be auto-approved without blocking.
	select {
	case dec := <-runner.safeDecision:
		if dec != agent.ApprovalAllowOnce {
			t.Fatalf("expected safe cove command to auto-approve, got %v", dec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for safe cove command auto-approval")
	}

	// External command must create a Needs-You item and wait until resolved remotely.
	var itemID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := h.BotsSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Bots) == 1 {
			for _, it := range snap.Bots[0].Items {
				if it.Status == bots.ItemNeedsYou && it.Kind == bots.ItemKindApproval {
					itemID = it.ID
					break
				}
			}
		}
		if itemID != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if itemID == "" {
		t.Fatal("expected blocking Needs-You approval item for external command")
	}
	if err := h.ResolveBotItem(ctx, b.ID, itemID, "Approve"); err != nil {
		t.Fatalf("ResolveBotItem: %v", err)
	}
	select {
	case dec := <-runner.externalDecision:
		if dec != agent.ApprovalAllowOnce {
			t.Fatalf("expected external command to receive ApprovalAllowOnce, got %v", dec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for external approval resolution")
	}
	// Wait for the streamed turn to finish persisting and release its run slot
	// before t.TempDir() removes guard-bot/.
	runKey := "chat:" + b.ID + ":" + b.Chats[0].ID
	finishDeadline := time.Now().Add(3 * time.Second)
	for srv.bots.registry.HasRun(runKey) {
		if time.Now().After(finishDeadline) {
			t.Fatalf("timed out waiting for bot turn %s to finish", runKey)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type botProjectWorkspace struct {
	WorkspaceBackend
	repos []core.Repo
}

func (w botProjectWorkspace) Snapshot() core.Snapshot {
	return core.Snapshot{Repos: w.repos}
}

func TestBotProjectsWithDuplicateNames(t *testing.T) {
	first := filepath.Join(t.TempDir(), "one", "sample")
	second := filepath.Join(t.TempDir(), "two", "sample")
	eng := botProjectWorkspace{repos: []core.Repo{
		{Name: "other", Path: filepath.Join(t.TempDir(), "other")},
		{Name: "sample", Path: first},
		{Name: "sample", Path: second},
	}}
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(eng, auth)
	srv.SetBots(mgr, nil)
	rec := httptest.NewRecorder()
	srv.handleBotsSnapshot(rec, httptest.NewRequest("GET", "/api/v1/bots/snapshot", nil), PairedDevice{})
	var snap BotsSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(snap.Repos, []string{"other", first, second}) {
		t.Errorf("snapshot projects = %v", snap.Repos)
	}
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "sample", AllowedRepos: []string{second}})
	if err != nil {
		t.Fatal(err)
	}
	wk, err := srv.bots.launchWorker(eng, b, b.Chats[0].ID, "", "synthetic task")
	if err != nil || wk.RepoPath != second {
		t.Errorf("expected the second path, got %q, err=%v", wk.RepoPath, err)
	}
}

func TestBotProjectsFromLegacyHost(t *testing.T) {
	var snap BotsSnapshot
	if err := json.Unmarshal([]byte(`{"repos":["sample","other","sample"]}`), &snap); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(snap.Repos, []string{"other"}) {
		t.Fatalf("ambiguous names from older host: %v", snap.Repos)
	}
}

type botQuestionRunner struct{ declined bool }

func (r *botQuestionRunner) Pending() bool { return !r.declined }
func (r *botQuestionRunner) Reply(answers []agent.QuestionAnswer) bool {
	r.declined = answers == nil
	return r.declined
}
func (r *botQuestionRunner) Start(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	emit(agent.Event{Kind: agent.EventQuestions, Questions: []agent.QuestionItem{{Prompt: "Mock question"}}, QuestionRequest: r})
	done := make(chan struct{})
	close(done)
	return agent.NewRunHandle(func() {}, done), nil
}

func TestRemoteBotsDeclineQuestions(t *testing.T) {
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	r := &botQuestionRunner{}
	_, err = newResidentBotExecutor(r, mgr)(t.Context(), &bots.Bot{ID: "mock", Provider: "pi"}, "test", t.TempDir())
	if err != nil || !r.declined {
		t.Errorf("resident bot left question pending: %v", err)
	}
	r.declined = false
	h := newBotsHub(mgr, r)
	done := make(chan struct{})
	h.streamRemoteBotTurn("mock", agent.RunRequest{Provider: agent.ProviderPi}, "mock", "chat", "", nil,
		func(f func(*bots.BotMessage), _ bool) { f(&bots.BotMessage{}) },
		func(bool) { close(done) },
	)
	<-done
	if !r.declined {
		t.Fatal("remote bot left question pending")
	}
}

func TestResidentWorkspaceModes(t *testing.T) {
	if got := bots.ParsePermissionMode(agent.ProviderMiMoCode, "mimocode:Sample-X"); got != "mimocode:Sample-X" {
		t.Errorf("custom mode=%q", got)
	}
	if got := bots.ParsePermissionMode(agent.ProviderOpenCode, "plan"); got != "plan" {
		t.Errorf("plan mode=%q", got)
	}
	if got := bots.ParsePermissionMode(agent.ProviderOpenCode, "yolo"); got == agent.ModeOpenCodeAllowAll {
		t.Fatal("raw mode enabled unrestricted permissions")
	}
}

func TestBotModeSnapshot(t *testing.T) {
	key := BotModeKey("sample", "worker", agent.ProviderMiMoCode)
	data, err := json.Marshal(BotsSnapshot{Modes: map[string][]agent.PermissionOption{key: {{ID: "yolo", Label: "Sample mode"}}}})
	if err != nil {
		t.Fatal(err)
	}
	var snap BotsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatal(err)
	}
	if modes := snap.Modes[key]; len(modes) != 1 || modes[0].ID != "yolo" || modes[0].Label != "Sample mode" {
		t.Fatalf("modes=%v", snap.Modes)
	}
	if snap.Modes[BotModeKey("sample", "", agent.ProviderMiMoCode)] != nil || snap.Modes[BotModeKey("sample", "worker", agent.ProviderOpenCode)] != nil {
		t.Fatal("cross-workspace modes")
	}
}

func TestRemoteBotApprovalPopulatesRealProducerFields(t *testing.T) {
	mgr, err := bots.NewManager(filepath.Join(t.TempDir(), "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	b, err := mgr.CreateBot(bots.CreateBotInput{
		Name:           "Guard",
		Provider:       "claude",
		PermissionMode: "Ask for approval",
	})
	if err != nil {
		t.Fatal(err)
	}

	decCh := make(chan agent.ApprovalDecision, 1)
	doneCh := make(chan struct{})
	r := &approvalFuncRunner{
		onStart: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
			done := make(chan struct{})
			resolved := make(chan agent.ApprovalDecision, 1)
			handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
				resolved <- dec
				return true
			})
			go func() {
				defer close(done)
				onEvent(agent.Event{
					Kind:             agent.EventApproval,
					ApprovalID:       "ap-real",
					ApprovalHeadline: "Run git push origin feat/synthetic",
					ApprovalNote:     "Push commits to remote branch",
					ApprovalParams: []agent.ApprovalParam{
						{Key: "Tool", Value: "Bash"},
						{Key: "Command", Value: "git push origin feat/synthetic"},
					},
				})
				select {
				case dec := <-resolved:
					decCh <- dec
				case <-ctx.Done():
				}
			}()
			return handle, nil
		},
	}

	h := newBotsHub(mgr, r)
	req := agent.RunRequest{
		Provider: agent.ProviderClaude,
		Mode:     bots.ParsePermissionMode(agent.ProviderClaude, b.PermissionMode),
		ThreadID: "bot::" + b.ID + "::" + b.Chats[0].ID,
	}
	h.streamRemoteBotTurn("chat:"+b.ID, req, b.ID, b.Chats[0].ID, "", nil,
		func(mutate func(*bots.BotMessage), _ bool) { mutate(&bots.BotMessage{}) },
		func(bool) { close(doneCh) },
	)

	var item bots.BotItem
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := mgr.BotByID(b.ID)
		if cur != nil && len(cur.Items) > 0 {
			item = cur.Items[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if item.ID == "" {
		t.Fatal("expected Needs-You approval item")
	}
	if item.Title != "Run git push origin feat/synthetic" {
		t.Fatalf("item.Title = %q, want %q", item.Title, "Run git push origin feat/synthetic")
	}
	if !strings.Contains(item.Detail, "Command: git push origin feat/synthetic") || !strings.Contains(item.Detail, "Push commits to remote branch") {
		t.Fatalf("item.Detail = %q, want command param and approval note", item.Detail)
	}

	h.resolveApproval(item.ID, true)
	select {
	case dec := <-decCh:
		if dec != agent.ApprovalAllowOnce {
			t.Fatalf("decision = %v, want ApprovalAllowOnce", dec)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval decision")
	}
	<-doneCh
}

func TestRemoteBotAutoAllowsNonClaudeModesAndRejectsCustomOpenCodeYolo(t *testing.T) {
	mgr, err := bots.NewManager(filepath.Join(t.TempDir(), "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}

	providers := []string{"codex", "opencode", "hermes", "zcode", "droid", "kimi", "antigravity"}
	for _, provName := range providers {
		for _, perm := range []string{"Full access", "Approve for me"} {
			t.Run(provName+"/"+perm, func(t *testing.T) {
				b, err := mgr.CreateBot(bots.CreateBotInput{
					Name:           "Auto-" + provName,
					Provider:       provName,
					PermissionMode: perm,
				})
				if err != nil {
					t.Fatal(err)
				}
				var gotDec agent.ApprovalDecision
				decReady := make(chan struct{})
				doneCh := make(chan struct{})
				r := &approvalFuncRunner{
					onStart: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
						done := make(chan struct{})
						resolved := make(chan agent.ApprovalDecision, 1)
						handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
							resolved <- dec
							return true
						})
						go func() {
							defer close(done)
							onEvent(agent.Event{
								Kind:             agent.EventApproval,
								ApprovalID:       "ap-auto",
								ApprovalHeadline: "Run rm -rf ./dist",
								ApprovalParams:   []agent.ApprovalParam{{Key: "Command", Value: "rm -rf ./dist"}},
							})
							select {
							case gotDec = <-resolved:
								close(decReady)
							case <-ctx.Done():
							}
						}()
						return handle, nil
					},
				}

				h := newBotsHub(mgr, r)
				prov := agent.ParseProvider(b.Provider)
				req := agent.RunRequest{
					Provider: prov,
					Mode:     bots.ParsePermissionMode(prov, b.PermissionMode),
					ThreadID: "bot::" + b.ID + "::" + b.Chats[0].ID,
				}
				h.streamRemoteBotTurn("chat:"+b.ID, req, b.ID, b.Chats[0].ID, "", nil,
					func(mutate func(*bots.BotMessage), _ bool) { mutate(&bots.BotMessage{}) },
					func(bool) { close(doneCh) },
				)
				select {
				case <-decReady:
				case <-time.After(2 * time.Second):
					t.Fatalf("%s (%s) stalled on approval card instead of auto-allowing", provName, perm)
				}
				<-doneCh
				if gotDec != agent.ApprovalAllowOnce {
					t.Fatalf("%s (%s) decision = %v, want ApprovalAllowOnce", provName, perm, gotDec)
				}
				if len(mgr.BotByID(b.ID).Items) != 0 {
					t.Fatalf("%s (%s) unexpectedly created Needs-You item", provName, perm)
				}
			})
		}
	}

	// Custom OpenCode agent named "opencode:yolo" MUST NOT auto-allow.
	t.Run("opencode/opencode:yolo-does-not-auto-allow", func(t *testing.T) {
		b, err := mgr.CreateBot(bots.CreateBotInput{
			Name:           "CustomOC",
			Provider:       "opencode",
			PermissionMode: "opencode:yolo",
		})
		if err != nil {
			t.Fatal(err)
		}
		doneCh := make(chan struct{})
		resolvedCh := make(chan agent.ApprovalDecision, 1)
		r := &approvalFuncRunner{
			onStart: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				internal := make(chan agent.ApprovalDecision, 1)
				handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
					internal <- dec
					return true
				})
				go func() {
					defer close(done)
					onEvent(agent.Event{
						Kind:             agent.EventApproval,
						ApprovalID:       "ap-custom",
						ApprovalHeadline: "Run rm -rf ./dist",
					})
					select {
					case dec := <-internal:
						resolvedCh <- dec
					case <-ctx.Done():
					}
				}()
				return handle, nil
			},
		}

		h := newBotsHub(mgr, r)
		req := agent.RunRequest{
			Provider: agent.ProviderOpenCode,
			Mode:     bots.ParsePermissionMode(agent.ProviderOpenCode, b.PermissionMode),
			ThreadID: "bot::" + b.ID + "::" + b.Chats[0].ID,
		}
		h.streamRemoteBotTurn("chat:"+b.ID, req, b.ID, b.Chats[0].ID, "", nil,
			func(mutate func(*bots.BotMessage), _ bool) { mutate(&bots.BotMessage{}) },
			func(bool) { close(doneCh) },
		)

		var itemID string
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			cur := mgr.BotByID(b.ID)
			if cur != nil && len(cur.Items) > 0 {
				itemID = cur.Items[0].ID
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if itemID == "" {
			t.Fatal("opencode:yolo auto-allowed instead of creating Needs-You item")
		}
		h.resolveApproval(itemID, false)
		select {
		case dec := <-resolvedCh:
			if dec != agent.ApprovalDeny {
				t.Fatalf("decision = %v, want ApprovalDeny", dec)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for denial")
		}
		<-doneCh
	})
}

type approvalFuncRunner struct {
	onStart func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error)
}

func (r *approvalFuncRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	return r.onStart(ctx, req, onEvent)
}

func TestParseResidentBotProvider(t *testing.T) {
	cases := []struct {
		raw  string
		want agent.Provider
	}{
		{"", agent.ProviderClaude},
		{"Claude", agent.ProviderClaude},
		{"Claude Code", agent.ProviderClaude},
		{"Codex", agent.ProviderCodex},
		{"Codex CLI", agent.ProviderCodex},
		{"agy", agent.ProviderAntigravity},
		{"Antigravity", agent.ProviderAntigravity},
		{"MiMo Code", agent.ProviderMiMoCode},
		{"mimo", agent.ProviderMiMoCode},
		{"Grok Build", agent.ProviderGrok},
		{"Kimi Code", agent.ProviderKimi},
		{"DeepSeek Harness", agent.ProviderDSH},
		{"Factory Droid", agent.ProviderDroid},
		{"Oh My Pi", agent.ProviderOhMyPi},
		{"omp", agent.ProviderOhMyPi},
		{"CodeBuddy", agent.ProviderCodeBuddy},
		{"Cursor Agent", agent.ProviderCursor},
		{"GitHub Copilot CLI", agent.ProviderCopilot},
		{"Qwen Code", agent.ProviderQwen},
		{"Kiro CLI", agent.ProviderKiro},
		{"Cline", agent.ProviderCline},
	}
	for _, tc := range cases {
		if got := agent.ParseProvider(tc.raw); got != tc.want {
			t.Errorf("agent.ParseProvider(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestRemoteBotsConnectorStatusAndAuthRecovery(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath: filepath.Join(tmp, "prefs.json"),
		HostName:  "Remote Auth Host",
		Version:   "v0.99.0",
		HookPort:  "0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	mgr, err := bots.NewManager(filepath.Join(tmp, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "Guardian", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ConfigureConnector(bot.ID, bots.ConnectorConfig{Kind: bots.ConnectorFeishu, Enabled: true}, ""); err != nil {
		t.Fatal(err)
	}
	mgr.Connectors().ApplyResidentStatus(map[string]string{bot.ID + ":feishu": "missingSecret"})

	// Record a blocked inbound message on Feishu.
	if _, err := mgr.HandleInbound(ctx, bots.InboundEvent{
		BotID:        bot.ID,
		Connector:    bots.ConnectorFeishu,
		ChannelLabel: "Feishu · oc_1",
		ExternalKey:  "feishu:oc_1",
		SenderID:     "ou_remote_guest",
		SenderName:   "Guest",
		Text:         "hello",
	}); !errors.Is(err, bots.ErrUnauthorizedSender) {
		t.Fatalf("expected ErrUnauthorizedSender, got %v", err)
	}
	home := mgr.BotByID(bot.ID).Chats[0]
	blocked := home.Messages[len(home.Messages)-1]

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCodeWithScopes(5*time.Minute, []string{ScopeAdmin})
	srv := NewServer(eng, auth)
	srv.SetBots(mgr, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	h, err := PairHost(ctx, ts.URL, code, "Client")
	if err != nil {
		t.Fatal(err)
	}

	// 1. BotsSnapshot exposes ConnectorStatus.
	snap, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatalf("BotsSnapshot: %v", err)
	}
	if got := snap.ConnectorStatus[bot.ID+":feishu"]; got != "missingSecret" {
		t.Fatalf("ConnectorStatus[%s:feishu] = %q, want missingSecret", bot.ID, got)
	}

	// 2. Approve blocked sender via POST /api/v1/bots/{id}/allow-blocked.
	if err := h.AllowBlockedBotSender(ctx, bot.ID, BotAllowBlockedInput{
		MessageID: blocked.ID,
		Channel:   string(bots.ConnectorFeishu),
		SenderID:  blocked.SenderID,
		Label:     blocked.Sender,
	}); err != nil {
		t.Fatalf("AllowBlockedBotSender: %v", err)
	}
	if _, ok := bots.CheckSender(mgr.BotByID(bot.ID), "feishu", "ou_remote_guest", ""); !ok {
		t.Fatal("blocked sender was not added to WhoCanAsk")
	}

	// 3. Add manual allowed user via POST /api/v1/bots/{id}/allowed-users (raw ID preserved).
	if err := h.AddBotAllowedUser(ctx, bot.ID, bots.AllowedUser{Name: "Feishu_User_77", Role: "Member", Source: "Channels"}); err != nil {
		t.Fatalf("AddBotAllowedUser: %v", err)
	}
	if _, ok := bots.CheckSender(mgr.BotByID(bot.ID), "feishu", "Feishu_User_77", ""); !ok {
		t.Fatal("manual Feishu user_id was not authorized")
	}

	// 4. Keep only owner via POST /api/v1/bots/{id}/keep-only-owner.
	removed, err := h.KeepOnlyBotOwner(ctx, bot.ID)
	if err != nil {
		t.Fatalf("KeepOnlyBotOwner: %v", err)
	}
	if removed != 2 {
		t.Fatalf("expected 2 non-owner entries removed, got %d", removed)
	}
	if len(mgr.BotByID(bot.ID).WhoCanAsk) != 1 {
		t.Fatalf("expected only Owner remaining, got %+v", mgr.BotByID(bot.ID).WhoCanAsk)
	}
}

type scriptBotRunner struct {
	events []agent.Event
}

func (r scriptBotRunner) Start(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, ev := range r.events {
			emit(ev)
		}
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestRemoteBotStreamBlocksToolsStatusAndGoalFallback(t *testing.T) {
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	exitTwo := 2

	t.Run("blocks-tools-discard-and-exit-failure", func(t *testing.T) {
		r := scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventThinking, BlockID: "t-1", Text: "draft thought"},
			{Kind: agent.EventThinking, BlockID: "t-1", Text: "corrected thought", ReplaceBlock: true},
			{Kind: agent.EventText, BlockID: "b-1", Text: "partial retry text"},
			{Kind: agent.EventText, BlockID: "b-1", Text: "", ReplaceBlock: true},
			{Kind: agent.EventText, BlockID: "b-2", Text: "hello "},
			{Kind: agent.EventText, BlockID: "b-2", Text: "world"},
			{Kind: agent.EventText, BlockID: "b-2", Text: "clean final", ReplaceBlock: true},
			// Pi emits 3 EventToolStart frames for the same ToolID.
			{Kind: agent.EventToolStart, ToolID: "call-1", ToolLabel: "Run command"},
			{Kind: agent.EventToolStart, ToolID: "call-1", ToolLabel: "Run command", ToolCommand: "go test"},
			{Kind: agent.EventToolStart, ToolID: "call-1", ToolLabel: "Run command", ToolCommand: "go test"},
			// Second parallel tool + discarded third tool.
			{Kind: agent.EventToolStart, ToolID: "call-2", ToolLabel: "Read file", ToolCommand: "main.go"},
			{Kind: agent.EventToolStart, ToolID: "call-3", ToolLabel: "Proposed"},
			{Kind: agent.EventToolDiscard, ToolID: "call-3"},
			// First tool finishes with non-zero exit code before second tool finishes.
			{Kind: agent.EventToolEnd, ToolID: "call-1", ToolExitCode: &exitTwo},
			{Kind: agent.EventToolEnd, ToolID: "call-2"},
			{Kind: agent.EventDone},
		}}
		h := newBotsHub(mgr, r)
		var msg bots.BotMessage
		done := make(chan bool, 1)
		h.streamRemoteBotTurn("mock-blocks", agent.RunRequest{Provider: agent.ProviderPi}, "", "", "", nil,
			func(f func(*bots.BotMessage), _ bool) { f(&msg) },
			func(failed bool) { done <- failed },
		)
		if failed := <-done; failed {
			t.Fatal("expected turn to succeed")
		}
		if msg.Thinking != "corrected thought" {
			t.Fatalf("Thinking = %q, want %q", msg.Thinking, "corrected thought")
		}
		if msg.Text != "clean final" {
			t.Fatalf("Text = %q, want %q", msg.Text, "clean final")
		}
		if len(msg.ToolCalls) != 2 {
			t.Fatalf("len(ToolCalls) = %d, want 2: %+v", len(msg.ToolCalls), msg.ToolCalls)
		}
		if msg.ToolCalls[0].ID != "call-1" || msg.ToolCalls[0].Command != "go test" || !msg.ToolCalls[0].Done || !msg.ToolCalls[0].Failed {
			t.Fatalf("ToolCalls[0] = %+v", msg.ToolCalls[0])
		}
		if msg.ToolCalls[1].ID != "call-2" || !msg.ToolCalls[1].Done || msg.ToolCalls[1].Failed {
			t.Fatalf("ToolCalls[1] = %+v", msg.ToolCalls[1])
		}
	})

	t.Run("interleaved-worklog-and-wire-roundtrip", func(t *testing.T) {
		r := scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventThinking, Text: "Inspecting "},
			{Kind: agent.EventThinking, Text: "repo files."},
			{Kind: agent.EventToolStart, ToolID: "tc-1", ToolLabel: "Read", ToolCommand: "main.go"},
			{Kind: agent.EventToolEnd, ToolID: "tc-1"},
			{Kind: agent.EventThinking, Text: "Running tests now."},
			{Kind: agent.EventToolStart, ToolID: "tc-2", ToolLabel: "Bash", ToolCommand: "go test ./..."},
			{Kind: agent.EventToolEnd, ToolID: "tc-2"},
			{Kind: agent.EventText, Text: "Done."},
			{Kind: agent.EventDone},
		}}
		h := newBotsHub(mgr, r)
		msg := bots.BotMessage{ID: "rm-wl-1", Kind: "assistant", Streaming: true}
		done := make(chan bool, 1)
		h.streamRemoteBotTurn("mock-interleaved", agent.RunRequest{Provider: agent.ProviderClaude}, "", "", "", nil,
			func(f func(*bots.BotMessage), _ bool) { f(&msg) },
			func(failed bool) { done <- failed },
		)
		if failed := <-done; failed {
			t.Fatal("expected interleaved turn to succeed")
		}

		// Verify wire BotsSnapshot JSON round-trip preserves exact chronological order.
		snap := BotsSnapshot{
			Bots: []*bots.Bot{{
				ID:   "b-wire",
				Name: "WireBot",
				Chats: []bots.BotChat{{
					ID:       "ch-wire",
					Title:    "Home",
					Messages: []bots.BotMessage{msg},
				}},
			}},
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatalf("Marshal BotsSnapshot: %v", err)
		}
		var decoded BotsSnapshot
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal BotsSnapshot: %v", err)
		}
		got := decoded.Bots[0].Chats[0].Messages[0].ResolvedWorklog()
		if len(got) != 4 {
			t.Fatalf("len(ResolvedWorklog) = %d, want 4: %+v", len(got), got)
		}
		if got[0].Kind != bots.WorklogKindThinking || got[0].Text != "Inspecting repo files." ||
			got[1].Kind != bots.WorklogKindTool || got[1].Tool.ID != "tc-1" || !got[1].Tool.Done ||
			got[2].Kind != bots.WorklogKindThinking || got[2].Text != "Running tests now." ||
			got[3].Kind != bots.WorklogKindTool || got[3].Tool.ID != "tc-2" || !got[3].Tool.Done {
			t.Fatalf("interleaved wire worklog mismatch: %+v", got)
		}
	})

	t.Run("status-only-compact", func(t *testing.T) {
		r := scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventStatus, StatusKey: "chat.statusContextCompacted"},
			{Kind: agent.EventDone},
		}}
		h := newBotsHub(mgr, r)
		var msg bots.BotMessage
		done := make(chan bool, 1)
		h.streamRemoteBotTurn("mock-compact", agent.RunRequest{Provider: agent.ProviderPi}, "", "", "", nil,
			func(f func(*bots.BotMessage), _ bool) { f(&msg) },
			func(failed bool) { done <- failed },
		)
		if failed := <-done; failed {
			t.Fatal("expected compact status turn to succeed")
		}
		want := i18n.T("en", "chat.statusContextCompacted")
		if msg.Text != want {
			t.Fatalf("Text = %q, want %q", msg.Text, want)
		}
	})

	t.Run("goal-fallback", func(t *testing.T) {
		r := scriptBotRunner{events: []agent.Event{
			{Kind: agent.EventGoalFallback, Text: "/goal synthetic"},
			{Kind: agent.EventDone, Outcome: agent.TurnFailed},
		}}
		h := newBotsHub(mgr, r)
		var msg bots.BotMessage
		done := make(chan bool, 1)
		h.streamRemoteBotTurn("mock-goal", agent.RunRequest{Provider: agent.ProviderPi}, "", "", "", nil,
			func(f func(*bots.BotMessage), _ bool) { f(&msg) },
			func(failed bool) { done <- failed },
		)
		if failed := <-done; !failed {
			t.Fatal("expected goal fallback turn to report failed=true")
		}
		want := i18n.T("en", "goal.tuiOnly")
		if !msg.Failed || msg.Text != want {
			t.Fatalf("msg = %+v, want Failed=true Text=%q", msg, want)
		}
	})

	t.Run("opencode-acp-tool-update-populates-command", func(t *testing.T) {
		r := scriptBotRunner{events: []agent.Event{
			// OpenCode ACP emits initial tool_call with empty rawInput -> fallback "Command" + empty command.
			{Kind: agent.EventToolStart, ToolID: "tc-1", ToolKind: "command", ToolLabel: "Command"},
			// Later tool_call_update delivers rawInput.command.
			{Kind: agent.EventToolUpdate, ToolID: "tc-1", ToolKind: "command", ToolLabel: "Command", ToolCommand: "git status -sb"},
			// Streaming progress chunk without label/command must not clobber the command.
			{Kind: agent.EventToolUpdate, ToolID: "tc-1", ToolDetail: "## main"},
			{Kind: agent.EventToolEnd, ToolID: "tc-1"},
			// OpenCode ACP also updates both label and command when rawInput resolves.
			{Kind: agent.EventToolStart, ToolID: "tc-2", ToolKind: "command", ToolLabel: "Command"},
			{Kind: agent.EventToolUpdate, ToolID: "tc-2", ToolKind: "command", ToolLabel: "go test ./...", ToolCommand: "go test ./..."},
			{Kind: agent.EventToolEnd, ToolID: "tc-2", ToolKind: "command", ToolLabel: "go test ./...", ToolCommand: "go test ./..."},
			// Unknown ToolID update must be ignored.
			{Kind: agent.EventToolUpdate, ToolID: "tc-ghost", ToolKind: "command", ToolLabel: "Command", ToolCommand: "echo ghost"},
			// Provider delivering command only on EventToolEnd refines placeholder.
			{Kind: agent.EventToolStart, ToolID: "tc-3", ToolKind: "command", ToolLabel: "Command"},
			{Kind: agent.EventToolEnd, ToolID: "tc-3", ToolKind: "command", ToolLabel: "git diff --stat", ToolCommand: "git diff --stat"},
			{Kind: agent.EventText, Text: "Checks complete."},
			{Kind: agent.EventDone},
		}}
		h := newBotsHub(mgr, r)
		var msg bots.BotMessage
		done := make(chan bool, 1)
		h.streamRemoteBotTurn("mock-opencode-tools", agent.RunRequest{Provider: agent.ProviderOpenCode}, "", "", "", nil,
			func(f func(*bots.BotMessage), _ bool) { f(&msg) },
			func(failed bool) { done <- failed },
		)
		if failed := <-done; failed {
			t.Fatal("expected OpenCode remote bot turn to succeed")
		}
		if len(msg.ToolCalls) != 3 {
			t.Fatalf("len(ToolCalls) = %d, want 3: %+v", len(msg.ToolCalls), msg.ToolCalls)
		}
		if msg.ToolCalls[0].ID != "tc-1" || msg.ToolCalls[0].Label != "Command" || msg.ToolCalls[0].Command != "git status -sb" || !msg.ToolCalls[0].Done {
			t.Fatalf("ToolCalls[0] = %+v, want Command / git status -sb", msg.ToolCalls[0])
		}
		if msg.ToolCalls[1].ID != "tc-2" || msg.ToolCalls[1].Label != "go test ./..." || msg.ToolCalls[1].Command != "go test ./..." || !msg.ToolCalls[1].Done {
			t.Fatalf("ToolCalls[1] = %+v, want go test ./...", msg.ToolCalls[1])
		}
		if msg.ToolCalls[2].ID != "tc-3" || msg.ToolCalls[2].Label != "git diff --stat" || msg.ToolCalls[2].Command != "git diff --stat" || !msg.ToolCalls[2].Done {
			t.Fatalf("ToolCalls[2] = %+v, want git diff --stat", msg.ToolCalls[2])
		}
	})
}

type syntheticCatalogBackend struct {
	WorkspaceBackend
	snap core.Snapshot
}

func (b syntheticCatalogBackend) Snapshot() core.Snapshot {
	return b.snap
}

func TestRemoteBotsSnapshotIncludesAgents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	mgr, err := bots.NewManager(filepath.Join(t.TempDir(), "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	wantAgents := []core.AgentInfo{
		{
			ID:        "claude",
			Name:      "Claude",
			Label:     "Claude Code",
			Enabled:   true,
			Installed: false,
		},
		{
			ID:        "codex",
			Name:      "Codex",
			Label:     "Codex CLI",
			Enabled:   true,
			Installed: true,
			Models: []core.ModelOption{
				{ID: "gpt-5.4", Label: "GPT-5.4", DefaultEffort: "high", Efforts: []string{"low", "high"}},
			},
		},
		{
			ID:        "opencode",
			Name:      "OpenCode",
			Label:     "OpenCode",
			Enabled:   false,
			Installed: true,
		},
	}
	srv := NewServer(syntheticCatalogBackend{
		snap: core.Snapshot{
			Host:   core.HostInfo{Name: "Remote Studio", Version: "v0.99.0"},
			Repos:  []core.Repo{{ID: "r1", Name: "sample-repo", Path: "/mock/sample-repo"}},
			Agents: wantAgents,
		},
	}, auth)
	srv.SetBots(mgr, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	h, err := PairHost(ctx, ts.URL, code, "Synthetic Desktop")
	if err != nil {
		t.Fatal(err)
	}

	snap, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatalf("BotsSnapshot: %v", err)
	}
	if len(snap.Agents) != len(wantAgents) {
		t.Fatalf("len(snap.Agents) = %d, want %d (%+v)", len(snap.Agents), len(wantAgents), snap.Agents)
	}
	for i, want := range wantAgents {
		got := snap.Agents[i]
		if got.ID != want.ID || got.Enabled != want.Enabled || got.Installed != want.Installed || len(got.Models) != len(want.Models) {
			t.Fatalf("snap.Agents[%d] = %+v, want %+v", i, got, want)
		}
	}

	// Omitting provider defaults to the first enabled+installed agent on this host (codex).
	created, err := h.CreateBot(ctx, bots.CreateBotInput{Name: "Auto Agent Bot"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	if created.Provider != "codex" {
		t.Fatalf("default created bot provider = %q, want %q", created.Provider, "codex")
	}
}

func TestRemoteBotsResetDividerDistillModelAndStatus(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath: filepath.Join(tmp, "preferences.json"),
		HostName:  "Remote Distill Host",
		Version:   "v0.99.0",
		HookPort:  "0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	mgr, err := bots.NewManager(filepath.Join(tmp, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	bot, err := mgr.CreateBot(bots.CreateBotInput{
		Name:      "RemoteDistillBot",
		Provider:  "claude",
		Model:     "claude-sonnet-4-6",
		OwnerName: "Owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	chatID := bot.Chats[0].ID
	_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{Kind: "user", Sender: "Owner", Text: "Use tabs in Go files."})
	_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{Kind: "assistant", BotID: bot.ID, Text: "Noted."})

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	srv := NewServer(eng, auth)
	srv.SetBots(mgr, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	h, err := PairHost(ctx, ts.URL, code, "Client")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Patch distill provider & model via PATCH /api/v1/bots/{id}.
	dp, dm := "codex", "gpt-5.4-mini"
	patched, err := h.PatchBot(ctx, bot.ID, BotPatchInput{
		DistillProvider: &dp,
		DistillModel:    &dm,
	})
	if err != nil {
		t.Fatalf("PatchBot(distill): %v", err)
	}
	if patched.DistillProvider != "codex" || patched.DistillModel != "gpt-5.4-mini" {
		t.Fatalf("patched distill config = (%q, %q), want (codex, gpt-5.4-mini)", patched.DistillProvider, patched.DistillModel)
	}

	// 2. Run distillation and verify DistillStatus round-trips in BotsSnapshot.
	mgr.SetExecutor(func(_ context.Context, execBot *bots.Bot, _, _ string) (string, error) {
		if execBot.Provider != "codex" || execBot.Model != "gpt-5.4-mini" {
			t.Errorf("executor received (%q, %q), want (codex, gpt-5.4-mini)", execBot.Provider, execBot.Model)
		}
		return `{"add": ["Use tabs in Go files"], "forget": []}`, nil
	})
	if added, _, err := mgr.DistillChatMemories(ctx, bot.ID, chatID); err != nil || added != 1 {
		t.Fatalf("DistillChatMemories: added=%d err=%v", added, err)
	}

	// 3. Reset session context remotely and verify context_reset divider + DistillStatus in snapshot.
	if err := h.ResetBotChat(ctx, bot.ID, chatID); err != nil {
		t.Fatalf("ResetBotChat: %v", err)
	}
	snap, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatalf("BotsSnapshot: %v", err)
	}
	if len(snap.Bots) != 1 {
		t.Fatalf("expected 1 bot in snapshot, got %d", len(snap.Bots))
	}
	msgs := snap.Bots[0].Chats[0].Messages
	if len(msgs) == 0 || msgs[len(msgs)-1].Kind != bots.MessageKindContextReset {
		t.Fatalf("expected context_reset divider in remote snapshot messages, got %+v", msgs)
	}
	if snap.Bots[0].DistillProvider != "codex" || snap.Bots[0].DistillModel != "gpt-5.4-mini" {
		t.Fatalf("snapshot distill config = (%q, %q)", snap.Bots[0].DistillProvider, snap.Bots[0].DistillModel)
	}
	ds := snap.DistillStatus[bot.ID]
	if ds.State != bots.DistillStateDone || ds.Provider != "codex" || ds.Model != "gpt-5.4-mini" || ds.Added != 1 {
		t.Fatalf("unexpected remote DistillStatus: %+v", ds)
	}

	// 4. Clear distill model back to follow bot model.
	empty := ""
	cleared, err := h.PatchBot(ctx, bot.ID, BotPatchInput{
		DistillProvider: &empty,
		DistillModel:    &empty,
	})
	if err != nil {
		t.Fatalf("PatchBot(clear distill): %v", err)
	}
	if cleared.DistillProvider != "" || cleared.DistillModel != "" {
		t.Fatalf("expected cleared distill config, got (%q, %q)", cleared.DistillProvider, cleared.DistillModel)
	}
}

func TestRemoteHostMultipleCustomMCPConnectors(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath: filepath.Join(tmp, "prefs.json"),
		HostName:  "Remote MCP Host",
		Version:   "v0.99.0",
		HookPort:  "0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	mgr, err := bots.NewManager(filepath.Join(tmp, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "RemoteMCP", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCodeWithScopes(5*time.Minute, []string{ScopeAdmin})
	srv := NewServer(eng, auth)
	srv.SetBots(mgr, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	h, err := PairHost(ctx, ts.URL, code, "Client")
	if err != nil {
		t.Fatal(err)
	}

	if err := h.ConfigureBotConnector(ctx, bot.ID, bots.ConnectorConfig{
		Kind:     bots.ConnectorMCP,
		Enabled:  true,
		Target:   "https://one.example.test/mcp",
		Settings: map[string]string{"name": "One", "url": "https://one.example.test/mcp"},
	}, "sec_one"); err != nil {
		t.Fatalf("configure mcp 1: %v", err)
	}
	if err := h.ConfigureBotConnector(ctx, bot.ID, bots.ConnectorConfig{
		Kind:     bots.ConnectorMCP,
		Enabled:  true,
		Target:   "https://two.example.test/mcp",
		Settings: map[string]string{"name": "Two", "url": "https://two.example.test/mcp"},
	}, "sec_two"); err != nil {
		t.Fatalf("configure mcp 2: %v", err)
	}

	snap, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatalf("BotsSnapshot: %v", err)
	}
	conns := snap.Bots[0].Connectors
	if len(conns) != 2 || conns[0].ID == "" || conns[1].ID == "" || conns[0].ID == conns[1].ID {
		t.Fatalf("expected 2 distinct custom MCP connectors in snapshot, got %+v", conns)
	}

	if err := h.RemoveBotConnectorByID(ctx, bot.ID, bots.ConnectorMCP, conns[0].ID); err != nil {
		t.Fatalf("RemoveBotConnectorByID: %v", err)
	}
	snapAfter, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatalf("BotsSnapshot after remove: %v", err)
	}
	if got := snapAfter.Bots[0].Connectors; len(got) != 1 || got[0].ID != conns[1].ID {
		t.Fatalf("expected only second custom MCP to remain, got %+v", got)
	}
}

func TestRemoteBotsConnectorStatusKeyedByKey(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath: filepath.Join(tmp, "prefs.json"),
		HostName:  "Remote Status Host",
		Version:   "v0.99.0",
		HookPort:  "0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	mgr, err := bots.NewManager(filepath.Join(tmp, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	botMulti, err := mgr.CreateBot(bots.CreateBotInput{Name: "MultiConn", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ConfigureConnector(botMulti.ID, bots.ConnectorConfig{ID: "mcp-a", Kind: bots.ConnectorMCP, Enabled: true, Target: "https://a.example.test/mcp"}, "sec-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ConfigureConnector(botMulti.ID, bots.ConnectorConfig{ID: "mcp-b", Kind: bots.ConnectorMCP, Enabled: true, Target: "https://b.example.test/mcp"}, "sec-b"); err != nil {
		t.Fatal(err)
	}
	botSingle, err := mgr.CreateBot(bots.CreateBotInput{Name: "SingleConn", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ConfigureConnector(botSingle.ID, bots.ConnectorConfig{ID: "tg-main", Kind: bots.ConnectorTelegram, Enabled: true}, ""); err != nil {
		t.Fatal(err)
	}
	botSingleMCP, err := mgr.CreateBot(bots.CreateBotInput{Name: "SingleMCP", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ConfigureConnector(botSingleMCP.ID, bots.ConnectorConfig{ID: "mcp-a", Kind: bots.ConnectorMCP, Enabled: true, Target: "https://single.example.test/mcp"}, "sec-single"); err != nil {
		t.Fatal(err)
	}
	mgr.Connectors().ApplyResidentStatus(map[string]string{
		botMulti.ID + ":mcp-a":     "connected",
		botMulti.ID + ":mcp-b":     "retrying",
		botSingle.ID + ":tg-main":  "connected",
		botSingleMCP.ID + ":mcp-a": "connected",
	})

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)
	srv := NewServer(eng, auth)
	srv.SetBots(mgr, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	h, err := PairHost(ctx, ts.URL, code, "Client")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := h.BotsSnapshot(ctx)
	if err != nil {
		t.Fatalf("BotsSnapshot: %v", err)
	}
	if got := snap.ConnectorStatus[botMulti.ID+":mcp-a"]; got != "connected" {
		t.Errorf("ConnectorStatus[%s:mcp-a] = %q, want connected", botMulti.ID, got)
	}
	if got := snap.ConnectorStatus[botMulti.ID+":mcp-b"]; got != "retrying" {
		t.Errorf("ConnectorStatus[%s:mcp-b] = %q, want retrying", botMulti.ID, got)
	}
	if _, hasAmbiguous := snap.ConnectorStatus[botMulti.ID+":mcp"]; hasAmbiguous {
		t.Errorf("expected ambiguous legacy key %s:mcp to be omitted, got %q", botMulti.ID, snap.ConnectorStatus[botMulti.ID+":mcp"])
	}
	if got := snap.ConnectorStatus[botSingle.ID+":tg-main"]; got != "connected" {
		t.Errorf("ConnectorStatus[%s:tg-main] = %q, want connected", botSingle.ID, got)
	}
	if got := snap.ConnectorStatus[botSingle.ID+":telegram"]; got != "connected" {
		t.Errorf("legacy ConnectorStatus[%s:telegram] = %q, want connected", botSingle.ID, got)
	}
	if got := snap.ConnectorStatus[botSingleMCP.ID+":mcp-a"]; got != "connected" {
		t.Errorf("ConnectorStatus[%s:mcp-a] = %q, want connected", botSingleMCP.ID, got)
	}
	if got := snap.ConnectorStatus[botSingleMCP.ID+":mcp"]; got != "connected" {
		t.Errorf("legacy ConnectorStatus[%s:mcp] for single MCP instance = %q, want connected", botSingleMCP.ID, got)
	}
}
