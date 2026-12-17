import { Children, type ReactNode } from "react";

/** The first `max` children; the rest sit inside a "and N more" disclosure. */
export function Fold({ max, children }: { max: number; children: ReactNode }) {
  const all = Children.toArray(children);
  if (all.length <= max) return <>{all}</>;
  return (
    <>
      {all.slice(0, max)}
      <details className="paths-fold">
        <summary>{`and ${all.length - max} more`}</summary>
        {all.slice(max)}
      </details>
    </>
  );
}
