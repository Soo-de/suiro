import { useId, useState, type MouseEvent, type ReactNode } from "react";
import { Link, type To } from "react-router";
import type { Endpoint, Verdict } from "../../api/types";
import { EndpointLabel } from "../../components/endpoint-label";
import { CheckIcon, ChevronDownIcon, SearchIcon } from "../../components/icons";
import { usePopover } from "../../components/popover";
import { endpointName } from "../../lib/endpoints";
import { matchesName } from "../../lib/status";
import { VERDICT_DEFINITION, VERDICT_LABEL, VERDICTS } from "../../lib/verdict";

type Close = () => void;

/** A filter's button, naming its current value, and the menu it opens; `close` also focuses the button. */
function FilterMenu(props: {
  label: string;
  value: string;
  start?: boolean;
  error?: boolean;
  children: (close: Close) => ReactNode;
}) {
  const { label, value, start, error, children } = props;
  const popover = usePopover();
  return (
    <div className="paths-filter" {...popover.rootProps}>
      <button
        {...popover.buttonProps}
        type="button"
        className={`ui-button paths-filter-button${error ? " paths-filter-error" : ""}`}
        aria-label={`${label}: ${value}`}
        title={value}
      >
        <span className="ui-muted">{label}</span>
        <span className="paths-filter-value">{value}</span>
        <ChevronDownIcon />
      </button>
      {popover.open && (
        <div className={start ? "ui-menu ui-menu-start" : "ui-menu"} id={popover.panelId}>
          {children(() => popover.close(true))}
        </div>
      )}
    </div>
  );
}

function Search({ label, value, onChange }: { label: string; value: string; onChange: (value: string) => void }) {
  return (
    <div className="ui-menu-search">
      <SearchIcon />
      <input
        className="ui-menu-filter"
        type="text"
        aria-label={label}
        placeholder={label}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
    </div>
  );
}

/** One choice of a single-valued menu: a link to the address that has it. */
function Choice({ to, current, close, children }: { to: To; current: boolean; close: Close; children: ReactNode }) {
  function choose(e: MouseEvent) {
    if (e.metaKey || e.ctrlKey || e.shiftKey) return;
    close();
  }
  return (
    <Link className="ui-menu-item" to={to} aria-current={current ? "true" : undefined} onClick={choose}>
      <span className="ui-menu-check">{current && <CheckIcon />}</span>
      {children}
    </Link>
  );
}

/** A checkbox named by `name` alone, with `note` as its description. */
function Option(props: { name: string; note: string; checked: boolean; onChange: () => void }) {
  const { name, note, checked, onChange } = props;
  const id = useId();
  return (
    <label className="ui-menu-item paths-option">
      <input
        type="checkbox"
        checked={checked}
        onChange={onChange}
        aria-labelledby={`${id}-name`}
        aria-describedby={`${id}-note`}
      />
      <span className="paths-option-text">
        <span id={`${id}-name`}>{name}</span>
        <span id={`${id}-note`} className="ui-muted">
          {note}
        </span>
      </span>
    </label>
  );
}

function NamespaceList(props: {
  namespaces: readonly { name: string; workloads: number }[];
  selected: readonly string[];
  anyTo: To;
  onSelect: (names: string[]) => void;
  close: Close;
}) {
  const { namespaces, selected, anyTo, onSelect, close } = props;
  const [filter, setFilter] = useState("");
  const shown = namespaces.filter((n) => matchesName(n.name, filter));
  const toggled = (name: string) =>
    selected.includes(name) ? selected.filter((n) => n !== name) : [...selected, name].sort();
  return (
    <>
      <Search label="Filter namespaces" value={filter} onChange={setFilter} />
      <div className="ui-menu-list">
        <Choice to={anyTo} current={selected.length === 0} close={close}>
          Any
        </Choice>
        {shown.map((n) => (
          <Option
            key={n.name}
            name={n.name}
            note={`${n.workloads} ${n.workloads === 1 ? "workload" : "workloads"}`}
            checked={selected.includes(n.name)}
            onChange={() => onSelect(toggled(n.name))}
          />
        ))}
      </div>
      {shown.length === 0 && <p className="ui-menu-note">{`No namespace matches “${filter.trim()}”.`}</p>}
    </>
  );
}

