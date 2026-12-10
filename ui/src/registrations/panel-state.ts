import { useCallback, useEffect, useState } from "react";
import { asValues } from "./pending-entry";
import { EMPTY_VALUES, type RegisterValues } from "./values";

export const PANEL_STATE_KEY = "suiro.registerPanel"; // sessionStorage

export type PanelState = {
  values: RegisterValues;
  addedAt?: string;
  preselectedFor?: string;
  writtenEnvironment?: string;
};

function read(): PanelState {
  try {
    const stored = JSON.parse(sessionStorage.getItem(PANEL_STATE_KEY) ?? "null") as Record<string, unknown> | null;
    const values = asValues(stored?.["values"]);
    if (!stored || !values) return { values: EMPTY_VALUES };
    const state: PanelState = { values };
    for (const key of ["addedAt", "preselectedFor", "writtenEnvironment"] as const) {
      const value = stored[key];
      if (typeof value === "string") state[key] = value;
    }
    return state;
  } catch {
    return { values: EMPTY_VALUES };
  }
}

export type UpdatePanelState = (change: (s: PanelState) => PanelState) => void;

/** The panel's state, kept for the tab; in memory only when sessionStorage is unavailable. */
export function usePanelState(): [PanelState, UpdatePanelState] {
  const [state, setState] = useState(read);
  useEffect(() => {
    try {
      sessionStorage.setItem(PANEL_STATE_KEY, JSON.stringify(state));
    } catch {
      // The state stays in memory.
    }
  }, [state]);
  const update = useCallback<UpdatePanelState>((change) => setState(change), []);
  return [state, update];
}
