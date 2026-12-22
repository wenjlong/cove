package coveui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/i18n"
	"cove/internal/remote"
)

func coreRepoFromUI(r Repo) core.Repo {
	return core.Repo{
		ID:             r.ID,
		Name:           r.Name,
		Path:           r.Path,
		BaseBranch:     r.BaseBranch,
		CurrentBranch:  r.CurrentBranch,
		DetachedHead:   r.DetachedHead,
		Branches:       slices.Clone(r.Branches),
		NonGit:         r.NonGit,
		SubRepos:       slices.Clone(r.SubRepos),
		RemoteHost:     r.RemoteHost,
		RemoteSlug:     r.RemoteSlug,
		AvatarPath:     r.AvatarPath,
		Pinned:         r.Pinned,
		ExternalSource: r.ExternalSource,
		ExternalID:     r.ExternalID,
	}
}

func (a *App) realReposForEngine() []core.Repo {
	out := make([]core.Repo, 0, len(a.Repos))
	for _, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		out = append(out, coreRepoFromUI(r))
	}
	return out
}

func (a *App) hostPrefsForEngine() (worktreeRoot string, runSetupScript bool, enabled []string, defaults map[string]string, locale string) {
	worktreeRoot = a.WorktreeRoot
	runSetupScript = a.RunSetupScript
	enabled = make([]string, 0, len(a.EnabledAgents))
	for prov, on := range a.EnabledAgents {
		if on {
			enabled = append(enabled, string(prov))
		}
	}
	slices.Sort(enabled)
	if len(a.DefaultModels) > 0 {
		defaults = make(map[string]string, len(a.DefaultModels))
		for prov, m := range a.DefaultModels {
			defaults[string(prov)] = m
		}
	}
	locale = a.LocaleOverride
	return
}

func (a *App) realThreadMetaForEngine() []core.Thread {
	repoNames := make(map[string]string, len(a.Repos))
	for _, r := range a.Repos {
		if !r.IsDemo {
			repoNames[r.ID] = r.Name
		}
	}
	out := make([]core.Thread, 0, len(a.Threads))
	for _, th := range a.Threads {
		if th == nil || th.IsDemo {
			continue
		}
		status := "ready"
		switch th.Status {
		case StatusRunning:
			status = "running"
		case StatusWaiting:
			status = "waiting"
		}
		var prNumber, prURL string
		if pr := a.currentPR(th); pr != nil {
			prNumber = pr.Number
			prURL = pr.URL
		}
		repoName := repoNames[th.RepoID]
		if repoName == "" {
			for _, r := range a.Repos {
				if !r.IsDemo && r.Name == th.RepoID {
					repoName = r.Name
					break
				}
			}
		}
		out = append(out, core.Thread{
			ID:                th.ID,
			RepoID:            th.RepoID,
			RepoName:          repoName,
			Title:             th.Title,
			CustomTitle:       th.CustomTitle,
			Branch:            th.Branch,
			BaseBranch:        th.BaseBranch,
			WorktreePath:      th.WorktreePath,
			Workspace:         string(th.Workspace),
			Provider:          string(th.Provider),
			Model:             th.ModelLabel,
			ModelID:           th.ModelID,
			Effort:            th.Effort,
			ServiceTier:       th.ServiceTier,
			PermissionMode:    th.Mode,
			SessionID:         th.SessionID,
			ForkPending:       th.ForkPending,
			ContextWindowID:   th.ContextWindowID,
			Goal:              (*config.SavedGoal)(th.goal),
			AvailableCommands: slices.Clone(th.AvailableCommands),
			CacheGeneration:   th.cacheGeneration,
			ImportedDir:       th.ImportedDir,
			HandoffSource:     th.HandoffSource,
			HandoffGoal:       th.HandoffGoal,
			Unread:            th.Unread,
			Pinned:            th.Pinned,
			Status:            status,
			PRNumber:          prNumber,
			PRURL:             prURL,
			ReviewNotes:       slices.Clone(th.ReviewNotes),
			Tasks:             slices.Clone(th.tasks),
		})
	}
	return out
}

