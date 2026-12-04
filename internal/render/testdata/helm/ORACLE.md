# Oracle: Helm fixtures

Expected objects are never typed into the tests. Each golden is the output of
the Helm CLI v4.3.2 on the fixture tree, built offline from the module cache.
`gen.sh` holds the commands; run it from the repository root:

```
sh internal/render/testdata/helm/gen.sh
```

Every golden uses this command, with `<chart>` the chart directory and
`GOPROXY=file://$HOME/go/pkg/mod/cache/download`:

```
go run helm.sh/helm/v4/cmd/helm@v4.3.2 template web <chart> --namespace default \
  --kube-version 1.37.0 --skip-tests --skip-schema-validation
```

| Golden | Chart | Extra | Why |
|---|---|---|---|
| `basic.golden.yaml` | `basic/charts/web` | none | install order, hooks last, no test hook, NOTES, partial or CRD; subchart directory |
| `archive.golden.yaml` | copy of `basic/charts/web` with `charts/sub/` replaced by `charts/sub-0.1.0.tgz` | none | subchart archive |
| `root.golden.yaml` | `root` | none | chart at the repository root |
| `values-default.golden.yaml` | `values/apps/web` | none | condition-disabled dependency |
| `values-set.golden.yaml` | `values/apps/web` | `-f values-one.yaml -f ../shared/values.yaml --set d=first --set d=param --set num=123 --set-string str=123 --set 'comma=x\,y' --set 'escaped=p\,q' --set 'list={a,b}' --set sub.enabled=true` | order of value files and parameters, string forcing, commas, lists |
| `functions.golden.yaml` | `functions` | none | `lookup`, `getHostByName` and the Kubernetes version |

The renderer escapes an unescaped comma in a parameter value as Argo CD does,
so the parameter `comma` = `x,y` corresponds to `--set 'comma=x\,y'`.

`sub-0.1.0.tgz` is `helm package basic/charts/web/charts/sub`, and
`wrap-0.1.0.tgz` is `helm package nested/wrap`. `package` refuses a chart whose
own dependency is missing, so the missing one sits one level down, in
`wrap/charts/sub`. Packaging rewrites `Chart.yaml`: the `gone` entry is on line
6 in the archive (`tar -xzOf wrap-0.1.0.tgz wrap/charts/sub/Chart.yaml`).

## Origin lines

`Origin.File` comes from the golden's `# Source:` comment with the chart name
replaced by Path. `Origin.Line` is derived by hand from the template: it is the
line of the object's first line that is neither blank nor a comment, in the
template's rendered output.

| Template | Object | Line | Reason |
|---|---|---|---|
| `shop` `config.yaml` | ConfigMap | 2 | a comment is on line 1 |
| `shop` `config.yaml` | ServiceAccount | 10 | the template has it on line 9; the `include` above it renders two lines in place of none (its `{{-` joins it to `labels:`) |
| `shop` `service.yaml` | Service | 3 | a blank and a comment line come first |
| `shop` `deployment.yaml`, `hook.yaml`; `sub` `service.yaml` | all | 1 | the object starts the file |
| `rootdemo` `config.yaml` | ConfigMap | 2 | a comment is on line 1 |
| `values`, `functions` templates | all | 1 | the object starts the file |

Cases written inline in the tests (refusals, truncation, errors) are worked out
from the contract's decisions; each states its reasoning next to the case.

## Error cases

Error texts have no golden. The same CLI (`template web <chart>
--kube-version 1.37.0`) on small charts printed, and the tests expect:

| Input | CLI output | Expected location |
|---|---|---|
| tab on line 4 of `Chart.yaml` | `yaml: line 4:` | `Chart.yaml:4` |
| tab on line 3 of `values.yaml` | `yaml: line 3:` | `values.yaml:3` |
| no `version` in `Chart.yaml` | `chart.metadata.version is required` | no line |
| `name: {{ .Release.Name }` on line 4 | `parse error at (web/templates/x.yaml:4)` | line 4 |
| nil pointer on line 3 of a partial called with `template` | first line `web/templates/_helpers.tpl:3:10` | the partial, line 3 |
| `required` on line 4, `fail` on line 3 | `execution error at (web/templates/x.yaml:4:11)`, `(…:3:3)` | that line, not the one in the message |
| tab in the second document of an output | `yaml: line 5:` for that document | its line in the output |
| `--set 'a[x]=1'`, `--set 'a[-1]=1'` | `failed parsing --set data` | no file |

A partial called with `include` is different: for a nil pointer the first line
of the error, and for `required` the `execution error at (…)` token, name the
calling template. No case pins a partial's location through `include`.

## Missing dependencies and document lines

The CLI checks only the root chart's dependencies: it renders a chart whose
directory subchart lists a dependency missing from that subchart's `charts/`,
and drops it without a word. The renderer is stricter on purpose and refuses it
at that subchart's `Chart.yaml`.

| Input | CLI output | Expected |
|---|---|---|
| directory subchart with a missing dependency | renders | refused at the entry |
| `apiVersion: v1`, missing dependency only in `requirements.yaml` | `found in Chart.yaml, but missing in charts/ directory` | no line |
| `Chart.yaml` lists [b, a], `requirements.yaml` [a, b], b missing | the same, naming b | line of b in `Chart.yaml` |
| second document's text inside the first | both objects | lines 1 and 7 |
| `kind: [x` on line 9, also in a block scalar on line 7 | `yaml: line 1:` for that document | line 9 |
| broken string given to `tpl` | first line `template: web/templates/x.yaml:4:11: executing "…" at <tpl …>: error calling tpl: …` | no location: not an `at (` token, no match for the pattern |

## Review gaps

Goldens from the same command (`relns-team-a` with `--namespace team-a`), added to `gen.sh`:

| Golden | Chart | Why |
|---|---|---|
| `schema.golden.yaml` | `schema` | `values.yaml` violates `values.schema.json`; `--skip-schema-validation` renders it, and so does the renderer |
| `relns.golden.yaml`, `relns-team-a.golden.yaml` | `relns` | `.Release.Namespace` in one template, none in the other |
| `release.golden.yaml` | `release` | `.Release.Revision`, `IsInstall`, `IsUpgrade` of a first install: `web-r1-true-false` |
| `comments.golden.yaml` | `comments` | the CLI prints comment-only documents, the renderer skips them; the object is on line 6 of `cm.yaml` |

The default ignore rule (`templates/.?*`) is tested on the `root` chart with a truncated `templates/.notes.yaml`. A
failed sort is tested inline with two invalid templates, `a.yaml` and `b.yaml`. Running `gen.sh` again re-packs the
two `.tgz` files with new timestamps; keep the committed ones.
