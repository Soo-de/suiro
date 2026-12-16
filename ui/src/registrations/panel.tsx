import { useQuery } from "@tanstack/react-query";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { useLocation, useMatch, useNavigate, useSearchParams } from "react-router";
import { environmentsQuery } from "../api/queries";
import { usePermissions } from "../app/permissions";
import { CheckIcon, ClearIcon } from "../components/icons";
import { environmentPath } from "../shell/navigation";
import { DetailsStep } from "./details-step";
import { FilesStep } from "./files-step";
import { usePanelState, type PanelState } from "./panel-state";
import { readRegisterUrl, registerSearch, REGISTER_PARAM, type RegisterStep } from "./panel-url";
import { usePendingRegistrations } from "./pending";
import { entryValues } from "./pending-entry";
import { StatusStep } from "./status-step";
import { validate } from "./validate";
import { EMPTY_VALUES, normalize, type RegisterValues } from "./values";
import "./registrations.css";

/** Whether the panel is showing; the page behind it is inert meanwhile. */
// eslint-disable-next-line react-refresh/only-export-components
export function useRegisterPanelOpen(): boolean {
  const { canRegister } = usePermissions();
  const [params] = useSearchParams();
  return canRegister && params.has(REGISTER_PARAM);
}

const STEPS: { id: RegisterStep; label: string }[] = [
  { id: "details", label: "Details" },
  { id: "files", label: "Files" },
  { id: "status", label: "Status" },
];

// Keeps Tab and Shift+Tab inside the panel: only the two ends need help.
function trapTab(e: KeyboardEvent<HTMLDivElement>) {
  if (e.key !== "Tab") return;
  const all = [...e.currentTarget.querySelectorAll<HTMLElement>("a[href], button, input, select, [tabindex]")].filter(
    (el) => el.tabIndex >= 0 && !el.matches(":disabled"),
  );
  const first = all[0];
  const last = all[all.length - 1];
  if (!first || !last) return;
  const active = document.activeElement as Node;
  const edge = e.shiftKey ? first : last;
  const beyond = e.shiftKey ? Node.DOCUMENT_POSITION_PRECEDING : Node.DOCUMENT_POSITION_FOLLOWING;
  if (active === edge || edge.compareDocumentPosition(active) === beyond) {
    e.preventDefault();
    (e.shiftKey ? last : first).focus();
  }
}

// The fields a user types; the environment choice and the render are left out, a page preselect sets them.
const TYPED = (Object.keys(EMPTY_VALUES) as (keyof RegisterValues)[]).filter(
  (k) => k !== "environmentMode" && k !== "existingEnvironment" && k !== "render",
);
const isBlank = (v: RegisterValues) => TYPED.every((k) => v[k] === "");

// The step to show: files needs a valid form and status needs an environment.
function shownStep(
  step: RegisterStep | null,
  environment: string | null,
  state: PanelState,
): { step: RegisterStep; environment?: string } {
  if (step === "files") {
    const { errors, tooLarge } = validate(state.values, undefined);
    if (Object.keys(errors).length > 0 || tooLarge) return { step: "details" };
  }
  if (step === "status") {
    const name = environment ?? normalize(state.values).environment;
    return name === "" ? { step: "details" } : { step, environment: name };
  }
  return { step: step ?? "details" };
}

// The preselect of an environment's page (D3): existing mode with that environment when the list offers it.
function preselectedValues(values: RegisterValues, environment: string, names: string[]): RegisterValues {
  return { ...values, environmentMode: "existing", existingEnvironment: names.includes(environment) ? environment : "" };
}

