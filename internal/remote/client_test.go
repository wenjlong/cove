package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harnessfixture"
)

func TestWorkspaceClient(t *testing.T) {
	ctx := context.Background()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /h/demo/api/v1/pair", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		if decodeJSON(w, r, &in) != nil || in["code"] != "TESTCODE" || in["client_id"] == "" || r.Header.Get("Authorization") != "" {
			t.Error("invalid pairing")
		}
		fmt.Fprint(w, `{"token":"synthetic","host":{"name":"Demo"}}`)
	})
	mux.HandleFunc("GET /h/demo/api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("since") != "12" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("invalid subscription")
		}
		fmt.Fprint(w, ": connected\n\nevent: message.delta\ndata: {}\n\nevent: resync_required\ndata: {}\n\n")
	})
	mux.HandleFunc("GET /h/demo/api/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/unexpected", 302)
	})
	mux.HandleFunc("GET /unexpected", func(w http.ResponseWriter, r *http.Request) { t.Error("followed redirect") })
	mux.HandleFunc("GET /h/demo/api/v1/threads/test", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "", 401) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	h, err := PairHost(ctx, srv.URL+"/h/demo/", "TESTCODE", "Desktop")
	if err != nil || h.Name != "Demo" {
		t.Fatal(h.Name, err)
	}
	path := filepath.Join(t.TempDir(), "hosts.json")
	if err = SaveHosts(path, []Host{h}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("host credentials must stay private", err)
	}
	hosts, err := LoadHosts(path)
	if err != nil || len(hosts) != 1 || hosts[0] != h {
		t.Fatal("host round trip", err)
	}
	var events []string
	err = h.Watch(ctx, 12, func(kind string) { events = append(events, kind) })
	if err == nil || fmt.Sprint(events) != "[message.delta resync_required]" {
		t.Fatal(events, err)
	}
	if _, err = h.Snapshot(ctx); err == nil {
		t.Fatal("accepted redirect")
	}
	if _, err = h.Thread(ctx, "test"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestWorkspaceClientWithResidentWorktree(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	repoDir := filepath.Join(dir, "sample")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--bare", origin)
	git("init", "-b", "main", repoDir)
	git("-C", repoDir, "config", "user.name", "Synthetic")
	git("-C", repoDir, "config", "user.email", "synthetic@example.test")
	git("-C", repoDir, "commit", "--allow-empty", "-m", "Initial")
	git("-C", repoDir, "remote", "add", "origin", origin)
	git("-C", repoDir, "push", "-u", "origin", "main")

	path := shortPreferences(t)
	prefs := config.DefaultPreferences()
	prefs.WorktreeRoot, prefs.RunSetupScript = filepath.Join(dir, "worktrees"), false
	if err := config.Save(path, prefs); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	runner := &approvalRunner{ready: make(chan struct{})}
	svc, err := newResident(core.Options{PrefsPath: path, HostName: "Synthetic"}, auth, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.close()
	info, err := svc.client.Sync(ctx, &SyncSettings{Enabled: true, Pair: true})
	if err != nil {
		t.Fatal(err)
	}
	h, err := PairHost(ctx, "http://"+info.Addr, info.PairCode, "Test desktop")
	if err != nil {
		t.Fatal(err)
	}
	repo, err := h.RegisterRepo(ctx, repoDir)
	if err != nil || repo.ID == "" {
		t.Fatal("register", repo, err)
	}
	_, _, events, unsub := svc.engine.Bus().Subscribe(0)
	defer unsub()
	wait := func(kind string) {
		t.Helper()
		for {
			select {
			case ev := <-events:
				if ev.Kind == kind {
					return
				}
			case <-ctx.Done():
				t.Fatal("missing", kind)
			}
		}
	}
	th, err := h.CreateThread(ctx, core.CreateThreadInput{WorkspaceMode: "worktree", RepoName: repo.ID, BaseBranch: "main", Provider: "codex", Prompt: "Sample change"})
	if err != nil || th.Workspace != "worktree" || th.Branch == "main" || filepath.Dir(filepath.Dir(th.WorktreePath)) != prefs.WorktreeRoot {
		t.Fatalf("unexpected worktree: %+v %v", th, err)
	}
	wait("approval.requested")
	snap, err := h.Snapshot(ctx)
	if err != nil || len(snap.Approvals) != 1 || snap.Approvals[0].ThreadID != th.ID {
		t.Fatal("approval", snap.Approvals, err)
	}
	if err := h.Decide(ctx, snap.Approvals[0].ID, "approved"); err != nil {
		t.Fatal(err)
	}
	wait("thread.finished")
	got, err := h.Thread(ctx, th.ID)
	if err != nil || runner.starts.Load() != 1 || len(got.Messages) < 2 || got.Messages[len(got.Messages)-1].Text != "before approval after approval" {
		t.Fatal("run", got.Messages, err)
	}
	if err := os.WriteFile(filepath.Join(th.WorktreePath, "sample.txt"), []byte("sample\n"), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := h.Diffs(ctx, th.ID)
	if err != nil || len(files) != 1 || files[0].Path != "sample.txt" || len(files[0].Lines) == 0 || files[0].Lines[0].Kind != "addition" {
		t.Fatal("diff", files, err)
	}
	if err := h.CommitAndPush(ctx, th.ID, "Sample commit"); err != nil {
		t.Fatal(err)
	}
	if git("-C", origin, "show", th.Branch+":sample.txt") != "sample" || git("-C", repoDir, "status", "--porcelain") != "" {
		t.Fatal("expected only the worktree branch to change")
	}
}

func TestWorkspaceClientFirstSubscription(t *testing.T) {
	// The host does not replay events from sequence zero. A change made
	// between the first snapshot and subscription needs a fresh snapshot.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, ": connected\n\n")
	}))
	defer srv.Close()
	var events []string
	h := Host{URL: srv.URL}
	_ = h.Watch(t.Context(), 0, func(kind string) { events = append(events, kind) })
	if len(events) != 1 || events[0] != "resync_required" {
		t.Fatalf("expected a single resync upon subscription, got %v", events)
	}
}

