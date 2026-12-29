<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
  <img src="docs/images/logo-light.svg" alt="Suiro logo" width="128" height="128">
</picture>

<h1>Suiro 水路</h1>

<p><b>Know before a merge whether a change breaks a network path that must work, or opens one that must stay closed.</b></p>

<p>
  <a href="https://github.com/Soo-de/suiro/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/Soo-de/suiro/ci.yml?branch=develop&label=ci&style=flat&labelColor=1c1c1f" alt="CI status"></a>
  <a href="https://github.com/Soo-de/suiro/tags"><img src="https://img.shields.io/github/v/tag/Soo-de/suiro?sort=semver&label=version&style=flat&labelColor=1c1c1f&color=6b655c" alt="Latest version"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Soo-de/suiro?style=flat&labelColor=1c1c1f&color=6b655c" alt="Go version"></a>
  <a href="docs/deploying.md"><img src="https://img.shields.io/badge/deploy-helm-6b655c?style=flat&labelColor=1c1c1f" alt="Deployed with Helm"></a>
</p>

<p>
  <a href="https://soo-de.github.io/suiro/">Live demo</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#documentation">Documentation</a>
</p>

</div>

<p>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/paths-dark.png">
  <img src="docs/images/paths-light.png" alt="The new Paths page: what can reach payments-api and what it can reach, with the steps that deny the path from orders">
</picture>
</p>

<p align="center"><sub>The new Paths page, in development. The <a href="https://soo-de.github.io/suiro/">live demo</a> shows the current one.</sub></p>

Suiro is in early development. Today it analyzes the Kubernetes manifests on the branch each application is registered
with, and a working copy through the CLI. Pull request previews and the AWS layer are not there yet
([details](#what-works-today)).

## Why

A NetworkPolicy change is a few lines of YAML, and what it does depends on labels and policies that live elsewhere.
Tighten the policy in front of a database, and a payment service in another namespace may no longer reach it: the
manifest applies cleanly, and the first sign is a timeout in production. Loosen a selector, and a path that was meant
to stay closed opens with no sign at all. Suiro reads the manifests, works out which paths exist between workloads and
the outside, and says for each one what the rules allow. It does not send traffic.

## Verdicts

Each path, from a source to a destination on a range of ports, gets one of four verdicts, with the gates that were
looked at and the reason.

| Verdict | Meaning | Example |
|---|---|---|
| Allow | Every examined gate lets it through, wherever the pods are placed. | `analytics/reader` to `data/db`, whose policy admits the `analytics` namespace. |
| Deny | A gate blocks it in every case. | `marketing/mailer` to the same `db`: no rule admits it. |
| Placement&#8209;dependent | Some cases pass and some are blocked. | A rule admits an IP block that holds only part of the source addresses. |
| Unknown | The inputs do not settle it. | A source in a namespace whose labels nothing declares. |

Allow describes the network rules only, not that the service accepts the connection; every analysis lists what it did
not examine.

## How it works

```mermaid
flowchart LR
    GH[("GitHub<br>repositories")] -->|GitHub App| GC[git-collector]
    GC <-->|files / objects| RD[renderer]
    K8S[("Kubernetes API<br>namespaces")] -->|labels| CC["cloud-collector<br>(optional)"]
    AWS[("AWS network")] -. not analyzed yet .-> CC
    REG[/"registrations<br>folder"/] --> S[server]
    GC -->|snapshots| S
    CC -->|snapshots| S
    S <--> DB[("PostgreSQL")]
    S --> UI["web UI and CLI"]
```

The registrations folder names each environment and the applications in it. The git-collector reads their
repositories, the renderer turns Helm charts, Kustomize overlays and plain YAML into objects, and the cloud-collector,
when enabled, reads the namespace labels of the live cluster. The server builds the reachability graph from these and
serves it to the web UI and the CLI.

Suiro only reads from the systems it connects to. Credentials stay with the service that uses them: the git-collector
holds the GitHub App key, the cloud-collector the cluster token, and the renderer, which handles untrusted input, has
none.

## What works today

On `develop`, ahead of the latest release:

- Kubernetes workloads and NetworkPolicy, from plain YAML, Helm charts and Kustomize overlays
- Required paths that an application declares in `suiro-expectations.yaml`, reported as warnings
- Web UI, CLI and Helm chart
- Live reading of GitHub repositories through a GitHub App, with results kept in PostgreSQL for a set period
- Namespace labels read from the live cluster ([cloud-collector](docs/deploying.md#cloud-collector), off by default)
- A cluster profile for each environment
- A list of earlier analyses (`suiro analyses`)
- Several environments analyzed at once

## In progress and planned

- **AWS layer.** Reading the AWS network is being built; the analysis does not use it yet and the server refuses `aws`
  sources.
- **Pull request previews.** Planned. Until then, [`suiro analyze --dir`](docs/cli.md#local-mode) analyzes a working
  copy, without comparing it with the target branch.

There is no sign-in yet, so do not expose the server to people who should not see your network layout.

## Quick start

This runs the server on sample data and needs no credentials. You need Go (version in `go.mod`), Node.js 22 and `make`.

```sh
git clone -b develop https://github.com/Soo-de/suiro.git
cd suiro
(cd ui && npm ci && npm run build)   # the web UI, built into the server
make serve
```

Open http://localhost:8080 and choose the `cluster-namespaces` environment. `make serve` listens on all interfaces;
prefix it with `SUIRO_HTTP_ADDR=127.0.0.1:8080` to keep it on this machine.

To ask the same server from the command line, in a second terminal:

```sh
make build
bin/suiro paths --environment cluster-namespaces --namespace data
```

## Documentation

| Page | Contents |
|---|---|
| [Running](docs/running.md) | Bundle mode, live mode, registrations and settings |
| [Deploying](docs/deploying.md) | Container image and Helm chart |
| [CLI](docs/cli.md) | Commands, local mode, exit codes |
| [Web UI](ui/README.md) | UI development, mock mode |
| [Lab runbook](deploy/lab/README.md) | Installing on a kubeadm and Calico lab and checking verdicts against real connectivity |
| [AWS lab](deploy/aws-lab/README.md) | A short-lived AWS environment and the tools to record it |

## Development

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
