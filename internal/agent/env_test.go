package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExtractMarkedPATHHandlesNoisyShellOutput(t *testing.T) {
	noisy := "\x1b[32mWelcome to zsh\x1b[0m\nNow using node v20.0.0\n" +
		pathMarkerBegin + "/opt/custom/bin:/Users/demo/.local/bin:/usr/bin" + pathMarkerEnd +
		"\ntrailing warning\n"
	got := extractMarkedPATH(noisy)
	want := "/opt/custom/bin:/Users/demo/.local/bin:/usr/bin"
	if got != want {
		t.Fatalf("extractMarkedPATH() = %q, want %q", got, want)
	}
	if extractMarkedPATH("no markers at all") != "" {
		t.Fatalf("expected empty string when markers missing")
	}
	if extractMarkedPATH(pathMarkerEnd+pathMarkerBegin) != "" {
		t.Fatalf("expected empty string when markers are inverted")
	}
}

func TestMergePATHPrecedenceAndDedup(t *testing.T) {
	tmp := t.TempDir()
	existingFallback := filepath.Join(tmp, "existing-bin")
	missingFallback := filepath.Join(tmp, "missing-bin")
	if err := os.MkdirAll(existingFallback, 0o755); err != nil {
		t.Fatal(err)
	}

	sep := string(os.PathListSeparator)
	shellPATH := strings.Join([]string{"/opt/homebrew/bin", "/usr/bin", "/opt/homebrew/bin"}, sep)
	currentPATH := strings.Join([]string{"/usr/bin", "/bin", "/sbin"}, sep)
	merged := mergePATH(shellPATH, currentPATH, []string{existingFallback, missingFallback, "/opt/homebrew/bin"})

	parts := filepath.SplitList(merged)
	want := []string{"/opt/homebrew/bin", "/usr/bin", "/bin", "/sbin", existingFallback}
	if len(parts) != len(want) {
		t.Fatalf("mergePATH() = %v, want %v", parts, want)
	}
	for i := range want {
		if parts[i] != want[i] {
			t.Fatalf("part[%d] = %q, want %q (all=%v)", i, parts[i], want[i], parts)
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

	merged := hydratePATHWithProbe(fakeHome, func() string { return "" })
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

func TestShellProbeArgsSupportsPOSIXAndFish(t *testing.T) {
	argsPOSIX := shellProbeArgs("/bin/zsh", true)
	if len(argsPOSIX) < 3 || argsPOSIX[0] != "-l" || argsPOSIX[1] != "-i" || argsPOSIX[2] != "-c" {
		t.Fatalf("unexpected zsh interactive args: %v", argsPOSIX)
	}
	if !strings.Contains(argsPOSIX[3], "$PATH") {
		t.Fatalf("expected POSIX PATH command, got %q", argsPOSIX[3])
	}

	argsFish := shellProbeArgs("/opt/homebrew/bin/fish", false)
	if len(argsFish) < 2 || argsFish[0] != "-l" || argsFish[1] != "-c" {
		t.Fatalf("unexpected fish login args: %v", argsFish)
	}
	if !strings.Contains(argsFish[2], "string join :") {
		t.Fatalf("expected fish PATH join command, got %q", argsFish[2])
	}
}

func TestCommonWindowsCLIDirsIncludesStandardToolchains(t *testing.T) {
	envMap := map[string]string{
		"APPDATA":      `C:\Users\demo\AppData\Roaming`,
		"LOCALAPPDATA": `C:\Users\demo\AppData\Local`,
		"ProgramFiles": `C:\Program Files`,
		"ProgramData":  `C:\ProgramData`,
		"NVM_SYMLINK":  `C:\nvm4w\nodejs`,
	}
	const home = `C:\Users\demo`
	dirs := commonWindowsCLIDirs(home, func(k string) string { return envMap[k] })
	joined := strings.Join(dirs, "|")
	for _, want := range []string{
		`.local`,
		`AppData\Roaming`,
		`npm`,
		`pnpm`,
		`scoop`,
		`Antigravity`,
		`C:\nvm4w\nodejs`,
		`nodejs`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected Windows fallback dirs to include %q, got %v", want, dirs)
		}
	}
	for _, want := range []string{
		home + `\.pnpm\bin`,
		envMap["APPDATA"] + `\pnpm\bin`,
		envMap["LOCALAPPDATA"] + `\pnpm\bin`,
		envMap["LOCALAPPDATA"] + `\Microsoft\WinGet\Links`,
		envMap["ProgramFiles"] + `\WinGet\Links`,
	} {
		if !slices.Contains(dirs, want) {
			t.Errorf("missing Windows fallback directory %q", want)
		}
	}
}

func TestMergePATHListCaseInsensitiveDedup(t *testing.T) {
	tmp := t.TempDir()
	extra := filepath.Join(tmp, "extra-bin")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	merged := mergePATHList(
		`C:\Users\Demo\AppData\Roaming\npm;C:\Windows\System32`,
		`c:\windows\system32;C:\Program Files\nodejs`,
		[]string{extra, `c:\users\demo\appdata\roaming\npm`},
		';',
		true,
	)
	parts := strings.Split(merged, ";")
	want := []string{
		`C:\Users\Demo\AppData\Roaming\npm`,
		`C:\Windows\System32`,
		`C:\Program Files\nodejs`,
		extra,
	}
	if len(parts) != len(want) {
		t.Fatalf("mergePATHList() = %v, want %v", parts, want)
	}
	for i := range want {
		if parts[i] != want[i] {
			t.Fatalf("part[%d] = %q, want %q", i, parts[i], want[i])
		}
	}
}

func TestEnsureWindowsPATHEXTAddsMissingExecutableExts(t *testing.T) {
	got := mergeWindowsPATHEXT(".EXE;.JS")
	for _, ext := range []string{".EXE", ".JS", ".CMD", ".BAT", ".COM"} {
		if !strings.Contains(strings.ToUpper(got), ext) {
			t.Fatalf("expected %q in PATHEXT %q", ext, got)
		}
	}
	if mergeWindowsPATHEXT("") == "" {
		t.Fatalf("expected default PATHEXT when empty")
	}
}

func TestLinuxDefaultShellAndNVMFallbackDiscovery(t *testing.T) {
	got := defaultPOSIXShell("linux", func(p string) bool { return p == "/usr/bin/bash" })
	if got != "/usr/bin/bash" {
		t.Fatalf("defaultPOSIXShell(linux) = %q, want /usr/bin/bash", got)
	}
	gotFallback := defaultPOSIXShell("linux", func(string) bool { return false })
	if gotFallback != "/bin/sh" {
		t.Fatalf("defaultPOSIXShell(linux fallback) = %q, want /bin/sh", gotFallback)
	}

	fakeHome := t.TempDir()
	nvmBin := filepath.Join(fakeHome, ".nvm", "versions", "node", "v22.14.0", "bin")
	if err := os.MkdirAll(nvmBin, 0o755); err != nil {
		t.Fatal(err)
	}
	dirs := commonCLIDirs(fakeHome)
	joined := strings.Join(dirs, "|")
	for _, want := range []string{nvmBin, "/home/linuxbrew/.linuxbrew/bin", "/snap/bin"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected commonCLIDirs to include %q, got %v", want, dirs)
		}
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
