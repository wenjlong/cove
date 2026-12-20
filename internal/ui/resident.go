package coveui

import (
	"context"
	"log"
	"slices"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/remote"
)

type residentDesktop struct {
	botChanges      chan struct{}
	lastBotRevision string
	client          *remote.DesktopClient
	lease           *remote.DesktopLease
	save            func(config.WorkspaceUpdate) error
}

// ConnectResident runs before creating a window. Load only after the daemon
// has drained any headless writes, including in-flight turn journals.
func (a *App) ConnectResident(ctx context.Context, path, executable string) error {
	client := remote.NewDesktopClient(path, executable)
	lease, err := client.Attach(ctx, a.AppVersion)
	if err != nil {
		return err
	}
	prefs, err := lease.Load()
	if err != nil {
		lease.Close()
		return err
	}
	a.resident = &residentDesktop{botChanges: make(chan struct{}, 1), client: client, lease: lease, save: lease.Save}
	a.EnableBackgroundRuns(client)
	a.ApplyPreferences(path, prefs)
	return nil
}

// StartResidentWorkspace publishes the live model only after the window and
// its run readers are ready to receive requests.
func (a *App) StartResidentWorkspace() {
	d := a.resident
	eng := a.ensureEngine()
	a.syncEngineReposAndPrefs(eng)
	d.lease.Serve(eng)
	mgr := a.ensureBotsManager()
	ctx := a.background.ctx
	a.updateResidentSync(a.MobileSyncEnabled)
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-d.lease.Done():
				// Continuing to edit a disconnected model could overwrite newer work.
				if ctx.Err() == nil && a.Win != nil {
					log.Print("Cove service disconnected, closing workspace")
					a.Win.Close()
				}
				return
			case <-ticker.C:
			case <-d.botChanges:
			}
			info, err := d.client.Sync(ctx, nil)
			if mgr != nil {
				mgr.SyncAllSidecars()
			}
			if err == nil {
				a.postOnUI(func() {
					if ctx.Err() == nil {
						a.applyResidentStatus(info)
					}
				})
			}
		}
	}()
}

func (a *App) updateResidentSync(pair bool) {
	settings := remote.SyncSettings{
		Enabled:    a.MobileSyncEnabled,
		Pair:       pair,
		PairScopes: a.selectedPairScopes(),
	}
	if a.RelayEnabled && a.RelayURL != "" && a.RelaySecret != "" {
		settings.RelayURL = a.RelayURL
		settings.RelayHostID = a.RelayHostID
		settings.RelaySecret = a.RelaySecret
	}
	d := a.resident
	// Preserve toggle order even if the user closes the window immediately.
	a.enqueuePersist(func() {
		info, err := d.client.Sync(context.Background(), &settings)
		if a.background.ctx.Err() != nil {
			return
		}
		a.postOnUI(func() {
			if err != nil {
				a.setRemoteError(err.Error())
				a.markSettings()
				return
			}
			a.applyResidentStatus(info)
			if pair {
				a.refreshTailscaleAsync()
			}
		})
	})
}

func (a *App) applyResidentStatus(info remote.SyncStatus) {
	if a.resident != nil && a.bots != nil && a.bots.mgr != nil && a.bots.mgr.Connectors().ApplyResidentStatus(info.ConnectorStatus) {
		a.markBots()
	}
	// Keep the staged-update modal in sync with live resident run counts so a
	// busy warning clears automatically once background turns finish.
	if a.Update.Phase == UpdateReady && !a.Update.Applying {
		ext := !info.DesktopManaged
		if a.Update.ActiveRuns != info.ActiveRuns || a.Update.ExternalService != ext {
			a.Update.ActiveRuns = info.ActiveRuns
			a.Update.ExternalService = ext
			a.markOverlays()
		}
	}
	a.remote.mu.Lock()
	if info.Addr == a.remote.listenAddr && info.Devices == a.remote.devices && len(info.PairedDevices) == len(a.remote.pairedDevices) && info.PairCode == "" && info.Relay == a.remote.relayStatus {
		a.remote.mu.Unlock()
		return
	}
	if info.Addr != a.remote.listenAddr {
		a.remote.listenAddr = info.Addr
		a.remote.lanURL = ""
		a.remote.tailscaleURL = ""
		if info.Addr != "" {
			a.remote.lanURL = remote.AdvertisedBaseURL(remote.DetectLANAddress(info.Addr))
		}
	}
	a.remote.devices = info.Devices
	a.remote.pairedDevices = slices.Clone(info.PairedDevices)
	a.remote.relayStatus = info.Relay
	a.remote.relayErr = info.Relay.Err
	a.remote.relayURL = info.Relay.PublicURL
	a.remote.customURL, _ = remote.NormalizeCustomEndpointURL(a.CustomSyncURL)
	a.remote.errMsg = ""
	code := info.PairCode
	if code == "" && info.Addr != "" {
		code = a.remote.pairingCode
	}
	a.remote.mu.Unlock()
	a.setRemotePairing(code)
	a.markSettings()
	a.markOverlays()
}

func saveQueue(queue []QueuedMessage) []config.SavedPrompt {
	var prompts []config.SavedPrompt
	for _, q := range queue {
		p := config.SavedPrompt{ID: q.ID, Text: q.Text, PermissionMode: string(q.PermissionMode), QuotedFiles: slices.Clone(q.QuotedRefs)}
		for _, f := range q.Attachments {
			p.Attachments = append(p.Attachments, config.SavedAttachment{ID: f.ID, Name: f.Name, Path: f.Path, IsImage: f.IsImage, IsDir: f.IsDir, Size: f.Size})
		}
		prompts = append(prompts, p)
	}
	return prompts
}

func restoreQueue(prompts []config.SavedPrompt) []QueuedMessage {
	var queue []QueuedMessage
	for _, p := range prompts {
		q := QueuedMessage{ID: p.ID, Text: p.Text, PermissionMode: agent.PermissionMode(p.PermissionMode), QuotedRefs: p.QuotedFiles}
		for _, f := range p.Attachments {
			id := f.ID
			if id == "" {
				id = f.Path
			}
			q.Attachments = append(q.Attachments, Attachment{ID: id, Name: f.Name, Path: f.Path, IsImage: f.IsImage, IsDir: f.IsDir, Size: f.Size})
		}
		queue = append(queue, q)
	}
	return queue
}
