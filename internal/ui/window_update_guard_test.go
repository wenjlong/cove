package coveui

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image/color"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// allowedDirectWindowUpdates lists the only production functions in internal/ui
// permitted to call Win.Update / win.Update directly.
var allowedDirectWindowUpdates = map[string]bool{
	"(*App).postToWindow": true,
	"(*App).runOnUISync":  true,
}

func funcDeclKey(fn *ast.FuncDecl) string {
	if fn == nil {
		return ""
	}
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	recv := fn.Recv.List[0].Type
	switch t := recv.(type) {
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return "(*" + id.Name + ")." + fn.Name.Name
		}
	case *ast.Ident:
		return t.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

func isWindowExpr(expr ast.Expr) bool {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name == "Win" || x.Name == "win"
	case *ast.SelectorExpr:
		return x.Sel.Name == "Win" || x.Sel.Name == "win"
	default:
		return false
	}
}

func findDirectWindowUpdates(filename string, src any, allow map[string]bool) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var findings []string
	checkBody := func(scope string, node ast.Node) {
		if allow[scope] || node == nil {
			return
		}
		ast.Inspect(node, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Update" || !isWindowExpr(sel.X) {
				return true
			}
			pos := fset.Position(call.Pos())
			findings = append(findings, fmt.Sprintf("%s:%d: %s", filepath.Base(pos.Filename), pos.Line, scope))
			return true
		})
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			checkBody(funcDeclKey(d), d.Body)
		default:
			checkBody("<pkg>", d)
		}
	}
	slices.Sort(findings)
	return findings, nil
}

func findDirectWindowUpdatesInDir(dir string, allow map[string]bool) ([]string, error) {
	var all []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir {
				return fs.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		found, err := findDirectWindowUpdates(path, nil, allow)
		if err != nil {
			return err
		}
		all = append(all, found...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(all)
	return all, nil
}

func TestFindDirectWindowUpdates(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "flags app Win.Update in regular method",
			src: `package p
type App struct{ Win win }
type win struct{}
func (a *App) poll() { a.Win.Update(func() {}) }
`,
			want: []string{"sample.go:4: (*App).poll"},
		},
		{
			name: "flags captured local win.Update",
			src: `package p
func load(a interface{ get() interface{ Update(func()) } }) {
	win := a.get()
	go func() { win.Update(func() {}) }()
}
`,
			want: []string{"sample.go:4: load"},
		},
		{
			name: "flags nested selector Win.Update",
			src: `package p
func f(b struct{ app struct{ Win interface{ Update(func()) } } }) {
	b.app.Win.Update(func() {})
}
`,
			want: []string{"sample.go:3: f"},
		},
		{
			name: "allows intentional central dispatch and sync bridge helpers including closures",
			src: `package p
type App struct{ Win interface{ Update(func()) } }
func (a *App) postToWindow(win interface{ Update(func()) }, fn func()) {
	win.Update(fn)
}
func (a *App) runOnUISync(fn func()) {
	go func() { a.Win.Update(fn) }()
}
`,
			want: nil,
		},
		{
			name: "does not allow same method name on another receiver or top level",
			src: `package p
type Other struct{ Win interface{ Update(func()) } }
func (o *Other) postToWindow(win interface{ Update(func()) }, fn func()) { win.Update(fn) }
func postToWindow(win interface{ Update(func()) }) { win.Update(func() {}) }
`,
			want: []string{
				"sample.go:3: (*Other).postToWindow",
				"sample.go:4: postToWindow",
			},
		},
		{
			name: "ignores non-window Update calls, non-Update Win calls, comments, and strings",
			src: `package p
type model struct{}
func (m model) Update() {}
type App struct{ Win interface{ Focus(); Update(func()) } }
func (a *App) ok(m model) {
	// a.Win.Update(func() {})
	_ = "a.Win.Update(func() {})"
	m.Update()
	a.Win.Focus()
}
`,
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := findDirectWindowUpdates("sample.go", tc.src, allowedDirectWindowUpdates)
			if err != nil {
				t.Fatalf("findDirectWindowUpdates returned error: %v", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNoUnallowlistedDirectWindowUpdates(t *testing.T) {
	found, err := findDirectWindowUpdatesInDir(".", allowedDirectWindowUpdates)
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if len(found) > 0 {
		t.Fatalf("unallowlisted direct Win.Update/win.Update calls found (route via postOnUI):\n%s", strings.Join(found, "\n"))
	}
}

func TestRunOnUISyncHeadlessSemantics(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	tester.Frame()

	var insideDefer bool
	if err := app.runOnUISync(context.Background(), false, func() {
		insideDefer = app.deferSignalSync.Load()
		app.ThemeMode = 2
	}); err != nil {
		t.Fatalf("runOnUISync(mutate=false) error: %v", err)
	}
	if !insideDefer || app.deferSignalSync.Load() {
		t.Fatalf("expected deferSignalSync true only inside callback, got inside=%v after=%v", insideDefer, app.deferSignalSync.Load())
	}
	if app.ThemeMode != 2 || app.sig.themeMode.Peek() != 1 || tester.FrameRequested() {
		t.Fatalf("expected immediate mutation without signal sync or frame request: theme=%d sig=%d frameReq=%v", app.ThemeMode, app.sig.themeMode.Peek(), tester.FrameRequested())
	}

	if err := app.runOnUISync(context.Background(), true, func() {
		app.ThemeMode = 2
	}); err != nil {
		t.Fatalf("runOnUISync(mutate=true) error: %v", err)
	}
	if !tester.FrameRequested() {
		t.Fatal("expected runOnUISync(mutate=true) to queue Sync on headless UI context")
	}
	tester.Frame()
	if app.sig.themeMode.Peek() != 2 {
		t.Fatalf("expected queued Sync to update signal to 2, got %d", app.sig.themeMode.Peek())
	}
}

func TestStartPollingHeadlessSafety(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	tester.Frame()

	app.StartOverlapPolling()
	app.StartPRPolling()
	app.postOnUI(app.StartOverlapPolling)
	app.postOnUI(app.StartPRPolling)
	tester.Frame()

	if app.overlaps.timer != nil || app.prs.timer != nil {
		t.Fatalf("expected no polling timers scheduled in headless mode: overlap=%v pr=%v", app.overlaps.timer, app.prs.timer)
	}
}

func TestLoadImageHeadlessAppliesSynchronously(t *testing.T) {
	imgPath := filepath.Join(t.TempDir(), "sample.png")
	writeSolidPNG(t, imgPath, 40, 20, color.RGBA{R: 30, G: 140, B: 210, A: 255}, time.Now())

	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	tester.Frame()

	entry := app.loadLocalImage(imgPath, false)
	if !entry.done || entry.loading || entry.err != nil || entry.src == nil {
		t.Fatalf("expected synchronous headless image load, got done=%v loading=%v err=%v src=%v", entry.done, entry.loading, entry.err, entry.src)
	}
}
