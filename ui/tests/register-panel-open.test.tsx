import "@testing-library/jest-dom/vitest";
import { act, cleanup, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { readRegisterUrl, registerSearch } from "../src/registrations/panel-url";
import { fixture, renderPage, until, waitList, where } from "./environments-helpers";
import * as h from "./register-helpers";

const api = h.testRegSetup();

const header = () => h.testRegControl("Register an application", document.body);
const params = () => new URLSearchParams(where().split("?")[1] ?? "");
const gone = () => until(() => expect(h.testRegQueryDialog()).toBeNull());

async function openFromHeader(path = "/environments") {
  const u = userEvent.setup();
  renderPage({ path });
  await waitList();
  await u.click(header());
  await h.testRegOpen();
  return u;
}

describe("panel URL", () => {
  it("reads whether the panel is open, its step and environment", () => {
    expect(readRegisterUrl(new URLSearchParams("q=a"))).toMatchObject({ open: false });
    expect(readRegisterUrl(new URLSearchParams("register=files"))).toEqual({ open: true, step: "files", environment: null });
    expect(readRegisterUrl(new URLSearchParams("register=status&environment=lab"))).toEqual({
      open: true,
      step: "status",
      environment: "lab",
    });
  });

  it("writes its parameters keeping the others, and removes only its own", () => {
    const from = new URLSearchParams("filter=failed&q=a");
    const to = new URLSearchParams(registerSearch(from, { step: "status", environment: "my env" }));
    expect([...to.entries()]).toEqual([
      ["filter", "failed"],
      ["q", "a"],
      ["register", "status"],
      ["environment", "my env"],
    ]);
    expect([...new URLSearchParams(registerSearch(to, null)).entries()]).toEqual([...from.entries()]);
  });
});

describe("opening", () => {
  it("M1: closed, nothing of the panel is there and the page is not inert", async () => {
    renderPage();
    await waitList();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.queryByRole("status")).toBeNull();
    expect(document.querySelector("[inert]")).toBeNull();
  });

  it("M2: the header button opens a modal dialog, keeps other parameters and focuses its heading", async () => {
    await openFromHeader("/environments?filter=attention&q=k");
    expect(params().get("register")).toBe("details");
    expect(params().get("filter")).toBe("attention");
    expect(params().get("q")).toBe("k");
    const dialog = h.testRegDialog();
    expect(dialog).toHaveAttribute("aria-modal", "true");
    const heading = h.testRegIn().getByRole("heading", { level: 2 });
    await until(() => expect(heading).toHaveFocus());
    const inert = document.querySelector("[inert]");
    expect(inert).not.toBeNull();
    expect(inert!.contains(dialog)).toBe(false);
    expect(inert!.textContent).toContain("Environments");
    expect(h.testRegCurrentStep()).toContain("Details");
    expect(within(h.testRegSteps()).getByText(/Files/)).toBeInTheDocument();
    expect(within(h.testRegSteps()).getByText(/Status/)).toBeInTheDocument();
    expect(within(h.testRegSteps()).queryByRole("button")).toBeNull();
  });

  it("M3: both empty-state links open the panel", async () => {
    for (const name of ["Register an application", "How registration works"]) {
      api.setList(fixture("environments-empty"));
      const u = userEvent.setup();
      renderPage();
      await screen.findByRole("heading", { level: 2, name: "No environments yet" });
      const links = screen.getAllByRole("link", { name });
      await u.click(links[links.length - 1]!);
      await h.testRegOpen();
      expect(params().get("register")).toBe("details");
      cleanup();
    }
  });

  it.each(["details", "files", "status&environment=kinds"])("viewer: ?register=%s opens nothing", async (q) => {
    renderPage({ path: "/environments?register=" + q, permissions: { canRegister: false } });
    await waitList();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.querySelector("[inert]")).toBeNull();
  });

  it("M4: inside a listed environment it is preselected", async () => {
    api.setList(h.testRegLabList());
    renderPage({ path: "/e/lab?register=details" });
    await h.testRegOpen();
    await until(() => expect(h.testRegSelected()).toBe("lab"));
    expect(h.testRegRadio("Existing environment")).toBeChecked();
    await h.testRegHas("Opened from lab. The application is added to the environment you pick.");
  });

  it("M4: a changed choice survives a reload, and Start over reselects", async () => {
    api.setList(h.testRegLabList());
    const u = userEvent.setup();
    renderPage({ path: "/e/lab?register=details" });
    await h.testRegOpen();
    await until(() => expect(h.testRegSelected()).toBe("lab"));
    await u.selectOptions(h.testRegSelect(), "kinds");
    cleanup();
    renderPage({ path: "/e/lab?register=details" });
    await h.testRegOpen();
    await until(() => expect(h.testRegSelected()).toBe("kinds"));
    await u.click(h.testRegControl("Start over"));
    await until(() => expect(h.testRegSelected()).toBe("lab"));
  });

  it("M4: an unlisted environment leaves the select unchosen", async () => {
    renderPage({ path: "/e/nowhere?register=details" });
    await h.testRegOpen();
    await until(() => expect(h.testRegSelected()).toBe("Choose an environment"));
  });
});

