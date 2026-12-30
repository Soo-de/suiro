package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// ErrNumberTooLarge is returned by ReduceBody for a kept number beyond
// ±2^53; the caller publishes the read without objects
// (ReasonNumberTooLarge).
var ErrNumberTooLarge = errors.New("model: number beyond 2^53 in a kept field")

// Object kinds the adapters translate or the collectors read.
const (
	KindNamespace     ObjectKind = "k8s:core/Namespace"
	KindPod           ObjectKind = "k8s:core/Pod"
	KindService       ObjectKind = "k8s:core/Service"
	KindDeployment    ObjectKind = "k8s:apps/Deployment"
	KindStatefulSet   ObjectKind = "k8s:apps/StatefulSet"
	KindDaemonSet     ObjectKind = "k8s:apps/DaemonSet"
	KindReplicaSet    ObjectKind = "k8s:apps/ReplicaSet"
	KindJob           ObjectKind = "k8s:batch/Job"
	KindCronJob       ObjectKind = "k8s:batch/CronJob"
	KindNetworkPolicy ObjectKind = "k8s:networking.k8s.io/NetworkPolicy"
	KindIngress       ObjectKind = "k8s:networking.k8s.io/Ingress"

	KindVPC              ObjectKind = "aws:ec2/Vpc"
	KindSubnet           ObjectKind = "aws:ec2/Subnet"
	KindSecurityGroup    ObjectKind = "aws:ec2/SecurityGroup"
	KindNetworkACL       ObjectKind = "aws:ec2/NetworkAcl"
	KindRouteTable       ObjectKind = "aws:ec2/RouteTable"
	KindNetworkInterface ObjectKind = "aws:ec2/NetworkInterface"
	KindNATGateway       ObjectKind = "aws:ec2/NatGateway"
	KindInstance         ObjectKind = "aws:ec2/Instance"
	KindDBInstance       ObjectKind = "aws:rds/DBInstance"
	KindEKSCluster       ObjectKind = "aws:eks/Cluster"
	KindNodegroup        ObjectKind = "aws:eks/Nodegroup"
	KindEKSAddon         ObjectKind = "aws:eks/Addon"
	KindFargateProfile   ObjectKind = "aws:eks/FargateProfile"

	// KindExpectation is one entry of an application's ExpectationsFile.
	// Its ObjectKey is "<KindExpectation>/<Expectation.ID>".
	KindExpectation ObjectKind = "suiro:core/Expectation"
)

// FieldPath is one kept field in an object's own JSON shape. Segments are
// separated by "." and named as in the source's JSON. "name[]" steps into
// every element of the list "name". "name[Key=value]" keeps only the
// elements of "name" whose Key field equals value (AWS tag lists), and
// "name[Key^=prefix]" those whose Key field starts with prefix. A path
// that ends at an object or a list keeps it whole.
//
// Three kept fields are reduced further:
//   - aws:eks/Addon returns ConfigurationValues as a JSON or YAML string.
//     cloud-collector parses it and keeps only the listed sub-paths, as an
//     object under ConfigurationValues.
//   - aws:ec2/NetworkInterface keeps Description only when it has one of the
//     AWS-managed forms the aws adapter classifies interfaces by:
//     "ELB app/<name>/<id>" (Application Load Balancer), "ELB net/<name>/<id>"
//     (Network Load Balancer), "ELB <name>" (Classic Load Balancer) and
//     "RDSNetworkInterface" (RDS), where <name> is 1 to 32 letters, digits
//     and hyphens and <id> is 16 hex digits, and "Amazon EKS <cluster>" (an
//     EKS control plane), where <cluster> is an EKS cluster name.
//     cloud-collector drops any other Description: an ECS task's interface
//     carries there an ARN with the account ID, and an interface someone made
//     carries free text. It also drops one whose <name> or <cluster> holds an
//     account ID: 12 digits, or 4-4-4 with hyphens, not part of a longer run
//     of hex digits. An interface without a Description is therefore of
//     unknown use, never known to be unmanaged; RequesterManaged still tells
//     that a service made it.
//   - aws:ec2/NetworkInterface tagged node.k8s.amazonaws.com/instance_id (by
//     the VPC CNI or the VPC resource controller, of any cluster) keeps its
//     primary address, every address with a public one, and no Ipv4Prefixes.
//     The dropped ones are pod addresses, which change constantly;
//     Interface.PodAddresses says they exist.
type FieldPath string

