package agent

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"cove/internal/agent/env"
	"cove/internal/agent/mcp"
	"cove/internal/agent/media"
)

var (
	acpImageMIME         = media.ImageMIME
	readPromptImage      = media.ReadPromptImage
	saveBase64Image      = media.SaveBase64Image
	extractContentImages = media.ExtractContentImages
	markdownImageBlock   = media.MarkdownImageBlock

	extractMCPHeaders        = mcp.ExtractHeaders
	writeClaudeMCPConfigFile = mcp.WriteClaudeConfigFile
	codexMCPArgsAndEnv       = mcp.CodexArgsAndEnv
)

// HydrateShellPATH enriches the current process PATH with the user's shell /
// registry PATH plus common CLI installation directories.
func HydrateShellPATH() { env.HydrateShellPATH() }

func windowsCodexPath() string { return env.WindowsCodexPath() }

func commonWindowsCLIDirs(home string, getenv func(string) string) []string {
	return env.CommonWindowsCLIDirs(home, getenv)
}

func (req RunRequest) environ() []string {
	if req.Environment == nil {
		return os.Environ()
	}
	return append([]string{}, req.Environment...)
}

func (req RunRequest) getenv(name string) string {
	if req.Environment == nil {
		return os.Getenv(name)
	}
	for i := len(req.Environment) - 1; i >= 0; i-- {
		key, value, ok := strings.Cut(req.Environment[i], "=")
		if !ok {
			continue
		}
		if key == name || (runtime.GOOS == "windows" && strings.EqualFold(key, name)) {
			return value
		}
	}
	return ""
}

func (req RunRequest) resolveCLI(name string) (string, error) {
	if req.Environment == nil {
		return ResolveCLI(name)
	}
	path := req.getenv("PATH")
	var winExts []string
	if runtime.GOOS == "windows" {
		for _, ext := range strings.Split(env.MergeWindowsPATHEXT(req.getenv("PATHEXT")), ";") {
			if ext != "" {
				winExts = append(winExts, strings.ToLower(ext))
			}
		}
	}
	lookPath := func(name string) (string, error) {
		for _, dir := range filepath.SplitList(path) {
			if !filepath.IsAbs(dir) {
				continue
			}
			if runtime.GOOS == "windows" {
				if filepath.Ext(name) != "" {
					executable := filepath.Join(dir, name)
					if info, err := os.Stat(executable); err == nil && info.Mode().IsRegular() {
						return executable, nil
					}
					continue
				}
				for _, ext := range winExts {
					executable := filepath.Join(dir, name+ext)
					if info, err := os.Stat(executable); err == nil && info.Mode().IsRegular() {
						return executable, nil
					}
				}
				continue
			}
			executable := filepath.Join(dir, name)
			if info, err := os.Stat(executable); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
				return executable, nil
			}
		}
		return "", exec.ErrNotFound
	}
	return resolveCLI(name, lookPath, path)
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

// Materialize the optional transcript on the execution host, outside the repo.
// The desktop and background runner share this path through startCLI.
func (req *RunRequest) attachHandoffSnapshot() (func(), error) {
	f, err := os.CreateTemp("", "cove-handoff-*.txt")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.Remove(f.Name()) }
	_, err = f.WriteString(req.HandoffSnapshot)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		cleanup()
		return nil, err
	}
	req.HandoffSnapshot = ""
	req.Files = append(slices.Clone(req.Files), f.Name())
	req.Prompt = "Additional history for reference only (temporary, do not modify): [Attached file: " + f.Name() + "]\n\n" + req.Prompt
	return cleanup, nil
}

// Only completed commands carry the optional expanded output. Bound memory
// per command and keep the tail moving even after the full buffer fills.
const maxCommandOutput = 256 << 10

type commandBuffer struct {
	full    strings.Builder
	preview string
	clipped bool
}

func (b *commandBuffer) append(delta string) {
	b.preview = clipBlock(b.preview+delta, 6000)
	if b.clipped {
		return
	}
	if b.full.Len()+len(delta) > maxCommandOutput {
		b.full.Reset()
		b.clipped = true
		return
	}
	b.full.WriteString(delta)
}

func (b *commandBuffer) output() string {
	if b.clipped {
		return b.preview
	}
	return b.full.String()
}

func commandOutput(output string) (string, string) {
	normalized := normalizeBlock(output)
	preview := clipBlock(normalized, 6000)
	if len(output) <= maxCommandOutput && preview != normalized {
		return preview, output
	}
	return preview, ""
}
