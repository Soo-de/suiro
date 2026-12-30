package awsread_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/smithy-go"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/model"
)

// testAccount is the account ID AWS's documentation uses.
const testAccount = "123456789012"

// fakeData is what one pass over the fake account answers.
type fakeData struct {
	vpcs       []ec2types.Vpc
	subnets    []ec2types.Subnet
	routes     []ec2types.RouteTable
	groups     []ec2types.SecurityGroup
	acls       []ec2types.NetworkAcl
	enis       []ec2types.NetworkInterface
	nats       []ec2types.NatGateway
	instances  []ec2types.Instance
	dbs        []rdstypes.DBInstance
	cluster    *ekstypes.Cluster
	nodegroups []ekstypes.Nodegroup
	// gone are node group names that are listed but no longer described.
	gone  []string
	addon *ekstypes.Addon
	// fargate are the Fargate profiles; goneFargate are names listed but no
	// longer described.
	fargate     []ekstypes.FargateProfile
	goneFargate []string
}

// fakeCloud implements the three client interfaces. A pass starts at each
// DescribeVpcs call; pass n answers from passes[n-1], or the last one.
type fakeCloud struct {
	passes []fakeData
	// fail returns the error of a call, or nil.
	fail func(action string, pass int) error

	mu    sync.Mutex
	pass  int
	calls []string
}

func fakeNew(passes ...fakeData) *fakeCloud { return &fakeCloud{passes: passes} }

func (f *fakeCloud) wantCall(action string) (fakeData, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if action == "ec2:DescribeVpcs" {
		f.pass++
	}
	f.calls = append(f.calls, action)
	d := f.passes[max(0, min(f.pass, len(f.passes))-1)]
	if f.fail != nil {
		if err := f.fail(action, f.pass); err != nil {
			return d, err
		}
	}
	return d, nil
}

func (f *fakeCloud) wantCount(action string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == action {
			n++
		}
	}
	return n
}

func (f *fakeCloud) wantCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeCloud) DescribeVpcs(_ context.Context, _ *ec2.DescribeVpcsInput, _ ...func(*ec2.Options)) (*ec2.DescribeVpcsOutput, error) {
	d, err := f.wantCall("ec2:DescribeVpcs")
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeVpcsOutput{Vpcs: d.vpcs}, nil
}

func (f *fakeCloud) DescribeSubnets(_ context.Context, _ *ec2.DescribeSubnetsInput, _ ...func(*ec2.Options)) (*ec2.DescribeSubnetsOutput, error) {
	d, err := f.wantCall("ec2:DescribeSubnets")
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeSubnetsOutput{Subnets: d.subnets}, nil
}

func (f *fakeCloud) DescribeRouteTables(_ context.Context, _ *ec2.DescribeRouteTablesInput, _ ...func(*ec2.Options)) (*ec2.DescribeRouteTablesOutput, error) {
	d, err := f.wantCall("ec2:DescribeRouteTables")
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeRouteTablesOutput{RouteTables: d.routes}, nil
}

func (f *fakeCloud) DescribeSecurityGroups(_ context.Context, _ *ec2.DescribeSecurityGroupsInput, _ ...func(*ec2.Options)) (*ec2.DescribeSecurityGroupsOutput, error) {
	d, err := f.wantCall("ec2:DescribeSecurityGroups")
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeSecurityGroupsOutput{SecurityGroups: d.groups}, nil
}

func (f *fakeCloud) DescribeNetworkAcls(_ context.Context, _ *ec2.DescribeNetworkAclsInput, _ ...func(*ec2.Options)) (*ec2.DescribeNetworkAclsOutput, error) {
	d, err := f.wantCall("ec2:DescribeNetworkAcls")
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeNetworkAclsOutput{NetworkAcls: d.acls}, nil
}

