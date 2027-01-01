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
	// HookHandler receives hook events that no adapter mapped to an
	// interaction (non-blocking Stop/Notification hooks and fallback events
	// from hosts without an adapter hook sink).
	HookHandler func(HookEvent)
	// Adapters replaces the registered adapter set when non-nil. Used by hosts
	// and conformance fixtures that inject synthetic adapters.
	Adapters []harness.Adapter
	// HookFactory optionally replaces hook transport creation (tests).
	HookFactory func(port string, onHook func(HookEvent)) (*HookServer, error)
}

// adapterRuntime is the shared runtime owned by a HarnessRegistry. It carries
// the process runner, CLI resolution probes, and the shared hook transport.
type adapterRuntime struct {
	runner      *ExecRunner
	resolveCLI  func(string) (string, error)
	probeWSL    func(context.Context) map[Provider]CLIStatus
	hook        *hookTransport
	hookPort    string
	hookFactory func(port string, onHook func(HookEvent)) (*HookServer, error)

	closeOnce sync.Once
	closeErr  error
}

func newAdapterRuntime(opts RegistryOptions) *adapterRuntime {
	rt := &adapterRuntime{
		runner:      opts.Runner,
		resolveCLI:  opts.ResolveCLI,
		probeWSL:    opts.ProbeWSL,
		hook:        &hookTransport{hostHandler: opts.HookHandler},
		hookPort:    opts.HookPort,
		hookFactory: opts.HookFactory,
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
		if err := rt.ensureHook(opts.HookPort, opts.HookHandler); err != nil {
			rt.closeErr = err
		}
	}
	return rt
}

func (rt *adapterRuntime) ensureHook(port string, handler func(HookEvent)) error {
	if rt == nil {
		return nil
	}
	if rt.hook == nil {
		rt.hook = &hookTransport{}
	}
	return rt.hook.ensure(port, rt.hookFactory, handler)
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

// hookEventSink maps adapter-owned hook callbacks onto normalized interactions.
// Returning true means the event was consumed as an interaction request; false
// lets the shared transport offer non-blocking/fallback events to the host.
type hookEventSink interface {
	HandleHookEvent(ev HookEvent) bool
}

type hookTransport struct {
	mu          sync.Mutex
	server      *HookServer
	sinks       []hookEventSink
	hostHandler func(HookEvent)
}

func (t *hookTransport) ensure(port string, factory func(port string, onHook func(HookEvent)) (*HookServer, error), handler func(HookEvent)) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if handler != nil {
		t.hostHandler = handler
	}
	if t.server != nil {
		return nil
	}
	start := StartHookServer
	if factory != nil {
		start = factory
	}
	srv, err := start(port, t.dispatch)
	if err != nil {
		return err
	}
	t.server = srv
	return nil
}

func newHookTransport(port string, factory func(port string, onHook func(HookEvent)) (*HookServer, error)) (*hookTransport, error) {
	t := &hookTransport{}
	if err := t.ensure(port, factory, nil); err != nil {
		return nil, err
	}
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
	handler := t.hostHandler
	t.mu.Unlock()
	handled := false
	if strings.TrimSpace(ev.Provider) != "" {
		for _, sink := range sinks {
			if providerID, ok := sink.(interface{ ID() harness.ID }); !ok || string(providerID.ID()) != ev.Provider {
				continue
			}
			if sink.HandleHookEvent(ev) {
				handled = true
			}
		}
	} else {
		// Unqualified legacy hook URLs default to Claude, preserving existing
		// settings snippets. Providers that can host hooks use ID-qualified URLs.
		for _, sink := range sinks {
			if providerID, ok := sink.(interface{ ID() harness.ID }); ok && string(providerID.ID()) != string(ProviderClaude) {
				continue
			}
			if sink.HandleHookEvent(ev) {
				handled = true
			}
		}
	}
	if !handled && handler != nil {
		handler(ev)
	}
}

