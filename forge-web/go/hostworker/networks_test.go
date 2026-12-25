package hostworker_test

// The app's network and its database's address (UW06a's fix round, points 3 to 5). gVisor's containers cannot ask
// Docker's name server, so DATABASE_URL holds an address, and it must stay the same after every restart: the worker
// picks the network's /24 itself, containers get addresses of its upper half, and the database a fixed one below.
// Python named the container and left the subnet to Docker; no Python test.

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const (
	shopNet = "forge-shop-staging"
	// shopDBAddress is the database's address when no other network was there first.
	shopDBAddress = "10.88.0.2"
	noAddress     = "the database has no usable address on the network " + shopNet
	noNetworkMade = "the app's network could not be made: "
)

// networksMade are the `network create` calls for the app's network.
func (d *dockerStandIn) networksMade(name string) [][]string {
	return slices.DeleteFunc(d.callsOf("network"), func(c []string) bool { return c[1] != "create" || c[len(c)-1] != name })
}

// urlHost is the host of the DATABASE_URL a container got ("" without one).
func (d *dockerStandIn) urlHost(container string) string {
	for _, line := range strings.Split(d.envFile(container), "\n") {
		if url, ok := strings.CutPrefix(line, "DATABASE_URL=postgresql://app:"); ok {
			_, at, _ := strings.Cut(url, "@")
			return strings.TrimSuffix(at, ":5432/app")
		}
	}
	return ""
}

func TestTheAppsNetworkIsTheFirstFreeOne(t *testing.T) {
	all := make([]string, 256)
	for i := range all {
		all[i] = fmt.Sprintf("10.88.%d.0/24", i)
	}
	for _, tc := range []struct {
		name  string
		there [][]string // the subnets of the networks that are there already
		want  int        // the third number of the app's; -1: none is free
	}{
		{"only Docker's own networks", nil, 0},
		{"another app's", [][]string{{"10.88.0.0/24"}}, 1},
		{"a gap", [][]string{{"10.88.0.0/24"}, {"10.88.2.0/24"}}, 1},
		{"a larger one", [][]string{{"10.88.0.0/22"}}, 4},
		{"a smaller one", [][]string{{"10.88.0.64/26"}}, 1},
		{"one with two subnets", [][]string{{"fd00:88::/64", "10.88.0.0/24"}, {"10.88.1.0/24"}}, 2},
		{"others and none", [][]string{{"fd00:88::/64"}, {"172.17.0.0/16"}, {"10.87.1.0/24"}, {}}, 0},
		{"the last one", [][]string{{"10.88.0.0/17"}, all[128:255]}, 255},
		{"all of them", [][]string{all[:100], all[100:]}, -1},
		{"one over all of them", [][]string{{"10.88.0.0/16"}}, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			d := newDockerStandIn()
			for i, subnets := range tc.there {
				d.addNetwork("other-"+itoa(i), nil, subnets...)
			}
			result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), sourceOf(t, dir, "1"), nil)
			made := d.networksMade(shopNet)
			if tc.want < 0 {
				if result.OK || result.Error != noNetworkMade+"no /24 of 10.88.0.0/16 is free" || result.Hint == "" || len(made) != 0 {
					t.Errorf("result = %+v, made %q", result, made)
				}
				return
			}
			if !result.OK {
				t.Fatalf("result = %+v", result)
			}
			base := fmt.Sprintf("10.88.%d.", tc.want)
			want := [][]string{{"network", "create", "--driver", "bridge", "--subnet", base + "0/24", "--ip-range", base + "128/25",
				"--label", "forge.app=shop", "--label", "forge.database=" + base + "2", shopNet}}
			if !reflect.DeepEqual(made, want) {
				t.Errorf("network create = %q, want %q", made, want)
			}
			if ip := argAfter(runNamed(t, d, shopDB), "--ip"); ip != base+"2" {
				t.Errorf("the database runs with --ip %q", ip)
			}
			if got := d.urlHost("forge-shop-staging-api-r1"); got != base+"2" {
				t.Errorf("DATABASE_URL names %q, want %s2", got, base)
			}
		})
	}
}

// refusing answers every create of the app's network whose subnet ends the wanted way with text.
func refusing(text string, subnets ...string) answer {
	return func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if args[0] != "network" || args[1] != "create" || args[len(args)-1] != shopNet ||
			(len(subnets) > 0 && !slices.Contains(subnets, argAfter(args, "--subnet"))) {
			return pass()
		}
		return res(1, "", text), nil, true
	}
}