func (f *fakeCloud) DescribeNetworkInterfaces(_ context.Context, _ *ec2.DescribeNetworkInterfacesInput, _ ...func(*ec2.Options)) (*ec2.DescribeNetworkInterfacesOutput, error) {
	d, err := f.wantCall("ec2:DescribeNetworkInterfaces")
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeNetworkInterfacesOutput{NetworkInterfaces: d.enis}, nil
}

func (f *fakeCloud) DescribeNatGateways(_ context.Context, _ *ec2.DescribeNatGatewaysInput, _ ...func(*ec2.Options)) (*ec2.DescribeNatGatewaysOutput, error) {
	d, err := f.wantCall("ec2:DescribeNatGateways")
	if err != nil {
		return nil, err
	}
	return &ec2.DescribeNatGatewaysOutput{NatGateways: d.nats}, nil
}

func (f *fakeCloud) DescribeInstances(_ context.Context, _ *ec2.DescribeInstancesInput, _ ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error) {
	d, err := f.wantCall("ec2:DescribeInstances")
	if err != nil {
		return nil, err
	}
	out := &ec2.DescribeInstancesOutput{}
	if len(d.instances) > 0 {
		out.Reservations = []ec2types.Reservation{{OwnerId: aws.String(testAccount), Instances: d.instances}}
	}
	return out, nil
}

func (f *fakeCloud) DescribeDBInstances(_ context.Context, _ *rds.DescribeDBInstancesInput, _ ...func(*rds.Options)) (*rds.DescribeDBInstancesOutput, error) {
	d, err := f.wantCall("rds:DescribeDBInstances")
	if err != nil {
		return nil, err
	}
	return &rds.DescribeDBInstancesOutput{DBInstances: d.dbs}, nil
}

func (f *fakeCloud) DescribeCluster(_ context.Context, in *eks.DescribeClusterInput, _ ...func(*eks.Options)) (*eks.DescribeClusterOutput, error) {
	d, err := f.wantCall("eks:DescribeCluster")
	if err != nil {
		return nil, err
	}
	if d.cluster == nil || aws.ToString(in.Name) != aws.ToString(d.cluster.Name) {
		return nil, &ekstypes.ResourceNotFoundException{}
	}
	return &eks.DescribeClusterOutput{Cluster: d.cluster}, nil
}

func (f *fakeCloud) ListNodegroups(_ context.Context, _ *eks.ListNodegroupsInput, _ ...func(*eks.Options)) (*eks.ListNodegroupsOutput, error) {
	d, err := f.wantCall("eks:ListNodegroups")
	if err != nil {
		return nil, err
	}
	out := &eks.ListNodegroupsOutput{}
	for _, n := range d.nodegroups {
		out.Nodegroups = append(out.Nodegroups, aws.ToString(n.NodegroupName))
	}
	out.Nodegroups = append(out.Nodegroups, d.gone...)
	return out, nil
}

func (f *fakeCloud) DescribeNodegroup(_ context.Context, in *eks.DescribeNodegroupInput, _ ...func(*eks.Options)) (*eks.DescribeNodegroupOutput, error) {
	d, err := f.wantCall("eks:DescribeNodegroup")
	if err != nil {
		return nil, err
	}
	for i := range d.nodegroups {
		if aws.ToString(d.nodegroups[i].NodegroupName) == aws.ToString(in.NodegroupName) {
			return &eks.DescribeNodegroupOutput{Nodegroup: &d.nodegroups[i]}, nil
		}
	}
	return nil, &ekstypes.ResourceNotFoundException{}
}

func (f *fakeCloud) DescribeAddon(_ context.Context, in *eks.DescribeAddonInput, _ ...func(*eks.Options)) (*eks.DescribeAddonOutput, error) {
	d, err := f.wantCall("eks:DescribeAddon")
	if err != nil {
		return nil, err
	}
	if d.addon == nil || aws.ToString(in.AddonName) != aws.ToString(d.addon.AddonName) {
		return nil, &ekstypes.ResourceNotFoundException{}
	}
	return &eks.DescribeAddonOutput{Addon: d.addon}, nil
}

