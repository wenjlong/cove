package agent

import "cove/internal/harness"

func init() {
	registerHarnessAdapter(harness.ID(ProviderQwen), func(rt *adapterRuntime) harness.Adapter {
		return newQwenHarnessAdapter(acpCLIAdapterOptions{runtime: rt})
	})
}

func newQwenHarnessAdapter(opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpec{
		provider: ProviderQwen,
		aliases:  []string{"qwen code", "qwen-code", "qwencode"},
		display:  harness.Display{Name: "Qwen Code", Label: "Qwen Code"},
	}, opts)
}
