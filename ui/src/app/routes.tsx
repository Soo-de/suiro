import { Link, Navigate, Outlet, Route, Routes, useLocation } from "react-router";
import { EnvironmentsPage } from "../pages/environments/environments-page";
import { OverviewPage } from "../pages/overview/overview-page";
import { PathsPage } from "../pages/paths/paths-page";
import { SettingsPage } from "../pages/settings/settings-page";
import { RegisterPanel, useRegisterPanelOpen } from "../registrations/panel";
import { EnvironmentShell } from "../shell/environment-shell";
import { readLastEnvironment } from "../shell/last-environment";
import { environmentPath, type ShellHistoryState } from "../shell/navigation";
import { ErrorBoundary } from "./error-boundary";

export { LAST_ENVIRONMENT_KEY } from "../shell/last-environment";

// `resumed` tells the shell that nobody asked for this environment by name: if it is gone, show the list.
function Home() {
  const last = readLastEnvironment();
  if (last === "") return <Navigate replace to="/environments" />;
  return <Navigate replace to={environmentPath(last)} state={{ resumed: true } satisfies ShellHistoryState} />;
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
        <Route path="/settings" element={<SettingsPage />} />
        <Route path="/e/:environment" element={<EnvironmentShell />}>
          <Route index element={<OverviewPage />} />
          <Route path="paths" element={<PathsPage />} />
        </Route>
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  );
}
