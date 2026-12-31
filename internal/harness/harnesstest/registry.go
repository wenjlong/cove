package harnesstest

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"cove/internal/harness"
)

// Registry is an in-memory Harness Registry used by tests and conformance.
type Registry struct {
	mu            sync.Mutex
	adapters      []harness.Adapter
	subscriptions map[int]func()
	nextSub       int
	closed        bool
}

// NewRegistry returns a registry resolving the given adapters by canonical ID
// and declared aliases in registration order.
func NewRegistry(adapters ...harness.Adapter) *Registry {
	return &Registry{adapters: slices.Clone(adapters)}
}

func (r *Registry) Resolve(id string) (harness.Adapter, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, adapter := range r.adapters {
		if string(adapter.ID()) == id || slices.Contains(adapter.Aliases(), id) {
			return adapter, nil
		}
	}
	return nil, fmt.Errorf("%w: %q", harness.ErrUnknownHarness, id)
}

func (r *Registry) All() []harness.Adapter {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.adapters)
}

func (r *Registry) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	if observer == nil {
		return func() {}
	}
	r.mu.Lock()
	if r.subscriptions == nil {
		r.subscriptions = make(map[int]func())
	}
	id := r.nextSub
	r.nextSub++
	adapters := slices.Clone(r.adapters)
	r.mu.Unlock()

	unsubscribers := make([]func(), 0, len(adapters))
	for _, adapter := range adapters {
		unsubscribers = append(unsubscribers, adapter.SubscribeInteractions(observer))
	}
	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.subscriptions, id)
			r.mu.Unlock()
			for _, stop := range unsubscribers {
				stop()
			}
		})
	}
	r.mu.Lock()
	r.subscriptions[id] = unsubscribe
	r.mu.Unlock()
	return unsubscribe
}

func (r *Registry) Close(context.Context) error {
	r.mu.Lock()
	r.closed = true
	subscriptions := r.subscriptions
	r.subscriptions = nil
	r.mu.Unlock()
	for _, unsubscribe := range subscriptions {
		unsubscribe()
	}
	return nil
}
