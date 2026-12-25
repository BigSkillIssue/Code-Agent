package hostworker

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// servicePath is the PATH of every service and migration: the release's own virtualenv first.
const servicePath = "/app/.venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// serviceContainer is a service container's name.
func serviceContainer(app string, env host.Environment, service string, release int) string {
	return fmt.Sprintf("forge-%s-%s-%s-r%d", app, env, service, release)
}

// serviceEnv is a service's environment: its settings, PORT, PATH and HOME, the database's URL and the
// secrets it names (one it names that was not sent is left out).
func serviceEnv(service host.ServicePlan, url string, values map[string]string) map[string]string {
	env := map[string]string{}
	for key, value := range service.Env {
		env[key] = value
	}
	env["PORT"], env["PATH"], env["HOME"] = strconv.Itoa(service.Port), servicePath, "/tmp"
	if url != "" {
		env["DATABASE_URL"] = url
	}
	for _, name := range service.Secrets {
		if value, ok := values[name]; ok {
			env[name] = value
		}
	}
	return env
}

// mountedFolder is the part of the release a service's container mounts: its root, or a static service's
// build output.
func mountedFolder(service host.ServicePlan) []string {
	if service.Runtime == host.Static {
		return []string{service.Root, service.Output}
	}
	return []string{service.Root}
}

// runArgs is `docker run` for one service: gVisor, read-only, no capabilities, the app's limits and
// network, its environment from envFile, and the labels the edge and the runner find it by. data is the data folder, for its resolv.conf.
func runArgs(plan *host.DeployPlan, service host.ServicePlan, releaseDir, name, envFile, user, data string) []string {
	folder := filepath.Join(append([]string{releaseDir}, mountedFolder(service)...)...)
	mount := []string{"-v", folder + ":/app:ro", "-w", "/app"}
	if service.Runtime == host.Static { // the runtime image serves /srv; the build's output is it
		mount = []string{"-v", folder + ":/srv:ro"}
	}
	route := ""
	if service.Route != nil {
		route = *service.Route
	}
	args := []string{"run", "-d", "--name", name}
	args = append(args, hardened(user)...)
	args = append(args, "--read-only", "--tmpfs", "/tmp:rw,size=256m", "--restart", "unless-stopped",
		"--network", appNetwork(plan.App, plan.Environment))
	args = append(args, resolvMount(data)...)
	args = append(args, limitArgs(plan.Limits)...)
	args = append(args, "--env-file", envFile)
	args = append(args, mount...)
	args = append(args, filesMount(plan, service.Runtime)...)
	args = append(args, "--label", "forge.app="+plan.App, "--label", "forge.env="+string(plan.Environment),
		"--label", "forge.release="+strconv.Itoa(plan.Release), "--label", "forge.service="+service.Name,
		"--label", "forge.port="+strconv.Itoa(service.Port), "--label", "forge.route="+route, service.Image)
	return append(args, service.Command...)
}

// limitArgs are an app's limits as docker run flags.
func limitArgs(limits host.Limits) []string {
	return []string{"--memory", strconv.Itoa(limits.MemoryMB) + "m", "--cpus", pyFloat(limits.CPUs),
		"--pids-limit", strconv.Itoa(limits.PIDs)}
}

// pyFloat is Python's str(float) for the numbers a plan holds: "1.0", "0.25", "2.0".
func pyFloat(f float64) string {
	text := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsAny(text, ".eEnN") {
		text += ".0"
	}
	return text
}
