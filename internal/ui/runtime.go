package coveui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/i18n"
	"cove/internal/process"
	"cove/internal/remote"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
)

func (a *App) setPreventSleep(on bool) {
	a.PreventSleep = on
	if runner, ok := a.Runner.(interface{ SetPreventSleep(bool) }); ok {
		runner.SetPreventSleep(on)
	}
}

// PrepareLiveWorkspace strips sample demo fixtures before window creation so
// the first desktop frame never flashes mock repos, while letting
// EnableLiveRuntime defer CLI/PATH probing until after the window is visible.
func (a *App) PrepareLiveWorkspace() {
	a.clearDemoData()
}

// EnableLiveRuntime attaches the production local CLI runner (claude, codex,
// agy), probes CLI availability on PATH, strips sample demo fixtures so the
// desktop app never shows mock data, discovers real Git worktrees, and starts
// the host/registry-owned loopback hook transport. Headless UI tests omit this call.
func (a *App) EnableLiveRuntime() {
	a.listSessions = a.listRegistryNativeSessions
	a.loadSessionTranscript = a.loadRegistrySessionTranscript
	a.clearDemoData()
	if a.Runner == nil {
		runner := agent.NewExecRunner()
		runner.SetPreventSleep(a.PreventSleep)
		a.Runner = runner
	}
	a.RefreshCLIStatus()
	if a.tailscaleDetect == nil {
		a.tailscaleDetect = remote.DetectTailscaleSystem
	}
	a.ensureEngineWithHooks(true)
	if a.openTerminal != nil {
		// Initialize Bots manager on live desktop startup so scheduled tasks &
		// one-shot reminders run even before the user visits the Bots view.
		a.ensureBotsManager()
	}
	for _, r := range a.repos() {
		if a.engineBackedRepo(r) {
			a.syncRealRepoAsync(r)
		}
	}
	for _, th := range a.threads() {
		if a.engineBackedThread(th) && a.threadHasGitDiffs(th) {
			a.refreshThreadDiffsAsync(th, nil, false)
		}
	}
	a.syncPendingTUIThreadsOnStartup()
	a.RefreshExternalSyncSources()
	if a.ExternalSyncOnStartup {
		a.TriggerExternalSync("")
	}
}

// clearDemoData strips UI-local Demo Fixtures through the active workspace
// adapter and reconciles views, tabs, selection, and Sidecars against the
// canonical workspace index so live desktop sessions reflect real state only.
func (a *App) clearDemoData() {
	if a == nil {
		return
	}
	ws := a.workspaceAdapter()
	if ws == nil || !ws.ClearDemoFixtures() {
		return
	}
	a.reconcileWorkspaceInvalidation(true)
	a.Sync()
}

// syncRealRepoAsync refreshes local branches and discovers any existing linked
// Git worktrees (or child Git repositories for multi-repo folders) on disk
// without blocking the UI frame.
func (a *App) syncRealRepoAsync(repo Repo) {
	current := a.repoByID(repo.ID)
	if current == nil || current.Path != repo.Path {
		return
	}
	sc := a.sidecarStore().repo(repo.ID)
	if sc == nil {
		return
	}
	sc.ScanSeq++
	seq := sc.ScanSeq
	paths := make(map[string]string)
	for _, th := range a.threads() {
		if th.RepoID == repo.ID && th.isWorktree() && a.engineBackedThread(th) && !th.WorktreeCreating {
			path := expandHome(th.WorktreePath)
			paths[path] = path
		}
	}
	go func() {
		info, err := git.InspectWorkspace(context.Background(), repo.Path)
		if err != nil {
			return
		}
		var wts []git.WorktreeInfo
		if info.IsGit {
			wts, err = git.ListWorktrees(context.Background(), repo.Path)
			if err != nil {
				return
			}
			// Git may report a long Windows path for a checkout saved with an 8.3 name.
			registered := make(map[string]os.FileInfo, len(wts))
			for _, wt := range wts {
				registered[wt.Path], _ = os.Stat(wt.Path)
			}
			for path := range paths {
				if _, listed := registered[path]; listed {
					continue
				}
				saved, err := os.Stat(path)
				switch {
				case os.IsNotExist(err):
					paths[path] = ""
				case err != nil:
					delete(paths, path)
				default:
					for name, dir := range registered {
						if dir != nil && os.SameFile(saved, dir) {
							paths[path] = name
							break
						}
					}
				}
			}
		}
		subRels := repoSubRepoRels(info)
		a.runOnUI(func() {
			r := a.repoByID(repo.ID)
			if r == nil || r.Path != repo.Path {
				return
			}
			if sc := a.sidecarStore().repo(repo.ID); sc == nil || sc.ScanSeq != seq {
				return
			}
			cr, err := a.workspaceReader().RepoByID(repo.ID)
			if err != nil {
				return
			}
			changed := cr.RemoteHost != info.RemoteHost || cr.RemoteSlug != info.RemoteSlug ||
				cr.NonGit != !info.IsGit || !slices.Equal(cr.SubRepos, subRels) ||
				cr.BaseBranch != info.BaseBranch
			// Scans refresh Git metadata. The saved name may come from an import or a user.
			if cr.Name == "" {
				cr.Name = info.Name
			}
			cr.BaseBranch, cr.Branches = info.BaseBranch, info.Branches
			cr.CurrentBranch, cr.DetachedHead = info.CurrentBranch, info.DetachedHead
			cr.RemoteHost, cr.RemoteSlug = info.RemoteHost, info.RemoteSlug
			cr.NonGit, cr.SubRepos = !info.IsGit, subRels
			if info.IsGit && a.reconcileWorktrees(repo.ID, paths, wts) {
				changed = true
			}
			for _, wt := range wts {
				if a.hasWorktreePath(wt.Path) {
					continue
				}
				models := a.enabledModels()
				defModel := models[0]
				th := &Thread{
					ID:           a.nextID("th"),
					RepoID:       repo.ID,
					Title:        wt.Branch,
					Branch:       wt.Branch,
					BaseBranch:   cr.BaseBranch,
					WorktreePath: wt.Path,
					Provider:     defModel.Provider,
					ModelLabel:   defModel.Label,
					Mode:         a.defaultModeFor(defModel.Provider),
					Status:       StatusReady,
				}
				a.publishNewThread(th, threadCreationInput{
					ID:             th.ID,
					RepoID:         th.RepoID,
					Title:          th.Title,
					Branch:         th.Branch,
					BaseBranch:     th.BaseBranch,
					WorktreePath:   th.WorktreePath,
					Workspace:      string(WorkspaceWorktree),
					Provider:       string(th.Provider),
					ModelLabel:     th.ModelLabel,
					PermissionMode: string(th.Mode),
					Status:         "ready",
				})
				a.refreshThreadDiffsAsync(th, nil, false)
				changed = true
			}
			if changed {
				if _, err := a.upsertRepoCanonical(cr); err != nil {
					_ = err
				}
				a.savePreferences()
				a.markSidebar()
			}
			a.discoverPRs(repo.ID)
		})
	}()
}

// refreshRepoWorktrees rescans branches, linked Git worktrees, child repos, and
// active diffs for a repository or workspace folder on demand from the sidebar header.
func (a *App) refreshRepoWorktrees(repo Repo) {
	if !a.engineBackedRepo(repo) {
		return
	}
	a.syncRealRepoAsync(repo)
	for _, th := range a.threads() {
		if th.RepoID == repo.ID && a.engineBackedThread(th) && a.threadHasGitDiffs(th) {
			a.refreshThreadDiffsAsync(th, nil, false)
		}
	}
}

func (a *App) hasWorktreePath(p string) bool {
	target := filepath.Clean(expandHome(p))
	for _, th := range a.threads() {
		if filepath.Clean(expandHome(th.WorktreePath)) == target {
			return true
		}
	}
	return false
}

