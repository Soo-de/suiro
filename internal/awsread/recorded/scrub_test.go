package recorded_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/awsread/recorded"
	"github.com/Soo-de/suiro/internal/model"
)

// The account numbers of AWS's documentation.
const (
	testOwner = "123456789012"
	testPeer  = "111122223333"
	testZero  = "000000000000"
	// testARNOnly is in the raw files only inside an ARN; testPeer only as a
	// whole string.
	testARNOnly = "444455556666"
	// testSubnet and testGroup hold 12 decimal digits that are no account.
	testSubnet = "subnet-0a987654321098bcd"
	testGroup  = "sg-0fedcba987654321098"
)

// testToken is secret-shaped and built at run time.
var testToken = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("token ", 8)))

// wantRaw is the output of one record.sh run, in the AWS CLI's JSON shapes
// (PascalCase for EC2 and RDS, lowerCamel for EKS).
func wantRaw() fstest.MapFS {
	r := strings.NewReplacer("OWNER", testOwner, "PEER", testPeer, "ARNONLY", testARNOnly, "SUBNET", testSubnet,
		"GROUP", testGroup, "TOKEN", testToken)
	files := map[string]string{
		"ec2-describe-vpcs.json": `{"Vpcs":[{"OwnerId":"OWNER","VpcId":"vpc-0aaa","CidrBlock":"10.0.0.0/16","IsDefault":false,
			"State":"available","Tags":[{"Key":"Name","Value":"SENTINEL-OWNER"}]}]}`,
		"ec2-describe-subnets.json": `{"Subnets":[
			{"OwnerId":"OWNER","SubnetId":"SUBNET","VpcId":"vpc-0aaa","CidrBlock":"10.0.1.0/24","MapPublicIpOnLaunch":false,
			 "SubnetArn":"arn:aws:ec2:eu-central-1:OWNER:subnet/SUBNET","Tags":[{"Key":"Name","Value":"SENTINEL-subnet"}]},
			{"SubnetId":"subnet-0b","VpcId":"vpc-0aaa","SubnetArn":"arn:aws:ec2:eu-central-1:ARNONLY:subnet/subnet-0b"},
			{"SubnetId":"subnet-0c","VpcId":"vpc-0aaa"},
			{"SubnetId":"subnet-0d","VpcId":"vpc-0aaa"},{"SubnetId":"subnet-0e","VpcId":"vpc-0aaa"}]}`,
		"ec2-describe-route-tables.json": `{"RouteTables":[{"OwnerId":"OWNER","RouteTableId":"rtb-0a","VpcId":"vpc-0aaa",
			"Associations":[{"Main":false,"SubnetId":"SUBNET","RouteTableId":"rtb-0a"}],
			"Routes":[{"DestinationCidrBlock":"10.0.0.0/16","GatewayId":"local","State":"active","Origin":"CreateRouteTable"},
			{"DestinationCidrBlock":"10.9.0.0/16","VpcPeeringConnectionId":"pcx-0a","State":"active","InstanceOwnerId":"PEER"}]}]}`,
		"ec2-describe-security-groups.json": `{"SecurityGroups":[{"OwnerId":"OWNER","GroupId":"GROUP","GroupName":"logs-OWNER",
			"Description":"SENTINEL for OWNER","VpcId":"vpc-0aaa",
			"SecurityGroupArn":"arn:aws:ec2:eu-central-1:OWNER:security-group/GROUP",
			"IpPermissions":[{"IpProtocol":"tcp","FromPort":443,"ToPort":443,
			 "IpRanges":[{"CidrIp":"10.0.0.0/8","Description":"SENTINEL-range"}],
			 "UserIdGroupPairs":[{"GroupId":"sg-0peer","UserId":"PEER","Description":"SENTINEL-pair"}]}],
			"IpPermissionsEgress":[]}]}`,
		"ec2-describe-network-acls.json": `{"NetworkAcls":[{"OwnerId":"OWNER","NetworkAclId":"acl-0a","VpcId":"vpc-0aaa","IsDefault":true,
			"Associations":[{"SubnetId":"SUBNET","NetworkAclId":"acl-0a"}],
			"Entries":[{"RuleNumber":100,"Egress":false,"Protocol":"-1","RuleAction":"allow","CidrBlock":"0.0.0.0/0"}]}]}`,
		"ec2-describe-network-interfaces.json": `{"NetworkInterfaces":[{"NetworkInterfaceId":"eni-0a","SubnetId":"SUBNET",
			"VpcId":"vpc-0aaa","OwnerId":"OWNER","RequesterId":"PEER","RequesterManaged":false,
			"Description":"arn:aws:ecs:eu-central-1:OWNER:attachment/SENTINEL",
			"Groups":[{"GroupId":"GROUP","GroupName":"logs-OWNER"}],
			"Attachment":{"InstanceId":"i-0a","InstanceOwnerId":"OWNER","AttachTime":"2026-01-02T03:04:05+00:00"},
			"TagSet":[{"Key":"owner","Value":"SENTINEL-OWNER"}]}]}`,
		"ec2-describe-nat-gateways.json": `{"NatGateways":[]}`,
		"ec2-describe-instances.json": `{"Reservations":[{"OwnerId":"OWNER","ReservationId":"r-0a","Instances":[
			{"InstanceId":"i-0a","SubnetId":"SUBNET","VpcId":"vpc-0aaa","LaunchTime":"2026-01-02T03:04:05+00:00",
			 "SecurityGroups":[{"GroupId":"GROUP"}],"NetworkInterfaces":[{"NetworkInterfaceId":"eni-0a","OwnerId":"OWNER"}],
			 "IamInstanceProfile":{"Arn":"arn:aws:iam::OWNER:instance-profile/n"},
			 "Tags":[{"Key":"eks:cluster-name","Value":"lab"},{"Key":"team","Value":"SENTINEL-team"}]}]},
			{"OwnerId":"OWNER","Instances":[{"InstanceId":"i-0b","SubnetId":"subnet-0b","VpcId":"vpc-0aaa"}]}]}`,
		"rds-describe-db-instances.json": `{"DBInstances":[
			{"DBInstanceIdentifier":"orders","DBInstanceArn":"arn:aws:rds:eu-central-1:OWNER:db:orders",
			 "PubliclyAccessible":false,"InstanceCreateTime":"2026-01-02T03:04:05.123000+00:00","MasterUsername":"SENTINEL-user",
			 "Endpoint":{"Address":"SENTINEL.rds.amazonaws.com","Port":5432},
			 "VpcSecurityGroups":[{"VpcSecurityGroupId":"GROUP","Status":"active"}],
			 "DBSubnetGroup":{"VpcId":"vpc-0aaa","DBSubnetGroupArn":"arn:aws:rds:eu-central-1:OWNER:subgrp:x",
			  "Subnets":[{"SubnetIdentifier":"SUBNET"}]},
			 "TagList":[{"Key":"team","Value":"SENTINEL-dbteam"}]},
			{"DBInstanceIdentifier":"elsewhere","DBSubnetGroup":{"VpcId":"vpc-0bbb"}},
			{"DBInstanceIdentifier":"no-group"}]}`,
		"eks-describe-cluster.json": `{"cluster":{"name":"lab","arn":"arn:aws:eks:eu-central-1:OWNER:cluster/lab","version":"1.33",
			"createdAt":"2026-01-02T03:04:05.123000+03:00","roleArn":"arn:aws:iam::OWNER:role/eks",
			"identity":{"oidc":{"issuer":"SENTINEL-issuer"}},"certificateAuthority":{"data":"TOKEN"},
			"resourcesVpcConfig":{"vpcId":"vpc-0aaa","subnetIds":["SUBNET","subnet-0b"],"securityGroupIds":[],
			 "clusterSecurityGroupId":"GROUP"},
			"tags":{"owner":"SENTINEL-OWNER"}}}`,
		"eks-describe-nodegroup-ng-a.json": `{"nodegroup":{"nodegroupName":"ng-a","clusterName":"lab","subnets":["SUBNET"],
			"nodegroupArn":"arn:aws:eks:eu-central-1:OWNER:nodegroup/lab/ng-a/x","nodeRole":"arn:aws:iam::OWNER:role/node",
			"createdAt":"2026-01-02T03:04:05.123000+03:00","labels":{"account":"acct-OWNER","empty":""},
			"tags":{"owner":"SENTINEL-OWNER"}}}`,
		"eks-describe-nodegroup-ng-b.json": `{"nodegroup":{"nodegroupName":"ng-b","clusterName":"lab","subnets":["subnet-0b"],
			"labels":{"PEER-team":"x","from-arn":"acct-ARNONLY","both":"ARNONLY-PEER"}}}`,
		"eks-describe-nodegroup-ng-c.json": `{"nodegroup":{"nodegroupName":"ng-c","clusterName":"lab","subnets":["subnet-0c"]}}`,
		"eks-describe-addon-vpc-cni.json": `{"addon":{"addonName":"vpc-cni","addonVersion":"v1.19.0-eksbuild.1",
			"addonArn":"arn:aws:eks:eu-central-1:OWNER:addon/lab/vpc-cni/x","serviceAccountRoleArn":"arn:aws:iam::OWNER:role/cni",
			"configurationValues":"{\"enableNetworkPolicy\":\"true\",\"env\":{\"ENABLE_POD_ENI\":\"true\",\"SECRET\":\"TOKEN\",\"ROLE\":\"arn:aws:iam::OWNER:role/x\"}}"}}`,
		// Files a read does not take.
		"ec2-describe-security-group-rules.json": `{"SecurityGroupRules":[{"GroupOwnerId":"OWNER","Description":"SENTINEL"}]}`,
		"kubernetes-pods.json":                   `SENTINEL not JSON`,
		"eks-describe-addon-coredns.json":        `{"addon":{"addonName":"coredns","configurationValues":"SENTINEL"}}`,
		"eks-list-nodegroups.json":               `{"nodegroups":["ng-a","ng-b","ng-c"]}`,
	}
	m := fstest.MapFS{}
	for name, content := range files {
		m[name] = &fstest.MapFile{Data: []byte(r.Replace(content))}
	}
	return m
}

