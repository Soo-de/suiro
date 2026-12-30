package model_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

type wantAddress struct {
	Primary          *bool
	PrivateIpAddress string
	Association      *struct{ PublicIp string }
}

type wantInterfaceBody struct {
	PrivateIpAddresses []wantAddress
	Ipv4Prefixes       []struct{ Ipv4Prefix string }
	TagSet             []tag
}

func testInterfaceBody(t *testing.T, body []byte) wantInterfaceBody {
	t.Helper()
	var v wantInterfaceBody
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return v
}

// testAddresses writes each address as "ip" or "ip+public".
func testAddresses(v wantInterfaceBody) []string {
	var out []string
	for _, a := range v.PrivateIpAddresses {
		s := a.PrivateIpAddress
		if a.Association != nil && a.Association.PublicIp != "" {
			s += "+" + a.Association.PublicIp
		}
		out = append(out, s)
	}
	return out
}

func testENI(tags string, addresses string) []byte {
	return []byte(`{"NetworkInterfaceId":"eni-0abc","PrivateIpAddresses":[` + addresses + `],` +
		`"Ipv4Prefixes":[{"Ipv4Prefix":"10.0.1.16/28"}],"TagSet":[` + tags + `]}`)
}

func TestReduceBodyPodAddresses(t *testing.T) {
	const (
		nodeTag    = `{"Key":"node.k8s.amazonaws.com/instance_id","Value":"i-0abc"}`
		clusterTag = `{"Key":"cluster.k8s.amazonaws.com/name","Value":"another-cluster"}`
		primary    = `{"Primary":true,"PrivateIpAddress":"10.0.1.10"}`
		secondary  = `{"Primary":false,"PrivateIpAddress":"10.0.1.11"},{"Primary":false,"PrivateIpAddress":"10.0.1.12"},` +
			`{"Primary":false,"PrivateIpAddress":"10.0.1.13"}`
		public = `{"Primary":false,"PrivateIpAddress":"10.0.1.14","Association":{"PublicIp":"198.51.100.9"}}`
		noFlag = `{"PrivateIpAddress":"10.0.1.15"}`
	)
	all := []string{"10.0.1.10", "10.0.1.11", "10.0.1.12", "10.0.1.13"}
	tests := []struct {
		name      string
		tags      string
		addresses string
		want      []string
		prefixes  int
	}{
		{"tagged keeps the primary", nodeTag, primary + "," + secondary, []string{"10.0.1.10"}, 0},
		{"tagged node of another cluster", nodeTag + "," + clusterTag, primary + "," + secondary, []string{"10.0.1.10"}, 0},
		{"tagged, primary listed last", nodeTag, secondary + "," + primary, []string{"10.0.1.10"}, 0},
		{"tagged keeps public secondaries", nodeTag, primary + "," + secondary + "," + public, []string{"10.0.1.10", "10.0.1.14+198.51.100.9"}, 0},
		{"untagged keeps everything", "", primary + "," + secondary, all, 1},
		{"cluster tag alone does not reduce", clusterTag, primary + "," + secondary, all, 1},
		{"tagged without a primary", nodeTag, secondary, all[1:], 1},
		{"tagged with no Primary field", nodeTag, noFlag + "," + secondary, append([]string{"10.0.1.15"}, all[1:]...), 1},
		{"untagged without a primary", "", secondary, all[1:], 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := testInterfaceBody(t, reduce(t, model.KindNetworkInterface, testENI(tt.tags, tt.addresses)))
			if a := testAddresses(got); !slices.Equal(a, tt.want) {
				t.Errorf("addresses = %q, want %q", a, tt.want)
			}
			if len(got.Ipv4Prefixes) != tt.prefixes {
				t.Errorf("prefixes = %v, want %d", got.Ipv4Prefixes, tt.prefixes)
			}
			hasNode := slices.ContainsFunc(got.TagSet, func(x tag) bool { return x.Key == "node.k8s.amazonaws.com/instance_id" })
			if want := strings.Contains(tt.tags, "instance_id"); hasNode != want {
				t.Errorf("node tag kept = %v, want %v", hasNode, want)
			}
		})
	}
}

