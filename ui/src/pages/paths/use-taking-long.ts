import { useEffect, useState } from "react";

const LONG_MS = 10_000;

/** True once `loading` has stayed true for 10 s; from the mount, when it is true from the start. */
export function useTakingLong(loading: boolean): boolean {
  const [long, setLong] = useState(false);
  useEffect(() => {
    if (!loading) return;
    const timer = setTimeout(() => setLong(true), LONG_MS);
    return () => {
      clearTimeout(timer);
      setLong(false);
    };
  }, [loading]);
  return long;
}
