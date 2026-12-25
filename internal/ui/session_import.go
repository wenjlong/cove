package coveui

import (
	"context"
	"cove/internal/core"
	"path/filepath"
	"slices"
	"strings"

	"cove/internal/agent"

	"github.com/egoist/mygo"
)

type historyImport struct {
	provider       Provider
	pending        []Provider
	busy, choosing bool
	sessions       []agent.LocalSession
	selected       map[string]bool
}

func (a *App) offerHistory(p Provider) {
	cli := a.CLIStatus[agent.Provider(p)]
	if !cli.Installed || cli.InWSL() || !agent.SupportsLocalSessions(agent.Provider(p)) || a.historyChecked[string(p)] {
		return
	}
	if a.history.provider != "" {
		if p != a.history.provider && !slices.Contains(a.history.pending, p) {
			a.history.pending = append(a.history.pending, p)
		}
		return
	}
	a.startHistoryImport(p, false)
}

func (a *App) finishHistoryImport() {
	pending := a.history.pending
	a.history = historyImport{}
	for _, p := range pending {
		if a.EnabledAgents[p] {
			a.offerHistory(p)
		}
	}
	a.markSettings()
}

func (a *App) existingSessions(p Provider) map[string]bool {
	seen := map[string]bool{}
	for _, th := range a.threads() {
		if th.Provider == p && th.SessionID != "" {
			seen[th.SessionID] = true
			if p == ProviderPi && filepath.IsAbs(th.SessionID) {
				// Pi can report its session file instead of the header's UUID.
				_, id, ok := strings.Cut(strings.TrimSuffix(filepath.Base(th.SessionID), ".jsonl"), "_")
				if ok {
					seen[id] = true
				}
			}
		}
	}
	return seen
}

func (a *App) startHistoryImport(p Provider, manual bool) {
	if a.history.provider != "" {
		return
	}
	list := a.listSessions
	if list == nil {
		return
	}
	a.history = historyImport{provider: p, busy: true}
	a.markSettings()
	ctx := a.lifecycleContext()
	go func() {
		sessions, err := list(ctx, agent.Provider(p))
		if ctx.Err() != nil {
			return
		}
		a.runOnUI(func() {
			if err != nil || !manual && !a.EnabledAgents[p] {
				if err != nil {
					a.toast(a.t("history.error"))
				}
				a.finishHistoryImport()
				return
			}
			if a.historyChecked == nil {
				a.historyChecked = map[string]bool{}
			}
			if !a.historyChecked[string(p)] {
				a.historyChecked[string(p)] = true
				a.savePreferences()
			}
			existing := a.existingSessions(p)
			sessions = slices.DeleteFunc(sessions, func(s agent.LocalSession) bool { return existing[s.ID] })
			if len(sessions) == 0 {
				if manual {
					a.toast(a.t("history.empty"))
				}
				a.finishHistoryImport()
				return
			}
			a.history.busy = false
			a.history.sessions = sessions
			a.history.selected = make(map[string]bool)
			a.sig.historyOpen.Set(true)
		})
	}()
}

func (a *App) importSessions() {
	h := &a.history
	if h.busy {
		return
	}
	var chosen []agent.LocalSession
	for _, s := range h.sessions {
		if !h.choosing || h.selected[s.ID] {
			chosen = append(chosen, s)
		}
	}
	if len(chosen) == 0 {
		return
	}
	p := h.provider
	h.busy = true
	a.sig.historyOpen.Set(false)
	a.markSettings()
	ctx := a.lifecycleContext()
	go func() {
		loaded := agent.LoadLocalSessions(ctx, chosen)
		if ctx.Err() != nil {
			return
		}
		a.runOnUI(func() {
			// A session can be linked or synced while the picker is open.
			seen := a.existingSessions(p)
			added := 0
			for _, item := range loaded {
				s := item.Session
				if seen[s.ID] {
					continue
				}
				seen[s.ID] = true
				modelID := a.defaultModelIDFor(p)
				effort := a.defaultEffortFor(p)
				out, err := a.workspaceMutator().ImportLocalSession(context.Background(), core.LocalSessionImportInput{
					ID:             a.nextID("th"),
					Title:          item.Transcript.Title,
					Provider:       string(p),
					SessionID:      s.ID,
					ImportedDir:    s.Dir,
					ModelID:        modelID,
					ModelLabel:     a.composerModelLabel(p, modelID, effort, false),
					Effort:         effort,
					PermissionMode: string(a.defaultModeFor(p)),
					UpdatedAt:      s.Updated,
					Turns:          item.Transcript.Turns,
				})
				if err != nil {
					a.reportMutationFailure(nil, err)
					continue
				}
				a.renderThreadFromEngine(out.ID)
				added++
			}
			if added > 0 {
				a.savePreferences()
			}
			a.toast(a.tf("history.result", map[string]any{"count": added, "skipped": len(chosen) - added}))
			a.finishHistoryImport()
		})
	}()
}

// Check before consuming the draft. A missing source directory must not
// silently run an imported conversation in the user's home directory.
func (a *App) checkHistoryDir(th *Thread, proceed func()) {
	if th.checkingDir {
		return
	}
	th.checkingDir = true
	original := th.ImportedDir
	pick, win := a.pickHistoryDir, a.Win
	title := a.t("history.directory")
	ctx := a.lifecycleContext()
	go func() {
		dir := *original
		if !filepath.IsAbs(dir) || !isExistingDir(dir) {
			dir = ""
			if pick != nil {
				dir = pick(title)
			} else if win != nil {
				paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: title, Directory: true})
				if err == nil && len(paths) > 0 {
					dir = paths[0]
				}
			}
			if !filepath.IsAbs(dir) || !isExistingDir(dir) {
				dir = ""
			}
		}
		if ctx.Err() != nil {
			return
		}
		a.runOnUI(func() {
			th.checkingDir = false
			if dir == "" || a.threadByID(th.ID) != th || original != th.ImportedDir {
				return
			}
			if dir != *original {
				th.ImportedDir = new(dir)
				a.persistEngineThreadPatch(th, core.ThreadPatch{ImportedDir: &dir})
				a.savePreferences()
			}
			proceed()
		})
	}()
}
