// Package hostmaint implements the host CLI maintenance port outside the
// Harness contract. It wraps the existing local updater, install, auth, quota,
// and CLI detection helpers so internal/core never imports them directly.
package hostmaint

import (
	"context"
	"fmt"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
)

// Port implements core.HostMaintenance over the local agent CLI helpers.
type Port struct{}

// New returns the production host maintenance port.
func New() *Port { return &Port{} }

var _ core.HostMaintenance = (*Port)(nil)

// HostAgents merges Harness catalog metadata with installed versions, cached
// updates, and offline credential state.
func (p *Port) HostAgents(
	ctx context.Context,
	catalog []core.AgentInfo,
	updateCache func(provider string) (latestVersion string, updateAvailable bool),
	versionCache func(provider string) string,
) ([]core.HostAgentStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cliMap := agent.DetectCLIs()
	updater := agent.NewCLIUpdater()
	out := make([]core.HostAgentStatus, 0, len(catalog))
	for _, info := range catalog {
		prov := agent.Provider(info.ID)
		st := core.HostAgentStatus{
			ID:           info.ID,
			Name:         info.Name,
			Label:        info.Label,
			Enabled:      info.Enabled,
			Installed:    info.Installed,
			DefaultModel: info.DefaultModel,
			Models:       info.Models,
			Permissions:  info.Permissions,
		}
		if versionCache != nil {
			st.Version = strings.TrimSpace(versionCache(info.ID))
		}
		if st.Version == "" {
			if cli, ok := cliMap[prov]; ok && cli.Installed {
				probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				if ver, err := updater.ProbeInstalledVersion(probeCtx, prov, cli.Path); err == nil {
					st.Version = ver
				}
				cancel()
			}
		}
		if cli, ok := cliMap[prov]; ok && cli.Installed {
			if auth := agent.ProbeAuthStatus(prov); auth.State != "" {
				st.AuthStatus = string(auth.State)
			}
		}
		if updateCache != nil {
			if latest, avail := updateCache(info.ID); latest != "" || avail {
				st.LatestVersion = latest
				st.UpdateAvailable = avail
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// HostAgentAction installs or updates the canonical provider ID through the
// existing CLI updater and returns the command log output.
func (p *Port) HostAgentAction(ctx context.Context, providerID, action string) (string, error) {
	prov := agent.Provider(providerID)
	updater := agent.NewCLIUpdater()
	var plan agent.UpdatePlan
	var err error
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "install":
		plan, err = agent.ResolveInstallPlan(prov, nil)
	case "update":
		cliMap := agent.DetectCLIs()
		cli := cliMap[prov]
		method := agent.DetectInstallMethod(cli.Path)
		plan, err = agent.ResolveUpdatePlan(prov, cli.Path, method, nil)
	default:
		return "", fmt.Errorf("unsupported agent action %q", action)
	}
	if err != nil {
		return "", err
	}
	var logBuf strings.Builder
	err = updater.RunUpdate(ctx, plan, func(line string) {
		logBuf.WriteString(line)
		logBuf.WriteByte('\n')
	})
	return logBuf.String(), err
}

// HostQuota reads account usage/quota for installed quota-capable Harnesses.
func (p *Port) HostQuota(ctx context.Context, catalog []core.AgentInfo) ([]core.HostQuotaEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cliMap := agent.DetectCLIs()
	out := make([]core.HostQuotaEntry, 0, 4)
	for _, info := range catalog {
		prov := agent.Provider(info.ID)
		if !agent.SupportsQuota(prov) {
			continue
		}
		cli := cliMap[prov]
		if !cli.Installed {
			continue
		}
		entry := core.HostQuotaEntry{
			Provider: info.ID,
			Label:    info.Label,
		}
		qCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		q, err := agent.ReadQuota(qCtx, cli)
		cancel()
		if err != nil {
			entry.Status = "unavailable"
			entry.Error = err.Error()
		} else {
			entry.Status = "ok"
			if len(q.Windows) > 0 {
				w := q.Windows[0]
				entry.UsedPercent = w.UsedPercent
				entry.Summary = fmt.Sprintf("%.0f%%", w.UsedPercent)
				if q.Plan != "" {
					entry.Summary = q.Plan + " · " + entry.Summary
				}
				if !w.ResetsAt.IsZero() {
					entry.ResetText = w.ResetsAt.Local().Format("15:04")
				}
			} else if len(q.Details) > 0 {
				entry.Summary = strings.Join(q.Details, " · ")
			}
		}
		out = append(out, entry)
	}
	return out, nil
}
