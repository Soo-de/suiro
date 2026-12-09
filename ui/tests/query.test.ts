import { describe, expect, it } from "vitest";
import type { ApiError } from "../src/api/errors";
import { createQueryClient } from "../src/api/query";

type RetryFn = (failureCount: number, error: unknown) => boolean;

describe("createQueryClient", () => {
  const defaults = createQueryClient().getDefaultOptions().queries ?? {};
  const retry = defaults.retry as RetryFn;
  const unreachable: ApiError = { kind: "unreachable" };
  const notFound: ApiError = { kind: "http", status: 404, problem: { code: "analysis-not-found" } };

  it("retries unreachable up to 2 times", () => {
    expect(typeof retry).toBe("function");
    expect(retry(0, unreachable)).toBe(true);
    expect(retry(1, unreachable)).toBe(true);
    expect(retry(2, unreachable)).toBe(false);
  });

  it("never retries http 4xx", () => {
    for (const status of [400, 404, 409, 410]) {
      expect(retry(0, { kind: "http", status })).toBe(false);
    }
    expect(retry(0, notFound)).toBe(false);
  });

  it("does not refetch on window focus", () => {
    expect(defaults.refetchOnWindowFocus).toBe(false);
  });

  it("does not poll in a hidden tab", () => {
    expect(defaults.refetchIntervalInBackground).toBe(false);
  });

  it("returns an independent client each call", () => {
    expect(createQueryClient()).not.toBe(createQueryClient());
  });
});
