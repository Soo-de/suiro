# Oracle: expectations file fixtures

Expected objects are never typed into the tests: they come from
`testutil.Expectations` of the same file, the reference publication.

| Fixture | Source | Why it is here |
|---|---|---|
| `example.yaml` | the example in the doc comment of `model.ExpectationsFile` | a valid file with two entries |
| `body.yaml` | the first entry of that example, with `note: hello` added and `sources` set to `{all: true}` | an unknown field is dropped; a field the adapter rejects is kept (`model.ExpectationsFile` validation) |

Cases written inline in the tests follow the decisions of the A1-6b contract
(validation order, messages, lines); YAML values follow YAML 1.1 as
`sigs.k8s.io/yaml` reads them.
