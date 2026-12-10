import { Link } from "react-router";
import { GridIcon, Logo } from "../components/icons";

// The frame draws the torii at scale 1.05 in a 64 px box; Logo draws it at 0.72, so the Logo is enlarged to match
// and centred on that box by the stylesheet.
const TORII_LOGO_SIZE = (64 * 1.05) / 0.72;
const BAR_WIDTHS = [56, 72, 88];

/** The screen for an environment the server does not list: never found, or `removed` since it was seen. */
export function MissingEnvironment({ name, removed }: { name: string; removed: boolean }) {
  const bar = removed ? "shell-missing-bar shell-missing-bar-solid" : "shell-missing-bar";
  return (
    <main className="shell-missing">
      <div className="shell-missing-art" aria-hidden="true">
        <Logo className="shell-missing-logo" size={TORII_LOGO_SIZE} paper="current" />
        <svg className="shell-missing-bars" width="96" height="92" viewBox="0 0 96 92">
          {BAR_WIDTHS.map((width, i) => (
            <rect key={width} className={bar} x={(96 - width) / 2} y={58 + 12 * i} width={width} height="6" rx="3" />
          ))}
        </svg>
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
