package proc

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"cove/internal/process"
)

// WSLCLI describes a WSL distribution and sanitized login-shell PATH.
type WSLCLI struct {
	Launcher string
	Distro   string
	PathEnv  string
	Home     string
	DSHTUI   bool
}

// WSLBinary describes an executable discovered inside a WSL distribution.
type WSLBinary struct {
	Binary string
	Path   string
	CLI    *WSLCLI
}

// WSLRun records the host worktree and translated guest attachment paths for a WSL turn.
type WSLRun struct {
	CLI     *WSLCLI
	HostDir string
	Images  []string
	Files   []string
}

// WSLRequest holds path-bearing fields to translate into a WSL distribution.
type WSLRequest struct {
	WorktreePath  string
	AddDirs       []string
	Images        []string
	Files         []string
	Prompt        string
	ReplaceImages bool
}

const wslProbe = `PATH="$PATH:$HOME/.local/bin:$HOME/.codex/packages/standalone/current/bin:$HOME/.opencode/bin:$HOME/.hermes/bin:$HOME/.dsh/bin:$HOME/.factory/bin:$HOME/.kimi-code/bin:$HOME/.grok/bin:$HOME/.mimocode/bin:$HOME/.zcode/bin:$HOME/.pi/agent/bin:$HOME/.antigravity/antigravity/bin"
printf "cove-wsl\000%s\000%s\000%s\000" "$WSL_DISTRO_NAME" "$PATH" "$HOME"
for bin do
  candidate=$(command -v "$bin")
  if [ "$bin" = cursor-agent ] && [ "$candidate" -ef "$(command -v grok)" ]; then continue; fi
  if [ "$bin" = zcode ] && [ -z "$candidate" ] && command -v node >/dev/null; then
    IFS=:
    set -f
    for dir in $PATH; do
      if [ -f "$dir/zcode.cjs" ]; then candidate="$dir/zcode.cjs"; break; fi
    done
    unset IFS
  fi
  case "$candidate" in
    /*) if [ -f "$candidate" ]; then printf "%s\000%s\000" "$bin" "$candidate"; fi ;;
  esac
done
profile="${DSH_HOME:-$HOME/.dsh}/profiles/tui"
if [ -e "$profile" ] || [ -e "$profile.yaml" ] || [ -e "$profile.yml" ]; then printf "dsh-tui\0001\000"; fi
printf "\000"`

// DetectWSLCLIs probes the default WSL distribution on Windows for the given binary names.
func DetectWSLCLIs(ctx context.Context, bins []string) map[string]WSLBinary {
	if runtime.GOOS != "windows" {
		return nil
	}
	launcher, err := exec.LookPath("wsl.exe")
	if err != nil {
		return nil
	}
	return ProbeWSLCLIs(ctx, launcher, bins)
}

// ProbeWSLCLIs executes launcher to discover installed binaries and shell PATH inside WSL.
func ProbeWSLCLIs(ctx context.Context, launcher string, bins []string) map[string]WSLBinary {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// These arguments are executable names, not user input.
	// The inner sh parses the probe regardless of the configured login shell.
	login := `exec /bin/sh -c '` + wslProbe + `' cove ` + strings.Join(bins, " ")
	args := []string{"--cd", "~", "--exec", "/bin/sh", "-c", `
login=$1; probe=$2; shift 2
"${SHELL:-/bin/sh}" -lic "$login" || exec /bin/sh -c "$probe" cove "$@"`, "cove", login, wslProbe}
	cmd := exec.CommandContext(ctx, launcher, append(args, bins...)...)
	process.HideConsoleWindow(cmd)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return ParseWSLCLIs(launcher, string(out), bins)
}

