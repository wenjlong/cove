package coveui

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"
)

func (a *App) muteEngineEcho(fn func()) {
	if a == nil {
		fn()
		return
	}
	prev := a.suppressEngineEcho.Swap(true)
	defer a.suppressEngineEcho.Store(prev)
	fn()
}

// withEngineThreadEchoMuted runs a semantic thread mutation while the caller
// applies its returned canonical values locally, avoiding a duplicate
// invalidation render.
func (a *App) withEngineThreadEchoMuted(fn func() (core.Thread, error)) (core.Thread, error) {
	var value core.Thread
	var err error
	a.muteEngineEcho(func() { value, err = fn() })
	return value, err
}

func savedAttachmentsFromView(atts []Attachment) []core.StagedAttachment {
	if len(atts) == 0 {
		return nil
	}
	out := make([]core.StagedAttachment, 0, len(atts))
	for _, att := range atts {
		out = append(out, config.SavedAttachment{
			ID:      att.ID,
			Name:    att.Name,
			Path:    att.Path,
			Size:    att.Size,
			IsImage: att.IsImage,
			IsDir:   att.IsDir,
		})
	}
	return out
}

// ensureEngineThread returns the Engine that owns t. Newly created or imported
// threads are registered through the workspace seam before any turn or
// mutation reaches the Engine.
func (a *App) ensureEngineThread(t *Thread) (*core.Engine, error) {
	if a == nil || t == nil {
		return nil, errors.New("thread is not eligible for Engine state")
	}
	ws := a.workspaceAdapter()
	if ws.ownsDemoThread(t.ID) {
		return nil, errors.New("thread is not eligible for Engine state")
	}
	eng := a.ensureEngine()
	if eng == nil {
		return nil, errors.New(i18n.T(a.currentLocaleTag(), "error.workspaceEngineUnavailable"))
	}
	a.configureEnginePersistence(eng)
	if !ws.engineOwnsThread(t.ID) {
		if _, err := ws.adoptRealThread(context.Background(), initialThreadRecord(a, t, true)); err != nil {
			return nil, err
		}
	}
	return eng, nil
}

// prepareEngineThreadForTurn ensures the Engine owns t before the Engine
// decorates the outgoing request.
func (a *App) prepareEngineThreadForTurn(t *Thread) *core.Engine {
	if t == nil {
		return nil
	}
	eng, err := a.ensureEngineThread(t)
	if err != nil || eng == nil {
		return nil
	}
	// Starting a new Chat turn supersedes any in-flight TUI capture sync on
	// the same thread; cancel its ephemeral Sidecar cancellation token now.
	t.cancelPendingTUISync()
	return eng
}

// reportMutationFailure shows feedback for a rejected semantic mutation and
// restores the transient thread view from the last committed canonical value.
func (a *App) reportMutationFailure(th *Thread, err error) {
	if a == nil || err == nil {
		return
	}
	if th != nil && th.ID != "" {
		a.reloadThreadFromEngine(th.ID)
	}
	a.toast(i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": err.Error()}))
	a.markChat()
	a.markSidebar()
}

func filepathBaseAny(paths ...string) string {
	for _, p := range paths {
		if strings.TrimSpace(p) != "" {
			return filepath.Base(p)
		}
	}
	return ""
}
