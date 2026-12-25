package hostworker_test

// Switching, rollback and rotation of releases (runner.py switch, rollback, drop_release).
//
// Ported from tests/test_hostworker.py:
//   - test_a_new_release_stops_the_one_before_and_a_rollback_brings_it_back -> TestANewReleaseStopsTheOneBeforeAndARollbackBringsItBack
//   - test_older_releases_are_dropped -> TestOlderReleasesAreDropped
// The rest follows runner.py: no previous release, an unhealthy rollback, and the state and plans a Python
// worker left on the host (the Go worker takes over the same folders).

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestANewReleaseStopsTheOneBeforeAndARollbackBringsItBack(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	for _, n := range []int{1, 2} {
		if res := mustRun(t, r, deployJob(n, nil), tarball(t, filepath.Join(dir, itoa(n)+".tgz"), nil), nil); !res.OK {
			t.Fatalf("release %d = %+v", n, res)
		}
	}
	if c, ok := d.container("forge-shop-staging-api-r1"); !ok || c.running {
		t.Errorf("release 1 is not kept stopped: %+v %v", c, ok)
	}
	if !d.running("forge-shop-staging-api-r2") {
		t.Errorf("release 2 does not run")
	}
	result := mustRun(t, r, shopJob(host.Rollback, 0, nil), "", nil)
	if !result.OK || !result.RolledBack || result.Release != 1 {
		t.Errorf("rollback = %+v", result)
	}
	want := []host.ServiceState{
		{Name: "api", Container: "forge-shop-staging-api-r1", Healthy: true},
		{Name: "web", Container: "forge-shop-staging-web-r1", Healthy: true},
	}
	if !reflect.DeepEqual(result.Services, want) {
		t.Errorf("services = %+v", result.Services)
	}
	if !d.called("start", "forge-shop-staging-api-r1") || !d.called("start", "forge-shop-staging-web-r1") {
		t.Errorf("the previous release was not started one by one: %q", d.callsOf("start"))
	}
	if !d.running("forge-shop-staging-api-r1") || d.running("forge-shop-staging-api-r2") {
		t.Errorf("after the rollback release 1 should run and release 2 not")
	}
	if s := mustState(t, r, host.Staging); !intIs(s.Live, 1) || !intIs(s.Previous, 2) {
		t.Errorf("state = %+v, want live 1, previous 2", s)
	}
}

func TestOlderReleasesAreDropped(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	for _, n := range []int{1, 2, 3} {
		if res := mustRun(t, r, deployJob(n, nil), tarball(t, filepath.Join(dir, itoa(n)+".tgz"), nil), nil); !res.OK {
			t.Fatalf("release %d = %+v", n, res)
		}
	}
	if _, ok := d.container("forge-shop-staging-api-r1"); ok {
		t.Errorf("release 1's container is still there")
	}
	if !d.called("rm", "-f", "forge-shop-staging-api-r1", "forge-shop-staging-web-r1") {
		t.Errorf("rm of release 1: %q", d.callsOf("rm"))
	}
	app := filepath.Join(dir, "host", "apps", "shop-staging")
	entries, _ := os.ReadDir(filepath.Join(app, "releases"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"2", "3"}) {
		t.Errorf("releases = %v, want [2 3]", names)
	}
	for _, gone := range []string{"1.json", "1.built"} {
		if _, err := os.Stat(filepath.Join(app, "plans", gone)); err == nil {
			t.Errorf("plans/%s is still there", gone)
		}
	}
	for _, kept := range []string{"2.json", "2.built", "3.json", "3.built"} {
		if _, err := os.Stat(filepath.Join(app, "plans", kept)); err != nil {
			t.Errorf("plans/%s: %v", kept, err)
		}
	}
	if s := mustState(t, r, host.Staging); !intIs(s.Live, 3) || !intIs(s.Previous, 2) {
		t.Errorf("state = %+v", s)
	}
}

func TestTheSameReleaseAgainKeepsItsPrevious(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	for _, n := range []int{1, 2, 2} {
		if res := mustRun(t, r, deployJob(n, nil), tarball(t, filepath.Join(dir, itoa(n)+".tgz"), nil), nil); !res.OK {
			t.Fatalf("release %d = %+v", n, res)
		}
	}
	if s := mustState(t, r, host.Staging); !intIs(s.Live, 2) || !intIs(s.Previous, 1) {
		t.Errorf("state = %+v, want live 2, previous 1 (a release is not its own previous)", s)
	}
}

