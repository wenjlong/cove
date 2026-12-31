package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"cove/internal/git"
	"cove/internal/harness"
)

func subRepoRelPaths(info git.RepoInfo) []string {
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

// RegisterRepo inspects and registers a local Git repository, multi-repo
// parent folder, or plain non-Git directory if not already tracked.
func (e *Engine) RegisterRepo(ctx context.Context, dir string) (Repo, error) {
	info, err := git.InspectWorkspace(ctx, dir)
	if err != nil {
		return Repo{}, err
	}
	subRels := subRepoRelPaths(info)
	e.mu.Lock()
	for i := range e.repos {
		if filepath.Clean(e.repos[i].Path) == filepath.Clean(info.Root) {
			prev := e.repos[i]
			persistSnap := e.snapshotPersistLocked()
			if e.repos[i].Name == "" {
				e.repos[i].Name = info.Name
			}
			e.repos[i].BaseBranch = info.BaseBranch
			e.repos[i].CurrentBranch = info.CurrentBranch
			e.repos[i].DetachedHead = info.DetachedHead
			e.repos[i].Branches = info.Branches
			e.repos[i].NonGit = !info.IsGit
			e.repos[i].SubRepos = subRels
			e.repos[i].RemoteHost = info.RemoteHost
			e.repos[i].RemoteSlug = info.RemoteSlug
			rep := e.repos[i]
			if err := e.persistLocked(); err != nil {
				e.repos[i] = prev
				e.restorePersistLocked(persistSnap)
				e.mu.Unlock()
				return Repo{}, wrapPersistFailure(err)
			}
			e.bumpRepoRevision(rep.ID)
			e.mu.Unlock()
			return rep, nil
		}
	}
	repo := Repo{
		ID:            "repo-" + randomHex(4),
		Name:          info.Name,
		Path:          info.Root,
		BaseBranch:    info.BaseBranch,
		CurrentBranch: info.CurrentBranch,
		DetachedHead:  info.DetachedHead,
		Branches:      info.Branches,
		NonGit:        !info.IsGit,
		SubRepos:      subRels,
		RemoteHost:    info.RemoteHost,
		RemoteSlug:    info.RemoteSlug,
	}
	persistSnap := e.snapshotPersistLocked()
	prevRepos := slices.Clone(e.repos)
	e.repos = append(e.repos, repo)
	if err := e.persistLocked(); err != nil {
		e.repos = prevRepos
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Repo{}, wrapPersistFailure(err)
	}
	e.bumpRepoRevision(repo.ID)
	e.mu.Unlock()

	e.publishEvent("repo.added", repo)
	return repo, nil
}

// Repos returns a copy of all registered repositories (excluding UI-only demo fixtures).
func (e *Engine) Repos() []Repo {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Repo, len(e.repos))
	for i, r := range e.repos {
		r.Branches = slices.Clone(r.Branches)
		r.SubRepos = slices.Clone(r.SubRepos)
		out[i] = r
	}
	return out
}

// Snapshot returns a consistent copy of all repos, threads, pending/recent approvals, and current event seq.
func (e *Engine) Snapshot() Snapshot {
	// Harness status/catalog probing stays outside the engine lock so a
	// snapshot cannot stall active turns and approvals.
	runtimeInfo := e.loadHarnessRuntimeInfo(context.Background(), harness.CatalogScope{})
	e.mu.RLock()
	defer e.mu.RUnlock()

	repos := slices.Clone(e.repos)
	threads := make([]Thread, 0, len(e.threads))
	for _, t := range e.threads {
		cp := cloneThread(t, false)
		e.attachCachedCommandsLocked(&cp)
		threads = append(threads, cp)
	}
	approvals := make([]Approval, 0, len(e.approvals))
	for _, a := range e.approvals {
		if a.Decision == "" {
			approvals = append(approvals, *a)
		}
	}
	host := e.host
	if e.hostInfoFunc != nil {
		host = e.hostInfoFunc()
	}
	return Snapshot{
		Host:      host,
		Repos:     repos,
		Agents:    e.agentCatalogFromRuntimeLocked(runtimeInfo),
		Threads:   threads,
		Approvals: approvals,
		EventSeq:  e.bus.Seq(),
	}
}

// RefreshAllThreadDiffs concurrently scans git diffs for all threads with a

// can browse and pick any folder on the host Mac.
func ListDirectory(dir string) (DirListing, error) {
	target := strings.TrimSpace(dir)
	if target == "" || target == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return DirListing{}, err
		}
		target = home
	} else {
		target = expandHomeDir(target)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return DirListing{}, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return DirListing{}, err
	}

	var dirs []DirEntry
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(abs, name)
		isDir := ent.IsDir()
		if !isDir && ent.Type()&os.ModeSymlink != 0 {
			if st, statErr := os.Stat(full); statErr == nil && st.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		dirs = append(dirs, DirEntry{
			Name:      name,
			Path:      full,
			IsGitRepo: isGitDir(full),
		})
	}
	sort.Slice(dirs, func(i, j int) bool {
		if dirs[i].IsGitRepo != dirs[j].IsGitRepo {
			return dirs[i].IsGitRepo
		}
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})

	parent := filepath.Dir(abs)
	if parent == abs {
		parent = ""
	}
	return DirListing{
		CurrentPath: abs,
		ParentPath:  parent,
		IsGitRepo:   isGitDir(abs),
		Entries:     dirs,
	}, nil
}

// ListDirectory implements remote.WorkspaceBackend by delegating to core.ListDirectory.
func (e *Engine) ListDirectory(dir string) (DirListing, error) {
	return ListDirectory(dir)
}

func isGitDir(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}