// ParseWSLCLIs parses NUL-delimited WSL probe output into discovered binaries.
func ParseWSLCLIs(launcher, output string, bins []string) map[string]WSLBinary {
	_, payload, found := strings.Cut(output, "cove-wsl\x00")
	if !found {
		return nil
	}
	header := strings.SplitN(payload, "\x00", 4)
	if len(header) != 4 || header[0] == "" || strings.ContainsAny(header[0], `/\`) || !strings.HasPrefix(header[2], "/") {
		return nil
	}
	// Relative PATH entries from the login shell would resolve against the
	// worktree at launch time and could pick up a different executable.
	var dirs []string
	for _, dir := range strings.Split(header[1], ":") {
		if strings.HasPrefix(dir, "/") {
			dirs = append(dirs, dir)
		}
	}
	paths := make(map[string]string, len(bins))
	rest := header[3]
	for !strings.HasPrefix(rest, "\x00") {
		bin, tail, ok := strings.Cut(rest, "\x00")
		if !ok {
			return nil
		}
		path, tail, ok := strings.Cut(tail, "\x00")
		if !ok {
			return nil
		}
		paths[bin], rest = path, tail
	}
	wsl := &WSLCLI{Launcher: launcher, Distro: header[0], Home: header[2], PathEnv: strings.Join(dirs, ":"), DSHTUI: paths["dsh-tui"] == "1"}
	statuses := make(map[string]WSLBinary, len(paths))
	for _, bin := range bins {
		path := paths[bin]
		if strings.HasPrefix(path, "/") {
			statuses[bin] = WSLBinary{Binary: bin, Path: path, CLI: wsl}
		}
	}
	return statuses
}

// WSLEnv builds a WSLENV entry preserving unrelated mappings and forwarding
// Cove's per-process environment overrides.
func WSLEnv(current string, overrides []string) string {
	// Export Cove's per-process overrides through WSLENV without putting their
	// values in argv. Preserve the user's mappings for unrelated variables.
	names := []string{"COVE_HOOK_URL", "COVE_THREAD_ID"}
	for _, entry := range overrides {
		name, _, _ := strings.Cut(entry, "=")
		if name != "" {
			names = append(names, name)
		}
	}
	var mappings []string
	for _, entry := range strings.Split(current, ":") {
		name, _, _ := strings.Cut(entry, "/")
		if name != "" && !slices.Contains(names, name) {
			mappings = append(mappings, entry)
		}
	}
	return "WSLENV=" + strings.Join(append(mappings, names...), ":")
}

// Command returns the argv vector for launching binary inside this WSL distribution.
func (w *WSLCLI) Command(dir, binary string, args ...string) []string {
	if dir == "" {
		dir = "~"
	}
	return append([]string{w.Launcher, "--distribution", w.Distro, "--cd", dir, "--exec", "/usr/bin/env", "PATH=" + w.PathEnv, binary}, args...)
}

// WorkDir maps a WSL UNC path for this distribution to its Linux path.
func (w *WSLCLI) WorkDir(hostPath string) (string, error) {
	path := strings.ReplaceAll(hostPath, `\`, "/")
	server, rest, _ := strings.Cut(strings.TrimPrefix(path, "//"), "/")
	if strings.HasPrefix(path, "//") && (strings.EqualFold(server, "wsl.localhost") || strings.EqualFold(server, "wsl$")) {
		distro, path, _ := strings.Cut(rest, "/")
		if !strings.EqualFold(distro, w.Distro) {
			return "", fmt.Errorf("WSL path %q is outside the %s distribution", hostPath, w.Distro)
		}
		return "/" + path, nil
	}
	return hostPath, nil
}

// LinuxPaths converts host paths to Linux paths within this WSL distribution.
func (w *WSLCLI) LinuxPaths(ctx context.Context, paths []string) ([]string, error) {
	converted := make([]string, len(paths))
	var windowsPaths []string
	var indices []int
	for i, path := range paths {
		dir, err := w.WorkDir(path)
		if err != nil {
			return nil, err
		}
		if dir == "" || (strings.HasPrefix(dir, "/") && !strings.HasPrefix(dir, "//")) {
			converted[i] = dir
			continue
		}
		windowsPaths = append(windowsPaths, dir)
		indices = append(indices, i)
	}
	if len(windowsPaths) == 0 {
		return converted, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// WSL may mount drives outside /mnt. Ask the selected distribution and
	// keep paths separate from the shell script, even if they contain spaces.
	argv := w.Command("", "/bin/sh", "-c", `for file do path=$(wslpath -a -u "$file") || exit; printf "%s\000" "$path"; done`, "cove")
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:], windowsPaths...)...)
	process.HideConsoleWindow(cmd)
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("convert Windows paths for WSL: %w", err)
	}
	translated := strings.Split(string(output), "\x00")
	if len(translated) != len(indices)+1 || translated[len(translated)-1] != "" {
		return nil, fmt.Errorf("WSL returned incomplete path translations")
	}
	for i, at := range indices {
		if !strings.HasPrefix(translated[i], "/") {
			return nil, fmt.Errorf("WSL could not translate path %q", windowsPaths[i])
		}
		converted[at] = translated[i]
	}
	return converted, nil
}

// LinuxRequest translates path fields and attachment markers in req for WSL execution.
func (w *WSLCLI) LinuxRequest(ctx context.Context, req WSLRequest) (WSLRequest, *WSLRun, error) {
	paths := []string{req.WorktreePath}
	paths = append(paths, req.AddDirs...)
	paths = append(paths, req.Images...)
	paths = append(paths, req.Files...)
	converted, err := w.LinuxPaths(ctx, paths)
	if err != nil {
		return WSLRequest{}, nil, err
	}
	startImages := 1 + len(req.AddDirs)
	startFiles := startImages + len(req.Images)
	run := &WSLRun{
		CLI:     w,
		HostDir: req.WorktreePath,
		Images:  converted[startImages:startFiles],
		Files:   converted[startFiles:],
	}
	req.WorktreePath = firstNonEmpty(converted[0], w.Home)
	req.AddDirs = converted[1:startImages]
	for i, path := range req.Images {
		req.Prompt = strings.ReplaceAll(req.Prompt, "[Attached image: "+path+"]", "[Attached image: "+converted[startImages+i]+"]")
	}
	for i, path := range req.Files {
		req.Prompt = strings.ReplaceAll(req.Prompt, "[Attached file: "+path+"]", "[Attached file: "+converted[startFiles+i]+"]")
	}
	// Some runners (e.g. Codex) open image paths themselves inside WSL. Others
	// encode images from the original Windows path on the host side.
	if req.ReplaceImages {
		req.Images = run.Images
	}
	return req, run, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
