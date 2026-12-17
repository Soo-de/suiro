# Lab runbook

Installs Suiro on the kubeadm/Calico lab, deploys the demo applications as Suiro analyzed them, and compares Suiro's
verdicts with real pod-to-pod connectivity. Nodes: `control-plane`, `worker-1` (label `workload=tool`, runs Suiro)
and `worker-2` (label `workload=demo`, runs the demo pods). `kubectl` and `helm` must reach the lab API server.

## 1. Image

```sh
make image                                # builds suiro:v0.1.0
deploy/lab/load-image.sh suiro:v0.1.0     # docker save, multipass transfer, ctr import on worker-1
```

## 2. Install

```sh
export SUIRO_GITHUB_APP_ID=<app id>
deploy/lab/install.sh        # creates namespace suiro (Pod Security restricted), then stops: the Secret is missing
kubectl -n suiro create secret generic suiro-github-app --from-file=private-key.pem="$SUIRO_GITHUB_APP_KEY_FILE"
deploy/lab/install.sh        # installs the chart with deploy/lab/values.yaml and waits
kubectl -n suiro get pods -o wide
helm -n suiro list
```

The first install may show a few server restarts while the bundled PostgreSQL starts.

Through the ingress (add `<Traefik LB IP> suiro.lab` to `/etc/hosts` to use a browser):

```sh
curl -H 'Host: suiro.lab' http://<Traefik LB IP>/api/v1/environments    # environment lab with a baseline
curl -H 'Host: suiro.lab' http://<Traefik LB IP>/                        # the UI
```

### If the first analysis has no applications

Seen on 17.12.2026 on a host whose DNS search domains (several `discord.com` names) also reached the lab nodes: a pod's
lookup of `api.github.com` matched a wildcard record under one of those domains, and the git-collector logged
`x509: certificate is not valid for any names, but wanted to match api.github.com`. Check the log and the search
domains a pod gets:

```sh
kubectl -n suiro logs deploy/suiro-git-collector
kubectl -n suiro exec statefulset/suiro-postgresql -- cat /etc/resolv.conf    # the Suiro images have no shell or cat
```

The fix used in the lab was a CoreDNS `template` rule that answers NXDOMAIN for `github.com` names under those search
domains, followed by a server restart:

```sh
kubectl -n suiro rollout restart deploy/suiro-server
```

## 3. Demo applications

```sh
deploy/lab/demo.sh <checkout of suiro-demo-repo>
```

It stops when the checkout has uncommitted or untracked changes, deletes the demo's own four namespaces (`web`,
`payments`, `orders`, `ledger`) and waits for them to be gone, so nothing of an earlier revision stays enforced. Then it
renders the four applications the way Suiro does and applies them with only the image (agnhost), args, env and
`nodeSelector` changed. It prints the revision it deployed.

The server keeps the older revision of a source whose content did not change, so the revisions need not be equal. For
every source on conncheck's `Sources:` line, the application's files must be the same at that revision and at the
deployed one; this must succeed (no output) in the demo checkout, with the path from `deploy/lab/values.yaml`:

```sh
git -C <demo checkout> diff --quiet <revision on the Sources: line> HEAD -- <application path>
```

Isolation probes of the Suiro pods, from a demo pod to a Suiro pod IP; both must print `TIMEOUT`:

```sh
kubectl -n web exec deploy/web -- /agnhost connect <renderer pod IP>:9090 --timeout=2s
kubectl -n web exec deploy/web -- /agnhost connect <server pod IP>:8080 --timeout=2s
```

## 4. Measure

```sh
kubectl -n suiro port-forward svc/suiro-server 8080:8080 &
go run ./deploy/lab/conncheck -server http://127.0.0.1:8080 > run1.md
```

conncheck reads Suiro's baseline from the API, finds the running pods with `kubectl get pods -A -o json`, and for each
ordered pair of workloads and each declared TCP container port runs `agnhost connect` from one pod of the source to
every pod of the destination. Only declared TCP container ports are probed. It prints a Markdown table of Suiro's
verdict, the measurement and whether they agree, and exits 0 when the run completes, differences included.

Rows to look at:

- Named port: `payments -> ledger tcp/8080 (http)` is opened by a rule naming the port `http`; `tcp/9091 (admin)` is
  opened by no rule and is the negative case.
- ipBlock: the `-> ledger tcp/9090 (metrics)` rows are opened only by an ipBlock over the pod CIDR. With
  `ipBlockAppliesToPods` unset Suiro says `unknown` (`ipblock-pod-match-unknown`), so run 1 shows them as `undetermined`.

Run 2 sets the toggle to what run 1 measured on those rows (`on` when they were open, `off` when blocked):

```sh
deploy/lab/install.sh --set-string clusterProfile.ipBlockAppliesToPods=<on|off>
```

Wait until conncheck's header shows a new analysis whose `Profile:` line carries the value, then run conncheck again
into `run2.md`. All rows should agree.
