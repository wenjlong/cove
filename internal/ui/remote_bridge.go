package coveui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
)

// remoteSyncState holds the embedded LAN HTTP + SSE server so mobile clients
// share live in-process state and real-time streaming updates with Desktop Cove.
type remoteSyncState struct {
	devices         int
	pairedDevices   []remote.PublicDevice
	pairScopePreset int // 0 = workspace, 1 = workspace+terminal, 2 = workspace+terminal+admin
	mu              sync.RWMutex
	bus             *core.EventBus
	auth            *remote.AuthStore
	handler         http.Handler
	server          *http.Server
	shutdownCancel  context.CancelFunc
	listener        net.Listener
	listenAddr      string
	lanURL          string
	// tailscaleURL is the detected tailnet base URL ("" when Tailscale is
	// unavailable); relayURL is the active self-hosted relay base URL;
	// pairingURL is whichever URL the pairing QR currently advertises.
	tailscaleURL string
	customURL    string
	customErr    string
	relayURL     string
	relayTunnel  *remote.RelayTunnel
	relayStatus  remote.RelayStatus
	relayErr     string
	pairingURL   string
	pairingCode  string
	pairingURI   string
	qrSVGURI     string
	qrSVG        *ui.SVG
	errMsg       string

	lastDeltaMu sync.Mutex
	lastDeltaAt map[string]time.Time
}

// StartRemoteServer starts Cove's embedded LAN HTTP + SSE server inside the
// desktop app process so desktop and mobile stay synchronized in real time.
func (a *App) StartRemoteServer(listenAddr, devicesPath string) error {
	if a.RemoteRunning() {
		return nil
	}
	if strings.TrimSpace(listenAddr) == "" {
		listenAddr = "0.0.0.0:8420"
	}
	if strings.TrimSpace(devicesPath) == "" {
		var err error
		devicesPath, err = remote.DefaultAuthPath()
		if err != nil {
			a.setRemoteError(err.Error())
			return err
		}
	}

	auth, err := remote.NewAuthStore(devicesPath)
	if err != nil {
		a.setRemoteError(err.Error())
		return err
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		a.setRemoteError(err.Error())
		return err
	}

	actualAddr := ln.Addr().String()
	advHost := remote.DetectLANAddress(actualAddr)
	lanURL := remote.AdvertisedBaseURL(advHost)
	pairCode := auth.CreatePairingCode(10 * time.Minute)

	eng := a.ensureEngine()
	a.syncEngineReposAndPrefs(eng)
	handler := remote.NewServer(eng, auth)
	serverCtx, serverCancel := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return serverCtx
		},
	}

	a.remote.mu.Lock()
	a.remote.auth = auth
	a.remote.handler = handler
	a.remote.server = srv
	a.remote.shutdownCancel = serverCancel
	a.remote.listener = ln
	a.remote.listenAddr = actualAddr
	a.remote.lanURL = lanURL
	a.remote.tailscaleURL = ""
	a.remote.customURL = ""
	a.remote.customErr = ""
	if norm, normErr := remote.NormalizeCustomEndpointURL(a.CustomSyncURL); normErr == nil && norm != "" {
		a.remote.customURL = norm
	}
	a.remote.relayURL = ""
	a.remote.relayErr = ""
	a.remote.errMsg = ""
	a.remote.mu.Unlock()
	a.setRemotePairing(pairCode)

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.setRemoteError(err.Error())
		}
	}()

	if a.tailscaleDetect != nil {
		go a.refreshTailscaleStatus()
	}
	if a.RelayEnabled && strings.TrimSpace(a.RelayURL) != "" && strings.TrimSpace(a.RelaySecret) != "" {
		_ = a.restartRelayTunnel()
	}
	a.markSettings()
	return nil
}

