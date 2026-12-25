package hostworker

import (
	"context"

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

// ensureFiles makes the app's volume once and hands it to the containers' user (a volume starts as
// root's); a volume that could not be set up is removed again.
func (r *HostRunner) ensureFiles(ctx context.Context, jobID string, plan *host.DeployPlan) error {
	if plan.StorageGB == 0 {
		return nil
	}
	name := filesVolume(plan.App, plan.Environment)
	found, err := r.docker(ctx, "volume", "inspect", name)
	if err != nil || found.Code == 0 {
		return err
	}
	made, err := r.docker(ctx, "volume", "create", "--label", "forge.app="+plan.App, name)
	if err != nil {
		return err
	}
	given, err := r.throwaway(ctx, jobID, dockerWait, "run", "--rm", "--runtime=runsc", "--cap-drop", "ALL", "--cap-add", "CHOWN",
		"--security-opt", "no-new-privileges", "--network", "none", "--user", "0:0",
		"-v", name+":/data", "--label", "forge.job="+jobID, plan.Services[0].Image, "chown", r.User, "/data")
	if err != nil {
		return err
	}
	if made.Code == 0 && given.Code == 0 {
		return nil
	}
	if _, err := r.docker(ctx, "volume", "rm", name); err != nil {
		return err
	}
	why := given
	if made.Code != 0 {
		why = made
	}
	return &HostError{Msg: "the app's files could not be set up: " + lastRunes(why.Tail(), 300),
		HintText: "see the Docker daemon's log"}
}
