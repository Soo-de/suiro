import { Link } from "react-router";
import { GridIcon, Logo } from "../components/icons";

/** The screen for an environment the server does not list: never found, or `removed` since it was seen. */
export function MissingEnvironment({ name, removed }: { name: string; removed: boolean }) {
  const bar = removed ? "shell-missing-bar shell-missing-bar-solid" : "shell-missing-bar";
  return (
    <main className="shell-missing">
      <div className="shell-missing-art" aria-hidden="true">
        <Logo size={72} paper="current" />
        <span className={bar} />
        <span className={bar} />
        <span className={bar} />
      </div>
      <h1>{removed ? "This environment is no longer registered" : `Environment ${name} was not found`}</h1>
      <p>
        {removed
          ? "Its registration was removed. Pick another environment from the list."
          : "Check the address, or pick an environment from the list."}
      </p>
      <Link className="shell-action" to="/environments">
        <GridIcon />
        All environments
      </Link>
    </main>
  );
}
