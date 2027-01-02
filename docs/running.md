# Running Suiro

## Bundle mode

`make serve` runs the server in bundle mode on sample bundles and needs no credentials.

The server also serves the UI when it was built first (`cd ui && npm ci && npm run build`); the image always includes it. Without it the server answers the API only.

## Live mode

Live mode reads a registrations folder and watches real repositories. It needs three processes; the programs do not
read `.env` themselves, so export the settings first (every key is listed in `.env.example`):

```sh
SUIRO_GRPC_ADDR=:9091 bin/renderer
SUIRO_GRPC_ADDR=:9090 SUIRO_RENDERER_ADDR=localhost:9091 \
  SUIRO_GITHUB_APP_ID=... SUIRO_GITHUB_APP_KEY_FILE=... bin/git-collector
SUIRO_REGISTRATIONS_DIR=... SUIRO_GIT_COLLECTOR_ADDR=localhost:9090 bin/server
```

## Registrations

The registrations folder holds one file per environment (`kind: Environment`, suggested path
`environments/<name>.yaml`) and one per application (`kind: Application`, suggested path
`applications/<environment>/<team>/<name>.yaml`). Every `.yaml` and `.yml` file is read, in subfolders too; hidden files and folders
are not. An invalid file keeps its last valid version in force, and records that conflict across files are left out.
`GET /api/v1/registrations` lists every file with its state and, unless it is in force, the reason. A file is
`in-force`, `refused` when its content cannot be read or breaks a rule, or `left-out` when it is valid but not used.

## Cluster profile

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

## Settings and behaviour

The git-collector needs a GitHub App installed on the registered repositories (its app ID and key file). The server
also takes an optional `SUIRO_CLUSTER_PROFILE_FILE`, and `SUIRO_MESSAGE_LIMIT_MIB` and `SUIRO_COLLECTOR_HEARTBEAT`
must match the collectors'. An environment may set `cluster: {}` when `SUIRO_CLOUD_COLLECTOR_ADDR` names a
cloud-collector (see [Cloud collector](deploying.md#cloud-collector)); without one the file is refused. A file that sets `aws` is
refused either way: the analysis cannot read AWS sources yet, and ignoring one would overstate what was checked.
With `SUIRO_DATABASE_URL` (a PostgreSQL 14 or later connection URL) results and reads persist in that database,
whose schema the server migrates at start; without it nothing persists across a restart.
A collector the server hears nothing from for three heartbeats is silent: `listSources` says so under
`collectors`. A server heartbeat shorter than the collectors' can therefore report a healthy one as silent.
Try `curl localhost:8080/api/v1/environments`.
