package bots

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestControlServerAndAllFiveBotCLICommandGroups(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	botA, err := mgr.CreateBot(CreateBotInput{Name: "Scout", Provider: "claude", AllowedRepos: []string{"demo-repo"}})
	if err != nil {
		t.Fatalf("CreateBot Scout: %v", err)
	}
	botB, err := mgr.CreateBot(CreateBotInput{Name: "Reviewer", Provider: "codex"})
	if err != nil {
		t.Fatalf("CreateBot Reviewer: %v", err)
	}

	// Verify AGENTS.md includes the managed CLI commands.
	agentsMD, err := os.ReadFile(filepath.Join(mgr.Store().BotDir(botA.Slug), "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	for _, want := range []string{"cove automations create", "cove bot memory forget", "cove bot item create", "cove bot worker create", "cove bot connectors"} {
		if !strings.Contains(string(agentsMD), want) {
			t.Fatalf("expected AGENTS.md to contain %q", want)
		}
	}

	// Start loopback ControlServer and reject unauthorized callers.
	apiURL, err := mgr.StartControlServer()
	if err != nil {
		t.Fatalf("StartControlServer: %v", err)
	}
	defer mgr.StopControlServer()

	resp, err := http.Get(apiURL + "/v1/bots/" + botA.ID + "/automations")
	if err != nil {
		t.Fatalf("unauthorized get: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", resp.StatusCode)
	}

	// Configure CLI env as injected into Bot agent runs, plus a broken proxy to
	// verify loopback COVE_BOT_API always bypasses http_proxy / ALL_PROXY.
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	t.Setenv("COVE_BOT_API", apiURL)
	t.Setenv("COVE_BOT_TOKEN", mgr.ControlToken())
	t.Setenv("COVE_BOT_ID", botA.ID)
	t.Setenv("COVE_BOT_CHAT_ID", botA.Chats[0].ID)
	t.Setenv("COVE_BOTS_DIR", dir)

	runCLI := func(args ...string) string {
		t.Helper()
		var out, errBuf bytes.Buffer
		if err := RunCLI(args, &out, &errBuf); err != nil {
			t.Fatalf("RunCLI(%v) failed: %v (stderr=%s)", args, err, errBuf.String())
		}
		return out.String()
	}

	// 1. Automations: create recurring preset, edit, toggle, create one-shot, list, remove.
	createdJSON := runCLI("automations", "create", "--name", "Weekday PR Brief", "--trigger", "weekdays", "--time", "09:15", "--precheck", "true", "--prompt", "Summarize open PRs", "--json")
	var au Automation
	if err := json.Unmarshal([]byte(createdJSON), &au); err != nil {
		t.Fatalf("decode automation: %v", err)
	}
	if au.CronExpr != "15 9 * * 1-5" || au.Precheck != "true" || !au.Enabled {
		t.Fatalf("unexpected created automation: %+v", au)
	}

	runCLI("automations", "edit", "--id", au.ID, "--name", "Weekday PR Brief v2", "--trigger", "daily", "--time", "10:00")
	runCLI("automations", "toggle", "--id", au.ID)
	curBot := mgr.BotByID(botA.ID)
	if curBot.Automations[0].Title != "Weekday PR Brief v2" || curBot.Automations[0].CronExpr != "0 10 * * *" || curBot.Automations[0].Enabled {
		t.Fatalf("unexpected edited/toggled automation: %+v", curBot.Automations[0])
	}

	onceJSON := runCLI("automations", "create", "--name", "Stretch reminder", "--once", "--by", "+15m", "--prompt", "Take a break", "--json")
	var onceAu Automation
	if err := json.Unmarshal([]byte(onceJSON), &onceAu); err != nil {
		t.Fatalf("decode once automation: %v", err)
	}
	if !onceAu.Once || onceAu.RunAt.IsZero() {
		t.Fatalf("expected one-shot reminder with RunAt, got %+v", onceAu)
	}

	listOut := runCLI("automations", "list")
	if !strings.Contains(listOut, "Weekday PR Brief v2") || !strings.Contains(listOut, "Stretch reminder") {
		t.Fatalf("automations list missing entries: %s", listOut)
	}
	runCLI("automations", "remove", "--id", au.ID)

	// 2. Memory: add, list, forget by fact substring.
	runCLI("bot", "memory", "add", "--fact", "Always run go test before pushing")
	memOut := runCLI("bot", "memory", "list")
	if !strings.Contains(memOut, "Always run go test") {
		t.Fatalf("memory list missing fact: %s", memOut)
	}
	forgetOut := runCLI("bot", "memory", "forget", "--fact", "go test")
	if !strings.Contains(forgetOut, "Removed 1") {
		t.Fatalf("expected 1 memory removed, got: %s", forgetOut)
	}

	// 3. Needs-you Item: create, list, reassign to Reviewer.
	itemJSON := runCLI("bot", "item", "create", "--title", "Approve staging deploy?", "--detail", "v0.99.0 ready", "--options", "Approve,Hold", "--json")
	var it BotItem
	if err := json.Unmarshal([]byte(itemJSON), &it); err != nil {
		t.Fatalf("decode item: %v", err)
	}
	if it.Status != ItemNeedsYou || len(it.Suggestions) != 2 {
		t.Fatalf("unexpected item: %+v", it)
	}
	runCLI("bot", "item", "reassign", "--id", it.ID, "--to", botB.Slug)
	if len(mgr.BotByID(botB.ID).Items) == 0 {
		t.Fatalf("expected item reassigned to Reviewer")
	}

	// 4. Worker dispatch via WorkerLauncher hook.
	var launchedRepo, launchedPrompt string
	mgr.SetWorkerLauncher(func(botID, chatID, repoName, prompt string) (BotWorker, error) {
		launchedRepo = repoName
		launchedPrompt = prompt
		return mgr.RegisterWorker(botID, BotWorker{
			ChatID:   chatID,
			RepoName: repoName,
			Branch:   "bot/scout-fix",
			Title:    prompt,
			Status:   "running",
		})
	})
	wkOut := runCLI("bot", "worker", "create", "--repo", "demo-repo", "--prompt", "Fix flaky login test")
	if !strings.Contains(wkOut, "bot/scout-fix") || launchedRepo != "demo-repo" || launchedPrompt != "Fix flaky login test" {
		t.Fatalf("unexpected worker dispatch: out=%q repo=%q prompt=%q", wkOut, launchedRepo, launchedPrompt)
	}
	if !strings.Contains(runCLI("bot", "worker", "list"), "bot/scout-fix") {
		t.Fatalf("worker list missing bot/scout-fix")
	}

	// 5. Connectors & MCP tools: add, list, connectors check, rm.
	runCLI("bot", "tools", "add", "--kind", "context7", "--url", "https://mcp.context7.com/mcp", "--name", "Context7")
	if !strings.Contains(runCLI("bot", "tools", "list"), "https://mcp.context7.com/mcp") {
		t.Fatalf("tools list missing context7")
	}
	if !strings.Contains(runCLI("bot", "connectors"), "context7") {
		t.Fatalf("connectors output missing context7")
	}
	runCLI("bot", "tools", "rm", "--kind", "context7")
	if strings.Contains(runCLI("bot", "tools", "list"), "context7") {
		t.Fatalf("expected context7 removed from tools list")
	}
}

func TestOneShotReminderAndPrecheckSkipGate(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.WaitBackgroundRuns()
	b, err := mgr.CreateBot(CreateBotInput{Name: "Watcher", Provider: "claude"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}

	execCalls := 0
	completedCh := make(chan struct{}, 4)
	mgr.SetExecutor(func(ctx context.Context, bot *Bot, prompt, workDir string) (string, error) {
		execCalls++
		return "done", nil
	})
	mgr.SetOnChange(func() {
		for _, act := range mgr.BotByID(b.ID).Activity {
			if strings.Contains(act.Summary, "Completed automation \"One-time ping\"") {
				select {
				case completedCh <- struct{}{}:
				default:
				}
			}
		}
	})

	// 1. Precheck command returning non-zero must skip LLM without incrementing execCalls.
	preAu, err := mgr.AddAutomation(b.ID, Automation{
		Title:    "Gated check",
		CronExpr: "0 9 * * *",
		Precheck: "exit 1",
		Prompt:   "Should be skipped",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("AddAutomation precheck: %v", err)
	}
	act, err := mgr.RunAutomation(b.ID, preAu.ID, false)
	if err != nil {
		t.Fatalf("RunAutomation precheck: %v", err)
	}
	if !strings.Contains(act.Summary, "skipped_precheck") || execCalls != 0 {
		t.Fatalf("expected skipped_precheck with 0 LLM calls, got summary=%q calls=%d", act.Summary, execCalls)
	}

	// 2. One-shot reminder fires once when due and auto-deletes itself.
	dueAt := time.Date(2026, 12, 14, 19, 30, 0, 0, time.Local)
	_, err = mgr.AddAutomation(b.ID, Automation{
		Trigger: "Once",
		Once:    true,
		RunAt:   dueAt,
		Title:   "One-time ping",
		Prompt:  "Remind me",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddAutomation once: %v", err)
	}
	if fired := mgr.Scheduler().EvaluateAt(dueAt.Add(-time.Minute)); fired != 0 {
		t.Fatalf("expected 0 fired before due time, got %d", fired)
	}
	if fired := mgr.Scheduler().EvaluateAt(dueAt); fired != 1 {
		t.Fatalf("expected 1 fired at due time, got %d", fired)
	}
	select {
	case <-completedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for one-shot automation completion")
	}
	// Verify the one-shot automation was deleted after firing.
	for _, au := range mgr.BotByID(b.ID).Automations {
		if au.Once && au.Title == "One-time ping" {
			t.Fatalf("expected one-shot reminder to auto-delete after firing")
		}
	}
}

func TestSandboxFallbackAndSaveBotChatsPreservesAutomations(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	firedCh := make(chan string, 1)
	deliveredCh := make(chan struct{}, 1)
	mgr.SetOnDelivery(func(_ *Bot, _, _, _ string) {
		select {
		case deliveredCh <- struct{}{}:
		default:
		}
	})
	mgr.SetExecutor(func(_ context.Context, _ *Bot, prompt, _ string) (string, error) {
		firedCh <- prompt
		return "hello", nil
	})
	b, err := mgr.CreateBot(CreateBotInput{Name: "Bug", Provider: "codex", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	chatID := b.Chats[0].ID
	msg, err := mgr.AppendChatMessage(b.ID, chatID, BotMessage{Kind: "assistant", Streaming: true})
	if err != nil {
		t.Fatalf("AppendChatMessage: %v", err)
	}

	// Simulate Codex workspace-write sandbox: COVE_BOT_TOKEN scrubbed, COVE_BOT_API blocked/refused.
	t.Setenv("COVE_BOT_API", "http://127.0.0.1:1")
	t.Setenv("COVE_BOT_AUTH", "synthetic-auth")
	t.Setenv("COVE_BOT_TOKEN", "")
	t.Setenv("COVE_BOT_ID", b.Slug)
	t.Setenv("COVE_BOTS_DIR", dir)

	var out, errBuf bytes.Buffer
	if err := RunCLI([]string{"automations", "create", "--name", "hello", "--once", "--by", "+1m", "--prompt", "say hello"}, &out, &errBuf); err != nil {
		t.Fatalf("RunCLI sandbox fallback failed: %v (stderr=%s)", err, errBuf.String())
	}

	// Completing the chat turn persists chats.json ONLY and must NOT clobber automations.json!
	if err := mgr.UpdateChatMessage(b.ID, chatID, msg.ID, func(m *BotMessage) {
		m.Text = "Scheduled hello"
		m.Streaming = false
	}, true); err != nil {
		t.Fatalf("UpdateChatMessage: %v", err)
	}

	// SyncAllSidecars (called on turn completion & Scheduler tick) picks up the automation immediately.
	if !mgr.SyncAllSidecars() {
		t.Fatal("expected SyncAllSidecars to detect sandbox-written automation")
	}
	found := false
	for _, au := range mgr.BotByID(b.ID).Automations {
		if au.Title == "hello" && au.Once && au.Enabled {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected hello automation preserved and loaded into memory, got %+v", mgr.BotByID(b.ID).Automations)
	}

	// Scheduler fires the one-shot reminder when due and delivers reply into Home Chat.
	// Avoid colliding with the 03:00 nightly memory tidy-up tick if tests run around 02:58.
	evalAt := time.Now().Add(2 * time.Minute)
	if evalAt.Hour() == 3 && evalAt.Minute() == 0 {
		evalAt = evalAt.Add(2 * time.Minute)
	}
	if fired := mgr.Scheduler().EvaluateAt(evalAt); fired != 1 {
		t.Fatalf("expected 1 fired reminder, got %d", fired)
	}
	select {
	case gotPrompt := <-firedCh:
		if !strings.Contains(gotPrompt, "say hello") {
			t.Fatalf("unexpected executed prompt %q", gotPrompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sandbox-created one-shot reminder to execute")
	}
	select {
	case <-deliveredCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for automation delivery persistence before teardown")
	}
}

func TestConnectorsOfferCLIDedupAlreadyConnectedAndSandboxQueue(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	apiURL, err := mgr.StartControlServer()
	if err != nil {
		t.Fatalf("StartControlServer: %v", err)
	}
	defer mgr.StopControlServer()

	b, err := mgr.CreateBot(CreateBotInput{Name: "ReviewBot", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	chatID := b.Chats[0].ID
	// Add a streaming assistant message so OfferConnector places the card directly ABOVE it.
	streamMsg, err := mgr.AppendChatMessage(b.ID, chatID, BotMessage{Kind: "assistant", Streaming: true, Text: "Reviewing PR..."})
	if err != nil {
		t.Fatalf("AppendChatMessage: %v", err)
	}

	t.Setenv("COVE_BOT_API", apiURL)
	t.Setenv("COVE_BOT_AUTH", mgr.ControlToken())
	t.Setenv("COVE_BOT_TOKEN", "")
	t.Setenv("COVE_BOT_ID", b.Slug)
	t.Setenv("COVE_BOT_CHAT_ID", chatID)
	t.Setenv("COVE_BOTS_DIR", dir)

	var out, errBuf bytes.Buffer
	if err := RunCLI([]string{"bot", "connectors", "--offer", "github", "--reason", "Assign PR reviews via @mention"}, &out, &errBuf); err != nil {
		t.Fatalf("connectors --offer github: %v (stderr=%s)", err, errBuf.String())
	}
	msgs := mgr.BotByID(b.ID).Chats[0].Messages
	if len(msgs) < 2 || msgs[len(msgs)-1].ID != streamMsg.ID || msgs[len(msgs)-2].Kind != "offer_connect" || msgs[len(msgs)-2].ConnectorKind != ConnectorGitHub {
		t.Fatalf("expected offer_connect card directly above streaming reply, got %+v", msgs)
	}

	// Second --offer github must deduplicate instead of adding a second card.
	countBefore := len(msgs)
	out.Reset()
	if err := RunCLI([]string{"bot", "connectors", "--offer", "github", "--reason", "Updated reason"}, &out, &errBuf); err != nil {
		t.Fatalf("dedup --offer github: %v", err)
	}
	msgs = mgr.BotByID(b.ID).Chats[0].Messages
	if len(msgs) != countBefore || msgs[len(msgs)-2].Text != "Updated reason" {
		t.Fatalf("expected deduped offer card updated in place, got len=%d (was %d)", len(msgs), countBefore)
	}

	// Connecting GitHub must auto-mark pending offer cards as connected, and future --offer must be a no-op.
	if _, err := mgr.ConfigureConnector(b.ID, ConnectorConfig{Kind: ConnectorGitHub, Enabled: true}, "gho_synthetic"); err != nil {
		t.Fatalf("ConfigureConnector: %v", err)
	}
	msgs = mgr.BotByID(b.ID).Chats[0].Messages
	if msgs[len(msgs)-2].OfferStatus != "connected" {
		t.Fatalf("expected pending offer card auto-marked connected, got %q", msgs[len(msgs)-2].OfferStatus)
	}
	out.Reset()
	if err := RunCLI([]string{"bot", "connectors", "--offer", "github"}, &out, &errBuf); err != nil {
		t.Fatalf("already-connected --offer github: %v", err)
	}
	if !strings.Contains(out.String(), "already connected") || len(mgr.BotByID(b.ID).Chats[0].Messages) != countBefore {
		t.Fatalf("expected already-connected no-op, got stdout=%q", out.String())
	}

	// Sandbox fallback: when COVE_BOT_API is blocked, --offer queues .pending-offers.json and SyncAllSidecars ingests it.
	t.Setenv("COVE_BOT_API", "http://127.0.0.1:1")
	out.Reset()
	if err := RunCLI([]string{"bot", "connectors", "--offer", "linear", "--reason", "Sync Linear issues"}, &out, &errBuf); err != nil {
		t.Fatalf("sandbox --offer linear: %v (stderr=%s)", err, errBuf.String())
	}
	if !mgr.SyncAllSidecars() {
		t.Fatal("expected SyncAllSidecars to ingest queued .pending-offers.json")
	}
	foundLinear := false
	for _, m := range mgr.BotByID(b.ID).Chats[0].Messages {
		if m.Kind == "offer_connect" && m.ConnectorKind == ConnectorLinear && m.OfferStatus == "pending" {
			foundLinear = true
			break
		}
	}
	if !foundLinear {
		t.Fatalf("expected Linear offer card ingested from sandbox queue")
	}
}

func TestSchedulerSingleWriterLeaseAndTakeover(t *testing.T) {
	dir := t.TempDir()
	mgrA, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager A: %v", err)
	}
	b, err := mgrA.CreateBot(CreateBotInput{Name: "LeaseBot", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	// Use a deterministic timestamp away from the 03:00 nightly tidy-up tick.
	now := time.Date(2026, 6, 15, 10, 10, 0, 0, time.UTC)
	_, err = mgrA.AddAutomation(b.ID, Automation{
		Title:    "Lease check",
		Trigger:  "Once",
		Once:     true,
		RunAt:    now.Add(-time.Minute),
		Prompt:   "ping",
		Schedule: "Once",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("AddAutomation: %v", err)
	}
	mgrB, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager B: %v", err)
	}

	firedA := 0
	firedB := 0
	deliveredB := make(chan struct{}, 1)
	mgrB.SetOnDelivery(func(_ *Bot, _, _, _ string) {
		select {
		case deliveredB <- struct{}{}:
		default:
		}
	})
	mgrA.SetExecutor(func(_ context.Context, _ *Bot, _ string, _ string) (string, error) {
		firedA++
		return "ok-a", nil
	})
	mgrB.SetExecutor(func(_ context.Context, _ *Bot, _ string, _ string) (string, error) {
		firedB++
		return "ok-b", nil
	})

	// Leader A acquires lease.
	if !mgrA.Scheduler().acquireOrRenewLease(now) {
		t.Fatal("expected scheduler A to acquire lease")
	}
	// Follower B must NOT acquire lease while A holds it.
	if mgrB.Scheduler().acquireOrRenewLease(now.Add(2 * time.Second)) {
		t.Fatal("expected scheduler B to be blocked by active lease held by A")
	}
	if n := mgrB.Scheduler().EvaluateAt(now.Add(2 * time.Second)); n != 0 {
		t.Fatalf("expected follower B to fire 0 automations, got %d", n)
	}

	// Releasing A's lease via Stop allows B to take over immediately.
	mgrA.Scheduler().Stop()
	if !mgrB.Scheduler().acquireOrRenewLease(now.Add(3 * time.Second)) {
		t.Fatal("expected scheduler B to acquire lease immediately after A stopped")
	}
	if n := mgrB.Scheduler().EvaluateAt(now.Add(3 * time.Second)); n != 1 {
		t.Fatalf("expected new leader B to fire 1 due automation, got %d", n)
	}
	select {
	case <-deliveredB:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for leader B delivery persistence")
	}
	if firedA != 0 || firedB != 1 {
		t.Fatalf("expected firedA=0 firedB=1, got A=%d B=%d", firedA, firedB)
	}
}

func TestLocalPollingEventTriggersAndDedup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/search/issues"):
			_, _ = w.Write([]byte(`{"items":[{"id":101,"number":42,"title":"Fix cache race","html_url":"https://github.com/acme/demo/pull/42","repository_url":"https://api.github.com/repos/acme/demo"}]}`))
		case strings.HasPrefix(r.URL.Path, "/repos/acme/demo/actions/runs"):
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":202,"name":"CI","head_branch":"main","html_url":"https://github.com/acme/demo/actions/runs/202"}]}`))
		case r.URL.Path == "/graphql":
			_, _ = w.Write([]byte(`{"data":{"viewer":{"assignedIssues":{"nodes":[{"id":"lin-1","identifier":"ENG-7","title":"Add retry logic","url":"https://linear.app/acme/issue/ENG-7","state":{"name":"Todo"}}]}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevGH, prevLin := githubAPIBaseURL, linearGraphQLURL
	githubAPIBaseURL = srv.URL
	linearGraphQLURL = srv.URL + "/graphql"
	defer func() {
		githubAPIBaseURL = prevGH
		linearGraphQLURL = prevLin
	}()

	mgr, err := NewManager(t.TempDir(), NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	b, err := mgr.CreateBot(CreateBotInput{Name: "Watcher", Provider: "claude", AllowedRepos: []string{"acme/demo"}})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	_, _ = mgr.ConfigureConnector(b.ID, ConnectorConfig{Kind: ConnectorGitHub, Enabled: true}, "gho_synthetic")
	_, _ = mgr.ConfigureConnector(b.ID, ConnectorConfig{Kind: ConnectorLinear, Enabled: true}, "lin_synthetic")

	for _, ev := range []struct {
		src, filter string
	}{
		{EventGitHubReviewRequested, "acme/demo"},
		{EventGitHubCIFailed, "acme/demo"},
		{EventLinearAssigned, ""},
	} {
		if _, err := mgr.AddAutomation(b.ID, Automation{
			Title:       ev.src,
			Trigger:     "Event",
			EventSource: ev.src,
			EventFilter: ev.filter,
			Prompt:      "Inspect event",
			Enabled:     true,
		}); err != nil {
			t.Fatalf("AddAutomation %s: %v", ev.src, err)
		}
	}

	fired := make(chan string, 10)
	delivered := make(chan struct{}, 10)
	mgr.SetOnDelivery(func(_ *Bot, _, _, _ string) {
		delivered <- struct{}{}
	})
	mgr.SetExecutor(func(_ context.Context, _ *Bot, prompt string, _ string) (string, error) {
		fired <- prompt
		return "Handled event", nil
	})

	// Use a deterministic timestamp away from the 03:00 nightly tidy-up tick.
	t0 := time.Date(2026, 6, 15, 10, 10, 0, 0, time.UTC)
	if n := mgr.Scheduler().EvaluateAt(t0); n != 3 {
		t.Fatalf("expected 3 event triggers on first poll, got %d", n)
	}
	for i := 0; i < 3; i++ {
		select {
		case <-delivered:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for event delivery %d/3", i+1)
		}
	}
	// Second poll after throttle window must deduplicate all 3 already-seen events.
	if n := mgr.Scheduler().EvaluateAt(t0.Add(3 * time.Minute)); n != 0 {
		t.Fatalf("expected 0 duplicate triggers on second poll, got %d", n)
	}
}

func TestBotListAskCreateOfferStdioMCPMultiChatAndAutoMemory(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	apiURL, err := mgr.StartControlServer()
	if err != nil {
		t.Fatalf("StartControlServer: %v", err)
	}
	defer mgr.StopControlServer()

	lead, err := mgr.CreateBot(CreateBotInput{Name: "Lead", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot Lead: %v", err)
	}
	sec, err := mgr.CreateBot(CreateBotInput{Name: "SecBot", Provider: "codex", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot SecBot: %v", err)
	}
	mgr.SetExecutor(func(_ context.Context, b *Bot, prompt string, _ string) (string, error) {
		return "Reply from " + b.Name + ": " + prompt, nil
	})

	t.Setenv("COVE_BOT_API", apiURL)
	t.Setenv("COVE_BOT_AUTH", mgr.ControlToken())
	t.Setenv("COVE_BOT_ID", lead.Slug)
	t.Setenv("COVE_BOT_CHAT_ID", lead.Chats[0].ID)
	t.Setenv("COVE_BOTS_DIR", dir)

	// 1. cove bot list
	var out, errBuf bytes.Buffer
	if err := RunCLI([]string{"bot", "list"}, &out, &errBuf); err != nil {
		t.Fatalf("bot list: %v (%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), sec.Slug) {
		t.Fatalf("expected %s in bot list output, got %q", sec.Slug, out.String())
	}

	// 2. cove bot ask --to secbot
	out.Reset()
	if err := RunCLI([]string{"bot", "ask", "--to", sec.Slug, "--prompt", "Audit auth header"}, &out, &errBuf); err != nil {
		t.Fatalf("bot ask: %v (%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), "Reply from SecBot") {
		t.Fatalf("unexpected bot ask reply: %q", out.String())
	}

	// 3. cove bot create --offer + AcceptCreateBotOffer
	out.Reset()
	if err := RunCLI([]string{"bot", "create", "--offer", "--name", "Release Bot", "--purpose", "Cut weekly releases", "--provider", "claude"}, &out, &errBuf); err != nil {
		t.Fatalf("bot create --offer: %v (%s)", err, errBuf.String())
	}
	var offerMsgID string
	for _, m := range mgr.BotByID(lead.ID).Chats[0].Messages {
		if m.Kind == "offer_create_bot" && m.CreateBotOffer != nil && m.CreateBotOffer.Name == "Release Bot" {
			offerMsgID = m.ID
			break
		}
	}
	if offerMsgID == "" {
		t.Fatalf("expected offer_create_bot message appended")
	}
	createdBot, err := mgr.AcceptCreateBotOffer(lead.ID, lead.Chats[0].ID, offerMsgID, "Owner")
	if err != nil {
		t.Fatalf("AcceptCreateBotOffer: %v", err)
	}
	if createdBot.Name != "Release Bot" || mgr.BotByID(createdBot.ID) == nil {
		t.Fatalf("expected Release Bot created, got %+v", createdBot)
	}

	// 4. cove bot tools add --command (stdio MCP) + ResolveMCPServers
	out.Reset()
	if err := RunCLI([]string{"bot", "tools", "add", "--name", "LocalFS", "--command", "npx", "--args", "-y @mcp/fs /tmp"}, &out, &errBuf); err != nil {
		t.Fatalf("bot tools add stdio: %v (%s)", err, errBuf.String())
	}
	mcps := mgr.ResolveMCPServers(lead.ID)
	foundStdio := false
	for _, srv := range mcps {
		if srv["type"] == "stdio" && srv["command"] == "npx" {
			foundStdio = true
			break
		}
	}
	if !foundStdio {
		t.Fatalf("expected stdio MCP resolved, got %+v", mcps)
	}

	// 5. Multi-chat CRUD + ResetChatSession
	ch, err := mgr.CreateChat(lead.ID, "Release Prep")
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if err := mgr.RenameChat(lead.ID, ch.ID, "Release v2"); err != nil {
		t.Fatalf("RenameChat: %v", err)
	}
	_ = mgr.SetChatSessionID(lead.ID, ch.ID, "sess-123")
	if err := mgr.ResetChatSession(lead.ID, ch.ID, false); err != nil {
		t.Fatalf("ResetChatSession: %v", err)
	}
	if err := mgr.DeleteChat(lead.ID, ch.ID); err != nil {
		t.Fatalf("DeleteChat: %v", err)
	}

	// 6. Auto-memory extraction (<remember>...</remember>)
	cleaned, added := mgr.ExtractAndSaveAutoMemories(lead.ID, "Sure! <remember>Always run go vet before tagging releases</remember> Done.")
	if len(added) != 1 || strings.Contains(cleaned, "<remember>") {
		t.Fatalf("expected 1 auto-extracted memory and stripped tag, got added=%d cleaned=%q", len(added), cleaned)
	}
	// Duplicate fact must not be added twice.
	if _, dup := mgr.ExtractAndSaveAutoMemories(lead.ID, "<remember>Always run go vet before tagging releases</remember>"); len(dup) != 0 {
		t.Fatalf("expected duplicate auto-memory ignored, got %d", len(dup))
	}
}

func TestCLIWorkspace(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"COVE_BOT_API", "COVE_BOT_AUTH", "COVE_BOT_TOKEN", "COVE_BOTS_DIR", "COVE_BOT_ID"} {
		t.Setenv(key, "")
	}
	t.Setenv("COVE_DISABLE_KEYCHAIN", "1")
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	prefs := filepath.Join(dir, "custom", "preferences.json")
	t.Setenv("COVE_PREFS_PATH", prefs)
	m, err := NewManager(WorkspaceDir(prefs), NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateBot(CreateBotInput{Name: "Synthetic"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunCLI([]string{"bot", "list"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Synthetic") {
		t.Fatal(out.String())
	}
}

func TestCLIChannelOffer(t *testing.T) {
	m, id := goalFixture(t)
	t.Setenv("COVE_DISABLE_KEYCHAIN", "1")
	t.Setenv("COVE_BOTS_DIR", m.Store().Root())
	t.Setenv("COVE_BOT_ID", id)
	t.Setenv("COVE_BOT_CHAT_ID", "")
	m.Connectors().Start(t.Context())
	defer m.Connectors().Stop()
	if _, err := m.ConfigureConnector(id, ConnectorConfig{Kind: ConnectorFeishu, Enabled: true}, ""); err != nil {
		t.Fatal(err)
	}
	api, err := m.StartControlServer()
	if err != nil {
		t.Fatal(err)
	}
	defer m.StopControlServer()
	t.Setenv("COVE_BOT_AUTH", m.ControlToken())
	for _, url := range []string{"", api} {
		t.Setenv("COVE_BOT_API", url)
		var out bytes.Buffer
		if err := RunCLI([]string{"bot", "connectors", "--offer", "feishu", "--json"}, &out, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"already_connected": false`) {
			t.Errorf("missing secret suppressed offer: %s", out.String())
		}
		out.Reset()
		if err := RunCLI([]string{"bot", "connectors", "--json"}, &out, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"status": "missingSecret"`) {
			t.Errorf("missing status: %s", out.String())
		}
	}
}

func TestIsSilentReply(t *testing.T) {
	silent := []string{
		"",
		"   \n\t  ",
		"OK",
		"ok",
		"OK.",
		"NO_REPLY",
		"`NO_REPLY`",
		"**NO_REPLY**",
		"NO_REPLY.",
		"HEARTBEAT_OK",
		"Checked inbox.\nNO_REPLY",
		"Checked inbox.\nHEARTBEAT_OK",
	}
	for _, s := range silent {
		if !IsSilentReply(s) {
			t.Errorf("IsSilentReply(%q) = false, want true", s)
		}
	}
	loud := []string{
		"Found 2 urgent emails requiring reply.",
		"Deploy OK? Need approval.",
		"Action required:\nOK",
		"Reminder: mention NO_REPLY in docs.",
	}
	for _, s := range loud {
		if IsSilentReply(s) {
			t.Errorf("IsSilentReply(%q) = true, want false", s)
		}
	}
}

func TestSilentAutomationAndLookAroundBehavior(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.WaitBackgroundRuns()
	b, err := mgr.CreateBot(CreateBotInput{Name: "Watcher", Provider: "claude"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	if err := mgr.ToggleUpkeep(b.ID, "look_around"); err != nil {
		t.Fatalf("ToggleUpkeep: %v", err)
	}

	var replyMu sync.Mutex
	nextReply := "NO_REPLY"
	var nextErr error
	var lastPrompt string
	doneCh := make(chan struct{}, 16)
	var deliveries []string
	mgr.SetOnDelivery(func(_ *Bot, _ string, title, body string) {
		replyMu.Lock()
		deliveries = append(deliveries, title+"::"+body)
		replyMu.Unlock()
	})
	mgr.SetExecutor(func(_ context.Context, _ *Bot, prompt, _ string) (string, error) {
		replyMu.Lock()
		lastPrompt = prompt
		r, e := nextReply, nextErr
		replyMu.Unlock()
		return r, e
	})
	mgr.SetOnChange(func() {
		select {
		case doneCh <- struct{}{}:
		default:
		}
	})

	waitActivity := func(substr string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			for _, act := range mgr.BotByID(b.ID).Activity {
				if strings.Contains(act.Summary, substr) {
					// Drain trailing notifyDelivery/notifyChange calls in the same goroutine
					// before the next test step resets deliveries or mutates nextReply.
					mgr.WaitBackgroundRuns()
					return
				}
			}
			select {
			case <-doneCh:
			case <-deadline:
				t.Fatalf("timed out waiting for activity containing %q; got %+v", substr, mgr.BotByID(b.ID).Activity)
			}
		}
	}

	initialMsgs := len(mgr.BotByID(b.ID).Chats[0].Messages)

	// 1. SilentWhenOK automation with silent reply + auto-memory stays silent in Home Chat & delivery.
	silentAu, err := mgr.AddAutomation(b.ID, Automation{
		Trigger:      "Schedule",
		CronExpr:     "*/15 * * * *",
		Title:        "Inbox Watch",
		Prompt:       "Check important mail",
		SilentWhenOK: true,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("AddAutomation silent: %v", err)
	}
	replyMu.Lock()
	nextReply = "<remember>Last inbox check clean</remember>\nNO_REPLY"
	nextErr = nil
	replyMu.Unlock()
	if _, err := mgr.RunAutomation(b.ID, silentAu.ID, false); err != nil {
		t.Fatalf("RunAutomation silent: %v", err)
	}
	waitActivity(`Silent · automation "Inbox Watch"`)
	if got := len(mgr.BotByID(b.ID).Chats[0].Messages); got != initialMsgs {
		t.Fatalf("silent automation posted to Home Chat: got %d msgs, want %d", got, initialMsgs)
	}
	replyMu.Lock()
	if len(deliveries) != 0 || !strings.Contains(lastPrompt, SilentReplyToken) {
		t.Fatalf("unexpected deliveries=%v or prompt=%q", deliveries, lastPrompt)
	}
	replyMu.Unlock()
	foundMem := false
	for _, m := range mgr.BotByID(b.ID).Memories {
		if strings.Contains(m.Fact, "Last inbox check clean") {
			foundMem = true
		}
	}
	if !foundMem {
		t.Fatalf("expected auto-memory saved during silent run")
	}

	// 2. SilentWhenOK automation with actionable finding posts to Home Chat and notifies delivery.
	replyMu.Lock()
	nextReply = "Urgent email from billing requires approval."
	nextErr = nil
	replyMu.Unlock()
	if _, err := mgr.RunAutomation(b.ID, silentAu.ID, false); err != nil {
		t.Fatalf("RunAutomation finding: %v", err)
	}
	waitActivity(`Completed automation "Inbox Watch"`)
	msgs := mgr.BotByID(b.ID).Chats[0].Messages
	if len(msgs) != initialMsgs+1 ||
		msgs[len(msgs)-1].TriggerKind != TriggerAutomation ||
		msgs[len(msgs)-1].TriggerLabel != "Inbox Watch" ||
		!strings.Contains(msgs[len(msgs)-1].Text, "Urgent email from billing") {
		t.Fatalf("expected actionable finding in Home Chat with trigger header, got %+v", msgs)
	}
	replyMu.Lock()
	if len(deliveries) != 1 {
		t.Fatalf("expected 1 delivery for finding, got %v", deliveries)
	}
	replyMu.Unlock()

	// 3. SilentWhenOK automation that fails still reports error to Home Chat.
	replyMu.Lock()
	nextReply = ""
	nextErr = context.DeadlineExceeded
	replyMu.Unlock()
	if _, err := mgr.RunAutomation(b.ID, silentAu.ID, false); err != nil {
		t.Fatalf("RunAutomation err: %v", err)
	}
	waitActivity(`Automation "Inbox Watch" failed`)
	msgs = mgr.BotByID(b.ID).Chats[0].Messages
	if len(msgs) != initialMsgs+2 || !msgs[len(msgs)-1].Failed {
		t.Fatalf("expected failed message in Home Chat, got %+v", msgs)
	}

	// 4. Non-silent automation (SilentWhenOK=false) still posts even when reply is "OK".
	loudAu, err := mgr.AddAutomation(b.ID, Automation{
		Trigger:      "Schedule",
		CronExpr:     "0 9 * * *",
		Title:        "Daily Status",
		Prompt:       "Report status",
		SilentWhenOK: false,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("AddAutomation loud: %v", err)
	}
	replyMu.Lock()
	nextReply = "OK"
	nextErr = nil
	replyMu.Unlock()
	if _, err := mgr.RunAutomation(b.ID, loudAu.ID, false); err != nil {
		t.Fatalf("RunAutomation loud: %v", err)
	}
	waitActivity(`Completed automation "Daily Status"`)
	msgs = mgr.BotByID(b.ID).Chats[0].Messages
	if len(msgs) != initialMsgs+3 {
		t.Fatalf("non-silent automation should post to Home Chat, got %d msgs", len(msgs))
	}

	// 5. LookAround stays silent on NO_REPLY / empty / OK. and records silent activity.
	beforeLook := len(mgr.BotByID(b.ID).Chats[0].Messages)
	replyMu.Lock()
	nextReply = "<remember>Lookaround checked</remember>\nNO_REPLY"
	nextErr = nil
	deliveries = nil
	replyMu.Unlock()
	if err := mgr.RunLookAround(b.ID); err != nil {
		t.Fatalf("RunLookAround: %v", err)
	}
	waitActivity("Silent · nothing needed attention")
	if got := len(mgr.BotByID(b.ID).Chats[0].Messages); got != beforeLook {
		t.Fatalf("LookAround posted to Home Chat when silent: got %d, want %d", got, beforeLook)
	}
	replyMu.Lock()
	if len(deliveries) != 0 {
		t.Fatalf("LookAround triggered delivery when silent: %v", deliveries)
	}
	replyMu.Unlock()
}

func TestCLISilentAutomationFlags(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	bot, err := mgr.CreateBot(CreateBotInput{Name: "MailWatch", Provider: "claude"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	apiURL, err := mgr.StartControlServer()
	if err != nil {
		t.Fatalf("StartControlServer: %v", err)
	}
	defer mgr.StopControlServer()

	t.Setenv("COVE_BOT_AUTH", mgr.ControlToken())
	t.Setenv("COVE_BOT_ID", bot.ID)
	t.Setenv("COVE_BOTS_DIR", dir)

	for _, url := range []string{apiURL, ""} {
		t.Setenv("COVE_BOT_API", url)
		runCLI := func(args ...string) string {
			t.Helper()
			var out, errBuf bytes.Buffer
			if err := RunCLI(args, &out, &errBuf); err != nil {
				t.Fatalf("RunCLI(%v) via %q failed: %v (stderr=%s)", args, url, err, errBuf.String())
			}
			return out.String()
		}

		createdJSON := runCLI("automations", "create", "--name", "Silent Check", "--trigger", "hourly", "--silent", "--prompt", "Check inbox", "--json")
		var created Automation
		if err := json.Unmarshal([]byte(createdJSON), &created); err != nil {
			t.Fatalf("decode created: %v", err)
		}
		if !created.SilentWhenOK {
			t.Fatalf("expected SilentWhenOK=true via %q, got %+v", url, created)
		}
		if listOut := runCLI("automations", "list"); !strings.Contains(listOut, "[silent]") {
			t.Fatalf("expected [silent] marker in list output: %s", listOut)
		}

		// Rename without touching silent flag must preserve SilentWhenOK=true.
		editedJSON := runCLI("automations", "edit", "--id", created.ID, "--name", "Silent Check v2", "--json")
		var edited Automation
		if err := json.Unmarshal([]byte(editedJSON), &edited); err != nil {
			t.Fatalf("decode edited: %v", err)
		}
		if !edited.SilentWhenOK || edited.Title != "Silent Check v2" {
			t.Fatalf("rename should preserve SilentWhenOK=true, got %+v", edited)
		}

		// --no-silent disables it.
		offJSON := runCLI("automations", "edit", "--id", created.ID, "--no-silent", "--json")
		var off Automation
		if err := json.Unmarshal([]byte(offJSON), &off); err != nil {
			t.Fatalf("decode off: %v", err)
		}
		if off.SilentWhenOK {
			t.Fatalf("expected --no-silent to disable SilentWhenOK, got %+v", off)
		}

		// --silent re-enables it.
		onJSON := runCLI("automations", "edit", "--id", created.ID, "--silent", "--json")
		var on Automation
		if err := json.Unmarshal([]byte(onJSON), &on); err != nil {
			t.Fatalf("decode on: %v", err)
		}
		if !on.SilentWhenOK {
			t.Fatalf("expected --silent to re-enable SilentWhenOK, got %+v", on)
		}
		runCLI("automations", "remove", "--id", created.ID)
	}

	agentsMD := RenderManagedAgentsMD(bot, mgr.Store().BotDir(bot.Slug))
	if !strings.Contains(agentsMD, "--silent") {
		t.Fatalf("RenderManagedAgentsMD missing --silent docs")
	}
}

func TestMultipleCustomMCPViaCLIAndControlAPI(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	bot, err := mgr.CreateBot(CreateBotInput{Name: "ToolBot", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	apiURL, err := mgr.StartControlServer()
	if err != nil {
		t.Fatalf("StartControlServer: %v", err)
	}
	defer mgr.StopControlServer()

	t.Setenv("COVE_BOT_API", apiURL)
	t.Setenv("COVE_BOT_AUTH", mgr.ControlToken())
	t.Setenv("COVE_BOT_ID", bot.ID)

	runCLI := func(args ...string) string {
		t.Helper()
		var out, errBuf bytes.Buffer
		if err := RunCLI(args, &out, &errBuf); err != nil {
			t.Fatalf("RunCLI %v: %v (stderr=%s)", args, err, errBuf.String())
		}
		return out.String()
	}

	var first, second ConnectorConfig
	if err := json.Unmarshal([]byte(runCLI("bot", "tools", "add", "--name", "Docs", "--url", "https://docs.example.test/mcp", "--token", "sec_1", "--json")), &first); err != nil {
		t.Fatalf("decode first: %v", err)
	}
	if err := json.Unmarshal([]byte(runCLI("bot", "tools", "add", "--name", "LocalFS", "--command", "npx", "--args", "-y @mcp/fs /tmp", "--json")), &second); err != nil {
		t.Fatalf("decode second: %v", err)
	}
	if first.ID == "" || second.ID == "" || first.ID == second.ID {
		t.Fatalf("expected distinct IDs, got first=%+v second=%+v", first, second)
	}

	listOut := runCLI("bot", "tools", "list", "--json")
	var listed []struct {
		ID      string        `json:"id"`
		Kind    ConnectorKind `json:"kind"`
		Name    string        `json:"name"`
		URL     string        `json:"url"`
		Command string        `json:"command"`
	}
	if err := json.Unmarshal([]byte(listOut), &listed); err != nil {
		t.Fatalf("decode tools list: %v (%s)", err, listOut)
	}
	if len(listed) != 2 {
		t.Fatalf("expected 2 custom MCP tools, got %d (%+v)", len(listed), listed)
	}

	// Removing by --id deletes only the targeted custom MCP.
	runCLI("bot", "tools", "rm", "--id", first.ID)
	listAfter := runCLI("bot", "tools", "list", "--json")
	listed = nil
	if err := json.Unmarshal([]byte(listAfter), &listed); err != nil {
		t.Fatalf("decode tools list after rm: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != second.ID || listed[0].Command != "npx" {
		t.Fatalf("expected only second custom MCP to remain, got %+v", listed)
	}
}

func TestControlEnvPreservesMixedCasePathOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows Path casing test")
	}
	t.Setenv("COVE_BIN", filepath.Join(t.TempDir(), "cove.exe"))
	root := t.TempDir()
	mgr, err := NewManager(root, NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	origDir := t.TempDir()
	env := mgr.ControlEnv("bot-1", "chat-1", []string{"Path=" + origDir})
	var pathValues []string
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			pathValues = append(pathValues, v)
		}
	}
	if len(pathValues) != 1 {
		t.Fatalf("expected exactly 1 PATH entry, got %d: %v", len(pathValues), pathValues)
	}
	shimDir := filepath.Join(root, ".bin")
	if !strings.Contains(pathValues[0], origDir) || !strings.Contains(pathValues[0], shimDir) {
		t.Fatalf("expected PATH entry %q to contain both %q and %q", pathValues[0], origDir, shimDir)
	}
}
