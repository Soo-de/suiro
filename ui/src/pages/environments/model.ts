import type { AnalysisSummary, Environment } from "../../api/types";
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
  failed: boolean;
  waiting: boolean;
  layers: LayersCell;
  paths: PathsCell;
  findings: FindingsCell;
};

export const HINT_TEXT =
  "Taking longer than expected. The file may have been rejected; check the server log or the pull request.";

function kindOf(env: Environment): Kind {
  if (env.latestAttempt?.status === "failed") return env.baseline ? "failed-older" : "failed-first";
  if (!env.baseline) return "reading";
  if (env.baseline.status === "partial") return "partial";
  if (env.baseline.status === "done") return "done";
  return "other";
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

export function findingsText(n: number): string {
  return n === 0 ? "No open findings" : n === 1 ? "1 finding" : `${n.toLocaleString("en-US")} findings`;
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
    failed: false,
    waiting: true,
    layers: { kind: "none-yet" },
    paths: overdue
      ? { kind: "text", text: HINT_TEXT, strong: true }
      : { kind: "text", text: "Not in the server list yet" },
    findings: overdue ? { kind: "dismiss" } : { kind: "empty" },
  };
}

/** One row of the list; `summary` is the state of the baseline's summary request, if there is a baseline. */
export function environmentRow(env: Environment, summary: SummaryState | undefined, now: Date): Row {
  const kind = kindOf(env);
  const base = { name: env.name, kind, couldNotLoad: false, waiting: false };
  const sum: SummaryState = summary ?? { status: "pending" };

  if (kind === "reading") {
    return {
      ...base,
      label: "Reading sources",
      attention: false,
      failed: false,
      layers: { kind: "none-yet" },
      paths: { kind: "text", text: "No result yet." },
      findings: { kind: "text", text: "Findings not known" },
    };
  }
  if (kind === "failed-first") {
    return {
      ...base,
      label: "Failed",
      time: env.latestAttempt!.createdAt,
      attention: true,
      failed: true,
      layers: { kind: "none-yet" },
      paths: { kind: "text", text: "No result" },
      findings: { kind: "text", text: "Findings not known" },
    };
  }
  const layers: LayersCell =
    sum.status === "pending" ? { kind: "skeleton" } : sum.status === "error" ? { kind: "unknown" } : layersOf(sum.data);
  if (kind === "failed-older") {
    return {
      ...base,
      label: "Failed",
      time: env.latestAttempt!.createdAt,
      attention: true,
      failed: true,
      layers,
      paths: { kind: "text", text: `Last result from ${formatWhen(env.baseline!.createdAt, now)}` },
      findings: { kind: "text", text: "—" },
    };
  }

  const baseline = env.baseline!;
  const label = kind === "partial" ? "Partial" : kind === "done" ? "Done" : baseline.status;
  const common = { ...base, label, time: baseline.createdAt, failed: false, layers };
  if (sum.status === "pending") {
    return { ...common, attention: kind === "partial", paths: { kind: "skeleton" }, findings: { kind: "skeleton" } };
  }
  if (sum.status === "error") {
    return {
      ...common,
      couldNotLoad: kind === "partial" || kind === "done",
      attention: kind === "partial",
      paths: { kind: "dash" },
      findings: { kind: "text", text: "—" },
    };
  }
  const counts = countsOf(sum.data);
  const total = counts.allow + counts.deny + counts.placement + counts.unknown;
  const n = sum.data.findings.length;
  return {
    ...common,
    attention: kind === "partial" || (kind === "done" && n > 0),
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
      return row.failed;
    case "waiting":
      return row.waiting;
  }
}

export function matchesQuery(row: Row, query: string): boolean {
  const q = query.trim().toLowerCase();
  return q === "" || row.name.toLowerCase().includes(q);
}

/** The D3 order: Waiting by name, then Needs attention, then the rest, each group in the given order. */
export function sortRows(rows: Row[]): string[] {
  const waiting = rows.filter((r) => r.waiting).sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  const attention = rows.filter((r) => !r.waiting && r.attention);
  const rest = rows.filter((r) => !r.waiting && !r.attention);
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
  const freshWaiting = fresh.filter((r) => r.waiting).map((r) => r.name).sort();
  const freshOthers = fresh.filter((r) => !r.waiting).map((r) => r.name);
  return [...freshWaiting, ...kept, ...freshOthers];
}
