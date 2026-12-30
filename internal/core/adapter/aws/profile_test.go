package aws_test

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

const testCNIVersion = "v1.23.3-eksbuild.2"

// testAddonObj is the VPC CNI add-on; configuration is the ConfigurationValues
// string AWS returns, "" for none.
func testAddonObj(configuration string) model.Object {
	body := testMap{"AddonVersion": testCNIVersion}
	if configuration != "" {
		body["ConfigurationValues"] = configuration
	}
	return testObj(model.KindEKSAddon, "vpc-cni", body)
}

// testProfileRun translates a VPC, a cluster and the add-on.
func testProfileRun(t *testing.T, addon model.Object) (model.ClusterProfile, model.Fragment) {
	t.Helper()
	f := testRun(t, testVPC(testVPCID, "10.0.0.0/16"), testClusterObj(nil), addon)
	if f.Profile == nil {
		t.Fatalf("no profile: %s", testJSON(t, f))
	}
	return *f.Profile, f
}

// testBaseProfile is what an add-on that states no setting reveals.
func testBaseProfile() model.ClusterProfile {
	return model.ClusterProfile{CNI: "vpc-cni", CNIVersion: testCNIVersion, PodCIDRs: testPrefixes("10.0.0.0/16")}
}

// Criterion 38.
func TestProfileWithoutAddon(t *testing.T) {
	f := testRun(t, testVPC(testVPCID, "10.0.0.0/16"), testClusterObj(nil))
	testWantProblems(t, f)
	if p := f.Profile; p != nil {
		testEqual(t, "profile", p, model.ClusterProfile{})
		t.Errorf("Profile is set although nothing is revealed: %s", testJSON(t, p))
	}
}

// Criterion 38: nothing is defaulted.
func TestProfileSaysNothing(t *testing.T) {
	for _, configuration := range []string{"", "{}", `{"env":{}}`, `{"env":{"ENABLE_PREFIX_DELEGATION":"true","WARM_ENI_TARGET":"1"}}`} {
		p, f := testProfileRun(t, testAddonObj(configuration))
		testWantProblems(t, f)
		testEqual(t, configuration, p, testBaseProfile())
		if p.ExcludeSNATCIDRs != nil {
			t.Errorf("%q: ExcludeSNATCIDRs = %v, want nil", configuration, p.ExcludeSNATCIDRs)
		}
	}
}

// Criterion 38.
func TestProfileSettings(t *testing.T) {
	cases := map[string]struct {
		configuration string
		set           func(p *model.ClusterProfile)
	}{
		"enforcement string":  {`{"enableNetworkPolicy":"true"}`, func(p *model.ClusterProfile) { p.NetworkPolicyEnforcement = model.ToggleOn }},
		"enforcement boolean": {`{"enableNetworkPolicy":true}`, func(p *model.ClusterProfile) { p.NetworkPolicyEnforcement = model.ToggleOn }},
		"enforcement off":     {`{"enableNetworkPolicy":false}`, func(*model.ClusterProfile) {}},
		"enforcement off str": {`{"enableNetworkPolicy":"false"}`, func(*model.ClusterProfile) {}},
		"enforcement YAML":    {"enableNetworkPolicy: \"true\"\n", func(p *model.ClusterProfile) { p.NetworkPolicyEnforcement = model.ToggleOn }},
		"mode strict":         {`{"env":{"NETWORK_POLICY_ENFORCING_MODE":"strict"}}`, func(p *model.ClusterProfile) { p.NetworkPolicyMode = "strict" }},
		"mode standard":       {`{"env":{"NETWORK_POLICY_ENFORCING_MODE":"standard"}}`, func(p *model.ClusterProfile) { p.NetworkPolicyMode = "standard" }},
		"booleans as strings, on": {
			`{"env":{"ENABLE_POD_ENI":"true","AWS_VPC_K8S_CNI_EXTERNALSNAT":"1","AWS_VPC_K8S_CNI_CUSTOM_NETWORK_CFG":"TRUE","ENABLE_SUBNET_DISCOVERY":"t"}}`,
			func(p *model.ClusterProfile) {
				p.PodSecurityGroups, p.ExternalSNAT, p.CustomNetworking, p.SubnetDiscovery = model.ToggleOn, model.ToggleOn, model.ToggleOn, model.ToggleOn
			},
		},
		"booleans as strings, off": {
			`{"env":{"ENABLE_POD_ENI":"false","AWS_VPC_K8S_CNI_EXTERNALSNAT":"0","AWS_VPC_K8S_CNI_CUSTOM_NETWORK_CFG":"False","ENABLE_SUBNET_DISCOVERY":"F"}}`,
			func(p *model.ClusterProfile) {
				p.PodSecurityGroups, p.ExternalSNAT, p.CustomNetworking, p.SubnetDiscovery = model.ToggleOff, model.ToggleOff, model.ToggleOff, model.ToggleOff
			},
		},
		"JSON booleans": {
			`{"env":{"ENABLE_POD_ENI":true,"AWS_VPC_K8S_CNI_EXTERNALSNAT":false,"AWS_VPC_K8S_CNI_CUSTOM_NETWORK_CFG":true,"ENABLE_SUBNET_DISCOVERY":false}}`,
			func(p *model.ClusterProfile) {
				p.PodSecurityGroups, p.ExternalSNAT, p.CustomNetworking, p.SubnetDiscovery = model.ToggleOn, model.ToggleOff, model.ToggleOn, model.ToggleOff
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p, f := testProfileRun(t, testAddonObj(c.configuration))
			testWantProblems(t, f)
			want := testBaseProfile()
			c.set(&want)
			testEqual(t, "profile", p, want)
		})
	}
}

