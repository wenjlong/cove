// Command cove-smoke builds `cove-serve` with `-tags smoke` and runs
// deterministic, isolated end-to-end smoke checks against real local
// `cove-serve` and `cove-serve relay` subprocesses.
//
// Zero network access, zero real AI CLI calls, zero writes outside a temporary
// directory (isolated via COVE_PREFS_PATH and COVE_BOTS_DIR).
package main

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/remote"
)

const (
	smokeRelaySecret = "cove-smoke-relay-secret"
	smokeRelayHostID = "smoke-host-01"
	pollInterval     = 25 * time.Millisecond
)

var (
	loopbackHTTPClient = &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	loopbackSSEClient = &http.Client{
		Transport: &http.Transport{Proxy: nil},
	}
)

type flowResult struct {
	Name     string
	Duration time.Duration
	Evidence []string
	Err      error
}

type managedProc struct {
	cmd    *exec.Cmd
	mu     sync.Mutex
	lines  []string
	wakeCh chan struct{}
	waitCh chan error
	closed atomic.Bool
}

func (p *managedProc) recordLine(line string) {
	p.mu.Lock()
	p.lines = append(p.lines, line)
	p.mu.Unlock()
	select {
	case p.wakeCh <- struct{}{}:
	default:
	}
}

func (p *managedProc) logs() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.lines, "\n")
}

func (p *managedProc) waitForPrefix(ctx context.Context, prefix string) (string, error) {
	checked := 0
	scan := func() (string, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		for ; checked < len(p.lines); checked++ {
			trimmed := strings.TrimSpace(p.lines[checked])
			if strings.HasPrefix(trimmed, prefix) {
				return trimmed, true
			}
		}
		return "", false
	}

	if line, ok := scan(); ok {
		return line, nil
	}
	for {
		select {
		case <-p.wakeCh:
			if line, ok := scan(); ok {
				return line, nil
			}
		case err := <-p.waitCh:
			if line, ok := scan(); ok {
				return line, nil
			}
			if err == nil {
				err = fmt.Errorf("process exited before printing %q", prefix)
			}
			return "", fmt.Errorf("process exited waiting for %q: %w\nlogs:\n%s", prefix, err, p.logs())
		case <-ctx.Done():
			return "", fmt.Errorf("timed out waiting for %q: %w\nlogs:\n%s", prefix, ctx.Err(), p.logs())
		}
	}
}

func (p *managedProc) stop() {
	if p == nil || !p.closed.CompareAndSwap(false, true) {
		return
	}
	if p.cmd.Process != nil {
		if runtime.GOOS == "windows" {
			_ = p.cmd.Process.Kill()
		} else {
			_ = p.cmd.Process.Signal(os.Interrupt)
		}
	}
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-p.waitCh:
	case <-timer.C:
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		<-p.waitCh
	}
}

// filteredEnv strips inherited COVE_* variables (for example COVE_BOT_API,
// COVE_BOT_TOKEN, COVE_RELAY_*, COVE_APNS_*) before appending explicit smoke
// overrides so a smoke run never leaks into or talks to a live workspace.
func filteredEnv(overrides []string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(key), "COVE_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, overrides...)
}

func startProc(bin string, args []string, extraEnv []string) (*managedProc, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = filteredEnv(extraEnv)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &managedProc{
		cmd:    cmd,
		wakeCh: make(chan struct{}, 1),
		waitCh: make(chan error, 1),
	}
	var wg sync.WaitGroup
	scan := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for sc.Scan() {
			p.recordLine(sc.Text())
		}
	}
	wg.Add(2)
	go scan(stdout)
	go scan(stderr)
	go func() {
		wg.Wait()
		p.waitCh <- cmd.Wait()
		close(p.waitCh)
	}()
	return p, nil
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func pollUntil(ctx context.Context, fn func() (bool, error)) error {
	if ok, err := fn(); err != nil {
		return err
	} else if ok {
		return nil
	}
	t := time.NewTicker(pollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			ok, err := fn()
			if err != nil {
				return err
			}
			if ok {
				return nil
			}
		}
	}
}

