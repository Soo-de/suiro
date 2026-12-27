package storetest

import (
	"net/netip"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The workload endpoints of Lab.
const (
	LabDB  model.EndpointKey = "k8s:apps/Deployment/data/db"
	LabAPI model.EndpointKey = "k8s:apps/Deployment/shop/api"
	LabWeb model.EndpointKey = "k8s:apps/Deployment/shop/web"
)

// Lab returns a valid, done baseline of environment "lab" with four endpoints
// and nine paths in canonical order, without ID or CreatedAt. Every call
// returns a new value that shares no memory with an earlier one.
//
// LabDB is in namespace "data", LabAPI and LabWeb in "shop". Every workload
// has a class in node group "a"; LabWeb also has one in node group "b".
func Lab() testutil.Listed {
	const internet = model.EndpointInternet
	return testutil.Listed{Analysis: model.Analysis{
		Kind:             model.AnalysisBaseline,
		Environment:      "lab",
		Status:           model.AnalysisDone,
		Fingerprint:      model.Digest("sha256:" + strings.Repeat("a", 64)),
		ToolVersion:      "test",
		SchemaVersion:    model.SchemaVersion,
		AlgorithmVersion: model.AlgorithmVersion,
		Inputs:           []model.SnapshotRef{},
		Endpoints: []model.Endpoint{
			{
				Key: internet, Kind: model.EndpointKindInternet, Name: "internet",
				Classes: []model.PlacementClass{{
					Name:      "internet",
					Addresses: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")},
				}},
			},
			workload(LabDB, "data", "db", classA()),
			workload(LabAPI, "shop", "api", classA()),
			workload(LabWeb, "shop", "web", classA(), classB()),
		},
		Unexamined: []model.Unexamined{},
		Limits: model.Limits{
			Endpoints:           1000,
			Rules:               1000,
			PrefixesPerEndpoint: 1000,
			PortRangesPerPair:   1000,
			Evaluations:         1000,
		},
	}, Paths: []model.Path{
		path(internet, LabDB, tcp(5432), model.Deny),
		path(internet, LabWeb, tcp(8080), model.Allow),
		path(LabDB, LabAPI, tcp(8080), model.Deny),
		path(LabAPI, internet, tcp(443), model.Allow),
		path(LabAPI, LabDB, tcp(5432), model.Allow),
		{
			Key:     key(LabAPI, LabDB, udp(53)),
			Verdict: model.Unknown,
			Reasons: []model.ReasonCode{model.ReasonIPBlockPodMatchUnknown},
		},
		{Key: key(LabAPI, LabWeb, tcp(8080)), Verdict: model.PlacementDependent, Outcomes: "PB"},
		{Key: key(LabWeb, LabDB, tcp(5432)), Verdict: model.PlacementDependent, Outcomes: "BP"},
		path(LabWeb, LabAPI, model.PortRange{Protocol: model.ProtocolTCP, From: 30000, To: 32767}, model.Allow),
	}}
}

// Failed returns Lab as a failed analysis: no endpoints or paths, and one
// analysis-timeout problem.
func Failed() testutil.Listed {
	a := Lab()
	a.Status = model.AnalysisFailed
	a.Endpoints = []model.Endpoint{}
	a.Paths = []model.Path{}
	a.Problems = []model.Problem{{Reason: model.ReasonAnalysisTimeout, Subject: "lab"}}
	return a
}

// ScribbleSet overwrites every byte and packet of set in place, so that a copy
// which shares memory with it shows.
func ScribbleSet(set model.PathSet) {
	clear(set.Dictionary)
	for _, p := range set.Packets {
		clear(p.Data)
	}
	clear(set.Packets)
}

// sourcesOutOfOrder is Lab with the paths of its second source first, which is
// the broken order that packed paths can still have.
func sourcesOutOfOrder() testutil.Listed {
	a := Lab()
	a.Paths = slices.Concat(a.Paths[2:3], a.Paths[:2], a.Paths[3:])
	return a
}

func classA() model.PlacementClass {
	return model.PlacementClass{
		Name: "a/s1", NodeGroup: "a", Subnet: "s1",
		Addresses: []netip.Prefix{netip.MustParsePrefix("10.0.1.0/24")},
	}
}

func classB() model.PlacementClass {
	return model.PlacementClass{
		Name: "b/s2", NodeGroup: "b", Subnet: "s2",
		Addresses: []netip.Prefix{netip.MustParsePrefix("10.0.2.0/24")},
	}
}

func workload(k model.EndpointKey, namespace, name string, classes ...model.PlacementClass) model.Endpoint {
	return model.Endpoint{Key: k, Kind: model.EndpointKindWorkload, Namespace: namespace, Name: name, Classes: classes}
}

func tcp(port uint16) model.PortRange {
	return model.PortRange{Protocol: model.ProtocolTCP, From: port, To: port}
}

func udp(port uint16) model.PortRange {
	return model.PortRange{Protocol: model.ProtocolUDP, From: port, To: port}
}

func key(source, destination model.EndpointKey, ports model.PortRange) model.PathKey {
	return model.PathKey{Source: source, Destination: destination, Ports: ports}
}

func path(source, destination model.EndpointKey, ports model.PortRange, v model.Verdict) model.Path {
	return model.Path{Key: key(source, destination, ports), Verdict: v}
}
