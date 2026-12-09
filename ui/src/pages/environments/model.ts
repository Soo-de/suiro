import type { AnalysisRef, AnalysisSummary, Environment } from "../../api/types";
import { formatWhen } from "../../lib/time";
import { WAITING_HINT_AFTER_MS, type PendingRegistration } from "../../registrations/pending";

export type SummaryState =
  | { status: "pending" }
  | { status: "error" }
  | { status: "success"; data: AnalysisSummary };

export type Filter = "all" | "attention" | "failed" | "waiting";

export const FILTERS: { id: Filter; label: string }[] = [
  { id: "all", label: "All" },
  { id: "attention", label: "Needs attention" },
  { id: "failed", label: "Failed" },
  { id: "waiting", label: "Waiting" },
];

/** An unknown or missing value means All. */
export function parseFilter(value: string | null): Filter {
  return value === "attention" || value === "failed" || value === "waiting" ? value : "all";
}

export type Kind = "waiting" | "reading" | "failed-first" | "failed-older" | "partial" | "done" | "other";

export type Counts = { allow: number; deny: number; placement: number; unknown: number };

export type LayersCell =
  | { kind: "skeleton" }
  | { kind: "none-yet" }
  | { kind: "unknown" }
  | { kind: "known"; kubernetes: boolean; aws: boolean };

export type PathsCell =
  | { kind: "skeleton" }
  | { kind: "dash" }
  | { kind: "text"; text: string; strong?: boolean }
  | { kind: "bar"; counts: Counts };

export type FindingsCell =
  | { kind: "skeleton" }
  | { kind: "empty" }
  | { kind: "text"; text: string }
  | { kind: "count"; count: number }
  | { kind: "dismiss" };

export type Row = {
  name: string;
  kind: Kind;
  /** The status label; the raw status for an unknown value. */
  label: string;
  /** ISO time shown after the label, if any. */
  time?: string;
  /** Done or Partial whose summary failed: the cell reads "Could not load". */
  couldNotLoad: boolean;
  attention: boolean;
  layers: LayersCell;
  paths: PathsCell;
  findings: FindingsCell;
};

export const isFailed = (row: Row) => row.kind === "failed-first" || row.kind === "failed-older";
export const isWaiting = (row: Row) => row.kind === "waiting";

export const HINT_TEXT =
  "Taking longer than expected. The file may have been rejected; check the server log or the pull request.";

/** The D1 kind of a listed environment, with the analysis refs that kind guarantees. */
type Classified =
  | { kind: "reading" }
  | { kind: "failed-first"; attempt: AnalysisRef }
  | { kind: "failed-older"; attempt: AnalysisRef; baseline: AnalysisRef }
  | { kind: "partial" | "done" | "other"; baseline: AnalysisRef };

function classify(env: Environment): Classified {
  const { baseline, latestAttempt } = env;
  if (latestAttempt?.status === "failed") {
    return baseline
      ? { kind: "failed-older", attempt: latestAttempt, baseline }
      : { kind: "failed-first", attempt: latestAttempt };
  }
  if (!baseline) return { kind: "reading" };
  const kind = baseline.status === "partial" ? "partial" : baseline.status === "done" ? "done" : "other";
  return { kind, baseline };
}

function layersOf(data: AnalysisSummary): LayersCell {
  const kubernetes = data.endpoints.some((e) => e.kind === "workload");
  const aws = !data.unexamined.includes("aws-layer");
  return kubernetes || aws ? { kind: "known", kubernetes, aws } : { kind: "unknown" };
}

function countsOf(data: AnalysisSummary): Counts {
  const c: Counts = { allow: 0, deny: 0, placement: 0, unknown: 0 };
  for (const e of data.edges) {
    c.allow += e.verdicts.allow;
    c.deny += e.verdicts.deny;
    c.placement += e.verdicts.placement;
    c.unknown += e.verdicts.unknown;
  }
  return c;
}

/** A row for a pending registration whose environment the server's list does not contain. */
export function waitingRow(entry: PendingRegistration, now: Date): Row {
  const overdue = now.getTime() - new Date(entry.createdAt).getTime() >= WAITING_HINT_AFTER_MS;
  return {
    name: entry.environment,
    kind: "waiting",
    label: "Waiting for registration",
    couldNotLoad: false,
    attention: false,
    layers: { kind: "none-yet" },
    paths: overdue
      ? { kind: "text", text: HINT_TEXT, strong: true }
      : { kind: "text", text: "Not in the server list yet" },
    findings: overdue ? { kind: "dismiss" } : { kind: "empty" },
  };
}

