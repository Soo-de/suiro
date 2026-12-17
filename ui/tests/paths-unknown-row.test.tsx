import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { fixture, until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsOn,
  fakePathsReply,
  testPathsAction,
  testPathsButton,
  testPathsCellText,
  testPathsLoaded,
  testPathsOpen,
  testPathsQuery,
  testPathsSee,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/demo/paths?namespace=payments";
const STRIP =
  "NetworkPolicy enforcement is unknown for this cluster. Where a policy would block a path, the path shows as " +
  "unknown. Ask your Suiro admin to set networkPolicyEnforcement in the cluster profile.";

async function open() {
  api.use("enforcement-unknown");
  testPathsOpen(PAGE);
  await testPathsLoaded(20);
  return userEvent.setup();
}

describe("enforcement unknown", () => {
  it("shows the strip with its ? icon above an open scope row", async () => {
    await open();
    testOverviewHas(STRIP);
    const strip = document.querySelector(".ui-strip-unknown");
    expect(strip).not.toBeNull();
    expect(strip!.querySelector("svg")).not.toBeNull();
    const source = testPathsButton(/^Source: /);
    expect(strip!.compareDocumentPosition(source) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    testPathsButton("Namespace (either end): payments");
    testPathsSee("20 paths");
    const unknown = (await testPathsLoaded(20)).filter((r) =>
      testPathsCellText(r, 4).includes("Policyenforcementunknown"),
    );
    expect(unknown).toHaveLength(9);
  });

  it("Show unknown paths adds the verdict, and Clear filters works", async () => {
    const u = await open();
    await u.click(testPathsAction("Show unknown paths")!);
    await testPathsLoaded(9);
    expect(testPathsQuery(api.lists().at(-1)!)).toBe("limit=200&namespace=payments&verdict=unknown");
    testPathsSee("9 of 20 paths");
    expect(screen.getByRole("link", { name: "9 unknown" })).toHaveAttribute("aria-current", "true");
    await u.click(testPathsButton("Clear filters"));
    await testPathsLoaded(20);
    expect(where()).toBe("/e/demo/paths");
  });

  it.each(["on", "off"])("shows no strip when enforcement is %s", async (value) => {
    const a = fixture("analysis-1");
    a.profile.networkPolicyEnforcement = value;
    api.server.use(fakePathsOn("/api/v1/analyses/1", () => fakePathsReply(a)));
    testPathsOpen("/e/cluster-namespaces/paths");
    await testPathsLoaded(64);
    expect(testOverviewLacks("NetworkPolicy enforcement is unknown")).toBe(true);
    expect(document.querySelector(".ui-strip-unknown")).toBeNull();
  });

  it.each([undefined, "unknown"])("shows the strip when enforcement is %s", async (value) => {
    const a = fixture("analysis-1");
    a.profile.networkPolicyEnforcement = value;
    api.server.use(fakePathsOn("/api/v1/analyses/1", () => fakePathsReply(a)));
    testPathsOpen("/e/cluster-namespaces/paths");
    await testPathsLoaded(64);
    await until(() => testOverviewHas(STRIP));
  });
});
