package aws

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

const vpcCNI = "vpc-cni"

// profile sets Fragment.Profile to what the snapshot reveals, nil for nothing.
func (t *translation) profile(groups []model.NodeGroup) {
	p := model.ClusterProfile{NodeGroups: groups}
	ipv6 := false
	if len(t.in.clusters) > 0 {
		c := t.in.clusters[0]
		if strings.EqualFold(c.body.KubernetesNetworkConfig.IpFamily, "ipv6") {
			ipv6 = true
			t.problem(c.object, model.ReasonIPFamilyUnsupported, string(t.fragment.Source), "",
				"the cluster uses IPv6 and the model is IPv4")
		}
	}
	for _, a := range t.in.addons {
		if a.body.AddonName != vpcCNI {
			t.flag(a.object, model.ReasonKindUnrecognized, "", "only the VPC CNI add-on is read")
			continue
		}
		p.CNI, p.CNIVersion = vpcCNI, a.body.AddonVersion
		t.configuration(a.object, a.body.ConfigurationValues, &p)
	}
	if p.CNI == vpcCNI && !ipv6 {
		var cidrs []netip.Prefix
		for _, v := range t.fragment.Network.VPCs {
			cidrs = append(cidrs, v.CIDRs...)
		}
		if len(cidrs) > 0 {
			p.PodCIDRs = sortedPrefixes(cidrs)
		}
	}
	for _, f := range t.in.fargateProfiles {
		profile := model.FargateProfile{Name: f.body.FargateProfileName}
		for _, s := range f.body.Selectors {
			profile.Selectors = append(profile.Selectors,
				model.FargateSelector{Namespace: s.Namespace, Labels: s.Labels})
		}
		// Already sorted: the objects are in key order, which is name order.
		p.FargateProfiles = append(p.FargateProfiles, profile)
	}
	if p.CNI != "" || p.NodeGroups != nil || p.FargateProfiles != nil {
		t.fragment.Profile = &p
	}
}

// settings is one JSON object of an add-on's configuration.
type settings = map[string]json.RawMessage

// configuration reads the VPC CNI settings the add-on states into p. A setting
// it does not state, or one that cannot be read, stays unknown.
func (t *translation) configuration(o model.Object, raw json.RawMessage, p *model.ClusterProfile) {
	if raw == nil {
		return
	}
	unreadable := func(path string) {
		t.flag(o, model.ReasonAddonConfigurationUnreadable, path, "the add-on's configuration cannot be read")
	}
	object := func(raw json.RawMessage, path string) settings {
		var m settings
		if err := json.Unmarshal(raw, &m); err != nil || m == nil {
			unreadable(path)
		}
		return m
	}
	const root = "ConfigurationValues"
	config := object(raw, root)
	if v, ok := config["enableNetworkPolicy"]; ok {
		switch on, ok := boolean(v); {
		case !ok:
			unreadable(root + ".enableNetworkPolicy")
		case on:
			p.NetworkPolicyEnforcement = model.ToggleOn
		}
	}
	rawEnv, ok := config["env"]
	if !ok {
		return
	}
	env := object(rawEnv, root+".env")
	for name, field := range map[string]*model.Toggle{
		"ENABLE_POD_ENI":                     &p.PodSecurityGroups,
		"AWS_VPC_K8S_CNI_EXTERNALSNAT":       &p.ExternalSNAT,
		"AWS_VPC_K8S_CNI_CUSTOM_NETWORK_CFG": &p.CustomNetworking,
		"ENABLE_SUBNET_DISCOVERY":            &p.SubnetDiscovery,
	} {
		v, stated := env[name]
		if !stated {
			continue
		}
		switch on, ok := boolean(v); {
		case !ok:
			unreadable(root + ".env." + name)
		case on:
			*field = model.ToggleOn
		default:
			*field = model.ToggleOff
		}
	}
	if v, ok := env["NETWORK_POLICY_ENFORCING_MODE"]; ok {
		if mode, ok := text(v); ok && (mode == "standard" || mode == "strict") {
			p.NetworkPolicyMode = mode
		} else {
			unreadable(root + ".env.NETWORK_POLICY_ENFORCING_MODE")
		}
	}
	if v, ok := env["AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS"]; ok {
		if cidrs, ok := prefixList(v); ok {
			p.ExcludeSNATCIDRs = cidrs
		} else {
			unreadable(root + ".env.AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS")
		}
	}
}

// text reads a JSON string; null is not one.
func text(raw json.RawMessage) (string, bool) {
	var s string
	if bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// boolean reads a JSON boolean, or a string strconv.ParseBool reads.
func boolean(raw json.RawMessage) (value, ok bool) {
	switch string(raw) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	s, ok := text(raw)
	if !ok {
		return false, false
	}
	value, err := strconv.ParseBool(s)
	return value, err == nil
}

// prefixList reads comma-separated IPv4 prefixes: empty and not nil for an empty
// string, and not ok when any entry is not one.
func prefixList(raw json.RawMessage) ([]netip.Prefix, bool) {
	s, ok := text(raw)
	if !ok {
		return nil, false
	}
	out := []netip.Prefix{}
	if strings.TrimSpace(s) == "" {
		return out, true
	}
	for _, entry := range strings.Split(s, ",") {
		var c cidr
		if c.UnmarshalText([]byte(strings.TrimSpace(entry))) != nil {
			return nil, false
		}
		out = append(out, c.Prefix)
	}
	return sortedPrefixes(out), true
}
