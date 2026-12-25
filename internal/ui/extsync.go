package coveui

import (
	"context"
	"cove/internal/core"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cove/internal/extsync"
)

// ExternalSyncSummary counts items created or updated during one pull from
// Orca and/or T3 Code.
type ExternalSyncSummary struct {
	ReposAdded     int
	ThreadsAdded   int
	ThreadsUpdated int
}

// ExternalSyncState tracks local discovery and async one-way pull progress.
type ExternalSyncState struct {
	Syncing      bool
	ActiveSource extsync.Source
	Sources      []extsync.SourceStatus
	LastSummary  *ExternalSyncSummary
	LastError    string
	LastSyncedAt time.Time
}

func (a *App) externalSyncOptions() extsync.Options {
	return extsync.Options{
		OrcaDataDir:     strings.TrimSpace(a.ExternalSyncOrcaPath),
		T3CodeHome:      strings.TrimSpace(a.ExternalSyncT3CodePath),
		SkipOrcaFolders: a.ExternalSyncSkipOrcaFolders,
		IncludeArchived: a.ExternalSyncIncludeArchived,
	}
}

// RefreshExternalSyncSources probes local Orca and T3 Code installations off
// the UI frame and caches their availability for Settings.
func (a *App) RefreshExternalSyncSources() {
	opts := a.externalSyncOptions()
	detectFn := a.externalSyncDetectFunc
	if detectFn == nil {
		detectFn = extsync.Detect
	}
	go func() {
		statuses := detectFn(opts)
		a.runOnUI(func() {
			a.ExternalSync.Sources = statuses
			a.markSettings()
		})
	}()
}

// externalSourceStatus returns the cached discovery status for a source,
// falling back to an undetected stub until RefreshExternalSyncSources completes.
func (a *App) externalSourceStatus(src extsync.Source) extsync.SourceStatus {
	for _, s := range a.ExternalSync.Sources {
		if s.Source == src {
			return s
		}
	}
	return extsync.SourceStatus{Source: src}
}

// TriggerExternalSync runs a read-only one-way pull from Orca, T3 Code, or both
// (when source == "") on a background goroutine, then merges discovered projects
// and sessions into App on the UI thread.
func (a *App) TriggerExternalSync(source extsync.Source) {
	if a.ExternalSync.Syncing {
		return
	}
	opts := a.externalSyncOptions()
	pullFn := a.externalSyncPullFunc
	if pullFn == nil {
		pullFn = func(ctx context.Context, src extsync.Source, o extsync.Options) extsync.Snapshot {
			if src == "" {
				return extsync.PullAll(ctx, o)
			}
			return extsync.PullSource(ctx, src, o)
		}
	}

	a.ExternalSync.Syncing = true
	a.ExternalSync.ActiveSource = source
	a.ExternalSync.LastError = ""
	a.markSettings()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		snap := pullFn(ctx, source, opts)

		a.runOnUI(func() {
			a.ExternalSync.Syncing = false
			a.ExternalSync.ActiveSource = ""
			a.mergeExternalSourceStatuses(snap.Sources)

			var errs []string
			for _, st := range snap.Sources {
				if st.Err != "" {
					errs = append(errs, st.Err)
				}
			}
			summary := a.applyExternalSnapshot(snap)
			a.ExternalSync.LastSummary = &summary
			a.ExternalSync.LastError = strings.Join(errs, "; ")
			a.ExternalSync.LastSyncedAt = time.Now()
			a.markSettings()
		})
	}()
}

func (a *App) mergeExternalSourceStatuses(incoming []extsync.SourceStatus) {
	if len(incoming) == 0 {
		return
	}
	if len(a.ExternalSync.Sources) == 0 {
		a.ExternalSync.Sources = append([]extsync.SourceStatus(nil), incoming...)
		return
	}
	for _, inc := range incoming {
		replaced := false
		for i := range a.ExternalSync.Sources {
			if a.ExternalSync.Sources[i].Source == inc.Source {
				a.ExternalSync.Sources[i] = inc
				replaced = true
				break
			}
		}
		if !replaced {
			a.ExternalSync.Sources = append(a.ExternalSync.Sources, inc)
		}
	}
}

func normalizeDirPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(expandHome(p))
}

func shortenHomeDisplay(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	home = filepath.Clean(home)
	clean := filepath.Clean(p)
	if clean == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(clean, home+string(filepath.Separator)); ok {
		return "~" + string(filepath.Separator) + rest
	}
	return p
}

