import { describe, expect, it } from "vitest";
import { formatWhen } from "../src/lib/time";
import { entryValues, followOf, pendingEntry } from "../src/registrations/pending-entry";
import { progressOf, type Progress, type StepId } from "../src/registrations/progress-model";
import { EMPTY_VALUES, normalize, type RegisterValues } from "../src/registrations/values";
import { fixture, type Doc } from "./environments-helpers";

const ENV = "cluster-namespaces";
const APP = `${ENV}/data/store`;
/** `APP` as the notes of its environment show it. */
const SHOWN = "data/store";
const follow = [{ id: APP, repoURL: "https://github.com/example/store", path: ".", targetRevision: "main" }];
const now = new Date("2026-12-09T16:00:00Z");
const ago = (ms: number) => new Date(now.getTime() - ms).toISOString();

type Input = Parameters<typeof progressOf>[0];
const sources = (name: string): Doc => fixture("sources-cluster-namespaces-" + name);
const base: Input = { environment: ENV, follow, now, sourcesStatus: "idle", summaryStatus: "idle", since: ago(0) };
const listed = (name: string, extra: Partial<Input> = {}): Input => ({
  ...base,
  list: fixture("environments-no-analysis"),
  sources: sources(name),
  sourcesStatus: "ok",
  ...extra,
});
const analyzed = (extra: Partial<Input> = {}): Input =>
  listed("connected", { list: fixture("environments"), summary: fixture("analysis-1"), summaryStatus: "ok", ...extra });

const states = (p: Progress) => p.steps.map((s) => s.state);
const step = (p: Progress, id: StepId) => p.steps.find((s) => s.id === id)!;
const WAITING = `Waiting for the server to list ${ENV}.`;

