package coveui

import (
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/git"
)

// ConfirmDeleteState guards destructive Git worktree removal with a modal.
type ConfirmDeleteState struct {
	Open         bool
	ThreadID     string
	Branch       string
	WorktreePath string
	Checking     bool
	Removing     bool
	Inspection   git.WorktreeRemoval
	Err          error
	request      string
}

func (a *App) requestDeleteWorktree(t *Thread) {
	// Never offer destructive worktree removal on a main repo checkout or quick chat.
	if t == nil || !t.isWorktree() {
		return
	}
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	a.ConfirmDelete = ConfirmDeleteState{
		Open:         true,
		ThreadID:     t.ID,
		Branch:       t.Branch,
		WorktreePath: t.WorktreePath,
	}
	a.inspectWorktreeRemoval(t)
}

func (a *App) openCommitModal(t *Thread) {
	if t == nil {
		return
	}
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	msg := strings.TrimSpace(t.Title)
	if msg == "" {
		msg = "chore: update " + t.shortBranch()
	}
	a.CommitModal = CommitModalState{
		Open:      true,
		ThreadID:  t.ID,
		Branch:    t.Branch,
		FileCount: len(t.Files),
		Message:   msg,
		Push:      true,
	}
}

func repoBranchMemoryKey(r Repo) string {
	if p := strings.TrimSpace(r.Path); p != "" {
		return p
	}
	return r.ID
}

func (a *App) rememberRepoBranch(r Repo, branch string) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return
	}
	key := repoBranchMemoryKey(r)
	if key == "" {
		return
	}
	if a.LastBaseBranches == nil {
		a.LastBaseBranches = map[string]string{}
	}
	if a.LastBaseBranches[key] == branch {
		return
	}
	a.LastBaseBranches[key] = branch
	if a.engineBackedRepo(r) {
		a.savePreferences()
	}
}

func (a *App) preferredBaseBranch(r Repo) string {
	branches := a.repoBranches(r)
	if key := repoBranchMemoryKey(r); key != "" && a.LastBaseBranches != nil {
		if saved := strings.TrimSpace(a.LastBaseBranches[key]); saved != "" {
			if len(branches) == 0 || slices.Contains(branches, saved) {
				return saved
			}
		}
	}
	if base := strings.TrimSpace(r.BaseBranch); base != "" {
		if len(branches) == 0 || slices.Contains(branches, base) {
			return base
		}
	}
	if len(branches) > 0 {
		return branches[0]
	}
	return "main"
}

func (a *App) preferredBranchIndex(r Repo) int {
	branches := a.repoBranches(r)
	want := a.preferredBaseBranch(r)
	for i, b := range branches {
		if b == want {
			return i
		}
	}
	return 0
}

func (a *App) rememberModelSelection(prov Provider, modelID, effort string, persist bool) {
	if prov == "" {
		return
	}
	modelID = strings.TrimSpace(modelID)
	effort = strings.TrimSpace(effort)
	if a.DefaultModels == nil {
		a.DefaultModels = map[Provider]string{}
	}
	if a.DefaultEfforts == nil {
		a.DefaultEfforts = map[Provider]string{}
	}
	changed := a.LastProvider != prov || a.DefaultModels[prov] != modelID || a.DefaultEfforts[prov] != effort
	modelChanged := a.DefaultModels[prov] != modelID
	a.LastProvider = prov
	a.DefaultModels[prov] = modelID
	a.DefaultEfforts[prov] = effort
	if modelChanged && (persist || a.Engine != nil) {
		a.updateEngineHostSettings(core.HostSettingsUpdate{DefaultModels: map[string]string{string(prov): modelID}})
	}
	if persist && changed {
		a.savePreferences()
	}
}

func (a *App) rememberModeSelection(prov Provider, mode agent.PermissionMode, persist bool) {
	if prov == "" {
		return
	}
	norm := agent.NormalizePermissionMode(agent.Provider(prov), mode)
	if a.DefaultModes == nil {
		a.DefaultModes = map[Provider]agent.PermissionMode{}
	}
	changed := a.DefaultModes[prov] != norm
	a.DefaultModes[prov] = norm
	if persist && changed {
		a.savePreferences()
	}
}

func (a *App) openNewWorktreeModal(repo Repo) {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false

	base := ""
	targetMode := 0
	if repo.NonGit {
		targetMode = 1
	} else {
		base = a.preferredBaseBranch(repo)
	}
	prov := a.preferredAgent(a.selectableAgents()).Provider
	a.setActiveRepoSelection(repo.ID)
	a.NewWorktree = NewWorktreeModalState{
		Open:           true,
		RepoID:         repo.ID,
		RepoName:       repo.Name,
		TargetMode:     targetMode,
		BranchName:     "",
		BaseBranch:     base,
		BranchDropOpen: false,
		BranchSearch:   "",
		AgentDropOpen:  false,
		Provider:       prov,
		ModelID:        a.defaultModelIDFor(prov),
		Effort:         a.defaultEffortFor(prov),
		ModelSearch:    "",
	}
}

