import { describe, expect, it } from "vitest";
import { formatPorts, isPortsParam, readPortsInput } from "../src/lib/ports";

describe("isPortsParam", () => {
  it.each(["tcp/0", "tcp/5432", "udp/53", "tcp/30000-32767", "tcp/0-1", "tcp/1-65535"])("accepts %s", (s) => {
    expect(isPortsParam(s)).toBe(true);
  });

  it.each([
    "tcp/99999", "tcp/65536", "tcp/5-5", "tcp/9-3", "tcp/5432-5432", "tcp/05", "tcp/5-", "udp/", "sctp/80",
    "TCP/80", "5432", "tcp/-5", "tcp/+5",
  ])("rejects %s", (s) => {
    expect(isPortsParam(s)).toBe(false);
  });
});

describe("readPortsInput", () => {
  it.each([
    ["5432", "tcp/5432"],
    ["5000-6000", "tcp/5000-6000"],
    [" udp/53 ", "udp/53"],
  ])("reads %j as %s", (input, ports) => {
    expect(readPortsInput(input)).toEqual({ ok: true, ports });
  });

  it("reads an empty value as Any", () => {
    const got = readPortsInput("");
    expect(got.ok).toBe(true);
    expect(got.ok && got.ports).toBeUndefined();
  });

  it.each(["abc", "tcp/99999", "5-5"])("rejects %j", (input) => {
    expect(readPortsInput(input)).toEqual({ ok: false });
  });
});

describe("formatPorts", () => {
  it.each([
    [{ protocol: "tcp", from: 5432, to: 5432 }, "tcp/5432"],
    [{ protocol: "tcp", from: 30000, to: 32767 }, "tcp/30000-32767"],
    [{ protocol: "sctp", from: 9, to: 9 }, "sctp/9"],
  ])("%j", (range, want) => {
    expect(formatPorts(range)).toBe(want);
  });
});