// KubeIdentityFields returns the fields kept for every Kubernetes object of
// any kind, so an object outside KeptFields still shows up by identity (and
// is ignored, flagged or warned about, never silently lost). Labels are not
// part of identity: they are kept only where selectors read them.
func KubeIdentityFields() []FieldPath { return slices.Clone(kubeIdentityFields) }

var kubeIdentityFields = []FieldPath{
	"apiVersion",
	"kind",
	"metadata.name",
	"metadata.namespace",
}

// KeptFields returns the field whitelist entry of kind: the only fields a
// stored object of that kind keeps beyond KubeIdentityFields, and false
// when kind has no entry. The renderer applies the whitelist to every
// rendered object and every expectation entry, and cloud-collector to every
// object it reads, before either leaves its service, so the server, the
// database and the logs never see anything else. The whitelist is
// unexported and read through functions that return a copy, so nothing can
// change it at run time.
//
// What it leaves out on purpose: Secret and ConfigMap data, container env,
// envFrom, command, args and images, annotations (they can hold anything,
// last-applied-configuration included), rule descriptions, AWS tags other
// than the listed ones, which tell nodes and pod subnets, and those an admin
// chose to keep (see ReduceBody), account IDs (OwnerId,
// UserIdGroupPairs[].UserId, RequesterId) and ARNs, which carry account IDs.
//
// The AWS kinds with an entry are also exactly what cloud-collector reads;
// an AWS kind without one is not read at all. From the cluster it reads
// Namespace objects alone. A Kubernetes kind without one
// keeps KubeIdentityFields and, when its body has
// spec.template.spec.containers, the pod template fields a Deployment keeps,
// so an adapter can tell a custom kind that creates pods
// (ReasonWorkloadKindUnsupported) from one that does not
// (ReasonKindUnrecognized).
func KeptFields(kind ObjectKind) ([]FieldPath, bool) {
	f, ok := keptFields[kind]
	return slices.Clone(f), ok
}

// ReduceBody returns raw, the JSON body of one object of kind, with only what
// that kind keeps: KeptFields(kind) plus, for a Kubernetes kind,
// KubeIdentityFields, with the further reductions FieldPath lists and the
// rule KeptFields gives for a Kubernetes kind without an entry. For an EC2
// or RDS instance it also keeps the tags whose key tagKeys holds
// (Source.KeptTagKeys), as a "Tags[Key=value]" or "TagList[Key=value]" path
// would; other kinds ignore tagKeys. It is the one implementation of the
// whitelist: the renderer, cloud-collector and test helpers all call it.
// It errors when raw is not a JSON object or kind is an AWS kind without an
// entry, and with ErrNumberTooLarge when a kept number is beyond ±2^53.
func ReduceBody(kind ObjectKind, raw json.RawMessage, tagKeys ...string) (json.RawMessage, error) {
	body, err := decodeObject(raw)
	if err != nil {
		return nil, fmt.Errorf("model: reduce %s: %w", kind, err)
	}
	steps, err := keptSteps(kind, body, tagKeys)
	if err != nil {
		return nil, err
	}
	if kind == KindEKSAddon {
		parseConfiguration(body)
	}
	kept := &keptNode{}
	for _, s := range steps {
		kept.add(s)
	}
	out, _ := reduceValue(body, []*keptNode{kept}).(map[string]any)
	if kind == KindNetworkInterface {
		dropUnmanagedDescription(out)
		dropPodAddresses(out)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, fmt.Errorf("model: reduce %s: %w", kind, err)
	}
	reduced := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if err := checkNumbers(reduced); err != nil {
		return nil, err
	}
	return reduced, nil
}

// decodeObject reads data as exactly one JSON object, keeping numbers as
// written.
func decodeObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("data after the JSON value")
	}
	object, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("not a JSON object")
	}
	return object, nil
}

