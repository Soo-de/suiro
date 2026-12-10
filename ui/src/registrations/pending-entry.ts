import type { PendingRegistration } from "./pending";
import type { FollowedApplication } from "./progress-model";
import { EMPTY_VALUES, normalize, type RegisterValues } from "./values";

/** The pending entry of a new environment, carrying the form so another tab can restore it. */
export function pendingEntry(v: RegisterValues, now: Date): PendingRegistration {
  const { environment, valueFiles, ...rest } = normalize(v);
  const values: RegisterValues = { ...rest, valueFiles: valueFiles.join(", ") };
  return { environment, createdAt: now.toISOString(), values };
}

/** `value` as form values when every field has the right type, else undefined. */
export function asValues(value: unknown): RegisterValues | undefined {
  if (typeof value !== "object" || value === null) return undefined;
  const v = value as Record<string, unknown>;
  const texts = Object.keys(EMPTY_VALUES).every((key) => typeof v[key] === "string");
  const mode = v["environmentMode"] === "new" || v["environmentMode"] === "existing";
  const render = v["render"] === "plain" || v["render"] === "kustomize" || v["render"] === "helm";
  return texts && mode && render ? (v as RegisterValues) : undefined;
}

/** The form stored in an entry; only new environments are ever pending. */
export function entryValues(e: PendingRegistration): RegisterValues | undefined {
  const values = asValues(e["values"]);
  return values && { ...values, environmentMode: "new" };
}

/** The application these values register, as the progress list follows it. */
export function followOf(v: RegisterValues): FollowedApplication[] {
  const { team, name, repoURL, path, targetRevision } = normalize(v);
  return [{ id: `${team}/${name}`, repoURL, path, targetRevision }];
}
