package awsread_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/model"
)

func TestNewReader(t *testing.T) {
	clients := fakeClients(fakeNew(testFull()))
	for _, tt := range []struct {
		name string
		cfg  awsread.Config
	}{
		{"no clients", awsread.Config{ReadTimeout: time.Minute}},
		{"no timeout", awsread.Config{Clients: clients}},
		{"negative timeout", awsread.Config{Clients: clients, ReadTimeout: -time.Second}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := awsread.NewReader(tt.cfg); err == nil {
				t.Error("no error")
			}
		})
	}
}

func TestReadRefusesSources(t *testing.T) {
	tests := map[string]func(*model.Source){
		"git kind":  func(s *model.Source) { s.Kind = model.SourceGit },
		"no AWS":    func(s *model.Source) { s.AWS = nil },
		"no region": func(s *model.Source) { s.AWS.Region = "" },
		"no VPC ID": func(s *model.Source) { s.AWS.VPCID = "" },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			src := testSource()
			change(&src)
			f := fakeNew(testFull())
			res, err := testRead(t, f, src)
			if err == nil {
				t.Error("no error")
			}
			wantNoResult(t, res)
			if calls := f.wantCalls(); len(calls) != 0 {
				t.Errorf("calls %q", calls)
			}
		})
	}
}

// One Reader serves concurrent reads, and asks Clients with the source's
// location.
func TestReadConcurrently(t *testing.T) {
	f := fakeNew(testFull())
	r, err := awsread.NewReader(awsread.Config{
		Clients: func(a model.AWSSource) awsread.Clients {
			if a != *testSource().AWS {
				t.Errorf("Clients got %+v", a)
			}
			return awsread.Clients{EC2: f, RDS: f, EKS: f}
		},
		ReadTimeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			res, err := r.Read(context.Background(), testSource())
			if err != nil || len(res.Objects) != 12 {
				t.Errorf("%d objects, %v", len(res.Objects), err)
			}
		})
	}
	wg.Wait()
}

// Criterion 26.
func TestReadVPCNotFound(t *testing.T) {
	d := testFull()
	d.vpcs = nil
	f := fakeNew(d)
	res, err := testRead(t, f, testSource())
	if !errors.Is(err, awsread.ErrVPCNotFound) {
		t.Errorf("got %v, want ErrVPCNotFound", err)
	}
	wantNoResult(t, res)
	if calls := f.wantCalls(); !slices.Equal(calls, []string{"ec2:DescribeVpcs"}) {
		t.Errorf("calls %q, want the VPC call alone", calls)
	}
}

// Criterion 27.
func TestReadDatabasesOfTheVPCOnly(t *testing.T) {
	d := testFull()
	d.dbs = append(d.dbs,
		rdstypes.DBInstance{DBInstanceIdentifier: aws.String("elsewhere"),
			DBSubnetGroup: &rdstypes.DBSubnetGroup{VpcId: aws.String("vpc-0bbb")}},
		rdstypes.DBInstance{DBInstanceIdentifier: aws.String("no-group")},
		rdstypes.DBInstance{DBInstanceIdentifier: aws.String("no-vpc"), DBSubnetGroup: &rdstypes.DBSubnetGroup{}},
	)
	res, err := testRead(t, fakeNew(d), testSource())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got := wantIDs(res, model.KindDBInstance); !slices.Equal(got, []string{"orders"}) {
		t.Errorf("databases %q", got)
	}
}

// Criterion 28.
func TestReadClusterScope(t *testing.T) {
	t.Run("no cluster name", func(t *testing.T) {
		f := fakeNew(testFull())
		src := testSource()
		src.AWS.ClusterName = ""
		res, err := testRead(t, f, src)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(res.Objects) != 9 {
			t.Errorf("%d objects, want 9 without EKS", len(res.Objects))
		}
		for _, c := range f.wantCalls() {
			if strings.HasPrefix(c, "eks:") {
				t.Errorf("called %s", c)
			}
		}
	})
	tests := []struct {
		name   string
		change func(*fakeData)
		fail   string
		want   error
	}{
		{"missing", func(d *fakeData) { d.cluster = nil }, "", awsread.ErrClusterNotFound},
		{"gone before the node group list", func(*fakeData) {}, "eks:ListNodegroups", awsread.ErrClusterNotFound},
		{"another VPC", func(d *fakeData) { d.cluster.ResourcesVpcConfig.VpcId = aws.String("vpc-0bbb") }, "", awsread.ErrClusterOutsideVPC},
		{"no VPC config", func(d *fakeData) { d.cluster.ResourcesVpcConfig = nil }, "", awsread.ErrClusterOutsideVPC},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testFull()
			tt.change(&d)
			f := fakeNew(d)
			f.fail = func(a string, _ int) error {
				if a == tt.fail {
					return &ekstypes.ResourceNotFoundException{}
				}
				return nil
			}
			res, err := testRead(t, f, testSource())
			if !errors.Is(err, tt.want) {
				t.Errorf("got %v, want %v", err, tt.want)
			}
			wantNoResult(t, res)
		})
	}
}