// syncEngineReposAndPrefs mirrors non-demo repos, thread metadata, and host-level
// preferences onto App.Engine without triggering a competing preferences.json write.
func (a *App) syncEngineReposAndPrefs(eng *core.Engine) {
	if a == nil || eng == nil {
		return
	}
	eng.SetRunner(a.Runner)
	eng.SetAttachmentCacheDir(a.attachmentDir)
	eng.SetPrefsPath(a.PrefsPath)
	eng.SyncRepos(a.realReposForEngine())
	eng.SyncThreadMeta(a.realThreadMetaForEngine())
	for _, th := range a.Threads {
		if th == nil || th.IsDemo || eng.HasActiveRun(th.ID) {
			continue
		}
		if len(th.Queue) > 0 {
			qm := make([]core.Message, 0, len(th.Queue))
			for _, q := range th.Queue {
				qm = append(qm, remoteQueuedMessage(q))
			}
			eng.SyncThreadQueue(th.ID, qm)
		}
		if len(th.Messages) > 0 {
			eng.SyncThreadMessages(th.ID, convertDesktopMessagesWithQuestions(th))
		}
	}
	wtRoot, runSetup, enabled, defaults, locale := a.hostPrefsForEngine()
	eng.SyncHostPrefs(wtRoot, runSetup, enabled, defaults, locale)
}

func (a *App) applyHostSettingsFromEngine(hs core.HostSettings) {
	a.WorktreeRoot = hs.WorktreeRoot
	a.RunSetupScript = hs.RunSetupScript
	if hs.EnabledAgents != nil {
		next := make(map[Provider]bool, len(hs.EnabledAgents))
		for _, id := range hs.EnabledAgents {
			next[Provider(id)] = true
		}
		a.EnabledAgents = next
	}
	if hs.DefaultModels != nil {
		next := make(map[Provider]string, len(hs.DefaultModels))
		for id, m := range hs.DefaultModels {
			next[Provider(id)] = m
		}
		a.DefaultModels = next
	}
}

// ensureEngine lazily constructs the desktop App's canonical *core.Engine,
// sharing the EventBus and wiring desktop-specific capabilities as optional
// ports so internal/core remains free of UI/remote/bots dependencies.
func (a *App) ensureEngine() *core.Engine {
	return a.ensureEngineWithHooks(false)
}

func (a *App) ensureEngineWithHooks(enableHookServer bool) *core.Engine {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	if a.Engine != nil {
		eng := a.Engine
		a.engineMu.Unlock()
		return eng
	}
	bus := a.ensureRemoteBus()
	eng, err := core.NewEngine(core.Options{
		Bus:                    bus,
		DisableHookServer:      !enableHookServer,
		DisableStartupRefresh:  true,
		DisableDefaultRunner:   a.Runner == nil,
		AttachmentCacheDir:     a.attachmentDir,
		HookPort:               a.HookPort,
		HostName:               a.WorkspaceName,
		Version:                a.currentAppVersion(),
		Runner:                 a.Runner,
		HostInfoFunc:           a.buildRemoteHostInfo,
		BotApprovalResolver:    a.resolveBotApprovalForRemote,
		AgentUpdateCache:       a.cachedAgentUpdate,
		AgentVersionCache:      a.cachedAgentVersion,
		Localizer:              a.t,
		Observer:               a.onEngineEvent,
		EventObserver:          a.onEngineAgentEvent,
		BeforeTurn:             a.prepareEngineTurn,
		HookFallback:           a.handleEngineHookFallback,
		DiffObserver:           a.onEngineDiffChanges,
		DiffThrottle:           throttleDiffWorkerForEngine,
		SessionCacheGeneration: a.background.sessionCacheGeneration,
		OnTurnStart:            a.onEngineTurnStart,
		OnTurnFinish:           a.onEngineTurnFinish,
		OnPlan:                 a.onEnginePlan,
		OnBackgroundTasks:      a.onEngineBackgroundTasks,
		OnGoal:                 a.onEngineGoal,
		OnToolFinished:         a.onEngineToolFinished,
	})
	if err != nil {
		a.engineMu.Unlock()
		return nil
	}
	a.Engine = eng
	a.engineMu.Unlock()
	a.syncEngineReposAndPrefs(eng)
	return eng
}