func (a *App) submitNewWorktreeModal(repo Repo, openInTUI bool) {
	prov := a.NewWorktree.Provider
	if openInTUI && !a.canSelectAgent(prov) {
		a.toast(a.agentUnavailableLabel(""))
		return
	}
	rawBranch := strings.TrimSpace(a.NewWorktree.BranchName)
	baseBranch := strings.TrimSpace(a.NewWorktree.BaseBranch)
	if baseBranch == "" && !repo.NonGit {
		branches := a.repoBranches(repo)
		if len(branches) > 0 {
			baseBranch = branches[0]
		}
	}
	modelID := strings.TrimSpace(a.NewWorktree.ModelID)
	effort := strings.TrimSpace(a.NewWorktree.Effort)
	if prov == "" {
		// Opening the worktree in chat creates only the Git worktree. It can
		// keep a configured agent for when its CLI becomes available.
		prov = a.preferredAgent(a.enabledModels()).Provider
		modelID = a.defaultModelIDFor(prov)
		effort = a.defaultEffortFor(prov)
	}
	targetMode := a.NewWorktree.TargetMode
	if repo.NonGit {
		targetMode = 1
	}
	a.NewWorktree.Open = false
	a.NewWorktree.BranchDropOpen = false
	a.NewWorktree.AgentDropOpen = false

	displayLabel := a.composerModelLabel(prov, modelID, effort, false)
	mode := a.defaultModeFor(prov)
	engineRepo := a.engineBackedRepo(repo)
	a.setRepoCollapsed(repo.ID, false)
	if a.NewWorktree.Provider != "" {
		a.rememberModelSelection(prov, modelID, effort, engineRepo)
	}

	// Direct Main Directory / Local Folder session: attach to repo.Path without creating a worktree.
	if targetMode == 1 {
		mainBranch := ""
		mainBase := ""
		title := repo.Name
		if !repo.NonGit {
			mainBranch = repo.mainDirBranch()
			mainBase = repo.BaseBranch
			if mainBase == "" {
				mainBase = baseBranch
			}
			if mainBranch != "" {
				title = mainBranch
			}
		}
		th := &Thread{
			ID:           a.nextID("th"),
			RepoID:       repo.ID,
			Title:        title,
			Branch:       mainBranch,
			BaseBranch:   mainBase,
			WorktreePath: repo.Path,
			Workspace:    WorkspaceMainRepo,
			Provider:     prov,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  a.NewWorktree.ServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusReady,
		}
		a.publishNewThread(th, threadCreationInput{
			ID:             th.ID,
			RepoID:         repo.ID,
			Title:          title,
			Branch:         mainBranch,
			BaseBranch:     mainBase,
			WorktreePath:   repo.Path,
			Workspace:      string(WorkspaceMainRepo),
			Provider:       string(prov),
			ModelID:        modelID,
			ModelLabel:     displayLabel,
			Effort:         effort,
			ServiceTier:    a.NewWorktree.ServiceTier,
			PermissionMode: string(mode),
			Status:         "ready",
		})
		pane := a.focusedPane()
		a.openThreadInPane(pane, th.ID)
		if openInTUI {
			if tab := pane.currentTab(); tab != nil {
				tab.ViewMode = 1
			}
			a.ensureAgentTUI(th, false)
		}
		if engineRepo {
			a.savePreferences()
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		}
		return
	}

	var slug, branch string
	if rawBranch == "" {
		slug = a.nextCodenameSlug()
		branch = "feat/" + slug
	} else if strings.Contains(rawBranch, "/") {
		branch = rawBranch
		slug = slugifyBranch(rawBranch)
	} else {
		slug = slugifyBranch(rawBranch)
		branch = "feat/" + slug
	}

	a.rememberRepoBranch(repo, baseBranch)

	wt := repo.Path + "/.worktrees/" + slug
	if engineRepo {
		wt = a.computeWorktreePath(repo, slug)
	}
	th := &Thread{
		ID:           a.nextID("th"),
		RepoID:       repo.ID,
		Title:        slug,
		Branch:       branch,
		BaseBranch:   baseBranch,
		WorktreePath: wt,
		Workspace:    WorkspaceWorktree,
		Provider:     prov,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  a.NewWorktree.ServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusReady,
	}
	a.publishNewThread(th, threadCreationInput{
		ID:             th.ID,
		RepoID:         repo.ID,
		Title:          slug,
		Branch:         branch,
		BaseBranch:     baseBranch,
		WorktreePath:   wt,
		Workspace:      string(WorkspaceWorktree),
		Provider:       string(prov),
		ModelID:        modelID,
		ModelLabel:     displayLabel,
		Effort:         effort,
		ServiceTier:    a.NewWorktree.ServiceTier,
		PermissionMode: string(mode),
		Status:         "ready",
	})
	pane := a.focusedPane()
	a.openThreadInPane(pane, th.ID)
	if openInTUI {
		if tab := pane.currentTab(); tab != nil {
			tab.ViewMode = 1
		}
	}
	if engineRepo {
		// Defer launching the interactive TUI until git worktree add has finished
		// creating the directory on disk so the CLI never starts in the wrong CWD.
		th.WorktreeCreating = true
		a.createStandaloneWorktreeAsync(repo, th, openInTUI)
	} else if openInTUI {
		a.ensureAgentTUI(th, false)
	}
}
