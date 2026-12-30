package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"
	"cove/internal/process"
)

// resident owns the provider processes and public API for one preferences directory.
// Only one workspace writer is admitted. Switches cancel SSE streams and drain
// requests before the next writer loads the persisted workspace.
type resident struct {
	managed         bool
	opts            core.Options
	auth            *AuthStore
	client          *DesktopClient
	private         *http.Server
	lock            *os.File
	runs            *desktopRuns
	terminals       *TerminalManager
	control         *controlTracker
	botsMgr         *bots.Manager
	botsHub         *botsHub
	botsDesktopOnly bool
	botsRunning     atomic.Bool
	attached        atomic.Bool

	stopRequested   chan struct{}
	transition      sync.Mutex
	closed          bool
	session         *yamux.Session
	workspaceClient *http.Client
	released        chan struct{}
	engine          *core.Engine

	mu      sync.RWMutex
	ctx     context.Context
	cancel  context.CancelFunc
	api     http.Handler
	network residentNetwork
}

func acquireService(dir string) (*os.File, error) {
	if err := privateDesktopDirectory(dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "service.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := process.TryLock(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("Cove service already running for %s: %w", dir, err)
	}
	return f, nil
}

func listenPrivate(dir string) (net.Listener, error) {
	socket := filepath.Join(dir, coreSocketName)
	if info, err := os.Lstat(socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("background socket path is occupied: %s", socket)
		}
		// Never unlink a live or slow socket.
		conn, err := net.DialTimeout("unix", socket, time.Second)
		if err == nil {
			conn.Close()
			return nil, errors.New("Cove background service already running")
		}
		if !errors.Is(err, serviceConnectionRefused) {
			return nil, err
		}
		if err := os.Remove(socket); err != nil {
			return nil, err
		}
	}
	return net.Listen("unix", socket)
}

type startup struct {
	botsDesktopOnly bool
	threads         []config.SavedThread
	addr            string
	manual          bool
	hookPort        string
	repos           []string
	settings        SyncSettings
}

func startResident(opts core.Options, auth *AuthStore, runner agent.Runner, lock *os.File, init startup) (*resident, error) {
	client := NewDesktopClient(opts.PrefsPath, "")
	ln, err := listenPrivate(client.root)
	if err != nil {
		lock.Close()
		return nil, err
	}
	runs := newDesktopRuns(filepath.Join(client.root, "runs"), runner)
	// The resident owns this loopback server for the detached desktop-run
	// protocol (which still runs legacy agent.Runner requests). Engine turns
	// use the registry-owned harness.HookTransport instead.
	runs.hooks, err = agent.StartHookServer(init.hookPort, runs.hook)
	if err != nil {
		ln.Close()
		lock.Close()
		return nil, err
	}
	runs.followLegacy(client.root, init.threads)
	opts.Journal = runJournal{client}
	var botsMgr *bots.Manager
	var hub *botsHub
	botsDir := bots.WorkspaceDir(opts.PrefsPath)
	if bm, bmErr := bots.NewManager(botsDir, nil); bmErr == nil {
		botsMgr = bm
		if len(bm.Bots()) == 0 {
			log.Printf("bots: no registered bots in %s", botsDir)
		}
		if runner != nil {
			botsMgr.SetExecutor(newResidentBotExecutor(runner, botsMgr))
			botsMgr.SetGoalExecutor(bots.NewGoalExecutor(runner))
		}
		_, _ = botsMgr.StartControlServer()
		hub = newBotsHub(botsMgr, runner)
	} else {
		log.Printf("bots runtime unavailable: %v", bmErr)
	}
	h := &resident{
		stopRequested:   make(chan struct{}),
		opts:            opts,
		managed:         !init.manual,
		auth:            auth,
		lock:            lock,
		runs:            runs,
		terminals:       NewTerminalManager(),
		control:         newControlTracker(),
		botsMgr:         botsMgr,
		botsHub:         hub,
		botsDesktopOnly: init.botsDesktopOnly,
		client:          client,
		released:        make(chan struct{}),
	}
	if botsMgr != nil && hub != nil {
		hub.catalogResolver = h.workspaceCatalog
		hub.forwardApproval = h.forwardBotApproval
		botsMgr.SetWorkerLauncher(func(botID, chatID, repoName, prompt string) (bots.BotWorker, error) {
			botsMgr.SyncWorkspace()
			b := botsMgr.BotByID(botID)
			if b == nil {
				return bots.BotWorker{}, errors.New("bot not found")
			}
			h.transition.Lock()
			// Avoid boxing a typed-nil (*core.Engine)(nil) into a non-nil WorkspaceBackend interface.
			var eng WorkspaceBackend
			if h.engine != nil {
				eng = h.engine
			}
			h.transition.Unlock()
			return hub.launchWorker(eng, b, chatID, repoName, prompt)
		})
	}
	h.runBots(!h.botsDesktopOnly)
	close(h.released)
	h.network.addr = init.addr
	h.network.manual = init.manual && init.settings.RelayURL != ""
	runs.mux.HandleFunc("POST /stop", h.requestStop)
	runs.mux.HandleFunc("POST /upgrade", h.requestStop)
	runs.mux.HandleFunc("POST /workspace", h.attach)
	runs.mux.HandleFunc("POST /sync", h.syncSettings)
	runs.mux.HandleFunc("GET /sync", h.status)
	runs.mux.HandleFunc("POST /devices/scopes", h.updateDeviceScopesLocal)
	runs.mux.HandleFunc("POST /devices/revoke", h.revokeDeviceLocal)
	runs.mux.HandleFunc("POST /bots/resolve-approval", h.resolveBotApproval)
	h.private = &http.Server{Handler: runs, ReadHeaderTimeout: 5 * time.Second}
	h.transition.Lock()
	go h.private.Serve(ln)
	err = h.load()
	if err == nil {
		for _, dir := range init.repos {
			if _, regErr := h.engine.RegisterRepo(context.Background(), dir); regErr != nil {
				log.Printf("could not register repo %q: %v", dir, regErr)
			}
		}
		if networkErr := h.configure(init.settings); networkErr != nil {
			if init.manual {
				err = networkErr
			} else {
				log.Printf("Mobile sync unavailable: %v", networkErr)
			}
		}
	}
	h.transition.Unlock()
	if err != nil {
		h.close()
		return nil, err
	}
	return h, nil
}

