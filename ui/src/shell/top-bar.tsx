import type { UseQueryResult } from "@tanstack/react-query";
import { Link, NavLink, useLocation, useNavigate } from "react-router";
import { usePermissions } from "../app/permissions";
import type { EnvironmentList } from "../api/types";
import { Logo, OverviewIcon, PathsIcon, PlusIcon } from "../components/icons";
import { ModeToggle } from "../components/mode-toggle";
import { SettingsLink } from "../components/settings-link";
import { VersionLabel } from "../components/version-label";
import { focusOpener } from "../registrations/opener";
import { EnvironmentSelector } from "./environment-selector";
import { environmentPath } from "./navigation";

/** The dark bar. Without a `name` (no such environment) there is nothing to register into. */
export function TopBar({ name, list }: { name: string | undefined; list: UseQueryResult<EnvironmentList> }) {
  const { canRegister } = usePermissions();
  const location = useLocation();
  const navigate = useNavigate();
  function openRegister() {
    const search = new URLSearchParams(location.search);
    search.set("register", "details");
    void navigate({ pathname: location.pathname, search: `?${search}` });
  }
  return (
    <header className="shell-bar">
      <Link className="shell-brand" to="/environments" aria-label="Suiro, all environments">
        <Logo size={24} />
        <span className="shell-wordmark" aria-hidden="true">
          <span className="shell-wordmark-latin">suiro</span>
          <span className="shell-wordmark-bar">│</span>
          <span className="shell-wordmark-jp" lang="ja">
            水路
          </span>
        </span>
      </Link>
      <span className="shell-spacer" />
      {canRegister && name !== undefined && (
        <button
          type="button"
          className="shell-register"
          data-register-opener=""
          aria-label="Register an application"
          title="Register an application"
          onClick={(e) => {
            focusOpener(e);
            openRegister();
          }}
        >
          <PlusIcon />
          <span className="shell-register-label">Register an application</span>
        </button>
      )}
      <EnvironmentSelector current={name} list={list} />
    </header>
  );
}

export function SideNav({ name }: { name: string }) {
  return (
    // The version and appearance buttons sit at the column's foot, outside the Pages nav: they are not pages.
    <div className="shell-side">
      <nav className="shell-nav" aria-label="Pages">
        <NavLink to={environmentPath(name)} end>
          <OverviewIcon />
          Overview
        </NavLink>
        <NavLink to={environmentPath(name, "paths")}>
          <PathsIcon />
          Paths
        </NavLink>
      </nav>
      <div className="app-meta shell-nav-meta">
        <VersionLabel />
        <ModeToggle />
        <SettingsLink />
      </div>
    </div>
  );
}
