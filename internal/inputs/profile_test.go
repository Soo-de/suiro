package inputs_test

import (
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testLabProfileYAML writes testutil.LabProfile as a profile file, with the
// toggle unquoted as the Helm values hold it.
const testLabProfileYAML = `cni: calico
networkPolicyEnforcement: on
podCIDRs: [10.244.0.0/16]
`

func testProfile(t *testing.T, yaml string) model.ClusterProfile {
	t.Helper()
	p, err := inputs.LoadProfile([]byte(yaml))
	if err != nil {
		t.Fatalf("LoadProfile: %v\n%s", err, yaml)
	}
	return p
}

func testProfileRejected(t *testing.T, yaml string) {
	t.Helper()
	if _, err := inputs.LoadProfile([]byte(yaml)); !errors.Is(err, inputs.ErrInvalidProfile) {
		t.Errorf("error = %v, want one matching ErrInvalidProfile\n%.300s", err, yaml)
	}
}

func TestLoadProfileLab(t *testing.T) {
	if got, want := testProfile(t, testLabProfileYAML), testutil.LabProfile(); !reflect.DeepEqual(got, want) {
		t.Errorf("profile = %+v, want %+v", got, want)
	}
}

func TestLoadProfileEveryField(t *testing.T) {
	got := testProfile(t, `---
cni: vpc-cni
networkPolicyEnforcement: "on"
networkPolicyMode: strict
podSecurityGroups: "off"
externalSNAT: false
excludeSNATCIDRs: [10.50.0.0/16]
customNetworking: true
ephemeralPorts: {protocol: tcp, from: 1024, to: 65535}
nodeGroups:
  - name: general
    subnets: [subnet-a]
    securityGroups: [sg-a]
    labels: {pool: general}
    taints: [{key: k, value: v, effect: NoSchedule}]
podCIDRs: [10.244.0.0/16]
ipBlockAppliesToPods: ""
notInternet: [203.0.114.0/24]
privateNetworks: [{name: office, prefixes: [10.1.0.0/16]}]
linkLocalNetworks: [{name: imds, prefixes: [169.254.169.254/32]}]
namespaceLabels: {payments: {tier: backend}}
keptTagKeys: [team]
`)
	prefix := netip.MustParsePrefix
	want := model.ClusterProfile{
		CNI:                      "vpc-cni",
		NetworkPolicyEnforcement: model.ToggleOn,
		NetworkPolicyMode:        "strict",
		PodSecurityGroups:        model.ToggleOff,
		ExternalSNAT:             model.ToggleOff,
		ExcludeSNATCIDRs:         []netip.Prefix{prefix("10.50.0.0/16")},
		CustomNetworking:         model.ToggleOn,
		EphemeralPorts:           &model.PortRange{Protocol: model.ProtocolTCP, From: 1024, To: 65535},
		NodeGroups: []model.NodeGroup{{
			Name: "general", Subnets: []string{"subnet-a"}, SecurityGroups: []string{"sg-a"},
			Labels: map[string]string{"pool": "general"},
			Taints: []model.Taint{{Key: "k", Value: "v", Effect: "NoSchedule"}},
		}},
		PodCIDRs:             []netip.Prefix{prefix("10.244.0.0/16")},
		IPBlockAppliesToPods: model.ToggleUnknown,
		NotInternet:          []netip.Prefix{prefix("203.0.114.0/24")},
		PrivateNetworks:      []model.NamedNetwork{{Name: "office", Prefixes: []netip.Prefix{prefix("10.1.0.0/16")}}},
		LinkLocalNetworks:    []model.NamedNetwork{{Name: "imds", Prefixes: []netip.Prefix{prefix("169.254.169.254/32")}}},
		NamespaceLabels:      map[string]map[string]string{"payments": {"tier": "backend"}},
		KeptTagKeys:          []string{"team"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("profile:\n got %+v\nwant %+v", got, want)
	}
}

func TestLoadProfileToggles(t *testing.T) {
	fields := map[string]func(model.ClusterProfile) model.Toggle{
		"networkPolicyEnforcement": func(p model.ClusterProfile) model.Toggle { return p.NetworkPolicyEnforcement },
		"podSecurityGroups":        func(p model.ClusterProfile) model.Toggle { return p.PodSecurityGroups },
		"externalSNAT":             func(p model.ClusterProfile) model.Toggle { return p.ExternalSNAT },
		"customNetworking":         func(p model.ClusterProfile) model.Toggle { return p.CustomNetworking },
		"ipBlockAppliesToPods":     func(p model.ClusterProfile) model.Toggle { return p.IPBlockAppliesToPods },
		"subnetDiscovery":          func(p model.ClusterProfile) model.Toggle { return p.SubnetDiscovery },
	}
	valid := []struct {
		written string
		want    model.Toggle
	}{
		{"on", model.ToggleOn}, {"off", model.ToggleOff},
		{"true", model.ToggleOn}, {"false", model.ToggleOff},
		{"yes", model.ToggleOn}, {"no", model.ToggleOff},
		{`"on"`, model.ToggleOn}, {`"off"`, model.ToggleOff},
		{`""`, model.ToggleUnknown},
	}
	for field, get := range fields {
		t.Run(field, func(t *testing.T) {
			for _, v := range valid {
				doc := field + ": " + v.written + "\n"
				if field == "externalSNAT" && v.want == model.ToggleOff {
					doc += "excludeSNATCIDRs: []\n" // required with off
				}
				p, err := inputs.LoadProfile([]byte(doc))
				if err != nil {
					t.Errorf("%s: %v", v.written, err)
					continue
				}
				if got := get(p); got != v.want {
					t.Errorf("%s gives %q, want %q", v.written, got, v.want)
				}
			}
			for _, written := range []string{"maybe", "1", "0", `"true"`, `"yes"`, "[on]"} {
				testProfileRejected(t, field+": "+written+"\n")
			}
		})
	}
}

func TestLoadProfileInvalid(t *testing.T) {
	lab := testLabProfileYAML
	tests := map[string]string{
		"unknown field":                     lab + "podCidr: [10.0.0.0/8]\n",
		"unknown nested field":              lab + "ephemeralPorts: {protocol: tcp, from: 1, to: 2, extra: 3}\n",
		"sources":                           lab + "sources: {cni: admin}\n",
		"duplicate key":                     lab + "cni: cilium\n",
		"two documents":                     lab + "---\n" + lab,
		"empty file":                        "",
		"only a comment":                    "# nothing\n",
		"over 1 MiB":                        lab + "#" + strings.Repeat("x", 1<<20) + "\n",
		"not YAML":                          "{[ not yaml\n\t:",
		"networkPolicyMode loose":           lab + "networkPolicyMode: loose\n",
		"CIDR /33":                          "podCIDRs: [10.0.0.0/33]\n",
		"private network name with a space": testNetworks("privateNetworks", "10.1.0.0/16", "Office VPN"),
		"private network name starting -":   testNetworks("privateNetworks", "10.1.0.0/16", "-a"),
		"private network name ending -":     testNetworks("privateNetworks", "10.1.0.0/16", "a-"),
		"private network name empty":        testNetworks("privateNetworks", "10.1.0.0/16", ""),
		"private network name of 64":        testNetworks("privateNetworks", "10.1.0.0/16", strings.Repeat("a", 64)),
		"two private networks named vpn":    testNetworks("privateNetworks", "10.1.0.0/16", "vpn", "vpn"),
		"link-local network name":           testNetworks("linkLocalNetworks", "169.254.169.254/32", "IMDS"),
		"two link-local networks named vpn": testNetworks("linkLocalNetworks", "169.254.169.254/32", "vpn", "vpn"),
		"link-local prefix outside":         testNetworks("linkLocalNetworks", "10.0.0.0/8", "imds"),
		"link-local prefix wider":           testNetworks("linkLocalNetworks", "169.0.0.0/8", "imds"),
		"second link-local prefix outside": "linkLocalNetworks:\n" +
			"  - {name: imds, prefixes: [169.254.169.254/32, 10.0.0.0/8]}\n",
	}
	for name, yaml := range tests {
		t.Run(name, func(t *testing.T) {
			testProfileRejected(t, yaml)
		})
	}
}

// testNetworks writes a profile whose field lists one network per name, each
// holding prefix.
func testNetworks(field, prefix string, names ...string) string {
	var b strings.Builder
	b.WriteString(field + ":\n")
	for _, n := range names {
		fmt.Fprintf(&b, "  - {name: %q, prefixes: [%s]}\n", n, prefix)
	}
	return b.String()
}

func TestLoadProfileValid(t *testing.T) {
	for _, mode := range []string{"standard", "strict"} {
		if got := testProfile(t, "networkPolicyMode: "+mode+"\n").NetworkPolicyMode; got != mode {
			t.Errorf("networkPolicyMode = %q, want %q", got, mode)
		}
	}

	both := testProfile(t, testNetworks("privateNetworks", "10.1.0.0/16", "vpn")+
		testNetworks("linkLocalNetworks", "169.254.169.254/32", "vpn"))
	if len(both.PrivateNetworks) != 1 || len(both.LinkLocalNetworks) != 1 {
		t.Errorf("one name in both spaces: %+v", both)
	}

	long := strings.Repeat("a", 63)
	names := testProfile(t, testNetworks("privateNetworks", "10.1.0.0/16", long, "a", "1-b"))
	if len(names.PrivateNetworks) != 3 {
		t.Errorf("DNS labels: %+v", names.PrivateNetworks)
	}

	whole := testProfile(t, testNetworks("linkLocalNetworks", "169.254.0.0/16", "all"))
	if len(whole.LinkLocalNetworks) != 1 {
		t.Errorf("the whole link-local block: %+v", whole.LinkLocalNetworks)
	}

	got := testProfile(t, "keptTagKeys: [b, a, a]\n").KeptTagKeys
	if want := []string{"a", "b"}; !slices.Equal(got, want) {
		t.Errorf("keptTagKeys = %q, want %q", got, want)
	}
}

func TestLoadProfileEphemeralPorts(t *testing.T) {
	for name, written := range map[string]string{
		"from above to":    "{from: 60999, to: 32768, protocol: tcp}",
		"unknown protocol": "{from: 1, to: 2, protocol: bogus}",
		"empty protocol":   `{from: 1, to: 2, protocol: ""}`,
		"no protocol":      "{from: 1, to: 2}",
	} {
		t.Run(name, func(t *testing.T) {
			testProfileRejected(t, "ephemeralPorts: "+written+"\n")
		})
	}
	if p := testProfile(t, "ephemeralPorts: {from: 32768, to: 32768, protocol: tcp}\n"); p.EphemeralPorts == nil || p.EphemeralPorts.From != 32768 || p.EphemeralPorts.To != 32768 {
		t.Errorf("single port: EphemeralPorts = %+v", p.EphemeralPorts)
	}
	for _, proto := range []string{"tcp", "udp", "all"} {
		p := testProfile(t, "ephemeralPorts: {from: 32768, to: 60999, protocol: "+proto+"}\n")
		if p.EphemeralPorts == nil || p.EphemeralPorts.From != 32768 || p.EphemeralPorts.To != 60999 {
			t.Errorf("%s: EphemeralPorts = %+v", proto, p.EphemeralPorts)
		}
	}
}

func TestLoadProfileNullToggle(t *testing.T) {
	for _, field := range []string{
		"networkPolicyEnforcement", "podSecurityGroups", "externalSNAT", "customNetworking", "ipBlockAppliesToPods",
		"subnetDiscovery",
	} {
		for _, written := range []string{field + ":\n", field + ": null\n", field + ": ~\n"} {
			testProfileRejected(t, written)
		}
	}
}

func TestLoadProfileEmptyAndWideEntries(t *testing.T) {
	tests := map[string]string{
		"empty excludeSNATCIDRs":    `excludeSNATCIDRs: [""]` + "\n",
		"empty podCIDRs":            `podCIDRs: [""]` + "\n",
		"empty notInternet":         `notInternet: [""]` + "\n",
		"empty private prefix":      "privateNetworks:\n  - {name: a, prefixes: [\"\"]}\n",
		"empty link-local prefix":   "linkLocalNetworks:\n  - {name: a, prefixes: [\"\"]}\n",
		"link-local 169.254.0.0/15": testNetworks("linkLocalNetworks", "169.254.0.0/15", "a"),
		"link-local 10.0.0.0/16":    testNetworks("linkLocalNetworks", "10.0.0.0/16", "a"),
		"Sources capitalised":       testLabProfileYAML + "Sources: {cni: admin}\n",
		"SOURCES upper case":        testLabProfileYAML + "SOURCES: {cni: admin}\n",
	}
	for name, yaml := range tests {
		t.Run(name, func(t *testing.T) {
			testProfileRejected(t, yaml)
		})
	}
}

func TestLoadProfileSizeBoundary(t *testing.T) {
	pad := func(n int) string {
		base := testLabProfileYAML + "#"
		return base + strings.Repeat("x", n-len(base)-1) + "\n"
	}
	if got := pad(1 << 20); len(got) != 1<<20 {
		t.Fatalf("fixture is %d bytes", len(got))
	}
	if _, err := inputs.LoadProfile([]byte(pad(1 << 20))); err != nil {
		t.Errorf("exactly 1 MiB: %v", err)
	}
	testProfileRejected(t, pad(1<<20+1))
}

// A bad list entry is named by its place, without the parser's own terms.
func TestLoadProfileBadCIDRIsNamed(t *testing.T) {
	for name, yaml := range map[string]string{
		"without a mask": "podCIDRs: [10.0.0.0]\n",
		"a number":       "podCIDRs: [5]\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := inputs.LoadProfile([]byte(yaml))
			if !errors.Is(err, inputs.ErrInvalidProfile) {
				t.Fatalf("error = %v, want one matching ErrInvalidProfile", err)
			}
			if !strings.Contains(err.Error(), "podCIDRs[0]") {
				t.Errorf("error %q does not name podCIDRs[0]", err)
			}
			for _, internal := range []string{"netip", "JSON"} {
				if strings.Contains(err.Error(), internal) {
					t.Errorf("error %q holds %q", err, internal)
				}
			}
		})
	}
}

