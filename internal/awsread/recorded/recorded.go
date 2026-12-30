package recorded

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/model"
)

// replayPageSize is small so that a recording also exercises the page loops.
const replayPageSize = 2

// document is the JSON shape of a scrubbed recording, in the SDK's field names.
type document struct {
	Vpcs              []ec2types.Vpc
	Subnets           []ec2types.Subnet
	RouteTables       []ec2types.RouteTable
	SecurityGroups    []ec2types.SecurityGroup
	NetworkAcls       []ec2types.NetworkAcl
	NetworkInterfaces []ec2types.NetworkInterface
	NatGateways       []ec2types.NatGateway
	Instances         []ec2types.Instance
	DBInstances       []rdstypes.DBInstance
	Cluster           *ekstypes.Cluster
	Nodegroups        []ekstypes.Nodegroup
	Addon             *ekstypes.Addon
	FargateProfiles   []ekstypes.FargateProfile
}

// Recording is one scrubbed recording of a VPC.
type Recording struct{ doc document }

// Load reads a document Scrub wrote. It errors on a field it does not know and
// unless the document holds exactly one VPC.
func Load(data []byte) (*Recording, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var r Recording
	if err := dec.Decode(&r.doc); err != nil {
		return nil, fmt.Errorf("recorded: load: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("recorded: load: data after the document")
	}
	if len(r.doc.Vpcs) != 1 {
		return nil, fmt.Errorf("recorded: load: %d VPCs, want exactly one", len(r.doc.Vpcs))
	}
	return &r, nil
}

// AWSSource returns the source that reads r: the recorded VPC and cluster
// name, in region.
func (r *Recording) AWSSource(region string) model.AWSSource {
	src := model.AWSSource{Region: region, VPCID: aws.ToString(r.doc.Vpcs[0].VpcId)}
	if r.doc.Cluster != nil {
		src.ClusterName = aws.ToString(r.doc.Cluster.Name)
	}
	return src
}

// Clients returns clients that answer from r, listing EC2 and EKS results in
// pages of 2; it fits awsread.Config.Clients. Another VPC holds nothing and
// another EKS name is not found. An EC2 call filtered by anything but one
// vpc-id errors.
func (r *Recording) Clients(model.AWSSource) awsread.Clients {
	return awsread.Clients{EC2: ec2Replay{r}, RDS: rdsReplay{r}, EKS: eksReplay{r}}
}

// page returns the items from the offset token names, and the next token.
func page[T any](all []T, token *string) ([]T, *string, error) {
	start := 0
	if token != nil {
		n, err := strconv.Atoi(*token)
		if err != nil || n < 0 || n > len(all) {
			return nil, nil, errors.New("recorded: unknown page token")
		}
		start = n
	}
	end := min(start+replayPageSize, len(all))
	var next *string
	if end < len(all) {
		next = aws.String(strconv.Itoa(end))
	}
	return slices.Clone(all[start:end]), next, nil
}

// vpcPage is page for an EC2 list, which the reader filters by VPC.
func vpcPage[T any](r *Recording, filters []ec2types.Filter, token *string, all []T) ([]T, *string, error) {
	if len(filters) != 1 || aws.ToString(filters[0].Name) != "vpc-id" || len(filters[0].Values) != 1 {
		return nil, nil, errors.New("recorded: a recording answers one vpc-id filter only")
	}
	if filters[0].Values[0] != aws.ToString(r.doc.Vpcs[0].VpcId) {
		all = nil
	}
	return page(all, token)
}

type ec2Replay struct{ r *Recording }

func (c ec2Replay) DescribeVpcs(
	_ context.Context, in *ec2.DescribeVpcsInput, _ ...func(*ec2.Options),
) (*ec2.DescribeVpcsOutput, error) {
	items, next, err := vpcPage(c.r, in.Filters, in.NextToken, c.r.doc.Vpcs)
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeVpcsOutput{Vpcs: items, NextToken: next}, nil
}

func (c ec2Replay) DescribeSubnets(
	_ context.Context, in *ec2.DescribeSubnetsInput, _ ...func(*ec2.Options),
) (*ec2.DescribeSubnetsOutput, error) {
	items, next, err := vpcPage(c.r, in.Filters, in.NextToken, c.r.doc.Subnets)
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeSubnetsOutput{Subnets: items, NextToken: next}, nil
}

func (c ec2Replay) DescribeRouteTables(
	_ context.Context, in *ec2.DescribeRouteTablesInput, _ ...func(*ec2.Options),
) (*ec2.DescribeRouteTablesOutput, error) {
	items, next, err := vpcPage(c.r, in.Filters, in.NextToken, c.r.doc.RouteTables)
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeRouteTablesOutput{RouteTables: items, NextToken: next}, nil
}

func (c ec2Replay) DescribeSecurityGroups(
	_ context.Context, in *ec2.DescribeSecurityGroupsInput, _ ...func(*ec2.Options),
) (*ec2.DescribeSecurityGroupsOutput, error) {
	items, next, err := vpcPage(c.r, in.Filters, in.NextToken, c.r.doc.SecurityGroups)
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeSecurityGroupsOutput{SecurityGroups: items, NextToken: next}, nil
}

func (c ec2Replay) DescribeNetworkAcls(
	_ context.Context, in *ec2.DescribeNetworkAclsInput, _ ...func(*ec2.Options),
) (*ec2.DescribeNetworkAclsOutput, error) {
	items, next, err := vpcPage(c.r, in.Filters, in.NextToken, c.r.doc.NetworkAcls)
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeNetworkAclsOutput{NetworkAcls: items, NextToken: next}, nil
}

func (c ec2Replay) DescribeNetworkInterfaces(
	_ context.Context, in *ec2.DescribeNetworkInterfacesInput, _ ...func(*ec2.Options),
) (*ec2.DescribeNetworkInterfacesOutput, error) {
	items, next, err := vpcPage(c.r, in.Filters, in.NextToken, c.r.doc.NetworkInterfaces)
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeNetworkInterfacesOutput{NetworkInterfaces: items, NextToken: next}, nil
}

func (c ec2Replay) DescribeNatGateways(
	_ context.Context, in *ec2.DescribeNatGatewaysInput, _ ...func(*ec2.Options),
) (*ec2.DescribeNatGatewaysOutput, error) {
	items, next, err := vpcPage(c.r, in.Filter, in.NextToken, c.r.doc.NatGateways)
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeNatGatewaysOutput{NatGateways: items, NextToken: next}, nil
}

func (c ec2Replay) DescribeInstances(
	_ context.Context, in *ec2.DescribeInstancesInput, _ ...func(*ec2.Options),
) (*ec2.DescribeInstancesOutput, error) {
	items, next, err := vpcPage(c.r, in.Filters, in.NextToken, c.r.doc.Instances)
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{Instances: items}}, NextToken: next,
	}, nil
}