func (a *App) closeEngine() {
	a.engineMu.Lock()
	eng := a.Engine
	a.Engine = nil
	a.engineMu.Unlock()
	if eng != nil {
		_ = eng.Close()
	}
}

func (a *App) buildRemoteHostInfo() core.HostInfo {
	hostName := strings.TrimSpace(a.WorkspaceName)
	if hostName == "" || hostName == "Cove Workspace" {
		hostName = remote.DefaultHostname()
	}
	advertised := a.RemoteTailscaleURL()
	if advertised == "" {
		advertised = a.RemoteLANURL()
	}
	return core.HostInfo{
		ID:            "host-" + strings.ToLower(strings.ReplaceAll(hostName, " ", "-")),
		Name:          hostName,
		TailscaleHost: strings.TrimPrefix(strings.TrimPrefix(advertised, "http://"), "https://"),
		Version:       a.currentAppVersion(),
		Online:        true,
	}
}

func (a *App) cachedAgentUpdate(provider string) (string, bool) {
	if a == nil {
		return "", false
	}
	var latest string
	var avail bool
	_ = a.runOnUISync(context.Background(), false, func() {
		if up := a.AgentUpdates[Provider(provider)]; up != nil {
			latest = up.LatestVersion
			avail = up.Phase == AgentUpdateAvailable
		}
	})
	return latest, avail
}

func (a *App) cachedAgentVersion(provider string) string {
	if a == nil {
		return ""
	}
	var cur string
	_ = a.runOnUISync(context.Background(), false, func() {
		if up := a.AgentUpdates[Provider(provider)]; up != nil {
			cur = up.CurrentVersion
		}
	})
	return cur
}

