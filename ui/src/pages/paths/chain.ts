/** The words of a path's gate chain: every sentence is built from what `getPathDetail` states, nothing more. */
import type { ClassPair, ClassResult, Endpoint, GateResult, Origin, PathDetail, PathKey, PlacementClass } from "../../api/types";
import { endpointName } from "../../lib/endpoints";
import { formatPorts } from "../../lib/ports";

export type Ends = { source: string; destination: string };
type End = "source" | "destination";

/** The two end names; when they are equal, a listed workload reads "namespace/name". */
export function endNames(key: PathKey, endpoints: ReadonlyMap<string, Endpoint>): Ends {
  const [s, d] = [endpoints.get(key.source), endpoints.get(key.destination)];
  const ends = { source: endpointName(key.source, s), destination: endpointName(key.destination, d) };
  if (ends.source !== ends.destination) return ends;
  const qualified = (e: Endpoint | undefined, name: string) => (e?.kind === "workload" && e.namespace ? `${e.namespace}/${name}` : name);
  return { source: qualified(s, ends.source), destination: qualified(d, ends.destination) };
}

const possessive = (name: string) => `${name}'s`;

/** Why one class pair is blocked, from its blocking steps; undefined when there is none to name. */
function causeOf(result: ClassResult, ends: Ends): string | undefined {
  const blocks = result.gates.filter((g) => g.outcome === "block");
  if (blocks.length === 0) return undefined;
  const [only] = blocks;
  if (blocks.length > 1 || !only) return `blocked at ${blocks.length} steps`;
  if (only.gate.redacted) return "another team's gate blocks it";
  const { layer, type, direction } = only.gate;
  if (layer === "kubernetes" && type === "filter" && direction) {
    const owner = direction === "ingress" ? ends.destination : ends.source;
    return `${possessive(owner)} ${direction} policies have no rule that allows it`;
  }
  return "one step blocks it";
}

function denyAnswer(base: string, ends: Ends, detail?: PathDetail): { text: string; note?: string } {
  const plain = { text: `${base}.` };
  if (!detail) return plain;
  const causes = detail.classes.map((c) => causeOf(c, ends));
  const [first] = causes;
  const note = detail.classes.some(
    (c) => c.gates.some((g) => g.outcome === "block") && c.gates.some((g) => g.outcome === "undetermined"),
  )
    ? "Another step could not be decided, but the block holds either way."
    : undefined;
  const same = first !== undefined && causes.every((c) => c === first);
  return { text: same ? `${base}: ${first}.` : plain.text, ...(note && { note }) };
}

function placementAnswer(base: string, ends: Ends, split: End | undefined, detail?: PathDetail) {
  const to = split === "destination";
  const head = `${base} ${to ? "at" : "from"} some addresses only`;
  const note = split ? `An ipBlock rule covers only part of ${ends[split]}.` : undefined;
  if (!detail) return { text: `${head}.`, ...(note && { note }) };
  const count = (o: string) => detail.classes.filter((c) => c.outcome === o).length;
  const [pass, block, undecided] = [count("pass"), count("block"), count("undetermined")];
  const prep = to ? "to" : "from";
  const rest =
    undecided > 0 ? `blocked ${prep} ${block} and undecided for ${undecided}` : `blocked ${prep} the rest`;
  const text = `${head}: allowed ${prep} ${pass} of ${detail.classes.length} address ranges, ${rest}.`;
  return { text, ...(note && { note }) };
}

/** The answer box sentence for a verdict, with the cause when the detail is there; undefined for other verdicts. */
export function answerOf(
  key: PathKey,
  verdict: string,
  ends: Ends,
  split: End | undefined,
  detail?: PathDetail,
): { text: string; note?: string } | undefined {
  const on = formatPorts(key.ports);
  const { source: s, destination: d } = ends;
  switch (verdict) {
    case "allow":
      return {
        text: `${s} can reach ${d} on ${on}.`,
        note: "No examined gate blocks it. Parts Suiro does not examine could still block it.",
      };
    case "deny":
      return denyAnswer(`${s} cannot reach ${d} on ${on}`, ends, detail);
    case "placement":
      return placementAnswer(`${s} can reach ${d} on ${on}`, ends, split, detail);
    case "unknown":
      return { text: `Suiro cannot tell whether ${s} can reach ${d} on ${on}.` };
    default:
      return undefined;
  }
}

/** The pair the chain starts on: the first blocked one of a placement, the first undetermined of an unknown. */
export function firstPair(detail: PathDetail): number {
  const want = detail.verdict === "placement" ? "block" : detail.verdict === "unknown" ? "undetermined" : undefined;
  if (want === undefined) return 0;
  return Math.max(0, detail.classes.findIndex((c) => c.outcome === want));
}

function classLabel(c: PlacementClass): string {
  const [first, ...more] = c.addresses;
  if (first === undefined) return c.name;
  return more.length > 0 ? `${first} +${more.length} more` : first;
}

/** A class pair in a few words: the split end's class, or both ends' when no end is known to be split. */
export function pairLabel(pair: ClassPair, split: End | undefined): string {
  if (split) return classLabel(pair[split]);
  return `${classLabel(pair.source)} → ${classLabel(pair.destination)}`;
}

