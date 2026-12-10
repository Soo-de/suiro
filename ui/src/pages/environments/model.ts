import type { AnalysisSummary, Environment } from "../../api/types";
import {
  classify,
  countsOf,
  layersOf,
  matchesName,
  statusLabel,
  statusTime,
  totalOf,
  type Counts,
  type LayersCell,
  type StatusKind,
} from "../../lib/status";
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

export type Kind = "waiting" | StatusKind;

export type { Counts, LayersCell };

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
  const base = { name: env.name, kind: c.kind, label: statusLabel(c), time: statusTime(c), couldNotLoad: false };

  if (c.kind === "reading") {
    return {
      ...base,
      attention: false,
      layers: { kind: "none-yet" },
      paths: { kind: "text", text: "No result yet." },
      findings: { kind: "text", text: "Findings not known" },
    };
  }
  if (c.kind === "failed-first") {
    return {
      ...base,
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
      attention: true,
      layers,
      paths: { kind: "text", text: `Last result from ${formatWhen(c.baseline.createdAt, now)}` },
      findings: { kind: "text", text: "—" },
    };
  }

  const common = { ...base, layers };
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
  const n = sum.data.findings.length;
  return {
    ...common,
    attention: c.kind === "partial" || (c.kind === "done" && n > 0),
    paths: totalOf(counts) === 0 ? { kind: "text", text: "No paths" } : { kind: "bar", counts },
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
  return matchesName(row.name, query);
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
