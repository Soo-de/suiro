import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Navigate, Outlet, useLocation, useParams } from "react-router";
import { environmentsQuery } from "../api/queries";
import type { Environment, EnvironmentList } from "../api/types";
import { forgetEnvironment, readLastEnvironment, rememberEnvironment } from "./last-environment";
import { MissingEnvironment } from "./missing-environment";
import { readShellState, useDropShellMark } from "./navigation";
import { SideNav, TopBar } from "./top-bar";
import "./shell.css";

export type ShellContext = { name: string; env: Environment | undefined; list: UseQueryResult<EnvironmentList> };

/** The frame around every page of one environment; it decides whether that environment exists. */
export function EnvironmentShell() {
  const { environment = "" } = useParams();
  // Keyed by name: what was seen or remembered belongs to one environment.
  return <Shell key={environment} name={environment} />;
}

function Shell({ name }: { name: string }) {
  const location = useLocation();
  const list = useQuery(environmentsQuery());
  const env = list.data?.items.find((e) => e.name === name);
  const missing = list.data !== undefined && env === undefined;

  // Both are fixed at mount: the redirect from "/" and the memory as it was before this visit changed it.
  const [resumed] = useState(() => readShellState(location.state).resumed === true);
  const [wasRemembered] = useState(() => readLastEnvironment() === name);
  const [seen, setSeen] = useState(false);
  if (env && !seen) setSeen(true);

  const listed = env !== undefined;
  // A cached list may predate the environment's removal, so only a successful answer writes the memory.
  useEffect(() => {
    if (listed && list.isSuccess) rememberEnvironment(name);
  }, [listed, list.isSuccess, list.dataUpdatedAt, name]);

  // The browser keeps history state across a reload, which must behave like a direct link. So the mark is
  // dropped once the environment is known to exist.
  const dropMark = useDropShellMark();
  useEffect(() => {
    if (listed) dropMark("resumed");
  }, [listed, dropMark]);

  const removed = missing && (seen || wasRemembered);
  const redirect = missing && resumed && !seen;
  useEffect(() => {
    if (removed || redirect) forgetEnvironment(name);
  }, [removed, redirect, name]);

  if (redirect) return <Navigate replace to="/environments" />;

  return (
    <div className="shell">
      <TopBar name={missing ? undefined : name} list={list} />
      <div className="shell-body">
        {missing ? (
          <MissingEnvironment name={name} removed={removed} />
        ) : (
          <>
            <SideNav name={name} />
            <main className="shell-main">
              <Outlet context={{ name, env, list } satisfies ShellContext} />
            </main>
          </>
        )}
      </div>
    </div>
  );
}
