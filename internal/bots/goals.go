package bots

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/process"
)

// A board is replaced as a unit. Published snapshots (including their slices)
// are immutable so remote and desktop views can read them during a run.
type GoalBoard struct {
	Mode     string `json:"mode"`
	Limit    int    `json:"limit"`
	Day      string `json:"day,omitempty"`
	Used     int    `json:"used,omitempty"`
	Goals    []Goal `json:"goals,omitempty"`
	NoticeID string `json:"notice_id,omitempty"`
	Revision string `json:"revision,omitempty"`
}

type Goal struct {
	ID              string      `json:"id"`
	Objective       string      `json:"objective"`
	Status          string      `json:"status"`
	Helper          string      `json:"helper,omitempty"`
	HelperCreatedAt time.Time   `json:"helper_created_at,omitzero"`
	Ask             string      `json:"ask,omitempty"`
	Answer          string      `json:"answer,omitempty"`
	NextRun         time.Time   `json:"next_run"`
	LastRun         time.Time   `json:"last_run"`
	RunID           string      `json:"run_id,omitempty"`
	Failures        int         `json:"failures,omitempty"`
	Error           string      `json:"error,omitempty"`
	Skill           string      `json:"skill,omitempty"`
	Reviewed        string      `json:"reviewed,omitempty"`
	Seen            []string    `json:"seen,omitempty"`
	Journal         []GoalEntry `json:"journal,omitempty"`
}

type GoalEntry struct {
	Proposal   string    `json:"proposal,omitempty"`
	At         time.Time `json:"at"`
	Plan       string    `json:"plan"`
	Progress   string    `json:"progress"`
	Reflection string    `json:"reflection,omitempty"`
	Next       string    `json:"next,omitempty"`
	Finding    string    `json:"finding,omitempty"`
	Source     string    `json:"source,omitempty"`
}

type GoalChange struct {
	Action          string    `json:"action"`
	ID              string    `json:"id,omitempty"`
	Objective       string    `json:"objective,omitempty"`
	Helper          string    `json:"helper,omitempty"`
	HelperCreatedAt time.Time `json:"helper_created_at,omitzero"`
	Mode            string    `json:"mode,omitempty"`
	Limit           int       `json:"limit,omitempty"`
	Text            string    `json:"text,omitempty"`
}

func (m *Manager) SetGoalExecutor(exec AgentExecutor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.goalExecutor = exec
}

func (m *Manager) GoalBoards() map[string]GoalBoard {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return maps.Clone(m.goals)
}

func readGoals(dir string) (GoalBoard, error) {
	board := GoalBoard{Mode: "suggest", Limit: 6}
	err := readJSONIfExists(filepath.Join(dir, "goals.json"), &board)
	if errors.Is(err, os.ErrNotExist) {
		return board, nil
	}
	return board, err
}

func (m *Manager) syncGoalsLocked(b *Bot) bool {
	board, err := readGoals(m.store.BotDir(b.Slug))
	if err != nil || m.goals[b.ID].Revision == board.Revision {
		return false
	}
	current, err := m.store.currentMeta(b)
	if err != nil {
		return false
	}
	// Approving a method writes its metadata before publishing the new revision.
	b.Abilities = current.Abilities
	m.publishGoalsLocked(b.ID, board)
	return true
}

func (m *Manager) publishGoalsLocked(id string, board GoalBoard) {
	m.goals[id] = board
	if run := m.goalRuns[id]; run != nil && !slices.ContainsFunc(board.Goals, func(g Goal) bool { return g.RunID == run.id }) {
		run.cancel()
	}
}

var errGoalBusy = errors.New("goal board busy")

