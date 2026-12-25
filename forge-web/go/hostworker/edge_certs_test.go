package hostworker_test

// Certificates that go with their app or domain (edge.py Edge.forget, forget_certificates, forget_domains,
// app_of): only what is certainly gone, and never outside Caddy's storage.
//
// Ported from tests/test_hosting_gdpr.py:
//   - test_the_edge_forgets_the_certificate_of_a_deleted_app -> TestTheEdgeForgetsTheCertificateOfADeletedApp
// The removal of an own domain's certificate is also in edge_ask_test.go.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func mustRefresh(t *testing.T, e *hostworker.Edge) {
	t.Helper()
	if _, err := e.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh = %v", err)
	}
}

// remembered is <data>/edge-domains.json.
func remembered(t *testing.T, data string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(data, "edge-domains.json"))
	if err != nil {
		t.Fatal(err)
	}
	var domains []string
	if err := json.Unmarshal(raw, &domains); err != nil || domains == nil {
		t.Fatalf("edge-domains.json = %s, %v; want a list", raw, err)
	}
	return domains
}

func TestTheEdgeForgetsTheCertificateOfADeletedApp(t *testing.T) {
	e, runner, _, caddy, _ := edgeOnRunner(t)
	releaseShop(t, runner)
	storage := e.Certificates
	shop := certificate(t, storage, shopHost)
	other := certificate(t, storage, "blog.apps.example")
	if err := os.MkdirAll(filepath.Join(runner.Data, "apps", "blog-production"), 0o700); err != nil {
		t.Fatal(err)
	}
	custom := certificate(t, storage, "www.example.org") // not under the apps domain
	mustRefresh(t, e)
	if !isThere(shop) || !isThere(other) {
		t.Error("a live app's certificate is gone")
	}
	caddy.set(func(c *fakeCaddy) { c.status = 500 }) // Caddy still serves it: its certificate stays for now
	okJob(t, runner, shopJob(host.Delete, 0, nil), "")
	if !isThere(shop) {
		t.Error("the certificate is gone although Caddy still serves the app")
	}
	caddy.set(func(c *fakeCaddy) { c.status = 0 })
	mustRefresh(t, e)
	mustRefresh(t, e) // again: nothing more to do
	if isThere(shop) || !isThere(other) || !isThere(custom) {
		t.Errorf("shop %v, blog %v, www.example.org %v; want only shop's gone", isThere(shop), isThere(other), isThere(custom))
	}
}

// TestOnlyNamesOfAppsAreAppsCertificates (app_of): both environments under the apps domain, nothing else.
func TestOnlyNamesOfAppsAreAppsCertificates(t *testing.T) {
	e, _ := edgeOf(t, fixedSource(), newFakeCaddy(t))
	e.Certificates = filepath.Join(t.TempDir(), "caddy")
	gone := []string{"shop.apps.example", "shop.staging.apps.example", "Blog.Apps.Example"}
	kept := []string{"apps.example", "a.b.apps.example", "shop.other.apps.example", "shopapps.example", "live.apps.example", "apps.example.org"}
	paths := map[string]string{}
	for _, name := range append(slices.Clone(gone), kept...) {
		paths[name] = certificate(t, e.Certificates, name)
	}
	zeroSSL := filepath.Join(e.Certificates, "certificates", "acme.zerossl.com-v2-dv90")
	writeTree(t, zeroSSL, map[string]string{"shop.apps.example/x.key": "x"}) // every issuer's folder
	writeTree(t, e.Certificates, map[string]string{"acme/users/x.json": "x", "certificates/note.txt": "x"})
	if err := os.MkdirAll(filepath.Join(e.Data, "apps", "live-production"), 0o700); err != nil {
		t.Fatal(err)
	}
	mustRefresh(t, e)
	for _, name := range gone {
		if isThere(paths[name]) {
			t.Errorf("%s is still there", name)
		}
	}
	for _, name := range kept {
		if !isThere(paths[name]) {
			t.Errorf("%s is gone", name)
		}
	}
	if isThere(filepath.Join(zeroSSL, "shop.apps.example")) {
		t.Error("the other issuer's certificate is still there")
	}
	if !isThere(filepath.Join(e.Certificates, "acme", "users", "x.json")) || !isThere(filepath.Join(e.Certificates, "certificates", "note.txt")) {
		t.Error("something else in Caddy's storage is gone")
	}
}

