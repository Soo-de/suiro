import { useId, useState } from "react";
import { useLocation } from "react-router";
import { readPortsInput } from "../../lib/ports";

/** The port filter, written on Enter or on leaving the field; `value` is the one in the address. */
export function PortField({ value, onCommit }: { value: string | undefined; onCommit: (ports: string | undefined) => void }) {
  const at = useLocation().key;
  const [draft, setDraft] = useState({ at, text: value ?? "", invalid: false });
  const id = useId();
  // A change of address replaces whatever was typed.
  if (draft.at !== at) setDraft({ at, text: value ?? "", invalid: false });

  function commit() {
    const read = readPortsInput(draft.text);
    if (!read.ok) {
      setDraft({ ...draft, invalid: true });
      return;
    }
    setDraft({ at, text: read.ports ?? "", invalid: false });
    if (read.ports !== value) onCommit(read.ports);
  }

  return (
    <div className="paths-port-field">
      <label className="ui-muted" htmlFor={id}>
        Destination port
      </label>
      <input
        id={id}
        type="text"
        placeholder="5432 or udp/53"
        value={draft.text}
        aria-invalid={draft.invalid || undefined}
        aria-describedby={draft.invalid ? `${id}-error` : undefined}
        onChange={(e) => {
          const text = e.target.value;
          setDraft({ at, text, invalid: draft.invalid && !readPortsInput(text).ok });
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter") commit();
        }}
        onBlur={commit}
      />
      {draft.invalid && (
        <span id={`${id}-error`} className="paths-port-error">
          Not a port: use 5432, udp/53 or tcp/30000-32767.
        </span>
      )}
    </div>
  );
}
