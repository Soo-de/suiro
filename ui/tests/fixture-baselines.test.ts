import { describe, expect, it } from "vitest";

type Row = { name: string; baseline?: { id: number }; latestAttempt?: { id: number } };
type Fx = { request: { method: string; url: string }; body?: { environment?: unknown; items?: Row[] } };

const all = import.meta.glob<Fx>("../src/mocks/fixtures/!(index).json", { eager: true, import: "default" });
const byFile = (re: RegExp) => Object.entries(all).filter(([p]) => re.test(p.split("/").pop()!));

const lists = byFile(/^environments.*\.json$/);

// Environment of each analysis fixture, by the id in its request url; an empty set for bodies without one (errors).
const analyses = new Map<string, Set<string>>();
for (const [, fx] of Object.entries(all)) {
  const m = /^\/api\/v1\/analyses\/([^/?]+)$/.exec(fx.request.url);
  if (!m) continue;
  const set = analyses.get(m[1]!) ?? new Set<string>();
  if (typeof fx.body?.environment === "string") set.add(fx.body.environment);
  analyses.set(m[1]!, set);
}

// Rows of an environment list, checked against the analyses; returns the violations.
function violations(items: Row[]): string[] {
  const out: string[] = [];
  const seen = new Map<number, string>();
  for (const row of items) {
    for (const key of ["baseline", "latestAttempt"] as const) {
      const id = row[key]?.id;
      if (id === undefined) continue;
      const prior = seen.get(id);
      if (prior !== undefined) out.push(`analysis ${id} named twice (${prior}, ${row.name}.${key})`);
      seen.set(id, `${row.name}.${key}`);
      const envs = analyses.get(String(id));
      if (envs === undefined || envs.size === 0) continue;
      if (envs.size !== 1 || !envs.has(row.name)) {
        out.push(`${row.name}.${key} is analysis ${id}, which belongs to ${[...envs].join(", ")}`);
      }
    }
  }
  return out;
}

describe("environment list fixtures name their own environment's analyses", () => {
  it("finds the environment lists", () => {
    expect(lists.length).toBeGreaterThan(0);
  });

  it.each(lists.map(([p, fx]) => [p.split("/").pop()!, fx] as const))("%s", (_name, fx) => {
    const items = fx.body?.items ?? [];
    expect(violations(items)).toEqual([]);
  });

  it("detects a baseline that belongs to another environment", () => {
    expect(violations([{ name: "cluster-namespaces", baseline: { id: 2 } }])).not.toEqual([]);
  });

  it("detects one analysis named by two rows", () => {
    expect(
      violations([
        { name: "cluster-namespaces", baseline: { id: 1 } },
        { name: "expectations", baseline: { id: 1 } },
      ]),
    ).not.toEqual([]);
  });
});
