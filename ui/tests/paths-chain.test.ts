import { describe, expect, it } from "vitest";
import type { ClassResult, Endpoint, GateResult, PathDetail, PathKey } from "../src/api/types";
import { endpointIndex } from "../src/lib/endpoints";
import {
  answerOf,
  chainNote,
  endNames,
  firstPair,
  gateName,
  outcomeWord,
  pairLabel,
  stepView,
} from "../src/pages/paths/chain";
import { splitEnd } from "../src/pages/paths/model";
import { fixture } from "./environments-helpers";

type Outcome = "pass" | "block" | "undetermined";
type Ctx = Parameters<typeof stepView>[2];

const DB = "k8s:apps/Deployment/data/db";
const READER = "k8s:apps/Deployment/analytics/reader";
const POLICY = "k8s:networking.k8s.io/NetworkPolicy/data/analytics-only#ingress";
const testPathsEnds = { source: "reader", destination: "db" };
const testPathsKey: PathKey = { source: READER, destination: DB, ports: { protocol: "tcp", from: 5432, to: 5432 } };

const fakePathsGate = (outcome: Outcome, gate: Record<string, unknown> = {}, extra: Record<string, unknown> = {}): GateResult =>
  ({
    gate: { layer: "kubernetes", type: "filter", direction: "ingress", members: [POLICY], ...gate },
    outcome,
    ...extra,
  }) as unknown as GateResult;
const fakePathsPair = (outcome: Outcome, gates: GateResult[], source = "cluster", destination = "cluster"): ClassResult =>
  ({
    pair: { source: { name: source, addresses: [] }, destination: { name: destination, addresses: [] } },
    outcome,
    gates,
  }) as unknown as ClassResult;
const fakePathsDetail = (classes: ClassResult[], extra: Record<string, unknown> = {}): PathDetail =>
  ({ key: testPathsKey, verdict: "deny", classes, ...extra }) as unknown as PathDetail;

const ingress = fakePathsGate("block");
const egress = fakePathsGate("block", { direction: "egress" });
const redacted = fakePathsGate("block", { members: [], redacted: true });
const other = fakePathsGate("block", { type: "route", direction: undefined });
const deny = (...classes: ClassResult[]) =>
  answerOf(testPathsKey, "deny", testPathsEnds, undefined, fakePathsDetail(classes));
const BASE = "reader cannot reach db on tcp/5432";
const HOLDS = "Another step could not be decided, but the block holds either way.";

