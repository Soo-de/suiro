import "@testing-library/jest-dom/vitest";
import { vi } from "vitest";

// jsdom has no workers: the layout runs on the test's own thread.
vi.mock("./pages/paths/map/elk", async () => {
  const { default: ELK } = await import("elkjs/lib/elk.bundled.js");
  const elk = new ELK();
  return { layoutGraph: (graph: Parameters<typeof elk.layout>[0]) => elk.layout(graph) };
});

// React Flow watches sizes; its nodes come with theirs, so there is nothing to report.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
};
