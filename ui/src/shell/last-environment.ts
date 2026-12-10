export const LAST_ENVIRONMENT_KEY = "suiro.lastEnvironment";

// Remembering the last environment is a convenience: every access swallows storage errors.

/** The remembered environment; "" when there is none. */
export function readLastEnvironment(): string {
  try {
    return localStorage.getItem(LAST_ENVIRONMENT_KEY) ?? "";
  } catch {
    return "";
  }
}

export function rememberEnvironment(name: string): void {
  try {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, name);
  } catch {
    // Storage unavailable.
  }
}

/** Forgets the remembered environment only when it is `name`. */
export function forgetEnvironment(name: string): void {
  try {
    if (localStorage.getItem(LAST_ENVIRONMENT_KEY) === name) localStorage.removeItem(LAST_ENVIRONMENT_KEY);
  } catch {
    // Storage unavailable.
  }
}
