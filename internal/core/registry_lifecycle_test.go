package core

import (
	"context"
	"sync"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

type lifecycleSpyAdapter struct {
	*harnesstest.Fake
	mu        sync.Mutex
	activeSub int
}

func (a *lifecycleSpyAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	a.mu.Lock()
	a.activeSub++
	a.mu.Unlock()
	unsubscribe := a.Fake.SubscribeInteractions(observer)
	var once sync.Once
	return func() {
		once.Do(func() {
			unsubscribe()
			a.mu.Lock()
			a.activeSub--
			a.mu.Unlock()
		})
	}
}

func (a *lifecycleSpyAdapter) activeSubscriptions() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.activeSub
}

type closeSpyRegistry struct {
	*harnesstest.Registry
	mu         sync.Mutex
	closeCalls int
}

func (r *closeSpyRegistry) Close(ctx context.Context) error {
	r.mu.Lock()
	r.closeCalls++
	r.mu.Unlock()
	return r.Registry.Close(ctx)
}

func (r *closeSpyRegistry) closeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeCalls
}

func TestEngineCloseUnsubscribesWithoutClosingRegistry(t *testing.T) {
	fake := harnesstest.NewFake()
	fake.HarnessID = "claude"
	spyAdapter := &lifecycleSpyAdapter{Fake: fake}
	registry := &closeSpyRegistry{Registry: harnesstest.NewRegistry(spyAdapter)}

	eng, err := NewEngine(Options{Harnesses: registry, DisableStartupRefresh: true})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	if got := spyAdapter.activeSubscriptions(); got != 1 {
		t.Fatalf("active adapter subscriptions after NewEngine = %d, want 1", got)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Engine.Close: %v", err)
	}
	if got := spyAdapter.activeSubscriptions(); got != 0 {
		t.Fatalf("active adapter subscriptions after Engine.Close = %d, want 0", got)
	}
	if got := registry.closeCount(); got != 0 {
		t.Fatalf("Engine.Close called Registry.Close %d times, want 0 (host-owned)", got)
	}

	// The host owns Registry.Close after closing its Engine.
	if err := registry.Close(context.Background()); err != nil {
		t.Fatalf("Registry.Close: %v", err)
	}
	if got := registry.closeCount(); got != 1 {
		t.Fatalf("host Registry.Close calls = %d, want 1", got)
	}
}
