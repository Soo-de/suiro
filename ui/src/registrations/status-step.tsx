import type { PanelState, UpdatePanelState } from "./panel-state";

export function StatusStep(props: {
  environment: string;
  state: PanelState;
  update: UpdatePanelState;
  onClose: () => void;
  onOpen: () => void;
}) {
  return (
    <div className="reg-footer">
      <button type="button" className="reg-button" onClick={props.onClose}>
        Close
      </button>
    </div>
  );
}