func (f *fakeCloud) ListFargateProfiles(_ context.Context, _ *eks.ListFargateProfilesInput, _ ...func(*eks.Options)) (*eks.ListFargateProfilesOutput, error) {
	d, err := f.wantCall("eks:ListFargateProfiles")
	if err != nil {
		return nil, err
	}
	out := &eks.ListFargateProfilesOutput{}
	for _, p := range d.fargate {
		out.FargateProfileNames = append(out.FargateProfileNames, aws.ToString(p.FargateProfileName))
	}
	out.FargateProfileNames = append(out.FargateProfileNames, d.goneFargate...)
	return out, nil
}

func (f *fakeCloud) DescribeFargateProfile(_ context.Context, in *eks.DescribeFargateProfileInput, _ ...func(*eks.Options)) (*eks.DescribeFargateProfileOutput, error) {
	d, err := f.wantCall("eks:DescribeFargateProfile")
	if err != nil {
		return nil, err
	}
	for i := range d.fargate {
		if aws.ToString(d.fargate[i].FargateProfileName) == aws.ToString(in.FargateProfileName) {
			return &eks.DescribeFargateProfileOutput{FargateProfile: &d.fargate[i]}, nil
		}
	}
	return nil, &ekstypes.ResourceNotFoundException{}
}

func fakeAPIError(code, message string) error {
	return &smithy.GenericAPIError{Code: code, Message: message}
}

func fakeClients(f *fakeCloud) func(model.AWSSource) awsread.Clients {
	return func(model.AWSSource) awsread.Clients {
		return awsread.Clients{EC2: f, RDS: f, EKS: f}
	}
}

func testSource() model.Source {
	return model.Source{
		ID:   "aws/prod",
		Kind: model.SourceAWS,
		AWS:  &model.AWSSource{Region: "eu-central-1", VPCID: "vpc-0aaa", ClusterName: "lab"},
	}
}

func testRead(t *testing.T, f *fakeCloud, src model.Source) (awsread.Result, error) {
	t.Helper()
	r, err := awsread.NewReader(awsread.Config{Clients: fakeClients(f), ReadTimeout: time.Minute})
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	return r.Read(context.Background(), src)
}

