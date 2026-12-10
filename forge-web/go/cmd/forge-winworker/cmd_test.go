package main

// cli.py: mode_problem (test_winworker_sandbox.py::test_paths_the_config_and_the_modes, every text word for
// word), read_token, check_setup and main's exits; plus the Go additions of UW08: check --sign and service
// install's refusals (decisions 1 and 3). serve's loop itself is winworker.Client's (client_test.go).

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModeProblem(t *testing.T) {
	const (
		oneOf      = "pass one of --sandbox, --direct and --sign-template: a signing machine never builds"
		needFile   = "the signing command needs {{file}} where the file to sign goes"
		oneAtATime = "Windows Sandbox runs one at a time: --slots 1"
		none       = "pass --sandbox to build each job in a throwaway Windows Sandbox (or --direct on a VM of its own, or --sign-template for a signing machine)"
	)
	cases := []struct {
		direct  bool
		sign    string
		sandbox bool
		slots   int
		want    string
	}{
		{false, "", true, 1, ""},
		{false, "", true, 2, oneAtATime},
		{true, "", true, 1, oneOf},
		{false, "s {{file}}", true, 1, oneOf},
		{true, "s {{file}}", false, 1, oneOf},
		{false, "", false, 1, none},
		{false, "sign {file}", false, 1, needFile},
		{false, "signtool sign {{file}}", false, 1, ""},
		{true, "", false, 2, ""},
		{false, "s {{file}}", false, 2, ""},
	}
	for _, c := range cases {
		if got := modeProblem(c.direct, c.sign, c.sandbox, c.slots); got != c.want {
			t.Errorf("modeProblem(%v, %q, %v, %d) = %q, want %q", c.direct, c.sign, c.sandbox, c.slots, got, c.want)
		}
	}
}

