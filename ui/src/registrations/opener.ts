import type { MouseEvent } from "react";

/**
 * For the click of whatever opens the register panel: closing returns the focus to what had it, and Safari and
 * Firefox on macOS do not focus a link or a button on a mouse click.
 */
export function focusOpener(e: MouseEvent<HTMLElement>): void {
  e.currentTarget.focus();
}
