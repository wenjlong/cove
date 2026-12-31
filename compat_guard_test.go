package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const harnessPackageImport = "cove/internal/harness"

// legacySourceFileAllowlist locks the remaining legacy_*.go files across the
// repository. This is a strict one-way set: never add new entries; remove each
// entry as soon as the corresponding file is deleted or renamed.
var legacySourceFileAllowlist = map[string]bool{
	"internal/harness/legacy_questions.go":   true,
	"internal/harness/legacy_text_blocks.go": true,
	"internal/harness/legacy_tools.go":       true,
	"internal/harness/legacy_turn_stream.go": true,
	"internal/harness/legacy_types.go":       true,
	"internal/remote/legacy_runs.go":         true,
	"internal/remote/legacy_runs_test.go":    true,
}

// harnessLegacyRefAllowlist is a strict one-way ratchet of per-file references
// to harness.Legacy* symbols (LegacyEvent, LegacyEventKind,
// LegacyApprovalDecision, and their constants) across production code, tests,
// and type-alias re-exports. Counts may only decrease: tighten or delete
// entries whenever references are removed; never add files or raise counts.
var harnessLegacyRefAllowlist = map[string]int{
	"internal/agent/harness_aliases.go":         29,
	"internal/core/engine.go":                   3,
	"internal/core/journal.go":                  12,
	"internal/core/journal_events.go":           26,
	"internal/core/journal_test.go":             23,
	"internal/core/session_import_sync_test.go": 3,
}

func TestLegacyCompatGuard(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	violations, err := scanLegacyCompatViolations(root, legacySourceFileAllowlist, harnessLegacyRefAllowlist)
	if err != nil {
		t.Fatalf("scan legacy compat violations: %v", err)
	}
	for _, v := range violations {
		t.Error(v)
	}
}

