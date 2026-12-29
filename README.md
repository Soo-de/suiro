# Suiro

Suiro (水路, "waterway") tells you, before a change is merged, whether it breaks a network path that must work or
opens one that must stay closed. It reads Kubernetes manifests from git and the AWS network read-only, builds one
reachability graph across both layers, and gives every path a verdict: allow, deny, placement-dependent or unknown,
with the gates it looked at and the reason.

Status: early development.

## Build

Requires Go (version in `go.mod`).

```sh
make build      # all programs into bin/
make test
make help       # every target
```

The product version is the root `VERSION` file; the server binary and the UI both carry it as `v<VERSION>`. Bump it
for a release (`make build VERSION=...` overrides it for one build).

The PostgreSQL tests run when `SUIRO_TEST_DATABASE_URL` names a `postgres://` database they may create schemas in
(for example `postgres://suiro@127.0.0.1:55432/suiro_test?sslmode=disable`); otherwise they are skipped, and in CI
they fail instead.

## Run

`make serve` runs the server in bundle mode on sample bundles and needs no credentials.

Live mode reads a registrations folder and watches real repositories. It needs three processes; the programs do not
read `.env` themselves, so export the settings first (every key is listed in `.env.example`):

```sh
SUIRO_GRPC_ADDR=:9091 bin/renderer
SUIRO_GRPC_ADDR=:9090 SUIRO_RENDERER_ADDR=localhost:9091 \
  SUIRO_GITHUB_APP_ID=... SUIRO_GITHUB_APP_KEY_FILE=... bin/git-collector
SUIRO_REGISTRATIONS_DIR=... SUIRO_GIT_COLLECTOR_ADDR=localhost:9090 bin/server
```

The registrations folder holds one file per environment (`kind: Environment`, suggested path
`environments/<name>.yaml`) and one per application (`kind: Application`, suggested path
`applications/<environment>/<team>/<name>.yaml`). Every `.yaml` and `.yml` file is read, in subfolders too; hidden files and folders
are not. An invalid file keeps its last valid version in force, and records that conflict across files are left out.

An environment file may carry the environment's own cluster profile, the values AWS cannot tell:

```yaml
apiVersion: suiro/v1
kind: Environment
name: prod
profile:
  networkPolicyEnforcement: on
  externalSNAT: off
  excludeSNATCIDRs: []
```

An environment without `profile` uses the file `SUIRO_CLUSTER_PROFILE_FILE` names. The two are never merged, so
`profile: {}` leaves every value unknown. Wherever `externalSNAT` is off, `excludeSNATCIDRs` must be written too,
`[]` for none; a profile file that sets `off` alone no longer loads.

The git-collector needs a GitHub App installed on the registered repositories (its app ID and key file). The server
also takes an optional `SUIRO_CLUSTER_PROFILE_FILE`, and `SUIRO_MESSAGE_LIMIT_MIB` and `SUIRO_COLLECTOR_HEARTBEAT`
must match the collectors'. An environment may set `cluster: {}` when `SUIRO_CLOUD_COLLECTOR_ADDR` names a
cloud-collector (see [Cloud collector](#cloud-collector)); without one the file is refused. A file that sets `aws` is
refused either way: the analysis cannot read AWS sources yet, and ignoring one would overstate what was checked.
With `SUIRO_DATABASE_URL` (a PostgreSQL 14 or later connection URL) results and reads persist in that database,
whose schema the server migrates at start; without it nothing persists across a restart.
Try `curl localhost:8080/api/v1/environments`.
The server also serves the UI when it was built first (`cd ui && npm ci && npm run build`); the image always includes it.

## Deploy

`make image` builds one image with every program. `deploy/helm/suiro` runs the server, git-collector and renderer from
it, with a bundled PostgreSQL unless `database.url` is set, and the cloud-collector when it is enabled (below). `deploy/lab/README.md` is the runbook for the lab cluster.

To upgrade a release and keep its earlier values, pass `--reset-then-reuse-values` to `helm upgrade`: `--reuse-values`
leaves out the defaults a newer chart adds, and the render fails without them.

This version analyses every environment once more after the upgrade, and the gate chain of older analyses is no
longer available.

### Cloud collector

`cloudCollector.enabled=true` adds the cloud-collector. It reads the namespaces of the cluster it runs in, so the
environment of that cluster may set `cluster: {}` and is analyzed with the live namespace labels. Its pod is the only
one with a Kubernetes API token, and its ClusterRole allows list and watch on namespaces. Set
`networkPolicy.kubernetesAPIPort` to the port behind the `kubernetes` Service: 6443 by default, 443 on EKS.

The server reports a read older than `cloudCollector.staleAfter` (default 1h) as stale; keep it at least twice
`cloudCollector.pollInterval` (default 5m).

The collector also takes the AWS identity the platform gives its pod (EKS Pod Identity) and can assume one IAM role per
environment (nothing reads AWS until the server accepts `aws` sources). The roles come from a Secret you create, holding a map from environment name to role ARN:

```yaml
prod: arn:aws:iam::123456789012:role/suiro-read
```

Name it in `cloudCollector.awsRoles.existingSecret` (key `roles.yaml`) and set `cloudCollector.awsRegion`. The map is
read at start, so after changing the Secret restart the collector with
`kubectl rollout restart deployment/<release>-cloud-collector`. Environments without an entry are read with the pod's
own identity.

### Sizes

By default one analysis covers at most 1,500 endpoints (`SUIRO_ANALYSIS_ENDPOINT_LIMIT`), 10,000 filter rules
(`SUIRO_ANALYSIS_RULE_LIMIT`) and 30,000,000 chain evaluations (`SUIRO_ANALYSIS_EVALUATION_LIMIT`); `server.env` in
the chart overrides them. For 1,500 endpoints give the server 1 GiB of memory and 2 vCPU. For more memory, raise
`server.resources.limits.memory` and `server.goMemoryLimit` (about 90% of it) together; the server then keeps more
environments ready.

## CLI

The server commands ask `http://localhost:8080` unless `--server` or `SUIRO_SERVER_URL` names another server. In a
cluster the chart exposes the server only through its Ingress, which is off by default because there is no login yet;
without it, port-forward the server to 8080 first. No credentials are sent yet.

```sh
bin/suiro environments
bin/suiro summary --environment lab
bin/suiro paths --environment lab --namespace payments
bin/suiro explain --environment lab --path "<a row's key from suiro paths>"
bin/suiro analyses --environment lab --limit 20
```

Local mode analyzes in process: `bin/suiro analyze --bundle bin/bundles/<scenario>.json` (`make bundles` writes the
bundles) or `bin/suiro analyze --dir <folder> --registrations <folder>`. It is a test and output tool that knows no rule
set or before side, and a cluster profile only from `--profile` or, with `--dir`, from the environment's registration,
which is used instead.

Every command explains itself with `-h`; the commands that print results print JSON with `--format json`.

Exit codes: 0 clean; 1 a new finding of a block-mode rule fails; 2 usage error or no result; 3 partial or failed,
never clean; 4 pending (the environment has no analysis yet).
