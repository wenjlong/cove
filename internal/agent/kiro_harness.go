package agent

import "cove/internal/harness"

func init() {
	registerHarnessAdapter(harness.ID(ProviderKiro), func(rt *adapterRuntime) harness.Adapter {
		return newKiroHarnessAdapter(acpCLIAdapterOptions{runtime: rt})
	})
}

func newKiroHarnessAdapter(opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpec{
		provider: ProviderKiro,
		aliases:  []string{"kiro-cli", "kiro cli"},
		display:  harness.Display{Name: "Kiro", Label: "Kiro"},
	}, opts)
}
