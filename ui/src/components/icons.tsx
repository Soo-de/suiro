import { useId, type ReactNode } from "react";
import type { Verdict } from "../api/types";
import type { StatusKind } from "../lib/status";
import "./icons.css";

const PAPER_PATHS = [
  "M4 20 C28 27 92 27 116 12 L115 19 C94 34 30 35 7 28 Z",
  "M18 52 C40 50 80 50 104 51 L104 58 C80 57 40 58 18 59 Z",
  "M34 30 C36 55 34 85 30 110 L40 111 C42 86 43 56 42 30 Z",
  "M79 30 C78 56 80 86 82 111 L92 110 C89 85 87 55 87 30 Z",
  "M57 33 L63 33 L62 51 L58 51 Z",
];

/**
 * The brand mark: the paper strokes with the red copy clipped to the cut line. `paper="current"` draws the
 * strokes in the text color.
 */
export function Logo(props: { size?: number; className?: string; paper?: "brand" | "current" }) {
  const { size = 200, className, paper = "brand" } = props;
  const clipId = useId();
  return (
    <svg
      className={className}
      role="img"
      aria-label="Suiro"
      width={size}
      height={size}
      viewBox="0 0 120 120"
    >
      <g transform="translate(60 61) scale(0.72) translate(-60 -60)">
        <defs>
          <clipPath id={clipId}>
            <polygon points="-20,3.4 140,73.8 140,-20 -20,-20" />
          </clipPath>
        </defs>
        <g transform="translate(4.8 4.8) scale(0.92)">
          <g className={paper === "current" ? "ui-logo-paper-current" : "ui-logo-paper"}>
            {PAPER_PATHS.map((d) => (
              <path key={d} d={d} />
            ))}
          </g>
          <g className="ui-logo-red" clipPath={`url(#${clipId})`}>
            {PAPER_PATHS.map((d) => (
              <path key={d} d={d} />
            ))}
          </g>
        </g>
      </g>
    </svg>
  );
}

function GateRects() {
  return (
    <g fill="currentColor">
      <rect x="0" y="2" width="28" height="4" />
      <rect x="3" y="10" width="22" height="3" />
      <rect x="6" y="6" width="3.5" height="26" />
      <rect x="18.5" y="6" width="3.5" height="26" />
      <rect x="12.75" y="6" width="2.5" height="4" />
    </g>
  );
}

/** The gate glyph between the two layer chips. */
export function GateGlyph() {
  return (
    <svg className="ui-gate" aria-hidden="true" width="14" height="16" viewBox="0 0 28 32">
      <GateRects />
    </svg>
  );
}

/** The empty state's illustration: a dashed path with a gate on it. */
export function EmptyGlyph() {
  return (
    <svg className="env-empty-glyph" aria-hidden="true" width="132" height="56" viewBox="0 0 132 56">
      <path d="M8 40h116" fill="none" strokeWidth="2" strokeDasharray="6 5" className="env-empty-stroke" />
      <circle cx="5" cy="40" r="3" fill="none" strokeWidth="1.5" className="env-empty-stroke" />
      <circle cx="127" cy="40" r="3" fill="none" strokeWidth="1.5" className="env-empty-stroke" />
      <g transform="translate(45 4) scale(1.5)">
        <GateRects />
      </g>
    </svg>
  );
}

const CHECK_PATH = "m3.5 8.5 3 3 6-7";
const CLEAR_PATH = "m4.5 4.5 7 7M11.5 4.5l-7 7";

function Icon(props: { size?: number; children: ReactNode; className?: string }) {
  const size = props.size ?? 16;
  return (
    <svg
      className={props.className}
      aria-hidden="true"
      width={size}
      height={size}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinejoin="round"
      strokeLinecap="round"
    >
      {props.children}
    </svg>
  );
}

export function DoneIcon(props: { className?: string }) {
  return (
    <Icon className={`ui-icon ui-icon-done ${props.className ?? ""}`}>
      <circle cx="8" cy="8" r="5.5" />
      <path d="m5.6 8.2 1.7 1.7 3.1-3.6" />
    </Icon>
  );
}

export function PartialIcon(props: { className?: string }) {
  return (
    <Icon className={`ui-icon ui-icon-partial ${props.className ?? ""}`}>
      <path d="M8 2.5 14 13H2L8 2.5Z" />
      <path d="M8 6.5v3M8 11.2v.1" />
    </Icon>
  );
}

export function FailedIcon(props: { className?: string }) {
  return (
    <Icon className={`ui-icon ui-icon-failed ${props.className ?? ""}`}>
      <circle cx="8" cy="8" r="5.5" />
      <path d="m6.1 6.1 3.8 3.8M9.9 6.1 6.1 9.9" />
    </Icon>
  );
}

export function DashedIcon(props: { className?: string }) {
  return (
    <Icon className={`ui-icon ui-icon-dashed ${props.className ?? ""}`}>
      <circle cx="8" cy="8" r="5.5" strokeDasharray="2.6 2.6" />
    </Icon>
  );
}

