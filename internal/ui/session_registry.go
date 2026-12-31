package coveui

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"cove/internal/harness"
)

func (a *App) harnessRegistrySnapshot() harness.Registry {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	reg := a.Harnesses
	a.engineMu.Unlock()
	return reg
}

func (a *App) resolveNativeSessionAdapter(id harness.ID) (harness.Adapter, error) {
	reg := a.harnessRegistrySnapshot()
	if reg == nil {
		return nil, errors.New("harness registry unavailable")
	}
	raw := strings.TrimSpace(string(id))
	if raw == "" {
		return nil, harness.ErrUnknownHarness
	}
	adapter, err := reg.Resolve(raw)
	if err != nil && strings.ToLower(raw) != raw {
		if lower, lowerErr := reg.Resolve(strings.ToLower(raw)); lowerErr == nil {
			adapter, err = lower, nil
		}
	}
	if err != nil {
		return nil, err
	}
	if adapter == nil {
		return nil, harness.ErrUnknownHarness
	}
	return adapter, nil
}

// listRegistryNativeSessions lists native sessions through the injected Harness
// Registry. Host tests may override App.listSessions with a deterministic seam.
func (a *App) listRegistryNativeSessions(ctx context.Context, id harness.ID) ([]harness.NativeSessionSummary, error) {
	adapter, err := a.resolveNativeSessionAdapter(id)
	if err != nil {
		return nil, err
	}
	if !adapter.Capabilities().NativeSessions.List {
		return nil, harness.ErrUnsupported
	}
	return adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{})
}

// exportNativeSession exports one native session through the injected Registry.
// Host tests may override App.exportSession for deterministic fixtures.
func (a *App) exportNativeSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
	if a != nil && a.exportSession != nil {
		return a.exportSession(ctx, ref)
	}
	adapter, err := a.resolveNativeSessionAdapter(ref.Harness)
	if err != nil {
		return harness.SessionTranscript{}, err
	}
	if !adapter.Capabilities().NativeSessions.Export {
		return harness.SessionTranscript{}, harness.ErrUnsupported
	}
	ref.Harness = adapter.ID()
	return adapter.ExportSession(ctx, ref)
}

// tuiSessionRequest identifies the native session transcript an interactive CLI
// session produced. Registry resolution/export owns all provider discovery.
type tuiSessionRequest struct {
	Harness         harness.ID
	WorktreePath    string
	SessionID       string
	DiscoveredAfter time.Time
}

// loadRegistrySessionTranscript exports a known session or discovers the newest
// matching workspace session created at/after DiscoveredAfter through the
// injected Harness Registry.
func (a *App) loadRegistrySessionTranscript(ctx context.Context, req tuiSessionRequest) (harness.SessionTranscript, error) {
	adapter, err := a.resolveNativeSessionAdapter(req.Harness)
	if err != nil {
		return harness.SessionTranscript{}, err
	}
	if !adapter.Capabilities().NativeSessions.Export {
		return harness.SessionTranscript{}, harness.ErrUnsupported
	}
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		return a.exportNativeSession(ctx, harness.SessionRef{Harness: adapter.ID(), ID: sid})
	}
	worktree := strings.TrimSpace(req.WorktreePath)
	if req.DiscoveredAfter.IsZero() || worktree == "" || !adapter.Capabilities().NativeSessions.List {
		return harness.SessionTranscript{}, nil
	}
	// Preserve the legacy 2-second filesystem clock tolerance for fresh sessions.
	since := req.DiscoveredAfter.Add(-2 * time.Second)
	summaries, err := adapter.ListNativeSessions(ctx, harness.NativeSessionQuery{WorkspaceDir: worktree, Since: since})
	if err != nil {
		return harness.SessionTranscript{}, err
	}
	if len(summaries) == 0 {
		return harness.SessionTranscript{}, nil
	}
	candidates := slices.Clone(summaries)
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].UpdatedAt.After(candidates[j].UpdatedAt)
	})
	return a.exportNativeSession(ctx, candidates[0].Ref)
}
