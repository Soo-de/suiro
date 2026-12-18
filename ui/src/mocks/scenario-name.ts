/** The mock scenario to start: the `scenario` query parameter, else the build's configured one, else `default`. */
export function scenarioName(search: string, configured: string | undefined): string {
  return new URLSearchParams(search).get("scenario") || configured || "default";
}
