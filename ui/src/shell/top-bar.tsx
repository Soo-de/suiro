import { Link, NavLink, useLocation, useNavigate } from "react-router";
import { usePermissions } from "../app/permissions";
import { ChevronDownIcon, Logo, OverviewIcon, PlusIcon } from "../components/icons";

/** The dark bar. Without a `name` (no such environment) there is nothing to register into. */
export function TopBar({ name }: { name: string | undefined }) {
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
        <Logo size={32} />
        <span aria-hidden="true">suiro</span>
      </Link>
      <span className="shell-spacer" />
      {canRegister && name !== undefined && (
        <button type="button" className="shell-register" data-register-opener="" onClick={openRegister}>
          <PlusIcon />
          Register an application
        </button>
      )}
      <button
        type="button"
        className="shell-select"
        aria-label={name === undefined ? "Select environment" : `Environment ${name}`}
        title={name}
      >
        <span className="shell-select-name">{name ?? "Select environment"}</span>
        <ChevronDownIcon />
      </button>
    </header>
  );
}

export function SideNav({ name }: { name: string }) {
  return (
    <nav className="shell-nav" aria-label="Pages">
      <NavLink to={`/e/${encodeURIComponent(name)}`} end>
        <OverviewIcon />
        Overview
      </NavLink>
    </nav>
  );
}
