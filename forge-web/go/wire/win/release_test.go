package win_test

// release_files from forge_winworker/wire.py (decision 4: in wire/win, a slice so the order is stable), and
// the parameter checks of test_winworker.py::test_the_steps_and_checks_on_their_own.

import (
	"reflect"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/win"
)

func TestReleaseFiles(t *testing.T) {
	want := []win.ReleaseFile{
		{Name: "Shop-win-Setup.exe", Required: true},
		{Name: "Shop-win-Portable.zip", Required: true},
		{Name: "Shop-1.0.3-full.nupkg", Required: true},
		{Name: "releases.win.json", Required: true},
		{Name: "assets.win.json", Required: false},
		{Name: "RELEASES", Required: false},
	}
	if got := win.ReleaseFiles("Shop", "1.0.3"); !reflect.DeepEqual(got, want) {
		t.Errorf("ReleaseFiles = %+v, want %+v", got, want)
	}
	first, second := win.ReleaseFiles("Lehm", "2.0.0"), win.ReleaseFiles("Lehm", "2.0.0")
	first[0].Name = "changed"
	if second[0].Name != "Lehm-win-Setup.exe" {
		t.Errorf("ReleaseFiles shares its slice between calls")
	}
}

func TestTheStepsChecks(t *testing.T) {
	build := win.BuildParams{Version: "1.0.7.0", Title: "Shop", Platform: win.X64}
	if build.Validate() == nil {
		t.Errorf("version 1.0.7.0 passed: Velopack wants three parts")
	}
	pack := win.PackParams{Version: "1.0.7", Title: "Shop", PackID: "../Shop", Platform: win.X64}
	if pack.Validate() == nil {
		t.Errorf("pack_id ../Shop passed")
	}
}
