import type { PendingRegistration } from "./pending";
import type { FollowedApplication } from "./progress-model";
import { asValues, normalize, type RegisterValues } from "./values";

/** The pending entry of a new environment, carrying the form so another tab can restore it. */
export function pendingEntry(v: RegisterValues, now: Date): PendingRegistration {
  const { environment, valueFiles, ...rest } = normalize(v);
  const values: RegisterValues = { ...rest, valueFiles: valueFiles.join(", ") };
  return { environment, createdAt: now.toISOString(), values };
}

/** The form stored in an entry; only new environments are ever pending. */
export function entryValues(e: PendingRegistration): RegisterValues | undefined {
  const values = asValues(e["values"]);
  return values && { ...values, environmentMode: "new", newEnvironment: e.environment };
}

/** The application these values register, as the progress list follows it. */
export function followOf(v: RegisterValues): FollowedApplication[] {
  const { environment, team, name, repoURL, path, targetRevision } = normalize(v);
  return [{ id: `${environment}/${team}/${name}`, repoURL, path, targetRevision }];
}
