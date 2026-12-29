#!/usr/bin/env bash
# Usage: up.sh <network|cluster> [--hours N] [--yes]
# Schedules the deletion of the lab stack, then creates it. See README.md.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

usage() { die "usage: $0 <network|cluster> [--hours 1-8] [--yes]"; }

stage="" hours=6 yes=""
while [ $# -gt 0 ]; do
	case $1 in
	network | cluster) stage=$1 ;;
	--hours)
		[ $# -ge 2 ] || usage
		hours=$2
		shift
		;;
	--yes) yes=1 ;;
	*) usage ;;
	esac
	shift
done
[ -n "$stage" ] || usage
case $hours in
[1-8]) ;;
*) die "--hours must be a whole number from 1 to 8, got '$hours'" ;;
esac

third_subnet=${SUIRO_LAB_THIRD_SUBNET:-true}
cidr=""
if [ "$stage" = cluster ]; then
	cidr=${SUIRO_LAB_CIDR:-}
	[[ $cidr =~ ^[0-9]+(\.[0-9]+){3}/([1-9]|[12][0-9]|3[0-2])$ ]] ||
		die "set SUIRO_LAB_CIDR to the address range that may reach the API server, for example <your public IP>/32"
fi

need aws
arn=$(aws sts get-caller-identity --query Arn --output text)
principal=""
case $arn in
arn:*:iam::*:root)
	die "signed in as the account root user, which cannot assume the recording role; use an IAM user or role"
	;;
