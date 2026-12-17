import "@testing-library/jest-dom/vitest";
import { within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderPage, until, where } from "./environments-helpers";
import appYaml from "./golden/registrations/G1/application.yaml?raw";
import envYaml from "./golden/registrations/G1/environment.yaml?raw";
import * as h from "./register-helpers";

const api = h.testRegSetup();

const ENV_PATH = "environments/payments-dev.yaml";
const APP_PATH = "applications/payments-dev/payments/api.yaml";
const EXISTING_APP_PATH = "applications/kinds/payments/api.yaml";
const REFUSED = "Your browser did not allow copying. The text below is selected; copy it with the keyboard.";
const DUPLICATE = "An application whose team and name are already registered in this environment is left out.";
const existing = { ...h.testRegNew, environmentMode: "existing", newEnvironment: "", existingEnvironment: "kinds" };

type Entry = { environment: string; createdAt: string; values: Record<string, unknown> };
const pending = () => JSON.parse(localStorage.getItem("suiro.pendingRegistrations") ?? "[]") as Entry[];

function fakeRegClipboard(mode: "ok" | "refused" | "missing") {
  const writeText = vi.fn<(text: string) => Promise<void>>(() =>
    mode === "ok" ? Promise.resolve() : Promise.reject(new DOMException("no", "NotAllowedError")),
  );
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: mode === "missing" ? undefined : { writeText } });
  return writeText;
}

async function open(values: object = h.testRegNew, mode: "ok" | "refused" | "missing" = "ok") {
  h.testRegSeed(values);
  // userEvent installs its own clipboard, so the fake goes in after it.
  const u = userEvent.setup();
  const writeText = fakeRegClipboard(mode);
  renderPage({ path: "/environments?register=files" });
  await h.testRegOpen();
  return { u, writeText };
}

const block = (path: string) => h.testRegIn().getByRole("region", { name: path });
const copy = (path: string) => within(block(path)).getByRole("button", { name: /^(Copy|Copied)$/ });
const pre = (path: string) => block(path).querySelector("pre")!;
/** The regions that are file blocks (other parts of the step may be regions too). */
const blocks = () => h.testRegIn().getAllByRole("region").filter((r) => r.querySelector("pre"));

