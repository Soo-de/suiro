#!/usr/bin/env bash
# Usage: check.sh
# Lists what of the lab could still cost money or block deletion. Read only.
# Exits 1 when anything is found.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

need aws
found=""

# report <label> <aws arguments that select names or IDs>
report() {
	local label=$1 out
	shift
	out=$(aws "$@" --output text) || die "could not list $label"
	out=$(printf '%s\n' "$out" | tr '\t' '\n' | sed -e '/^$/d' -e '/^None$/d')
	[ -n "$out" ] || return 0
	printf '%s:\n' "$label"
	printf '%s\n' "$out" | sed 's/^/  /'
	found=1
}

tag=Name=tag:Project,Values=suiro-lab

report "stacks" cloudformation list-stacks --query \
	"StackSummaries[?StackStatus!='DELETE_COMPLETE' && starts_with(StackName, 'suiro-lab') && StackName!='$GUARD_STACK'].StackName"
report "instances" ec2 describe-instances --filters "$tag" \
	Name=instance-state-name,Values=pending,running,shutting-down,stopping,stopped \
	--query 'Reservations[].Instances[].InstanceId'
report "volumes" ec2 describe-volumes --filters "$tag" --query 'Volumes[].VolumeId'
report "network interfaces" ec2 describe-network-interfaces --filters "$tag" \
	--query 'NetworkInterfaces[].NetworkInterfaceId'
report "pod network interfaces" ec2 describe-network-interfaces \
	--filters "Name=tag:cluster.k8s.amazonaws.com/name,Values=$CLUSTER" \
	--query 'NetworkInterfaces[].NetworkInterfaceId'
report "control plane network interfaces" ec2 describe-network-interfaces \
	--filters "Name=description,Values=Amazon EKS $CLUSTER" \
	--query 'NetworkInterfaces[].NetworkInterfaceId'
report "elastic IP addresses" ec2 describe-addresses --filters "$tag" --query 'Addresses[].AllocationId'
report "NAT gateways" ec2 describe-nat-gateways \
	--filter "$tag" Name=state,Values=pending,available,deleting,failed \
	--query 'NatGateways[].NatGatewayId'
report "VPCs" ec2 describe-vpcs --filters "$tag" --query 'Vpcs[].VpcId'

vpcs=$(aws ec2 describe-vpcs --filters "$tag" --query 'Vpcs[].VpcId' --output text)
for vpc in $vpcs; do
	[ "$vpc" != None ] || continue
	report "load balancers" elbv2 describe-load-balancers \
		--query "LoadBalancers[?VpcId=='$vpc'].LoadBalancerName"
	report "classic load balancers" elb describe-load-balancers \
		--query "LoadBalancerDescriptions[?VPCId=='$vpc'].LoadBalancerName"
done

report "database instances" rds describe-db-instances \
	--query "DBInstances[?starts_with(DBInstanceIdentifier, 'suiro-lab')].DBInstanceIdentifier"
report "database snapshots" rds describe-db-snapshots \
	--query "DBSnapshots[?starts_with(DBInstanceIdentifier, 'suiro-lab')].DBSnapshotIdentifier"
report "automated database backups" rds describe-db-instance-automated-backups \
	--query "DBInstanceAutomatedBackups[?starts_with(DBInstanceIdentifier, 'suiro-lab')].DBInstanceIdentifier"
report "database secrets" secretsmanager list-secrets \
	--query "SecretList[?Tags[?Key=='aws:rds:primaryDBInstanceArn' && contains(Value, ':db:suiro-lab')]].Name"
report "EKS clusters" eks list-clusters --query "clusters[?starts_with(@, 'suiro-lab')]"
report "log groups" logs describe-log-groups --log-group-name-prefix "/aws/eks/$CLUSTER" \
	--query 'logGroups[].logGroupName'
report "database log groups" logs describe-log-groups --log-group-name-prefix /aws/rds/instance/suiro-lab \
	--query 'logGroups[].logGroupName'
report "lab IAM roles" iam list-roles \
	--query "Roles[?RoleName=='suiro-lab-cluster' || RoleName=='suiro-lab-node'].RoleName"
report "schedules" scheduler list-schedules --name-prefix suiro-lab --query 'Schedules[].Name'

if [ -n "$found" ]; then
	echo "Something of the lab is left in $REGION." >&2
	exit 1
fi
echo "Nothing of the lab is left in $REGION."
