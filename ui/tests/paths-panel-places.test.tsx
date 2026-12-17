import "@testing-library/jest-dom/vitest";
import { within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { fixture, until } from "./environments-helpers";
import { testOverviewSquash } from "./overview-helpers";
import {
  fakePathsOn,
  fakePathsProblem,
  fakePathsReply,
  testPathsAt,
  testPathsDb,
  testPathsOpen,
  testPathsPanel,
  testPathsPanelHeading,
  testPathsReader,
  testPathsRef,
  testPathsRowLink,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const squash = testOverviewSquash;
const flat = (el: Element) => squash(el.textContent ?? "");
const has = (s: string) => expect(flat(testPathsPanel())).toContain(squash(s));
const lacks = (s: string) => expect(flat(testPathsPanel())).not.toContain(squash(s));
const links = () => within(testPathsPanel()).queryAllByRole("link");
const external = () => links().filter((l) => l.getAttribute("href")!.startsWith("http"));
const ORDERS = "k8s:apps/Deployment/orders/orders";
const API = "k8s:apps/Deployment/payments/payments-api";
const REV = "d387614362c2fafd7399ee68937369da76c2b0a6";
const BLOB = `https://github.com/example/shop/blob/${REV}/apps/payments/`;
const chainShown = () => until(() => expect(testPathsPanel().querySelector("ol")).not.toBeNull());

const openUnknown = async () => {
  api.use("enforcement-unknown");
  testPathsOpen(testPathsAt(ORDERS, API, undefined, "demo"));
  await chainShown();
};

describe("file links", () => {
  it("links each file to its commit and line in a new tab", async () => {
    await openUnknown();
    has("Ask your Suiro admin to set networkPolicyEnforcement in the cluster profile.");
    await until(() => expect(external().length).toBeGreaterThan(0));
    const hrefs = external().map((l) => l.getAttribute("href"));
    expect(hrefs).toContain(BLOB + "networkpolicy.yaml#L1");
    const link = external().find((l) => l.getAttribute("href") === BLOB + "networkpolicy.yaml#L1")!;
    expect(link).toHaveAttribute("target", "_blank");
    expect(link.getAttribute("rel")).toContain("noreferrer");
    expect(link.textContent).toContain("apps/payments/networkpolicy.yaml:1");
  });

  it.each(["failing", "pending"])("shows plain file text while the sources query is %s", async (state) => {
    api.use("enforcement-unknown");
    api.server.use(
      fakePathsOn("/api/v1/environments/demo/sources", () =>
        state === "failing" ? fakePathsProblem(500, "internal-error") : new Promise<Response>(() => {}),
      ),
    );
    testPathsOpen(testPathsAt(ORDERS, API, undefined, "demo"));
    await chainShown();
    await until(() => expect(api.sources().length).toBeGreaterThan(0));
    await new Promise((r) => setTimeout(r, 100));
    has("apps/payments/networkpolicy.yaml:1");
    expect(external()).toHaveLength(0);
    lacks("Could not load");
    lacks("server returned an error");
  });

  it("gives a helm source no line anchor and says the line is in the rendered output", async () => {
    const sources = fixture("sources-np-invalid");
    sources.items[0].render = "helm";
    const a = fixture("analysis-12");
    for (const i of a.inputs) i.revision = REV;
    api.use("input-problem");
    api.server.use(
      fakePathsOn("/api/v1/analyses/12", () => fakePathsReply(a)),
      fakePathsOn("/api/v1/environments/np-invalid/sources", () => fakePathsReply(sources)),
    );
    testPathsOpen(testPathsAt("external-private", "k8s:apps/Deployment/shop/client", undefined, "np-invalid"));
    await chainShown();
    await until(() => expect(external().length).toBeGreaterThan(0));
    for (const l of external()) {
      expect(l.getAttribute("href")).toBe(`https://github.com/example/app/blob/${REV}/manifests.yaml`);
    }
    has("line in the rendered output");
  });

  it("has no link without a revision", async () => {
    api.use("input-problem");
    testPathsOpen(testPathsAt("external-private", "k8s:apps/Deployment/shop/client", undefined, "np-invalid"));
    await chainShown();
    await until(() => expect(api.sources()).toHaveLength(1));
    has("manifests.yaml:52");
    expect(external()).toHaveLength(0);
    lacks("line in the rendered output");
  });

  it("asks for the sources once for several paths", async () => {
    const u = userEvent.setup();
    testPathsOpen(testPathsAt("external-private", testPathsDb));
    await chainShown();
    await until(() => testPathsRowLink(testPathsRef(testPathsReader, testPathsDb)));
    await u.click(testPathsRowLink(testPathsRef(testPathsReader, testPathsDb)));
    await until(() => testPathsPanelHeading("reader → db"));
    await u.click(testPathsRowLink(testPathsRef("external-private", testPathsDb)));
    await until(() => testPathsPanelHeading("external-private → db"));
    expect(api.details()).toHaveLength(2);
    expect(api.sources()).toEqual(["/api/v1/environments/cluster-namespaces/sources"]);
  });
});

describe("a failing reason table", () => {
  it("still lists the reasons and calls no gate-level reason an incomplete input", async () => {
    api.use("enforcement-unknown");
    api.server.use(fakePathsOn("/api/v1/reasons", () => fakePathsProblem(500, "internal-error")));
    testPathsOpen(testPathsAt(ORDERS, API, undefined, "demo"));
    await chainShown();
    has("Policy enforcement unknown");
    has("Ask your Suiro admin to set networkPolicyEnforcement in the cluster profile.");
    lacks("An input behind this path is incomplete.");
  });
});
