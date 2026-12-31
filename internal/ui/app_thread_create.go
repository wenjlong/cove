package coveui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"cove/internal/agent"
	"cove/internal/core"
)

type existingWorktreeOption struct {
	RepoID       string
	Branch       string
	ShortBranch  string
	BaseBranch   string
	WorktreePath string
}

// worktreeDisplayName resolves the human-readable label for a worktree or main
// repo checkout: custom user rename > short Git/jj branch > directory basename
// (for detached linked worktrees) > repository name.
func (a *App) worktreeDisplayName(repo Repo, th *Thread) string {
	if th == nil {
		return repo.Name
	}
	key := worktreeGroupKey(th)
	if name := strings.TrimSpace(a.worktreeName(key)); name != "" {
		return name
	}
	if short := strings.TrimSpace(th.shortBranch()); short != "" {
		return short
	}
	if !th.isMainRepo() && th.WorktreePath != "" {
		return filepath.Base(filepath.Clean(th.WorktreePath))
	}
	return repo.Name
}

// existingWorktreeTargetLabel resolves the display label for a blank tab's
// selected existing worktree, falling back to custom rename or directory
// basename when the target checkout is on a detached HEAD (empty TargetBranch).
func (a *App) existingWorktreeTargetLabel(tab *ChatTab) string {
	if tab == nil || (tab.TargetWorktreePath == "" && tab.TargetBranch == "") {
		return ""
	}
	key := normalizeWorktreeKey(tab.TargetRepoID, tab.TargetWorktreePath, tab.TargetBranch)
	if name := strings.TrimSpace(a.worktreeName(key)); name != "" {
		return name
	}
	if short := strings.TrimSpace(shortBranchName(tab.TargetBranch)); short != "" {
		return short
	}
	if tab.TargetWorktreePath != "" {
		return filepath.Base(filepath.Clean(tab.TargetWorktreePath))
	}
	return ""
}

func (a *App) existingWorktreesForRepo(repoID string) []existingWorktreeOption {
	if repoID == "" {
		return nil
	}
	var repo Repo
	if r := a.repoByID(repoID); r != nil {
		repo = *r
	}
	seen := map[string]bool{}
	var out []existingWorktreeOption
	for _, th := range a.threads() {
		if th.RepoID != repoID || !th.isWorktree() || !th.hasWorkspaceDir() {
			continue
		}
		key := normalizeWorktreeKey(repoID, th.WorktreePath, th.Branch)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, existingWorktreeOption{
			RepoID:       repoID,
			Branch:       th.Branch,
			ShortBranch:  a.worktreeDisplayName(repo, th),
			BaseBranch:   th.BaseBranch,
			WorktreePath: th.WorktreePath,
		})
	}
	return out
}

func (a *App) syncExistingWorktreeTarget(tab *ChatTab, repo Repo) {
	if tab == nil {
		return
	}
	opts := a.existingWorktreesForRepo(repo.ID)
	if len(opts) == 0 {
		tab.clearWorktreeTarget()
		return
	}
	if tab.TargetWorktreePath != "" && tab.TargetRepoID == repo.ID {
		curKey := normalizeWorktreeKey(repo.ID, tab.TargetWorktreePath, tab.TargetBranch)
		for _, o := range opts {
			if normalizeWorktreeKey(o.RepoID, o.WorktreePath, o.Branch) == curKey {
				return
			}
		}
	}
	first := opts[0]
	tab.TargetRepoID = first.RepoID
	tab.TargetBranch = first.Branch
	tab.TargetBaseBranch = first.BaseBranch
	tab.TargetWorktreePath = first.WorktreePath
}

func (a *App) hasOnlyDemoRepos() bool {
	repos := a.repos()
	if len(repos) == 0 {
		return false
	}
	for _, r := range repos {
		if a.engineBackedRepo(r) {
			return false
		}
	}
	return true
}

// newEngineThreadSpec holds the workspace-specific fields for a new thread
// whose initial turn runs on *core.Engine.
type newEngineThreadSpec struct {
	ID           string
	RepoID       string
	Title        string
	Branch       string
	BaseBranch   string
	WorktreePath string
	Workspace    WorkspaceMode
	Provider     Provider
	ModelID      string
	Effort       string
	ServiceTier  string
	ModelLabel   string
	Mode         agent.PermissionMode
	RefreshDiffs bool
}