// keptSteps returns the paths ReduceBody keeps of body, parsed.
func keptSteps(kind ObjectKind, body map[string]any, tagKeys []string) ([][]fieldStep, error) {
	paths, listed := KeptFields(kind)
	switch kubernetes := strings.HasPrefix(string(kind), "k8s:"); {
	case kubernetes:
		paths = append(paths, kubeIdentityFields...)
		if !listed && hasPodTemplate(body) {
			paths = append(paths, podTemplateKept...)
		}
	case !listed:
		return nil, fmt.Errorf("model: reduce %s: no kept fields for this kind", kind)
	}
	steps := make([][]fieldStep, 0, len(paths)+len(tagKeys))
	for _, p := range paths {
		steps = append(steps, p.steps())
	}
	tags := map[ObjectKind]string{KindInstance: "Tags", KindDBInstance: "TagList"}[kind]
	if tags != "" {
		// Built directly, not parsed: a tag key may hold "." or "]".
		for _, k := range tagKeys {
			steps = append(steps, []fieldStep{{name: tags, selector: elementSelector{list: true, key: "Key", value: k}}})
		}
	}
	return steps, nil
}

// hasPodTemplate reports whether body has spec.template.spec.containers.
func hasPodTemplate(body map[string]any) bool {
	v := body
	for _, name := range []string{"spec", "template", "spec"} {
		v, _ = v[name].(map[string]any)
	}
	_, ok := v["containers"]
	return ok
}

// parseConfiguration replaces an add-on's ConfigurationValues string with the
// object it holds, or null: the string itself may hold anything and is never
// kept.
func parseConfiguration(body map[string]any) {
	text, ok := body["ConfigurationValues"].(string)
	if !ok {
		return
	}
	data := []byte(text)
	if !json.Valid(data) {
		var err error
		if data, err = yaml.YAMLToJSON(data); err != nil {
			body["ConfigurationValues"] = nil
			return
		}
	}
	if object, err := decodeObject(data); err == nil {
		body["ConfigurationValues"] = object
	} else {
		body["ConfigurationValues"] = nil
	}
}

// managedDescription matches the AWS-managed interface descriptions FieldPath
// lists. Its three groups capture <name> or <cluster>; at most one of them is
// non-empty.
var managedDescription = regexp.MustCompile(
	`^(?:ELB (?:app|net)/([A-Za-z0-9-]{1,32})/[0-9A-Fa-f]{16}|ELB ([A-Za-z0-9-]{1,32})|RDSNetworkInterface|` +
		`Amazon EKS ([0-9A-Za-z][A-Za-z0-9_-]{0,99}))$`)

// A longer run of hex digits is a generated name, not an account ID.
var accountID = regexp.MustCompile(`(?:^|[^0-9a-f])(?:[0-9]{12}|[0-9]{4}-[0-9]{4}-[0-9]{4})(?:[^0-9a-f]|$)`)

func dropUnmanagedDescription(body map[string]any) {
	s, _ := body["Description"].(string)
	m := managedDescription.FindStringSubmatch(s)
	// Only <name> and <cluster> are searched: <id> is generated and may be all
	// digits.
	if m == nil || accountID.MatchString(m[1]+m[2]+m[3]) {
		delete(body, "Description")
	}
}

// nodeInterfaceTag marks an interface the VPC CNI or the VPC resource
// controller gives pods addresses on.
const nodeInterfaceTag = "node.k8s.amazonaws.com/instance_id"

// dropPodAddresses removes the pod addresses and prefixes of a reduced
// interface body. Without a primary address it changes nothing: which address
// is the node's own would be a guess.
func dropPodAddresses(body map[string]any) {
	tags, _ := body["TagSet"].([]any)
	tagged := slices.ContainsFunc(tags, func(v any) bool {
		tag, _ := v.(map[string]any)
		return tag["Key"] == nodeInterfaceTag
	})
	addresses, _ := body["PrivateIpAddresses"].([]any)
	kept := []any{}
	primary := false
	for _, v := range addresses {
		address, _ := v.(map[string]any)
		association, _ := address["Association"].(map[string]any)
		public, _ := association["PublicIp"].(string)
		isPrimary := address["Primary"] == true
		primary = primary || isPrimary
		if isPrimary || public != "" {
			kept = append(kept, v)
		}
	}
	if !tagged || !primary {
		return
	}
	body["PrivateIpAddresses"] = kept
	delete(body, "Ipv4Prefixes")
}

