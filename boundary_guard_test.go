package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type listedPackage struct {
	ImportPath     string   `json:"ImportPath"`
	Dir            string   `json:"Dir"`
	Imports        []string `json:"Imports"`
	Deps           []string `json:"Deps"`
	CgoFiles       []string `json:"CgoFiles"`
	IgnoredGoFiles []string `json:"IgnoredGoFiles"`
	TestImports    []string `json:"TestImports"`
	XTestImports   []string `json:"XTestImports"`
	Error          *struct {
		Err string `json:"Err"`
	} `json:"Error"`
}

func findCGOImporters(pkgs []listedPackage) ([]string, error) {
	fset := token.NewFileSet()
	var violations []string
	for _, pkg := range pkgs {
		if slices.Contains(pkg.Imports, "C") {
			violations = append(violations, fmt.Sprintf("%s imports \"C\"", pkg.ImportPath))
		}
		if slices.Contains(pkg.Deps, "C") {
			violations = append(violations, fmt.Sprintf("%s transitively depends on \"C\"", pkg.ImportPath))
		}
		if len(pkg.CgoFiles) > 0 {
			violations = append(violations, fmt.Sprintf("%s has cgo files: %s", pkg.ImportPath, strings.Join(pkg.CgoFiles, ", ")))
		}
		if slices.Contains(pkg.TestImports, "C") || slices.Contains(pkg.XTestImports, "C") {
			violations = append(violations, fmt.Sprintf("%s tests import \"C\"", pkg.ImportPath))
		}
		for _, name := range pkg.IgnoredGoFiles {
			path := filepath.Join(pkg.Dir, name)
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return nil, fmt.Errorf("parse ignored file %s: %w", path, err)
			}
			for _, imp := range file.Imports {
				unquoted, err := strconv.Unquote(imp.Path.Value)
				if err == nil && unquoted == "C" {
					violations = append(violations, fmt.Sprintf("%s (%s) imports \"C\"", pkg.ImportPath, name))
				}
			}
		}
	}
	return violations, nil
}

func loadListedPackages(patterns ...string) ([]listedPackage, error) {
	args := append([]string{"list", "-e", "-json"}, patterns...)
	out, err := exec.Command("go", args...).Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, exitErr.Stderr)
		}
		return nil, fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var pkgs []listedPackage
	for {
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		pkgs = append(pkgs, pkg)
	}
	return pkgs, nil
}

func TestFindCGOImporters(t *testing.T) {
	cgoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cgoDir, "cgo_only.go"), []byte("package fake\n\nimport \"C\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cgoDir, "other_os.go"), []byte("//go:build darwin\n\npackage fake\n\nimport \"fmt\"\nvar _ = fmt.Sprint\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pkgs := []listedPackage{
		{
			ImportPath: "cove/internal/clean",
			Dir:        cgoDir,
			Imports:    []string{"fmt"},
			Deps:       []string{"fmt", "os"},
			IgnoredGoFiles: []string{
				"other_os.go",
			},
		},
		{
			ImportPath: "cove/internal/direct",
			Imports:    []string{"C", "fmt"},
		},
		{
			ImportPath: "cove/internal/transitive",
			Deps:       []string{"fmt", "C"},
		},
		{
			ImportPath: "cove/internal/cgofiles",
			CgoFiles:   []string{"bridge.go"},
		},
		{
			ImportPath:  "cove/internal/testimport",
			TestImports: []string{"C"},
		},
		{
			ImportPath:   "cove/internal/xtestimport",
			XTestImports: []string{"C"},
		},
		{
			ImportPath:     "cove/internal/ignoredcgo",
			Dir:            cgoDir,
			IgnoredGoFiles: []string{"cgo_only.go"},
		},
	}

	violations, err := findCGOImporters(pkgs)
	if err != nil {
		t.Fatalf("findCGOImporters returned error: %v", err)
	}
	joined := strings.Join(violations, "\n")
	for _, want := range []string{
		"cove/internal/direct",
		"cove/internal/transitive",
		"cove/internal/cgofiles",
		"cove/internal/testimport",
		"cove/internal/xtestimport",
		"cove/internal/ignoredcgo",
		"cgo_only.go",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected violation mentioning %q, got:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "cove/internal/clean") {
		t.Errorf("unexpected violation for clean package:\n%s", joined)
	}
}

