package hostworker_test

// The name servers of gVisor's containers (UW06a's fix round, points 6 and 7): Docker's own at 127.0.0.11 does not
// exist inside runsc, and the firewall closes private networks, so the worker chooses public ones and writes a
// resolv.conf that the containers which reach the internet mount. Python has no such file yet; no Python test.

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// fallbackServers are the servers when nothing better is known.
var fallbackServers = []string{"9.9.9.9", "149.112.112.112"}

// resolvFile writes a host's resolv.conf and returns its path.
func resolvFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTheHostsNameServersAreTakenWherePublic(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "resolv.conf")
	for _, tc := range []struct {
		name  string
		files []string // what the files hold, in the order they are read; "missing" for none
		want  []string
	}{
		{"systemd's own list first", []string{"nameserver 1.1.1.1\n", "nameserver 8.8.8.8\n"}, []string{"1.1.1.1"}},
		{"no systemd", []string{"missing", "nameserver 8.8.8.8\n"}, []string{"8.8.8.8"}},
		{"only the stub", []string{"missing", "nameserver 127.0.0.53\noptions edns0 trust-ad\nsearch lan\n"}, fallbackServers},
		{"only a router", []string{"nameserver 192.168.178.1\n", "nameserver 127.0.0.53\n"}, fallbackServers},
		{"a router, then a public one below", []string{"nameserver 192.168.178.1\n", "nameserver 8.8.4.4\n"}, []string{"8.8.4.4"}},
		{"private ones between", []string{"nameserver 10.0.0.1\nnameserver 9.9.9.10\nnameserver 172.16.3.4\nnameserver 100.100.100.100\n" +
			"nameserver 169.254.169.253\nnameserver 0.0.0.0\nnameserver 224.0.0.251\nnameserver 1.0.0.1\n"}, []string{"9.9.9.10", "1.0.0.1"}},
		{"IPv6", []string{"nameserver 2620:fe::fe\nnameserver fe80::1%eth0\nnameserver ::1\nnameserver ::ffff:1.1.1.1\nnameserver 1.1.1.1\n"}, []string{"1.1.1.1"}},
		{"only IPv6", []string{"nameserver 2620:fe::fe\n"}, fallbackServers},
		{"twice", []string{"nameserver 1.1.1.1\nnameserver 1.1.1.1\nnameserver 8.8.8.8\n"}, []string{"1.1.1.1", "8.8.8.8"}},
		{"four", []string{"nameserver 1.1.1.1\nnameserver 1.0.0.1\nnameserver 8.8.8.8\nnameserver 8.8.4.4\n"}, []string{"1.1.1.1", "1.0.0.1", "8.8.8.8"}},
		{"a private one does not count to the three", []string{"nameserver 10.0.0.1\nnameserver 1.1.1.1\nnameserver 1.1.1.1\nnameserver 1.0.0.1\nnameserver 8.8.8.8\n"},
			[]string{"1.1.1.1", "1.0.0.1", "8.8.8.8"}},
		{"written by hand", []string{"# nameserver 8.8.8.8\n; nameserver 8.8.4.4\r\n  nameserver\t1.1.1.1  \r\nnameserver 1.0.0.1 # second\nnameserver"}, []string{"1.1.1.1", "1.0.0.1"}},
		{"nonsense", []string{"nameserver\nnameserver dns.example\nnameserver 1.1.1\nnameserver 01.1.1.1\nnameservers 8.8.8.8\noptions nameserver 8.8.8.8\nnameserver 1.1.1.1:53\n\x00\xff"}, fallbackServers},
		{"empty", []string{"", ""}, fallbackServers},
		{"no file", []string{"missing", "missing"}, fallbackServers},
		{"no file asked", nil, fallbackServers},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			for _, text := range tc.files {
				if text == "missing" {
					paths = append(paths, missing)
				} else {
					paths = append(paths, resolvFile(t, text))
				}
			}
			got, err := hostworker.NameServers(nil, paths...)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("NameServers = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// TestTheHostsFileMayBeALink: /etc/resolv.conf is one on most hosts. What cannot be read is passed over.
func TestTheHostsFileMayBeALink(t *testing.T) {
	folder := t.TempDir()
	link := filepath.Join(folder, "resolv.conf")
	symlinkOrSkip(t, resolvFile(t, "nameserver 1.1.1.1\n"), link)
	if got, err := hostworker.NameServers(nil, link); err != nil || !slices.Equal(got, []string{"1.1.1.1"}) {
		t.Errorf("through a link = %q, %v", got, err)
	}
	dangling, loop := filepath.Join(folder, "dangling"), filepath.Join(folder, "loop")
	symlinkOrSkip(t, filepath.Join(folder, "nowhere"), dangling)
	symlinkOrSkip(t, loop, loop)
	next := resolvFile(t, "nameserver 8.8.8.8\n")
	if got, err := hostworker.NameServers(nil, dangling, loop, folder, next); err != nil || !slices.Equal(got, []string{"8.8.8.8"}) {
		t.Errorf("after a dangling link, a loop and a folder = %q, %v; want the next file's", got, err)
	}
}

func TestGivenNameServersWin(t *testing.T) {
	file := resolvFile(t, "nameserver 1.1.1.1\n")
	for _, tc := range []struct{ given, want []string }{
		{[]string{"9.9.9.10"}, []string{"9.9.9.10"}},
		{[]string{"8.8.8.8", "8.8.4.4", "1.0.0.1"}, []string{"8.8.8.8", "8.8.4.4", "1.0.0.1"}},
		{[]string{"8.8.8.8", "8.8.8.8"}, []string{"8.8.8.8"}},
	} {
		if got, err := hostworker.NameServers(tc.given, file); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("NameServers(%q) = %q, %v; want %q", tc.given, got, err, tc.want)
		}
	}
}

func TestAWrongNameServerIsRefusedWithAReason(t *testing.T) {
	file := resolvFile(t, "nameserver 1.1.1.1\n")
	const (
		noIPv4 = "not an IPv4 address"
		closed = "in a private or reserved network, which the firewall closes to the containers"
	)
	for value, why := range map[string]string{
		"": noIPv4, "dns.example": noIPv4, "9.9.9.9:53": noIPv4, "9.9.9.9/32": noIPv4, " 9.9.9.9": noIPv4, "9.9.9": noIPv4,
		"9.9.9.9\noptions attempts:9": noIPv4, "9.9.9.9 8.8.8.8": noIPv4, "09.9.9.9": noIPv4, "2620:fe::fe": noIPv4, "::ffff:9.9.9.9": noIPv4,
		"10.0.0.1": closed, "172.31.255.255": closed, "192.168.178.1": closed, "100.64.0.1": closed, "127.0.0.53": closed,
		"169.254.169.254": closed, "224.0.0.251": closed, "0.0.0.0": closed,
	} {
		for _, given := range [][]string{{value}, {"9.9.9.9", value}} {
			got, err := hostworker.NameServers(given, file)
			if err == nil || got != nil || !strings.Contains(err.Error(), "--dns") || !strings.Contains(err.Error(), why) ||
				strings.Contains(err.Error(), "\n") {
				t.Errorf("NameServers(%q) = %q, %v; want an error of one line with --dns and %q", given, got, err, why)
			}
		}
	}
	got, err := hostworker.NameServers([]string{"1.1.1.1", "1.0.0.1", "8.8.8.8", "8.8.4.4"}, file)
	if err == nil || got != nil || err.Error() != "--dns: at most 3 name servers" {
		t.Errorf("four servers = %q, %v", got, err)
	}
}

const oneServerConf = "nameserver 9.9.9.9\noptions timeout:2 attempts:2\n"

func TestTheResolvConfIsWrittenWhole(t *testing.T) {
	data := t.TempDir()
	path := filepath.Join(data, "resolv.conf")
	if got := hostworker.ResolvConf(data); got != path {
		t.Errorf("ResolvConf = %q, want %q", got, path)
	}
	for _, servers := range [][]string{fallbackServers, {"9.9.9.9"}} { // the second write replaces the first
		if err := hostworker.WriteResolvConf(data, servers); err != nil {
			t.Fatal(err)
		}
		want := "nameserver " + strings.Join(servers, "\nnameserver ") + "\noptions timeout:2 attempts:2\n"
		if text, err := os.ReadFile(path); err != nil || string(text) != want {
			t.Errorf("resolv.conf = %q, %v; want %q", text, err, want)
		}
		assertMode(t, path, 0o644) // the containers' user is another one, and the folder above keeps others out
	}
	if left, _ := os.ReadDir(data); len(left) != 1 {
		t.Errorf("beside resolv.conf there is %v", left)
	}
}

func TestTheResolvConfReplacesWhatIsThere(t *testing.T) {
	data, outside := t.TempDir(), filepath.Join(t.TempDir(), "victim")
	path := filepath.Join(data, "resolv.conf")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, outside, path)
	if err := hostworker.WriteResolvConf(data, []string{"9.9.9.9"}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		t.Errorf("resolv.conf is %v, %v; want a file instead of the link", info, err)
	}
	if text, _ := os.ReadFile(outside); string(text) != "keep" {
		t.Errorf("the write followed the link: %q", text)
	}
	if text, _ := os.ReadFile(path); string(text) != oneServerConf {
		t.Errorf("resolv.conf = %q", text)
	}

	// A folder in the way, and no data folder: errors, and nothing is made.
	blocked := t.TempDir()
	writeUnder(t, filepath.Join(blocked, "resolv.conf", "x"), "in the way")
	if err := hostworker.WriteResolvConf(blocked, []string{"9.9.9.9"}); err == nil {
		t.Errorf("a folder at resolv.conf is no error")
	}
	if left, _ := os.ReadDir(blocked); len(left) != 1 {
		t.Errorf("a failed write left %v", left)
	}
	none := filepath.Join(t.TempDir(), "none")
	if err := hostworker.WriteResolvConf(none, []string{"9.9.9.9"}); err == nil || exists(none) {
		t.Errorf("without its data folder = %v, made: %v", err, exists(none))
	}
}