// StopRemoteServer shuts down the embedded LAN HTTP + SSE server and any active
// outbound relay tunnel cleanly without blocking the UI thread or deadlocking
// against in-flight runOnUISync mobile handlers.
func (a *App) StopRemoteServer() {
	a.remote.mu.Lock()
	srv := a.remote.server
	cancelBase := a.remote.shutdownCancel
	ln := a.remote.listener
	tunnel := a.remote.relayTunnel
	a.remote.server = nil
	a.remote.shutdownCancel = nil
	a.remote.listener = nil
	a.remote.handler = nil
	a.remote.relayTunnel = nil
	a.remote.relayURL = ""
	a.remote.relayStatus = remote.RelayStatus{State: remote.RelayDisconnected}
	a.remote.qrSVGURI = ""
	a.remote.qrSVG = nil
	a.remote.mu.Unlock()

	// Cancel BaseContext immediately so active SSE /api/events streams exit
	// right away instead of stalling http.Server.Shutdown for the full timeout.
	if cancelBase != nil {
		cancelBase()
	}

	teardown := func() {
		if tunnel != nil {
			tunnel.Stop()
		}
		if srv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := srv.Shutdown(ctx); err != nil {
				_ = srv.Close()
			}
		} else if ln != nil {
			_ = ln.Close()
		}
	}
	if a.Win != nil {
		go teardown()
	} else {
		teardown()
	}
	a.markSettings()
}

// SetMobileSyncEnabled toggles the embedded LAN sync server on or off,
// persists the user preference, and refreshes Settings and QR modal overlays.
func (a *App) SetMobileSyncEnabled(on bool) error {
	return a.setMobileSyncEnabledAt(on, "0.0.0.0:8420", "")
}

func (a *App) setMobileSyncEnabledAt(on bool, listenAddr, devicesPath string) error {
	a.MobileSyncEnabled = on
	if a.sig.inited && a.sig.mobileSyncEnabled != nil {
		a.sig.mobileSyncEnabled.Set(on)
	}
	var err error
	if a.resident != nil {
		if !on {
			a.MobileQRModalOpen = false
		}
		a.updateResidentSync(on)
	} else if on {
		if !a.RemoteRunning() {
			err = a.StartRemoteServer(listenAddr, devicesPath)
		}
	} else {
		a.MobileQRModalOpen = false
		a.setRemoteError("")
		a.StopRemoteServer()
	}
	a.savePreferences()
	a.markSettings()
	a.markOverlays()
	return err
}

// RemoteQRSVG returns a cached vector QR code for the active pairing URI so
// the desktop pairing modal can render a crisp scannable code without allocating
// on every frame.
func (a *App) RemoteQRSVG() *ui.SVG {
	a.remote.mu.RLock()
	uri := a.remote.pairingURI
	if uri != "" && a.remote.qrSVG != nil && a.remote.qrSVGURI == uri {
		svg := a.remote.qrSVG
		a.remote.mu.RUnlock()
		return svg
	}
	a.remote.mu.RUnlock()

	if uri == "" {
		return nil
	}
	raw, err := remote.EncodeQRSVG(uri)
	if err != nil {
		return nil
	}
	parsed, err := ui.ParseSVG([]byte(raw))
	if err != nil {
		return nil
	}
	a.remote.mu.Lock()
	if a.remote.pairingURI == uri {
		a.remote.qrSVGURI = uri
		a.remote.qrSVG = parsed
	}
	a.remote.mu.Unlock()
	return parsed
}

// RemoteHandler creates an authenticated remote.Server handler backed directly
// by this App's canonical core.Engine without opening a network socket.
func (a *App) RemoteHandler(auth *remote.AuthStore) http.Handler {
	eng := a.ensureEngine()
	a.syncEngineReposAndPrefs(eng)
	a.remote.mu.Lock()
	a.remote.auth = auth
	a.remote.mu.Unlock()
	return remote.NewServer(eng, auth)
}

func (a *App) ensureRemoteBus() *core.EventBus {
	a.remote.mu.Lock()
	defer a.remote.mu.Unlock()
	if a.remote.bus == nil {
		a.remote.bus = core.NewEventBus(5000)
	}
	return a.remote.bus
}

