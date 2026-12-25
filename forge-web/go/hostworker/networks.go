package hostworker

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// Names of the host-wide locks around the networks. App locks are <app>-<env>, which never start with a NUL.
const (
	buildNetworkGate = "\x00build-network"
	appNetworksGate  = "\x00app-networks"
)

// databaseLabel is the label of an app's network that holds its database's address.
const databaseLabel = "forge.database"

// subnetTries is how many subnets are tried when Docker says that one overlaps with what the worker cannot see.
const subnetTries = 5

// appNetwork is the app's own network: its services and its database, nothing else.
func appNetwork(app string, env host.Environment) string {
	return "forge-" + app + "-" + string(env)
}

// networkNotMade is the failure of an app's network, with docker's own reason.
func networkNotMade(answer DockerResult) error {
	return &HostError{Msg: "the app's network could not be made: " + lastRunes(answer.Tail(), 300),
		HintText: "see the Docker daemon's log"}
}

// ensureNetwork makes the app's network once; its name. One that is there stays as it is, also the Python
// worker's, which has no databaseLabel.
func (r *HostRunner) ensureNetwork(ctx context.Context, plan *host.DeployPlan) (string, error) {
	name := appNetwork(plan.App, plan.Environment)
	found, err := r.docker(ctx, "network", "inspect", name)
	if err != nil || found.Code == 0 {
		return name, err
	}
	return name, r.makeAppNetwork(ctx, plan.App, name)
}

// makeAppNetwork makes an app's network in the first free /24 of appPool. Containers get addresses from its upper
// half, so the database's in the lower one is never another container's, also after Docker's restart. One job at
// a time looks and makes, or two apps would choose the same subnet.
func (r *HostRunner) makeAppNetwork(ctx context.Context, app, name string) error {
	unlock, err := acquire(ctx, r.gate(appNetworksGate))
	if err != nil {
		return err
	}
	defer unlock()
	taken, err := r.takenSubnets(ctx)
	if err != nil {
		return err
	}
	free := freeSubnets(taken)
	if len(free) == 0 {
		return &HostError{Msg: "the app's network could not be made: no /24 of " + appPool + " is free",
			HintText: "remove networks nobody needs: `docker network ls`, `docker network rm`"}
	}
	var made DockerResult
	for _, subnet := range free[:min(len(free), subnetTries)] {
		made, err = r.docker(ctx, appNetworkArgs(subnet, app, name)...)
		if err != nil || made.Code == 0 {
			return err
		}
		if !strings.Contains(strings.ToLower(made.Tail()), "overlap") {
			break
		}
	}
	return networkNotMade(made)
}

// appNetworkArgs is `docker network create` for an app's network in this /24.
func appNetworkArgs(subnet netip.Prefix, app, name string) []string {
	bytes := subnet.Addr().As4()
	at := func(last byte) netip.Addr { return netip.AddrFrom4([4]byte{bytes[0], bytes[1], bytes[2], last}) }
	return []string{"network", "create", "--driver", "bridge", "--subnet", subnet.String(),
		"--ip-range", netip.PrefixFrom(at(128), 25).String(),
		"--label", "forge.app=" + app, "--label", databaseLabel + "=" + at(2).String(), name} // .1 is the gateway
}

// takenSubnets are the subnets of Docker's networks. One network that is just gone makes the inspect fail and
// still prints the others.
func (r *HostRunner) takenSubnets(ctx context.Context) ([]netip.Prefix, error) {
	listed, err := r.docker(ctx, "network", "ls", "-q")
	if err != nil {
		return nil, err
	}
	if listed.Code != 0 {
		return nil, networkNotMade(listed)
	}
	ids := splitFields(listed.Out)
	if len(ids) == 0 {
		return nil, nil
	}
	found, err := r.docker(ctx, append([]string{"network", "inspect", "-f", "{{range .IPAM.Config}}{{.Subnet}} {{end}}"}, ids...)...)
	if err != nil {
		return nil, err
	}
	if found.Code == codeTimeout {
		return nil, networkNotMade(found)
	}
	var taken []netip.Prefix
	for _, text := range splitFields(found.Out) {
		if subnet, err := netip.ParsePrefix(text); err == nil {
			taken = append(taken, subnet)
		}
	}
	return taken, nil
}