// testEnvProfileMisspelt is a profile, as a flow mapping, with one field in
// another letter case; name is that field as written.
type testEnvProfileMisspelt struct{ profile, name string }

func testEnvProfileMisspeltCases() map[string]testEnvProfileMisspelt {
	const office = "prefixes: [10.1.0.0/16]"
	const imds = "prefixes: [169.254.169.254/32]"
	return map[string]testEnvProfileMisspelt{
		"toggle":                  {"{NetworkPolicyEnforcement: on}", "NetworkPolicyEnforcement"},
		"toggle with a bad value": {"{NetworkPolicyEnforcement: maybe}", "NetworkPolicyEnforcement"},
		"toggle quoted Off":       {`{ExternalSNAT: "Off"}`, "ExternalSNAT"},
		"toggle beside":           {"{networkPolicyEnforcement: on, NetworkPolicyEnforcement: off}", "NetworkPolicyEnforcement"},
		"toggle before the exact": {"{PodSecurityGroups: on, podSecurityGroups: on}", "PodSecurityGroups"},
		"text field":              {"{CNI: calico}", "CNI"},
		"text field beside":       {"{cni: calico, Cni: cilium}", "Cni"},
		"list field":              {"{podCidrs: [10.0.0.0/8]}", "podCidrs"},
		"list field beside":       {"{keptTagKeys: [a], KeptTagKeys: [b]}", "KeptTagKeys"},
		"ephemeralPorts itself":   {"{EphemeralPorts: {protocol: tcp, from: 1, to: 2}}", "EphemeralPorts"},
		"ephemeralPorts nested":   {"{ephemeralPorts: {Protocol: tcp, from: 1, to: 2}}", "Protocol"},
		"ephemeralPorts beside":   {"{ephemeralPorts: {protocol: tcp, from: 1, From: 2, to: 3}}", "From"},
		"private network":         {"{privateNetworks: [{Name: office, " + office + "}]}", "Name"},
		"private network beside":  {"{privateNetworks: [{name: office, Name: vpn, " + office + "}]}", "Name"},
		"private prefixes beside": {"{privateNetworks: [{name: office, " + office + ", Prefixes: [10.2.0.0/16]}]}", "Prefixes"},
		"link-local network":      {"{linkLocalNetworks: [{Name: imds, " + imds + "}]}", "Name"},
		"link-local beside":       {"{linkLocalNetworks: [{name: imds, " + imds + ", PREFIXES: []}]}", "PREFIXES"},
		"node group":              {"{nodeGroups: [{name: a, subnets: [], SecurityGroups: []}]}", "SecurityGroups"},
		"node group beside":       {"{nodeGroups: [{name: a, Name: b}]}", "Name"},
		"taint in a node group":   {"{nodeGroups: [{name: a, taints: [{Key: k, effect: NoSchedule}]}]}", "Key"},
	}
}

