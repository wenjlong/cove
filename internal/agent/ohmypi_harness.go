package agent

import "cove/internal/harness"

func init() {
	registerHarnessAdapter(harness.ID(ProviderOhMyPi), func(rt *adapterRuntime) harness.Adapter {
		return newOhMyPiHarnessAdapter(acpCLIAdapterOptions{runtime: rt})
	})
}

func newOhMyPiHarnessAdapter(opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpec{
		provider: ProviderOhMyPi,
		aliases:  []string{"oh-my-pi", "oh my pi", "omp"},
		display:  harness.Display{Name: "Oh My Pi", Label: "Oh My Pi"},
	}, opts)
}
