package coveui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/agent/agenttest"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/harness"
	"cove/internal/i18n"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
)

type wbContractRunner struct {
	mu      sync.Mutex
	gate    chan struct{}
	started chan struct{}
	onStart func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event))
	steer   func(prompt string) bool
}

func newWBContractRunner() *wbContractRunner {
	return &wbContractRunner{
		gate:    make(chan struct{}),
		started: make(chan struct{}, 4),
	}
}

func (r *wbContractRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	runCtx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	gate := r.gate
	cb := r.onStart
	steer := r.steer
	pending := map[string]bool{}
	r.mu.Unlock()
	go func() {
		defer close(done)
		select {
		case r.started <- struct{}{}:
		default:
		}
		wrapEvent := func(ev agent.Event) {
			if ev.Kind == agent.EventApproval && ev.ApprovalID != "" {
				r.mu.Lock()
				pending[ev.ApprovalID] = true
				r.mu.Unlock()
			}
			if onEvent != nil {
				onEvent(ev)
			}
		}
		if cb != nil {
			cb(runCtx, req, wrapEvent)
			return
		}
		wrapEvent(agent.Event{Kind: agent.EventText, Text: "Working on: " + req.Prompt})
		select {
		case <-runCtx.Done():
		case <-gate:
			wrapEvent(agent.Event{Kind: agent.EventDone, Text: "Done: " + req.Prompt})
		}
	}()
	handle := agent.NewInteractiveRunHandle(cancel, done, func(approvalID string, _ agent.ApprovalDecision) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if pending[approvalID] {
			delete(pending, approvalID)
			return true
		}
		return false
	}).WithUserInputResolver(func(string, string) bool { return true })
	if steer != nil {
		handle.WithSteer(func(prompt string, _ []string) bool { return steer(prompt) })
	}
	return handle, nil
}

func (r *wbContractRunner) release() {
	r.mu.Lock()
	ch := r.gate
	r.mu.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
}

type wbContractEnv struct {
	name      string
	backend   remote.WorkspaceBackend
	engine    *core.Engine
	runner    *wbContractRunner
	repoDir   string
	nonGitDir string
	prefsPath string
	tester    *ui.Tester
	closeFn   func()
	hookURL   func(threadID string) string
	// sessionPrefix is the host session-cache generation prefix used by the
	// backend under test (captured from its canonical Engine read seam).
	sessionPrefix string
}

func (e wbContractEnv) waitRequest(t *testing.T, ch <-chan agent.RunRequest) agent.RunRequest {
	t.Helper()
	if e.tester != nil {
		var (
			got agent.RunRequest
			ok  bool
		)
		frameUntil(t, e.tester, "turn request", func() bool {
			select {
			case got = <-ch:
				ok = true
				return true
			default:
				return false
			}
		})
		if !ok {
			t.Fatal("did not receive scripted turn request")
		}
		return got
	}
	select {
	case req := <-ch:
		return req
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for scripted turn request")
		return agent.RunRequest{}
	}
}

func (e wbContractEnv) runBlocking(t *testing.T, label string, fn func() error) error {
	t.Helper()
	if e.tester == nil {
		return fn()
	}
	result := make(chan error, 1)
	go func() { result <- fn() }()
	frameUntil(t, e.tester, label, func() bool { return len(result) > 0 })
	return <-result
}

type wbExtended interface {
	RemoveRepo(ctx context.Context, repoID string) error
	ListWorktrees(ctx context.Context, repoID string) ([]core.WorktreeEntry, error)
	InspectWorktreeRemoval(ctx context.Context, threadID string) (core.WorktreeRemovalInfo, error)
	ListThreadFiles(ctx context.Context, threadID, relDir string) ([]core.FileEntry, error)
	ReadThreadFile(ctx context.Context, threadID, relPath string) (core.FileContent, error)
	WriteThreadFile(ctx context.Context, threadID, relPath, content string) error
	UpsertReviewNote(ctx context.Context, threadID string, note config.SavedReviewNote) ([]config.SavedReviewNote, error)
	DeleteReviewNote(ctx context.Context, threadID, noteID string) ([]config.SavedReviewNote, error)
	ThreadPR(ctx context.Context, threadID string, refresh bool) (core.PRDetails, error)
	HostAgents(ctx context.Context) ([]core.HostAgentStatus, error)
	HostSettings(ctx context.Context) (core.HostSettings, error)
	UpdateHostSettings(ctx context.Context, in core.HostSettingsUpdate) (core.HostSettings, error)
}

type wbBotApproval interface {
	ResolveBotApproval(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool
}

type wbQueueBackend interface {
	UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error)
}

func (e wbContractEnv) updateQueue(t *testing.T, ctx context.Context, threadID, messageID, action string) (bool, error) {
	t.Helper()
	q, ok := e.backend.(wbQueueBackend)
	if !ok {
		t.Fatalf("%s does not implement UpdateQueue", e.name)
	}
	return q.UpdateQueue(ctx, threadID, messageID, action)
}

func initContractGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

func newWBContractEnvs(t *testing.T) []wbContractEnv {
	t.Helper()
	return []wbContractEnv{
		newCoreEngineContractEnv(t),
		newDesktopAdapterContractEnv(t),
	}
}

func newCoreEngineContractEnv(t *testing.T) wbContractEnv {
	t.Helper()
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Locale = "fr"
	prefs.WorktreeRoot = filepath.Join(t.TempDir(), "worktrees")
	prefs.DefaultModels = map[string]string{"codex": "gpt-5-codex"}
	prefs.EnabledAgents = []string{"claude", "codex"}
	if err := config.SaveIndex(prefsPath, prefs); err != nil {
		t.Fatal(err)
	}
	runner := newWBContractRunner()
	transport := newSyntheticHookTransport()
	if err := transport.EnsureHookTransport("0", func(harness.HookEvent) {}); err != nil {
		t.Fatalf("EnsureHookTransport: %v", err)
	}
	var engineRef *core.Engine
	registry := agenttest.OverlayLegacyRunnerRegistry(agenttest.NewRegistry(), agenttest.RunnerOverlayOptions{
		Runner: func() agent.Runner { return runner },
		HookURL: func(threadID string) string {
			return transport.ThreadURL(threadID)
		},
		SessionCacheGeneration: func(threadID string) string {
			if engineRef == nil {
				return ""
			}
			gen := engineRef.SessionCacheGeneration()
			if th, err := engineRef.ThreadByID(threadID); err == nil && th.CacheGeneration != "" {
				gen += th.CacheGeneration
			}
			return gen
		},
	})
	combined := &combinedHarnessRegistry{Registry: registry, transport: transport}
	eng, err := core.NewEngine(core.Options{Harnesses: combined,
		PrefsPath:              prefsPath,
		HostName:               "Contract Engine",
		Version:                "0.0.1-test",
		DeltaCoalesceWindow:    time.Hour,
		SessionCacheGeneration: "contract-base-",
		AgentUpdateCache: func(provider string) (string, bool) {
			if provider == "codex" {
				return "9.9.9", true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatalf("core.NewEngine: %v", err)
	}
	engineRef = eng
	return wbContractEnv{
		name:          "core.Engine",
		backend:       eng,
		engine:        eng,
		runner:        runner,
		repoDir:       initContractGitRepo(t),
		nonGitDir:     t.TempDir(),
		prefsPath:     prefsPath,
		hookURL:       transport.ThreadURL,
		sessionPrefix: eng.SessionCacheGeneration(),
		closeFn: func() {
			runner.release()
			_ = eng.Close()
		},
	}
}

func newDesktopAdapterContractEnv(t *testing.T) wbContractEnv {
	t.Helper()
	app, tt := newHeadlessApp(false, "en")
	app.DisableLiveTerminal()
	app.LocaleOverride = "fr"
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app.PrefsPath = prefsPath
	app.WorktreeRoot = filepath.Join(t.TempDir(), "worktrees")
	app.HookPort = "0"
	app.engineDeltaCoalesceWindow = time.Hour
	app.EnabledAgents = map[Provider]bool{ProviderClaude: true, ProviderCodex: true}
	app.DefaultModels = map[Provider]string{ProviderCodex: "gpt-5-codex"}
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Installed: true},
		agent.ProviderCodex:  {Installed: true},
	}
	app.AgentUpdates = map[Provider]*AgentUpdateEntry{
		ProviderCodex: {LatestVersion: "9.9.9", Phase: AgentUpdateAvailable},
	}
	runner := newWBContractRunner()
	app.Runner = runner
	eng := app.ensureEngineWithHooks(true)
	if err := eng.UpdatePresentation(app.workspacePresentation()); err != nil {
		t.Fatalf("UpdatePresentation: %v", err)
	}
	return wbContractEnv{
		name:          "desktopAppEngine",
		backend:       eng,
		engine:        eng,
		runner:        runner,
		repoDir:       initContractGitRepo(t),
		nonGitDir:     t.TempDir(),
		prefsPath:     prefsPath,
		hookURL:       app.hookThreadURL,
		sessionPrefix: eng.SessionCacheGeneration(),
		tester:        tt,
		closeFn: func() {
			runner.release()
			app.Close()
		},
	}
}

func (e wbContractEnv) waitForEvent(t *testing.T, ch <-chan core.Event, want string) core.Event {
	t.Helper()
	if e.tester != nil {
		var got core.Event
		var ok bool
		frameUntil(t, e.tester, "event "+want, func() bool {
			for {
				select {
				case ev := <-ch:
					if ev.Kind == want {
						got = ev
						ok = true
						return true
					}
				default:
					return false
				}
			}
		})
		if !ok {
			t.Fatalf("did not receive event %q", want)
		}
		return got
	}
	return waitForContractEvent(t, ch, want)
}

func (e wbContractEnv) waitForCondition(t *testing.T, description string, ready func() bool) {
	t.Helper()
	if e.tester != nil {
		frameUntil(t, e.tester, description, ready)
		return
	}
	waitUntil(t, description, ready)
}

func (e wbContractEnv) collectUntilFinished(t *testing.T, ch <-chan core.Event) []core.Event {
	t.Helper()
	var collected []core.Event
	collect := func() bool {
		for {
			select {
			case ev := <-ch:
				collected = append(collected, ev)
				if ev.Kind == "thread.finished" {
					return true
				}
			default:
				return false
			}
		}
	}
	if e.tester != nil {
		frameUntil(t, e.tester, "coalesced contract event stream", collect)
		return collected
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case ev := <-ch:
			collected = append(collected, ev)
			if ev.Kind == "thread.finished" {
				return collected
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for coalesced contract event stream")
			return collected
		}
	}
}

func waitForContractEvent(t *testing.T, ch <-chan core.Event, want string) core.Event {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case ev := <-ch:
			if ev.Kind == want {
				return ev
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for event %q", want)
		}
	}
}