describe("answerOf", () => {
  it("allow", () => {
    expect(answerOf(testPathsKey, "allow", testPathsEnds, undefined)).toEqual({
      text: "reader can reach db on tcp/5432.",
      note: "No examined gate blocks it. Parts Suiro does not examine could still block it.",
    });
  });

  it("deny without a detail", () => {
    const got = answerOf(testPathsKey, "deny", testPathsEnds, undefined)!;
    expect(got.text).toBe(BASE + ".");
    expect(got.note).toBeUndefined();
  });

  it.each<[string, GateResult[], string]>([
    ["a redacted block", [redacted], "another team's gate blocks it"],
    ["an ingress block", [ingress], "db's ingress policies have no rule that allows it"],
    ["an egress block", [egress], "reader's egress policies have no rule that allows it"],
    ["another kind", [other], "one step blocks it"],
    ["two blocks", [egress, ingress], "blocked at 2 steps"],
  ])("deny with %s", (_t, gates, cause) => {
    const got = deny(fakePathsPair("block", [fakePathsGate("pass", { direction: "egress" }), ...gates]))!;
    expect(got.text).toBe(`${BASE}: ${cause}.`);
    expect(got.note).toBeUndefined();
  });

  it("names no cause when a pair has no block", () => {
    expect(deny(fakePathsPair("block", [ingress]), fakePathsPair("block", []))!.text).toBe(BASE + ".");
  });

  it("names no cause when the pairs differ, and keeps it when they agree", () => {
    expect(deny(fakePathsPair("block", [ingress]), fakePathsPair("block", [egress]))!.text).toBe(BASE + ".");
    expect(deny(fakePathsPair("block", [ingress]), fakePathsPair("block", [ingress]))!.text).toBe(
      `${BASE}: db's ingress policies have no rule that allows it.`,
    );
  });

  it("notes an undetermined step beside a block", () => {
    const got = deny(fakePathsPair("block", [ingress, fakePathsGate("undetermined")]))!;
    expect(got.text).toBe(`${BASE}: db's ingress policies have no rule that allows it.`);
    expect(got.note).toBe(HOLDS);
  });

  const ranges = (outcomes: string) =>
    fakePathsDetail(
      [...outcomes].map((o) => fakePathsPair(({ P: "pass", B: "block", U: "undetermined" } as const)[o as "P"], [])),
      { verdict: "placement" },
    );
  const placement = (split: "source" | "destination" | undefined, detail?: PathDetail) =>
    answerOf(testPathsKey, "placement", testPathsEnds, split, detail)!;
  const FROM = "reader can reach db on tcp/5432 from some addresses only";
  const AT = "reader can reach db on tcp/5432 at some addresses only";

  it("placement without a detail", () => {
    expect(placement("source").text).toBe(FROM + ".");
    expect(placement(undefined).text).toBe(FROM + ".");
    expect(placement("destination").text).toBe(AT + ".");
  });

  it("placement with the source split", () => {
    expect(placement("source", ranges("PBBBBB"))).toEqual({
      text: FROM + ": allowed from 1 of 6 address ranges, blocked from the rest.",
      note: "An ipBlock rule covers only part of reader.",
    });
  });

  it("placement with the destination split", () => {
    expect(placement("destination", ranges("PB"))).toEqual({
      text: AT + ": allowed to 1 of 2 address ranges, blocked to the rest.",
      note: "An ipBlock rule covers only part of db.",
    });
  });

  it("placement with undetermined ranges", () => {
    expect(placement("source", ranges("PBBBBU")).text).toBe(
      FROM + ": allowed from 1 of 6 address ranges, blocked from 4 and undecided for 1.",
    );
    expect(placement("destination", ranges("PBBBBU")).text).toBe(
      AT + ": allowed to 1 of 6 address ranges, blocked to 4 and undecided for 1.",
    );
  });

  it("placement without a split has no ipBlock note", () => {
    const got = placement(undefined, ranges("PB"));
    expect(got.text).toBe(FROM + ": allowed from 1 of 2 address ranges, blocked from the rest.");
    expect(got.note).toBeUndefined();
  });

  it("unknown", () => {
    const got = answerOf(testPathsKey, "unknown", testPathsEnds, undefined)!;
    expect(got.text).toBe("Suiro cannot tell whether reader can reach db on tcp/5432.");
    expect(got.note).toBeUndefined();
  });

  it("says nothing for another verdict", () => {
    expect(answerOf(testPathsKey, "maybe", testPathsEnds, undefined)).toBeUndefined();
  });
});

describe("endNames", () => {
  const fakePathsWorkload = (namespace: string): Endpoint =>
    ({ key: `k8s:apps/Deployment/${namespace}/web`, kind: "workload", name: "web", namespace, classes: [] }) as Endpoint;

  it("uses the endpoint names", () => {
    expect(endNames(testPathsKey, endpointIndex(fixture("analysis-1")))).toEqual(testPathsEnds);
  });

  it("qualifies equal workload names by namespace", () => {
    const index = new Map([fakePathsWorkload("a"), fakePathsWorkload("b")].map((e) => [e.key, e]));
    const key = { ...testPathsKey, source: "k8s:apps/Deployment/a/web", destination: "k8s:apps/Deployment/b/web" };
    expect(endNames(key, index)).toEqual({ source: "a/web", destination: "b/web" });
  });
});

describe("splitEnd", () => {
  it("is the end with more than one class", () => {
    const index = endpointIndex(fixture("analysis-13"));
    const web = "k8s:apps/Deployment/default/web";
    const ports = { protocol: "tcp", from: 80, to: 80 };
    expect(splitEnd({ source: "external-private", destination: web, ports }, index)).toBe("source");
    expect(splitEnd({ source: web, destination: "external-private", ports }, index)).toBe("destination");
    expect(splitEnd({ source: web, destination: web, ports }, index)).toBeUndefined();
  });
});

describe("firstPair and pairLabel", () => {
  const classes = (...o: Outcome[]) => o.map((x) => fakePathsPair(x, []));

  it.each<[string, Outcome[], number]>([
    ["placement", ["pass", "undetermined", "block", "block"], 2],
    ["unknown", ["pass", "block", "undetermined"], 2],
    ["deny", ["block", "block"], 0],
    ["allow", ["pass", "pass"], 0],
    ["placement", ["pass", "pass"], 0],
    ["unknown", ["pass"], 0],
  ])("starts a %s path at the right pair", (verdict, outcomes, want) => {
    expect(firstPair(fakePathsDetail(classes(...outcomes), { verdict }))).toBe(want);
  });

  const pair = {
    source: { name: "s", addresses: ["10.0.0.0/8", "11.0.0.0/8", "12.0.0.0/8"] },
    destination: { name: "d", addresses: [] },
  } as unknown as ClassResult["pair"];

  it("labels a split pair by the split end's addresses", () => {
    expect(pairLabel(pair, "source")).toBe("10.0.0.0/8 +2 more");
    expect(pairLabel(pair, "destination")).toBe("d");
  });

  it("labels an unsplit pair by both ends", () => {
    expect(pairLabel(fakePathsPair("pass", [], "a", "b").pair, undefined)).toBe("a → b");
  });
});

