import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it } from "vitest";
import { rememberListOrder } from "../src/lib/list-order";
import {
  advance,
  fakeClock,
  fixture,
  hold,
  renderPage,
  row,
  rowNames,
  until,
  where,
  type Reply,
} from "./environments-helpers";
import { testOverviewButton, testOverviewQueryH2, testOverviewSetup } from "./overview-helpers";

const api = testOverviewSetup();
// A list opened in one test must not decide the selector's order in the next.
beforeEach(() => rememberListOrder([]));

const ENV = "cluster-namespaces";
const testConnecting = () => fixture("sources-cluster-namespaces-connecting");
const testSources500: Reply = {
  status: 500,
  type: "application/problem+json",
  body: fixture("sources-cluster-namespaces-error"),
};

function testHeaderCard(): HTMLElement {
  const card = document.querySelector<HTMLElement>(".ov-header");
  if (!card) throw new Error("no header card");
  return card;
}
const testProgressList = () => screen.queryByRole("list", { name: "Progress" });
function testExpectProgress(shown: boolean) {
  if (shown) {
    expect(testOverviewQueryH2("Progress")).toBeInTheDocument();
    expect(testProgressList()).toBeInTheDocument();
  } else {
    expect(testOverviewQueryH2("Progress")).toBeNull();
    expect(testProgressList()).toBeNull();
  }
}

describe("environment selector order", () => {
  it("lists environments as the Environments page shows them", async () => {
    const list = fixture("environments-mixed");
    const byName = new Map<string, unknown>(list.items.map((i: { name: string }) => [i.name, i]));
    const server = ["svc-mapping", "cluster-namespaces", "np-invalid", "kinds", "expectations"];
    // Needs attention first, then the rest, each in server order.
    const wantPage = ["np-invalid", "kinds", "expectations", "svc-mapping", "cluster-namespaces"];
    expect(wantPage).not.toEqual(server);
    expect(wantPage).not.toEqual([...server].sort());
    list.items = server.map((n) => byName.get(n));
    api.setList(list);

    const u = userEvent.setup();
    renderPage({ path: "/environments" });
    await until(() => expect(rowNames()).toEqual(wantPage));
    await u.click(within(row("kinds")).getAllByRole("link")[0]!);
    await until(() => expect(where()).toBe("/e/kinds"));

    const button = testOverviewButton("Environment kinds");
    await u.click(button);
    const menu = document.getElementById(button.getAttribute("aria-controls") ?? "")!;
    const hrefs = () =>
      within(menu)
        .getAllByRole("link")
        .map((a) => a.getAttribute("href"))
        .filter((h) => h !== "/environments");
    await until(() => expect(hrefs()).toEqual(wantPage.map((n) => "/e/" + n)));
  });
});

describe("Overview: no baseline and no attempt", () => {
  it("the header card reads Reading sources", async () => {
    api.useList("environments-no-analysis");
    // No application, so no Progress card could supply the same words.
    api.setSources(ENV, fixture("sources-cluster-namespaces-empty"));
    renderPage({ path: "/e/" + ENV });
    await until(() => screen.getByText(/No application is registered/));
    testExpectProgress(false);
    expect(within(testHeaderCard()).getByText("Reading sources")).toBeInTheDocument();
  });
});

describe("Overview: failed environment", () => {
  const sources: [string, Reply][] = [
    ["connecting", { body: testConnecting() }],
    ["failing", testSources500],
  ];
  const settled = (name: string) =>
    name === "connecting" ? screen.getByText("Not read yet.") : screen.getByText("Could not load what was read.");

  it.each(sources)("without a result, sources %s: no Progress card", async (name, reply) => {
    api.useList("environments-first-failed");
    api.setAnalysis(1, fixture("analysis-1-failed"));
    api.sources.set(ENV, reply);
    renderPage({ path: "/e/" + ENV });
    await until(() => within(testHeaderCard()).getByText("Failed"));
    await until(() => settled(name));
    expect(testOverviewQueryH2("Result")).toBeNull();
    testExpectProgress(false);
  });

  it.each(sources)("with an older result, sources %s: no Progress card", async (name, reply) => {
    api.useList("environments-failed-attempt");
    api.sources.set(ENV, reply);
    renderPage({ path: "/e/" + ENV });
    await until(() => within(testHeaderCard()).getByText("Failed"));
    await until(() => settled(name));
    await until(() => expect(testOverviewQueryH2("Result")).toBeInTheDocument());
    testExpectProgress(false);
  });
});

describe("Overview: Progress card and the sources request", () => {
  it("is absent the whole time the sources load, and shows once they have", async () => {
    api.useList("environments-no-analysis");
    const h = hold();
    api.sources.set(ENV, h.reply);
    // Also catches a card that only flashes between two renders.
    let flashed = false;
    const observer = new MutationObserver(() => {
      if (testProgressList()) flashed = true;
    });
    observer.observe(document.body, { childList: true, subtree: true });
    try {
      renderPage({ path: "/e/" + ENV });
      await until(() => expect(api.sourcesCalls()).toBe(1));
      await until(() => within(testHeaderCard()).getByText("Reading sources"));
      testExpectProgress(false);
      expect(flashed).toBe(false);
    } finally {
      observer.disconnect();
    }
    h.release({ body: testConnecting() });
    await until(() => screen.getByText("Not read yet."));
    testExpectProgress(true);
  });

  it.each<[string, Reply]>([
    ["HTTP 500", testSources500],
    ["no answer", "network"],
  ])("shows when the sources request fails: %s", async (_name, reply) => {
    api.useList("environments-no-analysis");
    api.sources.set(ENV, reply);
    renderPage({ path: "/e/" + ENV });
    await until(() => screen.getByText("Could not load what was read."));
    testExpectProgress(true);
  });
});

describe("Environments page: the list cannot be loaded", () => {
  const wantSilent = "It loads once the server answers.";
  const wantAnswered = "The server answered with an error. Trying again every few seconds.";
  const testPageText = () => document.body.textContent ?? "";

  it("no answer: says it loads once the server answers", async () => {
    api.list = "network";
    renderPage({ path: "/environments" });
    await until(() => screen.getByText(wantSilent));
    expect(testPageText()).not.toContain("The server answered with an error");
  });

  // A gateway answer without a problem body comes from a proxy, not from the server.
  it("503 text: counts as no answer", async () => {
    api.list = { status: 503, body: "busy", type: "text/plain" };
    renderPage({ path: "/environments" });
    await until(() => screen.getByText(wantSilent));
    expect(testPageText()).not.toContain("The server answered with an error");
  });

  const answered: [string, Reply][] = [
    ["500 problem", { status: 500, type: "application/problem+json", body: fixture("environments-error") }],
    ["404 problem", { status: 404, type: "application/problem+json", body: { title: "Not Found", status: 404 } }],
    ["401 text", { status: 401, body: "no", type: "text/plain" }],
  ];
  it.each(answered)("%s: says the server answered with an error", async (_name, reply) => {
    api.list = reply;
    renderPage({ path: "/environments" });
    await until(() => screen.getByText(wantAnswered));
    expect(testPageText()).not.toContain(wantSilent);
  });

  it("changes the sentence when a server that did not answer starts answering with an error", async () => {
    fakeClock();
    api.list = "network";
    renderPage({ path: "/environments" });
    await until(() => screen.getByText(wantSilent));
    api.list = answered[0]![1];
    await advance(10_000);
    await until(() => screen.getByText(wantAnswered));
    expect(testPageText()).not.toContain(wantSilent);
  });
});
