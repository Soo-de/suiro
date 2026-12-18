import { computedPathLists } from "./demo-paths";
import { delay, http, HttpResponse, type RequestHandler } from "msw";

type Fixture = {
  request: { method: string; url: string };
  status: number;
  content_type: string;
  body: unknown;
};

const files = import.meta.glob<Fixture>(["./fixtures/*.json", "!./fixtures/index.json"], { eager: true, import: "default" });

function fixture(name: string): Fixture {
  const f = files[`./fixtures/${name}`];
  if (!f) throw new Error(`unknown fixture ${name}`);
  return f;
}

function sameQuery(a: URLSearchParams, b: URLSearchParams): boolean {
  const pairs = (q: URLSearchParams) => [...q].map(([k, v]) => `${k}=${v}`).sort();
  return JSON.stringify(pairs(a)) === JSON.stringify(pairs(b));
}

// One resolver per scenario: a request is answered only by a fixture with the same method, path and full
// query; anything else under /api/ is logged and fails like an unreachable server.
// `delayMs` holds back only matched fixtures; an unrecorded request still fails at once.
// `swap` answers with fixture `to` instead of `from` once `afterMs` have passed since the first request.
function handlersFor(
  names: string[],
  opts?: { delayMs?: number; swap?: { from: string; to: string; afterMs: number } },
): RequestHandler[] {
  const all = names.map((name) => ({ name, fx: fixture(name) }));
  let firstRequestAt: number | undefined;
  return [
    http.all("/api/*", async ({ request }) => {
      const url = new URL(request.url);
      firstRequestAt ??= Date.now();
      const swap = opts?.swap;
      const swapped = swap !== undefined && Date.now() - firstRequestAt >= swap.afterMs;
      const fxs = all.filter((f) => !swap || f.name !== (swapped ? swap.from : swap.to)).map((f) => f.fx);
      const fx = fxs.find((f) => {
        const want = new URL(f.request.url, "http://mock");
        return (
          f.request.method.toUpperCase() === request.method &&
          want.pathname === url.pathname &&
          sameQuery(want.searchParams, url.searchParams)
        );
      });
      if (!fx) {
        console.error(`mock: no fixture for ${request.method} ${url.pathname}${url.search}`);
        return HttpResponse.error();
      }
      if (opts?.delayMs) await delay(opts.delayMs);
      return new HttpResponse(JSON.stringify(fx.body), {
        status: fx.status,
        headers: { "Content-Type": fx.content_type },
      });
    }),
  ];
}

const reasons = ["reasons.json"];
const recorded = (prefix: string) =>
  Object.keys(files)
    .map((p) => p.slice("./fixtures/".length))
    .filter((n) => n.startsWith(prefix));
// The recorded gate chain of every other path of analysis 1.
const recordedDetails = recorded("detail-1-rec-");
// The paths the Map asks for in analyses 1 and 3.
const map1 = recorded("map-1-rec-");
const map3 = recorded("map-3-rec-");
// Analysis 1 with its path list and path details: the baseline several scenarios start from.
const baseline = [
  ...reasons,
  "analysis-1.json",
  "paths-1.json",
  "paths-1-page.json",
  "detail-1-allow.json",
  "detail-1-deny.json",
  "detail-1-rules.json",
  "detail-1-unknown.json",
  "detail-1-path-not-found.json",
  "detail-1-endpoint-not-found.json",
  ...recordedDetails,
];
const analysis3 = ["analysis-3.json", "paths-3.json", "paths-3-page.json", "detail-3-unknown.json"];

// Registered sources, per environment.
const clusterSources = "sources-cluster-namespaces.json";
const connectedSources = "sources-cluster-namespaces-connected.json";
const otherSources = ["sources-expectations.json", "sources-kinds.json"];

