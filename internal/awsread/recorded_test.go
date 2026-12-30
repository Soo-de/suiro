package awsread_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/awsread/recorded"
	"github.com/Soo-de/suiro/internal/model"
)

// A longer run of hex digits is a resource ID, not an account number.
var testDigitRun = regexp.MustCompile(`(?:^|[^0-9a-f])([0-9]{12})(?:[^0-9a-f]|$)`)

var testDocumentKinds = map[string]model.ObjectKind{
	"Vpcs": model.KindVPC, "Subnets": model.KindSubnet, "RouteTables": model.KindRouteTable,
	"SecurityGroups": model.KindSecurityGroup, "NetworkAcls": model.KindNetworkACL,
	"NetworkInterfaces": model.KindNetworkInterface, "NatGateways": model.KindNATGateway,
	"Instances": model.KindInstance, "DBInstances": model.KindDBInstance, "Cluster": model.KindEKSCluster,
	"Nodegroups": model.KindNodegroup, "Addon": model.KindEKSAddon,
	"FargateProfiles": model.KindFargateProfile,
}

// testSpecial reports whether p lies wholly in one block that is never the
// internet.
func testSpecial(p netip.Prefix) bool {
	return slices.ContainsFunc(model.SpecialPurposeIPv4(), func(block netip.Prefix) bool {
		return block.Bits() <= p.Bits() && block.Contains(p.Addr())
	})
}

// testPublic returns what of a recording document tells a public network: the
// addresses of instances, interfaces and NAT gateways, and every CIDR but
// 0.0.0.0/0.
func testPublic(data []byte) ([]string, error) {
	var doc struct {
		Instances         []struct{ PublicIpAddress string }
		NetworkInterfaces []struct {
			PrivateIpAddresses []struct{ Association struct{ PublicIp string } }
		}
		NatGateways []struct {
			NatGatewayAddresses []struct{ PublicIp string }
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var addresses []string
	for _, i := range doc.Instances {
		addresses = append(addresses, i.PublicIpAddress)
	}
	for _, eni := range doc.NetworkInterfaces {
		for _, a := range eni.PrivateIpAddresses {
			addresses = append(addresses, a.Association.PublicIp)
		}
	}
	for _, nat := range doc.NatGateways {
		for _, a := range nat.NatGatewayAddresses {
			addresses = append(addresses, a.PublicIp)
		}
	}
	var public []string
	for _, s := range addresses {
		if a, err := netip.ParseAddr(s); err == nil && !testSpecial(netip.PrefixFrom(a, a.BitLen())) {
			public = append(public, s)
		}
	}

	var all any
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		case string:
			p, err := netip.ParsePrefix(v)
			if err == nil && p.Addr().Is4() && v != "0.0.0.0/0" && !testSpecial(p) {
				public = append(public, v)
			}
		}
	}
	walk(all)
	return public, nil
}

// The guard below finds what it is meant to find.
func TestPublicGuard(t *testing.T) {
	const bad = `{"Instances":[{"PublicIpAddress":"8.8.8.8"}],
		"NetworkInterfaces":[{"PrivateIpAddresses":[{"Association":{"PublicIp":"9.9.9.9"}}]}],
		"NatGateways":[{"NatGatewayAddresses":[{"PublicIp":"1.1.1.1"}]}],
		"Vpcs":[{"CidrBlock":"8.8.8.0/24"}]}`
	got, err := testPublic([]byte(bad))
	if want := []string{"8.8.8.8", "9.9.9.9", "1.1.1.1", "8.8.8.0/24"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
	const good = `{"Instances":[{"PublicIpAddress":"203.0.113.4"}],
		"Vpcs":[{"CidrBlock":"10.0.0.0/16"}],"RouteTables":[{"Routes":[{"DestinationCidrBlock":"0.0.0.0/0"}]}]}`
	if got, err := testPublic([]byte(good)); err != nil || len(got) != 0 {
		t.Errorf("got %q, %v; want nothing", got, err)
	}
}

// Criterion 36, over every committed recording; there may be none yet.
func TestCommittedRecordings(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := fs.ReadFile(os.DirFS("testdata"), filepath.Base(file))
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{"OwnerId", "arn:"} {
				if strings.Contains(string(data), s) {
					t.Errorf("holds %q", s)
				}
			}
			for _, m := range testDigitRun.FindAllStringSubmatch(string(data), -1) {
				if m[1] != "000000000000" {
					t.Error("holds a 12-digit run that is not zeros")
				}
			}
			// The count alone: the values must not reach a CI log.
			if public, err := testPublic(data); err != nil {
				t.Fatal(err)
			} else if len(public) != 0 {
				t.Errorf("holds %d public addresses or CIDRs", len(public))
			}
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			want := map[model.ObjectKind]int{}
			for field, raw := range doc {
				kind, ok := testDocumentKinds[field]
				if !ok {
					t.Fatalf("unknown field %q", field)
				}
				var list []json.RawMessage
				switch {
				case string(raw) == "null":
				case field == "Cluster" || field == "Addon":
					want[kind] = 1
				default:
					if err := json.Unmarshal(raw, &list); err != nil {
						t.Fatalf("%s: %v", field, err)
					}
					if len(list) > 0 {
						want[kind] = len(list)
					}
				}
			}
			rec, err := recorded.Load(data)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			r, err := awsread.NewReader(awsread.Config{Clients: rec.Clients, ReadTimeout: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			src := rec.AWSSource("eu-central-1")
			res, err := r.Read(context.Background(), model.Source{ID: "aws/lab", Kind: model.SourceAWS, AWS: &src})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			got := map[model.ObjectKind]int{}
			for _, o := range res.Objects {
				got[o.Kind]++
			}
			for _, kind := range testDocumentKinds {
				if got[kind] != want[kind] {
					t.Errorf("%s: read %d, the document holds %d", kind, got[kind], want[kind])
				}
			}
		})
	}
}