func testUnreadable(path string) testProblem {
	return testProblemOf(model.ReasonAddonConfigurationUnreadable, model.KindEKSAddon, "vpc-cni", path)
}

// Criterion 39.
func TestProfileNullConfiguration(t *testing.T) {
	for name, addon := range map[string]model.Object{
		"does not parse": testAddonObj("not: [valid"),
		"not an object":  testAddonObj(`["a"]`),
		"null":           testRaw(model.KindEKSAddon, "vpc-cni", `{"AddonName":"vpc-cni","AddonVersion":"`+testCNIVersion+`","ConfigurationValues":null}`),
	} {
		t.Run(name, func(t *testing.T) {
			p, f := testProfileRun(t, addon)
			testWantProblems(t, f, testUnreadable("ConfigurationValues"))
			testEqual(t, "profile", p, testBaseProfile())
		})
	}
}

// Criteria 39 and 43: one bad value leaves its setting unknown and the others
// stated.
func TestProfileUnreadableValue(t *testing.T) {
	const (
		enforcement = `"enableNetworkPolicy":"true"`
		pod         = `"ENABLE_POD_ENI":"true"`
		snat        = `"AWS_VPC_K8S_CNI_EXTERNALSNAT":"true"`
	)
	cases := []struct {
		name, key, value string
	}{
		{"word", "ENABLE_POD_ENI", `"maybe"`},
		{"number", "ENABLE_POD_ENI", `3`},
		{"null", "ENABLE_POD_ENI", `null`},
		{"object", "ENABLE_POD_ENI", `{}`},
		{"snat word", "AWS_VPC_K8S_CNI_EXTERNALSNAT", `"yes"`},
		{"custom networking", "AWS_VPC_K8S_CNI_CUSTOM_NETWORK_CFG", `"on"`},
		{"subnet discovery", "ENABLE_SUBNET_DISCOVERY", `[]`},
		{"mode", "NETWORK_POLICY_ENFORCING_MODE", `"fast"`},
		{"mode case", "NETWORK_POLICY_ENFORCING_MODE", `"Strict"`},
		{"mode boolean", "NETWORK_POLICY_ENFORCING_MODE", `true`},
		{"CIDRs with an empty entry", "AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS", `"10.0.0.0/8,,192.168.0.0/16"`},
		{"CIDRs with a trailing comma", "AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS", `"10.0.0.0/8,"`},
		{"CIDRs with IPv6", "AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS", `"10.0.0.0/8,2001:db8::/32"`},
		{"an address for a CIDR", "AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS", `"10.0.0.1"`},
		{"CIDRs as a number", "AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS", `8`},
		{"CIDRs null", "AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS", `null`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The bad value takes the place of a good one of the same key.
			env := `"` + c.key + `":` + c.value
			for _, good := range []struct{ key, pair string }{{"ENABLE_POD_ENI", pod}, {"AWS_VPC_K8S_CNI_EXTERNALSNAT", snat}} {
				if c.key != good.key {
					env += "," + good.pair
				}
			}
			p, f := testProfileRun(t, testAddonObj(`{`+enforcement+`,"env":{`+env+`}}`))
			testWantProblems(t, f, testUnreadable("ConfigurationValues.env."+c.key))
			want := testBaseProfile()
			want.NetworkPolicyEnforcement = model.ToggleOn
			if c.key != "ENABLE_POD_ENI" {
				want.PodSecurityGroups = model.ToggleOn
			}
			if c.key != "AWS_VPC_K8S_CNI_EXTERNALSNAT" {
				want.ExternalSNAT = model.ToggleOn
			}
			testEqual(t, "profile", p, want)
		})
	}

	t.Run("enableNetworkPolicy", func(t *testing.T) {
		p, f := testProfileRun(t, testAddonObj(`{"enableNetworkPolicy":"yes","env":{`+pod+`}}`))
		testWantProblems(t, f, testUnreadable("ConfigurationValues.enableNetworkPolicy"))
		want := testBaseProfile()
		want.PodSecurityGroups = model.ToggleOn
		testEqual(t, "profile", p, want)
	})
}

