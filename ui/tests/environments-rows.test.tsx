import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { formatFullTime, formatWhen } from "../src/lib/time";
import { cellText, fixture, flat, notFound404, problem500, renderPage, row, text, until, setupApi, waitList } from "./environments-helpers";

const api = setupApi();

const IMG = "img";
const layers = (name: string) => within(row(name)).getByRole(IMG, { name: /^(Layers|No layers)/ }).getAttribute("aria-label");
const pathsImg = (name: string) => within(row(name)).queryByRole(IMG, { name: /^Paths:/ });

async function show(path = "/environments") {
  renderPage({ path });
  await waitList();
}

describe("row link", () => {
  it("links each default row to /e/<name>, named from the full name, without target", async () => {
    await show();
    for (const name of ["cluster-namespaces", "expectations", "kinds"]) {
      const link = within(row(name)).getByRole("link", { name: (n) => n.startsWith(name) });
      expect(link).toHaveAttribute("href", "/e/" + name);
      expect(link).not.toHaveAttribute("target");
    }
  });

  it("encodes the name in the href", async () => {
    const list = fixture("environments");
    list.items[0].name = "lab one";
    api.setList(list);
    await show();
    const link = within(row("lab one")).getByRole("link");
    expect(link).toHaveAttribute("href", "/e/lab%20one");
  });

  it("opens the environment on click", async () => {
    await show();
    await userEvent.click(within(row("kinds")).getByRole("link"));
    expect(await screen.findByRole("heading", { level: 1, name: "Overview" })).toBeInTheDocument();
  });
});

describe("last analysis", () => {
  it("shows Done / Partial with the baseline time", async () => {
    await show();
    const list = fixture("environments").items as { name: string; baseline: { createdAt: string } }[];
    const want: Record<string, string> = { "cluster-namespaces": "Done", expectations: "Done", kinds: "Partial" };
    for (const it of list) {
      const li = row(it.name);
      expect(within(li).getByText(want[it.name]!)).toBeInTheDocument();
      expect(flat(li)).toContain("· " + formatWhen(it.baseline.createdAt, new Date()));
      const t = li.querySelector("time")!;
      expect(t).toHaveAttribute("datetime", it.baseline.createdAt);
      expect(t).toHaveAttribute("title", formatFullTime(it.baseline.createdAt));
    }
  });

  it("failed attempt: Failed with the attempt time", async () => {
    api.setList(fixture("environments-failed-attempt"));
    await show();
    const li = row("cluster-namespaces");
    expect(within(li).getByText("Failed")).toBeInTheDocument();
    expect(flat(li)).toContain("· " + formatWhen("2026-12-09T16:10:00Z", new Date()));
    expect(li.querySelector("time")).toHaveAttribute("datetime", "2026-12-09T16:10:00Z");
  });

  it("first analysis failed: Failed", async () => {
    api.setList(fixture("environments-first-failed"));
    await show();
    expect(within(row("cluster-namespaces")).getByText("Failed")).toBeInTheDocument();
  });

  it("no analysis: Reading sources without a time", async () => {
    api.setList(fixture("environments-no-analysis"));
    await show();
    const li = row("cluster-namespaces");
    expect(within(li).getByText("Reading sources")).toBeInTheDocument();
    expect(li.querySelector("time")).toBeNull();
  });
});

describe("layers", () => {
  it("default: Kubernetes only", async () => {
    await show();
    expect(layers("cluster-namespaces")).toBe("Layers: Kubernetes");
  });

  it("Kubernetes and AWS when cloud-layer is not unexamined", async () => {
    const a = fixture("analysis-1");
    a.unexamined = a.unexamined.filter((u: string) => u !== "cloud-layer");
    api.setAnalysis(1, a);
    await show();
    await until(() => expect(layers("cluster-namespaces")).toBe("Layers: Kubernetes, AWS"));
  });

  it("not known with no workload endpoint and cloud-layer unexamined", async () => {
    const a = fixture("analysis-1");
    a.endpoints = a.endpoints.filter((e: { kind: string }) => e.kind !== "workload");
    api.setAnalysis(1, a);
    await show();
    await until(() => expect(layers("cluster-namespaces")).toBe("Layers not known"));
  });

  it("AWS only with no workload endpoint and no cloud-layer", async () => {
    const a = fixture("analysis-1");
    a.endpoints = a.endpoints.filter((e: { kind: string }) => e.kind !== "workload");
    a.unexamined = a.unexamined.filter((u: string) => u !== "cloud-layer");
    api.setAnalysis(1, a);
    await show();
    await until(() => expect(layers("cluster-namespaces")).toBe("Layers: AWS"));
  });

  it.each(["environments-no-analysis", "environments-first-failed"])("%s: No layers yet", async (name) => {
    api.setList(fixture(name));
    await show();
    expect(layers("cluster-namespaces")).toBe("No layers yet");
  });

  it("failed attempt: layers from the baseline, analysis 25 never requested", async () => {
    api.setList(fixture("environments-failed-attempt"));
    await show();
    await until(() => expect(layers("cluster-namespaces")).toBe("Layers: Kubernetes"));
    expect(api.analysisCalls(25)).toBe(0);
  });

  it("first-failed requests no analysis at all", async () => {
    api.setList(fixture("environments-first-failed"));
    await show();
    expect(api.analysisCalls()).toBe(0);
  });
});