describe("closing and history", () => {
  it.each(["Close panel", "Escape"])("M39: %s closes, returns focus to the opener and keeps the values", async (how) => {
    const u = await openFromHeader("/environments?q=k");
    await h.testRegFill(u, "Team", "payments");
    if (how === "Escape") await u.keyboard("{Escape}");
    else await u.click(h.testRegControl(how));
    await gone();
    expect(where()).toBe("/environments?q=k");
    expect(document.querySelector("[inert]")).toBeNull();
    await until(() => expect(header()).toHaveFocus());
    await u.click(header());
    await h.testRegOpen();
    expect(h.testRegCurrentStep()).toContain("Details");
    expect(h.testRegBox("Team")).toHaveValue("payments");
  });

  it("M39: opened by URL, closing moves focus to an opener in the page", async () => {
    const u = userEvent.setup();
    renderPage({ path: "/environments?register=details" });
    await h.testRegOpen();
    await waitList();
    await u.keyboard("{Escape}");
    await gone();
    await until(() => expect(document.activeElement).toHaveAttribute("data-register-opener"));
  });

  it("M39: reopening by button after the files step starts at Details", async () => {
    h.testRegSeed(h.testRegNew);
    const u = userEvent.setup();
    renderPage({ path: "/environments?register=files" });
    await h.testRegOpen();
    await waitList();
    await u.click(h.testRegControl("Close panel"));
    await gone();
    await u.click(header());
    await h.testRegOpen();
    expect(params().get("register")).toBe("details");
    expect(h.testRegBox("Environment name")).toHaveValue("payments-dev");
  });

  it.each(["details", "files"])("M40: a reload shows the step %s with focus on the heading", async (step) => {
    h.testRegSeed(h.testRegNew);
    renderPage({ path: "/environments?register=" + step });
    await h.testRegOpen();
    await until(() => expect(h.testRegIn().getByRole("heading", { level: 2 })).toHaveFocus());
    expect(params().get("register")).toBe(step);
    expect(h.testRegCurrentStep().toLowerCase()).toContain(step);
  });

  it.each(["/environments?register", "/environments?register=bogus"])("M40/M41: %s is replaced by details", async (path) => {
    renderPage({ entries: ["/environments?q=before", path] });
    await h.testRegOpen();
    await until(() => expect(params().get("register")).toBe("details"));
    await h.testRegBack();
    await until(() => expect(where()).toBe("/environments?q=before"));
  });

  it("M40: status without an environment takes the session's", async () => {
    h.testRegSeed(h.testRegNew);
    renderPage({ path: "/environments?register=status" });
    await h.testRegOpen();
    await until(() => expect(params().get("environment")).toBe("payments-dev"));
    expect(params().get("register")).toBe("status");
  });

  it("M40: status without any environment goes to details", async () => {
    renderPage({ path: "/environments?register=status" });
    await h.testRegOpen();
    await until(() => expect(params().get("register")).toBe("details"));
  });

  it("M38/M41: open, each step and close are one history entry each; done steps are buttons", async () => {
    const u = await openFromHeader();
    await h.testRegFillAll(u);
    await u.click(h.testRegControl("Continue"));
    await until(() => expect(params().get("register")).toBe("files"));
    const back = within(h.testRegSteps()).getByRole("button", { name: "Back to step 1, Details" });
    expect(within(h.testRegSteps()).getAllByRole("button")).toHaveLength(1);
    await u.click(back);
    await until(() => expect(params().get("register")).toBe("details"));
    expect(h.testRegBox("Team")).toHaveValue("payments");
    await until(() => expect(h.testRegSteps().contains(document.activeElement)).toBe(true));
    expect(document.activeElement?.textContent).toContain("Details");
    await u.click(h.testRegControl("Close panel"));
    await gone();

    await h.testRegBack();
    await until(() => expect(params().get("register")).toBe("details"));
    await h.testRegBack();
    await until(() => expect(params().get("register")).toBe("files"));
    await h.testRegBack();
    await until(() => expect(params().get("register")).toBe("details"));
    await h.testRegBack();
    await gone();
    expect(where()).toBe("/environments");
    await h.testRegBack(1);
    await h.testRegOpen();
  });
});

describe("keyboard", () => {
  it("M42: Tab and Shift+Tab stay inside the panel", async () => {
    const u = await openFromHeader();
    for (let i = 0; i < 20; i++) {
      await u.tab();
      expect(h.testRegDialog().contains(document.activeElement)).toBe(true);
    }
    for (let i = 0; i < 20; i++) {
      await u.tab({ shift: true });
      expect(h.testRegDialog().contains(document.activeElement)).toBe(true);
    }
  });

  it.each([
    ["New environment", "Existing environment"],
    ["Plain YAML", "Kustomize"],
  ])("M42: arrows move and select from %s, and only the checked radio is tabbable", async (first, second) => {
    const u = await openFromHeader();
    act(() => h.testRegRadio(first).focus());
    await u.keyboard("{ArrowRight}");
    await until(() => expect(h.testRegRadio(second)).toBeChecked());
    expect(h.testRegRadio(second)).toHaveFocus();
    await u.keyboard("{ArrowLeft}");
    await until(() => expect(h.testRegRadio(first)).toBeChecked());
    // From the checked radio, one Tab leaves the whole group.
    const group = h.testRegRadio(first).closest('[role="radiogroup"], fieldset')!;
    await u.tab();
    expect(group.contains(document.activeElement)).toBe(false);
  });

  it("M42: Enter in a field does nothing", async () => {
    const u = await openFromHeader();
    await h.testRegFillAll(u);
    await u.type(h.testRegBox("Namespace"), "{Enter}");
    expect(params().get("register")).toBe("details");
    expect(h.testRegCurrentStep()).toContain("Details");
  });
});
