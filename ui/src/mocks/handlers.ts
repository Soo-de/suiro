import { delay, http, HttpResponse, type RequestHandler } from "msw";

type Fixture = {
  request: { method: string; url: string };
  status: number;
  content_type: string;
  body: unknown;
};

const files = import.meta.glob<Fixture>("./fixtures/!(index).json", { eager: true, import: "default" });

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
// Analysis 1 with its path list and path details: the baseline several scenarios start from.
const baseline = [
  ...reasons,
  "analysis-1.json",
  "paths-1.json",
  "detail-1-allow.json",
  "detail-1-deny.json",
  "detail-1-rules.json",
  "detail-1-unknown.json",
];
const analysis3 = ["analysis-3.json", "paths-3.json", "detail-3-unknown.json"];

// Registered sources, per environment.
const clusterSources = "sources-cluster-namespaces.json";
const connectedSources = "sources-cluster-namespaces-connected.json";
const otherSources = ["sources-expectations.json", "sources-kinds.json"];

const defaultAnalyses = ["environments.json", ...baseline, "analysis-2.json", "paths-2.json", ...analysis3];
// The default set with the given answer for the sources of cluster-namespaces.
const defaultWith = (sources: string) => [...defaultAnalyses, sources, ...otherSources];
const defaultFixtures = defaultWith(clusterSources);
const threeAnalyses = [...reasons, "analysis-1.json", "analysis-2.json", "analysis-3.json"];
const mixed = [
  "environments-mixed.json",
  ...threeAnalyses,
  clusterSources,
  ...otherSources,
  "sources-np-invalid.json",
  "sources-svc-mapping.json",
];
// One environment, cluster-namespaces, with no analysis yet.
const unanalyzed = (sources: string) => ["environments-no-analysis.json", sources];

export const scenarios: Record<string, RequestHandler[]> = {
  default: handlersFor(defaultFixtures),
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
    ],
    { swap: { from: "environments.json", to: "environments-new-analysis.json", afterMs: 8000 } },
  ),
  "list-error": handlersFor(["environments-error.json"]),
  "no-paths": handlersFor(["environments-partial.json", ...reasons, "analysis-3-no-paths.json", "sources-kinds.json"]),
  "long-name": handlersFor([
    "environments-long-name.json",
    ...reasons,
    "analysis-5.json",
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
  partial: handlersFor(["environments-partial.json", ...reasons, ...analysis3, "sources-kinds.json"]),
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
  unreachable: [http.all("/api/*", () => HttpResponse.error())],
};
