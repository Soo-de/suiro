import { useLayoutEffect, useRef, type FocusEvent, type RefObject } from "react";

/**
 * Keeps keyboard users in place when the focused element leaves the list (D28): focus goes to the first
 * focusable element at or after that row's position, else the last one before it, else `fallback`.
 * Spread the returned handlers on the list element.
 */
export function useFocusFallback(list: RefObject<HTMLElement | null>, fallback: RefObject<HTMLElement | null>) {
  // Index of the row that held focus, while focus is inside the list.
  const focusRow = useRef<number | null>(null);

  useLayoutEffect(() => {
    if (focusRow.current === null) return;
    const rows = [...(list.current?.children ?? [])];
    const active = document.activeElement;
    if (active && active !== document.body) {
      const at = rows.findIndex((li) => li.contains(active));
      focusRow.current = at >= 0 ? at : null;
      return;
    }
    const from = focusRow.current;
    focusRow.current = null;
    const focusable = (li: Element | undefined) => li?.querySelector<HTMLElement>("a[href], button") ?? null;
    let target: HTMLElement | null = null;
    for (let i = from; i < rows.length && !target; i++) target = focusable(rows[i]);
    for (let i = Math.min(from, rows.length) - 1; i >= 0 && !target; i--) target = focusable(rows[i]);
    (target ?? fallback.current)?.focus();
  });

  return {
    onFocus(e: FocusEvent<HTMLElement>) {
      const at = [...e.currentTarget.children].findIndex((li) => li.contains(e.target as Node));
      focusRow.current = at >= 0 ? at : null;
    },
    onBlur(e: FocusEvent<HTMLElement>) {
      // A blur of a still-attached element is the user moving on; a removed element is not.
      if ((e.target as Node).isConnected) focusRow.current = null;
    },
  };
}