func (a *App) openEngineNewThread(tab *ChatTab, spec newEngineThreadSpec, msg QueuedMessage) *Thread {
	th := &Thread{
		ID:           spec.ID,
		RepoID:       spec.RepoID,
		Title:        spec.Title,
		Branch:       spec.Branch,
		BaseBranch:   spec.BaseBranch,
		WorktreePath: spec.WorktreePath,
		Workspace:    spec.Workspace,
		Provider:     spec.Provider,
		ModelID:      spec.ModelID,
		Effort:       spec.Effort,
		ServiceTier:  spec.ServiceTier,
		ModelLabel:   spec.ModelLabel,
		Mode:         spec.Mode,
		Status:       StatusRunning,
		Elapsed:      "0m 00s",
	}
	tab.bindThread(th)
	a.publishNewThread(th, threadCreationInput{
		ID:             spec.ID,
		RepoID:         spec.RepoID,
		Title:          spec.Title,
		Branch:         spec.Branch,
		BaseBranch:     spec.BaseBranch,
		WorktreePath:   spec.WorktreePath,
		Workspace:      string(spec.Workspace),
		Provider:       string(spec.Provider),
		ModelID:        spec.ModelID,
		ModelLabel:     spec.ModelLabel,
		Effort:         spec.Effort,
		ServiceTier:    spec.ServiceTier,
		PermissionMode: string(spec.Mode),
		Status:         "ready",
	})
	tab.NewPrompt = ""
	tab.Attachments = nil
	tab.clearWorktreeTarget()
	tab.ForceScrollBottom = true
	a.ActiveThreadID = th.ID
	a.ActiveFileIdx = 0
	a.startEngineNewThreadTurn(tab, th, msg)
	if spec.RefreshDiffs {
		a.refreshThreadDiffsAsync(th, nil, false)
	}
	return th
}

