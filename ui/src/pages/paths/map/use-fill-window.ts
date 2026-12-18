import { useCallback } from "react";

/** Kept free at the bottom of the window. */
const GAP = 16;

/**
 * A ref that keeps what the stylesheet needs to size the element to the window: `--map-top`, its distance from
 * the top with the page unscrolled, and `--map-below`, the room of what follows it down to `.map-rules`.
 * Follows changes of what stands around it.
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
      const last = element.parentElement?.querySelector(".map-rules");
      const below = last ? Math.ceil(last.getBoundingClientRect().bottom - box.bottom) : 0;
      element.style.setProperty("--map-below", `${below}px`);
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
