package winworker_test

// UW09a, decision 7: --server is https, and no answer of it may lead the worker to http. Go's client would
// follow a redirect and keep the Authorization header when only the scheme or the port changes.

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
)

// TestARedirectToHTTPIsNotFollowed drives the worker's own HTTP client (Options.HTTP nil), which copies the
// default transport: for this test that one trusts the stand-in's certificate.
func TestARedirectToHTTPIsNotFollowed(t *testing.T) {
	var asked, heard atomic.Int64
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { heard.Add(1) }))
	t.Cleanup(plain.Close)
	statuses := []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect}
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := statuses[int(asked.Add(1)-1)%len(statuses)]
		http.Redirect(w, r, plain.URL+r.URL.Path, status)
	}))
	t.Cleanup(secure.Close)
	shared := http.DefaultTransport.(*http.Transport)
	before := shared.TLSClientConfig
	shared.TLSClientConfig = secure.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	t.Cleanup(func() { shared.TLSClientConfig = before })

	client := winworker.NewClient(secure.URL, workerToken, winworker.NewDirectRunner(t.TempDir()),
		winworker.Options{Backoff: time.Millisecond, MaxBackoff: time.Millisecond})
	stop := serving(t, client)
	deadline := time.Now().Add(10 * time.Second)
	for int(asked.Load()) < len(statuses) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	if int(asked.Load()) < len(statuses) {
		t.Fatalf("the worker asked %d times within 10 s, want one poll per kind of redirect", asked.Load())
	}
	if n := heard.Load(); n != 0 {
		t.Errorf("%d requests went to the http server", n)
	}
}
