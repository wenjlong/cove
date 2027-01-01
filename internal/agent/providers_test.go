package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/agent/env"
)

func TestMain(m *testing.M) {
	if bin := os.Getenv("COVE_TEST_ACP_BINARY"); bin != "" && strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == bin {
		want := map[string][]string{
			"copilot": {"--acp"}, "qwen": {"--acp"}, "kiro-cli": {"acp"}, "cline": {"--acp"},
			"omp": {"acp"}, "codebuddy": {"--acp"}, "cursor-agent": {"--disable-auto-update", "acp"},
		}[bin]
		if want == nil || !slices.Equal(os.Args[1:], want) {
			fmt.Fprintln(os.Stderr, "unexpected fixture arguments", os.Args[1:])
			os.Exit(2)
		}
		actual, actualErr := os.Stat(".")
		expected, expectedErr := os.Stat(os.Getenv("COVE_TEST_ACP_WORKTREE"))
		if actualErr != nil || expectedErr != nil || !os.SameFile(actual, expected) {
			fmt.Fprintln(os.Stderr, "unexpected fixture worktree", actualErr, expectedErr)
			os.Exit(2)
		}
		if strings.HasPrefix(os.Getenv("COVE_TEST_ACP_SCENARIO"), "session_features") {
			runACPSessionFixture()
			os.Exit(0)
		}
		runFixtureACPServer()
	}
	os.Exit(m.Run())
}

func TestACPCLIProviders(t *testing.T) {
	for _, tc := range []struct {
		provider Provider
		bin      string
	}{
		{"ohmypi", "omp"},
		{"codebuddy", "codebuddy"},
		{"cursor", "cursor-agent"},
		{"copilot", "copilot"},
		{"qwen", "qwen"},
		{"kiro", "kiro-cli"},
		{"cline", "cline"},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			binDir, worktree := t.TempDir(), t.TempDir()
			installFixtureACPBinary(t, binDir, tc.bin)
			t.Setenv("PATH", binDir)
			t.Setenv("COVE_TEST_ACP_BINARY", tc.bin)
			t.Setenv("COVE_TEST_ACP_WORKTREE", worktree)
			t.Setenv("COVE_TEST_ACP_SCENARIO", "fixture_cli")

			if status := DetectCLIs()[tc.provider]; !status.Installed || status.Binary != tc.bin {
				t.Fatalf("detection for %s = %+v", tc.provider, status)
			}
			runner := NewExecRunner()
			defer runner.Close()
			for _, turn := range []struct {
				session string
				fork    bool
				want    string
			}{
				{want: "acp-sess-101"},
				{session: "mock-resumed-session", want: "mock-resumed-session"},
				{session: "mock-resumed-session", fork: true, want: "mock-fork"},
			} {
				if turn.fork && tc.provider != "ohmypi" && tc.provider != "codebuddy" {
					continue
				}
				// A cold resume must open the saved session in a fresh subprocess.
				runner.CloseThread("mock-thread")
				events := make(chan Event, 32)
				handle, err := runner.Start(t.Context(), RunRequest{
					Provider: tc.provider, WorktreePath: worktree, ThreadID: "mock-thread",
					SessionID: turn.session, ForkSession: turn.fork, Prompt: "Inspect the sample", Model: "example/mock",
				}, func(e Event) { events <- e })
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(handle.Cancel)
				assertFixtureACPTurn(t, handle, events, turn.want)
			}
		})
	}
}

func TestACPCLIForkFailureKeepsSourceSessionUntouched(t *testing.T) {
	for _, provider := range []Provider{ProviderOhMyPi, ProviderCodeBuddy, "cursor", "copilot", "qwen", "kiro", "cline"} {
		t.Run(string(provider), func(t *testing.T) {
			var methods []string
			call := func(_ context.Context, method string, _ any) (acpMessage, error) {
				methods = append(methods, method)
				return acpMessage{Error: &acpRPCError{Code: -32602, Message: "Synthetic fork rejection"}}, nil
			}
			_, err := startACPSession(t.Context(), call, "mock CLI", t.TempDir(), false, RunRequest{
				Provider: provider, SessionID: "mock-source", ForkSession: true,
			}, &atomic.Bool{})
			if err == nil || !strings.Contains(err.Error(), "Synthetic fork rejection") || len(methods) != 1 {
				t.Fatalf("fork should stop after a rejected fork, got %v via %v", err, methods)
			}
		})
	}
}

