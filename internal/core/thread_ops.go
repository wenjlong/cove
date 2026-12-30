package core

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/harness/compat"
)

// ThreadModelInput is the typed semantic model/effort/tier selection applied
// to a thread. Provider is optional; when present it is normalized before
// changing the thread's provider. ServiceTier is the complete selected tier for
// the model (an empty value clears an explicit tier override).
type ThreadModelInput struct {
	Provider    string
	ModelID     string
	ModelLabel  string
	Effort      string
	ServiceTier string
}

// ThreadHandoffInput carries the handoff provenance and goal attached to a
// thread created from another conversation.
type ThreadHandoffInput struct {
	Source string
	Goal   string
}

func threadModelLabel(providerLabel, modelID, label string) string {
	label = strings.TrimSpace(label)
	if label != "" {
		return label
	}
	if modelID != "" {
		return modelID
	}
	return providerLabel
}

var errWorkspaceClosed = errors.New("engine is closed")

// mutateThread applies a committed semantic thread mutation under the Engine
// lock, persists it through the single writer, then publishes thread.updated.
// Failed mutations return before any state, persistence, or revision changes.
func (e *Engine) mutateThread(ctx context.Context, threadID string, touch, allowClosed bool, fn func(th *Thread) (bool, error)) (Thread, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Thread{}, err
		}
	}
	if e == nil {
		return Thread{}, ErrThreadNotFound
	}
	e.mu.Lock()
	if e.closed && !allowClosed {
		e.mu.Unlock()
		return Thread{}, errWorkspaceClosed
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	prev := cloneThreadForRollback(th)
	changed, err := fn(th)
	if err != nil {
		*th = prev
		e.mu.Unlock()
		return Thread{}, err
	}
	if !changed {
		snapshot := cloneThread(th, true)
		e.mu.Unlock()
		return snapshot, nil
	}
	if touch {
		th.UpdatedAt = time.Now().UTC()
	}
	if err := e.commitThreadLocked(th, prev, false); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	snapshot := cloneThread(th, true)
	e.mu.Unlock()
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return snapshot, nil
}

// RenameThread sets or clears the user's custom title without changing the
// latest generated title.
func (e *Engine) RenameThread(ctx context.Context, threadID, customTitle string) (Thread, error) {
	title := strings.TrimSpace(customTitle)
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		changed := th.customTitle != title || th.CustomTitle != title
		th.customTitle = title
		th.CustomTitle = title
		return changed, nil
	})
}

// SetThreadGeneratedTitle updates the latest Engine/CLI-generated title while
// preserving any user custom title.
func (e *Engine) SetThreadGeneratedTitle(ctx context.Context, threadID, title string) (Thread, error) {
	title = strings.TrimSpace(title)
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		if th.Title == title {
			return false, nil
		}
		th.Title = title
		return true, nil
	})
}

func (e *Engine) threadHarnessTarget(threadID string) (adapter harness.Adapter, providerRaw, worktreePath, permissionMode string, err error) {
	if e == nil || e.harnesses == nil {
		return nil, "", "", "", ErrHarnessRegistryRequired
	}
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return nil, "", "", "", ErrThreadNotFound
	}
	providerRaw, worktreePath, permissionMode = th.Provider, th.WorktreePath, string(th.PermissionMode)
	e.mu.RUnlock()
	adapter, err = e.resolveHarness(providerRaw)
	if err != nil {
		return nil, "", "", "", err
	}
	return adapter, providerRaw, worktreePath, permissionMode, nil
}

