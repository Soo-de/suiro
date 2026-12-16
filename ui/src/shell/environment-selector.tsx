import type { UseQueryResult } from "@tanstack/react-query";
import { useEffect, useState, type MouseEvent } from "react";
import { Link, useLocation } from "react-router";
import { describeError } from "../api/errors";
import type { Environment, EnvironmentList } from "../api/types";
import { CheckIcon, ChevronDownIcon, GridIcon, SearchIcon, StatusIcon } from "../components/icons";
import { usePopover } from "../components/popover";
import { inListOrder } from "../lib/list-order";
import { classify, matchesName, statusLabel } from "../lib/status";
import { useLoadError } from "../lib/use-load-error";
import { readShellState, switchTarget, useDropShellMark, type ShellHistoryState } from "./navigation";

/**
 * The environment switcher of the top bar: a disclosure with a filter and one link per listed environment, in
 * the order of the Environments list. `current` is the environment being shown, undefined when the address names none that exists.
 */
export function EnvironmentSelector({ current, list }: { current: string | undefined; list: UseQueryResult<EnvironmentList> }) {
  const location = useLocation();
  // Open only at the address it was opened on, so a route change closes it. Not the history entry: dropping
  // a mark from the entry replaces it without going anywhere.
  const popover = usePopover({ openOnlyAt: `${location.pathname}${location.search}${location.hash}` });

  // Switching environments remounts the shell, so the chosen link asks the new button to take focus. The ask
  // is dropped once served, so Back, Forward or a reload to this entry leaves focus alone.
  const [takeFocus] = useState(() => readShellState(location.state).focusSelector === true);
  const dropMark = useDropShellMark();
  useEffect(() => {
    if (!takeFocus) return;
    popover.close(true);
    dropMark("focusSelector");
    // Once, at mount: dropping the mark changes `dropMark`.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [takeFocus]);

  function choose(e: MouseEvent) {
    if (e.metaKey || e.ctrlKey || e.shiftKey) return;
    popover.close(true);
  }

  return (
    <div className="shell-selector" {...popover.rootProps}>
      <button
        {...popover.buttonProps}
        type="button"
        className="shell-select"
        aria-label={current === undefined ? "Select environment" : `Environment ${current}`}
        title={current}
      >
        {current === undefined ? (
          <span className="shell-select-name">Select environment</span>
        ) : (
          <>
            <span className="shell-select-label">Environment</span>
            <span className="shell-select-name shell-select-current">{current}</span>
          </>
        )}
        <ChevronDownIcon />
      </button>
      {popover.open && (
        <div className="ui-menu" id={popover.panelId}>
          <Menu list={list} current={current} onChoose={choose} />
        </div>
      )}
    </div>
  );
}

/** The panel's content; it mounts on every opening, so the filter starts empty. */
function Menu(props: {
  list: UseQueryResult<EnvironmentList>;
  current: string | undefined;
  onChoose: (e: MouseEvent) => void;
}) {
  const { list, current, onChoose } = props;
  const [filter, setFilter] = useState("");
  return (
    <>
      <div className="ui-menu-search">
        <SearchIcon />
        <input
          className="ui-menu-filter"
          type="text"
          aria-label="Filter environments"
          placeholder="Filter environments"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
      </div>
      <Items list={list} filter={filter} current={current} onChoose={onChoose} />
      <div className="ui-menu-all">
        <Link className="ui-menu-item" to="/environments" onClick={onChoose}>
          <GridIcon />
          All environments
        </Link>
      </div>
    </>
  );
}

function Items(props: {
  list: UseQueryResult<EnvironmentList>;
  filter: string;
  current: string | undefined;
  onChoose: (e: MouseEvent) => void;
}) {
  const { list, filter, current, onChoose } = props;
  const error = useLoadError(list);
  if (!list.data) {
    return <p className="ui-menu-note">{error !== undefined ? describeError(error) : "Loading environments…"}</p>;
  }
  const shown = inListOrder(list.data.items).filter((e) => matchesName(e.name, filter));
  if (shown.length === 0) {
    return filter.trim() === "" ? null : <p className="ui-menu-note">{`No environment matches “${filter.trim()}”.`}</p>;
  }
  return (
    <ul className="ui-menu-list">
      {shown.map((env) => (
        <li key={env.name}>
          <Item env={env} current={env.name === current} onChoose={onChoose} />
        </li>
      ))}
    </ul>
  );
}

function Item({ env, current, onChoose }: { env: Environment; current: boolean; onChoose: (e: MouseEvent) => void }) {
  const status = classify(env);
  const location = useLocation();
  return (
    <Link
      className="ui-menu-item"
      to={switchTarget(location, env.name)}
      // Only a switch remounts the shell; choosing the shown environment keeps it, and `onChoose` focuses the button.
      state={current ? undefined : ({ focusSelector: true } satisfies ShellHistoryState)}
      aria-current={current ? "page" : undefined}
      title={env.name}
      onClick={onChoose}
    >
      <span className="ui-menu-check">{current && <CheckIcon />}</span>
      <span className="ui-menu-name">{env.name}</span>
      <span className="shell-menu-status">
        <StatusIcon kind={status.kind} />
        {statusLabel(status)}
      </span>
    </Link>
  );
}