// The scheduler lease doesn't cover interactive edits from another process.
// Always reload under a file lock before reserving budget or publishing results.
func (m *Manager) updateGoalsLocked(b *Bot, change func(*GoalBoard) error) error {
	dir := m.store.BotDir(b.Slug)
	lock, err := os.OpenFile(filepath.Join(dir, ".goals.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = process.TryLock(lock); err != nil {
		return fmt.Errorf("%w: %w", errGoalBusy, err)
	}
	board, err := readGoals(dir)
	if err != nil {
		return err
	}
	if err = change(&board); err != nil {
		return err
	}
	board.Revision = newID()
	if err = writeJSONAtomic(filepath.Join(dir, "goals.json"), board); err != nil {
		return err
	}
	m.publishGoalsLocked(b.ID, board)
	return nil
}

func (m *Manager) ChangeGoal(id string, c GoalChange) error {
	m.mu.Lock()
	b := m.findBotLocked(id)
	if b == nil {
		m.mu.Unlock()
		return errors.New("bot not found")
	}
	err := m.updateGoalsLocked(b, func(board *GoalBoard) error {
		if _, err := m.store.currentMeta(b); err != nil {
			return err
		}
		if c.Action == "settings" {
			if (c.Mode != "passive" && c.Mode != "suggest" && c.Mode != "auto") || c.Limit < 1 || c.Limit > 24 {
				return errors.New("invalid goal settings")
			}
			if board.Mode != c.Mode {
				for i := range board.Goals {
					g := &board.Goals[i]
					g.RunID, g.Ask, g.Answer = "", "", ""
					if g.Status == "active" {
						g.NextRun = time.Time{}
					}
				}
			}
			board.Mode, board.Limit = c.Mode, c.Limit
			return nil
		}
		var helperCreatedAt time.Time
		if c.Action == "create" || c.Action == "edit" {
			c.Objective = strings.TrimSpace(c.Objective)
			if c.Objective == "" || len(c.Objective) > 4096 {
				return errors.New("invalid goal objective")
			}
			if c.Helper != "" {
				peer := m.findBotLocked(c.Helper)
				if peer == b || !m.availableForGoals(peer) {
					return errors.New("invalid goal helper")
				}
				if !c.HelperCreatedAt.IsZero() && !peer.CreatedAt.Equal(c.HelperCreatedAt) {
					return errors.New("goal helper replaced")
				}
				helperCreatedAt = peer.CreatedAt
			}
			if c.Action == "create" {
				board.Goals = append(board.Goals, Goal{ID: newID(), Objective: c.Objective, Status: "active", Helper: c.Helper, HelperCreatedAt: helperCreatedAt})
				return nil
			}
		}
		idx := slices.IndexFunc(board.Goals, func(g Goal) bool { return g.ID == c.ID })
		if idx < 0 {
			return errors.New("goal not found")
		}
		g := &board.Goals[idx]
		switch c.Action {
		case "accept", "dismiss":
			if c.Text == "" || c.Text != g.Skill {
				return errors.New("skill proposal changed")
			}
			if c.Action == "accept" {
				f, rev, err := m.lockWorkspace()
				if err != nil {
					return err
				}
				defer f.Close()
				if err := m.invalidateWorkspace(f, rev); err != nil {
					return err
				}
				name := "goal-" + newID()
				if err := m.store.addAbility(b, name, name, g.Skill); err != nil {
					return err
				}
			}
			g.Reviewed, g.Skill = g.Skill, ""
			return nil
		case "remove":
			if g.Status != "stopped" && g.Status != "done" {
				return errors.New("stop goal first")
			}
			board.Goals = slices.Delete(board.Goals, idx, idx+1)
			return nil
		}
		if g.Status == "done" || g.Status == "stopped" {
			return errors.New("goal closed")
		}
		switch c.Action {
		case "edit":
			if c.HelperCreatedAt.IsZero() && g.Helper != "" && g.Helper == c.Helper && !g.HelperCreatedAt.Equal(helperCreatedAt) {
				return errors.New("goal helper replaced")
			}
			g.Objective, g.Helper, g.HelperCreatedAt = c.Objective, c.Helper, helperCreatedAt
			g.Ask, g.Answer = "", ""
		case "answer":
			answer := strings.TrimSpace(c.Text)
			if answer == "" || len(answer) > 4096 {
				return errors.New("invalid goal answer")
			}
			// Clear any pending peer-bot ask so the next scheduled turn runs on the
			// owner bot with the owner's answer instead of dispatching to a helper.
			g.Answer = answer
			g.Ask = ""
			g.Status = "active"
		case "pause":
			g.Status = "paused"
		case "resume":
			g.Status = "active"
		case "stop":
			g.Status = "stopped"
		default:
			return fmt.Errorf("invalid goal action %q", c.Action)
		}
		g.RunID, g.Error, g.Failures, g.NextRun = "", "", 0, time.Time{}
		return nil
	})
	m.mu.Unlock()
	if err == nil {
		m.notifyChange()
	}
	return err
}

type goalRun struct {
	actor  string
	id     string
	cancel context.CancelFunc
}

func (m *Manager) cancelGoalsLocked(id string) {
	for owner, run := range m.goalRuns {
		if owner == id || run.actor == id {
			run.cancel()
		}
	}
}

func (m *Manager) stopGoals() {
	m.mu.Lock()
	for _, run := range m.goalRuns {
		run.cancel()
	}
	m.mu.Unlock()
	m.goalWG.Wait()
}
