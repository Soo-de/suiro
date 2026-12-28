#!/usr/bin/env bash
# Usage: record.sh [output dir]
# Saves the raw read-only API answers for the lab VPC and cluster, one file per
# call. The answers contain the account ID: keep them out of any repository.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

[ $# -le 1 ] || die "usage: $0 [output dir]"
need aws
out=${1:-$HOME/suiro-aws-recordings/$(date -u +%Y%m%dT%H%M%SZ)}
private_dir "$out"
umask 077

require_guard
role=$(guard_output RecorderRoleArn)
credentials=$(aws sts assume-role --role-arn "$role" --role-session-name suiro-lab-record \
	--query 'Credentials.[AccessKeyId, SecretAccessKey, SessionToken]' --output text)
set -f
# shellcheck disable=SC2086 # three tab-separated words; a here-string would write them to a file
set -- $credentials
set +f
[ $# -eq 3 ] || die "could not assume $role"
key=$1 secret=$2 token=$3

# The AWS CLI as the read-only role.
reader() {
	AWS_ACCESS_KEY_ID=$key AWS_SECRET_ACCESS_KEY=$secret AWS_SESSION_TOKEN=$token aws "$@"
}

# save <file name> <aws arguments>
save() {
	local name=$1
	shift
	reader "$@" --output json >"$out/$name.json" || die "recording $name failed"
}

# list <aws arguments ending in a --query for names or IDs>: one per line.
list() {
	local items
	items=$(reader "$@" --output text) || die "listing failed: $*"
	printf '%s\n' "$items" | tr '\t' '\n' | sed -e '/^$/d' -e '/^None$/d'
}

vpc=$(list ec2 describe-vpcs --filters Name=tag:Project,Values=suiro-lab --query 'Vpcs[].VpcId')
[ -n "$vpc" ] || die "there is no lab VPC in $REGION; run up.sh first"
[ "$(printf '%s\n' "$vpc" | wc -l)" -eq 1 ] || die "more than one lab VPC: $vpc"
in_vpc=Name=vpc-id,Values=$vpc

save ec2-describe-vpcs ec2 describe-vpcs --vpc-ids "$vpc"
save ec2-describe-subnets ec2 describe-subnets --filters "$in_vpc"
save ec2-describe-route-tables ec2 describe-route-tables --filters "$in_vpc"
save ec2-describe-security-groups ec2 describe-security-groups --filters "$in_vpc"
groups=$(list ec2 describe-security-groups --filters "$in_vpc" --query 'SecurityGroups[].GroupId')
save ec2-describe-security-group-rules ec2 describe-security-group-rules \
	--filters "Name=group-id,Values=$(printf '%s\n' "$groups" | paste -s -d , -)"
save ec2-describe-network-acls ec2 describe-network-acls --filters "$in_vpc"
save ec2-describe-network-interfaces ec2 describe-network-interfaces --filters "$in_vpc" --include-managed-resources
save ec2-describe-instances ec2 describe-instances --filters "$in_vpc" --include-managed-resources
save ec2-describe-managed-prefix-lists ec2 describe-managed-prefix-lists
prefix_lists=$(list ec2 describe-managed-prefix-lists --query 'PrefixLists[].PrefixListId')
for id in $prefix_lists; do
	save "ec2-get-managed-prefix-list-entries-$id" ec2 get-managed-prefix-list-entries --prefix-list-id "$id"
done
save ec2-describe-internet-gateways ec2 describe-internet-gateways --filters "Name=attachment.vpc-id,Values=$vpc"
save ec2-describe-nat-gateways ec2 describe-nat-gateways --filter "$in_vpc"
save ec2-describe-vpc-endpoints ec2 describe-vpc-endpoints --filters "$in_vpc"
save ec2-describe-vpc-peering-connections-requester ec2 describe-vpc-peering-connections \
	--filters "Name=requester-vpc-info.vpc-id,Values=$vpc"
save ec2-describe-vpc-peering-connections-accepter ec2 describe-vpc-peering-connections \
	--filters "Name=accepter-vpc-info.vpc-id,Values=$vpc"

save rds-describe-db-instances rds describe-db-instances
save rds-describe-db-subnet-groups rds describe-db-subnet-groups

save elbv2-describe-load-balancers elbv2 describe-load-balancers
balancers=$(list elbv2 describe-load-balancers --query "LoadBalancers[?VpcId=='$vpc'].LoadBalancerArn")
for arn in $balancers; do
	id=${arn##*/}
	save "elbv2-describe-listeners-$id" elbv2 describe-listeners --load-balancer-arn "$arn"
done
save elbv2-describe-target-groups elbv2 describe-target-groups
target_groups=$(list elbv2 describe-target-groups --query "TargetGroups[?VpcId=='$vpc'].TargetGroupArn")
for arn in $target_groups; do
	id=${arn##*/}
	save "elbv2-describe-target-group-attributes-$id" elbv2 describe-target-group-attributes --target-group-arn "$arn"
	save "elbv2-describe-target-health-$id" elbv2 describe-target-health --target-group-arn "$arn"
done

save eks-list-clusters eks list-clusters
cluster=$(list eks list-clusters --query "clusters[?@=='$CLUSTER']")
if [ -n "$cluster" ]; then
	save eks-describe-cluster eks describe-cluster --name "$CLUSTER"
	save eks-list-addons eks list-addons --cluster-name "$CLUSTER"
	addons=$(list eks list-addons --cluster-name "$CLUSTER" --query 'addons[]')
	for name in $addons; do
		save "eks-describe-addon-$name" eks describe-addon --cluster-name "$CLUSTER" --addon-name "$name"
	done
	save eks-list-nodegroups eks list-nodegroups --cluster-name "$CLUSTER"
	nodegroups=$(list eks list-nodegroups --cluster-name "$CLUSTER" --query 'nodegroups[]')
	for name in $nodegroups; do
		save "eks-describe-nodegroup-$name" eks describe-nodegroup --cluster-name "$CLUSTER" --nodegroup-name "$name"
	done
	save eks-list-fargate-profiles eks list-fargate-profiles --cluster-name "$CLUSTER"
	profiles=$(list eks list-fargate-profiles --cluster-name "$CLUSTER" --query 'fargateProfileNames[]')
	for name in $profiles; do
		save "eks-describe-fargate-profile-$name" eks describe-fargate-profile \
			--cluster-name "$CLUSTER" --fargate-profile-name "$name"
	done

	# The cluster objects are read as the caller, who holds the access entry.
	need kubectl
	use_lab_kubeconfig
	kube() {
		local name=$1
		shift
		kubectl get "$@" -o json >"$out/kubernetes-$name.json" || die "recording kubernetes-$name failed"
	}
	probe_namespace=$(kubectl get namespace suiro-lab-probe --ignore-not-found -o name)
	[ -n "$probe_namespace" ] ||
		echo "warning: the probe workloads are not deployed; run probe.sh first to have them in the recording" >&2
	kube namespaces namespaces
	kube nodes nodes
	kube daemonset-aws-node daemonset aws-node --namespace kube-system
	kube pods pods --all-namespaces
	kube networkpolicies networkpolicies --all-namespaces
	kinds=$(kubectl api-resources -o name)
	for kind in eniconfigs.crd.k8s.amazonaws.com cninodes.vpcresources.k8s.aws; do
		if printf '%s\n' "$kinds" | grep -x "$kind" >/dev/null; then
			kube "${kind%%.*}" "$kind" --all-namespaces
		fi
	done
fi

echo "Recorded into $out"