func TestModuleIsPureGo(t *testing.T) {
	pkgs, err := loadListedPackages("./...")
	if err != nil {
		t.Fatalf("load module packages: %v", err)
	}
	if len(pkgs) == 0 {
		t.Fatal("expected at least one package for ./...")
	}
	violations, err := findCGOImporters(pkgs)
	if err != nil {
		t.Fatalf("inspect CGO imports: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("Cove must remain pure Go without importing \"C\":\n%s", strings.Join(violations, "\n"))
	}
	for _, pkg := range pkgs {
		if pkg.Error != nil {
			t.Fatalf("go list error for %s: %s", pkg.ImportPath, pkg.Error.Err)
		}
	}
}

func findForbiddenDeps(pkgs []listedPackage, forbidden ...string) []string {
	isForbidden := func(dep string) bool {
		for _, f := range forbidden {
			if dep == f || strings.HasPrefix(dep, f+"/") {
				return true
			}
		}
		return false
	}
	var violations []string
	for _, pkg := range pkgs {
		seen := make(map[string]bool)
		check := func(kind string, deps []string) {
			for _, dep := range deps {
				if isForbidden(dep) && !seen[dep] {
					seen[dep] = true
					violations = append(violations, fmt.Sprintf("%s %s %q", pkg.ImportPath, kind, dep))
				}
			}
		}
		check("imports", pkg.Imports)
		check("transitively depends on", pkg.Deps)
		check("test-imports", pkg.TestImports)
		check("test-imports", pkg.XTestImports)
	}
	return violations
}

func TestFindForbiddenDeps(t *testing.T) {
	pkgs := []listedPackage{
		{
			ImportPath: "cove/internal/components",
			Imports:    []string{"github.com/egoist/mygo/ui"},
			Deps:       []string{"github.com/egoist/mygo/ui", "cove/internal/uitools"},
		},
		{
			ImportPath: "cove/internal/components_bad_direct",
			Imports:    []string{"cove/internal/ui"},
		},
		{
			ImportPath: "cove/internal/components_bad_transitive",
			Deps:       []string{"cove/internal/ui"},
		},
		{
			ImportPath: "cove/internal/components_bad_subpkg",
			Deps:       []string{"cove/internal/ui/internal"},
		},
		{
			ImportPath:  "cove/internal/components_bad_test",
			TestImports: []string{"cove/internal/ui"},
		},
	}

	violations := findForbiddenDeps(pkgs, "cove/internal/ui")
	joined := strings.Join(violations, "\n")
	for _, want := range []string{
		"cove/internal/components_bad_direct",
		"cove/internal/components_bad_transitive",
		"cove/internal/components_bad_subpkg",
		"cove/internal/components_bad_test",
		"cove/internal/ui",
		"cove/internal/ui/internal",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected violation mentioning %q, got:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "cove/internal/components ") || strings.Contains(joined, "uitools") {
		t.Errorf("unexpected violation for clean package:\n%s", joined)
	}
}

func TestComponentsDoesNotDependOnUI(t *testing.T) {
	pkgs, err := loadListedPackages("./internal/components/...")
	if err != nil {
		t.Fatalf("load internal/components/...: %v", err)
	}
	if len(pkgs) == 0 {
		t.Fatal("expected at least one package for ./internal/components/...")
	}
	for _, pkg := range pkgs {
		if pkg.Error != nil {
			t.Fatalf("go list error for %s: %s", pkg.ImportPath, pkg.Error.Err)
		}
	}
	if violations := findForbiddenDeps(pkgs, "cove/internal/ui"); len(violations) > 0 {
		t.Fatalf("internal/components/... must not depend on internal/ui:\n%s", strings.Join(violations, "\n"))
	}
}

type domainRef struct {
	File string
	Line int
	Name string
}

var forbiddenDomainTypes = []string{"Repo", "Thread", "ChatTab"}

