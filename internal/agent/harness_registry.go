package agent

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"cove/internal/harness"
)

// AdapterFactory constructs one Harness Adapter over the shared adapterRuntime.
type AdapterFactory func(*adapterRuntime) harness.Adapter

var (
	registeredAdaptersMu sync.Mutex
	registeredAdapters   = map[harness.ID]AdapterFactory{}
)

// registerHarnessAdapter is the merge-friendly registration seam. Each adapter
// file registers itself from init() so new Harnesses never edit a central list.
func registerHarnessAdapter(id harness.ID, factory AdapterFactory) {
	if strings.TrimSpace(string(id)) == "" {
		panic("agent: registerHarnessAdapter requires a non-empty ID")
	}
	if factory == nil {
		panic("agent: registerHarnessAdapter requires a factory")
	}
	registeredAdaptersMu.Lock()
	defer registeredAdaptersMu.Unlock()
	if _, exists := registeredAdapters[id]; exists {
		panic(fmt.Sprintf("agent: duplicate harness adapter registration %q", id))
	}
	registeredAdapters[id] = factory
}

func registeredAdapterFactories() ([]harness.ID, map[harness.ID]AdapterFactory) {
	registeredAdaptersMu.Lock()
	defer registeredAdaptersMu.Unlock()
	ids := make([]harness.ID, 0, len(registeredAdapters))
	copyMap := make(map[harness.ID]AdapterFactory, len(registeredAdapters))
	for id, factory := range registeredAdapters {
		ids = append(ids, id)
		copyMap[id] = factory
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, copyMap
}

// RegistryOptions configures the production Harness Registry. Zero values use
// production defaults; tests can inject explicit adapters, CLI resolution, or
// the shared loopback hook transport.
type RegistryOptions struct {
	// Runner is the shared process runtime owned by the Registry lifecycle.
	// Nil creates a new ExecRunner.
	Runner *ExecRunner
	// ResolveCLI overrides binary resolution for adapter status/launch checks.
	ResolveCLI func(bin string) (string, error)
	// ProbeWSL overrides WSL CLI probing. Nil uses production detection unless
	// DisableWSLProbe is set.
	ProbeWSL        func(context.Context) map[Provider]CLIStatus
	DisableWSLProbe bool
	// HookPort, when non-empty, starts the shared loopback hook transport on
	// that port ("0" chooses an ephemeral port). Adapters receive hook events
	// through the shared runtime.
	HookPort string
	// Adapters replaces the registered adapter set when non-nil. Used by hosts
	// and conformance fixtures that inject synthetic adapters.
	Adapters []harness.Adapter
	// HookFactory optionally replaces hook transport creation (tests).
	HookFactory func(port string, onHook func(HookEvent)) (*HookServer, error)
}

// adapterRuntime is the shared runtime owned by a HarnessRegistry. It carries
// the process runner, CLI resolution probes, and the shared hook transport.
type adapterRuntime struct {
	runner     *ExecRunner
	resolveCLI func(string) (string, error)
	probeWSL   func(context.Context) map[Provider]CLIStatus
	hook       *hookTransport

	closeOnce sync.Once
	closeErr  error
}

func newAdapterRuntime(opts RegistryOptions) *adapterRuntime {
	rt := &adapterRuntime{
		runner:     opts.Runner,
		resolveCLI: opts.ResolveCLI,
		probeWSL:   opts.ProbeWSL,
	}
	if rt.runner == nil {
		rt.runner = NewExecRunner()
	}
	if rt.resolveCLI == nil {
		rt.resolveCLI = ResolveCLI
	}
	if rt.probeWSL == nil && !opts.DisableWSLProbe {
		rt.probeWSL = detectWSLCLIs
	}
	if strings.TrimSpace(opts.HookPort) != "" {
		transport, err := newHookTransport(opts.HookPort, opts.HookFactory)
		if err == nil {
			rt.hook = transport
		} else {
			rt.closeErr = err
		}
	}
	return rt
}

func (rt *adapterRuntime) close() error {
	if rt == nil {
		return nil
	}
	rt.closeOnce.Do(func() {
		if rt.hook != nil {
			if err := rt.hook.close(); err != nil && rt.closeErr == nil {
				rt.closeErr = err
			}
		}
		if rt.runner != nil {
			rt.runner.Close()
		}
	})
	return rt.closeErr
}

// hookTransport owns the loopback hook server shared by adapters on one runtime.
type hookEventSink interface {
	HandleHookEvent(ev HookEvent)
}

type hookTransport struct {
	mu     sync.Mutex
	server *HookServer
	sinks  []hookEventSink
}

func newHookTransport(port string, factory func(port string, onHook func(HookEvent)) (*HookServer, error)) (*hookTransport, error) {
	t := &hookTransport{}
	start := StartHookServer
	if factory != nil {
		start = factory
	}
	srv, err := start(port, t.dispatch)
	if err != nil {
		return nil, err
	}
	t.server = srv
	return t, nil
}

func (t *hookTransport) addSink(sink hookEventSink) {
	if t == nil || sink == nil {
		return
	}
	t.mu.Lock()
	t.sinks = append(t.sinks, sink)
	t.mu.Unlock()
}

func (t *hookTransport) dispatch(ev HookEvent) {
	if t == nil {
		return
	}
	t.mu.Lock()
	sinks := slices.Clone(t.sinks)
	t.mu.Unlock()
	for _, sink := range sinks {
		sink.HandleHookEvent(ev)
	}
}

func (t *hookTransport) threadURL(threadID string) string {
	if t == nil || t.server == nil {
		return ""
	}
	return t.server.ThreadURL(threadID)
}

func (t *hookTransport) resolveApproval(approvalID string, approved bool) bool {
	if t == nil || t.server == nil {
		return false
	}
	return t.server.ResolveApproval(approvalID, approved)
}

func (t *hookTransport) close() error {
	if t == nil || t.server == nil {
		return nil
	}
	return t.server.Close()
}

var _ harness.Registry = (*HarnessRegistry)(nil)

// HarnessRegistry is the production harness.Registry.
type HarnessRegistry struct {
	mu       sync.Mutex
	runtime  *adapterRuntime
	adapters []harness.Adapter
	byID     map[string]harness.Adapter

	subscriptions map[int]func()
	nextSub       int
	closed        bool
	closeOnce     sync.Once
	closeErr      error
}

// NewHarnessRegistry builds the production registry from registered adapter
// factories (or opts.Adapters when supplied by a host or test fixture).
func NewHarnessRegistry(options ...RegistryOptions) *HarnessRegistry {
	opts := RegistryOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	rt := newAdapterRuntime(opts)
	var adapters []harness.Adapter
	if opts.Adapters != nil {
		adapters = slices.Clone(opts.Adapters)
	} else {
		ids, factories := registeredAdapterFactories()
		for _, id := range ids {
			adapters = append(adapters, factories[id](rt))
		}
	}
	sort.Slice(adapters, func(i, j int) bool { return adapters[i].ID() < adapters[j].ID() })

	r := &HarnessRegistry{
		runtime:       rt,
		adapters:      adapters,
		byID:          make(map[string]harness.Adapter),
		subscriptions: make(map[int]func()),
	}
	for _, adapter := range adapters {
		r.registerLookupLocked(string(adapter.ID()), adapter)
		for _, alias := range adapter.Aliases() {
			r.registerLookupLocked(alias, adapter)
		}
	}
	return r
}

func (r *HarnessRegistry) registerLookupLocked(name string, adapter harness.Adapter) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return
	}
	if existing, ok := r.byID[key]; ok && existing != adapter {
		panic(fmt.Sprintf("agent: duplicate harness ID/alias %q", name))
	}
	r.byID[key] = adapter
}

