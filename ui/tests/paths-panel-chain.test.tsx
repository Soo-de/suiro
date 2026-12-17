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
  testPathsOpen,
  testPathsPanel,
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
