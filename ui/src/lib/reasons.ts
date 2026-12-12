/**
 * The one catalog of source and read problems: what happened, the likely cause and the next step, with the
 * collector's message as detail. Levels come from the server's reason table, never from here.
 */
import type { AnalysisProblem, AnalysisSummary } from "../api/types";

export type Explanation = { what: string; cause?: string; next?: string; detail?: string };
export type Levels = ReadonlyMap<string, string>;
export type SourceFacts = { state?: string; reason?: string; message?: string; revision?: string };

type Text = Omit<Explanation, "detail">;

const NOTHING_YET = "Nothing to do yet; this updates on its own.";
const CONNECTING_CAUSE =
  "Suiro has not finished reading this repository since it was registered or changed, or since the server started.";
const ACCESS_NEXT =
  "Install the Suiro GitHub App on the repository, add the repository to the installation, or ask your GitHub admin to resume it.";

const CODES = new Map<string, Text>(
  Object.entries({
    "source-path-missing": {
      what: "The registered path does not exist at this commit.",
      cause: "The path is misspelled or was moved, or the branch is not the one meant.",
      next: "Fix the path or the branch in the registration.",
    },
    "render-failed": {
      what: "The manifests could not be rendered.",
      cause: "A file is not valid YAML, or Helm or Kustomize stopped with an error; the location below names it.",
      next: "Fix the file shown below.",
    },
    "render-timeout": {
      what: "Rendering took too long.",
      cause: "The render did not finish within the renderer's time limit.",
      next: "Register a narrower path, or ask your Suiro admin about the limit.",
    },
    "render-limit": {
      what: "The source is over a size limit.",
      cause: "The render, its output or the repository is larger than Suiro accepts.",
      next: "Register a narrower path, or ask your Suiro admin about the limits.",
    },
    "remote-resource": {
      what: "Rendering needs something outside the repository.",
      cause:
        "A chart dependency not pinned in Chart.lock or outside the allowed repositories, a remote Kustomize base, a plugin or an exec function.",
      next: "Pin chart dependencies in Chart.lock; keep bases inside the repository.",
    },
    "chart-dependency-unavailable": {
      what: "A chart dependency could not be fetched.",
      cause: "The chart repository pinned in Chart.lock did not answer with that version.",
      next: "Check the version in Chart.lock still exists.",
    },
    "symlink-unresolved": {
      what: "A symbolic link under the path points outside the repository.",
      cause: "A manifest behind the link may be missing from the render.",
      next: "Replace the link with the file, or point it inside the repository.",
    },
    "submodule-unread": {
      what: "A submodule under the path was not read.",
      cause: "Manifests in the submodule are missing from the render.",
      next: "Keep the manifests in this repository.",
    },
    "conflicting-resource": {
      what: "Two sources define the same object differently.",
      cause: "This source and another produce the same object with different content.",
      next: "Keep the object in one source; the location below shows this source's copy.",
    },
    "ip-family-unsupported": {
      what: "The cluster is IPv6; Suiro models IPv4 only.",
      cause: "The cluster or VPC uses IPv6 addresses.",
      next: "Ask your Suiro admin; paths in this source's scope stay unknown while the network is IPv6.",
    },
    "number-too-large": {
      what: "A number in the manifests is too large to read exactly.",
      cause: "A field holds a number beyond ±2^53, so the whole read is unusable.",
      next: "Fix the value at the location below.",
    },
    "snapshot-limit": {
      what: "The read holds more than Suiro accepts.",
      cause: "More objects than the snapshot limit, or larger than the message limit.",
      next: "Register a narrower path, or ask your Suiro admin about the limit.",
    },
    "object-invalid": {
      what: "An object the API server would reject.",
      cause: "A field does not validate, such as a CIDR that does not parse or endPort below port; the location names it.",
      next: "Fix the field shown; paths in its namespace stay unknown until then.",
    },
    "analysis-timeout": {
      what: "The analysis did not finish within its time budget.",
      cause: "The environment needs more work than the budget allows; the detail below gives the budget.",
      next: "Ask your Suiro admin about the analysis time budget.",
    },
    "analysis-limit": {
      what: "An analysis limit was reached; some pairs were not computed.",
      cause: "The detail below names the limit and what the input needed.",
      next: "Ask your Suiro admin about the limit; the cut pairs show as unknown.",
    },
    "digest-mismatch": {
      what: "A read was rejected; the earlier read stays in use.",
      cause: "Its content did not match its checksum.",
      next: "If this repeats, tell your Suiro admin.",
    },
    "contract-version-unknown": {
      what: "A read was ignored; the earlier read stays in use.",
      cause: "The collector that sent it is a version this server does not know.",
      next: "Ask your Suiro admin to run matching server and collector versions.",
    },
    "symlink-skipped": {
      what: "A symbolic link outside the path was skipped.",
      cause: "It does not point to a file inside the repository.",
      next: "Nothing to do unless the render needs it; then it fails on its own.",
    },
    "namespace-mismatch": {
      what: "An object uses a namespace other than the registration's.",
      cause: "Its metadata.namespace differs from the registered destination namespace; it is kept in the one it uses.",
      next: "Fix the namespace in the manifest or in the registration.",
    },
    "registration-overlap": {
      what: "Two registrations read the same path or target the same namespace.",
      cause: "The same application may be registered twice.",
      next: "Keep one registration per path and namespace.",
    },
    "registration-namespace-missing": {
      what: "The cluster has no namespace named in this registration.",
      cause: "The application may be deployed in another namespace than the analysis assumes.",
      next: "Check the destination namespace in the registration.",
    },
    "duplicate-resource": {
      what: "Two sources define the same object identically.",
      cause: "The object is copied in both repositories.",
      next: "Keep the object in one source.",
    },
    "kind-unrecognized": {
      what: "A Kubernetes kind Suiro does not know was skipped.",
      cause: "A custom resource without a pod template.",
      next: "Nothing to do unless it changes what the network allows.",
    },
    "cluster-read-stale": {
      what: "The cluster read is too old, so its namespace labels are not used.",
      cause: "Suiro has not read the cluster's namespaces recently.",
      next: "Ask your Suiro admin to check the cluster collector.",
    },
    "expectations-invalid": {
      what: "An expectation was rejected and is not checked.",
      cause: "The expectations file, or one entry in it, does not validate.",
      next: "Fix the entry at the location below.",
    },
    "aws-controller-effect": { what: "A kind that changes what the network allows is outside the model." },
    "workload-kind-unsupported": { what: "A kind creates pods the model does not see." },
  }),
);

