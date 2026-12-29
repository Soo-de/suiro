# Deploying Suiro

There is no sign-in yet: whoever can reach the server can read its results. The chart's Ingress is off by default.

`make image` builds one image with every program. `deploy/helm/suiro` runs the server, git-collector and renderer from
it, with a bundled PostgreSQL unless `database.url` is set, and the cloud-collector when it is enabled (below). The [lab runbook](../deploy/lab/README.md) installs it on the lab cluster.
The [AWS lab](../deploy/aws-lab/README.md) is a short-lived AWS environment for recording its network.

## Upgrading

To upgrade a release and keep its earlier values, pass `--reset-then-reuse-values` to `helm upgrade`: `--reuse-values`
leaves out the defaults a newer chart adds, and the render fails without them.

This version analyses every environment once more after the upgrade, and the gate chain of older analyses is no
longer available.

## Cloud collector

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

## Sizes

By default one analysis covers at most 1,500 endpoints (`SUIRO_ANALYSIS_ENDPOINT_LIMIT`), 10,000 filter rules
(`SUIRO_ANALYSIS_RULE_LIMIT`) and 30,000,000 chain evaluations (`SUIRO_ANALYSIS_EVALUATION_LIMIT`); `server.env` in
the chart overrides them. For 1,500 endpoints give the server 1 GiB of memory and 2 vCPU. For more memory, raise
`server.resources.limits.memory` and `server.goMemoryLimit` (about 90% of it) together; the server then keeps more
environments ready.
