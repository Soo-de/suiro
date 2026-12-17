import type { ReactNode } from "react";
import { Link } from "react-router";
import { ClearIcon } from "../../components/icons";
import { pathRefText } from "../../lib/open-path";
import type { usePathsUrl } from "./use-paths-url";
import { KEEP_FOCUS } from "./use-panel-focus";
import "./panel.css";

type Url = ReturnType<typeof usePathsUrl>;

/** The frame of the side panel: its tabs when a path is open, the buttons that close it, and the body. */
export function PathPanel({ url, tabs, children }: { url: Url; tabs: boolean; children: ReactNode }) {
  const tab = (label: string, to: ReturnType<Url["infoTo"]>, current: boolean) => (
    <Link to={to} state={KEEP_FOCUS} className="paths-tab" {...(current && { "aria-current": "true" as const })}>
      {label}
    </Link>
  );
  return (
    <aside className="shell-panel" aria-label="Path details">
      <div className="shell-panel-head">
        {tabs && (
          <div className="paths-tabs">
            {tab("Details", url.infoTo(false), !url.info)}
            {tab("Info", url.infoTo(true), url.info)}
          </div>
        )}
        <button type="button" className="ui-button paths-back" onClick={url.close}>
          Back to list
        </button>
        <button type="button" className="ui-button paths-close" aria-label="Close panel" onClick={url.close}>
          <ClearIcon />
        </button>
      </div>
      <div className="paths-panel-body" key={`${url.info ? "info" : "details"}:${url.path ? pathRefText(url.path) : ""}`}>
        {children}
      </div>
    </aside>
  );
}