// SetThreadModel applies a normalized model/effort/tier selection. Changing
// provider resets session-scoped capability metadata and context window
// choices; changing the model clears an explicit tier override and resets
// session-scoped context window metadata when present.
func (e *Engine) SetThreadModel(ctx context.Context, threadID string, in ThreadModelInput) (Thread, error) {
	if err := ctx.Err(); err != nil {
		return Thread{}, err
	}
	currentAdapter, _, worktreePath, currentPermission, err := e.threadHarnessTarget(threadID)
	if err != nil {
		return Thread{}, err
	}
	targetAdapter := currentAdapter
	targetID := string(currentAdapter.ID())
	if raw := strings.TrimSpace(in.Provider); raw != "" {
		next, err := e.resolveHarness(raw)
		if err != nil {
			return Thread{}, err
		}
		targetAdapter = next
		targetID = string(next.ID())
	}
	currentID := string(currentAdapter.ID())
	providerChanged := targetID != currentID
	scope := harness.CatalogScope{WorkspaceDir: worktreePath}
	selection := harness.OptionSelection{
		Model:       harness.ModelID(strings.TrimSpace(in.ModelID)),
		Effort:      harness.EffortID(strings.TrimSpace(in.Effort)),
		ServiceTier: harness.ServiceTierID(strings.TrimSpace(in.ServiceTier)),
	}
	if providerChanged {
		selection.PermissionMode = harness.PermissionModeID(currentPermission)
	}
	normalized, err := e.normalizeThreadSelection(ctx, targetAdapter, scope, selection, providerChanged)
	if err != nil {
		return Thread{}, err
	}
	providerLabel := targetAdapter.Display().Label
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		changed := false
		if providerChanged {
			th.Provider = targetID
			th.serviceTier = ""
			th.ServiceTier = ""
			th.ServiceTiers = nil
			th.CurrentTier = ""
			th.ContextWindowID = ""
			th.ContextOptions = nil
			th.ContextWindow = 0
			th.ContextUsed = 0
			th.PermissionMode = harness.PermissionModeID(normalized.PermissionMode)
			changed = true
		} else if th.Provider != targetID {
			th.Provider = targetID
			changed = true
		}
		modelID := string(normalized.Model)
		if th.ModelID != modelID {
			th.serviceTier = ""
			th.ServiceTier = ""
			if th.ContextOptions != nil || th.ContextWindowID != "" {
				th.ContextWindowID = ""
				th.ContextOptions = nil
				th.ContextWindow = 0
				th.ContextUsed = 0
			}
			th.ModelID = modelID
			changed = true
		}
		if label := threadModelLabel(providerLabel, modelID, in.ModelLabel); th.Model != label {
			th.Model = label
			changed = true
		}
		if effort := string(normalized.Effort); th.Effort != effort {
			th.Effort = effort
			changed = true
		}
		tier := string(normalized.ServiceTier)
		if th.serviceTier != tier || th.ServiceTier != tier {
			th.serviceTier = tier
			th.ServiceTier = tier
			changed = true
		}
		return changed, nil
	})
}

// SetThreadServiceTier selects a provider-advertised speed/service tier. An
// empty tier clears the override; unknown values are rejected by the adapter
// catalog.
func (e *Engine) SetThreadServiceTier(ctx context.Context, threadID, tier string) (Thread, error) {
	if err := ctx.Err(); err != nil {
		return Thread{}, err
	}
	adapter, _, worktreePath, _, err := e.threadHarnessTarget(threadID)
	if err != nil {
		return Thread{}, err
	}
	selection, err := normalizeHarnessSelection(ctx, adapter, harness.CatalogScope{WorkspaceDir: worktreePath}, harness.OptionSelection{
		ServiceTier: harness.ServiceTierID(strings.TrimSpace(tier)),
	})
	if err != nil {
		return Thread{}, err
	}
	tier = string(selection.ServiceTier)
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		changed := th.serviceTier != tier || th.ServiceTier != tier
		th.serviceTier = tier
		th.ServiceTier = tier
		return changed, nil
	})
}

// SetThreadContextWindow selects an advertised context window choice. The
// actual context usage/window reported by turns is left unchanged.
func (e *Engine) SetThreadContextWindow(ctx context.Context, threadID, windowID string) (Thread, error) {
	if err := ctx.Err(); err != nil {
		return Thread{}, err
	}
	adapter, _, worktreePath, _, err := e.threadHarnessTarget(threadID)
	if err != nil {
		return Thread{}, err
	}
	selection, err := normalizeHarnessSelection(ctx, adapter, harness.CatalogScope{WorkspaceDir: worktreePath}, harness.OptionSelection{
		ContextWindow: harness.ContextWindowID(strings.TrimSpace(windowID)),
	})
	if err != nil {
		return Thread{}, err
	}
	windowID = string(selection.ContextWindow)
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		if th.ContextWindowID == windowID {
			return false, nil
		}
		th.ContextWindowID = windowID
		return true, nil
	})
}

// SetThreadPermission normalizes and applies the provider-native permission
// mode through the Harness adapter catalog.
func (e *Engine) SetThreadPermission(ctx context.Context, threadID, mode string) (Thread, error) {
	if err := ctx.Err(); err != nil {
		return Thread{}, err
	}
	adapter, _, worktreePath, _, err := e.threadHarnessTarget(threadID)
	if err != nil {
		return Thread{}, err
	}
	next, err := e.normalizePermissionInput(ctx, adapter, harness.CatalogScope{WorkspaceDir: worktreePath}, mode)
	if err != nil {
		return Thread{}, err
	}
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		if th.PermissionMode == harness.PermissionModeID(next) {
			return false, nil
		}
		th.PermissionMode = harness.PermissionModeID(next)
		return true, nil
	})
}

