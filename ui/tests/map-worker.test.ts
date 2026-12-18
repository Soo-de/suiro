// The real elk.ts over a double of the worker it starts: test-setup's in-process stand-in is taken away here.
import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { layoutDrawing } from "../src/pages/paths/map/layout";
import { until } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import { testPathsOpen, testPathsSetup } from "./paths-helpers";

const workers = vi.hoisted(() => ({ made: 0, mode: "load-fails" as "load-fails" | "throws" | "works" }));

vi.unmock("../src/pages/paths/map/elk");
vi.mock("elkjs/lib/elk-worker.min.js?worker", async () => {
  const { default: ELK } = await import("elkjs/lib/elk.bundled.js");
  type Listener = (e: unknown) => void;
  /** Speaks elk-api's protocol: {id, cmd, graph} in, {id, data} or {id, error} out. */
  class FakeElkWorker {
    onmessage: Listener | null = null;
    onerror: Listener | null = null;
    private mode = workers.mode;
    private listeners = new Map<string, Set<Listener>>();
    constructor() {
      workers.made += 1;
      if (this.mode === "load-fails") setTimeout(() => this.emit("error", new ErrorEvent("error")), 5);
    }
    addEventListener(type: string, fn: Listener) {
      this.listeners.set(type, (this.listeners.get(type) ?? new Set()).add(fn));
    }
    removeEventListener(type: string, fn: Listener) {
      this.listeners.get(type)?.delete(fn);
    }
    private emit(type: "error" | "message", event: unknown) {
      (type === "error" ? this.onerror : this.onmessage)?.(event);
      for (const fn of this.listeners.get(type) ?? []) fn(event);
    }
    postMessage(msg: { id: number; cmd: string; graph?: never; layoutOptions?: never }) {
      // A worker that never loaded answers nothing.
      if (this.mode === "load-fails") {
        setTimeout(() => this.emit("error", new ErrorEvent("error")), 5);
        return;
      }
      const reply = (body: object) => setTimeout(() => this.emit("message", { data: { id: msg.id, ...body } }), 0);
      if (msg.cmd !== "layout") reply({ data: {} });
      else if (this.mode === "throws") reply({ error: { message: "layout threw" } });
      else
        void new ELK().layout(msg.graph!, { layoutOptions: msg.layoutOptions }).then(
          (data) => reply({ data }),
          (error: unknown) => reply({ error }),
        );
    }
    terminate() {}
  }
  return { default: FakeElkWorker };
});

testPathsSetup();
const MAP = "/e/cluster-namespaces/paths?view=map";
const FAILED = "Could not draw the map.";
const DRAWING = "Drawing the map…";

beforeEach(() => {
  workers.made = 0;
  workers.mode = "load-fails";
});

const one = {
  nodes: [{ id: "a", group: { endpoint: "a" }, name: "a", network: false, notes: [] }],
  arrows: [],
  unconnected: [],
  filteredOut: 0,
};

describe("a layout that cannot run", () => {
  it.each(["load-fails", "throws"] as const)("rejects when the worker %s", async (mode) => {
    workers.mode = mode;
    await expect(layoutDrawing(one)).rejects.toBeDefined();
  });

  it.each(["load-fails", "throws"] as const)(
    "says so on the map when the worker %s, and Retry starts a new worker",
    async (mode) => {
      workers.mode = mode;
      const u = userEvent.setup();
      testPathsOpen(MAP);
      await until(() => testOverviewHas(FAILED));
      expect(testOverviewLacks(DRAWING)).toBe(true);
      testOverviewHas("The layout could not run in this browser. Try again, or use the list.");
      expect(document.querySelector(".react-flow")).toBeNull();
      const before = workers.made;
      expect(before).toBeGreaterThan(0);

      workers.mode = "works";
      await u.click(screen.getByRole("button", { name: "Retry" }));
      await until(() => expect(screen.getByRole("link", { name: "analytics to data: open, 2 allow" })).toBeInTheDocument());
      expect(workers.made).toBeGreaterThan(before);
      expect(testOverviewLacks(FAILED)).toBe(true);
    },
  );
});
