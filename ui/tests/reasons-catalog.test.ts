// Expected texts are the design's message tables, copied verbatim.
import { describe, expect, it } from "vitest";
import type { AnalysisProblem, AnalysisSummary } from "../src/api/types";
import {
  advice,
  explainFailure,
  explainNoWorkloads,
  explainProblem,
  explainSource,
  isPartialCause,
  levelOf,
  noWorkloadSources,
  type Levels,
  type SourceFacts,
} from "../src/lib/reasons";
import { fixture } from "./environments-helpers";

const SHA = "3f9c2a7d1b8e4c6a9d05f1e2b7a4c8d9e0f12a34";
const MSG = "collector text";

const WAIT_CAUSE =
  "Suiro has not finished reading this repository since it was registered or changed, or since the server started.";
const WAIT_NEXT = "Nothing to do yet; this updates on its own.";
const APP_CAUSE =
  "The Suiro GitHub App is not installed on it, its installation does not cover this repository, or the installation is suspended.";
const REFUSED = "GitHub refused access to the repository.";
const ACCESS_NEXT =
  "Install the Suiro GitHub App on the repository, add the repository to the installation, or ask your GitHub admin to resume it.";
const READ_CAUSE = "The branch or tag may not exist, or the read stopped part way.";
const READ_NEXT = "Check the branch or tag in the registration; the detail below has the collector's message.";
const HELD = "The read from commit 3f9c2a7 stays in use.";
const FALLBACK_CAUSE = "Its first read has not finished, or every read so far failed.";
const IN_LOG = "The cause is in the server log.";

const problem = (reason: string, extra: Record<string, unknown> = {}): AnalysisProblem =>
  ({ reason, subject: "data/store", message: MSG, ...extra }) as AnalysisProblem;

const levels: Levels = new Map<string, string>(
  (fixture("reasons").items as { code: string; level: string }[]).map((r) => [r.code, r.level]),
);

describe("levels", () => {
  it("reads the level from the table", () => {
    expect(levelOf(levels, "source-stale")).toBe("warning");
    expect(levelOf(levels, "custom-networking")).toBe("gate");
    expect(levelOf(levels, "workload-kind-unsupported")).toBe("partial");
    expect(levelOf(levels, "render-failed")).toBe("input");
  });

  it("counts an unknown code, or a missing table, as input", () => {
    expect(levelOf(levels, "future-code")).toBe("input");
    expect(levelOf(undefined, "source-stale")).toBe("input");
    expect(levelOf(new Map(), "source-stale")).toBe("input");
  });

  it.each([
    ["render-failed", true],
    ["aws-controller-effect", true],
    ["future-code", true],
    ["custom-networking", false],
    ["source-stale", false],
  ])("isPartialCause(%s) is %s", (code, want) => {
    expect(isPartialCause(levels, code)).toBe(want);
  });

  it("every code is a partial cause without a table", () => {
    expect(isPartialCause(undefined, "source-stale")).toBe(true);
    expect(isPartialCause(undefined, "custom-networking")).toBe(true);
  });
});

describe("explainSource", () => {
  it.each<[string, SourceFacts]>([
    ["connected", { state: "connected", revision: SHA }],
    ["no state, a read held", { revision: SHA }],
    ["no state, nothing held", {}],
  ])("has nothing to say: %s", (_t, source) => {
    expect(explainSource(source)).toBeUndefined();
  });

  it("connecting without a read", () => {
    expect(explainSource({ state: "connecting" })).toEqual({ what: "Not read yet.", cause: WAIT_CAUSE, next: WAIT_NEXT });
  });

  it("connecting with a held read is reading again and adds no stays-in-use sentence", () => {
    expect(explainSource({ state: "connecting", revision: SHA })).toEqual({
      what: "Reading again.",
      cause: WAIT_CAUSE,
      next: WAIT_NEXT,
    });
  });

  it.each<[string, string | undefined, string]>([
    ["access-denied", "access-denied", APP_CAUSE],
    ["no reason", undefined, REFUSED],
    ["another reason", "render-failed", REFUSED],
  ])("access-error, %s", (_t, reason, cause) => {
    expect(explainSource({ state: "access-error", ...(reason ? { reason } : {}), message: MSG })).toEqual({
      what: "Suiro cannot access this repository.",
      cause,
      next: ACCESS_NEXT,
      detail: MSG,
    });
  });

  it("access-error with a held read says it stays in use", () => {
    expect(explainSource({ state: "access-error", reason: "access-denied", revision: SHA })).toEqual({
      what: "Suiro cannot access this repository.",
      cause: APP_CAUSE,
      next: `${ACCESS_NEXT} ${HELD}`,
    });
  });

  it("read-error, without and with a held read", () => {
    const want = { what: "The latest read failed.", cause: READ_CAUSE, next: READ_NEXT, detail: MSG };
    expect(explainSource({ state: "read-error", message: MSG })).toEqual(want);
    expect(explainSource({ state: "read-error", message: MSG, revision: SHA })).toEqual({
      ...want,
      next: `${READ_NEXT} ${HELD}`,
    });
  });

  it("chooses by state, not by reason", () => {
    expect(explainSource({ state: "read-error", reason: "access-denied" })?.what).toBe("The latest read failed.");
    expect(explainSource({ state: "connected", reason: "access-denied" })).toBeUndefined();
  });

  it("shows an unknown state as what happened, with no advice", () => {
    const e = explainSource({ state: "future-state", message: MSG });
    expect(e).toEqual({ what: "future-state", detail: MSG });
    expect(advice(e!)).toBeUndefined();
  });
});

