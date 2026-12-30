package remote

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harness"
	"cove/internal/hostmaint"
)

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

// RunServeCLI executes the headless `cove serve` daemon for always-on remote
// mobile access over Tailscale.
func RunServeCLI(args []string, version string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	status := fs.Bool("status", false, "Show the current Cove service without starting one")
	prepareUpdate := fs.Bool("prepare-update", false, "Wait for an idle desktop-managed service to stop before replacing Cove")
	stopRuns := fs.Bool("stop-runs", false, "Cancel active agent turns when preparing a desktop-managed service for update")
	shutdown := fs.Bool("stop", false, "Stop the local service if no desktop or agent is active")
	desktopDir := fs.String("desktop-dir", "", "Serve local desktop agent tasks from a private directory")
	addr := fs.String("addr", "0.0.0.0:8420", "Listen address (defaults to LAN 0.0.0.0:8420; use 127.0.0.1:8420 for loopback only)")
	hostName := fs.String("host-name", DefaultHostname(), "Display name shown in Cove Mobile")
	publicHost := fs.String("public-host", "", "Explicit host or URL advertised to mobile clients (auto-detects LAN IP if empty)")
	hookPort := fs.String("hook-port", "", "Loopback HookServer port (defaults to preferences.json)")
	apnsKey := fs.String("apns-key", os.Getenv("COVE_APNS_KEY"), "Path to Apple APNs .p8 AuthKey")
	apnsKeyID := fs.String("apns-key-id", os.Getenv("COVE_APNS_KEY_ID"), "Apple APNs 10-char Key ID")
	apnsTeamID := fs.String("apns-team-id", os.Getenv("COVE_APNS_TEAM_ID"), "Apple Developer Team ID")
	apnsBundleID := fs.String("apns-bundle-id", "dev.cove.mobile", "iOS App Bundle Identifier")
	apnsSandbox := fs.Bool("apns-sandbox", true, "Use APNs sandbox endpoint (true for Xcode debug builds)")
	printLaunchd := fs.Bool("print-launchd", false, "Print a ready-to-use macOS launchd plist and exit")
	noTailscale := fs.Bool("no-tailscale", false, "Do not auto-advertise the Tailscale address in the pairing QR (LAN only)")
	pairScopes := fs.String("pair-scopes", "workspace", "Comma-separated scopes for the startup pairing code (workspace,terminal,admin)")
	relayURL := fs.String("relay", os.Getenv("COVE_RELAY_URL"), "Self-hosted Cove relay server URL (e.g. https://cove.example.com)")
	relaySecret := fs.String("relay-secret", os.Getenv("COVE_RELAY_SECRET"), "Shared secret for authenticating with the Cove relay server")
	relayHostID := fs.String("relay-host-id", os.Getenv("COVE_RELAY_HOST_ID"), "Stable host ID registered on the relay server (auto-generated and persisted if empty)")
	var repos multiFlag
	fs.Var(&repos, "repo", "Register a local Git repository path (repeatable)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *printLaunchd {
		exe, _ := os.Executable()
		fmt.Print(RenderLaunchdPlist(exe, *addr, *hostName))
		return nil
	}

	prefsPath, err := config.DefaultPath()
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}
	devicesPath, err := DefaultAuthPath()
	if err != nil {
		return fmt.Errorf("resolve devices path: %w", err)
	}

	auto := *desktopDir != ""
	if auto && filepath.Clean(*desktopDir) != filepath.Join(filepath.Dir(prefsPath), "background") {
		return fmt.Errorf("invalid desktop directory")
	}
	client := NewDesktopClient(prefsPath, "")
	if *prepareUpdate {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return client.prepareUpdate(ctx, *stopRuns)
	}
	if *status || *shutdown || len(args) == 0 && client.ping(context.Background()) == nil {
		if *shutdown {
			return client.stop(context.Background())
		}
		info, err := client.Sync(context.Background(), nil)
		if err != nil {
			return fmt.Errorf("Cove service unavailable: %w", err)
		}
		addr := info.Addr
		if addr == "" {
			addr = "disabled"
		}
		fmt.Printf("Cove service %s running (workspace protocol %d, mobile sync %s, paired devices %d)\n", info.ServiceVersion, info.WorkspaceProtocol, addr, info.Devices)
		return nil
	}
	// Acquire ownership before reading preferences or creating a persistent relay ID.
	lock, err := acquireService(client.root)
	if err != nil {
		return err
	}
	defer lock.Close()
	agent.HydrateShellPATH()
	prefs, err := config.Load(prefsPath)
	if err != nil {
		return err
	}
	if auto {
		*relayURL, *relaySecret, *relayHostID = "", "", ""
		if prefs.RelayEnabled && prefs.MobileSyncOn() {
			if secPath, secErr := DefaultRelaySecretPath(); secErr == nil {
				*relaySecret, _ = LoadRelaySecret(secPath)
			}
			if norm, err := NormalizeRelayBaseURL(prefs.RelayURL); err == nil && *relaySecret != "" {
				*relayURL = norm
			}
		}
		if prefs.WorkspaceName != "" {
			*hostName = prefs.WorkspaceName
		}
	}
	_, listenPort, _ := net.SplitHostPort(*addr)
	lanHost := DetectLANAddress(*addr)
	var tsStatus TailscaleStatus
	if !auto && strings.TrimSpace(*publicHost) == "" && !*noTailscale {
		tsStatus = DetectTailscaleSystem(listenPort)
	}
	advHost, viaTailscale := resolveServeAdvertisedHost(*publicHost, lanHost, tsStatus, *noTailscale, listenPort)

	cleanRelayURL := strings.TrimSpace(*relayURL)
	cleanRelaySecret := strings.TrimSpace(*relaySecret)
	cleanRelayHostID := strings.TrimSpace(*relayHostID)
	if cleanRelayURL != "" {
		normRelay, normErr := NormalizeRelayBaseURL(cleanRelayURL)
		if normErr != nil {
			return fmt.Errorf("invalid --relay URL: %w", normErr)
		}
		cleanRelayURL = normRelay
		if cleanRelaySecret == "" {
			if secPath, secErr := DefaultRelaySecretPath(); secErr == nil {
				cleanRelaySecret, _ = LoadRelaySecret(secPath)
			}
		}
		if cleanRelaySecret == "" {
			return fmt.Errorf("--relay-secret (or COVE_RELAY_SECRET) is required when --relay is set")
		}
		if cleanRelayHostID == "" {
			cleanRelayHostID = prefs.RelayHostID
			if !ValidateRelayHostID(cleanRelayHostID) {
				cleanRelayHostID = GenerateRelayHostID()
				prefs.RelayHostID = cleanRelayHostID
				if err := config.Save(prefsPath, prefs); err != nil {
					return err
				}
			}
		} else if !ValidateRelayHostID(cleanRelayHostID) {
			return fmt.Errorf("invalid --relay-host-id %q", cleanRelayHostID)
		}
		if strings.TrimSpace(*publicHost) == "" {
			advHost = RelayPublicHostURL(cleanRelayURL, cleanRelayHostID)
			viaTailscale = false
		}
	}

	auth, err := NewAuthStore(devicesPath)
	if err != nil {
		return fmt.Errorf("load paired devices: %w", err)
	}

	var notifier core.Notifier
	if strings.TrimSpace(*apnsKey) != "" && strings.TrimSpace(*apnsKeyID) != "" && strings.TrimSpace(*apnsTeamID) != "" {
		apns, err := NewAPNSClient(APNSConfig{
			KeyPath:  *apnsKey,
			KeyID:    *apnsKeyID,
			TeamID:   *apnsTeamID,
			BundleID: *apnsBundleID,
			Sandbox:  *apnsSandbox,
		}, auth)
		if err != nil {
			return fmt.Errorf("init APNs client: %w", err)
		}
		notifier = apns
	}

	if *hookPort == "" && !auto {
		*hookPort = prefs.HookPort
	}
	settings := SyncSettings{Enabled: !auto || prefs.MobileSyncOn(), RelayURL: cleanRelayURL, RelaySecret: cleanRelaySecret, RelayHostID: cleanRelayHostID}
	runner := agent.NewExecRunner()
	runner.SetPreventSleep(prefs.PreventSleep)
	return withServeRegistry(func() harness.Registry {
		return agent.NewHarnessRegistry(agent.RegistryOptions{Runner: runner})
	}, func(registry harness.Registry) error {
		host, err := startResident(core.Options{
			PrefsPath:       prefsPath,
			HostName:        *hostName,
			TailscaleHost:   advHost,
			Version:         version,
			Notifier:        notifier,
			Harnesses:       registry,
			HostMaintenance: hostmaint.New(),
		}, auth, runner, lock, startup{botsDesktopOnly: !prefs.BotsResidentOn(), threads: prefs.Threads, addr: *addr, manual: !auto, hookPort: *hookPort, repos: repos, settings: settings})
		if err != nil {
			return fmt.Errorf("init cove core engine: %w", err)
		}
		defer host.close()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		wait := func() {
			select {
			case <-ctx.Done():
			case <-host.stopRequested:
			}
		}
		if auto {
			wait()
			return nil
		}

		pairCode := auth.CreatePairingCodeWithScopes(10*time.Minute, strings.Split(*pairScopes, ","))
		baseURL := AdvertisedBaseURL(advHost)
		pairURI := fmt.Sprintf("cove://pair?host=%s&code=%s", url.QueryEscape(baseURL), url.QueryEscape(pairCode))

		fmt.Printf("Cove headless daemon (%s) listening on http://%s\n", version, host.info(false, nil).Addr)
		if host.runs.hooks != nil {
			fmt.Printf("Loopback HookServer: %s\n", host.runs.hooks.BaseURL())
		}
		if notifier != nil {
			fmt.Printf("APNs Direct Push: enabled (bundle=%s, sandbox=%v)\n", *apnsBundleID, *apnsSandbox)
		} else {
			fmt.Printf("APNs Direct Push: disabled (set --apns-key, --apns-key-id, --apns-team-id to enable)\n")
		}
		fmt.Printf("\nLAN address (same Wi-Fi):\n  %s\n", AdvertisedBaseURL(lanHost))
		if tsURL := tsStatus.BaseURL(listenPort); tsURL != "" {
			fmt.Printf("Tailscale address (any network):\n  %s\n", tsURL)
		}
		if cleanRelayURL != "" {
			fmt.Printf("Relay address (any network, no VPN):\n  %s\n", RelayPublicHostURL(cleanRelayURL, cleanRelayHostID))
		} else if viaTailscale {
			fmt.Printf("Pairing QR advertises Tailscale (use --no-tailscale for LAN only).\n")
		}
		fmt.Printf("\nOne-time mobile pairing code (valid 10m): %s\n", pairCode)
		fmt.Printf("Pairing URI: %s\n\n", pairURI)

		wait()
		return nil
	})
}

