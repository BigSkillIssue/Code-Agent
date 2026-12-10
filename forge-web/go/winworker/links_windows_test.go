//go:build windows

package winworker_test

// Junctions: Go's Lstat does not call them symbolic links, but they lead out of the job's folder just the
// same (Python: Path.is_junction), so LinksIn names them and PlainFile refuses what lies behind one.

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
}

func TestLinksInFindsJunctions(t *testing.T) {
	job := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), "secret")
	writeFile(t, filepath.Join(job, "publish", "Shop.exe"), "MZ")
	junction(t, filepath.Join(job, "publish", "secrets"), outside)
	links, err := winworker.LinksIn(job)
	if err != nil || !reflect.DeepEqual(links, []string{filepath.Join(job, "publish", "secrets")}) {
		t.Errorf("LinksIn = %q, %v; want the junction, not followed", links, err)
	}
}

func TestPlainFileRefusesJunctions(t *testing.T) {
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "res-1.json"), `{"ok": true}`)
	control := filepath.Join(t.TempDir(), ".device")
	junction(t, control, outside)
	if data, ok := winworker.PlainFile(filepath.Join(control, "res-1.json"), 100); ok || data != nil {
		t.Errorf("PlainFile behind a junction = %q, want refused", data)
	}
	if _, ok := winworker.PlainFile(control, 100); ok {
		t.Errorf("PlainFile of a junction passed")
	}
	if _, err := os.Stat(filepath.Join(control, "res-1.json")); err != nil {
		t.Fatalf("the junction does not work: %v", err)
	}
}

func TestZipAppLeavesJunctionsOut(t *testing.T) {
	dir := t.TempDir()
	publish := filepath.Join(dir, "publish")
	writeFile(t, filepath.Join(publish, "Shop.exe"), "MZ")
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), "secret")
	junction(t, filepath.Join(publish, "outside"), outside)
	if _, err := winworker.ZipApp(publish, "", filepath.Join(dir, "app.zip")); err != nil {
		t.Fatal(err)
	}
	if names := zipNames(t, filepath.Join(dir, "app.zip")); len(names) != 1 {
		t.Errorf("entries = %v, want only app/Shop.exe", names)
	}
}
