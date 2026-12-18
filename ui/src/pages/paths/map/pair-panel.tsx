import type { Ref } from "react";
import { Link } from "react-router";
import type { Endpoint, Path } from "../../../api/types";
import { VerdictMark } from "../../../components/verdict-mark";
import { endpointName } from "../../../lib/endpoints";
import { pathRef, type Pair } from "../../../lib/open-path";
import { formatPorts } from "../../../lib/ports";
import { ChainSkeleton } from "../path-details";
import type { usePathsUrl } from "../use-paths-url";

/**
 * The port ranges of one pair, each a way to its gate chain. `paths` are all paths of the map, undefined until
 * loaded; `loading` is false when they will not arrive.
 */
export function PairPanel(props: {
  url: ReturnType<typeof usePathsUrl>;
  pair: Pair;
  paths: readonly Path[] | undefined;
  loading: boolean;
  endpoints: ReadonlyMap<string, Endpoint>;
  heading: Ref<HTMLHeadingElement>;
}) {
  const { url, pair, paths, loading, endpoints, heading } = props;
  const name = (key: string) => endpointName(key, endpoints.get(key));
  const rows = paths?.filter((p) => p.key.source === pair.source && p.key.destination === pair.destination);
  return (
    <>
      <h2 ref={heading} tabIndex={-1} className="paths-heading">
        {`${name(pair.source)} → ${name(pair.destination)}`}
      </h2>
      {!rows && loading && <ChainSkeleton />}
      {rows?.length === 0 && <p>No paths between these two in this view.</p>}
      {rows !== undefined && rows.length > 0 && (
        <>
          <ul className="map-ranges">
            {rows.map((row) => (
              <li key={formatPorts(row.key.ports)}>
                <Link to={url.pathTo(pathRef(row.key))}>
                  <span className="paths-mono">{formatPorts(row.key.ports)}</span>
                  <VerdictMark verdict={row.verdict} />
                </Link>
              </li>
            ))}
          </ul>
          <Link to={url.listTo({ source: pair.source, destination: pair.destination })}>List these paths</Link>
        </>
      )}
    </>
  );
}