// KeptKinds returns every kind KeptFields has an entry for, sorted.
func KeptKinds() []ObjectKind { return slices.Sorted(maps.Keys(keptFields)) }

var keptFields = map[ObjectKind][]FieldPath{
	KindNamespace: {"metadata.labels"},
	KindPod: {
		"metadata.labels",
		"spec.hostNetwork",
		"spec.nodeName",
		"spec.nodeSelector",
		"spec.affinity",
		"spec.tolerations",
		"spec.containers[].name",
		"spec.containers[].ports",
	},
	KindDeployment:  podTemplateKept,
	KindStatefulSet: podTemplateKept,
	KindDaemonSet:   podTemplateKept,
	KindReplicaSet:  podTemplateKept,
	KindJob:         jobKept,
	KindCronJob:     cronJobTemplateKept,
	KindService:     {"spec.type", "spec.selector", "spec.ports"},
	// A NetworkPolicy spec is selectors, CIDRs and ports only.
	KindNetworkPolicy: {"spec"},
	KindIngress:       {"spec.ingressClassName"},

	KindVPC: {"VpcId", "CidrBlock", "CidrBlockAssociationSet[].CidrBlock", "IsDefault"},
	KindSubnet: {
		"SubnetId", "VpcId", "CidrBlock", "AvailabilityZone", "MapPublicIpOnLaunch",
		// How the VPC CNI may use the subnet for pods.
		"Tags[Key=kubernetes.io/role/cni]",
		"Tags[Key^=cni.networking.k8s.aws/cluster/]",
	},
	KindSecurityGroup: {
		"GroupId", "GroupName", "VpcId",
		"IpPermissions[].IpProtocol",
		"IpPermissions[].FromPort",
		"IpPermissions[].ToPort",
		"IpPermissions[].IpRanges[].CidrIp",
		"IpPermissions[].PrefixListIds[].PrefixListId",
		"IpPermissions[].UserIdGroupPairs[].GroupId",
		"IpPermissionsEgress[].IpProtocol",
		"IpPermissionsEgress[].FromPort",
		"IpPermissionsEgress[].ToPort",
		"IpPermissionsEgress[].IpRanges[].CidrIp",
		"IpPermissionsEgress[].PrefixListIds[].PrefixListId",
		"IpPermissionsEgress[].UserIdGroupPairs[].GroupId",
	},
	KindNetworkACL: {
		"NetworkAclId", "VpcId", "IsDefault",
		"Associations[].SubnetId",
		"Entries[].RuleNumber",
		"Entries[].Egress",
		"Entries[].Protocol",
		"Entries[].RuleAction",
		"Entries[].CidrBlock",
		"Entries[].PortRange",
	},
	KindRouteTable: {
		"RouteTableId", "VpcId",
		"Associations[].Main",
		"Associations[].SubnetId",
		"Associations[].GatewayId",
		"Routes[].DestinationCidrBlock",
		"Routes[].DestinationPrefixListId",
		"Routes[].GatewayId",
		"Routes[].NatGatewayId",
		"Routes[].TransitGatewayId",
		"Routes[].VpcPeeringConnectionId",
		"Routes[].NetworkInterfaceId",
		"Routes[].InstanceId",
		"Routes[].LocalGatewayId",
		"Routes[].CarrierGatewayId",
		"Routes[].State",
		"Routes[].Origin",
	},
	// Description is kept only in the forms FieldPath lists.
	KindNetworkInterface: {
		"NetworkInterfaceId", "SubnetId", "VpcId",
		"InterfaceType", "RequesterManaged", "Description",
		"Groups[].GroupId",
		"PrivateIpAddresses[].PrivateIpAddress",
		"PrivateIpAddresses[].Primary",
		"PrivateIpAddresses[].Association.PublicIp",
		"Ipv4Prefixes[].Ipv4Prefix",
		"Attachment.InstanceId",
		"TagSet[Key=cluster.k8s.amazonaws.com/name]",
		"TagSet[Key=" + nodeInterfaceTag + "]",
	},
	KindNATGateway: {
		"NatGatewayId", "SubnetId", "VpcId", "ConnectivityType", "State",
		"NatGatewayAddresses[].PublicIp",
		"NatGatewayAddresses[].PrivateIp",
	},
	// An instance keeps its place on the network and the tags that tell a
	// node: a node of the cluster maps to its node group and the Security
	// Groups it carries, and any other instance is an endpoint named by its
	// InstanceId (see ResourceInstance).
	KindInstance: {
		"InstanceId", "SubnetId", "VpcId",
		"PrivateIpAddress", "PublicIpAddress",
		"SecurityGroups[].GroupId",
		"NetworkInterfaces[].NetworkInterfaceId",
		"Tags[Key=eks:nodegroup-name]",
		"Tags[Key=eks:cluster-name]",
		"Tags[Key=aws:eks:cluster-name]",
		"Tags[Key=eks:eks-cluster-name]",
		"Tags[Key=eks:kubernetes-node-pool-name]",
		"Tags[Key=karpenter.sh/nodepool]",
		"Tags[Key=aws:autoscaling:groupName]",
		"Tags[Key^=kubernetes.io/cluster/]",
	},
	// An RDS DB instance keeps its identifier, which EndpointSelector.RDS
	// names, and what places it on the network; its endpoint address is
	// left out.
	KindDBInstance: {
		"DBInstanceIdentifier",
		"Endpoint.Port",
		"PubliclyAccessible",
		"VpcSecurityGroups[].VpcSecurityGroupId",
		"DBSubnetGroup.VpcId",
		"DBSubnetGroup.Subnets[].SubnetIdentifier",
		"AvailabilityZone",
		"SecondaryAvailabilityZone",
		"MultiAZ",
	},
	KindEKSCluster: {
		"Name", "Version",
		"ResourcesVpcConfig.VpcId",
		"ResourcesVpcConfig.SubnetIds",
		"ResourcesVpcConfig.SecurityGroupIds",
		"ResourcesVpcConfig.ClusterSecurityGroupId",
		"KubernetesNetworkConfig.ServiceIpv4Cidr",
		"KubernetesNetworkConfig.IpFamily",
		"ComputeConfig.Enabled",
	},
	KindNodegroup: {
		"NodegroupName", "ClusterName", "Subnets", "Labels", "Taints",
		"Resources.RemoteAccessSecurityGroup",
		"Resources.AutoScalingGroups[].Name",
	},
	// Only the VPC CNI add-on is read. The env names below are VPC CNI
	// settings kept by name; no other environment value is kept.
	KindEKSAddon: {
		"AddonName", "AddonVersion",
		"ConfigurationValues.enableNetworkPolicy",
		"ConfigurationValues.env.NETWORK_POLICY_ENFORCING_MODE",
		"ConfigurationValues.env.AWS_VPC_K8S_CNI_EXTERNALSNAT",
		"ConfigurationValues.env.AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS",
		"ConfigurationValues.env.ENABLE_POD_ENI",
		"ConfigurationValues.env.AWS_VPC_K8S_CNI_CUSTOM_NETWORK_CFG",
		"ConfigurationValues.env.ENABLE_PREFIX_DELEGATION",
		"ConfigurationValues.env.ENABLE_SUBNET_DISCOVERY",
	},
	KindFargateProfile: {"FargateProfileName", "ClusterName", "Selectors"},

	// An expectation keeps the fields of ExpectationSpec and nothing a
	// writer adds beside them.
	KindExpectation: {
		"name", "sources", "destinations", "ports",
		"sourceQuantifier", "destinationQuantifier",
	},
}

