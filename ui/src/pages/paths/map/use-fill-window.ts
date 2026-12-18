import { useCallback } from "react";

/** Kept free below the element. */
const GAP = 16;

/**
 * A ref that keeps `--map-top`, the element's distance from the top of the window with the page unscrolled, so
 * that the stylesheet can make it reach the bottom. Follows changes of what stands above it.
 */
export function useFillWindow() {
  return useCallback((element: HTMLElement | null) => {
    if (!element) return () => {};
    const measure = () => {
      const box = element.getBoundingClientRect();
      // A hidden element has no place to measure.
      if (box.width === 0) return;
      const scrolled = element.closest(".shell-main")?.scrollTop ?? 0;
      element.style.setProperty("--map-top", `${Math.round(box.top + scrolled) + GAP}px`);
    };
    measure();
    const observer = new ResizeObserver(measure);
    for (const around of [element.closest(".paths"), element.closest(".paths-list"), element.closest(".map")]) {
      if (around) observer.observe(around);
    }
    window.addEventListener("resize", measure);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, []);
}
