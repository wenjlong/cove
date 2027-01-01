package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"cove/internal/agent/media"
	"cove/internal/agent/proc"
)

var (
	acpImageMIME         = media.ImageMIME
	readPromptImage      = media.ReadPromptImage
	saveBase64Image      = media.SaveBase64Image
	extractContentImages = media.ExtractContentImages
	markdownImageBlock   = media.MarkdownImageBlock
)

type agentProcess struct {
	*proc.Process
}

func newAgentProcess(cmd *exec.Cmd) *agentProcess {
	return &agentProcess{Process: proc.New(cmd)}
}

func (p *agentProcess) terminate() bool { return p.Terminate() }
func (p *agentProcess) kill() error     { return p.Kill() }

type sleepGuard = proc.SleepGuard

func inhibitSleep(ctx context.Context) error { return proc.InhibitSleep(ctx) }

// SetPreventSleep applies to both current and future turns.
func (r *ExecRunner) SetPreventSleep(enabled bool) {
	r.sleep.SetEnabled(enabled)
}

type wslCLI struct {
	proc.WSLCLI
}

type wslRun struct {
	cli     *wslCLI
	hostDir string
	images  []string
	files   []string
}

func wslCLIBins() []string {
	bins := make([]string, len(cliProviders))
	for i, p := range cliProviders {
		bins[i] = BinaryName(p)
	}
	return bins
}

func wslStatuses(found map[string]proc.WSLBinary) map[Provider]CLIStatus {
	if found == nil {
		return nil
	}
	statuses := make(map[Provider]CLIStatus, len(found))
	var shared *wslCLI
	for _, p := range cliProviders {
		bin := BinaryName(p)
		entry, ok := found[bin]
		if !ok || entry.CLI == nil {
			continue
		}
		if shared == nil {
			shared = &wslCLI{WSLCLI: *entry.CLI}
		}
		statuses[p] = CLIStatus{
			Provider:  p,
			Binary:    bin,
			Installed: true,
			Path:      entry.Path,
			wsl:       shared,
		}
	}
	return statuses
}

func detectWSLCLIs(ctx context.Context) map[Provider]CLIStatus {
	return wslStatuses(proc.DetectWSLCLIs(ctx, wslCLIBins()))
}

func parseWSLCLIs(launcher, output string) map[Provider]CLIStatus {
	return wslStatuses(proc.ParseWSLCLIs(launcher, output, wslCLIBins()))
}

func wslEnv(current string, overrides []string) string {
	return proc.WSLEnv(current, overrides)
}

func (w *wslCLI) command(dir, binary string, args ...string) []string {
	return w.Command(dir, binary, args...)
}

func (w *wslCLI) workDir(hostPath string) (string, error) {
	return w.WorkDir(hostPath)
}

func (w *wslCLI) linuxRequest(ctx context.Context, req RunRequest) (RunRequest, error) {
	converted, run, err := w.LinuxRequest(ctx, proc.WSLRequest{
		WorktreePath:  req.WorktreePath,
		AddDirs:       req.AddDirs,
		Images:        req.Images,
		Files:         req.Files,
		Prompt:        req.Prompt,
		ReplaceImages: req.Provider == ProviderCodex,
	})
	if err != nil {
		return RunRequest{}, err
	}
	req.wsl = &wslRun{cli: w, hostDir: run.HostDir, images: run.Images, files: run.Files}
	req.WorktreePath = converted.WorktreePath
	req.AddDirs = converted.AddDirs
	req.Images = converted.Images
	req.Prompt = converted.Prompt
	return req, nil
}

// resolveCLICommand handles installs that need a runtime or a platform-specific launcher.
func resolveCLICommand(req RunRequest, bin string, args []string, inWSL bool) (string, []string, error) {
	if inWSL {
		if req.Provider == ProviderZCode && zcodeScript(bin) {
			return "node", append([]string{bin}, args...), nil
		}
		return bin, args, nil
	}
	switch req.Provider {
	case ProviderZCode:
		return resolveZCodeExecWithLookup(bin, args, req.resolveCLI)
	case ProviderPi:
		return piCommand(bin, args)
	case ProviderOhMyPi, ProviderCodeBuddy, ProviderCopilot, ProviderQwen, ProviderCline:
		return acpCLICommand(req.Provider, bin, args)
	default:
		return bin, args, nil
	}
}

func zcodeScript(bin string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(bin))) {
	case ".cjs", ".js", ".mjs":
		return true
	}
	return false
}

func newCLIProcess(req RunRequest, bin string, args, extraEnv []string) (*agentProcess, error) {
	bin, args, err := resolveCLICommand(req, bin, args, req.wsl != nil)
	if err != nil {
		return nil, err
	}
	hostDir := req.WorktreePath
	if req.wsl != nil {
		hostDir = req.wsl.hostDir
		argv := req.wsl.cli.command(req.WorktreePath, bin, args...)
		bin, args = argv[0], argv[1:]
	}
	// Fail before launch rather than running a turn in an unintended repository.
	if hostDir != "" {
		if st, err := os.Stat(hostDir); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("worktree directory does not exist: %s", hostDir)
		}
	}
	cmd := newAgentProcess(exec.Command(bin, args...))
	cmd.Dir = hostDir
	var env []string
	if req.HookURL != "" {
		env = append(env, "COVE_HOOK_URL="+req.HookURL)
	}
	if req.ThreadID != "" {
		env = append(env, "COVE_THREAD_ID="+req.ThreadID)
	}
	env = append(env, extraEnv...)
	if req.wsl != nil {
		env = append(env, wslEnv(req.getenv("WSLENV"), env))
	}
	cmd.Env = append(req.environ(), env...)
	return cmd, nil
}
