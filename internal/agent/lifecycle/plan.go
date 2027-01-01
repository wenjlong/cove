package lifecycle

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	providerClaude      = "claude"
	providerCodex       = "codex"
	providerAntigravity = "antigravity"
	providerOpenCode    = "opencode"
	providerHermes      = "hermes"
	providerZCode       = "zcode"
	providerPi          = "pi"
	providerGrok        = "grok"
	providerMiMoCode    = "mimocode"
	providerKimi        = "kimi"
	providerDSH         = "dsh"
	providerDroid       = "droid"
	providerOhMyPi      = "ohmypi"
	providerCodeBuddy   = "codebuddy"
	providerCursor      = "cursor"
	providerCopilot     = "copilot"
	providerQwen        = "qwen"
	providerKiro        = "kiro"
	providerCline       = "cline"
)

// InstallMethod identifies how a local CLI coding agent was installed so Cove
// can invoke the matching upgrade mechanism.
type InstallMethod string

const (
	InstallMethodNative       InstallMethod = "native"
	InstallMethodNpm          InstallMethod = "npm"
	InstallMethodPnpm         InstallMethod = "pnpm"
	InstallMethodBun          InstallMethod = "bun"
	InstallMethodYarn         InstallMethod = "yarn"
	InstallMethodHomebrew     InstallMethod = "homebrew"
	InstallMethodHomebrewCask InstallMethod = "homebrew-cask"
	InstallMethodUnknown      InstallMethod = "unknown"
)

// UpdatePlan describes the exact local command Cove will run to install or upgrade a CLI.
type UpdatePlan struct {
	Provider       string
	Method         InstallMethod
	Command        string
	Args           []string
	Env            []string
	DisplayCommand string
}

// Deps supplies host CLI resolution and stream helpers owned by internal/agent
// so this package never imports internal/agent.
type Deps struct {
	BinaryName       func(provider string) string
	ResolveCLI       func(name string) (string, error)
	ResolveZCodeExec func(binPath string, args []string) (string, []string, error)
	PiCommand        func(binPath string, args []string) (string, []string, error)
	ACPCLICommand    func(provider, binPath string, args []string) (string, []string, error)
	ACPPkgNames      map[string]string
	ScanLines        func(r io.Reader, handle func(string), report func(error))
	SummarizeStderr  func(lines []string) string
}

func (d Deps) binaryName(provider string) string {
	if d.BinaryName != nil {
		if bin := d.BinaryName(provider); bin != "" {
			return bin
		}
	}
	return provider
}

func (d Deps) resolveCLI(name string) (string, error) {
	if d.ResolveCLI != nil {
		return d.ResolveCLI(name)
	}
	return exec.LookPath(name)
}

func (d Deps) acpPkg(provider string) string {
	if d.ACPPkgNames == nil {
		return ""
	}
	return d.ACPPkgNames[provider]
}

func (d Deps) resolveZCodeExec(binPath string, args []string) (string, []string, error) {
	if d.ResolveZCodeExec != nil {
		return d.ResolveZCodeExec(binPath, args)
	}
	return binPath, args, nil
}

func (d Deps) piCommand(binPath string, args []string) (string, []string, error) {
	if d.PiCommand != nil {
		return d.PiCommand(binPath, args)
	}
	return binPath, args, nil
}

func (d Deps) acpCLICommand(provider, binPath string, args []string) (string, []string, error) {
	if d.ACPCLICommand != nil {
		return d.ACPCLICommand(provider, binPath, args)
	}
	return binPath, args, nil
}

func (d Deps) scanLines(r io.Reader, handle func(string), report func(error)) {
	if d.ScanLines != nil {
		d.ScanLines(r, handle, report)
		return
	}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		handle(sc.Text())
	}
	if err := sc.Err(); err != nil && report != nil {
		report(err)
	}
}

func (d Deps) summarizeStderr(lines []string) string {
	if d.SummarizeStderr != nil {
		return d.SummarizeStderr(lines)
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return s
		}
	}
	return ""
}

// DetectInstallMethod inspects binPath (and its symlink target when available)
// to infer which package manager or native installer owns the binary.
func DetectInstallMethod(binPath string) InstallMethod {
	paths := []string{binPath}
	if resolved, err := filepath.EvalSymlinks(binPath); err == nil && resolved != "" && resolved != binPath {
		paths = append(paths, resolved)
	}
	return ClassifyInstallPath(paths...)
}

