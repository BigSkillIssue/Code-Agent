package main

// UW09a, decision 7: the worker speaks only https to Forge Web, since its token travels with every request;
// plain http is for a server on this machine (127.0.0.0/8, [::1], localhost). `service install` registers a
// run, so it refuses what run would. The addresses are shared with the host worker:
// wire/testdata/server_urls.json.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

// TestOnlyHTTPSOrThisMachine: --devices without --sandbox ends a run just before its first request, with a
// line in the log that names the server. A refused address must not get that far.
func TestOnlyHTTPSOrThisMachine(t *testing.T) {
	urls := readServerURLs(t)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("fww_a_b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(url string) (int, string, string) {
		return call("run", "--server", url, "--direct", "--devices", "--token-file", token, "--work", t.TempDir())
	}
	install := func(url string) (int, string, string) {
		return call("service", "install", "--server", url, "--direct", "--devices", "--token-file", token)
	}
	refused := map[string]string{}
	for _, url := range urls.Refused {
		refused[url] = onlyHTTPS
	}
	for _, url := range urls.WithUser {
		refused[url] = noUser // never the address itself: it may hold a password
	}
	for url, want := range refused {
		for name, command := range map[string]func(string) (int, string, string){"run": run, "service install": install} {
			if code, out, errText := command(url); code != 2 || out != "" || errText != want+"\n" {
				t.Errorf("%s --server %q = exit %d, %q, stderr %q; want 2 and %q", name, url, code, out, errText, want)
			}
		}
	}
	for _, url := range urls.Accepted {
		if code, _, errText := run(url); code != 2 || !strings.Contains(errText, "taking build jobs from "+url+",") {
			t.Errorf("run --server %q = exit %d, stderr %q; want it to start", url, code, errText)
		}
		if code, _, errText := install(url); code != 2 || errText != noSandboxService+"\n" {
			t.Errorf("service install --server %q = exit %d, stderr %q; want only the next check's refusal", url, code, errText)
		}
	}
}
