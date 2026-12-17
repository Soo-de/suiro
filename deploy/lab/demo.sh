#!/bin/sh
# Usage: demo.sh <checkout of suiro-demo-repo>
# Renders the demo applications the way Suiro does and applies them to the lab
# with only image, args, env and nodeSelector changed (see demo/kustomization.yaml).
#
# It stops when the checkout has uncommitted or untracked changes, and deletes the
# demo's own namespaces (web, payments, orders, ledger) before applying, so nothing
# of an earlier revision stays enforced.
set -eu

[ $# -eq 1 ] || { echo "usage: $0 <demo repository checkout>" >&2; exit 2; }
repo=$(cd "$1" && pwd)
if [ -n "$(git -C "$repo" status --porcelain)" ]; then
	echo "$repo has uncommitted or untracked changes; commit or remove them first" >&2
	exit 1
fi
here=$(cd "$(dirname "$0")" && pwd)
out=$here/demo/rendered

rm -rf "$out"
mkdir -p "$out"

kubectl kustomize "$repo/apps/web/overlays/prod" > "$out/web.yaml"
# The release name is the application name, as Suiro renders it.
helm template orders "$repo/charts/orders" --namespace orders > "$out/orders.yaml"
for app in payments ledger; do
	for f in "$repo/apps/$app"/*.yaml; do
		cat "$f"
		echo '---'
	done > "$out/$app.yaml"
done

revision=$(git -C "$repo" rev-parse HEAD)
echo "Deploying revision $revision"
kubectl delete namespace web payments orders ledger --ignore-not-found --wait=true
kubectl apply -k "$here/demo"
for target in web/web payments/payments-api orders/orders ledger/ledger; do
	kubectl -n "${target%%/*}" rollout status "deployment/${target##*/}" --timeout=3m
done
