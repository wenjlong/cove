package proc

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const mockWSL = `C:\Windows\System32\wsl.exe`

const mockWSLProbe = "shell startup output\ncove-wsl\x00Mock Linux\x00/usr/bin:/home/mock/nvm/bin\x00/home/mock\x00codex\x00/home/mock/nvm/bin/codex\x00claude\x00/home/mock/.local/bin/claude\x00opencode\x00/home/mock/.local/bin/opencode\x00dsh\x00/home/mock/.local/bin/dsh\x00\x00"

func TestParseWSLCLIsIgnoresShellAliasesAndIncompleteOutput(t *testing.T) {
	bins := []string{"codex", "claude"}
	for _, output := range []string{
		"WSL has no default distribution",
		"cove-wsl\x00Mock Linux\x00/usr/bin\x00/home/mock\x00codex\x00/usr/bin/codex",
		"cove-wsl\x00Mock Linux\x00/usr/bin\x00/home/mock\x00codex\x00codex is an alias\x00claude\x00claude\x00\x00",
	} {
		if got := ParseWSLCLIs(mockWSL, output, bins); len(got) != 0 {
			t.Fatalf("accepted invalid discovery output %q: %v", output, got)
		}
	}
}

func TestWSLRunRequestUsesLinuxPaths(t *testing.T) {
	found := ParseWSLCLIs(mockWSL, mockWSLProbe, []string{"codex"})
	cli := found["codex"].CLI
	const worktree = `\\wsl$\Mock Linux\home\mock\sample repo`
	const attachment = worktree + `\sample image.png`
	req := WSLRequest{
		WorktreePath:  worktree,
		Images:        []string{attachment},
		AddDirs:       []string{worktree + `\other`},
		Prompt:        "Inspect the example.\n\n[Attached image: " + attachment + "]",
		ReplaceImages: true,
	}
	linux, run, err := cli.LinuxRequest(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	const linuxRepo = "/home/mock/sample repo"
	if linux.WorktreePath != linuxRepo || linux.Images[0] != linuxRepo+"/sample image.png" || linux.AddDirs[0] != linuxRepo+"/other" || !strings.Contains(linux.Prompt, "[Attached image: "+linux.Images[0]+"]") {
		t.Fatalf("Linux request = %+v", linux)
	}
	if run.HostDir != worktree || run.Images[0] != linuxRepo+"/sample image.png" {
		t.Fatalf("WSLRun = %+v", run)
	}
	if req.Images[0] != attachment {
		t.Fatalf("request mutated: %+v", req)
	}
	if _, err := cli.WorkDir(`\\wsl.localhost\Other Linux\home\sample`); err == nil {
		t.Fatal("accepted a worktree in a different distribution")
	}
}

func TestWSLProbeLoadsUserShellPATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the synthetic WSL launcher is a POSIX script")
	}
	root := t.TempDir()
	launcher := writeWSLTestScript(t, filepath.Join(root, "wsl"), `shift 3; exec "$@"`)
	shell := writeWSLTestScript(t, filepath.Join(root, "shell"), `export PATH="$MOCK_WSL_BIN:/usr/bin:/bin"; exec /bin/sh -c "$2"`)
	bin := writeWSLTestScript(t, filepath.Join(root, "codex"), `exit 0`)
	writeWSLTestScript(t, filepath.Join(root, "node"), `exit 0`)
	zcode := filepath.Join(root, "zcode.cjs")
	if err := os.WriteFile(zcode, []byte("// mock ZCode script\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOCK_WSL_BIN", root)
	t.Setenv("WSL_DISTRO_NAME", "Mock Linux")
	t.Setenv("SHELL", shell)
	t.Setenv("HOME", root)
	found := ProbeWSLCLIs(t.Context(), launcher, []string{"codex", "zcode"})
	codex := found["codex"]
	if codex.Path != bin || codex.CLI == nil || !strings.HasPrefix(codex.CLI.PathEnv, root+":") {
		t.Fatalf("codex = %+v", codex)
	}
	if got := found["zcode"].Path; got != zcode {
		t.Fatalf("zcode path = %q, want %q", got, zcode)
	}
}

func TestWSLWindowsPathsUseDistroMounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the synthetic WSL launcher is a POSIX script")
	}
	root := t.TempDir()
	launcher := writeWSLTestScript(t, filepath.Join(root, "wsl"), `shift 5; exec "$@"`)
	writeWSLTestScript(t, filepath.Join(root, "wslpath"), `
[ "$1 $2" = '-a -u' ] || exit 1
case "$3" in
  'C:\mock repo') printf '%s\n' '/vol/c/mock repo' ;;
  'D:\image.png') printf '%s\n' '/vol/d/image.png' ;;
  *) exit 1 ;;
esac`)
	wsl := WSLCLI{Launcher: launcher, Distro: "Mock Linux", PathEnv: root + ":/usr/bin:/bin"}
	got, err := wsl.LinuxPaths(t.Context(), []string{`C:\mock repo`, `/home/mock/other`, `D:\image.png`})
	want := []string{"/vol/c/mock repo", "/home/mock/other", "/vol/d/image.png"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("paths = %q, %v, want %q", got, err, want)
	}
	keepHost, run, err := wsl.LinuxRequest(t.Context(), WSLRequest{WorktreePath: `C:\mock repo`, Images: []string{`D:\image.png`}})
	if err != nil || !slices.Equal(keepHost.Images, []string{`D:\image.png`}) || !slices.Equal(run.Images, []string{"/vol/d/image.png"}) {
		t.Fatalf("request = %+v, run = %+v, err = %v", keepHost, run, err)
	}
}

func TestWSLEnvPreservesUnrelatedMappingsAndExportsOverrides(t *testing.T) {
	got := WSLEnv("MOCK_HOME/p:OPENCODE_PERMISSION/u", []string{"OPENCODE_PERMISSION=allow"})
	want := "WSLENV=MOCK_HOME/p:COVE_HOOK_URL:COVE_THREAD_ID:OPENCODE_PERMISSION"
	if got != want {
		t.Fatalf("WSLEnv = %q, want %q", got, want)
	}
}

func TestWSLLinuxRequestFallsBackToHome(t *testing.T) {
	cli := &WSLCLI{Launcher: mockWSL, Distro: "Mock Linux", Home: "/home/mock"}
	linux, _, err := cli.LinuxRequest(t.Context(), WSLRequest{WorktreePath: ""})
	if err != nil {
		t.Fatal(err)
	}
	if linux.WorktreePath != cli.Home {
		t.Fatalf("WorktreePath = %q, want %q", linux.WorktreePath, cli.Home)
	}
	if got := firstNonEmpty(" \t\n ", cli.Home); got != cli.Home {
		t.Fatalf("firstNonEmpty(whitespace, home) = %q, want %q", got, cli.Home)
	}
	if got := firstNonEmpty(" /keep ", cli.Home); got != " /keep " {
		t.Fatalf("firstNonEmpty(padded, home) = %q, want %q", got, " /keep ")
	}
	if got := firstNonEmpty("   ", "\t"); got != "" {
		t.Fatalf("firstNonEmpty(whitespace, whitespace) = %q, want empty", got)
	}
}

func writeWSLTestScript(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}