// Filtered path lists of analysis 1 that the Paths page can ask for.
const filtered = [
  "paths-1-no-match.json",
  "paths-1-endpoint-not-found.json",
  "paths-1-mailer-db-allow.json",
  "paths-1-mailer-db.json",
  "paths-1-link-local-db.json",
  "paths-1-endpoint-db.json",
  "paths-1-reader-internet.json",
];
const defaultAnalyses = [
  "environments.json",
  ...baseline,
  "analysis-2.json",
  "paths-2.json",
  "paths-2-page.json",
  ...analysis3,
  ...filtered,
  ...map1,
  ...map3,
];
// The default set with the given answer for the sources of cluster-namespaces.
const defaultWith = (sources: string) => [...defaultAnalyses, sources, ...otherSources];
const defaultFixtures = defaultWith(clusterSources);
const threeAnalyses = [...reasons, "analysis-1.json", "analysis-2.json", "analysis-3.json"];
const pathPages = ["paths-1-page.json", "paths-2-page.json", "paths-3-page.json"];
const mixed = [
  "environments-mixed.json",
  ...threeAnalyses,
  clusterSources,
  ...otherSources,
  "sources-np-invalid.json",
  "sources-svc-mapping.json",
  ...pathPages,
  "paths-1-source-db.json",
  "paths-3-source-db-not-found.json",
  "detail-1-deny.json",
  "detail-3-endpoint-not-found.json",
];
// The workloads environment: 280 paths in two pages.
// The default set with the detail of external-private to db answered by another fixture.
const defaultWithDeny = (detail: string) => defaultFixtures.map((n) => (n === "detail-1-deny.json" ? detail : n));
const manyPaths = [
  "environments-workloads.json",
  ...reasons,
  "analysis-24.json",
  "paths-24-page-1.json",
  "sources-workloads.json",
];
// One environment, cluster-namespaces, with no analysis yet.
const unanalyzed = (sources: string) => ["environments-no-analysis.json", sources];

// The demo answers every filter of analyses 1 to 3 by computing it from the complete recorded list, so it
// holds no other recorded path list or map answer. Path details come from the fixtures.
const demoLists = Object.fromEntries(
  ["1", "2", "3"].map((id) => [
    id,
    {
      items: (fixture(`paths-${id}.json`).body as { items: never[] }).items,
      endpoints: (fixture(`analysis-${id}.json`).body as { endpoints: never[] }).endpoints,
    },
  ]),
);
// The gate chains of the other paths of analyses 2 and 3 are recorded for the demo only.
const demoFixtures = [
  ...defaultFixtures.filter((n) => !n.startsWith("paths-") && !n.startsWith("map-")),
  "detail-3-rollout.json",
  ...recorded("detail-2-rec-"),
  ...recorded("detail-3-rec-"),
];

