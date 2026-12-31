package coveui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/remote"
)

// sameTestPath compares filesystem paths across Windows drive/case, slash, and
// temp-directory alias differences between the test fixture and git output.
func sameTestPath(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb || (runtime.GOOS == "windows" && strings.EqualFold(ca, cb)) {
		return true
	}
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	if errA == nil && errB == nil && os.SameFile(ai, bi) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return false
	}
	ra, rb = filepath.Clean(ra), filepath.Clean(rb)
	return ra == rb || (runtime.GOOS == "windows" && strings.EqualFold(ra, rb))
}

func TestTurnCreationEntryPointsLightAndDark(t *testing.T) {
	for _, transport := range []struct {
		name       string
		background bool
	}{{"runner", false}, {"background-journal", true}} {
		for _, theme := range []struct {
			name string
			dark bool
		}{{"light", false}, {"dark", true}} {
			t.Run(transport.name+"/"+theme.name, func(t *testing.T) {
				app, tester := newHeadlessApp(theme.dark, "en")
				defer app.Close()
				app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
				app.WorktreeRoot = t.TempDir()
				app.CLIStatus = map[agent.Provider]agent.CLIStatus{
					agent.ProviderClaude: {Provider: agent.ProviderClaude, Binary: "claude", Installed: true},
					agent.ProviderCodex:  {Provider: agent.ProviderCodex, Binary: "codex", Installed: true},
				}
				app.clearDemoData()

				var (
					runner     *desktopEngineRunner
					client     *scriptedJournal
					journalMu  sync.Mutex
					journalReq = map[string]remote.DesktopRunRequest{}
				)
				if transport.background {
					app.BackgroundRuns = true
					client = &scriptedJournal{
						startFn: func(_ context.Context, id string, req remote.DesktopRunRequest) error {
							journalMu.Lock()
							journalReq[id] = req
							journalMu.Unlock()
							return nil
						},
						watchFn: func(_ context.Context, id string, emit func(remote.DesktopEvent)) error {
							journalMu.Lock()
							req := journalReq[id]
							journalMu.Unlock()
							emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "reply " + req.Prompt}})
							emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
							return nil
						},
					}
					app.EnableBackgroundRuns(client)
				} else {
					runner = newDesktopEngineRunner()
					app.Runner = runner
				}

				repoDir := filepath.Join(t.TempDir(), "sample-repo")
				initSynthGitRepo(t, repoDir, "main")
				repo, err := app.AddLocalRepo(repoDir)
				if err != nil {
					t.Fatalf("AddLocalRepo: %v", err)
				}
				existingPath := filepath.Join(t.TempDir(), "existing-worktree")
				runSyntheticGit(t, repoDir, "worktree", "add", "-b", "existing/worktree", existingPath, "main")
				if _, err := app.workspaceMutator().RegisterThread(context.Background(), core.Thread{
					ID: "th-existing-worktree", RepoID: repo.ID, RepoName: repo.Name,
					Title: "Existing worktree", Branch: "existing/worktree", BaseBranch: "main",
					WorktreePath: existingPath, Workspace: string(WorkspaceWorktree),
					Provider: string(ProviderClaude), Status: "ready",
				}); err != nil {
					t.Fatalf("RegisterThread existing worktree: %v", err)
				}
				app.renderReposFromWorkspace()
				app.renderThreadsFromEngine()
				app.Sync()
				tester.Frame()

				entries := []struct {
					name      string
					mode      NewSessionMode
					prompt    string
					wantPath  string
					configure func(*ChatTab)
				}{
					{name: "quick-chat", mode: NewSessionQuick, prompt: "quick creation", wantPath: ""},
					{name: "main-repository", mode: NewSessionMainRepo, prompt: "main creation", wantPath: repoDir, configure: func(tab *ChatTab) {
						tab.NewRepoIdx = 0
					}},
					{name: "existing-worktree", mode: NewSessionExistingWorktree, prompt: "existing creation", wantPath: existingPath},
					{name: "new-worktree", mode: NewSessionWorktree, prompt: "new creation", wantPath: "", configure: func(tab *ChatTab) {
						tab.NewRepoIdx = 0
					}},
				}
				for _, entry := range entries {
					t.Run(entry.name, func(t *testing.T) {
						pane := app.focusedPane()
						tab := app.openBlankTabInMode(pane, entry.mode)
						tab.NewProvider = ProviderClaude
						tab.NewModelID = "mock-model"
						tab.NewEffort = "high"
						tab.NewMode = agent.ModeAsk
						tab.NewPrompt = entry.prompt
						if entry.configure != nil {
							entry.configure(tab)
						}
						app.Sync()
						tester.Frame()
						priorActive := app.ActiveThreadID
						app.createThreadInTab(pane, tab)
						frameUntil(t, tester, "new thread active", func() bool {
							return app.ActiveThreadID != "" && app.ActiveThreadID != priorActive && app.activeThread() != nil
						})
						th := app.activeThread()
						if th == nil || !app.engineOwnsThreadID(th.ID) || th.RunHandle != nil {
							t.Fatalf("created thread = %+v", th)
						}
						if app.activeTab().ThreadID != th.ID {
							t.Fatalf("active tab bound to %q, want %q", app.activeTab().ThreadID, th.ID)
						}

						var req agent.RunRequest
						if transport.background {
							frameUntil(t, tester, "journal turn started and finished", func() bool {
								for _, r := range client.snapshotStarts() {
									if r.ThreadID == th.ID && strings.Contains(r.Prompt, entry.prompt) {
										req = r.RunRequest
									}
								}
								if req.ThreadID == "" {
									return false
								}
								visible := len(th.Messages) >= 2 && th.Messages[len(th.Messages)-1].Text == "reply "+strings.TrimSpace(req.Prompt)
								return th.Status == StatusReady && visible && tester.HasText("reply "+strings.TrimSpace(req.Prompt))
							})
							_, _, _, acks, _, _ := client.snapshot()
							if len(acks) == 0 {
								t.Fatal("background journal turn was not acknowledged")
							}
						} else {
							turn := nextDesktopEngineTurn(t, tester, runner)
							req = turn.req
							turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "reply " + strings.TrimSpace(req.Prompt)})
							turn.finish()
							frameUntil(t, tester, "runner turn finished", func() bool {
								return th.Status == StatusReady && len(th.Messages) >= 2 &&
									th.Messages[len(th.Messages)-1].Text == "reply "+strings.TrimSpace(req.Prompt) &&
									tester.HasText("reply "+strings.TrimSpace(req.Prompt))
							})
						}
						if req.ThreadID != th.ID || !strings.Contains(req.Prompt, entry.prompt) || req.Provider != agent.ProviderClaude || req.Model != "mock-model" {
							t.Fatalf("turn request = %+v, thread = %+v", req, th)
						}
						switch entry.mode {
						case NewSessionQuick:
							if !th.isQuickChat() || req.WorktreePath == "" {
								t.Fatalf("quick chat request/thread mismatch: req=%+v thread=%+v", req, th)
							}
						case NewSessionMainRepo:
							if !th.isMainRepo() || !sameTestPath(req.WorktreePath, repoDir) {
								t.Fatalf("main repo request/thread mismatch: req=%+v thread=%+v repoDir=%q", req, th, repoDir)
							}
						case NewSessionExistingWorktree:
							if th.Workspace != WorkspaceWorktree || !sameTestPath(th.WorktreePath, existingPath) ||
								!sameTestPath(req.WorktreePath, existingPath) {
								t.Fatalf("existing worktree request/thread mismatch: req=%+v thread=%+v existingPath=%q", req, th, existingPath)
							}
						case NewSessionWorktree:
							if th.Workspace != WorkspaceWorktree || !strings.HasPrefix(th.Branch, "task/") ||
								req.WorktreePath == "" || !sameTestPath(req.WorktreePath, th.WorktreePath) {
								t.Fatalf("new worktree request/thread mismatch: req=%+v thread=%+v", req, th)
							}
							if _, err := os.Stat(th.WorktreePath); err != nil {
								t.Fatalf("new worktree checkout missing: %v", err)
							}
						}
						canonical, err := app.workspaceReader().ThreadByID(th.ID)
						if err != nil || canonical.Status != "ready" || len(canonical.Messages) < 2 ||
							canonical.Messages[len(canonical.Messages)-1].Text != "reply "+strings.TrimSpace(req.Prompt) {
							t.Fatalf("canonical thread = %+v, %v", canonical, err)
						}
					})
				}
			})
		}
	}
}

func (s *scriptedJournal) snapshotStarts() []remote.DesktopRunRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]remote.DesktopRunRequest(nil), s.starts...)
}
