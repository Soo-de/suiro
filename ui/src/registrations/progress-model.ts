import type { ApiError } from "../api/errors";
import type { AnalysisStatus, AnalysisSummary, EnvironmentList, RegisteredSource, SourceList } from "../api/types";
import {
  advice,
  explainNoWorkloads,
  explainProblem,
  explainSource,
  isPartialCause,
  levelOf,
  type Levels,
} from "../lib/reasons";
import { sourceName } from "../lib/source-name";
import { formatWhen } from "../lib/time";
import { WAITING_HINT_AFTER_MS } from "./pending";

/** An application whose progress is followed; `id` is its source ID. */
export type FollowedApplication = { id: string; repoURL: string; path: string; targetRevision: string };

export type StepId = "registered" | "reading" | "analyzing" | "result";
export type StepState = "done" | "current" | "warning" | "next";

export type SourceRow = {
  id: string;
  repoURL: string;
  path: string;
  targetRevision: string;
  status: "not-listed" | "unknown" | "connecting" | "read" | "access-error" | "read-error";
  revision?: string;
  readAt?: string;
  state?: string;
  reason?: string;
  message?: string;
};

export type Progress = {
  steps: { id: StepId; state: StepState; notes: string[] }[];
  /** The environment is in the last successful environment list. */
  listed: boolean;
  /** The instant every time in the notes was formatted against. */
  now: Date;
  /** The latest list request failed while earlier list data is still shown. */
  stale: boolean;
  finished: boolean;
  late: boolean;
  result?: { id: number; status: AnalysisStatus; createdAt: string };
  applications?: number;
  rows: SourceRow[];
  listError?: ApiError;
  sourcesError?: ApiError;
};

type Input = {
  environment: string;
  list?: EnvironmentList;
  listError?: ApiError;
  sources?: SourceList;
  sourcesStatus: "idle" | "loading" | "ok" | "not-found" | "error";
  sourcesError?: ApiError;
  summary?: AnalysisSummary | undefined;
  summaryStatus: "idle" | "loading" | "ok" | "error";
  follow: FollowedApplication[];
  since?: string;
  now: Date;
  /** Absent while the reason table is not there; every code then counts as input level. */
  levels?: Levels | undefined;
};

const RESULT_WORDS: Record<AnalysisStatus, string> = {
  done: "Done",
  partial: "Partial",
  failed: "Failed",
  no_preview: "No preview",
};

function rowOf(source: RegisteredSource): SourceRow {
  const { id, repoURL, path, targetRevision, state, revision, readAt, reason, message } = source;
  const status =
    state === "access-error" || state === "read-error"
      ? state
      : state === "connected" || (state === undefined && revision !== undefined)
        ? "read"
        : "connecting";
  return {
    id,
    repoURL,
    path,
    targetRevision,
    status,
    ...(revision !== undefined && { revision }),
    ...(readAt !== undefined && { readAt }),
    ...(state !== undefined && { state }),
    ...(reason !== undefined && { reason }),
    ...(message !== undefined && { message }),
  };
}

/** The followed applications as rows; with nothing followed, every source of the environment. */
function rowsOf(input: Input, listed: boolean): SourceRow[] {
  const items = listed && input.sourcesStatus === "ok" ? (input.sources?.items ?? []) : [];
  if (input.follow.length === 0) return items.map(rowOf);
  const unread = listed && input.sourcesStatus === "error" ? "unknown" : "not-listed";
  return input.follow.map((app) => {
    const source = items.find((s) => s.id === app.id);
    return source ? rowOf(source) : { ...app, status: unread };
  });
}

// The analysis used the application's target-branch read (not a pull-request read).
const usedInput = (summary: AnalysisSummary, id: string) =>
  summary.inputs.some((i) => i.key.source === id && i.key.pullRequest === undefined);

// An analysis covers an application when it used its target-branch read or reports a problem about it.
const covers = (summary: AnalysisSummary, id: string) =>
  usedInput(summary, id) || summary.problems.some((p) => p.subject === id);

