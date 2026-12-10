import type { UseQueryResult } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState, type KeyboardEvent, type MouseEvent } from "react";
import { Link, useLocation } from "react-router";
import { describeError } from "../api/errors";
import type { Environment, EnvironmentList } from "../api/types";
import { CheckIcon, ChevronDownIcon, GridIcon, StatusIcon } from "../components/icons";
import { classify, matchesName, statusLabel } from "../lib/status";
import { environmentPath, readShellState, useDropShellMark, type ShellHistoryState } from "./navigation";

/**
 * The environment switcher of the top bar: a disclosure with a filter and one link per listed environment, in
 * server order. `current` is the environment being shown, undefined when the address names none that exists.
 */
export function EnvironmentSelector({ current, list }: { current: string | undefined; list: UseQueryResult<EnvironmentList> }) {
  const location = useLocation();
  // Open only at the address it was opened on, so a route change closes it. Not the history entry: dropping
  // a mark from the entry replaces it without going anywhere.
  const here = `${location.pathname}${location.search}${location.hash}`;
  const [openAt, setOpenAt] = useState<string | null>(null);
  const open = openAt === here;
  const [filter, setFilter] = useState("");
  const root = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const menuId = useId();

  // Switching environments remounts the shell, so the chosen link asks the new button to take focus. The ask
  // is dropped once served, so Back, Forward or a reload to this entry leaves focus alone.
  const [takeFocus] = useState(() => readShellState(location.state).focusSelector === true);
  const dropMark = useDropShellMark();
  useEffect(() => {
    if (!takeFocus) return;
    button.current?.focus();
    dropMark("focusSelector");
    // Once, at mount: dropping the mark changes `dropMark`.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [takeFocus]);

  useEffect(() => {
    if (!open) return;
    input.current?.focus();
    function onPointerDown(e: Event) {
      if (!root.current?.contains(e.target as Node)) setOpenAt(null);
    }
    document.addEventListener("pointerdown", onPointerDown);
    return () => document.removeEventListener("pointerdown", onPointerDown);
  }, [open]);

  function show() {
    setFilter("");
    setOpenAt(here);
  }

  function choose(e: MouseEvent) {
    if (e.metaKey || e.ctrlKey || e.shiftKey) return;
    setOpenAt(null);
    button.current?.focus();
  }

  function onKeyDown(e: KeyboardEvent) {
    if (!open) {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        show();
      }
      return;
    }
    if (e.key === "Escape") {
      e.preventDefault();
      setOpenAt(null);
      button.current?.focus();
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      const stops = [...(root.current?.querySelectorAll<HTMLElement>("input, a") ?? [])];
      const at = stops.indexOf(document.activeElement as HTMLElement);
      const next = at < 0 ? 0 : at + (e.key === "ArrowDown" ? 1 : -1);
      stops[next]?.focus();
    }
  }

  return (
    // The key handler serves the button, the filter and the links inside.
    <div
      className="shell-selector"
      ref={root}
      onKeyDown={onKeyDown}
      onBlur={(e) => {
        // No related target means a click on something unfocusable; the pointer handler decides that one.
        if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) setOpenAt(null);
      }}
    >
      <button
        ref={button}
        type="button"
        className="shell-select"
        aria-label={current === undefined ? "Select environment" : `Environment ${current}`}
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        title={current}
        onClick={() => (open ? setOpenAt(null) : show())}
      >
        <span className="shell-select-name">{current ?? "Select environment"}</span>
        <ChevronDownIcon />
      </button>
      {open && (
        <div className="shell-menu" id={menuId}>
          <input
            ref={input}
            className="shell-menu-filter"
            type="text"
            aria-label="Filter environments"
            placeholder="Filter environments"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
          <Items list={list} filter={filter} current={current} onChoose={choose} />
          <div className="shell-menu-all">
            <Link className="shell-menu-item" to="/environments" onClick={choose}>
              <GridIcon />
              All environments
            </Link>
          </div>
        </div>
      )}
    </div>
  );
}

function Items(props: {
  list: UseQueryResult<EnvironmentList>;
  filter: string;
  current: string | undefined;
  onChoose: (e: MouseEvent) => void;
}) {
  const { list, filter, current, onChoose } = props;
  // A poll clears the error of a query without data; the last failure stays up until it answers.
  const [lastError, setLastError] = useState<unknown>(list.error);
  if (list.error && list.error !== lastError) setLastError(list.error);

  if (!list.data) {
    return (
      <p className="shell-menu-note">
        {list.errorUpdatedAt > 0 ? describeError(list.error ?? lastError) : "Loading environments…"}
      </p>
    );
  }
  const shown = list.data.items.filter((e) => matchesName(e.name, filter));
  if (shown.length === 0) {
    return filter.trim() === "" ? null : <p className="shell-menu-note">{`No environment matches “${filter.trim()}”.`}</p>;
  }
  return (
    <ul className="shell-menu-list">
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
  return (
    <Link
      className="shell-menu-item"
      to={environmentPath(env.name)}
      state={{ focusSelector: true } satisfies ShellHistoryState}
      aria-current={current ? "page" : undefined}
      title={env.name}
      onClick={onChoose}
    >
      <span className="shell-menu-check">{current && <CheckIcon />}</span>
      <span className="shell-menu-name">{env.name}</span>
      <span className="shell-menu-status">
        <StatusIcon kind={status.kind} />
        {statusLabel(status)}
      </span>
    </Link>
  );
}
