package agent

import "cove/internal/harness"

func init() {
	registerHarnessAdapter(harness.ID(ProviderCline), func(rt *adapterRuntime) harness.Adapter {
		return newClineHarnessAdapter(acpCLIAdapterOptions{runtime: rt})
	})
}

func newClineHarnessAdapter(opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpec{
		provider: ProviderCline,
		aliases:  []string{"cline-cli", "cline cli"},
		display:  harness.Display{Name: "Cline", Label: "Cline"},
	}, opts)
}
