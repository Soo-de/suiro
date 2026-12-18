import { useEffect, useRef, useState } from "react";
import type { Endpoint, Verdict } from "../../api/types";
import { NAMESPACE_KEYS, type PathFilter } from "../../lib/path-filter";
import { environmentPath } from "../../shell/navigation";
import { EndpointFilter, NamespaceFilter, VerdictFilter } from "./filter-menus";
import { PortField } from "./port-field";
import type { usePathsUrl } from "./use-paths-url";

const NAMESPACE_LABEL = {
  namespace: "Namespace (either end)",
  sourceNamespace: "From namespace",
  destinationNamespace: "To namespace",
};

/**
 * The question row (from where, to where, which port and verdict) and, once asked for or in use, the row that
 * narrows by scope. `unknown` names the endpoint filters whose key the analysis does not have.
 */
export function Filters(props: {
  url: ReturnType<typeof usePathsUrl>;
  environment: string;
  namespaces: readonly { name: string; workloads: number }[];
  endpoints: ReadonlyMap<string, Endpoint>;
  unknown: ReadonlySet<keyof PathFilter>;
  /** The verdicts in effect, when the view has its own default for an empty filter. */
  verdicts?: readonly Verdict[] | undefined;
}) {
  const { url, environment, namespaces, endpoints, unknown } = props;
  const { filter } = url;
  const [open, setOpen] = useState(false);
  // Stays open after its last filter is reset, so the focus keeps its button.
  if (url.scopeSet && !open) setOpen(true);

  const scopeRow = useRef<HTMLDivElement>(null);
  const opened = useRef(false);
  useEffect(() => {
    if (open && opened.current) scopeRow.current?.querySelector("button")?.focus();
    opened.current = false;
  }, [open]);

  const endpoint = (key: "source" | "destination" | "endpoint", label: string) => (
    <EndpointFilter
      label={label}
      start={key === "source"}
      error={unknown.has(key)}
      endpoints={endpoints}
      selected={filter[key]}
      to={(value) => url.to({ [key]: value })}
      overview={environmentPath(environment)}
    />
  );

  return (
    <div className="paths-filters">
      <div className="paths-filter-row">
        {endpoint("source", "Source")}
        <span className="ui-muted" aria-hidden="true">
          →
        </span>
        {endpoint("destination", "Destination")}
        <PortField value={filter.ports} onCommit={(ports) => url.set({ ports })} />
        <div className="paths-filter-tail">
          <VerdictFilter selected={props.verdicts ?? filter.verdict} onSelect={(verdict) => url.set({ verdict })} />
          {!open && (
            <button
              type="button"
              className="ui-button"
              aria-expanded={false}
              onClick={() => {
                opened.current = true;
                setOpen(true);
              }}
            >
              More filters
            </button>
          )}
          {url.hasFilterKeys && (
            <button type="button" className="ui-button paths-clear" onClick={url.clear}>
              Clear filters
            </button>
          )}
        </div>
      </div>
      {filter.source === undefined && filter.destination === undefined && (
        <span className="ui-muted">Pick a source and destination to check one connection.</span>
      )}
      {open && (
        <div className="paths-filter-row" ref={scopeRow}>
          {NAMESPACE_KEYS.map((key) => (
            <NamespaceFilter
              key={key}
              label={NAMESPACE_LABEL[key]}
              namespaces={namespaces}
              selected={filter[key]}
              anyTo={url.to({ [key]: [] })}
              onSelect={(names) => url.set({ [key]: names })}
            />
          ))}
          {endpoint("endpoint", "Endpoint (either end)")}
        </div>
      )}
    </div>
  );
}