type modelCatalogKey struct {
	provider Provider
	workDir  string
}

type modelCatalog struct {
	modes         []agent.PermissionOption
	checkingModes bool
	status        agent.CLIStatus
	models        []agent.ModelChoice
	loading       bool
}

func (a *App) workspaceCatalog(key modelCatalogKey, status agent.CLIStatus) *modelCatalog {
	if a.modelCatalogs == nil {
		a.modelCatalogs = make(map[modelCatalogKey]*modelCatalog)
	}
	catalog := a.modelCatalogs[key]
	if catalog == nil || catalog.status != status {
		catalog = &modelCatalog{status: status}
		a.modelCatalogs[key] = catalog
	}
	return catalog
}

func (a *App) refreshWorkspaceModes(prov Provider, workDir string) {
	status := a.CLIStatus[agent.Provider(prov)]
	if !status.Installed || status.InWSL() {
		return
	}
	key := modelCatalogKey{prov, workDir}
	catalog := a.workspaceCatalog(key, status)
	if catalog.checkingModes || len(catalog.modes) > 0 {
		return
	}
	catalog.checkingModes = true
	ctx := a.lifecycleContext()
	if workDir == "" {
		workDir = a.effectiveWorkDir(nil)
	}
	go func() {
		modes, err := agent.FetchWorkspaceModes(ctx, agent.Provider(prov), status.Path, workDir)
		a.runOnUI(func() {
			catalog.checkingModes = false
			if a.CLIStatus[agent.Provider(prov)] != status || a.modelCatalogs[key] != catalog {
				return
			}
			// A live session may have supplied a newer catalog while the probe ran.
			if err == nil && len(catalog.modes) == 0 && len(modes) > 0 {
				catalog.modes = modes
				a.publishWorkspaceModesUpdated(prov, key.workDir, "")
			}
			if a.bots != nil && a.bots.permPickerOpen {
				a.markBots()
			}
			a.markChat()
			a.markOverlays()
		})
	}()
}

// publishWorkspaceModesUpdated notifies remote clients whenever a workspace's
// advertised ACP modes arrive, so thread.permissions refreshes immediately
// without waiting for another turn or manual reload.
func (a *App) publishWorkspaceModesUpdated(prov Provider, workDir, extraThreadID string) {
	if a == nil || a.Engine == nil {
		return
	}
	var modes []agent.PermissionOption
	if catalog := a.modeCatalog(prov, workDir); catalog != nil {
		modes = catalog.modes
	}
	if len(modes) == 0 {
		return
	}
	permissions := convertPermissions(agent.WorkspacePermissions(agent.Provider(prov), modes), a.t)
	sentExtra := extraThreadID == ""
	ws := a.workspaceMutator()
	for _, th := range a.threads() {
		if th == nil || th.Provider != prov {
			continue
		}
		if a.effectiveWorkDir(th) == workDir {
			if th.ID == extraThreadID {
				sentExtra = true
			}
			ws.UpdateThreadPermissions(th.ID, permissions)
		}
	}
	if !sentExtra {
		ws.UpdateThreadPermissions(extraThreadID, permissions)
	}
}

// RefreshModelCatalogs starts the provider-wide probes once a window can apply their results.
func (a *App) RefreshModelCatalogs() {
	if a.Win == nil {
		return
	}
	for _, option := range availableModels {
		a.refreshModelsAsync(option.Provider, "")
	}
}

func (a *App) refreshWorkspaceModelsAsync(p Provider, workDir string) {
	if agent.UsesWorkspaceModels(agent.Provider(p)) {
		a.refreshModelsAsync(p, workDir)
	}
}

func (a *App) refreshModelsAsync(p Provider, workDir string) {
	provider := agent.Provider(p)
	status := a.CLIStatus[provider]
	if !status.Installed || status.InWSL() {
		return
	}
	workspaceModels := agent.UsesWorkspaceModels(provider)
	if !workspaceModels {
		workDir = ""
	}
	key := modelCatalogKey{p, workDir}
	catalog := a.workspaceCatalog(key, status)
	if catalog.loading {
		return
	}
	catalog.loading = true
	go func() {
		ctx := context.Background()
		var models []agent.ModelChoice
		var err error
		switch {
		case workspaceModels:
			models, err = agent.FetchWorkspaceModels(ctx, provider, status.Path, workDir)
		case p == ProviderPi:
			models, err = agent.FetchPiModels(ctx, status.Path)
		case p == ProviderAntigravity:
			models, err = agent.FetchAntigravityModels(ctx)
		case p == ProviderHermes:
			models, err = agent.FetchHermesModels()
		case p == ProviderZCode:
			models, err = agent.FetchZCodeModels()
		}
		a.runOnUI(func() {
			catalog.loading = false
			if err != nil || a.CLIStatus[provider] != status || a.modelCatalogs[key] != catalog {
				return
			}
			if len(models) == 0 {
				models = agent.DefaultModels(provider)
			}
			catalog.models = models
			if workDir == "" {
				a.markSettings()
			}
			if a.ModelPicker.Open && a.ModelPicker.Provider == p && a.ModelPicker.workDir == workDir {
				a.ModelPicker.SubmenuIdx = -1
			}
			a.markOverlays()
		})
	}()
}

// RefreshCLIStatus scans PATH for claude, codex, and agy binaries.
// When running live in a desktop window, it re-hydrates PATH off the UI thread
// so clicking "Re-detect" picks up CLIs installed after app launch without
// stalling a frame.
func (a *App) RefreshCLIStatus() {
	if a.Win != nil {
		go func() {
			agent.HydrateShellPATH()
			status := agent.DetectCLIs()
			auth := make(map[agent.Provider]agent.AuthStatus, len(status))
			for prov, st := range status {
				if st.Installed && !st.InWSL() {
					auth[prov] = agent.ProbeAuthStatus(prov)
				}
			}
			a.runOnUI(func() {
				a.CLIAuth = auth
				a.applyCLIStatus(status)
				a.RefreshModelCatalogs()
			})
		}()
		return
	}
	status := agent.DetectCLIs()
	a.applyCLIStatus(status)
}

func (a *App) applyCLIStatus(status map[agent.Provider]agent.CLIStatus) {
	firstSetup := a.ShowOnboarding && a.CLIStatus == nil
	a.CLIStatus = status
	a.invalidateInstallPreviewCache()
	if a.Win != nil {
		// Precompute install command previews off the UI thread so opening
		// Settings -> Agents or the Agents view never runs LookPath during render.
		u := a.agentUpdater()
		rev := a.cliStatusRev
		missing := make([]Provider, 0, len(availableModels))
		for _, m := range availableModels {
			if st, ok := status[agent.Provider(m.Provider)]; !ok || !st.Installed {
				missing = append(missing, m.Provider)
			}
		}
		if len(missing) > 0 {
			go func() {
				previews := make(map[Provider]string, len(missing))
				for _, prov := range missing {
					previews[prov] = agent.InstallCommandPreview(agent.Provider(prov), u.LookPath)
				}
				a.postOnUI(func() {
					if a.AgentUpdater == u && a.cliStatusRev == rev {
						a.installPreviewCache = agentInstallPreviewCache{
							updater:  u,
							rev:      rev,
							previews: previews,
						}
						a.markSettings()
					}
				})
			}()
		}
	}
	// Clear stale install errors once a CLI is detected (e.g. after manual install + Re-detect).
	for provider, cli := range status {
		if cli.Installed {
			if entry := a.AgentUpdates[Provider(provider)]; entry != nil && entry.Phase == AgentUpdateError && entry.CurrentVersion == "" {
				entry.Phase = AgentUpdateIdle
				entry.ErrorMsg = ""
			}
		}
	}
	a.refreshAgentQuotas(false)
	if firstSetup {
		// Seed the wizard once so later detection preserves the user's choices.
		a.EnabledAgents = make(map[Provider]bool, len(status))
		for provider, cli := range status {
			a.EnabledAgents[Provider(provider)] = cli.Installed
		}
	}
	a.markChat()
	a.markSettings()
	a.markOnboarding()
	a.markOverlays()
}

