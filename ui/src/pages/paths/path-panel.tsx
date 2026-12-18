import type { ReactNode } from "react";
import { Link } from "react-router";
import { ClearIcon } from "../../components/icons";
import { pairText, pathRefText } from "../../lib/open-path";
import type { usePathsUrl } from "./use-paths-url";
import { KEEP_FOCUS } from "./use-panel-focus";
import "./panel.css";

type Url = ReturnType<typeof usePathsUrl>;

/**
 * The frame of the side panel: its tabs when a path is open, the buttons that close it, and the body. `map` says
 * the map is under it, `ports` that a way back to the ranges of the open path's pair belongs in the head.
 */
export function PathPanel(props: { url: Url; tabs: boolean; map: boolean; ports?: boolean; children: ReactNode }) {
  const { url, tabs, map, ports, children } = props;
  const opened = `${url.path ? pathRefText(url.path) : ""}:${url.pair ? pairText(url.pair) : ""}`;
  const tab = (label: string, to: ReturnType<Url["infoTo"]>, current: boolean) => (
    <Link to={to} state={KEEP_FOCUS} className="paths-tab" {...(current && { "aria-current": "true" as const })}>
      {label}
    </Link>
  );
  return (
    <aside className="shell-panel" aria-label="Path details">
      <div className="shell-panel-head">
        {ports && url.path && <Link to={url.pairTo(url.path)}>← All ports</Link>}
        {tabs && (
          <div className="paths-tabs">
            {tab("Details", url.infoTo(false), !url.info)}
            {tab("Info", url.infoTo(true), url.info)}
          </div>
        )}
        <button type="button" className="ui-button paths-back" onClick={url.close}>
          {map ? "Back to map" : "Back to list"}
        </button>
        <button type="button" className="ui-button paths-close" aria-label="Close panel" onClick={url.close}>
          <ClearIcon />
        </button>
      </div>
      <div className="paths-panel-body" key={`${url.info ? "info" : "details"}:${opened}`}>
        {children}
      </div>
    </aside>
  );
}