// freeSubnets are the /24s of appPool that overlap none of taken, in order.
func freeSubnets(taken []netip.Prefix) []netip.Prefix {
	pool := netip.MustParsePrefix(appPool).Addr().As4()
	var free []netip.Prefix
	for third := range 256 {
		subnet := netip.PrefixFrom(netip.AddrFrom4([4]byte{pool[0], pool[1], byte(third), 0}), 24)
		if !slices.ContainsFunc(taken, subnet.Overlaps) {
			free = append(free, subnet)
		}
	}
	return free
}

// databaseIP is the address the app's network keeps for its database; "" for a network without databaseLabel.
func (r *HostRunner) databaseIP(ctx context.Context, network string) (string, error) {
	found, err := r.docker(ctx, "network", "inspect", "-f", `{{index .Labels "`+databaseLabel+`"}}`, network)
	if err != nil {
		return "", err
	}
	if found.Code == 0 && strings.TrimSpace(found.Out) == "" {
		return "", nil
	}
	return usableAddress(found, network)
}

// runningIP is the address a running database has on network.
func (r *HostRunner) runningIP(ctx context.Context, network, container string) (string, error) {
	found, err := r.askAddress(ctx, network, container)
	if err != nil {
		return "", err
	}
	return usableAddress(found, network)
}

// askAddress asks Docker for a container's address on network.
func (r *HostRunner) askAddress(ctx context.Context, network, container string) (DockerResult, error) {
	return r.docker(ctx, "inspect", "-f", `{{(index .NetworkSettings.Networks "`+network+`").IPAddress}}`, container)
}

// usableAddress is the IPv4 address docker answered with. Anything else is an error: a URL without a host would
// make the app talk to itself.
func usableAddress(answer DockerResult, network string) (string, error) {
	address, err := netip.ParseAddr(strings.TrimSpace(answer.Out))
	if answer.Code != 0 || err != nil || !address.Is4() || address.IsUnspecified() || address.IsLoopback() {
		return "", &HostError{Msg: "the database has no usable address on the network " + network,
			HintText: "see `docker network inspect " + network + "`"}
	}
	return address.String(), nil
}

// ensureBuildNetwork makes the network builds run on, in the subnet the firewall knows. It is host-wide,
// so two builds at once wait for each other here instead of both trying to make it.
func (r *HostRunner) ensureBuildNetwork(ctx context.Context) error {
	unlock, err := acquire(ctx, r.gate(buildNetworkGate))
	if err != nil {
		return err
	}
	defer unlock()
	found, err := r.docker(ctx, "network", "inspect", buildNetwork)
	if err != nil || found.Code == 0 {
		return err
	}
	made, err := r.docker(ctx, "network", "create", "--driver", "bridge", "--subnet", buildSubnet, buildNetwork)
	if err != nil {
		return err
	}
	if made.Code != 0 {
		return &HostError{Msg: "the build network could not be made: " + lastRunes(made.Tail(), 300),
			HintText: "see the Docker daemon's log"}
	}
	return nil
}

// internalNetwork makes a throwaway network that reaches nothing outside it, for a job's check or drill.
func (r *HostRunner) internalNetwork(ctx context.Context, jobID, app, name string) error {
	made, err := r.docker(ctx, "network", "create", "--internal", "--label", "forge.app="+app, "--label", "forge.job="+jobID, name)
	if err != nil {
		return err
	}
	if made.Code != 0 {
		return &HostError{Msg: "the check's network could not be made: " + lastRunes(made.Tail(), 300),
			HintText: "see the Docker daemon's log"}
	}
	return nil
}
