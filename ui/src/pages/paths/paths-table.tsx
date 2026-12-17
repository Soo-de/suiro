import { useSyncExternalStore } from "react";
import { Link } from "react-router";
import type { Endpoint, Path, PathRef } from "../../api/types";
import { EndpointLabel } from "../../components/endpoint-label";
import { VerdictMark } from "../../components/verdict-mark";
import { ChevronIcon } from "../../components/icons";
import { pathRef, pathRefText } from "../../lib/open-path";
import { formatPorts, isPortsParam } from "../../lib/ports";
import { reasonLabel } from "../../lib/reasons";
import { pathKeyText, whyOf } from "./model";
import { usePathsUrl } from "./use-paths-url";

const SKELETON_ROWS = 8;
// The breakpoint of the card form in paths.css.
const CARDS_QUERY = "(width < 900px)";

function watchCards(onChange: () => void) {
  if (typeof window.matchMedia !== "function") return () => {};
  const query = window.matchMedia(CARDS_QUERY);
  query.addEventListener("change", onChange);
  return () => query.removeEventListener("change", onChange);
}

const cardsNow = () => typeof window.matchMedia === "function" && window.matchMedia(CARDS_QUERY).matches;

export function TableSkeleton() {
  return (
    <div className="paths-skeleton" aria-hidden="true">
      {Array.from({ length: SKELETON_ROWS }, (_, i) => (
        <div key={i} className="paths-skeleton-row">
          <span className="ui-skel" />
        </div>
      ))}
    </div>
  );
}

function Why({ path, endpoints, cards }: { path: Path; endpoints: ReadonlyMap<string, Endpoint>; cards: boolean }) {
  const why = whyOf(path, endpoints);
  // A card has room, and no hover, so it names every reason.
  const all = cards && path.verdict !== "placement" && (path.reasons?.length ?? 0) > 1;
  return (
    <span className="paths-why ui-muted" role="cell" title={why?.title}>
      {all ? path.reasons?.map((code) => reasonLabel(code).label).join(", ") : why?.text}
    </span>
  );
}

/** The paths in the server's order. */
export function PathsTable(props: {
  rows: readonly Path[];
  endpoints: ReadonlyMap<string, Endpoint>;
  open?: PathRef | undefined;
}) {
  const { rows, endpoints, open } = props;
  const { pathTo } = usePathsUrl();
  const openText = open && pathRefText(open);
  const cards = useSyncExternalStore(watchCards, cardsNow);
  return (
    <div className="paths-table" role="table" aria-label="Paths">
      <div className="paths-row paths-head" role="row">
        <span role="columnheader">Source</span>
        <span role="columnheader">Destination</span>
        <span role="columnheader">Destination port</span>
        <span role="columnheader">Verdict</span>
        <span role="columnheader">Why</span>
        <span aria-hidden="true" />
      </div>
      {rows.map((path) => {
        const text = pathKeyText(path.key);
        const ref = pathRef(path.key);
        // A port range the server would not take back (sctp) cannot be opened.
        const openable = isPortsParam(ref.ports);
        const label = <EndpointLabel endpointKey={path.key.source} endpoint={endpoints.get(path.key.source)} />;
        return (
        <div key={text} className="paths-row" role="row">
          <span className="paths-source" role="cell">
            {openable ? (
              <Link
                to={pathTo(ref)}
                className="paths-link"
                data-path={text}
                {...(text === openText && { "aria-current": "true" as const })}
              >
                {label}
                <span className="ui-sr">{` to ${path.key.destination}, ${ref.ports}`}</span>
              </Link>
            ) : (
              label
            )}
          </span>
          <span className="paths-destination" role="cell">
            <EndpointLabel endpointKey={path.key.destination} endpoint={endpoints.get(path.key.destination)} />
          </span>
          <span className="paths-port" role="cell">
            {formatPorts(path.key.ports)}
          </span>
          <span className="paths-verdict" role="cell">
            <VerdictMark verdict={path.verdict} />
          </span>
          <Why path={path} endpoints={endpoints} cards={cards} />
          <span className="paths-chevron" aria-hidden="true">
            {openable && <ChevronIcon />}
          </span>
        </div>
        );
      })}
    </div>
  );
}
