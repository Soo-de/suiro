import "@testing-library/jest-dom/vitest";
import { within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import recorded from "../src/mocks/recorded/bundle/091-detail-np-port-range-placement.json";
import { fixture, until } from "./environments-helpers";
import { testOverviewSquash } from "./overview-helpers";
import {
  fakePathsOn,
  fakePathsReply,
  testPathsAt,
  testPathsDb,
  testPathsOpen,
  testPathsPanel,
  testPathsReader,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const squash = testOverviewSquash;
const flat = (el: Element) => squash(el.textContent ?? "");
const has = (s: string, within_ = flat(testPathsPanel())) => expect(within_).toContain(squash(s));
const chain = (): HTMLElement[] => Array.from(testPathsPanel().querySelector("ol")!.children) as HTMLElement[];
const radios = () => within(testPathsPanel()).getAllByRole("radio") as HTMLInputElement[];
const WEB = "k8s:apps/Deployment/default/web";

async function open(scenario: string, env: string, source: string, destination: string, ports?: string) {
  api.use(scenario);
  testPathsOpen(testPathsAt(source, destination, ports, env));
  await until(() => chain().length > 1);
}

describe("address ranges", () => {
  const placement = () => open("placement", "np-ipblock-masked", "external-private", WEB, "tcp/80");

  it("answers for the ranges and starts at the first blocked one", async () => {
    await placement();
    has("external-private can reach web on tcp/80 from some addresses only: allowed from 1 of 6 address ranges, blocked from the rest.");
    has("An ipBlock rule covers only part of external-private.");
    const set = testPathsPanel().querySelector("fieldset")!;
    has("Address ranges", flat(set.querySelector("legend")!));
    has("external-private is split by the ipBlock rules that apply to it.");
    expect(radios()).toHaveLength(6);
    expect(radios().map((r) => r.checked)).toEqual([false, true, false, false, false, false]);
    expect(within(testPathsPanel()).getByRole("radio", { name: /10\.0\.0\.0\/26 \+1 more.*Passes/ })).toBe(radios()[0]);
    expect(within(testPathsPanel()).getByRole("radio", { name: /10\.0\.0\.64\/26.*Blocks/ })).toBe(radios()[1]);
    has("Blocks", flat(chain()[1]!));
  });

  it("redraws the chain for the chosen range and lists all its addresses", async () => {
    const u = userEvent.setup();
    await placement();
    await u.click(radios()[0]!);
    expect(radios()[0]!.checked).toBe(true);
    has("Passes", flat(chain()[1]!));
    has("Allowed by", flat(chain()[1]!));
    const all = Array.from(testPathsPanel().querySelectorAll("details")).find((d) =>
      flat(d.querySelector("summary")!).startsWith(squash("All addresses")),
    )!;
    has("10.0.0.0/26", flat(all));
    has("10.0.0.128/25", flat(all));
  });

  it("words a split destination", async () => {
    const body = structuredClone(recorded.body) as unknown as { key: Record<string, unknown> };
    body.key = { ...body.key, source: WEB, destination: "external-private" };
    api.use("placement");
    api.server.use(fakePathsOn("/api/v1/analyses/13/paths/detail", () => fakePathsReply(body)));
    testPathsOpen(testPathsAt(WEB, "external-private", "tcp/32000-32768", "np-ipblock-masked"));
    await until(() =>
      has("web can reach external-private on tcp/32000-32768 at some addresses only: allowed to 1 of 2 address ranges, blocked to the rest."),
    );
    has("An ipBlock rule covers only part of external-private.");
    expect(radios()).toHaveLength(2);
  });
});

describe("Service mappings and endpoint steps", () => {
  it("nginx: the mapping and the endpoint step", async () => {
    await open("svc-mapping", "svc-mapping", "external-private", "k8s:core/Pod/default/nginx");
    has("Service", flat(chain()[1]!));
    has("port 80 (name-of-service-port) → container port 80 (http-web-svc)", flat(chain()[1]!));
    const endpoint = chain()[chain().length - 2]!;
    has("Destination endpoint", flat(endpoint));
  });

  it("my-app: three mapping lines", async () => {
    await open("svc-mapping", "svc-mapping", "external-private", "k8s:apps/Deployment/default/my-app");
    const step = flat(chain()[1]!);
    has("port 80 (http) → container port 9376", step);
    has("port 443 (https) → container port 9377", step);
    expect(step.split(squash("→ container port"))).toHaveLength(4);
  });

  it("rollout: the unsupported kind and where it is", async () => {
    await open("partial", "kinds", "external-private", "k8s:apps/Deployment/rollouts/e");
    const step = chain()[chain().length - 2]!;
    has("Destination endpoint", flat(step));
    has("Workload kind unsupported", flat(step));
    has("Reported in this analysis:");
    has("k8s:argoproj.io/Rollout/rollouts/canary");
    has("manifests.yaml:41");
  });

  it("shows only the problems about an end of the path when there are any", async () => {
    const a = fixture("analysis-12");
    a.problems[1].subject = "k8s:apps/Deployment/shop/client";
    api.use("input-problem");
    api.server.use(fakePathsOn("/api/v1/analyses/12", () => fakePathsReply(a)));
    testPathsOpen(testPathsAt("external-private", "k8s:apps/Deployment/shop/client", undefined, "np-invalid"));
    await until(() => chain().length > 1);
    has("manifests.yaml:45");
    for (const other of ["manifests.yaml:52", "manifests.yaml:29", "manifests.yaml:37", "and 2 more", "and 4 more"]) {
      expect(flat(testPathsPanel())).not.toContain(squash(other));
    }
  });

  it("incomplete input: the note, a muted passing step, three problems and the rest folded", async () => {
    await open("input-problem", "np-invalid", "external-private", "k8s:apps/Deployment/shop/client");
    has("An input behind this path is incomplete. The chain below is computed from what was read and does not decide the verdict.");
    has("Passes", flat(chain()[1]!));
    expect(chain()[1]!.outerHTML).toContain("muted");
    has("Reported in this analysis:");
    const more = Array.from(testPathsPanel().querySelectorAll("details")).find((d) =>
      flat(d.querySelector("summary")!).includes(squash("and 2 more")),
    )!;
    expect(more).toBeDefined();
    expect(more.open).toBe(false);
    const shown = testPathsPanel().cloneNode(true) as HTMLElement;
    shown.querySelectorAll("details").forEach((d) => d.remove());
    expect(shown.textContent!.match(/the API server would reject this field|the body does not parse/g)).toHaveLength(3);
    expect(more.textContent!.match(/the API server would reject this field|the body does not parse/g)).toHaveLength(2);
    has("manifests.yaml:52");
    has("spec.ports[0].port");
    expect(within(testPathsPanel()).getByRole("link", { name: "See what was read on Overview" })).toHaveAttribute(
      "href",
      "/e/np-invalid",
    );
  });
});

/** The "All addresses" folds of the panel. */
const testAllAddresses = (): HTMLDetailsElement[] =>
  Array.from(testPathsPanel().querySelectorAll("details")).filter((d) =>
    flat(d.querySelector("summary")!).startsWith(squash("All addresses")),
  );

/** Every CIDR written inside `el`, sorted; text nodes are kept apart so neighbors do not run together. */
function testCidrs(el: Element): string[] {
  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  const texts: string[] = [];
  while (walker.nextNode()) texts.push(walker.currentNode.textContent ?? "");
  return (texts.join(" ").match(/\d+\.\d+\.\d+\.\d+\/\d+/g) ?? []).sort();
}

/** The panel's text without the Assumptions fold, whose pod CIDRs are not a range of either end. */
function testOutsideAssumptions(): string {
  const panel = testPathsPanel().cloneNode(true) as HTMLElement;
  const folds = Array.from(panel.querySelectorAll("details")).filter((d) =>
    flat(d.querySelector("summary")!).startsWith(squash("Assumptions")),
  );
  expect(folds).toHaveLength(1);
  folds[0]!.remove();
  return flat(panel);
}

describe("All addresses lists only the split end", () => {
  type Pair = { source: { addresses: string[] }; destination: { addresses: string[] } };
  const pairsOf = (name: string): Pair[] => fixture(name).classes.map((c: { pair: Pair }) => c.pair);

  it("placement: the split end's addresses of the chosen pair, following the choice", async () => {
    const u = userEvent.setup();
    const pairs = pairsOf("detail-13-placement");
    // the source is split; the destination is the same range in every pair
    for (const p of pairs) expect(p.destination.addresses).toEqual(["10.244.0.0/16"]);
    expect(pairs[0]!.source.addresses.length).toBeGreaterThan(1);
    expect(pairs[1]!.source.addresses).toHaveLength(1);
    expect(pairs[2]!.source.addresses.length).toBeGreaterThan(1);
    await open("placement", "np-ipblock-masked", "external-private", WEB, "tcp/80");

    const listed = () => {
      const folds = testAllAddresses();
      expect(folds).toHaveLength(1);
      return testCidrs(folds[0]!);
    };
    for (const i of [0, 2, 0]) {
      await u.click(radios()[i]!);
      expect(radios()[i]!.checked).toBe(true);
      expect(listed()).toEqual([...pairs[i]!.source.addresses].sort());
    }
    // a range of one address has nothing more to list
    await u.click(radios()[1]!);
    expect(radios()[1]!.checked).toBe(true);
    expect(testAllAddresses()).toHaveLength(0);
  });

  it("default, reader to db: one pair, so there is no All addresses", async () => {
    const pairs = pairsOf("detail-1-rules");
    expect(pairs).toHaveLength(1);
    expect(pairs[0]!.source.addresses).toEqual(["10.244.0.0/16"]);
    expect(pairs[0]!.destination.addresses).toEqual(["10.244.0.0/16"]);
    await open("default", "cluster-namespaces", testPathsReader, testPathsDb, "tcp/0-65535");
    has("spec.ingress[0]", flat(chain()[2]!));
    expect(testPathsPanel().querySelector("fieldset")).toBeNull();
    expect(testAllAddresses()).toHaveLength(0);
    expect(testOutsideAssumptions()).not.toContain("10.244.0.0/16");
  });

  it("default, external-private to db: db's address never joins external-private's ranges", async () => {
    const pairs = pairsOf("detail-1-deny");
    expect(pairs).toHaveLength(1);
    expect(pairs[0]!.source.addresses.length).toBeGreaterThan(1);
    expect(pairs[0]!.destination.addresses).toEqual(["10.244.0.0/16"]);
    expect(pairs[0]!.source.addresses).not.toContain("10.244.0.0/16");
    await open("default", "cluster-namespaces", "external-private", testPathsDb, "tcp/0-65535");
    has("data/analytics-only", flat(chain()[1]!));
    expect(testPathsPanel().querySelector("fieldset")).toBeNull();
    expect(testAllAddresses()).toHaveLength(0);
    expect(testOutsideAssumptions()).not.toContain("10.244.0.0/16");
  });
});