func withServeRegistry(open func() harness.Registry, run func(harness.Registry) error) (err error) {
	registry := open()
	if registry == nil {
		return errors.New("harness registry unavailable")
	}
	defer func() {
		if closeErr := registry.Close(context.Background()); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	return run(registry)
}

// RenderLaunchdPlist outputs a macOS LaunchAgent plist so `cove serve` runs
// automatically on boot for an always-on Mac mini / Mac Studio host.
func RenderLaunchdPlist(binaryPath, addr, hostName string) string {
	return renderLaunchdPlist(binaryPath, addr, hostName, "/tmp/cove-serve.out.log", "/tmp/cove-serve.err.log", os.Getenv)
}

func renderLaunchdPlist(binaryPath, addr, hostName, outLogPath, errLogPath string, getenv func(string) string) string {
	if binaryPath == "" {
		binaryPath = "/usr/local/bin/cove"
	}
	var envBlock strings.Builder
	for _, key := range launchAgentEnvKeys {
		if val := getenv(key); val != "" {
			if envBlock.Len() == 0 {
				envBlock.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
			}
			envBlock.WriteString("    <key>")
			envBlock.WriteString(escapeXML(key))
			envBlock.WriteString("</key>\n    <string>")
			envBlock.WriteString(escapeXML(val))
			envBlock.WriteString("</string>\n")
		}
	}
	if envBlock.Len() > 0 {
		envBlock.WriteString("  </dict>\n")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>dev.cove.serve</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
    <string>--addr</string>
    <string>%s</string>
    <string>--host-name</string>
    <string>%s</string>
  </array>
%s  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, escapeXML(binaryPath), escapeXML(addr), escapeXML(hostName), envBlock.String(), escapeXML(outLogPath), escapeXML(errLogPath))
}

// DefaultHostname returns the local machine's clean hostname for display in Cove Mobile.
func DefaultHostname() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "Cove Host"
	}
	return strings.TrimSuffix(strings.TrimSpace(h), ".local")
}

