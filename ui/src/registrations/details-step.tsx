import type { UseQueryResult } from "@tanstack/react-query";
import type { EnvironmentList } from "../api/types";
import type { RegisterValues } from "./values";

export function DetailsStep(props: {
  startedOver: boolean;
  values: RegisterValues;
  onChange: (patch: Partial<RegisterValues>) => void;
  list: UseQueryResult<EnvironmentList>;
  pageEnvironment: string | undefined;
  onStartOver: () => void;
  onContinue: () => void;
}) {
  return (
    <div className="reg-footer">
      <button type="button" className="reg-button reg-left" onClick={props.onStartOver}>
        Start over
      </button>
    </div>
  );
}