arn:*:iam::*:user/*) principal=$arn ;;
arn:*:sts::*:assumed-role/*)
	role=${arn#*:assumed-role/}
	# The session ARN drops the role's path, which an access entry needs.
	principal=$(aws iam get-role --role-name "${role%%/*}" --query Role.Arn --output text)
	;;
*) die "unsupported caller: $arn" ;;
esac

require_guard
scheduler_role=$(guard_output SchedulerRoleArn)
stack_role=$(guard_output CloudFormationRoleArn)

status=$(stack_status "$STACK")
[ -z "$status" ] || die "stack $STACK already exists ($status); run down.sh first"

# The three t3.small nodes need 6 vCPUs of the On-Demand Standard quota; new accounts may have 5.
quota=$(aws service-quotas get-service-quota --service-code ec2 --quota-code L-1216C47A \
	--query Quota.Value --output text) || quota=""
[[ $quota =~ ^[0-9]+(\.[0-9]+)?$ ]] || quota=""
echo "vCPU quota for On-Demand Standard instances in $REGION: ${quota:-could not be read}"
if [ "$stage" = cluster ]; then
	[ -n "$quota" ] || die "cannot read the vCPU quota: either the caller lacks service-quotas:GetServiceQuota, or AWS returned no
applied value for L-1216C47A; check it in Service Quotas, EC2. Nothing was created"
	[ "${quota%.*}" -ge 6 ] || die "the cluster needs 6 vCPUs. In Service Quotas, EC2, request at least 6 for
\"Running On-Demand Standard (A, C, D, H, I, M, R, T, Z) instances\" (L-1216C47A) in $REGION; nothing was created"
	# The node groups need this role. On an account that never had one, creating them has failed and
	# the stack deleted itself minutes later. A caller who may not look it up is only warned.
	if ! out=$(aws iam get-role --role-name AWSServiceRoleForAmazonEKSNodegroup 2>&1); then
		fix="have an administrator of the account run this once:
  aws iam create-service-linked-role --aws-service-name eks-nodegroup.amazonaws.com"
		case $out in
		*NoSuchEntity*) die "the account has no role AWSServiceRoleForAmazonEKSNodegroup; $fix
Nothing was created" ;;
		*) printf 'warning: %s\nCannot tell whether role AWSServiceRoleForAmazonEKSNodegroup exists. If it does not, %s\n' "$out" "$fix" >&2 ;;
		esac
	fi
	cat <<MESSAGE
Stage cluster costs about 0.22 USD per hour in $REGION: at most about $(awk "BEGIN { printf \"%.2f\", 0.22 * $hours }") USD until the scheduled deletion.
MESSAGE
	if [ -z "$yes" ]; then
		printf 'Type "cluster" to continue: ' >&2
		read -r answer || answer=""
		[ "$answer" = cluster ] || die "nothing was created"
	fi
else
	echo "Stage network creates only free resources."
fi

target="{\"Arn\":\"arn:aws:scheduler:::aws-sdk:cloudformation:deleteStack\",\"RoleArn\":\"$scheduler_role\",\"Input\":\"{\\\"StackName\\\":\\\"$STACK\\\"}\"}"
now=$(date +%s)
deadline=$((now + hours * 3600))
# The second attempt covers a first deletion that fails.
times=("$deadline" $((deadline + 3600)))

for i in 0 1; do
	name=${SCHEDULES[$i]}
	expression="at($(format_epoch "${times[$i]}" %Y-%m-%dT%H:%M:%S -u))"
	# The stack does not exist, so a schedule of this name is left over from an earlier run.
	if ! out=$(aws scheduler delete-schedule --name "$name" 2>&1); then
		case $out in
		*ResourceNotFoundException*) ;;
		*) die "$out" ;;
		esac
	fi
	aws scheduler create-schedule --name "$name" \
		--schedule-expression "$expression" --schedule-expression-timezone UTC \
		--flexible-time-window Mode=OFF --action-after-completion DELETE \
		--target "$target" >/dev/null
done

# Nothing is created unless both schedules are on record as they were meant.
for i in 0 1; do
	name=${SCHEDULES[$i]}
	expression="at($(format_epoch "${times[$i]}" %Y-%m-%dT%H:%M:%S -u))"
	got=$(aws scheduler get-schedule --name "$name" \
		--query '[State, ScheduleExpression, Target.Arn, Target.RoleArn, Target.Input]' --output text)
	read -r state found target_arn target_role input <<<"$got"
	[ "$state" = ENABLED ] || die "schedule $name is not enabled (state: $state); nothing was created"
	[ "$found" = "$expression" ] || die "schedule $name says $found, expected $expression; nothing was created"
	at=${found#at(}
	[[ ${at%)} > $(format_epoch "$(date +%s)" %Y-%m-%dT%H:%M:%S -u) ]] ||
		die "schedule $name is not in the future; nothing was created"
	[ "$target_arn" = arn:aws:scheduler:::aws-sdk:cloudformation:deleteStack ] &&
		[ "$target_role" = "$scheduler_role" ] && [ "$input" = "{\"StackName\":\"$STACK\"}" ] ||
		die "schedule $name does not delete stack $STACK; nothing was created"
done

echo "The stack is scheduled for deletion at $(format_epoch "$deadline" '%Y-%m-%d %H:%M %Z'), with a second attempt one hour later."

stack_id=$(aws cloudformation create-stack --stack-name "$STACK" \
	--template-body "file://$here/lab.yaml" \
	--parameters \
	"ParameterKey=Stage,ParameterValue=$stage" \
	"ParameterKey=ThirdSubnet,ParameterValue=$third_subnet" \
	"ParameterKey=PublicAccessCidr,ParameterValue=$cidr" \
	"ParameterKey=PrincipalArn,ParameterValue=$principal" \
	--capabilities CAPABILITY_NAMED_IAM \
	--role-arn "$stack_role" \
	--on-failure DELETE \
	--timeout-in-minutes 40 \
	--tags Key=Project,Value=suiro-lab \
	--query StackId --output text)

echo "Creating $STACK; this takes about 20 minutes for stage cluster."
if ! aws cloudformation wait stack-create-complete --stack-name "$STACK"; then
	die "the stack was not created and deletes itself; see why with:
  aws cloudformation describe-stack-events --region $REGION --stack-name $stack_id
then run check.sh"
fi
echo "Stack $STACK is ready. Delete it with down.sh when done."
