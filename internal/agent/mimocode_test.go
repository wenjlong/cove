package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"cove/internal/agent/lifecycle"
)

func TestMiMoCodeTrailingUpdates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		drain := newMiMoCodeDrain(ProviderMiMoCode)
		outputClosed := make(chan struct{})
		done := make(chan struct{})
		go func() {
			drain.wait(t.Context(), outputClosed)
			close(done)
		}()
		synctest.Wait()

		// A chunk near the end of the quiet period must keep the turn open.
		<-time.After(miMoCodeQuietPeriod * 3 / 4)
		drain.received()
		synctest.Wait()
		<-time.After(miMoCodeQuietPeriod / 2)
		select {
		case <-done:
			t.Fatal("turn finished before the trailing chunk got a full quiet period")
		default:
		}
		<-done
	})
}

func TestMiMoCodeDrainStopsAtBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		drain := newMiMoCodeDrain(ProviderMiMoCode)
		start := time.Now()
		done := make(chan time.Duration, 1)
		go func() {
			drain.wait(t.Context(), make(chan struct{}))
			done <- time.Since(start)
		}()
		ticker := time.NewTicker(miMoCodeQuietPeriod / 2)
		defer ticker.Stop()
		deadline := time.After(miMoCodeDrainLimit + miMoCodeQuietPeriod)
		for {
			select {
			case <-ticker.C:
				drain.received()
			case elapsed := <-done:
				if elapsed != miMoCodeDrainLimit {
					t.Fatalf("drain ended after %s, want %s", elapsed, miMoCodeDrainLimit)
				}
				return
			case <-deadline:
				t.Fatal("ongoing updates kept the turn open past its limit")
			}
		}
	})
}

func TestMiMoCodeDrainStopsOnCancelOrEOF(t *testing.T) {
	for _, stop := range []string{"cancel", "eof"} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				outputClosed := make(chan struct{})
				drain := newMiMoCodeDrain(ProviderMiMoCode)
				done := make(chan error, 1)
				start := time.Now()
				go func() {
					done <- drain.wait(ctx, outputClosed)
				}()
				synctest.Wait()
				var wantErr error
				if stop == "cancel" {
					cancel()
					wantErr = context.Canceled
				} else {
					close(outputClosed)
				}
				if err := <-done; err != wantErr {
					t.Fatalf("drain error = %v, want %v", err, wantErr)
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Fatalf("%s did not interrupt the drain immediately: %s", stop, elapsed)
				}
			})
		})
	}
}

func TestMiMoCodeCLI(t *testing.T) {
	p := Provider("mimocode")
	if got := BinaryName(p); got != "mimo" {
		t.Fatalf("binary = %q, want mimo", got)
	}
	if got := NormalizePermissionMode(p, "read-only"); got != "plan" {
		t.Fatalf("read-only mode = %q, want plan", got)
	}
	if got := DefaultPermissionMode(p); got != "build" {
		t.Fatalf("default mode = %q, want build", got)
	}
	spec, err := BuildInteractiveCommand(RunRequest{Provider: p, SessionID: "mock-session", Model: "example/mock", Mode: ModePlan}, false)
	if err != nil || !slices.Equal(spec.Command, []string{"mimo", "--session", "mock-session", "--model", "example/mock", "--agent", "plan"}) {
		t.Fatalf("interactive command = %+v, err = %v", spec, err)
	}
}

func TestMiMoCodeUpdatePlan(t *testing.T) {
	p := Provider("mimocode")
	bin := "/example/user/.mimocode/bin/mimo"
	method := lifecycle.ClassifyInstallPath(bin)
	plan, err := ResolveUpdatePlan(p, bin, method, nil)
	if err != nil || method != InstallMethodNative || plan.Command != bin || plan.DisplayCommand != "mimo upgrade" {
		t.Fatalf("update plan = %+v, method = %q, err = %v", plan, method, err)
	}
}

