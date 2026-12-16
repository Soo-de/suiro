// Expectations come from the server's reason table (fixtures/reasons.json) and the contract's label rules.
import { describe, expect, it } from "vitest";
import type { AnalysisProblem } from "../src/api/types";
import { explainProblem, reasonLabel } from "../src/lib/reasons";
import { fixture } from "./environments-helpers";

const testSharedCodes = (fixture("reasons").items as { code: string }[]).map((r) => r.code);
const testSharedTitled = testSharedCodes.filter((c) => c !== "access-denied");

const testSharedProblem = (reason: string) =>
  ({ reason, subject: "data/store", message: "collector text" }) as AnalysisProblem;

describe("reasonLabel", () => {
  it("is checked against the whole reason table", () => {
    expect(new Set(testSharedCodes).size).toBe(62);
    expect(testSharedCodes).toContain("access-denied");
  });

  it.each(testSharedCodes)("%s has a short label", (code) => {
    const { label } = reasonLabel(code);
    expect(label.trim()).not.toBe("");
    expect(label.length).toBeLessThanOrEqual(40);
    // A label is a name for the code, not the code echoed back.
    if (code.includes("-")) expect(label).not.toBe(code);
  });

  it.each(testSharedTitled)("%s has a one-sentence title", (code) => {
    const { title } = reasonLabel(code);
    expect(title).toBeDefined();
    expect(title!.trim().length).toBeGreaterThan(1);
    expect(title!.endsWith(".")).toBe(true);
    expect(title).not.toMatch(/\n/);
    expect(title).not.toMatch(/[.!?]\s+[A-Z]/);
  });

  it("gives access-denied a label and no title", () => {
    const got = reasonLabel("access-denied");
    expect(got.label.trim()).not.toBe("");
    expect(got.title).toBeUndefined();
  });

  it.each(["future-code", "another-new-reason"])("returns the unknown code %s as its own label", (code) => {
    expect(reasonLabel(code)).toStrictEqual({ label: code });
  });
});

describe("explainProblem beside the labels", () => {
  it("still shows access-denied as the raw code", () => {
    expect(explainProblem(testSharedProblem("access-denied")).what).toBe("access-denied");
  });

  it.each(testSharedCodes)("%s carries no label field", (code) => {
    expect(explainProblem(testSharedProblem(code))).not.toHaveProperty("label");
    expect(explainProblem(testSharedProblem(code), { state: "read-error" }, "overview")).not.toHaveProperty("label");
  });
});
