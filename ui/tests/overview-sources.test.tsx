import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { formatWhen } from "../src/lib/time";
import { advance, fakeClock, fixture, hold, renderPage, setVisibility, until, type Doc } from "./environments-helpers";
import {
  testOverviewButton,
  testOverviewClick,
  testOverviewH2,
  testOverviewHas,
  testOverviewLacks,
  testOverviewProblem,
  testOverviewQueryH2,
  testOverviewSection,
  testOverviewSetup,
} from "./overview-helpers";

const api = testOverviewSetup();
const ENV = "cluster-namespaces";
const SHA = "3f9c2a7d1b8e4c6a9d05f1e2b7a4c8d9e0f12a34";
const AT = "2026-12-09T15:55:00Z";
const LOAD_ERROR = "Could not load what was read.";
const NONE = "No application is registered in this environment.";
const NONE_WAITING = "No application is registered in this environment, so nothing is analyzed yet.";

const read = () => testOverviewSection("What was read");
const has = (s: string) => testOverviewHas(s, read());
const lacks = (s: string) => testOverviewLacks(s, read());
const later = () => fakeClock(new Date(2026, 11, 10, 12, 0, 0));
const when = () => formatWhen(AT, new Date());

function show(sources: Doc) {
  api.setSources(ENV, sources);
  later();
  renderPage({ path: "/e/" + ENV });
  return until(() => has("data/store"));
}
/** The recorded connected row with some fields replaced; `undefined` removes a field. */
function edited(changes: Record<string, unknown>) {
  const body = fixture("sources-cluster-namespaces-connected");
  Object.assign(body.items[0], changes);
  return body;
}

