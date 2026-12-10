import { useEffect, useMemo, useState } from "react";

const CLOCK_TICK_MS = 30_000;

/**
 * The current time for relative times, refreshed every 30 s. Never earlier than `atLeast` (epoch ms), so data
 * that arrived after the last tick never reads as coming from the future.
 */
export function useNow(atLeast = 0): Date {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const id = setInterval(() => setNow(new Date()), CLOCK_TICK_MS);
    return () => clearInterval(id);
  }, []);
  return useMemo(() => (atLeast > now.getTime() ? new Date(atLeast) : now), [now, atLeast]);
}
