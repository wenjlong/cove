package agent

import (
	"context"
	"net/http"

	"cove/internal/agent/lifecycle"
)

// InstallMethod identifies how a local CLI coding agent was installed so Cove
// can invoke the matching upgrade mechanism.
type InstallMethod = lifecycle.InstallMethod

const (
	InstallMethodNative       = lifecycle.InstallMethodNative
	InstallMethodNpm          = lifecycle.InstallMethodNpm
	InstallMethodPnpm         = lifecycle.InstallMethodPnpm
	InstallMethodBun          = lifecycle.InstallMethodBun
	InstallMethodYarn         = lifecycle.InstallMethodYarn
	InstallMethodHomebrew     = lifecycle.InstallMethodHomebrew
	InstallMethodHomebrewCask = lifecycle.InstallMethodHomebrewCask
	InstallMethodUnknown      = lifecycle.InstallMethodUnknown
)

// UpdatePlan describes the exact local command Cove will run to install or upgrade a CLI.
type UpdatePlan struct {
	Provider       Provider
	Method         InstallMethod
	Command        string
	Args           []string
	Env            []string
	DisplayCommand string
}

// AgentUpdateInfo summarizes local version probing and upstream release check
// results for one CLI agent provider.
type AgentUpdateInfo struct {
	Provider        Provider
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
	ProbeVersionFn func(ctx context.Context, provider Provider, binPath string) (string, error)
	RunUpdateFn    func(ctx context.Context, plan UpdatePlan, onLog func(string)) error
	DetectCLIsFn   func() map[Provider]CLIStatus
	ProbeAuthFn    func(Provider) AuthStatus
}

func lifecycleDeps() lifecycle.Deps {
	return lifecycle.Deps{
		BinaryName:       func(provider string) string { return BinaryName(Provider(provider)) },
		ResolveCLI:       ResolveCLI,
		ResolveZCodeExec: resolveZCodeExec,
		PiCommand:        piCommand,
		ACPCLICommand: func(provider, binPath string, args []string) (string, []string, error) {
			return acpCLICommand(Provider(provider), binPath, args)
		},
		ACPPkgNames: map[string]string{
			string(ProviderOhMyPi):    ohMyPiPackage,
			string(ProviderCodeBuddy): codeBuddyPackage,
			string(ProviderCopilot):   copilotPackage,
			string(ProviderQwen):      qwenPackage,
			string(ProviderCline):     clinePackage,
		},
		ScanLines:       scanLines,
		SummarizeStderr: summarizeStderr,
	}
}

func toLifecyclePlan(p UpdatePlan) lifecycle.UpdatePlan {
	return lifecycle.UpdatePlan{
		Provider:       string(p.Provider),
		Method:         p.Method,
		Command:        p.Command,
		Args:           p.Args,
		Env:            p.Env,
		DisplayCommand: p.DisplayCommand,
	}
}

func fromLifecyclePlan(p lifecycle.UpdatePlan) UpdatePlan {
	return UpdatePlan{
		Provider:       Provider(p.Provider),
		Method:         p.Method,
		Command:        p.Command,
		Args:           p.Args,
		Env:            p.Env,
		DisplayCommand: p.DisplayCommand,
	}
}

func fromLifecycleInfo(info lifecycle.AgentUpdateInfo) AgentUpdateInfo {
	return AgentUpdateInfo{
		Provider:        Provider(info.Provider),
		Installed:       info.Installed,
		BinaryPath:      info.BinaryPath,
		InstallMethod:   info.InstallMethod,
		CurrentVersion:  info.CurrentVersion,
		LatestVersion:   info.LatestVersion,
		UpdateAvailable: info.UpdateAvailable,
		ReleaseURL:      info.ReleaseURL,
		UpdatePlan:      fromLifecyclePlan(info.UpdatePlan),
		PlanError:       info.PlanError,
		CheckError:      info.CheckError,
	}
}

// NewCLIUpdater constructs a production CLIUpdater with sensible timeouts.
func NewCLIUpdater() *CLIUpdater {
	base := lifecycle.NewCLIUpdater(lifecycleDeps())
	return &CLIUpdater{
		HTTPClient:    base.HTTPClient,
		NPMRegistry:   base.NPMRegistry,
		GitHubAPIBase: base.GitHubAPIBase,
		ClaudeLatest:  base.ClaudeLatest,
		LookPath:      ResolveCLI,
	}
}

