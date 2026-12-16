import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { formatWhen } from "../src/lib/time";
import { fakeClock, fixture, renderPage, until, type Doc } from "./environments-helpers";
import {
  testOverviewHas,
  testOverviewLacks,
  testOverviewQueryH2,
  testOverviewSection,
  testOverviewSetup,
  testOverviewSquash,
} from "./overview-helpers";

const api = testOverviewSetup();

const result = () => testOverviewSection("Result");
const has = (s: string) => testOverviewHas(s, result());
const lacks = (s: string) => testOverviewLacks(s, result());
const paths = () => screen.queryByRole("img", { name: /^Paths:/ });

async function show(env: string, ready = "Findings") {
  renderPage({ path: "/e/" + env });
  await until(() => has(ready));
}
/** Shows /e/expectations with an edited copy of analysis 2. */
async function showEdited(edit: (a: Doc) => void) {
  const a = fixture("analysis-2");
  edit(a);
  api.setAnalysis(2, a);
  await show("expectations");
}
const finding = (kind: string, status: string, rule: string) => ({
  ...fixture("analysis-2").findings[2],
  kind,
  status,
  rule,
  subject: rule + "-subject",
});

describe("paths", () => {
  it("draws the bar with its label and a legend that links to Paths", async () => {
    await show("cluster-namespaces");
    expect(screen.getByRole("img", { name: "Paths: 56 allow, 6 deny, 0 placement, 2 unknown" })).toBeInTheDocument();
    has("Paths");
    const link = screen.getByRole("link", { name: "56 allow" });
    expect(link).toHaveAttribute("href", "/e/cluster-namespaces/paths?verdict=allow");
    expect(link.closest('[aria-hidden="true"]')).toBeNull();
    expect(screen.queryByRole("link", { name: "0 placement" })).toBeNull();
  });

  it("groups large numbers", async () => {
    const a = fixture("analysis-1");
    a.edges[0].verdicts.allow += 1200;
    api.setAnalysis(1, a);
    await show("cluster-namespaces");
    expect(screen.getByRole("img", { name: "Paths: 1,256 allow, 6 deny, 0 placement, 2 unknown" })).toBeInTheDocument();
  });

  it("says No paths and draws no bar when there are none", async () => {
    api.setAnalysis(3, fixture("analysis-3-no-paths"));
    await show("kinds");
    has("No paths");
    expect(paths()).toBeNull();
  });
});

describe("findings", () => {
  it("none", async () => {
    await show("cluster-namespaces");
    has("Findings · 0");
    has("No findings.");
  });

  it("lists rule, subject and kind", async () => {
    await show("expectations");
    has("Findings · 3");
    has("Rule");
    has("Subject");
    has("Kind");
    for (const [rule, label] of [
      ["payments/api#api-reaches-db", "Matches nothing"],
      ["payments/api#web-misses-port", "Required path · unverifiable"],
      ["payments/api#web-reaches-metrics", "Required path closed"],
    ]) {
      has(`${rule} ${rule} ${label}`);
    }
    expect(lacks("No findings.")).toBe(true);
  });

  it.each([
    ["forbidden", "violated", "Forbidden path open"],
    ["required", "violated", "Required path closed"],
    ["hygiene", "violated", "Hygiene check failed"],
    ["unmatched", "unverifiable", "Matches nothing"],
    ["forbidden", "unverifiable", "Forbidden path · unverifiable"],
    ["required", "unverifiable", "Required path · unverifiable"],
    ["hygiene", "unverifiable", "Hygiene check · unverifiable"],
    ["forbidden", "satisfied", "Forbidden path"],
    ["required", "satisfied", "Required path"],
    ["hygiene", "satisfied", "Hygiene check"],
    ["odd", "violated", "odd"],
  ])("kind %s %s reads %s", async (kind, status, label) => {
    await showEdited((a) => (a.findings = [finding(kind, status, "r/a#one")]));
    has(`r/a#one r/a#one-subject ${label}`);
    if (status === "satisfied") {
      for (const extra of ["unverifiable", `${label} open`, `${label} closed`, `${label} failed`]) {
        expect(lacks(extra)).toBe(true);
      }
    }
  });

  it("shows 20 rows and counts the rest", async () => {
    await showEdited((a) => {
      a.findings = Array.from({ length: 25 }, (_, i) => finding("required", "violated", `r/a#f${100 + i}`));
    });
    has("Findings · 25");
    for (let i = 0; i < 20; i++) has(`r/a#f${100 + i}-subject`);
    for (let i = 20; i < 25; i++) expect(lacks(`r/a#f${100 + i}`)).toBe(true);
    has("and 5 more findings");
  });

  it("exactly 20 rows has no more line", async () => {
    await showEdited((a) => {
      a.findings = Array.from({ length: 20 }, (_, i) => finding("required", "violated", `r/a#f${100 + i}`));
    });
    has("r/a#f119-subject");
    expect(lacks("more findings")).toBe(true);
  });
});

