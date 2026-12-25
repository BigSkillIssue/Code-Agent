package main

// The containers' name servers (docs/umbau/uw06-port-note.md, "Fix round", points 6, 7 and 9): `run` writes
// <data>/resolv.conf before it takes jobs, from --dns or the host's own files; doctor looks a name up with it.
// No Python test: Python's containers ask Docker's 127.0.0.11, which gVisor cannot reach. What NameServers and
// WriteResolvConf do with odd values and files is in hostworker/resolvconf_test.go.

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

const dnsOptions = "options timeout:2 attempts:2\n"

// textOf is the file's text ("" without the file).
func textOf(path string) string {
	text, _ := os.ReadFile(path)
	return string(text)
}

// hostFile writes a resolv.conf as the host's.
func hostFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestTheHostsNameServerFiles: systemd-resolved's list of the real servers first, since /etc/resolv.conf then
// names only 127.0.0.53, which no container reaches.
func TestTheHostsNameServerFiles(t *testing.T) {
	if got, want := osEnv().resolvConfs, []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"}; !slices.Equal(got, want) {
		t.Errorf("osEnv reads %q, want %q", got, want)
	}
}

func TestRunWritesTheContainersNameServers(t *testing.T) {
	stub := hostFile(t, "nameserver 127.0.0.53\n")
	actual := hostFile(t, "nameserver 192.168.1.1\nnameserver 185.12.64.1\nnameserver 185.12.64.2\n")
	gone := filepath.Join(t.TempDir(), "none")
	for name, tc := range map[string]struct {
		files, args []string
		want        string
	}{
		"--dns":                         {[]string{actual}, []string{"--dns", "1.1.1.1", "--dns", "8.8.8.8", "--dns=1.1.1.1"}, "nameserver 1.1.1.1\nnameserver 8.8.8.8\n"},
		"three --dns":                   {nil, []string{"--dns", "1.1.1.1", "--dns", "8.8.8.8", "--dns", "9.9.9.9"}, "nameserver 1.1.1.1\nnameserver 8.8.8.8\nnameserver 9.9.9.9\n"},
		"the host's first file":         {[]string{actual, stub}, nil, "nameserver 185.12.64.1\nnameserver 185.12.64.2\n"},
		"the second, no first":          {[]string{gone, actual}, nil, "nameserver 185.12.64.1\nnameserver 185.12.64.2\n"},
		"no server the containers have": {[]string{gone, stub}, nil, "nameserver 9.9.9.9\nnameserver 149.112.112.112\n"},
	} {
		t.Run(name, func(t *testing.T) {
			data := readyData(t, "fhw_"+hostID+"_x")
			// The last start's file: the new one takes its place.
			if err := os.WriteFile(filepath.Join(data, "resolv.conf"), []byte("nameserver 10.0.0.1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			e, cancel := testEnv(t, nil)
			e.resolvConfs = tc.files
			if code, stderr := serveUntilPolled(t, e, cancel, pollCounter(t), append([]string{"--data", data}, tc.args...)...); code != 0 {
				t.Fatalf("run = exit %d (stderr %q)", code, stderr)
			}
			path := filepath.Join(data, "resolv.conf")
			if got := textOf(path); got != tc.want+dnsOptions {
				t.Errorf("resolv.conf = %q, want %q", got, tc.want+dnsOptions)
			}
			posixMode(t, path, 0o644) // the containers' user reads it
		})
	}
}

func TestRunRefusesNameServersNoContainerReaches(t *testing.T) {
	polls := pollCounter(t)
	for name, tc := range map[string]struct {
		args []string
		why  string
	}{
		"no address":      {[]string{"--dns", "dns.example"}, "not an IPv4 address"},
		"empty":           {[]string{"--dns", ""}, "not an IPv4 address"},
		"IPv6":            {[]string{"--dns", "2620:fe::fe"}, "not an IPv4 address"},
		"two in one":      {[]string{"--dns", "9.9.9.9,1.1.1.1"}, "not an IPv4 address"},
		"resolved's":      {[]string{"--dns", "127.0.0.53"}, "private or reserved"},
		"the router":      {[]string{"--dns", "9.9.9.9", "--dns", "192.168.1.1"}, "private or reserved"},
		"more than three": {[]string{"--dns", "1.1.1.1", "--dns", "8.8.8.8", "--dns", "9.9.9.9", "--dns", "1.0.0.1"}, "at most 3 name servers"},
	} {
		t.Run(name, func(t *testing.T) {
			data := readyData(t, "fhw_"+hostID+"_x")
			code, stderr := runBriefly(t, append([]string{"run", "--server", polls.url, "--data", data}, tc.args...)...)
			if code != 2 || !strings.HasPrefix(stderr, "error: ") || !strings.Contains(stderr, "--dns") || !strings.Contains(stderr, tc.why) {
				t.Errorf("run = exit %d, %q; want 2 and %q", code, stderr, tc.why)
			}
			if _, err := os.Lstat(filepath.Join(data, "resolv.conf")); err == nil {
				t.Errorf("a refused option wrote resolv.conf")
			}
		})
	}
	if n := polls.count(); n != 0 {
		t.Errorf("%d polls with a refused --dns, want none", n)
	}
}

// TestRunNeedsTheContainersNameServers: without the file every build would fail, so the worker does not start.
func TestRunNeedsTheContainersNameServers(t *testing.T) {
	data := readyData(t, "fhw_"+hostID+"_x")
	if err := os.MkdirAll(filepath.Join(data, "resolv.conf", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	polls := pollCounter(t)
	code, stderr := runBriefly(t, "run", "--server", polls.url, "--data", data)
	if code != 2 || !strings.HasPrefix(stderr, "error: ") || !strings.Contains(stderr, "resolv.conf") || polls.count() != 0 {
		t.Errorf("run = exit %d, %q, %d polls; want 2, a reason with the file's name and none", code, stderr, polls.count())
	}
}

// lookingDocker is doctorDocker whose look-up of a name also copies the resolv.conf it was given to seen,
// and fails when fail is set.
func lookingDocker(t *testing.T, fail bool) (program, log, seen string) {
	t.Helper()
	program, log = doctorDocker(t)
	seen = filepath.Join(filepath.Dir(log), "seen")
	script := textOf(program)
	last := ""
	if fail {
		last = " echo \"nslookup: can't resolve\" >&2; exit 1"
	}
	look := "  *target=/etc/resolv.conf*) file=\"${*#*source=}\"; cat \"${file%%,*}\" > '" + seen + "' || exit 125;" + last + " ;;\n"
	script = strings.Replace(script, "  \"run --rm \"*) ;;\n", look+"  \"run --rm \"*) ;;\n", 1)
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program, log, seen
}

// TestDoctorLooksANameUpAsTheContainersDo: with the file `run` wrote; before the first `run` with one of the
// same content that `run` without --dns would write, which doctor takes away again (it changes nothing).
func TestDoctorLooksANameUpAsTheContainersDo(t *testing.T) {
	program, log, seen := lookingDocker(t, false)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	e := realChecks(t)
	e.resolvConfs = []string{hostFile(t, "nameserver 185.12.64.1\n")}

	data := readyData(t, "fhw_"+hostID+"_x")
	written := "nameserver 1.1.1.1\n" + dnsOptions
	if err := hostworker.WriteResolvConf(data, []string{"1.1.1.1"}); err != nil {
		t.Fatal(err)
	}
	_, out, _ := call(e, "doctor", "--data", data, "--docker", program)
	if !strings.Contains(out, "ok   names: a gVisor container finds pypi.org\n") || textOf(seen) != written {
		t.Errorf("doctor printed %q, its container's resolv.conf = %q, want %q", out, textOf(seen), written)
	}
	if want := "source=" + hostworker.ResolvConf(data) + ","; !strings.Contains(textOf(log), want) {
		t.Errorf("docker ran %q, want the file of `run` (%s)", textOf(log), want)
	}

	fresh := "nameserver 185.12.64.1\n" + dnsOptions
	for name, data := range map[string]string{"before the first run": readyData(t, ""), "no data folder": filepath.Join(t.TempDir(), "none")} {
		_ = os.Remove(seen)
		_, before := os.Stat(data)
		_, out, _ := call(e, "doctor", "--data", data, "--docker", program)
		if !strings.Contains(out, "ok   names: a gVisor container finds pypi.org\n") || textOf(seen) != fresh {
			t.Errorf("%s: doctor printed %q, its container's resolv.conf = %q, want %q", name, out, textOf(seen), fresh)
		}
		if _, err := os.Lstat(hostworker.ResolvConf(data)); err == nil {
			t.Errorf("%s: doctor wrote %s", name, hostworker.ResolvConf(data))
		}
		if _, after := os.Stat(data); (before == nil) != (after == nil) {
			t.Errorf("%s: doctor made the data folder", name)
		}
	}
	if left, _ := os.ReadDir(temp); len(left) != 0 {
		t.Errorf("doctor left %v in the temporary folder", left)
	}
}

func TestDoctorSaysWhenNoNameIsFound(t *testing.T) {
	program, _, _ := lookingDocker(t, true)
	data := readyData(t, "fhw_"+hostID+"_x")
	code, out, _ := call(realChecks(t), "doctor", "--data", data, "--docker", program)
	want := []string{"ok   gVisor", "FAIL user namespaces", "ok   worker user", "ok   sandbox", "ok   build network", "FAIL names",
		"ok   host key", "ok   token", "ok   disk"}
	if code != 1 || !slices.Equal(checkNames(out), want) {
		t.Errorf("doctor = exit %d\n%s\nwant 1 and %q", code, out, want)
	}
	if !strings.Contains(out, "FAIL names: a gVisor container does not find pypi.org: nslookup: can't resolve\n     fix: ") {
		t.Errorf("doctor printed %q, want the look-up's own words and a fix", out)
	}
}

// TestRunWritesTheNameServersBeforeItCleansUp: a job's container could otherwise start without them. The
// docker program looks for the file when the clean-up asks it for the containers.
func TestRunWritesTheNameServersBeforeItCleansUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script; the host worker runs on Linux")
	}
	data := readyData(t, "fhw_"+hostID+"_x")
	folder := t.TempDir()
	there, fake := filepath.Join(folder, "there"), filepath.Join(folder, "docker")
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"  *Runtimes*) echo '{\"runc\": {}, \"runsc\": {}}' ;;\n" +
		"  *SecurityOptions*) echo '[\"name=seccomp,profile=builtin\"]' ;;\n" +
		"  'ps -aq --filter label=forge.job') cp '" + hostworker.ResolvConf(data) + "' '" + there + "' ;;\nesac\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, cancel := testEnv(t, nil)
	e.host = osEnv().host
	if code, stderr := serveUntilPolled(t, e, cancel, pollCounter(t), "--data", data, "--docker", fake, "--dns", "1.1.1.1"); code != 0 {
		t.Fatalf("run = exit %d (stderr %q)", code, stderr)
	}
	if got := textOf(there); got != "nameserver 1.1.1.1\n"+dnsOptions {
		t.Errorf("resolv.conf at the clean-up = %q", got)
	}
}
