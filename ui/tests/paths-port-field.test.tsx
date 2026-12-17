import "@testing-library/jest-dom/vitest";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { nav, renderPage, until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsFiltering,
  testPathsLoaded,
  testPathsOpen,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const INVALID = "Not a port: use 5432, udp/53 or tcp/30000-32767.";
const field = () => screen.getByLabelText("Destination port") as HTMLInputElement;
const ports = () => testPathsUrl(where()).searchParams.get("ports");

async function open(path = PAGE) {
  api.server.use(fakePathsFiltering());
  testPathsOpen(path);
  await testPathsLoaded(64);
  return userEvent.setup();
}

describe("Destination port field", () => {
  it("writes the canonical value on Enter and shows it", async () => {
    const u = await open();
    await u.type(field(), "5432{Enter}");
    expect(where()).toBe(PAGE + "?ports=tcp%2F5432");
    expect(field()).toHaveValue("tcp/5432");
    await until(() => expect(api.lists()).toHaveLength(2));
    expect(testPathsUrl(api.lists()[1]!).searchParams.get("ports")).toBe("tcp/5432");
  });

  it("commits on blur", async () => {
    const u = await open();
    await u.type(field(), "udp/53");
    expect(ports()).toBeNull();
    expect(api.lists()).toHaveLength(1);
    await u.tab();
    expect(ports()).toBe("udp/53");
  });

  it("writes nothing when an unchanged field loses focus or is committed", async () => {
    // A second entry behind the start: one step back reaches it only if nothing was pushed.
    api.server.use(fakePathsFiltering());
    renderPage({ entries: [PAGE + "?x=1", PAGE + "?ports=tcp%2F5432"] });
    await testPathsLoaded(64);
    const u = userEvent.setup();
    await u.click(field());
    await u.tab();
    await u.type(field(), "{Enter}");
    expect(where()).toBe(PAGE + "?ports=tcp%2F5432");
    // The same value typed differently is not a change either.
    await u.clear(field());
    await u.type(field(), "5432{Enter}");
    expect(where()).toBe(PAGE + "?ports=tcp%2F5432");
    await act(async () => nav.go(-1));
    expect(where()).toBe(PAGE + "?x=1");
  });

  it("removes ports when cleared and committed", async () => {
    const u = await open(PAGE + "?ports=tcp%2F5432");
    await u.clear(field());
    await u.type(field(), "{Enter}");
    expect(where()).toBe(PAGE);
  });

  it("flags an invalid value without writing or requesting, until a valid one is typed", async () => {
    const u = await open();
    await u.type(field(), "abc{Enter}");
    testOverviewHas(INVALID);
    expect(field()).toHaveAttribute("aria-invalid", "true");
    expect(field()).toHaveAccessibleDescription(INVALID);
    expect(where()).toBe(PAGE);
    expect(api.lists()).toHaveLength(1);
    await u.clear(field());
    await u.type(field(), "80");
    expect(testOverviewLacks(INVALID)).toBe(true);
    expect(field()).not.toHaveAttribute("aria-invalid", "true");
  });

  it("resets the draft when the address changes", async () => {
    const u = await open();
    await u.type(field(), "80{Enter}");
    await u.clear(field());
    await u.type(field(), "zz");
    await act(async () => nav.go(-1));
    expect(where()).toBe(PAGE);
    expect(field()).toHaveValue("");
    expect(testOverviewLacks(INVALID)).toBe(true);
  });
});