func (a *App) hookPortLabel() string {
	baseURL := a.hookTransportURL()
	if baseURL == "" {
		return ""
	}
	raw := strings.TrimPrefix(baseURL, "http://")
	if _, port, err := net.SplitHostPort(raw); err == nil {
		return port
	}
	return a.HookPort
}

// runOnUI refreshes the workspace after a general state mutation.
func (a *App) runOnUI(fn func()) {
	a.postOnUI(func() {
		fn()
		a.Sync()
	})
}

// postOnUI lets streaming callbacks update only the signals they own. A full
// Sync remounts unrelated controls and loses clicks between press and release.
func (a *App) postOnUI(fn func()) {
	a.postToWindow(a.Win, fn)
}

// postToWindow dispatches fn on a window reference captured before leaving the
// UI thread, avoiding an unsynchronized re-read of a.Win on background goroutines.
func (a *App) postToWindow(win *mygo.Window, fn func()) {
	if win != nil {
		win.Update(fn)
		return
	}
	// Nested posts from an Engine observer triggered inside a headless callback
	// run inline on the same goroutine instead of deadlocking on testMu.
	if a.deferSignalSync.Load() {
		fn()
		return
	}
	a.testMu.Lock()
	defer a.testMu.Unlock()
	if a.uiCtx != nil {
		// Even callbacks that only change Go fields can read MyGo signals.
		// Run the whole callback during a tester frame to avoid racing the graph.
		a.uiCtx.Post(fn)
		return
	}
	// Tests without a mounted view have no frame to drain posted callbacks.
	a.deferSignalSync.Store(true)
	defer a.deferSignalSync.Store(false)
	fn()
}

func (a *App) setLastLocale(tag string) {
	if trimmed := strings.TrimSpace(tag); trimmed != "" {
		a.lastLocale.Store(i18n.Normalize(trimmed))
	}
}

func (a *App) loadLastLocale() string {
	if v, ok := a.lastLocale.Load().(string); ok {
		return v
	}
	return ""
}

func (a *App) currentLocaleTag() string {
	if a.LocaleOverride != "" {
		return i18n.Normalize(a.LocaleOverride)
	}
	if a.Win != nil {
		return i18n.Normalize(mygo.App.Locale())
	}
	if loc := a.loadLastLocale(); loc != "" {
		return loc
	}
	return "en"
}

func repoSubRepoRels(info git.RepoInfo) []string {
	if len(info.SubRepos) == 0 {
		return nil
	}
	rels := make([]string, 0, len(info.SubRepos))
	for _, sub := range info.SubRepos {
		if rel := strings.TrimSpace(sub.RelPath); rel != "" {
			rels = append(rels, rel)
		}
	}
	return rels
}

func (a *App) threadHasGitDiffs(th *Thread) bool {
	if !th.hasWorkspaceDir() {
		return false
	}
	if r := a.repoByID(th.RepoID); r != nil {
		return !r.NonGit || len(r.SubRepos) > 0
	}
	return true
}

func (a *App) threadCanCommit(th *Thread) bool {
	if !th.hasWorkspaceDir() {
		return false
	}
	if r := a.repoByID(th.RepoID); r != nil && r.NonGit {
		return false
	}
	return true
}

func (a *App) threadMultiSubRepos(th *Thread) (bool, []string) {
	if th == nil {
		return false, nil
	}
	if r := a.repoByID(th.RepoID); r != nil && r.isMultiRepo() {
		return true, slices.Clone(r.SubRepos)
	}
	return false, nil
}

// addLocalRepoDialog opens the native OS folder picker and registers a local
// Git repository, a plain non-Git directory, or prompts to open/import when
// the selected folder contains child Git repositories.
func (a *App) addLocalRepoDialog() {
	if a.Win == nil {
		return
	}
	title := a.t("sidebar.addRepoTitle")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.Win,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		dir := paths[0]
		info, err := git.InspectWorkspace(context.Background(), dir)
		a.runOnUI(func() {
			if err != nil {
				a.pendingToast = addLocalRepoErrorToast(a.currentLocaleTag(), err)
				return
			}
			a.handlePickedDirectory(info)
		})
	}()
}

// OpenLocalFolder inspects dir and either registers it directly (Git repo or
// plain non-Git folder) or opens the multi-repo folder import modal when dir
// is a non-Git parent directory containing child Git repositories.
func (a *App) OpenLocalFolder(dir string) error {
	info, err := git.InspectWorkspace(context.Background(), dir)
	if err != nil {
		return err
	}
	a.handlePickedDirectory(info)
	a.Sync()
	return nil
}

func (a *App) handlePickedDirectory(info git.RepoInfo) {
	if !info.IsGit && len(info.SubRepos) > 0 {
		a.openFolderImportModal(info)
		return
	}
	repo := a.registerRealRepo(info)
	a.savePreferences()
	// Only scan existing linked worktrees asynchronously in live desktop windows;
	// headless tests have no window loop and would race with subsequent tests' reactive runtime.
	if a.Win != nil && !repo.NonGit {
		a.syncRealRepoAsync(repo)
	}
	tab := a.openBlankTab(a.focusedPane())
	a.selectTabRepo(tab, repo.ID)
	if repo.NonGit {
		tab.NewSessionMode = NewSessionMainRepo
		tab.NewBranchIdx = 0
		tab.clearWorktreeTarget()
	} else {
		tab.NewSessionMode = NewSessionWorktree
		tab.NewBranchIdx = a.preferredBranchIndex(repo)
	}
}

func (a *App) openFolderImportModal(info git.RepoInfo) {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	sel := make(map[string]bool, len(info.SubRepos))
	for _, sub := range info.SubRepos {
		sel[sub.Root] = true
	}
	a.FolderImport = FolderImportModalState{
		Open:     true,
		Root:     info.Root,
		Name:     info.Name,
		SubRepos: slices.Clone(info.SubRepos),
		Selected: sel,
	}
	a.markOverlays()
}

func (a *App) folderImportSelectedCount() int {
	n := 0
	for _, sub := range a.FolderImport.SubRepos {
		if a.FolderImport.Selected[sub.Root] {
			n++
		}
	}
	return n
}

func (a *App) toggleFolderImportRepo(root string) {
	if a.FolderImport.Selected == nil {
		a.FolderImport.Selected = map[string]bool{}
	}
	a.FolderImport.Selected[root] = !a.FolderImport.Selected[root]
	a.markOverlays()
}

func (a *App) setAllFolderImportRepos(selected bool) {
	if a.FolderImport.Selected == nil {
		a.FolderImport.Selected = map[string]bool{}
	}
	for _, sub := range a.FolderImport.SubRepos {
		a.FolderImport.Selected[sub.Root] = selected
	}
	a.markOverlays()
}

func (a *App) confirmFolderImportAsWorkspace() {
	if !a.FolderImport.Open {
		return
	}
	info := git.RepoInfo{
		Root:     a.FolderImport.Root,
		Name:     a.FolderImport.Name,
		IsGit:    false,
		SubRepos: slices.Clone(a.FolderImport.SubRepos),
	}
	a.FolderImport.Open = false
	repo := a.registerRealRepo(info)
	a.savePreferences()
	tab := a.openBlankTab(a.focusedPane())
	a.selectTabRepo(tab, repo.ID)
	tab.NewSessionMode = NewSessionMainRepo
	tab.NewBranchIdx = 0
	tab.clearWorktreeTarget()
	a.Sync()
}

