package main

// UW09a, decision 7: join and run speak only https to Forge Web, since the join code and the host's token
// travel with every request; plain http is for a server on this machine (127.0.0.0/8, [::1], localhost).
// The addresses are shared with the Windows worker: wire/testdata/server_urls.json.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	onlyHTTPS = "--server must be an https:// address (http:// only for this machine: 127.0.0.1, [::1] or localhost)"
	noUser    = "--server must not hold a user name or a password"
)

// serverURLs are the shared addresses.
type serverURLs struct {
	Accepted []string `json:"accepted"`
	Refused  []string `json:"refused"`
	WithUser []string `json:"with_user"`
}

func readServerURLs(t *testing.T) serverURLs {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "wire", "testdata", "server_urls.json"))
	if err != nil {
		t.Fatal(err)
	}
	var urls serverURLs
	if err := json.Unmarshal(data, &urls); err != nil {
		t.Fatal(err)
	}
	if len(urls.Accepted) == 0 || len(urls.Refused) == 0 || len(urls.WithUser) == 0 {
		t.Fatal("a list of addresses is empty")
	}
	return urls
}

// refusals are the refused addresses and what the program says about each.
func (u serverURLs) refusals() map[string]string {
	said := map[string]string{}
	for _, url := range u.Refused {
		said[url] = onlyHTTPS
	}
	for _, url := range u.WithUser {
		said[url] = noUser // never the address itself: it may hold a password
	}
	return said
}

func TestRunTakesOnlyHTTPSOrThisMachine(t *testing.T) {
	urls := readServerURLs(t)
	data := readyData(t, "fhw_"+hostID+"_x")
	e, _ := testEnv(t, nil)
	reached := 0
	e.preflight = func(context.Context) error { reached++; return errors.New("the options are fine") }
	for url, want := range urls.refusals() {
		code, out, stderr := call(e, "run", "--server", url, "--data", data)
		if code != 2 || out != "" || stderr != "error: "+want+"\n" {
			t.Errorf("run --server %q = exit %d, %q, stderr %q; want 2 and %q", url, code, out, stderr, want)
		}
	}
	if reached != 0 {
		t.Errorf("%d refused addresses got as far as the host's checks", reached)
	}
	for _, url := range urls.Accepted {
		if code, _, stderr := call(e, "run", "--server", url, "--data", data); code != 2 || stderr != "error: the options are fine\n" {
			t.Errorf("run --server %q = exit %d, stderr %q; want it to reach the host's checks", url, code, stderr)
		}
	}
}

func TestJoinTakesOnlyHTTPSOrThisMachine(t *testing.T) {
	urls := readServerURLs(t)
	e, _ := testEnv(t, nil)
	asked := 0
	e.exec = func(context.Context, []string, string) (string, error) { asked++; return "", errors.New("no wg here") }
	for url, want := range urls.refusals() {
		data := filepath.Join(t.TempDir(), "data")
		code, out, stderr := call(e, "join", "--server", url, "--code", "fjn_abc_x", "--data", data)
		if code != 2 || out != "" || stderr != "error: "+want+"\n" {
			t.Errorf("join --server %q = exit %d, %q, stderr %q; want 2 and %q", url, code, out, stderr, want)
		}
		if _, err := os.Stat(data); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("join --server %q made the data folder", url)
		}
	}
	if asked != 0 {
		t.Errorf("wg was called %d times for refused addresses", asked)
	}
	for _, url := range urls.Accepted {
		code, _, stderr := call(e, "join", "--server", url, "--code", "fjn_abc_x", "--data", t.TempDir())
		if code != 2 || stderr != "error: no wg here\n" {
			t.Errorf("join --server %q = exit %d, stderr %q; want it to reach wg", url, code, stderr)
		}
	}
}

// TestARefusedServerHearsNothing: 0.0.0.0 reaches this machine on Linux, so the stand-ins would hear the
// token and the join code, but it is no loopback address.
func TestARefusedServerHearsNothing(t *testing.T) {
	polls := pollCounter(t)
	joinURL, joins := joinServer(t, http.StatusForbidden, map[string]string{"detail": "no"})
	data := readyData(t, "fhw_"+hostID+"_x")
	for _, host := range []string{"0.0.0.0", "admin@127.0.0.1"} {
		e, _ := testEnv(t, nil)
		var calls [][]string
		e.exec = fakeWG(&calls)
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		e.ctx = ctx // a worker that takes the address stops here
		at := func(url string) string { return strings.Replace(url, "127.0.0.1", host, 1) }
		if code, _, stderr := call(e, "run", "--server", at(polls.url), "--data", data); code != 2 {
			t.Errorf("run with %s = exit %d, stderr %q; want 2", host, code, stderr)
		}
		if code, _, _ := call(e, "join", "--server", at(joinURL), "--code", "fjn_abc_x", "--data", t.TempDir()); code != 2 {
			t.Errorf("join with %s = exit %d, want 2", host, code)
		}
	}
	if polls.count() != 0 || len(*joins) != 0 {
		t.Errorf("the refused server heard %d polls and %d joins", polls.count(), len(*joins))
	}
}
