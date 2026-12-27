package core_test

import (
	"cmp"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

func pfx(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, p := range s {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

func union(lists ...[]netip.Prefix) []netip.Prefix { return slices.Concat(lists...) }

// less is the fewest prefixes covering the addresses of from outside of.
func less(from []netip.Prefix, of ...[]netip.Prefix) []netip.Prefix {
	space := sets.NewIntervalSpace()
	return space.Addrs(from...).Diff(space.Addrs(union(of...)...)).Prefixes()
}

func both(a, b []netip.Prefix) []netip.Prefix {
	space := sets.NewIntervalSpace()
	return space.Addrs(a...).Intersect(space.Addrs(b...)).Prefixes()
}

var everything = pfx("0.0.0.0/0")

func keys(a testutil.Listed) []model.EndpointKey {
	out := make([]model.EndpointKey, len(a.Endpoints))
	for i, e := range a.Endpoints {
		out[i] = e.Key
	}
	return out
}

// wantClasses checks the names and addresses of an endpoint's classes, in
// order.
func wantClasses(t *testing.T, a testutil.Listed, key model.EndpointKey, expected ...[]netip.Prefix) {
	t.Helper()
	e := endpoint(t, a, key)
	if len(e.Classes) != len(expected) {
		t.Errorf("%s: %d classes %+v, want %d", key, len(e.Classes), e.Classes, len(expected))
		return
	}
	for i, want := range expected {
		c := e.Classes[i]
		name := string(key)
		if len(expected) > 1 {
			name += " " + want[0].String()
		}
		if c.Name != name || !slices.Equal(c.Addresses, want) {
			t.Errorf("%s class %d: %q %v, want %q %v", key, i, c.Name, c.Addresses, name, want)
		}
		if c.NodeGroup != "" || c.Subnet != "" || c.PublicAddress || len(c.SecurityGroups) != 0 {
			t.Errorf("%s class %d has a placement: %+v", key, i, c)
		}
	}
}

func TestWorkloadEndpoints(t *testing.T) {
	cron := `apiVersion: batch/v1
kind: CronJob
metadata: {name: nightly, namespace: default}
spec: {jobTemplate: {spec: {template: {metadata: {labels: {app: nightly}}, spec: {containers: [{name: app}]}}}}}`
	pod := `apiVersion: v1
kind: Pod
metadata: {name: lone, namespace: other, labels: {app: lone}}
spec: {containers: [{name: app}]}`
	b := app(t, testutil.LabProfile(), deploy("default", "web", "tier: front", ""), cron, pod)
	a := analyze(t, b)

	web := dep("default", "web")
	expected := []model.EndpointKey{
		model.EndpointExternalPrivate, model.EndpointInternet,
		web, "k8s:batch/CronJob/default/nightly", "k8s:core/Pod/other/lone", model.EndpointLinkLocal,
	}
	if !slices.Equal(keys(a), expected) {
		t.Fatalf("endpoints %v, want %v", keys(a), expected)
	}
	e := endpoint(t, a, web)
	wanted := model.Endpoint{
		Key: web, Kind: model.EndpointKindWorkload, Name: "web", Namespace: "default",
		Labels:  map[string]string{"app": "web", "tier": "front"},
		Classes: []model.PlacementClass{{Name: model.ClassCluster, Addresses: pfx("10.244.0.0/16")}},
		Source:  appSource, Object: model.ObjectKey(web),
	}
	if len(e.Services) == 0 {
		e.Services = nil
	}
	if !reflect.DeepEqual(e, wanted) {
		t.Errorf("endpoint %+v, want %+v", e, wanted)
	}
	lone := endpoint(t, a, "k8s:core/Pod/other/lone")
	if lone.Kind != model.EndpointKindWorkload || lone.Name != "lone" || lone.Namespace != "other" {
		t.Errorf("standalone pod endpoint %+v", lone)
	}
}

func TestUnknownPodCIDRs(t *testing.T) {
	a := runWith(t, model.ClusterProfile{}, deploy("default", "web", "", ""))
	c := endpoint(t, a, dep("default", "web")).Classes
	if len(c) != 1 || c[0].Name != model.ClassCluster || c[0].Addresses == nil || len(c[0].Addresses) != 0 {
		t.Errorf("classes %#v, want one cluster class with empty, non-nil addresses", c)
	}
}

func TestNetworkEndpoints(t *testing.T) {
	special, private := model.SpecialPurposeIPv4(), model.PrivateIPv4()
	linkLocal := pfx("169.254.0.0/16")

	t.Run("always present without workloads", func(t *testing.T) {
		a := analyze(t, testutil.NewBundle("lab").Build(t))
		expected := []model.EndpointKey{model.EndpointExternalPrivate, model.EndpointInternet, model.EndpointLinkLocal}
		if !slices.Equal(keys(a), expected) {
			t.Fatalf("endpoints %v, want %v", keys(a), expected)
		}
		kinds := []model.EndpointKind{model.EndpointKindExternalPrivate, model.EndpointKindInternet,
			model.EndpointKindLinkLocal}
		for i, e := range a.Endpoints {
			if e.Kind != kinds[i] {
				t.Errorf("%s: kind %s, want %s", e.Key, e.Kind, kinds[i])
			}
		}
		wantClasses(t, a, model.EndpointInternet, less(everything, special))
		wantClasses(t, a, model.EndpointExternalPrivate, less(private))
		wantClasses(t, a, model.EndpointLinkLocal, linkLocal)
	})
	t.Run("pod CIDRs leave both", func(t *testing.T) {
		pods := pfx("10.244.0.0/16", "20.0.0.0/16")
		p := testutil.LabProfile()
		p.PodCIDRs = pods
		a := runWith(t, p, deploy("default", "web", "", ""))
		wantClasses(t, a, model.EndpointInternet, less(everything, special, pods))
		wantClasses(t, a, model.EndpointExternalPrivate, less(private, pods))
		internet := endpoint(t, a, model.EndpointInternet).Classes[0].Addresses
		space := sets.NewIntervalSpace()
		for address, in := range map[string]bool{
			"8.8.8.8": true, "192.0.0.9": true, "192.0.0.8": false, "20.0.1.1": false,
			"10.0.0.1": false, "169.254.1.1": false, "224.0.0.1": false,
		} {
			if got := space.Addrs(internet...).Contains(netip.MustParseAddr(address)); got != in {
				t.Errorf("internet holds %s: %v, want %v", address, got, in)
			}
		}
	})
	t.Run("not-internet ranges and named networks", func(t *testing.T) {
		pods := pfx("10.244.0.0/16")
		notInternet := pfx("11.0.0.0/8")
		office := pfx("10.1.0.0/16", "11.5.0.0/16")
		vpn := pfx("10.0.0.0/8") // overlaps office, which is listed first
		p := testutil.LabProfile()
		p.NotInternet = notInternet
		p.PrivateNetworks = []model.NamedNetwork{{Name: "office", Prefixes: office}, {Name: "vpn", Prefixes: vpn}}
		p.LinkLocalNetworks = []model.NamedNetwork{
			{Name: "imds", Prefixes: pfx("169.254.169.254/32")},
			{Name: "wide", Prefixes: pfx("169.254.169.0/24")},
		}
		a := runWith(t, p, deploy("default", "web", "", ""))
		expected := []model.EndpointKey{
			"external-private", "external-private:office", "external-private:vpn", "internet",
			dep("default", "web"), "link-local", "link-local:imds", "link-local:wide",
		}
		if !slices.Equal(keys(a), expected) {
			t.Fatalf("endpoints %v, want %v", keys(a), expected)
		}
		space := less(union(private, notInternet), pods)
		wantClasses(t, a, model.EndpointInternet, less(everything, special, notInternet, pods))
		wantClasses(t, a, "external-private:office", both(space, office))
		wantClasses(t, a, "external-private:vpn", less(both(space, vpn), office))
		wantClasses(t, a, "external-private", less(space, office, vpn))
		wantClasses(t, a, "link-local:imds", pfx("169.254.169.254/32"))
		wantClasses(t, a, "link-local:wide", less(pfx("169.254.169.0/24"), pfx("169.254.169.254/32")))
		wantClasses(t, a, "link-local", less(linkLocal, pfx("169.254.169.0/24")))
		for _, key := range []model.EndpointKey{"external-private:office", "external-private:vpn"} {
			if k := endpoint(t, a, key).Kind; k != model.EndpointKindExternalPrivate {
				t.Errorf("%s: kind %s", key, k)
			}
		}
		if k := endpoint(t, a, "link-local:imds").Kind; k != model.EndpointKindLinkLocal {
			t.Errorf("link-local:imds: kind %s", k)
		}
	})
}

func TestPodCIDRsLeaveLinkLocal(t *testing.T) {
	linkLocal := pfx("169.254.0.0/16")
	pods := pfx("10.244.0.0/16", "169.254.0.0/24")
	web := deploy("default", "web", "", "")

	t.Run("the catch-all", func(t *testing.T) {
		p := testutil.LabProfile()
		p.PodCIDRs = pods
		a := runWith(t, p, web)
		wantClasses(t, a, model.EndpointLinkLocal, less(linkLocal, pods))
	})
	t.Run("named networks", func(t *testing.T) {
		p := testutil.LabProfile()
		p.PodCIDRs = pods
		p.LinkLocalNetworks = []model.NamedNetwork{{Name: "wide", Prefixes: pfx("169.254.0.0/23")}}
		a := runWith(t, p, web)
		wantClasses(t, a, "link-local:wide", pfx("169.254.1.0/24"))
		wantClasses(t, a, model.EndpointLinkLocal, less(linkLocal, pfx("169.254.0.0/23")))
	})
}

// egressTo allows web to reach the ipBlocks.
func egressTo(name string, blocks ...string) string {
	var peers []string
	for _, b := range blocks {
		peers = append(peers, "{ipBlock: "+b+"}")
	}
	return policy("default", name,
		"podSelector: {}, policyTypes: [Egress], egress: [{to: ["+strings.Join(peers, ", ")+"]}]")
}

func TestNetworkClassSplits(t *testing.T) {
	special, private := model.SpecialPurposeIPv4(), model.PrivateIPv4()
	pods := testutil.LabProfile().PodCIDRs
	ext, internet := less(private, pods), less(everything, special, pods)
	linkLocal := pfx("169.254.0.0/16")
	web := deploy("default", "web", "", "")

	t.Run("one prefix", func(t *testing.T) {
		a := run(t, web, egressTo("a", "{cidr: 10.0.0.0/24}"))
		wantClasses(t, a, model.EndpointExternalPrivate, pfx("10.0.0.0/24"), less(ext, pfx("10.0.0.0/24")))
		wantClasses(t, a, model.EndpointInternet, internet)
		wantClasses(t, a, model.EndpointLinkLocal, linkLocal)
	})
	t.Run("covering wholly or not at all splits nothing", func(t *testing.T) {
		a := run(t, web, egressTo("a", "{cidr: 0.0.0.0/0}", "{cidr: 10.0.0.0/8, except: [10.244.0.0/16]}"))
		// 10.0.0.0/8 covers external-private partly and no other network.
		ten := both(ext, pfx("10.0.0.0/8"))
		wantClasses(t, a, model.EndpointExternalPrivate, ten, less(ext, ten))
		wantClasses(t, a, model.EndpointInternet, internet)
		wantClasses(t, a, model.EndpointLinkLocal, linkLocal)
	})
	t.Run("except splits too", func(t *testing.T) {
		a := run(t, web, egressTo("a", "{cidr: 10.0.0.0/16, except: [10.0.0.0/24]}"))
		hole, rest := pfx("10.0.0.0/24"), less(pfx("10.0.0.0/16"), pfx("10.0.0.0/24"))
		wantClasses(t, a, model.EndpointExternalPrivate, hole, rest, less(ext, pfx("10.0.0.0/16")))
	})
	t.Run("prefixes of several gates and directions", func(t *testing.T) {
		ingress := policy("default", "from", "podSelector: {}, policyTypes: [Ingress], "+
			"ingress: [{from: [{ipBlock: {cidr: 8.8.8.0/24}}, {ipBlock: {cidr: 169.254.169.254/32}}]}]")
		a := run(t, web, ingress, egressTo("a", "{cidr: 192.168.1.0/24}"), egressTo("b", "{cidr: 10.0.0.0/24}"))
		wantClasses(t, a, model.EndpointExternalPrivate, pfx("10.0.0.0/24"),
			less(ext, pfx("10.0.0.0/24", "192.168.1.0/24")), pfx("192.168.1.0/24"))
		wantClasses(t, a, model.EndpointInternet, less(internet, pfx("8.8.8.0/24")), pfx("8.8.8.0/24"))
		wantClasses(t, a, model.EndpointLinkLocal, less(linkLocal, pfx("169.254.169.254/32")), pfx("169.254.169.254/32"))
	})
}

func TestEndpointServices(t *testing.T) {
	a := run(t,
		deploy("default", "web", "", "{containerPort: 8080, name: http}, {containerPort: 5353, name: dns, protocol: UDP}"),
		deploy("default", "web2", "", "{containerPort: 9090, name: http, protocol: UDP}"),
		deploy("other", "web", "", ""),
		service("default", "zeta", "web", "{name: a, port: 443, targetPort: 8443}, {name: b, port: 80, targetPort: http}, "+
			"{name: c, port: 53, protocol: UDP, targetPort: dns}"),
		service("default", "alpha", "web", "{name: d, port: 81, targetPort: dns}, {name: e, port: 82, targetPort: missing}, "+
			"{name: f, port: 83}"),
		service("default", "empty", "web", ""),
		service("default", "second", "web2", "{port: 80, targetPort: http}"),
		service("default", "nobody", "nothing", "{port: 80}"),
	)

	check := func(key model.EndpointKey, expected []model.EndpointService) {
		t.Helper()
		got := endpoint(t, a, key).Services
		if len(got) != len(expected) {
			t.Errorf("%s: services %+v, want %+v", key, got, expected)
			return
		}
		for i := range got {
			checkService(t, got[i], expected[i])
		}
	}
	tcp, udp := model.ProtocolTCP, model.ProtocolUDP
	check(dep("default", "web"), []model.EndpointService{
		{Name: "default/alpha", Mappings: []model.PortMapping{
			// "dns" is a UDP port of the pod, so a TCP target of that name
			// resolves to nothing.
			{Name: "d", Protocol: tcp, Port: 81, TargetPortName: "dns"},
			{Name: "e", Protocol: tcp, Port: 82, TargetPortName: "missing"},
			{Name: "f", Protocol: tcp, Port: 83, TargetPort: 83},
		}},
		{Name: "default/empty", Mappings: []model.PortMapping{}},
		{Name: "default/zeta", Mappings: []model.PortMapping{
			{Name: "b", Protocol: tcp, Port: 80, TargetPort: 8080, TargetPortName: "http"},
			{Name: "a", Protocol: tcp, Port: 443, TargetPort: 8443},
			{Name: "c", Protocol: udp, Port: 53, TargetPort: 5353, TargetPortName: "dns"},
		}},
	})
	// web2 declares "http" for UDP only.
	check(dep("default", "web2"), []model.EndpointService{
		{Name: "default/second", Mappings: []model.PortMapping{{Protocol: tcp, Port: 80, TargetPortName: "http"}}},
	})
	check(dep("other", "web"), nil)
}

// checkService compares two resolved Services. The name of a target port that
// resolved may stay or go, since the model fixes it only for one that did
// not.
func checkService(t *testing.T, got, expected model.EndpointService) {
	t.Helper()
	if got.Name != expected.Name || got.Mappings == nil || len(got.Mappings) != len(expected.Mappings) {
		t.Errorf("service %+v (mappings nil: %v), want %+v", got, got.Mappings == nil, expected)
		return
	}
	for i, m := range got.Mappings {
		w := expected.Mappings[i]
		if w.TargetPort != 0 {
			m.TargetPortName, w.TargetPortName = "", ""
		}
		if m != w {
			t.Errorf("%s mapping %d: %+v, want %+v", got.Name, i, m, w)
		}
	}
}

type ends struct{ source, destination model.EndpointKey }

// pairs returns the pairs of a in result order.
func pairs(a testutil.Listed) []ends {
	var out []ends
	for _, p := range a.Paths {
		e := ends{p.Key.Source, p.Key.Destination}
		if len(out) == 0 || out[len(out)-1] != e {
			out = append(out, e)
		}
	}
	return out
}

// partitions checks that the paths of every pair cover tcp 0-65535 and then
// udp 0-65535 exactly once, ascending.
func partitions(t *testing.T, a testutil.Listed) {
	t.Helper()
	for _, e := range pairs(a) {
		var covered []string
		next := 0
		protocol := model.ProtocolTCP
		for _, p := range pairPaths(a, e.source, e.destination) {
			r := p.Key.Ports
			if r.Protocol != protocol || int(r.From) != next || r.To < r.From {
				t.Errorf("%s: want a range of %s from %d", p.Key, protocol, next)
				break
			}
			next = int(r.To) + 1
			if next == 1<<16 {
				covered = append(covered, string(protocol))
				protocol, next = model.ProtocolUDP, 0
			}
		}
		if !slices.Equal(covered, []string{"tcp", "udp"}) {
			t.Errorf("%s → %s: covers %v, want tcp and udp whole", e.source, e.destination, covered)
		}
	}
}

func TestComputedPairs(t *testing.T) {
	p := testutil.LabProfile()
	p.PrivateNetworks = []model.NamedNetwork{{Name: "office", Prefixes: pfx("10.1.0.0/16")}}
	p.LinkLocalNetworks = []model.NamedNetwork{{Name: "imds", Prefixes: pfx("169.254.169.254/32")}}
	a := runWith(t, p, deploy("default", "a", "", ""), deploy("default", "b", "", ""))

	workloads := []model.EndpointKey{dep("default", "a"), dep("default", "b")}
	var expected []ends
	for _, s := range keys(a) {
		if strings.HasPrefix(string(s), "link-local") {
			continue
		}
		expected = append(expected, expectedFrom(s, keys(a), workloads)...)
	}
	slices.SortFunc(expected, func(p, q ends) int {
		return cmp.Or(cmp.Compare(p.source, q.source), cmp.Compare(p.destination, q.destination))
	})
	if got := pairs(a); !slices.Equal(got, expected) {
		t.Errorf("pairs %v, want %v", got, expected)
	}
	partitions(t, a)
	// With no policy each pair is one path per protocol, all allowed.
	if len(a.Paths) != 2*len(expected) {
		t.Errorf("%d paths for %d pairs", len(a.Paths), len(expected))
	}
	for _, path := range a.Paths {
		if path.Verdict != model.Allow || path.Reasons != nil || path.Outcomes != "" || path.SameNode {
			t.Errorf("%+v, want a plain allow", path)
		}
	}
}

// expectedFrom returns the pairs from s: s is not the destination, and at
// least one end is a workload.
func expectedFrom(s model.EndpointKey, all, workloads []model.EndpointKey) []ends {
	var out []ends
	for _, d := range all {
		if s != d && (slices.Contains(workloads, s) || slices.Contains(workloads, d)) {
			out = append(out, ends{s, d})
		}
	}
	return out
}

func TestPortPartition(t *testing.T) {
	client, server := dep("default", "client"), dep("default", "server")
	docs := []string{deploy("default", "client", "", ""), deploy("default", "server", "", "")}
	ingress := func(name, ports string) string {
		return policy("default", name, "podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress], "+
			"ingress: [{ports: ["+ports+"]}]")
	}
	check := func(t *testing.T, a testutil.Listed, expected ...string) {
		t.Helper()
		partitions(t, a)
		if got := ranges(a, client, server); !slices.Equal(got, expected) {
			t.Errorf("ranges %v, want %v", got, expected)
		}
	}

	t.Run("adjacent ports with equal steps merge", func(t *testing.T) {
		a := run(t, append(docs, ingress("a", "{port: 80}"), ingress("b", "{port: 81}, {port: 82, endPort: 90}"))...)
		check(t, a, "tcp/0-79=deny", "tcp/80-90=allow", "tcp/91-65535=deny", "udp/0-65535=deny")
	})
	t.Run("first and last ports", func(t *testing.T) {
		a := run(t, append(docs, ingress("a", "{port: 1}, {port: 65535, protocol: UDP}"))...)
		check(t, a, "tcp/0-0=deny", "tcp/1-1=allow", "tcp/2-65535=deny", "udp/0-65534=deny", "udp/65535-65535=allow")
	})
	t.Run("equal verdicts from different steps stay apart", func(t *testing.T) {
		egress := policy("default", "out", "podSelector: {matchLabels: {app: client}}, policyTypes: [Egress], "+
			"egress: [{ports: [{port: 80}]}]")
		a := run(t, append(docs, egress, ingress("in", "{port: 81}"))...)
		check(t, a, "tcp/0-79=deny", "tcp/80-80=deny", "tcp/81-81=deny", "tcp/82-65535=deny", "udp/0-65535=deny")
	})
	t.Run("ranges are per pair", func(t *testing.T) {
		a := run(t, append(docs, ingress("a", "{port: 80}"))...)
		if got := ranges(a, server, client); !slices.Equal(got, []string{"tcp/0-65535=allow", "udp/0-65535=allow"}) {
			t.Errorf("reverse pair: %v", got)
		}
		check(t, a, "tcp/0-79=deny", "tcp/80-80=allow", "tcp/81-65535=deny", "udp/0-65535=deny")
	})
	t.Run("a rule that changes nothing cuts nothing", func(t *testing.T) {
		a := run(t, append(docs, ingress("a", "{port: 80}"), policy("default", "all",
			"podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress], ingress: [{}]"))...)
		check(t, a, "tcp/0-65535=allow", "udp/0-65535=allow")
	})
}

// Every path has one outcome letter per pair of classes, in pair order.
func TestOutcomeLettersFollowClassPairs(t *testing.T) {
	a := run(t, deploy("default", "web", "", ""),
		egressTo("a", "{cidr: 10.0.0.0/24}", "{cidr: 192.168.1.0/24}"))
	p := at(t, a, dep("default", "web"), model.EndpointExternalPrivate, model.ProtocolTCP, 80)
	// Classes: 10.0.0.0/24, the rest, 192.168.1.0/24.
	if p.Verdict != model.PlacementDependent || p.Outcomes != "PBP" {
		t.Errorf("verdict %s outcomes %q, want placement PBP (%s)", p.Verdict, p.Outcomes,
			fmt.Sprint(endpoint(t, a, model.EndpointExternalPrivate).Classes))
	}
}
