package hostworker_test

// The networks and addresses of the stand-in Docker (docker_fake_test.go), as the real daemon keeps them:
// every network has a subnet of its own (one that overlaps is refused; without --subnet it gets the next /24 of
// deploy/host/daemon.json's pool), labels, and the containers of a network have addresses of it: the one of
// --ip, or the lowest free one of its --ip-range. A stopped container gives its address back and gets one anew
// when it starts, so without --ip it may be another. The templates of `inspect` and `ls` are run as Docker's.

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"text/template"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

// poolSaysNo is the daemon's answer to a --subnet that another network has already (or a part of it).
const poolSaysNo = "Error response from daemon: invalid pool request: Pool overlaps with other one on this address space"

// standInNetwork is one network of the stand-in.
type standInNetwork struct {
	id       string
	subnets  []netip.Prefix // none for host and none
	ipRange  netip.Prefix   // --ip-range, else the subnet
	labels   map[string]string
	internal bool
	pooled   bool // Docker chose the subnet: such a network takes no --ip
}

// builtIn are the networks every Docker has; bridge has the subnet of daemon.json's bip.
func builtIn() map[string]*standInNetwork {
	bridge := netip.MustParsePrefix("10.87.0.0/24")
	return map[string]*standInNetwork{
		"bridge": {id: "net-bridge", subnets: []netip.Prefix{bridge}, ipRange: bridge, pooled: true},
		"host":   {id: "net-host"},
		"none":   {id: "net-none"},
	}
}

// gateway is the address the network keeps for the host: the subnet's .1, or the first of the --ip-range.
func (n *standInNetwork) gateway() netip.Addr {
	if n.ipRange == n.subnets[0] {
		return n.ipRange.Masked().Addr().Next()
	}
	return n.ipRange.Masked().Addr()
}

// addNetwork puts a network with these subnets into the stand-in, as one that something else made. It is the
// Python worker's without labels, and it takes an --ip only when its label forge.database is there.
func (d *dockerStandIn) addNetwork(name string, labels map[string]string, subnets ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := &standInNetwork{id: "net-" + name, labels: labels, pooled: labels["forge.database"] == ""}
	for _, s := range subnets {
		n.subnets = append(n.subnets, netip.MustParsePrefix(s))
	}
	if len(n.subnets) > 0 {
		n.ipRange = n.subnets[0]
	}
	d.networks[name] = n
}

// networkLabel is a label of the network ("" for none, or without the network).
func (d *dockerStandIn) networkLabel(name, key string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if n := d.networks[name]; n != nil {
		return n.labels[key]
	}
	return ""
}

// addressOf is the container's address on its network ("" when it does not run).
func (d *dockerStandIn) addressOf(container string) string {
	c, _ := d.container(container)
	return c.address
}

// taken says whether a running container of the network has the address. The lock is held.
func (d *dockerStandIn) taken(network string, address netip.Addr) bool {
	for _, c := range d.containers {
		if c.running && c.network == network && c.address == address.String() {
			return true
		}
	}
	return false
}

// join gives the container its address on its network, or says as the daemon why not. The lock is held.
func (d *dockerStandIn) join(c *standInContainer) string {
	if c.network == "" {
		return ""
	}
	n := d.networks[c.network]
	if n == nil {
		return "Error response from daemon: network " + c.network + " not found"
	}
	if len(n.subnets) == 0 {
		return ""
	}
	if c.fixed != "" {
		address, err := netip.ParseAddr(c.fixed)
		switch {
		case err != nil:
			return "invalid IPv4 address: " + c.fixed
		case n.pooled:
			return "Error response from daemon: invalid config for network " + c.network + ": invalid endpoint settings:\n" +
				"user specified IP address is supported only when connecting to networks with user configured subnets"
		case !n.subnets[0].Contains(address):
			return "Error response from daemon: invalid config for network " + c.network + ": invalid endpoint settings:\n" +
				"no configured subnet or ip-range contain the IP address " + c.fixed
		case d.taken(c.network, address):
			return "Error response from daemon: failed to set up container networking: Address already in use"
		}
		c.address = c.fixed
		return ""
	}
	for address := n.gateway().Next(); n.ipRange.Contains(address); address = address.Next() {
		if !d.taken(c.network, address) {
			c.address = address.String()
			return ""
		}
	}
	return "Error response from daemon: no available IPv4 addresses on this network's address pools: " + c.network
}

