import { useEffect } from "react";
import { Link, Navigate, Outlet, Route, Routes, useLocation, useParams } from "react-router";
import { EnvironmentsPage } from "../pages/environments/environments-page";
import { RegisterPanel, useRegisterPanelOpen } from "../registrations/panel";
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

// Wraps every page; keyed by path so that navigating away from a failed page recovers.
function PageLayout() {
  const { pathname } = useLocation();
  const panelOpen = useRegisterPanelOpen();
  return (
    <>
      <div inert={panelOpen}>
        <ErrorBoundary key={pathname}>
          <Outlet />
        </ErrorBoundary>
      </div>
      <RegisterPanel />
    </>
  );
}

export function AppRoutes() {
  return (
    <Routes>
      <Route element={<PageLayout />}>
        <Route path="/" element={<Home />} />
        <Route path="/environments" element={<EnvironmentsPage />} />
        <Route path="/e/:environment" element={<EnvironmentPage />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  );
}