func TestASubnetThatOverlapsIsNotTheLastTry(t *testing.T) {
	for _, text := range []string{
		poolSaysNo,
		"Error response from daemon: cannot create network 7e1f (br-7e1f): conflicts with network 9c2a (br-9c2a): networks have overlapping IPv4",
	} {
		dir := t.TempDir()
		d := newDockerStandIn()
		d.setHook(refusing(text, "10.88.0.0/24", "10.88.1.0/24"))
		result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), sourceOf(t, dir, "1"), nil)
		if got := d.networkLabel(shopNet, "forge.database"); !result.OK || got != "10.88.2.2" ||
			d.urlHost("forge-shop-staging-api-r1") != got {
			t.Errorf("%s: result = %+v, the database at %q, want the third subnet", text, result, got)
		}
	}
}

func TestSubnetsAreNotTriedForEver(t *testing.T) {
	for _, tc := range []struct {
		text  string
		tries int
	}{{poolSaysNo, 5}, {"Error response from daemon: could not add bridge: permission denied", 1}} {
		dir := t.TempDir()
		d := newDockerStandIn()
		d.setHook(refusing(tc.text))
		result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), sourceOf(t, dir, "1"), nil)
		if result.OK || result.Error != noNetworkMade+tc.text || result.Hint != "see the Docker daemon's log" {
			t.Errorf("result = %+v", result)
		}
		var tried []string
		for _, c := range d.networksMade(shopNet) {
			tried = append(tried, argAfter(c, "--subnet"))
		}
		if len(slices.Compact(slices.Clone(tried))) != tc.tries || len(tried) != tc.tries {
			t.Errorf("%s: tried %q, want %d different ones", tc.text, tried, tc.tries)
		}
		if started := withLabel(d.runs(), "forge.env=staging"); len(started) != 0 {
			t.Errorf("services ran without a network: %q", started)
		}
	}
}

func TestNetworksThatCannotBeMadeFailTheRelease(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"forge-build", "the build network could not be made: no address pool left"},
		{shopNet, noNetworkMade + "no address pool left"},
	} {
		dir := t.TempDir()
		d := newDockerStandIn()
		d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
			if len(args) > 2 && args[0] == "network" && args[1] == "create" && args[len(args)-1] == tc.name {
				return res(1, "", "no address pool left"), nil, true
			}
			return hostworker.DockerResult{}, nil, false
		}
		result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
		if result.OK || result.Error != tc.text || result.Hint != "see the Docker daemon's log" {
			t.Errorf("%s: result = %+v", tc.name, result)
		}
	}
}

func TestNetworksThatCannotBeListedFailTheRelease(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.setHook(answers(reply{having("network", "ls"), res(1, "", "Cannot connect to the Docker daemon")}))
	result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), sourceOf(t, dir, "1"), nil)
	if result.OK || result.Error != noNetworkMade+"Cannot connect to the Docker daemon" || len(d.networksMade(shopNet)) != 0 {
		t.Errorf("result = %+v, made %q; want no guess at a subnet", result, d.networksMade(shopNet))
	}
}

func TestAppsThatStartAtOnceGetNetworksOfTheirOwn(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.delay = func(args []string) time.Duration { // all have looked at the networks before the first one is made
		if args[0] == "network" && (args[1] == "ls" || slices.Contains(args, "--ip-range")) {
			return 50 * time.Millisecond
		}
		return 0
	}
	r := runnerFor(dir, d)
	apps := []string{"shop", "blog", "wiki", "mail"}
	var jobs []chan outcome
	for _, app := range apps {
		jobs = append(jobs, runAsync(r, t.Context(), envJob(host.Release, app, host.Staging, 1, nil), sourceOf(t, dir, app)))
	}
	seen := map[string]string{}
	for i, done := range jobs {
		if o := waitFor(t, "a release", done); o.err != nil || !o.result.OK {
			t.Errorf("%s = %+v, %v", apps[i], o.result, o.err)
		}
		address := d.networkLabel("forge-"+apps[i]+"-staging", "forge.database")
		if other, twice := seen[address]; twice || address == "" {
			t.Errorf("%s has the database address %q, as %s", apps[i], address, other)
		}
		seen[address] = apps[i]
		if got := d.urlHost("forge-" + apps[i] + "-staging-api-r1"); got != address {
			t.Errorf("%s's DATABASE_URL names %q, want %q", apps[i], got, address)
		}
	}
}

