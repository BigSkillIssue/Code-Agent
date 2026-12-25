package hostworker_test

// The health check (runner.py http_health) against httptest servers: below 500 is healthy (a redirect too,
// it is not followed), asked every second until the time is up, 5 s per request, and a cancelled job ends
// it at once. Python has no test of http_health itself (its tests inject health=); these follow runner.py
// and the fixed rules of the decisions. That no proxy is used cannot be seen from a loopback server, since
// Go never proxies loopback addresses; the porter sets Transport.Proxy = nil.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestHTTPHealthTakesAnyAnswerBelow500(t *testing.T) {
	var redirected atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusNoContent)
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/moved":
			http.Redirect(w, r, "/down", http.StatusFound)
		case "/down":
			redirected.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	for _, path := range []string{"/healthz", "/missing", "/moved"} {
		began := time.Now()
		if !hostworker.HTTPHealth(context.Background(), srv.URL+path, 10*time.Second) || time.Since(began) > 2*time.Second {
			t.Errorf("%s: not healthy at once", path)
		}
	}
	if redirected.Load() != 0 {
		t.Errorf("the redirect was followed")
	}
}

func TestHTTPHealthAsksEverySecondUntilItsTimeIsUp(t *testing.T) {
	var asked atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if asked.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	began := time.Now()
	if !hostworker.HTTPHealth(context.Background(), srv.URL+"/", 30*time.Second) {
		t.Errorf("not healthy on the third try")
	}
	if took := time.Since(began); took < 1900*time.Millisecond || took > 6*time.Second || asked.Load() != 3 {
		t.Errorf("took %v for %d tries, want about 2 s for 3 (1 s between)", took, asked.Load())
	}

	down := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	began = time.Now()
	if hostworker.HTTPHealth(context.Background(), down.URL+"/", 1500*time.Millisecond) {
		t.Errorf("a service that answers 502 is healthy")
	}
	if took := time.Since(began); took < 1400*time.Millisecond || took > 5*time.Second {
		t.Errorf("gave up after %v, want about 1.5 s", took)
	}

	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()
	if hostworker.HTTPHealth(context.Background(), url+"/", time.Second) {
		t.Errorf("a service that does not answer is healthy")
	}
}

func TestHTTPHealthEndsWithItsJob(t *testing.T) {
	down := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	began := time.Now()
	if hostworker.HTTPHealth(ctx, down.URL+"/", time.Minute) || time.Since(began) > 3*time.Second {
		t.Errorf("a cancelled health check went on for %v", time.Since(began))
	}
}

func TestHTTPHealthGivesEachRequestFiveSeconds(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for a 5 s request timeout")
	}
	var asked atomic.Int32
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			select { // the first request hangs
			case <-hold:
			case <-r.Context().Done():
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	began := time.Now()
	if !hostworker.HTTPHealth(context.Background(), srv.URL+"/", 30*time.Second) {
		t.Errorf("not healthy after a hanging request")
	}
	if took := time.Since(began); took < 4500*time.Millisecond || took > 9*time.Second {
		t.Errorf("took %v, want about 6 s (5 s for the hanging request, 1 s pause)", took)
	}
}
