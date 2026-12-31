package agent

import "cove/internal/harness"

func init() {
	registerHarnessAdapter(harness.ID(ProviderCursor), func(rt *adapterRuntime) harness.Adapter {
		return newCursorHarnessAdapter(acpCLIAdapterOptions{runtime: rt})
	})
}

func newCursorHarnessAdapter(opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpec{
		provider: ProviderCursor,
		aliases:  []string{"cursor-agent", "cursor agent"},
		display:  harness.Display{Name: "Cursor Agent", Label: "Cursor Agent"},
	}, opts)
}