describe("rows", () => {
  it("shows application, source and a Read state with commit and time", async () => {
    await show(fixture("sources-cluster-namespaces-connected"));
    has("Application");
    has("Source");
    has("State");
    has("https://github.com/example/store");
    has("(root) · main");
    has(`Read · commit 3f9c2a7 · ${when()}`);
    expect(lacks(SHA)).toBe(true);
    expect(document.querySelector(`[title="${SHA}"]`)).toHaveTextContent("3f9c2a7");
    expect(document.querySelector(`time[datetime="${AT}"]`)).toHaveTextContent(when());
  });

  it("lists every source with its own path", async () => {
    const body = fixture("sources-cluster-namespaces-connected");
    body.items.unshift({
      ...body.items[0],
      id: "cluster/lab",
      repoURL: "https://github.com/example/lab",
      path: "deploy/prod",
      targetRevision: "v2",
    });
    await show(body);
    has("cluster/lab");
    has("https://github.com/example/lab");
    has("deploy/prod · v2");
    has("(root) · main");
    expect(read().indexOf("cluster/lab")).toBeLessThan(read().indexOf("data/store"));
  });

  it("connecting without a commit", async () => {
    await show(fixture("sources-cluster-namespaces-connecting"));
    has("Connecting");
    expect(lacks("commit")).toBe(true);
    expect(lacks("Not read")).toBe(true);
  });

  it("connecting with an earlier read shows Read", async () => {
    await show(edited({ state: "connecting" }));
    has(`Read · commit 3f9c2a7 · ${when()}`);
    expect(lacks("Connecting")).toBe(true);
  });

  it("a read without a revision omits the commit", async () => {
    await show(edited({ revision: undefined }));
    has(`Read · ${when()}`);
    expect(lacks("commit")).toBe(true);
  });

  it("access error: cause and next step, no Last read", async () => {
    await show(fixture("sources-cluster-namespaces-access-error"));
    has("Not read · The Suiro GitHub App cannot access this repository");
    has("Install the Suiro GitHub App on the repository.");
    expect(lacks("Last read")).toBe(true);
    expect(lacks("GitHub denied access")).toBe(true);
  });

  it("read error: collector message and the earlier read", async () => {
    await show(fixture("sources-cluster-namespaces-read-error"));
    has('Not read · gitcollector: target revision not found: "release"');
    has(`Last read · commit 3f9c2a7 · ${when()}`);
  });

  it.each([
    ["access-denied", "The Suiro GitHub App cannot access this repository", "Install the Suiro GitHub App on the repository."],
    ["source-unread", "No complete read of this source yet", "Check the repository address, the branch and the path."],
    ["source-path-missing", "The registered path does not exist at this commit", "Check the path in the registration."],
    ["render-failed", "The manifests could not be rendered", "Check that the manifests render."],
    ["render-timeout", "Rendering the manifests took too long", ""],
    ["render-limit", "The source is over a size limit", ""],
    [
      "remote-resource",
      "Rendering needs something outside the repository",
      "Pin chart dependencies in Chart.lock; remote bases and plugins are not fetched.",
    ],
    ["chart-dependency-unavailable", "A chart dependency could not be fetched", ""],
    ["symlink-unresolved", "A symbolic link under the path points outside the repository", ""],
    ["submodule-unread", "A submodule under the path is not read", ""],
    ["conflicting-resource", "Two sources define the same object differently", ""],
    ["ip-family-unsupported", "The cluster is IPv6; only IPv4 is modelled", ""],
    ["object-invalid", "An object the API server would reject", ""],
    ["number-too-large", "A number in the manifests is too large to read exactly", ""],
    ["snapshot-limit", "The read holds more objects than the limit", ""],
    ["analysis-limit", "An analysis limit was reached; some pairs were not computed", ""],
    ["analysis-timeout", "The analysis did not finish within its time budget", ""],
    ["aws-controller-effect", "A kind that changes what the network allows is outside the model", ""],
    ["workload-kind-unsupported", "A kind creates pods the model does not see", ""],
  ])("reason %s has its table text", async (reason, cause, step) => {
    await show(edited({ state: "read-error", reason, message: "raw collector text", revision: undefined, readAt: undefined }));
    has(`Not read · ${cause}`);
    if (step) has(step);
    expect(lacks("raw collector text")).toBe(true);
  });

  it.each([
    ["an unlisted code with a message", { reason: "made-up-code", message: "x" }, "Not read · x"],
    ["an unlisted code without a message", { reason: "made-up-code", message: undefined }, "Not read · made-up-code"],
    ["no reason and no message", { reason: undefined, message: undefined }, "Not read · No cause given"],
  ])("%s", async (_t, changes, want) => {
    await show(edited({ state: "access-error", revision: undefined, readAt: undefined, ...changes }));
    has(want);
  });

  it("bundle mode without a read says Not read yet", async () => {
    await show(fixture("sources-cluster-namespaces"));
    has("Not read yet");
  });

  it("bundle mode with a read says Read", async () => {
    await show(edited({ state: undefined }));
    has(`Read · commit 3f9c2a7 · ${when()}`);
  });

  it("an unknown state is shown raw", async () => {
    await show(edited({ state: "paused", revision: undefined, readAt: undefined }));
    has("paused");
  });
});

