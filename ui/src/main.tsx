import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { AppProviders } from "./app/providers";
import { AppRoutes } from "./app/routes";
import "./theme";

async function main() {
  let permissions;
  if (import.meta.env.MODE === "mock") {
    const { startMocking } = await import("./mocks/browser");
    await startMocking();
    // Only the mock build can play a viewer; everyone may register until sign-in exists.
    if (new URLSearchParams(window.location.search).get("role") === "viewer") permissions = { canRegister: false };
  }
  createRoot(document.getElementById("root")!).render(
    <AppProviders permissions={permissions}>
      <BrowserRouter basename={import.meta.env.BASE_URL}>
        <AppRoutes />
      </BrowserRouter>
    </AppProviders>,
  );
}

void main();