export const scenarios:Record<string, RequestHandler[]> = {
  default: handlersFor(defaultFixtures),
  demo: [computedPathLists(demoLists), ...handlersFor(demoFixtures)],
  mixed: handlersFor(mixed),
  waiting: handlersFor(mixed),
  "row-missing": handlersFor([
    "environments.json",
    ...reasons,
    "analysis-1.json",
    "analysis-2a-error.json",
    "analysis-3.json",
    clusterSources,
    ...otherSources,
  ]),
  // A newer analysis of cluster-namespaces becomes its baseline 8 s after the first request.
  "new-analysis": handlersFor(
    [
      ...defaultFixtures.filter((n) => n !== "environments.json"),
      "environments.json",
      "environments-new-analysis.json",
      "analysis-4.json",
      "paths-4-page.json",
      "detail-4-deny.json",
    ],
    { swap: { from: "environments.json", to: "environments-new-analysis.json", afterMs: 8000 } },
  ),
  "list-error": handlersFor(["environments-error.json"]),
  "no-paths": handlersFor(["environments-partial.json", ...reasons, "analysis-3-no-paths.json", "sources-kinds.json"]),
  "long-name": handlersFor([
    "environments-long-name.json",
    ...reasons,
    "analysis-5.json",
    "paths-5-page.json",
    "analysis-2.json",
    "analysis-3.json",
    "sources-long-name.json",
    ...otherSources,
  ]),
  slow: handlersFor(defaultFixtures, { delayMs: 2000 }),
  empty: handlersFor(["environments-empty.json", ...reasons]),
  "no-analysis": handlersFor([...unanalyzed("sources-cluster-namespaces-connecting.json"), ...reasons]),
  "first-failed": handlersFor([
    "environments-first-failed.json",
    ...reasons,
    "analysis-1-failed.json",
    "paths-1-failed.json",
    "sources-cluster-namespaces-access-error.json",
  ]),
  "failed-attempt": handlersFor([
    "environments-failed-attempt.json",
    ...baseline,
    "analysis-25-failed.json",
    "paths-25-failed.json",
    "sources-cluster-namespaces-read-error.json",
  ]),
  partial: handlersFor([
    "environments-partial.json",
    ...reasons,
    ...analysis3,
    "detail-3-rollout.json",
    "sources-kinds.json",
    ...map3,
  ]),
  "no-workloads": handlersFor([
    "environments.json",
    ...reasons,
    "analysis-1-no-workloads.json",
    "analysis-2.json",
    "analysis-3.json",
    connectedSources,
    ...otherSources,
  ]),
  // data/store was never read, so the analysis has no workload: the problem explains it.
  "no-workloads-unread": handlersFor([
    "environments-no-workloads-unread.json",
    ...reasons,
    "analysis-28-no-workloads-unread.json",
    "sources-cluster-namespaces-access-error.json",
  ]),
  "unknown-values": handlersFor([
    "environments-unknown-values.json",
    ...reasons,
    "analysis-29-unknown-values.json",
    "paths-29-unknown-values.json",
    "detail-29-unknown-values.json",
    connectedSources,
  ]),
  "no-applications": handlersFor([...unanalyzed("sources-cluster-namespaces-empty.json"), ...reasons]),
  "sources-error": handlersFor(defaultWith("sources-cluster-namespaces-error.json")),
  "sources-access-error": handlersFor([...unanalyzed("sources-cluster-namespaces-access-error.json"), ...reasons]),
  "sources-read-error": handlersFor([...unanalyzed("sources-cluster-namespaces-read-error.json"), ...reasons]),
  analyzing: handlersFor([...unanalyzed(connectedSources), ...reasons]),
  "register-done": handlersFor(defaultWith(connectedSources)),
  "register-partial": handlersFor([
    "environments-partial.json",
    "sources-kinds-connected.json",
    "analysis-3.json",
    ...reasons,
  ]),
  "register-failed": handlersFor([
    "environments-first-failed.json",
    connectedSources,
    "analysis-1-failed.json",
    "paths-1-failed.json",
    ...reasons,
  ]),
  "very-slow": handlersFor(defaultFixtures, { delayMs: 12_000 }),
  "paths-many": handlersFor([...manyPaths, "paths-24-page-2.json", "map-24-default.json"]),
  // Analysis 24 with more paths than the map loads.
  "map-too-large": handlersFor([
    ...manyPaths.filter((n) => n !== "analysis-24.json"),
    "analysis-24-large.json",
    "paths-24-page-2.json",
  ]),
  // The map paths of namespace data answer 500; map-1-rec-02 is the recorded answer to the same request.
  "map-error": handlersFor([...defaultFixtures.filter((n) => n !== "map-1-rec-02.json"), "map-1-error.json"]),
  "paths-next-error": handlersFor([...manyPaths, "paths-24-page-2-error.json"]),
  "paths-error": handlersFor([...defaultFixtures.filter((n) => n !== "paths-1-page.json"), "paths-1-page-error.json"]),
  "paths-bad-request": handlersFor([...defaultFixtures, "paths-1-ports-bad-request.json"]),
  // cluster-namespaces is removed 8 s after the first request.
  "environment-removed": handlersFor([...defaultFixtures, "environments-removed.json"], {
    swap: { from: "environments.json", to: "environments-removed.json", afterMs: 8000 },
  }),
  placement: handlersFor([
    "environments-np-ipblock-masked.json",
    ...reasons,
    "analysis-13.json",
    "paths-13-page.json",
    "detail-13-placement.json",
    "sources-np-ipblock-masked.json",
  ]),
  "hidden-endpoint": handlersFor([
    "environments.json",
    ...reasons,
    "analysis-1-hidden-endpoint.json",
    "paths-1-page.json",
    "detail-1-deny.json",
    clusterSources,
  ]),
  "enforcement-unknown": handlersFor([
    "environments-demo-noprofile.json",
    ...reasons,
    "analysis-30-noprofile.json",
    "paths-30-payments.json",
    "paths-30-payments-unknown.json",
    "paths-30-all.json",
    "detail-30-unknown.json",
    "sources-demo-noprofile.json",
  ]),
  "deny-undetermined": handlersFor(defaultWithDeny("detail-1-deny-undetermined.json")),
  "many-policies": handlersFor(defaultWithDeny("detail-1-deny-many-policies.json")),
  "explain-unavailable": handlersFor(defaultWithDeny("detail-1-deny-explain-unavailable.json")),
  "explain-timeout": handlersFor(defaultWithDeny("detail-1-deny-explain-timeout.json")),
  "detail-error": handlersFor(defaultWithDeny("detail-1-deny-detail-error.json")),
  "svc-mapping": handlersFor([
    "environments-svc-mapping.json",
    ...reasons,
    "analysis-23.json",
    "paths-23-page.json",
    "detail-23-nginx.json",
    "detail-23-my-app.json",
    "sources-svc-mapping.json",
  ]),
  "input-problem": handlersFor([
    "environments-np-invalid.json",
    ...reasons,
    "analysis-12.json",
    "paths-12-page.json",
    "detail-12-client.json",
    "sources-np-invalid.json",
  ]),
  unreachable: [http.all("/api/*", () => HttpResponse.error())],
};
