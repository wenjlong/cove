package coveui

import (
	"path/filepath"
	"testing"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harnessfixture"
)

// savedMessagesForTest routes a UI thread through the real *core.Engine
// single-writer persistence path and returns the persisted SavedMessage slice.
func savedMessagesForTest(t *testing.T, a *App, th *Thread) []config.SavedMessage {
	t.Helper()
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	if th.ID == "" {
		cp := *th
		cp.ID = "saved-test-thread"
		th = &cp
	}
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		DisableDefaultRunner:  true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()
	rec := fixtureThreadRecord(a, th)
	rec.Status = "ready"
	if _, err := eng.RegisterDesktopThread(rec); err != nil {
		t.Fatalf("RegisterDesktopThread: %v", err)
	}
	saved, err := config.LoadThreadMessages(prefsPath, th.ID)
	if err != nil {
		t.Fatalf("LoadThreadMessages: %v", err)
	}
	return saved
}

// savedMessageTextsForTest is a helper for assertions that only need count/text.
func savedMessageCountForTest(t *testing.T, th *Thread) int {
	t.Helper()
	return len(savedMessagesForTest(t, nil, th))
}
