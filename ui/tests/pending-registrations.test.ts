import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  PENDING_REGISTRATIONS_KEY,
  WAITING_HINT_AFTER_MS,
  addPendingRegistration,
  readPendingRegistrations,
  removePendingRegistrations,
  usePendingRegistrations,
} from "../src/registrations/pending";

const T = "2026-12-09T10:00:00Z";
const put = (v: unknown) => localStorage.setItem(PENDING_REGISTRATIONS_KEY, typeof v === "string" ? v : JSON.stringify(v));
const stored = () => JSON.parse(localStorage.getItem(PENDING_REGISTRATIONS_KEY) ?? "[]") as Record<string, unknown>[];

beforeEach(() => localStorage.clear());
afterEach(() => vi.restoreAllMocks());

describe("pending registrations", () => {
  it("uses the documented key and hint delay", () => {
    expect(PENDING_REGISTRATIONS_KEY).toBe("suiro.pendingRegistrations");
    expect(WAITING_HINT_AFTER_MS).toBe(600_000);
  });

  it("reads an empty storage as []", () => {
    expect(readPendingRegistrations()).toEqual([]);
  });

  it("reads an entry back with all its fields", () => {
    put([{ environment: "a", createdAt: T, application: "team/app" }]);
    expect(readPendingRegistrations()).toEqual([{ environment: "a", createdAt: T, application: "team/app" }]);
  });

  it.each([
    ["invalid JSON", "{nope"],
    ["a non-array", { environment: "a", createdAt: T }],
    ["a string value", '"x"'],
  ])("ignores %s without throwing", (_l, v) => {
    put(v);
    expect(readPendingRegistrations()).toEqual([]);
  });

  it.each([
    ["no environment", { createdAt: T }],
    ["a non-string environment", { environment: 3, createdAt: T }],
    ["an empty environment", { environment: "", createdAt: T }],
    ["an unparsable createdAt", { environment: "a", createdAt: "yesterday-ish" }],
    ["no createdAt", { environment: "a" }],
    ["null", null],
  ])("ignores an entry with %s and keeps valid ones", (_l, bad) => {
    put([bad, { environment: "ok", createdAt: T }]);
    expect(readPendingRegistrations()).toEqual([{ environment: "ok", createdAt: T }]);
  });

  it("keeps only the later of two entries for one environment", () => {
    put([
      { environment: "a", createdAt: T, n: 1 },
      { environment: "b", createdAt: T },
      { environment: "a", createdAt: "2026-12-09T10:05:00Z", n: 2 },
    ]);
    const got = readPendingRegistrations();
    expect(got.filter((e) => e.environment === "a")).toEqual([
      { environment: "a", createdAt: "2026-12-09T10:05:00Z", n: 2 },
    ]);
    expect(got).toHaveLength(2);
  });

  it("add replaces the entry of that environment and leaves the others, unknown fields included", () => {
    put([
      { environment: "a", createdAt: T, old: true },
      { environment: "b", createdAt: T, application: "x/y", extra: { deep: [1] } },
    ]);
    addPendingRegistration({ environment: "a", createdAt: "2026-12-09T11:00:00Z", fresh: 1 });
    const s = stored();
    expect(s.filter((e) => e.environment === "a")).toEqual([
      { environment: "a", createdAt: "2026-12-09T11:00:00Z", fresh: 1 },
    ]);
    expect(s.find((e) => e.environment === "b")).toEqual({
      environment: "b",
      createdAt: T,
      application: "x/y",
      extra: { deep: [1] },
    });
    expect(s).toHaveLength(2);
  });

  it("add to empty storage stores the entry with its unknown fields", () => {
    addPendingRegistration({ environment: "n", createdAt: T, panel: "step3" });
    expect(readPendingRegistrations()).toEqual([{ environment: "n", createdAt: T, panel: "step3" }]);
  });

  it("remove drops every entry of the environment", () => {
    put([
      { environment: "a", createdAt: T },
      { environment: "b", createdAt: T, k: 1 },
      { environment: "a", createdAt: T },
    ]);
    removePendingRegistrations(["a"]);
    expect(stored()).toEqual([{ environment: "b", createdAt: T, k: 1 }]);
  });

  it("remove accepts any iterable", () => {
    put([
      { environment: "a", createdAt: T },
      { environment: "b", createdAt: T },
    ]);
    removePendingRegistrations(new Set(["a", "b"]));
    expect(readPendingRegistrations()).toEqual([]);
  });

  it("removing a name that is not there leaves the stored string byte-identical and writes nothing", () => {
    const raw = '[ {"environment":"a",  "createdAt":"' + T + '"} ]';
    put(raw);
    const set = vi.spyOn(Storage.prototype, "setItem");
    removePendingRegistrations(["zzz"]);
    expect(localStorage.getItem(PENDING_REGISTRATIONS_KEY)).toBe(raw);
    expect(set).not.toHaveBeenCalled();
  });

  it("survives a localStorage that throws", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("quota");
    });
    expect(readPendingRegistrations()).toEqual([]);
    expect(() => addPendingRegistration({ environment: "a", createdAt: T })).not.toThrow();
    expect(() => removePendingRegistrations(["a"])).not.toThrow();
  });
});

describe("usePendingRegistrations", () => {
  it("starts from storage", () => {
    put([{ environment: "a", createdAt: T }]);
    const { result } = renderHook(() => usePendingRegistrations());
    expect(result.current.map((e) => e.environment)).toEqual(["a"]);
  });

  it("re-renders after add and remove in the same tab", () => {
    const { result } = renderHook(() => usePendingRegistrations());
    expect(result.current).toEqual([]);
    act(() => addPendingRegistration({ environment: "a", createdAt: T }));
    expect(result.current.map((e) => e.environment)).toEqual(["a"]);
    act(() => removePendingRegistrations(["a"]));
    expect(result.current).toEqual([]);
  });

  it("re-renders after a storage event for the key once storage has changed", () => {
    const { result } = renderHook(() => usePendingRegistrations());
    put([{ environment: "other-tab", createdAt: T }]);
    act(() => {
      window.dispatchEvent(new StorageEvent("storage", { key: PENDING_REGISTRATIONS_KEY }));
    });
    expect(result.current.map((e) => e.environment)).toEqual(["other-tab"]);
  });

  it("ignores a storage event on another key", () => {
    const { result } = renderHook(() => usePendingRegistrations());
    put([{ environment: "other-tab", createdAt: T }]);
    act(() => {
      window.dispatchEvent(new StorageEvent("storage", { key: "something.else" }));
    });
    expect(result.current).toEqual([]);
  });
});
