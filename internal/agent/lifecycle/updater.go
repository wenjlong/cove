package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cove/internal/agent/proc"
	"cove/internal/process"
)

const (
	defaultNPMRegistryBase = "https://registry.npmjs.org"
	defaultGitHubAPIBase   = "https://api.github.com"
	claudeGCSLatestURL     = "https://storage.googleapis.com/claude-code-dist-86c565f3-f756-42ad-8dfa-d59b1c096819/claude-code-releases/latest"
	cursorInstallerURL     = "https://cursor.com/install"
	grokLatestURL          = "https://x.ai/cli/unified/latest"
)

// Target describes a local CLI installation candidate without importing internal/agent.
type Target struct {
	Provider  string
	Path      string
	Installed bool
	InWSL     bool
}

// AgentUpdateInfo summarizes local version probing and upstream release check
// results for one CLI agent provider.
type AgentUpdateInfo struct {
	Provider        string
	Installed       bool
	BinaryPath      string
	InstallMethod   InstallMethod
	CurrentVersion  string
	LatestVersion   string
	UpdateAvailable bool
	ReleaseURL      string
	UpdatePlan      UpdatePlan
	PlanError       string
	CheckError      string
}

// CLIUpdater probes local CLI versions, queries upstream package/release
// endpoints for newer versions, and runs in-place CLI updates with streamed
// logs and process-group cancellation.
type CLIUpdater struct {
	HTTPClient     *http.Client
	NPMRegistry    string
	GitHubAPIBase  string
	ClaudeLatest   string
	LookPath       func(string) (string, error)
	ProbeVersionFn func(ctx context.Context, provider, binPath string) (string, error)
	RunUpdateFn    func(ctx context.Context, plan UpdatePlan, onLog func(string)) error
	Deps           Deps
}

// NewCLIUpdater constructs a production CLIUpdater with sensible timeouts.
func NewCLIUpdater(deps Deps) *CLIUpdater {
	return &CLIUpdater{
		HTTPClient: &http.Client{
			Timeout: 12 * time.Second,
		},
		NPMRegistry:   defaultNPMRegistryBase,
		GitHubAPIBase: defaultGitHubAPIBase,
		ClaudeLatest:  claudeGCSLatestURL,
		LookPath:      deps.resolveCLI,
		Deps:          deps,
	}
}

func (u *CLIUpdater) deps() Deps {
	if u == nil {
		return Deps{}
	}
	return u.Deps
}

func (u *CLIUpdater) httpClient() *http.Client {
	if u != nil && u.HTTPClient != nil {
		return u.HTTPClient
	}
	return &http.Client{Timeout: 12 * time.Second}
}

func (u *CLIUpdater) npmBase() string {
	if u != nil && strings.TrimSpace(u.NPMRegistry) != "" {
		return strings.TrimRight(strings.TrimSpace(u.NPMRegistry), "/")
	}
	return defaultNPMRegistryBase
}

func (u *CLIUpdater) githubBase() string {
	if u != nil && strings.TrimSpace(u.GitHubAPIBase) != "" {
		return strings.TrimRight(strings.TrimSpace(u.GitHubAPIBase), "/")
	}
	return defaultGitHubAPIBase
}

func (u *CLIUpdater) claudeGCSURL() string {
	if u != nil && strings.TrimSpace(u.ClaudeLatest) != "" {
		return strings.TrimSpace(u.ClaudeLatest)
	}
	return claudeGCSLatestURL
}

func (u *CLIUpdater) lookPath() func(string) (string, error) {
	if u != nil && u.LookPath != nil {
		return u.LookPath
	}
	return u.deps().resolveCLI
}

