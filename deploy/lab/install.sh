#!/bin/sh
# Usage: SUIRO_GITHUB_APP_ID=<id> install.sh [helm args...]
# Installs or upgrades the chart in the lab. The first run creates the
# namespace and stops until the GitHub App Secret exists (see README.md).
set -eu

: "${SUIRO_GITHUB_APP_ID:?set SUIRO_GITHUB_APP_ID to the GitHub App ID}"
root=$(cd "$(dirname "$0")/../.." && pwd)
ns=suiro

kubectl create namespace "$ns" --dry-run=client -o yaml | kubectl apply -f -
kubectl label namespace "$ns" pod-security.kubernetes.io/enforce=restricted --overwrite

if ! kubectl -n "$ns" get secret suiro-github-app >/dev/null 2>&1; then
	echo "Secret suiro-github-app is missing in namespace $ns." >&2
	echo "Create it from the key file, then run this script again:" >&2
	echo "  kubectl -n $ns create secret generic suiro-github-app --from-file=private-key.pem=\"\$SUIRO_GITHUB_APP_KEY_FILE\"" >&2
	exit 1
fi

helm upgrade --install suiro "$root/deploy/helm/suiro" -n "$ns" \
	-f "$root/deploy/lab/values.yaml" \
	--set-string githubApp.appId="$SUIRO_GITHUB_APP_ID" \
	--wait --timeout 5m "$@"
