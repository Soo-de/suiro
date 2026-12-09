import { describe, expect, it } from "vitest";
import { formatClock, formatFullTime, formatWhen } from "../src/lib/time";

const local = (y: number, mo: number, d: number, h = 0, mi = 0, s = 0) => new Date(y, mo - 1, d, h, mi, s);
const iso = (...a: Parameters<typeof local>) => local(...a).toISOString();

describe("formatWhen", () => {
  const now = local(2026, 12, 9, 10, 0);

  it.each([
    ["09:14 the same day", iso(2026, 12, 9, 9, 14), "today 09:14"],
    ["00:00 the same day", iso(2026, 12, 9, 0, 0), "today 00:00"],
    ["11:00 the same day (later than now)", iso(2026, 12, 9, 11, 0), "today 11:00"],
    ["the day before", iso(2026, 12, 8, 18, 20), "yesterday 18:20"],
    ["two days before", iso(2026, 12, 7, 23, 59), "7 Dec"],
    ["a later day", iso(2026, 12, 10, 8, 0), "10 Dec"],
    ["another year", iso(2025, 12, 8, 8, 0), "8 Dec 2025"],
  ])("%s", (_l, value, want) => {
    expect(formatWhen(value, now)).toBe(want);
  });

  it("counts yesterday across a year boundary", () => {
    expect(formatWhen(iso(2026, 12, 31, 23, 50), local(2027, 1, 1, 0, 30))).toBe("yesterday 23:50");
  });

  it("returns an unparsable value unchanged", () => {
    expect(formatWhen("not-a-date", now)).toBe("not-a-date");
  });
});

describe("formatFullTime", () => {
  it("writes local time as yyyy-mm-dd hh:mm:ss", () => {
    expect(formatFullTime(iso(2026, 12, 9, 15, 55, 32))).toBe("2026-12-09 15:55:32");
  });
});

describe("formatClock", () => {
  it("pads a Date to hh:mm", () => {
    expect(formatClock(local(2026, 12, 9, 9, 5))).toBe("09:05");
  });
  it("accepts epoch milliseconds", () => {
    expect(formatClock(local(2026, 12, 9, 21, 7).getTime())).toBe("21:07");
  });
});
