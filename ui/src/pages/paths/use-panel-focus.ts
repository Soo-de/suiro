import { useEffect, useRef, type RefObject } from "react";
import { useLocation, useNavigationType } from "react-router";

/** Router state of a navigation that must leave the focus on the control that made it. */
export const KEEP_FOCUS = { keepFocus: true };

/**
 * Moves the focus when the open value (a path's text, "info" or undefined) changes: to the panel heading when it
 * opens or changes (unless the navigation carries `KEEP_FOCUS`), and back to where the panel was opened from when
 * it closes and the focus was lost. It reads the address only, so a direct link, a reload or an environment switch never moves the focus.
 */
export function usePanelFocus(open: string | undefined): RefObject<HTMLHeadingElement | null> {
  const heading = useRef<HTMLHeadingElement>(null);
  const previous = useRef(open);
  const { state } = useLocation();
  // History keeps the state, so Back and Forward must not honour it again.
  const keep = useNavigationType() !== "POP" && (state as typeof KEEP_FOCUS | null)?.keepFocus === true;

  useEffect(() => {
    const was = previous.current;
    previous.current = open;
    if (was === open) return;
    if (open !== undefined) {
      if (!keep) heading.current?.focus();
      return;
    }
    if (was === undefined || document.activeElement !== document.body) return;
    const links = [...document.querySelectorAll<HTMLElement>("[data-path]")];
    // On the map a path has no link of its own: the arrow of its pair carries the start of its text.
    const opener =
      links.find((l) => l.dataset["path"] === was) ??
      links.find((l) => was.startsWith(`${l.dataset["path"]} : `)) ??
      // An arrow the verdicts hide has no link: the focus stays in the map, not on the page's Info link.
      (was === "info" ? undefined : document.querySelector<HTMLElement>(".map")) ??
      links.find((l) => l.dataset["path"] === "info");
    opener?.focus();
  }, [open, keep]);

  return heading;
}