// DetectLANAddress formats the machine's preferred private LAN IPv4 address with listenAddr's port.
func DetectLANAddress(listenAddr string) string {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil || port == "" {
		port = "8420"
	}
	if ip := preferredLANIPv4(); ip != "" {
		return net.JoinHostPort(ip, port)
	}
	return listenAddr
}

// AdvertisedBaseURL normalizes a host or URL into an HTTP(S) base URL without trailing slash.
func AdvertisedBaseURL(hostOrURL string) string {
	h := strings.TrimSpace(hostOrURL)
	if strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "https://") {
		return strings.TrimRight(h, "/")
	}
	return "http://" + h
}

// preferredLANIPv4 picks the host's primary private IPv4 address (preferring
// 192.168.x.x / 10.x.x.x / 172.16-31.x.x on an active non-loopback interface).
func preferredLANIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if ip4.IsPrivate() {
				// Prefer typical home/office Wi-Fi subnet 192.168.* first.
				if ip4[0] == 192 && ip4[1] == 168 {
					return ip4.String()
				}
				if fallback == "" {
					fallback = ip4.String()
				}
			}
		}
	}
	return fallback
}

// resolveServeAdvertisedHost picks the host/URL embedded in `cove serve`'s
// pairing URI: an explicit --public-host, then the detected Tailscale URL
// (reachable from any network), then the LAN address. viaTailscale reports
// whether the Tailscale URL was chosen.
func resolveServeAdvertisedHost(publicHost, lanHost string, ts TailscaleStatus, noTailscale bool, port string) (string, bool) {
	if h := strings.TrimSpace(publicHost); h != "" {
		return h, false
	}
	if !noTailscale {
		if u := ts.BaseURL(port); u != "" {
			return u, true
		}
	}
	return lanHost, false
}
