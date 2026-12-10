import type { ReactNode } from "react";

function Icon(props: { className: string; children: ReactNode }) {
  return (
    <svg
      className={props.className}
      aria-hidden="true"
      width="16"
      height="16"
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

export function InfoIcon() {
  return (
    <Icon className="reg-icon">
      <circle cx="8" cy="8" r="5.5" />
      <path d="M8 7.5v3.2M8 5.2v.1" />
    </Icon>
  );
}

/** A check circle: muted by default, in the allow color only where it is the outcome. */
export function SuccessIcon(props: { colored?: boolean }) {
  return (
    <Icon className={props.colored ? "reg-icon reg-icon-success" : "reg-icon reg-icon-done"}>
      <circle cx="8" cy="8" r="5.5" />
      <path d="m5.6 8.2 1.7 1.7 3.1-3.6" />
    </Icon>
  );
}

export function CurrentIcon() {
  return (
    <Icon className="reg-icon reg-icon-current">
      <circle cx="8" cy="8" r="5.5" strokeDasharray="2.6 2.6" />
    </Icon>
  );
}

export function NextIcon() {
  return (
    <Icon className="reg-icon reg-icon-next">
      <circle cx="8" cy="8" r="5.5" />
    </Icon>
  );
}

export function AlertIcon() {
  return (
    <Icon className="reg-icon">
      <circle cx="8" cy="8" r="5.5" />
      <path d="M8 5v3.4M8 10.6v.1" />
    </Icon>
  );
}

export function CopyIcon() {
  return (
    <Icon className="reg-icon">
      <rect x="5.5" y="5.5" width="8" height="8" rx="1.5" />
      <path d="M10.5 5.5V4A1.5 1.5 0 0 0 9 2.5H4A1.5 1.5 0 0 0 2.5 4v5A1.5 1.5 0 0 0 4 10.5h1.5" />
    </Icon>
  );
}