func (u *CLIUpdater) delegate() *lifecycle.CLIUpdater {
	d := &lifecycle.CLIUpdater{Deps: lifecycleDeps()}
	if u == nil {
		return d
	}
	d.HTTPClient = u.HTTPClient
	d.NPMRegistry = u.NPMRegistry
	d.GitHubAPIBase = u.GitHubAPIBase
	d.ClaudeLatest = u.ClaudeLatest
	d.LookPath = u.LookPath
	if u.ProbeVersionFn != nil {
		d.ProbeVersionFn = func(ctx context.Context, provider, binPath string) (string, error) {
			return u.ProbeVersionFn(ctx, Provider(provider), binPath)
		}
	}
	if u.RunUpdateFn != nil {
		d.RunUpdateFn = func(ctx context.Context, plan lifecycle.UpdatePlan, onLog func(string)) error {
			return u.RunUpdateFn(ctx, fromLifecyclePlan(plan), onLog)
		}
	}
	return d
}

// ExtractVersion extracts the first SemVer version string (without leading "v"
// or "rust-v") from CLI `--version` output or release tags.
func ExtractVersion(raw string) string { return lifecycle.ExtractVersion(raw) }

// CompareSemver compares two SemVer strings, returning -1, 0, or +1.
func CompareSemver(a, b string) int { return lifecycle.CompareSemver(a, b) }

// IsNewerVersion reports whether latest is a valid SemVer strictly newer than
// a valid current SemVer.
func IsNewerVersion(current, latest string) bool { return lifecycle.IsNewerVersion(current, latest) }

// DetectInstallMethod inspects binPath (and its symlink target when available)
// to infer which package manager or native installer owns the binary.
func DetectInstallMethod(binPath string) InstallMethod { return lifecycle.DetectInstallMethod(binPath) }

// ResolveUpdatePlan picks the safest update command for provider given its
// local binary path and detected InstallMethod.
func ResolveUpdatePlan(provider Provider, binPath string, method InstallMethod, lookPath func(string) (string, error)) (UpdatePlan, error) {
	plan, err := lifecycle.ResolveUpdatePlan(string(provider), binPath, method, lookPath, lifecycleDeps())
	return fromLifecyclePlan(plan), err
}

// ResolveInstallPlan chooses the best local non-interactive installation command
// for provider on the current OS, preferring official standalone vendor scripts
// (no Node/sudo required) and falling back to available package managers.
func ResolveInstallPlan(provider Provider, lookPath func(string) (string, error)) (UpdatePlan, error) {
	plan, err := lifecycle.ResolveInstallPlan(string(provider), lookPath, lifecycleDeps())
	return fromLifecyclePlan(plan), err
}

// InstallCommandPreview returns a copyable CLI install command for provider on
// the current OS, falling back to its canonical command even when prerequisites
// are not currently on PATH.
func InstallCommandPreview(provider Provider, lookPath func(string) (string, error)) string {
	return lifecycle.InstallCommandPreview(string(provider), lookPath, lifecycleDeps())
}

// ProbeInstalledVersion executes `<binPath> --version` and extracts the SemVer.
func (u *CLIUpdater) ProbeInstalledVersion(ctx context.Context, provider Provider, binPath string) (string, error) {
	return u.delegate().ProbeInstalledVersion(ctx, string(provider), binPath)
}

// CheckLatestVersion queries the authoritative package registry or GitHub
// Releases API for the latest stable version of provider.
func (u *CLIUpdater) CheckLatestVersion(ctx context.Context, provider Provider, currentVersion string) (string, string, error) {
	return u.delegate().CheckLatestVersion(ctx, string(provider), currentVersion)
}

// CheckProvider probes the local binary version, detects its install method,
// resolves its update plan, and queries upstream for a newer release.
func (u *CLIUpdater) CheckProvider(ctx context.Context, status CLIStatus) AgentUpdateInfo {
	return fromLifecycleInfo(u.delegate().CheckProvider(ctx, lifecycle.Target{
		Provider:  string(status.Provider),
		Path:      status.Path,
		Installed: status.Installed,
		InWSL:     status.InWSL(),
	}))
}

// RunUpdate executes plan in an isolated process group and streams cleaned
// stdout/stderr lines to onLog. Canceling ctx terminates the entire subtree.
func (u *CLIUpdater) RunUpdate(ctx context.Context, plan UpdatePlan, onLog func(line string)) error {
	return u.delegate().RunUpdate(ctx, toLifecyclePlan(plan), onLog)
}
