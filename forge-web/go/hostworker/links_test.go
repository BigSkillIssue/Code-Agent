package hostworker_test

// A link a build put where another container's folder will be mounted (review of UW06a, N5): Docker resolves a
// bind mount's source on the host, so a link to / would mount the host. One test per role, each with a link
// at the folder itself and at a folder on the way to it. No Python test: Python mounts whatever is there.

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// linkCase is one place for the link (below the release's folder), and the plan and refusal that go with it.
type linkCase struct {
	link   string
	change func(*host.DeployPlan)
	want   string
}

// deeper moves both services one folder down, so there is a folder on the way.
func deeper(p *host.DeployPlan) {
	p.Services[0].Root, p.Services[1].Root = "apps/server", "sites/web"
}

// runWithLink runs the job; the build in image plants the link when it runs.
func runWithLink(t *testing.T, kind host.JobKind, image string, tc linkCase) (*dockerStandIn, host.JobResult) {
	t.Helper()
	dir := t.TempDir()
	d := newDockerStandIn()
	source := tarball(t, filepath.Join(dir, "s.tgz"), map[string]string{"apps/server/x.py": "x", "sites/web/dist/app/index.html": "x"})
	planted := false
	d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if isRun(args, "forge.role=build") && slices.Contains(args, image) {
			plantLink(t, filepath.Join(releaseDir(dir, "1"), filepath.FromSlash(tc.link)))
			planted = true
		}
		return pass()
	})
	result := mustRun(t, runnerFor(dir, d), shopJob(kind, 1, tc.change), source, nil)
	if !planted {
		t.Fatalf("no build in %s ran: %+v", image, result)
	}
	if result.OK || result.Error != tc.want {
		t.Errorf("a link at %s: result = %+v, want %q", tc.link, result, tc.want)
	}
	return d, result
}

func TestABuildBehindALinkIsRefused(t *testing.T) {
	for _, tc := range []linkCase{{"web", nil, noMountWeb}, {"sites", deeper, noMountWeb}, {"sites/web", deeper, noMountWeb}} {
		d, _ := runWithLink(t, host.Release, "runtime/python:3.12", tc)
		if builds := withLabel(d.runs(), "forge.role=build"); len(builds) != 1 {
			t.Errorf("a link at %s: builds = %q, want only the api's", tc.link, builds)
		}
	}
}

func TestAMigrationBehindALinkIsRefused(t *testing.T) {
	for _, tc := range []linkCase{{"server", nil, noMountAPI}, {"apps", deeper, noMountAPI}, {"apps/server", deeper, noMountAPI}} {
		d, _ := runWithLink(t, host.Migrate, "runtime/static:1", tc)
		if ran := withLabel(d.runs(), "forge.role=migrate"); len(ran) != 0 {
			t.Errorf("a link at %s: migrations ran: %q", tc.link, ran)
		}
	}
}

func TestAServiceBehindALinkIsRefused(t *testing.T) {
	nested := func(p *host.DeployPlan) { deeper(p); p.Services[1].Output = "dist/app" }
	for _, tc := range []linkCase{
		{"server", nil, noMountAPI}, {"apps", deeper, noMountAPI},
		{"web/dist", nil, noMountWeb}, {"web", nil, noMountWeb},
		{"sites/web/dist", nested, noMountWeb}, {"sites/web/dist/app", nested, noMountWeb}, {"sites", nested, noMountWeb},
	} {
		d, _ := runWithLink(t, host.Release, "runtime/static:1", tc)
		if ran := withLabel(d.runs(), "forge.release=1"); len(ran) != 0 {
			t.Errorf("a link at %s: services ran: %q", tc.link, ran)
		}
	}
}