func findDomainTypeRefs(filename string, src any, forbidden ...string) ([]domainRef, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filename, err)
	}
	blocked := make(map[string]bool, len(forbidden))
	for _, name := range forbidden {
		blocked[name] = true
	}

	var refs []domainRef
	record := func(ident *ast.Ident) {
		if ident != nil && blocked[ident.Name] {
			refs = append(refs, domainRef{
				File: filename,
				Line: fset.Position(ident.Pos()).Line,
				Name: ident.Name,
			})
		}
	}

	var walk func(node ast.Node, inType bool)
	walk = func(node ast.Node, inType bool) {
		if node == nil {
			return
		}
		switch n := node.(type) {
		case *ast.Ident:
			record(n)
		case *ast.TypeSpec:
			record(n.Name)
			if n.TypeParams != nil {
				walk(n.TypeParams, false)
			}
			walk(n.Type, true)
		case *ast.Field:
			// Named fields/params are identifiers for values/slots, not type declarations;
			// embedded fields (len(n.Names) == 0) reference a type via n.Type.
			walk(n.Type, true)
		case *ast.ValueSpec:
			for _, name := range n.Names {
				record(name)
			}
			walk(n.Type, true)
			for _, v := range n.Values {
				walk(v, false)
			}
		case *ast.FuncDecl:
			if n.Recv != nil {
				walk(n.Recv, false)
			}
			if n.Type != nil {
				walk(n.Type, true)
			}
			if n.Body != nil {
				walk(n.Body, false)
			}
		case *ast.ImportSpec:
			// Ignore import alias names and paths.
		case *ast.KeyValueExpr:
			// Skip struct literal field keys; inspect the value expression.
			walk(n.Value, false)
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
				walk(sel, true)
			} else {
				walk(n.Fun, false)
			}
			for _, arg := range n.Args {
				walk(arg, false)
			}
		case *ast.SelectorExpr:
			walk(n.X, false)
			if inType {
				record(n.Sel)
			}
		case *ast.LabeledStmt:
			walk(n.Stmt, false)
		case *ast.BranchStmt:
			// Ignore goto/break/continue labels.
		case *ast.StarExpr:
			walk(n.X, inType)
		case *ast.ArrayType:
			walk(n.Len, false)
			walk(n.Elt, true)
		case *ast.MapType:
			walk(n.Key, true)
			walk(n.Value, true)
		case *ast.ChanType:
			walk(n.Value, true)
		case *ast.Ellipsis:
			walk(n.Elt, true)
		case *ast.TypeAssertExpr:
			walk(n.X, false)
			walk(n.Type, true)
		case *ast.CompositeLit:
			walk(n.Type, true)
			for _, elt := range n.Elts {
				walk(elt, false)
			}
		case *ast.TypeSwitchStmt:
			walk(n.Init, false)
			walk(n.Assign, false)
			if n.Body != nil {
				for _, stmt := range n.Body.List {
					if cc, ok := stmt.(*ast.CaseClause); ok {
						for _, expr := range cc.List {
							walk(expr, true)
						}
						for _, bodyStmt := range cc.Body {
							walk(bodyStmt, false)
						}
					} else {
						walk(stmt, false)
					}
				}
			}
		case *ast.IndexExpr:
			walk(n.X, inType)
			walk(n.Index, inType)
		case *ast.IndexListExpr:
			walk(n.X, inType)
			for _, idx := range n.Indices {
				walk(idx, inType)
			}
		default:
			ast.Inspect(node, func(child ast.Node) bool {
				if child == nil || child == node {
					return true
				}
				walk(child, false)
				return false
			})
		}
	}

	walk(file, false)
	return refs, nil
}

