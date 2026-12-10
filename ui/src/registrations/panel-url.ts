export type RegisterStep = "details" | "files" | "status";

export const REGISTER_PARAM = "register",
  REGISTER_ENV_PARAM = "environment";

const STEPS: readonly string[] = ["details", "files", "status"];

/** The panel's part of the URL; `step` is null when the value names no step. */
export function readRegisterUrl(p: URLSearchParams): {
  open: boolean;
  step: RegisterStep | null;
  environment: string | null;
} {
  const value = p.get(REGISTER_PARAM);
  return {
    open: value !== null,
    step: value !== null && STEPS.includes(value) ? (value as RegisterStep) : null,
    environment: p.get(REGISTER_ENV_PARAM) || null,
  };
}

/** The search string ("?…", or "" when empty) with the panel at `to`, or closed when null; other params are kept. */
export function registerSearch(p: URLSearchParams, to: { step: RegisterStep; environment?: string } | null): string {
  const next = new URLSearchParams(p);
  next.delete(REGISTER_PARAM);
  next.delete(REGISTER_ENV_PARAM);
  if (to) {
    next.append(REGISTER_PARAM, to.step);
    if (to.environment) next.append(REGISTER_ENV_PARAM, to.environment);
  }
  const search = next.toString();
  return search === "" ? "" : `?${search}`;
}