/** A line about a chain that cannot be trusted as the verdict's cause; read from the data, never from reason levels. */
export function chainNote(result: ClassResult): string | undefined {
  if (result.gates.length === 0) {
    return result.outcome === "undetermined"
      ? "An analysis limit cut this path off, so its steps were not computed."
      : undefined;
  }
  const outcomes = result.gates.map((g) => g.outcome);
  const all = outcomes.includes("block") ? "block" : outcomes.includes("undetermined") ? "undetermined" : "pass";
  return all === result.outcome
    ? undefined
    : "An input behind this path is incomplete. The chain below is computed from what was read and does not decide the verdict.";
}

const GATE_ID = /^k8s:[^/]+\/([^/]+)\/([^/]+)\/([^/#]+)(?:#(?:ingress|egress))?$/;

/** A gate id in words: "namespace/name" and its kind for a Kubernetes object, anything else as it is. */
export function gateName(id: string): { name: string; kind?: string } {
  const m = GATE_ID.exec(id);
  if (!m) return { name: id };
  return { name: `${m[2]}/${m[3]}`, kind: m[1] === "NetworkPolicy" ? "NetworkPolicy" : m[1] };
}

const OUTCOME_WORD: Record<string, string> = { pass: "Passes", block: "Blocks", undetermined: "Undetermined" };
export const outcomeWord = (outcome: string): string => OUTCOME_WORD[outcome] ?? outcome;

export type StepLine = { gate: string; text?: string; origin?: Origin };
export type StepView = {
  title: string;
  outcome: string;
  deciding: boolean;
  text?: string;
  reason?: string;
  lines: StepLine[];
};

function mappingText(m: NonNullable<GateResult["mappings"]>[number]["mapping"]): string {
  const from = `port ${m.port}${m.name ? ` (${m.name})` : ""}`;
  if (m.targetPort === undefined && m.targetPortName) return `${from} → container port “${m.targetPortName}”`;
  const named = m.targetPortName ? ` (${m.targetPortName})` : "";
  return `${from} → container port ${m.targetPort ?? m.port}${named}`;
}

function ownersText(step: GateResult): string | undefined {
  const names = (step.gate.owners ?? [])
    .filter((o) => o.team)
    .map((o) => (o.application ? `${o.team}/${o.application}` : o.team));
  return names.length > 0 ? `Owned by ${names.join(", ")}.` : undefined;
}

/** One chain step in words; the first matching row of the step table decides its title, text and lines. */
export function stepView(
  step: GateResult,
  pairOutcome: string,
  { detail, ends, enforcement }: { detail: PathDetail; ends: Ends; enforcement: string | undefined },
): StepView {
  const { gate, outcome } = step;
  const base = { outcome, deciding: outcome === pairOutcome, ...(step.reason && { reason: step.reason }) };
  const originOf = (id: string) => detail.gateOrigins?.find((g) => g.id === id)?.origin;
  const members = (): StepLine[] => gate.members.map((m) => ({ gate: m, ...withOrigin(originOf(m)) }));
  const rules = (): StepLine[] =>
    (step.rules ?? []).map((r) => ({ gate: r.gate, ...withOrigin(r.origin ?? originOf(r.gate)) }));
  const hasRules = (step.rules?.length ?? 0) > 0;

  if (gate.redacted) {
    const text = ownersText(step);
    return { ...base, title: "Another team's gate", ...(text && { text }), lines: [] };
  }
  const endpoint = gate.members.find((m) => m.startsWith("endpoint:"));
  if (endpoint) {
    const key = endpoint.slice("endpoint:".length);
    const title =
      key === detail.key.source ? "Source endpoint" : key === detail.key.destination ? "Destination endpoint" : "Endpoint";
    return { ...base, title, lines: [] };
  }
  const kubernetes = gate.layer === "kubernetes";
  if (kubernetes && gate.type === "transform" && (step.mappings?.length ?? 0) > 0 && !step.translatedTo) {
    const lines = (step.mappings ?? []).map((m) => ({
      gate: m.gate,
      text: mappingText(m.mapping),
      ...withOrigin(originOf(m.gate)),
    }));
    return { ...base, title: "Service", lines };
  }
  if (kubernetes && gate.type === "filter" && gate.direction) {
    const title = gate.direction === "ingress" ? "Ingress policy" : "Egress policy";
    const target = gate.direction === "ingress" ? ends.destination : ends.source;
    const noMembers = gate.members.length === 0;
    switch (outcome) {
      case "pass":
        if (hasRules) return { ...base, title, text: "Allowed by", lines: rules() };
        if (noMembers) return { ...base, title, text: `No policy selects ${target}; this step passes.`, lines: [] };
        return {
          ...base,
          title,
          ...(enforcement === "off" && { text: "NetworkPolicy enforcement is off, so this step passes." }),
          lines: members(),
        };
      case "block":
        return { ...base, title, text: `No rule in the policies selecting ${target} allows this path.`, lines: members() };
      case "undetermined":
        if (hasRules) return { ...base, title, text: "Depends on", lines: rules() };
        if (!noMembers) return { ...base, title, text: `Policies selecting ${target}`, lines: members() };
        return { ...base, title, lines: [] };
      default:
        return { ...base, title, lines: members() };
    }
  }
  const title = [gate.layer, gate.type, gate.direction].filter(Boolean).join(" · ");
  return { ...base, title, lines: members() };
}

const withOrigin = (origin: Origin | undefined) => (origin ? { origin } : {});
