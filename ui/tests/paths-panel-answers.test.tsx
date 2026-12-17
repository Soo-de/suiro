import "@testing-library/jest-dom/vitest";
import { cleanup, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { reasonLabel } from "../src/lib/reasons";
import { until, where } from "./environments-helpers";
import { testOverviewSection, testOverviewSquash } from "./overview-helpers";
import {
  testPathsAt,
  testPathsDb,
  testPathsMailer,
  testPathsOpen,
  testPathsPanel,
  testPathsPanelHeading,
  testPathsQueryPanel,
  testPathsReader,
  testPathsScratch,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const squash = testOverviewSquash;
const text = () => squash(testPathsPanel().textContent ?? "");
const has = (s: string, within_ = text()) => expect(within_).toContain(squash(s));
const see = (s: string) => until(() => has(s));
/** The items of the gate chain's ordered list. */
const chain = (): HTMLElement[] => Array.from(testPathsPanel().querySelector("ol")!.children) as HTMLElement[];
const flat = (el: HTMLElement) => squash(el.textContent ?? "");
/** The <details> whose summary reads `name`. */
function fold(name: string): HTMLDetailsElement {
  const found = Array.from(testPathsPanel().querySelectorAll("details")).find(
    (d) => squash(d.querySelector(":scope > summary")?.textContent ?? "") === squash(name),
  );
  if (!found) throw new Error("no details " + name);
  return found;
}
const open = async (source: string, destination: string, scenario = "default", env?: string) => {
  api.use(scenario);
  testPathsOpen(testPathsAt(source, destination, undefined, env));
  await until(() => chain().length > 1);
};

describe("a denied path", () => {
  it("answers with the cause and draws the blocking step", async () => {
    await open("external-private", testPathsDb);
    has("external-private cannot reach db on tcp/0-65535: db's ingress policies have no rule that allows it.");
    const items = chain();
    expect(items).toHaveLength(3);
    expect(flat(items[0]!)).toBe("external-private");
    expect(flat(items[2]!)).toBe("db");
    for (const s of ["Ingress policy", "Blocks", "data/analytics-only", "manifests.yaml:1"]) has(s, flat(items[1]!));
    expect(items[1]!.querySelector(".ui-icon-failed")).not.toBeNull();
  });

  it("orders the sections", async () => {
    await open("external-private", testPathsDb);
    const panel = testPathsPanel();
    const marks = [
      within(panel).getByRole("heading", { level: 2 }),
      panel.querySelector("dl")!,
      fold("Keys"),
      within(panel).getByRole("heading", { level: 3, name: "Gate chain" }),
      fold("Assumptions"),
      fold("Not examined"),
    ];
    for (let i = 1; i < marks.length; i++) {
      expect(marks[i - 1]!.compareDocumentPosition(marks[i]!) & Node.DOCUMENT_POSITION_FOLLOWING, "section " + i).toBeTruthy();
    }
  });

  it("describes the ends, links their other paths and shows the keys", async () => {
    const u = userEvent.setup();
    await open("external-private", testPathsDb);
    const dl = testPathsPanel().querySelector("dl")!;
    expect(Array.from(dl.querySelectorAll("dt")).map((e) => e.textContent?.trim())).toEqual(["Source", "Destination"]);
    const dd = Array.from(dl.querySelectorAll("dd")).map(flat);
    expect(dd[0]).toContain("external");
    has("data · declared in data/store", dd[1]!);
    expect(fold("Keys").open).toBe(false);
    for (const s of ["external-private", testPathsDb, "tcp/0-65535"]) has(s, flat(fold("Keys")));
    const from = within(testPathsPanel()).getByRole("link", { name: "Paths from external-private" });
    expect(testPathsUrl(from.getAttribute("href")!).search).toBe("?source=external-private");
    const to = within(testPathsPanel()).getByRole("link", { name: "Paths to db" });
    expect([...testPathsUrl(to.getAttribute("href")!).searchParams]).toEqual([["destination", testPathsDb]]);
    await u.click(to);
    expect(where()).toBe("/e/cluster-namespaces/paths?destination=k8s%3Aapps%2FDeployment%2Fdata%2Fdb");
    expect(testPathsQueryPanel()).toBeNull();
  });

  it("shows a hidden end as hidden", async () => {
    await open("external-private", testPathsDb, "hidden-endpoint");
    has("hidden endpoint", flat(testPathsPanel().querySelector("dl")!));
  });

  it("lists the assumptions with where they come from", async () => {
    await open("external-private", testPathsDb);
    const a = flat(fold("Assumptions"));
    has("What Suiro assumed about the cluster for this path.", a);
    for (const s of ["CNI", "calico", "NetworkPolicy enforcement", "ipBlock applies to pods", "Unknown", "Pod CIDRs", "10.244.0.0/16", "set by admin"]) {
      has(s, a);
    }
  });

  it("lists what was not examined as Overview does", async () => {
    testPathsOpen("/e/cluster-namespaces");
    await until(() => expect(testOverviewSection("Result")).toContain("Findings"));
    const overview = Array.from(document.querySelectorAll("li"))
      .map(flat)
      .filter((t) => t !== "");
    cleanup();
    await open("external-private", testPathsDb);
    const d = fold("Not examined");
    has("Parts of the network Suiro did not check; they could still block this path.", flat(d));
    const items = Array.from(d.querySelectorAll("li")).map(flat);
    expect(items.length).toBeGreaterThan(0);
    const at = overview.indexOf(items[0]!);
    expect(overview.slice(at, at + items.length)).toEqual(items);
  });

  it("says a block holds beside an undetermined step", async () => {
    await open("external-private", testPathsDb, "deny-undetermined");
    has("external-private cannot reach db on tcp/0-65535: db's ingress policies have no rule that allows it.");
    has("Another step could not be decided, but the block holds either way.");
    const items = chain();
    expect(items).toHaveLength(4);
    has("Destination endpoint", flat(items[2]!));
    has("Undetermined", flat(items[2]!));
    has("Workload kind unsupported", flat(items[2]!));
  });

  it("shows five policies and folds the other seven", async () => {
    const u = userEvent.setup();
    await open("external-private", testPathsDb, "many-policies");
    const step = chain()[1]!;
    const more = step.querySelector("details")!;
    has("and 7 more", flat(more.querySelector("summary")!));
    const outside = () => {
      const clone = step.cloneNode(true) as HTMLElement;
      clone.querySelector("details")!.remove();
      return clone.textContent ?? "";
    };
    expect(outside().match(/data\/policy-\d\d/g)).toHaveLength(5);
    expect(more.open).toBe(false);
    await u.click(more.querySelector("summary")!);
    expect(more.open).toBe(true);
    expect(more.textContent!.match(/data\/policy-\d\d/g)).toHaveLength(7);
    expect(more.textContent).toContain("data/policy-12");
  });
});

describe("allowed and unknown paths", () => {
  it("says an allow path is allowed and names the rule", async () => {
    await open(testPathsReader, testPathsDb);
    has("reader can reach db on tcp/0-65535.");
    has("No examined gate blocks it. Parts Suiro does not examine could still block it.");
    const items = chain();
    expect(items).toHaveLength(4);
    has("Egress policy", flat(items[1]!));
    has("No policy selects reader; this step passes.", flat(items[1]!));
    for (const s of ["Ingress policy", "Passes", "Allowed by", "spec.ingress[0]"]) has(s, flat(items[2]!));
    expect(items[1]!.querySelector(".ui-icon-done")).not.toBeNull();
  });

  it("gives an unknown path its reason with the next step, explained once", async () => {
    await open(testPathsScratch, testPathsDb);
    has("Suiro cannot tell whether scratch can reach db on tcp/0-65535.");
    within(testPathsPanel()).getByRole("heading", { level: 3, name: "Reasons" });
    const r = reasonLabel("namespace-labels-unknown");
    has(r.label);
    has("Declare the namespace with its labels in a registered repository, or ask your Suiro admin to add them to the cluster profile.");
    expect(text().split(squash(r.title!))).toHaveLength(2);
    const step = chain()[2]!;
    for (const s of ["Ingress policy", "Undetermined", "Depends on", r.label, "spec.ingress[0]"]) has(s, flat(step));
    expect(step.querySelector(".ui-icon-dashed")).not.toBeNull();
    // A passing step that does not decide the outcome is muted; the undetermined one never is.
    expect(chain()[1]!.outerHTML).toContain("muted");
    expect(step.className).not.toContain("muted");
  });

  it("never describes an undetermined step with no members as passing", async () => {
    await open("external-private", "k8s:apps/Deployment/calico/c", "default", "kinds");
    const step = chain()[1]!;
    has("Undetermined", flat(step));
    expect(step.textContent).not.toMatch(/pass/i);
  });

  it("goes to another path's answer when another row opens", async () => {
    const u = userEvent.setup();
    await open(testPathsReader, testPathsDb);
    const a = await until(() => {
      const el = document.querySelector<HTMLElement>(`a[data-path="${testPathsMailer} → ${testPathsDb} : tcp/0-65535"]`);
      if (!el) throw new Error("no row");
      return el;
    });
    await u.click(a);
    await see("mailer cannot reach db on tcp/0-65535");
    testPathsPanelHeading("mailer → db");
    expect(screen.queryByText(/can reach db on/)).toBeNull();
  });
});