type rdsReplay struct{ r *Recording }

func (c rdsReplay) DescribeDBInstances(
	context.Context, *rds.DescribeDBInstancesInput, ...func(*rds.Options),
) (*rds.DescribeDBInstancesOutput, error) {
	return &rds.DescribeDBInstancesOutput{DBInstances: slices.Clone(c.r.doc.DBInstances)}, nil
}

type eksReplay struct{ r *Recording }

func (c eksReplay) hasCluster(name *string) bool {
	return c.r.doc.Cluster != nil && aws.ToString(name) == aws.ToString(c.r.doc.Cluster.Name)
}

func eksNotFound() error {
	return &ekstypes.ResourceNotFoundException{Message: aws.String("not in the recording")}
}

func (c eksReplay) DescribeCluster(
	_ context.Context, in *eks.DescribeClusterInput, _ ...func(*eks.Options),
) (*eks.DescribeClusterOutput, error) {
	if !c.hasCluster(in.Name) {
		return nil, eksNotFound()
	}
	return &eks.DescribeClusterOutput{Cluster: c.r.doc.Cluster}, nil
}

func (c eksReplay) ListNodegroups(
	_ context.Context, in *eks.ListNodegroupsInput, _ ...func(*eks.Options),
) (*eks.ListNodegroupsOutput, error) {
	if !c.hasCluster(in.ClusterName) {
		return nil, eksNotFound()
	}
	names := make([]string, len(c.r.doc.Nodegroups))
	for i, g := range c.r.doc.Nodegroups {
		names[i] = aws.ToString(g.NodegroupName)
	}
	items, next, err := page(names, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &eks.ListNodegroupsOutput{Nodegroups: items, NextToken: next}, nil
}

func (c eksReplay) DescribeNodegroup(
	_ context.Context, in *eks.DescribeNodegroupInput, _ ...func(*eks.Options),
) (*eks.DescribeNodegroupOutput, error) {
	i := slices.IndexFunc(c.r.doc.Nodegroups, func(g ekstypes.Nodegroup) bool {
		return aws.ToString(g.NodegroupName) == aws.ToString(in.NodegroupName)
	})
	if !c.hasCluster(in.ClusterName) || i < 0 {
		return nil, eksNotFound()
	}
	return &eks.DescribeNodegroupOutput{Nodegroup: &c.r.doc.Nodegroups[i]}, nil
}

func (c eksReplay) ListFargateProfiles(
	_ context.Context, in *eks.ListFargateProfilesInput, _ ...func(*eks.Options),
) (*eks.ListFargateProfilesOutput, error) {
	if !c.hasCluster(in.ClusterName) {
		return nil, eksNotFound()
	}
	names := make([]string, len(c.r.doc.FargateProfiles))
	for i, p := range c.r.doc.FargateProfiles {
		names[i] = aws.ToString(p.FargateProfileName)
	}
	items, next, err := page(names, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &eks.ListFargateProfilesOutput{FargateProfileNames: items, NextToken: next}, nil
}

func (c eksReplay) DescribeFargateProfile(
	_ context.Context, in *eks.DescribeFargateProfileInput, _ ...func(*eks.Options),
) (*eks.DescribeFargateProfileOutput, error) {
	i := slices.IndexFunc(c.r.doc.FargateProfiles, func(p ekstypes.FargateProfile) bool {
		return aws.ToString(p.FargateProfileName) == aws.ToString(in.FargateProfileName)
	})
	if !c.hasCluster(in.ClusterName) || i < 0 {
		return nil, eksNotFound()
	}
	return &eks.DescribeFargateProfileOutput{FargateProfile: &c.r.doc.FargateProfiles[i]}, nil
}

func (c eksReplay) DescribeAddon(
	_ context.Context, in *eks.DescribeAddonInput, _ ...func(*eks.Options),
) (*eks.DescribeAddonOutput, error) {
	addon := c.r.doc.Addon
	if !c.hasCluster(in.ClusterName) || addon == nil || aws.ToString(in.AddonName) != aws.ToString(addon.AddonName) {
		return nil, eksNotFound()
	}
	return &eks.DescribeAddonOutput{Addon: addon}, nil
}