func httpStatus(ctx context.Context, url string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := loopbackHTTPClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

func isolatedEnv(root string) (env []string, prefsPath string, botsDir string) {
	prefsPath = filepath.Join(root, "preferences.json")
	botsDir = filepath.Join(root, "bots")
	env = []string{
		"COVE_PREFS_PATH=" + prefsPath,
		"COVE_BOTS_DIR=" + botsDir,
		"COVE_DISABLE_KEYCHAIN=1",
		"COVE_SMOKE_FAKE_HARNESS=1",
	}
	return env, prefsPath, botsDir
}

func writeIsolatedPrefs(prefsPath string) error {
	if err := os.MkdirAll(filepath.Dir(prefsPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(prefsPath, []byte(`{"bots_resident_enabled":true}`), 0o600)
}

func initTempRepo(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	run := func(args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Cove Smoke",
			"GIT_AUTHOR_EMAIL=smoke@cove.local",
			"GIT_COMMITTER_NAME=Cove Smoke",
			"GIT_COMMITTER_EMAIL=smoke@cove.local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, string(out))
		}
		return nil
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Smoke Repo\n"), 0o644); err != nil {
		return err
	}
	if err := run("init", "-b", "main"); err != nil {
		return err
	}
	if err := run("add", "README.md"); err != nil {
		return err
	}
	return run("commit", "-m", "init smoke repo")
}

func parsePairCode(proc *managedProc, ctx context.Context) (string, error) {
	line, err := proc.waitForPrefix(ctx, "One-time mobile pairing code")
	if err != nil {
		return "", err
	}
	idx := strings.LastIndex(line, ":")
	if idx < 0 {
		return "", fmt.Errorf("unexpected pairing line: %q", line)
	}
	code := strings.TrimSpace(line[idx+1:])
	if code == "" {
		return "", fmt.Errorf("empty pairing code in line: %q", line)
	}
	return code, nil
}

func waitHealthy(ctx context.Context, url string, want int) error {
	return pollUntil(ctx, func() (bool, error) {
		code, err := httpStatus(ctx, url)
		if err != nil {
			return false, nil
		}
		return code == want, nil
	})
}

func openSSEConnected(ctx context.Context, url, token string) (*http.Response, chan string, <-chan struct{}, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("build SSE request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := loopbackSSEClient.Do(req)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open SSE %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, nil, nil, fmt.Errorf("SSE %s returned HTTP %d, want 200", url, resp.StatusCode)
	}
	lineCh := make(chan string, 128)
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		defer close(lineCh)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for sc.Scan() {
			select {
			case lineCh <- sc.Text():
			default:
			}
		}
	}()
	for {
		select {
		case line, ok := <-lineCh:
			if !ok {
				_ = resp.Body.Close()
				<-doneCh
				return nil, nil, nil, fmt.Errorf("SSE %s closed before ': connected' frame", url)
			}
			if strings.HasPrefix(line, ": connected") {
				return resp, lineCh, doneCh, nil
			}
		case <-ctx.Done():
			_ = resp.Body.Close()
			<-doneCh
			return nil, nil, nil, fmt.Errorf("timed out waiting for ': connected' frame on %s: %w", url, ctx.Err())
		}
	}
}

func buildSmokeBinary(outDir string) (string, error) {
	name := "cove-serve"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(outDir, name)
	cmd := exec.Command("go", "build", "-tags", "smoke", "-o", bin, "./cmd/cove-serve")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("build smoke cove-serve: %w\n%s", err, out.String())
	}
	return bin, nil
}