// Only the resident owns transports and schedules, including while the UI is attached.
func (h *resident) runBots(on bool) {
	if h.botsMgr == nil || h.botsRunning.Swap(on) == on {
		return
	}
	if on {
		h.botsMgr.SyncWorkspace()
		h.botsMgr.Scheduler().Start(context.Background())
		h.botsMgr.Connectors().Start(context.Background())
	} else {
		h.botsMgr.Connectors().Stop()
		h.botsMgr.Scheduler().Stop()
	}
}

func (h *resident) load() error {
	eng, err := core.NewEngine(h.opts)
	if err != nil {
		return err
	}
	h.engine = eng
	srv := NewServer(eng, h.auth)
	srv.setBotsHub(h.botsHub)
	srv.SetAPNSEnabled(isAPNSNotifier(h.opts.Notifier))
	h.terminals.ResolveCommand = srv.resolveTerminalCommand
	srv.SetTerminals(h.terminals)
	srv.setControlTracker(h.control)
	h.install(srv)
	return nil
}

func (h *resident) install(api http.Handler) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ctx, h.cancel = context.WithCancel(context.Background())
	h.api = api
}

func (h *resident) drain() {
	if h.cancel != nil {
		h.cancel()
	}
	h.mu.Lock()
	h.api = nil
	h.mu.Unlock()
	if h.engine != nil {
		h.engine.Close()
		h.engine = nil
	}
}

