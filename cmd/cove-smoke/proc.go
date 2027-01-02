package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const pollInterval = 25 * time.Millisecond

var (
	loopbackHTTPClient = &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	loopbackSSEClient = &http.Client{
		Transport: &http.Transport{Proxy: nil},
	}
)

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