func (a *App) resolveBotApprovalForRemote(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool {
	if a == nil {
		return false
	}
	var resolved bool
	var mgr *bots.Manager
	_ = a.runOnUISync(ctx, true, func() {
		resolved = a.resolveLocalBotApproval(hookApprovalID, allow)
		if a.bots != nil {
			mgr = a.bots.mgr
		}
		a.markSidebar()
		a.markBots()
	})
	// Sync outside the UI frame so disk I/O never stalls rendering.
	if mgr != nil {
		mgr.SyncWorkspace()
		a.postOnUI(func() {
			a.markSidebar()
			a.markBots()
		})
	}
	return resolved
}

func engineEventThreadID(payload any) string {
	switch p := payload.(type) {
	case map[string]string:
		return p["thread_id"]
	case map[string]any:
		id, _ := p["thread_id"].(string)
		return id
	case core.Thread:
		return p.ID
	case core.Approval:
		return p.ThreadID
	default:
		return ""
	}
}

func (a *App) onEngineEvent(ev core.Event) {
	if a == nil {
		return
	}
	switch ev.Kind {
	case "repo.added", "repo.removed":
		a.postOnUI(func() {
			if eng := a.Engine; eng != nil {
				a.syncReposFromEngine(eng.Repos())
			}
			a.markSidebar()
		})
	case "workspace.updated":
		var deletedIDs []string
		if p, ok := ev.Payload.(map[string]any); ok {
			if ids, ok := p["deleted_thread_ids"].([]string); ok {
				deletedIDs = slices.Clone(ids)
			} else if id, ok := p["deleted_thread_id"].(string); ok && id != "" {
				deletedIDs = []string{id}
			}
		}
		a.postOnUI(func() {
			if len(deletedIDs) > 0 {
				a.removeThreadsFromEngine(deletedIDs)
			}
			a.markSidebar()
			a.markTabs()
			a.markChat()
		})
	case "settings.updated":
		a.postOnUI(func() {
			if eng := a.Engine; eng != nil {
				if hs, err := eng.HostSettings(context.Background()); err == nil {
					a.applyHostSettingsFromEngine(hs)
				}
			}
			a.markSettings()
		})
	case "thread.created":
		if th, ok := ev.Payload.(core.Thread); ok {
			a.postOnUI(func() {
				if a.syncThreadFromEngine(th.ID) && a.ActiveThreadID == "" {
					a.selectThread(th.ID)
				}
				a.markSidebar()
				a.markTabs()
				a.markChat()
			})
			return
		}
		a.postOnUI(func() {
			a.markSidebar()
			a.markChat()
		})
	case "approval.requested":
		if ap, ok := ev.Payload.(core.Approval); ok {
			a.postOnUI(func() {
				th := a.threadByID(ap.ThreadID)
				a.syncThreadFromEngine(ap.ThreadID)
				th = a.threadByID(ap.ThreadID)
				if th != nil && !th.IsDemo {
					projectCoreApprovalRequested(th, ap)
					th.touchActivity()
					a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.hookWaiting", map[string]any{"title": th.displayTitle()})
					if a.NotifyApproval {
						approvalID := ap.HookApprovalID
						if approvalID == "" {
							approvalID = ap.ID
						}
						a.notifyThreadApproval(th, approvalID, ap.Command, "", nil)
					}
				}
				a.markChat()
				a.markSidebar()
			})
			return
		}
		a.postOnUI(func() {
			a.markChat()
			a.markSidebar()
		})
	case "approval.resolved":
		if ap, ok := ev.Payload.(core.Approval); ok {
			a.postOnUI(func() {
				a.syncThreadFromEngine(ap.ThreadID)
				if th := a.threadByID(ap.ThreadID); th != nil && !th.IsDemo {
					projectCoreApprovalState(th, ap)
				}
				a.markChat()
				a.markSidebar()
			})
			return
		}
		a.postOnUI(func() {
			a.markChat()
			a.markSidebar()
		})
	case "question.resolved":
		tid := engineEventThreadID(ev.Payload)
		a.postOnUI(func() {
			if tid != "" {
				a.syncThreadFromEngine(tid)
				if th := a.threadByID(tid); th != nil && !th.IsDemo {
					a.markLegacyEngineQuestionsResolved(th)
					th.refreshRequestStatus()
				}
			}
			a.markChat()
			a.markSidebar()
		})
	case "question.updated":
		tid := engineEventThreadID(ev.Payload)
		a.postOnUI(func() {
			if tid != "" {
				a.syncThreadFromEngine(tid)
				a.notifyPendingEngineQuestions(tid)
			}
			a.markChat()
			a.markSidebar()
		})
	case "thread.updated", "thread.status", "thread.finished", "thread.deleted", "thread.error", "thread.queue",
		"message.added", "message.created", "message.delta", "message.thinking", "message.plan",
		"tool.started", "tool.updated", "tool.finished":
		tid := engineEventThreadID(ev.Payload)
		a.postOnUI(func() {
			if tid != "" {
				a.syncThreadFromEngine(tid)
				if ev.Kind == "thread.finished" {
					a.notifyPendingEngineQuestions(tid)
				}
			}
			a.markChat()
			a.markSidebar()
		})
	case "diff.updated", "pr.updated":
		a.postOnUI(func() {
			a.markDiff()
			a.markSidebar()
		})
	}
}

func (a *App) prepareEngineTurn(ctx context.Context, threadID string, req *agent.RunRequest) func() {
	if a == nil || req == nil {
		return nil
	}
	var (
		terminalDone  <-chan struct{}
		wtPath        string
		baseBranch    string
		hasGitDiffs   bool
		isMultiRepo   bool
		multiSubRepos []string
		isDemo        bool
		startedAt     = time.Now()
		prompt        = req.Prompt
	)
	// Prefer the canonical raw user prompt so hidden handoff context never
	// leaks into the desktop terminal log.
	if eng := a.Engine; eng != nil {
		if canonical, err := eng.ThreadByID(threadID); err == nil {
			for i := len(canonical.Messages) - 1; i >= 0; i-- {
				if m := canonical.Messages[i]; m.Role == "user" && strings.TrimSpace(m.Text) != "" {
					prompt = m.Text
					break
				}
			}
		}
	}
	_ = a.runOnUISync(ctx, true, func() {
		th := a.threadByID(threadID)
		if th == nil {
			return
		}
		isDemo = th.IsDemo
		cacheGeneration := th.cacheGeneration
		terminalDone = th.closeAgentTUI()
		th.AgentTermCmd = ""
		th.AgentTermErr = ""
		th.cancelPendingTUISync()
		th.StartedAt = startedAt
		th.lastActivity = startedAt
		th.resumeOnQuota = false
		logPrompt := prompt
		if logPrompt == "" {
			for i := len(th.Messages) - 1; i >= 0; i-- {
				if m := th.Messages[i]; m != nil && m.IsUser && strings.TrimSpace(m.Text) != "" {
					logPrompt = m.Text
					break
				}
			}
		}
		th.pendingGoal = th.goalControlKey(logPrompt)
		wtPath = a.effectiveWorkDir(th)
		baseBranch = th.BaseBranch
		hasGitDiffs = a.threadHasGitDiffs(th)
		isMultiRepo, multiSubRepos = a.threadMultiSubRepos(th)
		th.TerminalLogs = append(th.TerminalLogs, fmt.Sprintf("$ %s %q", agent.BinaryName(req.Provider), logPrompt))
		// Only TUI close rotates the warm-worker generation; expose that side
		// effect to the Engine before it rebuilds the outgoing request.
		if th.cacheGeneration != cacheGeneration {
			if eng := a.Engine; eng != nil && !th.IsDemo {
				eng.SetThreadCacheGeneration(threadID, th.cacheGeneration)
			}
		}
	})
	if terminalDone != nil {
		select {
		case <-terminalDone:
		case <-ctx.Done():
			return nil
		}
	}
	baseline := turnDiffBaseline{StartedAt: startedAt}
	if !isDemo && hasGitDiffs && wtPath != "" {
		if acquireDiffWorker(ctx) == nil {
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
			releaseDiffWorker()
		}
	}
	return func() {
		if isDemo || !hasGitDiffs {
			return
		}
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				var msg *Message
				if n := len(th.Messages); n > 0 {
					msg = th.Messages[n-1]
				}
				a.refreshThreadDiffsWithBaselineAsync(th, msg, baseline, false)
			}
		})
	}
}