func TestWorkspaceBackendContract(t *testing.T) {
	t.Run("TurnRequestDecorationReachesRunner", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				repo, err := env.backend.RegisterRepo(ctx, env.repoDir)
				if err != nil {
					t.Fatalf("RegisterRepo: %v", err)
				}
				modelID := "claude-opus-4"
				tier := "priority"
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					RepoName:       repo.Name,
					Provider:       "claude",
					ModelID:        &modelID,
					ModelLabel:     "Claude Opus 4",
					Effort:         "max",
					ServiceTier:    &tier,
					WorkspaceMode:  "main",
					PermissionMode: "plan_only",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				imported := t.TempDir()
				goal := &config.SavedGoal{ID: "goal-1", Objective: "Finish the task", Status: "active"}
				ctxWindow := "200k"
				sessionID := "session-abc"
				forkPending := true
				cacheGen := "thread-gen-"
				if _, err := env.engine.SetThreadSession(ctx, th.ID, sessionID, forkPending); err != nil {
					t.Fatalf("SetThreadSession metadata: %v", err)
				}
				if _, err := env.engine.SetThreadGoal(ctx, th.ID, goal); err != nil {
					t.Fatalf("SetThreadGoal metadata: %v", err)
				}
				if _, err := env.engine.SetThreadContextWindow(ctx, th.ID, ctxWindow); err != nil {
					t.Fatalf("SetThreadContextWindow metadata: %v", err)
				}
				if _, err := env.engine.SetThreadImportedDir(ctx, th.ID, imported); err != nil {
					t.Fatalf("SetThreadImportedDir metadata: %v", err)
				}
				env.engine.SetThreadCacheGeneration(th.ID, cacheGen)

				reqCh := make(chan agent.RunRequest, 4)
				env.runner.mu.Lock()
				env.runner.onStart = func(_ context.Context, req agent.RunRequest, _ func(agent.Event)) {
					reqCh <- req
				}
				env.runner.mu.Unlock()

				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				handoff := &core.Handoff{
					Context:  "[Cove · Claude] Handoff context\n",
					Snapshot: "supplemental snapshot",
				}
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{
					Text:    "/review careful",
					Handoff: handoff,
				}); err != nil {
					t.Fatalf("SendMessage turn 1: %v", err)
				}
				req1 := env.waitRequest(t, reqCh)
				env.waitForEvent(t, events, "thread.finished")

				hookURL := ""
				if env.hookURL != nil {
					hookURL = env.hookURL(th.ID)
				}
				if hookURL == "" {
					t.Fatalf("%s: expected a loopback hook URL to decorate the request", env.name)
				}
				reviewPrompt := "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files.\n\ncareful"
				want1 := agent.RunRequest{
					MonitorTasks:           true,
					Provider:               agent.ProviderClaude,
					WorktreePath:           imported,
					Prompt:                 handoff.Context + reviewPrompt,
					SessionID:              "session-abc",
					ForkSession:            true,
					RequireResume:          true,
					Model:                  modelID,
					ServiceTier:            tier,
					Effort:                 "max",
					Mode:                   agent.NormalizePermissionMode(agent.ProviderClaude, agent.ParsePermissionMode("plan_only")),
					HookURL:                hookURL,
					ThreadID:               th.ID,
					HandoffSnapshot:        "## Note\n[Cove · Claude] Handoff context",
					SessionCacheGeneration: env.sessionPrefix + "thread-gen-",
					ContextWindow:          "200k",
				}
				if !reflect.DeepEqual(req1, want1) {
					t.Fatalf("turn 1 RunRequest mismatch:\n got: %#v\nwant: %#v", req1, want1)
				}
				afterFork, err := env.backend.ThreadByID(th.ID)
				if err != nil {
					t.Fatalf("ThreadByID: %v", err)
				}
				if afterFork.ForkPending {
					t.Fatal("expected ForkPending to clear after forked turn started")
				}

				if _, err := env.engine.SetThreadImportedDir(ctx, th.ID, ""); err != nil {
					t.Fatalf("SetThreadImportedDir clear: %v", err)
				}
				if _, err := env.engine.SetThreadSession(ctx, th.ID, afterFork.SessionID, false); err != nil {
					t.Fatalf("SetThreadSession turn 2 metadata: %v", err)
				}
				pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
				noteBytes := []byte("hello attachment\n")
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{
					Text:        "Inspect attachments",
					QuotedFiles: []string{"sample.txt"},
					Attachments: []core.AttachmentUpload{
						{Name: "pixel.png", Data: pngBytes},
						{Name: "note.txt", Data: noteBytes},
					},
					PermissionMode: "auto_edit",
				}); err != nil {
					t.Fatalf("SendMessage turn 2: %v", err)
				}
				req2 := env.waitRequest(t, reqCh)
				env.waitForEvent(t, events, "thread.finished")
				if len(req2.Images) != 1 || len(req2.Files) != 1 {
					t.Fatalf("turn 2 Images=%v Files=%v, want one image and one file", req2.Images, req2.Files)
				}
				if data, err := os.ReadFile(req2.Images[0]); err != nil || !reflect.DeepEqual(data, pngBytes) {
					t.Fatalf("image attachment content mismatch: %q err=%v", data, err)
				}
				if data, err := os.ReadFile(req2.Files[0]); err != nil || !reflect.DeepEqual(data, noteBytes) {
					t.Fatalf("file attachment content mismatch: %q err=%v", data, err)
				}
				want2 := agent.RunRequest{
					MonitorTasks:           true,
					Provider:               agent.ProviderClaude,
					WorktreePath:           th.WorktreePath,
					Prompt:                 "Referenced files: sample.txt\n\nInspect attachments\n\n[Attached image: " + req2.Images[0] + "]\n[Attached file: " + req2.Files[0] + "]",
					Images:                 []string{req2.Images[0]},
					Files:                  []string{req2.Files[0]},
					SessionID:              "session-abc",
					Model:                  modelID,
					ServiceTier:            tier,
					Effort:                 "max",
					Mode:                   agent.NormalizePermissionMode(agent.ProviderClaude, agent.ParsePermissionMode("auto_edit")),
					HookURL:                hookURL,
					ThreadID:               th.ID,
					SessionCacheGeneration: env.sessionPrefix + "thread-gen-",
					ContextWindow:          "200k",
				}
				if !reflect.DeepEqual(req2, want2) {
					t.Fatalf("turn 2 RunRequest mismatch:\n got: %#v\nwant: %#v", req2, want2)
				}
			})
		}
	})

	t.Run("AgentDefaultModelUsesConfiguredID", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				snap := env.backend.Snapshot()
				var found *core.AgentInfo
				for i := range snap.Agents {
					if snap.Agents[i].ID == "codex" {
						found = &snap.Agents[i]
						break
					}
				}
				if found == nil {
					t.Fatalf("codex agent missing from snapshot: %+v", snap.Agents)
				}
				if found.DefaultModel != "gpt-5-codex" {
					t.Fatalf("codex DefaultModel = %q, want %q", found.DefaultModel, "gpt-5-codex")
				}
			})
		}
	})

	t.Run("CreateThreadNilModelIDLeavesModelIDEmpty", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				repo, err := env.backend.RegisterRepo(ctx, env.repoDir)
				if err != nil {
					t.Fatalf("RegisterRepo: %v", err)
				}
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					RepoName:      repo.Name,
					Provider:      "codex",
					Model:         "GPT-5 Display Label",
					WorkspaceMode: "main",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				if th.ModelID != "" {
					t.Fatalf("ModelID = %q, want empty string when input ModelID is nil", th.ModelID)
				}
			})
		}
	})

	t.Run("CreateThreadNonGitFolderFallsBackToMain", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				th, err := env.backend.CreateThread(t.Context(), core.CreateThreadInput{
					RepoPath:      env.nonGitDir,
					Provider:      "codex",
					WorkspaceMode: "worktree",
				})
				if err != nil {
					t.Fatalf("CreateThread on non-git dir failed: %v", err)
				}
				if th.Workspace != "main" {
					t.Fatalf("Workspace = %q, want %q", th.Workspace, "main")
				}
			})
		}
	})

	t.Run("UpdateThreadUnreadEmitsThreadUpdated", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					Provider:      "codex",
					WorkspaceMode: "quick",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, ch, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				unread := true
				updated, err := env.backend.UpdateThread(ctx, th.ID, core.UpdateThreadInput{Unread: &unread})
				if err != nil {
					t.Fatalf("UpdateThread: %v", err)
				}
				if !updated.Unread {
					t.Fatalf("expected Unread=true")
				}
				waitForContractEvent(t, ch, "thread.updated")
			})
		}
	})

	t.Run("CancelThreadEmitsThreadFinished", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					Provider:      "codex",
					WorkspaceMode: "quick",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, ch, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "Run long task"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				select {
				case <-env.runner.started:
				case <-time.After(3 * time.Second):
					t.Fatal("runner never started")
				}
				if err := env.backend.CancelThread(th.ID); err != nil {
					t.Fatalf("CancelThread: %v", err)
				}
				waitForContractEvent(t, ch, "thread.finished")
			})
		}
	})

	t.Run("RefreshThreadDiffsReturnsErrorAndEmitsDiffUpdated", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				repo, err := env.backend.RegisterRepo(ctx, env.repoDir)
				if err != nil {
					t.Fatalf("RegisterRepo: %v", err)
				}
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					RepoName:      repo.Name,
					Provider:      "codex",
					WorkspaceMode: "main",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, ch, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if err := os.WriteFile(filepath.Join(env.repoDir, "README.md"), []byte("hello\nworld\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				diffs, err := env.backend.RefreshThreadDiffs(ctx, th.ID)
				if err != nil {
					t.Fatalf("RefreshThreadDiffs: %v", err)
				}
				if len(diffs) != 1 || diffs[0].Path != "README.md" {
					t.Fatalf("diffs = %+v, want README.md", diffs)
				}
				waitForContractEvent(t, ch, "diff.updated")

				// Remove the worktree directory so git diff fails cleanly; backend must return error, not swallow to [], nil.
				if err := os.RemoveAll(env.repoDir); err != nil {
					t.Fatal(err)
				}
				if _, err := env.backend.RefreshThreadDiffs(ctx, th.ID); err == nil {
					t.Fatal("expected RefreshThreadDiffs error after removing worktree dir, got nil")
				}
			})
		}
	})

	t.Run("FilesAndReviewNotesRoundTrip", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ext, ok := env.backend.(wbExtended)
				if !ok {
					t.Fatalf("%s does not implement extended workspace methods", env.name)
				}
				ctx := t.Context()
				repo, err := env.backend.RegisterRepo(ctx, env.repoDir)
				if err != nil {
					t.Fatalf("RegisterRepo: %v", err)
				}
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					RepoName:      repo.Name,
					Provider:      "codex",
					WorkspaceMode: "main",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				entries, err := ext.ListThreadFiles(ctx, th.ID, "")
				if err != nil || len(entries) == 0 {
					t.Fatalf("ListThreadFiles: entries=%+v err=%v", entries, err)
				}
				_, _, ch, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if err := ext.WriteThreadFile(ctx, th.ID, "note.txt", "sample"); err != nil {
					t.Fatalf("WriteThreadFile: %v", err)
				}
				waitForContractEvent(t, ch, "diff.updated")
				fc, err := ext.ReadThreadFile(ctx, th.ID, "note.txt")
				if err != nil || fc.Content != "sample" {
					t.Fatalf("ReadThreadFile: content=%q err=%v", fc.Content, err)
				}
				notes, err := ext.UpsertReviewNote(ctx, th.ID, config.SavedReviewNote{
					Anchor: config.SavedReviewAnchor{Path: "note.txt", Start: 1, End: 1},
					Text:   "Check this line",
				})
				if err != nil || len(notes) != 1 || notes[0].ID == "" {
					t.Fatalf("UpsertReviewNote: notes=%+v err=%v", notes, err)
				}
				notes, err = ext.DeleteReviewNote(ctx, th.ID, notes[0].ID)
				if err != nil || len(notes) != 0 {
					t.Fatalf("DeleteReviewNote: notes=%+v err=%v", notes, err)
				}
			})
		}
	})

	t.Run("DeleteThreadRemovesSiblingWorktreeThreads", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				repo, err := env.backend.RegisterRepo(ctx, env.repoDir)
				if err != nil {
					t.Fatalf("RegisterRepo: %v", err)
				}
				first, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					RepoName:      repo.Name,
					Provider:      "codex",
					WorkspaceMode: "worktree",
				})
				if err != nil {
					t.Fatalf("CreateThread first: %v", err)
				}
				second, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					RepoName:      repo.Name,
					Provider:      "codex",
					WorkspaceMode: "existing",
					WorktreePath:  first.WorktreePath,
				})
				if err != nil {
					t.Fatalf("CreateThread second: %v", err)
				}
				if err := env.runBlocking(t, "DeleteThread", func() error {
					return env.backend.DeleteThread(ctx, first.ID, true, true)
				}); err != nil {
					t.Fatalf("DeleteThread: %v", err)
				}
				if _, err := env.backend.ThreadByID(second.ID); err == nil {
					t.Fatalf("expected sibling thread %s to be deleted with shared worktree", second.ID)
				}
			})
		}
	})

	t.Run("BotApprovalBackendImplemented", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				bb, ok := env.backend.(wbBotApproval)
				if !ok {
					t.Fatalf("%s does not implement ResolveBotApproval", env.name)
				}
				if bb.ResolveBotApproval(t.Context(), "bot-missing", "item-missing", "", true) {
					t.Fatal("expected false for unknown bot approval")
				}
			})
		}
	})

	t.Run("SnapshotApprovalsPendingOnlyAndRejectAlreadyResolved", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				approvalID := "ap-contract-1"
				env.runner.onStart = func(runCtx context.Context, req agent.RunRequest, onEvent func(agent.Event)) {
					onEvent(agent.Event{
						Kind:             agent.EventApproval,
						ApprovalID:       approvalID,
						ApprovalHeadline: "Run check",
						ToolLabel:        "Bash",
						ToolCommand:      "echo ok",
					})
					<-runCtx.Done()
				}
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					Provider:      "codex",
					WorkspaceMode: "quick",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, ch, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "Do check"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				env.waitForEvent(t, ch, "approval.requested")
				if got := len(env.backend.Snapshot().Approvals); got != 1 {
					t.Fatalf("pending approvals = %d, want 1", got)
				}
				if _, err := env.backend.ResolveApproval(approvalID, "allowed"); err != nil {
					t.Fatalf("ResolveApproval: %v", err)
				}
				if got := len(env.backend.Snapshot().Approvals); got != 0 {
					t.Fatalf("approvals after resolution = %d, want 0", got)
				}
				if _, err := env.backend.ResolveApproval(approvalID, "denied"); err == nil {
					t.Fatal("expected error when resolving an already-resolved approval")
				}
			})
		}
	})

	t.Run("RemoveRepoMatchesIDOrName", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ext := env.backend.(wbExtended)
				ctx := t.Context()
				repo, err := env.backend.RegisterRepo(ctx, env.repoDir)
				if err != nil {
					t.Fatalf("RegisterRepo: %v", err)
				}
				if err := ext.RemoveRepo(ctx, repo.ID); err != nil {
					t.Fatalf("RemoveRepo: %v", err)
				}
				for _, r := range env.backend.Snapshot().Repos {
					if r.ID == repo.ID || strings.EqualFold(r.Name, repo.Name) {
						t.Fatalf("repo %s still present after RemoveRepo", repo.ID)
					}
				}
			})
		}
	})

	t.Run("ListWorktreesAndInspectRemoval", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ext := env.backend.(wbExtended)
				ctx := t.Context()
				repo, err := env.backend.RegisterRepo(ctx, env.repoDir)
				if err != nil {
					t.Fatalf("RegisterRepo: %v", err)
				}
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					RepoName:      repo.Name,
					Provider:      "codex",
					WorkspaceMode: "worktree",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				wts, err := ext.ListWorktrees(ctx, repo.ID)
				if err != nil || len(wts) == 0 {
					t.Fatalf("ListWorktrees: wts=%+v err=%v", wts, err)
				}
				info, err := ext.InspectWorktreeRemoval(ctx, th.ID)
				if err != nil {
					t.Fatalf("InspectWorktreeRemoval: %v", err)
				}
				if info.WorktreePath == "" || info.Dirty {
					t.Fatalf("InspectWorktreeRemoval = %+v, want clean worktree path", info)
				}
			})
		}
	})

	t.Run("QueueDrainPromoteRemoveAndSend", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				releases := map[string]chan struct{}{
					"first":  make(chan struct{}),
					"third":  make(chan struct{}),
					"fourth": make(chan struct{}),
				}
				turns := make(chan string, 8)
				env.runner.mu.Lock()
				env.runner.onStart = func(runCtx context.Context, req agent.RunRequest, emit func(agent.Event)) {
					turns <- req.Prompt
					ch := releases[req.Prompt]
					if ch == nil {
						emit(agent.Event{Kind: agent.EventDone})
						return
					}
					select {
					case <-ch:
						emit(agent.Event{Kind: agent.EventText, Text: "done " + req.Prompt})
						emit(agent.Event{Kind: agent.EventDone})
					case <-runCtx.Done():
					}
				}
				env.runner.mu.Unlock()
				nextTurn := func(want string) {
					t.Helper()
					select {
					case got := <-turns:
						if got != want {
							t.Fatalf("next turn prompt = %q, want %q", got, want)
						}
					case <-time.After(3 * time.Second):
						t.Fatalf("timed out waiting for turn %q", want)
					}
				}
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "first"}); err != nil {
					t.Fatalf("SendMessage first: %v", err)
				}
				nextTurn("first")
				second, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "second"})
				if err != nil {
					t.Fatalf("SendMessage second: %v", err)
				}
				third, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "third"})
				if err != nil {
					t.Fatalf("SendMessage third: %v", err)
				}
				env.waitForEvent(t, events, "thread.queue")
				snap, err := env.backend.ThreadByID(th.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(snap.QueuedMessages) != 2 || snap.QueuedMessages[0].ID != second.ID || snap.QueuedMessages[1].ID != third.ID {
					t.Fatalf("queued messages = %+v", snap.QueuedMessages)
				}
				if ok, err := env.updateQueue(t, ctx, th.ID, third.ID, "promote"); err != nil || !ok {
					t.Fatalf("promote = (%v, %v)", ok, err)
				}
				if ok, err := env.updateQueue(t, ctx, th.ID, second.ID, "remove"); err != nil || !ok {
					t.Fatalf("remove = (%v, %v)", ok, err)
				}
				snap, _ = env.backend.ThreadByID(th.ID)
				if len(snap.QueuedMessages) != 1 || snap.QueuedMessages[0].ID != third.ID {
					t.Fatalf("queue after promote/remove = %+v", snap.QueuedMessages)
				}
				close(releases["first"])
				nextTurn("third")
				fourth, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "fourth"})
				if err != nil {
					t.Fatalf("SendMessage fourth: %v", err)
				}
				if ok, err := env.updateQueue(t, ctx, th.ID, fourth.ID, "send"); err != nil || !ok {
					t.Fatalf("send fourth = (%v, %v)", ok, err)
				}
				nextTurn("fourth")
				snap, _ = env.backend.ThreadByID(th.ID)
				if len(snap.QueuedMessages) != 0 || snap.Status != "running" {
					t.Fatalf("after queued send: status=%q queue=%+v", snap.Status, snap.QueuedMessages)
				}
				close(releases["fourth"])
				env.waitForEvent(t, events, "thread.finished")
				snap, _ = env.backend.ThreadByID(th.ID)
				if snap.Status != "ready" || len(snap.Messages) < 6 || snap.Messages[len(snap.Messages)-1].Text != "done fourth" {
					t.Fatalf("final thread = %+v", snap)
				}
			})
		}
	})

	t.Run("QueueSteerOnlyUsesNativeSteerWithoutCancelFallback", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				var (
					steerMu   sync.Mutex
					steerOK   = true
					steerText string
				)
				env.runner.mu.Lock()
				env.runner.steer = func(prompt string) bool {
					steerMu.Lock()
					defer steerMu.Unlock()
					if !steerOK {
						return false
					}
					steerText = prompt
					return true
				}
				env.runner.mu.Unlock()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "first"}); err != nil {
					t.Fatalf("SendMessage first: %v", err)
				}
				env.waitForEvent(t, events, "thread.status")
				queued, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "steered"})
				if err != nil {
					t.Fatalf("SendMessage steered: %v", err)
				}
				deadline := time.Now().Add(3 * time.Second)
				for {
					ok, err := env.updateQueue(t, ctx, th.ID, queued.ID, "steer")
					if err != nil {
						t.Fatalf("steer queued = %v", err)
					}
					if ok {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("active run handle never became steerable")
					}
					runtime.Gosched()
				}
				steerMu.Lock()
				gotSteer := steerText
				steerMu.Unlock()
				if gotSteer != "steered" {
					t.Fatalf("steer prompt = %q", gotSteer)
				}
				snap, _ := env.backend.ThreadByID(th.ID)
				if len(snap.QueuedMessages) != 0 || snap.Status != "running" || len(snap.Messages) != 4 ||
					snap.Messages[2].Text != "steered" {
					t.Fatalf("after native steer: status=%q queue=%+v messages=%+v", snap.Status, snap.QueuedMessages, snap.Messages)
				}

				steerMu.Lock()
				steerOK = false
				steerMu.Unlock()
				failed, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "keep queued"})
				if err != nil {
					t.Fatalf("SendMessage keep queued: %v", err)
				}
				if ok, err := env.updateQueue(t, ctx, th.ID, failed.ID, "steer"); err != nil || ok {
					t.Fatalf("failed native steer = (%v, %v), want (false, nil)", ok, err)
				}
				snap, _ = env.backend.ThreadByID(th.ID)
				if len(snap.QueuedMessages) != 1 || snap.QueuedMessages[0].ID != failed.ID || snap.Status != "running" ||
					len(snap.Messages) != 4 {
					t.Fatalf("failed steer changed state: status=%q queue=%+v messages=%d", snap.Status, snap.QueuedMessages, len(snap.Messages))
				}
				if ok, err := env.updateQueue(t, ctx, th.ID, failed.ID, "remove"); err != nil || !ok {
					t.Fatalf("remove queued = (%v, %v)", ok, err)
				}
				env.runner.release()
				env.waitForEvent(t, events, "thread.finished")
				snap, _ = env.backend.ThreadByID(th.ID)
				if snap.Status != "ready" {
					t.Fatalf("thread did not finish after steer: %+v", snap)
				}
			})
		}
	})

	t.Run("TextQuestionAnswersWithLocalizedOther", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				reqCh := make(chan agent.RunRequest, 2)
				env.runner.mu.Lock()
				env.runner.onStart = func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) {
					if req.Prompt == "ask" {
						emit(agent.Event{Kind: agent.EventText, Text: "Which color?\n- [1] Red\n- [2] Blue"})
						emit(agent.Event{Kind: agent.EventDone})
						return
					}
					reqCh <- req
					emit(agent.Event{Kind: agent.EventDone})
				}
				env.runner.mu.Unlock()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "claude", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "ask"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				env.waitForEvent(t, events, "thread.finished")
				snap, err := env.backend.ThreadByID(th.ID)
				if err != nil {
					t.Fatal(err)
				}
				msg := snap.Messages[len(snap.Messages)-1]
				if len(msg.Questions) != 1 {
					t.Fatalf("text question missing: %+v", msg)
				}
				qid := msg.Questions[0].ID
				if err := env.backend.AnswerQuestion(ctx, th.ID, qid, core.AnswerQuestionInput{
					Answers: []agent.QuestionAnswer{{Other: "custom"}},
				}); err != nil {
					t.Fatalf("AnswerQuestion: %v", err)
				}
				var req agent.RunRequest
				select {
				case req = <-reqCh:
				case <-time.After(3 * time.Second):
					t.Fatal("timed out waiting for question reply turn")
				}
				wantPrompt := i18n.T("fr", "chat.questionOther") + ": custom"
				if req.Prompt != wantPrompt {
					t.Fatalf("question reply prompt = %q, want %q", req.Prompt, wantPrompt)
				}
				env.waitForEvent(t, events, "thread.finished")
				if err := env.backend.AnswerQuestion(ctx, th.ID, qid, core.AnswerQuestionInput{
					Answers: []agent.QuestionAnswer{{Other: "again"}},
				}); !errors.Is(err, core.ErrQuestionClosed) {
					t.Fatalf("duplicate question answer returned %v", err)
				}
			})
		}
	})

	t.Run("AsyncQuestionQueuesAndRejectsDuplicate", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				release := make(chan struct{})
				env.runner.mu.Lock()
				env.runner.onStart = func(runCtx context.Context, req agent.RunRequest, emit func(agent.Event)) {
					if req.Prompt != "ask" {
						emit(agent.Event{Kind: agent.EventDone})
						return
					}
					emit(agent.Event{
						Kind:            agent.EventQuestions,
						AsyncQuestionID: "mock-async",
						Questions:       []agent.QuestionItem{{Prompt: "Which color?", Options: []agent.QuestionOption{{Number: 1, Label: "Blue"}}}},
					})
					select {
					case <-release:
						emit(agent.Event{Kind: agent.EventDone})
					case <-runCtx.Done():
					}
				}
				env.runner.mu.Unlock()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "ask"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				env.waitForEvent(t, events, "question.updated")
				snap, err := env.backend.ThreadByID(th.ID)
				if err != nil {
					t.Fatal(err)
				}
				msg := snap.Messages[len(snap.Messages)-1]
				if len(msg.Questions) != 1 || !msg.Questions[0].Async {
					t.Fatalf("async question missing: %+v", msg.Questions)
				}
				qid := msg.Questions[0].ID
				in := core.AnswerQuestionInput{Answers: []agent.QuestionAnswer{{Selected: []int{0}}}}
				if err := env.backend.AnswerQuestion(ctx, th.ID, qid, in); err != nil {
					t.Fatalf("AnswerQuestion: %v", err)
				}
				env.waitForEvent(t, events, "thread.queue")
				snap, _ = env.backend.ThreadByID(th.ID)
				if len(snap.QueuedMessages) != 1 || snap.QueuedMessages[0].Text != "> Which color?\n\nBlue" {
					t.Fatalf("queued async reply = %+v", snap.QueuedMessages)
				}
				if err := env.backend.AnswerQuestion(ctx, th.ID, qid, in); !errors.Is(err, core.ErrQuestionClosed) {
					t.Fatalf("duplicate async answer returned %v", err)
				}
				close(release)
				env.waitForEvent(t, events, "thread.finished")
				snap, _ = env.backend.ThreadByID(th.ID)
				if len(snap.QueuedMessages) != 0 || snap.Status != "ready" {
					t.Fatalf("async reply did not drain: status=%q queue=%+v", snap.Status, snap.QueuedMessages)
				}
			})
		}
	})

	t.Run("AsyncQuestionScanAcrossMessagesWhileActive", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				release := make(chan struct{})
				env.runner.mu.Lock()
				env.runner.steer = func(string) bool { return true }
				env.runner.onStart = func(runCtx context.Context, req agent.RunRequest, emit func(agent.Event)) {
					if req.Prompt != "ask" {
						emit(agent.Event{Kind: agent.EventDone})
						return
					}
					emit(agent.Event{
						Kind:            agent.EventQuestions,
						AsyncQuestionID: "mock-async-2",
						Questions:       []agent.QuestionItem{{Prompt: "Which color?", Options: []agent.QuestionOption{{Number: 1, Label: "Blue"}}}},
					})
					select {
					case <-release:
						emit(agent.Event{Kind: agent.EventDone})
					case <-runCtx.Done():
					}
				}
				env.runner.mu.Unlock()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "ask"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				env.waitForEvent(t, events, "question.updated")
				snap, err := env.backend.ThreadByID(th.ID)
				if err != nil {
					t.Fatal(err)
				}
				qid := snap.Messages[len(snap.Messages)-1].Questions[0].ID
				queued, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "steer"})
				if err != nil {
					t.Fatalf("SendMessage queued: %v", err)
				}
				deadline := time.Now().Add(3 * time.Second)
				for {
					ok, err := env.updateQueue(t, ctx, th.ID, queued.ID, "steer")
					if err != nil {
						t.Fatalf("steer queue: %v", err)
					}
					if ok {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("active run never became steerable")
					}
					runtime.Gosched()
				}
				snap, _ = env.backend.ThreadByID(th.ID)
				if len(snap.Messages) != 4 || len(snap.Messages[1].Questions) != 1 {
					t.Fatalf("expected earlier async question preserved after steer: %+v", snap.Messages)
				}
				if err := env.backend.AnswerQuestion(ctx, th.ID, qid, core.AnswerQuestionInput{
					Answers: []agent.QuestionAnswer{{Selected: []int{0}}},
				}); err != nil {
					t.Fatalf("AnswerQuestion earlier message: %v", err)
				}
				env.waitForEvent(t, events, "thread.queue")
				snap, _ = env.backend.ThreadByID(th.ID)
				if len(snap.QueuedMessages) != 1 || snap.QueuedMessages[0].Text != "> Which color?\n\nBlue" {
					t.Fatalf("queued async reply from earlier message = %+v", snap.QueuedMessages)
				}
				close(release)
				env.waitForEvent(t, events, "thread.finished")
			})
		}
	})

	t.Run("HostSettingsRoundTripAndEmitsUpdated", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ext := env.backend.(wbExtended)
				ctx := t.Context()
				_, _, ch, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				newRoot := filepath.Join(t.TempDir(), "custom-wt")
				setup := true
				got, err := ext.UpdateHostSettings(ctx, core.HostSettingsUpdate{
					WorktreeRoot:   &newRoot,
					RunSetupScript: &setup,
					EnabledAgents:  []string{"codex"},
					DefaultModels:  map[string]string{"codex": "gpt-5.2-codex"},
				})
				if err != nil {
					t.Fatalf("UpdateHostSettings: %v", err)
				}
				if got.WorktreeRoot != newRoot || !got.RunSetupScript || got.DefaultModels["codex"] != "gpt-5.2-codex" {
					t.Fatalf("UpdateHostSettings = %+v", got)
				}
				env.waitForEvent(t, ch, "settings.updated")
				readBack, err := ext.HostSettings(ctx)
				if err != nil || readBack.WorktreeRoot != newRoot || len(readBack.EnabledAgents) != 1 || readBack.EnabledAgents[0] != "codex" {
					t.Fatalf("HostSettings = %+v err=%v", readBack, err)
				}
			})
		}
	})

	t.Run("SingleWriterPersistenceAndPresentation", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				if env.prefsPath == "" {
					t.Fatal("contract env missing prefsPath")
				}
				off := false
				pres := config.Presentation{
					Onboarded:                   true,
					Locale:                      "fr",
					HistoryChecked:              map[string]bool{"claude": true},
					EnabledAgents:               []string{"claude", "codex"},
					QuotaAgents:                 []string{"claude"},
					LastProvider:                "codex",
					DefaultModels:               map[string]string{"codex": "gpt-5-codex"},
					DefaultEfforts:              map[string]string{"codex": "high"},
					DefaultModes:                map[string]string{"codex": "auto_edit"},
					LastBaseBranches:            map[string]string{"repo-1": "develop"},
					ChatLayout:                  &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: "th-layout"}}, Focused: true},
					Sidebar:                     config.SavedSidebar{Hidden: true, PinnedCollapsed: true, ProjectsCollapsed: true, ChatsCollapsed: true, CollapsedRepos: map[string]bool{"repo-1": true}, WorktreeNames: map[string]string{"wt-1": "Label"}, CollapsedWorktrees: map[string]bool{"wt-1": true}},
					WorkspaceName:               "Single Writer",
					ExternalEditor:              2,
					ThemeMode:                   2,
					CompactDensity:              true,
					DiffLayout:                  1,
					FontSize:                    16,
					UIFont:                      "Georgia",
					MonoFont:                    "JetBrains Mono",
					WorktreeRoot:                filepath.Join(t.TempDir(), "wt-root"),
					BaseBranch:                  "main",
					RunSetupScript:              false,
					TmuxPersist:                 true,
					NotifyApproval:              false,
					NotifyComplete:              false,
					HookPort:                    "55000",
					HideHookOutput:              true,
					DisableAutoUpdate:           true,
					SkippedVersion:              "v9.9.9",
					BackgroundRuns:              &off,
					PreventSleep:                true,
					MobileSyncEnabled:           &off,
					MobileSyncNetwork:           "lan",
					CustomSyncURL:               "https://example.invalid",
					RelayEnabled:                true,
					RelayURL:                    "https://relay.invalid",
					RelayHostID:                 "relay-host",
					ExternalSyncOnStartup:       true,
					ExternalSyncSkipOrcaFolders: true,
					ExternalSyncIncludeArchived: true,
					ExternalSyncOrcaPath:        "/tmp/orca",
					ExternalSyncT3CodePath:      "/tmp/t3",
					BotsResidentEnabled:         &off,
					BotsMobilePushNeedsYou:      &off,
					BotsDefaultPermission:       "Bypass",
					BotsAutoScanOrca:            true,
				}
				hostBefore, err := env.engine.HostSettings(t.Context())
				if err != nil {
					t.Fatalf("HostSettings before presentation: %v", err)
				}
				if err := env.engine.UpdatePresentation(pres); err != nil {
					t.Fatalf("UpdatePresentation: %v", err)
				}
				loaded, err := config.Load(env.prefsPath)
				if err != nil {
					t.Fatalf("Load: %v", err)
				}
				hostAfter, err := env.engine.HostSettings(t.Context())
				if err != nil || !reflect.DeepEqual(hostBefore, hostAfter) {
					t.Fatalf("UpdatePresentation changed host settings: before=%+v after=%+v err=%v", hostBefore, hostAfter, err)
				}
				wantPrefs := config.DefaultPreferences()
				pres.ApplyTo(&wantPrefs)
				// Host-owned settings stay on their dedicated mutation path.
				wantPrefs.WorktreeRoot = hostBefore.WorktreeRoot
				wantPrefs.RunSetupScript = hostBefore.RunSetupScript
				wantPrefs.EnabledAgents = append([]string(nil), hostBefore.EnabledAgents...)
				if hostBefore.DefaultModels != nil {
					wantPrefs.DefaultModels = make(map[string]string, len(hostBefore.DefaultModels))
					for k, v := range hostBefore.DefaultModels {
						wantPrefs.DefaultModels[k] = v
					}
				}
				gotPres := config.PresentationFromPreferences(loaded)
				wantPres := config.PresentationFromPreferences(wantPrefs)
				if !reflect.DeepEqual(gotPres, wantPres) {
					t.Fatalf("presentation fields skipped:\n got: %+v\nwant: %+v", gotPres, wantPres)
				}

				env.runner.mu.Lock()
				env.runner.onStart = func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) {
					emit(agent.Event{Kind: agent.EventText, Text: "persisted turn"})
					emit(agent.Event{Kind: agent.EventDone})
				}
				env.runner.mu.Unlock()
				th, err := env.backend.CreateThread(t.Context(), core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(t.Context(), th.ID, core.SendMessageInput{Text: "hello single writer"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				env.waitForEvent(t, events, "thread.finished")
				saved, err := config.LoadThreadMessages(env.prefsPath, th.ID)
				if err != nil || len(saved) != 2 || saved[0].Text != "hello single writer" || saved[1].Text != "persisted turn" {
					t.Fatalf("thread transcript not written by single writer: %+v, %v", saved, err)
				}
				loaded, err = config.Load(env.prefsPath)
				if err != nil || loaded.WorkspaceName != "Single Writer" || loaded.ThemeMode != 2 || loaded.UIFont != "Georgia" {
					t.Fatalf("thread write clobbered presentation fields: %+v, %v", loaded, err)
				}
			})
		}
	})

	t.Run("UnreadWaitingAndNotifierTransitions", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				rec := &contractNotifier{}
				env.engine.SetNotifier(rec)
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "claude", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()

				releaseApproval := make(chan struct{})
				env.runner.mu.Lock()
				env.runner.onStart = func(runCtx context.Context, _ agent.RunRequest, emit func(agent.Event)) {
					emit(agent.Event{Kind: agent.EventText, Text: "partial"})
					emit(agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-contract-notify", ApprovalHeadline: "Run check", ToolLabel: "Bash", ToolCommand: "echo ok"})
					select {
					case <-releaseApproval:
						emit(agent.Event{Kind: agent.EventDone})
					case <-runCtx.Done():
					}
				}
				env.runner.mu.Unlock()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "Run task"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				env.waitForEvent(t, events, "approval.requested")
				snap, err := env.backend.ThreadByID(th.ID)
				if err != nil || snap.Status != "waiting" || !snap.Unread {
					t.Fatalf("approval transition: status=%q unread=%v err=%v", snap.Status, snap.Unread, err)
				}
				if loaded, err := config.Load(env.prefsPath); err != nil {
					t.Fatalf("Load: %v", err)
				} else if len(loaded.Threads) != 1 || !loaded.Threads[0].Unread {
					t.Fatalf("persisted unread missing: %+v", loaded.Threads)
				}
				env.waitForCondition(t, "approval notifier trigger", func() bool {
					_, ok := rec.approval("ap-contract-notify")
					return ok
				})
				if _, err := env.backend.ResolveApproval("ap-contract-notify", "approved"); err != nil {
					t.Fatalf("ResolveApproval: %v", err)
				}
				snap, _ = env.backend.ThreadByID(th.ID)
				if snap.Status != "running" {
					t.Fatalf("resolved approval status = %q", snap.Status)
				}
				close(releaseApproval)
				env.waitForEvent(t, events, "thread.finished")
				snap, _ = env.backend.ThreadByID(th.ID)
				if snap.Status != "ready" || !snap.Unread {
					t.Fatalf("finished transition: status=%q unread=%v", snap.Status, snap.Unread)
				}
				env.waitForCondition(t, "completed notification", func() bool {
					return rec.hasNotification(core.ThreadNotificationCompleted)
				})
				readFalse := false
				if _, err := env.backend.UpdateThread(ctx, th.ID, core.UpdateThreadInput{Unread: &readFalse}); err != nil {
					t.Fatalf("UpdateThread unread=false: %v", err)
				}
				snap, _ = env.backend.ThreadByID(th.ID)
				if snap.Unread {
					t.Fatal("UpdateThread did not clear unread")
				}

				releaseQuestion := make(chan struct{})
				env.runner.mu.Lock()
				env.runner.onStart = func(runCtx context.Context, _ agent.RunRequest, emit func(agent.Event)) {
					emit(agent.Event{Kind: agent.EventQuestions, QuestionID: "q-contract", Questions: []agent.QuestionItem{{
						Prompt: "Pick color?", Required: true,
						Options: []agent.QuestionOption{{Number: 1, Label: "Amber"}},
					}}})
					select {
					case <-releaseQuestion:
						emit(agent.Event{Kind: agent.EventDone})
					case <-runCtx.Done():
					}
				}
				env.runner.mu.Unlock()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "Ask"}); err != nil {
					t.Fatalf("SendMessage question: %v", err)
				}
				env.waitForEvent(t, events, "question.updated")
				snap, _ = env.backend.ThreadByID(th.ID)
				if snap.Status != "waiting" || !snap.Unread || len(snap.Messages) == 0 || len(snap.Messages[len(snap.Messages)-1].Questions) != 1 {
					t.Fatalf("question transition: %+v", snap)
				}
				env.waitForCondition(t, "question notification", func() bool {
					return rec.hasNotification(core.ThreadNotificationQuestion)
				})
				qid := snap.Messages[len(snap.Messages)-1].Questions[0].ID
				if err := env.backend.AnswerQuestion(ctx, th.ID, qid, core.AnswerQuestionInput{Answers: []agent.QuestionAnswer{{Selected: []int{0}}}}); err != nil {
					t.Fatalf("AnswerQuestion: %v", err)
				}
				snap, _ = env.backend.ThreadByID(th.ID)
				if snap.Status != "running" {
					t.Fatalf("answered question status = %q", snap.Status)
				}
				close(releaseQuestion)
				env.waitForEvent(t, events, "thread.finished")

				env.runner.mu.Lock()
				env.runner.onStart = func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) {
					emit(agent.Event{Kind: agent.EventError, Err: "synthetic failure"})
					emit(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnFailed})
				}
				env.runner.mu.Unlock()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "Fail"}); err != nil {
					t.Fatalf("SendMessage fail: %v", err)
				}
				env.waitForEvent(t, events, "thread.finished")
				env.waitForCondition(t, "failed notification", func() bool {
					note, ok := rec.notification(core.ThreadNotificationFailed)
					return ok && note.ErrorText == "synthetic failure"
				})
				snap, _ = env.backend.ThreadByID(th.ID)
				if snap.Status != "ready" || !snap.Unread {
					t.Fatalf("failed transition: status=%q unread=%v", snap.Status, snap.Unread)
				}
			})
		}
	})

	t.Run("DeniedApprovalKeepsTurnRunningAndDrainsQueuedFollowUp", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				reqCh := make(chan agent.RunRequest, 4)
				releaseFirst := make(chan struct{})
				env.runner.mu.Lock()
				env.runner.onStart = func(runCtx context.Context, req agent.RunRequest, emit func(agent.Event)) {
					reqCh <- req
					if req.Prompt == "first" {
						emit(agent.Event{
							Kind:             agent.EventApproval,
							ApprovalID:       "ap-deny-contract",
							ApprovalHeadline: "Run blocked command",
							ToolLabel:        "Bash",
							ToolCommand:      "echo blocked",
						})
						select {
						case <-releaseFirst:
							emit(agent.Event{Kind: agent.EventDone})
						case <-runCtx.Done():
						}
						return
					}
					emit(agent.Event{Kind: agent.EventDone})
				}
				env.runner.mu.Unlock()

				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "claude", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "first"}); err != nil {
					t.Fatalf("SendMessage first: %v", err)
				}
				if req := env.waitRequest(t, reqCh); req.Prompt != "first" {
					t.Fatalf("first turn prompt = %q", req.Prompt)
				}
				env.waitForEvent(t, events, "approval.requested")
				snap, err := env.backend.ThreadByID(th.ID)
				if err != nil || snap.Status != "waiting" {
					t.Fatalf("waiting state = %q err=%v", snap.Status, err)
				}
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "queued follow-up"}); err != nil {
					t.Fatalf("SendMessage queued: %v", err)
				}
				env.waitForEvent(t, events, "thread.queue")
				if _, err := env.backend.ResolveApproval("ap-deny-contract", "denied"); err != nil {
					t.Fatalf("ResolveApproval denied: %v", err)
				}
				snap, err = env.backend.ThreadByID(th.ID)
				if err != nil || snap.Status != "running" {
					t.Fatalf("denied approval status = %q err=%v, want running while turn continues", snap.Status, err)
				}
				if pending := env.backend.Snapshot().Approvals; len(pending) != 0 {
					t.Fatalf("denied approval still pending: %+v", pending)
				}
				close(releaseFirst)
				if req := env.waitRequest(t, reqCh); req.Prompt != "queued follow-up" {
					t.Fatalf("queued follow-up did not drain: prompt=%q", req.Prompt)
				}
				env.waitForEvent(t, events, "thread.finished")
				snap, err = env.backend.ThreadByID(th.ID)
				if err != nil || snap.Status != "ready" || len(snap.QueuedMessages) != 0 {
					t.Fatalf("drained final thread = %+v err=%v", snap, err)
				}
			})
		}
	})

	t.Run("CICheckResultOwnsUnreadAndPersists", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				env.runner.mu.Lock()
				env.runner.onStart = func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) {
					emit(agent.Event{Kind: agent.EventText, Text: "pushed"})
					emit(agent.Event{Kind: agent.EventDone})
				}
				env.runner.mu.Unlock()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "push"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				env.waitForEvent(t, events, "thread.finished")
				snap, err := env.backend.ThreadByID(th.ID)
				if err != nil {
					t.Fatal(err)
				}
				msgID := snap.Messages[len(snap.Messages)-1].ID
				ci := []config.SavedCI{{Head: "0123456789012345678901234567890123456789", Branch: "feat/ci", Started: 1}}
				if _, err := env.engine.RecordMessageCIWatch(ctx, th.ID, msgID, ci[0]); err != nil {
					t.Fatalf("RecordMessageCIWatch: %v", err)
				}
				unread := false
				if _, err := env.backend.UpdateThread(ctx, th.ID, core.UpdateThreadInput{Unread: &unread}); err != nil {
					t.Fatalf("UpdateThread unread=false: %v", err)
				}
				raw := "https://github.com/example-owner/mock-project/pull/42"
				changed, err := env.engine.ApplyCIResult(th.ID, core.CIResult{
					URL: raw, Head: ci[0].Head, Branch: "feat/ci", Result: string(git.CheckPassed), HasPR: true,
				})
				if err != nil || !changed {
					t.Fatalf("ApplyCIResult = (%v, %v)", changed, err)
				}
				snap, err = env.backend.ThreadByID(th.ID)
				if err != nil {
					t.Fatal(err)
				}
				got := snap.Messages[len(snap.Messages)-1].CI
				if !snap.Unread || len(got) != 1 || got[0].Result != string(git.CheckPassed) || got[0].URL != raw {
					t.Fatalf("CI transition state: unread=%v ci=%+v", snap.Unread, got)
				}
				loaded, err := config.Load(env.prefsPath)
				if err != nil || len(loaded.Threads) != 1 || !loaded.Threads[0].Unread {
					t.Fatalf("persisted unread missing: %+v, %v", loaded.Threads, err)
				}
				saved, err := config.LoadThreadMessages(env.prefsPath, th.ID)
				if err != nil || len(saved) == 0 || len(saved[len(saved)-1].CI) != 1 || saved[len(saved)-1].CI[0].Result != string(git.CheckPassed) {
					t.Fatalf("persisted CI result missing: %+v, %v", saved, err)
				}
				changed, err = env.engine.ApplyCIResult(th.ID, core.CIResult{
					URL: raw, Head: ci[0].Head, Branch: "feat/ci", Result: string(git.CheckPassed), HasPR: true,
				})
				if err != nil || changed {
					t.Fatalf("repeated ApplyCIResult = (%v, %v), want no-op", changed, err)
				}
			})
		}
	})

	t.Run("UpdateThreadClearsServiceTierOnModelChange", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					Provider:      "codex",
					WorkspaceMode: "quick",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				tier := "priority"
				if _, err := env.backend.UpdateThread(ctx, th.ID, core.UpdateThreadInput{
					ModelID: "gpt-5", ModelLabel: "GPT-5", Effort: "high", ServiceTier: &tier,
				}); err != nil {
					t.Fatalf("UpdateThread tier: %v", err)
				}
				_, _, ch, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				updated, err := env.backend.UpdateThread(ctx, th.ID, core.UpdateThreadInput{
					ModelID: "gpt-5.2", ModelLabel: "GPT-5.2",
				})
				if err != nil {
					t.Fatalf("UpdateThread model: %v", err)
				}
				if updated.ServiceTier != "" {
					t.Fatalf("ServiceTier = %q, want cleared on ModelID change", updated.ServiceTier)
				}
				waitForContractEvent(t, ch, "thread.updated")
			})
		}
	})

	t.Run("HostAgentsMergesCachedUpdatePort", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ext := env.backend.(wbExtended)
				agents, err := ext.HostAgents(t.Context())
				if err != nil {
					t.Fatalf("HostAgents: %v", err)
				}
				var found *core.HostAgentStatus
				for i := range agents {
					if agents[i].ID == "codex" {
						found = &agents[i]
						break
					}
				}
				if found == nil || found.LatestVersion != "9.9.9" || !found.UpdateAvailable {
					t.Fatalf("codex HostAgentStatus = %+v, want cached update 9.9.9 available", found)
				}
			})
		}
	})

	t.Run("ThreadPRPersistsDiscoveredPRAndEmits", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("synthetic POSIX gh CLI")
		}
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				repo, err := env.backend.RegisterRepo(ctx, env.repoDir)
				if err != nil {
					t.Fatalf("RegisterRepo: %v", err)
				}
				repo.RemoteSlug = "example-owner/mock-project"
				if _, err := env.engine.UpsertRepo(repo); err != nil {
					t.Fatalf("UpsertRepo: %v", err)
				}
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{
					RepoName:      repo.Name,
					Provider:      "codex",
					WorkspaceMode: "main",
				})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				binDir := t.TempDir()
				gh := `#!/bin/sh
case "$*" in
*associatedPullRequests*)
  echo '{"data":{"repository":{"ref":{"associatedPullRequests":{"nodes":[{"url":"https://github.com/example-owner/mock-project/pull/42","headRepository":{"nameWithOwner":"example-owner/mock-project"},"headRefName":"main"}]}}}}}' ;;
*pullRequest\(number*)
  echo '{"data":{"repository":{"pullRequest":{"state":"OPEN","title":"Fixture PR","headRefName":"main","headRefOid":"0123456789012345678901234567890123456789","headRepository":{"nameWithOwner":"example-owner/mock-project"}}}}}' ;;
*) exit 3 ;;
esac
`
				if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(gh), 0o700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
				_, _, ch, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.(wbExtended).ThreadPR(ctx, th.ID, false); err != nil {
					t.Fatalf("ThreadPR: %v", err)
				}
				waitForContractEvent(t, ch, "pr.updated")
				snap, err := env.backend.ThreadByID(th.ID)
				if err != nil {
					t.Fatal(err)
				}
				if snap.PRURL != "https://github.com/example-owner/mock-project/pull/42" || snap.PRNumber != "#42" {
					t.Fatalf("persisted PR metadata = url=%q number=%q", snap.PRURL, snap.PRNumber)
				}
			})
		}
	})

	t.Run("CoalescedSingleSourceEventStream", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				env.runner.mu.Lock()
				env.runner.onStart = func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) {
					if req.Prompt != "stream once" {
						emit(agent.Event{Kind: agent.EventDone})
						return
					}
					for _, chunk := range []string{"Hel", "lo", " world", "!"} {
						emit(agent.Event{Kind: agent.EventText, Text: chunk})
					}
					emit(agent.Event{Kind: agent.EventDone})
				}
				env.runner.mu.Unlock()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "stream once"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				collected := env.collectUntilFinished(t, events)
				counts := map[string]int{}
				first := map[string]int{}
				for i, ev := range collected {
					counts[ev.Kind]++
					if _, ok := first[ev.Kind]; !ok {
						first[ev.Kind] = i
					}
				}
				if counts["message.delta"] != 1 || counts["thread.finished"] != 1 {
					t.Fatalf("single-source event counts wrong: counts=%v events=%v", counts, eventKinds(collected))
				}
				var delta core.Event
				for _, ev := range collected {
					if ev.Kind == "message.delta" {
						delta = ev
						break
					}
				}
				payload, _ := delta.Payload.(map[string]any)
				if payload["thread_id"] != th.ID || payload["message_id"] == "" || payload["delta"] != "Hello world!" {
					t.Fatalf("coalesced message.delta payload = %#v", delta.Payload)
				}
				if first["message.delta"] > first["thread.finished"] {
					t.Fatalf("message.delta published after thread.finished: %v", eventKinds(collected))
				}
				if _, ok := first["message.added"]; !ok {
					t.Fatalf("missing message.added in event stream: %v", eventKinds(collected))
				}
			})
		}
	})

	t.Run("ClosePersistsInFlightAndQueuedTurns", func(t *testing.T) {
		for _, env := range newWBContractEnvs(t) {
			t.Run(env.name, func(t *testing.T) {
				defer env.closeFn()
				ctx := t.Context()
				started := make(chan struct{}, 1)
				canceled := make(chan struct{}, 1)
				env.runner.mu.Lock()
				env.runner.onStart = func(runCtx context.Context, _ agent.RunRequest, emit func(agent.Event)) {
					emit(agent.Event{Kind: agent.EventText, Text: "partial before close"})
					started <- struct{}{}
					<-runCtx.Done()
					canceled <- struct{}{}
				}
				env.runner.mu.Unlock()
				th, err := env.backend.CreateThread(ctx, core.CreateThreadInput{Provider: "codex", WorkspaceMode: "quick"})
				if err != nil {
					t.Fatalf("CreateThread: %v", err)
				}
				_, _, events, unsub := env.backend.Bus().Subscribe(env.backend.Bus().Seq())
				defer unsub()
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "first prompt"}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				select {
				case <-started:
				case <-time.After(3 * time.Second):
					t.Fatal("runner never started")
				}
				if _, err := env.backend.SendMessage(ctx, th.ID, core.SendMessageInput{Text: "queued follow-up"}); err != nil {
					t.Fatalf("SendMessage queued: %v", err)
				}
				env.waitForEvent(t, events, "thread.queue")
				if err := env.engine.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				select {
				case <-canceled:
				case <-time.After(3 * time.Second):
					t.Fatal("in-flight run was not stopped on close")
				}
				loaded, err := config.Load(env.prefsPath)
				if err != nil || len(loaded.Threads) != 1 {
					t.Fatalf("Load: %+v, %v", loaded, err)
				}
				if len(loaded.Threads[0].Queue) != 1 || loaded.Threads[0].Queue[0].Text != "queued follow-up" {
					t.Fatalf("queued turn lost on close: %+v", loaded.Threads[0].Queue)
				}
				msgs, err := config.LoadThreadMessages(env.prefsPath, th.ID)
				if err != nil || len(msgs) < 2 {
					t.Fatalf("LoadThreadMessages: %+v, %v", msgs, err)
				}
				if msgs[0].Text != "first prompt" || msgs[1].Text != "partial before close" ||
					msgs[1].BackgroundRun != nil || msgs[1].Outcome != string(agent.TurnCancelled) {
					t.Fatalf("in-flight transcript lost on close: %+v", msgs)
				}
				snap := env.engine.Snapshot()
				for _, thread := range snap.Threads {
					if thread.ID == th.ID && thread.Status != "ready" {
						t.Fatalf("closed engine left thread status %q", thread.Status)
					}
				}
			})
		}
	})
}

