package hostworker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The host's own checks of a release: results from the sandbox are not trusted, so before anyone is asked to
// approve, the host builds the commit itself (with its dev dependencies, on the build network) and runs every
// service's migrations and tests against a throwaway PostgreSQL, on a throwaway network that reaches nothing
// else. Nothing of it stays.

// checkPath is the PATH of a check's steps: the service's own programs first, also what npm installed.
const checkPath = "/app/.venv/bin:/app/node_modules/.bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// checkRole is the label value of a check's steps, which tells them from the check's database.
const checkRole = "forge.role=check"

const (
	stepWait    = 1800 * time.Second // one migration or test run
	detailChars = 1500               // characters of a step's output shown beside its check
)

// checkRun is one check at work: its folder, its network and its database's URL ("" without one).
type checkRun struct {
	jobID, folder, network, url string
	plan                        *host.DeployPlan
}

// randomHex are n random bytes as lower-case hex (Python's secrets.token_hex).
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// withDevBuilds is the plan with each service's check build (with dev dependencies) as its build. The job's
// own plan stays as it is.
func withDevBuilds(plan *host.DeployPlan) *host.DeployPlan {
	dev := *plan
	dev.Services = make([]host.ServicePlan, len(plan.Services))
	for i, service := range plan.Services {
		if service.CheckBuild != nil { // an empty check build builds nothing
			service.Build = *service.CheckBuild
		}
		dev.Services[i] = service
	}
	return &dev
}

// check builds the release in a folder of its own, then runs the migrations and tests of every service.
func (r *HostRunner) check(ctx context.Context, jobID string, plan *host.DeployPlan, source string) (host.JobResult, error) {
	token, err := randomHex(6)
	if err != nil {
		return host.JobResult{}, err
	}
	c := checkRun{jobID: jobID, folder: filepath.Join(r.Data, "checks", token), network: "forge-check-" + token, plan: plan}
	if err := r.ensureBuildNetwork(ctx); err != nil {
		return host.JobResult{}, err
	}
	defer r.cleanUpAfter(ctx, jobID, c.folder, c.network)
	if err := r.unpackWork(ctx, source, c.folder); err != nil {
		return host.JobResult{}, err
	}
	failed, output, err := r.buildRelease(ctx, jobID, withDevBuilds(plan), c.folder)
	if err != nil {
		return host.JobResult{}, err
	}
	if failed != nil {
		tail := output.Tail()
		state := host.CheckState{Name: failed.Name + ": build", OK: false, Detail: lastRunes(tail, detailChars)}
		return host.JobResult{OK: false, Checks: []host.CheckState{state}, LogTail: tail,
			Error: "the build of " + failed.Name + " failed"}, nil
	}
	if err := r.internalNetwork(ctx, jobID, plan.App, c.network); err != nil {
		return host.JobResult{}, err
	}
	if plan.Database {
		if c.url, err = r.throwawayDatabase(ctx, jobID, c.network+"-db", c.network, plan.App, nil); err != nil {
			return host.JobResult{}, err
		}
	}
	return r.checkSteps(ctx, c)
}

// checkSteps runs every service's migrations (only with a database) and tests. A failed step does not stop
// the next one: people see everything that is wrong at once.
func (r *HostRunner) checkSteps(ctx context.Context, c checkRun) (host.JobResult, error) {
	var states []host.CheckState
	var logs, failing []string
	for _, service := range c.plan.Services {
		for _, step := range []struct {
			label   string
			command []string
		}{{"migrations", service.Migrate}, {"tests", service.Test}} {
			if len(step.command) == 0 || (step.label == "migrations" && c.url == "") {
				continue
			}
			done, err := r.checkStep(ctx, c, service, step.command)
			if err != nil {
				return host.JobResult{}, err
			}
			name, tail := service.Name+": "+step.label, done.Tail()
			states = append(states, host.CheckState{Name: name, OK: done.Code == 0, Detail: lastRunes(tail, detailChars)})
			logs = append(logs, "--- "+name+"\n"+lastRunes(tail, 6000))
			if done.Code != 0 {
				failing = append(failing, name)
			}
		}
	}
	result := host.JobResult{OK: len(failing) == 0, Checks: states, LogTail: lastRunes(strings.Join(logs, "\n"), logChars)}
	if len(failing) > 0 {
		result.Error = "failed: " + strings.Join(failing, ", ")
	}
	return result, nil
}

// checkStep runs one migration or test run in a throwaway container. The folder is looked at before every
// step, not once: the code of a service whose root is "." may have put a link where the next one is mounted.
func (r *HostRunner) checkStep(ctx context.Context, c checkRun, service host.ServicePlan, command []string) (DockerResult, error) {
	if !plainFolder(c.folder, service.Root) {
		return DockerResult{}, unmountable(service.Name)
	}
	done, err := dockerFor(ctx, r.Docker, stepWait, stepArgs(c, service, r.User, command)...)
	if err != nil || done.Code != 0 {
		// Only the steps' containers: the next step still needs the check's database.
		r.removeThrowaways(ctx, c.jobID, checkRole)
	}
	return done, err
}

// stepArgs is `docker run` for one migration or test run of a check. Its settings go in as arguments, as in
// Python: none is a secret, and the database they name lives as long as the check.
func stepArgs(c checkRun, service host.ServicePlan, user string, command []string) []string {
	env := map[string]string{}
	for key, value := range service.Env {
		env[key] = value
	}
	env["PORT"], env["PATH"], env["HOME"] = strconv.Itoa(service.Port), checkPath, "/tmp"
	if c.url != "" {
		env["DATABASE_URL"], env["TEST_DATABASE_URL"] = c.url, c.url // as `forge app check` sets them
	}
	args := []string{"run", "--rm"}
	args = append(args, hardened(user)...)
	args = append(args, "--read-only", "--tmpfs", "/tmp:rw,exec,size=1024m", "--tmpfs", "/data:rw,size=256m",
		"--network", c.network, "--memory", "2048m", "--cpus", "2", "--pids-limit", "1024",
		"-v", filepath.Join(c.folder, service.Root)+":/app", "-w", "/app")
	for _, key := range sortedKeys(env) {
		args = append(args, "-e", key+"="+env[key])
	}
	args = append(args, "--label", "forge.app="+c.plan.App, "--label", checkRole, "--label", "forge.job="+c.jobID, service.Image)
	return append(args, command...)
}
