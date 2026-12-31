package agent

import (
	"context"
	"testing"

	"cove/internal/harness"
)

func TestProductionAdaptersImplementOptionNormalizer(t *testing.T) {
	registry := NewHarnessRegistry(RegistryOptions{DisableWSLProbe: true})
	defer func() { _ = registry.Close(context.Background()) }()
	adapters := registry.All()
	if len(adapters) == 0 {
		t.Fatal("production registry has no adapters")
	}
	for _, adapter := range adapters {
		if _, ok := adapter.(harness.OptionNormalizer); !ok {
			t.Errorf("adapter %q does not implement harness.OptionNormalizer", adapter.ID())
		}
	}
}