func installFixtureACPBinary(t *testing.T, dir, bin string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(dir, bin), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("copy fixture CLI: %v, %v", copyErr, closeErr)
	}
}

func assertFixtureACPTurn(t *testing.T, handle *RunHandle, events <-chan Event, wantSession string) {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	var session, reply string
	var thinking, tool, approved bool
	for {
		select {
		case e := <-events:
			switch e.Kind {
			case EventSession:
				session = e.SessionID
			case EventThinking:
				thinking = true
			case EventToolEnd:
				tool = !e.ToolError
			case EventApproval:
				approved = handle.ResolveApproval(e.ApprovalID, ApprovalAllowOnce)
			case EventText:
				reply += e.Text
			case EventError:
				t.Fatal(e.Err)
			case EventDone:
				if session != wantSession || !thinking || !tool || !approved || !strings.Contains(reply, "model=true img=false opt=allow") {
					t.Fatalf("session=%q (want %q), thinking=%v, tool=%v, approved=%v, reply=%q", session, wantSession, thinking, tool, approved, reply)
				}
				select {
				case <-handle.Done():
				case <-timeout.C:
					t.Fatal("fixture cleanup timed out")
				}
				return
			}
		case <-timeout.C:
			t.Fatal("fixture turn timed out")
		}
	}
}

func TestOhMyPiAndCodeBuddyInteractive(t *testing.T) {
	for _, tc := range []struct {
		provider Provider
		command  []string
		mode     PermissionMode
	}{
		{"ohmypi", []string{"omp", "--resume", "mock-session", "--model", "example/mock:high"}, ModeAsk},
		{"codebuddy", []string{"codebuddy", "--resume", "mock-session", "--model", "example/mock", "--effort", "high"}, ModeAsk},
		{"codebuddy", []string{"codebuddy", "--resume", "mock-session", "--model", "example/mock", "--effort", "high", "--permission-mode", "acceptEdits"}, "acceptEdits"},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			spec, err := BuildInteractiveCommand(RunRequest{
				Provider: tc.provider, SessionID: "mock-session", Model: "example/mock", Effort: "high", Mode: tc.mode,
			}, false)
			if err != nil || !slices.Equal(spec.Command, tc.command) {
				t.Fatalf("interactive command = %v, want %v, err = %v", spec.Command, tc.command, err)
			}
			if mode := DefaultPermissionMode(tc.provider); mode != ModeAsk {
				t.Fatalf("default permission = %q, want CLI policy", mode)
			}
		})
	}
}