func (a *App) onEngineAgentEvent(threadID, messageID string, ev agent.Event) {
	if a == nil {
		return
	}
	switch ev.Kind {
	case agent.EventLog:
		line := strings.TrimSpace(ev.Text)
		if line == "" {
			return
		}
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				th.appendTerminalLog(line)
				a.markChat()
			}
		})
	case agent.EventBackgroundTasks:
		tasks := slices.Clone(ev.Tasks)
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				th.tasks = tasks
				a.engineContinueQueuedTasks(th)
				a.markChat()
			}
		})
	case agent.EventSession:
		sessionID := strings.TrimSpace(ev.SessionID)
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				a.syncThreadFromEngine(threadID)
				if sessionID != "" {
					th.SessionID = sessionID
				}
				bumpSig(th.terminalRev)
				bumpSig(th.sessionRev)
				a.markChat()
			}
		})
	case agent.EventTurnCompleted:
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				if msg := threadMessageByID(th, messageID); msg != nil {
					msg.completeActivity()
				}
				a.invalidateLocalImageChecks()
				a.engineContinueQueuedTasks(th)
				a.markChat()
			}
		})
	case agent.EventError:
		errText := strings.TrimSpace(ev.Err)
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				msg := threadMessageByID(th, messageID)
				if msg == nil && len(th.Messages) > 0 {
					msg = th.Messages[len(th.Messages)-1]
				}
				if msg != nil {
					if ev.Outcome == agent.TurnInterrupted {
						if msg.outcome == "" {
							msg.outcome = agent.TurnInterrupted
						}
					} else {
						msg.outcome = agent.TurnFailed
					}
					if errText != "" {
						msg.lastError = errText
						th.appendTerminalLog("✕ " + errText)
						a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": errText})
					}
				}
				a.markChat()
			}
		})
	case agent.EventDone:
		outcome := ev.Outcome
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				if msg := threadMessageByID(th, messageID); msg != nil {
					if msg.outcome == "" {
						msg.outcome = outcome
					}
				}
				a.markChat()
			}
		})
	case agent.EventApproval:
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				th.touchActivity()
				a.markChat()
			}
		})
	case agent.EventQuestions:
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				th.touchActivity()
				a.markChat()
			}
		})
	}
}

