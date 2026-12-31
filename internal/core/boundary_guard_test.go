package core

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

// coreLegacyFileAllowlist locks any legacy_*.go files inside internal/core.
// It is empty by design; do not add new legacy_*.go files in internal/core.
var coreLegacyFileAllowlist = map[string]bool{}

// coreHarnessLegacyRefAllowlist is a strict one-way ratchet of per-file
// references to harness.Legacy* symbols inside internal/core (including tests
// and type-alias re-exports). Counts may only decrease.
var coreHarnessLegacyRefAllowlist = map[string]int{
	"engine.go":                   3,
	"journal.go":                  12,
	"journal_events.go":           26,
	"journal_test.go":             23,
	"session_import_sync_test.go": 3,
}

var skippedCoreGuardDirs = map[string]bool{
	".git":       true,
	".worktrees": true,
	"vendor":     true,
}

func scanCoreLegacyBoundary(coreDir string, fileAllowlist map[string]bool, refAllowlist map[string]int) ([]boundaryViolation, error) {
	fset := token.NewFileSet()
	seenLegacyFiles := map[string]bool{}
	refLines := map[string][]int{}
	var violations []boundaryViolation

	err := filepath.WalkDir(coreDir, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if filePath != coreDir && skippedCoreGuardDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") {
			return nil
		}

		relPath, err := filepath.Rel(coreDir, filePath)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relPath)

		if strings.HasPrefix(name, "legacy_") {
			seenLegacyFiles[rel] = true
			if !fileAllowlist[rel] {
				violations = append(violations, boundaryViolation{
					File:   rel,
					Reason: "unlisted legacy_*.go source file in internal/core; do not add new legacy_* files",
				})
			}
		}

		file, err := parser.ParseFile(fset, filePath, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", rel, err)
		}

		aliases, dotImport := corePackageImportAliases(file, harnessRootImport)
		if len(aliases) == 0 && !dotImport {
			return nil
		}
		if lines := coreLegacySymbolLines(fset, file, aliases, dotImport); len(lines) > 0 {
			refLines[rel] = lines
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	var missingFiles []string
	for rel := range fileAllowlist {
		if !seenLegacyFiles[rel] {
			missingFiles = append(missingFiles, rel)
		}
	}
	sort.Strings(missingFiles)
	for _, rel := range missingFiles {
		violations = append(violations, boundaryViolation{
			File:   rel,
			Reason: "allowlisted legacy_*.go file no longer exists; remove it from coreLegacyFileAllowlist",
		})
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
		firstLine := 0
		if actual > 0 {
			firstLine = lines[0]
		}
		switch {
		case !listed && actual > 0:
			violations = append(violations, boundaryViolation{
				File:   rel,
				Line:   firstLine,
				Reason: fmt.Sprintf("unlisted file references harness.Legacy* at lines %s (actual=%d allowed=0)", coreFormatLineList(lines), actual),
			})
		case listed && actual > allowed:
			violations = append(violations, boundaryViolation{
				File:   rel,
				Line:   firstLine,
				Reason: fmt.Sprintf("harness.Legacy* reference count exceeds allowlist ceiling at lines %s (actual=%d allowed=%d)", coreFormatLineList(lines), actual, allowed),
			})
		case listed && actual == 0:
			violations = append(violations, boundaryViolation{
				File:   rel,
				Reason: fmt.Sprintf("allowlisted file has no harness.Legacy* references left; remove it from coreHarnessLegacyRefAllowlist (actual=0 allowed=%d)", allowed),
			})
		case listed && actual < allowed:
			violations = append(violations, boundaryViolation{
				File:   rel,
				Line:   firstLine,
				Reason: fmt.Sprintf("harness.Legacy* reference count dropped below allowlist ceiling at lines %s; tighten coreHarnessLegacyRefAllowlist (actual=%d allowed=%d)", coreFormatLineList(lines), actual, allowed),
			})
		}
	}

	return violations, nil
}

