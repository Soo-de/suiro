import "@testing-library/jest-dom/vitest";
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation, type InitialEntry, type Location } from "react-router";
import { AppProviders } from "../src/app/providers";
import { AppRoutes } from "../src/app/routes";
import { describe, expect, it, vi } from "vitest";
import { LAST_ENVIRONMENT_KEY as ROUTES_KEY } from "../src/app/routes";
import { forgetEnvironment, LAST_ENVIRONMENT_KEY, readLastEnvironment, rememberEnvironment } from "../src/shell/last-environment";
import { advance, fakeClock, fixture, hold, nav, problem500, renderPage, testQueryClient, until, where } from "./environments-helpers";
import {
  testOverviewButton,
  testOverviewH1,
  testOverviewHas,
  testOverviewQueryButton,
  testOverviewSetup,
} from "./overview-helpers";

const api = testOverviewSetup();

const stored = () => localStorage.getItem(LAST_ENVIRONMENT_KEY);
const NOT_FOUND = "Environment qa-old was not found";
const REMOVED = "This environment is no longer registered";
const withoutEnv = (name: string) => {
  const list = fixture("environments");
  list.items = list.items.filter((i: { name: string }) => i.name !== name);
  return list;
};

function expectMissingShell() {
  expect(screen.getByRole("link", { name: "All environments" })).toHaveAttribute("href", "/environments");
  expect(screen.getByRole("link", { name: "Suiro, all environments" })).toBeInTheDocument();
  expect(testOverviewButton("Select environment")).toBeInTheDocument();
  expect(testOverviewQueryButton("Register an application")).toBeNull();
  expect(screen.queryByRole("navigation", { name: "Pages" })).toBeNull();
  expect(screen.queryByRole("heading", { level: 1, name: "Overview" })).toBeNull();
  expect(screen.queryByRole("heading", { level: 2 })).toBeNull();
}

describe("last-environment storage", () => {
  it("reads, remembers and forgets only the matching name", () => {
    expect(LAST_ENVIRONMENT_KEY).toBe("suiro.lastEnvironment");
    expect(ROUTES_KEY).toBe(LAST_ENVIRONMENT_KEY);
    expect(readLastEnvironment()).toBe("");
    rememberEnvironment("kinds");
    expect(stored()).toBe("kinds");
    expect(readLastEnvironment()).toBe("kinds");
    forgetEnvironment("other");
    expect(stored()).toBe("kinds");
    forgetEnvironment("kinds");
    expect(stored()).toBeNull();
  });

  it("swallows storage errors", () => {
    const boom = () => {
      throw new Error("denied");
    };
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(boom);
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(boom);
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(boom);
    expect(readLastEnvironment()).toBe("");
    expect(() => rememberEnvironment("kinds")).not.toThrow();
    expect(() => forgetEnvironment("kinds")).not.toThrow();
  });
});

describe("remembering", () => {
  it("writes the name only after a list that contains it", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "expectations");
    const h = hold();
    api.list = h.reply;
    renderPage({ path: "/e/kinds" });
    await until(() => testOverviewH1("Overview"));
    await until(() => expect(api.listCalls()).toBe(1));
    expect(stored()).toBe("expectations");
    h.release({ body: fixture("environments") });
    await until(() => expect(stored()).toBe("kinds"));
  });

  it.each([
    ["a 500", problem500],
    ["an unreachable", "network" as const],
  ])("leaves the memory alone on %s list", async (_t, reply) => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "expectations");
    api.list = reply;
    renderPage({ path: "/e/kinds" });
    await until(() => testOverviewHas("Could not load this analysis."));
    expect(stored()).toBe("expectations");
  });
});

describe("arriving from /", () => {
  it("opens the remembered environment and replaces /", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "kinds");
    renderPage({ entries: ["/environments?from=start", "/"] });
    await until(() => testOverviewH1("Overview"));
    await until(() => testOverviewButton("Environment kinds"));
    expect(where()).toBe("/e/kinds");
    await act(async () => nav.go(-1));
    expect(where()).toBe("/environments?from=start");
  });

  it.each(["environments", "environments-empty"])("goes to /environments and forgets a gone name (%s)", async (name) => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "qa-old");
    api.useList(name);
    renderPage({ path: "/" });
    await until(() => expect(where()).toBe("/environments"));
    await until(() => testOverviewH1("Environments"));
    expect(stored()).toBeNull();
    expect(api.sourcesCalls()).toBe(0);
  });

  it("replaces the missing environment in history", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "qa-old");
    renderPage({ entries: ["/environments?from=start", "/"] });
    await until(() => expect(where()).toBe("/environments"));
    await act(async () => nav.go(-1));
    expect(where()).toBe("/environments?from=start");
  });

  it.each([
    ["a 500", problem500, "The server returned an error (HTTP 500). Try again in a moment."],
    ["an unreachable", "network" as const, "The server did not answer. Try again in a moment."],
  ])("stays and keeps the memory on %s list", async (_t, reply, line) => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "qa-old");
    api.list = reply;
    renderPage({ path: "/" });
    await until(() => testOverviewHas(line));
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load this analysis.");
    expect(where()).toBe("/e/qa-old");
    expect(stored()).toBe("qa-old");
  });
});