// ProbeInstalledVersion executes `<binPath> --version` and extracts the SemVer.
func (u *CLIUpdater) ProbeInstalledVersion(ctx context.Context, provider, binPath string) (string, error) {
	if u != nil && u.ProbeVersionFn != nil {
		return u.ProbeVersionFn(ctx, provider, binPath)
	}
	if strings.TrimSpace(binPath) == "" {
		return "", errors.New("empty CLI path")
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	deps := u.deps()
	execBin := binPath
	execArgs := []string{"--version"}
	var err error
	switch provider {
	case providerZCode:
		execBin, execArgs, err = deps.resolveZCodeExec(binPath, execArgs)
	case providerPi:
		execBin, execArgs, err = deps.piCommand(binPath, execArgs)
	case providerOhMyPi, providerCodeBuddy, providerCopilot, providerQwen, providerCline:
		execBin, execArgs, err = deps.acpCLICommand(provider, binPath, execArgs)
	}
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(probeCtx, execBin, execArgs...)
	cmd.Stdin = bytes.NewReader(nil)
	process.HideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	ver := ExtractVersion(string(out))
	if ver != "" {
		return ver, nil
	}
	if err != nil {
		return "", fmt.Errorf("%s --version: %w", filepath.Base(binPath), err)
	}
	return "", fmt.Errorf("could not parse version from %q", strings.TrimSpace(string(out)))
}

// CheckLatestVersion queries the authoritative package registry or GitHub
// Releases API for the latest stable version of provider.
func (u *CLIUpdater) CheckLatestVersion(ctx context.Context, provider, currentVersion string) (string, string, error) {
	switch provider {
	case providerClaude:
		if ver, err := u.fetchNPMLatest(ctx, "@anthropic-ai%2Fclaude-code"); err == nil && ver != "" {
			return ver, "https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md", nil
		}
		ver, err := u.fetchPlainVersion(ctx, u.claudeGCSURL())
		if err != nil {
			return "", "", err
		}
		return ver, "https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md", nil

	case providerCodex:
		if ver, err := u.fetchNPMLatest(ctx, "@openai%2Fcodex"); err == nil && ver != "" {
			return ver, "https://github.com/openai/codex/releases", nil
		}
		ver, url, err := u.fetchGitHubLatest(ctx, "openai/codex")
		if err != nil {
			return "", "", err
		}
		return ver, url, nil

	case providerAntigravity:
		return u.fetchGitHubLatest(ctx, "google-antigravity/antigravity-cli")

	case providerOpenCode:
		if ver, url, err := u.fetchGitHubLatest(ctx, "anomalyco/opencode"); err == nil && ver != "" {
			return ver, url, nil
		}
		pkg := "opencode-ai"
		if parseAgentSemver(currentVersion).major >= 2 {
			pkg = "@opencode%2Fcli"
		}
		ver, err := u.fetchNPMLatest(ctx, pkg)
		if err != nil {
			return "", "", err
		}
		return ver, "https://github.com/anomalyco/opencode/releases", nil

	case providerHermes:
		return u.fetchGitHubLatest(ctx, "NousResearch/hermes-agent")
	case providerMiMoCode:
		return u.fetchGitHubLatest(ctx, "XiaomiMiMo/MiMo-Code")
	case providerCursor:
		// The legacy installer pins its build in the download URL. Read it as
		// text only. Updates run through the installed CLI on its own channel.
		ver, err := u.fetchPlainVersion(ctx, cursorInstallerURL)
		return ver, "https://docs.grok.com/build/whats-new", err
	case providerGrok:
		ver, err := u.fetchPlainVersion(ctx, grokLatestURL)
		if err != nil {
			return "", "", err
		}
		return ver, "https://grok.com/product/build/changelog", nil

	case providerZCode:
		if ver, url, err := u.fetchGitHubLatest(ctx, "zai-org/ZCode"); err == nil && ver != "" {
			return ver, url, nil
		}
		ver, err := u.fetchNPMLatest(ctx, "zcode-app-cli")
		if err != nil {
			return "", "", err
		}
		return ver, "https://github.com/zai-org/ZCode/releases", nil

	case providerPi:
		ver, err := u.fetchNPMLatest(ctx, "@earendil-works%2Fpi-coding-agent")
		return ver, "https://github.com/earendil-works/pi/releases", err

	case providerOhMyPi:
		pkg := u.deps().acpPkg(provider)
		if pkg == "" {
			return "", "", fmt.Errorf("package name not configured for provider %s", provider)
		}
		ver, err := u.fetchNPMLatest(ctx, strings.ReplaceAll(pkg, "/", "%2F"))
		return ver, "https://github.com/can1357/oh-my-pi/releases", err

	case providerCodeBuddy, providerCopilot, providerQwen, providerCline:
		pkg := u.deps().acpPkg(provider)
		if pkg == "" {
			return "", "", fmt.Errorf("package name not configured for provider %s", provider)
		}
		ver, err := u.fetchNPMLatest(ctx, strings.ReplaceAll(pkg, "/", "%2F"))
		return ver, "https://www.npmjs.com/package/" + pkg, err
	case providerKiro:
		ver, err := u.fetchJSONVersion(ctx, "https://desktop-release.q.us-east-1.amazonaws.com/latest/manifest.json", "Kiro")
		return ver, "https://kiro.dev/docs/cli/", err

	case providerKimi:
		ver, err := u.fetchNPMLatest(ctx, "@moonshot-ai%2Fkimi-code")
		if err != nil {
			return "", "", err
		}
		return ver, "https://www.npmjs.com/package/@moonshot-ai/kimi-code", nil

	case providerDSH:
		if ver, err := u.fetchNPMLatest(ctx, "@deepseek-ai%2Fdsh"); err == nil && ver != "" {
			return ver, "https://github.com/deepseek-ai/deepseek-harness/releases", nil
		}
		return u.fetchGitHubLatest(ctx, "deepseek-ai/deepseek-harness")

	case providerDroid:
		ver, err := u.fetchNPMLatest(ctx, "droid")
		if err != nil {
			return "", "", err
		}
		return ver, "https://docs.factory.ai/changelog/cli-updates", nil

	default:
		return "", "", fmt.Errorf("unsupported provider %s", provider)
	}
}

func (u *CLIUpdater) fetchNPMLatest(ctx context.Context, escapedPkg string) (string, error) {
	return u.fetchJSONVersion(ctx, fmt.Sprintf("%s/%s/latest", u.npmBase(), escapedPkg), "npm registry")
}

func (u *CLIUpdater) fetchJSONVersion(ctx context.Context, url, source string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Cove-AgentUpdater")

	resp, err := u.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s returned HTTP %d", source, resp.StatusCode)
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&payload); err != nil {
		return "", err
	}
	ver := ExtractVersion(payload.Version)
	if ver == "" {
		return "", fmt.Errorf("invalid %s version %q", source, payload.Version)
	}
	return ver, nil
}