// Criterion 43: a configuration, or an env, that is not an object.
func TestProfileConfigurationOfAnotherForm(t *testing.T) {
	cases := []struct {
		name, configuration, locator string
		enforcement                  model.Toggle
	}{
		{"string", `"abc"`, "ConfigurationValues", model.ToggleUnknown},
		{"number", `5`, "ConfigurationValues", model.ToggleUnknown},
		{"boolean", `true`, "ConfigurationValues", model.ToggleUnknown},
		{"list", `["a"]`, "ConfigurationValues", model.ToggleUnknown},
		{"env string", `{"enableNetworkPolicy":true,"env":"abc"}`, "ConfigurationValues.env", model.ToggleOn},
		{"env number", `{"enableNetworkPolicy":true,"env":5}`, "ConfigurationValues.env", model.ToggleOn},
		{"env list", `{"enableNetworkPolicy":true,"env":[]}`, "ConfigurationValues.env", model.ToggleOn},
		{"env null", `{"enableNetworkPolicy":true,"env":null}`, "ConfigurationValues.env", model.ToggleOn},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, f := testProfileRun(t, testRaw(model.KindEKSAddon, "vpc-cni",
				`{"AddonName":"vpc-cni","AddonVersion":"`+testCNIVersion+`","ConfigurationValues":`+c.configuration+`}`))
			testWantProblems(t, f, testUnreadable(c.locator))
			want := testBaseProfile()
			want.NetworkPolicyEnforcement = c.enforcement
			testEqual(t, "profile", p, want)
		})
	}
}

// Criterion 40.
func TestProfileExcludeSNATCIDRs(t *testing.T) {
	cases := map[string]struct {
		value string
		want  []string
	}{
		"empty":  {"", []string{}},
		"one":    {"10.0.0.0/8", []string{"10.0.0.0/8"}},
		"spaces": {" 192.168.0.0/16 , 10.0.0.0/8", []string{"10.0.0.0/8", "192.168.0.0/16"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p, f := testProfileRun(t, testAddonObj(`{"env":{"AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS":"`+c.value+`"}}`))
			testWantProblems(t, f)
			// A stated list is never nil, even when empty.
			if p.ExcludeSNATCIDRs == nil {
				t.Fatal("ExcludeSNATCIDRs is nil")
			}
			want := testPrefixes(c.want...)
			if len(p.ExcludeSNATCIDRs) != len(want) {
				t.Fatalf("ExcludeSNATCIDRs = %v, want %v", p.ExcludeSNATCIDRs, want)
			}
			for i := range want {
				if p.ExcludeSNATCIDRs[i] != want[i] {
					t.Errorf("ExcludeSNATCIDRs = %v, want %v", p.ExcludeSNATCIDRs, want)
				}
			}
		})
	}
}

