# Oracle: plain YAML fixtures

Expected objects are never typed into the tests: they come from
`testutil.Snapshot` of the same documents, and from the decisions of the
A1-6a contract. Fixtures are Kubernetes documentation examples.

| Fixture | Source | Why it is here |
|---|---|---|
| `basic/k8s/deployment.yaml` | kubernetes.io/docs/concepts/workloads/controllers/deployment/ (`controllers/nginx-deployment.yaml`), namespace added | namespaced workload, kept pod fields |
| `basic/k8s/web.yml` | Service from kubernetes.io/docs/concepts/services-networking/service/ (`my-service`); NetworkPolicy from kubernetes.io/docs/concepts/services-networking/network-policies/ (`test-network-policy`) | several documents in one file; `--- # note` separator, an empty document, a comment-only document, a leading comment |
| `basic/k8s/ingress.json` | kubernetes.io/docs/concepts/services-networking/ingress/ (`minimal-ingress`), written as JSON | `.json` is read |
| `basic/k8s/cluster.yaml` | Namespace from kubernetes.io/docs/tasks/administer-cluster/namespaces-walkthrough/ (`development`); ClusterRole from kubernetes.io/docs/reference/access-authn-authz/rbac/ (`secret-reader`) | cluster-scoped objects get a key without namespace |
| `basic/k8s/sub/suiro-expectations.yaml` | ConfigMap from kubernetes.io/docs/concepts/configuration/configmap/ | a nested expectations file is a manifest |
| `basic/other/outside.yaml` | same ConfigMap shape | a file outside Path is not read |
| `basic/notes.txt`, `basic/README.md` | manifest text under other extensions | other extensions are skipped |
| `basic/suiro-expectations.yaml` | deliberately invalid YAML | the file at the top of Path is not a manifest; read as the expectations file, it does not parse |
Cases written inline in the tests (invalid paths, YAML errors, limits) are
worked out from the contract's decisions; each states its reasoning next to
the case.
