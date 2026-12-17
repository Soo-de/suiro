import type { Endpoint, Path, PathKey } from "../../api/types";
import { endpointName } from "../../lib/endpoints";
import { pathRef, pathRefText } from "../../lib/open-path";
import { reasonLabel } from "../../lib/reasons";
import { formatCount } from "../../lib/status";

export const pathKeyText = (key: PathKey): string => pathRefText(pathRef(key));

/** "label: explanation" per reason; the label alone for a code this UI does not know. */
export function reasonLines(path: Path): string[] {
  return (path.reasons ?? []).map((code) => {
    const { label, title } = reasonLabel(code);
    return title ? `${label}: ${title}` : label;
  });
}

/** The end whose address classes the outcomes run over: the one with more than one, source first. */
export function splitEnd(key: PathKey, endpoints: ReadonlyMap<string, Endpoint>): "source" | "destination" | undefined {
  return (["source", "destination"] as const).find((end) => (endpoints.get(key[end])?.classes.length ?? 0) > 1);
}

function placementText(path: Path, outcomes: string, endpoints: ReadonlyMap<string, Endpoint>): string {
  const passing = [...outcomes].filter((o) => o === "P").length;
  const split = splitEnd(path.key, endpoints);
  const of = split === undefined ? "" : ` of ${endpointName(path.key[split], endpoints.get(path.key[split]))}`;
  return `Allowed from ${formatCount(passing)} of ${formatCount(outcomes.length)} address ranges${of}`;
}

/** The Why cell of a path and its hover text; undefined when there is nothing to explain. */
export function whyOf(path: Path, endpoints: ReadonlyMap<string, Endpoint>): { text: string; title: string } | undefined {
  const lines = reasonLines(path);
  if (path.verdict === "placement" && path.outcomes) {
    const text = placementText(path, path.outcomes, endpoints);
    return { text, title: lines.join("\n") || text };
  }
  const first = path.reasons?.[0];
  if (first === undefined) return undefined;
  const more = lines.length > 1 ? ` +${lines.length - 1}` : "";
  return { text: `${reasonLabel(first).label}${more}`, title: lines.join("\n") };
}
