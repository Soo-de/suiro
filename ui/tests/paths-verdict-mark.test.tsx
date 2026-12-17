import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { VerdictMark } from "../src/components/verdict-mark";
import { VERDICT_DEFINITION, VERDICT_LABEL, VERDICTS, isVerdict } from "../src/lib/verdict";

afterEach(cleanup);

const testPathsDefinitions = {
  allow: "No examined gate blocks this path, from any address of either end. Layers Suiro does not examine could still block it.",
  deny: "A gate blocks this path, from every address of either end. No layer above the network can open it.",
  placement: "Allowed from some addresses of an end and blocked from others. Here this comes from ipBlock rules that cover only part of a network endpoint.",
  unknown: "Suiro could not decide this path: a gate depends on something it could not read or does not model, or an input behind it is incomplete.",
};
const testPathsIcon = (verdict: string): string => {
  const { container, unmount } = render(<VerdictMark verdict={verdict} />);
  const svg = container.querySelector("svg")?.innerHTML ?? "";
  unmount();
  return svg;
};

describe("verdict constants", () => {
  it("has the four verdicts in order, labels and verbatim definitions", () => {
    expect([...VERDICTS]).toEqual(["allow", "deny", "placement", "unknown"]);
    expect(VERDICT_LABEL).toEqual({ allow: "Allow", deny: "Deny", placement: "Placement", unknown: "Unknown" });
    expect(VERDICT_DEFINITION).toEqual(testPathsDefinitions);
    expect(isVerdict("deny")).toBe(true);
    expect(isVerdict("open")).toBe(false);
  });
});

describe("VerdictMark", () => {
  it.each(["allow", "deny", "placement", "unknown"] as const)("shows %s with its label and definition", (v) => {
    const { container } = render(<VerdictMark verdict={v} />);
    const label = { allow: "Allow", deny: "Deny", placement: "Placement", unknown: "Unknown" }[v];
    // The label is real text, so it is the accessible name even where the title is not read.
    expect(screen.getByText(label)).toBeInTheDocument();
    expect(container.textContent).toBe(label);
    expect(container.querySelector(`[title="${testPathsDefinitions[v]}"]`)).not.toBeNull();
    expect(container.querySelector("svg")).not.toBeNull();
  });

  it("draws a different icon per verdict", () => {
    expect(new Set(["allow", "deny", "placement", "unknown"].map(testPathsIcon)).size).toBe(4);
  });

  it("shows an unknown value raw with the ? icon and itself as title", () => {
    const question = testPathsIcon("unknown");
    const { container } = render(<VerdictMark verdict="maybe" />);
    expect(container.textContent).toBe("maybe");
    expect(container.querySelector('[title="maybe"]')).not.toBeNull();
    expect(container.querySelector("svg")?.innerHTML).toBe(question);
  });
});