func (h *resident) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Route Bot inbound webhooks directly (authenticated via per-hook HMAC-SHA256)
	// so webhooks stay reachable even while desktop attaches or detaches.
	if h.botsMgr != nil && strings.HasPrefix(r.URL.Path, "/api/bots/") {
		if !h.botsRunning.Load() {
			http.Error(w, "bots paused", http.StatusServiceUnavailable)
			return
		}
		h.botsMgr.WebhookHandler().ServeHTTP(w, r)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.api == nil || h.ctx.Err() != nil {
		http.Error(w, "workspace switching", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	h.api.ServeHTTP(w, r.WithContext(ctx))
}

func (h *resident) close() {
	h.transition.Lock()
	h.closed = true
	h.attached.Store(false)
	if h.session != nil {
		h.session.Close()
	}
	h.drain()
	h.transition.Unlock()
	h.private.Close()
	h.network.stop()
	if h.terminals != nil {
		h.terminals.CloseAll()
	}
	if h.botsHub != nil {
		h.botsHub.cancelAll()
	}
	if h.botsMgr != nil {
		h.botsMgr.StopControlServer()
		h.runBots(false)
	}
	h.runs.close()
	h.client.http.CloseIdleConnections()
	h.lock.Close()
}

func (h *resident) detached() <-chan struct{} {
	h.transition.Lock()
	defer h.transition.Unlock()
	return h.released
}

func (h *resident) attach(w http.ResponseWriter, r *http.Request) {
	h.transition.Lock()
	defer h.transition.Unlock()
	if h.closed || h.session != nil || h.engine == nil {
		http.Error(w, "workspace is already attached", http.StatusConflict)
		return
	}
	if r.Header.Get("Upgrade") != "cove-workspace" {
		http.Error(w, "workspace upgrade required", http.StatusBadRequest)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	// Keep device management and pairing in the daemon, even while the live
	// desktop adapter serves workspace operations over the private session.
	public := NewServer(nil, h.auth)
	public.host = h.engine.Host()
	public.setBotsHub(h.botsHub)
	public.SetAPNSEnabled(isAPNSNotifier(h.opts.Notifier))
	public.eventSeq = h.attachedEventSeq
	public.publishEvent = h.publishAttachedEvent
	h.terminals.ResolveCommand = public.resolveTerminalCommand
	public.SetTerminals(h.terminals)
	public.setControlTracker(h.control)
	h.drain()
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: cove-workspace\r\n%s: %s\r\n\r\n", desktopProtocolHeader, desktopProtocolVersion)
	if err = rw.Flush(); err == nil {
		h.session, err = yamux.Client(conn, nil)
	}
	if err != nil {
		conn.Close()
		if err := h.load(); err != nil {
			log.Printf("restore workspace: %v", err)
		}
		return
	}
	h.runBots(true)
	h.attached.Store(true)
	h.released = make(chan struct{})
	session := h.session
	go h.serveStorage(session)
	transport := sessionTransport(session)
	// Reuse the authenticated yamux transport for internal resident -> desktop queries
	// (workspace repos and cross-process bot approval forwarding) while h.engine == nil.
	h.workspaceClient = &http.Client{Transport: transport, Timeout: 5 * time.Second}
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme = "http"
			p.Out.URL.Host = "workspace"
			p.Out.Header.Del("Authorization")
			q := p.Out.URL.Query()
			q.Del("token")
			p.Out.URL.RawQuery = q.Encode()
		},
	}
	public.workspace = proxy
	h.install(public)
	go func() {
		<-session.CloseChan()
		transport.CloseIdleConnections()
		h.transition.Lock()
		defer h.transition.Unlock()
		defer close(h.released)
		h.session = nil
		h.attached.Store(false)
		h.workspaceClient = nil
		if !h.closed {
			h.runBots(!h.botsDesktopOnly)
			h.drain()
			if err := h.load(); err != nil {
				log.Printf("restore workspace: %v", err)
			}
		}
	}()
}

// DesktopLease is the exclusive right to load and persist the desktop model.
// Close only after the last desktop preference write has drained.
type DesktopLease struct {
	storage *http.Client
	session *yamux.Session
	server  http.Server
}

func (c *DesktopClient) Attach(ctx context.Context, desktopVersion string) (*DesktopLease, error) {
	if err := privateDesktopDirectory(c.root); err != nil {
		return nil, err
	}
	if err := c.prepareWorkspace(ctx, desktopVersion); err != nil {
		return nil, err
	}
	resp, err := c.request(ctx, http.MethodPost, "/workspace", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			return nil, errDesktopProtocol
		}
		if err := checkDesktopResponse(resp, nil); err != nil {
			return nil, err
		}
		return nil, errDesktopProtocol
	}
	conn, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		resp.Body.Close()
		return nil, errDesktopProtocol
	}
	session, err := yamux.Server(conn, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &DesktopLease{session: session, storage: &http.Client{Transport: sessionTransport(session), Timeout: 30 * time.Second}}, nil
}

