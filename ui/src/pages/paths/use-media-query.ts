import { useCallback, useSyncExternalStore } from "react";

/** Whether the window is too narrow for the map. */
export const useNarrow = (): boolean => useMediaQuery("(width < 600px)");

/** Whether the window matches the media query, kept current; false where `matchMedia` does not exist. */
export function useMediaQuery(query: string): boolean {
  const watch = useCallback(
    (onChange: () => void) => {
      if (typeof window.matchMedia !== "function") return () => {};
      const list = window.matchMedia(query);
      list.addEventListener("change", onChange);
      return () => list.removeEventListener("change", onChange);
    },
    [query],
  );
  return useSyncExternalStore(watch, () => typeof window.matchMedia === "function" && window.matchMedia(query).matches);
}
