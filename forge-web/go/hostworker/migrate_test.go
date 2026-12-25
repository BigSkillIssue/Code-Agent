package hostworker_test

// Migrations (migrate.py): the release is built once, its migrations run in the service's image against
// the app's database, with no secrets, and the release job after it uses that build.
//
// Ported from tests/test_hostworker.py:
//   - test_migrations_run_once_and_the_release_uses_their_build -> TestMigrationsRunOnceAndTheReleaseUsesTheirBuild
// The argv (migrate_args), the failure text and a plan without a database follow migrate.py.

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestMigrationsRunOnceAndTheReleaseUsesTheirBuild(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	source := tarball(t, filepath.Join(dir, "s.tgz"), nil)
	migrated := mustRun(t, r, shopJob(host.Migrate, 1, nil), source, map[string]string{"MAPS_KEY": "s3cr3t"})
	if !migrated.OK || migrated.LogTail != "--- api\nbuilt" {
		t.Fatalf("migrate = %+v", migrated)
	}
	migrations := withLabel(d.runs(), "forge.role=migrate")
	if len(migrations) != 1 {
		t.Fatalf("migration runs = %q, want 1", migrations)
	}
	m := migrations[0]
	if !slices.Equal(m[len(m)-3:], []string{"alembic", "upgrade", "head"}) || argAfter(m, "--network") != "forge-shop-staging" ||
		!slices.Contains(m, "--read-only") || !slices.ContainsFunc(m, func(a string) bool { return strings.HasSuffix(a, ":/app:ro") }) {
		t.Errorf("migration run %q", m)
	}
	d.mu.Lock()
	once := slices.Clone(d.onceEnvFiles)
	d.mu.Unlock()
	if len(once) != 1 {
		t.Fatalf("throwaway env files = %q, want the migration's only", once)
	}
	if !strings.Contains(once[0], "DATABASE_URL=postgresql://app:") || !strings.Contains(once[0], "@"+shopDBAddress+":5432") ||
		strings.Contains(once[0], "s3cr3t") {
		t.Errorf("the migration's env = %q (a database URL, no secrets)", once[0])
	}
	builds := len(withLabel(d.runs(), "forge.role=build"))
	if res := mustRun(t, r, deployJob(1, nil), source, map[string]string{"MAPS_KEY": "s3cr3t"}); !res.OK {
		t.Fatalf("release = %+v", res)
	}
	if n := len(withLabel(d.runs(), "forge.role=build")); n != builds {
		t.Errorf("the release built again: %d builds, want %d", n, builds)
	}
	if n := len(withLabel(d.runs(), "forge.role=migrate")); n != 1 {
		t.Errorf("migration runs = %d, want 1 (a release runs none)", n)
	}
	// Another source under the same number is built anew, while the release is not in use (M3).
	if res := mustRun(t, r, shopJob(host.Migrate, 2, nil), source, nil); !res.OK {
		t.Fatalf("migrate 2 = %+v", res)
	}
	builds = len(withLabel(d.runs(), "forge.role=build"))
	other := tarball(t, filepath.Join(dir, "o.tgz"), map[string]string{"server/app/extra.py": "x = 1\n"})
	if res := mustRun(t, r, deployJob(2, nil), other, nil); !res.OK {
		t.Fatalf("release of another source = %+v", res)
	}
	if n := len(withLabel(d.runs(), "forge.role=build")); n <= builds {
		t.Errorf("another source was not built anew")
	}
}

// TestTheMigrateArgvAndEnvAreMigrateArgs: Python's migrate_args with forge.job and, not in Python, the mount of
// resolv.conf.
func TestTheMigrateArgvAndEnvAreMigrateArgs(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	mustRun(t, runnerFor(dir, d), shopJob(host.Migrate, 1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	migrations := withLabel(d.runs(), "forge.role=migrate")
	if len(migrations) != 1 {
		t.Fatalf("migration runs = %q", migrations)
	}
	got, path := envFileOut(t, migrations[0])
	want := cat([]string{"run", "--rm"}, hardenedAs("1500:1500"), []string{
		"--read-only", "--tmpfs", "/tmp:rw,size=256m", "--network", "forge-shop-staging"}, resolvMount(filepath.Join(dir, "host")), []string{
		"--memory", "512m", "--cpus", "1.0", "--pids-limit", "256", "--env-file", "<env-file>",
		"-v", filepath.Join(releaseDir(dir, "1"), "server") + ":/app:ro", "-w", "/app",
		"--label", "forge.app=shop", "--label", "forge.role=migrate", "--label", "forge.job=" + jobA,
		"runtime/python:3.12", "alembic", "upgrade", "head"})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("migration run =\n%q\nwant\n%q", got, want)
	}
	if filepath.Dir(path) != filepath.Join(dir, "host", "tmp") || !hex16Env(filepath.Base(path)) {
		t.Errorf("the migration's env file is %s", path)
	}
	if _, err := os.Stat(path); err == nil {
		t.Errorf("the migration's env file %s is left", path)
	}
	d.mu.Lock()
	var env []string
	if len(d.onceEnvFiles) > 0 {
		env = lineSet(d.onceEnvFiles[0])
	}
	d.mu.Unlock()
	if len(env) != 4 || !strings.HasPrefix(env[0], "DATABASE_URL=postgresql://app:") ||
		!slices.Equal(env[1:], []string{"HOME=/tmp", "LOG_LEVEL=info", pathEnv}) {
		t.Errorf("the migration's env = %q, want DATABASE_URL, HOME, LOG_LEVEL and PATH (no PORT, no secrets)", env)
	}
}

func TestFailedMigrationsSayWhoseAndShowTheirLog(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.failing["upgrade"] = true
	result := mustRun(t, runnerFor(dir, d), shopJob(host.Migrate, 1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	if result.OK || result.Error != "the migrations of api failed" ||
		result.LogTail != "--- api\nFAILED tests/test_auth.py::test_sign_in - 1 failed" {
		t.Errorf("result = %+v", result)
	}
}

func TestWithoutADatabaseNoMigrationRuns(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	result := mustRun(t, runnerFor(dir, d), shopJob(host.Migrate, 1, func(p *host.DeployPlan) { p.Database = false }),
		tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	if !result.OK || result.LogTail != "" {
		t.Errorf("result = %+v", result)
	}
	if len(withLabel(d.runs(), "forge.role=migrate")) != 0 || len(withLabel(d.runs(), "forge.role=database")) != 0 {
		t.Errorf("runs = %q", d.runs())
	}
	if !d.hasNetwork("forge-shop-staging") {
		t.Errorf("migrate makes the app's network (ensure_network) even without a database")
	}
}
