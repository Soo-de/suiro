import "@testing-library/jest-dom/vitest";
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import type { Endpoint } from "../src/api/types";
import { EndpointLabel } from "../src/components/endpoint-label";

afterEach(cleanup);

const fakePathsEndpoint = (kind: string, name: string, extra: Partial<Endpoint> = {}): Endpoint =>
  ({ key: "key:" + name, kind, name, classes: [{ name: "c", addresses: [] }], ...extra }) as Endpoint;
const testPathsText = (el: HTMLElement) => (el.textContent ?? "").replace(/\s+/g, "");
const testPathsShow = (key: string, endpoint?: Endpoint) =>
  render(<EndpointLabel endpointKey={key} endpoint={endpoint} />).container;
const testPathsTitle = (el: HTMLElement) => el.querySelector("[title]")?.getAttribute("title");

describe("EndpointLabel", () => {
  it("shows a workload's name, then its namespace, with the key as title and in the text", () => {
    const e = fakePathsEndpoint("workload", "db", { namespace: "data" });
    const el = testPathsShow(e.key, e);
    expect(testPathsText(el)).toMatch(/db.*data/);
    expect(testPathsTitle(el)).toBe("key:db");
    expect(testPathsText(el)).toContain("key:db");
    expect(testPathsText(el)).not.toContain("external");
  });

  it.each([
    ["internet", "internet"],
    ["external-private", "external-private"],
    ["link-local", "link-local"],
    ["external-private", "office-vpn"],
  ])("calls the %s network %s external", (kind, name) => {
    const e = fakePathsEndpoint(kind, name);
    const el = testPathsShow(e.key, e);
    expect(testPathsText(el)).toContain(name + "external");
    expect(testPathsTitle(el)).toBe("key:" + name);
  });

  it("shows an AWS resource's kind", () => {
    const e = fakePathsEndpoint("cloud-resource", "orders-db", { resourceKind: "database" });
    expect(testPathsText(testPathsShow(e.key, e))).toContain("orders-dbdatabase");
  });

  it("shows a missing endpoint by its key, as hidden", () => {
    const el = testPathsShow("aws:rds/secret");
    expect(testPathsText(el)).toContain("aws:rds/secret");
    expect(testPathsText(el)).toContain("hiddenendpoint");
    expect(testPathsTitle(el)).toBe("aws:rds/secret\nYou do not have access to this endpoint's details.");
  });
});