// code, what, cause, next
const CODES: [string, string, string, string][] = [
  ["source-path-missing", "The registered path does not exist at this commit.",
    "The path is misspelled or was moved, or the branch is not the one meant.", "Fix the path or the branch in the registration."],
  ["render-failed", "The manifests could not be rendered.",
    "A file is not valid YAML, or Helm or Kustomize stopped with an error; the location below names it.", "Fix the file shown below."],
  ["render-timeout", "Rendering took too long.", "The render did not finish within the renderer's time limit.",
    "Register a narrower path, or ask your Suiro admin about the limit."],
  ["render-limit", "The source is over a size limit.", "The render, its output or the repository is larger than Suiro accepts.",
    "Register a narrower path, or ask your Suiro admin about the limits."],
  ["remote-resource", "Rendering needs something outside the repository.",
    "A chart dependency not pinned in Chart.lock or outside the allowed repositories, a remote Kustomize base, a plugin or an exec function.",
    "Pin chart dependencies in Chart.lock; keep bases inside the repository."],
  ["chart-dependency-unavailable", "A chart dependency could not be fetched.",
    "The chart repository pinned in Chart.lock did not answer with that version.", "Check the version in Chart.lock still exists."],
  ["symlink-unresolved", "A symbolic link under the path points outside the repository.",
    "A manifest behind the link may be missing from the render.",
    "Replace the link with the file, or point it inside the repository."],
  ["submodule-unread", "A submodule under the path was not read.", "Manifests in the submodule are missing from the render.",
    "Keep the manifests in this repository."],
  ["conflicting-resource", "Two sources define the same object differently.",
    "This source and another produce the same object with different content.",
    "Keep the object in one source; the location below shows this source's copy."],
  ["ip-family-unsupported", "The cluster is IPv6; Suiro models IPv4 only.", "The cluster or VPC uses IPv6 addresses.",
    "Ask your Suiro admin; paths in this source's scope stay unknown while the network is IPv6."],
  ["number-too-large", "A number in the manifests is too large to read exactly.",
    "A field holds a number beyond ±2^53, so the whole read is unusable.", "Fix the value at the location below."],
  ["snapshot-limit", "The read holds more than Suiro accepts.",
    "More objects than the snapshot limit, or larger than the message limit.",
    "Register a narrower path, or ask your Suiro admin about the limit."],
  ["object-invalid", "An object the API server would reject.",
    "A field does not validate, such as a CIDR that does not parse or endPort below port; the location names it.",
    "Fix the field shown; paths in its namespace stay unknown until then."],
  ["analysis-timeout", "The analysis did not finish within its time budget.",
    "The environment needs more work than the budget allows; the detail below gives the budget.",
    "Ask your Suiro admin about the analysis time budget."],
  ["analysis-limit", "An analysis limit was reached; some pairs were not computed.",
    "The detail below names the limit and what the input needed.",
    "Ask your Suiro admin about the limit; the cut pairs show as unknown."],
  ["digest-mismatch", "A read was rejected; the earlier read stays in use.", "Its content did not match its checksum.",
    "If this repeats, tell your Suiro admin."],
  ["contract-version-unknown", "A read was ignored; the earlier read stays in use.",
    "The collector that sent it is a version this server does not know.",
    "Ask your Suiro admin to run matching server and collector versions."],
  ["symlink-skipped", "A symbolic link outside the path was skipped.", "It does not point to a file inside the repository.",
    "Nothing to do unless the render needs it; then it fails on its own."],
  ["namespace-mismatch", "An object uses a namespace other than the registration's.",
    "Its metadata.namespace differs from the registered destination namespace; it is kept in the one it uses.",
    "Fix the namespace in the manifest or in the registration."],
  ["registration-overlap", "Two registrations read the same path or target the same namespace.",
    "The same application may be registered twice.", "Keep one registration per path and namespace."],
  ["registration-namespace-missing", "The cluster has no namespace named in this registration.",
    "The application may be deployed in another namespace than the analysis assumes.",
    "Check the destination namespace in the registration."],
  ["duplicate-resource", "Two sources define the same object identically.", "The object is copied in both repositories.",
    "Keep the object in one source."],
  ["kind-unrecognized", "A Kubernetes kind Suiro does not know was skipped.", "A custom resource without a pod template.",
    "Nothing to do unless it changes what the network allows."],
  ["cluster-read-stale", "The cluster read is too old, so its namespace labels are not used.",
    "Suiro has not read the cluster's namespaces recently.", "Ask your Suiro admin to check the cluster collector."],
  ["expectations-invalid", "An expectation was rejected and is not checked.",
    "The expectations file, or one entry in it, does not validate.", "Fix the entry at the location below."],
];

