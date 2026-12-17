// One application registered in several environments: the file the panel suggests, the status it follows, and
// how a source is named on an environment's pages.
import "@testing-library/jest-dom/vitest";
import { within } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { fixture, renderPage, until, type Doc } from "./environments-helpers";
import { testOverviewSquash } from "./overview-helpers";
import { fakePathsOn, fakePathsReply, testPathsPanel, testPathsRef, testPathsSetup } from "./paths-helpers";
import * as h from "./register-helpers";

const api = testPathsSetup();
beforeEach(() => sessionStorage.clear());

const pageText = () => testOverviewSquash(document.body.textContent ?? "");
const shows = (text: string) => until(() => expect(pageText()).toContain(testOverviewSquash(text)));

/** Everything a reader can get from the page: its text and its title, aria-label and value attributes. */
function readable(): string {
  const body = document.body.cloneNode(true) as HTMLElement;
  // The test's own address probe is not part of the page.
  body.querySelector('[data-testid="where"]')?.remove();
  const attributes = Array.from(body.querySelectorAll("[title], [aria-label], input"), (el) =>
    ["title", "aria-label", "value"].map((a) => el.getAttribute(a) ?? "").join(" "),
  );
  return [body.textContent ?? "", ...attributes].join("\n");
}
/** `id` is the source ID of a registered application; the page must not print its environment part. */
function expectShortNames(...ids: string[]): void {
  const all = readable();
  for (const id of ids) {
    const at = all.indexOf(id);
    expect(at < 0 ? "" : all.slice(Math.max(0, at - 60), at + id.length + 30), `${id} is printed in full`).toBe("");
  }
}

describe("the suggested file (criterion 8)", () => {
  const values = (environment: string) => ({
    ...h.testRegNew,
    environmentMode: "existing",
    newEnvironment: "",
    existingEnvironment: environment,
  });

  it.each(["kinds", "cluster-namespaces"])("payments/api for %s goes under that environment's folder", async (env) => {
    h.testRegSeed(values(env));
    renderPage({ path: "/environments?register=files" });
    await h.testRegOpen();
    const path = `applications/${env}/payments/api.yaml`;
    const block = await until(() => h.testRegIn().getByRole("region", { name: path }));
    expect(block.querySelector("pre")!.textContent).toContain(`environment: "${env}"`);
    const others = h
      .testRegIn()
      .getAllByRole("region")
      .filter((r) => r !== block && r.querySelector("pre"));
    expect(others).toHaveLength(0);
  });
});

describe("the status step (criterion 8)", () => {
  const STORE = "data/store";
  /** data/store is read in cluster-namespaces and refused in kinds. */
  function twoRegistrations(kinds: (item: Doc) => Doc[]) {
    const connected = fixture("sources-cluster-namespaces-connected");
    const refused = fixture("sources-cluster-namespaces-access-error");
    const item = { ...refused.items[0], id: "kinds/data/store" };
    api.server.use(
      fakePathsOn("/api/v1/environments/cluster-namespaces/sources", () => fakePathsReply(connected)),
      fakePathsOn("/api/v1/environments/kinds/sources", () => fakePathsReply({ items: kinds(item) })),
    );
  }
  async function status(environment: string) {
    h.testRegSeed({ ...h.testRegStore, existingEnvironment: environment }, { addedAt: new Date().toISOString() });
    renderPage({ path: `/environments?register=status&environment=${environment}` });
    await h.testRegOpen();
  }
  const progress = (text: string) => until(() => expect(h.testRegProgressText()).toContain(text));

  it("shows the registration of the environment it was registered for: cluster-namespaces", async () => {
    twoRegistrations((item) => [item]);
    await status("cluster-namespaces");
    await h.testRegHas("Read · commit 3f9c2a7");
    expect(h.testRegText()).not.toContain("Access error");
    expectShortNames("cluster-namespaces/data/store", "kinds/data/store");
  });

  it("shows the registration of the environment it was registered for: kinds", async () => {
    twoRegistrations((item) => [item]);
    await status("kinds");
    await progress(`${STORE} · Suiro cannot access this repository.`);
    expect(h.testRegText()).not.toContain("Read · commit");
    expectShortNames("cluster-namespaces/data/store", "kinds/data/store");
  });

  it("waits while only the other environment lists the application", async () => {
    twoRegistrations(() => []);
    await status("kinds");
    await progress(`kinds is listed; waiting for the server to list ${STORE}.`);
    expect(h.testRegText()).not.toContain("Read · commit");
  });
});

describe("an environment's pages name a source without the environment (criterion 9)", () => {
  const STORE = "cluster-namespaces/data/store";

  it("Overview: the sources that were read", async () => {
    renderPage({ path: "/e/cluster-namespaces" });
    await shows("data/store");
    await shows("https://github.com/example/store");
    expectShortNames(STORE);
  });

  it("Overview: problem lines, and aws/ and cluster/ sources as they are", async () => {
    const analysis = fixture("analysis-29-unknown-values");
    analysis.problems = [STORE, "aws/cluster-namespaces", "cluster/cluster-namespaces"].map((subject) => ({
      reason: "future-code",
      subject,
      message: "said by the server",
      origin: { source: subject, file: "manifests.yaml", line: 7 },
    }));
    api.server.use(
      fakePathsOn("/api/v1/environments", () => fakePathsReply(fixture("environments-unknown-values"))),
      fakePathsOn("/api/v1/analyses/29", () => fakePathsReply(analysis)),
    );
    renderPage({ path: "/e/cluster-namespaces" });
    await shows("data/store · future-code said by the server");
    await shows("aws/cluster-namespaces · future-code");
    await shows("cluster/cluster-namespaces · future-code");
    expectShortNames(STORE);
  });

  it("Overview: findings of an expectations file", async () => {
    renderPage({ path: "/e/expectations" });
    await shows("payments/api");
    await shows("web-reaches-metrics");
    // Unfolded or not, what the page holds is checked.
    expectShortNames("expectations/payments/api");
  });

  it("Paths: the path panel's gate origins and information", async () => {
    const q = new URLSearchParams({
      "path.source": "external-private",
      "path.destination": "k8s:apps/Deployment/data/db",
      "path.ports": "tcp/0-65535",
    });
    expect(testPathsRef("external-private", "db")).toContain("external-private");
    renderPage({ path: `/e/cluster-namespaces/paths?${q.toString()}` });
    await until(() => expect(within(testPathsPanel()).getByRole("heading", { level: 2 })).toBeInTheDocument());
    await shows("declared in data/store");
    await until(() => expect(testOverviewSquash(testPathsPanel().textContent ?? "")).toContain("manifests.yaml"));
    expectShortNames(STORE);
  });

  it("Paths: an environment with a problem in its path list", async () => {
    renderPage({ path: "/e/expectations/paths" });
    await until(() => expect(document.querySelector('[aria-busy="true"]')).toBeNull());
    await shows("payments");
    expectShortNames("expectations/payments/api");
  });
});