func (u *CLIUpdater) fetchGitHubLatest(ctx context.Context, repo string) (string, string, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", u.githubBase(), repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Cove-AgentUpdater")

	resp, err := u.httpClient().Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("GitHub releases returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", "", err
	}
	ver := ExtractVersion(payload.TagName)
	if ver == "" {
		return "", "", fmt.Errorf("invalid release tag %q", payload.TagName)
	}
	relURL := strings.TrimSpace(payload.HTMLURL)
	if relURL == "" {
		relURL = "https://github.com/" + repo + "/releases"
	}
	return ver, relURL, nil
}

func (u *CLIUpdater) fetchPlainVersion(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Cove-AgentUpdater")
	resp, err := u.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("version check returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	if url == cursorInstallerURL {
		_, suffix, ok := strings.Cut(string(raw), "https://downloads.cursor.com/lab/")
		if !ok {
			return "", errors.New("missing Cursor CLI release URL")
		}
		version, _, _ := strings.Cut(suffix, "/")
		raw = []byte(version)
	}
	ver := ExtractVersion(string(raw))
	if ver == "" {
		return "", fmt.Errorf("unrecognized version %q", strings.TrimSpace(string(raw)))
	}
	return ver, nil
}

// CheckProvider probes the local binary version, detects its install method,
// resolves its update plan, and queries upstream for a newer release.
func (u *CLIUpdater) CheckProvider(ctx context.Context, target Target) AgentUpdateInfo {
	info := AgentUpdateInfo{
		Provider:   target.Provider,
		Installed:  target.Installed,
		BinaryPath: target.Path,
	}
	if !target.Installed || target.InWSL || strings.TrimSpace(target.Path) == "" {
		return info
	}

	info.InstallMethod = DetectInstallMethod(target.Path)
	if plan, err := ResolveUpdatePlan(target.Provider, target.Path, info.InstallMethod, u.lookPath(), u.deps()); err == nil {
		info.UpdatePlan = plan
	} else {
		info.PlanError = err.Error()
	}

	curVer, curErr := u.ProbeInstalledVersion(ctx, target.Provider, target.Path)
	if curErr == nil {
		info.CurrentVersion = curVer
	}

	latestVer, relURL, latestErr := u.CheckLatestVersion(ctx, target.Provider, curVer)
	if latestErr != nil {
		info.CheckError = latestErr.Error()
		return info
	}
	info.LatestVersion = latestVer
	info.ReleaseURL = relURL
	if curErr != nil && curVer == "" {
		info.CheckError = curErr.Error()
		return info
	}
	info.UpdateAvailable = IsNewerVersion(curVer, latestVer)
	return info
}

