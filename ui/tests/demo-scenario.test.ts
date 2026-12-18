import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { apiGet } from "../src/api/client";
import type { QueryValue } from "../src/api/client";
import { scenarios } from "../src/mocks/handlers";
import { scenarioName } from "../src/mocks/scenario-name";

type Fx = { request: { method: string; url: string }; status: number; body: any; changes?: string }; // eslint-disable-line @typescript-eslint/no-explicit-any
type Port = { protocol: string; from: number; to: number };
type Item = { key: { source: string; destination: string; ports: Port }; verdict: string };
type Query = Record<string, string[]>;

const fixtures = import.meta.glob<Fx>(["../src/mocks/fixtures/*.json", "!../src/mocks/fixtures/index.json"], {
  eager: true,
  import: "default",
});
const byName = (name: string): Fx => fixtures[`../src/mocks/fixtures/${name}`]!;
const all = Object.values(fixtures);

const lists: Record<number, Item[]> = {};
const namespaceOf: Record<number, Map<string, string>> = {};
const endpointKeys: Record<number, Set<string>> = {};
for (const id of [1, 2, 3]) {
  lists[id] = byName(`paths-${id}.json`).body.items;
  const eps: { key: string; namespace?: string }[] = byName(`analysis-${id}.json`).body.endpoints;
  endpointKeys[id] = new Set(eps.map((e) => e.key));
  namespaceOf[id] = new Map(eps.filter((e) => e.namespace).map((e) => [e.key, e.namespace!]));
}

const server = setupServer(...scenarios.demo!);
beforeAll(() => server.listen());
afterEach(() => vi.restoreAllMocks());
afterAll(() => server.close());

function parse(url: string): { path: string; query: Query } {
  const u = new URL(url, "http://x");
  const query: Query = {};
  u.searchParams.forEach((v, k) => (query[k] ??= []).push(v));
  return { path: u.pathname, query };
}

function toQuery(q: Query): Record<string, QueryValue> {
  const out: Record<string, QueryValue> = {};
  for (const [k, v] of Object.entries(q)) out[k] = v.length === 1 && !["namespace", "sourceNamespace", "destinationNamespace", "verdict"].includes(k) ? v[0] : v;
  return out;
}

async function rejection(p: Promise<unknown>): Promise<unknown> {
  try {
    await p;
  } catch (e) {
    return e;
  }
  throw new Error("expected rejection");
}

// The server's rules from openapi.yaml listPaths, applied to the complete recorded list.
function expected(id: number, q: Query): Item[] {
  const ns = namespaceOf[id]!;
  const one = (k: string) => q[k]?.[0];
  const ports = one("ports")?.match(/^(tcp|udp)\/(\d+)(?:-(\d+))?$/);
  return lists[id]!.filter(({ key, verdict }) => {
    const s = ns.get(key.source);
    const d = ns.get(key.destination);
    if (q.namespace && !((s && q.namespace.includes(s)) || (d && q.namespace.includes(d)))) return false;
    if (q.sourceNamespace && !(s && q.sourceNamespace.includes(s))) return false;
    if (q.destinationNamespace && !(d && q.destinationNamespace.includes(d))) return false;
    if (q.endpoint && key.source !== one("endpoint") && key.destination !== one("endpoint")) return false;
    if (q.source && key.source !== one("source")) return false;
    if (q.destination && key.destination !== one("destination")) return false;
    if (ports) {
      const from = Number(ports[2]);
      const to = ports[3] === undefined ? from : Number(ports[3]);
      if (key.ports.protocol !== ports[1] || key.ports.to < from || key.ports.from > to) return false;
    }
    if (q.verdict && !q.verdict.includes(verdict)) return false;
    return true;
  });
}

const get = (id: number, q: Query) => apiGet(`/api/v1/analyses/${id}/paths`, toQuery(q));
const portsOf = (items: Item[]) => items.map((i) => `${i.key.ports.protocol}/${i.key.ports.from}-${i.key.ports.to}`);

// Recorded 200 lists and maps of analyses 1 to 3, minus the ones whose items were edited by hand.
const recordedLists = all.filter(
  (f) =>
    f.status === 200 &&
    /^\/api\/v1\/analyses\/[123]\/paths\?/.test(f.request.url) &&
    (f.changes === undefined || /^URL limit \d+ to \d+\.$/.test(f.changes)),
);

describe("demo: recorded path lists are reproduced from the complete lists", () => {
  it("has recorded lists to compare against", () => {
    expect(recordedLists.length).toBeGreaterThan(50);
  });

  it.each(recordedLists.map((f) => [f.request.url, f] as const))("answers %s as recorded", async (_url, fx) => {
    const { path, query } = parse(fx.request.url);
    expect(await apiGet(path, toQuery(query))).toEqual(fx.body);
  });
});