/** The text of a source whose latest read failed; undefined in any other state. */
function sourceError({ state, reason, revision }: SourceFacts): Required<Text> | undefined {
  let text: Required<Text>;
  if (state === "access-error") {
    text = {
      what: "Suiro cannot access this repository.",
      cause:
        reason === "access-denied"
          ? "The Suiro GitHub App is not installed on it, its installation does not cover this repository, or the installation is suspended."
          : "GitHub refused access to the repository.",
      next: ACCESS_NEXT,
    };
  } else if (state === "read-error") {
    text = {
      what: "The latest read failed.",
      cause: "The branch or tag may not exist, or the read stopped part way.",
      next: "Check the branch or tag in the registration; the detail below has the collector's message.",
    };
  } else {
    return undefined;
  }
  if (!revision) return text;
  return { ...text, next: `${text.next} The read from commit ${revision.slice(0, 7)} stays in use.` };
}

const withDetail = (text: Text, detail: string | undefined): Explanation => (detail ? { ...text, detail } : text);

/** A missing table or an unknown code counts as input level. */
export function levelOf(levels: Levels | undefined, code: string): string {
  return levels?.get(code) ?? "input";
}

/** Whether a problem with this code explains why a result is partial. */
export function isPartialCause(levels: Levels | undefined, code: string): boolean {
  const level = levelOf(levels, code);
  return level === "input" || level === "partial";
}

/** A source record in words, chosen by its state; undefined when it is read and fine. */
export function explainSource(source: SourceFacts): Explanation | undefined {
  const { state, message, revision } = source;
  if (state === undefined || state === "connected") return undefined;
  const text =
    sourceError(source) ??
    (state === "connecting"
      ? { what: revision ? "Reading again." : "Not read yet.", cause: CONNECTING_CAUSE, next: NOTHING_YET }
      : { what: state });
  return withDetail(text, message);
}

function problemText(problem: AnalysisProblem, source: SourceFacts | undefined, where: "overview" | "elsewhere"): Text {
  const code: string = problem.reason;
  const failed = source && sourceError(source);
  if (code === "source-unread") {
    const what = "This source has no complete read yet.";
    if (failed) return { what, cause: failed.cause, next: failed.next };
    if (source?.state === "connecting") return { what, cause: "Its first read has not finished.", next: NOTHING_YET };
    return {
      what,
      cause: "Its first read has not finished, or every read so far failed.",
      next: `See ${problem.subject} under What was read ${where === "overview" ? "below" : "on Overview"}.`,
    };
  }
  if (code === "source-stale") {
    const what = "The latest read failed; an earlier read is in use.";
    return failed ? { what, cause: failed.cause, next: failed.next } : { what };
  }
  return CODES.get(code) ?? { what: code };
}

/** An analysis problem in words; `source` is the record its subject names. An unknown code is shown as it is. */
export function explainProblem(
  problem: AnalysisProblem,
  source?: SourceFacts,
  where: "overview" | "elsewhere" = "elsewhere",
): Explanation {
  const { file, line } = problem.origin ?? {};
  const at = file && (line ? `${file}:${line}` : file);
  const detail = [problem.message, at].filter(Boolean).join(" · ");
  return withDetail(problemText(problem, source, where), detail);
}

/** Why an analysis failed: its first timeout or limit problem, else where to look. */
export function explainFailure(problems: readonly AnalysisProblem[]): Explanation {
  const known = problems.find((p) => p.reason === "analysis-timeout" || p.reason === "analysis-limit");
  return known ? explainProblem(known) : { what: "The cause is in the server log." };
}

/** The sources to name under "No workloads", each once; undefined when that is not what happened. */
export function noWorkloadSources(summary: AnalysisSummary, levels: Levels | undefined): string[] | undefined {
  if (summary.endpoints.some((e) => e.kind === "workload")) return undefined;
  if (summary.problems.some((p) => levelOf(levels, p.reason) === "input")) return undefined;
  const ids = new Set(
    summary.inputs.map((i) => i.key.source).filter((id) => !id.startsWith("cluster/") && !id.startsWith("aws/")),
  );
  return ids.size > 0 ? [...ids] : undefined;
}

/** Names up to three sources ("a, b and c"), and counts more than that. */
export function explainNoWorkloads(ids: readonly string[]): Explanation {
  const named =
    ids.length > 3
      ? `the ${ids.length} sources read`
      : [ids.slice(0, -1).join(", "), ids.at(-1)].filter(Boolean).join(" and ");
  return {
    what: `No workloads were found in ${named}.`,
    cause: "The registered paths hold no workload manifests at this commit.",
    next: "Check the path and the branch in the registration.",
  };
}

/** Cause and next step as one line; undefined when there is neither. */
export function advice(e: Explanation): string | undefined {
  return [e.cause, e.next].filter(Boolean).join(" ") || undefined;
}
