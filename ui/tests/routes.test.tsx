import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AppProviders } from "../src/app/providers";
import { ErrorBoundary } from "../src/app/error-boundary";
import { AppRoutes, LAST_ENVIRONMENT_KEY } from "../src/app/routes";
import { createQueryClient } from "../src/api/query";

function Where() {
  return <div data-testid="where">{useLocation().pathname}</div>;
}

function renderAt(path: string) {
  return render(
    <AppProviders queryClient={createQueryClient()}>
      <MemoryRouter initialEntries={[path]}>
        <AppRoutes />
        <Where />
      </MemoryRouter>
    </AppProviders>,
  );
}

beforeEach(() => localStorage.clear());
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("routes", () => {
  it("/ goes to /environments without a stored name", async () => {
    renderAt("/");
    expect(await screen.findByRole("heading", { level: 1, name: "Environments" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent("/environments");
  });

  it("/ goes to the stored environment, encoded", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "lab one/x");
    renderAt("/");
    expect(await screen.findByRole("heading", { level: 1, name: "Overview" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent("/e/lab%20one%2Fx");
  });

  it("/ ignores an empty stored name", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "");
    renderAt("/");
    expect(await screen.findByRole("heading", { level: 1, name: "Environments" })).toBeInTheDocument();
  });

  it("/ replaces history: back returns to the previous entry", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "lab");
    function Back() {
      const nav = useNavigate();
      return <button onClick={() => void nav(-1)}>back</button>;
    }
    render(
      <AppProviders queryClient={createQueryClient()}>
        <MemoryRouter initialEntries={["/start", "/"]} initialIndex={1}>
          <AppRoutes />
          <Where />
          <Back />
        </MemoryRouter>
      </AppProviders>,
    );
    await screen.findByRole("heading", { level: 1, name: "Overview" });
    await userEvent.click(screen.getByText("back"));
    expect(screen.getByTestId("where")).toHaveTextContent("/start");
  });

  it("/environments renders its heading", async () => {
    renderAt("/environments");
    expect(await screen.findByRole("heading", { level: 1, name: "Environments" })).toBeInTheDocument();
  });

  it("/e/a%20b shows the decoded name", async () => {
    renderAt("/e/a%20b");
    expect(await screen.findByRole("heading", { level: 1, name: "Overview" })).toBeInTheDocument();
    expect(screen.getAllByText("a b").length).toBeGreaterThan(0);
    expect(localStorage.getItem(LAST_ENVIRONMENT_KEY)).toBeNull();
  });

  it("LAST_ENVIRONMENT_KEY is suiro.lastEnvironment", () => {
    expect(LAST_ENVIRONMENT_KEY).toBe("suiro.lastEnvironment");
  });

  it("unknown paths show not found with a link to /environments", async () => {
    renderAt("/nope");
    expect(await screen.findByRole("heading", { level: 1, name: "Page not found" })).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "All environments" });
    expect(link).toHaveAttribute("href", "/environments");
    await userEvent.click(link);
    expect(await screen.findByRole("heading", { level: 1, name: "Environments" })).toBeInTheDocument();
  });
});

describe("ErrorBoundary", () => {
  function Boom(): never {
    throw new Error("kaboom");
  }

  it("shows the fallback with a Reload button", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    render(
      <ErrorBoundary>
        <Boom />
      </ErrorBoundary>,
    );
    expect(screen.getByRole("heading", { level: 1, name: "Something went wrong" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reload" })).toBeInTheDocument();
  });

  it("renders children when nothing throws", () => {
    render(
      <ErrorBoundary>
        <p>fine</p>
      </ErrorBoundary>,
    );
    expect(screen.getByText("fine")).toBeInTheDocument();
    expect(screen.queryByText("Something went wrong")).toBeNull();
  });
});
