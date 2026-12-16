import type { ReactNode } from "react";
import "./page.css";

/** A page's h1 with an optional line beside it; `notice` is announced when it changes. */
export function PageTitle({ title, meta, notice }: { title: string; meta?: ReactNode; notice?: string | undefined }) {
  const heading = <h1>{title}</h1>;
  return (
    <div className="ui-page-title">
      {meta === undefined ? (
        heading
      ) : (
        <div className="ui-page-heading">
          {heading}
          <span className="ui-muted">{meta}</span>
        </div>
      )}
      {/* Always rendered: a screen reader announces only changes to a live region that is already present. */}
      <span className="ui-muted" role="status">
        {notice}
      </span>
    </div>
  );
}
