import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { fixture, until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsGate,
  fakePathsOn,
  fakePathsProblem,
  fakePathsReply,
  testPathsBusy,
  testPathsButton,
  testPathsLine,
  testPathsLoaded,
  testPathsOpen,
  testPathsOpenWithClient,
  testPathsQueryButton,
  testPathsSee,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const PATHS = "/api/v1/analyses/1/paths";
const see = (s: string) => until(() => testOverviewHas(s));
const COULD_NOT = "Could not load paths.";

describe("errors keep what is there", () => {
  it("shows the 500 text with the exact count still there", async () => {
    api.use("paths-error");
    testPathsOpen();
    await see(COULD_NOT);
    testOverviewHas("The server returned an error (HTTP 500). Try again in a moment.");
    testPathsSee("64 paths");
    expect(testPathsButton("Retry")).toBeInTheDocument();
  });

  it("Retry repeats the request without a skeleton flash", async () => {
    const gate = fakePathsGate();
    let retrying = false;
    api.server.use(
      fakePathsOn(PATHS, async () => {
        if (!retrying) return fakePathsProblem(500, "internal-error");
        await gate.wait;
        return fakePathsReply(fixture("paths-1-page"));
      }),
    );
    const u = userEvent.setup();
    testPathsOpen();
    await see(COULD_NOT);
    const before = api.lists().length;
    retrying = true;
    await u.click(testPathsButton("Retry"));
    await until(() => expect(api.lists().length).toBe(before + 1));
    expect(api.lists()[before]).toBe(api.lists()[0]);
    expect(testPathsBusy()).toBeNull();
    testOverviewHas(COULD_NOT);
    gate.open();
    await testPathsLoaded(64);
    expect(testOverviewLacks(COULD_NOT)).toBe(true);
  });

  it("says the server did not answer", async () => {
    api.server.use(fakePathsOn(PATHS, () => Response.error()));
    testPathsOpen();
    await see(COULD_NOT);
    testOverviewHas("The server did not answer. Try again in a moment.");
  });

  it("keeps the page when a later summary refetch fails", async () => {
    const client = testPathsOpenWithClient();
    await testPathsLoaded(64);
    api.server.use(fakePathsOn("/api/v1/analyses/1", () => fakePathsProblem(500, "internal-error")));
    const before = api.summaries().length;
    await client.refetchQueries({ predicate: (q) => JSON.stringify(q.queryKey).toLowerCase().includes("analys") });
    expect(api.summaries().length).toBeGreaterThan(before);
    await new Promise((r) => setTimeout(r, 100));
    expect(testOverviewLacks("Could not load this analysis.")).toBe(true);
    await testPathsLoaded(64);
  });

  it("says why a filter was not accepted and offers to clear it", async () => {
    api.use("paths-bad-request");
    const u = userEvent.setup();
    testPathsOpen(PAGE + "?ports=tcp%2F5432");
    await see(
      'The server did not accept a filter: The ports parameter must be "<tcp|udp>/<port>" or ' +
        '"<tcp|udp>/<from>-<to>", ports 0 to 65535 and from below to.',
    );
    expect(testPathsLine("64 paths")).toBeNull();
    const clears = screen.getAllByRole("button", { name: "Clear filters" });
    await u.click(clears[clears.length - 1]!);
    await testPathsLoaded(64);
    expect(where()).toBe(PAGE);
    expect(testPathsQueryButton("Clear filters")).toBeNull();
  });
});
