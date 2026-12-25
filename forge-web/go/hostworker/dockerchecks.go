package hostworker

import (
	"context"
	"errors"
	"strings"
	"time"
)

// TestImage is the image of doctor's test container.
const TestImage = "mirror.gcr.io/library/busybox:1.37"

// setupGuide is where the manual says how to set up a host.
const setupGuide = "docs/EINRICHTUNG.md §11"

// sandboxWait is how long the test container may take; the first time its image is fetched.
const sandboxWait = 300 * time.Second

// DockerChecks are doctor's checks of Docker: "gVisor" (when it fails, the only one, since nothing else can be
// told), "user namespaces", "worker user", "sandbox" and "build network", in this order. root says whether the
// worker runs as root. A docker that cannot be asked is a failed check, never an error.
func DockerChecks(ctx context.Context, d Docker, image string, root bool) []Check {
	if err := RequireRunsc(ctx, d); err != nil {
		var known *HostError
		if errors.As(err, &known) {
			return []Check{{Name: "gVisor", Detail: known.Msg, Fix: known.HintText}}
		}
		return []Check{{Name: "gVisor", Detail: "Docker does not answer: " + err.Error(), Fix: startDocker}}
	}
	userns, err := UsesUserns(ctx, d)
	userns = userns && err == nil
	remap := Check{Name: "user namespaces", OK: userns, Detail: "containers run in their own user namespace"}
	if !userns {
		remap.Detail = "Docker runs without userns-remap"
		remap.Fix = `set "userns-remap": "default" in daemon.json (` + setupGuide + ")"
	}
	return []Check{
		{Name: "gVisor", OK: true, Detail: "Docker has the runsc runtime"},
		remap, workerCheck(userns, root), sandboxCheck(ctx, d, image), networkCheck(ctx, d),
	}
}

// workerCheck: under userns-remap only root can hand the release folders to the containers' user.
func workerCheck(userns, root bool) Check {
	if userns && !root {
		return Check{Name: "worker user", Detail: "Docker remaps users, but the worker does not run as root",
			Fix: "run the worker as root (deploy/host/forge-host-worker.service)"}
	}
	return Check{Name: "worker user", OK: true, Detail: "the worker can hand release folders to the containers' user"}
}

// sandboxCheck starts one container with every flag an app gets: it proves that gVisor works with the rest.
func sandboxCheck(ctx context.Context, d Docker, image string) Check {
	args := append([]string{"run", "--rm"}, hardened("1000:1000")...)
	args = append(args, "--read-only", "--network", "none", "--pids-limit", "64", "--memory", "64m", image, "true")
	started, err := dockerFor(ctx, d, sandboxWait, args...)
	if err == nil && started.Code == 0 {
		return Check{Name: "sandbox", OK: true, Detail: "a hardened gVisor container starts"}
	}
	why := started.Tail()
	if err != nil {
		why = err.Error()
	}
	return Check{Name: "sandbox", Detail: "a hardened gVisor container does not start: " + lastRunes(why, 300),
		Fix: "see Docker's log (journalctl -u docker) and " + setupGuide}
}

// networkCheck: the firewall's rules are for the build network's subnet, so another one would leave builds
// without them.
func networkCheck(ctx context.Context, d Docker) Check {
	subnet, err := dockerFor(ctx, d, dockerWait, "network", "inspect", buildNetwork, "-f", "{{(index .IPAM.Config 0).Subnet}}")
	if err == nil && subnet.Code == 0 && strings.TrimSpace(subnet.Out) == buildSubnet {
		return Check{Name: "build network", OK: true, Detail: buildNetwork + " is " + buildSubnet}
	}
	return Check{Name: "build network", Detail: "the network " + buildNetwork + " is missing or has another subnet",
		Fix: "docker network create --subnet " + buildSubnet + " " + buildNetwork}
}