// ClassifyInstallPath classifies one or more candidate binary paths (typically
// a path and its resolved symlink target) into an InstallMethod.
func ClassifyInstallPath(paths ...string) InstallMethod {
	// Normalize slashes and lowercase so macOS, Linux, and Windows paths share
	// one deterministic classification table.
	var norm []string
	for _, p := range paths {
		s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
		if s != "" {
			norm = append(norm, s)
		}
	}
	hasAny := func(substrs ...string) bool {
		for _, p := range norm {
			for _, sub := range substrs {
				if strings.Contains(p, sub) {
					return true
				}
			}
		}
		return false
	}

	// Check specific package managers before generic node/npm directories
	// because yarn/pnpm/bun paths may also include "node_modules".
	switch {
	case hasAny("/caskroom/"):
		return InstallMethodHomebrewCask
	case hasAny("/cellar/", "/homebrew/", "/linuxbrew/"):
		return InstallMethodHomebrew
	case hasAny("/.bun/", "/bun/bin/"):
		return InstallMethodBun
	case hasAny("/pnpm/", "/.pnpm/", "/library/pnpm"):
		return InstallMethodPnpm
	case hasAny("/yarn/", "/.yarn/"):
		return InstallMethodYarn
	case hasAny("/node_modules/", "/.nvm/", "/.npm-global/", "/.npm-packages/", "/.npm/", "/.volta/", "/.fnm/", "/appdata/roaming/npm/", "/appdata/local/npm/", "/program files/nodejs/"):
		return InstallMethodNpm
	case hasAny("/.local/bin/", "/.local/share/claude/", "/.claude/", "/.opencode/", "/.mimocode/", "/.hermes/", "/.zcode/", "/.kimi-code/", "/.dsh/", "/zcode.app/", "/opt/zcode/", "/programs/zcode/", "/.antigravity/", "/antigravity.app/", "/opt/antigravity/", "/.codex/packages/standalone/", "/programs/claude/", "/programs/antigravity/", "/anthropicclaude/"):
		return InstallMethodNative
	default:
		return InstallMethodUnknown
	}
}