describe("chainNote", () => {
  const LIMIT = "An analysis limit cut this path off, so its steps were not computed.";
  const INCOMPLETE =
    "An input behind this path is incomplete. The chain below is computed from what was read and does not decide the verdict.";
  const step = (o: Outcome) => fakePathsGate(o);

  it.each<[string, Outcome, Outcome[], string | undefined]>([
    ["no steps, undetermined", "undetermined", [], LIMIT],
    ["passing steps, undetermined pair", "undetermined", ["pass"], INCOMPLETE],
    ["passing steps, blocked pair", "block", ["pass", "pass"], INCOMPLETE],
    ["a blocking step, undetermined pair", "undetermined", ["block"], INCOMPLETE],
    ["a passing pair", "pass", ["pass", "pass"], undefined],
    ["a block beside an undetermined step", "block", ["undetermined", "block"], undefined],
    ["an undetermined step", "undetermined", ["pass", "undetermined"], undefined],
  ])("%s", (_t, outcome, steps, want) => {
    expect(chainNote(fakePathsPair(outcome, steps.map(step)))).toBe(want);
  });
});

describe("gateName and outcomeWord", () => {
  it.each(["", "#ingress", "#egress"])("reads a Kubernetes gate id with %j", (suffix) => {
    expect(gateName("k8s:networking.k8s.io/NetworkPolicy/data/analytics-only" + suffix)).toEqual({
      name: "data/analytics-only",
      kind: "NetworkPolicy",
    });
  });

  it.each(["endpoint:k8s:apps/Deployment/data/db", "snat:x", "k8s:too/short", "k8s:g/K/ns/n#other", "sg-0123"])(
    "returns %s raw",
    (id) => {
      expect(gateName(id)).toEqual({ name: id });
    },
  );

  it.each([
    ["pass", "Passes"],
    ["block", "Blocks"],
    ["undetermined", "Undetermined"],
    ["later", "later"],
  ])("%s reads %s", (o, word) => {
    expect(outcomeWord(o)).toBe(word);
  });
});