func (a *App) confirmFolderImportSubRepos() {
	if !a.FolderImport.Open {
		return
	}
	var chosen []git.RepoInfo
	for _, sub := range a.FolderImport.SubRepos {
		if a.FolderImport.Selected[sub.Root] {
			chosen = append(chosen, sub)
		}
	}
	if len(chosen) == 0 {
		return
	}
	a.FolderImport.Open = false

	// Register in reverse order so canonical Engine order preserves sorted discovery order.
	var first Repo
	for i := len(chosen) - 1; i >= 0; i-- {
		r := a.registerRealRepo(chosen[i])
		if a.Win != nil {
			a.syncRealRepoAsync(r)
		}
		if i == 0 {
			first = r
		}
	}
	a.savePreferences()
	tab := a.openBlankTab(a.focusedPane())
	a.selectTabRepo(tab, first.ID)
	tab.NewSessionMode = NewSessionWorktree
	tab.NewBranchIdx = a.preferredBranchIndex(first)
	tab.clearWorktreeTarget()
	a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.importedRepos", map[string]any{"count": len(chosen)})
	a.Sync()
}

func addLocalRepoErrorToast(locale string, err error) string {
	switch {
	case errors.Is(err, git.ErrGitUnavailable):
		return i18n.Tf(locale, "toast.gitUnavailable", map[string]any{"err": err.Error()})
	case errors.Is(err, git.ErrNotGitRepo):
		return i18n.Tf(locale, "toast.repoInvalid", map[string]any{"err": err.Error()})
	default:
		return i18n.Tf(locale, "toast.gitError", map[string]any{"err": err.Error()})
	}
}

// AddLocalRepo inspects dir (Git repository, multi-repo parent folder, or plain
// non-Git directory) and registers it synchronously as a single project entry.
func (a *App) AddLocalRepo(dir string) (*Repo, error) {
	info, err := git.InspectWorkspace(context.Background(), dir)
	if err != nil {
		return nil, err
	}
	repo := a.registerRealRepo(info)
	a.savePreferences()
	return &repo, nil
}

func (a *App) registerRealRepo(info git.RepoInfo) Repo {
	// If the workspace only had seeded preview fixtures, replace them cleanly once
	// the user attaches their first real repository or folder.
	repos := a.repos()
	allDemo := len(repos) > 0
	for _, r := range repos {
		if a.engineBackedRepo(r) {
			allDemo = false
			break
		}
	}
	if allDemo {
		a.ActiveThreadID = ""
		a.clearDemoData()
	}

	subRels := repoSubRepoRels(info)
	for _, existing := range a.repos() {
		if existing.Path != info.Root {
			continue
		}
		cr, err := a.workspaceReader().RepoByID(existing.ID)
		if err != nil {
			continue
		}
		if cr.Name == "" {
			cr.Name = info.Name
		}
		cr.BaseBranch = info.BaseBranch
		cr.CurrentBranch = info.CurrentBranch
		cr.DetachedHead = info.DetachedHead
		cr.Branches = slices.Clone(info.Branches)
		cr.NonGit = !info.IsGit
		cr.SubRepos = slices.Clone(subRels)
		cr.RemoteHost = info.RemoteHost
		cr.RemoteSlug = info.RemoteSlug
		if a.ensureEngine() != nil {
			if out, err := a.workspaceAdapter().adoptRealRepo(context.Background(), cr); err == nil {
				return a.composeRepoView(out, a.workspaceAdapter())
			}
		}
		if out, err := a.upsertRepoCanonical(cr); err == nil {
			return a.composeRepoView(out, a.workspaceAdapter())
		}
		return existing
	}

	cr := core.Repo{
		ID:            a.nextID("repo"),
		Name:          info.Name,
		Path:          info.Root,
		BaseBranch:    info.BaseBranch,
		CurrentBranch: info.CurrentBranch,
		DetachedHead:  info.DetachedHead,
		Branches:      slices.Clone(info.Branches),
		NonGit:        !info.IsGit,
		SubRepos:      slices.Clone(subRels),
		RemoteHost:    info.RemoteHost,
		RemoteSlug:    info.RemoteSlug,
	}
	a.ensureEngine()
	out, err := a.workspaceAdapter().adoptRealRepo(context.Background(), cr)
	if err != nil {
		return a.composeRepoView(cr, a.workspaceAdapter())
	}
	// Newly added repositories appear at the top newest-first, matching the
	// prior presentation order while keeping canonical order Engine-owned.
	if len(a.repos()) > 1 {
		_ = a.workspaceMutator().ReorderRepo(context.Background(), out.ID, 0)
	}
	repo := a.composeRepoView(out, a.workspaceAdapter())
	if allDemo {
		// Create replacement blank tabs after the repository exists so newBlankTab
		// picks the right default mode and branch for the newly registered project.
		for _, p := range a.Panes {
			p.Tabs = []*ChatTab{a.newBlankTab()}
			p.ActiveTab = 0
		}
	}
	return repo
}

func (a *App) repoBranches(r Repo) []string {
	if len(r.Branches) > 0 {
		return r.Branches
	}
	if r.BaseBranch != "" {
		return []string{r.BaseBranch}
	}
	if a.DefaultBaseBranch != "" {
		return []string{a.DefaultBaseBranch}
	}
	return []string{"main"}
}

func (a *App) computeWorktreePath(repo Repo, slug string) string {
	root := strings.TrimSpace(a.WorktreeRoot)
	if root == "" {
		return filepath.Join(repo.Path, ".worktrees", slug)
	}
	expanded := expandHome(root)
	repoDir := filepath.Base(repo.Path)
	if repoDir == "" || repoDir == "." || repoDir == "/" {
		repoDir = slugifyBranch(repo.Name)
	}
	return filepath.Join(expanded, repoDir, slug)
}

func (a *App) permissionModeOption(prov Provider, mode agent.PermissionMode) agent.PermissionOption {
	return agent.PermissionOptionFor(agent.Provider(prov), mode)
}

func (a *App) permissionModeLabel(prov Provider, mode agent.PermissionMode) string {
	opt := a.permissionModeOption(prov, mode)
	return a.t(opt.LabelKey)
}

// createStandaloneWorktreeAsync creates an isolated Git worktree on disk from
// the sidebar repo "+" button without waiting for an initial chat prompt.
// When openInTUI is true (or the user switches the tab to TUI while git runs),
// the interactive agent terminal is launched only after finalWt exists on disk.
func (a *App) createStandaloneWorktreeAsync(repo Repo, th *Thread, openInTUI bool) {
	wtPath := th.WorktreePath
	branch := th.Branch
	baseBranch := th.BaseBranch
	runSetup := a.RunSetupScript
	go func() {
		finalBranch, finalWt, logs, err := git.CreateWorktree(context.Background(), repo.Path, wtPath, branch, baseBranch, runSetup)
		a.runOnUI(func() {
			th.WorktreeCreating = false
			th.TerminalLogs = append(th.TerminalLogs, logs...)
			if err != nil {
				th.AgentTermErr = err.Error()
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+err.Error())
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()})
				return
			}
			if a.engineBackedThread(th) {
				a.setThreadBranchCanonical(th, finalBranch)
				a.setThreadWorktreeCanonical(th, finalWt)
				a.setThreadGeneratedTitleUI(th, th.shortBranch())
				a.savePreferences()
			} else {
				th.Branch = finalBranch
				th.WorktreePath = finalWt
				th.Title = th.shortBranch()
			}
			a.refreshThreadDiffsAsync(th, nil, false)

			wantsTUI := openInTUI
			if !wantsTUI {
				for _, p := range a.Panes {
					for _, tab := range p.Tabs {
						if tab.ThreadID == th.ID && tab.ViewMode == 1 {
							wantsTUI = true
							break
						}
					}
				}
			}
			if wantsTUI && a.threadByID(th.ID) == th {
				a.ensureAgentTUI(th, true)
			}
		})
	}()
}

