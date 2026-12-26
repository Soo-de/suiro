import { describe, expect, it } from "vitest";
import { describeError } from "../src/api/errors";
import { classify, countsOf, layersOf, matchesName, statusLabel, statusTime, totalOf } from "../src/lib/status";
import { formatSince, formatWhen } from "../src/lib/time";

type Env = Parameters<typeof classify>[0];
type Ref = NonNullable<Env["baseline"]>;
type Summary = Parameters<typeof countsOf>[0];

const done: Ref = { id: 1, status: "done", createdAt: "2026-12-09T15:55:32Z" };
const partial: Ref = { id: 3, status: "partial", createdAt: "2026-12-09T15:55:33Z" };
const unknownStatus: Ref = { id: 4, status: "no_preview", createdAt: "2026-12-09T15:55:34Z" };
const failed: Ref = { id: 25, status: "failed", createdAt: "2026-12-09T16:10:00Z" };

const cases: { title: string; env: Env; want: unknown; label: string; time: string | undefined }[] = [
  { title: "no analysis", env: { name: "a" }, want: { kind: "reading" }, label: "Reading sources", time: undefined },
  {
    title: "a failed attempt alone",
    env: { name: "a", latestAttempt: failed },
    want: { kind: "failed-first", attempt: failed },
    label: "Failed",
    time: failed.createdAt,
  },
  {
    title: "a failed attempt over a done baseline",
    env: { name: "a", baseline: done, latestAttempt: failed },
    want: { kind: "failed-older", attempt: failed, baseline: done },
    label: "Failed",
    time: failed.createdAt,
  },
  {
    title: "a failed attempt over a partial baseline",
    env: { name: "a", baseline: partial, latestAttempt: failed },
    want: { kind: "failed-older", attempt: failed, baseline: partial },
    label: "Failed",
    time: failed.createdAt,
  },
  {
    title: "a partial baseline",
    env: { name: "a", baseline: partial },
    want: { kind: "partial", baseline: partial },
    label: "Partial",
    time: partial.createdAt,
  },
  {
    title: "a done baseline",
    env: { name: "a", baseline: done },
    want: { kind: "done", baseline: done },
    label: "Done",
    time: done.createdAt,
  },
  {
    title: "another baseline status",
    env: { name: "a", baseline: unknownStatus },
    want: { kind: "other", baseline: unknownStatus },
    label: "no_preview",
    time: unknownStatus.createdAt,
  },
  {
    title: "a non-failed latestAttempt over a done baseline",
    env: { name: "a", baseline: done, latestAttempt: { ...unknownStatus, id: 30 } },
    want: { kind: "done", baseline: done },
    label: "Done",
    time: done.createdAt,
  },
  {
    title: "a non-failed latestAttempt without a baseline",
    env: { name: "a", latestAttempt: unknownStatus },
    want: { kind: "reading" },
    label: "Reading sources",
    time: undefined,
  },
];

describe.each(cases)("status of $title", ({ env, want, label, time }) => {
  it("classify", () => {
    expect(classify(env)).toEqual(want);
  });
  it("statusLabel", () => {
    expect(statusLabel(classify(env))).toBe(label);
  });
  it("statusTime", () => {
    expect(statusTime(classify(env))).toBe(time);
  });
});

function summary(over: { edges?: unknown[]; endpoints?: unknown[]; unexamined?: string[] }): Summary {
  return { edges: [], endpoints: [], unexamined: [], findings: [], problems: [], ...over } as unknown as Summary;
}

const edge = (allow: number, deny: number, placement: number, unknown: number) => ({
  source: { namespace: "a" },
  destination: { namespace: "b" },
  verdicts: { allow, deny, placement, unknown },
});

describe("countsOf", () => {
  it("sums each verdict across edges", () => {
    const data = summary({ edges: [edge(1, 2, 3, 4), edge(10, 20, 30, 40), edge(100, 0, 0, 0)] });
    expect(countsOf(data)).toEqual({ allow: 111, deny: 22, placement: 33, unknown: 44 });
  });

  it("is all zero without edges", () => {
    expect(countsOf(summary({}))).toEqual({ allow: 0, deny: 0, placement: 0, unknown: 0 });
  });
});