func isExistingDir(p string) bool {
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func isSupportedProvider(p Provider) bool {
	if p == "" {
		return false
	}
	for _, m := range availableModels {
		if m.Provider == p {
			return true
		}
	}
	return false
}

func externalMessagesInput(src []extsync.MessageSnapshot) []core.ExternalMessageInput {
	if len(src) == 0 {
		return nil
	}
	out := make([]core.ExternalMessageInput, 0, len(src))
	for _, sm := range src {
		msg := core.ExternalMessageInput{
			ID:             sm.ID,
			IsUser:         sm.IsUser,
			Text:           sm.Text,
			ReasoningSteps: append([]string(nil), sm.ReasoningSteps...),
		}
		for _, t := range sm.Tools {
			msg.Tools = append(msg.Tools, core.ExternalToolInput{
				ID:       t.ID,
				Kind:     t.Kind,
				Label:    t.Label,
				Command:  t.Command,
				Detail:   t.Detail,
				ExitCode: t.ExitCode,
				Failed:   t.Failed,
			})
		}
		out = append(out, msg)
	}
	return out
}

// applyExternalSnapshot merges one-way pulled repos and threads idempotently
// into Cove's workspace state through typed Engine operations without
// overwriting local Cove edits or running turns.
func (a *App) applyExternalSnapshot(snap extsync.Snapshot) ExternalSyncSummary {
	var summary ExternalSyncSummary
	if len(snap.Repos) == 0 && len(snap.Threads) == 0 {
		return summary
	}
	ws := a.workspaceAdapter()

	// Build lookup maps for existing non-demo repos by ID.
	repoIDByExt := make(map[string]string)
	repoIDByPath := make(map[string]string)
	indexRepos := func() {
		repoIDByExt = make(map[string]string)
		repoIDByPath = make(map[string]string)
		for _, r := range a.workspaceReader().Repos() {
			if !a.engineBackedRepoID(r.ID) {
				continue
			}
			if r.ExternalSource != "" && r.ExternalID != "" {
				repoIDByExt[r.ExternalSource+"\x00"+r.ExternalID] = r.ID
			}
			if np := normalizeDirPath(r.Path); np != "" {
				repoIDByPath[np] = r.ID
			}
		}
	}
	indexRepos()

	var newRepoIDs []string
	ensureRepo := func(src extsync.Source, extID, name, rawPath string, nonGit bool) (string, bool) {
		np := normalizeDirPath(rawPath)
		if !isExistingDir(np) {
			return "", false
		}
		extKey := string(src) + "\x00" + extID
		if extID != "" {
			if id, ok := repoIDByExt[extKey]; ok {
				return id, true
			}
		}
		if id, ok := repoIDByPath[np]; ok {
			if cr, err := a.workspaceReader().RepoByID(id); err == nil && cr.ExternalSource == "" && extID != "" {
				cr.ExternalSource = string(src)
				cr.ExternalID = extID
				if out, err := a.upsertRepoCanonical(cr); err == nil {
					repoIDByExt[extKey] = out.ID
				}
			}
			return id, true
		}
		if strings.TrimSpace(name) == "" {
			name = filepath.Base(np)
		}
		base := a.DefaultBaseBranch
		if base == "" {
			base = "main"
		}
		var branches []string
		if !nonGit {
			branches = []string{base}
		} else {
			base = ""
		}
		cr := core.Repo{
			ID:             a.nextID("repo"),
			Name:           strings.TrimSpace(name),
			Path:           np,
			BaseBranch:     base,
			Branches:       branches,
			NonGit:         nonGit,
			ExternalSource: string(src),
			ExternalID:     extID,
		}
		// Strip demo seed fixtures before adding the first real imported repo.
		if summary.ReposAdded == 0 && summary.ThreadsAdded == 0 {
			a.clearDemoData()
			indexRepos()
		}
		a.ensureEngine()
		out, err := ws.adoptRealRepo(context.Background(), cr)
		if err != nil {
			return "", false
		}
		if extID != "" {
			repoIDByExt[extKey] = out.ID
		}
		repoIDByPath[np] = out.ID
		newRepoIDs = append(newRepoIDs, out.ID)
		summary.ReposAdded++
		return out.ID, true
	}

	// 1. Merge projects / repos.
	for _, r := range snap.Repos {
		ensureRepo(r.Source, r.ExternalID, r.Name, r.Path, r.NonGit)
	}

	// Build lookup maps for existing canonical threads.
	threadByExt := make(map[string]string)
	threadBySession := make(map[string]string)
	for _, id := range a.workspaceReader().ThreadIDs() {
		if !a.engineOwnsThreadID(id) {
			continue
		}
		th, err := a.workspaceReader().ThreadByID(id)
		if err != nil {
			continue
		}
		if th.ExternalSource != "" && th.ExternalID != "" {
			threadByExt[th.ExternalSource+"\x00"+th.ExternalID] = id
		}
		if th.SessionID != "" {
			threadBySession[th.SessionID+"\x00"+normalizeDirPath(th.WorktreePath)] = id
		}
	}

	var newThreadIDs []string
	for _, ext := range snap.Threads {
		wtPath := normalizeDirPath(ext.WorktreePath)
		repoPath := normalizeDirPath(ext.RepoPath)
		if wtPath == "" {
			wtPath = repoPath
		}
		if !isExistingDir(wtPath) {
			continue
		}

		// Resolve parent repo (creating it on demand if its directory exists).
		var repoID string
		var repo *Repo
		extRepoKey := string(ext.Source) + "\x00" + ext.RepoExternalID
		if ext.RepoExternalID != "" {
			if id, ok := repoIDByExt[extRepoKey]; ok {
				repoID = id
				repo = a.repoByID(id)
			}
		}
		if repo == nil && repoPath != "" {
			if id, ok := repoIDByPath[repoPath]; ok {
				repoID = id
				repo = a.repoByID(id)
			}
		}
		if repo == nil && repoPath != "" && isExistingDir(repoPath) {
			if id, ok := ensureRepo(ext.Source, ext.RepoExternalID, filepath.Base(repoPath), repoPath, false); ok {
				repoID = id
				repo = a.repoByID(id)
			}
		}

		wsMode := WorkspaceWorktree
		if ext.IsMainRepo || (repo != nil && normalizeDirPath(repo.Path) == wtPath) {
			wsMode = WorkspaceMainRepo
		}

		extUpdated := ""
		if !ext.UpdatedAt.IsZero() {
			extUpdated = ext.UpdatedAt.UTC().Format(time.RFC3339Nano)
		}

		// Match existing thread by external identity or native session ID in the same directory.
		extKey := string(ext.Source) + "\x00" + ext.ExternalID
		existingID := threadByExt[extKey]
		if existingID == "" && ext.NativeSessionID != "" {
			existingID = threadBySession[ext.NativeSessionID+"\x00"+wtPath]
		}

		if existingID != "" {
			result, err := a.workspaceMutator().SyncExternalThread(context.Background(), existingID, core.ExternalThreadSyncInput{
				Title:             ext.Title,
				Branch:            ext.Branch,
				ModelID:           ext.ModelID,
				ModelLabel:        modelLabelFor(Provider(ext.Provider)),
				Effort:            ext.Effort,
				ServiceTier:       ext.ServiceTier,
				NativeSessionID:   ext.NativeSessionID,
				ExternalSource:    string(ext.Source),
				ExternalID:        ext.ExternalID,
				ExternalUpdatedAt: extUpdated,
				UpdatedAt:         ext.UpdatedAt,
				Messages:          externalMessagesInput(ext.Messages),
			})
			if err != nil {
				a.reportMutationFailure(a.threadByID(existingID), err)
				continue
			}
			if result.Updated {
				a.renderThreadFromEngine(existingID)
				if result.Thread.ExternalSource != "" {
					threadByExt[extKey] = existingID
				}
				if result.Thread.SessionID != "" {
					threadBySession[result.Thread.SessionID+"\x00"+wtPath] = existingID
				}
				summary.ThreadsUpdated++
			}
			continue
		}

		// Create a new Cove thread from the external snapshot.
		if summary.ReposAdded == 0 && summary.ThreadsAdded == 0 {
			a.clearDemoData()
		}
		prov := Provider(ext.Provider)
		if !isSupportedProvider(prov) {
			models := a.enabledModels()
			prov = models[0].Provider
		}
		baseBranch := a.DefaultBaseBranch
		if repo != nil && repo.BaseBranch != "" {
			baseBranch = repo.BaseBranch
		}
		title := strings.TrimSpace(ext.Title)
		if title == "" {
			if ext.Branch != "" {
				title = ext.Branch
			} else {
				title = filepath.Base(wtPath)
			}
		}
		repoName := ""
		if repo != nil {
			repoName = repo.Name
		}
		out, err := a.workspaceMutator().ImportExternalThread(context.Background(), core.ExternalThreadInput{
			ID:                a.nextID("th"),
			RepoID:            repoID,
			RepoName:          repoName,
			Title:             title,
			Branch:            ext.Branch,
			BaseBranch:        baseBranch,
			WorktreePath:      wtPath,
			Workspace:         string(wsMode),
			Provider:          string(prov),
			ModelID:           ext.ModelID,
			ModelLabel:        modelLabelFor(prov),
			Effort:            ext.Effort,
			ServiceTier:       ext.ServiceTier,
			SessionID:         ext.NativeSessionID,
			PermissionMode:    string(a.defaultModeFor(prov)),
			Pinned:            ext.Pinned,
			ExternalSource:    string(ext.Source),
			ExternalID:        ext.ExternalID,
			ExternalUpdatedAt: extUpdated,
			UpdatedAt:         ext.UpdatedAt,
			Messages:          externalMessagesInput(ext.Messages),
		})
		if err != nil {
			a.reportMutationFailure(nil, err)
			continue
		}
		a.renderThreadFromEngine(out.ID)
		threadByExt[extKey] = out.ID
		if out.SessionID != "" {
			threadBySession[out.SessionID+"\x00"+wtPath] = out.ID
		}
		newThreadIDs = append(newThreadIDs, out.ID)
		summary.ThreadsAdded++
	}

	if summary.ReposAdded > 0 || summary.ThreadsAdded > 0 || summary.ThreadsUpdated > 0 {
		a.savePreferences()
		a.markSidebar()
		a.markChat()
		if a.Win != nil && a.Runner != nil {
			for _, id := range newRepoIDs {
				if r := a.repoByID(id); r != nil {
					a.syncRealRepoAsync(*r)
				}
			}
			for _, id := range newThreadIDs {
				if th := a.threadByID(id); th != nil && a.threadHasGitDiffs(th) {
					a.refreshThreadDiffsAsync(th, nil, false)
				}
			}
		}
	}

	return summary
}