// startRealWorktreeAndEngineTurn creates the isolated Git worktree in the
// background and then starts the first turn through the Engine.
func (a *App) startRealWorktreeAndEngineTurn(repo Repo, th *Thread, placeholder *Message, queued QueuedMessage) {
	runSetup := a.RunSetupScript
	go func() {
		finalBranch, finalWt, logs, err := git.CreateWorktree(
			context.Background(),
			repo.Path,
			th.WorktreePath,
			th.Branch,
			th.BaseBranch,
			runSetup,
		)
		a.runOnUI(func() {
			th.TerminalLogs = append(th.TerminalLogs, logs...)
			if err != nil {
				placeholder.ThinkingLive = false
				placeholder.Text = i18n.Tf(a.currentLocaleTag(), "reply.worktreeFailed", map[string]any{"err": err.Error()})
				a.syncThreadStatusFromWorkspace(th)
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()})
				return
			}
			if a.engineBackedThread(th) {
				a.setThreadBranchCanonical(th, finalBranch)
				a.setThreadWorktreeCanonical(th, finalWt)
			} else {
				th.Branch = finalBranch
				th.WorktreePath = finalWt
			}
			placeholder.ThinkingLive = false
			th.Messages = nil
			th.runningMessage = nil
			th.RunHandle = nil
			// The Engine turn owns the canonical transcript and queue once it
			// starts; placeholder UI messages are never registered canonically.
			a.engineClearQueue(th)
			if !a.startEngineNewThreadTurn(nil, th, queued) {
				errText := i18n.T(a.currentLocaleTag(), "error.workspaceEngineUnavailable")
				placeholder.Text = i18n.Tf(a.currentLocaleTag(), "reply.agentFailed", map[string]any{"err": errText})
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": errText})
			}
		})
	}()
}

// effectiveWorkDir returns the directory on disk where th's agent CLI or
// terminal should execute. Quick chats have no repo/worktree path and default
// to the user's home directory so Finder-launched .app bundles never run in "/".
func (a *App) effectiveWorkDir(th *Thread) string {
	if th != nil && th.ImportedDir != nil {
		return *th.ImportedDir
	}
	if th != nil && strings.TrimSpace(th.WorktreePath) != "" {
		return expandHome(th.WorktreePath)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return ""
}

type turnDiffBaseline struct {
	Head        string
	ReflogCount int
	StartedAt   time.Time
	Snap        map[string]string
	Valid       bool
}

func (a *App) appendAgentStatus(msg *Message, text string) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	a.addStatusItem(msg, text, "")
}

func (m *Message) completeActivity() {
	// The provider can finish before its process exits. Preserve any group
	// the user reopens between those two events.
	if m.activityComplete {
		return
	}
	m.activityComplete = true
	if m.Reasoning != nil {
		m.Reasoning.Open = false
	}
	if m.Tools != nil {
		m.Tools.Open = false
		for _, item := range m.Tools.Items {
			item.groupOpen = nil
			if item.Kind == "reasoning" {
				item.Open = false
			}
		}
	}
}

func (m *Message) finishStream() {
	m.finishOutput()
	m.clearAgentRequests()
}

func (m *Message) clearAgentRequests() {
	for _, card := range m.LiveQuestions {
		// Only a successful reply may keep its optional questions actionable.
		if m.outcome != "" && card.ReplyAsMessage && !card.Submitted {
			card.Skipped = true
			clear(card.Answers)
		}
		card.Responder = nil
	}
	if m.Questions != nil {
		m.Questions.Responder = nil
	}
	for _, ap := range m.Approvals {
		if ap.State == ApprovalPending {
			ap.State = ApprovalCancelled
		}
	}
}

func (m *Message) finishOutput() {
	m.stream.Reset()
	m.ThinkingLive = false
	m.completeActivity()
	m.WorkOpen = false
	m.WorkLiveCollapsed = false
	if m.Tools == nil {
		return
	}
	for _, it := range m.Tools.Items {
		if it.Running {
			it.Running = false
			it.Meta = "stopped"
		}
	}
	updateToolGroupLabel(m.Tools)
}

func updateToolGroupLabel(g *ToolCallGroup) {
	if g == nil {
		return
	}
	running := 0
	for _, it := range g.Items {
		if it.Running {
			running++
		}
	}
	n := len(g.Items)
	if running > 0 {
		if n == 1 {
			g.Label = "Using 1 tool"
		} else {
			g.Label = fmt.Sprintf("Using %d tools", n)
		}
		return
	}
	if n == 1 {
		g.Label = "Used 1 tool"
	} else {
		g.Label = fmt.Sprintf("Used %d tools", n)
	}
}

var (
	// shortcut: matches direct gh invocations, including a standard shell wrapper, until a provider reports PR creation explicitly.
	prCreateCommandRe = regexp.MustCompile(`^(?:(?:/[^\s'"]*/)?(?:sh|bash|zsh)[\t ]+-(?:l)?c[\t ]+['"])?(?:/[^\s'"]*/)?gh[\t ]+pr[\t ]+create(?:[\t ]|['"]?$)`)
	prPreviewFlagRe   = regexp.MustCompile(`[\t ]--(?:dry-run|help)(?:[\t =]|['"]?$)`)
	prTitleFlagRe     = regexp.MustCompile(`--title(?:=|\s+)(?:"([^"]+)"|'([^']+)')`)
)

func extractCreatedPR(command, output string) *PRBadge {
	command = strings.TrimSpace(command)
	if !prCreateCommandRe.MatchString(command) || prPreviewFlagRe.MatchString(command) {
		return nil
	}

	// Command output can quote source code or mention an unrelated PR. Only
	// accept the standalone URL returned by the creation command.
	var badge *PRBadge
	for line := range strings.SplitSeq(output, "\n") {
		raw := strings.TrimSpace(line)
		if slug, number, ok := git.ParseGitHubPR(raw); ok {
			if badge != nil && badge.URL != raw {
				return nil
			}
			_, repo, _ := strings.Cut(slug, "/")
			badge = &PRBadge{Repo: repo, Number: number, URL: raw}
		}
	}
	if badge != nil {
		if tm := prTitleFlagRe.FindStringSubmatch(command); tm != nil {
			badge.Title = strings.TrimSpace(tm[1] + tm[2])
		}
	}
	return badge
}

// refreshThreadDiffsAsync re-reads Git status & diffs for a real worktree and
// updates the right-hand Changes inspector (never attaching an inline card).
func (a *App) refreshThreadDiffsAsync(th *Thread, attachToMsg *Message, notify bool) {
	a.refreshThreadDiffsWithBaselineAsync(th, attachToMsg, turnDiffBaseline{}, notify)
}