func TestReduceBodyKeyPrefix(t *testing.T) {
	const prefix, cluster = "cni.networking.k8s.aws/cluster/", "kubernetes.io/cluster/"
	tests := []struct {
		name  string
		kind  model.ObjectKind
		field string
		in    []tag
		want  []tag
	}{
		{"subnet prefix", model.KindSubnet, "Tags", []tag{{prefix + "prod", "shared"}, {"x-" + prefix + "prod", "s"}, {prefix, "1"}},
			[]tag{{prefix + "prod", "shared"}, {prefix, "1"}}},
		{"subnet nothing matches", model.KindSubnet, "Tags", []tag{{"team", "a"}, {"x/" + prefix + "p", "b"}}, []tag{}},
		{"subnet role key is exact", model.KindSubnet, "Tags", []tag{{"kubernetes.io/role/cni-x", "1"}, {"kubernetes.io/role/cni", "0"}},
			[]tag{{"kubernetes.io/role/cni", "0"}}},
		{"instance prefix", model.KindInstance, "Tags", []tag{{cluster + "prod", "owned"}, {"a/" + cluster + "prod", "s"}, {"kubernetes.io/clusters", "s"}},
			[]tag{{cluster + "prod", "owned"}}},
		{"instance nothing matches", model.KindInstance, "Tags", []tag{{"team", "a"}}, []tag{}},
		{"interface nothing matches", model.KindNetworkInterface, "TagSet", []tag{{"Name", "a"}}, []tag{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := reduce(t, tt.kind, mustJSON(t, map[string]any{tt.field: tt.in}))
			want := mustJSON(t, map[string]any{tt.field: tt.want})
			checkReduced(t, tt.kind, got, want)
		})
	}
}

func TestReduceBodyEKSDescription(t *testing.T) {
	name100 := strings.Repeat("a", 100)
	tests := []struct {
		description string
		kept        bool
	}{
		{"Amazon EKS prod", true},
		{"Amazon EKS p", true},
		{"Amazon EKS 1prod", true},
		{"Amazon EKS Prod_eu-1", true},
		{"Amazon EKS " + name100, true},
		{"Amazon EKS c-1234567890123", true},
		{"Amazon EKS " + name100 + "a", false},
		{"Amazon EKS ", false},
		{"Amazon EKS -prod", false},
		{"Amazon EKS _prod", false},
		{"Amazon EKS pr.od", false},
		{"Amazon EKS prod extra", false},
		{"Amazon EKS prod\nsecret", false},
		{"note: Amazon EKS prod", false},
		{"amazon eks prod", false},
		{"Amazon EKS 123456789012", false},
		{"Amazon EKS prod-123456789012", false},
		{"Amazon EKS prod_123456789012_eu", false},
		{"Amazon EKS prod-1234-5678-9012", false},
	}
	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			in := mustJSON(t, map[string]any{"NetworkInterfaceId": "eni-0abc", "Description": tt.description})
			want := map[string]any{"NetworkInterfaceId": "eni-0abc"}
			if tt.kept {
				want["Description"] = tt.description
			}
			checkReduced(t, model.KindNetworkInterface, in, mustJSON(t, want))
		})
	}
}

// Criterion 9.
func TestReasonsAWSAdapterCodes(t *testing.T) {
	tests := []struct {
		code  model.ReasonCode
		value string
		level model.ReasonLevel
		scope model.ReasonScope
	}{
		{model.ReasonInterfaceUseUnknown, "interface-use-unknown", model.LevelWarning, model.ScopeNone},
		{model.ReasonAddonConfigurationUnreadable, "addon-configuration-unreadable", model.LevelWarning, model.ScopeNone},
		{model.ReasonGatewayRouteTable, "gateway-route-table", model.LevelGate, model.ScopeStep},
		{model.ReasonNodeUnconfirmed, "node-unconfirmed", model.LevelWarning, model.ScopeNone},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			if string(tt.code) != tt.value {
				t.Errorf("code = %q, want %q", tt.code, tt.value)
			}
			spec, ok := model.Reasons()[tt.code]
			if !ok {
				t.Fatal("no row in Reasons")
			}
			if spec.Level != tt.level || spec.Scope != tt.scope || !slices.Equal(spec.RaisedBy, []model.Producer{model.ProducerAdapter}) {
				t.Errorf("row = %+v, want level %q scope %q raised by the adapter", spec, tt.level, tt.scope)
			}
		})
	}
}