func wantScrub(t *testing.T, raw fs.FS) []byte {
	t.Helper()
	doc, err := recorded.Scrub(raw)
	if err != nil {
		t.Fatalf("Scrub: %v", err)
	}
	return doc
}

func wantRead(t *testing.T, doc []byte) (*recorded.Recording, map[model.ObjectKey]model.Object) {
	t.Helper()
	rec, err := recorded.Load(doc)
	if err != nil {
		t.Fatalf("Load: %v\n%s", err, doc)
	}
	r, err := awsread.NewReader(awsread.Config{Clients: rec.Clients, ReadTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	src := rec.AWSSource("eu-central-1")
	res, err := r.Read(context.Background(), model.Source{ID: "aws/prod", Kind: model.SourceAWS, AWS: &src})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(res.Problems) != 0 {
		t.Errorf("problems %+v", res.Problems)
	}
	objects := map[model.ObjectKey]model.Object{}
	for _, o := range res.Objects {
		objects[o.Key] = o
	}
	return rec, objects
}

type wantDocument struct {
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

// wantDecode reads the document by the SDK's field names, refusing others.
func wantDecode(t *testing.T, doc []byte) wantDocument {
	t.Helper()
	var d wantDocument
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		t.Fatalf("%v in %s", err, doc)
	}
	return d
}

// Criterion 37.
func TestScrubDropsAccountsAndSecrets(t *testing.T) {
	doc := wantScrub(t, wantRaw())
	text := string(doc)
	for _, s := range []string{testOwner, testPeer, testARNOnly, "arn:", "SENTINEL", testToken, "OwnerId", "UserId\"", "RequesterId"} {
		if strings.Contains(text, s) {
			t.Errorf("the document holds %q:\n%s", s, text)
		}
	}
	d := wantDecode(t, doc)
	if d.Cluster == nil || d.Addon == nil || len(d.Nodegroups) != 3 || len(d.Instances) != 2 || len(d.DBInstances) != 1 {
		t.Fatalf("document %s", text)
	}
	if *d.Cluster.Name != "lab" {
		t.Errorf("cluster %q", *d.Cluster.Name)
	}
	for _, n := range d.Nodegroups {
		if *n.ClusterName != *d.Cluster.Name {
			t.Errorf("node group cluster %q", *n.ClusterName)
		}
	}
	vpc := d.Cluster.ResourcesVpcConfig
	if !slices.Contains(vpc.SubnetIds, *d.Instances[0].SubnetId) || *vpc.ClusterSecurityGroupId != *d.SecurityGroups[0].GroupId {
		t.Errorf("references no longer match: %s", text)
	}
	// Account numbers inside kept strings become zeros.
	if got := *d.SecurityGroups[0].GroupName; got != "logs-"+testZero {
		t.Errorf("group name %q", got)
	}
	i := slices.IndexFunc(d.Nodegroups, func(n ekstypes.Nodegroup) bool { return *n.NodegroupName == "ng-a" })
	if got := d.Nodegroups[i].Labels["account"]; got != "acct-"+testZero {
		t.Errorf("label %q", got)
	}
	// Criterion 49: whichever form the raw files hold the account in, two in one
	// string, and in a label's key.
	i = slices.IndexFunc(d.Nodegroups, func(n ekstypes.Nodegroup) bool { return *n.NodegroupName == "ng-b" })
	labels := map[string]string{testZero + "-team": "x", "from-arn": "acct-" + testZero, "both": testZero + "-" + testZero}
	if got := d.Nodegroups[i].Labels; !reflect.DeepEqual(got, labels) {
		t.Errorf("labels %v, want %v", got, labels)
	}
	// ConfigurationValues is the JSON text of its reduced object.
	var values any
	if err := json.Unmarshal([]byte(*d.Addon.ConfigurationValues), &values); err != nil {
		t.Fatalf("ConfigurationValues: %v", err)
	}
	want := map[string]any{"enableNetworkPolicy": "true", "env": map[string]any{"ENABLE_POD_ENI": "true"}}
	if !reflect.DeepEqual(values, want) {
		t.Errorf("ConfigurationValues %v, want %v", values, want)
	}
}

// wantFromRaw reduces every object of the raw files itself. The SDK's field
// names match the CLI's, up to case.
func wantFromRaw(t *testing.T, raw fstest.MapFS) map[model.ObjectKey]any {
	t.Helper()
	out := map[model.ObjectKey]any{}
	add := func(kind model.ObjectKind, id string, v any) {
		body, err := awsread.Reduce(kind, v)
		if err != nil {
			t.Fatalf("Reduce(%s): %v", kind, err)
		}
		var decoded any
		text := strings.NewReplacer(testOwner, testZero, testPeer, testZero, testARNOnly, testZero).Replace(string(body))
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			t.Fatal(err)
		}
		out[model.NewObjectKey(kind, "", id)] = decoded
	}
	for name, f := range raw {
		var file struct {
			Vpcs              []ec2types.Vpc
			Subnets           []ec2types.Subnet
			RouteTables       []ec2types.RouteTable
			SecurityGroups    []ec2types.SecurityGroup
			NetworkAcls       []ec2types.NetworkAcl
			NetworkInterfaces []ec2types.NetworkInterface
			Reservations      []ec2types.Reservation
			DBInstances       []rdstypes.DBInstance
			Cluster           *ekstypes.Cluster
			Nodegroup         *ekstypes.Nodegroup
			Addon             *ekstypes.Addon
			FargateProfile    *ekstypes.FargateProfile
		}
		if !strings.HasPrefix(name, "ec2-") && !strings.HasPrefix(name, "rds-") && !strings.HasPrefix(name, "eks-describe-") ||
			name == "ec2-describe-security-group-rules.json" || name == "eks-describe-addon-coredns.json" {
			continue
		}
		if err := json.Unmarshal(f.Data, &file); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, v := range file.Vpcs {
			add(model.KindVPC, *v.VpcId, v)
		}
		for _, v := range file.Subnets {
			add(model.KindSubnet, *v.SubnetId, v)
		}
		for _, v := range file.RouteTables {
			add(model.KindRouteTable, *v.RouteTableId, v)
		}
		for _, v := range file.SecurityGroups {
			add(model.KindSecurityGroup, *v.GroupId, v)
		}
		for _, v := range file.NetworkAcls {
			add(model.KindNetworkACL, *v.NetworkAclId, v)
		}
		for _, v := range file.NetworkInterfaces {
			add(model.KindNetworkInterface, *v.NetworkInterfaceId, v)
		}
		for _, r := range file.Reservations {
			for _, v := range r.Instances {
				add(model.KindInstance, *v.InstanceId, v)
			}
		}
		for _, v := range file.DBInstances {
			if v.DBSubnetGroup != nil && *v.DBSubnetGroup.VpcId == "vpc-0aaa" {
				add(model.KindDBInstance, *v.DBInstanceIdentifier, v)
			}
		}
		if file.Cluster != nil {
			add(model.KindEKSCluster, *file.Cluster.Name, file.Cluster)
		}
		if file.Nodegroup != nil {
			add(model.KindNodegroup, *file.Nodegroup.NodegroupName, file.Nodegroup)
		}
		if file.Addon != nil {
			add(model.KindEKSAddon, *file.Addon.AddonName, file.Addon)
		}
		if file.FargateProfile != nil {
			add(model.KindFargateProfile, *file.FargateProfile.FargateProfileName, file.FargateProfile)
		}
	}
	return out
}

// Criteria 38 and 39: the replay of the scrubbed document gives the bodies of
// the raw content, IDs with long digit runs included.
func TestReplayGivesTheRawBodies(t *testing.T) {
	raw := wantRaw()
	_, objects := wantRead(t, wantScrub(t, raw))
	want := wantFromRaw(t, raw)
	for key, body := range want {
		o, ok := objects[key]
		if !ok {
			t.Errorf("%s was not read", key)
			continue
		}
		var got any
		if err := json.Unmarshal(o.Body, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, body) {
			t.Errorf("%s:\n%v\nwant\n%v", key, got, body)
		}
	}
	if len(objects) != len(want) {
		t.Errorf("%d objects, want %d", len(objects), len(want))
	}
	for _, key := range []model.ObjectKey{
		model.NewObjectKey(model.KindSubnet, "", testSubnet),
		model.NewObjectKey(model.KindSecurityGroup, "", testGroup),
	} {
		if _, ok := objects[key]; !ok {
			t.Errorf("%s: the ID changed", key)
		}
	}
}

// Criterion 50.
func TestReplayAddonValuesThatAreNoObject(t *testing.T) {
	for name, values := range map[string]string{
		"a list": `[1,2]`, "a number": `42`, "a string": `\"text\"`, "plain text": `just text`, "broken": `{`,
	} {
		t.Run(name, func(t *testing.T) {
			raw := wantRaw()
			raw["eks-describe-addon-vpc-cni.json"] = &fstest.MapFile{Data: []byte(
				`{"addon":{"addonName":"vpc-cni","configurationValues":"` + values + `"}}`)}
			_, objects := wantRead(t, wantScrub(t, raw))
			o, ok := objects[model.NewObjectKey(model.KindEKSAddon, "", "vpc-cni")]
			if !ok {
				t.Fatal("no add-on")
			}
			var body map[string]any
			if err := json.Unmarshal(o.Body, &body); err != nil {
				t.Fatal(err)
			}
			if v, present := body["ConfigurationValues"]; !present || v != nil {
				t.Errorf("body %s, want ConfigurationValues null", o.Body)
			}
		})
	}
}

// Criterion 40.
func TestScrubRequiredFiles(t *testing.T) {
	for _, name := range []string{
		"ec2-describe-vpcs.json", "ec2-describe-subnets.json", "ec2-describe-route-tables.json",
		"ec2-describe-security-groups.json", "ec2-describe-network-acls.json", "ec2-describe-network-interfaces.json",
		"ec2-describe-nat-gateways.json", "ec2-describe-instances.json", "rds-describe-db-instances.json",
	} {
		t.Run(name, func(t *testing.T) {
			raw := wantRaw()
			delete(raw, name)
			doc, err := recorded.Scrub(raw)
			if err == nil || !strings.Contains(err.Error(), name) || doc != nil {
				t.Errorf("got %s, %v; want an error naming the file", doc, err)
			}
		})
	}
}

// Criterion 41.
func TestScrubWithoutEKS(t *testing.T) {
	raw := wantRaw()
	for name := range raw {
		if strings.HasPrefix(name, "eks-") {
			delete(raw, name)
		}
	}
	doc := wantScrub(t, raw)
	if d := wantDecode(t, doc); d.Cluster != nil || d.Addon != nil || len(d.Nodegroups) != 0 {
		t.Errorf("document %s", doc)
	}
	rec, objects := wantRead(t, doc)
	if got := rec.AWSSource("eu-west-1"); got != (model.AWSSource{Region: "eu-west-1", VPCID: "vpc-0aaa"}) {
		t.Errorf("source %+v", got)
	}
	for _, o := range objects {
		if strings.HasPrefix(string(o.Kind), "aws:eks/") {
			t.Errorf("read %s", o.Key)
		}
	}
}

// wantRawFargate is wantRaw with the files record.sh writes for each name of a
// Fargate profile.
func wantRawFargate(names ...string) fstest.MapFS {
	raw := wantRaw()
	raw["eks-list-fargate-profiles.json"] = &fstest.MapFile{Data: []byte(`{"fargateProfileNames":["SENTINEL"]}`)}
	for _, name := range names {
		raw["eks-describe-fargate-profile-"+name+".json"] = &fstest.MapFile{Data: []byte(
			`{"fargateProfile":{"fargateProfileName":"` + name + `","clusterName":"lab",
			"fargateProfileArn":"arn:aws:eks:eu-central-1:` + testOwner + `:fargateprofile/lab/` + name + `/x",
			"podExecutionRoleArn":"arn:aws:iam::` + testOwner + `:role/pods","createdAt":"2026-01-02T03:04:05.123000+03:00",
			"subnets":["subnet-0b"],"status":"ACTIVE","tags":{"owner":"SENTINEL-` + testOwner + `"},
			"selectors":[{"namespace":"jobs-*","labels":{"owner":"acct-` + testOwner + `"}},{"namespace":"web"}]}}`)}
	}
	return raw
}

// Criterion 19.
func TestScrubFargateProfiles(t *testing.T) {
	// Three profiles make the recording's list take two pages.
	raw := wantRawFargate("fp-a", "fp-b", "fp-c")
	doc := wantScrub(t, raw)
	for _, s := range []string{testOwner, "arn:", "SENTINEL"} {
		if strings.Contains(string(doc), s) {
			t.Errorf("the document holds %q:\n%s", s, doc)
		}
	}
	if d := wantDecode(t, doc); len(d.FargateProfiles) != 3 {
		t.Fatalf("document %s", doc)
	}
	_, objects := wantRead(t, doc)
	want := wantFromRaw(t, raw)
	if len(objects) != len(want) {
		t.Errorf("%d objects, want %d", len(objects), len(want))
	}
	for _, name := range []string{"fp-a", "fp-b", "fp-c"} {
		key := model.NewObjectKey(model.KindFargateProfile, "", name)
		o, ok := objects[key]
		if !ok {
			t.Errorf("%s was not read", key)
			continue
		}
		var got any
		if err := json.Unmarshal(o.Body, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want[key]) {
			t.Errorf("%s:\n%v\nwant\n%v", key, got, want[key])
		}
	}
}

func TestScrubWithoutFargateProfiles(t *testing.T) {
	doc := wantScrub(t, wantRawFargate())
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(doc, &fields); err != nil {
		t.Fatal(err)
	}
	if v, ok := fields["FargateProfiles"]; ok {
		t.Errorf("FargateProfiles = %s, want no field", v)
	}
	_, objects := wantRead(t, doc)
	for _, o := range objects {
		if o.Kind == model.KindFargateProfile {
			t.Errorf("read %s", o.Key)
		}
	}
}

func TestScrubFargateProfileWithoutTheCluster(t *testing.T) {
	raw := wantRawFargate("fp-a")
	for name := range raw {
		if name == "eks-describe-cluster.json" || strings.HasPrefix(name, "eks-describe-nodegroup-") ||
			name == "eks-describe-addon-vpc-cni.json" {
			delete(raw, name)
		}
	}
	doc, err := recorded.Scrub(raw)
	if err == nil || doc != nil || !strings.Contains(err.Error(), "eks-describe-fargate-profile-fp-a.json") {
		t.Errorf("got %s, %v; want an error naming the profile file", doc, err)
	}
}

// Real public resolvers: outside every special-purpose block.
const (
	testPublicInstance = "8.8.8.8"
	testPublicPod      = "9.9.9.9"
	testPublicNAT      = "1.1.1.1"
)

func wantRawPublic() fstest.MapFS {
	raw := wantRaw()
	files := map[string]string{
		"ec2-describe-instances.json": `{"Reservations":[{"Instances":[{"InstanceId":"i-0a","SubnetId":"` + testSubnet + `",
			"VpcId":"vpc-0aaa","PrivateIpAddress":"10.0.1.30","PublicIpAddress":"` + testPublicInstance + `"}]}]}`,
		"ec2-describe-network-interfaces.json": `{"NetworkInterfaces":[{"NetworkInterfaceId":"eni-0a","SubnetId":"` + testSubnet + `",
			"VpcId":"vpc-0aaa","PrivateIpAddresses":[
			{"Primary":true,"PrivateIpAddress":"10.0.1.30","Association":{"PublicIp":"` + testPublicInstance + `"}},
			{"Primary":false,"PrivateIpAddress":"10.0.1.31","Association":{"PublicIp":"` + testPublicPod + `"}}]}]}`,
		"ec2-describe-nat-gateways.json": `{"NatGateways":[{"NatGatewayId":"nat-0a","SubnetId":"` + testSubnet + `","VpcId":"vpc-0aaa",
			"State":"available","NatGatewayAddresses":[{"PrivateIp":"10.0.1.40","PublicIp":"` + testPublicNAT + `"}]}]}`,
	}
	for name, content := range files {
		raw[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return raw
}

// Criterion 20.
func TestScrubReplacesPublicAddresses(t *testing.T) {
	raw := wantRawPublic()
	doc := wantScrub(t, raw)
	for _, s := range []string{testPublicInstance, testPublicPod, testPublicNAT} {
		if strings.Contains(string(doc), s) {
			t.Errorf("the document holds %s:\n%s", s, doc)
		}
	}
	d := wantDecode(t, doc)
	if len(d.Instances) != 1 || len(d.NetworkInterfaces) != 1 || len(d.NatGateways) != 1 ||
		len(d.NetworkInterfaces[0].PrivateIpAddresses) != 2 || len(d.NatGateways[0].NatGatewayAddresses) != 1 {
		t.Fatalf("document %s", doc)
	}
	public := map[string]string{}
	note := func(original string, got *string) {
		t.Helper()
		if got == nil {
			t.Fatalf("no replacement for %s: %s", original, doc)
		}
		addr, err := netip.ParseAddr(*got)
		if err != nil || !netip.MustParsePrefix("203.0.113.0/24").Contains(addr) {
			t.Errorf("%s became %q, want an address of 203.0.113.0/24", original, *got)
		}
		if old, ok := public[original]; ok && old != *got {
			t.Errorf("%s became both %s and %s", original, old, *got)
		}
		public[original] = *got
	}
	note(testPublicInstance, d.Instances[0].PublicIpAddress)
	for _, a := range d.NetworkInterfaces[0].PrivateIpAddresses {
		original := testPublicPod
		if *a.PrivateIpAddress == "10.0.1.30" {
			original = testPublicInstance
		}
		if a.Association == nil {
			t.Fatalf("no association: %s", doc)
		}
		note(original, a.Association.PublicIp)
	}
	note(testPublicNAT, d.NatGateways[0].NatGatewayAddresses[0].PublicIp)
	if public[testPublicInstance] == public[testPublicPod] || public[testPublicInstance] == public[testPublicNAT] ||
		public[testPublicPod] == public[testPublicNAT] {
		t.Errorf("different addresses share a replacement: %v", public)
	}
	if again := wantScrub(t, wantRawPublic()); !bytes.Equal(again, doc) {
		t.Errorf("two scrubs differ:\n%s\n%s", doc, again)
	}
	// Everything but the public addresses, private ones included, is as in the raw files.
	_, objects := wantRead(t, doc)
	replace := strings.NewReplacer(testPublicInstance, public[testPublicInstance],
		testPublicPod, public[testPublicPod], testPublicNAT, public[testPublicNAT])
	for key, body := range wantFromRaw(t, raw) {
		o, ok := objects[key]
		if !ok {
			t.Errorf("%s was not read", key)
			continue
		}
		text, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		var want, got any
		if err := json.Unmarshal([]byte(replace.Replace(string(text))), &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(o.Body, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n%v\nwant\n%v", key, got, want)
		}
	}
}

// Criterion 21: the range holds 256 addresses.
func TestScrubPublicAddressesRunOut(t *testing.T) {
	rawWith := func(n int) fstest.MapFS {
		addresses := make([]string, n)
		for i := range addresses {
			addresses[i] = fmt.Sprintf(`{"Primary":%t,"PrivateIpAddress":"10.0.%d.%d","Association":{"PublicIp":"8.8.%d.%d"}}`,
				i == 0, i/250, i%250+4, i/250, i%250+1)
		}
		raw := wantRaw()
		raw["ec2-describe-network-interfaces.json"] = &fstest.MapFile{Data: []byte(
			`{"NetworkInterfaces":[{"NetworkInterfaceId":"eni-0a","SubnetId":"` + testSubnet + `","VpcId":"vpc-0aaa",` +
				`"PrivateIpAddresses":[` + strings.Join(addresses, ",") + `]}]}`)}
		return raw
	}
	wantScrub(t, rawWith(200))
	doc, err := recorded.Scrub(rawWith(257))
	if err == nil || doc != nil {
		t.Fatalf("got %d bytes, %v; want an error", len(doc), err)
	}
	if strings.Contains(err.Error(), "8.8.") {
		t.Errorf("the error quotes an address: %v", err)
	}
}

// Criterion 22. Each case puts one CIDR in one place of the raw files.
func TestScrubPublicCIDRs(t *testing.T) {
	places := []struct{ name, file, content string }{
		{"VPC", "ec2-describe-vpcs.json", `{"Vpcs":[{"VpcId":"vpc-0aaa","CidrBlock":"CIDR"}]}`},
		{"Security Group ingress", "ec2-describe-security-groups.json", `{"SecurityGroups":[{"GroupId":"` + testGroup + `","VpcId":"vpc-0aaa",
			"IpPermissions":[{"IpProtocol":"tcp","FromPort":443,"ToPort":443,"IpRanges":[{"CidrIp":"CIDR"}]}]}]}`},
		{"Security Group egress", "ec2-describe-security-groups.json", `{"SecurityGroups":[{"GroupId":"` + testGroup + `","VpcId":"vpc-0aaa",
			"IpPermissionsEgress":[{"IpProtocol":"-1","IpRanges":[{"CidrIp":"CIDR"}]}]}]}`},
		{"ACL entry", "ec2-describe-network-acls.json", `{"NetworkAcls":[{"NetworkAclId":"acl-0a","VpcId":"vpc-0aaa",
			"Entries":[{"RuleNumber":100,"Egress":false,"Protocol":"-1","RuleAction":"allow","CidrBlock":"CIDR"}]}]}`},
		{"route destination", "ec2-describe-route-tables.json", `{"RouteTables":[{"RouteTableId":"rtb-0a","VpcId":"vpc-0aaa",
			"Routes":[{"DestinationCidrBlock":"CIDR","GatewayId":"igw-0a","State":"active"}]}]}`},
	}
	for _, place := range places {
		t.Run(place.name, func(t *testing.T) {
			rawWith := func(cidr string) fstest.MapFS {
				raw := wantRaw()
				raw[place.file] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(place.content, "CIDR", cidr))}
				return raw
			}
			for _, cidr := range []string{"8.8.8.0/24", "9.9.9.9/32"} {
				doc, err := recorded.Scrub(rawWith(cidr))
				if err == nil || doc != nil {
					t.Errorf("%s: got %s, %v; want an error", cidr, doc, err)
					continue
				}
				address, _, _ := strings.Cut(cidr, "/")
				if !strings.Contains(err.Error(), place.file) || strings.Contains(err.Error(), address) {
					t.Errorf("%s: %q must name %s and not the address", cidr, err, place.file)
				}
			}
			for _, cidr := range []string{"0.0.0.0/0", "10.0.0.0/8", "100.64.0.0/16", "198.51.100.0/24"} {
				doc, err := recorded.Scrub(rawWith(cidr))
				if err != nil {
					t.Errorf("%s: %v", cidr, err)
				} else if !strings.Contains(string(doc), cidr) {
					t.Errorf("%s is not in the document: %s", cidr, doc)
				}
			}
		})
	}
}

// Criterion 41, and errors never quote a file.
func TestScrubRejects(t *testing.T) {
	tests := []struct {
		name, file string
		change     func(fstest.MapFS)
	}{
		{"node group without the cluster", "eks-describe-nodegroup-", func(m fstest.MapFS) {
			delete(m, "eks-describe-cluster.json")
			delete(m, "eks-describe-addon-vpc-cni.json")
		}},
		{"add-on without the cluster", "eks-describe-addon-vpc-cni.json", func(m fstest.MapFS) {
			for name := range m {
				if name == "eks-describe-cluster.json" || strings.HasPrefix(name, "eks-describe-nodegroup-") {
					delete(m, name)
				}
			}
		}},
		{"cluster of another VPC", "eks-describe-cluster.json", func(m fstest.MapFS) {
			m["eks-describe-cluster.json"] = &fstest.MapFile{Data: []byte(
				`{"cluster":{"name":"lab","resourcesVpcConfig":{"vpcId":"vpc-0bbb"}}}`)}
		}},
		{"broken JSON", "ec2-describe-subnets.json", func(m fstest.MapFS) {
			m["ec2-describe-subnets.json"] = &fstest.MapFile{Data: []byte(`{"Subnets":[{"SubnetId":"SENTINEL` + testOwner)}
		}},
		{"wrong type", "ec2-describe-subnets.json", func(m fstest.MapFS) {
			m["ec2-describe-subnets.json"] = &fstest.MapFile{Data: []byte(`{"Subnets":"SENTINEL` + testOwner + `"}`)}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := wantRaw()
			tt.change(raw)
			doc, err := recorded.Scrub(raw)
			if err == nil || doc != nil {
				t.Fatalf("got %s, %v; want an error", doc, err)
			}
			if !strings.Contains(err.Error(), tt.file) {
				t.Errorf("%v does not name %s", err, tt.file)
			}
			if regexp.MustCompile(`SENTINEL|` + testOwner).MatchString(err.Error()) {
				t.Errorf("the error quotes the file: %v", err)
			}
		})
	}
}
