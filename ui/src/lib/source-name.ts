const EXPECTATION = "suiro:core/Expectation/";

/**
 * A source ID, or an expectation ID or key, as a page of `environment` shows it: without the environment the page
 * already names. Anything that does not belong to that environment is returned as it is.
 */
export function sourceName(id: string, environment: string): string {
  const head = id.startsWith(EXPECTATION) ? EXPECTATION : "";
  const rest = id.slice(head.length);
  return rest.startsWith(`${environment}/`) ? head + rest.slice(environment.length + 1) : id;
}