/** One row of the list; `summary` is the state of the baseline's summary request, if there is a baseline. */
export function environmentRow(env: Environment, summary: SummaryState | undefined, now: Date): Row {
  const c = classify(env);
  const base = { name: env.name, kind: c.kind, couldNotLoad: false };

  if (c.kind === "reading") {
    return {
      ...base,
      label: "Reading sources",
      attention: false,
      layers: { kind: "none-yet" },
      paths: { kind: "text", text: "No result yet." },
      findings: { kind: "text", text: "Findings not known" },
    };
  }
  if (c.kind === "failed-first") {
    return {
      ...base,
      label: "Failed",
      time: c.attempt.createdAt,
      attention: true,
      layers: { kind: "none-yet" },
      paths: { kind: "text", text: "No result" },
      findings: { kind: "text", text: "Findings not known" },
    };
  }
  const sum: SummaryState = summary ?? { status: "pending" };
  const layers: LayersCell =
    sum.status === "pending" ? { kind: "skeleton" } : sum.status === "error" ? { kind: "unknown" } : layersOf(sum.data);
  if (c.kind === "failed-older") {
    return {
      ...base,
      label: "Failed",
      time: c.attempt.createdAt,
      attention: true,
      layers,
      paths: { kind: "text", text: `Last result from ${formatWhen(c.baseline.createdAt, now)}` },
      findings: { kind: "text", text: "—" },
    };
  }

  const label = c.kind === "partial" ? "Partial" : c.kind === "done" ? "Done" : c.baseline.status;
  const common = { ...base, label, time: c.baseline.createdAt, layers };
  if (sum.status === "pending") {
    return { ...common, attention: c.kind === "partial", paths: { kind: "skeleton" }, findings: { kind: "skeleton" } };
  }
  if (sum.status === "error") {
    return {
      ...common,
      couldNotLoad: c.kind !== "other",
      attention: c.kind === "partial",
      paths: { kind: "dash" },
      findings: { kind: "text", text: "—" },
    };
  }
  const counts = countsOf(sum.data);
  const total = counts.allow + counts.deny + counts.placement + counts.unknown;
  const n = sum.data.findings.length;
  return {
    ...common,
    attention: c.kind === "partial" || (c.kind === "done" && n > 0),
    paths: total === 0 ? { kind: "text", text: "No paths" } : { kind: "bar", counts },
    findings: { kind: "count", count: n },
  };
}

export function matchesFilter(row: Row, filter: Filter): boolean {
  switch (filter) {
    case "all":
      return true;
    case "attention":
      return row.attention;
    case "failed":
      return isFailed(row);
    case "waiting":
      return isWaiting(row);
  }
}

export function matchesQuery(row: Row, query: string): boolean {
  const q = query.trim().toLowerCase();
  return q === "" || row.name.toLowerCase().includes(q);
}

/** Why the card shows no row although rows exist: a search, or a filter without a search. */
export type NoMatchReason =
  | { kind: "search"; query: string; filter: Filter }
  | { kind: "filter"; filter: Exclude<Filter, "all"> };

/** The reason for an empty card, or null when neither a search nor a filter is active. */
export function noMatchReason(query: string, filter: Filter): NoMatchReason | null {
  const q = query.trim();
  if (q !== "") return { kind: "search", query: q, filter };
  return filter === "all" ? null : { kind: "filter", filter };
}

/** The D3 order: Waiting by name, then Needs attention, then the rest, each group in the given order. */
export function sortRows(rows: Row[]): string[] {
  const waiting = rows.filter(isWaiting).sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  const attention = rows.filter((r) => !isWaiting(r) && r.attention);
  const rest = rows.filter((r) => !isWaiting(r) && !r.attention);
  return [...waiting, ...attention, ...rest].map((r) => r.name);
}

/**
 * Keeps known rows where they were, closes gaps, appends new environments and puts new Waiting rows first.
 * `previous` holds the names in display order; the result holds exactly the names of `rows`.
 */
export function reconcileOrder(previous: string[], rows: Row[]): string[] {
  const byName = new Map(rows.map((r) => [r.name, r]));
  const known = new Set(previous);
  const kept = previous.filter((n) => byName.has(n));
  const fresh = rows.filter((r) => !known.has(r.name));
  const freshWaiting = fresh.filter(isWaiting).map((r) => r.name).sort();
  const freshOthers = fresh.filter((r) => !isWaiting(r)).map((r) => r.name);
  return [...freshWaiting, ...kept, ...freshOthers];
}