func (d *dockerStandIn) doNetwork(args []string) hostworker.DockerResult {
	switch args[0] {
	case "inspect":
		names, format := operands(args[1:])
		var found []any
		var missing []string
		for _, name := range names {
			if key, n := d.findNetwork(name); n != nil {
				found = append(found, networkView(key, n))
			} else {
				missing = append(missing, "Error response from daemon: network "+name+" not found")
			}
		}
		return inspected(found, format, missing)
	case "ls":
		return d.listNetworks(args[1:])
	case "rm":
		return d.removeNetworks(args[1:])
	case "create":
		return d.createNetwork(args[1:])
	}
	return res(1, "", "the stand-in has no `docker network "+args[0]+"`")
}

// findNetwork finds a network by its name or id. The lock is held.
func (d *dockerStandIn) findNetwork(name string) (string, *standInNetwork) {
	if n := d.networks[name]; n != nil {
		return name, n
	}
	for key, n := range d.networks {
		if n.id == name {
			return key, n
		}
	}
	return "", nil
}

func (d *dockerStandIn) createNetwork(args []string) hostworker.DockerResult {
	name := args[len(args)-1]
	if d.networks[name] != nil { // as the real daemon: a second create of the same name fails
		return res(1, "", "Error response from daemon: network with name "+name+" already exists")
	}
	n := &standInNetwork{id: "net-" + name, labels: labelsOf(args), internal: slices.Contains(args, "--internal")}
	subnet, err := netip.ParsePrefix(argAfter(args, "--subnet"))
	switch {
	case argAfter(args, "--subnet") == "":
		var ok bool
		if subnet, ok = d.nextOfPool(); !ok {
			return res(1, "", "Error response from daemon: could not find an available, non-overlapping IPv4 address pool among the defaults to assign to the network")
		}
		n.pooled = true
	case err != nil:
		return res(1, "", "invalid subnet "+argAfter(args, "--subnet"))
	case d.overlaps(subnet):
		return res(1, "", poolSaysNo)
	}
	n.subnets, n.ipRange = []netip.Prefix{subnet}, subnet
	if text := argAfter(args, "--ip-range"); text != "" {
		ipRange, err := netip.ParsePrefix(text)
		if err != nil || !subnet.Contains(ipRange.Addr()) || ipRange.Bits() < subnet.Bits() {
			return res(1, "", "no matching subnet for range "+text)
		}
		n.ipRange = ipRange
	}
	d.networks[name] = n
	return res(0, n.id, "")
}

// overlaps says whether a network has a part of the subnet. The lock is held.
func (d *dockerStandIn) overlaps(subnet netip.Prefix) bool {
	for _, n := range d.networks {
		if slices.ContainsFunc(n.subnets, subnet.Overlaps) {
			return true
		}
	}
	return false
}

// nextOfPool is the first free /24 of daemon.json's default-address-pools. The lock is held.
func (d *dockerStandIn) nextOfPool() (netip.Prefix, bool) {
	for i := range 256 {
		if subnet := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 88, byte(i), 0}), 24); !d.overlaps(subnet) {
			return subnet, true
		}
	}
	return netip.Prefix{}, false
}

// removeNetworks removes every one it can, as the real `network rm`.
func (d *dockerStandIn) removeNetworks(args []string) hostworker.DockerResult {
	var gone, wrong []string
	names, _ := operands(args)
	for _, name := range names {
		key, n := d.findNetwork(name)
		used := false
		for _, c := range d.containers {
			used = used || (c.running && c.network == key)
		}
		switch {
		case n == nil:
			wrong = append(wrong, "Error response from daemon: network "+name+" not found")
		case used:
			wrong = append(wrong, "Error response from daemon: error while removing network: network "+key+" has active endpoints")
		default:
			delete(d.networks, key)
			gone = append(gone, name)
		}
	}
	code := 0
	if len(wrong) > 0 {
		code = 1
	}
	return res(code, strings.Join(gone, "\n"), strings.Join(wrong, "\n"))
}

