import type { UseQueryResult } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import type { EnvironmentList } from "../api/types";
import { ChevronDownIcon, PartialIcon } from "../components/icons";
import { Field, RadioGroup, TextField } from "./fields";
import { InfoIcon } from "./icons";
import { validate, type FieldName } from "./validate";
import type { RegisterValues, RenderKind } from "./values";

// DOM order, so that the first invalid field is the first one found.
const FIELDS: FieldName[] = [
  "environment",
  "team",
  "name",
  "repoURL",
  "path",
  "targetRevision",
  "valueFiles",
  "namespace",
];

const MODES: { value: RegisterValues["environmentMode"]; label: string }[] = [
  { value: "new", label: "New environment" },
  { value: "existing", label: "Existing environment" },
];

const RENDERS: { value: RenderKind; label: string }[] = [
  { value: "plain", label: "Plain YAML" },
  { value: "kustomize", label: "Kustomize" },
  { value: "helm", label: "Helm" },
];

const EXISTING_HELP = "The environment the application is added to.";

export function DetailsStep(props: {
  startedOver: boolean;
  values: RegisterValues;
  onChange: (patch: Partial<RegisterValues>) => void;
  list: UseQueryResult<EnvironmentList>;
  pageEnvironment: string | undefined;
  onStartOver: () => void;
  onContinue: () => void;
}) {
  const { values, onChange, list, pageEnvironment } = props;
  const names = list.data?.items.map((e) => e.name);
  const unavailable = names === undefined && list.errorUpdatedAt > 0;
  const existing = values.environmentMode === "existing";
  // A choice the list does not offer counts as no choice.
  const chosen = names && !names.includes(values.existingEnvironment) ? "" : values.existingEnvironment;
  const validatedValues = names && existing ? { ...values, existingEnvironment: chosen } : values;
  const { errors, nameTaken, tooLarge } = validate(validatedValues, unavailable ? undefined : (names ?? []));

  const [left, setLeft] = useState<ReadonlySet<FieldName>>(new Set());
  const leave = (field: FieldName) => setLeft((s) => new Set(s).add(field));
  const forget = (field: FieldName) => setLeft((s) => new Set([...s].filter((f) => f !== field)));
  const shown = (field: FieldName) => (left.has(field) ? errors[field] : undefined);
  const errorCount = FIELDS.filter((f) => shown(f) !== undefined).length;

  // A name that is already taken when the list arrives is reported without waiting for the field to be left.
  const listArrived = names !== undefined;
  const [sawList, setSawList] = useState(false);
  if (listArrived !== sawList) {
    setSawList(listArrived);
    if (listArrived && nameTaken) leave("environment");
  }
  const showTaken = nameTaken && left.has("environment");

  const reason =
    errorCount > 0
      ? `Fix ${errorCount} ${errorCount === 1 ? "field" : "fields"} to continue.`
      : showTaken
        ? "Choose another name or use the existing environment."
        : tooLarge
          ? "A file would be over 1 MiB; shorten the values."
          : null;

  const body = useRef<HTMLDivElement>(null);
  function submit() {
    const invalid = FIELDS.filter((f) => errors[f] !== undefined);
    setLeft(new Set(FIELDS));
    const first = invalid[0];
    if (first) body.current?.querySelector<HTMLElement>(`[data-field="${first}"]`)?.focus();
    else if (!nameTaken) props.onContinue();
  }

  const modeRef = useRef<HTMLButtonElement>(null);
  const { startedOver } = props;
  useEffect(() => {
    if (startedOver) modeRef.current?.focus();
  }, [startedOver]);

  function setMode(environmentMode: RegisterValues["environmentMode"]) {
    if (environmentMode === values.environmentMode) return;
    forget("environment");
    onChange({ environmentMode });
  }

  // Set by "Use existing"; the select exists only once the mode has switched.
  const focusSelect = useRef(false);
  useEffect(() => {
    if (!focusSelect.current || !existing) return;
    focusSelect.current = false;
    body.current?.querySelector<HTMLElement>('[data-field="environment"]')?.focus();
  }, [existing]);

  const text = (field: Exclude<FieldName, "environment">) => ({
    field,
    value: values[field],
    onChange: (value: string) => onChange({ [field]: value }),
    onBlur: () => leave(field),
    error: shown(field),
  });

  const takenNote = "reg-taken-note";

  return (
    <>
      <div ref={body} className="reg-body">
        <section className="reg-section">
          <div className="reg-field">
            <div className="reg-label" aria-hidden="true">
              Environment<span>*</span>
            </div>
            <RadioGroup label="Environment" options={MODES} value={values.environmentMode} onSelect={setMode} checkedRef={modeRef} />
          </div>
          {!existing ? (
            <>
              <TextField
                field="environment"
                label="Environment name"
                placeholder="e.g. payments-dev"
                help={showTaken ? undefined : "Lowercase letters, digits and hyphens. Shown in the environment list."}
                {...(showTaken && { describedBy: takenNote })}
                value={values.newEnvironment}
                onChange={(newEnvironment) => onChange({ newEnvironment })}
                onBlur={() => leave("environment")}
                error={shown("environment")}
              />
              {showTaken && (
                <div id={takenNote} className="reg-note reg-note-warning" role="status">
                  <PartialIcon />
                  <span className="reg-note-text">
                    {`An environment named ${values.newEnvironment.trim()} already exists. Choose Existing environment to add the application to it, or pick another name.`}
                    <br />
                    <button
                      type="button"
                      className="reg-link"
                      onClick={() => {
                        forget("environment");
                        onChange({ environmentMode: "existing", existingEnvironment: values.newEnvironment.trim() });
                        focusSelect.current = true;
                      }}
                    >
                      {`Use existing ${values.newEnvironment.trim()}`}
                    </button>
                  </span>
                </div>
              )}
            </>
          ) : unavailable ? (
            <>
              <TextField
                field="environment"
                label="Environment name"
                placeholder="e.g. lab"
                help={EXISTING_HELP}
                value={values.existingEnvironment}
                onChange={(existingEnvironment) => onChange({ existingEnvironment })}
                onBlur={() => leave("environment")}
                error={shown("environment")}
              />
              <div className="reg-note" role="status">
                <InfoIcon />
                <span className="reg-note-text">
                  The environment list could not be loaded. Type the name exactly as registered.
                </span>
                <button type="button" className="reg-link" onClick={() => void list.refetch()}>
                  Retry
                </button>
              </div>
            </>
          ) : (
            <Field
              field="environment"
              label="Environment"
              help={
                pageEnvironment !== undefined && names?.includes(pageEnvironment)
                  ? `Opened from ${pageEnvironment}. The application is added to the environment you pick.`
                  : EXISTING_HELP
              }
              error={shown("environment")}
            >
              {(control) => (
                <div className="reg-select">
                  <select
                    {...control}
                    disabled={names === undefined}
                    value={names === undefined ? "" : chosen}
                    onChange={(e) => onChange({ existingEnvironment: e.target.value })}
                    onBlur={() => leave("environment")}
                  >
                    {names === undefined ? (
                      <option value="">Loading environments…</option>
                    ) : names.length === 0 ? (
                      <option value="" disabled>
                        No environments yet
                      </option>
                    ) : (
                      <>
                        <option value="">Choose an environment</option>
                        {names.map((name) => (
                          <option key={name} value={name}>
                            {name}
                          </option>
                        ))}
                      </>
                    )}
                  </select>
                  <ChevronDownIcon />
                </div>
              )}
            </Field>
          )}
        </section>
        <section className="reg-section">
          <h3>Application</h3>
          <div className="reg-pair">
            <TextField {...text("team")} label="Team" placeholder="e.g. shop" help="The team that owns it." />
            <TextField {...text("name")} label="Name" placeholder="e.g. report" help="Shown as team/name." />
          </div>
        </section>
        <section className="reg-section">
          <h3>Source</h3>
          <TextField
            {...text("repoURL")}
            mono
            label="Repository URL"
            placeholder="https://github.com/owner/repository"
            help="The https clone address."
          />
          <div className="reg-note">
            <InfoIcon />
            <span className="reg-note-text">
              Suiro reads the repository through its GitHub App. The app must be installed on this repository.
            </span>
          </div>
          <div className="reg-pair">
            <TextField
              {...text("path")}
              mono
              label="Path in the repository"
              optional
              placeholder="e.g. deploy/report"
              help="The folder with the manifests or chart; empty for the repository root."
            />
            <TextField
              {...text("targetRevision")}
              mono
              label="Branch or tag"
              placeholder="e.g. main"
              help="What Suiro reads."
            />
          </div>
          <div className="reg-field">
            <div className="reg-label" aria-hidden="true">
              Render as<span>*</span>
            </div>
            <RadioGroup label="Render as" options={RENDERS} value={values.render} onSelect={(render) => onChange({ render })} />
            <p className="reg-help">How the folder becomes Kubernetes objects.</p>
          </div>
          {values.render === "helm" && (
            <TextField
              {...text("valueFiles")}
              mono
              label="Helm value files"
              optional
              help="Relative to the path, separated by commas, applied in order."
            />
          )}
        </section>
        <section className="reg-section">
          <h3>Destination</h3>
          <TextField
            {...text("namespace")}
            mono
            label="Namespace"
            placeholder="e.g. shop"
            help="The Kubernetes namespace it deploys into."
          />
        </section>
      </div>
      <div className="reg-footer">
        <button type="button" className="reg-link reg-left" onClick={props.onStartOver}>
          Start over
        </button>
        {reason && (
          <span id="reg-reason" className="reg-reason">
            {reason}
          </span>
        )}
        <button
          type="button"
          className="reg-button reg-primary"
          disabled={reason !== null}
          aria-describedby={reason ? "reg-reason" : undefined}
          onClick={submit}
        >
          Continue
        </button>
      </div>
    </>
  );
}