/** A multi-choice of namespaces; every tick is written and the menu stays open. */
export function NamespaceFilter(props: {
  label: string;
  namespaces: readonly { name: string; workloads: number }[];
  selected: readonly string[];
  anyTo: To;
  onSelect: (names: string[]) => void;
}) {
  const { label, ...list } = props;
  const [first, ...rest] = list.selected;
  const value = first === undefined ? "Any" : rest.length > 0 ? `${first} +${rest.length}` : first;
  return (
    <FilterMenu label={label} value={value} start>
      {(close) => <NamespaceList {...list} close={close} />}
    </FilterMenu>
  );
}

/** Network endpoints first, in the server's order, then workloads by namespace and name. */
function inMenuOrder(endpoints: readonly Endpoint[]): Endpoint[] {
  const network = endpoints.filter((e) => e.kind !== "workload");
  const workloads = endpoints
    .filter((e) => e.kind === "workload")
    .sort((a, b) => (a.namespace ?? "").localeCompare(b.namespace ?? "") || a.name.localeCompare(b.name));
  return [...network, ...workloads];
}

function EndpointList(props: {
  endpoints: ReadonlyMap<string, Endpoint>;
  selected: string | undefined;
  to: (key: string | undefined) => To;
  overview: string;
  close: Close;
}) {
  const { endpoints, selected, to, overview, close } = props;
  const [filter, setFilter] = useState("");
  const shown = inMenuOrder([...endpoints.values()]).filter((e) =>
    [e.name, e.namespace ?? "", e.kind, e.key].some((text) => matchesName(text, filter)),
  );
  return (
    <>
      <Search label="Filter endpoints" value={filter} onChange={setFilter} />
      <div className="ui-menu-list">
        <Choice to={to(undefined)} current={selected === undefined} close={close}>
          Any
        </Choice>
        {shown.map((e) => (
          <Choice key={e.key} to={to(e.key)} current={e.key === selected} close={close}>
            <EndpointLabel endpointKey={e.key} endpoint={e} />
          </Choice>
        ))}
      </div>
      {shown.length === 0 && <p className="ui-menu-note">{`No endpoint matches “${filter.trim()}”.`}</p>}
      <div className="ui-menu-all">
        <p className="ui-menu-note">
          Not listed? <Link to={overview}>See what was read on Overview</Link>
        </p>
      </div>
    </>
  );
}

export function EndpointFilter(props: {
  label: string;
  start?: boolean;
  error: boolean;
  endpoints: ReadonlyMap<string, Endpoint>;
  selected: string | undefined;
  to: (key: string | undefined) => To;
  overview: string;
}) {
  const { label, start, error, ...list } = props;
  const value = list.selected === undefined ? "Any" : endpointName(list.selected, list.endpoints.get(list.selected));
  return (
    <FilterMenu label={label} value={value} start={start ?? false} error={error}>
      {(close) => <EndpointList {...list} close={close} />}
    </FilterMenu>
  );
}

export function VerdictFilter(props: { selected: readonly Verdict[]; onSelect: (verdicts: Verdict[]) => void }) {
  const { selected, onSelect } = props;
  const chosen = VERDICTS.filter((v) => selected.includes(v));
  const value = chosen.length === 0 ? "Any" : chosen.map((v) => VERDICT_LABEL[v]).join(", ");
  return (
    <FilterMenu label="Verdict" value={value}>
      {() => (
        <div className="ui-menu-list">
          {VERDICTS.map((v) => (
            <Option
              key={v}
              name={VERDICT_LABEL[v]}
              note={VERDICT_DEFINITION[v]}
              checked={selected.includes(v)}
              onChange={() => onSelect(VERDICTS.filter((other) => selected.includes(other) !== (other === v)))}
            />
          ))}
        </div>
      )}
    </FilterMenu>
  );
}
