// The register panel's status step: source cards, the step-1 note and the result notes.
import "@testing-library/jest-dom/vitest";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AppProviders } from "../src/app/providers";
import { RegistrationProgress } from "../src/registrations/progress";
import { fixture, renderPage, testQueryClient, until, type Doc } from "./environments-helpers";
import * as h from "./register-helpers";

const api = h.testRegSetup();
const ENV = "cluster-namespaces";
const APP = "data/store";
const APP_ID = `${ENV}/${APP}`;

const APP_CAUSE =
  "The Suiro GitHub App is not installed on it, its installation does not cover this repository, or the installation is suspended.";
const ACCESS_NEXT =
  "Install the Suiro GitHub App on the repository, add the repository to the installation, or ask your GitHub admin to resume it.";
const ACCESS = "Suiro cannot access this repository.";
const DENIED = "gitcollector: GitHub denied access to the repository";
const WAIT =
  "Suiro has not finished reading this repository since it was registered or changed, or since the server started. " +
  "Nothing to do yet; this updates on its own.";
const UNREAD = "This source has no complete read yet.";
const NO_WORKLOADS =
  `No workloads were found in ${APP}. The registered paths hold no workload manifests at this commit. ` +
  "Check the path and the branch in the registration.";

const squash = (s: string) => s.replace(/\s+/g, "");
const progress = () => squash(h.testRegProgress().textContent ?? "");
const dialog = () => squash(h.testRegDialog().textContent ?? "");
const progressHas = (text: string) => until(() => expect(progress()).toContain(squash(text)));
const dialogHas = (text: string) => until(() => expect(dialog()).toContain(squash(text)));

async function open() {
  h.testRegSeed(h.testRegStore, { addedAt: new Date().toISOString() });
  renderPage({ path: `/environments?register=status&environment=${ENV}` });
  await h.testRegOpen();
}
function sources(name: string, list = "environments-no-analysis") {
  api.setList(fixture(list));
  api.setSources(ENV, "sources-cluster-namespaces-" + name);
}
/** An analyzed environment whose analysis 1 has these problems. */
function analyzed(problems: Doc[], base = "analysis-1", sourceName = "connected") {
  sources(sourceName, "environments");
  if (problems.length) {
    const list = fixture("environments");
    list.items[0].baseline.status = "partial";
    api.setList(list);
  }
  const a = fixture(base);
  a.problems = problems;
  if (problems.length) a.status = "partial";
  api.setAnalysisReply(1, { body: a });
}

describe("source cards", () => {
  it("access error: what, advice and the collector message", async () => {
    sources("access-error");
    await open();
    await dialogHas(`${APP_CAUSE} ${ACCESS_NEXT}`);
    await dialogHas(ACCESS);
    await dialogHas(DENIED);
  });

  it("read error: what, advice, the held read and the collector message", async () => {
    sources("read-error");
    await open();
    await dialogHas(
      "The branch or tag may not exist, or the read stopped part way. Check the branch or tag in the registration; " +
        "the detail below has the collector's message. The read from commit 3f9c2a7 stays in use.",
    );
    await dialogHas("The latest read failed.");
    await dialogHas('gitcollector: target revision not found: "release"');
  });

  it("connecting: what and advice", async () => {
    sources("connecting");
    await open();
    await dialogHas(WAIT);
    await dialogHas("Not read yet.");
  });

  it("bundle mode: Not read yet, without advice", async () => {
    api.setList(fixture("environments-no-analysis"));
    api.setSources(ENV, "sources-cluster-namespaces");
    await open();
    await dialogHas("Not read yet");
    expect(dialog()).not.toContain(squash("Nothing to do"));
    expect(dialog()).not.toContain(squash("Suiro has not finished reading"));
  });
});