func (a *App) setRemoteError(msg string) {
	a.remote.mu.Lock()
	a.remote.errMsg = msg
	a.remote.mu.Unlock()
}

// RemoteRunning reports whether the embedded desktop LAN sync server is active.
func (a *App) RemoteRunning() bool {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.server != nil || a.resident != nil && a.remote.listenAddr != ""
}

// RemoteLANURL returns the advertised LAN HTTP URL for iPhone pairing.
func (a *App) RemoteLANURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.lanURL
}

// RemotePairingCode returns the active one-time 8-char mobile pairing code.
func (a *App) RemotePairingCode() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.pairingCode
}

// RemotePairingURI returns the `cove://pair?...` URI for QR pairing.
func (a *App) RemotePairingURI() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.pairingURI
}

// RemoteError returns the last startup/runtime error, if any.
func (a *App) RemoteError() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.errMsg
}

// RemotePairedDeviceCount returns the number of paired mobile devices.
func (a *App) RemotePairedDeviceCount() int {
	if a.resident != nil {
		a.remote.mu.RLock()
		defer a.remote.mu.RUnlock()
		return a.remote.devices
	}
	a.remote.mu.RLock()
	auth := a.remote.auth
	a.remote.mu.RUnlock()
	if auth == nil {
		return 0
	}
	return len(auth.ListDevices())
}

// RemotePairedDevices returns the redacted list of devices paired with this host.
func (a *App) RemotePairedDevices() []remote.PublicDevice {
	if a.resident != nil {
		a.remote.mu.RLock()
		defer a.remote.mu.RUnlock()
		return slices.Clone(a.remote.pairedDevices)
	}
	a.remote.mu.RLock()
	auth := a.remote.auth
	a.remote.mu.RUnlock()
	if auth == nil {
		return nil
	}
	return auth.ListDevices()
}

func (a *App) selectedPairScopes() []string {
	a.remote.mu.RLock()
	preset := a.remote.pairScopePreset
	a.remote.mu.RUnlock()
	switch preset {
	case 1:
		return []string{remote.ScopeWorkspace, remote.ScopeTerminal}
	case 2:
		return []string{remote.ScopeWorkspace, remote.ScopeTerminal, remote.ScopeAdmin}
	default:
		return []string{remote.ScopeWorkspace}
	}
}

// SetRemoteDeviceScopes updates granted scopes (workspace/terminal/admin) for one paired device.
func (a *App) SetRemoteDeviceScopes(deviceID string, scopes []string) {
	if a.resident != nil {
		d := a.resident
		a.enqueuePersist(func() {
			if _, err := d.client.UpdateDeviceScopes(context.Background(), deviceID, scopes); err == nil {
				if info, sErr := d.client.Sync(context.Background(), nil); sErr == nil {
					a.postOnUI(func() { a.applyResidentStatus(info) })
				}
			}
		})
		return
	}
	a.remote.mu.RLock()
	auth := a.remote.auth
	a.remote.mu.RUnlock()
	if auth == nil {
		return
	}
	_, _ = auth.UpdateDeviceScopes(deviceID, scopes)
	a.markSettings()
}

// RevokeRemoteDevice revokes a paired device on this host.
func (a *App) RevokeRemoteDevice(deviceID string) {
	if a.resident != nil {
		d := a.resident
		a.enqueuePersist(func() {
			if err := d.client.RevokeDevice(context.Background(), deviceID); err == nil {
				if info, sErr := d.client.Sync(context.Background(), nil); sErr == nil {
					a.postOnUI(func() { a.applyResidentStatus(info) })
				}
			}
		})
		return
	}
	a.remote.mu.RLock()
	auth := a.remote.auth
	a.remote.mu.RUnlock()
	if auth == nil {
		return
	}
	auth.RevokeDevice(deviceID)
	a.markSettings()
}