func (a *App) notifyPendingEngineQuestions(threadID string) {
	th := a.threadByID(threadID)
	if th == nil || th.IsDemo || len(th.Messages) == 0 {
		return
	}
	msg := th.Messages[len(th.Messages)-1]
	for _, card := range msg.questionCards() {
		if card == nil || card.engineQuestionID == "" || card.notified || card.Submitted || card.Skipped {
			continue
		}
		if !card.ReplyAsMessage && !(msg.ThinkingLive && th.Status == StatusWaiting || strings.HasSuffix(card.engineQuestionID, "-text")) {
			continue
		}
		if card.ReplyAsMessage || card.blocking(msg) || strings.HasSuffix(card.engineQuestionID, "-text") {
			card.notified = true
			a.notifyThreadQuestion(th, msg, card)
			break
		}
	}
}

// markLegacyEngineQuestionsResolved handles UI-built question cards that were
// mirrored into Engine before the first Engine projection assigned IDs.
func (a *App) markLegacyEngineQuestionsResolved(th *Thread) {
	if a == nil || th == nil || a.Engine == nil {
		return
	}
	canonical, err := a.Engine.ThreadByID(th.ID)
	if err != nil {
		return
	}
	pending := make(map[string]bool)
	for _, m := range canonical.Messages {
		for _, q := range m.Questions {
			pending[q.ID] = true
		}
	}
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		for _, card := range m.questionCards() {
			if card == nil || card.engineQuestionID != "" || card.Submitted || card.Skipped {
				continue
			}
			if !pending[questionCardID(m, card)] && !pending[card.QuestionID] {
				if card.ReplyAsMessage || card.Responder != nil && !card.Responder.Pending() {
					card.Submitted = true
				}
			}
		}
	}
}

func threadMessageByID(th *Thread, messageID string) *Message {
	if th == nil || messageID == "" {
		return nil
	}
	for _, msg := range th.Messages {
		if msg != nil && msg.ID == messageID {
			return msg
		}
	}
	return nil
}

func (a *App) onEngineTurnStart(threadID, _ string, req agent.RunRequest) {
	if a == nil {
		return
	}
	a.postOnUI(func() {
		a.syncThreadFromEngine(threadID)
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		// TUI tray sync: the tray was closed before the turn by BeforeTurn;
		// keep stale command/error sidecars and running status aligned.
		th.AgentTermCmd = ""
		th.AgentTermErr = ""
		if th.StartedAt.IsZero() {
			th.StartedAt = time.Now()
		}
		th.touchActivity()
		if th.pendingGoal == "" {
			th.pendingGoal = th.goalControlKey(req.Prompt)
		}
		a.markChat()
		a.markSidebar()
	})
}