describe("demo: filters of listPaths", () => {
  it("answers one namespace of every analysis", async () => {
    const q = { namespace: ["payments"] };
    const body = (await get(2, q)) as { items: Item[]; next?: string };
    expect(body.items).toEqual(expected(2, q));
    expect(body.items.length).toBeGreaterThan(0);
    expect(body).not.toHaveProperty("next");
    expect(await get(3, { namespace: ["rollouts"] })).toEqual({ items: expected(3, { namespace: ["rollouts"] }) });
  });

  it("answers two namespaces as the union of their paths", async () => {
    const q = { namespace: ["data", "sandbox"] };
    const body = (await get(1, q)) as { items: Item[] };
    expect(body.items).toEqual(expected(1, q));
    expect(body.items.length).toBeGreaterThan(expected(1, { namespace: ["data"] }).length);
  });

  it("answers source and destination namespace together", async () => {
    const q = { sourceNamespace: ["marketing"], destinationNamespace: ["data"] };
    const body = (await get(1, q)) as { items: Item[] };
    expect(body.items).toEqual(expected(1, q));
    expect(body.items.length).toBeGreaterThan(0);
    for (const i of body.items) {
      expect(namespaceOf[1]!.get(i.key.source)).toBe("marketing");
      expect(namespaceOf[1]!.get(i.key.destination)).toBe("data");
    }
  });

  it("answers two verdicts, in canonical order", async () => {
    const q = { namespace: ["analytics", "data", "marketing", "sandbox"], verdict: ["deny", "unknown"] };
    const body = (await get(1, q)) as { items: Item[] };
    expect(body.items).toEqual(expected(1, q));
    expect(body.items).toHaveLength(8);
    expect(new Set(body.items.map((i) => i.verdict))).toEqual(new Set(["deny", "unknown"]));
  });

  it("answers an endpoint and an exact source with a destination", async () => {
    const db = "k8s:apps/Deployment/data/db";
    const mailer = "k8s:apps/Deployment/marketing/mailer";
    expect(await get(1, { endpoint: [db] })).toEqual({ items: expected(1, { endpoint: [db] }) });
    const q = { source: [mailer], destination: [db], verdict: ["allow"] };
    expect(await get(1, q)).toEqual({ items: expected(1, q) });
  });

  describe("ports overlap at both edges", () => {
    const ns = { namespace: ["payments"], source: ["k8s:apps/Deployment/payments/web"], destination: ["k8s:apps/Deployment/payments/api"] };
    const tcp = async (ports: string) => portsOf(((await get(2, { ...ns, ports: [ports] })) as { items: Item[] }).items);

    it("tcp/8079 reaches the 0-8079 row and not the 8080 row", async () => {
      expect((await tcp("tcp/8079")).sort()).toEqual(["tcp/0-8079"]);
    });
    it("tcp/8080 reaches the 8080 row only", async () => {
      expect(await tcp("tcp/8080")).toEqual(["tcp/8080-8080"]);
    });
    it("tcp/8081 reaches the 8081-65535 row", async () => {
      expect(await tcp("tcp/8081")).toEqual(["tcp/8081-65535"]);
    });
    it("tcp/8079-8080 overlaps the first two rows", async () => {
      expect(await tcp("tcp/8079-8080")).toEqual(["tcp/0-8079", "tcp/8080-8080"]);
    });
    it("udp never matches a tcp row", async () => {
      expect(await tcp("udp/8080")).toEqual(["udp/0-65535"]);
    });
    it("matches the reference at every edge", async () => {
      for (const p of ["tcp/0", "tcp/65535", "tcp/8079-8081", "udp/53", "tcp/30000-32767"]) {
        const q = { ...ns, ports: [p] };
        expect(await get(2, q)).toEqual({ items: expected(2, q) });
      }
    });
  });

  it("answers an empty result with no items", async () => {
    const q = { namespace: ["analytics", "data", "marketing", "sandbox"], ports: ["tcp/9999"], verdict: ["placement"] };
    expect(await get(1, q)).toEqual({ items: [] });
  });

  it("keeps every field of the items", async () => {
    const body = (await get(2, { namespace: ["payments"] })) as { items: Item[] };
    expect(body.items).toEqual(lists[2]);
  });

  it("answers limit at its edges when the answer fits", async () => {
    const n = expected(2, { namespace: ["payments"] }).length;
    const body = (await get(2, { namespace: ["payments"], limit: [String(n)] })) as { items: Item[]; next?: string };
    expect(body.items).toHaveLength(n);
    expect(body).not.toHaveProperty("next");
  });
});