// ResolveUpdatePlan picks the safest update command for provider given its
// local binary path and detected InstallMethod.
func ResolveUpdatePlan(provider, binPath string, method InstallMethod, lookPath func(string) (string, error), deps Deps) (UpdatePlan, error) {
	if lookPath == nil {
		lookPath = deps.resolveCLI
	}
	makePkgPlan := func(pm string, args ...string) (UpdatePlan, bool) {
		p, err := lookPath(pm)
		if err != nil || p == "" {
			return UpdatePlan{}, false
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         method,
			Command:        p,
			Args:           args,
			DisplayCommand: pm + " " + strings.Join(args, " "),
		}, true
	}

	switch provider {
	case providerClaude:
		switch method {
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", "@anthropic-ai/claude-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", "@anthropic-ai/claude-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", "@anthropic-ai/claude-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", "@anthropic-ai/claude-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodHomebrewCask:
			if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "claude-code"); ok {
				return plan, nil
			}
		case InstallMethodHomebrew:
			if plan, ok := makePkgPlan("brew", "upgrade", "claude-code"); ok {
				return plan, nil
			}
		}
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("claude binary not found")
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"update"},
			DisplayCommand: "claude update",
		}, nil

	case providerCodex:
		switch method {
		case InstallMethodNative:
			if strings.TrimSpace(binPath) != "" {
				return UpdatePlan{
					Provider:       provider,
					Method:         InstallMethodNative,
					Command:        binPath,
					Args:           []string{"update"},
					DisplayCommand: "codex update",
				}, nil
			}
		case InstallMethodHomebrewCask:
			if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "codex"); ok {
				return plan, nil
			}
		case InstallMethodHomebrew:
			if plan, ok := makePkgPlan("brew", "upgrade", "codex"); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", "@openai/codex@latest"); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", "@openai/codex@latest"); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", "@openai/codex@latest"); ok {
				return plan, nil
			}
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", "@openai/codex@latest"); ok {
				return plan, nil
			}
		}
		// Modern Codex CLI ships a built-in `codex update` command; fall back to it
		// before failing when no external package manager is available.
		if strings.TrimSpace(binPath) != "" {
			return UpdatePlan{
				Provider:       provider,
				Method:         InstallMethodNative,
				Command:        binPath,
				Args:           []string{"update"},
				DisplayCommand: "codex update",
			}, nil
		}
		if plan, ok := makePkgPlan("npm", "install", "-g", "@openai/codex@latest"); ok {
			plan.Method = InstallMethodNpm
			return plan, nil
		}
		if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "codex"); ok {
			plan.Method = InstallMethodHomebrewCask
			return plan, nil
		}
		return UpdatePlan{}, errors.New("no supported package manager (npm, pnpm, bun, yarn, or brew) found in PATH to update codex")

	case providerAntigravity:
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("agy binary not found")
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"update"},
			DisplayCommand: "agy update",
		}, nil

	case providerOpenCode, providerMiMoCode:
		bin := deps.binaryName(provider)
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, fmt.Errorf("%s binary not found", bin)
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         method,
			Command:        binPath,
			Args:           []string{"upgrade"},
			DisplayCommand: bin + " upgrade",
		}, nil

	case providerHermes, providerGrok, providerCursor, providerKiro:
		bin := deps.binaryName(provider)
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, fmt.Errorf("%s binary not found", bin)
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"update"},
			DisplayCommand: bin + " update",
		}, nil

	case providerZCode:
		pkg := "zcode-app-cli@latest"
		resolvedBin := binPath
		if r, err := filepath.EvalSymlinks(binPath); err == nil && r != "" {
			resolvedBin = r
		}
		if strings.Contains(strings.ToLower(strings.ReplaceAll(resolvedBin, `\`, "/")), "@zhipu/zcode") {
			pkg = "@zhipu/zcode@latest"
		}
		switch method {
		case InstallMethodHomebrewCask:
			if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "zcode"); ok {
				return plan, nil
			}
		case InstallMethodHomebrew:
			if plan, ok := makePkgPlan("brew", "upgrade", "zcode"); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", pkg); ok {
				return plan, nil
			}
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", pkg); ok {
				return plan, nil
			}
		}
		if plan, ok := makePkgPlan("npm", "install", "-g", pkg); ok {
			plan.Method = InstallMethodNpm
			return plan, nil
		}
		if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "zcode"); ok {
			plan.Method = InstallMethodHomebrewCask
			return plan, nil
		}
		return UpdatePlan{}, errors.New("no supported package manager (npm, pnpm, bun, yarn, or brew) found in PATH to update zcode")

	case providerPi:
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("pi binary not found")
		}
		bin, args, err := deps.piCommand(binPath, []string{"update", "--self"})
		if err != nil {
			return UpdatePlan{}, err
		}
		return UpdatePlan{Provider: provider, Method: method, Command: bin, Args: args, DisplayCommand: "pi update --self"}, nil

	case providerOhMyPi, providerCodeBuddy, providerCopilot, providerQwen, providerCline:
		name := deps.binaryName(provider)
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, fmt.Errorf("%s binary not found", name)
		}
		bin, args, err := deps.acpCLICommand(provider, binPath, []string{"update"})
		if err != nil {
			return UpdatePlan{}, err
		}
		return UpdatePlan{Provider: provider, Method: method, Command: bin, Args: args, DisplayCommand: name + " update"}, nil

	case providerKimi:
		switch method {
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", "@moonshot-ai/kimi-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", "@moonshot-ai/kimi-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", "@moonshot-ai/kimi-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", "@moonshot-ai/kimi-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodHomebrewCask:
			if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "kimi-code"); ok {
				return plan, nil
			}
		case InstallMethodHomebrew:
			if plan, ok := makePkgPlan("brew", "upgrade", "kimi-code"); ok {
				return plan, nil
			}
		}
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("kimi binary not found")
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"upgrade"},
			DisplayCommand: "kimi upgrade",
		}, nil

	case providerDSH:
		pkg := "@deepseek-ai/dsh@latest"
		switch method {
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", pkg); ok {
				return plan, nil
			}
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", pkg); ok {
				return plan, nil
			}
		}
		for _, fallback := range []struct {
			pm     string
			method InstallMethod
			args   []string
		}{
			{"npm", InstallMethodNpm, []string{"install", "-g", pkg}},
			{"pnpm", InstallMethodPnpm, []string{"add", "-g", pkg}},
			{"bun", InstallMethodBun, []string{"add", "-g", pkg}},
			{"yarn", InstallMethodYarn, []string{"global", "add", pkg}},
		} {
			if plan, ok := makePkgPlan(fallback.pm, fallback.args...); ok {
				plan.Method = fallback.method
				return plan, nil
			}
		}
		return UpdatePlan{}, errors.New("no supported package manager (npm, pnpm, bun, or yarn) found in PATH to update dsh")

	case providerDroid:
		pkg := "droid@latest"
		switch method {
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", pkg); ok {
				return plan, nil
			}
		}
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("droid binary not found")
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"update"},
			DisplayCommand: "droid update",
		}, nil

	default:
		return UpdatePlan{}, fmt.Errorf("unsupported agent provider: %s", provider)
	}
}