func TestMiMoCodeACP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell launcher")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)
	t.Setenv("COVE_TEST_MIMO_EXE", exe)
	t.Setenv("COVE_TEST_MIMO_WORKTREE", worktree)
	t.Setenv("COVE_TEST_ACP_HELPER", "1")
	t.Setenv("COVE_TEST_ACP_SCENARIO", "mimocode")
	script := `#!/bin/sh
case "$*" in
  models) [ . -ef "$COVE_TEST_MIMO_WORKTREE" ] || exit 1
          printf 'example/mock — window 128K\nexample/mock\nexample/alternate\n' ;;
  acp) [ . -ef "$COVE_TEST_MIMO_WORKTREE" ] || exit 1
       exec "$COVE_TEST_MIMO_EXE" -test.run='^TestHelperACPServer$' ;;
  *) exit 64 ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "mimo"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	p := Provider("mimocode")
	if status := DetectCLIs()[p]; !status.Installed || status.Binary != "mimo" {
		t.Fatalf("MiMo Code detection = %+v", status)
	}
	models, err := FetchMiMoCodeModels(t.Context(), worktree)
	if err != nil || len(models) != 3 || models[0].ID != "" || models[1].ID != "example/mock" || models[2].ID != "example/alternate" || len(models[1].Efforts) != 0 {
		t.Fatalf("models = %+v, err = %v", models, err)
	}

	run := func(runner *ExecRunner, sessionID, wantSession, mode, model string) {
		t.Helper()
		events := make(chan Event, 32)
		h, err := runner.Start(t.Context(), RunRequest{
			Provider: p, ThreadID: "mock-thread", WorktreePath: worktree, SessionID: sessionID,
			Prompt: "Inspect the sample", Mode: PermissionMode(mode), Model: model,
		}, func(e Event) { events <- e })
		if err != nil {
			t.Fatal(err)
		}
		defer h.Cancel()
		timeout := time.NewTimer(5 * time.Second)
		defer timeout.Stop()
		var session, reply string
		var approval bool
		for {
			select {
			case e := <-events:
				switch e.Kind {
				case EventSession:
					session = e.SessionID
				case EventApproval:
					approval = h.ResolveApproval(e.ApprovalID, ApprovalAllowOnce)
				case EventText:
					reply += e.Text
				case EventError:
					t.Fatal(e.Err)
				case EventDone:
					if session != wantSession || !approval || !strings.Contains(reply, "mode="+mode+" model="+model+" opt=allow") {
						t.Fatalf("session = %q, approval = %t, reply = %q", session, approval, reply)
					}
					return
				}
			case <-timeout.C:
				t.Fatal("mock MiMo Code turn timed out")
			}
		}
	}

	runner := NewExecRunner()
	defer runner.Close()
	run(runner, "", "acp-sess-101", "build", models[1].ID)
	run(runner, "acp-sess-101", "acp-sess-101", "build", models[2].ID)
	runner.CloseThread("mock-thread")
	run(runner, "mock-session", "mock-session", "plan", models[2].ID)
}

func TestMiMoCodeWorkspaceModes(t *testing.T) {
	t.Setenv("COVE_TEST_ACP_HELPER", "1")
	t.Setenv("COVE_TEST_ACP_SCENARIO", "opencode_modes")
	pool := newACPSessionPool()
	defer pool.CloseAll()
	req := RunRequest{Provider: ProviderMiMoCode, WorktreePath: t.TempDir(), Prompt: "Sample"}
	for _, tc := range []struct {
		mode PermissionMode
		want string
	}{
		{ModeMiMoCodeBuild, "configured"}, {"mimocode:Sample-X", "Sample-X"}, {ModePlan, ""},
	} {
		req.Mode = tc.mode
		cfg := miMoCodeACPConfig(req, nil)
		cfg.Args = []string{"-test.run=^TestHelperACPServer$"}
		events := make(chan Event, 32)
		h, err := startACPWithPool(t.Context(), pool, os.Args[0], cfg, req, func(e Event) { events <- e })
		if err != nil {
			t.Fatal(err)
		}
		<-h.Done()
		close(events)
		var reply, failure string
		var modes []PermissionOption
		for e := range events {
			switch e.Kind {
			case EventText:
				reply += e.Text
			case EventError:
				failure = e.Err
			case EventSessionConfig:
				modes = e.SessionConfig.Modes
			}
		}
		if reply != tc.want || (tc.mode == ModePlan && !strings.Contains(failure, "plan")) || (tc.want != "" && (failure != "" || len(modes) != 3)) {
			t.Errorf("mode %q got reply=%q error=%q choices=%v", tc.mode, reply, failure, modes)
		}
		req.ThreadID = "mock"
	}
	req.Mode = "mimocode:Sample-X"
	spec, err := BuildInteractiveCommand(req, false)
	if err != nil || !slices.Contains(spec.Command, "Sample-X") {
		t.Fatalf("TUI args %v: %v", spec.Command, err)
	}
}

func TestMiMoCodeInteractiveAgentGuard(t *testing.T) {
	modes := []PermissionOption{
		{ID: "configured", Label: "Configured", Current: true},
		{ID: "Sample-X", Label: "Sample X"},
	}
	for _, tc := range []struct {
		name      string
		mode      PermissionMode
		available []PermissionOption
		wantAgent string
	}{
		{"unknown_catalog_preserves_build", ModeMiMoCodeBuild, nil, "build"},
		{"unknown_catalog_preserves_custom", "mimocode:Sample-X", nil, "Sample-X"},
		{"hidden_build_omits_flag", ModeMiMoCodeBuild, modes, ""},
		{"present_custom_passes_flag", "mimocode:Sample-X", modes, "Sample-X"},
		{"case_insensitive_custom_resolves", "mimocode:sample-x", modes, "Sample-X"},
		{"absent_custom_omits_flag", "mimocode:deleted", modes, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := BuildInteractiveCommand(RunRequest{
				Provider:       ProviderMiMoCode,
				SessionID:      "mock-session",
				Model:          "example/mock",
				Mode:           tc.mode,
				WorkspaceModes: tc.available,
			}, false)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"mimo", "--session", "mock-session", "--model", "example/mock"}
			if tc.wantAgent != "" {
				want = append(want, "--agent", tc.wantAgent)
			}
			if !slices.Equal(spec.Command, want) {
				t.Fatalf("command = %v, want %v", spec.Command, want)
			}
		})
	}
}
