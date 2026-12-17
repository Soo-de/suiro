import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsFiltering,
  testPathsButton,
  testPathsDb,
  testPathsLoaded,
  testPathsOpen,
  testPathsQueryButton,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const HINT = "Pick a source and destination to check one connection.";
const SCOPE = ["Namespace (either end)", "From namespace", "To namespace", "Endpoint (either end)"];
const scopeButton = (label: string) => testPathsQueryButton(new RegExp("^" + label.replace(/[()]/g, "\\$&") + ": "));

async function open(path = PAGE) {
  api.server.use(fakePathsFiltering());
  testPathsOpen(path);
  await until(() => testPathsButton(/^Source: /));
}

describe("question row", () => {
  it("shows Source, Destination, the port field, Verdict and More filters", async () => {
    await open();
    await testPathsLoaded(64);
    for (const label of ["Source", "Destination", "Verdict"]) {
      const b = testPathsButton(label + ": Any");
      expect(b).toHaveAttribute("title", "Any");
      expect(b.querySelector("svg") ?? b).toBeTruthy();
    }
    expect(screen.getByLabelText("Destination port")).toHaveAttribute("placeholder", "5432 or udp/53");
    expect(testPathsButton("More filters")).toHaveAttribute("aria-expanded", "false");
    testOverviewHas(HINT);
    expect(testPathsQueryButton("Clear filters")).toBeNull();
    for (const label of SCOPE) expect(scopeButton(label)).toBeNull();
  });

  it("names the endpoint and namespace values", async () => {
    await open(`${PAGE}?source=${encodeURIComponent(testPathsDb)}&namespace=data&namespace=marketing&verdict=unknown&verdict=deny`);
    await until(() => testPathsButton("Source: db"));
    testPathsButton("Namespace (either end): data +1");
    testPathsButton("Verdict: Deny, Unknown");
    expect(testPathsButton("Source: db")).toHaveAttribute("title", "db");
  });

  it.each(["source", "destination"])("drops the hint once %s is set", async (key) => {
    await open(`${PAGE}?${key}=internet`);
    expect(testOverviewLacks(HINT)).toBe(true);
  });

  it.each(["?verdict=deny", "?ports=tcp/99999", "?namespace=data"])("offers Clear filters for %s", async (search) => {
    await open(PAGE + search);
    expect(testPathsButton("Clear filters")).toBeInTheDocument();
  });

  it("does not offer Clear filters for another key", async () => {
    await open(PAGE + "?x=1");
    expect(testPathsQueryButton("Clear filters")).toBeNull();
  });
});

describe("scope row", () => {
  it("opens from More filters, which then goes away", async () => {
    const u = userEvent.setup();
    await open();
    await u.click(testPathsButton("More filters"));
    for (const label of SCOPE) expect(scopeButton(label)).not.toBeNull();
    expect(testPathsQueryButton("More filters")).toBeNull();
  });

  it.each(["namespace=data", "sourceNamespace=data", "destinationNamespace=data", "endpoint=internet"])(
    "is open when the address has %s",
    async (search) => {
      await open(PAGE + "?" + search);
      for (const label of SCOPE) expect(scopeButton(label)).not.toBeNull();
      expect(testPathsQueryButton("More filters")).toBeNull();
    },
  );

  it("stays open with focus on the button after its last filter is reset to Any", async () => {
    const u = userEvent.setup();
    await open(PAGE + "?endpoint=internet");
    await u.click(testPathsButton("Endpoint (either end): internet"));
    await u.click(screen.getByRole("link", { name: "Any" }));
    await until(() => expect(where()).toBe(PAGE));
    const b = testPathsButton("Endpoint (either end): Any");
    expect(document.activeElement).toBe(b);
    expect(testPathsQueryButton("More filters")).toBeNull();
  });
});