// RegenerateRemotePairingCode mints a fresh 10-minute one-time pairing code
// using the currently selected pairing scope preset.
func (a *App) RegenerateRemotePairingCode() string {
	if a.resident != nil {
		a.updateResidentSync(true)
		return ""
	}
	a.remote.mu.RLock()
	auth := a.remote.auth
	a.remote.mu.RUnlock()
	if auth == nil {
		return ""
	}
	code := auth.CreatePairingCodeWithScopes(10*time.Minute, a.selectedPairScopes())
	a.setRemotePairing(code)
	a.markSettings()
	a.markOverlays()
	// Networks change (Tailscale toggled, Wi-Fi switched); re-probe so the
	// fresh code is paired with a reachable host.
	a.refreshTailscaleAsync()
	return code
}

// mobileSyncNetwork* values pin the pairing QR to a specific transport when
// multiple routes (self-hosted Relay, Custom forwarded URL, Tailscale, LAN)
// are available.
const (
	mobileSyncNetworkLAN       = "lan"
	mobileSyncNetworkTailscale = "tailscale"
	mobileSyncNetworkCustom    = "custom"
	mobileSyncNetworkRelay     = "relay"
)

func normalizeMobileSyncNetwork(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case mobileSyncNetworkLAN:
		return mobileSyncNetworkLAN
	case mobileSyncNetworkTailscale:
		return mobileSyncNetworkTailscale
	case mobileSyncNetworkCustom:
		return mobileSyncNetworkCustom
	case mobileSyncNetworkRelay:
		return mobileSyncNetworkRelay
	default:
		return ""
	}
}

func (a *App) relaySecretPath() string {
	if strings.TrimSpace(a.PrefsPath) != "" {
		return filepath.Join(filepath.Dir(a.PrefsPath), "relay-secret")
	}
	return ""
}

// setRemotePairing rebuilds the advertised base URL and `cove://pair` URI for
// code from the current LAN/Tailscale/Custom/Relay URLs and the user's network
// choice, and invalidates the cached QR code. Must run on the UI thread because
// it reads MobileSyncNetwork.
func (a *App) setRemotePairing(code string) {
	a.remote.mu.Lock()
	base := a.remote.lanURL
	switch a.MobileSyncNetwork {
	case mobileSyncNetworkLAN:
		base = a.remote.lanURL
	case mobileSyncNetworkRelay:
		if a.remote.relayURL != "" {
			base = a.remote.relayURL
		} else if a.remote.customURL != "" {
			base = a.remote.customURL
		} else if a.remote.tailscaleURL != "" {
			base = a.remote.tailscaleURL
		}
	case mobileSyncNetworkCustom:
		if a.remote.customURL != "" {
			base = a.remote.customURL
		} else if a.remote.relayURL != "" {
			base = a.remote.relayURL
		} else if a.remote.tailscaleURL != "" {
			base = a.remote.tailscaleURL
		}
	case mobileSyncNetworkTailscale:
		if a.remote.tailscaleURL != "" {
			base = a.remote.tailscaleURL
		}
	default:
		if a.remote.relayURL != "" {
			base = a.remote.relayURL
		} else if a.remote.customURL != "" {
			base = a.remote.customURL
		} else if a.remote.tailscaleURL != "" {
			base = a.remote.tailscaleURL
		}
	}
	a.remote.pairingURL = base
	a.remote.pairingCode = code
	a.remote.pairingURI = fmt.Sprintf("cove://pair?host=%s&code=%s", url.QueryEscape(base), url.QueryEscape(code))
	a.remote.qrSVGURI = ""
	a.remote.qrSVG = nil
	a.remote.mu.Unlock()
}