describe("step-1 note", () => {
  it("names one broken source with what and message, then 'it'", async () => {
    sources("access-error");
    await open();
    await progressHas(`${APP} · ${ACCESS}`);
    await progressHas("The analysis runs without it.");
    expect(progress()).toContain(squash(DENIED));
    expect(progress()).not.toContain(squash("can't be read"));
  });

  it("names two broken sources, then 'them'", async () => {
    api.setList(fixture("environments-no-analysis"));
    const body = fixture("sources-cluster-namespaces-access-error");
    body.items.push({
      ...body.items[0],
      id: `${ENV}/data/queue`,
      application: "queue",
      state: "read-error",
      reason: undefined,
      message: "gitcollector: read stopped",
    });
    api.sources.set(ENV, { body });
    render(
      <AppProviders queryClient={testQueryClient()}>
        <RegistrationProgress environment={ENV} />
      </AppProviders>,
    );
    await progressHas("The analysis runs without them.");
    await progressHas(`${APP} · ${ACCESS}`);
    await progressHas("data/queue · The latest read failed.");
    await progressHas(DENIED);
    await progressHas("gitcollector: read stopped");
  });
});

describe("result notes", () => {
  it("an unknown code shows the code and its message", async () => {
    analyzed([{ reason: "future-code", subject: APP_ID, message: "a new reason" }]);
    await open();
    await progressHas(`${APP} · future-code a new reason`);
  });

  it("a warning beside an input problem is not listed", async () => {
    analyzed([
      { reason: "source-stale", subject: APP_ID, message: "stale text here" },
      { reason: "future-code", subject: APP_ID, message: "a new reason" },
    ]);
    await open();
    await progressHas(`${APP} · future-code a new reason`);
    expect(progress()).not.toContain(squash("stale text here"));
    expect(progress()).not.toContain(squash("an earlier read is in use"));
  });

  it("a done result with only a warning lists nothing", async () => {
    sources("connected", "environments");
    const a = fixture("analysis-1");
    a.problems = [{ reason: "source-stale", subject: APP_ID, message: "stale text here" }];
    api.setAnalysisReply(1, { body: a });
    await open();
    await progressHas("Done · ");
    await until(() => expect(api.analysisCalls(1)).toBe(1));
    await new Promise((r) => setTimeout(r, 300));
    expect(progress()).not.toContain(squash("stale text here"));
    expect(progress()).not.toContain(squash("an earlier read is in use"));
  });

  it("source-unread takes cause and next step from the record", async () => {
    analyzed(
      [{ reason: "source-unread", subject: APP_ID, message: "unread detail" }],
      "analysis-1-no-workloads",
      "access-error",
    );
    await open();
    await progressHas(`${APP} · ${UNREAD} ${APP_CAUSE} ${ACCESS_NEXT} unread detail`);
    expect(progress()).not.toContain(squash("No workloads"));
    expect(progress()).not.toContain(squash("Check the path"));
  });

  it("source-unread with a connected record points at Overview", async () => {
    analyzed([{ reason: "source-unread", subject: APP_ID, message: "unread detail" }]);
    await open();
    await progressHas(
      `${APP} · ${UNREAD} Its first read has not finished, or every read so far failed. ` +
        `See ${APP} under What was read on Overview. unread detail`,
    );
  });

  it("No workloads names the application", async () => {
    analyzed([], "analysis-1-no-workloads");
    await open();
    await progressHas(NO_WORKLOADS);
  });

  it("an app with an input problem and no workloads gets the problem, not No workloads", async () => {
    analyzed(
      [{ reason: "render-failed", subject: APP_ID, message: "bad yaml", origin: { source: APP_ID, file: "d.yaml", line: 3 } }],
      "analysis-1-no-workloads",
    );
    await open();
    await progressHas(`${APP} · The manifests could not be rendered.`);
    await progressHas("Fix the file shown below. bad yaml · d.yaml:3");
    expect(progress()).not.toContain(squash("No workloads"));
    expect(progress()).not.toContain(squash("Check the path"));
  });
});
