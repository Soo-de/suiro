import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it } from "vitest";
import { PathsBar } from "../src/components/status";

afterEach(cleanup);

const testPathsCounts = { allow: 56, deny: 6, placement: 0, unknown: 2 };
const testPathsName = "Paths: 56 allow, 6 deny, 0 placement, 2 unknown";
/** The innermost element whose text reads `text`. */
function testPathsLegendItem(text: string): Element {
  const hits = Array.from(document.body.querySelectorAll("*")).filter(
    (e) => (e.textContent ?? "").replace(/\s+/g, "") === text.replace(/\s+/g, ""),
  );
  const el = hits.find((h) => !hits.some((o) => o !== h && h.contains(o)));
  if (!el) throw new Error("no " + text);
  return el;
}

describe("PathsBar legend", () => {
  it.each(["row", "page"] as const)("stays link-free without a legend prop (%s)", (size) => {
    render(<PathsBar counts={testPathsCounts} size={size} />);
    expect(screen.getByRole("img", { name: testPathsName })).toBeInTheDocument();
    expect(screen.queryByRole("link")).toBeNull();
    if (size === "page") expect(testPathsLegendItem("56 allow").closest('[aria-hidden="true"]')).not.toBeNull();
  });

  it("links the items that have a target and marks the selected ones", () => {
    render(
      <MemoryRouter>
        <PathsBar
          counts={testPathsCounts}
          size="page"
          legend={{ to: (v) => (v === "placement" ? undefined : "/t?verdict=" + v), selected: new Set(["deny"] as const) }}
        />
      </MemoryRouter>,
    );
    expect(screen.getByRole("img", { name: testPathsName })).toBeInTheDocument();
    for (const [name, v] of [["56 allow", "allow"], ["6 deny", "deny"], ["2 unknown", "unknown"]] as const) {
      const link = screen.getByRole("link", { name });
      expect(link).toHaveAttribute("href", "/t?verdict=" + v);
      expect(link.closest('[aria-hidden="true"]')).toBeNull();
      if (v === "deny") expect(link).toHaveAttribute("aria-current", "true");
      else expect(link).not.toHaveAttribute("aria-current");
    }
    // The selected item is told apart by an icon, not by color alone.
    const icons = (n: string) => screen.getByRole("link", { name: n }).querySelectorAll("svg").length;
    expect(icons("6 deny")).toBeGreaterThan(icons("56 allow"));
    expect(screen.getAllByRole("link")).toHaveLength(3);
    expect(testPathsLegendItem("0 placement").closest("a")).toBeNull();
  });
});
