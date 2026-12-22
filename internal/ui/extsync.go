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

// applyExternalSnapshot merges one-way pulled repos and threads idempotently
// into Cove's workspace state without overwriting local Cove edits or running turns.
func (a *App) applyExternalSnapshot(snap extsync.Snapshot) ExternalSyncSummary {
	var summary ExternalSyncSummary
	if len(snap.Repos) == 0 && len(snap.Threads) == 0 {
		return summary
	}

	// Build lookup maps for existing non-demo repos.
	repoIdxByExt := make(map[string]int, len(a.Repos))
	repoIdxByPath := make(map[string]int, len(a.Repos))
	for i, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		if r.ExternalSource != "" && r.ExternalID != "" {
			repoIdxByExt[r.ExternalSource+"\x00"+r.ExternalID] = i
		}
		if np := normalizeDirPath(r.Path); np != "" {
			repoIdxByPath[np] = i
		}
	}

	var newRepos []Repo
	ensureRepo := func(src extsync.Source, extID, name, rawPath string, nonGit bool) (string, bool) {
		np := normalizeDirPath(rawPath)
		if !isExistingDir(np) {
			return "", false
		}
		extKey := string(src) + "\x00" + extID
		if extID != "" {
			if idx, ok := repoIdxByExt[extKey]; ok {
				return a.Repos[idx].ID, true
			}
		}
		if idx, ok := repoIdxByPath[np]; ok {
			if a.Repos[idx].ExternalSource == "" && extID != "" {
				a.Repos[idx].ExternalSource = string(src)
				a.Repos[idx].ExternalID = extID
				repoIdxByExt[extKey] = idx
				a.persistEngineRepo(a.Repos[idx])
			}
			return a.Repos[idx].ID, true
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
		r := Repo{
			ID:             a.nextID("repo"),
			Name:           strings.TrimSpace(name),
			Path:           np,
			BaseBranch:     base,
			Branches:       branches,
			NonGit:         nonGit,
			ExternalSource: string(src),
			ExternalID:     extID,
			IsDemo:         false,
		}
		// Strip demo seed fixtures before adding the first real imported repo.
		if summary.ReposAdded == 0 && summary.ThreadsAdded == 0 {
			a.clearDemoData()
			// Re-index existing repos after clearing demo entries.
			repoIdxByExt = make(map[string]int, len(a.Repos))
			repoIdxByPath = make(map[string]int, len(a.Repos))
			for i, ex := range a.Repos {
				if ex.ExternalSource != "" && ex.ExternalID != "" {
					repoIdxByExt[ex.ExternalSource+"\x00"+ex.ExternalID] = i
				}
				if p := normalizeDirPath(ex.Path); p != "" {
					repoIdxByPath[p] = i
				}
			}
		}
		a.Repos = append(a.Repos, r)
		a.persistEngineRepo(r)
		idx := len(a.Repos) - 1
		if extID != "" {
			repoIdxByExt[extKey] = idx
		}
		repoIdxByPath[np] = idx
		newRepos = append(newRepos, r)
		summary.ReposAdded++
		return r.ID, true
	}

	// 1. Merge projects / repos.
	for _, r := range snap.Repos {
		ensureRepo(r.Source, r.ExternalID, r.Name, r.Path, r.NonGit)
	}

	// Build lookup maps for existing threads.
	threadByExt := make(map[string]*Thread, len(a.Threads))
	threadBySession := make(map[string]*Thread, len(a.Threads))
	for _, th := range a.Threads {
		if th.IsDemo {
			continue
		}
		if th.ExternalSource != "" && th.ExternalID != "" {
			threadByExt[th.ExternalSource+"\x00"+th.ExternalID] = th
		}
		if th.SessionID != "" {
			threadBySession[th.SessionID+"\x00"+normalizeDirPath(th.WorktreePath)] = th
		}
	}

	var newThreads []*Thread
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
			if idx, ok := repoIdxByExt[extRepoKey]; ok {
				repoID = a.Repos[idx].ID
				repo = &a.Repos[idx]
			}
		}
		if repo == nil && repoPath != "" {
			if idx, ok := repoIdxByPath[repoPath]; ok {
				repoID = a.Repos[idx].ID
				repo = &a.Repos[idx]
			}
		}
		if repo == nil && repoPath != "" && isExistingDir(repoPath) {
			if id, ok := ensureRepo(ext.Source, ext.RepoExternalID, filepath.Base(repoPath), repoPath, false); ok {
				repoID = id
				for i := range a.Repos {
					if a.Repos[i].ID == id {
						repo = &a.Repos[i]
						break
					}
				}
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
		existing := threadByExt[extKey]
		if existing == nil && ext.NativeSessionID != "" {
			existing = threadBySession[ext.NativeSessionID+"\x00"+wtPath]
		}

		if existing != nil {
			// Never mutate an actively streaming turn in Cove.
			if existing.Status == StatusRunning || existing.runningMessage != nil {
				continue
			}
			changed := false
			transcriptChanged := false
			if existing.ExternalSource == "" {
				existing.ExternalSource = string(ext.Source)
				existing.ExternalID = ext.ExternalID
				threadByExt[extKey] = existing
				changed = true
			}
			if existing.SessionID == "" && ext.NativeSessionID != "" {
				existing.SessionID = ext.NativeSessionID
				threadBySession[existing.SessionID+"\x00"+wtPath] = existing
				changed = true
			}
			if existing.Branch == "" && ext.Branch != "" {
				existing.Branch = ext.Branch
				changed = true
			}
			if existing.ModelID == "" && ext.ModelID != "" {
				existing.ModelID = ext.ModelID
				changed = true
			}
			if existing.Effort == "" && ext.Effort != "" {
				existing.Effort = ext.Effort
				changed = true
			}
			if existing.ServiceTier == "" && ext.ServiceTier != "" {
				existing.ServiceTier = ext.ServiceTier
				changed = true
			}
			if existing.CustomTitle == "" && ext.Title != "" && existing.Title != ext.Title {
				existing.Title = ext.Title
				changed = true
			}
			// Refresh transcript only when the user has not appended local Cove turns
			// beyond what was previously synced from the external workspace.
			localUntouched := len(existing.Messages) == 0 || len(existing.Messages) <= existing.ExternalMsgCount
			if localUntouched && len(ext.Messages) > 0 {
				hasNewer := len(ext.Messages) > len(existing.Messages) ||
					(extUpdated != "" && extUpdated != existing.ExternalUpdatedAt && len(ext.Messages) >= len(existing.Messages))
				if hasNewer {
					existing.Messages = a.buildImportedMessages(ext.Messages)
					existing.ExternalMsgCount = len(existing.Messages)
					existing.ExternalUpdatedAt = extUpdated
					bumpSig(existing.turnRev)
					changed = true
					transcriptChanged = true
				}
			}
			if changed {
				if !existing.IsDemo {
					a.prepareEngineThreadForTurn(existing)
					patch := core.ThreadPatch{}
					if existing.ExternalSource != "" {
						v := existing.ExternalSource
						patch.ExternalSource = &v
					}
					if existing.ExternalID != "" {
						v := existing.ExternalID
						patch.ExternalID = &v
					}
					if existing.ExternalUpdatedAt != "" {
						v := existing.ExternalUpdatedAt
						patch.ExternalUpdatedAt = &v
					}
					if existing.ExternalMsgCount != 0 {
						v := existing.ExternalMsgCount
						patch.ExternalMsgCount = &v
					}
					a.persistEngineThreadPatch(existing, patch)
					if transcriptChanged {
						a.persistEngineThreadTranscript(existing)
					}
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
		msgs := a.buildImportedMessages(ext.Messages)
		th := &Thread{
			ID:                a.nextID("th"),
			RepoID:            repoID,
			Title:             title,
			Branch:            ext.Branch,
			BaseBranch:        baseBranch,
			WorktreePath:      wtPath,
			Workspace:         wsMode,
			Provider:          prov,
			ModelID:           ext.ModelID,
			Effort:            ext.Effort,
			ServiceTier:       ext.ServiceTier,
			ModelLabel:        modelLabelFor(prov),
			SessionID:         ext.NativeSessionID,
			Mode:              a.defaultModeFor(prov),
			Status:            StatusReady,
			Pinned:            ext.Pinned,
			IsDemo:            false,
			Messages:          msgs,
			ExternalSource:    string(ext.Source),
			ExternalID:        ext.ExternalID,
			ExternalUpdatedAt: extUpdated,
			ExternalMsgCount:  len(msgs),
		}
		a.Threads = append(a.Threads, th)
		a.registerEngineThread(th)
		threadByExt[extKey] = th
		if th.SessionID != "" {
			threadBySession[th.SessionID+"\x00"+wtPath] = th
		}
		newThreads = append(newThreads, th)
		summary.ThreadsAdded++
	}

	if summary.ReposAdded > 0 || summary.ThreadsAdded > 0 || summary.ThreadsUpdated > 0 {
		a.savePreferences()
		a.markSidebar()
		a.markChat()
		if a.Win != nil && a.Runner != nil {
			for _, r := range newRepos {
				a.syncRealRepoAsync(r)
			}
			for _, th := range newThreads {
				if a.threadHasGitDiffs(th) {
					a.refreshThreadDiffsAsync(th, nil, false)
				}
			}
		}
	}

	return summary
}

func (a *App) buildImportedMessages(src []extsync.MessageSnapshot) []*Message {
	if len(src) == 0 {
		return nil
	}
	out := make([]*Message, 0, len(src))
	for _, sm := range src {
		msg := &Message{
			ID:     a.nextID("msg"),
			IsUser: sm.IsUser,
			Text:   sm.Text,
		}
		if len(sm.ReasoningSteps) > 0 {
			msg.Reasoning = &ReasoningBlock{
				ID:       a.nextID("rs"),
				Duration: "1s",
				Steps:    append([]string(nil), sm.ReasoningSteps...),
			}
		}
		if len(sm.Tools) > 0 {
			items := make([]*ToolCallItem, 0, len(sm.Tools))
			for _, t := range sm.Tools {
				items = append(items, &ToolCallItem{
					ID:       a.nextID("tc"),
					Kind:     t.Kind,
					Label:    t.Label,
					command:  t.Command,
					Detail:   t.Detail,
					ExitCode: t.ExitCode,
					Failed:   t.Failed,
				})
			}
			tg := &ToolCallGroup{
				ID:    a.nextID("tg"),
				Open:  false,
				Items: items,
			}
			updateToolGroupLabel(tg)
			msg.Tools = tg
		}
		out = append(out, msg)
	}
	return out
}
