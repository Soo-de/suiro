import { useSyncExternalStore } from "react";

export const PENDING_REGISTRATIONS_KEY = "suiro.pendingRegistrations";
export const WAITING_HINT_AFTER_MS = 600_000;

/** A registration copied in this browser whose environment the server's list does not contain yet. */
export type PendingRegistration = {
  environment: string;
  createdAt: string;
  [field: string]: unknown;
};

function isValid(e: unknown): e is PendingRegistration {
  if (typeof e !== "object" || e === null) return false;
  const { environment, createdAt } = e as Record<string, unknown>;
  return (
    typeof environment === "string" &&
    environment !== "" &&
    typeof createdAt === "string" &&
    !Number.isNaN(new Date(createdAt).getTime())
  );
}

function readRaw(): string | null {
  try {
    return localStorage.getItem(PENDING_REGISTRATIONS_KEY);
  } catch {
    return null;
  }
}

function parse(raw: string | null): PendingRegistration[] {
  if (raw === null) return [];
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    return [];
  }
  if (!Array.isArray(value)) return [];
  const last = new Map<string, PendingRegistration>();
  for (const e of value) {
    if (!isValid(e)) continue;
    last.delete(e.environment); // the later entry takes the later position
    last.set(e.environment, e);
  }
  return [...last.values()];
}

/** Valid entries, the last one per environment; never throws. */
export function readPendingRegistrations(): PendingRegistration[] {
  return parse(readRaw());
}

const listeners = new Set<() => void>();
const notify = () => listeners.forEach((l) => l());

function write(entries: PendingRegistration[]): void {
  try {
    localStorage.setItem(PENDING_REGISTRATIONS_KEY, JSON.stringify(entries));
  } catch {
    return;
  }
  notify();
}

/** Replaces that environment's entry; other entries and their unknown fields are kept. */
export function addPendingRegistration(entry: PendingRegistration): void {
  const rest = readPendingRegistrations().filter((e) => e.environment !== entry.environment);
  write([...rest, entry]);
}

/** Drops every entry of the given environments; writes nothing when none matches. */
export function removePendingRegistrations(environments: Iterable<string>): void {
  const names = new Set(environments);
  const current = readPendingRegistrations();
  const kept = current.filter((e) => !names.has(e.environment));
  if (kept.length === current.length) return;
  write(kept);
}

let cachedRaw: string | null | undefined;
let cachedValue: PendingRegistration[] = [];

// Same raw string, same array: useSyncExternalStore needs a stable snapshot.
function snapshot(): PendingRegistration[] {
  const raw = readRaw();
  if (raw !== cachedRaw) {
    cachedRaw = raw;
    cachedValue = parse(raw);
  }
  return cachedValue;
}

function subscribe(listener: () => void): () => void {
  const onStorage = (e: StorageEvent) => {
    if (e.key === PENDING_REGISTRATIONS_KEY || e.key === null) listener();
  };
  listeners.add(listener);
  window.addEventListener("storage", onStorage);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("storage", onStorage);
  };
}

/** The valid entries, updated after writes in this tab and `storage` events from other tabs. */
export function usePendingRegistrations(): PendingRegistration[] {
  return useSyncExternalStore(subscribe, snapshot, snapshot);
}
