package coveui

import (
	"context"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"

	"github.com/egoist/mygo/ui"
)

func newHeadlessApp(dark bool, locale string) (*App, *ui.Tester) {
	app := NewApp()
	app.DisableLiveTerminal()
	if dark {
		app.ThemeMode = 2
	} else {
		app.ThemeMode = 1
	}
	tester := ui.NewTester(app.View, 1320, 840)
	if locale != "" {
		tester.SetLocale(locale)
	}
	return app, tester
}

func frameUntil(t *testing.T, tester *ui.Tester, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		if tester.FrameRequested() {
			tester.Frame()
		} else {
			runtime.Gosched()
		}
	}
}

// waitUntil spins without a mounted tester until a background Engine turn
// settles. It never sleeps; runtime.Gosched lets runner goroutines progress.
func waitUntil(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		runtime.Gosched()
	}
}

func TestRunOnUIAppliesCallbacksDuringFrame(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	posted := make(chan struct{})
	go func() {
		app.runOnUI(func() { app.ThemeMode = 2 })
		close(posted)
	}()
	<-posted

	if app.ThemeMode != 1 {
		t.Fatal("background callback changed app state before the tester frame")
	}
	tester.Frame()
	if app.ThemeMode != 2 || app.sig.themeMode.Peek() != 2 {
		t.Fatal("tester frame did not apply the callback and synchronize its signals")
	}
}

type mockAgentRunner struct {
	mu       sync.Mutex
	requests []agent.RunRequest
	doneCh   chan struct{}
}

func (m *mockAgentRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	turn := len(m.requests)
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventSession, SessionID: "mock-session-77"})
		onEvent(agent.Event{Kind: agent.EventThinking, Text: "Reviewing repository files."})
		onEvent(agent.Event{Kind: agent.EventToolStart, ToolID: "t1", ToolKind: "edit", ToolLabel: "Edit hello.go"})
		if req.WorktreePath != "" {
			_ = os.WriteFile(filepath.Join(req.WorktreePath, "hello.go"), []byte("package demo\n\nconst Updated = true\n"), 0o644)
		}
		onEvent(agent.Event{Kind: agent.EventToolEnd, ToolID: "t1", ToolDetail: "Updated hello.go"})
		if turn == 1 {
			onEvent(agent.Event{Kind: agent.EventText, Text: "Implemented initial task."})
		} else {
			onEvent(agent.Event{Kind: agent.EventText, Text: "Applied follow-up in resumed session."})
		}
		onEvent(agent.Event{Kind: agent.EventDone})
		if m.doneCh != nil {
			select {
			case m.doneCh <- struct{}{}:
			default:
			}
		}
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

type scriptedAgentRunner struct {
	mu     sync.Mutex
	onTurn func(req agent.RunRequest, onEvent func(agent.Event))
	doneCh chan struct{}
}

