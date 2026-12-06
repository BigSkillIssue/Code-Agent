package arch_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// modFile is the part of `go mod edit -json` the module rules look at.
type modFile struct {
	Require []struct {
		Path     string
		Indirect bool
	}
	Replace []json.RawMessage
	Tool    []json.RawMessage
}

// TestGoModRequirements closes the back doors around the import check: a replace directive can make any
// path (even a dotless one) resolve to foreign code, and a tool directive pulls in a module without an import.
func TestGoModRequirements(t *testing.T) {
	var mod modFile
	if err := json.Unmarshal(goCommand(t, "mod", "edit", "-json"), &mod); err != nil {
		t.Fatalf("parse go mod edit -json: %v", err)
	}
	for _, problem := range goModProblems(mod) {
		t.Error(problem)
	}
}

// TestGoModRules feeds the go.mod check a file that breaks every rule, since the real one breaks none.
func TestGoModRules(t *testing.T) {
	var mod modFile
	data := `{"Require": [
		{"Path": "golang.org/x/crypto", "Version": "v0.1.0"},
		{"Path": "golang.org/x/term", "Version": "v0.1.0", "Indirect": true},
		{"Path": "evil", "Version": "v0.0.0"}],
	  "Replace": [{"Old": {"Path": "evil"}, "New": {"Path": "../evil"}}],
	  "Tool": [{"Path": "example.com/gen"}]}`
	if err := json.Unmarshal([]byte(data), &mod); err != nil {
		t.Fatal(err)
	}
	got := goModProblems(mod)
	want := []string{
		`go.mod requires "evil" directly: only golang.org/x/crypto, golang.org/x/sys are allowed`,
		"go.mod has 1 replace directive(s): replacements could swap in any code",
		"go.mod has 1 tool directive(s): tools are modules outside the allowed list",
	}
	if !slices.Equal(got, want) {
		t.Errorf("goModProblems =\n%q\nwant\n%q", got, want)
	}
}

// TestNoWorkspace makes sure no go.work above the module changes how it resolves.
func TestNoWorkspace(t *testing.T) {
	if work := strings.TrimSpace(string(goCommand(t, "env", "GOWORK"))); work != "" && work != "off" {
		t.Errorf("GOWORK is %s: a workspace can replace modules, so the module must build on its own", work)
	}
}

// TestNoNestedModules fails on a go.mod or go.work below the root: the go command would treat that tree
// as a module of its own, and the import and go.mod checks here would not see it.
func TestNoNestedModules(t *testing.T) {
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && p != "go.mod" && (d.Name() == "go.mod" || d.Name() == "go.work") {
			t.Errorf("%s: no nested modules or workspaces in forge-web/go", filepath.ToSlash(p))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
}

// goModProblems lists every way mod breaks the module rules.
func goModProblems(mod modFile) []string {
	var problems []string
	for _, r := range mod.Require {
		if !r.Indirect && !slices.Contains(allowedModules, r.Path) {
			problems = append(problems, fmt.Sprintf("go.mod requires %q directly: only %s are allowed",
				r.Path, strings.Join(allowedModules, ", ")))
		}
	}
	if n := len(mod.Replace); n > 0 {
		problems = append(problems, fmt.Sprintf("go.mod has %d replace directive(s): replacements could swap in any code", n))
	}
	if n := len(mod.Tool); n > 0 {
		problems = append(problems, fmt.Sprintf("go.mod has %d tool directive(s): tools are modules outside the allowed list", n))
	}
	return problems
}

// stdPackages asks the go command for the standard library, so a dotless import path counts only if the
// toolchain really ships it.
func stdPackages(t *testing.T) map[string]bool {
	t.Helper()
	std := map[string]bool{}
	for _, p := range strings.Fields(string(goCommand(t, "list", "std"))) {
		std[p] = true
	}
	if !std["fmt"] {
		t.Fatal("go list std does not list fmt")
	}
	return std
}

// goCommand runs the go command in the module root; go test puts its own toolchain first in PATH.
func goCommand(t *testing.T, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	out, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) {
			stderr = exitErr.Stderr
		}
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr)
	}
	return out
}
