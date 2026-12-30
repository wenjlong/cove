package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harnessfixture"
	"cove/internal/pty"
)

// syntheticPTY is an in-memory pty.Session for deterministic terminal tests
// without spawning real OS shells.
type syntheticPTY struct {
	mu      sync.Mutex
	inBuf   bytes.Buffer
	outR    *io.PipeReader
	outW    *io.PipeWriter
	cols    int
	rows    int
	exited  chan struct{}
	code    int
	closed  bool
	onInput func([]byte)
}

func newSyntheticPTY(cols, rows int) *syntheticPTY {
	r, w := io.Pipe()
	return &syntheticPTY{
		outR:   r,
		outW:   w,
		cols:   cols,
		rows:   rows,
		exited: make(chan struct{}),
	}
}

func (s *syntheticPTY) Read(p []byte) (int, error) { return s.outR.Read(p) }
func (s *syntheticPTY) Write(p []byte) (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, pty.ErrClosed
	}
	s.inBuf.Write(p)
	cb := s.onInput
	s.mu.Unlock()
	if cb != nil {
		cb(bytes.Clone(p))
	}
	return len(p), nil
}
func (s *syntheticPTY) Resize(cols, rows, _, _ int) error {
	s.mu.Lock()
	s.cols, s.rows = cols, rows
	s.mu.Unlock()
	return nil
}
func (s *syntheticPTY) Emit(text string) {
	_, _ = s.outW.Write([]byte(text))
}
func (s *syntheticPTY) Kill() error { return s.Close() }
func (s *syntheticPTY) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.exited)
	}
	s.mu.Unlock()
	_ = s.outW.Close()
	return s.outR.Close()
}
func (s *syntheticPTY) Exited() <-chan struct{} { return s.exited }
func (s *syntheticPTY) ExitCode() int           { return s.code }
func (s *syntheticPTY) InputString() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inBuf.String()
}
func (s *syntheticPTY) Size() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols, s.rows
}

