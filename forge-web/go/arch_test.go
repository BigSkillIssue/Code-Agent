// Package arch_test checks the shape of the whole module: which modules it may import (AGENTS.md rule 9 for
// Go) and that the shared layers do not depend on the workers built on top of them.
package arch_test

import (
	"bufio"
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

// allowedModules are the only modules outside the standard library the Go code may import.
var allowedModules = []string{"golang.org/x/crypto", "golang.org/x/sys"}

// sharedLayers must stay free of the workers: the wire types and the crypto are what both workers (and the
// tests against the Python vectors) build on, so a dependency the other way round would be a cycle in spirit.
// devicesession is the device loop both workers run.
var sharedLayers = []string{"wire", "crypto", "devicesession"}

var workerLayers = []string{"hostworker", "winworker"}

func TestOnlyAllowedImports(t *testing.T) {
	module := modulePath(t)
	std := stdPackages(t)
	imports := moduleImports(t)
	for file, paths := range imports {
		for _, p := range paths {
			if !importAllowed(module, std, p) {
				t.Errorf("%s imports %q: only the standard library, %s and the module itself are allowed",
					file, p, strings.Join(allowedModules, ", "))
			}
		}
	}
}

func TestSharedLayersDoNotImportWorkers(t *testing.T) {
	graph := packageGraph(modulePath(t), moduleImports(t))
	for _, v := range layerViolations(graph) {
		t.Errorf("%s: the shared layers must not import the workers", v)
	}
}

// TestBothWorkersShareTheDeviceLoop: Python had it twice.
func TestBothWorkersShareTheDeviceLoop(t *testing.T) {
	graph := packageGraph(modulePath(t), moduleImports(t))
	for _, worker := range workerLayers {
		if !slices.Contains(graph[worker], "devicesession") {
			t.Errorf("%s does not import devicesession", worker)
		}
	}
}

// TestLayerRule feeds a made-up graph with an indirect violation, since the real module has none yet.
func TestLayerRule(t *testing.T) {
	graph := map[string][]string{
		"wire":                {"wire/internal/x"},
		"wire/internal/x":     {"hostworker/jobs"},
		"hostworker/jobs":     {"wire"},
		"crypto":              nil,
		"winworker":           {"wire", "crypto"},
		"cmd/forge-winworker": {"winworker"},
	}
	got := layerViolations(graph)
	want := []string{"wire depends on hostworker/jobs", "wire/internal/x depends on hostworker/jobs"}
	if strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Errorf("layerViolations = %q, want %q", got, want)
	}
}

// TestImportRules keeps the classifier honest, since the module itself imports nothing forbidden yet.
func TestImportRules(t *testing.T) {
	const module = "github.com/BigSkillIssue/Code-Agent/forge-web/go"
	std := map[string]bool{"fmt": true, "net/http": true}
	cases := map[string]bool{
		"fmt":                        true,
		"net/http":                   true,
		"golang.org/x/crypto/argon2": true,
		"golang.org/x/sys/windows":   true,
		"golang.org/x/sys":           true,
		module + "/wire":             true,
		"golang.org/x/net/http2":     false,
		"golang.org/x/cryptofake":    false,
		"github.com/spf13/cobra":     false,
		"C":                          false,
		// A dotless path is not the standard library just for lacking a dot: go.mod could replace it.
		"evil":     false,
		"net/evil": false,
	}
	for p, want := range cases {
		if got := importAllowed(module, std, p); got != want {
			t.Errorf("importAllowed(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestLayout(t *testing.T) {
	graph := packageGraph(modulePath(t), moduleImports(t))
	for _, pkg := range []string{"wire", "crypto", "devicesession", "hostworker", "winworker", "cmd/forge-hostworker", "cmd/forge-winworker"} {
		if _, ok := graph[pkg]; !ok {
			t.Errorf("package %s is missing", pkg)
		}
	}
}

// layerViolations lists, sorted, every shared-layer package that reaches a worker package.
func layerViolations(graph map[string][]string) []string {
	var violations []string
	for pkg := range graph {
		if !underAny(pkg, sharedLayers) {
			continue
		}
		for _, dep := range reachable(graph, pkg) {
			if underAny(dep, workerLayers) {
				violations = append(violations, pkg+" depends on "+dep)
			}
		}
	}
	sort.Strings(violations)
	return violations
}

// importAllowed reports whether an import path is in std (the standard library), an allowed module or the
// module itself.
func importAllowed(module string, std map[string]bool, p string) bool {
	if p == "C" {
		// cgo would break the CGO_ENABLED=0 cross-builds for three systems.
		return false
	}
	if std[p] || underModule(p, module) {
		return true
	}
	for _, m := range allowedModules {
		if underModule(p, m) {
			return true
		}
	}
	return false
}

func underModule(p, module string) bool {
	return p == module || strings.HasPrefix(p, module+"/")
}

func underAny(pkg string, roots []string) bool {
	for _, r := range roots {
		if pkg == r || strings.HasPrefix(pkg, r+"/") {
			return true
		}
	}
	return false
}

// modulePath reads the module line of go.mod.
func modulePath(t *testing.T) string {
	t.Helper()
	f, err := os.Open("go.mod")
	if err != nil {
		t.Fatalf("open go.mod: %v", err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	t.Fatal("go.mod has no module line")
	return ""
}

// moduleImports maps every Go file of the module (slash path relative to the root) to its imports. It skips
// what the go command skips too: testdata and directories starting with "." or "_". Nested modules are not
// skipped: TestNoNestedModules fails on them.
func moduleImports(t *testing.T) map[string][]string {
	t.Helper()
	imports := map[string][]string{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return skipDir(p, d.Name())
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		file, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		paths := []string{}
		for _, spec := range file.Imports {
			v, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			paths = append(paths, v)
		}
		imports[filepath.ToSlash(p)] = paths
		return nil
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
	return imports
}

func skipDir(p, name string) error {
	if p == "." {
		return nil
	}
	if name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return filepath.SkipDir
	}
	return nil
}

// packageGraph turns file imports into package-level edges inside the module, keyed by the package's
// directory relative to the module root ("." for the root).
func packageGraph(module string, imports map[string][]string) map[string][]string {
	graph := map[string][]string{}
	for file, paths := range imports {
		pkg := path.Dir(file)
		if _, ok := graph[pkg]; !ok {
			graph[pkg] = nil
		}
		for _, p := range paths {
			if rest, ok := strings.CutPrefix(p, module+"/"); ok {
				graph[pkg] = append(graph[pkg], rest)
			}
		}
	}
	return graph
}

// reachable lists every package that pkg depends on, directly or through others, in sorted order.
func reachable(graph map[string][]string, pkg string) []string {
	seen := map[string]bool{}
	stack := append([]string(nil), graph[pkg]...)
	for len(stack) > 0 {
		next := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[next] {
			continue
		}
		seen[next] = true
		stack = append(stack, graph[next]...)
	}
	deps := make([]string, 0, len(seen))
	for d := range seen {
		deps = append(deps, d)
	}
	sort.Strings(deps)
	return deps
}