func TestACPCLIHonorsSelectedModes(t *testing.T) {
	for _, provider := range []Provider{ProviderOhMyPi, ProviderCodeBuddy} {
		t.Run(string(provider), func(t *testing.T) {
			binDir, worktree := t.TempDir(), t.TempDir()
			bin := BinaryName(provider)
			installFixtureACPBinary(t, binDir, bin)
			t.Setenv("PATH", binDir)
			t.Setenv("COVE_TEST_ACP_BINARY", bin)
			t.Setenv("COVE_TEST_ACP_WORKTREE", worktree)
			t.Setenv("COVE_TEST_ACP_SCENARIO", "fixture_cli_modes")

			type turn struct {
				mode PermissionMode
				want string
				cold bool
			}
			turns := []turn{
				{mode: ModeAsk, want: "configured"},
				{mode: ModePlan, want: "plan"},
				{mode: ModePlan, want: "plan"},
				{mode: "default", want: "default"},
				{mode: ModePlan, want: "plan", cold: true},
			}
			if provider == ProviderCodeBuddy {
				turns = append(turns, turn{mode: "accept-edits", want: "acceptEdits"})
			}

			runner := NewExecRunner()
			defer runner.Close()
			var sessionID string
			for i, turn := range turns {
				if turn.cold {
					runner.CloseThread("mock-thread")
				}
				events := make(chan Event, 24)
				h, err := runner.Start(t.Context(), RunRequest{
					Provider: provider, WorktreePath: worktree, ThreadID: "mock-thread",
					SessionID: sessionID, Prompt: "Inspect the sample", Mode: turn.mode,
				}, func(e Event) { events <- e })
				if err != nil {
					t.Fatal(err)
				}
				select {
				case <-h.Done():
				case <-time.After(5 * time.Second):
					h.Cancel()
					t.Fatalf("turn %d did not finish", i)
				}
				close(events)
				var reply string
				var reused bool
				for e := range events {
					switch e.Kind {
					case EventSession:
						sessionID = e.SessionID
					case EventText:
						reply += e.Text
					case EventLog:
						reused = reused || strings.Contains(e.Text, "reused warm session")
					case EventError:
						t.Fatalf("turn %d: %s", i, e.Err)
					}
				}
				if reply != turn.want || sessionID != "acp-sess-101" || reused != (i > 0 && !turn.cold) {
					t.Fatalf("turn %d mode=%q session=%q reused=%t, want mode=%q", i, reply, sessionID, reused, turn.want)
				}
			}
		})
	}
}

func TestACPCLIWindowsLaunchers(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows package-manager launchers")
	}
	for _, tc := range []struct {
		provider Provider
		bin      string
		runtime  string
		script   string
	}{
		{"ohmypi", "omp", "bun.exe", "node_modules/@oh-my-pi/pi-coding-agent/dist/cli.js"},
		{"copilot", "copilot", "node.exe", "node_modules/@github/copilot/npm-loader.js"},
		{"qwen", "qwen", "node.exe", "node_modules/@qwen-code/qwen-code/cli-entry.js"},
		{"cline", "cline", "node.exe", "node_modules/cline/bin/cline"},
		{"codebuddy", "codebuddy", "node.exe", "node_modules/@tencent-ai/codebuddy-code/bin/codebuddy"},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "fixture & tools")
			script := filepath.Join(dir, filepath.FromSlash(tc.script))
			if err := os.MkdirAll(filepath.Dir(script), 0o700); err != nil {
				t.Fatal(err)
			}
			runtimePath := filepath.Join(dir, tc.runtime)
			for _, path := range []string{script, runtimePath, filepath.Join(dir, tc.bin+".cmd")} {
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir)
			t.Setenv("PATHEXT", ".EXE;.CMD")
			t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
			spec, err := BuildInteractiveCommand(RunRequest{Provider: tc.provider, SessionID: "mock session"}, true)
			want := []string{runtimePath, script, "--resume", "mock session"}
			if tc.provider == ProviderCline {
				want = []string{runtimePath, script, "--tui", "--id", "mock session"}
			}
			if err != nil || !slices.Equal(spec.Command, want) {
				t.Fatalf("command = %v, want %v, err = %v", spec.Command, want, err)
			}
		})
	}
}

func TestACPProbeModelsWithGroupedChoicesAndBooleanOptions(t *testing.T) {
	var res acpSessionProbeResult
	err := json.Unmarshal([]byte(`{"configOptions":[
		{"id":"model","category":"model","type":"select","currentValue":"example/mock","options":[
			{"group":"fixture","name":"Fixture models","options":[{"value":"example/mock","name":"Mock Model"}]}
		]},
		{"id":"thinking","category":"thought_level","type":"select","currentValue":"low","options":[
			{"value":"low","name":"Low"},{"value":"high","name":"High"}
		]},
		{"id":"fixture-toggle","type":"boolean","currentValue":false}
	]}`), &res)
	if err != nil {
		t.Fatal(err)
	}
	models := extractACPProbeModels(res, "ohmypi")
	if len(models) != 1 || models[0].ID != "example/mock" || models[0].Label != "Mock Model" || models[0].DefaultEffort != "low" || len(models[0].Efforts) != 2 {
		t.Fatalf("probe models = %+v", models)
	}
}

