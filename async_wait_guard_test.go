package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// timeSleepAllowlist is a strict one-way ratchet of per-file time.Sleep call
// counts across *_test.go files (paths normalized with forward slashes relative
// to the repository root). Counts may only decrease: lower or delete entries
// whenever sleeps are removed; never add new files or increase existing counts.
var timeSleepAllowlist = map[string]int{
	"internal/agent/antigravity_acp_test.go":   1,
	"internal/bots/bots_test.go":               3,
	"internal/bots/feishu_test.go":             1,
	"internal/bots/observability_test.go":      1,
	"internal/core/commands_test.go":           1,
	"internal/core/core_test.go":               4,
	"internal/core/ports_test.go":              1,
	"internal/remote/bots_api_test.go":         6,
	"internal/remote/pty_test.go":              2,
	"internal/remote/relay_test.go":            2,
	"internal/remote/remote_test.go":           1,
	"internal/remote/resident_bots_test.go":    1,
	"internal/remote/resident_upgrade_test.go": 1,
	"internal/ui/app_test.go":                  3,
	"internal/ui/attachments_test.go":          1,
	"internal/ui/bots_test.go":                 5,
	"internal/ui/remote_bridge_test.go":        3,
}

var runHandleDoneExemptFiles = map[string]bool{
	// Intentional capture of th.RunHandle.Done() for session release in fixture code.
	"internal/ui/desktop_turn_fixture_test.go": true,
}

var skippedTestGuardDirs = map[string]bool{
	".git":       true,
	".worktrees": true,
	"vendor":     true,
}

func TestAsyncTestWaitGuard(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	violations, err := scanAsyncWaitViolations(root, timeSleepAllowlist, runHandleDoneExemptFiles)
	if err != nil {
		t.Fatalf("scan async wait violations: %v", err)
	}
	for _, v := range violations {
		t.Error(v)
	}
}

