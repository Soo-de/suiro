import "@testing-library/jest-dom/vitest";
import { within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { fixture, hold, problem500, renderPage, until, where } from "./environments-helpers";
import * as h from "./register-helpers";

const api = h.testRegSetup();

async function open() {
  const u = userEvent.setup();
  renderPage({ path: "/environments?register=details" });
  await h.testRegOpen();
  return u;
}
const cont = () => h.testRegControl("Continue");
const TAKEN =
  "An environment named lab already exists. Choose Existing environment to add the application to it, or pick another name.";
const UNAVAILABLE = "The environment list could not be loaded. Type the name exactly as registered.";

describe("details step", () => {
  it("M5: first use is a new plain-YAML registration with placeholders and Continue enabled", async () => {
    await open();
    expect(h.testRegRadio("New environment")).toBeChecked();
    expect(h.testRegRadio("Plain YAML")).toBeChecked();
    for (const [label, placeholder] of [
      ["Environment name", "e.g. payments-dev"],
      ["Team", "e.g. shop"],
      ["Name", "e.g. report"],
      ["Repository URL", "https://github.com/owner/repository"],
      ["Path in the repository", "e.g. deploy/report"],
      ["Branch or tag", "e.g. main"],
      ["Namespace", "e.g. shop"],
    ] as const) {
      expect(h.testRegBox(label)).toHaveAttribute("placeholder", placeholder);
    }
    expect(h.testRegBox("Team")).toBeRequired();
    expect(h.testRegBox("Path in the repository")).not.toBeRequired();
    expect(h.testRegDisabled(cont())).toBe(false);
    expect(h.testRegText()).not.toContain("to continue");
  });

  it("M6: the new environment name has its help line", async () => {
    await open();
    await h.testRegHas("Lowercase letters, digits and hyphens. Shown in the environment list.");
  });

  it("M7: a taken name shows a note and blocks Continue, without marking the input invalid", async () => {
    api.setList(h.testRegLabList());
    const u = await open();
    await h.testRegFillAll(u, "  lab ");
    await until(() => h.testRegNote(TAKEN));
    expect(h.testRegBox("Environment name")).not.toHaveAttribute("aria-invalid", "true");
    expect(h.testRegDisabled(cont())).toBe(true);
    await h.testRegHas("Choose another name or use the existing environment.");
    await u.click(h.testRegControl("Use existing lab"));
    expect(h.testRegRadio("Existing environment")).toBeChecked();
    expect(h.testRegSelected()).toBe("lab");
    await until(() => expect(h.testRegSelect()).toHaveFocus());
    expect(h.testRegDisabled(cont())).toBe(false);
  });

  it("M7: the note appears when the list arrives after the name was left", async () => {
    const held = hold();
    api.list = held.reply;
    const u = await open();
    await u.type(h.testRegBox("Environment name"), "lab");
    await u.tab();
    expect(h.testRegQueryNote(TAKEN)).toBeNull();
    held.release({ body: h.testRegLabList() });
    await until(() => h.testRegNote(TAKEN));
  });

  it("M7: the note appears when the list arrives while the name field still has focus", async () => {
    const held = hold();
    api.list = held.reply;
    const u = await open();
    const box = h.testRegBox("Environment name");
    await u.type(box, "lab");
    expect(box).toHaveFocus();
    expect(h.testRegQueryNote(TAKEN)).toBeNull();
    expect(h.testRegDisabled(cont())).toBe(false);
    held.release({ body: h.testRegLabList() });
    await until(() => h.testRegNote(TAKEN));
    expect(box).toHaveFocus();
    expect(h.testRegDisabled(cont())).toBe(true);
    await h.testRegHas("Choose another name or use the existing environment.");
  });

  it("M7: a name differing in case is not taken", async () => {
    api.setList(h.testRegLabList());
    const u = await open();
    // Every required field is filled, so leaving one cannot disable Continue for another reason.
    await h.testRegFillAll(u, "Lab");
    await u.click(h.testRegRadio("Existing environment"));
    await until(() => within(h.testRegSelect()).getByRole("option", { name: "lab" }));
    await u.click(h.testRegRadio("New environment"));
    expect(h.testRegQueryNote("already exists")).toBeNull();
    expect(h.testRegDisabled(cont())).toBe(false);
  });

  it("M8: while the list loads the select is disabled", async () => {
    api.list = hold().reply;
    const u = await open();
    await u.click(h.testRegRadio("Existing environment"));
    expect(h.testRegSelect()).toBeDisabled();
    expect(h.testRegSelected()).toBe("Loading environments…");
  });

  it("M9: an empty list offers only a disabled placeholder", async () => {
    api.setList(fixture("environments-empty"));
    const u = await open();
    await u.click(h.testRegRadio("Existing environment"));
    const option = await until(() => within(h.testRegSelect()).getByRole("option", { name: "No environments yet" }));
    expect(option).toBeDisabled();
    expect(h.testRegSelect().options).toHaveLength(1);
    await u.click(cont());
    await h.testRegHas("Choose an environment.");
    expect(where()).toBe("/environments?register=details");
  });

  it("M10: without the list the existing environment is typed, with Retry", async () => {
    api.list = problem500;
    const u = await open();
    await u.click(h.testRegRadio("Existing environment"));
    await until(() => h.testRegNote(UNAVAILABLE));
    await h.testRegHas("The environment the application is added to.");
    await u.type(h.testRegBox("Environment name"), "lab");
    const before = api.listCalls();
    api.setList(h.testRegLabList());
    await u.click(h.testRegControl("Retry"));
    await until(() => expect(h.testRegSelected()).toBe("lab"));
    expect(api.listCalls()).toBeGreaterThan(before);
    expect(h.testRegQueryNote(UNAVAILABLE)).toBeNull();
  });

  it("M10: new mode shows no note", async () => {
    api.list = problem500;
    const u = await open();
    await u.click(h.testRegRadio("Existing environment"));
    await until(() => h.testRegNote(UNAVAILABLE));
    await u.click(h.testRegRadio("New environment"));
    expect(h.testRegQueryNote(UNAVAILABLE)).toBeNull();
  });

  it("M11: an error appears on leaving the field, then follows the typing", async () => {
    const u = await open();
    const team = h.testRegBox("Team");
    // Tab out of Team lands in Name; once filled, leaving it again shows no error of its own.
    await u.type(h.testRegBox("Name"), "api");
    await u.type(team, "a/");
    expect(h.testRegText()).not.toContain('A name cannot contain "/".');
    await u.tab();
    expect(team).toHaveAttribute("aria-invalid", "true");
    expect(h.testRegText()).toContain('A name cannot contain "/".');
    expect(h.testRegText()).toContain("Fix 1 field to continue.");
    expect(h.testRegDisabled(cont())).toBe(true);
    await u.type(team, "{Backspace}");
    expect(team).not.toHaveAttribute("aria-invalid", "true");
    expect(h.testRegText()).not.toContain('A name cannot contain "/".');
    expect(h.testRegDisabled(cont())).toBe(false);
    await u.type(team, "/");
    expect(team).toHaveAttribute("aria-invalid", "true");
  });

  it("M11: the error replaces the help line", async () => {
    const u = await open();
    await u.type(h.testRegBox("Environment name"), "a/b");
    await u.tab();
    expect(h.testRegText()).toContain('A name cannot contain "/".');
    expect(h.testRegText()).not.toContain("Shown in the environment list.");
  });

  it("M11: Continue reveals every error and focuses the first invalid field", async () => {
    const u = await open();
    await u.click(cont());
    for (const message of [
      "Enter the environment name.",
      "Enter the team.",
      "Enter the application name.",
      "Enter the repository URL.",
      "Enter the branch or tag.",
      "Enter the namespace.",
      "Fix 6 fields to continue.",
    ]) {
      expect(h.testRegText()).toContain(message);
    }
    expect(h.testRegBox("Environment name")).toHaveFocus();
    expect(h.testRegDisabled(cont())).toBe(true);
    expect(where()).toBe("/environments?register=details");
  });

  it("M12: Helm value files show only with Helm, keep their value and are not emitted otherwise", async () => {
    const u = await open();
    expect(h.testRegQueryBox("Helm value files")).toBeNull();
    await h.testRegFillAll(u);
    await u.click(h.testRegRadio("Helm"));
    await u.type(h.testRegBox("Helm value files"), "values-dev.yaml");
    await u.click(h.testRegRadio("Kustomize"));
    expect(h.testRegQueryBox("Helm value files")).toBeNull();
    await u.click(h.testRegRadio("Helm"));
    expect(h.testRegBox("Helm value files")).toHaveValue("values-dev.yaml");
    await u.click(h.testRegRadio("Plain YAML"));
    await u.click(cont());
    await until(() => expect(where()).toContain("register=files"));
    expect(h.testRegText()).not.toContain("values-dev.yaml");
  });

  it("D4: the input keeps the typed spaces", async () => {
    const u = await open();
    await u.type(h.testRegBox("Team"), " shop ");
    await u.tab();
    expect(h.testRegBox("Team")).toHaveValue(" shop ");
  });

  it("M13: Start over resets values and errors, keeps pending entries and focuses the mode radio", async () => {
    localStorage.setItem(
      "suiro.pendingRegistrations",
      JSON.stringify([{ environment: "kept", createdAt: new Date().toISOString() }]),
    );
    const u = await open();
    await u.type(h.testRegBox("Team"), "a/b");
    await u.click(h.testRegRadio("Helm"));
    await u.click(h.testRegControl("Start over"));
    expect(h.testRegBox("Team")).toHaveValue("");
    expect(h.testRegRadio("Plain YAML")).toBeChecked();
    expect(h.testRegText()).not.toContain('A name cannot contain "/".');
    expect(h.testRegDisabled(cont())).toBe(false);
    await until(() => expect(h.testRegRadio("New environment")).toHaveFocus());
    expect(where()).toBe("/environments?register=details");
    expect(localStorage.getItem("suiro.pendingRegistrations")).toContain("kept");
  });

  it("M14: Continue with valid values goes to Files and focuses its step item", async () => {
    const u = await open();
    await h.testRegFillAll(u);
    await u.click(cont());
    await until(() => expect(where()).toBe("/environments?register=files"));
    await until(() => expect(h.testRegSteps().contains(document.activeElement)).toBe(true));
    expect(document.activeElement?.textContent).toContain("Files");
    expect(h.testRegCurrentStep()).toContain("Files");
  });

  it("D32: a file over 1 MiB blocks Continue with its reason", async () => {
    h.testRegSeed({ ...h.testRegNew, namespace: "x".repeat(1_048_576) });
    const u = await open();
    if (!h.testRegDisabled(cont())) await u.click(cont());
    await h.testRegHas("A file would be over 1 MiB; shorten the values.");
    expect(h.testRegDisabled(cont())).toBe(true);
    expect(where()).toBe("/environments?register=details");
  });
});
