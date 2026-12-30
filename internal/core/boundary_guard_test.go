package core

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	forbiddenAgentImport     = "cove/internal/" + "agent"
	harnessRootImport        = "cove/internal/harness"
	forbiddenHarnessCompat   = harnessRootImport + "/compat"
	allowedHarnessTestHelper = harnessRootImport + "/harnesstest"
)

var forbiddenHarnessIDs = map[string]bool{
	"claude":      true,
	"codex":       true,
	"antigravity": true,
	"opencode":    true,
	"hermes":      true,
	"zcode":       true,
	"pi":          true,
	"grok":        true,
	"mimocode":    true,
	"kimi":        true,
	"dsh":         true,
	"droid":       true,
	"ohmypi":      true,
	"codebuddy":   true,
	"cursor":      true,
	"copilot":     true,
	"qwen":        true,
	"kiro":        true,
	"cline":       true,
}

type boundaryViolation struct {
	File   string
	Line   int
	Reason string
}

// scanCoreBoundary enforces that internal/core never imports the old agent
// implementation (including tests) and that production Engine code never
// branches on a hardcoded Harness ID.
func scanCoreBoundary(coreDir string) ([]boundaryViolation, error) {
	var violations []boundaryViolation
	fset := token.NewFileSet()
	err := filepath.WalkDir(coreDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if parseErr != nil {
			return parseErr
		}
		rel, relErr := filepath.Rel(coreDir, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		isTest := strings.HasSuffix(path, "_test.go")
		for _, imp := range file.Imports {
			importPath, unquoteErr := strconv.Unquote(imp.Path.Value)
			if unquoteErr != nil {
				continue
			}
			if importPath == forbiddenAgentImport || strings.HasPrefix(importPath, forbiddenAgentImport+"/") {
				violations = append(violations, boundaryViolation{
					File:   rel,
					Line:   fset.Position(imp.Pos()).Line,
					Reason: "imports forbidden old agent implementation " + importPath,
				})
				continue
			}
			if importPath == forbiddenHarnessCompat || strings.HasPrefix(importPath, forbiddenHarnessCompat+"/") {
				violations = append(violations, boundaryViolation{
					File:   rel,
					Line:   fset.Position(imp.Pos()).Line,
					Reason: "imports removed legacy harness compat package " + importPath,
				})
				continue
			}
			if strings.HasPrefix(importPath, harnessRootImport+"/") {
				if isTest && (importPath == allowedHarnessTestHelper || strings.HasPrefix(importPath, allowedHarnessTestHelper+"/")) {
					continue
				}
				violations = append(violations, boundaryViolation{
					File:   rel,
					Line:   fset.Position(imp.Pos()).Line,
					Reason: "imports non-root harness subpackage " + importPath + " (core talks only to " + harnessRootImport + ")",
				})
			}
		}
		if isTest {
			return nil
		}
		ast.Inspect(file, func(node ast.Node) bool {
			lit, ok := node.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, unquoteErr := strconv.Unquote(lit.Value)
			if unquoteErr != nil {
				return true
			}
			if forbiddenHarnessIDs[strings.ToLower(strings.TrimSpace(value))] {
				violations = append(violations, boundaryViolation{
					File:   rel,
					Line:   fset.Position(lit.Pos()).Line,
					Reason: "hardcodes Harness ID " + strconv.Quote(value) + " in production Engine code",
				})
			}
			return true
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(violations, func(i, j int) bool {
		if violations[i].File != violations[j].File {
			return violations[i].File < violations[j].File
		}
		return violations[i].Line < violations[j].Line
	})
	return violations, nil
}

func repoRootForBoundaryGuard(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repository root from %s", dir)
		}
		dir = parent
	}
}

func TestEngineHarnessBoundaryGuard(t *testing.T) {
	root := repoRootForBoundaryGuard(t)
	violations, err := scanCoreBoundary(filepath.Join(root, "internal", "core"))
	if err != nil {
		t.Fatalf("scanCoreBoundary: %v", err)
	}
	if len(violations) > 0 {
		var lines []string
		for _, v := range violations {
			lines = append(lines, v.File+":"+strconv.Itoa(v.Line)+": "+v.Reason)
		}
		t.Fatalf("internal/core boundary violations:\n%s", strings.Join(lines, "\n"))
	}
}

func TestEngineHarnessBoundaryGuardRules(t *testing.T) {
	write := func(root, rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	root := t.TempDir()
	write(root, "clean.go", `package core

import "cove/internal/harness"

func resolve(reg harness.Registry, raw string) (harness.Adapter, error) {
	return reg.Resolve(raw)
}
`)
	badImport := "cove/internal/" + "agent"
	write(root, "import_bad.go", fmt.Sprintf("package core\n\nimport %q\n\nvar _ = 1\n", badImport))
	write(root, "import_bad_test.go", fmt.Sprintf("package core\n\nimport %q\n\nvar _ = 1\n", badImport))
	write(root, "branch_bad.go", `package core

func isClaude(provider string) bool {
	return provider == "claude"
}
`)
	write(root, "switch_bad.go", `package core

func label(id string) string {
	switch id {
	case "codex":
		return "Codex"
	}
	return ""
}
`)
	write(root, "test_fixture_literal_test.go", `package core

var providerFixture = "claude"
`)
	write(root, "harness_compat.go", fmt.Sprintf("package core\n\nimport %q\n\nvar _ = compat.Event{}\n", forbiddenHarnessCompat))
	write(root, "harness_subpkg.go", fmt.Sprintf("package core\n\nimport %q\n\nvar _ = harnesstest.TurnScript{}\n", allowedHarnessTestHelper))
	write(root, "harness_compat_test.go", fmt.Sprintf("package core\n\nimport %q\n\nvar _ = compat.Event{}\n", forbiddenHarnessCompat))
	write(root, "harness_helper_test.go", fmt.Sprintf("package core\n\nimport %q\n\nvar _ = harnesstest.TurnScript{}\n", allowedHarnessTestHelper))
	write(root, "harness_unknown_subpkg_test.go", fmt.Sprintf("package core\n\nimport %q\n\nvar _ = future.X\n", harnessRootImport+"/future"))

	violations, err := scanCoreBoundary(root)
	if err != nil {
		t.Fatalf("scanCoreBoundary: %v", err)
	}
	joined := strings.Join(func() []string {
		out := make([]string, 0, len(violations))
		for _, v := range violations {
			out = append(out, v.File+": "+v.Reason)
		}
		return out
	}(), "\n")
	for _, want := range []string{
		"import_bad.go",
		"import_bad_test.go",
		"branch_bad.go",
		"switch_bad.go",
		"harness_compat.go",
		"harness_subpkg.go",
		"harness_compat_test.go",
		"harness_unknown_subpkg_test.go",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected violation for %s, got:\n%s", want, joined)
		}
	}
	for _, wantClean := range []string{"clean.go", "test_fixture_literal_test.go", "harness_helper_test.go"} {
		if strings.Contains(joined, wantClean) {
			t.Errorf("unexpected violation for clean file %s:\n%s", wantClean, joined)
		}
	}
}
