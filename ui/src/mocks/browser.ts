import { setupWorker } from "msw/browser";
import { scenarios } from "./handlers";

/** Starts the msw worker with the scenario named by `?scenario=` (default `default`). */
export async function startMocking(): Promise<void> {
  const name = new URLSearchParams(window.location.search).get("scenario") ?? "default";
  const handlers = scenarios[name];
  if (!handlers) throw new Error(`unknown mock scenario "${name}"`);
  await setupWorker(...handlers).start();
}