// ConfigureCustomSyncURL validates, persists, and activates a custom externally
// reachable URL (such as an frp / SSH port forward / Cloudflare Tunnel / reverse
// proxy address) for mobile QR pairing without rotating the pairing code.
func (a *App) ConfigureCustomSyncURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		a.CustomSyncURL = ""
		if a.sig.inited && a.sig.customSyncURL != nil {
			a.sig.customSyncURL.Set("")
		}
		a.remote.mu.Lock()
		a.remote.customURL = ""
		a.remote.customErr = ""
		a.remote.mu.Unlock()
		if a.MobileSyncNetwork == mobileSyncNetworkCustom {
			a.MobileSyncNetwork = ""
		}
		a.setRemotePairing(a.RemotePairingCode())
		a.savePreferences()
		a.markSettings()
		a.markOverlays()
		return nil
	}

	norm, err := remote.NormalizeCustomEndpointURL(trimmed)
	if err != nil {
		a.remote.mu.Lock()
		a.remote.customErr = err.Error()
		a.remote.mu.Unlock()
		a.markSettings()
		return err
	}

	a.CustomSyncURL = norm
	if a.sig.inited && a.sig.customSyncURL != nil {
		a.sig.customSyncURL.Set(norm)
	}
	a.remote.mu.Lock()
	a.remote.customURL = norm
	a.remote.customErr = ""
	a.remote.mu.Unlock()
	a.MobileSyncNetwork = mobileSyncNetworkCustom
	a.setRemotePairing(a.RemotePairingCode())
	a.savePreferences()
	a.markSettings()
	a.markOverlays()
	return nil
}

// RemoteCustomURL returns the active custom forwarded base URL, or "".
func (a *App) RemoteCustomURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.customURL
}

// RemoteCustomError returns the last custom URL validation error, or "".
func (a *App) RemoteCustomError() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.customErr
}

// ConfigureRelay updates the desktop app's self-hosted relay configuration,
// persists non-secret fields to preferences.json and the secret to a 0600 file,
// and starts or stops the outbound reverse tunnel immediately.
func (a *App) ConfigureRelay(rawURL, secret string, enabled bool) error {
	a.RelayURL = strings.TrimSpace(rawURL)
	a.RelaySecret = strings.TrimSpace(secret)
	a.RelayEnabled = enabled
	if a.sig.inited {
		if a.sig.relayURL != nil {
			a.sig.relayURL.Set(a.RelayURL)
		}
		if a.sig.relaySecret != nil {
			a.sig.relaySecret.Set(a.RelaySecret)
		}
	}

	if enabled {
		if !remote.ValidateRelayHostID(a.RelayHostID) {
			a.RelayHostID = remote.GenerateRelayHostID()
		}
		if norm, err := remote.NormalizeRelayBaseURL(a.RelayURL); err == nil {
			a.RelayURL = norm
			if a.sig.inited && a.sig.relayURL != nil {
				a.sig.relayURL.Set(a.RelayURL)
			}
		}
	}

	if secPath := a.relaySecretPath(); secPath != "" {
		_ = remote.SaveRelaySecret(secPath, a.RelaySecret)
	}

	var retErr error
	if a.resident != nil {
		if enabled {
			if _, err := remote.NormalizeRelayBaseURL(a.RelayURL); err != nil {
				return err
			}
			if a.RelaySecret == "" {
				return errors.New("relay secret is required")
			}
			a.MobileSyncNetwork = mobileSyncNetworkRelay
		} else if a.MobileSyncNetwork == mobileSyncNetworkRelay {
			a.MobileSyncNetwork = ""
		}
		a.updateResidentSync(false)
	} else if !enabled {
		a.stopRelayTunnel()
		if a.MobileSyncNetwork == mobileSyncNetworkRelay {
			a.MobileSyncNetwork = ""
		}
		a.setRemotePairing(a.RemotePairingCode())
	} else {
		retErr = a.restartRelayTunnel()
		if retErr == nil {
			a.MobileSyncNetwork = mobileSyncNetworkRelay
			a.setRemotePairing(a.RemotePairingCode())
		}
	}

	a.savePreferences()
	a.markSettings()
	a.markOverlays()
	return retErr
}

// SetRelayEnabled toggles the outbound relay tunnel using the currently entered
// RelayURL and RelaySecret.
func (a *App) SetRelayEnabled(on bool) error {
	return a.ConfigureRelay(a.RelayURL, a.RelaySecret, on)
}