func runLocalTurnFlow(ctx context.Context, bin, root string) ([]string, error) {
	flowDir := filepath.Join(root, "local-turn")
	repoDir := filepath.Join(flowDir, "sample-repo")
	if err := initTempRepo(repoDir); err != nil {
		return nil, err
	}
	env, prefsPath, _ := isolatedEnv(filepath.Join(flowDir, "state"))
	if err := writeIsolatedPrefs(prefsPath); err != nil {
		return nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	proc, err := startProc(bin, []string{
		"--addr", fmt.Sprintf("127.0.0.1:%d", port),
		"--hook-port", "0",
		"--no-tailscale",
		"--pair-scopes", "workspace,terminal,admin",
		"--host-name", "SmokeLocalHost",
		"--repo", repoDir,
	}, env)
	if err != nil {
		return nil, err
	}
	defer proc.stop()

	pairCode, err := parsePairCode(proc, ctx)
	if err != nil {
		return nil, err
	}
	if err := waitHealthy(ctx, baseURL+"/api/v1/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("local host health: %w\nlogs:\n%s", err, proc.logs())
	}

	host, err := remote.PairHost(ctx, baseURL, pairCode, "Smoke Local Client")
	if err != nil {
		return nil, fmt.Errorf("pair local host: %w", err)
	}

	// Connect to the real server SSE stream and wait for `: connected` before
	// creating threads so we only count genuine server-emitted events (never
	// remote.Host.Watch's synthetic local `resync_required` callback).
	sseCtx, sseCancel := context.WithCancel(ctx)
	sseResp, sseLines, sseReaderDone, err := openSSEConnected(sseCtx, baseURL+"/api/v1/events", host.Token)
	if err != nil {
		sseCancel()
		return nil, err
	}
	var sseCount atomic.Int64
	sseCountDone := make(chan struct{})
	go func() {
		defer close(sseCountDone)
		for line := range sseLines {
			if strings.HasPrefix(line, "event:") {
				sseCount.Add(1)
			}
		}
	}()
	defer func() {
		sseCancel()
		_ = sseResp.Body.Close()
		<-sseReaderDone
		<-sseCountDone
	}()

	snap, err := host.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	if len(snap.Repos) == 0 {
		return nil, fmt.Errorf("expected registered repo in snapshot, got 0")
	}
	repo := snap.Repos[0]

	runProviderTurn := func(provider, prompt string) (core.Thread, string, error) {
		th, err := host.CreateThread(ctx, core.CreateThreadInput{
			RepoName:      repo.Name,
			RepoPath:      repo.Path,
			WorkspaceMode: "main",
			Provider:      provider,
			Prompt:        prompt,
		})
		if err != nil {
			return core.Thread{}, "", fmt.Errorf("create thread (%s): %w", provider, err)
		}
		want := fmt.Sprintf("[smoke-runner:%s] echo: %s", provider, prompt)
		var matched string
		var final core.Thread
		var lastDiag string
		err = pollUntil(ctx, func() (bool, error) {
			cur, err := host.Thread(ctx, th.ID)
			if err != nil {
				return false, err
			}
			var msgs []string
			for _, m := range cur.Messages {
				msgs = append(msgs, fmt.Sprintf("%s:%q", m.Role, m.Text))
				if m.Role == "assistant" && strings.Contains(m.Text, want) && cur.Status == "ready" {
					matched = strings.TrimSpace(m.Text)
					final = cur
					return true, nil
				}
			}
			lastDiag = fmt.Sprintf("status=%q provider=%q messages=[%s]", cur.Status, cur.Provider, strings.Join(msgs, ", "))
			return false, nil
		})
		if err != nil {
			return core.Thread{}, "", fmt.Errorf("wait for %s turn output %q: %w (last=%s)\nlogs:\n%s", provider, want, err, lastDiag, proc.logs())
		}
		return final, matched, nil
	}

	th1, out1, err := runProviderTurn("claude", "hello from smoke claude")
	if err != nil {
		return nil, err
	}
	th2, out2, err := runProviderTurn("codex", "hello from smoke codex")
	if err != nil {
		return nil, err
	}
	if err := pollUntil(ctx, func() (bool, error) {
		return sseCount.Load() > 0, nil
	}); err != nil {
		return nil, fmt.Errorf("expected real server SSE events during local turns: %w", err)
	}

	return []string{
		fmt.Sprintf("repo=%s", repo.Name),
		fmt.Sprintf("sse_events=%d", sseCount.Load()),
		fmt.Sprintf("claude_thread=%s reply=%q", th1.ID, out1),
		fmt.Sprintf("codex_thread=%s reply=%q", th2.ID, out2),
	}, nil
}

func runRelayFlow(ctx context.Context, bin, root string) ([]string, error) {
	flowDir := filepath.Join(root, "relay")
	env, prefsPath, _ := isolatedEnv(filepath.Join(flowDir, "state"))
	if err := writeIsolatedPrefs(prefsPath); err != nil {
		return nil, err
	}
	relayPort, err := freePort()
	if err != nil {
		return nil, err
	}
	relayBase := fmt.Sprintf("http://127.0.0.1:%d", relayPort)
	publicHostURL := relayBase + "/h/" + smokeRelayHostID

	relayProc, err := startProc(bin, []string{
		"relay",
		"--addr", fmt.Sprintf("127.0.0.1:%d", relayPort),
		"--secret", smokeRelaySecret,
		"--public-url", relayBase,
	}, env)
	if err != nil {
		return nil, err
	}
	defer relayProc.stop()

	if err := waitHealthy(ctx, relayBase+"/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("relay health: %w\nlogs:\n%s", err, relayProc.logs())
	}
	offlineCode, err := httpStatus(ctx, publicHostURL+"/api/v1/health")
	if err != nil {
		return nil, fmt.Errorf("relay offline probe: %w", err)
	}
	if offlineCode != http.StatusServiceUnavailable {
		return nil, fmt.Errorf("offline host status = %d, want 503", offlineCode)
	}

	startHost := func() (*managedProc, error) {
		hp, err := freePort()
		if err != nil {
			return nil, err
		}
		return startProc(bin, []string{
			"--addr", fmt.Sprintf("127.0.0.1:%d", hp),
			"--hook-port", "0",
			"--no-tailscale",
			"--pair-scopes", "workspace,terminal,admin",
			"--host-name", "SmokeRelayHost",
			"--relay", relayBase,
			"--relay-secret", smokeRelaySecret,
			"--relay-host-id", smokeRelayHostID,
		}, env)
	}

	hostProc, err := startHost()
	if err != nil {
		return nil, err
	}
	defer func() { hostProc.stop() }()

	pairCode, err := parsePairCode(hostProc, ctx)
	if err != nil {
		return nil, err
	}
	if err := waitHealthy(ctx, publicHostURL+"/api/v1/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("relay host tunnel online: %w\nrelay:\n%s\nhost:\n%s", err, relayProc.logs(), hostProc.logs())
	}

	// Pair through the relay tunnel.
	host, err := remote.PairHost(ctx, publicHostURL, pairCode, "Smoke Relay Client")
	if err != nil {
		return nil, fmt.Errorf("pair through relay: %w", err)
	}

	// Open SSE stream #1 and simultaneously fetch snapshot over stream #2.
	sseCtx, sseCancel := context.WithCancel(ctx)
	sseResp, _, sseDone, err := openSSEConnected(sseCtx, publicHostURL+"/api/v1/events", host.Token)
	if err != nil {
		sseCancel()
		return nil, fmt.Errorf("relay SSE: %w", err)
	}
	snap1, err := host.Snapshot(ctx)
	sseCancel()
	_ = sseResp.Body.Close()
	<-sseDone
	if err != nil {
		return nil, fmt.Errorf("relay multiplexed snapshot: %w", err)
	}

	// Disconnect host and confirm relay reports 503.
	hostProc.stop()
	if err := waitHealthy(ctx, publicHostURL+"/api/v1/health", http.StatusServiceUnavailable); err != nil {
		return nil, fmt.Errorf("relay offline after host stop: %w", err)
	}

	// Reconnect host with same isolated state and confirm previously paired token still works.
	hostProc, err = startHost()
	if err != nil {
		return nil, err
	}
	if _, err := parsePairCode(hostProc, ctx); err != nil {
		return nil, err
	}
	if err := waitHealthy(ctx, publicHostURL+"/api/v1/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("relay host reconnect online: %w\nhost:\n%s", err, hostProc.logs())
	}
	snap2, err := host.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshot after relay reconnect: %w", err)
	}

	return []string{
		fmt.Sprintf("offline_status=%d", offlineCode),
		fmt.Sprintf("paired_host=%s", snap1.Host.Name),
		"sse_connected=true",
		fmt.Sprintf("reconnect_status=200 host=%s", snap2.Host.Name),
	}, nil
}

