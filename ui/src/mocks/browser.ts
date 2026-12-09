import { setupWorker } from "msw/browser";
import { PENDING_REGISTRATIONS_KEY } from "../registrations/pending";
import { scenarios } from "./handlers";

// Gives the waiting scenario its three pending registrations, once: an existing value is never replaced.
function seedWaiting(): void {
  try {
    if (localStorage.getItem(PENDING_REGISTRATIONS_KEY) !== null) return;
    const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
    localStorage.setItem(
      PENDING_REGISTRATIONS_KEY,
      JSON.stringify([
        { environment: "payments-dev", createdAt: ago(0) },
        { environment: "staging-eu", createdAt: ago(3_600_000) },
        { environment: "kinds", createdAt: ago(60_000) },
      ]),
    );
  } catch {
    // Storage may be unavailable; the scenario then simply has no waiting rows.
  }
}

/** Starts the msw worker with the scenario named by `?scenario=` (default `default`). */
export async function startMocking(): Promise<void> {
  const name = new URLSearchParams(window.location.search).get("scenario") ?? "default";
  const handlers = scenarios[name];
  if (!handlers) throw new Error(`unknown mock scenario "${name}"`);
  if (name === "waiting") seedWaiting();
  // Assets and HMR have no handler and must not trigger a warning each.
  await setupWorker(...handlers).start({ onUnhandledFrame: "bypass" });
}
