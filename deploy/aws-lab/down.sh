#!/usr/bin/env bash
# Usage: down.sh
# Deletes the lab stack now, removes its schedules and lists what is left.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

need aws
echo "Deleting stack $STACK..."
aws cloudformation delete-stack --stack-name "$STACK"
if ! aws cloudformation wait stack-delete-complete --stack-name "$STACK"; then
	die "stack $STACK is not gone; the deletion schedules are kept. See the stack events, then run down.sh again."
fi
status=$(stack_status "$STACK")
[ -z "$status" ] || die "stack $STACK is still $status; the deletion schedules are kept"

for name in "${SCHEDULES[@]}"; do
	if ! out=$(aws scheduler delete-schedule --name "$name" 2>&1); then
		case $out in
		*ResourceNotFoundException*) ;;
		*) die "$out" ;;
		esac
	fi
done

"$here/check.sh"