// openToolFileInRightPanelAsync resolves a clicked tool-row file off the UI
// thread in priority order:
//  1. Live uncommitted diff via git.StatusAndDiffs -> select in th.Files.
//  2. Committed branch diff via git.FileDiffAgainstBase -> display in PreviewFile.
//  3. Unchanged local file on disk -> read-only syntax-highlighted PreviewFile.
//
// Using previewRequestSeq prevents an older slow git call from overwriting a
// newer file click when the user clicks multiple rows rapidly.
func (a *App) openToolFileInRightPanelAsync(th *Thread, ref toolFileRef) {
	if th == nil || !a.engineBackedThread(th) || !a.threadHasGitDiffs(th) {
		return
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	relPath := ref.RelPath
	a.invalidatePreviewRequest()
	reqSeq := a.previewRequestSeq

	a.diffRefreshWG.Add(1)
	go func() {
		defer a.diffRefreshWG.Done()
		ctx := a.lifecycleContext()
		if acquireDiffWorker(ctx) != nil {
			return
		}
		defer releaseDiffWorker()

		var (
			changes   []git.FileChange
			statusErr error
		)
		if isMultiRepo {
			changes, statusErr = git.MultiRepoStatusAndDiffs(ctx, wtPath, multiSubRepos)
		} else {
			changes, statusErr = git.StatusAndDiffs(ctx, wtPath, baseBranch)
		}
		var files []*DiffFile
		matchedIdx := -1
		if statusErr == nil {
			files = buildDiffFiles(changes)
			matchedIdx = findDiffFileIndex(files, relPath)
		}

		var fallbackPreview *DiffFile
		if matchedIdx < 0 {
			var branchCh *git.FileChange
			var branchErr error
			if isMultiRepo {
				branchCh, branchErr = git.MultiRepoFileDiffAgainstBase(ctx, wtPath, multiSubRepos, relPath)
			} else {
				branchCh, branchErr = git.FileDiffAgainstBase(ctx, wtPath, baseBranch, relPath)
			}
			if branchErr == nil && branchCh != nil {
				fallbackPreview = newDiffFile(branchCh.Name, branchCh.Path, branchCh.ChangeKind, branchCh.OldContent, branchCh.NewContent)
			} else if absPath := resolveToolFilePath(wtPath, &ref); absPath != "" {
				fallbackPreview = readLocalPreviewFile(absPath, relPath)
			}
		}

		a.runOnUI(func() {
			if statusErr == nil {
				if a.setThreadDiffsCanonical(th, files) {
					th.Files = files
					th.syncEphemeralSidecar()
				}
			}
			if a.ActiveThreadID != th.ID || reqSeq != a.previewRequestSeq {
				a.markDiff()
				return
			}
			if matchedIdx >= 0 {
				a.clearPreviewFile()
				a.ActiveFileIdx = matchedIdx
			} else if fallbackPreview != nil {
				a.setPreviewFile(th.ID, fallbackPreview)
			}
			a.markDiff()
			a.markChat()
		})
	}()
}

// Share a single budget across desktop refreshes, remote requests and
// turn baselines. Only workers may wait for a slot.
var diffWorkers = make(chan struct{}, 4)

func acquireDiffWorker(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case diffWorkers <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseDiffWorker() { <-diffWorkers }

func buildDiffFiles(changes []git.FileChange) []*DiffFile {
	files := make([]*DiffFile, 0, len(changes))
	for _, ch := range changes {
		files = append(files, newDiffFile(ch.Name, ch.Path, ch.ChangeKind, ch.OldContent, ch.NewContent))
	}
	return files
}

// refreshThreadDiffsWithBaselineAsync refreshes th.Files and attaches a
// self-contained changed-files card to attachToMsg whenever files were actually
// modified or locally committed during the turn — ignoring upstream syncs
// (`git pull`, `git merge --ff-only`, `git checkout`, `git reset`, `git rebase`)
// that move HEAD without local file edits.
func (a *App) refreshThreadDiffsWithBaselineAsync(th *Thread, attachToMsg *Message, baseline turnDiffBaseline, notify bool) {
	if th == nil || !a.engineBackedThread(th) || !a.threadHasGitDiffs(th) {
		return
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	a.diffRefreshWG.Add(1)
	go func() {
		defer a.diffRefreshWG.Done()
		ctx := a.lifecycleContext()
		if acquireDiffWorker(ctx) != nil {
			return
		}
		defer releaseDiffWorker()
		var (
			changes []git.FileChange
			err     error
		)
		if isMultiRepo {
			changes, err = git.MultiRepoStatusAndDiffs(ctx, wtPath, multiSubRepos)
		} else {
			changes, err = git.StatusAndDiffs(ctx, wtPath, baseBranch)
		}
		if err != nil {
			a.postOnUI(func() {
				if notify {
					a.toast(i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()}))
				}
				if a.onDiffRefreshDone != nil {
					a.onDiffRefreshDone()
				}
			})
			return
		}

		var turnChanges []git.FileChange
		if attachToMsg != nil && baseline.Valid {
			if isMultiRepo {
				turnChanges = filterChangedFromBaseline(baseline.Snap, changes)
			} else {
				turnChanges = computeTurnChanges(ctx, wtPath, baseline, changes)
			}
		}

		files := buildDiffFiles(changes)
		snapshot := snapshotChanges(turnChanges, files)
		a.postOnUI(func() {
			if a.setThreadDiffsCanonical(th, files) {
				th.Files = files
				th.syncEphemeralSidecar()
			}
			a.overlaps.nextIdle = time.Time{}
			if snapshot != nil && attachToMsg.InlineDiff == nil {
				changedFiles := coreDiffFilesFromInlineBlock(snapshot)
				if a.setMessageChangedFilesCanonical(th, attachToMsg, changedFiles) {
					attachToMsg.setInlineDiff(snapshot)
					if cur := threadMessageByID(a.threadByID(th.ID), attachToMsg.ID); cur != nil && cur != attachToMsg {
						cur.setInlineDiff(snapshot)
					}
					a.savePreferences()
				}
			}
			if a.canSyncSignals() {
				bumpSig(th.filesRev)
				if th == a.activeThread() && a.shouldShowDiffPanel() {
					a.markDiff()
				}
			}
			if a.onDiffRefreshDone != nil {
				a.onDiffRefreshDone()
			}
		})
	}()
}

type commitSpan struct {
	from string
	to   string
}

// computeTurnChanges derives the exact file changes produced by a turn.
//
// When HEAD moved during the turn, we inspect HEAD's reflog transitions instead
// of blindly diffing beforeHead..HEAD: fast-forward merges, pulls, checkouts,
// resets, and rebases advance HEAD without local authoring and must not
// attribute upstream commits to the turn's Changed Files card.
func computeTurnChanges(ctx context.Context, wtPath string, base turnDiffBaseline, afterChanges []git.FileChange) []git.FileChange {
	afterHead := git.HeadSHA(ctx, wtPath)
	if afterHead == base.Head {
		return filterChangedFromBaseline(base.Snap, afterChanges)
	}

	afterReflogCount := git.HeadReflogCount(ctx, wtPath)
	if afterReflogCount > base.ReflogCount {
		entries := git.HeadReflogRecent(ctx, wtPath, afterReflogCount-base.ReflogCount)
		if len(entries) > 0 && entries[len(entries)-1].SHA == afterHead {
			spans := extractLocalCommitSpans(base.Head, entries)
			if len(spans) == 0 {
				// HEAD only moved via upstream sync / branch switch / reset / rebase.
				// Still surface any uncommitted edits authored after the sync.
				return filterChangedFromBaseline(base.Snap, afterChanges)
			}
			return diffLocalCommitSpans(ctx, wtPath, spans, afterHead, base.Snap, afterChanges)
		}
	}

	// Fallback when reflogs are disabled (core.logAllRefUpdates=false): avoid
	// attributing pre-existing upstream commits whose committer timestamp
	// predates the turn.
	if afterCT, ok := git.CommitTimestamp(ctx, wtPath, afterHead); ok && !base.StartedAt.IsZero() && afterCT < base.StartedAt.Unix()-1 {
		return filterChangedFromBaseline(base.Snap, afterChanges)
	}
	ref := base.Head
	if ref == "" {
		ref = git.EmptyTreeSHA
	}
	committed, err := git.DiffSinceRef(ctx, wtPath, ref)
	if err != nil {
		return filterChangedFromBaseline(base.Snap, afterChanges)
	}
	return filterUnchangedPreexistingDirty(committed, base.Snap, afterChanges)
}

func extractLocalCommitSpans(beforeHead string, entries []git.ReflogEntry) []commitSpan {
	var spans []commitSpan
	prevSHA := beforeHead
	for _, e := range entries {
		if git.IsLocalCommitReflog(e.Subject) {
			from := prevSHA
			if from == "" {
				from = git.EmptyTreeSHA
			}
			if len(spans) > 0 && spans[len(spans)-1].to == prevSHA {
				spans[len(spans)-1].to = e.SHA
			} else {
				spans = append(spans, commitSpan{from: from, to: e.SHA})
			}
		}
		prevSHA = e.SHA
	}
	return spans
}

func diffLocalCommitSpans(ctx context.Context, wtPath string, spans []commitSpan, afterHead string, beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	// Common case: one contiguous local-commit span ending at HEAD (covers
	// single/multi commit, amend, pull-then-commit, and commit+uncommitted edit).
	if len(spans) == 1 && spans[0].to == afterHead {
		committed, err := git.DiffSinceRef(ctx, wtPath, spans[0].from)
		if err != nil {
			return filterChangedFromBaseline(beforeSnap, afterChanges)
		}
		return filterUnchangedPreexistingDirty(committed, beforeSnap, afterChanges)
	}

	// Mixed sequence (e.g. local commit followed by upstream merge/checkout):
	// diff each local span independently so intervening upstream commits stay excluded.
	byPath := make(map[string]git.FileChange)
	var order []string
	upsert := func(list []git.FileChange) {
		for _, ch := range list {
			if _, exists := byPath[ch.Path]; !exists {
				order = append(order, ch.Path)
			}
			byPath[ch.Path] = ch
		}
	}

	endedAtHead := false
	for i, sp := range spans {
		if i == len(spans)-1 && sp.to == afterHead {
			endedAtHead = true
			if committed, err := git.DiffSinceRef(ctx, wtPath, sp.from); err == nil {
				upsert(filterUnchangedPreexistingDirty(committed, beforeSnap, afterChanges))
			}
			continue
		}
		if committed, err := git.DiffBetweenRefs(ctx, wtPath, sp.from, sp.to); err == nil {
			upsert(committed)
		}
	}
	if !endedAtHead {
		upsert(filterChangedFromBaseline(beforeSnap, afterChanges))
	}

	out := make([]git.FileChange, 0, len(order))
	for _, p := range order {
		out = append(out, byPath[p])
	}
	return out
}

func filterChangedFromBaseline(beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	changedSet := make(map[string]struct{})
	for _, p := range diffChangedPaths(beforeSnap, afterChanges) {
		changedSet[p] = struct{}{}
	}
	var out []git.FileChange
	for _, ch := range afterChanges {
		if _, ok := changedSet[ch.Path]; ok {
			out = append(out, ch)
		}
	}
	return out
}

// filterUnchangedPreexistingDirty excludes files that were already dirty before
// the turn AND remain uncommitted with the exact same content signature after
// the turn (so unrelated pre-existing edits aren't swept into a committed turn).
func filterUnchangedPreexistingDirty(committed []git.FileChange, beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	if len(beforeSnap) == 0 || len(afterChanges) == 0 {
		return committed
	}
	stillUnchanged := make(map[string]struct{})
	for _, ch := range afterChanges {
		if prevSig, existed := beforeSnap[ch.Path]; existed && fileChangeSignature(ch) == prevSig {
			stillUnchanged[ch.Path] = struct{}{}
		}
	}
	if len(stillUnchanged) == 0 {
		return committed
	}
	out := make([]git.FileChange, 0, len(committed))
	for _, ch := range committed {
		if _, skip := stillUnchanged[ch.Path]; !skip {
			out = append(out, ch)
		}
	}
	return out
}

func fileChangeSignature(ch git.FileChange) string {
	h := sha256.New()
	_, _ = h.Write([]byte(ch.ChangeKind))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(ch.OldContent))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(ch.NewContent))
	return hex.EncodeToString(h.Sum(nil))
}

