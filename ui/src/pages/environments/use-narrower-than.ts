import { useLayoutEffect, useState } from "react";

/**
 * Whether the element given to the returned ref is narrower than `limit` px, following its resizes.
 * False until it has been laid out, and where sizes cannot be observed.
 */
export function useNarrowerThan(limit: number): [(element: HTMLElement | null) => void, boolean] {
  const [element, setElement] = useState<HTMLElement | null>(null);
  const [narrow, setNarrow] = useState(false);

  useLayoutEffect(() => {
    if (!element || typeof ResizeObserver !== "function") return;
    const measure = () => setNarrow(element.clientWidth > 0 && element.clientWidth < limit);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [element, limit]);

  return [setElement, narrow];
}
