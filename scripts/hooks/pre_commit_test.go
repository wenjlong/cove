package hooks_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func requireHookTools(t *testing.T) (shPath, gitPath, gofmtPath, hookPath string) {
	t.Helper()
	var err error
	shPath, err = exec.LookPath("sh")
	if err != nil {
		t.Skipf("sh not found in PATH: %v", err)
	}
	gitPath, err = exec.LookPath("git")
	if err != nil {
		t.Skipf("git not found in PATH: %v", err)
	}
	gofmtPath, err = exec.LookPath("gofmt")
	if err != nil {
		t.Skipf("gofmt not found in PATH: %v", err)
	}
	hookPath, err = filepath.Abs("pre-commit")
	if err != nil {
		t.Fatalf("resolve hook path: %v", err)
	}
	return shPath, gitPath, gofmtPath, hookPath
}

func initTempRepo(t *testing.T, gitPath string) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, gitPath, dir, "init")
	runGit(t, gitPath, dir, "config", "user.name", "Test User")
	runGit(t, gitPath, dir, "config", "user.email", "test@example.com")
	return dir
}

func runGit(t *testing.T, gitPath, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(gitPath, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeFile(t *testing.T, repoDir, relPath, content string) {
	t.Helper()
	full := filepath.Join(repoDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func runHook(t *testing.T, shPath, hookPath, repoDir string) (string, error) {
	t.Helper()
	cmd := exec.Command(shPath, hookPath)
	cmd.Dir = repoDir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestPreCommitHook_UnformattedStagedGoFileFails(t *testing.T) {
	shPath, gitPath, _, hookPath := requireHookTools(t)
	repo := initTempRepo(t, gitPath)

	writeFile(t, repo, "bad.go", "package main\nfunc main(){println(1)}\n")
	runGit(t, gitPath, repo, "add", "bad.go")

	out, err := runHook(t, shPath, hookPath, repo)
	if err == nil {
		t.Fatalf("expected non-zero exit for unformatted staged Go file, got nil (output: %q)", out)
	}
	if !strings.Contains(out, "bad.go") {
		t.Errorf("expected output to mention bad.go, got:\n%s", out)
	}
	if !strings.Contains(out, "gofmt -w") {
		t.Errorf("expected output to include gofmt -w hint, got:\n%s", out)
	}
}

func TestPreCommitHook_NoStagedGoFilesPasses(t *testing.T) {
	shPath, gitPath, _, hookPath := requireHookTools(t)
	repo := initTempRepo(t, gitPath)

	writeFile(t, repo, "README.md", "# hello\n")
	runGit(t, gitPath, repo, "add", "README.md")

	if out, err := runHook(t, shPath, hookPath, repo); err != nil {
		t.Fatalf("expected exit 0 with no staged Go files, got %v:\n%s", err, out)
	}
}

func TestPreCommitHook_FormattedStagedGoFilePasses(t *testing.T) {
	shPath, gitPath, _, hookPath := requireHookTools(t)
	repo := initTempRepo(t, gitPath)

	writeFile(t, repo, "good.go", "package main\n\nfunc main() { println(1) }\n")
	runGit(t, gitPath, repo, "add", "good.go")

	if out, err := runHook(t, shPath, hookPath, repo); err != nil {
		t.Fatalf("expected exit 0 for formatted staged Go file, got %v:\n%s", err, out)
	}
}

func TestPreCommitHook_IgnoresUnstagedUnformattedGoFile(t *testing.T) {
	shPath, gitPath, _, hookPath := requireHookTools(t)
	repo := initTempRepo(t, gitPath)

	writeFile(t, repo, "good.go", "package main\n\nfunc main() { println(1) }\n")
	runGit(t, gitPath, repo, "add", "good.go")
	writeFile(t, repo, "untracked_bad.go", "package main\nfunc helper(){println(2)}\n")

	if out, err := runHook(t, shPath, hookPath, repo); err != nil {
		t.Fatalf("expected unstaged unformatted Go file to be ignored, got %v:\n%s", err, out)
	}
}

func TestPreCommitHook_PartiallyStagedUsesIndex(t *testing.T) {
	shPath, gitPath, _, hookPath := requireHookTools(t)
	repo := initTempRepo(t, gitPath)

	// Stage formatted content, then leave unformatted edits unstaged -> should pass.
	writeFile(t, repo, "partial.go", "package main\n\nfunc main() { println(1) }\n")
	runGit(t, gitPath, repo, "add", "partial.go")
	writeFile(t, repo, "partial.go", "package main\nfunc main(){println(1)}\n")

	if out, err := runHook(t, shPath, hookPath, repo); err != nil {
		t.Fatalf("expected formatted staged blob to pass despite unformatted working tree, got %v:\n%s", err, out)
	}

	// Stage unformatted content, then format working tree without re-staging -> should fail.
	writeFile(t, repo, "partial.go", "package main\nfunc main(){println(2)}\n")
	runGit(t, gitPath, repo, "add", "partial.go")
	writeFile(t, repo, "partial.go", "package main\n\nfunc main() { println(2) }\n")

	out, err := runHook(t, shPath, hookPath, repo)
	if err == nil {
		t.Fatalf("expected unformatted staged blob to fail despite formatted working tree, got nil (output: %q)", out)
	}
	if !strings.Contains(out, "partial.go") {
		t.Errorf("expected output to mention partial.go, got:\n%s", out)
	}
}

func TestPreCommitHook_FilenameWithSpacesAndMissingNewline(t *testing.T) {
	shPath, gitPath, _, hookPath := requireHookTools(t)
	repo := initTempRepo(t, gitPath)

	rel := "dir with spaces/my file.go"
	// Valid Go code except missing the final trailing newline.
	writeFile(t, repo, rel, "package main\n\nfunc main() { println(1) }")
	runGit(t, gitPath, repo, "add", rel)

	out, err := runHook(t, shPath, hookPath, repo)
	if err == nil {
		t.Fatalf("expected non-zero exit for %q missing trailing newline, got nil (output: %q)", rel, out)
	}
	if !strings.Contains(out, rel) {
		t.Errorf("expected output to mention %q, got:\n%s", rel, out)
	}
}

func TestPreCommitHook_DeletedGoFileIgnored(t *testing.T) {
	shPath, gitPath, _, hookPath := requireHookTools(t)
	repo := initTempRepo(t, gitPath)

	writeFile(t, repo, "gone.go", "package main\nfunc gone(){}\n")
	runGit(t, gitPath, repo, "add", "gone.go")
	runGit(t, gitPath, repo, "commit", "--no-verify", "-m", "add gone")
	runGit(t, gitPath, repo, "rm", "gone.go")

	if out, err := runHook(t, shPath, hookPath, repo); err != nil {
		t.Fatalf("expected deleted Go file to be ignored, got %v:\n%s", err, out)
	}
}

func TestPreCommitHook_ViaGitCoreHooksPath(t *testing.T) {
	_, gitPath, gofmtPath, hookPath := requireHookTools(t)
	repo := initTempRepo(t, gitPath)
	hooksDir := filepath.ToSlash(filepath.Dir(hookPath))

	writeFile(t, repo, "cmd.go", "package main\nfunc main(){println(1)}\n")
	runGit(t, gitPath, repo, "add", "cmd.go")

	cmd := exec.Command(gitPath, "-c", "core.hooksPath="+hooksDir, "commit", "-m", "should fail")
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected git commit to fail via core.hooksPath hook, got nil:\n%s", out)
	}
	if !strings.Contains(string(out), "cmd.go") {
		t.Errorf("expected git commit output to mention cmd.go, got:\n%s", out)
	}

	fmtCmd := exec.Command(gofmtPath, "-w", filepath.Join(repo, "cmd.go"))
	if fmtOut, err := fmtCmd.CombinedOutput(); err != nil {
		t.Fatalf("gofmt -w failed: %v\n%s", err, fmtOut)
	}
	runGit(t, gitPath, repo, "add", "cmd.go")
	runGit(t, gitPath, repo, "-c", "core.hooksPath="+hooksDir, "commit", "-m", "should pass")
}
