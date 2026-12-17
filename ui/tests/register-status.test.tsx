import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AppProviders } from "../src/app/providers";
import { formatWhen } from "../src/lib/time";
import { RegistrationProgress } from "../src/registrations/progress";
import { advance, fakeClock, fixture, hold, pend, problem500, renderPage, testQueryClient, until, where } from "./environments-helpers";
import * as h from "./register-helpers";

const api = h.testRegSetup();

const ENV = "cluster-namespaces";
const APP = "data/store";
const PATH = `/environments?register=status&environment=${ENV}`;
const MIN = 60_000;
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
const follow = [{ id: `${ENV}/${APP}`, repoURL: "https://github.com/example/store", path: ".", targetRevision: "main" }];
const LATE = "Taking longer than expected. The file may have been rejected; check the pull request and the server log.";
const CLOSE_NEW = "You can close this panel; the environment list keeps showing its progress.";
const CLOSE_EXISTING = "You can close this panel; the environment's Overview shows its sources.";
const WAITING = `Waiting for the server to list ${ENV}.`;
const READING = "Suiro is reading the sources listed below.";
const STALE = "The progress may be out of date.";
/** The same application registered with a new environment. */
const asNew = { ...h.testRegStore, environmentMode: "new", newEnvironment: ENV, existingEnvironment: "" };

const control = (name: string) => h.testRegQueryControl(name);

function listedWith(sources: string, list = "environments-no-analysis") {
  api.setList(fixture(list));
  api.setSources(ENV, "sources-cluster-namespaces-" + sources);
}
async function open(values: object = h.testRegStore, extra: object = { addedAt: new Date().toISOString() }) {
  h.testRegSeed(values, extra);
  renderPage({ path: PATH });
  await h.testRegOpen();
}
const progressHas = (text: string) => until(() => expect(h.testRegProgressText()).toContain(text));

