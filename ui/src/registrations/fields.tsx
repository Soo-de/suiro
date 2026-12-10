import { useId, useRef, type KeyboardEvent, type ReactNode, type Ref } from "react";
import { AlertIcon } from "./icons";
import type { FieldName } from "./validate";

type Control = {
  id: string;
  "data-field": FieldName;
  "aria-invalid": true | undefined;
  "aria-describedby": string | undefined;
  required: boolean;
};

/** A labelled control with its help line; an error replaces the help and marks the control invalid. */
export function Field(props: {
  field: FieldName;
  label: string;
  optional?: boolean;
  help?: string | undefined;
  /** Names the element that describes the control in place of the help line, such as a note under the field. */
  describedBy?: string;
  error?: string | undefined;
  children: (control: Control) => ReactNode;
}) {
  const id = useId();
  const note = props.error ?? props.help;
  const describedBy = note ? `${id}-note` : props.describedBy;
  return (
    <div className="reg-field">
      {/* The mark stays outside the label, so the accessible name is the label alone. */}
      <div className="reg-label">
        <label htmlFor={id}>{props.label}</label>
        {props.optional ? <span className="reg-optional">optional</span> : <span aria-hidden="true">*</span>}
      </div>
      {props.children({
        id,
        "data-field": props.field,
        "aria-invalid": props.error ? true : undefined,
        "aria-describedby": describedBy,
        required: !props.optional,
      })}
      {props.error ? (
        <p id={`${id}-note`} className="reg-error">
          <AlertIcon />
          <span>{props.error}</span>
        </p>
      ) : (
        props.help && (
          <p id={`${id}-note`} className="reg-help">
            {props.help}
          </p>
        )
      )}
    </div>
  );
}

export function TextField(props: {
  field: FieldName;
  label: string;
  value: string;
  onChange: (value: string) => void;
  onBlur: () => void;
  placeholder?: string;
  optional?: boolean;
  help?: string | undefined;
  describedBy?: string;
  /** Code-like values are typed in the mono font. */
  mono?: boolean;
  error?: string | undefined;
}) {
  const { value, onChange, onBlur, placeholder, mono, ...field } = props;
  return (
    <Field {...field}>
      {(control) => (
        <input
          {...control}
          type="text"
          className={mono ? "reg-mono-input" : undefined}
          autoComplete="off"
          spellCheck={false}
          placeholder={placeholder}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onBlur={onBlur}
        />
      )}
    </Field>
  );
}

const ARROWS: Record<string, number> = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 };

/** A radio group with one tab stop: the arrow keys move and select. */
export function RadioGroup<T extends string>(props: {
  label: string;
  options: { value: T; label: string }[];
  value: T;
  onSelect: (value: T) => void;
  checkedRef?: Ref<HTMLButtonElement>;
}) {
  const group = useRef<HTMLDivElement>(null);
  function onKeyDown(e: KeyboardEvent, index: number) {
    const move = ARROWS[e.key];
    if (move === undefined) return;
    e.preventDefault();
    const next = (index + move + props.options.length) % props.options.length;
    const option = props.options[next];
    if (!option) return;
    props.onSelect(option.value);
    group.current?.querySelectorAll<HTMLElement>('[role="radio"]')[next]?.focus();
  }
  return (
    <div ref={group} className="reg-segments" role="radiogroup" aria-label={props.label}>
      {props.options.map((option, i) => {
        const checked = option.value === props.value;
        return (
          <button
            key={option.value}
            ref={checked ? props.checkedRef : undefined}
            type="button"
            role="radio"
            aria-checked={checked}
            tabIndex={checked ? 0 : -1}
            onClick={() => props.onSelect(option.value)}
            onKeyDown={(e) => onKeyDown(e, i)}
          >
            {option.label}
          </button>
        );
      })}
    </div>
  );
}