func (a *App) stopRelayTunnel() {
	a.remote.mu.Lock()
	tunnel := a.remote.relayTunnel
	a.remote.relayTunnel = nil
	a.remote.relayURL = ""
	a.remote.relayErr = ""
	a.remote.relayStatus = remote.RelayStatus{State: remote.RelayDisconnected}
	a.remote.mu.Unlock()
	if tunnel != nil {
		if a.Win != nil {
			go tunnel.Stop()
		} else {
			tunnel.Stop()
		}
	}
}

func (a *App) restartRelayTunnel() error {
	a.stopRelayTunnel()

	a.remote.mu.RLock()
	handler := a.remote.handler
	a.remote.mu.RUnlock()
	if handler == nil {
		return nil
	}

	if !remote.ValidateRelayHostID(a.RelayHostID) {
		a.RelayHostID = remote.GenerateRelayHostID()
	}
	hostName := strings.TrimSpace(a.WorkspaceName)
	if hostName == "" {
		hostName = remote.DefaultHostname()
	}

	var tunnel *remote.RelayTunnel
	var err error
	tunnel, err = remote.NewRelayTunnel(remote.RelayTunnelConfig{
		RelayURL: a.RelayURL,
		Secret:   a.RelaySecret,
		HostID:   a.RelayHostID,
		HostName: hostName,
		Handler:  handler,
		OnStatus: func(st remote.RelayStatus) {
			a.runOnUI(func() {
				a.remote.mu.Lock()
				// Ignore stale callbacks from an already-replaced tunnel instance.
				if a.remote.relayTunnel != tunnel {
					a.remote.mu.Unlock()
					return
				}
				a.remote.relayStatus = st
				a.remote.relayErr = st.Err
				if st.PublicURL != "" {
					a.remote.relayURL = st.PublicURL
				}
				code := a.remote.pairingCode
				a.remote.mu.Unlock()
				a.setRemotePairing(code)
				a.markSettings()
				a.markOverlays()
			})
		},
	})
	if err != nil {
		a.remote.mu.Lock()
		a.remote.relayErr = err.Error()
		a.remote.relayStatus = remote.RelayStatus{State: remote.RelayDisconnected, Err: err.Error()}
		a.remote.mu.Unlock()
		return err
	}

	a.remote.mu.Lock()
	a.remote.relayTunnel = tunnel
	a.remote.relayURL = tunnel.PublicURL()
	a.remote.relayErr = ""
	a.remote.relayStatus = remote.RelayStatus{
		State:     remote.RelayConnecting,
		HostID:    tunnel.HostID(),
		PublicURL: tunnel.PublicURL(),
	}
	a.remote.mu.Unlock()
	tunnel.Start(context.Background())
	return nil
}

// RemoteRelayURL returns the externally reachable relay URL for this desktop host, or "".
func (a *App) RemoteRelayURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.relayURL
}

// RemoteRelayStatus returns the live outbound relay tunnel status.
func (a *App) RemoteRelayStatus() remote.RelayStatus {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.relayStatus
}

// RemoteRelayError returns the latest relay configuration or connection error.
func (a *App) RemoteRelayError() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.relayErr
}

// refreshTailscaleStatus probes Tailscale synchronously (blocking on the CLI)
// and applies the result on the UI thread. Never call it from the UI thread
// in live mode; use refreshTailscaleAsync instead.
func (a *App) refreshTailscaleStatus() {
	detect := a.tailscaleDetect
	if detect == nil {
		return
	}
	a.remote.mu.RLock()
	running := a.remote.server != nil || a.resident != nil && a.remote.listenAddr != ""
	listenAddr := a.remote.listenAddr
	a.remote.mu.RUnlock()
	if !running {
		return
	}
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return
	}
	tsURL := detect(port).BaseURL(port)
	a.runOnUI(func() {
		a.remote.mu.Lock()
		// The server may have been stopped/restarted on another port while
		// the CLI probe was running; drop stale results.
		stale := a.remote.server == nil && a.resident == nil || a.remote.listenAddr != listenAddr
		changed := !stale && a.remote.tailscaleURL != tsURL
		if changed {
			a.remote.tailscaleURL = tsURL
		}
		code := a.remote.pairingCode
		a.remote.mu.Unlock()
		if !changed {
			return
		}
		a.setRemotePairing(code)
		a.markSettings()
		a.markOverlays()
	})
}

