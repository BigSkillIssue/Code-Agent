package host

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// Everything here ends up in a file wg-quick reads as root, so every value is checked strictly and no
// type takes unknown fields: no value can carry a line break or a second setting.

// meshSubnet is Forge's WireGuard network (10.89.0.0/24 is the build network); forgeWebIP is Forge
// Web's own address in it and broadcast the one address no node may have besides the network's.
var (
	meshSubnet = netip.MustParsePrefix("10.90.0.0/24")
	forgeWebIP = netip.MustParseAddr("10.90.0.1")
	broadcast  = netip.MustParseAddr("10.90.0.255")
)

// KeepaliveS keeps a tunnel through NAT open (the default of MeshPeer.KeepaliveS).
const KeepaliveS = 25

// What every node's side of the network has in common.
const (
	MeshPrefixBits = 24       // a node's address is written with the whole network's prefix
	MeshListenPort = 51820    // WireGuard's UDP port on every node
	MeshInterface  = "forge0" // the interface; wg-quick takes it from the file's name, forge0.conf
)

// MeshAddress checks a node's address: a host address of the network, neither its network nor its
// broadcast address. netip, as Python's ipaddress, refuses leading zeros, spaces and line breaks.
func MeshAddress(value string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(value)
	if err != nil || !addr.Is4() {
		return netip.Addr{}, errors.New("not an IPv4 address")
	}
	if !meshSubnet.Contains(addr) || addr == meshSubnet.Addr() || addr == broadcast {
		return netip.Addr{}, fmt.Errorf("not an address in %s", meshSubnet)
	}
	return addr, nil
}

// MeshPeer is one other end of the tunnel: who, its key, the one address it may use, where it is.
type MeshPeer struct {
	Label      string  `json:"label" wire:"required"` // a host id or "forge-web"
	PublicKey  string  `json:"public_key" wire:"required"`
	AllowedIP  string  `json:"allowed_ip" wire:"required"` // "10.90.0.7/32"
	Endpoint   *string `json:"endpoint"`
	KeepaliveS int     `json:"keepalive_s"`
}

// UnmarshalJSON reads the peer with Python's defaults and refuses unknown fields.
func (p *MeshPeer) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, p, MeshPeer{KeepaliveS: KeepaliveS}, wire.ForbidExtra)
}

// MarshalJSON writes every field.
func (p MeshPeer) MarshalJSON() ([]byte, error) { return wire.Encode(p) }

// Validate checks the peer as the Python model does.
func (p *MeshPeer) Validate() error {
	errs := []error{
		wire.Match("label", p.Label, label),
		wire.MaxLen("public_key", p.PublicKey, 64), key("public_key", p.PublicKey),
		wire.MaxLen("allowed_ip", p.AllowedIP, 20), oneAddress(p.AllowedIP),
		wire.Between("keepalive_s", p.KeepaliveS, 0, 3600),
	}
	if p.Endpoint != nil {
		errs = append(errs, wire.MaxLen("endpoint", *p.Endpoint, 300), endpoint("endpoint", *p.Endpoint))
	}
	return errors.Join(errs...)
}

// oneAddress is Python's one_address: exactly one address of the network, written a.b.c.d/32. Python
// writes the address back normalized; netip refuses every form that would change, so Go keeps it as is.
func oneAddress(value string) error {
	address, bits, found := strings.Cut(value, "/")
	if !found || bits != "32" {
		return errors.New("allowed_ip must be one address, a.b.c.d/32")
	}
	_, err := MeshAddress(address)
	return wire.Field("allowed_ip", err)
}

// MeshRule is traffic that may come in on forge0: from this address, on these ports.
type MeshRule struct {
	Source   string   `json:"source" wire:"required"`
	Protocol Protocol `json:"protocol" wire:"required"`
	PortFrom int      `json:"port_from" wire:"required"`
	PortTo   int      `json:"port_to" wire:"required"`
}

// UnmarshalJSON reads the rule and refuses unknown fields.
func (r *MeshRule) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, r, MeshRule{}, wire.ForbidExtra)
}

// MarshalJSON writes every field.
func (r MeshRule) MarshalJSON() ([]byte, error) { return wire.Encode(r) }

// Validate checks the rule as the Python model does: a source in the network, the first port first.
func (r *MeshRule) Validate() error {
	_, err := MeshAddress(r.Source)
	errs := []error{
		wire.MaxLen("source", r.Source, 15), wire.Field("source", err),
		wire.OneOf("protocol", r.Protocol, Protocols),
		wire.Between("port_from", r.PortFrom, 1, 65535),
		wire.Between("port_to", r.PortTo, 1, 65535),
	}
	if r.PortFrom > r.PortTo {
		errs = append(errs, errors.New("port_from is after port_to"))
	}
	return errors.Join(errs...)
}

// MeshView is a node's part of the network (GET /api/host/mesh). No address: the node is not in it (no
// WireGuard key, or no address free).
type MeshView struct {
	// Revision is an int64: it has up to 60 bits, and int has 32 on a 32-bit platform.
	Revision int64      `json:"revision"`
	Address  *string    `json:"address"`
	Peers    []MeshPeer `json:"peers"`
	Rules    []MeshRule `json:"rules"`
}

// UnmarshalJSON reads the view with Python's defaults and refuses unknown fields, also in its peers and
// rules (each of them refuses its own).
func (v *MeshView) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, v, MeshView{}, wire.ForbidExtra)
}

// MarshalJSON writes every field.
func (v MeshView) MarshalJSON() ([]byte, error) { return wire.Encode(v) }

// Validate checks the view, its peers and its rules as the Python model does.
func (v *MeshView) Validate() error {
	errs := []error{
		wire.AtLeast("revision", v.Revision, 0),
		wire.Items("peers", len(v.Peers), 0, 254),
		wire.Items("rules", len(v.Rules), 0, 2048),
	}
	if v.Address != nil {
		addr, err := MeshAddress(*v.Address)
		errs = append(errs, wire.MaxLen("address", *v.Address, 15), wire.Field("address", err))
		if err == nil && addr == forgeWebIP {
			errs = append(errs, errors.New("address: that is Forge Web's own address"))
		}
	}
	for i := range v.Peers {
		errs = append(errs, wire.Field(fmt.Sprintf("peers[%d]", i), v.Peers[i].Validate()))
	}
	for i := range v.Rules {
		errs = append(errs, wire.Field(fmt.Sprintf("rules[%d]", i), v.Rules[i].Validate()))
	}
	return errors.Join(errs...)
}
