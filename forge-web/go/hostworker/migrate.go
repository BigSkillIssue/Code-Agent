package hostworker

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// migrateWait is how long one service's migrations may take (Python's MIGRATE_TIMEOUT_S).
const migrateWait = 1800 * time.Second

// migrateArgs is `docker run` for one service's migrations: like the service, but once and then gone, and
// with the job's label so a cut-off job can remove it.
func migrateArgs(plan *host.DeployPlan, service host.ServicePlan, releaseDir, network, envFile, user, jobID string) []string {
	args := []string{"run", "--rm"}
	args = append(args, hardened(user)...)
	args = append(args, "--read-only", "--tmpfs", "/tmp:rw,size=256m", "--network", network)
	args = append(args, limitArgs(plan.Limits)...)
	args = append(args, "--env-file", envFile, "-v", filepath.Join(releaseDir, service.Root)+":/app:ro", "-w", "/app",
		"--label", "forge.app="+plan.App, "--label", "forge.role=migrate", "--label", "forge.job="+jobID, service.Image)
	return append(args, service.Migrate...)
}

// migrate builds the release (the release job after it uses that build), then runs each service's
// migrations against the app's database while the release before keeps running.
func (r *HostRunner) migrate(ctx context.Context, jobID string, plan *host.DeployPlan, source string) (host.JobResult, error) {
	releaseDir, failed, err := r.prepare(ctx, jobID, plan, source)
	if err != nil || failed != nil {
		return orFailed(failed), err
	}
	network, err := r.ensureNetwork(ctx, plan)
	if err != nil {
		return host.JobResult{}, err
	}
	url, err := r.databaseURL(ctx, plan)
	if err != nil {
		return host.JobResult{}, err
	}
	var logs []string
	for _, service := range plan.Services {
		if len(service.Migrate) == 0 || url == "" {
			continue
		}
		done, err := r.runMigrations(ctx, jobID, plan, service, releaseDir, network, url)
		if err != nil {
			return host.JobResult{}, err
		}
		logs = append(logs, "--- "+service.Name+"\n"+lastRunes(done.Tail(), 8000))
		if done.Code != 0 {
			return host.JobResult{OK: false, LogTail: lastRunes(strings.Join(logs, "\n"), 20_000),
				Error: "the migrations of " + service.Name + " failed"}, nil
		}
	}
	return host.JobResult{OK: true, LogTail: lastRunes(strings.Join(logs, "\n"), 20_000)}, nil
}

// runMigrations runs one service's migrations in a throwaway container; the database's URL goes in through
// an env file, the service's secrets not at all.
func (r *HostRunner) runMigrations(ctx context.Context, jobID string, plan *host.DeployPlan, service host.ServicePlan, releaseDir, network, url string) (DockerResult, error) {
	if !plainFolder(releaseDir, service.Root) {
		return DockerResult{}, unmountable(service.Name)
	}
	env := map[string]string{"DATABASE_URL": url, "PATH": servicePath, "HOME": "/tmp"}
	for key, value := range service.Env {
		if _, fixed := env[key]; !fixed {
			env[key] = value
		}
	}
	var done DockerResult
	err := withEnvFile(r.Data, env, func(envFile string) error {
		var err error
		done, err = r.throwaway(ctx, jobID, migrateWait, migrateArgs(plan, service, releaseDir, network, envFile, r.User, jobID)...)
		return err
	})
	return done, err
}
