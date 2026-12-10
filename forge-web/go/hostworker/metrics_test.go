package hostworker_test

// What the apps use (forge_hostworker/metrics.py), measured through a fake Docker.
//
// Ported from tests/test_host_ops.py: test_metering_adds_up_per_app -> TestMeteringAddsUpPerApp. The Python
// test makes its containers by running two releases through the real runner (UW06); here the fake Docker
// lists the same containers, stats and volumes directly, so only metrics.py is under test. The alert and
// sample tests of that file are the server's. TestMegabytes and TestOwner follow the port note, section 4.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// fakeDocker answers ps, stats and system df like tests/docker_standin.py and records every call.
type fakeDocker struct {
	mu         sync.Mutex
	calls      [][]string
	containers []fakeContainer
	stats      map[string]map[string]string // container -> its `docker stats` columns
	volumes    map[string]string            // volume -> its size as `system df` prints it
	fail       string                       // a command (first argument) that fails
}

type fakeContainer struct {
	name, app, env, role string
	running              bool
}

func (d *fakeDocker) Run(ctx context.Context, args ...string) (hostworker.DockerResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, append([]string(nil), args...))
	if len(args) > 0 && args[0] == d.fail {
		return hostworker.DockerResult{}, fmt.Errorf("docker %s: the daemon is away", args[0])
	}
	switch args[0] {
	case "ps":
		var lines []string
		for _, c := range d.containers {
			state := "exited"
			if c.running {
				state = "running"
			}
			lines = append(lines, strings.Join([]string{c.name, c.app, c.env, c.role, state}, "\t"))
		}
		return hostworker.DockerResult{Out: strings.Join(lines, "\n")}, nil
	case "stats":
		var lines []string
		for _, name := range args[1:] {
			if strings.HasPrefix(name, "-") || strings.Contains(name, "{{") {
				continue
			}
			row := map[string]string{"Name": name}
			for k, v := range d.stats[name] {
				row[k] = v
			}
			line, _ := json.Marshal(row)
			lines = append(lines, string(line))
		}
		return hostworker.DockerResult{Out: strings.Join(lines, "\n")}, nil
	case "system":
		var vols []map[string]string
		names := make([]string, 0, len(d.volumes))
		for name := range d.volumes {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			vols = append(vols, map[string]string{"Name": name, "Size": d.volumes[name]})
		}
		out, _ := json.Marshal(vols)
		return hostworker.DockerResult{Out: string(out)}, nil
	}
	return hostworker.DockerResult{}, nil
}

func (d *fakeDocker) called(command string) [][]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var found [][]string
	for _, c := range d.calls {
		if c[0] == command {
			found = append(found, c)
		}
	}
	return found
}

func near(got, want float64) bool { return math.Abs(got-want) < 1e-9*math.Max(1, math.Abs(want)) }