func applyThreadSessionLocked(th *Thread, sessionID string, forkPending bool) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		forkPending = false
	}
	changed := false
	if th.SessionID != sessionID {
		prev := th.SessionID
		th.SessionID = sessionID
		if prev != "" {
			th.AvailableCommands = nil
		}
		th.Goal = nil
		th.ServiceTiers = nil
		th.CurrentTier = ""
		th.ContextOptions = nil
		th.ContextWindow = 0
		th.ContextUsed = 0
		th.Permissions = nil
		if prev != "" {
			th.CacheGeneration = randomHex(8)
		}
		changed = true
	}
	if th.ForkPending != forkPending {
		th.ForkPending = forkPending
		changed = true
	}
	return changed
}

// SetThreadSession records a session bind/clear and the pending fork flag.
// Replacing the session clears session-scoped capability, goal, tier, and
// context window metadata and rotates the warm-worker cache generation.
func (e *Engine) SetThreadSession(ctx context.Context, threadID, sessionID string, forkPending bool) (Thread, error) {
	return e.mutateThread(ctx, threadID, true, true, func(th *Thread) (bool, error) {
		return applyThreadSessionLocked(th, sessionID, forkPending), nil
	})
}

// SetThreadHandoff records normalized handoff provenance and goal metadata.
func (e *Engine) SetThreadHandoff(ctx context.Context, threadID string, in ThreadHandoffInput) (Thread, error) {
	source := strings.TrimSpace(in.Source)
	goal := strings.TrimSpace(in.Goal)
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		if source != "" && source == th.ID {
			return false, errors.New("handoff source cannot be the same thread")
		}
		changed := th.HandoffSource != source || th.HandoffGoal != goal
		th.HandoffSource = source
		th.HandoffGoal = goal
		return changed, nil
	})
}

func applyThreadGoalLocked(th *Thread, goal *config.SavedGoal) bool {
	var next *config.SavedGoal
	if goal != nil {
		cp := *goal
		cp.ID = strings.TrimSpace(cp.ID)
		cp.Objective = strings.TrimSpace(cp.Objective)
		cp.Status = strings.TrimSpace(cp.Status)
		if prev := th.Goal; prev != nil && prev.ID == cp.ID && prev.Objective == cp.Objective &&
			cp.TimeUsedSeconds == 0 {
			cp.TimeUsedSeconds = prev.TimeUsedSeconds
		}
		next = &cp
	}
	prev := th.Goal
	changed := (prev == nil) != (next == nil) || prev != nil && next != nil && *prev != *next
	if changed {
		th.Goal = next
	}
	return changed
}

// SetThreadGoal sets or clears the canonical goal with normalization and
// provider-specific elapsed time preservation.
func (e *Engine) SetThreadGoal(ctx context.Context, threadID string, goal *config.SavedGoal) (Thread, error) {
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		return applyThreadGoalLocked(th, goal), nil
	})
}

// SetThreadUnread updates shared unread state without changing the thread's
// last-updated presentation timestamp.
func (e *Engine) SetThreadUnread(ctx context.Context, threadID string, unread bool) (Thread, error) {
	return e.mutateThread(ctx, threadID, false, false, func(th *Thread) (bool, error) {
		if th.Unread == unread {
			return false, nil
		}
		th.Unread = unread
		return true, nil
	})
}

// SetThreadPinned updates the thread's pinned state.
func (e *Engine) SetThreadPinned(ctx context.Context, threadID string, pinned bool) (Thread, error) {
	return e.mutateThread(ctx, threadID, false, false, func(th *Thread) (bool, error) {
		if th.Pinned == pinned {
			return false, nil
		}
		th.Pinned = pinned
		return true, nil
	})
}

func cloneContextWindowConfig(in *compat.ContextWindowConfig) *compat.ContextWindowConfig {
	if in == nil {
		return nil
	}
	cp := *in
	cp.Choices = slices.Clone(in.Choices)
	return &cp
}

func contextWindowConfigEqual(a, b *compat.ContextWindowConfig) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Current == b.Current && slices.Equal(a.Choices, b.Choices)
}

