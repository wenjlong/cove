package remote

import (
	"context"
	"slices"
	"sync"
	"testing"

	"cove/internal/harness"
	"cove/internal/harnessfixture"
)

type orderedCloseRegistry struct {
	harness.Registry
	mu    sync.Mutex
	order *[]string
}

func (r *orderedCloseRegistry) Close(ctx context.Context) error {
	r.mu.Lock()
	*r.order = append(*r.order, "registry.close")
	r.mu.Unlock()
	return r.Registry.Close(ctx)
}

func TestServeHostOwnsRegistryCloseAfterResidentShutdown(t *testing.T) {
	var order []string
	registry := &orderedCloseRegistry{Registry: harnessfixture.NewRegistry(), order: &order}
	err := withServeRegistry(func() harness.Registry {
		return registry
	}, func(got harness.Registry) error {
		if got != registry {
			t.Fatalf("run received %#v, want injected registry", got)
		}
		// Resident/host close runs inside the closure, before the serve wrapper
		// closes the Registry.
		defer func() { order = append(order, "host.close") }()
		if len(order) != 0 {
			t.Fatalf("registry closed before host shutdown: %v", order)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("withServeRegistry: %v", err)
	}
	want := []string{"host.close", "registry.close"}
	if !slices.Equal(order, want) {
		t.Fatalf("shutdown order = %v, want %v", order, want)
	}
}