func findDomainTypeRefsInDir(dir string, forbidden ...string) ([]domainRef, error) {
	var refs []domainRef
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		fileRefs, err := findDomainTypeRefs(path, nil, forbidden...)
		if err != nil {
			return err
		}
		refs = append(refs, fileRefs...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return refs, nil
}

func TestFindDomainTypeRefs(t *testing.T) {
	positive := `package fake

// Comment with Repo, Thread, ChatTab should be ignored.
type Repo struct{}
type Thread = string
type ChatTab interface{}

var a Repo
var b *Repo
var c []Thread
var d map[string]ChatTab
var e otherpkg.Repo

func f(r Repo) Thread {
	var _ = ChatTab(nil)
	var _ = otherpkg.Repo(nil)
	var _ = otherpkg.Thread(nil)
	var _ = otherpkg.ChatTab(nil)
	var _ = otherpkg.ChatTab{}
	var _ = any(r).(Repo)
	return ""
}

func (r *Repo) M() {}

type holder struct {
	item Repo
	Thread
}
`
	refs, err := findDomainTypeRefs("positive.go", positive, forbiddenDomainTypes...)
	if err != nil {
		t.Fatalf("findDomainTypeRefs(positive): %v", err)
	}
	wantPairs := []domainRef{
		{File: "positive.go", Line: 4, Name: "Repo"},
		{File: "positive.go", Line: 5, Name: "Thread"},
		{File: "positive.go", Line: 6, Name: "ChatTab"},
		{File: "positive.go", Line: 8, Name: "Repo"},
		{File: "positive.go", Line: 9, Name: "Repo"},
		{File: "positive.go", Line: 10, Name: "Thread"},
		{File: "positive.go", Line: 11, Name: "ChatTab"},
		{File: "positive.go", Line: 12, Name: "Repo"},
		{File: "positive.go", Line: 14, Name: "Repo"},
		{File: "positive.go", Line: 14, Name: "Thread"},
		{File: "positive.go", Line: 15, Name: "ChatTab"},
		{File: "positive.go", Line: 16, Name: "Repo"},
		{File: "positive.go", Line: 17, Name: "Thread"},
		{File: "positive.go", Line: 18, Name: "ChatTab"},
		{File: "positive.go", Line: 19, Name: "ChatTab"},
		{File: "positive.go", Line: 20, Name: "Repo"},
		{File: "positive.go", Line: 24, Name: "Repo"},
		{File: "positive.go", Line: 27, Name: "Repo"},
		{File: "positive.go", Line: 28, Name: "Thread"},
	}
	if len(refs) != len(wantPairs) {
		t.Fatalf("got %d refs %+v, want %d %+v", len(refs), refs, len(wantPairs), wantPairs)
	}
	for i, want := range wantPairs {
		if refs[i] != want {
			t.Errorf("ref[%d] = %+v, want %+v", i, refs[i], want)
		}
	}

	negative := `package fake

// Repo Thread ChatTab
/* Repo
   Thread
   ChatTab */

var s = "Repo Thread ChatTab"
var raw = ` + "`Repo Thread ChatTab`" + `

type MyRepo struct {
	Repo   string
	Thread int
}

func use(ChatTab string) string {
	obj := MyRepo{Repo: "x"}
	return obj.Repo
}
`
	negRefs, err := findDomainTypeRefs("negative.go", negative, forbiddenDomainTypes...)
	if err != nil {
		t.Fatalf("findDomainTypeRefs(negative): %v", err)
	}
	if len(negRefs) > 0 {
		t.Fatalf("expected no refs in negative snippet, got %+v", negRefs)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.go"), []byte(negative), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "skip_test.go"), []byte("package fake\ntype Repo struct{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirRefs, err := findDomainTypeRefsInDir(dir, forbiddenDomainTypes...)
	if err != nil {
		t.Fatalf("findDomainTypeRefsInDir: %v", err)
	}
	if len(dirRefs) > 0 {
		t.Fatalf("expected *_test.go to be ignored and ok.go to pass, got %+v", dirRefs)
	}
}

func TestComponentsDoesNotReferenceDomainTypes(t *testing.T) {
	refs, err := findDomainTypeRefsInDir(filepath.Join("internal", "components"), forbiddenDomainTypes...)
	if err != nil {
		t.Fatalf("inspect internal/components AST: %v", err)
	}
	if len(refs) > 0 {
		var lines []string
		for _, ref := range refs {
			lines = append(lines, fmt.Sprintf("%s:%d references Cove domain type %q", ref.File, ref.Line, ref.Name))
		}
		t.Fatalf("internal/components must remain domain-agnostic:\n%s", strings.Join(lines, "\n"))
	}
}