func TestACPProviderTerminals(t *testing.T) {
	for _, tc := range []struct {
		provider Provider
		want     []string
	}{
		{"copilot", []string{"copilot", "--resume", "mock-id", "--model", "mock-model"}},
		{"qwen", []string{"qwen", "--resume", "mock-id", "--model", "mock-model"}},
		{"kiro", []string{"kiro-cli", "chat", "--resume-id", "mock-id", "--model", "mock-model"}},
		{"cline", []string{"cline", "--tui", "--id", "mock-id", "--model", "mock-model"}},
	} {
		spec, err := BuildInteractiveCommand(RunRequest{Provider: tc.provider, SessionID: "mock-id", Model: "mock-model"}, false)
		if err != nil || !slices.Equal(spec.Command, tc.want) || DefaultPermissionMode(tc.provider) != ModeAsk {
			t.Errorf("%s: %q, %v, mode %s", tc.provider, spec.Command, err, DefaultPermissionMode(tc.provider))
		}
	}
}

func TestHydratePATHFindsCLIsFromMinimalGUIPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX PATH hydration test")
	}

	fakeHome := t.TempDir()
	localBin := filepath.Join(fakeHome, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{"claude", "codex", "agy", "opencode", "hermes", "zcode", "pi"} {
		p := filepath.Join(localBin, bin)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate a macOS Finder .app launch with minimal launchd PATH and a failing shell probe.
	t.Setenv("HOME", fakeHome)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")

	merged := env.HydratePATHWithProbe(fakeHome, func() string { return "" })
	t.Setenv("PATH", merged)

	clis := DetectCLIs()
	for _, prov := range []Provider{ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderOpenCode, ProviderHermes, ProviderZCode, ProviderPi} {
		st := clis[prov]
		if !st.Installed {
			t.Fatalf("expected %s to be detected after PATH hydration, got %+v (PATH=%q)", prov, st, merged)
		}
		if filepath.Dir(st.Path) != localBin {
			t.Fatalf("expected %s path under %s, got %q", prov, localBin, st.Path)
		}
	}
}

func TestHydrateWindowsPATHFindsPackageManagerCLIs(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PATH hydration test")
	}

	for _, tc := range []struct {
		name     string
		env      string
		binary   string
		provider Provider
	}{
		{name: "pnpm default", env: "LOCALAPPDATA", binary: `pnpm\bin\opencode.cmd`, provider: ProviderOpenCode},
		{name: "pnpm custom", env: "PNPM_HOME", binary: `bin\opencode.cmd`, provider: ProviderOpenCode},
		{name: "pnpm legacy custom", env: "PNPM_HOME", binary: "opencode.cmd", provider: ProviderOpenCode},
		{name: "pnpm XDG home", env: "XDG_DATA_HOME", binary: `pnpm\bin\opencode.cmd`, provider: ProviderOpenCode},
		{name: "WinGet user", env: "LOCALAPPDATA", binary: `Microsoft\WinGet\Links\claude.exe`, provider: ProviderClaude},
		{name: "WinGet machine", env: "ProgramFiles", binary: `WinGet\Links\claude.exe`, provider: ProviderClaude},
		{name: "WinGet x86 machine", env: "ProgramFiles(x86)", binary: `WinGet\Links\claude.exe`, provider: ProviderClaude},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			pathDir := filepath.Join(root, "inherited PATH")
			installDir := filepath.Join(root, "package manager")
			t.Setenv("PATH", pathDir)
			t.Setenv("PATHEXT", ".EXE")
			t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
			t.Setenv("USERPROFILE", root)
			for _, name := range []string{
				"APPDATA", "LOCALAPPDATA", "PNPM_HOME", "XDG_DATA_HOME",
				"ProgramFiles", "ProgramFiles(x86)", "ProgramData", "NVM_HOME", "NVM_SYMLINK",
				"CODEX_HOME", "CODEX_INSTALL_DIR",
			} {
				t.Setenv(name, "")
			}
			t.Setenv(tc.env, installDir)

			writeCLI := func(path string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			installed := filepath.Join(installDir, tc.binary)
			writeCLI(installed)
			HydrateShellPATH()
			if status := DetectCLIs()[tc.provider]; !status.Installed || status.Path != installed {
				t.Fatalf("detected %s as %+v, want %q", tc.provider, status, installed)
			}

			preferred := filepath.Join(pathDir, filepath.Base(tc.binary))
			writeCLI(preferred)
			HydrateShellPATH()
			if status := DetectCLIs()[tc.provider]; !status.Installed || status.Path != preferred {
				t.Fatalf("detected %s as %+v, want the existing PATH entry %q", tc.provider, status, preferred)
			}
		})
	}
}