// call runs the program with the arguments; its exit code, stdout and stderr.
func call(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestVersionUsesTheProgramName(t *testing.T) {
	if code, out, _ := call("--version"); code != 0 || out != "forge-win-worker "+version+"\n" || progName != "forge-win-worker" {
		t.Errorf("--version = %d, %q", code, out)
	}
}

func TestRunRefusesBadOptions(t *testing.T) {
	t.Setenv("WIN_WORKER_TOKEN", "fww_a_b")
	const server = "http://127.0.0.1:9"
	cases := []struct {
		args []string
		want string // in stderr
	}{
		{[]string{"run", "--server", server, "--sandbox", "--slots", "2"}, "Windows Sandbox runs one at a time: --slots 1\n"},
		{[]string{"run", "--server", server, "--sandbox", "--direct"}, "pass one of --sandbox, --direct and --sign-template: a signing machine never builds\n"},
		{[]string{"run", "--server", server, "--sign-template", "sign {file}"}, "the signing command needs {{file}} where the file to sign goes\n"},
		{[]string{"run", "--server", server}, "pass --sandbox to build each job in a throwaway Windows Sandbox (or --direct on a VM of its own, or --sign-template for a signing machine)\n"},
		{[]string{"run", "--direct"}, ""},                                     // --server is required
		{[]string{"run", "--server", server, "--direct", "--slots", "3"}, ""}, // 1 or 2
		{[]string{"nonsense"}, ""},
	}
	for _, c := range cases {
		code, out, errText := call(c.args...)
		if code != 2 || !strings.Contains(errText, c.want) {
			t.Errorf("%q: exit %d, stderr %q; want 2 and %q", c.args, code, errText, c.want)
		}
		if out != "" {
			t.Errorf("%q: stdout %q", c.args, out)
		}
	}
}

func TestNoToken(t *testing.T) {
	t.Setenv("WIN_WORKER_TOKEN", "")
	os.Unsetenv("WIN_WORKER_TOKEN")
	code, _, errText := call("run", "--server", "http://127.0.0.1:9", "--direct")
	if code != 2 || !strings.Contains(errText, "no token: pass --token-file or set WIN_WORKER_TOKEN\n") {
		t.Errorf("exit %d, stderr %q", code, errText)
	}
	blank := filepath.Join(t.TempDir(), "token")
	os.WriteFile(blank, []byte("  \n"), 0o600)
	if code, _, errText := call("run", "--server", "http://127.0.0.1:9", "--direct", "--token-file", blank); code != 2 || !strings.Contains(errText, "no token") {
		t.Errorf("blank token file: exit %d, stderr %q", code, errText)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	if code, _, _ := call("run", "--server", "http://127.0.0.1:9", "--direct", "--token-file", missing); code != 2 {
		t.Errorf("missing token file: exit %d, want 2", code)
	}
}

func TestReadTokenTakesItOutOfTheEnvironment(t *testing.T) {
	t.Setenv("WIN_WORKER_TOKEN", "  fww_env_x \n")
	token, err := readToken("")
	if err != nil || token != "fww_env_x" {
		t.Errorf("readToken = %q, %v", token, err)
	}
	if _, ok := os.LookupEnv("WIN_WORKER_TOKEN"); ok {
		t.Errorf("WIN_WORKER_TOKEN is still in the worker's environment")
	}
	t.Setenv("WIN_WORKER_TOKEN", "fww_env_x")
	file := filepath.Join(t.TempDir(), "token")
	os.WriteFile(file, []byte("fww_file_y\n"), 0o600)
	token, err = readToken(file)
	if err != nil || token != "fww_file_y" {
		t.Errorf("readToken(file) = %q, %v; the file wins", token, err)
	}
	if _, ok := os.LookupEnv("WIN_WORKER_TOKEN"); ok {
		t.Errorf("WIN_WORKER_TOKEN stayed although the file was used")
	}
	if token, err := readToken(""); err != nil || token != "" {
		t.Errorf("readToken without a token = %q, %v", token, err)
	}
	if _, err := readToken(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Errorf("a missing token file passed")
	}
}

func TestDevicesNeedTheSandbox(t *testing.T) {
	for _, mode := range [][]string{{"--direct"}, {"--sign-template", "s {{file}}"}} {
		t.Setenv("WIN_WORKER_TOKEN", "fww_a_b")
		args := append([]string{"run", "--server", "http://127.0.0.1:9", "--devices", "--work", t.TempDir()}, mode...)
		code, _, errText := call(args...)
		if code != 2 || !strings.Contains(errText, "--devices needs --sandbox: the agent works only in a Windows Sandbox") {
			t.Errorf("%q: exit %d, stderr %q", args, code, errText)
		}
		if _, ok := os.LookupEnv("WIN_WORKER_TOKEN"); ok {
			t.Errorf("the token stayed in the environment after it was read")
		}
	}
	t.Setenv("WIN_WORKER_TOKEN", "fww_a_b")
	_, _, errText := call("run", "--server", "http://127.0.0.1:9", "--devices", "--direct", "--slots", "2", "--work", t.TempDir())
	if !strings.Contains(errText, "taking build jobs from http://127.0.0.1:9, 2 at once") {
		t.Errorf("stderr = %q, want the start line", errText)
	}
}

// fakeMachine swaps lookPath and goos for the test.
func fakeMachine(t *testing.T, system string, found ...string) *[]string {
	t.Helper()
	oldLook, oldOS := lookPath, goos
	t.Cleanup(func() { lookPath, goos = oldLook, oldOS })
	var asked []string
	goos = system
	lookPath = func(name string) (string, error) {
		asked = append(asked, name)
		for _, f := range found {
			if f == name {
				return `C:\tools\` + name, nil
			}
		}
		return "", errors.New("not found")
	}
	return &asked
}

const (
	notWindows = "FAIL this is not Windows: WinUI 3 apps build on Windows only"
	noDotnet   = "FAIL dotnet is missing: install the .NET 10 SDK"
	noVpk      = "FAIL vpk is missing: dotnet tool install -g vpk --version 1.2.161"
	noSandbox  = `FAIL Windows Sandbox is off: turn on the Windows feature "Windows Sandbox" (or build with --direct on a VM of its own)`
)

func TestCheck(t *testing.T) {
	cases := []struct {
		os    string
		found []string
		args  []string
		code  int
		lines []string
	}{
		{"windows", []string{"dotnet", "vpk", "WindowsSandbox.exe"}, nil, 0, []string{"this machine is ready"}},
		{"windows", nil, nil, 1, []string{noDotnet, noVpk, noSandbox}},
		{"windows", []string{"dotnet", "vpk"}, nil, 1, []string{noSandbox}},
		{"windows", []string{"dotnet", "vpk"}, []string{"--sign"}, 0, []string{"this machine is ready"}},
		{"windows", []string{"dotnet"}, []string{"--sign"}, 1, []string{noVpk}},
		{"linux", []string{"dotnet", "vpk", "WindowsSandbox.exe"}, nil, 1, []string{notWindows}},
		{"darwin", nil, nil, 1, []string{notWindows, noDotnet, noVpk}},
	}
	for _, c := range cases {
		asked := fakeMachine(t, c.os, c.found...)
		code, out, _ := call(append([]string{"check"}, c.args...)...)
		if want := strings.Join(c.lines, "\n") + "\n"; code != c.code || out != want {
			t.Errorf("%s with %q, check %q: exit %d, stdout %q; want %d, %q", c.os, c.found, c.args, code, out, c.code, want)
		}
		sandboxAsked := strings.Contains(strings.Join(*asked, ","), "WindowsSandbox.exe")
		if sandboxAsked != (c.os == "windows" && len(c.args) == 0) {
			t.Errorf("%s, check %q: looked for %q", c.os, c.args, *asked)
		}
	}
	if got := checkSetup("windows", func(string) (string, error) { return "", errors.New("no") }, false); len(got) != 3 || got[2] != noSandbox {
		t.Errorf("checkSetup = %q", got)
	}
}

func TestAServiceIsNotForTheSandbox(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	os.WriteFile(token, []byte("fww_a_b\n"), 0o600)
	const refused = "Windows Sandbox needs a signed-in session: run the worker as a task at sign-in, not as a service"
	for _, mode := range [][]string{{"--sandbox"}, {"--sandbox", "--devices"}, {"--direct", "--devices"}} {
		args := append([]string{"service", "install", "--server", "https://forge.example", "--token-file", token}, mode...)
		if code, _, errText := call(args...); code != 2 || !strings.Contains(errText, refused) {
			t.Errorf("%q: exit %d, stderr %q", args, code, errText)
		}
	}
	t.Setenv("WIN_WORKER_TOKEN", "fww_a_b")
	code, _, errText := call("service", "install", "--server", "https://forge.example", "--direct")
	if code != 2 || !strings.Contains(errText, "--token-file") {
		t.Errorf("a service without --token-file: exit %d, stderr %q", code, errText)
	}
	if code, _, _ := call("service", "restart"); code != 2 {
		t.Errorf("service restart: exit %d, want 2", code)
	}
}
