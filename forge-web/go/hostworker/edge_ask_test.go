package hostworker_test

// Caddy's TLS question (edge.py Edge.allowed, serve_ask, answer).
//
// Ported from tests/test_host_edge.py:
//   - test_only_live_apps_get_a_certificate -> TestOnlyLiveAppsGetACertificate
// Ported from tests/test_domains.py:
//   - test_only_a_verified_domain_gets_a_certificate_and_the_legal_pages ->
//     TestOnlyAVerifiedDomainGetsACertificateAndTheLegalPages

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestOnlyLiveAppsGetACertificate(t *testing.T) {
	e, runner, _, caddy, _ := edgeOnRunner(t)
	releaseShop(t, runner)
	if got := hostsIn(t, caddy.last(t)); !slices.Equal(got, []string{shopHost}) { // loaded after the job
		t.Errorf("hosts = %v", got)
	}
	base, stop := serveAsk(t, e)
	for _, c := range []struct {
		target, method string
		want           int
	}{
		{"/ask?domain=" + shopHost, "GET", 200},
		{"/ask?domain=SHOP.staging.apps.example.", "GET", 200},
		{"/ask?domain=shop.apps.example", "GET", 404}, // not in production
		{"/ask?domain=evil.example", "GET", 404},
		{"/ask", "GET", 404},
		{"/ask?domain=", "GET", 404},
		{"/ask?domain=.", "GET", 404},
		{"/ask?domain=evil.example&domain=" + shopHost, "GET", 404}, // the first counts
		{"/other?domain=" + shopHost, "GET", 404},
		{"/ask/?domain=" + shopHost, "GET", 404},
		{"/ask?domain=" + shopHost, "POST", 404},
		{"/ask?domain=" + shopHost, "HEAD", 404},
	} {
		if got := askEdge(t, base, c.target, c.method); got != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.target, got, c.want)
		}
	}
	okJob(t, runner, shopJob(host.Stop, 0, nil), "")
	if got := hostsIn(t, caddy.last(t)); len(got) != 0 {
		t.Errorf("hosts after the stop = %v", got)
	}
	if got := askEdge(t, base, "/ask?domain="+shopHost, "GET"); got != 404 {
		t.Errorf("a stopped app's host = %d", got)
	}
	stop()
	if conn, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second); err == nil {
		conn.Close()
		t.Error("the port is still open after the stop")
	}
}

func TestOnlyAVerifiedDomainGetsACertificateAndTheLegalPages(t *testing.T) {
	e, runner, _, caddy, _ := edgeOnRunner(t)
	releaseShop(t, runner)
	base, _ := serveAsk(t, e)
	if got := askEdge(t, base, "/ask?domain="+ownDomain, "GET"); got != 404 { // not verified: no certificate
		t.Errorf("an unverified domain = %d", got)
	}
	okJob(t, runner, domainsJob(ownDomain), "")
	if got := askEdge(t, base, "/ask?domain="+ownDomain, "GET"); got != 200 {
		t.Errorf("the verified domain = %d", got)
	}
	hosts := hostsIn(t, caddy.last(t))
	slices.Sort(hosts)
	if !slices.Equal(hosts, []string{ownDomain, shopHost}) {
		t.Errorf("hosts = %v", hosts)
	}
	routes := edgeRoutes(t, caddy.last(t))
	if len(routes) != 1 {
		t.Fatalf("%d routes, want one for both hosts", len(routes))
	}
	// The legal pages come first, for the own domain too.
	if got := dig(t, routes[0], "handle", 1, "routes", 0, "match", 0, "path", 0); got != "/impressum" {
		t.Errorf("the first route is %v", got)
	}
	kept := certificate(t, e.Certificates, ownDomain)
	if _, err := e.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !isThere(kept) {
		t.Error("the own domain's certificate is gone")
	}
	okJob(t, runner, domainsJob(), "") // given up
	if got := askEdge(t, base, "/ask?domain="+ownDomain, "GET"); got != 404 {
		t.Errorf("a domain that was given up = %d", got)
	}
	if isThere(kept) {
		t.Error("the certificate of a domain that was given up is still there")
	}
}

// TestTheQuestionsAnswerIsEmpty: AskHandler alone, as Python wrote the answer by hand.
func TestTheQuestionsAnswerIsEmpty(t *testing.T) {
	e, _ := edgeOf(t, fixedSource(liveApp("shop")), newFakeCaddy(t))
	if _, err := e.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]int{"/ask?domain=shop.apps.example": 200, "/ask?domain=x.example": 404, "/": 404, "//ask?domain=shop.apps.example": 404} {
		w := httptest.NewRecorder()
		e.AskHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if h := w.Header(); w.Code != want || w.Body.Len() != 0 || h.Get("Content-Length") != "0" || h.Get("Connection") != "close" {
			t.Errorf("%s = %d %v %q, want %d and nothing", target, w.Code, h, w.Body, want)
		}
	}
}

// TestAStopDoesNotWaitForASilentClient: someone who connects and says nothing holds neither others nor a stop.
func TestAStopDoesNotWaitForASilentClient(t *testing.T) {
	e, _ := edgeOf(t, fixedSource(liveApp("shop")), newFakeCaddy(t))
	if _, err := e.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	base, stop := serveAsk(t, e)
	conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "GET /ask?dom"); err != nil {
		t.Fatal(err)
	}
	if got := askEdge(t, base, "/ask?domain=shop.apps.example", "GET"); got != 200 {
		t.Errorf("next to a silent client = %d", got)
	}
	stop() // fails the test after 10 s
}