func (s *scriptedAgentRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.mu.Lock()
		fn := s.onTurn
		s.mu.Unlock()
		if fn != nil {
			fn(req, onEvent)
		}
		onEvent(agent.Event{Kind: agent.EventDone})
		if s.doneCh != nil {
			s.doneCh <- struct{}{}
		}
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestInlineDiffOnlyAttachesToTurnsThatModifyFiles(t *testing.T) {
	repoDir := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Cove Test",
			"GIT_AUTHOR_EMAIL=test@cove.local",
			"GIT_COMMITTER_NAME=Cove Test",
			"GIT_COMMITTER_EMAIL=test@cove.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, string(out))
		}
	}
	runGit(repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "existing.go"), []byte("package demo\n\nconst V = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "notes.md"), []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repoDir, "add", "existing.go", "notes.md")
	runGit(repoDir, "commit", "-m", "init")

	wtDir := filepath.Join(t.TempDir(), "wt-existing")
	runGit(repoDir, "worktree", "add", "-b", "feat/pre-existing", wtDir, "main")

	// Pre-existing modification in the worktree BEFORE the user runs a read-only turn.
	if err := os.WriteFile(filepath.Join(wtDir, "existing.go"), []byte("package demo\n\nconst V = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &scriptedAgentRunner{doneCh: make(chan struct{}, 4)}
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.Runner = runner

	repo, err := app.AddLocalRepo(repoDir)
	if err != nil {
		t.Fatalf("AddLocalRepo failed: %v", err)
	}

	// Simulate an agent thread on the dirty worktree whose th.Files has NOT even been
	// populated yet (matching a newly opened agent session in an existing worktree).
	th := &Thread{
		ID:           app.nextID("th"),
		RepoID:       repo.ID,
		Title:        "feat/pre-existing",
		Branch:       "feat/pre-existing",
		BaseBranch:   "main",
		WorktreePath: wtDir,
		Provider:     ProviderCodex,
		ModelLabel:   "Codex",
		Status:       StatusReady,
	}
	setTestThreads(app, th)
	app.ActiveThreadID = th.ID
	app.Panes[0].Tabs[0].ThreadID = th.ID

	// Turn 1: strictly read-only Q&A (0 files edited).
	runner.onTurn = func(req agent.RunRequest, onEvent func(agent.Event)) {
		onEvent(agent.Event{Kind: agent.EventToolStart, ToolID: "c1", ToolKind: "command", ToolLabel: `Run sed -n '1,10p' notes.md`})
		onEvent(agent.Event{Kind: agent.EventToolEnd, ToolID: "c1", ToolDetail: "# Notes"})
		onEvent(agent.Event{Kind: agent.EventText, Text: "This is a demo project."})
	}
	reply1 := &Message{ID: app.nextID("msg-a"), ThinkingLive: true}
	th.Messages = append(th.Messages, &Message{ID: app.nextID("msg-u"), IsUser: true, Text: "What is this project?"}, reply1)
	app.launchLocalTurnForTest(th, reply1, "What is this project?")

	select {
	case <-runner.doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for read-only turn")
	}

	// Wait for post-turn refreshThreadDiffsAsync to finish updating th.Files.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		app.testMu.Lock()
		n := len(th.Files)
		app.testMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	app.testMu.Lock()
	fileCountAfterReadOnly := len(th.Files)
	inlineAfterReadOnly := reply1.InlineDiff
	app.testMu.Unlock()

	if fileCountAfterReadOnly != 1 {
		t.Fatalf("expected worktree inspector th.Files to still track 1 pre-existing file, got %d", fileCountAfterReadOnly)
	}
	if inlineAfterReadOnly != nil {
		t.Fatalf("read-only turn must NOT attach InlineDiff card for pre-existing worktree changes, got %+v", inlineAfterReadOnly)
	}

	// Turn 2: modifies notes.md -> must attach InlineDiff scoped ONLY to notes.md.
	runner.mu.Lock()
	runner.onTurn = func(req agent.RunRequest, onEvent func(agent.Event)) {
		_ = os.WriteFile(filepath.Join(req.WorktreePath, "notes.md"), []byte("# Notes\n\nAdded by turn 2.\n"), 0o644)
		onEvent(agent.Event{Kind: agent.EventText, Text: "Updated notes.md."})
	}
	runner.mu.Unlock()

	reply2 := &Message{ID: app.nextID("msg-a"), ThinkingLive: true}
	th.Messages = append(th.Messages, &Message{ID: app.nextID("msg-u"), IsUser: true, Text: "Update notes.md"}, reply2)
	app.launchLocalTurnForTest(th, reply2, "Update notes.md")

	select {
	case <-runner.doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for editing turn")
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		app.testMu.Lock()
		ready := len(th.Files) == 2 && reply2.InlineDiff != nil
		app.testMu.Unlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	app.testMu.Lock()
	inlineAfterEdit := reply2.InlineDiff
	totalFiles := len(th.Files)
	app.testMu.Unlock()

	if totalFiles != 2 {
		t.Fatalf("expected 2 total worktree diff files after turn 2, got %d", totalFiles)
	}
	if inlineAfterEdit == nil {
		t.Fatalf("expected editing turn to attach InlineDiff")
	}
	scoped := inlineDiffFiles(th, inlineAfterEdit)
	if len(scoped) != 1 || scoped[0].Path != "notes.md" {
		t.Fatalf("expected turn 2 inline diff card to show ONLY notes.md, got %+v", scoped)
	}
}

func runSyntheticGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v (%s)", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupRepoWithUpstreamCommit(t *testing.T) (workDir, otherDir string) {
	t.Helper()
	tmp := t.TempDir()
	remoteDir := filepath.Join(tmp, "remote.git")
	workDir = filepath.Join(tmp, "work")
	otherDir = filepath.Join(tmp, "other")

	runSyntheticGit(t, tmp, "init", "--bare", "-b", "main", remoteDir)
	runSyntheticGit(t, tmp, "clone", remoteDir, workDir)
	if err := os.WriteFile(filepath.Join(workDir, "base.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSyntheticGit(t, workDir, "add", "base.go")
	runSyntheticGit(t, workDir, "commit", "-m", "init")
	runSyntheticGit(t, workDir, "push", "-u", "origin", "main")

	// Simulate another contributor pushing upstream changes to origin/main.
	runSyntheticGit(t, tmp, "clone", remoteDir, otherDir)
	if err := os.WriteFile(filepath.Join(otherDir, "upstream_a.go"), []byte("package demo\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "upstream_b.go"), []byte("package demo\n\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSyntheticGit(t, otherDir, "add", "upstream_a.go", "upstream_b.go")
	runSyntheticGit(t, otherDir, "commit", "-m", "upstream release")
	runSyntheticGit(t, otherDir, "push", "origin", "main")
	return workDir, otherDir
}

func runHeadlessTurnOnRepo(t *testing.T, repoDir string, action func()) *Message {
	t.Helper()
	app, tester := newHeadlessApp(true, "zh-Hans")
	t.Cleanup(app.Close)
	app.PrefsPath = filepath.Join(t.TempDir(), "prefs.json")
	app.Runner = &actionTurnRunner{run: action}
	diffDone := make(chan struct{}, 4)
	app.onDiffRefreshDone = func() {
		select {
		case diffDone <- struct{}{}:
		default:
		}
	}

	th := app.activeThread()
	th.WorktreePath = repoDir
	th.BaseBranch = "main"
	th.Files = nil
	th.Messages = nil
	promoteTestThread(app, th)
	promoteTestRepoPath(t, app, th.RepoID, repoDir)

	msg := &Message{ID: "msg-turn", ThinkingLive: true}
	th.Messages = append(th.Messages, msg)
	app.launchLocalTurnForTest(th, msg, "run git action")

	frameUntil(t, tester, "post-turn diff refresh", func() bool { return len(diffDone) > 0 })
	return msg
}

type controllableTurn struct {
	prompt    string
	release   chan struct{}
	cancelled chan struct{}
	done      chan struct{}
}

type mockQueueRunner struct {
	mu      sync.Mutex
	turns   []*controllableTurn
	started chan *controllableTurn
}

func (r *mockQueueRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	ct := &controllableTurn{
		prompt:    req.Prompt,
		release:   make(chan struct{}),
		cancelled: make(chan struct{}),
		done:      make(chan struct{}),
	}
	r.mu.Lock()
	r.turns = append(r.turns, ct)
	r.mu.Unlock()

	var cancelOnce sync.Once
	cancelFn := func() {
		cancelOnce.Do(func() { close(ct.cancelled) })
	}

	go func() {
		defer close(ct.done)
		r.started <- ct
		select {
		case <-ct.release:
			onEvent(agent.Event{Kind: agent.EventText, Text: "Finished: " + req.Prompt})
			onEvent(agent.Event{Kind: agent.EventDone})
		case <-ct.cancelled:
			// Simulate a slight teardown delay so stale EventDone arrives after a steered turn starts.
			time.Sleep(15 * time.Millisecond)
			onEvent(agent.Event{Kind: agent.EventDone})
		case <-ctx.Done():
			onEvent(agent.Event{Kind: agent.EventDone})
		}
	}()

	return agent.NewRunHandle(cancelFn, ct.done), nil
}

func waitTurnStart(t *testing.T, tester *ui.Tester, ch <-chan *controllableTurn) *controllableTurn {
	t.Helper()
	frameUntil(t, tester, "mock turn to start", func() bool { return len(ch) > 0 })
	return <-ch
}

func savePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
}
