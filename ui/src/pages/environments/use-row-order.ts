import { useState } from "react";
import { reconcileOrder, sortRows, type Row } from "./model";

type OrderState = { names: string[]; epoch: number };

const sameNames = (a: string[], b: string[]) => a.length === b.length && a.every((n, i) => n === b[i]);

/**
 * The display order of `rows`. It is sorted (D3) when `active` first becomes true and whenever `epoch`
 * changes; between those moments rows only keep their place, join at the end (Waiting rows at the start) or
 * leave. Returns an empty list while inactive.
 */
export function useRowOrder(rows: Row[], active: boolean, epoch: number): Row[] {
  const [state, setState] = useState<OrderState | null>(null);

  let names: string[] | null = state?.names ?? null;
  if (active) {
    const next =
      state === null || state.epoch !== epoch ? sortRows(rows) : reconcileOrder(state.names, rows);
    if (state === null || state.epoch !== epoch || !sameNames(next, state.names)) {
      setState({ names: next, epoch });
    }
    names = next;
  }
  if (names === null) return [];
  const byName = new Map(rows.map((r) => [r.name, r]));
  return names.flatMap((n) => byName.get(n) ?? []);
}