func TestRemoteTerminalWSControlReconnectAndScopes(t *testing.T) {
	dir := t.TempDir()
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath: filepath.Join(dir, "prefs.json"),
		HostName:  "Work Mac",
		Version:   "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	auth, err := NewAuthStore(filepath.Join(dir, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(eng, auth)
	var synth *syntheticPTY
	srv.Terminals().Spawn = func(opts pty.Options) (pty.Session, error) {
		synth = newSyntheticPTY(opts.Cols, opts.Rows)
		synth.onInput = func(b []byte) {
			synth.Emit("echo:" + string(b))
		}
		return synth, nil
	}

	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()

	// 1. Pair workspace-only desktop client -> terminal creation must be 403 ScopeError.
	wsCode := auth.CreatePairingCode(0)
	clientA, err := PairHost(ctx, ts.URL, wsCode, "MacBook A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clientA.CreateTerminal(ctx, TerminalCreateInput{Cols: 90, Rows: 30}); err == nil {
		t.Fatal("expected terminal scope error for workspace-only device")
	} else {
		var se *ScopeError
		if !errors.As(err, &se) || se.RequiredScope != ScopeTerminal {
			t.Fatalf("expected ScopeError(terminal), got %v", err)
		}
	}

	// 2. Pair admin+terminal desktop client and grant terminal scope to clientA.
	adminCode := auth.CreatePairingCodeWithScopes(0, []string{ScopeWorkspace, ScopeTerminal, ScopeAdmin})
	clientB, err := PairHost(ctx, ts.URL, adminCode, "MacBook B")
	if err != nil {
		t.Fatal(err)
	}
	meA, err := clientA.AuthMe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.UpdateDeviceScopes(ctx, meA.Device.ID, []string{ScopeWorkspace, ScopeTerminal}); err != nil {
		t.Fatal(err)
	}

	// 3. ClientA creates terminal and attaches -> becomes controller.
	info, err := clientA.CreateTerminal(ctx, TerminalCreateInput{Cols: 90, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	stateACh := make(chan TerminalControlState, 8)
	connA, err := clientA.DialTerminal(ctx, info.ID, func(st TerminalControlState) {
		select {
		case stateACh <- st:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer connA.Close()

	// Wait for hello state confirming clientA is controller.
	deadline := time.After(3 * time.Second)
	for !connA.State().IsController {
		select {
		case <-stateACh:
		case <-deadline:
			t.Fatalf("clientA never became controller: %+v", connA.State())
		}
	}

	if _, err := connA.Write([]byte("ls\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := connA.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "echo:ls\n") {
		t.Fatalf("expected echoed output, got %q err=%v", string(buf[:n]), err)
	}
	if err := connA.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	// Wait briefly for resize frame to reach synthetic PTY.
	for i := 0; i < 40; i++ {
		c, r := synth.Size()
		if c == 120 && r == 40 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if c, r := synth.Size(); c != 120 || r != 40 {
		t.Fatalf("expected resize 120x40, got %dx%d", c, r)
	}

	// 4. ClientB attaches to same terminal -> receives scrollback replay and starts as viewer!
	stateBCh := make(chan TerminalControlState, 8)
	connB, err := clientB.DialTerminal(ctx, info.ID, func(st TerminalControlState) {
		select {
		case stateBCh <- st:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer connB.Close()

	bufB := make([]byte, 128)
	nB, err := connB.Read(bufB)
	if err != nil || !strings.Contains(string(bufB[:nB]), "echo:ls\n") {
		t.Fatalf("expected scrollback replay to clientB, got %q err=%v", string(bufB[:nB]), err)
	}
	if connB.State().IsController {
		t.Fatal("clientB should initially be read-only viewer while clientA holds control")
	}

	// Non-controller write must be ignored by PTY.
	beforeInput := synth.InputString()
	_, _ = connB.Write([]byte("blocked"))
	time.Sleep(80 * time.Millisecond)
	if synth.InputString() != beforeInput {
		t.Fatalf("viewer write should be blocked, input changed to %q", synth.InputString())
	}

	// 5. ClientB takes control -> becomes controller, clientA loses control.
	if err := connB.TakeControl(); err != nil {
		t.Fatal(err)
	}
	deadline = time.After(3 * time.Second)
	for !connB.State().IsController {
		select {
		case <-stateBCh:
		case <-deadline:
			t.Fatalf("clientB failed to take control: %+v", connB.State())
		}
	}
	if _, err := connB.Write([]byte("pwd\n")); err != nil {
		t.Fatal(err)
	}
	nB, err = connB.Read(bufB)
	if err != nil || !strings.Contains(string(bufB[:nB]), "echo:pwd\n") {
		t.Fatalf("expected clientB input echoed after taking control, got %q err=%v", string(bufB[:nB]), err)
	}

	_ = clientB.CloseTerminal(ctx, info.ID)
}

func TestRemoteThreadSoftControlAndExtendedAPIs(t *testing.T) {
	dir := t.TempDir()
	workDir := filepath.Join(dir, "repo-a")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("hello cove\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath: filepath.Join(dir, "prefs.json"),
		HostName:  "Studio",
		Version:   "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	auth, err := NewAuthStore(filepath.Join(dir, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(eng, auth)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()

	clientA, err := PairHost(ctx, ts.URL, auth.CreatePairingCodeWithScopes(0, []string{ScopeWorkspace, ScopeAdmin}), "Desktop A")
	if err != nil {
		t.Fatal(err)
	}
	clientB, err := PairHost(ctx, ts.URL, auth.CreatePairingCode(0), "Desktop B")
	if err != nil {
		t.Fatal(err)
	}

	// Directory listing + repo registration.
	listing, err := clientA.ListDirectory(ctx, dir)
	if err != nil || len(listing.Entries) == 0 {
		t.Fatalf("expected directory entries, got %+v err=%v", listing, err)
	}
	repo, err := clientA.RegisterRepo(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := clientA.CreateThread(ctx, core.CreateThreadInput{
		RepoName:      repo.ID,
		WorkspaceMode: "main",
		Provider:      "codex",
	})
	if err != nil {
		t.Fatal(err)
	}

	// File listing, read, write, and path traversal block.
	entries, err := clientA.ListThreadFiles(ctx, th.ID, "")
	if err != nil || len(entries) != 1 || entries[0].Name != "README.md" {
		t.Fatalf("unexpected files: %+v err=%v", entries, err)
	}
	fc, err := clientA.ReadThreadFile(ctx, th.ID, "README.md")
	if err != nil || fc.Content != "hello cove\n" {
		t.Fatalf("unexpected file content: %+v err=%v", fc, err)
	}
	if err := clientA.WriteThreadFile(ctx, th.ID, "notes/test.txt", "updated", false); err != nil {
		t.Fatal(err)
	}
	if _, err := clientA.ReadThreadFile(ctx, th.ID, "../prefs.json"); err == nil {
		t.Fatal("expected traversal path read to be rejected")
	}

	// Multi-client soft thread control conflict: clientA acquired control via WriteThreadFile above.
	if err := clientB.WriteThreadFile(ctx, th.ID, "notes/test.txt", "conflict", false); err == nil {
		t.Fatal("expected ControlConflictError for clientB soft write")
	} else {
		var ce *ControlConflictError
		if !errors.As(err, &ce) || ce.Controller.DeviceName != "Desktop A" {
			t.Fatalf("expected ControlConflictError owned by Desktop A, got %v", err)
		}
	}
	// After taking control, clientB succeeds.
	if _, err := clientB.TakeThreadControl(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	if err := clientB.WriteThreadFile(ctx, th.ID, "notes/test.txt", "taken", false); err != nil {
		t.Fatalf("expected clientB write after TakeThreadControl to succeed, got %v", err)
	}

	// Review notes CRUD.
	notes, err := clientA.UpsertReviewNote(ctx, th.ID, config.SavedReviewNote{
		Text: "Please check edge case",
		Anchor: config.SavedReviewAnchor{
			Path:  "README.md",
			Start: 1,
			End:   1,
		},
	})
	if err != nil || len(notes) != 1 {
		t.Fatalf("expected 1 review note, got %+v err=%v", notes, err)
	}
	notes, err = clientA.DeleteReviewNote(ctx, th.ID, notes[0].ID)
	if err != nil || len(notes) != 0 {
		t.Fatalf("expected 0 review notes after delete, got %+v err=%v", notes, err)
	}

	// Thread metadata updates (pin + custom title).
	title := "Renamed Remote Session"
	pinned := true
	updated, err := clientA.UpdateThread(ctx, th.ID, core.UpdateThreadInput{
		CustomTitle: &title,
		Pinned:      &pinned,
	})
	if err != nil || updated.Title != title || !updated.Pinned {
		t.Fatalf("unexpected updated thread: %+v err=%v", updated, err)
	}

	// Host settings: admin succeeds, non-admin gets 403 ScopeError.
	root := "/tmp/cove-wt"
	if _, err := clientB.UpdateHostSettings(ctx, core.HostSettingsUpdate{WorktreeRoot: &root}); err == nil {
		t.Fatal("expected admin ScopeError for clientB")
	} else {
		var se *ScopeError
		if !errors.As(err, &se) || se.RequiredScope != ScopeAdmin {
			t.Fatalf("expected ScopeError(admin), got %v", err)
		}
	}
	hs, err := clientA.UpdateHostSettings(ctx, core.HostSettingsUpdate{WorktreeRoot: &root})
	if err != nil || hs.WorktreeRoot != root {
		t.Fatalf("unexpected host settings: %+v err=%v", hs, err)
	}

	// Repo removal.
	if err := clientA.RemoveRepo(ctx, repo.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteSecurityGitBlockCrossDeviceRevokeAndScopeKick(t *testing.T) {
	dir := t.TempDir()
	workDir := filepath.Join(dir, "repo-sec")
	if err := os.MkdirAll(filepath.Join(workDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".git", "config"), []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath: filepath.Join(dir, "prefs.json"),
		HostName:  "SecHost",
		Version:   "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	auth, err := NewAuthStore(filepath.Join(dir, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(eng, auth)
	srv.Terminals().Spawn = func(opts pty.Options) (pty.Session, error) {
		return newSyntheticPTY(opts.Cols, opts.Rows), nil
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()

	admin, err := PairHost(ctx, ts.URL, auth.CreatePairingCodeWithScopes(0, []string{ScopeWorkspace, ScopeTerminal, ScopeAdmin}), "Admin Mac")
	if err != nil {
		t.Fatal(err)
	}
	user, err := PairHost(ctx, ts.URL, auth.CreatePairingCodeWithScopes(0, []string{ScopeWorkspace, ScopeTerminal}), "User Mac")
	if err != nil {
		t.Fatal(err)
	}
	adminMe, err := admin.AuthMe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	userMe, err := user.AuthMe(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Non-admin device cannot revoke another device.
	if err := user.RevokeDevice(ctx, adminMe.Device.ID); err == nil {
		t.Fatal("expected non-admin cross-device revocation to fail")
	} else {
		var se *ScopeError
		if !errors.As(err, &se) || se.RequiredScope != ScopeAdmin {
			t.Fatalf("expected ScopeError(admin), got %v", err)
		}
	}

	// 2. .git/config and .git/hooks read/write must be blocked.
	repo, err := admin.RegisterRepo(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := admin.CreateThread(ctx, core.CreateThreadInput{
		RepoName:      repo.ID,
		WorkspaceMode: "main",
		Provider:      "codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := user.ReadThreadFile(ctx, th.ID, ".git/config"); err == nil {
		t.Fatal("expected .git/config read to be rejected")
	}
	if err := user.WriteThreadFile(ctx, th.ID, ".git/hooks/post-checkout", "#!/bin/sh\necho pwn\n", true); err == nil {
		t.Fatal("expected .git/hooks write to be rejected")
	}

	// 3. Removing terminal scope immediately kicks an open terminal WS subscriber.
	termInfo, err := user.CreateTerminal(ctx, TerminalCreateInput{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	reconnecting := make(chan struct{}, 4)
	conn, err := user.DialTerminal(ctx, termInfo.ID, func(st TerminalControlState) {
		if st.Reconnecting || !st.Connected {
			select {
			case reconnecting <- struct{}{}:
			default:
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Exercise concurrent Write + Resize under the new writeMu.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = conn.Write([]byte("x"))
		}()
		go func(n int) {
			defer wg.Done()
			_ = conn.Resize(80+n, 24+n)
		}(i)
	}
	wg.Wait()

	// Admin strips terminal scope from user -> server must kick user's live WS immediately.
	if _, err := admin.UpdateDeviceScopes(ctx, userMe.Device.ID, []string{ScopeWorkspace}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reconnecting:
	case <-time.After(3 * time.Second):
		t.Fatal("expected open terminal WS to be kicked immediately after removing terminal scope")
	}
}