// TestANetworkThatGoesWhileTheyAreRead: a check ends between `network ls` and `network inspect`; docker then
// names the others and exits 1.
func TestANetworkThatGoesWhileTheyAreRead(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.addNetwork("a-check", nil, "10.88.0.0/24")
	d.addNetwork("forge-blog-staging", nil, "10.88.1.0/24")
	d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if args[0] != "network" || args[1] != "ls" {
			return pass()
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		listed := d.doNetwork(args[1:])
		delete(d.networks, "a-check")
		return listed, nil, true
	})
	result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), sourceOf(t, dir, "1"), nil)
	made := d.networksMade(shopNet)
	if !result.OK || len(made) == 0 {
		t.Fatalf("result = %+v, made %q", result, made)
	}
	if first := argAfter(made[0], "--subnet"); first == "10.88.1.0/24" {
		t.Errorf("the worker tried %s, which it had just read is taken", first)
	}
}

func TestTheNetworksLabelNamesTheDatabasesAddress(t *testing.T) {
	r, d, dir := releasedUpTo(t, 1)
	d.mu.Lock()
	delete(d.containers, shopDB) // somebody removed it; its volume and the network are there
	d.mu.Unlock()
	d.addNetwork(shopNet, map[string]string{"forge.app": "shop", "forge.database": "10.88.9.2"}, "10.88.9.0/24")
	before := len(d.networksMade(shopNet))
	if result := mustRun(t, r, deployJob(2, nil), sourceOf(t, dir, "2"), nil); !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if got := len(d.networksMade(shopNet)); got != before {
		t.Errorf("the network was made again")
	}
	if got := d.addressOf(shopDB); got != "10.88.9.2" || d.urlHost("forge-shop-staging-api-r2") != got {
		t.Errorf("the database is at %q, DATABASE_URL names %q; want the label's address", got, d.urlHost("forge-shop-staging-api-r2"))
	}
}

func TestAnOddLabelIsNoAddress(t *testing.T) {
	for _, label := range []string{"the database", "10.88.5.2;x", "10.88.5.2/24", "0.0.0.0", "127.0.0.1", "fd00::2", "10.88.5.2 10.88.5.3"} {
		dir := t.TempDir()
		d := newDockerStandIn()
		d.addNetwork(shopNet, map[string]string{"forge.app": "shop", "forge.database": label}, "10.88.5.0/24")
		result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), sourceOf(t, dir, "1"), nil)
		if result.OK || result.Error != noAddress || result.Hint == "" {
			t.Errorf("label %q: result = %+v, want %q", label, result, noAddress)
		}
		if started := withLabel(d.runs(), "forge.env=staging"); len(started) != 0 {
			t.Errorf("label %q: services ran: %q", label, started)
		}
	}
}

func TestADatabaseKeepsItsAddressWhenItStartsAgain(t *testing.T) {
	r, d, dir := releasedUpTo(t, 1)
	d.setRunning(t, shopDB, false)
	// Containers that start while the database is down cannot take its address: Docker gives them others.
	for i := range 3 {
		d.mu.Lock()
		c := &standInContainer{running: true, network: shopNet}
		if wrong := d.join(c); wrong != "" || c.address == shopDBAddress {
			t.Errorf("a container got the address %q, %s", c.address, wrong)
		}
		d.containers["passing-"+itoa(i)] = c
		d.mu.Unlock()
	}
	if result := mustRun(t, r, deployJob(2, nil), sourceOf(t, dir, "2"), nil); !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !d.running(shopDB) || d.addressOf(shopDB) != shopDBAddress {
		t.Errorf("the database runs: %v, at %q", d.running(shopDB), d.addressOf(shopDB))
	}
	for _, name := range []string{"forge-shop-staging-api-r1", "forge-shop-staging-api-r2"} {
		if got := d.urlHost(name); got != shopDBAddress {
			t.Errorf("%s has the database %q, want %s", name, got, shopDBAddress)
		}
	}
}

// setRunning starts or stops a container behind the runner's back.
func (d *dockerStandIn) setRunning(t *testing.T, name string, running bool) {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		t.Fatalf("no container %s", name)
	}
	if wrong := d.startOrStop(c, running); wrong != "" {
		t.Fatalf("%s: %s", name, wrong)
	}
}