describe("demo: queries it does not answer fail like every scenario", () => {
  const fail = async (id: number, q: Query) => {
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    expect(await rejection(get(id, q))).toEqual({ kind: "unreachable" });
    expect(spy).toHaveBeenCalled();
  };
  const ns = ["payments"];

  it("an unknown parameter", () => fail(2, { namespace: ns, color: ["red"] }));
  it("no scope", () => fail(2, {}));
  it("verdict and ports alone are not a scope", async () => {
    await fail(2, { verdict: ["deny"] });
    await fail(2, { ports: ["tcp/80"] });
  });
  it("an invalid verdict", () => fail(2, { namespace: ns, verdict: ["maybe"] }));
  it("an invalid ports value", async () => {
    await fail(2, { namespace: ns, ports: ["tcp"] });
    await fail(2, { namespace: ns, ports: ["icmp/1"] });
    await fail(2, { namespace: ns, ports: ["tcp/9-1"] });
    await fail(2, { namespace: ns, ports: ["tcp/70000"] });
    await fail(2, { namespace: ns, ports: ["tcp/80-80"] });
  });
  it("an empty value", async () => {
    await fail(2, { namespace: [""] });
    await fail(2, { namespace: ns, endpoint: [""] });
    await fail(2, { endpoint: [""] });
  });
  it("an invalid limit", async () => {
    await fail(2, { namespace: ns, limit: ["0"] });
    await fail(2, { namespace: ns, limit: ["1001"] });
    await fail(2, { namespace: ns, limit: ["abc"] });
  });
  it("an unknown endpoint key", async () => {
    await fail(2, { endpoint: ["k8s:apps/Deployment/nowhere/none"] });
    await fail(2, { source: ["k8s:apps/Deployment/nowhere/none"] });
    await fail(2, { namespace: ns, destination: ["k8s:apps/Deployment/nowhere/none"] });
  });
  it("the recorded 404 query of analysis 1", () =>
    fail(1, { limit: ["200"], source: ["k8s:apps/Deployment/shop/wbe"] }));
  it("an endpoint key of another analysis", () => {
    expect(endpointKeys[2]!.has("k8s:apps/Deployment/data/db")).toBe(false);
    return fail(2, { endpoint: ["k8s:apps/Deployment/data/db"] });
  });
  it("a cursor", () => fail(2, { namespace: ns, cursor: ["abc"] }));
  it("more matches than limit", async () => {
    const n = expected(2, { namespace: ns }).length;
    await fail(2, { namespace: ns, limit: [String(n - 1)] });
    await fail(1, { namespace: ["data"], limit: ["1"] });
  });
  it("an analysis the demo does not hold", () => fail(4, { namespace: ns }));
  it("a repeated parameter that is given once", () => fail(2, { namespace: ns, endpoint: ["internet", "link-local"] }));
});

describe("demo: path detail", () => {
  const cases = [1, 2, 3].flatMap((id) => lists[id]!.map((item) => [id, item] as const));

  it("covers every path of the three lists", () => {
    expect(cases).toHaveLength(lists[1]!.length + lists[2]!.length + lists[3]!.length);
  });

  it.each(cases.map(([id, item]) => [`${id} ${item.key.source} > ${item.key.destination} ${portsOf([item])[0]}`, id, item] as const))(
    "answers the detail of %s",
    async (_label, id, item) => {
      const { protocol, from, to } = item.key.ports;
      const body = (await apiGet(`/api/v1/analyses/${id}/paths/detail`, {
        source: item.key.source,
        destination: item.key.destination,
        ports: from === to ? `${protocol}/${from}` : `${protocol}/${from}-${to}`,
      })) as { key: unknown; verdict: string; classes: unknown[] };
      expect(body.key).toEqual(item.key);
      expect(body.verdict).toBe(item.verdict);
      expect(Array.isArray(body.classes)).toBe(true);
    },
  );

  it("answers the recorded details of analyses 1 to 3 as recorded", async () => {
    const recorded = all.filter(
      (f) => f.status === 200 && /^\/api\/v1\/analyses\/[123]\/paths\/detail\?/.test(f.request.url) && f.changes === undefined,
    );
    expect(recorded.length).toBeGreaterThan(10);
    for (const fx of recorded) {
      const { path, query } = parse(fx.request.url);
      expect(await apiGet(path, toQuery(query))).toEqual(fx.body);
    }
  });

  it("refuses the detail of a path that is not in the list", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const e = await rejection(
      apiGet("/api/v1/analyses/2/paths/detail", { source: "internet", destination: "internet", ports: "tcp/1-2" }),
    );
    expect(e).toEqual({ kind: "unreachable" });
  });
});

describe("scenarioName", () => {
  const table: [string, string, string | undefined, string][] = [
    ["the query wins over the build", "?scenario=demo", "default", "demo"],
    ["the query wins over an empty build value", "?scenario=failed", "", "failed"],
    ["the query among others", "?a=1&scenario=demo&b=2", undefined, "demo"],
    ["the build value without a query", "", "demo", "demo"],
    ["the build value when the query has no scenario", "?x=1", "demo", "demo"],
    ["default when nothing is given", "", undefined, "default"],
    ["default for an empty build value", "", "", "default"],
    ["default for an empty build value and an unrelated query", "?x=1", "", "default"],
  ];
  it.each(table)("%s", (_label, search, configured, want) => {
    expect(scenarioName(search, configured)).toBe(want);
  });
});
