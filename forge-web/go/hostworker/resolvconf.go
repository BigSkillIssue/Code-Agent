package hostworker

import (
	"bufio"
	"bytes"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Names under gVisor: on a network of its own a container is told to ask Docker's name server at 127.0.0.11, which
// does not exist inside runsc. Containers that reach the internet therefore get a resolv.conf of the worker's.

// maxNameServers is how many name servers a resolver reads.
const maxNameServers = 3

// publicNameServers (Quad9) are asked when the host names none that a container can reach.
var publicNameServers = []string{"9.9.9.9", "149.112.112.112"}

// NameServers are the name servers the containers get. Those given (--dns) win; a wrong one is an error. Else
// the first of files that names a usable one counts, alone; else public ones. Usable is an IPv4 address outside
// the networks the firewall closes to the containers.
func NameServers(given []string, files ...string) ([]string, error) {
	if len(given) > 0 {
		return givenNameServers(given)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue // not every host has systemd-resolved
		}
		if found := usableNameServers(data); len(found) > 0 {
			return found, nil
		}
	}
	return slices.Clone(publicNameServers), nil
}

// givenNameServers checks the addresses of --dns; one that is there twice counts once.
func givenNameServers(given []string) ([]string, error) {
	var servers []string
	for _, text := range given {
		address, err := netip.ParseAddr(text)
		if err != nil || !address.Is4() {
			return nil, fmt.Errorf("--dns: %q is not an IPv4 address", text)
		}
		if closedToContainers(address) {
			return nil, fmt.Errorf("--dns: %q is in a private or reserved network, which the firewall closes to the containers", text)
		}
		if server := address.String(); !slices.Contains(servers, server) {
			servers = append(servers, server)
		}
	}
	if len(servers) > maxNameServers {
		return nil, fmt.Errorf("--dns: at most %d name servers", maxNameServers)
	}
	return servers, nil
}

// usableNameServers are the first name servers of a resolv.conf that a container can ask; the others (IPv6,
// systemd's 127.0.0.53, a router at home) are passed over.
func usableNameServers(resolvConf []byte) []string {
	var servers []string
	lines := bufio.NewScanner(bytes.NewReader(resolvConf))
	for lines.Scan() && len(servers) < maxNameServers {
		words := strings.Fields(lines.Text())
		if len(words) < 2 || words[0] != "nameserver" {
			continue
		}
		address, err := netip.ParseAddr(words[1])
		if err != nil || !address.Is4() || closedToContainers(address) || slices.Contains(servers, address.String()) {
			continue
		}
		servers = append(servers, address.String())
	}
	return servers
}

// closedToContainers says whether the firewall keeps containers from this address.
func closedToContainers(address netip.Addr) bool {
	return slices.ContainsFunc(privateNetworks, func(network string) bool {
		return netip.MustParsePrefix(network).Contains(address)
	})
}

// ResolvConf is <data>/resolv.conf, which the containers that reach the internet get as their own.
func ResolvConf(data string) string { return filepath.Join(data, "resolv.conf") }

// WriteResolvConf writes ResolvConf(data) with these name servers, readable by every container's user. It does not
// make the data folder.
func WriteResolvConf(data string, servers []string) error {
	var text strings.Builder
	for _, server := range servers {
		text.WriteString("nameserver " + server + "\n")
	}
	text.WriteString("options timeout:2 attempts:2\n") // the resolver's 5 s would outlast many a request
	return replaceFile(ResolvConf(data), []byte(text.String()), 0o644)
}

// resolvMount are the docker run arguments that give a container the data folder's resolv.conf. Unlike -v, --mount
// fails when the file is missing instead of making a folder there.
func resolvMount(data string) []string { return mountResolvConf(ResolvConf(data)) }

// mountResolvConf is resolvMount for a file anywhere.
func mountResolvConf(file string) []string {
	return []string{"--mount", "type=bind,source=" + file + ",target=/etc/resolv.conf,readonly"}
}
