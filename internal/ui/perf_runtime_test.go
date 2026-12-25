package coveui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

func TestAgentInstallCommandPreviewCachesLookPathCalls(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()

	lookCalls := 0
	app.AgentUpdater = &agent.CLIUpdater{
		LookPath: func(name string) (string, error) {
			lookCalls++
			if name == "npm" {
				return "/usr/local/bin/npm", nil
			}
			return "", errors.New("not found")
		},
	}

	first := app.AgentInstallCommandPreview(ProviderCodex)
	callsAfterFirst := lookCalls
	if first == "" || callsAfterFirst == 0 {
		t.Fatalf("expected non-empty preview and initial LookPath probe, got %q calls=%d", first, callsAfterFirst)
	}

	second := app.AgentInstallCommandPreview(ProviderCodex)
	if second != first {
		t.Fatalf("cached preview mismatch: %q vs %q", second, first)
	}
	if lookCalls != callsAfterFirst {
		t.Fatalf("expected cached preview to avoid extra LookPath calls, got %d -> %d", callsAfterFirst, lookCalls)
	}

	// Re-applying CLI status invalidates the cache so fresh PATH tools take effect.
	app.applyCLIStatus(map[agent.Provider]agent.CLIStatus{
		agent.ProviderCodex: {Provider: agent.ProviderCodex, Binary: "codex", Installed: false},
	})
	_ = app.AgentInstallCommandPreview(ProviderCodex)
	if lookCalls <= callsAfterFirst {
		t.Fatalf("expected applyCLIStatus to invalidate install preview cache")
	}
}

func TestDiagramCacheStoreEvictsLRUWithoutClearingAll(t *testing.T) {
	var cache diagramCacheStore
	builds := 0
	for i := 0; i < maxDiagramCacheEntries; i++ {
		key := diagramCacheKey{kind: "mermaid", sizePx: 14, src: fmt.Sprintf("graph TD; A%d-->B%d", i, i)}
		cache.getOrBuild(key, func() *diagramCacheEntry {
			builds++
			return &diagramCacheEntry{w: float32(i)}
		})
	}
	// Touch entry 0 so entry 1 becomes least recently used.
	hotKey := diagramCacheKey{kind: "mermaid", sizePx: 14, src: "graph TD; A0-->B0"}
	cache.getOrBuild(hotKey, func() *diagramCacheEntry {
		t.Fatal("expected hotKey cache hit")
		return nil
	})
	// Insert one more entry to trigger single-entry LRU eviction.
	extraKey := diagramCacheKey{kind: "mermaid", sizePx: 14, src: "graph TD; Extra-->End"}
	cache.getOrBuild(extraKey, func() *diagramCacheEntry {
		builds++
		return &diagramCacheEntry{w: 999}
	})

	// Entry 0 (recently used) and entry 255 must still be cached (no cliff clear).
	cache.getOrBuild(hotKey, func() *diagramCacheEntry {
		t.Fatal("expected hotKey to survive LRU eviction")
		return nil
	})
	tailKey := diagramCacheKey{kind: "mermaid", sizePx: 14, src: fmt.Sprintf("graph TD; A%d-->B%d", maxDiagramCacheEntries-1, maxDiagramCacheEntries-1)}
	cache.getOrBuild(tailKey, func() *diagramCacheEntry {
		t.Fatal("expected recently inserted tailKey to survive LRU eviction")
		return nil
	})
	if len(cache.entries) != maxDiagramCacheEntries {
		t.Fatalf("expected cache size %d, got %d", maxDiagramCacheEntries, len(cache.entries))
	}
}

type closeTrackingRunner struct {
	mu     sync.Mutex
	closed []string
	done   chan string
}

func (r *closeTrackingRunner) Start(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
	return nil, errors.New("not used")
}

func (r *closeTrackingRunner) CloseThread(id string) {
	r.mu.Lock()
	r.closed = append(r.closed, id)
	r.mu.Unlock()
	select {
	case r.done <- id:
	default:
	}
}

func TestDeleteSessionOnlyClosesPooledWorkerAndCleansMaps(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	runner := &closeTrackingRunner{done: make(chan string, 1)}
	app.Runner = runner

	th := &Thread{
		ID:        "th-quick-cleanup",
		Title:     "Quick cleanup",
		Workspace: WorkspaceQuick,
		Provider:  ProviderClaude,
	}
	appendTestThreads(app, th)
	other := &Thread{
		ID:        "th-quick-other",
		Title:     "Quick other",
		Workspace: WorkspaceQuick,
		Provider:  ProviderClaude,
	}
	appendTestThreads(app, other)
	app.sidecarStore().thread(th.ID).MDPreviewMode = map[string]bool{"README.md": true}
	app.sidecarStore().thread(other.ID).MDPreviewMode = map[string]bool{"README.md": true}

	app.deleteSessionOnly(th.ID)

	select {
	case got := <-runner.done:
		if got != th.ID {
			t.Fatalf("expected CloseThread(%q), got %q", th.ID, got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for deleteSessionOnly to call Runner.CloseThread")
	}
	if _, ok := app.sidecarStore().threads[th.ID]; ok {
		t.Fatal("expected deleted thread sidecar with markdown preview mode to be pruned")
	}
	if !app.sidecarStore().thread(other.ID).MDPreviewMode["README.md"] {
		t.Fatal("expected other thread markdown preview mode to remain intact")
	}
}

func TestSavePreferencesPersistsMessageEditsThroughEngine(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	app.PrefsPath = prefsPath
	app.Runner = &featureCaptureRunner{}
	th := &Thread{
		ID:        "th-save-quick",
		Title:     "Quick Save",
		Workspace: WorkspaceQuick,
		Provider:  ProviderClaude,
		Messages:  []*Message{{ID: "m1", IsUser: true, Text: "initial"}},
	}
	setTestThreads(app, th)

	app.savePreferences()
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if len(loaded.Threads) != 1 || len(loaded.Threads[0].Messages) != 1 || loaded.Threads[0].Messages[0].Text != "initial" {
		t.Fatalf("unexpected initial persisted messages: %+v", loaded.Threads)
	}

	// A semantic message edit is persisted through the Engine mutation path.
	if _, err := app.workspaceMutator().EditMessage(context.Background(), th.ID, "m1", core.EditMessageInput{Text: "updated reply text"}); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	waitUntil(t, "edited turn finished", func() bool {
		cur, err := app.workspaceReader().ThreadByID(th.ID)
		return err == nil && cur.Status == "ready" && len(cur.Messages) == 2 && cur.Messages[0].Text == "updated reply text"
	})
	app.savePreferences()
	loaded, err = config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if len(loaded.Threads) != 1 || len(loaded.Threads[0].Messages) != 2 || loaded.Threads[0].Messages[0].Text != "updated reply text" {
		t.Fatalf("unexpected persisted messages: %+v", loaded.Threads)
	}
}
