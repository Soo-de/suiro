import type { Finding } from "../../api/types";

type Label = { text: string; note?: string };

const FINDING_KINDS = new Map([
  ["forbidden", { name: "Forbidden path", violated: "Forbidden path open" }],
  ["required", { name: "Required path", violated: "Required path closed" }],
  ["hygiene", { name: "Hygiene check", violated: "Hygiene check failed" }],
]);

/** A finding's kind and status in words; an unknown kind is returned as it is. */
export function findingLabel(finding: Finding): Label {
  const kind: string = finding.kind;
  const status: string = finding.status;
  if (kind === "unmatched") return { text: "Matches nothing" };
  const words = FINDING_KINDS.get(kind);
  if (!words) return { text: kind };
  if (status === "violated") return { text: words.violated };
  return status === "unverifiable" ? { text: words.name, note: "unverifiable" } : { text: words.name };
}

const UNEXAMINED = new Map<string, Label>([
  ["cloud-layer", { text: "Cloud network", note: "no cloud layer registered" }],
  ["ipv6", { text: "IPv6", note: "the model covers IPv4 only" }],
  ["uncomputed-pairs", { text: "Some endpoint pairs", note: "no path is computed for them" }],
  ["host-firewall", { text: "Host firewall" }],
  ["application", { text: "Application layer" }],
  ["tls", { text: "TLS" }],
]);

export const unexaminedText = (value: string): Label => UNEXAMINED.get(value) ?? { text: value };
