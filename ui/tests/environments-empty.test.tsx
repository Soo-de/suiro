import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { advance, fakeClock, fixture, pend, renderPage, rowNames, stripEl, until, setupApi, waitList } from "./environments-helpers";

const api = setupApi();

const NO_CONTROLS = () => {
  expect(screen.queryByRole("group", { name: "Filter environments" })).toBeNull();
  expect(screen.queryByRole("textbox", { name: "Search environments" })).toBeNull();
  expect(screen.queryByText(/^Updated /)).toBeNull();
  expect(screen.queryByRole("button", { name: "Refresh" })).toBeNull();
  expect(screen.queryByText("Register an application")).toBeNull();
  expect(screen.queryByText("How registration works")).toBeNull();
};

describe("empty", () => {
  it("explains how an environment appears and hides every control", async () => {
    api.setList(fixture("environments-empty"));
    renderPage();
    expect(await screen.findByRole("heading", { level: 2, name: "No environments yet" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1, name: "Environments" })).toBeInTheDocument();
    expect(screen.getByText("An environment appears here once it is declared in a registration file.")).toBeInTheDocument();
    expect(screen.getByText("Registrations live in your platform repository and are added by pull request.")).toBeInTheDocument();
    NO_CONTROLS();
    expect(api.analysisCalls()).toBe(0);
  });

  it("without permission to register, asks for an admin", async () => {
    api.setList(fixture("environments-empty"));
    renderPage({ permissions: { canRegister: false } });
    expect(await screen.findByRole("heading", { level: 2, name: "No environments yet" })).toBeInTheDocument();
    expect(screen.getByText("Ask a Suiro admin to register an application.")).toBeInTheDocument();
    NO_CONTROLS();
  });

  it("a poll that brings an environment replaces the empty block with the list", async () => {
    api.setList(fixture("environments-empty"));
    fakeClock();
    renderPage();
    await until(() => screen.getByRole("heading", { level: 2, name: "No environments yet" }));
    api.setList(fixture("environments-no-analysis"));
    await advance(5200);
    await waitList();
    expect(rowNames()).toEqual(["cluster-namespaces"]);
    expect(screen.queryByRole("heading", { level: 2, name: "No environments yet" })).toBeNull();
  });

  it("a pending registration shows a Waiting row instead of the empty block", async () => {
    api.setList(fixture("environments-empty"));
    pend({ environment: "payments-dev", createdAt: new Date().toISOString() });
    renderPage();
    await waitList();
    expect(rowNames()).toEqual(["payments-dev"]);
    expect(screen.queryByRole("heading", { level: 2, name: "No environments yet" })).toBeNull();
  });

  it("an unreachable poll shows the strip together with the empty block", async () => {
    api.setList(fixture("environments-empty"));
    fakeClock();
    renderPage();
    await until(() => screen.getByRole("heading", { level: 2, name: "No environments yet" }));
    api.list = "network";
    await until(() => stripEl(), 15000);
    expect(stripEl()).toHaveTextContent("Can't reach the Suiro server.");
    expect(screen.getByRole("heading", { level: 2, name: "No environments yet" })).toBeInTheDocument();
  });
});