func (a *App) createThreadInTab(pane *ChatPane, tab *ChatTab) {
	prompt := strings.TrimSpace(tab.NewPrompt)
	atts := cloneAttachments(tab.Attachments)
	if prompt == "" && len(atts) == 0 {
		a.toast(a.t("toast.emptyPrompt"))
		return
	}
	model := a.syncBlankAgent(tab)
	if a.isGoalCommandForProvider(model.Provider, a.newTabCommandWorkDir(tab), prompt) && len(atts) > 0 {
		a.toast(a.t("goal.textOnly"))
		return
	}
	if model.Provider == "" {
		a.toast(a.agentUnavailableLabel(""))
		return
	}
	a.focusPane(pane)

	effectiveMode := tab.NewSessionMode
	repos := a.repos()
	if len(repos) == 0 {
		effectiveMode = NewSessionQuick
	} else if tab.TargetWorktreePath != "" && effectiveMode == NewSessionWorktree {
		effectiveMode = NewSessionExistingWorktree
	}

	titleSrc := prompt
	if titleSrc == "" && len(atts) > 0 {
		titleSrc = atts[0].Name
	}
	title := promptTitle(titleSrc)

	id := a.nextID("th")
	modelID := strings.TrimSpace(tab.NewModelID)
	if modelID == "" {
		modelID = a.defaultModelIDFor(model.Provider)
	}
	effort := strings.TrimSpace(tab.NewEffort)
	if effort == "" {
		effort = a.defaultEffortFor(model.Provider)
	}
	displayLabel := a.composerModelLabel(model.Provider, modelID, effort, false)
	mode := agent.NormalizePermissionMode(agent.Provider(model.Provider), tab.NewMode)

	// Case 0: Lightweight conversation without a repository or Git worktree.
	if effectiveMode == NewSessionQuick {
		useEngine := a.Runner != nil || a.usingBackgroundClient()
		persistSelection := useEngine || !a.hasOnlyDemoRepos()
		a.rememberModelSelection(model.Provider, modelID, effort, persistSelection)
		a.rememberModeSelection(model.Provider, mode, persistSelection)
		if useEngine {
			a.openEngineNewThread(tab, newEngineThreadSpec{
				ID:          id,
				Title:       title,
				Workspace:   WorkspaceQuick,
				Provider:    model.Provider,
				ModelID:     modelID,
				Effort:      effort,
				ServiceTier: tab.NewServiceTier,
				ModelLabel:  displayLabel,
				Mode:        mode,
			}, QueuedMessage{Text: prompt, Attachments: atts})
			return
		}
		replyID := a.nextID("msg-a")
		userID := a.nextID("msg-u")
		replyText := a.tf("reply.startedQuickChat", map[string]any{
			"model": displayLabel,
		})
		reply := &Message{
			ID:   replyID,
			Text: replyText,
		}
		th := &Thread{
			ID:          id,
			Title:       title,
			Workspace:   WorkspaceQuick,
			Provider:    model.Provider,
			ModelID:     modelID,
			Effort:      effort,
			ServiceTier: tab.NewServiceTier,
			ModelLabel:  displayLabel,
			Mode:        mode,
			Status:      StatusReady,
			Elapsed:     "0m 00s",
			Messages: []*Message{
				{ID: userID, IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		tab.bindThread(th)
		a.publishNewThread(th, threadCreationInput{
			ID:             id,
			Title:          title,
			Workspace:      string(WorkspaceQuick),
			Provider:       string(model.Provider),
			ModelID:        modelID,
			ModelLabel:     displayLabel,
			Effort:         effort,
			ServiceTier:    tab.NewServiceTier,
			PermissionMode: string(mode),
			Status:         "ready",
			Messages:       previewCreationMessages(userID, prompt, atts, replyID, replyText, false),
		})
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if persistSelection && a.engineBackedThread(th) {
			a.savePreferences()
		}
		return
	}

	if len(repos) == 0 {
		a.toast(a.t("sidebar.addRepoTitle"))
		return
	}
	repo, _ := a.repoForTab(tab)
	engineRepo := a.engineBackedRepo(repo)
	engineReady := a.Runner != nil || a.usingBackgroundClient()
	if repo.NonGit {
		// Non-Git and multi-repo parent folders always launch directly in the folder.
		effectiveMode = NewSessionMainRepo
	}
	bases := a.repoBranches(repo)
	base := ""
	if len(bases) > 0 {
		base = bases[tab.NewBranchIdx%len(bases)]
	}
	slug := a.branchSlugForPrompt(titleSrc)
	branch := "task/" + slug
	if !repo.NonGit {
		a.rememberRepoBranch(repo, base)
	}
	a.rememberModelSelection(model.Provider, modelID, effort, engineRepo)
	a.rememberModeSelection(model.Provider, mode, engineRepo)

	// Case 1: Main repository checkout or local folder directory (no new `git worktree add`).
	if effectiveMode == NewSessionMainRepo {
		mainBranch := ""
		mainBase := ""
		if !repo.NonGit {
			mainBranch = repo.mainDirBranch()
			mainBase = repo.BaseBranch
			if mainBase == "" {
				mainBase = base
			}
		}
		if engineRepo && engineReady {
			a.openEngineNewThread(tab, newEngineThreadSpec{
				ID:           id,
				RepoID:       repo.ID,
				Title:        title,
				Branch:       mainBranch,
				BaseBranch:   mainBase,
				WorktreePath: repo.Path,
				Workspace:    WorkspaceMainRepo,
				Provider:     model.Provider,
				ModelID:      modelID,
				Effort:       effort,
				ServiceTier:  tab.NewServiceTier,
				ModelLabel:   displayLabel,
				Mode:         mode,
				RefreshDiffs: true,
			}, QueuedMessage{Text: prompt, Attachments: atts})
			return
		}
		replyID := a.nextID("msg-a")
		userID := a.nextID("msg-u")
		replyText := a.tf("reply.openedInMainRepo", map[string]any{
			"repo":   repo.Name,
			"branch": mainBranch,
			"model":  displayLabel,
		})
		if repo.NonGit || mainBranch == "" {
			replyText = a.tf("reply.openedInFolder", map[string]any{
				"folder": repo.Name,
				"model":  displayLabel,
			})
		}
		reply := &Message{
			ID:   replyID,
			Text: replyText,
		}
		th := &Thread{
			ID:           id,
			RepoID:       repo.ID,
			Title:        title,
			Branch:       mainBranch,
			BaseBranch:   mainBase,
			WorktreePath: repo.Path,
			Workspace:    WorkspaceMainRepo,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusReady,
			Elapsed:      "0m 00s",
			Messages: []*Message{
				{ID: userID, IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		tab.bindThread(th)
		a.publishNewThread(th, threadCreationInput{
			ID:             id,
			RepoID:         repo.ID,
			Title:          title,
			Branch:         mainBranch,
			BaseBranch:     mainBase,
			WorktreePath:   repo.Path,
			Workspace:      string(WorkspaceMainRepo),
			Provider:       string(model.Provider),
			ModelID:        modelID,
			ModelLabel:     displayLabel,
			Effort:         effort,
			ServiceTier:    tab.NewServiceTier,
			PermissionMode: string(mode),
			Status:         "ready",
			Messages:       previewCreationMessages(userID, prompt, atts, replyID, replyText, false),
		})
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if engineRepo {
			a.savePreferences()
		}
		return
	}

	// Case 2: Existing linked worktree (chosen from canvas or sidebar "+" button).
	if effectiveMode == NewSessionExistingWorktree {
		if tab.TargetWorktreePath == "" {
			a.syncExistingWorktreeTarget(tab, repo)
		}
		if tab.TargetWorktreePath == "" {
			a.toast(a.t("toast.noExistingWorktree"))
			return
		}
		targetRepoID := tab.TargetRepoID
		if targetRepoID == "" {
			targetRepoID = repo.ID
		}
		// Preserve an empty branch when attaching to a detached-HEAD worktree so
		// we do not invent a fake branch name that diverges from the checkout.
		targetBranch := tab.TargetBranch
		targetBase := tab.TargetBaseBranch
		if targetBase == "" {
			targetBase = base
		}
		engineTarget := a.engineBackedRepoID(targetRepoID)
		if engineTarget && engineReady {
			a.openEngineNewThread(tab, newEngineThreadSpec{
				ID:           id,
				RepoID:       targetRepoID,
				Title:        title,
				Branch:       targetBranch,
				BaseBranch:   targetBase,
				WorktreePath: tab.TargetWorktreePath,
				Workspace:    WorkspaceWorktree,
				Provider:     model.Provider,
				ModelID:      modelID,
				Effort:       effort,
				ServiceTier:  tab.NewServiceTier,
				ModelLabel:   displayLabel,
				Mode:         mode,
				RefreshDiffs: true,
			}, QueuedMessage{Text: prompt, Attachments: atts})
			return
		}
		replyID := a.nextID("msg-a")
		userID := a.nextID("msg-u")
		replyText := a.tf("reply.openedInWorktree", map[string]any{
			"branch": targetBranch,
			"model":  displayLabel,
		})
		reply := &Message{
			ID:   replyID,
			Text: replyText,
		}
		th := &Thread{
			ID:           id,
			RepoID:       targetRepoID,
			Title:        title,
			Branch:       targetBranch,
			BaseBranch:   targetBase,
			WorktreePath: tab.TargetWorktreePath,
			Workspace:    WorkspaceWorktree,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusReady,
			Elapsed:      "0m 00s",
			Messages: []*Message{
				{ID: userID, IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		tab.bindThread(th)
		a.publishNewThread(th, threadCreationInput{
			ID:             id,
			RepoID:         targetRepoID,
			Title:          title,
			Branch:         targetBranch,
			BaseBranch:     targetBase,
			WorktreePath:   tab.TargetWorktreePath,
			Workspace:      string(WorkspaceWorktree),
			Provider:       string(model.Provider),
			ModelID:        modelID,
			ModelLabel:     displayLabel,
			Effort:         effort,
			ServiceTier:    tab.NewServiceTier,
			PermissionMode: string(mode),
			Status:         "ready",
			Messages:       previewCreationMessages(userID, prompt, atts, replyID, replyText, false),
		})
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if engineTarget {
			a.savePreferences()
		}
		return
	}

	a.rememberRepoBranch(repo, base)

	// Case 3: New isolated Git worktree.
	if engineRepo && engineReady {
		wt := a.computeWorktreePath(repo, slug)
		replyID := a.nextID("msg-a")
		userID := a.nextID("msg-u")
		reply := &Message{
			ID:           replyID,
			ThinkingLive: true,
		}
		th := &Thread{
			ID:           id,
			RepoID:       repo.ID,
			Title:        title,
			Branch:       branch,
			BaseBranch:   base,
			WorktreePath: wt,
			Workspace:    WorkspaceWorktree,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			Messages: []*Message{
				{ID: userID, IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		tab.bindThread(th)
		a.publishNewThread(th, threadCreationInput{
			ID:             id,
			RepoID:         repo.ID,
			Title:          title,
			Branch:         branch,
			BaseBranch:     base,
			WorktreePath:   wt,
			Workspace:      string(WorkspaceWorktree),
			Provider:       string(model.Provider),
			ModelID:        modelID,
			ModelLabel:     displayLabel,
			Effort:         effort,
			ServiceTier:    tab.NewServiceTier,
			PermissionMode: string(mode),
			Status:         "ready",
			Messages:       previewCreationMessages(userID, prompt, atts, replyID, "", true),
		})
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		a.startRealWorktreeAndEngineTurn(repo, th, reply, QueuedMessage{Text: prompt, Attachments: atts})
		return
	}

	wt := repo.Path + "/.worktrees/" + slug
	if engineRepo {
		wt = a.computeWorktreePath(repo, slug)
	}
	draft := fmt.Sprintf("package %s\n\nimport \"context\"\n\n// Draft scaffold generated by %s.\nfunc Execute(ctx context.Context) error {\n\treturn nil\n}\n", sanitizePkg(slug), model.CLI)
	replyID := a.nextID("msg-a")
	userID := a.nextID("msg-u")
	replyText := a.tf("reply.startedWorktree", map[string]any{
		"repo":   repo.Name,
		"branch": branch,
		"model":  model.Label,
	})
	diffFile := newDiffFile("handler.go", "internal/"+slug+"/handler.go", "A", "", draft)
	th := &Thread{
		ID:           id,
		RepoID:       repo.ID,
		Title:        title,
		Branch:       branch,
		BaseBranch:   base,
		WorktreePath: wt,
		Workspace:    WorkspaceWorktree,
		Provider:     model.Provider,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  tab.NewServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusRunning,
		Elapsed:      "0m 02s",
		Files: []*DiffFile{
			diffFile,
		},
		Messages: []*Message{
			{ID: userID, IsUser: true, Text: prompt, Attachments: atts},
			{
				ID:           replyID,
				ThinkingLive: true,
				Text:         replyText,
				Tools: &ToolCallGroup{
					ID:    a.nextID("tg"),
					Label: "Using 1 tool",
					Open:  true,
					Items: []*ToolCallItem{
						{
							ID:      a.nextID("tc"),
							Kind:    "search",
							Label:   "Scanning " + repo.Name + " worktree",
							Meta:    "running",
							Running: true,
							Detail:  fmt.Sprintf("git worktree add -b %s %s origin/%s", branch, wt, base),
						},
					},
				},
			},
		},
		TerminalLogs: []string{
			fmt.Sprintf("[worktree] git worktree add -b %s %s origin/%s", branch, wt, base),
			fmt.Sprintf("$ %s %q", model.CLI, prompt),
		},
	}

	tab.bindThread(th)
	a.publishNewThread(th, threadCreationInput{
		ID:             id,
		RepoID:         repo.ID,
		Title:          title,
		Branch:         branch,
		BaseBranch:     base,
		WorktreePath:   wt,
		Workspace:      string(WorkspaceWorktree),
		Provider:       string(model.Provider),
		ModelID:        modelID,
		ModelLabel:     displayLabel,
		Effort:         effort,
		ServiceTier:    tab.NewServiceTier,
		PermissionMode: string(mode),
		Status:         "ready",
		Diffs: []core.DiffFile{{
			ID: diffFile.Path, Name: diffFile.Name, Path: diffFile.Path, ChangeKind: diffFile.ChangeKind,
			Added: diffFile.Added, Deleted: diffFile.Deleted,
		}},
		Messages: previewCreationMessages(userID, prompt, atts, replyID, replyText, true),
	})
	tab.NewPrompt = ""
	tab.Attachments = nil
	tab.ForceScrollBottom = true
	a.ActiveThreadID = th.ID
	a.ActiveFileIdx = 0
	if engineRepo {
		a.savePreferences()
	}
}

func (a *App) simulateBackgroundHook() {
	c := a.uiCtx
	var target *Thread
	for _, t := range a.threads() {
		if t.ID != a.ActiveThreadID {
			target = t
			break
		}
	}
	if target == nil {
		target = a.activeThread()
	}
	if target == nil {
		return
	}
	tid := target.ID
	if err := a.ensureSeamThread(target); err != nil {
		a.reportMutationFailure(target, err)
		return
	}
	if _, err := a.workspaceMutator().PreviewHook(context.Background(), tid, target.Branch, a.t("reply.hookPushPrompt")); err != nil {
		a.reportMutationFailure(target, err)
		return
	}
	a.renderThreadFromEngine(tid)
	target.touchActivity()
	c.ToastAction(
		a.tf("toast.hookWaiting", map[string]any{"title": target.displayTitle()}),
		a.t("toast.hookAction"),
		func() { a.selectThread(tid) },
	)
}
