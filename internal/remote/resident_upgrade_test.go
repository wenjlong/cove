package remote

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/harnessfixture"
)

func TestCoreUpgradePolicy(t *testing.T) {
	for _, tc := range []struct {
		version, desktop string
		manual, want     bool
	}{
		{"v1.0.0", "v1.1.0", false, true},
		{"v1.0.0", "v1.1.0", true, false},
		{"v1.1.0", "v1.0.0", false, false},
		{"v1.1.0", "v1.1.0", false, false},
		{"dev", "v1.1.0", false, false},
		{"v1.1.0", "dev", false, false},
	} {
		info := SyncStatus{ServiceVersion: tc.version, DesktopManaged: !tc.manual}
		if info.shouldUpgrade(tc.desktop) != tc.want {
			t.Errorf("unexpected upgrade decision for %+v", tc)
		}
	}
}

func TestCoreRejectsUnknownWorkspaceProtocol(t *testing.T) {
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(desktopProtocolHeader, desktopProtocolVersion)
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		writeJSON(w, 200, SyncStatus{WorkspaceProtocol: 99, ServiceVersion: "v2.0.0", DesktopManaged: true})
	}))
	defer srv.Close()
	c := NewDesktopClient(shortPreferences(t), "")
	c.http = srv.Client()
	c.http.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}
	if _, err := c.Attach(t.Context(), "dev"); !errors.Is(err, errDesktopProtocol) || writes.Load() != 0 {
		t.Fatalf("protocol mismatch: %v, %d writes", err, writes.Load())
	}
}

func TestOnlyIdleManagedCoreAcceptsUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, manual := range []bool{false, true} {
		path := shortPreferences(t)
		auth, _ := NewAuthStore("")
		client := NewDesktopClient(path, "")
		lock, err := acquireService(client.root)
		if err != nil {
			t.Fatal(err)
		}
		host, err := startResident(core.Options{Harnesses: harnessfixture.NewRegistry(), PrefsPath: path, Version: "v1.0.0"}, auth, &approvalRunner{}, lock, startup{manual: manual, addr: "127.0.0.1:0"})
		if err != nil {
			t.Fatal(err)
		}
		defer host.close()
		st, err := client.Sync(ctx, nil)
		if err != nil || st.ServiceVersion != "v1.0.0" || st.DesktopManaged == manual || st.WorkspaceProtocol != workspaceProtocol {
			t.Fatalf("status: %+v %v", st, err)
		}
		lease, err := client.Attach(ctx, "dev")
		if err != nil {
			t.Fatal(err)
		}
		check := func(version string, want bool) {
			t.Helper()
			ok, err := client.requestUpgrade(ctx, version)
			if err != nil || ok != want {
				t.Fatalf("manual=%t, version=%s: got %t, %v", manual, version, ok, err)
			}
		}
		check("v1.0.0", false)
		lease.Close()
		select {
		case <-host.detached():
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		check("v0.9.0", false)
		check("v1.0.0", !manual)
		if !manual && client.ping(ctx) == nil {
			t.Fatal("retiring core still advertises readiness")
		}
	}
}