type contractNotifier struct {
	mu            sync.Mutex
	approvals     []core.Approval
	notifications []core.ThreadNotification
}

func (n *contractNotifier) OnApprovalRequested(ap core.Approval, _, _ int) {
	n.mu.Lock()
	n.approvals = append(n.approvals, ap)
	n.mu.Unlock()
}

func (n *contractNotifier) OnThreadStatusChanged(core.Thread, int, int) {}

func (n *contractNotifier) OnThreadNotification(ev core.ThreadNotification) {
	n.mu.Lock()
	n.notifications = append(n.notifications, ev)
	n.mu.Unlock()
}

func (n *contractNotifier) approval(id string) (core.Approval, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, ap := range n.approvals {
		if ap.ID == id || ap.HookApprovalID == id {
			return ap, true
		}
	}
	return core.Approval{}, false
}

func (n *contractNotifier) approvalsSnapshot() []core.Approval {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]core.Approval(nil), n.approvals...)
}

func (n *contractNotifier) notificationsSnapshot() []core.ThreadNotification {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]core.ThreadNotification(nil), n.notifications...)
}

func (n *contractNotifier) hasNotification(kind core.ThreadNotificationKind) bool {
	_, ok := n.notification(kind)
	return ok
}

func (n *contractNotifier) notification(kind core.ThreadNotificationKind) (core.ThreadNotification, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, ev := range n.notifications {
		if ev.Kind == kind {
			return ev, true
		}
	}
	return core.ThreadNotification{}, false
}
