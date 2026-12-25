package hostworker_test

// UW09a, decision 7: --server is https, and no answer of it may lead the worker to http. Go's client would
// follow a redirect, keep the Authorization header when only the scheme or the port changes, and on a 307 or
// 308 send the body again: the token and the join code would travel in the clear.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

// downgrade is an https server that sends every request on to a plain http one; heard counts what arrives.
func downgrade(t *testing.T, status int) (secure *httptest.Server, heard *atomic.Int64) {
	t.Helper()
	heard = &atomic.Int64{}
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { heard.Add(1) }))
	t.Cleanup(plain.Close)
	secure = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.Path, status)
	}))
	t.Cleanup(secure.Close)
	return secure, heard
}

func TestARedirectToHTTPIsNotFollowed(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		secure, heard := downgrade(t, status)
		api := &hostworker.API{Server: secure.URL, Token: testToken, Version: testVersion, HTTP: secure.Client()}
		client := hostworker.NewClient(api, newKey(t), newRunner(), t.TempDir())
		if _, err := client.Poll(context.Background()); err == nil || !strings.Contains(err.Error(), strconv.Itoa(status)) {
			t.Errorf("a poll answered with %d = %v, want an error that names it", status, err)
		}
		_, err := hostworker.Join(context.Background(), hostworker.JoinOptions{
			API: &hostworker.API{Server: secure.URL, Version: testVersion, HTTP: secure.Client()}, Code: "fjn_abc_secret",
			Data: t.TempDir(), Exec: (&fakeWG{t: t}).exec,
		})
		if err == nil || !strings.Contains(err.Error(), "Forge Web refused ("+strconv.Itoa(status)+")") {
			t.Errorf("a join answered with %d = %v, want a refusal", status, err)
		}
		if n := heard.Load(); n != 0 {
			t.Errorf("%d: %d requests went to the http server", status, n)
		}
	}
}
