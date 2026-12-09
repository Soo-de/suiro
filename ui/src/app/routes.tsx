import { useEffect, type ReactNode } from "react";
import { Link, Navigate, Route, Routes, useLocation, useParams } from "react-router";
import { ErrorBoundary } from "./error-boundary";

export const LAST_ENVIRONMENT_KEY = "suiro.lastEnvironment";

function readLastEnvironment(): string {
  try {
    return localStorage.getItem(LAST_ENVIRONMENT_KEY) ?? "";
  } catch {
    return "";
  }
}

function Home() {
  const last = readLastEnvironment();
  return <Navigate replace to={last === "" ? "/environments" : `/e/${encodeURIComponent(last)}`} />;
}

function EnvironmentsPage() {
  return (
    <main>
      <h1>Environments</h1>
    </main>
  );
}

function EnvironmentPage() {
  const { environment = "" } = useParams();
  useEffect(() => {
    try {
      localStorage.setItem(LAST_ENVIRONMENT_KEY, environment);
    } catch {
      // Remembering the last environment is a convenience; storage may be unavailable.
    }
  }, [environment]);
  return (
    <main>
      <h1>{environment}</h1>
    </main>
  );
}

function NotFoundPage() {
  return (
    <main>
      <h1>Page not found</h1>
      <Link to="/environments">All environments</Link>
    </main>
  );
}

// Keyed by path so that navigating away from a failed page recovers.
function Page(props: { children: ReactNode }) {
  const { pathname } = useLocation();
  return <ErrorBoundary key={pathname}>{props.children}</ErrorBoundary>;
}

export function AppRoutes() {
  return (
    <Routes>
      <Route path="/" element={<Page><Home /></Page>} />
      <Route path="/environments" element={<Page><EnvironmentsPage /></Page>} />
      <Route path="/e/:environment" element={<Page><EnvironmentPage /></Page>} />
      <Route path="*" element={<Page><NotFoundPage /></Page>} />
    </Routes>
  );
}