func runBotTriggerFlow(ctx context.Context, bin, root string) ([]string, error) {
	flowDir := filepath.Join(root, "bot-trigger")
	env, prefsPath, botsDir := isolatedEnv(filepath.Join(flowDir, "state"))
	if err := writeIsolatedPrefs(prefsPath); err != nil {
		return nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	proc, err := startProc(bin, []string{
		"--addr", fmt.Sprintf("127.0.0.1:%d", port),
		"--hook-port", "0",
		"--no-tailscale",
		"--pair-scopes", "workspace,terminal,admin",
		"--host-name", "SmokeBotHost",
	}, env)
	if err != nil {
		return nil, err
	}
	defer proc.stop()

	pairCode, err := parsePairCode(proc, ctx)
	if err != nil {
		return nil, err
	}
	if err := waitHealthy(ctx, baseURL+"/api/v1/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("bot host health: %w\nlogs:\n%s", err, proc.logs())
	}

	host, err := remote.PairHost(ctx, baseURL, pairCode, "Smoke Bot Client")
	if err != nil {
		return nil, fmt.Errorf("pair bot host: %w", err)
	}

	bot, err := host.CreateBot(ctx, bots.CreateBotInput{
		Name:           "Smoke Guard",
		Purpose:        "Verify unattended bot turn denies non-auto-allowed approvals",
		Provider:       "claude",
		PermissionMode: "ask",
	})
	if err != nil {
		return nil, fmt.Errorf("create bot: %w", err)
	}

	auto, err := host.AddBotAutomation(ctx, bot.ID, bots.Automation{
		Title:    "Smoke Approval Gate",
		Trigger:  "Schedule",
		Schedule: "daily",
		Prompt:   "Run smoke check [smoke:approve]",
		Enabled:  true,
	})
	if err != nil {
		return nil, fmt.Errorf("add bot automation: %w", err)
	}

	if err := host.RunBotAutomation(ctx, bot.ID, auto.ID); err != nil {
		return nil, fmt.Errorf("run bot automation: %w", err)
	}

	const wantReply = "[smoke-bot] approval=deny"
	var observed string
	var lastDiag string
	err = pollUntil(ctx, func() (bool, error) {
		snap, err := host.BotsSnapshot(ctx)
		if err != nil {
			return false, err
		}
		for _, b := range snap.Bots {
			if b.ID != bot.ID {
				continue
			}
			var msgs []string
			for _, ch := range b.Chats {
				for _, m := range ch.Messages {
					msgs = append(msgs, fmt.Sprintf("%s:%q", m.Kind, m.Text))
					if m.Kind == "assistant" && strings.Contains(m.Text, wantReply) {
						observed = strings.TrimSpace(m.Text)
						return true, nil
					}
					if m.Kind == "assistant" && strings.Contains(m.Text, "approval=allow") {
						return false, fmt.Errorf("UNEXPECTED: unattended bot turn auto-allowed approval: %q", m.Text)
					}
				}
			}
			lastDiag = fmt.Sprintf("chats=%d perm=%q messages=[%s] activity=%d", len(b.Chats), b.PermissionMode, strings.Join(msgs, ", "), len(b.Activity))
		}
		return false, nil
	})
	if err != nil {
		return nil, fmt.Errorf("wait for unattended bot approval denial: %w (last=%s)\nlogs:\n%s", err, lastDiag, proc.logs())
	}

	// Verify self-management CLI (`cove-serve bot list`) against the isolated bots dir.
	cliCmd := exec.CommandContext(ctx, bin, "bot", "list")
	cliCmd.Env = filteredEnv(env)
	cliOut, err := cliCmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("cove-serve bot list: %w\n%s", err, string(cliOut))
	}
	if !strings.Contains(string(cliOut), "Smoke Guard") {
		return nil, fmt.Errorf("cove-serve bot list missing bot name 'Smoke Guard':\n%s", string(cliOut))
	}

	return []string{
		fmt.Sprintf("bot=%s (%s)", bot.ID, bot.Name),
		fmt.Sprintf("automation=%s", auto.ID),
		fmt.Sprintf("unattended_reply=%q", observed),
		fmt.Sprintf("cli_bot_list=exit_0 bots_dir=%s", botsDir),
	}, nil
}

