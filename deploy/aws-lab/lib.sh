# shellcheck shell=bash
# Shared by the lab scripts; sourced, never run.
# shellcheck disable=SC2034 # the variables are used by the scripts that source this file

REGION=${SUIRO_LAB_REGION:-eu-central-1}
# The names are fixed: guard.yaml grants its permissions on exactly these.
STACK=suiro-lab
GUARD_STACK=suiro-lab-guard
CLUSTER=suiro-lab
DATABASE=suiro-lab-database
SCHEDULES=(suiro-lab-delete-1 suiro-lab-delete-2)
export AWS_REGION="$REGION" AWS_DEFAULT_REGION="$REGION" AWS_PAGER=""

die() {
	echo "$*" >&2
	exit 1
}

need() {
	local tool
	for tool in "$@"; do
		command -v "$tool" >/dev/null 2>&1 || die "$tool is not installed"
	done
}

# Prints the status of a stack, or nothing when there is no such stack.
stack_status() {
	local out
	out=$(aws cloudformation list-stacks \
		--query "StackSummaries[?StackName=='$1' && StackStatus!='DELETE_COMPLETE'].StackStatus" \
		--output text) || return
	[ "$out" = None ] || printf '%s' "$out"
}

guard_output() {
	local out
	out=$(aws cloudformation describe-stacks --stack-name "$GUARD_STACK" \
		--query "Stacks[0].Outputs[?OutputKey=='$1'].OutputValue" --output text) || return
	[ -n "$out" ] && [ "$out" != None ] || die "stack $GUARD_STACK has no output $1"
	printf '%s' "$out"
}

require_guard() {
	local status
	status=$(stack_status "$GUARD_STACK")
	case $status in
	CREATE_COMPLETE | UPDATE_COMPLETE | UPDATE_ROLLBACK_COMPLETE) ;;
	*) die "stack $GUARD_STACK is not ready in $REGION (status: ${status:-absent}); see README.md" ;;
	esac
}

# Formats an epoch time: BSD date takes it with -r, GNU date with -d @.
format_epoch() {
	local epoch=$1 format=$2
	shift 2
	if date --version >/dev/null 2>&1; then
		date "$@" -d "@$epoch" "+$format"
	else
		date "$@" -r "$epoch" "+$format"
	fi
}

# Creates a private folder for results. Raw answers carry the account ID, so a
# folder inside a git repository is refused.
private_dir() {
	local dir=$1 existing
	case "/$dir/" in
	*/../*) die "the output folder must not contain '..': $dir" ;;
	esac
	case $dir in
	/*) ;;
	*) dir=$PWD/$dir ;;
	esac
	existing=$dir
	while [ ! -d "$existing" ]; do
		existing=$(dirname "$existing")
	done
	existing=$(cd -P "$existing" && pwd)
	while :; do
		[ ! -e "$existing/.git" ] || die "refusing $dir: it is inside the git repository $existing"
		[ "$existing" != / ] || break
		existing=$(dirname "$existing")
	done
	(umask 077 && mkdir -p "$dir")
	chmod 700 "$dir"
}

# Points KUBECONFIG at a throwaway file for the lab cluster, leaving the user's own untouched.
use_lab_kubeconfig() {
	KUBE_TMP=$(mktemp -d "${TMPDIR:-/tmp}/suiro-lab.XXXXXX")
	trap 'rm -rf "$KUBE_TMP"' EXIT
	export KUBECONFIG="$KUBE_TMP/config"
	aws eks update-kubeconfig --name "$CLUSTER" --kubeconfig "$KUBECONFIG" >/dev/null
}