func TestLegacyCompatGuardRules(t *testing.T) {
	writeFile := func(t *testing.T, root, rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	t.Run("skips nested worktrees vendor and git", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, ".worktrees/nested/legacy_extra.go", "package p\n")
		writeFile(t, root, "vendor/dep/legacy_extra.go", "package p\n")
		writeFile(t, root, ".git/hooks/legacy_extra.go", "package p\n")
		writeFile(t, root, "internal/clean/ok.go", "package clean\n\nimport \"cove/internal/harness\"\n\nvar _ = harness.Event{}\n")

		violations, err := scanLegacyCompatViolations(root, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(violations) != 0 {
			t.Fatalf("expected no violations, got: %v", violations)
		}
	})

	t.Run("enforces one-way legacy_*.go file allowlist", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "internal/foo/legacy_allowed.go", "package foo\n")
		writeFile(t, root, "internal/foo/legacy_new.go", "package foo\n")
		writeFile(t, root, "internal/foo/legacy_new_test.go", "package foo\n")
		writeFile(t, root, "internal/foo/clean.go", "package foo\n")

		allowFiles := map[string]bool{
			"internal/foo/legacy_allowed.go": true,
			"internal/foo/legacy_deleted.go": true,
		}
		violations, err := scanLegacyCompatViolations(root, allowFiles, nil)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(violations, "\n")
		for _, want := range []string{
			"internal/foo/legacy_new.go",
			"internal/foo/legacy_new_test.go",
			"internal/foo/legacy_deleted.go",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected diagnostic for %q in:\n%s", want, joined)
			}
		}
		for _, clean := range []string{"internal/foo/legacy_allowed.go", "internal/foo/clean.go"} {
			if strings.Contains(joined, clean) {
				t.Errorf("unexpected diagnostic for %q in:\n%s", clean, joined)
			}
		}
		if len(violations) != 3 {
			t.Errorf("expected 3 violations, got %d:\n%s", len(violations), joined)
		}
	})

	t.Run("enforces harness.Legacy* ratchet across prod test alias and dot imports", func(t *testing.T) {
		root := t.TempDir()
		// Clean file: comments, strings, unrelated package, struct field/key named LegacyEvent.
		writeFile(t, root, "pkg/clean.go", `package pkg

import (
	"cove/internal/harness"
	"cove/internal/other"
)

// harness.LegacyEvent comment ignored
var msg = "harness.LegacyEventText"
type S struct { LegacyEvent int }
var _ = S{LegacyEvent: 1}
var _ = other.LegacyEvent{}
var _ = harness.Event{}
func f(s S) int { return s.LegacyEvent }
`)
		// Unlisted prod file with direct refs.
		writeFile(t, root, "pkg/unlisted.go", `package pkg

import "cove/internal/harness"

var _ = harness.LegacyEvent{Kind: harness.LegacyEventText}
var _ harness.LegacyApprovalDecision = harness.LegacyApprovalDeny
`)
		// Unlisted test file with import alias.
		writeFile(t, root, "pkg/aliased_test.go", `package pkg

import h "cove/internal/harness"

func TestX() {
	_ = h.LegacyEventKind(h.LegacyEventDone)
}
`)
		// Unlisted type-alias re-export file.
		writeFile(t, root, "pkg/reexport.go", `package pkg

import h "cove/internal/harness"

type Event = h.LegacyEvent
const Allow = h.LegacyApprovalAllowOnce
`)
		// Dot-imported file.
		writeFile(t, root, "pkg/dot.go", `package pkg

import . "cove/internal/harness"

var _ = LegacyEvent{Kind: LegacyEventToolStart}
type Opt struct { LegacyMode *int }
var _ = Opt{LegacyMode: nil}
`)
		// Over ceiling.
		writeFile(t, root, "pkg/over.go", `package pkg

import "cove/internal/harness"

var _ = harness.LegacyEventText
var _ = harness.LegacyEventDone
`)
		// Under ceiling.
		writeFile(t, root, "pkg/under.go", `package pkg

import "cove/internal/harness"

var _ = harness.LegacyEventText
`)
		// Zero remaining.
		writeFile(t, root, "pkg/zero.go", `package pkg

import "cove/internal/harness"

var _ = harness.Event{}
`)
		// Exact match.
		writeFile(t, root, "pkg/exact.go", `package pkg

import "cove/internal/harness"

var _ = harness.LegacyEventText
`)

		allowRefs := map[string]int{
			"pkg/over.go":    1,
			"pkg/under.go":   3,
			"pkg/zero.go":    1,
			"pkg/missing.go": 2,
			"pkg/exact.go":   1,
		}
		violations, err := scanLegacyCompatViolations(root, nil, allowRefs)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(violations, "\n")
		for _, want := range []string{
			"pkg/unlisted.go:5,5,6,6:",
			"actual=4 allowed=0",
			"pkg/aliased_test.go:6,6:",
			"actual=2 allowed=0",
			"pkg/reexport.go:5,6:",
			"actual=2 allowed=0",
			"pkg/dot.go:5,5:",
			"actual=2 allowed=0",
			"pkg/over.go:5,6:",
			"actual=2 allowed=1",
			"pkg/under.go:5:",
			"actual=1 allowed=3",
			"pkg/zero.go:",
			"actual=0 allowed=1",
			"pkg/missing.go:",
			"actual=0 allowed=2",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected diagnostic %q in:\n%s", want, joined)
			}
		}
		for _, clean := range []string{"pkg/clean.go", "pkg/exact.go"} {
			if strings.Contains(joined, clean) {
				t.Errorf("unexpected diagnostic for %q in:\n%s", clean, joined)
			}
		}
		if len(violations) != 8 {
			t.Errorf("expected 8 violations, got %d:\n%s", len(violations), joined)
		}
	})
}