// podTemplateKept is the pod template part of KeptFields for every
// controller whose template sits at spec.template.
var podTemplateKept = []FieldPath{
	"spec.template.metadata.labels",
	"spec.template.spec.hostNetwork",
	"spec.template.spec.nodeName",
	"spec.template.spec.nodeSelector",
	"spec.template.spec.affinity",
	"spec.template.spec.tolerations",
	"spec.template.spec.containers[].name",
	"spec.template.spec.containers[].ports",
}

// jobKept adds the field that decides whether the API server labels a Job's
// pods with its name.
var jobKept = slices.Concat([]FieldPath{"spec.manualSelector"}, podTemplateKept)

// cronJobTemplateKept is the same for a CronJob, whose template sits one
// level deeper.
var cronJobTemplateKept = []FieldPath{
	"spec.jobTemplate.spec.template.metadata.labels",
	"spec.jobTemplate.spec.template.spec.hostNetwork",
	"spec.jobTemplate.spec.template.spec.nodeName",
	"spec.jobTemplate.spec.template.spec.nodeSelector",
	"spec.jobTemplate.spec.template.spec.affinity",
	"spec.jobTemplate.spec.template.spec.tolerations",
	"spec.jobTemplate.spec.template.spec.containers[].name",
	"spec.jobTemplate.spec.template.spec.containers[].ports",
}

