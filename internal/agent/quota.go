package agent

import (
	"context"
	"os/exec"

	"cove/internal/agent/quota"
)

type (
	Quota          = quota.Quota
	QuotaWindow    = quota.QuotaWindow
	QuotaRateLimit = quota.QuotaRateLimit
)

var (
	ErrQuotaUnavailable = quota.ErrUnavailable
	ErrQuotaOSKeychain  = quota.ErrOSKeychain
	ErrQuotaNoPlan      = quota.ErrNoPlan
)

func ReadQuota(ctx context.Context, cli CLIStatus) (Quota, error) {
	return quota.Read(ctx, quota.Target{
		Provider:  string(cli.Provider),
		Path:      cli.Path,
		Installed: cli.Installed,
		InWSL:     cli.InWSL(),
	}, quotaDeps())
}

// SupportsQuota reports whether Cove has an account usage reader for the provider.
func SupportsQuota(provider Provider) bool {
	return quota.Supports(string(provider))
}

func quotaDeps() quota.Deps {
	return quota.Deps{
		StartProcess: func(cmd *exec.Cmd) (wait func() error, kill func() error, err error) {
			proc := newAgentProcess(cmd)
			if err := proc.Start(); err != nil {
				return nil, nil, err
			}
			return proc.Wait, proc.kill, nil
		},
		ExtractVersion: ExtractVersion,
		IsNewerVersion: IsNewerVersion,
	}
}
