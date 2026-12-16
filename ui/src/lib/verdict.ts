import type { Verdict } from "../api/types";

export const VERDICTS: readonly Verdict[] = ["allow", "deny", "placement", "unknown"];

export const isVerdict = (s: string): s is Verdict => (VERDICTS as readonly string[]).includes(s);

export const VERDICT_LABEL: Record<Verdict, string> = {
  allow: "Allow",
  deny: "Deny",
  placement: "Placement",
  unknown: "Unknown",
};

export const VERDICT_DEFINITION: Record<Verdict, string> = {
  allow:
    "No examined gate blocks this path, from any address of either end. Layers Suiro does not examine could still block it.",
  deny: "A gate blocks this path, from every address of either end. No layer above the network can open it.",
  placement:
    "Allowed from some addresses of an end and blocked from others. Here this comes from ipBlock rules that cover only part of a network endpoint.",
  unknown:
    "Suiro could not decide this path: a gate depends on something it could not read or does not model, or an input behind it is incomplete.",
};
