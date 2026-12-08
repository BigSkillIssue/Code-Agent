package win_test

import (
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/win"
)

const project = "0123456789abcdef0123456789abcdef"

var build = object{"version": "1.2.3", "title": "Shop"}
var pack = object{"version": "1.2.3", "title": "Shop", "pack_id": "ShopApp"}
var offer = object{"id": jobID, "kind": "build", "project": project, "build": build, "timeout_s": 3600}

// TestParamsFit: each kind of job has its own parameters (JobOffer.params_fit; Python checks it only
// through the workers' behaviour, test_each_machine_refuses_the_other_kind_of_job).
func TestParamsFit(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"a build job", with(offer), true},
		{"a pack job", with(offer, "kind", "pack", "build", absent, "pack", pack), true},
		{"a pack job with build: null", with(offer, "kind", "pack", "build", nil, "pack", pack), true},
		{"a build job without build parameters", with(offer, "build", nil), false},
		{"a build job with pack parameters", with(offer, "pack", pack), false},
		{"a pack job with build parameters", with(offer, "kind", "pack", "pack", pack), false},
		{"a pack job without pack parameters", with(offer, "kind", "pack", "build", absent), false},
		{"kind sign", with(offer, "kind", "sign"), false},
	}
	for _, c := range cases {
		if err := check[win.JobOffer](c.raw); (err == nil) != c.ok {
			t.Errorf("%s: error %v, want ok=%v", c.name, err, c.ok)
		}
	}
	if len(win.JobKinds) != 2 {
		t.Errorf("JobKinds = %v, want build and pack", win.JobKinds)
	}
}

func TestJobOfferLimits(t *testing.T) {
	cases := []struct {
		field string
		value any
		ok    bool
	}{
		{"project", strings.Repeat("a", 16), true}, {"project", strings.Repeat("a", 64), true},
		{"project", strings.Repeat("a", 15), false}, {"project", strings.Repeat("a", 65), false},
		{"project", strings.ToUpper(project), false}, {"project", project + "\n", false},
		{"timeout_s", 21600, true}, {"timeout_s", 0.5, true}, {"timeout_s", 0, false}, {"timeout_s", 21600.5, false},
		{"timeout_s", absent, false}, // required, no default
		{"id", strings.Repeat("A", 32), false},
	}
	for _, c := range cases {
		if err := check[win.JobOffer](with(offer, c.field, c.value)); (err == nil) != c.ok {
			t.Errorf("%s %v: error %v, want ok=%v", c.field, c.value, err, c.ok)
		}
	}
}

func TestBuildParamsDefaults(t *testing.T) {
	got := dump[win.BuildParams](t, with(build))
	jsonEqual(t, "BuildParams", got, object{"version": "1.2.3", "platform": "x64", "title": "Shop", "pack": true})
	packed := dump[win.PackParams](t, with(pack))
	jsonEqual(t, "PackParams.platform", packed["platform"], "x64")
	if check[win.BuildParams](with(build, "platform", "x86")) == nil {
		t.Error("platform x86 is accepted")
	}
	if err := check[win.BuildParams](with(build, "platform", "arm64")); err != nil {
		t.Errorf("platform arm64 is refused: %v", err)
	}
}

// TestVersionTitleAndPackID: VERSION, TITLE and PACK_ID, with lengths in code points.
func TestVersionTitleAndPackID(t *testing.T) {
	versions := map[string]bool{
		"1.2.3": true, "12345.0.99999": true, "0.0.0": true,
		"1.2": false, "123456.1.1": false, "1.2.3.4": false, "v1.2.3": false, "1.2.3\n": false,
		// Stricter than Python: pydantic's \d takes any Unicode digit; Go takes [0-9] only.
		"١.2.3": false,
	}
	for version, ok := range versions {
		if err := check[win.BuildParams](with(build, "version", version)); (err == nil) != ok {
			t.Errorf("version %q: error %v, want ok=%v", version, err, ok)
		}
	}
	titles := map[string]bool{
		"Shop": true, "Shop’s app": true, strings.Repeat("é", 100): true, "a\x7f": true,
		strings.Repeat("é", 101): false, "": false, `a "b"`: false, "a\tb": false, "ab\n": false, "a\x00": false,
	}
	for title, ok := range titles {
		if err := check[win.BuildParams](with(build, "title", title)); (err == nil) != ok {
			t.Errorf("title %q: error %v, want ok=%v", title, err, ok)
		}
		if err := check[win.PackParams](with(pack, "title", title)); (err == nil) != ok {
			t.Errorf("pack title %q: error %v, want ok=%v", title, err, ok)
		}
	}
	ids := map[string]bool{
		"ShopApp": true, strings.Repeat("A", 40): true, "a1": true,
		strings.Repeat("A", 41): false, "1App": false, "a-b": false, "a_b": false, "ShopApp\n": false,
	}
	for id, ok := range ids {
		if err := check[win.PackParams](with(pack, "pack_id", id)); (err == nil) != ok {
			t.Errorf("pack_id %q: error %v, want ok=%v", id, err, ok)
		}
		if err := check[win.JobResult](with(object{"ok": true}, "pack_id", id)); (err == nil) != ok {
			t.Errorf("result pack_id %q: error %v, want ok=%v", id, err, ok)
		}
	}
	if err := check[win.JobResult](`{"ok": true, "pack_id": ""}`); err != nil {
		t.Errorf("a result without pack_id is refused: %v", err)
	}
	if check[win.PackParams](with(pack, "pack_id", "")) == nil {
		t.Error("PackParams accepts an empty pack_id")
	}
}

func TestPollAndResult(t *testing.T) {
	jsonEqual(t, "PollRequest", dump[win.PollRequest](t, `{"free_slots": 1}`), object{"free_slots": 1, "version": ""})
	for _, raw := range []string{`{"free_slots": 0}`, `{"free_slots": 9}`, `{}`} {
		if check[win.PollRequest](raw) == nil {
			t.Errorf("PollRequest %s is accepted", raw)
		}
	}
	jsonEqual(t, "PollAnswer{}", dump[win.PollAnswer](t, `{}`), object{"job": nil})
	if check[win.PollAnswer](with(object{}, "job", with2(offer, "build", nil))) == nil {
		t.Error("a poll answer with a build job without parameters is accepted")
	}
	got := dump[win.JobResult](t, `{"ok": false}`)
	jsonEqual(t, "JobResult", got, object{"ok": false, "error": "", "hint": "", "tests_passed": 0,
		"tests_failed": 0, "pack_id": "", "signed": false, "size": 0, "log_tail": "", "seconds": 0})
	for _, raw := range []string{`{}`, `{"ok": true, "tests_failed": -1}`, `{"ok": true, "size": -1}`,
		`{"ok": true, "seconds": -0.5}`} {
		if check[win.JobResult](raw) == nil {
			t.Errorf("JobResult %s is accepted", raw)
		}
	}
	tail := strings.Repeat("é", 100_000)
	if err := check[win.JobResult](with(object{"ok": true}, "log_tail", tail)); err != nil {
		t.Errorf("a log tail of 100000 code points is refused: %v", err)
	}
	if check[win.JobResult](with(object{"ok": true}, "log_tail", tail+"x")) == nil {
		t.Error("a log tail of 100001 code points is accepted")
	}
}

func with2(base object, changes ...any) object {
	out := object{}
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i < len(changes); i += 2 {
		out[changes[i].(string)] = changes[i+1]
	}
	return out
}