func TestDetectWindowsCodex(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows CLI lookup test")
	}

	for _, tc := range []struct {
		name  string
		path  string
		extra []string
	}{
		{name: "standalone installer", path: `local\Programs\OpenAI\Codex\bin\codex.exe`},
		{name: "custom install directory", path: `custom bin\codex.exe`},
		{name: "custom Codex home", path: `codex home\packages\standalone\current\bin\codex.exe`},
		{name: "desktop runtime", path: `local\OpenAI\Codex\bin\codex.exe`},
		{
			name: "newest installed desktop runtime",
			path: `local\OpenAI\Codex\bin\0000000000000001\codex.exe`,
			extra: []string{
				`local\OpenAI\Codex\bin\0000000000000002\codex.exe`,
				`local\OpenAI\Codex\bin\.staging-0000000000000003-test\codex.exe`,
			},
		},
		{
			name:  "PATH takes precedence",
			path:  `path\codex.cmd`,
			extra: []string{`local\Programs\OpenAI\Codex\bin\codex.exe`},
		},
		{
			name:  "missing",
			extra: []string{`local\OpenAI\Codex\bin\.staging-0000000000000001-test\codex.exe`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("PATH", filepath.Join(root, "path"))
			t.Setenv("PATHEXT", ".EXE")
			t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
			t.Setenv("USERPROFILE", filepath.Join(root, "home"))
			t.Setenv("LOCALAPPDATA", filepath.Join(root, "local"))
			t.Setenv("CODEX_HOME", filepath.Join(root, "codex home"))
			t.Setenv("CODEX_INSTALL_DIR", filepath.Join(root, "custom bin"))

			writeCLI := func(rel string, modified time.Time) string {
				t.Helper()
				path := filepath.Join(root, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, modified, modified); err != nil {
					t.Fatal(err)
				}
				return path
			}
			installedAt := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
			for _, extra := range tc.extra {
				modified := installedAt.Add(-time.Hour)
				if strings.Contains(extra, `\.staging-`) {
					modified = installedAt.Add(time.Hour)
				}
				writeCLI(extra, modified)
			}
			var want string
			if tc.path != "" {
				want = writeCLI(tc.path, installedAt)
			}

			if status := DetectCLIs()[ProviderCodex]; status.Installed != (want != "") || status.Path != want {
				t.Fatalf("DetectCLIs()[Codex] = %+v, want path %q", status, want)
			}
			if want != "" {
				spec, err := BuildInteractiveCommand(RunRequest{Provider: ProviderCodex}, true)
				if err != nil || len(spec.Command) == 0 || spec.Command[0] != want {
					t.Fatalf("BuildInteractiveCommand() = %v, %v, want executable %q", spec.Command, err, want)
				}
			}
		})
	}
}

