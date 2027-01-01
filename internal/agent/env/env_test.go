package env

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
	dirs := CommonWindowsCLIDirs(home, func(k string) string { return envMap[k] })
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

func TestCommonWindowsCLIDirsIncludesVendorInstallers(t *testing.T) {
	env := map[string]string{
		"LOCALAPPDATA": `C:\Users\dev\AppData\Local`,
	}
	dirs := CommonWindowsCLIDirs(`C:\Users\dev`, func(k string) string { return env[k] })
	for _, want := range []string{
		`C:\Users\dev\AppData\Local\Programs\OpenAI\Codex\bin`,
		`C:\Users\dev\AppData\Local\agy\bin`,
		`C:\Users\dev\AppData\Local\cursor-agent`,
		`C:\Users\dev\AppData\Local\kiro\bin`,
	} {
		if !slices.Contains(dirs, want) {
			t.Errorf("CommonWindowsCLIDirs missing %q", want)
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
	got := MergeWindowsPATHEXT(".EXE;.JS")
	for _, ext := range []string{".EXE", ".JS", ".CMD", ".BAT", ".COM"} {
		if !strings.Contains(strings.ToUpper(got), ext) {
			t.Fatalf("expected %q in PATHEXT %q", ext, got)
		}
	}
	if MergeWindowsPATHEXT("") == "" {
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
