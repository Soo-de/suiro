import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import index from "../src/mocks/fixtures/index.json";
import { scenarios } from "../src/mocks/handlers";

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Json = any;
type Fx = {
  request: { method: string; url: string };
  status: number;
  content_type: string;
  body: Json;
  derived_from?: string;
  changes?: unknown;
};

const files = import.meta.glob<Fx>("../src/mocks/fixtures/!(index).json", { eager: true, import: "default" });

function fx(name: string): Fx {
  const f = files[`../src/mocks/fixtures/${name}.json`];
  if (!f) throw new Error("no fixture " + name);
  return f;
}

const LONG = "payments-platform-production-eu-west-1-blue-green";
const sourcesUrl = (env: string) => `/api/v1/environments/${env}/sources`;
const items = (name: string): Json[] => fx(name).body.items;
const item = (name: string, id: string): Json => {
  const found = items(name).find((i) => i.id === id);
  if (!found) throw new Error(`no item ${id} in ${name}`);
  return found;
};
/** The registration fields, which no derived state may touch. */
const registration = (i: Json) => {
  const rest = { ...i };
  for (const k of ["state", "reason", "message", "revision", "readAt"]) delete rest[k];
  return rest;
};

const RECORDED = ["cluster-namespaces", "expectations", "kinds", "np-invalid", "svc-mapping"];
const DERIVED = [
  "sources-cluster-namespaces-connected",
  "sources-cluster-namespaces-connecting",
  "sources-cluster-namespaces-access-error",
  "sources-cluster-namespaces-read-error",
  "sources-cluster-namespaces-empty",
  "sources-cluster-namespaces-error",
  "sources-kinds-connected",
  "sources-long-name",
  "analysis-1-no-workloads",
  "analysis-28-no-workloads-unread",
  "environments-no-workloads-unread",
  "analysis-29-unknown-values",
  "environments-unknown-values",
];

