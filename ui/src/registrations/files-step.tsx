import { useRef, useState } from "react";
import { CheckIcon, PartialIcon } from "../components/icons";
import "../components/page.css";
import { registrationFiles, type RegistrationFile } from "./files";
import type { PanelState, UpdatePanelState } from "./panel-state";
import { addPendingRegistration, removePendingRegistrations } from "./pending";
import { pendingEntry } from "./pending-entry";
import { CopyIcon } from "./icons";
import { normalize } from "./values";

function FileBlock(props: { file: RegistrationFile; onCopied: (path: string) => void; copied: boolean }) {
  const { path, content } = props.file;
  const [refused, setRefused] = useState(false);
  const pre = useRef<HTMLPreElement>(null);

  async function copy() {
    try {
      // Throws as well when the browser has no clipboard at all.
      await navigator.clipboard.writeText(content);
    } catch {
      setRefused(true);
      if (pre.current) window.getSelection()?.selectAllChildren(pre.current);
      return;
    }
    setRefused(false);
    props.onCopied(path);
  }

  return (
    <section className="reg-file" aria-label={path}>
      <div className="reg-file-head">
        <span className="reg-file-name">{path}</span>
        <button type="button" className="reg-button reg-copy" onClick={() => void copy()}>
          {props.copied ? (
            <>
              <CheckIcon /> Copied
            </>
          ) : (
            <>
              <CopyIcon /> Copy
            </>
          )}
        </button>
      </div>
      <pre ref={pre} tabIndex={0} aria-label={`Content of ${path}`}>
        {content}
      </pre>
      {refused && (
        <div className="reg-note reg-note-warning" role="status">
          <PartialIcon />
          <span className="reg-note-text">Your browser did not allow copying. The text below is selected; copy it with the keyboard.</span>
        </div>
      )}
    </section>
  );
}

export function FilesStep(props: {
  state: PanelState;
  update: UpdatePanelState;
  onBack: () => void;
  onAdded: (environment: string) => void;
}) {
  const { values, writtenEnvironment } = props.state;
  const { environment, environmentMode } = normalize(values);
  const isNew = environmentMode === "new";
  const [copied, setCopied] = useState<ReadonlySet<string>>(new Set());
  const [announced, setAnnounced] = useState("");

  // Only a new environment is pending: an existing one is already listed. An entry written earlier under another
  // name (a typo, or a switch to an existing environment) is removed so that nothing is left waiting for it.
  function writePending() {
    if (writtenEnvironment !== undefined && writtenEnvironment !== environment) {
      removePendingRegistrations([writtenEnvironment]);
    }
    if (!isNew) {
      if (writtenEnvironment !== undefined) {
        props.update((s) => {
          const next = { ...s };
          delete next.writtenEnvironment;
          return next;
        });
      }
      return;
    }
    addPendingRegistration(pendingEntry(values, new Date()));
    props.update((s) => ({ ...s, writtenEnvironment: environment }));
  }

  function onCopied(path: string) {
    setCopied((s) => new Set(s).add(path));
    setAnnounced(`Copied ${path}.`);
    writePending();
  }

  function added() {
    writePending();
    props.update((s) => ({ ...s, addedAt: new Date().toISOString() }));
    props.onAdded(environment);
  }

  return (
    <>
      <div className="reg-body">
        <div className="reg-how">
          <h3>How registration works</h3>
          <p className="reg-muted">
            Suiro reads registrations from files in its configuration repository, not from this form. The form only
            prepares the files, so every change goes through a pull request.
          </p>
        </div>
        <p>
          {isNew
            ? "Add both files under the registrations folder of the Suiro configuration repository and open a pull request. After the merge, the environment appears in the list within about 10 seconds."
            : `Add the file under the registrations folder of the Suiro configuration repository and open a pull request. After the merge, the application appears in ${environment} within about 10 seconds.`}{" "}
          An application whose team and name are already registered in this environment is left out.
        </p>
        {registrationFiles(values).map((file) => (
          <FileBlock key={file.path} file={file} copied={copied.has(file.path)} onCopied={onCopied} />
        ))}
        {/* Always mounted so that the change is announced; a status only once it says something. */}
        <div className="ui-sr" aria-live="polite" role={announced ? "status" : undefined}>
          {announced}
        </div>
      </div>
      <div className="reg-footer">
        <button type="button" className="reg-button reg-left" onClick={props.onBack}>
          Back
        </button>
        <button type="button" className="reg-button reg-primary" onClick={added}>
          I&apos;ve added the files
        </button>
      </div>
    </>
  );
}