func TestRunEnvironmentResolvesCallerCLI(t *testing.T) {
	dir := t.TempDir()
	binaryName := "synthetic-agent"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binary := filepath.Join(dir, binaryName)
	if err := os.WriteFile(binary, []byte("synthetic executable"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COVE_TEST_RUN_SETTING", "service")
	req := RunRequest{Environment: []string{"PATH=" + dir, "COVE_TEST_RUN_SETTING=desktop"}}
	got, err := req.resolveCLI("synthetic-agent")
	if err != nil || got != binary {
		t.Fatalf("resolve caller CLI = %q, %v, want %q", got, err, binary)
	}
	if got := req.getenv("COVE_TEST_RUN_SETTING"); got != "desktop" || os.Getenv("COVE_TEST_RUN_SETTING") != "service" {
		t.Fatalf("run environment leaked or was ignored: %q", got)
	}
	env := req.environ()
	env[1] = "COVE_TEST_RUN_SETTING=child"
	if req.getenv("COVE_TEST_RUN_SETTING") != "desktop" {
		t.Fatal("child environment modified the caller's snapshot")
	}
}

func TestRunEnvironmentWindowsPathCasingAndPATHEXT(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PATH casing and PATHEXT lookup test")
	}

	t.Run("mixed-case Path and ignores extensionless shim", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "agy"), []byte("#!/bin/sh\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(dir, "agy.exe")
		if err := os.WriteFile(want, []byte("synthetic exe"), 0o644); err != nil {
			t.Fatal(err)
		}
		req := RunRequest{Environment: []string{"Path=" + dir}}
		got, err := req.resolveCLI("agy")
		if err != nil || got != want {
			t.Fatalf("resolveCLI(agy) = %q, %v, want %q", got, err, want)
		}
	})

	t.Run("mixed-case PathExt supports .COM", func(t *testing.T) {
		dir := t.TempDir()
		want := filepath.Join(dir, "agy.com")
		if err := os.WriteFile(want, []byte("synthetic com"), 0o644); err != nil {
			t.Fatal(err)
		}
		req := RunRequest{Environment: []string{"Path=" + dir, "PathExt=.COM;.EXE"}}
		got, err := req.resolveCLI("agy")
		if err != nil || got != want {
			t.Fatalf("resolveCLI(agy) = %q, %v, want %q", got, err, want)
		}
	})
}

