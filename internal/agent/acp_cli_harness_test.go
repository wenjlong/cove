package agent

import (
	"context"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

type acpCLIHarnessFixtureCase struct {
	provider   Provider
	newAdapter func(acpCLIAdapterOptions) *acpCLIAdapter
	legacyOpts []harnesstest.LegacyOption
}

func newACPLIAdapterFixture(t *testing.T, tc acpCLIHarnessFixtureCase) harnesstest.Fixture {
	t.Helper()
	workspace := t.TempDir()
	driver := newScriptedHarnessDriver()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/" + string(tc.provider), nil },
	}
	adapter := tc.newAdapter(acpCLIAdapterOptions{
		runtime:   rt,
		synthetic: driver,
		fetchModels: func(context.Context, string) ([]ModelChoice, error) {
			return []ModelChoice{{
				Label:         "Default (CLI)",
				DefaultEffort: "low",
				Efforts: []EffortOption{
					{Level: "low", Label: "Low"},
					{Level: "high", Label: "High"},
					{Level: "xhigh", Label: "Extra High"},
				},
			}}, nil
		},
	})
	registry := NewHarnessRegistry(RegistryOptions{
		Adapters:        []harness.Adapter{adapter},
		DisableWSLProbe: true,
	})
	t.Cleanup(func() { _ = registry.Close(context.Background()) })
	return harnesstest.Fixture{
		Adapter:       adapter,
		Registry:      registry,
		Driver:        driver,
		WorkspaceDir:  workspace,
		Prompt:        "Synthetic conformance prompt",
		ThreadID:      "conformance-thread",
		TaskID:        "conformance-task",
		LegacyOptions: tc.legacyOpts,
	}
}

func TestACPLIHarnessAdaptersConformance(t *testing.T) {
	commonModelOpts := []harnesstest.LegacyOption{
		{Field: harnesstest.OptionModel, LegacyID: "Default (CLI)", CanonicalID: "default"},
		{Field: harnesstest.OptionEffort, LegacyID: "extra-high", CanonicalID: "xhigh"},
	}
	withCommon := func(extra ...harnesstest.LegacyOption) []harnesstest.LegacyOption {
		out := append([]harnesstest.LegacyOption(nil), extra...)
		return append(out, commonModelOpts...)
	}
	for _, tc := range []acpCLIHarnessFixtureCase{
		{
			provider:   ProviderOhMyPi,
			newAdapter: newOhMyPiHarnessAdapter,
			legacyOpts: withCommon(harnesstest.LegacyOption{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"}),
		},
		{
			provider:   ProviderCodeBuddy,
			newAdapter: newCodeBuddyHarnessAdapter,
			legacyOpts: withCommon(
				harnesstest.LegacyOption{Field: harnesstest.OptionPermissionMode, LegacyID: "accept-edits", CanonicalID: "acceptEdits"},
				harnesstest.LegacyOption{Field: harnesstest.OptionContextWindow, LegacyID: "200K", CanonicalID: "200000"},
			),
		},
		{
			provider:   ProviderCursor,
			newAdapter: newCursorHarnessAdapter,
			legacyOpts: withCommon(harnesstest.LegacyOption{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "ask"}),
		},
		{
			provider:   ProviderCopilot,
			newAdapter: newCopilotHarnessAdapter,
			legacyOpts: withCommon(harnesstest.LegacyOption{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"}),
		},
		{
			provider:   ProviderQwen,
			newAdapter: newQwenHarnessAdapter,
			legacyOpts: withCommon(harnesstest.LegacyOption{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"}),
		},
		{
			provider:   ProviderKiro,
			newAdapter: newKiroHarnessAdapter,
			legacyOpts: withCommon(harnesstest.LegacyOption{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"}),
		},
		{
			provider:   ProviderCline,
			newAdapter: newClineHarnessAdapter,
			legacyOpts: withCommon(harnesstest.LegacyOption{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"}),
		},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			fixture := newACPLIAdapterFixture(t, tc)
			harnesstest.RunConformance(t, fixture)
		})
	}
}
