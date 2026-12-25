package coveui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/i18n"
)

func (a *App) launchLocalTurnForTest(th *Thread, msg *Message, prompt string) {
	a.launchLocalTurnWithImagesForTest(th, msg, prompt, nil)
}

func (a *App) launchLocalTurnWithImagesForTest(th *Thread, msg *Message, prompt string, images []string, files ...[]string) {
	a.launchLocalTurnWithImagesImplForTest(th, msg, prompt, images, files...)
}

func (th *Thread) cancelLocalTurnForTest() {
	if th == nil || th.RunHandle == nil {
		return
	}
	th.sessionRelease = th.RunHandle.Done()
	th.RunHandle.Cancel()
	th.tasks = nil
	th.finishGoalTurn()
	th.RunHandle = nil
	if msg := th.runningMessage; msg != nil {
		msg.outcome = agent.TurnCancelled
		msg.finishStream()
		th.runningMessage = nil
	}
	th.Status = StatusReady
	th.touchActivity()
}

func (th *Thread) cancelTurnForTest() { th.cancelLocalTurnForTest() }

func (a *App) remoteThreadForTest(th *Thread, _ map[string]string, includeDetail bool) core.Thread {
	rec := engineThreadRecord(a, th)
	if !includeDetail {
		rec.Messages = nil
	} else {
		for i := range rec.Messages {
			rec.Messages[i].Tools = slices.DeleteFunc(rec.Messages[i].Tools, func(tool core.ToolCall) bool { return tool.Kind == "reasoning" })
		}
	}
	return rec
}

func remoteMessageForTest(m *Message) core.Message {
	cm := engineMessageFromView(m)
	cm.Tools = slices.DeleteFunc(cm.Tools, func(tool core.ToolCall) bool { return tool.Kind == "reasoning" })
	return cm
}

func (a *App) seedEngineForTest(eng *core.Engine) {
	if a == nil || eng == nil {
		return
	}
	for i := len(a.repos()) - 1; i >= 0; i-- {
		r := a.repos()[i]
		if !r.IsDemo {
			eng.UpsertRepo(engineRepoRecord(r))
		}
	}
	for i := len(a.threads()) - 1; i >= 0; i-- {
		th := a.threads()[i]
		if th == nil || th.IsDemo {
			continue
		}
		_, _ = eng.RegisterDesktopThread(engineThreadRecord(a, th))
		if !eng.HasActiveRun(th.ID) {
			_ = eng.ReplaceThreadTranscript(th.ID, engineMessagesFromView(th))
			ws := a.workspaceAdapter()
			for _, q := range engineQueueMessagesFromView(th) {
				if _, err := ws.AddQueuedMessage(context.Background(), th.ID, core.SendMessageInput{
					Text: q.Text, QuotedFiles: q.QuotedFiles, PermissionMode: string(q.PermissionMode),
				}); err != nil {
					return
				}
			}
		}
	}
}

