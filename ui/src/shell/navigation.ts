import { useCallback } from "react";
import { useLocation, useNavigate, type To } from "react-router";
import { keepPathFilters } from "../lib/path-filter";

/**
 * Marks the shell reads from a history entry. `resumed`: the entry is the redirect from "/", nobody asked for
 * the environment by name. `focusSelector`: the entry was chosen in the environment selector.
 */
export type ShellHistoryState = { resumed?: true; focusSelector?: true };

/** The shell's marks of a history entry; none for state the shell did not write. */
export function readShellState(state: unknown): ShellHistoryState {
  if (typeof state !== "object" || state === null) return {};
  const { resumed, focusSelector } = state as Record<string, unknown>;
  return { ...(resumed === true && { resumed }), ...(focusSelector === true && { focusSelector }) };
}

/** An environment's page besides its Overview. */
export type EnvironmentPage = "paths";

/** The address of one of an environment's pages, its Overview by default. */
export const environmentPath = (name: string, page?: EnvironmentPage): string =>
  `/e/${encodeURIComponent(name)}${page ? `/${page}` : ""}`;

/** The page a pathname shows; undefined for an Overview or any other address. */
export const pageOf = (pathname: string): EnvironmentPage | undefined =>
  /^\/e\/[^/]+\/paths\/?$/.test(pathname) ? "paths" : undefined;

/**
 * Where switching to another environment leads from `location`: its Paths page with the same filters from a Paths
 * address, else its Overview.
 */
export function switchTarget(location: { pathname: string; search: string }, name: string): To {
  if (pageOf(location.pathname) !== "paths") return environmentPath(name);
  return { pathname: environmentPath(name, "paths"), search: keepPathFilters(location.search) };
}

/**
 * Removes one mark from the current history entry, keeping its address. The browser keeps history state
 * across a reload and Back/Forward, so a mark meant for one arrival is dropped once it has been used.
 */
export function useDropShellMark(): (mark: keyof ShellHistoryState) => void {
  const location = useLocation();
  const navigate = useNavigate();
  return useCallback(
    (mark) => {
      const rest = readShellState(location.state);
      if (!rest[mark]) return;
      delete rest[mark];
      const { pathname, search, hash } = location;
      void navigate({ pathname, search, hash }, { replace: true, state: Object.keys(rest).length > 0 ? rest : null });
    },
    [location, navigate],
  );
}