func corePackageImportAliases(file *ast.File, targetImport string) (aliases map[string]bool, dotImport bool) {
	defaultAlias := path.Base(targetImport)
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != targetImport {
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

func coreLegacySymbolLines(fset *token.FileSet, file *ast.File, aliases map[string]bool, dotImport bool) []int {
	var lines []int
	isLegacy := func(name string) bool {
		return strings.HasPrefix(name, "Legacy")
	}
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
				if isLegacy(n.Sel.Name) {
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
			if dotImport && isLegacy(n.Name) {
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

func coreFormatLineList(lines []int) string {
	parts := make([]string, len(lines))
	for i, line := range lines {
		parts[i] = strconv.Itoa(line)
	}
	return strings.Join(parts, ",")
}

func TestEngineHarnessLegacyGuard(t *testing.T) {
	root := repoRootForBoundaryGuard(t)
	violations, err := scanCoreLegacyBoundary(filepath.Join(root, "internal", "core"), coreLegacyFileAllowlist, coreHarnessLegacyRefAllowlist)
	if err != nil {
		t.Fatalf("scanCoreLegacyBoundary: %v", err)
	}
	if len(violations) > 0 {
		var lines []string
		for _, v := range violations {
			if v.Line > 0 {
				lines = append(lines, v.File+":"+strconv.Itoa(v.Line)+": "+v.Reason)
			} else {
				lines = append(lines, v.File+": "+v.Reason)
			}
		}
		t.Fatalf("internal/core legacy boundary violations:\n%s", strings.Join(lines, "\n"))
	}
}

func TestEngineHarnessLegacyGuardRules(t *testing.T) {
	write := func(root, rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	root := t.TempDir()
	// Skipped directories must be ignored.
	write(root, ".worktrees/nested/legacy_skip.go", "package core\n")
	write(root, "vendor/dep/legacy_skip.go", "package core\n")
	// Clean file: comments, strings, unrelated package, struct field/key named LegacyEvent.
	write(root, "clean.go", `package core

import "cove/internal/harness"

// harness.LegacyEvent comment ignored
var msg = "harness.LegacyEventText"
type S struct { LegacyEvent int }
var _ = S{LegacyEvent: 1}
var _ = harness.Event{}
func f(s S) int { return s.LegacyEvent }
`)
	// New legacy_*.go file.
	write(root, "legacy_new.go", "package core\n")
	// Unlisted direct ref.
	write(root, "direct.go", `package core

import "cove/internal/harness"

var _ = harness.LegacyEvent{Kind: harness.LegacyEventText}
`)
	// Unlisted test file with import alias and type alias re-export.
	write(root, "alias_test.go", `package core

import h "cove/internal/harness"

type Event = h.LegacyEvent
const Deny = h.LegacyApprovalDeny
`)
	// Dot import.
	write(root, "dot.go", `package core

import . "cove/internal/harness"

var _ = LegacyEvent{Kind: LegacyEventDone}
`)
	// Over ceiling.
	write(root, "over.go", `package core

import "cove/internal/harness"

var _ = harness.LegacyEventText
var _ = harness.LegacyEventDone
`)
	// Under ceiling.
	write(root, "under.go", `package core

import "cove/internal/harness"

var _ = harness.LegacyEventText
`)
	// Zero remaining.
	write(root, "zero.go", `package core

import "cove/internal/harness"

var _ = harness.Event{}
`)
	// Exact match.
	write(root, "exact.go", `package core

import "cove/internal/harness"

var _ = harness.LegacyEventText
`)

	allowFiles := map[string]bool{
		"legacy_missing.go": true,
	}
	allowRefs := map[string]int{
		"over.go":    1,
		"under.go":   3,
		"zero.go":    1,
		"missing.go": 2,
		"exact.go":   1,
	}
	violations, err := scanCoreLegacyBoundary(root, allowFiles, allowRefs)
	if err != nil {
		t.Fatalf("scanCoreLegacyBoundary: %v", err)
	}
	var lines []string
	for _, v := range violations {
		lines = append(lines, fmt.Sprintf("%s:%d: %s", v.File, v.Line, v.Reason))
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"legacy_new.go:0:",
		"legacy_missing.go:0:",
		"direct.go:5:",
		"actual=2 allowed=0",
		"alias_test.go:5:",
		"dot.go:5:",
		"over.go:5:",
		"actual=2 allowed=1",
		"under.go:5:",
		"actual=1 allowed=3",
		"zero.go:0:",
		"actual=0 allowed=1",
		"missing.go:0:",
		"actual=0 allowed=2",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected diagnostic %q in:\n%s", want, joined)
		}
	}
	for _, clean := range []string{"clean.go", "exact.go", "legacy_skip.go"} {
		if strings.Contains(joined, clean) {
			t.Errorf("unexpected diagnostic for %q in:\n%s", clean, joined)
		}
	}
	if len(violations) != 9 {
		t.Errorf("expected 9 violations, got %d:\n%s", len(violations), joined)
	}
}