func TestExecRunnerStartResolvesAntigravityWithCallerEnvironment(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	t.Setenv("PATH", t.TempDir())

	env := []string{"PATH=" + dir}
	if runtime.GOOS == "windows" {
		script := filepath.Join(dir, "agy.cmd")
		if err := os.WriteFile(script, []byte("@exit /b 0\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		env = []string{"Path=" + dir}
		for _, k := range []string{"SystemRoot", "COMSPEC", "TEMP", "TMP"} {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	} else {
		script := filepath.Join(dir, "agy")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	runner := NewExecRunner()
	defer runner.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	handle, err := runner.Start(ctx, RunRequest{
		Provider:     ProviderAntigravity,
		WorktreePath: workDir,
		Prompt:       "hi",
		Environment:  env,
	}, func(Event) {})
	if err != nil {
		if strings.Contains(err.Error(), "CLI not found in PATH") {
			t.Fatalf("ExecRunner.Start failed to resolve agy from caller environment: %v", err)
		}
		t.Fatalf("ExecRunner.Start unexpected error: %v", err)
	}
	<-handle.Done()
}

func TestClaudeSpeed(t *testing.T) {
	for tier, want := range map[string]string{"": "", "default": "false", "fast": "true"} {
		req := RunRequest{Provider: ProviderClaude, ServiceTier: tier, SessionID: "mock-session"}
		for _, args := range [][]string{buildClaudeStreamArgs(req), buildClaudeArgs(req)} {
			i := slices.Index(args, "--settings")
			if want == "" && i != -1 || want != "" && (i < 0 || args[i+1] != `{"fastMode":`+want+"}") {
				t.Fatalf("tier %q: %v", tier, args)
			}
		}
		req.HookURL = "http://example.test/hook"
		spec, err := BuildInteractiveCommand(req, false)
		if err != nil || strings.Count(strings.Join(spec.Command, " "), "--settings") != 1 {
			t.Fatalf("interactive: %v %v", spec, err)
		}
		var settings map[string]json.RawMessage
		if json.Unmarshal([]byte(spec.Command[len(spec.Command)-1]), &settings) != nil || settings["hooks"] == nil || string(settings["fastMode"]) != want {
			t.Fatalf("settings: %v", spec.Command)
		}
	}
}

func TestClaudeSpeedDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test executable")
	}
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	bin := filepath.Join(dir, "mock-cli")
	script := `#!/bin/sh
read -r line
case "$line" in *list_models*) ;; *) exit 1 ;; esac
echo '{"type":"control_response","response":{"subtype":"success","response":{"models":[{"value":"default","resolvedModel":"mock-a"},{"value":"mock-alias","resolvedModel":"mock-a","supportsFastMode":true},{"value":"mock-b","supportsFastMode":false}]}}}'
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"availableModels":["mock-a","mock-b"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	models, err := FetchWorkspaceModels(t.Context(), ProviderClaude, bin, dir)
	if err != nil || len(models) != 3 || len(models[0].ServiceTiers) != 2 || len(models[1].ServiceTiers) != 2 || len(models[2].ServiceTiers) != 0 {
		t.Fatalf("models: %+v %v", models, err)
	}
}

func TestCodexSpeed(t *testing.T) {
	for _, tier := range []string{"", "default", "priority", "fast", "ultrafast"} {
		req := RunRequest{Provider: ProviderCodex, ServiceTier: tier, Prompt: "mock"}
		_, params := codexSlashTurn(req, "mock", nil, map[string]any{})
		if v, ok := params["serviceTier"]; ok != (tier != "") || ok && v != tier {
			t.Fatalf("tier %q: %v", tier, params)
		}
		spec, err := BuildInteractiveCommand(req, false)
		if err != nil || strings.Contains(spec.Display, "service_tier=") != (tier != "") {
			t.Fatalf("command %q: %v %v", tier, spec, err)
		}
	}
	legacy := codexServiceTiers(nil, []string{"fast", "fast"})
	if len(legacy) != 2 || legacy[0].ID != "default" || legacy[1].ID != "fast" || len(codexServiceTiers(nil, nil)) != 0 {
		t.Fatalf("legacy tiers: %+v", legacy)
	}
}

func TestHermesSpeed(t *testing.T) {
	session := acpSessionResult{SessionID: "mock"}
	var calls []string
	rpc := func(_ context.Context, method string, raw any) (acpMessage, error) {
		params := raw.(map[string]any)
		if method != "session/set_config_option" {
			t.Fatal(method)
		}
		calls = append(calls, params["configId"].(string)+"="+params["value"].(string))
		return acpMessage{Result: json.RawMessage(`{"configOptions":[{"id":"service_tier","currentValue":"normal","options":[{"value":"normal"},{"value":"fast"},{"value":"fast"}]}]}`)}, nil
	}
	session.ConfigOptions = []acpConfigOptionEntry{{ID: "model", Category: "model"}}
	req := RunRequest{Provider: ProviderHermes, Model: "mock-a", ServiceTier: "fast"}
	if err := configureACPSession(t.Context(), rpc, &session, "mock", "", req); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"model=mock-a", "service_tier=fast"}) {
		t.Fatal(calls)
	}
	cfg := session.configEvent(ProviderHermes).SessionConfig
	if len(cfg.ServiceTiers) != 2 || cfg.CurrentTier != "normal" {
		t.Fatalf("%+v", cfg)
	}
	req.Model = ""
	req.ServiceTier = "stale"
	if err := configureACPSession(t.Context(), rpc, &session, "mock", "", req); err != nil || len(calls) != 2 {
		t.Fatalf("unsupported speed %v %v", calls, err)
	}
}
