import type { Endpoint, Path, PathKey } from "../../api/types";
import { endpointName } from "../../lib/endpoints";
import { formatPorts } from "../../lib/ports";
import { reasonLabel } from "../../lib/reasons";
import { formatCount } from "../../lib/status";

export const pathKeyText = (key: PathKey): string => `${key.source} → ${key.destination} : ${formatPorts(key.ports)}`;

/** "label: explanation" per reason; the label alone for a code this UI does not know. */
export function reasonLines(path: Path): string[] {
  return (path.reasons ?? []).map((code) => {
    const { label, title } = reasonLabel(code);
    return title ? `${label}: ${title}` : label;
  });
}

function placementText(path: Path, outcomes: string, endpoints: ReadonlyMap<string, Endpoint>): string {
  const passing = [...outcomes].filter((o) => o === "P").length;
  // The classes belong to the end that has more than one.
  const split = [path.key.source, path.key.destination].find((key) => (endpoints.get(key)?.classes.length ?? 0) > 1);
  const of = split === undefined ? "" : ` of ${endpointName(split, endpoints.get(split))}`;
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