func TestLoadProfileFieldNamesAreExact(t *testing.T) {
	for name, c := range testEnvProfileMisspeltCases() {
		t.Run(name, func(t *testing.T) {
			_, err := inputs.LoadProfile([]byte(c.profile + "\n"))
			if !errors.Is(err, inputs.ErrInvalidProfile) {
				t.Fatalf("error = %v, want one matching ErrInvalidProfile\n%s", err, c.profile)
			}
			if !strings.Contains(err.Error(), c.name) {
				t.Errorf("error %q does not name %q", err, c.name)
			}
		})
	}
}

// Keys of a map are data, not field names, so their case is free.
func TestLoadProfileMapKeysKeepTheirCase(t *testing.T) {
	p := testProfile(t, "namespaceLabels: {Payments: {Tier: backend}}\n"+
		"nodeGroups: [{name: a, labels: {Name: x, name: z}}]\n")
	if p.NamespaceLabels["Payments"]["Tier"] != "backend" {
		t.Errorf("NamespaceLabels = %v", p.NamespaceLabels)
	}
	if len(p.NodeGroups) != 1 || p.NodeGroups[0].Labels["Name"] != "x" || p.NodeGroups[0].Labels["name"] != "z" {
		t.Errorf("NodeGroups = %+v", p.NodeGroups)
	}
}