// testFull is one consistent VPC with one object of every kind.
func testFull() fakeData {
	s := aws.String
	return fakeData{
		vpcs: []ec2types.Vpc{{VpcId: s("vpc-0aaa"), CidrBlock: s("10.0.0.0/16"), IsDefault: aws.Bool(false), OwnerId: s(testAccount)}},
		subnets: []ec2types.Subnet{{
			SubnetId: s("subnet-0a"), VpcId: s("vpc-0aaa"), CidrBlock: s("10.0.1.0/24"), OwnerId: s(testAccount),
			SubnetArn: s("arn:aws:ec2:eu-central-1:" + testAccount + ":subnet/subnet-0a"),
		}},
		routes: []ec2types.RouteTable{{
			RouteTableId: s("rtb-0a"), VpcId: s("vpc-0aaa"), OwnerId: s(testAccount),
			Associations: []ec2types.RouteTableAssociation{{SubnetId: s("subnet-0a"), Main: aws.Bool(false)}},
			Routes: []ec2types.Route{
				{DestinationCidrBlock: s("10.0.0.0/16"), GatewayId: s("local"), State: ec2types.RouteStateActive},
				{DestinationCidrBlock: s("0.0.0.0/0"), NatGatewayId: s("nat-0a"), State: ec2types.RouteStateActive},
			},
		}},
		groups: []ec2types.SecurityGroup{{
			GroupId: s("sg-0a"), GroupName: s("web"), VpcId: s("vpc-0aaa"), OwnerId: s(testAccount),
			Description: s("SENTINEL group"),
			IpPermissions: []ec2types.IpPermission{{
				IpProtocol: s("tcp"), FromPort: aws.Int32(443), ToPort: aws.Int32(443),
				IpRanges:         []ec2types.IpRange{{CidrIp: s("10.0.0.0/8"), Description: s("SENTINEL range")}},
				UserIdGroupPairs: []ec2types.UserIdGroupPair{{GroupId: s("sg-0a"), UserId: s(testAccount), Description: s("SENTINEL pair")}},
			}},
			IpPermissionsEgress: []ec2types.IpPermission{},
		}},
		acls: []ec2types.NetworkAcl{{
			NetworkAclId: s("acl-0a"), VpcId: s("vpc-0aaa"), OwnerId: s(testAccount),
			Associations: []ec2types.NetworkAclAssociation{{SubnetId: s("subnet-0a")}},
			Entries: []ec2types.NetworkAclEntry{{
				RuleNumber: aws.Int32(100), Egress: aws.Bool(false), Protocol: s("-1"),
				RuleAction: ec2types.RuleActionAllow, CidrBlock: s("0.0.0.0/0"),
			}},
		}},
		enis: []ec2types.NetworkInterface{{
			NetworkInterfaceId: s("eni-0a"), SubnetId: s("subnet-0a"), VpcId: s("vpc-0aaa"),
			OwnerId: s(testAccount), RequesterId: s("SENTINEL-requester"),
			Groups:     []ec2types.GroupIdentifier{{GroupId: s("sg-0a")}},
			Attachment: &ec2types.NetworkInterfaceAttachment{InstanceId: s("i-0a"), InstanceOwnerId: s(testAccount)},
			TagSet:     []ec2types.Tag{{Key: s("team"), Value: s("SENTINEL-eni")}},
		}},
		nats: []ec2types.NatGateway{{NatGatewayId: s("nat-0a"), SubnetId: s("subnet-0a"), VpcId: s("vpc-0aaa"), State: ec2types.NatGatewayStateAvailable}},
		instances: []ec2types.Instance{{
			InstanceId: s("i-0a"), SubnetId: s("subnet-0a"), VpcId: s("vpc-0aaa"),
			SecurityGroups:     []ec2types.GroupIdentifier{{GroupId: s("sg-0a")}},
			NetworkInterfaces:  []ec2types.InstanceNetworkInterface{{NetworkInterfaceId: s("eni-0a"), OwnerId: s(testAccount)}},
			IamInstanceProfile: &ec2types.IamInstanceProfile{Arn: s("arn:aws:iam::" + testAccount + ":instance-profile/n")},
			Tags: []ec2types.Tag{
				{Key: s("eks:cluster-name"), Value: s("lab")},
				{Key: s("eks:nodegroup-name"), Value: s("ng-a")},
				{Key: s("team"), Value: s("payments")},
				{Key: s("other"), Value: s("SENTINEL-tag")},
			},
		}},
		dbs: []rdstypes.DBInstance{{
			DBInstanceIdentifier: s("orders"), PubliclyAccessible: aws.Bool(false),
			DBInstanceArn:     s("arn:aws:rds:eu-central-1:" + testAccount + ":db:orders"),
			Endpoint:          &rdstypes.Endpoint{Port: aws.Int32(5432), Address: s("SENTINEL-host")},
			VpcSecurityGroups: []rdstypes.VpcSecurityGroupMembership{{VpcSecurityGroupId: s("sg-0a")}},
			DBSubnetGroup: &rdstypes.DBSubnetGroup{VpcId: s("vpc-0aaa"),
				Subnets: []rdstypes.Subnet{{SubnetIdentifier: s("subnet-0a")}}},
			TagList: []rdstypes.Tag{{Key: s("team"), Value: s("orders-team")}, {Key: s("other"), Value: s("SENTINEL-dbtag")}},
		}},
		cluster: &ekstypes.Cluster{
			Name: s("lab"), Version: s("1.33"),
			Arn:     s("arn:aws:eks:eu-central-1:" + testAccount + ":cluster/lab"),
			RoleArn: s("arn:aws:iam::" + testAccount + ":role/eks"),
			Tags:    map[string]string{"team": "SENTINEL-cluster-tag"},
			ResourcesVpcConfig: &ekstypes.VpcConfigResponse{
				VpcId: s("vpc-0aaa"), SubnetIds: []string{"subnet-0a"},
				SecurityGroupIds: []string{"sg-0a"}, ClusterSecurityGroupId: s("sg-0a"),
			},
		},
		nodegroups: []ekstypes.Nodegroup{{
			NodegroupName: s("ng-a"), ClusterName: s("lab"), Subnets: []string{"subnet-0a"},
			NodeRole:     s("arn:aws:iam::" + testAccount + ":role/node"),
			NodegroupArn: s("arn:aws:eks:eu-central-1:" + testAccount + ":nodegroup/lab/ng-a/x"),
			Tags:         map[string]string{"team": "SENTINEL-ng-tag"},
			Resources:    &ekstypes.NodegroupResources{RemoteAccessSecurityGroup: s("sg-0a")},
		}},
		addon: &ekstypes.Addon{
			AddonName: s("vpc-cni"), AddonVersion: s("v1.19.0-eksbuild.1"),
			AddonArn:            s("arn:aws:eks:eu-central-1:" + testAccount + ":addon/lab/vpc-cni/x"),
			ConfigurationValues: s(`{"enableNetworkPolicy":"true","env":{"OTHER":"SENTINEL-env"}}`),
		},
	}
}

