package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

func seedSpecializedProviderHomes(t *testing.T) {
	t.Helper()
	kimiHome := t.TempDir()
	dshHome := t.TempDir()
	factoryHome := t.TempDir()
	t.Setenv("KIMI_CODE_HOME", kimiHome)
	t.Setenv("DSH_HOME", dshHome)
	t.Setenv("FACTORY_HOME", factoryHome)
	if err := os.WriteFile(filepath.Join(kimiHome, "config.toml"), []byte(
		"default_model = \"kimi-for-coding\"\n[models.\"kimi-for-coding\"]\ndisplay_name = \"Kimi for Coding\"\n",
	), 0o600); err != nil {
		t.Fatalf("seed kimi config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dshHome, "settings.yaml"), []byte(
		"agent-default-model:\n  model: deepseek-v4-pro\nllm-deepseek:\n  models:\n    - id: deepseek-v4-pro\n    - id: deepseek-v4-flash\n    - id: deepseek-custom-coder\n      name: DeepSeek Custom Coder\n",
	), 0o600); err != nil {
		t.Fatalf("seed dsh settings: %v", err)
	}
	if err := os.WriteFile(filepath.Join(factoryHome, "settings.json"), []byte(
		`{"model":"claude-sonnet-4-6"}`,
	), 0o600); err != nil {
		t.Fatalf("seed droid settings: %v", err)
	}
}

func legacyOptionsForSpecializedProvider(provider Provider) []harnesstest.LegacyOption {
	switch provider {
	case ProviderMiMoCode:
		return []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "auto", CanonicalID: "build"},
			{Field: harnesstest.OptionModel, LegacyID: "Default", CanonicalID: "default"},
		}
	case ProviderKimi:
		return []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "auto", CanonicalID: "yolo"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "bypass", CanonicalID: "full-auto"},
			{Field: harnesstest.OptionModel, LegacyID: "KIMI-FOR-CODING", CanonicalID: "kimi-for-coding"},
		}
	case ProviderDSH:
		return []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "default", CanonicalID: "ask"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "plan", CanonicalID: "ask"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "auto", CanonicalID: "ask"},
			{Field: harnesstest.OptionModel, LegacyID: "DEEPSEEK-V4-PRO", CanonicalID: "deepseek-v4-pro"},
			{Field: harnesstest.OptionEffort, LegacyID: "ultra", CanonicalID: "max"},
		}
	case ProviderDroid:
		return []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "plan", CanonicalID: "spec"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "accept-edits", CanonicalID: "auto-low"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "auto", CanonicalID: "auto-medium"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "bypass", CanonicalID: "auto-high"},
			{Field: harnesstest.OptionModel, LegacyID: "CLAUDE-SONNET-4-6", CanonicalID: "claude-sonnet-4-6"},
		}
	}
	return nil
}

func newSpecializedHarnessFixture(t *testing.T, provider Provider) (harnesstest.Fixture, *scriptedHarnessDriver, harness.Adapter, *HarnessRegistry) {
	t.Helper()
	seedSpecializedProviderHomes(t)
	workspace := t.TempDir()
	driver := newScriptedHarnessDriver()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/" + BinaryName(provider), nil },
	}
	var adapter harness.Adapter
	switch provider {
	case ProviderMiMoCode:
		adapter = newMiMoCodeHarnessAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
	case ProviderKimi:
		adapter = newKimiHarnessAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
	case ProviderDSH:
		adapter = newDSHHarnessAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
	case ProviderDroid:
		adapter = newDroidHarnessAdapter(specializedAdapterOptions{runtime: rt, synthetic: driver})
	default:
		t.Fatalf("unsupported specialized provider %q", provider)
	}
	registry := NewHarnessRegistry(RegistryOptions{
		Adapters:        []harness.Adapter{adapter},
		DisableWSLProbe: true,
	})
	t.Cleanup(func() { _ = registry.Close(context.Background()) })

	fixture := harnesstest.Fixture{
		Adapter:       adapter,
		Registry:      registry,
		Driver:        driver,
		WorkspaceDir:  workspace,
		Prompt:        "Synthetic conformance prompt",
		ThreadID:      "conformance-thread",
		TaskID:        "conformance-task",
		LegacyOptions: legacyOptionsForSpecializedProvider(provider),
	}
	return fixture, driver, adapter, registry
}

func TestMiMoCodeAdapterConformance(t *testing.T) {
	fixture, driver, _, _ := newSpecializedHarnessFixture(t, ProviderMiMoCode)
	harnesstest.RunConformance(t, fixture)
	if driver.publishError != nil {
		t.Fatalf("synthetic publish error: %v", driver.publishError)
	}
}

func TestKimiAdapterConformance(t *testing.T) {
	fixture, driver, _, _ := newSpecializedHarnessFixture(t, ProviderKimi)
	harnesstest.RunConformance(t, fixture)
	if driver.publishError != nil {
		t.Fatalf("synthetic publish error: %v", driver.publishError)
	}
}

func TestDSHAdapterConformance(t *testing.T) {
	fixture, driver, _, _ := newSpecializedHarnessFixture(t, ProviderDSH)
	harnesstest.RunConformance(t, fixture)
	if driver.publishError != nil {
		t.Fatalf("synthetic publish error: %v", driver.publishError)
	}
}

func TestDroidAdapterConformance(t *testing.T) {
	fixture, driver, _, _ := newSpecializedHarnessFixture(t, ProviderDroid)
	harnesstest.RunConformance(t, fixture)
	if driver.publishError != nil {
		t.Fatalf("synthetic publish error: %v", driver.publishError)
	}
}
