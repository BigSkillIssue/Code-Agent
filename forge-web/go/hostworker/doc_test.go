package hostworker_test

import (
	"go/parser"
	"go/token"
	"testing"
)

// TestPackageDoc is the skeleton's smoke test: the package builds, and its doc.go says what it is for,
// so the cards that fill it in start from a stated purpose.
func TestPackageDoc(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "doc.go", nil, parser.ParseComments|parser.PackageClauseOnly)
	if err != nil {
		t.Fatalf("parse doc.go: %v", err)
	}
	if file.Name.Name != "hostworker" {
		t.Errorf("package name = %q, want %q", file.Name.Name, "hostworker")
	}
	if file.Doc == nil || len(file.Doc.Text()) < 20 {
		t.Errorf("doc.go has no package comment")
	}
}