// fakeNameless answers EKS describe calls with whatever the fake data holds,
// without matching names, so an answer can lack one.
type fakeNameless struct{ *fakeCloud }

func (f fakeNameless) DescribeCluster(_ context.Context, _ *eks.DescribeClusterInput, _ ...func(*eks.Options)) (*eks.DescribeClusterOutput, error) {
	d, err := f.wantCall("eks:DescribeCluster")
	if err != nil {
		return nil, err
	}
	return &eks.DescribeClusterOutput{Cluster: d.cluster}, nil
}

func (f fakeNameless) ListNodegroups(_ context.Context, _ *eks.ListNodegroupsInput, _ ...func(*eks.Options)) (*eks.ListNodegroupsOutput, error) {
	if _, err := f.wantCall("eks:ListNodegroups"); err != nil {
		return nil, err
	}
	return &eks.ListNodegroupsOutput{Nodegroups: []string{"ng-a"}}, nil
}

func (f fakeNameless) DescribeNodegroup(_ context.Context, _ *eks.DescribeNodegroupInput, _ ...func(*eks.Options)) (*eks.DescribeNodegroupOutput, error) {
	d, err := f.wantCall("eks:DescribeNodegroup")
	if err != nil {
		return nil, err
	}
	return &eks.DescribeNodegroupOutput{Nodegroup: &d.nodegroups[0]}, nil
}

func (f fakeNameless) ListFargateProfiles(_ context.Context, _ *eks.ListFargateProfilesInput, _ ...func(*eks.Options)) (*eks.ListFargateProfilesOutput, error) {
	d, err := f.wantCall("eks:ListFargateProfiles")
	if err != nil {
		return nil, err
	}
	out := &eks.ListFargateProfilesOutput{}
	if len(d.fargate) > 0 {
		out.FargateProfileNames = []string{"fp-a"}
	}
	return out, nil
}

func (f fakeNameless) DescribeFargateProfile(_ context.Context, _ *eks.DescribeFargateProfileInput, _ ...func(*eks.Options)) (*eks.DescribeFargateProfileOutput, error) {
	d, err := f.wantCall("eks:DescribeFargateProfile")
	if err != nil {
		return nil, err
	}
	return &eks.DescribeFargateProfileOutput{FargateProfile: &d.fargate[0]}, nil
}

func (f fakeNameless) DescribeAddon(_ context.Context, _ *eks.DescribeAddonInput, _ ...func(*eks.Options)) (*eks.DescribeAddonOutput, error) {
	d, err := f.wantCall("eks:DescribeAddon")
	if err != nil {
		return nil, err
	}
	return &eks.DescribeAddonOutput{Addon: d.addon}, nil
}