describe("files step", () => {
  it("M15: a new environment gets the two files in order, with their exact content", async () => {
    await open();
    const regions = blocks();
    expect(regions).toHaveLength(2);
    expect(regions[0]).toBe(block(ENV_PATH));
    expect(regions[1]).toBe(block(APP_PATH));
    for (const [path, content] of [
      [ENV_PATH, envYaml],
      [APP_PATH, appYaml],
    ] as const) {
      expect(pre(path)).toHaveAttribute("tabindex", "0");
      expect(pre(path)).toHaveAttribute("aria-label", "Content of " + path);
      expect(pre(path).textContent?.trimEnd()).toBe(content.trimEnd());
      expect(copy(path)).toHaveAccessibleName("Copy");
      expect(copy(path)).toBeEnabled();
    }
    expect(h.testRegText()).toContain("How registration works");
    expect(h.testRegText()).toContain(DUPLICATE);
    const back = h.testRegControl("Back");
    const added = h.testRegControl("I've added the files");
    expect(back.compareDocumentPosition(added) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("M16: an existing environment gets only the application file and its instruction", async () => {
    await open(existing);
    expect(blocks()).toHaveLength(1);
    block(EXISTING_APP_PATH);
    expect(h.testRegText()).toContain(
      "Add the file under the registrations folder of the Suiro configuration repository and open a pull request. After the merge, the application appears in kinds within about 10 seconds.",
    );
    expect(h.testRegText()).toContain(DUPLICATE);
  });

  it("M17: Copy writes exactly the file, reads Copied and records a pending registration", async () => {
    const { u, writeText } = await open();
    await u.click(copy(APP_PATH));
    expect(writeText).toHaveBeenCalledWith(appYaml);
    await until(() => expect(copy(APP_PATH)).toHaveAccessibleName("Copied"));
    expect(copy(ENV_PATH)).toHaveAccessibleName("Copy");
    await until(() => expect(document.body.textContent).toContain(`Copied ${APP_PATH}.`));
    expect(pending()).toHaveLength(1);
    expect(pending()[0]).toMatchObject({ environment: "payments-dev", values: { team: "payments", name: "api" } });
    expect(Math.abs(Date.now() - Date.parse(pending()[0]!.createdAt))).toBeLessThan(60_000);
    await u.click(copy(ENV_PATH));
    expect(writeText).toHaveBeenLastCalledWith(envYaml);
    expect(pending()).toHaveLength(1);
  });

  it("M17: Copied is forgotten once step 2 is left", async () => {
    const { u } = await open();
    await u.click(copy(APP_PATH));
    await until(() => expect(copy(APP_PATH)).toHaveAccessibleName("Copied"));
    await u.click(h.testRegControl("Back"));
    await until(() => expect(where()).toContain("register=details"));
    await u.click(h.testRegControl("Continue"));
    await until(() => expect(copy(APP_PATH)).toHaveAccessibleName("Copy"));
  });

  it("M17: copying for an existing environment records nothing", async () => {
    const { u, writeText } = await open(existing);
    await u.click(copy(EXISTING_APP_PATH));
    expect(writeText).toHaveBeenCalledTimes(1);
    await until(() => expect(copy(EXISTING_APP_PATH)).toHaveAccessibleName("Copied"));
    expect(pending()).toEqual([]);
  });

  it.each(["refused", "missing"] as const)("M18: clipboard %s: the text is selected and nothing is recorded", async (mode) => {
    const { u } = await open(h.testRegNew, mode);
    await u.click(copy(APP_PATH));
    await until(() => h.testRegNote(REFUSED));
    expect(copy(APP_PATH)).toHaveAccessibleName("Copy");
    expect(window.getSelection()?.toString().trimEnd()).toBe(appYaml.trimEnd());
    expect(pending()).toEqual([]);
  });

  it.each([
    ["empty values", undefined],
    ["invalid values", { ...h.testRegNew, newEnvironment: "aws" }],
  ])("M19: files with %s is replaced by details", async (_label, values) => {
    if (values) h.testRegSeed(values);
    renderPage({ entries: ["/environments?q=before", "/environments?register=files"] });
    await h.testRegOpen();
    await until(() => expect(where()).toBe("/environments?register=details"));
    await h.testRegBack();
    await until(() => expect(where()).toBe("/environments?q=before"));
  });

  it("M20: I've added the files records the registration and shows its status", async () => {
    const { u } = await open();
    await u.click(h.testRegControl("I've added the files"));
    await until(() => expect(where()).toBe("/environments?register=status&environment=payments-dev"));
    expect(pending().map((e) => e.environment)).toEqual(["payments-dev"]);
    const state = JSON.parse(sessionStorage.getItem(h.TEST_REG_STATE_KEY)!) as { addedAt?: string };
    expect(Date.parse(state.addedAt ?? "")).not.toBeNaN();
  });

  it("M20: for an existing environment it records no pending entry", async () => {
    const { u } = await open(existing);
    await u.click(h.testRegControl("I've added the files"));
    await until(() => expect(where()).toBe("/environments?register=status&environment=kinds"));
    expect(pending()).toEqual([]);
  });

  it("renaming the environment replaces the entry written earlier, and only that one", async () => {
    localStorage.setItem(
      "suiro.pendingRegistrations",
      JSON.stringify([{ environment: "other", createdAt: new Date().toISOString() }]),
    );
    const { u } = await open();
    await u.click(copy(APP_PATH));
    await until(() => expect(pending().map((e) => e.environment).sort()).toEqual(["other", "payments-dev"]));
    await u.click(h.testRegControl("Back"));
    await until(() => h.testRegBox("Environment name"));
    await h.testRegFill(u, "Environment name", "payments-test");
    await u.click(h.testRegControl("Continue"));
    await until(() => h.testRegControl("I've added the files"));
    await u.click(h.testRegControl("I've added the files"));
    await until(() => expect(pending().map((e) => e.environment).sort()).toEqual(["other", "payments-test"]));
  });

  it("a typo fixed by switching to an existing environment leaves no entry for the typed name", async () => {
    api.setList(h.testRegLabList());
    const { u } = await open({ ...h.testRegNew, newEnvironment: "labb" });
    await u.click(copy("applications/labb/payments/api.yaml"));
    await until(() => expect(pending().map((e) => e.environment)).toEqual(["labb"]));
    await u.click(h.testRegControl("Back"));
    await until(() => h.testRegRadio("Existing environment"));
    await u.click(h.testRegRadio("Existing environment"));
    await until(() => expect(h.testRegSelect()).toBeEnabled());
    await u.selectOptions(h.testRegSelect(), "lab");
    await u.click(h.testRegControl("Continue"));
    await until(() => h.testRegControl("I've added the files"));
    await u.click(h.testRegControl("I've added the files"));
    await until(() => expect(where()).toBe("/environments?register=status&environment=lab"));
    expect(pending().map((e) => e.environment)).not.toContain("labb");
  });

  it("Start over keeps the entry written earlier, also after the next registration", async () => {
    const { u } = await open();
    await u.click(copy(APP_PATH));
    await until(() => expect(pending()).toHaveLength(1));
    await u.click(h.testRegControl("Back"));
    await until(() => h.testRegControl("Start over"));
    await u.click(h.testRegControl("Start over"));
    await h.testRegFillAll(u, "second");
    await u.click(h.testRegControl("Continue"));
    await until(() => h.testRegControl("I've added the files"));
    await u.click(h.testRegControl("I've added the files"));
    await until(() => expect(pending().map((e) => e.environment).sort()).toEqual(["payments-dev", "second"]));
  });
});
