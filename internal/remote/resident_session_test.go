package remote

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harnessfixture"
)

// Simulate a core that stopped accepting writes just after the final save.
type stalledDesktopConn struct {
	net.Conn
	stalled   *atomic.Bool
	attempted chan struct{}
	resume    chan struct{}
}

func (c *stalledDesktopConn) Write(data []byte) (int, error) {
	if c.stalled.Load() {
		select {
		case c.attempted <- struct{}{}:
		default:
		}
		<-c.resume
	}
	return c.Conn.Write(data)
}

func TestResidentDisconnectAfterLastSave(t *testing.T) {
	path := shortPreferences(t)
	auth, _ := NewAuthStore("")
	h, err := newResident(core.Options{PrefsPath: path}, auth, stubRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	c := NewDesktopClient(path, "")
	defer c.http.CloseIdleConnections()
	transport := c.http.Transport.(*http.Transport)
	dial := transport.DialContext
	var stalled atomic.Bool
	attempted, resume := make(chan struct{}, 1), make(chan struct{})
	defer close(resume)
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &stalledDesktopConn{conn, &stalled, attempted, resume}, nil
	}
	lease, err := c.Attach(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	prefs := config.DefaultPreferences()
	prefs.WorkspaceName = "last saved workspace"
	if err := lease.Save(config.WorkspaceUpdate{Index: prefs}); err != nil {
		t.Fatal(err)
	}
	stalled.Store(true)
	done := make(chan struct{})
	go func() { lease.Close(); close(done) }()
	select {
	case <-attempted:
		t.Fatal("desktop close waited for another write after the acknowledged save")
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("desktop close stalled")
	}
	select {
	case <-h.detached():
	case <-time.After(3 * time.Second):
		t.Fatal("workspace was not released")
	}
	saved, err := config.Load(path)
	if err != nil || saved.WorkspaceName != prefs.WorkspaceName {
		t.Fatalf("final save was lost: %q %v", saved.WorkspaceName, err)
	}
}

func TestResidentConcurrentAttach(t *testing.T) {
	path := shortPreferences(t)
	auth, _ := NewAuthStore("")
	h, err := newResident(core.Options{PrefsPath: path}, auth, stubRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const clients = 8
	start := make(chan struct{})
	type result struct {
		lease *DesktopLease
		err   error
	}
	results := make(chan result, clients)
	for range clients {
		c := NewDesktopClient(path, "")
		defer c.http.CloseIdleConnections()
		go func() {
			<-start
			l, err := c.Attach(ctx, "dev")
			results <- result{l, err}
		}()
	}
	close(start)
	var owner *DesktopLease
	for range clients {
		got := <-results
		if got.err != nil {
			if !strings.Contains(got.err.Error(), "workspace is already attached") {
				t.Errorf("unexpected rejection: %v", got.err)
			}
			continue
		}
		defer got.lease.Close()
		if owner != nil {
			t.Error("admitted a second workspace writer")
		}
		owner = got.lease
	}
	if owner == nil {
		t.Fatal("no writer admitted")
	}
	if _, err := owner.Load(); err != nil {
		t.Fatal(err)
	}
	owner.Close()
	select {
	case <-h.detached():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	next, err := h.client.Attach(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err := owner.Save(config.WorkspaceUpdate{Index: config.DefaultPreferences()}); err == nil {
		t.Fatal("closed writer persisted state after handoff")
	}
}

func TestResidentMobileEventStreamAcrossHandoff(t *testing.T) {
	auth, _ := NewAuthStore("")
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	h, err := newResident(core.Options{PrefsPath: shortPreferences(t)}, auth, stubRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	connect := func(lastID string) *bufio.Scanner {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Last-Event-ID", lastID)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		stream := bufio.NewScanner(resp.Body)
		if resp.StatusCode != http.StatusOK || !stream.Scan() || stream.Text() != ": connected" {
			t.Fatalf("connect: %d %q %v", resp.StatusCode, stream.Text(), stream.Err())
		}
		return stream
	}
	expect := func(stream *bufio.Scanner, kind string) {
		t.Helper()
		for stream.Scan() {
			line := stream.Text()
			if strings.HasPrefix(line, "event: ") {
				if line != "event: "+kind {
					t.Fatalf("expected %s, got %s", kind, line)
				}
				return
			}
		}
		t.Fatalf("missing %s: %v", kind, stream.Err())
	}
	headless := connect("")
	event := h.engine.Bus().Publish("thread.status", nil)
	expect(headless, "thread.status")
	lease, err := h.client.Attach(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	for headless.Scan() {
	}
	if ctx.Err() != nil {
		t.Fatal("headless stream did not terminate on attach")
	}
	desktop, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistryWithRunner(stubRunner{}), HookPort: "0"})
	if err != nil {
		t.Fatal(err)
	}
	defer desktop.Close()
	lease.Serve(desktop)
	attached := connect(strconv.FormatUint(event.Seq, 10))
	expect(attached, "resync_required")
	event = desktop.Bus().Publish("message.delta", nil)
	expect(attached, "message.delta")
	lease.Close()
	select {
	case <-h.detached():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for attached.Scan() {
	}
	if ctx.Err() != nil {
		t.Fatal("desktop stream did not terminate on detach")
	}
	restored := connect(strconv.FormatUint(event.Seq, 10))
	expect(restored, "resync_required")
	h.engine.Bus().Publish("thread.finished", nil)
	expect(restored, "thread.finished")
}

type sleepRunner struct {
	stubRunner
	enabled atomic.Bool
}

func (r *sleepRunner) SetPreventSleep(on bool) { r.enabled.Store(on) }

func TestResidentPreventSleepSetting(t *testing.T) {
	path := shortPreferences(t)
	auth, _ := NewAuthStore("")
	runner := &sleepRunner{}
	h, err := newResident(core.Options{PrefsPath: path}, auth, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	lease, err := h.client.Attach(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	prefs := config.DefaultPreferences()
	for _, enabled := range []bool{true, false} {
		prefs.PreventSleep = enabled
		if err := lease.Save(config.WorkspaceUpdate{Index: prefs}); err != nil {
			t.Fatal(err)
		}
		if runner.enabled.Load() != enabled {
			t.Fatalf("resident runner did not apply prevent sleep=%v", enabled)
		}
	}
}
