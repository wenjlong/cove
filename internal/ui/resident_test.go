package coveui

import (
	"context"
	"path/filepath"
	"testing"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/remote"
)

func TestResidentDesktopPersistenceAndPairing(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	var saved config.WorkspaceUpdate
	app.resident = &residentDesktop{save: func(batch config.WorkspaceUpdate) error { saved = batch; return nil }}
	app.WorkspaceName = "synthetic workspace"
	app.MobileSyncEnabled = true
	app.applyResidentStatus(remote.SyncStatus{Addr: "127.0.0.1:12345", PairCode: "SYNTHETIC", Devices: 2, Relay: remote.RelayStatus{State: remote.RelayConnected, PublicURL: "https://relay.invalid/h/fixture"}})
	if !app.RemoteRunning() || app.RemotePairingCode() != "SYNTHETIC" || app.RemotePairedDeviceCount() != 2 || app.RemotePairingURL() != "https://relay.invalid/h/fixture" {
		t.Fatal("missing service pairing status")
	}
	app.Close()
	if saved.Index.WorkspaceName != "synthetic workspace" || !saved.Index.MobileSyncOn() {
		t.Fatalf("close failed to persist workspace through service: %+v", saved.Index)
	}
}

func TestResidentQueuedPromptRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	p := config.DefaultPreferences()
	p.Onboarded = true
	p.Threads = []config.SavedThread{{ID: "thread", Workspace: "quick", Provider: "codex"}}
	app.ApplyPreferences(path, p)
	added, err := app.workspaceMutator().AddQueuedMessage(context.Background(), app.threads()[0].ID, core.SendMessageInput{
		Text:             "synthetic",
		QuotedFiles:      []string{"sample.txt"},
		LocalAttachments: []core.StagedAttachment{{Name: "synthetic.png", Path: "synthetic.png", IsImage: true}},
	})
	if err != nil {
		t.Fatalf("AddQueuedMessage: %v", err)
	}
	app.Close()
	next := NewApp()
	next.DisableLiveTerminal()
	defer next.Close()
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	next.ApplyPreferences(path, saved)
	q := next.threads()[0].Queue
	if len(q) != 1 || q[0].ID != added.ID || len(q[0].Attachments) != 1 || !q[0].Attachments[0].IsImage || len(q[0].QuotedRefs) != 1 {
		t.Fatalf("queue not restored: %+v (want ID %q)", q, added.ID)
	}
}