// testExclusionMessage is what a profile with externalSNAT off and no
// exclusion list is refused with.
const testExclusionMessage = "externalSNAT is off: excludeSNATCIDRs must be written too, [] for none"

func TestLoadProfileExclusionListRequired(t *testing.T) {
	for _, off := range []string{"off", "false", "no", `"off"`} {
		for name, list := range map[string]string{
			"absent":      "",
			"nothing":     "excludeSNATCIDRs:\n",
			"null":        "excludeSNATCIDRs: null\n",
			"tilde":       "excludeSNATCIDRs: ~\n",
			"other field": "podCIDRs: []\n",
		} {
			t.Run(off+"/"+name, func(t *testing.T) {
				_, err := inputs.LoadProfile([]byte("externalSNAT: " + off + "\n" + list))
				if !errors.Is(err, inputs.ErrInvalidProfile) {
					t.Fatalf("error = %v, want one matching ErrInvalidProfile", err)
				}
				if !strings.Contains(err.Error(), testExclusionMessage) {
					t.Errorf("error %q lacks %q", err, testExclusionMessage)
				}
			})
		}
	}
}

func TestLoadProfileExclusionListAccepted(t *testing.T) {
	list := []netip.Prefix{netip.MustParsePrefix("10.50.0.0/16")}
	tests := []struct {
		name, yaml string
		snat       model.Toggle
		list       []netip.Prefix
	}{
		{"off with an empty list", "externalSNAT: off\nexcludeSNATCIDRs: []\n", model.ToggleOff, nil},
		{"off with a list", "externalSNAT: off\nexcludeSNATCIDRs: [10.50.0.0/16]\n", model.ToggleOff, list},
		{"list before off", "excludeSNATCIDRs: [10.50.0.0/16]\nexternalSNAT: off\n", model.ToggleOff, list},
		{"on without a list", "externalSNAT: on\n", model.ToggleOn, nil},
		{"unknown without a list", `externalSNAT: ""` + "\n", model.ToggleUnknown, nil},
		{"a list without the setting", "excludeSNATCIDRs: [10.50.0.0/16]\n", model.ToggleUnknown, list},
		{"an empty list without the setting", "excludeSNATCIDRs: []\n", model.ToggleUnknown, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := testProfile(t, tt.yaml)
			if p.ExternalSNAT != tt.snat || !slices.Equal(p.ExcludeSNATCIDRs, tt.list) {
				t.Errorf("externalSNAT %q, excludeSNATCIDRs %v, want %q, %v", p.ExternalSNAT, p.ExcludeSNATCIDRs, tt.snat, tt.list)
			}
		})
	}
}