func TestAsyncTestWaitGuardRules(t *testing.T) {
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
		writeFile(t, root, ".worktrees/nested/bad_test.go", "package p\nimport \"time\"\nfunc TestX() { time.Sleep(0) }\n")
		writeFile(t, root, "vendor/dep/bad_test.go", "package p\nimport \"time\"\nfunc TestX() { time.Sleep(0) }\n")
		writeFile(t, root, ".git/hooks/bad_test.go", "package p\nimport \"time\"\nfunc TestX() { time.Sleep(0) }\n")
		writeFile(t, root, "internal/ui/ok_test.go", "package p\nfunc TestX() {}\n")

		violations, err := scanAsyncWaitViolations(root, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(violations) != 0 {
			t.Fatalf("expected no violations, got: %v", violations)
		}
	})

	t.Run("flags RunHandle.Done in internal/ui except exempt file", func(t *testing.T) {
		root := t.TempDir()
		src := "package coveui\ntype T struct{ RunHandle *H }\ntype H struct{}\nfunc (*H) Done() <-chan struct{} { return nil }\nfunc TestBad(th *T) { <-th.RunHandle.Done() }\n"
		writeFile(t, root, "internal/ui/bad_test.go", src)
		writeFile(t, root, "internal/ui/desktop_turn_fixture_test.go", src)
		writeFile(t, root, "internal/ui/ctx_test.go", "package coveui\nimport \"context\"\nfunc TestOK(ctx context.Context) { <-ctx.Done() }\n")
		writeFile(t, root, "internal/other/other_test.go", src)

		violations, err := scanAsyncWaitViolations(root, nil, runHandleDoneExemptFiles)
		if err != nil {
			t.Fatal(err)
		}
		if len(violations) != 1 {
			t.Fatalf("expected 1 violation, got %d: %v", len(violations), violations)
		}
		if !strings.Contains(violations[0], "internal/ui/bad_test.go:5") || !strings.Contains(violations[0], "RunHandle.Done()") {
			t.Fatalf("unexpected violation message: %s", violations[0])
		}
	})

	t.Run("flags same-function aliases of RunHandle.Done in internal/ui", func(t *testing.T) {
		root := t.TempDir()
		src := `package coveui
type T struct{ RunHandle *H }
type H struct{}
func (*H) Done() <-chan struct{} { return nil }
func start() (*H, error) { return nil, nil }
func TestShortDecl(th *T) {
	h := th.RunHandle
	<-h.Done()
}
func TestAssign(th *T) {
	var h *H
	h = th.RunHandle
	<-h.Done()
}
func TestVarSpec(th *T) {
	var h = th.RunHandle
	<-h.Done()
}
func TestClosureCapture(th *T) {
	h := th.RunHandle
	_ = func() { <-h.Done() }
}
func TestNonRunHandle() {
	handle, _ := start()
	<-handle.Done()
}
func TestShadowedParam(th *T, other *H) {
	h := th.RunHandle
	_ = func(h *H) { <-h.Done() }
	_ = h
	_ = other
}
func TestReassigned(th *T, other *H) {
	h := th.RunHandle
	h = other
	<-h.Done()
}
`
		writeFile(t, root, "internal/ui/alias_test.go", src)
		writeFile(t, root, "internal/ui/desktop_turn_fixture_test.go", src)
		writeFile(t, root, "internal/other/alias_test.go", src)

		violations, err := scanAsyncWaitViolations(root, nil, runHandleDoneExemptFiles)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(violations, "\n")
		wantLines := []string{
			"internal/ui/alias_test.go:8:",
			"internal/ui/alias_test.go:13:",
			"internal/ui/alias_test.go:17:",
			"internal/ui/alias_test.go:21:",
		}
		for _, want := range wantLines {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected violation %q in:\n%s", want, joined)
			}
		}
		if len(violations) != len(wantLines) {
			t.Fatalf("expected %d violations, got %d:\n%s", len(wantLines), len(violations), joined)
		}
	})

	t.Run("enforces one-way time.Sleep ratchet", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "pkg/unlisted_test.go", "package pkg\nimport \"time\"\nfunc TestA() { time.Sleep(0) }\n")
		writeFile(t, root, "pkg/aliased_test.go", "package pkg\nimport tm \"time\"\nfunc TestB() { tm.Sleep(0) }\n")
		writeFile(t, root, "pkg/over_test.go", "package pkg\nimport \"time\"\nfunc TestC() {\n\ttime.Sleep(0)\n\ttime.Sleep(0)\n}\n")
		writeFile(t, root, "pkg/under_test.go", "package pkg\nimport \"time\"\nfunc TestD() { time.Sleep(0) }\n")
		writeFile(t, root, "pkg/zero_test.go", "package pkg\nfunc TestE() {}\n")
		writeFile(t, root, "pkg/exact_test.go", "package pkg\nimport \"time\"\nfunc TestF() { time.Sleep(0) }\n")

		allow := map[string]int{
			"pkg/over_test.go":    1,
			"pkg/under_test.go":   3,
			"pkg/zero_test.go":    1,
			"pkg/missing_test.go": 2,
			"pkg/exact_test.go":   1,
		}
		violations, err := scanAsyncWaitViolations(root, allow, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantSubstrings := []string{
			"pkg/unlisted_test.go:3",
			"pkg/aliased_test.go:3",
			"pkg/over_test.go",
			"actual=2 allowed=1",
			"pkg/under_test.go",
			"actual=1 allowed=3",
			"pkg/zero_test.go",
			"actual=0 allowed=1",
			"pkg/missing_test.go",
			"actual=0 allowed=2",
		}
		joined := strings.Join(violations, "\n")
		for _, want := range wantSubstrings {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected diagnostic %q in:\n%s", want, joined)
			}
		}
		if strings.Contains(joined, "pkg/exact_test.go") {
			t.Errorf("exact allowlisted file should not fail:\n%s", joined)
		}
		if len(violations) != 6 {
			t.Errorf("expected 6 violations, got %d:\n%s", len(violations), joined)
		}
	})
}