func (l *DesktopLease) Serve(backend WorkspaceBackend) {
	// This listener accepts streams only from the authenticated resident proxy.
	mux := http.NewServeMux()
	s := &Server{engine: backend}
	s.workspaceRoutes(mux, func(next authedHandler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { next(w, r, PairedDevice{}) }
	})
	// Private yamux-only route (never registered on public Server mux) so Resident
	// can unblock Desktop-owned bot tool approvals resolved via mobile/remote API.
	mux.HandleFunc("POST /internal/bots/resolve-approval", func(w http.ResponseWriter, r *http.Request) {
		var body botApprovalForwardPayload
		if err := decodeJSON(w, r, &body); err != nil || strings.TrimSpace(body.ItemID) == "" {
			writeJSONError(w, http.StatusBadRequest, "item_id is required")
			return
		}
		resolved := false
		if bb, ok := backend.(botApprovalBackend); ok {
			resolved = bb.ResolveBotApproval(r.Context(), body.BotID, body.ItemID, body.HookApprovalID, body.Allow)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"resolved": resolved})
	})
	// Private yamux-only routes so Resident can query live event_seq and publish
	// control.changed events while Desktop owns the workspace bus.
	mux.HandleFunc("GET /internal/events/seq", func(w http.ResponseWriter, _ *http.Request) {
		var seq uint64
		if backend != nil && backend.Bus() != nil {
			seq = backend.Bus().Seq()
		}
		writeJSON(w, http.StatusOK, map[string]uint64{"event_seq": seq})
	})
	mux.HandleFunc("POST /internal/events/publish", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Kind    string            `json:"kind"`
			Payload map[string]string `json:"payload"`
		}
		if err := decodeJSON(w, r, &body); err != nil || body.Kind != "control.changed" {
			writeJSONError(w, http.StatusBadRequest, "unsupported internal event")
			return
		}
		if backend != nil && backend.Bus() != nil {
			backend.Bus().Publish(body.Kind, body.Payload)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	l.server.Handler = mux
	go l.server.Serve(l.session)
}

func isAPNSNotifier(n core.Notifier) bool {
	_, ok := n.(*APNSClient)
	return ok
}

func (h *resident) attachedEventSeq() uint64 {
	h.transition.Lock()
	client := h.workspaceClient
	h.transition.Unlock()
	if client == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://workspace/internal/events/seq", nil)
	if err != nil {
		return 0
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	var out struct {
		EventSeq uint64 `json:"event_seq"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil {
		return 0
	}
	return out.EventSeq
}

func (h *resident) publishAttachedEvent(kind string, payload any) {
	h.transition.Lock()
	client := h.workspaceClient
	h.transition.Unlock()
	if client == nil || kind != "control.changed" {
		return
	}
	data, err := json.Marshal(map[string]any{
		"kind":    kind,
		"payload": payload,
	})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://workspace/internal/events/publish", bytes.NewReader(data))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
	}
}

type botApprovalForwardPayload struct {
	BotID          string `json:"bot_id"`
	ItemID         string `json:"item_id"`
	HookApprovalID string `json:"hook_approval_id"`
	Allow          bool   `json:"allow"`
}

// workspaceCatalog returns active workspace repositories and agent availability
// whether the resident owns the headless engine or an attached desktop owns the workspace over yamux.
func (h *resident) workspaceCatalog(ctx context.Context) ([]core.Repo, []core.AgentInfo) {
	h.transition.Lock()
	eng := h.engine
	client := h.workspaceClient
	h.transition.Unlock()
	if eng != nil {
		snap := eng.Snapshot()
		return snap.Repos, snap.Agents
	}
	if client != nil {
		reqCtx := ctx
		if reqCtx == nil {
			reqCtx = context.Background()
		}
		reqCtx, cancel := context.WithTimeout(reqCtx, 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://workspace/api/v1/snapshot", nil)
		if err == nil {
			resp, err := client.Do(req)
			if err == nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					var snap core.Snapshot
					if json.NewDecoder(resp.Body).Decode(&snap) == nil {
						return snap.Repos, snap.Agents
					}
				}
			}
		}
	}
	// Fallback to persisted preferences when Desktop has attached its lease but has not
	// started Serve() yet or is mid-transition.
	if h.opts.PrefsPath != "" {
		if prefs, err := config.Load(h.opts.PrefsPath); err == nil {
			repos := make([]core.Repo, 0, len(prefs.Repos))
			for _, r := range prefs.Repos {
				if strings.TrimSpace(r.Path) == "" {
					continue
				}
				repos = append(repos, core.Repo{
					ID:         r.ID,
					Name:       r.Name,
					Path:       r.Path,
					BaseBranch: r.BaseBranch,
					NonGit:     r.NonGit,
					SubRepos:   slices.Clone(r.SubRepos),
				})
			}
			return repos, nil
		}
	}
	return nil, nil
}

func (h *resident) forwardBotApproval(ctx context.Context, botID, itemID, hookApprovalID string, allow bool) bool {
	h.transition.Lock()
	client := h.workspaceClient
	h.transition.Unlock()
	if client == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := json.Marshal(botApprovalForwardPayload{
		BotID:          botID,
		ItemID:         itemID,
		HookApprovalID: hookApprovalID,
		Allow:          allow,
	})
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://workspace/internal/bots/resolve-approval", bytes.NewReader(data))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var out struct {
		Resolved bool `json:"resolved"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil {
		return false
	}
	return out.Resolved
}

func (h *resident) resolveBotApproval(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BotID  string `json:"bot_id"`
		ItemID string `json:"item_id"`
		Allow  bool   `json:"allow"`
	}
	if err := decodeJSON(w, r, &body); err != nil || strings.TrimSpace(body.ItemID) == "" {
		writeJSONError(w, http.StatusBadRequest, "item_id is required")
		return
	}
	if h.botsMgr != nil {
		h.botsMgr.SyncWorkspace()
	}
	resolved := false
	if h.botsHub != nil {
		resolved = h.botsHub.resolveApproval(strings.TrimSpace(body.ItemID), body.Allow)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"resolved": resolved})
}