describe("progressOf", () => {
  it("always has the four steps in order", () => {
    expect(progressOf(base).steps.map((s) => s.id)).toEqual(["registered", "reading", "analyzing", "result"]);
  });

  it("M21: not listed: Registered is current and the followed app is a not-listed row", () => {
    const p = progressOf({ ...base, list: fixture("environments-empty") });
    expect(states(p)).toEqual(["current", "next", "next", "next"]);
    expect(step(p, "registered").notes).toEqual([WAITING]);
    expect(p.rows).toHaveLength(1);
    expect(p.rows[0]).toMatchObject({ ...follow[0], status: "not-listed" });
    expect(p.finished).toBe(false);
    expect(p.late).toBe(false);
    expect(p.result).toBeUndefined();
  });

  it("M22: late from exactly 10 minutes after since", () => {
    const input = { ...base, list: fixture("environments-empty") };
    expect(progressOf({ ...input, since: ago(599_000) }).late).toBe(false);
    expect(progressOf({ ...input, since: ago(600_000) }).late).toBe(true);
  });

  it("M22: never late without since, nor once Registered is done", () => {
    const input: Input = { environment: ENV, follow, now, sourcesStatus: "idle", summaryStatus: "idle" };
    expect(progressOf({ ...input, list: fixture("environments-empty") }).late).toBe(false);
    expect(progressOf(listed("connecting", { since: ago(3_600_000) })).late).toBe(false);
  });

  it("M24: listed without the followed app: still waiting, and can be late", () => {
    const p = progressOf(listed("empty", { since: ago(600_000) }));
    expect(states(p)).toEqual(["current", "next", "next", "next"]);
    expect(step(p, "registered").notes).toEqual([`${ENV} is listed; waiting for the server to list ${SHOWN}.`]);
    expect(p.late).toBe(true);
  });

  it("M25: sources answering not-found reads as not listed", () => {
    const p = progressOf({ ...base, list: fixture("environments-no-analysis"), sourcesStatus: "not-found" });
    expect(states(p)).toEqual(["current", "next", "next", "next"]);
    expect(step(p, "registered").notes).toEqual([WAITING]);
  });

  it("M26: a connecting source: Reading is current", () => {
    const p = progressOf(listed("connecting"));
    expect(states(p)).toEqual(["done", "current", "next", "next"]);
    expect(step(p, "reading").notes).toEqual(["Suiro is reading the sources listed below."]);
    expect(p.rows[0]).toMatchObject({ id: APP, status: "connecting" });
  });

  it.each(["access-error", "read-error"] as const)("M27: %s: Reading warns and the row carries the message", (kind) => {
    const p = progressOf(listed(kind));
    expect(step(p, "registered").state).toBe("done");
    expect(step(p, "reading").state).toBe("warning");
    const what = kind === "access-error" ? "Suiro cannot access this repository." : "The latest read failed.";
    expect(step(p, "reading").notes).toEqual([
      `${SHOWN} · ${what}`,
      sources(kind).items[0].message,
      "The analysis runs without it.",
    ]);
    expect(p.rows[0]).toMatchObject({ id: APP, status: kind, message: sources(kind).items[0].message });
  });

  it("M27: a read error keeps the earlier revision and read time on its row", () => {
    const p = progressOf(listed("read-error"));
    const s = sources("read-error").items[0];
    expect(p.rows[0]).toMatchObject({ revision: s.revision, readAt: s.readAt, targetRevision: "release" });
  });

  it("M27: two unreadable sources are named together", () => {
    const body = sources("access-error");
    body.items.push({ ...body.items[0], id: `${ENV}/data/other`, application: "other" });
    const p = progressOf(listed("access-error", { sources: body, follow: [...follow, { ...follow[0]!, id: `${ENV}/data/other` }] }));
    const note = step(p, "reading").notes.join(" ");
    expect(note).toContain(`${SHOWN} · Suiro cannot access this repository.`);
    expect(note).toContain("data/other · Suiro cannot access this repository.");
    expect(note).toContain("The analysis runs without them.");
  });

  it("M28: no application and nothing followed", () => {
    const p = progressOf(listed("empty", { follow: [] }));
    expect(step(p, "registered").state).toBe("done");
    expect(step(p, "reading").state).toBe("warning");
    expect(step(p, "reading").notes).toEqual(["No application is registered in this environment. It is analyzed once one is."]);
    expect(p.finished).toBe(false);
  });

  it("M29: sources read and no analysis yet: Analyzing is current", () => {
    const p = progressOf(listed("connected"));
    expect(states(p)).toEqual(["done", "done", "current", "next"]);
    expect(step(p, "analyzing").notes).toEqual(["The sources are read; Suiro is analyzing them."]);
    expect(p.finished).toBe(false);
  });

  it("M29: a source without a state but with a revision counts as read", () => {
    const body = sources("connected");
    delete body.items[0].state;
    expect(states(progressOf(listed("connected", { sources: body })))).toEqual(["done", "done", "current", "next"]);
  });

  it("M30: a covering done analysis finishes every step", () => {
    const p = progressOf(analyzed());
    const ref = fixture("environments").items[0].baseline;
    expect(states(p)).toEqual(["done", "done", "done", "done"]);
    expect(step(p, "result").notes).toEqual([`Done · ${formatWhen(ref.createdAt, now)}`]);
    expect(p.finished).toBe(true);
    expect(p.result).toMatchObject({ id: 1, status: "done", createdAt: ref.createdAt });
    expect(p.applications).toBe(1);
    expect(p.rows[0]).toMatchObject({ status: "read", revision: sources("connected").items[0].revision });
  });

  it("M30: with nothing followed, the environment's analysis is the result", () => {
    const p = progressOf(analyzed({ follow: [] }));
    expect(p.finished).toBe(true);
    expect(p.result?.id).toBe(1);
  });

  const newApp = { id: "cluster-namespaces/shop/new", repoURL: "https://github.com/example/new", path: ".", targetRevision: "main" };
  const withNewApp = (summary: Doc): Input => {
    const body = sources("connected");
    body.items.push({ ...body.items[0], id: "cluster-namespaces/shop/new", team: "shop", application: "new" });
    return analyzed({ sources: body, follow: [newApp], summary });
  };

  it("an old baseline that does not cover the new application is not its result", () => {
    const p = progressOf(withNewApp(fixture("analysis-1")));
    expect(states(p)).toEqual(["done", "done", "current", "next"]);
    expect(p.finished).toBe(false);
  });

  it("an input of a pull request does not cover the application", () => {
    const s = fixture("analysis-1");
    s.inputs.push({ key: { source: "cluster-namespaces/shop/new", pullRequest: 7 }, digest: s.inputs[0].digest });
    expect(progressOf(withNewApp(s)).finished).toBe(false);
  });

  it("a plain input covers the application", () => {
    const s = fixture("analysis-1");
    s.inputs.push({ key: { source: "cluster-namespaces/shop/new" }, digest: s.inputs[0].digest });
    expect(progressOf(withNewApp(s)).finished).toBe(true);
  });

  it("a problem whose subject is the application covers it", () => {
    const s = fixture("analysis-1");
    s.problems.push({ reason: "render-failed", subject: "cluster-namespaces/shop/new", message: "could not render" });
    expect(progressOf(withNewApp(s)).finished).toBe(true);
  });

  it("latestAttempt wins over baseline", () => {
    const list = fixture("environments");
    list.items[0].latestAttempt = { id: 25, status: "failed", createdAt: "2026-12-09T15:58:00Z" };
    const p = progressOf(analyzed({ list, summary: { ...fixture("analysis-1-failed"), id: 25 } }));
    expect(p.result).toMatchObject({ id: 25, status: "failed" });
    expect(step(p, "result").notes[0]).toBe(`Failed · ${formatWhen("2026-12-09T15:58:00Z", now)}`);
  });

  const partial = (summary: Doc): Input => ({
    ...base,
    environment: "kinds",
    follow: [{ ...follow[0]!, id: "kinds/shop/app" }],
    list: fixture("environments-partial"),
    sources: fixture("sources-kinds-connected"),
    sourcesStatus: "ok",
    summary,
    summaryStatus: "ok",
  });

  it("M31: partial without a problem of the app gives the generic line", () => {
    const p = progressOf(partial(fixture("analysis-3")));
    expect(p.finished).toBe(true);
    expect(step(p, "result").notes[0]).toMatch(/^Partial · /);
    expect(step(p, "result").notes).toContain("Some inputs were not usable; the environment shows which.");
  });

  it("M31: the first problem of the followed app is shown, by message or else reason", () => {
    const s = fixture("analysis-3");
    s.problems.push({ reason: "r-one", subject: "kinds/shop/app", message: "first message" });
    s.problems.push({ reason: "r-two", subject: "kinds/shop/app", message: "second message" });
    const notes = step(progressOf(partial(s)), "result").notes;
    expect(notes.slice(1)).toEqual(["shop/app · r-one", "first message"]);
    expect(notes.join("\n")).not.toContain("second message");
    expect(notes).not.toContain("Some inputs were not usable; the environment shows which.");

    const bare = fixture("analysis-3");
    bare.problems.push({ reason: "r-one", subject: "kinds/shop/app" });
    expect(step(progressOf(partial(bare)), "result").notes).toContain("shop/app · r-one");
  });

  it("M31: failed without a problem of the app gives the generic line", () => {
    const p = progressOf(
      listed("connected", { list: fixture("environments-first-failed"), summary: fixture("analysis-1-failed"), summaryStatus: "ok" }),
    );
    expect(p.finished).toBe(true);
    expect(step(p, "result").notes[0]).toMatch(/^Failed · /);
    expect(step(p, "result").notes).toContain("The analysis did not finish; the environment shows why.");
  });

  it("M32: an analyzed app without workloads says so", () => {
    const p = progressOf(analyzed({ summary: fixture("analysis-1-no-workloads") }));
    expect(step(p, "result").notes.slice(1)).toEqual([
      `No workloads were found in ${SHOWN}.`,
      "The registered paths hold no workload manifests at this commit. Check the path and the branch in the registration.",
    ]);
  });

  it("M32: no such note when the app has workloads", () => {
    expect(step(progressOf(analyzed()), "result").notes.join("\n")).not.toContain("No workloads");
  });

  it("M32: no workloads note only for an app in inputs, not for one covered by a problem alone", () => {
    const s = fixture("analysis-1-no-workloads");
    s.inputs = s.inputs.filter((i: Doc) => i.key.source !== APP);
    s.problems.push({ reason: "render-failed", subject: APP, message: "could not render" });
    const p = progressOf(analyzed({ summary: s }));
    // Covered by the problem alone, so the Result is done and its notes are computed.
    expect(p.finished).toBe(true);
    expect(step(p, "result").notes.join("\n")).not.toContain("No workloads");
  });

  it("M33: a list error keeps the progress of the earlier data", () => {
    const p = progressOf(analyzed({ listError: { kind: "unreachable" } }));
    expect(p.listError).toEqual({ kind: "unreachable" });
    expect(states(p)).toEqual(["done", "done", "done", "done"]);
  });

  it("M33: a list error without data leaves Registered current", () => {
    const p = progressOf({ ...base, listError: { kind: "unreachable" } });
    expect(states(p)).toEqual(["current", "next", "next", "next"]);
  });

  it("M34: a sources error: Registered from the list alone, status not available", () => {
    const p = progressOf({
      ...base,
      list: fixture("environments-no-analysis"),
      sourcesStatus: "error",
      sourcesError: { kind: "unreachable" },
    });
    expect(states(p)).toEqual(["done", "current", "next", "next"]);
    expect(step(p, "reading").notes).toEqual(["Source status is not available right now."]);
    expect(p.rows[0]).toMatchObject({ id: APP, status: "unknown" });
    expect(p.sourcesError).toEqual({ kind: "unreachable" });
  });

  it("M35: without the summary the result comes from the ref", () => {
    const p = progressOf(listed("connected", { list: fixture("environments"), summaryStatus: "error" }));
    expect(p.result).toMatchObject({ id: 1, status: "done" });
    expect(step(p, "result").notes).toContain("Details of the analysis are not available.");
    expect(step(p, "result").notes.join("\n")).toContain("Done · ");
  });
});