describe("explainProblem", () => {
  it.each(CODES)("%s", (code, what, cause, next) => {
    expect(explainProblem(problem(code))).toEqual({ what, cause, next, detail: MSG });
  });

  it.each(["future-code", "access-denied"])("shows %s as the code itself, with no advice", (code) => {
    const e = explainProblem(problem(code));
    expect(e).toEqual({ what: code, detail: MSG });
    expect(advice(e)).toBeUndefined();
  });

  it.each<[string, Record<string, unknown>, string]>([
    ["file and line", { origin: { source: "data/store", file: "a/b.yaml", line: 7 } }, `${MSG} · a/b.yaml:7`],
    ["file only", { origin: { source: "data/store", file: "a/b.yaml" } }, `${MSG} · a/b.yaml`],
    ["origin without a file", { origin: { source: "data/store" } }, MSG],
    ["no origin", {}, MSG],
  ])("detail with %s", (_t, extra, detail) => {
    expect(explainProblem(problem("render-failed", extra)).detail).toBe(detail);
    expect(explainProblem(problem("future-code", extra)).detail).toBe(detail);
  });

  describe("source-unread", () => {
    const WHAT = "This source has no complete read yet.";
    it.each<[string, SourceFacts, string, string]>([
      ["access-error, access-denied", { state: "access-error", reason: "access-denied" }, APP_CAUSE, ACCESS_NEXT],
      ["access-error, no reason", { state: "access-error" }, REFUSED, ACCESS_NEXT],
      ["read-error", { state: "read-error" }, READ_CAUSE, READ_NEXT],
      ["connecting", { state: "connecting" }, "Its first read has not finished.", WAIT_NEXT],
    ])("takes cause and next from the record: %s", (_t, source, cause, next) => {
      for (const where of ["overview", "elsewhere"] as const)
        expect(explainProblem(problem("source-unread"), source, where)).toEqual({ what: WHAT, cause, next, detail: MSG });
    });

    it.each<[string, SourceFacts | undefined]>([
      ["no record", undefined],
      ["a connected record", { state: "connected", revision: SHA }],
    ])("falls back with %s", (_t, source) => {
      const want = (next: string) => ({ what: WHAT, cause: FALLBACK_CAUSE, next, detail: MSG });
      expect(explainProblem(problem("source-unread"), source, "overview")).toEqual(
        want("See data/store under What was read below."),
      );
      expect(explainProblem(problem("source-unread"), source, "elsewhere")).toEqual(
        want("See data/store under What was read on Overview."),
      );
      expect(explainProblem(problem("source-unread"), source)).toEqual(
        want("See data/store under What was read on Overview."),
      );
    });
  });

  describe("source-stale", () => {
    const WHAT = "The latest read failed; an earlier read is in use.";
    it.each<[string, SourceFacts, string, string]>([
      ["access-error", { state: "access-error", reason: "access-denied", revision: SHA }, APP_CAUSE, ACCESS_NEXT],
      ["read-error", { state: "read-error", revision: SHA }, READ_CAUSE, READ_NEXT],
    ])("takes the record's error cause and next step: %s", (_t, source, cause, next) => {
      expect(explainProblem(problem("source-stale"), source)).toEqual({
        what: WHAT,
        cause,
        next: `${next} ${HELD}`,
        detail: MSG,
      });
    });

    it.each<[string, SourceFacts | undefined]>([
      ["no record", undefined],
      ["a connected record", { state: "connected", revision: SHA }],
      ["a connecting record", { state: "connecting" }],
    ])("says only what happened with %s", (_t, source) => {
      expect(explainProblem(problem("source-stale"), source)).toEqual({ what: WHAT, detail: MSG });
    });
  });
});

