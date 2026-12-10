package main

// The program's join (cli.py: join): what it prints and its word-for-word errors. See cmd_test.go for the
// port list (test_the_worker_joins_against_the_real_router and test_a_refused_join_writes_no_token).

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

// joinServer answers POST /api/host/join with this status and body, and remembers what it got.
func joinServer(t *testing.T, status int, body any) (string, *[]map[string]any) {
	t.Helper()
	var mu sync.Mutex
	got := &[]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/host/join" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		*got = append(*got, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, got
}

// fakeWG is test_host_join.py's FakeWg.
func fakeWG(calls *[][]string) hostworker.Exec {
	return func(_ context.Context, argv []string, stdin string) (string, error) {
		*calls = append(*calls, argv)
		if len(argv) == 2 && argv[1] == "genkey" {
			return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)) + "\n", nil
		}
		return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32)) + "\n", nil
	}
}

func TestJoinPrintsWhatComesNext(t *testing.T) {
	answer := map[string]any{"host_id": hostID, "name": "gpu-1", "roles": []string{"apps", "ai"}, "token": "fhw_" + hostID + "_s3cr-et"}
	url, got := joinServer(t, http.StatusOK, answer)
	e, _ := testEnv(t, nil)
	var calls [][]string
	e.exec = fakeWG(&calls)
	data := filepath.Join(t.TempDir(), "node")
	server := url + "/"
	code, out, stderr := call(e, "join", "--server", server, "--code", "fjn_abc_x", "--data", data,
		"--endpoint", "198.51.100.4:51820")
	if code != 0 {
		t.Fatalf("join = exit %d, stderr %q", code, stderr)
	}
	want := "joined as gpu-1 (" + hostID + "), roles: apps, ai; next: forge-host-worker run --server " + server +
		" --data " + data + "\n"
	if out != want {
		t.Errorf("join printed %q, want %q", out, want)
	}
	if token, _ := os.ReadFile(filepath.Join(data, "token")); string(token) != "fhw_"+hostID+"_s3cr-et\n" {
		t.Errorf("token = %q", token)
	}
	for _, name := range []string{"token", "wg.key", "host.key"} {
		posixMode(t, filepath.Join(data, name), 0o600)
	}
	if len(*got) != 1 || (*got)[0]["endpoint"] != "198.51.100.4:51820" || (*got)[0]["code"] != "fjn_abc_x" {
		t.Errorf("the server got %v", *got)
	}
	if len(calls) != 2 {
		t.Errorf("wg calls = %v, want genkey and pubkey", calls)
	}
	again := []string{"join", "--server", url, "--code", "fjn_other", "--data", data}
	want = "error: " + filepath.Join(data, "token") + " exists: this host has joined (remove it to join again)\n"
	if code, _, stderr := call(e, again...); code != 2 || stderr != want {
		t.Errorf("joining again = %d, %q; want 2 and %q", code, stderr, want)
	}
}

func TestJoinErrorsAreWordForWord(t *testing.T) {
	refusal := "this join code is not valid (wrong, used or expired); an admin makes a new one"
	url, _ := joinServer(t, http.StatusForbidden, map[string]string{"detail": refusal})
	e, _ := testEnv(t, nil)
	var calls [][]string
	e.exec = fakeWG(&calls)
	data := filepath.Join(t.TempDir(), "node")
	code, _, stderr := call(e, "join", "--server", url, "--code", "fjn_nosuch_secret", "--data", data)
	if want := "error: Forge Web refused (403): " + refusal + "\n"; code != 2 || stderr != want {
		t.Errorf("a refused join = %d, %q; want 2 and %q", code, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(data, "token")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused join wrote a token")
	}
	code, _, stderr = call(e, "join", "--server", url, "--code", "fhw_not_a_join_code", "--data", data)
	if want := "error: a join code starts with fjn_; an admin makes one in Forge Web\n"; code != 2 || stderr != want {
		t.Errorf("a token as code = %d, %q; want 2 and %q", code, stderr, want)
	}
	e.exec = func(context.Context, []string, string) (string, error) {
		return "", errors.New("`wg` is missing; install wireguard-tools")
	}
	code, _, stderr = call(e, "join", "--server", url, "--code", "fjn_x", "--data", t.TempDir())
	if want := "error: `wg` is missing; install wireguard-tools\n"; code != 2 || stderr != want {
		t.Errorf("without wg = %d, %q; want 2 and %q", code, stderr, want)
	}
}