describe("status step", () => {
  it("M21: not listed: waiting, the followed app unread, the close note and only Close", async () => {
    api.setList(fixture("environments-empty"));
    await open(asNew);
    await progressHas(WAITING);
    await h.testRegHas("Not read yet");
    expect(h.testRegText()).toContain("https://github.com/example/store · . · main");
    expect(h.testRegText()).toContain(CLOSE_NEW);
    expect(control("Close")).not.toBeNull();
    expect(control("Dismiss")).toBeNull();
    expect(control("Open environment")).toBeNull();
    expect(api.sourceCalls()).toBe(0);
    expect(api.analysisCalls()).toBe(0);
  });

  it("M22: late after 10 minutes: warning, Dismiss left of Close, no close note", async () => {
    fakeClock();
    api.setList(fixture("environments-empty"));
    pend({ environment: ENV, createdAt: ago(9 * MIN), values: asNew });
    await open(asNew, { addedAt: ago(9 * MIN) });
    await progressHas(WAITING);
    expect(h.testRegQueryNote(LATE)).toBeNull();
    expect(control("Dismiss")).toBeNull();
    await advance(90_000);
    await until(() => h.testRegNote(LATE));
    expect(h.testRegText()).not.toContain(CLOSE_NEW);
    const dismiss = h.testRegControl("Dismiss");
    expect(dismiss.compareDocumentPosition(h.testRegControl("Close")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(control("Open environment")).toBeNull();
  });

  it("M23: Dismiss removes the entry, closes the panel and keeps the values", async () => {
    api.setList(fixture("environments-empty"));
    pend({ environment: ENV, createdAt: ago(11 * MIN), values: asNew }, { environment: "other", createdAt: ago(0) });
    await open(asNew, { addedAt: ago(11 * MIN) });
    await until(() => h.testRegControl("Dismiss"));
    h.testRegPress("Dismiss");
    await until(() => expect(h.testRegQueryDialog()).toBeNull());
    expect(where()).toBe("/environments");
    const stored = localStorage.getItem("suiro.pendingRegistrations")!;
    expect(stored).not.toContain(ENV);
    expect(stored).toContain("other");
    const state = JSON.parse(sessionStorage.getItem(h.TEST_REG_STATE_KEY)!) as { addedAt?: string; values: { team: string } };
    expect(state.addedAt).toBeUndefined();
    expect(state.values.team).toBe("data");
  });

  it("M24: listed but the app is not: says so and offers Open environment", async () => {
    listedWith("empty");
    await open();
    await progressHas(`${ENV} is listed; waiting for the server to list ${APP}.`);
    expect(control("Open environment")).not.toBeNull();
    expect(control("Close")).not.toBeNull();
    expect(h.testRegText()).toContain(CLOSE_EXISTING);
  });

  it("M25: sources not found reads as M21", async () => {
    api.setList(fixture("environments-no-analysis"));
    await open();
    await until(() => expect(api.sourceCalls()).toBeGreaterThan(0));
    await progressHas(WAITING);
    await h.testRegHas("Not read yet");
  });

  it("D18: sources not found, environment listed: Open environment is offered", async () => {
    api.setList(fixture("environments-no-analysis"));
    await open();
    await until(() => expect(api.sourceCalls()).toBeGreaterThan(0));
    await progressHas(WAITING);
    await until(() => expect(control("Open environment")).not.toBeNull());
    expect(control("Close")).not.toBeNull();
  });

  it("D18: sources not found, environment not listed: no Open environment", async () => {
    api.setList(fixture("environments-empty"));
    await open(asNew);
    await until(() => expect(api.log.filter((u) => u.endsWith("/environments")).length).toBeGreaterThan(0));
    await progressHas(WAITING);
    await new Promise((r) => setTimeout(r, 300));
    expect(control("Open environment")).toBeNull();
    expect(control("Close")).not.toBeNull();
  });

  it("M22: no late note while the first sources request is pending; it shows once sources answer without the app", async () => {
    api.setList(fixture("environments-no-analysis"));
    const held = hold();
    api.sources.set(ENV, held.reply);
    pend({ environment: ENV, createdAt: ago(11 * MIN), values: h.testRegStore });
    await open(h.testRegStore, { addedAt: ago(11 * MIN) });
    await until(() => expect(api.sourceCalls()).toBeGreaterThan(0));
    await new Promise((r) => setTimeout(r, 500));
    expect(document.body.textContent).not.toContain("Taking longer than expected");
    expect(control("Dismiss")).toBeNull();
    held.release({ body: fixture("sources-cluster-namespaces-empty") });
    await progressHas(`${ENV} is listed; waiting for the server to list ${APP}.`);
    await until(() => h.testRegNote(LATE));
    expect(control("Dismiss")).not.toBeNull();
  });

  it("M26: connecting: reading", async () => {
    listedWith("connecting");
    await open();
    await progressHas(READING);
    await h.testRegHas("Connecting");
    expect(control("Open environment")).not.toBeNull();
    expect(control("Close")).not.toBeNull();
    expect(control("Dismiss")).toBeNull();
  });

  it("M27: access error: label, server message and next step", async () => {
    listedWith("access-error");
    await open();
    await progressHas(`${APP} · Suiro cannot access this repository.`);
    await progressHas("The analysis runs without it.");
    await h.testRegHas("Access error");
    expect(h.testRegText()).toContain("gitcollector: GitHub denied access to the repository");
    expect(h.testRegText()).toContain(
      "Install the Suiro GitHub App on the repository, add the repository to the installation, or ask your GitHub admin to resume it.",
    );
    expect(h.testRegText()).not.toContain("Last read");
    expect(control("Open environment")).not.toBeNull();
  });

  it("M27: read error: also names the read still in use", async () => {
    listedWith("read-error");
    await open();
    await h.testRegHas("Read error");
    expect(h.testRegText()).toContain('gitcollector: target revision not found: "release"');
    expect(h.testRegText()).toContain(
      "Check the branch or tag in the registration; the detail below has the collector's message. " +
        "The read from commit 3f9c2a7 stays in use.",
    );
    expect(h.testRegText()).not.toContain("Last read");
  });

  it("M28: a shared link to an environment without applications", async () => {
    listedWith("empty");
    renderPage({ path: PATH });
    await h.testRegOpen();
    await progressHas("No application is registered in this environment. It is analyzed once one is.");
  });

  it("M29: read, not yet analyzed", async () => {
    listedWith("connected");
    await open();
    await progressHas("The sources are read; Suiro is analyzing them.");
    expect(control("Open environment")).not.toBeNull();
  });

  it("M30: done: the Registered card and only Open environment", async () => {
    listedWith("connected", "environments");
    await open();
    const when = formatWhen(fixture("environments").items[0].baseline.createdAt, new Date());
    await progressHas(`Done · ${when}`);
    expect(h.testRegText()).toContain(`${ENV} · 1 application`);
    expect(h.testRegText()).toContain(`Read · commit 3f9c2a7 · ${formatWhen("2026-12-09T15:55:00Z", new Date())}`);
    expect(h.testRegText()).not.toContain(CLOSE_EXISTING);
    expect(control("Open environment")).not.toBeNull();
    expect(control("Close")).toBeNull();
    expect(control("Dismiss")).toBeNull();
    expect(control("Close panel")).not.toBeNull();
  });

  it("M31: partial shows its generic line", async () => {
    api.setList(fixture("environments-partial"));
    api.setSources("kinds", "sources-kinds-connected");
    h.testRegSeed({ ...h.testRegStore, existingEnvironment: "kinds", team: "shop", name: "app" });
    renderPage({ path: "/environments?register=status&environment=kinds" });
    await h.testRegOpen();
    await progressHas("Partial · ");
    await progressHas("Some inputs were not usable; the environment shows which.");
  });

  it("M31: failed shows its generic line", async () => {
    listedWith("connected", "environments-first-failed");
    api.setAnalysis(1, fixture("analysis-1-failed"));
    await open();
    await progressHas("Failed · ");
    await progressHas("The analysis did not finish; the environment shows why.");
    expect(control("Close")).toBeNull();
  });

  it("M32: no workloads", async () => {
    listedWith("connected", "environments");
    api.setAnalysis(1, fixture("analysis-1-no-workloads"));
    await open();
    await progressHas(`No workloads were found in ${APP}.`);
    await progressHas("Check the path and the branch in the registration.");
  });

  it.each([
    ["unreachable", "network" as const, "Can't reach the Suiro server."],
    ["HTTP 500", problem500, "The Suiro server returned an error (HTTP 500)."],
  ])("M33: a first list failure (%s) shows a note without the stale remark", async (_l, reply, message) => {
    api.list = reply;
    await open();
    await until(() => h.testRegNote(message), 15_000);
    expect(h.testRegText()).not.toContain(STALE);
    await progressHas(WAITING);
  });

  it("M33: a later failure keeps the progress, says it may be stale, and clears on success", async () => {
    fakeClock();
    listedWith("connecting");
    await open();
    await progressHas(READING);
    api.list = problem500;
    await advance(5200);
    await until(() => h.testRegNote(`The Suiro server returned an error (HTTP 500). ${STALE}`));
    expect(h.testRegProgressText()).toContain(READING);
    api.setList(fixture("environments-no-analysis"));
    await advance(5200);
    await until(() => expect(h.testRegQueryNote(STALE)).toBeNull());
  });

  it.each([
    ["500", () => api.setSources(ENV, "sources-cluster-namespaces-error", 500)],
    ["unreachable", () => void api.sources.set(ENV, "network")],
  ])("M34: sources %s", async (_l, arrange) => {
    api.setList(fixture("environments-no-analysis"));
    arrange();
    await open();
    await progressHas("Source status is not available right now.");
    expect(h.testRegText()).toContain("Status not available");
    expect(control("Open environment")).not.toBeNull();
  });

  it("M35: the analysis summary cannot be read", async () => {
    listedWith("connected", "environments");
    api.setAnalysisReply(1, problem500);
    await open();
    await progressHas("Details of the analysis are not available.");
    expect(h.testRegProgressText()).toContain("Done · ");
  });

  it("M36: Open environment goes to the environment and closes the panel", async () => {
    listedWith("connected", "environments");
    await open();
    await until(() => h.testRegControl("Open environment"));
    h.testRegPress("Open environment");
    await until(() => expect(where()).toBe(`/e/${ENV}`));
    expect(h.testRegQueryDialog()).toBeNull();
  });

  it("M31: a failed Result shows the deny x-circle, not the done check", async () => {
    const shapes = (el: Element) => Array.from(el.querySelectorAll("svg")).map((svg) => svg.innerHTML);
    const resultStep = () => h.testRegProgress().children[3]!;

    listedWith("connected", "environments");
    await open();
    await progressHas("Done · ");
    const check = shapes(resultStep());
    expect(check.length).toBeGreaterThan(0);
    cleanup();

    listedWith("access-error");
    await open();
    await h.testRegHas("Access error");
    const accessError = shapes(h.testRegDialog());
    cleanup();

    listedWith("connected", "environments-first-failed");
    api.setAnalysis(1, fixture("analysis-1-failed"));
    await open();
    await progressHas("Failed · ");
    const failed = shapes(resultStep());
    expect(failed.length).toBeGreaterThan(0);
    for (const shape of failed) expect(check).not.toContain(shape);
    // The x-circle of the access-error row is the deny icon.
    expect(failed.some((shape) => accessError.includes(shape))).toBe(true);
  });

  it("M36: Open environment does not move focus onto an opener, unlike Close", async () => {
    const opener = document.createElement("button");
    opener.setAttribute("data-register-opener", "");
    opener.textContent = "outside opener";
    document.body.appendChild(opener);
    const onOpener = () => document.activeElement?.hasAttribute("data-register-opener") ?? false;
    try {
      listedWith("connected", "environments");
      await open();
      await until(() => h.testRegControl("Open environment"));
      // Control: closing restores focus to an opener.
      h.testRegPress("Close panel");
      await until(() => expect(h.testRegQueryDialog()).toBeNull());
      await until(() => expect(onOpener()).toBe(true));

      await h.testRegBack();
      await h.testRegOpen();
      await until(() => h.testRegControl("Open environment"));
      (document.activeElement as HTMLElement | null)?.blur();
      h.testRegPress("Open environment");
      await until(() => expect(where()).toBe(`/e/${ENV}`));
      expect(h.testRegQueryDialog()).toBeNull();
      await new Promise((r) => setTimeout(r, 300));
      expect(onOpener()).toBe(false);
    } finally {
      opener.remove();
    }
  });

  it("M37: from a pending entry in a fresh tab: follows its application and can go back to the form", async () => {
    api.setList(fixture("environments-empty"));
    pend({ environment: ENV, createdAt: ago(11 * MIN), values: asNew });
    renderPage({ path: PATH });
    await h.testRegOpen();
    await h.testRegHas("https://github.com/example/store · . · main");
    await until(() => h.testRegNote(LATE));
    h.testRegPress("Back to step 1, Details");
    await until(() => expect(h.testRegBox("Team")).toHaveValue("data"));
    expect(h.testRegBox("Environment name")).toHaveValue(ENV);
  });

  it("M37: values of another environment are kept and the earlier steps are not buttons", async () => {
    api.setList(fixture("environments-empty"));
    pend({ environment: ENV, createdAt: ago(0), values: asNew });
    h.testRegSeed(h.testRegNew);
    renderPage({ path: PATH });
    await h.testRegOpen();
    await h.testRegHas("https://github.com/example/store · . · main");
    expect(h.testRegSteps().querySelector("button")).toBeNull();
    expect(sessionStorage.getItem(h.TEST_REG_STATE_KEY)).toContain("payments-dev");
  });
});

describe("requests", () => {
  it("polls sources every 5 s until finished and fetches the analysis once", async () => {
    fakeClock();
    listedWith("connecting");
    await open();
    await progressHas(READING);
    const first = api.sourceCalls();
    await advance(5200);
    await until(() => expect(api.sourceCalls()).toBeGreaterThan(first));
    listedWith("connected", "environments");
    await advance(10_400);
    await progressHas("Done · ");
    const done = api.sourceCalls();
    await advance(20_000);
    expect(api.sourceCalls()).toBe(done);
    expect(api.analysisCalls(1)).toBe(1);
    expect(h.testRegQueryDialog()).not.toBeNull();
  });

  it("requests sources only once the environment is listed, and none after Close", async () => {
    fakeClock();
    api.setList(fixture("environments-empty"));
    api.setSources(ENV, "sources-cluster-namespaces-connecting");
    await open(asNew);
    await progressHas(WAITING);
    await advance(11_000);
    expect(api.listCalls()).toBeGreaterThanOrEqual(2);
    expect(api.sourceCalls()).toBe(0);
    api.setList(fixture("environments-no-analysis"));
    await advance(5200);
    await until(() => expect(api.sourceCalls()).toBeGreaterThan(0));
    await progressHas(READING);
    h.testRegPress("Close");
    await until(() => expect(h.testRegQueryDialog()).toBeNull());
    const n = api.sourceCalls();
    await advance(20_000);
    expect(api.sourceCalls()).toBe(n);
  });

  it("stops polling sources once the panel is closed", async () => {
    fakeClock();
    listedWith("connecting");
    await open();
    await progressHas(READING);
    h.testRegPress("Close");
    await until(() => expect(h.testRegQueryDialog()).toBeNull());
    const n = api.sourceCalls();
    await advance(20_000);
    expect(api.sourceCalls()).toBe(n);
  });
});

describe("RegistrationProgress alone", () => {
  const alone = (props: Parameters<typeof RegistrationProgress>[0]) =>
    render(
      <AppProviders queryClient={testQueryClient()}>
        <RegistrationProgress {...props} />
      </AppProviders>,
    );

  it("renders only the progress list", async () => {
    listedWith("connecting");
    alone({ environment: ENV });
    await progressHas(READING);
    expect(h.testRegProgress().tagName).toBe("OL");
    expect(h.testRegProgress().children).toHaveLength(4);
    expect(screen.queryByRole("heading")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.body.textContent).not.toContain("https://github.com/example/store");
    expect(document.body.textContent).not.toContain("You can close this panel");
  });

  it("shows the same steps as the panel for a followed app", async () => {
    listedWith("empty");
    alone({ environment: ENV, follow, since: ago(0) });
    await progressHas(`${ENV} is listed; waiting for the server to list ${APP}.`);
  });

  it("leaves the late warning to the panel", async () => {
    api.setList(fixture("environments-empty"));
    alone({ environment: ENV, follow, since: ago(11 * MIN) });
    await progressHas(WAITING);
    expect(document.body.textContent).not.toContain("Taking longer than expected");
  });

  it("M28: shows that no application is registered", async () => {
    listedWith("empty");
    alone({ environment: ENV });
    await progressHas("No application is registered in this environment. It is analyzed once one is.");
  });
});