func TestWorkspaceClientWrites(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/threads", func(w http.ResponseWriter, r *http.Request) {
		var in core.CreateThreadInput
		if decodeJSON(w, r, &in) != nil || in.WorkspaceMode != "worktree" || in.RepoName != "repo" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("wrong target")
		}
		fmt.Fprint(w, `{"id":"test"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	host := Host{URL: srv.URL, Token: "synthetic"}
	th, err := host.CreateThread(context.Background(), core.CreateThreadInput{RepoName: "repo", WorkspaceMode: "worktree"})
	if err != nil || th.ID != "test" {
		t.Fatal(th, err)
	}
}

func TestWorkspaceClientWithHeadlessHost(t *testing.T) {
	dir := t.TempDir()
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(), PrefsPath: filepath.Join(dir, "prefs.json"), HostName: "Example", HookPort: "0", Runner: stubRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	auth, err := NewAuthStore(filepath.Join(dir, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewServer(eng, auth))
	defer srv.Close()
	ctx := context.Background()
	host, err := PairHost(ctx, srv.URL, auth.CreatePairingCode(0), "Example desktop")
	if err != nil {
		t.Fatal(err)
	}
	th, err := host.CreateThread(ctx, core.CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if err := host.Send(ctx, th.ID, core.SendMessageInput{Text: "Example prompt"}); err != nil {
		t.Fatal(err)
	}
	got, err := host.Thread(ctx, th.ID)
	if err != nil || !got.CanManageQueue || len(got.Messages) == 0 || got.Messages[0].Text != "Example prompt" {
		t.Fatalf("unexpected thread %v %v", got, err)
	}
	renewed, err := PairHost(ctx, srv.URL, auth.CreatePairingCode(0), "Example desktop", host)
	if err != nil || renewed.ClientID != host.ClientID {
		t.Fatal("could not renew device", err)
	}
	if _, err = host.Snapshot(ctx); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("previous token still active", err)
	}
	snap, err := renewed.Snapshot(ctx)
	if err != nil || len(snap.Threads) != 1 || snap.Threads[0].ID != th.ID {
		t.Fatal("missing thread", err)
	}
}