func scanAsyncWaitViolations(root string, sleepAllowlist map[string]int, exemptRunHandle map[string]bool) ([]string, error) {
	fset := token.NewFileSet()
	sleepLines := map[string][]int{}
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
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}

		relPath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relPath)

		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", rel, err)
		}

		timeAliases, dotTime := timeImportAliases(file)
		checkRunHandle := strings.HasPrefix(rel, "internal/ui/") && !exemptRunHandle[rel]

		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if isTimeSleepCall(call, timeAliases, dotTime) {
				sleepLines[rel] = append(sleepLines[rel], fset.Position(call.Pos()).Line)
			}
			return true
		})
		if checkRunHandle {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				walkRunHandleDone(fn.Body, map[string]bool{}, func(call *ast.CallExpr) {
					pos := fset.Position(call.Pos())
					violations = append(violations, fmt.Sprintf("%s:%d: desktop UI test must not call RunHandle.Done(); wait on observable state via frameUntil or waitUntil", rel, pos.Line))
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var files []string
	for rel := range sleepLines {
		seen[rel] = true
		files = append(files, rel)
	}
	for rel := range sleepAllowlist {
		if !seen[rel] {
			files = append(files, rel)
		}
	}
	sort.Strings(files)

	for _, rel := range files {
		lines := sleepLines[rel]
		slices.Sort(lines)
		actual := len(lines)
		allowed, listed := sleepAllowlist[rel]
		switch {
		case !listed && actual > 0:
			violations = append(violations, fmt.Sprintf("%s:%s: unlisted file calls time.Sleep (actual=%d allowed=0)", rel, formatLineList(lines), actual))
		case listed && actual > allowed:
			violations = append(violations, fmt.Sprintf("%s:%s: time.Sleep count exceeds allowlist ceiling (actual=%d allowed=%d)", rel, formatLineList(lines), actual, allowed))
		case listed && actual == 0:
			violations = append(violations, fmt.Sprintf("%s: allowlisted file has no time.Sleep calls left; remove it from timeSleepAllowlist (actual=0 allowed=%d)", rel, allowed))
		case listed && actual < allowed:
			violations = append(violations, fmt.Sprintf("%s:%s: time.Sleep count dropped below allowlist ceiling; tighten timeSleepAllowlist (actual=%d allowed=%d)", rel, formatLineList(lines), actual, allowed))
		}
	}

	return violations, nil
}

func timeImportAliases(file *ast.File) (aliases map[string]bool, dotImport bool) {
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != "time" {
			continue
		}
		if imp.Name == nil {
			if aliases == nil {
				aliases = map[string]bool{}
			}
			aliases["time"] = true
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

func isTimeSleepCall(call *ast.CallExpr, aliases map[string]bool, dotImport bool) bool {
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		if fun.Sel.Name != "Sleep" {
			return false
		}
		ident, ok := fun.X.(*ast.Ident)
		return ok && aliases[ident.Name]
	case *ast.Ident:
		return dotImport && fun.Name == "Sleep"
	default:
		return false
	}
}

func isRunHandleExpr(expr ast.Expr, aliases map[string]bool) bool {
	switch x := expr.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name == "RunHandle"
	case *ast.Ident:
		return aliases[x.Name]
	default:
		return false
	}
}

func isRunHandleDoneCall(call *ast.CallExpr, aliases map[string]bool) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Done" {
		return false
	}
	return isRunHandleExpr(sel.X, aliases)
}

func shadowFieldList(aliases map[string]bool, list *ast.FieldList) {
	if list == nil {
		return
	}
	for _, field := range list.List {
		for _, name := range field.Names {
			delete(aliases, name.Name)
		}
	}
}

func walkRunHandleDone(node ast.Node, aliases map[string]bool, onViolation func(*ast.CallExpr)) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.FuncLit:
			inner := maps.Clone(aliases)
			if inner == nil {
				inner = map[string]bool{}
			}
			if x.Type != nil {
				shadowFieldList(inner, x.Type.Params)
				shadowFieldList(inner, x.Type.Results)
			}
			walkRunHandleDone(x.Body, inner, onViolation)
			return false
		case *ast.AssignStmt:
			for _, rhs := range x.Rhs {
				walkRunHandleDone(rhs, aliases, onViolation)
			}
			for _, lhs := range x.Lhs {
				walkRunHandleDone(lhs, aliases, onViolation)
			}
			if len(x.Lhs) == len(x.Rhs) {
				updates := make(map[string]bool, len(x.Lhs))
				for i := range x.Lhs {
					ident, ok := x.Lhs[i].(*ast.Ident)
					if !ok || ident.Name == "_" {
						continue
					}
					updates[ident.Name] = isRunHandleExpr(x.Rhs[i], aliases)
				}
				for name, isAlias := range updates {
					if isAlias {
						aliases[name] = true
					} else {
						delete(aliases, name)
					}
				}
			}
			return false
		case *ast.ValueSpec:
			for _, val := range x.Values {
				walkRunHandleDone(val, aliases, onViolation)
			}
			if len(x.Names) == len(x.Values) {
				updates := make(map[string]bool, len(x.Names))
				for i, ident := range x.Names {
					if ident.Name == "_" {
						continue
					}
					updates[ident.Name] = isRunHandleExpr(x.Values[i], aliases)
				}
				for name, isAlias := range updates {
					if isAlias {
						aliases[name] = true
					} else {
						delete(aliases, name)
					}
				}
			}
			return false
		case *ast.CallExpr:
			if isRunHandleDoneCall(x, aliases) {
				onViolation(x)
			}
			return true
		}
		return true
	})
}

func formatLineList(lines []int) string {
	parts := make([]string, len(lines))
	for i, line := range lines {
		parts[i] = strconv.Itoa(line)
	}
	return strings.Join(parts, ",")
}
