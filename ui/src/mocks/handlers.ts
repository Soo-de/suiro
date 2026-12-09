import { http, HttpResponse, type RequestHandler } from "msw";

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
function handlersFor(names: string[]): RequestHandler[] {
  const fxs = names.map(fixture);
  return [
    http.all("/api/*", ({ request }) => {
      const url = new URL(request.url);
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
      return new HttpResponse(JSON.stringify(fx.body), {
        status: fx.status,
        headers: { "Content-Type": fx.content_type },
      });
    }),
  ];
}

const detail1 = ["detail-1-allow.json", "detail-1-deny.json", "detail-1-rules.json", "detail-1-unknown.json"];

export const scenarios: Record<string, RequestHandler[]> = {
  default: handlersFor([
    "environments.json",
    "reasons.json",
    "analysis-1.json",
    "paths-1.json",
    ...detail1,
    "analysis-2.json",
    "paths-2.json",
    "analysis-3.json",
    "paths-3.json",
    "detail-3-unknown.json",
  ]),
  empty: handlersFor(["environments-empty.json", "reasons.json"]),
  "no-analysis": handlersFor(["environments-no-analysis.json", "reasons.json"]),
  "first-failed": handlersFor(["environments-first-failed.json", "reasons.json", "analysis-1-failed.json", "paths-1-failed.json"]),
  "failed-attempt": handlersFor([
    "environments-failed-attempt.json",
    "reasons.json",
    "analysis-1.json",
    "paths-1.json",
    ...detail1,
    "analysis-25-failed.json",
    "paths-25-failed.json",
  ]),
  partial: handlersFor(["environments-partial.json", "reasons.json", "analysis-3.json", "paths-3.json", "detail-3-unknown.json"]),
  unreachable: [http.all("/api/*", () => HttpResponse.error())],
};