describe("paths", () => {
  it("cluster-namespaces: label and legend", async () => {
    await show();
    const li = row("cluster-namespaces");
    expect(pathsImg("cluster-namespaces")).toHaveAttribute("aria-label", "Paths: 56 allow, 6 deny, 0 placement, 2 unknown");
    for (const t of ["56 allow", "6 deny", "0 placement", "2 unknown"]) expect(within(li).getByText(t)).toBeInTheDocument();
  });

  it("kinds: label", async () => {
    await show();
    expect(pathsImg("kinds")).toHaveAttribute("aria-label", "Paths: 24 allow, 0 deny, 0 placement, 66 unknown");
  });

  it("a partial analysis with no edges says No paths", async () => {
    api.setList(fixture("environments-partial"));
    api.setAnalysis(3, fixture("analysis-3-no-paths"));
    await show();
    expect(within(row("kinds")).getByText("No paths")).toBeInTheDocument();
    expect(pathsImg("kinds")).toBeNull();
  });

  it("uses en-US thousands separators", async () => {
    const a = fixture("analysis-1");
    a.edges = [{ ...a.edges[0], verdicts: { allow: 12345, deny: 0, placement: 0, unknown: 0 } }];
    api.setAnalysis(1, a);
    await show();
    const li = row("cluster-namespaces");
    await until(() => within(li).getByText("12,345 allow"));
    expect(pathsImg("cluster-namespaces")).toHaveAttribute("aria-label", expect.stringContaining("12,345 allow"));
  });

  it("failed attempt with a baseline: last result note, no bar", async () => {
    api.setList(fixture("environments-failed-attempt"));
    await show();
    const li = row("cluster-namespaces");
    const when = formatWhen(fixture("environments-failed-attempt").items[0].baseline.createdAt, new Date());
    expect(within(li).getByText("Last result from " + when)).toBeInTheDocument();
    expect(pathsImg("cluster-namespaces")).toBeNull();
  });

  it("first-failed: No result; no-analysis: No result yet.", async () => {
    api.setList(fixture("environments-first-failed"));
    await show();
    expect(within(row("cluster-namespaces")).getByText("No result")).toBeInTheDocument();
  });

  it("no analysis: No result yet.", async () => {
    api.setList(fixture("environments-no-analysis"));
    await show();
    expect(within(row("cluster-namespaces")).getByText("No result yet.")).toBeInTheDocument();
  });
});

describe("findings", () => {
  it("counts the findings", async () => {
    await show();
    await until(() => cellText(row("expectations"), "3 findings"));
    expect(within(row("cluster-namespaces")).getByText("No open findings")).toBeInTheDocument();
  });

  it("uses the singular for one", async () => {
    const a = fixture("analysis-2");
    a.findings = a.findings.slice(0, 1);
    api.setAnalysis(2, a);
    await show();
    await until(() => cellText(row("expectations"), "1 finding"));
  });

  it("failed attempt: a dash", async () => {
    api.setList(fixture("environments-failed-attempt"));
    await show();
    expect(within(row("cluster-namespaces")).getByText("—")).toBeInTheDocument();
  });

  it.each(["environments-first-failed", "environments-no-analysis"])("%s: Findings not known", async (name) => {
    api.setList(fixture(name));
    await show();
    expect(within(row("cluster-namespaces")).getByText("Findings not known")).toBeInTheDocument();
  });
});

describe("summary missing", () => {
  async function expectMissing() {
    const li = await until(() => {
      const r = row("expectations");
      within(r).getByText("Could not load");
      return r;
    }, 9000);
    expect(within(li).getByRole(IMG, { name: "Layers not known" })).toBeInTheDocument();
    expect(within(li).getAllByText("—").length).toBeGreaterThanOrEqual(2);
    expect(within(li).queryByText("Done")).toBeNull();
    expect(within(li).getByRole("link")).toHaveAttribute("href", "/e/expectations");
    for (const other of ["cluster-namespaces", "kinds"]) {
      expect(within(row(other)).queryByText("Could not load")).toBeNull();
      expect(within(row(other)).getByRole(IMG, { name: /^Paths:/ })).toBeInTheDocument();
    }
  }

  it("500 on the summary", async () => {
    api.setAnalysisReply(2, problem500);
    renderPage();
    await waitList();
    await expectMissing();
  });

  it("404 analysis-not-found", async () => {
    api.setAnalysisReply(2, notFound404);
    renderPage();
    await waitList();
    await expectMissing();
  });

  it("network error after retries", async () => {
    api.setAnalysisReply(2, "network");
    renderPage();
    await waitList(8000);
    await expectMissing();
  }, 20000);

  it("a Failed row with a baseline keeps its status when the summary fails", async () => {
    api.setList(fixture("environments-failed-attempt"));
    api.setAnalysisReply(1, problem500);
    await show();
    const li = row("cluster-namespaces");
    await until(() => expect(layers("cluster-namespaces")).toBe("Layers not known"));
    expect(within(li).getByText("Failed")).toBeInTheDocument();
    expect(flat(li)).toContain("Last result from ");
    expect(within(li).queryByText("Could not load")).toBeNull();
  });
});

describe("long name", () => {
  it("keeps the full name in the title and the accessible name", async () => {
    api.setList(fixture("environments-long-name"));
    await show();
    const full = "payments-platform-production-eu-west-1-blue-green";
    const li = row(full);
    expect(within(li).getByRole("link", { name: (n) => n.includes(full) })).toBeInTheDocument();
  });
});

describe("text responses", () => {
  it("a 404 text answer on the list is an error, not rows", async () => {
    api.list = text(404);
    renderPage();
    expect(await screen.findByText(/HTTP 404/)).toBeInTheDocument();
  });
});