describe("empty, pending and errors", () => {
  it("no applications with a result", async () => {
    api.setSources(ENV, fixture("sources-cluster-namespaces-empty"));
    renderPage({ path: "/e/" + ENV });
    await until(() => has(NONE));
    expect(lacks("nothing is analyzed yet")).toBe(true);
    expect(testOverviewH2("Result")).toBeInTheDocument();
  });

  it("no applications and no analysis", async () => {
    api.useList("environments-no-analysis");
    api.setSources(ENV, fixture("sources-cluster-namespaces-empty"));
    renderPage({ path: "/e/" + ENV });
    await until(() => has(NONE_WAITING));
    expect(testOverviewQueryH2("Progress")).toBeNull();
    expect(testOverviewQueryH2("Result")).toBeNull();
  });

  it("pending sources: the title without rows", async () => {
    const h = hold();
    api.sources.set(ENV, h.reply);
    renderPage({ path: "/e/" + ENV });
    await until(() => expect(api.sourcesCalls()).toBe(1));
    expect(testOverviewH2("What was read")).toBeInTheDocument();
    expect(lacks("data/store")).toBe(true);
    expect(lacks("No application is registered")).toBe(true);
    h.release({ body: fixture("sources-cluster-namespaces-connected") });
    await until(() => has("data/store"));
  });

  it("500: error block with Retry that brings the rows", async () => {
    api.sources.set(ENV, testOverviewProblem("sources-cluster-namespaces-error", 500));
    const u = userEvent.setup();
    renderPage({ path: "/e/" + ENV });
    await until(() => has(LOAD_ERROR));
    has("The Suiro server returned an error (HTTP 500).");
    await until(() => testOverviewH2("Result"));
    api.setSources(ENV, fixture("sources-cluster-namespaces-connected"));
    await u.click(testOverviewButton("Retry"));
    await until(() => has("data/store"));
    expect(lacks(LOAD_ERROR)).toBe(true);
  });

  it("Retry refetches only the sources, not the list or the summary", async () => {
    api.sources.set(ENV, testOverviewProblem("sources-cluster-namespaces-error", 500));
    later();
    renderPage({ path: "/e/" + ENV });
    await until(() => has(LOAD_ERROR), 2000);
    await until(() => screen.getByRole("img", { name: /^Paths:/ }), 2000);
    api.setSources(ENV, fixture("sources-cluster-namespaces-connected"));
    const list = api.listCalls();
    const analyses = api.analysisCalls();
    const sources = api.sourcesCalls();
    await testOverviewClick(testOverviewButton("Retry"));
    await until(() => has("data/store"), 1000);
    expect(api.sourcesCalls()).toBe(sources + 1);
    expect(api.listCalls()).toBe(list);
    expect(api.analysisCalls()).toBe(analyses);
  });

  it("404 shows the same error block", async () => {
    api.sources.set(ENV, testOverviewProblem("sources-not-found", 404));
    renderPage({ path: "/e/" + ENV });
    await until(() => has(LOAD_ERROR));
    has("The Suiro server returned an error (HTTP 404).");
    expect(testOverviewButton("Retry")).toBeInTheDocument();
  });

  it("unreachable shows the error block", async () => {
    api.sources.set(ENV, "network");
    renderPage({ path: "/e/" + ENV });
    await until(() => has(LOAD_ERROR));
    has("Can't reach the Suiro server.");
  });

  it("rows stay when a later poll fails", async () => {
    await show(fixture("sources-cluster-namespaces-connected"));
    api.sources.set(ENV, testOverviewProblem("sources-cluster-namespaces-error", 500));
    await advance(5200);
    await until(() => testOverviewHas("Showing data from"));
    has("data/store");
    expect(lacks(LOAD_ERROR)).toBe(true);
  });
});

describe("polling", () => {
  it("every 5 s while visible, not while hidden", async () => {
    await show(fixture("sources-cluster-namespaces-connected"));
    const n = api.sourcesCalls();
    await advance(5200);
    expect(api.sourcesCalls()).toBe(n + 1);
    await advance(5000);
    expect(api.sourcesCalls()).toBe(n + 2);
    setVisibility("hidden");
    await advance(1000);
    const m = api.sourcesCalls();
    await advance(30_000);
    expect(api.sourcesCalls()).toBe(m);
    setVisibility("visible");
    await advance(5200);
    expect(api.sourcesCalls()).toBeGreaterThan(m);
  });

  it("stops after leaving the environment", async () => {
    await show(fixture("sources-cluster-namespaces-connected"));
    screen.getByRole("link", { name: "Suiro, all environments" }).click();
    await advance(200);
    const n = api.sourcesCalls();
    await advance(20_000);
    expect(api.sourcesCalls()).toBe(n);
  });

  it("a change between polls shows up", async () => {
    await show(fixture("sources-cluster-namespaces-connecting"));
    has("Connecting");
    api.setSources(ENV, fixture("sources-cluster-namespaces-access-error"));
    await advance(5200);
    await until(() => has("Not read · The Suiro GitHub App cannot access this repository"));
    expect(lacks("Connecting")).toBe(true);
  });

  it("a waiting environment shows what is being read", async () => {
    api.useList("environments-no-analysis");
    await show(fixture("sources-cluster-namespaces-connecting"));
    has("Connecting");
  });
});
