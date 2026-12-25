package hostworker

import (
	"context"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// filesVolume is the volume of an app's own files ([storage] in its manifest).
func filesVolume(app string, env host.Environment) string {
	return "forge-" + app + "-" + string(env) + "-files"
}

// filesMount are the docker run arguments that mount the app's files at /data: none without storage, and
// none for a static service, which only serves its build.
func filesMount(plan *host.DeployPlan, runtime host.Runtime) []string {
	if plan.StorageGB == 0 || runtime == host.Static {
		return nil
	}
	return []string{"-v", filesVolume(plan.App, plan.Environment) + ":/data"}
}

// filesNotSetUp is the failure of the app's volume, with docker's own reason.
func filesNotSetUp(answer DockerResult) error {
	return &HostError{Msg: "the app's files could not be set up: " + lastRunes(answer.Tail(), 300),
		HintText: "see the Docker daemon's log"}
}

// ensureFiles makes the app's volume once and hands it to the containers' user (a volume starts as root's). One
// that was there is never touched: `volume create` succeeds on it too, so it must not follow an inspect that failed
// for another reason than "no such volume", or a failure afterwards would remove the app's files.
func (r *HostRunner) ensureFiles(ctx context.Context, jobID string, plan *host.DeployPlan) error {
	if plan.StorageGB == 0 {
		return nil
	}
	name := filesVolume(plan.App, plan.Environment)
	found, err := r.docker(ctx, "volume", "inspect", name)
	if err != nil || found.Code == 0 {
		return err
	}
	if !strings.Contains(strings.ToLower(found.Tail()), "no such volume") {
		return filesNotSetUp(found)
	}
	if err := r.makeFiles(ctx, jobID, plan, name); err != nil {
		// Half made it would be taken for the app's at the next release. Its containers are gone (throwaway).
		fresh, cancel := afterJob(ctx, cleanUpWait)
		defer cancel()
		_, _ = r.docker(fresh, "volume", "rm", name)
		return err
	}
	return nil
}

// makeFiles makes the volume called name and hands it over.
func (r *HostRunner) makeFiles(ctx context.Context, jobID string, plan *host.DeployPlan, name string) error {
	made, err := r.docker(ctx, "volume", "create", "--label", "forge.app="+plan.App, name)
	if err != nil {
		return err
	}
	if made.Code != 0 {
		return filesNotSetUp(made)
	}
	given, err := r.throwaway(ctx, jobID, dockerWait, "run", "--rm", "--runtime=runsc", "--cap-drop", "ALL", "--cap-add", "CHOWN",
		"--security-opt", "no-new-privileges", "--network", "none", "--user", "0:0",
		"-v", name+":/data", "--label", "forge.job="+jobID, plan.Services[0].Image, "chown", r.User, "/data")
	if err == nil && given.Code != 0 {
		return filesNotSetUp(given)
	}
	return err
}