func (r *HarnessRegistry) Resolve(id string) (harness.Adapter, error) {
	key := strings.ToLower(strings.TrimSpace(id))
	r.mu.Lock()
	adapter := r.byID[key]
	r.mu.Unlock()
	if key == "" || adapter == nil {
		return nil, fmt.Errorf("%w: %q", harness.ErrUnknownHarness, id)
	}
	return adapter, nil
}

func (r *HarnessRegistry) All() []harness.Adapter {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.adapters)
}

func (r *HarnessRegistry) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	if observer == nil {
		return func() {}
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return func() {}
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
	if r.closed {
		r.mu.Unlock()
		for _, stop := range unsubscribers {
			stop()
		}
		return func() {}
	}
	r.subscriptions[id] = unsubscribe
	r.mu.Unlock()
	return unsubscribe
}

func (r *HarnessRegistry) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		subs := make([]func(), 0, len(r.subscriptions))
		for _, unsubscribe := range r.subscriptions {
			subs = append(subs, unsubscribe)
		}
		r.subscriptions = nil
		r.mu.Unlock()
		for _, unsubscribe := range subs {
			unsubscribe()
		}
		for _, adapter := range r.adapters {
			if closer, ok := adapter.(interface{ Close(context.Context) error }); ok {
				if err := closer.Close(ctx); err != nil && r.closeErr == nil {
					r.closeErr = err
				}
			}
		}
		if err := r.runtime.close(); err != nil && r.closeErr == nil {
			r.closeErr = err
		}
	})
	return r.closeErr
}

// HookServer exposes the shared loopback hook transport when configured.
func (r *HarnessRegistry) HookServer() *HookServer {
	if r == nil || r.runtime == nil || r.runtime.hook == nil {
		return nil
	}
	return r.runtime.hook.server
}

// HookURL returns the per-thread hook callback URL when the shared transport is
// configured, or "" otherwise.
func (r *HarnessRegistry) HookURL(threadID string) string {
	if r == nil || r.runtime == nil || r.runtime.hook == nil {
		return ""
	}
	return r.runtime.hook.threadURL(threadID)
}
