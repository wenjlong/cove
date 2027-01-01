package lifecycle

import (
	"fmt"
	"runtime"
	"strings"
)

type installSpec struct {
	posixScript   string
	posixShell    string // "bash" or "sh"
	posixEnv      []string
	posixDisplay  string // optional override when env prefix should appear in copied command
	windowsScript string
	windowsEnv    []string
	npmPkg        string // npm package name without @latest
	preferBun     bool
	brewFormula   string
	brewCask      string
}

var providerInstallSpecs = map[string]installSpec{
	providerClaude: {
		posixScript:   "curl -fsSL https://claude.ai/install.sh | bash",
		posixShell:    "bash",
		windowsScript: "irm https://claude.ai/install.ps1 | iex",
		npmPkg:        "@anthropic-ai/claude-code",
		brewCask:      "claude-code",
	},
	providerCodex: {
		// CODEX_NON_INTERACTIVE prevents the vendor script from blocking on a "Start Codex now?" prompt.
		posixScript:   "curl -fsSL https://chatgpt.com/codex/install.sh | sh",
		posixShell:    "sh",
		posixEnv:      []string{"CODEX_NON_INTERACTIVE=1"},
		posixDisplay:  "curl -fsSL https://chatgpt.com/codex/install.sh | CODEX_NON_INTERACTIVE=1 sh",
		windowsScript: "$env:CODEX_NON_INTERACTIVE='1'; irm https://chatgpt.com/codex/install.ps1 | iex",
		windowsEnv:    []string{"CODEX_NON_INTERACTIVE=1"},
		npmPkg:        "@openai/codex",
		brewCask:      "codex",
	},
	providerAntigravity: {
		posixScript:   "curl -fsSL https://antigravity.google/cli/install.sh | bash",
		posixShell:    "bash",
		windowsScript: "irm https://antigravity.google/cli/install.ps1 | iex",
	},
	providerOpenCode: {
		posixScript: "curl -fsSL https://opencode.ai/install | bash",
		posixShell:  "bash",
		npmPkg:      "opencode-ai",
		brewFormula: "opencode",
	},
	providerHermes: {
		posixScript:   "curl -fsSL https://hermes-agent.nousresearch.com/install.sh | bash",
		posixShell:    "bash",
		windowsScript: "irm https://hermes-agent.nousresearch.com/install.ps1 | iex",
	},
	providerZCode: {
		npmPkg: "zcode-app-cli",
	},
	providerPi: {
		npmPkg: "@earendil-works/pi-coding-agent",
	},
	providerGrok: {
		posixScript:   "curl -fsSL https://x.ai/cli/unified/install.sh | bash",
		posixShell:    "bash",
		windowsScript: "irm https://x.ai/cli/install.ps1 | iex",
	},
	providerMiMoCode: {
		posixScript: "curl -fsSL https://mimo.xiaomi.com/coder/install.sh | bash",
		posixShell:  "bash",
	},
	providerKimi: {
		posixScript:   "curl -fsSL https://code.kimi.ai/kimi-code/install.sh | bash",
		posixShell:    "bash",
		windowsScript: "irm https://code.kimi.ai/kimi-code/install.ps1 | iex",
		npmPkg:        "@moonshot-ai/kimi-code",
	},
	providerDSH: {
		npmPkg: "@deepseek-ai/dsh",
	},
	providerDroid: {
		posixScript:   "curl -fsSL https://app.factory.ai/cli | sh",
		posixShell:    "sh",
		windowsScript: "irm https://app.factory.ai/cli/windows | iex",
		npmPkg:        "droid",
	},
	providerOhMyPi: {
		preferBun: true,
	},
	providerCodeBuddy: {},
	providerCursor: {
		posixScript:   "curl -fsSL https://cursor.com/install | bash",
		posixShell:    "bash",
		windowsScript: "irm 'https://cursor.com/install?win32=true' | iex",
	},
	providerCopilot: {},
	providerQwen:    {},
	providerKiro: {
		posixScript:   "curl -fsSL https://cli.kiro.dev/install | bash",
		posixShell:    "bash",
		windowsScript: "irm 'https://cli.kiro.dev/install.ps1' | iex",
		brewFormula:   "kiro-cli",
	},
	providerCline: {},
}

func lookupInstallSpec(provider string, deps Deps) (installSpec, bool) {
	spec, ok := providerInstallSpecs[provider]
	if !ok {
		return installSpec{}, false
	}
	if spec.npmPkg == "" {
		spec.npmPkg = deps.acpPkg(provider)
	}
	return spec, true
}

// ResolveInstallPlan chooses the best local non-interactive installation command
// for provider on the current OS, preferring official standalone vendor scripts
// (no Node/sudo required) and falling back to available package managers.
func ResolveInstallPlan(provider string, lookPath func(string) (string, error), deps Deps) (UpdatePlan, error) {
	return resolveInstallPlanForOS(provider, runtime.GOOS, lookPath, deps)
}

// InstallCommandPreview returns a copyable CLI install command for provider on
// the current OS, falling back to its canonical command even when prerequisites
// are not currently on PATH.
func InstallCommandPreview(provider string, lookPath func(string) (string, error), deps Deps) string {
	return installCommandPreviewForOS(provider, runtime.GOOS, lookPath, deps)
}

