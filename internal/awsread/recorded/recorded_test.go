package recorded_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/awsread/recorded"
	"github.com/Soo-de/suiro/internal/model"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name, doc string
		ok        bool
	}{
		{"one VPC", `{"Vpcs":[{"VpcId":"vpc-1"}]}`, true},
		{"unknown field", `{"Vpcs":[{"VpcId":"vpc-1"}],"Volumes":[]}`, false},
		{"unknown field of an object", `{"Vpcs":[{"VpcId":"vpc-1","Colour":"x"}]}`, false},
		{"no VPC", `{}`, false},
		{"empty VPC list", `{"Vpcs":[]}`, false},
		{"two VPCs", `{"Vpcs":[{"VpcId":"vpc-1"},{"VpcId":"vpc-2"}]}`, false},
		{"not JSON", `{`, false},
		{"a final newline", `{"Vpcs":[{"VpcId":"vpc-1"}]}` + "\n", true},
		// Criterion 51.
		{"a second document", `{"Vpcs":[{"VpcId":"vpc-1"}]}{"Vpcs":[{"VpcId":"vpc-2"}]}`, false},
		{"the same document twice", `{"Vpcs":[{"VpcId":"vpc-1"}]}` + "\n" + `{"Vpcs":[{"VpcId":"vpc-1"}]}`, false},
		{"an empty second document", `{"Vpcs":[{"VpcId":"vpc-1"}]} {}`, false},
		{"text after the document", `{"Vpcs":[{"VpcId":"vpc-1"}]} x`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, err := recorded.Load([]byte(tt.doc))
			if (err == nil) != tt.ok || (rec != nil) != tt.ok {
				t.Errorf("Load = %v, %v; want success %v", rec, err, tt.ok)
			}
		})
	}
}

func wantClients(t *testing.T) awsread.Clients {
	t.Helper()
	rec, err := recorded.Load(wantScrub(t, wantRaw()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	src := rec.AWSSource("eu-central-1")
	if src != (model.AWSSource{Region: "eu-central-1", VPCID: "vpc-0aaa", ClusterName: "lab"}) {
		t.Fatalf("source %+v", src)
	}
	return rec.Clients(src)
}

func wantFilter(name string, values ...string) ec2types.Filter {
	return ec2types.Filter{Name: aws.String(name), Values: values}
}

func TestClientsPagesOfTwo(t *testing.T) {
	c := wantClients(t)
	ctx := context.Background()
	in := &ec2.DescribeSubnetsInput{Filters: []ec2types.Filter{wantFilter("vpc-id", "vpc-0aaa")}, MaxResults: aws.Int32(100)}
	var sizes []int
	var ids []string
	for range 10 {
		out, err := c.EC2.DescribeSubnets(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, len(out.Subnets))
		for _, s := range out.Subnets {
			ids = append(ids, *s.SubnetId)
		}
		if aws.ToString(out.NextToken) == "" {
			break
		}
		in.NextToken = out.NextToken
	}
	slices.Sort(ids)
	if !slices.Equal(sizes, []int{2, 2, 1}) || len(slices.Compact(ids)) != 5 {
		t.Errorf("page sizes %v, subnets %q", sizes, ids)
	}
	first, err := c.EKS.ListNodegroups(ctx, &eks.ListNodegroupsInput{ClusterName: aws.String("lab")})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Nodegroups) != 2 || aws.ToString(first.NextToken) == "" {
		t.Fatalf("first page %q, token %q", first.Nodegroups, aws.ToString(first.NextToken))
	}
	last, err := c.EKS.ListNodegroups(ctx, &eks.ListNodegroupsInput{ClusterName: aws.String("lab"), NextToken: first.NextToken})
	if err != nil {
		t.Fatal(err)
	}
	all := append(first.Nodegroups, last.Nodegroups...)
	slices.Sort(all)
	if !slices.Equal(all, []string{"ng-a", "ng-b", "ng-c"}) || aws.ToString(last.NextToken) != "" {
		t.Errorf("node groups %q, token %q", all, aws.ToString(last.NextToken))
	}
}

func TestClientsEC2Filters(t *testing.T) {
	c := wantClients(t)
	ctx := context.Background()
	calls := map[string]func([]ec2types.Filter) (int, error){
		"vpcs": func(f []ec2types.Filter) (int, error) {
			out, err := c.EC2.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{Filters: f})
			if err != nil {
				return 0, err
			}
			return len(out.Vpcs), nil
		},
		"subnets": func(f []ec2types.Filter) (int, error) {
			out, err := c.EC2.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{Filters: f})
			if err != nil {
				return 0, err
			}
			return len(out.Subnets), nil
		},
		"NAT gateways": func(f []ec2types.Filter) (int, error) {
			out, err := c.EC2.DescribeNatGateways(ctx, &ec2.DescribeNatGatewaysInput{Filter: f})
			if err != nil {
				return 0, err
			}
			return len(out.NatGateways), nil
		},
		"instances": func(f []ec2types.Filter) (int, error) {
			out, err := c.EC2.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: f})
			if err != nil {
				return 0, err
			}
			// Reservations are only the envelope; the list is of instances.
			n := 0
			for _, r := range out.Reservations {
				n += len(r.Instances)
			}
			return n, nil
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if n, err := call([]ec2types.Filter{wantFilter("vpc-id", "vpc-0bbb")}); err != nil || n != 0 {
				t.Errorf("another VPC: %d items, %v; want none", n, err)
			}
			for why, f := range map[string][]ec2types.Filter{
				"another filter": {wantFilter("tag:Name", "x")},
				"two filters":    {wantFilter("vpc-id", "vpc-0aaa"), wantFilter("state", "x")},
				"two values":     {wantFilter("vpc-id", "vpc-0aaa", "vpc-0bbb")},
				"no filter":      nil,
			} {
				if _, err := call(f); err == nil {
					t.Errorf("%s: no error", why)
				}
			}
		})
	}
}