describe("pending entry", () => {
  const values: RegisterValues = {
    ...EMPTY_VALUES,
    newEnvironment: " payments-dev ",
    team: " payments ",
    name: "api",
    repoURL: "https://github.com/acme/payments",
    path: "deploy/chart",
    targetRevision: "main",
    render: "helm",
    valueFiles: "a.yaml, b.yaml",
    namespace: "payments",
  };

  it("holds the environment, the time and the normalized values", () => {
    const e = pendingEntry(values, now) as unknown as { environment: string; createdAt: string; values: RegisterValues };
    expect(e.environment).toBe("payments-dev");
    expect(e.createdAt).toBe(now.toISOString());
    expect(e.values.team).toBe("payments");
    expect(normalize(e.values)).toEqual(normalize(values));
  });

  it("gives its values back after a trip through storage, in new mode", () => {
    const back = entryValues(JSON.parse(JSON.stringify(pendingEntry(values, now))));
    expect(back?.environmentMode).toBe("new");
    expect(normalize(back!)).toEqual(normalize(values));
  });

  it.each([
    ["no values", undefined],
    ["a string", "x"],
    ["null", null],
    ["a wrong field type", { ...EMPTY_VALUES, team: 3 }],
    ["missing fields", { team: "a" }],
  ])("ignores an entry with %s", (_l, bad) => {
    expect(entryValues({ environment: "a", createdAt: now.toISOString(), values: bad } as never)).toBeUndefined();
  });

  it("follows the application of the form", () => {
    expect(followOf(values)).toEqual([
      { id: `${normalize(values).environment}/payments/api`, repoURL: "https://github.com/acme/payments", path: "deploy/chart", targetRevision: "main" },
    ]);
  });
});