describe("not examined", () => {
  const NOTE = "Allow does not mean traffic works; these parts were not checked.";

  it("lists every value in API order, then the note", async () => {
    await show("cluster-namespaces");
    const lines = [
      "Not examined",
      "Application layer",
      "Cloud network · no cloud layer registered",
      "Host firewall",
      "IPv6 · the model covers IPv4 only",
      "TLS",
      "Some endpoint pairs · no path is computed for them",
      NOTE,
    ].map(testOverviewSquash);
    const text = result();
    let at = 0;
    for (const line of lines) {
      const i = text.indexOf(line, at);
      expect(i, line).toBeGreaterThanOrEqual(0);
      at = i + line.length;
    }
  });

  it("shows an unknown value raw", async () => {
    await showEdited((a) => (a.unexamined = ["quantum-link"]));
    has("quantum-link");
    has(NOTE);
  });

  it("is omitted when the list is empty", async () => {
    await showEdited((a) => (a.unexamined = []));
    expect(lacks("Not examined")).toBe(true);
    expect(lacks(NOTE)).toBe(true);
  });
});

describe("not current", () => {
  const SHA = "abc1234def5678abc1234def5678abc1234def56";
  async function stale(revisions: (string | undefined)[]) {
    fakeClock(new Date(2026, 11, 10, 12, 0, 0));
    api.useList("environments-failed-attempt");
    const a = fixture("analysis-1");
    revisions.forEach((r, i) => (a.inputs[i].revision = r));
    api.setAnalysis(1, a);
    await show("cluster-namespaces");
    return formatWhen(a.createdAt, new Date());
  }

  it("heads a stale result with its age", async () => {
    const when = await stale([]);
    has(`Not current · from ${when}`);
    expect(lacks("commit")).toBe(true);
  });

  it.each([
    ["both inputs on one revision", [SHA, SHA]],
    ["one input with a revision", [SHA, undefined]],
  ])("adds the commit with %s", async (_t, revisions) => {
    const when = await stale(revisions);
    has(`Not current · from ${when} · commit abc1234`);
    expect(lacks("abc1234d")).toBe(true);
  });

  it("omits the commit when the revisions differ", async () => {
    const when = await stale([SHA, "f".repeat(40)]);
    has(`Not current · from ${when}`);
    expect(lacks("commit")).toBe(true);
  });

  it("a current result has no such header", async () => {
    await show("cluster-namespaces");
    expect(lacks("Not current")).toBe(true);
  });

  it.each(["environments-first-failed", "environments-no-analysis"])("no Result section for %s", async (list) => {
    api.useList(list);
    api.setAnalysis(1, fixture("analysis-1-failed"));
    renderPage({ path: "/e/cluster-namespaces" });
    await until(() => testOverviewHas("data/store"));
    expect(testOverviewQueryH2("Result")).toBeNull();
    expect(paths()).toBeNull();
  });
});
