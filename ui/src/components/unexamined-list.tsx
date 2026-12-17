import { unexaminedText } from "../pages/overview/model";
import "./page.css";

/** What the analysis did not check, one line each with its note. */
export function UnexaminedList({ values }: { values: readonly string[] }) {
  return (
    <ul className="ui-list">
      {values.map((v) => {
        const { text, note } = unexaminedText(v);
        return (
          <li key={v}>
            {text}
            {note && <span className="ui-muted">{` · ${note}`}</span>}
          </li>
        );
      })}
    </ul>
  );
}
