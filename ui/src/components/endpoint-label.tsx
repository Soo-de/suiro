import type { Endpoint } from "../api/types";
import { endpointName } from "../lib/endpoints";
import "./status.css";

/** What follows the name: a workload's namespace, a resource's kind, "external" for any network. */
function qualifier(e: Endpoint): string | undefined {
  if (e.kind === "workload") return e.namespace;
  return e.kind === "aws-resource" ? e.resourceKind : "external";
}

/** One endpoint on one line; the full key is in the title and the accessible name. */
export function EndpointLabel({ endpointKey, endpoint }: { endpointKey: string; endpoint: Endpoint | undefined }) {
  const title = endpoint ? endpointKey : `${endpointKey}\nYou do not have access to this endpoint's details.`;
  const note = endpoint ? qualifier(endpoint) : "hidden endpoint";
  return (
    <span className="ui-endpoint" title={title}>
      <span className={endpoint ? "ui-medium" : "ui-endpoint-key"}>{endpointName(endpointKey, endpoint)}</span>
      {note && <span className="ui-muted">{` ${note}`}</span>}
      {endpoint && <span className="ui-sr">{` ${endpointKey}`}</span>}
    </span>
  );
}