function resultNotes(input: Input, status: AnalysisStatus, createdAt: string): string[] {
  const notes = [`${RESULT_WORDS[status]} · ${formatWhen(createdAt, input.now)}`];
  if (input.summaryStatus === "error") return [...notes, "Details of the analysis are not available."];
  const { summary, levels } = input;
  if (!summary) return notes;
  if (status === "partial" || status === "failed") {
    const causes = input.follow.flatMap((app) => {
      const p = summary.problems.find((x) => x.subject === app.id && isPartialCause(levels, x.reason));
      if (!p) return [];
      const e = explainProblem(p, input.sources?.items.find((s) => s.id === app.id), "elsewhere", input.environment);
      return [`${sourceName(app.id, input.environment)} · ${e.what}`, advice(e), e.detail].filter((note) => note !== undefined);
    });
    if (causes.length > 0) notes.push(...causes);
    else if (status === "partial") notes.push("Some inputs were not usable; the environment shows which.");
    else notes.push("The analysis did not finish; the environment shows why.");
  }
  if (status === "done" || status === "partial") {
    for (const app of input.follow) {
      const read = usedInput(summary, app.id) && !summary.endpoints.some((e) => e.kind === "workload" && e.source === app.id);
      // An input-level problem already says why nothing came out of this application.
      if (!read || summary.problems.some((p) => p.subject === app.id && levelOf(levels, p.reason) === "input")) continue;
      const e = explainNoWorkloads([sourceName(app.id, input.environment)]);
      notes.push(e.what, ...[advice(e)].filter((note) => note !== undefined));
    }
  }
  return notes;
}

const IDS: StepId[] = ["registered", "reading", "analyzing", "result"];

/**
 * Where a registration stands, from the server's answers alone. `finished` is true once an analysis that covers
 * every followed application exists; `late` only while Registered has been current for 10 minutes since `since`.
 */
export function progressOf(input: Input): Progress {
  const { environment, follow, sourcesStatus } = input;
  const env = input.list?.items.find((e) => e.name === environment);
  const listed = env !== undefined;
  const items = sourcesStatus === "ok" ? input.sources?.items : undefined;
  const rows = rowsOf(input, listed);
  const base = {
    rows,
    listed,
    now: input.now,
    stale: input.listError !== undefined && input.list !== undefined,
    finished: false,
    late: false,
    ...(items && listed && { applications: items.length }),
    ...(input.listError && { listError: input.listError }),
    ...(input.sourcesError && { sourcesError: input.sourcesError }),
  };
  // `current` is the index of the first step that is not done.
  const steps = (current: number, state: StepState, ...notes: string[]): Progress["steps"] =>
    IDS.map((id, i) => ({
      id,
      state: i < current ? "done" : i === current ? state : "next",
      notes: i === current ? notes : [],
    }));
  // Late only once the server has answered without the registration; a pending answer is not that.
  const answered = listed ? sourcesStatus === "ok" || sourcesStatus === "not-found" : input.list !== undefined;
  const unregistered = (note: string): Progress => ({
    ...base,
    steps: steps(0, "current", note),
    late:
      answered && input.since !== undefined && input.now.getTime() - Date.parse(input.since) >= WAITING_HINT_AFTER_MS,
  });

  if (!listed || sourcesStatus === "not-found") {
    return unregistered(`Waiting for the server to list ${environment}.`);
  }
  if (sourcesStatus === "error") {
    return { ...base, steps: steps(1, "current", "Source status is not available right now.") };
  }
  const missing = follow.filter((app) => !items?.some((s) => s.id === app.id));
  if (missing.length > 0) {
    return unregistered(`${environment} is listed; waiting for the server to list ${missing.map((a) => sourceName(a.id, environment)).join(", ")}.`);
  }

  const ref = env.latestAttempt ?? env.baseline;
  const summary = input.summaryStatus === "ok" ? input.summary : undefined;
  const covered =
    ref !== undefined &&
    (follow.length === 0 || input.summaryStatus === "error" || (!!summary && follow.every((a) => covers(summary, a.id))));
  if (ref && covered) {
    const notes = resultNotes({ ...input, summary }, ref.status, ref.createdAt);
    return {
      ...base,
      finished: true,
      result: { id: ref.id, status: ref.status, createdAt: ref.createdAt },
      steps: IDS.map((id) => ({ id, state: "done", notes: id === "result" ? notes : [] })),
    };
  }

  const broken = rows.filter((r) => r.status === "access-error" || r.status === "read-error");
  if (broken.length > 0) {
    const named = broken.flatMap((r) =>
      [`${sourceName(r.id, environment)} · ${explainSource(r)?.what}`, r.message].filter((note) => note !== undefined),
    );
    const them = broken.length > 1 ? "them" : "it";
    return { ...base, steps: steps(1, "warning", ...named, `The analysis runs without ${them}.`) };
  }
  if (items?.length === 0 && follow.length === 0) {
    const note = "No application is registered in this environment. It is analyzed once one is.";
    return { ...base, steps: steps(1, "warning", note) };
  }
  if (rows.length > 0 && rows.every((r) => r.status === "read")) {
    return { ...base, steps: steps(2, "current", "The sources are read; Suiro is analyzing them.") };
  }
  return { ...base, steps: steps(1, "current", "Suiro is reading the sources listed below.") };
}
