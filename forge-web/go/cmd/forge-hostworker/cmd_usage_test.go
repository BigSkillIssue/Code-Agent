package main

// Review follow-up of UW05 (orchestrator's decisions 3 and 4): the blob quota's range, and what an apps host
// reports while UW05's placeholder runs its apps.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestTheBlobQuotaIsAPlainNumberOfGigabytes (decision 3): Python's float() takes nan and inf and then fails
// with a traceback (int(nan * 1e9)), and takes a negative quota that leaves no room; Go refuses all of them,
// and anything above 1e9 GB, with exit 2 before it polls.
func TestTheBlobQuotaIsAPlainNumberOfGigabytes(t *testing.T) {
	data := readyData(t, "fhw_"+hostID+"_x")
	polls := pollCounter(t)
	for _, quota := range []string{"nan", "NaN", "inf", "+Inf", "-inf", "-1", "-0.001", "1e9001", "1000000000.5", "2e9"} {
		code, stderr := runBriefly(t, "run", "--server", polls.url, "--data", data, "--blob-quota-gb", quota)
		if code != 2 || !strings.Contains(stderr, "blob-quota-gb") {
			t.Errorf("--blob-quota-gb %s = exit %d, stderr %q; want 2 and a reason naming the option", quota, code, stderr)
		}
	}
	if n := polls.count(); n != 0 {
		t.Errorf("%d polls with a bad quota, want none", n)
	}
	for _, quota := range []string{"0", "0.5", "1e9"} {
		if code, stderr, _ := serveOnce(t, nil, "--data", data, "--blob-quota-gb", quota); code != 0 {
			t.Errorf("--blob-quota-gb %s = exit %d (stderr %q), want 0", quota, code, stderr)
		}
	}
}

// runBriefly runs the program and stops it after 2 s, as SIGTERM would: a refused option returns at once,
// an accepted one serves until the stop (and then gives exit 0).
func runBriefly(t *testing.T, args ...string) (int, string) {
	t.Helper()
	e, cancel := testEnv(t, nil)
	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- runIn(e, args, &bytes.Buffer{}, &stderr) }()
	select {
	case code := <-done:
		return code, stderr.String()
	case <-time.After(2 * time.Second):
	}
	cancel()
	select {
	case code := <-done:
		return code, "(it served until the stop) " + stderr.String()
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop within 10 s of the stop")
		return 0, ""
	}
}

// usageServer answers polls with these roles and keeps every usage report.
type usageServer struct {
	url     string
	mu      sync.Mutex
	reports []map[string]any
	got     chan struct{}
}

func newUsageServer(t *testing.T, roles ...string) *usageServer {
	t.Helper()
	u := &usageServer{got: make(chan struct{}, 1)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/host/poll":
			time.Sleep(10 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{"job": nil, "roles": roles, "mesh_revision": 0})
		case "/api/host/metrics":
			var report map[string]any
			_ = json.NewDecoder(r.Body).Decode(&report)
			u.mu.Lock()
			u.reports = append(u.reports, report)
			u.mu.Unlock()
			select {
			case u.got <- struct{}{}:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"kept": 0})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	u.url = srv.URL
	return u
}

// TestAnAppsHostReportsItsFreeDisk (decision 4): with the placeholder (no Docker yet) an apps host still
// reports the free disk of its data folder, as metrics.usage does (round(free / 1e9, 2)). An apps host that
// also stores blobs reports the same: Python's role_loops measures with the runner whenever the host has the
// apps role, and only a storage node without it reports the room left for blobs.
func TestAnAppsHostReportsItsFreeDisk(t *testing.T) {
	for _, roles := range [][]string{{"apps"}, {"apps", "storage"}} {
		t.Run(strings.Join(roles, "+"), func(t *testing.T) {
			u := newUsageServer(t, roles...)
			e, cancel := testEnv(t, nil) // the disk: 100 GiB free of 200 GiB
			data := readyData(t, "fhw_"+hostID+"_x")
			done := make(chan int, 1)
			go func() {
				done <- runIn(e, []string{"run", "--server", u.url, "--data", data}, &bytes.Buffer{}, &bytes.Buffer{})
			}()
			select {
			case <-u.got:
			case <-time.After(10 * time.Second):
				t.Fatal("no usage report within 10 s")
			}
			cancel()
			if code := <-done; code != 0 {
				t.Errorf("run stopped with exit %d, want 0", code)
			}
			u.mu.Lock()
			defer u.mu.Unlock()
			first := u.reports[0]
			// 100 GiB = 107374182400 bytes = 107.37 GB; the blob store's room would be 80 GiB = 85.9 GB
			if got, ok := first["disk_free_gb"].(float64); !ok || got != 107.37 {
				t.Errorf("disk_free_gb = %v, want 107.37 (the data folder's free disk)", first["disk_free_gb"])
			}
			if apps, ok := first["apps"].([]any); !ok || len(apps) != 0 {
				t.Errorf("apps = %v, want [] (the placeholder runs none)", first["apps"])
			}
		})
	}
}