/** The register panel, opened and stepped by the URL. It renders nothing while closed and never writes to the server. */
export function RegisterPanel() {
  const open = useRegisterPanelOpen();
  const [params] = useSearchParams();
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const pageEnvironment = useMatch("/e/:environment")?.params.environment;
  const [state, update] = usePanelState();
  const url = readRegisterUrl(params);
  const shown = shownStep(url.step, url.environment, state);
  const step = open ? shown.step : null;
  const environment = shown.environment;

  const list = useQuery({ ...environmentsQuery(), enabled: step === "details" || step === "status" });
  const names = useMemo(() => list.data?.items.map((e) => e.name), [list.data]);

  const search = (to: { step: RegisterStep; environment?: string } | null) => ({
    pathname,
    search: registerSearch(params, to),
  });
  const go = (to: RegisterStep, env?: string) =>
    void navigate(search({ step: to, ...(env !== undefined && { environment: env }) }));
  const close = useCallback(
    () => void navigate({ pathname, search: registerSearch(params, null) }),
    [navigate, pathname, params],
  );

  // An unknown step, an unreachable one or a missing environment is corrected without a history entry.
  const correct = open && (url.step !== shown.step || (shown.step === "status" && url.environment === null));
  const corrected = correct ? registerSearch(params, shown) : null;
  useEffect(() => {
    if (corrected !== null) void navigate({ pathname, search: corrected }, { replace: true });
  }, [corrected, navigate, pathname]);

  // On an environment's page that environment is preselected, once per environment.
  const preselect = step === "details" && pageEnvironment !== undefined && names !== undefined;
  useEffect(() => {
    if (!preselect || state.preselectedFor === pageEnvironment) return;
    update((s) => ({ ...s, preselectedFor: pageEnvironment, values: preselectedValues(s.values, pageEnvironment, names) }));
  }, [preselect, names, pageEnvironment, state.preselectedFor, update]);

  // A status link opened in a fresh tab restores the form from the pending entry.
  const pending = usePendingRegistrations();
  const entry = step === "status" ? pending.find((p) => p.environment === environment) : undefined;
  const restoreFrom = entry && isBlank(state.values) ? entry : undefined;
  const restored = restoreFrom && entryValues(restoreFrom);
  useEffect(() => {
    const values = restoreFrom && entryValues(restoreFrom);
    if (values && environment !== undefined) update((s) => ({ ...s, values, writtenEnvironment: environment }));
  }, [restoreFrom, environment, update]);

  const dialog = useRef<HTMLDivElement>(null);
  const title = useRef<HTMLHeadingElement>(null);
  // What had the focus when the panel opened gets it back after closing.
  const opener = useRef<HTMLElement | null>(null);
  const previous = useRef<RegisterStep | null>(null);
  const leaving = useRef(false);
  // A layout effect, so the focus is read before the browser moves it out of the now inert page.
  useLayoutEffect(() => {
    const before = previous.current;
    previous.current = step;
    if (step === before) return;
    if (before === null) {
      const active = document.activeElement;
      opener.current = active instanceof HTMLElement && active !== document.body ? active : null;
    }
    if (step === null) {
      if (!leaving.current) {
        const target = opener.current?.isConnected
          ? opener.current
          : document.querySelector<HTMLElement>("[data-register-opener]");
        if (target) target.focus();
        else (document.activeElement as HTMLElement | null)?.blur();
      }
      leaving.current = false;
    } else if (before === null) {
      title.current?.focus();
    } else {
      dialog.current?.querySelector<HTMLElement>('[aria-current="step"]')?.focus();
    }
  }, [step]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") close();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open, close]);

  const [generation, setGeneration] = useState(0);
  function startOver() {
    update(() =>
      pageEnvironment !== undefined && names !== undefined
        ? { values: preselectedValues(EMPTY_VALUES, pageEnvironment, names), preselectedFor: pageEnvironment }
        : { values: EMPTY_VALUES },
    );
    setGeneration((g) => g + 1);
  }

  if (step === null) return null;
  const current = STEPS.findIndex((s) => s.id === step);
  // Earlier steps lead back to the form only when it is the form of the environment shown.
  const ownForm = step !== "status" || normalize(restored ?? state.values).environment === environment;

  return (
    <div className="reg-layer">
      <div className="reg-scrim" onClick={close} />
      <div
        ref={dialog}
        className="reg-panel"
        role="dialog"
        aria-modal="true"
        aria-labelledby="reg-title"
        tabIndex={-1}
        onKeyDown={trapTab}
      >
        <div className="reg-header">
          <h2 id="reg-title" ref={title} tabIndex={-1}>
            Register an application
          </h2>
          <button type="button" className="reg-close" aria-label="Close panel" onClick={close}>
            <ClearIcon />
          </button>
        </div>
        <ol className="reg-steps" aria-label="Registration steps">
          {STEPS.map((s, i) => (
            <li key={s.id} aria-current={i === current ? "step" : undefined} tabIndex={i === current ? -1 : undefined}>
              {i < current && ownForm ? (
                <button type="button" aria-label={`Back to step ${i + 1}, ${s.label}`} onClick={() => go(s.id)}>
                  <span className="reg-step-mark">
                    <CheckIcon />
                  </span>
                  {s.label}
                </button>
              ) : (
                <>
                  <span className="reg-step-mark" aria-hidden="true">
                    {i + 1}
                  </span>
                  {s.label}
                </>
              )}
            </li>
          ))}
        </ol>
        {step === "details" ? (
          <DetailsStep
            key={generation}
            startedOver={generation > 0}
            values={state.values}
            onChange={(patch) => update((s) => ({ ...s, values: { ...s.values, ...patch } }))}
            list={list}
            pageEnvironment={pageEnvironment}
            onStartOver={startOver}
            onContinue={() => go("files")}
          />
        ) : step === "files" ? (
          <FilesStep state={state} update={update} onBack={() => go("details")} onAdded={(env) => go("status", env)} />
        ) : (
          <StatusStep
            key={environment}
            environment={environment ?? ""}
            state={state}
            update={update}
            onClose={close}
            onOpen={() => {
              leaving.current = true;
              void navigate(environmentPath(environment ?? ""));
            }}
          />
        )}
      </div>
    </div>
  );
}