// TestANetworkWithoutTheLabelStaysAsItIs: the Python worker's network. Docker gives the database its address,
// another one after a restart, so the worker asks for it whenever it hands out the URL.
func TestANetworkWithoutTheLabelStaysAsItIs(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.addNetwork(shopNet, map[string]string{"forge.app": "shop"}, "172.18.0.0/16")
	r := runnerFor(dir, d)
	deploy := func(n int) {
		t.Helper()
		if result := mustRun(t, r, deployJob(n, nil), sourceOf(t, dir, itoa(n)), nil); !result.OK {
			t.Fatalf("release %d = %+v", n, result)
		}
	}
	deploy(1)
	if db := runNamed(t, d, shopDB); slices.Contains(db, "--ip") {
		t.Errorf("the database's run has an --ip Docker refuses here: %q", db)
	}
	first := d.addressOf(shopDB)
	if got := d.urlHost("forge-shop-staging-api-r1"); got != first || first == "" {
		t.Errorf("DATABASE_URL names %q, want the database's address %q", got, first)
	}
	d.setRunning(t, shopDB, false)
	d.mu.Lock()
	taker := &standInContainer{network: shopNet}
	d.containers["taker"] = taker
	d.mu.Unlock()
	d.setRunning(t, "taker", true)
	deploy(2)
	second := d.addressOf(shopDB)
	if second == first {
		t.Fatalf("the stand-in gave the database its old address %s again", first)
	}
	if got := d.urlHost("forge-shop-staging-api-r2"); got != second {
		t.Errorf("after the restart DATABASE_URL names %q, want %q", got, second)
	}
	if changed := slices.DeleteFunc(d.callsOf("network"), func(c []string) bool {
		return c[1] == "inspect" || c[1] == "ls" || c[len(c)-1] == "forge-build"
	}); len(changed) != 0 {
		t.Errorf("the worker changed networks: %q", changed)
	}
}

// oddAddresses is what docker may print for a container without an address of its own.
var oddAddresses = map[string]hostworker.DockerResult{
	"nothing":        res(0, "", ""),
	"an empty line":  res(0, "\n", ""),
	"a word":         res(0, "invalid IP\n", ""),
	"no value":       res(0, "<no value>\n", ""),
	"two addresses":  res(0, "10.0.0.9 10.0.0.10\n", ""),
	"two lines":      res(0, "10.0.0.9\n10.0.0.10\n", ""),
	"a network":      res(0, "10.88.0.2/24\n", ""),
	"every address":  res(0, "0.0.0.0\n", ""),
	"itself":         res(0, "127.0.0.1\n", ""),
	"IPv6":           res(0, "fd00::2\n", ""),
	"a port":         res(0, "10.0.0.9:5432\n", ""),
	"no container":   res(1, "", "Error response from daemon: No such container: x"),
	"exit 1 with it": res(1, "10.0.0.9\n", "template parsing error"),
}

// asksAddress matches the call that asks docker for the address of a database.
func asksAddress(args []string) bool {
	return slices.Contains(args, "inspect") && strings.HasSuffix(args[len(args)-1], "-db") &&
		slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "IPAddress") })
}

func TestWithoutAnAddressThereIsNoURL(t *testing.T) {
	for name, printed := range oddAddresses {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d := newDockerStandIn()
			d.addNetwork(shopNet, map[string]string{"forge.app": "shop"}, "172.18.0.0/16")
			d.setHook(answers(reply{asksAddress, printed}))
			r := runnerFor(dir, d)
			for _, kind := range []host.JobKind{host.Release, host.Migrate} {
				if result := mustRun(t, r, shopJob(kind, 1, nil), sourceOf(t, dir, "1"), nil); result.OK || result.Error != noAddress || result.Hint == "" {
					t.Errorf("%s: result = %+v, want %q", kind, result, noAddress)
				}
			}
			for _, role := range []string{"forge.env=staging", "forge.role=migrate"} {
				if started := withLabel(d.runs(), role); len(started) != 0 {
					t.Errorf("ran without a database's address: %q", started)
				}
			}
			if d.indexOf(asksAddress) < 0 {
				t.Errorf("docker was not asked for the address: %q", d.callsOf("inspect"))
			}

			result := mustRun(t, r, shopJob(host.Check, 1, nil), sourceOf(t, dir, "1"), nil)
			if result.OK || !strings.HasPrefix(result.Error, "the database has no usable address on the network forge-check-") {
				t.Errorf("check: result = %+v", result)
			}
			if steps := withLabel(d.runs(), "forge.role=check"); len(steps) != 0 {
				t.Errorf("the check's steps ran: %q", steps)
			}
			nothingLeft(t, "a check without a database's address", d, dir)
		})
	}
}