func (t *hookTransport) threadURL(threadID string) string {
	if t == nil || t.server == nil {
		return ""
	}
	return t.server.ThreadURL(threadID)
}

func (t *hookTransport) threadURLFor(provider, threadID string) string {
	if t == nil || t.server == nil {
		return ""
	}
	if strings.TrimSpace(provider) == "" {
		return t.server.ThreadURL(threadID)
	}
	return t.server.ThreadURLFor(provider, threadID)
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
func NewHarnessRegistry(opts RegistryOptions) *HarnessRegistry {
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

// HookURLFor returns a provider-qualified per-thread hook URL so the shared
// transport can route callbacks to the owning adapter.
func (r *HarnessRegistry) HookURLFor(provider, threadID string) string {
	if r == nil || r.runtime == nil || r.runtime.hook == nil {
		return ""
	}
	return r.runtime.hook.threadURLFor(provider, threadID)
}

// EnsureHookTransport lazily starts the shared loopback hook transport (for
// example when a desktop host enables live runtime after constructing the
// registry). It is idempotent and remembers the host hook handler.
func (r *HarnessRegistry) EnsureHookTransport(port string, handler func(HookEvent)) error {
	if r == nil || r.runtime == nil {
		return nil
	}
	return r.runtime.ensureHook(port, handler)
}

// HookTransportURL returns the shared loopback transport's base URL.
func (r *HarnessRegistry) HookTransportURL() string {
	server := r.HookServer()
	if server == nil {
		return ""
	}
	return server.BaseURL()
}

// ResolveHookApproval resolves a blocking host-owned hook approval through the
// shared loopback transport.
func (r *HarnessRegistry) ResolveHookApproval(approvalID string, approved bool) bool {
	if r == nil || r.runtime == nil || r.runtime.hook == nil {
		return false
	}
	return r.runtime.hook.resolveApproval(approvalID, approved)
}

var _ harness.HookTransport = (*HarnessRegistry)(nil)

var acpCLIAdapterSpecs = []acpCLIAdapterSpec{
	{provider: ProviderKiro, aliases: []string{"kiro-cli", "kiro cli"}, display: harness.Display{Name: "Kiro", Label: "Kiro"}},
	{provider: ProviderCline, aliases: []string{"cline-cli", "cline cli"}, display: harness.Display{Name: "Cline", Label: "Cline"}},
	{provider: ProviderOhMyPi, aliases: []string{"oh-my-pi", "oh my pi", "omp"}, display: harness.Display{Name: "Oh My Pi", Label: "Oh My Pi"}},
	{provider: ProviderQwen, aliases: []string{"qwen code", "qwen-code", "qwencode"}, display: harness.Display{Name: "Qwen Code", Label: "Qwen Code"}},
	{provider: ProviderCodeBuddy, aliases: []string{"codebuddy-code", "cbc"}, display: harness.Display{Name: "CodeBuddy", Label: "CodeBuddy"}},
	{provider: ProviderCursor, aliases: []string{"cursor-agent", "cursor agent"}, display: harness.Display{Name: "Cursor Agent", Label: "Cursor Agent"}},
	{provider: ProviderCopilot, aliases: []string{"github copilot", "github copilot cli", "github-copilot"}, display: harness.Display{Name: "GitHub Copilot CLI", Label: "GitHub Copilot CLI"}},
}

func init() {
	for _, spec := range acpCLIAdapterSpecs {
		spec := spec
		registerHarnessAdapter(harness.ID(spec.provider), func(rt *adapterRuntime) harness.Adapter {
			return newACPLIAdapter(spec, acpCLIAdapterOptions{runtime: rt})
		})
	}
}

func acpCLIAdapterSpecFor(provider Provider) acpCLIAdapterSpec {
	for _, spec := range acpCLIAdapterSpecs {
		if spec.provider == provider {
			return spec
		}
	}
	panic(fmt.Sprintf("agent: unknown ACP CLI adapter provider %q", provider))
}

func newACPCLIAdapterFor(provider Provider, opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpecFor(provider), opts)
}
