package core

import "context"

// HostMaintenance is the optional host-maintenance port for CLI install/update,
// installed-version and auth probing, and account quota. It stays outside the
// Harness contract: hosts implement it over local maintenance helpers and wire
// it through Options.HostMaintenance.
type HostMaintenance interface {
	// HostAgents returns host agent statuses for the supplied Harness catalog,
	// merging cached update/version hints and probing installed versions/auth.
	HostAgents(ctx context.Context, catalog []AgentInfo, updateCache func(provider string) (latestVersion string, updateAvailable bool), versionCache func(provider string) string) ([]HostAgentStatus, error)
	// HostAgentAction installs or updates a canonical Harness ID on the host
	// and returns the command log output.
	HostAgentAction(ctx context.Context, providerID, action string) (string, error)
	// HostQuota returns usage/quota snapshots for quota-capable installed
	// Harnesses in the supplied catalog.
	HostQuota(ctx context.Context, catalog []AgentInfo) ([]HostQuotaEntry, error)
}
