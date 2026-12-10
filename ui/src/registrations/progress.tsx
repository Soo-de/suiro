import { FailedIcon, PartialIcon } from "../components/icons";
import { CurrentIcon, NextIcon, SuccessIcon } from "./icons";
import type { Progress, StepId } from "./progress-model";
import { useClock, useRegistrationProgress } from "./use-progress";
import type { FollowedApplication } from "./progress-model";
import "./registrations.css";

const TITLES: Record<StepId, string> = {
  registered: "Registered",
  reading: "Reading sources",
  analyzing: "Analyzing",
  result: "Result",
};

function StepIcon({ step, progress }: { step: Progress["steps"][number]; progress: Progress }) {
  if (step.id === "result" && progress.result?.status === "partial") return <PartialIcon />;
  if (step.id === "result" && progress.result?.status === "failed") return <FailedIcon />;
  switch (step.state) {
    case "done":
      return <SuccessIcon />;
    case "current":
      return <CurrentIcon />;
    case "warning":
      return <PartialIcon />;
    case "next":
      return <NextIcon />;
  }
}

/** The four steps with their notes; `now` is what the times in the notes were formatted against. */
export function ProgressSteps({ progress }: { progress: Progress; now: Date }) {
  return (
    <ol className="reg-progress" aria-label="Progress">
      {progress.steps.map((step) => (
        <li key={step.id} className={`reg-progress-step reg-progress-${step.state}`}>
          <StepIcon step={step} progress={progress} />
          <div>
            <div className="reg-progress-title">{TITLES[step.id]}</div>
            {step.notes.map((note) => (
              <p key={note}>{note}</p>
            ))}
          </div>
        </li>
      ))}
    </ol>
  );
}

function Followed(props: { environment: string; follow?: FollowedApplication[]; since?: string }) {
  const progress = useRegistrationProgress(props);
  const now = useClock();
  return <ProgressSteps progress={progress} now={now} />;
}

/** The progress list of one environment; it reads its own data. */
export function RegistrationProgress(props: { environment: string; follow?: FollowedApplication[]; since?: string }) {
  // Keyed so that nothing of one environment's polling state carries over to another.
  return <Followed key={props.environment} {...props} />;
}