func applyThreadSessionConfigLocked(e *Engine, th *Thread, in harness.SessionConfigChanged) bool {
	changed := false
	if len(in.PermissionModes) > 0 {
		translate := func(key string) string {
			if e != nil {
				return e.localizeLocked(key)
			}
			return key
		}
		perms := make([]PermissionOption, 0, len(in.PermissionModes))
		for _, option := range in.PermissionModes {
			label := option.Label
			if option.LabelKey != "" && translate != nil {
				if translated := translate(option.LabelKey); translated != "" && translated != option.LabelKey {
					label = translated
				}
			}
			if strings.TrimSpace(label) == "" {
				label = string(option.ID)
			}
			perms = append(perms, PermissionOption{ID: harness.PermissionModeID(option.ID), Label: label})
		}
		if !slices.Equal(th.Permissions, perms) {
			th.Permissions = perms
			changed = true
		}
	}
	tiers := make([]compat.ServiceTier, 0, len(in.ServiceTiers))
	for _, tier := range in.ServiceTiers {
		label := strings.TrimSpace(tier.Label)
		if label == "" {
			label = string(tier.ID)
		}
		tiers = append(tiers, compat.ServiceTier{ID: string(tier.ID), Name: label})
	}
	current := strings.TrimSpace(string(in.CurrentServiceTier))
	if len(tiers) > 0 || current != "" {
		if !slices.Equal(th.ServiceTiers, tiers) || th.CurrentTier != current {
			th.ServiceTiers = tiers
			th.CurrentTier = current
			changed = true
		}
	}
	if len(tiers) > 0 && th.serviceTier != "" && !serviceTierListed(tiers, th.serviceTier) {
		th.serviceTier = ""
		th.ServiceTier = ""
		changed = true
	}
	if in.ContextWindow != nil {
		window := strings.TrimSpace(string(in.ContextWindow.ID))
		if window != "" {
			if th.ContextOptions == nil || th.ContextOptions.Current != window {
				th.ContextOptions = &compat.ContextWindowConfig{Current: window}
				changed = true
			}
			if size, err := strconv.Atoi(window); err == nil && size > 0 && th.ContextWindow != size {
				th.ContextWindow = size
				changed = true
			}
		}
	}
	return changed
}

func serviceTierListed(tiers []compat.ServiceTier, id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for _, tier := range tiers {
		if tier.ID == id {
			return true
		}
	}
	return false
}

// ApplyThreadSessionConfig applies legacy session-reported capability metadata
// through the neutral session config shape. Retained as a UI compatibility
// method until #68 migrates callers to Harness session events.
func (e *Engine) ApplyThreadSessionConfig(ctx context.Context, threadID string, in compat.SessionConfig) (Thread, error) {
	return e.mutateThread(ctx, threadID, true, false, func(th *Thread) (bool, error) {
		modes := make([]harness.PermissionModeOption, 0, len(in.Modes))
		for _, mode := range in.Modes {
			modes = append(modes, harness.PermissionModeOption{
				ID:             harness.PermissionModeID(mode.ID),
				LabelKey:       mode.LabelKey,
				Label:          mode.Label,
				DescriptionKey: mode.DescKey,
				Description:    mode.Description,
				Danger:         mode.Danger,
			})
		}
		tiers := make([]harness.ServiceTierOption, 0, len(in.ServiceTiers))
		for _, tier := range in.ServiceTiers {
			tiers = append(tiers, harness.ServiceTierOption{
				ID:    harness.ServiceTierID(tier.ID),
				Label: firstNonEmptyStr(tier.Name, tier.ID),
			})
		}
		event := harness.SessionConfigChanged{
			Session:               harness.SessionRef{Harness: harness.ID(th.Provider), ID: th.SessionID},
			PermissionModes:       modes,
			CurrentServiceTier:    harness.ServiceTierID(in.CurrentTier),
			ServiceTiers:          tiers,
			CurrentPermissionMode: harness.PermissionModeID(in.Mode),
		}
		if in.ContextWindow != nil && strings.TrimSpace(in.ContextWindow.Current) != "" {
			label := in.ContextWindow.Current
			for _, choice := range in.ContextWindow.Choices {
				if choice.Value == in.ContextWindow.Current && choice.Label != "" {
					label = choice.Label
					break
				}
			}
			event.ContextWindow = &harness.ContextWindowOption{
				ID:    harness.ContextWindowID(in.ContextWindow.Current),
				Label: label,
			}
		}
		changed := applyThreadSessionConfigLocked(e, th, event)
		if in.ContextWindow != nil {
			window := cloneContextWindowConfig(in.ContextWindow)
			if !contextWindowConfigEqual(th.ContextOptions, window) {
				th.ContextOptions = window
				changed = true
			}
			if size, err := strconv.Atoi(strings.TrimSpace(window.Current)); err == nil && size > 0 && th.ContextWindow != size {
				th.ContextWindow = size
				changed = true
			}
		}
		return changed, nil
	})
}
