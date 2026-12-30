package agent

import "cove/internal/harness"

func init() {
	registerHarnessAdapter(harness.ID(ProviderCopilot), func(rt *adapterRuntime) harness.Adapter {
		return newCopilotHarnessAdapter(acpCLIAdapterOptions{runtime: rt})
	})
}

func newCopilotHarnessAdapter(opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpec{
		provider: ProviderCopilot,
		aliases:  []string{"github copilot", "github copilot cli", "github-copilot"},
		display:  harness.Display{Name: "GitHub Copilot CLI", Label: "GitHub Copilot CLI"},
	}, opts)
}