// Criteria 10 and 11.
func TestFragmentValidateAWSFields(t *testing.T) {
	subnet := func(use model.PodUse) func(f *model.Fragment) {
		return func(f *model.Fragment) {
			f.Network.Subnets = []model.Subnet{{ID: "subnet-a", VPC: "vpc-0abc", PodUse: use}}
		}
	}
	placed := func(interfaces, subnets []string) func(f *model.Fragment) {
		return func(f *model.Fragment) {
			f.Resources[0].Interfaces, f.Resources[0].Subnets = interfaces, subnets
		}
	}
	runFragments(t, true, []fragmentChange{
		{"unknown interface", func(f *model.Fragment) { f.Network.Interfaces[0].Kind = "unknown" }},
		{"untagged subnet", subnet("")},
		{"included subnet", subnet("included")},
		{"excluded subnet", subnet("excluded")},
		{"other cluster subnet", subnet("other-cluster")},
		{"discovery unknown", func(f *model.Fragment) { f.Profile.SubnetDiscovery = "" }},
		{"discovery on", func(f *model.Fragment) { f.Profile.SubnetDiscovery = model.ToggleOn }},
		{"discovery off", func(f *model.Fragment) { f.Profile.SubnetDiscovery = model.ToggleOff }},
		{"interfaces only", placed([]string{"eni-0abc"}, nil)},
		{"interfaces and empty subnets", placed([]string{"eni-0abc"}, []string{})},
		{"subnets only", placed(nil, []string{"subnet-a"})},
		{"subnets and empty interfaces", placed([]string{}, []string{"subnet-a", "subnet-b"})},
		{"subnets and security groups", func(f *model.Fragment) {
			placed([]string{}, []string{"subnet-a"})(f)
			f.Resources[0].SecurityGroups = []string{"sg-0abc"}
		}},
	})
	runFragments(t, false, []fragmentChange{
		{"other pod use", subnet("bogus")},
		{"pod use in another case", subnet("Included")},
		{"discovery no toggle", func(f *model.Fragment) { f.Profile.SubnetDiscovery = "bogus" }},
		{"both", placed([]string{"eni-0abc"}, []string{"subnet-a"})},
		{"neither, nil", placed(nil, nil)},
		{"neither, empty", placed([]string{}, []string{})},
	})
}

// Criterion 13: an unset field is not written, so it cannot reach a hash.
func TestUnsetAWSFieldsAreOmitted(t *testing.T) {
	tests := []struct {
		value any
		keys  []string
	}{
		{model.Interface{}, []string{"podAddresses", "nodeGroup"}},
		{model.Subnet{}, []string{"podUse"}},
		{model.Resource{}, []string{"subnets", "securityGroups"}},
		{model.NodeGroup{}, []string{"complete"}},
		{model.ClusterProfile{}, []string{"cniVersion", "subnetDiscovery", "fargateProfiles"}},
		{model.ClusterProfile{FargateProfiles: []model.FargateProfile{}}, []string{"fargateProfiles"}},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%T", tt.value), func(t *testing.T) {
			var got map[string]json.RawMessage
			if err := json.Unmarshal(mustJSON(t, tt.value), &got); err != nil {
				t.Fatal(err)
			}
			for _, key := range tt.keys {
				if v, ok := got[key]; ok {
					t.Errorf("unset %q is written as %s", key, v)
				}
			}
		})
	}
}

func TestComputeFingerprintAWSFields(t *testing.T) {
	want := mustFingerprint(t, fingerprintBundle(), fingerprintLimits())
	unset := fingerprintBundle()
	unset.Profile.FargateProfiles = []model.FargateProfile{}
	unset.Profile.CNIVersion, unset.Profile.SubnetDiscovery = "", ""
	unset.Profile.NodeGroups[0].Complete = false
	if got := mustFingerprint(t, unset, fingerprintLimits()); got != want {
		t.Errorf("unset fields give %s, want %s", got, want)
	}
	for _, tt := range []bundleChange{
		{"CNI version", func(b *model.Bundle) { b.Profile.CNIVersion = "v1.23.3-eksbuild.2" }},
		{"subnet discovery", func(b *model.Bundle) { b.Profile.SubnetDiscovery = model.ToggleOff }},
		{"Fargate profile", func(b *model.Bundle) { b.Profile.FargateProfiles = []model.FargateProfile{{Name: "a"}} }},
		{"complete node group", func(b *model.Bundle) { b.Profile.NodeGroups[0].Complete = true }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := fingerprintBundle()
			tt.change(&b)
			if got := mustFingerprint(t, b, fingerprintLimits()); got == want {
				t.Errorf("fingerprint unchanged: %s", got)
			}
		})
	}
}
