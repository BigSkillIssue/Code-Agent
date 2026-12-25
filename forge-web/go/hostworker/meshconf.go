package hostworker

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// meshHeader is the first line of forge0.conf.
const meshHeader = "# Forge's WireGuard network, written by forge-host-worker; changes are overwritten."

// endpointText is every character an endpoint may have: "#" begins a comment, and a line break a setting such as
// PostUp, which wg-quick runs as root.
var endpointText = regexp.MustCompile(`^[0-9A-Za-z.:\[\]-]+$`)

// NodeConfig is this node's forge0.conf as wg-quick reads it. It checks every value itself, whatever the caller
// did. The errors are one line and never show the key.
func NodeConfig(privateKey string, view host.MeshView) (string, error) {
	if view.Address == nil {
		return "", errors.New("this node has no address in Forge's network")
	}
	if !wire.Key32(privateKey) {
		return "", errors.New("the WireGuard private key is not a key of 32 bytes in base64")
	}
	if err := view.Validate(); err != nil {
		return "", errors.New("the network's view is not valid: " + oneLine(err))
	}
	lines := []string{meshHeader, "[Interface]", "Address = " + nodeAddress(*view.Address),
		fmt.Sprintf("ListenPort = %d", host.MeshListenPort), "PrivateKey = " + privateKey}
	for _, peer := range view.Peers {
		lines = append(lines, "", "[Peer]", "# "+peer.Label, "PublicKey = "+peer.PublicKey, "AllowedIPs = "+peer.AllowedIP)
		if peer.Endpoint != nil {
			if !plainEndpoint(*peer.Endpoint) {
				return "", fmt.Errorf("the endpoint of %s is not an address with a port", peer.Label)
			}
			lines = append(lines, "Endpoint = "+*peer.Endpoint)
		}
		if peer.KeepaliveS != 0 {
			lines = append(lines, fmt.Sprintf("PersistentKeepalive = %d", peer.KeepaliveS))
		}
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// nodeAddress is a node's address as forge0.conf has it.
func nodeAddress(address string) string { return fmt.Sprintf("%s/%d", address, host.MeshPrefixBits) }

// plainEndpoint is stricter than wire.EndpointOK, which takes "[1.2.3.4:80" as Python does.
func plainEndpoint(value string) bool {
	_, _, err := net.SplitHostPort(value)
	return err == nil && endpointText.MatchString(value) && wire.EndpointOK(value)
}