// refreshTailscaleAsync re-probes Tailscale on a background goroutine.
func (a *App) refreshTailscaleAsync() {
	if a.tailscaleDetect == nil || !a.RemoteRunning() {
		return
	}
	go a.refreshTailscaleStatus()
}

// SetMobileSyncNetwork switches the pairing QR between Tailscale ("") and
// LAN ("lan") without rotating the pairing code, and persists the choice.
func (a *App) SetMobileSyncNetwork(network string) {
	network = normalizeMobileSyncNetwork(network)
	if a.MobileSyncNetwork == network {
		return
	}
	a.MobileSyncNetwork = network
	a.setRemotePairing(a.RemotePairingCode())
	a.savePreferences()
	a.markSettings()
	a.markOverlays()
}

// remoteListenPort returns the embedded server's TCP port (e.g. "8420").
func (a *App) remoteListenPort() string {
	a.remote.mu.RLock()
	addr := a.remote.listenAddr
	a.remote.mu.RUnlock()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "8420"
	}
	return port
}

// RemoteTailscaleURL returns the detected tailnet base URL, or "".
func (a *App) RemoteTailscaleURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.tailscaleURL
}

// RemotePairingURL returns the base URL currently embedded in the pairing QR.
func (a *App) RemotePairingURL() string {
	a.remote.mu.RLock()
	defer a.remote.mu.RUnlock()
	return a.remote.pairingURL
}

// publishRemoteEvent broadcasts an immediate real-time SSE update to all paired phones.
func (a *App) publishRemoteEvent(kind string, payload any) {
	a.remote.mu.RLock()
	bus := a.remote.bus
	a.remote.mu.RUnlock()
	if bus == nil {
		return
	}
	bus.Publish(kind, payload)
}

// publishRemoteDelta broadcasts streaming text/thinking deltas throttled to ~80ms
// per thread so mobile UI stays live and smooth without saturating SSE.
func (a *App) publishRemoteDelta(threadID string) {
	a.remote.mu.RLock()
	bus := a.remote.bus
	a.remote.mu.RUnlock()
	if bus == nil || threadID == "" {
		return
	}

	now := time.Now()
	a.remote.lastDeltaMu.Lock()
	if a.remote.lastDeltaAt == nil {
		a.remote.lastDeltaAt = make(map[string]time.Time)
	}
	if prev, ok := a.remote.lastDeltaAt[threadID]; ok && now.Sub(prev) < 80*time.Millisecond {
		a.remote.lastDeltaMu.Unlock()
		return
	}
	a.remote.lastDeltaAt[threadID] = now
	a.remote.lastDeltaMu.Unlock()

	bus.Publish("message.delta", map[string]any{
		"thread_id": threadID,
	})
}

// runOnUISync executes fn safely on the MyGo UI thread and waits for completion.
// When mutate is true, it also triggers a UI sync so desktop views update immediately.
func (a *App) runOnUISync(ctx context.Context, mutate bool, fn func()) error {
	if a.Win != nil {
		done := make(chan struct{})
		a.Win.Update(func() {
			defer close(done)
			fn()
			if mutate {
				a.Sync()
			}
		})
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return context.DeadlineExceeded
		}
	}

	a.testMu.Lock()
	a.deferSignalSync.Store(true)
	fn()
	a.deferSignalSync.Store(false)
	uiCtx := a.uiCtx
	a.testMu.Unlock()
	if mutate && uiCtx != nil {
		uiCtx.Post(a.Sync)
	}
	return nil
}