describe("totalOf", () => {
  it("adds the four verdicts", () => {
    expect(totalOf({ allow: 1, deny: 20, placement: 300, unknown: 4000 })).toBe(4321);
  });

  it("is zero for zero counts", () => {
    expect(totalOf({ allow: 0, deny: 0, placement: 0, unknown: 0 })).toBe(0);
  });
});

describe("layersOf", () => {
  const workload = { key: "k8s:a/Deployment/ns/x", kind: "workload", name: "x" };
  const internet = { key: "internet", kind: "internet", name: "internet" };

  it.each([
    ["workloads, AWS unexamined", [internet, workload], ["cloud-layer", "tls"], { kind: "known", kubernetes: true, aws: false }],
    ["workloads, AWS examined", [internet, workload], ["tls"], { kind: "known", kubernetes: true, aws: true }],
    ["no workload, AWS examined", [internet], ["tls"], { kind: "known", kubernetes: false, aws: true }],
    ["neither", [internet], ["cloud-layer"], { kind: "unknown" }],
    ["no endpoints at all, AWS unexamined", [], ["application", "cloud-layer"], { kind: "unknown" }],
  ])("%s", (_title, endpoints, unexamined, want) => {
    expect(layersOf(summary({ endpoints, unexamined }))).toEqual(want);
  });
});

describe("matchesName", () => {
  it.each([
    ["cluster-namespaces", "", true],
    ["cluster-namespaces", "   ", true],
    ["cluster-namespaces", "cluster-namespaces", true],
    ["cluster-namespaces", "name", true],
    ["cluster-namespaces", "  name  ", true],
    ["cluster-namespaces", "CLUSTER", true],
    ["Cluster-Namespaces", "r-nam", true],
    ["cluster-namespaces", "kinds", false],
    ["cluster-namespaces", "cluster namespaces", false],
    ["cluster-namespaces", "cluster-namespaces-2", false],
  ])("matchesName(%j, %j) is %s", (name, query, want) => {
    expect(matchesName(name, query)).toBe(want);
  });
});

describe("formatSince", () => {
  const now = new Date(2026, 11, 9, 12, 0, 0);
  const at = (y: number, mo: number, d: number, h: number, mi: number) => new Date(y, mo - 1, d, h, mi).getTime();

  it.each([
    ["this morning", at(2026, 12, 9, 9, 14), "09:14"],
    ["midnight today", at(2026, 12, 9, 0, 0), "00:00"],
    ["just now", now.getTime(), "12:00"],
  ])("shows only the clock for %s", (_title, value, want) => {
    expect(formatSince(value, now)).toBe(want);
  });

  it.each([
    ["yesterday just before midnight", at(2026, 12, 8, 23, 59), "yesterday 23:59"],
    ["two days ago", at(2026, 12, 7, 9, 14), "7 Dec"],
    ["the same day a year ago", at(2025, 12, 9, 9, 14), "9 Dec 2025"],
    ["the same day of the previous month", at(2026, 11, 9, 9, 14), "9 Nov"],
  ])("reads like formatWhen for %s", (_title, value, want) => {
    expect(formatSince(value, now)).toBe(want);
    expect(formatSince(value, now)).toBe(formatWhen(new Date(value).toISOString(), now));
  });
});

describe("describeError", () => {
  it.each([500, 404])("names the status of an http %i error", (status) => {
    expect(describeError({ kind: "http", status })).toBe(`The Suiro server returned an error (HTTP ${status}).`);
  });

  it("names the status of an http error that carries a problem", () => {
    const e = { kind: "http", status: 404, problem: { code: "environment-not-found", detail: "no" } };
    expect(describeError(e)).toBe("The Suiro server returned an error (HTTP 404).");
  });

  it.each([
    ["an unreachable ApiError", { kind: "unreachable" }],
    ["a plain Error", new Error("boom")],
    ["undefined", undefined],
    ["null", null],
    ["a string", "http"],
  ])("says the server can't be reached for %s", (_title, e) => {
    expect(describeError(e)).toBe("Can't reach the Suiro server.");
  });
});