// Criteria 29 and 30.
func TestReadWhatIsGone(t *testing.T) {
	t.Run("node group between list and describe", func(t *testing.T) {
		d := testFull()
		d.gone = []string{"ng-gone"}
		res, err := testRead(t, fakeNew(d), testSource())
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if got := wantIDs(res, model.KindNodegroup); !slices.Equal(got, []string{"ng-a"}) || len(res.Objects) != 12 {
			t.Errorf("node groups %q, %d objects", got, len(res.Objects))
		}
	})
	t.Run("no add-on", func(t *testing.T) {
		d := testFull()
		d.addon = nil
		res, err := testRead(t, fakeNew(d), testSource())
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(wantIDs(res, model.KindEKSAddon)) != 0 || !slices.Equal(wantIDs(res, model.KindEKSCluster), []string{"lab"}) {
			t.Errorf("objects %+v", res.Objects)
		}
	})
}

func TestReadSameObjectTwice(t *testing.T) {
	d := testFull()
	second := d.subnets[0]
	second.CidrBlock = aws.String("10.0.9.0/24")
	d.subnets = append(d.subnets, second)
	res, err := testRead(t, fakeNew(d), testSource())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	n := 0
	for _, o := range res.Objects {
		if o.Kind == model.KindSubnet {
			n++
			if !strings.Contains(string(o.Body), "10.0.9.0/24") {
				t.Errorf("the earlier one won: %s", o.Body)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d subnets, want 1", n)
	}
}

func TestReadObjectWithoutID(t *testing.T) {
	tests := []struct {
		action string
		change func(*fakeData)
	}{
		{"ec2:DescribeVpcs", func(d *fakeData) { d.vpcs[0].VpcId = nil }},
		{"ec2:DescribeSubnets", func(d *fakeData) { d.subnets[0].SubnetId = nil }},
		{"ec2:DescribeRouteTables", func(d *fakeData) { d.routes[0].RouteTableId = nil }},
		{"ec2:DescribeSecurityGroups", func(d *fakeData) { d.groups[0].GroupId = aws.String("") }},
		{"ec2:DescribeNetworkAcls", func(d *fakeData) { d.acls[0].NetworkAclId = nil }},
		{"ec2:DescribeNetworkInterfaces", func(d *fakeData) { d.enis[0].NetworkInterfaceId = nil }},
		{"ec2:DescribeNatGateways", func(d *fakeData) { d.nats[0].NatGatewayId = nil }},
		{"ec2:DescribeInstances", func(d *fakeData) { d.instances[0].InstanceId = nil }},
		{"rds:DescribeDBInstances", func(d *fakeData) { d.dbs[0].DBInstanceIdentifier = nil }},
		{"eks:DescribeCluster", func(d *fakeData) { d.cluster.Name = nil }},
		{"eks:DescribeNodegroup", func(d *fakeData) { d.nodegroups[0].NodegroupName = nil }},
		{"eks:DescribeAddon", func(d *fakeData) { d.addon.AddonName = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.action, func(t *testing.T) {
			d := testFull()
			tt.change(&d)
			f := fakeNew(d)
			// The fake looks these up by name, so it needs its own answer.
			clients := awsread.Clients{EC2: f, RDS: f, EKS: f}
			switch tt.action {
			case "eks:DescribeCluster", "eks:DescribeNodegroup", "eks:DescribeAddon":
				clients.EKS = fakeNameless{f}
			}
			r, err := awsread.NewReader(awsread.Config{
				Clients: func(model.AWSSource) awsread.Clients { return clients }, ReadTimeout: time.Minute,
			})
			if err != nil {
				t.Fatal(err)
			}
			res, err := r.Read(context.Background(), testSource())
			want := "awsread: " + tt.action + " returned an object without an ID"
			if err == nil || err.Error() != want {
				t.Errorf("got %v, want %q", err, want)
			}
			wantNoResult(t, res)
		})
	}
}

// Criteria 31 and 32 and the reference table: a reference that was not read
// makes exactly one more pass.
func TestReadRepeats(t *testing.T) {
	s := aws.String
	tests := []struct {
		name   string
		change func(*fakeData)
		passes int
	}{
		{"consistent", func(*fakeData) {}, 1},
		{"route table association", func(d *fakeData) { d.routes[0].Associations[0].SubnetId = s("subnet-x") }, 2},
		{"route NAT gateway", func(d *fakeData) { d.routes[0].Routes[1].NatGatewayId = s("nat-x") }, 2},
		{"route interface", func(d *fakeData) { d.routes[0].Routes[1].NetworkInterfaceId = s("eni-x") }, 2},
		{"ACL association", func(d *fakeData) { d.acls[0].Associations[0].SubnetId = s("subnet-x") }, 2},
		{"interface subnet", func(d *fakeData) { d.enis[0].SubnetId = s("subnet-x") }, 2},
		{"interface group", func(d *fakeData) { d.enis[0].Groups[0].GroupId = s("sg-x") }, 2},
		{"interface instance", func(d *fakeData) { d.enis[0].Attachment.InstanceId = s("i-x") }, 2},
		{"NAT subnet", func(d *fakeData) { d.nats[0].SubnetId = s("subnet-x") }, 2},
		{"pending NAT subnet", func(d *fakeData) {
			d.nats[0].SubnetId, d.nats[0].State = s("subnet-x"), ec2types.NatGatewayStatePending
		}, 2},
		{"instance subnet", func(d *fakeData) { d.instances[0].SubnetId = s("subnet-x") }, 2},
		{"instance group", func(d *fakeData) { d.instances[0].SecurityGroups[0].GroupId = s("sg-x") }, 2},
		{"instance interface", func(d *fakeData) { d.instances[0].NetworkInterfaces[0].NetworkInterfaceId = s("eni-x") }, 2},
		{"database group", func(d *fakeData) { d.dbs[0].VpcSecurityGroups[0].VpcSecurityGroupId = s("sg-x") }, 2},
		{"database subnet", func(d *fakeData) { d.dbs[0].DBSubnetGroup.Subnets[0].SubnetIdentifier = s("subnet-x") }, 2},
		{"cluster subnet", func(d *fakeData) { d.cluster.ResourcesVpcConfig.SubnetIds = []string{"subnet-x"} }, 2},
		{"cluster group", func(d *fakeData) { d.cluster.ResourcesVpcConfig.SecurityGroupIds = []string{"sg-x"} }, 2},
		{"cluster security group", func(d *fakeData) { d.cluster.ResourcesVpcConfig.ClusterSecurityGroupId = s("sg-x") }, 2},
		{"node group subnet", func(d *fakeData) { d.nodegroups[0].Subnets = []string{"subnet-x"} }, 2},
		{"node group remote access", func(d *fakeData) { d.nodegroups[0].Resources.RemoteAccessSecurityGroup = s("sg-x") }, 2},
		// Criterion 47: a known reference first, the unknown one last.
		{"last route table association", func(d *fakeData) {
			d.routes[0].Associations = append(d.routes[0].Associations, ec2types.RouteTableAssociation{SubnetId: s("subnet-x")})
		}, 2},
		{"last route NAT gateway", func(d *fakeData) {
			d.routes[0].Routes = append(d.routes[0].Routes, ec2types.Route{
				DestinationCidrBlock: s("10.8.0.0/16"), NatGatewayId: s("nat-x"), State: ec2types.RouteStateActive})
		}, 2},
		{"last route interface", func(d *fakeData) {
			d.routes[0].Routes[0].NetworkInterfaceId = s("eni-0a")
			d.routes[0].Routes[1].NetworkInterfaceId = s("eni-x")
		}, 2},
		{"last ACL association", func(d *fakeData) {
			d.acls[0].Associations = append(d.acls[0].Associations, ec2types.NetworkAclAssociation{SubnetId: s("subnet-x")})
		}, 2},
		{"last interface group", func(d *fakeData) {
			d.enis[0].Groups = append(d.enis[0].Groups, ec2types.GroupIdentifier{GroupId: s("sg-x")})
		}, 2},
		{"last instance group", func(d *fakeData) {
			d.instances[0].SecurityGroups = append(d.instances[0].SecurityGroups, ec2types.GroupIdentifier{GroupId: s("sg-x")})
		}, 2},
		{"last instance interface", func(d *fakeData) {
			d.instances[0].NetworkInterfaces = append(d.instances[0].NetworkInterfaces,
				ec2types.InstanceNetworkInterface{NetworkInterfaceId: s("eni-x")})
		}, 2},
		{"last database group", func(d *fakeData) {
			d.dbs[0].VpcSecurityGroups = append(d.dbs[0].VpcSecurityGroups,
				rdstypes.VpcSecurityGroupMembership{VpcSecurityGroupId: s("sg-x")})
		}, 2},
		{"last database subnet", func(d *fakeData) {
			d.dbs[0].DBSubnetGroup.Subnets = append(d.dbs[0].DBSubnetGroup.Subnets, rdstypes.Subnet{SubnetIdentifier: s("subnet-x")})
		}, 2},
		{"last cluster subnet", func(d *fakeData) {
			d.cluster.ResourcesVpcConfig.SubnetIds = []string{"subnet-0a", "subnet-x"}
		}, 2},
		{"last cluster group", func(d *fakeData) {
			d.cluster.ResourcesVpcConfig.SecurityGroupIds = []string{"sg-0a", "sg-x"}
		}, 2},
		{"last node group subnet", func(d *fakeData) { d.nodegroups[0].Subnets = []string{"subnet-0a", "subnet-x"} }, 2},
		// Criterion 48.
		{"database of another VPC", func(d *fakeData) {
			d.dbs = append(d.dbs, rdstypes.DBInstance{DBInstanceIdentifier: s("elsewhere"),
				VpcSecurityGroups: []rdstypes.VpcSecurityGroupMembership{{VpcSecurityGroupId: s("sg-x")}},
				DBSubnetGroup: &rdstypes.DBSubnetGroup{VpcId: s("vpc-0bbb"),
					Subnets: []rdstypes.Subnet{{SubnetIdentifier: s("subnet-x")}}}})
		}, 1},
		// Criterion 33 and the other references that do not count.
		{"blackhole route to a deleted NAT", func(d *fakeData) {
			d.routes[0].Routes[1].NatGatewayId, d.routes[0].Routes[1].State = s("nat-x"), ec2types.RouteStateBlackhole
		}, 1},
		{"blackhole route to a deleted interface", func(d *fakeData) {
			d.routes[0].Routes[1].NetworkInterfaceId, d.routes[0].Routes[1].State = s("eni-x"), ec2types.RouteStateBlackhole
		}, 1},
		{"rule naming an unknown group", func(d *fakeData) { d.groups[0].IpPermissions[0].UserIdGroupPairs[0].GroupId = s("sg-peer") }, 1},
		{"route to a gateway", func(d *fakeData) { d.routes[0].Routes[0].GatewayId = s("igw-x") }, 1},
		{"deleted NAT", func(d *fakeData) {
			d.nats[0].SubnetId, d.nats[0].State = s("subnet-x"), ec2types.NatGatewayStateDeleted
		}, 1},
		{"failed NAT", func(d *fakeData) {
			d.nats[0].SubnetId, d.nats[0].State = s("subnet-x"), ec2types.NatGatewayStateFailed
		}, 1},
		{"empty and nil references", func(d *fakeData) {
			d.enis[0].SubnetId = s("")
			d.enis[0].Attachment.InstanceId = nil
			d.routes[0].Associations[0].SubnetId = nil
			d.nodegroups[0].Resources.RemoteAccessSecurityGroup = s("")
		}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testFull()
			tt.change(&d)
			f := fakeNew(d)
			res, err := testRead(t, f, testSource())
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if n := f.wantCount("ec2:DescribeVpcs"); n != tt.passes {
				t.Errorf("%d passes, want %d", n, tt.passes)
			}
			if len(res.Objects) != 12 {
				t.Errorf("%d objects, want 12", len(res.Objects))
			}
		})
	}
}

// wantDangling is a first pass whose interface names a subnet it did not read.
func wantDangling() fakeData {
	d := testFull()
	d.enis[0].SubnetId = aws.String("subnet-new")
	return d
}

// Criterion 31: the second pass is returned, whole.
func TestReadReturnsTheSecondPass(t *testing.T) {
	second := wantDangling()
	second.subnets = []ec2types.Subnet{second.subnets[0], {SubnetId: aws.String("subnet-new"), VpcId: aws.String("vpc-0aaa")}}
	second.addon = nil
	f := fakeNew(wantDangling(), second)
	res, err := testRead(t, f, testSource())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got := wantIDs(res, model.KindSubnet); !slices.Equal(got, []string{"subnet-0a", "subnet-new"}) {
		t.Errorf("subnets %q", got)
	}
	if got := wantIDs(res, model.KindEKSAddon); len(got) != 0 {
		t.Errorf("an object of the first pass remains: %q", got)
	}
	if n := f.wantCount("ec2:DescribeVpcs"); n != 2 {
		t.Errorf("%d passes", n)
	}
}

// Criterion 34.
func TestReadSecondPassFails(t *testing.T) {
	tests := []struct {
		name, action string
		err          error
		want         string
	}{
		{"failed call", "ec2:DescribeSubnets", fakeAPIError("InternalError", "m"), "awsread: ec2:DescribeSubnets failed: InternalError"},
		{"denied", "ec2:DescribeSubnets", fakeAPIError("UnauthorizedOperation", "m"), testDenied + ": missing permission ec2:DescribeSubnets"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := fakeNew(wantDangling())
			f.fail = func(a string, pass int) error {
				if a == tt.action && pass == 2 {
					return tt.err
				}
				return nil
			}
			res, err := testRead(t, f, testSource())
			if err == nil || err.Error() != tt.want {
				t.Errorf("got %v, want %q", err, tt.want)
			}
			wantNoResult(t, res)
		})
	}
	t.Run("VPC gone", func(t *testing.T) {
		second := wantDangling()
		second.vpcs = nil
		res, err := testRead(t, fakeNew(wantDangling(), second), testSource())
		if !errors.Is(err, awsread.ErrVPCNotFound) {
			t.Errorf("got %v, want ErrVPCNotFound", err)
		}
		wantNoResult(t, res)
	})
}

// ReadTimeout bounds both passes together.
func TestReadTimeoutCoversTheSecondPass(t *testing.T) {
	read := func(t *testing.T, eniSubnet string, timeout time.Duration) (time.Duration, error) {
		w := wantWire()
		w.delay = time.Second
		w.pages["ec2:DescribeNetworkInterfaces"] = [][]string{{
			"<networkInterfaceId>eni-0a</networkInterfaceId><subnetId>" + eniSubnet + "</subnetId>"}}
		start := time.Now()
		_, err := testWireReader(t, w, timeout).Read(context.Background(), testSource())
		return time.Since(start), err
	}
	synctest.Test(t, func(t *testing.T) {
		one, err := read(t, "subnet-0a", time.Hour)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if _, err := read(t, "subnet-x", one*3/2); !errors.Is(err, awsread.ErrReadTimeout) {
			t.Errorf("one pass takes %v; with %v for two: %v, want ErrReadTimeout", one, one*3/2, err)
		}
		// Calls still in their delay finish before the bubble ends.
		time.Sleep(time.Minute)
	})
}

// Criterion 35.
func TestReadNumberTooLarge(t *testing.T) {
	d := testFull()
	d.addon.ConfigurationValues = aws.String(`{"enableNetworkPolicy":1e300}`)
	res, err := testRead(t, fakeNew(d), testSource())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(res.Objects) != 0 {
		t.Errorf("%d objects, want none", len(res.Objects))
	}
	if len(res.Problems) != 1 {
		t.Fatalf("problems %+v, want one", res.Problems)
	}
	p := res.Problems[0]
	if p.Reason != model.ReasonNumberTooLarge || p.Subject != "aws/prod" || p.Message != "number beyond 2^53 in a kept field" {
		t.Errorf("problem %+v", p)
	}
	if want := (model.Origin{Source: "aws/prod", Resource: "vpc-cni"}); p.Origin == nil || *p.Origin != want {
		t.Errorf("origin %+v, want %+v", p.Origin, want)
	}
}
