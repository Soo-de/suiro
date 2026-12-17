#!/bin/sh
# Usage: load-image.sh <image> [node...]
# Copies a local image into containerd of the lab nodes (default worker-1),
# so no registry is needed. Needs docker and multipass.
set -eu

[ $# -ge 1 ] || { echo "usage: $0 <image> [node...]" >&2; exit 2; }
image=$1
shift
[ $# -gt 0 ] || set -- worker-1

tar=$(mktemp "${TMPDIR:-/tmp}/suiro-image.XXXXXX")
trap 'rm -f "$tar"' EXIT

docker save -o "$tar" "$image"
for node in "$@"; do
	multipass transfer "$tar" "$node:/tmp/suiro-image.tar"
	multipass exec "$node" -- sudo ctr -n k8s.io images import /tmp/suiro-image.tar
	multipass exec "$node" -- rm -f /tmp/suiro-image.tar
done