func fileChangesSnapshot(changes []git.FileChange) map[string]string {
	snap := make(map[string]string, len(changes))
	for _, ch := range changes {
		snap[ch.Path] = fileChangeSignature(ch)
	}
	return snap
}

func diffChangedPaths(before map[string]string, after []git.FileChange) []string {
	var changed []string
	for _, ch := range after {
		sig := fileChangeSignature(ch)
		if prev, ok := before[ch.Path]; !ok || prev != sig {
			changed = append(changed, ch.Path)
		}
	}
	return changed
}

func (a *App) commitAndPushThread(th *Thread, message string, push bool) {
	if th == nil || !a.threadCanCommit(th) {
		return
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = th.Title
	}
	if !a.engineBackedThread(th) {
		if push {
			a.toast(a.tf("toast.committed", map[string]any{"branch": th.Branch}))
		} else {
			a.toast(a.tf("toast.committedLocal", map[string]any{"branch": th.Branch}))
		}
		return
	}
	wt := th.WorktreePath
	branch := th.Branch
	reply := th.latestReply()
	go func() {
		summary, pushed, err := git.CommitWithPushStatus(context.Background(), wt, branch, msg, push)
		a.runOnUI(func() {
			if err != nil {
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+err.Error())
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()})
				return
			}
			th.TerminalLogs = append(th.TerminalLogs, "✓ "+summary)
			a.pendingToast = summary
			if pushed {
				a.watchCI(th, reply, nil, branch, "")
			}
			a.refreshThreadDiffsAsync(th, nil, false)
		})
	}()
}

func (a *App) openThreadInIDE(th *Thread) {
	if th == nil || !a.engineBackedThread(th) || !th.hasWorkspaceDir() {
		return
	}
	if err := git.OpenInEditor(a.ExternalEditor, th.WorktreePath); err != nil {
		a.toast(a.tf("toast.editorError", map[string]any{"err": err.Error()}))
	}
}

func (a *App) setThreadSession(th *Thread, sessionID string) {
	if th == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || (sessionID == th.SessionID && !th.ForkPending) {
		return
	}
	prev := th.SessionID
	if updated, ok := a.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadSession(context.Background(), th.ID, sessionID, false)
	}); !ok {
		return
	} else {
		applyThreadSessionView(th, updated)
		a.refreshThreadGoalSupport(th)
	}
	if prev != "" && prev != sessionID {
		a.discardGoalControls(th, true)
		th.pendingGoal = ""
	}
	th.goalUnsupported, th.resumeOnQuota = false, false
	th.goalFallback = ""
	th.SessionMode = ""
	if a.engineBackedThread(th) {
		a.savePreferences()
	}
	a.markChat()
}

// handleHookEvent processes the host/registry-owned hook events that belong to
// the desktop UI: bot PreToolUse cards, TUI session-token Stop sync, and
// informational Stop/Notification hooks. Adapter-owned blocking approvals for
// non-Cove sessions flow through handleOutOfBandInteraction instead.
func (a *App) handleHookEvent(ev agent.HookEvent) {
	if a == nil {
		return
	}
	a.postOnUI(func() {
		resolveDeny := func() {
			// Blocking PreToolUse?wait=1 hooks wait until ResolveApproval is called;
			// resolve denial on any early return so the HTTP request never deadlocks.
			if ev.Blocking && ev.ApprovalID != "" {
				a.resolveHostHookApproval(ev.ApprovalID, false)
			}
		}
		if strings.HasPrefix(ev.ThreadID, "bot::") || strings.HasPrefix(ev.ThreadID, "bot-wk::") || strings.HasPrefix(ev.ThreadID, "bot-grp::") {
			a.handleBotHookPreToolUse(ev)
			return
		}
		th := a.threadByID(ev.ThreadID)
		if strings.EqualFold(ev.EventName, "Stop") && th != nil {
			if eng := a.engineSnapshot(); eng != nil {
				go eng.MarkExternalSessionStopped(th.ID, ev.Message)
			}
		}
		if ev.SessionToken != "" {
			// A closing terminal can report Stop after a new launch in the same tab.
			if th != nil && th.agentTermToken == ev.SessionToken && strings.EqualFold(ev.EventName, "Stop") {
				a.setThreadSession(th, strings.TrimSpace(ev.SessionID))
				for _, p := range a.Panes {
					if tab := p.currentTab(); tab != nil && tab.ThreadID == th.ID && tab.ViewMode == 0 {
						a.syncThreadFromTUIAsync(th, false)
						break
					}
				}
			}
			resolveDeny()
			return
		}
		locale := a.currentLocaleTag()
		msg := ev.Message
		if msg == "" {
			msg = ev.Command
		}
		if msg != "" && th != nil {
			th.appendTerminalLog("[hook] " + msg)
			a.toast(i18n.Tf(locale, "reply.hookNotification", map[string]any{
				"event": ev.EventName,
				"msg":   msg,
			}))
			if a.canSyncSignals() {
				bumpSig(th.terminalRev)
			}
		}
		resolveDeny()
	})
}

