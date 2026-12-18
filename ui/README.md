# Suiro UI

React + TypeScript + Vite. Run everything from `ui/`.

| Command | What it does |
|---|---|
| `npm run generate` | Writes `src/api/schema.gen.ts` from `../internal/api/openapi.yaml` (git-ignored). |
| `npm run dev` | Dev server; `/api` is proxied to `$SUIRO_API_URL` (default `http://localhost:8080`). |
| `npm run dev:mock` | Dev server with mock mode (msw); pick a fixture set with `?scenario=<name>`. |
| `npm run build` | Production build into `dist/app`. |
| `npm run build:mock` | Mock-mode build into `dist-mock` (git-ignored); fails when a fixture is missing from the bundle. |
| `npm run build:demo` | The mock build in the `demo` scenario into `dist-mock`, with `404.html` equal to `index.html`; `-- --base=/suiro/` builds it for a sub-path. Published at https://soo-de.github.io/suiro/ by `.github/workflows/pages.yml`. |
| `npm run typecheck` | Type-checks `src/` and `tests/`. |
| `npm run lint` | eslint and stylelint, including the rule that colors live only in `src/theme/tokens.css`. |
| `npm test` | vitest (jsdom), `tests/**/*.test.{ts,tsx}`. |
| `npm run check` | generate, typecheck, lint, test. |

Scenarios for mock mode: `default`, `empty`, `no-analysis`, `first-failed`, `failed-attempt`, `partial`,
`unreachable`, `mixed`, `waiting` (seeds three pending registrations in localStorage when the key is absent),
`row-missing`, `list-error`, `no-paths`, `long-name`, `slow` (every answer after 2 s), `no-workloads`,
`no-applications`, `sources-error`, `sources-access-error`, `sources-read-error`, `analyzing`, `register-done`,
`register-partial`, `register-failed`. For the Paths page (`/e/<name>/paths`): `very-slow` (every answer after
12 s), `paths-many` (`/e/workloads/paths`, 280 paths in two pages), `paths-next-error`, `paths-error`,
`paths-bad-request` (`?ports=tcp/5432`), `environment-removed` (after 8 s), `placement`
(`/e/np-ipblock-masked/paths`), `hidden-endpoint` and `enforcement-unknown` (`/e/demo/paths?namespace=payments`).
The path panel (a row of the list, or `?path.source=…&path.destination=…&path.ports=…`, and `panel=info`) has its own
scenarios, all with the default analysis 1 unless noted: `deny-undetermined` (a block beside an undetermined step),
`many-policies` (twelve policies in one step), `explain-unavailable` (410), `explain-timeout` (503) and `detail-error`
(500) for the external-private → db path; `svc-mapping` (`/e/svc-mapping/paths`, Service port mappings) and
`input-problem` (`/e/np-invalid/paths`, an incomplete input); `partial`, `placement`, `mixed`, `hidden-endpoint`,
`unknown-values`, `new-analysis` and `enforcement-unknown` also answer the details recorded for them, and
`enforcement-unknown` is the only one whose sources have a commit, so the only one that links to files on GitHub.
The `default` scenario answers the gate chain of every path; elsewhere, rows with no recorded detail show the
generic chain error.
Only recorded queries are answered; any other filter fails like an unreachable server.

The Map (`?view=map` on the Paths page) draws namespaces, and the workloads once a namespace or endpoint is chosen.
The `default` scenario answers every namespace, endpoint and arrow of analysis 1 and each namespace of analysis 3;
`?view=map&sourceNamespace=marketing&destinationNamespace=data` shows a view with every path blocked.
`paths-many` answers the map of `namespace=default` (`/e/workloads/paths`), `map-too-large` has more paths there than
the map loads, and `map-error` answers the map paths of `namespace=data` with 500. Clicks on the map of analyses 2,
3 and 24 that were not recorded show the load error.

`?role=viewer` in mock mode hides what a user who may not register cannot use (the register buttons and panel, the
Waiting row links, the top bar's Register button).

The register panel is opened by the URL: `?register=details|files|status`, with `&environment=<name>` on the status
step.

The version label shows the version fixed at build time, the same one the server binary carries: `SUIRO_VERSION`
when it is set (`SUIRO_VERSION=0.2.0 npm run build`), else the repository's `VERSION` file, else `dev`. A value that
starts with a digit gets a leading `v` (`v0.1.0`). Tests see the same value.

The appearance (theme family Washi, Kami or Kiri, mode light, dark or system, and color-blind statuses) is set on
the settings page (`/settings`, the gear) and with the mode toggle, and stored in `localStorage["suiro.appearance"]`;
a script in `index.html` applies it before the first paint (default Washi, light). A legacy `suiro.theme` value is
migrated once.

The `demo` scenario is for the demo site: for analyses 1 to 3 (cluster-namespaces, expectations, kinds) it answers
every path list query the server would answer in one page (a scope, valid parameters, known endpoint keys, `limit`
not exceeded, no `cursor`) by filtering the complete recorded list, and it holds the gate chain of every path.
Any other query fails like in every scenario. `default` answers gate chains only for analysis 1 and the path lists
that were recorded one by one.

A mock build starts in the scenario named by `?scenario=`, else by the build variable `VITE_MOCK_SCENARIO`, else
`default`: `VITE_MOCK_SCENARIO=demo npm run build:mock`.

Fixtures in `src/mocks/fixtures/` are recorded responses of the real server, edited only where a state needs it
(`derived_from` and `changes` say how). `src/mocks/recorded/` is untracked input for building them.
