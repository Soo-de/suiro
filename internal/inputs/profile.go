package inputs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// ErrInvalidProfile is wrapped by every error of LoadProfile.
var ErrInvalidProfile = errors.New("inputs: invalid cluster profile file")

// toggleFields are the JSON names of model.ClusterProfile's Toggle fields.
var toggleFields = []string{
	"networkPolicyEnforcement", "podSecurityGroups", "externalSNAT", "customNetworking", "ipBlockAppliesToPods",
}

var (
	dnsLabel  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	linkLocal = netip.MustParsePrefix("169.254.0.0/16")
)

// LoadProfile reads a cluster profile file: the YAML of an admin-entered
// model.ClusterProfile, with no header. A Toggle takes "on", "off", "" or a
// YAML boolean, true meaning on. KeptTagKeys come back sorted and without
// repeats. The error wraps ErrInvalidProfile: on a file over the size limit, on
// anything but exactly one non-empty document, on a duplicate key, on a field
// or value of no allowed form, on "sources", which only an analysis sets, and
// when externalSNAT is off and excludeSNATCIDRs is not written.
func LoadProfile(data []byte) (model.ClusterProfile, error) {
	p, err := loadProfile(data)
	if err != nil {
		return model.ClusterProfile{}, fmt.Errorf("%w: %w", ErrInvalidProfile, err)
	}
	return p, nil
}

func loadProfile(data []byte) (model.ClusterProfile, error) {
	j, err := documentJSON(data)
	if err != nil {
		return model.ClusterProfile{}, err
	}
	return profileFromJSON(j)
}

// profileFromJSON reads and checks an entered profile, from the profile file
// or from a registration.
func profileFromJSON(j []byte) (model.ClusterProfile, error) {
	var p model.ClusterProfile
	if string(j) == "null" {
		return p, errors.New("the profile is empty; write {} for all unknown, or leave it out")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(j, &fields); err != nil {
		return p, err
	}
	for name := range fields {
		// The decoder below matches names in any case.
		if strings.EqualFold(name, "sources") {
			return p, errors.New("sources cannot be set")
		}
	}
	if err := readToggles(fields); err != nil {
		return p, err
	}
	converted, err := json.Marshal(fields)
	if err != nil {
		return p, err
	}
	d := json.NewDecoder(bytes.NewReader(converted))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, err
	}
	if err := checkProfileValues(p); err != nil {
		return p, err
	}
	p.KeptTagKeys = sortedSet(p.KeptTagKeys)
	return p, nil
}

// readToggles rewrites the Toggle fields to their written form: YAML 1.1
// reads an unquoted on or off as a boolean, as Helm does.
func readToggles(fields map[string]json.RawMessage) error {
	for _, name := range toggleFields {
		raw, ok := fields[name]
		if !ok {
			continue
		}
		switch string(raw) {
		case "true":
			fields[name] = json.RawMessage(`"on"`)
		case "false":
			fields[name] = json.RawMessage(`"off"`)
		case `"on"`, `"off"`, `""`:
		default:
			return fmt.Errorf(`%s: %s is not "on", "off", "" or a boolean`, name, raw)
		}
	}
	return nil
}

// checkProfileValues checks what the types alone allow but a profile does
// not.
func checkProfileValues(p model.ClusterProfile) error {
	switch p.NetworkPolicyMode {
	case "", "standard", "strict":
	default:
		return fmt.Errorf("networkPolicyMode %q is neither standard nor strict", p.NetworkPolicyMode)
	}
	if p.ExternalSNAT == model.ToggleOff && p.ExcludeSNATCIDRs == nil {
		return errors.New("externalSNAT is off: excludeSNATCIDRs must be written too, [] for none")
	}
	if r := p.EphemeralPorts; r != nil {
		if r.From > r.To {
			return fmt.Errorf("ephemeralPorts: from %d is above to %d", r.From, r.To)
		}
		switch r.Protocol {
		case model.ProtocolTCP, model.ProtocolUDP, model.ProtocolAll:
		default:
			return fmt.Errorf("ephemeralPorts: protocol %q is not tcp, udp or all", r.Protocol)
		}
	}
	for _, list := range []struct {
		name     string
		prefixes []netip.Prefix
	}{
		{"excludeSNATCIDRs", p.ExcludeSNATCIDRs},
		{"podCIDRs", p.PodCIDRs},
		{"notInternet", p.NotInternet},
	} {
		if err := checkPrefixes(list.name, list.prefixes); err != nil {
			return err
		}
	}
	if err := checkNetworks("privateNetworks", p.PrivateNetworks); err != nil {
		return err
	}
	if err := checkNetworks("linkLocalNetworks", p.LinkLocalNetworks); err != nil {
		return err
	}
	for _, n := range p.LinkLocalNetworks {
		for _, prefix := range n.Prefixes {
			if prefix.Bits() < linkLocal.Bits() || !linkLocal.Contains(prefix.Addr()) {
				return fmt.Errorf("linkLocalNetworks %q: %s is outside %s", n.Name, prefix, linkLocal)
			}
		}
	}
	return nil
}

// checkPrefixes refuses the zero prefix an empty string decodes to.
func checkPrefixes(field string, prefixes []netip.Prefix) error {
	for _, prefix := range prefixes {
		if !prefix.IsValid() {
			return fmt.Errorf("%s: an entry is not a CIDR", field)
		}
	}
	return nil
}

// checkNetworks checks one address space's named networks (see
// model.NamedNetwork).
func checkNetworks(space string, networks []model.NamedNetwork) error {
	seen := make(map[string]bool, len(networks))
	for _, n := range networks {
		if !dnsLabel.MatchString(n.Name) {
			return fmt.Errorf("%s: name %q is not a DNS label", space, n.Name)
		}
		if seen[n.Name] {
			return fmt.Errorf("%s: name %q is used twice", space, n.Name)
		}
		seen[n.Name] = true
		if err := checkPrefixes(space+" "+n.Name, n.Prefixes); err != nil {
			return err
		}
	}
	return nil
}
