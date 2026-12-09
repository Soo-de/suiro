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

function matches(fx: Fixture, url: URL): boolean {
  const want = new URL(fx.request.url, "http://mock");
  return [...want.searchParams].every(([k, v]) => url.searchParams.getAll(k).includes(v));
}

// One handler per path: the fixture whose recorded query is contained in the request wins; a request that
// matches none gets the path's first fixture.
function handlersFor(names: string[]): RequestHandler[] {
  const byPath = new Map<string, Fixture[]>();
  for (const name of names) {
    const fx = fixture(name);
    const path = new URL(fx.request.url, "http://mock").pathname;
    byPath.set(path, [...(byPath.get(path) ?? []), fx]);
  }
  return [...byPath].map(([path, fxs]) =>
    http.get(path, ({ request }) => {
      const url = new URL(request.url);
      const fx = fxs.find((f) => matches(f, url)) ?? fxs[0]!;
      return new HttpResponse(JSON.stringify(fx.body), {
        status: fx.status,
        headers: { "Content-Type": fx.content_type },
      });
    }),
  );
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