func TestARollbackNeedsAPreviousRelease(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	none := mustRun(t, r, shopJob(host.Rollback, 0, nil), "", nil)
	if none.OK || none.Error != "there is no previous release" || none.Release != 0 {
		t.Errorf("rollback of nothing = %+v", none)
	}
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "1.tgz"), nil), nil)
	only := mustRun(t, r, shopJob(host.Rollback, 0, nil), "", nil)
	if only.OK || only.Error != "there is no previous release" || only.Release != 1 {
		t.Errorf("rollback with one release = %+v", only)
	}
	if len(d.callsOf("start")) != 0 {
		t.Errorf("a rollback without a previous release started %q", d.callsOf("start"))
	}
}

func TestAnUnhealthyRollbackKeepsTheLiveRelease(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	for _, n := range []int{1, 2} {
		mustRun(t, r, deployJob(n, nil), tarball(t, filepath.Join(dir, itoa(n)+".tgz"), nil), nil)
	}
	sick := runnerFor(dir, d, ":8080")
	result := mustRun(t, sick, shopJob(host.Rollback, 0, nil), "", nil)
	if result.OK || result.RolledBack || result.Release != 2 ||
		result.Error != "the previous release did not get healthy; the live one stays" {
		t.Errorf("result = %+v", result)
	}
	if len(result.Services) != 2 || !result.Services[0].Healthy || result.Services[1].Healthy {
		t.Errorf("services = %+v, want api healthy, web not", result.Services)
	}
	if d.running("forge-shop-staging-api-r1") || !d.running("forge-shop-staging-api-r2") {
		t.Errorf("release 1 must be stopped again and release 2 keep running")
	}
	if s := mustState(t, r, host.Staging); !intIs(s.Live, 2) || !intIs(s.Previous, 1) {
		t.Errorf("state = %+v", s)
	}
}

// pythonPlan is runner.keep_plan's file as the Python worker wrote it (pydantic's model_dump_json).
const pythonPlan = `{"app":"shop","environment":"staging","release":1,"services":[{"name":"api","runtime":"python3.12",` +
	`"image":"runtime/python:3.12","root":"server","build":["uv","sync","--locked","--no-dev"],` +
	`"command":["uvicorn","app.main:create_app","--factory"],"output":"dist","port":8000,"health":"/healthz",` +
	`"route":"/api","env":{"LOG_LEVEL":"info"},"secrets":["MAPS_KEY"],"check_build":null,"test":[],"migrate":[]}],` +
	`"database":true,"storage_gb":0,"limits":{"cpus":1.0,"memory_mb":512,"pids":256},"build_image_network":"forge-build"}`

func TestTheStateAndPlansOfThePythonWorkerAreRead(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	app := filepath.Join(dir, "host", "apps", "shop-staging")
	if err := os.MkdirAll(filepath.Join(app, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "state.json"), []byte(`{"live":2,"previous":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "plans", "1.json"), []byte(pythonPlan), 0o644); err != nil {
		t.Fatal(err)
	}
	d.addNetwork("forge-shop-staging", map[string]string{"forge.app": "shop"}, "172.18.0.0/16")
	d.containers["forge-shop-staging-api-r1"] = &standInContainer{network: "forge-shop-staging", labels: map[string]string{
		"forge.app": "shop", "forge.env": "staging", "forge.release": "1"}}
	d.containers["forge-shop-staging-api-r2"] = &standInContainer{running: true, network: "forge-shop-staging", labels: map[string]string{
		"forge.app": "shop", "forge.env": "staging", "forge.release": "2"}}
	d.order = []string{"forge-shop-staging-api-r1", "forge-shop-staging-api-r2"}
	if s := mustState(t, r, host.Staging); !intIs(s.Live, 2) || !intIs(s.Previous, 1) {
		t.Fatalf("state = %+v", s)
	}
	result := mustRun(t, r, shopJob(host.Rollback, 0, nil), "", nil)
	if !result.OK || result.Release != 1 || !d.running("forge-shop-staging-api-r1") || d.running("forge-shop-staging-api-r2") {
		t.Errorf("rollback on the Python worker's files = %+v", result)
	}
	empty, err := r.State("blog", host.Production)
	if err != nil || empty.Live != nil || empty.Previous != nil {
		t.Errorf("the state of an app without a folder = %+v, %v; want empty", empty, err)
	}
}