func (a *App) onEngineTurnFinish(threadID, messageID string, outcome agent.TurnOutcome) {
	if a == nil {
		return
	}
	a.postOnUI(func() {
		if th := a.threadByID(threadID); th != nil && !th.IsDemo {
			th.finishGoalTurn()
		}
		a.syncThreadFromEngine(threadID)
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		msg := threadMessageByID(th, messageID)
		if msg == nil && len(th.Messages) > 0 {
			msg = th.Messages[len(th.Messages)-1]
		}
		if msg != nil {
			if outcome != "" {
				msg.outcome = outcome
			}
			msg.finishStream()
			if !th.StartedAt.IsZero() && msg.WorkDuration == "" {
				sec := max(1, int(time.Since(th.StartedAt).Seconds()))
				if sec >= 60 {
					msg.WorkDuration = fmt.Sprintf("%dm %ds", sec/60, sec%60)
				} else {
					msg.WorkDuration = fmt.Sprintf("%ds", sec)
				}
			}
			if msg.outcome != agent.TurnFailed {
				msg.handoff = nil
			}
			if len(msg.PlanSteps) > 0 {
				allDone := true
				for _, st := range msg.PlanSteps {
					if st.Status != "done" && st.Status != "skipped" {
						allDone = false
						break
					}
				}
				if allDone {
					msg.PlanOpen = false
				}
			}
		}
		locale := a.currentLocaleTag()
		switch outcome {
		case agent.TurnCancelled:
			th.appendTerminalLog("■ " + i18n.T(locale, "reply.turnCancelled"))
		case agent.TurnFailed:
			th.appendTerminalLog("✕ " + i18n.T(locale, "reply.turnFailed"))
		case agent.TurnInterrupted:
			th.appendTerminalLog("■ " + i18n.T(locale, "reply.turnInterrupted"))
		default:
			th.appendTerminalLog("✓ " + i18n.Tf(locale, "toast.agentFinished", map[string]any{
				"model": th.ModelLabel, "title": th.displayTitle(),
			}))
		}
		switch outcome {
		case agent.TurnCancelled:
		case agent.TurnFailed:
			if a.NotifyComplete {
				a.notifyThreadFailed(th, latestAssistantMessage(th), msgLastError(msg))
			}
		case agent.TurnInterrupted:
			if a.NotifyComplete {
				a.notifyThreadInterrupted(th, latestAssistantMessage(th), "")
			}
		default:
			questionPending := false
			for _, card := range msgQuestionCards(msg) {
				if card != nil && card.engineQuestionID != "" && !card.Submitted && !card.Skipped &&
					(strings.HasSuffix(card.engineQuestionID, "-text") || card.ReplyAsMessage) {
					questionPending = true
					break
				}
			}
			if a.NotifyComplete && !questionPending {
				a.notifyThreadCompleted(th, latestAssistantMessage(th))
			}
		}
		a.notifyPendingEngineQuestions(threadID)
		a.markChat()
		a.markSidebar()
	})
}

func msgLastError(msg *Message) string {
	if msg == nil {
		return ""
	}
	return msg.lastError
}

func msgQuestionCards(msg *Message) []*QuestionCardState {
	if msg == nil {
		return nil
	}
	return msg.questionCards()
}

func (a *App) onEnginePlan(threadID, messageID string, steps []core.PlanStep) {
	if a == nil {
		return
	}
	plan := make([]PlanStep, len(steps))
	for i, step := range steps {
		plan[i] = PlanStep{Title: step.Title, Status: step.Status}
	}
	a.postOnUI(func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		msg := threadMessageByID(th, messageID)
		if msg == nil {
			a.syncThreadFromEngine(threadID)
			th = a.threadByID(threadID)
			if th == nil || th.IsDemo {
				return
			}
			msg = threadMessageByID(th, messageID)
		}
		if msg != nil {
			if len(plan) > 0 && !msg.planSeen {
				msg.PlanOpen = true
			}
			if len(plan) > 0 {
				msg.planSeen = true
			}
			msg.PlanSteps = slices.Clone(plan)
		}
		a.markChat()
	})
}