func (a *App) runFallbackShellCommand(th *Thread, cmdLine string) {
	if th == nil {
		return
	}
	th.TerminalLogs = append(th.TerminalLogs, "$ "+cmdLine)
	if !a.engineBackedThread(th) || a.Runner == nil {
		th.TerminalLogs = append(th.TerminalLogs, "✓ exited 0 (in "+th.WorktreePath+")")
		return
	}
	wt := a.effectiveWorkDir(th)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := process.ShellCommand(ctx, cmdLine)
		cmd.Dir = wt
		out, err := cmd.CombinedOutput()
		a.runOnUI(func() {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if line != "" {
					th.TerminalLogs = append(th.TerminalLogs, line)
				}
			}
			if err != nil {
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+err.Error())
			} else {
				th.TerminalLogs = append(th.TerminalLogs, "✓ exited 0")
			}
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		})
	}()
}

// isCLIInstalled reports whether provider's binary was found on PATH (defaults
// to true when CLI detection has not been populated in headless tests).
func (a *App) isCLIInstalled(p Provider) (known bool, installed bool) {
	if len(a.CLIStatus) == 0 {
		return false, true
	}
	st, ok := a.CLIStatus[agent.Provider(p)]
	if !ok {
		return false, true
	}
	return true, st.Installed
}

func (a *App) checkAgentCLI(p Provider) bool {
	_, installed := a.isCLIInstalled(p)
	if !installed {
		a.toast(a.agentUnavailableLabel(p))
	}
	return installed
}

func (th *Thread) closeAgentTUI() <-chan struct{} {
	th.cancelPendingTUISync()
	hadTUI := th.cancelTUIStart != nil || th.AgentTerm != nil
	if th.cancelTUIStart != nil {
		th.cancelTUIStart()
		th.cancelTUIStart = nil
	}
	th.agentTermToken = ""
	if hadTUI {
		// Any turns written inside the TUI invalidate warm pooled ACP workers.
		th.cacheGeneration = rand.Text()
	}
	if th.AgentTerm == nil {
		th.syncEphemeralSidecar()
		return nil
	}
	th.sessionRelease = th.AgentTerm.Done()
	th.AgentTerm.Close()
	th.AgentTerm = nil
	th.syncEphemeralSidecar()
	return th.sessionRelease
}

func (a *App) needsTUISession(th *Thread) bool {
	return th != nil && a.engineBackedThread(th) && len(th.Messages) > 0 && th.SessionID == ""
}

// ensureAgentTUI launches (or restarts) the interactive CLI TUI inside a
// dedicated libghostty-vt PTY for th, resuming th.SessionID when present.
func (a *App) ensureAgentTUI(th *Thread, restart bool) {
	if th == nil || th.ForkPending || a.isRemovingWorktree(th) {
		return
	}
	if busy, _ := threadActiveRun(th); busy {
		return
	}
	// Only an explicit new-session action may start over an existing chat.
	if !restart && a.needsTUISession(th) {
		return
	}
	if restart {
		th.closeAgentTUI()
	}
	if th.AgentTerm != nil || th.cancelTUIStart != nil {
		return
	}
	th.cancelPendingTUISync()
	th.tuiUsed = true
	if restart || th.tuiStartedAt.IsZero() {
		th.tuiStartedAt = time.Now()
		if a.engineBackedThread(th) && a.PrefsPath != "" {
			a.savePreferences()
		}
	}
	th.syncEphemeralSidecar()
	// Release any warm pooled ACP worker before the interactive TUI mutates
	// the session on disk, and force subsequent Chat turns to reload fresh.
	a.closeThreadAgentWorker(th.ID)
	if j := a.backgroundRunJournal(); j != nil && a.engineBackedThread(th) {
		j.CloseThread(th.ID)
	}
	th.cacheGeneration = rand.Text()

	dir := a.effectiveWorkDir(th)
	req := agent.RunRequest{
		Provider:     agent.Provider(th.Provider),
		WorktreePath: expandHome(th.WorktreePath),
		SessionID:    th.SessionID,
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.ServiceTier,
		Mode:         th.Mode,
		ThreadID:     th.ID,
	}
	if catalog := a.modeCatalog(th.Provider, dir); catalog != nil && len(catalog.modes) > 0 {
		req.WorkspaceModes = append([]agent.PermissionOption(nil), catalog.modes...)
	}

	// Show the command preview while the background launch resolves any
	// installation-dependent arguments.
	previewSpec, _ := agent.BuildInteractiveCommand(req, false)
	th.AgentTermCmd = previewSpec.Display
	th.syncEphemeralSidecar()

	open := a.openAgentTerminal
	if open == nil || th.WorktreeCreating {
		return
	}

	var sessionToken string
	var env []string
	if threadURL := a.hookThreadURLFor(string(req.Provider), th.ID); threadURL != "" {
		if req.Provider == agent.ProviderClaude {
			sessionToken = rand.Text()
			req.HookURL = appendHookQuery(threadURL, "tui", sessionToken)
		}
		env = append(env,
			"COVE_HOOK_URL="+threadURL,
			"COVE_THREAD_ID="+th.ID,
		)
	}
	cli := a.CLIStatus[req.Provider]
	if cli.InWSL() {
		req.WorktreePath = dir
	}
	ctx, cancel := context.WithCancel(context.Background())
	th.cancelTUIStart = cancel
	th.AgentTermErr = ""
	th.syncEphemeralSidecar()
	released := th.sessionRelease

	// CLI lookup and Ghostty library loading can block the window's event loop.
	go func() {
		if released != nil {
			select {
			case <-released:
			case <-ctx.Done():
				return
			}
		}
		spec, err := cli.BuildInteractiveCommand(req)
		if ctx.Err() != nil {
			return
		}
		var term *terminal.Terminal
		var stopClosing func() bool
		if err == nil {
			term, err = open(dir, spec.Command, append(env, spec.Env...))
			if term != nil {
				// The terminal can start before the UI takes ownership. Release it
				// on cancellation even if the window stops processing updates.
				stopClosing = context.AfterFunc(ctx, func() { term.Close() })
			}
		}
		a.runOnUI(func() {
			if ctx.Err() != nil {
				return
			}
			th.cancelTUIStart = nil
			if spec.Display != "" {
				th.AgentTermCmd = spec.Display
			}
			if err != nil {
				cancel()
				th.AgentTermErr = err.Error()
				th.syncEphemeralSidecar()
				a.toast(i18n.Tf(a.currentLocaleTag(), "toast.tuiError", map[string]any{"err": err.Error()}))
				return
			}
			if term != nil {
				stopClosing()
				// Font preferences can change while the terminal is opening.
				term.SetFont(terminal.Font{Family: a.EffectiveMonoFont()})
			}
			cancel()
			th.AgentTerm = term
			th.agentTermToken = sessionToken
			th.TerminalLogs = append(th.TerminalLogs, "$ "+spec.Display)
			th.syncEphemeralSidecar()
			if term != nil {
				doneCh := term.Done()
				go func() {
					select {
					case <-doneCh:
					case <-a.lifecycleContext().Done():
						return
					}
					a.postOnUI(func() {
						if a.threadByID(th.ID) != th {
							return
						}
						if th.AgentTerm == term {
							th.AgentTerm = nil
							th.agentTermToken = ""
							th.cacheGeneration = rand.Text()
							th.syncEphemeralSidecar()
							a.markChat()
						}
						a.syncThreadFromTUIAsync(th, false)
					})
				}()
			}
		})
	}()
}
