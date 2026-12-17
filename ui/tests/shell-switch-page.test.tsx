import "@testing-library/jest-dom/vitest";
import { within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { until, where } from "./environments-helpers";
import { testOverviewButton, testOverviewHas } from "./overview-helpers";
import { testPathsDb, testPathsOpen, testPathsSetup, testPathsUrl } from "./paths-helpers";

const api = testPathsSetup();
const DB = "k8s%3Aapps%2FDeployment%2Fdata%2Fdb";

/** Opens the selector and returns its environment links by name. */
async function selector(path: string) {
  api.use("mixed");
  const u = userEvent.setup();
  testPathsOpen(path);
  const button = await until(() => testOverviewButton("Environment cluster-namespaces"));
  await u.click(button);
  const menu = () => document.getElementById(button.getAttribute("aria-controls") ?? "")!;
  const link = (name: string) => within(menu()).getByRole("link", { name: new RegExp("^" + name) });
  await until(() => link("kinds"));
  return { u, link };
}

describe("switching environment", () => {
  it("keeps the filters on Paths and shows the missing endpoint in the target", async () => {
    const { u, link } = await selector(`/e/cluster-namespaces/paths?source=${DB}`);
    expect(link("kinds")).toHaveAttribute("href", `/e/kinds/paths?source=${DB}`);
    await u.click(link("kinds"));
    expect(where()).toBe(`/e/kinds/paths?source=${DB}`);
    await until(() => testOverviewHas(`${testPathsDb} is not in this analysis.`));
    expect(api.summaries()).toContain("/api/v1/analyses/3");
  });

  it("drops other keys", async () => {
    const { u, link } = await selector("/e/cluster-namespaces/paths?verdict=deny&x=1");
    expect(link("kinds")).toHaveAttribute("href", "/e/kinds/paths?verdict=deny");
    await u.click(link("kinds"));
    expect(where()).toBe("/e/kinds/paths?verdict=deny");
  });

  it("keeps the open path and panel too", async () => {
    const search = `verdict=deny&path.source=external-private&path.destination=${DB}&path.ports=tcp%2F0-65535&panel=info`;
    const { link } = await selector(`/e/cluster-namespaces/paths?${search}&x=1`);
    const href = testPathsUrl(link("kinds").getAttribute("href")!);
    expect(href.pathname).toBe("/e/kinds/paths");
    expect([...href.searchParams]).toEqual([...new URLSearchParams(search)]);
  });

  it("goes to the plain environment from Overview", async () => {
    const { link } = await selector("/e/cluster-namespaces?verdict=deny");
    for (const name of ["cluster-namespaces", "expectations", "kinds"]) {
      expect(link(name)).toHaveAttribute("href", "/e/" + name);
    }
  });
});