func (d *dockerStandIn) listNetworks(args []string) hostworker.DockerResult {
	names := make([]string, 0, len(d.networks))
	for name, n := range d.networks {
		matches := true
		for _, filter := range valuesOf(append([]string{"ls"}, args...), "--filter") {
			kind, value, _ := strings.Cut(filter, "=")
			switch key, want, eq := strings.Cut(value, "="); kind {
			case "label":
				got, has := n.labels[key]
				matches = matches && has && (!eq || got == want)
			case "name":
				matches = matches && strings.Contains(name, value)
			default:
				return res(1, "", "the stand-in has no filter "+kind)
			}
		}
		if matches {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	format := argAfter(args, "--format")
	switch {
	case slices.Contains(args, "-q") || slices.Contains(args, "--quiet"):
		format = "{{.ID}}"
	case format == "":
		return res(1, "", "the stand-in lists networks only with -q or --format")
	}
	var rows []any
	for _, name := range names {
		rows = append(rows, listedNetwork{Name: name, ID: d.networks[name].id, Driver: "bridge", labels: d.networks[name].labels})
	}
	return inspected(rows, format, nil)
}

// listedNetwork is a row of `docker network ls`.
type listedNetwork struct {
	Name, ID, Driver string
	labels           map[string]string
}

// Label is a label of the row's network, as Docker's templates ask for it.
func (n listedNetwork) Label(key string) string { return n.labels[key] }

// networkView is what `docker network inspect` shows of a network.
func networkView(name string, n *standInNetwork) any {
	type config struct{ Subnet, IPRange, Gateway string }
	view := struct {
		Name, Id, Driver string
		Internal         bool
		IPAM             struct {
			Driver string
			Config []config
		}
		Labels map[string]string
	}{Name: name, Id: n.id, Driver: "bridge", Internal: n.internal, Labels: n.labels}
	for _, subnet := range n.subnets {
		c := config{Subnet: subnet.String(), Gateway: n.gateway().String()}
		if n.ipRange != subnet && subnet.Addr().Is4() {
			c.IPRange = n.ipRange.String()
		}
		view.IPAM.Config = append(view.IPAM.Config, c)
	}
	return view
}

// containerView is what `docker inspect` shows of a container.
func containerView(name string, c *standInContainer) any {
	type endpoint struct{ IPAddress string }
	var view struct {
		Name  string
		State struct {
			Running bool
			Status  string
		}
		Config          struct{ Labels map[string]string }
		NetworkSettings struct{ Networks map[string]*endpoint }
	}
	view.Name, view.State.Running, view.State.Status, view.Config.Labels = "/"+name, c.running, "exited", c.labels
	if c.running {
		view.State.Status = "running"
	}
	view.NetworkSettings.Networks = map[string]*endpoint{}
	if c.network != "" {
		view.NetworkSettings.Networks[c.network] = &endpoint{c.address}
	}
	return view
}

// doInspect is `docker inspect` and `docker container inspect` (args without these words).
func (d *dockerStandIn) doInspect(args []string) hostworker.DockerResult {
	names, format := operands(args)
	var found []any
	var missing []string
	for _, name := range names {
		if c, ok := d.containers[name]; ok {
			found = append(found, containerView(name, c))
		} else {
			missing = append(missing, "Error response from daemon: No such container: "+name)
		}
	}
	return inspected(found, format, missing)
}

// operands are the names among an inspect's or rm's arguments, and the value of -f or --format.
func operands(args []string) (names []string, format string) {
	for i := 0; i < len(args); i++ {
		switch {
		case (args[i] == "-f" || args[i] == "--format") && i+1 < len(args):
			i++
			format = args[i]
		case strings.HasPrefix(args[i], "--format="):
			format = strings.TrimPrefix(args[i], "--format=")
		case !strings.HasPrefix(args[i], "-"):
			names = append(names, args[i])
		}
	}
	return names, format
}

// inspected prints the things found, one line each with a template and else as JSON; what is missing or does
// not fit the template goes to stderr and makes the exit code 1, but does not keep the others back.
func inspected(found []any, format string, missing []string) hostworker.DockerResult {
	if format == "" {
		out, _ := json.MarshalIndent(found, "", "    ")
		return withMissing(string(out)+"\n", missing)
	}
	parsed, err := template.New("").Funcs(template.FuncMap{
		"json": func(v any) string { text, _ := json.Marshal(v); return string(text) },
		"join": strings.Join,
	}).Parse(format)
	if err != nil {
		return res(64, "", "template parsing error: "+err.Error())
	}
	var out strings.Builder
	for _, thing := range found {
		var line strings.Builder
		if err := parsed.Execute(&line, thing); err != nil {
			missing = append(missing, "template parsing error: "+err.Error())
			continue
		}
		fmt.Fprintln(&out, line.String())
	}
	return withMissing(out.String(), missing)
}

func withMissing(out string, missing []string) hostworker.DockerResult {
	if len(missing) > 0 {
		return res(1, out, strings.Join(missing, "\n"))
	}
	return res(0, out, "")
}