func (a *App) onEngineBackgroundTasks(threadID string, tasks []agent.BackgroundTask) {
	if a == nil {
		return
	}
	next := slices.Clone(tasks)
	a.postOnUI(func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		th.tasks = slices.Clone(next)
		a.engineContinueQueuedTasks(th)
		a.markChat()
		a.markSidebar()
	})
}

func (a *App) onEngineGoal(threadID, _ string, goal *agent.Goal, errText string) {
	if a == nil {
		return
	}
	var next *agent.Goal
	if goal != nil {
		g := *goal
		next = &g
	}
	a.postOnUI(func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		prev := th.goal
		a.syncThreadFromEngine(threadID)
		th = a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		same := prev != nil && next != nil && prev.ID == next.ID && prev.Objective == next.Objective
		th.goalAt = time.Now()
		th.goalUnsupported = errText != ""
		if !same {
			th.pendingGoal = ""
			th.resumeOnQuota = false
		}
		bumpSig(th.goalRev)
		a.markChat()
		a.markSidebar()
	})
}

func (a *App) onEngineToolFinished(threadID, messageID string, tool core.ToolCall) {
	if a == nil {
		return
	}
	command, output, meta, failed := tool.Command, tool.Output, tool.DurationText, tool.Failed
	a.postOnUI(func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		msg := threadMessageByID(th, messageID)
		if msg == nil {
			a.syncThreadFromEngine(threadID)
			th = a.threadByID(threadID)
			if th == nil || th.IsDemo {
				return
			}
			msg = threadMessageByID(th, messageID)
		}
		if msg == nil || failed || meta == "denied" || meta == "stopped" {
			return
		}
		if pr := extractCreatedPR(command, output); pr != nil {
			msg.CreatedPR = pr
			if a.canSyncSignals() {
				bumpSig(th.sessionRev)
			}
			a.watchCI(th, msg, pr, "", "")
		} else if r := a.repoByID(th.RepoID); r != nil {
			if branch, oid := pushedBranch(command, output, r.RemoteSlug); branch != "" {
				a.watchCI(th, msg, nil, branch, oid)
			}
		}
	})
}

func (a *App) handleEngineHookFallback(ev agent.HookEvent) bool {
	if a == nil {
		return false
	}
	a.handleHookEvent(ev)
	return true
}

func (a *App) steerQueuedMessageForEngine(ctx context.Context, threadID, messageID string) bool {
	if a == nil {
		return false
	}
	var steered bool
	err := a.runOnUISync(ctx, true, func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		idx := slices.IndexFunc(th.Queue, func(msg QueuedMessage) bool { return msg.ID == messageID })
		if idx < 0 {
			return
		}
		steered = a.steerQueuedMessage(nil, nil, th, idx)
		if steered && a.Engine != nil {
			a.Engine.SyncThreadMessages(threadID, convertDesktopMessagesWithQuestions(th))
		}
	})
	return err == nil && steered
}

func (a *App) onEngineDiffChanges(threadID string, changes []git.FileChange) {
	if a == nil {
		return
	}
	uiFiles := buildDiffFiles(changes)
	_ = a.runOnUISync(context.Background(), true, func() {
		if th := a.threadByID(threadID); th != nil && !th.IsDemo {
			th.Files = uiFiles
			a.markSidebar()
			a.markDiff()
		}
	})
}

func throttleDiffWorkerForEngine(ctx context.Context) (func(), error) {
	if err := acquireDiffWorker(ctx); err != nil {
		return nil, err
	}
	return releaseDiffWorker, nil
}