func TestRestartReusesConcurrentReplacement(t *testing.T) {
	path := shortPreferences(t)
	auth, _ := NewAuthStore("")
	host, err := newResident(core.Options{PrefsPath: path, Version: "v1.1.0"}, auth, &approvalRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	client := NewDesktopClient(path, "")
	if err := client.restart(ctx); err != nil {
		t.Fatalf("another client already started a healthy replacement: %v", err)
	}
}

func TestPrepareUpdateWaitsForManagedService(t *testing.T) {
	path := shortPreferences(t)
	t.Setenv("COVE_PREFS_PATH", path)
	client := NewDesktopClient(path, "")
	lock, err := acquireService(client.root)
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := NewAuthStore("")
	host, err := startResident(core.Options{Harnesses: harnessfixture.NewRegistry(), PrefsPath: path, Version: "v1.0.0"}, auth, &approvalRunner{}, lock, startup{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-host.stopRequested:
		case <-ctx.Done():
		}
		host.close()
	}()
	defer func() { cancel(); <-done }()
	lease, err := client.Attach(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	prepare := func() error { return RunServeCLI([]string{"--prepare-update"}, "v1.1.0") }
	if err := prepare(); err == nil {
		t.Fatal("stopped attached service")
	}
	lease.Close()
	select {
	case <-host.detached():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := prepare(); err != nil {
		t.Fatal(err)
	}
	released, err := acquireService(client.root)
	if err != nil {
		t.Fatal("returned before service released lock", err)
	}
	released.Close()
	if err := prepare(); err != nil {
		t.Fatal("absent service blocked update", err)
	}
}

func TestPrepareUpdateWaitsForDetachingDesktop(t *testing.T) {
	path := shortPreferences(t)
	t.Setenv("COVE_PREFS_PATH", path)
	client := NewDesktopClient(path, "")
	lock, err := acquireService(client.root)
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := NewAuthStore("")
	host, err := startResident(core.Options{Harnesses: harnessfixture.NewRegistry(), PrefsPath: path, Version: "v1.0.0"}, auth, &approvalRunner{}, lock, startup{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-host.stopRequested:
		case <-ctx.Done():
		}
		host.close()
	}()
	defer func() { cancel(); <-done }()

	lease, err := client.Attach(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	// Close the desktop lease shortly after prepareUpdate starts to reproduce
	// the race where OLD_PID exits before the resident's detach goroutine clears h.session.
	go func() {
		time.Sleep(150 * time.Millisecond)
		lease.Close()
	}()
	if err := RunServeCLI([]string{"--prepare-update"}, "v1.1.0"); err != nil {
		t.Fatalf("prepare-update failed during desktop detach race: %v", err)
	}
	released, err := acquireService(client.root)
	if err != nil {
		t.Fatalf("service lock still held after prepare-update: %v", err)
	}
	released.Close()
}

func TestPrepareUpdateActiveRunsAndStopRuns(t *testing.T) {
	path := shortPreferences(t)
	t.Setenv("COVE_PREFS_PATH", path)
	client := NewDesktopClient(path, "")
	lock, err := acquireService(client.root)
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := NewAuthStore("")
	runner := &approvalRunner{ready: make(chan struct{})}
	host, err := startResident(core.Options{Harnesses: harnessfixture.NewRegistry(), PrefsPath: path, Version: "v1.0.0"}, auth, runner, lock, startup{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-host.stopRequested:
		case <-ctx.Done():
		}
		host.close()
	}()
	defer func() { cancel(); <-done }()

	runID := NewDesktopRunID()
	if err := client.Start(ctx, runID, DesktopRunRequest{
		RunRequest: agent.RunRequest{
			Provider:     agent.ProviderCodex,
			ThreadID:     "thread-busy",
			WorktreePath: t.TempDir(),
			Prompt:       "synthetic busy task",
		},
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-runner.ready:
	case <-ctx.Done():
		t.Fatal("active run did not start")
	}

	st, err := client.Sync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveRuns != 1 || st.Attached {
		t.Fatalf("SyncStatus = %+v, want ActiveRuns=1 Attached=false", st)
	}

	// Without --stop-runs, prepare-update must refuse to stop the busy service.
	if err := RunServeCLI([]string{"--prepare-update"}, "v1.1.0"); err == nil {
		t.Fatal("prepare-update stopped service with active runs without --stop-runs")
	}
	if err := client.ping(ctx); err != nil {
		t.Fatalf("busy service should remain healthy after rejected prepare-update: %v", err)
	}

	// With --stop-runs, prepare-update cancels active runs and stops the service cleanly.
	if err := RunServeCLI([]string{"--prepare-update", "--stop-runs"}, "v1.1.0"); err != nil {
		t.Fatalf("prepare-update --stop-runs failed: %v", err)
	}
	released, err := acquireService(client.root)
	if err != nil {
		t.Fatalf("service lock still held after --stop-runs: %v", err)
	}
	released.Close()
}