describe("sources fixtures", () => {
  it.each([...RECORDED.map((e) => `sources-${e}`), "sources-not-found", ...DERIVED])(
    "%s is listed in the index with a state line",
    (name) => {
      fx(name);
      const entry = (index as { file: string; state: string }[]).find((i) => i.file === `${name}.json`);
      expect(entry?.state.trim()).toBeTruthy();
    },
  );

  it.each(DERIVED)("%s says how it was derived", (name) => {
    expect(fx(name).derived_from?.trim()).toBeTruthy();
    expect(JSON.stringify(fx(name).changes ?? "").length).toBeGreaterThan(2);
  });

  it.each(RECORDED)("sources-%s is the recorded answer, unchanged", (env) => {
    const f = fx(`sources-${env}`);
    expect(f.request).toMatchObject({ method: "GET", url: sourcesUrl(env) });
    expect(f.status).toBe(200);
    expect(f).not.toHaveProperty("changes");
    expect(f.body.items.length).toBeGreaterThan(0);
    // Bundle mode sends none of these.
    for (const i of f.body.items) {
      expect(i).not.toHaveProperty("state");
      expect(i).not.toHaveProperty("revision");
      expect(i).not.toHaveProperty("readAt");
    }
  });

  it("sources-not-found is the recorded 404", () => {
    const f = fx("sources-not-found");
    expect(f.request.url).toBe(sourcesUrl("qa-old"));
    expect(f.status).toBe(404);
    expect(f.content_type).toBe("application/problem+json");
    expect(f.body.code).toBe("environment-not-found");
    expect(f).not.toHaveProperty("changes");
  });

  it.each([
    "sources-cluster-namespaces-connected",
    "sources-cluster-namespaces-connecting",
    "sources-cluster-namespaces-access-error",
    "sources-cluster-namespaces-read-error",
  ])("%s keeps the recorded applications", (name) => {
    expect(fx(name).request.url).toBe(sourcesUrl("cluster-namespaces"));
    expect(fx(name).status).toBe(200);
    expect(fx(name).derived_from).toContain("136-sources-cluster-namespaces");
    const recorded = items("sources-cluster-namespaces").map(registration);
    const got = items(name).map(registration);
    if (name.endsWith("read-error")) {
      expect(got).toEqual(recorded.map((i) => (i.id === "cluster-namespaces/data/store" ? { ...i, targetRevision: "release" } : i)));
    } else {
      expect(got).toEqual(recorded);
    }
  });

  it.each([
    ["sources-cluster-namespaces-connected", "analysis-1"],
    ["sources-kinds-connected", "analysis-3"],
  ])("%s has every item connected, read before %s", (name, analysis) => {
    const createdAt = Date.parse(fx(analysis).body.createdAt);
    expect(items(name).length).toBeGreaterThan(0);
    for (const i of items(name)) {
      expect(i.state).toBe("connected");
      expect(i.revision).toMatch(/^[0-9a-f]{40}$/);
      expect(Date.parse(i.readAt)).toBeLessThanOrEqual(createdAt);
      expect(i).not.toHaveProperty("reason");
      expect(i).not.toHaveProperty("message");
    }
  });

  it("sources-kinds-connected keeps the recorded applications of kinds", () => {
    expect(fx("sources-kinds-connected").request.url).toBe(sourcesUrl("kinds"));
    expect(fx("sources-kinds-connected").derived_from).toContain("sources-kinds");
    expect(items("sources-kinds-connected").map(registration)).toEqual(items("sources-kinds").map(registration));
  });

  it("-connecting has every item connecting and no read", () => {
    const all = items("sources-cluster-namespaces-connecting");
    expect(all.length).toBeGreaterThan(0);
    for (const i of all) {
      expect(i.state).toBe("connecting");
      for (const k of ["revision", "readAt", "reason", "message"]) expect(i).not.toHaveProperty(k);
    }
  });

  it("-access-error fails data/store and leaves the others connected", () => {
    const name = "sources-cluster-namespaces-access-error";
    const bad = item(name, "cluster-namespaces/data/store");
    expect(bad).toMatchObject({
      state: "access-error",
      reason: "access-denied",
      message: "gitcollector: GitHub denied access to the repository",
    });
    expect(bad).not.toHaveProperty("revision");
    expect(bad).not.toHaveProperty("readAt");
    for (const i of items(name).filter((x) => x.id !== "cluster-namespaces/data/store")) {
      expect(i).toEqual(item("sources-cluster-namespaces-connected", i.id));
    }
  });

  it("-read-error fails data/store, keeps its earlier read and leaves the others connected", () => {
    const name = "sources-cluster-namespaces-read-error";
    const bad = item(name, "cluster-namespaces/data/store");
    const before = item("sources-cluster-namespaces-connected", "cluster-namespaces/data/store");
    expect(bad).toMatchObject({
      state: "read-error",
      message: 'gitcollector: target revision not found: "release"',
      targetRevision: "release",
      revision: before.revision,
      readAt: before.readAt,
    });
    expect(bad).not.toHaveProperty("reason");
    for (const i of items(name).filter((x) => x.id !== "cluster-namespaces/data/store")) {
      expect(i).toEqual(item("sources-cluster-namespaces-connected", i.id));
    }
  });

  it("-empty has no applications", () => {
    const f = fx("sources-cluster-namespaces-empty");
    expect(f.request.url).toBe(sourcesUrl("cluster-namespaces"));
    expect(f.status).toBe(200);
    expect(f.body).toEqual({ items: [] });
  });

  it("-error is a 500 internal-error", () => {
    const f = fx("sources-cluster-namespaces-error");
    expect(f.request.url).toBe(sourcesUrl("cluster-namespaces"));
    expect(f.status).toBe(500);
    expect(f.content_type).toBe("application/problem+json");
    expect(f.body).toEqual(fx("environments-error").body);
    expect(f.body.code).toBe("internal-error");
  });

  it("sources-long-name is -connected under the long name", () => {
    const f = fx("sources-long-name");
    expect(f.request.url).toBe(sourcesUrl(LONG));
    expect(f.status).toBe(200);
    const connected = items("sources-cluster-namespaces-connected");
    expect(f.body).toEqual({ items: connected.map((i) => ({ ...i, id: i.id.replace("cluster-namespaces/", `${LONG}/`) })) });
  });

  it("analysis-1-no-workloads is analysis-1 without workloads and edges", () => {
    const f = fx("analysis-1-no-workloads");
    const base = fx("analysis-1");
    expect(f.request.url).toBe(base.request.url);
    expect(f.status).toBe(200);
    const endpoints = (base.body.endpoints as Json[]).filter((e) => e.kind !== "workload");
    expect(endpoints.length).toBeGreaterThan(0);
    expect(f.body).toEqual({ ...base.body, endpoints, edges: [] });
  });
});

const recordedFive = RECORDED.map((e) => `sources-${e}`);
const recordedThree = ["sources-cluster-namespaces", "sources-expectations", "sources-kinds"];
const defaultAnswers = ["environments", "analysis-1", "analysis-2", "analysis-3"];