func renderReport(format string, results []flowResult) {
	if format == "markdown" {
		fmt.Println("### Smoke Verification (`cmd/cove-smoke`)")
		fmt.Println()
		fmt.Println("| Flow | Status | Duration | Evidence |")
		fmt.Println("| --- | --- | --- | --- |")
		for _, r := range results {
			status := "PASS"
			ev := strings.Join(r.Evidence, "; ")
			if r.Err != nil {
				status = "FAIL"
				ev = r.Err.Error()
			}
			ev = strings.ReplaceAll(ev, "\r\n", " ")
			ev = strings.ReplaceAll(ev, "\n", " ")
			ev = strings.ReplaceAll(ev, "\r", " ")
			ev = strings.ReplaceAll(ev, "|", "\\|")
			fmt.Printf("| `%s` | %s | %s | %s |\n", r.Name, status, r.Duration.Round(time.Millisecond), ev)
		}
		return
	}

	for _, r := range results {
		status := "PASS"
		if r.Err != nil {
			status = "FAIL"
		}
		fmt.Printf("[%s] %s (%s)\n", status, r.Name, r.Duration.Round(time.Millisecond))
		for _, ev := range r.Evidence {
			fmt.Printf("  - %s\n", ev)
		}
		if r.Err != nil {
			fmt.Printf("  error: %v\n", r.Err)
		}
	}
}