func (l *DesktopLease) Close() {
	// Closing an idle HTTP stream first sends a FIN that can block exit
	// or race the peer's reply against the closing socket.
	l.session.Close()
	l.storage.CloseIdleConnections()
	l.server.Close()
}

func (l *DesktopLease) Done() <-chan struct{} { return l.session.CloseChan() }

func (h *resident) requestStop(w http.ResponseWriter, r *http.Request) {
	h.transition.Lock()
	defer h.transition.Unlock()
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	// Only replace the managed instance the desktop actually inspected.
	if r.URL.Path == "/upgrade" && (!h.managed || h.opts.Version != r.URL.Query().Get("from")) {
		http.Error(w, "Cove service changed or is managed externally", http.StatusConflict)
		return
	}
	// Explicit update confirmation may cancel active runs once the desktop has
	// already detached, but never while a desktop session is still attached.
	force := r.URL.Path == "/upgrade" && r.URL.Query().Get("force") == "1"
	if h.closed || h.session != nil || (!force && len(h.runs.active) > 0) {
		http.Error(w, "close the desktop and finish running turns before stopping Cove", http.StatusConflict)
		return
	}
	h.closed = true
	h.runs.closed = true
	// Close stopRequested before flushing 204 so callers observe the signal as
	// soon as the response arrives. Holding h.transition blocks resident.close()
	// from closing the HTTP listener until the response is flushed.
	close(h.stopRequested)
	w.WriteHeader(http.StatusNoContent)
	_ = http.NewResponseController(w).Flush()
}

func (c *DesktopClient) stop(ctx context.Context) error {
	resp, err := c.request(ctx, http.MethodPost, "/stop", nil)
	return checkDesktopResponse(resp, err)
}

// newResidentBotExecutor bridges bots.Manager automations, look-around checks,
// and live inbound connectors (Webhook / Telegram / Feishu) to the local CLI runner.
func newResidentBotExecutor(runner agent.Runner, mgr *bots.Manager) bots.AgentExecutor {
	return bots.NewUnattendedExecutor(bots.UnattendedExecutorConfig{
		Runner:      runner,
		Manager:     mgr,
		ThreadID:    func(b *bots.Bot) string { return "bot-resident-" + b.ID },
		GoalTUIOnly: func() string { return i18n.T("en", "goal.tuiOnly") },
	})
}