// Criteria 38 and 43: pod CIDRs are the VPC's, with the add-on only.
func TestProfilePodCIDRs(t *testing.T) {
	f := testRun(t,
		testObj(model.KindVPC, testVPCID, testMap{
			"CidrBlock": "10.1.0.0/16", "CidrBlockAssociationSet": testEach("CidrBlock", "10.1.0.0/16", "10.0.0.0/16"),
		}),
		testClusterObj(nil), testAddonObj(""))
	if f.Profile == nil {
		t.Fatal("no profile")
	}
	testEqual(t, "podCIDRs", f.Profile.PodCIDRs, testPrefixes("10.0.0.0/16", "10.1.0.0/16"))
}

// Criterion 38: without the add-on, node groups reveal no pod CIDRs.
func TestProfileNodeGroupsWithoutAddon(t *testing.T) {
	f := testRun(t, testVPC(testVPCID, "10.0.0.0/16"), testClusterObj(nil), testAppGroup(nil))
	testWantProblems(t, f)
	testWantNames(t, f, "app")
	if p := f.Profile; p == nil || p.PodCIDRs != nil || p.CNI != "" {
		t.Errorf("profile = %s, want no CNI and no pod CIDRs", testJSON(t, p))
	}
}

// Criteria 38 and 43: only the VPC CNI add-on is read.
func TestProfileOtherAddon(t *testing.T) {
	f := testRun(t, testObj(model.KindEKSAddon, "coredns", testMap{
		"AddonVersion": "v1", "ConfigurationValues": `{"enableNetworkPolicy":"true"}`,
	}))
	testWantProblems(t, f, testProblemOf(model.ReasonKindUnrecognized, model.KindEKSAddon, "coredns", ""))
	if f.Profile != nil {
		t.Errorf("Profile = %s, want nil", testJSON(t, f.Profile))
	}
}

// Criterion 41.
func TestProfileIPv6Cluster(t *testing.T) {
	cluster := testClusterObj(testMap{"KubernetesNetworkConfig": testMap{"IpFamily": "ipv6"}})
	want := testProblem{model.ReasonIPFamilyUnsupported, string(testSource), ""}

	f := testRun(t, testVPC(testVPCID, "10.0.0.0/16"), cluster, testAddonObj(""))
	testWantProblems(t, f, want)
	if f.Profile == nil || f.Profile.PodCIDRs != nil || f.Profile.CNI != "vpc-cni" {
		t.Errorf("profile = %s, want the CNI and no pod CIDRs", testJSON(t, f.Profile))
	}
	if len(f.Problems) == 1 && (f.Problems[0].Origin == nil || *f.Problems[0].Origin != testOrigin(testCluster)) {
		t.Errorf("origin = %+v, want the cluster's", f.Problems[0].Origin)
	}

	testWantProblems(t, testRun(t, cluster), want)

	four := testRun(t, testClusterObj(testMap{"KubernetesNetworkConfig": testMap{"IpFamily": "ipv4"}}))
	testWantProblems(t, four)
}

// Criterion 41.
func TestFargateProfiles(t *testing.T) {
	profile := func(name string, selectors ...testMap) model.Object {
		return testObj(model.KindFargateProfile, name, testMap{"ClusterName": testCluster, "Selectors": testList(selectors...)})
	}
	f := testRun(t, testClusterObj(nil),
		profile("web", testMap{"Namespace": "web-*", "Labels": testMap{"tier": "?"}}, testMap{"Namespace": "batch"}),
		profile("api", testMap{"Namespace": "api"}),
	)
	testWantProblems(t, f)
	if f.Profile == nil {
		t.Fatal("no profile")
	}
	testEqual(t, "fargate", f.Profile.FargateProfiles, []model.FargateProfile{
		{Name: "api", Selectors: []model.FargateSelector{{Namespace: "api"}}},
		{Name: "web", Selectors: []model.FargateSelector{
			{Namespace: "web-*", Labels: map[string]string{"tier": "?"}},
			{Namespace: "batch"},
		}},
	})
}
