package host_test

import (
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

var stop = object{"id": jobID, "kind": "stop", "app": "shop", "environment": "staging"}
var blob = object{"id": strings.Repeat("b", 32), "owner": "p-0123", "size": 4096, "sha256": strings.Repeat("ab", 32)}
var android = object{"image": "forge/android-build:35", "version_code": 7, "version_name": "1.2.0"}

// TestEachKindCarriesItsOwnPayload: plan_fits for every kind. A planned kind (check, migrate,
// release) has the plan, android has the build, the blob kinds have the blob; no other kind has one.
func TestEachKindCarriesItsOwnPayload(t *testing.T) {
	payloads := map[string]any{"plan": plan, "android": android, "blob": blob}
	needs := map[string]string{"check": "plan", "migrate": "plan", "release": "plan", "android": "android",
		"blob_put": "blob", "blob_get": "blob", "blob_delete": "blob"}
	if len(host.JobKinds) != 17 {
		t.Fatalf("JobKinds has %d kinds, want 17", len(host.JobKinds))
	}
	for _, k := range host.JobKinds {
		kind := string(k)
		for field, payload := range payloads {
			err := check[host.HostJob](with(stop, "kind", kind, field, payload))
			if wanted := needs[kind] == field; (err == nil) != wanted {
				t.Errorf("a %s job with %s: error %v, want ok=%v", kind, field, err, wanted)
			}
		}
		err := check[host.HostJob](with(stop, "kind", kind))
		if alone := needs[kind] == ""; (err == nil) != alone {
			t.Errorf("a %s job without payload: error %v, want ok=%v", kind, err, alone)
		}
	}
	if check[host.HostJob](with(stop, "kind", "release", "environment", "production", "plan", plan)) == nil {
		t.Error("a production job accepts a staging plan")
	}
	if check[host.HostJob](with(stop, "app", "www")) == nil {
		t.Error("app www is accepted (reserved for the edge)")
	}
}

// TestDomainsArePlainHostNames: plain_domains. RE2 has no lookahead, so DOMAIN's length (4..253) is
// a check of its own.
func TestDomainsArePlainHostNames(t *testing.T) {
	label := strings.Repeat("a", 63) + "."
	cases := map[string]bool{
		"shop.example.com": true, "xn--bcher-kva.example": true, "a.io": true, "a.bc": true,
		"shop.xn--p1ai": true, strings.Repeat(label, 3) + strings.Repeat("a", 57) + ".com": true, // 253
		strings.Repeat(label, 3) + strings.Repeat("a", 58) + ".com": false, // 254
		strings.Repeat("a", 64) + ".com":                            false, "a-.com": false, "-a.com": false, "shop.123": false,
		"bad_x.com": false, "Example.com": false, "example": false, "a.b": false, "": false,
		"example.com.": false, "exa mple.com": false,
		// Stricter than Python: DOMAIN.match lets a final line break through.
		"example.com\n": false,
	}
	for domain, ok := range cases {
		err := check[host.HostJob](with(stop, "kind", "domains", "domains", list(domain)))
		if (err == nil) != ok {
			t.Errorf("domain %q: error %v, want ok=%v", domain, err, ok)
		}
	}
	twenty := make([]any, 21)
	for i := range twenty {
		twenty[i] = "a.io"
	}
	if check[host.HostJob](with(stop, "kind", "domains", "domains", twenty[:20])) != nil {
		t.Error("20 domains are refused")
	}
	if check[host.HostJob](with(stop, "kind", "domains", "domains", twenty)) == nil {
		t.Error("21 domains are accepted")
	}
}

// TestThePollAnswerNamesTheRoles ports tests/test_host_join.py::
// test_the_poll_answer_names_the_roles_and_an_old_answer_means_apps, and the last line of
// tests/test_mesh.py::test_views_and_rules_are_validated (an older server sends no mesh_revision).
func TestThePollAnswerNamesTheRoles(t *testing.T) {
	old := dump[host.PollAnswer](t, `{"job": null}`)
	jsonEqual(t, "roles of an old answer", old["roles"], list("apps"))
	jsonEqual(t, "mesh_revision of an old answer", old["mesh_revision"], 0)
	newer := dump[host.PollAnswer](t, `{"job": null, "roles": ["storage", "future"]}`)
	jsonEqual(t, "roles", newer["roles"], list("storage"))
	jsonEqual(t, "only unknown roles", dump[host.PollAnswer](t, `{"roles": ["future"]}`)["roles"], list())
	five := `{"roles": ["apps", "db", "ai", "storage", "future"]}`
	jsonEqual(t, "four known of five", dump[host.PollAnswer](t, five)["roles"], list("apps", "db", "ai", "storage"))
	if check[host.PollAnswer](`{"roles": ["apps", "db", "ai", "storage", "apps"]}`) == nil {
		t.Error("five roles are accepted")
	}
	if check[host.PollAnswer](`{"roles": null}`) == nil || check[host.PollAnswer](`{"roles": "apps"}`) == nil {
		t.Error("roles that are no list are accepted")
	}
	if check[host.PollAnswer](`{"mesh_revision": -1}`) == nil {
		t.Error("a negative mesh_revision is accepted")
	}
	answer := object{"host_id": "0123456789abcdef", "name": "n", "roles": list("apps", "future"), "token": "t"}
	if check[host.JoinAnswer](with(answer)) == nil {
		t.Error("JoinAnswer drops an unknown role (only the poll answer does)")
	}
	if check[host.JoinAnswer](with(answer, "roles", list())) == nil {
		t.Error("JoinAnswer accepts no roles")
	}
}

// TestShaCase: a blob's SHA-256 is lower-case hex, a download's upper-case (as Windows prints it).
func TestShaCase(t *testing.T) {
	lower, upper := strings.Repeat("ab", 32), strings.Repeat("AB", 32)
	download := object{"name": "Shop-win-Setup.exe", "size": 1, "sha256": upper}
	if err := check[host.DownloadFile](with(download)); err != nil {
		t.Errorf("DownloadFile refuses upper case: %v", err)
	}
	if check[host.DownloadFile](with(download, "sha256", lower)) == nil {
		t.Error("DownloadFile accepts lower case")
	}
	if err := check[host.BlobRef](with(blob)); err != nil {
		t.Errorf("BlobRef refuses lower case: %v", err)
	}
	if check[host.BlobRef](with(blob, "sha256", upper)) == nil {
		t.Error("BlobRef accepts upper case")
	}
	if check[host.BlobRef](with(blob, "sha256", lower+"\n")) == nil {
		t.Error("BlobRef accepts a final line break")
	}
}

func TestBlobsAreRefusedWithUnknownFieldsInsideAJob(t *testing.T) {
	job := object{"id": jobID, "kind": "blob_put", "app": "blobs", "environment": "production", "blob": blob}
	if err := check[host.HostJob](with(job)); err != nil {
		t.Fatalf("a blob job is refused: %v", err)
	}
	if check[host.HostJob](with(job, "blob", with2(blob, "extra", 1))) == nil {
		t.Error("a blob with an unknown field is accepted inside a job")
	}
	if err := check[host.HostJob](with(job, "extra", 1)); err != nil {
		t.Errorf("HostJob refuses an unknown field (Python ignores it): %v", err)
	}
	if check[host.BlobRef](with(blob, "size", int64(50)<<30+1)) == nil {
		t.Error("a blob over 50 GiB is accepted")
	}
}

// TestPollRequestRunning: None (not sent) is a worker too old to say, [] is a worker running nothing.
func TestPollRequestRunning(t *testing.T) {
	jsonEqual(t, "running not sent", dump[host.PollRequest](t, `{"free_slots": 1}`)["running"], nil)
	jsonEqual(t, "running []", dump[host.PollRequest](t, `{"free_slots": 1, "running": []}`)["running"], list())
	jsonEqual(t, "version", dump[host.PollRequest](t, `{"free_slots": 1}`)["version"], "")
}

// TestJobResult: `ok` must be sent (a zero false is not the same as a missing answer).
func TestJobResult(t *testing.T) {
	got := dump[host.JobResult](t, `{"ok": false}`)
	jsonEqual(t, "defaults", got, object{"ok": false, "release": 0, "services": list(), "rolled_back": false,
		"error": "", "hint": "", "log_tail": "", "seconds": 0, "checks": list()})
	for _, raw := range []string{`{}`, `{"ok": null}`, `{"release": 1}`} {
		if check[host.JobResult](raw) == nil {
			t.Errorf("JobResult %s is accepted", raw)
		}
	}
	tail := strings.Repeat("😀", 20_000)
	if err := check[host.JobResult](with(object{"ok": true}, "log_tail", tail)); err != nil {
		t.Errorf("a log tail of 20000 code points (80000 bytes) is refused: %v", err)
	}
	if check[host.JobResult](with(object{"ok": true}, "log_tail", tail+"x")) == nil {
		t.Error("a log tail of 20001 code points is accepted")
	}
}

// with2 is the JSON object (not text) of base with fields changed, for nesting.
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
