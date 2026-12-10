import type { PanelState, UpdatePanelState } from "./panel-state";

export function FilesStep(props: {
  state: PanelState;
  update: UpdatePanelState;
  onBack: () => void;
  onAdded: (environment: string) => void;
}) {
  return (
    <div className="reg-footer">
      <button type="button" className="reg-button" onClick={props.onBack}>
        Back
      </button>
    </div>
  );
}