func main() {
	flowFlag := flag.String("flow", "all", "Smoke flow to run: all, local-turn, relay, bot-trigger")
	formatFlag := flag.String("format", "text", "Output format: text, markdown")
	keep := flag.Bool("keep", false, "Keep temporary working directory after exit")
	timeout := flag.Duration("timeout", 45*time.Second, "Per-flow timeout")
	flag.Parse()

	var selected []string
	switch *flowFlag {
	case "all":
		selected = []string{"local-turn", "relay", "bot-trigger"}
	case "local-turn", "relay", "bot-trigger":
		selected = []string{*flowFlag}
	default:
		fmt.Fprintf(os.Stderr, "unknown --flow %q (expected all, local-turn, relay, or bot-trigger)\n", *flowFlag)
		os.Exit(2)
	}
	if *formatFlag != "text" && *formatFlag != "markdown" {
		fmt.Fprintf(os.Stderr, "unknown --format %q (expected text or markdown)\n", *formatFlag)
		os.Exit(2)
	}

	tmpDir, err := os.MkdirTemp("", "cove-smoke-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	if *keep {
		fmt.Fprintf(os.Stderr, "cove-smoke temp dir (kept): %s\n", tmpDir)
	} else {
		defer os.RemoveAll(tmpDir)
	}

	bin, err := buildSmokeBinary(tmpDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}

	rootCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	runners := map[string]func(context.Context, string, string) ([]string, error){
		"local-turn":  runLocalTurnFlow,
		"relay":       runRelayFlow,
		"bot-trigger": runBotTriggerFlow,
	}

	results := make([]flowResult, 0, len(selected))
	failed := false
	for _, name := range selected {
		if rootCtx.Err() != nil {
			results = append(results, flowResult{
				Name: name,
				Err:  fmt.Errorf("cancelled: %w", rootCtx.Err()),
			})
			failed = true
			continue
		}
		ctx, cancel := context.WithTimeout(rootCtx, *timeout)
		start := time.Now()
		ev, err := runners[name](ctx, bin, tmpDir)
		dur := time.Since(start)
		cancel()
		results = append(results, flowResult{
			Name:     name,
			Duration: dur,
			Evidence: ev,
			Err:      err,
		})
		if err != nil {
			failed = true
		}
	}

	renderReport(*formatFlag, results)
	if failed {
		os.Exit(1)
	}
}