describe("stepView", () => {
  const ruleOrigin = { source: "data/store", file: "m.yaml", line: 4, locator: "spec.ingress[0]" };
  const gateOrigin = { source: "data/store", file: "m.yaml", line: 1 };
  const rules = [{ gate: POLICY, origin: ruleOrigin }];
  const ctx = (enforcement = "on", detailExtra: Record<string, unknown> = {}): Ctx =>
    ({
      detail: fakePathsDetail([], { gateOrigins: [{ id: POLICY, object: "o", origin: gateOrigin }], ...detailExtra }),
      ends: testPathsEnds,
      enforcement,
    }) as Ctx;
  const view = (step: GateResult, pair: Outcome = "block", c = ctx()) => stepView(step, pair, c);
  const lines = (v: ReturnType<typeof view>) => v.lines.map((l) => ({ gate: l.gate, origin: l.origin }));
  const NOPOLICY = "No policy selects";

  it.each<Outcome>(["block", "undetermined", "pass"])("shows a redacted %s step as another team's gate", (outcome) => {
    const owners = [{ team: "a", application: "b" }, { team: "c", application: "d" }];
    const v = view(fakePathsGate(outcome, { redacted: true, members: [], owners }), outcome);
    expect(v.title).toBe("Another team's gate");
    expect(v.text).toBe("Owned by a/b, c/d.");
    expect(v.lines).toEqual([]);
    const unowned = view(fakePathsGate(outcome, { redacted: true, members: [] }), outcome);
    expect(unowned.title).toBe("Another team's gate");
    expect(unowned.text).toBeUndefined();
    expect(JSON.stringify([v, unowned])).not.toContain(NOPOLICY);
  });

  it.each([
    [DB, "Destination endpoint"],
    [READER, "Source endpoint"],
    ["k8s:apps/Deployment/x/y", "Endpoint"],
  ])("titles the endpoint step for %s", (key, title) => {
    const v = view(
      fakePathsGate("undetermined", { direction: undefined, members: ["endpoint:" + key] }, { reason: "workload-kind-unsupported" }),
    );
    expect(v.title).toBe(title);
    expect(v.text).toBeUndefined();
    expect(v.lines).toEqual([]);
    expect(v.reason).toBe("workload-kind-unsupported");
  });

  it("lists a Service's port mappings", () => {
    const svc = "k8s:core/Service/data/db";
    const mapping = (m: Record<string, unknown>) => ({ gate: svc, mapping: { protocol: "tcp", ...m } });
    const v = view(
      fakePathsGate("pass", { type: "transform", direction: undefined, members: [svc] }, {
        mappings: [
          mapping({ port: 80, name: "http", targetPort: 8080, targetPortName: "http" }),
          mapping({ port: 80, targetPortName: "http" }),
          mapping({ port: 443, targetPort: 8443 }),
        ],
      }),
      "pass",
    );
    expect(v.title).toBe("Service");
    expect(v.text).toBeUndefined();
    expect(v.lines.map((l) => l.text)).toEqual([
      "port 80 (http) → container port 8080 (http)",
      "port 80 → container port “http”",
      "port 443 → container port 8443",
    ]);
  });

  it.each([
    ["ingress", "Ingress policy", "db"],
    ["egress", "Egress policy", "reader"],
  ])("%s filter", (direction, title, target) => {
    const gate = { direction };
    const none = view(fakePathsGate("pass", { ...gate, members: [] }), "pass");
    expect(none).toMatchObject({ title, text: `No policy selects ${target}; this step passes.`, lines: [] });

    const block = view(fakePathsGate("block", gate));
    expect(block).toMatchObject({ title, text: `No rule in the policies selecting ${target} allows this path.` });
    expect(lines(block)).toEqual([{ gate: POLICY, origin: gateOrigin }]);

    const pass = view(fakePathsGate("pass", gate, { rules }), "pass");
    expect(pass).toMatchObject({ title, text: "Allowed by" });
    expect(lines(pass)).toEqual([{ gate: POLICY, origin: ruleOrigin }]);

    const depends = view(fakePathsGate("undetermined", gate, { rules }), "undetermined");
    expect(depends).toMatchObject({ title, text: "Depends on" });
    expect(lines(depends)).toEqual([{ gate: POLICY, origin: ruleOrigin }]);

    const selecting = view(fakePathsGate("undetermined", gate), "undetermined");
    expect(selecting.text).toBe(`Policies selecting ${target}`);
    expect(lines(selecting)).toEqual([{ gate: POLICY, origin: gateOrigin }]);

    const nothing = view(fakePathsGate("undetermined", { ...gate, members: [] }), "undetermined");
    expect(nothing.text).toBeUndefined();
    expect(nothing.lines).toEqual([]);
  });

  it("says enforcement is off only when it is, for a pass with members and no rules", () => {
    const step = fakePathsGate("pass");
    const off = view(step, "pass", ctx("off"));
    expect(off.text).toBe("NetworkPolicy enforcement is off, so this step passes.");
    expect(lines(off)).toEqual([{ gate: POLICY, origin: gateOrigin }]);
    const on = view(step, "pass", ctx("on"));
    expect(on.text).toBeUndefined();
    expect(lines(on)).toEqual([{ gate: POLICY, origin: gateOrigin }]);
  });

  it("leaves another outcome raw, with the members", () => {
    const v = view(fakePathsGate("later" as Outcome), "block");
    expect(v.text).toBeUndefined();
    expect(v.outcome).toBe("later");
    expect(lines(v)).toEqual([{ gate: POLICY, origin: gateOrigin }]);
  });

  it("titles an unknown layer by its raw parts", () => {
    const v = view(fakePathsGate("block", { layer: "cloud-network", type: "route", direction: "egress" }));
    expect(v.title).toBe("cloud-network · route · egress");
    expect(v.text).toBeUndefined();
    expect(lines(v)).toEqual([{ gate: POLICY, origin: gateOrigin }]);
  });

  it("marks the steps that match the pair's outcome as deciding", () => {
    for (const pair of ["pass", "block", "undetermined"] as const) {
      for (const own of ["pass", "block", "undetermined"] as const) {
        expect(view(fakePathsGate(own), pair).deciding).toBe(own === pair);
      }
    }
  });

  it("has no origin for a gate that declares none", () => {
    const v = view(fakePathsGate("block"), "block", ctx("on", { gateOrigins: [] }));
    expect(v.lines).toHaveLength(1);
    expect(v.lines[0]!.origin).toBeUndefined();
  });
});