func TestMegabytes(t *testing.T) {
	cases := map[string]float64{
		"0B":       0,
		"1.2kB":    0.0012,
		"3.4MiB":   3.4 * 1024 * 1024 / 1e6,
		"100MiB":   104.8576,
		"1GiB":     1073.741824,
		"1.5GB":    1500,
		"200MB":    200,
		"500kB":    0.5,
		"1TB":      1e6,
		"2TiB":     2 * math.Pow(1024, 4) / 1e6,
		"512KiB":   0.524288,
		" 7 MB ":   7,
		"1000":     0.001, // no unit: bytes
		"5 b":      0.000005,
		"12XB":     0.000012, // an unknown unit counts as bytes
		"":         0,
		"--":       0,
		"-1MB":     0,
		"12 MB/s":  0,
		"N/A":      0,
		"1e3MB":    0,
		"100MiB /": 0,
	}
	for text, want := range cases {
		if got := hostworker.Megabytes(text); !near(got, want) {
			t.Errorf("Megabytes(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestOwner(t *testing.T) {
	cases := []struct {
		name, app, env   string
		wantApp, wantEnv string
		wantOK           bool
	}{
		{"forge-shop-staging-api-r1", "shop", "staging", "shop", "staging", true},
		{"forge-shop-staging-db", "", "", "shop", "staging", true},
		{"forge-my-shop-production-db", "", "", "my-shop", "production", true},
		{"forge-shop-test-db", "", "", "", "", false},
		{"forge-shop-staging-db-data", "", "", "", "", false},
		{"other", "", "", "", "", false},
		{"forge-shop-staging-api-r1", "shop", "", "", "", false},
		{"forge-Shop-staging-db", "", "", "", "", false},
	}
	for _, tc := range cases {
		app, env, ok := hostworker.Owner(tc.name, tc.app, tc.env)
		if app != tc.wantApp || env != tc.wantEnv || ok != tc.wantOK {
			t.Errorf("Owner(%q, %q, %q) = %q, %q, %v; want %q, %q, %v",
				tc.name, tc.app, tc.env, app, env, ok, tc.wantApp, tc.wantEnv, tc.wantOK)
		}
	}
}

// TestMeteringAddsUpPerApp ports test_metering_adds_up_per_app: shop (api, web and its database) and blog
// (api, and a web that is stopped), with stats, volumes and a file in shop's folder.
func TestMeteringAddsUpPerApp(t *testing.T) {
	data := t.TempDir()
	folder := filepath.Join(data, "apps", "shop-staging")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "upload.bin"), make([]byte, 1_000_000), 0o644); err != nil {
		t.Fatal(err)
	}
	docker := &fakeDocker{
		containers: []fakeContainer{
			{"forge-shop-staging-api-r1", "shop", "staging", "service", true},
			{"forge-shop-staging-web-r1", "shop", "staging", "service", true},
			{"forge-shop-staging-db", "shop", "", "database", true}, // no forge.env: known by its name
			{"forge-blog-production-api-r1", "blog", "production", "service", true},
			{"forge-blog-production-web-r1", "blog", "production", "service", false},
			{"forge-shop-staging-check-1", "shop", "staging", "check", true},
			{"forge-shop-staging-build-1", "shop", "staging", "build", true},
			{"forge-shop-staging-migrate-1", "shop", "staging", "migrate", false},
			{"stranger", "", "", "", true},
		},
		stats: map[string]map[string]string{
			"forge-shop-staging-api-r1":    {"CPUPerc": "12.5%", "MemUsage": "100MiB / 512MiB", "NetIO": "1MB / 2MB"},
			"forge-shop-staging-web-r1":    {"CPUPerc": "2.5%", "MemUsage": "20MiB / 256MiB", "NetIO": "500kB / 1.5MB"},
			"forge-shop-staging-db":        {"CPUPerc": "5.00%", "MemUsage": "1GiB / 2GiB", "NetIO": "0B / 0B"},
			"forge-blog-production-api-r1": {"CPUPerc": "1%", "MemUsage": "10MB / 512MiB", "NetIO": "3kB / 4kB"},
		},
		volumes: map[string]string{
			"forge-shop-staging-files":           "1.5GB",
			"forge-shop-staging-db-data":         "200MB",
			"forge-shop-staging-x-staging-files": "9GB",
		},
	}
	meter := &hostworker.Meter{Docker: docker, DataDir: data, Disk: fixedDisk(123_456_789_012, 500e9)}
	report, err := meter.Usage(context.Background())
	if err != nil {
		t.Fatalf("Usage = %v", err)
	}
	apps := map[string]host.AppUsage{}
	for _, a := range report.Apps {
		apps[a.App+"/"+string(a.Environment)] = a
	}
	if len(apps) != 2 || len(report.Apps) != 2 {
		t.Fatalf("apps = %+v, want shop/staging and blog/production", report.Apps)
	}
	shop, blog := apps["shop/staging"], apps["blog/production"]
	if shop.Containers != 3 || shop.Running != 3 || blog.Containers != 2 || blog.Running != 1 {
		t.Errorf("containers = shop %d/%d, blog %d/%d; want 3/3 and 2/1",
			shop.Running, shop.Containers, blog.Running, blog.Containers)
	}
	if !near(shop.CPUPercent, 20) || !near(blog.CPUPercent, 1) {
		t.Errorf("cpu = shop %v, blog %v; want 20 and 1", shop.CPUPercent, blog.CPUPercent)
	}
	if !near(shop.MemoryMB, 1144*1.048576) || !near(blog.MemoryMB, 10) {
		t.Errorf("memory = shop %v, blog %v; want %v and 10", shop.MemoryMB, blog.MemoryMB, 1144*1.048576)
	}
	if !near(shop.NetRxMB, 1.5) || !near(shop.NetTxMB, 3.5) || !near(blog.NetRxMB, 0.003) || !near(blog.NetTxMB, 0.004) {
		t.Errorf("net = shop %v/%v, blog %v/%v; want 1.5/3.5 and 0.003/0.004",
			shop.NetRxMB, shop.NetTxMB, blog.NetRxMB, blog.NetTxMB)
	}
	if shop.DiskMB < 1701 || shop.DiskMB >= 1702 { // its two volumes and its folder, not the other app's
		t.Errorf("shop disk = %v, want 1701 MB", shop.DiskMB)
	}
	if blog.DiskMB >= 1 {
		t.Errorf("blog disk = %v, want under 1 MB", blog.DiskMB)
	}
	if report.DiskFreeGB != 123.46 {
		t.Errorf("disk_free_gb = %v, want 123.46 (rounded to 2 places)", report.DiskFreeGB)
	}
	stats := docker.called("stats")
	if len(stats) != 1 {
		t.Fatalf("stats calls = %v, want 1", stats)
	}
	for _, stopped := range []string{"forge-blog-production-web-r1", "forge-shop-staging-check-1", "stranger"} {
		if slices.Contains(stats[0], stopped) {
			t.Errorf("stats asked for %s: %v", stopped, stats[0])
		}
	}
	if !slices.Contains(stats[0], "--no-stream") {
		t.Errorf("stats = %v, want --no-stream", stats[0])
	}
	ps := docker.called("ps")
	if len(ps) != 1 || !slices.Contains(ps[0], "-a") || !slices.Contains(ps[0], "label=forge.app") {
		t.Errorf("ps = %v, want ps -a --filter label=forge.app", ps)
	}
	if df := docker.called("system"); len(df) != 1 || !slices.Equal(df[0][:3], []string{"system", "df", "-v"}) {
		t.Errorf("system df = %v", df)
	}
	if err := report.Validate(); err != nil {
		t.Errorf("the report is not a valid HostUsage: %v", err)
	}
}

func TestNothingRunningAsksForNoStats(t *testing.T) {
	docker := &fakeDocker{
		containers: []fakeContainer{{"forge-shop-staging-api-r1", "shop", "staging", "service", false}},
		volumes:    map[string]string{},
	}
	meter := &hostworker.Meter{Docker: docker, DataDir: t.TempDir(), Disk: fixedDisk(1e9, 2e9)}
	report, err := meter.Usage(context.Background())
	if err != nil {
		t.Fatalf("Usage = %v", err)
	}
	if len(report.Apps) != 1 || report.Apps[0].Containers != 1 || report.Apps[0].Running != 0 {
		t.Errorf("apps = %+v, want shop with one stopped container", report.Apps)
	}
	if n := len(docker.called("stats")); n != 0 {
		t.Errorf("%d stats calls with nothing running, want none", n)
	}
	if report.DiskFreeGB != 1 {
		t.Errorf("disk_free_gb = %v, want 1", report.DiskFreeGB)
	}
}

func TestNoContainersIsAnEmptyList(t *testing.T) {
	meter := &hostworker.Meter{Docker: &fakeDocker{}, DataDir: t.TempDir(), Disk: fixedDisk(0, 1)}
	report, err := meter.Usage(context.Background())
	if err != nil {
		t.Fatalf("Usage = %v", err)
	}
	out, _ := json.Marshal(report)
	if !strings.Contains(string(out), `"apps":[]`) {
		t.Errorf("report = %s, want apps []", out)
	}
}

func TestBrokenDockerLinesAreSkipped(t *testing.T) {
	docker := &brokenStats{fakeDocker{
		containers: []fakeContainer{{"forge-shop-staging-api-r1", "shop", "staging", "service", true}},
	}}
	meter := &hostworker.Meter{Docker: docker, DataDir: t.TempDir(), Disk: fixedDisk(1e9, 2e9)}
	report, err := meter.Usage(context.Background())
	if err != nil {
		t.Fatalf("Usage = %v", err)
	}
	if len(report.Apps) != 1 || report.Apps[0].CPUPercent != 0 || report.Apps[0].DiskMB != 0 {
		t.Errorf("apps = %+v, want shop with nothing measured", report.Apps)
	}
}

// brokenStats prints lines that are no JSON, rows of containers it was not asked about, and a df that is no
// list: metrics.py skips each of them.
type brokenStats struct{ fakeDocker }

func (d *brokenStats) Run(ctx context.Context, args ...string) (hostworker.DockerResult, error) {
	switch args[0] {
	case "stats":
		return hostworker.DockerResult{Out: "not json\n{\"Name\": \"stranger\", \"CPUPerc\": \"50%\"}"}, nil
	case "system":
		return hostworker.DockerResult{Out: "not json"}, nil
	}
	return d.fakeDocker.Run(ctx, args...)
}

func TestADockerThatFailsIsAnError(t *testing.T) {
	docker := &fakeDocker{fail: "ps"}
	meter := &hostworker.Meter{Docker: docker, DataDir: t.TempDir(), Disk: fixedDisk(1e9, 2e9)}
	if _, err := meter.Usage(context.Background()); err == nil {
		t.Errorf("Usage with a failing docker = nil, want an error (the loop logs it)")
	}
}
