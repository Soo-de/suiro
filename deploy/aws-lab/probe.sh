#!/usr/bin/env bash
# Usage: probe.sh [output dir]
# Deploys the probe workloads and tries every connection of the matrix from
# inside the source pods, in two rounds. Writes probe.jsonl, one measurement per
# line, and judges nothing.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

[ $# -le 1 ] || die "usage: $0 [output dir]"
need aws kubectl
out=${1:-$HOME/suiro-aws-recordings/$(date -u +%Y%m%dT%H%M%SZ)}
private_dir "$out"
umask 077

ns=suiro-lab-probe
use_lab_kubeconfig
database=$(aws rds describe-db-instances --db-instance-identifier "$DATABASE" \
	--query 'DBInstances[0].Endpoint.Address' --output text)

# A pod that found no room stays Pending; scheduling all of them again usually places it.
not_ready() {
	local names
	names=$(kubectl -n "$ns" get pods \
		-o jsonpath='{range .items[*]}{.metadata.name}{"\t"}{.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' |
		awk -F '\t' '$2 != "True" { printf " %s", $1 }') || names=""
	die "pods not ready:${names:- (none listed)}
Delete the namespace and run probe.sh again:
  aws eks update-kubeconfig --region $REGION --name $CLUSTER
  kubectl delete namespace $ns"
}

kubectl apply -k "$here/manifests" >&2
controllers=$(kubectl -n "$ns" get deployments,daemonsets -o name)
for controller in $controllers; do
	kubectl -n "$ns" rollout status "$controller" --timeout=5m >&2 || not_ready
done
kubectl -n "$ns" wait --for=condition=Ready pod --all --timeout=5m >&2 || not_ready

# Lines of: node, group.
nodes=$(kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}{"\t"}{.metadata.labels.group}{"\n"}{end}')
# Lines of: workload, pod, IP, node.
pods=$(kubectl -n "$ns" get pods \
	-o jsonpath='{range .items[*]}{.metadata.labels.workload}{"\t"}{.metadata.name}{"\t"}{.status.podIP}{"\t"}{.spec.nodeName}{"\n"}{end}')
service_ip=$(kubectl -n "$ns" get service behind-service -o jsonpath='{.spec.clusterIP}')

group_of() {
	printf '%s\n' "$nodes" | awk -F '\t' -v node="$1" '$1 == node { print $2 }'
}

json() {
	printf '"%s"' "$(printf '%s' "$1" | tr '\n\r\t' '   ' | tr -d '\001-\037' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')"
}

# measure <destination workload> <pod> <IP or name> <node> <port>, from the current source.
measure() {
	local raw result
	if raw=$(kubectl -n "$ns" exec "$source_pod" -- /agnhost connect "$3:$5" --timeout=3s </dev/null 2>&1); then
		result=open
	else
		case $raw in
		*TIMEOUT*) result="timeout" ;;
		*REFUSED*) result=refused ;;
		*) result=other ;;
		esac
	fi
	printf '{"round":%s,"source":%s,"sourcePod":%s,"sourceIP":%s,"sourceNode":%s,"sourceGroup":%s,' \
		"$round" "$(json "$source")" "$(json "$source_pod")" "$(json "$source_ip")" "$(json "$source_node")" \
		"$(json "$(group_of "$source_node")")"
	printf '"destination":%s,"destinationPod":%s,"destinationIP":%s,"destinationNode":%s,"destinationGroup":%s,' \
		"$(json "$1")" "$(json "$2")" "$(json "$3")" "$(json "$4")" "$(json "$(group_of "$4")")"
	printf '"port":%s,"result":"%s","raw":%s,"time":"%s"}\n' \
		"$5" "$result" "$(json "$raw")" "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
}

probe_from_source() {
	local workload pod ip node port
	while IFS=$'\t' read -r workload pod ip node <&4; do
		case $source in
		egress-*)
			# Only the server behind the Service; no name lookup, which their egress denies.
			[ "$workload" != behind-service ] || measure "$workload" "$pod" "$ip" "$node" 8080
			continue
			;;
		esac
		# Clients and the restricted sources listen on nothing.
		case $workload in
		client | egress-*) continue ;;
		esac
		[ "$pod" != "$source_pod" ] || continue
		for port in 8080 9090 7070; do
			measure "$workload" "$pod" "$ip" "$node" "$port"
		done
	done 4<<<"$pods"
	measure behind-service-service "" "$service_ip" "" 80
	case $source in
	egress-*) return 0 ;;
	esac
	measure database "" "$database" "" 5432
	measure internet "" 1.1.1.1 "" 443
}

results=$out/probe.jsonl
: >"$results"
for round in 1 2; do
	# A new pod is open until its policies are programmed; the second round shows what changed.
	[ "$round" = 1 ] || sleep 30
	while IFS=$'\t' read -r source source_pod source_ip source_node <&3; do
		case $source in
		client | standalone-a | standalone-b | host-network | egress-*) ;;
		*) continue ;;
		esac
		echo "round $round: probing from $source_pod" >&2
		probe_from_source >>"$results"
	done 3<<<"$pods"
done

echo "$(wc -l <"$results" | tr -d ' ') measurements in $results"

# placed <workload pattern> <address prefix>: whether such a source on an application node got such
# an address. The data node's pods do not count: its Security Group cannot reach the database.
placed() {
	awk -F '\t' -v workload="$1" -v prefix="$2" '
		NR == FNR { group[$1] = $2; next }
		$1 ~ workload && group[$4] == "app" && index($3, prefix) == 1 { found = 1 }
		END { exit !found }' <(printf '%s\n' "$nodes") <(printf '%s\n' "$pods")
}

# The database rules differ by source address, and chance decides which ones application pods get.
application='^(client|standalone-a|standalone-b)$'
missing=""
placed "$application" 10.42.1. || missing="$missing
  application pod with an address in 10.42.1.0/24"
placed "$application" 10.42.3. || missing="$missing
  application pod with an address in 10.42.3.0/24"
placed "$application" 10.42.2. || missing="$missing
  application pod in zone b"
placed '^host-network$' 10.42.1. || missing="$missing
  hostNetwork pod with an address in 10.42.1.0/24"
if [ -n "$missing" ]; then
	echo "Planned placements that did not occur:$missing"
else
	echo "All planned placements occurred."
fi
