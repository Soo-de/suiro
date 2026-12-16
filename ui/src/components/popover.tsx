import { useEffect, useId, useRef, useState, type FocusEvent, type KeyboardEvent } from "react";
import "./menu.css";

/**
 * A button that discloses a panel. Spread `rootProps` on the element around both, `buttonProps` on the button,
 * and give the panel `panelId`. Opening (click or ArrowDown) focuses the panel's first `input` or link, and ↑/↓
 * move among them; Escape, a press outside or focus leaving closes it. With `openOnlyAt` it is open only while
 * that value equals the one it was opened at.
 */
export function usePopover({ openOnlyAt = "" }: { openOnlyAt?: string } = {}) {
  const [openAt, setOpenAt] = useState<string | null>(null);
  const open = openAt === openOnlyAt;
  const root = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const panelId = useId();

  const stops = () => [...(document.getElementById(panelId)?.querySelectorAll<HTMLElement>("input, a") ?? [])];

  useEffect(() => {
    if (!open) return;
    stops()[0]?.focus();
    function onPointerDown(e: Event) {
      if (!root.current?.contains(e.target as Node)) setOpenAt(null);
    }
    document.addEventListener("pointerdown", onPointerDown);
    return () => document.removeEventListener("pointerdown", onPointerDown);
    // Only an opening moves the focus.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  function show() {
    setOpenAt(openOnlyAt);
  }

  function close(focusButton: boolean) {
    setOpenAt(null);
    if (focusButton) button.current?.focus();
  }

  function onKeyDown(e: KeyboardEvent) {
    if (!open) {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        show();
      }
      return;
    }
    if (e.key === "Escape") {
      e.preventDefault();
      close(true);
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      const all = stops();
      const at = all.indexOf(document.activeElement as HTMLElement);
      const next = at < 0 ? 0 : at + (e.key === "ArrowDown" ? 1 : -1);
      all[next]?.focus();
    }
  }

  function onBlur(e: FocusEvent) {
    // No related target means a click on something unfocusable; the pointer handler decides that one.
    if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) setOpenAt(null);
  }

  return {
    open,
    show,
    close,
    panelId,
    rootProps: { ref: root, onKeyDown, onBlur },
    buttonProps: {
      ref: button,
      "aria-expanded": open,
      "aria-controls": open ? panelId : undefined,
      onClick: () => (open ? close(false) : show()),
    },
  };
}