func scanLegacyCompatViolations(root string, fileAllowlist map[string]bool, refAllowlist map[string]int) ([]string, error) {
	fset := token.NewFileSet()
	seenLegacyFiles := map[string]bool{}
	refLines := map[string][]int{}
	var violations []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != root && skippedTestGuardDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") {
			return nil
		}

		relPath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relPath)

		if strings.HasPrefix(name, "legacy_") {
			seenLegacyFiles[rel] = true
			if !fileAllowlist[rel] {
				violations = append(violations, fmt.Sprintf("%s: unlisted legacy_*.go source file; do not add new legacy_* files", rel))
			}
		}

		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", rel, err)
		}

		aliases, dotImport := packageImportAliases(file, harnessPackageImport)
		if len(aliases) == 0 && !dotImport {
			return nil
		}
		lines := findLegacyPackageSymbolLines(fset, file, aliases, dotImport)
		if len(lines) > 0 {
			refLines[rel] = lines
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	var missingLegacyFiles []string
	for rel := range fileAllowlist {
		if !seenLegacyFiles[rel] {
			missingLegacyFiles = append(missingLegacyFiles, rel)
		}
	}
	sort.Strings(missingLegacyFiles)
	for _, rel := range missingLegacyFiles {
		violations = append(violations, fmt.Sprintf("%s: allowlisted legacy_*.go file no longer exists; remove it from legacySourceFileAllowlist", rel))
	}

	seenRefFiles := map[string]bool{}
	var files []string
	for rel := range refLines {
		seenRefFiles[rel] = true
		files = append(files, rel)
	}
	for rel := range refAllowlist {
		if !seenRefFiles[rel] {
			files = append(files, rel)
		}
	}
	sort.Strings(files)

	for _, rel := range files {
		lines := refLines[rel]
		slices.Sort(lines)
		actual := len(lines)
		allowed, listed := refAllowlist[rel]
		switch {
		case !listed && actual > 0:
			violations = append(violations, fmt.Sprintf("%s:%s: unlisted file references harness.Legacy* (actual=%d allowed=0)", rel, formatLineList(lines), actual))
		case listed && actual > allowed:
			violations = append(violations, fmt.Sprintf("%s:%s: harness.Legacy* reference count exceeds allowlist ceiling (actual=%d allowed=%d)", rel, formatLineList(lines), actual, allowed))
		case listed && actual == 0:
			violations = append(violations, fmt.Sprintf("%s: allowlisted file has no harness.Legacy* references left; remove it from harnessLegacyRefAllowlist (actual=0 allowed=%d)", rel, allowed))
		case listed && actual < allowed:
			violations = append(violations, fmt.Sprintf("%s:%s: harness.Legacy* reference count dropped below allowlist ceiling; tighten harnessLegacyRefAllowlist (actual=%d allowed=%d)", rel, formatLineList(lines), actual, allowed))
		}
	}

	return violations, nil
}

func packageImportAliases(file *ast.File, targetImport string) (aliases map[string]bool, dotImport bool) {
	defaultAlias := path.Base(targetImport)
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != targetImport {
			continue
		}
		if imp.Name == nil {
			if aliases == nil {
				aliases = map[string]bool{}
			}
			aliases[defaultAlias] = true
			continue
		}
		switch imp.Name.Name {
		case "_":
		case ".":
			dotImport = true
		default:
			if aliases == nil {
				aliases = map[string]bool{}
			}
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, dotImport
}

func isHarnessLegacySymbol(name string) bool {
	return strings.HasPrefix(name, "Legacy")
}

func findLegacyPackageSymbolLines(fset *token.FileSet, file *ast.File, aliases map[string]bool, dotImport bool) []int {
	var lines []int
	var walk func(node ast.Node)
	walk = func(node ast.Node) {
		if node == nil {
			return
		}
		switch n := node.(type) {
		case *ast.ImportSpec, *ast.BranchStmt:
			return
		case *ast.SelectorExpr:
			if ident, ok := n.X.(*ast.Ident); ok && aliases[ident.Name] {
				if isHarnessLegacySymbol(n.Sel.Name) {
					lines = append(lines, fset.Position(n.Sel.Pos()).Line)
				}
				return
			}
			walk(n.X)
		case *ast.KeyValueExpr:
			walk(n.Value)
		case *ast.Field:
			walk(n.Type)
		case *ast.FuncDecl:
			if n.Recv != nil {
				walk(n.Recv)
			}
			if n.Type != nil {
				walk(n.Type)
			}
			if n.Body != nil {
				walk(n.Body)
			}
		case *ast.LabeledStmt:
			if n.Stmt != nil {
				walk(n.Stmt)
			}
		case *ast.TypeSpec:
			if n.TypeParams != nil {
				walk(n.TypeParams)
			}
			if n.Type != nil {
				walk(n.Type)
			}
		case *ast.ValueSpec:
			if n.Type != nil {
				walk(n.Type)
			}
			for _, v := range n.Values {
				walk(v)
			}
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE {
				for _, lhs := range n.Lhs {
					walk(lhs)
				}
			}
			for _, rhs := range n.Rhs {
				walk(rhs)
			}
		case *ast.Ident:
			if dotImport && isHarnessLegacySymbol(n.Name) {
				lines = append(lines, fset.Position(n.Pos()).Line)
			}
		default:
			ast.Inspect(node, func(child ast.Node) bool {
				if child == nil || child == node {
					return true
				}
				walk(child)
				return false
			})
		}
	}
	walk(file)
	return lines
}
