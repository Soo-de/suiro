import { useEffect, useState } from "react";

// A summary that has not settled this long after the list answered no longer holds the first view back (D6).
const FIRST_VIEW_GRACE_MS = 3000;

/**
 * Whether the first view may be shown: once the list has answered and every summary settled, or 3 s after
 * the list answered. Once true it stays true; later changes arrive in place.
 */
export function useFirstView(answered: boolean, settled: boolean): boolean {
  const [shown, setShown] = useState(false);
  const [graceOver, setGraceOver] = useState(false);
  useEffect(() => {
    if (!answered) return;
    const id = setTimeout(() => setGraceOver(true), FIRST_VIEW_GRACE_MS);
    return () => clearTimeout(id);
  }, [answered]);
  if (!shown && answered && (settled || graceOver)) setShown(true);
  return shown;
}