// RunUpdate executes plan in an isolated process group and streams cleaned
// stdout/stderr lines to onLog. Canceling ctx terminates the entire subtree.
func (u *CLIUpdater) RunUpdate(ctx context.Context, plan UpdatePlan, onLog func(line string)) error {
	if u != nil && u.RunUpdateFn != nil {
		return u.RunUpdateFn(ctx, plan, onLog)
	}
	if strings.TrimSpace(plan.Command) == "" {
		return errors.New("update command is empty")
	}

	cmd := proc.New(exec.Command(plan.Command, plan.Args...))
	cmd.Stdin = bytes.NewReader(nil)
	cmd.Env = append(os.Environ(), "CI=1", "NO_COLOR=1")
	if len(plan.Env) > 0 {
		cmd.Env = append(cmd.Env, plan.Env...)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	var (
		killMu    sync.Mutex
		reaping   bool
		pipesDone = make(chan struct{})
		killOnce  sync.Once
	)
	killSafe := func() {
		killMu.Lock()
		defer killMu.Unlock()
		if !reaping {
			_ = cmd.Kill()
		}
	}
	killAll := func() {
		killOnce.Do(func() {
			killSafe()
			// Retry process-group SIGKILL until stdout/stderr pipes close so a
			// child that was mid-fork during the initial killpg (notably on
			// macOS/XNU) cannot survive holding the pipes open. Guarded by
			// killMu so no signal is sent once cmd.Wait() begins reaping the PID.
			go func() {
				ticker := time.NewTicker(50 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-pipesDone:
						return
					case <-ticker.C:
						killSafe()
					}
				}
			}()
		})
	}
	stopWatch := context.AfterFunc(ctx, killAll)
	defer stopWatch()

	var (
		wg          sync.WaitGroup
		logMu       sync.Mutex
		tailLines   []string
		emitCleaned = func(raw string) {
			// Handle \r progress rewrites by keeping the final non-empty segment.
			if idx := strings.LastIndexByte(raw, '\r'); idx >= 0 {
				raw = raw[idx+1:]
			}
			line := strings.TrimSpace(stripANSI(raw))
			if line == "" {
				return
			}
			logMu.Lock()
			if len(tailLines) >= 20 {
				tailLines = append(tailLines[1:], line)
			} else {
				tailLines = append(tailLines, line)
			}
			logMu.Unlock()
			if onLog != nil {
				onLog(line)
			}
		}
	)

	deps := u.deps()
	wg.Add(2)
	go func() {
		defer wg.Done()
		deps.scanLines(stdout, emitCleaned, func(error) {})
	}()
	go func() {
		defer wg.Done()
		deps.scanLines(stderr, emitCleaned, func(error) {})
	}()

	wg.Wait()
	close(pipesDone)
	killMu.Lock()
	reaping = true
	killMu.Unlock()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		logMu.Lock()
		summary := deps.summarizeStderr(tailLines)
		logMu.Unlock()
		if summary != "" {
			return fmt.Errorf("%s (%w)", summary, waitErr)
		}
		return waitErr
	}
	return nil
}