func (a *App) launchLocalTurnWithImagesImplForTest(th *Thread, msg *Message, prompt string, images []string, files ...[]string) {
	useBackground := a.BackgroundRuns && a.background.client != nil && !th.IsDemo && a.PrefsPath != ""
	if a.Runner == nil && !useBackground {
		return
	}
	th.cancelLocalTurnForTest()
	th.cancelPendingTUISync()
	if len(th.Messages) > 0 {
		// Keep synthetic legacy-path transcripts seeded through the workspace
		// seam so diff/CI metadata mutations address canonical message IDs.
		if th.IsDemo {
			if err := a.workspaceMutator().ReplaceThreadTranscript(th.ID, engineMessagesFromView(th)); err == nil {
				a.markThreadViewSynced(th.ID)
			}
		} else {
			_ = a.persistEngineThreadTranscript(th)
		}
	}
	terminalDone := th.closeAgentTUI()
	// A preview or failed launch can also hold a now-stale resume command.
	th.AgentTermCmd = ""
	th.AgentTermErr = ""

	th.Status = StatusRunning
	now := time.Now()
	th.StartedAt = now
	th.lastActivity = now
	th.resumeOnQuota = false
	th.pendingGoal = th.goalControlKey(prompt)
	th.Elapsed = "0m 00s"
	msg.ThinkingLive = true
	msg.activityComplete = false

	var filePaths []string
	for _, list := range files {
		filePaths = append(filePaths, list...)
	}
	wtPath := a.effectiveWorkDir(th)
	hasGitDiffs := a.threadHasGitDiffs(th)
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	baseBranch := th.BaseBranch
	isDemo := th.IsDemo
	req := agent.RunRequest{
		MonitorTasks: true,
		Provider:     agent.Provider(th.Provider),
		WorktreePath: wtPath,
		Prompt:       slashCommandPrompt(th, prompt),
		Images:       images,
		Files:        filePaths,
		SessionID:    th.SessionID,
		ForkSession:  th.ForkPending && strings.TrimSpace(th.SessionID) != "",
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.ServiceTier,
		Mode:         th.Mode,
		ThreadID:     th.ID,

		RequireResume:          th.ImportedDir != nil && th.SessionID != "",
		ContextWindow:          th.ContextWindowID,
		SessionCacheGeneration: a.background.sessionCacheGeneration + th.cacheGeneration,
	}
	if !req.ForkSession && th.SessionID != "" && (th.Provider == ProviderClaude || th.Provider == ProviderCodex && th.pendingGoal != "") {
		req.SessionGoal = th.goal
	}
	// Decorate only the outgoing request. The visible message, retry text
	// and terminal log must never acquire another copy of the transcript.
	if h := msg.handoff; h != nil {
		req.Prompt = h.prompt(req.Prompt)
		req.HandoffSnapshot = h.snapshot
	}
	if hookURL := a.hookThreadURL(th.ID); hookURL != "" {
		req.HookURL = hookURL
	}

	th.TerminalLogs = append(th.TerminalLogs, fmt.Sprintf("$ %s %q", agent.BinaryName(req.Provider), prompt))

	startedAt := th.StartedAt
	captureBaseline := func(ctx context.Context) turnDiffBaseline {
		baseline := turnDiffBaseline{StartedAt: startedAt}
		if !isDemo && hasGitDiffs && wtPath != "" {
			if acquireDiffWorker(ctx) != nil {
				return baseline
			}
			defer releaseDiffWorker()
			if isMultiRepo {
				if changes, err := git.MultiRepoStatusAndDiffs(ctx, wtPath, multiSubRepos); err == nil {
					baseline.Snap = fileChangesSnapshot(changes)
					baseline.Valid = true
				}
			} else {
				baseline.Head = git.HeadSHA(ctx, wtPath)
				baseline.ReflogCount = git.HeadReflogCount(ctx, wtPath)
				if changes, err := git.StatusAndDiffs(ctx, wtPath, baseBranch); err == nil {
					baseline.Snap = fileChangesSnapshot(changes)
					baseline.Valid = true
				}
			}
		}

		return baseline
	}
	// Snapshot the worktree's pre-turn diff strictly before spawning the agent CLI
	// (in the same goroutine to guarantee happens-before ordering without blocking
	// the UI frame). Wrapping cancellation lets Stop abort even during snapshot capture.
	runner := a.Runner
	turnCtx, cancelTurn := context.WithCancel(context.Background())
	turnDone := make(chan struct{})
	var (
		handleMu    sync.Mutex
		childHandle *agent.RunHandle
		cancelled   bool
		closeOnce   sync.Once
	)
	finishTurn := func() {
		closeOnce.Do(func() { close(turnDone) })
	}
	wrapperHandle := agent.NewInteractiveRunHandle(func() {
		handleMu.Lock()
		cancelled = true
		ch := childHandle
		handleMu.Unlock()
		cancelTurn()
		if ch != nil {
			ch.Cancel()
		}
	}, turnDone, func(approvalID string, decision agent.ApprovalDecision) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.ResolveApproval(approvalID, decision)
		}
		return false
	}).WithTaskStop(func(id string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		return ch.StopTask(id)
	}).WithUserInputResolver(func(questionID string, answer string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.ResolveUserInput(questionID, answer)
		}
		return false
	}).WithSteer(func(steerPrompt string, steerImages []string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.Steer(steerPrompt, steerImages)
		}
		return false
	}).WithSteerCheck(func() bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		return ch != nil && ch.CanSteer()
	})
	th.RunHandle = wrapperHandle
	th.runningMessage = msg

	go func() {
		// The TUI may still be writing its transcript while the PTY shuts down.
		if terminalDone != nil {
			select {
			case <-terminalDone:
			case <-turnCtx.Done():
				finishTurn()
				return
			}
		}
		baseline := captureBaseline(turnCtx)

		handleMu.Lock()
		aborted := cancelled || turnCtx.Err() != nil
		handleMu.Unlock()
		if aborted {
			finishTurn()
			return
		}

		handle, err := runner.Start(turnCtx, req, func(ev agent.Event) {
			a.postOnUI(func() {
				targetMsg := th.runningMessage
				if targetMsg == nil {
					targetMsg = msg
				}
				// A cancelled process can still deliver frames after a new turn starts.
				if th.RunHandle == wrapperHandle {
					a.applyBackgroundClientEvent(th, targetMsg, ev, baseline)
					if ev.Kind == agent.EventDone && !th.IsDemo {
						a.persistBackgroundThreadState(th)
					}
				} else if ev.Kind == agent.EventDone && th.RunHandle == nil &&
					th.StartedAt == startedAt && a.threadByID(th.ID) == th {
					a.refreshThreadDiffsWithBaselineAsync(th, targetMsg, baseline, false)
				}
			})
			// Queue the final update before signaling completion so a caller can
			// drain it with the next frame after RunHandle.Done().
			if ev.Kind == agent.EventDone {
				finishTurn()
			}
		})
		if err != nil {
			a.postOnUI(func() {
				if th.RunHandle != wrapperHandle {
					return
				}
				th.finishGoalTurn()
				th.RunHandle = nil
				th.runningMessage = nil
				msg.outcome = agent.TurnFailed
				msg.lastError = err.Error()
				msg.finishStream()
				msg.Text = i18n.Tf(a.currentLocaleTag(), "reply.agentFailed", map[string]any{"err": msg.lastError})
				th.Status = StatusReady
				th.touchActivity()
				a.markThreadUnreadAuto(th, true, true)
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+msg.lastError)
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": msg.lastError})
				if a.NotifyComplete {
					a.notifyThreadFailed(th, msg, msg.lastError)
				}
				a.syncThreadTurn(th)
			})
			finishTurn()
			return
		}

		handleMu.Lock()
		childHandle = handle
		abortedAfterStart := cancelled
		handleMu.Unlock()
		if abortedAfterStart && handle != nil {
			handle.Cancel()
		}
	}()
}

