package bots

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"cove/internal/process"
)

func goalFixture(t *testing.T) (*Manager, string) {
	t.Helper()
	m, err := NewManager(t.TempDir(), NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.CreateBot(CreateBotInput{Name: "mock-scout", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	return m, b.ID
}

func goalChange(t *testing.T, m *Manager, id string, change GoalChange) GoalBoard {
	t.Helper()
	if err := m.ChangeGoal(id, change); err != nil {
		t.Fatal(err)
	}
	return m.GoalBoards()[id]
}

func goalTick(m *Manager, now time.Time) int {
	n := m.Scheduler().EvaluateAt(now)
	m.goalWG.Wait()
	return n
}

func TestGoalProgressBudgetAndRestart(t *testing.T) {
	m, id := goalFixture(t)
	board := goalChange(t, m, id, GoalChange{Action: "create", Objective: "track mock releases"})
	if board.Mode != "suggest" || board.Limit != 6 {
		t.Fatal(board)
	}
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)
	var prompts []string
	var alerts int
	m.SetOnDelivery(func(*Bot, string, string, string) { alerts++ })
	m.SetGoalExecutor(func(_ context.Context, b *Bot, prompt, dir string) (string, error) {
		prompts = append(prompts, prompt)
		return `{"plan":"check mock feed","progress":"read A","reflection":"prefer primary sources","next":"compare B","finding":"mock release","source":"https://mock.example.test/a","hours":2}`, nil
	})
	if goalTick(m, now) != 1 || goalTick(m, now.Add(time.Hour)) != 0 || goalTick(m, now.Add(2*time.Hour)) != 1 {
		t.Fatal("cadence")
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "prefer primary sources") || !strings.Contains(prompts[1], "compare B") || alerts != 1 {
		t.Fatal(prompts, alerts)
	}
	goalChange(t, m, id, GoalChange{Action: "settings", Mode: "auto", Limit: 2})
	m.Scheduler().Stop()
	next, err := NewManager(m.Store().Root(), NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	next.SetGoalExecutor(m.goalExecutor)
	if goalTick(next, now.Add(5*time.Hour)) != 0 || goalTick(next, now.AddDate(0, 0, 1)) != 1 {
		t.Fatal("budget persisted or reset incorrectly")
	}
	g := next.GoalBoards()[id].Goals[0]
	if len(g.Journal) != 3 || g.ID != board.Goals[0].ID {
		t.Fatal(g)
	}
}

func TestGoalControlsFailuresAndFairness(t *testing.T) {
	m, id := goalFixture(t)
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)
	goalChange(t, m, id, GoalChange{Action: "settings", Mode: "passive", Limit: 12})
	a := goalChange(t, m, id, GoalChange{Action: "create", Objective: "mock A"}).Goals[0]
	goalChange(t, m, id, GoalChange{Action: "create", Objective: "mock B"})
	m.SetGoalExecutor(func(_ context.Context, b *Bot, prompt, dir string) (string, error) {
		if strings.Contains(prompt, "mock B") {
			return `{"plan":"bounded","progress":"done","done":true}`, nil
		}
		return "invalid", nil
	})
	if goalTick(m, now) != 0 {
		t.Fatal("passive")
	}
	goalChange(t, m, id, GoalChange{Action: "settings", Mode: "auto", Limit: 12})
	for i := range 4 {
		if goalTick(m, now.Add(time.Duration(i)*4*time.Hour)) != 1 {
			t.Fatal(i)
		}
	}
	board := m.GoalBoards()[id]
	if board.Goals[0].Status != "paused" || board.Goals[1].Status != "done" {
		t.Fatal(board)
	}
	goalChange(t, m, id, GoalChange{Action: "edit", ID: a.ID, Objective: "revised"})
	goalChange(t, m, id, GoalChange{Action: "resume", ID: a.ID})
	if _, err := m.TogglePause(id); err != nil {
		t.Fatal(err)
	}
	if goalTick(m, now.Add(20*time.Hour)) != 0 {
		t.Fatal("paused bot ran")
	}
	if _, err := m.TogglePause(id); err != nil {
		t.Fatal(err)
	}
	goalChange(t, m, id, GoalChange{Action: "stop", ID: a.ID})
	if goalTick(m, now.Add(21*time.Hour)) != 0 {
		t.Fatal("stopped goal ran")
	}
	for _, bad := range []GoalChange{{Action: "resume", ID: a.ID}, {Action: "create", Objective: " "}, {Action: "settings", Mode: "unknown", Limit: 6}, {Action: "settings", Mode: "auto", Limit: 0}, {Action: "create", Objective: "x", Helper: id}} {
		if m.ChangeGoal(id, bad) == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestGoalPauseDiscardsLateResult(t *testing.T) {
	m, id := goalFixture(t)
	g := goalChange(t, m, id, GoalChange{Action: "create", Objective: "mock"}).Goals[0]
	started := make(chan struct{})
	m.SetGoalExecutor(func(ctx context.Context, _ *Bot, _, _ string) (string, error) {
		close(started)
		<-ctx.Done()
		return "", errors.New("cancelled")
	})
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)
	if m.Scheduler().EvaluateAt(now) != 1 {
		t.Fatal("not scheduled")
	}
	<-started
	if m.Scheduler().EvaluateAt(now.Add(time.Minute)) != 0 {
		t.Fatal("overlapping runs")
	}
	goalChange(t, m, id, GoalChange{Action: "pause", ID: g.ID})
	m.goalWG.Wait()
	got := m.GoalBoards()[id].Goals[0]
	if got.Status != "paused" || len(got.Journal) != 0 || got.Failures != 0 {
		t.Fatal(got)
	}
}

func TestGoalHelperAndSkillApproval(t *testing.T) {
	m, id := goalFixture(t)
	helper, err := m.CreateBot(CreateBotInput{Name: "mock-peer", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	goalChange(t, m, id, GoalChange{Action: "settings", Mode: "auto", Limit: 6})
	g := goalChange(t, m, id, GoalChange{Action: "create", Objective: "mock analysis", Helper: helper.ID}).Goals[0]
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)
	var calls []string
	m.SetGoalExecutor(func(_ context.Context, b *Bot, prompt, dir string) (string, error) {
		calls = append(calls, b.ID)
		if b.ID == helper.ID {
			return "peer evidence", nil
		}
		if len(calls) > 1 && !strings.Contains(prompt, "peer evidence") {
			t.Error("lost peer response")
		}
		return `{"plan":"audit","progress":"draft","next":"verify","ask":"review mock","skill":"Compare mock inputs twice","hours":1}`, nil
	})
	for i := range 3 {
		goalTick(m, now.Add(time.Duration(i)*time.Hour))
	}
	if strings.Join(calls, ",") != "mock-scout,mock-peer,mock-scout" || m.GoalBoards()[id].Used != 3 {
		t.Fatal(calls)
	}
	if len(m.BotByID(id).Abilities) != 0 {
		t.Fatal("installed without consent")
	}
	other, err := NewManager(m.Store().Root(), NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.AddMemory(id, "mock fact"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.CreateChat(id, "mock chat"); err != nil {
		t.Fatal(err)
	}
	goalChange(t, m, id, GoalChange{Action: "accept", ID: g.ID, Text: "Compare mock inputs twice"})
	disk, err := m.Store().LoadBot(id)
	if err != nil || len(disk.Memories) != 2 || len(disk.Chats) != 2 || len(disk.Abilities) != 1 {
		t.Fatal("skill approval overwrote concurrent edits", err)
	}
	if len(m.BotByID(id).Abilities) != 1 {
		t.Fatal("skill not saved")
	}
	other.SyncAllSidecars()
	if len(other.BotByID(id).Abilities) != 1 {
		t.Fatal("resident missed approved skill")
	}
}

func TestGoalSharedStoreLeaseAndPausedOwner(t *testing.T) {
	desktop, _ := goalFixture(t)
	resident, err := NewManager(desktop.Store().Root(), NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)
	exec := func(context.Context, *Bot, string, string) (string, error) {
		return `{"plan":"check","progress":"confirmed","next":"retry","finding":"issue B"}`, nil
	}
	resident.SetGoalExecutor(exec)
	desktop.SetGoalExecutor(exec)
	goalTick(resident, now)
	b, err := desktop.CreateBot(CreateBotInput{Name: "mock-new", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	goalChange(t, desktop, b.ID, GoalChange{Action: "create", Objective: "watch mock"})
	if goalTick(desktop, now) != 1 {
		t.Fatal("resident lease blocked new desktop bot")
	}
	if err = resident.Reload(); err != nil {
		t.Fatal(err)
	}
	if goalTick(resident, now) != 0 {
		t.Fatal("duplicate goal run")
	}
	if _, err = desktop.TogglePause(b.ID); err != nil {
		t.Fatal(err)
	}
	if goalTick(resident, now.Add(6*time.Hour)) != 0 {
		t.Fatal("paused owner ran on resident")
	}
}

func TestGoalDiscoveryFeedbackAndReview(t *testing.T) {
	m, id := goalFixture(t)
	g := goalChange(t, m, id, GoalChange{Action: "create", Objective: "evaluate synthetic reports"}).Goals[0]
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)
	m.SetGoalExecutor(func(_ context.Context, _ *Bot, prompt, dir string) (string, error) {
		if strings.Contains(prompt, "prioritize examples") {
			return `{"plan":"check examples","progress":"done","done":true}`, nil
		}
		return "Looking at available evidence.\n```json\n" + `{"plan":"check mock data","progress":"reviewed","question":"which scope?","proposal":"compare mock trends"}` + "\n```", nil
	})
	goalTick(m, now)
	got := m.GoalBoards()[id].Goals[0]
	if got.Status != "paused" || len(got.Journal) != 1 || got.Journal[0].Finding != "which scope?" || got.Journal[0].Proposal != "compare mock trends" {
		t.Fatal(got)
	}
	goalChange(t, m, id, GoalChange{Action: "edit", ID: g.ID, Objective: "prioritize examples"})
	goalChange(t, m, id, GoalChange{Action: "resume", ID: g.ID})
	goalTick(m, now.Add(time.Minute))
	if m.GoalBoards()[id].Goals[0].Status != "done" {
		t.Fatal("lost feedback")
	}
}

func TestGoalOwnerAnswerResumesOnOwnerWithoutPeerHijack(t *testing.T) {
	m, id := goalFixture(t)
	peer, err := m.CreateBot(CreateBotInput{Name: "mock-peer", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	goalChange(t, m, id, GoalChange{Action: "settings", Mode: "auto", Limit: 6})
	g := goalChange(t, m, id, GoalChange{Action: "create", Objective: "review mock scope", Helper: peer.ID}).Goals[0]
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)

	var calls []string
	var prompts []string
	step := 0
	m.SetGoalExecutor(func(_ context.Context, b *Bot, prompt, _ string) (string, error) {
		calls = append(calls, b.ID)
		prompts = append(prompts, prompt)
		step++
		switch step {
		case 1:
			return `{"plan":"scope","progress":"paused","question":"use staging or prod?","hours":2}`, nil
		case 2:
			return `{"plan":"verify","progress":"checked staging","next":"ask peer","ask":"verify staging mock","hours":1}`, nil
		case 3:
			return "peer staging evidence", nil
		default:
			return `{"plan":"finish","progress":"all verified","done":true}`, nil
		}
	})

	goalTick(m, now)
	paused := m.GoalBoards()[id].Goals[0]
	if paused.Status != "paused" || paused.Journal[0].Finding != "use staging or prod?" {
		t.Fatalf("expected paused question, got %+v", paused)
	}

	if err := m.ChangeGoal(id, GoalChange{Action: "answer", ID: g.ID, Text: "   "}); err == nil {
		t.Fatal("accepted empty goal answer")
	}

	answered := goalChange(t, m, id, GoalChange{Action: "answer", ID: g.ID, Text: "Use staging only"}).Goals[0]
	if answered.Status != "active" || answered.Answer != "Use staging only" || answered.Ask != "" || !answered.NextRun.IsZero() {
		t.Fatalf("unexpected goal after answer: %+v", answered)
	}

	// Next tick must run on the owner bot with the owner's answer (not the peer).
	goalTick(m, now.Add(time.Minute))
	if calls[1] != id {
		t.Fatalf("answer turn ran on %q, want owner %q", calls[1], id)
	}
	if !strings.Contains(prompts[1], "Use staging only") {
		t.Fatalf("owner answer missing from prompt: %s", prompts[1])
	}
	afterAnswer := m.GoalBoards()[id].Goals[0]
	if afterAnswer.Answer != "" || afterAnswer.Ask != "verify staging mock" {
		t.Fatalf("expected answer cleared and peer ask preserved, got %+v", afterAnswer)
	}

	// Peer-bot auto dispatch still works on the subsequent tick.
	goalTick(m, now.Add(2*time.Hour))
	if calls[2] != peer.ID {
		t.Fatalf("peer dispatch ran on %q, want peer %q", calls[2], peer.ID)
	}

	goalTick(m, now.Add(3*time.Hour))
	if m.GoalBoards()[id].Goals[0].Status != "done" {
		t.Fatalf("expected done goal, got %+v", m.GoalBoards()[id].Goals[0])
	}
	if err := m.ChangeGoal(id, GoalChange{Action: "answer", ID: g.ID, Text: "late"}); err == nil {
		t.Fatal("accepted answer on closed goal")
	}
}

func TestGoalDeliveryPreservesOtherHostsChanges(t *testing.T) {
	m, id := goalFixture(t)
	goalChange(t, m, id, GoalChange{Action: "create", Objective: "track mock report"})
	peer, err := NewManager(m.Store().Root(), NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	m.SetGoalExecutor(func(context.Context, *Bot, string, string) (string, error) {
		if _, err := peer.AddMemory(id, "mock fact"); err != nil {
			t.Error(err)
		}
		if _, err := peer.CreateChat(id, "new mock chat"); err != nil {
			t.Error(err)
		}
		return `{"plan":"check","progress":"mock result","done":true}`, nil
	})
	goalTick(m, time.Date(2030, 5, 2, 8, 0, 0, 0, time.UTC))
	disk, err := peer.Store().LoadBot(id)
	if err != nil || len(disk.Chats) != 2 || len(disk.Memories) != 2 || len(disk.Chats[0].Messages) != 2 {
		t.Fatal("concurrent edits lost", err)
	}
	alerts := 0
	peer.SetOnDelivery(func(_ *Bot, _, _, _ string) { alerts++ })
	goalChange(t, peer, id, GoalChange{Action: "settings", Mode: "suggest", Limit: 4})
	peer.SyncAllSidecars()
	peer.SyncAllSidecars()
	if len(peer.BotByID(id).Chats[0].Messages) != 2 || alerts != 1 {
		t.Fatal("desktop missed or duplicated resident delivery", alerts)
	}
}

func TestGoalPeerPauseAcrossHosts(t *testing.T) {
	m, id := goalFixture(t)
	peer, err := m.CreateBot(CreateBotInput{Name: "mock-pair", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	goalChange(t, m, id, GoalChange{Action: "settings", Mode: "auto", Limit: 6})
	goalChange(t, m, id, GoalChange{Action: "create", Objective: "watch mock", Helper: peer.ID})
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)
	m.SetGoalExecutor(func(_ context.Context, b *Bot, prompt, dir string) (string, error) {
		if b.ID != id {
			t.Error("paused helper ran")
		}
		return `{"plan":"audit","progress":"draft","next":"verify","ask":"review mock","hours":1}`, nil
	})
	goalTick(m, now)
	other, err := NewManager(m.Store().Root(), NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = other.TogglePause(peer.ID); err != nil {
		t.Fatal(err)
	}
	goalTick(m, now.Add(time.Hour))
}

func TestGoalReplacement(t *testing.T) {
	m, id := goalFixture(t)
	input := CreateBotInput{Name: "mock-pair", Provider: "claude"}
	peer, err := m.CreateBot(input)
	if err != nil {
		t.Fatal(err)
	}
	goalChange(t, m, id, GoalChange{Action: "settings", Mode: "auto", Limit: 6})
	goalChange(t, m, id, GoalChange{Action: "create", Objective: "watch mock", Helper: peer.ID})
	now := time.Date(2030, 5, 1, 9, 0, 0, 0, time.UTC)
	m.SetGoalExecutor(func(_ context.Context, b *Bot, _, _ string) (string, error) {
		if b.ID != id {
			t.Error("replacement received old request")
		}
		return `{"plan":"audit","progress":"draft","next":"verify","ask":"review mock","hours":1}`, nil
	})
	goalTick(m, now)
	stale, err := NewManager(m.Store().Root(), NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteBot(peer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateBot(input); err != nil {
		t.Fatal(err)
	}
	goalTick(m, now.Add(time.Hour))
	if err := m.ChangeGoal(id, GoalChange{Action: "create", Objective: "new mock", Helper: peer.ID, HelperCreatedAt: peer.CreatedAt}); err == nil {
		t.Error("stale selection authorized a replacement")
	}
	if err := stale.ChangeGoal(peer.ID, GoalChange{Action: "create", Objective: "old owner"}); err == nil {
		t.Error("stale owner wrote replacement board")
	}
}

func TestGoalResultDuringEdit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, id := goalFixture(t)
		goalChange(t, m, id, GoalChange{Action: "create", Objective: "mock"})
		entered, release := make(chan struct{}), make(chan struct{})
		m.SetGoalExecutor(func(context.Context, *Bot, string, string) (string, error) {
			close(entered)
			<-release
			return `{"plan":"check","progress":"confirmed","done":true,"source":"https://mock.example.test/report"}`, nil
		})
		if !m.scheduleGoal(id, time.Now()) {
			t.Fatal("not scheduled")
		}
		<-entered
		lock, err := os.OpenFile(filepath.Join(m.Store().BotDir(id), ".goals.lock"), os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if err = process.TryLock(lock); err != nil {
			t.Fatal(err)
		}
		close(release)
		synctest.Wait()
		if err = lock.Close(); err != nil {
			t.Fatal(err)
		}
		m.goalWG.Wait()
		g := m.GoalBoards()[id].Goals[0]
		if g.Status != "done" || len(g.Journal) != 1 || g.Journal[0].Source == "" {
			t.Fatal("lost final report or source", g)
		}
	})
}