/** The icon of a status; reading, waiting and unrecognised statuses share the dashed circle. */
export function StatusIcon({ kind, className }: { kind: StatusKind | "waiting"; className?: string }) {
  switch (kind) {
    case "done":
      return <DoneIcon className={className} />;
    case "partial":
      return <PartialIcon className={className} />;
    case "failed-first":
    case "failed-older":
      return <FailedIcon className={className} />;
    default:
      return <DashedIcon className={className} />;
  }
}

export function PlusIcon() {
  return (
    <Icon>
      <path d="M8 3.5v9M3.5 8h9" />
    </Icon>
  );
}

export function ChevronDownIcon() {
  return (
    <Icon>
      <path d="m4 6 4 4 4-4" />
    </Icon>
  );
}

export function CheckIcon() {
  return (
    <Icon>
      <path d={CHECK_PATH} />
    </Icon>
  );
}

export function GridIcon() {
  return (
    <Icon>
      <rect x="2.5" y="2.5" width="4.5" height="4.5" rx="1" />
      <rect x="9" y="2.5" width="4.5" height="4.5" rx="1" />
      <rect x="2.5" y="9" width="4.5" height="4.5" rx="1" />
      <rect x="9" y="9" width="4.5" height="4.5" rx="1" />
    </Icon>
  );
}

export function OverviewIcon() {
  return (
    <Icon>
      <path d="M2.5 13.5h11" />
      <path d="M4.5 11V8M8 11V4.5M11.5 11V6.5" />
    </Icon>
  );
}

export function PathsIcon() {
  return (
    <Icon>
      <circle cx="3.5" cy="12.5" r="1.75" />
      <circle cx="12.5" cy="3.5" r="1.75" />
      <path d="M5.25 12.5H9a2 2 0 0 0 0-4H7a2 2 0 0 1 0-4h3.75" />
    </Icon>
  );
}

export function ChevronIcon() {
  return (
    <Icon className="env-chevron">
      <path d="m6 4 4 4-4 4" />
    </Icon>
  );
}

export function SearchIcon() {
  return (
    <Icon className="env-search-icon">
      <circle cx="7" cy="7" r="4.5" />
      <path d="m10.5 10.5 3 3" />
    </Icon>
  );
}

export function ClearIcon() {
  return (
    <Icon>
      <path d={CLEAR_PATH} />
    </Icon>
  );
}

export function RefreshIcon() {
  return (
    <Icon size={12}>
      <path d="M13 8a5 5 0 1 1-1.6-3.7" />
      <path d="M13 2.8v2.6h-2.6" />
    </Icon>
  );
}

export function SunIcon() {
  return (
    <Icon>
      <circle cx="8" cy="8" r="2.75" />
      <path d="M8 1.5V3M8 13v1.5M1.5 8H3M13 8h1.5M3.4 3.4l1.06 1.06M11.54 11.54l1.06 1.06M3.4 12.6l1.06-1.06M11.54 4.46l1.06-1.06" />
    </Icon>
  );
}

export function MoonIcon() {
  return (
    <Icon>
      <path d="M13.5 9.5A5.75 5.75 0 0 1 6.5 2.5a5.75 5.75 0 1 0 7 7Z" />
    </Icon>
  );
}

export function GearIcon() {
  return (
    <Icon>
      <circle cx="8" cy="8" r="2" />
      <path d="M8 1.75l1.1 1.6 1.9-.45.45 1.9 1.6 1.1-1 1.1 1 1.1-1.6 1.1-.45 1.9-1.9-.45L8 14.25l-1.1-1.6-1.9.45-.45-1.9-1.6-1.1 1-1.1-1-1.1 1.6-1.1.45-1.9 1.9.45Z" />
    </Icon>
  );
}

const VERDICT_SHAPES: Record<Verdict, ReactNode> = {
  allow: <path d={CHECK_PATH} />,
  deny: <path d={CLEAR_PATH} />,
  placement: (
    <>
      <circle cx="8" cy="8" r="5.5" />
      <path d="M8 2.5a5.5 5.5 0 0 1 0 11Z" fill="currentColor" />
    </>
  ),
  unknown: <path d="M5.5 5.8a2.5 2.5 0 1 1 3.6 2.3c-.7.35-1.1.9-1.1 1.6v.3M8 13v.1" />,
};

export function VerdictIcon({ verdict }: { verdict: Verdict }) {
  return <Icon className={`ui-icon ui-icon-verdict-${verdict}`}>{VERDICT_SHAPES[verdict]}</Icon>;
}

/** One chain step: a gate drawn as two posts and a beam; a block closes it with a diagonal, any other outcome is dotted. */
export function GateMark({ outcome }: { outcome: string }) {
  const frame = "M4 13V4M12 13V4M4 4h8";
  if (outcome === "pass") {
    return (
      <Icon className="ui-icon ui-icon-done">
        <path d={frame} />
      </Icon>
    );
  }
  if (outcome === "block") {
    return (
      <Icon className="ui-icon ui-icon-failed">
        <path d={`${frame}M4 13 12 4`} />
      </Icon>
    );
  }
  return (
    <Icon className="ui-icon ui-icon-dashed">
      <path d={frame} strokeDasharray="2 2" />
    </Icon>
  );
}
