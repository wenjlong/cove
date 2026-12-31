package agent

import "cove/internal/harness"

func init() {
	registerHarnessAdapter(harness.ID(ProviderCodeBuddy), func(rt *adapterRuntime) harness.Adapter {
		return newCodeBuddyHarnessAdapter(acpCLIAdapterOptions{runtime: rt})
	})
}

func newCodeBuddyHarnessAdapter(opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpec{
		provider: ProviderCodeBuddy,
		aliases:  []string{"codebuddy-code", "cbc"},
		display:  harness.Display{Name: "CodeBuddy", Label: "CodeBuddy"},
	}, opts)
}