// TestOnlyContainersThatReachTheInternetGetNameServers runs every job of an app and looks at all its containers:
// gVisor's on the build network or the app's own have the mount, once, and no others; the database is not one of
// them, since it asks for no names.
func TestOnlyContainersThatReachTheInternetGetNameServers(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	source := tarball(t, filepath.Join(dir, "s.tgz"), androidFiles())
	key, values := backupKey(t)
	for _, job := range []host.HostJob{
		shopJob(host.Check, 1, withStorage), shopJob(host.Migrate, 1, withStorage), deployJob(1, withStorage),
	} {
		if result := mustRun(t, r, job, source, nil); !result.OK {
			t.Fatalf("%s = %+v", job.Kind, result)
		}
	}
	mustRun(t, r, shopJob(host.Archive, 0, nil), "", values)
	mustRun(t, r, bundleJob(7), source, nil) // fails: the stand-in's gradle makes no bundle, but its container ran
	dr := &drill{d: d, r: r, dir: dir, key: key, values: values}
	dr.run(t, "a drill", dr.seal(t, goodBackup(t)))

	want := resolvMount(r.Data)[1]
	seen := map[string]int{}
	for _, run := range d.runs() {
		network := argAfter(run, "--network")
		open := (network == "forge-build" || network == shopNet) && !slices.Contains(run, "forge.role=database")
		mounts := valuesOf(run, "--mount")
		switch {
		case open && !slices.Equal(mounts, []string{want}):
			t.Errorf("a container that reaches the internet has --mount %q, want %q: %q", mounts, want, run)
		case !open && len(mounts) != 0:
			t.Errorf("a container on %s has --mount %q: %q", network, mounts, run)
		}
		if slices.ContainsFunc(run, func(a string) bool { return a == "--dns" || strings.HasPrefix(a, "--dns=") }) {
			t.Errorf("docker's own --dns only changes what 127.0.0.11 asks: %q", run)
		}
		if internal, _, _ := strings.Cut(strings.TrimPrefix(network, "forge-"), "-"); network == "none" || internal == "check" || internal == "drill" {
			seen["closed"]++
		} else if open {
			seen["open"]++
		} else {
			seen["database"]++
		}
	}
	// 2 builds twice (check, migrate), 1 migration, 2 services and Android's build; 3 steps, 2 databases, chown and
	// tar without the internet; the app's database.
	if seen["open"] != 8 || seen["closed"] < 7 || seen["database"] != 1 {
		t.Errorf("containers = %v, want 8 open ones, at least 7 closed ones and the database", seen)
	}
}

func TestTheCleanUpKeepsTheResolvConf(t *testing.T) {
	r, _, _ := releasedUpTo(t, 1)
	if err := hostworker.CleanUpHost(t.Context(), r); err != nil {
		t.Errorf("CleanUp = %v", err)
	}
	if text, err := os.ReadFile(filepath.Join(r.Data, "resolv.conf")); err != nil || string(text) != oneServerConf {
		t.Errorf("resolv.conf = %q, %v", text, err)
	}
	if runtime.GOOS != "windows" {
		assertMode(t, r.Data, 0o700)
	}
}