describe("explainFailure", () => {
  it.each(["analysis-timeout", "analysis-limit"])("explains %s", (code) => {
    const [, what, cause, next] = CODES.find((c) => c[0] === code)!;
    expect(explainFailure([problem("render-failed"), problem(code)])).toEqual({ what, cause, next, detail: MSG });
  });

  it("takes the first of the two analysis codes", () => {
    expect(explainFailure([problem("analysis-limit"), problem("analysis-timeout")]).what).toBe(
      "An analysis limit was reached; some pairs were not computed.",
    );
  });

  it.each<[string, AnalysisProblem[]]>([
    ["no problems", []],
    ["no analysis-level problem", [problem("render-failed")]],
  ])("points at the server log with %s", (_t, problems) => {
    const e = explainFailure(problems);
    expect(e).toEqual({ what: IN_LOG });
    expect(advice(e)).toBeUndefined();
  });
});

describe("advice", () => {
  it.each([
    [{ what: "w", cause: "C.", next: "N." }, "C. N."],
    [{ what: "w", cause: "C." }, "C."],
    [{ what: "w", next: "N." }, "N."],
    [{ what: "w", detail: "d" }, undefined],
  ])("%j", (e, want) => {
    expect(advice(e)).toBe(want);
  });
});

describe("no workloads", () => {
  const summary = (inputs: string[], problems: AnalysisProblem[] = [], kinds: string[] = ["internet"]) =>
    ({
      inputs: inputs.map((source) => ({ key: { source }, digest: "sha256:0" })),
      endpoints: kinds.map((kind, i) => ({ key: kind + i, kind, name: kind })),
      problems,
    }) as unknown as AnalysisSummary;

  it("names the read sources, without cluster/ and aws/ ones", () => {
    expect(noWorkloadSources(summary(["aws/prod", "cluster/lab", "data/store", "shop/app"]), levels)).toEqual([
      "data/store",
      "shop/app",
    ]);
  });

  it("names each id once", () => {
    expect(noWorkloadSources(summary(["data/store", "data/store", "shop/app"]), levels)).toEqual([
      "data/store",
      "shop/app",
    ]);
  });

  it.each<[string, string[]]>([
    ["nothing was read", []],
    ["only the cluster and AWS were read", ["cluster/lab", "aws/prod"]],
  ])("is not reported when %s", (_t, inputs) => {
    expect(noWorkloadSources(summary(inputs), levels)).toBeUndefined();
  });

  it("is not reported when there is a workload", () => {
    expect(noWorkloadSources(summary(["data/store"], [], ["internet", "workload"]), levels)).toBeUndefined();
  });

  it.each(["source-unread", "render-failed", "future-code"])("is not reported beside an input problem: %s", (code) => {
    expect(noWorkloadSources(summary(["data/store"], [problem(code)]), levels)).toBeUndefined();
  });

  it.each(["source-stale", "custom-networking", "aws-controller-effect"])("is reported beside %s", (code) => {
    expect(noWorkloadSources(summary(["data/store"], [problem(code)]), levels)).toEqual(["data/store"]);
  });

  it("is not reported beside any problem while the table is missing", () => {
    expect(noWorkloadSources(summary(["data/store"], [problem("source-stale")]), undefined)).toBeUndefined();
    expect(noWorkloadSources(summary(["data/store"]), undefined)).toEqual(["data/store"]);
  });

  it.each<[string[], string]>([
    [["a/x"], "a/x"],
    [["a/x", "b/y"], "a/x and b/y"],
    [["a/x", "b/y", "c/z"], "a/x, b/y and c/z"],
    [["a/x", "b/y", "c/z", "d/w"], "the 4 sources read"],
    [["a/1", "a/2", "a/3", "a/4", "a/5"], "the 5 sources read"],
  ])("sentence for %j", (ids, names) => {
    expect(explainNoWorkloads(ids)).toEqual({
      what: `No workloads were found in ${names}.`,
      cause: "The registered paths hold no workload manifests at this commit.",
      next: "Check the path and the branch in the registration.",
    });
  });
});
