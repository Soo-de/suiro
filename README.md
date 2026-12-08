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

The PostgreSQL tests run when `SUIRO_TEST_DATABASE_URL` names a `postgres://` database they may create schemas in
(for example `postgres://suiro@127.0.0.1:55432/suiro_test?sslmode=disable`); otherwise they are skipped, and in CI
they fail instead.

## Run

`make serve` runs the server in bundle mode on sample bundles and needs no credentials.

Live mode reads a registrations file and watches real repositories. It needs three processes; the programs do not
read `.env` themselves, so export the settings first (every key is listed in `.env.example`):

```sh
SUIRO_GRPC_ADDR=:9091 bin/renderer
SUIRO_GRPC_ADDR=:9090 SUIRO_RENDERER_ADDR=localhost:9091 \
  SUIRO_GITHUB_APP_ID=... SUIRO_GITHUB_APP_KEY_FILE=... bin/git-collector
SUIRO_REGISTRATIONS_FILE=... SUIRO_GIT_COLLECTOR_ADDR=localhost:9090 bin/server
```

The git-collector needs a GitHub App installed on the registered repositories (its app ID and key file). The server
also takes an optional `SUIRO_CLUSTER_PROFILE_FILE`, and `SUIRO_MESSAGE_LIMIT_MIB` and `SUIRO_COLLECTOR_HEARTBEAT`
must match the collector's. Environments must not set `cluster` or `aws` yet, since no collector reads them.
With `SUIRO_DATABASE_URL` (a PostgreSQL 14 or later connection URL) results and reads persist in that database,
whose schema the server migrates at start; without it nothing persists across a restart.
Try `curl localhost:8080/api/v1/environments`.