func remoteToolForTest(item *ToolCallItem) core.ToolCall {
	return engineToolFromView(item)
}

func (a *App) steerLocalRunImplForTest(tab *ChatTab, t *Thread, liveMsg *Message, prompt QueuedMessage) bool {
	if t == nil || t.IsDemo || t.RunHandle == nil || !t.RunHandle.CanSteer() {
		return false
	}
	text := strings.TrimSpace(prompt.Text)
	atts := cloneAttachments(prompt.Attachments)
	if text == "" && len(atts) == 0 {
		return false
	}
	displayText := formatPromptDisplay(text, prompt.QuotedRefs)
	agentPrompt, imagePaths := buildAgentPromptWithAttachments(displayText, atts)
	expectedHandle := t.RunHandle
	monitoring := t.monitoringTasks()

	applySteered := func() {
		if a.threadByID(t.ID) != t {
			return
		}
		id := prompt.ID
		if id == "" {
			id = a.nextID("msg-u")
		}
		userMessage := &Message{
			ID:          id,
			IsUser:      true,
			Text:        displayText,
			Attachments: atts,
		}
		if t.RunHandle == expectedHandle {
			if t.runningMessage != nil {
				liveMsg = t.runningMessage
			}
			if liveMsg != nil {
				liveMsg.finishStream()
			}
			nextReply := &Message{ID: a.nextID("msg-a"), ThinkingLive: true}
			t.Messages = append(t.Messages, userMessage, nextReply)
			t.runningMessage = nextReply
			t.Status = StatusRunning
		} else if idx := slices.Index(t.Messages, liveMsg); idx >= 0 {
			// The CLI accepted the request before the turn ended. Record it next to the
			// original reply without starting a second, unowned assistant response.
			t.Messages = slices.Insert(t.Messages, idx+1, userMessage)
		}
		t.TerminalLogs = append(t.TerminalLogs, fmt.Sprintf("↯ steered active session: %q", agentPrompt))
		if tab != nil {
			tab.ForceScrollBottom = true
		}
		a.savePreferences()
		if a.uiCtx != nil && prompt.asyncAnswer == nil {
			a.uiCtx.Toast(a.t("toast.steeredMessage"))
		}
		a.Sync()
	}

	// Never block the desktop UI frame on a stdio RPC round-trip; run Steer off
	// the UI thread when a live window is attached and fall back cleanly if the
	// server rejects or the turn ends before Steer arrives.
	if a.Win != nil {
		go func() {
			ok := expectedHandle.Steer(agentPrompt, imagePaths)
			a.runOnUI(func() {
				if a.threadByID(t.ID) != t {
					return
				}
				if ok {
					applySteered()
					return
				}
				// An async answer may race the end of a turn. Never interrupt
				// ongoing work just to deliver it.
				if monitoring && t.RunHandle == expectedHandle {
					if prompt.ID == "" {
						prompt.ID = a.nextID("qm")
					}
					a.enqueueMessage(t, prompt)
					return
				}
				if prompt.asyncAnswer != nil {
					a.sendOrQueuePrompt(tab, t, text, prompt.QuotedRefs, atts)
					return
				}
				if busy, curLive := threadActiveRun(t); busy {
					if t.RunHandle != expectedHandle {
						if prompt.ID == "" {
							prompt.ID = a.nextID("qm")
						}
						_, _ = a.addQueuedMessage(t, prompt)
						a.markChat()
						return
					}
					a.cancelLocalTurnForSteerForTest(t, curLive)
				}
				if a.uiCtx != nil {
					a.uiCtx.Toast(a.t("toast.steeredMessage"))
				}
				a.dispatchQueuedMessage(tab, t, prompt)
				a.Sync()
			})
		}()
		return true
	}

	if !expectedHandle.Steer(agentPrompt, imagePaths) {
		return false
	}
	applySteered()
	return true
}

func (a *App) cancelLocalTurnForSteerForTest(t *Thread, liveMsg *Message) {
	if t == nil {
		return
	}
	if t.runningMessage != nil {
		liveMsg = t.runningMessage
	}
	t.cancelLocalTurnForTest()
	if liveMsg != nil {
		liveMsg.outcome = agent.TurnCancelled
		liveMsg.finishStream()
	}
	t.Status = StatusReady
	t.TerminalLogs = append(t.TerminalLogs, "↯ interrupted by steered prompt")
}

func (a *App) steerLocalRunForTest(tab *ChatTab, t *Thread, liveMsg *Message, prompt QueuedMessage) bool {
	return a.steerLocalRunImplForTest(tab, t, liveMsg, prompt)
}