// UnsupportedKinds returns the Kubernetes kinds that change what the
// network allows but are outside the model, each with the reason an
// adapter raises when it meets one; it never skips the object silently.
// They keep identity only, except where KeptFields lists more.
func UnsupportedKinds() map[ObjectKind]ReasonCode { return maps.Clone(unsupportedKinds) }

var unsupportedKinds = map[ObjectKind]ReasonCode{
	"k8s:crd.projectcalico.org/NetworkPolicy":                 ReasonPolicyKindUnsupported,
	"k8s:crd.projectcalico.org/GlobalNetworkPolicy":           ReasonPolicyKindUnsupported,
	"k8s:projectcalico.org/NetworkPolicy":                     ReasonPolicyKindUnsupported,
	"k8s:projectcalico.org/GlobalNetworkPolicy":               ReasonPolicyKindUnsupported,
	"k8s:cilium.io/CiliumNetworkPolicy":                       ReasonPolicyKindUnsupported,
	"k8s:cilium.io/CiliumClusterwideNetworkPolicy":            ReasonPolicyKindUnsupported,
	"k8s:policy.networking.k8s.io/AdminNetworkPolicy":         ReasonPolicyKindUnsupported,
	"k8s:policy.networking.k8s.io/BaselineAdminNetworkPolicy": ReasonPolicyKindUnsupported,
	"k8s:policy.networking.k8s.io/ClusterNetworkPolicy":       ReasonPolicyKindUnsupported,
	KindIngress:                                    ReasonAWSControllerEffect,
	"k8s:elbv2.k8s.aws/TargetGroupBinding":         ReasonAWSControllerEffect,
	"k8s:vpcresources.k8s.aws/SecurityGroupPolicy": ReasonPodSecurityGroups,
	"k8s:crd.k8s.amazonaws.com/ENIConfig":          ReasonCustomNetworking,
}

// IgnoredKinds returns the Kubernetes kinds with no effect on network
// paths. Adapters skip them without a warning because skipping them is the
// design, not an accident. Every Kubernetes kind that is in none of
// KeptFields, UnsupportedKinds and IgnoredKinds raises
// ReasonWorkloadKindUnsupported when it carries a pod template and
// ReasonKindUnrecognized otherwise.
func IgnoredKinds() []ObjectKind { return slices.Clone(ignoredKinds) }

var ignoredKinds = []ObjectKind{
	"k8s:core/Secret",
	"k8s:core/ConfigMap",
	"k8s:core/ServiceAccount",
	"k8s:core/PersistentVolumeClaim",
	"k8s:core/LimitRange",
	"k8s:core/ResourceQuota",
	"k8s:rbac.authorization.k8s.io/Role",
	"k8s:rbac.authorization.k8s.io/RoleBinding",
	"k8s:rbac.authorization.k8s.io/ClusterRole",
	"k8s:rbac.authorization.k8s.io/ClusterRoleBinding",
	"k8s:policy/PodDisruptionBudget",
	"k8s:autoscaling/HorizontalPodAutoscaler",
	"k8s:scheduling.k8s.io/PriorityClass",
	"k8s:storage.k8s.io/StorageClass",
	"k8s:apiextensions.k8s.io/CustomResourceDefinition",
	"k8s:networking.k8s.io/IngressClass",
}