describe("missing environment", () => {
  it("a typed unknown name shows the not-found screen", async () => {
    renderPage({ path: "/e/qa-old" });
    await until(() => testOverviewH1(NOT_FOUND));
    testOverviewHas("Check the address, or pick an environment from the list.");
    expectMissingShell();
    expect(where()).toBe("/e/qa-old");
    expect(stored()).toBeNull();
    expect(api.sourcesCalls()).toBe(0);
    expect(api.analysisCalls()).toBe(0);
  });

  it("not found does not replace a remembered other environment", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "kinds");
    renderPage({ path: "/e/qa-old" });
    await until(() => testOverviewH1(NOT_FOUND));
    expect(stored()).toBe("kinds");
  });

  it("an empty list shows the not-found screen for a direct link", async () => {
    api.useList("environments-empty");
    renderPage({ path: "/e/qa-old" });
    await until(() => testOverviewH1(NOT_FOUND));
  });

  it("an environment dropped by a poll is no longer registered; sources polling stops", async () => {
    fakeClock();
    renderPage({ path: "/e/kinds" });
    await until(() => expect(stored()).toBe("kinds"));
    await until(() => expect(api.sourcesCalls()).toBeGreaterThan(0));
    api.setList(withoutEnv("kinds"));
    await advance(5200);
    await until(() => testOverviewH1(REMOVED));
    testOverviewHas("Its registration was removed. Pick another environment from the list.");
    expectMissingShell();
    expect(stored()).toBeNull();
    await advance(200);
    const n = api.sourcesCalls();
    await advance(20_000);
    expect(api.sourcesCalls()).toBe(n);
  });

  it("a remembered name opened directly is no longer registered and is forgotten", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "qa-old");
    renderPage({ path: "/e/qa-old" });
    await until(() => testOverviewH1(REMOVED));
    expectMissingShell();
    expect(where()).toBe("/e/qa-old");
    expect(stored()).toBeNull();
  });

  it("reloading an entry reached from / is a direct link: no longer registered, no redirect", async () => {
    let at: Location | undefined;
    function Capture() {
      at = useLocation();
      return null;
    }
    const mount = (entry: InitialEntry) =>
      render(
        <AppProviders queryClient={testQueryClient()}>
          <MemoryRouter initialEntries={[entry]}>
            <AppRoutes />
            <Capture />
          </MemoryRouter>
        </AppProviders>,
      );
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "kinds");
    const first = mount("/");
    await until(() => testOverviewButton("Environment kinds"));
    await until(() => testOverviewH1("Overview"));
    await until(() => expect(api.listCalls()).toBeGreaterThan(0));
    await until(() => screen.getByText("Partial"));
    expect(at?.pathname).toBe("/e/kinds");
    const entry = at!;
    first.unmount();
    api.setList(withoutEnv("kinds"));
    mount(entry);
    await until(() => testOverviewH1(REMOVED));
    expectMissingShell();
    await act(async () => {
      await new Promise((r) => setTimeout(r, 300));
    });
    expect(at?.pathname).toBe("/e/kinds");
    expect(screen.queryByRole("heading", { level: 1, name: "Environments" })).toBeNull();
  });

  it("comes back to the Overview when a later poll lists it again", async () => {
    fakeClock();
    renderPage({ path: "/e/kinds" });
    await until(() => expect(stored()).toBe("kinds"));
    api.setList(withoutEnv("kinds"));
    await advance(5200);
    await until(() => testOverviewH1(REMOVED));
    api.setList(fixture("environments"));
    await advance(5200);
    await until(() => testOverviewH1("Overview"));
    expect(testOverviewButton("Environment kinds")).toBeInTheDocument();
    await until(() => expect(stored()).toBe("kinds"));
  });
});
