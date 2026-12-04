# Oracle: Kustomize fixtures

Expected objects are never typed into the tests. Each golden is the output of
the Kustomize CLI v5.8.2 (api and kyaml v0.21.2) on the fixture tree, built
offline from the module cache. The golden is built from a temporary copy of
the fixture with this appended to the top kustomization, so each object
carries its origin annotation, from which the tests derive `Origin.File`:

```
buildMetadata:
  - originAnnotations
```

The command, with `<copy>/<dir>` the copy of the fixture and its top
kustomization directory:

```
GOPROXY=file://$HOME/go/pkg/mod/cache/download go run sigs.k8s.io/kustomize/kustomize/v5@v5.8.2 build <copy>/<dir>
```

| Golden | Fixture and directory | Source | Why it is here |
|---|---|---|---|
| `overlay-prod.golden.yaml` | `overlay`, `apps/prod` | nginx Deployment from kubernetes.io/docs/concepts/workloads/controllers/deployment/, Service from kubernetes.io/docs/concepts/services-networking/service/, ClusterRole from kubernetes.io/docs/reference/access-authn-authz/rbac/; overlay shape from the Kustomize "hello world" example (`namespace`, `namePrefix`, `configMapGenerator`) | base outside Path, namespace applied, generated ConfigMap, cluster-scoped object |
| `overlay-dev.golden.yaml` | `overlay`, `apps/dev` | same base | no `namespace:`: objects without one get the request's namespace |
| `order-fifo.golden.yaml` | `order`, `fifo` | Namespace from the namespaces walkthrough, ConfigMap `game-demo` from the ConfigMap page, Deployment and Service as above | `sortOptions: {order: fifo}` keeps resource order |
| `order-legacy.golden.yaml` | `order`, `legacy` | same base | without `sortOptions` the legacy order applies |
| `prefix.golden.yaml` | `prefix`, `.` | ConfigMap `game-demo` | quoted `namePrefix: "on"` (a YAML 1.1 boolean when bare) and a kustomization at the root |
| `transformer.golden.yaml` | `transformer`, `.` | Service `my-service`; `LabelTransformer` as in the Kustomize builtin plugin docs | builtin transformer config in `transformers`; its `fieldSpecs` also reach `spec/selector` of a Service, a field `ReduceBody` keeps (the golden has `tier: frontend` there) |
| `expectations.golden.yaml` | `expectations`, `app` | ConfigMap `game-demo` | the expectations file at the top of Path is read after the objects |

Bare `namePrefix: on` has no golden: the CLI itself rejects it ("cannot
unmarshal bool into Go struct field Kustomization.namePrefix of type
string"), so it has no golden.

A directory holding two kustomization files (for example `kustomization.yaml`
and `kustomization.yml`) has no golden either: the CLI fails with "Found
multiple kustomization files", so the render ends as a build failure.

The expectations file in `expectations/app` is a copy of
`../expectations/example.yaml`. Cases written inline in the tests (refusals,
truncation, errors) are worked out from the contract's decisions; each states
its reasoning next to the case.
