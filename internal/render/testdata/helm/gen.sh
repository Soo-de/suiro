#!/bin/sh
# Rebuilds the goldens; run from the repository root. See ORACLE.md.
set -eu
export GOPROXY="file://$HOME/go/pkg/mod/cache/download"
H=internal/render/testdata/helm
h() { go run helm.sh/helm/v4/cmd/helm@v4.3.2 "$@"; }
t() { h template web "$@" --namespace default --kube-version 1.37.0 --skip-tests --skip-schema-validation; }
t "$H/basic/charts/web" >"$H/basic.golden.yaml"
h package "$H/basic/charts/web/charts/sub" -d "$H"
h package "$H/nested/wrap" -d "$H"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/helm.XXXXXX")
cp -R "$H/basic/charts/web/." "$tmp/"
rm -rf "$tmp/charts/sub"
cp "$H/sub-0.1.0.tgz" "$tmp/charts/"
t "$tmp" >"$H/archive.golden.yaml"
rm -rf "$tmp"
t "$H/root" >"$H/root.golden.yaml"
V="$H/values/apps/web"
t "$V" >"$H/values-default.golden.yaml"
t "$V" -f "$V/values-one.yaml" -f "$V/../shared/values.yaml" --set d=first --set d=param --set num=123 \
	--set-string str=123 --set 'comma=x\,y' --set 'escaped=p\,q' --set 'list={a,b}' --set sub.enabled=true \
	>"$H/values-set.golden.yaml"
t "$H/functions" >"$H/functions.golden.yaml"