// TestADomainIsForgottenOnlyWhenItWasServedBefore: the record is what the worker knows; a first run (or a
// lost record) removes no certificate.
func TestADomainIsForgottenOnlyWhenItWasServedBefore(t *testing.T) {
	e, _ := edgeOf(t, fixedSource(), newFakeCaddy(t))
	e.Certificates = filepath.Join(t.TempDir(), "caddy")
	saved := filepath.Join("apps", "shop-staging", "domains.json")
	writeTree(t, e.Data, map[string]string{filepath.ToSlash(saved): `["shop.example.org", "b.example.org"]`})
	foreign := certificate(t, e.Certificates, "foreign.example.org")
	own, second := certificate(t, e.Certificates, ownDomain), certificate(t, e.Certificates, "b.example.org")
	mustRefresh(t, e)
	if got := remembered(t, e.Data); !slices.Equal(got, []string{"b.example.org", ownDomain}) {
		t.Errorf("remembered = %v, want both, sorted", got)
	}
	assertMode(t, filepath.Join(e.Data, "edge-domains.json"), 0o600)
	writeTree(t, e.Data, map[string]string{filepath.ToSlash(saved): `["b.example.org"]`})
	mustRefresh(t, e)
	if isThere(own) || !isThere(second) || !isThere(foreign) {
		t.Errorf("own %v, second %v, foreign %v; want only the first gone", isThere(own), isThere(second), isThere(foreign))
	}
	// The record says nothing any more: nothing is removed, and it is written anew.
	writeTree(t, e.Data, map[string]string{"edge-domains.json": "{", filepath.ToSlash(saved): `[]`})
	mustRefresh(t, e)
	if !isThere(second) || len(remembered(t, e.Data)) != 0 {
		t.Errorf("a broken record: certificate %v, remembered %v", isThere(second), remembered(t, e.Data))
	}
}

// TestARecordedNameRemovesNothingElse: Python put a name from the record into a glob pattern.
func TestARecordedNameRemovesNothingElse(t *testing.T) {
	e, _ := edgeOf(t, fixedSource(), newFakeCaddy(t))
	outside := t.TempDir()
	e.Certificates = filepath.Join(outside, "caddy")
	writeTree(t, outside, map[string]string{"victim/x": "x"})
	kept := certificate(t, e.Certificates, "www.example.org")
	names, _ := json.Marshal([]string{"../../../victim", "../../..", "..", ".", "", "*", "www.*", "www.example.org/www.example.org.key",
		"www.example.org/", `..\..\..\victim`, filepath.Join(outside, "victim")})
	writeTree(t, e.Data, map[string]string{"edge-domains.json": string(names)})
	mustRefresh(t, e)
	if !isThere(filepath.Join(outside, "victim", "x")) || !isThere(filepath.Join(kept, "www.example.org.key")) {
		t.Error("a name in the record removed something else")
	}
}

// TestNoLinkLeadsOutOfCaddysStorage: whoever can write Caddy's storage must not steer root's removal.
func TestNoLinkLeadsOutOfCaddysStorage(t *testing.T) {
	for _, linked := range []string{".", "certificates", "certificates/" + acmeFolder, "certificates/" + acmeFolder + "/shop.apps.example"} {
		t.Run(linked, func(t *testing.T) {
			e, _ := edgeOf(t, fixedSource(), newFakeCaddy(t))
			dir := t.TempDir()
			e.Certificates = filepath.Join(dir, "caddy")
			// outside is what the link stands for: a certificate folder at the right depth, elsewhere.
			outside := filepath.Join(dir, "outside")
			certificate(t, outside, "shop.apps.example")
			link := filepath.Join(e.Certificates, filepath.FromSlash(linked))
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			symlinkOrSkip(t, filepath.Join(outside, filepath.FromSlash(linked)), link)
			mustRefresh(t, e)
			key := filepath.Join(outside, "certificates", acmeFolder, "shop.apps.example", "shop.apps.example.key")
			if !isThere(key) {
				t.Errorf("a link at %s: %s was removed", linked, key)
			}
		})
	}
}

// TestCleaningUpNeverFailsARefresh: no storage yet, one that is a file, none wanted at all.
func TestCleaningUpNeverFailsARefresh(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"file": "x"})
	for _, storage := range []string{"", filepath.Join(dir, "missing"), filepath.Join(dir, "file")} {
		e, _ := edgeOf(t, fixedSource(liveApp("shop")), newFakeCaddy(t))
		e.Certificates = storage
		mustRefresh(t, e)
		if !e.Allowed("shop." + edgeDomain) {
			t.Errorf("storage %q: the app is not served", storage)
		}
	}
	if isThere(filepath.Join(dir, "missing")) {
		t.Error("the worker made Caddy's storage")
	}
}

// TestALinkInsideTheStorageIsNotFollowed: os.Root lets a link that stays inside through; it is still none of
// an issuer's folders.
func TestALinkInsideTheStorageIsNotFollowed(t *testing.T) {
	e, _ := edgeOf(t, fixedSource(), newFakeCaddy(t))
	e.Certificates = filepath.Join(t.TempDir(), "caddy")
	writeTree(t, e.Certificates, map[string]string{"backup/shop.apps.example/x.key": "x", "certificates/note": "x"})
	symlinkOrSkip(t, filepath.Join("..", "backup"), filepath.Join(e.Certificates, "certificates", "linked"))
	mustRefresh(t, e)
	if !isThere(filepath.Join(e.Certificates, "backup", "shop.apps.example", "x.key")) {
		t.Error("a link inside the storage was followed")
	}
}