func TestClientsRDSAndEKS(t *testing.T) {
	c := wantClients(t)
	ctx := context.Background()
	out, err := c.RDS.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{MaxRecords: aws.Int32(100)})
	if err != nil || len(out.DBInstances) != 1 || aws.ToString(out.Marker) != "" {
		t.Errorf("databases %+v, %v", out, err)
	}
	lab, other := aws.String("lab"), aws.String("other")
	calls := map[string]func() error{
		"cluster": func() error {
			_, err := c.EKS.DescribeCluster(ctx, &eks.DescribeClusterInput{Name: other})
			return err
		},
		"node group list": func() error {
			_, err := c.EKS.ListNodegroups(ctx, &eks.ListNodegroupsInput{ClusterName: other})
			return err
		},
		"node group": func() error {
			_, err := c.EKS.DescribeNodegroup(ctx, &eks.DescribeNodegroupInput{ClusterName: lab, NodegroupName: other})
			return err
		},
		"node group of another cluster": func() error {
			_, err := c.EKS.DescribeNodegroup(ctx, &eks.DescribeNodegroupInput{ClusterName: other, NodegroupName: aws.String("ng-a")})
			return err
		},
		"add-on": func() error {
			_, err := c.EKS.DescribeAddon(ctx, &eks.DescribeAddonInput{ClusterName: lab, AddonName: aws.String("coredns")})
			return err
		},
		"add-on of another cluster": func() error {
			_, err := c.EKS.DescribeAddon(ctx, &eks.DescribeAddonInput{ClusterName: other, AddonName: aws.String("vpc-cni")})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			var missing *ekstypes.ResourceNotFoundException
			if err := call(); !errors.As(err, &missing) {
				t.Errorf("got %v, want ResourceNotFoundException", err)
			}
		})
	}
}
