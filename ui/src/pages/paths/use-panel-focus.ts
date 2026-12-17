import { useEffect, useRef, type RefObject } from "react";

/**
 * Moves the focus when the open value (a path's text, "info" or undefined) changes: to the panel heading when it
 * opens or changes, and back to where the panel was opened from when it closes and the focus was lost. It reads
 * the address only, so a direct link, a reload or an environment switch never moves the focus.
 */
export function usePanelFocus(open: string | undefined): RefObject<HTMLHeadingElement | null> {
  const heading = useRef<HTMLHeadingElement>(null);
  const previous = useRef(open);

  useEffect(() => {
    const was = previous.current;
    previous.current = open;
    if (was === open) return;
    if (open !== undefined) {
      heading.current?.focus();
      return;
    }
    if (was === undefined || document.activeElement !== document.body) return;
    const links = [...document.querySelectorAll<HTMLElement>("[data-path]")];
    (links.find((l) => l.dataset["path"] === was) ?? links.find((l) => l.dataset["path"] === "info"))?.focus();
  }, [open]);

  return heading;
}