func resolveInstallPlanForOS(provider, goos string, lookPath func(string) (string, error), deps Deps) (UpdatePlan, error) {
	if lookPath == nil {
		lookPath = deps.resolveCLI
	}
	spec, ok := lookupInstallSpec(provider, deps)
	if !ok {
		return UpdatePlan{}, fmt.Errorf("unsupported agent provider: %s", provider)
	}

	makePkgPlan := func(method InstallMethod, pm string, args ...string) (UpdatePlan, bool) {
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

	if goos == "windows" {
		if spec.windowsScript != "" {
			for _, shellName := range []string{"pwsh.exe", "pwsh", "powershell.exe", "powershell"} {
				if shPath, err := lookPath(shellName); err == nil && shPath != "" {
					return UpdatePlan{
						Provider:       provider,
						Method:         InstallMethodNative,
						Command:        shPath,
						Args:           []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", spec.windowsScript},
						Env:            append([]string(nil), spec.windowsEnv...),
						DisplayCommand: spec.windowsScript,
					}, nil
				}
			}
		}
	} else if spec.posixScript != "" {
		shellName := spec.posixShell
		if shellName == "" {
			shellName = "sh"
		}
		if _, curlErr := lookPath("curl"); curlErr == nil {
			if shPath, shErr := lookPath(shellName); shErr == nil && shPath != "" {
				display := spec.posixDisplay
				if display == "" {
					display = spec.posixScript
				}
				return UpdatePlan{
					Provider:       provider,
					Method:         InstallMethodNative,
					Command:        shPath,
					Args:           []string{"-c", spec.posixScript},
					Env:            append([]string(nil), spec.posixEnv...),
					DisplayCommand: display,
				}, nil
			}
		}
	}

	if spec.npmPkg != "" {
		pkg := spec.npmPkg + "@latest"
		type pmCandidate struct {
			pm     string
			method InstallMethod
			args   []string
		}
		candidates := []pmCandidate{
			{"npm", InstallMethodNpm, []string{"install", "-g", pkg}},
			{"pnpm", InstallMethodPnpm, []string{"add", "-g", pkg}},
			{"bun", InstallMethodBun, []string{"add", "-g", pkg}},
			{"yarn", InstallMethodYarn, []string{"global", "add", pkg}},
		}
		if spec.preferBun {
			candidates = []pmCandidate{
				{"bun", InstallMethodBun, []string{"add", "-g", pkg}},
				{"npm", InstallMethodNpm, []string{"install", "-g", pkg}},
				{"pnpm", InstallMethodPnpm, []string{"add", "-g", pkg}},
				{"yarn", InstallMethodYarn, []string{"global", "add", pkg}},
			}
		}
		for _, cand := range candidates {
			if plan, ok := makePkgPlan(cand.method, cand.pm, cand.args...); ok {
				return plan, nil
			}
		}
	}

	if goos != "windows" {
		if spec.brewCask != "" {
			if plan, ok := makePkgPlan(InstallMethodHomebrewCask, "brew", "install", "--cask", spec.brewCask); ok {
				return plan, nil
			}
		}
		if spec.brewFormula != "" {
			if plan, ok := makePkgPlan(InstallMethodHomebrew, "brew", "install", spec.brewFormula); ok {
				return plan, nil
			}
		}
	}

	return UpdatePlan{}, missingInstallPrerequisiteError(provider, spec, goos, deps)
}

func missingInstallPrerequisiteError(provider string, spec installSpec, goos string, deps Deps) error {
	bin := deps.binaryName(provider)
	var needs []string
	if goos == "windows" {
		if spec.windowsScript != "" {
			needs = append(needs, "PowerShell")
		}
	} else if spec.posixScript != "" {
		shellName := spec.posixShell
		if shellName == "" {
			shellName = "sh"
		}
		needs = append(needs, "curl + "+shellName)
	}
	if spec.npmPkg != "" {
		if spec.preferBun {
			needs = append(needs, "bun, npm, pnpm, or yarn")
		} else {
			needs = append(needs, "npm, pnpm, bun, or yarn")
		}
	}
	if goos != "windows" && (spec.brewCask != "" || spec.brewFormula != "") {
		needs = append(needs, "brew")
	}
	if len(needs) == 0 {
		return fmt.Errorf("automatic installation of %s is not supported on %s", bin, goos)
	}
	return fmt.Errorf("no supported installer (%s) found in PATH to install %s", strings.Join(needs, ", "), bin)
}

func installCommandPreviewForOS(provider, goos string, lookPath func(string) (string, error), deps Deps) string {
	if plan, err := resolveInstallPlanForOS(provider, goos, lookPath, deps); err == nil && plan.DisplayCommand != "" {
		return plan.DisplayCommand
	}
	spec, ok := lookupInstallSpec(provider, deps)
	if !ok {
		return ""
	}
	if goos == "windows" {
		if spec.windowsScript != "" {
			return spec.windowsScript
		}
	} else if spec.posixScript != "" {
		if spec.posixDisplay != "" {
			return spec.posixDisplay
		}
		return spec.posixScript
	}
	if spec.npmPkg != "" {
		if spec.preferBun {
			return "bun add -g " + spec.npmPkg + "@latest"
		}
		return "npm install -g " + spec.npmPkg + "@latest"
	}
	if goos != "windows" {
		if spec.brewCask != "" {
			return "brew install --cask " + spec.brewCask
		}
		if spec.brewFormula != "" {
			return "brew install " + spec.brewFormula
		}
	}
	return ""
}
