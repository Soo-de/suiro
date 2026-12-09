import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { AppProviders } from "./app/providers";
import { AppRoutes } from "./app/routes";
import "./theme";

async function main() {
  if (import.meta.env.MODE === "mock") {
    const { startMocking } = await import("./mocks/browser");
    await startMocking();
  }
  createRoot(document.getElementById("root")!).render(
    <AppProviders>
      <BrowserRouter>
        <AppRoutes />
      </BrowserRouter>
    </AppProviders>,
  );
}

void main();