// scenario -> the fixtures it must answer with, each at its own URL
const answers: [string, string[]][] = [
  ["default", [...defaultAnswers, ...recordedThree]],
  ["row-missing", recordedThree],
  ["slow", recordedThree],
  ["no-analysis", ["environments-no-analysis", "sources-cluster-namespaces-connecting"]],
  ["first-failed", ["environments-first-failed", "sources-cluster-namespaces-access-error"]],
  ["failed-attempt", ["environments-failed-attempt", "sources-cluster-namespaces-read-error"]],
  ["partial", ["environments-partial", "sources-kinds"]],
  ["no-paths", ["sources-kinds"]],
  ["mixed", ["environments-mixed", ...recordedFive]],
  ["waiting", recordedFive],
  ["long-name", ["environments-long-name", "sources-long-name", "sources-expectations", "sources-kinds"]],
  [
    "no-workloads",
    [
      "environments",
      "analysis-1-no-workloads",
      "analysis-2",
      "analysis-3",
      "sources-cluster-namespaces-connected",
      "sources-expectations",
      "sources-kinds",
    ],
  ],
  [
    "no-workloads-unread",
    [
      "environments-no-workloads-unread",
      "analysis-28-no-workloads-unread",
      "sources-cluster-namespaces-access-error",
      "reasons",
    ],
  ],
  [
    "unknown-values",
    [
      "environments-unknown-values",
      "analysis-29-unknown-values",
      "sources-cluster-namespaces-connected",
      "reasons",
    ],
  ],
  ["no-applications", ["environments-no-analysis", "sources-cluster-namespaces-empty"]],
  [
    "sources-error",
    [...defaultAnswers, "sources-cluster-namespaces-error", "sources-expectations", "sources-kinds"],
  ],
  ["sources-access-error", ["environments-no-analysis", "sources-cluster-namespaces-access-error"]],
  ["sources-read-error", ["environments-no-analysis", "sources-cluster-namespaces-read-error"]],
  ["analyzing", ["environments-no-analysis", "sources-cluster-namespaces-connected"]],
  [
    "register-done",
    [...defaultAnswers, "sources-cluster-namespaces-connected", "sources-expectations", "sources-kinds"],
  ],
  ["register-partial", ["environments-partial", "sources-kinds-connected", "analysis-3", "reasons"]],
  [
    "register-failed",
    [
      "environments-first-failed",
      "sources-cluster-namespaces-connected",
      "analysis-1-failed",
      "paths-1-failed",
      "reasons",
    ],
  ],
];

describe("mock scenarios", () => {
  const server = setupServer();
  beforeAll(() => server.listen());
  afterEach(() => {
    server.resetHandlers();
    vi.restoreAllMocks();
  });
  afterAll(() => server.close());

  const use = (name: string) => {
    const handlers = scenarios[name];
    expect(handlers, `scenario ${name}`).toBeDefined();
    server.resetHandlers(...handlers!);
  };
  const get = (url: string) => fetch(new URL(url, window.location.href));

  describe.each(answers)("%s", (scenario, fixtures) => {
    it.each(fixtures)(
      "answers with %s",
      async (name) => {
        use(scenario);
        const want = fx(name);
        const res = await get(want.request.url);
        expect(res.status).toBe(want.status);
        expect(res.headers.get("content-type")).toContain(want.content_type);
        expect(await res.json()).toEqual(want.body);
      },
      30_000,
    );

    it("answers the sources request of every environment it lists", async () => {
      use(scenario);
      const list = await get("/api/v1/environments");
      expect(list.status).toBe(200);
      const names = ((await list.json()) as { items: { name: string }[] }).items.map((e) => e.name);
      const replies = await Promise.all(
        names.map((n) =>
          get(sourcesUrl(encodeURIComponent(n))).then(
            (r) => `${n} ${r.status < 500 || scenario === "sources-error" ? "answered" : r.status}`,
            () => `${n} network error`,
          ),
        ),
      );
      expect(replies).toEqual(names.map((n) => `${n} answered`));
    }, 30_000);

    it("answers no sources request outside its fixtures", async () => {
      use(scenario);
      vi.spyOn(console, "error").mockImplementation(() => {});
      vi.spyOn(console, "warn").mockImplementation(() => {});
      await expect(get(sourcesUrl("never-listed"))).rejects.toThrow();
      await expect(get(sourcesUrl("cluster-namespaces") + "?suiro_extra_key=1")).rejects.toThrow();
    }, 30_000);
  });
});
